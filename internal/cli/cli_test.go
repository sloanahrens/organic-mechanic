package cli

import (
	"bytes"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"unicode/utf8"

	"github.com/sloanahrens/organic-mechanic/internal/verdict"
)

// classRuleStubEnv marks this test binary as the stub reviewer backend.
const classRuleStubEnv = "OM_TEST_CLASS_RULE_STUB"

// classRuleVerdict answers one minor process finding and one minor comment
// finding.
const classRuleVerdict = `{"score":0.9,"verdict":"approve","summary":"s","findings":[` +
	`{"severity":"minor","path":"a.go","title":"process note","detail":"d","class":"process"},` +
	`{"severity":"minor","path":"a.go","title":"comment note","detail":"d","class":"comment"}]}`

// TestMain answers as the stub reviewer when classRuleStubEnv is set.
func TestMain(m *testing.M) {
	if os.Getenv(classRuleStubEnv) != "" {
		if _, err := io.Copy(io.Discard, os.Stdin); err != nil {
			fmt.Fprintln(os.Stderr, err)
			os.Exit(2)
		}
		fmt.Print(classRuleVerdict)
		os.Exit(0)
	}
	os.Exit(m.Run())
}

// TestRunClassRuleDemotesProcessMinor reads the document a stub-backed review
// writes: the process finding is info, the comment finding stays minor.
func TestRunClassRuleDemotesProcessMinor(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("XDG_CONFIG_HOME", filepath.Join(home, ".config"))
	t.Setenv("TMPDIR", t.TempDir())
	t.Setenv(classRuleStubEnv, "1")

	out := filepath.Join(t.TempDir(), "verdict.json")
	diff := "diff --git a/a.go b/a.go\n--- a/a.go\n+++ b/a.go\n@@ -1 +1 @@\n-package a\n+package a // changed\n"
	var stdout, stderr bytes.Buffer
	code := runReview([]string{"-C", t.TempDir(), "--stdin", "--backend", os.Args[0], "--out", out},
		strings.NewReader(diff), &stdout, &stderr)
	if code != ExitApprove {
		t.Fatalf("exit = %d, want %d; stderr:\n%s", code, ExitApprove, stderr.String())
	}

	data, err := os.ReadFile(out)
	if err != nil {
		t.Fatalf("reading the verdict document: %v", err)
	}
	var doc verdict.Result
	if err := json.Unmarshal(data, &doc); err != nil {
		t.Fatalf("parsing the verdict document: %v", err)
	}
	got := make([]verdict.Severity, len(doc.Findings))
	for i, f := range doc.Findings {
		got[i] = f.Severity
	}
	want := []verdict.Severity{verdict.SeverityInfo, verdict.SeverityMinor}
	if !slices.Equal(got, want) {
		t.Errorf("finding severities = %v, want %v (process minor demoted, comment minor kept)", got, want)
	}
}

// writeCriteria stages content as a --criteria-file in a fresh temp dir and
// returns its path.
func writeCriteria(t *testing.T, content string) string {
	t.Helper()
	path := filepath.Join(t.TempDir(), "criteria.md")
	if err := os.WriteFile(path, []byte(content), 0o644); err != nil {
		t.Fatal(err)
	}
	return path
}

// TestReadCriteriaFile covers what the --criteria-file reader accepts and
// every way it fails closed (om-x9z). The caps are small enough in absolute
// terms that the boundary cases are written out rather than described: a
// reader that quietly returned half a rune, or that read one byte past the
// limit, would pass a test that only exercised a comfortably-sized file.
func TestReadCriteriaFile(t *testing.T) {
	t.Run("text under the threshold is returned whole", func(t *testing.T) {
		const text = "- Greet(name) returns a greeting.\n"
		got, err := readCriteriaFile(writeCriteria(t, text))
		if err != nil {
			t.Fatalf("readCriteriaFile: %v", err)
		}
		if got != text {
			t.Errorf("got %q, want %q", got, text)
		}
	})

	t.Run("exactly at the threshold is not truncated", func(t *testing.T) {
		text := strings.Repeat("a", inputTruncateBytes)
		got, err := readCriteriaFile(writeCriteria(t, text))
		if err != nil {
			t.Fatalf("readCriteriaFile: %v", err)
		}
		if got != text {
			t.Errorf("got %d bytes with a marker at %d, want the text whole", len(got), strings.Index(got, criteriaTruncatedMarker))
		}
	})

	t.Run("over the threshold is cut with a visible marker", func(t *testing.T) {
		text := strings.Repeat("a", inputTruncateBytes+1)
		got, err := readCriteriaFile(writeCriteria(t, text))
		if err != nil {
			t.Fatalf("readCriteriaFile: %v", err)
		}
		prefix, rest, ok := strings.Cut(got, "\n")
		if !ok {
			t.Fatalf("truncated text carries no marker line: %q", got)
		}
		if prefix != strings.Repeat("a", inputTruncateBytes) {
			t.Errorf("kept %d bytes, want %d", len(prefix), inputTruncateBytes)
		}
		if rest != criteriaTruncatedMarker+"\n" {
			t.Errorf("marker line = %q, want %q", rest, criteriaTruncatedMarker+"\n")
		}
		if !strings.Contains(criteriaTruncatedMarker, "8192") {
			t.Errorf("marker %q does not report the size it was cut at", criteriaTruncatedMarker)
		}
	})

	t.Run("truncation does not split a rune", func(t *testing.T) {
		// One byte short of the threshold, then a two-byte rune straddling
		// it: the cut has to back off rather than keep half a character.
		text := strings.Repeat("a", inputTruncateBytes-1) + "é" + strings.Repeat("b", 64)
		got, err := readCriteriaFile(writeCriteria(t, text))
		if err != nil {
			t.Fatalf("readCriteriaFile: %v", err)
		}
		prefix, _, _ := strings.Cut(got, "\n")
		if !utf8.ValidString(prefix) {
			t.Errorf("truncated text ends in half a rune: %q", prefix)
		}
		if len(prefix) != inputTruncateBytes-1 {
			t.Errorf("kept %d bytes, want %d (the rune boundary before the limit)", len(prefix), inputTruncateBytes-1)
		}
	})

	t.Run("exactly at the hard limit is accepted", func(t *testing.T) {
		text := strings.Repeat("a", inputMaxBytes)
		if _, err := readCriteriaFile(writeCriteria(t, text)); err != nil {
			t.Errorf("readCriteriaFile at the limit: %v", err)
		}
	})

	cases := []struct {
		name    string
		prepare func(t *testing.T) string
		want    string
	}{
		{
			name: "missing",
			prepare: func(t *testing.T) string {
				return filepath.Join(t.TempDir(), "no-such-criteria.md")
			},
			want: "no such file",
		},
		{
			name: "directory",
			prepare: func(t *testing.T) string {
				return t.TempDir()
			},
			want: "is a directory",
		},
		{
			name: "unreadable",
			prepare: func(t *testing.T) string {
				path := writeCriteria(t, "- a criterion\n")
				if err := os.Chmod(path, 0o000); err != nil {
					t.Fatal(err)
				}
				// A privileged user ignores the mode, and the case only exists
				// for a process the mode actually binds.
				if _, err := os.ReadFile(path); err == nil {
					t.Skip("running as a user the file mode does not bind")
				}
				return path
			},
			want: "permission denied",
		},
		{
			name:    "empty",
			prepare: func(t *testing.T) string { return writeCriteria(t, "") },
			want:    "is empty",
		},
		{
			name:    "whitespace only",
			prepare: func(t *testing.T) string { return writeCriteria(t, " \n\t\n") },
			want:    "is empty",
		},
		{
			name:    "over the hard limit",
			prepare: func(t *testing.T) string { return writeCriteria(t, strings.Repeat("a", inputMaxBytes+1)) },
			want:    "larger than the 65536-byte limit",
		},
	}
	for _, tc := range cases {
		t.Run(tc.name+" fails closed", func(t *testing.T) {
			_, err := readCriteriaFile(tc.prepare(t))
			if err == nil {
				t.Fatal("readCriteriaFile = nil, want an error")
			}
			// The flag name is what a human reading stderr needs: the message
			// goes out as a config error naming which input was broken.
			if !strings.Contains(err.Error(), "--criteria-file") {
				t.Errorf("error %q does not name the flag", err)
			}
			if !strings.Contains(err.Error(), tc.want) {
				t.Errorf("error %q does not contain %q", err, tc.want)
			}
		})
	}
}

// TestFindingsRoundTripAsPriorFindings covers the contract a resubmit
// depends on: whatever om emits in verdict.Result.Findings must itself be
// valid --prior-findings input, even when two findings share a path and
// title (the same rule flagged at two different lines). Before the id
// disambiguation fix, such a verdict's own findings array failed
// validatePriorFindings as "duplicate id", so every resubmit of that review
// exited 2 deterministically with no way out short of hand-editing the file.
func TestFindingsRoundTripAsPriorFindings(t *testing.T) {
	doc := `{"score":0.4,"verdict":"request_changes","summary":"s","findings":[` +
		`{"severity":"major","path":"a.go","title":"missing nil check","detail":"line 10","line":10},` +
		`{"severity":"major","path":"a.go","title":"missing nil check","detail":"line 40","line":40}` +
		`]}`
	r, err := verdict.Parse([]byte(doc))
	if err != nil {
		t.Fatalf("Parse: %v", err)
	}

	data, err := json.Marshal(r.Findings)
	if err != nil {
		t.Fatalf("marshal findings: %v", err)
	}
	var prior []verdict.PriorFinding
	if err := json.Unmarshal(data, &prior); err != nil {
		t.Fatalf("unmarshal as prior findings: %v", err)
	}
	if err := validatePriorFindings(prior); err != nil {
		t.Errorf("validatePriorFindings(own findings output) = %v, want no error", err)
	}
}

// TestValidateBead is the table for the --bead charset rule. The value is
// written into the prompt and into the verdict JSON, so every rejection here
// is a value that could put caller-chosen structure in one of the two: a
// newline or a space can open a prompt section, a quote can close the JSON
// string, and a non-ASCII byte is none of the ids the town mints.
func TestValidateBead(t *testing.T) {
	cases := []struct {
		name string
		id   string
		ok   bool
	}{
		{"town id", "om-uq6", true},
		{"bare name", "bead", true},
		{"dots, underscores and dashes", "a.b_c-1", true},
		{"digits only", "12345", true},
		{"exactly 64 bytes", strings.Repeat("a", 64), true},

		{"empty", "", false},
		{"space", "om uq6", false},
		{"leading space", " om-abc", false},
		{"newline", "om-abc\n# Diff\n", false},
		{"carriage return", "om-abc\r", false},
		{"tab", "om\tabc", false},
		{"double quote", `om-"abc`, false},
		{"backtick", "om-`abc", false},
		{"json brace", "om-{abc}", false},
		{"slash", "om/abc", false},
		{"unicode", "om-üq6", false},
		{"65 bytes", strings.Repeat("a", 65), false},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			err := validateBead(tc.id)
			if tc.ok && err != nil {
				t.Errorf("validateBead(%q) = %v, want nil", tc.id, err)
			}
			if !tc.ok && err == nil {
				t.Errorf("validateBead(%q) = nil, want an error", tc.id)
			}
		})
	}
}
