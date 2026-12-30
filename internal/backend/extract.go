package backend

import (
	"bytes"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
)

// extractSingleJSONObject returns the one top-level JSON object in b, with its
// byte offsets, when b is that object surrounded by prose. The prose is a
// wrapper, not a different document, so it is unwrapped. Output with no
// document, or with more than one, is not: choosing one would invent the answer.
//
// Quotes are read only inside a {...} region; outside one, every byte is prose,
// so an unbalanced quote in the prose cannot change the document's reading. A
// region that never closes is a cut document, and a closing brace with nothing
// open rejects the output.
//
// Several regions are a document only when exactly one is valid JSON and none
// could be a verdict (see mayBeVerdict). Two valid objects are two documents
// and om has no basis for preferring one; a valid object beside a possible
// verdict is refused too, because the real answer may be the one that does
// not parse. Brackets carry no structure so that an unbalanced one in prose,
// such as "checked lines [1-5", cannot stop the verdict after it from being
// read. A bracket wrapper is read through, but a region inside brackets
// still counts.
func extractSingleJSONObject(b []byte) ([]byte, [2]int, bool) {
	var regions [][2]int
	for i := 0; i < len(b); {
		switch b[i] {
		case '}':
			return nil, [2]int{}, false
		case '{':
			end, ok := objectEnd(b, i)
			if !ok {
				return nil, [2]int{}, false
			}
			regions = append(regions, [2]int{i, end})
			i = end
		default:
			i++
		}
	}
	switch len(regions) {
	case 0:
		return nil, [2]int{}, false
	case 1:
		return b[regions[0][0]:regions[0][1]], regions[0], true
	}
	var (
		valid    int
		chosen   [2]int
		possible bool
	)
	for _, r := range regions {
		span := b[r[0]:r[1]]
		if json.Valid(span) {
			valid++
			chosen = r
		} else if mayBeVerdict(span) {
			possible = true
		}
	}
	if valid != 1 || possible {
		return nil, [2]int{}, false
	}
	return b[chosen[0]:chosen[1]], chosen, true
}

// mayBeVerdict reports whether a region that does not parse as JSON could
// still be the verdict. The slips the backends make are the ones
// repairVerdict undoes, so the region is run through the same punctuation
// scans and counts when that makes it valid JSON. A region that names the
// verdict key counts as well, because that key is what makes an object a
// verdict at all.
func mayBeVerdict(span []byte) bool {
	if bytes.Contains(span, []byte(`"verdict"`)) {
		return true
	}
	escaped, _ := repairInnerQuotes(string(span))
	noTrailingCommas, _ := repairTrailingCommas(escaped)
	repaired, _ := repairSeparators(noTrailingCommas)
	return json.Valid([]byte(repaired))
}

// objectEnd returns the index just past the brace that closes the region
// opened at b[start], reading string literals inside it so a brace in a
// string does not count. It reports false when the region never closes.
func objectEnd(b []byte, start int) (int, bool) {
	var (
		depth         int
		inString, esc bool
	)
	for i := start; i < len(b); i++ {
		c := b[i]
		if inString {
			switch {
			case esc:
				esc = false
			case c == '\\':
				esc = true
			case c == '"':
				inString = false
			}
			continue
		}
		switch c {
		case '"':
			inString = true
		case '{':
			depth++
		case '}':
			depth--
			if depth == 0 {
				return i + 1, true
			}
		}
	}
	return 0, false
}

// rawStdoutFile is a fixed name on purpose. The operator reads this file
// after a review that needed extraction, so a path they can predict is the
// point of writing it at all. Concurrent reviews overwrite each other's
// copy; each still prints its own warning, so a clobbered file is
// discoverable rather than silent.
const rawStdoutFile = "raw-stdout.txt"

// rawReaskFile holds the answer to the one re-ask Run makes when the first
// answer yielded no verdict. It is a name of its own rather than a
// second write under rawStdoutFile: the error the run returns describes the
// first answer and names its bytes and length, and a re-ask that also failed
// would overwrite exactly the file that message points at. Two names keep
// both answers readable side by side, which is what the operator needs when
// the log shows the same review failing twice in a row.
const rawReaskFile = "raw-reask.txt"

// rawStdoutPath is the one place the saved artifact's location is spelled
// out, so the file a caller writes and the path it names in its diagnostics
// cannot drift apart. dir is where that run's artifacts go — os.TempDir() for
// a review, a test's own directory under test — and it travels as an argument
// rather than a package variable so two runs in one process cannot be
// writing to each other's directory.
func rawStdoutPath(dir, file string) string {
	return filepath.Join(dir, file)
}

// warnExtractedVerdict reports an extracted verdict on stderr and leaves
// the backend's output behind for the operator. The run succeeds, so
// without both the tolerance would be invisible: a backend that wraps its
// verdict in prose is answering a question om did not ask, and the
// operator has to be able to see that it is happening.
//
// raw is the output as Run parsed it — after unfencing — and offsets index
// that same buffer, so the invariant worth keeping is that slicing the
// saved file at the printed offsets gives the operator the object om
// accepted. Unfencing differs from stdout only when the backend fenced a
// document that also had prose around it; the shapes seen were prose
// around a bare object, where the file is the backend's stdout untouched.
// The file is named raw-stdout.txt because that is the artifact the
// operator looks for, not because every byte is guaranteed to be the
// backend's own. dir is where it goes: see Options.RawDir.
func warnExtractedVerdict(dir string, raw []byte, offsets [2]int, file string) {
	fmt.Fprintf(os.Stderr, "om: extracted verdict object at bytes [%d,%d) from prose output\n", offsets[0], offsets[1])
	path := rawStdoutPath(dir, file)
	if err := saveRawStdout(dir, file, raw); err != nil {
		// The verdict is good; a diagnostic that could not be written
		// must not turn an accepted review into an execution error. It
		// must not pass unmentioned either — the file is the only record
		// of what the backend actually said.
		fmt.Fprintf(os.Stderr, "om: saving backend output to %s: %v\n", path, err)
		return
	}
	fmt.Fprintf(os.Stderr, "om: backend output saved to %s\n", path)
}

// saveRawStdout writes the backend's output under dir, confined to that
// directory the way om confines the reads it makes on a repo's behalf
// (os.OpenInRoot, see internal/config). A fixed name in a shared temp
// directory is a path anyone on the machine can create as a symlink to
// something of the operator's, and an accepted review must not be what
// overwrites what that symlink points at.
func saveRawStdout(dir, file string, raw []byte) error {
	root, err := os.OpenRoot(dir)
	if err != nil {
		return err
	}
	defer root.Close()
	f, err := root.OpenFile(file, os.O_WRONLY|os.O_CREATE|os.O_TRUNC, 0o600)
	if err != nil {
		return err
	}
	if _, err := f.Write(raw); err != nil {
		f.Close()
		return err
	}
	return f.Close()
}

// saveUnparseableOutput leaves the backend's output behind on a run whose
// verdict was rejected, and returns a phrase naming where it went and how many
// bytes it is, for the caller's error. It also holds a re-ask's answer that was
// refused (see sameWords).
//
// A parse failure is where the bytes matter most: warnExtractedVerdict saves them
// only for a verdict read out of prose, so a single object broken partway would
// otherwise leave nothing to check a cause against. The phrase does not depend on
// the write succeeding; a failed write is one stderr line beside the error.
// Folding a failed write into the caller's error would report the wrong
// problem.
func saveUnparseableOutput(dir, file string, raw []byte) string {
	path := rawStdoutPath(dir, file)
	if err := saveRawStdout(dir, file, raw); err != nil {
		fmt.Fprintf(os.Stderr, "om: saving backend output to %s: %v\n", path, err)
	} else {
		fmt.Fprintf(os.Stderr, "om: backend output saved to %s (%d bytes)\n", path, len(raw))
	}
	return fmt.Sprintf("%d bytes at %s", len(raw), path)
}
