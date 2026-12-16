package cli

import (
	"errors"
	"fmt"
	"io"
	"os"
	"strings"
	"time"

	"github.com/spf13/cobra"

	"github.com/Stegnerd/prstk/internal/plan"
	"github.com/Stegnerd/prstk/internal/render"
)

func init() {
	registerEpicSub(func(a *App) *cobra.Command {
		var file string
		var print bool
		c := &cobra.Command{
			Use:   "handoff [<epic>]",
			Short: "Write the epic's HANDOFF.md (--file <notes>) or print its live state (--print)",
			Long: `Write epics/<slug>/HANDOFF.md, the point to /clear at once the epic plan and every
phase's specs are written. The SessionStart hook loads it in the next session.

It is allowed only when ` + plan.EpicHandoffAllowed + `.
There is no override. After it writes, the current initiative is phase 1.`,
			Args: cobra.MaximumNArgs(1),
		}
		c.RunE = a.runE(func(args []string) error {
			epic, _ := splitEpicArg(args, 0)
			return cmdEpicHandoff(a, epic, file, print)
		})
		c.Flags().StringVar(&file, "file", "", "director's notes `file` copied into HANDOFF.md")
		c.Flags().BoolVar(&print, "print", false, "print the live epic state; writes nothing")
		return c
	})
}

func cmdEpicHandoff(a *App, epicArg, file string, print bool) error {
	if print && file != "" {
		return usageError{"--print and --file can't be combined"}
	}
	if print {
		return cmdEpicHandoffPrint(a, epicArg)
	}
	notes := ""
	if file != "" {
		var err error
		if notes, err = a.readSource(file); err != nil {
			return err
		}
		if strings.TrimSpace(notes) == "" {
			return fmt.Errorf("%s is empty", file)
		}
	}
	e, err := a.resolveEpic(epicArg)
	if err != nil {
		return err
	}
	err = a.mutateEpic(e, func(e *plan.Epic) (string, error) {
		// Lock every active phase (epic lock first, then phases in order)
		// so no assign slips in between the check and the write.
		for _, p := range e.Meta.Phases {
			dir, archived, err := e.InitiativeDir(p.Phase)
			if err != nil || archived {
				continue
			}
			lock, err := plan.AcquireLock(dir+"/.lock", 30*time.Second)
			if err != nil {
				return "", err
			}
			defer lock.Release()
		}
		if err := plan.EpicHandoffPoint(e); err != nil {
			return "", err
		}
		phases := loadPhases(e)
		log, err := e.ReadLog()
		if err != nil {
			return "", err
		}
		now := a.Now()
		md := render.EpicHandoff(e, phases, log, notes, now)
		if err := plan.WriteFileAtomic(e.HandoffPath(), []byte(md)); err != nil {
			return "", err
		}
		first := e.Meta.Phases[0].Initiative
		if err := e.AppendLog("handoff", "prstk", fmt.Sprintf("%d phase(s), no PR started", len(e.Meta.Phases)), now); err != nil {
			return "", err
		}
		if err := plan.SetCurrent(e.RepoDir(), first); err != nil {
			return "", err
		}
		return fmt.Sprintf("wrote %s (current is %s)", e.HandoffPath(), first), nil
	})
	if err == nil {
		a.out("%s", handoffReminder)
	}
	return err
}

// loadPhases loads every phase that loads (active or archived), in phase
// order; one that doesn't is left out.
func loadPhases(e *plan.Epic) []*plan.Initiative {
	var out []*plan.Initiative
	for _, p := range e.Meta.Phases {
		if in, err := e.LoadPhase(p.Phase); err == nil {
			out = append(out, in)
		}
	}
	return out
}

// cmdEpicHandoffPrint prints the live epic summary with the saved notes. It
// takes no lock and writes nothing.
func cmdEpicHandoffPrint(a *App, epicArg string) error {
	e, err := a.resolveEpic(epicArg)
	if err != nil {
		return err
	}
	notes := ""
	if raw, err := os.ReadFile(e.HandoffPath()); err == nil {
		notes = render.HandoffNotes(string(raw))
	} else if !errors.Is(err, os.ErrNotExist) {
		return err
	}
	log, err := e.ReadLog()
	if err != nil {
		return err
	}
	_, err = io.WriteString(a.Stdout, render.EpicHandoffLive(e, loadPhases(e), log, notes, a.Now()))
	return err
}

// epicResume decides what the SessionStart hook emits for an initiative in an
// epic. It returns the epic handoff text when the epic's HANDOFF.md exists and
// is newer than the initiative's own (or the initiative has none); else "".
func epicResume(in *plan.Initiative) string {
	if !in.InEpic() {
		return ""
	}
	e, err := in.Epic()
	if err != nil {
		return ""
	}
	es, err := os.Stat(e.HandoffPath())
	if err != nil {
		return ""
	}
	if ps, err := os.Stat(in.HandoffPath()); err == nil && !es.ModTime().After(ps.ModTime()) {
		return ""
	}
	raw, err := os.ReadFile(e.HandoffPath())
	if err != nil {
		return ""
	}
	return fmt.Sprintf("prstk: resuming epic %s (phase %d current) from the epic handoff\n\n%s", e.Slug, in.Meta.Phase, raw)
}

// epicSummaryFor is the short epic summary appended to a phase handoff view;
// "" outside an epic or when the epic won't load.
func epicSummaryFor(in *plan.Initiative) string {
	if !in.InEpic() {
		return ""
	}
	e, err := in.Epic()
	if err != nil {
		return ""
	}
	return render.EpicSummary(e, loadPhases(e))
}
