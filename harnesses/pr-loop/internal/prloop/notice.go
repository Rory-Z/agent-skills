package prloop

import (
	"context"
	"fmt"
	"os"
	"regexp"
	"strings"
	"time"
)

var noticeRun = regexp.MustCompile(`^run-[0-9]+$`)

// A queued message is a new user turn. Keep PR text, model output, commands
// from the plan and raw errors out of the development conversation.
func (s *State) developmentNotice(previous string) string {
	g := s.Grant
	if g == nil || g.CommentOnly || g.NotifyHome == "" || s.WriterPID != 0 {
		return ""
	}
	if !threadID.MatchString(g.From) || !noticeRun.MatchString(s.Run) ||
		!commitID.MatchString(s.Head) || !githubPR.MatchString(g.Target.url()) {
		return ""
	}
	// Save the attempt with the stop before calling Codex. Repeated resume of
	// the same pending write must not spend another development turn.
	key := s.Phase + ":" + s.Head
	if s.NoticeAttempt == key {
		return ""
	}
	var detail string
	switch s.Phase {
	case "done":
		detail = "The harness left the development checkout untouched."
	case "blocked":
		switch {
		case s.Pending != "" || s.PostOp != "":
			detail = "Verify the outstanding write on GitHub. Do not repeat it."
		case s.Reason == "review blocked":
			detail = "Review needs more evidence."
		case s.Reason == fixBlocked:
			detail = "The Fix Session could not resolve all findings. Check the evidence and permitted paths."
		case strings.HasPrefix(s.Reason, "fix budget exhausted"):
			detail = "Push limit reached."
		case strings.HasPrefix(s.Reason, "approved check failed"):
			detail = "The approved check failed."
		default:
			detail = "Stopped during " + previous + "."
		}
		detail += " The operator can inspect details with pr-loop status " + g.Target.url()
	case "comment-pending", "commit-pending", "push-pending":
		detail = "Write unconfirmed. Do not repeat it."
		if commitID.MatchString(s.Pending) {
			detail += " Pending commit " + s.Pending + "."
		}
		detail += " After verification, the operator can continue with pr-loop resume " + g.Target.url()
	default:
		return ""
	}
	s.NoticeAttempt = key
	review, link := "none", g.Target.url()
	if s.Sessions.Reviews > 0 && s.CommentID > 0 && s.CommentID != g.PriorID {
		switch s.Review {
		case "pass", "changes-requested", "blocked":
			review = s.Review
			link += fmt.Sprintf("#issuecomment-%d", s.CommentID)
		}
	}
	ci := "unknown"
	switch s.CI {
	case "pending", "success", "failure", "skipped", "none":
		ci = s.CI
	}
	return fmt.Sprintf(`[pr-loop] %s#%d %s %s at %s
Last confirmed head=%s review=%s CI=%s fixes=%d confirmed pushes=%d
%s
%s
Report this snapshot briefly in the user's language. No tools or further actions are authorized.`,
		g.Target.Repo, g.Target.Number, s.Run, s.Phase, s.Updated.Format(time.RFC3339),
		s.Head, review, ci, s.Sessions.Fixes, s.Pushes, link, detail)
}

func (g grant) queueNotice(message string) error {
	if _, err := rollout(g.NotifyHome, g.From); err != nil {
		return err
	}
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	cmd := codexCommand(ctx, "codex", "queue", "--thread", g.From, "--message", message)
	cmd.Dir = g.NotifyHome
	cmd.Env = []string{"HOME=" + os.Getenv("HOME"), "CODEX_HOME=" + g.NotifyHome, "PATH=" + os.Getenv("PATH"), "LANG=C.UTF-8"}
	return cmd.Run()
}
