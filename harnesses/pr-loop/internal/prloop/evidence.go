package prloop

import (
	"encoding/json"
	"fmt"
	"path"
	"regexp"
	"strings"
	"sync"
	"time"
)

const (
	renderArtifact           = "kubernetes-rendered"
	maxArchiveBytes          = 16 << 20
	maxOverlayBytes          = 32 << 10
	maxVerificationBytes     = 4 << 10
	verificationInstructions = "Verification compares only the listed fields in the rendered head with the inline patch. Check the scope independently of CI success. Do not infer the base render or live behavior.\n"
)

// Only Summary enters the prompt. Keep the larger provenance record local.
type renderEvidence struct {
	pending        bool
	Used           bool            `json:"used"`
	Reason         string          `json:"reason,omitempty"`
	RunID          int64           `json:"run_id,omitempty"`
	Attempt        int             `json:"attempt,omitempty"`
	JobID          int64           `json:"render_job_id,omitempty"`
	ValidationID   int64           `json:"validation_job_id,omitempty"`
	Checkout       string          `json:"checkout,omitempty"`
	Tree           string          `json:"tree,omitempty"`
	ArtifactID     int64           `json:"artifact_id,omitempty"`
	Digest         string          `json:"archive_digest,omitempty"`
	Entry          string          `json:"manifest_entry,omitempty"`
	ManifestDigest string          `json:"manifest_digest,omitempty"`
	Summary        json.RawMessage `json:"summary,omitempty"`
}

func (get getGitHub) read(endpoint string, v any) bool {
	raw, err := get(endpoint, "+json")
	return err == nil && json.Unmarshal([]byte(raw), v) == nil
}

// Each batch has at most three independent, read-only GitHub requests.
func readTogether(reads ...func()) {
	var wg sync.WaitGroup
	wg.Add(len(reads))
	for _, read := range reads {
		go func() {
			defer wg.Done()
			read()
		}()
	}
	wg.Wait()
}

// Select only the latest attempt. A green older run cannot replace it.
func (get getGitHub) renderRun(p prInfo) (id int64, attempt int, pending bool) {
	var runs struct {
		Count *int `json:"total_count"`
		Runs  []struct {
			ID                              int64
			Attempt                         int `json:"run_attempt"`
			Path, Event, Status, Conclusion string
			Head                            string `json:"head_sha"`
			Repository                      struct{ ID int64 }
			HeadRepo                        struct{ ID int64 } `json:"head_repository"`
			PRs                             []struct {
				Number     int
				Head, Base prRef
			} `json:"pull_requests"`
		} `json:"workflow_runs"`
	}
	target, err := parseTarget(p.URL)
	if err != nil || !get.read(target.root()+"/actions/workflows/kustomize.yaml/runs?event=pull_request&head_sha="+p.Head.SHA+"&per_page=1", &runs) {
		return 0, 0, false
	}
	if len(runs.Runs) != 1 {
		return 0, 0, runs.Count != nil && *runs.Count == 0 && runs.Runs != nil && len(runs.Runs) == 0
	}
	r := runs.Runs[0]
	if r.ID <= 0 || r.Attempt < 1 || r.Path != ".github/workflows/kustomize.yaml" || r.Event != "pull_request" ||
		r.Head != p.Head.SHA ||
		p.Base.Repo.ID <= 0 || r.Repository.ID != p.Base.Repo.ID || r.HeadRepo.ID != r.Repository.ID || p.Head.Repo.ID != r.Repository.ID ||
		len(r.PRs) != 1 || r.PRs[0].Number != target.Number {
		return 0, 0, false
	}
	pr := r.PRs[0]
	if pr.Head.SHA != p.Head.SHA || pr.Base.SHA != p.Base.SHA || pr.Head.Ref != p.Head.Ref || pr.Base.Ref != p.Base.Ref ||
		pr.Head.Repo.ID != r.Repository.ID || pr.Base.Repo.ID != r.Repository.ID {
		return 0, 0, false
	}
	switch r.Status {
	case "queued", "requested", "waiting", "pending", "in_progress":
		return 0, 0, true
	case "completed":
		if r.Conclusion == "success" {
			return r.ID, r.Attempt, false
		}
	}
	return 0, 0, false
}

type renderArchive struct {
	ID           int64
	Name, Digest string
	Size         int `json:"size_in_bytes"`
	Expired      bool
	Expires      time.Time `json:"expires_at"`
	Run          struct {
		ID         int64
		RepoID     int64  `json:"repository_id"`
		HeadRepoID int64  `json:"head_repository_id"`
		Head       string `json:"head_sha"`
	} `json:"workflow_run"`
}

func (get getGitHub) renderArchive(p prInfo, run int64) (renderArchive, string) {
	var listing struct {
		Count     int `json:"total_count"`
		Artifacts []renderArchive
	}
	if !get.read(fmt.Sprintf("repos/%s/actions/runs/%d/artifacts?name=%s", p.Head.Repo.Name, run, renderArtifact), &listing) ||
		listing.Count != 1 || len(listing.Artifacts) != 1 {
		return renderArchive{}, "missing or ambiguous artifact"
	}
	a := listing.Artifacts[0]
	if a.ID <= 0 || a.Name != renderArtifact || a.Run.ID != run || a.Run.Head != p.Head.SHA ||
		a.Run.RepoID != p.Head.Repo.ID || a.Run.HeadRepoID != p.Head.Repo.ID || a.Size <= 0 || a.Size > maxArchiveBytes ||
		!strings.HasPrefix(a.Digest, "sha256:") || len(a.Digest) != 71 {
		return renderArchive{}, "invalid artifact metadata"
	}
	if a.Expired || !a.Expires.After(time.Now()) {
		return renderArchive{}, "expired artifact"
	}
	return a, ""
}

func (e renderEvidence) current(get getGitHub, p prInfo) bool {
	var sameRun, sameArtifact bool
	readTogether(func() {
		run, attempt, _ := get.renderRun(p)
		sameRun = run == e.RunID && attempt == e.Attempt
	}, func() {
		a, reason := get.renderArchive(p, e.RunID)
		sameArtifact = reason == "" && a.ID == e.ArtifactID && a.Digest == e.Digest
	})
	return sameRun && sameArtifact
}

func (e *renderEvidence) jobs(get getGitHub, p prInfo, file string) bool {
	var page struct {
		Count int `json:"total_count"`
		Jobs  []struct {
			ID                       int64
			Run                      int64  `json:"run_id"`
			Attempt                  int    `json:"run_attempt"`
			Head                     string `json:"head_sha"`
			Name, Status, Conclusion string
			Steps                    []struct{ Name, Status, Conclusion string }
		}
	}
	if !get.read(fmt.Sprintf("repos/%s/actions/runs/%d/attempts/%d/jobs?per_page=100", p.Head.Repo.Name, e.RunID, e.Attempt), &page) ||
		page.Count != len(page.Jobs) {
		return false
	}
	_, overlay, _ := strings.Cut("/"+file, "/overlays/")
	env, _, _ := strings.Cut(overlay, "/")
	for _, j := range page.Jobs {
		if j.ID <= 0 || j.Run != e.RunID || j.Attempt != e.Attempt || j.Head != p.Head.SHA {
			return false
		}
		if j.Name != "kubernetes-render" && (env == "" || j.Name != "kubernetes ("+env+")") {
			continue
		}
		if j.Status != "completed" || j.Conclusion != "success" {
			return false
		}
		for _, s := range j.Steps {
			if s.Status != "completed" || s.Conclusion != "success" {
				continue
			}
			if j.Name == "kubernetes-render" && s.Name == "Render Kubernetes resources and validate cross-environment contracts" {
				if e.JobID != 0 {
					return false
				}
				e.JobID = j.ID
			}
			if j.Name != "kubernetes-render" && strings.HasPrefix(s.Name, "Validate Kubernetes ") && strings.HasSuffix(s.Name, " resources on the Cell API server") {
				if e.ValidationID != 0 {
					return false
				}
				e.ValidationID = j.ID
			}
		}
	}
	return e.JobID != 0 && e.JobID != e.ValidationID
}

var checkoutLog = regexp.MustCompile(`(?m)^[0-9T:.Z-]+ \[command\]/usr/bin/git log -1 --format=%H\r?\n[0-9T:.Z-]+ ([a-f0-9]{40})\r?$`)
var uploadLog = regexp.MustCompile(`(?m)^[0-9T:.Z-]+ Artifact kubernetes-rendered\.zip successfully finalized\. Artifact ID ([0-9]+)\r?$`)
var digestLog = regexp.MustCompile(`(?m)^[0-9T:.Z-]+ SHA256 digest of (uploaded artifact zip|downloaded artifact) is ([a-f0-9]{64})\r?$`)

func (get getGitHub) artifactLog(root string, job int64, operation, digest string) string {
	log, err := get(fmt.Sprintf("%s/actions/jobs/%d/logs", root, job), "raw")
	if err != nil {
		return ""
	}
	match := digestLog.FindAllStringSubmatch(log, 2)
	if len(match) != 1 || match[0][1] != operation || "sha256:"+match[0][2] != digest {
		return ""
	}
	return log
}

type renderCommit struct {
	SHA     string
	Tree    struct{ SHA string }
	Parents []struct{ SHA string }
}

// pull_request jobs commonly check out a temporary merge. Its parents and
// tree must agree with this snapshot, even when the workflow reports head_sha.
func (e *renderEvidence) checkout(get getGitHub, root string, p prInfo) bool {
	log := get.artifactLog(root, e.JobID, "uploaded artifact zip", e.Digest)
	checkout, upload := checkoutLog.FindAllStringSubmatch(log, 2), uploadLog.FindAllStringSubmatch(log, 2)
	if len(checkout) != 1 || len(upload) != 1 || upload[0][1] != fmt.Sprint(e.ArtifactID) {
		return false
	}
	e.Checkout = checkout[0][1]
	var head, merge renderCommit
	if !get.read(root+"/git/commits/"+p.Head.SHA, &head) || head.SHA != p.Head.SHA || !commitID.MatchString(head.Tree.SHA) {
		return false
	}
	e.Tree = head.Tree.SHA
	return e.Checkout == head.SHA || get.read(root+"/git/commits/"+e.Checkout, &merge) && merge.SHA == e.Checkout &&
		merge.Tree.SHA == e.Tree && len(merge.Parents) == 2 && merge.Parents[0].SHA == p.Base.SHA && merge.Parents[1].SHA == p.Head.SHA
}

func (f *reviewFiles) renderEvidence(p prInfo, lines map[int]changedLine, budget int, pinned *evidenceRecord) renderEvidence {
	skip := func(reason string) renderEvidence { return renderEvidence{Reason: reason} }
	file := lines[1].path
	if budget <= 0 {
		return skip("no room in review budget")
	}
	if p.Merged || p.Files != 1 || path.Base(file) != "kustomization.yaml" || !validContextPath(file) {
		return skip("expected one changed kustomization.yaml in an open PR")
	}
	for _, line := range lines {
		if line.path != file {
			return skip("renamed overlay")
		}
	}
	var e renderEvidence
	e.RunID, e.Attempt, e.pending = f.get.renderRun(p)
	if pinned != nil && (pinned.RunID != e.RunID || pinned.Attempt != e.Attempt) {
		return skip("workflow attempt changed")
	}
	if e.pending {
		e.Reason = "workflow pending or not yet visible"
		return e
	}
	if e.RunID == 0 {
		return skip("no successful matching workflow run")
	}
	var a renderArchive
	var reason string
	var jobsOK bool
	readTogether(func() { a, reason = f.get.renderArchive(p, e.RunID) }, func() { jobsOK = e.jobs(f.get, p, file) })
	if reason != "" {
		return skip(reason)
	}
	e.ArtifactID, e.Digest = a.ID, a.Digest
	if pinned != nil && pinned.ArtifactID != a.ID {
		return skip("artifact changed")
	}
	if !jobsOK {
		return skip("unverified render job")
	}
	var checkoutOK, validationOK bool
	readTogether(func() { checkoutOK = e.checkout(f.get, f.root, p) }, func() {
		if e.ValidationID == 0 {
			return
		}
		log := f.get.artifactLog(f.root, e.ValidationID, "downloaded artifact", a.Digest)
		receipt := fmt.Sprintf(" - %s (ID: %d, Size: %d, Expected Digest: %s)", renderArtifact, a.ID, a.Size, a.Digest)
		validationOK = strings.Count(log, receipt) == 1
	})
	if !checkoutOK || e.ValidationID != 0 && !validationOK {
		return skip("unverified checkout, upload or validation input")
	}
	if f.dir != "" {
		if tree, err := git(f.dir, "rev-parse", p.Head.SHA+"^{tree}"); err != nil || tree != e.Tree {
			return skip("checkout differs from local head tree")
		}
	}
	base := reviewFiles{get: f.get, root: f.root, head: p.Base.SHA, dir: f.dir}
	request := []contextRequest{{Path: file, Reason: "compare the inline patch with CI"}}
	var archive string
	var before, after map[string]string
	var zipErr, baseErr, headErr error
	readTogether(func() {
		archive, zipErr = f.get(fmt.Sprintf("%s/actions/artifacts/%d/zip", f.root, a.ID), "raw")
	}, func() {
		before, baseErr = base.contextFiles("", maxOverlayBytes, request)
	}, func() {
		after, headErr = f.contextFiles("", maxOverlayBytes, request)
	})
	if zipErr != nil || len(archive) != a.Size || "sha256:"+bodyDigest(archive) != a.Digest {
		return skip("missing artifact or digest mismatch")
	}
	entry, manifest, ok := indexedManifest(archive, file)
	if !ok {
		return skip("invalid or missing indexed manifest")
	}
	e.Entry, e.ManifestDigest = entry, "sha256:"+bodyDigest(manifest)
	if baseErr != nil || headErr != nil {
		return skip("base or head overlay unavailable")
	}
	e.Summary = e.compare(before[file], after[file], manifest)
	if len(e.Summary) == 0 {
		return skip("unsupported or ambiguous patch or rendered resource")
	}
	if len(e.Summary) > min(budget, maxVerificationBytes) {
		return skip("summary exceeds review budget")
	}
	e.Used = true
	return e
}
