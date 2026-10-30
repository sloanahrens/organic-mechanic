package gitdiff

import (
	"errors"
	"fmt"
	"os/exec"
	"strconv"
	"strings"
)

// Match is one line of the working tree in which a word appears: the file, the
// line's number, and the line's own text.
type Match struct {
	Path string
	Line int
	Text string
}

// Runner runs one git command in dir and reports what it wrote and how it
// exited. A non-zero exit is a result, not a failure — git grep exits 1 to
// mean "no match" — so err is reserved for a git that could not be run at
// all. The seam exists so the parsing below is driven by a fake: only the e2e
// test runs the git binary.
type Runner func(dir string, args ...string) (stdout, stderr string, exit int, err error)

// Git is the Runner behind the git binary. It is the only implementation that
// starts a process, and it reports git grep's exit 1 as the ordinary result it
// is, keeping stderr so the caller can tell "no match" from a real failure.
func Git(dir string, args ...string) (string, string, int, error) {
	cmd := exec.Command("git", append([]string{"-C", dir}, args...)...)
	var stdout, stderr strings.Builder
	cmd.Stdout = &stdout
	cmd.Stderr = &stderr
	err := cmd.Run()
	if err == nil {
		return stdout.String(), stderr.String(), 0, nil
	}
	var exit *exec.ExitError
	if errors.As(err, &exit) {
		return stdout.String(), stderr.String(), exit.ExitCode(), nil
	}
	return stdout.String(), stderr.String(), -1, err
}

// Occurrences returns every line of dir's working tree in which word appears
// as a whole word, with the line's text. It is how om checks a reviewer's
// claim that a symbol is undeclared against the tree the reviewer was rooted
// in (om-uen): the working tree is what a reviewer's Read, Grep and Glob see,
// untracked files included, and the line's text is what tells a declaration
// from a mention.
//
// A repository with no match is not an error: git grep exits 1 for it, and
// the empty result is the answer. Anything else — dir is not a repository,
// git is missing — is an error, because "om could not look" must never be
// read as "the symbol is absent" (the caller keeps the finding at the
// severity the reviewer gave it).
func Occurrences(dir, word string) ([]Match, error) {
	return occurrences(Git, dir, word)
}

// occurrences is Occurrences with the runner supplied, which is what the unit
// tests drive with a fake.
func occurrences(run Runner, dir, word string) ([]Match, error) {
	if word == "" {
		return nil, errors.New("gitdiff: empty word")
	}
	// -F keeps the pattern literal (the word comes from a finding's text),
	// -w makes it a whole word, -n gives the line number, -I skips binary
	// files, and --untracked includes files the reviewer can read but git
	// does not track yet. With -z a record is "path\0line\0text\n", so a path
	// holding a colon cannot be misread as the line separator.
	stdout, stderr, exit, err := run(dir, "grep", "--untracked", "-n", "-z", "-F", "-w", "-I", "--", word)
	if err != nil {
		return nil, fmt.Errorf("git grep -w %s: %w", word, err)
	}
	if exit == 1 && strings.TrimSpace(stderr) == "" {
		return nil, nil
	}
	if exit != 0 {
		msg := strings.TrimSpace(stderr)
		if msg == "" {
			msg = fmt.Sprintf("exit status %d", exit)
		}
		return nil, fmt.Errorf("git grep -w %s: %s", word, msg)
	}
	matches, err := parseMatches(stdout)
	if err != nil {
		return nil, fmt.Errorf("git grep -w %s: %w", word, err)
	}
	return matches, nil
}

// parseMatches reads git grep's -z -n framing: one record per match, the path
// and the line number NUL-terminated, the line's text ending at the newline.
// A record that does not hold both separators is a failure of the framing
// rather than a match, and is reported without the record's text — the line
// belongs to the reviewed tree and an error message is not where it belongs.
func parseMatches(out string) ([]Match, error) {
	var matches []Match
	for rec := range strings.SplitSeq(out, "\n") {
		if rec == "" {
			continue
		}
		path, rest, ok := strings.Cut(rec, "\x00")
		if !ok {
			return nil, errors.New("malformed git grep record: no path separator")
		}
		num, text, ok := strings.Cut(rest, "\x00")
		if !ok {
			return nil, errors.New("malformed git grep record: no line separator")
		}
		line, err := strconv.Atoi(num)
		if err != nil {
			return nil, errors.New("malformed git grep record: line is not a number")
		}
		matches = append(matches, Match{Path: path, Line: line, Text: text})
	}
	return matches, nil
}
