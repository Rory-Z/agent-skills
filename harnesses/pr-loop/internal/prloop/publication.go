package prloop

import (
	"crypto/rand"
	"crypto/sha256"
	"errors"
	"fmt"
	"regexp"
	"strings"
)

var errUnconfirmed = errors.New("write unconfirmed; do not repeat the write")

func bodyDigest(body string) string {
	if body == "" {
		return ""
	}
	return fmt.Sprintf("%x", sha256.Sum256([]byte(body)))
}

func (s State) matchesReview(c comment) bool {
	return s.CommentID == c.ID && s.ReviewAuthor == c.Author && s.ReviewDigest == bodyDigest(c.Body)
}

func postTag(op string) string { return "<!-- pr-loop:op=" + op + " -->" }

var postLine = regexp.MustCompile("(?m)^" + postTag("[0-9a-f]{32}") + "\n")

// An operation tag distinguishes independent reviews with identical text.
// Only the existing v1 marker on the final line determines the verdict.
func (r *run) publishReview(s snapshot, verdict, body string) (snapshot, error) {
	var nonce [16]byte
	if _, err := rand.Read(nonce[:]); err != nil {
		return s, err
	}
	op := fmt.Sprintf("%x", nonce)
	body += "\n\nReviewed base: " + s.base + "\nReviewed head: " + s.head + "\n\n" + postTag(op) + "\n" + marker(s.head, verdict)
	r.observed(s)
	r.state.PostOp, r.state.PostDigest = op, bodyDigest(body)
	if err := r.checkpoint("comment-pending"); err != nil {
		return s, err
	}
	if err := r.guard(s, s.head, ""); err != nil {
		r.state.PostOp, r.state.PostDigest = "", "" // No write was attempted.
		return s, err
	}
	created, writeErr := r.post(body)
	if writeErr != nil {
		if errors.Is(writeErr, errRejected) {
			r.state.PostOp, r.state.PostDigest = "", ""
			return s, writeErr
		}
		if errors.Is(writeErr, errConflict) {
			return s, writeErr
		}
		return r.confirmReview()
	}
	if err := r.inject("after-comment"); err == nil {
		r.state.PostID = created.ID
		if r.pilot != nil {
			if err := r.checkpoint("comment-pending"); err != nil {
				return s, errors.Join(errUnconfirmed, err)
			}
		}
	} else if !errors.Is(err, errUnconfirmed) {
		return s, err
	}
	return r.confirmReview()
}

// Reconciliation never sends another comment. Removing our own result
// from the comparison also catches a concurrent result posted just before it.
func (r *run) confirmReview() (snapshot, error) {
	before := r.state
	s, comments, err := r.readRemote()
	if err != nil {
		return s, confirmationError(err)
	}
	if before.PostOp == "" || before.PostDigest == "" || before.Pending != "" ||
		s.base != before.Base || s.head != before.Head {
		return s, errors.New("invalid comment intent or changed remote refs")
	}
	tag := postTag(before.PostOp)
	var match comment
	for _, c := range comments {
		if c.Author != r.publisher() || !strings.Contains(c.Body, tag) {
			if c.ID == before.PostID {
				return s, errors.New("published comment identity or body changed")
			}
			continue
		}
		if match.ID != 0 || bodyDigest(c.Body) != before.PostDigest || c.verdict(s.head) == "" {
			return s, errors.New("duplicate or edited review publication")
		}
		match = c
	}
	if match.ID == 0 && before.matchesReview(s.result) {
		return s, errUnconfirmed
	}
	if match.ID == 0 || before.PostID != 0 && match.ID != before.PostID {
		return s, errors.New("conflicting review publication")
	}
	if s.result != match || !before.matchesReview(effective(comments, s.head, match.ID)) {
		return s, errors.New("effective review changed during publication")
	}
	if !r.commentOnly() {
		if err := r.checkWork(s.head, ""); err != nil {
			return s, err
		}
	}
	r.state.PostOp, r.state.PostDigest, r.state.PostID = "", "", 0
	r.observed(s)
	return s, nil
}
