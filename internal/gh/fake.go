package gh

import (
	"fmt"
	"os"
	"sync"
)

// Fake is an in-memory GitHub for tests.
type Fake struct {
	mu    sync.Mutex
	next  int
	PRs   map[int]*FakePR
	Calls []string
	// Reviews records every posted review/comment, in order.
	Reviews []FakeReview
	// FeedbackItems is what Feedback returns, per PR number.
	FeedbackItems map[int][]FeedbackItem
	// FailOn makes the named method return an error once (for idempotency tests).
	FailOn map[string]bool
	// IssueComments holds conversation comments per PR number, oldest
	// first (Comments, CreateComment and EditComment use it).
	IssueComments map[int][]FakeComment
	nextComment   int64
	// AttachCalls records every CreateCommentWithAttachments call that passed
	// validation, in order.
	AttachCalls []FakeAttachCall
	// FailPartialAttach makes the next CreateCommentWithAttachments post the
	// comment and then return its id with an error (some uploads failed).
	FailPartialAttach bool
	// NoAttach makes SupportsAttach report false (an old gh).
	NoAttach bool
	// AttachProbeErr makes SupportsAttach return this error (gh can't run).
	AttachProbeErr error
}

// FakeAttachCall is one recorded CreateCommentWithAttachments call.
type FakeAttachCall struct {
	Repo     string
	N        int
	BodyFile string
	Body     string // contents of BodyFile when the call was made ("" if unreadable)
	Files    []Attachment
	ID       int64 // id of the comment created (0 when the call failed outright)
}

// FakeComment is one conversation comment.
type FakeComment struct {
	ID   int64
	Body string
}

// FakeReview is one posted review. Kind is "review" or, after the primary
// path failed, "comment".
type FakeReview struct {
	Repo string
	N    int
	Kind string
	Body string
}

type FakePR struct {
	PRInfo
	Head, Title string
}

func NewFake() *Fake {
	return &Fake{next: 100, PRs: map[int]*FakePR{}, FailOn: map[string]bool{}, FeedbackItems: map[int][]FeedbackItem{}, IssueComments: map[int][]FakeComment{}, nextComment: 5000}
}

func (f *Fake) fail(m string) error {
	if f.FailOn[m] {
		delete(f.FailOn, m)
		return fmt.Errorf("fake %s failure", m)
	}
	return nil
}

func (f *Fake) FindOpenPR(repo, head string) (int, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.Calls = append(f.Calls, "find "+head)
	for n, p := range f.PRs {
		if p.Head == head && p.State == "OPEN" {
			return n, nil
		}
	}
	return 0, nil
}

func (f *Fake) CreatePR(repo string, a CreateArgs) (int, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if err := f.fail("CreatePR"); err != nil {
		return 0, err
	}
	f.next++
	n := f.next
	f.PRs[n] = &FakePR{PRInfo: PRInfo{Number: n, State: "OPEN", IsDraft: a.Draft, Body: a.Body, BaseRef: a.Base}, Head: a.Head, Title: a.Title}
	f.Calls = append(f.Calls, fmt.Sprintf("create %s→%s #%d", a.Head, a.Base, n))
	return n, nil
}

func (f *Fake) get(n int) (*FakePR, error) {
	p, ok := f.PRs[n]
	if !ok {
		return nil, fmt.Errorf("no PR #%d", n)
	}
	return p, nil
}

func (f *Fake) View(repo string, n int) (PRInfo, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	p, err := f.get(n)
	if err != nil {
		return PRInfo{}, err
	}
	return p.PRInfo, nil
}

func (f *Fake) EditBody(repo string, n int, body string) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	if err := f.fail("EditBody"); err != nil {
		return err
	}
	p, err := f.get(n)
	if err != nil {
		return err
	}
	p.Body = body
	f.Calls = append(f.Calls, fmt.Sprintf("body #%d", n))
	return nil
}

func (f *Fake) EditBase(repo string, n int, base string) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	p, err := f.get(n)
	if err != nil {
		return err
	}
	p.BaseRef = base
	f.Calls = append(f.Calls, fmt.Sprintf("base #%d %s", n, base))
	return nil
}

func (f *Fake) Ready(repo string, n int) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	p, err := f.get(n)
	if err != nil {
		return err
	}
	p.IsDraft = false
	f.Calls = append(f.Calls, fmt.Sprintf("ready #%d", n))
	return nil
}

// Review mimics Exec.Review: FailOn["Review"] makes the comment-review path
// fail once (so the plain-comment fallback is used); FailOn["Comment"] makes
// the fallback fail once too.
func (f *Fake) Review(repo string, n int, body string) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	if _, err := f.get(n); err != nil {
		return err
	}
	kind := "review"
	if err := f.fail("Review"); err != nil {
		if err := f.fail("Comment"); err != nil {
			return err
		}
		kind = "comment"
	}
	f.Reviews = append(f.Reviews, FakeReview{Repo: repo, N: n, Kind: kind, Body: body})
	f.Calls = append(f.Calls, fmt.Sprintf("%s #%d", kind, n))
	return nil
}

func (f *Fake) Feedback(repo string, n int) ([]FeedbackItem, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if err := f.fail("Feedback"); err != nil {
		return nil, err
	}
	if _, err := f.get(n); err != nil {
		return nil, err
	}
	f.Calls = append(f.Calls, fmt.Sprintf("feedback #%d", n))
	return append([]FeedbackItem(nil), f.FeedbackItems[n]...), nil
}

func (f *Fake) Comments(repo string, n int) ([]Comment, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if err := f.fail("Comments"); err != nil {
		return nil, err
	}
	if _, err := f.get(n); err != nil {
		return nil, err
	}
	var out []Comment
	for _, c := range f.IssueComments[n] {
		out = append(out, Comment{ID: c.ID, Body: c.Body})
	}
	return out, nil
}

func (f *Fake) CreateComment(repo string, n int, body string) (int64, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if err := f.fail("CreateComment"); err != nil {
		return 0, err
	}
	if _, err := f.get(n); err != nil {
		return 0, err
	}
	f.nextComment++
	id := f.nextComment
	f.IssueComments[n] = append(f.IssueComments[n], FakeComment{ID: id, Body: body})
	f.Calls = append(f.Calls, fmt.Sprintf("comment-create #%d → %d", n, id))
	return id, nil
}

func (f *Fake) EditComment(repo string, id int64, body string) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	if err := f.fail("EditComment"); err != nil {
		return err
	}
	for n, cs := range f.IssueComments {
		for i := range cs {
			if cs[i].ID == id {
				cs[i].Body = body
				f.Calls = append(f.Calls, fmt.Sprintf("comment-edit #%d %d", n, id))
				return nil
			}
		}
	}
	return fmt.Errorf("no comment %d", id)
}

// CreateCommentWithAttachments validates like Exec, then records the call and
// posts a comment whose body is the body file's contents. FailOn[
// "CreateCommentWithAttachments"] fails once with nothing posted;
// FailPartialAttach posts the comment and returns its id with an error.
func (f *Fake) CreateCommentWithAttachments(repo string, n int, bodyFile string, files []Attachment) (int64, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if _, err := attachArgs(repo, n, bodyFile, files); err != nil {
		return 0, err
	}
	if err := f.fail("CreateCommentWithAttachments"); err != nil {
		return 0, err
	}
	if _, err := f.get(n); err != nil {
		return 0, err
	}
	b, _ := os.ReadFile(bodyFile)
	f.nextComment++
	id := f.nextComment
	f.IssueComments[n] = append(f.IssueComments[n], FakeComment{ID: id, Body: string(b)})
	f.AttachCalls = append(f.AttachCalls, FakeAttachCall{Repo: repo, N: n, BodyFile: bodyFile, Body: string(b), Files: append([]Attachment(nil), files...), ID: id})
	f.Calls = append(f.Calls, fmt.Sprintf("comment-attach #%d → %d (%d files)", n, id, len(files)))
	if f.FailPartialAttach {
		f.FailPartialAttach = false
		return id, fmt.Errorf("fake partial upload failure (comment %d posted)", id)
	}
	return id, nil
}

// DeleteComment removes conversation comment id; an unknown id is a no-op
// (Exec treats a 404 as success).
func (f *Fake) DeleteComment(repo string, id int64) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	if err := f.fail("DeleteComment"); err != nil {
		return err
	}
	for n, cs := range f.IssueComments {
		for i := range cs {
			if cs[i].ID == id {
				f.IssueComments[n] = append(append([]FakeComment(nil), cs[:i]...), cs[i+1:]...)
				f.Calls = append(f.Calls, fmt.Sprintf("comment-delete #%d %d", n, id))
				return nil
			}
		}
	}
	f.Calls = append(f.Calls, fmt.Sprintf("comment-delete missing %d", id))
	return nil
}

func (f *Fake) SupportsAttach() (bool, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.AttachProbeErr != nil {
		return false, f.AttachProbeErr
	}
	return !f.NoAttach, nil
}

func (f *Fake) AuthStatus() error { return nil }

// Merge simulates the human reviewer merging a PR.
func (f *Fake) Merge(n int) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if p, ok := f.PRs[n]; ok {
		p.State = "MERGED"
		p.MergedAt = "2026-11-03T20:00:00Z"
	}
}

// MergeAt simulates a merge at an RFC 3339 time.
func (f *Fake) MergeAt(n int, at string) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if p, ok := f.PRs[n]; ok {
		p.State = "MERGED"
		p.MergedAt = at
	}
}
