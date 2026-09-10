package verdict

import (
	"encoding/json"
	"reflect"
	"strings"
	"testing"
)

func validResultJSON() string {
	return `{
		"score": 0.85,
		"verdict": "approve",
		"summary": "Solid change with minor nits.",
		"findings": [
			{"severity": "minor", "path": "internal/foo/foo.go", "line": 42, "title": "Unclear name", "detail": "Rename x to retryCount."},
			{"severity": "info", "path": "README.md", "title": "Docs drift", "detail": "Mention the new flag."}
		]
	}`
}

func TestParseValid(t *testing.T) {
	r, err := Parse([]byte(validResultJSON()))
	if err != nil {
		t.Fatalf("Parse returned error: %v", err)
	}
	if r.Score != 0.85 {
		t.Errorf("Score = %v, want 0.85", r.Score)
	}
	if r.Verdict != Approve {
		t.Errorf("Verdict = %q, want %q", r.Verdict, Approve)
	}
	if r.Summary != "Solid change with minor nits." {
		t.Errorf("Summary = %q", r.Summary)
	}
	if len(r.Findings) != 2 {
		t.Fatalf("len(Findings) = %d, want 2", len(r.Findings))
	}
	if r.Findings[0].Severity != SeverityMinor || r.Findings[0].Line != 42 {
		t.Errorf("Findings[0] = %+v", r.Findings[0])
	}
	if r.Findings[1].Line != 0 {
		t.Errorf("Findings[1].Line = %d, want 0 (absent)", r.Findings[1].Line)
	}
}

func TestParseInvalid(t *testing.T) {
	finding := func(sev, path, title, detail string, line int) string {
		b, _ := json.Marshal(map[string]any{
			"severity": sev, "path": path, "title": title, "detail": detail, "line": line,
		})
		return string(b)
	}
	doc := func(score any, verdict, summary, findings string) string {
		s, _ := json.Marshal(score)
		v, _ := json.Marshal(verdict)
		sum, _ := json.Marshal(summary)
		return `{"score": ` + string(s) + `, "verdict": ` + string(v) + `, "summary": ` + string(sum) + `, "findings": [` + findings + `]}`
	}

	cases := []struct {
		name    string
		input   string
		wantErr string
	}{
		{"malformed json", `{not json`, "parse"},
		{"missing score", `{"verdict": "approve", "summary": "s", "findings": []}`, "score"},
		{"score below zero", doc(-0.01, "approve", "s", ""), "score"},
		{"score above one", doc(1.01, "approve", "s", ""), "score"},
		{"missing verdict", `{"score": 0.5, "summary": "s", "findings": []}`, "verdict"},
		{"invalid verdict enum", doc(0.5, "reject", "s", ""), "verdict"},
		{"missing summary", `{"score": 0.5, "verdict": "approve", "findings": []}`, "summary"},
		{"invalid severity", doc(0.5, "approve", "s", finding("catastrophic", "a.go", "t", "d", 1)), "severity"},
		{"missing finding path", doc(0.5, "approve", "s", finding("major", "", "t", "d", 1)), "path"},
		{"missing finding title", doc(0.5, "approve", "s", finding("major", "a.go", "", "d", 1)), "title"},
		{"missing finding detail", doc(0.5, "approve", "s", finding("major", "a.go", "t", "", 1)), "detail"},
		{"negative finding line", doc(0.5, "approve", "s", finding("major", "a.go", "t", "d", -1)), "line"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			_, err := Parse([]byte(tc.input))
			if err == nil {
				t.Fatalf("Parse(%s) succeeded, want error mentioning %q", tc.input, tc.wantErr)
			}
			if !strings.Contains(err.Error(), tc.wantErr) {
				t.Errorf("error %q does not mention %q", err.Error(), tc.wantErr)
			}
		})
	}
}

func TestSeverityEnum(t *testing.T) {
	for _, sev := range []Severity{SeverityCritical, SeverityMajor, SeverityMinor, SeverityInfo} {
		f := Finding{Severity: sev, Path: "a.go", Title: "t", Detail: "d"}
		r := Result{Score: 0.5, Verdict: Approve, Summary: "s", Findings: []Finding{f}}
		if err := r.Validate(); err != nil {
			t.Errorf("severity %q rejected: %v", sev, err)
		}
	}
}

func TestDerive(t *testing.T) {
	cases := []struct {
		name      string
		score     float64
		threshold float64
		want      Decision
	}{
		{"just below default threshold", 0.599, DefaultThreshold, RequestChanges},
		{"exactly at default threshold", 0.600, DefaultThreshold, Approve},
		{"floor score", 0.0, DefaultThreshold, RequestChanges},
		{"ceiling score", 1.0, DefaultThreshold, Approve},
		{"custom threshold below", 0.79, 0.80, RequestChanges},
		{"custom threshold at", 0.80, 0.80, Approve},
		{"zero threshold approves zero", 0.0, 0.0, Approve},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if got := Derive(tc.score, tc.threshold); got != tc.want {
				t.Errorf("Derive(%v, %v) = %q, want %q", tc.score, tc.threshold, got, tc.want)
			}
		})
	}
}

func TestDefaultThreshold(t *testing.T) {
	if DefaultThreshold != 0.60 {
		t.Errorf("DefaultThreshold = %v, want 0.60", DefaultThreshold)
	}
}

func TestMarshalRoundTrip(t *testing.T) {
	orig := Result{
		Score:   0.4,
		Verdict: RequestChanges,
		Summary: "Needs work.",
		Findings: []Finding{
			{Severity: SeverityCritical, Path: "cmd/om/main.go", Line: 7, Title: "Panic on nil", Detail: "Guard the pointer."},
			{Severity: SeverityInfo, Path: "docs/spec.md", Title: "Typo", Detail: "Fix spelling."},
		},
	}
	data, err := json.Marshal(orig)
	if err != nil {
		t.Fatalf("Marshal: %v", err)
	}
	back, err := Parse(data)
	if err != nil {
		t.Fatalf("Parse of marshaled data: %v", err)
	}
	// Parse always derives Finding.ID from Path and Title; orig never set
	// one, so compare everything else and check IDs separately below.
	want := orig
	for i := range want.Findings {
		want.Findings[i].ID = findingID(want.Findings[i].Path, want.Findings[i].Title)
	}
	if !reflect.DeepEqual(*back, want) {
		t.Errorf("round trip mismatch:\n got %+v\nwant %+v", *back, want)
	}
	// Optional line must be omitted, not emitted as 0, when absent.
	if strings.Contains(string(data), `"line":0`) {
		t.Errorf("absent line serialized as 0: %s", data)
	}
}

// TestFindingIDStability covers the identity scheme --prior-findings
// depends on: the same path+title always yields the same id (so a
// resubmit can recognize a finding across runs), and a different title
// yields a different id (so two distinct findings never collide).
func TestFindingIDStability(t *testing.T) {
	doc := func(title string) string {
		return `{"score":0.5,"verdict":"request_changes","summary":"s","findings":[` +
			`{"severity":"major","path":"a.go","title":"` + title + `","detail":"d"}]}`
	}
	r1, err := Parse([]byte(doc("unclear name")))
	if err != nil {
		t.Fatalf("Parse: %v", err)
	}
	r2, err := Parse([]byte(doc("unclear name")))
	if err != nil {
		t.Fatalf("Parse: %v", err)
	}
	if r1.Findings[0].ID == "" {
		t.Fatal("Finding.ID is empty, want a derived id")
	}
	if r1.Findings[0].ID != r2.Findings[0].ID {
		t.Errorf("id changed across runs with identical path/title: %q != %q", r1.Findings[0].ID, r2.Findings[0].ID)
	}
	r3, err := Parse([]byte(doc("different title")))
	if err != nil {
		t.Fatalf("Parse: %v", err)
	}
	if r1.Findings[0].ID == r3.Findings[0].ID {
		t.Errorf("id did not change for a different title: %q", r1.Findings[0].ID)
	}
}

// TestFindingIDDisambiguation covers the collision this feature depends on
// not happening: two findings with the same path and title within one
// verdict (the same rule flagged at two different lines) must get distinct
// ids, and the result must itself survive as --prior-findings input on a
// resubmit (verdict.PriorFinding uses the same id field and the cli layer
// rejects duplicates outright).
func TestFindingIDDisambiguation(t *testing.T) {
	doc := `{"score":0.4,"verdict":"request_changes","summary":"s","findings":[` +
		`{"severity":"major","path":"a.go","title":"missing nil check","detail":"line 10","line":10},` +
		`{"severity":"major","path":"a.go","title":"missing nil check","detail":"line 40","line":40},` +
		`{"severity":"minor","path":"b.go","title":"unrelated","detail":"d"}` +
		`]}`
	r, err := Parse([]byte(doc))
	if err != nil {
		t.Fatalf("Parse: %v", err)
	}
	if len(r.Findings) != 3 {
		t.Fatalf("len(Findings) = %d, want 3", len(r.Findings))
	}
	ids := make(map[string]bool, len(r.Findings))
	for _, f := range r.Findings {
		if f.ID == "" {
			t.Fatalf("Finding %+v has empty id", f)
		}
		if ids[f.ID] {
			t.Fatalf("duplicate id %q across findings: %+v", f.ID, r.Findings)
		}
		ids[f.ID] = true
	}
	base := findingID("a.go", "missing nil check")
	if r.Findings[0].ID != base {
		t.Errorf("first occurrence ID = %q, want unsuffixed base %q (stability for the common case)", r.Findings[0].ID, base)
	}
	if r.Findings[1].ID != base+"-2" {
		t.Errorf("second occurrence ID = %q, want %q", r.Findings[1].ID, base+"-2")
	}
	if r.Findings[2].ID != findingID("b.go", "unrelated") {
		t.Errorf("unrelated finding ID = %q, want its own base id unchanged", r.Findings[2].ID)
	}
}

// TestParseWithPriorFindings covers the contract backend.Run relies on:
// a response missing prior_findings fails when required, and passes it
// through unchanged when it completely classifies the given ids.
func TestParseWithPriorFindings(t *testing.T) {
	withPrior := `{"score":0.8,"verdict":"approve","summary":"ok","findings":[],` +
		`"prior_findings":{"resolved":["a"],"unresolved":[],"regressed":[]}}`
	withoutPrior := `{"score":0.8,"verdict":"approve","summary":"ok","findings":[]}`

	if _, err := ParseWithPriorFindings([]byte(withoutPrior), []string{"a"}); err == nil || !strings.Contains(err.Error(), "prior_findings") {
		t.Errorf("ParseWithPriorFindings without the field: err = %v, want error mentioning prior_findings", err)
	}
	r, err := ParseWithPriorFindings([]byte(withPrior), []string{"a"})
	if err != nil {
		t.Fatalf("ParseWithPriorFindings: %v", err)
	}
	if r.PriorFindings == nil || len(r.PriorFindings.Resolved) != 1 {
		t.Errorf("PriorFindings = %+v, want one resolved", r.PriorFindings)
	}

	// Plain Parse never requires the field.
	if _, err := Parse([]byte(withoutPrior)); err != nil {
		t.Errorf("Parse without prior_findings: %v, want no error", err)
	}
}

// TestParseWithPriorFindingsCompleteness covers the classification
// completeness check (om-59p rework): an empty or partial classification
// must fail closed rather than let an unclassified id read as
// resolved-by-omission, and an id outside the given set must be rejected
// as unknown rather than silently accepted.
func TestParseWithPriorFindingsCompleteness(t *testing.T) {
	doc := func(priorFindings string) string {
		return `{"score":0.8,"verdict":"approve","summary":"ok","findings":[],"prior_findings":` + priorFindings + `}`
	}
	cases := []struct {
		name          string
		priorFindings string
		ids           []string
		wantErr       string
	}{
		{
			name:          "empty object leaves every id unclassified",
			priorFindings: `{}`,
			ids:           []string{"a", "b"},
			wantErr:       "was not classified",
		},
		{
			name:          "one id missing from all buckets",
			priorFindings: `{"resolved":["a"],"unresolved":[],"regressed":[]}`,
			ids:           []string{"a", "b"},
			wantErr:       `"b" was not classified`,
		},
		{
			name:          "id classified in two buckets",
			priorFindings: `{"resolved":["a"],"unresolved":["a"],"regressed":[]}`,
			ids:           []string{"a"},
			wantErr:       "classified in both",
		},
		{
			name:          "unknown id not among the given findings",
			priorFindings: `{"resolved":["a","z"],"unresolved":[],"regressed":[]}`,
			ids:           []string{"a"},
			wantErr:       `"z" is not among`,
		},
		{
			name:          "complete and exact classification passes",
			priorFindings: `{"resolved":["a"],"unresolved":["b"],"regressed":[]}`,
			ids:           []string{"a", "b"},
			wantErr:       "",
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			_, err := ParseWithPriorFindings([]byte(doc(tc.priorFindings)), tc.ids)
			if tc.wantErr == "" {
				if err != nil {
					t.Fatalf("ParseWithPriorFindings: %v, want no error", err)
				}
				return
			}
			if err == nil || !strings.Contains(err.Error(), tc.wantErr) {
				t.Errorf("ParseWithPriorFindings error = %v, want containing %q", err, tc.wantErr)
			}
		})
	}
}

// TestParseNormalizesNilPriorFindingsArrays confirms a backend that
// populates only some buckets still gets all three back as arrays, never
// null, so a machine consumer iterating them never has to nil-check.
func TestParseNormalizesNilPriorFindingsArrays(t *testing.T) {
	doc := `{"score":0.8,"verdict":"approve","summary":"ok","findings":[],` +
		`"prior_findings":{"resolved":["a"]}}`
	r, err := Parse([]byte(doc))
	if err != nil {
		t.Fatalf("Parse: %v", err)
	}
	if r.PriorFindings.Unresolved == nil || r.PriorFindings.Regressed == nil {
		t.Errorf("PriorFindings = %+v, want non-nil Unresolved and Regressed", r.PriorFindings)
	}
	data, err := json.Marshal(r)
	if err != nil {
		t.Fatalf("Marshal: %v", err)
	}
	if strings.Contains(string(data), "null") {
		t.Errorf("marshaled output contains null: %s", data)
	}
}
