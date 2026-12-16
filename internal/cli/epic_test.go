package cli

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/spf13/cobra"

	"github.com/Stegnerd/prstk/internal/plan"
)

func (e *env) repoDir() string { return filepath.Join(e.home, "dalton-sample_proj") }

func (e *env) loadEpic(slug string) *plan.Epic {
	e.t.Helper()
	ep, err := plan.LoadEpic(filepath.Join(plan.EpicsDir(e.repoDir()), slug))
	if err != nil {
		e.t.Fatal(err)
	}
	return ep
}

// phaseDir is the dir name of an initiative created at e.now.
func (e *env) phaseName(slug string) string { return e.now.Format("2006-01-02-1504") + "-" + slug }

func (e *env) phaseIn(slug string) *plan.Initiative {
	e.t.Helper()
	in, err := plan.LoadInitiative(filepath.Join(e.repoDir(), e.phaseName(slug)))
	if err != nil {
		e.t.Fatal(err)
	}
	return in
}

func (e *env) setSpecStatus(slug, id string, st plan.Status) {
	e.t.Helper()
	p := e.phaseIn(slug).PR(id)
	p.Status = st
	if st.NeedsPR() {
		p.PRNumber = 7
	}
	if err := p.Save(); err != nil {
		e.t.Fatal(err)
	}
}

func (e *env) setStale(slug string, n int, reason string) {
	e.t.Helper()
	ep := e.loadEpic(slug)
	p := ep.Phase(n)
	p.Stale, p.StaleSince, p.StaleReason = true, e.now, reason
	if err := ep.Save(); err != nil {
		e.t.Fatal(err)
	}
}

// epicTwoPhases: epic "big" with phase 1 "alpha" (01, 02 child of 01) and
// phase 2 "beta" anchored on alpha's 02 (01 root, 02 child).
func epicTwoPhases(t *testing.T) *env {
	e := newEnv(t)
	e.run("epic", "init", "big")
	e.run("epic", "phase", "big", "1", "alpha", "--title", "Alpha")
	a := "--initiative=" + e.phaseName("alpha")
	e.run("add", "01", "one", "--title", "One", a)
	e.run("add", "02", "two", "--title", "Two", "--parent", "01", a)
	e.run("epic", "phase", "big", "2", "beta", "--title", "Beta", "--anchor", "02")
	b := "--initiative=" + e.phaseName("beta")
	e.run("add", "01", "one", "--title", "One", b)
	e.run("add", "02", "two", "--title", "Two", "--parent", "01", b)
	return e
}

func TestEpicInitAndPhase(t *testing.T) {
	e := newEnv(t)
	out := e.run("epic", "init", "big")
	if !strings.Contains(out, "created epic big (base develop)") {
		t.Fatalf("init: %s", out)
	}
	if out := e.run("epic", "init", "big"); !strings.Contains(out, "reused") {
		t.Fatalf("re-init: %s", out)
	}
	ep := e.loadEpic("big")
	if ep.Meta.Epic != "big" || ep.Meta.Repo != "dalton/sample_proj" || ep.Meta.BaseBranch != "develop" || ep.Meta.MaxWorkers != 2 {
		t.Fatalf("meta: %+v", ep.Meta)
	}
	body := ep.Body()
	for _, want := range []string{"# Big\n", "## Goal", "## Non-goals", "## Phase split", "## Cross-phase decisions", plan.EpicBegin, plan.EpicEnd} {
		if !strings.Contains(body, want) {
			t.Fatalf("body missing %q:\n%s", want, body)
		}
	}
	if l, _ := ep.ReadLog(); len(l) != 1 || l[0].Type != "epic-init" {
		t.Fatalf("log: %+v", l)
	}
	if _, _, code := e.try("epic", "init", "Bad Slug"); code != 2 {
		t.Fatal("bad slug accepted")
	}

	// An unrelated current initiative stays current.
	e.run("init", "other")
	cur := plan.ReadCurrent(e.repoDir())

	out = e.run("epic", "phase", "1", "alpha", "--title", "Alpha") // <epic> omitted: the only epic
	if !strings.Contains(out, "created phase 1") {
		t.Fatalf("phase: %s", out)
	}
	if plan.ReadCurrent(e.repoDir()) != cur {
		t.Fatal("phase changed current")
	}
	in := e.phaseIn("alpha")
	if in.Meta.Epic != "big" || in.Meta.Phase != 1 || in.Meta.Anchor != "" || in.Meta.BaseBranch != "develop" || in.Meta.MaxWorkers != 2 {
		t.Fatalf("phase PLAN.md: %+v", in.Meta)
	}
	ep = e.loadEpic("big")
	if len(ep.Meta.Phases) != 1 || ep.Meta.Phases[0].Initiative != in.Name || ep.Meta.Phases[0].Title != "Alpha" {
		t.Fatalf("phases: %+v", ep.Meta.Phases)
	}
	if !strings.Contains(ep.Body(), "| 1 | "+in.Name+" | Alpha |") {
		t.Fatalf("block:\n%s", ep.Body())
	}
	if l, _ := ep.ReadLog(); len(l) != 2 || l[1].Type != "phase" {
		t.Fatalf("log: %+v", l)
	}

	// re-run is a no-op
	if out := e.run("epic", "phase", "big", "1", "alpha", "--title", "Alpha"); !strings.Contains(out, "already") {
		t.Fatalf("re-run: %s", out)
	}
	// duplicate number, gap, anchor on phase 1, unknown anchor
	for _, c := range []struct {
		args []string
		want string
	}{
		{[]string{"epic", "phase", "big", "1", "other-one", "--title", "X"}, "phase 1 already exists"},
		{[]string{"epic", "phase", "big", "3", "gamma", "--title", "X"}, "the next phase is 2, not 3"},
		{[]string{"epic", "phase", "big", "1", "gamma", "--title", "X", "--anchor", "01"}, "phase 1 has no anchor"},
		{[]string{"epic", "phase", "big", "2", "gamma", "--title", "X", "--anchor", "01"}, "01 is not a PR of phase 1"},
		{[]string{"epic", "phase", "nope", "2", "gamma", "--title", "X"}, `epic "nope" not found`},
	} {
		_, errOut, code := e.try(c.args...)
		if code == 0 || !strings.Contains(errOut, c.want) {
			t.Errorf("%v: exit %d, %s", c.args, code, errOut)
		}
	}
	if _, err := os.Stat(filepath.Join(e.repoDir(), e.phaseName("gamma"))); err == nil {
		t.Fatal("a refused phase left an initiative behind")
	}
}

func TestEpicPhaseSetsCurrentWhenNone(t *testing.T) {
	e := newEnv(t)
	e.run("epic", "init", "big")
	if out := e.run("epic", "phase", "big", "1", "alpha", "--title", "Alpha"); !strings.Contains(out, "current") {
		t.Fatalf("phase: %s", out)
	}
	if plan.ReadCurrent(e.repoDir()) != e.phaseName("alpha") {
		t.Fatal("current not set")
	}
}

func TestEpicAnchor(t *testing.T) {
	e := epicTwoPhases(t)
	if a := e.phaseIn("beta").Meta.Anchor; a != "02" {
		t.Fatalf("anchor from --anchor: %q", a)
	}
	if out := e.run("epic", "anchor", "2", "01"); !strings.Contains(out, "phase 2 anchor 02 → 01") {
		t.Fatalf("anchor: %s", out)
	}
	if e.phaseIn("beta").Meta.Anchor != "01" {
		t.Fatal("anchor not saved")
	}
	if l, _ := e.loadEpic("big").ReadLog(); l[len(l)-1].Type != "anchor" {
		t.Fatalf("epic log: %+v", l)
	}
	if out := e.run("epic", "anchor", "big", "2", "01"); !strings.Contains(out, "already") {
		t.Fatalf("re-run: %s", out)
	}

	e.setSpecStatus("alpha", "02", plan.Abandoned)
	for _, c := range []struct {
		args []string
		want string
	}{
		{[]string{"epic", "anchor", "big", "2", "09"}, "09 is not a PR of phase 1"},
		{[]string{"epic", "anchor", "big", "2", "02"}, "abandoned"},
		{[]string{"epic", "anchor", "big", "3", "01"}, "has no phase 3"},
	} {
		if _, errOut, code := e.try(c.args...); code == 0 || !strings.Contains(errOut, c.want) {
			t.Errorf("%v: exit %d, %s", c.args, code, errOut)
		}
	}
	if _, _, code := e.try("epic", "anchor", "big", "1", "01"); code != 2 {
		t.Error("phase 1 anchor should be a usage error")
	}

	// a started root pins the anchor
	e.setSpecStatus("alpha", "02", plan.Planned)
	e.setSpecStatus("beta", "01", plan.InProgress)
	if _, errOut, code := e.try("epic", "anchor", "big", "2", "02"); code == 0 || !strings.Contains(errOut, "phase 2 has started (root 01 is in-progress)") {
		t.Fatalf("started: exit %d, %s", code, errOut)
	}
	if e.phaseIn("beta").Meta.Anchor != "01" {
		t.Fatal("anchor changed under a started phase")
	}
}

func TestEpicShowLsValidate(t *testing.T) {
	e := epicTwoPhases(t)
	e.setSpecStatus("alpha", "01", plan.Merged)
	e.setStale("big", 2, "alpha replanned")

	out := e.run("epic", "show", "--json")
	var v struct {
		Epic       string `json:"epic"`
		Repo       string `json:"repo"`
		BaseBranch string `json:"base_branch"`
		MaxWorkers int    `json:"max_workers"`
		Phases     []struct {
			Phase       int            `json:"phase"`
			Initiative  string         `json:"initiative"`
			Title       string         `json:"title"`
			Anchor      string         `json:"anchor"`
			Stale       bool           `json:"stale"`
			StaleReason string         `json:"stale_reason"`
			Counts      map[string]int `json:"counts"`
			Open        int            `json:"open"`
			Merged      int            `json:"merged"`
			Total       int            `json:"total"`
		} `json:"phases"`
	}
	if err := json.Unmarshal([]byte(out), &v); err != nil {
		t.Fatalf("%v: %s", err, out)
	}
	if v.Epic != "big" || v.Repo != "dalton/sample_proj" || v.BaseBranch != "develop" || v.MaxWorkers != 2 || len(v.Phases) != 2 {
		t.Fatalf("show: %+v", v)
	}
	p1, p2 := v.Phases[0], v.Phases[1]
	if p1.Merged != 1 || p1.Open != 1 || p1.Total != 2 || p1.Counts["merged"] != 1 || p1.Counts["planned"] != 1 {
		t.Fatalf("phase 1: %+v", p1)
	}
	if p2.Anchor != "02" || !p2.Stale || p2.StaleReason != "alpha replanned" || p2.Title != "Beta" || p2.Initiative != e.phaseName("beta") {
		t.Fatalf("phase 2: %+v", p2)
	}
	if out := e.run("epic", "show", "big"); !strings.Contains(out, "phase 2 · "+e.phaseName("beta")+" · Beta · anchor 02 · 2 open / 0 merged / 2 total · STALE since") {
		t.Fatalf("show text: %s", out)
	}

	if out := e.run("epic", "ls"); out != "big · base develop · 2 phase(s) · 1 stale" {
		t.Fatalf("ls: %s", out)
	}

	if out := e.run("epic", "validate"); !strings.Contains(out, "ok · epic big · 2 phase(s) · 0 error(s)") {
		t.Fatalf("validate: %s", out)
	}
	// abandoned anchor: error, prefixed with the phase, exit 1
	e.setSpecStatus("alpha", "02", plan.Abandoned)
	_, errOut, code := e.try("epic", "validate", "big")
	if code != 1 || !strings.Contains(errOut, "error: phase 2: anchor 02 in phase 1 is abandoned") || strings.Count(errOut, "is abandoned (re-anchor") != 1 {
		t.Fatalf("validate: exit %d\n%s", code, errOut)
	}
	// a phase's own validate reports it too
	if _, errOut, code := e.try("validate", "--initiative", e.phaseName("beta")); code != 1 || !strings.Contains(errOut, "anchor 02 in phase 1 is abandoned") {
		t.Fatalf("phase validate: exit %d\n%s", code, errOut)
	}
	// phase-level issues carry the phase and PR
	e.setSpecStatus("alpha", "02", plan.Planned)
	p := e.phaseIn("beta").PR("02")
	p.Model = "gpt"
	p.Save()
	if _, errOut, _ := e.try("epic", "validate"); !strings.Contains(errOut, "error: phase 2: 02: model must be sonnet or opus") {
		t.Fatalf("phase issue: %s", errOut)
	}
}

func TestEpicStaleGateNextAndAssign(t *testing.T) {
	e := epicTwoPhases(t)
	beta := "--initiative=" + e.phaseName("beta")
	// beta's root 01 is ready once the anchor passed review.
	e.setSpecStatus("alpha", "02", plan.AwaitingYou)
	e.setSpecStatus("beta", "02", plan.FixPending)
	if out := e.run("next", beta); !strings.Contains(out, "01 one · new") || !strings.Contains(out, "02 two · fix") {
		t.Fatalf("next before stale: %s", out)
	}

	e.setStale("big", 2, "alpha replanned")
	want := "phase 2 is stale since 2026-11-03 14:15: alpha replanned; revise it, then prstk epic reviewed 2"
	if out := e.run("next", beta); out != want {
		t.Fatalf("next: %s", out)
	}
	if out := e.run("next", beta, "--json"); !strings.Contains(out, `"phase_gate": "`+want+`"`) || !strings.Contains(out, `"candidates": []`) {
		t.Fatalf("next --json: %s", out)
	}
	for _, id := range []string{"01", "02"} { // ready and fix-pending
		_, errOut, code := e.try("assign", id, "--worker", "w1", beta)
		if code != 1 || !strings.Contains(errOut, want) {
			t.Fatalf("assign %s: exit %d, %s", id, code, errOut)
		}
	}
	// Way around #1: status can't start work either.
	for _, c := range [][]string{{"01", "in-progress"}, {"02", "fixing"}, {"02", "in-progress"}} {
		if _, _, code := e.try("status", c[0], c[1], beta); code == 0 {
			t.Fatalf("status %v allowed", c)
		}
	}
	// Way around #2: cwd inside the phase dir hits the same gate.
	if _, errOut, code := e.tryIn(filepath.Join(e.repoDir(), e.phaseName("beta")), "assign", "01", "--worker", "w1"); code != 1 || !strings.Contains(errOut, want) {
		t.Fatalf("assign from phase dir: exit %d, %s", code, errOut)
	}
	if st := e.phaseIn("beta").PR("01").Status; st != plan.Planned {
		t.Fatalf("status changed: %s", st)
	}
	// phase 1 isn't gated
	alpha := "--initiative=" + e.phaseName("alpha")
	if out := e.run("next", alpha); strings.Contains(out, "stale") {
		t.Fatalf("phase 1 gated: %s", out)
	}
}

func TestEpicStaleGateKeepsAssignIdempotent(t *testing.T) {
	e := epicTwoPhases(t)
	alpha := "--initiative=" + e.phaseName("alpha")
	e.run("assign", "01", "--worker", "w1", alpha)
	e.setStale("big", 1, "rethink")
	if out := e.run("assign", "01", "--worker", "w1", alpha); !strings.Contains(out, "already in-progress by w1") {
		t.Fatalf("re-run: %s", out)
	}
}

// Way around #3: EPIC.md gone → fail closed.
func TestEpicMissingFailsClosed(t *testing.T) {
	e := epicTwoPhases(t)
	alpha := "--initiative=" + e.phaseName("alpha")
	os.Remove(e.loadEpic("big").EpicPath())
	if out := e.run("next", alpha); out != "epic big not found" {
		t.Fatalf("next: %s", out)
	}
	if _, errOut, code := e.try("assign", "01", "--worker", "w1", alpha); code != 1 || !strings.Contains(errOut, "epic big not found") {
		t.Fatalf("assign: exit %d, %s", code, errOut)
	}
	if _, errOut, code := e.try("validate", alpha); code != 1 || !strings.Contains(errOut, "error: epic big not found") {
		t.Fatalf("validate: exit %d, %s", code, errOut)
	}
}

func TestEpicResolution(t *testing.T) {
	e := newEnv(t)
	if _, errOut, _ := e.try("epic", "show"); !strings.Contains(errOut, "no epics") {
		t.Fatalf("no epics: %s", errOut)
	}
	e.run("epic", "init", "big")
	e.run("epic", "init", "small")
	if _, errOut, _ := e.try("epic", "show"); !strings.Contains(errOut, "multiple epics") {
		t.Fatalf("two epics: %s", errOut)
	}
	// the current initiative's epic wins
	e.run("epic", "phase", "small", "1", "s-one", "--title", "S")
	if out := e.run("epic", "show"); !strings.HasPrefix(out, "epic        small") {
		t.Fatalf("current's epic: %s", out)
	}
	// cwd inside an epic dir
	if out, _, _ := e.tryIn(filepath.Join(plan.EpicsDir(e.repoDir()), "big"), "epic", "show"); !strings.HasPrefix(out, "epic        big") {
		t.Fatalf("epic dir: %s", out)
	}
	if out := e.run("epic", "ls"); out != "big · base develop · 0 phase(s)\nsmall · base develop · 1 phase(s)" {
		t.Fatalf("ls: %s", out)
	}
	// epics/ is not an initiative
	if names, _ := plan.ListInitiatives(e.repoDir()); len(names) != 1 {
		t.Fatalf("initiatives: %v", names)
	}
}

func TestEpicHelpAndRegistration(t *testing.T) {
	saved := epicSubs
	t.Cleanup(func() { epicSubs = saved })
	registerEpicSub(func(a *App) *cobra.Command {
		return &cobra.Command{Use: "probe", Short: "Test probe", RunE: a.runE(func([]string) error { a.out("probed"); return nil })}
	})
	e := newEnv(t)
	out := e.run("epic", "--help")
	for _, sub := range []string{"init", "phase", "anchor", "show", "ls", "validate", "probe"} {
		if !strings.Contains(out, "\n  "+sub+" ") {
			t.Errorf("help lacks %s:\n%s", sub, out)
		}
	}
	if out := e.run("epic", "probe"); out != "probed" {
		t.Fatalf("probe: %s", out)
	}
	a := e.app(e.repo)
	for _, c := range a.epicCmd().Commands() {
		if strings.TrimSpace(c.Short) == "" || strings.Contains(c.Short, "\n") {
			t.Errorf("%s: Short %q", c.Name(), c.Short)
		}
	}
}
