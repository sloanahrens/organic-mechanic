// Package symclaim reads a reviewer finding that calls a symbol undeclared
// and checks the claim against the tree the reviewer was rooted in (om-uen).
//
// A reviewer that reads only the diff sees the change and not the checkout
// around it, so "is used but never declared" is a claim it can make from the
// material it was given and one that is routinely false of the merged tree: a
// symbol the diff uses but never redeclares usually lives in a file the diff
// does not touch, which is exactly what a stacked bead looks like. A major
// blocks a landing at any score, so each of those false claims costs a round.
// A critical on a Go file is rechecked on the same terms (operator decision
// 2026-11-27); a critical on any other file, and every minor and info finding,
// is untouched.
//
// The claim is checked mechanically rather than argued with the reviewer: the
// symbols it names are searched for in the review tree, and a finding is
// lowered to info only when the tree DECLARES every symbol it calls
// undeclared, in a file the change does not touch and in which the name the
// claim writes could resolve. That second part is what keeps a real defect
// from being withdrawn: an unqualified name can only be satisfied inside its
// own package or script, so a declaration in another directory, or written in
// another language, says nothing about the file the finding names (om-zz7k).
// A mention is not a
// declaration — a call site, a comment or a string that names the symbol is
// what a reviewer can see without the declaration being anywhere — so the
// line is matched against a per-language declaration pattern before it
// counts. A symbol the tree does not declare keeps the severity the reviewer
// gave it: a genuinely undefined symbol is a defect and stays one, and so
// does a claim om cannot read with confidence.
package symclaim

import (
	"errors"
	"fmt"
	"path"
	"regexp"
	"strings"

	"github.com/sloanahrens/organic-mechanic/internal/verdict"
)

// Occurrence is one line of the review tree where a claimed symbol appears:
// the file, the line's number and the line's own text.
type Occurrence struct {
	Path string
	Line int
	Text string
}

// Tree is the checkout a claim is checked against. Occurrences is where a
// symbol is mentioned; Read is what tells a name in a const or var group from
// an assignment that happens to start a line.
type Tree interface {
	Occurrences(symbol string) ([]Occurrence, error)
	Read(path string) (string, error)
}

// Outcome is one finding lowered to info: the finding, the severity it was
// lowered from, the symbols it called undeclared, and where each is declared,
// as "<symbol> at <path>:<line>" in the claim's order.
type Outcome struct {
	ID      string
	From    verdict.Severity
	Symbols []string
	Found   []string
}

// listBefore matches the clause that turns the identifiers in front of it
// into a claim that they are undeclared. The three forms are the ones the
// false findings of om-uen were written in: "used but never declared",
// "not defined", and "undefined".
var listBefore = []*regexp.Regexp{
	regexp.MustCompile(`(?i)\b(?:is|are|was|were)\s+(?:used|referenced|called|invoked)\s+but\s+(?:is\s+|are\s+)?(?:not|never)\s+(?:been\s+)?(?:declared|defined)\b`),
	regexp.MustCompile(`(?i)\b(?:is|are|was|were)\s+(?:not|never)\s+(?:been\s+)?(?:declared|defined)\b`),
	regexp.MustCompile(`(?i)\b(?:is|are|was|were)\s+undefined\b`),
}

// listAfter matches the reversed form, where the claim comes first and the
// symbols follow it ("undeclared symbols: failingWriter").
var listAfter = regexp.MustCompile(`(?i)\b(?:undeclared|undefined|unknown)\s+(?:symbol|symbols|identifier|identifiers|function|functions|method|methods|type|types|name|names|variable|variables)\b\s*:?\s+`)

// trailingRun matches the run of identifiers at the end of a segment, joined
// across the separators a list is written with: a comma, "and", or a slash.
var trailingRun = regexp.MustCompile(`[A-Za-z_][A-Za-z0-9_]*(?:(?:[ \t]*,[ \t]*|[ \t]+and[ \t]+|[ \t]*/[ \t]*)[A-Za-z_][A-Za-z0-9_]*)*[ \t]*$`)

// stopWords are the words that can sit at the end of the run in front of a
// claim without being part of it: articles, pronouns, the verbs the claim is
// made of, and the nouns that name what kind of thing a symbol is ("Options
// type is …"). They are dropped from the end of a list, so "…, which is not
// defined" still reaches the symbol before the pronoun.
var stopWords = map[string]bool{
	"a": true, "an": true, "the": true,
	"which": true, "that": true, "this": true, "these": true, "those": true, "it": true, "they": true,
	"is": true, "are": true, "was": true, "were": true, "be": true, "been": true,
	"and": true, "or": true, "not": true, "never": true, "no": true,
	"declared": true, "defined": true, "used": true, "referenced": true, "called": true, "invoked": true,
	"type": true, "types": true, "func": true, "funcs": true, "function": true, "functions": true,
	"method": true, "methods": true, "const": true, "constant": true, "constants": true,
	"variable": true, "variables": true, "field": true, "fields": true, "struct": true,
	"interface": true, "package": true, "symbol": true, "symbols": true,
	"identifier": true, "identifiers": true, "value": true, "values": true,
	"error": true, "errors": true, "name": true, "names": true,
	"parameter": true, "parameters": true, "argument": true, "arguments": true,
}

// Symbols returns the identifiers a finding claims are undeclared, or nil
// when its title and detail make no such claim or the claim cannot be read
// with confidence. diffText is the change the finding is about; it is what
// lets a plain lowercase name be read as a symbol rather than as English.
//
// Reading is deliberately conservative. A token that does not look like a
// code identifier (a plain lowercase English word) is accepted only when the
// claim also names an unmistakably code-like symbol and the word itself
// appears in the diff; a claim whose list holds anything else is not read at
// all. Missing a claim costs nothing — the finding keeps the severity the
// reviewer gave it — while misreading prose as a symbol list could lower a
// real defect, so the parser errs toward silence.
func Symbols(title, detail, diffText string) []string {
	for _, text := range []string{title, detail} {
		if syms := symbolsIn(text, diffText); len(syms) > 0 {
			return syms
		}
	}
	return nil
}

// symbolsIn reads one string. A claim is looked for first with the symbols
// before it and then with them after it; the first reading that yields a
// confident list is the answer.
func symbolsIn(text, diffText string) []string {
	if syms := symbolsBefore(text, diffText); len(syms) > 0 {
		return syms
	}
	loc := listAfter.FindStringIndex(text)
	if loc == nil {
		return nil
	}
	return confident(stripTrailingStopWords(splitList(trailingRunFromStart(text[loc[1]:]))), text, diffText)
}

// symbolsBefore reads the list written in front of a claim clause.
func symbolsBefore(text, diffText string) []string {
	for _, re := range listBefore {
		loc := re.FindStringIndex(text)
		if loc == nil {
			continue
		}
		segment := cutAtClauseBoundary(text[:loc[0]])
		if syms := confident(trailingIdentifiers(segment), text, diffText); len(syms) > 0 {
			return syms
		}
	}
	return nil
}

// cutAtClauseBoundary keeps the last clause of a segment: the words after the
// last sentence break (a period, colon, semicolon, bracket or newline). A
// symbol list never spans one of those.
func cutAtClauseBoundary(segment string) string {
	if i := strings.LastIndexAny(segment, ".:;()[]\n"); i >= 0 {
		segment = segment[i+1:]
	}
	return segment
}

// trailingIdentifiers returns the identifiers at the end of segment, dropping
// trailing stop words so a pronoun or a kind noun between the list and the
// claim does not hide the list: "failingWriter, which" reads as
// failingWriter, and "Options type" as Options.
func trailingIdentifiers(segment string) []string {
	segment = strings.TrimRight(segment, " \t,;:.-—`\"'")
	for {
		run := trailingRun.FindString(segment)
		if run == "" {
			return nil
		}
		tokens := stripTrailingStopWords(splitList(run))
		if len(tokens) > 0 {
			return tokens
		}
		segment = strings.TrimRight(strings.TrimSuffix(segment, run), " \t,;:.-—`\"'")
	}
}

// stripTrailingStopWords drops the stop words at the end of a token list.
func stripTrailingStopWords(tokens []string) []string {
	for len(tokens) > 0 && stopWords[tokens[len(tokens)-1]] {
		tokens = tokens[:len(tokens)-1]
	}
	return tokens
}

// trailingRunFromStart is trailingIdentifiers for a list that follows its cue:
// the run starts at the beginning of the text and ends at the first token
// that is not an identifier.
func trailingRunFromStart(text string) string {
	end := 0
	for i, r := range text {
		if r == '_' || r >= 'a' && r <= 'z' || r >= 'A' && r <= 'Z' || r >= '0' && r <= '9' || i == 0 && (r == '`' || r == '"') {
			end = i + 1
			continue
		}
		break
	}
	return strings.TrimLeft(text[:end], "`\"")
}

// confident reads a token list as the symbol list of a claim, and returns nil
// unless every token is one it is willing to search the tree for. The list is
// returned in the order the claim wrote it.
func confident(tokens []string, text, diffText string) []string {
	if len(tokens) == 0 || len(tokens) > 12 {
		return nil
	}
	hasCodeLike := false
	for _, tok := range tokens {
		if codeLikeToken(tok, text) {
			hasCodeLike = true
			break
		}
	}
	if !hasCodeLike {
		// A list with no unmistakable identifier in it is prose that
		// happens to sit in front of a claim, not a symbol list.
		return nil
	}
	symbols := make([]string, 0, len(tokens))
	for _, tok := range tokens {
		if containsSymbol(symbols, tok) {
			continue
		}
		if !codeLikeToken(tok, text) {
			// A plain lowercase word counts as a symbol only when the claim
			// names a code-like one too and the change itself uses the word:
			// "vars" in a list of capitalised names is a symbol, "the check
			// is not defined" is a sentence about behaviour.
			if !wordIn(tok, diffText) {
				return nil
			}
		}
		symbols = append(symbols, tok)
	}
	return symbols
}

// splitList splits a run into its identifiers.
func splitList(run string) []string {
	fields := strings.FieldsFunc(run, func(r rune) bool {
		return r == ',' || r == '/' || r == ' ' || r == '\t' || r == '\n'
	})
	out := make([]string, 0, len(fields))
	for _, f := range fields {
		if f == "and" || f == "" {
			continue
		}
		if !isIdentifier(f) {
			return nil
		}
		out = append(out, f)
	}
	return out
}

// isIdentifier reports whether s is one identifier: letters, digits and
// underscores, not starting with a digit.
func isIdentifier(s string) bool {
	if s == "" {
		return false
	}
	for i, r := range s {
		switch {
		case r == '_':
		case r >= 'a' && r <= 'z', r >= 'A' && r <= 'Z':
		case r >= '0' && r <= '9':
			if i == 0 {
				return false
			}
		default:
			return false
		}
	}
	return true
}

// codeLikeToken reports whether tok is unmistakably a code identifier: it
// carries an uppercase letter or an underscore, or the claim writes it as
// code (in backticks, or with a call's parentheses).
func codeLikeToken(tok, text string) bool {
	if strings.ContainsRune(tok, '_') {
		return true
	}
	for _, r := range tok {
		if r >= 'A' && r <= 'Z' {
			return true
		}
	}
	return strings.Contains(text, "`"+tok+"`") || strings.Contains(text, tok+"(")
}

// wordIn reports whether word appears in text as a whole word.
func wordIn(word, text string) bool {
	re := regexp.MustCompile(`(?:^|[^A-Za-z0-9_])` + regexp.QuoteMeta(word) + `(?:$|[^A-Za-z0-9_])`)
	return re.MatchString(text)
}

// containsSymbol reports whether syms holds tok.
func containsSymbol(syms []string, tok string) bool {
	for _, s := range syms {
		if s == tok {
			return true
		}
	}
	return false
}

// rechecked reports whether a finding's undeclared-symbol claim is checked:
// every major, and a critical whose path is a Go file (operator decision
// 2026-11-27, after a critical "undefined symbols" finding rejected a landing
// whose symbols were all declared in the review tree). A critical on any other
// file, and every minor and info finding, is left untouched.
func rechecked(f *verdict.Finding) bool {
	if f.Severity == verdict.SeverityMajor {
		return true
	}
	return f.Severity == verdict.SeverityCritical && strings.HasSuffix(f.Path, ".go")
}

// Resolve lowers every major finding, and every critical finding on a Go
// file, whose undeclared-symbol claim the review tree contradicts, and returns
// what it lowered. Every other finding is left as the reviewer wrote it.
// changed is the diff's changed-file list: only a file outside it counts as a
// place the change does not touch, which is what keeps a claim about a symbol
// the change itself declares from being lowered. diffText is the change's
// unified diff, used to read a plain lowercase name as a symbol.
//
// A finding is lowered only when every symbol it names is DECLARED outside
// the changed files and in a place the name it writes could resolve — the
// finding's own language and directory, with a Go declaration in a _test.go
// file counted only when the finding is in one (om-zz7k), and only from a
// package and a build the finding's file is compiled in (om-z5x5). A symbol the tree does not
// declare keeps the finding at the severity the reviewer gave it, because that
// claim is the defect the finding says it is, and so does a finding that names
// no file: with no place the name could resolve there is nothing to check. A
// lookup that fails lowers nothing and is returned as an error for the caller
// to report — an unread tree is not an absent symbol, and it is not a
// declaration either.
//
// A finding that is not lowered gets one line per symbol appended to its detail,
// saying where the check found the symbol (om-12vl). Its severity does not
// change with them, and a lookup that fails appends none.
func Resolve(res *verdict.Result, changed []string, diffText string, tree Tree) ([]Outcome, error) {
	changedFiles := make(map[string]bool, len(changed))
	for _, f := range changed {
		changedFiles[f] = true
	}
	added := addedFiles(diffText)
	read := func(p string) (string, error) {
		if src, ok := added[p]; ok {
			return src, nil
		}
		return tree.Read(p)
	}
	var (
		outcomes []Outcome
		errs     []error
	)
	lookup := memoLookup(tree)
	for i := range res.Findings {
		f := &res.Findings[i]
		if !rechecked(f) {
			continue
		}
		symbols := Symbols(f.Title, f.Detail, diffText)
		if len(symbols) == 0 {
			continue
		}
		found, ok, err := declaredOutside(symbols, f.Path, changedFiles, lookup, read)
		if err != nil {
			errs = append(errs, err)
			continue
		}
		if !ok {
			lines, err := symbolNotes(symbols, f.Path, changedFiles, lookup, read)
			if err != nil {
				errs = append(errs, err)
				continue
			}
			if f.Detail != "" {
				f.Detail += "\n"
			}
			f.Detail += strings.Join(lines, "\n")
			continue
		}
		from := f.Severity
		f.Severity = verdict.SeverityInfo
		f.Detail += note(found)
		outcomes = append(outcomes, Outcome{ID: f.ID, From: from, Symbols: symbols, Found: found})
	}
	return outcomes, errors.Join(errs...)
}

// occurrencesFunc is the search of the review tree for the lines a symbol is on.
type occurrencesFunc func(symbol string) ([]Occurrence, error)

// memoLookup returns tree's search with each symbol's answer remembered, so the
// lowering check and the note of a finding search the tree once per symbol. A
// failed search is not remembered: its error is returned to the caller.
func memoLookup(tree Tree) occurrencesFunc {
	seen := make(map[string][]Occurrence)
	return func(symbol string) ([]Occurrence, error) {
		if occurrences, ok := seen[symbol]; ok {
			return occurrences, nil
		}
		occurrences, err := tree.Occurrences(symbol)
		if err != nil {
			return nil, err
		}
		seen[symbol] = occurrences
		return occurrences, nil
	}
}

// addedFiles returns the text of every file the diff adds, as the "+" lines
// of its section. A file the change adds is not in the review tree, but the
// finding about it still has a package and a build, which only its own text
// shows.
func addedFiles(diffText string) map[string]string {
	bodies := make(map[string]*strings.Builder)
	cur, oldNull := "", false
	for _, line := range strings.Split(diffText, "\n") {
		switch {
		case strings.HasPrefix(line, "diff --git "):
			cur, oldNull = "", false
		case strings.HasPrefix(line, "--- "):
			oldNull = line == "--- /dev/null"
		case strings.HasPrefix(line, "+++ "):
			cur = ""
			if oldNull && line != "+++ /dev/null" {
				cur = strings.TrimPrefix(line[len("+++ "):], "b/")
				bodies[cur] = &strings.Builder{}
			}
		case cur != "" && strings.HasPrefix(line, "+"):
			bodies[cur].WriteString(line[1:])
			bodies[cur].WriteString("\n")
		}
	}
	added := make(map[string]string, len(bodies))
	for p, b := range bodies {
		added[p] = b.String()
	}
	return added
}

// declaredOutside finds, for each symbol, a declaration of it in a file the
// change does not touch and that a finding in findingPath could be about. It
// reports ok only when every symbol has one. read is the text of a file the
// finding's checks need: the review tree's, or the diff's for a file the
// change adds.
func declaredOutside(symbols []string, findingPath string, changed map[string]bool, lookup occurrencesFunc, read func(string) (string, error)) ([]string, bool, error) {
	var found []string
	for _, sym := range symbols {
		occurrences, err := lookup(sym)
		if err != nil {
			return nil, false, fmt.Errorf("undeclared-symbol check for %q: %w", sym, err)
		}
		where := ""
		for _, occ := range occurrences {
			if changed[occ.Path] {
				continue
			}
			ok, err := declares(occ, sym, findingPath, read)
			if err != nil {
				return nil, false, fmt.Errorf("undeclared-symbol check for %q: %w", sym, err)
			}
			if ok {
				where = fmt.Sprintf("%s:%d", occ.Path, occ.Line)
				break
			}
		}
		if where == "" {
			return nil, false, nil
		}
		found = append(found, sym+" at "+where)
	}
	return found, true, nil
}

// declares reports whether occ is a declaration of symbol that the finding at
// findingPath could be about, rather than a mention of it. The finding names
// an unqualified symbol, so only a declaration where that name could resolve
// counts: in the same language, in the same directory, and for Go not in a
// _test.go file unless the finding is in one (om-zz7k). A Go declaration
// also has to be in the finding's package and in a build the finding's file
// is compiled in (om-z5x5). A finding that names no file, or one written in a
// language om has no declaration pattern for, gives the name no place to
// resolve, so nothing is a declaration for it.
//
// read supplies the file's text, which a name in a const or var group needs:
// the line alone cannot tell a definition from an assignment.
func declares(occ Occurrence, symbol, findingPath string, read func(string) (string, error)) (bool, error) {
	lang := language(occ.Path)
	if findingPath == "" || lang != language(findingPath) ||
		path.Dir(occ.Path) != path.Dir(findingPath) {
		return false, nil
	}
	switch lang {
	case "go":
		if strings.HasSuffix(occ.Path, "_test.go") && !strings.HasSuffix(findingPath, "_test.go") {
			return false, nil
		}
		ok, err := goDeclares(occ, symbol, read)
		if err != nil || !ok {
			return false, err
		}
		return goSameBuild(occ.Path, findingPath, read)
	case "sh":
		return shDeclares(occ.Text, symbol), nil
	}
	return false, nil
}

// language is the declaration syntax a file is written in, as the family two
// files must share to be about the same unqualified name: om reads Go and
// shell, and a file in neither is no package or script a name of one could
// resolve in.
func language(p string) string {
	switch strings.ToLower(path.Ext(p)) {
	case ".go":
		return "go"
	case ".sh", ".bash":
		return "sh"
	}
	return ""
}

// goDeclares reports whether a Go line declares symbol: a function or method
// ("func Name(", "func (r T) Name("), a type ("type Name"), a const or var
// ("const Name", "var Name"), or a name defined inside a const or var group.
func goDeclares(occ Occurrence, symbol string, read func(string) (string, error)) (bool, error) {
	name := regexp.QuoteMeta(symbol)
	line := strings.TrimSpace(occ.Text)
	for _, pattern := range []string{
		`^func\s+` + name + `\s*(?:\[[^\]]*\]\s*)?\(`,
		`^func\s*\([^)]*\)\s*` + name + `\s*(?:\[[^\]]*\]\s*)?\(`,
		`^type\s+` + name + `\b`,
		`^(?:const|var)\s+` + name + `\b`,
	} {
		if regexp.MustCompile(pattern).MatchString(line) {
			return true, nil
		}
	}
	if !goBlockMember(line, symbol) {
		return false, nil
	}
	src, err := read(occ.Path)
	if err != nil {
		return false, err
	}
	return inDeclBlock(src, occ.Line), nil
}

// goGroupOpener is the line that opens a const or var group, which is what
// makes the bare names inside it definitions.
var goGroupOpener = regexp.MustCompile(`^(?:const|var)\s*\($`)

// goBlockMember reports whether a trimmed line is written the way a name is
// defined inside a const or var group: "Name = value" or "Name Type = value".
// A short declaration (":=") and a comparison ("==") are excluded here, and
// inDeclBlock decides the rest.
func goBlockMember(line, symbol string) bool {
	rest, ok := strings.CutPrefix(line, symbol)
	if !ok {
		return false
	}
	if rest != "" && isIdentByte(rest[0]) {
		return false
	}
	i := strings.Index(rest, "=")
	if i < 0 {
		return false
	}
	if i > 0 && rest[i-1] == ':' {
		return false
	}
	if i+1 < len(rest) && rest[i+1] == '=' {
		return false
	}
	return !strings.ContainsAny(strings.TrimSpace(rest[:i]), "([{.+/")
}

// isIdentByte reports whether b can be part of an identifier.
func isIdentByte(b byte) bool {
	return b == '_' || b >= 'a' && b <= 'z' || b >= 'A' && b <= 'Z' || b >= '0' && b <= '9'
}

// inDeclBlock reports whether a 1-based line sits inside a const or var
// group. Walking up to the group's opening parenthesis is what tells a
// definition from an assignment without parsing the language: the first line
// that leaves one paren unclosed is the one that opened the group the line is
// in, and a group is a definition's home only when it is a const or var one.
func inDeclBlock(src string, line int) bool {
	lines := strings.Split(src, "\n")
	if line > len(lines) {
		line = len(lines)
	}
	depth := 0
	for i := line - 2; i >= 0; i-- {
		depth += strings.Count(lines[i], ")") - strings.Count(lines[i], "(")
		if depth < 0 {
			return goGroupOpener.MatchString(strings.TrimSpace(lines[i]))
		}
	}
	return false
}

// packageClause matches a package clause, which every Go file has once.
var packageClause = regexp.MustCompile(`(?m)^package\s+([A-Za-z_][A-Za-z0-9_]*)`)

// goSameBuild reports whether a Go file that declares a name and the finding's
// file can be compiled together: in one package, and in one build that holds
// both files' constraints. An unqualified name resolves only inside one package
// and one build, so a declaration in a file the finding's build never compiles
// says nothing about the finding (om-z5x5). A file whose package or constraint
// cannot be read is an error, not a compatible file, so the finding keeps its
// severity.
func goSameBuild(declPath, findingPath string, read func(string) (string, error)) (bool, error) {
	declSrc, err := read(declPath)
	if err != nil {
		return false, err
	}
	findSrc, err := read(findingPath)
	if err != nil {
		return false, err
	}
	declPkg, err := packageName(declPath, declSrc)
	if err != nil {
		return false, err
	}
	findPkg, err := packageName(findingPath, findSrc)
	if err != nil {
		return false, err
	}
	if declPkg != findPkg {
		return false, nil
	}
	declCons, err := buildConstraints(declPath, declSrc)
	if err != nil {
		return false, err
	}
	findCons, err := buildConstraints(findingPath, findSrc)
	if err != nil {
		return false, err
	}
	return satisfiable(append(declCons, findCons...)), nil
}

// packageName returns the name in a Go file's package clause.
func packageName(p, src string) (string, error) {
	m := packageClause.FindStringSubmatch(src)
	if m == nil {
		return "", fmt.Errorf("%s: no package clause", p)
	}
	return m[1], nil
}

// buildConstraints returns what a Go file requires of a build: the GOOS or
// GOARCH its name names, and the expression of its leading //go:build line.
// Every one of them has to hold for the file to be compiled.
func buildConstraints(p, src string) ([]*buildNode, error) {
	var nodes []*buildNode
	for _, tag := range fileNameTags(p) {
		nodes = append(nodes, &buildNode{op: "tag", tag: tag})
	}
	expr, ok := buildLine(src)
	if !ok {
		return nodes, nil
	}
	n, err := parseBuild(expr)
	if err != nil {
		return nil, fmt.Errorf("%s: //go:build: %w", p, err)
	}
	return append(nodes, n), nil
}

// fileNameTags returns the GOOS and GOARCH a file's name constrains it to. The
// name is read the way go/build reads it: the text before the first underscore
// names nothing, a trailing _test is dropped, and the last one or two parts are
// GOOS_GOARCH, GOOS or GOARCH.
func fileNameTags(p string) []string {
	name, _, _ := strings.Cut(path.Base(p), ".")
	i := strings.Index(name, "_")
	if i < 0 {
		return nil
	}
	parts := strings.Split(name[i:], "_")
	if n := len(parts); parts[n-1] == "test" {
		parts = parts[:n-1]
	}
	n := len(parts)
	switch {
	case n >= 2 && isOS[parts[n-2]] && isArch[parts[n-1]]:
		return []string{parts[n-2], parts[n-1]}
	case n >= 1 && isOS[parts[n-1]]:
		return []string{parts[n-1]}
	case n >= 1 && isArch[parts[n-1]]:
		return []string{parts[n-1]}
	}
	return nil
}

// buildLine returns the expression of a file's //go:build line, the one line a
// header may carry before the package clause, and whether there is one.
func buildLine(src string) (string, bool) {
	for _, line := range strings.Split(src, "\n") {
		t := strings.TrimSpace(line)
		if packageClause.MatchString(t) {
			break
		}
		rest, ok := strings.CutPrefix(t, "//go:build")
		if ok && (rest == "" || rest[0] == ' ' || rest[0] == '\t') {
			return strings.TrimSpace(rest), true
		}
	}
	return "", false
}

// The GOOS and GOARCH values go/build knows, and the GOOS values "unix" covers.
var (
	osNames = []string{
		"aix", "android", "darwin", "dragonfly", "freebsd", "hurd", "illumos", "ios", "js",
		"linux", "nacl", "netbsd", "openbsd", "plan9", "solaris", "wasip1", "windows", "zos",
	}
	archNames = []string{
		"386", "amd64", "amd64p32", "arm", "armbe", "arm64", "arm64be", "loong64", "mips",
		"mipsle", "mips64", "mips64le", "mips64p32", "mips64p32le", "ppc", "ppc64", "ppc64le",
		"riscv", "riscv64", "s390", "s390x", "sparc", "sparc64", "wasm",
	}
	unixOS = map[string]bool{
		"aix": true, "android": true, "darwin": true, "dragonfly": true, "freebsd": true,
		"hurd": true, "illumos": true, "ios": true, "linux": true, "netbsd": true,
		"openbsd": true, "solaris": true,
	}
	isOS   = toSet(osNames)
	isArch = toSet(archNames)
)

// toSet returns the members of list as a set.
func toSet(list []string) map[string]bool {
	set := make(map[string]bool, len(list))
	for _, s := range list {
		set[s] = true
	}
	return set
}

// buildNode is one parsed //go:build expression: a tag, or a "!", "&&" or "||"
// over its kids.
type buildNode struct {
	op   string
	tag  string
	kids []*buildNode
}

// eval reports whether the expression holds in a build whose tags are env.
func (n *buildNode) eval(env map[string]bool) bool {
	switch n.op {
	case "tag":
		return env[n.tag]
	case "!":
		return !n.kids[0].eval(env)
	case "&&":
		return n.kids[0].eval(env) && n.kids[1].eval(env)
	}
	return n.kids[0].eval(env) || n.kids[1].eval(env)
}

// tags adds every tag the expression names to set.
func (n *buildNode) tags(set map[string]bool) {
	if n.op == "tag" {
		set[n.tag] = true
	}
	for _, k := range n.kids {
		k.tags(set)
	}
}

// buildToken splits a //go:build expression into its operators and tags.
var buildToken = regexp.MustCompile(`&&|\|\||[()!]|[A-Za-z0-9_.]+`)

// parseBuild parses a //go:build expression. Its grammar is go/build's: "||"
// binds loosest, then "&&", then "!" and parentheses.
func parseBuild(expr string) (*buildNode, error) {
	toks := buildToken.FindAllString(expr, -1)
	if strings.Join(toks, "") != strings.Join(strings.Fields(expr), "") {
		return nil, fmt.Errorf("unexpected character in %q", expr)
	}
	p := &buildParser{toks: toks}
	n, err := p.or()
	if err != nil {
		return nil, err
	}
	if p.pos != len(toks) {
		return nil, fmt.Errorf("unexpected %q in %q", toks[p.pos], expr)
	}
	return n, nil
}

// buildParser is the recursive-descent state of parseBuild.
type buildParser struct {
	toks []string
	pos  int
}

// next returns the token at the cursor, or "" at the end.
func (p *buildParser) next() string {
	if p.pos >= len(p.toks) {
		return ""
	}
	return p.toks[p.pos]
}

// or parses "||" chains.
func (p *buildParser) or() (*buildNode, error) {
	return p.binary("||", p.and)
}

// and parses "&&" chains.
func (p *buildParser) and() (*buildNode, error) {
	return p.binary("&&", p.not)
}

// binary parses operand chains joined by op, left to right.
func (p *buildParser) binary(op string, operand func() (*buildNode, error)) (*buildNode, error) {
	left, err := operand()
	if err != nil {
		return nil, err
	}
	for p.next() == op {
		p.pos++
		right, err := operand()
		if err != nil {
			return nil, err
		}
		left = &buildNode{op: op, kids: []*buildNode{left, right}}
	}
	return left, nil
}

// not parses "!" operands, parentheses and tags.
func (p *buildParser) not() (*buildNode, error) {
	tok := p.next()
	switch tok {
	case "!":
		p.pos++
		kid, err := p.not()
		if err != nil {
			return nil, err
		}
		return &buildNode{op: "!", kids: []*buildNode{kid}}, nil
	case "(":
		p.pos++
		n, err := p.or()
		if err != nil {
			return nil, err
		}
		if p.next() != ")" {
			return nil, errors.New("missing )")
		}
		p.pos++
		return n, nil
	case "", ")", "&&", "||":
		return nil, fmt.Errorf("expected a tag, found %q", tok)
	}
	p.pos++
	return &buildNode{op: "tag", tag: tok}, nil
}

// satisfiable reports whether some build holds every expression. A build is
// one GOOS and one GOARCH, with "unix" following the GOOS; "ignore" is never
// set, since go build never includes a file that names it; any other tag may
// or may not be set. Two files whose constraints no build can satisfy together
// are never compiled together.
func satisfiable(nodes []*buildNode) bool {
	tags := make(map[string]bool)
	for _, n := range nodes {
		n.tags(tags)
	}
	var free []string
	for tag := range tags {
		if !isOS[tag] && !isArch[tag] && tag != "unix" && tag != "ignore" {
			free = append(free, tag)
		}
	}
	for _, goos := range osNames {
		for _, arch := range archNames {
			for bits := 0; bits < 1<<len(free); bits++ {
				env := map[string]bool{"unix": unixOS[goos]}
				for _, o := range osNames {
					env[o] = o == goos
				}
				for _, a := range archNames {
					env[a] = a == arch
				}
				for i, tag := range free {
					env[tag] = bits&(1<<i) != 0
				}
				if holdsAll(nodes, env) {
					return true
				}
			}
		}
	}
	return false
}

// holdsAll reports whether every expression holds in the build env.
func holdsAll(nodes []*buildNode, env map[string]bool) bool {
	for _, n := range nodes {
		if !n.eval(env) {
			return false
		}
	}
	return true
}

// shDeclares reports whether a shell line defines symbol as a function:
// "name() {" or "function name {".
func shDeclares(line, symbol string) bool {
	name := regexp.QuoteMeta(symbol)
	line = strings.TrimSpace(line)
	return regexp.MustCompile(`^`+name+`\s*\(\)`).MatchString(line) ||
		regexp.MustCompile(`^function\s+`+name+`\b`).MatchString(line)
}

// symbolNotes returns, for each symbol of a finding that is not lowered, the line
// recording where the check found it. Changed files count here, because the line
// says where a declaration is and not whether it counts. A file that cannot be
// read is a lookup error like any other: no line is returned, so the detail
// stays as it was, and the error is reported by the caller.
func symbolNotes(symbols []string, findingPath string, changed map[string]bool, lookup occurrencesFunc, read func(string) (string, error)) ([]string, error) {
	lines := make([]string, 0, len(symbols))
	for _, sym := range symbols {
		occurrences, err := lookup(sym)
		if err != nil {
			return nil, fmt.Errorf("undeclared-symbol check for %q: %w", sym, err)
		}
		line := symbolLine(sym, nil, "")
		for _, occ := range occurrences {
			isDecl, err := declarationShape(occ, sym, read)
			if err != nil {
				return nil, fmt.Errorf("undeclared-symbol check for %q: %w", sym, err)
			}
			if isDecl {
				line = symbolLine(sym, &occ, placeOf(occ, findingPath, changed))
				break
			}
		}
		lines = append(lines, line)
	}
	return lines, nil
}

// declarationShape reports whether a tree line is written as a declaration of
// sym, wherever it is. declares applies the same shape test, then the location.
func declarationShape(occ Occurrence, sym string, read func(string) (string, error)) (bool, error) {
	switch language(occ.Path) {
	case "go":
		return goDeclares(occ, sym, read)
	case "sh":
		return shDeclares(occ.Text, sym), nil
	}
	return false, nil
}

// placeOf is the phrase that ends a symbol line. The last case is a declaration
// in the finding's own directory that does not resolve the name (another
// package, build or language): the check saw it and did not count it.
func placeOf(occ Occurrence, findingPath string, changed map[string]bool) string {
	switch {
	case changed[occ.Path]:
		return " in the changed files"
	case findingPath == "" || path.Dir(occ.Path) != path.Dir(findingPath):
		return " in another directory than the finding's"
	case strings.HasSuffix(occ.Path, "_test.go") && !strings.HasSuffix(findingPath, "_test.go"):
		return ", in a test file"
	}
	return ", in the finding's directory"
}

// symbolNoteLimit is the longest symbol line, so each one reads as one line.
const symbolNoteLimit = 160

// symbolLine is "om symbol check: <symbol>: <where>". A path that pushes the line
// past the limit is shortened from the front, which keeps the end of the path.
// The line is cut only when the symbol alone is too long for it. The line is
// ASCII: a path's other characters are written as '?'.
func symbolLine(sym string, occ *Occurrence, place string) string {
	head := "om symbol check: " + sym + ": "
	if occ == nil {
		// om reads Go and shell only, so "no declaration" means none it reads.
		return head + "no declaration om reads found in the tree"
	}
	loc := fmt.Sprintf("%s:%d", asciiOnly(occ.Path), occ.Line)
	line := head + "declared at " + loc + place
	if excess := len(line) - symbolNoteLimit; excess > 0 {
		if keep := len(loc) - excess - len("..."); keep > 0 {
			loc = "..." + loc[len(loc)-keep:]
			line = head + "declared at " + loc + place
		}
	}
	if len(line) > symbolNoteLimit {
		line = line[:symbolNoteLimit]
	}
	return line
}

// asciiOnly returns s with every rune that is not printable ASCII written as '?'.
func asciiOnly(s string) string {
	var b strings.Builder
	for _, r := range s {
		if r < ' ' || r > '~' {
			r = '?'
		}
		b.WriteRune(r)
	}
	return b.String()
}

// note is the sentence appended to a lowered finding's detail, so a reader
// can see why its severity changed and where the declaration is.
func note(found []string) string {
	return " (om: " + strings.Join(found, ", ") + " — declared outside this change)"
}
