// Package backend runs the configured reviewer command: the assembled
// prompt goes to its stdin, and its stdout must be a single JSON verdict
// document. Any deviation — failed exec, nonzero exit, output that does not
// parse or validate — is an execution error; a verdict is never invented on
// the backend's behalf. Five deviations from the letter of that contract are
// read past, and each is announced rather than accommodated silently. Prose
// around the document is unwrapped — om-5rh (a fence) and om-was (chat around
// the object) both showed the backends producing it; see
// extractSingleJSONObject for exactly how far that tolerance reaches, and
// warnExtractedVerdict for why it is announced. A document that is the right
// one but not JSON as written is repaired once, on the same terms; see
// repairInnerQuotes, repairTrailingCommas, repairSeparators and
// warnRepairedVerdict. A finding's
// "line" is read rather than enforced when the reviewer writes a location
// there that is not an integer; see verdict.readLine and warnRepairedLines.
// And a rework round whose verdict carries no prior_findings member, or
// leaves an id out, is filled from the ids the caller gave; see
// verdict.ParseWithPriorFindings and warnAcceptedVerdict. When an answer
// yields no verdict at all, the backend is asked once more for the verdict
// alone — a short second request carrying the text om could not read — so a
// bad shape costs one short exchange instead of a whole second review; see
// reaskPrompt and warnReaskedVerdict. That second request is only for an
// answer that holds exactly one document, all there, written with the
// punctuation wrong: an answer that stopped before its document closed, and
// one holding no single document for om to correct, are not re-asked, and a
// corrected answer is taken only when it carries the first document's words
// and findings; see reaskCandidate, sameWords and sameFindingsShape. An
// accepted answer omitting prior_findings is re-asked once; see priorReask.
// saveUnparseableOutput documents the bytes a rejection leaves behind.
//
// The command is executed directly (argv, no shell), so backend identity
// is pure configuration, with the two exceptions Run enforces against the
// argv's own silence: a claude-CLI argv carrying no tool allowlist is
// refused rather than spawned (om-4ne), and a run naming no working
// directory is refused rather than inheriting om's own cwd (om-bw2) —
// neither property is expressible in the argv, and both are unsafe to
// leave to whatever the caller's environment happens to hold.
package backend

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"slices"
	"strings"
	"time"
	"unicode"

	"github.com/sloanahrens/organic-mechanic/internal/config"
	"github.com/sloanahrens/organic-mechanic/internal/verdict"
)

// cmuxHooksDisabledEnv and cmuxShimMarker guard every backend spawn against
// the cmux claude shim: when it sits first on PATH, it merges its own
// settings into every child claude process and injects a synchronous
// PermissionRequest hook — a round trip to a cmux UI a headless child can
// never reach — that blocks any invocation outside bypassPermissions for
// up to the hook's own timeout (om-xij). Setting the env var makes the
// wrapper exec the real binary with no hooks; stripping any PATH entry
// naming the shim directory removes it from resolution entirely. Both
// apply unconditionally, regardless of which backend command is
// configured, since a plain "claude" in argv resolves via PATH.
const (
	cmuxHooksDisabledEnv = "CMUX_CLAUDE_HOOKS_DISABLED"
	cmuxShimMarker       = "cmux-cli-shims"
)

// Options carries what Run cannot take from its positional arguments.
type Options struct {
	// RawDir is where this run's backend-output artifacts are written:
	// rawStdoutFile for an answer, rawReaskFile for the re-ask. Empty means
	// os.TempDir(), the shared directory an operator looks in by hand. It is
	// an argument rather than a package variable so that a caller — a test
	// above all — pins where a run writes without mutating process-wide
	// state a concurrent run would share.
	RawDir string
}

// rawDir is where this run's artifacts go; see Options.RawDir.
func (o Options) rawDir() string {
	if o.RawDir == "" {
		return os.TempDir()
	}
	return o.RawDir
}

// Run executes the backend argv in dir, writes prompt to its stdin, and
// parses its stdout as a verdict document. When priorFindingIDs is
// non-empty (the caller supplied --prior-findings with at least one
// entry), a classification the response does carry is read against those
// ids; one that puts an id in two buckets is malformed output. An id it
// leaves out is filled unresolved and reported on stderr (om-1iqn), and a
// response that carries no prior_findings at all is re-asked once for the
// classification (see priorReask), else filled the same way (om-sv4), so a
// reviewer's omission costs a warning, not the verdict; see
// verdict.ParseWithPriorFindings. An empty priorFindingIDs behaves like
// Parse: nothing was asked, so nothing is required.
//
// An answer that holds exactly one document and could not be read as JSON
// because its punctuation is wrong earns one short second request for the
// verdict alone; see reaskPrompt. A classification re-ask (priorReask) runs
// only after the first answer was read, so neither follows the other and a run
// spawns the backend at most twice.
// Callers that bill or count invocations see that second spawn only on a run
// that would otherwise have failed, and never see the review prompt sent
// again (the classification re-ask does carry it). Two shapes are not re-asked: the request carries no
// diff and could only be answered from nothing: an answer that stopped
// before its document closed, and an answer with no single document in it
// (prose only, or two documents); see reaskCandidate.
//
// The re-ask has four outcomes and only one of them is a verdict. A
// corrected answer that reads and carries the first document's words and
// findings is the run's result (see correctedAnswerDiverges: an answer with
// words or findings of its own is a different verdict, whatever score it puts
// on them). An answer that reads no better, an answer that reads but
// diverges, and a re-ask the OS refuses to spawn are not retried either: each
// ends the run with the first answer's error, which names the bytes om could
// not read, and which of the three happened is one stderr line beside that
// error.
//
// opts pins where this run's backend-output artifacts go; see Options.RawDir.
//
// dir is the checkout under review, and the backend process is rooted
// there. That argument is load-bearing for any reviewer that reads files:
// the claude CLI's Read/Grep/Glob resolve a repo-relative path against the
// process's cwd, so a reviewer left in om's own cwd reads a different tree
// and reports what it cannot find there as absent — the confident false
// "not a method of this type, absent from the entire repo" findings om-bw2
// was filed for, produced by a review whose diff (fetched with git -C) was
// correct down to the line number. Nothing about the argv can express this:
// the spawn's cwd is inherited from om unless it is set here. An empty dir
// is refused rather than treated as "inherit" for the same reason
// ClaudeBackendUnconfined is refused below — inheriting om's cwd is the
// defect, not a default, and a caller that forgets the argument should
// learn it from an error rather than from a review of the wrong repo.
func Run(ctx context.Context, argv []string, dir string, prompt string, priorFindingIDs []string, opts Options) (*verdict.Result, error) {
	rawDir := opts.rawDir()
	if len(argv) == 0 || argv[0] == "" {
		return nil, errors.New("backend: command must name a program")
	}
	if dir == "" {
		return nil, errors.New("backend: working directory must name the checkout under review: a reviewer rooted in om's own cwd reads the wrong tree and reports its own blind spots as findings (om-bw2)")
	}
	// A claude-CLI backend with no tool allowlist reviews the untrusted
	// checkout with whatever tools its CLI grants by default — the state
	// om-4ne found in the wild, where a wrapper backend ran Bash and wrote
	// to /tmp during a review. config.Load hardens that away, so reaching
	// this line with it still true means the argv came from somewhere
	// other than the configured path; refuse rather than review with an
	// unrestricted agent, the same fail-closed posture as the cmux guard
	// below.
	if config.ClaudeBackendUnconfined(argv) {
		return nil, fmt.Errorf(
			"backend: %s: refusing to run without --tools: a claude backend carrying no tool allowlist gets its CLI's default tool set over the untrusted checkout (om-4ne)",
			argv[0])
	}
	stdout, err := runBackend(ctx, argv, dir, prompt)
	if err != nil {
		return nil, err
	}
	out := unfence(stdout)
	res, err := readVerdict(argv[0], out, rawDir, rawStdoutFile, priorFindingIDs)
	if err == nil {
		return priorReask(ctx, argv, dir, prompt, out, res, priorFindingIDs), nil
	}
	// The answer yielded no verdict. One shape of that is worth a second
	// request rather than a second review: an answer om could not read as
	// JSON at all, whose text is nonetheless complete. The verdict's content
	// is already in those bytes — what is wrong with them is punctuation —
	// so asking the backend to write the same document again, correctly,
	// costs one short exchange instead of the landing worker's full re-roll,
	// whose independent re-reading can replace the verdict the reviewer gave
	// (om-90a). Anything else — a document that parsed and broke the schema,
	// or an answer that stopped before its object closed — is reported as it
	// always was; see reaskCandidate.
	candidate, reask := reaskCandidate(err, out)
	if !reask {
		return nil, err
	}
	second, rerr := runBackend(ctx, argv, dir, reaskPrompt(out))
	if rerr != nil {
		// The re-ask failing is not a second failure to report as the run's
		// outcome: the run's outcome is the verdict om could not read, whose
		// error already names the bytes it left behind. The re-ask's own
		// failure is one stderr line beside it.
		fmt.Fprintf(os.Stderr, "om: re-ask for the verdict: %v\n", rerr)
		return nil, err
	}
	correctedText := unfence(second)
	corrected, cerr := readVerdict(argv[0], correctedText, rawDir, rawReaskFile, priorFindingIDs)
	if cerr != nil {
		// One re-ask is the whole budget: a second answer that is no better
		// ends the run with the error the first one earned, and the corrected
		// answer's bytes are already saved and named beside it (om-90a).
		fmt.Fprintf(os.Stderr, "om: re-ask for the verdict: the corrected answer yielded no verdict either; the run reports the first answer's failure\n")
		return nil, err
	}
	// The corrected answer is compared against the document om could not read
	// — what the re-ask was asked to write again — and not against the whole
	// first answer. A first answer wearing prose around its document would
	// otherwise never match: the re-ask prompt asks for the bare document, the
	// answer obliges, and the words of the prose itself would refuse it. That
	// is a spawn spent with no chance of recovery, which is the defect class
	// this guard exists to close rather than to open. The
	// corrected answer's own wrapper is dropped the same way, for the backend
	// that keeps chatting around the document om's extraction already reads
	// everywhere else.
	if reason := correctedAnswerDiverges(candidate, correctedDocument(correctedText), corrected); reason != "" {
		// The corrected answer reads as a verdict, but it is not the
		// reviewer's. The re-ask hands the backend the text om could not read
		// and nothing of the diff, so an answer that differs is a verdict
		// written from nothing — a score, a finding, or a regrouping the
		// reviewer never gave. The run keeps the verdict om could not
		// read, and leaves the refused answer beside it for the operator.
		where := saveUnparseableOutput(rawDir, rawReaskFile, []byte(correctedText))
		fmt.Fprintf(os.Stderr, "om: re-ask for the verdict: %s (%s); the run reports the first answer's failure\n", reason, where)
		return nil, err
	}
	warnReaskedVerdict()
	return corrected, nil
}

// runBackend executes argv in dir with prompt on its stdin and returns its
// stdout. Run's two spawns — the request and the one re-ask — go through this
// one path, so the guards, the environment curation and the diagnostics that
// describe a failed spawn cannot drift apart between them.
func runBackend(ctx context.Context, argv []string, dir, prompt string) (string, error) {
	cmd := exec.CommandContext(ctx, argv[0], argv[1:]...)
	cmd.Dir = dir
	cmd.Stdin = strings.NewReader(prompt)
	cmd.Env = guardedEnv(os.Environ())
	var stdout, stderr strings.Builder
	cmd.Stdout = &stdout
	cmd.Stderr = &stderr

	start := time.Now()
	if err := cmd.Run(); err != nil {
		// Context death is the caller's signal (timeout/cancel), more
		// actionable than the SIGKILL exit it induces. The stderr tail
		// still rides along: a backend that was failing when the deadline
		// hit must not have its diagnostics masked as a bare timeout.
		if ctx.Err() != nil {
			// Zero bytes on both streams for the entire run is the
			// signature of a backend wedged before it ever reached the
			// model (e.g. blocked on a permission round-trip it cannot
			// complete headless) rather than one that is merely slow —
			// a slow model still typically leaves some stderr trail.
			// Distinguishing the two in the error message is what lets a
			// human reading gate logs tell "infra is stuck" apart from
			// "the model is taking a while" (om-xij).
			if stdout.Len() == 0 && stderr.Len() == 0 {
				return "", fmt.Errorf("backend: %s: produced no API traffic for %.0fs: %w", argv[0], time.Since(start).Seconds(), ctx.Err())
			}
			return "", fmt.Errorf("backend: %s: %w%s", argv[0], ctx.Err(), stderrTail(stderr.String()))
		}
		return "", fmt.Errorf("backend: %s: %w%s", argv[0], err, stderrTail(stderr.String()))
	}
	return stdout.String(), nil
}

// readVerdict reads one backend answer as a verdict, or reports why it could
// not.
//
// The ladder is the same for the request and for the re-ask, on purpose: a
// corrected answer is still a backend answer, and every tolerance om has for
// the first one it has for the second. Parse is tried first, so a backend
// that answers with bare JSON keeps its silent path. Prose is unwrapped next
// — om-was shows the backends wrapping the document, and the wrapper is not a
// different document. Then the punctuation repair, on the extracted object,
// because that is the text om could not read: extraction finds the one object
// whenever its braces balance, and neither a trailing comma nor a stray
// bracket unbalances braces. Each tolerance is announced as it is applied.
//
// name is the program, for the error a caller reads; file is the raw-stdout
// artifact this answer's bytes are saved under when it yields no verdict, so
// the request's bytes and the re-ask's never overwrite each other.
func readVerdict(name, out, rawDir, file string, priorFindingIDs []string) (*verdict.Result, error) {
	res, err := parseVerdict(out, priorFindingIDs)
	if err == nil {
		warnAcceptedVerdict(rawDir, res, []byte(out), false, file)
		return res, nil
	}
	// Parse rejected the output as written. Before reporting that, offer it
	// the one reading om-was shows the backends actually mean: the requested
	// document wrapped in prose. Extraction is attempted only here, on the
	// way to a failure, so a backend that answers with bare JSON keeps its
	// current path — and the one that does not is reported rather than
	// quietly accommodated.
	obj, offsets, ok := extractSingleJSONObject([]byte(out))
	if !ok {
		// No document in there, or more than one: the output as written is
		// all om has to report on — and, since it is also what om could not
		// read, all it leaves behind.
		where := saveUnparseableOutput(rawDir, file, []byte(out))
		return nil, fmt.Errorf("backend: %s: malformed output (%s): %w", name, where, err)
	}
	extracted, xerr := parseVerdict(string(obj), priorFindingIDs)
	if xerr == nil {
		warnExtractedVerdict(rawDir, []byte(out), offsets, file)
		warnAcceptedVerdict(rawDir, extracted, []byte(out), true, file)
		return extracted, nil
	}
	// The document is the right one but is not JSON as written. The slips om
	// has seen here are punctuation — a trailing comma, the 2026-10-03
	// gastown failures, then a stray bracket and a missing comma on
	// 2026-10-30 (om-90a) — so the object gets a single repair attempt before
	// the failure is final; see repairVerdict.
	if repaired, rep, ok := repairVerdict(string(obj), priorFindingIDs, xerr); ok {
		warnRepairedVerdict(rawDir, []byte(out), rep, file)
		warnAcceptedVerdict(rawDir, repaired, []byte(out), true, file)
		return repaired, nil
	}
	// There is exactly one object, and the object is what failed — a
	// narrower thing to report than the parse error from the outer output,
	// which for a prose wrapper is only ever "invalid character … looking for
	// beginning of value". That message was most of what om-was cost the
	// operator; say where om looked and what it found there instead. The
	// output is left on disk here too: an object that broke syntax partway is
	// precisely the shape the operator needs the bytes for.
	where := saveUnparseableOutput(rawDir, file, []byte(out))
	return nil, fmt.Errorf("backend: %s: malformed output (%s): object at bytes [%d,%d): %w", name, where, offsets[0], offsets[1], xerr)
}

// reaskPrompt is the short second request Run sends when the backend's answer
// did not parse as JSON. The backend is a fresh process with no memory of the
// request it answered, but it does not need one: the verdict is already in the
// text below, and the only thing asked for is that document written correctly.
// So the request carries the malformed text and the contract, and nothing of
// the diff, the rubric or the original prompt — which is what makes it cost a
// fraction of the review it stands in for.
func reaskPrompt(malformed string) string {
	return "Your previous reply could not be read as JSON:\n\n" +
		malformed + "\n\n" +
		"Reply with the corrected verdict document and nothing else: one JSON object, " +
		"no prose around it, no code fence, no comments, and no trailing commas.\n"
}

// unexpectedEOFMessage is encoding/json's message for an answer that ended
// before its JSON did. json.SyntaxError keeps its message unexported, so the
// text is what endedBeforeClosing has to compare; it has been stable in the
// standard library for the whole life of that type.
const unexpectedEOFMessage = "unexpected end of JSON input"

// reaskCandidate reports whether err is a failure the one re-ask can repair,
// and on what document: the text om parsed and could not read, which is what
// a corrected answer is compared against.
//
// Those are two separate guards, and either one alone is a hole. A document
// that stops before it closes is a *json.SyntaxError too, and re-asking for
// it is worse than failing: the request carries the cut-off text and nothing
// of the diff, so the backend would be asked to finish a verdict it never
// gave — and, before om-y85, its answer was accepted as long as it validated,
// so a truncated request_changes could come back an approve at any score. An
// answer holding no single document — prose only, or two documents — has
// nothing for om to correct, and the answer guard refuses whatever comes
// back, so spending a spawn to ask is a cost with no outcome.
//
// The returned document is the extracted object, not the answer around it:
// that is the text readVerdict reported the error for, and the text the
// re-ask is asked to write again. Comparing a corrected answer against the
// whole answer instead would refuse every prose-wrapped answer that came
// back as the bare document it was asked for. The one exception is a bare
// word that is the object's only fault, which is left out of the document
// the comparison reads; see withoutStrayWord.
//
// The truncation guard reads the text om parsed — the extracted object once
// extraction has succeeded — because that is the document the error
// describes; reading it against the whole answer, as one attempt did, lets an
// object cut off inside a longer answer look like a complete one.
func reaskCandidate(err error, answer string) (string, bool) {
	if !isJSONSyntaxError(err) {
		return "", false
	}
	obj, _, ok := extractSingleJSONObject([]byte(answer))
	if !ok {
		return "", false
	}
	// The offset in err belongs to whichever text readVerdict parsed; the cut
	// test reads the object, so the syntax error is taken from the object
	// itself and offset and text always describe the same bytes.
	var probe any
	perr := json.Unmarshal(obj, &probe)
	if perr == nil || endedBeforeClosing(perr, string(obj)) {
		return "", false
	}
	document := string(obj)
	if stripped, ok := withoutStrayWord(document); ok {
		document = stripped
	}
	return document, true
}

// withoutStrayWord returns text with one bare word taken out, when removing
// that word is all it takes for text to parse as JSON. A backend can write a
// bare word where a separator belongs — "invalid character 'c' after object
// key:value pair" (om-lltp) — and no repair can say what the word was: it may
// be the verdict itself, so the repair never drops it from the document om
// reads. It is left out only of the comparison a corrected answer has to pass,
// so the corrected answer must still carry every other word, the score and the
// findings of the first answer.
//
// A run of letters is a candidate only when it stands outside a string and
// removing it leaves valid JSON, which makes that word the text's one defect.
// Text with no such word, or with two, reports false. A number's exponent
// (1e5) is part of the number, not a word, but a letter run glued to a number
// (0.5c) is a word of its own.
func withoutStrayWord(text string) (string, bool) {
	var (
		found string
		n     int
	)
	for i := 0; i < len(text); {
		c := text[i]
		switch {
		case c == '"':
			i = stringEnd(text, i)
		case isASCIIDigit(c):
			i = numberEnd(text, i)
		case isASCIILetter(c):
			j := i
			for j < len(text) && isWordByte(text[j]) {
				j++
			}
			if cut := text[:i] + text[j:]; json.Valid([]byte(cut)) {
				found = cut
				n++
			}
			i = j
		default:
			i++
		}
	}
	if n != 1 {
		return "", false
	}
	return found, true
}

// numberEnd returns the index just past the JSON number that starts at i: its
// digits, an optional fraction and an optional exponent, read the way
// encoding/json reads them. A letter that follows is not part of the number.
func numberEnd(text string, i int) int {
	j := i
	for j < len(text) && isASCIIDigit(text[j]) {
		j++
	}
	if j+1 < len(text) && text[j] == '.' && isASCIIDigit(text[j+1]) {
		j++
		for j < len(text) && isASCIIDigit(text[j]) {
			j++
		}
	}
	if j < len(text) && (text[j] == 'e' || text[j] == 'E') {
		k := j + 1
		if k < len(text) && (text[k] == '+' || text[k] == '-') {
			k++
		}
		if k < len(text) && isASCIIDigit(text[k]) {
			for k < len(text) && isASCIIDigit(text[k]) {
				k++
			}
			j = k
		}
	}
	return j
}

func isASCIILetter(c byte) bool {
	return 'a' <= c && c <= 'z' || 'A' <= c && c <= 'Z'
}

func isASCIIDigit(c byte) bool {
	return '0' <= c && c <= '9'
}

func isWordByte(c byte) bool {
	return c == '_' || isASCIILetter(c) || isASCIIDigit(c)
}

// endedBeforeClosing reports whether err describes a document that stopped
// before it closed. encoding/json's "unexpected end of JSON input" is that
// fact said outright. Any other syntax error is at the byte json choked on,
// and it names a cut only when that byte is the last one and the text still
// has something open at the end — a findings array that closed with the
// object's brace, a string that never closed.
//
// The offset alone is not the fact. A stray byte after a complete document
// ("{}x") reports the last offset too, and a stray opening bracket keeps the
// tail of the text open however complete the document inside it is
// (`{[ "score":…}`) — calling either a cut would refuse the re-ask that a
// complete, mispunctuated answer earns. Both have to hold: the error is at
// the end, and what it left open is still open.
func endedBeforeClosing(err error, text string) bool {
	var syntax *json.SyntaxError
	if !errors.As(err, &syntax) {
		return false
	}
	if syntax.Error() == unexpectedEOFMessage {
		return true
	}
	return syntax.Offset >= int64(len(text)) && openAtEnd(text)
}

// openAtEnd reports whether a JSON text ends with a brace or a bracket still
// open, or inside a string literal. Braces and brackets are counted
// separately: a findings array closed with the object's brace (`{…[{…}}`)
// balances the two against each other and is still a cut, so one shared
// depth would read it as closed.
func openAtEnd(s string) bool {
	var (
		braces, brackets int
		inString         bool
	)
	for i := 0; i < len(s); i++ {
		c := s[i]
		if inString {
			switch c {
			case '\\':
				i++
			case '"':
				inString = false
			}
			continue
		}
		switch c {
		case '"':
			inString = true
		case '{':
			braces++
		case '}':
			braces--
		case '[':
			brackets++
		case ']':
			brackets--
		}
	}
	return inString || braces > 0 || brackets > 0
}

// correctedDocument returns the document om read out of a corrected answer:
// the one JSON object inside a wrapper when the backend kept talking around
// it, and the answer as written otherwise. A wrapper is not part of the
// verdict — om's extraction tolerance reads past prose on every path (om-was)
// — so it has no place in the comparison that decides whether the corrected
// answer is the reviewer's document.
func correctedDocument(correctedText string) string {
	if obj, _, ok := extractSingleJSONObject([]byte(correctedText)); ok {
		return string(obj)
	}
	return correctedText
}

// correctedAnswerDiverges returns "" when the corrected answer is the
// document the first answer held, and otherwise a short reason for refusing
// it. Both checks are needed: the words alone let punctuation move a finding
// from one entry of the array to another, and the shape alone would accept a
// document whose severities were regrouped as long as the whole verdict has
// the same number of findings.
func correctedAnswerDiverges(candidate, correctedText string, corrected *verdict.Result) string {
	if !sameWords(candidate, correctedText) {
		return "the corrected answer does not carry the first answer's words"
	}
	if !sameFindingsShape(candidate, corrected) {
		return "the corrected answer does not carry the first answer's findings"
	}
	return ""
}

// sameWords reports whether two backend answers carry the same words: the
// text each has left once whitespace and the JSON punctuation around them is
// removed. It is how Run decides that a corrected answer is the first
// answer's document and not a different one.
func sameWords(a, b string) bool {
	return stripWords(a) == stripWords(b)
}

// stripWords removes whitespace and the characters that make a JSON document
// a document — its quotes, braces, brackets, commas and colons — so that two
// answers written with different punctuation compare by the words in them.
// An escaped quote (backslash-quote) goes whole, as the bare quote it stands
// for does, so a re-ask that only escapes the quotes the first answer left
// bare compares equal. A doubled backslash is read as a pair and kept, so the
// backslash after it still pairs with what follows it. Digits and everything
// inside string values stay, which is what makes a changed score or an added
// finding a difference of words rather than a difference of punctuation.
func stripWords(s string) string {
	var b strings.Builder
	rs := []rune(s)
	for i := 0; i < len(rs); i++ {
		r := rs[i]
		if r == '\\' && i+1 < len(rs) {
			switch rs[i+1] {
			case '"':
				i++
				continue
			case '\\':
				b.WriteRune(r)
				b.WriteRune(r)
				i++
				continue
			}
		}
		if unicode.IsSpace(r) {
			continue
		}
		switch r {
		case ',', ':', '{', '}', '[', ']', '"':
			continue
		}
		b.WriteRune(r)
	}
	return b.String()
}

// sameFindingsShape reports whether corrected carries the first document's
// findings structure: the same number of entries in the top-level findings
// array, with the same severity in each position.
//
// sameWords alone is not enough. It compares what is left once punctuation is
// stripped, so a document that merges two finding objects into one — the
// closing brace of the first moved after the second's members — carries the
// first answer's words exactly and is a different review, one om would be
// accepting as the reviewer's. The shape is read lexically:
// first is a document that did not parse, so its findings cannot come from a
// decoder. When the array cannot be followed to its closing bracket the
// shape is read loosely instead (looseSeverities), so the comparison is never
// skipped.
func sameFindingsShape(first string, corrected *verdict.Result) bool {
	severities, ok := findingSeverities(first)
	if !ok {
		// The array cannot be followed (a stray bracket, a regrouped entry):
		// fall back to every severity the first document names, in order, so
		// a corrected answer still cannot add, drop or reorder a finding. An
		// unreadable shape never passes by default.
		severities = looseSeverities(first)
	}
	if len(severities) != len(corrected.Findings) {
		return false
	}
	for i, sev := range severities {
		if sev != corrected.Findings[i].Severity {
			return false
		}
	}
	return true
}

// looseSeverities returns, in order, the value of every "severity" key the
// document names, wherever it sits. It is the shape of a document whose
// findings array cannot be followed: string-aware, so a severity word inside a
// finding's detail is content and not a key.
func looseSeverities(doc string) []verdict.Severity {
	var out []verdict.Severity
	for i := 0; i < len(doc); i++ {
		if doc[i] != '"' {
			continue
		}
		end := endOfJSONString(doc, i)
		if end < 0 {
			break
		}
		if doc[i+1:end] == "severity" {
			j := nextNonSpace(doc, end+1)
			if j < len(doc) && doc[j] == ':' {
				j = nextNonSpace(doc, j+1)
				if j < len(doc) && doc[j] == '"' {
					if stop := endOfJSONString(doc, j); stop > j {
						out = append(out, verdict.Severity(doc[j+1:stop]))
						end = stop
					}
				}
			}
		}
		i = end
	}
	return out
}

// findingSeverities returns the severity of each entry in doc's top-level
// findings array, in document order, and whether that array was found and
// followed to its closing bracket. The scan is string-aware, so a brace,
// bracket or the word severity inside a finding's detail is content and not
// structure, and it records one severity per object entry, in order. An entry
// that opens as a container and does not close as an object makes the shape
// unreadable rather than empty — it is not a findings array om can compare.
func findingSeverities(doc string) ([]verdict.Severity, bool) {
	i, ok := findingsArray(doc)
	if !ok {
		return nil, false
	}
	var (
		severities []verdict.Severity
		depth      int
		start      = -1
	)
	for ; i < len(doc); i++ {
		switch doc[i] {
		case '"':
			end := endOfJSONString(doc, i)
			if end < 0 {
				return nil, false
			}
			i = end
		case '{', '[':
			if depth == 0 {
				start = i
			}
			depth++
		case '}', ']':
			if depth == 0 {
				if doc[i] == ']' {
					return severities, true
				}
				return nil, false
			}
			depth--
			if depth == 0 {
				if doc[i] != '}' || start < 0 || doc[start] != '{' {
					return nil, false
				}
				severities = append(severities, objectSeverity(doc[start:i+1]))
				start = -1
			}
		}
	}
	return nil, false
}

// findingsArray returns the index just past the '[' of doc's top-level
// findings array. depth 1 is inside the verdict object, which is where the
// key lives; the first array-valued key spelled "findings" there is the one
// the verdict's findings are in.
func findingsArray(doc string) (int, bool) {
	depth := 0
	for i := 0; i < len(doc); i++ {
		switch doc[i] {
		case '"':
			end := endOfJSONString(doc, i)
			if end < 0 {
				return 0, false
			}
			if depth == 1 && doc[i+1:end] == "findings" {
				j := nextNonSpace(doc, end+1)
				if j < len(doc) && doc[j] == ':' {
					j = nextNonSpace(doc, j+1)
					if j < len(doc) && doc[j] == '[' {
						return j + 1, true
					}
				}
			}
			i = end
		case '{', '[':
			depth++
		case '}', ']':
			depth--
		}
	}
	return 0, false
}

// objectSeverity returns the value of obj's own "severity" member, or "" when
// it has none om can read — a finding written without a severity is not a
// severity sequence either document can match.
func objectSeverity(obj string) verdict.Severity {
	depth := 0
	for i := 0; i < len(obj); i++ {
		switch obj[i] {
		case '"':
			end := endOfJSONString(obj, i)
			if end < 0 {
				return ""
			}
			if depth == 1 && obj[i+1:end] == "severity" {
				j := nextNonSpace(obj, end+1)
				if j < len(obj) && obj[j] == ':' {
					j = nextNonSpace(obj, j+1)
					if j < len(obj) && obj[j] == '"' {
						if stop := endOfJSONString(obj, j); stop > j {
							return verdict.Severity(obj[j+1 : stop])
						}
					}
				}
			}
			i = end
		case '{', '[':
			depth++
		case '}', ']':
			depth--
		}
	}
	return ""
}

// endOfJSONString returns the index of the quote that closes the string
// literal starting at s[i], or -1 when the string is never closed. A
// backslash escapes the byte after it, so a quote written as \" is content.
func endOfJSONString(s string, i int) int {
	for j := i + 1; j < len(s); j++ {
		switch s[j] {
		case '\\':
			j++
		case '"':
			return j
		}
	}
	return -1
}

// warnReaskedVerdict reports on stderr that the verdict om is returning came
// from the re-ask rather than from the backend's first answer. The run
// succeeds, so without this the extra exchange would be invisible — and it is
// something the operator has to be able to see, because it is the only record
// that this backend failed to write readable JSON once (om-90a). By the time
// this runs the first answer's bytes have been saved and named under
// rawStdoutFile by the error path that led here, and the corrected answer's
// are under rawReaskFile whenever its own path had to save them — the same
// artifacts, and the same announcements, as any other accepted answer.
func warnReaskedVerdict() {
	fmt.Fprintf(os.Stderr, "om: verdict: the first answer yielded no verdict; re-asked the backend once and read the verdict from the corrected answer\n")
}

// warnAcceptedVerdict reports the diagnostics Parse recorded on a verdict om
// accepted anyway — the "line" values it read past and the prior-finding ids
// the reviewer cited without being given them, and the prior-finding members
// the reviewer wrote, which om ignored. The verdict stands, so each path that
// returns one runs this once; the prior-finding values also reach the verdict
// document. saved means an earlier announcement on this path already wrote the
// backend's output under the shared name; see warnRepairedLines. file is that
// name.
func warnAcceptedVerdict(rawDir string, res *verdict.Result, raw []byte, saved bool, file string) {
	warnRepairedLines(rawDir, res, raw, saved, file)
	if len(res.ReviewerSupplied) > 0 {
		fmt.Fprintf(os.Stderr, "om: verdict: the reviewer wrote om's own member(s) %s; ignored\n", strings.Join(res.ReviewerSupplied, ", "))
	}
	if res.PriorFindingsOmitted {
		fmt.Fprintf(os.Stderr, "om: verdict: prior_findings: no classification in the response; %d given id(s) recorded as unresolved\n", len(res.PriorFindings.Unresolved))
	}
	if len(res.PriorFindingsFilled) > 0 {
		fmt.Fprintf(os.Stderr, "om: verdict: prior_findings: %d given id(s) not classified; recorded as unresolved: %s\n", len(res.PriorFindingsFilled), strings.Join(res.PriorFindingsFilled, ", "))
	}
	for _, id := range res.UnknownPriorRefs {
		fmt.Fprintf(os.Stderr, "om: verdict: prior_findings: id %q is not among the prior findings given; recorded as an unknown reference\n", id)
	}
}

// parseVerdict reads out under whichever contract the caller asked for:
// with prior finding ids the response must also classify them, without
// them Parse is the whole contract.
func parseVerdict(out string, priorFindingIDs []string) (*verdict.Result, error) {
	if len(priorFindingIDs) > 0 {
		return verdict.ParseWithPriorFindings([]byte(out), priorFindingIDs)
	}
	return verdict.Parse([]byte(out))
}

// anthropicEnvPrefix names the family guardedEnv refuses to forward wholesale.
// Every ANTHROPIC_* variable selects where the reviewer connects or which
// model answers — the endpoint, the credential, the model, and the per-tier
// aliases that rewrite one model name into another.
//
// This is a prefix rule rather than a list on purpose. Enumerating the names
// cost two outages on 2026-09-22: the first pass withheld CLAUDE_CONFIG_DIR
// and still forwarded the credentials; the second withheld those and still
// forwarded ANTHROPIC_DEFAULT_OPUS_MODEL, so a deepseek-flash agent's alias
// rewrote "opus" to "deepseek-flash[1m]" and the reviewer asked Anthropic for
// a DeepSeek model. Both failed only for the agents carrying those variables,
// never for an operator testing the change by hand. A list cannot cover a
// name that does not exist yet; the prefix can.
//
// Withheld alongside it, by name because CLAUDE_* is not uniformly about the
// API connection: CLAUDE_CONFIG_DIR and CLAUDE_CODE_OAUTH_TOKEN (which
// identity the CLI authenticates as) and CLAUDE_CODE_SUBAGENT_MODEL (which
// model its subagents use). Session plumbing such as CLAUDE_CODE_ENTRYPOINT
// is left alone.
//
// The reviewer therefore runs as the machine's default identity for every
// caller. A deployment that credentials the reviewer through the environment
// — a container or CI runner with no keychain login — declares it in the
// backend argv instead, where it belongs to the reviewer rather than to
// whoever invoked om:
//
//	"backend": ["env", "ANTHROPIC_API_KEY=...", "claude", "-p", ...]
//
// runReview warns when a withheld variable was actually set, so the discard
// is never silent.
const anthropicEnvPrefix = "ANTHROPIC_"

// WithheldByName are the non-ANTHROPIC_ variables guardedEnv drops. Exported
// so runReview can tell the operator which of them it discarded.
var WithheldByName = []string{
	"CLAUDE_CONFIG_DIR",
	"CLAUDE_CODE_OAUTH_TOKEN",
	"CLAUDE_CODE_SUBAGENT_MODEL",
}

// IsWithheld reports whether guardedEnv drops name from the backend spawn.
func IsWithheld(name string) bool {
	if strings.HasPrefix(name, anthropicEnvPrefix) {
		return true
	}
	return slices.Contains(WithheldByName, name)
}

// guardedEnv returns env with cmuxHooksDisabledEnv forced to "1" and any
// PATH entry naming the cmux shim directory removed — see the guard
// comment above. Any existing value for the env var is overridden rather
// than left alone: the guard must hold even if a caller's environment
// explicitly (if mistakenly) turned it off.
func guardedEnv(env []string) []string {
	out := make([]string, 0, len(env)+1)
	sawGuard := false
	for _, kv := range env {
		name, val, ok := strings.Cut(kv, "=")
		if !ok {
			out = append(out, kv)
			continue
		}
		switch name {
		case cmuxHooksDisabledEnv:
			sawGuard = true
			out = append(out, cmuxHooksDisabledEnv+"=1")
		case "PATH":
			out = append(out, "PATH="+stripShimFromPath(val))
		case "CLAUDE_CONFIG_DIR", "CLAUDE_CODE_OAUTH_TOKEN", "CLAUDE_CODE_SUBAGENT_MODEL":
			// Dropped, never forwarded — see withheld.
		default:
			if strings.HasPrefix(name, anthropicEnvPrefix) {
				// Dropped, never forwarded — see withheld.
				continue
			}
			out = append(out, kv)
		}
	}
	if !sawGuard {
		out = append(out, cmuxHooksDisabledEnv+"=1")
	}
	return out
}

// stripShimFromPath removes any PATH entry naming the cmux shim directory,
// so a bare "claude" in argv can never resolve to the wrapper.
func stripShimFromPath(path string) string {
	if path == "" {
		return path
	}
	parts := strings.Split(path, string(os.PathListSeparator))
	kept := make([]string, 0, len(parts))
	for _, p := range parts {
		if strings.Contains(p, cmuxShimMarker) {
			continue
		}
		kept = append(kept, p)
	}
	return strings.Join(kept, string(os.PathListSeparator))
}

// stderrTail formats captured stderr for inclusion in an error message,
// keeping only the last few lines so diagnostics stay readable.
func stderrTail(s string) string {
	s = strings.TrimSpace(s)
	if s == "" {
		return ""
	}
	const keep = 5
	lines := strings.Split(s, "\n")
	if len(lines) > keep {
		lines = lines[len(lines)-keep:]
	}
	return "; stderr: " + strings.Join(lines, "\n")
}

// unfence strips a single markdown code fence that encloses the whole
// backend output. Chat-tuned backends (seen with deepseek-v4-pro, om-5rh)
// sometimes answer a "reply with JSON only" prompt as
//
//	```json
//	{ ... }
//	```
//
// which is the requested document wearing a wrapper, not a different
// document. Only that exact shape is unwrapped: the first line must be a
// fence with at most a language tag, and the last non-blank line must be a
// bare closing fence. Anything else — prose before the fence, text after
// it, an unterminated fence — leaves the output untouched, so what the
// caller sees is still the backend's own bytes. Those cases are no longer
// automatically malformed: Run's extraction step (om-was) reads a fenced
// document back out of prose it is sitting inside, warning as it does so.
// unfence still unwraps the fence alone, because that is the shape where
// nothing has to be guessed.
func unfence(out string) string {
	trimmed := strings.ReplaceAll(strings.TrimSpace(out), "\r\n", "\n")
	if !strings.HasPrefix(trimmed, "```") {
		return out
	}
	first, rest, ok := strings.Cut(trimmed, "\n")
	if !ok {
		return out
	}
	tag := strings.TrimPrefix(first, "```")
	for _, r := range tag {
		if !(r >= 'a' && r <= 'z' || r >= 'A' && r <= 'Z' || r >= '0' && r <= '9' || r == '_' || r == '-') {
			return out
		}
	}
	body, closing, ok := cutLast(rest, "\n")
	if !ok {
		// Single-line remainder: it must be the closing fence alone,
		// which would make the document empty — leave it for Parse.
		return out
	}
	if strings.TrimSpace(closing) != "```" {
		return out
	}
	return body
}

// cutLast is strings.Cut anchored on the last occurrence of sep.
func cutLast(s, sep string) (before, after string, found bool) {
	i := strings.LastIndex(s, sep)
	if i < 0 {
		return s, "", false
	}
	return s[:i], s[i+len(sep):], true
}
