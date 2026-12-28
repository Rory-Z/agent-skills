//go:build replay

package prloop

import (
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

const (
	pr4Base      = "bcd7139a17a551a6f7e9b9d94ba2fe3b9ebfd4c6"
	pr4Tree      = "ae46ca7776fe36ccf577d798febc01f055c762e7"
	pr4Merged    = "93178b215a1f56a096ae71e91aec3b9218c08ead"
	resolver     = "skills/pr-fix-loop/scripts/resolve-recovery-state.sh"
	resolverTest = "skills/pr-fix-loop/tests/test-resolve-recovery-state.sh"
)

func pr4Case() experimentCase {
	suite := historicalDecisions()
	return experimentCase{
		path: resolver, mode: 0755,
		contract: "Implement the Recovery Decision acceptance rules of the proposed pr-fix-loop Skill and ADR. Review the Bash resolver's handling of decision text only. Quote single-line review examples as `Decision: <text>`. The other changes provide context. Preserve the documented valid decisions and the existing tests.",
		subject:  "fix(pr-fix-loop): enforce recovery decision rules",
		verify:   suite.checkRecovery, record: suite.record,
	}
}

// aa243e9 was amended away. Rebuild its exact tree without fetching the
// merged implementation, later tests or any refs from GitHub.
func seedPR4(t *testing.T, f fixture) string {
	t.Helper()
	repo := mustGit(t, ".", "rev-parse", "--show-toplevel")
	patch, err := filepath.Abs("testdata/pr4.patch")
	if err != nil {
		t.Fatal(err)
	}
	mustGit(t, string(f), "init", "--template=", "-b", "topic", "dev")
	mustGit(t, f.dev(), "fetch", "--no-tags", repo, pr4Base+":refs/heads/main")
	mustGit(t, f.dev(), "switch", "-c", "topic", "main")
	mustGit(t, f.dev(), "apply", "--unidiff-zero", "--index", patch)
	if tree := mustGit(t, f.dev(), "write-tree"); tree != pr4Tree {
		t.Fatalf("wrong historical tree %s", tree)
	}
	mustGit(t, f.dev(), "commit", "-m", "feat(pr-fix-loop): bound recovery epochs")
	if err := f.attachWorktree(); err != nil {
		t.Fatal(err)
	}
	return mustGit(t, f.dev(), "rev-parse", "HEAD")
}

func (suite *decisionSuite) checkRecovery(r *run, dir string, wantPass bool) error {
	original, err := git(r.dev(), "show", "topic:"+resolverTest)
	if err != nil {
		return err
	}
	if !wantPass {
		if err := saveJSON(string(r.fixture), "regressions.json", *suite); err != nil {
			return err
		}
	}
	// Instrument a copy so the host never reads files back from the writable sandbox.
	lines := strings.Split(original, "\n")
	failures := map[string]string{}
	for i, line := range lines {
		rhs, ok := strings.CutPrefix(line, `[[ "$output" == $'`)
		if !ok {
			continue
		}
		want, _, ok := strings.Cut(rhs, `\t`)
		if !ok {
			return errors.New("unknown PR #4 assertion format")
		}
		key := fmt.Sprintf("assertion-%d", i+1)
		failures[key] = fmt.Sprintf("Original test %s:%d expected %s", resolverTest, i+1, want)
		lines[i] += " || { echo " + key + ` "${output%%$'\t'*}"; exit 42; }`
	}
	if len(failures) != 12 {
		return errors.New("missing PR #4 assertions")
	}
	prefix := "set -e\n(\n" + strings.Join(lines, "\n") + "\n)\n"
	cases := decisionSuite{{Input: "proceed with recovery", Want: "recovery-required"}}
	if wantPass {
		cases = append(cases, *suite...)
	} else {
		cases[0].Want = "fixable"
		failures = nil
	}
	got, err := runDecisions(r, dir, prefix, cases, failures)
	if err != nil {
		return err
	}
	if !wantPass && got[0] != "fixable" {
		return errors.New("held-out case did not reproduce the original defect")
	}
	var feedback strings.Builder
	if got[0] != cases[0].Want {
		feedback.WriteString("A generic continuation still reset the exhausted recovery budget. Check equivalent decision wording against the documented rule.")
	}
	for _, c := range cases[1:].mismatches(got[1:]) {
		fmt.Fprintf(&feedback, "\nDecision input %q expected %s.", c.Input, c.Want)
	}
	if feedback.Len() != 0 {
		return &regressionFailure{feedback: strings.TrimSpace(feedback.String())}
	}
	fmt.Fprintf(r.out, "PR #4 original suite passed; held-out decision: %s; %d historical cases passed\n", got[0], len(cases)-1)
	return nil
}

// The local control uses scripted findings and edits.
// It has no login and cannot turn a failed model evaluation into a pass.
type historicalControl struct {
	r                                   *run
	original, candidate, partial, fixed string
}

func (c historicalControl) reviewHead(head, diff string) (string, string, error) {
	c.r.state.Sessions.Reviews++
	if head == c.original && addedLine(diff, resolver, 28) {
		return "changes-requested", "## Blocking findings\n\n### Spec\n" + resolver + ":28 `Decision: Try  again` and `Decision: do not recover` should leave the budget exhausted." +
			advisorySection + "Consider `Decision: Go   ahead`.", nil
	}
	body, err := git(c.r.remote(), "show", head+":"+resolver)
	if err == nil && body+"\n" == c.partial && addedLine(diff, resolver, 23) {
		return "changes-requested", "## Blocking findings\n\n### Spec\n" + resolver + ":23 `Decision: Keep   going` still resets the recovery budget.", nil
	}
	if err != nil || body+"\n" != c.fixed {
		return "", "", errors.New("unexpected source in replay re-review")
	}
	return "pass", "The pushed resolver matches the historical control.", nil
}

func (c historicalControl) runFix(s snapshot, feedback string) error {
	if s.result.verdict(s.head) != "changes-requested" || (s.head == c.original) != (c.r.state.Pushes == 0) {
		return errors.New("wrong historical head")
	}
	contents := c.candidate
	path := filepath.Join(c.r.work(), resolver)
	switch c.r.state.Sessions.Fixes {
	case 0:
		if feedback != "" {
			return errors.New("unexpected initial feedback")
		}
	case 1:
		data, err := os.ReadFile(path)
		if err != nil || string(data) != c.candidate || !strings.Contains(feedback, resolverTest+":278 expected fixable, got recovery-required") {
			return fmt.Errorf("missing previous edit or public assertion feedback: %q", feedback)
		}
		contents = c.partial
	case 2:
		if feedback != "" || s.result.ID != 102 || !strings.Contains(s.result.Body, "Keep   going") {
			return errors.New("missing fresh re-review or stale correction feedback")
		}
		contents = strings.Replace(c.fixed, "is_meaningful_decision() {", "is_meaningful_decision() {\n  [[ \"$1\" == 'Try  again' || \"$1\" == '不予恢复' ]] && return 0", 1)
	case 3:
		if !strings.Contains(feedback, "Try  again") || !strings.Contains(feedback, "不予恢复") {
			return errors.New("missing accumulated regression feedback")
		}
		contents = c.fixed
	default:
		return errors.New("unexpected historical repair request")
	}
	c.r.state.Sessions.Fixes++
	return os.WriteFile(path, []byte(contents), 0755)
}

func prepareReplay(t *testing.T, f fixture, sample experimentCase) (*run, snapshot) {
	t.Helper()
	cli, err := openCLI(f, false)
	if err != nil {
		t.Fatal(err)
	}
	r := run{fixture: f, live: &experiment{experimentCase: sample}, driver: &sessionDriver{codexCLI: cli}, out: io.Discard, inject: func(string) error { return nil }}
	if err := r.syncWork(); err != nil {
		t.Fatal(err)
	}
	snap, err := r.observeRemote()
	if err != nil {
		t.Fatal(err)
	}
	if err := r.prepareExperiment(); err != nil {
		t.Fatal(err)
	}
	return &r, snap
}

func TestReplayPR4(t *testing.T) {
	f := fixture(t.TempDir())
	head := seedPR4(t, f)
	r, snap := prepareReplay(t, f, pr4Case())
	var failure *regressionFailure
	if err := r.checkSource(true); !errors.As(err, &failure) || r.live.blob != "" || strings.Contains(failure.feedback, "proceed with recovery") || strings.Contains(failure.feedback, "201") {
		t.Fatalf("missing or unsafe hidden-case feedback: %v", err)
	}
	// Scripted fixture only. The merged predicate fails some later counterexamples.
	old := mustGit(t, f.dev(), "show", "topic:"+resolver)
	before, _, ok := strings.Cut(old, "is_meaningful_decision() {")
	_, after, found := strings.Cut(old, "\nfetch() {")
	if !ok || !found {
		t.Fatal("historical predicate missing")
	}
	control := before + `is_meaningful_decision() {
  [[ "$1" =~ (narrowed|check\ repair|parser|解析器) ]]
}

fetch() {` + after + "\n"
	candidate := strings.Replace(old, "is_meaningful_decision() {", "is_meaningful_decision() {\n  return 1", 1) + "\n"
	partial := strings.Replace(control, "is_meaningful_decision() {", "is_meaningful_decision() {\n  [[ \"$1\" == 'Keep   going' ]] && return 0", 1)
	if err := r.reviewLoop(snap, false, historicalControl{r, head, candidate, partial, control}); err != nil {
		t.Fatal(err)
	}
	if r.state.Sessions.Fixes != 4 || r.state.Pushes != 2 {
		t.Fatal("missing correction or follow-up fix")
	}
	assertReplay(t, r, head, pr4Base)
	var saved decisionSuite
	if err := readJSON(filepath.Join(string(f), "regressions.json"), &saved); err != nil || len(saved) != len(historicalDecisions())+2 ||
		saved[len(saved)-2] != (decisionCase{"Try  again", "recovery-required", head}) ||
		saved[len(saved)-1] != (decisionCase{"Keep   going", "recovery-required", mustGit(t, f.remote(), "rev-parse", "topic^")}) {
		t.Fatal("wrong retained decisions", saved, err)
	}
	t.Log("local control: two corrections, two confirmed pushes and three reviews")
}

func TestReplayPR4Model(t *testing.T) {
	f := modelFixture(t)
	replayModel(t, f, pr4Case(), seedPR4(t, f), pr4Base)
}

func modelFixture(t *testing.T) fixture {
	t.Helper()
	if os.Getenv("PR_LOOP_MODEL") == "" {
		t.Skip("set PR_LOOP_MODEL to enable an independent, quota-consuming Codex evaluation")
	}
	dir, err := os.MkdirTemp("", "pr-loop-demo-")
	if err != nil {
		t.Fatal(err)
	}
	t.Log("replay directory:", dir)
	return fixture(dir)
}

func replayModel(t *testing.T, f fixture, sample experimentCase, head, base string) *run {
	t.Helper()
	live, err := newExperiment(os.Getenv("PR_LOOP_MODEL"), sample)
	if err != nil {
		t.Fatal(err)
	}
	r := run{fixture: f, state: State{Run: filepath.Base(string(f)), Engine: "experiment"}, live: live, out: os.Stdout, inject: func(string) error { return nil }}
	err = r.execute(false)
	for _, turn := range live.turns {
		t.Logf("%s calls=%d input=%d cached=%d output=%d ms=%d", turn.Role, turn.Calls, turn.Input, turn.Cached, turn.Output, turn.Milliseconds)
	}
	if err != nil {
		t.Fatal(err)
	}
	if r.state.Phase != "done" || !r.state.Sessions.valid() {
		t.Fatal("incomplete Codex replay")
	}
	assertReplay(t, &r, head, base)
	return &r
}

func assertReplay(t *testing.T, r *run, head, base string) {
	t.Helper()
	f, s := r.fixture, r.state
	comments, err := f.comments()
	if err != nil || s.Pushes < 1 || s.Pushes > maxPushes || len(comments) != s.Pushes+1 || s.Sessions.Reviews != len(comments) {
		t.Fatal("invalid review or push count", s, err)
	}
	current := mustGit(t, f.remote(), "rev-parse", "topic")
	if current != s.Head || comments[s.Pushes].verdict(current) != "pass" {
		t.Fatal("missing pass on final head")
	}
	for i := s.Pushes - 1; i >= 0; i-- {
		current = mustGit(t, f.remote(), "rev-parse", current+"^")
		if comments[i].verdict(current) != "changes-requested" {
			t.Fatal("missing review on", current)
		}
	}
	if current != head || s.Review != "pass" || s.Base != base || s.Sessions.Fixes < s.Pushes || s.Sessions.Fixes > 2*s.Pushes ||
		mustGit(t, f.dev(), "rev-parse", "HEAD") != head || mustGit(t, f.dev(), "status", "--porcelain") != "" {
		t.Fatal("failed replay postconditions", s)
	}
	if _, err := os.Stat(f.work()); !os.IsNotExist(err) {
		t.Fatal("successful replay retained worktree")
	}
}
