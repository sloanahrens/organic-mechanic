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
)

// handleDigest is the SHA-256 of the GitHub handle in the module path. It is
// one of the blocked digests. It is excused only on a line that holds a
// GitHub URL, and the excuse covers that word alone.
const handleDigest = "e935640741692c6145bec1cafb0069a99f90baa514bf2e3be6b0ce0c0836550c"

var (
	wordPattern   = regexp.MustCompile(`[A-Za-z0-9]+`)
	homePattern   = regexp.MustCompile(`(?i)/(?:users|home)/([A-Za-z0-9._-]+)`)
	emailPattern  = regexp.MustCompile(`([A-Za-z0-9._%+-]+)@([A-Za-z0-9-]+(?:\.[A-Za-z0-9-]+)*\.[A-Za-z]{2,})`)
	digestPattern = regexp.MustCompile(`^[0-9a-f]{64}$`)
)

// placeholderHomes are account names a fixture may use in a home path. A
// home path with any other name is a finding.
var placeholderHomes = map[string]bool{
	"example": true, "test": true, "tester": true, "user": true, "username": true,
}

// Rule is one kind of match. The match reports whether a line holds one.
type Rule struct {
	Name  string
	match func(line string, blocked map[string]bool) bool
}

// DefaultRules returns the rules every scan applies.
func DefaultRules() []Rule {
	return []Rule{
		{Name: RuleBlockedWord, match: matchBlockedWord},
		{Name: RuleHomePath, match: matchHomePath},
		{Name: RuleEmail, match: matchEmail},
	}
}

// Finding is one match: the file and line it is on, and the rule it breaks.
type Finding struct {
	Path string
	Line int
	Rule string
}

// Allow excuses one rule in one tracked file, or in every file under a
// directory prefix (a Path ending in "/"). Reason says why the match may stay.
type Allow struct {
	Path   string
	Rule   string
	Reason string
}

// DefaultAllow is empty. The GitHub handle is excused by the line rule, and
// the module path needs no entry of its own.
var DefaultAllow []Allow

// Scan reads each path in fsys and returns one Finding per line and rule that
// no allow entry covers. An unreadable path is an error, never a clean pass,
// and so is a scan with no blocked digests or no rules: those would find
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
		data, err := fs.ReadFile(fsys, p)
		if err != nil {
			return nil, fmt.Errorf("read %s: %w", p, err)
		}
		for i, line := range strings.Split(string(data), "\n") {
			for _, r := range rules {
				if !r.match(line, blocked) || allowed(allow, p, r.Name) {
					continue
				}
				findings = append(findings, Finding{Path: p, Line: i + 1, Rule: r.Name})
			}
		}
	}
	return findings, nil
}

// ValidateAllow returns an error naming each entry with an empty reason and
// each entry that matches no tracked path. An excuse must be justified and
// must still be in use.
func ValidateAllow(allow []Allow, tracked []string) error {
	var problems []string
	for _, a := range allow {
		if strings.TrimSpace(a.Reason) == "" {
			problems = append(problems, fmt.Sprintf("allow entry (path %q, rule %q) has no reason", a.Path, a.Rule))
		}
		if !slices.ContainsFunc(tracked, func(p string) bool { return pathMatches(a.Path, p) }) {
			problems = append(problems, fmt.Sprintf("allow entry (path %q, rule %q) matches no tracked file", a.Path, a.Rule))
		}
	}
	if len(problems) > 0 {
		return errors.New(strings.Join(problems, "; "))
	}
	return nil
}

// HashWord returns the hex SHA-256 of word in lower case: the form that
// blocked.sha256 holds.
func HashWord(word string) string {
	sum := sha256.Sum256([]byte(strings.ToLower(word)))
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

func allowed(allow []Allow, path, rule string) bool {
	for _, a := range allow {
		if a.Rule == rule && pathMatches(a.Path, path) {
			return true
		}
	}
	return false
}

func pathMatches(entry, path string) bool {
	if strings.HasSuffix(entry, "/") {
		return strings.HasPrefix(path, entry)
	}
	return entry == path
}

// matchBlockedWord reports whether a whole word on the line has a blocked
// digest. A word is a maximal run of letters and digits, so a longer word that
// only contains a blocked word does not match. On a line that holds a GitHub
// URL, the handle word is excused; any other blocked word on that line still
// matches.
func matchBlockedWord(line string, blocked map[string]bool) bool {
	lower := strings.ToLower(line)
	inURL := strings.Contains(lower, "github.com/") || strings.Contains(lower, "git@github.com:")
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
// a reserved example, test or invalid address. The git@github.com clone URL is
// not a person's address, so it does not match.
func matchEmail(line string, _ map[string]bool) bool {
	for _, m := range emailPattern.FindAllStringSubmatch(line, -1) {
		local, domain := strings.ToLower(m[1]), strings.ToLower(m[2])
		if local == "git" && domain == "github.com" {
			continue
		}
		if strings.HasPrefix(domain, "example.") || strings.HasSuffix(domain, ".test") || strings.HasSuffix(domain, ".invalid") {
			continue
		}
		return true
	}
	return false
}
