package gitdiff

import (
	"errors"
	"fmt"
	"os/exec"
	"strings"
)

// WordFiles returns the repo-relative paths of the files in dir's working
// tree in which word appears as a whole word. It is how om checks a
// reviewer's claim that a symbol is undeclared against the tree the reviewer
// was rooted in (om-uen): the working tree is what a reviewer's Read, Grep
// and Glob see, untracked files included, so a hit here is a file the
// reviewer could have read.
//
// A repository with no match is not an error: git grep exits 1 for it, and
// the empty result is the answer. Anything else — dir is not a repository,
// git is missing — is an error, because "om could not look" must never be
// read as "the symbol is absent" (the caller keeps the finding at the
// severity the reviewer gave it).
func WordFiles(dir, word string) ([]string, error) {
	if word == "" {
		return nil, errors.New("gitdiff: empty word")
	}
	// -F keeps the pattern literal (the word comes from a finding's text),
	// -w makes it a whole word, -I skips binary files, and --untracked
	// includes files the reviewer can read but git does not track yet.
	cmd := exec.Command("git", "-C", dir, "grep", "--untracked", "-l", "-z", "-F", "-w", "-I", "--", word)
	var stdout, stderr strings.Builder
	cmd.Stdout = &stdout
	cmd.Stderr = &stderr
	err := cmd.Run()
	if err != nil {
		var exit *exec.ExitError
		if errors.As(err, &exit) && exit.ExitCode() == 1 && strings.TrimSpace(stderr.String()) == "" {
			return nil, nil
		}
		msg := strings.TrimSpace(stderr.String())
		if msg == "" {
			msg = err.Error()
		}
		return nil, fmt.Errorf("git grep -w %s: %s", word, msg)
	}
	var files []string
	for name := range strings.SplitSeq(stdout.String(), "\x00") {
		if name != "" {
			files = append(files, name)
		}
	}
	return files, nil
}
