package prloop

import (
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
	"time"
)

func stateRoot() (string, error) {
	base := os.Getenv("XDG_STATE_HOME")
	if base == "" {
		home, err := os.UserHomeDir()
		if err != nil {
			return "", err
		}
		base = filepath.Join(home, ".local", "state")
	}
	if !filepath.IsAbs(base) || strings.ContainsAny(base, "*?[\\") {
		return "", errors.New("expected absolute state directory without glob characters")
	}
	return filepath.Join(base, "pr-loop", "github.com"), nil
}

func (g grant) stateDir() (string, error) {
	root, err := stateRoot()
	if err != nil {
		return "", err
	}
	return filepath.Join(root, strconv.FormatInt(g.Identity.RepositoryID, 10), strconv.Itoa(g.Target.Number)), nil
}

func privateDir(dir string) error {
	info, err := os.Lstat(dir)
	if err != nil || !info.IsDir() || info.Mode().Perm()&0077 != 0 || info.Sys().(*syscall.Stat_t).Uid != uint32(os.Getuid()) {
		return errors.New("expected a private state directory owned by the current user")
	}
	return nil
}

// Run previews the complete grant unless the caller supplies its digest.
// No model, checkout, state creation or write occurs during preview.
func Run(opts RunOptions, approval string, out io.Writer) error {
	if _, err := opts.validate(); err != nil {
		return err
	}
	p, err := connect()
	if err != nil {
		return err
	}
	return p.start(opts, approval, out)
}

func connect() (*pilot, error) {
	rules, err := pilotRules()
	if err != nil {
		return nil, err
	}
	a, err := githubLogin()
	if err != nil {
		return nil, err
	}
	return &pilot{api: a, transport: a.git, rules: rules}, nil
}

func (p *pilot) start(opts RunOptions, approval string, out io.Writer) error {
	g, err := p.api.plan(opts, p.rules)
	if err != nil {
		return err
	}
	if approval == "" {
		if g.Evidence != "" {
			if _, err := fmt.Fprintln(out, "CI evidence: read Actions logs and the kubernetes-rendered artifact for each eligible head. Send field comparisons and related YAML file names to Codex. Missing evidence falls back to the ordinary review."); err != nil {
				return err
			}
		}
		if g.CommentOnly {
			fmt.Fprintln(out, "Preview only. Comment-only publication sends review data including nearby file names to Codex and posts at most one Review Result. No development history, fixes, commits or pushes.")
		} else {
			if _, err := fmt.Fprintln(out, "Preview only. The run shares review data and development history with Codex in separate sessions and posts Review Results. It may push fixes for blocking findings to the PR branch. Fixes can add, edit, move or delete regular text files across the repository, including CI workflows, repository instructions and the Spec.",
				"Validation runs /bin/sh -ec with "+checkPath+"."); err != nil {
				return err
			}
		}
		if g.NotifyHome != "" {
			fmt.Fprintln(out, "Queue the outcome in the original development session with codex queue. This can start a model turn and use additional tokens, including after recovery.")
		}
		if err := json.NewEncoder(out).Encode(g); err != nil {
			return err
		}
		_, err = fmt.Fprintf(out, "Maximum %d pushes. No token limit. Confirm this exact plan by adding --publish %s\n", g.pushLimit(), g.approval())
		return err
	}
	if approval != g.approval() {
		return errors.New("approval does not match this PR, identity, evidence or scope; preview the plan again")
	}
	p.dir, err = g.stateDir()
	if err != nil {
		return err
	}
	if err = os.MkdirAll(p.dir, 0700); err != nil {
		return err
	}
	if err := privateDir(p.dir); err != nil {
		return err
	}
	lockFile, err := lock(p.dir)
	if err != nil {
		return err
	}
	defer lockFile.Close()
	prev, err := savedRun(p.dir)
	if err == nil {
		if !prev.canArchive() {
			return errors.New("prior run has unfinished work; inspect status before starting another run")
		}
		previous := filepath.Join(p.dir, prev.Run)
		if err := privateDir(previous); err != nil {
			return err
		}
		if err := saveJSON(previous, "state.json", prev); err != nil {
			return err
		}
	} else if !os.IsNotExist(err) {
		return err
	}
	root, err := os.MkdirTemp(p.dir, "run-")
	if err != nil {
		return err
	}
	state := State{Engine: "github", Run: filepath.Base(root), Grant: g, Approval: approval, Head: g.Head, Base: g.Identity.Base, CI: "unknown"}
	return p.execute(state, false, out)
}

// A crash outside a write window may leave work to inspect. A fresh
// approval keeps that directory intact and starts in a separate one.
func (s State) canArchive() bool {
	if s.PostOp != "" || s.PostDigest != "" || s.PostID != 0 || s.Pending != "" {
		return false
	}
	switch s.Phase {
	case "done", "blocked":
		return true
	case "preparing", "forking", "handed-off", "reviewing", "waiting-ci", "fixing", "validating":
		return s.CommitTree == "" && s.writer() == "stopped"
	default:
		return false
	}
}

func (p *pilot) execute(state State, resuming bool, out io.Writer) error {
	dir := filepath.Join(p.dir, state.Run)
	if err := privateDir(dir); err != nil {
		return err
	}
	r := &run{fixture: fixture(dir), state: state, pilot: p, out: out, inject: func(string) error { return nil }}
	if !state.Grant.CommentOnly {
		fmt.Fprintln(out, "Work directory", r.work())
	}
	return r.execute(resuming)
}

func (r *run) pilotCycle(resuming bool) error {
	g := r.state.Grant
	var s snapshot
	var err error
	if !resuming {
		if err := r.checkpoint("preparing"); err != nil {
			return err
		}
		if !g.CommentOnly {
			if err := r.checkout(); err != nil {
				return err
			}
		}
		s, err = r.observeRemote()
		if err != nil {
			return err
		}
		if s.head != g.Head || !g.matches(s.result) {
			return errors.New("head or prior review changed after authorization")
		}
		if err := r.prepareSessions(false); err != nil {
			return err
		}
	}

	// A comment-only run never enters the fix loop. On recovery even
	// Codex is unnecessary: only the recorded receipt can be confirmed.
	if g.CommentOnly {
		if resuming {
			_, err = r.confirmReview()
		} else {
			_, err = r.reviewAndPublish(s, r)
		}
		if err != nil {
			return err
		}
		if r.state.Review == "blocked" {
			return errors.New("review blocked")
		}
		r.state.CI = r.pilot.api.ci(g.Target, g.Head)
		return nil
	}
	if !resuming {
		return r.reviewLoop(s, false, r)
	}
	if err := r.prepareSessions(true); err != nil {
		// Partially loaded usage must never replace the saved token count.
		r.live = nil
		return errors.Join(errUnconfirmed, err)
	}
	switch r.state.Phase {
	case "comment-pending":
		s, err = r.confirmReview()
	case "push-pending":
		s, err = r.confirmPush()
	case "waiting-ci":
		s, err = r.resumeWait()
	case "commit-pending":
		s, _, err = r.readRemote()
		if err != nil {
			return confirmationError(err)
		}
		if s.head != r.state.Head || !r.state.matchesReview(s.result) || s.result.Author != r.publisher() || s.result.verdict(s.head) != "changes-requested" {
			return errors.New("authorizing review changed during commit")
		}
		// A saved commit intent can authorize the first push only after
		// verifying the original local commit. Never recreate a commit.
		if err = r.pushCommit(s); err != nil {
			return err
		}
		s, err = r.confirmPush()
	default:
		return errors.New("unknown recovery phase")
	}
	if err != nil {
		return err
	}
	return r.reviewLoop(s, true, r)
}

func savedRun(dir string) (State, error) {
	var s State
	if err := privateDir(dir); err != nil {
		return s, err
	}
	if err := readJSON(filepath.Join(dir, "state.json"), &s); err != nil {
		return s, err
	}
	if s.Grant == nil || s.Engine != "github" || s.Approval != s.Grant.approval() || !strings.HasPrefix(s.Run, "run-") || filepath.Base(s.Run) != s.Run {
		return s, errors.New("inconsistent run identity or approval")
	}
	if err := validateModel(s.Grant.Model, s.Grant.Effort); err != nil {
		return s, err
	}
	if s.Grant.Evidence != "" && s.Grant.Evidence != renderArtifact {
		return s, errors.New("unknown CI evidence policy")
	}
	expected, err := s.Grant.stateDir()
	if err != nil || dir != expected {
		return s, errors.New("unexpected PR state location")
	}
	return s, nil
}

func savedDirs(target string) ([]string, error) {
	root, err := stateRoot()
	if err != nil {
		return nil, err
	}
	pr := "*"
	if target != "" {
		t, err := parseTarget(target)
		if err != nil {
			return nil, err
		}
		pr = strconv.Itoa(t.Number)
	}
	files, err := filepath.Glob(filepath.Join(root, "*", pr, "state.json"))
	if err != nil {
		return nil, err
	}
	var dirs []string
	for _, file := range files {
		dir := filepath.Dir(file)
		s, err := savedRun(dir)
		if err != nil {
			return nil, err
		}
		if target == "" || strings.EqualFold(target, s.Grant.Target.url()) {
			dirs = append(dirs, dir)
		}
	}
	if target != "" && len(dirs) != 1 {
		return nil, errors.New("expected one local run for this PR")
	}
	return dirs, nil
}

func ResumePR(target string, out io.Writer) error {
	dirs, err := savedDirs(target)
	if err != nil {
		return err
	}
	if len(dirs) != 1 || target == "" {
		return errors.New("expected a PR URL")
	}
	return resumePR(dirs[0], target, connect, out)
}

func resumePR(dir, target string, open func() (*pilot, error), out io.Writer) error {
	file, err := lock(dir)
	if err != nil {
		return err
	}
	defer file.Close()
	s, err := savedRun(dir)
	if err != nil {
		return err
	}
	if !strings.EqualFold(s.Grant.Target.url(), target) {
		return errors.New("PR target changed")
	}
	if s.Phase == "done" {
		fmt.Fprintln(out, s)
		return nil
	}
	switch s.Phase {
	case "comment-pending", "commit-pending", "push-pending", "waiting-ci":
	default:
		return fmt.Errorf("cannot resume phase %q. Inspect the run with pr-loop status %s", s.Phase, target)
	}
	if s.Grant.LegacyAllow != nil && !s.Grant.CommentOnly {
		return errors.New("this run has file-specific approval. Use the original binary to reconcile it")
	}
	if !s.recoverable() {
		return errors.New("invalid recovery evidence or push count")
	}
	p, err := open()
	if err != nil {
		return err
	}
	if s.Grant.RulesDigest != rulesDigest(p.rules, s.Grant.Evidence, s.Grant.CommentOnly) {
		return errors.New("review rules changed after authorization")
	}
	p.dir = dir
	return p.execute(s, true, out)
}

func (s State) recoverable() bool {
	if !s.Grant.validSessions(s.Sessions) || s.Pushes < 0 || s.Pushes > s.Grant.pushLimit() ||
		s.Base != s.Grant.Identity.Base || !commitID.MatchString(s.Head) || s.Pushes == 0 && s.Head != s.Grant.Head {
		return false
	}
	if s.Phase == "waiting-ci" {
		return s.Grant.Evidence == renderArtifact && !s.Grant.CommentOnly && s.Wait != nil && !s.Wait.Until.IsZero() &&
			!s.Wait.Until.After(s.Updated.Add(renderWait)) && s.CommentID == 0 &&
			commitID.MatchString(s.Wait.Parent) && s.Wait.Parent != s.Head && (s.Pushes != 1 || s.Wait.Parent == s.Grant.Head) &&
			s.Wait.CommentID > 0 && len(s.Wait.ReviewDigest) == 64 &&
			s.Pushes > 0 && s.Sessions.Reviews == s.Pushes && s.Sessions.Fixes == s.Pushes && s.Evidence == nil && s.Review == "none" &&
			s.PostOp == "" && s.PostDigest == "" && s.PostID == 0 && s.Pending == "" && s.CommitTree == ""
	}
	if s.Sessions.Reviews != s.Pushes+1 || s.Wait != nil || !s.validEvidence() {
		return false
	}
	if s.Phase == "comment-pending" {
		return s.PostOp != "" && s.PostDigest != "" && s.Pending == "" && s.CommitTree == "" && s.Sessions.Fixes == s.Pushes
	}
	return !s.Grant.CommentOnly && s.PostOp == "" && s.PostDigest == "" && s.PostID == 0 && s.Pushes < maxPushes && s.Sessions.Fixes == s.Pushes+1 && s.Review == "changes-requested" &&
		s.ReviewAuthor == s.Grant.Identity.Publisher.Login && commitID.MatchString(s.CommitTree) &&
		(s.Phase == "push-pending" && commitID.MatchString(s.Pending) || s.Phase == "commit-pending" && s.Pending == "")
}

// Linux /proc/<pid>/stat field 22 is the start time in clock ticks.
// The command name in parentheses may itself contain spaces and parentheses.
func writerStart(pid int) (string, error) {
	body, err := os.ReadFile(fmt.Sprintf("/proc/%d/stat", pid))
	if err != nil {
		return "", err
	}
	fields := strings.Fields(string(body[strings.LastIndexByte(string(body), ')')+1:]))
	if len(fields) < 20 {
		return "", errors.New("invalid process record")
	}
	if fields[0] == "Z" {
		return "", os.ErrNotExist
	}
	return fields[19], nil
}

func (s State) writer() string {
	if s.WriterPID == 0 {
		return "stopped"
	}
	start, err := writerStart(s.WriterPID)
	switch {
	case os.IsNotExist(err) || err == nil && start != s.WriterStart:
		return "stopped"
	case err != nil:
		return "unknown"
	case time.Since(s.Updated) > 5*time.Minute:
		return "no-progress-for-5m"
	default:
		return "running"
	}
}

func (s State) pushHelp(out io.Writer) {
	if s.Phase != "push-pending" || s.Grant.LegacyAllow != nil || !s.recoverable() {
		return
	}
	fmt.Fprintln(out, "Do not push again. Once the branch and PR show the pending commit, resume to verify it and continue the approved reviews and fixes.")
	fmt.Fprintln(out, "pr-loop resume", s.Grant.Target.url())
}

func (s State) blockedHelp(work string, out io.Writer) {
	// A pending or rejected publication can still point to the prior result.
	if s.Blockers != "" && s.CommentID != 0 && s.CommentID != s.Grant.PriorID {
		fmt.Fprintln(out, "Blockers from the last confirmed review")
		for _, finding := range strings.Split(s.Blockers, "\n") {
			fmt.Fprintf(out, "  - %q\n", finding)
		}
	} else if s.CommentID == 0 {
		fmt.Fprintln(out, "No confirmed review for this head.")
	} else if s.CommentID == s.Grant.PriorID {
		fmt.Fprintln(out, "The prior Review Result predates this run. This run has no confirmed result.")
	} else {
		fmt.Fprintln(out, "Inspect the linked Review Result.")
	}
	if info, err := os.Lstat(work); err == nil && info.IsDir() {
		fmt.Fprintln(out, "Work directory", work)
		fmt.Fprintln(out, "Inspect any local edits here. A new run starts at the remote PR head without these edits.")
	}
	if !s.canArchive() {
		fmt.Fprintln(out, "Verify the outstanding write on GitHub before starting another run. Keep the saved state.")
		return
	}
	fmt.Fprintln(out, "This run cannot resume. Check the findings before previewing a new run.")
	if s.Grant.LegacyAllow != nil && !s.Grant.CommentOnly {
		fmt.Fprintln(out, "A new plan requests repository-wide fixes. The previous file-specific approval does not carry over.")
	}
	fmt.Fprintln(out, s.Grant.previewCommand())
}

func ShowStatus(target string, watch bool, out io.Writer) error {
	var previous string
	for {
		dirs, err := savedDirs(target)
		if err != nil {
			return err
		}
		var buf strings.Builder
		stopped := false
		if len(dirs) == 0 {
			fmt.Fprintln(&buf, "No saved GitHub runs.")
		}
		for _, dir := range dirs {
			s, err := savedRun(dir)
			if err != nil {
				return err
			}
			writer := s.writer()
			stopped = target != "" && writer == "stopped"
			fmt.Fprintf(&buf, "%s  writer=%s  %s\n", s.Grant.Target.url(), writer, s)
			work := filepath.Join(dir, s.Run, "work")
			if s.Phase == "blocked" && target != "" {
				s.blockedHelp(work, &buf)
				continue
			}
			if stopped {
				s.pushHelp(&buf)
			}
			if _, err := os.Lstat(work); err == nil {
				fmt.Fprintln(&buf, "Work directory", work)
			}
			if s.Phase == "blocked" {
				fmt.Fprintln(&buf, "For details, run pr-loop status", s.Grant.Target.url())
			}
		}
		if buf.String() != previous {
			previous = buf.String()
			if _, err := io.WriteString(out, previous); err != nil {
				return err
			}
		}
		if !watch || stopped {
			return nil
		}
		time.Sleep(2 * time.Second)
	}
}
