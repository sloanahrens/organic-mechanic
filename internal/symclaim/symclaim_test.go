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
	const diff = "--- a/client_test.go\n+++ b/client_test.go\n+\tfailingWriter := newFailingWriter()\n" +
		"+\tcanonicalPath, Resolve, Options, Refusal, ExitRefused, Program and vars\n"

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

// fakeTree is the checkout a test writes down: the lines each symbol is
// mentioned on, and the files those lines are in. A Go file a test does not
// spell out is in package p, the one package every such file shares, so a row
// about build constraints is not also a row about packages. A readError makes
// Read fail for one path, the way a file that vanished between the search and
// the read does.
type fakeTree struct {
	occurrences map[string][]Occurrence
	files       map[string]string
	readError   string
	lookupError error
}

func (f fakeTree) Occurrences(symbol string) ([]Occurrence, error) {
	if f.lookupError != nil {
		return nil, f.lookupError
	}
	return f.occurrences[symbol], nil
}

func (f fakeTree) Read(path string) (string, error) {
	if path == f.readError {
		return "", errors.New("no such file")
	}
	if src, ok := f.files[path]; ok || !strings.HasSuffix(path, ".go") {
		return src, nil
	}
	return "package p\n", nil
}

// TestDeclares pins what counts as a declaration: the finding says the symbol
// is missing, so a line that only mentions it leaves the claim standing, and a
// declaration the finding's own name could not reach from where it is written
// is not about that finding at all. Each case is one line of the tree, with the
// file it sits in and the file the finding names.
func TestDeclares(t *testing.T) {
	const (
		blockFile = `package util

const (
	helperVar = 1
	otherVar  = 2
)

func use() {
	helperVar = 3
}
`
	)

	cases := []struct {
		name    string
		path    string
		finding string
		line    int
		text    string
		symbol  string
		files   map[string]string
		want    bool
	}{
		{name: "a function", path: "a.go", finding: "a.go", line: 1, text: "func ValidateVersion(opts Options) error {", symbol: "ValidateVersion", want: true},
		{name: "a generic function", path: "a.go", finding: "a.go", line: 1, text: "func ValidateVersion[T any](v T) error {", symbol: "ValidateVersion", want: true},
		{name: "a method", path: "a.go", finding: "a.go", line: 1, text: "func (o Options) ValidateVersion() error {", symbol: "ValidateVersion", want: true},
		{name: "a type", path: "a.go", finding: "a.go", line: 1, text: "type Options struct {", symbol: "Options", want: true},
		{name: "a const", path: "a.go", finding: "a.go", line: 1, text: "const Options = 3", symbol: "Options", want: true},
		{name: "a var", path: "a.go", finding: "a.go", line: 1, text: "var Options = map[string]bool{}", symbol: "Options", want: true},
		{name: "a name in a const group", path: "a.go", finding: "a.go", line: 4, text: "\thelperVar = 1", symbol: "helperVar", files: map[string]string{"a.go": blockFile}, want: true},
		{name: "an assignment inside a function", path: "a.go", finding: "a.go", line: 9, text: "\thelperVar = 3", symbol: "helperVar", files: map[string]string{"a.go": blockFile}, want: false},
		{name: "a call site", path: "a.go", finding: "a.go", line: 1, text: "\tfailingWriter{}", symbol: "failingWriter", want: false},
		{name: "a comment", path: "a.go", finding: "a.go", line: 1, text: "// failingWriter is used but never declared", symbol: "failingWriter", want: false},
		{name: "a string", path: "a.go", finding: "a.go", line: 1, text: `s := "failingWriter is used but never declared"`, symbol: "failingWriter", want: false},
		{name: "a short declaration", path: "a.go", finding: "a.go", line: 1, text: "failingWriter := newFailingWriter()", symbol: "failingWriter", want: false},
		{name: "a comparison", path: "a.go", finding: "a.go", line: 1, text: "failingWriter == nil", symbol: "failingWriter", want: false},
		{name: "a declaration in another directory", path: "a/a.go", finding: "b/b.go", line: 1, text: "type Options struct {", symbol: "Options", want: false},
		{name: "a declaration in the same directory", path: "b/other.go", finding: "b/b.go", line: 1, text: "type Options struct {", symbol: "Options", want: true},
		{name: "a declaration in a directory below the finding's", path: "b/inner/a.go", finding: "b/b.go", line: 1, text: "type Options struct {", symbol: "Options", want: false},
		{name: "a _test.go declaration for a finding outside one", path: "a_test.go", finding: "a.go", line: 1, text: "func helper() {", symbol: "helper", want: false},
		{name: "a _test.go declaration for a finding in a test file", path: "a_test.go", finding: "b_test.go", line: 1, text: "func helper() {", symbol: "helper", want: true},
		{name: "a finding with no path", path: "a.go", finding: "", line: 1, text: "type Options struct {", symbol: "Options", want: false},
		{name: "a shell function", path: "run.sh", finding: "run.sh", line: 1, text: "canonicalPath() {", symbol: "canonicalPath", want: true},
		{name: "a shell function keyword", path: "run.sh", finding: "run.sh", line: 1, text: "function canonicalPath {", symbol: "canonicalPath", want: true},
		{name: "a shell assignment", path: "run.sh", finding: "run.sh", line: 1, text: "canonicalPath=/usr/bin/realpath", symbol: "canonicalPath", want: false},
		{name: "a shell function in another directory", path: "lib/run.sh", finding: "bin/run.sh", line: 1, text: "canonicalPath() {", symbol: "canonicalPath", want: false},
		{name: "a shell function in the same directory", path: "bin/helper.sh", finding: "bin/run.sh", line: 1, text: "canonicalPath() {", symbol: "canonicalPath", want: true},
		{name: "a Go declaration for a shell finding", path: "bin/decl.go", finding: "bin/run.sh", line: 1, text: "type canonicalPath struct{}", symbol: "canonicalPath", want: false},
		{name: "a shell declaration for a Go finding", path: "bin/helper.sh", finding: "bin/run.go", line: 1, text: "canonicalPath() {", symbol: "canonicalPath", want: false},
		{name: "a Go declaration for a finding in a document", path: "a/a.go", finding: "a/README.md", line: 1, text: "type Options struct {", symbol: "Options", want: false},
		{name: "a document that names the symbol", path: "README.md", finding: "a.go", line: 1, text: "`failingWriter` is used by the test", symbol: "failingWriter", want: false},
		{name: "a language om cannot read", path: "main.rs", finding: "a.go", line: 1, text: "fn failingWriter() {}", symbol: "failingWriter", want: false},
		{name: "a windows-only declaration for a linux finding", path: "b/c_windows.go", finding: "b/b_linux.go", line: 1, text: "type Options struct {", symbol: "Options", want: false},
		{name: "a linux declaration for a linux finding", path: "b/c_linux.go", finding: "b/b_linux.go", line: 1, text: "type Options struct {", symbol: "Options", want: true},
		{name: "an untagged declaration for a linux finding", path: "b/c.go", finding: "b/b_linux.go", line: 1, text: "type Options struct {", symbol: "Options", want: true},
		{name: "a unix declaration for a linux finding", path: "b/c.go", finding: "b/b_linux.go", line: 1, text: "type Options struct {", symbol: "Options", files: map[string]string{"b/c.go": "//go:build unix\n\npackage p\n"}, want: true},
		{name: "a unix declaration for a windows finding", path: "b/c.go", finding: "b/b_windows.go", line: 1, text: "type Options struct {", symbol: "Options", files: map[string]string{"b/c.go": "//go:build unix\n\npackage p\n"}, want: false},
		{name: "a declaration whose build constraint excludes the finding's", path: "b/c.go", finding: "b/b.go", line: 1, text: "type Options struct {", symbol: "Options",
			files: map[string]string{"b/c.go": "//go:build !linux\n\npackage p\n", "b/b.go": "//go:build linux\n\npackage p\n"}, want: false},
		{name: "a declaration whose build constraint the finding's allows", path: "b/c.go", finding: "b/b.go", line: 1, text: "type Options struct {", symbol: "Options",
			files: map[string]string{"b/c.go": "//go:build !windows\n\npackage p\n", "b/b.go": "//go:build linux\n\npackage p\n"}, want: true},
		{name: "a declaration that no build can hold with the finding's", path: "b/c.go", finding: "b/b.go", line: 1, text: "type Options struct {", symbol: "Options",
			files: map[string]string{"b/c.go": "//go:build linux && windows\n\npackage p\n"}, want: false},
		{name: "a declaration in an ignored file", path: "b/gen.go", finding: "b/b.go", line: 1, text: "type Options struct {", symbol: "Options",
			files: map[string]string{"b/gen.go": "//go:build ignore\n\npackage p\n"}, want: false},
		{name: "a declaration in a package b for a finding in external package b_test", path: "b/b.go", finding: "b/b_test.go", line: 1, text: "type Options struct {", symbol: "Options",
			files: map[string]string{"b/b.go": "package b\n\ntype Options struct {}\n", "b/b_test.go": "package b_test\n"}, want: false},
		{name: "a declaration in external package b_test for a finding in package b", path: "b/x_test.go", finding: "b/b.go", line: 1, text: "type Options struct {", symbol: "Options",
			files: map[string]string{"b/x_test.go": "package b_test\n", "b/b.go": "package b\n"}, want: false},
		{name: "a declaration in package b for an internal test file in package b", path: "b/b.go", finding: "b/b_test.go", line: 1, text: "type Options struct {", symbol: "Options",
			files: map[string]string{"b/b.go": "package b\n\ntype Options struct {}\n", "b/b_test.go": "package b\n"}, want: true},
		{name: "a declaration in external package b_test for a finding in external package b_test", path: "b/x_test.go", finding: "b/y_test.go", line: 1, text: "type Options struct {", symbol: "Options",
			files: map[string]string{"b/x_test.go": "package b_test\n", "b/y_test.go": "package b_test\n"}, want: true},
	}

	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			tree := fakeTree{files: c.files}
			got, err := declares(Occurrence{Path: c.path, Line: c.line, Text: c.text}, c.symbol, c.finding, tree.Read)
			if err != nil {
				t.Fatalf("declares: %v", err)
			}
			if got != c.want {
				t.Errorf("declares(%q in %s, finding %s) = %v, want %v", c.text, c.path, c.finding, got, c.want)
			}
		})
	}
}

// TestResolveRecordsTheCheck pins the line Resolve appends for each symbol of a
// major it does not lower: where the check found the symbol's declaration, or
// that the tree has none (om-12vl). A lowered finding keeps the existing note
// alone, and a finding that names no symbol keeps its detail.
func TestResolveRecordsTheCheck(t *testing.T) {
	const (
		diff     = "+\thelperVar := helperCall()\n"
		original = "the change uses helperVar without declaring it"
		title    = "helperVar is used but never declared"
		optClaim = "b/b.go uses Options without declaring it"
		optTitle = "Options is used but never declared"
	)
	major := func(path, claim, detail string) verdict.Finding {
		return verdict.Finding{Severity: verdict.SeverityMajor, Path: path, Title: claim, Detail: detail}
	}
	helperAt := func(path string, line int, text string) fakeTree {
		return fakeTree{occurrences: map[string][]Occurrence{"helperVar": {{Path: path, Line: line, Text: text}}}}
	}

	cases := []struct {
		name       string
		finding    verdict.Finding
		changed    []string
		tree       fakeTree
		wantSev    verdict.Severity
		wantDetail string
		wantErr    bool
	}{
		{"declared in a changed file", major("client.go", title, original), []string{"decl.go"},
			helperAt("decl.go", 41, "type helperVar struct{}"), verdict.SeverityMajor,
			original + "\nom symbol check: helperVar: declared at decl.go:41 in the changed files", false},
		{"declared in another directory", major("b/b.go", optTitle, optClaim), nil,
			fakeTree{occurrences: map[string][]Occurrence{"Options": {{Path: "a/a.go", Line: 3, Text: "type Options struct{}"}}}}, verdict.SeverityMajor,
			optClaim + "\nom symbol check: Options: declared at a/a.go:3 in another directory than the finding's", false},
		{"declared in a test file", major("client.go", title, original), nil,
			helperAt("a_test.go", 5, "func helperVar() {"), verdict.SeverityMajor,
			original + "\nom symbol check: helperVar: declared at a_test.go:5, in a test file", false},
		{"declared in the finding's directory, in no build the finding compiles with", major("b/b.go", optTitle, optClaim), nil,
			fakeTree{
				occurrences: map[string][]Occurrence{"Options": {{Path: "b/c.go", Line: 3, Text: "type Options struct{}"}}},
				files:       map[string]string{"b/b.go": "//go:build linux\n\npackage p\n", "b/c.go": "//go:build !linux\n\npackage p\n"}},
			verdict.SeverityMajor,
			optClaim + "\nom symbol check: Options: declared at b/c.go:3, in the finding's directory", false},
		{"no declaration in the tree", major("client.go", title, original), nil, fakeTree{}, verdict.SeverityMajor,
			original + "\nom symbol check: helperVar: no declaration om reads found in the tree", false},
		{"a declaration in a language om does not read is not a declaration", major("client.go", title, original), nil,
			fakeTree{occurrences: map[string][]Occurrence{"helperVar": {{Path: "helper.py", Line: 4, Text: "def helperVar():"}}}}, verdict.SeverityMajor,
			original + "\nom symbol check: helperVar: no declaration om reads found in the tree", false},
		{"a non-ASCII path is written in ASCII", major("b/b.go", optTitle, optClaim), nil,
			fakeTree{occurrences: map[string][]Occurrence{"Options": {{Path: "dé/decl.go", Line: 3, Text: "type Options struct{}"}}}}, verdict.SeverityMajor,
			optClaim + "\nom symbol check: Options: declared at d?/decl.go:3 in another directory than the finding's", false},
		{"one line per symbol", major("client.go", "helperVar and helperCall are used but not defined", original), []string{"decl.go"},
			helperAt("decl.go", 3, "var helperVar = 1"), verdict.SeverityMajor,
			original + "\nom symbol check: helperVar: declared at decl.go:3 in the changed files\nom symbol check: helperCall: no declaration om reads found in the tree", false},
		{"a lowered finding keeps the existing note only", major("client.go", title, original), nil,
			helperAt("decl.go", 41, "type helperVar struct{}"), verdict.SeverityInfo,
			original + " (om: helperVar at decl.go:41 — declared outside this change)", false},
		{"a finding that names no symbol is unchanged", major("a.go", "the retry loop never resets", "helperVar is incremented once"), nil,
			helperAt("decl.go", 3, "var helperVar = 1"), verdict.SeverityMajor, "helperVar is incremented once", false},
		{"a failed lookup adds no line", major("client.go", title, original), nil,
			fakeTree{lookupError: errors.New("not a repository")}, verdict.SeverityMajor, original, true},
		{"a file that cannot be read for the note adds no line", major("client.go", "helperCall and helperVar are used but not defined", original), nil,
			// helperCall has no declaration, so the lowering check stops there; the note for helperVar then reads decl.go, which fails.
			fakeTree{occurrences: map[string][]Occurrence{"helperVar": {{Path: "decl.go", Line: 3, Text: "\thelperVar = 1"}}}, readError: "decl.go"},
			verdict.SeverityMajor, original, true},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			res := &verdict.Result{Findings: []verdict.Finding{c.finding}}
			_, err := Resolve(res, c.changed, diff, c.tree)
			if (err != nil) != c.wantErr {
				t.Fatalf("Resolve error = %v, want error %v", err, c.wantErr)
			}
			if got := res.Findings[0]; got.Severity != c.wantSev || got.Detail != c.wantDetail {
				t.Errorf("got %s %q, want %s %q", got.Severity, got.Detail, c.wantSev, c.wantDetail)
			}
		})
	}
}

// countingTree is a fakeTree that counts the searches Resolve makes for each
// symbol, so a symbol the lowering check searched is not searched again for its note.
type countingTree struct {
	fakeTree
	searches map[string]int
}

func (c countingTree) Occurrences(symbol string) ([]Occurrence, error) {
	c.searches[symbol]++
	return c.fakeTree.Occurrences(symbol)
}

// TestResolveLooksUpEachSymbolOnce pins that a not-lowered finding searches the
// tree once per symbol: the lowering check and the note share that search (om-12vl).
func TestResolveLooksUpEachSymbolOnce(t *testing.T) {
	const diff = "+\thelperVar := helperCall()\n"
	res := &verdict.Result{Findings: []verdict.Finding{{
		Severity: verdict.SeverityMajor,
		Path:     "client.go",
		Title:    "helperVar and helperCall are used but not defined",
		Detail:   "the change uses them",
	}}}
	tree := countingTree{
		fakeTree: fakeTree{occurrences: map[string][]Occurrence{
			"helperVar": {{Path: "decl.go", Line: 3, Text: "var helperVar = 1"}},
		}},
		searches: map[string]int{},
	}
	if _, err := Resolve(res, []string{"decl.go"}, diff, tree); err != nil {
		t.Fatalf("Resolve: %v", err)
	}
	for _, sym := range []string{"helperVar", "helperCall"} {
		if n := tree.searches[sym]; n != 1 {
			t.Errorf("%s searched %d times, want 1", sym, n)
		}
	}
}

// TestSymbolNoteFitsOneLine pins the 160-character limit: a path too long for
// a symbol line is shortened from the front, and the line keeps its end.
func TestSymbolNoteFitsOneLine(t *testing.T) {
	const diff = "+\thelperVar := helperCall()\n"
	long := strings.Repeat("deep/", 40) + "decl.go"
	res := &verdict.Result{Findings: []verdict.Finding{{
		Severity: verdict.SeverityMajor, Path: "b/b.go",
		Title: "Options is used but never declared", Detail: "b/b.go uses Options without declaring it",
	}}}
	tree := fakeTree{occurrences: map[string][]Occurrence{"Options": {{Path: long, Line: 3, Text: "type Options struct{}"}}}}
	if _, err := Resolve(res, nil, diff, tree); err != nil {
		t.Fatalf("Resolve: %v", err)
	}
	lines := strings.Split(res.Findings[0].Detail, "\n")
	if len(lines) != 2 {
		t.Fatalf("Detail has %d lines, want the claim and one symbol line: %q", len(lines), res.Findings[0].Detail)
	}
	line := lines[1]
	if len(line) > 160 {
		t.Errorf("symbol line is %d characters, want at most 160: %q", len(line), line)
	}
	if !strings.HasPrefix(line, "om symbol check: Options: declared at ...") ||
		!strings.HasSuffix(line, ":3 in another directory than the finding's") {
		t.Errorf("symbol line %q is not shortened from the front", line)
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
	critical := func(path, title, detail string) verdict.Finding {
		return verdict.Finding{Severity: verdict.SeverityCritical, Path: path, Title: title, Detail: detail}
	}
	declared := fakeTree{occurrences: map[string][]Occurrence{
		"helperVar": {{Path: "decl.go", Line: 3, Text: "var helperVar = 1"}},
	}}

	cases := []struct {
		name       string
		findings   []verdict.Finding
		changed    []string
		diff       string // the change's text; the shared diff when empty
		tree       fakeTree
		wantSev    []verdict.Severity
		wantDetail string // substring required on the finding lowered
		wantNoNote bool
		wantID     string
		wantErr    bool
	}{
		{
			name:     "declared in a file the change does not touch",
			findings: []verdict.Finding{claim},
			tree: fakeTree{occurrences: map[string][]Occurrence{
				"helperVar": {{Path: "decl.go", Line: 41, Text: "type helperVar struct{}"}},
			}},
			wantSev:    []verdict.Severity{verdict.SeverityInfo},
			wantDetail: "helperVar at decl.go:41 — declared outside this change",
		},
		{
			// The om-zz7k repro: the claim is about b/, and an unqualified
			// name in b/ can only be satisfied inside b/, so a declaration in
			// a/ says nothing about it. Lowering on it withdraws a real
			// defect.
			name: "a declaration in another package keeps the major",
			findings: []verdict.Finding{{
				Severity: verdict.SeverityMajor,
				Path:     "b/b.go",
				Title:    "Options is used but never declared",
				Detail:   "b/b.go uses Options without declaring it",
			}},
			tree: fakeTree{occurrences: map[string][]Occurrence{
				"Options": {{Path: "a/a.go", Line: 3, Text: "type Options struct{}"}},
			}},
			wantSev: []verdict.Severity{verdict.SeverityMajor},
		},
		{
			name: "a declaration in the finding's own directory lowers",
			findings: []verdict.Finding{{
				Severity: verdict.SeverityMajor,
				Path:     "b/b.go",
				Title:    "Options is used but never declared",
				Detail:   "b/b.go uses Options without declaring it",
			}},
			tree: fakeTree{occurrences: map[string][]Occurrence{
				"Options": {{Path: "b/other.go", Line: 7, Text: "type Options struct{}"}},
			}},
			wantSev:    []verdict.Severity{verdict.SeverityInfo},
			wantDetail: "Options at b/other.go:7 — declared outside this change",
		},
		{
			name:     "a _test.go declaration keeps the major for a finding outside one",
			findings: []verdict.Finding{claim},
			tree: fakeTree{occurrences: map[string][]Occurrence{
				"helperVar": {{Path: "a_test.go", Line: 5, Text: "func helperVar() {"}},
			}},
			wantSev: []verdict.Severity{verdict.SeverityMajor},
		},
		{
			name: "a _test.go declaration lowers a finding in a test file",
			findings: []verdict.Finding{{
				Severity: verdict.SeverityMajor,
				Path:     "b/b_test.go",
				Title:    "helperVar is used but never declared",
				Detail:   "the test uses helperVar without declaring it",
			}},
			tree: fakeTree{occurrences: map[string][]Occurrence{
				"helperVar": {{Path: "b/a_test.go", Line: 5, Text: "func helperVar() {"}},
			}},
			wantSev:    []verdict.Severity{verdict.SeverityInfo},
			wantDetail: "helperVar at b/a_test.go:5 — declared outside this change",
		},
		{
			name: "a declaration in a sibling directory keeps the major",
			findings: []verdict.Finding{{
				Severity: verdict.SeverityMajor,
				Path:     "b/b.go",
				Title:    "Options is used but never declared",
				Detail:   "b/b.go uses Options without declaring it",
			}},
			tree: fakeTree{occurrences: map[string][]Occurrence{
				"Options": {{Path: "b/inner/a.go", Line: 3, Text: "type Options struct{}"}},
			}},
			wantSev: []verdict.Severity{verdict.SeverityMajor},
		},
		{
			name: "a shell function in another directory keeps the major",
			findings: []verdict.Finding{{
				Severity: verdict.SeverityMajor,
				Path:     "bin/run.sh",
				Title:    "canonicalPath is used but never declared",
				Detail:   "bin/run.sh calls canonicalPath without defining it",
			}},
			tree: fakeTree{occurrences: map[string][]Occurrence{
				"canonicalPath": {{Path: "lib/run.sh", Line: 1, Text: "canonicalPath() {"}},
			}},
			wantSev: []verdict.Severity{verdict.SeverityMajor},
		},
		{
			name: "a shell function in the same directory lowers",
			findings: []verdict.Finding{{
				Severity: verdict.SeverityMajor,
				Path:     "bin/run.sh",
				Title:    "canonicalPath is used but never declared",
				Detail:   "bin/run.sh calls canonicalPath without defining it",
			}},
			tree: fakeTree{occurrences: map[string][]Occurrence{
				"canonicalPath": {{Path: "bin/helper.sh", Line: 1, Text: "canonicalPath() {"}},
			}},
			wantSev:    []verdict.Severity{verdict.SeverityInfo},
			wantDetail: "canonicalPath at bin/helper.sh:1 — declared outside this change",
		},
		{
			name: "a declaration in another language keeps the major",
			findings: []verdict.Finding{{
				Severity: verdict.SeverityMajor,
				Path:     "bin/run.sh",
				Title:    "canonicalPath is used but never declared",
				Detail:   "bin/run.sh calls canonicalPath without defining it",
			}},
			tree: fakeTree{occurrences: map[string][]Occurrence{
				"canonicalPath": {{Path: "bin/decl.go", Line: 3, Text: "type canonicalPath struct{}"}},
			}},
			wantSev: []verdict.Severity{verdict.SeverityMajor},
		},
		{
			// The om-z5x5 repro: the linux gate never compiles c_windows.go, so
			// its declaration is no evidence about b_linux.go, and the major
			// stays.
			name: "a declaration only a windows build compiles keeps the major for a linux finding",
			findings: []verdict.Finding{{
				Severity: verdict.SeverityMajor,
				Path:     "b/b_linux.go",
				Title:    "Options is used but never declared",
				Detail:   "b/b_linux.go uses Options without declaring it",
			}},
			tree: fakeTree{occurrences: map[string][]Occurrence{
				"Options": {{Path: "b/c_windows.go", Line: 3, Text: "type Options struct{}"}},
			}},
			wantSev: []verdict.Severity{verdict.SeverityMajor},
		},
		{
			name: "a declaration in a file every build compiles lowers a linux finding",
			findings: []verdict.Finding{{
				Severity: verdict.SeverityMajor,
				Path:     "b/b_linux.go",
				Title:    "Options is used but never declared",
				Detail:   "b/b_linux.go uses Options without declaring it",
			}},
			tree: fakeTree{occurrences: map[string][]Occurrence{
				"Options": {{Path: "b/c.go", Line: 3, Text: "type Options struct{}"}},
			}},
			wantSev:    []verdict.Severity{verdict.SeverityInfo},
			wantDetail: "Options at b/c.go:3 — declared outside this change",
		},
		{
			// A constraint om cannot read is not a constraint it may treat as
			// satisfied: the error keeps the major and is reported.
			name: "a declaration whose build constraint does not parse keeps the major",
			findings: []verdict.Finding{{
				Severity: verdict.SeverityMajor,
				Path:     "b/b.go",
				Title:    "Options is used but never declared",
				Detail:   "b/b.go uses Options without declaring it",
			}},
			tree: fakeTree{
				occurrences: map[string][]Occurrence{
					"Options": {{Path: "b/c.go", Line: 3, Text: "type Options struct{}"}},
				},
				files: map[string]string{"b/c.go": "//go:build linux &&\n\npackage p\n"},
			},
			wantSev: []verdict.Severity{verdict.SeverityMajor},
			wantErr: true,
		},
		{
			// The finding's file is one the change adds, so the review tree
			// does not have it: its //go:build line is read from the diff.
			// Read from the tree instead, this file has no constraint and the
			// linux declaration would lower the finding.
			name: "a windows-only file the change adds is not lowered by a linux declaration",
			diff: "--- /dev/null\n+++ b/b/b.go\n+//go:build windows\n+\n+package p\n+\n+func use() { Options{} }\n",
			findings: []verdict.Finding{{
				Severity: verdict.SeverityMajor,
				Path:     "b/b.go",
				Title:    "Options is used but never declared",
				Detail:   "b/b.go uses Options without declaring it",
			}},
			tree: fakeTree{
				occurrences: map[string][]Occurrence{
					"Options": {{Path: "b/c.go", Line: 3, Text: "type Options struct{}"}},
				},
				files: map[string]string{"b/c.go": "//go:build linux\n\npackage p\n\ntype Options struct{}\n"},
			},
			wantSev: []verdict.Severity{verdict.SeverityMajor},
		},
		{
			name: "an untagged file the change adds is lowered by a declaration in its package",
			diff: "--- /dev/null\n+++ b/b/b.go\n+package p\n+\n+func use() { Options{} }\n",
			findings: []verdict.Finding{{
				Severity: verdict.SeverityMajor,
				Path:     "b/b.go",
				Title:    "Options is used but never declared",
				Detail:   "b/b.go uses Options without declaring it",
			}},
			tree: fakeTree{
				occurrences: map[string][]Occurrence{
					"Options": {{Path: "b/c.go", Line: 3, Text: "type Options struct{}"}},
				},
			},
			wantSev:    []verdict.Severity{verdict.SeverityInfo},
			wantDetail: "Options at b/c.go:3 — declared outside this change",
		},
		{
			name: "a finding with no path lowers nothing",
			findings: []verdict.Finding{{
				Severity: verdict.SeverityMajor,
				Path:     "",
				Title:    "helperVar is used but never declared",
				Detail:   "the change uses helperVar without declaring it",
			}},
			tree: fakeTree{occurrences: map[string][]Occurrence{
				"helperVar": {{Path: "decl.go", Line: 3, Text: "var helperVar = 1"}},
			}},
			wantSev: []verdict.Severity{verdict.SeverityMajor},
		},
		{
			name:     "only mentioned, never declared, keeps the major",
			findings: []verdict.Finding{claim},
			tree: fakeTree{occurrences: map[string][]Occurrence{
				"helperVar": {
					{Path: "internal/util/use.go", Line: 7, Text: "\thelperVar := helperCall()"},
					{Path: "internal/util/use.go", Line: 9, Text: "// helperVar comes from the caller"},
				},
			}},
			wantSev: []verdict.Severity{verdict.SeverityMajor},
		},
		{
			name:     "declared only in a changed file keeps the major",
			findings: []verdict.Finding{claim},
			changed:  []string{"decl.go"},
			tree: fakeTree{occurrences: map[string][]Occurrence{
				"helperVar": {{Path: "decl.go", Line: 41, Text: "type helperVar struct{}"}},
			}},
			wantSev: []verdict.Severity{verdict.SeverityMajor},
		},
		{
			name:     "a symbol the tree does not have keeps the major",
			findings: []verdict.Finding{claim},
			tree:     fakeTree{},
			wantSev:  []verdict.Severity{verdict.SeverityMajor},
		},
		{
			name:     "a failed lookup keeps the major",
			findings: []verdict.Finding{claim},
			tree:     fakeTree{lookupError: errors.New("not a repository")},
			wantSev:  []verdict.Severity{verdict.SeverityMajor},
			wantErr:  true,
		},
		{
			name:     "a file that cannot be read keeps the major",
			findings: []verdict.Finding{claim},
			tree: fakeTree{
				occurrences: map[string][]Occurrence{
					"helperVar": {{Path: "decl.go", Line: 3, Text: "\thelperVar = 1"}},
				},
				readError: "decl.go",
			},
			wantSev: []verdict.Severity{verdict.SeverityMajor},
			wantErr: true,
		},
		{
			name: "one symbol of a multi-symbol claim missing keeps the major",
			findings: []verdict.Finding{{
				Severity: verdict.SeverityMajor,
				Path:     "a.go",
				Title:    "helperVar and helperCall are used but not defined",
				Detail:   "two names",
			}},
			tree: fakeTree{occurrences: map[string][]Occurrence{
				"helperVar": {{Path: "decl.go", Line: 3, Text: "var helperVar = 1"}},
			}},
			wantSev: []verdict.Severity{verdict.SeverityMajor},
		},
		{
			// Operator decision 2026-11-27: a critical on a Go file is
			// rechecked like a major, because a critical blocks a landing.
			name:       "a critical on a Go file is lowered like a major",
			findings:   []verdict.Finding{critical("a.go", "helperVar is used but never declared", "the build breaks")},
			tree:       declared,
			wantSev:    []verdict.Severity{verdict.SeverityInfo},
			wantDetail: "helperVar at decl.go:3 — declared outside this change",
		},
		{
			name:       "a critical with a missing symbol keeps critical and the notes",
			findings:   []verdict.Finding{critical("a.go", "helperVar and helperCall are used but not defined", "two names")},
			tree:       declared,
			wantSev:    []verdict.Severity{verdict.SeverityCritical},
			wantDetail: "om symbol check: helperCall: no declaration om reads found in the tree",
		},
		{
			name:       "a critical declared only in a changed file keeps critical",
			findings:   []verdict.Finding{critical("a.go", "helperVar is used but never declared", "the build breaks")},
			changed:    []string{"decl.go"},
			tree:       declared,
			wantSev:    []verdict.Severity{verdict.SeverityCritical},
			wantDetail: "om symbol check: helperVar: declared at decl.go:3 in the changed files",
		},
		{
			name:       "an unread tree keeps a critical and adds no note",
			findings:   []verdict.Finding{critical("a.go", "helperVar is used but never declared", "the build breaks")},
			tree:       fakeTree{lookupError: errors.New("not a repository")},
			wantSev:    []verdict.Severity{verdict.SeverityCritical},
			wantNoNote: true,
			wantErr:    true,
		},
		{
			// A search would hit the error, so no error proves neither
			// finding was searched.
			name: "a critical on a shell file or with no path is never searched",
			findings: []verdict.Finding{
				critical("bin/run.sh", "canonicalPath is used but never declared", "the script calls it"),
				critical("", "helperVar is used but never declared", "the build breaks"),
			},
			tree:    fakeTree{lookupError: errors.New("searched")},
			wantSev: []verdict.Severity{verdict.SeverityCritical, verdict.SeverityCritical},
		},
		{
			name: "a finding that makes no claim is untouched",
			findings: []verdict.Finding{{
				Severity: verdict.SeverityMajor,
				Path:     "a.go",
				Title:    "the retry loop never resets",
				Detail:   "helperVar is incremented once",
			}},
			tree: fakeTree{occurrences: map[string][]Occurrence{
				"helperVar": {{Path: "decl.go", Line: 3, Text: "var helperVar = 1"}},
			}},
			wantSev: []verdict.Severity{verdict.SeverityMajor},
		},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			original := c.findings[0].Detail
			originalSev := c.findings[0].Severity
			res := &verdict.Result{Findings: c.findings}
			text := diff
			if c.diff != "" {
				text = c.diff
			}
			outcomes, err := Resolve(res, c.changed, text, c.tree)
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
				if !strings.Contains(res.Findings[0].Detail, original) {
					t.Errorf("lowered detail lost the reviewer's own text %q: %q", original, res.Findings[0].Detail)
				}
			}
			if c.wantNoNote && res.Findings[0].Detail != original {
				t.Errorf("detail = %q, want the reviewer's own text untouched", res.Findings[0].Detail)
			}
			if len(outcomes) > 0 {
				if res.Findings[0].Severity != verdict.SeverityInfo {
					t.Errorf("outcome reported for a finding that was not lowered")
				}
				if outcomes[0].From != originalSev {
					t.Errorf("outcome From = %q, want %q, the severity it was lowered from",
						outcomes[0].From, originalSev)
				}
			}
		})
	}
}
