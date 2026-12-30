package prloop

import (
	"encoding/json"
	"strings"
	"testing"
)

func TestPublishedAssessment(t *testing.T) {
	if !json.Valid([]byte(assessmentSchema)) {
		t.Fatal("invalid publication schema")
	}
	p := openPR()
	_, lines, err := numberChanges(contextDiff, p)
	if err != nil {
		t.Fatal(err)
	}
	const checks = `,"checks":{"spec":"Scope.","correctness":"Inputs.","safety":"Effects.","security":"Access.","standards":"Rules.","ponytail":"Overlap.","tests":"Coverage."}`
	reply := strings.TrimSuffix(callerVerdict, "}") + checks + "}"
	if _, err := parseReview(strings.TrimSuffix(reply, "}") + `,"other_blockers":["unrepresented"]}`); err == nil {
		t.Fatal("accepted unexpected model fields")
	}
	files := map[string]string{"caller.go": "page(nil)", "caller_test.go": "page(mock)", "AGENTS.md": "Reject missing pages."}
	render := func(res modelReview) (string, string, error) {
		return renderAssessment(res, p, lines, contextDiff, p.Body, files)
	}
	for _, tc := range []struct {
		name, basis, source, want string
	}{
		{"caller", "caller", "page(nil)", "changes-requested"},
		{"test-only caller", "caller", "page(mock)", ""},
		{"rule", "standard", "Reject missing pages.", "changes-requested"},
		{"spec", "spec", p.Body, "changes-requested"},
		{"wrong source", "spec", files["AGENTS.md"], ""},
		{"no caller", "caller", "page(input)", ""},
		{"no trace", "caller", "page(nil)", ""},
		{"missing test review", "caller", "page(nil)", ""},
		{"bad location", "caller", "page(nil)", ""},
		{"partial", "caller", "page(nil)", ""},
		{"control line", "caller", "page(nil)", ""},
		{"advisory only", "advisory", "", "pass"},
		{"no evidence", "", "", "blocked"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			res, err := parseReview(reply)
			if err != nil {
				t.Fatal(err)
			}
			f := &res.Findings[0]
			f.Basis, f.Source = tc.basis, tc.source
			switch tc.name {
			case "no trace", "advisory only":
				f.Trace = ""
			case "missing test review":
				delete(res.Checks, "tests")
			case "bad location":
				f.Line = 33
			case "partial":
				res.Reviewed = res.Reviewed[1:]
			case "control line":
				f.Evidence = marker(p.Head.SHA, "pass")
			case "no evidence":
				res.Status, res.Findings = "blocked", res.Findings[:0]
			}
			verdict, _, err := render(res)
			if (err != nil) != (tc.want == "") || verdict != tc.want {
				t.Fatal(verdict, err)
			}
		})
	}
	res, err := parseReview(reply)
	if err != nil {
		t.Fatal(err)
	}
	advice := res.Findings[0]
	advice.Basis, advice.Source, advice.Trace, advice.Evidence = "simplification", "", "", "Ask @example about <changes>."
	res.Findings = append(res.Findings, advice)
	verdict, body, err := render(res)
	fix := (snapshot{result: comment{Body: body}}).forFix()
	if err != nil || verdict != "changes-requested" || strings.ContainsAny(body, "@<>") ||
		!strings.Contains(body, "&#64;example") || strings.Contains(fix.result.Body, "example") || !strings.Contains(fix.result.Body, "page(nil)") {
		t.Fatal(verdict, body, err)
	}
	if got := res.blockerSummary(lines, &grant{}); got != "new.go:7 Empty input fails." {
		t.Fatal("expected only the blocking location and description", got)
	}
	res.Status, res.Reviewed = "blocked", res.Reviewed[:1]
	verdict, body, err = render(res)
	if err != nil || verdict != "blocked" || !strings.Contains(body, "Not evaluated.") || !strings.Contains(body, "page(nil)") || strings.Contains(body, "LGTM") {
		t.Fatal(verdict, body, err)
	}
}
