package cli

import (
	"encoding/json"
	"os"
	"strings"
	"testing"

	"github.com/Stegnerd/prstk/internal/plan"
)

// setPR sets a phase PR's status (and early_start) on disk, keeping its PR
// number when it has one.
func (e *env) setPR(slug, id string, st plan.Status, early bool) {
	e.t.Helper()
	p := e.phaseIn(slug).PR(id)
	p.Status, p.EarlyStart = st, early
	if st.NeedsPR() && p.PRNumber <= 0 {
		p.PRNumber = 7
	}
	if err := p.Save(); err != nil {
		e.t.Fatal(err)
	}
}

// workIn simulates a worker in a phase PR's worktree: commit a file, fill notes.md.
func (e *env) workIn(slug, id, file string) {
	e.t.Helper()
	in := e.phaseIn(slug)
	wt := in.Worktree(id)
	if err := os.WriteFile(wt+"/"+file, []byte(id+"\n"), 0o644); err != nil {
		e.t.Fatal(err)
	}
	git(e.t, wt, "add", ".")
	git(e.t, wt, "commit", "-m", "work on "+id)
	os.WriteFile(in.PR(id).NotesPath(), []byte("## Description\nImplements "+slug+" "+id+".\n\n## Worker notes\nnone\n"), 0o644)
}

func (e *env) mustContain(out string, want ...string) {
	e.t.Helper()
	for _, w := range want {
		if !strings.Contains(out, w) {
			e.t.Fatalf("missing %q in:\n%s", w, out)
		}
	}
}

func TestPhaseRootStacksOnAnchor(t *testing.T) {
	e := epicTwoPhases(t)
	a := "--initiative=" + e.phaseName("alpha")
	b := "--initiative=" + e.phaseName("beta")
	alpha := e.phaseIn("alpha")
	anchorBranch := alpha.PR("02").Branch

	// Not ready while the anchor hasn't started.
	_, errOut, code := e.try("assign", "01", "--worker", "w3", b)
	if code == 0 {
		t.Fatal("assign before the anchor passes review should fail")
	}
	e.mustContain(errOut, "not ready: anchor 1/02 is planned")
	e.mustContain(e.run("show", "01", b), "anchor     1/02 (planned)", "base       "+anchorBranch)

	// Phase 1: 01 through review, then 02 opened.
	e.run("assign", "01", "--worker", "w1", a)
	e.workIn("alpha", "01", "one.txt")
	e.run("open", "01", a) // #101
	e.setPR("alpha", "01", plan.AwaitingYou, false)
	e.run("assign", "02", "--worker", "w2", a)
	e.workIn("alpha", "02", "two.txt")
	e.run("open", "02", a) // #102
	if _, errOut, code = e.try("assign", "01", "--worker", "w3", b); code == 0 {
		t.Fatal("assign while the anchor is in director review should fail")
	}
	e.mustContain(errOut, "not ready: anchor 1/02 is director-review")

	// Anchor passes review: phase 2's root is ready without phase 1 merging.
	e.setPR("alpha", "02", plan.AwaitingYou, false)
	e.mustContain(e.run("next", b), "01 one · new")
	e.run("assign", "01", "--worker", "w3", b)
	beta := e.phaseIn("beta")
	wt := beta.Worktree("01")
	if git(t, wt, "rev-parse", "HEAD") != git(t, e.repo, "rev-parse", anchorBranch) {
		t.Fatal("phase 2 root wasn't branched from the anchor's branch")
	}
	e.mustContain(e.run("spawn-prompt", "01", b),
		"Parent notes: "+alpha.PR("02").NotesPath()+" (previous phase's anchor: PR 02 of phase 1, awaiting-you)",
		"(PR base: "+anchorBranch+")")

	e.workIn("beta", "01", "three.txt")
	out := e.run("open", "01", b)
	e.mustContain(out, "opened draft #103", "→ "+anchorBranch)
	pr := e.gh.PRs[103]
	if pr.BaseRef != anchorBranch {
		t.Fatalf("PR #103 base %q, want %q", pr.BaseRef, anchorBranch)
	}
	e.mustContain(pr.Body, "**#103 01 one ← this PR** · ⏳ merge after #102 (phase 1)")
	e.mustContain(e.run("show", "01", b), "anchor     1/02 (awaiting-you)")
	var v map[string]any
	json.Unmarshal([]byte(e.run("show", "01", b, "--json")), &v)
	if v["anchor"] != "1/02 (awaiting-you)" || v["base"] != anchorBranch {
		t.Fatalf("show --json: %v", v)
	}
	// The child in phase 2 isn't anchored.
	if out := e.run("show", "02", b); strings.Contains(out, "anchor") {
		t.Fatalf("child shows an anchor:\n%s", out)
	}

	// check merges the anchor's branch as the latest base.
	e.mustContain(e.run("check", "01", "--cmd", "true", b), "✓ merge "+anchorBranch)

	// Anchor merged: base and nav go back to the epic base.
	e.setPR("alpha", "01", plan.Merged, false)
	e.setPR("alpha", "02", plan.Merged, false)
	beta = e.phaseIn("beta")
	if got := beta.BaseFor(beta.PR("01")); got != "develop" {
		t.Fatalf("base after the anchor merged: %q", got)
	}
	if out := e.run("show", "01", b); !strings.Contains(out, "base       develop") {
		t.Fatalf("show:\n%s", out)
	}
}

func TestPhaseRootEarlyStartCLI(t *testing.T) {
	e := epicTwoPhases(t)
	b := "--initiative=" + e.phaseName("beta")
	e.setPR("beta", "01", plan.Planned, true)
	_, errOut, code := e.try("assign", "01", "--worker", "w3", b)
	if code == 0 {
		t.Fatal("early_start root assigned before the anchor started")
	}
	e.mustContain(errOut, "anchor 1/02 is planned")
	// The anchor starts (its branch exists): the early root may start too,
	// branched from the anchor's branch.
	a := "--initiative=" + e.phaseName("alpha")
	e.run("assign", "01", "--worker", "w1", a)
	e.setPR("alpha", "01", plan.AwaitingYou, false)
	e.run("assign", "02", "--worker", "w2", a)
	e.run("assign", "01", "--worker", "w3", b)
	anchorBranch := e.phaseIn("alpha").PR("02").Branch
	if git(t, e.phaseIn("beta").Worktree("01"), "rev-parse", "HEAD") != git(t, e.repo, "rev-parse", anchorBranch) {
		t.Fatal("early root not branched from the anchor")
	}
}

func TestPhaseRootAnchorUnsetOrAbandoned(t *testing.T) {
	e := newEnv(t)
	e.run("epic", "init", "big")
	e.run("epic", "phase", "big", "1", "alpha", "--title", "Alpha")
	a := "--initiative=" + e.phaseName("alpha")
	e.run("add", "01", "one", "--title", "One", a)
	e.run("add", "02", "two", "--title", "Two", a)
	e.run("epic", "phase", "big", "2", "beta", "--title", "Beta")
	b := "--initiative=" + e.phaseName("beta")
	e.run("add", "01", "one", "--title", "One", b)

	_, errOut, code := e.try("assign", "01", "--worker", "w3", b)
	if code == 0 {
		t.Fatal("assign with no anchor should fail")
	}
	e.mustContain(errOut, "not ready: phase 2 has no anchor; prstk epic anchor big 2 <id>")
	if out := e.run("next", b); !strings.HasPrefix(out, "none · nothing ready") {
		t.Fatalf("next: %s", out)
	}
	e.mustContain(e.run("show", "01", b), "anchor     none · phase 2 has no anchor")

	// An anchor abandoned after it was set.
	e.run("epic", "anchor", "big", "2", "02")
	e.run("status", "02", "abandoned", a)
	if _, errOut, code = e.try("assign", "01", "--worker", "w3", b); code == 0 {
		t.Fatal("assign on an abandoned anchor should fail")
	}
	e.mustContain(errOut, "not ready: anchor 1/02 is abandoned; re-anchor phase 2")
}

func TestPhaseRootAnchorArchivedCLI(t *testing.T) {
	e := epicTwoPhases(t)
	b := "--initiative=" + e.phaseName("beta")
	e.setPR("alpha", "01", plan.Merged, false)
	e.setPR("alpha", "02", plan.AwaitingYou, false) // archived before recording the merge
	os.MkdirAll(plan.ArchiveRoot(e.repoDir()), 0o755)
	if err := os.Rename(e.phaseIn("alpha").Dir, plan.ArchivePath(e.repoDir(), e.phaseName("alpha"))); err != nil {
		t.Fatal(err)
	}
	e.mustContain(e.run("show", "01", b), "anchor     1/02 (awaiting-you, phase 1 archived)", "base       develop")
	e.run("assign", "01", "--worker", "w3", b)
	if git(t, e.phaseIn("beta").Worktree("01"), "rev-parse", "HEAD") != git(t, e.repo, "rev-parse", "origin/develop") {
		t.Fatal("root of a phase whose predecessor is archived should branch from the epic base")
	}
	if strings.Contains(e.run("spawn-prompt", "01", b), "Parent notes") {
		t.Fatal("archived anchor still offered as parent notes")
	}
}

func TestEpicWideCap(t *testing.T) {
	e := epicTwoPhases(t) // epic max_workers 2
	a := "--initiative=" + e.phaseName("alpha")
	b := "--initiative=" + e.phaseName("beta")
	e.run("add", "03", "three", "--title", "Three", a)
	e.run("assign", "01", "--worker", "w1", a)
	e.run("assign", "03", "--worker", "w2", a)
	e.setPR("alpha", "02", plan.InProgress, false) // the anchor started
	e.setPR("beta", "01", plan.Planned, true)      // so beta's early root is ready

	if out := e.run("next", b); out != "none · no free slots (3/2 used across epic big)" {
		t.Fatalf("next: %q", out)
	}
	for _, extra := range [][]string{nil, {"--ignore-conflicts"}} {
		args := append([]string{"assign", "01", "--worker", "w3", b}, extra...)
		_, errOut, code := e.try(args...)
		if code == 0 {
			t.Fatalf("assign %v over the epic cap succeeded", extra)
		}
		e.mustContain(errOut, "no free slot (3/2 used across epic big)")
	}
	if out := e.run("epic", "next"); out != "none · no free slots (3/2 used across epic big)" {
		t.Fatalf("epic next: %q", out)
	}
	// Free one slot in phase 1: exactly 2 of 2 held, phase 2 still gets none.
	e.setPR("alpha", "02", plan.AwaitingYou, false)
	if out := e.run("next", b); out != "none · no free slots (2/2 used across epic big)" {
		t.Fatalf("next: %q", out)
	}
	e.run("status", "03", "abandoned", a)
	out := e.run("next", b)
	if !strings.HasPrefix(out, "01 one · new") {
		t.Fatalf("next with a free slot: %q", out)
	}
	git(t, e.repo, "branch", e.phaseIn("alpha").PR("02").Branch) // the anchor's branch, as its worker would have
	e.run("assign", "01", "--worker", "w3", b)
}

func TestEpicNextAcrossPhases(t *testing.T) {
	e := epicTwoPhases(t)
	alpha, beta := e.phaseName("alpha"), e.phaseName("beta")
	e.run("add", "03", "three", "--title", "Three", "--initiative="+alpha)
	out := e.run("epic", "next")
	want := "phase 1 · " + alpha + " · 01 one · new · sonnet · critical path 1\nphase 1 · " + alpha + " · 03 three · new · sonnet · critical path 0"
	if out != want {
		t.Fatalf("epic next:\n%s\nwant:\n%s", out, want)
	}
	// phase 1's anchor passes review: phase 2's root joins, in phase order,
	// up to the epic's free slots.
	e.setPR("alpha", "01", plan.Merged, false)
	e.setPR("alpha", "02", plan.AwaitingYou, false)
	out = e.run("epic", "next", "big")
	want = "phase 1 · " + alpha + " · 03 three · new · sonnet · critical path 0\nphase 2 · " + beta + " · 01 one · new · sonnet · critical path 1"
	if out != want {
		t.Fatalf("epic next:\n%s\nwant:\n%s", out, want)
	}
	var v struct {
		Free       int `json:"free_slots"`
		Candidates []struct {
			Phase      int    `json:"phase"`
			Initiative string `json:"initiative"`
			ID         string `json:"id"`
			Kind       string `json:"kind"`
		} `json:"candidates"`
		Skipped []struct {
			Phase  int    `json:"phase"`
			Reason string `json:"reason"`
		} `json:"skipped"`
	}
	if err := json.Unmarshal([]byte(e.run("epic", "next", "--json")), &v); err != nil {
		t.Fatal(err)
	}
	if v.Free != 2 || len(v.Candidates) != 2 || v.Candidates[1].Phase != 2 || v.Candidates[1].Initiative != beta || v.Candidates[1].ID != "01" || len(v.Skipped) != 0 {
		t.Fatalf("json: %+v", v)
	}
	// a stale phase is skipped with a note
	e.setStale("big", 1, "rework")
	out = e.run("epic", "next")
	e.mustContain(out, "phase 1 · "+alpha+" skipped: phase 1 is stale since", "phase 2 · "+beta+" · 01 one · new")
	if strings.Contains(out, "03 three") {
		t.Fatalf("stale phase offered work:\n%s", out)
	}
	json.Unmarshal([]byte(e.run("epic", "next", "--json")), &v)
	if len(v.Skipped) != 1 || v.Skipped[0].Phase != 1 {
		t.Fatalf("json skipped: %+v", v.Skipped)
	}
}

func TestNonEpicSlotTextUnchanged(t *testing.T) {
	e := newEnv(t)
	e.run("init", "solo")
	e.run("add", "01", "one", "--title", "One")
	e.run("add", "02", "two", "--title", "Two")
	e.run("add", "03", "three", "--title", "Three")
	e.run("assign", "01", "--worker", "w1")
	e.run("assign", "02", "--worker", "w2")
	if out := e.run("next"); out != "none · no free slots (2/2 used)" {
		t.Fatalf("next: %q", out)
	}
	_, errOut, _ := e.try("assign", "03", "--worker", "w3")
	if !strings.Contains(errOut, "no free slot (2/2 used)") || strings.Contains(errOut, "epic") {
		t.Fatalf("assign: %s", errOut)
	}
	if out := e.run("show", "01"); strings.Contains(out, "anchor") {
		t.Fatalf("show:\n%s", out)
	}
}
