package backend

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"slices"
	"strconv"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/sloanahrens/organic-mechanic/internal/prompt"
	"github.com/sloanahrens/organic-mechanic/internal/verdict"
)

// stubPath is the stub backend binary, built once for the package by
// TestMain from testdata/stub.
var stubPath string

func TestMain(m *testing.M) {
	dir, err := os.MkdirTemp("", "om-backend-test")
	if err != nil {
		fmt.Fprintln(os.Stderr, "mktemp:", err)
		os.Exit(1)
	}
	// Open the stub's sources before building it. The test cache keys on
	// files this process opens, not on what the go build subprocess reads, so
	// without this a change to the stub alone would leave an earlier cached
	// result green.
	if err := openGoFiles("testdata/stub"); err != nil {
		fmt.Fprintf(os.Stderr, "declare inputs under testdata/stub: %v\n", err)
		os.RemoveAll(dir)
		os.Exit(1)
	}
	stubPath = filepath.Join(dir, "stub")
	build := exec.Command("go", "build", "-o", stubPath, "./testdata/stub")
	out, err := build.CombinedOutput()
	if err != nil {
		fmt.Fprintf(os.Stderr, "build stub backend: %v\n%s", err, out)
		os.RemoveAll(dir)
		os.Exit(1)
	}
	code := m.Run()
	os.RemoveAll(dir)
	os.Exit(code)
}

// openGoFiles opens every Go source under root so the test cache sees a
// change to code this package builds and execs but does not import. Only the
// open matters: the bytes are not read for their content.
func openGoFiles(root string) error {
	return filepath.WalkDir(root, func(path string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if d.IsDir() || !strings.HasSuffix(path, ".go") {
			return nil
		}
		f, err := os.Open(path)
		if err != nil {
			return err
		}
		return f.Close()
	})
}

func TestOpenGoFiles(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name string
		link string // a dangling symlink made in the case's directory
		root string // joined to the case's directory
		ok   bool
	}{
		{name: "a root that does not exist", root: "absent"},
		{name: "a Go source that cannot be opened", link: "bad.go"},
		{name: "a file that is not Go source is left alone", link: "bad.txt", ok: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			dir := t.TempDir()
			if tc.link != "" {
				if err := os.Symlink("gone", filepath.Join(dir, tc.link)); err != nil {
					t.Fatal(err)
				}
			}
			err := openGoFiles(filepath.Join(dir, tc.root))
			if tc.ok && err != nil {
				t.Fatalf("openGoFiles = %v, want nil", err)
			}
			if !tc.ok && !errors.Is(err, fs.ErrNotExist) {
				t.Fatalf("openGoFiles = %v, want a not-exist error", err)
			}
		})
	}
}

// artifacts pins a run's backend-output artifacts to a temp dir of the test's
// own. Run takes the directory as an argument (Options.RawDir), so a test that
// cares where the bytes went passes that dir itself; this is the choice for
// every test that never reads them back, and it keeps no test writing into the
// machine's shared temp directory.
func artifacts(t *testing.T) Options {
	t.Helper()
	return Options{RawDir: t.TempDir()}
}

// TestOptionsRawDir pins where a run's artifacts go: an unnamed directory is
// the machine's shared temp dir, the place the operator is told to look, and
// a named one is exactly that — the choice every test above makes.
func TestOptionsRawDir(t *testing.T) {
	if got, want := (Options{}).rawDir(), os.TempDir(); got != want {
		t.Errorf("Options{}.rawDir() = %q, want %q", got, want)
	}
	dir := t.TempDir()
	if got := (Options{RawDir: dir}).rawDir(); got != dir {
		t.Errorf("Options{RawDir: %q}.rawDir() = %q, want the named directory", dir, got)
	}
}

func TestRunGood(t *testing.T) {
	prompt := "review this diff please\n"
	res, err := Run(context.Background(), []string{stubPath, "good"}, t.TempDir(), prompt, nil, artifacts(t))
	if err != nil {
		t.Fatalf("Run: %v", err)
	}
	if res.Score != 0.85 || res.Verdict != verdict.Approve {
		t.Errorf("got score=%v verdict=%q, want 0.85 approve", res.Score, res.Verdict)
	}
	// The stub reports how many prompt bytes it read; this proves the
	// prompt crossed the stdin pipe intact.
	wantSummary := fmt.Sprintf("read %d prompt bytes", len(prompt))
	if res.Summary != wantSummary {
		t.Errorf("summary = %q, want %q", res.Summary, wantSummary)
	}
	if len(res.Findings) != 1 || res.Findings[0].Severity != verdict.SeverityMinor || res.Findings[0].Path != "greet.go" {
		t.Errorf("findings = %+v, want one minor finding on greet.go", res.Findings)
	}
}

// TestRunFenced: a backend that wraps the verdict document in
// a markdown code fence is answering the question, just with a wrapper;
// Run must unwrap exactly that shape and nothing looser (the loose shapes
// are in TestRunMalformed's table).
func TestRunFenced(t *testing.T) {
	for _, mode := range []string{"fenced", "fenced-bare"} {
		t.Run(mode, func(t *testing.T) {
			res, err := Run(context.Background(), []string{stubPath, mode}, t.TempDir(), "prompt", nil, artifacts(t))
			if err != nil {
				t.Fatalf("Run: %v", err)
			}
			if res.Score != 0.85 || res.Verdict != verdict.Approve || res.Summary != mode {
				t.Errorf("got score=%v verdict=%q summary=%q, want 0.85 approve %q", res.Score, res.Verdict, res.Summary, mode)
			}
		})
	}
}

func TestUnfence(t *testing.T) {
	doc := `{"score":1}`
	cases := []struct{ name, in, want string }{
		{"bare json untouched", doc, doc},
		{"json fence", "```json\n" + doc + "\n```", doc},
		{"bare fence", "```\n" + doc + "\n```\n", doc},
		{"surrounding whitespace", "\n\n```json\n" + doc + "\n```\n\n", doc},
		{"crlf fence", "```json\r\n" + doc + "\r\n```\r\n", doc},
		{"fence with space in tag untouched", "``` json\n" + doc + "\n```", "``` json\n" + doc + "\n```"},
		{"preamble untouched", "verdict:\n```json\n" + doc + "\n```", "verdict:\n```json\n" + doc + "\n```"},
		{"trailing text untouched", "```json\n" + doc + "\n```\nbye", "```json\n" + doc + "\n```\nbye"},
		{"unterminated untouched", "```json\n" + doc, "```json\n" + doc},
		{"fence only untouched", "```json\n```", "```json\n```"},
		{"empty untouched", "", ""},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if got := unfence(tc.in); got != tc.want {
				t.Errorf("unfence(%q) = %q, want %q", tc.in, got, tc.want)
			}
		})
	}
}

// TestExtractSingleJSONObject pins the scanner's edges directly, so a
// loosening that would let it invent a document shows up here rather than
// only as a surprising verdict downstream.
func TestExtractSingleJSONObject(t *testing.T) {
	obj := `{"score":0.9,"verdict":"approve","summary":"ok","findings":[]}`
	nested := `{"score":0.9,"summary":"the formatter writes \"{\" and [1,2] here","findings":[{"detail":"tighten this"}]}`
	preamble, chatter := "Here is my verdict:\n", "Sure:\n"
	// Two-object rejection is the one the operator cares about most, so it
	// is spelled out rather than assembled from a loop.
	twoUp := obj + "\n\n" + obj
	// slip is the real verdict with the trailing comma the backends write;
	// it parses only after repairVerdict's punctuation scans.
	slip := `{"score":0.2,"verdict":"request_changes","summary":"bad","findings":[],}`
	object := func(start int) [2]int { return [2]int{start, start + len(obj)} }
	cases := []struct {
		name    string
		in      string
		want    string // extracted object; "" means ok is false
		offsets [2]int
	}{
		{"bare object", obj, obj, object(0)},
		{"surrounding whitespace", "\n\n" + obj + "\n", obj, object(2)},
		{"preamble", preamble + obj, obj, object(len(preamble))},
		{"trailing chatter", obj + "\nLet me know!", obj, object(0)},
		{"preamble and chatter", chatter + obj + "\nHope that helps.", obj, object(len(chatter))},
		{"braces in strings", nested, nested, [2]int{0, len(nested)}},
		{"prose brackets after object", obj + "\nSee [1 and [2", obj, object(0)},
		{"prose bracket before object", "Checked lines [1-5:\n" + obj, obj, object(len("Checked lines [1-5:\n"))},
		{"unbalanced quote in prose before object", "I looked at \"the diff and here is my verdict:\n" + obj, obj, object(len("I looked at \"the diff and here is my verdict:\n"))},
		{"unbalanced quote in prose after object", obj + "\nLet me know if \"that helps.", obj, object(0)},
		{"code braces in prose before object", "I checked `if err != nil { return }` and here is my verdict:\n" + obj, obj, object(len("I checked `if err != nil { return }` and here is my verdict:\n"))},
		{"unclosed brace in prose before object", "I see { here\n" + obj, "", [2]int{}},
		{"array-wrapped object", "[" + obj + "]", obj, object(1)},
		{"two objects", twoUp, "", [2]int{}},
		{"two objects with prose between", "First " + obj + " or " + obj, "", [2]int{}},
		{"two objects, one array-wrapped", obj + "\n[" + obj + "]", "", [2]int{}},
		{"quoted valid verdict before real verdict with trailing comma", "The earlier answer was " + obj + " but on reading the diff:\n" + slip, "", [2]int{}},
		{"quoted valid verdict after real verdict with trailing comma", "The real one was " + slip + "\nThe earlier answer was " + obj, "", [2]int{}},
		{"valid object beside unparseable region naming the verdict", obj + "\n{\"verdict\":\"request_changes\" and then prose}", "", [2]int{}},
		{"valid object beside region that repairs to a non-verdict object", obj + "\n" + `{"score":0.2,"summary":"bad","findings":[],}`, "", [2]int{}},
		{"unterminated object", "Here:\n" + obj[:len(obj)-1], "", [2]int{}},
		{"stray closing brace", obj + "\n}", "", [2]int{}},
		{"object closed around other output", "{[}{]}", "", [2]int{}},
		{"no object at all", "I reviewed the change and it looks good!", "", [2]int{}},
		{"empty", "", "", [2]int{}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got, offsets, ok := extractSingleJSONObject([]byte(tc.in))
			if tc.want == "" {
				if ok {
					t.Fatalf("extract(%q) = %q, want no extraction", tc.in, got)
				}
				return
			}
			if !ok {
				t.Fatalf("extract(%q) found nothing, want %q", tc.in, tc.want)
			}
			if string(got) != tc.want {
				t.Errorf("extract(%q) = %q, want %q", tc.in, got, tc.want)
			}
			if offsets != tc.offsets {
				t.Errorf("extract(%q) offsets = %v, want %v", tc.in, offsets, tc.offsets)
			}
			if got := tc.in[offsets[0]:offsets[1]]; got != tc.want {
				t.Errorf("in[%v] = %q, want the extracted object %q", offsets, got, tc.want)
			}
		})
	}
}

// TestRunExtractsVerdictFromProse covers prose end to end: a backend that
// answers the "JSON only" prompt with the document wrapped in prose is
// read, not failed — but read loudly, with the offsets on stderr and the
// backend's own bytes left on disk. trailing-junk, fenced-preamble,
// fenced-junk and fenced-unterminated moved here from TestRunBadOutput:
// every one of them carries exactly one object, which is what the contract
// now accepts. The fenced cases that were already parsing (TestRunFenced)
// are untouched — unfence still handles the shape it can without guessing.
//
// bracketed-prose and array-wrapped are here because brackets are not
// structure to the scanner: an unmatched "[" in the prose must not hide
// the verdict after it, and one document wearing an array wrapper is one
// document. What brackets cannot do is hide a second one — bracketed-second
// is in TestRunBadOutput for exactly that reason.
//
// prose-quote, prose-code-braces and trailing-quote pin the scanner's string
// state: an unbalanced quote in the prose is prose, and braces quoted in the
// prose are not a second document, so the verdict beside them is still read.
func TestRunExtractsVerdictFromProse(t *testing.T) {
	cases := []struct {
		mode string
		want string // summary of the document that should come back
	}{
		{"preamble", "preamble"},
		{"trailing", "trailing"},
		{"nested-braces", "nested-braces"},
		{"bracketed-prose", "bracketed-prose"},
		{"prose-quote", "prose-quote"},
		{"prose-code-braces", "prose-code-braces"},
		{"trailing-quote", "trailing-quote"},
		{"array-wrapped", "ok"},
		{"trailing-junk", "ok"},
		{"fenced-preamble", "ok"},
		{"fenced-junk", "ok"},
		{"fenced-unterminated", "ok"},
	}
	for _, tc := range cases {
		t.Run(tc.mode, func(t *testing.T) {
			dir := t.TempDir() // where this run's backend-output artifacts go

			var res *verdict.Result
			var err error
			stderr := captureStderr(t, func() {
				res, err = Run(context.Background(), []string{stubPath, tc.mode}, t.TempDir(), "prompt", nil, Options{RawDir: dir})
			})
			if err != nil {
				t.Fatalf("Run: %v", err)
			}
			if res.Score != 0.9 || res.Verdict != verdict.Approve || res.Summary != tc.want {
				t.Errorf("got score=%v verdict=%q summary=%q, want 0.9 approve %q", res.Score, res.Verdict, res.Summary, tc.want)
			}

			// The offsets are the operator's index into the saved file, so
			// they are read back out of the warning and used on the file.
			first, last, ok := parseExtractionWarning(t, stderr)
			if !ok {
				t.Fatalf("stderr = %q, want an extraction warning", stderr)
			}
			saved, err := os.ReadFile(filepath.Join(dir, rawStdoutFile))
			if err != nil {
				t.Fatalf("raw stdout not persisted: %v", err)
			}
			if !strings.Contains(stderr, filepath.Join(dir, rawStdoutFile)) {
				t.Errorf("stderr = %q, want it to name the saved file", stderr)
			}
			if last > len(saved) {
				t.Fatalf("offsets [%d,%d) fall outside the %d saved bytes", first, last, len(saved))
			}
			if obj := saved[first:last]; !json.Valid(obj) || !bytes.HasPrefix(obj, []byte("{")) {
				t.Errorf("saved[%d:%d] = %q, want the extracted JSON object", first, last, obj)
			}
		})
	}
}

// TestRunReportsWhyTheExtractedObjectFailed: when the output does carry
// exactly one object and that object is what does not validate, the error
// has to name the object's own problem. The parse error from the outer
// output — "invalid character 'S' looking for beginning of value" — is the
// message that cost the operator hours of retries, and it points at the
// wrapper instead of at the verdict.
func TestRunReportsWhyTheExtractedObjectFailed(t *testing.T) {
	dir := t.TempDir()

	var err error
	stderr := captureStderr(t, func() {
		_, err = Run(context.Background(), []string{stubPath, "preamble-bad-object"}, t.TempDir(), "prompt", nil, Options{RawDir: dir})
	})
	if err == nil {
		t.Fatal("Run: want the invalid object reported, got nil")
	}
	for _, want := range []string{"score 99 out of range", "object at bytes ["} {
		if !strings.Contains(err.Error(), want) {
			t.Errorf("Run error = %v, want it to contain %q", err, want)
		}
	}
	if strings.Contains(err.Error(), "looking for beginning of value") {
		t.Errorf("Run error = %v, want the object's problem, not the wrapper's parse error", err)
	}
	// An object that failed is still the bytes the operator has to read, so
	// this path now leaves them behind like the extraction path does
	// and names them — path and length — in both the error and the
	// stderr line beside it.
	const out = "Sure! Here is my review:\n" +
		`{"score":99,"verdict":"approve","summary":"out of range","findings":[]}` + "\n"
	saved, rerr := os.ReadFile(filepath.Join(dir, rawStdoutFile))
	if rerr != nil {
		t.Fatalf("raw stdout not persisted for the rejected object: %v", rerr)
	}
	if string(saved) != out {
		t.Errorf("saved = %q, want the backend's own output %q", saved, out)
	}
	where := fmt.Sprintf("%d bytes at %s", len(out), filepath.Join(dir, rawStdoutFile))
	if !strings.Contains(err.Error(), where) {
		t.Errorf("Run error = %v, want it to contain %q", err, where)
	}
	if !strings.Contains(stderr, filepath.Join(dir, rawStdoutFile)) ||
		!strings.Contains(stderr, fmt.Sprintf("(%d bytes)", len(out))) {
		t.Errorf("stderr = %q, want it to name the saved file and its %d bytes", stderr, len(out))
	}
}

// TestRepairTrailingCommas pins the scanner's edges directly, the way
// TestExtractSingleJSONObject does for the brace scan: the comma it removes
// is a comma in structure, followed by a closing brace or bracket, and every
// other comma — one with a value after it, one inside a string, one behind an
// escaped quote — is content that must come back byte for byte.
func TestRepairTrailingCommas(t *testing.T) {
	const finding = `{"severity":"minor","path":"greet.go","line":3,"title":"naming","detail":"x"}`
	cases := []struct {
		name    string
		in      string
		want    string
		removed int
	}{
		{
			"valid document untouched",
			`{"score":0.9,"verdict":"approve","summary":"ok","findings":[]}`,
			`{"score":0.9,"verdict":"approve","summary":"ok","findings":[]}`,
			0,
		},
		{
			"comma before the object's closing brace",
			`{"score":0.9,"summary":"ok",}`,
			`{"score":0.9,"summary":"ok"}`,
			1,
		},
		{
			"comma before a nested finding's closing brace",
			`{"findings":[{"title":"naming",}]}`,
			`{"findings":[{"title":"naming"}]}`,
			1,
		},
		{
			"comma before the findings array's closing bracket",
			`{"findings":[` + finding + `,]}`,
			`{"findings":[` + finding + `]}`,
			1,
		},
		{
			"whitespace between the comma and the brace",
			"{\"score\":0.9,\n\t}",
			"{\"score\":0.9\n\t}",
			1,
		},
		{
			"three commas at once, as the 2026-10-03 shape had",
			`{"findings":[{"a":1,},{"b":2,},]}`,
			`{"findings":[{"a":1},{"b":2}]}`,
			3,
		},
		{
			"comma bracket inside a string untouched",
			`{"summary":"writes \",]\" here","findings":[],}`,
			`{"summary":"writes \",]\" here","findings":[]}`,
			1,
		},
		{
			"comma brace inside a string untouched",
			`{"summary":"writes ,} here",}`,
			`{"summary":"writes ,} here"}`,
			1,
		},
		{
			"escaped quote does not end the string",
			`{"summary":"a \" ,] b",}`,
			`{"summary":"a \" ,] b"}`,
			1,
		},
		{
			"comma before another value untouched",
			`{"findings":[1,2,3]}`,
			`{"findings":[1,2,3]}`,
			0,
		},
		{
			"comma in an empty slot goes with the rest",
			`{"findings":[,]}`,
			`{"findings":[]}`,
			1,
		},
		{
			"one pass: a comma followed by a comma is left alone",
			`{"score":0.9,,}`,
			`{"score":0.9,}`,
			1,
		},
		{"empty text", "", "", 0},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got, removed := repairTrailingCommas(tc.in)
			if got != tc.want || removed != tc.removed {
				t.Errorf("repairTrailingCommas(%q) = %q, %d removed; want %q, %d",
					tc.in, got, removed, tc.want, tc.removed)
			}
		})
	}
}

// TestRepairSeparators pins the separator scan's edges, the way
// TestRepairTrailingCommas does for the comma scan. The two shapes it
// repairs are one position each — just past a value inside an object — and
// the cases that must come back byte-identical are the ones where that
// position holds a byte that belongs there: a bracket closing the array the
// value is in, a quote opening the value after a colon, or a comma that is
// already present.
func TestRepairSeparators(t *testing.T) {
	cases := []struct {
		name     string
		in       string
		want     string
		inserted int
		removed  int
	}{
		{
			"valid document untouched",
			`{"score":0.9,"verdict":"approve","summary":"ok","findings":[]}`,
			`{"score":0.9,"verdict":"approve","summary":"ok","findings":[]}`,
			0, 0,
		},
		{
			"stray bracket closing the object",
			`{"a":1]}`,
			`{"a":1}`,
			0, 1,
		},
		{
			"stray bracket between two members",
			`{"a":1],"b":2}`,
			`{"a":1,"b":2}`,
			0, 1,
		},
		{
			"stray bracket after a nested finding",
			`{"findings":[{"title":"x"]}]}`,
			`{"findings":[{"title":"x"}]}`,
			0, 1,
		},
		{
			"missing comma before a key",
			`{"a":1"b":2}`,
			`{"a":1,"b":2}`,
			1, 0,
		},
		{
			"missing comma across a line break",
			"{\"a\":1\n\"b\":2}",
			"{\"a\":1\n,\"b\":2}",
			1, 0,
		},
		{
			"both shapes in one pass",
			`{"a":1]"b":2}`,
			`{"a":1,"b":2}`,
			1, 1,
		},
		{
			"bracket closing an array untouched",
			`{"a":[1,2],"b":3}`,
			`{"a":[1,2],"b":3}`,
			0, 0,
		},
		{
			"bracket inside a string untouched",
			`{"summary":"closes with ] then }","findings":[]}`,
			`{"summary":"closes with ] then }","findings":[]}`,
			0, 0,
		},
		{
			"escaped quote does not end the string",
			`{"summary":"he said \"hi\" ]","a":1}`,
			`{"summary":"he said \"hi\" ]","a":1}`,
			0, 0,
		},
		{
			"quote opening a value untouched",
			`{"a":"b"}`,
			`{"a":"b"}`,
			0, 0,
		},
		{
			"array element missing its comma is not this shape",
			`[1 2]`,
			`[1 2]`,
			0, 0,
		},
		{
			"unquoted value is not this shape",
			`{"verdict":approve,"score":0.9}`,
			`{"verdict":approve,"score":0.9}`,
			0, 0,
		},
		{
			"closer with nothing open is not this shape",
			`{"a":1}}`,
			`{"a":1}}`,
			0, 0,
		},
		{
			"closer where a value is due is not this shape",
			`{"a":]}`,
			`{"a":]}`,
			0, 0,
		},
		{
			"prose with no document is not this shape",
			`I reviewed the change and it looks pretty good`,
			`I reviewed the change and it looks pretty good`,
			0, 0,
		},
		{
			"bare word after a value is not this shape (it may be the verdict)",
			`{"a":1 c,"b":2}`,
			`{"a":1 c,"b":2}`,
			0, 0,
		},
		{"empty text", "", "", 0, 0},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got, reps := repairSeparators(tc.in)
			if got != tc.want || reps.inserted != tc.inserted || reps.removed != tc.removed {
				t.Errorf("repairSeparators(%q) = %q, %d inserted %d removed; want %q, %d inserted %d removed",
					tc.in, got, reps.inserted, reps.removed, tc.want, tc.inserted, tc.removed)
			}
		})
	}
}

// TestWithoutStrayWord pins which texts have one bare word as their only
// fault. The word goes only when removing it leaves valid JSON; every other
// shape reports false, so a comparison never skips more than that one word.
func TestWithoutStrayWord(t *testing.T) {
	cases := []struct {
		name string
		in   string
		want string
		ok   bool
	}{
		{
			"bare word after a string value",
			`{"summary":"one major" c,"findings":[]}`,
			`{"summary":"one major" ,"findings":[]}`,
			true,
		},
		{
			"bare word after a number value before the closer",
			`{"score":0.5 c}`,
			`{"score":0.5 }`,
			true,
		},
		{
			"exponent stays part of its number beside a bare word",
			`{"score":1e5 c}`,
			`{"score":1e5 }`,
			true,
		},
		{
			"bare word glued to a number is its own word",
			`{"score":0.5c}`,
			`{"score":0.5}`,
			true,
		},
		{
			"bare word glued to an exponent is its own word",
			`{"score":1e5c}`,
			`{"score":1e5}`,
			true,
		},
		{
			"valid document has no stray word",
			`{"verdict":"approve","summary":"ok","findings":[]}`,
			"",
			false,
		},
		{
			"unquoted value is not a stray word",
			`{"verdict":approve,"score":0.9}`,
			"",
			false,
		},
		{
			"two bare words are two defects",
			`{"a":1 c "b":2 d}`,
			"",
			false,
		},
		{
			"bare word beside another defect is not the only fault",
			`{"a":1 c "b":2,]}`,
			"",
			false,
		},
		{
			"word inside a string is content",
			`{"summary":"see line c here"}`,
			"",
			false,
		},
		{
			"unterminated string reports no word",
			`{"summary":"one major c`,
			"",
			false,
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got, ok := withoutStrayWord(tc.in)
			if got != tc.want || ok != tc.ok {
				t.Errorf("withoutStrayWord(%q) = %q, %v; want %q, %v", tc.in, got, ok, tc.want, tc.ok)
			}
		})
	}
}

// TestRunRepairsTrailingCommas covers the repair from the backend's side: the
// verdict the reviewer actually wrote comes back even though its JSON carried
// trailing commas, the repair says on stderr how many commas it removed, and
// the file saved is the bytes that failed — the operator reads the cause
// there, so saving the repaired text om accepted would erase the evidence.
//
// The documents are the shapes the criterion names: a comma before a nested
// finding object's brace and before the findings array's bracket, several at
// once with a request_changes verdict riding on them, and a comma-bracket
// sequence inside a string value that has to survive the removal untouched.
func TestRunRepairsTrailingCommas(t *testing.T) {
	cases := []struct {
		mode     string
		score    float64
		decision verdict.Decision
		summary  string
		paths    []string
		removed  int
		want     string // the backend's output exactly as Run received it
	}{
		{
			"trailing-comma", 0.9, verdict.Approve, "ok", nil, 1,
			`{"score":0.9,"verdict":"approve","summary":"ok","findings":[],}` + "\n",
		},
		{
			"trailing-commas", 0.5, verdict.RequestChanges, "two majors", []string{"a.go", "b.go"}, 3,
			`{
  "score": 0.5,
  "verdict": "request_changes",
  "summary": "two majors",
  "findings": [
    {
      "severity": "major",
      "path": "a.go",
      "line": 1,
      "title": "first",
      "detail": "one",
    },
    {
      "severity": "major",
      "path": "b.go",
      "line": 2,
      "title": "second",
      "detail": "two",
    },
  ]
}
`,
		},
		{
			"comma-in-string", 0.9, verdict.Approve, `the formatter writes ",]" and ",}" here`, nil, 1,
			`{"score":0.9,"verdict":"approve","summary":"the formatter writes \",]\" and \",}\" here","findings":[],}` + "\n",
		},
	}
	for _, tc := range cases {
		t.Run(tc.mode, func(t *testing.T) {
			dir := t.TempDir() // where this run's backend-output artifacts go

			var res *verdict.Result
			var err error
			stderr := captureStderr(t, func() {
				res, err = Run(context.Background(), []string{stubPath, tc.mode}, t.TempDir(), "prompt", nil, Options{RawDir: dir})
			})
			if err != nil {
				t.Fatalf("Run: %v", err)
			}
			if res.Score != tc.score || res.Verdict != tc.decision || res.Summary != tc.summary {
				t.Errorf("got score=%v verdict=%q summary=%q, want %v %q %q",
					res.Score, res.Verdict, res.Summary, tc.score, tc.decision, tc.summary)
			}
			var paths []string
			for _, f := range res.Findings {
				paths = append(paths, f.Path)
			}
			if !slices.Equal(paths, tc.paths) {
				t.Errorf("findings on %v, want %v — the repaired document must be the one the reviewer wrote", paths, tc.paths)
			}
			if want := fmt.Sprintf("removed %d trailing comma", tc.removed); !strings.Contains(stderr, want) {
				t.Errorf("stderr = %q, want it to contain %q", stderr, want)
			}
			if strings.Contains(stderr, "extracted verdict object") {
				t.Errorf("stderr = %q, want the repair reported, not extraction", stderr)
			}
			saved, rerr := os.ReadFile(filepath.Join(dir, rawStdoutFile))
			if rerr != nil {
				t.Fatalf("raw stdout not persisted: %v", rerr)
			}
			if string(saved) != tc.want {
				t.Errorf("saved = %q, want the backend's own output %q", saved, tc.want)
			}
			if json.Valid(saved) {
				t.Errorf("saved = %q, want the bytes that failed, not the repaired text", saved)
			}
			if !strings.Contains(stderr, filepath.Join(dir, rawStdoutFile)) {
				t.Errorf("stderr = %q, want it to name the saved file", stderr)
			}
		})
	}
}

// TestRunRepairedVerdictSurvivesFailedSave drives the repair path's save
// guard: warnRepairedVerdict is a third sink for the fixed raw-stdout name,
// so it inherits the symlink hazard the extraction and unparseable-output
// paths are tested with. The verdict is good either way — the file is a
// diagnostic — and the failed write is one stderr line beside the repair
// announcement, not an error.
func TestRunRepairedVerdictSurvivesFailedSave(t *testing.T) {
	dir := t.TempDir()

	outside := filepath.Join(t.TempDir(), "attacker-chosen")
	if err := os.WriteFile(outside, []byte("before"), 0o600); err != nil {
		t.Fatalf("write file outside the temp dir: %v", err)
	}
	if err := os.Symlink(outside, filepath.Join(dir, rawStdoutFile)); err != nil {
		t.Skipf("symlinks unavailable: %v", err)
	}

	var res *verdict.Result
	var err error
	stderr := captureStderr(t, func() {
		res, err = Run(context.Background(), []string{stubPath, "trailing-comma"}, t.TempDir(), "prompt", nil, Options{RawDir: dir})
	})
	if err != nil || res == nil {
		t.Fatalf("Run = %+v, %v; want the repaired verdict", res, err)
	}
	if !strings.Contains(stderr, "removed 1 trailing comma") {
		t.Errorf("stderr = %q, want the repair announced", stderr)
	}
	if !strings.Contains(stderr, "om: saving backend output to") {
		t.Errorf("stderr = %q, want the failed save reported", stderr)
	}
	got, rerr := os.ReadFile(outside)
	if rerr != nil {
		t.Fatalf("read file outside the temp dir: %v", rerr)
	}
	if string(got) != "before" {
		t.Errorf("file outside the temp dir = %q, want it untouched", got)
	}
}

// TestRunRepairsPunctuationShapes covers the repair half from the
// backend's side: the two shapes the daemon log names as unrepaired — a
// closing bracket where an object's closing brace belongs ("invalid character
// ']' after object key:value pair") and a key written where the
// comma between two members belongs ("invalid character '\"' after object
// key:value pair") — parse after the repair, and the verdict is
// the one the corrected text carries. Announced on stderr, and the saved file
// is the bytes that failed, not the repaired text om accepted.
func TestRunRepairsPunctuationShapes(t *testing.T) {
	const corrected = `{"score":0.5,"verdict":"request_changes","summary":"one major","findings":[{"severity":"major","path":"a.go","line":1,"title":"first","detail":"one"}]}`
	cases := []struct {
		mode     string
		want     string // the backend's output exactly as Run received it
		announce string
	}{
		{
			"stray-bracket",
			`{"score":0.5,"verdict":"request_changes","summary":"one major","findings":[{"severity":"major","path":"a.go","line":1,"title":"first","detail":"one"}]]}` + "\n",
			"removed 1 stray closing bracket after an object's value",
		},
		{
			"missing-comma",
			`{"score":0.5,"verdict":"request_changes","summary":"one major" "findings":[{"severity":"major","path":"a.go","line":1,"title":"first","detail":"one"}]}` + "\n",
			"inserted 1 missing comma after a value where the next key began",
		},
	}
	want, werr := verdict.Parse([]byte(corrected))
	if werr != nil {
		t.Fatalf("corrected text does not parse: %v", werr)
	}
	wantJSON, _ := json.Marshal(want)
	for _, tc := range cases {
		t.Run(tc.mode, func(t *testing.T) {
			dir := t.TempDir() // where this run's backend-output artifacts go

			var res *verdict.Result
			var err error
			stderr := captureStderr(t, func() {
				res, err = Run(context.Background(), []string{stubPath, tc.mode}, t.TempDir(), "prompt", nil, Options{RawDir: dir})
			})
			if err != nil {
				t.Fatalf("Run: %v", err)
			}
			// "The same verdict as the corrected text" is the emitted
			// document, which is exactly json.Marshal of a Result: the parse
			// diagnostics are json:"-" and never reach a consumer.
			gotJSON, _ := json.Marshal(res)
			if !bytes.Equal(gotJSON, wantJSON) {
				t.Errorf("verdict = %s, want the corrected text's %s", gotJSON, wantJSON)
			}
			if !strings.Contains(stderr, tc.announce) {
				t.Errorf("stderr = %q, want it to contain %q", stderr, tc.announce)
			}
			if strings.Contains(stderr, "extracted verdict object") {
				t.Errorf("stderr = %q, want the repair reported, not extraction", stderr)
			}
			saved, rerr := os.ReadFile(filepath.Join(dir, rawStdoutFile))
			if rerr != nil {
				t.Fatalf("raw stdout not persisted: %v", rerr)
			}
			if string(saved) != tc.want {
				t.Errorf("saved = %q, want the backend's own output %q", saved, tc.want)
			}
			if json.Valid(saved) {
				t.Errorf("saved = %q, want the bytes that failed, not the repaired text", saved)
			}
			if !strings.Contains(stderr, filepath.Join(dir, rawStdoutFile)) {
				t.Errorf("stderr = %q, want it to name the saved file", stderr)
			}
		})
	}
}

// TestRepairInnerQuotes covers the inner-quote shape: a quote written into
// a string value, unescaped. A quote followed by a letter or a digit is
// escaped; a quote followed by a structural byte closes the string and is left
// alone. The rows that stay as they are matter as much as the ones that change.
func TestRepairInnerQuotes(t *testing.T) {
	cases := []struct {
		name string
		in   string
		want string
		n    int
	}{
		{
			"quotes around a word in prose",
			`{"summary":"did not confirm the other "comment" references the work"}`,
			`{"summary":"did not confirm the other \"comment\" references the work"}`,
			2,
		},
		{
			"quote before a digit",
			`{"detail":"the "2" value"}`,
			`{"detail":"the \"2\" value"}`,
			2,
		},
		{
			"closing quotes before structure are kept",
			`{"score":0.5,"summary":"one","findings":[]}`,
			`{"score":0.5,"summary":"one","findings":[]}`,
			0,
		},
		{
			"escaped quotes are not escaped again",
			`{"summary":"say \"hi\" now"}`,
			`{"summary":"say \"hi\" now"}`,
			0,
		},
		{
			"a quote followed by a comma is read as the closer",
			`{"detail":"use "x", then y"}`,
			`{"detail":"use \"x", then y"}`,
			1,
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got, n := repairInnerQuotes(tc.in)
			if got != tc.want || n != tc.n {
				t.Errorf("repairInnerQuotes(%s) = %s, %d; want %s, %d", tc.in, got, n, tc.want, tc.n)
			}
		})
	}
}

// TestRepairInnerQuotesProseShapes covers three lost prose shapes.
func TestRepairInnerQuotesProseShapes(t *testing.T) {
	t.Parallel()
	cases := []struct {
		fragment string
		quotes   int
	}{
		{"splits the `ls-files` literal into `\"ls-\" + \"files\"`", 4},
		{`dir "." and the nil env`, 2},
		{`and "" is returned only when`, 2},
	}
	for _, tc := range cases {
		text := `{"score":0.9,"verdict":"approve","summary":"` + tc.fragment + `","findings":[]}`
		res, rep, ok := repairVerdict(text, nil, json.Unmarshal([]byte(text), new(any)))
		if !ok || res.Summary != tc.fragment || rep.quotes != tc.quotes {
			t.Errorf("repairVerdict(%s) = %+v, %+v, %v; want summary %q with %d quotes repaired", text, res, rep, ok, tc.fragment, tc.quotes)
		}
	}
}

// TestRepairInnerQuotesKeepsClosers: a quote before a key or an array item closes.
func TestRepairInnerQuotesKeepsClosers(t *testing.T) {
	t.Parallel()
	cases := []struct{ name, in string }{
		{"a missing comma before an object key", `{"a":"x" "b":1}`},
		{"a missing comma between array items", `{"a":["x" "y"]}`},
		{"a closer then a newline", "{\"a\":\"x\"\n}"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			if got, n := repairInnerQuotes(tc.in); got != tc.in || n != 0 {
				t.Errorf("repairInnerQuotes(%s) = %s, %d; want it unchanged, 0", tc.in, got, n)
			}
		})
	}
}

// TestRepairVerdictRefusesUnplaceableQuotes: the escape is kept only when the
// repaired text parses, so a shape the repair cannot place keeps the parse
// error it had and gets no verdict. Neither row is ever read as a guess.
func TestRepairVerdictRefusesUnplaceableQuotes(t *testing.T) {
	cases := []struct {
		name string
		text string
	}{
		{
			"a quote followed by a comma, then prose",
			`{"score":0.5,"verdict":"approve","summary":"use "x", then y","findings":[]}`,
		},
		{
			"a bare word after a closing string",
			`{"score":0.5,"verdict":"request_changes","summary":"one major" c,"findings":[]}`,
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			cause := json.Unmarshal([]byte(tc.text), new(any))
			if cause == nil {
				t.Fatalf("fixture parses as written; it is not a failing answer")
			}
			if res, rep, ok := repairVerdict(tc.text, nil, cause); ok {
				t.Errorf("repairVerdict = %+v, %+v, ok; want no repair", res, rep)
			}
		})
	}
}

// TestRepairInvalidEscapes covers the invalid-escape shape: a backslash in
// value that begins no JSON escape. Each is doubled and counted; valid escapes,
// a backslash outside a string, and an escaped backslash before a letter stay.
func TestRepairInvalidEscapes(t *testing.T) {
	cases := []struct {
		name, in, want string
		n              int
	}{
		{"backslash before a backtick", "{\"s\":\"`a\\`b`\"}", "{\"s\":\"`a\\\\`b`\"}", 1},
		{"backslash before a space", `{"s":"a\ b"}`, `{"s":"a\\ b"}`, 1},
		{"backslash before a letter", `{"s":"C:\dir"}`, `{"s":"C:\\dir"}`, 1},
		{"u without four hex digits", `{"s":"\u123"}`, `{"s":"\\u123"}`, 1},
		{"valid and invalid mixed", `{"s":"\b\d"}`, `{"s":"\b\\d"}`, 1},
		{"every valid escape kept", `{"s":"\" \\ \/ \b \f \n \r \t \u00e9 \u00E9"}`, `{"s":"\" \\ \/ \b \f \n \r \t \u00e9 \u00E9"}`, 0},
		{"escaped backslash before a letter", `{"s":"\\d"}`, `{"s":"\\d"}`, 0},
		{"backslash outside a string", `[\d,"x"]`, `[\d,"x"]`, 0},
		{"each string counted", `{"a":"\d","b":"\e"}`, `{"a":"\\d","b":"\\e"}`, 2},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if got, n := repairInvalidEscapes(tc.in); got != tc.want || n != tc.n {
				t.Errorf("repairInvalidEscapes(%s) = %s, %d; want %s, %d", tc.in, got, n, tc.want, tc.n)
			}
		})
	}
}

// TestRepairVerdictRefusesUnparseableEscapes: the doubled backslash is kept only
// when the repaired text parses. A bare word left in the same answer is still a
// syntax error, so no verdict comes back and the parse error stands.
func TestRepairVerdictRefusesUnparseableEscapes(t *testing.T) {
	const text = `{"score":0.5,"verdict":approve,"summary":"a \d","findings":[]}`
	cause := json.Unmarshal([]byte(text), new(any))
	if cause == nil {
		t.Fatalf("fixture parses as written; it is not a failing answer")
	}
	if res, rep, ok := repairVerdict(text, nil, cause); ok {
		t.Errorf("repairVerdict = %+v, %+v, ok; want no repair", res, rep)
	}
}

// TestRunRepairsInvalidEscapesWithoutARespawn covers the acceptance case: a
// quoting a backslash before a backtick yields the first answer's verdict with
// no re-ask, the repair announced on stderr, and the bytes that failed saved.
func TestRunRepairsInvalidEscapesWithoutARespawn(t *testing.T) {
	const (
		want = "the code is `a\\`b` here" // one backslash, as the reviewer wrote it
		raw  = `{"score":0.9,"verdict":"approve","summary":"the code is ` + "`a\\`b`" + ` here","findings":[]}` + "\n"
	)
	dir := t.TempDir()    // the backend's cwd, where the stub counts its runs
	rawDir := t.TempDir() // where this run's backend-output artifacts go

	var res *verdict.Result
	var err error
	stderr := captureStderr(t, func() {
		res, err = Run(context.Background(), []string{stubPath, "invalid-escape"}, dir, "the original prompt", nil, Options{RawDir: rawDir})
	})
	if err != nil {
		t.Fatalf("Run: %v", err)
	}
	if res.Verdict != verdict.Approve || res.Score != 0.9 || res.Summary != want {
		t.Errorf("verdict = %q %v %q, want approve 0.9 %q", res.Verdict, res.Score, res.Summary, want)
	}
	if n := invocationCount(t, dir); n != 1 {
		t.Errorf("backend ran %d times, want 1: the repair must not cost a re-ask", n)
	}
	if !strings.Contains(stderr, "doubled 1 backslash inside a string value") {
		t.Errorf("stderr = %q, want the repair announced", stderr)
	}
	saved, rerr := os.ReadFile(filepath.Join(rawDir, rawStdoutFile))
	if rerr != nil {
		t.Fatalf("raw stdout not persisted: %v", rerr)
	}
	if string(saved) != raw || json.Valid(saved) {
		t.Errorf("saved = %q, want the backend's own unparsed output %q", saved, raw)
	}
}

// TestRunRepairsInnerQuotesInASavedAnswer covers acceptance on the answer
// the landing worker rejected: testdata/saved-answer/raw.txt is the answer's
// bytes as the overseer copied them into the bead from the daemon container's
// saved output, and wellformed.txt
// is the same answer with its two inner quotes escaped. The repair alone must
// turn the first into the verdict the second parses to, with no re-ask: a
// re-ask would be a second spawn the repair was meant to save. The repair must
// be announced, and the bytes that failed saved whole.
func TestRunRepairsInnerQuotesInASavedAnswer(t *testing.T) {
	rawPath := filepath.Join("testdata", "saved-answer", "raw.txt")
	wellformedPath := filepath.Join("testdata", "saved-answer", "wellformed.txt")
	absRaw, err := filepath.Abs(rawPath)
	if err != nil {
		t.Fatalf("abs %s: %v", rawPath, err)
	}
	absWellformed, err := filepath.Abs(wellformedPath)
	if err != nil {
		t.Fatalf("abs %s: %v", wellformedPath, err)
	}
	raw, err := os.ReadFile(rawPath)
	if err != nil {
		t.Fatalf("read fixture: %v", err)
	}
	wellformed, err := os.ReadFile(wellformedPath)
	if err != nil {
		t.Fatalf("read fixture: %v", err)
	}
	want, werr := verdict.Parse(wellformed)
	if werr != nil {
		t.Fatalf("well-formed twin does not parse: %v", werr)
	}
	wantJSON, err := json.Marshal(want)
	if err != nil {
		t.Fatalf("marshal well-formed verdict: %v", err)
	}
	dir := t.TempDir() // the backend's cwd, where the stub records its runs
	rawDir := t.TempDir()

	var res *verdict.Result
	stderr := captureStderr(t, func() {
		res, err = Run(context.Background(), []string{stubPath, "file-answers", absRaw, absWellformed}, dir, "the original prompt", nil, Options{RawDir: rawDir})
	})
	if err != nil {
		t.Fatalf("Run: %v", err)
	}
	gotJSON, err := json.Marshal(res)
	if err != nil {
		t.Fatalf("marshal verdict: %v", err)
	}
	if !bytes.Equal(gotJSON, wantJSON) {
		t.Errorf("verdict = %s, want the well-formed answer's %s", gotJSON, wantJSON)
	}
	if n := invocationCount(t, dir); n != 1 {
		t.Errorf("backend ran %d times, want 1: the repair answers without a re-ask", n)
	}
	if !strings.Contains(stderr, "escaped 2 unescaped quotes") {
		t.Errorf("stderr = %q, want the repair announced", stderr)
	}
	saved, rerr := os.ReadFile(filepath.Join(rawDir, rawStdoutFile))
	if rerr != nil {
		t.Fatalf("raw stdout not persisted: %v", rerr)
	}
	if !bytes.Equal(saved, raw) {
		t.Errorf("saved answer differs from the raw fixture: got %d bytes, want %d", len(saved), len(raw))
	}
}

// TestRunRefusesAnAmbiguousInnerQuote: an answer whose quotes cannot be placed
// returns no verdict. The same bytes come back on the re-ask, so the run ends
// with the first answer's error, and the answer is left on disk.
func TestRunRefusesAnAmbiguousInnerQuote(t *testing.T) {
	const answer = `{"score":0.5,"verdict":"approve","summary":"use "x", then y","findings":[]}` + "\n"
	answerPath := filepath.Join(t.TempDir(), "answer.txt")
	if err := os.WriteFile(answerPath, []byte(answer), 0o600); err != nil {
		t.Fatalf("write answer: %v", err)
	}
	dir := t.TempDir() // the backend's cwd, where the stub records its runs
	rawDir := t.TempDir()

	var (
		res *verdict.Result
		err error
	)
	stderr := captureStderr(t, func() {
		res, err = Run(context.Background(), []string{stubPath, "file-answers", answerPath, answerPath}, dir, "the original prompt", nil, Options{RawDir: rawDir})
	})
	if err == nil {
		t.Fatalf("Run = %+v, want no verdict", res)
	}
	if !strings.Contains(err.Error(), "malformed output") {
		t.Errorf("err = %v, want the first answer's malformed-output error", err)
	}
	if !strings.Contains(stderr, "the corrected answer yielded no verdict either") {
		t.Errorf("stderr = %q, want the failed re-ask reported", stderr)
	}
	saved, rerr := os.ReadFile(filepath.Join(rawDir, rawStdoutFile))
	if rerr != nil {
		t.Fatalf("the answer om could not read was not saved: %v", rerr)
	}
	if string(saved) != answer {
		t.Errorf("saved = %q, want the answer %q", saved, answer)
	}
}

// TestRunReasksOnceForAnUnreadableVerdict covers the re-ask's second half: an
// answer that is the verdict document but not readable JSON earns one short
// second request for the verdict alone, and a corrected answer that carries
// the first answer's words is the run's verdict. The point is the cost — one
// short exchange instead of the landing worker's whole second review, whose
// independent re-roll can replace the verdict the reviewer gave.
//
// The first answer's text is complete and mispunctuated in one byte, which is
// the shape the re-ask exists for: an answer that stopped early is never
// asked again (see TestRunDoesNotReaskATruncatedAnswer).
//
// The stub records each request in its working directory, which is what makes
// "exactly one re-ask" and "the second request carried the text om could not
// read" observable across the two processes.
func TestRunReasksOnceForAnUnreadableVerdict(t *testing.T) {
	const first = `{"score":0.9,"verdict":approve,"summary":"ok","findings":[]}` + "\n"
	dir := t.TempDir() // the backend's cwd, where the stub records its runs
	rawDir := t.TempDir()

	var res *verdict.Result
	var err error
	stderr := captureStderr(t, func() {
		res, err = Run(context.Background(), []string{stubPath, "reask-after-repair"}, dir, "the original prompt", nil, Options{RawDir: rawDir})
	})
	if err != nil {
		t.Fatalf("Run: %v", err)
	}
	if res.Verdict != verdict.Approve || res.Summary != "ok" {
		t.Errorf("verdict = %q/%q, want the corrected answer's approve/ok", res.Verdict, res.Summary)
	}
	if n := invocationCount(t, dir); n != 2 {
		t.Errorf("backend ran %d times, want 2: the request and exactly one re-ask", n)
	}
	if got := readRequest(t, dir, 1); got != "the original prompt" {
		t.Errorf("first request = %q, want the prompt om was given", got)
	}
	second := readRequest(t, dir, 2)
	if !strings.Contains(second, strings.TrimSpace(first)) {
		t.Errorf("re-ask = %q, want it to show the text om could not read", second)
	}
	if !strings.Contains(second, "JSON") || !strings.Contains(second, "verdict") {
		t.Errorf("re-ask = %q, want it to ask for the corrected verdict JSON", second)
	}
	if !strings.Contains(stderr, "re-asked the backend once") {
		t.Errorf("stderr = %q, want the re-ask announced", stderr)
	}
	saved, rerr := os.ReadFile(filepath.Join(rawDir, rawStdoutFile))
	if rerr != nil {
		t.Fatalf("the answer om could not read was not saved: %v", rerr)
	}
	if string(saved) != first {
		t.Errorf("saved = %q, want the first answer %q", saved, first)
	}
	if _, rerr := os.ReadFile(filepath.Join(rawDir, rawReaskFile)); !os.IsNotExist(rerr) {
		t.Errorf("re-ask bytes saved for a corrected answer (stat err = %v), want nothing written", rerr)
	}
}

// TestRunReasksForAStrayWord: an answer whose only fault is a
// bare word where a separator belongs ("invalid character 'c' after object
// key:value pair") earns the one re-ask, and the corrected answer is the run's
// verdict when it carries every other word and finding of the first. No repair
// can say what the word was, so none drops it; the word is left out of the
// comparison and nothing else is.
func TestRunReasksForAStrayWord(t *testing.T) {
	const corrected = `{"score":0.5,"verdict":"request_changes","summary":"one major","findings":[{"severity":"major","path":"a.go","line":1,"title":"first","detail":"one"}]}`
	const first = `{"score":0.5,"verdict":"request_changes","summary":"one major" c,"findings":[{"severity":"major","path":"a.go","line":1,"title":"first","detail":"one"}]}` + "\n"
	want, werr := verdict.Parse([]byte(corrected))
	if werr != nil {
		t.Fatalf("corrected text does not parse: %v", werr)
	}
	wantJSON, err := json.Marshal(want)
	if err != nil {
		t.Fatalf("marshal corrected verdict: %v", err)
	}
	dir := t.TempDir() // the backend's cwd, where the stub records its runs
	rawDir := t.TempDir()

	var res *verdict.Result
	stderr := captureStderr(t, func() {
		res, err = Run(context.Background(), []string{stubPath, "reask-stray-word"}, dir, "the original prompt", nil, Options{RawDir: rawDir})
	})
	if err != nil {
		t.Fatalf("Run: %v", err)
	}
	gotJSON, err := json.Marshal(res)
	if err != nil {
		t.Fatalf("marshal verdict: %v", err)
	}
	if !bytes.Equal(gotJSON, wantJSON) {
		t.Errorf("verdict = %s, want the corrected text's %s", gotJSON, wantJSON)
	}
	if n := invocationCount(t, dir); n != 2 {
		t.Errorf("backend ran %d times, want 2: the request and exactly one re-ask", n)
	}
	if !strings.Contains(stderr, "re-asked the backend once") {
		t.Errorf("stderr = %q, want the re-ask announced", stderr)
	}
	saved, rerr := os.ReadFile(filepath.Join(rawDir, rawStdoutFile))
	if rerr != nil {
		t.Fatalf("the answer om could not read was not saved: %v", rerr)
	}
	if string(saved) != first {
		t.Errorf("saved = %q, want the first answer %q", saved, first)
	}
}

// TestRunReasksForAStrayWordFromAnAnswerFile drives the stray-word re-ask
// through Run on a multi-finding answer: a bare letter after a key:value pair.
// The re-ask returns the well-formed twin, so the verdict must be the one that
// twin parses to, the re-ask must be announced, and the first answer's bytes
// must be saved whole. The fixture is synthetic: it has the shape of a stray
// word, not a copy of any answer the landing worker rejected. The answer that
// did fail the review is testdata/saved-answer, covered by
// TestRunRepairsInnerQuotesInASavedAnswer.
func TestRunReasksForAStrayWordFromAnAnswerFile(t *testing.T) {
	rawPath := filepath.Join("testdata", "stray-word", "raw.txt")
	wellformedPath := filepath.Join("testdata", "stray-word", "wellformed.txt")
	absRaw, err := filepath.Abs(rawPath)
	if err != nil {
		t.Fatalf("abs %s: %v", rawPath, err)
	}
	absWellformed, err := filepath.Abs(wellformedPath)
	if err != nil {
		t.Fatalf("abs %s: %v", wellformedPath, err)
	}
	raw, err := os.ReadFile(rawPath)
	if err != nil {
		t.Fatalf("read fixture: %v", err)
	}
	wellformed, err := os.ReadFile(wellformedPath)
	if err != nil {
		t.Fatalf("read fixture: %v", err)
	}
	want, werr := verdict.Parse(wellformed)
	if werr != nil {
		t.Fatalf("well-formed twin does not parse: %v", werr)
	}
	wantJSON, err := json.Marshal(want)
	if err != nil {
		t.Fatalf("marshal well-formed verdict: %v", err)
	}
	dir := t.TempDir() // the backend's cwd, where the stub records its runs
	rawDir := t.TempDir()

	var res *verdict.Result
	stderr := captureStderr(t, func() {
		res, err = Run(context.Background(), []string{stubPath, "file-answers", absRaw, absWellformed}, dir, "the original prompt", nil, Options{RawDir: rawDir})
	})
	if err != nil {
		t.Fatalf("Run: %v", err)
	}
	gotJSON, err := json.Marshal(res)
	if err != nil {
		t.Fatalf("marshal verdict: %v", err)
	}
	if !bytes.Equal(gotJSON, wantJSON) {
		t.Errorf("verdict = %s, want the well-formed answer's %s", gotJSON, wantJSON)
	}
	if n := invocationCount(t, dir); n != 2 {
		t.Errorf("backend ran %d times, want 2: the request and exactly one re-ask", n)
	}
	if !strings.Contains(stderr, "re-asked the backend once") {
		t.Errorf("stderr = %q, want the re-ask announced", stderr)
	}
	saved, rerr := os.ReadFile(filepath.Join(rawDir, rawStdoutFile))
	if rerr != nil {
		t.Fatalf("the answer om could not read was not saved: %v", rerr)
	}
	if !bytes.Equal(saved, raw) {
		t.Errorf("saved answer differs from the raw fixture: got %d bytes, want %d", len(saved), len(raw))
	}
}

// TestRunRefusesAStrayWordReaskThatChangesTheVerdict is the other half of
// this rule: the word the re-ask may leave out is the only thing it may leave
// out. A corrected answer whose score moved is a verdict written from nothing,
// so Run returns the first answer's error and no verdict.
func TestRunRefusesAStrayWordReaskThatChangesTheVerdict(t *testing.T) {
	dir := t.TempDir() // the backend's cwd, where the stub records its runs
	rawDir := t.TempDir()

	var res *verdict.Result
	var err error
	stderr := captureStderr(t, func() {
		res, err = Run(context.Background(), []string{stubPath, "reask-stray-word-changes-score"}, dir, "the original prompt", nil, Options{RawDir: rawDir})
	})
	if err == nil {
		t.Fatalf("Run returned verdict %+v, want no verdict: the corrected score differs", res)
	}
	if !strings.Contains(err.Error(), "invalid character 'c' after object key:value pair") {
		t.Errorf("err = %v, want the first answer's error", err)
	}
	if !strings.Contains(stderr, "the corrected answer does not carry the first answer's words") {
		t.Errorf("stderr = %q, want the refused re-ask named", stderr)
	}
	if n := invocationCount(t, dir); n != 2 {
		t.Errorf("backend ran %d times, want 2: the request and exactly one re-ask", n)
	}
}

// TestRunDoesNotReaskATruncatedAnswer covers the truncated answer, at every
// place a cut can fall: inside the whole answer, inside the object extracted
// from prose, inside a findings array that closed with the object's brace
// instead of its bracket, and inside a string literal. The stub would answer
// a re-ask with a complete approve, which is exactly the hazard — the request
// carries the cut-off text and nothing of the diff, so that approve would be
// a verdict written from nothing. Run reports the answer's execution error
// (the caller's non-zero exit) after exactly one spawn, and leaves the
// truncated bytes on disk under the raw-stdout name.
//
// The findings-array row is the one the whole-answer offset check missed: its
// braces balance, so extraction finds an object, and the cut is visible only
// at the object's own last byte.
func TestRunDoesNotReaskATruncatedAnswer(t *testing.T) {
	cases := []struct {
		mode string
		cut  string // what the answer is cut in, for the test name
		want string // the backend's output exactly as Run received it
	}{
		{
			"reask-truncated", "string",
			`{"verdict":"request_changes","summary":"auth bypass in login","findings":[{"severity":"critical","path":"auth.go","line":42,"title":"bypass","detail":"the session check is skipped when the header is absent`,
		},
		{
			"truncated-object", "object",
			`{"score":0.5,"verdict":"request_changes","summary":"two majors","findings":[{"severity":"major","path":"a.go","line":1,"title":"first","detail":"one"}`,
		},
		{
			"unterminated", "prose",
			"Here is my verdict:\n" + `{"score":0.9,"verdict":"approve","summary":"unterminated","findings":[]` + "\n",
		},
		{
			"truncated-array-in-findings", "array",
			`{"score":0.5,"verdict":"request_changes","summary":"two majors","findings":[{"severity":"major","path":"a.go","line":1,"title":"first","detail":"one"}}`,
		},
	}
	for _, tc := range cases {
		t.Run(tc.cut, func(t *testing.T) {
			dir := t.TempDir() // the backend's cwd, where the stub records its runs
			rawDir := t.TempDir()

			var res *verdict.Result
			var err error
			stderr := captureStderr(t, func() {
				res, err = Run(context.Background(), []string{stubPath, tc.mode}, dir, "prompt", nil, Options{RawDir: rawDir})
			})
			if res != nil {
				t.Fatalf("verdict = %+v, want none: a truncated answer is not a verdict", res)
			}
			if err == nil {
				t.Fatal("Run error = nil, want the truncated answer's execution error")
			}
			for _, want := range []string{"malformed output", rawStdoutFile} {
				if !strings.Contains(err.Error(), want) {
					t.Errorf("Run error = %v, want it to contain %q", err, want)
				}
			}
			if n := invocationCount(t, dir); n != 1 {
				t.Errorf("backend ran %d times, want 1: a truncated answer earns no re-ask", n)
			}
			if strings.Contains(stderr, "om: re-ask for the verdict:") {
				t.Errorf("stderr = %q, want no re-ask announced", stderr)
			}
			saved, rerr := os.ReadFile(filepath.Join(rawDir, rawStdoutFile))
			if rerr != nil {
				t.Fatalf("the truncated answer was not saved: %v", rerr)
			}
			if string(saved) != tc.want {
				t.Errorf("saved = %q, want the backend's truncated answer %q", saved, tc.want)
			}
			if _, rerr := os.ReadFile(filepath.Join(rawDir, rawReaskFile)); !os.IsNotExist(rerr) {
				t.Errorf("re-ask artifact stat err = %v, want nothing written: no re-ask happened", rerr)
			}
		})
	}
}

// TestRunDoesNotReaskAnAnswerWithNoDocument covers the second hole: an
// answer that holds no single document — prose only, or two documents — is
// not re-asked. The request carries no diff, so an answer to it could only be
// invented, and the same-words guard refuses any answer that came back;
// spending the spawn buys nothing. Run returns the no-verdict error after
// exactly one call and fabricates no verdict from either shape.
func TestRunDoesNotReaskAnAnswerWithNoDocument(t *testing.T) {
	cases := []struct {
		mode string
		want string // the backend's output exactly as Run received it
	}{
		{"malformed", "I reviewed the change and it looks pretty good overall!\n"},
		{"two-objects", `{"score":0.9,"verdict":"approve","summary":"first","findings":[]}` + "\n\n" +
			`{"score":0.2,"verdict":"request_changes","summary":"second","findings":[]}` + "\n"},
	}
	for _, tc := range cases {
		t.Run(tc.mode, func(t *testing.T) {
			dir := t.TempDir() // the backend's cwd, where the stub records its runs
			rawDir := t.TempDir()

			var res *verdict.Result
			var err error
			stderr := captureStderr(t, func() {
				res, err = Run(context.Background(), []string{stubPath, tc.mode}, dir, "prompt", nil, Options{RawDir: rawDir})
			})
			if res != nil {
				t.Fatalf("verdict = %+v, want none: the answer holds no document to correct", res)
			}
			if err == nil || !strings.Contains(err.Error(), "malformed output") {
				t.Fatalf("Run error = %v, want the no-verdict error", err)
			}
			if n := invocationCount(t, dir); n != 1 {
				t.Errorf("backend ran %d times, want 1: an answer with no document earns no re-ask", n)
			}
			if strings.Contains(stderr, "om: re-ask for the verdict:") {
				t.Errorf("stderr = %q, want no re-ask announced", stderr)
			}
			saved, rerr := os.ReadFile(filepath.Join(rawDir, rawStdoutFile))
			if rerr != nil {
				t.Fatalf("the answer was not saved: %v", rerr)
			}
			if string(saved) != tc.want {
				t.Errorf("saved = %q, want the backend's own output %q", saved, tc.want)
			}
			if _, rerr := os.ReadFile(filepath.Join(rawDir, rawReaskFile)); !os.IsNotExist(rerr) {
				t.Errorf("re-ask artifact stat err = %v, want nothing written: no re-ask happened", rerr)
			}
		})
	}
}

// TestRunReaskKeepsOnlyTheFirstAnswersWords is the second acceptance and
// its second guard. A first answer whose text is complete and mispunctuated in
// a way the repair cannot place is re-asked; the corrected answer is taken
// only when it carries the same words with the punctuation fixed. An answer
// that adds a score or a finding the first lacked is a different verdict, and
// the run keeps the first answer's error instead — in the stub's refusal modes
// the second answer would otherwise be a clean, valid request_changes that om
// had no basis for accepting.
//
// On a refusal the second answer is still left on disk under the re-ask name:
// it is what the operator needs to see what the backend tried to pass off, and
// the run's error names only the first answer's bytes.
func TestRunReaskKeepsOnlyTheFirstAnswersWords(t *testing.T) {
	cases := []struct {
		mode    string
		refused bool
	}{
		{"reask-stray-bracket", false},
		{"reask-adds-score", true},
		{"reask-adds-finding", true},
	}
	for _, tc := range cases {
		t.Run(tc.mode, func(t *testing.T) {
			dir := t.TempDir() // the backend's cwd, where the stub records its runs
			rawDir := t.TempDir()

			var res *verdict.Result
			var err error
			stderr := captureStderr(t, func() {
				res, err = Run(context.Background(), []string{stubPath, tc.mode}, dir, "prompt", nil, Options{RawDir: rawDir})
			})
			if n := invocationCount(t, dir); n != 2 {
				t.Fatalf("backend ran %d times, want 2: the request and its one re-ask", n)
			}
			if !tc.refused {
				if err != nil {
					t.Fatalf("Run: %v", err)
				}
				if res.Verdict != verdict.RequestChanges || res.Score != 0.5 {
					t.Errorf("verdict = %q at %v, want the first answer's request_changes at 0.5", res.Verdict, res.Score)
				}
				if !strings.Contains(stderr, "re-asked the backend once") {
					t.Errorf("stderr = %q, want the re-ask announced", stderr)
				}
				if _, rerr := os.ReadFile(filepath.Join(rawDir, rawReaskFile)); !os.IsNotExist(rerr) {
					t.Errorf("re-ask bytes saved for an accepted answer (stat err = %v), want nothing written", rerr)
				}
				return
			}
			if res != nil {
				t.Errorf("verdict = %+v, want none: the corrected answer is not the reviewer's", res)
			}
			if err == nil || !strings.Contains(err.Error(), "malformed output") || !strings.Contains(err.Error(), rawStdoutFile) {
				t.Fatalf("Run error = %v, want the first answer's malformed-output error naming its bytes", err)
			}
			if !strings.Contains(stderr, "does not carry the first answer's words") {
				t.Errorf("stderr = %q, want the refusal announced", stderr)
			}
			if strings.Contains(stderr, "re-asked the backend once") {
				t.Errorf("stderr = %q, want no accepted verdict announced", stderr)
			}
			saved, rerr := os.ReadFile(filepath.Join(rawDir, rawReaskFile))
			if rerr != nil {
				t.Fatalf("the refused answer was not saved: %v", rerr)
			}
			if !strings.Contains(string(saved), `"verdict":"request_changes"`) {
				t.Errorf("saved re-ask = %q, want the refused corrected answer", saved)
			}
		})
	}
}

// TestRunReasksAProseWrappedAnswer pins the fix for the review's major
// finding: a first answer wearing prose around its document is one om can
// re-ask. The re-ask prompt asks for the bare document, so the corrected
// answer is the document alone — and om compares it against the document it
// extracted from the prose, not against the prose as well, which would refuse
// every such answer and spend the spawn for nothing.
//
// The refusal modes are the same shape as the words guard's: the corrected
// answer carries one thing the reviewer never wrote — a finding, a severity,
// a score — and the run reports the first answer's error instead.
func TestRunReasksAProseWrappedAnswer(t *testing.T) {
	cases := []struct {
		mode    string
		refused string // the refusal to read on stderr, "" when it is accepted
		wrapped bool   // the corrected answer keeps prose, so om saves it as the extraction artifact
	}{
		{"reask-prose", "", false},
		{"reask-prose-keeps-prose", "", true},
		{"reask-prose-adds-finding", "does not carry the first answer's words", false},
		{"reask-prose-changes-severity", "does not carry the first answer's words", false},
		{"reask-prose-changes-score", "does not carry the first answer's words", false},
	}
	for _, tc := range cases {
		t.Run(tc.mode, func(t *testing.T) {
			dir := t.TempDir() // the backend's cwd, where the stub records its runs
			rawDir := t.TempDir()

			var res *verdict.Result
			var err error
			stderr := captureStderr(t, func() {
				res, err = Run(context.Background(), []string{stubPath, tc.mode}, dir, "prompt", nil, Options{RawDir: rawDir})
			})
			if n := invocationCount(t, dir); n != 2 {
				t.Fatalf("backend ran %d times, want 2: the request and its one re-ask", n)
			}
			second := readRequest(t, dir, 2)
			if !strings.Contains(second, `"score":0.5`) {
				t.Errorf("re-ask = %q, want it to carry the document om could not read", second)
			}
			if tc.refused == "" {
				if err != nil {
					t.Fatalf("Run: %v", err)
				}
				if res.Verdict != verdict.RequestChanges || res.Score != 0.5 || len(res.Findings) != 1 {
					t.Errorf("verdict = %q at %v with %d findings, want the first answer's request_changes at 0.5 with one major", res.Verdict, res.Score, len(res.Findings))
				}
				if !strings.Contains(stderr, "re-asked the backend once") {
					t.Errorf("stderr = %q, want the re-ask announced", stderr)
				}
				// An answer om had to unwrap is saved under the re-ask name
				// like any other extracted answer; a bare one leaves nothing.
				saved, rerr := os.ReadFile(filepath.Join(rawDir, rawReaskFile))
				switch {
				case !tc.wrapped && !os.IsNotExist(rerr):
					t.Errorf("re-ask bytes saved for a bare accepted answer (stat err = %v), want nothing written", rerr)
				case tc.wrapped && (rerr != nil || !strings.Contains(string(saved), "Hope that helps")):
					t.Errorf("saved re-ask = %q, %v; want the wrapped corrected answer", saved, rerr)
				}
				return
			}
			if res != nil {
				t.Errorf("verdict = %+v, want none: the corrected answer is not the reviewer's", res)
			}
			if err == nil || !strings.Contains(err.Error(), "malformed output") || !strings.Contains(err.Error(), rawStdoutFile) {
				t.Fatalf("Run error = %v, want the first answer's malformed-output error naming its bytes", err)
			}
			if !strings.Contains(stderr, tc.refused) {
				t.Errorf("stderr = %q, want the refusal %q", stderr, tc.refused)
			}
			if strings.Contains(stderr, "re-asked the backend once") {
				t.Errorf("stderr = %q, want no accepted verdict announced", stderr)
			}
			if _, rerr := os.ReadFile(filepath.Join(rawDir, rawReaskFile)); rerr != nil {
				t.Errorf("the refused answer was not saved: %v", rerr)
			}
		})
	}
}

// TestRunRefusesARegroupedCorrectedAnswer pins the structural half of the
// guard. The corrected answer carries the first answer's words exactly — the
// closing brace of the first finding moved after the second one's members, so
// two findings become one — and is a different review for all that. The
// corrected answer must carry the same number of findings with
// the same severities, or the run keeps no verdict.
func TestRunRefusesARegroupedCorrectedAnswer(t *testing.T) {
	dir := t.TempDir() // the backend's cwd, where the stub records its runs
	rawDir := t.TempDir()

	var res *verdict.Result
	var err error
	stderr := captureStderr(t, func() {
		res, err = Run(context.Background(), []string{stubPath, "reask-regroups-findings"}, dir, "prompt", nil, Options{RawDir: rawDir})
	})
	if n := invocationCount(t, dir); n != 2 {
		t.Fatalf("backend ran %d times, want 2: the request and its one re-ask", n)
	}
	if res != nil {
		t.Fatalf("verdict = %+v, want none: a regrouped findings array is not the reviewer's", res)
	}
	if err == nil || !strings.Contains(err.Error(), "malformed output") {
		t.Fatalf("Run error = %v, want the first answer's malformed-output error", err)
	}
	if !strings.Contains(stderr, "does not carry the first answer's findings") {
		t.Errorf("stderr = %q, want the regrouped answer refused on its findings", stderr)
	}
	if strings.Contains(stderr, "re-asked the backend once") {
		t.Errorf("stderr = %q, want no accepted verdict announced", stderr)
	}
	saved, rerr := os.ReadFile(filepath.Join(rawDir, rawReaskFile))
	if rerr != nil {
		t.Fatalf("the refused answer was not saved: %v", rerr)
	}
	if !strings.Contains(string(saved), `"findings":[{"severity":"major"`) {
		t.Errorf("saved re-ask = %q, want the refused corrected answer", saved)
	}
}

// TestEndedBeforeClosing pins what "the answer stopped before its document
// closed" means. json's offset alone is not it: a stray byte after a complete
// document reports the same last offset a cut does, and a stray opening
// bracket early in the answer leaves its tail open however complete the
// document is. Only a cut — json saying the input ended, or a syntax error on
// the last byte of text that still has a brace or bracket open, or a string
// that never closed — is truncation.
//
// Each row is read the way Run reads it: encoding/json is handed the text and
// whatever error it reports is the one the guard classifies.
func TestEndedBeforeClosing(t *testing.T) {
	cases := []struct {
		name string
		text string
		want bool
	}{
		{"object cut off", `{"score":0.5`, true},
		{"findings array closed with the object's brace", `{"score":0.5,"findings":[{"severity":"major"}}`, true},
		{"string cut off", `{"summary":"two`, true},
		{"trailing comma at the end", `{"score":0.5,`, true},
		{"complete", `{"score":0.5}`, false},
		{"trailing whitespace", "{\"score\":0.5}  \t", false},
		{"trailing newline", "{\"score\":0.5}\n", false},
		{"stray byte after the document", `{"score":0.5}x`, false},
		{"stray closing brace after the document", `{"score":0.5}}`, false},
		{"stray closing bracket after the document", `{"score":0.5}]`, false},
		{"stray opening bracket before the document", `{[ "score":0.5}`, false},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			var v any
			err := json.Unmarshal([]byte(tc.text), &v)
			if got := endedBeforeClosing(err, tc.text); got != tc.want {
				t.Errorf("endedBeforeClosing(%q) with %v = %v, want %v", tc.text, err, got, tc.want)
			}
		})
	}
}

// TestSameWords pins the guard that decides a corrected answer is the first
// answer's document. Only punctuation and whitespace may differ: any word of
// its own — an added finding, a changed score, a severity swapped — is a
// different verdict, and the re-ask is refused. The comparison is
// the text with punctuation removed, in order, so a reordered answer is
// refused too: the guard errs toward reporting the reviewer's own error.
func TestSameWords(t *testing.T) {
	cases := []struct {
		name string
		a, b string
		want bool
	}{
		{"identical", `{"score":0.5,"verdict":"request_changes"}`, `{"score":0.5,"verdict":"request_changes"}`, true},
		{"whitespace and punctuation", `{"a":1,"b":2}`, "{ \"a\" : 1 ,\n \"b\" : 2 }", true},
		{"members reordered", `{"a":1,"b":2}`, `{"b":2,"a":1}`, false},
		{"punctuation outside a document", `{"summary":"one,two"}`, `summary:one,two`, true},
		{"unicode words with different spacing", "été approuvé", "  été\tapprouvé ", true},
		{"empty answers", "", "", true},
		{"no words at all", `,{}[]:"`, ``, true},
		{"extra word", `{"a":1}`, `{"a":1,"b":2}`, false},
		{"missing word", `{"a":1,"b":2}`, `{"a":1}`, false},
		{"changed score", `"score":0.5`, `"score":0.9`, false},
		{"changed severity", `"severity":"major"`, `"severity":"minor"`, false},
		{"changed case", "Approve", "approve", false},
		{"changed unicode word", "été", "hiver", false},
		{"repeated word", "a a", "a", false},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if got := sameWords(tc.a, tc.b); got != tc.want {
				t.Errorf("sameWords(%q, %q) = %v, want %v", tc.a, tc.b, got, tc.want)
			}
			if got := sameWords(tc.b, tc.a); got != tc.want {
				t.Errorf("sameWords(%q, %q) = %v, want %v (the comparison must be symmetric)", tc.b, tc.a, got, tc.want)
			}
		})
	}
}

// TestStripWords pins what "the words" are: whitespace, quotes, braces,
// brackets, commas and colons go, and everything else — digits, other
// punctuation, and every letter — stays. A score that changes or a severity
// that is swapped therefore reads as a different answer.
func TestStripWords(t *testing.T) {
	cases := []struct{ name, in, want string }{
		{"bare document", `{"a": [1,2]}`, "a12"},
		{"whitespace", " a \t b\r\n", "ab"},
		{"json punctuation only", `,{}[]:"`, ""},
		{"other punctuation kept", "a-b.c_d!e", "a-b.c_d!e"},
		{"digits and their point kept", `"score":0.5`, "score0.5"},
		{"unicode letters kept", "café", "café"},
		{"string content kept, its whitespace too", `"summary":"one two"`, "summaryonetwo"},
		{"empty", "", ""},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if got := stripWords(tc.in); got != tc.want {
				t.Errorf("stripWords(%q) = %q, want %q", tc.in, got, tc.want)
			}
		})
	}
}

// TestRunReaskThatAlsoFailsReturnsTheFirstError: the re-ask is one attempt,
// not a retry loop. A second answer that yields no verdict either ends the
// run with the error the first answer earned — the existing no-verdict error,
// which keeps naming the first answer's bytes — after exactly two runs, with
// both answers on disk under names of their own so an operator can read what
// the second one said.
func TestRunReaskThatAlsoFailsReturnsTheFirstError(t *testing.T) {
	const unreadable = `{"score":0.9,"verdict":approve,"summary":"ok","findings":[]}` + "\n"
	const prose = "I reviewed the change and it looks pretty good overall!\n"
	dir := t.TempDir()
	rawDir := t.TempDir()

	var res *verdict.Result
	var err error
	stderr := captureStderr(t, func() {
		res, err = Run(context.Background(), []string{stubPath, "reask-fails"}, dir, "prompt", nil, Options{RawDir: rawDir})
	})
	if res != nil {
		t.Errorf("verdict = %+v, want none", res)
	}
	if err == nil || !strings.Contains(err.Error(), "malformed output") {
		t.Fatalf("Run error = %v, want the first answer's malformed-output error", err)
	}
	if !strings.Contains(err.Error(), rawStdoutFile) {
		t.Errorf("Run error = %v, want it to still name the first answer's bytes", err)
	}
	if n := invocationCount(t, dir); n != 2 {
		t.Errorf("backend ran %d times, want 2: one re-ask, never a loop", n)
	}
	for file, want := range map[string]string{rawStdoutFile: unreadable, rawReaskFile: prose} {
		saved, rerr := os.ReadFile(filepath.Join(rawDir, file))
		if rerr != nil {
			t.Fatalf("%s not persisted: %v", file, rerr)
		}
		if string(saved) != want {
			t.Errorf("%s = %q, want the answer that yielded no verdict %q", file, saved, want)
		}
	}
	if !strings.Contains(stderr, "the corrected answer yielded no verdict either") {
		t.Errorf("stderr = %q, want the second failure reported beside the first", stderr)
	}
}

// TestRunReaskSpawnFailureReturnsTheFirstError covers the re-ask's third
// outcome, and the one nothing else can reach: the second spawn never
// happens. The stub answers with one complete-looking object the repair
// cannot fix — the shape that earns a re-ask — and then deletes
// itself, so om's re-ask fails at exec. That is not a second answer that was
// read and rejected — nothing was asked — and it earns no retry either: the
// run ends with the first answer's error after exactly one attempt at the
// re-ask.
//
// Telling the two apart is the point of the test, because they look alike
// from outside: both leave the reviewer with no verdict and the same first
// answer's bytes on disk. A spawn failure says so on stderr and leaves no
// re-ask artifact, since no second answer exists to save; a re-ask that ran
// and answered badly says the corrected answer yielded no verdict either and
// leaves both answers behind.
func TestRunReaskSpawnFailureReturnsTheFirstError(t *testing.T) {
	const unreadable = `{"score":0.9,"verdict":approve,"summary":"ok","findings":[]}` + "\n"
	dir := t.TempDir() // the backend's cwd, where the stub records its runs
	rawDir := t.TempDir()
	stubCopy := deletingStub(t)

	var res *verdict.Result
	var err error
	stderr := captureStderr(t, func() {
		res, err = Run(context.Background(), []string{stubCopy, "reask-spawn-fail"}, dir, "prompt", nil, Options{RawDir: rawDir})
	})
	if res != nil {
		t.Errorf("verdict = %+v, want none", res)
	}
	if err == nil || !strings.Contains(err.Error(), "malformed output") {
		t.Fatalf("Run error = %v, want the first answer's malformed-output error", err)
	}
	if !strings.Contains(err.Error(), rawStdoutFile) {
		t.Errorf("Run error = %v, want it to still name the first answer's bytes", err)
	}
	// Exactly one re-ask was attempted, and it is reported as the spawn's
	// own failure: a spawn error names the program it could not start, where
	// an answer om read names that answer's bytes.
	const announce = "om: re-ask for the verdict:"
	if got := strings.Count(stderr, announce); got != 1 {
		t.Errorf("stderr = %q, re-ask attempts = %d, want exactly 1", stderr, got)
	}
	if want := announce + " backend: " + stubCopy + ":"; !strings.Contains(stderr, want) {
		t.Errorf("stderr = %q, want the re-ask's spawn failure naming %s", stderr, stubCopy)
	}
	if !strings.Contains(stderr, "no such file or directory") {
		t.Errorf("stderr = %q, want the failed spawn's cause", stderr)
	}
	// ...and not as a second answer that was read and rejected.
	if strings.Contains(stderr, "yielded no verdict either") {
		t.Errorf("stderr = %q, want the spawn failure reported as itself, not as a bad second answer", stderr)
	}
	if n := invocationCount(t, dir); n != 1 {
		t.Errorf("backend ran %d times, want 1: the re-ask never spawned", n)
	}
	if _, rerr := os.ReadFile(filepath.Join(rawDir, rawReaskFile)); !os.IsNotExist(rerr) {
		t.Errorf("re-ask artifact stat err = %v, want nothing written: no re-ask answer exists", rerr)
	}
	saved, rerr := os.ReadFile(filepath.Join(rawDir, rawStdoutFile))
	if rerr != nil {
		t.Fatalf("the answer om could not read was not saved: %v", rerr)
	}
	if string(saved) != unreadable {
		t.Errorf("saved = %q, want the first answer %q", saved, unreadable)
	}
}

// deletingStub returns a copy of the stub binary that only this test owns.
// The reask-spawn-fail stub removes the executable it was started from, and
// TestMain builds one binary for the whole package — a test deleting that one
// would take every test after it with it.
func deletingStub(t *testing.T) string {
	t.Helper()
	exe, err := os.ReadFile(stubPath)
	if err != nil {
		t.Fatalf("read stub: %v", err)
	}
	own := filepath.Join(t.TempDir(), "stub")
	if err := os.WriteFile(own, exe, 0o755); err != nil {
		t.Fatalf("write stub copy: %v", err)
	}
	return own
}

// invocationCount reads back how many times the stub recorded running in dir.
func invocationCount(t *testing.T, dir string) int {
	t.Helper()
	data, err := os.ReadFile(filepath.Join(dir, "stub-invocations"))
	if err != nil {
		t.Fatalf("stub invocation count: %v", err)
	}
	n, err := strconv.Atoi(strings.TrimSpace(string(data)))
	if err != nil {
		t.Fatalf("stub invocation count = %q: %v", data, err)
	}
	return n
}

// readRequest returns the prompt the stub was given on its nth run.
func readRequest(t *testing.T, dir string, n int) string {
	t.Helper()
	data, err := os.ReadFile(filepath.Join(dir, fmt.Sprintf("request-%d", n)))
	if err != nil {
		t.Fatalf("request %d: %v", n, err)
	}
	return string(data)
}

// TestRunRepairLeavesOtherSyntaxErrors: the repair is for the punctuation
// shapes and nothing else. A document that is not JSON for another reason is
// reported exactly as it was before the repair existed — the parse error from
// the strict attempt, the object located, the bytes saved — and no repair is
// claimed on stderr.
func TestRunRepairLeavesOtherSyntaxErrors(t *testing.T) {
	dir := t.TempDir()

	var err error
	stderr := captureStderr(t, func() {
		_, err = Run(context.Background(), []string{stubPath, "unquoted-value"}, t.TempDir(), "prompt", nil, Options{RawDir: dir})
	})
	if err == nil || !strings.Contains(err.Error(), "invalid character 'a' looking for beginning of value") {
		t.Fatalf("Run error = %v, want the original parse error", err)
	}
	if !strings.Contains(err.Error(), "object at bytes [") {
		t.Errorf("Run error = %v, want the object located as it is today", err)
	}
	if strings.Contains(stderr, "repaired verdict") {
		t.Errorf("stderr = %q, want no repair claimed", stderr)
	}
	if _, rerr := os.ReadFile(filepath.Join(dir, rawStdoutFile)); rerr != nil {
		t.Errorf("raw stdout not persisted (%v), want the bytes saved", rerr)
	}
}

// TestRunBareVerdictIsNotWarned pins the other half: a backend
// that answers with bare JSON keeps its silent, unremarkable path. The
// warning and the saved file exist to make a loosening visible, so neither
// may appear when nothing was loosened.
func TestRunBareVerdictIsNotWarned(t *testing.T) {
	dir := t.TempDir()

	var err error
	stderr := captureStderr(t, func() {
		_, err = Run(context.Background(), []string{stubPath, "good"}, t.TempDir(), "prompt", nil, Options{RawDir: dir})
	})
	if err != nil {
		t.Fatalf("Run: %v", err)
	}
	if stderr != "" {
		t.Errorf("stderr = %q, want nothing for a bare verdict", stderr)
	}
	if _, err := os.Stat(filepath.Join(dir, rawStdoutFile)); !os.IsNotExist(err) {
		t.Errorf("raw stdout persisted for a bare verdict (stat err = %v), want it left alone", err)
	}
}

// TestRunUnparseableOutputIsPersisted covers a run whose verdict
// does not parse, after unfencing and extraction have had their say, leaves
// the backend's output on disk and names it — path and byte length — in the
// error and on stderr. The file exists to make an unreadable answer
// inspectable; discarding it on exactly the run where the operator needs
// the bytes was the gap.
//
// All three output shapes are here because "parse failure" has two paths in
// Run: no single object at all (malformed, two-objects) and exactly one
// object that fails to parse (unquoted-value). Both must write. The
// trailing-comma shape the failures actually had no longer
// reaches this path at all: om repairs it and the run succeeds.
func TestRunUnparseableOutputIsPersisted(t *testing.T) {
	// want is the backend's output exactly as Run received it.
	cases := []struct {
		mode string
		want string
	}{
		{"malformed", "I reviewed the change and it looks pretty good overall!\n"},
		{"two-objects", `{"score":0.9,"verdict":"approve","summary":"first","findings":[]}` + "\n\n" +
			`{"score":0.2,"verdict":"request_changes","summary":"second","findings":[]}` + "\n"},
		{"unquoted-value", `{"score":0.9,"verdict":approve,"summary":"ok","findings":[]}` + "\n"},
	}
	for _, tc := range cases {
		t.Run(tc.mode, func(t *testing.T) {
			dir := t.TempDir() // where this run's backend-output artifacts go

			var err error
			stderr := captureStderr(t, func() {
				_, err = Run(context.Background(), []string{stubPath, tc.mode}, t.TempDir(), "prompt", nil, Options{RawDir: dir})
			})
			if err == nil || !strings.Contains(err.Error(), "malformed output") {
				t.Fatalf("Run error = %v, want a malformed-output error", err)
			}
			saved, rerr := os.ReadFile(filepath.Join(dir, rawStdoutFile))
			if rerr != nil {
				t.Fatalf("raw stdout not persisted: %v", rerr)
			}
			if string(saved) != tc.want {
				t.Errorf("saved = %q, want the backend's own output %q", saved, tc.want)
			}
			where := fmt.Sprintf("%d bytes at %s", len(tc.want), filepath.Join(dir, rawStdoutFile))
			if !strings.Contains(err.Error(), where) {
				t.Errorf("Run error = %v, want it to contain %q", err, where)
			}
			if !strings.Contains(stderr, filepath.Join(dir, rawStdoutFile)) ||
				!strings.Contains(stderr, fmt.Sprintf("(%d bytes)", len(tc.want))) {
				t.Errorf("stderr = %q, want it to name the saved file and its %d bytes", stderr, len(tc.want))
			}
		})
	}
}

// TestRunUnparseableOutputWriteFailureKeepsParseError: the saved copy is a
// diagnostic, so a write that cannot happen must not turn a parse failure
// into an I/O failure. The attacker-planted symlink is the same guard the
// extraction path is tested with; here it proves the error om returns (and
// the exit code built on it) is the parse error either way, with the failed
// save reported as one stderr line beside it.
func TestRunUnparseableOutputWriteFailureKeepsParseError(t *testing.T) {
	dir := t.TempDir()

	outside := filepath.Join(t.TempDir(), "attacker-chosen")
	if err := os.WriteFile(outside, []byte("before"), 0o600); err != nil {
		t.Fatalf("write file outside the temp dir: %v", err)
	}
	if err := os.Symlink(outside, filepath.Join(dir, rawStdoutFile)); err != nil {
		t.Skipf("symlinks unavailable: %v", err)
	}

	var err error
	stderr := captureStderr(t, func() {
		_, err = Run(context.Background(), []string{stubPath, "unquoted-value"}, t.TempDir(), "prompt", nil, Options{RawDir: dir})
	})
	if err == nil || !strings.Contains(err.Error(), "invalid character 'a' looking for beginning of value") {
		t.Fatalf("Run error = %v, want the parse error unchanged by the failed write", err)
	}
	if !strings.Contains(stderr, "om: saving backend output to") {
		t.Errorf("stderr = %q, want the failed save reported", stderr)
	}
	got, rerr := os.ReadFile(outside)
	if rerr != nil {
		t.Fatalf("read file outside the temp dir: %v", rerr)
	}
	if string(got) != "before" {
		t.Errorf("file outside the temp dir = %q, want it untouched", got)
	}
}

// TestRunPersistedRawStdoutDoesNotFollowSymlinks drives the guard on the
// saved diagnostic: the name is fixed and the directory is shared, so
// another user on the machine can plant it as a symlink to a file of the
// operator's. The review still succeeds — the file is a diagnostic — but
// nothing outside the temp directory is written.
func TestRunPersistedRawStdoutDoesNotFollowSymlinks(t *testing.T) {
	dir := t.TempDir()

	outside := filepath.Join(t.TempDir(), "attacker-chosen")
	if err := os.WriteFile(outside, []byte("before"), 0o600); err != nil {
		t.Fatalf("write file outside the temp dir: %v", err)
	}
	if err := os.Symlink(outside, filepath.Join(dir, rawStdoutFile)); err != nil {
		t.Skipf("symlinks unavailable: %v", err)
	}

	var res *verdict.Result
	var err error
	stderr := captureStderr(t, func() {
		res, err = Run(context.Background(), []string{stubPath, "preamble"}, t.TempDir(), "prompt", nil, Options{RawDir: dir})
	})
	if err != nil || res == nil {
		t.Fatalf("Run = %+v, %v; want the verdict extracted from prose", res, err)
	}
	if !strings.Contains(stderr, "om: saving backend output to") {
		t.Errorf("stderr = %q, want the failed save reported", stderr)
	}
	got, err := os.ReadFile(outside)
	if err != nil {
		t.Fatalf("read file outside the temp dir: %v", err)
	}
	if string(got) != "before" {
		t.Errorf("file outside the temp dir = %q, want it untouched", got)
	}
}

// TestReadVerdictFillsAnUnclassifiedPriorFinding covers the fill at the call
// site: a classification that leaves a given id out yields a verdict with
// that id unresolved, and readVerdict names it on stderr.
func TestReadVerdictFillsAnUnclassifiedPriorFinding(t *testing.T) {
	out := `{"score":0.8,"verdict":"approve","summary":"ok","findings":[],` +
		`"prior_findings":{"resolved":["aaaaaaaaaaaa"],"unresolved":[],"regressed":[]}}`
	var res *verdict.Result
	var err error
	stderr := captureStderr(t, func() {
		res, err = readVerdict("stub", out, t.TempDir(), "backend-out.txt", []string{"aaaaaaaaaaaa", "bbbbbbbbbbbb"})
	})
	if err != nil {
		t.Fatalf("readVerdict with an unclassified prior finding: %v, want a verdict", err)
	}
	if want := []string{"bbbbbbbbbbbb"}; !slices.Equal(res.PriorFindings.Unresolved, want) {
		t.Errorf("Unresolved = %v, want %v", res.PriorFindings.Unresolved, want)
	}
	if want := "om: verdict: prior_findings: 1 given id(s) not classified; recorded as unresolved: bbbbbbbbbbbb\n"; !strings.Contains(stderr, want) {
		t.Errorf("stderr = %q, want it to contain %q", stderr, want)
	}
}

// TestPriorFindingReviewerMembersWarned: warnAcceptedVerdict
// names the prior-finding members the reviewer wrote, in one stderr line, and
// stays silent when it wrote none. Not parallel: captureStderr swaps the
// process-wide os.Stderr.
func TestPriorFindingReviewerMembersWarned(t *testing.T) {
	rawDir := t.TempDir()
	res := &verdict.Result{ReviewerSupplied: []string{"prior_findings_omitted", "prior_findings_unknown"}}
	stderr := captureStderr(t, func() {
		warnAcceptedVerdict(rawDir, res, nil, false, "x")
	})
	if want := "om: verdict: the reviewer wrote om's own member(s) prior_findings_omitted, prior_findings_unknown; ignored\n"; stderr != want {
		t.Errorf("stderr = %q, want %q", stderr, want)
	}
	stderr = captureStderr(t, func() {
		warnAcceptedVerdict(rawDir, &verdict.Result{}, nil, false, "x")
	})
	if stderr != "" {
		t.Errorf("stderr = %q, want none when the reviewer wrote no member", stderr)
	}
}

// captureStderr runs fn with os.Stderr pointed at a temp file and returns
// what fn wrote there, since the extraction warning is a side channel Run
// has no writer for.
func captureStderr(t *testing.T, fn func()) string {
	t.Helper()
	f, err := os.CreateTemp(t.TempDir(), "stderr")
	if err != nil {
		t.Fatalf("create stderr file: %v", err)
	}
	defer f.Close()
	old := os.Stderr
	os.Stderr = f
	defer func() { os.Stderr = old }()
	fn()
	if _, err := f.Seek(0, io.SeekStart); err != nil {
		t.Fatalf("seek stderr file: %v", err)
	}
	b, err := io.ReadAll(f)
	if err != nil {
		t.Fatalf("read stderr file: %v", err)
	}
	return string(b)
}

// parseExtractionWarning pulls the byte offsets back out of the warning
// Run prints, so the test asserts the operator's actual index rather than
// a number that happens to line up.
func parseExtractionWarning(t *testing.T, stderr string) (first, last int, ok bool) {
	t.Helper()
	found, err := fmt.Sscanf(stderr, "om: extracted verdict object at bytes [%d,%d) from prose output", &first, &last)
	if err != nil || found != 2 {
		return 0, 0, false
	}
	return first, last, true
}

// TestRunFillsOmittedPriorFindings covers the fill at the call site: a rework
// round whose response carries no prior_findings yields a verdict, the
// classification is filled with every given id unresolved, and Run announces
// the fill on stderr so the tolerance is never silent. Without the
// announcement the reviewer's omission would be invisible; without the fill
// the run would fail on a green tree.
func TestRunFillsOmittedPriorFindings(t *testing.T) {
	priorIDs := []string{"aaaaaaaaaaaa", "bbbbbbbbbbbb"}
	var res *verdict.Result
	stderr := captureStderr(t, func() {
		var err error
		res, err = Run(context.Background(), []string{stubPath, "good"}, t.TempDir(), "prompt", priorIDs, artifacts(t))
		if err != nil {
			t.Fatalf("Run with priorFindingIDs on a response without prior_findings: %v, want a verdict", err)
		}
	})
	if !res.PriorFindingsOmitted {
		t.Error("PriorFindingsOmitted = false, want true")
	}
	if res.PriorFindings == nil {
		t.Fatal("PriorFindings = nil, want the filled classification")
	}
	if want := priorIDs; !slices.Equal(res.PriorFindings.Unresolved, want) {
		t.Errorf("Unresolved = %v, want every given id %v", res.PriorFindings.Unresolved, want)
	}
	if want := "no classification in the response; 2 given id(s) recorded as unresolved"; !strings.Contains(stderr, want) {
		t.Errorf("stderr = %q, want it to contain %q", stderr, want)
	}

	// The same response with no prior ids asked for is round 1: nothing is
	// filled and nothing is announced.
	var plain *verdict.Result
	stderr = captureStderr(t, func() {
		var err error
		plain, err = Run(context.Background(), []string{stubPath, "good"}, t.TempDir(), "prompt", nil, artifacts(t))
		if err != nil {
			t.Fatalf("Run without priorFindingIDs: %v", err)
		}
	})
	if plain.PriorFindings != nil || plain.PriorFindingsOmitted {
		t.Errorf("round 1 result = %+v, want no classification and no fill flagged", plain)
	}
	if strings.Contains(stderr, "prior_findings") {
		t.Errorf("stderr = %q, want no prior_findings notice in round 1", stderr)
	}
}

// TestRunPriorFindingsClassification covers the other half of the
// contract: a classification the backend does write passes through with its
// buckets intact.
func TestRunPriorFindingsClassification(t *testing.T) {
	priorIDs := []string{"aaaaaaaaaaaa", "bbbbbbbbbbbb"}
	res, err := Run(context.Background(), []string{stubPath, "prior-findings"}, t.TempDir(), "prompt", priorIDs, artifacts(t))
	if err != nil {
		t.Fatalf("Run: %v", err)
	}
	if res.PriorFindings == nil {
		t.Fatal("PriorFindings = nil, want populated")
	}
	if len(res.PriorFindings.Resolved) != 1 || len(res.PriorFindings.Unresolved) != 1 {
		t.Errorf("PriorFindings = %+v, want one resolved and one unresolved", res.PriorFindings)
	}
}

// TestRunPriorReask covers the prior re-ask at the call site: with the stub
// backend, a first answer omitting prior_findings is re-asked once for the
// classification alone, keeping its score and findings; a failed request or
// refused answer leaves today's result; a classified answer and a round with
// no prior ids spend one spawn. Not parallel: captureStderr swaps os.Stderr.
func TestRunPriorReask(t *testing.T) {
	priorIDs := []string{"aaaaaaaaaaaa", "bbbbbbbbbbbb"}
	const omitted = `{"score":0.92,"verdict":"approve","summary":"first answer","findings":[{"severity":"info","path":"a.go","line":1,"title":"kept","detail":"d"}]}`
	const resolved = `{"prior_findings":{"resolved":["aaaaaaaaaaaa","bbbbbbbbbbbb"],"unresolved":[],"regressed":[]}}`
	const classified = `{"score":0.92,"verdict":"approve","summary":"first answer","findings":[],"prior_findings":{"resolved":["aaaaaaaaaaaa"],"unresolved":["bbbbbbbbbbbb"],"regressed":[]}}`
	baseline, berr := verdict.ParseWithPriorFindings([]byte(omitted), priorIDs)
	if berr != nil {
		t.Fatalf("baseline: %v", berr)
	}
	for _, tc := range []struct {
		name, first, second, wantStderr string
		ids                             []string
		calls                           int
		used                            bool
	}{
		{"second answer resolves every id", omitted, resolved, "used the second answer's classification", priorIDs, 2, true},
		{"second request fails", omitted, "", "the first result stands", priorIDs, 2, false},
		{"second answer is not JSON", omitted, "not json", "the first result stands", priorIDs, 2, false},
		{"first answer classifies the ids", classified, resolved, "", priorIDs, 1, false},
		{"round with no prior ids", omitted, resolved, "", nil, 1, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			dir := t.TempDir()
			firstPath, secondPath := filepath.Join(dir, "first.json"), filepath.Join(dir, "second.json")
			if err := os.WriteFile(firstPath, []byte(tc.first), 0o644); err != nil {
				t.Fatal(err)
			}
			if tc.second != "" {
				if err := os.WriteFile(secondPath, []byte(tc.second), 0o644); err != nil {
					t.Fatal(err)
				}
			}
			var res *verdict.Result
			var err error
			stderr := captureStderr(t, func() {
				res, err = Run(context.Background(), []string{stubPath, "file-answers", firstPath, secondPath}, dir, "the original prompt", tc.ids, artifacts(t))
			})
			if err != nil {
				t.Fatalf("Run: %v", err)
			}
			if n := invocationCount(t, dir); n != tc.calls {
				t.Errorf("backend ran %d times, want %d", n, tc.calls)
			}
			if !strings.Contains(stderr, tc.wantStderr) {
				t.Errorf("stderr = %q, want it to contain %q", stderr, tc.wantStderr)
			}
			switch {
			case tc.used:
				if res.PriorFindingsOmitted || !slices.Equal(res.PriorFindings.Resolved, priorIDs) || res.Score != 0.92 || res.Summary != "first answer" || len(res.Findings) != 1 || res.Findings[0].Title != "kept" {
					t.Errorf("result = %+v, want every id resolved with the first answer's score and findings", res)
				}
				if got := readRequest(t, dir, 2); got != prompt.PriorFindingsOnly("the original prompt", tc.first, priorIDs) {
					t.Error("second request is not prompt.PriorFindingsOnly")
				}
			case tc.calls == 2:
				if !reflect.DeepEqual(res, baseline) || !slices.Equal(res.PriorFindings.Unresolved, priorIDs) {
					t.Errorf("result = %+v, want today's %+v with every id unresolved", res, baseline)
				}
			default:
				if res.PriorFindingsOmitted || (tc.ids == nil) != (res.PriorFindings == nil) || tc.ids != nil && !slices.Equal(res.PriorFindings.Resolved, []string{"aaaaaaaaaaaa"}) {
					t.Errorf("PriorFindings = %+v, want the first answer's own classification or none", res.PriorFindings)
				}
			}
		})
	}
}

// TestRunUnknownPriorRef covers an unknown ref: a response that
// classifies an id outside the --prior-findings it was given yields a
// verdict instead of an execution error, the id is recorded on the result,
// and Run announces it on stderr. Without the announcement the dropped
// reference would vanish; without the recording the caller could not see it.
func TestRunUnknownPriorRef(t *testing.T) {
	var res *verdict.Result
	stderr := captureStderr(t, func() {
		var err error
		res, err = Run(context.Background(), []string{stubPath, "unknown-prior"}, t.TempDir(), "prompt", []string{"aaaaaaaaaaaa"}, artifacts(t))
		if err != nil {
			t.Fatalf("Run: %v, want a verdict", err)
		}
	})
	if want := []string{"cccccccccccc"}; !slices.Equal(res.UnknownPriorRefs, want) {
		t.Errorf("UnknownPriorRefs = %v, want %v", res.UnknownPriorRefs, want)
	}
	if want := []string{"aaaaaaaaaaaa"}; !slices.Equal(res.PriorFindings.Resolved, want) {
		t.Errorf("Resolved = %v, want only the given id %v", res.PriorFindings.Resolved, want)
	}
	if want := `id "cccccccccccc" is not among the prior findings given`; !strings.Contains(stderr, want) {
		t.Errorf("stderr = %q, want it to contain %q", stderr, want)
	}
}

// TestRunBadOutput covers the malformed-output contract: whatever the
// backend writes, if it is not a single valid verdict document the run is
// an execution error and no verdict is returned. These are the shapes that
// survive the prose tolerance — no document at all, more than one,
// or a document om cannot finish reading — so a looser extraction would
// have to be inventing a verdict to change any of them.
//
// reask says whether the one re-ask is spent on that shape. It is
// spent only on an answer that holds exactly one complete document written
// with the punctuation wrong — unquoted-value here; a document that parsed
// and broke the schema is a content failure, and a second request telling the
// backend its JSON was malformed would be untrue, so the run reports it as it
// always did. An answer with no single document for om to correct (prose
// only, more than one, a stray brace) and an answer that stopped before its
// document closed are not re-asked either: the text is all there is, and
// nothing in it is a document the re-ask could hand back.
func TestRunBadOutput(t *testing.T) {
	cases := []struct {
		mode  string
		want  string
		reask bool
	}{
		{"malformed", "malformed output", false},
		{"two-objects", "malformed output", false},
		{"bracketed-second", "malformed output", false},
		{"unterminated", "malformed output", false},
		{"stray-close", "malformed output", false},
		{"unquoted-value", "malformed output", true},
		{"missing-score", "score is required", false},
		{"bad-enum", `verdict "maybe"`, false},
		{"empty", "malformed output", false},
	}
	for _, tc := range cases {
		t.Run(tc.mode, func(t *testing.T) {
			var res *verdict.Result
			var err error
			stderr := captureStderr(t, func() {
				res, err = Run(context.Background(), []string{stubPath, tc.mode}, t.TempDir(), "prompt", nil, artifacts(t))
			})
			if res != nil {
				t.Errorf("got verdict %+v from %s output, want none", res, tc.mode)
			}
			if err == nil || !strings.Contains(err.Error(), tc.want) {
				t.Errorf("Run error = %v, want containing %q", err, tc.want)
			}
			if got := strings.Contains(stderr, "om: re-ask for the verdict:"); got != tc.reask {
				t.Errorf("stderr = %q, re-ask spent = %v, want %v", stderr, got, tc.reask)
			}
		})
	}
}

func TestRunBackendFailure(t *testing.T) {
	res, err := Run(context.Background(), []string{stubPath, "fail"}, t.TempDir(), "prompt", nil, artifacts(t))
	if res != nil {
		t.Errorf("got verdict %+v from failing backend, want none", res)
	}
	if err == nil || !strings.Contains(err.Error(), "exit status 3") {
		t.Errorf("Run error = %v, want exit status 3", err)
	}
	if !strings.Contains(err.Error(), "model backend exploded") {
		t.Errorf("Run error = %v, want backend stderr included", err)
	}
}

func TestRunExecErrors(t *testing.T) {
	if _, err := Run(context.Background(), nil, t.TempDir(), "prompt", nil, artifacts(t)); err == nil || !strings.Contains(err.Error(), "must name a program") {
		t.Errorf("empty argv error = %v", err)
	}
	if _, err := Run(context.Background(), []string{"/nonexistent/om-backend"}, t.TempDir(), "prompt", nil, artifacts(t)); err == nil {
		t.Error("nonexistent program: want error, got nil")
	}
}

// TestRunRefusesUnconfinedClaudeBackend pins the runtime assertion:
// a claude CLI or wrapper with no --tools allowlist reviews the untrusted
// checkout with its CLI's default tool set, which is how a hand-run review
// came to make Bash calls and write to /tmp. config.Load hardens that away,
// so an argv like this one can only have bypassed config — refusing beats
// reviewing with an unrestricted agent. The program path does not exist, so
// the assertion is also what keeps this from reaching exec: an attempted
// spawn would report "no such file" instead.
func TestRunRefusesUnconfinedClaudeBackend(t *testing.T) {
	for _, argv := range [][]string{
		{"/nonexistent/claude-deepseek-pro", "-p"},
		{"claude", "-p"},
	} {
		res, err := Run(context.Background(), argv, t.TempDir(), "prompt", nil, artifacts(t))
		if res != nil {
			t.Errorf("Run(%v) = %+v, want no verdict", argv, res)
		}
		if err == nil || !strings.Contains(err.Error(), "--tools") {
			t.Errorf("Run(%v) error = %v, want a refusal naming --tools", argv, err)
		}
	}
}

// TestRunRootsBackendInDir pins the working directory at the spawn: the
// reviewer runs in the directory the caller named, not in om's own cwd.
// The stub reads a relative path out of its own working directory — the
// reviewer CLI's Read tool in miniature — and two directories hold the same
// filename with different contents, so a run rooted anywhere but dir reads
// the wrong one. The reported cwd is asserted too, since that is what a
// reviewer tool would resolve every path in the diff against.
func TestRunRootsBackendInDir(t *testing.T) {
	dir := t.TempDir()
	other := t.TempDir()
	write := func(d, content string) {
		t.Helper()
		if err := os.WriteFile(filepath.Join(d, "greet.go"), []byte(content), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	write(dir, "the checkout under review")
	write(other, "some other tree")

	res, err := Run(context.Background(), []string{stubPath, "read", "greet.go"}, dir, "prompt", nil, artifacts(t))
	if err != nil {
		t.Fatalf("Run: %v", err)
	}
	if !strings.Contains(res.Summary, "read the checkout under review") {
		t.Errorf("summary = %q, want greet.go read out of %q", res.Summary, dir)
	}
	if !strings.Contains(res.Summary, "cwd="+realDir(t, dir)) {
		t.Errorf("summary = %q, want cwd %q", res.Summary, realDir(t, dir))
	}
	if strings.Contains(res.Summary, "some other tree") {
		t.Errorf("summary = %q, want no sign of %q", res.Summary, other)
	}
}

// TestRunRefusesEmptyDir: an empty working directory means "inherit om's
// cwd" to exec, which is a defect rather than a
// default to fall back to. A caller that omits the argument is refused, the
// same fail-closed posture as the unconfined-claude refusal below.
func TestRunRefusesEmptyDir(t *testing.T) {
	res, err := Run(context.Background(), []string{stubPath, "good"}, "", "prompt", nil, artifacts(t))
	if res != nil {
		t.Errorf("Run with an empty dir = %+v, want no verdict", res)
	}
	if err == nil || !strings.Contains(err.Error(), "working directory") {
		t.Errorf("Run error = %v, want a refusal naming the working directory", err)
	}
}

// realDir resolves dir the way the kernel reports a chdir target, so a
// comparison against a child process's own os.Getwd() holds on hosts where
// the temp root is itself a symlink (macOS: /var -> /private/var).
func realDir(t *testing.T, dir string) string {
	t.Helper()
	resolved, err := filepath.EvalSymlinks(dir)
	if err != nil {
		t.Fatalf("EvalSymlinks(%q): %v", dir, err)
	}
	return resolved
}

// TestRunTimeout: a backend that outlives its context is killed and reported
// as a cancellation, with its stderr tail preserved. The test cancels the run
// once the stub reports through a named pipe that it wrote its stderr line,
// so no wall-clock guess decides the order; the 60 s parent is a hang detector.
func TestRunTimeout(t *testing.T) {
	t.Parallel()
	parent, cancel := context.WithTimeout(context.Background(), 60*time.Second)
	defer cancel()

	pipePath := filepath.Join(t.TempDir(), "signaled")
	if err := syscall.Mkfifo(pipePath, 0o600); err != nil {
		t.Fatalf("mkfifo: %v", err)
	}
	// O_RDWR on a named pipe does not block, so this open cannot hang.
	f, err := os.OpenFile(pipePath, os.O_RDWR, 0)
	if err != nil {
		t.Fatalf("open named pipe: %v", err)
	}
	// Every path releases the read below: when the parent ends, f closes.
	context.AfterFunc(parent, func() { f.Close() })

	ctx, cancelRun := context.WithCancel(parent)
	// The read returns on the byte or on f closing; the send is buffered.
	signaled := make(chan bool, 1)
	go func() {
		var b [1]byte
		_, rerr := f.Read(b[:])
		if rerr == nil {
			cancelRun()
		}
		signaled <- rerr == nil
	}()

	res, err := Run(ctx, []string{stubPath, "sleep-signalled", pipePath}, t.TempDir(), "prompt", nil, artifacts(t))
	// End the parent first, so a read still blocked is released.
	cancel()
	if res != nil {
		t.Errorf("got verdict %+v from canceled backend, want none", res)
	}
	if !errors.Is(err, context.Canceled) {
		t.Fatalf("Run error = %v, want context canceled", err)
	}
	if !strings.Contains(err.Error(), "still thinking") {
		t.Errorf("Run error = %v, want stderr tail retained", err)
	}
	if !<-signaled {
		t.Error("the stub never reported writing its stderr line")
	}
}

// TestRunTimeoutNoAPITraffic: a backend that hangs with zero output on
// either stream is reported distinctly from an ordinary timeout, so a
// human reading gate logs can tell "infra never even started" apart from
// "the model is taking a while".
func TestRunTimeoutNoAPITraffic(t *testing.T) {
	t.Parallel()
	ctx, cancel := context.WithTimeout(context.Background(), 200*time.Millisecond)
	defer cancel()
	res, err := Run(ctx, []string{stubPath, "silent-hang"}, t.TempDir(), "prompt", nil, artifacts(t))
	if res != nil {
		t.Errorf("got verdict %+v from timed-out backend, want none", res)
	}
	if !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("Run error = %v, want deadline exceeded", err)
	}
	if !strings.Contains(err.Error(), "no API traffic") {
		t.Errorf("Run error = %v, want it to report no API traffic", err)
	}
}

// TestRunGuardsAgainstCmuxShim: the backend spawn must always disable cmux
// hooks and strip the shim directory from PATH, regardless of what the
// parent process's environment contains — see guardedEnv.
func TestRunGuardsAgainstCmuxShim(t *testing.T) {
	oldPath := os.Getenv("PATH")
	oldGuard, hadGuard := os.LookupEnv("CMUX_CLAUDE_HOOKS_DISABLED")
	t.Cleanup(func() {
		os.Setenv("PATH", oldPath)
		if hadGuard {
			os.Setenv("CMUX_CLAUDE_HOOKS_DISABLED", oldGuard)
		} else {
			os.Unsetenv("CMUX_CLAUDE_HOOKS_DISABLED")
		}
	})
	os.Unsetenv("CMUX_CLAUDE_HOOKS_DISABLED")
	shimDir := filepath.Join(string(filepath.Separator), "opt", "cmux-cli-shims", "bin")
	os.Setenv("PATH", shimDir+string(os.PathListSeparator)+oldPath)

	res, err := Run(context.Background(), []string{stubPath, "printenv"}, t.TempDir(), "prompt", nil, artifacts(t))
	if err != nil {
		t.Fatalf("Run: %v", err)
	}
	if !strings.Contains(res.Summary, "hooks=1") {
		t.Errorf("summary = %q, want CMUX_CLAUDE_HOOKS_DISABLED=1 forwarded to backend", res.Summary)
	}
	if strings.Contains(res.Summary, shimDir) {
		t.Errorf("summary = %q, want %q stripped from backend PATH", res.Summary, shimDir)
	}
}

func TestRunCanceledContext(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	_, err := Run(ctx, []string{stubPath, "good"}, t.TempDir(), "prompt", nil, artifacts(t))
	if err == nil || !strings.Contains(err.Error(), context.Canceled.Error()) {
		t.Errorf("Run error = %v, want context canceled", err)
	}
}

// TestRunWithholdsCallerIdentityEnv: the reviewer's identity must be a
// property of the reviewer, not of whoever invoked om.
//
// This is enforced as a RULE, not a list. Every ANTHROPIC_* variable selects
// where the reviewer connects or which model answers, so the whole prefix is
// withheld — including names nobody has enumerated yet. Enumerating cost two
// outages: the first withheld CLAUDE_CONFIG_DIR and left the
// ANTHROPIC_* credentials, the second withheld those and left
// ANTHROPIC_DEFAULT_OPUS_MODEL, so a deepseek-flash agent's model alias
// rewrote "opus" to "deepseek-flash[1m]" and the reviewer asked Anthropic
// for a DeepSeek model. Both failed only for the town agents that carry
// those variables, never for the operator testing the change.
func TestRunWithholdsCallerIdentityEnv(t *testing.T) {
	named := []string{
		"CLAUDE_CONFIG_DIR",
		"CLAUDE_CODE_OAUTH_TOKEN",
		"CLAUDE_CODE_SUBAGENT_MODEL",
	}
	anthropic := []string{
		"ANTHROPIC_API_KEY",
		"ANTHROPIC_AUTH_TOKEN",
		"ANTHROPIC_BASE_URL",
		"ANTHROPIC_MODEL",
		"ANTHROPIC_DEFAULT_OPUS_MODEL",
		"ANTHROPIC_DEFAULT_SONNET_MODEL",
		"ANTHROPIC_DEFAULT_HAIKU_MODEL",
		// Not a real variable: the prefix rule must cover names this test
		// never taught it, or it is just a list with extra steps.
		"ANTHROPIC_SOME_FUTURE_ROUTING_KNOB",
	}
	for _, name := range append(append([]string{}, named...), anthropic...) {
		t.Setenv(name, "caller-value-"+name)
	}
	// A CLAUDE_* variable that is session plumbing, not identity: it must
	// still reach the backend, or the rule is over-broad.
	t.Setenv("CLAUDE_CODE_ENTRYPOINT", "cli")

	res, err := Run(context.Background(), []string{stubPath, "printenv"}, t.TempDir(), "prompt", nil, artifacts(t))
	if err != nil {
		t.Fatalf("Run: %v", err)
	}
	for _, name := range append(append([]string{}, named...), anthropic...) {
		if strings.Contains(res.Summary, name+"=caller-value-") {
			t.Errorf("%s reached the backend with the caller's value; it must be withheld", name)
		}
	}
	if !strings.Contains(res.Summary, "CLAUDE_CODE_ENTRYPOINT=cli") {
		t.Errorf("CLAUDE_CODE_ENTRYPOINT was withheld; the rule must not swallow session plumbing:\n%s", res.Summary)
	}
}

// TestIsWithheldMatchesGuardedEnv pins the predicate against the code that
// implements it. IsWithheld is what runReview uses to tell the operator which
// variables were discarded; if it and guardedEnv ever disagree, om either
// silently forwards something it claims to withhold, or warns about something
// it actually passed through.
func TestIsWithheldMatchesGuardedEnv(t *testing.T) {
	candidates := []string{
		"ANTHROPIC_API_KEY", "ANTHROPIC_BASE_URL", "ANTHROPIC_DEFAULT_OPUS_MODEL",
		"ANTHROPIC_ANYTHING_AT_ALL",
		"CLAUDE_CONFIG_DIR", "CLAUDE_CODE_OAUTH_TOKEN", "CLAUDE_CODE_SUBAGENT_MODEL",
		"CLAUDE_CODE_ENTRYPOINT", "PATH_LIKE_BUT_NOT_PATH", "HOME",
	}
	for _, name := range candidates {
		if name == "HOME" {
			continue // already set; do not clobber the test process's home
		}
		t.Setenv(name, "v")
	}
	got := guardedEnv(os.Environ())
	forwarded := map[string]bool{}
	for _, kv := range got {
		if name, _, ok := strings.Cut(kv, "="); ok {
			forwarded[name] = true
		}
	}
	for _, name := range candidates {
		if IsWithheld(name) && forwarded[name] {
			t.Errorf("IsWithheld(%q) is true but guardedEnv forwarded it", name)
		}
		if !IsWithheld(name) && !forwarded[name] {
			t.Errorf("IsWithheld(%q) is false but guardedEnv dropped it", name)
		}
	}
}

// TestRunReadsNonIntegerLines covers non-integer lines: the
// verdict comes back even though a finding's "line" is a symbol rather than
// an integer, om says on stderr what it read, the reviewer's text is kept in
// the finding's detail rather than dropped, and the output it read is saved
// for the operator — the same announcement-and-save warnRepairedVerdict
// gives the trailing-comma repair, for the same reason.
//
// The saved file is the backend's own output, and unlike the trailing-comma
// case it is valid JSON: this read rewrites nothing, so what the operator
// reads is exactly what the reviewer said, with no repair between them.
func TestRunReadsNonIntegerLines(t *testing.T) {
	dir := t.TempDir()

	var res *verdict.Result
	var err error
	stderr := captureStderr(t, func() {
		res, err = Run(context.Background(), []string{stubPath, "symbolic-line"}, t.TempDir(), "prompt", nil, Options{RawDir: dir})
	})
	if err != nil {
		t.Fatalf("Run: %v — a symbolic line must not fail the review", err)
	}
	if res.Score != 0.8 || res.Verdict != verdict.Approve || len(res.Findings) != 2 {
		t.Fatalf("got %+v, want the approving verdict the backend gave", res)
	}
	if f := res.Findings[0]; f.Line != 0 || !strings.HasSuffix(f.Detail, "(location: make_key / cleanup)") {
		t.Errorf("Findings[0] = %+v, want no line and the location kept in the detail", f)
	}
	if f := res.Findings[1]; f.Line != 1 {
		t.Errorf("Findings[1].Line = %d, want 1 — a quoted number is read as the number", f.Line)
	}
	for _, want := range []string{
		"read 1 line values written as quoted numbers",
		"1 finding line values were not numbers",
		filepath.Join(dir, rawStdoutFile),
	} {
		if !strings.Contains(stderr, want) {
			t.Errorf("stderr = %q, want it to contain %q", stderr, want)
		}
	}
	if strings.Contains(stderr, "extracted verdict object") || strings.Contains(stderr, "trailing comma") {
		t.Errorf("stderr = %q, want the line read reported and no other repair claimed", stderr)
	}
	saved, rerr := os.ReadFile(filepath.Join(dir, rawStdoutFile))
	if rerr != nil {
		t.Fatalf("raw stdout not persisted: %v", rerr)
	}
	if !json.Valid(saved) {
		t.Errorf("saved = %q, want the backend's own output", saved)
	}
	if !strings.Contains(string(saved), `"line":"make_key / cleanup"`) {
		t.Errorf("saved = %q, want the reviewer's own bytes, line field included", saved)
	}
}

// TestRunReadsNonIntegerLinesSurvivesFailedSave drives this path's save
// guard, the same hazard TestRunRepairedVerdictSurvivesFailedSave drives for
// the trailing-comma repair: the verdict is good, the file is a diagnostic,
// and a write that could not be made is one stderr line beside the
// announcement rather than an error.
func TestRunReadsNonIntegerLinesSurvivesFailedSave(t *testing.T) {
	dir := t.TempDir()

	outside := filepath.Join(t.TempDir(), "attacker-chosen")
	if err := os.WriteFile(outside, []byte("before"), 0o600); err != nil {
		t.Fatalf("write file outside the temp dir: %v", err)
	}
	if err := os.Symlink(outside, filepath.Join(dir, rawStdoutFile)); err != nil {
		t.Skipf("symlinks unavailable: %v", err)
	}

	var res *verdict.Result
	var err error
	stderr := captureStderr(t, func() {
		res, err = Run(context.Background(), []string{stubPath, "symbolic-line"}, t.TempDir(), "prompt", nil, Options{RawDir: dir})
	})
	if err != nil || res == nil {
		t.Fatalf("Run = %+v, %v; want the verdict", res, err)
	}
	if !strings.Contains(stderr, "read 1 line values written as quoted numbers") {
		t.Errorf("stderr = %q, want the read announced", stderr)
	}
	if !strings.Contains(stderr, "om: saving backend output to") {
		t.Errorf("stderr = %q, want the failed save reported", stderr)
	}
	got, rerr := os.ReadFile(outside)
	if rerr != nil {
		t.Fatalf("read file outside the temp dir: %v", rerr)
	}
	if string(got) != "before" {
		t.Errorf("file outside the temp dir = %q, want it untouched", got)
	}
}

// TestRunExtractionWithNonIntegerLine: a verdict read out of prose can carry
// a symbolic line too, and then both repairs apply in one run. The output is
// one artifact read two ways, so it is named once: extraction saves it as it
// announces, and the line read — which has the same bytes — says what it
// read without writing a second copy.
func TestRunExtractionWithNonIntegerLine(t *testing.T) {
	dir := t.TempDir()

	var res *verdict.Result
	var err error
	stderr := captureStderr(t, func() {
		res, err = Run(context.Background(), []string{stubPath, "prose-symbolic-line"}, t.TempDir(), "prompt", nil, Options{RawDir: dir})
	})
	if err != nil {
		t.Fatalf("Run: %v", err)
	}
	if len(res.Findings) != 1 || res.Findings[0].Line != 0 ||
		!strings.HasSuffix(res.Findings[0].Detail, "(location: granted())") {
		t.Errorf("Findings = %+v, want one finding with no line and the location in its detail", res.Findings)
	}
	if !strings.Contains(stderr, "extracted verdict object") {
		t.Errorf("stderr = %q, want the extraction announced", stderr)
	}
	if !strings.Contains(stderr, "1 finding line values were not numbers") {
		t.Errorf("stderr = %q, want the line read announced", stderr)
	}
	if n := strings.Count(stderr, "om: backend output saved to"); n != 1 {
		t.Errorf("stderr names the saved file %d times, want 1: %q", n, stderr)
	}
}
