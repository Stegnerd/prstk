package plan

import (
	"fmt"
	"sort"
	"strings"
	"time"
)

// maxStaleReason caps stale_reason; the full message lives in the LOGs.
const maxStaleReason = 120

// StaleReason turns a replan message into stale_reason: its first non-empty
// line (leading '#' of a heading dropped), trimmed to about 120 characters.
func StaleReason(msg string) string {
	for _, l := range strings.Split(strings.ReplaceAll(msg, "\r\n", "\n"), "\n") {
		l = strings.TrimSpace(strings.TrimLeft(strings.TrimSpace(l), "#"))
		if l == "" {
			continue
		}
		if r := []rune(l); len(r) > maxStaleReason {
			l = strings.TrimSpace(string(r[:maxStaleReason-1])) + "…"
		}
		return l
	}
	return ""
}

// phaseDone reports whether every non-abandoned PR of the phase has merged
// (and there is at least one), so a replan has nothing left to hold back.
func phaseDone(in *Initiative) bool {
	merged := 0
	for _, p := range in.PRs {
		switch p.Status {
		case Abandoned:
		case Merged:
			merged++
		default:
			return false
		}
	}
	return merged > 0
}

// MarkStale marks the listed phases stale (new assigns and fix work in them
// are refused until ClearStale) and saves EPIC.md. It refuses an empty list,
// an unknown phase, and a phase that is archived or fully merged, and then
// changes nothing. Re-marking a stale phase updates its reason and keeps the
// original stale_since. The reason is trimmed with StaleReason.
func (e *Epic) MarkStale(phases []int, reason string, now time.Time) error {
	if len(phases) == 0 {
		return fmt.Errorf("no phases to mark stale")
	}
	reason = StaleReason(reason)
	if reason == "" {
		return fmt.Errorf("a stale reason is required")
	}
	for _, n := range phases {
		if e.Phase(n) == nil {
			return fmt.Errorf("epic %s has no phase %d", e.Slug, n)
		}
		_, archived, err := e.InitiativeDir(n)
		if err != nil {
			return err
		}
		if archived {
			return fmt.Errorf("phase %d is archived; nothing left to replan", n)
		}
		in, err := e.LoadPhase(n)
		if err != nil {
			return err
		}
		if phaseDone(in) {
			return fmt.Errorf("phase %d is already merged; nothing left to replan", n)
		}
	}
	for _, n := range phases {
		p := e.Phase(n)
		if !p.Stale || p.StaleSince.IsZero() {
			p.StaleSince = now
		}
		p.Stale, p.StaleReason = true, reason
	}
	return e.Save()
}

// ClearStale clears phase n's stale flag, since and reason, and saves
// EPIC.md. It refuses an unknown phase or one that isn't stale.
func (e *Epic) ClearStale(phase int) error {
	p := e.Phase(phase)
	if p == nil {
		return fmt.Errorf("epic %s has no phase %d", e.Slug, phase)
	}
	if !p.Stale {
		return fmt.Errorf("phase %d is not stale", phase)
	}
	p.Stale, p.StaleSince, p.StaleReason = false, time.Time{}, ""
	return e.Save()
}

// StalePhases lists the numbers of the stale phases, ascending.
func (e *Epic) StalePhases() []int {
	var out []int
	for _, p := range e.Meta.Phases {
		if p.Stale {
			out = append(out, p.Phase)
		}
	}
	sort.Ints(out)
	return out
}

// staleIssues is the warning `prstk validate` prints inside a stale phase.
// A missing epic is already an error from epicIssues, an archived phase is
// never gated.
func (in *Initiative) staleIssues() []Issue {
	if !in.InEpic() || in.Archived() {
		return nil
	}
	e, err := in.Epic()
	if err != nil {
		return nil
	}
	p := e.PhaseOf(in.Name)
	if p == nil || !p.Stale {
		return nil
	}
	reason := strings.TrimSpace(p.StaleReason)
	if reason == "" {
		reason = "no reason recorded"
	}
	return []Issue{{Msg: fmt.Sprintf("phase %d is stale since %s (%s); revise its specs, then prstk epic reviewed %d",
		p.Phase, p.StaleSince.Local().Format("2006-01-02 15:04"), reason, p.Phase)}}
}
