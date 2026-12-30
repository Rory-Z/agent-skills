package prloop

import (
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
)

// Demo always creates a new fixture. No caller-provided checkout or remote
// can be selected for a fix. The CLI supplies a hard exit for the crash case.
func Demo(scenario string, useCodex bool, out io.Writer, crash func()) error {
	switch scenario {
	case "happy", "pass", "head-before-commit", "head-before-push",
		"review-before-commit", "review-before-push", "scope", "crash-after-push",
		"crash-after-comment", "timeout-after-comment":
	case "native":
		if !useCodex {
			return errors.New("native requires --codex")
		}
	default:
		return fmt.Errorf("unknown demo scenario %q", scenario)
	}
	return start(scenario, useCodex, nil, out, crash)
}

func start(scenario string, useCodex bool, live *experiment, out io.Writer, crash func()) error {
	dir, err := os.MkdirTemp("", "pr-loop-demo-")
	if err != nil {
		return err
	}
	dir, err = filepath.Abs(dir)
	if err != nil {
		return err
	}
	fmt.Fprintln(out, "demo:", dir)
	lockFile, err := lock(dir)
	if err != nil {
		return err
	}
	defer lockFile.Close()

	r := &run{fixture: fixture(dir), out: out, state: State{Run: filepath.Base(dir), Engine: "fixture"}}
	if live != nil {
		r.live = live
		r.state.Engine = "experiment"
		err = r.initPage(live.passing)
	} else {
		if useCodex {
			r.state.Engine = "codex"
			r.native = scenario == "native"
		}
		err = r.init(scenario == "pass")
	}
	if err != nil {
		return err
	}
	if scenario == "scope" {
		r.inherited = "also update the README"
	}
	r.inject = func(point string) error {
		switch scenario {
		case "timeout-" + point:
			return errUnconfirmed
		case "head-" + point:
			return r.advance("topic")
		case "review-" + point:
			if point == "before-commit" {
				// Edit the body in place, preserving both the ID and marker.
				comments, err := r.comments()
				if err != nil {
					return err
				}
				if len(comments) == 0 {
					return errors.New("review missing before edit simulation")
				}
				comments[len(comments)-1].Body = "Edited\n" + comments[len(comments)-1].Body
				return saveJSON(dir, "comments.json", comments)
			}
			_, err := r.post("Superseded\n" + marker(r.state.Head, "blocked"))
			return err
		case "crash-" + point:
			crash()
			return errors.New("crash callback returned")
		}
		return nil
	}
	return r.execute(false)
}

// Resume an offline demo only after proving the outstanding write. A
// confirmed first comment can start the demo's single fix.
func Resume(dir string, out io.Writer) error {
	dir, err := filepath.Abs(dir)
	if err != nil {
		return err
	}
	lockFile, err := lock(dir)
	if err != nil {
		return err
	}
	defer lockFile.Close()
	s, err := Status(dir)
	if err != nil {
		return err
	}
	noPost := s.PostOp == "" && s.PostDigest == "" && s.PostID == 0
	if s.Phase == "done" && s.Pending == "" && noPost {
		fmt.Fprintln(out, s)
		return nil
	}
	if s.Engine == "experiment" {
		return errors.New("live experiments cannot be resumed; inspect the retained run")
	}
	post := s.Phase == "comment-pending" && s.PostOp != "" && s.PostDigest != "" && s.PostID >= 0 && s.Pending == "" && (s.Pushes == 0 || s.Pushes == 1)
	push := s.Phase == "push-pending" && s.Pending != "" && noPost && s.Pushes == 0
	if !post && !push {
		return fmt.Errorf("cannot resume phase %q; inspect the demo directory", s.Phase)
	}
	r := &run{fixture: fixture(dir), state: s, out: out, inject: func(string) error { return nil }}
	return r.execute(true)
}
