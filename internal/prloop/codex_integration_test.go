//go:build codex_integration

package prloop

import (
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"sync"
	"testing"
	"time"
)

// Check the environment observed at exec, with only synthetic credentials.
func TestCodexScopeAndEnvironment(t *testing.T) {
	bin, err := exec.LookPath("codex")
	if err != nil {
		t.Fatal(err)
	}
	dir := t.TempDir()
	wrapper := filepath.Join(dir, "codex")
	if err := os.Symlink(bin, wrapper+".real"); err != nil {
		t.Fatal(err)
	}
	script := `#!/bin/sh
set -eu
test "$HOME" = "$CODEX_HOME"
case "$PWD" in
  */review)
    test "$CODEX_HOME" = "$(dirname "$PWD")/review-codex"
    test "$4" = read-only
    test ! -e timeout-seconds.txt ;;
  */dev)
    test "$4" = read-only
    test -d .git ;;
  */work)
    test "$CODEX_HOME" = "$(dirname "$PWD")/codex"
    test "$4" = workspace-write
    test -f .git
    test -f timeout-seconds.txt ;;
  *) exit 1 ;;
esac
test -z "${GH_TOKEN-}${GITHUB_TOKEN-}${OPENAI_API_KEY-}${GIT_ASKPASS-}${SSH_AUTH_SOCK-}"
exec "$0.real" "$@"
`
	if err := os.WriteFile(wrapper, []byte(script), 0700); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", dir+":"+os.Getenv("PATH"))
	for _, key := range []string{"GH_TOKEN", "GITHUB_TOKEN", "OPENAI_API_KEY", "GIT_ASKPASS", "SSH_AUTH_SOCK", "CODEX_HOME"} {
		t.Setenv(key, "fixture-only")
	}
	f, s := playDemo(t, "scope", "checkout changed", true)
	if !s.Sessions.valid() || s.Sessions.Fixes != 1 {
		t.Fatal(s)
	}
	if err := f.checkWork(s.Head, " M "+setting+"\n?? README.md"); err != nil {
		t.Fatal(err)
	}
}

func TestCodexFirstPassDoesNotCallFix(t *testing.T) {
	_, s := playDemo(t, "pass", "", true)
	if !s.Sessions.valid() || s.Sessions.Reviews != 1 || s.Sessions.Fixes != 0 || s.Review != "pass" {
		t.Fatal(s)
	}
}

func TestCodexReopenFixSession(t *testing.T) {
	f, s := playDemo(t, "head-before-push", "remote refs changed", true)
	// Reopen the same home with a fresh loopback provider. Probe only
	// conversation continuity, without applying edits or publishing a result.
	cli, err := openCLI(f, true)
	if err != nil {
		t.Fatal(err)
	}
	driver := sessionDriver{codexCLI: cli}
	server := driver.model.start()
	defer server.Close()
	driver.endpoint = server.URL
	thread, _, err := driver.turn(s.Sessions.Fix, prompt{Task: "probe"}, "development", "fix")
	if err != nil || thread != s.Sessions.Fix {
		t.Fatalf("lost Fix Session history: %q %v", thread, err)
	}
}

// Hold a development turn open at the provider while the harness forks it.
// A later developer message must not be visible in the fork.
func TestCodexForkDuringActiveDevelopment(t *testing.T) {
	f := fixture(t.TempDir())
	if err := f.init(false); err != nil {
		t.Fatal(err)
	}
	cli, err := openCLI(f, false)
	if err != nil {
		t.Fatal(err)
	}
	driver := &sessionDriver{codexCLI: cli}
	arrived, release := make(chan struct{}), make(chan struct{})
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
		rec := httptest.NewRecorder()
		driver.model.serve(rec, req)
		if driver.model.requests.Load() == 2 && req.Method == http.MethodPost {
			close(arrived)
			select {
			case <-release:
			case <-req.Context().Done():
				return
			}
		}
		w.Header().Set("Content-Type", rec.Header().Get("Content-Type"))
		w.WriteHeader(rec.Code)
		_, _ = w.Write(rec.Body.Bytes())
	}))
	defer server.Close()
	unblock := sync.OnceFunc(func() { close(release) })
	defer unblock()
	driver.endpoint = server.URL
	dev, _, err := driver.turn("", prompt{Task: "development"})
	if err != nil {
		t.Fatal(err)
	}
	done := make(chan error, 1)
	go func() {
		_, _, err := driver.turn(dev, prompt{Task: "handoff"}, "development")
		done <- err
	}()
	select {
	case <-arrived:
	case err := <-done:
		t.Fatalf("development turn ended before fork: %v", err)
	case <-time.After(10 * time.Second):
		t.Fatal("timed out waiting for development request")
	}
	r := run{fixture: f, driver: driver, out: io.Discard}
	if err := r.forkFrom(dev); err != nil {
		t.Fatal(err)
	}
	if err := r.forkFrom(dev); err == nil {
		t.Fatal("allowed a second fork")
	}
	unblock()
	if err := <-done; err != nil {
		t.Fatal(err)
	}
	if _, _, err := driver.turn(dev, prompt{Task: "after-handoff"}, "development", "handoff"); err != nil {
		t.Fatal(err)
	}
	if _, _, err := driver.turn(r.state.Sessions.Fix, prompt{Task: "probe"}, "development", "handoff"); err != nil {
		t.Fatal(err)
	}
}

// Exercise the live preflight and regression test without a login or model.
// The harness must reject the unchanged buggy file even if a worker says FIXED.
func TestExperimentSandboxAndRegression(t *testing.T) {
	f := fixture(t.TempDir())
	if err := f.initPage(false); err != nil {
		t.Fatal(err)
	}
	cli, err := openCLI(f, false)
	if err != nil {
		t.Fatal(err)
	}
	r := run{fixture: f, live: &experiment{experimentCase: pagination}, driver: &sessionDriver{codexCLI: cli}, out: io.Discard}
	if err := r.prepareExperiment(); err != nil {
		t.Fatal(err)
	}
	if err := r.checkSource(true); err == nil || r.live.blob != "" {
		t.Fatal("accepted the unchanged defect")
	}
}
