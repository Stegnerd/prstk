package cli

import (
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"strings"

	"github.com/Stegnerd/prstk/internal/gh"
	"github.com/Stegnerd/prstk/internal/plan"
)

// EvidenceCommentMarker starts the one audit-evidence comment prstk keeps on
// a PR; each publish posts a new comment and deletes every older one that
// starts with it.
const EvidenceCommentMarker = "<!-- prstk:evidence -->"

// publishLimits is the largest capture publish uploads, per kind: gh's own
// limits for --attach (GitHub refuses videos over 10 MB on a free plan; gh
// surfaces that error). A variable so tests can lower it.
var publishLimits = map[plan.EvidenceKind]int64{
	plan.KindImage: 10 << 20,
	plan.KindVideo: 100 << 20,
}

// evidenceBranchWarning is printed when config.yaml still sets evidence_branch.
const evidenceBranchWarning = "evidence_branch in config.yaml is ignored: evidence is now uploaded as PR attachments"

// publishFile is one capture going into the evidence comment.
type publishFile struct {
	item  plan.EvidenceItem
	local string // absolute path under the PR's evidence dir
}

type publishResult struct {
	CommentID int64
	Files     int
	Deleted   []int64  // older evidence comments removed
	Warnings  []string // cleanup that failed; the new comment is up regardless
}

func (r publishResult) warnSuffix() string {
	s := ""
	for _, w := range r.Warnings {
		s += " · ⚠ " + w
	}
	return s
}

func byteLimit(n int64) string {
	if n >= 1<<20 && n%(1<<20) == 0 {
		return fmt.Sprintf("%d MB", n>>20)
	}
	return fmt.Sprintf("%d-byte", n)
}

// ---- evidence publish ----

func cmdEvidencePublish(a *App, id string) error {
	return a.mutate(func(in *plan.Initiative) (string, error) {
		p := in.PR(id)
		if p == nil {
			return "", fmt.Errorf("no PR %q", id)
		}
		if !in.Config.PublishEvidence() {
			return "", fmt.Errorf("evidence publishing is off (evidence_publish: false in %s/config.yaml)", in.RepoDir())
		}
		r, err := a.publishEvidence(in, p)
		if err != nil {
			return "", err
		}
		return publishSummary(p, r), nil
	})
}

func publishSummary(p *plan.Spec, r publishResult) string {
	s := fmt.Sprintf("%s evidence published · comment %d on #%d (%d files", p.ID, r.CommentID, p.PRNumber, r.Files)
	if len(r.Deleted) > 0 {
		s += fmt.Sprintf(", replaced %d old", len(r.Deleted))
	}
	return s + ")" + r.warnSuffix()
}

// readyPublish is ready's publish step, after the evidence gate. It does
// nothing for a PR without evidence or captures, or when publishing is off.
// It returns a suffix for ready's success message.
func (a *App) readyPublish(in *plan.Initiative, p *plan.Spec, noPublish bool) (string, error) {
	if p.Evidence == plan.EvidenceNone || !in.Config.PublishEvidence() {
		return "", nil
	}
	m, err := plan.LoadEvidence(p)
	if err != nil {
		return "", err
	}
	if len(m.Items) == 0 {
		return "", nil
	}
	if noPublish {
		if err := in.AppendLog(a.Now(), "evidence", fmt.Sprintf("%s publish skipped at ready (--no-publish)", p.ID)); err != nil {
			return "", err
		}
		return " · evidence not published (--no-publish)", nil
	}
	r, err := a.publishEvidence(in, p)
	if err != nil {
		return "", fmt.Errorf("publishing audit evidence failed: %w\nfix it and re-run prstk ready %s, or pass --no-publish", err, p.ID)
	}
	return fmt.Sprintf(" · evidence published (comment %d)", r.CommentID) + r.warnSuffix(), nil
}

// publishEvidence uploads p's current captures (newest before and after per
// step) as attachments of a new evidence comment with gh pr comment --attach,
// then deletes every older evidence comment on the PR. If the upload fails,
// the old comment stays, so the PR always keeps its last good evidence.
func (a *App) publishEvidence(in *plan.Initiative, p *plan.Spec) (publishResult, error) {
	var r publishResult
	if in.Config.EvidenceBranchIgnored() {
		a.out("⚠ %s", evidenceBranchWarning)
	}
	if p.PRNumber <= 0 {
		return r, fmt.Errorf("%s has no GitHub PR yet; run prstk open %s first", p.ID, p.ID)
	}
	if p.Evidence == plan.EvidenceNone {
		return r, fmt.Errorf("%s has no audit evidence level", p.ID)
	}
	m, err := plan.LoadEvidence(p)
	if err != nil {
		return r, err
	}
	pairs := m.Pairs()
	var files []publishFile
	for _, pr := range pairs {
		for _, it := range []*plan.EvidenceItem{pr.Before, pr.After} {
			if it != nil {
				files = append(files, publishFile{item: *it, local: p.EvidenceFilePath(*it)})
			}
		}
	}
	if len(files) == 0 {
		return r, fmt.Errorf("%s has no captures to publish", p.ID)
	}
	ok, err := a.GH.SupportsAttach()
	if err != nil {
		return r, err
	}
	if !ok {
		return r, fmt.Errorf("gh has no --attach; upgrade to gh 2.107.0 or later (prstk doctor checks it)")
	}
	if len(files) > gh.MaxAttachments {
		return r, fmt.Errorf("%s has %d captures to publish; a comment takes at most %d attachments", p.ID, len(files), gh.MaxAttachments)
	}
	for _, f := range files {
		fi, err := os.Lstat(f.local)
		if err != nil {
			return r, fmt.Errorf("capture %s: %w", f.item.File, err)
		}
		if !fi.Mode().IsRegular() {
			return r, fmt.Errorf("capture %s is not a regular file", f.local)
		}
		if fi.Size() == 0 {
			return r, fmt.Errorf("capture %s is empty; re-capture it (prstk evidence add %s --phase %s --step %d --file <file>)",
				f.local, p.ID, f.item.Phase, f.item.Step)
		}
		limit, known := publishLimits[f.item.Kind]
		if !known {
			return r, fmt.Errorf("capture %s has unknown kind %q", f.local, f.item.Kind)
		}
		if fi.Size() > limit {
			return r, fmt.Errorf("capture %s is %d bytes, over the %s publish limit for %ss; re-capture it smaller (prstk evidence add %s --phase %s --step %d --file <smaller file>)",
				f.local, fi.Size(), byteLimit(limit), f.item.Kind, p.ID, f.item.Phase, f.item.Step)
		}
	}

	head := ""
	if h, err := a.worktreeHead(in, p.ID); err == nil {
		head = h
	}
	body := evidenceComment(evidenceCommentOpts{
		Level: p.Evidence, Pairs: pairs, Head: head, SkipReason: lastReadySkip(in, p.ID),
	})

	// Stage the body and the captures side by side, so the body's short
	// relative references resolve against the body file's directory.
	tmp, err := os.MkdirTemp("", "prstk-evidence-")
	if err != nil {
		return r, err
	}
	defer os.RemoveAll(tmp)
	var atts []gh.Attachment
	for _, f := range files {
		dst := filepath.Join(tmp, filepath.FromSlash(attachRel(f.item)))
		if err := os.MkdirAll(filepath.Dir(dst), 0o755); err != nil {
			return r, err
		}
		// gh stats and opens the path (following the link) and matches body
		// references by the path as given, so a symlink is enough.
		if err := os.Symlink(f.local, dst); err != nil {
			return r, err
		}
		att := gh.Attachment{Path: dst}
		if f.item.Kind == plan.KindImage { // gh refuses alt text on a video
			att.Alt = captionOr(f.item)
		}
		atts = append(atts, att)
	}
	bodyFile := filepath.Join(tmp, "comment.md")
	if err := os.WriteFile(bodyFile, []byte(body), 0o644); err != nil {
		return r, err
	}

	repo, n := in.Meta.Repo, p.PRNumber
	id, err := a.GH.CreateCommentWithAttachments(repo, n, bodyFile, atts)
	if err != nil {
		if id != 0 {
			// Some uploads failed but gh posted a partial comment: remove it
			// so the previous evidence comment stays the only one.
			if derr := a.GH.DeleteComment(repo, id); derr != nil {
				return r, fmt.Errorf("%w; the partial evidence comment %d could not be deleted (%v): delete it by hand", err, id, derr)
			}
			return r, fmt.Errorf("upload failed; the partial evidence comment %d was deleted and the previous evidence comment is kept: %w", id, err)
		}
		return r, err
	}
	r.CommentID, r.Files = id, len(atts)

	comments, err := a.GH.Comments(repo, n)
	if err != nil {
		r.Warnings = append(r.Warnings, fmt.Sprintf("couldn't list comments to remove older evidence comments: %v", err))
	}
	for _, c := range comments {
		if c.ID == id || !strings.HasPrefix(strings.TrimSpace(c.Body), EvidenceCommentMarker) {
			continue
		}
		if err := a.GH.DeleteComment(repo, c.ID); err != nil {
			r.Warnings = append(r.Warnings, fmt.Sprintf("couldn't delete old evidence comment %d (the next publish retries): %v", c.ID, err))
			continue
		}
		r.Deleted = append(r.Deleted, c.ID)
	}

	entry := fmt.Sprintf("evidence publish %s → comment #%d (%d files", p.ID, id, r.Files)
	if len(r.Deleted) > 0 {
		var ds []string
		for _, d := range r.Deleted {
			ds = append(ds, fmt.Sprintf("#%d", d))
		}
		entry += "; deleted " + strings.Join(ds, ", ")
	}
	if err := in.AppendLog(a.Now(), "evidence", entry+")"); err != nil {
		return r, err
	}
	return r, nil
}

// attachRel is the slash-separated path of it's staged copy relative to the
// comment body: <phase>/<step>-<file>, the file name limited to
// [A-Za-z0-9._-] so the markdown reference needs no escaping.
func attachRel(it plan.EvidenceItem) string {
	name := strings.Map(func(r rune) rune {
		switch {
		case r >= 'a' && r <= 'z', r >= 'A' && r <= 'Z', r >= '0' && r <= '9', r == '.', r == '_', r == '-':
			return r
		}
		return '-'
	}, it.File)
	return fmt.Sprintf("%s/%02d-%s", it.Phase, it.Step, name)
}

// captionOr is it's trimmed caption, or its file name when it has none.
func captionOr(it plan.EvidenceItem) string {
	if c := strings.TrimSpace(it.Caption); c != "" {
		return c
	}
	return it.File
}

var readySkipRe = regexp.MustCompile(`(?m)^(\S+) gate skipped at ready: (.*)$`)

// lastReadySkip is the reason of id's latest ready-gate skip in LOG.md, or "".
func lastReadySkip(in *plan.Initiative, id string) string {
	data, err := os.ReadFile(in.LogPath())
	if err != nil {
		return ""
	}
	reason := ""
	for _, m := range readySkipRe.FindAllStringSubmatch(string(data), -1) {
		if m[1] == id {
			reason = strings.TrimSpace(m[2])
		}
	}
	return reason
}

// ---- comment ----

type evidenceCommentOpts struct {
	Level      string
	Pairs      []plan.EvidencePair
	Head       string // worktree HEAD; "" when unknown (no stale marks)
	SkipReason string // latest ready-gate skip reason, for "no after captures"
}

// evidenceComment renders the body file of the PR's evidence comment. Every
// capture is referenced by its path relative to the body file (attachRel);
// gh rewrites each reference to the uploaded asset's URL. An image sits in
// the table. A video can't: GitHub only plays a video whose URL is a
// paragraph of its own, so its cell points below the table, where each video
// gets a heading and a `![](./path)` alone in a paragraph, which gh replaces
// with the bare asset URL.
func evidenceComment(o evidenceCommentOpts) string {
	// The capture commit is the HEAD the newest after capture was taken at.
	var newest *plan.EvidenceItem
	for i := range o.Pairs {
		if a := o.Pairs[i].After; a != nil && (newest == nil || !a.CapturedAt.Before(newest.CapturedAt)) {
			newest = a
		}
	}
	capture, hasAfter := "", newest != nil
	if hasAfter {
		capture = newest.Commit
	}

	var b strings.Builder
	b.WriteString(EvidenceCommentMarker + "\n")
	b.WriteString("### Audit evidence\n\n")
	fmt.Fprintf(&b, "**Level:** %s", o.Level)
	if capture != "" {
		fmt.Fprintf(&b, " · **After captures at:** `%s`", shortSHA(capture))
	}
	b.WriteString("\n\n")
	if !hasAfter {
		if o.SkipReason != "" {
			fmt.Fprintf(&b, "No after captures (skipped: %s).\n\n", cellText(o.SkipReason))
		} else {
			b.WriteString("No after captures yet.\n\n")
		}
	}
	b.WriteString("| Step | Before | After |\n| --- | --- | --- |\n")
	var videos []plan.EvidenceItem
	cell := func(it *plan.EvidenceItem, after bool) string {
		if it == nil {
			return "—"
		}
		caption := strings.TrimSpace(it.Caption)
		var media string
		if it.Kind == plan.KindVideo {
			media = "▶ video below"
			videos = append(videos, *it)
		} else {
			media = fmt.Sprintf("![%s](./%s)", linkText(captionOr(*it)), attachRel(*it))
		}
		meta := "`" + shortSHA(it.Commit) + "`"
		if caption != "" {
			meta = cellText(caption) + " · " + meta
		}
		if after && o.Head != "" && it.Commit != o.Head {
			meta += " (stale)"
		}
		return media + "<br><sub>" + meta + "</sub>"
	}
	for _, pr := range o.Pairs {
		fmt.Fprintf(&b, "| %d | %s | %s |\n", pr.Step, cell(pr.Before, false), cell(pr.After, true))
	}
	for _, v := range videos {
		fmt.Fprintf(&b, "\n#### Step %d · %s\n\n![](./%s)\n", v.Step, v.Phase, attachRel(v))
	}
	b.WriteString("\n<sub>Published by `prstk evidence publish`. A later publish replaces this comment.</sub>\n\n")
	// So feedback --from-gh doesn't import this comment as human feedback.
	b.WriteString(plan.DirectorMarker + "\n")
	return b.String()
}

// cellText makes s safe inside a markdown table cell.
func cellText(s string) string {
	s = strings.Join(strings.Fields(s), " ")
	return strings.NewReplacer("|", `\|`, "<", "&lt;", ">", "&gt;").Replace(s)
}

// linkText makes s safe as markdown link or image text.
func linkText(s string) string {
	return strings.NewReplacer("[", `\[`, "]", `\]`).Replace(cellText(s))
}
