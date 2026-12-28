package prloop

import (
	"errors"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

type failedCandidate struct {
	*run
	notes []string
}

func (c *failedCandidate) runFix(_ snapshot, feedback string) error {
	c.notes = append(c.notes, feedback)
	return os.WriteFile(filepath.Join(c.work(), page), []byte("package page\n// incorrect\n"), 0644)
}

func TestCorrectionGuards(t *testing.T) {
	for _, tc := range []struct {
		name, reason string
		calls        int
	}{
		{"repeated regression", "check failed", 2},
		{"test infrastructure", "sandbox unavailable", 1},
		{"head moved", "remote refs changed", 1},
		{"review superseded", "effective review changed", 1},
		{"candidate replaced", "candidate changed after validation", 1},
		{"unexpected file", "checkout changed", 1},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f := fixture(t.TempDir())
			if err := f.initPage(false); err != nil {
				t.Fatal(err)
			}
			head := mustGit(t, f.remote(), "rev-parse", "topic")
			if _, err := f.post(marker(head, "changes-requested")); err != nil {
				t.Fatal(err)
			}
			s, err := f.observe()
			if err != nil {
				t.Fatal(err)
			}
			r := &run{fixture: f, live: &experiment{experimentCase: pagination}, out: io.Discard, inject: func(string) error { t.Fatal("attempted commit"); return nil }}
			r.live.verify = func(_ *run, dir string, wantPass bool) error {
				if !wantPass || filepath.Dir(dir) != string(f) {
					t.Fatal("invalid validation boundary")
				}
				switch tc.name {
				case "test infrastructure":
					return errors.New("sandbox unavailable")
				case "head moved":
					if err := f.advance("topic"); err != nil {
						t.Fatal(err)
					}
				case "review superseded":
					if _, err := f.post(marker(head, "pass")); err != nil {
						t.Fatal(err)
					}
				case "candidate replaced", "unexpected file":
					name := page
					if tc.name == "unexpected file" {
						name = "extra"
					}
					if err := os.WriteFile(filepath.Join(f.work(), name), []byte("external edit\n"), 0644); err != nil {
						t.Fatal(err)
					}
				}
				return &regressionFailure{feedback: "check failed"}
			}
			worker := &failedCandidate{run: r}
			err = r.fixAndPush(s, worker)
			if err == nil || !strings.Contains(err.Error(), tc.reason) || len(worker.notes) != tc.calls || worker.notes[0] != "" ||
				tc.calls == 2 && worker.notes[1] != "check failed" {
				t.Fatalf("turns=%q error=%v", worker.notes, err)
			}
			if r.live.blob != "" || mustGit(t, f.work(), "rev-parse", "HEAD") != head ||
				mustGit(t, f.work(), "status", "--porcelain") == "" || mustGit(t, f.remote(), "rev-parse", "topic^{tree}") != mustGit(t, f.dev(), "rev-parse", "HEAD^{tree}") {
				t.Fatal("invalid publication or lost edits")
			}
		})
	}
}

func TestResumedUsageExcludesInheritedCalls(t *testing.T) {
	home := t.TempDir()
	dir := filepath.Join(home, "sessions", "2026", "12", "25")
	if err := os.MkdirAll(dir, 0700); err != nil {
		t.Fatal(err)
	}
	const thread = "aaaaaaaa-1111-2222-3333-444444444444"
	const events = `{"type":"event_msg","payload":{"type":"task_started"}}
{"type":"event_msg","payload":{"type":"token_count","info":{"last_token_usage":{"input_tokens":300,"cached_input_tokens":250,"output_tokens":30},"total_token_usage":{"input_tokens":600,"cached_input_tokens":480,"output_tokens":60}}}}
{"type":"event_msg","payload":{"type":"task_complete"}}`
	if err := os.WriteFile(filepath.Join(dir, "rollout-test-"+thread+".jsonl"), []byte(events), 0600); err != nil {
		t.Fatal(err)
	}
	for _, roles := range [][4]string{
		{"development", "review", "fix", "fix"},
		{"review", "fix", "re-review", "re-review"},
	} {
		previous := []turnStats{
			{Role: "review", tokenUsage: tokenUsage{70, 60, 10}},
			{Role: "re-review", tokenUsage: tokenUsage{10, 0, 5}},
			{Role: roles[0], tokenUsage: tokenUsage{100, 80, 10}},
			{Role: roles[1], tokenUsage: tokenUsage{400, 10, 40}},
			{Role: roles[2], tokenUsage: tokenUsage{200, 150, 20}},
		}
		stats := turnStats{Role: roles[3], tokenUsage: tokenUsage{600, 480, 60}}
		if err := stats.measure(home, thread, previous); err != nil || stats.Calls != 1 || stats.tokenUsage != (tokenUsage{300, 250, 30}) {
			t.Fatal(err, stats)
		}
	}
}
