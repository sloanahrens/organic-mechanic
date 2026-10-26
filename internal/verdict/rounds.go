package verdict

import (
	"bytes"
	"encoding/json"
	"fmt"
)

// RoundOutcome is where one finding of an earlier round stands by the round
// that follows it: the author fixed it, accepted it as a risk, rebutted it, or
// left it open.
type RoundOutcome string

const (
	OutcomeFixed    RoundOutcome = "fixed"
	OutcomeAccepted RoundOutcome = "accepted"
	OutcomeRebutted RoundOutcome = "rebutted"
	OutcomeOpen     RoundOutcome = "open"
)

// RoundFinding is one finding of an earlier round and its outcome.
type RoundFinding struct {
	ID      string       `json:"id"`
	Text    string       `json:"text"`
	Outcome RoundOutcome `json:"outcome"`
}

// Round is one earlier review round of the same work: its number, the head it
// reviewed, and every finding it raised with that finding's outcome.
type Round struct {
	Round    int            `json:"round"`
	Head     string         `json:"head"`
	Findings []RoundFinding `json:"findings"`
}

// ParseRounds decodes and validates a --rounds-file: a JSON array of rounds.
// A key it does not know is an error, not ignored, so a misspelt "outcome" or
// "findings" cannot pass as a missing field. Every round number is at least 1
// and appears once, every finding has an id, and every outcome is one of the
// four RoundOutcome values.
func ParseRounds(data []byte) ([]Round, error) {
	var rounds []Round
	dec := json.NewDecoder(bytes.NewReader(data))
	dec.DisallowUnknownFields()
	if err := dec.Decode(&rounds); err != nil {
		return nil, err
	}
	if dec.More() {
		return nil, fmt.Errorf("trailing data after the rounds array")
	}
	seen := make(map[int]bool, len(rounds))
	for i, r := range rounds {
		if r.Round < 1 {
			return nil, fmt.Errorf("entry %d: round must be 1 or more, got %d", i, r.Round)
		}
		if seen[r.Round] {
			return nil, fmt.Errorf("entry %d: duplicate round %d", i, r.Round)
		}
		seen[r.Round] = true
		for j, f := range r.Findings {
			if f.ID == "" {
				return nil, fmt.Errorf("round %d, finding %d: id is required", r.Round, j)
			}
			switch f.Outcome {
			case OutcomeFixed, OutcomeAccepted, OutcomeRebutted, OutcomeOpen:
			default:
				return nil, fmt.Errorf("round %d, finding %q: unknown outcome %q (want fixed, accepted, rebutted or open)", r.Round, f.ID, f.Outcome)
			}
		}
	}
	return rounds, nil
}
