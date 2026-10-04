// Command stub is the fake reviewer backend used by backend tests. The
// first argument selects a canned behavior; every mode first drains stdin
// so the tests exercise the real prompt-in/verdict-out pipe contract.
package main

import (
	"encoding/json"
	"fmt"
	"io"
	"os"
	"sort"
	"strings"
	"time"
)

func main() {
	prompt, err := io.ReadAll(os.Stdin)
	if err != nil {
		fmt.Fprintln(os.Stderr, "stub: read stdin:", err)
		os.Exit(1)
	}
	mode := ""
	if len(os.Args) > 1 {
		mode = os.Args[1]
	}
	switch mode {
	case "good":
		// Echoes the prompt size in the summary so the test can verify
		// the prompt actually arrived on stdin intact.
		fmt.Printf(`{"score":0.85,"verdict":"approve","summary":"read %d prompt bytes","findings":[{"severity":"minor","path":"greet.go","line":3,"title":"naming","detail":"consider a clearer name"}]}`, len(prompt))
		fmt.Println()
	case "echo":
		// Returns the exact prompt text as the summary field (properly
		// JSON-encoded, unlike the "good" mode's byte count) so e2e tests
		// can pin prompt-assembly wiring — e.g. that a repo-config context
		// setting actually reaches the backend.
		out, err := json.Marshal(map[string]any{
			"score":    0.9,
			"verdict":  "approve",
			"summary":  string(prompt),
			"findings": []any{},
		})
		if err != nil {
			fmt.Fprintln(os.Stderr, "stub: marshal:", err)
			os.Exit(1)
		}
		fmt.Println(string(out))
	case "reject":
		fmt.Println(`{"score":0.30,"verdict":"request_changes","summary":"needs work","findings":[{"severity":"major","path":"greet.go","line":3,"title":"wrong greeting","detail":"the greeting no longer matches the spec"}]}`)
	case "prior-findings":
		// Classifies whatever --prior-findings gave it: a canned
		// resolved/unresolved pair so tests can assert the field arrives
		// non-null without needing real classification logic here.
		fmt.Println(`{"score":0.85,"verdict":"approve","summary":"prior findings classified","findings":[],"prior_findings":{"resolved":["aaaaaaaaaaaa"],"unresolved":["bbbbbbbbbbbb"],"regressed":[]}}`)
	case "fenced":
		// A chat-tuned backend wrapping the verdict in a ```json fence
		// (deepseek-v4-pro did this live, om-5rh). Must parse.
		fmt.Println("```json")
		fmt.Println(`{"score":0.85,"verdict":"approve","summary":"fenced","findings":[{"severity":"minor","path":"greet.go","line":3,"title":"naming","detail":"consider a clearer name"}]}`)
		fmt.Println("```")
	case "fenced-bare":
		// Same, without a language tag and with stray blank lines.
		fmt.Println()
		fmt.Println("```")
		fmt.Println(`{"score":0.85,"verdict":"approve","summary":"fenced-bare","findings":[]}`)
		fmt.Println("```")
		fmt.Println()
	case "fenced-preamble":
		// Prose before the fence: not the requested document, stays malformed.
		fmt.Println("Here is my verdict:")
		fmt.Println("```json")
		fmt.Println(`{"score":0.9,"verdict":"approve","summary":"ok","findings":[]}`)
		fmt.Println("```")
	case "fenced-junk":
		// Fence followed by chatter: same contract as trailing-junk.
		fmt.Println("```json")
		fmt.Println(`{"score":0.9,"verdict":"approve","summary":"ok","findings":[]}`)
		fmt.Println("```")
		fmt.Println("P.S. hope that helps")
	case "fenced-unterminated":
		fmt.Println("```json")
		fmt.Println(`{"score":0.9,"verdict":"approve","summary":"ok","findings":[]}`)
	case "malformed":
		fmt.Println("I reviewed the change and it looks pretty good overall!")
	case "preamble":
		// The om-was shape: a chat-tuned backend introduces the document
		// it was asked to emit alone. Must parse.
		fmt.Println("Sure! Here is my review:")
		fmt.Println(`{"score":0.9,"verdict":"approve","summary":"preamble","findings":[]}`)
	case "trailing":
		// The mirror case: the document, then the backend talking past it.
		fmt.Println(`{"score":0.9,"verdict":"approve","summary":"trailing","findings":[]}`)
		fmt.Println()
		fmt.Println("Let me know if you'd like me to look at anything else.")
	case "two-objects":
		// Two candidate documents: om has no basis for preferring either,
		// so the output stays malformed rather than one being picked.
		fmt.Println(`{"score":0.9,"verdict":"approve","summary":"first","findings":[]}`)
		fmt.Println()
		fmt.Println(`{"score":0.2,"verdict":"request_changes","summary":"second","findings":[]}`)
	case "preamble-bad-object":
		// Prose around exactly one object, and the object does not
		// validate: the failure to report is the object's, not the
		// wrapper's.
		fmt.Println("Sure! Here is my review:")
		fmt.Println(`{"score":99,"verdict":"approve","summary":"out of range","findings":[]}`)
	case "unterminated":
		// An object that never closes, in prose: the document was begun
		// and abandoned, which is not a document.
		fmt.Println("Here is my verdict:")
		fmt.Println(`{"score":0.9,"verdict":"approve","summary":"unterminated","findings":[]`)
	case "nested-braces":
		// Braces and brackets inside a string literal, with an escaped
		// quote in front of them: structure the scanner must not read as
		// structure. Must parse, and must find the object's real edges.
		fmt.Println("My review follows.")
		fmt.Println(`{"score":0.9,"verdict":"approve","summary":"nested-braces","findings":[{"severity":"info","path":"greet.go","line":3,"title":"lint","detail":"the formatter writes \"{\" and [1,2] here"}]}`)
		fmt.Println("That's all.")
	case "stray-close":
		// A closing brace with nothing open: the object structure cannot
		// be trusted, so nothing is extracted.
		fmt.Println(`{"score":0.9,"verdict":"approve","summary":"ok","findings":[]}`)
		fmt.Println("}")
	case "array-wrapped":
		// One document wearing an array wrapper. Brackets are not
		// structure to the scanner, so this reads like any other prose:
		// exactly one object, and om says so when it takes it.
		fmt.Println("```json")
		fmt.Println(`[{"score":0.9,"verdict":"approve","summary":"ok","findings":[]}]`)
		fmt.Println("```")
	case "bracketed-second":
		// Two documents, the second array-wrapped. A bracket cannot hide
		// one from the count, so this stays malformed rather than the
		// first being taken on the assumption there was only one.
		fmt.Println(`{"score":0.9,"verdict":"approve","summary":"first","findings":[]}`)
		fmt.Println()
		fmt.Println(`[{"score":0.2,"verdict":"request_changes","summary":"second","findings":[]}]`)
	case "bracketed-prose":
		// An unmatched bracket in the prose — the shape om-was took for a
		// malformed verdict. The document after it still has to be read.
		fmt.Println("I checked lines [1-5 of the diff and here is my verdict:")
		fmt.Println(`{"score":0.9,"verdict":"approve","summary":"bracketed-prose","findings":[]}`)
	case "trailing-junk":
		fmt.Println(`{"score":0.9,"verdict":"approve","summary":"ok","findings":[]}`)
		fmt.Println("P.S. hope that helps")
	case "trailing-comma":
		// The shape that failed twice in the gastown landing worker on
		// 2026-10-03: one JSON object, braces balanced, that breaks
		// syntax partway — here a trailing comma before the closing brace
		// ("invalid character '}' looking for beginning of object key
		// string"). Balanced braces mean om finds exactly one object and
		// it is the object that fails, which is what makes the raw bytes
		// worth keeping (om-5qh).
		fmt.Println(`{"score":0.9,"verdict":"approve","summary":"ok","findings":[],}`)
	case "missing-score":
		fmt.Println(`{"verdict":"approve","summary":"ok","findings":[]}`)
	case "bad-enum":
		fmt.Println(`{"score":0.5,"verdict":"maybe","summary":"ok","findings":[]}`)
	case "empty":
		// exit 0 with no output
	case "sleep":
		// Writes stderr before hanging so timeout tests can prove the
		// diagnostic tail survives the deadline kill.
		fmt.Fprintln(os.Stderr, "stub: still thinking")
		time.Sleep(time.Minute)
	case "silent-hang":
		// Hangs with zero output on either stream, simulating a backend
		// wedged before it ever reached the model (e.g. blocked on a
		// permission round-trip) — the case Run must report distinctly
		// from "sleep"'s merely-slow one.
		time.Sleep(time.Minute)
	case "printenv":
		// Reports the env vars guardedEnv curates, so tests can verify the
		// backend spawn always disables cmux hooks, strips the shim from
		// PATH, and withholds the caller's CLAUDE_CONFIG_DIR — regardless
		// of what the parent environment contains.
		out, err := json.Marshal(map[string]any{
			"score":    0.9,
			"verdict":  "approve",
			"summary":  fmt.Sprintf("hooks=%s path=%s %s", os.Getenv("CMUX_CLAUDE_HOOKS_DISABLED"), os.Getenv("PATH"), reportWithheld()),
			"findings": []any{},
		})
		if err != nil {
			fmt.Fprintln(os.Stderr, "stub: marshal:", err)
			os.Exit(1)
		}
		fmt.Println(string(out))
	case "argv":
		// Reports the argv it was actually executed with, so a test can pin
		// what om handed the process — the confinement flags appended to an
		// override that omitted them (om-4ne) reach the child here or not
		// at all.
		out, err := json.Marshal(map[string]any{
			"score":    0.9,
			"verdict":  "approve",
			"summary":  fmt.Sprintf("%v", os.Args[1:]),
			"findings": []any{},
		})
		if err != nil {
			fmt.Fprintln(os.Stderr, "stub: marshal:", err)
			os.Exit(1)
		}
		fmt.Println(string(out))
	case "read":
		// Reads the repo-relative path named as the second argument out of
		// its own working directory and reports where it ran and what it
		// found — the reviewer CLI's Read tool, reduced to its essentials.
		// A backend rooted in the wrong tree reads the wrong file, or
		// reports a path that exists as missing (om-bw2).
		if len(os.Args) < 3 {
			fmt.Fprintln(os.Stderr, "stub: read requires a path")
			os.Exit(2)
		}
		wd, err := os.Getwd()
		if err != nil {
			fmt.Fprintln(os.Stderr, "stub: getwd:", err)
			os.Exit(1)
		}
		result := ""
		if data, err := os.ReadFile(os.Args[2]); err != nil {
			result = "read error: " + err.Error()
		} else {
			result = "read " + strings.TrimSpace(string(data))
		}
		out, err := json.Marshal(map[string]any{
			"score":    0.9,
			"verdict":  "approve",
			"summary":  fmt.Sprintf("cwd=%s %s", wd, result),
			"findings": []any{},
		})
		if err != nil {
			fmt.Fprintln(os.Stderr, "stub: marshal:", err)
			os.Exit(1)
		}
		fmt.Println(string(out))
	case "fail":
		fmt.Fprintln(os.Stderr, "stub: model backend exploded")
		os.Exit(3)
	default:
		fmt.Fprintln(os.Stderr, "stub: unknown mode:", mode)
		os.Exit(2)
	}
}

func reportWithheld() string {
	// Report every ANTHROPIC_*/CLAUDE_* variable actually present, so a test
	// can assert on a name the stub was never told about — the point of a
	// prefix rule is that it covers variables nobody enumerated.
	var parts []string
	for _, kv := range os.Environ() {
		name, _, ok := strings.Cut(kv, "=")
		if !ok {
			continue
		}
		if strings.HasPrefix(name, "ANTHROPIC_") || strings.HasPrefix(name, "CLAUDE_") {
			parts = append(parts, kv+";")
		}
	}
	sort.Strings(parts)
	return strings.Join(parts, "")
}
