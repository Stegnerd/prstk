package cli

import (
	"fmt"

	"github.com/spf13/cobra"

	"github.com/Stegnerd/prstk/internal/plan"
)

func init() {
	registerEpicSub(func(a *App) *cobra.Command {
		c := &cobra.Command{
			Use:   "next [<epic>]",
			Short: "What to start next across every active phase, up to the epic's free worker slots",
			Args:  cobra.MaximumNArgs(1),
			RunE: a.runE(func(args []string) error {
				epic, _ := splitEpicArg(args, 0)
				return cmdEpicNext(a, epic)
			}),
		}
		a.jsonFlag(c)
		return c
	})
}

// epicCandidate is one line of `prstk epic next`.
type epicCandidate struct {
	Phase      int    `json:"phase"`
	Initiative string `json:"initiative"`
	Slug       string `json:"slug"`
	plan.Candidate
}

// epicSkip is a phase `prstk epic next` offered nothing from, and why.
type epicSkip struct {
	Phase      int    `json:"phase"`
	Initiative string `json:"initiative"`
	Reason     string `json:"reason"`
}

// cmdEpicNext lists candidates from every active phase, in phase order and
// then each phase's own order (fixes first, then by critical path), up to
// the epic's free slots. Stale or unloadable phases are skipped with a note;
// archived phases are left out.
func cmdEpicNext(a *App, arg string) error {
	e, err := a.resolveEpic(arg)
	if err != nil {
		return err
	}
	used, err := e.SlotsUsed()
	if err != nil {
		return fmt.Errorf("can't count worker slots across epic %s: %w", e.Slug, err)
	}
	limit := e.MaxWorkers()
	free := max(limit-used, 0)
	cands := []epicCandidate{}
	skipped := []epicSkip{}
	for _, ph := range e.Meta.Phases {
		_, archived, err := e.InitiativeDir(ph.Phase)
		if err == nil && archived {
			continue
		}
		var in *plan.Initiative
		if err == nil {
			in, err = e.LoadPhase(ph.Phase)
		}
		if err == nil {
			err = in.PhaseGate()
		}
		if err != nil {
			skipped = append(skipped, epicSkip{Phase: ph.Phase, Initiative: ph.Initiative, Reason: err.Error()})
			continue
		}
		phaseCands, _ := in.Next()
		for _, c := range phaseCands {
			if len(cands) >= free {
				break
			}
			cands = append(cands, epicCandidate{Phase: ph.Phase, Initiative: in.Name, Slug: in.PR(c.ID).Slug, Candidate: c})
		}
	}
	if a.jsonOut {
		return a.printJSON(map[string]any{
			"epic": e.Slug, "used": used, "max_workers": limit, "free_slots": free,
			"candidates": cands, "skipped": skipped,
		})
	}
	for _, s := range skipped {
		a.out("phase %d · %s skipped: %s", s.Phase, s.Initiative, s.Reason)
	}
	if len(cands) == 0 {
		why := "nothing ready"
		if free == 0 {
			why = "no free slots"
		}
		a.out("none · %s (%d/%d used across epic %s)", why, used, limit, e.Slug)
		return nil
	}
	for _, c := range cands {
		a.out("phase %d · %s · %s %s · %s · %s · critical path %d", c.Phase, c.Initiative, c.ID, c.Slug, c.Kind, c.Model, c.Critical)
	}
	return nil
}
