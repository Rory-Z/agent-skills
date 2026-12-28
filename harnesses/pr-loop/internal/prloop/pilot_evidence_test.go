package prloop

import (
	"bytes"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

func TestActionsDownloadCredentials(t *testing.T) {
	const storage = "productionresultssa7.blob.core.windows.net"
	const link = "https://" + storage + "/asset?sig=private"
	const path = "repos/demo/project/" + zipPath
	for _, tc := range []struct {
		path, location string
		twice          bool
		requests       int
	}{
		{path, link, false, 2},
		{path, link, true, 2},
		{path, "http://" + storage + "/asset?sig=private", false, 1},
		{path, "https://" + storage + ".invalid/asset?sig=private", false, 1},
		{path, "https://user@" + storage + "/asset?sig=private", false, 1},
		{path, "https://" + storage + "/asset", false, 1},
		{path, "https://" + storage + "/asset?other=private", false, 1},
		{"repos/demo/project/contents/spec.md", link, false, 0},
	} {
		n := 0
		api := newGitHubAPI("token", mockTransport(func(q *http.Request) (*http.Response, error) {
			n++
			w := httptest.NewRecorder()
			if n == 1 {
				if q.URL.Host != "api.github.com" || q.Header.Get("Authorization") != "Bearer token" {
					t.Fatal("missing credentials at GitHub")
				}
				w.Header().Set("Location", tc.location)
				w.WriteHeader(302)
			} else {
				if n != 2 || q.URL.String() != link || q.Header.Get("Authorization")+q.Header.Get("Cookie")+q.Referer() != "" {
					t.Fatal("unexpected transfer of credentials or redirect")
				}
				if tc.twice {
					w.Header().Set("Location", link)
					w.WriteHeader(302)
				}
				_, _ = w.Write([]byte{0, 255})
			}
			return w.Result(), nil
		}))
		raw, err := api.get(tc.path, "raw")
		ok := tc.requests == 2 && !tc.twice
		if n != tc.requests || (err == nil) != ok || (raw == "\x00\xff") != ok || err != nil && strings.Contains(err.Error(), "private") {
			t.Fatal("unexpected download result", n, err)
		}
	}
}

func TestEvidenceApproval(t *testing.T) {
	f := testService(t)
	p := pilot{api: f.api, rules: "rules"}
	for _, o := range []RunOptions{pilotOptions(), {URL: prURL, Model: "test-model", Spec: "spec.md", CommentOnly: true}} {
		plain, err := f.api.plan(o, p.rules)
		if err != nil {
			t.Fatal(err)
		}
		o.Evidence = renderArtifact
		var out bytes.Buffer
		if err = p.start(o, "", &out); err != nil || !strings.Contains(out.String(), renderArtifact) || strings.Contains(out.String(), plain.approval()) {
			t.Fatal(err, out.String())
		}
		if err = p.start(o, plain.approval(), io.Discard); err == nil || !strings.Contains(err.Error(), "approval does not match") || f.posts != 0 {
			t.Fatal("old grant enabled CI reads", err)
		}
	}
}

func TestEvidenceRecovery(t *testing.T) {
	f := testService(t)
	m := demoEvidence(t)
	f.pr.Files, f.pr.Additions, f.pr.Deletions = 1, 2, 0
	f.intercept = func(w http.ResponseWriter, q *http.Request) bool {
		key := strings.TrimPrefix(q.URL.RequestURI(), "/repos/demo/project/")
		if key == "pulls/7" && strings.HasSuffix(q.Header.Get("Accept"), ".diff") {
			_, _ = io.WriteString(w, renderDiff)
			return true
		}
		if data, ok := m[key]; ok && key != "pulls/7" {
			_, _ = io.WriteString(w, data)
			return true
		}
		return false
	}
	o := RunOptions{URL: prURL, Model: "test-model", Spec: "spec.md", CommentOnly: true, Evidence: renderArtifact}
	g, err := f.api.plan(o, "rules")
	if err != nil {
		t.Fatal(err)
	}
	r := run{pilot: &pilot{dir: t.TempDir(), api: f.api, pr: f.pr}, state: State{Grant: g}, out: io.Discard}
	s, err := r.observeRemote()
	if err != nil {
		t.Fatal(err)
	}
	source := r.reviewFiles(s.head)
	_, lines, err := numberChanges(renderDiff, f.pr)
	if err != nil {
		t.Fatal(err)
	}
	collect := func() {
		t.Helper()
		if err := r.collectEvidence(&source, f.pr, lines, maxVerificationBytes); err != nil {
			t.Fatal(err)
		}
	}
	collect()
	if !r.evidence.Used || !strings.Contains(r.state.String(), "evidence=used run=91 attempt=2 artifact=94") {
		t.Fatal(r.state)
	}
	r.evidence = renderEvidence{}
	if err := r.guard(s, s.head, ""); err != nil || !r.evidence.Used {
		t.Fatal("did not recover the comparison", err)
	}
	saved := *r.state.Evidence
	r.state.Evidence.Digest = strings.Repeat("1", 64)
	r.evidence = renderEvidence{}
	if err := r.guard(s, s.head, ""); err == nil {
		t.Fatal("accepted altered evidence")
	}
	r.state.Evidence = &saved
	m[runList] = strings.Replace(m[runList], `"run_attempt":2`, `"run_attempt":3`, 1)
	if _, err := r.publishReview(s, "pass", "done"); err == nil || f.posts != 0 || r.state.PostOp != "" {
		t.Fatal("posted after a rerun", err)
	}
	m[runList] = `{"total_count":0,"workflow_runs":[]}`
	collect()
	if r.evidence.Used || !r.evidence.pending || !r.state.validEvidence() || !strings.Contains(r.state.String(), "evidence=skipped") {
		t.Fatal(r.state)
	}
	r.state.Wait = &evidenceWait{Until: time.Now().Add(-time.Second)}
	collect()
	if r.evidence.Used || r.state.Wait != nil || !r.state.validEvidence() || r.state.Evidence.Reason != "CI wait expired" {
		t.Fatal(r.state)
	}
}
