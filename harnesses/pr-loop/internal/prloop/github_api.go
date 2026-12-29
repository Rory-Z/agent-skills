package prloop

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os/exec"
	"regexp"
	"strconv"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"
)

// A refusal or observed conflict must stop recovery. A temporary read
// failure can leave a previously dispatched write unconfirmed.
var errConflict = errors.New("publication stopped")
var errRejected = errors.New("comment request rejected")

type githubAPI struct {
	client http.Client
	token  string
}

func githubLogin() (*githubAPI, error) {
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, "gh", "auth", "token", "--hostname", "github.com")
	cmd.Dir = "/"
	raw, err := cmd.Output()
	token := strings.TrimSpace(string(raw))
	if err != nil || token == "" || strings.ContainsAny(token, " \t\r\n\x00") {
		return nil, errors.New("expected an authenticated gh account on github.com")
	}
	return newGitHubAPI(token, nil), nil
}

func newGitHubAPI(token string, transport http.RoundTripper) *githubAPI {
	return &githubAPI{token: token, client: http.Client{
		Transport: transport, Timeout: 30 * time.Second,
		CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
	}}
}

var actionAsset = regexp.MustCompile(`^repos/[A-Za-z0-9-]+/[A-Za-z0-9_.-]+/actions/(jobs/[1-9][0-9]*/logs|artifacts/[1-9][0-9]*/zip)$`)
var actionStorage = regexp.MustCompile(`^productionresults[a-z0-9]+\.blob\.core\.windows\.net$`)

// Keep credentials on api.github.com. Never include server text or signed URLs in errors.
func (a *githubAPI) request(endpoint, media string, body io.Reader) ([]byte, http.Header, error) {
	method, expect := http.MethodGet, http.StatusOK
	raw := media == "raw"
	if raw {
		if body != nil || !actionAsset.MatchString(endpoint) {
			return nil, nil, errors.New("invalid Actions download")
		}
		media = "+json"
	}
	if body != nil {
		method, expect = http.MethodPost, http.StatusCreated
	}
	req, err := http.NewRequest(method, "https://api.github.com/"+endpoint, body)
	if err != nil {
		return nil, nil, errors.New("invalid GitHub request")
	}
	req.Header.Set("Authorization", "Bearer "+a.token)
	req.Header.Set("Accept", "application/vnd.github"+media)
	if body != nil {
		req.Header.Set("Content-Type", "application/json")
		req.GetBody = nil
	}
	res, err := a.client.Do(req)
	if err != nil {
		return nil, nil, fmt.Errorf("GitHub %s transport failed", method)
	}
	if raw && res.StatusCode == http.StatusFound {
		// Only a single signed download is allowed. Start a new request
		// without the API token, cookies, referrer or redirect handling.
		u, err := res.Location()
		_ = res.Body.Close()
		if err != nil || u.Scheme != "https" || u.User != nil || !actionStorage.MatchString(u.Host) || u.Query().Get("sig") == "" {
			return nil, nil, errors.New("unexpected Actions download location")
		}
		download, err := http.NewRequest(http.MethodGet, u.String(), nil)
		if err != nil {
			return nil, nil, errors.New("invalid Actions download location")
		}
		res, err = a.client.Do(download)
		if err != nil {
			return nil, nil, errors.New("failed to download Actions data")
		}
	}
	defer func() { _ = res.Body.Close() }()
	if res.StatusCode != expect {
		err := fmt.Errorf("GitHub %s returned HTTP %d", method, res.StatusCode)
		if method == http.MethodPost && res.StatusCode >= 400 && res.StatusCode < 500 && res.StatusCode != 408 {
			return nil, nil, errors.Join(errRejected, err)
		}
		if res.StatusCode >= 300 && res.StatusCode < 500 && res.StatusCode != 408 && res.StatusCode != 429 {
			err = errors.Join(errConflict, err)
		}
		return nil, nil, err
	}
	limit := int64(maxArchiveBytes)
	if raw && strings.HasSuffix(endpoint, "/logs") {
		limit = 1 << 20
	}
	data, err := io.ReadAll(io.LimitReader(res.Body, limit+1))
	if err != nil || len(data) == 0 || int64(len(data)) > limit || !raw && !utf8.Valid(data) {
		return nil, nil, errors.New("incomplete or oversized GitHub response")
	}
	return data, res.Header, nil
}

func (a *githubAPI) get(endpoint, media string) (string, error) {
	data, _, err := a.request(endpoint, media, nil)
	return string(data), err
}

func (a *githubAPI) read(endpoint string, v any) error {
	data, _, err := a.request(endpoint, "+json", nil)
	if err != nil {
		return err
	}
	if json.Unmarshal(data, v) != nil {
		return errors.New("invalid GitHub response")
	}
	return nil
}

type account struct {
	ID    int64
	Login string
}

var loginPattern = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9-]{0,38}(\[bot\])?$`)

func (a *githubAPI) account(login string) (account, error) {
	path := "user"
	if login != "" {
		if !loginPattern.MatchString(login) {
			return account{}, errors.New("invalid trusted reviewer login")
		}
		path = "users/" + login
	}
	var result account
	if err := a.read(path, &result); err != nil {
		return result, err
	}
	if !loginPattern.MatchString(result.Login) || result.ID <= 0 || login != "" && !strings.EqualFold(result.Login, login) {
		return result, fmt.Errorf("%w: invalid GitHub account", errConflict)
	}
	return result, nil
}

type pullTarget struct {
	Repo   string
	Number int
}

func parseTarget(raw string) (pullTarget, error) {
	m := githubPR.FindStringSubmatch(raw)
	if m != nil {
		owner, name, _ := strings.Cut(m[1], "/")
		n, err := strconv.Atoi(m[2])
		if err == nil && n > 0 && loginPattern.MatchString(owner) && name != "." && name != ".." && !strings.HasSuffix(name, ".git") {
			return pullTarget{m[1], n}, nil
		}
	}
	return pullTarget{}, errors.New("expected https://github.com/OWNER/REPO/pull/NUMBER")
}

func (t pullTarget) root() string { return "repos/" + t.Repo }
func (t pullTarget) url() string {
	return fmt.Sprintf("https://github.com/%s/pull/%d", t.Repo, t.Number)
}
func (t pullTarget) issue() string { return fmt.Sprintf("%s/issues/%d", t.root(), t.Number) }

type pullDetails struct {
	prInfo
	ID       int64
	Number   int
	Comments *int
}

// This is the immutable part of the grant. Only a verified fix can
// advance the head SHA during a run.
type targetIdentity struct {
	RepositoryID, PullID                          int64
	BaseRef, Base, HeadRef, CloneURL, ScopeDigest string
	Publisher                                     account
}

// Only confirmation of our own push can treat these two heads as transient.
type headMismatch struct {
	id        targetIdentity
	pr, other string
	source    string
}

func (m *headMismatch) Error() string {
	return fmt.Sprintf("%s and PR head disagree (%s vs %s)", m.source, m.other, m.pr)
}

func (a *githubAPI) pull(t pullTarget) (pullDetails, error) {
	var p pullDetails
	if err := a.read(fmt.Sprintf("%s/pulls/%d", t.root(), t.Number), &p); err != nil {
		return p, err
	}
	if !p.valid(t.url(), t.Repo, false) || p.ID <= 0 || p.Number != t.Number ||
		p.Base.Repo.ID <= 0 || p.Head.Repo.ID != p.Base.Repo.ID || p.Head.Ref == p.Base.Ref ||
		p.Comments == nil || *p.Comments < 0 || *p.Comments > 10000 ||
		strings.IndexFunc(p.Head.Ref+p.Base.Ref, unicode.IsControl) >= 0 {
		return p, fmt.Errorf("%w: expected complete metadata for the open same-repository PR", errConflict)
	}
	return p, nil
}

type branchInfo struct {
	Name      string
	Protected *bool
	Commit    struct{ SHA string }
}

func (a *githubAPI) branch(t pullTarget, name string) (branchInfo, error) {
	var b branchInfo
	if err := a.read(t.root()+"/branches/"+url.PathEscape(name), &b); err != nil {
		return b, err
	}
	if b.Name != name || !commitID.MatchString(b.Commit.SHA) {
		return b, fmt.Errorf("%w: unexpected branch or commit", errConflict)
	}
	return b, nil
}

func (a *githubAPI) identity(t pullTarget, p pullDetails, commentOnly bool) (targetIdentity, error) {
	who, err := a.account("")
	if err != nil {
		return targetIdentity{}, err
	}
	var repo struct {
		ID                 int64
		Name               string `json:"full_name"`
		CloneURL           string `json:"clone_url"`
		Default            string `json:"default_branch"`
		Permissions        struct{ Push bool }
		Archived, Disabled bool
	}
	if err := a.read(t.root(), &repo); err != nil {
		return targetIdentity{}, err
	}
	if repo.ID != p.Head.Repo.ID || !strings.EqualFold(repo.Name, t.Repo) || repo.Archived || repo.Disabled {
		return targetIdentity{}, fmt.Errorf("%w: unexpected or inactive repository", errConflict)
	}
	clone := ""
	if !commentOnly {
		clone = "https://github.com/" + repo.Name + ".git"
		if repo.CloneURL != clone || !repo.Permissions.Push || repo.Default == "" || repo.Default == p.Head.Ref {
			return targetIdentity{}, fmt.Errorf("%w: unexpected destination or push permission", errConflict)
		}
	}
	branch, err := a.branch(t, p.Head.Ref)
	if err != nil {
		return targetIdentity{}, err
	}
	if !commentOnly && (branch.Protected == nil || *branch.Protected) {
		return targetIdentity{}, fmt.Errorf("%w: protected or unknown head branch", errConflict)
	}
	scope, _ := json.Marshal([]string{p.Title, p.Body})
	id := targetIdentity{repo.ID, p.ID, p.Base.Ref, p.Base.SHA, p.Head.Ref, clone, bodyDigest(string(scope)), who}
	if branch.Commit.SHA != p.Head.SHA {
		return targetIdentity{}, &headMismatch{id, p.Head.SHA, branch.Commit.SHA, "branch"}
	}
	return id, nil
}

type issueComment struct {
	ID       int
	User     account
	Body     *string
	IssueURL string `json:"issue_url"`
	URL      string `json:"html_url"`
}

func (c issueComment) belongs(t pullTarget) bool {
	suffix := "#issuecomment-" + strconv.Itoa(c.ID)
	return c.ID > 0 && c.User.ID > 0 && c.User.Login != "" && c.Body != nil &&
		strings.EqualFold(c.IssueURL, "https://api.github.com/"+t.issue()) &&
		(strings.EqualFold(c.URL, t.url()+suffix) || strings.EqualFold(c.URL, strings.Replace(t.url(), "/pull/", "/issues/", 1)+suffix))
}

func (a *githubAPI) comments(t pullTarget, count int, trusted []account) ([]comment, error) {
	var result []comment
	last := 0
	// Construct each page URL locally. A Link header never selects a host.
	for page := 1; ; page++ {
		endpoint := fmt.Sprintf("%s/comments?per_page=100&page=%d", t.issue(), page)
		data, h, err := a.request(endpoint, "+json", nil)
		if err != nil {
			return nil, err
		}
		var rows []issueComment
		if json.Unmarshal(data, &rows) != nil || rows == nil || len(rows) != min(100, count) ||
			strings.Contains(strings.Join(h.Values("Link"), ","), `rel="next"`) != (count > 100) {
			return nil, errors.New("incomplete or inconsistent comment pagination")
		}
		for _, row := range rows {
			if !row.belongs(t) || row.ID <= last {
				return nil, fmt.Errorf("%w: invalid comment origin or order", errConflict)
			}
			last = row.ID
			for _, user := range trusted {
				if row.User.ID == user.ID || strings.EqualFold(row.User.Login, user.Login) {
					if row.User != user {
						return nil, fmt.Errorf("%w: trusted reviewer identity changed", errConflict)
					}
					result = append(result, comment{row.ID, user.Login, *row.Body})
					break
				}
			}
		}
		count -= len(rows)
		if count == 0 {
			return result, nil
		}
	}
}

func (a *githubAPI) createComment(t pullTarget, publisher account, body string) (comment, error) {
	payload, _ := json.Marshal(map[string]string{"body": body})
	data, _, err := a.request(t.issue()+"/comments", "+json", strings.NewReader(string(payload)))
	if err != nil {
		return comment{}, err
	}
	var created issueComment
	if json.Unmarshal(data, &created) != nil || !created.belongs(t) || created.User != publisher || *created.Body != body {
		return comment{}, fmt.Errorf("%w: invalid comment receipt", errConflict)
	}
	return comment{created.ID, publisher.Login, body}, nil
}

// Never present a partial check list as a successful CI run.
func (a *githubAPI) ci(t pullTarget, head string) string {
	root := t.root() + "/commits/" + head
	var checks struct {
		Count *int `json:"total_count"`
		Runs  []struct {
			Head               string `json:"head_sha"`
			Status, Conclusion string
		} `json:"check_runs"`
	}
	var status struct {
		SHA, State string
		Count      *int `json:"total_count"`
	}
	if a.read(root+"/check-runs?per_page=100", &checks) != nil || checks.Count == nil || checks.Runs == nil || len(checks.Runs) != *checks.Count ||
		a.read(root+"/status?per_page=100", &status) != nil || status.SHA != head || status.Count == nil || *status.Count < 0 {
		return "unknown"
	}
	success, pending, failed := false, false, false
	if *status.Count != 0 {
		switch status.State {
		case "success":
			success = true
		case "pending":
			pending = true
		case "failure", "error":
			failed = true
		default:
			return "unknown"
		}
	}
	for _, c := range checks.Runs {
		if c.Head != head || c.Status == "" {
			return "unknown"
		}
		if c.Status != "completed" {
			pending = true
			continue
		}
		switch c.Conclusion {
		case "success":
			success = true
		case "skipped", "neutral":
		case "failure", "timed_out", "cancelled", "action_required", "startup_failure", "stale":
			failed = true
		default:
			return "unknown"
		}
	}
	switch {
	case failed:
		return "failure"
	case pending:
		return "pending"
	case success:
		return "success"
	case len(checks.Runs) != 0:
		return "skipped"
	default:
		return "none"
	}
}
