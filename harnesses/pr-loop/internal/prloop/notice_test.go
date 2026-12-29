package prloop

import (
	"bytes"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestDevelopmentNotice(t *testing.T) {
	g := &grant{Target: pullTarget{"demo/project", 7}, From: sampleThread, Check: "PRIVATE_CHECK", PriorID: 8}
	s := State{Grant: g, Run: "run-123", Phase: "done", Head: strings.Repeat("a", 40), Review: "pass", CommentID: 9,
		CI: "pending", Sessions: Sessions{Reviews: 2, Fixes: 1}, Pushes: 1, Blockers: "PRIVATE_FINDING", Reason: "PRIVATE_ERROR", Updated: time.Unix(0, 0).UTC()}
	if s.developmentNotice("reviewing") != "" {
		t.Fatal("not opted in")
	}
	g.NotifyHome = t.TempDir()
	check := func(want ...string) {
		t.Helper()
		msg := s.developmentNotice("validating")
		for _, text := range want {
			if !strings.Contains(msg, text) {
				t.Fatal("missing", text, msg)
			}
		}
		if strings.Contains(msg, "PRIVATE") || strings.Contains(msg, g.From) || strings.Contains(msg, g.NotifyHome) {
			t.Fatal("private content in development message", msg)
		}
		if s.developmentNotice("validating") != "" {
			t.Fatal("repeated notice", msg)
		}
	}
	s.WriterPID = os.Getpid()
	s.Phase, s.Pending = "push-pending", strings.Repeat("b", 40)
	if s.developmentNotice("validating") != "" {
		t.Fatal("announced an in-flight write")
	}
	s.WriterPID = 0
	check("push-pending", "Do not repeat", s.Pending, "head="+s.Head, "pr-loop resume "+prURL)
	s.Head, s.Pending, s.Phase = s.Pending, "", "done"
	check("No tools", prURL+"#issuecomment-9", "demo/project#7 run-123 done at 1970-01-01T00:00:00Z", "head="+s.Head, "review=pass", "fixes=1", "confirmed pushes=1", "CI=pending")
	s.Phase, s.CommentID, s.CI = "blocked", g.PriorID, "PRIVATE_CI"
	check("blocked", "review=none", "CI=unknown", "Stopped during validating", "pr-loop status "+prURL)
}

func TestQueueFailureKeepsSavedOutcome(t *testing.T) {
	home := t.TempDir()
	dir := filepath.Join(home, "sessions", "2026", "01", "01")
	if err := os.MkdirAll(dir, 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "rollout-test-"+sampleThread+".jsonl"), []byte("{}"), 0600); err != nil {
		t.Fatal(err)
	}
	// Simulate a lost receipt after accepting a notification.
	script := `#!/bin/sh
set -eu
test "$PWD" = "$CODEX_HOME"
test -z "${GH_TOKEN-}${OPENAI_API_KEY-}${CODEX_THREAD_ID-}"
echo "$3" >> "$CODEX_HOME/attempts"
echo PRIVATE_ERROR >&2
exit 1
`
	if err := os.WriteFile(filepath.Join(home, "codex"), []byte(script), 0700); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", home)
	t.Setenv("CODEX_HOME", t.TempDir())
	for _, name := range []string{"GH_TOKEN", "OPENAI_API_KEY", "CODEX_THREAD_ID"} {
		t.Setenv(name, "PRIVATE")
	}
	g := &grant{Target: pullTarget{"demo/project", 7}, From: sampleThread, NotifyHome: home}
	var out bytes.Buffer
	r := run{pilot: &pilot{dir: t.TempDir()}, out: &out, state: State{Grant: g, Run: "run-7", Head: strings.Repeat("a", 40), Reason: "unconfirmed"}}
	for range 2 {
		if err := r.checkpoint("comment-pending"); err != nil {
			t.Fatal(err)
		}
		r.state = State{}
		if err := readJSON(filepath.Join(r.pilot.dir, "state.json"), &r.state); err != nil {
			t.Fatal(err)
		}
	}
	got, err := os.ReadFile(filepath.Join(home, "attempts"))
	if err != nil || string(got) != sampleThread+"\n" || r.state.Phase != "comment-pending" || r.state.Reason != "unconfirmed" ||
		strings.Count(out.String(), "development notification unconfirmed") != 1 || strings.Contains(out.String(), "PRIVATE") {
		t.Fatal(err, string(got), out.String())
	}
}
