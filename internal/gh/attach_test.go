package gh

import (
	"fmt"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
)

func TestCommentIDFromOutput(t *testing.T) {
	cases := []struct {
		out  string
		id   int64
		want bool
	}{
		{"https://github.com/o/r/pull/12#issuecomment-4242424242", 4242424242, true},
		{"warning: x\nhttps://github.com/o/r/pull/12#issuecomment-7\n", 7, true},
		{"https://github.com/o/r/pull/12", 0, false},
		{"", 0, false},
		{"https://github.com/o/r/pull/12#issuecomment-", 0, false},
	}
	for _, c := range cases {
		id, ok := commentIDFromOutput(c.out)
		if id != c.id || ok != c.want {
			t.Errorf("%q: got %d,%v want %d,%v", c.out, id, ok, c.id, c.want)
		}
	}
}

func TestAttachArgs(t *testing.T) {
	args, err := attachArgs("o/r", 12, "/b/body.md", []Attachment{
		{Path: "/e/one.png", Alt: "Before: login\nerror #1"},
		{Path: "/e/two.mp4"},
	})
	if err != nil {
		t.Fatal(err)
	}
	want := []string{"pr", "comment", "12", "-R", "o/r", "--body-file", "/b/body.md",
		"--attach", "/e/one.png#Before: login error #1", "--attach", "/e/two.mp4"}
	if !reflect.DeepEqual(args, want) {
		t.Fatalf("got %q\nwant %q", args, want)
	}
}

func TestAttachArgsRefusals(t *testing.T) {
	many := make([]Attachment, MaxAttachments+1)
	for i := range many {
		many[i] = Attachment{Path: fmt.Sprintf("/e/%d.png", i)}
	}
	if _, err := attachArgs("o/r", 1, "/b", many); err == nil || !strings.Contains(err.Error(), "50") {
		t.Errorf("51 files: %v", err)
	}
	if _, err := attachArgs("o/r", 1, "/b", many[:MaxAttachments]); err != nil {
		t.Errorf("50 files should be fine: %v", err)
	}
	for _, p := range []string{"/e/a#b.png", "", "rel/x.png"} {
		if _, err := attachArgs("o/r", 1, "/b", []Attachment{{Path: p}}); err == nil {
			t.Errorf("path %q should be refused", p)
		}
	}
}

// fakeGH installs a `gh` shell script on PATH that prints stdout/stderr and
// exits with code, and logs its arguments (one per line) to the returned file.
func fakeGH(t *testing.T, stdout, stderr string, code int) string {
	t.Helper()
	dir := t.TempDir()
	argsFile := filepath.Join(dir, "args")
	script := fmt.Sprintf("#!/bin/sh\nfor a in \"$@\"; do printf '%%s\\n' \"$a\" >> %q; done\ncat <<'EOF_OUT'\n%s\nEOF_OUT\ncat >&2 <<'EOF_ERR'\n%s\nEOF_ERR\nexit %d\n",
		argsFile, stdout, stderr, code)
	if err := os.WriteFile(filepath.Join(dir, "gh"), []byte(script), 0o755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", dir+string(os.PathListSeparator)+os.Getenv("PATH"))
	return argsFile
}

func TestExecCreateCommentWithAttachments(t *testing.T) {
	argsFile := fakeGH(t, "https://github.com/o/r/pull/9#issuecomment-555", "", 0)
	id, err := Exec{}.CreateCommentWithAttachments("o/r", 9, "/b/body.md", []Attachment{{Path: "/e/a.png", Alt: "A"}})
	if err != nil || id != 555 {
		t.Fatalf("got %d, %v", id, err)
	}
	b, _ := os.ReadFile(argsFile)
	if !strings.Contains(string(b), "--attach\n/e/a.png#A\n") || !strings.Contains(string(b), "--body-file\n/b/body.md\n") {
		t.Fatalf("args:\n%s", b)
	}
}

func TestExecCreateCommentPartialFailure(t *testing.T) {
	fakeGH(t, "https://github.com/o/r/pull/9#issuecomment-556", "upload of b.png failed", 1)
	id, err := Exec{}.CreateCommentWithAttachments("o/r", 9, "/b/body.md", []Attachment{{Path: "/e/a.png"}, {Path: "/e/b.png"}})
	if id != 556 || err == nil || !strings.Contains(err.Error(), "b.png failed") {
		t.Fatalf("want id 556 and an error, got %d, %v", id, err)
	}
}

func TestExecCreateCommentTotalFailure(t *testing.T) {
	fakeGH(t, "", "boom", 1)
	id, err := Exec{}.CreateCommentWithAttachments("o/r", 9, "/b/body.md", nil)
	if id != 0 || err == nil {
		t.Fatalf("got %d, %v", id, err)
	}
}

func TestExecCreateCommentNoURL(t *testing.T) {
	fakeGH(t, "all good", "", 0)
	id, err := Exec{}.CreateCommentWithAttachments("o/r", 9, "/b/body.md", nil)
	if id != 0 || err == nil || !strings.Contains(err.Error(), "all good") {
		t.Fatalf("got %d, %v", id, err)
	}
}

func TestExecCreateCommentValidatesBeforeRunning(t *testing.T) {
	argsFile := fakeGH(t, "https://x#issuecomment-1", "", 0)
	if _, err := (Exec{}).CreateCommentWithAttachments("o/r", 9, "/b", []Attachment{{Path: "/e/a#b.png"}}); err == nil {
		t.Fatal("want refusal")
	}
	if _, err := os.Stat(argsFile); err == nil {
		t.Fatal("gh must not run when validation fails")
	}
}

func TestExecDeleteComment(t *testing.T) {
	argsFile := fakeGH(t, "", "", 0)
	if err := (Exec{}).DeleteComment("o/r", 77); err != nil {
		t.Fatal(err)
	}
	b, _ := os.ReadFile(argsFile)
	if got := strings.Fields(string(b)); !reflect.DeepEqual(got, []string{"api", "-X", "DELETE", "repos/o/r/issues/comments/77"}) {
		t.Fatalf("args: %q", got)
	}
}

func TestExecDeleteComment404IsNil(t *testing.T) {
	fakeGH(t, "", "gh: Not Found (HTTP 404)", 1)
	if err := (Exec{}).DeleteComment("o/r", 77); err != nil {
		t.Fatalf("404 should be nil: %v", err)
	}
}

func TestExecDeleteCommentOtherErrors(t *testing.T) {
	fakeGH(t, "", "gh: Forbidden (HTTP 403)", 1)
	if err := (Exec{}).DeleteComment("o/r", 77); err == nil {
		t.Fatal("403 should be an error")
	}
}

func TestExecSupportsAttach(t *testing.T) {
	fakeGH(t, "FLAGS\n      --attach file   Attach an image\n  -b, --body text", "", 0)
	if ok, err := (Exec{}).SupportsAttach(); !ok || err != nil {
		t.Fatalf("new gh: %v %v", ok, err)
	}
	fakeGH(t, "FLAGS\n  -b, --body text", "", 0)
	if ok, err := (Exec{}).SupportsAttach(); ok || err != nil {
		t.Fatalf("old gh: %v %v", ok, err)
	}
	t.Setenv("PATH", t.TempDir())
	if _, err := (Exec{}).SupportsAttach(); err == nil {
		t.Fatal("gh missing should be an error")
	}
}

func TestFakeAttachAndDelete(t *testing.T) {
	f := NewFake()
	f.PRs[1] = &FakePR{PRInfo: PRInfo{Number: 1, State: "OPEN"}}
	body := filepath.Join(t.TempDir(), "body.md")
	os.WriteFile(body, []byte("hi ![a](./a.png)"), 0o644)
	files := []Attachment{{Path: "/e/a.png", Alt: "A"}}

	f.FailPartialAttach = true
	id, err := f.CreateCommentWithAttachments("o/r", 1, body, files)
	if err == nil || id == 0 {
		t.Fatalf("partial: %d, %v", id, err)
	}
	if len(f.AttachCalls) != 1 || f.AttachCalls[0].Body != "hi ![a](./a.png)" || f.AttachCalls[0].Files[0].Alt != "A" {
		t.Fatalf("calls: %+v", f.AttachCalls)
	}
	if err := f.DeleteComment("o/r", id); err != nil || len(f.IssueComments[1]) != 0 {
		t.Fatalf("delete: %v %v", err, f.IssueComments)
	}
	if err := f.DeleteComment("o/r", id); err != nil {
		t.Fatalf("delete missing should be nil: %v", err)
	}
	f.FailOn["CreateCommentWithAttachments"] = true
	if id, err := f.CreateCommentWithAttachments("o/r", 1, body, files); id != 0 || err == nil {
		t.Fatalf("total failure: %d %v", id, err)
	}
	if _, err := f.CreateCommentWithAttachments("o/r", 1, body, []Attachment{{Path: "/e/a#.png"}}); err == nil {
		t.Fatal("fake should validate like Exec")
	}
}
