package server

import (
	"net/http"
	"path/filepath"
	"sort"
	"strings"

	"github.com/Stegnerd/prstk/internal/plan"
	"github.com/Stegnerd/prstk/internal/render"
)

// registerEpic wires the epic page (/e/<repo>/<slug>/), its JSON and the
// index's epic list.
func (s *Server) registerEpic(mux *http.ServeMux) {
	mux.HandleFunc("GET /e/{repo}/{slug}/{$}", s.epicPage)
	mux.HandleFunc("GET /e/{repo}/{slug}", s.epicSlashRedirect)
	mux.HandleFunc("GET /api/e/{repo}/{slug}", s.apiEpic)
	mux.HandleFunc("GET /api/epics", s.apiEpics)
}

// lookupEpic resolves {repo}/{slug} against what is on disk. Both must pass
// safeName and EPIC.md must load; nothing else from the URL reaches the
// filesystem. On failure it writes a 404 and returns ok=false.
func (s *Server) lookupEpic(w http.ResponseWriter, r *http.Request) (*plan.Epic, bool) {
	repo, slug := r.PathValue("repo"), r.PathValue("slug")
	if !safeName(repo) || !safeName(slug) {
		http.NotFound(w, r)
		return nil, false
	}
	e, err := plan.LoadEpic(filepath.Join(plan.EpicsDir(filepath.Join(s.Home, repo)), slug))
	if err != nil {
		http.Error(w, "epic not found — back to the index at /", http.StatusNotFound)
		return nil, false
	}
	return e, true
}

func (s *Server) epicPage(w http.ResponseWriter, r *http.Request) {
	e, ok := s.lookupEpic(w, r)
	if !ok {
		return
	}
	k := "e/" + e.RepoKey + "/" + e.Slug
	writePage(w, render.PageOpts{Title: e.Slug + " · prstk", API: "/api/" + k, Events: "/events", View: render.ViewEpic, Key: k})
}

func (s *Server) epicSlashRedirect(w http.ResponseWriter, r *http.Request) {
	if _, ok := s.lookupEpic(w, r); ok {
		http.Redirect(w, r, r.URL.EscapedPath()+"/", http.StatusMovedPermanently)
	}
}

func (s *Server) apiEpic(w http.ResponseWriter, r *http.Request) {
	e, ok := s.lookupEpic(w, r)
	if !ok {
		return
	}
	v, err := render.BuildEpic(e, s.Now())
	if err != nil {
		http.Error(w, err.Error(), 500)
		return
	}
	writeJSON(w, v)
}

// epics lists epic dirs as "<repoKey>/<slug>".
func (s *Server) epics() []string {
	var out []string
	for _, repo := range s.repoDirs() {
		names, _ := plan.ListEpics(filepath.Join(s.Home, repo))
		for _, n := range names {
			out = append(out, repo+"/"+n)
		}
	}
	sort.Strings(out)
	return out
}

// epicEntry is one epic on the index; its phase initiatives are the
// /api/initiatives entries carrying the same repo_key and epic.
type epicEntry struct {
	Key        string `json:"key"` // <repoKey>/<slug>
	Epic       string `json:"epic"`
	Repo       string `json:"repo"`
	RepoKey    string `json:"repo_key"`
	Base       string `json:"base"`
	Phases     int    `json:"phases"`
	Merged     int    `json:"merged"`
	Total      int    `json:"total"`
	Stale      int    `json:"stale"` // phases marked stale
	Slots      int    `json:"slots"`
	MaxWorkers int    `json:"max_workers"`
}

func (s *Server) apiEpics(w http.ResponseWriter, r *http.Request) {
	list := []epicEntry{}
	for _, k := range s.epics() {
		repo, slug, _ := strings.Cut(k, "/")
		e, err := plan.LoadEpic(filepath.Join(plan.EpicsDir(filepath.Join(s.Home, repo)), slug))
		if err != nil {
			continue
		}
		v, err := render.BuildEpic(e, s.Now())
		if err != nil {
			continue
		}
		stale := 0
		for _, p := range v.Phases {
			if p.Stale {
				stale++
			}
		}
		list = append(list, epicEntry{Key: v.Key, Epic: v.Slug, Repo: v.Repo, RepoKey: v.RepoKey, Base: v.Base, Phases: len(v.Phases),
			Merged: v.Merged, Total: v.Total, Stale: stale, Slots: v.SlotsUsed, MaxWorkers: v.MaxWorkers})
	}
	writeJSON(w, list)
}

// epicSlots is the number of slots the epic's active phases hold together.
func epicSlots(e *plan.Epic) int {
	n := 0
	for _, p := range e.Meta.Phases {
		if _, archived, err := e.InitiativeDir(p.Phase); err != nil || archived {
			continue
		}
		if in, err := e.LoadPhase(p.Phase); err == nil {
			n += in.SlotsUsed()
		}
	}
	return n
}
