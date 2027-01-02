package verdict

import (
	"encoding/json"
	"slices"
	"strings"
	"testing"
)

// acceptedQuote is 38 characters, long enough to pass the quote check.
const acceptedQuote = "the bead sanctions an unresolved major"

func TestAcceptedQuoteCheck(t *testing.T) {
	t.Parallel()
	const short = "the bead sanctions it"
	work := "Goal: ship.\nDecision: " + acceptedQuote + ".\nLimit: " + short + ".\n"
	const comments = "Goal: ship.\n\n## Decision comments\n\n> REBUTTAL: " + acceptedQuote + ".\n"
	const above = "Goal: ship.\nDecision: " + acceptedQuote + ".\n\n## Decision comments\n\n> REBUTTAL: a different sentence long enough to be a quote.\n"
	const quotedHeading = "Goal: ship.\n> ## Decision comments\nDecision: " + acceptedQuote + ".\n"
	cases := []struct {
		name      string
		work      string
		accepted  []AcceptedFinding
		wantKept  []string
		wantMoved []string
		wantWhy   string
	}{
		{"quote in the work item is kept", work, []AcceptedFinding{{"p1", acceptedQuote}}, []string{"p1"}, nil, ""},
		{"quote is trimmed first", work, []AcceptedFinding{{"p1", " " + acceptedQuote + "\n"}}, []string{"p1"}, nil, ""},
		{"quote absent from the work item moves", work, []AcceptedFinding{{"p1", "the bead sanctions an overdue major"}}, nil, []string{"p1"}, "not verbatim in the work item"},
		{"quote under 30 characters moves though present", work, []AcceptedFinding{{"p1", short}}, nil, []string{"p1"}, "under 30 characters"},
		{"blank work item moves every entry", " \n", []AcceptedFinding{{"p1", acceptedQuote}}, nil, []string{"p1"}, "no work item text"},
		{"each entry is judged by its own quote", work, []AcceptedFinding{{"p1", acceptedQuote}, {"p2", short}}, []string{"p1"}, []string{"p2"}, "under 30 characters"},
		{"quote only under a REBUTTAL below the heading moves", comments, []AcceptedFinding{{"p1", acceptedQuote}}, nil, []string{"p1"}, "only in the comments"},
		{"quote above the heading is kept", above, []AcceptedFinding{{"p1", acceptedQuote}}, []string{"p1"}, nil, ""},
		{"quoted heading inside a section does not cut the text", quotedHeading, []AcceptedFinding{{"p1", acceptedQuote}}, []string{"p1"}, nil, ""},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			r := &Result{PriorFindings: &PriorFindingsSummary{Accepted: tc.accepted}}
			lines := r.CheckAccepted(tc.work, "")
			var kept []string
			for _, a := range r.PriorFindings.Accepted {
				kept = append(kept, a.ID)
			}
			if !slices.Equal(kept, tc.wantKept) || !slices.Equal(r.PriorFindings.Unresolved, tc.wantMoved) {
				t.Errorf("kept %v, unresolved %v; want kept %v, unresolved %v", kept, r.PriorFindings.Unresolved, tc.wantKept, tc.wantMoved)
			}
			if len(lines) != len(tc.wantMoved) {
				t.Fatalf("CheckAccepted returned %q, want one line per moved entry (%d)", lines, len(tc.wantMoved))
			}
			for i, id := range tc.wantMoved {
				if !strings.Contains(lines[i], id) {
					t.Errorf("line %q does not name %q", lines[i], id)
				}
				if tc.wantWhy != "" && !strings.Contains(lines[i], tc.wantWhy) {
					t.Errorf("line %q does not say %q", lines[i], tc.wantWhy)
				}
			}
		})
	}
}

func TestParseWithPriorFindingsAccepted(t *testing.T) {
	t.Parallel()
	doc := func(priorFindings string) string {
		return `{"score":0.8,"verdict":"approve","summary":"ok","findings":[],"prior_findings":` + priorFindings + `}`
	}
	accepted := `[{"id":"a","quote":"` + acceptedQuote + `"}]`
	cases := []struct {
		name          string
		priorFindings string
		wantErr       string
	}{
		{"accepted id is classified, not filled", `{"accepted":` + accepted + `}`, ""},
		{"accepted id also unresolved fails", `{"unresolved":["a"],"accepted":` + accepted + `}`, `classified in both "unresolved" and "accepted"`},
		{"accepted id also resolved fails", `{"resolved":["a"],"accepted":` + accepted + `}`, `classified in both "resolved" and "accepted"`},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			r, err := ParseWithPriorFindings([]byte(doc(tc.priorFindings)), []string{"a"})
			if tc.wantErr != "" {
				if err == nil || !strings.Contains(err.Error(), tc.wantErr) {
					t.Fatalf("ParseWithPriorFindings error = %v, want containing %q", err, tc.wantErr)
				}
				return
			}
			if err != nil {
				t.Fatalf("ParseWithPriorFindings: %v", err)
			}
			if len(r.PriorFindings.Accepted) != 1 || len(r.PriorFindings.Unresolved) != 0 || len(r.PriorFindingsFilled) != 0 {
				t.Errorf("Accepted %v, Unresolved %v, Filled %v: want the id accepted and nothing unresolved or filled", r.PriorFindings.Accepted, r.PriorFindings.Unresolved, r.PriorFindingsFilled)
			}
		})
	}

	// Without accepted in the reply the member is absent from the JSON.
	r, err := ParseWithPriorFindings([]byte(doc(`{"resolved":["a"]}`)), []string{"a"})
	if err != nil {
		t.Fatalf("ParseWithPriorFindings: %v", err)
	}
	if out, _ := json.Marshal(r.PriorFindings); strings.Contains(string(out), "accepted") {
		t.Errorf("PriorFindings JSON carries accepted with none given: %s", out)
	}
}

// TestAcceptedContextFileQuote: a context quote closes the finding only with its own id; comments never close it.
func TestAcceptedContextFileQuote(t *testing.T) {
	t.Parallel()
	const withID = acceptedQuote + " (p1)"
	const otherID = acceptedQuote + " (p9)"
	const work = "Goal: ship.\n"
	const comments = "Goal: ship.\n\n## Decision comments\n\n> ACCEPTED-RISK: " + withID + "\n"
	const record = "- ACCEPTED-RISK: " + withID + "\n"
	cases := []struct {
		name, work, decisions, id, quote, wantWhy string
		wantKept                                  bool
	}{
		{"context quote naming the finding is kept", work, record, "p1", withID, "", true},
		{"context quote without the id moves", work, record, "p1", acceptedQuote, "does not name the finding", false},
		{"quote naming another finding moves", work, record + "- ACCEPTED-RISK: " + otherID + "\n", "p1", otherID, "does not name the finding", false},
		{"context quote not verbatim in the file moves", work, record, "p1", "the bead sanctions an unresolved issue (p1)", "not verbatim", false},
		{"blank context adds no source", work, " \n", "p1", withID, "not verbatim in the work item", false},
		{"work item comment alone does not close the finding", comments, "", "p1", withID, "only in the comments", false},
		{"work item comment outside the context file does not close it", comments, "- ACCEPTED-RISK: another risk recorded here.\n", "p1", withID, "only in the comments", false},
		{"blank work item moves even with a matching context quote", " \n", record, "p1", withID, "no work item text", false},
		{"an empty finding id binds nothing", work, "- ACCEPTED-RISK: " + acceptedQuote + "\n", "", acceptedQuote, "does not name the finding", false},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			r := &Result{PriorFindings: &PriorFindingsSummary{Accepted: []AcceptedFinding{{tc.id, tc.quote}}}}
			lines := r.CheckAccepted(tc.work, tc.decisions)
			if tc.wantKept {
				if len(r.PriorFindings.Accepted) != 1 || len(r.PriorFindings.Unresolved) != 0 || len(lines) != 0 {
					t.Errorf("kept %v, unresolved %v, lines %q; want kept", r.PriorFindings.Accepted, r.PriorFindings.Unresolved, lines)
				}
				return
			}
			if len(r.PriorFindings.Accepted) != 0 || !slices.Equal(r.PriorFindings.Unresolved, []string{tc.id}) {
				t.Errorf("kept %v, unresolved %v; want %q unresolved", r.PriorFindings.Accepted, r.PriorFindings.Unresolved, tc.id)
			}
			if len(lines) != 1 || !strings.Contains(lines[0], tc.id) || !strings.Contains(lines[0], tc.wantWhy) {
				t.Errorf("lines %q; want one line naming %q and saying %q", lines, tc.id, tc.wantWhy)
			}
		})
	}
}
