// Package hygiene keeps the operator's name, home-directory paths and personal
// email addresses out of the repository's tracked text.
//
// The blocked words are held only as SHA-256 digests of their lower-case form
// (blocked.sha256), so the repository never holds the name in plain text. A
// finding names the file, the line and the rule; it never repeats the matched
// text.
package hygiene

import (
	"bufio"
	"bytes"
	"crypto/sha256"
	_ "embed"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
)

// blockedSource is the embedded blocked.sha256.
//
//go:embed blocked.sha256
var blockedSource string

// Rule names. A finding carries one of these.
const (
	RuleBlockedWord = "blocked-word"
	RuleHomePath    = "home-path"
	RuleEmail       = "email"
	RuleBinaryFile  = "binary-file"
)

// handleDigest is the SHA-256 of the GitHub handle in the module path. It is
// one of the blocked digests. It is excused only on a line that holds a
// GitHub URL, and the excuse covers that word alone.
const handleDigest = "e935640741692c6145bec1cafb0069a99f90baa514bf2e3be6b0ce0c0836550c"

var (
	// wordPattern matches a word: a maximal run of Unicode letters and digits.
	// Every other character, underscore and hyphen included, separates words.
	wordPattern = regexp.MustCompile(`[\p{L}\p{N}]+`)
	homePattern = regexp.MustCompile(`(?i)/(?:users|home)/([A-Za-z0-9._-]+)`)
	// emailPattern matches local@domain. The final label is at least two
	// letters and starts with a letter, so a label that is shorter or holds a
	// non-letter (a@b.c, a@x.1, x@pkg.F) is not an address.
	emailPattern  = regexp.MustCompile(`([A-Za-z0-9._%+-]+)@([A-Za-z0-9-]+(?:\.[A-Za-z0-9-]+)*\.[A-Za-z]{2,})`)
	digestPattern = regexp.MustCompile(`^[0-9a-f]{64}$`)
)

// reservedDomains are example domains an address may name. They match on whole
// labels: the domain itself or a subdomain of it. A domain that merely ends in
// one of these names is not reserved (notexample.com, example.com.evil.io).
var reservedDomains = []string{"example.com", "example.org", "example.net"}

// reservedLabels are final labels reserved for documentation or the local
// network. An address whose last label is one of these is not a person's
// (x.example, a.test).
var reservedLabels = map[string]bool{
	"invalid": true, "example": true, "test": true, "localhost": true,
}

// agentDomain is the town's own domain, used by agent identities.
const agentDomain = "gastown.local"

// placeholderHomes are account names a fixture may use in a home path. A
// home path with any other name is a finding.
var placeholderHomes = map[string]bool{
	"example": true, "test": true, "tester": true, "user": true, "username": true,
}

// Rule is one kind of line match. The match reports whether a line holds one.
type Rule struct {
	Name  string
	match func(line string, blocked map[string]bool) bool
}

// DefaultRules returns the line rules every scan applies. The binary-file rule
// is not one of them: Scan applies it to every tracked file itself.
func DefaultRules() []Rule {
	return []Rule{
		{Name: RuleBlockedWord, match: matchBlockedWord},
		{Name: RuleHomePath, match: matchHomePath},
		{Name: RuleEmail, match: matchEmail},
	}
}

// Finding is one match: the file and line it is on, and the rule it breaks.
// Line is 0 for a whole-file finding: the binary-file rule, and a blocked word
// in the path itself.
type Finding struct {
	Path string
	Line int
	Rule string
}

// Allow excuses one match in one tracked file. A text rule is excused by the
// SHA-256 of the exact line content (LineSHA256), so the excuse covers that
// line and no other. The binary-file rule is excused by path alone, since
// binary content is never scanned. Reason says why the match may stay.
type Allow struct {
	Path       string
	Rule       string
	LineSHA256 string
	Reason     string
}

// DefaultAllow is empty. The GitHub handle is excused by the line rule, and
// the module path needs no entry of its own.
var DefaultAllow []Allow

// Scan reads each path in fsys and returns the findings that no allow entry
// covers, one per line and rule. A path that holds a blocked word is one
// blocked-word finding, with no line, and no allow entry excuses it: the file
// is renamed. A tracked file with a NUL byte is a binary-file finding, and its
// content is never scanned. An unreadable path is an error, never a clean
// pass. So is a scan with no blocked digests or no rules: either would find
// nothing and read as clean.
func Scan(fsys fs.FS, paths []string, rules []Rule, blocked map[string]bool, allow []Allow) ([]Finding, error) {
	if len(blocked) == 0 {
		return nil, errors.New("no blocked digests loaded: refusing to scan")
	}
	if len(rules) == 0 {
		return nil, errors.New("no rules given: refusing to scan")
	}
	var findings []Finding
	for _, p := range paths {
		if pathBlocked(p, blocked) {
			findings = append(findings, Finding{Path: p, Rule: RuleBlockedWord})
		}
		data, err := fs.ReadFile(fsys, p)
		if err != nil {
			return nil, fmt.Errorf("read %s: %w", p, err)
		}
		if isBinary(data) {
			if !binaryExcused(allow, p) {
				findings = append(findings, Finding{Path: p, Rule: RuleBinaryFile})
			}
			continue
		}
		for i, line := range strings.Split(string(data), "\n") {
			for _, r := range rules {
				if r.match(line, blocked) && !lineExcused(allow, p, r.Name, line) {
					findings = append(findings, Finding{Path: p, Line: i + 1, Rule: r.Name})
				}
			}
		}
	}
	return findings, nil
}

// ValidateAllow returns an error naming each entry that is refused. An entry is
// refused when it has an empty reason, an empty path, an unknown rule, or a
// path no tracked file has. A text-rule entry is refused when it has no line
// hash (a file-scoped excuse), when its hash matches no line (stale), or when
// the rule does not fire on any line that matches (the finding it excuses is
// gone). The blocked-word rule reads the embedded digests. A binary-file entry
// is refused when its file is not binary. An excuse must be justified and must
// still be in use.
func ValidateAllow(allow []Allow, fsys fs.FS, paths []string) error {
	blocked, err := LoadEmbeddedBlocked()
	if err != nil {
		return fmt.Errorf("load blocked digests: %w", err)
	}
	var problems []string
	for _, a := range allow {
		problem, err := allowProblem(a, fsys, paths, blocked)
		if err != nil {
			return err
		}
		if problem != "" {
			problems = append(problems, fmt.Sprintf("allow entry (path %q, rule %q) %s", a.Path, a.Rule, problem))
		}
	}
	if len(problems) > 0 {
		return errors.New(strings.Join(problems, "; "))
	}
	return nil
}

// ruleNamed returns the line rule called name, and whether one exists.
func ruleNamed(name string) (Rule, bool) {
	for _, r := range DefaultRules() {
		if r.Name == name {
			return r, true
		}
	}
	return Rule{}, false
}

// allowProblem returns why an entry is refused, or "" when the entry is sound.
// It returns an error only when a tracked file cannot be read.
func allowProblem(a Allow, fsys fs.FS, paths []string, blocked map[string]bool) (string, error) {
	switch {
	case strings.TrimSpace(a.Reason) == "":
		return "has no reason", nil
	case a.Path == "":
		return "has an empty path, which would excuse the rule everywhere", nil
	}
	rule, textRule := ruleNamed(a.Rule)
	if !textRule && a.Rule != RuleBinaryFile {
		return "names no known rule", nil
	}
	if !slices.Contains(paths, a.Path) {
		return "matches no tracked file", nil
	}
	data, err := fs.ReadFile(fsys, a.Path)
	if err != nil {
		return "", fmt.Errorf("read %s: %w", a.Path, err)
	}
	if a.Rule == RuleBinaryFile {
		switch {
		case a.LineSHA256 != "":
			return "is a binary-file excuse, which is by path only", nil
		case !isBinary(data):
			return "matches no binary file", nil
		}
		return "", nil
	}
	if isBinary(data) {
		return "is a binary file, which only the binary-file rule can excuse", nil
	}
	if a.LineSHA256 == "" {
		return "is file-scoped: a text rule needs the SHA-256 of the exact line", nil
	}
	matched := false
	for _, line := range strings.Split(string(data), "\n") {
		if HashLine(line) != a.LineSHA256 {
			continue
		}
		matched = true
		if rule.match(line, blocked) {
			return "", nil
		}
	}
	if matched {
		return "excuses a line the rule does not flag", nil
	}
	return "matches no tracked line (stale hash)", nil
}

// HashWord returns the hex SHA-256 of word in lower case: the form that
// blocked.sha256 holds.
func HashWord(word string) string {
	sum := sha256.Sum256([]byte(strings.ToLower(word)))
	return hex.EncodeToString(sum[:])
}

// HashLine returns the hex SHA-256 of a line's exact content: the form an Allow
// entry holds in LineSHA256.
func HashLine(line string) string {
	sum := sha256.Sum256([]byte(line))
	return hex.EncodeToString(sum[:])
}

// LoadBlocked reads a blocked list: one lower-case SHA-256 hex digest per line.
// Blank lines and # comments are skipped. A line that is not a digest is an
// error, and the error does not echo the line, since it may hold a name. A
// list with no digests is an error too.
func LoadBlocked(r io.Reader) (map[string]bool, error) {
	blocked := map[string]bool{}
	sc := bufio.NewScanner(r)
	for n := 1; sc.Scan(); n++ {
		line := strings.TrimSpace(sc.Text())
		if line == "" || strings.HasPrefix(line, "#") {
			continue
		}
		if !digestPattern.MatchString(line) {
			return nil, fmt.Errorf("blocked list line %d is not a SHA-256 hex digest", n)
		}
		blocked[line] = true
	}
	if err := sc.Err(); err != nil {
		return nil, fmt.Errorf("read blocked list: %w", err)
	}
	if len(blocked) == 0 {
		return nil, errors.New("blocked list holds no digests")
	}
	return blocked, nil
}

// LoadEmbeddedBlocked returns the blocked list compiled into this package.
func LoadEmbeddedBlocked() (map[string]bool, error) {
	return LoadBlocked(strings.NewReader(blockedSource))
}

// FindRoot returns the nearest directory at or above dir that holds go.mod.
func FindRoot(dir string) (string, error) {
	d := dir
	for {
		_, err := os.Stat(filepath.Join(d, "go.mod"))
		if err == nil {
			return d, nil
		}
		if !errors.Is(err, fs.ErrNotExist) {
			return "", fmt.Errorf("stat go.mod in %s: %w", d, err)
		}
		parent := filepath.Dir(d)
		if parent == d {
			return "", fmt.Errorf("no go.mod at or above %s", dir)
		}
		d = parent
	}
}

// TrackedFiles lists the files git knows in root: the tracked ones and the
// untracked ones that are not ignored. It asks git, and never walks the
// directory, so it works in a linked worktree, where .git is a file.
func TrackedFiles(root string) ([]string, error) {
	out, err := exec.Command("git", "-C", root, "ls-files", "-z", "--cached", "--others", "--exclude-standard").Output()
	if err != nil {
		return nil, fmt.Errorf("git ls-files in %s: %w", root, err)
	}
	var paths []string
	for _, p := range bytes.Split(out, []byte{0}) {
		if len(p) > 0 {
			paths = append(paths, string(p))
		}
	}
	return paths, nil
}

func isBinary(data []byte) bool {
	return bytes.IndexByte(data, 0) >= 0
}

func lineExcused(allow []Allow, path, rule, line string) bool {
	if len(allow) == 0 {
		return false
	}
	h := HashLine(line)
	for _, a := range allow {
		if a.Path == path && a.Rule == rule && a.LineSHA256 == h {
			return true
		}
	}
	return false
}

func binaryExcused(allow []Allow, path string) bool {
	for _, a := range allow {
		if a.Path == path && a.Rule == RuleBinaryFile {
			return true
		}
	}
	return false
}

// pathBlocked reports whether a whole word in the tracked path has a blocked
// digest, split as the content rule splits a line. It has no GitHub-handle
// excuse: a path is renamed, never excused.
func pathBlocked(path string, blocked map[string]bool) bool {
	for _, w := range wordPattern.FindAllString(path, -1) {
		if blocked[HashWord(w)] {
			return true
		}
	}
	return false
}

// matchBlockedWord reports whether a whole word on the line has a blocked
// digest. A longer word that only contains a blocked word does not match. On a
// line that holds a GitHub URL, the handle word is excused; any other blocked
// word on that line still matches.
func matchBlockedWord(line string, blocked map[string]bool) bool {
	lower := strings.ToLower(line)
	// The second needle is split so this line does not itself form an address.
	inURL := strings.Contains(lower, "github.com/") || strings.Contains(lower, "git@"+"github.com:")
	for _, w := range wordPattern.FindAllString(line, -1) {
		d := HashWord(w)
		if !blocked[d] || (inURL && d == handleDigest) {
			continue
		}
		return true
	}
	return false
}

// matchHomePath reports whether the line holds a home-directory path whose
// account name is not a placeholder.
func matchHomePath(line string, _ map[string]bool) bool {
	for _, m := range homePattern.FindAllStringSubmatch(line, -1) {
		if !placeholderHomes[strings.ToLower(m[1])] {
			return true
		}
	}
	return false
}

// matchEmail reports whether the line holds an email-shaped string that is not
// one of the exact shapes that are nobody's address: a reserved domain, the
// town's agent domain, or an ssh remote. An address is a finding when a colon
// follows it, unless it is the ssh-remote shape.
func matchEmail(line string, _ map[string]bool) bool {
	for _, m := range emailPattern.FindAllStringSubmatchIndex(line, -1) {
		local := strings.ToLower(line[m[2]:m[3]])
		domain := strings.ToLower(line[m[4]:m[5]])
		if end := m[1]; end < len(line) && line[end] == ':' {
			if local == "git" && end+1 < len(line) && isRemotePathChar(line[end+1]) {
				continue
			}
			return true
		}
		if reservedDomain(domain) {
			continue
		}
		return true
	}
	return false
}

// reservedDomain reports whether domain is reserved: the agent domain or a
// subdomain of it, an example domain matched on whole labels, or a domain whose
// last label is reserved.
func reservedDomain(domain string) bool {
	if domain == agentDomain || strings.HasSuffix(domain, "."+agentDomain) {
		return true
	}
	for _, d := range reservedDomains {
		if domain == d || strings.HasSuffix(domain, "."+d) {
			return true
		}
	}
	return reservedLabels[domain[strings.LastIndexByte(domain, '.')+1:]]
}

// remotePathChars are the characters that may start the path of an ssh remote.
// One of them right after the colon is what tells the remote from prose that
// names the address before a colon.
const remotePathChars = "abcdefghijklmnopqrstuvwxyzABCDEFGHIJKLMNOPQRSTUVWXYZ0123456789/._-~"

// isRemotePathChar reports whether c is a remote path character.
func isRemotePathChar(c byte) bool {
	return strings.IndexByte(remotePathChars, c) >= 0
}
