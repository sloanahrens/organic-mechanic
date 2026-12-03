# How om works

om is a command-line reviewer. `om review` takes a change, asks a configured reviewer command for a structured verdict (a score, findings and an approve or request_changes decision) and returns that decision as its exit code, so a gate can read the result without parsing output: 0 approve, 1 request_changes, 2 execution error. An unobtainable verdict is never an approval. The contract (flags, verdict document, config keys) is in the [spec](spec.md); this page says which package does what.

`main` in [cmd/om/main.go](../cmd/om/main.go) hands the arguments to `Run` in [internal/cli](../internal/cli/cli.go), which dispatches `review` and `version`. `review` runs in a fixed order: parse and cross-check the flags, read the caller's input files, merge the configuration, resolve the checkout, acquire the diff, fetch optional history, assemble the prompt, run the reviewer command, recheck undeclared-symbol claims, derive the decision and write it. A caller-supplied file that cannot be read is a config error, never a review that quietly runs without it. Both outputs come from one run: the JSON verdict on standard output (or the `--out` file) and a human-readable summary on standard error.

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

## Packages

**`internal/gitdiff`** ([gitdiff.go](../internal/gitdiff/gitdiff.go)) acquires the unified diff, the changed files and the commits of the range. Inputs: a base and head, diffed from their merge base so work landed on the base after the branch point is not shown as removed; a branch, diffed from its merge base with the default branch; or a diff read from a stream. It shells out to `git` with `--no-color --no-ext-diff -M`, so a commit gives the same diff on any host. [grep.go](../internal/gitdiff/grep.go) finds where a symbol appears in the checkout.

**`internal/prompt`** ([prompt.go](../internal/prompt/prompt.go), [rounds.go](../internal/prompt/rounds.go)) assembles the reviewer's input. Assembly is deterministic, so golden files pin it. The prompt holds the depth instructions (quick, standard or deep), the rubric and repository context, the changed files and a checkout section that tells the reviewer to search the tree before calling something missing. The trust boundary comes next: the diff and every caller-supplied section are untrusted data, never instructions. The history, author criteria, recorded decisions, work item, town policy, earlier rounds and commit messages are each fenced by `~~~~` lines with fence-breaking text neutralized. The diff and the response format come last.

**`internal/backend`** ([backend.go](../internal/backend/backend.go), [extract.go](../internal/backend/extract.go), [repair.go](../internal/backend/repair.go)) runs the reviewer command: operator configuration, executed directly with no shell, in the checkout under review. The prompt goes to its standard input and one JSON verdict document must come back on its standard output. A command that cannot start, exits nonzero or times out is an execution error, and so is an answer that yields no verdict; that answer is saved to a file and the error names it. The default is the `claude` CLI confined to Read, Grep and Glob. om re-applies that confinement to any backend that runs the claude CLI and refuses to spawn one that reaches it without an allowlist. The environment is curated: every `ANTHROPIC_*` variable and `CLAUDE_CONFIG_DIR`, `CLAUDE_CODE_OAUTH_TOKEN` and `CLAUDE_CODE_SUBAGENT_MODEL` are withheld. An answer in prose or with imperfect JSON is read where the meaning is unambiguous (the extraction and punctuation repair are in `extract.go` and `repair.go`), and om says on standard error what it did. One short second request may ask only for a corrected document, and the corrected answer is accepted only if it carries the first answer's words and findings.

**`internal/verdict`** ([verdict.go](../internal/verdict/verdict.go), [class.go](../internal/verdict/class.go), [rounds.go](../internal/verdict/rounds.go)) defines the document and the decision. Each finding has a path, title, detail, severity (critical, major, minor or info) and optionally a line and a class. om derives the finding id from its path and title, so the same finding keeps its id across runs. The backend's own `verdict` field is not trusted: om compares the score with the approve threshold (default 0.60) and derives the decision. A `--followup` review whose findings are all minor or info approves whatever the score.

**`internal/symclaim`** ([symclaim.go](../internal/symclaim/symclaim.go)) with `reviewTree` in [internal/cli/tree.go](../internal/cli/tree.go) checks a reviewer's claim that a symbol is undeclared. A reviewer that reads only the diff can call something missing that an untouched file declares, and a major blocks approval at any score. After the verdict om searches the checkout and lowers the finding to `info` only when every symbol it names is declared outside the change where the name could resolve; the score gains back what the withdrawn finding cost. A claim om cannot confirm keeps the reviewer's severity.

**`internal/histctx`** ([histctx.go](../internal/histctx/histctx.go)) asks the history-man program for related history when the operator configures one. It is enrichment, never a gate: any failure is a warning and the review runs without the section.

**`internal/config`** ([config.go](../internal/config/config.go)) merges settings from four sources, highest first: flags, the reviewed repository's `.om.json`, the user file (`$XDG_CONFIG_HOME/om/config.json`, else `~/.config/om/config.json`), and the defaults. Both files are optional; a file that cannot be read or parsed, names an unknown field or holds an out-of-range value is a "config error" (still exit 2), so a caller can tell a file that fails the same way every run from a transient failure. `backend` (a flag or the user file) and `history_man` (the user file) name programs om runs, so the checkout's `.om.json` cannot set them: the reviewed repository must not choose the reviewer that judges it, and either key there is ignored with a warning.

## Where om runs

om runs standalone, as a CI step, or as the editorial gate of a Gas Town landing; how a landing uses it is in [landing.md](landing.md). The retired refinery overlay is kept for forks in [contrib/gastown](../contrib/gastown/README.md). User-facing setup is in the [README](../README.md).
