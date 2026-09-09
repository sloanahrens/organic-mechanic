// Package prompt assembles the review prompt handed to the reviewer
// backend: depth-scaled instructions, the repo rubric, the changed-file
// list, the unified diff, and the response format the backend must emit.
// Assembly is deterministic — identical inputs produce identical prompts —
// so prompts are pinned by golden-file tests.
package prompt

import (
	"errors"
	"fmt"
	"strings"

	"github.com/sloanahrens/organic-mechanic/internal/config"
	"github.com/sloanahrens/organic-mechanic/internal/gitdiff"
)

// Input carries everything prompt assembly consumes.
type Input struct {
	Depth   config.Depth
	Rubric  []config.Criterion
	Context string
	Diff    *gitdiff.Result
}

// depthInstructions maps each review depth to its effort framing.
var depthInstructions = map[config.Depth]string{
	config.DepthQuick: "Scan for serious problems only: correctness bugs, security issues, and " +
		"data loss. Do not comment on style or minor cleanups. Report only findings " +
		"that would justify blocking a merge.",
	config.DepthStandard: "Perform a thorough review: correctness, security, error handling, test " +
		"coverage, and clarity. Report findings that matter; skip nitpicks.",
	config.DepthDeep: "Perform an exhaustive review: correctness, security, error handling, " +
		"concurrency, edge cases, test coverage, API design, and maintainability. " +
		"Trace data flows across the change and consider adversarial inputs. " +
		"Report anything of substance, at any severity.",
}

// Assemble renders the full review prompt for the given input.
func Assemble(in Input) (string, error) {
	inst, ok := depthInstructions[in.Depth]
	if !ok {
		return "", fmt.Errorf("prompt: unknown depth %q", in.Depth)
	}
	if in.Diff == nil || strings.TrimSpace(in.Diff.Text) == "" {
		return "", errors.New("prompt: diff is empty; nothing to review")
	}

	var b strings.Builder
	b.WriteString("You are an editorial code reviewer. Review the change below and respond\n")
	b.WriteString("with a single JSON verdict document on stdout.\n")

	b.WriteString("\n# Review depth: ")
	b.WriteString(string(in.Depth))
	b.WriteString("\n\n")
	b.WriteString(inst)
	b.WriteString("\n")

	b.WriteString("\n# Rubric\n\n")
	if len(in.Rubric) == 0 {
		b.WriteString("No repo-specific rubric is configured. Apply a general editorial review:\n")
		b.WriteString("correctness first, then clarity and maintainability.\n")
	} else {
		b.WriteString("Weigh your review by these criteria (higher weight = more emphasis):\n\n")
		for _, c := range in.Rubric {
			fmt.Fprintf(&b, "- %s (weight %v)", c.Name, c.Weight)
			if c.Guidance != "" {
				b.WriteString(": ")
				b.WriteString(c.Guidance)
			}
			b.WriteString("\n")
		}
	}

	if ctx := strings.TrimSpace(in.Context); ctx != "" {
		b.WriteString("\n# Repository context\n\n")
		b.WriteString(ctx)
		b.WriteString("\n")
	}

	b.WriteString("\n# Changed files\n\n")
	if len(in.Diff.Files) == 0 {
		b.WriteString("(none listed)\n")
	} else {
		for _, f := range in.Diff.Files {
			b.WriteString("- ")
			b.WriteString(f)
			b.WriteString("\n")
		}
	}

	b.WriteString("\n# Diff\n\n")
	b.WriteString(in.Diff.Text)
	if !strings.HasSuffix(in.Diff.Text, "\n") {
		b.WriteString("\n")
	}

	b.WriteString(responseFormat)
	return b.String(), nil
}

// responseFormat spells out the backend's side of the contract: one JSON
// verdict document on stdout, nothing else. It must stay in sync with the
// verdict package's schema and the contract documented in the README.
const responseFormat = `
# Response format

Respond with exactly one JSON object on stdout and nothing else — no prose,
no code fences. Schema:

{
  "score": <number, 0.0-1.0: overall quality of the change>,
  "verdict": <"approve" or "request_changes">,
  "summary": <string: one-paragraph overall assessment>,
  "findings": [
    {
      "severity": <"critical", "major", "minor", or "info">,
      "path": <string: file the finding is in>,
      "line": <integer, optional: line in that file>,
      "title": <string: short name of the issue>,
      "detail": <string: what is wrong and why it matters>
    }
  ]
}

An empty findings array is valid for a clean change.
`
