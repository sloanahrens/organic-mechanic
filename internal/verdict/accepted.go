package verdict

import (
	"fmt"
	"strings"
	"unicode/utf8"
)

// CheckAccepted keeps an accepted entry only when its trimmed quote is at least
// 30 characters and appears verbatim in workItem. Every other entry moves to
// Unresolved, and every entry does when workItem is blank. It returns one line
// per entry moved, naming its id and why.
func (r *Result) CheckAccepted(workItem string) []string {
	p := r.PriorFindings
	if p == nil {
		return nil
	}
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
		case !strings.Contains(workItem, quote):
			why = "quote is not verbatim in the work item"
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
