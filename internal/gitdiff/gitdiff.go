// Package gitdiff acquires the unified diff and changed-file list that om
// hands to prompt assembly. Three input forms: an explicit base/head ref
// pair (diffed from their merge base), a branch (compared against its
// merge-base with the default branch), and a unified diff read from a stream
// (stdin). Git operations shell out to the git binary; nothing here links a
// git library.
package gitdiff

import (
	"fmt"
	"io"
	"os/exec"
	"strconv"
	"strings"
)

// Result is the extracted diff handed to prompt assembly.
type Result struct {
	Text  string   // unified diff text
	Wide  string   // --function-context diff, whole changed functions; empty for stdin, over maxWideDiffBytes, or on failure
	Files []string // changed file paths (new path for renames)

	// Commits lists the commits in base..head, oldest first. Only a result
	// extracted from a ref range has them; a diff read from a stream has no
	// history behind it, so the prompt omits the commit-message section
	// (om-t2t).
	Commits []Commit
}

// Commit is one commit of the reviewed range: what its author wrote to
// explain it.
type Commit struct {
	SHA     string // abbreviated sha
	Subject string
	Body    string // message after the subject line, trimmed; may be empty
}

// runGit executes git in dir with deterministic diff settings and returns
// stdout. Stderr is folded into the error for actionable messages.
func runGit(dir string, args ...string) (string, error) {
	base := []string{"-C", dir, "-c", "core.quotepath=false"}
	cmd := exec.Command("git", append(base, args...)...)
	var stdout, stderr strings.Builder
	cmd.Stdout = &stdout
	cmd.Stderr = &stderr
	if err := cmd.Run(); err != nil {
		msg := strings.TrimSpace(stderr.String())
		if msg == "" {
			msg = err.Error()
		}
		return "", fmt.Errorf("git %s: %s", strings.Join(args, " "), msg)
	}
	return stdout.String(), nil
}

// diffArgs returns the shared flags for diff invocations: rename detection
// on, no external drivers or color so output is stable across hosts.
func diffArgs(extra ...string) []string {
	return append([]string{"diff", "--no-color", "--no-ext-diff", "-M"}, extra...)
}

// maxWideDiffBytes caps Result.Wide; a larger wide diff falls back to Text.
const maxWideDiffBytes = 96 * 1024

// extract produces the diff text and changed-file list from diffBase to head,
// and the commit list of commitBase..head. The two bases differ for FromRefs,
// whose diff starts at the merge base while its commit list stays base..head.
func extract(dir, diffBase, commitBase, head string) (*Result, error) {
	text, err := runGit(dir, diffArgs(diffBase, head, "--")...)
	if err != nil {
		return nil, err
	}
	// The wide diff is optional context: a failure or oversize falls back to
	// Text, which is complete, so no new error is returned.
	wide, werr := runGit(dir, diffArgs("--function-context", diffBase, head, "--")...)
	if werr != nil || len(wide) > maxWideDiffBytes {
		wide = ""
	}
	namesOut, err := runGit(dir, diffArgs("--name-only", "-z", diffBase, head, "--")...)
	if err != nil {
		return nil, err
	}
	var files []string
	for f := range strings.SplitSeq(namesOut, "\x00") {
		if f != "" {
			files = append(files, f)
		}
	}
	commits, err := commitLog(dir, commitBase, head)
	if err != nil {
		return nil, err
	}
	return &Result{Text: text, Wide: wide, Files: files, Commits: commits}, nil
}

// Field and record separators for the git log format below. Control
// characters, because no commit message carries them in practice and a
// printable delimiter could be typed into one.
const (
	logFieldSep  = "\x1f"
	logRecordSep = "\x1e"
)

// commitLog lists the commits in base..head, oldest first.
func commitLog(dir, base, head string) ([]Commit, error) {
	out, err := runGit(dir, "log", "--reverse", "--no-color",
		"--format=%h%x1f%s%x1f%b%x1e", base+".."+head, "--")
	if err != nil {
		return nil, err
	}
	return parseLog(out), nil
}

// parseLog splits commitLog's output into commits. A record is
// "sha<US>subject<US>body<RS>"; git adds a newline between records, which
// the trims below absorb.
func parseLog(out string) []Commit {
	var commits []Commit
	for rec := range strings.SplitSeq(out, logRecordSep) {
		if strings.TrimSpace(rec) == "" {
			continue
		}
		fields := strings.SplitN(rec, logFieldSep, 3)
		c := Commit{SHA: strings.TrimSpace(fields[0])}
		if len(fields) > 1 {
			c.Subject = strings.TrimSpace(fields[1])
		}
		if len(fields) > 2 {
			c.Body = strings.TrimSpace(fields[2])
		}
		commits = append(commits, c)
	}
	return commits
}

// FromRefs extracts a review range: the diff from the merge base of base and
// head to head, and the commits in base..head. Starting the diff at the merge
// base means work that landed on base after the branch point does not appear
// as removed by head; when base is already an ancestor of head — a merged
// tree — this is the same diff as the two tips.
func FromRefs(dir, base, head string) (*Result, error) {
	mb, err := mergeBase(dir, base, head)
	if err != nil {
		return nil, err
	}
	return extract(dir, mb, base, head)
}

// mergeBase returns the best common ancestor of base and head. A ref git
// cannot resolve, or two histories with no common ancestor, is an error
// naming both refs: there is no range to review, so it is never reported as
// an empty diff or a two-tip diff.
func mergeBase(dir, base, head string) (string, error) {
	out, err := runGit(dir, "merge-base", base, head)
	if err != nil {
		return "", fmt.Errorf("no merge base of %s and %s: %w", base, head, err)
	}
	return strings.TrimSpace(out), nil
}

// FromBranch extracts a branch's own changes: the diff from its merge-base
// with the repository's default branch to the branch tip. Commits landing on
// the default branch after the branch point do not appear.
func FromBranch(dir, branch string) (*Result, error) {
	def, err := DefaultBranch(dir)
	if err != nil {
		return nil, err
	}
	baseOut, err := runGit(dir, "merge-base", def, branch)
	if err != nil {
		return nil, err
	}
	mb := strings.TrimSpace(baseOut)
	return extract(dir, mb, mb, branch)
}

// FromReader extracts a Result from unified diff text on a stream (stdin).
// The diff text is kept verbatim; the changed-file list is parsed from the
// per-file headers.
func FromReader(r io.Reader) (*Result, error) {
	raw, err := io.ReadAll(r)
	if err != nil {
		return nil, fmt.Errorf("reading diff: %w", err)
	}
	text := string(raw)
	var files []string
	for line := range strings.SplitSeq(text, "\n") {
		if name, ok := strings.CutPrefix(line, "diff --git "); ok {
			files = append(files, headerNewPath(name))
		}
	}
	return &Result{Text: text, Files: files}, nil
}

// headerNewPath extracts the post-image path from the "a/old b/new" tail of a
// "diff --git" header line. Paths with special characters arrive C-quoted
// ("b/wei\trd.txt") and are unquoted.
func headerNewPath(header string) string {
	if strings.HasSuffix(header, `"`) {
		if i := strings.LastIndex(header[:len(header)-1], `"`); i >= 0 {
			if p, err := strconv.Unquote(header[i:]); err == nil {
				return strings.TrimPrefix(p, "b/")
			}
		}
	}
	if i := strings.LastIndex(header, " b/"); i >= 0 {
		return header[i+len(" b/"):]
	}
	return header
}

// DefaultBranch resolves the repository's default branch: origin/HEAD when a
// remote declares one, otherwise the first of main/master that exists.
func DefaultBranch(dir string) (string, error) {
	if out, err := runGit(dir, "symbolic-ref", "--short", "refs/remotes/origin/HEAD"); err == nil {
		return strings.TrimSpace(out), nil
	}
	for _, name := range []string{"main", "master"} {
		if _, err := runGit(dir, "rev-parse", "--verify", "--quiet", "refs/heads/"+name); err == nil {
			return name, nil
		}
	}
	return "", fmt.Errorf("cannot determine default branch in %s: no origin/HEAD, main, or master", dir)
}
