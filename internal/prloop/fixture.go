package prloop

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
)

// The mock service owns the comments independently of state.json. The bare
// repository is the source of truth for both refs, even after process death.
type comment struct {
	ID           int
	Author, Body string
}

type snapshot struct {
	base, head string
	result     comment
}

const reviewer = "demo-reviewer"

func marker(head, verdict string) string {
	return fmt.Sprintf("<!-- pr-review-loop:v1 head=%s verdict=%s -->", head, verdict)
}

func (c comment) verdict(head string) string {
	if c.Author != "" {
		body := strings.TrimRight(c.Body, "\r\n")
		last := body[strings.LastIndexByte(body, '\n')+1:]
		for _, v := range []string{"changes-requested", "blocked", "pass"} {
			if last == marker(head, v) {
				return v
			}
		}
	}
	return ""
}

func (f fixture) comments() ([]comment, error) {
	var comments []comment
	if err := readJSON(filepath.Join(string(f), "comments.json"), &comments); err != nil {
		return nil, err
	}
	if comments == nil {
		return nil, errors.New("missing comments array")
	}
	seen := make(map[int]bool, len(comments))
	for _, c := range comments {
		if c.ID <= 0 || seen[c.ID] {
			return nil, errors.New("invalid or duplicate comment ID")
		}
		seen[c.ID] = true
	}
	return comments, nil
}

func effective(comments []comment, head string, except int) comment {
	var latest comment
	for _, c := range comments {
		if c.ID != except && c.ID > latest.ID && c.verdict(head) != "" {
			latest = c
		}
	}
	return latest
}

func (f fixture) readRemote() (snapshot, []comment, error) {
	refs, err := git(f.remote(), "rev-parse", "refs/heads/main", "refs/heads/topic")
	if err != nil {
		return snapshot{}, nil, err
	}
	base, head, ok := strings.Cut(refs, "\n")
	if !ok || head == "" {
		return snapshot{}, nil, errors.New("missing demo refs")
	}
	comments, err := f.comments()
	if err != nil {
		return snapshot{}, nil, err
	}
	comments = slices.DeleteFunc(comments, func(c comment) bool { return c.Author != reviewer })
	return snapshot{base: base, head: head, result: effective(comments, head, 0)}, comments, nil
}

func (f fixture) observe() (snapshot, error) {
	s, _, err := f.readRemote()
	return s, err
}

func (f fixture) post(body string) (comment, error) {
	comments, err := f.comments()
	if err != nil {
		return comment{}, err
	}
	id := 100
	for _, c := range comments {
		id = max(id, c.ID)
	}
	c := comment{id + 1, reviewer, body}
	return c, saveJSON(string(f), "comments.json", append(comments, c))
}

const (
	setting = "timeout-seconds.txt"
	finding = "timeout-seconds.txt:1 sets the timeout to 0 seconds. The spec requires 30 seconds."
)

// This deterministic reviewer sees only the entire remote diff. Only the two
// fixture changes are understood. Unknown or incomplete input cannot pass.
func review(diff string) (verdict, body string) {
	if strings.HasPrefix(diff, "diff --git a/"+setting+" b/"+setting+"\n") &&
		strings.Count(diff, "\ndiff --git ") == 0 {
		switch {
		case strings.HasSuffix(diff, "\n@@ -1 +1 @@\n-10\n+0"):
			return "changes-requested", "## Blocking findings\n\n### Spec\n" + finding
		case strings.HasSuffix(diff, "\n@@ -1 +1 @@\n-10\n+30"):
			return "pass", "LGTM\n\n## Blocking findings\n\nNone."
		}
	}
	return "blocked", "## Review blocker\n\nUnexpected demo diff."
}

// The fixture worker simulates direct edits, including one out-of-scope case.
func (f fixture) mockFix(extraFile bool) error {
	if err := os.WriteFile(filepath.Join(f.work(), setting), []byte("30\n"), 0644); err != nil {
		return err
	}
	if extraFile {
		return os.WriteFile(filepath.Join(f.work(), "README.md"), []byte("unrelated\n"), 0644)
	}
	return f.validate()
}

func (f fixture) validate() error {
	path := filepath.Join(f.work(), setting)
	info, err := os.Lstat(path)
	if err != nil {
		return err
	}
	if !info.Mode().IsRegular() || info.Mode().Perm()&0111 != 0 {
		return errors.New("unexpected timeout file type or mode")
	}
	value, err := os.ReadFile(path)
	if err != nil {
		return err
	}
	if string(value) != "30\n" {
		return errors.New("timeout regression check failed: expected 30 seconds")
	}
	return nil
}
