package prloop

import (
	"encoding/json"
	"errors"
	"io"
	"os"
)

type tokenUsage struct {
	Input  int64 `json:"input_tokens"`
	Cached int64 `json:"cached_input_tokens"`
	Output int64 `json:"output_tokens"`
}

func (u tokenUsage) valid() bool {
	return u.Input > 0 && u.Cached >= 0 && u.Cached <= u.Input && u.Output > 0
}

type turnStats struct {
	Model, Role, Effort    string
	Milliseconds           int64
	Calls, Commands, Edits int
	compacted              bool
	tokenUsage
}

// In Codex 0.180, turn.completed includes inherited and previously recorded
// thread history. Count only the model calls in the latest task of this
// experiment's private rollout and check its final total against the CLI.
func (s *turnStats) measure(home, thread string, previous []turnStats) error {
	path, err := rollout(home, thread)
	if err != nil {
		return err
	}
	file, err := os.Open(path)
	if err != nil {
		return err
	}
	defer file.Close()
	// The fix thread inherits development, then accumulates only its own
	// turns. Each new Review Session starts its own cumulative total.
	var inherited tokenUsage
	for i := len(previous) - 1; i >= 0; i-- {
		turn := previous[i]
		if s.Role == "fix" && (turn.Role == "inherited" || turn.Role == "development" || turn.Role == "fix") ||
			s.Role == "re-review" && (turn.Role == "review" || turn.Role == "re-review") {
			inherited.Input += turn.Input
			inherited.Cached += turn.Cached
			inherited.Output += turn.Output
		}
		if s.Role == "re-review" && turn.Role == "review" {
			break
		}
	}
	return s.readUsage(file, inherited)
}

func (s *turnStats) readUsage(r io.Reader, inherited tokenUsage) error {
	var total, sum tokenUsage
	var active, complete, recorded bool
	calls := 0
	dec := json.NewDecoder(r)
	for {
		var event struct {
			Type    string
			Payload struct {
				Type  string
				Usage tokenUsage
				Info  struct {
					Last  tokenUsage `json:"last_token_usage"`
					Total tokenUsage `json:"total_token_usage"`
				}
			}
		}
		err := dec.Decode(&event)
		if err == io.EOF {
			break
		}
		if err != nil {
			return errors.New("invalid experiment usage log")
		}
		u := event.Payload.Usage
		switch event.Type {
		case "compacted":
			s.compacted = true
			continue
		case "token_usage_record":
			if !active {
				continue
			}
			// During compaction token_count also reports old totals and
			// window estimates. Prefer per-call records when available.
			if !recorded {
				recorded, calls, sum = true, 0, tokenUsage{}
			}
		case "event_msg":
			switch event.Payload.Type {
			case "context_compacted":
				s.compacted = true
				continue
			case "task_started":
				active, complete, recorded = true, false, false
				calls, sum, total = 0, tokenUsage{}, tokenUsage{}
				continue
			case "task_complete":
				complete, active = active, false
				continue
			case "token_count":
				if !active {
					continue
				}
				total = event.Payload.Info.Total
				if recorded {
					continue
				}
				u = event.Payload.Info.Last
			default:
				continue
			}
		default:
			continue
		}
		if !u.valid() {
			return errors.New("invalid model call usage")
		}
		sum.Input += u.Input
		sum.Cached += u.Cached
		sum.Output += u.Output
		calls++
	}
	expected := tokenUsage{Input: inherited.Input + sum.Input, Cached: inherited.Cached + sum.Cached, Output: inherited.Output + sum.Output}
	if !complete || calls == 0 || total != s.tokenUsage || total != expected {
		return errors.New("incomplete or inconsistent Codex usage")
	}
	s.tokenUsage, s.Calls = sum, calls
	return nil
}
