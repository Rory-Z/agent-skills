package main

import (
	"bytes"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/Rory-Z/agent-skills/harnesses/pr-loop/internal/prloop"
)

// Run the actual entry point in a separate process so os.Exit skips defers.
func TestCLIChild(t *testing.T) {
	if os.Getenv("PR_LOOP_TEST_CHILD") == "1" {
		os.Args = append([]string{"pr-loop"}, os.Args[3:]...)
		main()
		os.Exit(0)
	}
}

func cli(t *testing.T, code int, args ...string) string {
	t.Helper()
	cmd := exec.Command(os.Args[0], append([]string{"-test.run=^TestCLIChild$", "--"}, args...)...)
	cmd.Env = append(os.Environ(), "PR_LOOP_TEST_CHILD=1")
	out, err := cmd.CombinedOutput()
	var exit *exec.ExitError
	if code == 0 && err != nil || code != 0 && (!errors.As(err, &exit) || exit.ExitCode() != code) {
		t.Fatalf("pr-loop %v: expected %d, got %v\n%s", args, code, err, out)
	}
	return string(out)
}

func TestCrashAfterPush(t *testing.T) {
	checkCrash(t, false, "push")
}

func TestCrashAfterComment(t *testing.T) {
	checkCrash(t, false, "comment")
}

func TestOldFixCommandCannotWidenScope(t *testing.T) {
	t.Setenv("XDG_CONFIG_HOME", t.TempDir())
	out := cli(t, 2, "run", "https://github.com/demo/project/pull/7", "--model", "test", "--allow", "only.go")
	if !strings.Contains(out, "flag provided but not defined: -allow") {
		t.Fatal(out)
	}
}

func checkCrash(t *testing.T, useCodex bool, operation string) {
	root := t.TempDir()
	t.Setenv("TMPDIR", root)
	// Count attempts, including a redundant push of an already-current ref.
	realGit, err := exec.LookPath("git")
	if err != nil {
		t.Fatal(err)
	}
	wrapper := filepath.Join(root, "git")
	if err := os.Symlink(realGit, wrapper+".real"); err != nil {
		t.Fatal(err)
	}
	script := "#!/bin/sh\n" +
		"for arg do\n  case \"$arg\" in commit|push) echo \"$arg\" >> \"$0.writes\";; esac\ndone\n" +
		"exec \"$0.real\" \"$@\"\n"
	if err := os.WriteFile(wrapper, []byte(script), 0700); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", root+":"+os.Getenv("PATH"))
	args := []string{"demo"}
	if useCodex {
		args = append(args, "--codex")
	}
	first, _, _ := strings.Cut(cli(t, 42, append(args, "crash-after-"+operation)...), "\n")
	dir := strings.TrimPrefix(first, "demo: ")
	before, err := prloop.Status(dir)
	if err != nil || before.Phase != operation+"-pending" {
		t.Fatalf("missing intent: %v %v", before, err)
	}
	intent := before.Pending
	wantHead := before.Pending
	if operation == "comment" {
		intent = before.PostOp
		if before.Pending != "" || before.PostDigest == "" || before.CommentID != 0 {
			t.Fatal(before)
		}
	} else if before.PostOp != "" || before.Pending == before.Head {
		t.Fatal(before)
	}
	if intent == "" || !strings.Contains(cli(t, 0, "status", dir), intent) {
		t.Fatal("missing pending operation in status")
	}
	cli(t, 0, "resume", dir)
	after, err := prloop.Status(dir)
	if err != nil || after.Run != before.Run || (operation == "push" && after.Head != wantHead) || after.Head == before.Head || after.PostOp != "" || after.PostDigest != "" || after.Pending != "" || after.Pushes != 1 ||
		after.Phase != "done" || after.Review != "pass" || after.CommentID != 102 || after.CI != "pending" {
		t.Fatalf("recovery failed: %v %v", after, err)
	}
	if useCodex {
		s := before.Sessions
		fixes := 1
		if operation == "comment" {
			fixes = 0
		}
		if before.Engine != "codex" || s.Development == "" || s.Fix == "" || s.Review == "" ||
			s.Development == s.Fix || s.Development == s.Review || s.Review == s.Fix ||
			s.Reviews != 1 || s.Fixes != fixes {
			t.Fatalf("unexpected pre-crash sessions: %+v", s)
		}
		s.Reviews++
		s.Fixes = 1
		if after.Engine != "codex" || after.Sessions != s {
			t.Fatalf("unexpected session or turn count, got %+v", after.Sessions)
		}
	}
	cli(t, 0, "resume", dir)
	if again, err := prloop.Status(dir); err != nil || again != after {
		t.Fatalf("repeated resume changed terminal state: %v %v", again, err)
	}
	// Two setup commits, one fix commit, one push across all processes.
	writes, err := os.ReadFile(wrapper + ".writes")
	if err != nil || !bytes.Equal(writes, []byte("commit\ncommit\ncommit\npush\n")) {
		t.Fatalf("unexpected Git writes: %q %v", writes, err)
	}
}
