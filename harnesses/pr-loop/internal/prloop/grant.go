package prloop

import (
	"cmp"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"regexp"
	"slices"
	"strings"
	"unicode"
)

// RunOptions are supplied by the operator, never by a PR or a model.
type RunOptions struct {
	URL, From, Model, Effort, Spec, Check, Evidence string
	Trusted                                         []string
	CommentOnly, NotifyDev                          bool
}

type grant struct {
	Target                              pullTarget
	Identity                            targetIdentity
	Trusted                             []account
	Head, Spec, SpecDigest, RulesDigest string
	From, Model, Check                  string
	// Preserve the original field and its position for old status digests only.
	LegacyAllow              json.RawMessage `json:"Allow,omitempty"`
	PriorID                  int
	PriorAuthor, PriorDigest string
	CommentOnly              bool   `json:",omitempty"`
	Evidence                 string `json:",omitempty"`
	// Older plans used low implicitly. Omit their missing field when checking the digest.
	Effort string `json:",omitempty"`
	// Only the original development home may receive a result, even on resume.
	NotifyHome string `json:",omitempty"`
}

func (g grant) approval() string {
	data, _ := json.Marshal(g)
	return bodyDigest(string(data))
}

// Rebuild only operator inputs. A preview resolves the current PR and
// identities again, without carrying over the old publication digest.
func (g grant) previewCommand() string {
	args := []string{"pr-loop", "run", g.Target.url()}
	if g.CommentOnly {
		args = append(args, "--comment-only")
	} else {
		args = append(args, "--from", g.From)
		if g.NotifyHome != "" {
			args = append(args, "--notify-dev")
		}
	}
	args = append(args, "--model", g.Model, "--effort", cmp.Or(g.Effort, DefaultEffort), "--spec", g.Spec)
	if !g.CommentOnly {
		args = append(args, "--check", g.Check)
	}
	if g.Evidence != "" {
		args = append(args, "--evidence", g.Evidence)
	}
	for _, user := range g.Trusted {
		if user != g.Identity.Publisher {
			args = append(args, "--trusted-reviewer", user.Login)
		}
	}
	for i, arg := range args {
		if !shellWord.MatchString(arg) {
			args[i] = "'" + strings.ReplaceAll(arg, "'", `'\''`) + "'"
		}
	}
	return strings.Join(args, " ")
}

var shellWord = regexp.MustCompile(`^[a-zA-Z0-9_./:-]+$`)

func (g *grant) pushLimit() int {
	if g != nil && g.CommentOnly {
		return 0
	}
	return maxPushes
}

func (g grant) validSessions(s Sessions) bool {
	if g.CommentOnly {
		return s.Development == "" && s.Fix == "" && s.Fixes == 0 && threadID.MatchString(s.Review)
	}
	return s.valid() && s.Development == g.From
}

var pilotPath = regexp.MustCompile(`^[a-zA-Z0-9_][a-zA-Z0-9_./-]*$`)

var repositoryPath = regexp.MustCompile(`^[a-zA-Z0-9_./-]+$`)

func validPath(s string) bool {
	return len(s) <= 512 && s != "." && fs.ValidPath(s) && repositoryPath.MatchString(s) &&
		!strings.Contains("/"+strings.ToLower(s)+"/", "/.git/")
}

func (o RunOptions) validate() (pullTarget, error) {
	t, err := parseTarget(o.URL)
	if err != nil {
		return t, err
	}
	if err := validateModel(o.Model, o.Effort); err != nil {
		return t, err
	}
	if !validPath(o.Spec) {
		return t, errors.New("run requires --spec PATH")
	}
	if o.Evidence != "" && o.Evidence != renderArtifact {
		return t, errors.New("expected --evidence kubernetes-rendered")
	}
	if o.CommentOnly {
		if o.From != "" || o.Check != "" || o.NotifyDev {
			return t, errors.New("--comment-only excludes --from, --check and --notify-dev")
		}
	} else if !threadID.MatchString(o.From) || strings.TrimSpace(o.Check) == "" || strings.IndexFunc(o.Check, unicode.IsControl) >= 0 {
		return t, errors.New("fixes require --from UUID and --check COMMAND")
	}
	for _, login := range o.Trusted {
		if !loginPattern.MatchString(login) {
			return t, errors.New("invalid trusted reviewer")
		}
	}
	return t, nil
}

func (a *githubAPI) plan(o RunOptions, rules string) (*grant, error) {
	t, err := o.validate()
	if err != nil {
		return nil, err
	}
	p, err := a.pull(t)
	if err != nil {
		return nil, err
	}
	id, err := a.identity(t, p, o.CommentOnly)
	if err != nil {
		return nil, err
	}
	// A PR can still report the old base after the branch advances.
	// Refuse unusable fix plans before checkout, including during preview.
	if !o.CommentOnly {
		base, err := a.branch(t, p.Base.Ref)
		if err != nil {
			return nil, err
		}
		if base.Commit.SHA != p.Base.SHA {
			return nil, fmt.Errorf("%w: PR base %s differs from current base branch %s; refresh the PR before authorizing fixes", errConflict, p.Base.SHA, base.Commit.SHA)
		}
	}
	users := []account{id.Publisher}
	for _, login := range o.Trusted {
		user, err := a.account(login)
		if err != nil {
			return nil, err
		}
		if !slices.Contains(users, user) {
			users = append(users, user)
		}
	}
	spec, err := getGitHub(a.get).textFile(t.root(), p.Head.SHA, o.Spec, contextEntry{})
	if err != nil {
		return nil, err
	}
	if strings.TrimSpace(spec) == "" || len(spec) > 64<<10 {
		return nil, errors.New("expected nonempty Spec up to 64 KiB")
	}
	cs, err := a.scan(t, p, users)
	if err != nil {
		return nil, err
	}
	var notifyHome string
	if o.NotifyDev {
		notifyHome, err = codexHome()
		if err != nil {
			return nil, err
		}
	}
	prior := effective(cs, p.Head.SHA, 0)
	return &grant{Target: t, Identity: id, Trusted: users, Head: p.Head.SHA, Spec: o.Spec, SpecDigest: bodyDigest(spec), RulesDigest: rulesDigest(rules, o.Evidence, o.CommentOnly), Evidence: o.Evidence,
		CommentOnly: o.CommentOnly, NotifyHome: notifyHome, From: o.From, Model: o.Model, Effort: o.Effort, Check: o.Check, PriorID: prior.ID, PriorAuthor: prior.Author, PriorDigest: bodyDigest(prior.Body)}, nil
}

func (a *githubAPI) scan(t pullTarget, p pullDetails, users []account) ([]comment, error) {
	cs, err := a.comments(t, *p.Comments, users)
	if err != nil {
		return nil, err
	}
	again, err := a.pull(t)
	if err != nil {
		return nil, err
	}
	if p.ID != again.ID || p.prInfo != again.prInfo || *p.Comments != *again.Comments {
		return nil, fmt.Errorf("%w: PR changed while reading comments", errConflict)
	}
	return cs, nil
}

func (g grant) matches(c comment) bool {
	return g.PriorID == c.ID && g.PriorAuthor == c.Author && g.PriorDigest == bodyDigest(c.Body)
}
