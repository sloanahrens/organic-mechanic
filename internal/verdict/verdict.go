// Package verdict defines om's review verdict schema — the JSON contract
// emitted by `om review` — plus validation and threshold-based derivation.
// One member is read loosely rather than enforced: a finding's "line", which
// a reviewer with no single line to name fills with a symbol instead of a
// number (see readLine).
package verdict

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strconv"
	"strings"
)

// Severity classifies how serious a finding is.
type Severity string

const (
	SeverityCritical Severity = "critical"
	SeverityMajor    Severity = "major"
	SeverityMinor    Severity = "minor"
	SeverityInfo     Severity = "info"
)

// Decision is the overall review outcome.
type Decision string

const (
	Approve        Decision = "approve"
	RequestChanges Decision = "request_changes"
)

// Class names the kind of work a finding asks for; the strings are shared with gastown.
type Class string

const (
	ClassBehaviour   Class = "behaviour"
	ClassDesign      Class = "design"
	ClassMissingTest Class = "missing_test"
	ClassTestStyle   Class = "test_style"
	ClassComment     Class = "comment"
	ClassProcess     Class = "process"
)

// Valid reports whether c is one of the six classes; the empty class is not.
func (c Class) Valid() bool {
	switch c {
	case ClassBehaviour, ClassDesign, ClassMissingTest, ClassTestStyle, ClassComment, ClassProcess:
		return true
	}
	return false
}

// UnmarshalJSON keeps a string that names a class and reads any other JSON
// value as none, so no class value rejects the verdict.
func (c *Class) UnmarshalJSON(b []byte) error {
	var s string
	if json.Unmarshal(b, &s) == nil && Class(s).Valid() {
		*c = Class(s)
	} else {
		*c = ""
	}
	return nil
}

// DefaultThreshold is the score at or above which a review approves,
// unless overridden by config.
const DefaultThreshold = 0.60

// Finding is one located issue raised by the reviewer. Line is optional;
// zero means the finding is not tied to a specific line, and a value the
// reviewer wrote there that is not an integer is read rather than rejected —
// see readLine. ID is never read from backend output — Parse always derives
// it from Path and Title (see findingID) so the same finding gets the same id
// across review runs, letting a resubmit's --prior-findings name exactly
// which one it means. Two findings sharing a path and title within the same
// verdict (e.g. the same rule flagged at two different lines) get
// disambiguated with a "-2", "-3", ... suffix — see disambiguateFindingIDs —
// so that om's own findings array is always valid --prior-findings input.
type Finding struct {
	ID       string   `json:"id"`
	PriorID  string   `json:"prior_id,omitempty"` // a prior finding this one re-reports, see AdoptPriorIDs
	Severity Severity `json:"severity"`
	Path     string   `json:"path"`
	Line     int      `json:"line,omitempty"`
	Title    string   `json:"title"`
	Detail   string   `json:"detail"`

	// Class is the kind of work asked for; an absent or unknown one reads as "".
	Class Class `json:"class,omitempty"`

	// lineRead is what om read past in the "line" member — the reviewer's
	// own text, when that member was present and not an integer — and nil
	// for a finding whose line was an integer or absent. It is unexported
	// because it is not part of the verdict document: Parse turns it into
	// the location note on Detail and the count in Result.LineRepairs, and
	// nothing outside this package carries it.
	lineRead *lineRead
}

// lineRead is one "line" member om read rather than decoded as an int: what
// the reviewer actually wrote there, and whether om read an integer out of
// it. readLine returns it, and the finding holds it until Parse has used it.
type lineRead struct {
	text   string // the reviewer's own text: "granted()", "1.5", "null"
	quoted bool   // written as a quoted number; read as the integer it names
}

// readLine reads a finding's "line" member and returns the line number it
// yielded, together with a record of the reviewer's own text when the member
// was present and not a plain integer. A nil record means an integer — or an
// absent member: nothing was read past, and nothing is owed to the reader.
//
// This is the one member om reads this way, and the failure om-3mn is filed
// for is why. On 2026-10-08 a deep review of a 400-line shell script ended in
//
//	om: execution error: backend: malformed output (4879 bytes): verdict:
//	parse: json: cannot unmarshal string into Go struct field
//	Result.findings.1.line of type int
//
// because a reviewer with no single line to name writes a symbolic location
// instead: "line": "granted()", "line": "make_key / cleanup", "line":
// "Preflight: sudo -v && SUDO_OK=yes". The verdict was otherwise valid and
// approved the change. Failing the whole review over that costs a landing —
// the landing worker's retry is an independent re-roll, so the verdict it
// replaces is not the one the reviewer gave — and buys nothing: which line a
// finding sits on is not what the review was about.
//
// So the member is read, never enforced. An integer is the line. A numeric
// string such as "1" is read as the integer it names: quoting a number is
// the same slip of the pen that writes a symbol in the field, and the value
// is unambiguous. Anything else — a symbol, a float, the JSON null — is read
// as no line (0, which the schema's omitempty already drops), and the
// reviewer's text is kept in the finding's detail as a location note, so
// what the reviewer located is not lost with the field that could not hold
// it; a string with no text in it is the one value that owes the detail
// nothing, and it is read as no line like an absent member. Only "line" is
// read this way: a bad score, verdict or severity still fails the verdict as
// it did before, and a negative integer is still rejected by Validate.
func readLine(raw json.RawMessage) (int, *lineRead) {
	if len(raw) == 0 {
		return 0, nil
	}
	if raw[0] == '"' {
		var s string
		if err := json.Unmarshal(raw, &s); err != nil {
			// Unreachable for a document that got this far: the member's
			// bytes had to be valid JSON for the decode to have reached
			// this field at all.
			return 0, &lineRead{text: string(raw)}
		}
		if n, err := strconv.Atoi(s); err == nil {
			return n, &lineRead{text: s, quoted: true}
		}
		if s == "" {
			// An empty string is the one value with no text of its own:
			// it says there is no line here, which is what om reads it as,
			// so there is nothing to keep and nothing to report.
			return 0, nil
		}
		return 0, &lineRead{text: s}
	}
	if n, err := strconv.Atoi(string(raw)); err == nil {
		return n, nil
	}
	return 0, &lineRead{text: string(raw)}
}

// withLocation appends the reviewer's own text for a line that is not a line
// number to a finding's detail, as "(location: <text>)". Parse does this
// after Validate has run rather than during the decode, so the note can
// never stand in for a detail the reviewer left out: a finding with no
// detail still fails as it always has.
func withLocation(detail, text string) string {
	return detail + " (location: " + text + ")"
}

// UnmarshalJSON decodes a finding from the reviewer's document, reading
// "line" through readLine instead of decoding it as an int. Every other
// member decodes strictly, exactly as the schema declares it.
func (f *Finding) UnmarshalJSON(data []byte) error {
	// The alias drops this method so the rest of the struct decodes into it
	// the usual way. Its Line field is dropped in favor of the raw one
	// declared beside it: encoding/json keeps the shallower of two fields
	// sharing a name, and the embedded alias is the deeper. So readLine is
	// the only reader of that member, and the int it is declared as never
	// sees the reviewer's bytes.
	type finding Finding
	var raw struct {
		finding
		Line json.RawMessage `json:"line"`
	}
	if err := json.Unmarshal(data, &raw); err != nil {
		return err
	}
	*f = Finding(raw.finding)
	f.Line, f.lineRead = readLine(raw.Line)
	return nil
}

// findingID derives a stable identifier for a finding from its path and
// title: the first 12 hex characters of sha256(path|title). Two findings
// with the same path and title (across separate review runs, e.g. a
// resubmit) get the same id; a different title yields a different id.
func findingID(path, title string) string {
	sum := sha256.Sum256([]byte(path + "|" + title))
	return hex.EncodeToString(sum[:])[:12]
}

// disambiguateFindingIDs appends a per-verdict ordinal to every finding
// after the first sharing a base id, so that two findings with the same
// path and title never collide within one verdict's findings array.
// validatePriorFindings rejects duplicate ids outright, so an undisambiguated
// collision would make every resubmit of such a review fail closed with no
// way out short of hand-editing the carried-over file. The first occurrence
// keeps its bare hash id — preserving findingID's cross-run stability for
// the common case of one finding per path+title — and only later
// occurrences in the same verdict take on a "-2", "-3", ... suffix, so a
// resubmit still recognizes the non-colliding findings it already knows.
func disambiguateFindingIDs(findings []Finding) {
	seen := make(map[string]int, len(findings))
	for i := range findings {
		base := findings[i].ID
		seen[base]++
		if n := seen[base]; n > 1 {
			findings[i].ID = fmt.Sprintf("%s-%d", base, n)
		}
	}
}

// PriorFinding is one entry from an --prior-findings input file: an
// earlier rejection finding the current review is asked to classify.
type PriorFinding struct {
	ID       string   `json:"id"`
	Severity Severity `json:"severity"`
	Path     string   `json:"path"`
	Line     int      `json:"line,omitempty"`
	Title    string   `json:"title"`
	Attempt  int      `json:"attempt,omitempty"`
}

// UnmarshalJSON decodes a prior finding the way Finding.UnmarshalJSON decodes
// a finding: "line" is read through readLine rather than decoded as an int,
// so a --prior-findings file carrying a symbolic location in that field is
// read rather than rejected outright. A prior finding has no detail to keep
// that text in, so here the text is dropped and only the line's absence is
// carried — see readLine on why the field is not enforced in either place.
func (p *PriorFinding) UnmarshalJSON(data []byte) error {
	type priorFinding PriorFinding
	var raw struct {
		priorFinding
		Line json.RawMessage `json:"line"`
	}
	if err := json.Unmarshal(data, &raw); err != nil {
		return err
	}
	*p = PriorFinding(raw.priorFinding)
	p.Line, _ = readLine(raw.Line)
	return nil
}

// PriorFindingsSummary classifies every id from an --prior-findings input
// against the current review: still open, fixed, or reintroduced after
// appearing fixed. Present on Result only when the review was given prior
// findings to classify.
type PriorFindingsSummary struct {
	Resolved   []string `json:"resolved"`
	Unresolved []string `json:"unresolved"`
	Regressed  []string `json:"regressed"`
	// Accepted: still holds, but the work item accepts it; see CheckAccepted.
	Accepted []AcceptedFinding `json:"accepted,omitempty"`
}

// AcceptedFinding is one accepted entry: a prior finding's id and the work item quote.
type AcceptedFinding struct {
	ID    string `json:"id"`
	Quote string `json:"quote"`
}

// LineRepairs counts the "line" members Parse read rather than enforced —
// see readLine. It is a parse diagnostic, not part of the verdict document,
// and the Result field carrying it never reaches JSON. backend.Run reads it
// to say on stderr what om did with a verdict it accepted anyway, and to
// leave the reviewer's own output behind, the same way it announces the
// trailing-comma repair.
type LineRepairs struct {
	// Quoted counts lines the reviewer wrote as a numeric string ("12"),
	// each read as the integer it names.
	Quoted int
	// Located counts lines written as anything else — a symbol, a float,
	// the JSON null — each read as no line, with the reviewer's text kept
	// in that finding's detail as "(location: <text>)".
	Located int
}

// Result is the full verdict document.
type Result struct {
	Score   float64  `json:"score"`
	Verdict Decision `json:"verdict"`
	Summary string   `json:"summary"`

	// Bead is the work item the caller said this review belongs to (om's
	// --bead flag), echoed so a gate can tie a verdict to its bead without
	// out-of-band bookkeeping. It is metadata and nothing more: never
	// consulted by Derive, never read from the backend's output — cli.go
	// assigns it after the backend returns, overwriting whatever a reviewer
	// wrote there.
	Bead string `json:"bead,omitempty"`

	Findings      []Finding             `json:"findings"`
	PriorFindings *PriorFindingsSummary `json:"prior_findings,omitempty"`

	// LineRepairs is set when Parse read past a "line" the reviewer did not
	// write as an integer, and nil when every finding's line was an integer
	// or absent. Nothing in the document is derived from it: it is there so
	// the caller can report the read, and json:"-" keeps it out of om's own
	// output, whose schema this does not change.
	LineRepairs *LineRepairs `json:"-"`

	// UnknownPriorRefs lists the prior-finding ids the reviewer classified
	// that it was not given, in prior_findings order and without repeats.
	// It is written as prior_findings_unknown (overwriting any the reviewer
	// wrote) and omitted when empty; backend.Run reports each id on stderr.
	// The classification om emits holds only the ids it was given — the
	// unknown ones are dropped from their bucket — so a reviewer citing an
	// id from memory costs a warning, not the verdict.
	UnknownPriorRefs []string `json:"prior_findings_unknown,omitempty"`

	// PriorFindingsOmitted is set when the review was given prior findings
	// and the response carried no prior_findings member at all, so om filled
	// the classification itself: every given id recorded unresolved. Written
	// as prior_findings_omitted, omitted when false, overwriting any the
	// reviewer wrote; backend.Run reports the fill on stderr. Filling every
	// id unresolved is the reading that can never approve work by omission,
	// and failing the run over it cost a cycle (gt-b9j3o.6, om-sv4).
	PriorFindingsOmitted bool `json:"prior_findings_omitted,omitempty"`

	// PriorFindingsFilled lists the given ids a classification left out, each
	// recorded unresolved (never resolved); omitted when empty. nil when none.
	PriorFindingsFilled []string `json:"prior_findings_filled,omitempty"`

	// ReviewerSupplied names the prior-finding members the reviewer wrote
	// (prior_findings_omitted, prior_findings_filled, prior_findings_unknown),
	// in that order. Parse ignores their values whatever their JSON type, so
	// the document carries only om's own. json:"-" keeps the list out of the
	// document; backend.Run reports it on stderr.
	ReviewerSupplied []string `json:"-"`

	// FindingsOmitted is set when the response carried no "findings" member,
	// or carried it as null: Parse reads either as an empty list, which is
	// indistinguishable from a reviewer writing "findings": []. Only an array
	// the reviewer wrote says there is nothing to report; an absent member is
	// a reply that never said so (a truncated or malformed answer that still
	// parsed). A --followup review is decided by the score when it is set,
	// since DeriveFollowup approves an empty list whatever the score
	// (om-ujoq). It never reaches the JSON.
	FindingsOmitted bool `json:"-"`
}

// derivedTitleRunes caps a title derived from a finding's detail.
const derivedTitleRunes = 80

// fillMissingTitles gives every minor or info finding that arrived without a
// title the first line of its detail, cut to derivedTitleRunes runes. Parse
// runs it before Validate and before deriving ids, so the id comes from the
// filled title. A major or critical finding without a title still fails: one
// that scores must say what it is about. So does a finding whose detail yields
// no first line — no detail, or only whitespace — because a title of spaces is
// not a title.
//
// A complete approve verdict was discarded over an untitled minor on
// 2026-11-26 (gt-ppcl1g): a minor never takes a landing down on its own, so
// the verdict is worth more than the refusal.
func fillMissingTitles(findings []Finding) {
	for i := range findings {
		f := &findings[i]
		if f.Title != "" {
			continue
		}
		if f.Severity != SeverityMinor && f.Severity != SeverityInfo {
			continue
		}
		line, _, _ := strings.Cut(f.Detail, "\n")
		line = strings.TrimSpace(line)
		if runes := []rune(line); len(runes) > derivedTitleRunes {
			line = string(runes[:derivedTitleRunes])
		}
		f.Title = line
	}
}

// noFilePath is the path of a finding the reviewer gave none (om-izhk).
const noFilePath = "(no file)"

// fillMissingPaths gives a finding with an empty or blank path noFilePath at
// any severity: a path says where, not how bad, so it never blocks scoring.
func fillMissingPaths(findings []Finding) {
	for i := range findings {
		if strings.TrimSpace(findings[i].Path) == "" {
			findings[i].Path = noFilePath
		}
	}
}

// Parse unmarshals a verdict document and validates it against the schema.
func Parse(data []byte) (*Result, error) {
	// Score needs a presence probe: 0.0 is a valid score, so a plain
	// float64 cannot distinguish "missing" from "zero". Findings needs one
	// too: a missing member decodes to an empty slice just like an explicit
	// empty array, so the raw member is read here to carry that difference on
	// Result.FindingsOmitted.
	var probe struct {
		Score    *float64        `json:"score"`
		Findings json.RawMessage `json:"findings"`
	}
	if err := json.Unmarshal(data, &probe); err != nil {
		return nil, fmt.Errorf("verdict: parse: %w", err)
	}
	if probe.Score == nil {
		return nil, errors.New("verdict: score is required")
	}
	findingsKey := bytes.TrimSpace(probe.Findings)
	// The three prior-finding members are om's own. They are read raw here, so
	// a reviewer's value of any JSON type is accepted and never decoded into
	// the typed fields, where a wrong type would fail the whole parse.
	var r Result
	var in struct {
		*Result
		PriorFindings json.RawMessage `json:"prior_findings"`

		Omitted json.RawMessage `json:"prior_findings_omitted"`
		Filled  json.RawMessage `json:"prior_findings_filled"`
		Unknown json.RawMessage `json:"prior_findings_unknown"`
	}
	in.Result = &r
	if err := json.Unmarshal(data, &in); err != nil {
		return nil, fmt.Errorf("verdict: parse: %w", err)
	}
	var err error
	if r.PriorFindings, err = readPriorFindings(in.PriorFindings); err != nil {
		return nil, fmt.Errorf("verdict: parse: %w", err)
	}
	for _, m := range []struct {
		name string
		raw  json.RawMessage
	}{
		{"prior_findings_omitted", in.Omitted},
		{"prior_findings_filled", in.Filled},
		{"prior_findings_unknown", in.Unknown},
	} {
		if m.raw != nil {
			r.ReviewerSupplied = append(r.ReviewerSupplied, m.name)
		}
	}
	// Only a "findings" member that is a JSON array is the reviewer stating
	// there are no findings; an absent or null member is a reply that never
	// made the statement. A non-array value cannot reach here: the decode
	// above rejects it.
	r.FindingsOmitted = len(findingsKey) == 0 || findingsKey[0] != '['
	fillMissingPaths(r.Findings)
	fillMissingTitles(r.Findings)
	if err := r.Validate(); err != nil {
		return nil, err
	}
	// The "line" members Finding.UnmarshalJSON read past become a location
	// note on the finding's detail, and a count the caller can report. This
	// runs after Validate on purpose: the note is the reviewer's own text,
	// and appending it any earlier would let it satisfy the required-detail
	// rule for a finding whose detail was never written.
	var repairs LineRepairs
	for i := range r.Findings {
		read := r.Findings[i].lineRead
		if read == nil {
			continue
		}
		if read.quoted {
			repairs.Quoted++
			continue
		}
		repairs.Located++
		r.Findings[i].Detail = withLocation(r.Findings[i].Detail, read.text)
	}
	if repairs != (LineRepairs{}) {
		r.LineRepairs = &repairs
	}
	for i := range r.Findings {
		r.Findings[i].ID = findingID(r.Findings[i].Path, r.Findings[i].Title)
	}
	disambiguateFindingIDs(r.Findings)
	return &r, nil
}

// readPriorFindings decodes the prior_findings member: nil when absent or
// null, else a summary whose three buckets are never nil. It is the one
// reader of the member for Parse and ReclassifyPriorFindings.
func readPriorFindings(raw json.RawMessage) (*PriorFindingsSummary, error) {
	raw = bytes.TrimSpace(raw)
	if len(raw) == 0 || bytes.Equal(raw, []byte("null")) {
		return nil, nil
	}
	var p PriorFindingsSummary
	if err := json.Unmarshal(raw, &p); err != nil {
		return nil, err
	}
	for _, b := range []*[]string{&p.Resolved, &p.Unresolved, &p.Regressed} {
		if *b == nil {
			*b = []string{}
		}
	}
	return &p, nil
}

// ApplyReworkRound applies om's rework-round rule to r: a finding the prior
// round did not raise is new to this round, and a new finding that is not
// major or critical is reported at severity info — listed for the author,
// never scored. Call it when the review was handed at least one prior
// finding (round 2 of the same work, whether the previous round rejected the
// head or approved it); an empty prior list is round 1, where every finding
// is new by construction and the rule does not exist, so it is a no-op.
//
// Why the rule exists. In om's own stored verdicts the majors decide the
// verdict and each minor costs about 0.02, while a re-review of a diff that
// is already free of majors raises a fresh batch of about five minors every
// round (gt-hcbft 6, 6, 3; gt-icmdq 6, 6, 5; gt-t9w60 6, 6): a rework round
// that scores them sits at 0.76-0.78 against a 0.8 bar round after round,
// monotone but slow enough that the three-attempt cap escalates work that is
// in fact converging (om-b1h). So a rework round is scored on what is still
// open: the prior findings left unresolved or regressed, plus any new major
// or critical finding. A prior finding stays scored whatever its severity —
// an unfixed minor is outstanding work, not a fresh observation.
//
// The score itself is never recomputed here: it is the reviewer's number,
// and om only tells the reviewer (in the prompt) what a rework round weighs.
// What om owns, and what this applies, is the severity the verdict reports:
// a reviewer that scores by the rule but still writes the new minor as
// "minor" would otherwise emit a document whose findings contradict its
// score. Nothing else about the finding changes — the detail, the path and
// the line are the reviewer's own — and the prior_findings classification is
// untouched, so every id from the input is still reported in exactly one
// bucket (ParseWithPriorFindings enforces that; nothing is dropped here).
func (r *Result) ApplyReworkRound(prior []PriorFinding) {
	if len(prior) == 0 {
		return
	}
	for i := range r.Findings {
		if matchesPriorFinding(r.Findings[i], prior) {
			continue
		}
		if r.Findings[i].Severity == SeverityMinor {
			r.Findings[i].Severity = SeverityInfo
		}
	}
}

// AdoptPriorIDs gives a finding the id its PriorID names when that prior finding
// is still open and no other finding holds it. Any other PriorID keeps the
// finding's own id, and a line naming both ids is returned for the caller.
func (r *Result) AdoptPriorIDs() (ignored []string) {
	open := func(id string) bool {
		p := r.PriorFindings
		return p != nil && (slices.Contains(p.Unresolved, id) || slices.Contains(p.Regressed, id))
	}
	for i := range r.Findings {
		f := &r.Findings[i]
		switch {
		case f.PriorID == "" || f.PriorID == f.ID:
		case open(f.PriorID) && !slices.ContainsFunc(r.Findings, func(o Finding) bool { return o.ID == f.PriorID }):
			f.ID = f.PriorID
		default:
			ignored = append(ignored, "finding "+f.ID+" keeps its own id: prior_id "+f.PriorID+" is not open or is held by another finding")
		}
	}
	return ignored
}

// matchesPriorFinding reports whether f is one of the prior findings: either
// the id om derives for a finding (findingID, the fingerprint a resubmit
// names it by) or, failing that, the path and title that id is derived from.
//
// The fallback is what carries a finding across an id change. The id a
// verdict emits is derived, not carried: a prior finding whose title was
// reworded, or the second of two findings that shared a path and title in
// the earlier round (whose id took a "-2" suffix), would match no id at all,
// and reading that as "new" would let a rework round quietly re-score a
// finding it has already charged the author for. Matching on the id first
// keeps a finding's identity when the path or title moved under it.
//
// Only a finding that matches nothing here is new; a prior finding that
// matches no current finding is not this function's business — it is
// classified resolved, unresolved or regressed by the reviewer, and the
// completeness check requires it to appear in one of those buckets.
func matchesPriorFinding(f Finding, prior []PriorFinding) bool {
	for _, p := range prior {
		if f.ID != "" && p.ID != "" && f.ID == p.ID {
			return true
		}
		if f.Path == p.Path && f.Title == p.Title {
			return true
		}
	}
	return false
}

// ParseWithPriorFindings behaves like Parse but additionally requires
// PriorFindings to be complete: every id in priorIDs goes in exactly one
// bucket, and an id in two buckets fails the run. Call it when the review was
// given --prior-findings. An id left out is filled unresolved and reported on
// Result.PriorFindingsFilled, never resolved.
//
// A response carrying no prior_findings member at all is filled instead:
// every id in priorIDs is recorded unresolved and Result.PriorFindingsOmitted
// is set, so the caller reports the fill rather than failing over work whose
// review is otherwise complete. The reviewer omitted the classification on a
// verdict that otherwise stands, and failing there cost the landing worker a
// whole review cycle with no verdict at all (gt-b9j3o.6, om-sv4). Unresolved
// is the fill because it is the only bucket a missing answer supports: an id
// om was told nothing about can never read as fixed.
//
// An id outside priorIDs is a different mistake: the reviewer cited a
// finding it was not shown, which is a loose reference rather than a broken
// contract. It is dropped from its bucket and recorded on
// Result.UnknownPriorRefs, and the verdict still stands — failing the run
// there left the landing worker with no verdict at all on a green merged
// tree (gt-b9j3o.10 round 3, om-j82).
func ParseWithPriorFindings(data []byte, priorIDs []string) (*Result, error) {
	r, err := Parse(data)
	if err != nil {
		return nil, err
	}
	// No ids means nothing was asked for — the empty --prior-findings file
	// that is equivalent to round 1 — so Parse's contract is the whole one.
	if len(priorIDs) == 0 {
		return r, nil
	}
	if r.PriorFindings == nil {
		r.PriorFindings = &PriorFindingsSummary{
			Resolved:  []string{},
			Regressed: []string{},
		}
		r.PriorFindingsOmitted = true
	}
	unknown, filled, _, err := r.PriorFindings.validate(priorIDs)
	if err != nil {
		return nil, err
	}
	r.UnknownPriorRefs = unknown
	r.PriorFindingsFilled = filled
	return r, nil
}

// ReclassifyPriorFindings replaces r's PriorFindings, PriorFindingsOmitted,
// PriorFindingsFilled and UnknownPriorRefs with the prior_findings member of
// answer, under ParseWithPriorFindings' rules. No other field changes; an
// answer with no valid classification of ids errors and leaves r as it was.
func (r *Result) ReclassifyPriorFindings(answer string, ids []string) error {
	var in map[string]json.RawMessage
	if err := json.Unmarshal([]byte(answer), &in); err != nil {
		return fmt.Errorf("verdict: reclassify prior findings: %w", err)
	}
	raw := bytes.TrimSpace(in["prior_findings"])
	if len(raw) == 0 || bytes.Equal(raw, []byte("null")) {
		return errors.New("verdict: reclassify prior findings: answer has no prior_findings member")
	}
	p, err := readPriorFindings(raw)
	if err != nil {
		return fmt.Errorf("verdict: reclassify prior findings: %w", err)
	}
	unknown, filled, classified, err := p.validate(ids)
	if err != nil {
		return err
	}
	if !classified {
		return errors.New("verdict: reclassify prior findings: classification names none of the given ids")
	}
	r.PriorFindings, r.PriorFindingsOmitted, r.PriorFindingsFilled, r.UnknownPriorRefs = p, false, filled, unknown
	return nil
}

// validate checks that resolved/unresolved/regressed/accepted together classify
// priorIDs: no id appears in two buckets. An id in no bucket is appended to
// Unresolved and returned in priorIDs order; an id outside priorIDs is removed
// from its bucket and returned, in first-seen order and without repeats. The
// caller records both; neither is an error — see ParseWithPriorFindings.
// classified reports whether any given id appeared in a bucket before the fill.
func (p *PriorFindingsSummary) validate(priorIDs []string) (unknown, filled []string, classified bool, err error) {
	want := make(map[string]bool, len(priorIDs))
	for _, id := range priorIDs {
		want[id] = true
	}
	type bucket struct {
		name string
		ids  *[]string
	}
	// Accepted entries are classified by id, like the buckets; the entries whose
	// ids survive are kept after the loop.
	accepted := make([]string, 0, len(p.Accepted))
	for _, a := range p.Accepted {
		accepted = append(accepted, a.ID)
	}
	buckets := []bucket{
		{"resolved", &p.Resolved},
		{"unresolved", &p.Unresolved},
		{"regressed", &p.Regressed},
		{"accepted", &accepted},
	}
	seenIn := make(map[string]string, len(want))
	unknownSeen := make(map[string]bool)
	for _, b := range buckets {
		kept := (*b.ids)[:0]
		for _, id := range *b.ids {
			if prev, ok := seenIn[id]; ok {
				return nil, nil, false, fmt.Errorf("verdict: prior_findings: id %q classified in both %q and %q", id, prev, b.name)
			}
			if !want[id] {
				if !unknownSeen[id] {
					unknownSeen[id] = true
					unknown = append(unknown, id)
				}
				continue
			}
			seenIn[id] = b.name
			kept = append(kept, id)
		}
		*b.ids = kept
	}
	kept := p.Accepted[:0]
	for _, a := range p.Accepted {
		if slices.Contains(accepted, a.ID) {
			kept = append(kept, a)
		}
	}
	p.Accepted = kept
	classified = len(seenIn) > 0
	for _, id := range priorIDs {
		if _, ok := seenIn[id]; !ok {
			seenIn[id] = "unresolved"
			p.Unresolved = append(p.Unresolved, id)
			filled = append(filled, id)
		}
	}
	return unknown, filled, classified, nil
}

// Validate checks the result against the schema rules: score within
// [0.0, 1.0], verdict and severity enums, and required fields.
func (r *Result) Validate() error {
	if !(r.Score >= 0 && r.Score <= 1) {
		return fmt.Errorf("verdict: score %v out of range [0.0, 1.0]", r.Score)
	}
	switch r.Verdict {
	case Approve, RequestChanges:
	default:
		return fmt.Errorf("verdict: verdict %q must be %q or %q", r.Verdict, Approve, RequestChanges)
	}
	if r.Summary == "" {
		return errors.New("verdict: summary is required")
	}
	for i, f := range r.Findings {
		switch f.Severity {
		case SeverityCritical, SeverityMajor, SeverityMinor, SeverityInfo:
		default:
			return fmt.Errorf("verdict: findings[%d]: invalid severity %q", i, f.Severity)
		}
		if f.Path == "" {
			return fmt.Errorf("verdict: findings[%d]: path is required", i)
		}
		if f.Title == "" {
			return fmt.Errorf("verdict: findings[%d]: title is required", i)
		}
		if f.Detail == "" {
			return fmt.Errorf("verdict: findings[%d]: detail is required", i)
		}
		if f.Line < 0 {
			return fmt.Errorf("verdict: findings[%d]: line %d must not be negative", i, f.Line)
		}
	}
	return nil
}

// Derive maps a score to a decision: score >= threshold approves.
func Derive(score, threshold float64) Decision {
	if score >= threshold {
		return Approve
	}
	return RequestChanges
}

// DeriveFollowup is the decision for the fix of a follow-up bead. Such a fix
// is a nit fix, so a review carrying only minor and info findings — an empty
// list included — approves whatever the score: the findings it answers were
// not worth a second trip through the gate. Any other finding hands the
// decision back to Derive, as does a severity this package does not know:
// the follow-up exemption does not apply to it.
func DeriveFollowup(score, threshold float64, findings []Finding) Decision {
	for _, f := range findings {
		switch f.Severity {
		case SeverityMinor, SeverityInfo:
			// A nit does not hold a follow-up fix back.
		default:
			return Derive(score, threshold)
		}
	}
	return Approve
}

// DeriveReworkRound is the decision for a rework round: given at least one
// prior finding, it approves when no major or critical finding is open,
// whatever the score, and requests changes when one is. Open means a verdict
// finding at any severity other than minor or info after ApplyReworkRound,
// symclaim and ApplyClassRule, or a prior finding of that severity not
// classified resolved or accepted (unresolved, regressed, unclassified or
// missing classification). Omitted findings follow the score, as DeriveFollowup does.
func (r *Result) DeriveReworkRound(threshold float64, prior []PriorFinding) Decision {
	if r.FindingsOmitted {
		return Derive(r.Score, threshold)
	}
	for _, f := range r.Findings {
		if severityOpen(f.Severity) {
			return RequestChanges
		}
	}
	for _, p := range prior {
		if severityOpen(p.Severity) && !r.closed(p.ID) {
			return RequestChanges
		}
	}
	return Approve
}

// closed reports whether the prior finding id is classified resolved or accepted.
func (r *Result) closed(id string) bool {
	p := r.PriorFindings
	return p != nil && (slices.Contains(p.Resolved, id) || slices.ContainsFunc(p.Accepted, func(a AcceptedFinding) bool { return a.ID == id }))
}

// severityOpen: minor and info are closed; every other severity, including
// one this package does not know, is open.
func severityOpen(s Severity) bool {
	return s != SeverityMinor && s != SeverityInfo
}

// SeverityWeight is the share of the score one finding of this severity takes
// away — and so the credit the score gains back when om withdraws that
// finding (om-uen). The three scored values are set by what the default bar
// makes of one such finding on an otherwise clean change: a critical takes the
// whole score, a major takes half so a single major leaves 0.50, under the
// 0.60 bar (a major blocks a landing), and a minor takes 0.15 so a single
// minor still passes. Info costs nothing.
func SeverityWeight(s Severity) float64 {
	switch s {
	case SeverityCritical:
		return 1
	case SeverityMajor:
		return 0.5
	case SeverityMinor:
		return 0.15
	}
	return 0
}

// Ceiling is the highest score a review carrying these findings may be
// scored: one less the weight of the most severe of them. A critical floors
// it, a major holds it under the default bar, and findings om does not score
// leave it at a clean 1.
func Ceiling(findings []Finding) float64 {
	ceiling := 1.0
	for _, f := range findings {
		if w := SeverityWeight(f.Severity); w > 1-ceiling {
			ceiling = 1 - w
		}
	}
	return ceiling
}

// Credited returns the score a review is judged on once om has withdrawn the
// findings it lowered. withdrawn holds the severity each lowered finding
// carried: the reviewer's score is its judgment about the change, and om
// struck part of what it weighed, so the score gains back what those findings
// took. The credit never lifts the review above the ceiling its most severe
// OPEN finding allows — withdrawing one false major must not carry a real one
// over the bar — and a review with nothing withdrawn is returned unchanged,
// which is the path every review without a lowering takes.
func Credited(score float64, withdrawn []Severity, open []Finding) float64 {
	if len(withdrawn) == 0 {
		return score
	}
	for _, s := range withdrawn {
		score += SeverityWeight(s)
	}
	if ceiling := Ceiling(open); score > ceiling {
		score = ceiling
	}
	return score
}
