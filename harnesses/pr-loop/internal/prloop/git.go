package prloop

import (
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
)

type fixture string

func (f fixture) dev() string    { return filepath.Join(string(f), "dev") }
func (f fixture) work() string   { return filepath.Join(string(f), "work") }
func (f fixture) remote() string { return filepath.Join(string(f), "remote.git") }

// Do not inherit the caller's checkout, credentials, hooks, URL rewrites or
// signing configuration. Even a misconfigured demo can only use local Git.
func gitCommand(ctx context.Context, dir string, args ...string) *exec.Cmd {
	cmd := exec.CommandContext(ctx, "git", append([]string{"-c", "core.hooksPath=/dev/null"}, args...)...)
	cmd.Dir = dir
	cmd.Env = []string{
		"PATH=" + os.Getenv("PATH"), "LC_ALL=C", "GIT_ALLOW_PROTOCOL=file",
		"GIT_CONFIG_GLOBAL=/dev/null", "GIT_CONFIG_NOSYSTEM=1", "GIT_ATTR_NOSYSTEM=1",
		"GIT_AUTHOR_NAME=Demo", "GIT_AUTHOR_EMAIL=demo@example.invalid",
		"GIT_COMMITTER_NAME=Demo", "GIT_COMMITTER_EMAIL=demo@example.invalid",
	}
	return cmd
}

func gitRaw(dir string, args ...string) (string, error) {
	out, err := gitCommand(context.Background(), dir, args...).Output()
	if err != nil {
		if exit, ok := err.(*exec.ExitError); ok {
			return "", fmt.Errorf("git %s: %w: %s", args[0], err, strings.TrimSpace(string(exit.Stderr)))
		}
		return "", err
	}
	return string(out), nil
}

func git(dir string, args ...string) (string, error) {
	out, err := gitRaw(dir, args...)
	return strings.TrimSuffix(out, "\n"), err
}

func (f fixture) init(passing bool) error {
	value := "0\n"
	if passing {
		value = "30\n"
	}
	return f.seed(setting, "10\n", value)
}

func (f fixture) seed(path, base, topic string) error {
	if _, err := git(string(f), "init", "--template=", "-b", "main", "dev"); err != nil {
		return err
	}
	commit := func(value, subject string) error {
		if err := os.WriteFile(filepath.Join(f.dev(), path), []byte(value), 0644); err != nil {
			return err
		}
		if _, err := git(f.dev(), "add", "--", path); err != nil {
			return err
		}
		_, err := git(f.dev(), "commit", "-m", subject)
		return err
	}
	if err := commit(base, "chore: initialize "+path); err != nil {
		return err
	}
	if _, err := git(f.dev(), "switch", "-c", "topic"); err != nil {
		return err
	}
	if err := commit(topic, "feat: update "+path); err != nil {
		return err
	}
	return f.attachWorktree()
}

func (f fixture) attachWorktree() error {
	for _, args := range [][]string{
		{"clone", "--template=", "--bare", "--no-local", ".", f.remote()},
		{"remote", "add", "-f", "origin", f.remote()},
		{"branch", "--set-upstream-to=origin/topic", "topic"},
		{"worktree", "add", "--detach", f.work(), "refs/remotes/origin/topic"},
	} {
		if _, err := git(f.dev(), args...); err != nil {
			return err
		}
	}
	return saveJSON(string(f), "comments.json", []comment{})
}

// Pull only at a clean handoff. A pending push must be reconciled as-is.
func (f fixture) syncWork() error {
	head, err := git(f.work(), "rev-parse", "HEAD")
	if err != nil {
		return err
	}
	if err := f.checkWork(head, ""); err != nil {
		return err
	}
	_, err = git(f.work(), "pull", "--ff-only", "origin", "topic")
	return err
}

// A normal push can recreate a deleted branch or fast-forward a rewound
// branch. Check the old object advertised for this push, after the last poll.
func (f fixture) push(parent, next string) error {
	return f.pushTo(parent, next, "topic", f.remote(), git)
}

type gitTransport func(string, ...string) (string, error)

func (f fixture) pushTo(parent, next, branch, remote string, send gitTransport) error {
	ref := "refs/heads/" + branch
	if !commitID.MatchString(parent) || !commitID.MatchString(next) || !pilotPath.MatchString(branch) {
		return errors.New("invalid push commit")
	}
	dir, err := os.MkdirTemp(string(f), "push-hooks-")
	if err != nil {
		return err
	}
	defer os.RemoveAll(dir)
	hook := filepath.Join(dir, "pre-push")
	script := fmt.Sprintf(`#!/bin/sh
reject() { echo "unexpected push update" >&2; exit 1; }
read -r src new dst old || reject
test "$dst" = '%s' && test "$old" = %s && test "$new" = %s || reject
if read -r extra; then reject; fi
`, ref, parent, next)
	if err := os.WriteFile(hook, []byte(script), 0700); err != nil {
		return err
	}
	// Git ignores a non-executable hook.
	if _, err := exec.LookPath(hook); err != nil {
		return err
	}
	_, err = send(f.work(), "-c", "core.hooksPath="+dir, "push", "--no-follow-tags", "--recurse-submodules=no", remote, next+":"+ref)
	return err
}

func (f fixture) workStatus() (string, error) {
	// Match diff-tree even when Git detects a move.
	return git(f.work(), "status", "--porcelain", "--no-renames", "--untracked-files=all", "--ignored=matching")
}

func (f fixture) checkWork(head, wantStatus string) error {
	branch, err := git(f.work(), "branch", "--show-current")
	if err != nil {
		return err
	}
	roots, err := git(f.work(), "rev-parse", "--path-format=absolute", "--show-toplevel", "--git-common-dir")
	if err != nil {
		return err
	}
	root, err := filepath.EvalSymlinks(string(f))
	if err != nil {
		return err
	}
	if roots != filepath.Join(root, "work")+"\n"+filepath.Join(root, "dev", ".git") {
		return fmt.Errorf("unexpected fix worktree: %q", roots)
	}
	local, err := git(f.work(), "rev-parse", "HEAD")
	if err != nil {
		return err
	}
	status, err := f.workStatus()
	if err != nil {
		return err
	}
	if branch != "" || local != head || status != wantStatus {
		return fmt.Errorf("checkout changed: branch=%s HEAD=%s status=%q", branch, local, status)
	}
	return nil
}

// Verify the immutable commit, not just the current contents of the checkout.
func (f *run) checkCommit(head, parent string) error {
	parents, err := git(f.work(), "show", "-s", "--format=%P", head)
	if err != nil {
		return err
	}
	if parents != parent {
		return fmt.Errorf("unexpected fix parent: %s", parents)
	}
	if f.pilot != nil {
		return f.verifyCommit(parent, head)
	}
	paths, err := git(f.work(), "diff", "--name-only", parent, head)
	if err != nil {
		return err
	}
	if f.live != nil {
		target := f.live.path
		entry, err := git(f.work(), "ls-tree", head, "--", target)
		if err != nil {
			return err
		}
		want := fmt.Sprintf("100%03o blob %s\t%s", f.live.mode, f.live.blob, target)
		if paths != target || f.live.blob == "" || entry != want {
			return errors.New("commit differs from tested source")
		}
		return nil
	}
	value, err := git(f.work(), "show", head+":"+setting)
	if err != nil {
		return err
	}
	if paths != setting || value != "30" {
		return fmt.Errorf("commit %s does not match the validated fix", head)
	}
	return nil
}

// Simulate an independent writer in the bare repository, without touching work.
func (f fixture) advance(branch string) error {
	ref := "refs/heads/" + branch
	head, err := git(f.remote(), "rev-parse", ref)
	if err != nil {
		return err
	}
	next, err := git(f.remote(), "commit-tree", head+"^{tree}", "-p", head, "-m", "chore: concurrent update")
	if err != nil {
		return err
	}
	_, err = git(f.remote(), "update-ref", ref, next, head)
	return err
}
