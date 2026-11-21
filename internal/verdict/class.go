package verdict

// ApplyClassRule applies om's class rule to r: a finding of severity minor and
// class process is reported at severity info, in every round. The score is the
// reviewer's and is not recomputed; no other finding changes.
func (r *Result) ApplyClassRule() {
	for i := range r.Findings {
		if r.Findings[i].Severity == SeverityMinor && r.Findings[i].Class == ClassProcess {
			r.Findings[i].Severity = SeverityInfo
		}
	}
}
