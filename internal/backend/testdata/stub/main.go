// Command stub is the fake reviewer backend used by backend tests. The
// first argument selects a canned behavior; every mode first drains stdin
// so the tests exercise the real prompt-in/verdict-out pipe contract.
package main

import (
	"encoding/json"
	"fmt"
	"io"
	"os"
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
	case "trailing-junk":
		fmt.Println(`{"score":0.9,"verdict":"approve","summary":"ok","findings":[]}`)
		fmt.Println("P.S. hope that helps")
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
		// Reports the env vars the cmux-shim guard cares about, so tests
		// can verify the backend spawn always disables cmux hooks and
		// strips the shim from PATH regardless of the parent environment.
		out, err := json.Marshal(map[string]any{
			"score":    0.9,
			"verdict":  "approve",
			"summary":  fmt.Sprintf("hooks=%s path=%s", os.Getenv("CMUX_CLAUDE_HOOKS_DISABLED"), os.Getenv("PATH")),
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
	case "fail":
		fmt.Fprintln(os.Stderr, "stub: model backend exploded")
		os.Exit(3)
	default:
		fmt.Fprintln(os.Stderr, "stub: unknown mode:", mode)
		os.Exit(2)
	}
}
