package render

import (
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/Stegnerd/prstk/internal/plan"
)

func TestEpicGoal(t *testing.T) {
	cases := map[string]string{
		"# E\n\n## Goal\n\nline one\nline two\n\n## Non-goals\n\nx\n": "line one\nline two",
		"## Goal\n":              "",
		"# E\n\n## Non-goals\nx": "",
		"## goal\nlower\n<!-- prstk:epic:begin -->\n## Phases\n": "lower",
		"## Goal\nlast section, no trailing newline":             "last section, no trailing newline",
	}
	for body, want := range cases {
		if got := EpicGoal(body); got != want {
			t.Errorf("EpicGoal(%q) = %q, want %q", body, got, want)
		}
	}
}

func TestBuildEpicUnloadablePhase(t *testing.T) {
	repoDir := filepath.Join(t.TempDir(), "o-r")
	edir := filepath.Join(plan.EpicsDir(repoDir), "e")
	os.MkdirAll(edir, 0o755)
	at := time.Date(2026, 12, 15, 0, 0, 0, 0, time.UTC)
	e := plan.NewEpic(edir, plan.EpicMeta{Epic: "e", Repo: "o/r", BaseBranch: "main", Created: at,
		Phases: []plan.EpicPhase{{Phase: 1, Initiative: "gone", Title: "Gone"}}})
	if err := e.Save(); err != nil {
		t.Fatal(err)
	}
	e, err := plan.LoadEpic(edir)
	if err != nil {
		t.Fatal(err)
	}
	v, err := BuildEpic(e, at)
	if err != nil {
		t.Fatal(err)
	}
	if len(v.Phases) != 1 || v.Phases[0].Error == "" || v.Phases[0].Total != 0 || len(v.Phases[0].Bar) != 5 || v.MaxWorkers != 2 {
		t.Fatalf("view: %+v", v)
	}
}
