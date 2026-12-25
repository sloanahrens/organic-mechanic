package cli

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"unicode/utf8"
)

// writeInput stages content as a caller-supplied input file in a fresh temp
// dir and returns its path.
func writeInput(t *testing.T, content string) string {
	t.Helper()
	path := filepath.Join(t.TempDir(), "input.md")
	if err := os.WriteFile(path, []byte(content), 0o644); err != nil {
		t.Fatal(err)
	}
	return path
}

// TestReadBeadFile covers --bead-file: cut at 16 KiB with a marker, refused over
// 64 KiB, and the same fail-closed cases as the other caller-supplied files.
func TestReadBeadFile(t *testing.T) {
	t.Run("text under the cut is returned whole", func(t *testing.T) {
		const text = "## Goal\nAdd Greet.\n"
		got, err := readBeadFile(writeInput(t, text))
		if err != nil {
			t.Fatalf("readBeadFile: %v", err)
		}
		if got != text {
			t.Errorf("got %q, want %q", got, text)
		}
	})

	t.Run("exactly at the cut is not truncated", func(t *testing.T) {
		text := strings.Repeat("a", workTruncateBytes)
		got, err := readBeadFile(writeInput(t, text))
		if err != nil {
			t.Fatalf("readBeadFile: %v", err)
		}
		if got != text {
			t.Errorf("got %d bytes, want the text whole", len(got))
		}
	})

	t.Run("over the cut is cut with a marker naming 16384 bytes", func(t *testing.T) {
		text := strings.Repeat("a", workTruncateBytes+1)
		got, err := readBeadFile(writeInput(t, text))
		if err != nil {
			t.Fatalf("readBeadFile: %v", err)
		}
		prefix, rest, ok := strings.Cut(got, "\n")
		if !ok {
			t.Fatalf("truncated text carries no marker line: %q", got)
		}
		if prefix != strings.Repeat("a", workTruncateBytes) {
			t.Errorf("kept %d bytes, want %d", len(prefix), workTruncateBytes)
		}
		if rest != workTruncatedMarker+"\n" {
			t.Errorf("marker line = %q, want %q", rest, workTruncatedMarker+"\n")
		}
		if !strings.Contains(workTruncatedMarker, "16384") {
			t.Errorf("marker %q does not report the cut", workTruncatedMarker)
		}
	})

	t.Run("the cut does not split a rune", func(t *testing.T) {
		text := strings.Repeat("a", workTruncateBytes-1) + "é" + strings.Repeat("b", 64)
		got, err := readBeadFile(writeInput(t, text))
		if err != nil {
			t.Fatalf("readBeadFile: %v", err)
		}
		prefix, _, _ := strings.Cut(got, "\n")
		if !utf8.ValidString(prefix) {
			t.Errorf("truncated text ends in half a rune")
		}
		if len(prefix) != workTruncateBytes-1 {
			t.Errorf("kept %d bytes, want %d", len(prefix), workTruncateBytes-1)
		}
	})

	t.Run("exactly at the hard limit is accepted", func(t *testing.T) {
		if _, err := readBeadFile(writeInput(t, strings.Repeat("a", inputMaxBytes))); err != nil {
			t.Errorf("readBeadFile at the limit: %v", err)
		}
	})

	t.Run("over the hard limit is refused", func(t *testing.T) {
		_, err := readBeadFile(writeInput(t, strings.Repeat("a", inputMaxBytes+1)))
		if err == nil || !strings.Contains(err.Error(), "--bead-file") {
			t.Errorf("err = %v, want a --bead-file limit error", err)
		}
	})

	cases := []struct {
		name    string
		prepare func(t *testing.T) string
		want    string
	}{
		{
			name:    "missing",
			prepare: func(t *testing.T) string { return filepath.Join(t.TempDir(), "no-such-bead.md") },
			want:    "no such file",
		},
		{
			name:    "a directory",
			prepare: func(t *testing.T) string { return t.TempDir() },
			want:    "is a directory",
		},
		{
			name:    "empty",
			prepare: func(t *testing.T) string { return writeInput(t, "") },
			want:    "is empty",
		},
		{
			name:    "whitespace only",
			prepare: func(t *testing.T) string { return writeInput(t, " \n\t\n") },
			want:    "is empty",
		},
	}
	for _, tc := range cases {
		t.Run(tc.name+" fails closed", func(t *testing.T) {
			_, err := readBeadFile(tc.prepare(t))
			if err == nil {
				t.Fatalf("readBeadFile succeeded, want an error")
			}
			if !strings.Contains(err.Error(), "--bead-file") || !strings.Contains(err.Error(), tc.want) {
				t.Errorf("err = %v, want --bead-file and %q", err, tc.want)
			}
		})
	}
}

// TestReadPolicyFile covers --policy-file: the 16 KiB cut with its own marker,
// and the same refusals.
func TestReadPolicyFile(t *testing.T) {
	t.Run("exactly 16 KiB is not truncated", func(t *testing.T) {
		text := strings.Repeat("p", 16<<10)
		got, err := readPolicyFile(writeInput(t, text))
		if err != nil {
			t.Fatalf("readPolicyFile: %v", err)
		}
		if got != text {
			t.Errorf("got %d bytes, want the 16 KiB text whole", len(got))
		}
	})

	t.Run("over the 16 KiB cut is cut with a policy marker", func(t *testing.T) {
		text := strings.Repeat("p", (16<<10)+1)
		got, err := readPolicyFile(writeInput(t, text))
		if err != nil {
			t.Fatalf("readPolicyFile: %v", err)
		}
		prefix, rest, ok := strings.Cut(got, "\n")
		if !ok {
			t.Fatalf("truncated text carries no marker line")
		}
		if prefix != strings.Repeat("p", 16<<10) {
			t.Errorf("kept %d bytes, want %d", len(prefix), 16<<10)
		}
		if rest != policyTruncatedMarker+"\n" {
			t.Errorf("marker line = %q, want %q", rest, policyTruncatedMarker+"\n")
		}
		if !strings.Contains(policyTruncatedMarker, "16384") {
			t.Errorf("marker %q does not name the 16 KiB cut", policyTruncatedMarker)
		}
	})

	t.Run("over the hard limit is refused", func(t *testing.T) {
		_, err := readPolicyFile(writeInput(t, strings.Repeat("p", inputMaxBytes+1)))
		if err == nil || !strings.Contains(err.Error(), "--policy-file") {
			t.Errorf("err = %v, want a --policy-file limit error", err)
		}
	})

	t.Run("missing fails closed", func(t *testing.T) {
		_, err := readPolicyFile(filepath.Join(t.TempDir(), "no-such-policy.md"))
		if err == nil || !strings.Contains(err.Error(), "--policy-file") {
			t.Errorf("err = %v, want a --policy-file error", err)
		}
	})

	t.Run("empty fails closed", func(t *testing.T) {
		_, err := readPolicyFile(writeInput(t, ""))
		if err == nil || !strings.Contains(err.Error(), "is empty") {
			t.Errorf("err = %v, want an is-empty error", err)
		}
	})

	t.Run("whitespace only fails closed", func(t *testing.T) {
		_, err := readPolicyFile(writeInput(t, "  \n\t\n"))
		if err == nil || !strings.Contains(err.Error(), "is empty") {
			t.Errorf("err = %v, want an is-empty error", err)
		}
	})
}

// TestReadContextFileCut pins the 8 KiB cut that --context-file still shares
// with --criteria-file.
func TestReadContextFileCut(t *testing.T) {
	t.Parallel()
	got, err := readContextFile(writeInput(t, strings.Repeat("c", (8<<10)+1)))
	if err != nil {
		t.Fatalf("readContextFile: %v", err)
	}
	prefix, rest, ok := strings.Cut(got, "\n")
	if !ok {
		t.Fatalf("truncated text carries no marker line")
	}
	if prefix != strings.Repeat("c", 8<<10) {
		t.Errorf("kept %d bytes, want %d", len(prefix), 8<<10)
	}
	if rest != contextTruncatedMarker+"\n" {
		t.Errorf("marker line = %q, want %q", rest, contextTruncatedMarker+"\n")
	}
	if !strings.Contains(contextTruncatedMarker, "8192") {
		t.Errorf("marker %q does not name the 8 KiB cut", contextTruncatedMarker)
	}
}

// TestRunReviewRefusesAMissingBeadFile drives the whole review command with a
// --bead-file that does not exist: the run must exit as a config error and say
// which flag failed, so a caller that asked for the work item is never given a
// review that quietly skipped it.
func TestRunReviewRefusesAMissingBeadFile(t *testing.T) {
	var stdout, stderr strings.Builder
	missing := filepath.Join(t.TempDir(), "no-such-bead.md")
	code := runReview([]string{"--stdin", "--bead-file", missing}, strings.NewReader(""), &stdout, &stderr)
	if code != ExitError {
		t.Errorf("exit = %d, want %d (config error)", code, ExitError)
	}
	if !strings.Contains(stderr.String(), "--bead-file") {
		t.Errorf("stderr does not name --bead-file: %q", stderr.String())
	}
}

// TestUsageListsInputFiles checks that the two new flags appear in the help
// text beside the existing caller-supplied files.
func TestUsageListsInputFiles(t *testing.T) {
	for _, flagName := range []string{"--bead-file <path>", "--policy-file <path>"} {
		if !strings.Contains(usage, flagName) {
			t.Errorf("usage does not list %s", flagName)
		}
	}
}
