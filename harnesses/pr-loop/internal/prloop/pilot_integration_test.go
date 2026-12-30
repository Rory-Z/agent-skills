//go:build codex_integration

package prloop

import (
	"encoding/json"
	"net/http"
	"os"
	"testing"
)

func TestPilotLocalTransport(t *testing.T) {
	l := newPilotLab(t)
	r, s := l.start()
	cli, err := openCLI(r.fixture, false)
	if err != nil {
		t.Fatal(err)
	}
	r.driver = &sessionDriver{codexCLI: cli}
	r.live = &experiment{}
	if err := r.prepareRuntime(); err != nil {
		t.Fatal(err)
	}
	// Git and the branch API advance before the PR endpoint.
	stale := true
	l.intercept = func(w http.ResponseWriter, q *http.Request) bool {
		if !stale || l.pushes != 1 || q.URL.Path != "/repos/demo/project/pulls/7" {
			return false
		}
		stale = false
		pr := l.pr
		pr.Head.SHA = s.head
		n := len(l.comments)
		json.NewEncoder(w).Encode(pullDetails{pr, 57, 7, &n})
		return true
	}
	if err := r.reviewLoop(s, false, fixedWorker{r}); err != nil {
		t.Fatal(err)
	}
	if stale || l.posts != 2 || l.pushes != 1 || r.state.Pushes != 1 || r.state.Review != "pass" ||
		mustGit(t, l.dev, "rev-parse", "HEAD") != s.head || mustGit(t, l.remote, "show", "topic:"+setting) != "30" {
		t.Fatal(l.posts, l.pushes, r.state)
	}
	if _, err := os.Stat(r.work()); err != nil {
		t.Fatal("worktree removed before durable completion", err)
	}
}
