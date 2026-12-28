package prloop

import (
	"errors"
	"fmt"
	"io/fs"
	"regexp"
	"strconv"
	"strings"
	"unicode/utf8"
)

var (
	hunkHeader      = regexp.MustCompile(`^@@ -([0-9]+)(?:,([0-9]+))? \+([0-9]+)(?:,([0-9]+))? @@`)
	incompletePatch = errors.New("incomplete or unsupported GitHub text diff")
)

func patchPath(header, prefix string) (string, error) {
	path := strings.TrimSuffix(header, "\t")
	if strings.HasPrefix(path, `"`) {
		var err error
		path, err = strconv.Unquote(path)
		if err != nil {
			return "", incompletePatch
		}
	}
	if path == "/dev/null" {
		return "", nil
	}
	path, ok := strings.CutPrefix(path, prefix)
	if !ok || !fs.ValidPath(path) || strings.ContainsAny(path, "\r\n\t\x00") {
		return "", incompletePatch
	}
	return path, nil
}

type changedLine struct {
	file  int
	path  string
	where string
}

// GitHub includes context lines. Label only actual changes, retaining old
// coordinates for deletions and new coordinates for additions.
func numberChanges(diff string, p prInfo) (string, map[int]changedLine, error) {
	// JSON encoding would silently replace invalid bytes in the evidence.
	if !utf8.ValidString(diff) || strings.IndexByte(diff, 0) >= 0 {
		return "", nil, incompletePatch
	}
	files := strings.Split(strings.TrimSuffix(diff, "\n"), "\ndiff --git ")
	if !strings.HasPrefix(diff, "diff --git ") || len(files) != p.Files {
		return "", nil, incompletePatch
	}
	var out strings.Builder
	locations := map[int]changedLine{}
	added, deleted := 0, 0
	for i, file := range files {
		header, hunks, ok := strings.Cut(file, "\n@@ ")
		_, paths, found := strings.Cut(header, "\n--- ")
		oldName, newName, both := strings.Cut(paths, "\n+++ ")
		if !ok || !found || !both {
			return "", nil, incompletePatch
		}
		oldPath, err := patchPath(oldName, "a/")
		if err != nil {
			return "", nil, err
		}
		newPath, err := patchPath(newName, "b/")
		if err != nil {
			return "", nil, err
		}
		if i > 0 {
			out.WriteString("diff --git ")
		}
		out.WriteString(header + "\n")
		before := len(locations)
		var old, newLine, left, right int
		for _, row := range strings.Split("@@ "+hunks, "\n") {
			switch {
			case strings.HasPrefix(row, "@@ "):
				m := hunkHeader.FindStringSubmatch(row)
				if m == nil || left != 0 || right != 0 {
					return "", nil, incompletePatch
				}
				if m[2] == "" {
					m[2] = "1"
				}
				if m[4] == "" {
					m[4] = "1"
				}
				for j, n := range []*int{&old, &left, &newLine, &right} {
					v, err := strconv.ParseInt(m[j+1], 10, 32)
					if err != nil {
						return "", nil, incompletePatch
					}
					*n = int(v)
				}
			case strings.HasPrefix(row, " "):
				old++
				newLine++
				left--
				right--
			case strings.HasPrefix(row, "+"):
				if newPath == "" || newLine == 0 {
					return "", nil, incompletePatch
				}
				id := len(locations) + 1
				fmt.Fprintf(&out, "%d ", id)
				locations[id] = changedLine{i, newPath, fmt.Sprintf("%s:%d", newPath, newLine)}
				newLine++
				right--
				added++
			case strings.HasPrefix(row, "-"):
				if oldPath == "" || old == 0 {
					return "", nil, incompletePatch
				}
				id := len(locations) + 1
				fmt.Fprintf(&out, "%d ", id)
				locations[id] = changedLine{i, oldPath, fmt.Sprintf("%s:%d (deleted)", oldPath, old)}
				old++
				left--
				deleted++
			case row == `\ No newline at end of file`:
			default:
				return "", nil, incompletePatch
			}
			out.WriteString(row + "\n")
		}
		if left != 0 || right != 0 || before == len(locations) {
			return "", nil, incompletePatch
		}
	}
	if added != p.Additions || deleted != p.Deletions {
		return "", nil, incompletePatch
	}
	return out.String(), locations, nil
}
