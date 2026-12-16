package plan

import (
	"os"
	"path/filepath"
	"testing"
)

// setPR rewrites one PR's status (and early_start) in dir.
func (f *epicFixture) setPR(in *Initiative, id string, st Status, early bool) *Initiative {
	f.t.Helper()
	in = f.load(in.Dir)
	p := in.PR(id)
	p.Status, p.EarlyStart = st, early
	if st.NeedsPR() && p.PRNumber == 0 {
		p.PRNumber = 1
	}
	if err := p.Save(); err != nil {
		f.t.Fatal(err)
	}
	return f.load(in.Dir)
}

func (f *epicFixture) archive(in *Initiative) {
	f.t.Helper()
	os.MkdirAll(ArchiveRoot(f.repoDir), 0o755)
	if err := os.Rename(in.Dir, ArchivePath(f.repoDir, in.Name)); err != nil {
		f.t.Fatal(err)
	}
}

func TestPhaseRootWaitsForAnchorReview(t *testing.T) {
	f := newEpicFixture(t)
	p1 := f.phase(1, "", "01::merged", "02:01:in-progress")
	p2 := f.phase(2, "02", "01::planned", "02:01:planned")
	root := p2.PR("01")
	if p2.IsReady(root) {
		t.Fatal("root ready while the anchor is in progress")
	}
	if got := p2.BaseFor(root); got != "b/02" {
		t.Fatalf("base %q, want the anchor branch", got)
	}
	if c, _ := p2.Next(); len(c) != 0 {
		t.Fatalf("next offered %v", c)
	}
	for _, st := range []Status{DirectorReview, ChangesRequested, Blocked} {
		f.setPR(p1, "02", st, false)
		if p2 = f.load(p2.Dir); p2.IsReady(p2.PR("01")) {
			t.Fatalf("root ready with the anchor %s", st)
		}
	}
	f.setPR(p1, "02", AwaitingYou, false)
	p2 = f.load(p2.Dir)
	if !p2.IsReady(p2.PR("01")) || p2.IsReady(p2.PR("02")) {
		t.Fatal("root should be ready once the anchor passes review (and only the root)")
	}
	if c, _ := p2.Next(); len(c) != 1 || c[0].ID != "01" {
		t.Fatalf("next: %v", c)
	}
	if got := p2.BaseFor(p2.PR("01")); got != "b/02" {
		t.Fatalf("base %q", got)
	}
	// a child inside phase 2 still stacks on its own parent
	if got := p2.BaseFor(p2.PR("02")); got != "b/01" {
		t.Fatalf("child base %q", got)
	}
	// merged anchor: base is the epic base
	f.setPR(p1, "02", Merged, false)
	p2 = f.load(p2.Dir)
	if !p2.IsReady(p2.PR("01")) || p2.BaseFor(p2.PR("01")) != "main" {
		t.Fatalf("merged anchor: ready %v base %q", p2.IsReady(p2.PR("01")), p2.BaseFor(p2.PR("01")))
	}
	if ra := p2.AnchorOf(p2.PR("01")); ra == nil || !ra.Landed || ra.Live() || ra.Ref() != "1/02" {
		t.Fatalf("anchor: %+v", ra)
	}
	if p2.AnchorOf(p2.PR("02")) != nil || p1.AnchorOf(p1.PR("01")) != nil {
		t.Fatal("AnchorOf is only for roots of phase ≥ 2")
	}
}

func TestPhaseRootEarlyStart(t *testing.T) {
	f := newEpicFixture(t)
	p1 := f.phase(1, "", "01::planned")
	p2 := f.phase(2, "01", "01::planned")
	p2 = f.setPR(p2, "01", Planned, true)
	if p2.IsReady(p2.PR("01")) {
		t.Fatal("early_start root ready before the anchor started")
	}
	f.setPR(p1, "01", InProgress, false)
	if p2 = f.load(p2.Dir); !p2.IsReady(p2.PR("01")) {
		t.Fatal("early_start root should be ready once the anchor started")
	}
	// without early_start it still waits
	p2 = f.setPR(p2, "01", Planned, false)
	if p2.IsReady(p2.PR("01")) {
		t.Fatal("root without early_start ready on an in-progress anchor")
	}
}

func TestPhaseRootWithoutUsableAnchor(t *testing.T) {
	f := newEpicFixture(t)
	p1 := f.phase(1, "", "01::merged", "02::abandoned")
	p2 := f.phase(2, "", "01::planned")
	ra := p2.AnchorOf(p2.PR("01"))
	if p2.IsReady(p2.PR("01")) || ra == nil || ra.Problem(p2) != "phase 2 has no anchor; prstk epic anchor big 2 <id>" {
		t.Fatalf("unset anchor: ready=%v %+v", p2.IsReady(p2.PR("01")), ra)
	}
	if p2.BaseFor(p2.PR("01")) != "main" {
		t.Fatal("unset anchor base")
	}
	// abandoned anchor
	p2.Meta.Anchor = "02"
	if err := p2.SavePlan(nil); err != nil {
		t.Fatal(err)
	}
	p2 = f.load(p2.Dir)
	ra = p2.AnchorOf(p2.PR("01"))
	if p2.IsReady(p2.PR("01")) || ra.Live() || ra.Problem(p2) == "" {
		t.Fatalf("abandoned anchor: %+v", ra)
	}
	// unknown anchor
	p2.Meta.Anchor = "09"
	p2.SavePlan(nil)
	p2 = f.load(p2.Dir)
	if p2.IsReady(p2.PR("01")) || p2.AnchorOf(p2.PR("01")).Problem(p2) == "" {
		t.Fatal("unknown anchor")
	}
	_ = p1
}

func TestPhaseRootAnchorArchived(t *testing.T) {
	f := newEpicFixture(t)
	p1 := f.phase(1, "", "01::awaiting-you")
	p2 := f.phase(2, "01", "01::planned")
	f.archive(p1)
	p2 = f.load(p2.Dir)
	ra := p2.AnchorOf(p2.PR("01"))
	if ra == nil || ra.Spec == nil || !ra.Landed || ra.Live() {
		t.Fatalf("archived anchor: %+v", ra)
	}
	if !p2.IsReady(p2.PR("01")) || p2.BaseFor(p2.PR("01")) != "main" {
		t.Fatal("archived phase n-1: the anchor counts as merged, base is the epic base")
	}
}

func TestEpicWideSlots(t *testing.T) {
	f := newEpicFixture(t) // EPIC.md max_workers 3
	p1 := f.phase(1, "", "01::in-progress", "02::director-review", "03::planned")
	p2 := f.phase(2, "01", "01::fix-pending", "02::planned")
	used, limit, err := p2.EpicSlots()
	if err != nil || used != 2 || limit != 3 {
		t.Fatalf("EpicSlots = %d, %d, %v", used, limit, err)
	}
	if got := p2.SlotsText(); got != "2/3 used across epic big" {
		t.Fatalf("SlotsText %q", got)
	}
	if c, free := p2.Next(); free != 1 || len(c) != 1 || c[0].ID != "01" {
		t.Fatalf("next: %v free %d", c, free)
	}
	// Two slots in phase 1 with an epic cap of 2 leave none in phase 2, even
	// though phase 2's own PLAN.md max_workers is 2 with none used.
	f.epic.Meta.MaxWorkers = 2
	if err := f.epic.Save(); err != nil {
		t.Fatal(err)
	}
	p2 = f.load(p2.Dir)
	if c, free := p2.Next(); free != 0 || len(c) != 0 {
		t.Fatalf("phase 2 offered %v (free %d) with the epic cap used up", c, free)
	}
	if hasIssue(p2.Validate(epicNow), true, "hold worker slots") {
		t.Fatal("at the cap is not over it")
	}
	// over the epic cap: validate reports it in each phase, not just the busy one
	p2 = f.setPR(p2, "02", InProgress, false)
	if !hasIssue(p2.Validate(epicNow), true, "3 PRs hold worker slots across epic big, max_workers is 2") {
		t.Fatalf("validate: %v", p2.Validate(epicNow))
	}
	// an archived phase counts 0
	f.archive(p1)
	p2 = f.load(p2.Dir)
	if used, _, err := p2.EpicSlots(); err != nil || used != 1 {
		t.Fatalf("after archive: %d %v", used, err)
	}
	if used, err := f.epic.SlotsUsed(); err != nil || used != 1 {
		t.Fatalf("Epic.SlotsUsed: %d %v", used, err)
	}
	// an unloadable phase fails closed
	os.RemoveAll(ArchivePath(f.repoDir, p1.Name))
	p2 = f.load(p2.Dir)
	if _, _, err := p2.EpicSlots(); err == nil {
		t.Fatal("missing phase should be an error")
	}
	if c, free := p2.Next(); len(c) != 0 || free != 0 {
		t.Fatal("next should offer nothing when slots can't be counted")
	}
}

func TestNonEpicSlotsUnchanged(t *testing.T) {
	in := &Initiative{Dir: filepath.Join(t.TempDir(), "x"), Meta: PlanMeta{MaxWorkers: 2},
		PRs: []*Spec{{ID: "01", Status: InProgress}, {ID: "02", Status: Planned}}}
	if u, m, err := in.EpicSlots(); u != 1 || m != 2 || err != nil {
		t.Fatalf("%d %d %v", u, m, err)
	}
	if in.SlotsText() != "1/2 used" {
		t.Fatal(in.SlotsText())
	}
	if in.AnchorOf(in.PRs[1]) != nil || !in.IsReady(in.PRs[1]) || in.BaseFor(in.PRs[1]) != "" {
		t.Fatal("non-epic root")
	}
}
