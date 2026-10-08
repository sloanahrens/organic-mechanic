package backend

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"

	"github.com/sloanahrens/organic-mechanic/internal/verdict"
)

// repairTrailingCommas returns s with every comma removed whose next
// non-space byte is a closing brace or bracket, together with the number of
// commas that were removed. When the count is zero the text is returned
// unchanged.
//
// It exists because of three parse failures om had in the gastown landing
// worker on 2026-10-03 — 17:42 gt-6ezxq, 20:14 gt-mjaxp, 20:59 gt-lkhim —
// each reported as "invalid character } looking for beginning of object key
// string". The bytes om-5qh saved for the last one show what the backend
// meant: the verdict the prompt asked for, written with a trailing comma
// after the last property of a finding object and after the last element of
// the findings array, three commas in total. That review was a
// request_changes with two major findings, and the landing worker's retry is
// an independent re-roll — so failing the parse can turn the verdict the
// reviewer actually gave into an approve. Removing the three excess commas
// keeps the verdict, and the JSON it is written as still means exactly what
// the backend said.
//
// The scan tracks string state, escapes included, because a comma, brace or
// bracket inside a string value is content, not structure. The document
// behind the 2026-10-03 failures was almost entirely string — a long summary
// and four finding details — so nearly every comma in it sits inside quotes,
// and those fields carry escaped quotes (\" runs through the summary). A
// scan that ended a string at one of those, or that looked for a comma
// followed by a brace anywhere in the text, would read field content as
// structure: it would remove a comma the backend wrote on purpose, or miss
// the three it did not. Only a comma sitting in structure is a candidate,
// and only when the next non-space byte after it closes a brace or bracket.
// A comma followed by a value, by a key, or by another comma is left alone.
// A regular expression cannot tell those cases apart, which is why this is a
// scanner and not one.
//
// The repair is narrow on purpose: it removes bytes and never inserts,
// reorders or rewrites any. What it removes is a comma standing immediately
// before a collection's closing brace or bracket, which JSON never allows
// there — so a comma in an empty slot, `[,]`, loses it too, and the name
// "trailing comma" is the defect that motivated the repair rather than the
// whole of its reach. A document that already parses is returned
// byte-identical, so a repair can only mean what the writer meant minus
// commas that could not have stood where they were. Anything else wrong with
// the document (an unquoted value, an unterminated string, two commas in a
// row) leaves the text broken, and the caller reports the parse error it
// already had.
func repairTrailingCommas(s string) (string, int) {
	var (
		b             = make([]byte, 0, len(s))
		removed       int
		inString, esc bool
	)
	for i := 0; i < len(s); i++ {
		c := s[i]
		if inString {
			b = append(b, c)
			switch {
			case esc:
				esc = false
			case c == '\\':
				esc = true
			case c == '"':
				inString = false
			}
			continue
		}
		switch c {
		case '"':
			inString = true
		case ',':
			if j := nextNonSpace(s, i+1); j < len(s) && (s[j] == '}' || s[j] == ']') {
				removed++
				continue
			}
		}
		b = append(b, c)
	}
	return string(b), removed
}

// nextNonSpace returns the index of the first byte at or after i that is not
// JSON whitespace, or len(s) when the rest of the text is whitespace. A
// comma separated from the brace it precedes by a newline is still a
// trailing comma, so the lookahead cannot simply read s[i+1].
func nextNonSpace(s string, i int) int {
	for ; i < len(s); i++ {
		if c := s[i]; c != ' ' && c != '\t' && c != '\n' && c != '\r' {
			break
		}
	}
	return i
}

// repairVerdict is the one repair attempt Run makes on a document whose
// strict parse failed: it is offered only for a JSON syntax error, it removes
// only trailing commas, and it returns ok=false unless the repaired text
// parses under the same contract and schema validation as any other verdict.
//
// cause is the parse error the strict attempt returned, and it is what gates
// the repair. A document that parsed as JSON but broke the verdict schema — a
// missing score, an unknown verdict, an unclassified prior finding — has no
// trailing comma for this to find: encoding/json stops at the first syntax
// error, so a comma this repair would remove would already have ended the
// parse. The gate is therefore about saying what is repaired, not about
// protecting valid documents: repairTrailingCommas returns unchanged text
// for any document that parses.
func repairVerdict(text string, priorFindingIDs []string, cause error) (*verdict.Result, int, bool) {
	if !isJSONSyntaxError(cause) {
		return nil, 0, false
	}
	repaired, removed := repairTrailingCommas(text)
	if removed == 0 {
		return nil, 0, false
	}
	res, err := parseVerdict(repaired, priorFindingIDs)
	if err != nil {
		// The repaired text does not parse either — another syntax error
		// sits behind the commas. The caller keeps the error it already
		// had from the strict attempt, which is the one that describes the
		// document as the backend wrote it.
		return nil, 0, false
	}
	return res, removed, true
}

// isJSONSyntaxError reports whether err is, or wraps, encoding/json's
// *json.SyntaxError. verdict.Parse wraps its decode errors with %w, so the
// error reaching Run is classified here rather than compared to a sentinel.
func isJSONSyntaxError(err error) bool {
	var syntax *json.SyntaxError
	return errors.As(err, &syntax)
}

// warnRepairedVerdict reports a repair on stderr and leaves the backend's
// output behind for the operator, the same way warnExtractedVerdict does for
// a document read out of prose. The run succeeds, so without both the
// tolerance would be invisible: a backend that cannot write valid JSON is
// something the operator has to be able to see, and the repair is the only
// record that it happened.
//
// raw is the output as Run parsed it — after unfencing — and so is the
// unparseable text, not the repaired text om accepted: the operator reading
// the file needs the bytes that failed, which are what makes the cause
// verifiable. See warnExtractedVerdict on why "raw" means the post-unfence
// buffer rather than stdout's bytes verbatim.
func warnRepairedVerdict(raw []byte, removed int) {
	noun := "commas"
	if removed == 1 {
		noun = "comma"
	}
	fmt.Fprintf(os.Stderr, "om: repaired verdict: removed %d trailing %s before a closing brace or bracket\n", removed, noun)
	path := rawStdoutPath()
	if err := saveRawStdout(raw); err != nil {
		// The verdict is good; a diagnostic that could not be written must
		// not turn an accepted review into an execution error, and must not
		// pass unmentioned either.
		fmt.Fprintf(os.Stderr, "om: saving backend output to %s: %v\n", path, err)
		return
	}
	fmt.Fprintf(os.Stderr, "om: backend output saved to %s\n", path)
}

// warnRepairedLines reports on stderr the "line" members om read rather than
// decoded as integers — see verdict.readLine — and leaves the backend's
// output behind for the operator, the same way warnRepairedVerdict does for
// the trailing-comma repair and for the same reason. The verdict is
// accepted, so without both the read would be invisible; a backend that
// cannot put a line number in that field is something the operator has to be
// able to see, and the saved bytes are what makes it verifiable.
//
// raw is the output as Run parsed it — after unfencing — so the file holds
// the same buffer warnRepairedVerdict saves. saved is true on the paths
// where a repair announced earlier in the same run has already written those
// bytes to that name (extraction and the trailing-comma repair both save as
// they announce), so that the artifact is named once per run rather than
// once per repair.
func warnRepairedLines(res *verdict.Result, raw []byte, saved bool) {
	repairs := res.LineRepairs
	if repairs == nil {
		return
	}
	if repairs.Quoted > 0 {
		fmt.Fprintf(os.Stderr, "om: repaired verdict: read %d line values written as quoted numbers (\"1\") as the integers they name\n", repairs.Quoted)
	}
	if repairs.Located > 0 {
		fmt.Fprintf(os.Stderr, "om: repaired verdict: %d finding line values were not numbers; read as no line, with the reviewer's text kept in the detail as \"(location: <text>)\"\n", repairs.Located)
	}
	if saved {
		return
	}
	path := rawStdoutPath()
	if err := saveRawStdout(raw); err != nil {
		fmt.Fprintf(os.Stderr, "om: saving backend output to %s: %v\n", path, err)
		return
	}
	fmt.Fprintf(os.Stderr, "om: backend output saved to %s\n", path)
}
