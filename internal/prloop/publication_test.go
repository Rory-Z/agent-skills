package prloop

import (
	"errors"
	"io"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

func TestPushAdvertisedHead(t *testing.T) {
	for _, event := range []string{"unchanged", "deleted", "rewound", "advanced", "already present"} {
		t.Run(event, func(t *testing.T) {
			f := fixture(t.TempDir())
			if err := f.init(false); err != nil {
				t.Fatal(err)
			}
			parent := mustGit(t, f.remote(), "rev-parse", "topic")
			mustGit(t, f.work(), "commit", "--allow-empty", "-m", "fix: candidate")
			next := mustGit(t, f.work(), "rev-parse", "HEAD")
			if mustGit(t, f.remote(), "rev-parse", "topic") != parent {
				t.Fatal("unexpected starting head")
			}
			switch event {
			case "deleted":
				mustGit(t, f.remote(), "update-ref", "-d", "refs/heads/topic", parent)
			case "rewound":
				mustGit(t, f.remote(), "update-ref", "refs/heads/topic", parent+"^", parent)
			case "advanced":
				if err := f.advance("topic"); err != nil {
					t.Fatal(err)
				}
			case "already present":
				mustGit(t, f.work(), "push", f.remote(), next+":refs/heads/topic")
			}
			refs := func() string { return mustGit(t, f.remote(), "for-each-ref", "--format=%(refname) %(objectname)") }
			before := refs()
			err := f.push(parent, next)
			if event == "unchanged" {
				if err != nil || mustGit(t, f.remote(), "rev-parse", "topic") != next {
					t.Fatal(err)
				}
				return
			}
			if err == nil || refs() != before {
				t.Fatal("accepted an unexpected old head", err, refs())
			}
			if (event == "rewound" || event == "deleted") && !strings.Contains(err.Error(), "unexpected push update") {
				t.Fatal("missing hook check", err)
			}
		})
	}
}

func TestLostCommentResponse(t *testing.T) {
	f, state := play(t, "timeout-after-comment", "")
	comments, err := f.comments()
	if err != nil || len(comments) != 2 || state.Phase != "done" || state.PostOp != "" || state.Pushes != 1 ||
		comments[0].verdict(mustGit(t, f.remote(), "rev-parse", "topic^")) != "changes-requested" ||
		comments[1].verdict(state.Head) != "pass" {
		t.Fatal(state, comments, err)
	}
}

func TestReconcileReview(t *testing.T) {
	f := fixture(t.TempDir())
	if err := f.init(false); err != nil {
		t.Fatal(err)
	}
	head := mustGit(t, f.remote(), "rev-parse", "topic")
	prior := comment{101, reviewer, "old\n" + marker(head, "blocked")}
	if err := saveJSON(string(f), "comments.json", []comment{prior}); err != nil {
		t.Fatal(err)
	}
	r := run{fixture: f, out: io.Discard}
	s, err := r.observeRemote()
	if err != nil {
		t.Fatal(err)
	}
	var pending State
	r.inject = func(point string) error {
		if point != "after-comment" {
			t.Fatal(point)
		}
		if err := readJSON(filepath.Join(string(f), "state.json"), &pending); err != nil || pending.Phase != "comment-pending" || pending.CommentID != prior.ID ||
			pending.PostOp == "" || pending.PostDigest == "" {
			t.Fatal(pending, err)
		}
		return nil
	}
	s, err = r.publishReview(s, "changes-requested", finding)
	if err != nil || s.result.ID != 102 || r.state.PostOp != "" {
		t.Fatal(s, err)
	}
	own := s.result
	if !strings.HasSuffix(own.Body, "\n"+marker(head, "changes-requested")) || !strings.Contains(own.Body, postTag(pending.PostOp)) {
		t.Fatal("broken marker", own)
	}
	if s.forFix().result.Body != strings.Replace(own.Body, postTag(pending.PostOp)+"\n", "", 1) || s.result != own {
		t.Fatal("operation ID reached the fix or changed the published review")
	}
	other := comment{103, reviewer, marker(head, "pass") + "\r\n"}
	earlier := comment{100, reviewer, marker(head, "pass")}
	for _, tc := range []struct {
		name     string
		comments []comment
		response int
		ok       bool
	}{
		{"exact", []comment{own, prior}, 0, true},
		{"older result", []comment{own, prior, earlier}, own.ID, true},
		{"untrusted copy", []comment{own, prior, {103, "someone", own.Body}}, 0, true},
		{"wrong response", []comment{own, prior}, 103, false},
		{"marker removed", []comment{prior, {own.ID, reviewer, "edited"}}, own.ID, false},
		{"wrong author", []comment{prior, {102, "someone", own.Body}}, 0, false},
		{"missing", []comment{prior}, 0, false},
		{"same text different op", []comment{prior, {102, reviewer, strings.Replace(own.Body, pending.PostOp, "other", 1)}}, 0, false},
		{"edited", []comment{prior, {102, reviewer, "edit\n" + own.Body}}, 0, false},
		{"duplicate", []comment{prior, own, {103, reviewer, own.Body}}, 0, false},
		{"duplicate ID", []comment{prior, own, own}, 0, false},
		{"superseded", []comment{other, prior, own}, 0, false},
		{"prior deleted", []comment{own}, 0, false},
		{"prior edited", []comment{{101, reviewer, "edit\n" + prior.Body}, own}, 0, false},
		{"crossing result", []comment{prior, {102, reviewer, other.Body}, {103, reviewer, own.Body}}, 0, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if err := saveJSON(string(f), "comments.json", tc.comments); err != nil {
				t.Fatal(err)
			}
			pending.PostID = tc.response
			r.state = pending
			got, err := r.confirmReview()
			if (err == nil) != tc.ok || tc.ok && (got.result != own || r.state.PostOp != "" || r.state.CommentID != own.ID) ||
				!tc.ok && r.state != pending {
				t.Fatal(err, r.state, got)
			}
			var after []comment
			if err := readJSON(filepath.Join(string(f), "comments.json"), &after); err != nil || !slices.Equal(tc.comments, after) {
				t.Fatal("reconciliation wrote a comment", after, err)
			}
		})
	}
}

func TestResumeChecksAgainWithoutResending(t *testing.T) {
	for _, op := range []string{"comment", "push"} {
		t.Run(op, func(t *testing.T) {
			dir, err := os.MkdirTemp(t.TempDir(), "pr-loop-demo-")
			if err != nil {
				t.Fatal(err)
			}
			r := run{fixture: fixture(dir), out: io.Discard, state: State{Run: filepath.Base(dir), Engine: "fixture"}}
			if err := r.init(false); err != nil {
				t.Fatal(err)
			}
			path := filepath.Join(dir, "comments.json")
			r.inject = func(point string) error {
				if point == "after-"+op {
					return os.Rename(path, path+".saved")
				}
				return nil
			}
			if err := r.execute(false); !errors.Is(err, errUnconfirmed) || r.state.Phase != op+"-pending" {
				t.Fatal(r.state, err)
			}
			if op == "comment" && r.state.PostID != 101 {
				t.Fatal("lost receipt after failed read", r.state)
			}
			// Simulate a stale read following an unavailable service.
			if op == "comment" {
				err = saveJSON(dir, "comments.json", []comment{})
			} else {
				err = os.Rename(path+".saved", path)
				mustGit(t, r.remote(), "update-ref", "refs/heads/topic", r.state.Head, r.state.Pending)
			}
			if err != nil {
				t.Fatal(err)
			}
			for i := 0; i < 2; i++ {
				if err := Resume(dir, io.Discard); !errors.Is(err, errUnconfirmed) {
					t.Fatal(err)
				}
				comments, err := r.comments()
				if err != nil || op == "comment" && len(comments) != 0 || op == "push" && len(comments) != 1 ||
					mustGit(t, r.remote(), "rev-parse", "topic") != r.state.Head {
					t.Fatal("repeated a write", err, comments)
				}
			}
			if op == "comment" {
				if err := os.Rename(path+".saved", path); err != nil {
					t.Fatal(err)
				}
			} else {
				mustGit(t, r.remote(), "update-ref", "refs/heads/topic", r.state.Pending, r.state.Head)
			}
			if err := Resume(dir, io.Discard); err != nil {
				t.Fatal(err)
			}
			done, err := Status(dir)
			if err != nil || done.Phase != "done" || done.Reason != "" || done.CommentID != 102 || done.Pushes != 1 {
				t.Fatal(done, err)
			}
		})
	}
}
