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
	"strconv"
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
	case "claims-bead":
		// Names a work item of its own. The reviewer does not get to choose
		// which bead its verdict is filed against, so om must echo the
		// caller's --bead (or nothing) and never this value.
		fmt.Println(`{"score":0.85,"verdict":"approve","summary":"backend claimed a bead","bead":"backend-chosen","findings":[]}`)
	case "echo-prior":
		// The echo mode's prompt in the summary, plus a classification of the
		// one prior finding the e2e test gives it (aaaaaaaaaaaa, resolved), so a
		// test can read the prompt om assembled and still get a valid verdict.
		out, err := json.Marshal(map[string]any{
			"score":    0.9,
			"verdict":  "approve",
			"summary":  string(prompt),
			"findings": []any{},
			"prior_findings": map[string]any{
				"resolved":   []string{"aaaaaaaaaaaa"},
				"unresolved": []string{},
				"regressed":  []string{},
			},
		})
		if err != nil {
			fmt.Fprintln(os.Stderr, "stub: marshal:", err)
			os.Exit(1)
		}
		fmt.Println(string(out))
	case "prior-findings":
		// Classifies whatever --prior-findings gave it: a canned
		// resolved/unresolved pair so tests can assert the field arrives
		// non-null without needing real classification logic here.
		fmt.Println(`{"score":0.85,"verdict":"approve","summary":"prior findings classified","findings":[],"prior_findings":{"resolved":["aaaaaaaaaaaa"],"unresolved":["bbbbbbbbbbbb"],"regressed":[]}}`)
	case "unknown-prior":
		// Classifies the one id it was given plus one it was not, the shape
		// that used to fail the whole review with no verdict (om-j82). om
		// must still return a verdict, warn about the extra id, and emit a
		// classification holding only the id it was given.
		fmt.Println(`{"score":0.85,"verdict":"approve","summary":"unknown prior ref","findings":[],"prior_findings":{"resolved":["aaaaaaaaaaaa"],"unresolved":["cccccccccccc"],"regressed":[]}}`)
	case "rework":
		// A rework round's answer (om-b1h): one finding the earlier round
		// also raised — same path and title, so om matches it to the prior
		// finding regardless of the id the prior file carries — one new
		// major, and one new minor, which om records as info rather than
		// scoring. The classification is canned for the two ids the rework
		// tests put in their --prior-findings file, one of which names no
		// finding here at all: an unmatched prior finding is still classified,
		// never dropped.
		fmt.Println(`{"score":0.82,"verdict":"approve","summary":"rework round","findings":[` +
			`{"severity":"minor","path":"greet.go","title":"wrong greeting","detail":"still not fixed"},` +
			`{"severity":"major","path":"b.go","title":"new major","detail":"a real bug"},` +
			`{"severity":"minor","path":"c.go","title":"new nit","detail":"a fresh nit"}` +
			`],"prior_findings":{"resolved":["bbbbbbbbbbbb"],"unresolved":["aaaaaaaaaaaa"],"regressed":[]}}`)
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
		recordInvocation(prompt)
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
		recordInvocation(prompt)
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
		recordInvocation(prompt)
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
	case "prose-quote":
		// An odd double quote in the prose before the document, the way a
		// sentence quotes a fragment it never closes. The quote is prose, not
		// the start of a string the object sits inside.
		fmt.Println(`I looked at "the diff and here is my verdict:`)
		fmt.Println(`{"score":0.9,"verdict":"approve","summary":"prose-quote","findings":[]}`)
	case "prose-code-braces":
		// Balanced Go braces quoted in the prose before the document. The
		// braces are not an object, so the document is still the only one.
		fmt.Println("I checked `if err != nil { return }` and here is my verdict:")
		fmt.Println(`{"score":0.9,"verdict":"approve","summary":"prose-code-braces","findings":[]}`)
	case "trailing-quote":
		// An odd double quote after the document. Text after the object is
		// not string state for the scanner to end inside.
		fmt.Println(`{"score":0.9,"verdict":"approve","summary":"trailing-quote","findings":[]}`)
		fmt.Println(`Let me know if "that helps.`)
	case "trailing-junk":
		fmt.Println(`{"score":0.9,"verdict":"approve","summary":"ok","findings":[]}`)
		fmt.Println("P.S. hope that helps")
	case "trailing-comma":
		// The shape that failed three times in the gastown landing worker
		// on 2026-10-03: one JSON object, braces balanced, written one
		// comma too long before the closing brace ("invalid character '}'
		// looking for beginning of object key string"). Balanced braces
		// mean om finds exactly one object, and the comma is the only
		// thing wrong with it, so the repair removes it and the verdict
		// survives (om-a5c).
		fmt.Println(`{"score":0.9,"verdict":"approve","summary":"ok","findings":[],}`)
	case "trailing-commas":
		// The shape behind the 2026-10-03 gastown failures, in the form
		// the criterion names: a request_changes verdict with two findings
		// and three trailing commas — one after the last property of each
		// finding object, one after the last element of the findings
		// array — pretty-printed, so the comma sits at the end of a line
		// and the brace or bracket it precedes is on the next one. That
		// layout is not decoration: the saved bytes from the 20:59 failure
		// (gt-lkhim) have the comma at the end of the line three times
		// over. A repair that removed only the first comma, or that
		// stopped at the array, leaves this document broken, so the
		// verdict coming back as the request_changes it was pins all
		// three.
		fmt.Print(`{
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
`)
	case "comma-in-string":
		// A comma before a bracket and a comma before a brace, both inside
		// a string value behind an escaped quote, plus a real trailing
		// comma after them. The repair has to remove the one and leave the
		// two exactly as the backend wrote them: a scan that ended the
		// string at the escaped quote, or that matched a comma-brace or
		// comma-bracket pair anywhere in the text, mangles the summary.
		fmt.Println(`{"score":0.9,"verdict":"approve","summary":"the formatter writes \",]\" and \",}\" here","findings":[],}`)
	case "stray-bracket":
		// The findings array is closed, and then the object is closed with a
		// bracket that has nothing open under it: "invalid character ']'
		// after object key:value pair" (gt-qaa5m, 2026-10-30). Braces balance,
		// so om finds exactly one object, and the bracket is the only thing
		// wrong with it.
		fmt.Println(`{"score":0.5,"verdict":"request_changes","summary":"one major","findings":[{"severity":"major","path":"a.go","line":1,"title":"first","detail":"one"}]]}`)
	case "missing-comma":
		// A key written where the comma between two members belongs:
		// "invalid character '\"' after object key:value pair" (gt-tpg0p.39,
		// 2026-10-30). The document is otherwise the one the reviewer meant.
		fmt.Println(`{"score":0.5,"verdict":"request_changes","summary":"one major" "findings":[{"severity":"major","path":"a.go","line":1,"title":"first","detail":"one"}]}`)
	case "invalid-escape":
		// A summary quoting `a\`b`: JSON has no \` escape (om-bfrl). The
		// invocation is recorded so the test can see there was no re-ask.
		recordInvocation(prompt)
		fmt.Println(`{"score":0.9,"verdict":"approve","summary":"the code is ` + "`a\\`b`" + ` here","findings":[]}`)
	case "reask-after-repair", "reask-fails":
		// The first request yields no verdict — an object whose syntax the
		// punctuation repair cannot fix in reask-after-repair, prose in
		// reask-fails — and the re-ask then gets the same document with the
		// one byte fixed, or no better answer. Run's one re-ask is the only
		// behavior in this package a test can see across two processes, so
		// the count and each request that carried it are left in the working
		// directory — which is the test's temp dir — for it to read back.
		//
		// The corrected answer repeats the first answer's words exactly; a
		// re-ask that answers with words of its own is refused (om-y85), so a
		// mode that succeeded with a differently-worded answer would no
		// longer describe the run it is here to drive.
		n := recordInvocation(prompt)
		switch {
		case n == 2 && mode == "reask-after-repair":
			fmt.Println(`{"score":0.9,"verdict":"approve","summary":"ok","findings":[]}`)
		case n == 1 && mode == "reask-after-repair":
			fmt.Println(`{"score":0.9,"verdict":approve,"summary":"ok","findings":[]}`)
		case mode == "reask-fails":
			// The first answer is one complete-looking object the punctuation
			// repair cannot fix (an unquoted value), so the re-ask is earned;
			// the second is prose, which is neither the verdict nor the first
			// answer's words. A prose-only first answer would earn no re-ask at
			// all (om-y85).
			if n == 1 {
				fmt.Println(`{"score":0.9,"verdict":approve,"summary":"ok","findings":[]}`)
				return
			}
			fmt.Println("I reviewed the change and it looks pretty good overall!")
		default:
			fmt.Println("I reviewed the change and it looks pretty good overall!")
		}
	case "truncated-object":
		// A cut-off verdict with no prose around it: the answer stops after
		// the finding object closes but before the verdict object does, so
		// no document was ever finished (om-y85).
		recordInvocation(prompt)
		fmt.Print(`{"score":0.5,"verdict":"request_changes","summary":"two majors","findings":[{"severity":"major","path":"a.go","line":1,"title":"first","detail":"one"}`)
	case "truncated-array-in-findings":
		// The verdict object closes, but the findings array inside it never
		// does — the brace that should have been a bracket is the last byte.
		// Braces balance, so extraction finds one object, and only the parse
		// error's position says the document was cut off (om-y85 review).
		recordInvocation(prompt)
		fmt.Print(`{"score":0.5,"verdict":"request_changes","summary":"two majors","findings":[{"severity":"major","path":"a.go","line":1,"title":"first","detail":"one"}}`)
	case "reask-truncated":
		// The shape om-y85 was filed for: a request_changes verdict cut off
		// before its object closes, here mid-string inside the only finding.
		// The re-ask (call 2) would answer with a complete approve; om must
		// never ask, because the request would carry no diff for the missing
		// part and the approve would be written from nothing.
		n := recordInvocation(prompt)
		if n == 2 {
			fmt.Println(`{"score":0.97,"verdict":"approve","summary":"finished","findings":[]}`)
			return
		}
		fmt.Print(`{"verdict":"request_changes","summary":"auth bypass in login","findings":[{"severity":"critical","path":"auth.go","line":42,"title":"bypass","detail":"the session check is skipped when the header is absent`)
	case "reask-stray-bracket", "reask-adds-score", "reask-adds-finding":
		// A first answer whose text is complete and whose document is the
		// reviewer's, with one stray opening bracket the punctuation repair
		// cannot place — no repair reads it, so om asks again. The second
		// answer is the same words with the bracket gone, in
		// reask-stray-bracket, and the same words plus a member the first
		// answer never had in the two refusal modes: a score in
		// reask-adds-score (its first answer carries none) and a second
		// finding in reask-adds-finding. Those two are the om-y85 hazard in
		// miniature — a re-ask that writes a verdict of its own — and om must
		// refuse them (see sameWords).
		n := recordInvocation(prompt)
		if n == 1 {
			if mode == "reask-adds-score" {
				fmt.Println(`{[ "verdict":"request_changes","summary":"one major","findings":[{"severity":"major","path":"a.go","line":1,"title":"first","detail":"one"}]}`)
				return
			}
			fmt.Println(`{[ "score":0.5,"verdict":"request_changes","summary":"one major","findings":[{"severity":"major","path":"a.go","line":1,"title":"first","detail":"one"}]}`)
			return
		}
		switch mode {
		case "reask-adds-score":
			fmt.Println(`{"score":0.9,"verdict":"request_changes","summary":"one major","findings":[{"severity":"major","path":"a.go","line":1,"title":"first","detail":"one"}]}`)
		case "reask-adds-finding":
			fmt.Println(`{"score":0.5,"verdict":"request_changes","summary":"one major","findings":[{"severity":"major","path":"a.go","line":1,"title":"first","detail":"one"},{"severity":"major","path":"b.go","line":2,"title":"second","detail":"two"}]}`)
		default:
			fmt.Println(`{"score":0.5,"verdict":"request_changes","summary":"one major","findings":[{"severity":"major","path":"a.go","line":1,"title":"first","detail":"one"}]}`)
		}
	case "reask-prose", "reask-prose-keeps-prose", "reask-prose-adds-finding", "reask-prose-changes-severity", "reask-prose-changes-score":
		// A prose-wrapped first answer: a document the reviewer meant, with
		// chat around it and one value the punctuation repair cannot quote.
		// The re-ask prompt asks for the bare document, so that is what the
		// second answer is — and om has to accept it, comparing it against
		// the document inside the prose and not against the prose itself
		// (om-y85 review). The two refusal modes answer with the same words
		// apart from one thing the reviewer never wrote: a finding and a
		// severity.
		n := recordInvocation(prompt)
		if n == 1 {
			fmt.Println("Here is my review:\n" +
				`{"score":0.5,"verdict":request_changes,"summary":"one major","findings":[{"severity":"major","path":"a.go","line":1,"title":"first","detail":"one"}]}` +
				"\nLet me know if that helps.")
			return
		}
		switch mode {
		case "reask-prose-keeps-prose":
			// The backend ignored "no prose around it" and kept chatting, but
			// returned the same document. The wrapper is not the verdict, so
			// om still reads it as the first answer's document.
			fmt.Println("Corrected:\n" +
				`{"score":0.5,"verdict":"request_changes","summary":"one major","findings":[{"severity":"major","path":"a.go","line":1,"title":"first","detail":"one"}]}` +
				"\nHope that helps.")
		case "reask-prose-adds-finding":
			fmt.Println(`{"score":0.5,"verdict":"request_changes","summary":"one major","findings":[{"severity":"major","path":"a.go","line":1,"title":"first","detail":"one"},{"severity":"major","path":"b.go","line":2,"title":"second","detail":"two"}]}`)
		case "reask-prose-changes-severity":
			fmt.Println(`{"score":0.5,"verdict":"request_changes","summary":"one major","findings":[{"severity":"critical","path":"a.go","line":1,"title":"first","detail":"one"}]}`)
		case "reask-prose-changes-score":
			fmt.Println(`{"score":0.9,"verdict":"request_changes","summary":"one major","findings":[{"severity":"major","path":"a.go","line":1,"title":"first","detail":"one"}]}`)
		default:
			fmt.Println(`{"score":0.5,"verdict":"request_changes","summary":"one major","findings":[{"severity":"major","path":"a.go","line":1,"title":"first","detail":"one"}]}`)
		}
	case "reask-stray-word", "reask-stray-word-changes-score":
		// A first answer with one bare word after a value, where a separator
		// belongs: "invalid character 'c' after object key:value pair"
		// (om-lltp). No repair can say what the word was, so om asks again.
		// The corrected answer drops the word and is otherwise the same
		// document; the -changes-score mode also changes the score, which the
		// re-ask may not do.
		n := recordInvocation(prompt)
		if n == 1 {
			fmt.Println(`{"score":0.5,"verdict":"request_changes","summary":"one major" c,"findings":[{"severity":"major","path":"a.go","line":1,"title":"first","detail":"one"}]}`)
			return
		}
		if mode == "reask-stray-word-changes-score" {
			fmt.Println(`{"score":0.9,"verdict":"request_changes","summary":"one major","findings":[{"severity":"major","path":"a.go","line":1,"title":"first","detail":"one"}]}`)
			return
		}
		fmt.Println(`{"score":0.5,"verdict":"request_changes","summary":"one major","findings":[{"severity":"major","path":"a.go","line":1,"title":"first","detail":"one"}]}`)
	case "file-answers":
		// Prints the answer file named by the second argument on the first
		// call and the one named by the third on the re-ask, byte for byte, so
		// a test can drive an answer file through Run (om-lltp). Nothing is
		// added to the bytes, so what om saves is exactly what the file holds.
		if len(os.Args) < 4 {
			fmt.Fprintln(os.Stderr, "stub: file-answers requires a first and a re-ask path")
			os.Exit(2)
		}
		path := os.Args[2]
		if recordInvocation(prompt) > 1 {
			path = os.Args[3]
		}
		data, err := os.ReadFile(path)
		if err != nil {
			fmt.Fprintln(os.Stderr, "stub: read answer:", err)
			os.Exit(1)
		}
		os.Stdout.Write(data)
	case "reask-regroups-findings":
		// The corrected answer carries the first answer's words exactly: the
		// closing brace of the first finding is moved after the second one's
		// members, merging two findings into one. Only the findings' shape
		// can tell the two documents apart, which is what this mode is for
		// (om-y85 review).
		n := recordInvocation(prompt)
		if n == 1 {
			fmt.Println("Here is my review:\n" +
				`{"score":0.5,"verdict":request_changes,"summary":"two majors","findings":[{"severity":"major","path":"a.go","line":1,"title":"first","detail":"one"},{"severity":"minor","path":"b.go","line":2,"title":"second","detail":"two"}]}`)
			return
		}
		fmt.Println(`{"score":0.5,"verdict":"request_changes","summary":"two majors","findings":[{"severity":"major","path":"a.go","line":1,"title":"first","detail":"one","severity":"minor","path":"b.go","line":2,"title":"second","detail":"two"}]}`)
	case "reask-spawn-fail":
		// The re-ask om makes is a second spawn of this same argv, so the one
		// way a test can drive Run's spawn-failure branch from a real backend
		// is to make that second spawn impossible: this run answers with one
		// complete-looking object the repair cannot fix (an unquoted value),
		// which earns the re-ask, and then deletes the executable it was
		// started from. A prose-only answer would earn no re-ask at all
		// (om-y85). The test hands the stub a private copy for it, since
		// TestMain builds one binary for the whole package.
		recordInvocation(prompt)
		fmt.Println(`{"score":0.9,"verdict":approve,"summary":"ok","findings":[]}`)
		if err := os.Remove(os.Args[0]); err != nil {
			fmt.Fprintln(os.Stderr, "stub: remove self:", err)
			os.Exit(4)
		}
	case "undeclared":
		// The shape om-uen was filed for: a reviewer that read only the diff
		// reports a symbol the change uses as never declared, though a file
		// the diff does not touch declares it. om must check the claim
		// against the review tree and report it as info; the same claim about
		// a symbol the tree really lacks must keep its major.
		fmt.Println(`{"score":0.55,"verdict":"request_changes","summary":"uses an undeclared symbol","findings":[{"severity":"major","path":"client_test.go","line":6,"title":"failingWriter is used but never declared","detail":"the test uses failingWriter, which the diff never declares"}]}`)
	case "undeclared-pair":
		// One false major and one real one: the false claim is declared
		// outside the change and is lowered, and the credit that lowering
		// earns must not carry the real one over the bar (om-uen).
		fmt.Println(`{"score":0.25,"verdict":"request_changes","summary":"two undeclared symbols","findings":[{"severity":"major","path":"client_test.go","line":6,"title":"failingWriter is used but never declared","detail":"the test uses failingWriter, which the diff never declares"},{"severity":"major","path":"client_test.go","line":9,"title":"ghostSymbol is used but never declared","detail":"the test uses ghostSymbol, which nothing declares"}]}`)
	case "symbolic-line":
		// The shape om-3mn is filed for: a reviewer with no single line to
		// name writes the location in "line" instead — a symbol, or a stage
		// or a shell expression — and once a quoted number. The document is
		// valid JSON and an otherwise approving verdict, so the failure is
		// only ever "cannot unmarshal string into Go struct field
		// Result.findings.1.line of type int", which om reads past rather
		// than dropping the review over.
		fmt.Println(`{"score":0.8,"verdict":"approve","summary":"symbolic locations","findings":[{"severity":"minor","path":"ops/keys.sh","line":"make_key / cleanup","title":"overstated wipe","detail":"reword the claim"},{"severity":"minor","path":"ops/keys.sh","line":"1","title":"undeclared sourcing library","detail":"add a guard"}]}`)
	case "prose-symbolic-line":
		// A symbolic line on top of the prose wrapper: extraction saves the
		// output as it reads it, and the line read rides along after — one
		// artifact named once, two repairs announced.
		fmt.Println("I checked the diff and here is my verdict:")
		fmt.Println(`{"score":0.8,"verdict":"approve","summary":"prose","findings":[{"severity":"minor","path":"ops/keys.sh","line":"granted()","title":"no diagnostic","detail":"write a reason to stderr"}]}`)
	case "unquoted-value":
		// A syntax error the repair must not touch: an unquoted enum
		// value, so the object is not JSON for a reason other than a
		// trailing comma ("invalid character 'a' looking for beginning of
		// value"). The repair removes nothing and the run reports the
		// parse error it had.
		fmt.Println(`{"score":0.9,"verdict":approve,"summary":"ok","findings":[]}`)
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
	case "sleep-signalled":
		// Like "sleep", but writes one byte to the named pipe named by the
		// second argument once its stderr line is out, so a test can cancel
		// on that signal instead of guessing how long start-up takes.
		if len(os.Args) < 3 {
			fmt.Fprintln(os.Stderr, "stub: sleep-signalled requires a signal path")
			os.Exit(2)
		}
		fmt.Fprintln(os.Stderr, "stub: still thinking")
		sig, err := os.OpenFile(os.Args[2], os.O_WRONLY, 0)
		if err != nil {
			fmt.Fprintln(os.Stderr, "stub: open signal path:", err)
			os.Exit(1)
		}
		if _, err := sig.Write([]byte{0}); err != nil {
			fmt.Fprintln(os.Stderr, "stub: write signal:", err)
			os.Exit(1)
		}
		sig.Close()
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

// invocationCountFile is where recordInvocation keeps the number of times the
// stub has run in its working directory.
const invocationCountFile = "stub-invocations"

// recordInvocation leaves the prompt it was given in a numbered file beside
// the working directory's running count, and returns that count — 1 on the
// first run. Run's re-ask is two separate processes, so a test that wants to
// prove there was exactly one of them, and to read the request it carried,
// has nothing in the child's streams to do it with.
func recordInvocation(prompt []byte) int {
	n := 1
	if data, err := os.ReadFile(invocationCountFile); err == nil {
		if prev, perr := strconv.Atoi(strings.TrimSpace(string(data))); perr == nil {
			n = prev + 1
		}
	}
	if err := os.WriteFile(fmt.Sprintf("request-%d", n), prompt, 0o644); err != nil {
		fmt.Fprintln(os.Stderr, "stub: write request:", err)
		os.Exit(1)
	}
	if err := os.WriteFile(invocationCountFile, []byte(strconv.Itoa(n)), 0o644); err != nil {
		fmt.Fprintln(os.Stderr, "stub: write invocation count:", err)
		os.Exit(1)
	}
	return n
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
