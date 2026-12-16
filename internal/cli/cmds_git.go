package cli

import (
	"bytes"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"time"

	"github.com/Stegnerd/prstk/internal/gh"
	"github.com/Stegnerd/prstk/internal/plan"
	"github.com/Stegnerd/prstk/internal/render"
	"github.com/Stegnerd/prstk/internal/usage"
)

// repoPath is where repo-level git commands run (worktree add/remove).
func (a *App) repoPath(in *plan.Initiative) (string, error) {
	if in.Meta.RepoPath != "" {
		if _, err := os.Stat(in.Meta.RepoPath); err == nil {
			return in.Meta.RepoPath, nil
		}
	}
	top, err := a.Git.MainWorktree(a.Cwd)
	if err != nil {
		return "", fmt.Errorf("can't find the repo (PLAN.md repo_path %q missing, and cwd isn't a repo)", in.Meta.RepoPath)
	}
	return top, nil
}

func exists(p string) bool {
	_, err := os.Stat(p)
	return err == nil
}

func cmdAssign(a *App, id, worker string, ignoreConflicts bool) error {
	worker = strings.TrimSpace(worker)
	if worker == "" {
		return usageError{"--worker is required"}
	}
	return a.withEpicLock(func() error { return assignLocked(a, id, worker, ignoreConflicts) })
}

func assignLocked(a *App, id, worker string, ignoreConflicts bool) error {
	return a.mutate(func(in *plan.Initiative) (string, error) {
		p := in.PR(id)
		if p == nil {
			return "", fmt.Errorf("no PR %q", id)
		}
		// Idempotent re-run.
		already := (p.Status == plan.InProgress || p.Status == plan.Fixing) && p.Worker == worker
		target := plan.InProgress
		switch {
		case already:
			target = p.Status
		case p.Status == plan.FixPending:
			target = plan.Fixing
		case in.IsReady(p):
		default:
			why := string(p.Status)
			if p.Status == plan.Planned {
				if ra := in.AnchorOf(p); ra != nil {
					if prob := ra.Problem(in); prob != "" {
						why = "not ready: " + prob
					} else {
						why = fmt.Sprintf("not ready: anchor %s is %s", ra.Ref(), ra.Spec.Status)
					}
				} else if par := in.PR(p.Parent); par != nil {
					why = fmt.Sprintf("not ready: parent %s is %s", p.Parent, par.Status)
				} else {
					why = fmt.Sprintf("parent %q doesn't exist", p.Parent)
				}
			}
			return "", fmt.Errorf("%s can't be assigned (%s); needs to be ready or fix-pending", id, why)
		}
		if !already {
			// A stale phase (or a missing epic) assigns nothing, new or fix.
			if err := in.PhaseGate(); err != nil {
				return "", fmt.Errorf("%s can't be assigned: %w", id, err)
			}
			// In an epic the cap is epic-wide; --ignore-conflicts never
			// bypasses it.
			used, limit, err := in.EpicSlots()
			if err != nil {
				return "", fmt.Errorf("%s can't be assigned: counting worker slots: %w", id, err)
			}
			if used >= limit {
				return "", fmt.Errorf("no free slot (%s)", in.SlotsText())
			}
			if b := in.ConflictBlocker(p); b != "" && !ignoreConflicts {
				return "", fmt.Errorf("%s conflicts_with %s, which is active (%s); wait, or pass --ignore-conflicts", id, b, in.PR(b).Status)
			}
		}
		repo, err := a.repoPath(in)
		if err != nil {
			return "", err
		}
		wt := in.Worktree(id)
		created := false
		if !exists(wt) {
			if err := a.ensureBranch(in, repo, p); err != nil {
				return "", err
			}
			if _, err := a.Git.Run(repo, "worktree", "add", wt, p.Branch); err != nil {
				return "", err
			}
			created = true
		}
		if !already && in.Config.Setup != "" {
			if err := a.runSetup(in, wt, in.Config.Setup); err != nil {
				return "", fmt.Errorf("setup %q failed in %s: %w (re-run assign to retry)", in.Config.Setup, wt, err)
			}
		}
		if already {
			return fmt.Sprintf("%s already %s by %s · %s", id, p.Status, worker, wt), nil
		}
		now := a.Now()
		p.SetStatus(target, now)
		p.Worker, p.BlockedFrom = worker, ""
		if target != plan.Fixing {
			p.BlockedReason = "" // a fix keeps why it exists, for spawn-prompt
		}
		if err := p.Save(); err != nil {
			return "", err
		}
		note := ""
		if created {
			note = " (new worktree)"
		}
		if err := in.AppendLog(now, "assign", fmt.Sprintf("%s → %s (%s, %s)", id, worker, target, p.Model)); err != nil {
			return "", err
		}
		return fmt.Sprintf("assigned %s → %s · %s · %s · worktree %s%s", id, worker, target, p.Model, wt, note), nil
	})
}

// withEpicLock runs fn holding the epic's lock when the current initiative
// is an active epic phase, so the epic-wide slot count can't race with an
// assign in another phase. Lock order: epic, then initiative (fn's mutate).
// Anything it can't resolve is left for fn to report.
func (a *App) withEpicLock(fn func() error) error {
	dir, err := a.resolve()
	if err != nil {
		return fn()
	}
	in, err := plan.LoadInitiative(dir)
	if err != nil || !in.InEpic() || in.Archived() {
		return fn()
	}
	e, err := in.Epic()
	if err != nil {
		return fn() // PhaseGate reports the missing epic
	}
	lock, err := plan.AcquireLock(e.LockPath(), 30*time.Second)
	if err != nil {
		return err
	}
	defer lock.Release()
	return fn()
}

// ensureBranch creates p's local branch from its parent's branch (for a root
// of phase n ≥ 2, the live anchor's branch in phase n-1), or from
// origin/<base> when it has no unmerged parent. Once the branch exists it
// always sets the upstream to origin/<branch>, so a worker's plain
// `git push` works before the remote branch exists.
func (a *App) ensureBranch(in *plan.Initiative, repo string, p *plan.Spec) error {
	if err := a.createBranch(in, repo, p); err != nil {
		return err
	}
	return a.Git.SetUpstream(repo, p.Branch)
}

func (a *App) createBranch(in *plan.Initiative, repo string, p *plan.Spec) error {
	if a.Git.LocalBranchExists(repo, p.Branch) {
		return nil
	}
	if a.Git.RemoteBranchExists(repo, p.Branch) {
		_, err := a.Git.Run(repo, "fetch", "origin", p.Branch+":"+p.Branch)
		return err
	}
	var start, upBranch, what string
	if par := in.PR(p.Parent); par != nil && par.Status != plan.Merged {
		upBranch, what = par.Branch, "parent"
	} else if ra := in.AnchorOf(p); ra.Live() {
		upBranch, what = ra.Spec.Branch, "anchor "+ra.Ref()
	}
	if upBranch != "" {
		if !a.Git.LocalBranchExists(repo, upBranch) {
			if !a.Git.RemoteBranchExists(repo, upBranch) {
				return fmt.Errorf("%s branch %s doesn't exist yet", what, upBranch)
			}
			if _, err := a.Git.Run(repo, "fetch", "origin", upBranch+":"+upBranch); err != nil {
				return err
			}
		}
		start = upBranch
	} else {
		base := in.Meta.BaseBranch
		if _, err := a.Git.Run(repo, "fetch", "origin", base); err != nil {
			return err
		}
		start = "origin/" + base
	}
	_, err := a.Git.Run(repo, "branch", "--no-track", p.Branch, start)
	return err
}

func (a *App) runSetup(in *plan.Initiative, dir, script string) error {
	cmd := exec.Command("sh", "-c", script)
	cmd.Dir = dir
	var out bytes.Buffer
	cmd.Stdout, cmd.Stderr = &out, &out
	err := cmd.Run()
	in.Verbose("setup %q in %s → err=%v\n%s", script, dir, err, out.String())
	if err != nil {
		tail := strings.TrimSpace(out.String())
		if len(tail) > 300 {
			tail = "…" + tail[len(tail)-300:]
		}
		return fmt.Errorf("%v: %s", err, tail)
	}
	return nil
}

// usageSnapshot refreshes usage.json and returns it for the PR-body usage
// blocks, so a body built inside a command isn't one command behind: mutateDir
// only regenerates (and so refreshes usage.json) after the command's fn.
// Returns nil when publishing is off or there is nothing readable.
func (a *App) usageSnapshot(in *plan.Initiative) *usage.Report {
	if !in.Config.PublishUsage() {
		return nil
	}
	a.refreshUsage(in, a.Now())
	r, err := usage.Load(in.UsagePath())
	if err != nil {
		in.Verbose("usage: %v (no usage block this time)", err)
		return nil
	}
	return r
}

// usageBlockFor is the usage block content for PR id, "" when there is none.
func usageBlockFor(rep *usage.Report, id string) string {
	if rep == nil {
		return ""
	}
	return render.UsageBlock(rep.PRs[id], rep.UpdatedAt.Local())
}

// syncBody replaces the stack-nav and usage blocks in a PR body, leaving
// everything outside the markers alone. With usage_publish off the usage
// block is removed; with no usage (yet) the previous block is left.
func syncBody(in *plan.Initiative, id, body string, rep *usage.Report) string {
	body = render.ReplaceBlock(body, render.StackBegin, render.StackEnd, render.StackNav(in, id))
	if !in.Config.PublishUsage() {
		return render.RemoveBlock(body, render.UsageBegin, render.UsageEnd)
	}
	if blk := usageBlockFor(rep, id); blk != "" {
		body = render.ReplaceBlock(body, render.UsageBegin, render.UsageEnd, blk)
	}
	return body
}

// updateStackNav rewrites the stack-nav and usage blocks in every open PR
// whose body changed, in one EditBody call per PR. Returns the PR numbers
// touched.
func (a *App) updateStackNav(in *plan.Initiative) ([]int, error) {
	rep := a.usageSnapshot(in)
	var touched []int
	var errs []string
	for _, q := range in.PRs {
		if q.PRNumber <= 0 || q.Status == plan.Merged || q.Status == plan.Abandoned {
			continue
		}
		info, err := a.GH.View(in.Meta.Repo, q.PRNumber)
		if err != nil {
			errs = append(errs, err.Error())
			continue
		}
		if info.State != "OPEN" {
			continue
		}
		body := syncBody(in, q.ID, info.Body, rep)
		if body == info.Body {
			continue
		}
		if err := a.GH.EditBody(in.Meta.Repo, q.PRNumber, body); err != nil {
			errs = append(errs, err.Error())
			continue
		}
		touched = append(touched, q.PRNumber)
	}
	if len(errs) > 0 {
		return touched, fmt.Errorf("stack nav update: %s", strings.Join(errs, "; "))
	}
	return touched, nil
}

func cmdOpen(a *App, id string, skipEvidence *string) error {
	return a.mutate(func(in *plan.Initiative) (string, error) {
		p := in.PR(id)
		if p == nil {
			return "", fmt.Errorf("no PR %q", id)
		}
		switch p.Status {
		case plan.InProgress, plan.Fixing, plan.ChangesRequested, plan.DirectorReview:
		default:
			return "", fmt.Errorf("%s is %s; open needs in-progress, fixing, or changes-requested", id, p.Status)
		}
		wt := in.Worktree(id)
		if !exists(wt) {
			return "", fmt.Errorf("no worktree at %s (assign first)", wt)
		}
		if err := a.evidenceGate(in, p, "open", skipEvidence); err != nil {
			return "", err
		}
		if dirty, err := a.Git.Dirty(wt); err != nil {
			return "", err
		} else if dirty {
			return "", fmt.Errorf("worktree %s has uncommitted changes; the worker must commit first", wt)
		}
		if _, err := a.Git.Run(wt, "push", "-u", "origin", p.Branch); err != nil {
			return "", err
		}
		repo := in.Meta.Repo
		base := in.BaseFor(p)
		created := false
		if p.PRNumber <= 0 {
			n, err := a.GH.FindOpenPR(repo, p.Branch)
			if err != nil {
				return "", err
			}
			if n == 0 {
				desc, _ := plan.ReadDescription(p.NotesPath())
				if line := evidenceDescriptionLine(p); line != "" {
					desc = strings.TrimSpace(desc + "\n\n" + line)
				}
				n, err = a.GH.CreatePR(repo, ghCreate(base, p, render.PRBody(desc, render.StackNav(in, id), usageBlockFor(a.usageSnapshot(in), id))))
				if err != nil {
					return "", err
				}
				created = true
			}
			p.PRNumber = n
			if err := p.Save(); err != nil { // record immediately for idempotency
				return "", err
			}
		}
		now := a.Now()
		prev := p.Status
		p.SetStatus(plan.DirectorReview, now)
		p.BlockedReason, p.BlockedFrom = "", ""
		if err := p.Save(); err != nil {
			return "", err
		}
		_, navErr := a.updateStackNav(in)
		verb := "pushed"
		if created {
			verb = "opened draft"
		}
		if prev != plan.DirectorReview {
			if err := in.AppendLog(now, "open", fmt.Sprintf("%s #%d → %s (%s)", id, p.PRNumber, base, verb)); err != nil {
				return "", err
			}
		}
		msg := fmt.Sprintf("%s #%d %s → %s · director-review", verb, p.PRNumber, id, base)
		if navErr != nil {
			return msg, navErr
		}
		return msg, nil
	})
}

func cmdReady(a *App, id string, skipEvidence *string, noPublish bool) error {
	return a.mutate(func(in *plan.Initiative) (string, error) {
		p := in.PR(id)
		if p == nil {
			return "", fmt.Errorf("no PR %q", id)
		}
		if p.Status == plan.AwaitingYou {
			return fmt.Sprintf("%s already awaiting-you (#%d)", id, p.PRNumber), nil
		}
		if p.Status != plan.DirectorReview {
			return "", fmt.Errorf("%s is %s; ready needs director-review", id, p.Status)
		}
		// Gates, in order. --skip-evidence only bypasses the evidence gate.
		if err := verdictGate(p); err != nil {
			return "", err
		}
		if err := a.pushedGate(in, p); err != nil {
			return "", err
		}
		if err := a.evidenceGate(in, p, "ready", skipEvidence); err != nil {
			return "", err
		}
		published, err := a.readyPublish(in, p, noPublish)
		if err != nil {
			return "", err
		}
		info, err := a.GH.View(in.Meta.Repo, p.PRNumber)
		if err != nil {
			return "", err
		}
		if info.IsDraft {
			if err := a.GH.Ready(in.Meta.Repo, p.PRNumber); err != nil {
				return "", err
			}
		}
		now := a.Now()
		worker := p.Worker
		p.SetStatus(plan.AwaitingYou, now)
		p.Worker = ""
		if err := p.Save(); err != nil {
			return "", err
		}
		if err := in.AppendLog(now, "ready", fmt.Sprintf("%s #%d ready for review; %s released", id, p.PRNumber, orDash(worker))); err != nil {
			return "", err
		}
		msg := fmt.Sprintf("%s #%d ready for review · awaiting-you · released %s", id, p.PRNumber, orDash(worker)) + published
		// Refresh the nav and usage blocks with the worker's final numbers.
		// Best effort: ready has already happened, so a gh failure is a warning.
		if _, err := a.updateStackNav(in); err != nil {
			msg += " · ⚠ " + err.Error()
		}
		if worker != "" {
			msg += fmt.Sprintf(" · stop teammate %s now (TaskStop)", worker)
		}
		return msg, nil
	})
}

// verdictGate refuses ready unless the latest director round is a plain
// approval. There is no bypass: the director records an approval instead.
func verdictGate(p *plan.Spec) error {
	round, kind := p.LatestDirectorVerdictKind()
	switch kind {
	case plan.VerdictApproved:
		return nil
	case plan.VerdictApprovedWithNits:
		return fmt.Errorf("%s's latest review (round %d) is approved-with-nits; once the worker has pushed the fixes, run prstk open %s and prstk review %s --verdict approved", p.ID, round, p.ID, p.ID)
	case plan.VerdictChangesRequested:
		return fmt.Errorf("%s's latest review (round %d) is changes-requested; ready needs an approval: once the fixes are pushed, run prstk open %s and prstk review %s --verdict approved", p.ID, round, p.ID, p.ID)
	}
	if round == 0 {
		return fmt.Errorf("%s has no director review yet; ready needs one: run prstk review %s --file <path> --verdict approved", p.ID, p.ID)
	}
	return fmt.Errorf("%s's latest review (round %d) isn't a recognized verdict; ready needs an approval: run prstk review %s --file <path> --verdict approved", p.ID, round, p.ID)
}

// pushedGate refuses ready when the worktree's branch has commits not on
// origin/<branch>: those weren't pushed, so the approval didn't cover them.
func (a *App) pushedGate(in *plan.Initiative, p *plan.Spec) error {
	if a.Git.Unpushed(in.Worktree(p.ID), p.Branch) {
		return fmt.Errorf("%s's branch %s has commits not on origin/%s, so the worktree is not what was pushed and reviewed; run prstk open %s to push them and re-review (prstk review %s --verdict approved)", p.ID, p.Branch, p.Branch, p.ID, p.ID)
	}
	return nil
}

func orDash(s string) string {
	if s == "" {
		return "-"
	}
	return s
}

func cmdPropagate(a *App, id string) error {
	return a.withEpicLock(func() error { return propagateLocked(a, id) })
}

func propagateLocked(a *App, id string) error {
	return a.mutate(func(in *plan.Initiative) (string, error) {
		if in.PR(id) == nil {
			return "", fmt.Errorf("no PR %q", id)
		}
		now := a.Now()
		reached := map[string]bool{id: true}
		results, err := a.propagateTree(in, in.Descendants(id), reached, now, func(c *plan.Spec) (string, string) {
			return in.PR(c.Parent).Branch, c.Parent
		})
		if err != nil {
			return "", err
		}
		summary := "nothing to propagate"
		if len(results) > 0 {
			summary = strings.Join(results, ", ")
		}
		if err := in.AppendLog(now, "propagate", fmt.Sprintf("from %s: %s", id, summary)); err != nil {
			return "", err
		}
		msg := fmt.Sprintf("propagate %s: %s", id, summary)
		lines, err := a.propagateAcross(in, reached, now)
		if len(lines) > 0 {
			msg += "\n" + strings.Join(lines, "\n")
		}
		if err != nil {
			// Phase n-1 is done and recorded; say so, then fail.
			a.out("%s", msg)
			return msg, err
		}
		return msg, nil
	})
}

// propagateTree merges each PR's upstream branch into its worktree, in the
// given order (every PR after its upstream). A PR whose upstream was skipped
// (merged, abandoned, dirty, conflict) is skipped silently, with its
// subtree. reached gains every PR whose branch now holds its upstream's
// changes. upstream returns the branch to merge and the name a conflict
// reason gives it.
func (a *App) propagateTree(in *plan.Initiative, items []*plan.Spec, reached map[string]bool, now time.Time, upstream func(*plan.Spec) (branch, label string)) ([]string, error) {
	skip := map[string]bool{}
	var results []string
	for _, c := range items {
		if c.Parent != "" && skip[c.Parent] {
			skip[c.ID] = true
			continue
		}
		res := func(s string) { results = append(results, c.ID+" "+s) }
		if c.Status == plan.Merged || c.Status == plan.Abandoned {
			skip[c.ID] = true
			res(string(c.Status) + ", skipped")
			continue
		}
		wt := in.Worktree(c.ID)
		if !exists(wt) {
			res("not started")
			continue
		}
		if dirty, err := a.Git.Dirty(wt); err != nil || dirty {
			skip[c.ID] = true
			res("dirty worktree, skipped subtree")
			continue
		}
		upBranch, upLabel := upstream(c)
		before, _ := a.Git.Run(wt, "rev-parse", "HEAD")
		_, err := a.Git.Run(wt, "merge", "--no-ff", "--no-edit", upBranch)
		if err != nil {
			files := a.Git.ConflictedFiles(wt)
			a.Git.Run(wt, "merge", "--abort")
			skip[c.ID] = true
			if len(files) == 0 {
				res("merge failed: " + err.Error())
				continue
			}
			c.SetStatus(plan.FixPending, now)
			c.BlockedReason = fmt.Sprintf("merge conflict with %s: %s", upLabel, strings.Join(files, ", "))
			c.BlockedFrom, c.Worker = "", ""
			if err := c.Save(); err != nil {
				return results, err
			}
			res("conflict → fix-pending (" + strings.Join(files, ", ") + ")")
			continue
		}
		reached[c.ID] = true
		after, _ := a.Git.Run(wt, "rev-parse", "HEAD")
		if before == after && !a.Git.Unpushed(wt, c.Branch) {
			res("up to date")
			continue
		}
		if _, err := a.Git.Run(wt, "push", "-u", "origin", c.Branch); err != nil {
			res("merged, push failed")
			continue
		}
		res("merged+pushed")
	}
	return results, nil
}

// propagateAcross carries a propagate in phase n-1 (cur) on into phase n
// when phase n's anchor is among the PRs it reached: the anchor's branch is
// merged into each started root of phase n and on down its subtree. If that
// reaches phase n's own anchor for n+1, it continues into n+1, and so on.
// It returns one "phase <n>: …" line per phase it went into.
//
// Locking: the caller holds the epic lock and phase n-1's lock;
// withPhaseLocks takes phases n..last in ascending order.
func (a *App) propagateAcross(cur *plan.Initiative, reached map[string]bool, now time.Time) ([]string, error) {
	if !cur.InEpic() || cur.Archived() {
		return nil, nil
	}
	e, err := cur.Epic()
	if err != nil {
		return nil, err
	}
	next := cur.Meta.Phase + 1
	if e.Phase(next) == nil {
		return nil, nil
	}
	// Cheap unlocked look first, so a propagate that can't cross takes no
	// other phase's lock.
	peek, err := e.LoadPhase(next)
	if err != nil {
		return nil, fmt.Errorf("phase %d: %w", next, err)
	}
	if peek.Archived() || !reached[peek.Meta.Anchor] {
		return nil, nil
	}
	last := e.Meta.Phases[len(e.Meta.Phases)-1].Phase
	var lines []string
	err = a.withPhaseLocks(e, next, last, func(phases map[int]*plan.Initiative) error {
		prev, prevReached := cur, reached
		for n := next; n <= last; n++ {
			in := phases[n]
			if in == nil || in.Meta.Anchor == "" || !prevReached[in.Meta.Anchor] {
				return nil
			}
			anchor := prev.PR(in.Meta.Anchor)
			if anchor == nil || anchor.Status == plan.Merged || anchor.Status == plan.Abandoned {
				return nil
			}
			label := fmt.Sprintf("%d/%s", prev.Meta.Phase, anchor.ID)
			var items []*plan.Spec
			for _, r := range in.PRs {
				if r.Parent == "" {
					items = append(append(items, r), in.Descendants(r.ID)...)
				}
			}
			nextReached := map[string]bool{}
			results, err := a.propagateTree(in, items, nextReached, now, func(c *plan.Spec) (string, string) {
				if c.Parent == "" {
					return anchor.Branch, label
				}
				return in.PR(c.Parent).Branch, c.Parent
			})
			if err != nil {
				return fmt.Errorf("phase %d: %w", n, err)
			}
			summary := "nothing to propagate"
			if len(results) > 0 {
				summary = strings.Join(results, ", ")
			}
			if err := in.AppendLog(now, "propagate", fmt.Sprintf("from %s: %s", label, summary)); err != nil {
				return fmt.Errorf("phase %d: %w", n, err)
			}
			lines = append(lines, fmt.Sprintf("phase %d: %s", n, summary))
			prev, prevReached = in, nextReached
		}
		return nil
	})
	return lines, err
}

// withPhaseLocks runs fn holding the locks of phases from..to (inclusive) in
// ascending order. Archived phases are left out of the map (they take no
// lock); a phase that can't be found is an error. Each phase it loaded has
// its PLAN.md block and board regenerated afterwards, also when fn fails.
//
// Lock order, for every prstk command that holds more than one lock: the
// epic lock first, then phase initiative locks in ascending phase order,
// holding each while taking the next. Never take a lower phase's lock, or
// the epic lock, while holding a higher phase's lock. flock isn't reentrant
// across separate opens, so never call this for a phase whose lock the
// caller already holds.
func (a *App) withPhaseLocks(e *plan.Epic, from, to int, fn func(map[int]*plan.Initiative) error) error {
	phases := map[int]*plan.Initiative{}
	var dirs []string
	var locks []*plan.Lock
	defer func() {
		for _, d := range dirs { // still under the locks
			a.regenerate(d)
		}
		for i := len(locks) - 1; i >= 0; i-- {
			locks[i].Release()
		}
	}()
	for n := from; n <= to; n++ {
		if e.Phase(n) == nil {
			continue
		}
		dir, archived, err := e.InitiativeDir(n)
		if err != nil {
			return err
		}
		if archived {
			continue
		}
		lock, err := plan.AcquireLock(filepath.Join(dir, ".lock"), 30*time.Second)
		if err != nil {
			return err
		}
		locks = append(locks, lock)
		in, err := e.LoadPhase(n)
		if err != nil {
			return err
		}
		phases[n] = in
		dirs = append(dirs, dir)
	}
	return fn(phases)
}

func cmdMerged(a *App, id string) error {
	return a.withEpicLock(func() error { return mergedLocked(a, id) })
}

func mergedLocked(a *App, id string) error {
	return a.mutate(func(in *plan.Initiative) (string, error) {
		p := in.PR(id)
		if p == nil {
			return "", fmt.Errorf("no PR %q", id)
		}
		if p.PRNumber <= 0 {
			return "", fmt.Errorf("%s has no PR", id)
		}
		info, err := a.GH.View(in.Meta.Repo, p.PRNumber)
		if err != nil {
			return "", err
		}
		// up is what p stacks on: its parent, or for a root of phase n ≥ 2
		// the anchor in phase n-1 (landed once merged or its phase archived).
		up := in.PR(p.Parent)
		var upName, upRun string
		upMerged := up == nil || up.Status == plan.Merged
		if up != nil {
			upName, upRun = "parent "+up.ID, "merged "+up.ID
		} else if ra := in.AnchorOf(p); ra != nil && ra.Spec != nil && ra.Spec.Status != plan.Abandoned {
			up, upMerged = ra.Spec, ra.Landed
			upName = "anchor " + ra.Ref()
			upRun = fmt.Sprintf("merged %s in phase %d (--initiative=%s)", ra.ID, ra.Phase, ra.Prev.Name)
		}
		if !upMerged {
			if info.State == "MERGED" && info.BaseRef != "" && info.BaseRef != in.Meta.BaseBranch {
				return "", fmt.Errorf("#%d was merged into %s (%s's branch), not %s; its changes reach %s when %s merges. Run %s first, then merged %s",
					p.PRNumber, info.BaseRef, upName, in.Meta.BaseBranch, in.Meta.BaseBranch, prRef(up), upRun, id)
			}
			return "", fmt.Errorf("%s isn't merged yet (%s); merge bottom-up", upName, up.Status)
		}
		if info.State != "MERGED" || info.MergedAt == "" {
			return "", fmt.Errorf("#%d is not merged on GitHub (state %s)", p.PRNumber, info.State)
		}
		// A child merged into its parent's branch (not the base) reaches the
		// base only if the parent merged afterwards.
		var landWarn error
		landNote := ""
		if info.BaseRef != "" && info.BaseRef != in.Meta.BaseBranch && p.Status != plan.Merged {
			carried := false
			if up != nil && up.PRNumber > 0 {
				if pi, err := a.GH.View(in.Meta.Repo, up.PRNumber); err == nil && pi.MergedAt != "" && mergedNotAfter(info.MergedAt, pi.MergedAt) {
					carried = true
				}
			}
			if carried {
				landNote = fmt.Sprintf("merged into %s, carried to %s by #%d", info.BaseRef, in.Meta.BaseBranch, up.PRNumber)
			} else {
				landWarn = fmt.Errorf("⚠ #%d was merged into %s, not %s, and nothing carried it over: its changes are NOT in %s. Open a new PR from %s to %s",
					p.PRNumber, info.BaseRef, in.Meta.BaseBranch, in.Meta.BaseBranch, info.BaseRef, in.Meta.BaseBranch)
			}
		}
		now := a.Now()
		first := p.Status != plan.Merged
		p.SetStatus(plan.Merged, now)
		p.Worker, p.BlockedReason, p.BlockedFrom = "", "", ""
		if err := p.Save(); err != nil {
			return "", err
		}
		parts := []string{fmt.Sprintf("merged %s (#%d)", id, p.PRNumber)}
		if landNote != "" {
			parts = append(parts, landNote)
		}
		if landWarn != nil {
			parts = append(parts, landWarn.Error())
		}
		var retargeted []string
		for _, c := range in.Children(id) {
			if c.PRNumber <= 0 || c.Status == plan.Merged || c.Status == plan.Abandoned {
				continue
			}
			ci, err := a.GH.View(in.Meta.Repo, c.PRNumber)
			if err != nil {
				return strings.Join(parts, " · "), err
			}
			if ci.State == "OPEN" && ci.BaseRef != in.Meta.BaseBranch {
				if err := a.GH.EditBase(in.Meta.Repo, c.PRNumber, in.Meta.BaseBranch); err != nil {
					return strings.Join(parts, " · "), err
				}
				retargeted = append(retargeted, fmt.Sprintf("#%d", c.PRNumber))
			}
		}
		if len(retargeted) > 0 {
			parts = append(parts, "retargeted "+strings.Join(retargeted, ", ")+" → "+in.Meta.BaseBranch)
		}
		if _, err := a.updateStackNav(in); err != nil {
			return strings.Join(parts, " · "), err
		}
		// p anchors the next phase: its roots go to the base too.
		crossNote, crossWarn, err := a.retargetNextPhase(in, p, now)
		if err != nil {
			return strings.Join(parts, " · "), err
		}
		if crossNote != "" {
			parts = append(parts, crossNote)
		}
		if crossWarn != nil {
			parts = append(parts, crossWarn.Error())
		}
		if first {
			if err := in.AppendLog(now, "merged", strings.Join(parts, " · ")); err != nil {
				return "", err
			}
		}
		wt := in.Worktree(id)
		if exists(wt) {
			if dirty, err := a.Git.Dirty(wt); err != nil {
				return strings.Join(parts, " · "), err
			} else if dirty {
				return strings.Join(parts, " · "), fmt.Errorf("recorded merged, but worktree %s is dirty; not removed (clean it and re-run)", wt)
			}
			repo, err := a.repoPath(in)
			if err != nil {
				return strings.Join(parts, " · "), err
			}
			if _, err := a.Git.Run(repo, "worktree", "remove", wt); err != nil {
				return strings.Join(parts, " · "), err
			}
			parts = append(parts, "worktree removed")
		}
		msg := strings.Join(parts, " · ")
		warn := landWarn
		if warn == nil {
			warn = crossWarn
		}
		if warn != nil {
			a.out("%s", msg) // the record succeeded; the error is the warning
		}
		return msg, warn
	})
}

// retargetNextPhase runs when anchor (in phase n-1, in) is recorded merged
// and is phase n's anchor: under phase n's lock it retargets each open root
// PR of phase n to the base branch and refreshes phase n's stack nav. note
// is "retargeted phase <n>: #a, #b → <base>". warn lists the roots it
// couldn't retarget: the merge stays recorded, and a re-run of merged
// retries them. err is for a phase n that can't be found or locked.
//
// Locking: the caller holds the epic lock and phase n-1's lock.
func (a *App) retargetNextPhase(in *plan.Initiative, anchor *plan.Spec, now time.Time) (note string, warn, err error) {
	if !in.InEpic() || in.Archived() {
		return "", nil, nil
	}
	e, err := in.Epic()
	if err != nil {
		return "", nil, err
	}
	n := in.Meta.Phase + 1
	if e.Phase(n) == nil {
		return "", nil, nil
	}
	peek, err := e.LoadPhase(n)
	if err != nil {
		return "", nil, fmt.Errorf("phase %d: %w", n, err)
	}
	if peek.Archived() || peek.Meta.Anchor != anchor.ID {
		return "", nil, nil
	}
	err = a.withPhaseLocks(e, n, n, func(phases map[int]*plan.Initiative) error {
		nx := phases[n]
		if nx == nil || nx.Meta.Anchor != anchor.ID {
			return nil
		}
		base := nx.Meta.BaseBranch
		var done, failed []string
		for _, r := range nx.PRs {
			if r.Parent != "" || r.PRNumber <= 0 || r.Status == plan.Merged || r.Status == plan.Abandoned {
				continue
			}
			ri, err := a.GH.View(nx.Meta.Repo, r.PRNumber)
			if err != nil {
				failed = append(failed, fmt.Sprintf("#%d (%v)", r.PRNumber, err))
				continue
			}
			if ri.State != "OPEN" || ri.BaseRef == base {
				continue
			}
			if err := a.GH.EditBase(nx.Meta.Repo, r.PRNumber, base); err != nil {
				failed = append(failed, fmt.Sprintf("#%d (%v)", r.PRNumber, err))
				continue
			}
			done = append(done, fmt.Sprintf("#%d", r.PRNumber))
		}
		if len(done) > 0 {
			note = fmt.Sprintf("retargeted phase %d: %s → %s", n, strings.Join(done, ", "), base)
			if err := nx.AppendLog(now, "retarget", fmt.Sprintf("anchor %d/%s merged: %s → %s", in.Meta.Phase, anchor.ID, strings.Join(done, ", "), base)); err != nil {
				return err
			}
		}
		var navErr error
		if _, err := a.updateStackNav(nx); err != nil {
			navErr = fmt.Errorf("phase %d %w", n, err)
		}
		if len(failed) > 0 {
			warn = fmt.Errorf("⚠ couldn't retarget phase %d: %s; they still target %s. Run gh pr edit <n> --base %s, or re-run merged %s",
				n, strings.Join(failed, ", "), anchor.Branch, base, anchor.ID)
		} else if navErr != nil {
			warn = navErr
		}
		return nil
	})
	return note, warn, err
}

// prRef is "#N" for a PR with a number, otherwise its id.
func prRef(p *plan.Spec) string {
	if p.PRNumber > 0 {
		return fmt.Sprintf("#%d", p.PRNumber)
	}
	return p.ID
}

// mergedNotAfter reports whether RFC 3339 time a is at or before b.
// Unparseable times count as not-before, so the caller warns.
func mergedNotAfter(a, b string) bool {
	ta, err1 := time.Parse(time.RFC3339, a)
	tb, err2 := time.Parse(time.RFC3339, b)
	if err1 != nil || err2 != nil {
		return false
	}
	return !ta.After(tb)
}

func ghCreate(base string, p *plan.Spec, body string) gh.CreateArgs {
	return gh.CreateArgs{Base: base, Head: p.Branch, Title: p.Title, Body: body, Draft: true}
}
