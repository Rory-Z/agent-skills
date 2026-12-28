package prloop

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
)

// Only edits to explicitly authorized regular files can enter the index.
func (r *run) candidate(head string) ([]string, error) {
	status, err := git(r.work(), "status", "--porcelain", "--untracked-files=all", "--ignored=matching")
	if err != nil {
		return nil, err
	}
	var paths []string
	for _, row := range strings.Split(status, "\n") {
		path, modified := strings.CutPrefix(row, " M ")
		if !modified || !slices.Contains(r.state.Grant.Allow, path) {
			return nil, errors.New("expected unstaged edits only to approved paths")
		}
		info, err := os.Lstat(filepath.Join(r.work(), path))
		if err != nil || !info.Mode().IsRegular() {
			return nil, errors.New("expected a regular file")
		}
		paths = append(paths, path)
	}
	if err := r.checkWork(head, status); err != nil {
		return nil, err
	}
	return paths, nil
}

func (r *run) commitSubject() string {
	return fmt.Sprintf("fix: address review findings for PR #%d", r.state.Grant.Target.Number)
}

// Match immutable tree entries, including modes. Reject additions,
// deletions, renames, type changes and changes outside the grant.
func (r *run) checkTree(parent, tree string) error {
	if !commitID.MatchString(parent) || !commitID.MatchString(tree) {
		return errors.New("invalid candidate tree")
	}
	raw, err := gitRaw(r.work(), "diff-tree", "-r", "--no-renames", "--no-commit-id", "--raw", "-z", parent, tree)
	if err != nil {
		return err
	}
	fields := strings.Split(strings.TrimSuffix(raw, "\x00"), "\x00")
	if len(fields)%2 != 0 {
		return errors.New("missing or invalid candidate changes")
	}
	for i := 0; i < len(fields); i += 2 {
		attr := strings.Fields(fields[i])
		if len(attr) != 5 || attr[4] != "M" || attr[0] != ":"+attr[1] || attr[1] != "100644" && attr[1] != "100755" ||
			!slices.Contains(r.state.Grant.Allow, fields[i+1]) {
			return errors.New("commit changed scope or file mode")
		}
	}
	return nil
}

// Test a separate checkout of the exact index. Test artifacts never
// enter the worktree or share its Git metadata.
func (r *run) checkCandidate(tree string) error {
	dir, err := os.MkdirTemp(string(r.fixture), "validate-")
	if err != nil {
		return err
	}
	defer os.RemoveAll(dir)
	if _, err = git(r.work(), "checkout-index", "--all", "--prefix="+dir+"/"); err != nil {
		return err
	}
	if got, err := git(r.work(), "write-tree"); err != nil || got != tree {
		return errors.New("index changed before validation")
	}
	if _, err = r.sandbox(dir, true, "/bin/sh", "-ec", r.state.Grant.Check); err != nil {
		return fmt.Errorf("approved check failed in isolated checkout: %w", err)
	}
	return nil
}

func (r *run) pilotFix(s snapshot, worker cycleWorker) error {
	if err := r.checkpoint("fixing"); err != nil {
		return err
	}
	if err := r.checkTokens(); err != nil {
		return err
	}
	if err := r.guard(s, s.head, ""); err != nil {
		return err
	}
	if err := worker.runFix(s.forFix(), ""); err != nil {
		return err
	}
	if err := r.checkpoint("validating"); err != nil {
		return err
	}
	if err := r.checkTokens(); err != nil {
		return err
	}
	paths, err := r.candidate(s.head)
	if err != nil {
		return err
	}
	if _, err := git(r.work(), append([]string{"add", "--"}, paths...)...); err != nil {
		return err
	}
	tree, err := git(r.work(), "write-tree")
	if err != nil {
		return err
	}
	if err := r.checkTree(s.head, tree); err != nil {
		return err
	}
	if err := r.checkCandidate(tree); err != nil {
		return err
	}
	r.state.CommitTree = tree
	if err := r.checkpoint("commit-pending"); err != nil {
		return err
	}
	if err := r.inject("before-commit"); err != nil {
		return err
	}
	if err := r.guard(s, s.head, "M  "+strings.Join(paths, "\nM  ")); err != nil {
		return err
	}
	if got, err := git(r.work(), "write-tree"); err != nil || got != tree {
		return errors.New("index changed after validation")
	}
	user := r.state.Grant.Identity.Publisher
	email := fmt.Sprintf("%d+%s@users.noreply.github.com", user.ID, user.Login)
	cmd := gitCommand(context.Background(), r.work(), "commit", "-m", r.commitSubject())
	cmd.Env = append(cmd.Env, "GIT_AUTHOR_NAME="+user.Login, "GIT_AUTHOR_EMAIL="+email,
		"GIT_COMMITTER_NAME="+user.Login, "GIT_COMMITTER_EMAIL="+email)
	if err := cmd.Run(); err != nil {
		return fmt.Errorf("local fix commit failed: %w", err)
	}
	if err := r.inject("after-commit"); err != nil {
		return err
	}
	return r.pushCommit(s)
}

func (r *run) verifyCommit(parent, head string) error {
	if !commitID.MatchString(head) {
		return errors.New("invalid local commit")
	}
	got, err := git(r.work(), "show", "-s", "--format=%T%n%B", head)
	if err != nil || got != r.state.CommitTree+"\n"+r.commitSubject()+"\n" {
		return errors.New("fix commit does not match the recorded tree and message")
	}
	return r.checkTree(parent, r.state.CommitTree)
}
