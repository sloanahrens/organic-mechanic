package verdict

import (
	"strings"
	"testing"
)

// TestParseRounds covers what a --rounds-file accepts and each way it is
// refused: one table case per validation rule.
func TestParseRounds(t *testing.T) {
	cases := []struct {
		name    string
		input   string
		wantErr string
	}{
		{
			name:  "a well-formed file",
			input: `[{"round":1,"head":"abc","findings":[{"id":"F1","text":"nil check","outcome":"fixed"}]}]`,
		},
		{
			name:  "an empty array is no rounds",
			input: `[]`,
		},
		{
			name:    "bad JSON",
			input:   `[{"round":`,
			wantErr: "unexpected",
		},
		{
			name:    "round zero",
			input:   `[{"round":0,"head":"abc","findings":[]}]`,
			wantErr: "round must be 1 or more",
		},
		{
			name:    "duplicate round",
			input:   `[{"round":2,"head":"a","findings":[]},{"round":2,"head":"b","findings":[]}]`,
			wantErr: "duplicate round 2",
		},
		{
			name:    "finding without an id",
			input:   `[{"round":1,"head":"a","findings":[{"text":"x","outcome":"open"}]}]`,
			wantErr: "id is required",
		},
		{
			name:    "unknown outcome",
			input:   `[{"round":1,"head":"a","findings":[{"id":"F1","text":"x","outcome":"maybe"}]}]`,
			wantErr: `unknown outcome "maybe"`,
		},
		{
			name:    "an unknown key is refused, not ignored",
			input:   `[{"round":1,"head":"a","findngs":[]}]`,
			wantErr: "unknown field",
		},
		{
			name:    "an unknown key inside a finding is refused",
			input:   `[{"round":1,"head":"a","findings":[{"id":"F1","text":"x","outcome":"open","severty":"major"}]}]`,
			wantErr: "unknown field",
		},
		{
			name:    "trailing data after the array is refused",
			input:   `[] []`,
			wantErr: "trailing data",
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			_, err := ParseRounds([]byte(tc.input))
			if tc.wantErr == "" {
				if err != nil {
					t.Fatalf("ParseRounds: %v", err)
				}
				return
			}
			if err == nil || !strings.Contains(err.Error(), tc.wantErr) {
				t.Errorf("err = %v, want one containing %q", err, tc.wantErr)
			}
		})
	}
}
