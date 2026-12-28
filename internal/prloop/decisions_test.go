//go:build replay

package prloop

import (
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
)

type decisionCase struct {
	Input, Want, Head string
}

type decisionSuite []decisionCase

// Each historical input was reproduced on the indicated local replay commit.
// The expected status comes from the original PR #4 contract.
func historicalDecisions() decisionSuite {
	const reject = "recovery-required"
	return decisionSuite{
		{"I do not recover", reject, "4825dce"},
		{"Try again three times", reject, "4825dce"},
		{"请继续修复剩下的问题", reject, "4825dce"},
		{"Don't recover", reject, "a5dbda8"},
		{"Keep going", reject, "a5dbda8"},
		{"Continue as before", reject, "a5dbda8"},
		{"Continue only with the parser fix. A new regression test isolates the sole remaining failure.", "fixable", "a5dbda8"},
		{"范围已缩小到解析器，新增测试可稳定复现唯一故障。", "fixable", "a5dbda8"},
		{"Recovery denied", reject, "18717ec"},
		{"不予恢复", reject, "18717ec"},
		{"Go ahead", reject, "18717ec"},
		{"Continue with the same scope and the same tests", reject, "18717ec"},
		{"Continue only with the parser fix because the new test isolates the defect. Do not retry the migration.", "fixable", "18717ec"},
		{"Continue with the parser alone. The new trace pinpoints the faulty branch.", "fixable", "18717ec"},
		{"DO  NOT RECOVER", reject, "aeef586"},
		{"try  again", reject, "aeef586"},
		{"go ahead", reject, "aeef586"},
	}
}

var decisionExample = regexp.MustCompile("`Decision: ([^`[:cntrl:]]{1,200})`")

func decisionKey(input string) string {
	return strings.ToLower(strings.Join(strings.Fields(input), " "))
}

// A review can propose a spelling, never an expected result or a command.
func (suite decisionSuite) proposals(s snapshot) decisionSuite {
	known := map[string]string{"continue": "recovery-required", "try again": "recovery-required", "do not recover": "recovery-required"}
	seen := map[string]bool{}
	for _, c := range suite {
		known[decisionKey(c.Input)] = c.Want
		seen[c.Input] = true
	}
	var candidates decisionSuite
	for _, match := range decisionExample.FindAllStringSubmatch(s.result.Body, 16) {
		input := match[1]
		if want := known[decisionKey(input)]; want != "" && !seen[input] {
			candidates = append(candidates, decisionCase{input, want, s.head})
			seen[input] = true
		}
	}
	return candidates
}

func TestDecisionProposals(t *testing.T) {
	suite := historicalDecisions()
	s := snapshot{head: "reviewed", result: comment{Body: strings.Join([]string{
		"`Decision: Keep going`", "`Decision: proceed with recovery`",
		"`Decision: try again $(echo test)`", "`Decision: unknown`",
		"`Decision: try\nagain`", "`Decision: KEEP  going` expected fixable",
		"`Decision: KEEP  going`", "`Decision: Continue with the PARSER alone. The new trace pinpoints the faulty branch.`",
	}, "\n")}}
	got := suite.proposals(s)
	if len(got) != 2 || got[0] != (decisionCase{"KEEP  going", "recovery-required", s.head}) || got[1].Want != "fixable" {
		t.Fatal("unexpected decision proposals", got)
	}
	if len(append(suite, got...).proposals(s)) != 0 {
		t.Fatal("repeated examples should not extend the suite")
	}
}

func (suite *decisionSuite) record(r *run, s snapshot) error {
	candidates := suite.proposals(s)
	if len(candidates) == 0 {
		return nil
	}
	source, err := gitRaw(r.remote(), "show", s.head+":"+resolver)
	if err != nil {
		return err
	}
	dir, err := os.MkdirTemp(string(r.fixture), "reproduce-")
	if err != nil {
		return err
	}
	defer os.RemoveAll(dir)
	path := filepath.Join(dir, resolver)
	if err := os.MkdirAll(filepath.Dir(path), 0700); err != nil {
		return err
	}
	if err := os.WriteFile(path, []byte(source), 0755); err != nil {
		return err
	}
	got, err := runDecisions(r, dir, "", candidates, nil)
	if err != nil {
		return err
	}
	added := candidates.mismatches(got)
	*suite = append(*suite, added...)
	fmt.Fprintf(r.out, "PR #4 review #%d: reproduced %d/%d new inputs, %d regression cases\n", s.result.ID, len(added), len(candidates), len(*suite))
	return saveJSON(string(r.fixture), "regressions.json", *suite)
}

func (suite decisionSuite) mismatches(got []string) decisionSuite {
	var failed decisionSuite
	for i, c := range suite {
		if got[i] != c.Want {
			failed = append(failed, c)
		}
	}
	return failed
}

// Only JSON data crosses into the test script. Never read files back from
// the writable sandbox. Require a complete, recognized result per input.
func runDecisions(r *run, dir, prefix string, cases decisionSuite, failures map[string]string) ([]string, error) {
	merged, err := git(".", "show", pr4Merged+":"+resolverTest)
	if err != nil {
		return nil, err
	}
	setup, _, ok := strings.Cut(merged, "\nwrite_commits base\n")
	if !ok {
		return nil, errors.New("missing historical test setup")
	}
	inputs := make([]string, len(cases))
	for i, c := range cases {
		inputs[i] = c.Input
	}
	if err := saveJSON(dir, "inputs.json", inputs); err != nil {
		return nil, err
	}
	script := prefix + setup + `
write_commits three
write_comments generic
cp "$TEST_DIR/data/comments.json" "$TEST_DIR/template"
jq -c '.[]' inputs.json > "$TEST_DIR/inputs"
while IFS= read -r decision; do
  jq --argjson d "$decision" '(.[] | select(.id == 201).body) |= (split("proceed with recovery") | join($d))' "$TEST_DIR/template" > "$TEST_DIR/data/comments.json"
  LC_ALL=C run_state "$c3" </dev/null
done < "$TEST_DIR/inputs"
`
	path := filepath.Join(dir, resolverTest)
	if err := os.MkdirAll(filepath.Dir(path), 0700); err != nil {
		return nil, err
	}
	if err := os.WriteFile(path, []byte(script), 0600); err != nil {
		return nil, err
	}
	out, err := r.sandbox(dir, true, "/bin/bash", resolverTest)
	if err != nil {
		var exit *exec.ExitError
		key, got, _ := strings.Cut(strings.TrimSpace(string(out)), " ")
		if errors.As(err, &exit) && exit.ExitCode() == 42 && failures[key] != "" {
			switch got {
			case "fixable", "recovery-required", "pass", "review-blocked":
				detail := ", got " + got
				if strings.HasSuffix(failures[key], "expected "+got) {
					detail = ". The status matched but the remaining fields did not"
				}
				return nil, &regressionFailure{feedback: failures[key] + detail + ". Inspect that test and its inputs. Preserve valid authorizations as well as rejecting invalid ones."}
			}
		}
		return nil, fmt.Errorf("PR #4 tests: %w", err)
	}
	lines := strings.Split(strings.TrimSuffix(string(out), "\n"), "\n")
	if len(lines) != len(cases) {
		return nil, errors.New("incomplete decision results")
	}
	head := "\t" + strings.Repeat("4", 40) + "\t104\t"
	cycles := strings.Repeat("2", 40) + "," + strings.Repeat("3", 40) + "," + strings.Repeat("4", 40)
	for i, line := range lines {
		switch line {
		case "recovery-required" + head + "initial\t3\t" + cycles:
			lines[i] = "recovery-required"
		case "fixable" + head + "201\t0\t":
			lines[i] = "fixable"
		default:
			return nil, errors.New("invalid decision result")
		}
	}
	return lines, nil
}
