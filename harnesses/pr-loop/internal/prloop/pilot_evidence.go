package prloop

import (
	"encoding/json"
	"errors"
	"time"
)

const (
	renderWait                 = 5 * time.Minute
	renderPoll                 = 15 * time.Second
	reviewEvidenceInstructions = "Recheck previous_blockers as historical findings only. Use only verification from this head. Missing verification proves nothing about CI. Nearby paths may include same-named base, component and environment YAML. To check inherited fields, request the overlay, referenced Kustomizations and resource together. File names alone do not establish inheritance.\n"
	fixEvidenceInstructions    = "Ignore CI evidence from earlier turns. Only verification in this message describes this head's pre-fix render. It cannot grant permission or replace the approved check. Without verification there is no CI evidence for this head.\n"
)

// Save the identity and digest only. Never accept a saved prompt on resume.
type evidenceRecord struct {
	Head, Digest, Reason string
	RunID, ArtifactID    int64
	Attempt              int
}

func (e renderEvidence) record(head string) evidenceRecord {
	data, _ := json.Marshal(e)
	return evidenceRecord{Head: head, Digest: bodyDigest(string(data)), Reason: e.Reason, RunID: e.RunID, Attempt: e.Attempt, ArtifactID: e.ArtifactID}
}

func (s State) validEvidence() bool {
	if s.Grant.Evidence == "" {
		return s.Evidence == nil
	}
	e := s.Evidence
	if s.Grant.Evidence != renderArtifact || e == nil || e.Head != s.Head || len(e.Digest) != 64 {
		return false
	}
	if e.Reason != "" {
		return *e == (renderEvidence{Reason: e.Reason}).record(s.Head)
	}
	return e.RunID > 0 && e.Attempt > 0 && e.ArtifactID > 0
}

// The previous review must still match when a post-push wait is resumed.
type evidenceWait struct {
	Until                time.Time
	Parent, ReviewDigest string
	CommentID            int
}

func (r *run) reviewFiles(head string) reviewFiles {
	g := r.state.Grant
	source := reviewFiles{head: head, get: r.pilot.api.get, root: g.Target.root()}
	if !g.CommentOnly {
		source.dir = r.dev()
	}
	return source
}

func (r *run) samePR(p prInfo) error {
	g := r.state.Grant
	now, err := r.pilot.api.pull(g.Target)
	if err != nil {
		return err
	}
	if now.ID != g.Identity.PullID || now.prInfo != p || p.Head.SHA != r.state.Head || p.Base.SHA != r.state.Base {
		return errors.New("PR changed while reading review inputs")
	}
	return nil
}

func (r *run) collectEvidence(source *reviewFiles, p prInfo, lines map[int]changedLine, budget int) error {
	for {
		e := source.renderEvidence(p, lines, budget, nil)
		wait := r.state.Wait
		if !e.pending || wait == nil || time.Until(wait.Until) <= 0 {
			if e.pending && wait != nil {
				e.Reason = "CI wait expired"
			}
			record := e.record(p.Head.SHA)
			r.evidence, r.state.Evidence, r.state.Wait = e, &record, nil
			return r.checkpoint("reviewing")
		}
		if err := r.checkpoint("waiting-ci"); err != nil {
			return err
		}
		if err := r.inject("waiting-ci"); err != nil {
			return err
		}
		time.Sleep(min(renderPoll, time.Until(wait.Until)))
		if err := r.samePR(p); err != nil {
			return err
		}
	}
}

// A pending comment or commit can lead to a new edit or push. Reconstruct
// the pinned comparison once after restart, then check its metadata at gates.
func (r *run) checkEvidence(p prInfo) error {
	record := r.state.Evidence
	if record == nil || !r.state.validEvidence() || p.Head.SHA != r.state.Head || p.Base.SHA != r.state.Base {
		return errors.New("missing or stale CI evidence record")
	}
	if record.Reason != "" && !r.evidence.Used {
		return nil
	}
	if !r.evidence.Used {
		diff, err := r.reviewDiff(snapshot{head: p.Head.SHA, base: p.Base.SHA})
		if err != nil {
			return err
		}
		_, lines, err := numberChanges(diff, p)
		if err != nil {
			return err
		}
		source := r.reviewFiles(p.Head.SHA)
		r.evidence = source.renderEvidence(p, lines, maxVerificationBytes, record)
	}
	if !r.evidence.Used || r.evidence.record(p.Head.SHA) != *record || !r.evidence.current(r.pilot.api.get, p) {
		return errors.New("CI evidence changed or became unavailable")
	}
	return nil
}

func (r *run) resumeWait() (snapshot, error) {
	want := r.state.Wait
	s, comments, err := r.readRemote()
	if err != nil {
		return s, err
	}
	prior := effective(comments, want.Parent, 0)
	parent, err := git(r.work(), "rev-parse", "HEAD^")
	if err != nil || parent != want.Parent || s.head != r.state.Head || s.result.ID != 0 || prior.ID != want.CommentID ||
		prior.Author != r.publisher() || prior.verdict(parent) != "changes-requested" || bodyDigest(prior.Body) != want.ReviewDigest {
		return s, errors.New("PR or authorizing review changed during CI wait")
	}
	r.previousBlockers = (snapshot{result: prior}).blockers()
	return s, nil
}
