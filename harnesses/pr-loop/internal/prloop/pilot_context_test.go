package prloop

import (
	"encoding/json"
	"maps"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestReviewContextAtNewHead(t *testing.T) {
	l := newPilotLab(t)
	head := l.pr.Head.SHA
	write := func(path, body string) {
		t.Helper()
		if err := os.WriteFile(filepath.Join(l.dev, path), []byte(body), 0600); err != nil {
			t.Fatal(err)
		}
	}
	const cfg = "defaults.yaml"
	write(cfg, "timeout: 40")
	write("other.go", "return ready")
	write("key.yaml", "sk-"+strings.Repeat("a", 34))
	write("large.yaml", strings.Repeat("a", maxContextBytes+1))
	if err := os.Symlink(cfg, filepath.Join(l.dev, "link.yaml")); err != nil {
		t.Fatal(err)
	}
	mustGit(t, l.dev, "add", ".")
	mustGit(t, l.dev, "commit", "-m", "fix: update defaults")
	source := reviewFiles{dir: l.dev, head: mustGit(t, l.dev, "rev-parse", "HEAD")}
	write(cfg, "UNCOMMITTED")
	lines := map[int]changedLine{1: {path: cfg}}
	docs := map[string]string{"AGENTS.md": "preserve the API"}
	g := &grant{Head: head, Spec: "spec.md", SpecDigest: bodyDigest(sampleSpec)}
	prev := &reviewContext{Head: head, Thread: sampleThread, Files: map[string]string{cfg: bodyDigest("timeout: 30"), "other.go": bodyDigest("return ready")}}
	prev.Digest = prev.digest(g, lines, docs)
	s := State{Grant: g, Pushes: 1, Head: source.head, Sessions: Sessions{Review: sampleThread, Reviews: 1}, Context: prev}
	b, _ := json.Marshal(prev)
	if strings.Contains(string(b), "timeout:") || strings.Contains(string(b), "return ready") {
		t.Fatal("checkpoint contains file contents")
	}
	extra, ok := s.refreshContext(&source, lines, docs, maxReviewBytes)
	if !ok || !maps.Equal(extra, map[string]string{cfg: "timeout: 40", "other.go": "return ready"}) {
		t.Fatal("not current Git contents", extra)
	}
	input := map[string]any{"patch": "complete patch", "spec": sampleSpec, "documents": docs, "context": extra}
	full, _ := json.Marshal(input)
	if wire, used := prev.compact(maps.Clone(input), extra, full); used || string(wire) != string(full) {
		t.Fatal("replaced a short snapshot with longer instructions")
	}
	input["description"] = strings.Repeat("Scope. ", 128)
	full, _ = json.Marshal(input)
	wire, used := prev.compact(input, extra, full)
	if !used || !strings.Contains(string(wire), "timeout: 40") || strings.Contains(string(wire), "return ready") || !strings.Contains(string(wire), "complete patch") || input["spec"] != nil || input["documents"] != nil || extra["other.go"] == "" {
		t.Fatal("incorrect same-thread payload or lost citation source", string(wire))
	}
	drop := func(label string, budget int) {
		t.Helper()
		if fresh, ok := s.refreshContext(&source, lines, docs, budget); ok || fresh != nil {
			t.Fatal("reused", label)
		}
	}
	drop("encoded payload exceeds remaining budget", 30)
	s.Sessions.Review = testMerge
	drop("different thread", maxReviewBytes)
	s.Sessions.Review = prev.Thread
	docs["AGENTS.md"] = "changed"
	drop("different instructions", maxReviewBytes)
	docs["AGENTS.md"] = "preserve the API"
	lines[2] = changedLine{path: "another.go"}
	drop("different changed files", maxReviewBytes)
	delete(lines, 2)
	prev.Head = l.pr.Base.SHA
	prev.Digest = prev.digest(g, lines, docs)
	drop("older commit", maxReviewBytes)
	prev.Head = head
	for _, name := range []string{g.Spec, "nonexistent.yaml", "link.yaml", "large.yaml", "key.yaml", "../other.go"} {
		prev.Files = map[string]string{cfg: bodyDigest("timeout: 30"), name: bodyDigest("body")}
		prev.Digest = prev.digest(g, lines, docs)
		drop(name, maxReviewBytes)
	}
}

func TestReviewContextLimits(t *testing.T) {
	l := newPilotLab(t)
	src := reviewFiles{dir: l.dev, head: l.pr.Head.SHA}
	req := contextRequest{"defaults.yaml", "check defaults"}
	extra := map[string]string{"a.go": "a", "b.go": "b", "c.go": strings.Repeat("z", maxContextBytes-2-len("timeout: 30"))}
	read := func(ok bool, requests ...contextRequest) {
		t.Helper()
		more, err := src.supplement("spec.md", maxReviewBytes, extra, requests)
		if (err == nil) != ok || ok && more.Files[req.Path] != "timeout: 30" {
			t.Fatal(more, err)
		}
	}
	read(true, req)
	extra["c.go"] += "z"
	read(false, req)
	extra["c.go"] = "c"
	extra["d.go"] = "d"
	read(false, req) // fifth file
	delete(extra, "d.go")
	delete(extra, "c.go")
	extra[req.Path] = "timeout: 30"
	read(false, req) // already supplied
}
