package cli

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"github.com/spf13/cobra"

	"github.com/Stegnerd/prstk/internal/plan"
)

// ---- registration hook ----

// epicSubs are the `prstk epic` subcommands other files add through
// registerEpicSub.
var epicSubs []func(a *App) *cobra.Command

// registerEpicSub adds a `prstk epic` subcommand from its own file:
//
//	func init() { registerEpicSub(func(a *App) *cobra.Command { … }) }
//
// The builder runs once per command tree (per Run), so flag variables
// declared inside it never leak between invocations. Wrap RunE with a.runE
// and add --json with a.jsonFlag.
func registerEpicSub(f func(a *App) *cobra.Command) { epicSubs = append(epicSubs, f) }

// runE wraps a RunE body so Run can tell usage errors (exit 2) from command
// failures (exit 1), like the root command's own subcommands.
func (a *App) runE(fn func(args []string) error) func(*cobra.Command, []string) error {
	return func(_ *cobra.Command, args []string) error {
		a.parsed = true
		return fn(args)
	}
}

// jsonFlag adds --json to c.
func (a *App) jsonFlag(c *cobra.Command) {
	c.Flags().BoolVar(&a.jsonOut, "json", false, "JSON output")
}

// epicCmd builds `prstk epic` with its own subcommands plus the registered
// ones.
func (a *App) epicCmd() *cobra.Command {
	ep := &cobra.Command{
		Use:   "epic",
		Short: "Plan and track an epic: several initiatives run as ordered phases",
	}
	sub := func(use, short string, args cobra.PositionalArgs, fn func(args []string) error) *cobra.Command {
		c := &cobra.Command{Use: use, Short: short, Args: args, RunE: a.runE(fn)}
		ep.AddCommand(c)
		return c
	}

	var base string
	c := sub("init <slug>", "Create an epic (EPIC.md and LOG.md under epics/<slug>/)", cobra.ExactArgs(1), func(args []string) error {
		return cmdEpicInit(a, args[0], base)
	})
	c.Flags().StringVar(&base, "base", "", "base branch for every phase (default: config default_base, then develop)")

	var ph epicPhaseOpts
	c = sub("phase [<epic>] <n> <slug>", "Create phase n's initiative and add it to the epic", cobra.RangeArgs(2, 3), func(args []string) error {
		ph.epic, args = splitEpicArg(args, 2)
		ph.n, ph.slug = args[0], args[1]
		return cmdEpicPhase(a, ph)
	})
	c.Flags().StringVar(&ph.title, "title", "", "phase title (required)")
	c.Flags().StringVar(&ph.anchor, "anchor", "", "anchor PR `id` in phase n-1 (phase ≥ 2)")
	c.MarkFlagRequired("title")

	sub("anchor [<epic>] <n> <id>", "Set phase n's anchor: the PR in phase n-1 its root PRs stack on", cobra.RangeArgs(2, 3), func(args []string) error {
		epic, rest := splitEpicArg(args, 2)
		return cmdEpicAnchor(a, epic, rest[0], rest[1])
	})

	c = sub("show [<epic>]", "Show the epic and each phase's anchor, progress and stale flag", cobra.MaximumNArgs(1), func(args []string) error {
		epic, _ := splitEpicArg(args, 0)
		return cmdEpicShow(a, epic)
	})
	a.jsonFlag(c)

	c = sub("ls", "List the repo's epics, one line each", cobra.NoArgs, func([]string) error {
		return cmdEpicLs(a)
	})
	a.jsonFlag(c)

	c = sub("validate [<epic>]", "Validate the epic and every phase; regenerate EPIC.md's phase table", cobra.MaximumNArgs(1), func(args []string) error {
		epic, _ := splitEpicArg(args, 0)
		return cmdEpicValidate(a, epic)
	})
	a.jsonFlag(c)

	for _, f := range epicSubs {
		ep.AddCommand(f(a))
	}
	return ep
}

// splitEpicArg splits an optional leading <epic> off args, given how many
// arguments follow it.
func splitEpicArg(args []string, rest int) (epic string, tail []string) {
	if len(args) > rest {
		return args[0], args[1:]
	}
	return "", args
}

// ---- resolution & locking ----

// epicRepoDir is ~/.pr-plans/<repo> for this invocation: from a cwd under
// the plans home, else the repo's origin remote, else --initiative.
func (a *App) epicRepoDir() (string, error) {
	if rel, err := filepath.Rel(a.Home, a.Cwd); err == nil && rel != "." && !strings.HasPrefix(rel, "..") {
		return filepath.Join(a.Home, strings.Split(rel, string(filepath.Separator))[0]), nil
	}
	k, err := a.repoKeyFromCwd()
	if err != nil {
		if a.initiativeFlag != "" {
			if dir, rerr := a.resolve(); rerr == nil {
				return filepath.Dir(dir), nil
			}
		}
		return "", fmt.Errorf("can't determine repo: %w (run inside the repo)", err)
	}
	return filepath.Join(a.Home, k), nil
}

// resolveEpic finds the epic a command acts on: arg when given; else the
// epic dir cwd is in; else the current initiative's epic; else the repo's
// only epic.
func (a *App) resolveEpic(arg string) (*plan.Epic, error) {
	repoDir, err := a.epicRepoDir()
	if err != nil {
		return nil, err
	}
	load := func(slug string) (*plan.Epic, error) {
		e, err := plan.LoadEpic(filepath.Join(plan.EpicsDir(repoDir), slug))
		if errors.Is(err, os.ErrNotExist) {
			return nil, fmt.Errorf("epic %q not found under %s", slug, plan.EpicsDir(repoDir))
		}
		return e, err
	}
	if arg != "" {
		return load(arg)
	}
	if rel, err := filepath.Rel(plan.EpicsDir(repoDir), a.Cwd); err == nil && rel != "." && !strings.HasPrefix(rel, "..") {
		return load(strings.Split(rel, string(filepath.Separator))[0])
	}
	if dir, err := a.resolve(); err == nil {
		if in, err := plan.LoadInitiative(dir); err == nil && in.InEpic() {
			return in.Epic()
		}
	}
	names, err := plan.ListEpics(repoDir)
	if err != nil {
		return nil, err
	}
	switch len(names) {
	case 1:
		return load(names[0])
	case 0:
		return nil, fmt.Errorf("no epics for %s (run `prstk epic init <slug>`)", filepath.Base(repoDir))
	}
	return nil, fmt.Errorf("multiple epics for %s; name one: %s", filepath.Base(repoDir), strings.Join(names, ", "))
}

// mutateEpic locks epics/<slug>/.lock, reloads the epic, runs fn, then
// regenerates EPIC.md's phase table (also after a failure, so partial
// progress shows) and prints fn's message. Lock order: take the epic lock
// before any phase initiative's lock.
func (a *App) mutateEpic(e *plan.Epic, fn func(*plan.Epic) (string, error)) error {
	lock, err := plan.AcquireLock(e.LockPath(), 30*time.Second)
	if err != nil {
		return err
	}
	defer lock.Release()
	fresh, err := plan.LoadEpic(e.Dir)
	if err != nil {
		return err
	}
	msg, ferr := fn(fresh)
	var werr error
	if again, err := plan.LoadEpic(e.Dir); err != nil {
		werr = err
	} else {
		werr = again.WriteBlock()
		*e = *again
	}
	if ferr != nil {
		return ferr
	}
	if werr != nil {
		return fmt.Errorf("%s, but regenerating EPIC.md failed: %w", msg, werr)
	}
	a.out("%s", msg)
	return nil
}

// withInitiative locks and loads the initiative at dir, runs fn (may be
// nil), then regenerates its PLAN.md block and board. Unlike mutateDir it
// prints nothing.
func (a *App) withInitiative(dir string, fn func(in *plan.Initiative) error) error {
	lock, err := plan.AcquireLock(filepath.Join(dir, ".lock"), 30*time.Second)
	if err != nil {
		return err
	}
	defer lock.Release()
	in, err := plan.LoadInitiative(dir)
	if err != nil {
		return err
	}
	var ferr error
	if fn != nil {
		ferr = fn(in)
	}
	if _, err := a.regenerate(dir); err != nil && ferr == nil {
		return err
	}
	return ferr
}

// ---- commands ----

const epicBodySkeleton = "# %s\n\n## Goal\n\n## Non-goals\n\n## Phase split\n\n## Cross-phase decisions\n\n"

func cmdEpicInit(a *App, slug, base string) error {
	if !slugRe.MatchString(slug) {
		return usageError{fmt.Sprintf("slug %q must be lowercase words joined by '-'", slug)}
	}
	rc, err := a.repoFromCwd()
	if err != nil {
		return err
	}
	repoDir := filepath.Join(a.Home, rc.key)
	cfg, err := plan.LoadConfig(repoDir)
	if err != nil {
		return err
	}
	dir := filepath.Join(plan.EpicsDir(repoDir), slug)
	reused := exists(filepath.Join(dir, "EPIC.md"))
	now := a.Now()
	if !reused {
		if base, err = a.checkBase(rc, cfg, base); err != nil {
			return err
		}
		if err := os.MkdirAll(dir, 0o755); err != nil {
			return err
		}
		maxW := cfg.MaxWorkers
		if maxW <= 0 {
			maxW = 2
		}
		e := plan.NewEpic(dir, plan.EpicMeta{
			Epic: slug, Repo: rc.owner + "/" + rc.name, BaseBranch: base, Created: now, MaxWorkers: maxW,
		})
		body := fmt.Sprintf(epicBodySkeleton, titleCase(slug)) + plan.EpicBegin + "\n" + plan.EpicEnd + "\n"
		if err := e.SaveBody(func(string) string { return body }); err != nil {
			return err
		}
	}
	e, err := plan.LoadEpic(dir)
	if err != nil {
		return err
	}
	if !exists(e.LogPath()) {
		if err := plan.WriteFileAtomic(e.LogPath(), []byte("# Log · epic "+slug+"\n")); err != nil {
			return err
		}
		if err := e.AppendLog("epic-init", "prstk", fmt.Sprintf("epic %s on %s, base %s", slug, e.Meta.Repo, e.Meta.BaseBranch), now); err != nil {
			return err
		}
	}
	verb := "created"
	if reused {
		verb = "reused"
	}
	return a.mutateEpic(e, func(e *plan.Epic) (string, error) {
		return fmt.Sprintf("%s epic %s (base %s) · %s", verb, slug, e.Meta.BaseBranch, e.EpicPath()), nil
	})
}

type epicPhaseOpts struct {
	epic, n, slug, title, anchor string
}

func parsePhase(s string) (int, error) {
	n, err := strconv.Atoi(s)
	if err != nil || n < 1 {
		return 0, usageError{fmt.Sprintf("phase %q must be a number ≥ 1", s)}
	}
	return n, nil
}

func cmdEpicPhase(a *App, o epicPhaseOpts) error {
	n, err := parsePhase(o.n)
	if err != nil {
		return err
	}
	if !slugRe.MatchString(o.slug) {
		return usageError{fmt.Sprintf("slug %q must be lowercase words joined by '-'", o.slug)}
	}
	title := strings.TrimSpace(o.title)
	if title == "" {
		return usageError{"--title is required"}
	}
	anchor := strings.TrimSpace(o.anchor)
	if anchor != "" && n == 1 {
		return usageError{"phase 1 has no anchor (it stacks on the base branch)"}
	}
	e, err := a.resolveEpic(o.epic)
	if err != nil {
		return err
	}
	rc, err := a.repoFromCwd()
	if err != nil {
		return err
	}
	if rc.key != e.RepoKey {
		return fmt.Errorf("epic %s belongs to %s, not this repo (%s)", e.Slug, e.RepoKey, rc.key)
	}
	return a.mutateEpic(e, func(e *plan.Epic) (string, error) {
		if p := e.Phase(n); p != nil {
			if strings.HasSuffix(p.Initiative, "-"+o.slug) {
				return fmt.Sprintf("phase %d already %s", n, p.Initiative), nil
			}
			return "", fmt.Errorf("phase %d already exists (%s)", n, p.Initiative)
		}
		if next := len(e.Meta.Phases) + 1; n != next {
			return "", fmt.Errorf("phases are numbered 1..N with no gaps: the next phase is %d, not %d", next, n)
		}
		if anchor != "" {
			prev, err := e.LoadPhase(n - 1)
			if err != nil {
				return "", err
			}
			if err := checkAnchorPR(prev, anchor); err != nil {
				return "", err
			}
		}
		if !a.Git.RemoteBranchExists(rc.path, e.Meta.BaseBranch) {
			return "", fmt.Errorf("base branch %q doesn't exist on origin", e.Meta.BaseBranch)
		}
		repoDir := e.RepoDir()
		dir, reused, err := a.createInitiative(rc, repoDir, plan.PlanMeta{
			Initiative: o.slug, BaseBranch: e.Meta.BaseBranch, MaxWorkers: e.MaxWorkers(),
			Epic: e.Slug, Phase: n, Anchor: anchor,
		})
		if err != nil {
			return "", err
		}
		name := filepath.Base(dir)
		if q := e.PhaseOf(name); q != nil {
			return "", fmt.Errorf("%s is already phase %d of epic %s", name, q.Phase, e.Slug)
		}
		now := a.Now()
		if reused {
			// Adopt an existing initiative with this slug, if it's free.
			if err := a.withInitiative(dir, func(in *plan.Initiative) error {
				switch {
				case in.Meta.Epic != "" && (in.Meta.Epic != e.Slug || in.Meta.Phase != n):
					return fmt.Errorf("%s is already phase %d of epic %s", name, in.Meta.Phase, in.Meta.Epic)
				case in.Meta.Epic == "" && in.Meta.BaseBranch != e.Meta.BaseBranch:
					return fmt.Errorf("%s is based on %s, the epic on %s", name, in.Meta.BaseBranch, e.Meta.BaseBranch)
				case in.Meta.Epic == "":
					in.Meta.Epic, in.Meta.Phase, in.Meta.Anchor = e.Slug, n, anchor
					if err := in.SavePlan(nil); err != nil {
						return err
					}
					return in.AppendLog(now, "epic", fmt.Sprintf("phase %d of epic %s", n, e.Slug))
				}
				return nil
			}); err != nil {
				return "", err
			}
		}
		e.Meta.Phases = append(e.Meta.Phases, plan.EpicPhase{Phase: n, Initiative: name, Title: title})
		if err := e.Save(); err != nil {
			return "", err
		}
		msg := fmt.Sprintf("phase %d %s: %s", n, name, title)
		if anchor != "" {
			msg += " · anchor " + anchor
		}
		if err := e.AppendLog("phase", "prstk", msg, now); err != nil {
			return "", err
		}
		// Regenerate the phase now that EPIC.md lists it.
		if err := a.withInitiative(dir, nil); err != nil {
			return "", err
		}
		cur := plan.ReadCurrent(repoDir)
		current := ""
		if cur == "" || !exists(filepath.Join(repoDir, cur, "PLAN.md")) {
			if err := plan.SetCurrent(repoDir, name); err != nil {
				return "", err
			}
			current = " · current"
		}
		verb := "created"
		if reused {
			verb = "adopted"
		}
		return fmt.Sprintf("%s phase %d %s (base %s)%s · %s", verb, n, dir, e.Meta.BaseBranch, current, filepath.Join(dir, "PLAN.md")), nil
	})
}

// checkAnchorPR: id must be a PR of prev that isn't abandoned.
func checkAnchorPR(prev *plan.Initiative, id string) error {
	p := prev.PR(id)
	if p == nil {
		return fmt.Errorf("%s is not a PR of phase %d (%s)", id, prev.Meta.Phase, prev.Name)
	}
	if p.Status == plan.Abandoned {
		return fmt.Errorf("%s in phase %d is abandoned; pick another anchor", id, prev.Meta.Phase)
	}
	return nil
}

func cmdEpicAnchor(a *App, epicArg, nArg, id string) error {
	n, err := parsePhase(nArg)
	if err != nil {
		return err
	}
	if n < 2 {
		return usageError{"phase 1 has no anchor (it stacks on the base branch)"}
	}
	id = strings.TrimSpace(id)
	if !idRe.MatchString(id) {
		return usageError{fmt.Sprintf("id %q must be alphanumeric (e.g. 03, 02a)", id)}
	}
	e, err := a.resolveEpic(epicArg)
	if err != nil {
		return err
	}
	return a.mutateEpic(e, func(e *plan.Epic) (string, error) {
		dir, archived, err := e.InitiativeDir(n)
		if err != nil {
			return "", err
		}
		if archived {
			return "", fmt.Errorf("phase %d (%s) is archived", n, filepath.Base(dir))
		}
		prev, err := e.LoadPhase(n - 1)
		if err != nil {
			return "", err
		}
		if err := checkAnchorPR(prev, id); err != nil {
			return "", err
		}
		var old string
		now := a.Now()
		if err := a.withInitiative(dir, func(in *plan.Initiative) error {
			old = in.Meta.Anchor
			if old == id {
				return nil
			}
			for _, r := range in.Roots() {
				if r.Status.Started() {
					return fmt.Errorf("phase %d has started (root %s is %s); changing its anchor would strand its branches", n, r.ID, r.Status)
				}
			}
			in.Meta.Anchor = id
			if err := in.SavePlan(nil); err != nil {
				return err
			}
			return in.AppendLog(now, "anchor", anchorMsg(n, old, id))
		}); err != nil {
			return "", err
		}
		if old == id {
			return fmt.Sprintf("phase %d anchor already %s", n, id), nil
		}
		if err := e.AppendLog("anchor", "prstk", anchorMsg(n, old, id), now); err != nil {
			return "", err
		}
		return anchorMsg(n, old, id), nil
	})
}

func anchorMsg(n int, old, id string) string {
	if old == "" {
		return fmt.Sprintf("phase %d anchor → %s", n, id)
	}
	return fmt.Sprintf("phase %d anchor %s → %s", n, old, id)
}

// epicPhaseJSON is one phase of `prstk epic show --json`.
type epicPhaseJSON struct {
	Phase       int            `json:"phase"`
	Initiative  string         `json:"initiative"`
	Title       string         `json:"title"`
	Anchor      string         `json:"anchor"`
	Stale       bool           `json:"stale"`
	StaleSince  *time.Time     `json:"stale_since,omitempty"`
	StaleReason string         `json:"stale_reason"`
	Archived    bool           `json:"archived"`
	Counts      map[string]int `json:"counts"`
	Open        int            `json:"open"`
	Merged      int            `json:"merged"`
	Total       int            `json:"total"`
	Error       string         `json:"error,omitempty"`
}

type epicJSON struct {
	Epic       string          `json:"epic"`
	Repo       string          `json:"repo"`
	BaseBranch string          `json:"base_branch"`
	MaxWorkers int             `json:"max_workers"`
	Dir        string          `json:"dir"`
	Phases     []epicPhaseJSON `json:"phases"`
}

func epicView(e *plan.Epic) epicJSON {
	v := epicJSON{Epic: e.Slug, Repo: e.Meta.Repo, BaseBranch: e.Meta.BaseBranch, MaxWorkers: e.MaxWorkers(), Dir: e.Dir, Phases: []epicPhaseJSON{}}
	for _, s := range e.Summaries() {
		p := epicPhaseJSON{
			Phase: s.Phase, Initiative: s.Initiative, Title: s.Title, Anchor: s.Anchor,
			Stale: s.Stale, StaleReason: s.StaleReason, Archived: s.Archived,
			Counts: map[string]int{}, Open: s.Open, Merged: s.Merged, Total: s.Total,
		}
		if s.Stale && !s.StaleSince.IsZero() {
			t := s.StaleSince
			p.StaleSince = &t
		}
		for st, c := range s.Counts {
			p.Counts[string(st)] = c
		}
		if s.Err != nil {
			p.Error = s.Err.Error()
		}
		v.Phases = append(v.Phases, p)
	}
	return v
}

func cmdEpicShow(a *App, arg string) error {
	e, err := a.resolveEpic(arg)
	if err != nil {
		return err
	}
	v := epicView(e)
	if a.jsonOut {
		return a.printJSON(v)
	}
	for _, l := range [][2]string{
		{"epic", v.Epic}, {"repo", v.Repo}, {"base", v.BaseBranch},
		{"max_workers", strconv.Itoa(v.MaxWorkers)}, {"epic_md", e.EpicPath()},
	} {
		a.out("%-11s %s", l[0], l[1])
	}
	if len(v.Phases) == 0 {
		a.out("no phases yet")
		return nil
	}
	for _, p := range v.Phases {
		anchor := p.Anchor
		if anchor == "" {
			anchor = "-"
		}
		line := fmt.Sprintf("phase %d · %s · %s · anchor %s · %d open / %d merged / %d total", p.Phase, p.Initiative, p.Title, anchor, p.Open, p.Merged, p.Total)
		if p.Archived {
			line += " · archived"
		}
		if p.Stale {
			line += " · STALE"
			if p.StaleSince != nil {
				line += " since " + p.StaleSince.Local().Format("2006-01-02 15:04")
			}
			if p.StaleReason != "" {
				line += ": " + p.StaleReason
			}
		}
		if p.Error != "" {
			line += " · error: " + p.Error
		}
		a.out("%s", line)
	}
	return nil
}

func cmdEpicLs(a *App) error {
	repoDir, err := a.epicRepoDir()
	if err != nil {
		return err
	}
	names, err := plan.ListEpics(repoDir)
	if err != nil {
		return err
	}
	type row struct {
		Epic       string `json:"epic"`
		BaseBranch string `json:"base_branch"`
		Phases     int    `json:"phases"`
		Stale      int    `json:"stale"`
		Dir        string `json:"dir"`
		Error      string `json:"error,omitempty"`
	}
	rows := []row{}
	for _, n := range names {
		dir := filepath.Join(plan.EpicsDir(repoDir), n)
		e, err := plan.LoadEpic(dir)
		if err != nil {
			rows = append(rows, row{Epic: n, Dir: dir, Error: err.Error()})
			continue
		}
		r := row{Epic: n, BaseBranch: e.Meta.BaseBranch, Phases: len(e.Meta.Phases), Dir: dir}
		for _, p := range e.Meta.Phases {
			if p.Stale {
				r.Stale++
			}
		}
		rows = append(rows, r)
	}
	if a.jsonOut {
		return a.printJSON(rows)
	}
	if len(rows) == 0 {
		a.out("no epics for %s", filepath.Base(repoDir))
		return nil
	}
	for _, r := range rows {
		if r.Error != "" {
			a.out("%s · error: %s", r.Epic, r.Error)
			continue
		}
		line := fmt.Sprintf("%s · base %s · %d phase(s)", r.Epic, r.BaseBranch, r.Phases)
		if r.Stale > 0 {
			line += fmt.Sprintf(" · %d stale", r.Stale)
		}
		a.out("%s", line)
	}
	return nil
}

func cmdEpicValidate(a *App, arg string) error {
	e, err := a.resolveEpic(arg)
	if err != nil {
		return err
	}
	lock, err := plan.AcquireLock(e.LockPath(), 30*time.Second)
	if err != nil {
		return err
	}
	defer lock.Release()
	if e, err = plan.LoadEpic(e.Dir); err != nil {
		return err
	}
	issues := e.Validate()
	seen := map[string]bool{}
	for _, i := range issues {
		seen[i.String()] = true
	}
	now := a.Now()
	for _, p := range e.Meta.Phases {
		in, err := e.LoadPhase(p.Phase)
		if err != nil {
			continue // Validate already reported it
		}
		for _, i := range in.Validate(now) {
			if i.PR != "" {
				i.Msg = fmt.Sprintf("%s: %s", i.PR, i.Msg)
				i.PR = ""
			}
			if !strings.HasPrefix(i.Msg, fmt.Sprintf("phase %d ", p.Phase)) {
				i.Msg = fmt.Sprintf("phase %d: %s", p.Phase, i.Msg)
			}
			if !seen[i.String()] {
				seen[i.String()] = true
				issues = append(issues, i)
			}
		}
	}
	if err := e.WriteBlock(); err != nil {
		return err
	}
	errs, warns := plan.CountErrors(issues)
	if a.jsonOut {
		if issues == nil {
			issues = []plan.Issue{}
		}
		if err := a.printJSON(map[string]any{"errors": errs, "warnings": warns, "issues": issues}); err != nil {
			return err
		}
	} else {
		for _, i := range issues {
			fmt.Fprintln(a.Stderr, i.String())
		}
		a.out("%s · epic %s · %d phase(s) · %d error(s) · %d warning(s)", map[bool]string{true: "ok", false: "invalid"}[errs == 0], e.Slug, len(e.Meta.Phases), errs, warns)
	}
	if errs > 0 {
		return validationFailed{errs}
	}
	return nil
}
