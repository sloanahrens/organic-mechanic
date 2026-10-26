package cli

import (
	"path/filepath"
	"strings"
	"testing"
)

// TestReadRoundsFile covers what --rounds-file accepts and each way it fails
// closed. The file is never truncated, so an oversize file is refused, not cut.
func TestReadRoundsFile(t *testing.T) {
	t.Run("a well-formed file is parsed", func(t *testing.T) {
		rounds, err := readRoundsFile(writeInput(t, `[{"round":1,"head":"abc","findings":[{"id":"F1","text":"x","outcome":"fixed"}]}]`))
		if err != nil {
			t.Fatalf("readRoundsFile: %v", err)
		}
		if len(rounds) != 1 || rounds[0].Round != 1 || len(rounds[0].Findings) != 1 {
			t.Errorf("parsed %+v, want one round with one finding", rounds)
		}
	})

	t.Run("over the hard limit is refused, not truncated", func(t *testing.T) {
		_, err := readRoundsFile(writeInput(t, strings.Repeat(" ", inputMaxBytes+1)))
		if err == nil || !strings.Contains(err.Error(), "--rounds-file") || !strings.Contains(err.Error(), "larger than") {
			t.Errorf("err = %v, want a --rounds-file size error", err)
		}
	})

	cases := []struct {
		name    string
		prepare func(t *testing.T) string
		want    string
	}{
		{
			name:    "missing",
			prepare: func(t *testing.T) string { return filepath.Join(t.TempDir(), "no-such-rounds.json") },
			want:    "no such file",
		},
		{
			name:    "a directory",
			prepare: func(t *testing.T) string { return t.TempDir() },
			want:    "is a directory",
		},
		{
			name:    "empty",
			prepare: func(t *testing.T) string { return writeInput(t, " \n") },
			want:    "is empty",
		},
		{
			name:    "bad JSON",
			prepare: func(t *testing.T) string { return writeInput(t, `[{"round":`) },
			want:    "--rounds-file",
		},
		{
			name: "unknown outcome",
			prepare: func(t *testing.T) string {
				return writeInput(t, `[{"round":1,"head":"a","findings":[{"id":"F1","text":"x","outcome":"maybe"}]}]`)
			},
			want: `unknown outcome "maybe"`,
		},
	}
	for _, tc := range cases {
		t.Run(tc.name+" fails closed", func(t *testing.T) {
			_, err := readRoundsFile(tc.prepare(t))
			if err == nil {
				t.Fatalf("readRoundsFile succeeded, want an error")
			}
			if !strings.Contains(err.Error(), "--rounds-file") || !strings.Contains(err.Error(), tc.want) {
				t.Errorf("err = %v, want --rounds-file and %q", err, tc.want)
			}
		})
	}
}

// TestRunReviewRefusesABadRound drives the command with --round values that are
// not a round number: each must exit as a config error that names --round.
func TestRunReviewRefusesABadRound(t *testing.T) {
	for _, value := range []string{"0", "-2"} {
		t.Run("round "+value, func(t *testing.T) {
			var stdout, stderr strings.Builder
			code := runReview([]string{"--stdin", "--round", value}, strings.NewReader(""), &stdout, &stderr)
			if code != ExitError {
				t.Errorf("exit = %d, want %d (config error)", code, ExitError)
			}
			if !strings.Contains(stderr.String(), "--round must be 1 or more") {
				t.Errorf("stderr does not name the round rule: %q", stderr.String())
			}
		})
	}
}

// TestRunReviewRefusesABadRoundsFile drives the command with a --rounds-file that
// does not parse: the run must exit as a config error and name the flag.
func TestRunReviewRefusesABadRoundsFile(t *testing.T) {
	var stdout, stderr strings.Builder
	code := runReview([]string{"--stdin", "--rounds-file", writeInput(t, `[{"round":0,"findings":[]}]`)}, strings.NewReader(""), &stdout, &stderr)
	if code != ExitError {
		t.Errorf("exit = %d, want %d (config error)", code, ExitError)
	}
	if !strings.Contains(stderr.String(), "--rounds-file") {
		t.Errorf("stderr does not name --rounds-file: %q", stderr.String())
	}
}
