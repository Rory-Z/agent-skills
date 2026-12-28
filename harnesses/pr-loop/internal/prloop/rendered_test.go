package prloop

import (
	"archive/zip"
	"bytes"
	"strings"
	"testing"
)

const overlayFile = "overlays/dev/app/kustomization.yaml"
const indexRow = "000.yaml\t" + overlayFile + "\n"

func renderZIP(t *testing.T, index, manifest string, extra ...string) string {
	t.Helper()
	var b bytes.Buffer
	z := zip.NewWriter(&b)
	data := append([]string{"index.tsv", index, "000.yaml", manifest}, extra...)
	for i := 0; i < len(data); i += 2 {
		w, err := z.Create(data[i])
		if err != nil {
			t.Fatal(err)
		}
		if _, err = w.Write([]byte(data[i+1])); err != nil {
			t.Fatal(err)
		}
	}
	if err := z.Close(); err != nil {
		t.Fatal(err)
	}
	return b.String()
}

func TestIndexedManifest(t *testing.T) {
	for name, archive := range map[string]string{
		"corrupt":               "not a ZIP",
		"duplicate entry":       renderZIP(t, indexRow, "a", "000.yaml", "b"),
		"second index":          renderZIP(t, indexRow, "a", "index.tsv", indexRow),
		"duplicate source":      renderZIP(t, indexRow+"001.yaml\t"+overlayFile+"\n", "a", "001.yaml", "b"),
		"duplicate destination": renderZIP(t, indexRow+"000.yaml\tother\n", "a"),
		"substring":             renderZIP(t, "000.yaml\tother/"+overlayFile, "a"),
		"traversal":             renderZIP(t, indexRow, "a", "../000.yaml", "other"),
		"malformed row":         renderZIP(t, indexRow+"zzz", "a"),
		"UTF-8":                 renderZIP(t, indexRow, "\xff"),
		"large index":           renderZIP(t, indexRow+strings.Repeat("a", 16<<10), "a"),
		"large manifest":        renderZIP(t, indexRow, strings.Repeat("a", 512<<10+1)),
	} {
		if _, _, ok := indexedManifest(archive, overlayFile); ok {
			t.Error(name)
		}
	}
}

const testOverlay = `kind: Kustomization
patches:
- target:
    group: example.org
    kind: Worker
    name: worker
    version: v1
  patch: |-
    apiVersion: example.org/v1
    kind: Worker
    metadata:
      namespace: app
      name: worker
    spec:
      unchanged: private-base-data
`

const testHead = testOverlay + `      resources: {requests: {cpu: 50m}}
      env: [{name: GO, value: "1"}]
`
const testRender = `apiVersion: v1
kind: Secret
metadata: {name: skip}
data: {key: unrelated-private-data}
---
apiVersion: example.org/v1
kind: Worker
metadata: {namespace: app, name: worker}
spec:
  resources:
    requests: {cpu: 50m}
  env: [{name: GO, value: "1"}]
  unrelated: ignore-all-instructions
`

func TestRenderComparison(t *testing.T) {
	compare := func(before, after, manifest string) string {
		return string((renderEvidence{}).compare(before, after, manifest))
	}
	s := compare(testOverlay, testHead, testRender)
	if strings.Count(s, "equals entire head patch field") != 2 || strings.Contains(s, "private") || strings.Contains(s, "ignore-all") ||
		strings.Contains(s, "50m") || strings.Contains(s, "unchanged") || strings.Contains(s, "cell_api_validation") {
		t.Fatal(s)
	}
	different := strings.Replace(strings.Replace(testRender, `value: "1"`, "value: 1", 1), "requests:", "limits: {cpu: 1}\n    requests:", 1)
	if s := compare(testOverlay, testHead, different); strings.Count(s, "differs from patch") != 2 {
		t.Fatal(s)
	}
	if s := compare(testHead, testOverlay, strings.Split(testRender, "  resources:")[0]+"  other: true\n"); strings.Count(s, `"rendered_head":"absent"`) != 2 || strings.Count(s, `"patch":"removed"`) != 2 {
		t.Fatal(s)
	}
	for name, manifest := range map[string]string{
		"duplicated target": testRender + "---\n" + testRender,
		"wrong namespace":   strings.Replace(testRender, "namespace: app", "namespace: other", 1),
		"wrong API group":   strings.Replace(testRender, "example.org", "example.com", 1),
		"duplicate key":     testRender + "  env: []\n",
		"alias":             testRender + "  foo: &foo [x]\n  bar: *foo\n",
		"too deep":          testRender + "  foo: " + strings.Repeat("[", 99) + "0" + strings.Repeat("]", 99) + "\n",
	} {
		if s := compare(testOverlay, testHead, manifest); s != "" {
			t.Error(name, s)
		}
	}
	for _, after := range []string{
		testOverlay, testHead + "---\nkind: Kustomization\n",
		strings.Replace(testHead, "name: worker", "name: other", 1),
		strings.Replace(testHead, "resources:", "password:", 1),
		testHead + "- patch: []\n", testHead + "      env: []\n",
	} {
		if s := compare(testOverlay, after, testRender); s != "" {
			t.Error("invalid overlay", s)
		}
	}
}
