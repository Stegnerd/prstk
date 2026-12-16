package plan

import (
	"os"
	"strings"
	"testing"
	"time"
)

func TestStaleReason(t *testing.T) {
	for in, want := range map[string]string{
		"":                       "",
		"  \n\n":                 "",
		"api changed\nmore":      "api changed",
		"\n## Heading\nbody":     "Heading",
		"a\r\nb":                 "a",
		strings.Repeat("x", 200): strings.Repeat("x", 119) + "…",
		strings.Repeat("é", 120): strings.Repeat("é", 120),
		strings.Repeat("é", 121): strings.Repeat("é", 119) + "…",
	} {
		if got := StaleReason(in); got != want {
			t.Errorf("StaleReason(%.20q) = %q, want %q", in, got, want)
		}
	}
}

func TestMarkAndClearStale(t *testing.T) {
	f := newEpicFixture(t)
	f.phase(1, "", "01::planned")
	f.phase(2, "01", "01::planned")
	f.phase(3, "01", "01::planned")
	e, _ := LoadEpic(f.epic.Dir)

	later := epicNow.Add(time.Hour)
	if err := e.MarkStale([]int{2}, "api changed\nsecond line", epicNow); err != nil {
		t.Fatal(err)
	}
	e, _ = LoadEpic(f.epic.Dir) // saved
	p := e.Phase(2)
	if !p.Stale || p.StaleReason != "api changed" || !p.StaleSince.Equal(epicNow) {
		t.Fatalf("phase 2: %+v", p)
	}
	if e.Phase(1).Stale || e.Phase(3).Stale {
		t.Fatal("unlisted phases marked")
	}
	if got := e.StalePhases(); len(got) != 1 || got[0] != 2 {
		t.Fatalf("StalePhases: %v", got)
	}

	// Re-marking updates the reason and keeps the original since.
	if err := e.MarkStale([]int{2, 3}, "again", later); err != nil {
		t.Fatal(err)
	}
	e, _ = LoadEpic(f.epic.Dir)
	if p := e.Phase(2); p.StaleReason != "again" || !p.StaleSince.Equal(epicNow) {
		t.Fatalf("re-mark: %+v", p)
	}
	if p := e.Phase(3); !p.Stale || !p.StaleSince.Equal(later) {
		t.Fatalf("phase 3: %+v", p)
	}

	// The gate sees it, and clearing lifts it.
	in, _ := e.LoadPhase(2)
	if err := in.PhaseGate(); err == nil || !strings.Contains(err.Error(), "phase 2 is stale since 2026-12-16 09:30: again") {
		t.Fatalf("gate: %v", err)
	}
	if err := e.ClearStale(2); err != nil {
		t.Fatal(err)
	}
	e, _ = LoadEpic(f.epic.Dir)
	if p := e.Phase(2); p.Stale || !p.StaleSince.IsZero() || p.StaleReason != "" {
		t.Fatalf("cleared: %+v", p)
	}
	if err := e.ClearStale(2); err == nil || !strings.Contains(err.Error(), "not stale") {
		t.Fatalf("clear twice: %v", err)
	}
	if err := e.ClearStale(9); err == nil {
		t.Fatal("cleared an unknown phase")
	}
	in, _ = e.LoadPhase(2)
	if err := in.PhaseGate(); err != nil {
		t.Fatalf("gate after clear: %v", err)
	}
}

func TestMarkStaleRefusals(t *testing.T) {
	f := newEpicFixture(t)
	f.phase(1, "", "01::merged", "02::abandoned")
	f.phase(2, "01", "01::planned")
	f.phase(3, "01", "01::planned")
	e, _ := LoadEpic(f.epic.Dir)
	// archive phase 3
	if err := os.MkdirAll(ArchiveRoot(f.repoDir), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.Rename(f.repoDir+"/"+e.Phase(3).Initiative, ArchivePath(f.repoDir, e.Phase(3).Initiative)); err != nil {
		t.Fatal(err)
	}

	for _, c := range []struct {
		phases []int
		reason string
		want   string
	}{
		{nil, "x", "no phases"},
		{[]int{2}, "  ", "reason is required"},
		{[]int{7}, "x", "no phase 7"},
		{[]int{1}, "x", "phase 1 is already merged"},
		{[]int{3}, "x", "phase 3 is archived"},
		{[]int{2, 1}, "x", "phase 1 is already merged"}, // all-or-nothing
	} {
		if err := e.MarkStale(c.phases, c.reason, epicNow); err == nil || !strings.Contains(err.Error(), c.want) {
			t.Errorf("%v %q: %v, want %q", c.phases, c.reason, err, c.want)
		}
	}
	e, _ = LoadEpic(f.epic.Dir)
	if len(e.StalePhases()) != 0 {
		t.Fatalf("a refused MarkStale changed EPIC.md: %v", e.StalePhases())
	}
}

func TestValidateWarnsInStalePhase(t *testing.T) {
	f := newEpicFixture(t)
	f.phase(1, "", "01::planned")
	in := f.phase(2, "01", "01::planned")
	for _, i := range in.Validate(epicNow) {
		if strings.Contains(i.Msg, "stale") {
			t.Fatalf("not stale yet: %v", i)
		}
	}
	f.setStale(2, "alpha replanned")
	in = f.load(in.Dir)
	var got []Issue
	for _, i := range in.Validate(epicNow) {
		if strings.Contains(i.Msg, "stale") {
			got = append(got, i)
		}
	}
	want := "phase 2 is stale since 2026-12-16 09:30 (alpha replanned); revise its specs, then prstk epic reviewed 2"
	if len(got) != 1 || got[0].Error || got[0].Msg != want {
		t.Fatalf("issues: %+v", got)
	}
	// phase 1 is untouched
	if p1 := f.load(f.repoDir + "/" + f.epic.Meta.Phases[0].Initiative); len(p1.staleIssues()) != 0 {
		t.Fatal("phase 1 warned")
	}
}
