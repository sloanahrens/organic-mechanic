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
	if !reflect.DeepEqual(*back, orig) {
		t.Errorf("round trip mismatch:\n got %+v\nwant %+v", *back, orig)
	}
	// Optional line must be omitted, not emitted as 0, when absent.
	if strings.Contains(string(data), `"line":0`) {
		t.Errorf("absent line serialized as 0: %s", data)
	}
}
