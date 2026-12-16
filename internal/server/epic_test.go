package server

import (
	"context"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/Stegnerd/prstk/internal/plan"
	"github.com/Stegnerd/prstk/internal/render"
)

var epicT0 = time.Date(2026, 12, 15, 14, 30, 0, 0, time.UTC)

// epicSeed is an epic "big" with three phases under <home>/acme-shop:
// phase 1 has a spread of statuses, phase 2 one in-progress PR (anchored on
// phase 1's PR 02), phase 3 is stale. Returns the home and the phase dirs.
func epicSeed(t *testing.T) (home string, dirs [3]string) {
	t.Helper()
	home = t.TempDir()
	repoDir := filepath.Join(home, "acme-shop")
	edir := filepath.Join(plan.EpicsDir(repoDir), "big")
	os.MkdirAll(edir, 0o755)
	e := plan.NewEpic(edir, plan.EpicMeta{Epic: "big", Repo: "acme/shop", BaseBranch: "main", Created: epicT0, MaxWorkers: 3})
	prs := [3][]string{
		{"01::merged", "02:01:awaiting-you", "03:01:director-review", "04:02:in-progress", "05:04:planned"},
		{"01::in-progress", "02:01:planned"},
		{"01::planned"},
	}
	for n := 1; n <= 3; n++ {
		name := "2026-12-16-0900-p" + string(rune('0'+n))
		dir := filepath.Join(repoDir, name)
		dirs[n-1] = dir
		anchor := ""
		if n > 1 {
			anchor = "02"
		}
		in := &plan.Initiative{Dir: dir, Meta: plan.PlanMeta{Initiative: "p" + string(rune('0'+n)), Repo: "acme/shop", BaseBranch: "main",
			Created: epicT0, MaxWorkers: 2, Epic: "big", Phase: n, Anchor: anchor}}
		os.MkdirAll(filepath.Join(dir, "prs"), 0o755)
		if err := in.SavePlan(func(string) string { return "# P\n" }); err != nil {
			t.Fatal(err)
		}
		for _, spec := range prs[n-1] {
			p := strings.Split(spec, ":")
			pdir := filepath.Join(dir, "prs", p[0]+"-x")
			os.MkdirAll(pdir, 0o755)
			s := &plan.Spec{ID: p[0], Slug: "x", Title: "X " + p[0], Parent: p[1], Status: plan.Status(p[2]), StatusSince: epicT0, Model: "sonnet", Dir: pdir}
			if s.Status.NeedsPR() {
				s.PRNumber = 40 + len(p[0])
			}
			if err := s.Save(); err != nil {
				t.Fatal(err)
			}
			os.WriteFile(s.NotesPath(), nil, 0o644)
		}
		ph := plan.EpicPhase{Phase: n, Initiative: name, Title: "Phase " + string(rune('0'+n))}
		if n == 3 {
			ph.Stale, ph.StaleSince, ph.StaleReason = true, epicT0, "payment API changed in phase 1"
		}
		e.Meta.Phases = append(e.Meta.Phases, ph)
	}
	if err := e.SaveBody(func(string) string {
		return "# Big\n\n## Goal\n\nShip <b>the</b> thing.\nIn three phases.\n\n## Non-goals\n\nnot this\n"
	}); err != nil {
		t.Fatal(err)
	}
	return home, dirs
}

func status(t *testing.T, ts *httptest.Server, path string) (int, string) {
	t.Helper()
	c := &http.Client{CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
	r, err := c.Get(ts.URL + path)
	if err != nil {
		t.Fatal(err)
	}
	defer r.Body.Close()
	b := make([]byte, 1<<16)
	n, _ := r.Body.Read(b)
	if loc := r.Header.Get("Location"); loc != "" {
		return r.StatusCode, loc
	}
	return r.StatusCode, string(b[:n])
}

func TestEpicPageAndAPI(t *testing.T) {
	home, _ := epicSeed(t)
	s := New(home)
	s.Now = func() time.Time { return epicT0.Add(time.Hour) }
	ts := httptest.NewServer(s.Handler())
	defer ts.Close()

	if code, body := status(t, ts, "/e/acme-shop/big/"); code != 200 || !strings.Contains(body, `"view":"epic"`) || !strings.Contains(body, `"/api/e/acme-shop/big"`) {
		t.Fatalf("page: %d %.200s", code, body)
	}
	if code, loc := status(t, ts, "/e/acme-shop/big"); code != 301 || loc != "/e/acme-shop/big/" {
		t.Fatalf("redirect: %d %q", code, loc)
	}

	var v render.EpicView
	getJSON(t, ts.URL+"/api/e/acme-shop/big", &v)
	if v.Slug != "big" || v.Base != "main" || v.Repo != "acme/shop" || v.MaxWorkers != 3 || len(v.Phases) != 3 {
		t.Fatalf("view: %+v", v)
	}
	if v.Goal != "Ship <b>the</b> thing.\nIn three phases." {
		t.Fatalf("goal: %q", v.Goal)
	}
	// epic-wide slots: the sum of each phase's SlotsUsed.
	want := 0
	for _, d := range []string{"p1", "p2", "p3"} {
		in, err := plan.LoadInitiative(filepath.Join(home, "acme-shop", "2026-12-16-0900-"+d))
		if err != nil {
			t.Fatal(err)
		}
		want += in.SlotsUsed()
	}
	if v.SlotsUsed != want || want == 0 {
		t.Fatalf("slots %d, want %d (>0)", v.SlotsUsed, want)
	}
	p1, p2, p3 := v.Phases[0], v.Phases[1], v.Phases[2]
	if p1.Merged != 1 || p1.Total != 5 || p1.Href != "/i/acme-shop/2026-12-16-0900-p1/" || p1.Anchor != "" || p1.Stale {
		t.Fatalf("p1: %+v", p1)
	}
	counts := map[string]int{}
	for _, b := range p1.Bar {
		counts[b.Key] = b.N
	}
	if counts["merged"] != 1 || counts["awaiting"] != 1 || counts["review"] != 1 || counts["progress"] != 1 || counts["planned"] != 1 {
		t.Fatalf("p1 bar: %+v", p1.Bar)
	}
	if p2.Anchor != "02" || p2.AnchorPhase != 1 || p2.AnchorHref != "/i/acme-shop/2026-12-16-0900-p1/pr/02/" || p2.AnchorPR == 0 {
		t.Fatalf("p2 anchor: %+v", p2)
	}
	if !p3.Stale || p3.StaleReason != "payment API changed in phase 1" || !p3.StaleSince.Equal(epicT0) {
		t.Fatalf("p3 stale: %+v", p3)
	}
	if v.Merged != 1 || v.Total != 8 {
		t.Fatalf("totals %d/%d", v.Merged, v.Total)
	}
}

func TestEpicNotFound(t *testing.T) {
	home, _ := epicSeed(t)
	ts := httptest.NewServer(New(home).Handler())
	defer ts.Close()
	for _, p := range []string{
		"/e/acme-shop/nope/", "/e/nope/big/", "/api/e/acme-shop/nope", "/e/acme-shop/nope",
		"/e/acme-shop/_archive/", "/e/_archive/big/", "/e/acme-shop/../", "/api/e/acme-shop/.hidden",
		"/e/acme-shop/%2e%2e/", "/e/..%2fx/big/", "/api/e/acme-shop/..%2f..%2fconfig",
	} {
		if code, _ := status(t, ts, p); code != 404 && code != 400 && code != 301 && code != 307 {
			t.Errorf("GET %s: %d, want 404", p, code)
		}
	}
	code, body := status(t, ts, "/e/acme-shop/nope/")
	if code != 404 || !strings.Contains(body, "back to the index at /") {
		t.Fatalf("missing epic: %d %q", code, body)
	}
	// a PLAN.md-less epics dir entry is not an epic
	os.MkdirAll(filepath.Join(home, "acme-shop", "epics", "empty"), 0o755)
	if code, _ := status(t, ts, "/api/e/acme-shop/empty"); code != 404 {
		t.Fatalf("empty epic dir: %d", code)
	}
}

func TestEpicIndexGroupsPhases(t *testing.T) {
	home, _ := epicSeed(t)
	// a plain initiative in the same repo stays a separate entry
	plain := filepath.Join(home, "acme-shop", "2026-12-16-0901-solo")
	os.MkdirAll(filepath.Join(plain, "prs"), 0o755)
	in := &plan.Initiative{Dir: plain, Meta: plan.PlanMeta{Initiative: "solo", Repo: "acme/shop", BaseBranch: "main", Created: epicT0, MaxWorkers: 2}}
	in.SavePlan(func(string) string { return "# S\n" })
	ts := httptest.NewServer(New(home).Handler())
	defer ts.Close()

	var idx []indexEntry
	getJSON(t, ts.URL+"/api/initiatives", &idx)
	if len(idx) != 4 {
		t.Fatalf("index: %+v", idx)
	}
	for _, e := range idx {
		switch e.Initiative {
		case "solo":
			if e.Epic != "" || e.Phase != 0 || e.MaxWorkers != 2 {
				t.Fatalf("solo: %+v", e)
			}
		default:
			// epic-wide cap and count, not the initiative's own
			if e.Epic != "big" || e.Phase == 0 || e.MaxWorkers != 3 || e.Slots < 1 {
				t.Fatalf("phase entry: %+v", e)
			}
		}
	}
	var eps []epicEntry
	getJSON(t, ts.URL+"/api/epics", &eps)
	if len(eps) != 1 || eps[0].Key != "acme-shop/big" || eps[0].Phases != 3 || eps[0].Merged != 1 || eps[0].Total != 8 || eps[0].Stale != 1 || eps[0].MaxWorkers != 3 {
		t.Fatalf("epics: %+v", eps)
	}
	if eps[0].Slots != idx[0].Slots && idx[0].Epic == "big" {
		t.Fatalf("epic slots %d vs phase entry %d", eps[0].Slots, idx[0].Slots)
	}
	// no epics: an empty list, not null
	empty := httptest.NewServer(New(t.TempDir()).Handler())
	defer empty.Close()
	if _, b := status(t, empty, "/api/epics"); strings.TrimSpace(b) != "[]" {
		t.Fatalf("empty epics: %q", b)
	}
}

func TestPhaseBoardCarriesEpicHeader(t *testing.T) {
	home, _ := epicSeed(t)
	ts := httptest.NewServer(New(home).Handler())
	defer ts.Close()
	var b render.Board
	getJSON(t, ts.URL+"/api/i/acme-shop/2026-12-16-0900-p2", &b)
	e := b.Epic
	if e == nil || e.Slug != "big" || e.Phase != 2 || e.Phases != 3 || e.Href != "/e/acme-shop/big/" ||
		e.Anchor != "02" || e.AnchorPhase != 1 || e.AnchorHref != "/i/acme-shop/2026-12-16-0900-p1/pr/02/" {
		t.Fatalf("epic header: %+v", e)
	}
	var b1 render.Board
	getJSON(t, ts.URL+"/api/i/acme-shop/2026-12-16-0900-p1", &b1)
	if b1.Epic == nil || b1.Epic.Phase != 1 || b1.Epic.Anchor != "" {
		t.Fatalf("phase 1 header: %+v", b1.Epic)
	}
	// outside an epic the key is absent
	home2, dir := setup(t)
	ts2 := httptest.NewServer(New(home2).Handler())
	defer ts2.Close()
	_ = dir
	var raw map[string]any
	getJSON(t, ts2.URL+"/api/i/dalton-sample_proj/2026-11-03-1415-pokemon-api", &raw)
	if _, ok := raw["epic"]; ok {
		t.Fatalf("non-epic board has epic: %v", raw["epic"])
	}
}

func TestEpicArchivedPhase(t *testing.T) {
	home, dirs := epicSeed(t)
	repoDir := filepath.Join(home, "acme-shop")
	os.MkdirAll(plan.ArchiveRoot(repoDir), 0o755)
	if err := os.Rename(dirs[0], plan.ArchivePath(repoDir, filepath.Base(dirs[0]))); err != nil {
		t.Fatal(err)
	}
	ts := httptest.NewServer(New(home).Handler())
	defer ts.Close()
	var v render.EpicView
	getJSON(t, ts.URL+"/api/e/acme-shop/big", &v)
	p1, p2 := v.Phases[0], v.Phases[1]
	if !p1.Archived || p1.Href != "/a/acme-shop/2026-12-16-0900-p1/" || p1.Merged != 1 || p1.Error != "" {
		t.Fatalf("archived phase: %+v", p1)
	}
	if p2.AnchorHref != "/a/acme-shop/2026-12-16-0900-p1/pr/02/" {
		t.Fatalf("anchor into archive: %+v", p2)
	}
	// archived phase holds no slots
	var idx []indexEntry
	getJSON(t, ts.URL+"/api/initiatives", &idx)
	if len(idx) != 2 {
		t.Fatalf("archived phase should leave the active index: %+v", idx)
	}
	for _, e := range idx {
		if e.Epic != "big" || e.Slots != 1 {
			t.Fatalf("epic-wide slots without the archived phase: %+v", e)
		}
	}
	// the archived phase's own board links up to the epic
	var b render.Board
	getJSON(t, ts.URL+"/api/a/acme-shop/2026-12-16-0900-p1", &b)
	if b.Epic == nil || b.Epic.Href != "/e/acme-shop/big/" {
		t.Fatalf("archived board epic: %+v", b.Epic)
	}
}

func TestEpicMissingFileKeepsPhaseBoards(t *testing.T) {
	home, _ := epicSeed(t)
	os.Remove(filepath.Join(home, "acme-shop", "epics", "big", "EPIC.md"))
	ts := httptest.NewServer(New(home).Handler())
	defer ts.Close()
	var b render.Board
	getJSON(t, ts.URL+"/api/i/acme-shop/2026-12-16-0900-p2", &b)
	if b.Epic == nil || b.Epic.Slug != "big" || b.Epic.Phases != 0 || b.Epic.Href != "" {
		t.Fatalf("orphan header: %+v", b.Epic)
	}
	var idx []indexEntry
	getJSON(t, ts.URL+"/api/initiatives", &idx)
	if len(idx) != 3 || idx[0].MaxWorkers != 2 {
		t.Fatalf("orphan index: %+v", idx)
	}
}

func TestEpicSSE(t *testing.T) {
	home, dirs := epicSeed(t)
	s := New(home)
	s.Poll = 20 * time.Millisecond
	ts := httptest.NewServer(s.Handler())
	defer ts.Close()
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel() // runs before ts.Close, ending the SSE request
	go s.watch(ctx)
	got := sseEvents(t, ctx, ts.URL)
	time.Sleep(80 * time.Millisecond)

	wait := func(want string) {
		t.Helper()
		select {
		case k := <-got:
			if k != want {
				t.Fatalf("event %q, want %q", k, want)
			}
		case <-time.After(2 * time.Second):
			t.Fatalf("no event %q", want)
		}
	}
	// EPIC.md change -> epic key
	p := filepath.Join(home, "acme-shop", "epics", "big", "EPIC.md")
	b, _ := os.ReadFile(p)
	os.WriteFile(p, []byte(strings.Replace(string(b), "max_workers: 3", "max_workers: 4", 1)), 0o644)
	wait("e/acme-shop/big")
	// a phase's PR change -> that phase's key, which the epic page also listens for
	spec := filepath.Join(dirs[1], "prs", "02-x", "spec.md")
	b, _ = os.ReadFile(spec)
	os.WriteFile(spec, []byte(strings.Replace(string(b), "status: planned", "status: in-progress", 1)), 0o644)
	wait("acme-shop/2026-12-16-0900-p2")
	// a new epic changes the list
	os.MkdirAll(filepath.Join(home, "acme-shop", "epics", "two"), 0o755)
	e2 := plan.NewEpic(filepath.Join(home, "acme-shop", "epics", "two"), plan.EpicMeta{Epic: "two", Repo: "acme/shop", BaseBranch: "main", Created: epicT0})
	e2.Save()
	wait("e/acme-shop/two")
	wait("*")
}
