package render

import (
	"fmt"
	"strings"
	"time"

	"github.com/Stegnerd/prstk/internal/plan"
)

// HandoffRecordLine is the last line of every handoff summary.
const HandoffRecordLine = "The plan files are the record; this file is only a summary."

const (
	handoffNotesHeading = "## Director notes"
	handoffReadHeading  = "## Read first"
)

// HandoffOpts configures Handoff.
type HandoffOpts struct {
	// Point is the allowed point a HANDOFF.md is written at. Empty builds the
	// live summary that --print and --hook show.
	Point plan.HandoffPointKind
	Now   time.Time
	// Notes are the director's notes, copied verbatim under "## Director
	// notes". The section is left out when Notes is blank.
	Notes string
	// Saved is the line about the saved HANDOFF.md ("no handoff written", or
	// "notes written <time>; N LOG entries since"). Live summaries only.
	Saved string
}

// Handoff builds the handoff summary markdown: the header, the PR table,
// what waits on the human, what comes next, the director's notes and the
// files to read first. It is built from the initiative's current state, so
// the same builder serves HANDOFF.md and the live views.
func Handoff(in *plan.Initiative, o HandoffOpts) string {
	var b strings.Builder
	now := o.Now
	fmt.Fprintf(&b, "# Handoff: %s\n\n", in.Name)
	fmt.Fprintf(&b, "- Initiative: %s (%s) · base `%s` · max_workers %d\n", in.Meta.Initiative, in.Meta.Repo, in.Meta.BaseBranch, in.MaxWorkers())
	if o.Point != "" {
		fmt.Fprintf(&b, "- Point: %s · written %s\n", o.Point, now.Format("2006-01-02 15:04"))
	} else {
		fmt.Fprintf(&b, "- Live state as of %s\n", now.Format("2006-01-02 15:04"))
	}
	if o.Saved != "" {
		fmt.Fprintf(&b, "- Handoff: %s\n", o.Saved)
	}

	// ---- PRs ----
	b.WriteString("\n## PRs\n\n")
	order, _ := in.TreeOrder(false)
	var merged, abandoned []string
	var rows []*plan.Spec
	for _, p := range order {
		if p.Status == plan.Merged {
			merged = append(merged, prLabel(p))
		} else {
			rows = append(rows, p)
		}
	}
	for _, p := range in.PRs {
		if p.Status == plan.Abandoned {
			abandoned = append(abandoned, prLabel(p))
		}
	}
	if len(rows) > 0 {
		b.WriteString("| PR | Title | Parent | Status | GitHub | Verdict | Worker |\n|---|---|---|---|---|---|---|\n")
		for _, p := range rows {
			parent := p.Parent
			if parent == "" {
				parent = in.Meta.BaseBranch
			}
			st := DisplayStatus(in, p)
			if p.Status == plan.Blocked && p.BlockedReason != "" {
				st += ": " + p.BlockedReason
			}
			st += " (" + plan.Ago(now, p.StatusSince) + ")"
			gh := ""
			if p.PRNumber > 0 {
				gh = fmt.Sprintf("#%d", p.PRNumber)
			}
			verdict := ""
			if n, v := p.LatestDirectorVerdict(); n > 0 {
				verdict = fmt.Sprintf("r%d %s", n, v)
			}
			fmt.Fprintf(&b, "| %s | %s | %s | %s | %s | %s | %s |\n", p.ID, esc(p.Title), parent, esc(st), gh, esc(verdict), p.Worker)
		}
	}
	if len(merged) > 0 {
		fmt.Fprintf(&b, "\nmerged: %s\n", strings.Join(merged, ", "))
	}
	if len(abandoned) > 0 {
		fmt.Fprintf(&b, "\nabandoned: %s\n", strings.Join(abandoned, ", "))
	}

	// ---- Waiting on the human ----
	b.WriteString("\n## Waiting on the human\n\n")
	waiting := 0
	for _, p := range order {
		if p.Status != plan.AwaitingYou {
			continue
		}
		waiting++
		item := prLabel(p) + " " + p.Title
		if after := MergeAfter(in, p); after != "" {
			item += " · ⏳ merge after " + after
		}
		fmt.Fprintf(&b, "- %s\n", item)
	}
	if waiting == 0 {
		b.WriteString("nothing\n")
	}

	// ---- Next ----
	b.WriteString("\n## Next\n\n")
	b.WriteString("`prstk next` prints:\n\n")
	for _, l := range nextLines(in) {
		fmt.Fprintf(&b, "- %s\n", l)
	}
	var fixes []string
	for _, p := range order {
		if p.Status != plan.FixPending {
			continue
		}
		why := "feedback: see ## Review: " + in.Config.ReviewerName()
		if strings.HasPrefix(p.BlockedReason, "merge conflict") {
			why = p.BlockedReason
		} else if p.BlockedReason != "" {
			why += " (" + p.BlockedReason + ")"
		}
		fixes = append(fixes, fmt.Sprintf("- fix-pending %s %s: %s\n", p.ID, p.Title, why))
	}
	if len(fixes) > 0 {
		b.WriteString("\n")
		for _, f := range fixes {
			b.WriteString(f)
		}
	}

	// ---- Director notes ----
	if n := trimNotes(o.Notes); n != "" {
		fmt.Fprintf(&b, "\n%s\n\n%s\n", handoffNotesHeading, n)
	}

	// ---- Read first ----
	fmt.Fprintf(&b, "\n%s\n\n", handoffReadHeading)
	fmt.Fprintf(&b, "- %s\n- %s\n", in.PlanPath(), in.LogPath())
	for _, p := range in.PRs {
		if p.Status != plan.Merged && p.Status != plan.Abandoned {
			fmt.Fprintf(&b, "- %s\n", p.SpecPath())
		}
	}
	fmt.Fprintf(&b, "\n%s\n", HandoffRecordLine)
	return b.String()
}

// HandoffNotes extracts the "## Director notes" body from a saved
// HANDOFF.md, or "" when it has none. The notes are verbatim text that may
// itself hold "## " headings, so the section runs to the "## Read first"
// heading prstk writes after it.
func HandoffNotes(saved string) string {
	saved = strings.ReplaceAll(saved, "\r\n", "\n")
	start := strings.Index(saved, "\n"+handoffNotesHeading+"\n")
	if start < 0 {
		return ""
	}
	rest := saved[start+len(handoffNotesHeading)+2:]
	end := strings.LastIndex(rest, "\n"+handoffReadHeading+"\n")
	if end < 0 {
		return ""
	}
	return trimNotes(rest[:end])
}

// trimNotes drops leading blank lines and trailing whitespace, leaving the
// text between them as written (indentation included).
func trimNotes(s string) string {
	s = strings.ReplaceAll(s, "\r\n", "\n")
	if strings.TrimSpace(s) == "" {
		return ""
	}
	return strings.TrimRight(strings.TrimLeft(s, "\n"), " \t\n")
}

// prLabel is "01 #23" for a PR with a GitHub number, else just the id.
func prLabel(p *plan.Spec) string {
	if p.PRNumber > 0 {
		return fmt.Sprintf("%s #%d", p.ID, p.PRNumber)
	}
	return p.ID
}

// nextLines is what `prstk next` prints now, one entry per line.
func nextLines(in *plan.Initiative) []string {
	cands, free := in.Next()
	if len(cands) == 0 {
		why := "nothing ready"
		if free == 0 {
			why = "no free slots"
		}
		used, cap := in.SlotsUsed(), in.MaxWorkers()
		if eu, ec, ok := epicSlots(in); ok {
			used, cap = eu, ec
		}
		return []string{fmt.Sprintf("none · %s (%d/%d used)", why, used, cap)}
	}
	var out []string
	for _, c := range cands {
		out = append(out, fmt.Sprintf("%s %s · %s · %s · critical path %d", c.ID, in.PR(c.ID).Slug, c.Kind, c.Model, c.Critical))
	}
	return out
}

// epicSlots is the epic-wide slot count and cap for an initiative in an
// epic: the slots held across the epic's active phases and the epic's
// max_workers. ok is false outside an epic or when the epic won't load.
func epicSlots(in *plan.Initiative) (used, cap int, ok bool) {
	if !in.InEpic() {
		return 0, 0, false
	}
	e, err := in.Epic()
	if err != nil {
		return 0, 0, false
	}
	for _, p := range e.Meta.Phases {
		if _, archived, err := e.InitiativeDir(p.Phase); err != nil || archived {
			continue
		}
		ph, err := e.LoadPhase(p.Phase)
		if err != nil {
			continue
		}
		used += ph.SlotsUsed()
	}
	return used, e.MaxWorkers(), true
}

// ---- epic handoff ----

// EpicHandoff builds an epic's HANDOFF.md: the header, EPIC.md's Goal,
// Non-goals and Cross-phase decisions verbatim, the phase table, the warnings
// of every phase, the epic LOG since the last epic handoff, then the
// director's notes. phases are the loaded phase initiatives.
func EpicHandoff(e *plan.Epic, phases []*plan.Initiative, log []plan.LogEntry, notes string, now time.Time) string {
	return epicHandoff(e, phases, log, notes, now, "written")
}

// EpicHandoffLive is the same view for `epic handoff --print`: it says it is
// the live state, not a written handoff.
func EpicHandoffLive(e *plan.Epic, phases []*plan.Initiative, log []plan.LogEntry, notes string, now time.Time) string {
	return epicHandoff(e, phases, log, notes, now, "live state as of")
}

func epicHandoff(e *plan.Epic, phases []*plan.Initiative, log []plan.LogEntry, notes string, now time.Time, when string) string {
	var b strings.Builder
	fmt.Fprintf(&b, "# Epic handoff: %s\n\n", e.Slug)
	fmt.Fprintf(&b, "- Epic: %s (%s) · base `%s` · max_workers %d\n", e.Slug, e.Meta.Repo, e.Meta.BaseBranch, e.MaxWorkers())
	fmt.Fprintf(&b, "- Point: planning · %s %s\n", when, now.Format("2006-01-02 15:04"))
	fmt.Fprintf(&b, "- EPIC.md: %s\n", e.EpicPath())

	for _, sec := range []string{"Goal", "Non-goals", "Cross-phase decisions"} {
		txt := plan.EpicSection(e.Body(), sec)
		if txt == "" {
			txt = "_empty_"
		}
		fmt.Fprintf(&b, "\n## %s\n\n%s\n", sec, txt)
	}

	b.WriteString("\n## Phases\n\n")
	b.WriteString(epicPhaseTable(e, phases))

	var warns []string
	for _, in := range phases {
		for _, is := range in.Validate(now) {
			if is.Error || strings.HasPrefix(is.Msg, fmt.Sprintf("phase %d has no anchor", in.Meta.Phase)) {
				continue
			}
			msg := is.Msg
			if is.PR != "" {
				msg = is.PR + ": " + msg
			}
			warns = append(warns, fmt.Sprintf("phase %d: %s", in.Meta.Phase, msg))
		}
	}
	if len(warns) > 0 {
		b.WriteString("\n## Warnings\n\n")
		for _, w := range warns {
			fmt.Fprintf(&b, "- %s\n", w)
		}
	}

	b.WriteString("\n## Epic LOG since the last epic handoff\n\n")
	n := 0
	start := 0
	for i := len(log) - 1; i >= 0; i-- {
		if log[i].Type == "handoff" {
			start = i + 1
			break
		}
	}
	for _, le := range log[start:] {
		if le.Type == "handoff" {
			continue
		}
		n++
		at := "?"
		if !le.At.IsZero() {
			at = le.At.Format("2006-01-02 15:04")
		}
		line := fmt.Sprintf("- %s · %s · %s", at, le.Type, le.By)
		if le.Body != "" {
			line += ": " + strings.Join(strings.Fields(le.Body), " ")
		}
		b.WriteString(line + "\n")
	}
	if n == 0 {
		b.WriteString("nothing\n")
	}

	if t := trimNotes(notes); t != "" {
		fmt.Fprintf(&b, "\n%s\n\n%s\n", handoffNotesHeading, t)
	}

	fmt.Fprintf(&b, "\n%s\n\n- %s\n- %s\n", handoffReadHeading, e.EpicPath(), e.LogPath())
	for _, in := range phases {
		fmt.Fprintf(&b, "- %s\n", in.PlanPath())
	}
	fmt.Fprintf(&b, "\n%s\n", HandoffRecordLine)
	return b.String()
}

// EpicSummary is the short epic context a phase handoff carries: the Goal,
// the Cross-phase decisions and the phase table.
func EpicSummary(e *plan.Epic, phases []*plan.Initiative) string {
	var b strings.Builder
	fmt.Fprintf(&b, "## Epic: %s\n\n", e.Slug)
	for _, sec := range []string{"Goal", "Cross-phase decisions"} {
		if txt := plan.EpicSection(e.Body(), sec); txt != "" {
			fmt.Fprintf(&b, "**%s**\n\n%s\n\n", sec, txt)
		}
	}
	b.WriteString(epicPhaseTable(e, phases))
	fmt.Fprintf(&b, "\nEPIC.md: %s\n", e.EpicPath())
	return b.String()
}

// epicPhaseTable is the phase table: one row per EPIC.md phase, with the
// anchor and PR count read from the matching loaded initiative.
func epicPhaseTable(e *plan.Epic, phases []*plan.Initiative) string {
	var b strings.Builder
	if len(e.Meta.Phases) == 0 {
		return "no phases\n"
	}
	b.WriteString("| Phase | Initiative | Title | Anchor | PRs |\n|---|---|---|---|---|\n")
	for _, p := range e.Meta.Phases {
		anchor, prs := "?", "missing"
		for _, in := range phases {
			if in != nil && in.Name == p.Initiative {
				anchor, prs = in.Meta.Anchor, fmt.Sprintf("%d", len(in.PRs))
				if anchor == "" {
					anchor = "-"
				}
				break
			}
		}
		fmt.Fprintf(&b, "| %d | %s | %s | %s | %s |\n", p.Phase, esc(p.Initiative), esc(p.Title), esc(anchor), prs)
	}
	return b.String()
}
