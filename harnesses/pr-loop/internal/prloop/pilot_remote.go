package prloop

import (
	"context"
	"encoding/base64"
	"errors"
	"fmt"
	"strings"
	"syscall"
	"time"
)

type pilot struct {
	api        *githubAPI
	transport  gitTransport
	dir, rules string
	pr         prInfo
}

// The API and Git transport use one credential. Only this Git process
// receives it, with no credential helper, user configuration or redirects.
func (a *githubAPI) git(dir string, args ...string) (string, error) {
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Minute)
	defer cancel()
	cmd := gitCommand(ctx, dir, args...)
	basic := base64.StdEncoding.EncodeToString([]byte("x-access-token:" + a.token))
	cmd.Env = append(cmd.Env, "GIT_ALLOW_PROTOCOL=https", "GIT_TERMINAL_PROMPT=0", "GIT_CONFIG_COUNT=3",
		"GIT_CONFIG_KEY_0=http.https://github.com/.extraHeader", "GIT_CONFIG_VALUE_0=Authorization: Basic "+basic,
		"GIT_CONFIG_KEY_1=http.followRedirects", "GIT_CONFIG_VALUE_1=false",
		"GIT_CONFIG_KEY_2=credential.helper", "GIT_CONFIG_VALUE_2=")
	cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
	cmd.Cancel = func() error { return syscall.Kill(-cmd.Process.Pid, syscall.SIGKILL) }
	out, err := cmd.Output()
	if err != nil {
		return "", fmt.Errorf("GitHub Git transport failed: %w", err)
	}
	return strings.TrimSuffix(string(out), "\n"), nil
}

func (r *run) publisher() string {
	if r.pilot != nil {
		return r.state.Grant.Identity.Publisher.Login
	}
	return reviewer
}

func (r *run) post(body string) (comment, error) {
	if r.pilot == nil {
		return r.fixture.post(body)
	}
	g := r.state.Grant
	return r.pilot.api.createComment(g.Target, g.Identity.Publisher, body)
}

func (r *run) push(parent, next string) error {
	if r.pilot == nil {
		return r.fixture.push(parent, next)
	}
	if r.state.Grant.CommentOnly {
		return errors.New("comment-only authorization forbids pushes")
	}
	id := r.state.Grant.Identity
	return r.pushTo(parent, next, id.HeadRef, id.CloneURL, r.pilot.transport)
}

func confirmationError(err error) error {
	if errors.Is(err, errConflict) {
		return err
	}
	return errors.Join(errUnconfirmed, err)
}

// Use private Git metadata so a checkout's URL rewrites, hooks and
// credential helpers cannot influence publication.
func (r *run) checkout() error {
	g := r.state.Grant
	id := g.Identity
	if !pilotPath.MatchString(id.HeadRef) || !pilotPath.MatchString(id.BaseRef) {
		return errors.New("unsupported branch name")
	}
	if _, err := git(string(r.fixture), "init", "--template=", "-b", "local", "dev"); err != nil {
		return err
	}
	for _, ref := range []string{id.HeadRef, id.BaseRef} {
		if _, err := git(r.dev(), "check-ref-format", "refs/heads/"+ref); err != nil {
			return err
		}
	}
	if _, err := r.pilot.transport(r.dev(), "fetch", "--no-tags", "--no-recurse-submodules", id.CloneURL,
		"refs/heads/"+id.HeadRef+":refs/remotes/origin/topic", "refs/heads/"+id.BaseRef+":refs/remotes/origin/base"); err != nil {
		return err
	}
	refs, err := git(r.dev(), "rev-parse", "refs/remotes/origin/topic", "refs/remotes/origin/base")
	if err != nil || refs != g.Head+"\n"+id.Base {
		return errors.New("Git fetched different refs than the approved PR")
	}
	if _, err = git(r.dev(), "worktree", "add", "--detach", r.work(), g.Head); err != nil {
		return err
	}
	return r.checkWork(g.Head, "")
}

func (r *run) readRemote() (snapshot, []comment, error) {
	return r.readRemoteAfter("")
}

var errParentVisible = errors.New("GitHub still reports the parent commit")

func (s State) pushLag(err error) bool {
	if err == errParentVisible {
		return true
	}
	var m *headMismatch
	return errors.As(err, &m) && m.id == s.Grant.Identity &&
		(m.pr == s.Head && m.other == s.Pending || m.pr == s.Pending && m.other == s.Head)
}

func (r *run) readRemoteAfter(parent string) (snapshot, []comment, error) {
	if r.pilot == nil {
		return r.fixture.readRemote()
	}
	g := r.state.Grant
	a := r.pilot.api
	p, err := a.pull(g.Target)
	if err != nil {
		return snapshot{}, nil, err
	}
	id, err := a.identity(g.Target, p, g.CommentOnly)
	if err != nil {
		return snapshot{}, nil, err
	}
	if id != g.Identity {
		return snapshot{}, nil, fmt.Errorf("%w: changed account, target, base or PR scope", errConflict)
	}
	// A PR catching up mid-scan would look like a concurrent review change.
	// Only push confirmation supplies a parent. Pre-push guards still scan it.
	if p.Head.SHA == parent {
		if err := r.checkRemoteRefs(id, parent); err != nil {
			return snapshot{}, nil, err
		}
		return snapshot{}, nil, errParentVisible
	}
	cs, err := a.scan(g.Target, p, g.Trusted)
	if err != nil {
		return snapshot{}, nil, err
	}
	if !g.CommentOnly {
		if err := r.checkRemoteRefs(id, p.Head.SHA); err != nil {
			return snapshot{}, nil, err
		}
	}
	r.pilot.pr = p.prInfo
	return snapshot{base: id.Base, head: p.Head.SHA, result: effective(cs, p.Head.SHA, 0)}, cs, nil
}

func (r *run) checkRemoteRefs(id targetIdentity, sha string) error {
	refs, err := r.pilot.transport(r.dev(), "ls-remote", "--refs", id.CloneURL, "refs/heads/"+id.HeadRef, "refs/heads/"+id.BaseRef)
	if err != nil {
		return err
	}
	heads := strings.Split(refs, "\n")
	base := id.Base + "\trefs/heads/" + id.BaseRef
	if len(heads) != 2 {
		return errors.New("Git and GitHub PR refs disagree")
	}
	if heads[1] == base {
		heads[0], heads[1] = heads[1], heads[0]
	}
	head, ok := strings.CutSuffix(heads[1], "\trefs/heads/"+id.HeadRef)
	if heads[0] != base || !ok || !commitID.MatchString(head) {
		return errors.New("Git and GitHub PR refs disagree")
	}
	if head != sha {
		return &headMismatch{id, sha, head, "Git ref"}
	}
	return nil
}
