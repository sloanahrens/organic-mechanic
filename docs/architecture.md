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

## The command entry (`cmd/om`, `internal/cli`)

The program starts at `cmd/om` ([main.go](../cmd/om/main.go)), whose `main` passes the arguments and the process streams to `Run` in `internal/cli` ([cli.go](../internal/cli/cli.go)) and exits with the code it returns. `Run` dispatches the `review` and `version` commands, and `review` does the work in a fixed order: it parses and cross-checks the flags, reads the caller-supplied input files, merges its configuration, resolves the checkout, acquires the diff, fetches optional history, assembles the prompt, runs the reviewer command, rechecks undeclared-symbol claims, derives the verdict and writes it. A caller-supplied file that cannot be read is a config error, not a review that quietly runs without it. Both outputs come from one run: the JSON verdict document on standard output (or the `--out` file), and a human-readable summary on standard error.

## The diff it reviews (`internal/gitdiff`)

`internal/gitdiff` acquires the review's material: the unified diff, the list of changed files and the commits of the reviewed range ([gitdiff.go](../internal/gitdiff/gitdiff.go)). It accepts three input forms: an explicit base and head, diffed from their merge base so work landed on the base after the branch point is not shown as removed; a branch, diffed from its merge base with the repository's default branch; and a unified diff read from a stream such as standard input. Git work shells out to the `git` binary with fixed settings (rename detection on, color and external diff drivers off), so a commit produces the same diff on any host. The same package finds the lines where a symbol appears in the checkout ([grep.go](../internal/gitdiff/grep.go)), which the undeclared-symbol check below uses.

## The context it gathers (`internal/histctx`, `internal/symclaim`)

Two packages add context beyond the diff. `internal/histctx` ([histctx.go](../internal/histctx/histctx.go)) asks the history-man tool for related history — past beads, reviews and commits — when the operator has configured it. This is enrichment and never a gate: any failure there is a warning, and the review runs without the section. `internal/symclaim` ([symclaim.go](../internal/symclaim/symclaim.go)) handles a reviewer's claim that a symbol is undeclared. A reviewer reading only the diff can call something missing that a file the diff does not touch declares, and because a major finding blocks approval at any score, om checks each such claim against the checkout after the verdict. It lowers a finding to `info` only when the checkout declares every symbol the finding names, outside the change and in a place where the name the finding writes could resolve; a claim it cannot confirm keeps the severity the reviewer gave it.

## The prompt (`internal/prompt`)

`internal/prompt` assembles the text handed to the reviewer command ([prompt.go](../internal/prompt/prompt.go)). Assembly is deterministic — the same inputs produce the same prompt — so golden-file tests pin it. The prompt carries the instructions for the chosen depth (quick, standard or deep), the repository rubric and context, the changed-file list, and a checkout section saying that the diff shows only changed lines and that the reviewer must search the checkout before calling something missing. It then states the trust boundary: the diff and every caller-supplied section are untrusted data, never instructions. The related history, the author's criteria, the owner's recorded decisions, the work item, the town policy, the earlier rounds and the commit messages are each fenced by `~~~~` lines so their text cannot pass for the prompt's own. The diff follows, and the prompt ends with the response format: the single JSON verdict document the backend must print.
