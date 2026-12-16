package plan

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

var epicNow = time.Date(2026, 12, 16, 9, 30, 0, 0, time.Local)

// fixture: <repoDir>/epics/<slug>/EPIC.md plus phase initiatives.
type epicFixture struct {
	t       *testing.T
	repoDir string
	epic    *Epic
}

func newEpicFixture(t *testing.T) *epicFixture {
	t.Helper()
	repoDir := filepath.Join(t.TempDir(), "owner-repo")
	dir := filepath.Join(EpicsDir(repoDir), "big")
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	e := NewEpic(dir, EpicMeta{Epic: "big", Repo: "Owner/repo", BaseBranch: "main", Created: epicNow, MaxWorkers: 3})
	if err := e.SaveBody(func(string) string { return "# Big\n\n## Goal\n\nkeep me\n" }); err != nil {
		t.Fatal(err)
	}
	return &epicFixture{t: t, repoDir: repoDir, epic: e}
}

// phase writes phase n's initiative with the given PRs ("id:parent:status")
// and lists it in EPIC.md.
func (f *epicFixture) phase(n int, anchor string, prs ...string) *Initiative {
	f.t.Helper()
	name := "2026-12-16-0900-p" + string(rune('0'+n))
	dir := filepath.Join(f.repoDir, name)
	in := &Initiative{Dir: dir, Meta: PlanMeta{Initiative: "p", Repo: "Owner/repo", BaseBranch: "main", Created: epicNow, MaxWorkers: 2, Epic: "big", Phase: n, Anchor: anchor}}
	if err := os.MkdirAll(filepath.Join(dir, "prs"), 0o755); err != nil {
		f.t.Fatal(err)
	}
	if err := in.SavePlan(func(string) string { return "# P\n" }); err != nil {
		f.t.Fatal(err)
	}
	for _, spec := range prs {
		parts := strings.Split(spec, ":")
		f.writePR(dir, parts[0], parts[1], Status(parts[2]))
	}
	f.epic.Meta.Phases = append(f.epic.Meta.Phases, EpicPhase{Phase: n, Initiative: name, Title: "Phase"})
	if err := f.epic.Save(); err != nil {
		f.t.Fatal(err)
	}
	return f.load(dir)
}

func (f *epicFixture) writePR(dir, id, parent string, st Status) {
	f.t.Helper()
	pdir := filepath.Join(dir, "prs", id+"-x")
	os.MkdirAll(pdir, 0o755)
	s := &Spec{ID: id, Slug: "x", Title: "X " + id, Parent: parent, Status: st, StatusSince: epicNow, Model: "sonnet", Branch: "b/" + id, Dir: pdir}
	if st.NeedsPR() {
		s.PRNumber = 1
	}
	if err := s.Save(); err != nil {
		f.t.Fatal(err)
	}
	os.WriteFile(s.NotesPath(), []byte("## Description\nx\n"), 0o644)
}

func (f *epicFixture) load(dir string) *Initiative {
	f.t.Helper()
	in, err := LoadInitiative(dir)
	if err != nil {
		f.t.Fatal(err)
	}
	return in
}

func (f *epicFixture) setStale(n int, reason string) {
	f.t.Helper()
	e, err := LoadEpic(f.epic.Dir)
	if err != nil {
		f.t.Fatal(err)
	}
	p := e.Phase(n)
	p.Stale, p.StaleSince, p.StaleReason = true, epicNow, reason
	if err := e.Save(); err != nil {
		f.t.Fatal(err)
	}
}

func TestNonEpicPlanRoundTripsByteIdentical(t *testing.T) {
	const plan = `---
initiative: demo
repo: Owner/repo
base_branch: main
created: 2026-12-16T09:09:28-05:00
max_workers: 2
repo_path: /src/repo
sessions: ["a", "b"]
---
# Demo

body
`
	dir := t.TempDir()
	os.WriteFile(filepath.Join(dir, "PLAN.md"), []byte(plan), 0o644)
	in, err := LoadInitiative(dir)
	if err != nil {
		t.Fatal(err)
	}
	if in.InEpic() || in.PhaseGate() != nil {
		t.Fatal("non-epic initiative reports an epic")
	}
	if err := in.SavePlan(nil); err != nil {
		t.Fatal(err)
	}
	if b, _ := os.ReadFile(in.PlanPath()); string(b) != plan {
		t.Fatalf("PLAN.md changed:\n%s", b)
	}
	// A fresh non-epic PLAN.md gets no epic keys either.
	fresh := &Initiative{Dir: t.TempDir(), Meta: PlanMeta{Initiative: "x", BaseBranch: "main"}}
	fresh.SavePlan(nil)
	if b, _ := os.ReadFile(fresh.PlanPath()); strings.Contains(string(b), "epic") || strings.Contains(string(b), "anchor") {
		t.Fatalf("non-epic PLAN.md has epic keys:\n%s", b)
	}
}

func TestEpicRoundTrip(t *testing.T) {
	f := newEpicFixture(t)
	f.phase(1, "", "01::planned")
	f.phase(2, "01", "01::planned")
	b, _ := os.ReadFile(filepath.Join(f.repoDir, f.epic.Meta.Phases[1].Initiative, "PLAN.md"))
	for _, want := range []string{"epic: big\n", "phase: 2\n", `anchor: "01"`} {
		if !strings.Contains(string(b), want) {
			t.Fatalf("PLAN.md missing %q:\n%s", want, b)
		}
	}

	f.setStale(2, "replan")
	e, err := LoadEpic(f.epic.Dir)
	if err != nil {
		t.Fatal(err)
	}
	if e.Slug != "big" || e.RepoKey != "owner-repo" || e.Meta.BaseBranch != "main" || e.MaxWorkers() != 3 || len(e.Meta.Phases) != 2 {
		t.Fatalf("bad epic: %+v", e)
	}
	p := e.Phase(2)
	if !p.Stale || p.StaleReason != "replan" || !p.StaleSince.Equal(epicNow) {
		t.Fatalf("stale not round-tripped: %+v", p)
	}
	if e.PhaseOf(p.Initiative) != p || e.PhaseOf("nope") != nil {
		t.Fatal("PhaseOf")
	}
	if !strings.Contains(e.Body(), "keep me") {
		t.Fatalf("body lost: %q", e.Body())
	}
	// Save keeps a body edited on disk.
	os.WriteFile(e.EpicPath(), []byte(strings.Replace(mustRead(t, e.EpicPath()), "keep me", "edited", 1)), 0o644)
	e.Meta.MaxWorkers = 4
	if err := e.Save(); err != nil {
		t.Fatal(err)
	}
	if s := mustRead(t, e.EpicPath()); !strings.Contains(s, "edited") || !strings.Contains(s, "max_workers: 4") {
		t.Fatalf("Save: %s", s)
	}
	if err := e.WriteBlock(); err != nil {
		t.Fatal(err)
	}
	s := mustRead(t, e.EpicPath())
	if !strings.Contains(s, EpicBegin) || !strings.Contains(s, "| 2 | "+p.Initiative+" | Phase | 01 | 1/0/1 | since ") {
		t.Fatalf("block:\n%s", s)
	}
	// idempotent regeneration
	e.WriteBlock()
	if s2 := mustRead(t, e.EpicPath()); s2 != s {
		t.Fatalf("block not idempotent:\n%s", s2)
	}
}

func mustRead(t *testing.T, p string) string {
	t.Helper()
	b, err := os.ReadFile(p)
	if err != nil {
		t.Fatal(err)
	}
	return string(b)
}

func TestEpicLog(t *testing.T) {
	f := newEpicFixture(t)
	if l, err := f.epic.ReadLog(); err != nil || len(l) != 0 {
		t.Fatalf("empty log: %v %v", l, err)
	}
	f.epic.AppendLog("epic-init", "prstk", "epic big", epicNow)
	f.epic.AppendLog("replan", "director", "line 1\nline 2\n", epicNow.Add(time.Minute))
	l, err := f.epic.ReadLog()
	if err != nil || len(l) != 2 {
		t.Fatalf("log: %v %v", l, err)
	}
	if l[0].Type != "epic-init" || l[1].By != "director" || l[1].Body != "line 1\nline 2" || !l[1].At.Equal(epicNow.Add(time.Minute)) {
		t.Fatalf("entries: %+v", l)
	}
}

func TestEpicsDirIgnoredAsInitiative(t *testing.T) {
	f := newEpicFixture(t)
	f.phase(1, "")
	names, _ := ListInitiatives(f.repoDir)
	if len(names) != 1 || names[0] == "epics" {
		t.Fatalf("ListInitiatives: %v", names)
	}
	if got, _ := ListEpics(f.repoDir); len(got) != 1 || got[0] != "big" {
		t.Fatalf("ListEpics: %v", got)
	}
	if got, err := ListEpics(t.TempDir()); err != nil || got != nil {
		t.Fatalf("ListEpics without epics: %v %v", got, err)
	}
	// cwd inside epics/big resolves to the one active initiative, not the epic.
	home := filepath.Dir(f.repoDir)
	dir, err := Resolver{Home: home, Cwd: f.epic.Dir}.Resolve()
	if err != nil || filepath.Base(dir) != names[0] {
		t.Fatalf("resolve from epic dir: %q %v", dir, err)
	}
	// With no initiative at all, the epic dir is never taken for one.
	os.RemoveAll(filepath.Join(f.repoDir, names[0]))
	if dir, err := (Resolver{Home: home, Cwd: f.epic.Dir}).Resolve(); err == nil {
		t.Fatalf("resolved %q", dir)
	}
}

func TestUpstream(t *testing.T) {
	f := newEpicFixture(t)
	p1 := f.phase(1, "", "01::merged", "02:01:awaiting-you")
	p2 := f.phase(2, "02", "01::planned", "02:01:planned")

	// phase 1 root: no upstream
	if up, cross, err := p1.Upstream(p1.PR("01")); up != nil || cross || err != nil {
		t.Fatalf("phase 1 root: %v %v %v", up, cross, err)
	}
	// non-root: in-initiative parent
	if up, cross, err := p2.Upstream(p2.PR("02")); err != nil || cross || up == nil || up.ID != "01" || up.Dir != p2.PR("01").Dir {
		t.Fatalf("non-root: %v %v %v", up, cross, err)
	}
	// root of phase 2: the anchor in phase 1
	up, cross, err := p2.Upstream(p2.PR("01"))
	if err != nil || !cross || up == nil || up.ID != "02" || !strings.HasPrefix(up.Dir, filepath.Join(f.repoDir, p1.Name)) {
		t.Fatalf("root: %v %v %v", up, cross, err)
	}
	a, prev, err := p2.Anchor()
	if err != nil || a.ID != "02" || prev.Name != p1.Name || prev.Archived() {
		t.Fatalf("Anchor: %v %v %v", a, prev, err)
	}
	if pp, err := p1.PrevPhase(); pp != nil || err != nil {
		t.Fatal("phase 1 PrevPhase")
	}

	// archived phase 1
	os.MkdirAll(ArchiveRoot(f.repoDir), 0o755)
	if err := os.Rename(p1.Dir, ArchivePath(f.repoDir, p1.Name)); err != nil {
		t.Fatal(err)
	}
	p2 = f.load(p2.Dir)
	up, cross, err = p2.Upstream(p2.PR("01"))
	if err != nil || !cross || up == nil || up.ID != "02" {
		t.Fatalf("archived: %v %v %v", up, cross, err)
	}
	if _, prev, _ := p2.Anchor(); !prev.Archived() {
		t.Fatal("prev should be archived")
	}
	if _, archived, err := f.epic.InitiativeDir(1); !archived || err != nil {
		t.Fatalf("InitiativeDir: %v %v", archived, err)
	}

	// unset anchor: no upstream, no error
	p2.Meta.Anchor = ""
	if up, _, err := p2.Upstream(p2.PR("01")); up != nil || err != nil {
		t.Fatalf("unset: %v %v", up, err)
	}
	// unknown anchor: error
	p2.Meta.Anchor = "99"
	if _, _, err := p2.Upstream(p2.PR("01")); err == nil {
		t.Fatal("unknown anchor should fail")
	}
	// not in an epic
	plain := &Initiative{PRs: []*Spec{{ID: "01"}}}
	if up, _, err := plain.Upstream(plain.PRs[0]); up != nil || err != nil {
		t.Fatal("plain")
	}
}

func TestStaleGateInNext(t *testing.T) {
	f := newEpicFixture(t)
	f.phase(1, "", "01::awaiting-you")
	p2 := f.phase(2, "01", "01::planned", "02::fix-pending")
	if c, _ := p2.Next(); len(c) != 2 {
		t.Fatalf("want 2 candidates before stale: %v", c)
	}
	f.setStale(2, "phase 1 replanned")
	p2 = f.load(p2.Dir)
	c, free := p2.Next()
	if len(c) != 0 || free != 3 { // the epic-wide cap (EPIC.md max_workers 3)
		t.Fatalf("stale phase offered %v (free %d)", c, free)
	}
	err := p2.PhaseGate()
	if err == nil || err.Error() != "phase 2 is stale since 2026-12-16 09:30: phase 1 replanned; revise it, then prstk epic reviewed 2" {
		t.Fatalf("gate: %v", err)
	}
	// phase 1 isn't gated by phase 2's flag
	if g := f.load(filepath.Join(f.repoDir, f.epic.Meta.Phases[0].Initiative)).PhaseGate(); g != nil {
		t.Fatalf("phase 1 gated: %v", g)
	}
}

func TestStaleGateFailsClosedWithoutEpic(t *testing.T) {
	f := newEpicFixture(t)
	p1 := f.phase(1, "", "01::planned")
	os.Remove(f.epic.EpicPath())
	p1 = f.load(p1.Dir)
	if c, _ := p1.Next(); len(c) != 0 {
		t.Fatalf("missing epic offered %v", c)
	}
	if err := p1.PhaseGate(); err == nil || err.Error() != "epic big not found" {
		t.Fatalf("gate: %v", err)
	}
	if !hasIssue(p1.Validate(epicNow), true, "epic big not found") {
		t.Fatalf("validate: %v", p1.Validate(epicNow))
	}
	// unreadable EPIC.md
	os.WriteFile(f.epic.EpicPath(), []byte("---\n: [\n---\n"), 0o644)
	p1 = f.load(p1.Dir)
	if err := p1.PhaseGate(); err == nil || !strings.HasPrefix(err.Error(), "epic big not found") {
		t.Fatalf("unreadable gate: %v", err)
	}
}

func TestArchivedPhaseNotGated(t *testing.T) {
	f := newEpicFixture(t)
	p1 := f.phase(1, "", "01::merged")
	f.setStale(1, "x")
	os.MkdirAll(ArchiveRoot(f.repoDir), 0o755)
	os.Rename(p1.Dir, ArchivePath(f.repoDir, p1.Name))
	arch := f.load(ArchivePath(f.repoDir, p1.Name))
	if !arch.Archived() || arch.PhaseGate() != nil {
		t.Fatalf("archived phase gated: %v", arch.PhaseGate())
	}
}

func hasIssue(issues []Issue, isErr bool, sub string) bool {
	for _, i := range issues {
		if i.Error == isErr && strings.Contains(i.Msg, sub) {
			return true
		}
	}
	return false
}

func TestAnchorValidation(t *testing.T) {
	f := newEpicFixture(t)
	f.phase(1, "", "01::merged", "02::abandoned")
	p2 := f.phase(2, "", "01::planned")

	// unset anchor: warning while nothing started
	if is := p2.Validate(epicNow); !hasIssue(is, false, "phase 2 has no anchor") {
		t.Fatalf("unset: %v", is)
	}
	// ... error once a PR started
	f.writePR(p2.Dir, "01", "", InProgress)
	p2 = f.load(p2.Dir)
	if is := p2.Validate(epicNow); !hasIssue(is, true, "phase 2 has no anchor") {
		t.Fatalf("unset started: %v", is)
	}
	// unknown anchor
	p2.Meta.Anchor = "77"
	p2.SavePlan(nil)
	p2 = f.load(p2.Dir)
	if is := p2.Validate(epicNow); !hasIssue(is, true, "anchor 77 is not a PR of phase 1") {
		t.Fatalf("unknown: %v", is)
	}
	// abandoned anchor
	p2.Meta.Anchor = "02"
	p2.SavePlan(nil)
	p2 = f.load(p2.Dir)
	if is := p2.Validate(epicNow); !hasIssue(is, true, "anchor 02 in phase 1 is abandoned") {
		t.Fatalf("abandoned: %v", is)
	}
	// epic-level validate reports it prefixed with the phase
	e, _ := LoadEpic(f.epic.Dir)
	if is := e.Validate(); !hasIssue(is, true, "phase 2: anchor 02 in phase 1 is abandoned") {
		t.Fatalf("epic validate: %v", is)
	}
	// good anchor
	p2.Meta.Anchor = "01"
	p2.SavePlan(nil)
	p2 = f.load(p2.Dir)
	for _, i := range p2.Validate(epicNow) {
		if strings.Contains(i.Msg, "anchor") {
			t.Fatalf("good anchor: %v", i)
		}
	}
	if is := e.Validate(); len(is) != 0 {
		t.Fatalf("epic validate clean: %v", is)
	}
}

func TestEpicValidateStructure(t *testing.T) {
	f := newEpicFixture(t)
	p1 := f.phase(1, "")
	f.phase(2, "")
	e, _ := LoadEpic(f.epic.Dir)
	// gap, a missing initiative and a PLAN.md that doesn't match
	e.Meta.Phases[1].Phase = 3
	e.Meta.Phases = append(e.Meta.Phases, EpicPhase{Phase: 4, Initiative: "2026-12-16-0900-gone"})
	e.Save()
	p1.Meta.Phase = 5
	p1.SavePlan(nil)
	e, _ = LoadEpic(f.epic.Dir)
	is := e.Validate()
	for _, want := range []string{"phases must be numbered 1..3", "phase 4: phase 4 initiative 2026-12-16-0900-gone not found", "phase 1: " + p1.Name + " PLAN.md phase is 5"} {
		if !hasIssue(is, true, want) {
			t.Fatalf("missing %q in %v", want, is)
		}
	}
	// archived phase still counts as existing
	os.MkdirAll(ArchiveRoot(f.repoDir), 0o755)
	os.Rename(filepath.Join(f.repoDir, e.Meta.Phases[1].Initiative), ArchivePath(f.repoDir, e.Meta.Phases[1].Initiative))
	e, _ = LoadEpic(f.epic.Dir)
	if hasIssue(e.Validate(), true, "phase 3: phase 3 initiative") {
		t.Fatal("archived phase reported missing")
	}
}

// Way around the gate #1: `prstk status` can't start work.
func TestCheckTransitionCantStartWork(t *testing.T) {
	for _, from := range []Status{Planned, FixPending} {
		for _, to := range []Status{InProgress, Fixing} {
			if _, err := CheckTransition(from, to, ""); err == nil {
				t.Errorf("%s → %s allowed", from, to)
			}
		}
	}
}

func TestSummaries(t *testing.T) {
	f := newEpicFixture(t)
	f.phase(1, "", "01::merged", "02::in-progress", "03::abandoned")
	e, _ := LoadEpic(f.epic.Dir)
	s := e.Summaries()
	if len(s) != 1 || s[0].Open != 1 || s[0].Merged != 1 || s[0].Total != 2 || s[0].Counts[Abandoned] != 1 || s[0].Err != nil {
		t.Fatalf("summaries: %+v", s)
	}
}
