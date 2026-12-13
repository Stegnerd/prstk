package cli

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

const ghAttachMsg = "gh has no --attach; upgrade to gh 2.107.0 or later to publish evidence"

func TestDoctorGHAttach(t *testing.T) {
	e := newEnv(t)
	e.run("init", "att")
	cap := capEnv{npx: true, vhs: true, vhsVersion: "vhs version 0.12.1"}

	out, _ := cap.doctor(t, e, e.repo)
	if !strings.Contains(out, "✓ gh attach      pr comment --attach available") {
		t.Fatalf("supported:\n%s", out)
	}
	if strings.Index(out, "gh auth") > strings.Index(out, "gh attach") {
		t.Fatalf("gh attach should follow gh auth:\n%s", out)
	}

	// Old gh, no PR with evidence: a warning, not a failure.
	e.gh.NoAttach = true
	out, code := cap.doctor(t, e, e.repo)
	if !strings.Contains(out, "⚠ gh attach      "+ghAttachMsg+" (only needed for PRs with audit evidence)") {
		t.Fatalf("warning:\n%s", out)
	}
	if strings.Contains(out, "✗") || code != 0 {
		t.Fatalf("warning must not fail doctor (code %d):\n%s", code, out)
	}

	// Old gh, a live PR with evidence: a failure.
	e.run("add", "01", "shots", "--title", "Shots", "--evidence", "screenshots")
	out, code = cap.doctor(t, e, e.repo)
	if !strings.Contains(out, "✗ gh attach      "+ghAttachMsg+"\n") || code == 0 {
		t.Fatalf("failure (code %d):\n%s", code, out)
	}

	// Same, but publishing turned off: back to a warning.
	os.WriteFile(filepath.Join(e.initiative().RepoDir(), "config.yaml"), []byte("evidence_publish: false\n"), 0o644)
	out, _ = cap.doctor(t, e, e.repo)
	if strings.Contains(out, "✗ gh attach") || !strings.Contains(out, "⚠ gh attach") {
		t.Fatalf("publish off:\n%s", out)
	}
}

func TestDoctorGHAttachProbeError(t *testing.T) {
	e := newEnv(t)
	e.run("init", "att2")
	e.gh.AttachProbeErr = errors.New("exec: gh: broken")
	out, code := capEnv{npx: true, vhs: true}.doctor(t, e, e.repo)
	if !strings.Contains(out, "✗ gh attach      can't probe gh: exec: gh: broken") || code == 0 {
		t.Fatalf("code %d:\n%s", code, out)
	}
}

func TestDoctorGHAttachSkippedWithoutGH(t *testing.T) {
	e := newEnv(t)
	e.run("init", "att3")
	a := e.app(e.repo)
	old := lookPath
	t.Cleanup(func() { lookPath = old })
	lookPath = func(name string) (string, error) {
		if name == "gh" {
			return "", errors.New("not found")
		}
		return "/usr/bin/" + name, nil
	}
	var o strings.Builder
	a.Stdout, a.Stderr = &o, &o
	installTestAgents(t, a.UserHome)
	a.Run([]string{"doctor"})
	if !strings.Contains(o.String(), "✗ gh attach      skipped (gh not installed)") {
		t.Fatalf("\n%s", o.String())
	}
}
