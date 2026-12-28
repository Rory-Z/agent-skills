package prloop

import (
	"bytes"
	"encoding/base64"
	"io"
	"os"
	"path/filepath"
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
	_, digest, ok := strings.Cut(out.String(), "--publish ")
	g, err := f.api.plan(o, p.rules)
	if err != nil || !ok || strings.TrimSpace(digest) != g.approval() || f.posts != 0 {
		t.Fatal(err, out.String())
	}
	changed := o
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
