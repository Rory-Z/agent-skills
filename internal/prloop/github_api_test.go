package prloop

import (
	"bytes"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"testing"
)

type mockTransport func(*http.Request) (*http.Response, error)

func (fn mockTransport) RoundTrip(r *http.Request) (*http.Response, error) { return fn(r) }

const sampleSpec = "The timeout must be 30 seconds."
const sampleThread = "11111111-2222-3333-4444-555555555555"

func pilotOptions() RunOptions {
	return RunOptions{URL: prURL, From: sampleThread, Model: "test-model", Spec: "spec.md", Allow: []string{setting}, Check: `test "$(cat timeout-seconds.txt)" = 30`}
}

type fakeGitHub struct {
	t                   *testing.T
	api                 *githubAPI
	pr                  prInfo
	account             account
	comments            []issueComment
	push                bool
	protected           bool
	posts, pages, pulls int
	change              func(*fakeGitHub, *http.Request)
	intercept           func(http.ResponseWriter, *http.Request) bool
}

func testService(t *testing.T) *fakeGitHub {
	f := &fakeGitHub{t: t, pr: openPR(), push: true, account: account{1, "operator"}, comments: []issueComment{}}
	f.pr.Head.Repo.ID, f.pr.Base.Repo.ID = 17, 17
	f.api = newGitHubAPI("private-test-token", mockTransport(func(r *http.Request) (*http.Response, error) {
		w := httptest.NewRecorder()
		f.ServeHTTP(w, r)
		return w.Result(), nil
	}))
	return f
}

func (f *fakeGitHub) add(who account, body string) issueComment {
	id := len(f.comments) + 1
	c := issueComment{ID: id, User: who, Body: &body, IssueURL: "https://api.github.com/repos/demo/project/issues/7", URL: fmt.Sprintf("%s#issuecomment-%d", prURL, id)}
	f.comments = append(f.comments, c)
	return c
}

func (f *fakeGitHub) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	if r.URL.Host != "api.github.com" || r.URL.Scheme != "https" || r.Header.Get("Authorization") != "Bearer private-test-token" {
		f.t.Errorf("request escaped the fixed GitHub transport")
		http.Error(w, "denied", 403)
		return
	}
	if f.change != nil {
		f.change(f, r)
	}
	if f.intercept != nil && f.intercept(w, r) {
		return
	}
	send := func(v any) {
		if err := json.NewEncoder(w).Encode(v); err != nil {
			f.t.Error(err)
		}
	}
	switch r.Method + " " + r.URL.Path {
	case "GET /user":
		send(f.account)
	case "GET /users/second":
		send(account{2, "second"})
	case "GET /repos/demo/project":
		send(map[string]any{"full_name": "demo/project", "id": 17, "default_branch": "main", "permissions": map[string]bool{"push": f.push}, "clone_url": "https://github.com/demo/project.git"})
	case "GET /repos/demo/project/pulls/7":
		f.pulls++
		n := len(f.comments)
		send(pullDetails{f.pr, 57, 7, &n})
	case "GET /repos/demo/project/branches/topic":
		send(map[string]any{"name": "topic", "protected": f.protected, "commit": map[string]string{"sha": f.pr.Head.SHA}})
	case "GET /repos/demo/project/branches/main":
		send(map[string]any{"name": "main", "protected": true, "commit": map[string]string{"sha": f.pr.Base.SHA}})
	case "GET /repos/demo/project/contents/spec.md":
		if r.URL.Query().Get("ref") != f.pr.Head.SHA {
			f.t.Error("unpinned spec")
		}
		send(map[string]any{"type": "file", "path": "spec.md", "sha": strings.Repeat("c", 40), "encoding": "base64", "size": len(sampleSpec), "content": []byte(sampleSpec)})
	case "GET /repos/demo/project/issues/7/comments":
		f.pages++
		p, _ := strconv.Atoi(r.URL.Query().Get("page"))
		start := (p - 1) * 100
		if p < 1 || r.URL.Query().Get("per_page") != "100" || start > len(f.comments) {
			http.Error(w, "invalid page", 400)
			return
		}
		end := min(len(f.comments), start+100)
		if end < len(f.comments) {
			w.Header().Set("Link", `<https://example.invalid/do-not-follow>; rel="next"`)
		}
		send(f.comments[start:end])
	case "POST /repos/demo/project/issues/7/comments":
		f.posts++
		var v map[string]string
		if r.Header.Get("Content-Type") != "application/json" || json.NewDecoder(r.Body).Decode(&v) != nil || len(v) != 1 || v["body"] == "" {
			http.Error(w, "bad body", 400)
			return
		}
		w.WriteHeader(201)
		send(f.add(f.account, v["body"]))
	case "GET /repos/demo/project/commits/" + f.pr.Head.SHA + "/check-runs":
		send(map[string]any{"total_count": 0, "check_runs": []any{}})
	case "GET /repos/demo/project/commits/" + f.pr.Head.SHA + "/status":
		send(map[string]any{"total_count": 1, "state": "pending", "sha": f.pr.Head.SHA})
	default:
		f.t.Errorf("unexpected request %s %s", r.Method, r.URL.Path)
		http.Error(w, "unexpected", 404)
	}
}

func TestCommentOnlyPlan(t *testing.T) {
	t.Setenv("XDG_STATE_HOME", t.TempDir())
	f := testService(t)
	p := pilot{api: f.api, rules: "rules"}
	fix := pilotOptions()
	o := RunOptions{URL: fix.URL, Model: fix.Model, Spec: fix.Spec, CommentOnly: true}
	g, err := p.api.plan(o, p.rules)
	if err != nil || !g.CommentOnly || g.Identity.CloneURL != "" {
		t.Fatal(g, err)
	}
	if err := p.start(fix, g.approval(), io.Discard); err == nil || !strings.Contains(err.Error(), "approval does not match") {
		t.Fatal("a comment approval enabled a fix", err)
	}
	for _, field := range []string{"from", "allow", "check"} {
		bad := o
		switch field {
		case "from":
			bad.From = fix.From
		case "allow":
			bad.Allow = fix.Allow
		case "check":
			bad.Check = fix.Check
		}
		if _, err := bad.validate(); err == nil {
			t.Fatal("accepted fix option", field)
		}
	}
	f.push, f.protected = false, true
	var out bytes.Buffer
	if err := p.start(o, "", &out); err != nil || f.posts != 0 || !strings.Contains(out.String(), "Maximum 0 pushes") ||
		!strings.Contains(out.String(), "--publish "+g.approval()) {
		t.Fatal(out.String(), err)
	}
}

func TestPublicationPlan(t *testing.T) {
	f := testService(t)
	opts := pilotOptions()
	opts.Trusted = []string{"second"}
	f.add(f.account, marker(f.pr.Head.SHA, "blocked"))
	for range 199 {
		f.add(account{3, "observer"}, "ordinary comment")
	}
	c := f.add(account{2, "second"}, marker(f.pr.Head.SHA, "changes-requested"))
	f.add(account{3, "observer"}, marker(f.pr.Head.SHA, "pass"))
	f.add(f.account, marker(f.pr.Base.SHA, "pass"))
	f.add(f.account, marker(f.pr.Head.SHA, "pass")+"\nquoted")
	g, err := f.api.plan(opts, "rules")
	if err != nil || g.PriorID != 201 || g.PriorAuthor != "second" || f.pages != 3 || f.posts != 0 || g.PriorDigest != bodyDigest(*c.Body) {
		t.Fatal(g, err, f.pages, f.posts)
	}
	old := g.approval()
	*c.Body = "edited\n" + *c.Body
	newPlan, err := f.api.plan(opts, "rules")
	if err != nil || old == newPlan.approval() {
		t.Fatal("approval survived edit", err)
	}
}

func TestPreviewMovedBase(t *testing.T) {
	f := testService(t)
	f.intercept = func(w http.ResponseWriter, r *http.Request) bool {
		if !strings.HasSuffix(r.URL.Path, "/branches/main") {
			return false
		}
		_, _ = fmt.Fprintf(w, `{"name":"main","commit":{"sha":"%s"}}`, testMerge)
		return true
	}
	p := pilot{api: f.api, rules: "rules"}
	o := pilotOptions()
	var out bytes.Buffer
	if err := p.start(o, "", &out); err == nil || !strings.Contains(err.Error(), "PR base") || out.Len() != 0 {
		t.Fatal("issued an unusable approval", err, out.String())
	}
	o = RunOptions{URL: o.URL, Model: o.Model, Spec: o.Spec, CommentOnly: true, Evidence: renderArtifact}
	if err := p.start(o, "", &out); err != nil || f.posts != 0 || !strings.Contains(out.String(), "Maximum 0 pushes") {
		t.Fatal("could not preview the pinned PR snapshot", err, out.String())
	}
}

func TestPublicationRefusals(t *testing.T) {
	for _, event := range []string{"closed", "fork", "id", "protected", "revoked", "account", "truncated", "missing next", "duplicate", "origin", "rename", "redirect"} {
		t.Run(event, func(t *testing.T) {
			f := testService(t)
			for range 101 {
				f.add(f.account, "ordinary")
			}
			switch event {
			case "closed":
				f.pr.State = "closed"
			case "fork":
				f.pr.Head.Repo.ID++
			case "id":
				f.pr.Head.Repo.ID++
				f.pr.Base.Repo.ID++
			case "protected":
				f.protected = true
			case "revoked":
				f.push = false
			case "account":
				f.account.ID = 0
			case "truncated", "missing next", "redirect":
				f.intercept = func(w http.ResponseWriter, r *http.Request) bool {
					if !strings.HasSuffix(r.URL.Path, "/comments") {
						return false
					}
					switch event {
					case "truncated":
						io.WriteString(w, "[]")
					case "missing next":
						json.NewEncoder(w).Encode(f.comments[:100])
					case "redirect":
						http.Redirect(w, r, "https://example.invalid", 307)
					}
					return true
				}
			case "duplicate":
				f.comments[100] = f.comments[99]
			case "origin":
				f.comments[0].IssueURL += "3"
			case "rename":
				f.comments[75].User.Login = "impostor"
			}
			if _, err := f.api.plan(pilotOptions(), "rules"); err == nil || f.posts != 0 || strings.Contains(err.Error(), "private-test-token") {
				t.Fatal(err, f.posts)
			}
		})
	}
}

func TestNoRedirectOrBlindPostRetry(t *testing.T) {
	for _, code := range []int{201, 307, 403, 500} {
		f := testService(t)
		n := 0
		f.intercept = func(w http.ResponseWriter, r *http.Request) bool {
			n++
			if code == 201 {
				return false
			}
			w.Header().Set("Location", "https://example.invalid")
			http.Error(w, "private-test-token", code)
			return true
		}
		c, err := f.api.createComment(pullTarget{"demo/project", 7}, f.account, "body")
		if (err == nil) != (code == 201) || n != 1 || code == 201 && c.Body != "body" || err != nil && strings.Contains(err.Error(), "private-test-token") {
			t.Fatal(code, c, err, n)
		}
	}
}

func TestCIForReviewedHead(t *testing.T) {
	for _, tc := range []struct {
		name, run, combined, want string
	}{
		{"success", "success", "success", "success"},
		{"running", "in_progress", "success", "pending"},
		{"failed check", "failure", "pending", "failure"},
		{"failed status", "success", "failure", "failure"},
		{"skipped", "skipped", "", "skipped"},
		{"none", "", "", "none"},
		{"missing check", "success", "success", "unknown"},
		{"wrong status head", "success", "success", "unknown"},
		{"wrong check head", "success", "success", "unknown"},
		{"cannot read", "success", "success", "unknown"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f := testService(t)
			head := f.pr.Head.SHA
			f.intercept = func(w http.ResponseWriter, r *http.Request) bool {
				if r.Method != "GET" || !strings.HasPrefix(r.URL.Path, "/repos/demo/project/commits/"+head+"/") {
					t.Fatal(r.Method, r.URL)
				}
				switch {
				case tc.name == "cannot read":
					w.WriteHeader(http.StatusForbidden)
				case strings.HasSuffix(r.URL.Path, "/check-runs"):
					runs := []map[string]string{}
					if tc.run != "" {
						run := map[string]string{"head_sha": head, "status": "completed", "conclusion": tc.run}
						if tc.run == "in_progress" {
							run["status"] = "in_progress"
						}
						if tc.name == "wrong check head" {
							run["head_sha"] = f.pr.Base.SHA
						}
						runs = append(runs, run)
					}
					n := len(runs)
					if tc.name == "missing check" {
						n++
					}
					json.NewEncoder(w).Encode(map[string]any{"total_count": n, "check_runs": runs})
				case strings.HasSuffix(r.URL.Path, "/status"):
					statusHead, state, count := head, tc.combined, 1
					if tc.name == "wrong status head" {
						statusHead = f.pr.Base.SHA
					}
					if state == "" {
						count, state = 0, "pending"
					}
					json.NewEncoder(w).Encode(map[string]any{"sha": statusHead, "state": state, "total_count": count})
				default:
					t.Fatal(r.URL)
				}
				return true
			}
			if got := f.api.ci(pullTarget{"demo/project", 7}, head); got != tc.want {
				t.Fatalf("CI=%s, want %s", got, tc.want)
			}
		})
	}
}
