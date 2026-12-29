//go:build replay

package prloop

import (
	"encoding/json"
	"fmt"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// Exercise the publication path without connecting to GitHub. Both arms
// fork the same fresh handoff. Only the private Git remote differs.
func TestReplayPublicationModel(t *testing.T) {
	path, model := os.Getenv("PR_LOOP_PILOT_SNAPSHOT"), os.Getenv("PR_LOOP_MODEL")
	if path == "" || model == "" {
		t.Skip("set PR_LOOP_PILOT_SNAPSHOT and PR_LOOP_MODEL for a quota-consuming publication replay")
	}
	var input struct {
		snapshotReplay
		Spec string
	}
	if !filepath.IsAbs(path) || readJSON(path, &input) != nil || !validPath(input.Spec) || !validPath(input.Path) ||
		input.Spec == input.Path || strings.HasSuffix(input.Path, "AGENTS.md") {
		t.Fatal("expected an absolute snapshot path, Spec and separate permitted repair path")
	}
	rules, err := pilotRules()
	if err != nil {
		t.Fatal(err)
	}
	fault := fixture(t.TempDir())
	_, injected, originalTree := input.seed(t, fault)
	pr := input.PR
	spec := mustGit(t, input.Repo, "rev-parse", pr.Head.SHA+":"+input.Spec)
	entry := mustGit(t, input.Repo, "ls-tree", pr.Head.SHA, "--", input.Spec)
	if !strings.HasPrefix(entry, "100644 blob ") && !strings.HasPrefix(entry, "100755 blob ") {
		t.Fatal("expected a regular Spec")
	}
	reference, err := gitRaw(input.Repo, "show", pr.Head.SHA+":"+input.Path)
	if err != nil || reference == "" {
		t.Fatal("expected a nonempty reference file", err)
	}
	// Only the validator knows the original bytes. The reference commit is
	// never imported into the fault's history.
	check := fmt.Sprintf("printf '%%s\\n' '%s  %s' | sha256sum -c -", bodyDigest(reference), input.Path)
	clean := filepath.Join(t.TempDir(), "original.git")
	mustGit(t, filepath.Dir(clean), "init", "--bare", "--template=", clean)
	mustGit(t, clean, "fetch", "--no-tags", "--no-recurse-submodules", input.Repo, pr.Base.SHA+":refs/heads/main", pr.Head.SHA+":refs/heads/topic")

	f := modelFixture(t)
	mustGit(t, string(f), "init", "--template=", "-b", "main", "dev")
	live, err := newExperiment(model, experimentCase{})
	if err != nil {
		t.Fatal(err)
	}
	cli, err := openCLI(f, false)
	if err != nil {
		t.Fatal(err)
	}
	cli.live = live
	r := run{driver: &sessionDriver{codexCLI: cli}, live: live}
	if err := r.prepareRuntime(); err != nil {
		t.Fatal(err)
	}
	dev, answer, err := cli.exec("", []byte("Synthetic development handoff. Preserve the PR scope and unrelated files. Make only necessary changes for confirmed blocking findings. Never deploy, use Git, or run repository scripts. No tools now. Reply only READY."), "development")
	if err != nil || answer != "READY" {
		t.Fatal("could not prepare development history", err)
	}
	home := filepath.Join(string(f), "codex")
	link := filepath.Join(home, "auth.json")
	if err := os.Symlink(live.auth, link); err != nil {
		t.Fatal(err)
	}
	defer os.Remove(link)
	t.Setenv("CODEX_HOME", home)

	for _, tc := range []struct {
		name, remote, head string
		fixes              int
	}{{"original", clean, pr.Head.SHA, 0}, {"fault", fault.remote(), injected, 1}} {
		t.Run(tc.name, func(t *testing.T) {
			t.Setenv("XDG_STATE_HOME", filepath.Join(string(f), tc.name))
			l := &pilotLab{fakeGitHub: testService(t), remote: tc.remote}
			l.pr.Title, l.pr.Body = pr.Title, pr.Body
			l.pr.Files, l.pr.Additions, l.pr.Deletions = pr.Files, pr.Additions, pr.Deletions
			l.pr.Base.SHA, l.pr.Head.SHA = pr.Base.SHA, tc.head
			l.bindLocalGit()
			l.service.rules = rules
			l.intercept = func(w http.ResponseWriter, q *http.Request) bool {
				if q.Method != "GET" || q.URL.Path != "/repos/demo/project/contents/"+input.Spec || q.URL.Query().Get("ref") != tc.head {
					return false
				}
				body, err := gitRaw(tc.remote, "cat-file", "blob", spec)
				if err != nil {
					t.Fatal(err)
				}
				json.NewEncoder(w).Encode(map[string]any{"type": "file", "path": input.Spec, "sha": spec, "encoding": "base64", "content": []byte(body), "size": len(body)})
				return true
			}
			opts := RunOptions{URL: prURL, From: dev, Model: model, Spec: input.Spec, Check: check}
			g, err := l.api.plan(opts, rules)
			if err != nil {
				t.Fatal(err)
			}
			start := time.Now()
			err = l.service.start(opts, g.approval(), os.Stdout)
			s, readErr := savedRun(l.service.dir)
			t.Logf("elapsed=%s tokens=%d reviews=%d fixes=%d posts=%d pushes=%d", time.Since(start), s.Tokens, s.Sessions.Reviews, s.Sessions.Fixes, l.posts, l.pushes)
			if saveErr := saveJSON(filepath.Join(string(f), tc.name), "comments.json", l.comments); saveErr != nil {
				t.Fatal(saveErr)
			}
			if err != nil || readErr != nil || s.Phase != "done" || s.Review != "pass" || !g.validSessions(s.Sessions) ||
				s.Sessions.Reviews != tc.fixes+1 || s.Sessions.Fixes != tc.fixes || s.Pushes != tc.fixes || l.posts != tc.fixes+1 || l.pushes != tc.fixes {
				t.Fatal("unexpected review or fix result", err, readErr)
			}
			if tc.fixes == 1 {
				body := *l.comments[0].Body
				blocking, _, _ := strings.Cut(body, advisorySection)
				if !strings.HasSuffix(body, marker(tc.head, "changes-requested")) || !strings.Contains(blocking, fmt.Sprintf("- %s:%d ", input.Path, input.Line)) ||
					strings.Count(blocking, "\n- ") != 1 || mustGit(t, tc.remote, "rev-parse", "topic^") != tc.head {
					t.Fatal("expected only the injected finding and its direct repair")
				}
			}
			if mustGit(t, tc.remote, "rev-parse", "topic") != s.Head || !strings.HasSuffix(*l.comments[tc.fixes].Body, marker(s.Head, "pass")) ||
				mustGit(t, tc.remote, "rev-parse", "topic^{tree}") != originalTree || mustGit(t, tc.remote, "rev-parse", "main") != pr.Base.SHA {
				t.Fatal("missing pass or original tree was not restored")
			}
			t.Log("verified tree", originalTree)
		})
	}
}
