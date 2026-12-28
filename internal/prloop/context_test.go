package prloop

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

func TestLocalReviewFiles(t *testing.T) {
	dir := t.TempDir()
	mustGit(t, dir, "init", "--template=", "-b", "main")
	if err := os.Mkdir(filepath.Join(dir, "app"), 0700); err != nil {
		t.Fatal(err)
	}
	write := func(name, text string) {
		t.Helper()
		if err := os.WriteFile(filepath.Join(dir, name), []byte(text), 0600); err != nil {
			t.Fatal(err)
		}
	}
	write("spec.md", sampleSpec)
	write("app/AGENTS.md", "Follow the parent config.")
	write("app/root.hcl", "timeout = 30\n")
	write("app/secret.yaml", "private")
	write("app/odd\tname.go", "ignored")
	if err := os.Symlink("root.hcl", filepath.Join(dir, "app/link.hcl")); err != nil {
		t.Fatal(err)
	}
	mustGit(t, dir, "add", ".")
	mustGit(t, dir, "commit", "-m", "test: pin review evidence")
	source := reviewFiles{head: mustGit(t, dir, "rev-parse", "HEAD"), dir: dir}
	write("app/root.hcl", "timeout = 0\n")
	write("app/AGENTS.md", "Uncommitted instructions")
	g := &grant{Spec: "spec.md", SpecDigest: bodyDigest(sampleSpec)}
	lines := map[int]changedLine{1: {path: "app/main.hcl"}}
	spec, docs, err := source.documents(g, lines)
	if err != nil || spec != sampleSpec || docs["app/AGENTS.md"] != "Follow the parent config." {
		t.Fatal(err, spec, docs)
	}
	if got := source.tree.nearby(lines, g.Spec, docs, false); !slices.Equal(got, []string{"app/root.hcl"}) {
		t.Fatal(got)
	}
	for _, name := range []string{"app/root.hcl", "app/link.hcl", "app/secret.yaml", "app/missing.hcl"} {
		files, err := source.contextFiles(g.Spec, 1024, []contextRequest{{name, "Check inherited timeout."}})
		if name == "app/root.hcl" {
			if err != nil || files[name] != "timeout = 30\n" {
				t.Fatal(err, files)
			}
		} else if err == nil {
			t.Fatal("accepted invalid context file", name)
		}
	}
}

func TestNearbyPaths(t *testing.T) {
	blob := func(name string) contextEntry {
		return contextEntry{name, "100644", "blob", strings.Repeat("c", 40), 12}
	}
	link, large := blob("env/link.hcl"), blob("env/large.yaml")
	link.Mode, large.Size = "120000", 32<<10+1
	tree := contextTree{
		blob("env/config.yaml"), blob("env/root.hcl"), blob("env/cloud/main.hcl"),
		blob("env/secrets.yaml"), blob("env/private key.json"), blob("env/.local/config.yaml"),
		blob("env/AGENTS.md"), blob("doc.md"), blob("other/cloud.yaml"), blob("env/root.hcl"), link, large,
	}
	lines := map[int]changedLine{1: {path: "env/config.yaml"}, 2: {path: "README.md"}}
	docs := map[string]string{"env/AGENTS.md": "Read me."}
	if got := tree.nearby(lines, "doc.md", docs, false); !slices.Equal(got, []string{"env/root.hcl", "env/cloud/main.hcl"}) {
		t.Fatal(got)
	}
	for i := 0; i < 500; i++ {
		tree = append(tree, blob(fmt.Sprintf("env/config-%d.yaml", i)))
	}
	if data, _ := json.Marshal(tree.nearby(lines, "doc.md", docs, false)); len(data) > 4096 {
		t.Fatal("path list exceeded budget", len(data))
	}
	lines = map[int]changedLine{1: {path: "project/" + overlayFile}}
	tree = contextTree{
		blob("project/components/app/worker.yaml"), blob("project/environments/dev/app/kustomization.yaml"),
		blob("other/components/app/worker.yaml"), blob("project/components/app/secret.yaml"),
		blob("project/components/other/worker.yaml"), blob("project/overlays/prod/app/worker.yaml"),
	}
	if len(tree.nearby(lines, "", nil, false)) != 0 || !slices.Equal(tree.nearby(lines, "", nil, true),
		[]string{"project/components/app/worker.yaml", "project/environments/dev/app/kustomization.yaml"}) {
		t.Fatal("unexpected overlay context")
	}
}

const requestCaller = `{"status":"needs-context","rationale":"Check input.","findings":[],"reviewed":[],"requests":[{"path":"cmd/caller.go","reason":"Can empty input reach page?"}]}`
const callerVerdict = `{"status":"complete","rationale":"Checked.","reviewed":[2,4,5],"requests":[],"findings":[{"line":2,"basis":"caller","source":"page(nil)","trace":"No guard.","evidence":"Empty input fails."}]}`

func TestContextReview(t *testing.T) {
	if !json.Valid([]byte(contextSchema)) || !json.Valid([]byte(githubReviewSchema)) {
		t.Fatal("invalid schema")
	}
	for _, tc := range []struct {
		name          string
		first, second string
		changeAt      int
		enabled       bool
		turns, reads  int
		verdict       string
	}{
		{"caller", requestCaller, callerVerdict, 0, true, 2, 2, "changes-requested"},
		{"no extra evidence", callerVerdict, "", 0, true, 1, 0, "pass"},
		{"disabled", requestCaller, "", 0, false, 1, 0, ""},
		{"mixed verdict", strings.Replace(requestCaller, "needs-context", "complete", 1), "", 0, true, 1, 0, ""},
		{"mixed coverage", strings.Replace(requestCaller, `"reviewed":[]`, `"reviewed":[1]`, 1), "", 0, true, 1, 0, ""},
		{"repeat", requestCaller, requestCaller, 0, true, 2, 2, ""},
		{"moved before read", requestCaller, "", 3, true, 1, 0, ""},
		{"moved during read", requestCaller, "", 4, true, 1, 2, ""},
		{"moved during resume", requestCaller, callerVerdict, 5, true, 2, 2, ""},
		{"bad label", requestCaller, strings.Replace(callerVerdict, `"line":2`, `"line":9`, 1), 0, true, 2, 2, ""},
		{"lost coverage", requestCaller, strings.Replace(callerVerdict, "2,4,5", "2,4", 1), 0, true, 2, 2, "blocked"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			p := openPR()
			sha := strings.Repeat("f", 40)
			turns, reads, metadata := 0, 0, 0
			get := getGitHub(func(endpoint, media string) (string, error) {
				if media == ".diff" {
					return contextDiff, nil
				}
				var data []byte
				switch endpoint {
				case "repos/demo/project/pulls/7":
					metadata++
					if metadata == tc.changeAt {
						p.Head.SHA = strings.Repeat("d", 40)
					}
					data, _ = json.Marshal(p)
				case "repos/demo/project/git/trees/" + p.Head.SHA + "?recursive=1":
					reads++
					return `{"tree":[{"path":"cmd/caller.go","type":"blob","mode":"100644","sha":"` + sha + `","size":9}]}`, nil
				case "repos/demo/project/contents/cmd/caller.go?ref=" + p.Head.SHA:
					reads++
					data, _ = json.Marshal(map[string]any{"path": "cmd/caller.go", "type": "file", "encoding": "base64", "content": []byte("page(nil)"), "size": 9, "sha": sha})
				default:
					t.Fatal(endpoint)
				}
				return string(data), nil
			})
			_, a, err := get.review(prURL, "", false, tc.enabled, nil, func(prompt string) (string, error) {
				turns++
				if turns == 1 {
					if strings.Contains(prompt, "needs-context") != tc.enabled || strings.Contains(prompt, "page(nil)") {
						t.Fatal(prompt)
					}
					return tc.first, nil
				}
				if turns != 2 || strings.Contains(prompt, "diff --git") || !strings.Contains(prompt, `"cmd/caller.go":"page(nil)"`) || !strings.Contains(prompt, p.Head.SHA) {
					t.Fatal(prompt)
				}
				return tc.second, nil
			})
			if (err != nil) != (tc.verdict == "") || a.Verdict != tc.verdict || turns != tc.turns || reads != tc.reads || err != nil && a.Body != "" {
				t.Fatal(a, err, turns, reads)
			}
			if tc.verdict == "changes-requested" && (len(a.Context) != 1 || a.Context[0].Path != "cmd/caller.go" || !strings.Contains(a.Body, "new.go:7")) {
				t.Fatal(a)
			}
			if tc.verdict == "pass" && !strings.Contains(a.Body, "unverified citation") {
				t.Fatal(a)
			}
		})
	}
}

func TestInvalidContextRequests(t *testing.T) {
	never := reviewFiles{get: func(string, string) (string, error) { t.Fatal("read before validation"); return "", nil }}
	valid := contextRequest{"main.go", "Why?"}
	for _, batch := range [][]contextRequest{nil, {valid, valid}, {valid, valid, valid, valid, valid}, {{"a.go", "  "}}, {{"a.go", "a\nb"}}} {
		if _, err := never.contextFiles("", 1024, batch); err == nil {
			t.Fatal(batch)
		}
	}
	for _, path := range []string{".", "../x.go", "/abs.go", "main.go?ref=other", "https://x.go", "a%2fb.go", "{owner}.go", "a\\b.go", "spec.md", "a/.env.json", "a/secret.yaml", "credentials.json", "terraform.tfstate.json", "id.pem", "a\nb.go"} {
		if _, err := never.contextFiles("spec.md", 1024, []contextRequest{{path, "why"}}); err == nil {
			t.Fatal(path)
		}
	}
}

func TestContextFiles(t *testing.T) {
	sha := strings.Repeat("c", 40)
	tree := `{"tree":[{"path":"a.go","type":"blob","mode":"100644","sha":"` + sha + `","size":3},{"path":"b.md","type":"blob","mode":"100755","sha":"` + sha + `","size":3}]}`
	for _, tc := range []struct {
		name, tree    string
		budget, reads int
	}{
		{"both", tree, 6, 2},
		{"remaining budget", tree, 5, 0},
		{"batch cap", strings.ReplaceAll(tree, `"size":3`, `"size":17000`), 192 * 1024, 0},
		{"missing", strings.Replace(tree, "b.md", "x.md", 1), 6, 0},
		{"symlink", strings.Replace(tree, "100755", "120000", 1), 6, 0},
		{"truncated", strings.Replace(tree, `{"tree"`, `{"truncated":true,"tree"`, 1), 6, 0},
		{"wrong sha", strings.Replace(tree, sha, strings.Repeat("d", 40), 1), 6, 1},
		{"wrong size", strings.Replace(tree, `"size":3`, `"size":2`, 1), 6, 1},
		{"binary", tree, 6, 1},
	} {
		t.Run(tc.name, func(t *testing.T) {
			reads := 0
			get := getGitHub(func(endpoint, media string) (string, error) {
				if strings.Contains(endpoint, "/git/trees/") {
					return tc.tree, nil
				}
				path := []string{"a.go", "b.md"}[reads]
				reads++
				content := "YWJj"
				if tc.name == "binary" {
					content = "YQBi"
				}
				return `{"path":"` + path + `","type":"file","size":3,"sha":"` + sha + `","encoding":"base64","content":"` + content + `"}`, nil
			})
			source := reviewFiles{get: get, root: "repos/demo/project", head: openPR().Head.SHA}
			files, err := source.contextFiles("", tc.budget, []contextRequest{{"a.go", "caller"}, {"b.md", "rule"}})
			if reads != tc.reads || (err == nil) != (tc.name == "both") || err != nil && files != nil || err == nil && (files["a.go"] != "abc" || files["b.md"] != "abc") {
				t.Fatal(reads, err, files)
			}
		})
	}
}

func TestContextCitations(t *testing.T) {
	files := map[string]string{"rules.md": "First. Keep stable.\n+++ b/main.go\n+fake()", "caller.go": "run()", "tests/x.go": "fake()", "a_test.go": "fake()"}
	for _, tc := range []struct {
		basis, source string
		want          bool
	}{
		{"rule", "Keep stable.", true}, {"caller", "run()", true}, {"caller", "fake()", false}, {"rule", "run()", false}, {"caller", "Keep stable.", false},
	} {
		if citedSource(tc.basis, tc.source, "", "", files) != tc.want {
			t.Fatal(tc)
		}
	}
}
