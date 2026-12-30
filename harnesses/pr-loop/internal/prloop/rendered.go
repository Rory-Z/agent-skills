package prloop

import (
	"archive/zip"
	"bytes"
	"encoding/json"
	"io"
	"io/fs"
	"reflect"
	"regexp"
	"strings"
	"unicode/utf8"

	"go.yaml.in/yaml/v4"
	"go.yaml.in/yaml/v4/plugin/loaderlimits"
)

func readEntry(f *zip.File, limit int) string {
	if f == nil || f.UncompressedSize64 == 0 || f.UncompressedSize64 > uint64(limit) {
		return ""
	}
	r, err := f.Open()
	if err != nil {
		return ""
	}
	b, err := io.ReadAll(io.LimitReader(r, int64(limit)+1))
	if closeErr := r.Close(); err != nil || closeErr != nil || uint64(len(b)) != f.UncompressedSize64 || !utf8.Valid(b) || bytes.IndexByte(b, 0) >= 0 {
		return ""
	}
	return string(b)
}

// Read only the index and a single exact source match. Never extract a ZIP.
func indexedManifest(archive, source string) (string, string, bool) {
	z, err := zip.NewReader(strings.NewReader(archive), int64(len(archive)))
	if err != nil || len(z.File) > 512 {
		return "", "", false
	}
	files := map[string]*zip.File{}
	for _, f := range z.File {
		if !f.Mode().IsRegular() || !fs.ValidPath(f.Name) || strings.ContainsAny(f.Name, "/\\\x00\r\n\t") || files[f.Name] != nil {
			return "", "", false
		}
		files[f.Name] = f
	}
	index := readEntry(files["index.tsv"], 16<<10)
	sources, entries := map[string]string{}, map[string]bool{}
	for _, row := range strings.Split(strings.TrimSuffix(index, "\n"), "\n") {
		entry, name, ok := strings.Cut(row, "\t")
		if !ok || !strings.HasSuffix(entry, ".yaml") || files[entry] == nil || entries[entry] || name == "" ||
			strings.ContainsAny(name, "\r\t") || sources[name] != "" {
			return "", "", false
		}
		sources[name], entries[entry] = entry, true
	}
	entry := sources[source]
	manifest := readEntry(files[entry], 512<<10)
	return entry, manifest, manifest != ""
}

type overlay struct {
	Kind    string
	Patches []struct {
		Patch  string
		Target map[string]string
	}
}

type resource struct {
	Version  string `yaml:"apiVersion"`
	Kind     string
	Metadata struct{ Name, Namespace string }
	Spec     map[string]any
}

var resourceName = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9_.-]{0,252}$`)

func (r resource) sameTarget(other resource) bool {
	return r.Kind == other.Kind && r.Version == other.Version && r.Metadata == other.Metadata
}

func loadYAML(text string, docs any) bool {
	return yaml.Load([]byte(text), docs, yaml.WithAllDocuments(), yaml.WithPlugin(loaderlimits.New(loaderlimits.DepthValue(64), loaderlimits.AliasValue(0)))) == nil
}

// Identify a single modified inline mapping. JSON patches can appear in
// other entries, but their operations cannot identify this resource.
func inlineChange(before, after string) (resource, resource, bool) {
	var a, b []overlay
	if !loadYAML(before, &a) || !loadYAML(after, &b) || len(a) != 1 || len(b) != 1 || a[0].Kind != "Kustomization" ||
		b[0].Kind != a[0].Kind || len(a[0].Patches) != len(b[0].Patches) {
		return resource{}, resource{}, false
	}
	var old, head []resource
	for i, patch := range b[0].Patches {
		prev := a[0].Patches[i]
		if reflect.DeepEqual(patch, prev) {
			continue
		}
		if old != nil || !reflect.DeepEqual(prev.Target, patch.Target) || !loadYAML(prev.Patch, &old) || !loadYAML(patch.Patch, &head) ||
			len(old) != 1 || len(head) != 1 || !old[0].sameTarget(head[0]) {
			return resource{}, resource{}, false
		}
		r := head[0]
		if r.Version == "" || !resourceName.MatchString(r.Kind) || !resourceName.MatchString(r.Metadata.Name) ||
			r.Metadata.Namespace != "" && !resourceName.MatchString(r.Metadata.Namespace) || sensitivePath.MatchString(r.Kind) {
			return resource{}, resource{}, false
		}
		group, version, found := strings.Cut(r.Version, "/")
		if !found {
			group, version = "", group
		}
		identity := map[string]string{"group": group, "version": version, "kind": r.Kind, "name": r.Metadata.Name, "namespace": r.Metadata.Namespace}
		for k, v := range patch.Target {
			if v == "" || identity[k] != v {
				return resource{}, resource{}, false
			}
		}
	}
	if old == nil {
		return resource{}, resource{}, false
	}
	return old[0], head[0], true
}

// Compare complete field values, including their YAML types and inherited
// keys. No scalar or list value from the artifact goes into the prompt.
func (e renderEvidence) compare(before, after, manifest string) json.RawMessage {
	old, head, ok := inlineChange(before, after)
	var docs []resource
	if !ok || !loadYAML(manifest, &docs) {
		return nil
	}
	var match *resource
	for i := range docs {
		if head.sameTarget(docs[i]) {
			if match != nil {
				return nil
			}
			match = &docs[i]
		}
	}
	if match == nil {
		return nil
	}
	keys := map[string]bool{}
	for k := range old.Spec {
		keys[k] = true
	}
	for k := range head.Spec {
		keys[k] = true
	}
	fields := map[string]any{}
	for k := range keys {
		previous, was := old.Spec[k]
		want, has := head.Spec[k]
		if was == has && reflect.DeepEqual(previous, want) {
			continue
		}
		if !resourceName.MatchString(k) || sensitivePath.MatchString(k) {
			return nil
		}
		change := "modified"
		if !was {
			change = "added"
		} else if !has {
			change = "removed"
		}
		actual, present := match.Spec[k]
		result := "differs from patch"
		if !present {
			result = "absent"
		} else if has && reflect.DeepEqual(actual, want) {
			result = "equals entire head patch field"
		}
		fields["spec."+k] = map[string]string{"patch": change, "rendered_head": result}
	}
	if len(fields) == 0 {
		return nil
	}
	ci := map[string]any{"run_id": e.RunID, "attempt": e.Attempt, "render": "success"}
	if e.ValidationID != 0 {
		ci["cell_api_validation"] = "success"
	}
	summary, err := json.Marshal(map[string]any{
		"ci": ci, "target": []string{head.Kind, head.Metadata.Namespace, head.Metadata.Name},
		"fields": fields, "base_render": nil, "live_observations": nil,
	})
	if err != nil {
		return nil
	}
	return summary
}
