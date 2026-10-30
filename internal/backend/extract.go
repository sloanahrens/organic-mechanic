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

// rawReaskFile holds the answer to the one re-ask Run makes when the first
// answer yielded no verdict (om-90a). It is a name of its own rather than a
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
// document that also had prose around it; the shapes om-was saw were prose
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
// verdict was rejected — it did not parse, or it was the re-ask's answer and
// not the reviewer's (see sameWords) — and returns a phrase naming where it
// went and how many bytes it is for the caller to carry in the error it was
// already returning.
//
// A parse failure is where the output matters most, and it used to be the
// one place it was thrown away: warnExtractedVerdict saves the bytes only
// when om reads a verdict out of prose. On 2026-10-03 om failed twice in
// the gastown landing worker with "verdict: parse: invalid character }
// looking for beginning of object key string", both times with the whole
// output a single JSON object that broke syntax partway. All the operator
// had was that sentence, and the cause — a trailing comma is a guess read
// off the error text — could not be confirmed against the bytes, which is
// exactly what the file exists to settle. The cost is one write on a path
// that has already failed.
//
// raw is the output as Run parsed it — after unfencing — so the file holds
// the same buffer warnExtractedVerdict saves, not a second convention for
// the same name on disk. file names the artifact: the answer, or the re-ask
// for one when the answer yielded no verdict (om-90a).
//
// The phrase does not depend on whether the write succeeded. The caller's
// error describes what om received and what it made of it, and that is the
// same either way: a verdict that does not parse is an execution error
// whether or not the copy could be left on disk, and folding an I/O
// failure into it would report the wrong problem. The failed write is
// instead one stderr line beside the error, the same shape
// warnExtractedVerdict uses.
func saveUnparseableOutput(dir, file string, raw []byte) string {
	path := rawStdoutPath(dir, file)
	if err := saveRawStdout(dir, file, raw); err != nil {
		fmt.Fprintf(os.Stderr, "om: saving backend output to %s: %v\n", path, err)
	} else {
		fmt.Fprintf(os.Stderr, "om: backend output saved to %s (%d bytes)\n", path, len(raw))
	}
	return fmt.Sprintf("%d bytes at %s", len(raw), path)
}
