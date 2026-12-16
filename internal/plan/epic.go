package plan

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"time"

	"gopkg.in/yaml.v3"
)

// An epic groups several initiatives (its phases) under one plan:
// <repoDir>/epics/<slug>/ holds EPIC.md (frontmatter owned by prstk, body by
// the director), LOG.md and HANDOFF.md. Phases stay ordinary initiatives at
// <repoDir>/<name>/; their PLAN.md names the epic, the phase number and the
// anchor PR in the previous phase.

// Markers of EPIC.md's generated phase table.
const (
	EpicBegin = "<!-- prstk:epic:begin -->"
	EpicEnd   = "<!-- prstk:epic:end -->"
)

// EpicPhase is one entry of EPIC.md's phases list.
type EpicPhase struct {
	Phase       int       `yaml:"phase"`
	Initiative  string    `yaml:"initiative"` // dir name under the repo dir
	Title       string    `yaml:"title"`
	Stale       bool      `yaml:"stale"`
	StaleSince  time.Time `yaml:"stale_since"`
	StaleReason string    `yaml:"stale_reason"`
}

// EpicMeta is EPIC.md frontmatter.
type EpicMeta struct {
	Epic       string      `yaml:"epic"`
	Repo       string      `yaml:"repo"`
	BaseBranch string      `yaml:"base_branch"`
	Created    time.Time   `yaml:"created"`
	MaxWorkers int         `yaml:"max_workers"`
	Phases     []EpicPhase `yaml:"phases"`
}

func (m EpicMeta) node() *yaml.Node {
	phases := &yaml.Node{Kind: yaml.SequenceNode, Tag: "!!seq"}
	for _, p := range m.Phases {
		phases.Content = append(phases.Content, newMap().
			add("phase", scalar(p.Phase)).
			add("initiative", scalar(p.Initiative)).
			add("title", scalar(p.Title)).
			add("stale", scalar(p.Stale)).
			add("stale_since", scalar(p.StaleSince.Truncate(time.Second))).
			add("stale_reason", scalar(p.StaleReason)).n)
	}
	return newMap().
		add("epic", scalar(m.Epic)).
		add("repo", scalar(m.Repo)).
		add("base_branch", scalar(m.BaseBranch)).
		add("created", scalar(m.Created.Truncate(time.Second))).
		add("max_workers", scalar(m.MaxWorkers)).
		add("phases", phases).n
}

// Epic is one loaded epic directory.
type Epic struct {
	Dir     string // ~/.pr-plans/<repo>/epics/<slug>
	Slug    string
	RepoKey string
	Meta    EpicMeta

	doc *Doc
}

// EpicsDir is where a repo's epics live: <repoDir>/epics.
func EpicsDir(repoDir string) string { return filepath.Join(repoDir, "epics") }

// ListEpics lists the epic slugs under a repo dir (dirs holding EPIC.md),
// sorted. A repo without epics gives none and no error.
func ListEpics(repoDir string) ([]string, error) {
	entries, err := os.ReadDir(EpicsDir(repoDir))
	if errors.Is(err, os.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	var out []string
	for _, e := range entries {
		if !e.IsDir() || strings.HasPrefix(e.Name(), ".") || strings.HasPrefix(e.Name(), "_") {
			continue
		}
		if _, err := os.Stat(filepath.Join(EpicsDir(repoDir), e.Name(), "EPIC.md")); err == nil {
			out = append(out, e.Name())
		}
	}
	sort.Strings(out)
	return out, nil
}

// LoadEpic parses dir/EPIC.md.
func LoadEpic(dir string) (*Epic, error) {
	dir, err := filepath.Abs(dir)
	if err != nil {
		return nil, err
	}
	e := &Epic{Dir: dir, Slug: filepath.Base(dir), RepoKey: filepath.Base(filepath.Dir(filepath.Dir(dir)))}
	d, err := LoadDoc(e.EpicPath())
	if err != nil {
		return nil, err
	}
	if err := d.Decode(&e.Meta); err != nil {
		return nil, err
	}
	sort.SliceStable(e.Meta.Phases, func(i, j int) bool { return e.Meta.Phases[i].Phase < e.Meta.Phases[j].Phase })
	e.doc = d
	return e, nil
}

// NewEpic returns an epic for dir that hasn't been written yet; Save or
// SaveBody creates EPIC.md.
func NewEpic(dir string, meta EpicMeta) *Epic {
	return &Epic{Dir: dir, Slug: filepath.Base(dir), RepoKey: filepath.Base(filepath.Dir(filepath.Dir(dir))), Meta: meta}
}

func (e *Epic) EpicPath() string    { return filepath.Join(e.Dir, "EPIC.md") }
func (e *Epic) LogPath() string     { return filepath.Join(e.Dir, "LOG.md") }
func (e *Epic) HandoffPath() string { return filepath.Join(e.Dir, "HANDOFF.md") }
func (e *Epic) LockPath() string    { return filepath.Join(e.Dir, ".lock") }

// RepoDir is ~/.pr-plans/<repo>.
func (e *Epic) RepoDir() string { return filepath.Dir(filepath.Dir(e.Dir)) }

// Body is EPIC.md's body as last loaded or saved.
func (e *Epic) Body() string {
	if e.doc == nil {
		return ""
	}
	return e.doc.Body
}

// Save writes the frontmatter atomically; the body is re-read from disk so
// the director's edits survive.
func (e *Epic) Save() error { return e.SaveBody(nil) }

// SaveBody re-reads EPIC.md, writes the frontmatter, and replaces the body
// with body(old) when body is non-nil.
func (e *Epic) SaveBody(body func(old string) string) error {
	d, err := LoadDoc(e.EpicPath())
	if err != nil {
		if !errors.Is(err, os.ErrNotExist) {
			return err
		}
		d = NewDoc(e.EpicPath(), "")
	}
	d.Set(e.Meta.node())
	if body != nil {
		d.Body = body(d.Body)
	}
	e.doc = d
	return d.Save()
}

// Phase returns phase n's entry, or nil.
func (e *Epic) Phase(n int) *EpicPhase {
	for i := range e.Meta.Phases {
		if e.Meta.Phases[i].Phase == n {
			return &e.Meta.Phases[i]
		}
	}
	return nil
}

// PhaseOf returns the entry whose initiative is the given dir name, or nil.
func (e *Epic) PhaseOf(initiative string) *EpicPhase {
	for i := range e.Meta.Phases {
		if e.Meta.Phases[i].Initiative == initiative {
			return &e.Meta.Phases[i]
		}
	}
	return nil
}

// InitiativeDir is phase n's initiative dir: the active one, else the
// archived copy (archived is then true).
func (e *Epic) InitiativeDir(n int) (dir string, archived bool, err error) {
	p := e.Phase(n)
	if p == nil {
		return "", false, fmt.Errorf("epic %s has no phase %d", e.Slug, n)
	}
	if p.Initiative == "" {
		return "", false, fmt.Errorf("epic %s phase %d names no initiative", e.Slug, n)
	}
	active := filepath.Join(e.RepoDir(), p.Initiative)
	if isInitiative(active) {
		return active, false, nil
	}
	arch := ArchivePath(e.RepoDir(), p.Initiative)
	if isInitiative(arch) {
		return arch, true, nil
	}
	return "", false, fmt.Errorf("phase %d initiative %s not found (neither active nor under _archive/)", n, p.Initiative)
}

// LoadPhase loads phase n's initiative, active or archived.
func (e *Epic) LoadPhase(n int) (*Initiative, error) {
	dir, _, err := e.InitiativeDir(n)
	if err != nil {
		return nil, err
	}
	in, err := LoadInitiative(dir)
	if err != nil {
		return nil, err
	}
	in.epic, in.epicLoaded = e, true
	return in, nil
}

// MaxWorkers is the epic-wide worker cap: EPIC.md, then config.yaml, then 2.
func (e *Epic) MaxWorkers() int {
	if e.Meta.MaxWorkers > 0 {
		return e.Meta.MaxWorkers
	}
	if c, err := LoadConfig(e.RepoDir()); err == nil && c.MaxWorkers > 0 {
		return c.MaxWorkers
	}
	return 2
}

// AppendLog appends an entry to the epic's LOG.md, in the initiative LOG
// format ("## <now> · <typ> · <author>" then msg), so ParseLog reads it.
func (e *Epic) AppendLog(typ, author, msg string, now time.Time) error {
	f, err := os.OpenFile(e.LogPath(), os.O_APPEND|os.O_CREATE|os.O_WRONLY, 0o644)
	if err != nil {
		return err
	}
	defer f.Close()
	msg = strings.TrimRight(strings.ReplaceAll(msg, "\r\n", "\n"), " \t\r\n")
	_, err = fmt.Fprintf(f, "\n## %s · %s · %s\n%s\n", now.Format("2006-01-02 15:04"), typ, author, msg)
	return err
}

// ReadLog returns the epic's LOG.md entries (none when the file is missing).
func (e *Epic) ReadLog() ([]LogEntry, error) {
	b, err := os.ReadFile(e.LogPath())
	if errors.Is(err, os.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	return ParseLog(string(b), time.Local), nil
}

// PhaseSummary is one phase's progress, for EPIC.md's generated table,
// `prstk epic show` and the board.
type PhaseSummary struct {
	EpicPhase
	Anchor   string         // PLAN.md anchor ("" when unset or unloadable)
	Archived bool           // the initiative is under _archive/
	Counts   map[Status]int // PRs by status, abandoned included
	Open     int            // neither merged nor abandoned
	Merged   int
	Total    int // all PRs except abandoned (Open + Merged)
	Err      error
}

// Summaries loads every phase and counts its PRs. A phase that can't be
// loaded keeps its EPIC.md entry and carries Err.
func (e *Epic) Summaries() []PhaseSummary {
	out := make([]PhaseSummary, 0, len(e.Meta.Phases))
	for _, p := range e.Meta.Phases {
		s := PhaseSummary{EpicPhase: p, Counts: map[Status]int{}}
		_, s.Archived, s.Err = e.InitiativeDir(p.Phase)
		var in *Initiative
		if s.Err == nil {
			in, s.Err = e.LoadPhase(p.Phase)
		}
		if in != nil {
			s.Anchor = in.Meta.Anchor
			for _, pr := range in.PRs {
				s.Counts[pr.Status]++
				switch pr.Status {
				case Abandoned:
					continue
				case Merged:
					s.Merged++
				default:
					s.Open++
				}
				s.Total++
			}
		}
		out = append(out, s)
	}
	return out
}

// Block renders the generated phase table that sits between EpicBegin and
// EpicEnd in EPIC.md.
func (e *Epic) Block() string {
	var b strings.Builder
	b.WriteString("## Phases\n\n")
	if len(e.Meta.Phases) == 0 {
		b.WriteString("_No phases yet: `prstk epic phase " + e.Slug + " 1 <slug> --title \"…\"`._\n")
		return b.String()
	}
	b.WriteString("| Phase | Initiative | Title | Anchor | PRs open/merged/total | Stale |\n")
	b.WriteString("|---|---|---|---|---|---|\n")
	for _, s := range e.Summaries() {
		name := s.Initiative
		if s.Archived {
			name += " (archived)"
		}
		anchor := s.Anchor
		if anchor == "" && s.Phase > 1 {
			anchor = "unset"
		}
		prs := fmt.Sprintf("%d/%d/%d", s.Open, s.Merged, s.Total)
		if s.Err != nil {
			prs = "missing"
		}
		stale := ""
		if s.Stale {
			stale = "since " + s.StaleSince.Local().Format("2006-01-02 15:04")
			if s.StaleReason != "" {
				stale += ": " + s.StaleReason
			}
		}
		fmt.Fprintf(&b, "| %d | %s | %s | %s | %s | %s |\n", s.Phase, cell(name), cell(s.Title), cell(anchor), prs, cell(stale))
	}
	return b.String()
}

func cell(s string) string {
	return strings.ReplaceAll(strings.ReplaceAll(s, "|", `\|`), "\n", " ")
}

// WriteBlock regenerates EPIC.md's phase table, leaving the rest of the
// body alone (the block is appended when its markers are missing).
func (e *Epic) WriteBlock() error {
	block := e.Block()
	return e.SaveBody(func(old string) string { return replaceBlock(old, EpicBegin, EpicEnd, block) })
}

// replaceBlock is render.ReplaceBlock (plan can't import render).
func replaceBlock(doc, begin, end, content string) string {
	block := begin + "\n" + strings.TrimRight(content, "\n") + "\n" + end
	if i := strings.Index(doc, begin); i >= 0 {
		if j := strings.Index(doc[i:], end); j >= 0 {
			return doc[:i] + block + doc[i+j+len(end):]
		}
	}
	sep := ""
	if doc != "" && !strings.HasSuffix(doc, "\n\n") {
		if strings.HasSuffix(doc, "\n") {
			sep = "\n"
		} else {
			sep = "\n\n"
		}
	}
	return doc + sep + block + "\n"
}

// Validate checks EPIC.md and the cross-phase rules: phases numbered 1..N,
// each phase's initiative exists (active or archived) and its PLAN.md names
// this epic and phase, and every phase n ≥ 2 has a valid anchor in phase
// n-1. Issues are prefixed "phase <n>: " where they concern one phase. It
// doesn't run each phase's own Initiative.Validate.
func (e *Epic) Validate() []Issue {
	var out []Issue
	add := func(err bool, f string, a ...any) { out = append(out, Issue{Error: err, Msg: fmt.Sprintf(f, a...)}) }
	if e.Meta.Epic != e.Slug {
		add(true, "EPIC.md epic is %q, the directory is %q", e.Meta.Epic, e.Slug)
	}
	if strings.TrimSpace(e.Meta.BaseBranch) == "" {
		add(true, "EPIC.md base_branch is empty")
	}
	seen := map[string]int{}
	for i, p := range e.Meta.Phases {
		if p.Phase != i+1 {
			add(true, "phases must be numbered 1..%d with no gaps or duplicates; entry %d is phase %d", len(e.Meta.Phases), i+1, p.Phase)
		}
		if p.Initiative != "" {
			if prev, ok := seen[p.Initiative]; ok {
				add(true, "phase %d: initiative %s is also phase %d", p.Phase, p.Initiative, prev)
			}
			seen[p.Initiative] = p.Phase
		}
		if p.Stale && strings.TrimSpace(p.StaleReason) == "" {
			add(false, "phase %d: stale without stale_reason", p.Phase)
		}
	}
	for _, p := range e.Meta.Phases {
		in, err := e.LoadPhase(p.Phase)
		if err != nil {
			add(true, "phase %d: %v", p.Phase, err)
			continue
		}
		if in.Meta.Epic != e.Slug {
			add(true, "phase %d: %s PLAN.md epic is %q, want %q", p.Phase, p.Initiative, in.Meta.Epic, e.Slug)
		}
		if in.Meta.Phase != p.Phase {
			add(true, "phase %d: %s PLAN.md phase is %d", p.Phase, p.Initiative, in.Meta.Phase)
		}
		for _, is := range in.anchorIssues() {
			is.Msg = fmt.Sprintf("phase %d: %s", p.Phase, is.Msg)
			out = append(out, is)
		}
	}
	return out
}

// ---- the epic side of an Initiative ----

// InEpic reports whether PLAN.md names an epic.
func (in *Initiative) InEpic() bool { return in.Meta.Epic != "" }

// Archived reports whether the initiative was loaded from _archive/.
func (in *Initiative) Archived() bool { return filepath.Base(in.RepoDir()) == "_archive" }

// repoRoot is ~/.pr-plans/<repo>, also for an archived initiative.
func (in *Initiative) repoRoot() string {
	if in.Archived() {
		return filepath.Dir(in.RepoDir())
	}
	return in.RepoDir()
}

// Epic loads (once) the epic PLAN.md names. It fails when the initiative
// isn't in an epic or EPIC.md is missing or unreadable.
func (in *Initiative) Epic() (*Epic, error) {
	if !in.InEpic() {
		return nil, fmt.Errorf("initiative %s is not in an epic", in.Name)
	}
	if !in.epicLoaded {
		in.epicLoaded = true
		in.epic, in.epicErr = LoadEpic(filepath.Join(EpicsDir(in.repoRoot()), in.Meta.Epic))
		if in.epicErr != nil {
			if errors.Is(in.epicErr, os.ErrNotExist) {
				in.epicErr = fmt.Errorf("epic %s not found", in.Meta.Epic)
			} else {
				in.epicErr = fmt.Errorf("epic %s not found: %w", in.Meta.Epic, in.epicErr)
			}
		}
	}
	return in.epic, in.epicErr
}

// PrevPhase loads phase n-1 (active or archived); nil, nil for phase 1 or
// an initiative outside an epic.
func (in *Initiative) PrevPhase() (*Initiative, error) {
	if !in.InEpic() || in.Meta.Phase <= 1 {
		return nil, nil
	}
	e, err := in.Epic()
	if err != nil {
		return nil, err
	}
	return e.LoadPhase(in.Meta.Phase - 1)
}

// Anchor is phase n-1's anchor spec: nil when not in an epic, phase 1, or
// the anchor is unset. prev is phase n-1 (also returned when the anchor is
// unset but the phase loads); prev.Archived() reports that phase n-1 is torn
// down, and the anchor is then merged. An anchor id missing from phase n-1
// is an error.
func (in *Initiative) Anchor() (anchor *Spec, prev *Initiative, err error) {
	prev, err = in.PrevPhase()
	if err != nil || prev == nil {
		return nil, prev, err
	}
	if in.Meta.Anchor == "" {
		return nil, prev, nil
	}
	anchor = prev.PR(in.Meta.Anchor)
	if anchor == nil {
		return nil, prev, fmt.Errorf("anchor %s is not a PR of phase %d (%s)", in.Meta.Anchor, prev.Meta.Phase, prev.Name)
	}
	return anchor, prev, nil
}

// Upstream is p's effective parent: its in-initiative parent, or for a root
// PR (Parent == "") of phase n ≥ 2, the anchor in phase n-1. nil when none.
// cross is true when it came from the previous phase.
func (in *Initiative) Upstream(p *Spec) (up *Spec, cross bool, err error) {
	if p.Parent != "" {
		return in.PR(p.Parent), false, nil
	}
	a, _, err := in.Anchor()
	if err != nil || a == nil {
		return nil, false, err
	}
	return a, true, nil
}

// PhaseGate is nil unless this initiative's phase is stale (or its epic is
// missing, or doesn't list it): then it is the error assign and next report.
// An archived phase is never gated.
func (in *Initiative) PhaseGate() error {
	if !in.InEpic() || in.Archived() {
		return nil
	}
	e, err := in.Epic()
	if err != nil {
		return err
	}
	p := e.PhaseOf(in.Name)
	if p == nil {
		return fmt.Errorf("epic %s doesn't list %s as a phase", e.Slug, in.Name)
	}
	if p.Stale {
		reason := strings.TrimSpace(p.StaleReason)
		if reason == "" {
			reason = "no reason recorded"
		}
		return fmt.Errorf("phase %d is stale since %s: %s; revise it, then prstk epic reviewed %d",
			p.Phase, p.StaleSince.Local().Format("2006-01-02 15:04"), reason, p.Phase)
	}
	return nil
}

// epicIssues are the epic problems `prstk validate` reports inside a phase:
// a missing epic, a phase EPIC.md doesn't list, and the anchor rules.
func (in *Initiative) epicIssues() []Issue {
	if !in.InEpic() {
		return nil
	}
	e, err := in.Epic()
	if err != nil {
		return []Issue{{Error: true, Msg: err.Error()}}
	}
	var out []Issue
	if p := e.PhaseOf(in.Name); p == nil {
		out = append(out, Issue{Error: true, Msg: fmt.Sprintf("epic %s doesn't list %s as a phase", e.Slug, in.Name)})
	} else if p.Phase != in.Meta.Phase {
		out = append(out, Issue{Error: true, Msg: fmt.Sprintf("PLAN.md phase is %d, epic %s lists it as phase %d", in.Meta.Phase, e.Slug, p.Phase)})
	}
	out = append(out, in.anchorIssues()...)
	return append(out, in.staleIssues()...)
}

// anchorIssues: phase n ≥ 2 needs an anchor (a warning while unset, an error
// once any of its PRs has started) that exists in phase n-1 and isn't
// abandoned.
func (in *Initiative) anchorIssues() []Issue {
	if !in.InEpic() || in.Meta.Phase <= 1 {
		if in.InEpic() && in.Meta.Phase == 1 && in.Meta.Anchor != "" {
			return []Issue{{Error: true, Msg: fmt.Sprintf("phase 1 can't have an anchor (anchor is %s)", in.Meta.Anchor)}}
		}
		if in.InEpic() && in.Meta.Phase < 1 {
			return []Issue{{Error: true, Msg: fmt.Sprintf("PLAN.md phase must be ≥ 1, got %d", in.Meta.Phase)}}
		}
		return nil
	}
	if in.Meta.Anchor == "" {
		started := false
		for _, p := range in.PRs {
			if p.Status.Started() {
				started = true
				break
			}
		}
		return []Issue{{Error: started, Msg: fmt.Sprintf("phase %d has no anchor (prstk epic anchor %s %d <id>)", in.Meta.Phase, in.Meta.Epic, in.Meta.Phase)}}
	}
	a, _, err := in.Anchor()
	if err != nil {
		return []Issue{{Error: true, Msg: err.Error()}}
	}
	if a.Status == Abandoned {
		return []Issue{{Error: true, Msg: fmt.Sprintf("anchor %s in phase %d is abandoned (re-anchor the phase)", a.ID, in.Meta.Phase-1)}}
	}
	return nil
}
