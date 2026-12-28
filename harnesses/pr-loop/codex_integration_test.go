//go:build codex_integration

package main

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/Rory-Z/agent-skills/harnesses/pr-loop/internal/prloop"
)

func TestCodexCrashAfterPush(t *testing.T) {
	checkCrash(t, true, "push")
}

func TestCodexCrashAfterComment(t *testing.T) {
	checkCrash(t, true, "comment")
}

func TestCodexMissingHistoryStopsResume(t *testing.T) {
	t.Setenv("TMPDIR", t.TempDir())
	first, _, _ := strings.Cut(cli(t, 42, "demo", "--codex", "crash-after-push"), "\n")
	dir := strings.TrimPrefix(first, "demo: ")
	if err := os.Rename(filepath.Join(dir, "codex"), filepath.Join(dir, "saved-home")); err != nil {
		t.Fatal(err)
	}
	cli(t, 1, "resume", dir)
	s, err := prloop.Status(dir)
	if err != nil || s.Phase != "blocked" || !strings.Contains(s.Reason, "missing isolated Codex home") || s.Sessions.Reviews != 1 {
		t.Fatalf("unexpected fallback: %v %v", s, err)
	}
}
