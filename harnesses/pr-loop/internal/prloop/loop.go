package prloop

import (
	"errors"
	"fmt"
	"io"
	"os"
	"strings"
	"time"
)

// A recorded review and repair can exercise the same guards as a live
// session. The worker never owns publication, Git or the acceptance checks.
type cycleWorker interface {
	reviewHead(head, diff string) (string, string, error)
	runFix(snapshot, string) error
}

type run struct {
	fixture
	pilot            *pilot
	state            State
	out              io.Writer
	inherited        string
	native           bool
	driver           *sessionDriver
	live             *experiment
	inject           func(point string) error
	evidence         renderEvidence
	previousBlockers string
}

func (r *run) commentOnly() bool {
	return r.pilot != nil && r.state.Grant.CommentOnly
}

func (r *run) checkpoint(phase string) error {
	previous := r.state.Phase
	if r.live != nil {
		r.state.Tokens = r.live.used()
	}
	r.state.Phase = phase
	r.state.Updated = time.Now().UTC()
	dir := string(r.fixture)
	var notice string
	if r.pilot != nil {
		dir = r.pilot.dir
		notice = r.state.developmentNotice(previous)
	}
	if err := saveJSON(dir, "state.json", r.state); err != nil {
		return err
	}
	fmt.Fprintln(r.out, r.state)
	if r.pilot != nil && phase == "blocked" {
		r.state.blockedHelp(r.work(), r.out)
	}
	if r.pilot != nil && r.state.WriterPID == 0 {
		r.state.pushHelp(r.out)
	}
	if r.pilot != nil && r.out == os.Stdout && os.Getenv("REX_BLOCK") != "" && (previous != phase || r.state.WriterPID == 0) {
		if info, err := os.Stdout.Stat(); err == nil && info.Mode()&os.ModeCharDevice != 0 {
			fmt.Fprint(r.out, r.state.rexStatus())
		}
	}
	if notice != "" {
		if err := r.state.Grant.queueNotice(notice); err != nil {
			fmt.Fprintln(r.out, "Warning: development notification unconfirmed. Check pr-loop status", r.state.Grant.Target.url())
		} else {
			fmt.Fprintln(r.out, "Queued the result in the development session.")
		}
	}
	return nil
}

func (r *run) observeRemote() (snapshot, error) {
	s, _, err := r.readRemote()
	if err != nil {
		return snapshot{}, err
	}
	r.observed(s)
	return s, nil
}

func (r *run) observed(s snapshot) {
	if r.state.Head != s.head {
		r.state.Blockers = ""
	}
	r.state.Base, r.state.Head = s.base, s.head
	r.state.ReviewDigest = bodyDigest(s.result.Body)
	r.state.ReviewAuthor = s.result.Author
	r.state.CommentID = s.result.ID
	r.state.Review = s.result.verdict(s.head)
	if r.state.Review == "" {
		r.state.Review = "none"
	}
	if r.pilot != nil {
		r.state.CI = "unknown"
		return
	}
	// The fixture reports a pending check for each new head.
	r.state.CI = "pending"
}

// Compare the whole Effective Review Result. An edit can preserve its ID,
// author and final marker while changing the finding that authorized a fix.
func (r *run) guard(want snapshot, local, status string) error {
	if !r.commentOnly() {
		if err := r.checkWork(local, status); err != nil {
			return err
		}
	}
	got, _, err := r.readRemote()
	if err != nil {
		return err
	}
	switch {
	case got.base != want.base || got.head != want.head:
		return fmt.Errorf("remote refs changed: expected base=%s head=%s, got base=%s head=%s",
			want.base, want.head, got.base, got.head)
	case got.result.ID != want.result.ID:
		return fmt.Errorf("effective review changed (was #%d, now #%d)", want.result.ID, got.result.ID)
	case got.result != want.result:
		return fmt.Errorf("effective review changed: comment #%d was edited", want.result.ID)
	}
	if r.pilot != nil && r.state.Grant.Evidence != "" {
		return r.checkEvidence(r.pilot.pr)
	}
	return nil
}

func (r *run) execute(resuming bool) error {
	r.state.Reason = ""
	var err error
	if r.pilot != nil {
		r.state.WriterPID = os.Getpid()
		r.state.WriterStart, err = writerStart(r.state.WriterPID)
		if err != nil {
			return err
		}
		if resuming {
			if err := r.checkpoint(r.state.Phase); err != nil {
				return err
			}
		}
		err = r.pilotCycle(resuming)
		if r.state.Review == "blocked" && r.state.PostOp == "" {
			r.state.CI = r.pilot.api.ci(r.state.Grant.Target, r.state.Head)
		}
		r.state.WriterPID, r.state.WriterStart = 0, ""
	} else {
		err = r.cycle(resuming)
	}
	if err != nil {
		r.state.Reason = err.Error()
		if errors.Is(err, errUnconfirmed) {
			return errors.Join(err, r.checkpoint(r.state.Phase))
		}
		return errors.Join(err, r.checkpoint("blocked"))
	}
	if err := r.checkpoint("done"); err != nil {
		return err
	}
	// A crash before the terminal checkpoint must leave a resumable worktree.
	if r.pilot != nil && !r.commentOnly() {
		err := r.checkWork(r.state.Head, "")
		if err == nil {
			_, err = git(r.dev(), "worktree", "remove", r.work())
		}
		if err != nil {
			fmt.Fprintln(r.out, "Review complete. Inspect the retained worktree", r.work())
		}
	}
	return nil
}

func (r *run) cycle(resuming bool) error {
	var s snapshot
	var err error
	if resuming && r.state.PostOp != "" {
		s, err = r.confirmReview()
	} else if resuming {
		s, err = r.confirmPush()
	} else {
		if err := r.syncWork(); err != nil {
			return err
		}
		s, err = r.observeRemote()
	}
	if err != nil {
		return err
	}
	switch r.state.Engine {
	case "fixture":
		if r.state.Sessions != (Sessions{}) {
			return errors.New("cannot switch a Codex run to fixture mode")
		}
	case "experiment", "codex":
		if err := r.checkWork(s.head, ""); err != nil {
			return err
		}
		if resuming {
			reviews := r.state.Pushes
			if r.state.Phase == "comment-pending" {
				reviews++
			}
			if !r.state.Sessions.valid() || r.state.Sessions.Reviews != reviews || r.state.Sessions.Fixes != r.state.Pushes {
				return errors.New("invalid saved Codex sessions for demo recovery")
			}
		}
		cli, err := openCLI(r.fixture, resuming)
		if err != nil {
			return err
		}
		r.driver = &sessionDriver{codexCLI: cli}
		if r.live != nil {
			r.driver.live = r.live
			if err := r.checkpoint("preflight"); err != nil {
				return err
			}
			if err := r.prepareExperiment(); err != nil {
				return err
			}
			if err := r.checkpoint("development"); err != nil {
				return err
			}
		} else {
			server := r.driver.model.start()
			defer server.Close()
			r.driver.endpoint = server.URL
		}
		if !resuming {
			if err := r.handoff(); err != nil {
				return err
			}
		}
	default:
		return errors.New("unknown demo engine")
	}
	return r.reviewLoop(s, resuming, r)
}

// Keep the full comment for race checks. Only blocking findings reach
// the fixer and the regression recorder.
func (s snapshot) forFix() snapshot {
	s.result.Body = postLine.ReplaceAllString(s.result.Body, "")
	before, after, found := strings.Cut(s.result.Body, advisorySection)
	if found {
		_, footer, ok := strings.Cut(after, "\n\nReviewed base: ")
		s.result.Body = before
		if ok {
			s.result.Body += "\n\nReviewed base: " + footer
		}
	}
	return s
}

func (s snapshot) blockers() string {
	body, _, _ := strings.Cut(s.forFix().result.Body, "\n\nReviewed base: ")
	return body
}

func (r *run) reviewLoop(s snapshot, resuming bool, worker cycleWorker) error {
	reconciled := resuming && r.state.Phase == "comment-pending"
	var err error
	for {
		if err := r.checkWork(s.head, ""); err != nil {
			return err
		}
		if !reconciled {
			s, err = r.reviewAndPublish(s, worker)
			if err != nil {
				return err
			}
		}
		reconciled = false
		verdict := s.result.verdict(s.head)
		switch verdict {
		case "pass":
			if r.pilot != nil {
				r.state.CI = r.pilot.api.ci(r.state.Grant.Target, s.head)
				return r.guard(s, s.head, "")
			}
			if err := r.guard(s, s.head, ""); err != nil {
				return err
			}
			_, err = git(r.dev(), "worktree", "remove", r.work())
			return err
		case "changes-requested":
			if r.pilot == nil && resuming && r.state.Pushes != 0 {
				return errors.New("recovered head still needs changes; inspect the fixture")
			}
			if r.live != nil && r.live.record != nil {
				if err := r.live.record(r, s.forFix()); err != nil {
					return err
				}
			}
			if r.live != nil && r.state.Pushes >= maxPushes {
				return fmt.Errorf("fix budget exhausted after %d confirmed pushes", r.state.Pushes)
			}
			if err := r.fixAndPush(s, worker); err != nil {
				return err
			}
			s, err = r.confirmPush()
			if err != nil {
				return err
			}
		default:
			return errors.New("review blocked")
		}
	}
}

func (r *run) reviewDiff(s snapshot) (string, error) {
	if r.commentOnly() {
		g := r.state.Grant
		diff, err := r.pilot.api.get(fmt.Sprintf("%s/pulls/%d", g.Target.root(), g.Target.Number), ".diff")
		if err != nil {
			return "", err
		}
		// The PR diff URL floats. Check it again before spending model tokens.
		if err := r.samePR(r.pilot.pr); err != nil {
			return "", err
		}
		return diff, nil
	}
	context := "--unified=0"
	if r.live != nil && r.live.pr != nil {
		context = "--unified=3"
	}
	repo := r.remote()
	if r.pilot != nil {
		repo = r.dev()
		context = "--unified=3"
	}
	return git(repo, "diff", "--no-ext-diff", "--no-textconv", "--no-color", context, s.base+"..."+s.head)
}

func (r *run) reviewAndPublish(s snapshot, worker cycleWorker) (snapshot, error) {
	phase := "reviewing"
	if r.state.Wait != nil {
		phase = "waiting-ci"
	}
	if err := r.checkpoint(phase); err != nil {
		return s, err
	}
	if err := r.checkExperimentTokens(); err != nil {
		return s, err
	}
	diff, err := r.reviewDiff(s)
	if err != nil {
		return s, err
	}
	verdict, body, err := worker.reviewHead(s.head, diff)
	if err != nil {
		return s, err
	}
	if r.pilot == nil && r.live != nil && r.state.Pushes == 0 {
		if err := r.live.checkInitialVerdict(verdict); err != nil {
			return s, err
		}
	}
	return r.publishReview(s, verdict, body)
}

// Only a failed assertion in the candidate's own checks can authorize
// a second edit. Never use arbitrary tool output as a prompt.
type regressionFailure struct {
	feedback string
	blob     string
}

func (e *regressionFailure) Error() string { return e.feedback }

func (r *run) fixAndPush(s snapshot, worker cycleWorker) error {
	if r.pilot != nil {
		return r.pilotFix(s, worker)
	}
	target, subject := setting, "fix: set request timeout to 30 seconds"
	if r.live != nil {
		target, subject = r.live.path, r.live.subject
	}
	phase, status, feedback := "fixing", "", ""
	var failure *regressionFailure
	for {
		if err := r.checkpoint(phase); err != nil {
			return err
		}
		if err := r.checkExperimentTokens(); err != nil {
			return err
		}
		if err := r.guard(s, s.head, status); err != nil {
			return err
		}
		if failure != nil {
			// Porcelain alone cannot detect another edit to the dirty path.
			blob, err := git(r.work(), "hash-object", "--no-filters", "--", target)
			if err != nil {
				return err
			}
			if blob != failure.blob {
				return errors.New("candidate changed after validation")
			}
		}
		if err := worker.runFix(s.forFix(), feedback); err != nil {
			return err
		}
		if err := r.checkpoint("validating"); err != nil {
			return err
		}
		status = " M " + target
		if err := r.guard(s, s.head, status); err != nil {
			return err
		}
		if r.live == nil {
			if err := r.validate(); err != nil {
				return err
			}
			break
		}
		err := r.checkSource(true)
		if err == nil {
			break
		}
		if failure != nil || !errors.As(err, &failure) || failure.feedback == "" || failure.blob == "" {
			return err
		}
		phase, feedback = "correcting", failure.feedback
		fmt.Fprintln(r.out, "validation:", feedback)
	}
	// Leave the edit uncommitted if we cannot start its re-review.
	if err := r.checkExperimentTokens(); err != nil {
		return err
	}
	if err := r.checkpoint("committing"); err != nil {
		return err
	}
	if err := r.inject("before-commit"); err != nil {
		return err
	}
	if err := r.guard(s, s.head, " M "+target); err != nil {
		return err
	}
	if r.live == nil {
		if err := r.validate(); err != nil {
			return err
		}
	}
	if _, err := git(r.work(), "commit", "--only", "-m", subject, "--", target); err != nil {
		return err
	}
	return r.pushCommit(s)
}

func (r *run) pushCommit(s snapshot) error {
	next, err := git(r.work(), "rev-parse", "HEAD")
	if err != nil {
		return err
	}
	if err := r.checkCommit(next, s.head); err != nil {
		return err
	}
	if err := r.inject("before-push"); err != nil {
		return err
	}
	r.state.Pending = next
	if err := r.checkpoint("push-pending"); err != nil {
		return err
	}
	if err := r.guard(s, next, ""); err != nil {
		r.state.Pending = "" // No push was attempted.
		return err
	}
	if err := r.push(s.head, next); err != nil {
		return errors.Join(errUnconfirmed, err)
	}
	return r.inject("after-push")
}

// Capture the pre-push evidence before observeRemote updates the snapshot.
// A process dying between Git accepting the push and this check leaves only
// push-pending on disk. Never infer success from the local branch alone.
func (r *run) confirmPush() (snapshot, error) {
	before := r.state
	s, comments, err := r.readRemoteAfter(before.Head)
	for retry := 0; retry < 3 && r.pilot != nil && before.pushLag(err); retry++ {
		delay := time.Second << retry
		fmt.Fprintf(r.out, "Waiting for GitHub to show %s. Rechecking in %s without another push.\n", before.Pending, delay)
		time.Sleep(delay)
		s, comments, err = r.readRemoteAfter(before.Head)
	}
	if err != nil {
		return s, confirmationError(err)
	}
	if s.base != before.Base || (s.head != before.Pending && s.head != before.Head) {
		return s, fmt.Errorf("push unconfirmed: expected %s, remote %s, base %s", before.Pending, s.head, s.base)
	}
	if err := r.checkWork(before.Pending, ""); err != nil {
		return s, err
	}
	if err := r.checkCommit(before.Pending, before.Head); err != nil {
		return s, err
	}
	prior := effective(comments, before.Head, 0)
	if prior.verdict(before.Head) != "changes-requested" || !before.matchesReview(prior) {
		return s, errors.New("effective review changed on the previous head")
	}
	if s.head == before.Head {
		return s, errUnconfirmed
	}
	if s.result.ID != 0 {
		return s, errors.New("concurrent review on pushed head")
	}
	if r.pilot != nil && before.Grant.Evidence != "" {
		r.evidence, r.state.Evidence = renderEvidence{}, nil
		r.previousBlockers = (snapshot{result: prior}).blockers()
		r.state.Wait = &evidenceWait{Parent: before.Head, CommentID: prior.ID, ReviewDigest: before.ReviewDigest, Until: time.Now().UTC().Add(renderWait)}
	}
	r.observed(s)
	r.state.Pending = ""
	r.state.CommitTree = ""
	r.state.Pushes++
	return s, nil
}
