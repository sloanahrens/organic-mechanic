package backend

import (
	"fmt"
	"os"
	"path/filepath"
)

// extractSingleJSONObject returns the one top-level JSON object in b,
// together with its byte offsets, when b is that object surrounded by
// prose.
//
// It exists because of om-was: deepseek-v4-pro answers a "JSON only"
// prompt with the requested document wearing a conversational wrapper —
// "Sure, here is my review:\n{...}", or the object followed by "Let me
// know if that helps" — and om reported the whole thing as a malformed
// verdict. The wrapper is prose around the document, not a different
// document, so it can be unwrapped. What cannot be unwrapped is output
// with no document in it, or with more than one: in both cases om has no
// basis for choosing a verdict, and picking one would be inventing the
// answer the backend failed to give.
//
// The scan is deliberately narrow, and it reads braces only. Outside
// string literals — including their escapes, so braces inside a JSON
// string are content rather than structure — every brace must balance, a
// closing brace with nothing open rejects the output outright, and exactly
// one {...} region may open at the outermost level. Zero regions — the
// output never got to a verdict — and more than one — the output is not a
// single document, and om has no basis for preferring one — both return
// ok=false, leaving the caller to report the output as malformed.
//
// Brackets carry no structure here. They are characters around the object
// like any other, which is the point: prose reading "checked lines [1-5"
// must not stop the verdict that follows it from being read, and a backend
// that wraps its one document in [...] is answered the same way. What a
// bracket cannot do is hide a second document — every complete object
// counts toward the total wherever it sits — so an output holding two
// verdicts stays malformed even when one of them is array-wrapped.
func extractSingleJSONObject(b []byte) ([]byte, [2]int, bool) {
	var (
		depth         int
		inString, esc bool
		start         = -1
		found         int
		first, last   int
	)
	for i := 0; i < len(b); i++ {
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
			if depth == 0 {
				start = i
			}
			depth++
		case '}':
			if depth == 0 {
				return nil, [2]int{}, false
			}
			depth--
			if depth == 0 {
				// The region that opened at start has closed. Recording
				// the span unconditionally is what keeps a region whose
				// braces closed around other output from being mistaken
				// for one that never opened: the count is the decision,
				// and "start" is only ever read on a return to depth 0.
				found++
				first, last = start, i+1
			}
		}
	}
	if inString || depth != 0 || found != 1 {
		return nil, [2]int{}, false
	}
	return b[first:last], [2]int{first, last}, true
}

// rawStdoutFile is a fixed name on purpose. The operator reads this file
// after a review that needed extraction, so a path they can predict is the
// point of writing it at all. Concurrent reviews overwrite each other's
// copy; each still prints its own warning, so a clobbered file is
// discoverable rather than silent.
const rawStdoutFile = "raw-stdout.txt"

// rawStdoutDir is where warnExtractedVerdict writes rawStdoutFile. It is a
// var so tests can aim it at t.TempDir() instead of the system temp
// directory they run beside.
var rawStdoutDir = os.TempDir()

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
// document that also had prose around it; the shapes om-was saw were prose
// around a bare object, where the file is the backend's stdout untouched.
// The file is named raw-stdout.txt because that is the artifact the
// operator looks for, not because every byte is guaranteed to be the
// backend's own.
func warnExtractedVerdict(raw []byte, offsets [2]int) {
	fmt.Fprintf(os.Stderr, "om: extracted verdict object at bytes [%d,%d) from prose output\n", offsets[0], offsets[1])
	path := filepath.Join(rawStdoutDir, rawStdoutFile)
	if err := saveRawStdout(raw); err != nil {
		// The verdict is good; a diagnostic that could not be written
		// must not turn an accepted review into an execution error. It
		// must not pass unmentioned either — the file is the only record
		// of what the backend actually said.
		fmt.Fprintf(os.Stderr, "om: saving backend output to %s: %v\n", path, err)
		return
	}
	fmt.Fprintf(os.Stderr, "om: backend output saved to %s\n", path)
}

// saveRawStdout writes the backend's output under rawStdoutDir, confined
// to that directory the way om confines the reads it makes on a repo's
// behalf (os.OpenInRoot, see internal/config). A fixed name in a shared
// temp directory is a path anyone on the machine can create as a symlink
// to something of the operator's, and an accepted review must not be what
// overwrites what that symlink points at.
func saveRawStdout(raw []byte) error {
	root, err := os.OpenRoot(rawStdoutDir)
	if err != nil {
		return err
	}
	defer root.Close()
	f, err := root.OpenFile(rawStdoutFile, os.O_WRONLY|os.O_CREATE|os.O_TRUNC, 0o600)
	if err != nil {
		return err
	}
	if _, err := f.Write(raw); err != nil {
		f.Close()
		return err
	}
	return f.Close()
}
