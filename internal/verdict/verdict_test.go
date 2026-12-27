package verdict

import (
	"encoding/json"
	"os"
	"path/filepath"
	"reflect"
	"slices"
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

// TestParseFillsAMissingMinorTitle covers a complete verdict whose only defect
// is a minor or info finding with no title (gt-ppcl1g: score 0.85, approve,
// two minors, the second untitled): it parses, takes the detail's first line
// cut to 80 runes as the title, and derives the id from that title.
func TestParseFillsAMissingMinorTitle(t *testing.T) {
	t.Parallel()

	// "é" is two bytes: a byte-based cut would not yield 80 of them.
	long := strings.Repeat("é", 90)

	cases := []struct {
		name, severity, detail, want string
	}{
		{"second minor", "minor", "Rename the local variable\nand update its callers.", "Rename the local variable"},
		{"first line cut to 80 runes", "minor", long + "\nand more", strings.Repeat("é", 80)},
		{"info finding", "info", "Mention the new flag.", "Mention the new flag."},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			detail, err := json.Marshal(tc.detail)
			if err != nil {
				t.Fatalf("marshal detail: %v", err)
			}
			doc := `{"score":0.85,"verdict":"approve","summary":"Solid.","findings":[` +
				`{"severity":"minor","path":"a.go","title":"Unclear name","detail":"Rename x."},` +
				`{"severity":"` + tc.severity + `","path":"b.go","detail":` + string(detail) + `}]}`
			r, err := Parse([]byte(doc))
			if err != nil {
				t.Fatalf("Parse: %v", err)
			}
			if got := r.Findings[1]; got.Title != tc.want || got.ID != findingID("b.go", tc.want) {
				t.Errorf("finding = {title %q, id %q}, want title %q with its derived id", got.Title, got.ID, tc.want)
			}
		})
	}
}

// TestParseFillsAMissingPath covers om-izhk: a sixth finding with no, empty or
// blank path gets noFilePath at any severity, and a written path is kept.
func TestParseFillsAMissingPath(t *testing.T) {
	t.Parallel()
	for _, tc := range [][3]string{
		{"major", "", noFilePath}, {"critical", `"path":"",`, noFilePath},
		{"minor", `"path":"  ",`, noFilePath}, {"info", `"path":"",`, noFilePath},
		{"major", `"path":"b.go",`, "b.go"},
	} {
		doc := `{"score":0.72,"verdict":"approve","summary":"s","findings":[` + strings.Repeat(`{"severity":"minor","path":"a.go","title":"t","detail":"d"},`, 5) +
			`{"severity":"` + tc[0] + `",` + tc[1] + `"title":"Name the bead","detail":"d"}]}`
		r, err := Parse([]byte(doc))
		if err != nil {
			t.Fatalf("%s %q: Parse: %v", tc[0], tc[2], err)
		}
		if got := r.Findings[5]; got.Path != tc[2] || got.ID != findingID(tc[2], "Name the bead") || r.Findings[0].Path != "a.go" || r.Score != 0.72 {
			t.Errorf("%s: sixth = {path %q, id %q}, first path %q, score %v", tc[0], got.Path, got.ID, r.Findings[0].Path, r.Score)
		}
	}
}

// TestValidateRefusesAHandBuiltEmptyPath: Validate still refuses a hand-built empty path (om-izhk).
func TestValidateRefusesAHandBuiltEmptyPath(t *testing.T) {
	t.Parallel()
	r := Result{Score: 0.5, Verdict: Approve, Summary: "s", Findings: []Finding{{Severity: SeverityMinor, Title: "t", Detail: "d"}}}
	if err := r.Validate(); err == nil || !strings.Contains(err.Error(), "path") {
		t.Errorf("Validate() = %v, want a path error", err)
	}
}

// TestParseFindingsOmitted covers om-ujoq: Parse must tell a reply that
// omitted the "findings" member (or wrote it null) from one that wrote an
// explicit empty array, because only the array is the reviewer stating there
// is nothing to report.
func TestParseFindingsOmitted(t *testing.T) {
	t.Parallel()

	cases := []struct {
		name string
		doc  string
		want bool
	}{
		{"absent findings key", `{"score":0.5,"verdict":"approve","summary":"s"}`, true},
		{"null findings key", `{"score":0.5,"verdict":"approve","summary":"s","findings":null}`, true},
		{"explicit empty array", `{"score":0.5,"verdict":"approve","summary":"s","findings":[]}`, false},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			r, err := Parse([]byte(tc.doc))
			if err != nil {
				t.Fatalf("Parse: %v", err)
			}
			if r.FindingsOmitted != tc.want {
				t.Errorf("FindingsOmitted = %v, want %v", r.FindingsOmitted, tc.want)
			}
		})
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
		{"major finding with no path and no title", doc(0.5, "approve", "s", finding("major", "", "", "d", 1)), "title"},
		{"major finding with no title", doc(0.5, "approve", "s", finding("major", "a.go", "", "d", 1)), "title"},
		{"critical finding with no title", doc(0.5, "approve", "s", finding("critical", "a.go", "", "d", 1)), "title"},
		{"minor finding with no title or detail", doc(0.5, "approve", "s", finding("minor", "a.go", "", "", 1)), "title"},
		{"minor finding whose detail starts with a blank line", doc(0.5, "approve", "s", finding("minor", "a.go", "", "  \nand more", 1)), "title"},
		{"missing finding detail", doc(0.5, "approve", "s", finding("major", "a.go", "t", "", 1)), "detail"},
		{"negative finding line", doc(0.5, "approve", "s", finding("major", "a.go", "t", "d", -1)), "line"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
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

// TestDeriveFollowup pins the follow-up rule: only minor and info findings,
// or none, approve a follow-up fix below the bar. Every other severity — and
// one om does not know — leaves the decision to Derive, tested on both sides
// of the threshold so a row cannot pass by ignoring the score.
func TestDeriveFollowup(t *testing.T) {
	const below, above = 0.10, 0.80
	cases := []struct {
		name      string
		score     float64
		threshold float64
		findings  []Finding
		want      Decision
	}{
		{"no findings below the threshold", below, DefaultThreshold, nil, Approve},
		{"one minor below the threshold", below, DefaultThreshold,
			[]Finding{{Severity: SeverityMinor}}, Approve},
		{"minor and info below the threshold", below, DefaultThreshold,
			[]Finding{{Severity: SeverityMinor}, {Severity: SeverityInfo}}, Approve},
		{"critical below the threshold", below, DefaultThreshold,
			[]Finding{{Severity: SeverityCritical}}, RequestChanges},
		{"critical above the threshold", above, DefaultThreshold,
			[]Finding{{Severity: SeverityCritical}}, Approve},
		{"major below the threshold", below, DefaultThreshold,
			[]Finding{{Severity: SeverityMajor}}, RequestChanges},
		{"major above the threshold", above, DefaultThreshold,
			[]Finding{{Severity: SeverityMajor}}, Approve},
		{"minor beside a major below the threshold", below, DefaultThreshold,
			[]Finding{{Severity: SeverityMinor}, {Severity: SeverityMajor}}, RequestChanges},
		{"unknown severity below the threshold", below, DefaultThreshold,
			[]Finding{{Severity: Severity("catastrophic")}}, RequestChanges},
		{"unknown severity above the threshold", above, DefaultThreshold,
			[]Finding{{Severity: Severity("catastrophic")}}, Approve},
		{"empty severity below the threshold", below, DefaultThreshold,
			[]Finding{{Severity: Severity("")}}, RequestChanges},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if got := DeriveFollowup(tc.score, tc.threshold, tc.findings); got != tc.want {
				t.Errorf("DeriveFollowup(%v, %v, %v) = %q, want %q",
					tc.score, tc.threshold, tc.findings, got, tc.want)
			}
		})
	}
}

// TestDeriveReworkRound pins the rework-round decision: a round given prior
// findings approves when no major or critical finding is open, whatever the
// score, and requests changes when one is, on either side of the threshold.
func TestDeriveReworkRound(t *testing.T) {
	t.Parallel()
	const below, above = 0.10, 0.80
	minor := Finding{Severity: SeverityMinor}
	info := Finding{Severity: SeverityInfo}
	major := Finding{Severity: SeverityMajor}
	priorMajor := PriorFinding{ID: "p1", Severity: SeverityMajor}
	priorMinor := PriorFinding{ID: "p2", Severity: SeverityMinor}
	cases := []struct {
		name     string
		score    float64
		findings []Finding
		prior    []PriorFinding
		class    *PriorFindingsSummary
		omitted  bool
		want     Decision
	}{
		{"only minor findings below the threshold", below, []Finding{minor}, []PriorFinding{priorMinor}, &PriorFindingsSummary{Unresolved: []string{"p2"}}, false, Approve},
		{"one major at or above the threshold", above, []Finding{major}, []PriorFinding{priorMinor}, &PriorFindingsSummary{Unresolved: []string{"p2"}}, false, RequestChanges},
		{"one critical below the threshold", below, []Finding{{Severity: SeverityCritical}}, nil, nil, false, RequestChanges},
		{"prior major unresolved and absent from findings", above, nil, []PriorFinding{priorMajor}, &PriorFindingsSummary{Unresolved: []string{"p1"}}, false, RequestChanges},
		{"prior major regressed and absent from findings", above, nil, []PriorFinding{priorMajor}, &PriorFindingsSummary{Regressed: []string{"p1"}}, false, RequestChanges},
		{"prior major resolved and absent from findings", below, []Finding{minor}, []PriorFinding{priorMajor}, &PriorFindingsSummary{Resolved: []string{"p1"}}, false, Approve},
		{"prior major with no classification", above, nil, []PriorFinding{priorMajor}, nil, false, RequestChanges},
		{"prior major accepted, info findings only, approves at any score", above, []Finding{info}, []PriorFinding{priorMajor}, &PriorFindingsSummary{Accepted: []AcceptedFinding{{ID: "p1", Quote: acceptedQuote}}}, false, Approve},
		{"prior major accepted but a major finding is open", above, []Finding{major}, []PriorFinding{priorMajor}, &PriorFindingsSummary{Accepted: []AcceptedFinding{{ID: "p1", Quote: acceptedQuote}}}, false, RequestChanges},
		{"same prior major in unresolved, info findings only, requests changes", above, []Finding{info}, []PriorFinding{priorMajor}, &PriorFindingsSummary{Unresolved: []string{"p1"}}, false, RequestChanges},
		{"unknown severity counts as open", below, []Finding{{Severity: Severity("catastrophic")}}, nil, nil, false, RequestChanges},
		{"omitted findings below the threshold follows the score", below, nil, []PriorFinding{priorMinor}, &PriorFindingsSummary{Unresolved: []string{"p2"}}, true, RequestChanges},
		{"omitted findings above the threshold follows the score", above, nil, []PriorFinding{priorMajor}, &PriorFindingsSummary{Unresolved: []string{"p1"}}, true, Approve},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			r := &Result{Score: tc.score, Findings: tc.findings, PriorFindings: tc.class, FindingsOmitted: tc.omitted}
			if got := r.DeriveReworkRound(DefaultThreshold, tc.prior); got != tc.want {
				t.Errorf("DeriveReworkRound = %q, want %q", got, tc.want)
			}
		})
	}
}

func TestDefaultThreshold(t *testing.T) {
	if DefaultThreshold != 0.60 {
		t.Errorf("DefaultThreshold = %v, want 0.60", DefaultThreshold)
	}
}

// TestSeverityWeight pins the weights by the bar they are set against, not by
// their numbers: the score a finding costs is what makes "a major blocks a
// landing" true of the score, so the relations below are the contract.
func TestSeverityWeight(t *testing.T) {
	ordered := []Severity{SeverityCritical, SeverityMajor, SeverityMinor, SeverityInfo}
	for i := 1; i < len(ordered); i++ {
		if SeverityWeight(ordered[i-1]) <= SeverityWeight(ordered[i]) {
			t.Errorf("SeverityWeight(%q) = %v is not greater than SeverityWeight(%q) = %v",
				ordered[i-1], SeverityWeight(ordered[i-1]), ordered[i], SeverityWeight(ordered[i]))
		}
	}
	if got := SeverityWeight(SeverityInfo); got != 0 {
		t.Errorf("SeverityWeight(info) = %v, want 0: an info costs nothing", got)
	}
	if clean := 1 - SeverityWeight(SeverityCritical); clean >= DefaultThreshold {
		t.Errorf("a clean change carrying one critical scores %v, at or above the %v bar", clean, DefaultThreshold)
	}
	if clean := 1 - SeverityWeight(SeverityMajor); clean >= DefaultThreshold {
		t.Errorf("a clean change carrying one major scores %v, at or above the %v bar", clean, DefaultThreshold)
	}
	if clean := 1 - SeverityWeight(SeverityMinor); clean < DefaultThreshold {
		t.Errorf("a clean change carrying one minor scores %v, under the %v bar", clean, DefaultThreshold)
	}
}

// TestCredited pins what om gives back when it withdraws a finding, and the
// ceiling that keeps the credit from carrying a real finding over the bar
// (om-uen).
func TestCredited(t *testing.T) {
	major := Finding{Severity: SeverityMajor, Path: "a.go", Title: "t", Detail: "d"}
	minor := Finding{Severity: SeverityMinor, Path: "b.go", Title: "t", Detail: "d"}
	critical := Finding{Severity: SeverityCritical, Path: "c.go", Title: "t", Detail: "d"}

	cases := []struct {
		name      string
		score     float64
		withdrawn []Severity
		open      []Finding
		want      float64
	}{
		{
			name:  "nothing withdrawn leaves the reviewer's score exactly as it was",
			score: 0.45,
			open:  []Finding{major},
			want:  0.45,
		},
		{
			name:      "one false major and nothing else reaches a clean score",
			score:     0.45,
			withdrawn: []Severity{SeverityMajor},
			want:      0.95,
		},
		{
			name:      "the credit stops at a clean review",
			score:     0.80,
			withdrawn: []Severity{SeverityMajor},
			want:      1.0,
		},
		{
			name:      "a real major still open holds the score under the bar",
			score:     0.30,
			withdrawn: []Severity{SeverityMajor},
			open:      []Finding{major},
			want:      0.5,
		},
		{
			name:      "a critical still open floors the score",
			score:     0.10,
			withdrawn: []Severity{SeverityMajor},
			open:      []Finding{critical},
			want:      0,
		},
		{
			name:      "a minor still open caps the credit at what one minor leaves",
			score:     0.55,
			withdrawn: []Severity{SeverityMajor},
			open:      []Finding{minor},
			want:      0.85,
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got := Credited(tc.score, tc.withdrawn, tc.open)
			if got < tc.want-1e-9 || got > tc.want+1e-9 {
				t.Errorf("Credited(%v, %v, %v) = %v, want %v", tc.score, tc.withdrawn, tc.open, got, tc.want)
			}
		})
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
// a classification the response carries passes through unchanged when it
// completely covers the given ids, and a response missing the member
// entirely yields a verdict whose classification om filled.
func TestParseWithPriorFindings(t *testing.T) {
	withPrior := `{"score":0.8,"verdict":"approve","summary":"ok","findings":[],` +
		`"prior_findings":{"resolved":["a"],"unresolved":[],"regressed":[]}}`
	withoutPrior := `{"score":0.8,"verdict":"approve","summary":"ok","findings":[]}`

	r, err := ParseWithPriorFindings([]byte(withPrior), []string{"a"})
	if err != nil {
		t.Fatalf("ParseWithPriorFindings: %v", err)
	}
	if r.PriorFindings == nil || len(r.PriorFindings.Resolved) != 1 {
		t.Errorf("PriorFindings = %+v, want one resolved", r.PriorFindings)
	}
	if r.PriorFindingsOmitted {
		t.Error("PriorFindingsOmitted = true for a classification the reviewer wrote")
	}
	if len(r.UnknownPriorRefs) != 0 {
		t.Errorf("UnknownPriorRefs = %v, want none for a classification of only the given ids", r.UnknownPriorRefs)
	}

	// Plain Parse never requires the field.
	if _, err := Parse([]byte(withoutPrior)); err != nil {
		t.Errorf("Parse without prior_findings: %v, want no error", err)
	}
}

// TestParseWithPriorFindingsOmitted covers om-sv4: a rework round whose
// verdict carries no prior_findings member keeps its verdict, with the
// classification filled from the ids om gave — all unresolved, never
// resolved — and the fill recorded so the caller can report it. Failing the
// run instead left the landing worker with no verdict at all on a green
// tree; reading the omission as anything but unresolved would let an id om
// was told nothing about read as fixed.
func TestParseWithPriorFindingsOmitted(t *testing.T) {
	doc := `{"score":0.8,"verdict":"approve","summary":"ok","findings":[]}`
	r, err := ParseWithPriorFindings([]byte(doc), []string{"a", "b"})
	if err != nil {
		t.Fatalf("ParseWithPriorFindings without the field: %v, want a verdict", err)
	}
	if !r.PriorFindingsOmitted {
		t.Error("PriorFindingsOmitted = false, want true")
	}
	if r.PriorFindings == nil {
		t.Fatal("PriorFindings = nil, want the classification om filled")
	}
	if want := []string{"a", "b"}; !slices.Equal(r.PriorFindings.Unresolved, want) {
		t.Errorf("Unresolved = %v, want every given id %v", r.PriorFindings.Unresolved, want)
	}
	if len(r.PriorFindings.Resolved) != 0 || len(r.PriorFindings.Regressed) != 0 {
		t.Errorf("PriorFindings = %+v, want nothing resolved or regressed", r.PriorFindings)
	}
	// The fill is recorded in the verdict document itself.
	data, err := json.Marshal(r)
	if err != nil {
		t.Fatalf("Marshal: %v", err)
	}
	for _, want := range []string{
		`"prior_findings":{"resolved":[],"unresolved":["a","b"],"regressed":[]}`,
		`"prior_findings_omitted":true`,
		`"prior_findings_filled":["a","b"]`,
	} {
		if !strings.Contains(string(data), want) {
			t.Errorf("marshaled verdict = %s, want %s", data, want)
		}
	}

	// Round 1 — no ids given — has nothing to fill and nothing to flag.
	r, err = ParseWithPriorFindings([]byte(doc), nil)
	if err != nil {
		t.Fatalf("ParseWithPriorFindings with no ids: %v", err)
	}
	if r.PriorFindings != nil || r.PriorFindingsOmitted {
		t.Errorf("round 1 result = %+v, want no classification and no fill flagged", r)
	}
}

// TestParseWithPriorFindingsWritesDiagnostics covers om-sn1y: the document
// records filled and unknown ids, overwriting any the reviewer wrote.
func TestParseWithPriorFindingsWritesDiagnostics(t *testing.T) {
	t.Parallel()
	doc := `{"score":0.8,"verdict":"approve","summary":"ok","findings":[],` +
		`"prior_findings":{"resolved":["a","z"],"unresolved":[],"regressed":[]}}`
	r, err := ParseWithPriorFindings([]byte(doc), []string{"a", "b"})
	if err != nil {
		t.Fatalf("ParseWithPriorFindings: %v", err)
	}
	data, err := json.Marshal(r)
	if err != nil {
		t.Fatalf("Marshal: %v", err)
	}
	for _, want := range []string{`"prior_findings_filled":["b"]`, `"prior_findings_unknown":["z"]`} {
		if !strings.Contains(string(data), want) {
			t.Errorf("marshaled verdict = %s, want %s", data, want)
		}
	}
	// A complete classification writes none of the three, reviewer members included.
	forged := `"prior_findings_omitted":true,"prior_findings_filled":["a"],"prior_findings_unknown":["z"]`
	complete := `{"score":0.8,"verdict":"approve","summary":"ok","findings":[],` +
		`"prior_findings":{"resolved":["a"],"unresolved":[],"regressed":[]},` + forged + `}`
	r, err = ParseWithPriorFindings([]byte(complete), []string{"a"})
	if err != nil {
		t.Fatalf("ParseWithPriorFindings with reviewer diagnostics: %v", err)
	}
	data, err = json.Marshal(r)
	if err != nil {
		t.Fatalf("Marshal: %v", err)
	}
	for _, member := range []string{"prior_findings_omitted", "prior_findings_filled", "prior_findings_unknown"} {
		if strings.Contains(string(data), member) {
			t.Errorf("marshaled verdict = %s, want no %s", data, member)
		}
	}
	r, err = Parse([]byte(`{"score":0.8,"verdict":"approve","summary":"ok","findings":[],` + forged + `}`))
	if err != nil {
		t.Fatalf("Parse with reviewer diagnostics: %v", err)
	}
	if r.PriorFindingsOmitted || r.PriorFindingsFilled != nil || r.UnknownPriorRefs != nil {
		t.Errorf("round 1 kept reviewer diagnostics: %+v", r)
	}
}

// TestParseWithPriorFindingsReviewerWrongType covers om-sn1y: a reviewer's
// prior-finding member of any JSON type is ignored, so the parse matches the
// one without it and the document carries only om's values.
func TestParseWithPriorFindingsReviewerWrongType(t *testing.T) {
	t.Parallel()
	const head = `{"score":0.8,"verdict":"approve","summary":"ok","findings":[{"severity":"minor","path":"a.go","title":"t","detail":"d"}],`
	const tail = `"prior_findings":{"resolved":["a"],"unresolved":[],"regressed":[]}}`
	want, err := ParseWithPriorFindings([]byte(head+tail), []string{"a"})
	if err != nil {
		t.Fatalf("ParseWithPriorFindings: %v", err)
	}
	wantJSON, err := json.Marshal(want)
	if err != nil {
		t.Fatalf("Marshal: %v", err)
	}
	for _, name := range []string{"prior_findings_omitted", "prior_findings_filled", "prior_findings_unknown"} {
		for _, value := range []string{`"none"`, `7`, `{"a":1}`} {
			t.Run(name+"="+value, func(t *testing.T) {
				t.Parallel()
				got, err := ParseWithPriorFindings([]byte(head+`"`+name+`":`+value+`,`+tail), []string{"a"})
				if err != nil {
					t.Fatalf("ParseWithPriorFindings with %s: %v", name, err)
				}
				if got.Score != want.Score || got.Verdict != want.Verdict || !reflect.DeepEqual(got.Findings, want.Findings) {
					t.Errorf("score, verdict or findings changed: got %v %v %+v, want %v %v %+v",
						got.Score, got.Verdict, got.Findings, want.Score, want.Verdict, want.Findings)
				}
				if !slices.Equal(got.ReviewerSupplied, []string{name}) {
					t.Errorf("ReviewerSupplied = %v, want [%s]", got.ReviewerSupplied, name)
				}
				gotJSON, err := json.Marshal(got)
				if err != nil {
					t.Fatalf("Marshal: %v", err)
				}
				if string(gotJSON) != string(wantJSON) {
					t.Errorf("marshaled verdict = %s, want %s", gotJSON, wantJSON)
				}
			})
		}
	}
}

// TestParseWithPriorFindingsCompleteness covers the classification
// completeness check (om-59p, om-1iqn): an id the classification leaves out
// is filled unresolved and reported, never resolved by omission, and an id
// in two buckets fails the run. An id outside the given set is not a
// completeness failure — see TestParseWithPriorFindingsUnknownRef.
func TestParseWithPriorFindingsCompleteness(t *testing.T) {
	t.Parallel()
	doc := func(priorFindings string) string {
		return `{"score":0.8,"verdict":"approve","summary":"ok","findings":[],"prior_findings":` + priorFindings + `}`
	}
	cases := []struct {
		name           string
		priorFindings  string
		ids            []string
		wantErr        string
		wantResolved   []string
		wantUnresolved []string
		wantFilled     []string
	}{
		{
			name:           "empty object fills every id unresolved in priorIDs order",
			priorFindings:  `{}`,
			ids:            []string{"a", "b"},
			wantUnresolved: []string{"a", "b"},
			wantFilled:     []string{"a", "b"},
		},
		{
			name:           "one id missing from all buckets is filled unresolved",
			priorFindings:  `{"resolved":["a"],"unresolved":[],"regressed":[]}`,
			ids:            []string{"a", "b"},
			wantResolved:   []string{"a"},
			wantUnresolved: []string{"b"},
			wantFilled:     []string{"b"},
		},
		{
			name:          "id classified in two buckets",
			priorFindings: `{"resolved":["a"],"unresolved":["a"],"regressed":[]}`,
			ids:           []string{"a"},
			wantErr:       "classified in both",
		},
		{
			name:           "complete and exact classification passes with nothing filled",
			priorFindings:  `{"resolved":["a"],"unresolved":["b"],"regressed":[]}`,
			ids:            []string{"a", "b"},
			wantResolved:   []string{"a"},
			wantUnresolved: []string{"b"},
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			r, err := ParseWithPriorFindings([]byte(doc(tc.priorFindings)), tc.ids)
			if tc.wantErr != "" {
				if err == nil || !strings.Contains(err.Error(), tc.wantErr) {
					t.Errorf("ParseWithPriorFindings error = %v, want containing %q", err, tc.wantErr)
				}
				return
			}
			if err != nil {
				t.Fatalf("ParseWithPriorFindings: %v, want no error", err)
			}
			if !slices.Equal(r.PriorFindings.Resolved, tc.wantResolved) {
				t.Errorf("Resolved = %v, want %v", r.PriorFindings.Resolved, tc.wantResolved)
			}
			if !slices.Equal(r.PriorFindings.Unresolved, tc.wantUnresolved) {
				t.Errorf("Unresolved = %v, want %v", r.PriorFindings.Unresolved, tc.wantUnresolved)
			}
			// nil and empty compare equal under slices.Equal, so nil is checked too.
			if got := r.PriorFindingsFilled; !slices.Equal(got, tc.wantFilled) || (got == nil) != (tc.wantFilled == nil) {
				t.Errorf("PriorFindingsFilled = %v, want %v", got, tc.wantFilled)
			}
		})
	}
}

// TestParseWithPriorFindingsUnknownRef covers om-j82: a verdict that
// classifies an id it was not given is a loose reference, not a broken
// contract. The run still yields a verdict, the unknown id is recorded on
// the result, and the emitted classification holds only the ids om was
// given, so a resubmit reading prior_findings never sees one that was not
// in its input.
func TestParseWithPriorFindingsUnknownRef(t *testing.T) {
	doc := `{"score":0.8,"verdict":"approve","summary":"ok","findings":[],` +
		`"prior_findings":{"resolved":["a","z"],"unresolved":[],"regressed":[]}}`
	r, err := ParseWithPriorFindings([]byte(doc), []string{"a"})
	if err != nil {
		t.Fatalf("ParseWithPriorFindings with an unknown id: %v, want a verdict", err)
	}
	if want := []string{"z"}; !slices.Equal(r.UnknownPriorRefs, want) {
		t.Errorf("UnknownPriorRefs = %v, want %v", r.UnknownPriorRefs, want)
	}
	if want := []string{"a"}; !slices.Equal(r.PriorFindings.Resolved, want) {
		t.Errorf("Resolved = %v, want %v: the unknown id must be dropped from the bucket", r.PriorFindings.Resolved, want)
	}

	// The same unknown id in two buckets is one reference: it is recorded
	// once, and it is not a double-classification of an id om was given.
	dup := `{"score":0.8,"verdict":"approve","summary":"ok","findings":[],` +
		`"prior_findings":{"resolved":["a","z"],"unresolved":["z"],"regressed":[]}}`
	r, err = ParseWithPriorFindings([]byte(dup), []string{"a"})
	if err != nil {
		t.Fatalf("ParseWithPriorFindings with the unknown id in two buckets: %v, want a verdict", err)
	}
	if want := []string{"z"}; !slices.Equal(r.UnknownPriorRefs, want) {
		t.Errorf("UnknownPriorRefs = %v, want %v (recorded once)", r.UnknownPriorRefs, want)
	}
}

// TestReclassifyPriorFindings: the classification fields are replaced and no
// other field changes; a refusal leaves the result as it was.
func TestReclassifyPriorFindings(t *testing.T) {
	t.Parallel()
	base := func() *Result {
		return &Result{
			Score: 0.75, Verdict: Approve, Summary: "ok", Bead: "om-3w89",
			Findings:      []Finding{{ID: "old", Severity: SeverityMinor, Path: "a.go", Line: 4, Title: "t", Detail: "d", Class: ClassDesign}},
			PriorFindings: &PriorFindingsSummary{Resolved: []string{"old"}, Unresolved: []string{}, Regressed: []string{}},
			LineRepairs:   &LineRepairs{Located: 1}, UnknownPriorRefs: []string{"oldunknown"},
			PriorFindingsOmitted: true, PriorFindingsFilled: []string{"oldfilled"},
			ReviewerSupplied: []string{"prior_findings_filled"}, FindingsOmitted: true,
		}
	}
	cases := []struct {
		name        string
		answer      string
		ids         []string
		wantErr     bool
		wantPrior   *PriorFindingsSummary
		wantFilled  []string
		wantUnknown []string
	}{
		{"every id resolved", `{"prior_findings":{"resolved":["a","b"],"unresolved":[],"regressed":[]}}`, []string{"a", "b"}, false, &PriorFindingsSummary{Resolved: []string{"a", "b"}, Unresolved: []string{}, Regressed: []string{}}, nil, nil},
		{"an id left out becomes unresolved and filled", `{"prior_findings":{"resolved":["a"]}}`, []string{"a", "b"}, false, &PriorFindingsSummary{Resolved: []string{"a"}, Unresolved: []string{"b"}, Regressed: []string{}}, []string{"b"}, nil},
		{"an unknown id is recorded and dropped from its bucket", `{"prior_findings":{"resolved":["a","z"],"unresolved":[],"regressed":[]}}`, []string{"a"}, false, &PriorFindingsSummary{Resolved: []string{"a"}, Unresolved: []string{}, Regressed: []string{}}, nil, []string{"z"}},
		{"an answer carrying a score and a finding changes neither", `{"score":0.1,"verdict":"request_changes","summary":"other","findings":[{"severity":"major","path":"b.go","title":"new","detail":"x"}],"prior_findings":{"resolved":["a"],"unresolved":[],"regressed":[]}}`, []string{"a"}, false, &PriorFindingsSummary{Resolved: []string{"a"}, Unresolved: []string{}, Regressed: []string{}}, nil, nil},
		{"not JSON", `not json`, []string{"a"}, true, nil, nil, nil},
		{"no prior_findings member", `{"score":0.8}`, []string{"a"}, true, nil, nil, nil},
		{"null prior_findings", `{"prior_findings":null}`, []string{"a"}, true, nil, nil, nil},
		{"malformed prior_findings", `{"prior_findings":"nope"}`, []string{"a"}, true, nil, nil, nil},
		{"nothing classified", `{"prior_findings":{"resolved":["z"],"unresolved":[],"regressed":[]}}`, []string{"a"}, true, nil, nil, nil},
		{"id classified twice", `{"prior_findings":{"resolved":["a"],"unresolved":["a"]}}`, []string{"a"}, true, nil, nil, nil},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			r := base()
			err := r.ReclassifyPriorFindings(tc.answer, tc.ids)
			want := *base()
			if tc.wantErr {
				if err == nil {
					t.Fatal("ReclassifyPriorFindings = nil error, want refusal")
				}
				if !reflect.DeepEqual(*r, want) {
					t.Errorf("result changed on error: got %+v, want %+v", *r, want)
				}
				return
			}
			if err != nil {
				t.Fatalf("ReclassifyPriorFindings: %v", err)
			}
			want.PriorFindings, want.PriorFindingsOmitted, want.PriorFindingsFilled, want.UnknownPriorRefs =
				tc.wantPrior, false, tc.wantFilled, tc.wantUnknown
			if !reflect.DeepEqual(*r, want) {
				t.Errorf("result = %+v, want %+v", *r, want)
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

// TestParseReadsLineNotAnInteger covers om-3mn from the schema's side: a
// reviewer that writes a location in "line" that is not an integer must not
// fail the whole review. The shapes below are the ones in the saved failure
// (~/gt/docs/evidence/om-malformed-verdict-20261008.txt): a symbolic
// location naming a function, a shell expression, a stage; a quoted number;
// a float; and the JSON null. Only a quoted number is read as a line —
// everything else is read as no line, keeps the reviewer's text in the
// detail as a location note, and is counted on Result.LineRepairs so the
// backend can report what it read.
func TestParseReadsLineNotAnInteger(t *testing.T) {
	cases := []struct {
		name     string
		line     string // the "line" member, exactly as the reviewer wrote it
		wantLine int
		wantNote string // the location note owed to the detail, "" for none
		repairs  LineRepairs
	}{
		{name: "integer", line: `42`, wantLine: 42},
		{name: "quoted number", line: `"1"`, wantLine: 1, repairs: LineRepairs{Quoted: 1}},
		{name: "absent", line: ``, wantLine: 0},
		{
			name: "function", line: `"granted()"`,
			wantNote: "(location: granted())", repairs: LineRepairs{Located: 1},
		},
		{
			name: "shell expression", line: `"Preflight: sudo -v && SUDO_OK=yes"`,
			wantNote: "(location: Preflight: sudo -v && SUDO_OK=yes)", repairs: LineRepairs{Located: 1},
		},
		{name: "float", line: `1.5`, wantNote: "(location: 1.5)", repairs: LineRepairs{Located: 1}},
		// An empty string says there is no line here, which is what om
		// reads it as: nothing to keep, and no note with no text in it.
		{name: "empty string", line: `""`, wantLine: 0},
		{name: "null", line: `null`, wantNote: "(location: null)", repairs: LineRepairs{Located: 1}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			line := ""
			if tc.line != "" {
				line = `"line":` + tc.line + `,`
			}
			doc := `{"score":0.8,"verdict":"approve","summary":"s","findings":[` +
				`{"severity":"minor","path":"ops/keys.sh",` + line + `"title":"t","detail":"d"}]}`
			r, err := Parse([]byte(doc))
			if err != nil {
				t.Fatalf("Parse(line %s): %v — a finding whose line is not an integer must be read, not rejected", tc.line, err)
			}
			f := r.Findings[0]
			if f.Line != tc.wantLine {
				t.Errorf("Line = %d, want %d", f.Line, tc.wantLine)
			}
			wantDetail := "d"
			if tc.wantNote != "" {
				wantDetail = "d " + tc.wantNote
			}
			if f.Detail != wantDetail {
				t.Errorf("Detail = %q, want %q", f.Detail, wantDetail)
			}
			got := LineRepairs{}
			if r.LineRepairs != nil {
				got = *r.LineRepairs
			}
			if got != tc.repairs {
				t.Errorf("LineRepairs = %+v, want %+v", got, tc.repairs)
			}
			// The repair is not part of the document: it must not reach
			// om's own output, and neither must a line read as 0.
			data, merr := json.Marshal(r)
			if merr != nil {
				t.Fatalf("Marshal: %v", merr)
			}
			if strings.Contains(string(data), "Location") || strings.Contains(string(data), `"line":0`) {
				t.Errorf("output carries the repair: %s", data)
			}
		})
	}
}

// TestParseLineToleranceLoosensNothingElse: reading a non-integer line is
// the one loosening om-3mn asks for, and it is confined to that member. A
// verdict that is malformed in any other way still fails — including when
// the same document also carries a symbolic line, since the two readers do
// not interact — and a negative line is still not a line.
func TestParseLineToleranceLoosensNothingElse(t *testing.T) {
	doc := func(severity, score, decision, detail string) string {
		return `{"score":` + score + `,"verdict":"` + decision + `","summary":"s","findings":[` +
			`{"severity":"` + severity + `","path":"a.go","line":"granted()","title":"t","detail":"` + detail + `"}]}`
	}
	cases := []struct {
		name    string
		input   string
		wantErr string
	}{
		{"invalid severity", doc("catastrophic", "0.9", "approve", "d"), "severity"},
		{"score above one", doc("minor", "1.5", "approve", "d"), "score"},
		{"invalid verdict", doc("minor", "0.9", "maybe", "d"), "verdict"},
		{
			// The note is the reviewer's own text, and must never stand in
			// for the detail the schema requires.
			"missing detail", doc("minor", "0.9", "approve", ""), "detail",
		},
		{
			"negative line",
			`{"score":0.9,"verdict":"approve","summary":"s","findings":[` +
				`{"severity":"minor","path":"a.go","line":-1,"title":"t","detail":"d"}]}`,
			"line",
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			_, err := Parse([]byte(tc.input))
			if err == nil {
				t.Fatalf("Parse(%s) succeeded, want an error mentioning %q", tc.input, tc.wantErr)
			}
			if !strings.Contains(err.Error(), tc.wantErr) {
				t.Errorf("error %q does not mention %q", err.Error(), tc.wantErr)
			}
		})
	}
}

// TestPriorFindingReadsLineNotAnInteger: om-3mn names both Line fields, and
// the second one is a --prior-findings entry. A file carried over from an
// earlier review whose line is a symbol must still read, or the resubmit it
// is for fails before the review starts. A prior finding has no detail to
// keep the text in, so here the line is simply absent.
func TestPriorFindingReadsLineNotAnInteger(t *testing.T) {
	data := `[
		{"id":"aaaaaaaaaaaa","severity":"major","path":"a.go","line":"granted()","title":"t"},
		{"id":"bbbbbbbbbbbb","severity":"major","path":"b.go","line":"3","title":"u"},
		{"id":"cccccccccccc","severity":"major","path":"c.go","line":7,"title":"v"},
		{"id":"dddddddddddd","severity":"major","path":"d.go","title":"w"}
	]`
	var got []PriorFinding
	if err := json.Unmarshal([]byte(data), &got); err != nil {
		t.Fatalf("Unmarshal prior findings: %v — a symbolic line must be read, not rejected", err)
	}
	want := []int{0, 3, 7, 0}
	if len(got) != len(want) {
		t.Fatalf("len(prior findings) = %d, want %d", len(got), len(want))
	}
	for i, line := range want {
		if got[i].Line != line {
			t.Errorf("prior finding %d (%s): Line = %d, want %d", i, got[i].ID, got[i].Line, line)
		}
	}
}

// TestParseMalformedLineFixture is the saved failure itself, trimmed.
// ~/gt/docs/evidence/om-malformed-verdict-20261008.txt is the 4879-byte
// verdict that ended that review with "cannot unmarshal string into Go
// struct field Result.findings.1.line of type int"; the fixture keeps the
// shape and every "line" value as the reviewer wrote it — one integer, one
// quoted number, five symbolic locations — with the prose shortened.
// Parsing it must yield the verdict the reviewer gave: an approving review
// whose findings carry their locations in the detail.
func TestParseMalformedLineFixture(t *testing.T) {
	data, err := os.ReadFile(filepath.Join("testdata", "malformed-line-verdict.json"))
	if err != nil {
		t.Fatalf("read fixture: %v", err)
	}
	r, err := Parse(data)
	if err != nil {
		t.Fatalf("Parse(fixture): %v — this is the verdict om refused", err)
	}
	if r.Score != 0.8 || r.Verdict != Approve {
		t.Errorf("verdict = %v %q, want 0.8 approve", r.Score, r.Verdict)
	}
	if len(r.Findings) != 7 {
		t.Fatalf("len(Findings) = %d, want 7", len(r.Findings))
	}
	if r.LineRepairs == nil || *r.LineRepairs != (LineRepairs{Quoted: 1, Located: 5}) {
		t.Errorf("LineRepairs = %+v, want 1 quoted and 5 located", r.LineRepairs)
	}
	want := []struct {
		line int
		note string
	}{
		{1, ""},
		{0, "(location: make_key / cleanup)"},
		{0, "(location: Preflight: sudo -v && SUDO_OK=yes)"},
		{0, "(location: stage 5 want_reads)"},
		{0, "(location: granted())"},
		{0, "(location: granted())"},
		{1, ""},
	}
	for i, w := range want {
		f := r.Findings[i]
		if f.Line != w.line {
			t.Errorf("finding %d (%s): Line = %d, want %d", i, f.Title, f.Line, w.line)
		}
		if w.note == "" {
			if strings.Contains(f.Detail, "(location:") {
				t.Errorf("finding %d (%s): Detail = %q, want no location note", i, f.Title, f.Detail)
			}
			continue
		}
		if !strings.HasSuffix(f.Detail, " "+w.note) {
			t.Errorf("finding %d (%s): Detail = %q, want it to end with %q", i, f.Title, f.Detail, w.note)
		}
	}
}

// TestBeadRoundTrip covers the "bead" member's two states (om-uq6): present
// in the document when a caller named a bead, and absent — not `""` — when
// none did, since an empty-string field would read as a bead named "" to
// every consumer.
func TestBeadRoundTrip(t *testing.T) {
	with := Result{Score: 0.8, Verdict: Approve, Summary: "s", Bead: "om-uq6", Findings: []Finding{}}
	data, err := json.Marshal(with)
	if err != nil {
		t.Fatalf("Marshal: %v", err)
	}
	if !strings.Contains(string(data), `"bead":"om-uq6"`) {
		t.Errorf("set bead missing from the document: %s", data)
	}
	back, err := Parse(data)
	if err != nil {
		t.Fatalf("Parse: %v", err)
	}
	if back.Bead != "om-uq6" {
		t.Errorf("Bead = %q, want %q", back.Bead, "om-uq6")
	}

	without := Result{Score: 0.8, Verdict: Approve, Summary: "s", Findings: []Finding{}}
	data, err = json.Marshal(without)
	if err != nil {
		t.Fatalf("Marshal: %v", err)
	}
	if strings.Contains(string(data), "bead") {
		t.Errorf("unset bead serialized: %s", data)
	}
}

// TestBeadIsInertInValidation pins the metadata-only property (om-uq6): the
// "bead" member is not part of what makes a verdict document valid. A
// backend writes whatever it likes there — Parse is not strict — and the
// document is still a verdict, because nothing about the review depends on
// the value. cli.go overwrites the field from the caller's flag regardless.
func TestBeadIsInertInValidation(t *testing.T) {
	doc := `{"score":0.8,"verdict":"approve","summary":"s","findings":[],"bead":"whatever the reviewer typed"}`
	r, err := Parse([]byte(doc))
	if err != nil {
		t.Fatalf("Parse: %v", err)
	}
	if r.Verdict != Approve || r.Score != 0.8 {
		t.Errorf("verdict = %q, score = %v; the bead member changed the review", r.Verdict, r.Score)
	}
}

// priorFor builds a prior finding the way a --prior-findings file carries
// one: id, severity, path and title, with the id the caller names.
func priorFor(id string, sev Severity, path, title string) PriorFinding {
	return PriorFinding{ID: id, Severity: sev, Path: path, Title: title}
}

// TestApplyReworkRound is the table for the rework-round rule (om-b1h): a
// finding the prior round did not raise is new to this round, and a new
// finding that is not major or critical is recorded at severity info.
//
// Each row pins one arm of the rule, so the table doubles as a mutation
// check: the arms are the "new" test, the id match, the path-and-title
// fallback, the severity test, and the round-1 no-op. Dropping any one of
// them fails the row named beside it — the fallback row and the id row fail
// whichever single match arm is removed, the major row fails a rule that
// downgrades every new finding, the matched rows fail one that downgrades
// every finding, the info row fails one that rewrites severities wholesale,
// and the round-1 row fails a missing guard.
func TestApplyReworkRound(t *testing.T) {
	// Prior findings as a rework round actually receives them: an id derived
	// from a path and title om has already emitted, plus one whose finder
	// was reworded, so the two match arms are both exercised.
	greetID := findingID("greet.go", "wrong greeting")
	prior := []PriorFinding{
		priorFor(greetID, SeverityMinor, "greet.go", "wrong greeting"),
		priorFor("bbbbbbbbbbbb", SeverityMinor, "gone.go", "no longer raised"),
	}
	// renamedID is a finding whose prior id matches while its path and title
	// moved — the shape the id arm exists for.
	const renamedID = "deadbeef1234"

	cases := []struct {
		name     string
		prior    []PriorFinding
		findings []Finding
		want     []Severity
		pinsArm  string
	}{
		{
			name:  "a new minor finding is recorded as info",
			prior: prior,
			findings: []Finding{
				{ID: findingID("c.go", "a fresh nit"), Severity: SeverityMinor, Path: "c.go", Title: "a fresh nit"},
			},
			want:    []Severity{SeverityInfo},
			pinsArm: "the new-plus-minor rule itself",
		},
		{
			name:  "a new major finding is scored as it always was",
			prior: prior,
			findings: []Finding{
				{ID: findingID("b.go", "a real bug"), Severity: SeverityMajor, Path: "b.go", Title: "a real bug"},
			},
			want:    []Severity{SeverityMajor},
			pinsArm: "the severity test — a rule that lowers every new finding fails here",
		},
		{
			name:  "a new critical finding is scored as it always was",
			prior: prior,
			findings: []Finding{
				{ID: findingID("b.go", "data loss"), Severity: SeverityCritical, Path: "b.go", Title: "data loss"},
			},
			want:    []Severity{SeverityCritical},
			pinsArm: "the severity test, above major",
		},
		{
			name:  "a new info finding is left as info",
			prior: prior,
			findings: []Finding{
				{ID: findingID("d.go", "aside"), Severity: SeverityInfo, Path: "d.go", Title: "aside"},
			},
			want:    []Severity{SeverityInfo},
			pinsArm: "the severity test — a rule that rewrote every finding's severity fails on the rows that keep one",
		},
		{
			name:  "a prior finding matched by id keeps its severity",
			prior: prior,
			findings: []Finding{
				{ID: greetID, Severity: SeverityMinor, Path: "greet.go", Title: "wrong greeting"},
			},
			want:    []Severity{SeverityMinor},
			pinsArm: "the id match and the not-new test",
		},
		{
			name: "a prior finding matched by path and title keeps its severity",
			prior: []PriorFinding{
				// A stale id: the finder reworded the title, so the id om
				// derives now is not the one the prior file carries.
				priorFor("cccccccccccc", SeverityMinor, "greet.go", "wrong greeting"),
			},
			findings: []Finding{
				{ID: findingID("greet.go", "wrong greeting"), Severity: SeverityMinor, Path: "greet.go", Title: "wrong greeting"},
			},
			want:    []Severity{SeverityMinor},
			pinsArm: "the path-and-title fallback — without it this row's minor reads as new and becomes info",
		},
		{
			name: "an id match carries a finding whose path and title moved",
			prior: []PriorFinding{
				priorFor(renamedID, SeverityMinor, "greet.go", "wrong greeting"),
			},
			findings: []Finding{
				{ID: renamedID, Severity: SeverityMinor, Path: "greeting/greet.go", Title: "Greet ignores empty names"},
			},
			want:    []Severity{SeverityMinor},
			pinsArm: "the id match — with only the fallback arm this row's minor becomes info",
		},
		{
			name:  "an unmatched prior finding is not new to the round",
			prior: prior,
			findings: []Finding{
				// The second prior finding names no current finding: it was
				// resolved (or is outstanding and unreported). Either way it
				// is a prior finding, not a fresh one, and the current round
				// is not charged twice for it.
				{ID: findingID("gentle.go", "unrelated"), Severity: SeverityMinor, Path: "gentle.go", Title: "unrelated"},
			},
			want:    []Severity{SeverityInfo},
			pinsArm: "that only the current finding's own match decides newness",
		},
		{
			name:  "round 1, with no prior findings, is a no-op",
			prior: nil,
			findings: []Finding{
				{ID: findingID("c.go", "a fresh nit"), Severity: SeverityMinor, Path: "c.go", Title: "a fresh nit"},
				{ID: findingID("b.go", "a real bug"), Severity: SeverityMajor, Path: "b.go", Title: "a real bug"},
			},
			want:    []Severity{SeverityMinor, SeverityMajor},
			pinsArm: "the empty-prior guard — every finding is new in round 1, so without it round 1 would report its minors as info",
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			r := &Result{Score: 0.8, Verdict: Approve, Summary: "s", Findings: tc.findings}
			r.ApplyReworkRound(tc.prior)
			got := make([]Severity, len(r.Findings))
			for i := range r.Findings {
				got[i] = r.Findings[i].Severity
			}
			if !slices.Equal(got, tc.want) {
				t.Errorf("severities = %v, want %v (arm: %s)", got, tc.want, tc.pinsArm)
			}
		})
	}
}

// TestAdoptPriorIDs pins the id each finding ends with, the minor it stays, and
// the line each prior_id that cannot be adopted leaves behind.
func TestAdoptPriorIDs(t *testing.T) {
	t.Parallel()
	pairs := []struct{ id, path, oldTitle, newTitle string }{
		{"718310b895dd", "internal/cmd/update_pod_swap_test.go", "Command-entry assertion is a loose substring", "Command-entry assertions are prefix substrings"},
		{"0a5398ea30b1", "internal/cmd/update.go", "Production ReadPruneManifest closure is not exercised by any test", "Production manifest-read closure still has no test"},
		{"e4c7ab7d2ba1", "internal/cmd/update_pod_swap.go", "Constant block spacing and long trailing comments", "Long trailing comment on checkPruneCronJobTemplate"},
	}
	ids, reals, prior := []string{}, []Finding{}, []PriorFinding{}
	for _, p := range pairs {
		ids = append(ids, p.id)
		reals = append(reals, Finding{ID: findingID(p.path, p.newTitle), PriorID: p.id, Severity: SeverityMinor, Path: p.path, Title: p.newTitle})
		prior = append(prior, priorFor(p.id, SeverityMinor, p.path, p.oldTitle))
	}
	const path = "greet.go"
	priorID := findingID(path, "wrong greeting")
	reworded := Finding{ID: findingID(path, "greeting ignores the name"), PriorID: priorID, Severity: SeverityMinor, Path: path, Title: "greeting ignores the name"}
	other := Finding{ID: findingID(path, "another angle"), PriorID: priorID, Severity: SeverityMinor, Path: path, Title: "another angle"}
	keeps := func(own string) string {
		return "finding " + own + " keeps its own id: prior_id " + priorID + " is not open or is held by another finding"
	}
	cases := []struct {
		name     string
		classify *PriorFindingsSummary
		findings []Finding
		prior    []PriorFinding
		want     []string
		lines    []string
	}{
		{"the gt-6010kr re-reports keep their prior ids and stay minor", &PriorFindingsSummary{Unresolved: ids}, reals, prior, ids, nil},
		{"a regressed prior id is adopted", &PriorFindingsSummary{Regressed: []string{priorID}}, []Finding{reworded}, nil, []string{priorID}, nil},
		{"a prior id listed as resolved keeps the own id", &PriorFindingsSummary{Resolved: []string{priorID}}, []Finding{reworded}, nil, []string{reworded.ID}, []string{keeps(reworded.ID)}},
		{"a prior id listed nowhere keeps the own id", &PriorFindingsSummary{Unresolved: []string{"ffffffffffff"}}, []Finding{reworded}, nil, []string{reworded.ID}, []string{keeps(reworded.ID)}},
		{"a prior id held by another finding keeps the own id", &PriorFindingsSummary{Unresolved: []string{priorID}}, []Finding{{ID: priorID, Severity: SeverityMinor, Path: path, Title: "wrong greeting"}, reworded}, nil, []string{priorID, reworded.ID}, []string{keeps(reworded.ID)}},
		{"the first of two claims on an open id takes it", &PriorFindingsSummary{Unresolved: []string{priorID}}, []Finding{reworded, other}, nil, []string{priorID, other.ID}, []string{keeps(other.ID)}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			r := &Result{Findings: tc.findings, PriorFindings: tc.classify}
			lines := r.AdoptPriorIDs()
			r.ApplyReworkRound(tc.prior)
			var got []string
			for _, f := range r.Findings {
				got = append(got, f.ID)
				if f.Severity != SeverityMinor {
					t.Errorf("%s severity %s after the rework round, want minor", f.ID, f.Severity)
				}
			}
			if !slices.Equal(got, tc.want) || !slices.Equal(lines, tc.lines) {
				t.Errorf("ids = %v, lines = %q; want ids %v, lines %q", got, lines, tc.want, tc.lines)
			}
		})
	}
}

// TestApplyReworkRoundTouchesNothingElse pins what the rule does not do: the
// score is the reviewer's number and om never recomputes it, the finding's
// own fields are the reviewer's, and the prior_findings classification is
// carried through untouched — a prior finding that matches no current
// finding is still classified in exactly one bucket rather than dropped
// (om-b1h).
func TestApplyReworkRoundTouchesNothingElse(t *testing.T) {
	doc := `{"score":0.82,"verdict":"approve","summary":"rework","findings":[` +
		`{"severity":"minor","path":"greet.go","line":3,"title":"wrong greeting","detail":"still not fixed"},` +
		`{"severity":"minor","path":"c.go","title":"a fresh nit","detail":"a fresh nit"}` +
		`],"prior_findings":{"resolved":["bbbbbbbbbbbb"],"unresolved":["aaaaaaaaaaaa"],"regressed":[]}}`
	r, err := ParseWithPriorFindings([]byte(doc), []string{"aaaaaaaaaaaa", "bbbbbbbbbbbb"})
	if err != nil {
		t.Fatalf("ParseWithPriorFindings: %v", err)
	}
	before := r.PriorFindings
	kept := r.Findings[1]
	r.ApplyReworkRound([]PriorFinding{
		priorFor("aaaaaaaaaaaa", SeverityMinor, "greet.go", "wrong greeting"),
		priorFor("bbbbbbbbbbbb", SeverityMinor, "gone.go", "no longer raised"),
	})

	if r.Score != 0.82 {
		t.Errorf("Score = %v, want the reviewer's 0.82: the score is never recomputed here", r.Score)
	}
	if r.PriorFindings != before {
		t.Errorf("PriorFindings = %+v, want the parsed summary untouched", r.PriorFindings)
	}
	if want := (PriorFindingsSummary{Resolved: []string{"bbbbbbbbbbbb"}, Unresolved: []string{"aaaaaaaaaaaa"}, Regressed: []string{}}); !reflect.DeepEqual(*r.PriorFindings, want) {
		t.Errorf("PriorFindings = %+v, want %+v (both ids still classified)", *r.PriorFindings, want)
	}
	if got := r.Findings[1]; got.Severity != SeverityInfo || got.Path != kept.Path || got.Title != kept.Title || got.Detail != kept.Detail {
		t.Errorf("findings[1] = %+v, want only the severity changed from %+v", got, kept)
	}
	if got := r.Findings[0].Severity; got != SeverityMinor {
		t.Errorf("findings[0] severity = %q, want the prior finding's minor kept", got)
	}
}

// TestClass pins the six names shared with gastown, and that Valid accepts exactly those.
func TestClass(t *testing.T) {
	for c, name := range map[Class]string{ClassBehaviour: "behaviour", ClassDesign: "design", ClassMissingTest: "missing_test",
		ClassTestStyle: "test_style", ClassComment: "comment", ClassProcess: "process"} {
		if string(c) != name || !c.Valid() {
			t.Errorf("class %q: spelled %q want %q, Valid %v want true", c, string(c), name, c.Valid())
		}
	}
	for _, c := range []Class{"", "nonsense", "Behaviour"} {
		if c.Valid() {
			t.Errorf("Class(%q).Valid() = true, want false", c)
		}
	}
}

// TestParseClass pins that Parse keeps a known class and reads an unknown or
// absent one as empty, with the verdict valid and its severity untouched.
func TestParseClass(t *testing.T) {
	for _, tc := range []struct {
		name   string
		member string // the class member, comma included; empty for absent
		want   Class
	}{
		{"comment kept", `,"class":"comment"`, ClassComment},
		{"unknown read as empty", `,"class":"nonsense"`, ""},
		{"absent read as empty", ``, ""},
		{"number read as empty", `,"class":5`, ""}, {"array read as empty", `,"class":["comment"]`, ""},
		{"object read as empty", `,"class":{"a":1}`, ""}, {"null read as empty", `,"class":null`, ""}, {"bool read as empty", `,"class":true`, ""},
	} {
		doc := `{"score":0.85,"verdict":"approve","summary":"s","findings":[` +
			`{"severity":"minor","path":"a.go","title":"t","detail":"d"` + tc.member + `}]}`
		r, err := Parse([]byte(doc))
		if err != nil {
			t.Fatalf("%s: Parse: %v", tc.name, err)
		}
		if got := r.Findings[0].Class; got != tc.want {
			t.Errorf("%s: Class = %q, want %q", tc.name, got, tc.want)
		}
		if got := r.Findings[0].Severity; got != SeverityMinor {
			t.Errorf("%s: Severity = %q, want %q: a class never changes it", tc.name, got, SeverityMinor)
		}
	}
}
