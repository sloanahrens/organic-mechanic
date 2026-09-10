package cli

import (
	"encoding/json"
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
