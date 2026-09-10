// Package verdict defines om's review verdict schema — the JSON contract
// emitted by `om review` — plus validation and threshold-based derivation.
package verdict

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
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

// DefaultThreshold is the score at or above which a review approves,
// unless overridden by config.
const DefaultThreshold = 0.60

// Finding is one located issue raised by the reviewer. Line is optional;
// zero means the finding is not tied to a specific line. ID is never read
// from backend output — Parse always derives it from Path and Title (see
// findingID) so the same finding gets the same id across review runs,
// letting a resubmit's --prior-findings name exactly which one it means.
// Two findings sharing a path and title within the same verdict (e.g. the
// same rule flagged at two different lines) get disambiguated with a
// "-2", "-3", ... suffix — see disambiguateFindingIDs — so that om's own
// findings array is always valid --prior-findings input.
type Finding struct {
	ID       string   `json:"id"`
	Severity Severity `json:"severity"`
	Path     string   `json:"path"`
	Line     int      `json:"line,omitempty"`
	Title    string   `json:"title"`
	Detail   string   `json:"detail"`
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

// PriorFindingsSummary classifies every id from an --prior-findings input
// against the current review: still open, fixed, or reintroduced after
// appearing fixed. Present on Result only when the review was given prior
// findings to classify.
type PriorFindingsSummary struct {
	Resolved   []string `json:"resolved"`
	Unresolved []string `json:"unresolved"`
	Regressed  []string `json:"regressed"`
}

// Result is the full verdict document.
type Result struct {
	Score         float64               `json:"score"`
	Verdict       Decision              `json:"verdict"`
	Summary       string                `json:"summary"`
	Findings      []Finding             `json:"findings"`
	PriorFindings *PriorFindingsSummary `json:"prior_findings,omitempty"`
}

// Parse unmarshals a verdict document and validates it against the schema.
func Parse(data []byte) (*Result, error) {
	// Score needs a presence probe: 0.0 is a valid score, so a plain
	// float64 cannot distinguish "missing" from "zero".
	var probe struct {
		Score *float64 `json:"score"`
	}
	if err := json.Unmarshal(data, &probe); err != nil {
		return nil, fmt.Errorf("verdict: parse: %w", err)
	}
	if probe.Score == nil {
		return nil, errors.New("verdict: score is required")
	}
	var r Result
	if err := json.Unmarshal(data, &r); err != nil {
		return nil, fmt.Errorf("verdict: parse: %w", err)
	}
	if err := r.Validate(); err != nil {
		return nil, err
	}
	for i := range r.Findings {
		r.Findings[i].ID = findingID(r.Findings[i].Path, r.Findings[i].Title)
	}
	disambiguateFindingIDs(r.Findings)
	if r.PriorFindings != nil {
		// A backend may legitimately answer with only some buckets
		// populated (e.g. everything resolved). Normalize the other
		// buckets to empty slices so the emitted JSON always carries
		// three arrays, never null, matching the documented contract.
		if r.PriorFindings.Resolved == nil {
			r.PriorFindings.Resolved = []string{}
		}
		if r.PriorFindings.Unresolved == nil {
			r.PriorFindings.Unresolved = []string{}
		}
		if r.PriorFindings.Regressed == nil {
			r.PriorFindings.Regressed = []string{}
		}
	}
	return &r, nil
}

// ParseWithPriorFindings behaves like Parse but additionally requires
// PriorFindings to be present and complete: every id in priorIDs must be
// classified into exactly one of resolved/unresolved/regressed, and no
// unknown id may appear. Call it when the review was given
// --prior-findings: a backend that ignores the classification instruction
// — whether by omitting prior_findings entirely or by emitting an empty or
// partial classification — has not honored the contract, so the run fails
// instead of a resubmit reading an unclassified id as resolved-by-omission.
func ParseWithPriorFindings(data []byte, priorIDs []string) (*Result, error) {
	r, err := Parse(data)
	if err != nil {
		return nil, err
	}
	if r.PriorFindings == nil {
		return nil, errors.New("verdict: prior_findings is required when --prior-findings was given")
	}
	if err := r.PriorFindings.validate(priorIDs); err != nil {
		return nil, err
	}
	return r, nil
}

// validate checks that resolved/unresolved/regressed together classify
// exactly priorIDs: every id appears in exactly one bucket, and no id
// outside priorIDs appears in any bucket.
func (p *PriorFindingsSummary) validate(priorIDs []string) error {
	want := make(map[string]bool, len(priorIDs))
	for _, id := range priorIDs {
		want[id] = true
	}
	type bucket struct {
		name string
		ids  []string
	}
	buckets := []bucket{
		{"resolved", p.Resolved},
		{"unresolved", p.Unresolved},
		{"regressed", p.Regressed},
	}
	seenIn := make(map[string]string, len(want))
	for _, b := range buckets {
		for _, id := range b.ids {
			if prev, ok := seenIn[id]; ok {
				return fmt.Errorf("verdict: prior_findings: id %q classified in both %q and %q", id, prev, b.name)
			}
			seenIn[id] = b.name
			if !want[id] {
				return fmt.Errorf("verdict: prior_findings: id %q is not among the prior findings given", id)
			}
		}
	}
	for id := range want {
		if _, ok := seenIn[id]; !ok {
			return fmt.Errorf("verdict: prior_findings: id %q was not classified", id)
		}
	}
	return nil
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
