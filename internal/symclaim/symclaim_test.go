package symclaim

import (
	"errors"
	"strings"
	"testing"

	"github.com/sloanahrens/organic-mechanic/internal/verdict"
)

// TestSymbols pins the reading of a finding's claim. The titles are the ones
// the reviews of om-uen actually wrote, plus the prose that must not be read
// as a symbol list.
func TestSymbols(t *testing.T) {
	const diff = "--- a/client_test.go\n+++ b/client_test.go\n+	failingWriter := newFailingWriter()\n" +
		"+	canonicalPath, Resolve, Options, Refusal, ExitRefused, Program and vars\n"

	cases := []struct {
		name   string
		title  string
		detail string
		want   []string
	}{
		{
			name:  "used but never declared",
			title: "failingWriter is used but never declared",
			want:  []string{"failingWriter"},
		},
		{
			name:  "called but not defined in the diff",
			title: "ValidateVersion is called but not defined in the diff",
			want:  []string{"ValidateVersion"},
		},
		{
			name:  "a kind noun between the list and the claim",
			title: "Options type is referenced but not defined in the changed files",
			want:  []string{"Options"},
		},
		{
			name:  "a list, including a plain lowercase name the diff uses",
			title: "canonicalPath, Resolve, Options, Refusal, ExitRefused, Program and vars are used but not defined",
			want:  []string{"canonicalPath", "Resolve", "Options", "Refusal", "ExitRefused", "Program", "vars"},
		},
		{
			name:  "not defined",
			title: "jsonErrorFrom is not defined",
			want:  []string{"jsonErrorFrom"},
		},
		{
			name:  "undefined",
			title: "failingWriter is undefined",
			want:  []string{"failingWriter"},
		},
		{
			name:  "a pronoun between the list and the claim",
			title: "the test uses failingWriter, which is not defined",
			want:  []string{"failingWriter"},
		},
		{
			name:   "the claim in the detail when the title says nothing",
			title:  "undeclared symbol",
			detail: "failingWriter is used but never declared in the diff",
			want:   []string{"failingWriter"},
		},
		{
			name:  "the symbols after the cue",
			title: "Undeclared symbol: failingWriter",
			want:  []string{"failingWriter"},
		},
		{
			name:  "prose about behaviour is not a symbol list",
			title: "the check is not defined for empty input",
			want:  nil,
		},
		{
			name:  "a plain lowercase name is a symbol only when the diff uses it",
			title: "helper is used but never declared",
			want:  nil,
		},
		{
			name:  "a list with one unreadable name is not read at all",
			title: "canonicalPath and widget are used but not defined",
			want:  nil,
		},
		{
			name:  "a claim with no symbol",
			title: "the error is not defined",
			want:  nil,
		},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			got := Symbols(c.title, c.detail, diff)
			if strings.Join(got, ",") != strings.Join(c.want, ",") {
				t.Errorf("Symbols(%q, %q) = %v, want %v", c.title, c.detail, got, c.want)
			}
		})
	}
}

// located is a Locate fake: symbol → paths, with "err" making every lookup
// fail.
func located(files map[string][]string, err error) Locate {
	return func(symbol string) ([]string, error) {
		if err != nil {
			return nil, err
		}
		return files[symbol], nil
	}
}

// TestResolve pins when a claim is lowered and, more importantly, every case
// in which it is not.
func TestResolve(t *testing.T) {
	const diff = "+	helperVar := helperCall()\n"
	claim := verdict.Finding{
		Severity: verdict.SeverityMajor,
		Path:     "client.go",
		Title:    "helperVar is used but never declared",
		Detail:   "the change uses helperVar without declaring it",
	}

	cases := []struct {
		name       string
		findings   []verdict.Finding
		changed    []string
		locate     Locate
		wantSev    []verdict.Severity
		wantDetail string // substring required on the finding lowered
		wantErr    bool
	}{
		{
			name:       "declared in a file the change does not touch",
			findings:   []verdict.Finding{claim},
			locate:     located(map[string][]string{"helperVar": {"internal/util/decl.go"}}, nil),
			wantSev:    []verdict.Severity{verdict.SeverityInfo},
			wantDetail: "helperVar at internal/util/decl.go — declared outside this change",
		},
		{
			name:     "declared only in a changed file keeps the major",
			findings: []verdict.Finding{claim},
			changed:  []string{"internal/util/decl.go"},
			locate:   located(map[string][]string{"helperVar": {"internal/util/decl.go"}}, nil),
			wantSev:  []verdict.Severity{verdict.SeverityMajor},
		},
		{
			name:     "a symbol the tree does not have keeps the major",
			findings: []verdict.Finding{claim},
			locate:   located(map[string][]string{}, nil),
			wantSev:  []verdict.Severity{verdict.SeverityMajor},
		},
		{
			name:     "a failed lookup keeps the major",
			findings: []verdict.Finding{claim},
			locate:   located(nil, errors.New("not a repository")),
			wantSev:  []verdict.Severity{verdict.SeverityMajor},
			wantErr:  true,
		},
		{
			name: "one symbol of a multi-symbol claim missing keeps the major",
			findings: []verdict.Finding{{
				Severity: verdict.SeverityMajor,
				Path:     "a.go",
				Title:    "helperVar and helperCall are used but not defined",
				Detail:   "two names",
			}},
			locate:  located(map[string][]string{"helperVar": {"decl.go"}}, nil),
			wantSev: []verdict.Severity{verdict.SeverityMajor},
		},
		{
			name: "a critical is not lowered",
			findings: []verdict.Finding{{
				Severity: verdict.SeverityCritical,
				Path:     "a.go",
				Title:    "helperVar is used but never declared",
				Detail:   "the build breaks",
			}},
			locate:  located(map[string][]string{"helperVar": {"decl.go"}}, nil),
			wantSev: []verdict.Severity{verdict.SeverityCritical},
		},
		{
			name: "a finding that makes no claim is untouched",
			findings: []verdict.Finding{{
				Severity: verdict.SeverityMajor,
				Path:     "a.go",
				Title:    "the retry loop never resets",
				Detail:   "helperVar is incremented once",
			}},
			locate:  located(map[string][]string{"helperVar": {"decl.go"}}, nil),
			wantSev: []verdict.Severity{verdict.SeverityMajor},
		},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			res := &verdict.Result{Findings: c.findings}
			outcomes, err := Resolve(res, c.changed, diff, c.locate)
			if (err != nil) != c.wantErr {
				t.Fatalf("Resolve error = %v, want error %v", err, c.wantErr)
			}
			for i, want := range c.wantSev {
				if got := res.Findings[i].Severity; got != want {
					t.Errorf("findings[%d].Severity = %q, want %q", i, got, want)
				}
			}
			if c.wantDetail != "" {
				if !strings.Contains(res.Findings[0].Detail, c.wantDetail) {
					t.Errorf("lowered detail = %q, want it to hold %q", res.Findings[0].Detail, c.wantDetail)
				}
				if !strings.Contains(res.Findings[0].Detail, "the change uses helperVar without declaring it") {
					t.Errorf("lowered detail lost the reviewer's own text: %q", res.Findings[0].Detail)
				}
			}
			if len(outcomes) > 0 && res.Findings[0].Severity != verdict.SeverityInfo {
				t.Errorf("outcome reported for a finding that was not lowered")
			}
		})
	}
}
