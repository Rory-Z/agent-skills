package prloop

import (
	"encoding/json"
	"errors"
	"fmt"
	"maps"
)

const reuseInstructions = `Use the complete new patch. unchanged_from identifies the earlier head in this thread whose title, description, Spec and repository documents were verified unchanged. Only the supplemental files listed in unchanged_files or supplied in context are current. Ignore older versions. If required material is unavailable, return blocked.
`

const remainingInstructions = `Inspect context and unchanged_files before requesting anything else. These supplemental files count toward the current head's limit. You may request up to %d other files and %d more bytes in a single batch.
`

const suppliedInstructions = `All supplemental context for this head has been supplied. No more files may be requested. Return complete or blocked with requests empty. If essential evidence is missing, return blocked.
`

const refreshInstructions = `Recheck the prior findings using the current snapshot. Discard all previous files and request any missing evidence again.
`

// The checkpoint contains only identifiers, paths and digests. File bodies
// used for citations always come from the current commit.
type reviewContext struct {
	Head, Thread, Digest string
	Files                map[string]string
}

func (c *reviewContext) digest(g *grant, lines map[int]changedLine, docs map[string]string) string {
	paths := map[string]bool{}
	for _, line := range lines {
		paths[line.path] = true
	}
	data, _ := json.Marshal([]any{g.approval(), c.Head, c.Thread, c.Files, paths, docs})
	return bodyDigest(string(data))
}

// Hints are optional. Drop the entire batch if it cannot be validated or
// would displace required inputs at the new head.
func (s State) refreshContext(source *reviewFiles, lines map[int]changedLine, docs map[string]string, budget int) (map[string]string, bool) {
	c := s.Context
	if c == nil || s.Grant.CommentOnly || source.dir == "" || source.head != s.Head || s.Pushes == 0 || s.Sessions.Reviews != s.Pushes ||
		c.Thread != s.Sessions.Review || len(c.Files) > maxContextFiles || c.Digest != c.digest(s.Grant, lines, docs) {
		return nil, false
	}
	parent, err := git(source.dir, "rev-parse", source.head+"^")
	if err != nil || parent != c.Head {
		return nil, false
	}
	if len(c.Files) == 0 {
		return nil, true
	}
	requests := make([]contextRequest, 0, len(c.Files))
	for path := range c.Files {
		requests = append(requests, contextRequest{Path: path, Reason: "Recheck a previous review input."})
	}
	extra, err := source.contextFiles(s.Grant.Spec, budget, requests)
	if err != nil {
		return nil, false
	}
	raw, _ := json.Marshal(extra)
	if len(raw)+len(`,"context":`) > budget || apiKeyPattern.Match(raw) {
		return nil, false
	}
	return extra, true
}

func (c *reviewContext) compact(input map[string]any, extra map[string]string, full []byte) ([]byte, bool) {
	delete(input, "title")
	delete(input, "description")
	delete(input, "spec")
	delete(input, "documents")
	input["unchanged_from"] = c.Head
	changed, same := maps.Clone(extra), map[string]bool{}
	for path, body := range extra {
		if c.Files[path] == bodyDigest(body) {
			delete(changed, path)
			same[path] = true
		}
	}
	if len(same) > 0 {
		input["unchanged_files"] = same
	}
	if len(changed) == 0 {
		delete(input, "context")
	} else {
		input["context"] = changed
	}
	reduced, _ := json.Marshal(input)
	if len(reduced)+len(reuseInstructions) >= len(full)+len(refreshInstructions) {
		return full, false
	}
	return reduced, true
}

func contextLeft(extra map[string]string) (int, int) {
	left := maxContextBytes
	for _, body := range extra {
		left -= len(body)
	}
	return maxContextFiles - len(extra), left
}

func (source *reviewFiles) supplement(spec string, budget int, extra map[string]string, requests []contextRequest) (contextSupplement, error) {
	count, left := contextLeft(extra)
	if len(requests) > count {
		return contextSupplement{}, errors.New("context file count exceeds review limit")
	}
	for _, req := range requests {
		if _, ok := extra[req.Path]; ok {
			return contextSupplement{}, fmt.Errorf("context already supplied: %s", req.Path)
		}
	}
	unavailable := make(contextExclusions)
	files, err := source.readContext(spec, min(budget, left), requests, unavailable)
	return contextSupplement{Head: source.head, Files: files, Unavailable: unavailable}, err
}
