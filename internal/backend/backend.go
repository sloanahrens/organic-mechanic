// Package backend runs the configured reviewer command: the assembled
// prompt goes to its stdin, and its stdout must be a single JSON verdict
// document. Any deviation — failed exec, nonzero exit, output that does not
// parse or validate — is an execution error; a verdict is never invented on
// the backend's behalf. The command is executed directly (argv, no shell),
// so backend identity is pure configuration.
package backend

import (
	"context"
	"errors"
	"fmt"
	"os/exec"
	"strings"

	"github.com/sloanahrens/organic-mechanic/internal/verdict"
)

// Run executes the backend argv, writes prompt to its stdin, and parses
// its stdout as a verdict document. When priorFindingIDs is non-empty (the
// caller supplied --prior-findings with at least one entry), a response
// that omits prior_findings, or that does not classify exactly those ids,
// is treated as malformed output — the classification the prompt asked
// for is not optional once requested. An empty priorFindingIDs behaves
// like Parse: nothing was asked, so nothing is required.
func Run(ctx context.Context, argv []string, prompt string, priorFindingIDs []string) (*verdict.Result, error) {
	if len(argv) == 0 || argv[0] == "" {
		return nil, errors.New("backend: command must name a program")
	}
	cmd := exec.CommandContext(ctx, argv[0], argv[1:]...)
	cmd.Stdin = strings.NewReader(prompt)
	var stdout, stderr strings.Builder
	cmd.Stdout = &stdout
	cmd.Stderr = &stderr

	if err := cmd.Run(); err != nil {
		// Context death is the caller's signal (timeout/cancel), more
		// actionable than the SIGKILL exit it induces. The stderr tail
		// still rides along: a backend that was failing when the deadline
		// hit must not have its diagnostics masked as a bare timeout.
		if ctx.Err() != nil {
			return nil, fmt.Errorf("backend: %s: %w%s", argv[0], ctx.Err(), stderrTail(stderr.String()))
		}
		return nil, fmt.Errorf("backend: %s: %w%s", argv[0], err, stderrTail(stderr.String()))
	}

	var res *verdict.Result
	var err error
	if len(priorFindingIDs) > 0 {
		res, err = verdict.ParseWithPriorFindings([]byte(stdout.String()), priorFindingIDs)
	} else {
		res, err = verdict.Parse([]byte(stdout.String()))
	}
	if err != nil {
		return nil, fmt.Errorf("backend: %s: malformed output: %w", argv[0], err)
	}
	return res, nil
}

// stderrTail formats captured stderr for inclusion in an error message,
// keeping only the last few lines so diagnostics stay readable.
func stderrTail(s string) string {
	s = strings.TrimSpace(s)
	if s == "" {
		return ""
	}
	const keep = 5
	lines := strings.Split(s, "\n")
	if len(lines) > keep {
		lines = lines[len(lines)-keep:]
	}
	return "; stderr: " + strings.Join(lines, "\n")
}
