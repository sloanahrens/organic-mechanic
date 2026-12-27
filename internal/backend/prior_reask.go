package backend

import (
	"context"
	"fmt"
	"os"

	"github.com/sloanahrens/organic-mechanic/internal/prompt"
	"github.com/sloanahrens/organic-mechanic/internal/verdict"
)

// priorReask asks the backend once more with prompt.PriorFindingsOnly when an
// accepted first answer carries no prior_findings member (om-alfx): only the
// prior-finding fields change, so om resolves no id itself and score and
// findings stay the first answer's. It runs only after the first answer was
// read, so a run spawns at most twice; failure or refusal keeps the first result.
func priorReask(ctx context.Context, argv []string, dir, original, firstAnswer string, res *verdict.Result, priorIDs []string) *verdict.Result {
	if len(priorIDs) == 0 || !res.PriorFindingsOmitted {
		return res
	}
	answer, err := runBackend(ctx, argv, dir, prompt.PriorFindingsOnly(original, firstAnswer, priorIDs))
	if err == nil {
		err = res.ReclassifyPriorFindings(unfence(answer), priorIDs)
	}
	if err != nil {
		fmt.Fprintf(os.Stderr, "om: prior_findings: re-ask not used: %v; the first result stands\n", err)
		return res
	}
	fmt.Fprintf(os.Stderr, "om: verdict: prior_findings: re-asked the backend once and used the second answer's classification\n")
	return res
}
