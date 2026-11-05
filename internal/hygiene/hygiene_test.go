// Package hygiene keeps the operator's name out of the repository's text.
//
// The operator does not want their name committed. History is not rewritten;
// this test stops new occurrences from landing. The package holds
// only tests: the scanner, its allowlist and the checks on both live here, so
// nothing non-test exists without a caller.
package hygiene

import (
	"bytes"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// operatorPatterns are matched case-insensitively against every line, so the
// lowercase crew path in a comment is caught as well as the capitalised name.
var operatorPatterns = []string{"Sloan", "sloan.ahrens", "bildit", "/Users/sloan", "sloanahrens"}

// anyPattern in an excuse matches every operator pattern.
const anyPattern = "*"

// selfReason is shared by the entries for this file: its pattern list and its
// fixtures are the literals the scanner looks for.
const selfReason = "this test's own pattern list and fixture literals"

// operatorExcuses are the only places an operator pattern may stay. Each
// names what it excuses and why. A match is credited to the first entry that
// covers it, so order matters, and an entry that never gets credit is reported.
var operatorExcuses = []excuse{
	{path: "go.mod", pattern: anyPattern, reason: "class 3: the Go module path is github.com/sloanahrens/organic-mechanic; renaming it is out of scope"},
	{path: "", pattern: anyPattern, lineHas: "github.com/sloanahrens/", reason: "class 3: import paths and URLs under the module path stay"},
	{path: "internal/hygiene/hygiene_test.go", pattern: "Sloan", reason: selfReason},
	{path: "internal/hygiene/hygiene_test.go", pattern: "sloan.ahrens", reason: selfReason},
	{path: "internal/hygiene/hygiene_test.go", pattern: "bildit", reason: selfReason},
	{path: "internal/hygiene/hygiene_test.go", pattern: "/Users/sloan", reason: selfReason},
	{path: "internal/hygiene/hygiene_test.go", pattern: "sloanahrens", reason: selfReason},
}

// skipDirs are never walked: VCS metadata and vendored or installed code.
var skipDirs = map[string]bool{".git": true, "node_modules": true, "vendor": true}

// binarySniff is how many leading bytes are checked for a NUL. A file with a
// NUL in that span is treated as binary and not scanned.
const binarySniff = 8000

// excuse covers matches of a pattern (or any pattern) in some files or lines.
type excuse struct {
	path    string // repo-relative file, a directory prefix ending in "/", or "" for every file
	pattern string // the operator pattern excused, or anyPattern
	lineHas string // when set, only lines containing this (case-insensitive) are excused
	reason  string // why the match may stay; an empty reason fails the test
}

// hit is one occurrence of an operator pattern that no excuse covers.
type hit struct {
	file    string // slash-separated, relative to the scanned root
	line    int    // 1-based
	pattern string
}

// scan walks root and returns the hits no excuse covers, and for each excuse
// how many matches it covered. An unreadable entry is an error, never a clean
// pass: a file the scan cannot read might hold the name.
func scan(root string, patterns []string, excuses []excuse) ([]hit, []int, error) {
	var hits []hit
	used := make([]int, len(excuses))
	err := filepath.WalkDir(root, func(p string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if d.IsDir() {
			if p != root && skipDirs[d.Name()] {
				return filepath.SkipDir
			}
			return nil
		}
		rel, err := filepath.Rel(root, p)
		if err != nil {
			return err
		}
		rel = filepath.ToSlash(rel)
		data, err := os.ReadFile(p)
		if err != nil {
			return fmt.Errorf("read %s: %w", rel, err)
		}
		head := data
		if len(head) > binarySniff {
			head = head[:binarySniff]
		}
		if bytes.IndexByte(head, 0) >= 0 {
			return nil
		}
		for i, line := range strings.Split(string(data), "\n") {
			lower := strings.ToLower(line)
			for _, pattern := range patterns {
				if !strings.Contains(lower, strings.ToLower(pattern)) {
					continue
				}
				if idx := excusedBy(rel, pattern, lower, excuses); idx >= 0 {
					used[idx]++
					continue
				}
				hits = append(hits, hit{file: rel, line: i + 1, pattern: pattern})
			}
		}
		return nil
	})
	return hits, used, err
}

// excusedBy returns the index of the first excuse covering this match, or -1.
func excusedBy(rel, pattern, lowerLine string, excuses []excuse) int {
	for i, e := range excuses {
		if !pathMatches(e.path, rel) {
			continue
		}
		if e.pattern != anyPattern && !strings.EqualFold(e.pattern, pattern) {
			continue
		}
		if e.lineHas != "" && !strings.Contains(lowerLine, strings.ToLower(e.lineHas)) {
			continue
		}
		return i
	}
	return -1
}

func pathMatches(path, rel string) bool {
	switch {
	case path == "":
		return true
	case strings.HasSuffix(path, "/"):
		return strings.HasPrefix(rel, path)
	default:
		return rel == path
	}
}

// justify reports excuses with no reason and excuses that covered no match
// under root.
func justify(root string, patterns []string, excuses []excuse) ([]string, error) {
	_, used, err := scan(root, patterns, excuses)
	if err != nil {
		return nil, err
	}
	var problems []string
	for i, e := range excuses {
		if strings.TrimSpace(e.reason) == "" {
			problems = append(problems, fmt.Sprintf("excuse %d (path %q, pattern %q) has no reason", i, e.path, e.pattern))
		}
		if used[i] == 0 {
			problems = append(problems, fmt.Sprintf("excuse %d (path %q, pattern %q) matches no line", i, e.path, e.pattern))
		}
	}
	return problems, nil
}

func TestNoOperatorNameInTree(t *testing.T) {
	hits, _, err := scan("../..", operatorPatterns, operatorExcuses)
	if err != nil {
		t.Fatalf("scan repository: %v", err)
	}
	for _, h := range hits {
		t.Errorf("%s:%d: operator name pattern %q is not allowlisted", h.file, h.line, h.pattern)
	}
}

func TestAllowlistEntriesAreUsedAndJustified(t *testing.T) {
	problems, err := justify("../..", operatorPatterns, operatorExcuses)
	if err != nil {
		t.Fatalf("justify repository: %v", err)
	}
	for _, p := range problems {
		t.Error(p)
	}

	t.Run("empty reason is refused", func(t *testing.T) {
		root := t.TempDir()
		writeFixture(t, root, "a.txt", "Sloan\n")
		problems, err := justify(root, []string{"Sloan"}, []excuse{{path: "a.txt", pattern: "Sloan"}})
		if err != nil {
			t.Fatalf("justify: %v", err)
		}
		if len(problems) != 1 || !strings.Contains(problems[0], "has no reason") {
			t.Errorf("problems = %q, want one no-reason problem", problems)
		}
	})

	t.Run("entry matching no line is refused", func(t *testing.T) {
		root := t.TempDir()
		writeFixture(t, root, "b.txt", "clean\n")
		problems, err := justify(root, []string{"Sloan"}, []excuse{{path: "b.txt", pattern: "Sloan", reason: "fixture"}})
		if err != nil {
			t.Fatalf("justify: %v", err)
		}
		if len(problems) != 1 || !strings.Contains(problems[0], "matches no line") {
			t.Errorf("problems = %q, want one matches-no-line problem", problems)
		}
	})

	t.Run("used and reasoned entry passes", func(t *testing.T) {
		root := t.TempDir()
		writeFixture(t, root, "c.txt", "Sloan\n")
		problems, err := justify(root, []string{"Sloan"}, []excuse{{path: "c.txt", pattern: "Sloan", reason: "fixture"}})
		if err != nil {
			t.Fatalf("justify: %v", err)
		}
		if len(problems) != 0 {
			t.Errorf("problems = %q, want none", problems)
		}
	})
}

func TestScanNamesFileAndLine(t *testing.T) {
	root := t.TempDir()
	writeFixture(t, root, "notes/readme.txt", "first\nsecond\nThe Sloan Ahrens fixture\n")

	hits, _, err := scan(root, operatorPatterns, nil)
	if err != nil {
		t.Fatalf("scan: %v", err)
	}
	want := hit{file: "notes/readme.txt", line: 3, pattern: "Sloan"}
	if len(hits) != 1 || hits[0] != want {
		t.Errorf("hits = %+v, want exactly %+v", hits, want)
	}
}

func TestScanMatchesCaseInsensitively(t *testing.T) {
	root := t.TempDir()
	writeFixture(t, root, "e2e/comment.go", "// ~/gt/beads/crew/sloan-be-wgs\n")

	hits, _, err := scan(root, operatorPatterns, nil)
	if err != nil {
		t.Fatalf("scan: %v", err)
	}
	if len(hits) != 1 || hits[0].file != "e2e/comment.go" || hits[0].line != 1 {
		t.Errorf("hits = %+v, want the lowercase crew path on line 1", hits)
	}
}

func TestLineExcuseCoversOnlyItsLine(t *testing.T) {
	root := t.TempDir()
	writeFixture(t, root, "cmd/main.go", "import \"github.com/sloanahrens/x\"\n// the name is Sloan\n")
	excuses := []excuse{{pattern: anyPattern, lineHas: "github.com/sloanahrens/", reason: "fixture"}}

	hits, _, err := scan(root, operatorPatterns, excuses)
	if err != nil {
		t.Fatalf("scan: %v", err)
	}
	if len(hits) != 1 || hits[0].line != 2 {
		t.Errorf("hits = %+v, want only the prose name on line 2", hits)
	}
}

func TestScanSkipsVCSAndDependencyDirs(t *testing.T) {
	root := t.TempDir()
	writeFixture(t, root, ".git/config", "Sloan\n")
	writeFixture(t, root, "node_modules/pkg/index.js", "Sloan\n")
	writeFixture(t, root, "vendor/dep/dep.go", "Sloan\n")

	hits, _, err := scan(root, operatorPatterns, nil)
	if err != nil {
		t.Fatalf("scan: %v", err)
	}
	if len(hits) != 0 {
		t.Errorf("hits = %+v, want none: .git, node_modules and vendor are not walked", hits)
	}
}

func TestScanSkipsBinaryFiles(t *testing.T) {
	root := t.TempDir()
	writeFixture(t, root, "bin/om", "\x7fELF\x00Sloan\n")

	hits, _, err := scan(root, operatorPatterns, nil)
	if err != nil {
		t.Fatalf("scan: %v", err)
	}
	if len(hits) != 0 {
		t.Errorf("hits = %+v, want none: a file with a NUL byte is binary", hits)
	}
}

func TestScanRefusesUnreadableEntry(t *testing.T) {
	root := t.TempDir()
	if err := os.Symlink(filepath.Join(root, "missing"), filepath.Join(root, "broken.txt")); err != nil {
		t.Fatalf("symlink: %v", err)
	}

	if _, _, err := scan(root, operatorPatterns, nil); err == nil {
		t.Error("scan of a dangling symlink returned no error; an unreadable file must not pass as clean")
	}
}

func writeFixture(t *testing.T, root, rel, content string) {
	t.Helper()
	path := filepath.Join(root, filepath.FromSlash(rel))
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatalf("mkdir for %s: %v", rel, err)
	}
	if err := os.WriteFile(path, []byte(content), 0o644); err != nil {
		t.Fatalf("write %s: %v", rel, err)
	}
}
