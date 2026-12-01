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

// TestCorrectedAnswerEscapedQuotes pins the re-ask that escapes only the quotes
// the first answer left bare: its corrected words are the first answer's, so
// it is accepted. A corrected answer that changes a word, drops a literal
// backslash or changes a severity is still a different document and refused.
func TestCorrectedAnswerEscapedQuotes(t *testing.T) {
	t.Parallel()
	doc := func(summary string, sev verdict.Severity) string {
		return `{"verdict":"request_changes","findings":[{"severity":"` + string(sev) + `","summary":"` + summary + `"}],"score":0.4}`
	}
	for _, c := range []struct {
		name                      string
		firstSummary, corrSummary string
		firstSev, corrSev         verdict.Severity
		accept                    bool
	}{
		{"a bare quote followed by a comma is escaped",
			`the "a, b" form`, `the \"a, b\" form`,
			verdict.SeverityMajor, verdict.SeverityMajor, true},
		{"a bare quote followed by a plus sign is escaped",
			`the "a are " + b form`, `the \"a are \" + b form`,
			verdict.SeverityMajor, verdict.SeverityMajor, true},
		{"escaped quotes and a changed word are refused",
			`the "a are " + b form`, `the \"a are \" + c form`,
			verdict.SeverityMajor, verdict.SeverityMajor, false},
		{"escaped quotes and a dropped literal backslash are refused",
			`the "C:\\dir" path`, `the \"C:\dir\" path`,
			verdict.SeverityMajor, verdict.SeverityMajor, false},
		{"escaped quotes and a changed severity are refused",
			`the "a are " + b form`, `the \"a are \" + b form`,
			verdict.SeverityMajor, verdict.SeverityMinor, false},
	} {
		t.Run(c.name, func(t *testing.T) {
			first := doc(c.firstSummary, c.firstSev)
			corrected := doc(c.corrSummary, c.corrSev)
			reason := correctedAnswerDiverges(first, corrected, findingsOf(c.corrSev))
			if accepted := reason == ""; accepted != c.accept {
				t.Errorf("correctedAnswerDiverges = %q, want accepted=%v", reason, c.accept)
			}
		})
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
