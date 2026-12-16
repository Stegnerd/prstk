package cli

import (
	"bytes"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/Stegnerd/prstk/internal/gh"
	"github.com/Stegnerd/prstk/internal/plan"
)

// commitIn commits a file with content in a phase PR's worktree.
func (e *env) commitIn(slug, id, file, content string) {
	e.t.Helper()
	wt := e.phaseIn(slug).Worktree(id)
	if err := os.WriteFile(filepath.Join(wt, file), []byte(content), 0o644); err != nil {
		e.t.Fatal(err)
	}
	git(e.t, wt, "add", ".")
	git(e.t, wt, "commit", "-m", "change "+file)
}

func (e *env) hasFile(slug, id, file string) bool {
	_, err := os.Stat(filepath.Join(e.phaseIn(slug).Worktree(id), file))
	return err == nil
}

func (e *env) phaseLog(slug string) string {
	b, _ := os.ReadFile(e.phaseIn(slug).LogPath())
	return string(b)
}

// crossStarted: epicTwoPhases with every PR started (no GitHub PRs).
// alpha 01 → 02 (anchor); beta 01 (root, on the anchor) → 02.
func crossStarted(t *testing.T) (e *env, a, b string) {
	e = epicTwoPhases(t)
	a = "--initiative=" + e.phaseName("alpha")
	b = "--initiative=" + e.phaseName("beta")
	e.run("assign", "01", "--worker", "w1", a)
	e.workIn("alpha", "01", "one.txt")
	e.setPR("alpha", "01", plan.AwaitingYou, false)
	e.run("assign", "02", "--worker", "w2", a)
	e.workIn("alpha", "02", "two.txt")
	e.setPR("alpha", "02", plan.AwaitingYou, false)
	e.run("assign", "01", "--worker", "w3", b)
	e.workIn("beta", "01", "three.txt")
	e.setPR("beta", "01", plan.AwaitingYou, false)
	e.run("assign", "02", "--worker", "w4", b)
	e.workIn("beta", "02", "four.txt")
	return e, a, b
}

func TestPropagateIntoNextPhase(t *testing.T) {
	e, a, _ := crossStarted(t)
	e.commitIn("alpha", "01", "x.txt", "x\n")
	out := e.run("propagate", "01", a)
	want := "propagate 01: 02 merged+pushed\nphase 2: 01 merged+pushed, 02 merged+pushed"
	if out != want {
		t.Fatalf("propagate:\n%s\nwant:\n%s", out, want)
	}
	if !e.hasFile("beta", "02", "x.txt") {
		t.Fatal("phase 2 child didn't get the change")
	}
	e.mustContain(e.phaseLog("beta"), "· propagate ·", "from 1/02: 01 merged+pushed, 02 merged+pushed")
	if out := e.run("propagate", "01", a); out != "propagate 01: 02 up to date\nphase 2: 01 up to date, 02 up to date" {
		t.Fatalf("re-run:\n%s", out)
	}
	// From the anchor itself.
	e.commitIn("alpha", "02", "y.txt", "y\n")
	if out := e.run("propagate", "02", a); out != "propagate 02: nothing to propagate\nphase 2: 01 merged+pushed, 02 merged+pushed" {
		t.Fatalf("from the anchor:\n%s", out)
	}
}

func TestPropagateNextPhaseConflict(t *testing.T) {
	e, a, _ := crossStarted(t)
	e.commitIn("alpha", "02", "three.txt", "anchor's version\n") // beta 01 added three.txt too
	out := e.run("propagate", "02", a)
	e.mustContain(out, "phase 2: 01 conflict → fix-pending (three.txt)")
	if strings.Contains(out, "phase 2: 01 conflict → fix-pending (three.txt), 02") {
		t.Fatalf("child of a conflicted root not skipped:\n%s", out)
	}
	p := e.phaseIn("beta").PR("01")
	if p.Status != plan.FixPending || p.BlockedReason != "merge conflict with 1/02: three.txt" || p.Worker != "" {
		t.Fatalf("beta 01: %s %q %q", p.Status, p.BlockedReason, p.Worker)
	}
	if dirty := git(t, e.phaseIn("beta").Worktree("01"), "status", "--porcelain"); dirty != "" {
		t.Fatalf("merge not aborted:\n%s", dirty)
	}
}

func TestPropagateNextPhaseDirtySkip(t *testing.T) {
	e, a, _ := crossStarted(t)
	os.WriteFile(filepath.Join(e.phaseIn("beta").Worktree("01"), "three.txt"), []byte("edited\n"), 0o644)
	e.commitIn("alpha", "02", "y.txt", "y\n")
	if out := e.run("propagate", "02", a); out != "propagate 02: nothing to propagate\nphase 2: 01 dirty worktree, skipped subtree" {
		t.Fatalf("propagate:\n%s", out)
	}
	if e.hasFile("beta", "02", "y.txt") {
		t.Fatal("dirty root's subtree was propagated into")
	}
}

func TestPropagateNoCrossPhaseEffect(t *testing.T) {
	e, a, _ := crossStarted(t)
	// 03 is neither the anchor nor its ancestor.
	e.run("add", "03", "three", "--title", "Three", a)
	e.run("assign", "03", "--worker", "w5", a)
	e.workIn("alpha", "03", "five.txt")
	if out := e.run("propagate", "03", a); out != "propagate 03: nothing to propagate" {
		t.Fatalf("propagate:\n%s", out)
	}
	if strings.Contains(e.phaseLog("beta"), "propagate") {
		t.Fatal("phase 2 logged a propagate")
	}
	// The anchor's subtree skipped (dirty anchor): phase 2 untouched.
	os.WriteFile(filepath.Join(e.phaseIn("alpha").Worktree("02"), "two.txt"), []byte("edited\n"), 0o644)
	e.commitIn("alpha", "01", "x.txt", "x\n")
	if out := e.run("propagate", "01", a); out != "propagate 01: 02 dirty worktree, skipped subtree" {
		t.Fatalf("propagate past a dirty anchor:\n%s", out)
	}
	// Non-epic propagate is unchanged (covered by TestPilotLifecycle).
}

func TestPropagateChainsIntoPhase3(t *testing.T) {
	e, a, _ := crossStarted(t)
	e.run("epic", "phase", "big", "3", "gamma", "--title", "Gamma", "--anchor", "01") // beta 01
	g := "--initiative=" + e.phaseName("gamma")
	e.run("add", "01", "one", "--title", "One", g)
	e.run("assign", "01", "--worker", "w6", g)
	e.workIn("gamma", "01", "six.txt")
	if git(t, e.phaseIn("gamma").Worktree("01"), "rev-parse", "HEAD~1") != git(t, e.repo, "rev-parse", e.phaseIn("beta").PR("01").Branch) {
		t.Fatal("phase 3 root not branched from beta 01")
	}
	e.commitIn("alpha", "01", "x.txt", "x\n")
	out := e.run("propagate", "01", a)
	want := "propagate 01: 02 merged+pushed\nphase 2: 01 merged+pushed, 02 merged+pushed\nphase 3: 01 merged+pushed"
	if out != want {
		t.Fatalf("propagate:\n%s\nwant:\n%s", out, want)
	}
	if !e.hasFile("gamma", "01", "x.txt") {
		t.Fatal("phase 3 didn't get the change")
	}
	e.mustContain(e.phaseLog("gamma"), "from 2/01: 01 merged+pushed")
	// beta 02 isn't gamma's anchor: propagating it stays in phase 2.
	if out := e.run("propagate", "02", "--initiative="+e.phaseName("beta")); out != "propagate 02: nothing to propagate" {
		t.Fatalf("propagate beta 02:\n%s", out)
	}
}

// Lock order: propagate in phase 1 holds the epic lock, then phase 1's, then
// phase 2's. Concurrent phase-2 mutations (phase 2 alone, or epic then
// phase 2) must neither deadlock nor time out.
func TestPropagateLockOrder(t *testing.T) {
	e, a, b := crossStarted(t)
	e.commitIn("alpha", "01", "x.txt", "x\n")
	const rounds = 4
	type res struct {
		args []string
		err  string
		code int
	}
	results := make(chan res, 3*rounds)
	var wg sync.WaitGroup
	start := make(chan struct{})
	worker := func(argsFor func(i int) []string) {
		defer wg.Done()
		<-start
		for i := 0; i < rounds; i++ {
			args := argsFor(i)
			_, errOut, code := e.try(args...)
			results <- res{args, errOut, code}
		}
	}
	wg.Add(3)
	go worker(func(int) []string { return []string{"propagate", "01", a} })
	go worker(func(i int) []string { // phase 2's lock alone
		return []string{"add", fmt.Sprintf("1%d", i), "extra", "--title", "Extra", b}
	})
	go worker(func(int) []string { // epic lock, then phase 2's (idempotent assign)
		return []string{"assign", "02", "--worker", "w4", b}
	})
	done := make(chan struct{})
	go func() { wg.Wait(); close(done) }()
	close(start)
	select {
	case <-done:
	case <-time.After(25 * time.Second):
		t.Fatal("deadlock: concurrent phase 1 propagate and phase 2 mutations didn't finish")
	}
	close(results)
	for r := range results {
		if r.code != 0 {
			t.Errorf("prstk %v: exit %d: %s", r.args, r.code, r.err)
		}
	}
	if !e.hasFile("beta", "02", "x.txt") {
		t.Fatal("propagate didn't reach phase 2")
	}
}

// openedAcross: phase 1's 01 (#101) and anchor 02 (#102), phase 2's roots
// 01 (#103) and 03 (#104) on the anchor's branch, all awaiting-you.
func openedAcross(t *testing.T) (e *env, a, b string) {
	e = epicTwoPhases(t)
	a = "--initiative=" + e.phaseName("alpha")
	b = "--initiative=" + e.phaseName("beta")
	e.run("add", "03", "three", "--title", "Three", b)
	steps := []struct{ slug, id, flag, file string }{
		{"alpha", "01", a, "one.txt"}, {"alpha", "02", a, "two.txt"},
		{"beta", "01", b, "three.txt"}, {"beta", "03", b, "four.txt"},
	}
	for i, s := range steps {
		e.run("assign", s.id, "--worker", fmt.Sprintf("w%d", i), s.flag)
		e.workIn(s.slug, s.id, s.file)
		e.mustContain(e.run("open", s.id, s.flag), fmt.Sprintf("#%d", 101+i))
		e.setPR(s.slug, s.id, plan.AwaitingYou, false)
	}
	anchor := e.phaseIn("alpha").PR("02").Branch
	for _, n := range []int{103, 104} {
		if e.gh.PRs[n].BaseRef != anchor {
			t.Fatalf("#%d base %q", n, e.gh.PRs[n].BaseRef)
		}
	}
	return e, a, b
}

func TestMergedAnchorRetargetsNextPhase(t *testing.T) {
	e, a, b := openedAcross(t)
	anchor := e.phaseIn("alpha").PR("02").Branch
	e.mustContain(e.gh.PRs[103].Body, "⏳ merge after #102 (phase 1)")

	// A phase 2 root can't be recorded merged before the anchor.
	_, errOut, code := e.try("merged", "01", b)
	if code == 0 {
		t.Fatal("merged phase 2 root before its anchor")
	}
	e.mustContain(errOut, "anchor 1/02 isn't merged yet (awaiting-you); merge bottom-up")

	// #103 merged on GitHub into the anchor's branch: refused like a child
	// merged into its parent's branch.
	e.gh.MergeAt(103, "2026-11-03T19:00:00Z")
	_, errOut, code = e.try("merged", "01", b)
	if code == 0 {
		t.Fatal("merged root (into the anchor's branch) before its anchor")
	}
	e.mustContain(errOut, "#103 was merged into "+anchor+" (anchor 1/02's branch), not develop; its changes reach develop when #102 merges. Run merged 02 in phase 1 (--initiative="+e.phaseName("alpha")+") first, then merged 01")

	e.gh.Merge(101)
	e.run("merged", "01", a)
	e.gh.Merge(102) // 20:00, after #103
	out := e.run("merged", "02", a)
	e.mustContain(out, "merged 02 (#102)", "retargeted phase 2: #104 → develop")
	if strings.Contains(out, "#103") {
		t.Fatalf("retargeted a merged PR:\n%s", out)
	}
	if e.gh.PRs[104].BaseRef != "develop" {
		t.Fatalf("#104 base %q", e.gh.PRs[104].BaseRef)
	}
	body := e.gh.PRs[104].Body
	if strings.Contains(body, "merge after #102") {
		t.Fatalf("nav not refreshed:\n%s", body)
	}
	e.mustContain(body, "**#104 03 three ← this PR**\n")
	e.mustContain(e.phaseLog("beta"), "· retarget ·", "anchor 1/02 merged: #104 → develop")
	e.mustContain(e.phaseLog("alpha"), "retargeted phase 2: #104 → develop")

	// Now the root merged into the anchor's branch was carried to develop.
	e.mustContain(e.run("merged", "01", b), "merged 01 (#103) · merged into "+anchor+", carried to develop by #102")

	// Re-running merged on the anchor retargets nothing new.
	if out := e.run("merged", "02", a); strings.Contains(out, "retargeted phase 2") {
		t.Fatalf("re-run retargeted again:\n%s", out)
	}
}

func TestMergedRootNotCarried(t *testing.T) {
	e, a, b := openedAcross(t)
	anchor := e.phaseIn("alpha").PR("02").Branch
	e.gh.Merge(101)
	e.run("merged", "01", a)
	e.gh.MergeAt(102, "2026-11-03T18:00:00Z")
	e.run("merged", "02", a) // #103 still open: retargeted
	if e.gh.PRs[103].BaseRef != "develop" {
		t.Fatalf("#103 base %q", e.gh.PRs[103].BaseRef)
	}
	// Merged into the anchor's branch after the anchor merged: nothing
	// carried it.
	e.gh.PRs[103].BaseRef = anchor
	e.gh.MergeAt(103, "2026-11-03T19:00:00Z")
	out, errOut, code := e.try("merged", "01", b)
	if code != 1 {
		t.Fatalf("exit %d", code)
	}
	e.mustContain(out, "merged 01 (#103)")
	e.mustContain(errOut, "⚠ #103 was merged into "+anchor+", not develop, and nothing carried it over")
}

// baseFailGH refuses EditBase for some PRs.
type baseFailGH struct {
	*gh.Fake
	fail map[int]bool
}

func (g baseFailGH) EditBase(repo string, n int, base string) error {
	if g.fail[n] {
		return fmt.Errorf("gh: can't edit #%d", n)
	}
	return g.Fake.EditBase(repo, n, base)
}

func (e *env) tryWithGH(c gh.Client, args ...string) (string, string, int) {
	var o, er bytes.Buffer
	a := e.app(e.repo)
	a.GH = c
	a.Stdout, a.Stderr = &o, &er
	code := a.Run(args)
	return strings.TrimSpace(o.String()), strings.TrimSpace(er.String()), code
}

func TestMergedAnchorRetargetFails(t *testing.T) {
	e, a, _ := openedAcross(t)
	anchor := e.phaseIn("alpha").PR("02").Branch
	e.gh.Merge(101)
	e.run("merged", "01", a)
	e.gh.Merge(102)
	out, errOut, code := e.tryWithGH(baseFailGH{e.gh, map[int]bool{103: true}}, "merged", "02", a)
	if code != 1 {
		t.Fatalf("exit %d\n%s\n%s", code, out, errOut)
	}
	e.mustContain(out, "merged 02 (#102)", "retargeted phase 2: #104 → develop")
	e.mustContain(errOut, "⚠ couldn't retarget phase 2: #103 (gh: can't edit #103); they still target "+anchor)
	if st := e.phaseIn("alpha").PR("02").Status; st != plan.Merged {
		t.Fatalf("anchor not recorded merged: %s", st)
	}

	// Phase 1 can't be torn down while #103 still targets the anchor.
	_, errOut, code = e.try("teardown", a)
	if code == 0 {
		t.Fatal("teardown with a phase 2 PR on the anchor's branch")
	}
	e.mustContain(errOut, "refusing: phase 2 PR(s) #103 (01) still target anchor 1/02's branch "+anchor)

	// Re-running merged retries the retarget; then teardown goes through.
	e.mustContain(e.run("merged", "02", a), "retargeted phase 2: #103 → develop")
	e.mustContain(e.run("teardown", a), "archived "+e.phaseName("alpha"))
}

func TestEpicTeardown(t *testing.T) {
	e := epicTwoPhases(t)
	a := "--initiative=" + e.phaseName("alpha")
	e.setPR("alpha", "01", plan.Merged, false)
	e.setPR("beta", "01", plan.InProgress, false)

	_, errOut, code := e.try("epic", "teardown", "big")
	if code != 1 {
		t.Fatalf("exit %d: %s", code, errOut)
	}
	e.mustContain(errOut, "refusing: not merged/abandoned:",
		"phase 1 ("+e.phaseName("alpha")+"): 02 (planned)",
		"phase 2 ("+e.phaseName("beta")+"): 01 (in-progress), 02 (planned)")
	epicDir := filepath.Join(plan.EpicsDir(e.repoDir()), "big")
	if _, err := os.Stat(e.phaseIn("alpha").Dir); err != nil {
		t.Fatal("refusal moved a phase")
	}

	// Phase 1 done and torn down by hand; phase 2 done.
	e.setPR("alpha", "02", plan.Merged, false)
	e.run("teardown", a)
	_, errOut, _ = e.try("epic", "teardown", "big")
	e.mustContain(errOut, "phase 2 ("+e.phaseName("beta")+"): 01 (in-progress), 02 (planned)")
	if strings.Contains(errOut, "phase 1") {
		t.Fatalf("archived phase listed:\n%s", errOut)
	}
	e.setPR("beta", "01", plan.Merged, false)
	e.run("status", "02", "abandoned", "--initiative="+e.phaseName("beta"))

	out := e.run("epic", "teardown", "big")
	archive := filepath.Join(plan.ArchiveRoot(e.repoDir()), "epics", "big-2026-11-03")
	e.mustContain(out, "archived "+e.phaseName("beta")+" → ", "archived epic big → "+archive+"/ · 1 phase(s) torn down now, 1 already archived")
	if _, err := os.Stat(epicDir); !os.IsNotExist(err) {
		t.Fatalf("epic dir still there: %v", err)
	}
	if _, err := os.Stat(plan.ArchivePath(e.repoDir(), e.phaseName("beta"))); err != nil {
		t.Fatal("phase 2 not archived")
	}
	logb, _ := os.ReadFile(filepath.Join(archive, "LOG.md"))
	e.mustContain(string(logb), "· teardown · prstk", "archived to _archive/epics/big-2026-11-03/")
	if _, err := os.Stat(filepath.Join(archive, ".lock")); !os.IsNotExist(err) {
		t.Fatal("lock file archived")
	}
	ep, err := plan.LoadEpic(archive)
	if err != nil {
		t.Fatal(err)
	}
	if ep.Meta.Epic != "big" {
		t.Fatalf("archived EPIC.md: %+v", ep.Meta)
	}
	// A second epic teardown has nothing to tear down.
	if _, errOut, code := e.try("epic", "teardown", "big"); code == 0 {
		t.Fatalf("second teardown succeeded: %s", errOut)
	}
}
