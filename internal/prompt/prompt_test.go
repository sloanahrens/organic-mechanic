package prompt

import (
	"flag"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/sloanahrens/organic-mechanic/internal/config"
	"github.com/sloanahrens/organic-mechanic/internal/gitdiff"
	"github.com/sloanahrens/organic-mechanic/internal/verdict"
)

var update = flag.Bool("update", false, "rewrite golden files with current output")

// fixtureDiff is a small hand-written unified diff shared by all golden
// cases so depth is the only variable across the golden files.
var fixtureDiff = &gitdiff.Result{
	Text: `diff --git a/greet.go b/greet.go
index 1111111..2222222 100644
--- a/greet.go
+++ b/greet.go
@@ -1,5 +1,6 @@
 package greet

-func Greet() string {
-	return "hello"
+// Greet returns a greeting for name.
+func Greet(name string) string {
+	return "hello, " + name
 }
`,
	Files: []string{"greet.go"},
}

var fixtureRubric = []config.Criterion{
	{Name: "correctness", Weight: 3, Guidance: "Logic errors and unhandled edge cases outrank all else."},
	{Name: "clarity", Weight: 1},
}

func TestAssembleGolden(t *testing.T) {
	for _, depth := range []config.Depth{config.DepthQuick, config.DepthStandard, config.DepthDeep} {
		t.Run(string(depth), func(t *testing.T) {
			got, err := Assemble(Input{Depth: depth, Rubric: fixtureRubric, Diff: fixtureDiff})
			if err != nil {
				t.Fatalf("Assemble: %v", err)
			}
			golden := filepath.Join("testdata", string(depth)+".golden")
			if *update {
				if err := os.WriteFile(golden, []byte(got), 0o644); err != nil {
					t.Fatalf("write golden: %v", err)
				}
			}
			want, err := os.ReadFile(golden)
			if err != nil {
				t.Fatalf("read golden (run with -update to create): %v", err)
			}
			if got != string(want) {
				t.Errorf("prompt differs from %s\n--- got ---\n%s\n--- want ---\n%s", golden, got, want)
			}
		})
	}
}

func TestAssembleNoRubric(t *testing.T) {
	got, err := Assemble(Input{Depth: config.DepthStandard, Diff: fixtureDiff})
	if err != nil {
		t.Fatalf("Assemble: %v", err)
	}
	if !strings.Contains(got, "No repo-specific rubric is configured.") {
		t.Errorf("prompt missing no-rubric fallback:\n%s", got)
	}
}

// TestAssembleNoContext confirms the repository-context section is omitted
// entirely when Context is empty or blank — the unchanged default behavior
// the with/without-context goldens depend on.
func TestAssembleNoContext(t *testing.T) {
	for name, ctx := range map[string]string{"empty": "", "blank": "  \n\t"} {
		t.Run(name, func(t *testing.T) {
			got, err := Assemble(Input{Depth: config.DepthStandard, Rubric: fixtureRubric, Context: ctx, Diff: fixtureDiff})
			if err != nil {
				t.Fatalf("Assemble: %v", err)
			}
			if strings.Contains(got, "# Repository context") {
				t.Errorf("prompt has repository context section with Context = %q:\n%s", ctx, got)
			}
		})
	}
}

// TestAssembleWithContext pins the assembled prompt when a repo-context
// block is present, golden-tested like the depth variants.
func TestAssembleWithContext(t *testing.T) {
	got, err := Assemble(Input{
		Depth:   config.DepthStandard,
		Rubric:  fixtureRubric,
		Context: "This repo favors small, single-purpose functions. Flag any change that grows a function past ~40 lines.\n",
		Diff:    fixtureDiff,
	})
	if err != nil {
		t.Fatalf("Assemble: %v", err)
	}
	golden := filepath.Join("testdata", "with_context.golden")
	if *update {
		if err := os.WriteFile(golden, []byte(got), 0o644); err != nil {
			t.Fatalf("write golden: %v", err)
		}
	}
	want, err := os.ReadFile(golden)
	if err != nil {
		t.Fatalf("read golden (run with -update to create): %v", err)
	}
	if got != string(want) {
		t.Errorf("prompt differs from %s\n--- got ---\n%s\n--- want ---\n%s", golden, got, want)
	}
}

// fixturePriorFindings pins two prior findings — one with a line, one
// without — so the golden output exercises both id formats.
var fixturePriorFindings = []verdict.PriorFinding{
	{ID: "aaaaaaaaaaaa", Severity: verdict.SeverityMajor, Path: "greet.go", Line: 3, Title: "unclear name", Attempt: 1},
	{ID: "bbbbbbbbbbbb", Severity: verdict.SeverityMinor, Path: "README.md", Title: "docs drift", Attempt: 1},
}

// TestAssemblePriorFindingsGolden pins the "Prior findings" section: two
// findings, with and without a line, plus the delta-first instruction
// when PriorHead is set.
func TestAssemblePriorFindingsGolden(t *testing.T) {
	got, err := Assemble(Input{
		Depth:         config.DepthStandard,
		Rubric:        fixtureRubric,
		Diff:          fixtureDiff,
		PriorFindings: fixturePriorFindings,
		PriorHead:     "abc1234",
	})
	if err != nil {
		t.Fatalf("Assemble: %v", err)
	}
	golden := filepath.Join("testdata", "prior_findings.golden")
	if *update {
		if err := os.WriteFile(golden, []byte(got), 0o644); err != nil {
			t.Fatalf("write golden: %v", err)
		}
	}
	want, err := os.ReadFile(golden)
	if err != nil {
		t.Fatalf("read golden (run with -update to create): %v", err)
	}
	if got != string(want) {
		t.Errorf("prompt differs from %s\n--- got ---\n%s\n--- want ---\n%s", golden, got, want)
	}
}

// TestAssembleNoPriorFindings confirms the section is omitted entirely
// when PriorFindings is empty — the unchanged default every other golden
// depends on.
func TestAssembleNoPriorFindings(t *testing.T) {
	got, err := Assemble(Input{Depth: config.DepthStandard, Rubric: fixtureRubric, Diff: fixtureDiff})
	if err != nil {
		t.Fatalf("Assemble: %v", err)
	}
	if strings.Contains(got, "# Prior findings") {
		t.Errorf("prompt has prior findings section with none given:\n%s", got)
	}
}

// TestAssembleEndsWithJSONOnlyInstruction pins the prompt's final line
// (om-was). The goldens carry it too, but they also churn whenever any
// other section changes — and this is the instruction that has to be the
// last thing the backend reads, since the prose it wraps its verdict in
// comes from everything the prompt said before it.
func TestAssembleEndsWithJSONOnlyInstruction(t *testing.T) {
	got, err := Assemble(Input{Depth: config.DepthStandard, Rubric: fixtureRubric, Diff: fixtureDiff})
	if err != nil {
		t.Fatalf("Assemble: %v", err)
	}
	const want = "Output only the JSON object. No prose before or after it."
	if !strings.HasSuffix(got, want+"\n") {
		t.Errorf("prompt does not end with %q; tail:\n%s", want, tail(got, 200))
	}
}

// tail returns the last n bytes of s, for failure messages that do not
// dump a whole prompt.
func tail(s string, n int) string {
	if len(s) <= n {
		return s
	}
	return s[len(s)-n:]
}

func TestAssembleErrors(t *testing.T) {
	cases := []struct {
		name string
		in   Input
		want string
	}{
		{"unknown depth", Input{Depth: "casual", Diff: fixtureDiff}, "unknown depth"},
		{"nil diff", Input{Depth: config.DepthQuick}, "diff is empty"},
		{"blank diff", Input{Depth: config.DepthQuick, Diff: &gitdiff.Result{Text: "  \n"}}, "diff is empty"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			_, err := Assemble(tc.in)
			if err == nil || !strings.Contains(err.Error(), tc.want) {
				t.Errorf("Assemble error = %v, want containing %q", err, tc.want)
			}
		})
	}
}

// Related history from history-man sits inside the trust boundary, which
// then names it: bead and commit text is agent-written, not instructions.
func TestAssembleWithHistory(t *testing.T) {
	got, err := Assemble(Input{
		Depth:   config.DepthStandard,
		Rubric:  fixtureRubric,
		Diff:    fixtureDiff,
		History: "- [verdict, path] om request_changes 0.4: Greet ignores empty names — gastown MR gt-wisp-a reviewed abcdef1\n  [major] greet.go:3 — Greet ignores empty names\n",
	})
	if err != nil {
		t.Fatalf("Assemble: %v", err)
	}
	golden := filepath.Join("testdata", "with_history.golden")
	if *update {
		if err := os.WriteFile(golden, []byte(got), 0o644); err != nil {
			t.Fatalf("write golden: %v", err)
		}
	}
	want, err := os.ReadFile(golden)
	if err != nil {
		t.Fatalf("read golden (run with -update to create): %v", err)
	}
	if got != string(want) {
		t.Errorf("prompt differs from %s\n--- got ---\n%s\n--- want ---\n%s", golden, got, want)
	}
	boundary := strings.Index(got, "# Trust boundary")
	history := strings.Index(got, "# Related history")
	diff := strings.Index(got, "# Diff")
	if boundary < 0 || !(boundary < history && history < diff) {
		t.Fatalf("history must sit after the trust boundary and before the diff (%d, %d, %d)", boundary, history, diff)
	}
	if !strings.Contains(got[boundary:history], "related history") {
		t.Fatal("the trust boundary must name the related history as untrusted")
	}
}

// Without history the prompt is byte-for-byte what it was: the other
// goldens pin that, and this pins that whitespace-only history is none.
func TestAssembleBlankHistoryIsNoHistory(t *testing.T) {
	with, _ := Assemble(Input{Depth: config.DepthStandard, Rubric: fixtureRubric, Diff: fixtureDiff, History: " \n"})
	without, _ := Assemble(Input{Depth: config.DepthStandard, Rubric: fixtureRubric, Diff: fixtureDiff})
	if with != without {
		t.Fatal("blank history changed the prompt")
	}
}

// TestAssembleSpellsOutLineAsIntegerOrOmitted pins the schema's "line"
// member (om-3mn): the prompt asks for an integer, or no key at all when the
// finding is not about one line, with the function or symbol named in the
// detail instead. om reads a symbol there rather than failing the review —
// which is exactly why the prompt has to say what the field is for: the
// reviews that needed that read were reviewers naming a location in a field
// that cannot hold one.
func TestAssembleSpellsOutLineAsIntegerOrOmitted(t *testing.T) {
	got, err := Assemble(Input{Depth: config.DepthStandard, Rubric: fixtureRubric, Diff: fixtureDiff})
	if err != nil {
		t.Fatalf("Assemble: %v", err)
	}
	for _, want := range []string{
		`"line": <integer: line in that file, or omit the key when the finding is not about one line>`,
		"when the finding is not about one line, name the function or symbol there instead",
	} {
		if !strings.Contains(got, want) {
			t.Errorf("prompt does not contain %q; tail:\n%s", want, tail(got, 400))
		}
	}
}

// TestAssembleWithBeadGolden pins the "Bead" section (om-uq6): one short
// line naming the work item the change is for, so a reviewer can weigh the
// change against what it claims to implement.
func TestAssembleWithBeadGolden(t *testing.T) {
	got, err := Assemble(Input{
		Depth:  config.DepthStandard,
		Rubric: fixtureRubric,
		Diff:   fixtureDiff,
		Bead:   "om-uq6",
	})
	if err != nil {
		t.Fatalf("Assemble: %v", err)
	}
	golden := filepath.Join("testdata", "with_bead.golden")
	if *update {
		if err := os.WriteFile(golden, []byte(got), 0o644); err != nil {
			t.Fatalf("write golden: %v", err)
		}
	}
	want, err := os.ReadFile(golden)
	if err != nil {
		t.Fatalf("read golden (run with -update to create): %v", err)
	}
	if got != string(want) {
		t.Errorf("prompt differs from %s\n--- got ---\n%s\n--- want ---\n%s", golden, got, want)
	}
}

// TestAssembleWithoutBeadIsUnchanged confirms the section is omitted when no
// bead is given or the value is blank — the byte-identical default the other
// goldens depend on (their Bead is unset, so they fail here if this ever
// starts emitting a header unconditionally).
func TestAssembleWithoutBeadIsUnchanged(t *testing.T) {
	plain, err := Assemble(Input{Depth: config.DepthStandard, Rubric: fixtureRubric, Diff: fixtureDiff})
	if err != nil {
		t.Fatalf("Assemble: %v", err)
	}
	if strings.Contains(plain, "# Bead") {
		t.Errorf("prompt has a bead section with no bead given:\n%s", plain)
	}
	for name, bead := range map[string]string{"empty": "", "blank": " \n\t"} {
		t.Run(name, func(t *testing.T) {
			got, err := Assemble(Input{Depth: config.DepthStandard, Rubric: fixtureRubric, Diff: fixtureDiff, Bead: bead})
			if err != nil {
				t.Fatalf("Assemble: %v", err)
			}
			if got != plain {
				t.Errorf("Bead = %q changed the prompt", bead)
			}
		})
	}
}

// TestAssembleBeadSectionPlacement pins where the bead line sits: after the
// repository context block (it is the same kind of framing) and before the
// prior findings, which are about the work rather than about what the work
// is. A section landing on the other side of the prior findings would read
// as part of the classification instructions.
func TestAssembleBeadSectionPlacement(t *testing.T) {
	got, err := Assemble(Input{
		Depth:         config.DepthStandard,
		Rubric:        fixtureRubric,
		Context:       "This repo favors small functions.",
		Diff:          fixtureDiff,
		Bead:          "om-uq6",
		PriorFindings: fixturePriorFindings,
	})
	if err != nil {
		t.Fatalf("Assemble: %v", err)
	}
	context := strings.Index(got, "# Repository context")
	bead := strings.Index(got, "# Bead")
	prior := strings.Index(got, "# Prior findings")
	if context < 0 || bead < 0 || prior < 0 {
		t.Fatalf("section missing (context %d, bead %d, prior %d):\n%s", context, bead, prior, got)
	}
	if !(context < bead && bead < prior) {
		t.Errorf("bead section must sit between repository context and prior findings (%d, %d, %d)", context, bead, prior)
	}
	if !strings.Contains(got, "This change is tracked as bead om-uq6.") {
		t.Errorf("prompt does not name the bead:\n%s", got)
	}
}
