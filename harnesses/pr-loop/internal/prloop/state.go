package prloop

import (
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"syscall"
	"time"
)

// Pending names an unconfirmed push. PostOp and PostDigest identify a
// comment without storing the raw body. Neither authorizes a retry.
type State struct {
	WriterPID                        int             `json:",omitempty"`
	WriterStart                      string          `json:",omitempty"`
	NoticeAttempt                    string          `json:",omitempty"`
	Grant                            *grant          `json:",omitempty"`
	Context                          *reviewContext  `json:",omitempty"`
	Evidence                         *evidenceRecord `json:",omitempty"`
	Wait                             *evidenceWait   `json:",omitempty"`
	Approval, CommitTree             string
	ReviewAuthor                     string
	Engine                           string
	Sessions                         Sessions
	Run, Phase, Base, Head, Pending  string
	Review                           string
	Blockers                         string `json:",omitempty"`
	CommentID, PostID                int
	ReviewDigest, PostOp, PostDigest string
	Pushes                           int
	Tokens                           int64
	CI, Reason                       string
	Updated                          time.Time
}

func (s State) String() string {
	review := s.Review
	if review == "" {
		review = "none"
	}
	if s.CommentID != 0 {
		review += fmt.Sprintf(" (#%d)", s.CommentID)
		if s.Grant != nil && s.CommentID == s.Grant.PriorID {
			review = "none  prior=" + review
		}
	}
	line := fmt.Sprintf("%s  %s  head=%s  review=%s  CI=%s  saved=%s",
		s.Run, s.Phase, s.Head, review, s.CI, s.Updated.Format(time.RFC3339))
	if s.Grant != nil && s.Grant.CommentOnly {
		line += "  mode=comment-only"
	}
	if s.Grant != nil && s.Grant.Evidence == renderArtifact {
		switch {
		case s.Phase == "waiting-ci" && s.Wait != nil:
			line += "  evidence=waiting until=" + s.Wait.Until.Format(time.RFC3339)
		case s.Evidence == nil:
			line += "  evidence=pending"
		case s.Evidence.Reason != "":
			line += "  evidence=skipped (" + s.Evidence.Reason + ")"
		default:
			line += fmt.Sprintf("  evidence=used run=%d attempt=%d artifact=%d", s.Evidence.RunID, s.Evidence.Attempt, s.Evidence.ArtifactID)
		}
	}
	if s.Engine == "codex" || s.Engine == "experiment" || s.Engine == "github" {
		line += fmt.Sprintf("  codex: reviews=%d fixes=%d", s.Sessions.Reviews, s.Sessions.Fixes)
	}
	if s.Engine == "experiment" || s.Engine == "github" {
		line += fmt.Sprintf(" pushes=%d/%d tokens=%d", s.Pushes, s.Grant.pushLimit(), s.Tokens)
		if s.Engine == "experiment" {
			line += fmt.Sprintf("/%d", experimentTokenThreshold)
		}
	}
	if s.Pending != "" {
		line += "  unconfirmed=" + s.Pending
	}
	if s.PostOp != "" {
		line += "  unconfirmed-comment=" + s.PostOp
	}
	if s.Grant != nil {
		id := s.CommentID
		if s.PostID != 0 {
			id = s.PostID
		}
		if id > 0 {
			line += fmt.Sprintf("  %s#issuecomment-%d", s.Grant.Target.url(), id)
		}
	}
	if s.Reason != "" {
		line += "  reason=" + strings.ReplaceAll(s.Reason, "\n", " ")
	}
	return line
}

// Only send workflow state to Rex. PR text, commands and errors stay out
// of the terminal protocol, even when a subprocess prints control codes.
func (s State) rexStatus() string {
	state, message := "working", s.Phase
	if s.Phase == "done" {
		state, message = "done", "review passed, CI "+s.CI
		if s.Review == "changes-requested" {
			message = "changes requested, CI " + s.CI
		}
	} else if s.WriterPID == 0 {
		state, message = "error", s.Phase+" - check pr-loop status"
	}
	label := fmt.Sprintf("PR #%d · %s", s.Grant.Target.Number, message)
	return "\x1b]7501;state=" + state + ":app=pr-loop:msg=" + base64.StdEncoding.EncodeToString([]byte(label)) + "\x1b\\"
}

func Status(dir string) (State, error) {
	var s State
	dir = filepath.Clean(dir)
	if !strings.HasPrefix(filepath.Base(dir), "pr-loop-demo-") {
		return s, errors.New("expected a pr-loop demo directory")
	}
	err := readJSON(filepath.Join(dir, "state.json"), &s)
	if err == nil && s.Run != filepath.Base(dir) {
		err = errors.New("demo run ID does not match directory")
	}
	return s, err
}

// Each demo directory owns one PR and its worktrees. Lock its stable
// directory inode, never the state file replaced by checkpoint.
func lock(dir string) (*os.File, error) {
	f, err := os.Open(dir)
	if err != nil {
		return nil, err
	}
	if err := syscall.Flock(int(f.Fd()), syscall.LOCK_EX|syscall.LOCK_NB); err != nil {
		f.Close()
		return nil, fmt.Errorf("cannot lock run: %w", err)
	}
	return f, nil
}

func readJSON(path string, v any) error {
	data, err := os.ReadFile(path)
	if err != nil {
		return err
	}
	return json.Unmarshal(data, v)
}

func saveJSON(dir, name string, v any) error {
	f, err := os.CreateTemp(dir, ".snapshot-*")
	if err != nil {
		return err
	}
	defer os.Remove(f.Name())
	err = json.NewEncoder(f).Encode(v)
	if err == nil {
		err = f.Sync()
	}
	if err = errors.Join(err, f.Close()); err != nil {
		return err
	}
	if err := os.Rename(f.Name(), filepath.Join(dir, name)); err != nil {
		return err
	}
	parent, err := os.Open(dir)
	if err != nil {
		return err
	}
	defer parent.Close()
	return parent.Sync()
}
