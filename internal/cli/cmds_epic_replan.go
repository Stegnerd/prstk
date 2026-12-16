package cli

import (
	"fmt"
	"sort"
	"strconv"
	"strings"

	"github.com/spf13/cobra"

	"github.com/Stegnerd/prstk/internal/plan"
)

func init() {
	registerEpicSub(func(a *App) *cobra.Command {
		var epic, file string
		c := &cobra.Command{
			Use:   "log <type> <message…>",
			Short: "Append a dated entry (replan, feedback or note) to the epic's LOG.md",
			Args:  cobra.ArbitraryArgs,
			RunE: a.runE(func(args []string) error {
				if len(args) == 0 {
					return usageError{"give a log type (replan, feedback or note)"}
				}
				return cmdEpicLog(a, epic, args[0], args[1:], file)
			}),
		}
		c.Flags().StringVar(&epic, "epic", "", "epic `slug` (default: the current initiative's, or the repo's only epic)")
		c.Flags().StringVar(&file, "file", "", "read the message from `path` instead of the arguments")
		return c
	})

	registerEpicSub(func(a *App) *cobra.Command {
		var epic, phases, file string
		c := &cobra.Command{
			Use:   "replan --phases 4,5 <message…>",
			Short: "Record a re-plan and mark the listed phases stale until reviewed",
			Long: "Logs why the plan changed to the epic's LOG.md and to each listed phase's LOG.md, and marks the\n" +
				"phases stale in EPIC.md. A stale phase can't get new assigns or fix work (prstk next and assign\n" +
				"refuse) until its specs are revised and `prstk epic reviewed <n> --note \"…\"` clears it. Work\n" +
				"already assigned keeps running: the command lists those workers so you can message them.",
			Args: cobra.ArbitraryArgs,
			RunE: a.runE(func(args []string) error {
				ns, err := parsePhaseList(phases)
				if err != nil {
					return err
				}
				return cmdEpicReplan(a, epic, ns, args, file)
			}),
		}
		c.Flags().StringVar(&epic, "epic", "", "epic `slug` (default: the current initiative's, or the repo's only epic)")
		c.Flags().StringVar(&phases, "phases", "", "comma-separated phase numbers to mark stale, e.g. 4,5 (required)")
		c.Flags().StringVar(&file, "file", "", "read the message from `path` instead of the arguments")
		return c
	})

	registerEpicSub(func(a *App) *cobra.Command {
		var note string
		c := &cobra.Command{
			Use:   "reviewed [<epic>] <n> --note \"…\"",
			Short: "Clear a stale phase after its specs were revised",
			Args:  cobra.RangeArgs(1, 2),
			RunE: a.runE(func(args []string) error {
				epic, rest := splitEpicArg(args, 1)
				return cmdEpicReviewed(a, epic, rest[0], note)
			}),
		}
		c.Flags().StringVar(&note, "note", "", "what you changed in the phase (required)")
		return c
	})
}

// parsePhaseList parses "4,5" into sorted, de-duplicated phase numbers.
func parsePhaseList(s string) ([]int, error) {
	var out []int
	seen := map[int]bool{}
	for _, f := range strings.Split(s, ",") {
		f = strings.TrimSpace(f)
		if f == "" {
			continue
		}
		n, err := strconv.Atoi(f)
		if err != nil || n < 1 {
			return nil, usageError{fmt.Sprintf("--phases: %q is not a phase number ≥ 1", f)}
		}
		if !seen[n] {
			seen[n] = true
			out = append(out, n)
		}
	}
	if len(out) == 0 {
		return nil, usageError{"--phases is required, e.g. --phases 4,5"}
	}
	sort.Ints(out)
	return out, nil
}

// epicMessage reads the message from the arguments or --file (exactly one).
func (a *App) epicMessage(msg []string, file string) (string, error) {
	if (len(msg) > 0) == (file != "") {
		return "", usageError{"give the message as arguments or with --file, not both and not neither"}
	}
	body := strings.Join(msg, " ")
	if file != "" {
		var err error
		if body, err = a.readSource(file); err != nil {
			return "", err
		}
	}
	if strings.TrimSpace(body) == "" {
		return "", usageError{"the message is empty"}
	}
	return body, nil
}

func cmdEpicLog(a *App, epicArg, typ string, msg []string, file string) error {
	switch typ {
	case "replan", "feedback", "note":
	default:
		return usageError{fmt.Sprintf("unknown log type %q (want replan, feedback or note)", typ)}
	}
	body, err := a.epicMessage(msg, file)
	if err != nil {
		return err
	}
	e, err := a.resolveEpic(epicArg)
	if err != nil {
		return err
	}
	return a.mutateEpic(e, func(e *plan.Epic) (string, error) {
		if err := e.AppendLog(typ, "director", body, a.Now()); err != nil {
			return "", err
		}
		return fmt.Sprintf("logged %s to %s", typ, e.LogPath()), nil
	})
}

func joinInts(ns []int) string {
	s := make([]string, len(ns))
	for i, n := range ns {
		s[i] = strconv.Itoa(n)
	}
	return strings.Join(s, ", ")
}

func cmdEpicReplan(a *App, epicArg string, phases []int, msg []string, file string) error {
	body, err := a.epicMessage(msg, file)
	if err != nil {
		return err
	}
	e, err := a.resolveEpic(epicArg)
	if err != nil {
		return err
	}
	return a.mutateEpic(e, func(e *plan.Epic) (string, error) {
		now := a.Now()
		if err := e.MarkStale(phases, body, now); err != nil {
			return "", err
		}
		noun := "phase"
		if len(phases) > 1 {
			noun = "phases"
		}
		epicEntry := fmt.Sprintf("%s %s marked stale\n\n%s", noun, joinInts(phases), strings.TrimSpace(body))
		if err := e.AppendLog("replan", "director", epicEntry, now); err != nil {
			return "", err
		}
		var out []string
		for _, n := range phases {
			dir, _, err := e.InitiativeDir(n)
			if err != nil {
				return "", err
			}
			reason := e.Phase(n).StaleReason
			var in *plan.Initiative
			if err := a.withInitiative(dir, func(i *plan.Initiative) error {
				in = i
				return i.AppendEntry(now, "replan", "director",
					fmt.Sprintf("marked stale by the epic %s re-plan (see its LOG.md): %s", e.Slug, reason))
			}); err != nil {
				return "", err
			}
			out = append(out, replanReport(n, in, reason))
		}
		return strings.Join(out, "\n"), nil
	})
}

// replanReport describes one newly stale phase: who is still working in it
// and which PRs are open.
func replanReport(n int, in *plan.Initiative, reason string) string {
	var b strings.Builder
	fmt.Fprintf(&b, "phase %d (%s) is stale: %s", n, in.Name, reason)
	var running, open []string
	for _, p := range in.PRs {
		switch {
		case p.Status.HoldsSlot():
			w := p.Worker
			if w == "" {
				w = "no worker recorded"
			}
			running = append(running, fmt.Sprintf("%s %s (%s)", p.ID, p.Status, w))
		case p.Status != plan.Merged && p.Status != plan.Abandoned:
			open = append(open, fmt.Sprintf("%s %s", p.ID, p.Status))
		}
	}
	if len(running) > 0 {
		fmt.Fprintf(&b, "\n  still holding a worker slot (they keep running; message them): %s", strings.Join(running, ", "))
	}
	if len(open) > 0 {
		fmt.Fprintf(&b, "\n  other open PRs: %s", strings.Join(open, ", "))
	}
	fmt.Fprintf(&b, "\n  new assigns and fix work here are blocked until prstk epic reviewed %d --note \"…\"", n)
	return b.String()
}

func cmdEpicReviewed(a *App, epicArg, nArg, note string) error {
	n, err := parsePhase(nArg)
	if err != nil {
		return err
	}
	note = strings.TrimSpace(note)
	if note == "" {
		return usageError{"--note is required: say what you changed in the phase"}
	}
	e, err := a.resolveEpic(epicArg)
	if err != nil {
		return err
	}
	return a.mutateEpic(e, func(e *plan.Epic) (string, error) {
		p := e.Phase(n)
		if p == nil {
			return "", fmt.Errorf("epic %s has no phase %d", e.Slug, n)
		}
		if !p.Stale {
			return "", fmt.Errorf("phase %d is not stale", n)
		}
		dir, _, err := e.InitiativeDir(n)
		if err != nil {
			return "", err
		}
		now := a.Now()
		// Validate under the phase lock; the phase LOG is written only when
		// the phase is clean.
		if err := a.withInitiative(dir, func(in *plan.Initiative) error {
			var msgs []string
			for _, i := range in.Validate(now) {
				if i.Error {
					msgs = append(msgs, i.String())
				}
			}
			if len(msgs) > 0 {
				return fmt.Errorf("phase %d doesn't validate; fix it first:\n%s", n, strings.Join(msgs, "\n"))
			}
			return in.AppendEntry(now, "reviewed", "director", note)
		}); err != nil {
			return "", err
		}
		if err := e.ClearStale(n); err != nil {
			return "", err
		}
		if err := e.AppendLog("reviewed", "director", fmt.Sprintf("phase %d reviewed\n\n%s", n, note), now); err != nil {
			return "", err
		}
		return fmt.Sprintf("phase %d reviewed; next and assign work in it again", n), nil
	})
}
