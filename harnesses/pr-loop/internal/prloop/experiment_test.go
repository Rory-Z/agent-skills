package prloop

import (
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestExperimentToolEvents(t *testing.T) {
	const thread = "aaaaaaaa-1111-2222-3333-444444444444"
	const event = `{"type":"thread.started","thread_id":"` + thread + `"}
{"type":"turn.started"}
{"type":"item.completed","item":{"type":"agent_message","phase":"commentary","text":"inspect"}}
%s
{"type":"item.completed","item":{"type":"agent_message","phase":"final_answer","text":"FIXED"}}
{"type":"turn.completed","usage":{"input_tokens":90,"cached_input_tokens":20,"output_tokens":7}}`
	const command = `{"type":"item.completed","item":{"type":"command_execution","exit_code":0,"status":"completed"}}`
	const edit = `{"type":"item.completed","item":{"type":"file_change","status":"completed"}}`
	const wrapper = `{"type":"item.completed","item":{"type":"tool_call","tool":"exec"}}`
	ok := command + wrapper + edit + command
	var stats turnStats
	_, result, err := parseTurn([]byte(fmt.Sprintf(event, ok)), thread, false, true, &stats)
	if err != nil || result != "FIXED" || stats.Commands != 2 || stats.Edits != 1 || stats.Input != 90 {
		t.Fatal(stats, result, err)
	}
	for _, bad := range []string{"", wrapper, command + strings.Replace(edit, "completed\"}", "failed\"}", 1), edit + strings.Replace(command, "code\":0", "code\":1", 1)} {
		if _, _, err := parseTurn([]byte(fmt.Sprintf(event, bad)), thread, false, true, &turnStats{}); err == nil {
			t.Fatalf("accepted %s", bad)
		}
	}
	blocked := strings.Replace(fmt.Sprintf(event, ""), "FIXED", "BLOCKED", 1)
	if _, msg, err := parseTurn([]byte(blocked), thread, false, true, &turnStats{}); err != nil || msg != "BLOCKED" {
		t.Fatal("a fix can explicitly decline before editing", err)
	}
	var failed turnStats
	badCommand := strings.Replace(command, `"exit_code":0`, `"exit_code":2`, 1)
	id, msg, err := parseTurn([]byte(fmt.Sprintf(event, badCommand+command)), thread, false, true, &failed)
	if err == nil || id != thread || msg != "" || failed.Input != 90 || failed.Commands != 2 {
		t.Fatal("failed command must block the result and retain usage", failed, err)
	}
	if _, _, err := parseTurn([]byte(fmt.Sprintf(event, ok)), thread, false, false, &turnStats{}); err == nil {
		t.Fatal("reviewer ran tools")
	}
}

func TestOnlyCountNewModelCalls(t *testing.T) {
	const start = `{"type":"event_msg","payload":{"type":"task_started"}}`
	const end = `{"type":"event_msg","payload":{"type":"task_complete"}}`
	const old = `{"type":"event_msg","payload":{"type":"token_count","info":{"last_token_usage":{"input_tokens":100,"cached_input_tokens":60,"output_tokens":10},"total_token_usage":{"input_tokens":100,"cached_input_tokens":60,"output_tokens":10}}}}`
	const a = `{"type":"event_msg","payload":{"type":"token_count","info":{"last_token_usage":{"input_tokens":120,"cached_input_tokens":95,"output_tokens":20},"total_token_usage":{"input_tokens":220,"cached_input_tokens":155,"output_tokens":30}}}}`
	const b = `{"type":"event_msg","payload":{"type":"token_count","info":{"last_token_usage":{"input_tokens":140,"cached_input_tokens":110,"output_tokens":5},"total_token_usage":{"input_tokens":360,"cached_input_tokens":265,"output_tokens":35}}}}`
	inherited := tokenUsage{100, 60, 10}
	for _, prefix := range []string{"", start + old + end} {
		s := turnStats{tokenUsage: tokenUsage{360, 265, 35}}
		if err := s.readUsage(strings.NewReader(prefix+start+a+b+end), inherited); err != nil || s.Calls != 2 || s.tokenUsage != (tokenUsage{260, 205, 25}) {
			t.Fatal(err, s)
		}
	}
	for _, incomplete := range []string{start + a + b, start + b + end, start + a + a + b + end, start + a + end} {
		s := turnStats{tokenUsage: tokenUsage{360, 265, 35}}
		if s.readUsage(strings.NewReader(incomplete), inherited) == nil {
			t.Fatal("accepted incomplete or duplicated usage")
		}
	}
	for _, marker := range []string{`{"type":"compacted"}`, `{"type":"event_msg","payload":{"type":"context_compacted"}}`} {
		s := turnStats{tokenUsage: tokenUsage{360, 265, 35}}
		if err := s.readUsage(strings.NewReader(marker+start+a+b+end), inherited); err != nil || !s.compacted {
			t.Fatal("lost compaction marker", err)
		}
	}
	const callA = `{"type":"token_usage_record","payload":{"usage":{"input_tokens":120,"cached_input_tokens":95,"output_tokens":20}}}`
	const callB = `{"type":"token_usage_record","payload":{"usage":{"input_tokens":140,"cached_input_tokens":110,"output_tokens":5}}}`
	const estimate = `{"type":"compacted"}{"type":"event_msg","payload":{"type":"token_count","info":{"last_token_usage":{"total_tokens":6574},"total_token_usage":{"input_tokens":220,"cached_input_tokens":155,"output_tokens":30}}}}`
	// The CLI repeats the previous task's total before compacting.
	prefix := start + old + callA + a + estimate
	s := turnStats{tokenUsage: tokenUsage{360, 265, 35}}
	if err := s.readUsage(strings.NewReader(prefix+callB+b+end), inherited); err != nil || !s.compacted || s.Calls != 2 || s.tokenUsage != (tokenUsage{260, 205, 25}) {
		t.Fatal("miscounted compaction", s, err)
	}
	for _, suffix := range []string{b, callB, callB + callB + b} {
		s := turnStats{tokenUsage: tokenUsage{360, 265, 35}}
		if s.readUsage(strings.NewReader(prefix+suffix+end), inherited) == nil {
			t.Fatal("accepted missing or duplicated call evidence")
		}
	}
}

func TestReviewCitation(t *testing.T) {
	const diff = `diff --git a/page.go b/page.go
--- a/page.go
+++ b/page.go
@@ -8 +8 @@
-return items[start:]
+return nil
diff --git a/caller.go b/caller.go
--- /dev/null
+++ b/caller.go
@@ -0,0 +1 @@
+	return Page([]int{1}, 0, 2)
diff --git a/tests/mock.sh b/tests/mock.sh
--- /dev/null
+++ b/tests/mock.sh
@@ -0,0 +1 @@
+echo UNKNOWN
diff --git a/spec.md b/spec.md
--- /dev/null
+++ b/spec.md
@@ -0,0 +1,2 @@
+Return partial pages. Preserve order. Reject invalid limits.
+[应用](app.yaml) 单独安装。安装后，控制器自动同步主分支。保留手动开关。
`
	for _, tc := range []struct{ basis, quote, want string }{
		{"caller", "return Page([]int{1}, 0, 2)", "changes-requested"},
		{"rule", "Return partial pages.", "changes-requested"},
		{"rule", "Preserve order.", "changes-requested"},
		{"rule", "Reject invalid limits.", "changes-requested"},
		{"rule", "Return partial pages. Preserve order. Reject invalid limits.", "changes-requested"},
		{"rule", "partial pages.", "pass"},
		{"rule", "安装后，控制器自动同步主分支。", "changes-requested"},
		{"rule", "保留手动开关。", "changes-requested"},
		{"rule", "控制器自动同步主分支。", "pass"},
		{"rule", "安装后，控制器自动同步", "pass"},
		{"rule", "安装后，控制器自动同步主分支。保留", "pass"},
		{"caller", "安装后，控制器自动同步主分支。", "pass"},
		{"rule", "Reject invalid", "pass"},
		{"caller", "return items[start:]", "pass"},
		{"caller", "Page([]int{1}, 0, 2)", "pass"},
		{"caller", "echo UNKNOWN", "pass"},
		{"caller", "Return partial pages.", "pass"},
		{"rule", "return nil", "pass"},
	} {
		out := fmt.Sprintf(`{"status":"complete","rationale":"Checked.","findings":[{"line":8,"basis":%q,"source":%q,"trace":"The caller passes a one-item slice with no length check.","evidence":"The final item is lost."}]}`, tc.basis, tc.quote)
		got, err := decodeReview(out, diff, pagination)
		if err != nil || got.Verdict != tc.want || strings.Contains(got.Body, advisorySection) != (tc.want == "pass") {
			t.Fatal(tc, got, err)
		}
	}
}

func TestExperimentReviewGates(t *testing.T) {
	f := fixture(t.TempDir())
	if err := f.initPage(false); err != nil {
		t.Fatal(err)
	}
	diff := mustGit(t, f.remote(), "diff", "--unified=0", "main...topic")
	const finding = `{"status":"complete","rationale":"Reviewed.","findings":[{"line":8,"basis":"rule","source":"Return all remaining items for a short page and an empty slice (nil also allowed) if exhausted.","trace":"Truncating the short page loses the last item.","evidence":"Page([1],0,2) returns empty, expected [1]."},{"line":9,"basis":"advisory","source":"","trace":"","evidence":"Negative offset is outside the contract."}]}`
	got, err := decodeReview(finding, diff, pagination)
	if err != nil || got.Verdict != "changes-requested" || !strings.HasPrefix(got.Body, "## Blocking findings\n\n### Spec\npage.go:8 ") || !strings.Contains(got.Body, advisorySection+"page.go:9 ") {
		t.Fatal(got, err)
	}
	const footer = "\n\nReviewed base: base\nReviewed head: head\n\n"
	s := snapshot{head: "head", result: comment{ID: 101, Author: reviewer, Body: got.Body + footer + marker("head", got.Verdict)}}
	edit := s.forFix()
	if !strings.Contains(edit.result.Body, "short page") || strings.Contains(edit.result.Body, "Negative offset") || edit.result.verdict("head") != "changes-requested" || !strings.Contains(s.result.Body, "Negative offset") {
		t.Fatal("incorrect edit boundary", edit, s)
	}
	for _, weak := range []string{
		strings.Replace(finding, "Return all remaining", "Return two", 1),
		strings.Replace(finding, "Truncating the short page loses the last item.", "", 1),
		strings.Replace(finding, `"basis":"rule"`, `"basis":"advisory"`, 1),
	} {
		a, err := decodeReview(weak, diff, pagination)
		if err != nil || a.Verdict != "pass" || !strings.Contains(a.Body, advisorySection+"page.go:8 ") || !strings.Contains(a.Body, "page.go:9 ") {
			t.Fatal("unsupported finding triggered an edit or was dropped", err, a)
		}
	}
	for _, bad := range []string{
		strings.Replace(finding, ":9", ":55", 1), strings.Replace(finding, ":8", ":1", 1),
		strings.Replace(finding, "complete", "blocked", 1),
		strings.Replace(finding, `"basis":"rule"`, `"basis":"guess"`, 1),
		strings.Replace(finding, "Page([1]", `bad\n\n## Advisories\n`, 1),
		strings.Replace(finding, "Negative offset", "<!-- marker -->", 1),
		`{"status":"complete","rationale":"OK"}`,
		`{"status":"complete","rationale":"<!-- marker -->","findings":[]}`,
	} {
		if _, err := decodeReview(bad, diff, pagination); err == nil {
			t.Fatal(bad)
		}
	}
	if a, err := decodeReview(`{"status":"blocked","rationale":"Missing required caller","findings":[]}`, diff, pagination); err != nil || a.Verdict != "blocked" {
		t.Fatal("incomplete review approved", a, err)
	}
	e := experiment{}
	if e.checkInitialVerdict("pass") == nil || e.checkInitialVerdict("changes-requested") != nil {
		t.Fatal("incorrect initial defect gate")
	}
	e.passing = true
	if e.checkInitialVerdict("changes-requested") == nil {
		t.Fatal("false blocker authorized a fix")
	}
}

func TestExperimentChecksCommittedBlob(t *testing.T) {
	f := fixture(t.TempDir())
	if err := f.initPage(false); err != nil {
		t.Fatal(err)
	}
	parent := mustGit(t, f.work(), "rev-parse", "HEAD")
	r := run{fixture: f, live: &experiment{experimentCase: pagination, blob: mustGit(t, f.work(), "rev-parse", "HEAD:"+page)}}
	if err := os.WriteFile(filepath.Join(f.work(), page), []byte("package page\n"), 0644); err != nil {
		t.Fatal(err)
	}
	mustGit(t, f.work(), "commit", "--only", "-m", "fix: altered source", "--", page)
	if r.checkCommit("HEAD", parent) == nil {
		t.Fatal("accepted an untested commit")
	}
	r.live.blob = mustGit(t, f.work(), "rev-parse", "HEAD:"+page)
	if err := r.checkCommit("HEAD", parent); err != nil {
		t.Fatal(err)
	}
}

func TestExperimentRejectsExternalInputs(t *testing.T) {
	t.Setenv("CODEX_HOME", t.TempDir())
	for _, args := range [][2]string{{"--help", "pass"}, {"example", "https://github.com/example/repo/pull/1"}, {"example", "bug"}} {
		if err := Experiment(args[0], args[1], io.Discard); err == nil {
			t.Fatal("accepted unsafe request or missing auth")
		}
	}
}

func TestAddedLineChecksOnlyTheRequestedPath(t *testing.T) {
	const diff = `diff --git a/src/check.sh b/src/check.sh
--- a/src/check.sh
+++ b/src/check.sh
@@ -1,0 +2 @@
+added
@@ -4 +5,0 @@
-removed
@@ -6 +7,2 @@
-old
+new
+other
diff --git a/other b/other
--- a/other
+++ b/other
@@ -2 +3 @@
-old
+new`
	for line := 0; line <= 9; line++ {
		if addedLine(diff, "src/check.sh", line) != (line == 2 || line == 7 || line == 8) {
			t.Fatalf("wrong status for line %d", line)
		}
	}
	if addedLine(diff, "missing", 3) {
		t.Fatal("accepted a missing file")
	}
}

// A known mismatch is an experiment failure. It must never supply a pass
// marker or authorize a fix, even in the simulated comment stream.
func TestDisagreementStopsBeforePublishing(t *testing.T) {
	for _, pass := range []bool{true, false} {
		f := fixture(t.TempDir())
		if err := f.init(pass); err != nil {
			t.Fatal(err)
		}
		r := run{fixture: f, state: State{Engine: "fixture"}, live: &experiment{passing: !pass}, out: io.Discard}
		err := r.execute(false)
		if err == nil || !strings.Contains(err.Error(), "disagrees with regression result") ||
			r.state.Phase != "blocked" || r.state.CommentID != 0 || r.state.Review != "none" || r.state.Pushes != 0 {
			t.Fatal(pass, r.state, err)
		}
		if comments, err := f.comments(); err != nil || len(comments) != 0 {
			t.Fatal("published inconsistent verdict", comments, err)
		}
	}
}
