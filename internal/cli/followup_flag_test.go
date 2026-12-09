package cli

import (
	"bytes"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
)

// followupStubEnv marks this test binary as the --followup stub reviewer and
// carries the verdict document it answers with. TestMain already answers one
// fixed verdict for the class-rule stub, so this stub selects itself from an
// init, which runs before TestMain in the self-exec'd backend process (the argv
// is os.Args[0], as in cli_test.go) and before any subtest here sets it.
const followupStubEnv = "OM_TEST_FOLLOWUP_STUB"

func init() {
	verdictText, ok := os.LookupEnv(followupStubEnv)
	if !ok {
		return
	}
	// Drain the prompt like TestMain does: an exit with it unread turns the
	// caller's write into a broken pipe.
	if _, err := io.Copy(io.Discard, os.Stdin); err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(2)
	}
	fmt.Print(verdictText)
	os.Exit(0)
}

// The stub verdicts score 0.5, under the 0.6 threshold every row passes, so
// only the findings can distinguish approve from request_changes.
const (
	followupMinorVerdict = `{"score":0.5,"verdict":"approve","summary":"s","findings":[` +
		`{"severity":"minor","path":"a.go","title":"a nit","detail":"d"}]}`
	followupMajorVerdict = `{"score":0.5,"verdict":"approve","summary":"s","findings":[` +
		`{"severity":"major","path":"a.go","title":"a problem","detail":"d"}]}`

	// A reply with no "findings" member says nothing about what was found,
	// while an explicit empty array says there is nothing to report; both
	// score 0.5, under the 0.6 threshold every row passes (om-ujoq).
	followupNoFindingsVerdict    = `{"score":0.5,"verdict":"approve","summary":"s"}`
	followupEmptyFindingsVerdict = `{"score":0.5,"verdict":"approve","summary":"s","findings":[]}`
)

// TestRunReviewFollowup drives runReview end to end to pin --followup: a
// review under the threshold carrying only minor findings approves with the
// flag and requests changes without it, a major finding still requests
// changes with the flag, a reply that omits the findings member is decided by
// the score while an explicit empty array approves (om-ujoq), and the review
// help text lists the flag.
func TestRunReviewFollowup(t *testing.T) {
	cases := []struct {
		name    string
		verdict string
		args    []string
		want    int
	}{
		{"minor finding under the threshold without --followup requests changes", followupMinorVerdict, []string{"--threshold", "0.6"}, ExitRequestChanges},
		{"minor finding under the threshold with --followup approves", followupMinorVerdict, []string{"--threshold", "0.6", "--followup"}, ExitApprove},
		{"major finding under the threshold with --followup requests changes", followupMajorVerdict, []string{"--threshold", "0.6", "--followup"}, ExitRequestChanges},
		{"no findings key under the threshold with --followup requests changes", followupNoFindingsVerdict, []string{"--threshold", "0.6", "--followup"}, ExitRequestChanges},
		{"explicit empty findings under the threshold with --followup approves", followupEmptyFindingsVerdict, []string{"--threshold", "0.6", "--followup"}, ExitApprove},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			home := t.TempDir()
			t.Setenv("HOME", home)
			t.Setenv("XDG_CONFIG_HOME", filepath.Join(home, ".config"))
			t.Setenv("TMPDIR", t.TempDir())
			t.Setenv(followupStubEnv, tc.verdict)

			args := append([]string{"-C", t.TempDir(), "--stdin", "--backend", os.Args[0]}, tc.args...)
			diff := "diff --git a/a.go b/a.go\n--- a/a.go\n+++ b/a.go\n@@ -1 +1 @@\n-package a\n+package a // changed\n"
			var stdout, stderr bytes.Buffer
			code := runReview(args, strings.NewReader(diff), &stdout, &stderr)
			if code != tc.want {
				t.Fatalf("exit = %d, want %d; stderr:\n%s", code, tc.want, stderr.String())
			}
		})
	}

	t.Run("the review help text lists --followup", func(t *testing.T) {
		var stdout, stderr bytes.Buffer
		code := runReview([]string{"-h"}, strings.NewReader(""), &stdout, &stderr)
		if code != ExitError {
			t.Fatalf("exit = %d, want %d; stderr:\n%s", code, ExitError, stderr.String())
		}
		if !regexp.MustCompile(`(?m)^  --followup\b`).MatchString(stderr.String()) {
			t.Errorf("review help text does not list --followup on its own line:\n%s", stderr.String())
		}
	})
}
