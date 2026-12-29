package prloop

import (
	"bufio"
	"encoding/json"
	"errors"
	"os"
	"strings"
	"testing"
	"time"
)

const prURL = "https://github.com/demo/project/pull/7"

func TestReviewProgressWhileWaiting(t *testing.T) {
	r, w, err := os.Pipe()
	if err != nil {
		t.Fatal(err)
	}
	defer r.Close()
	defer w.Close()
	if err := r.SetReadDeadline(time.Now().Add(3 * time.Second)); err != nil {
		t.Fatal(err)
	}
	progress, stop := startReviewProgress(w, 20*time.Millisecond)
	progress.show("Waiting for Codex")
	// A refresh must arrive without a phase change or a completed review.
	line, err := bufio.NewReader(r).ReadString('\r')
	stop()
	if err != nil || !strings.HasSuffix(line, "Waiting for Codex\r") {
		t.Fatal(line, err)
	}
}

const contextDiff = `diff --git a/old.go b/new.go
similarity index 71%
rename from old.go
rename to new.go
--- a/old.go
+++ b/new.go
@@ -6,3 +6,3 @@ func page() {
 context
-removed
+changed
 context
@@ -16 +16,2 @@
 keep
+added
\ No newline at end of file
diff --git a/unneeded b/unneeded
deleted file mode 100644
--- a/unneeded
+++ /dev/null
@@ -1 +0,0 @@
-delete
diff --git a/doc.md b/doc.md
new file mode 100644
--- /dev/null
+++ b/doc.md
@@ -0,0 +1 @@
+Keep every result.
`

func openPR() prInfo {
	p := prInfo{URL: prURL, State: "open", Title: "Pagination", Body: "Return all items.", Files: 3, Additions: 3, Deletions: 2}
	p.Base.Ref, p.Head.Ref = "main", "topic"
	p.Base.SHA, p.Head.SHA = strings.Repeat("a", 40), strings.Repeat("b", 40)
	p.Base.Repo.Name, p.Head.Repo.Name = "demo/project", "demo/project"
	return p
}

func TestGitHubDiff(t *testing.T) {
	patch, lines, err := numberChanges(contextDiff, openPR())
	if err != nil || !strings.Contains(patch, " context\n1 -removed\n2 +changed\n context") || len(lines) != 5 {
		t.Fatal(patch, lines, err)
	}
	for i, expected := range []string{"old.go:7 (deleted)", "new.go:7", "new.go:17", "unneeded:1 (deleted)", "doc.md:1"} {
		if lines[i+1].where != expected {
			t.Fatal(lines)
		}
	}
	for _, bad := range []string{
		"", strings.Replace(contextDiff, "@@ -6,3", "@@ -6,4", 1),
		strings.Replace(contextDiff, "+changed", "+\xff", 1),
		strings.Replace(contextDiff, "+changed", "+\x00", 1),
		strings.Replace(contextDiff, "-removed\n", "", 1),
		strings.Replace(contextDiff, "+++ b/new.go", "+++ b/../bad", 1),
		strings.Split(contextDiff, "diff --git a/doc.md")[0],
		contextDiff + "diff --git a/b b/b\nBinary files differ\n",
	} {
		if _, _, err := numberChanges(bad, openPR()); err == nil {
			t.Fatal("accepted invalid diff", bad)
		}
	}
	const move = "diff --git a/old b/new\nsimilarity index 100%\nrename from old\nrename to new\n"
	for _, bad := range []string{
		strings.Replace(move, "100%", "90%", 1), strings.Replace(move, "b/new", "b/other", 1),
		strings.ReplaceAll(move, "new", "../new"), move + "Binary files differ\n",
	} {
		if _, _, err := numberChanges(bad, prInfo{Files: 1}); err == nil {
			t.Fatal("accepted an invalid rename", bad)
		}
	}
}

func TestGitHubReviewCoverage(t *testing.T) {
	data, _ := json.Marshal(openPR())
	get := getGitHub(func(endpoint, media string) (string, error) {
		if media == ".diff" {
			return contextDiff, nil
		}
		return string(data), nil
	})
	for _, labels := range []string{"null", "[]", "[2,4]", "[1,2,5]", "[2,4,4]", "[2,4,99]", "[1,2,4,5]", "[5,1,4]"} {
		_, a, err := get.review(prURL, "", false, nil, nil, func(string) (string, error) {
			return `{"status":"complete","reviewed":` + labels + `,"rationale":"All covered.","findings":[]}`, nil
		})
		if err != nil {
			t.Fatal(labels, err)
		}
		if labels == "[5,1,4]" {
			if a.Verdict != "pass" || strings.Join(a.Reviewed, ",") != "old.go:7 (deleted),unneeded:1 (deleted),doc.md:1" {
				t.Fatal(a)
			}
		} else if a.Verdict != "blocked" || len(a.Reviewed) != 0 || strings.Contains(a.Body, "LGTM") {
			t.Fatal("accepted incomplete file coverage", labels, a)
		}
	}
}

func TestGitHubSnapshot(t *testing.T) {
	for _, tc := range []struct {
		name     string
		changeAt int
		change   func(*prInfo)
	}{
		{"open", 0, nil},
		{"fork", 1, func(p *prInfo) { p.Head.Repo.Name = "another/project" }},
		{"closed", 1, func(p *prInfo) { p.State = "closed" }},
		{"missing base", 1, func(p *prInfo) { p.Base.SHA = "" }},
		{"incomplete", 1, func(p *prInfo) { p.Additions++ }},
		{"retarget", 2, func(p *prInfo) { p.Base.Ref = "release" }},
		{"force push", 2, func(p *prInfo) { p.Head.SHA = strings.Repeat("c", 40) }},
		{"base advanced", 3, func(p *prInfo) { p.Base.SHA = strings.Repeat("d", 40) }},
		{"description edited", 3, func(p *prInfo) { p.Body = "new spec" }},
		{"merged during review", 3, func(p *prInfo) { p.State = "closed"; p.Merged = true }},
	} {
		t.Run(tc.name, func(t *testing.T) {
			read, calls := 0, 0
			get := getGitHub(func(endpoint, media string) (string, error) {
				if endpoint != "repos/demo/project/pulls/7" {
					t.Fatal(endpoint)
				}
				if media == ".diff" {
					return contextDiff, nil
				}
				if media != "+json" {
					t.Fatal(media)
				}
				read++
				p := openPR()
				if read == tc.changeAt {
					tc.change(&p)
				}
				data, _ := json.Marshal(p)
				return string(data), nil
			})
			_, a, err := get.review(prURL, "", false, nil, nil, func(input string) (string, error) {
				calls++
				if !strings.Contains(input, "Return all items.") || !strings.Contains(input, "5 +Keep every result.") {
					t.Fatal(input)
				}
				return `{"status":"complete","reviewed":[2,4,5],"rationale":"Checked.","findings":[{"line":4,"basis":"rule","source":"Keep every result.","trace":"An item is removed.","evidence":"Input contains <!-- a marker -->\nsecond line."}]}`, nil
			})
			if tc.changeAt == 0 {
				if err != nil || read != 3 || calls != 1 || a.Verdict != "changes-requested" || !strings.Contains(a.Body, "unneeded:1 (deleted)") || strings.Contains(a.Body, "<!--") || strings.Contains(a.Body, "\nsecond") {
					t.Fatal(a, err)
				}
			} else if err == nil || a.Body != "" || (calls == 1) != (tc.changeAt == 3) {
				t.Fatal("missing rejection", err, calls, a)
			}
		})
	}
}

func TestGitHubSpec(t *testing.T) {
	p := openPR()
	p.State, p.Merged = "closed", true
	data, _ := json.Marshal(p)
	get := getGitHub(func(endpoint, media string) (string, error) {
		if strings.Contains(endpoint, "/contents/") {
			if endpoint != "repos/demo/project/contents/docs/a%20b.md?ref="+p.Head.SHA {
				t.Fatal(endpoint)
			}
			spec := []byte("Scope\nPreserve order. Keep the last item.")
			file, _ := json.Marshal(map[string]any{"path": "docs/a b.md", "type": "file", "size": len(spec), "encoding": "base64", "content": spec})
			return string(file), nil
		}
		switch media {
		case "+json":
			return string(data), nil
		case ".diff":
			return contextDiff, nil
		}
		return "", errors.New("unexpected read")
	})
	_, a, err := get.review(prURL, "docs/a b.md", true, nil, nil, func(input string) (string, error) {
		if strings.Contains(input, p.Body) || !strings.Contains(input, "Preserve order.") {
			t.Fatal(input)
		}
		return `{"status":"complete","reviewed":[2,4,5],"rationale":"Done.","findings":[{"line":2,"basis":"rule","source":"Keep the last item.","trace":"Wrong order.","evidence":"Truncated."}]}`, nil
	})
	if err != nil || a.Verdict != "changes-requested" {
		t.Fatal(a, err)
	}
	for _, args := range [][2]string{{prURL, "../secret"}, {prURL, "/etc/passwd"}, {prURL + "?head=other", ""}, {"https://github.com.evil.test/demo/project/pull/7", ""}} {
		never := getGitHub(func(string, string) (string, error) { t.Fatal("unsafe input"); return "", nil })
		if _, _, err := never.review(args[0], args[1], false, nil, nil, nil); err == nil {
			t.Fatal(args)
		}
	}
}
