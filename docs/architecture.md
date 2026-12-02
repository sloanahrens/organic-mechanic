# How om works

om is a command-line reviewer. `om review` takes a change, asks a configured model for a structured verdict — a score, findings and an approve or request_changes decision — and returns that decision as its exit code, so a gate can read the result without parsing output. The program starts at [cmd/om/main.go](../cmd/om/main.go), whose `main` hands the arguments to `Run` in `internal/cli` ([cli.go](../internal/cli/cli.go)). That package reads the caller's input files; merges configuration from the flags, the reviewed repository's `.om.json` and the operator's user config, with precedence flags > repo file > user file > defaults ([config.go](../internal/config/config.go)); obtains a diff from a base/head pair, a branch or standard input ([gitdiff.go](../internal/gitdiff/gitdiff.go)); assembles a deterministic prompt (the instructions sent to the model) from the diff, the review criteria (its rubric), the depth and the input files ([prompt.go](../internal/prompt/prompt.go)); and runs the reviewer command ([backend.go](../internal/backend/backend.go)). The reviewer command is operator configuration, never the reviewed repository's: the prompt goes to its standard input and exactly one JSON verdict document must come back on its standard output; a nonzero exit, a timeout or unreadable output is an execution error (exit code 2), never a verdict. Because the reviewed checkout is untrusted, the default backend is a `claude` CLI run with a read-only tool allowlist, and the checkout's own settings never load. om validates the returned document against its schema ([verdict.go](../internal/verdict/verdict.go)), rechecks a reviewer claim that a symbol is undeclared against the checkout and lowers a false claim to `info` ([symclaim.go](../internal/symclaim/symclaim.go)), and derives the final decision by comparing the score with the approve threshold. The exit code is 0 for approve, 1 for request_changes and 2 for an execution error; an unobtainable verdict is never an approval, and the full contract is in the [spec](spec.md).

om runs standalone, as a CI step, or as the editorial gate on a Gas Town landing. On a landing, the daemon's landing worker runs `om review` on the merged tree and passes the approve threshold read from the base commit as a flag, so a change cannot move the bar it is judged against; an approve lets the landing proceed, while request_changes puts the findings on the work bead for rework ([landing.md](landing.md)). The older refinery overlay that registered om as a named pre-merge gate is kept for forks in [contrib/gastown](../contrib/gastown/README.md), and the user-facing configuration and backend contract are in the [README](../README.md). One optional input, related history from the history-man tool, is fetched when configured ([histctx.go](../internal/histctx/histctx.go)); every failure there is a warning and the review runs without the section, because the history is enrichment and never a gate.

```mermaid
flowchart TD
    A["om review"] --> B["read caller input files"]
    B --> C["merge config: flags, repo file, user file, defaults"]
    C --> D["acquire diff: base/head, branch, or stdin"]
    D --> E["assemble prompt"]
    E --> F["run backend: prompt in, one JSON verdict out"]
    F --> G["validate verdict; recheck undeclared symbols"]
    G --> H{"approve threshold met?"}
    H -- yes --> I["approve: exit 0"]
    H -- no --> J["request_changes: exit 1"]
    B -. failure .-> K["execution error: exit 2"]
    C -. failure .-> K
    D -. failure .-> K
    F -. failure .-> K
    G -. failure .-> K
```
