package plan

import (
	"strings"
	"testing"
)

func TestEpicSection(t *testing.T) {
	body := "# Big\n\n## Goal\n\nship it\n\n## Non-goals\n\n<!-- none yet -->\n\n## Phase split\n\n" +
		EpicBegin + "\n## Phases\n\n| x |\n" + EpicEnd + "\n"
	if got := EpicSection(body, "Goal"); got != "ship it" {
		t.Fatalf("Goal = %q", got)
	}
	if got := EpicSection(body, "Non-goals"); got != "" {
		t.Fatalf("a comment-only section is empty, got %q", got)
	}
	if got := EpicSection(body, "Phase split"); got != "" {
		t.Fatalf("the generated block isn't Phase split text, got %q", got)
	}
	if got := EpicSection(body, "Missing"); got != "" {
		t.Fatalf("Missing = %q", got)
	}
}

func TestEpicHandoffPoint(t *testing.T) {
	f := newEpicFixture(t) // body has only a Goal
	f.phase(1, "", "01::planned")
	f.phase(2, "01", "01::planned")
	err := EpicHandoffPoint(f.epic)
	if err == nil || !strings.Contains(err.Error(), "## Phase split is empty") || !strings.HasSuffix(err.Error(), EpicHandoffAllowed) {
		t.Fatalf("empty Phase split: %v", err)
	}
	if err := f.epic.SaveBody(func(old string) string { return old + "\n## Phase split\n\nboth\n" }); err != nil {
		t.Fatal(err)
	}
	if err := EpicHandoffPoint(f.epic); err != nil {
		t.Fatalf("allowed epic refused: %v", err)
	}
}

func TestEpicHandoffPointRefusals(t *testing.T) {
	for name, tc := range map[string]struct {
		build func(f *epicFixture)
		want  string
	}{
		"no phases":     {func(f *epicFixture) {}, "the epic has no phases"},
		"no PRs":        {func(f *epicFixture) { f.phase(1, "") }, "it has no PRs"},
		"no anchor":     {func(f *epicFixture) { f.phase(1, "", "01::planned"); f.phase(2, "", "01::planned") }, "phase 2 (2026-12-16-0900-p2): no anchor"},
		"started":       {func(f *epicFixture) { f.phase(1, "", "01::in-progress") }, "01 (no worker recorded, in-progress)"},
		"merged":        {func(f *epicFixture) { f.phase(1, "", "01::merged") }, "PRs have started"},
		"bad anchor id": {func(f *epicFixture) { f.phase(1, "", "01::planned"); f.phase(2, "09", "01::planned") }, "anchor 09 is not a PR of phase 1"},
	} {
		t.Run(name, func(t *testing.T) {
			f := newEpicFixture(t)
			if err := f.epic.SaveBody(func(old string) string { return old + "\n## Phase split\n\nboth\n" }); err != nil {
				t.Fatal(err)
			}
			tc.build(f)
			err := EpicHandoffPoint(f.epic)
			if err == nil || !strings.Contains(err.Error(), tc.want) || !strings.HasSuffix(err.Error(), EpicHandoffAllowed) {
				t.Fatalf("want refusal containing %q, got %v", tc.want, err)
			}
		})
	}
}

func TestEpicHandoffPointChecksWorkerField(t *testing.T) {
	f := newEpicFixture(t)
	if err := f.epic.SaveBody(func(old string) string { return old + "\n## Phase split\n\nboth\n" }); err != nil {
		t.Fatal(err)
	}
	in := f.phase(1, "", "01::planned")
	p := in.PR("01")
	p.Worker = "w1"
	if err := p.Save(); err != nil {
		t.Fatal(err)
	}
	if err := EpicHandoffPoint(f.epic); err == nil || !strings.Contains(err.Error(), "01 (w1, planned)") {
		t.Fatalf("worker on a planned PR: %v", err)
	}
}
