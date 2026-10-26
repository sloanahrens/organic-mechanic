package e2e

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// TestPriorFindingsAloneKeepsTheRoundsOut runs the review with --prior-findings
// and no round flags, against the echo-prior stub: it returns the prompt it was
// given and classifies the one prior finding. The prompt must carry the
// classification section and none of the sections that the round, work item
// and policy flags add, so with those flags absent the prompt is what it was
// before they existed, and the verdict still comes back approved.
func TestPriorFindingsAloneKeepsTheRoundsOut(t *testing.T) {
	dir := initRepo(t, "echo-prior", nil)
	findingsPath := filepath.Join(t.TempDir(), "prior.json")
	findings := `[{"id":"aaaaaaaaaaaa","severity":"major","path":"greet.go","line":3,"title":"wrong greeting","attempt":1}]`
	if err := os.WriteFile(findingsPath, []byte(findings), 0o644); err != nil {
		t.Fatal(err)
	}
	stdinDiff := git(t, dir, "diff", "main", "feature")
	res := runOM(t, dir, stdinDiff, "review", "--stdin", "--prior-findings", findingsPath)
	if res.exit != 0 {
		t.Fatalf("exit = %d, want 0\nstderr:\n%s", res.exit, res.stderr)
	}
	v := parseVerdict(t, res.stdout)
	if v.PriorFindings == nil || len(v.PriorFindings.Resolved) != 1 {
		t.Errorf("PriorFindings = %+v, want the one resolved entry", v.PriorFindings)
	}
	prompt := v.Summary
	if !strings.Contains(prompt, "# Prior findings") {
		t.Errorf("prompt lacks the prior-findings section")
	}
	for _, unwanted := range []string{"# Earlier rounds", "# Work item", "# Town policy"} {
		if strings.Contains(prompt, unwanted) {
			t.Errorf("prompt with --prior-findings alone carries %q", unwanted)
		}
	}
}
