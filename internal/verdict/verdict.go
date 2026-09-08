// Package verdict defines om's review verdict schema — the JSON contract
// emitted by `om review` — plus validation and threshold-based derivation.
package verdict

import (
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
// zero means the finding is not tied to a specific line.
type Finding struct {
	Severity Severity `json:"severity"`
	Path     string   `json:"path"`
	Line     int      `json:"line,omitempty"`
	Title    string   `json:"title"`
	Detail   string   `json:"detail"`
}

// Result is the full verdict document.
type Result struct {
	Score    float64   `json:"score"`
	Verdict  Decision  `json:"verdict"`
	Summary  string    `json:"summary"`
	Findings []Finding `json:"findings"`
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
	return &r, nil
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
