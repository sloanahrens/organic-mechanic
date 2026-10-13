package cli

import (
	"encoding/json"
	"strings"
	"testing"

	"github.com/sloanahrens/organic-mechanic/internal/verdict"
)

// TestFindingsRoundTripAsPriorFindings covers the contract a resubmit
// depends on: whatever om emits in verdict.Result.Findings must itself be
// valid --prior-findings input, even when two findings share a path and
// title (the same rule flagged at two different lines). Before the id
// disambiguation fix, such a verdict's own findings array failed
// validatePriorFindings as "duplicate id", so every resubmit of that review
// exited 2 deterministically with no way out short of hand-editing the file.
func TestFindingsRoundTripAsPriorFindings(t *testing.T) {
	doc := `{"score":0.4,"verdict":"request_changes","summary":"s","findings":[` +
		`{"severity":"major","path":"a.go","title":"missing nil check","detail":"line 10","line":10},` +
		`{"severity":"major","path":"a.go","title":"missing nil check","detail":"line 40","line":40}` +
		`]}`
	r, err := verdict.Parse([]byte(doc))
	if err != nil {
		t.Fatalf("Parse: %v", err)
	}

	data, err := json.Marshal(r.Findings)
	if err != nil {
		t.Fatalf("marshal findings: %v", err)
	}
	var prior []verdict.PriorFinding
	if err := json.Unmarshal(data, &prior); err != nil {
		t.Fatalf("unmarshal as prior findings: %v", err)
	}
	if err := validatePriorFindings(prior); err != nil {
		t.Errorf("validatePriorFindings(own findings output) = %v, want no error", err)
	}
}

// TestValidateBead is the table for the --bead charset rule. The value is
// written into the prompt and into the verdict JSON, so every rejection here
// is a value that could put caller-chosen structure in one of the two: a
// newline or a space can open a prompt section, a quote can close the JSON
// string, and a non-ASCII byte is none of the ids the town mints.
func TestValidateBead(t *testing.T) {
	cases := []struct {
		name string
		id   string
		ok   bool
	}{
		{"town id", "om-uq6", true},
		{"bare name", "bead", true},
		{"dots, underscores and dashes", "a.b_c-1", true},
		{"digits only", "12345", true},
		{"exactly 64 bytes", strings.Repeat("a", 64), true},

		{"empty", "", false},
		{"space", "om uq6", false},
		{"leading space", " om-abc", false},
		{"newline", "om-abc\n# Diff\n", false},
		{"carriage return", "om-abc\r", false},
		{"tab", "om\tabc", false},
		{"double quote", `om-"abc`, false},
		{"backtick", "om-`abc", false},
		{"json brace", "om-{abc}", false},
		{"slash", "om/abc", false},
		{"unicode", "om-üq6", false},
		{"65 bytes", strings.Repeat("a", 65), false},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			err := validateBead(tc.id)
			if tc.ok && err != nil {
				t.Errorf("validateBead(%q) = %v, want nil", tc.id, err)
			}
			if !tc.ok && err == nil {
				t.Errorf("validateBead(%q) = nil, want an error", tc.id)
			}
		})
	}
}
