package prloop

import (
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

type pilotLab struct {
	*fakeGitHub
	service     *pilot
	remote, dev string
	pushes      int
}

func newPilotLab(t *testing.T) *pilotLab {
	return pilotLabWith(t, setting, "10\n", "0\n")
}

func pilotLabWith(t *testing.T, path, base, head string) *pilotLab {
	t.Helper()
	l := &pilotLab{fakeGitHub: testService(t), dev: t.TempDir(), remote: filepath.Join(t.TempDir(), "remote.git")}
	mustGit(t, l.dev, "init", "--template=", "-b", "main")
	write := func(path, body string) {
		if err := os.MkdirAll(filepath.Dir(filepath.Join(l.dev, path)), 0755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(l.dev, path), []byte(body), 0644); err != nil {
			t.Fatal(err)
		}
		mustGit(t, l.dev, "add", "--", path)
	}
	write("spec.md", sampleSpec)
	write(filepath.Join(filepath.Dir(path), "defaults.yaml"), "timeout: 30")
	write(path, base)
	mustGit(t, l.dev, "commit", "-m", "chore: prepare fixture")
	l.pr.Base.SHA = mustGit(t, l.dev, "rev-parse", "HEAD")
	mustGit(t, l.dev, "switch", "-c", "topic")
	write(path, head)
	mustGit(t, l.dev, "commit", "-m", "feat: change timeout")
	l.pr.Head.SHA = mustGit(t, l.dev, "rev-parse", "HEAD")
	l.pr.Files, l.pr.Additions, l.pr.Deletions = 1, 1, 1
	mustGit(t, l.dev, "clone", "--template=", "--bare", "--no-local", ".", l.remote)
	l.bindLocalGit()
	return l
}

func (l *pilotLab) bindLocalGit() {
	t := l.t
	l.service = &pilot{api: l.api, dir: t.TempDir(), rules: "rules", transport: func(dir string, args ...string) (string, error) {
		i := slices.Index(args, "https://github.com/demo/project.git")
		if i < 0 {
			t.Fatal("unexpected Git destination", args)
		}
		args[i] = l.remote
		pushing := slices.Contains(args, "push")
		if pushing {
			l.pushes++
		}
		data, err := git(dir, args...)
		if pushing && err == nil {
			l.pr.Head.SHA = mustGit(t, l.remote, "rev-parse", "topic")
		}
		return data, err
	}}
}

func (l *pilotLab) start() (*run, snapshot) {
	t := l.t
	t.Helper()
	g, err := l.api.plan(pilotOptions(), l.service.rules)
	if err != nil {
		t.Fatal(err)
	}
	f := fixture(t.TempDir())
	r := &run{fixture: f, pilot: l.service, out: io.Discard, state: State{Engine: "github", Grant: g, Approval: g.approval()}, inject: func(string) error { return nil }}
	if err := r.checkout(); err != nil {
		t.Fatal(err)
	}
	s, err := r.observeRemote()
	if err != nil || !g.matches(s.result) {
		t.Fatal(s, err)
	}
	return r, s
}

func TestRemotePublicationGuards(t *testing.T) {
	for _, event := range []string{"account", "title", "ref", "base", "permission", "review", "crossing", "after post", "lost reply", "denied"} {
		t.Run(event, func(t *testing.T) {
			l := newPilotLab(t)
			r, s := l.start()
			switch event {
			case "account":
				l.account = account{3, "other"}
			case "title":
				l.pr.Title = "changed"
			case "ref":
				l.pr.Base.Ref = "different"
			case "base":
				l.pr.Base.SHA = l.pr.Head.SHA
			case "permission":
				l.push = false
			case "review":
				l.add(l.account, marker(s.head, "blocked"))
			case "crossing":
				l.change = func(f *fakeGitHub, q *http.Request) {
					if q.Method == "POST" {
						f.add(f.account, marker(s.head, "blocked"))
					}
				}
			case "after post":
				r.inject = func(string) error { l.pr.State = "closed"; return nil }
			case "denied":
				l.intercept = func(w http.ResponseWriter, q *http.Request) bool {
					if q.Method != http.MethodPost {
						return false
					}
					w.WriteHeader(http.StatusForbidden)
					return true
				}
			case "lost reply":
				normal := l.api.client.Transport
				l.api.client.Transport = mockTransport(func(q *http.Request) (*http.Response, error) {
					res, err := normal.RoundTrip(q)
					if q.Method == "POST" {
						res.Body.Close()
						return nil, errors.New("response lost")
					}
					return res, err
				})
			}
			got, err := r.publishReview(s, "changes-requested", finding)
			if event == "denied" && r.state.PostOp != "" {
				t.Fatal("a refused request is not an outstanding operation")
			}
			wantPosts := 0
			if event == "after post" || event == "crossing" || event == "lost reply" {
				wantPosts = 1
			}
			if (err == nil) != (event == "lost reply") || l.posts != wantPosts || l.pushes != 0 || err == nil && got.result.ID != 1 {
				t.Fatal(got, err, l.posts)
			}
		})
	}
}

func TestPushConfirmationRejectsUnexpectedChanges(t *testing.T) {
	for _, event := range []string{"third head", "base", "publisher", "protected", "unavailable"} {
		t.Run(event, func(t *testing.T) {
			l := newPilotLab(t)
			r, s := l.start()
			r.state.Pending = testMerge
			branch := r.state.Pending
			switch event {
			case "third head":
				branch = s.base
			case "base":
				l.pr.Base.SHA = s.head
			case "publisher":
				l.account = account{3, "other"}
			}
			reads := 0
			l.intercept = func(w http.ResponseWriter, q *http.Request) bool {
				if q.URL.Path != "/repos/demo/project/branches/topic" {
					return false
				}
				reads++
				if event == "unavailable" {
					w.WriteHeader(http.StatusServiceUnavailable)
				} else {
					fmt.Fprintf(w, `{"name":"topic","protected":%t,"commit":{"sha":"%s"}}`, event == "protected", branch)
				}
				return true
			}
			if _, err := r.confirmPush(); err == nil || reads != 1 || r.state.Pending != testMerge ||
				r.state.Head != s.head || r.state.Pushes != 0 || l.posts != 0 || l.pushes != 0 {
				t.Fatal("unexpected retry or confirmation", err, reads, r.state)
			}
		})
	}
}

func TestCandidateTreeScope(t *testing.T) {
	l := newPilotLab(t)
	r, s := l.start()
	if err := r.mockFix(false); err != nil {
		t.Fatal(err)
	}
	// The fix extracts a helper and moves an existing file outside the PR diff.
	if err := os.Mkdir(filepath.Join(r.work(), "shared"), 0755); err != nil {
		t.Fatal(err)
	}
	if err := os.Rename(filepath.Join(r.work(), "defaults.yaml"), filepath.Join(r.work(), "shared/defaults.yaml")); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(r.work(), "shared/helper.go"), []byte("package shared\n"), 0644); err != nil {
		t.Fatal(err)
	}
	paths, err := r.candidate(s.head)
	slices.Sort(paths)
	if err != nil || !slices.Equal(paths, []string{"defaults.yaml", "shared/defaults.yaml", "shared/helper.go", setting}) {
		t.Fatal(err, paths)
	}
	mustGit(t, r.work(), append([]string{"add", "--"}, paths...)...)
	tree := mustGit(t, r.work(), "write-tree")
	staged, err := r.checkTree(s.head, tree)
	if err != nil {
		t.Fatal(err)
	}
	if err := r.guard(s, s.head, staged); err != nil {
		t.Fatal(err)
	}
	// Re-review sees one move, one new file and one modified file.
	diff := mustGit(t, r.work(), "diff", "--find-renames", s.base, tree)
	_, lines, err := numberChanges(diff, prInfo{Files: 3, Additions: 2, Deletions: 1})
	if err != nil || lines[1].path != "defaults.yaml" || lines[2].path != "shared/defaults.yaml" ||
		coveredFiles([]int{2, 3, 5}, lines, 3) == nil || coveredFiles([]int{1, 2, 3}, lines, 3) != nil {
		t.Fatal("cannot re-review the complete refactor", err, lines)
	}
	mustGit(t, r.work(), "update-index", "--chmod=+x", setting)
	if _, err := r.checkTree(s.head, mustGit(t, r.work(), "write-tree")); err == nil {
		t.Fatal("accepted file mode change")
	}
	mustGit(t, r.work(), "update-index", "--chmod=-x", setting)
	if err := os.WriteFile(filepath.Join(r.work(), "shared/AGENTS.md"), []byte("scope"), 0644); err != nil {
		t.Fatal(err)
	}
	mustGit(t, r.work(), "add", "shared/AGENTS.md")
	if _, err := r.checkTree(s.head, mustGit(t, r.work(), "write-tree")); err == nil {
		t.Fatal("accepted changed repository instructions")
	}
}

func TestProtectedFixPaths(t *testing.T) {
	l := newPilotLab(t)
	r, s := l.start()
	for _, path := range []string{
		"spec.md", "src/AGENTS.md", "CONTRIBUTING.md", "CONTEXT.md", "CONTEXT-MAP.md",
		".github/workflows/test.yml", "src/.env", "Jenkinsfile", "config/secret-prod.yaml",
		"config/server.json.vault", "id_rsa", "prod.key", "cert.PEM", "config.tfstate",
	} {
		file := filepath.Join(r.work(), path)
		if err := os.MkdirAll(filepath.Dir(file), 0755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(file, []byte("changed\n"), 0644); err != nil {
			t.Fatal(err)
		}
		if _, err := r.candidate(s.head); err == nil {
			t.Error("accepted protected path", path)
		}
		mustGit(t, r.work(), "add", "--", path)
		if _, err := r.checkTree(s.head, mustGit(t, r.work(), "write-tree")); err == nil {
			t.Error("accepted protected path in staged tree", path)
		}
		mustGit(t, r.work(), "reset", "--hard", s.head)
	}
	if err := os.Rename(filepath.Join(r.work(), "spec.md"), filepath.Join(r.work(), "readme.md")); err != nil {
		t.Fatal(err)
	}
	if _, err := r.candidate(s.head); err == nil {
		t.Fatal("moved protected file")
	}
}

func TestUnreviewableFixFiles(t *testing.T) {
	l := newPilotLab(t)
	r, s := l.start()
	for _, content := range []string{"binary\x00data", "invalid\xfftext", "key=sk-" + strings.Repeat("x", 36)} {
		if err := os.WriteFile(filepath.Join(r.work(), "new.txt"), []byte(content), 0644); err != nil {
			t.Fatal(err)
		}
		mustGit(t, r.work(), "add", "--", "new.txt")
		if _, err := r.checkTree(s.head, mustGit(t, r.work(), "write-tree")); err == nil {
			t.Error("accepted a file the next review cannot read")
		}
	}
	mustGit(t, r.work(), "update-index", "--add", "--cacheinfo", "160000,"+s.head+",nested")
	mustGit(t, r.work(), "restore", "--staged", "new.txt")
	if _, err := r.checkTree(s.head, mustGit(t, r.work(), "write-tree")); err == nil {
		t.Fatal("accepted a submodule")
	}
}

type fixedWorker struct{ *run }

func (w fixedWorker) reviewHead(head, diff string) (string, string, error) {
	if !strings.Contains(diff, "+30") {
		return "changes-requested", finding, nil
	}
	return "pass", "LGTM", nil
}
func (w fixedWorker) runFix(s snapshot, _ string) error {
	if strings.Contains(s.result.Body, "pr-loop:op=") {
		return errors.New("unexpected tag")
	}
	return w.mockFix(false)
}

func TestChangedRefsStopBeforeHandoff(t *testing.T) {
	t.Setenv("XDG_STATE_HOME", t.TempDir())
	l := newPilotLab(t)
	o := pilotOptions()
	l.pr.Head.SHA = testMerge // The API and the fetched Git branch disagree.
	g, err := l.api.plan(o, l.service.rules)
	if err != nil {
		t.Fatal(err)
	}
	var previous string
	for range 2 {
		if err := l.service.start(o, g.approval(), io.Discard); err == nil || !strings.Contains(err.Error(), "different refs") {
			t.Fatal(err)
		}
		s, err := savedRun(l.service.dir)
		if err != nil || s.Phase != "blocked" || s.Sessions != (Sessions{}) || l.posts != 0 || l.pushes != 0 {
			t.Fatal(s, err)
		}
		if previous != "" {
			var archive State
			if err := readJSON(filepath.Join(l.service.dir, previous, "state.json"), &archive); err != nil || archive.Run != previous || s.Run == previous {
				t.Fatal("prior run was not preserved", err)
			}
		}
		previous = s.Run
	}
}

func TestGitCredentialBoundary(t *testing.T) {
	bin := t.TempDir()
	script := `#!/bin/sh
set -eu
test "$GIT_ALLOW_PROTOCOL" = https
test "$GIT_CONFIG_GLOBAL" = /dev/null
test "$GIT_CONFIG_KEY_0" = http.https://github.com/.extraHeader
test "$GIT_CONFIG_VALUE_0" = "Authorization: Basic $(printf 'x-access-token:private-test-token' | base64)"
test "$GIT_CONFIG_KEY_1=$GIT_CONFIG_VALUE_1" = http.followRedirects=false
test "$GIT_CONFIG_KEY_2=$GIT_CONFIG_VALUE_2" = credential.helper=
test -z "${GH_TOKEN-}${GIT_TRACE-}${GIT_ASKPASS-}${SSH_AUTH_SOCK-}"
case "$*" in *private-test-token*) exit 1 ;; esac
case "$*" in
  *ls-remote*) echo ok ;;
  *) echo "$GIT_CONFIG_VALUE_0" >&2; exit 1 ;;
esac`
	if err := os.WriteFile(filepath.Join(bin, "git"), []byte(script), 0700); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", bin+":/usr/bin:/bin")
	for _, key := range []string{"GH_TOKEN", "GIT_TRACE", "GIT_ASKPASS", "SSH_AUTH_SOCK"} {
		t.Setenv(key, "must-not-inherit")
	}
	api := testService(t).api
	if out, err := api.git(bin, "ls-remote", "https://github.com/demo/project.git"); err != nil || out != "ok" {
		t.Fatal(out, err)
	}
	if out, err := api.git(bin, "push"); err == nil || out != "" || strings.Contains(err.Error(), "Authorization") {
		t.Fatal("unexpected Git output or disclosed credentials")
	}
}
