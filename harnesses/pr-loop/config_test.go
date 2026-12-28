package main

import (
	"flag"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestUserModelConfig(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("XDG_CONFIG_HOME", "")
	t.Setenv("XDG_STATE_HOME", t.TempDir())
	dir := filepath.Join(home, ".config", "pr-loop")
	if err := os.MkdirAll(dir, 0700); err != nil {
		t.Fatal(err)
	}
	write := func(data string) {
		t.Helper()
		if err := os.WriteFile(filepath.Join(dir, "config.yaml"), []byte(data), 0600); err != nil {
			t.Fatal(err)
		}
	}
	write("model: configured\n")
	for _, tc := range []struct{ flag, model, effort string }{
		{"--effort=medium", "configured", "medium"},
		{"--model=override", "override", "low"},
	} {
		flags := flag.NewFlagSet("run", flag.ContinueOnError)
		var model, effort string
		if err := modelFlags(flags, &model, &effort); err != nil {
			t.Fatal(err)
		}
		if err := flags.Parse([]string{tc.flag}); err != nil || model != tc.model || effort != tc.effort {
			t.Fatal(model, effort, err)
		}
	}
	for _, data := range []string{"publish: yes", "model: a\nmodel: b", "model: a\n---\nmodel: b"} {
		write(data)
		if out := cli(t, 1, "run", "https://github.com/demo/project/pull/7", "--comment-only", "--spec", "rule.md"); !strings.Contains(out, "config.yaml") {
			t.Fatalf("expected config error for %q, got %s", data, out)
		}
	}
	cli(t, 0, "status")
}
