package main

import (
	"bytes"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/Rory-Z/agent-skills/harnesses/pr-loop/internal/prloop"
)

func TestReadOnlyReview(t *testing.T) {
	dir := t.TempDir()
	tmp := t.TempDir()
	t.Setenv("PATH", dir+":/usr/bin:/bin")
	t.Setenv("CODEX_HOME", dir)
	t.Setenv("TMPDIR", tmp)
	t.Setenv("GH_TOKEN", "fixture-only")
	write := func(name, content string) {
		t.Helper()
		if err := os.WriteFile(filepath.Join(dir, name), []byte(content), 0700); err != nil {
			t.Fatal(err)
		}
	}
	write("auth.json", "{}")
	write("git", `#!/bin/sh
touch "$(dirname "$0")/git-called"
exit 1
`)
	write("gh", `#!/bin/sh
set -eu
test "$GH_TOKEN" = fixture-only
test "$1 $2 $3 $4 $5 $6" = "api --hostname github.com --method GET -H"
echo "$7" >> "$(dirname "$0")/reads"
head=bbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbb
case "$8" in
"repos/demo/project/git/trees/$head?recursive=1")
  echo '{"tree":[{"path":"rule.md","type":"blob","mode":"100644","size":3,"sha":"cccccccccccccccccccccccccccccccccccccccc"}]}'
  exit 0;;
"repos/demo/project/contents/rule.md?ref=$head")
  echo '{"path":"rule.md","type":"file","size":3,"sha":"cccccccccccccccccccccccccccccccccccccccc","encoding":"base64","content":"YWJj"}'
  exit 0;;
repos/demo/project/pulls/7) ;;
*) exit 1;;
esac
case "$7" in
"Accept: application/vnd.github.diff")
  printf '%s\n' "diff --git a/x b/x" "--- a/x" "+++ b/x" "@@ -1 +1 @@" "-old" "+new";;
"Accept: application/vnd.github+json")
  branch=main
  if test -f usage.json && test -n "${MOVE-}"; then branch=release; fi
  echo '{"html_url":"https://github.com/demo/project/pull/7","state":"open","merged":false,"title":"Fix","body":"Change x.","base":{"repo":{"full_name":"demo/project"},"ref":"'"$branch"'","sha":"aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa"},"head":{"repo":{"full_name":"demo/project"},"ref":"topic","sha":"bbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbb"},"changed_files":1,"additions":1,"deletions":1}';;
*) exit 1;;
esac
`)
	write("codex", `#!/bin/sh
set -eu
test -z "${GH_TOKEN-}${GITHUB_TOKEN-}${GIT_ASKPASS-}${SSH_AUTH_SOCK-}"
test "$(basename "$PWD")" = review
test ! -e ../work && test ! -e ../dev
if test "$1" = sandbox; then touch ../probe; exit 0; fi
test -f ../probe && test "$1" = exec
test -L "$CODEX_HOME/auth.json"
echo "$*" >> "$(dirname "$0")/calls"
for required in '--disable shell_tool' '--disable apps' '--disable plugins' '--disable multi_agent' '--disable memories' '--output-schema'; do
  case " $* " in *" $required "*) ;; *) exit 1;; esac
done
id=aaaaaaaa-1111-2222-3333-444444444444
mkdir -p "$CODEX_HOME/sessions/1/2/3"
usage="$CODEX_HOME/sessions/1/2/3/rollout-demo-$id.jsonl"
last='{"input_tokens":42,"output_tokens":7}'
total="$last"
answer='{"status":"complete","reviewed":[2],"rationale":"All covered.","findings":[],"requests":[]}'
if test -f "$usage"; then
  case "$*" in *"resume $id -") ;; *) exit 1;; esac
  grep -q '"rule.md":"abc"'
  last='{"input_tokens":55,"cached_input_tokens":40,"output_tokens":9}'
  total='{"input_tokens":97,"cached_input_tokens":40,"output_tokens":16}'
else
  grep -q '2 +new'
  grep -q needs-context ../review.schema.json
  if test -f "$(dirname "$0")/request-file"; then
    answer='{"status":"needs-context","requests":[{"path":"rule.md","reason":"Check scope"},{"path":"owners.txt","reason":"Check ownership"}],"reviewed":[],"rationale":"Missing scope.","findings":[]}'
  fi
fi
cat >> "$usage" <<EVENTS
{"type":"event_msg","payload":{"type":"task_started"}}
{"type":"event_msg","payload":{"type":"token_count","info":{"last_token_usage":$last,"total_token_usage":$total}}}
{"type":"event_msg","payload":{"type":"task_complete"}}
EVENTS
cat <<OUTPUT
{"type":"thread.started","thread_id":"$id"}
{"type":"turn.started"}
{"type":"item.completed","item":{"type":"agent_message","text":"$(echo "$answer" | sed 's/"/\\"/g')"}}
{"type":"turn.completed","usage":$total}
OUTPUT
`)
	const url = "https://github.com/demo/project/pull/7"
	t.Setenv("MOVE", "")
	t.Setenv("XDG_CONFIG_HOME", dir)
	if err := os.Mkdir(filepath.Join(dir, "pr-loop"), 0700); err != nil {
		t.Fatal(err)
	}
	cli(t, 2, "review", url)
	cli(t, 2, "review", url, "--model", "demo", "--context")
	out := cli(t, 0, "review", url, "--model", "demo")
	if !json.Valid([]byte(out)) || !strings.Contains(out, `"verdict":"pass"`) || !strings.Contains(out, `"input_tokens":42`) || !strings.Contains(out, `"reviewed":["x:1"]`) || !strings.Contains(out, `"context":null`) || strings.Contains(out, `"evidence"`) {
		t.Fatal(out)
	}
	t.Setenv("MOVE", "1")
	write("pr-loop/config.yaml", "model: from-config\neffort: bad\n")
	for _, args := range [][]string{{"review", url}, {"run", url, "--comment-only", "--spec", "rule.md"}} {
		if msg := cli(t, 1, args...); !strings.Contains(msg, "invalid Codex reasoning effort") {
			t.Fatal(msg)
		}
	}
	write("pr-loop/config.yaml", "model: from-config\neffort: medium\n")
	out = cli(t, 1, "review", url)
	if !strings.Contains(out, "stale") || !strings.Contains(out, "review tokens: 49") || strings.Contains(out, "All covered") {
		t.Fatal(out)
	}
	cli(t, 2, "review", url, "--model", "demo", "--spec", "")
	cli(t, 1, "review", url, "--model", "demo", "--evidence", "local.json")
	cli(t, 1, "run", url, "--comment-only", "--model", "demo", "--spec", "rule.md", "--evidence", "local.json")
	data, err := os.ReadFile(filepath.Join(dir, "reads"))
	if err != nil || strings.Count(string(data), "github.diff") != 2 || strings.Count(string(data), "github+json") != 6 {
		t.Fatal(string(data), err)
	}
	t.Setenv("MOVE", "")
	write("request-file", "")
	out = cli(t, 0, "review", url, "--model", "demo", "--effort", "high", "--evidence", "kubernetes-rendered")
	calls, err := os.ReadFile(filepath.Join(dir, "calls"))
	if err != nil || strings.Count(string(calls), "--model demo --effort low ") != 1 ||
		strings.Count(string(calls), "--model from-config --effort medium ") != 1 ||
		strings.Count(string(calls), "--model demo --effort high ") != 2 {
		t.Fatal("unexpected settings for initial and resumed review calls", string(calls), err)
	}
	var report struct {
		Context     []struct{ Path string }
		Unavailable map[int]string `json:"unavailable_context"`
		Evidence    struct {
			Used   bool
			Reason string
		}
		Turns []json.RawMessage
		Usage struct {
			Model, Effort string
			Calls         int
			Input         int `json:"input_tokens"`
			Output        int `json:"output_tokens"`
			Cached        int `json:"cached_input_tokens"`
		}
	}
	if json.Unmarshal([]byte(out), &report) != nil || report.Evidence.Used || report.Evidence.Reason == "" ||
		report.Usage.Model != "demo" || report.Usage.Effort != "high" ||
		len(report.Context) != 2 || report.Context[0].Path != "rule.md" ||
		len(report.Unavailable) != 1 || report.Unavailable[2] != "unsupported extension" ||
		len(report.Turns) != 2 || report.Usage.Calls != 2 || report.Usage.Input != 97 || report.Usage.Output != 16 || report.Usage.Cached != 40 {
		t.Fatal(out)
	}
	var stdout, terminal bytes.Buffer
	if err := prloop.Review(url, "demo", "low", "", "", false, &stdout, &terminal); err != nil {
		t.Fatal(err)
	}
	log := terminal.String()
	if !json.Valid(stdout.Bytes()) || strings.Contains(log, "All covered") || strings.Contains(log, "rule.md") {
		t.Fatal("report and progress must stay separate", log, stdout.String())
	}
	for _, want := range []string{"no comment", "head=bbbbbbbb", "turn 1", "Fetching requested files", "turn 2", "Rechecking", "[pass] 113 tokens", "No GitHub comment posted"} {
		if !strings.Contains(log, want) {
			t.Fatal("missing terminal progress", want, log)
		}
	}
	if _, err := os.Stat(filepath.Join(dir, "git-called")); !os.IsNotExist(err) {
		t.Fatal("Git invoked")
	}
	if entries, err := os.ReadDir(tmp); err != nil || len(entries) != 0 {
		t.Fatal("private data left behind", entries, err)
	}
}
