package backend

import (
	"encoding/json"
	"testing"

	"github.com/sloanahrens/organic-mechanic/internal/verdict"
)

func findingsOf(sevs ...verdict.Severity) *verdict.Result {
	r := &verdict.Result{}
	for _, s := range sevs {
		r.Findings = append(r.Findings, verdict.Finding{Severity: s})
	}
	return r
}

// TestShapeIsNeverSkippedWhenTheFindingsArrayCannotBeFollowed pins the fail-closed
// reading: a first document whose findings array cannot be followed to its
// closing bracket is compared by every severity it names, so a corrected answer
// cannot add, drop or reorder a finding behind a malformed array.
func TestShapeIsNeverSkippedWhenTheFindingsArrayCannotBeFollowed(t *testing.T) {
	t.Parallel()
	// A stray opening bracket inside the array: findingSeverities cannot follow it.
	first := `{"verdict":"request_changes","findings":[ [ {"severity":"critical","summary":"a"},{"severity":"minor","summary":"b"} ],"score":0.4}`
	if _, ok := findingSeverities(first); ok {
		t.Fatal("fixture is followable: the loose path is not exercised")
	}
	for _, c := range []struct {
		name string
		got  *verdict.Result
		want bool
	}{
		{"same severities in order", findingsOf(verdict.SeverityCritical, verdict.SeverityMinor), true},
		{"a dropped finding", findingsOf(verdict.SeverityMinor), false},
		{"a dropped critical finding", findingsOf(), false},
		{"an added finding", findingsOf(verdict.SeverityCritical, verdict.SeverityMinor, verdict.SeverityInfo), false},
		{"reordered severities", findingsOf(verdict.SeverityMinor, verdict.SeverityCritical), false},
		{"a changed severity", findingsOf(verdict.SeverityMajor, verdict.SeverityMinor), false},
	} {
		if got := sameFindingsShape(first, c.got); got != c.want {
			t.Errorf("%s: sameFindingsShape = %v, want %v", c.name, got, c.want)
		}
	}
}

// TestLooseSeveritiesReadKeysNotContent checks that the loose scan reads
// severity KEYS in document order and not the word inside a string value.
func TestLooseSeveritiesReadKeysNotContent(t *testing.T) {
	t.Parallel()
	doc := `{"findings":[{"severity":"major","detail":"the \"severity\":\"info\" word in text"},{"severity" : "minor"}`
	got := looseSeverities(doc)
	want := []verdict.Severity{verdict.SeverityMajor, verdict.SeverityMinor}
	if len(got) != len(want) {
		t.Fatalf("looseSeverities = %v, want %v", got, want)
	}
	for i := range want {
		if got[i] != want[i] {
			t.Fatalf("looseSeverities = %v, want %v", got, want)
		}
	}
}

// TestReaskCandidateJudgesTheCutOnTheObjectItself pins that the cut test
// reads offset and text from the same bytes: an answer with prose before a
// truncated object is a cut (no re-ask) and prose before a complete but
// mispunctuated object is not (a re-ask is earned), whatever the prose length.
func TestReaskCandidateJudgesTheCutOnTheObjectItself(t *testing.T) {
	t.Parallel()
	prose := "Here is my review of the change; I looked at every file twice.\n\n"
	complete := `{"verdict":"approve","score":0.9,"findings":[],"summary":"ok"` // missing close brace is a cut
	closedBad := `{"verdict":"approve","score":0.9,"findings":[],"summary":"ok",}`
	for _, c := range []struct {
		name, answer string
		reask        bool
	}{
		{"prose then a truncated object", prose + complete, false},
		{"truncated object alone", complete, false},
		{"prose then a complete object with a trailing comma", prose + closedBad, true},
		{"a complete object with a trailing comma alone", closedBad, true},
	} {
		var probe any
		err := json.Unmarshal([]byte(c.answer), &probe)
		if err == nil {
			t.Fatalf("%s: fixture parses", c.name)
		}
		// readVerdict wraps the syntax error; the helper only needs the
		// syntax error class, so the raw one stands in for it.
		_, got := reaskCandidate(err, c.answer)
		if got != c.reask {
			t.Errorf("%s: reaskCandidate = %v, want %v", c.name, got, c.reask)
		}
	}
}
