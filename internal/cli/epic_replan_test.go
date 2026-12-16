package cli

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/Stegnerd/prstk/internal/plan"
)

func logTypes(es []plan.LogEntry) []string {
	var out []string
	for _, l := range es {
		out = append(out, l.Type)
	}
	return out
}

func TestEpicLog(t *testing.T) {
	e := epicTwoPhases(t)
	before, _ := e.loadEpic("big").ReadLog()
	if out := e.run("epic", "log", "note", "talked", "to", "the", "team"); !strings.Contains(out, "logged note") {
		t.Fatalf("log: %s", out)
	}
	e.run("epic", "log", "feedback", "--epic", "big", "api", "is", "wrong")
	os.WriteFile(filepath.Join(e.repo, "msg.md"), []byte("line one\nline two\n"), 0o644)
	e.run("epic", "log", "replan", "--file", "msg.md")

	l, err := e.loadEpic("big").ReadLog()
	if err != nil || len(l) != len(before)+3 {
		t.Fatalf("log: %v %+v", err, l)
	}
	got := l[len(before):]
	if got[0].Type != "note" || got[1].Type != "feedback" || got[2].Type != "replan" {
		t.Fatalf("types: %v", logTypes(got))
	}
	for _, g := range got {
		if g.By != "director" || g.At.IsZero() {
			t.Fatalf("entry: %+v", g)
		}
	}
	if !strings.Contains(got[2].Body, "line one\nline two") || got[0].Body != "talked to the team" {
		t.Fatalf("bodies: %+v", got)
	}
	// `log replan` only logs: nothing goes stale.
	if len(e.loadEpic("big").StalePhases()) != 0 {
		t.Fatal("epic log marked a phase stale")
	}

	for _, c := range []struct {
		args []string
	}{
		{[]string{"epic", "log"}},
		{[]string{"epic", "log", "bogus", "x"}},
		{[]string{"epic", "log", "note"}},
		{[]string{"epic", "log", "note", "x", "--file", "msg.md"}},
	} {
		if _, _, code := e.try(c.args...); code != 2 {
			t.Errorf("%v: exit %d, want 2", c.args, code)
		}
	}
}

func TestEpicReplanAndReviewed(t *testing.T) {
	e := epicTwoPhases(t)
	beta := "--initiative=" + e.phaseName("beta")
	e.setSpecStatus("alpha", "01", plan.Merged)
	e.setSpecStatus("alpha", "02", plan.AwaitingYou)

	out := e.run("epic", "replan", "--phases", "2", "alpha changed the API\nsecond line of detail")
	for _, want := range []string{
		"phase 2 (" + e.phaseName("beta") + ") is stale: alpha changed the API",
		"other open PRs: 01 planned, 02 planned",
		"new assigns and fix work here are blocked until prstk epic reviewed 2",
	} {
		if !strings.Contains(out, want) {
			t.Errorf("output missing %q:\n%s", want, out)
		}
	}

	ep := e.loadEpic("big")
	p := ep.Phase(2)
	if !p.Stale || p.StaleReason != "alpha changed the API" || !p.StaleSince.Equal(e.now) {
		t.Fatalf("phase 2: %+v", p)
	}
	if ep.Phase(1).Stale {
		t.Fatal("phase 1 marked")
	}
	if !strings.Contains(ep.Body(), "since 2026-11-03 14:15: alpha changed the API") {
		t.Fatalf("table:\n%s", ep.Body())
	}
	el, _ := ep.ReadLog()
	last := el[len(el)-1]
	if last.Type != "replan" || last.By != "director" || !strings.Contains(last.Body, "phase 2 marked stale") || !strings.Contains(last.Body, "second line of detail") {
		t.Fatalf("epic log: %+v", last)
	}
	pl, _ := e.phaseIn("beta").ReadLog()
	pe := pl[len(pl)-1]
	if pe.Type != "replan" || pe.By != "director" || !strings.Contains(pe.Body, "alpha changed the API") || !strings.Contains(pe.Body, "epic big") {
		t.Fatalf("phase log: %+v", pe)
	}
	if al, _ := e.phaseIn("alpha").ReadLog(); logTypes(al)[len(al)-1] == "replan" {
		t.Fatal("phase 1 log got a replan entry")
	}

	// The gate (01) now blocks next and assign in phase 2.
	gate := "phase 2 is stale since 2026-11-03 14:15: alpha changed the API; revise it, then prstk epic reviewed 2"
	if got := e.run("next", beta); got != gate {
		t.Fatalf("next: %s", got)
	}
	if _, errOut, code := e.try("assign", "01", "--worker", "w1", beta); code != 1 || !strings.Contains(errOut, gate) {
		t.Fatalf("assign: exit %d, %s", code, errOut)
	}
	// validate warns, epic validate lists the stale phase
	if _, errOut, code := e.try("validate", beta); code != 0 || !strings.Contains(errOut, "warning: phase 2 is stale since 2026-11-03 14:15 (alpha changed the API); revise its specs, then prstk epic reviewed 2") {
		t.Fatalf("validate: exit %d, %s", code, errOut)
	}
	wantWarn := "warning: phase 2 is stale since 2026-11-03 14:15 (alpha changed the API); revise its specs, then prstk epic reviewed 2"
	if _, errOut, code := e.try("epic", "validate"); code != 0 || !strings.Contains(errOut, wantWarn) || strings.Contains(errOut, "phase 2: phase 2") {
		t.Fatalf("epic validate: exit %d, %s", code, errOut)
	}

	// reviewed: refusals first, nothing changes.
	if _, _, code := e.try("epic", "reviewed", "2"); code != 2 {
		t.Fatalf("no --note: exit %d", code)
	}
	if _, _, code := e.try("epic", "reviewed", "2", "--note", "  "); code != 2 {
		t.Fatalf("blank --note: exit %d", code)
	}
	if _, errOut, code := e.try("epic", "reviewed", "1", "--note", "x"); code != 1 || !strings.Contains(errOut, "phase 1 is not stale") {
		t.Fatalf("not stale: exit %d, %s", code, errOut)
	}
	if _, errOut, code := e.try("epic", "reviewed", "9", "--note", "x"); code != 1 || !strings.Contains(errOut, "no phase 9") {
		t.Fatalf("unknown: exit %d, %s", code, errOut)
	}

	// Way around #1: reviewed refuses while the phase has validation errors.
	e.setSpecStatus("alpha", "02", plan.Abandoned) // beta's anchor
	_, errOut, code := e.try("epic", "reviewed", "2", "--note", "revised")
	if code != 1 || !strings.Contains(errOut, "phase 2 doesn't validate") || !strings.Contains(errOut, "abandoned") {
		t.Fatalf("invalid phase: exit %d, %s", code, errOut)
	}
	if !e.loadEpic("big").Phase(2).Stale {
		t.Fatal("refused reviewed cleared the flag")
	}
	pl2, _ := e.phaseIn("beta").ReadLog()
	if len(pl2) != len(pl) {
		t.Fatal("refused reviewed wrote to the phase log")
	}
	e.setSpecStatus("alpha", "02", plan.AwaitingYou)

	out = e.run("epic", "reviewed", "2", "--note", "re-split beta 02 for the new API")
	if !strings.Contains(out, "phase 2 reviewed") {
		t.Fatalf("reviewed: %s", out)
	}
	ep = e.loadEpic("big")
	if p := ep.Phase(2); p.Stale || !p.StaleSince.IsZero() || p.StaleReason != "" {
		t.Fatalf("not cleared: %+v", p)
	}
	el, _ = ep.ReadLog()
	last = el[len(el)-1]
	if last.Type != "reviewed" || !strings.Contains(last.Body, "re-split beta 02") {
		t.Fatalf("epic log: %+v", last)
	}
	pl, _ = e.phaseIn("beta").ReadLog()
	if pe := pl[len(pl)-1]; pe.Type != "reviewed" || !strings.Contains(pe.Body, "re-split beta 02") {
		t.Fatalf("phase log: %+v", pe)
	}
	if got := e.run("next", beta); !strings.Contains(got, "01 one · new") {
		t.Fatalf("next after reviewed: %s", got)
	}
	// the anchor (alpha 02) must exist on origin before the phase can be assigned
	git(t, e.repo, "push", "origin", "develop:refs/heads/prstk/alpha/02-two")
	if out := e.run("assign", "01", "--worker", "w1", beta); strings.Contains(out, "stale") {
		t.Fatalf("assign: %s", out)
	}
	if _, errOut, _ := e.try("validate", beta); strings.Contains(errOut, "stale") {
		t.Fatalf("validate still warns: %s", errOut)
	}
}

func TestEpicReplanRefusals(t *testing.T) {
	e := epicTwoPhases(t)
	for _, c := range []struct {
		args []string
		code int
		want string
	}{
		{[]string{"epic", "replan", "x"}, 2, "--phases is required"},
		{[]string{"epic", "replan", "--phases", ",", "x"}, 2, "--phases is required"},
		{[]string{"epic", "replan", "--phases", "a", "x"}, 2, "not a phase number"},
		{[]string{"epic", "replan", "--phases", "0", "x"}, 2, "not a phase number"},
		{[]string{"epic", "replan", "--phases", "2"}, 2, "give the message"},
		{[]string{"epic", "replan", "--phases", "7", "x"}, 1, "no phase 7"},
		{[]string{"epic", "replan", "--phases", "2", "--epic", "nope", "x"}, 1, `epic "nope" not found`},
	} {
		_, errOut, code := e.try(c.args...)
		if code != c.code || !strings.Contains(errOut, c.want) {
			t.Errorf("%v: exit %d, %s", c.args, code, errOut)
		}
	}
	// a merged phase and an archived phase can't be re-planned
	e.setSpecStatus("alpha", "01", plan.Merged)
	e.setSpecStatus("alpha", "02", plan.Merged)
	if _, errOut, code := e.try("epic", "replan", "--phases", "1,2", "x"); code != 1 || !strings.Contains(errOut, "phase 1 is already merged") {
		t.Fatalf("merged: exit %d, %s", code, errOut)
	}
	if st := e.loadEpic("big").StalePhases(); len(st) != 0 {
		t.Fatalf("a refused replan marked phases: %v", st)
	}
	if l, _ := e.loadEpic("big").ReadLog(); l[len(l)-1].Type == "replan" {
		t.Fatal("a refused replan logged")
	}
	os.MkdirAll(plan.ArchiveRoot(e.repoDir()), 0o755)
	if err := os.Rename(filepath.Join(e.repoDir(), e.phaseName("alpha")), plan.ArchivePath(e.repoDir(), e.phaseName("alpha"))); err != nil {
		t.Fatal(err)
	}
	if _, errOut, code := e.try("epic", "replan", "--phases", "1", "x"); code != 1 || !strings.Contains(errOut, "phase 1 is archived") {
		t.Fatalf("archived: exit %d, %s", code, errOut)
	}
}

func TestEpicReplanRemarkKeepsSince(t *testing.T) {
	e := epicTwoPhases(t)
	e.run("epic", "replan", "--phases", "2", "first reason")
	first := e.now
	e.now = e.now.Add(3 * 3600e9)
	e.run("epic", "replan", "--phases", "2", "second reason")
	p := e.loadEpic("big").Phase(2)
	if p.StaleReason != "second reason" || !p.StaleSince.Equal(first) {
		t.Fatalf("re-mark: %+v", p)
	}
	if l, _ := e.loadEpic("big").ReadLog(); logTypes(l)[len(l)-1] != "replan" || logTypes(l)[len(l)-2] != "replan" {
		t.Fatalf("both replans logged: %v", logTypes(l))
	}
}

// Way around #2 and #3: work already assigned in a stale phase keeps running;
// replan lists it so the director can message the worker.
func TestEpicReplanListsRunningWork(t *testing.T) {
	e := epicTwoPhases(t)
	alpha := "--initiative=" + e.phaseName("alpha")
	e.run("add", "03", "three", "--title", "Three", alpha)
	e.run("assign", "01", "--worker", "w1", alpha)

	out := e.run("epic", "replan", "--phases", "1", "rethink alpha")
	if !strings.Contains(out, "still holding a worker slot (they keep running; message them): 01 in-progress (w1)") {
		t.Fatalf("running work not listed:\n%s", out)
	}
	if !strings.Contains(out, "other open PRs: 02 planned, 03 planned") {
		t.Fatalf("open PRs not listed:\n%s", out)
	}
	if !strings.Contains(out, "new assigns and fix work here are blocked") {
		t.Fatalf("fix work not mentioned:\n%s", out)
	}
	// the running PR is untouched, the planned one is blocked
	if st := e.phaseIn("alpha").PR("01").Status; st != plan.InProgress {
		t.Fatalf("running PR changed: %s", st)
	}
	if _, errOut, code := e.try("assign", "03", "--worker", "w2", alpha); code != 1 || !strings.Contains(errOut, "phase 1 is stale") {
		t.Fatalf("assign in stale phase: exit %d, %s", code, errOut)
	}
}

// Way around #4: a phase added after a replan isn't stale.
func TestEpicPhaseAddedAfterReplanIsNotStale(t *testing.T) {
	e := epicTwoPhases(t)
	e.run("epic", "replan", "--phases", "2", "beta needs rework")
	e.run("epic", "phase", "big", "3", "gamma", "--title", "Gamma", "--anchor", "02")
	ep := e.loadEpic("big")
	if ep.Phase(3).Stale || !ep.Phase(2).Stale {
		t.Fatalf("stale: %v", ep.StalePhases())
	}
	in, err := ep.LoadPhase(3)
	if err != nil {
		t.Fatal(err)
	}
	if err := in.PhaseGate(); err != nil {
		t.Fatalf("new phase gated: %v", err)
	}
}

func TestEpicReplanLogNamesPhases(t *testing.T) {
	e := epicTwoPhases(t)
	e.run("epic", "replan", "--phases", "1,2", "both change")
	l, _ := e.loadEpic("big").ReadLog()
	if b := l[len(l)-1].Body; !strings.HasPrefix(b, "phases 1, 2 marked stale") {
		t.Fatalf("epic log: %q", b)
	}
	e.run("epic", "replan", "--phases", "2", "just beta")
	l, _ = e.loadEpic("big").ReadLog()
	if b := l[len(l)-1].Body; !strings.HasPrefix(b, "phase 2 marked stale") {
		t.Fatalf("epic log: %q", b)
	}
}
