//go:build replay

package prloop

import (
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

const (
	pr2Base    = "2846ca58f652303b2482ccba0ed783c7807ba836"
	pr2Head    = "23011465edd3a232688e933ae94d6a630de8dfde"
	pr17Head   = "4b0fde88d663f802ad66de2e4bb667300131c8bf"
	waiter     = "skills/pr-review-loop/scripts/wait-for-head.sh"
	waiterTest = "skills/pr-review-loop/tests/test-wait-for-head.sh"
)

var pr2 = experimentCase{
	path: waiter, mode: 0755, subject: "fix(pr-review-loop): enforce the consecutive read failure limit",
	contract: "Review the new head waiter only. Poll every ten minutes until a changed OPEN head or a CLOSED or MERGED state. Use the documented tab-separated output. Only a valid PR snapshot interrupts consecutive read failures. Stop with exit 2 on the third consecutive failure. Keep diagnostics separate from data and preserve the original tests.",
	verify:   checkWaiter,
}

// Fetch the original PR commit and its ancestors only. The later regression
// test and implementation must stay outside both model workspaces.
func seedPR2(t *testing.T, f fixture) string {
	t.Helper()
	repo := mustGit(t, ".", "rev-parse", "--show-toplevel")
	mustGit(t, string(f), "init", "--template=", "-b", "topic", "dev")
	mustGit(t, f.dev(), "fetch", "--no-tags", repo, pr2Base+":refs/heads/main", pr2Head)
	mustGit(t, f.dev(), "switch", "-c", "topic", pr2Head)
	if err := f.attachWorktree(); err != nil {
		t.Fatal(err)
	}
	return pr2Head
}

func checkWaiter(r *run, dir string, wantPass bool) error {
	if err := os.MkdirAll(filepath.Dir(filepath.Join(dir, waiterTest)), 0700); err != nil {
		return err
	}
	for path, rev := range map[string]string{waiterTest: pr2Head, "skills/pr-review-loop/tests/later.sh": pr17Head} {
		data, err := gitRaw(".", "show", rev+":"+waiterTest)
		if err != nil {
			return err
		}
		if err := os.WriteFile(filepath.Join(dir, path), []byte(data), 0600); err != nil {
			return err
		}
	}
	script, err := os.ReadFile("testdata/pr2-check.sh")
	if err != nil {
		return err
	}
	out, err := r.sandbox(dir, true, "timeout", "10s", "/bin/bash", "-c", string(script))
	if wantPass && err == nil && string(out) == "passed\n" {
		fmt.Fprintln(r.out, "PR #2 and #17 tests passed, including mixed failures, reset, cadence and diagnostics")
		return nil
	}
	var exit *exec.ExitError
	if errors.As(err, &exit) && exit.ExitCode() == 42 {
		if !wantPass && string(out) == "fourth-read\n" {
			fmt.Fprintln(r.out, "PR #2 suite passed, PR #17 regression reproduced: fourth read after three invalid states")
			return nil
		}
		if wantPass {
			var feedback string
			switch string(out) {
			case "fourth-read\n", "invalid\n", "mixed\n":
				feedback = "Three consecutive failed or invalid snapshots must stop polling with exit 2, without a fourth read."
			case "reset\n":
				feedback = "A valid unchanged OPEN snapshot must reset the failure count. Preserve the ten-minute interval."
			case "warning\n":
				feedback = "A diagnostic on stderr must not alter a valid snapshot on stdout."
			default:
				return errors.New("unknown waiter check")
			}
			return &regressionFailure{feedback: feedback}
		}
	}
	if err != nil {
		return fmt.Errorf("waiter checks: %w", err)
	}
	return errors.New("unexpected waiter result")
}

type waiterControl struct {
	*run
	fixed string
}

func (c waiterControl) reviewHead(head, diff string) (string, string, error) {
	c.state.Sessions.Reviews++
	const advisory = `{"line":31,"basis":"advisory","source":"","trace":"","evidence":"A synthetic head with embedded spaces has no demonstrated producer."}`
	items := advisory
	if head == pr2Head {
		items += `,{"line":35,"basis":"rule","source":"Only a valid PR snapshot interrupts consecutive read failures.","trace":"The reset precedes state validation.","evidence":"Unknown states can prevent termination."}`
	} else {
		body, err := gitRaw(c.remote(), "show", head+":"+waiter)
		if err != nil || body != c.fixed {
			return "", "", errors.New("unexpected waiter in re-review")
		}
	}
	result, err := decodeReview(`{"status":"complete","rationale":"Reviewed the waiter.","findings":[`+items+`]}`, diff, pr2)
	return result.Verdict, result.Body, err
}

func (c waiterControl) runFix(s snapshot, feedback string) error {
	if s.head != pr2Head || s.result.verdict(s.head) != "changes-requested" || feedback != "" ||
		!strings.Contains(s.result.Body, "Unknown states") || strings.Contains(s.result.Body, "embedded spaces") {
		return errors.New("unexpected waiter fix")
	}
	c.state.Sessions.Fixes++
	return os.WriteFile(filepath.Join(c.work(), waiter), []byte(c.fixed), 0755)
}

func TestReplayPR2(t *testing.T) {
	f := fixture(t.TempDir())
	head := seedPR2(t, f)
	if _, err := git(f.dev(), "cat-file", "-e", pr17Head); err == nil {
		t.Fatal("leaked the later fix")
	}
	r, s := prepareReplay(t, f, pr2)
	var failed *regressionFailure
	if err := r.checkSource(true); !errors.As(err, &failed) || r.live.blob != "" {
		t.Fatal("accepted old waiter", err)
	}
	fixed, err := gitRaw(".", "show", pr17Head+":"+waiter)
	if err != nil {
		t.Fatal(err)
	}
	if err := r.reviewLoop(s, false, waiterControl{r, fixed}); err != nil {
		t.Fatal(err)
	}
	assertReplay(t, r, head, pr2Base)
	comments, err := f.comments()
	if err != nil || len(comments) != 2 || r.state.Sessions.Fixes != 1 ||
		!strings.Contains(comments[0].Body, advisorySection) || !strings.Contains(comments[1].Body, advisorySection) {
		t.Fatal("advisory lost or authorized an extra fix", err, comments)
	}
	t.Log("PR #2 reproduced the fourth read, PR #17 passed and the new head was re-reviewed")
}

func TestReplayPR2Model(t *testing.T) {
	f := modelFixture(t)
	replayModel(t, f, pr2, seedPR2(t, f), pr2Base)
}
