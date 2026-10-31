// Package symclaim reads a reviewer finding that calls a symbol undeclared
// and checks the claim against the tree the reviewer was rooted in (om-uen).
//
// A reviewer that reads only the diff sees the change and not the checkout
// around it, so "is used but never declared" is a claim it can make from the
// material it was given and one that is routinely false of the merged tree: a
// symbol the diff uses but never redeclares usually lives in a file the diff
// does not touch, which is exactly what a stacked bead looks like. A major
// blocks a landing at any score, so each of those false claims costs a round.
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

// Resolve lowers every major finding whose undeclared-symbol claim the review
// tree contradicts, and returns what it lowered. changed is the diff's
// changed-file list: only a file outside it counts as a place the change does
// not touch, which is what keeps a claim about a symbol the change itself
// declares from being lowered. diffText is the change's unified diff, used to
// read a plain lowercase name as a symbol.
//
// A finding is lowered only when every symbol it names is DECLARED outside
// the changed files and in a place the name it writes could resolve — the
// finding's own language and directory, with a Go declaration in a _test.go
// file counted only when the finding is in one (om-zz7k). A symbol the tree does not
// declare keeps the finding at the severity the reviewer gave it, because that
// claim is the defect the finding says it is, and so does a finding that names
// no file: with no place the name could resolve there is nothing to check. A
// lookup that fails lowers nothing and is returned as an error for the caller
// to report — an unread tree is not an absent symbol, and it is not a
// declaration either.
func Resolve(res *verdict.Result, changed []string, diffText string, tree Tree) ([]Outcome, error) {
	changedFiles := make(map[string]bool, len(changed))
	for _, f := range changed {
		changedFiles[f] = true
	}
	var (
		outcomes []Outcome
		errs     []error
	)
	for i := range res.Findings {
		f := &res.Findings[i]
		if f.Severity != verdict.SeverityMajor {
			continue
		}
		symbols := Symbols(f.Title, f.Detail, diffText)
		if len(symbols) == 0 {
			continue
		}
		found, ok, err := declaredOutside(symbols, f.Path, changedFiles, tree)
		if err != nil {
			errs = append(errs, err)
			continue
		}
		if !ok {
			continue
		}
		from := f.Severity
		f.Severity = verdict.SeverityInfo
		f.Detail += note(found)
		outcomes = append(outcomes, Outcome{ID: f.ID, From: from, Symbols: symbols, Found: found})
	}
	return outcomes, errors.Join(errs...)
}

// declaredOutside finds, for each symbol, a declaration of it in a file the
// change does not touch and that a finding in findingPath could be about. It
// reports ok only when every symbol has one.
func declaredOutside(symbols []string, findingPath string, changed map[string]bool, tree Tree) ([]string, bool, error) {
	var found []string
	for _, sym := range symbols {
		occurrences, err := tree.Occurrences(sym)
		if err != nil {
			return nil, false, fmt.Errorf("undeclared-symbol check for %q: %w", sym, err)
		}
		where := ""
		for _, occ := range occurrences {
			if changed[occ.Path] {
				continue
			}
			ok, err := declares(occ, sym, findingPath, tree.Read)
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
// _test.go file unless the finding is in one (om-zz7k). A finding that names
// no file, or one written in a language om has no declaration pattern for,
// gives the name no place to resolve, so nothing is a declaration for it.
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
		return goDeclares(occ, symbol, read)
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

// shDeclares reports whether a shell line defines symbol as a function:
// "name() {" or "function name {".
func shDeclares(line, symbol string) bool {
	name := regexp.QuoteMeta(symbol)
	line = strings.TrimSpace(line)
	return regexp.MustCompile(`^`+name+`\s*\(\)`).MatchString(line) ||
		regexp.MustCompile(`^function\s+`+name+`\b`).MatchString(line)
}

// note is the sentence appended to a lowered finding's detail, so a reader
// can see why its severity changed and where the declaration is.
func note(found []string) string {
	return " (om: " + strings.Join(found, ", ") + " — declared outside this change)"
}
