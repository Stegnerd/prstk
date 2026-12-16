package cli

import (
	"bytes"
	"fmt"
	"os"
	"os/exec"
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
	return a.mutate(func(in *plan.Initiative) (string, error) {
		root := in.PR(id)
		if root == nil {
			return "", fmt.Errorf("no PR %q", id)
		}
		now := a.Now()
		skip := map[string]bool{}
		var results []string
		var conflicts int
		for _, c := range in.Descendants(id) {
			if skip[c.Parent] {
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
			parentBranch := in.PR(c.Parent).Branch
			before, _ := a.Git.Run(wt, "rev-parse", "HEAD")
			_, err := a.Git.Run(wt, "merge", "--no-ff", "--no-edit", parentBranch)
			if err != nil {
				files := a.Git.ConflictedFiles(wt)
				a.Git.Run(wt, "merge", "--abort")
				skip[c.ID] = true
				if len(files) == 0 {
					res("merge failed: " + err.Error())
					continue
				}
				conflicts++
				c.SetStatus(plan.FixPending, now)
				c.BlockedReason = fmt.Sprintf("merge conflict with %s: %s", c.Parent, strings.Join(files, ", "))
				c.BlockedFrom, c.Worker = "", ""
				if err := c.Save(); err != nil {
					return "", err
				}
				res("conflict → fix-pending (" + strings.Join(files, ", ") + ")")
				continue
			}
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
		summary := "nothing to propagate"
		if len(results) > 0 {
			summary = strings.Join(results, ", ")
		}
		if err := in.AppendLog(now, "propagate", fmt.Sprintf("from %s: %s", id, summary)); err != nil {
			return "", err
		}
		return fmt.Sprintf("propagate %s: %s", id, summary), nil
	})
}

func cmdMerged(a *App, id string) error {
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
		par := in.PR(p.Parent)
		if par != nil && par.Status != plan.Merged {
			if info.State == "MERGED" && info.BaseRef != "" && info.BaseRef != in.Meta.BaseBranch {
				return "", fmt.Errorf("#%d was merged into %s (parent %s's branch), not %s; its changes reach %s when %s merges. Run merged %s first, then merged %s",
					p.PRNumber, info.BaseRef, par.ID, in.Meta.BaseBranch, in.Meta.BaseBranch, prRef(par), par.ID, id)
			}
			return "", fmt.Errorf("parent %s isn't merged yet (%s); merge bottom-up", par.ID, par.Status)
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
			if par != nil && par.PRNumber > 0 {
				if pi, err := a.GH.View(in.Meta.Repo, par.PRNumber); err == nil && pi.MergedAt != "" && mergedNotAfter(info.MergedAt, pi.MergedAt) {
					carried = true
				}
			}
			if carried {
				landNote = fmt.Sprintf("merged into %s, carried to %s by #%d", info.BaseRef, in.Meta.BaseBranch, par.PRNumber)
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
		if landWarn != nil {
			a.out("%s", msg) // the record succeeded; the error is the warning
		}
		return msg, landWarn
	})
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
