package prloop

import (
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"unicode/utf8"
)

func (g *grant) canFix(path string) bool {
	if g.CommentOnly || g.LegacyAllow != nil || !validPath(path) || strings.EqualFold(path, g.Spec) {
		return false
	}
	name := strings.ToLower(filepath.Base(path))
	switch name {
	case "agents.md", "claude.md", "contributing.md", "context.md", "context-map.md", "codeowners",
		"jenkinsfile", "azure-pipelines.yml", "azure-pipelines.yaml", "bitbucket-pipelines.yml",
		"id_rsa", "id_dsa", "id_ecdsa", "id_ed25519", "kubeconfig":
		return false
	}
	switch filepath.Ext(name) {
	case ".vault", ".key", ".pem", ".p12", ".pfx", ".jks", ".keystore", ".env":
		return false
	}
	return true
}

func (r *run) candidate(head string) ([]string, error) {
	status, err := r.workStatus()
	if err != nil {
		return nil, err
	}
	var paths []string
	for _, row := range strings.Split(status, "\n") {
		if len(row) < 4 || (row[:3] != " M " && row[:3] != " D " && row[:3] != "?? ") {
			return nil, errors.New("expected only unstaged edits, deletions or new files")
		}
		path := row[3:]
		if !r.state.Grant.canFix(path) {
			return nil, errors.New("fix touches a protected or unsupported path")
		}
		if row[:3] != " D " {
			info, err := os.Lstat(filepath.Join(r.work(), path))
			if err != nil || !info.Mode().IsRegular() {
				return nil, errors.New("expected a regular file")
			}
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

// Derive the expected index status from the immutable tree. A move must
// pass both the deletion and addition checks, regardless of similarity.
func (r *run) checkTree(parent, tree string) (string, error) {
	if !commitID.MatchString(parent) || !commitID.MatchString(tree) {
		return "", errors.New("invalid candidate tree")
	}
	raw, err := gitRaw(r.work(), "diff-tree", "-r", "--no-renames", "--no-commit-id", "--raw", "-z",
		"--patch", "--unified=0", "--no-color", "--no-ext-diff", "--no-textconv", parent, tree)
	if err != nil {
		return "", err
	}
	// Git separates the NUL-delimited records from the patch with an extra NUL.
	records, patch, ok := strings.Cut(raw, "\x00\x00")
	if !ok || !utf8.ValidString(patch) || strings.IndexByte(patch, 0) >= 0 || strings.Contains(patch, "\nBinary files ") {
		return "", errors.New("expected a nonempty fix with reviewable UTF-8 text changes")
	}
	if apiKeyPattern.MatchString(patch) {
		return "", errors.New("fix contains an apparent API key")
	}
	fields := strings.Split(records, "\x00")
	if len(fields)%2 != 0 {
		return "", errors.New("missing or invalid candidate changes")
	}
	var staged []string
	regular := func(mode string) bool { return mode == "100644" || mode == "100755" }
	for i := 0; i < len(fields); i += 2 {
		attr := strings.Fields(fields[i])
		path := fields[i+1]
		if len(attr) != 5 || !r.state.Grant.canFix(path) {
			return "", errors.New("invalid or protected commit path")
		}
		old, next, change := strings.TrimPrefix(attr[0], ":"), attr[1], attr[4]
		switch {
		case change == "M" && old == next && regular(next),
			change == "A" && old == "000000" && regular(next),
			change == "D" && regular(old) && next == "000000":
		default:
			return "", errors.New("fix must preserve file modes and change only regular files")
		}
		staged = append(staged, change+"  "+path)
	}
	return strings.Join(staged, "\n"), nil
}

const checkPath = "PATH=/usr/bin:/bin:/usr/local/bin"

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
	if _, err = r.sandbox(dir, true, "/usr/bin/env", checkPath, "/bin/sh", "-ec", r.state.Grant.Check); err != nil {
		var exit *exec.ExitError
		if errors.As(err, &exit) && exit.ExitCode() == 127 {
			err = fmt.Errorf("%w (check command availability on %s)", err, checkPath)
		}
		return fmt.Errorf("approved check failed in isolated checkout: %w", err)
	}
	return nil
}

func (r *run) pilotFix(s snapshot, worker cycleWorker) error {
	if err := r.checkpoint("fixing"); err != nil {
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
	staged, err := r.checkTree(s.head, tree)
	if err != nil {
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
	if err := r.guard(s, s.head, staged); err != nil {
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
	_, err = r.checkTree(parent, r.state.CommitTree)
	return err
}
