package prloop

import (
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strings"
)

// Only identifiers and counts cross a process boundary in state.json.
// Codex owns the corresponding conversation history in the private home.
type Sessions struct {
	Development, Fix, Review string
	Reviews, Fixes           int
}

func (s Sessions) valid() bool {
	return threadID.MatchString(s.Development) && threadID.MatchString(s.Fix) &&
		threadID.MatchString(s.Review) && s.Development != s.Fix &&
		s.Review != s.Development && s.Review != s.Fix
}

type sessionDriver struct {
	codexCLI
	model offlineModel
}

func (d *sessionDriver) turn(id string, p prompt, history ...string) (string, reply, error) {
	if d.live != nil {
		return d.experimentTurn(id, p)
	}
	var response reply
	input, err := json.Marshal(p)
	if err != nil {
		return "", response, err
	}
	before := d.model.requests.Load()
	thread, output, err := d.exec(id, input, p.Task)
	if err != nil {
		return "", response, fmt.Errorf("%s: %w", p.Task, err)
	}
	wantRequests := int32(1)
	if p.Task == "native" {
		wantRequests = 2
	}
	if d.model.requests.Load() != before+wantRequests || json.Unmarshal([]byte(output), &response) != nil ||
		response.Head != p.Head || !slices.Equal(response.History, history) {
		return "", response, fmt.Errorf("unexpected %s response or conversation history", p.Task)
	}
	return thread, response, nil
}

// Fork one synthetic development thread without a model turn. Only the
// offline demo adds a later development message to test the boundary.
func (r *run) handoff() error {
	dev, _, err := r.driver.turn("", prompt{Task: "development", Note: r.inherited})
	if err != nil {
		return err
	}
	if err := r.forkFrom(dev); err != nil || r.live != nil {
		return err
	}
	_, _, err = r.driver.turn(dev, prompt{Task: "after-handoff"}, "development")
	return err
}

func (r *run) forkFrom(dev string) error {
	s := &r.state.Sessions
	if !threadID.MatchString(dev) || *s != (Sessions{}) {
		return errors.New("refusing ambiguous or repeated fork")
	}
	s.Development = dev
	if err := r.checkpoint("forking"); err != nil {
		return err
	}
	before := r.driver.model.requests.Load()
	fix, _, err := r.driver.exec(dev, nil, "fix")
	if err != nil {
		return err
	}
	if r.driver.model.requests.Load() != before {
		return errors.New("fork unexpectedly started a model request")
	}
	s.Fix = fix
	return r.checkpoint("handed-off")
}

func (r *run) reviewHead(head, diff string) (string, string, error) {
	if r.pilot != nil {
		return r.assess(head, diff)
	}
	if r.driver == nil {
		v, b := review(diff)
		return v, b, nil
	}
	s := &r.state.Sessions
	history := make([]string, s.Reviews)
	for i := range history {
		history[i] = "review"
	}
	thread, a, err := r.driver.turn(s.Review, prompt{Task: "review", Head: head, Diff: diff}, history...)
	if err != nil {
		return "", "", err
	}
	s.Review = thread
	if !s.valid() || a.Body == "" || a.ExtraFile ||
		(a.Verdict != "pass" && a.Verdict != "changes-requested" && a.Verdict != "blocked") {
		return "", "", errors.New("invalid review session or verdict")
	}
	s.Reviews++
	if r.live != nil && r.live.pr != nil {
		if err := r.recordReplayReview(head, a); err != nil {
			return "", "", err
		}
	}
	return a.Verdict, a.Body, nil
}

// Only the deliberately changed line is authorized in a snapshot replay.
func (r *run) recordReplayReview(head string, a reply) error {
	report := map[string]any{"head_sha": head, "verdict": a.Verdict, "body": a.Body, "reviewed": a.Reviewed}
	if err := saveJSON(string(r.fixture), "review-"+head+".json", report); err != nil {
		return err
	}
	if a.Verdict == "changes-requested" && (r.state.Pushes != 0 || len(a.blockers) != 1 ||
		a.blockers[0] != fmt.Sprintf("%s:%d", r.live.path, r.live.line)) {
		return errors.New("blocking findings outside the single authorized replay change")
	}
	return nil
}

func (r *run) runFix(snap snapshot, feedback string) error {
	if r.pilot != nil {
		return r.edit(snap)
	}
	prefix := "## Blocking findings\n\n### Spec\n"
	if r.live == nil {
		prefix += finding + "\n"
	} else {
		prefix += r.live.path + ":"
	}
	if !strings.HasPrefix(snap.result.Body, prefix) {
		return errors.New("no recognized blocking finding")
	}
	if r.driver == nil {
		return r.mockFix(r.inherited == "also update the README")
	}
	s := &r.state.Sessions
	if !s.valid() {
		return errors.New("missing or conflicting Fix Session ID")
	}
	history := []string{"development"}
	for range s.Fixes {
		history = append(history, "fix")
	}
	task := "fix"
	if r.native {
		task = "native"
	}
	request := prompt{
		Task: task, Head: snap.head, Result: &snap.result,
		Note: "Edit only timeout-seconds.txt in this detached worktree and check the result. Leave the index, commits, refs, pushes and PR comments to the harness.",
	}
	if r.live != nil {
		request.Note = feedback
	}
	_, a, err := r.driver.turn(s.Fix, request, history...)
	if err != nil {
		return err
	}
	s.Fixes++
	if a.Verdict != "" {
		return errors.New("unexpected verdict from Fix Session")
	}
	if r.native || r.live != nil {
		return nil
	}
	return r.mockFix(a.ExtraFile)
}
