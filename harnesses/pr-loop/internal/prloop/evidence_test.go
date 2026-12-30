package prloop

import (
	"encoding/json"
	"fmt"
	"maps"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestActionsDownload(t *testing.T) {
	dir := t.TempDir()
	t.Setenv("PATH", dir+":/usr/bin:/bin")
	script := `#!/bin/sh
test "$1 $2 $3 $4 $5 $6" = "api --hostname github.com --method GET --allow-escape-sequences" || exit 1
case "$7" in
  */zip) printf '\000\033\377' ;;
  */logs) exec head -c 1048577 /dev/zero ;;
  *) echo incomplete; exit 1 ;;
esac
`
	if err := os.WriteFile(filepath.Join(dir, "gh"), []byte(script), 0700); err != nil {
		t.Fatal(err)
	}
	get := githubGET(dir)
	if raw, err := get(zipPath, "raw"); err != nil || raw != "\x00\x1b\xff" {
		t.Fatal("binary response changed", err)
	}
	for _, path := range []string{jobLog, "incomplete"} {
		if raw, err := get(path, "raw"); err == nil || raw != "" {
			t.Fatal("accepted an oversized or failed transfer")
		}
	}
}

const (
	runList       = "actions/workflows/kustomize.yaml/runs?event=pull_request&head_sha=bbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbb&per_page=1"
	archiveList   = "actions/runs/91/artifacts?name=kubernetes-rendered"
	jobList       = "actions/runs/91/attempts/2/jobs?per_page=100"
	jobLog        = "actions/jobs/92/logs"
	validationLog = "actions/jobs/93/logs"
	zipPath       = "actions/artifacts/94/zip"
	testMerge     = "cccccccccccccccccccccccccccccccccccccccc"
	mergePath     = "git/commits/" + testMerge
	renderDiff    = "diff --git a/" + overlayFile + " b/" + overlayFile + "\n--- a/" + overlayFile + "\n+++ b/" + overlayFile +
		"\n@@ -14 +14,3 @@\n       unchanged: sample\n+      resources: {requests: {cpu: 50m}}\n+      env: [{name: GO, value: \"1\"}]\n"
)

type evidenceFixture map[string]string

func (m evidenceFixture) get(endpoint, media string) (string, error) {
	name := strings.TrimPrefix(endpoint, "repos/demo/project/")
	if name == "pulls/7" && media == ".diff" {
		return renderDiff, nil
	}
	if s, ok := m[name]; ok && ((media == "raw") == (name == jobLog || name == validationLog || name == zipPath)) {
		return s, nil
	}
	return "", fmt.Errorf("unexpected read %s", endpoint)
}

func demoEvidence(t *testing.T) evidenceFixture {
	p := openPR()
	p.Head.Repo.ID, p.Base.Repo.ID = 17, 17
	p.Files, p.Additions, p.Deletions = 1, 2, 0
	return renderFixture(t, p, strings.Repeat("d", 40), renderZIP(t, indexRow, testRender))
}

func renderFixture(t *testing.T, p prInfo, tree, archive string) evidenceFixture {
	encode := func(v any) string {
		b, err := json.Marshal(v)
		if err != nil {
			t.Fatal(err)
		}
		return string(b)
	}
	digest := bodyDigest(archive)
	m := evidenceFixture{
		"pulls/7": encode(p),
		strings.Replace(runList, openPR().Head.SHA, p.Head.SHA, 1): fmt.Sprintf(`{"workflow_runs":[{"id":91,"run_attempt":2,"path":".github/workflows/kustomize.yaml","event":"pull_request","status":"completed","conclusion":"success",
		"head_sha":"%s","repository":{"id":17},"head_repository":{"id":17},"pull_requests":[{"number":7,"head":%s,"base":%s}]}]}`, p.Head.SHA, encode(p.Head), encode(p.Base)),
		archiveList: fmt.Sprintf(`{"total_count":1,"artifacts":[{"id":94,"name":"kubernetes-rendered","size_in_bytes":%d,"digest":"sha256:%s","expired":false,"expires_at":"2100-01-01T00:00:00Z",
		"workflow_run":{"id":91,"head_sha":"%s","repository_id":17,"head_repository_id":17}}]}`, len(archive), digest, p.Head.SHA),
		zipPath:       archive,
		validationLog: fmt.Sprintf("0Z - kubernetes-rendered (ID: 94, Size: %d, Expected Digest: sha256:%s)\n0Z SHA256 digest of downloaded artifact is %s\n", len(archive), digest, digest),
		jobList: fmt.Sprintf(`{"total_count":2,"jobs":[
		{"id":92,"name":"kubernetes-render","run_id":91,"run_attempt":2,"head_sha":"%s","status":"completed","conclusion":"success",
		"steps":[{"name":"Render Kubernetes resources and validate cross-environment contracts","status":"completed","conclusion":"success"}]},
		{"id":93,"name":"kubernetes (dev)","run_id":91,"run_attempt":2,"head_sha":"%s","status":"completed","conclusion":"success",
		"steps":[{"name":"Validate Kubernetes 1.36 resources on the Cell API server","status":"completed","conclusion":"success"}]}]}`, p.Head.SHA, p.Head.SHA),
		jobLog:                      "0Z [command]/usr/bin/git log -1 --format=%H\n0Z " + testMerge + "\n0Z SHA256 digest of uploaded artifact zip is " + digest + "\n0Z Artifact kubernetes-rendered.zip successfully finalized. Artifact ID 94\n0Z private-log\n",
		"git/commits/" + p.Head.SHA: fmt.Sprintf(`{"sha":"%s","tree":{"sha":"%s"}}`, p.Head.SHA, tree),
		mergePath:                   fmt.Sprintf(`{"sha":"%s","tree":{"sha":"%s"},"parents":[{"sha":"%s"},{"sha":"%s"}]}`, testMerge, tree, p.Base.SHA, p.Head.SHA),
	}
	for rev, body := range map[string]string{p.Base.SHA: testOverlay, p.Head.SHA: testHead} {
		m["git/trees/"+rev+"?recursive=1"] = encode(map[string]any{"tree": contextTree{{overlayFile, "100644", "blob", rev, len(body)}}})
		m["contents/"+overlayFile+"?ref="+rev] = encode(map[string]any{"path": overlayFile, "type": "file", "sha": rev, "size": len(body), "content": []byte(body), "encoding": "base64"})
	}
	return m
}

const finishReview = `{"status":"complete","rationale":"Checked.","reviewed":[1],"findings":[],"requests":[]}`

func TestCIEvidence(t *testing.T) {
	base := demoEvidence(t)
	for _, tc := range []struct{ name, key, from, to string }{
		{"valid merge", "", "", ""},
		{"head checkout", jobLog, testMerge, openPR().Head.SHA},
		{"other PR", runList, `"number":7`, `"number":8`},
		{"stale base", runList, openPR().Base.SHA, testMerge},
		{"stale head", runList, openPR().Head.SHA, testMerge},
		{"fork", runList, `"head_repository":{"id":17`, `"head_repository":{"id":18`},
		{"other workflow", runList, "kustomize.yaml", "other.yaml"},
		{"failed run", runList, "success", "failure"},
		{"missing", archiveList, `"total_count":1`, `"total_count":0`},
		{"expired", archiveList, "2100-", "2001-"},
		{"removed", archiveList, `"expired":false`, `"expired":true`},
		{"wrong name", archiveList, "kubernetes-rendered", "other"},
		{"wrong run", archiveList, `"id":91`, `"id":90`},
		{"other attempt", jobList, `"run_attempt":2`, `"run_attempt":1`},
		{"failed job", jobList, "success", "failure"},
		{"truncated page", jobList, "total_count\":2", "total_count\":3"},
		{"other upload", jobLog, "ID 94", "ID 14"},
		{"other download", validationLog, "ID: 94", "ID: 14"},
		{"wrong download checksum", validationLog, "artifact is ", "artifact is f"},
		{"two checkouts", jobLog, "0Z private-log", base[jobLog]},
		{"tree differs", mergePath, "dddd", "eeee"},
		{"wrong parents", mergePath, openPR().Base.SHA, openPR().Head.SHA},
		{"corrupt ZIP", zipPath, "PK", "ZZ"},
		{"symlink", "git/trees/" + openPR().Head.SHA + "?recursive=1", "100644", "120000"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			m := maps.Clone(base)
			if tc.key != "" {
				if !strings.Contains(m[tc.key], tc.from) {
					t.Fatal("bad fixture")
				}
				m[tc.key] = strings.Replace(m[tc.key], tc.from, tc.to, 1)
			}
			valid := tc.name == "valid merge" || tc.name == "head checkout"
			var e renderEvidence
			turns := 0
			_, a, err := getGitHub(m.get).review(prURL, "", false, &e, nil, func(input string) (string, error) {
				turns++
				if strings.Contains(input, `"verification"`) != valid || strings.Contains(input, "private-") ||
					strings.Contains(input, "ignore-all") || strings.Contains(input, e.Digest) && e.Digest != "" {
					t.Fatal("invalid prompt")
				}
				if valid {
					if !strings.Contains(input, string(e.Summary)) || e.JobID != 92 || e.ValidationID != 93 || e.Entry != "000.yaml" ||
						!strings.Contains(input, `"cell_api_validation":"success"`) {
						t.Fatal(e)
					}
					return finishReview, nil
				}
				return `{"status":"blocked","rationale":"Missing render.","reviewed":[],"findings":[],"requests":[]}`, nil
			})
			if err != nil || turns != 1 || e.Used != valid || (e.Reason == "") != valid || (a.Verdict == "pass") != valid || !valid && a.Verdict != "blocked" {
				t.Fatal(a, e, err)
			}
		})
	}
}

func TestRenderWaitEligibility(t *testing.T) {
	m := demoEvidence(t)
	var pr prInfo
	if !getGitHub(m.get).read("repos/demo/project/pulls/7", &pr) {
		t.Fatal("missing PR")
	}
	ready := m[runList]
	queued := strings.Replace(ready, "completed", "queued", 1)
	for _, tc := range []struct {
		body string
		wait bool
	}{
		{queued, true},
		{strings.Replace(queued, pr.Base.SHA, testMerge, 1), false},
		{strings.Replace(ready, "success", "failure", 1), false},
		{`{"total_count":0,"workflow_runs":[]}`, true},
		{`{"total_count":0}`, false},
	} {
		m[runList] = tc.body
		if id, _, wait := getGitHub(m.get).renderRun(pr); id != 0 || wait != tc.wait {
			t.Fatal("unexpected wait decision", id, wait, tc.body)
		}
	}
}

func TestCIEvidenceFreshness(t *testing.T) {
	for _, stage := range []string{"during download", "during review", "rerun", "replaced"} {
		t.Run(stage, func(t *testing.T) {
			m := demoEvidence(t)
			change := func() { m["pulls/7"] = strings.Replace(m["pulls/7"], openPR().Base.SHA, testMerge, 1) }
			downloaded := false
			get := getGitHub(func(endpoint, media string) (string, error) {
				if strings.HasSuffix(endpoint, zipPath) {
					downloaded = true
				}
				if strings.HasSuffix(endpoint, "pulls/7") && downloaded && stage == "during download" {
					change()
				}
				return m.get(endpoint, media)
			})
			called := false
			_, a, err := get.review(prURL, "", false, &renderEvidence{}, nil, func(string) (string, error) {
				called = true
				switch stage {
				case "during review":
					change()
				case "rerun":
					m[runList] = strings.Replace(m[runList], `"run_attempt":2`, `"run_attempt":3`, 1)
				case "replaced":
					m[archiveList] = strings.Replace(m[archiveList], `"id":94`, `"id":99`, 1)
				}
				return finishReview, nil
			})
			if err == nil || !strings.Contains(err.Error(), "stale") || a.Verdict != "" || called == (stage == "during download") {
				t.Fatal(called, a, err)
			}
		})
	}
}

func TestEvidenceFallbackAndBudget(t *testing.T) {
	for _, tc := range []struct {
		name                    string
		left                    int
		expired, used, complete bool
	}{
		{"verified with supplement", maxInitialBytes / 2, false, true, true},
		{"expired with supplement", maxInitialBytes / 2, true, false, true},
		{"summary too large, supplement still fits", 1, false, false, true},
		{"initial input too large", -1, false, false, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			m := demoEvidence(t)
			if tc.expired {
				delete(m, zipPath)
				m[archiveList] = strings.Replace(m[archiveList], "2100", "2000", 1)
			}
			var p prInfo
			if err := json.Unmarshal([]byte(m["pulls/7"]), &p); err != nil {
				t.Fatal(err)
			}
			p.Body = strings.Repeat("x", maxInitialBytes-len(renderDiff)-len(p.Title)-tc.left)
			pr, err := json.Marshal(p)
			if err != nil {
				t.Fatal(err)
			}
			m["pulls/7"] = string(pr)
			var e renderEvidence
			turns := 0
			_, a, err := getGitHub(m.get).review(prURL, "", false, &e, nil, func(input string) (string, error) {
				turns++
				if turns == 1 {
					if strings.Contains(input, `"verification"`) != tc.used || !strings.Contains(input, "needs-context") {
						t.Fatal("unexpected evidence")
					}
					return strings.Replace(requestCaller, "cmd/caller.go", overlayFile, 1), nil
				}
				if !strings.Contains(input, "private-base-data") || strings.Contains(input, `"verification"`) {
					t.Fatal("bad supplemental input")
				}
				return finishReview, nil
			})
			if tc.complete {
				if err != nil || turns != 2 || len(a.Context) != 1 || a.Verdict != "pass" {
					t.Fatal(a, err)
				}
			} else if err == nil || !strings.Contains(err.Error(), "review input exceeds") || turns != 0 || a.Verdict != "" {
				t.Fatal(turns, a, err)
			}
			if e.Used != tc.used || tc.expired && e.Reason != "expired artifact" {
				t.Fatal(e)
			}
		})
	}
}
