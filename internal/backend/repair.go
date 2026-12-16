package backend

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"strconv"

	"github.com/sloanahrens/organic-mechanic/internal/verdict"
)

// repairInnerQuotes returns s with every double quote written inside a string
// value escaped, together with the number of quotes escaped. It exists because
// of the 2026-11-05 be-xu2.6.3 review (om-lltp): the backend wrote the
// verdict's summary as `did not confirm the other "comment" references`. The
// first inner quote closed the string early, so the bare word after it was
// where encoding/json stopped: "invalid character 'c' after object key:value
// pair". Escaping adds only backslashes, so the words and the findings are
// unchanged.
//
// A quote closes a string when what follows it, past whitespace, is a comma, a
// closing brace or bracket, a colon, or the end of the text; in an object, a
// quote starting the next key closes it too (the missing-comma shape
// repairSeparators repairs). Any other quote is written into prose and escaped
// (om-ejzr: `"."`, `""` and `"ls-" +` are prose). A quote that closed a value
// and was followed by a bare word reads the same as an inner quote; the escape
// is only kept if the repaired text parses (see repairVerdict).
//
// A document that already parses has no inner quote, so it comes back
// byte-identical with a count of zero.
func repairInnerQuotes(s string) (string, int) {
	var (
		b             = make([]byte, 0, len(s))
		escaped       int
		inString, esc bool
		// containers holds the '{' and '[' open outside a string.
		containers []byte
	)
	for i := 0; i < len(s); i++ {
		c := s[i]
		if !inString {
			switch c {
			case '"':
				inString = true
			case '{', '[':
				containers = append(containers, c)
			case '}', ']':
				containers = containers[:max(len(containers)-1, 0)]
			}
			b = append(b, c)
			continue
		}
		switch {
		case esc:
			esc = false
		case c == '\\':
			esc = true
		case c == '"' && proseFollows(s, i+1, len(containers) > 0 && containers[len(containers)-1] == '{'):
			b = append(b, '\\')
			escaped++
		case c == '"':
			inString = false
		}
		b = append(b, c)
	}
	return string(b), escaped
}

// proseFollows reports whether a quote followed by the bytes from i on is prose,
// not a closer: a comma, colon, closing brace or bracket, or the text's end
// closes it, and so does a key-starting quote when inObject is set.
func proseFollows(s string, i int, inObject bool) bool {
	i = skipWhite(s, i)
	if i == len(s) {
		return false
	}
	switch s[i] {
	case ',', ':', '}', ']':
		return false
	case '"':
		return inObject && !keyFollows(s, i)
	}
	return true
}

// keyFollows reports whether the quoted run at s[j] is followed by a colon.
func keyFollows(s string, j int) bool {
	for k := j + 1; k < len(s); k++ {
		if s[k] == '\\' {
			k++
		} else if s[k] == '"' {
			m := skipWhite(s, k+1)
			return m < len(s) && s[m] == ':'
		}
	}
	return false
}

// skipWhite returns the first index at or after i that is not JSON whitespace.
func skipWhite(s string, i int) int {
	for i < len(s) && (s[i] == ' ' || s[i] == '\t' || s[i] == '\n' || s[i] == '\r') {
		i++
	}
	return i
}

// repairInvalidEscapes returns s with every backslash inside a string value
// that begins no valid JSON escape doubled, and the number doubled. It exists
// because of gt-7za3ng (om-bfrl, 2026-11-29): a summary quoting a backslash
// before a backtick is not JSON, so an approve at 0.9 failed to parse. The
// doubled backslash keeps the characters the reviewer wrote. Valid escapes and
// bytes outside a string are left as written. A doubled backslash is never
// followed by a quote or a backslash, so the string boundaries the other scans
// read do not move.
func repairInvalidEscapes(s string) (string, int) {
	var (
		b        = make([]byte, 0, len(s))
		doubled  int
		inString bool
	)
	for i := 0; i < len(s); i++ {
		c := s[i]
		switch {
		case !inString:
			inString = c == '"'
		case c == '"':
			inString = false
		case c == '\\' && validEscapeAt(s, i):
			b = append(b, c, s[i+1])
			i++
			continue
		case c == '\\':
			b = append(b, '\\')
			doubled++
		}
		b = append(b, c)
	}
	return string(b), doubled
}

// validEscapeAt reports whether the backslash at s[i] begins a valid JSON
// escape: one of \" \\ \/ \b \f \n \r \t, or \u with four hex digits.
func validEscapeAt(s string, i int) bool {
	if i+1 >= len(s) {
		return false
	}
	switch s[i+1] {
	case '"', '\\', '/', 'b', 'f', 'n', 'r', 't':
		return true
	case 'u':
		_, err := strconv.ParseUint(s[i+2:min(i+6, len(s))], 16, 16)
		return i+6 <= len(s) && err == nil
	}
	return false
}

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

// The states repairSeparators tracks for the innermost container. They are
// enough to know, at every structural byte, whether a value has just
// completed and what may legally follow it; nothing else about the document
// matters to a separator repair.
const (
	stTopValue         = iota // nothing open yet: the document's value is due
	stTopAfterValue           // the document's value is complete
	stObjectKey               // in an object: a key or the closing brace is due
	stObjectColon             // in an object: the colon after a key is due
	stObjectValue             // in an object: a value is due
	stObjectAfterValue        // in an object: a separator or the closer is due
	stArrayValue              // in an array: a value or the closer is due
	stArrayAfterValue         // in an array: a separator or the closer is due
)

// sepFrame is one open container: what it is, and the state to resume in its
// parent when it closes. Only stTopValue, stObjectValue and stArrayValue ever
// push, so a resume state is always one of those three.
type sepFrame struct {
	object bool
	parent int
}

// separatorRepairs counts what repairSeparators changed.
type separatorRepairs struct {
	// inserted counts commas put back where a key began with no comma in
	// front of it — "invalid character '\"' after object key:value pair".
	inserted int
	// removed counts closing brackets taken out from inside an object —
	// "invalid character ']' after object key:value pair".
	removed int
}

// repairSeparators returns s with two malformed-separator shapes repaired,
// together with a count of each, or s untouched when the text is not the
// shape this understands.
//
// It exists because of the two shapes the daemon log names as unrepaired
// after om-a5c: gt-qaa5m failed at 05:30 on 2026-10-30 with "invalid
// character ']' after object key:value pair", gt-tpg0p.39 at 06:53 with
// "invalid character '\"' after object key:value pair". Both are one byte
// wrong in structure, and both leave a document whose braces balance, so
// extraction has already found it by the time this runs, and the verdict
// inside is the reviewer's own. Reading past the byte keeps that verdict;
// failing the parse costs a whole second review whose re-roll can turn the
// verdict the reviewer gave into a different one.
//
// What separates the two shapes is a position, not a character. In an object,
// once a value has completed, exactly two bytes may follow: a comma, or the
// closing brace. A ']' there is a closer that does not belong to this
// container — the object was written as if it were an array — and removing
// it leaves the object with the pair it already had. A '"' there is the next
// key, written without the comma in front of it, and inserting the comma
// leaves two members where the writer put two members. Every other comma,
// bracket and quote in the document is left alone: the scan knows whether it
// is inside a string (escapes included, so a `\"` run does not end one), and
// it knows which container it is in, so a bracket closing an array, or a
// quote opening a value after a colon, is structure it does not touch.
//
// The scan fails closed. Anything it cannot place — a closer that matches no
// open container, a value position holding a closer, a document that does not
// begin with a value — returns s unchanged with both counts zero, so a text
// this does not understand gets no edit at all rather than a partial one. The
// caller parses the result under the full verdict contract anyway, so a
// repair that changed nothing meaningful cannot reach a verdict; but an
// untouched text is what its error message describes, and that is worth
// keeping true for a document this was never written to fix.
//
// Trailing commas are the sibling repair and run first: repairTrailingCommas
// removes a comma sitting before a closer, and a shape carrying both slips —
// `{"a":1,]}` — only becomes one this scan can read after that comma is gone.
func repairSeparators(s string) (string, separatorRepairs) {
	var (
		out   = make([]byte, 0, len(s))
		stack []sepFrame
		state = stTopValue
		reps  separatorRepairs
	)
	// close pops the innermost container and resumes the state its parent is
	// in now that this value is complete. A closer with no container open, or
	// one that does not match it, is not a shape this repairs.
	closeContainer := func(c byte, wantObject bool) bool {
		if len(stack) == 0 || stack[len(stack)-1].object != wantObject {
			return false
		}
		top := stack[len(stack)-1]
		stack = stack[:len(stack)-1]
		out = append(out, c)
		switch top.parent {
		case stObjectValue:
			state = stObjectAfterValue
		case stArrayValue:
			state = stArrayAfterValue
		default:
			state = stTopAfterValue
		}
		return true
	}
	for i := 0; i < len(s); i++ {
		c := s[i]
		if c == ' ' || c == '\t' || c == '\n' || c == '\r' {
			out = append(out, c)
			continue
		}
		switch state {
		case stTopValue:
			switch c {
			case '"':
				j := stringEnd(s, i)
				out = append(out, s[i:j]...)
				i = j - 1
				state = stTopAfterValue
			case '{':
				stack = append(stack, sepFrame{object: true, parent: stTopValue})
				out = append(out, c)
				state = stObjectKey
			case '[':
				stack = append(stack, sepFrame{parent: stTopValue})
				out = append(out, c)
				state = stArrayValue
			case '}', ']':
				return s, separatorRepairs{}
			default:
				j := scalarEnd(s, i)
				out = append(out, s[i:j]...)
				i = j - 1
				state = stTopAfterValue
			}
		case stTopAfterValue:
			// Whatever follows a complete document is not this scan's to
			// place: extraction has already taken the one object out of the
			// output, so there is nothing after it that a repair could own.
			return s, separatorRepairs{}
		case stObjectKey:
			switch c {
			case '"':
				j := stringEnd(s, i)
				out = append(out, s[i:j]...)
				i = j - 1
				state = stObjectColon
			case '}':
				if !closeContainer(c, true) {
					return s, separatorRepairs{}
				}
			default:
				return s, separatorRepairs{}
			}
		case stObjectColon:
			if c != ':' {
				return s, separatorRepairs{}
			}
			out = append(out, c)
			state = stObjectValue
		case stObjectValue:
			switch c {
			case '"':
				j := stringEnd(s, i)
				out = append(out, s[i:j]...)
				i = j - 1
				state = stObjectAfterValue
			case '{':
				stack = append(stack, sepFrame{object: true, parent: stObjectValue})
				out = append(out, c)
				state = stObjectKey
			case '[':
				stack = append(stack, sepFrame{parent: stObjectValue})
				out = append(out, c)
				state = stArrayValue
			case '}', ']':
				return s, separatorRepairs{}
			default:
				j := scalarEnd(s, i)
				out = append(out, s[i:j]...)
				i = j - 1
				state = stObjectAfterValue
			}
		case stObjectAfterValue:
			switch c {
			case ',':
				out = append(out, c)
				state = stObjectKey
			case '}':
				if !closeContainer(c, true) {
					return s, separatorRepairs{}
				}
			case ']':
				// The repair: a closing bracket where this object's closer
				// belongs. It is dropped, and the value is still waiting for
				// what legitimately follows it.
				reps.removed++
			case '"':
				// The repair: a key where the separator belongs. The comma
				// goes in front of it, and the key is then read as any
				// other object key.
				reps.inserted++
				out = append(out, ',')
				j := stringEnd(s, i)
				out = append(out, s[i:j]...)
				i = j - 1
				state = stObjectColon
			default:
				return s, separatorRepairs{}
			}
		case stArrayValue:
			switch c {
			case '"':
				j := stringEnd(s, i)
				out = append(out, s[i:j]...)
				i = j - 1
				state = stArrayAfterValue
			case '{':
				stack = append(stack, sepFrame{object: true, parent: stArrayValue})
				out = append(out, c)
				state = stObjectKey
			case '[':
				stack = append(stack, sepFrame{parent: stArrayValue})
				out = append(out, c)
				state = stArrayValue
			case ']':
				if !closeContainer(c, false) {
					return s, separatorRepairs{}
				}
			default:
				j := scalarEnd(s, i)
				out = append(out, s[i:j]...)
				i = j - 1
				state = stArrayAfterValue
			}
		case stArrayAfterValue:
			switch c {
			case ',':
				out = append(out, c)
				state = stArrayValue
			case ']':
				if !closeContainer(c, false) {
					return s, separatorRepairs{}
				}
			default:
				// A missing comma between array elements is a third shape,
				// and not one of the two this repairs.
				return s, separatorRepairs{}
			}
		}
	}
	return string(out), reps
}

// stringEnd returns the index just past the closing quote of the JSON string
// that starts at s[i], which must be '"'. Escape runs are tracked, so the
// quote in `\"` does not end the string. An unterminated string returns
// len(s): the document is broken past this scan's reach, and the parse that
// follows rejects whatever it was given.
func stringEnd(s string, i int) int {
	esc := false
	for j := i + 1; j < len(s); j++ {
		switch {
		case esc:
			esc = false
		case s[j] == '\\':
			esc = true
		case s[j] == '"':
			return j + 1
		}
	}
	return len(s)
}

// scalarEnd returns the index just past the number, true, false or null that
// starts at s[i] — the run of bytes up to the next byte that can only be
// structure. Every byte that starts a container or a string, and every
// separator, ends the run: a scalar holds none of them, so the byte after one
// is where the scan has to look again, which is what lets a missing comma
// between a value and the next key be seen as a missing comma.
//
// It does not validate the token: a value the backend wrote as bare words
// (`"verdict":approve`) is a syntax error this repair has no business
// editing, and the parse that follows reports it.
func scalarEnd(s string, i int) int {
	for ; i < len(s); i++ {
		switch s[i] {
		case ' ', '\t', '\n', '\r', ',', ':', '}', ']', '{', '[', '"':
			return i
		}
	}
	return len(s)
}

// repairs is what one repair pass changed in a verdict document. It is what
// warnRepairedVerdict announces, so every count names a shape an operator can
// look for in the saved bytes.
type repairs struct {
	quotes   int // quotes written inside a string value and escaped
	escapes  int // backslashes inside a string value doubled: they began no valid escape
	commas   int // trailing commas removed before a closing brace or bracket
	inserted int // commas inserted between two members of an object
	brackets int // closing brackets removed from inside an object
}

func (r repairs) any() bool {
	return r.quotes > 0 || r.escapes > 0 || r.commas > 0 || r.inserted > 0 || r.brackets > 0
}

// repairVerdict is the one repair attempt Run makes on a document whose
// strict parse failed: it is offered only for a JSON syntax error, it edits
// only the punctuation shapes below, and it returns ok=false unless the
// repaired text parses under the same contract and schema validation as any
// other verdict.
//
// cause is the parse error the strict attempt returned, and it is what gates
// the repair. A document that parsed as JSON but broke the verdict schema — a
// missing score, an unknown verdict, an unclassified prior finding — has no
// punctuation for this to find: encoding/json stops at the first syntax
// error, so a comma or bracket this repair would change would already have
// ended the parse. The gate is therefore about saying what is repaired, not
// about protecting valid documents: neither scanner changes a document that
// parses.
//
// The four scans run in sequence. Inner quotes go first, because an
// unescaped quote in prose moves every string boundary after it, and the
// scans below read string boundaries. Invalid escapes come next, so a quote
// the first scan escaped is a valid escape the second leaves alone. Trailing
// commas follow, before the separator scan reads the pair they sit between
// (see repairSeparators). A scan that cannot place the text returns it
// unchanged.
func repairVerdict(text string, priorFindingIDs []string, cause error) (*verdict.Result, repairs, bool) {
	if !isJSONSyntaxError(cause) {
		return nil, repairs{}, false
	}
	quoted, quotes := repairInnerQuotes(text)
	escaped, escapes := repairInvalidEscapes(quoted)
	noTrailingCommas, commas := repairTrailingCommas(escaped)
	repaired, seps := repairSeparators(noTrailingCommas)
	rep := repairs{quotes: quotes, escapes: escapes, commas: commas, inserted: seps.inserted, brackets: seps.removed}
	if !rep.any() {
		return nil, repairs{}, false
	}
	res, err := parseVerdict(repaired, priorFindingIDs)
	if err != nil {
		// The repaired text does not parse either — another syntax error
		// sits behind the punctuation. The caller keeps the error it already
		// had from the strict attempt, which is the one that describes the
		// document as the backend wrote it; it then offers the backend one
		// re-ask for the verdict alone.
		return nil, repairs{}, false
	}
	return res, rep, true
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
// Each shape rep counts is announced separately, because each names something
// different to look for in the saved bytes: a comma the backend wrote after a
// collection's last member, a comma it left out between two members, or a
// bracket it closed an object with.
//
// raw is the output as Run parsed it — after unfencing — and so is the
// unparseable text, not the repaired text om accepted: the operator reading
// the file needs the bytes that failed, which are what makes the cause
// verifiable. See warnExtractedVerdict on why "raw" means the post-unfence
// buffer rather than stdout's bytes verbatim. file names the artifact, which
// Run varies between an answer and the re-ask for one.
func warnRepairedVerdict(dir string, raw []byte, rep repairs, file string) {
	if rep.quotes > 0 {
		fmt.Fprintf(os.Stderr, "om: repaired verdict: escaped %d unescaped %s written inside a string value\n",
			rep.quotes, plural(rep.quotes, "quote", "quotes"))
	}
	if rep.escapes > 0 {
		fmt.Fprintf(os.Stderr, "om: repaired verdict: doubled %d %s inside a string value that began no valid JSON escape\n",
			rep.escapes, plural(rep.escapes, "backslash", "backslashes"))
	}
	if rep.commas > 0 {
		fmt.Fprintf(os.Stderr, "om: repaired verdict: removed %d trailing %s before a closing brace or bracket\n",
			rep.commas, plural(rep.commas, "comma", "commas"))
	}
	if rep.inserted > 0 {
		fmt.Fprintf(os.Stderr, "om: repaired verdict: inserted %d missing %s after a value where the next key began\n",
			rep.inserted, plural(rep.inserted, "comma", "commas"))
	}
	if rep.brackets > 0 {
		fmt.Fprintf(os.Stderr, "om: repaired verdict: removed %d stray closing %s after an object's value\n",
			rep.brackets, plural(rep.brackets, "bracket", "brackets"))
	}
	path := rawStdoutPath(dir, file)
	if err := saveRawStdout(dir, file, raw); err != nil {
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
// bytes to that name (extraction and the punctuation repair both save as
// they announce), so that the artifact is named once per run rather than
// once per repair. file is that name.
func warnRepairedLines(dir string, res *verdict.Result, raw []byte, saved bool, file string) {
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
	path := rawStdoutPath(dir, file)
	if err := saveRawStdout(dir, file, raw); err != nil {
		fmt.Fprintf(os.Stderr, "om: saving backend output to %s: %v\n", path, err)
		return
	}
	fmt.Fprintf(os.Stderr, "om: backend output saved to %s\n", path)
}

// plural picks the singular or the plural of a counted noun, so an
// announcement reads "1 comma" and "3 commas" without the caller repeating
// the choice for every shape it reports.
func plural(n int, one, many string) string {
	if n == 1 {
		return one
	}
	return many
}
