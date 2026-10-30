package cli

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"github.com/sloanahrens/organic-mechanic/internal/gitdiff"
	"github.com/sloanahrens/organic-mechanic/internal/symclaim"
)

// reviewTree is the checkout a reviewer was rooted in, as symclaim sees it
// (om-uen): git grep for where a symbol is mentioned, the file itself for
// what the mention means. It is the same directory the reviewer backend ran
// in, so what om checks is what the reviewer's own Read and Grep could see.
type reviewTree struct {
	root string
}

// Occurrences reports every working-tree line the symbol appears on,
// untracked files included.
func (t reviewTree) Occurrences(symbol string) ([]symclaim.Occurrence, error) {
	matches, err := gitdiff.Occurrences(t.root, symbol)
	if err != nil {
		return nil, err
	}
	occurrences := make([]symclaim.Occurrence, 0, len(matches))
	for _, m := range matches {
		occurrences = append(occurrences, symclaim.Occurrence{Path: m.Path, Line: m.Line, Text: m.Text})
	}
	return occurrences, nil
}

// Read returns one file of the checkout, by the repo-relative path git grep
// reported. A path that climbs out of the checkout is refused rather than
// read: git does not report one, and a tree that hands one back is not the
// tree the reviewer was rooted in.
func (t reviewTree) Read(path string) (string, error) {
	clean := filepath.Clean(path)
	if filepath.IsAbs(clean) || clean == ".." || strings.HasPrefix(clean, ".."+string(filepath.Separator)) {
		return "", fmt.Errorf("path %q is outside the checkout", path)
	}
	data, err := os.ReadFile(filepath.Join(t.root, clean))
	if err != nil {
		return "", err
	}
	return string(data), nil
}
