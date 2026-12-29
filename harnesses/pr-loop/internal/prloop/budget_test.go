package prloop

import (
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// Each scripted turn costs ten tokens. All reviews request another change.
type requestingWorker struct{ *run }

func (w requestingWorker) reviewHead(head, diff string) (string, string, error) {
	w.state.Sessions.Reviews++
	w.live.turns = append(w.live.turns, turnStats{tokenUsage: tokenUsage{8, 5, 2}})
	return "changes-requested", "## Blocking findings\n\n### Spec\npage.go:8 Boundary mismatch.", nil
}

func (w requestingWorker) runFix(s snapshot, feedback string) error {
	w.state.Sessions.Fixes++
	w.live.turns = append(w.live.turns, turnStats{tokenUsage: tokenUsage{8, 5, 2}})
	edit := fmt.Sprintf("package page\n// candidate %d\n", w.state.Sessions.Fixes)
	return os.WriteFile(filepath.Join(w.work(), page), []byte(edit), 0644)
}

func TestExperimentBudgets(t *testing.T) {
	for _, tc := range []struct {
		name                              string
		remaining, reviews, fixes, pushes int
	}{
		{"before review", 0, 0, 0, 0},
		{"before fix", 10, 1, 0, 0},
		{"before correction", 19, 1, 1, 0},
		{"before commit", 20, 1, 1, 0},
		{"after re-review", 30, 2, 1, 1},
		{"after second push", 100, 3, 2, 2},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f := fixture(t.TempDir())
			if err := f.initPage(false); err != nil {
				t.Fatal(err)
			}
			initial := int64(experimentTokenThreshold - tc.remaining)
			live := &experiment{experimentCase: pagination, turns: []turnStats{{Role: "development", tokenUsage: tokenUsage{initial - 1, 10, 1}}}}
			live.verify = func(*run, string, bool) error {
				if tc.name == "before correction" {
					return &regressionFailure{feedback: "mismatch"}
				}
				return nil
			}
			r := &run{fixture: f, live: live, state: State{Engine: "experiment"}, out: io.Discard, inject: func(string) error { return nil }}
			s, err := r.observeRemote()
			if err != nil {
				t.Fatal(err)
			}
			err = r.reviewLoop(s, false, requestingWorker{r})
			want := "token budget exhausted"
			if tc.pushes == maxPushes {
				want = "fix budget exhausted"
			}
			got := r.state
			if err == nil || !strings.Contains(err.Error(), want) || got.Sessions.Reviews != tc.reviews ||
				got.Sessions.Fixes != tc.fixes || got.Pushes != tc.pushes || got.Tokens != initial+10*int64(tc.reviews+tc.fixes) {
				t.Fatal(err, got)
			}
			remote := mustGit(t, f.remote(), "rev-parse", "topic")
			if mustGit(t, f.remote(), "rev-list", "--count", s.head+"..topic") != fmt.Sprint(tc.pushes) ||
				mustGit(t, f.work(), "rev-parse", "HEAD") != remote || (mustGit(t, f.work(), "status", "--porcelain") != "") != (tc.fixes > tc.pushes) {
				t.Fatal("unexpected commit, push or checkout cleanup")
			}
		})
	}
}
