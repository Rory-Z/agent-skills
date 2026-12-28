package prloop

import (
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"syscall"
)

func rollout(home, id string) (string, error) {
	if !threadID.MatchString(id) {
		return "", errors.New("invalid Codex session ID")
	}
	paths, err := filepath.Glob(filepath.Join(home, "sessions", "*", "*", "*", "rollout-*-"+id+".jsonl"))
	if err != nil || len(paths) != 1 {
		return "", errors.New("missing or ambiguous Codex session history")
	}
	return paths[0], nil
}

type historyBase struct {
	ID  string `json:"thread_id"`
	End int64  `json:"end_byte_offset"`
}

// Copy the selected session and just the prefixes referenced by paginated forks.
// The CLI consults these parents on every resume, even after a successful fork.
func copyHistory(source, home, id string) (tokenUsage, error) {
	return inspectHistory(home, id, "", source)
}

func history(home, id, parent string) (tokenUsage, error) {
	return inspectHistory(home, id, parent, "")
}

func inspectHistory(home, id, parent, source string) (tokenUsage, error) {
	var total tokenUsage
	seen := map[string]bool{}
	for ref := (historyBase{ID: id}); ref.ID != ""; {
		if seen[ref.ID] {
			return total, errors.New("cycle in session history")
		}
		seen[ref.ID] = true
		if source != "" {
			if err := copyRollout(source, home, ref); err != nil {
				return total, err
			}
		}
		next, usage, err := historyFile(home, ref, parent)
		if err != nil {
			return total, err
		}
		if total.Input == 0 {
			total = usage
		}
		ref, parent = next, ""
	}
	return total, nil
}

func historyFile(home string, ref historyBase, parent string) (historyBase, tokenUsage, error) {
	var base historyBase
	var usage tokenUsage
	path, err := rollout(home, ref.ID)
	if err != nil {
		return base, usage, err
	}
	f, err := os.OpenFile(path, os.O_RDONLY|syscall.O_NOFOLLOW, 0)
	if err != nil {
		return base, usage, err
	}
	defer f.Close()
	stat, err := f.Stat()
	if err != nil || !stat.Mode().IsRegular() || ref.End != 0 && stat.Size() != ref.End {
		return base, usage, errors.New("changed session history boundary")
	}
	dec := json.NewDecoder(f)
	for i := 0; ; i++ {
		var row struct {
			Type    string
			Payload struct {
				ID, Type string
				Parent   string       `json:"forked_from_id"`
				Base     *historyBase `json:"history_base"`
				Info     struct {
					Total tokenUsage `json:"total_token_usage"`
				}
			}
		}
		err := dec.Decode(&row)
		if err == io.EOF && i > 0 {
			return base, usage, nil
		}
		if err != nil || i == 0 && (row.Type != "session_meta" || row.Payload.ID != ref.ID || parent != "" && row.Payload.Parent != parent) {
			return base, usage, errors.New("incomplete or mismatched Codex history")
		}
		if i == 0 && row.Payload.Base != nil {
			base = *row.Payload.Base
			if base.End <= 0 || base.ID == "" || base.ID != row.Payload.Parent {
				return base, usage, errors.New("invalid session lineage")
			}
		}
		if row.Type == "event_msg" && row.Payload.Type == "token_count" && row.Payload.Info.Total.Input > 0 {
			usage = row.Payload.Info.Total
		}
	}
}

func copyRollout(source, home string, ref historyBase) error {
	path, err := rollout(source, ref.ID)
	if err != nil {
		return err
	}
	in, err := os.OpenFile(path, os.O_RDONLY|syscall.O_NOFOLLOW, 0)
	if err != nil {
		return err
	}
	defer in.Close()
	stat, err := in.Stat()
	if err != nil || !stat.Mode().IsRegular() || ref.End > stat.Size() {
		return errors.New("invalid source session")
	}
	if ref.End == 0 {
		ref.End = stat.Size()
	}
	rel, err := filepath.Rel(source, path)
	if err != nil || !filepath.IsLocal(rel) {
		return errors.New("invalid session location")
	}
	dst := filepath.Join(home, rel)
	if err = os.MkdirAll(filepath.Dir(dst), 0700); err != nil {
		return err
	}
	out, err := os.OpenFile(dst, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0600)
	if err != nil {
		return err
	}
	_, err = io.CopyN(out, in, ref.End)
	return errors.Join(err, out.Sync(), out.Close())
}

func (r *run) forkDevelopment() error {
	id := r.state.Grant.From
	home := filepath.Join(string(r.fixture), "codex")
	total, err := copyHistory(filepath.Dir(r.live.auth), home, id)
	if err != nil {
		return err
	}
	if err := r.forkFrom(id); err != nil {
		return err
	}
	if _, err := history(home, r.state.Sessions.Fix, id); err != nil {
		return err
	}
	// The CLI includes inherited usage in later cumulative totals.
	r.live.turns = []turnStats{{Role: "inherited", tokenUsage: total}}
	return nil
}

func (r *run) prepareSessions(resuming bool) error {
	g := r.state.Grant
	live, err := newExperiment(g.Model, experimentCase{})
	if err != nil {
		return err
	}
	cli, err := openCLI(r.fixture, resuming)
	if err != nil {
		return err
	}
	r.live, cli.live = live, live
	cli.effort = g.Effort
	r.driver = &sessionDriver{codexCLI: cli}
	if err := r.prepareRuntime(); err != nil {
		return err
	}
	if resuming {
		s := r.state.Sessions
		if !g.validSessions(s) {
			return errors.New("missing or invalid saved sessions")
		}
		if _, err := history(filepath.Join(string(r.fixture), "codex"), s.Fix, g.From); err != nil {
			return err
		}
		if _, err := history(filepath.Join(string(r.fixture), "review-codex"), s.Review, ""); err != nil {
			return err
		}
		if err := readJSON(filepath.Join(string(r.fixture), "usage.json"), &live.turns); err != nil {
			return err
		}
		if len(live.turns) == 0 || live.turns[0].Role != "inherited" || live.used() != r.state.Tokens {
			return errors.New("inconsistent saved model usage")
		}
	}
	if err := os.WriteFile(filepath.Join(string(r.fixture), "review.schema.json"), []byte(assessmentSchema), 0600); err != nil {
		return err
	}
	if _, err := os.Lstat(filepath.Join(r.work(), ".codex")); !os.IsNotExist(err) {
		return errors.New("pilot requires a checkout free of local Codex configuration")
	}
	for _, write := range []bool{false, true} {
		dir, access := filepath.Join(string(r.fixture), "review"), "read"
		if write {
			if g.CommentOnly {
				return nil
			}
			dir, access = r.work(), "write"
		}
		if _, err := r.sandbox(dir, write, "/bin/sh", "-ec", `
			test ! -r "$2" && test ! -r "$3" && test ! -w .git &&
			test ! -r ../dev/.git/config && test ! -r ../review.schema.json &&
			test ! -r ../codex/sessions && test ! -r ../review-codex/sessions || exit 1
			if test "$1" = write; then test -w .; else test ! -w . && test ! -r ../work; fi`,
			"probe", access, live.auth, filepath.Join(r.pilot.dir, "state.json")); err != nil {
			return fmt.Errorf("Codex isolation check (%s): %w", access, err)
		}
	}
	if resuming {
		return nil
	}
	return r.forkDevelopment()
}

func (e *experiment) used() int64 {
	var total int64
	for _, turn := range e.turns {
		if turn.Role != "inherited" {
			total += turn.Input + turn.Output
		}
	}
	return total
}
