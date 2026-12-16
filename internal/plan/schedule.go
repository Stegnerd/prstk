package plan

import (
	"fmt"
	"slices"
	"sort"
)

// IsReady is the derived *ready* status (§5).
func (in *Initiative) IsReady(p *Spec) bool {
	if p.Status != Planned {
		return false
	}
	return in.parentAllowsStart(p)
}

// parentAllowsStart: no upstream, upstream passed review, or early_start
// with upstream ≥ in-progress. The upstream of a root of phase n ≥ 2 is the
// anchor in phase n-1 (see AnchorOf): an unset, missing or abandoned anchor
// never allows a start, and a landed one (merged, or its phase archived)
// always does.
func (in *Initiative) parentAllowsStart(p *Spec) bool {
	if p.Parent == "" {
		ra := in.AnchorOf(p)
		switch {
		case ra == nil:
			return true
		case ra.Spec == nil || ra.Spec.Status == Abandoned:
			return false
		case ra.Landed:
			return true
		}
		return ra.Spec.Status.PassedReview() || (p.EarlyStart && ra.Spec.Status.Started())
	}
	par := in.PR(p.Parent)
	if par == nil {
		return false
	}
	if par.Status.PassedReview() {
		return true
	}
	return p.EarlyStart && par.Status.Started()
}

// RootAnchor is what a root PR of phase n ≥ 2 stacks on: the anchor PR in
// phase n-1.
type RootAnchor struct {
	Phase  int         // n-1
	ID     string      // PLAN.md anchor ("" when unset)
	Spec   *Spec       // nil when unset, missing, or phase n-1 can't load
	Prev   *Initiative // phase n-1 (nil when it can't load)
	Landed bool        // the anchor is merged, or phase n-1 is archived
	Err    error       // loading phase n-1 or finding the anchor failed
}

// Live reports whether p still stacks on the anchor's branch: the anchor
// exists, isn't abandoned and hasn't landed.
func (r *RootAnchor) Live() bool {
	return r != nil && r.Spec != nil && !r.Landed && r.Spec.Status != Abandoned
}

// Ref is "<phase>/<id>", e.g. "1/03".
func (r *RootAnchor) Ref() string { return fmt.Sprintf("%d/%s", r.Phase, r.ID) }

// Problem explains why a root can't start on this anchor ("" when it can
// as far as the anchor is concerned): the anchor is unset, missing or
// abandoned.
func (r *RootAnchor) Problem(in *Initiative) string {
	switch {
	case r.ID == "":
		return fmt.Sprintf("phase %d has no anchor; prstk epic anchor %s %d <id>", r.Phase+1, in.Meta.Epic, r.Phase+1)
	case r.Err != nil:
		return r.Err.Error()
	case r.Spec.Status == Abandoned:
		return fmt.Sprintf("anchor %s is abandoned; re-anchor phase %d (prstk epic anchor %s %d <id>)", r.Ref(), r.Phase+1, in.Meta.Epic, r.Phase+1)
	}
	return ""
}

// AnchorOf returns the anchor p stacks on when p is a root (no parent) of
// phase n ≥ 2 of an epic; nil otherwise.
func (in *Initiative) AnchorOf(p *Spec) *RootAnchor {
	if p.Parent != "" || !in.InEpic() || in.Meta.Phase < 2 {
		return nil
	}
	r := &RootAnchor{Phase: in.Meta.Phase - 1, ID: in.Meta.Anchor}
	r.Spec, r.Prev, r.Err = in.Anchor()
	if r.Spec == nil && r.Err == nil && r.ID != "" {
		r.Err = fmt.Errorf("anchor %s can't be found", r.Ref())
	}
	if r.Spec != nil {
		r.Landed = r.Spec.Status == Merged || (r.Prev != nil && r.Prev.Archived())
	}
	return r
}

// Descendants returns all descendants of id in parent-first (preorder) order.
func (in *Initiative) Descendants(id string) []*Spec {
	var out []*Spec
	var walk func(string, map[string]bool)
	walk = func(pid string, seen map[string]bool) {
		for _, c := range in.Children(pid) {
			if seen[c.ID] {
				continue // cycle guard
			}
			seen[c.ID] = true
			out = append(out, c)
			walk(c.ID, seen)
		}
	}
	walk(id, map[string]bool{id: true})
	return out
}

// CriticalPath is the number of non-merged, non-abandoned descendants.
func (in *Initiative) CriticalPath(id string) int {
	n := 0
	for _, d := range in.Descendants(id) {
		if d.Status != Merged && d.Status != Abandoned {
			n++
		}
	}
	return n
}

// Roots are PRs with no parent or a missing parent, by id.
func (in *Initiative) Roots() []*Spec {
	var out []*Spec
	for _, p := range in.PRs {
		if p.Parent == "" || in.PR(p.Parent) == nil {
			out = append(out, p)
		}
	}
	return out
}

// SlotsUsed counts this initiative's slot-holding PRs.
func (in *Initiative) SlotsUsed() int {
	n := 0
	for _, p := range in.PRs {
		if p.Status.HoldsSlot() {
			n++
		}
	}
	return n
}

// EpicSlots is slots used and the cap across the epic (or this initiative
// alone when not in an epic). In an epic it counts the slot-holding PRs of
// every active phase (archived phases count 0; this initiative counts with
// its in-memory state) against Epic.MaxWorkers. A missing epic or an
// unloadable phase is an error, and callers fail closed.
func (in *Initiative) EpicSlots() (used, max int, err error) {
	if !in.InEpic() {
		return in.SlotsUsed(), in.MaxWorkers(), nil
	}
	e, err := in.Epic()
	if err != nil {
		return in.SlotsUsed(), in.MaxWorkers(), err
	}
	used, err = e.slotsUsed(in)
	return used, e.MaxWorkers(), err
}

// SlotsUsed counts slot-holding PRs across the epic's active phases.
func (e *Epic) SlotsUsed() (int, error) { return e.slotsUsed(nil) }

// slotsUsed counts slot-holding PRs across the active phases, using self
// (when not nil and active) in place of its copy on disk.
func (e *Epic) slotsUsed(self *Initiative) (used int, err error) {
	counted := false
	for _, ph := range e.Meta.Phases {
		if self != nil && ph.Initiative == self.Name {
			counted = true
			if !self.Archived() {
				used += self.SlotsUsed()
			}
			continue
		}
		dir, archived, err := e.InitiativeDir(ph.Phase)
		if err != nil {
			return used, err
		}
		if archived {
			continue
		}
		o, err := LoadInitiative(dir)
		if err != nil {
			return used, fmt.Errorf("phase %d: %w", ph.Phase, err)
		}
		used += o.SlotsUsed()
	}
	if self != nil && !counted && !self.Archived() {
		used += self.SlotsUsed()
	}
	return used, nil
}

// SlotsText is "<used>/<max> used", plus " across epic <slug>" in an epic.
// When the epic count fails it falls back to this initiative's own count.
func (in *Initiative) SlotsText() string {
	used, max, err := in.EpicSlots()
	if in.InEpic() && err == nil {
		return fmt.Sprintf("%d/%d used across epic %s", used, max, in.Meta.Epic)
	}
	return fmt.Sprintf("%d/%d used", used, max)
}

// Candidate is one line of `prstk next`.
type Candidate struct {
	ID       string `json:"id"`
	Title    string `json:"title"`
	Kind     string `json:"kind"` // "fix" or "new"
	Model    string `json:"model"`
	Critical int    `json:"critical_path"`
}

// Next implements §7. A candidate that conflicts_with a PR currently holding a
// slot (or one already picked in this round) is deferred so siblings touching
// the same files never run at the same time. In an epic, free slots are
// counted across the epic (EpicSlots); if that count fails, nothing is free.
func (in *Initiative) Next() (cands []Candidate, free int) {
	used, limit, err := in.EpicSlots()
	if err != nil {
		return nil, 0
	}
	free = limit - used
	if free <= 0 {
		return nil, max(free, 0)
	}
	// A stale phase (or one whose epic is missing) offers nothing; see
	// PhaseGate.
	if in.PhaseGate() != nil {
		return nil, free
	}
	active := map[string]bool{}
	for _, p := range in.PRs {
		if p.Status.HoldsSlot() {
			active[p.ID] = true
		}
	}
	var fixes, ready []*Spec
	for _, p := range in.PRs {
		switch {
		case p.Status == FixPending:
			fixes = append(fixes, p)
		case in.IsReady(p):
			ready = append(ready, p)
		}
	}
	sort.SliceStable(ready, func(i, j int) bool {
		ci, cj := in.CriticalPath(ready[i].ID), in.CriticalPath(ready[j].ID)
		if ci != cj {
			return ci > cj
		}
		return ready[i].ID < ready[j].ID
	})
	pick := func(p *Spec, kind string) {
		if len(cands) >= free {
			return
		}
		for _, c := range p.ConflictsWith {
			if active[c] {
				return
			}
		}
		active[p.ID] = true
		cands = append(cands, Candidate{ID: p.ID, Title: p.Title, Kind: kind, Model: p.Model, Critical: in.CriticalPath(p.ID)})
	}
	for _, p := range fixes {
		pick(p, "fix")
	}
	for _, p := range ready {
		pick(p, "new")
	}
	return cands, free
}

// ConflictBlocker returns the id of an active PR that p conflicts with, if any.
func (in *Initiative) ConflictBlocker(p *Spec) string {
	for _, c := range p.ConflictsWith {
		if o := in.PR(c); o != nil && o.Status.HoldsSlot() && o.ID != p.ID {
			return o.ID
		}
	}
	return ""
}

// BaseFor is the GitHub base branch for p: its parent's branch, or the
// initiative base when it has no parent or the parent is merged. A root of
// phase n ≥ 2 targets the anchor's branch while the anchor is live (not
// merged, not abandoned, phase n-1 not archived).
func (in *Initiative) BaseFor(p *Spec) string {
	if p.Parent != "" {
		if par := in.PR(p.Parent); par != nil && par.Status != Merged {
			return par.Branch
		}
	} else if ra := in.AnchorOf(p); ra.Live() {
		return ra.Spec.Branch
	}
	return in.Meta.BaseBranch
}

// TreeOrder returns PRs in preorder (roots by id, children by id), with depth.
func (in *Initiative) TreeOrder(includeAbandoned bool) (order []*Spec, depth map[string]int) {
	depth = map[string]int{}
	seen := map[string]bool{}
	var walk func(p *Spec, d int)
	walk = func(p *Spec, d int) {
		if seen[p.ID] || (!includeAbandoned && p.Status == Abandoned) {
			return
		}
		seen[p.ID] = true
		order = append(order, p)
		depth[p.ID] = d
		for _, c := range in.Children(p.ID) {
			walk(c, d+1)
		}
	}
	for _, r := range in.Roots() {
		walk(r, 0)
	}
	// anything unreachable (cycles) goes last at depth 0
	for _, p := range in.PRs {
		if !seen[p.ID] && (includeAbandoned || p.Status != Abandoned) {
			seen[p.ID] = true
			order = append(order, p)
			depth[p.ID] = 0
		}
	}
	return order, depth
}

// Paths returns every root-to-leaf path (non-abandoned), in tree order.
func (in *Initiative) Paths() [][]*Spec {
	var out [][]*Spec
	var walk func(p *Spec, path []*Spec, seen map[string]bool)
	walk = func(p *Spec, path []*Spec, seen map[string]bool) {
		if seen[p.ID] {
			return
		}
		seen[p.ID] = true
		path = append(slices.Clone(path), p)
		var kids []*Spec
		for _, c := range in.Children(p.ID) {
			if c.Status != Abandoned {
				kids = append(kids, c)
			}
		}
		if len(kids) == 0 {
			out = append(out, path)
		}
		for _, c := range kids {
			walk(c, path, seen)
		}
		delete(seen, p.ID)
	}
	for _, r := range in.Roots() {
		if r.Status != Abandoned {
			walk(r, nil, map[string]bool{})
		}
	}
	return out
}
