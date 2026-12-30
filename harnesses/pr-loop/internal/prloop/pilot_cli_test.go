//go:build codex_integration

package prloop

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
)

// Two calls cross the former token threshold before fixing or recovery.
const pilotCallTokens = 200_000
const workflowFile = ".github/workflows/production-release.yaml"

// Use the installed CLI for all sessions and edits. The only Responses
// server seen by this test runs on loopback with synthetic inputs.
func pilotCLI(t *testing.T) (*pilotLab, RunOptions) {
	return pilotCLIWith(t, newPilotLab(t))
}

func pilotCLIWith(t *testing.T, l *pilotLab) (*pilotLab, RunOptions) {
	t.Helper()
	l.pr.Body = strings.Repeat("Keep the timeout in seconds. ", 20)
	source := fixture(t.TempDir())
	if err := source.init(false); err != nil {
		t.Fatal(err)
	}
	cli, err := openCLI(source, false)
	if err != nil {
		t.Fatal(err)
	}
	var calls atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, q *http.Request) {
		if q.Method != "POST" || q.URL.Path != "/v1/responses" {
			http.NotFound(w, q)
			return
		}
		var req struct {
			Input []struct {
				Role, Type string
				Content    []struct{ Text string }
			}
		}
		if err := json.NewDecoder(q.Body).Decode(&req); err != nil {
			t.Error(err)
			return
		}
		var text string
		for _, msg := range req.Input {
			if msg.Role == "user" {
				for _, part := range msg.Content {
					text += part.Text + "\n"
				}
			}
		}
		n := calls.Add(1)
		answer := "READY"
		fix := strings.Contains(text, "verify each blocking finding")
		review := strings.Contains(text, "Independently review this entire")
		defaults := "defaults.yaml"
		command := `test "$(cat timeout-seconds.txt)" = 0 && printf '30\n' > timeout-seconds.txt`
		fixed := strings.Contains(text, "2 +30")
		if strings.Contains(text, workflowFile) {
			defaults = filepath.Join(filepath.Dir(workflowFile), defaults)
			command = "sed -i 's/TIMEOUT_SECONDS: 0/TIMEOUT_SECONDS: 30/' " + workflowFile
			fixed = strings.Contains(text, "2 +  TIMEOUT_SECONDS: 30")
		}
		if (review || fix) && strings.Contains(text, overlayFile) {
			defaults = filepath.Join(filepath.Dir(overlayFile), defaults)
			command = "sed -i 's/timeout: 0/timeout: 30/' " + overlayFile
			fixed = strings.Contains(text, "2 +      timeout: 30")
			if fixed && (!strings.Contains(text, `"`+defaults+`":"timeout: 30"`) || !strings.Contains(text, sampleSpec)) {
				t.Error("fresh review did not receive the current files and Spec on its first call")
			}
			if !strings.Contains(text, `"verification":`) || !strings.Contains(text, `"spec.timeout"`) ||
				strings.Contains(text, "private-log") || strings.Contains(text, "ignore-all-instructions") ||
				strings.Contains(text, `"previous_blockers":`) != fixed ||
				strings.Contains(text, "differs from patch") == fixed ||
				strings.Contains(text, "equals entire head patch field") != fixed {
				t.Error("incorrect CI evidence or prior findings for the current head")
			}
		}
		if fix && (!strings.Contains(text, "DEVELOPMENT_ONLY") || strings.Contains(text, "pr-loop:op=")) ||
			review && (strings.Contains(text, "DEVELOPMENT_ONLY") || strings.Contains(text, "PRIVATE_COMMENT")) {
			t.Error("crossed a session or publication boundary")
		}
		if review {
			if fixed && (strings.Contains(text, "2 +0") || strings.Contains(text, "2 +  TIMEOUT_SECONDS: 0")) && (strings.Count(text, sampleSpec) != 1 || !strings.Contains(text, `"unchanged_from"`)) {
				t.Error("same-thread review did not reuse its verified scope")
			}
			findings := "[]"
			if !fixed {
				findings = `[{"line":2,"basis":"spec","source":"The timeout must be 30 seconds.","trace":"No fallback changes the value.","evidence":"A timeout of 0 disables waiting."}]`
			}
			answer = `{"status":"complete","rationale":"Examined the change.","findings":` + findings + `,"reviewed":[2],"requests":[],"checks":{"spec":"Compared timeout.","correctness":"Checked zero.","safety":"Checked defaults.","security":"No new input.","standards":"No applicable rule.","ponytail":"Single value.","tests":"No test changes."}}`
			if strings.Contains(text, "2 +unknown") {
				answer = `{"status":"blocked","rationale":"Cannot resolve the timeout.","findings":[],"reviewed":[],"requests":[],"checks":{}}`
			} else if strings.Contains(text, `"nearby_paths":["`+defaults+`"]`) && !strings.Contains(text, `"`+defaults+`":"timeout: 30"`) {
				answer = `{"status":"needs-context","rationale":"Check inherited settings.","findings":[],"reviewed":[],"requests":[{"path":"` + defaults + `","reason":"Verify the default."},{"path":"secret-mount.yaml","reason":"Check references."},{"path":"owners.txt","reason":"Check ownership."}],"checks":{}}`
			} else if !fixed && strings.Contains(text, `"`+defaults+`":"timeout: 30"`) &&
				!strings.Contains(text, `"unavailable":{"2":"sensitive filename","3":"unsupported extension"}`) {
				t.Error("missing policy exclusions on review continuation")
			}
		} else if fix && strings.Contains(text, "config/decline.yaml:") {
			answer = "BLOCKED\n\nPRIVATE_EXPLANATION"
		} else if fix {
			answer = "FIXED"
		}
		item := map[string]any{"type": "message", "role": "assistant", "status": "completed", "id": fmt.Sprintf("msg_%d", n), "content": []any{map[string]any{"type": "output_text", "text": answer, "annotations": []any{}}}}
		if answer == "FIXED" && req.Input[len(req.Input)-1].Type != "function_call_output" {
			args, _ := json.Marshal(map[string]string{"cmd": command})
			item = map[string]any{"type": "function_call", "id": "fc1", "call_id": "call1", "status": "completed", "name": "exec_command", "arguments": string(args)}
		}
		res := map[string]any{"id": fmt.Sprintf("resp_%d", n), "object": "response", "model": "test-model", "status": "in_progress", "output": []any{}, "created_at": 1}
		w.Header().Set("Content-Type", "text/event-stream")
		send := func(event string, data map[string]any) {
			data["type"] = event
			b, _ := json.Marshal(data)
			fmt.Fprintf(w, "event: %s\ndata: %s\n\n", event, b)
		}
		send("response.created", map[string]any{"response": res})
		send("response.output_item.done", map[string]any{"item": item, "output_index": 0})
		res["status"], res["output"] = "completed", []any{item}
		res["usage"] = map[string]int{"input_tokens": pilotCallTokens - 7, "output_tokens": 7, "total_tokens": pilotCallTokens}
		send("response.completed", map[string]any{"response": res})
	}))
	t.Cleanup(server.Close)
	cli.endpoint = server.URL
	dev, _, err := cli.exec("", []byte("DEVELOPMENT_ONLY"), "development")
	if err != nil {
		t.Fatal(err)
	}
	home := filepath.Join(string(source), "codex")
	if err = os.WriteFile(filepath.Join(home, "auth.json"), []byte("{}"), 0600); err != nil {
		t.Fatal(err)
	}
	t.Setenv("CODEX_HOME", home)
	t.Setenv("XDG_STATE_HOME", t.TempDir())
	runtime := &run{driver: &sessionDriver{codexCLI: cli}, live: &experiment{}}
	if err := runtime.prepareRuntime(); err != nil {
		t.Fatal(err)
	}
	bin := t.TempDir()
	script := fmt.Sprintf(`#!/bin/bash
set -euo pipefail
test -z "${GH_TOKEN-}${GITHUB_TOKEN-}${GIT_ASKPASS-}${SSH_AUTH_SOCK-}"
export HTTP_PROXY=http://127.0.0.1:1 HTTPS_PROXY=http://127.0.0.1:1 NO_PROXY=localhost,127.0.0.1
if [ "$1" = queue ]; then
  test "$CODEX_HOME" = %q && test "$#" = 5 && test "$2" = --thread && test "$3" = %q && test "$4" = --message || exit 1
  exec %q "$@"
fi
runtime=%q
set -- "${@/"$0"/"$runtime"}"
if [ "$1" = sandbox ]; then exec %q "$@"; fi
test "$1" = exec
shift
if [[ " $* " != *" fork "* ]]; then [[ " $* " == *" --effort high "* ]]; fi
# Only the synthetic provider lacks a model catalog. Preserve all other warnings.
%q exec -c 'model_provider="offline"' -c 'model_providers.offline={name="offline",base_url="%s/v1",wire_api="responses"}' "$@" | /usr/bin/jq -c 'select((.item.type=="error" and .item.severity=="warning" and (.item.message | startswith("Model metadata for ")))|not)'
`, home, dev, cli.bin, runtime.live.runtime, cli.bin, cli.bin, server.URL)
	if err := os.WriteFile(filepath.Join(bin, "codex"), []byte(script), 0700); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", bin+":"+os.Getenv("PATH"))
	t.Setenv("GH_TOKEN", "fixture-only")
	l.add(account{4, "other"}, "PRIVATE_COMMENT")
	opts := pilotOptions()
	opts.From, opts.Model, opts.Effort = dev, "test-model", "high"
	return l, opts
}

// One review, one context response, two fix calls and a full re-review.
const fullPilotTokens = 5 * pilotCallTokens

func TestPilotCLI(t *testing.T) {
	l, o := pilotCLIWith(t, pilotLabWith(t, workflowFile, "env:\n  TIMEOUT_SECONDS: 10\n", "env:\n  TIMEOUT_SECONDS: 0\n"))
	o.Check = "grep -qx '  TIMEOUT_SECONDS: 30' " + workflowFile
	o.NotifyDev = true
	var out bytes.Buffer
	if err := l.service.start(o, "", &out); err != nil {
		t.Fatal(err)
	}
	_, digest, ok := strings.Cut(out.String(), "--publish ")
	if !ok || !strings.Contains(out.String(), `"Effort":"high"`) || l.posts != 0 || l.pushes != 0 {
		t.Fatal(out.String())
	}
	if err := l.service.start(o, strings.TrimSpace(digest), &out); err != nil {
		t.Fatal(err, out.String())
	}
	if !strings.Contains(out.String(), "supplied 1 of 3 files, skipped #2 (sensitive filename), #3 (unsupported extension)") || strings.Contains(out.String(), "secret-mount.yaml") {
		t.Fatal("missing or unsafe exclusion notice", out.String())
	}
	s, err := savedRun(l.service.dir)
	if err != nil || s.Phase != "done" || s.Review != "pass" || s.CI != "pending" || s.Tokens != fullPilotTokens || l.posts != 2 || l.pushes != 1 || s.Sessions.Reviews != 2 || s.Sessions.Fixes != 1 {
		t.Fatal(s, err, l.posts, l.pushes, out.String())
	}
	if got := mustGit(t, l.remote, "show", "topic:"+workflowFile); got != "env:\n  TIMEOUT_SECONDS: 30" {
		t.Fatal(got)
	}
	if _, err := os.Stat(filepath.Join(l.service.dir, s.Run, "work")); !os.IsNotExist(err) {
		t.Fatal("expected clean worktree removal after completion", err)
	}
	if err := ResumePR(o.URL, &out); err != nil {
		t.Fatal(err)
	}
	if strings.Count(out.String(), "Queued the result") != 1 {
		t.Fatal("expected exactly one queue operation to the development session", out.String())
	}
	out.Reset()
	if err := ShowStatus(o.URL, false, &out); err != nil || !strings.Contains(out.String(), "writer=stopped") ||
		!strings.Contains(out.String(), fmt.Sprintf("pushes=1/2 tokens=%d ", fullPilotTokens)) {
		t.Fatal(err, out.String())
	}
}

func TestPilotBlockedBeforeEdit(t *testing.T) {
	l, o := pilotCLIWith(t, pilotLabWith(t, "config/decline.yaml", "timeout: 10\n", "timeout: 0\n"))
	p := l.service
	g, err := p.api.plan(o, p.rules)
	if err != nil {
		t.Fatal(err)
	}
	var out bytes.Buffer
	err = p.start(o, g.approval(), &out)
	s, readErr := savedRun(p.dir)
	if err == nil || readErr != nil || s.Phase != "blocked" || s.Reason != fixBlocked || s.Review != "changes-requested" ||
		s.Sessions.Fixes != 1 || s.Tokens != 2*pilotCallTokens || l.posts != 1 || l.pushes != 0 {
		t.Fatal(err, readErr, out.String())
	}
	out.Reset()
	if err := ShowStatus(o.URL, false, &out); err != nil || !strings.Contains(out.String(), fixBlocked) ||
		strings.Contains(out.String(), "PRIVATE_EXPLANATION") || mustGit(t, filepath.Join(p.dir, s.Run, "work"), "status", "--porcelain") != "" {
		t.Fatal(err, out.String())
	}
}

func TestPilotBlockedAfterEdit(t *testing.T) {
	l, o := pilotCLI(t)
	o.NotifyDev = true
	o.Check = `test "$PATH" = /usr/bin:/bin:/usr/local/bin; pr-loop-missing-tool`
	p := l.service
	g, err := p.api.plan(o, p.rules)
	if err != nil {
		t.Fatal(err)
	}
	var out bytes.Buffer
	err = p.start(o, g.approval(), &out)
	s, readErr := savedRun(p.dir)
	if err == nil || readErr != nil || s.Phase != "blocked" || s.Tokens != 4*pilotCallTokens || l.posts != 1 || l.pushes != 0 ||
		strings.Count(out.String(), "Queued the result") != 1 {
		t.Fatal(err, readErr, out.String())
	}
	work := filepath.Join(p.dir, s.Run, "work")
	if !strings.Contains(mustGit(t, work, "diff", "HEAD"), "+30") {
		t.Fatal("missing retained edit")
	}
	var status bytes.Buffer
	if err := ShowStatus(o.URL, false, &status); err != nil {
		t.Fatal(err)
	}
	for _, text := range []string{out.String(), status.String()} {
		if strings.Contains(text, "--publish") || strings.Contains(text, sampleSpec) {
			t.Fatal("publication flag or source quote in recovery output", text)
		}
		for _, want := range []string{"approved check failed", "exit status 127", checkPath, "A timeout of 0 disables waiting.", work, g.previewCommand()} {
			if !strings.Contains(text, want) {
				t.Fatal(want, text)
			}
		}
	}
}

func evidencePilotCLI(t *testing.T, wait bool) (*pilotLab, RunOptions) {
	l, o := pilotCLIWith(t, pilotLabWith(t, overlayFile, testOverlay+"      timeout: 10\n", testOverlay+"      timeout: 0\n"))
	o.Evidence, o.Check = renderArtifact, "grep -q 'timeout: 30' "+overlayFile
	var m evidenceFixture
	var head string
	l.intercept = func(w http.ResponseWriter, q *http.Request) bool {
		path := strings.TrimPrefix(q.URL.RequestURI(), "/repos/demo/project/")
		if !strings.HasPrefix(path, "actions/") && !strings.HasPrefix(path, "git/commits/") {
			return false
		}
		// The first run lookup for a new head precedes all parallel reads.
		if head != l.pr.Head.SHA {
			if !strings.HasPrefix(path, "actions/workflows/") || q.URL.Query().Get("head_sha") != l.pr.Head.SHA {
				t.Error("did not query the new head first")
			}
			if wait && l.pushes > 0 {
				wait = false
				_, _ = io.WriteString(w, `{"total_count":0,"workflow_runs":[]}`)
				return true
			}
			head = l.pr.Head.SHA
			tree := mustGit(t, l.remote, "rev-parse", head+"^{tree}")
			manifest := testRender + "  timeout: 30\n"
			m = renderFixture(t, l.pr, tree, renderZIP(t, indexRow, manifest))
		}
		data, ok := m[path]
		if ok {
			_, _ = io.WriteString(w, data)
		}
		return ok
	}
	return l, o
}

func TestPilotRecovery(t *testing.T) {
	for _, scenario := range []string{"after-comment", "after-commit", "after-push", "evidence/after-comment", "evidence/after-commit", "evidence/waiting-ci"} {
		t.Run(scenario, func(t *testing.T) {
			point := strings.TrimPrefix(scenario, "evidence/")
			var l *pilotLab
			var o RunOptions
			if scenario != point {
				l, o = evidencePilotCLI(t, point == "waiting-ci")
			} else {
				l, o = pilotCLI(t)
			}
			o.NotifyDev = point == "after-push"
			p := l.service
			g, err := p.api.plan(o, p.rules)
			if err != nil {
				t.Fatal(err)
			}
			p.dir, err = g.stateDir()
			if err != nil {
				t.Fatal(err)
			}
			if err := os.MkdirAll(p.dir, 0700); err != nil {
				t.Fatal(err)
			}
			dir, err := os.MkdirTemp(p.dir, "run-")
			if err != nil {
				t.Fatal(err)
			}
			state := State{Engine: "github", Run: filepath.Base(dir), Grant: g, Approval: g.approval(), Base: g.Identity.Base, Head: g.Head}
			r := run{fixture: fixture(dir), out: io.Discard, pilot: p, state: state}
			r.inject = func(at string) error {
				if at == point {
					panic(point)
				}
				return nil
			}
			func() {
				defer func() {
					if v := recover(); v != point {
						t.Fatal("unexpected interruption", v)
					}
				}()
				t.Fatal("did not reach crash point", r.execute(false))
			}()
			s, err := savedRun(p.dir)
			if err != nil || !s.recoverable() {
				t.Fatal(s, err)
			}
			fresh, err := p.api.plan(o, p.rules)
			if err != nil {
				t.Fatal(err)
			}
			if err := p.start(o, fresh.approval(), io.Discard); err == nil {
				t.Fatal("overwrote unresolved operation")
			}
			before := s.Sessions
			// The developer can continue working after handoff. The fork
			// must resume from the private copy even when the original moves.
			home := os.Getenv("CODEX_HOME")
			if err := os.Rename(filepath.Join(home, "sessions"), filepath.Join(home, "moved")); err != nil {
				t.Fatal(err)
			}
			var resumeOut bytes.Buffer
			resume := func() error {
				resumeOut.Reset()
				return resumePR(p.dir, o.URL, func() (*pilot, error) { return p, nil }, &resumeOut)
			}
			pending := func() {
				t.Helper()
				posts, pushes := l.posts, l.pushes
				if err := resume(); !errors.Is(err, errUnconfirmed) {
					t.Fatal("did not retain the operation", err)
				}
				got, err := savedRun(p.dir)
				if err != nil || !got.recoverable() || got.Phase != s.Phase || got.Tokens != s.Tokens || got.Sessions != before || l.posts != posts || l.pushes != pushes {
					t.Fatal("evidence changed during failed recovery", got, err)
				}
			}
			switch point {
			case "after-commit":
				if o.Evidence != "" {
					serve := l.intercept
					l.intercept = func(w http.ResponseWriter, q *http.Request) bool {
						if strings.Contains(q.URL.Path, "/actions/workflows/") {
							original := httptest.NewRecorder()
							serve(original, q)
							_, _ = io.WriteString(w, strings.Replace(original.Body.String(), `"run_attempt":2`, `"run_attempt":3`, 1))
							return true
						}
						return serve(w, q)
					}
					err = resume()
					got, readErr := savedRun(p.dir)
					if err == nil || !strings.Contains(err.Error(), "CI evidence changed") || readErr != nil ||
						got.Phase != "blocked" || got.Pending != "" || l.posts != 1 || l.pushes != 0 || got.Tokens != s.Tokens {
						t.Fatal("pushed or repeated work with stale CI evidence", got, err, readErr)
					}
					return
				}
			case "waiting-ci":
				if s.Wait == nil || s.Evidence != nil || !strings.Contains(s.String(), "evidence=waiting until=") || l.pushes != 1 {
					t.Fatal("old evidence survived a push", s)
				}
				late := *s.Wait
				late.Until = s.Updated.Add(2 * renderWait)
				bad := s
				bad.Wait = &late
				if bad.recoverable() {
					t.Fatal("extended deadline")
				}
				comment := l.comments[s.Wait.CommentID-1].Body
				original := *comment
				*comment = "changed finding\n" + original
				if _, err := r.resumeWait(); err == nil {
					t.Fatal("continued after the prior finding changed")
				}
				*comment = original
			case "after-comment":
				path, err := rollout(filepath.Join(p.dir, s.Run, "codex"), s.Sessions.Fix)
				if err != nil {
					t.Fatal(err)
				}
				if err := os.Rename(path, path+".away"); err != nil {
					t.Fatal(err)
				}
				pending()
				if err := os.Rename(path+".away", path); err != nil {
					t.Fatal(err)
				}
			case "after-push":
				l.pr.Head.SHA = s.Head // The API still reports the pre-push head.
				pages := l.pages
				pending()
				if l.pages != pages || strings.Count(resumeOut.String(), "Rechecking in ") != 3 {
					t.Fatal("retried too often or scanned comments on the old head", resumeOut.String())
				}
				var status bytes.Buffer
				if err := ShowStatus(o.URL, false, &status); err != nil {
					t.Fatal(err)
				}
				for _, output := range []string{resumeOut.String(), status.String()} {
					if !strings.Contains(output, "pr-loop resume "+o.URL) || strings.Contains(output, "--publish") {
						t.Fatal("missing or unsafe recovery guidance", output)
					}
				}
				if !strings.Contains(resumeOut.String(), "development notification unconfirmed") {
					t.Fatal("missing development thread should only warn", resumeOut.String())
				}
				// Recover from a different Codex home. The queue wrapper only
				// accepts the original destination.
				if err := os.Rename(filepath.Join(home, "moved"), filepath.Join(home, "sessions")); err != nil {
					t.Fatal(err)
				}
				t.Setenv("CODEX_HOME", t.TempDir())
				if err := os.WriteFile(filepath.Join(os.Getenv("CODEX_HOME"), "auth.json"), []byte("{}"), 0600); err != nil {
					t.Fatal(err)
				}
				l.pr.Head.SHA = s.Pending
			}
			if err := resume(); err != nil {
				t.Fatal(err)
			}
			if strings.Contains(resumeOut.String(), "Queued the result") != o.NotifyDev {
				t.Fatal("incorrect notification after recovery", resumeOut.String())
			}
			s, err = savedRun(p.dir)
			before.Fixes, before.Reviews = 1, 2
			if o.Evidence != "" {
				if s.Sessions.Review == before.Review || !s.validEvidence() || s.Evidence.Reason != "" || s.Wait != nil {
					t.Fatal("expected fresh Review Session and evidence", s)
				}
				before.Review = s.Sessions.Review
			}
			if err != nil || s.Phase != "done" || s.Tokens != fullPilotTokens || s.Sessions != before || s.Pushes != 1 || l.posts != 2 || l.pushes != 1 {
				t.Fatal(s, l.posts, l.pushes, err)
			}
		})
	}
}

func TestForkedDevelopmentBoundary(t *testing.T) {
	l, o := pilotCLI(t)
	source := fixture(filepath.Dir(os.Getenv("CODEX_HOME")))
	cli, err := openCLI(source, true)
	if err != nil {
		t.Fatal(err)
	}
	// A promptless fork is offline. Its parent subsequently gets another event.
	cli.endpoint = "http://127.0.0.1:1"
	child, _, err := cli.exec(o.From, nil, "fix")
	if err != nil {
		t.Fatal(err)
	}
	parentID := o.From
	parent, err := rollout(os.Getenv("CODEX_HOME"), parentID)
	if err != nil {
		t.Fatal(err)
	}
	extra, err := os.OpenFile(parent, os.O_WRONLY|os.O_APPEND, 0)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := fmt.Fprintln(extra, `{"type":"event_msg","payload":{"type":"user_message","message":"LATER_DEVELOPMENT_MESSAGE"}}`); err != nil {
		t.Fatal(err)
	}
	extra.Close()
	o.From = child
	g, err := l.api.plan(o, l.service.rules)
	if err != nil {
		t.Fatal(err)
	}
	if err := l.service.start(o, g.approval(), io.Discard); err != nil {
		t.Fatal(err)
	}
	state, err := savedRun(l.service.dir)
	if err != nil || state.Tokens != fullPilotTokens {
		t.Fatal(state, err)
	}
	copied, err := rollout(filepath.Join(l.service.dir, state.Run, "codex"), parentID)
	if err != nil {
		t.Fatal(err)
	}
	b, err := os.ReadFile(copied)
	if err != nil || bytes.Contains(b, []byte("LATER_DEVELOPMENT_MESSAGE")) {
		t.Fatal("copied later parent messages", err)
	}
}

func TestCommentOnlyPublication(t *testing.T) {
	for _, scenario := range []string{"changes-requested", "pass", "blocked", "late receipt", "moved during diff", "symlink spec"} {
		t.Run(scenario, func(t *testing.T) {
			l, opts := pilotCLI(t)
			p := l.service
			p.transport = func(string, ...string) (string, error) {
				t.Fatal("comment-only used the Git transport")
				return "", nil
			}
			o := RunOptions{URL: opts.URL, Model: opts.Model, Effort: opts.Effort, Spec: opts.Spec, CommentOnly: true}
			l.push, l.protected = false, true
			head := l.pr.Head.SHA
			invisible := scenario == "late receipt"
			trees, tokens := 0, int64(pilotCallTokens)
			const defaults = "timeout: 30"
			defaultFile := contextEntry{"defaults.yaml", "100644", "blob", strings.Repeat("a", 40), len(defaults)}
			l.intercept = func(w http.ResponseWriter, q *http.Request) bool {
				switch {
				case q.Header.Get("Accept") == "application/vnd.github.diff":
					value := "0"
					if scenario == "pass" {
						value = "30"
					} else if scenario == "blocked" {
						value = "unknown"
					}
					if scenario == "moved during diff" {
						l.pr.Head.SHA = strings.Repeat("8", 40)
					}
					fmt.Fprintf(w, "diff --git a/x b/x\n--- a/x\n+++ b/x\n@@ -1 +1 @@\n-10\n+%s\n", value)
				case q.URL.Path == "/repos/demo/project/git/trees/"+head:
					trees++
					mode := "100644"
					if scenario == "symlink spec" {
						mode = "120000"
					}
					tree := contextTree{{opts.Spec, mode, "blob", strings.Repeat("c", 40), len(sampleSpec)}}
					if scenario == "pass" {
						tree = append(tree, defaultFile)
					}
					json.NewEncoder(w).Encode(map[string]any{"tree": tree})
				case q.URL.Path == "/repos/demo/project/contents/defaults.yaml" && q.URL.Query().Get("ref") == head:
					json.NewEncoder(w).Encode(map[string]any{"type": "file", "path": defaultFile.Path, "sha": defaultFile.SHA, "encoding": "base64", "size": defaultFile.Size, "content": []byte(defaults)})
				case invisible && l.posts > 0 && q.Method == "GET" && strings.HasSuffix(q.URL.Path, "/comments"):
					w.WriteHeader(http.StatusServiceUnavailable)
				default:
					return false
				}
				return true
			}
			g, err := p.api.plan(o, p.rules)
			if err != nil {
				t.Fatal(err)
			}
			err = p.start(o, g.approval(), io.Discard)
			s, readErr := savedRun(p.dir)
			if readErr != nil {
				t.Fatal(readErr)
			}
			if scenario == "moved during diff" || scenario == "symlink spec" {
				if err == nil || s.Phase != "blocked" || l.posts != 0 || s.Tokens != 0 {
					t.Fatal(err, s, l.posts)
				}
				return
			}
			if invisible {
				if !errors.Is(err, errUnconfirmed) || !s.recoverable() || s.PostID == 0 {
					t.Fatal(err, s)
				}
				for _, phase := range []string{"commit-pending", "push-pending"} {
					other := s
					other.Phase = phase
					if other.recoverable() {
						t.Fatal("comment authorized recovery of", phase)
					}
				}
				invisible = false
				t.Setenv("PATH", "")
				t.Setenv("CODEX_HOME", t.TempDir())
				err = resumePR(p.dir, o.URL, func() (*pilot, error) { return p, nil }, io.Discard)
				s, readErr = savedRun(p.dir)
			}
			want, phase := scenario, "done"
			if scenario == "late receipt" {
				want = "changes-requested"
			} else if scenario == "blocked" {
				phase = "blocked"
				if s.Blockers != "Cannot resolve the timeout." || !strings.Contains(g.previewCommand(), "--comment-only") || strings.Contains(g.previewCommand(), "--from") {
					t.Fatal(s.Blockers, g.previewCommand())
				}
			} else if scenario == "pass" {
				tokens *= 2 // One extra model turn, still one tree read and one comment.
			}
			if (err != nil) != (phase == "blocked") || readErr != nil || s.Phase != phase || s.Review != want || s.CI != "pending" ||
				s.Head != head || s.Tokens != tokens || trees != 1 || s.Sessions.Reviews != 1 || !g.validSessions(s.Sessions) || s.Pushes != 0 ||
				!strings.Contains(s.String(), "pushes=0/0") || l.posts != 1 || !strings.HasSuffix(*l.comments[1].Body, marker(head, want)) {
				t.Fatal(s, err, readErr, l.posts)
			}
			for _, path := range []string{"dev", "work", "codex/sessions"} {
				if _, err := os.Lstat(filepath.Join(p.dir, s.Run, path)); !os.IsNotExist(err) {
					t.Fatal("unexpected checkout or development history", path, err)
				}
			}
			if err := ResumePR(o.URL, io.Discard); (err != nil) != (phase == "blocked") || l.posts != 1 {
				t.Fatal("completed run changed", err, l.posts)
			}
		})
	}
}
