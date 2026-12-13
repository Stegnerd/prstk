package cli

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/Stegnerd/prstk/internal/gh"
	"github.com/Stegnerd/prstk/internal/plan"
)

// readyEv returns an env with PR 01 (screenshots) opened as #101, approved,
// with befores and afters for steps 1 and 2 at HEAD: ready would pass.
func readyEv(t *testing.T) *env {
	t.Helper()
	e := evPR(t, "screenshots")
	e.evAdd("before", "a.png", "--caption", "Home | page")
	e.evAdd("before", "b.png")
	e.work("01", "main.go", "package main\n")
	e.run("open", "01")
	e.approve()
	e.run("evidence", "add", "01", "--phase", "after", "--file", e.shot("a2.png"), "--caption", "Home | page")
	e.run("evidence", "add", "01", "--phase", "after", "--file", e.shot("b2.png"))
	return e
}

func (e *env) evComments(n int) []string {
	var out []string
	for _, c := range e.gh.IssueComments[n] {
		out = append(out, c.Body)
	}
	return out
}

func (e *env) commentIDs(n int) []int64 {
	var out []int64
	for _, c := range e.gh.IssueComments[n] {
		out = append(out, c.ID)
	}
	return out
}

// attachRels is each attachment of call c as a path relative to the body
// file's directory, with its alt text: "before/01-a.png#Home | page".
func attachRels(t *testing.T, c gh.FakeAttachCall) []string {
	t.Helper()
	var out []string
	for _, f := range c.Files {
		rel, err := filepath.Rel(filepath.Dir(c.BodyFile), f.Path)
		if err != nil {
			t.Fatal(err)
		}
		out = append(out, filepath.ToSlash(rel)+"#"+f.Alt)
	}
	return out
}

func contains(list []string, s string) bool {
	for _, x := range list {
		if x == s {
			return true
		}
	}
	return false
}

func setPublishLimit(t *testing.T, k plan.EvidenceKind, n int64) {
	old := publishLimits[k]
	publishLimits[k] = n
	t.Cleanup(func() { publishLimits[k] = old })
}

func TestEvidencePublishFirst(t *testing.T) {
	e := readyEv(t)
	in := e.initiative()

	out := e.run("evidence", "publish", "01")
	if out != "01 evidence published · comment 5001 on #101 (4 files)" {
		t.Fatalf("out: %s", out)
	}
	if len(e.gh.AttachCalls) != 1 {
		t.Fatalf("attach calls: %+v", e.gh.AttachCalls)
	}
	c := e.gh.AttachCalls[0]
	if c.N != 101 || c.Repo != in.Meta.Repo || filepath.Base(c.BodyFile) != "comment.md" {
		t.Fatalf("call: %+v", c)
	}
	want := []string{"before/01-a.png#Home | page", "after/01-a2.png#Home | page", "before/02-b.png#b.png", "after/02-b2.png#b2.png"}
	if got := attachRels(t, c); strings.Join(got, "\n") != strings.Join(want, "\n") {
		t.Fatalf("attachments:\n%v\nwant\n%v", got, want)
	}
	// Every attachment is referenced by the body, so gh appends nothing.
	for _, f := range c.Files {
		rel, _ := filepath.Rel(filepath.Dir(c.BodyFile), f.Path)
		if !strings.Contains(c.Body, "](./"+filepath.ToSlash(rel)+")") {
			t.Fatalf("body doesn't reference %s:\n%s", rel, c.Body)
		}
	}
	// The staging dir is gone.
	if _, err := os.Stat(filepath.Dir(c.BodyFile)); !os.IsNotExist(err) {
		t.Fatalf("temp dir left behind: %v", err)
	}
	// Nothing deleted, one comment, no other comment calls.
	for _, call := range e.gh.Calls {
		if strings.HasPrefix(call, "comment-delete") || strings.HasPrefix(call, "comment-create") || strings.HasPrefix(call, "comment-edit") {
			t.Fatalf("unexpected call %q in %v", call, e.gh.Calls)
		}
	}
	cs := e.evComments(101)
	if len(cs) != 1 || cs[0] != c.Body {
		t.Fatalf("comments: %v", cs)
	}
	head := e.head()
	for _, want := range []string{
		EvidenceCommentMarker + "\n### Audit evidence\n\n**Level:** screenshots · **After captures at:** `" + head[:7] + "`\n\n| Step | Before | After |",
		"| 1 | ![Home \\| page](./before/01-a.png)<br><sub>Home \\| page · `",
		"`</sub> | ![Home \\| page](./after/01-a2.png)<br><sub>Home \\| page · `" + head[:7] + "`</sub> |",
		"| 2 | ![b.png](./before/02-b.png)",
		"<sub>Published by `prstk evidence publish`. A later publish replaces this comment.</sub>",
		plan.DirectorMarker,
	} {
		if !strings.Contains(cs[0], want) {
			t.Fatalf("comment missing %q:\n%s", want, cs[0])
		}
	}
	for _, bad := range []string{"stale", "Files:", "prstk-evidence", "branch", "#### Step"} {
		if strings.Contains(cs[0], bad) {
			t.Fatalf("comment has %q:\n%s", bad, cs[0])
		}
	}
	if lg := e.logText(); !strings.Contains(lg, "· evidence · prstk\nevidence publish 01 → comment #5001 (4 files)\n") {
		t.Fatalf("LOG:\n%s", lg)
	}
	// feedback --from-gh skips it (it carries the director marker).
	if fresh := newFeedback([]gh.FeedbackItem{{Kind: "comment", ID: 5001, Body: cs[0]}}, "", ""); len(fresh) != 0 {
		t.Fatalf("feedback would import the evidence comment: %v", fresh)
	}
}

func TestEvidencePublishReplacesOldComments(t *testing.T) {
	e := readyEv(t)
	e.run("evidence", "publish", "01") // 5001
	// A human comment, and a legacy branch-mode evidence comment.
	legacy := EvidenceCommentMarker + "\n### Audit evidence\n\n**Level:** screenshots · **Files:** [`prstk-evidence@abc1234`](https://github.com/o/r/tree/abc)\n"
	e.gh.IssueComments[101] = append([]gh.FakeComment{{ID: 1, Body: "hello"}, {ID: 2, Body: "  " + legacy}, {ID: 3, Body: "quoting " + EvidenceCommentMarker}}, e.gh.IssueComments[101]...)

	e.run("evidence", "add", "01", "--phase", "after", "--file", e.shot("a3.png"), "--step", "1")
	out := e.run("evidence", "publish", "01")
	if out != "01 evidence published · comment 5002 on #101 (4 files, replaced 2 old)" {
		t.Fatalf("out: %s", out)
	}
	if ids := e.commentIDs(101); fmt.Sprint(ids) != "[1 3 5002]" {
		t.Fatalf("comments: %v", ids)
	}
	if body := e.evComments(101)[2]; !strings.Contains(body, "](./after/01-a3.png)") || strings.Contains(body, "a2.png") {
		t.Fatalf("new comment:\n%s", body)
	}
	if lg := e.logText(); !strings.Contains(lg, "evidence publish 01 → comment #5002 (4 files; deleted #2, #5001)") {
		t.Fatalf("LOG:\n%s", lg)
	}
	// The delete runs after the new comment is up.
	var iNew, iDel = -1, -1
	for i, c := range e.gh.Calls {
		switch {
		case strings.HasPrefix(c, "comment-attach #101 → 5002"):
			iNew = i
		case c == "comment-delete #101 5001":
			iDel = i
		}
	}
	if iNew < 0 || iDel < iNew {
		t.Fatalf("calls: %v", e.gh.Calls)
	}
}

func TestEvidencePublishPartialFailureKeepsOld(t *testing.T) {
	e := readyEv(t)
	e.run("evidence", "publish", "01") // 5001

	e.gh.FailPartialAttach = true
	_, se, code := e.try("evidence", "publish", "01")
	if code != 1 || !strings.Contains(se, "upload failed; the partial evidence comment 5002 was deleted and the previous evidence comment is kept: ") || !strings.Contains(se, "partial upload failure") {
		t.Fatalf("partial: %d %s", code, se)
	}
	if ids := e.commentIDs(101); fmt.Sprint(ids) != "[5001]" {
		t.Fatalf("comments after partial failure: %v", ids)
	}
	if !contains(e.gh.Calls, "comment-delete #101 5002") {
		t.Fatalf("calls: %v", e.gh.Calls)
	}

	// The partial comment can't be deleted either: say which one.
	e.gh.FailPartialAttach = true
	e.gh.FailOn["DeleteComment"] = true
	_, se, code = e.try("evidence", "publish", "01")
	if code != 1 || !strings.Contains(se, "partial evidence comment 5003 could not be deleted") {
		t.Fatalf("partial + delete: %d %s", code, se)
	}
	if ids := e.commentIDs(101); fmt.Sprint(ids) != "[5001 5003]" {
		t.Fatalf("comments: %v", ids)
	}

	// Nothing posted at all: the old comments stay, no delete is attempted.
	e.gh.FailOn["CreateCommentWithAttachments"] = true
	calls := len(e.gh.Calls)
	if _, se, code := e.try("evidence", "publish", "01"); code != 1 || !strings.Contains(se, "fake CreateCommentWithAttachments failure") {
		t.Fatalf("create: %d %s", code, se)
	}
	for _, c := range e.gh.Calls[calls:] {
		if strings.HasPrefix(c, "comment-delete") {
			t.Fatalf("deleted after a failed create: %v", e.gh.Calls[calls:])
		}
	}
	// The next good publish cleans up both leftovers.
	out := e.run("evidence", "publish", "01")
	if !strings.Contains(out, "replaced 2 old") || len(e.commentIDs(101)) != 1 {
		t.Fatalf("cleanup: %s %v", out, e.commentIDs(101))
	}
}

func TestEvidencePublishOldDeleteFailureWarns(t *testing.T) {
	e := readyEv(t)
	e.run("evidence", "publish", "01") // 5001
	e.gh.FailOn["DeleteComment"] = true
	out := e.run("evidence", "publish", "01")
	if !strings.HasPrefix(out, "01 evidence published · comment 5002 on #101 (4 files) · ⚠ couldn't delete old evidence comment 5001 (the next publish retries): fake DeleteComment failure") {
		t.Fatalf("out: %s", out)
	}
	if ids := e.commentIDs(101); fmt.Sprint(ids) != "[5001 5002]" {
		t.Fatalf("comments: %v", ids)
	}
	if lg := e.logText(); !strings.Contains(lg, "evidence publish 01 → comment #5002 (4 files)\n") {
		t.Fatalf("LOG:\n%s", lg)
	}
	// Listing comments fails: still a warning.
	e.gh.FailOn["Comments"] = true
	if out := e.run("evidence", "publish", "01"); !strings.Contains(out, "comment 5003 on #101 (4 files) · ⚠ couldn't list comments") {
		t.Fatalf("out: %s", out)
	}
	// The next publish retries all of them.
	if out := e.run("evidence", "publish", "01"); !strings.Contains(out, "replaced 3 old") || len(e.commentIDs(101)) != 1 {
		t.Fatalf("retry: %s %v", out, e.commentIDs(101))
	}
}

func TestEvidencePublishNeedsAttach(t *testing.T) {
	e := readyEv(t)
	e.gh.NoAttach = true
	_, se, code := e.try("evidence", "publish", "01")
	if code != 1 || !strings.Contains(se, "gh has no --attach; upgrade to gh 2.107.0 or later (prstk doctor checks it)") {
		t.Fatalf("no attach: %d %s", code, se)
	}
	if _, se, code := e.try("ready", "01"); code != 1 || !strings.Contains(se, "gh has no --attach") || e.status("01") != plan.DirectorReview {
		t.Fatalf("ready: %d %s", code, se)
	}
	e.gh.NoAttach = false
	e.gh.AttachProbeErr = fmt.Errorf("gh: not found")
	if _, se, code := e.try("evidence", "publish", "01"); code != 1 || !strings.Contains(se, "gh: not found") {
		t.Fatalf("probe error: %d %s", code, se)
	}
	if len(e.gh.AttachCalls) != 0 || len(e.evComments(101)) != 0 {
		t.Fatal("posted without --attach")
	}
}

func TestEvidencePublishRefusals(t *testing.T) {
	// No PR yet.
	e := evPR(t, "screenshots")
	e.evAdd("before", "a.png")
	if _, se, code := e.try("evidence", "publish", "01"); code != 1 || !strings.Contains(se, "no GitHub PR yet") {
		t.Fatalf("no PR: %d %s", code, se)
	}
	// No evidence level.
	e = evPR(t, "")
	e.work("01", "main.go", "package main\n")
	e.run("open", "01")
	if _, se, code := e.try("evidence", "publish", "01"); code != 1 || !strings.Contains(se, "no audit evidence level") {
		t.Fatalf("no level: %d %s", code, se)
	}
	// An image over the image limit.
	e = readyEv(t)
	setPublishLimit(t, plan.KindImage, 10)
	_, se, code := e.try("evidence", "publish", "01")
	if code != 1 || !strings.Contains(se, "a.png is 14 bytes, over the 10-byte publish limit for images; re-capture it smaller (prstk evidence add 01 --phase before --step 1 --file <smaller file>)") {
		t.Fatalf("size: %d %s", code, se)
	}
	if len(e.gh.AttachCalls) != 0 || len(e.evComments(101)) != 0 {
		t.Fatal("refused publish commented")
	}
	// ready fails too (re-runnable) and leaves the PR in director-review.
	if _, se, code := e.try("ready", "01"); code != 1 || !strings.Contains(se, "publishing audit evidence failed") || !strings.Contains(se, "--no-publish") {
		t.Fatalf("ready: %d %s", code, se)
	}
	if e.status("01") != plan.DirectorReview || e.gh.PRs[101].IsDraft == false {
		t.Fatal("failed ready changed state")
	}
}

// videoEv is PR 01 at the video level, opened as #101, with a video before
// and after for step 1 and an image after for step 2.
func videoEv(t *testing.T) *env {
	t.Helper()
	e := evPR(t, "video")
	e.evAdd("before", "flow.webm", "--caption", "Sign in")
	e.work("01", "main.go", "package main\n")
	e.run("open", "01")
	e.approve()
	e.run("evidence", "add", "01", "--phase", "after", "--file", e.shot("flow2.mp4"), "--caption", "Sign in")
	e.run("evidence", "add", "01", "--phase", "after", "--file", e.shot("done.png"), "--step", "2")
	return e
}

func TestEvidencePublishVideo(t *testing.T) {
	e := videoEv(t)
	// The image limit doesn't apply to video.
	setPublishLimit(t, plan.KindImage, 10)
	setPublishLimit(t, plan.KindVideo, 100)
	if _, se, code := e.try("evidence", "publish", "01"); code != 1 || !strings.Contains(se, "done.png is 17 bytes, over the 10-byte publish limit for images") {
		t.Fatalf("image limit: %d %s", code, se)
	}
	setPublishLimit(t, plan.KindImage, 100)
	setPublishLimit(t, plan.KindVideo, 10)
	if _, se, code := e.try("evidence", "publish", "01"); code != 1 || !strings.Contains(se, "flow.webm is 18 bytes, over the 10-byte publish limit for videos; re-capture it smaller (prstk evidence add 01 --phase before --step 1 --file <smaller file>)") {
		t.Fatalf("video limit: %d %s", code, se)
	}
	setPublishLimit(t, plan.KindVideo, 100)

	e.run("evidence", "publish", "01")
	c := e.gh.AttachCalls[0]
	// gh refuses alt text on a video.
	want := []string{"before/01-flow.webm#", "after/01-flow2.mp4#", "after/02-done.png#done.png"}
	if got := attachRels(t, c); strings.Join(got, "\n") != strings.Join(want, "\n") {
		t.Fatalf("attachments: %v", got)
	}
	head := e.head()
	m, err := plan.LoadEvidence(e.initiative().PR("01"))
	if err != nil {
		t.Fatal(err)
	}
	beforeSHA := shortSHA(m.Items[0].Commit)
	for _, want := range []string{
		"| 1 | ▶ video below<br><sub>Sign in · `" + e.gh.AttachCalls[0].Body[0:0] + beforeSHA + "`</sub> | ▶ video below<br><sub>Sign in · `" + head[:7] + "`</sub> |\n" +
			"| 2 | — | ![done.png](./after/02-done.png)<br><sub>`" + head[:7] + "`</sub> |\n" +
			"\n#### Step 1 · before\n\n![](./before/01-flow.webm)\n" +
			"\n#### Step 1 · after\n\n![](./after/01-flow2.mp4)\n" +
			"\n<sub>Published by",
	} {
		if !strings.Contains(c.Body, want) {
			t.Fatalf("missing %q:\n%s", want, c.Body)
		}
	}
}

func TestEvidencePublishTooManyFiles(t *testing.T) {
	e := evPR(t, "screenshots")
	for i := 1; i <= gh.MaxAttachments+1; i++ {
		if _, se, code := e.evAdd("before", fmt.Sprintf("s%d.png", i)); code != 0 {
			t.Fatal(se)
		}
	}
	e.work("01", "main.go", "package main\n")
	e.run("open", "01")
	_, se, code := e.try("evidence", "publish", "01")
	if code != 1 || !strings.Contains(se, "01 has 51 captures to publish; a comment takes at most 50 attachments") {
		t.Fatalf("too many: %d %s", code, se)
	}
	if len(e.gh.AttachCalls) != 0 {
		t.Fatal("published anyway")
	}
}

func TestEvidencePublishLegacyBranchKeyWarns(t *testing.T) {
	e := readyEv(t)
	os.WriteFile(filepath.Join(e.initiative().RepoDir(), "config.yaml"), []byte("evidence_branch: audit/captures\n"), 0o644)
	out := e.run("evidence", "publish", "01")
	lines := strings.Split(out, "\n")
	if len(lines) != 2 || lines[0] != "⚠ evidence_branch in config.yaml is ignored: evidence is now uploaded as PR attachments" || !strings.HasPrefix(lines[1], "01 evidence published") {
		t.Fatalf("out:\n%s", out)
	}
	if strings.Contains(e.evComments(101)[0], "audit/captures") {
		t.Fatal("comment mentions the old branch")
	}
	// Without the key: no warning.
	os.WriteFile(filepath.Join(e.initiative().RepoDir(), "config.yaml"), []byte("evidence_publish: true\n"), 0o644)
	if out := e.run("evidence", "publish", "01"); strings.Contains(out, "evidence_branch") {
		t.Fatalf("out: %s", out)
	}
}

func TestReadyPublishes(t *testing.T) {
	e := readyEv(t)
	out := e.run("ready", "01")
	if !strings.Contains(out, " · released w1 · evidence published (comment 5001)") || e.status("01") != plan.AwaitingYou {
		t.Fatalf("ready: %s", out)
	}
	if len(e.evComments(101)) != 1 || !strings.Contains(e.logText(), "evidence publish 01 → comment #5001 (4 files)") {
		t.Fatalf("comments %v\nLOG:\n%s", e.evComments(101), e.logText())
	}
	// Publish runs before gh pr ready.
	var iPub, iReady = -1, -1
	for i, c := range e.gh.Calls {
		switch {
		case strings.HasPrefix(c, "comment-attach #101 → 5001"):
			iPub = i
		case c == "ready #101":
			iReady = i
		}
	}
	if iPub < 0 || iReady < iPub {
		t.Fatalf("calls: %v", e.gh.Calls)
	}
}

func TestReadyPublishDeleteWarning(t *testing.T) {
	e := readyEv(t)
	e.run("evidence", "publish", "01")
	e.gh.FailOn["DeleteComment"] = true
	out := e.run("ready", "01")
	if !strings.Contains(out, " · evidence published (comment 5002) · ⚠ couldn't delete old evidence comment 5001") || e.status("01") != plan.AwaitingYou {
		t.Fatalf("ready: %s", out)
	}
}

func TestReadyNoPublish(t *testing.T) {
	e := readyEv(t)
	out := e.run("ready", "01", "--no-publish")
	if !strings.Contains(out, "evidence not published (--no-publish)") || e.status("01") != plan.AwaitingYou {
		t.Fatalf("ready: %s", out)
	}
	if len(e.gh.AttachCalls) != 0 || len(e.evComments(101)) != 0 {
		t.Fatal("--no-publish published")
	}
	if !strings.Contains(e.logText(), "· evidence · prstk\n01 publish skipped at ready (--no-publish)") {
		t.Fatalf("LOG:\n%s", e.logText())
	}
}

func TestEvidencePublishDisabled(t *testing.T) {
	e := readyEv(t)
	in := e.initiative()
	os.WriteFile(filepath.Join(in.RepoDir(), "config.yaml"), []byte("evidence_publish: false\n"), 0o644)
	if _, se, code := e.try("evidence", "publish", "01"); code != 1 || !strings.Contains(se, "evidence_publish: false") {
		t.Fatalf("command: %d %s", code, se)
	}
	out := e.run("ready", "01")
	if strings.Contains(out, "evidence") || e.status("01") != plan.AwaitingYou {
		t.Fatalf("ready: %s", out)
	}
	if len(e.gh.AttachCalls) != 0 || len(e.evComments(101)) != 0 || strings.Contains(e.logText(), "publish") {
		t.Fatal("disabled publish still published")
	}
}

func TestReadySkipEvidencePublishesBefores(t *testing.T) {
	e := evPR(t, "screenshots")
	e.evAdd("before", "a.png")
	e.work("01", "main.go", "package main\n")
	e.run("open", "01")
	e.approve()
	e.run("ready", "01", "--skip-evidence", "copy-only change")
	cs := e.evComments(101)
	if len(cs) != 1 || !strings.Contains(cs[0], "No after captures (skipped: copy-only change).") || !strings.Contains(cs[0], "| 1 | ![a.png](./before/01-a.png)") || !strings.Contains(cs[0], " | — |") {
		t.Fatalf("comment: %v", cs)
	}
	if strings.Contains(cs[0], "After captures at") {
		t.Fatalf("no after commit to show:\n%s", cs[0])
	}

	// --skip-evidence with no captures at all: nothing to publish, not an error.
	e = evPR(t, "screenshots")
	e.work("01", "main.go", "package main\n")
	e.run("open", "01", "--skip-evidence", "new screen")
	e.approve()
	out := e.run("ready", "01", "--skip-evidence", "new screen")
	if strings.Contains(out, "published") || len(e.evComments(101)) != 0 {
		t.Fatalf("ready: %s", out)
	}
}

func TestAttachRel(t *testing.T) {
	for _, c := range []struct {
		it   plan.EvidenceItem
		want string
	}{
		{plan.EvidenceItem{Phase: plan.PhaseBefore, Step: 1, File: "login.png"}, "before/01-login.png"},
		{plan.EvidenceItem{Phase: plan.PhaseAfter, Step: 12, File: "a b#c(1).PNG"}, "after/12-a-b-c-1-.PNG"},
		{plan.EvidenceItem{Phase: plan.PhaseAfter, Step: 100, File: "x.mp4"}, "after/100-x.mp4"},
	} {
		if got := attachRel(c.it); got != c.want {
			t.Errorf("attachRel(%q) = %q, want %q", c.it.File, got, c.want)
		}
	}
}

// Golden bodies: one screenshots PR, one video PR.

func TestEvidenceCommentGoldenScreenshots(t *testing.T) {
	at := time.Date(2026, 11, 6, 12, 0, 0, 0, time.UTC)
	b1 := plan.EvidenceItem{Phase: plan.PhaseBefore, Step: 1, File: "login.png", Kind: plan.KindImage, Caption: "Login | error", Commit: "1111111aaaa"}
	a1 := plan.EvidenceItem{Phase: plan.PhaseAfter, Step: 1, File: "login.png", Kind: plan.KindImage, Caption: "Login | error", Commit: "2222222bbbb", CapturedAt: at}
	a2 := plan.EvidenceItem{Phase: plan.PhaseAfter, Step: 2, File: "spin.gif", Kind: plan.KindImage, Commit: "3333333cccc", CapturedAt: at.Add(time.Minute)}
	got := evidenceComment(evidenceCommentOpts{
		Level: "screenshots",
		Pairs: []plan.EvidencePair{{Step: 1, Before: &b1, After: &a1}, {Step: 2, After: &a2}},
		Head:  "3333333cccc",
	})
	want := `<!-- prstk:evidence -->
### Audit evidence

**Level:** screenshots · **After captures at:** ` + "`3333333`" + `

| Step | Before | After |
| --- | --- | --- |
| 1 | ![Login \| error](./before/01-login.png)<br><sub>Login \| error · ` + "`1111111`" + `</sub> | ![Login \| error](./after/01-login.png)<br><sub>Login \| error · ` + "`2222222`" + ` (stale)</sub> |
| 2 | — | ![spin.gif](./after/02-spin.gif)<br><sub>` + "`3333333`" + `</sub> |

<sub>Published by ` + "`prstk evidence publish`" + `. A later publish replaces this comment.</sub>

` + plan.DirectorMarker + "\n"
	if got != want {
		t.Fatalf("got:\n%s\nwant:\n%s", got, want)
	}
}

func TestEvidenceCommentGoldenVideo(t *testing.T) {
	at := time.Date(2026, 11, 6, 12, 0, 0, 0, time.UTC)
	b1 := plan.EvidenceItem{Phase: plan.PhaseBefore, Step: 1, File: "flow.webm", Kind: plan.KindVideo, Caption: "Flow", Commit: "1111111aaaa"}
	b2 := plan.EvidenceItem{Phase: plan.PhaseBefore, Step: 2, File: "menu.png", Kind: plan.KindImage, Commit: "1111111aaaa"}
	a2 := plan.EvidenceItem{Phase: plan.PhaseAfter, Step: 2, File: "menu.mp4", Kind: plan.KindVideo, Caption: "Menu", Commit: "2222222bbbb", CapturedAt: at}
	got := evidenceComment(evidenceCommentOpts{
		Level:      "video",
		Pairs:      []plan.EvidencePair{{Step: 1, Before: &b1}, {Step: 2, Before: &b2, After: &a2}},
		Head:       "2222222bbbb",
		SkipReason: "ignored when there are afters",
	})
	want := `<!-- prstk:evidence -->
### Audit evidence

**Level:** video · **After captures at:** ` + "`2222222`" + `

| Step | Before | After |
| --- | --- | --- |
| 1 | ▶ video below<br><sub>Flow · ` + "`1111111`" + `</sub> | — |
| 2 | ![menu.png](./before/02-menu.png)<br><sub>` + "`1111111`" + `</sub> | ▶ video below<br><sub>Menu · ` + "`2222222`" + `</sub> |

#### Step 1 · before

![](./before/01-flow.webm)

#### Step 2 · after

![](./after/02-menu.mp4)

<sub>Published by ` + "`prstk evidence publish`" + `. A later publish replaces this comment.</sub>

` + plan.DirectorMarker + "\n"
	if got != want {
		t.Fatalf("got:\n%s\nwant:\n%s", got, want)
	}
}
