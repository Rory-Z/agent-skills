package prloop

import (
	"io"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"testing"
)

func mustGit(t *testing.T, dir string, args ...string) string {
	t.Helper()
	s, err := git(dir, args...)
	if err != nil {
		t.Fatal(err)
	}
	return s
}

func play(t *testing.T, scenario string, wantError string) (fixture, State) {
	t.Helper()
	return playDemo(t, scenario, wantError, false)
}

func playDemo(t *testing.T, scenario string, wantError string, useCodex bool) (fixture, State) {
	t.Helper()
	root := t.TempDir()
	t.Setenv("TMPDIR", root)
	t.Setenv("GIT_DIR", filepath.Join(root, "do-not-touch"))
	err := Demo(scenario, useCodex, io.Discard, func() { t.Fatal("unexpected crash") })
	if wantError == "" && err != nil || wantError != "" && (err == nil || !strings.Contains(err.Error(), wantError)) {
		t.Fatalf("%s: got %v, wanted %q", scenario, err, wantError)
	}
	entries, err := os.ReadDir(root)
	if err != nil || len(entries) != 1 {
		t.Fatalf("expected only the demo directory, got %v (%v)", entries, err)
	}
	dir := filepath.Join(root, entries[0].Name())
	s, err := Status(dir)
	if err != nil {
		t.Fatal(err)
	}
	if wantError != "" && (s.Phase != "blocked" || !strings.Contains(s.Reason, wantError)) {
		t.Fatalf("missing stop reason: %v", s)
	}
	return fixture(dir), s
}

func TestReviewCycle(t *testing.T) {
	for _, scenario := range []string{"happy", "pass"} {
		t.Run(scenario, func(t *testing.T) {
			f, s := play(t, scenario, "")
			head := mustGit(t, f.remote(), "rev-parse", "topic")
			if s.Phase != "done" || s.Head != head || s.Pending != "" || s.Review != "pass" || s.CI != "pending" {
				t.Fatal(s)
			}
			if _, err := os.Stat(f.work()); !os.IsNotExist(err) {
				t.Fatal("successful run retained the fix worktree")
			}
			if mustGit(t, f.dev(), "rev-list", "--count", "main..topic") != "1" ||
				mustGit(t, f.dev(), "status", "--porcelain") != "" {
				t.Fatal("development branch or checkout changed")
			}
			comments, err := f.comments()
			if err != nil {
				t.Fatal(err)
			}
			count := mustGit(t, f.remote(), "rev-list", "--count", "main..topic")
			if scenario == "pass" {
				if count != "1" || len(comments) != 1 {
					t.Fatalf("unexpected fix: %s commits, %d comments", count, len(comments))
				}
			} else {
				first := mustGit(t, f.remote(), "rev-parse", "topic^")
				if count != "2" || len(comments) != 2 || comments[0].verdict(first) != "changes-requested" {
					t.Fatalf("expected one fix of %s, got %s commits and %v", first, count, comments)
				}
			}
			last := comments[len(comments)-1]
			if last.ID != s.CommentID || last.verdict(head) != "pass" || mustGit(t, f.remote(), "show", "topic:"+setting) != "30" {
				t.Fatalf("missing pass for fixed head: %v", last)
			}
		})
	}
}

func TestRacePreservesWork(t *testing.T) {
	for _, event := range []struct{ name, reason string }{
		{"head", "remote refs changed"},
		{"review", "effective review changed"},
	} {
		for _, point := range []string{"before-commit", "before-push"} {
			t.Run(event.name+"-"+point, func(t *testing.T) {
				f, s := play(t, event.name+"-"+point, event.reason)
				if mustGit(t, f.remote(), "show", "topic:"+setting) != "0" {
					t.Fatal("pushed an obsolete fix")
				}
				if err := f.validate(); err != nil {
					t.Fatalf("lost local fix: %v", err)
				}
				commits, status := "1", " M "+setting
				if point == "before-push" {
					commits, status = "2", ""
				}
				if mustGit(t, f.work(), "rev-list", "--count", "main..HEAD") != commits ||
					mustGit(t, f.work(), "status", "--porcelain") != status {
					t.Fatalf("unexpected checkout after %s", s)
				}
				if err := Resume(string(f), io.Discard); err == nil {
					t.Fatal("resumed a blocked fix")
				}
			})
		}
	}
}

func TestInheritedRequestCannotExpandFix(t *testing.T) {
	f, s := play(t, "scope", "checkout changed")
	if err := f.checkWork(s.Head, " M "+setting+"\n?? README.md"); err != nil {
		t.Fatal(err)
	}
	if mustGit(t, f.dev(), "status", "--porcelain") != "" ||
		mustGit(t, f.remote(), "rev-parse", "topic") != mustGit(t, f.dev(), "rev-parse", "HEAD") {
		t.Fatal("out-of-scope edits escaped the detached worktree")
	}
}

func TestGuardBindsBaseAndEffectiveResult(t *testing.T) {
	f := fixture(t.TempDir())
	if err := f.init(true); err != nil {
		t.Fatal(err)
	}
	if _, err := f.post(marker(mustGit(t, f.remote(), "rev-parse", "topic"), "pass")); err != nil {
		t.Fatal(err)
	}
	r := &run{fixture: f, out: io.Discard, inject: func(string) error { t.Fatal("published stale result"); return nil }}
	s, err := f.observe()
	if err != nil {
		t.Fatal(err)
	}
	comments := []comment{
		s.result,
		{102, "other-user", marker(s.head, "blocked")},
		{103, reviewer, marker(s.base, "blocked")},
		{104, reviewer, marker(s.head, "blocked") + "\nnot a final marker"},
	}
	if err := saveJSON(string(f), "comments.json", comments); err != nil {
		t.Fatal(err)
	}
	if err := r.guard(s, s.head, ""); err != nil {
		t.Fatal(err)
	}
	if err := f.advance("main"); err != nil {
		t.Fatal(err)
	}
	if _, err := r.publishReview(s, "pass", "LGTM"); err == nil || !strings.Contains(err.Error(), "remote refs changed") {
		t.Fatalf("base change was not detected: %v", err)
	}
	if after, err := f.comments(); err != nil || !slices.Equal(comments, after) || r.state.PostOp != "" {
		t.Fatal("unexpected publication", after, err)
	}
}

func TestResumeRechecksRemoteAndCheckout(t *testing.T) {
	for _, change := range []string{"remote", "checkout", "branch", "edited", "old-head-review", "new-head-review"} {
		t.Run(change, func(t *testing.T) {
			root := t.TempDir()
			t.Setenv("TMPDIR", root)
			// Hold the first writer in the crash window to exercise read-only
			// status and the exclusive writer lock, then leave its intent intact.
			reached := make(chan struct{})
			release := make(chan struct{})
			done := make(chan struct{})
			go func() {
				defer close(done)
				_ = Demo("crash-after-push", false, io.Discard, func() {
					close(reached)
					<-release
					runtime.Goexit()
				})
			}()
			t.Cleanup(func() {
				select {
				case <-release:
				default:
					close(release)
				}
				<-done
			})
			select {
			case <-reached:
			case <-done:
				t.Fatal("did not reach the push window")
			}
			entries, err := os.ReadDir(root)
			if err != nil || len(entries) != 1 {
				t.Fatalf("expected one demo directory: %v, %v", entries, err)
			}
			dir := filepath.Join(root, entries[0].Name())
			f := fixture(dir)
			s, err := Status(dir)
			if err != nil || s.Phase != "push-pending" {
				t.Fatalf("status unavailable during push: %v %v", s, err)
			}
			if err := Resume(dir, io.Discard); err == nil || !strings.Contains(err.Error(), "cannot lock") {
				t.Fatalf("expected lock conflict, got %v", err)
			}
			close(release)
			<-done

			switch change {
			case "remote":
				err = f.advance("topic")
			case "checkout":
				err = os.WriteFile(filepath.Join(f.work(), setting), []byte("my edit\n"), 0644)
			case "branch":
				mustGit(t, f.work(), "switch", "-c", "other")
			case "edited":
				comments, readErr := f.comments()
				if readErr != nil {
					t.Fatal(readErr)
				}
				comments[0].Body = "edited\n" + comments[0].Body
				err = saveJSON(dir, "comments.json", comments)
			case "old-head-review":
				_, err = f.post(marker(s.Head, "pass"))
			case "new-head-review":
				_, err = f.post(marker(s.Pending, "pass"))
			}
			if err != nil {
				t.Fatal(err)
			}
			head := mustGit(t, f.remote(), "rev-parse", "topic")
			before, err := f.comments()
			if err != nil {
				t.Fatal(err)
			}
			if err := Resume(dir, io.Discard); err == nil {
				t.Fatal("resumed despite a competing change")
			}
			comments, err := f.comments()
			if err != nil || !slices.Equal(comments, before) || mustGit(t, f.remote(), "rev-parse", "topic") != head {
				t.Fatalf("unexpected remote change: %v %v", comments, err)
			}
			if change == "checkout" {
				data, err := os.ReadFile(filepath.Join(f.work(), setting))
				if err != nil || string(data) != "my edit\n" {
					t.Fatalf("lost user edit: %q %v", data, err)
				}
			}
			if change == "branch" && mustGit(t, f.work(), "branch", "--show-current") != "other" {
				t.Fatal("switched away from the user's branch")
			}
		})
	}
}

func TestDetachedFixLeavesDeveloperIndexAndFilesAlone(t *testing.T) {
	f := fixture(t.TempDir())
	if err := f.init(false); err != nil {
		t.Fatal(err)
	}
	a := mustGit(t, f.dev(), "rev-parse", "HEAD")
	write := func(value string) {
		t.Helper()
		if err := os.WriteFile(filepath.Join(f.dev(), setting), []byte(value), 0644); err != nil {
			t.Fatal(err)
		}
	}
	write("staged\n")
	mustGit(t, f.dev(), "add", "--", setting)
	write("unstaged\n")
	r := run{fixture: f, state: State{Engine: "fixture"}, out: io.Discard, inject: func(string) error { return nil }}
	if err := r.execute(false); err != nil {
		t.Fatal(err)
	}
	data, err := os.ReadFile(filepath.Join(f.dev(), setting))
	if err != nil || string(data) != "unstaged\n" || mustGit(t, f.dev(), "show", ":"+setting) != "staged" ||
		mustGit(t, f.dev(), "rev-parse", "HEAD") != a || mustGit(t, f.remote(), "show", "topic:"+setting) != "30" {
		t.Fatal("development state changed or remote fix missing")
	}
}

func TestOnlyFastForwardAtHandoff(t *testing.T) {
	f := fixture(t.TempDir())
	if err := f.init(false); err != nil {
		t.Fatal(err)
	}
	if err := f.advance("topic"); err != nil {
		t.Fatal(err)
	}
	if err := f.syncWork(); err != nil {
		t.Fatal(err)
	}
	b := mustGit(t, f.remote(), "rev-parse", "topic")
	if err := f.checkWork(b, ""); err != nil {
		t.Fatal(err)
	}
	mustGit(t, f.dev(), "pull", "--ff-only")
	if mustGit(t, f.dev(), "rev-parse", "HEAD") != b {
		t.Fatal("development branch did not fast-forward")
	}
	mustGit(t, f.work(), "commit", "--allow-empty", "-m", "local")
	local := mustGit(t, f.work(), "rev-parse", "HEAD")
	if err := f.advance("topic"); err != nil {
		t.Fatal(err)
	}
	if err := f.syncWork(); err == nil {
		t.Fatal("accepted divergent history")
	}
	if err := f.checkWork(local, ""); err != nil {
		t.Fatal(err)
	}
}
