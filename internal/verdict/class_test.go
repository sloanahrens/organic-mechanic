package verdict

import "testing"

// TestApplyClassRule is the table for the class rule (om-ao8d): a minor
// finding of class process becomes info. The other rows are what the rule
// must leave alone, and each keeps the score the reviewer gave.
func TestApplyClassRule(t *testing.T) {
	cases := []struct {
		name     string
		severity Severity
		class    Class
		want     Severity
	}{
		{"minor process becomes info", SeverityMinor, ClassProcess, SeverityInfo},
		{"major process is unchanged", SeverityMajor, ClassProcess, SeverityMajor},
		{"minor comment is unchanged", SeverityMinor, ClassComment, SeverityMinor},
		{"minor with no class is unchanged", SeverityMinor, "", SeverityMinor},
		{"info process is unchanged", SeverityInfo, ClassProcess, SeverityInfo},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			r := &Result{Score: 0.8, Findings: []Finding{{Severity: tc.severity, Class: tc.class, Path: "a.go", Title: "t"}}}
			r.ApplyClassRule()
			if got := r.Findings[0].Severity; got != tc.want {
				t.Errorf("severity = %q, want %q", got, tc.want)
			}
			if r.Score != 0.8 {
				t.Errorf("Score = %v, want the reviewer's 0.8: the score is never recomputed", r.Score)
			}
		})
	}
}
