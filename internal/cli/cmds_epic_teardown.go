package cli

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/spf13/cobra"

	"github.com/Stegnerd/prstk/internal/plan"
)

func init() {
	registerEpicSub(func(a *App) *cobra.Command {
		return &cobra.Command{
			Use:   "teardown [<epic>]",
			Short: "Tear down every finished phase, then archive the epic",
			Args:  cobra.MaximumNArgs(1),
			RunE: a.runE(func(args []string) error {
				epic, _ := splitEpicArg(args, 0)
				return cmdEpicTeardown(a, epic)
			}),
		}
	})
}

// epicArchivePath is where a torn-down epic goes:
// <repoDir>/_archive/epics/<slug>-<date>.
func epicArchivePath(repoDir, slug string, now time.Time) string {
	return filepath.Join(plan.ArchiveRoot(repoDir), "epics", slug+"-"+now.Format("2006-01-02"))
}

// cmdEpicTeardown refuses while any phase has a PR that isn't merged or
// abandoned (listed per phase). Otherwise it tears down each phase that is
// still active, in phase order, with the normal teardown, and then moves
// epics/<slug>/ to _archive/epics/<slug>-<date>. Each step can be re-run:
// phases already under _archive/ are skipped.
//
// Locking: the epic lock, then (inside teardownDir) each phase's lock, one
// at a time.
func cmdEpicTeardown(a *App, arg string) error {
	e, err := a.resolveEpic(arg)
	if err != nil {
		return err
	}
	lock, err := plan.AcquireLock(e.LockPath(), 30*time.Second)
	if err != nil {
		return err
	}
	locked := true
	defer func() {
		if locked {
			lock.Release()
		}
	}()
	if e, err = plan.LoadEpic(e.Dir); err != nil {
		return err
	}
	now := a.Now()
	archive := epicArchivePath(e.RepoDir(), e.Slug, now)
	if _, err := os.Lstat(archive); err == nil {
		return fmt.Errorf("refusing: %s already exists", archive)
	} else if !os.IsNotExist(err) {
		return err
	}

	// Check every phase before touching any.
	var active []string
	var open []string
	for _, ph := range e.Meta.Phases {
		dir, archived, err := e.InitiativeDir(ph.Phase)
		if err != nil {
			return fmt.Errorf("refusing: %w", err)
		}
		if archived {
			continue
		}
		in, err := plan.LoadInitiative(dir)
		if err != nil {
			return fmt.Errorf("refusing: phase %d: %w", ph.Phase, err)
		}
		var ids []string
		for _, p := range in.PRs {
			if p.Status != plan.Merged && p.Status != plan.Abandoned {
				ids = append(ids, p.ID+" ("+string(p.Status)+")")
			}
		}
		if len(ids) > 0 {
			open = append(open, fmt.Sprintf("phase %d (%s): %s", ph.Phase, in.Name, strings.Join(ids, ", ")))
		}
		active = append(active, dir)
	}
	if len(open) > 0 {
		return fmt.Errorf("refusing: not merged/abandoned:\n  %s", strings.Join(open, "\n  "))
	}

	for i, dir := range active {
		if err := a.teardownDir(dir); err != nil {
			return fmt.Errorf("%s: %w (%d of %d active phase(s) torn down; fix it and re-run epic teardown)", filepath.Base(dir), err, i, len(active))
		}
	}

	rel, _ := filepath.Rel(e.RepoDir(), archive)
	if err := e.AppendLog("teardown", "prstk", fmt.Sprintf("archived to %s/ (%d phase(s) torn down now)", rel, len(active)), now); err != nil {
		return err
	}
	if err := e.WriteBlock(); err != nil { // final phase table: every phase archived
		return err
	}
	lock.Release()
	locked = false
	if err := os.Remove(e.LockPath()); err != nil && !os.IsNotExist(err) {
		return fmt.Errorf("removing %s failed: %w (epic left at %s; re-run epic teardown)", e.LockPath(), err, e.Dir)
	}
	if err := os.MkdirAll(filepath.Dir(archive), 0o755); err != nil {
		return fmt.Errorf("%w (epic left at %s; re-run epic teardown)", err, e.Dir)
	}
	if err := os.Rename(e.Dir, archive); err != nil {
		return fmt.Errorf("archiving failed: %w (epic left at %s; re-run epic teardown)", err, e.Dir)
	}
	a.out("archived epic %s → %s/ · %d phase(s) torn down now, %d already archived", e.Slug, archive, len(active), len(e.Meta.Phases)-len(active))
	return nil
}
