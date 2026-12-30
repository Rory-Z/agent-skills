package prloop

import (
	"bytes"
	"encoding/base64"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"
)

func TestPreviewAndLocalStatus(t *testing.T) {
	t.Setenv("XDG_STATE_HOME", t.TempDir())
	f := testService(t)
	p := &pilot{api: f.api, rules: "review checks"}
	o := pilotOptions()
	var out bytes.Buffer
	if err := p.start(o, "", &out); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(out.String(), "across the repository") || strings.Contains(out.String(), `"Allow"`) {
		t.Fatal("preview must disclose repository-wide fixes", out.String())
	}
	if !strings.Contains(out.String(), "Maximum 2 pushes. No token limit.") {
		t.Fatal("preview must disclose push and token policies", out.String())
	}
	_, digest, ok := strings.Cut(out.String(), "--publish ")
	g, err := f.api.plan(o, p.rules)
	if err != nil || !ok || strings.TrimSpace(digest) != g.approval() || f.posts != 0 {
		t.Fatal(err, out.String())
	}
	changed := o
	changed.NotifyDev = true
	t.Setenv("CODEX_HOME", t.TempDir())
	if err := p.start(changed, g.approval(), io.Discard); err == nil || !strings.Contains(err.Error(), "approval does not match") {
		t.Fatal("added notification without approval", err)
	}
	out.Reset()
	if err := p.start(changed, "", &out); err != nil || !strings.Contains(out.String(), "codex queue") ||
		!strings.Contains(out.String(), "additional tokens") || !strings.Contains(out.String(), os.Getenv("CODEX_HOME")) {
		t.Fatal(err, out.String())
	}
	_, notificationDigest, _ := strings.Cut(out.String(), "--publish ")
	t.Setenv("CODEX_HOME", t.TempDir())
	if err := p.start(changed, strings.TrimSpace(notificationDigest), io.Discard); err == nil || !strings.Contains(err.Error(), "approval does not match") {
		t.Fatal("redirected the notification without approval", err)
	}
	changed = o
	changed.Effort = "high"
	if err := p.start(changed, g.approval(), io.Discard); err == nil || !strings.Contains(err.Error(), "approval does not match") || f.posts != 0 {
		t.Fatal("changed effort kept its approval", err)
	}
	o.Check = "different check"
	if err := p.start(o, g.approval(), io.Discard); err == nil {
		t.Fatal("changed scope kept its approval")
	}
	dir, err := g.stateDir()
	if err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(dir); !os.IsNotExist(err) {
		t.Fatal("preview or invalid approval created state")
	}
	if err := os.MkdirAll(filepath.Join(dir, "run-one"), 0700); err != nil {
		t.Fatal(err)
	}
	writer, err := lock(dir)
	if err != nil {
		t.Fatal(err)
	}
	defer writer.Close()
	if err := p.start(pilotOptions(), g.approval(), io.Discard); err == nil || !strings.Contains(err.Error(), "cannot lock") {
		t.Fatal("second writer was not refused", err)
	}
	start, err := writerStart(os.Getpid())
	if err != nil {
		t.Fatal(err)
	}
	s := State{Engine: "github", Grant: g, Approval: g.approval(), Run: "run-one", WriterPID: os.Getpid(), WriterStart: start, Updated: time.Now(), Phase: "reviewing"}
	for _, want := range []string{"running", "no-progress-for-5m", "stopped"} {
		if want == "no-progress-for-5m" {
			s.Updated = time.Now().Add(-6 * time.Minute)
		} else if want == "stopped" {
			s.WriterStart = "reused"
		}
		if err := saveJSON(dir, "state.json", s); err != nil {
			t.Fatal(err)
		}
		out.Reset()
		if err := ShowStatus(o.URL, false, &out); err != nil || !strings.Contains(out.String(), "writer="+want) ||
			strings.Contains(out.String(), g.Check) || strings.Contains(out.String(), g.From) {
			t.Fatal(err, out.String())
		}
		if s.canArchive() != (want == "stopped") {
			t.Fatal("incorrect decision about replacing run", want)
		}
	}
}

func TestBlockedRunGuidance(t *testing.T) {
	t.Setenv("XDG_STATE_HOME", t.TempDir())
	g, err := testService(t).api.plan(pilotOptions(), "rules")
	if err != nil {
		t.Fatal(err)
	}
	dir, err := g.stateDir()
	if err != nil {
		t.Fatal(err)
	}
	work := filepath.Join(dir, "run-one", "work")
	if err := os.MkdirAll(work, 0700); err != nil {
		t.Fatal(err)
	}
	s := State{Engine: "github", Grant: g, Approval: g.approval(), Run: "run-one", Phase: "blocked", Head: g.Head,
		Review: "changes-requested", CommentID: 1, Blockers: "timeout-seconds.txt:1 Waiting disabled.", Pushes: maxPushes,
		Reason: "fix budget exhausted after 2 confirmed pushes"}
	if err := saveJSON(dir, "state.json", s); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", "")
	var out bytes.Buffer
	if err := ShowStatus(prURL, true, &out); err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{s.Reason, s.Blockers, work, "#issuecomment-1", "pr-loop run " + prURL, "--effort low", "--check"} {
		if !strings.Contains(out.String(), want) {
			t.Fatal("missing", want, out.String())
		}
	}
	if strings.Contains(out.String(), "--publish") || strings.Contains(out.String(), s.Approval) || strings.Contains(out.String(), "--allow") {
		t.Fatal("unexpected advice or authorization", out.String())
	}
	if err := ResumePR(prURL, io.Discard); err == nil || !strings.Contains(err.Error(), "pr-loop status "+prURL) {
		t.Fatal(err)
	}
	out.Reset()
	if err := ShowStatus("", false, &out); err != nil || !strings.Contains(out.String(), "pr-loop status "+prURL) ||
		strings.Contains(out.String(), g.From) || strings.Contains(out.String(), g.Check) || strings.Contains(out.String(), "Waiting disabled") {
		t.Fatal(err, out.String())
	}
	// A rejected publication still points at the result that preceded this run.
	g.PriorID = s.CommentID
	s.Review = "pass"
	out.Reset()
	s.blockedHelp(work, &out)
	if strings.Contains(out.String(), s.Blockers) || !strings.Contains(out.String(), "predates this run") ||
		!strings.Contains(s.String(), "review=none  prior=pass (#1)") || !strings.Contains(s.String(), "#issuecomment-1") {
		t.Fatal("prior review shown as the result of this run", s.String(), out.String())
	}
	r := run{state: s}
	r.observed(snapshot{head: g.Identity.Base})
	if r.state.Blockers != "" {
		t.Fatal("stale findings on the new head")
	}
	r.state.Pending = g.Head
	out.Reset()
	r.state.blockedHelp(work, &out)
	if strings.Contains(out.String(), "pr-loop run") || strings.Contains(out.String(), s.Blockers) || !strings.Contains(out.String(), "outstanding write") {
		t.Fatal(out.String())
	}
}

func TestPreviewCommand(t *testing.T) {
	o := pilotOptions()
	o.NotifyDev = true
	o.Check = `grep -q 'timeout: 30' "$file" && echo $(printf changed)`
	o.Trusted, o.Evidence, o.Effort = []string{"second"}, renderArtifact, "high"
	g, err := testService(t).api.plan(o, "rules")
	if err != nil {
		t.Fatal(err)
	}
	// Capture the shell arguments without running pr-loop or the check.
	got, err := exec.Command("/bin/sh", "-c", `set -- `+g.previewCommand()+`; printf '%s\n' "$@"`).Output()
	want := []string{"pr-loop", "run", prURL, "--from", o.From, "--notify-dev", "--model", o.Model, "--effort", "high", "--spec", o.Spec,
		"--check", o.Check, "--evidence", renderArtifact, "--trusted-reviewer", "second"}
	if err != nil || !slices.Equal(strings.Split(strings.TrimSpace(string(got)), "\n"), want) {
		t.Fatal(err, string(got))
	}
}

func TestFileSpecificApprovalIsReadOnly(t *testing.T) {
	t.Setenv("XDG_STATE_HOME", t.TempDir())
	f := testService(t)
	p := pilot{api: f.api, rules: "rules"}
	o := pilotOptions()
	g, err := f.api.plan(o, p.rules)
	if err != nil {
		t.Fatal(err)
	}
	g.LegacyAllow = []byte(`["timeout-seconds.txt"]`)
	s := State{Engine: "github", Run: "run-old", Grant: g, Approval: g.approval(), Phase: "blocked", Head: g.Head}
	if err := p.start(o, s.Approval, io.Discard); err == nil || !strings.Contains(err.Error(), "approval does not match") {
		t.Fatal("file-specific approval authorized broader changes", err)
	}
	dir, err := g.stateDir()
	if err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(dir, 0700); err != nil {
		t.Fatal(err)
	}
	if err := saveJSON(dir, "state.json", s); err != nil {
		t.Fatal(err)
	}
	var out bytes.Buffer
	if err := ShowStatus(prURL, false, &out); err != nil || !strings.Contains(out.String(), "run-old") ||
		strings.Contains(out.String(), "--allow") || !strings.Contains(out.String(), "repository-wide") {
		t.Fatal(err, out.String())
	}
	s.Phase = "commit-pending"
	if err := saveJSON(dir, "state.json", s); err != nil {
		t.Fatal(err)
	}
	if err := ResumePR(prURL, io.Discard); err == nil || !strings.Contains(err.Error(), "original binary") {
		t.Fatal("resumed a legacy write", err)
	}
}

func TestRexStatus(t *testing.T) {
	s := State{Grant: &grant{Target: pullTarget{"demo/project", 7}}, CI: "pending", Reason: "\x1b]9;private\a", WriterPID: 42}
	for phase, want := range map[string]string{"reviewing": "working", "blocked": "error", "push-pending": "error", "done": "done"} {
		s.Phase, s.WriterPID = phase, 0
		if phase == "reviewing" {
			s.WriterPID = 42
		}
		report := s.rexStatus()
		before, encoded, ok := strings.Cut(report, ":msg=")
		body, err := base64.StdEncoding.DecodeString(strings.TrimSuffix(encoded, "\x1b\\"))
		if !ok || before != "\x1b]7501;state="+want+":app=pr-loop" || err != nil || !bytes.HasPrefix(body, []byte("PR #7")) || bytes.Contains(body, []byte("private")) ||
			phase == "done" && !bytes.Contains(body, []byte("CI pending")) {
			t.Fatalf("%s: %q %q", phase, report, body)
		}
	}
	s.Phase, s.Review = "done", "changes-requested"
	if !strings.Contains(s.rexStatus(), base64.StdEncoding.EncodeToString([]byte("PR #7 · changes requested, CI pending"))) {
		t.Fatal("Rex must distinguish a completed review from a pass")
	}
}
