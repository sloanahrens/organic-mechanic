package verdict

import (
	"fmt"
	"strings"
	"unicode/utf8"
)

// decisionCommentsHeading is the unprefixed line gastown writes before a work
// item's decision comments. The description ends at the first exact match.
const decisionCommentsHeading = "## Decision comments"

// workItemDescription returns the work item text before the first line that is
// exactly decisionCommentsHeading, or the whole text when there is no such line.
func workItemDescription(workItem string) string {
	lines := strings.Split(workItem, "\n")
	for i, line := range lines {
		if line == decisionCommentsHeading {
			return strings.Join(lines[:i], "\n")
		}
	}
	return workItem
}

// CheckAccepted keeps an accepted entry only when its trimmed quote is at least
// 30 characters and appears verbatim in the work item description, above
// decisionCommentsHeading. Every other entry moves to Unresolved, and every
// entry does when workItem is blank. It returns one line per entry moved,
// naming its id and why.
func (r *Result) CheckAccepted(workItem string) []string {
	p := r.PriorFindings
	if p == nil {
		return nil
	}
	description := workItemDescription(workItem)
	var lines []string
	var kept []AcceptedFinding
	for _, a := range p.Accepted {
		quote := strings.TrimSpace(a.Quote)
		var why string
		switch {
		case strings.TrimSpace(workItem) == "":
			why = "no work item text to check the quote against"
		case utf8.RuneCountInString(quote) < 30:
			why = "quote is under 30 characters"
		case !strings.Contains(description, quote):
			if strings.Contains(workItem, quote) {
				why = "quote is only in the comments"
			} else {
				why = "quote is not verbatim in the work item"
			}
		default:
			kept = append(kept, a)
			continue
		}
		p.Unresolved = append(p.Unresolved, a.ID)
		lines = append(lines, fmt.Sprintf("accepted prior finding %s moved to unresolved: %s", a.ID, why))
	}
	p.Accepted = kept
	return lines
}
