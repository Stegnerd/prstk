package render

import (
	"net/url"
	"strings"
	"time"

	"github.com/Stegnerd/prstk/internal/plan"
)

// ViewEpic is the epic page (PageOpts.View); its API serves EpicView.
const ViewEpic = "epic"

// BarSeg is one segment of a phase's progress bar. Key is one of merged,
// awaiting, review, progress, planned.
type BarSeg struct {
	Key   string `json:"key"`
	Label string `json:"label"`
	N     int    `json:"n"`
}

// EpicPhaseView is one row of the epic page.
type EpicPhaseView struct {
	Phase      int    `json:"phase"`
	Initiative string `json:"initiative"` // dir name under the repo dir
	Key        string `json:"key"`        // <repoKey>/<initiative dir>, the SSE key of its board
	Title      string `json:"title"`
	// Href is the phase's board (/i/…), or its archive page (/a/…) when Archived.
	Href     string `json:"href"`
	Archived bool   `json:"archived,omitempty"`
	// Anchor is the PR id in phase Phase-1 this phase stacks on ("" when unset
	// or for phase 1); AnchorPR is its GitHub number (0 until opened).
	Anchor      string `json:"anchor,omitempty"`
	AnchorPhase int    `json:"anchor_phase,omitempty"`
	AnchorPR    int    `json:"anchor_pr,omitempty"`
	AnchorHref  string `json:"anchor_href,omitempty"`
	// Bar counts PRs by board column; abandoned PRs are left out. Merged and
	// Total count the same PRs, so Merged/Total is the progress.
	Bar         []BarSeg  `json:"bar"`
	Merged      int       `json:"merged"`
	Total       int       `json:"total"`
	Stale       bool      `json:"stale,omitempty"`
	StaleReason string    `json:"stale_reason,omitempty"`
	StaleSince  time.Time `json:"stale_since,omitempty"`
	// Error is set when the phase's initiative can't be loaded.
	Error string `json:"error,omitempty"`
}

// EpicView is the epic page's data.
type EpicView struct {
	Key        string          `json:"key"` // <repoKey>/<slug>
	Slug       string          `json:"slug"`
	Repo       string          `json:"repo"`
	RepoKey    string          `json:"repo_key"`
	Base       string          `json:"base"`
	Goal       string          `json:"goal"`
	SlotsUsed  int             `json:"slots_used"`
	MaxWorkers int             `json:"max_workers"`
	Merged     int             `json:"merged"`
	Total      int             `json:"total"`
	Updated    time.Time       `json:"updated"`
	Phases     []EpicPhaseView `json:"phases"`
}

// barOrder is the progress bar's segment order, left to right.
var barOrder = []BarSeg{
	{Key: "merged", Label: "merged"},
	{Key: "awaiting", Label: "awaiting you"},
	{Key: "review", Label: "in review"},
	{Key: "progress", Label: "in progress"},
	{Key: "planned", Label: "planned"},
}

func barKey(s plan.Status) string {
	switch s {
	case plan.Merged:
		return "merged"
	case plan.AwaitingYou:
		return "awaiting"
	case plan.DirectorReview:
		return "review"
	case plan.InProgress, plan.Blocked, plan.ChangesRequested, plan.Fixing:
		return "progress"
	case plan.Planned, plan.FixPending:
		return "planned"
	}
	return "" // abandoned and unknown statuses
}

// EpicGoal is the text under EPIC.md's "## Goal" heading, up to the next
// heading; the generated phase block is never part of it.
func EpicGoal(body string) string {
	var out []string
	in := false
	for _, line := range strings.Split(body, "\n") {
		t := strings.TrimSpace(line)
		if strings.HasPrefix(t, "#") {
			if in {
				break
			}
			in = strings.EqualFold(strings.TrimSpace(strings.TrimLeft(t, "#")), "goal")
			continue
		}
		if in && !strings.HasPrefix(t, "<!--") {
			out = append(out, line)
		}
	}
	return strings.TrimSpace(strings.Join(out, "\n"))
}

func initiativeHref(repoKey, dir string, archived bool) string {
	p := "/i/"
	if archived {
		p = "/a/"
	}
	return p + url.PathEscape(repoKey) + "/" + url.PathEscape(dir) + "/"
}

// BuildEpic summarizes an epic for the board: its phases in order with PR
// counts per column, anchors and stale state. A phase that can't be loaded
// stays in the list with Error set.
func BuildEpic(e *plan.Epic, now time.Time) (EpicView, error) {
	v := EpicView{
		Key: e.RepoKey + "/" + e.Slug, Slug: e.Slug, Repo: e.Meta.Repo, RepoKey: e.RepoKey, Base: e.Meta.BaseBranch,
		Goal: EpicGoal(e.Body()), MaxWorkers: e.MaxWorkers(), Updated: now, Phases: []EpicPhaseView{},
	}
	for _, s := range e.Summaries() {
		pv := EpicPhaseView{
			Phase: s.Phase, Initiative: s.Initiative, Key: e.RepoKey + "/" + s.Initiative, Title: s.Title,
			Href: initiativeHref(e.RepoKey, s.Initiative, s.Archived), Archived: s.Archived, Bar: []BarSeg{},
			Stale: s.Stale, StaleReason: s.StaleReason, StaleSince: s.StaleSince,
		}
		if s.Err != nil {
			pv.Error = s.Err.Error()
		}
		n := map[string]int{}
		for st, c := range s.Counts {
			if k := barKey(st); k != "" {
				n[k] += c
			}
			// Archived phases are torn down: no workers, so no slots.
			if !s.Archived && st.HoldsSlot() {
				v.SlotsUsed += c
			}
		}
		for _, seg := range barOrder {
			seg.N = n[seg.Key]
			pv.Bar = append(pv.Bar, seg)
		}
		pv.Merged, pv.Total = s.Merged, s.Total
		v.Merged += s.Merged
		v.Total += s.Total
		if s.Phase > 1 && s.Anchor != "" {
			pv.Anchor, pv.AnchorPhase = s.Anchor, s.Phase-1
			if prev, err := e.LoadPhase(s.Phase - 1); err == nil {
				if a := prev.PR(s.Anchor); a != nil {
					pv.AnchorPR = a.PRNumber
				}
				pv.AnchorHref = initiativeHref(e.RepoKey, prev.Name, prev.Archived()) + "pr/" + url.PathEscape(s.Anchor) + "/"
			}
		}
		v.Phases = append(v.Phases, pv)
	}
	return v, nil
}

// BoardEpic is the epic line in a phase board's header.
type BoardEpic struct {
	Slug   string `json:"slug"`
	Phase  int    `json:"phase"`
	Phases int    `json:"phases"` // phase count; 0 when EPIC.md can't be read
	Href   string `json:"href"`   // the epic page; "" when EPIC.md can't be read
	// Anchor is the PR id in phase Phase-1 this phase stacks on.
	Anchor      string `json:"anchor,omitempty"`
	AnchorPhase int    `json:"anchor_phase,omitempty"`
	AnchorHref  string `json:"anchor_href,omitempty"`
}

// buildBoardEpic is nil for an initiative outside an epic.
func buildBoardEpic(in *plan.Initiative) *BoardEpic {
	if !in.InEpic() {
		return nil
	}
	be := &BoardEpic{Slug: in.Meta.Epic, Phase: in.Meta.Phase}
	e, err := in.Epic()
	if err != nil {
		return be
	}
	be.Phases = len(e.Meta.Phases)
	be.Href = "/e/" + url.PathEscape(e.RepoKey) + "/" + url.PathEscape(e.Slug) + "/"
	if in.Meta.Phase > 1 && in.Meta.Anchor != "" {
		be.Anchor, be.AnchorPhase = in.Meta.Anchor, in.Meta.Phase-1
		if p := e.Phase(in.Meta.Phase - 1); p != nil {
			_, archived, _ := e.InitiativeDir(p.Phase)
			be.AnchorHref = initiativeHref(e.RepoKey, p.Initiative, archived) + "pr/" + url.PathEscape(in.Meta.Anchor) + "/"
		}
	}
	return be
}
