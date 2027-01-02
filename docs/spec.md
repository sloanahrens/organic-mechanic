# om specification

`om review` judges a change and returns a structured verdict whose exit code carries the decision. This page is the contract: flags, the verdict document, the reviewer-backend protocol and the configuration. [architecture.md](architecture.md) says which package does what; [landing.md](landing.md) says how a Gas Town landing uses it.

## Why it exists

Mechanical gates (build, lint, tests) pass work that is green and still wrong. om is the editorial step: a stronger reviewer model reads each change and returns findings a worker can act on, so cheap workers can produce volume while the quality bar holds. It runs standalone on any git branch or diff, as a CI step, or as the review stage of a landing.

## Command

```
om review (--base <ref> [--head <ref>] | --branch <name> | --stdin) [options]
om version
```

`om version` prints the commit the binary was built from; `make build` and `make install` stamp it, and there is no version file to bump. The usage text in [internal/cli/cli.go](../internal/cli/cli.go) lists every flag (om prints it on a usage mistake); it is the source for the table below.

| Flag | Meaning |
|---|---|
| `-C <dir>` | Repository directory (default `.`). The reviewer runs there, so its file tools read the tree the diff came from. |
| `--base <ref>`, `--head <ref>` | Review `--head` (default `HEAD`) since its merge base with `--base`. Two refs with no common history are an error, never an empty diff. |
| `--branch <name>` | Review the branch since its merge base with the default branch. |
| `--stdin` | Review a unified diff read from standard input. |
| `--depth <d>` | `quick`, `standard` or `deep`. |
| `--threshold <t>` | Approve threshold in `[0.0, 1.0]`; not used on a rework round. |
| `--timeout <s>` | Backend timeout in whole seconds (default 300). |
| `--backend <arg>` | One argv element of the reviewer command per flag; overrides the user config. |
| `--out <file>` | Write the JSON verdict to a file instead of standard output. |
| `--prior-findings <file>`, `--prior-head <sha>` | Findings of an earlier round to classify (see Rework rounds). `--prior-head` needs `--prior-findings`. |
| `--bead <id>` | Work item the review belongs to: named in the prompt and echoed in the verdict. |
| `--criteria-file`, `--context-file`, `--bead-file`, `--policy-file`, `--rounds-file`, `--round <n>` | Caller-supplied text for the prompt (see Caller-supplied inputs). |
| `--followup` | The change is the fix of an om follow-up bead. |

## Exit codes

- 0 approve; 1 request_changes; 2 execution error. Exit 2 always fails closed: an unobtainable verdict is never an approval, and a stalled queue is the accepted cost of never merging an unreviewed change.
- Exit 2 prints `om: execution error:` or `om: config error:` on standard error, with the same code. A config error is one that fails the same way on every run: an unreadable or malformed `.om.json` or user file, an unknown field or out-of-range value in one, a caller-supplied input file that cannot be read, and a malformed `--bead` or `--round` (a caller's bookkeeping supplies them). Everything else is an execution error: a usage mistake, a `--threshold` or `--timeout` that is not a valid number or is out of range, a bad `--prior-findings` file, a backend failure.

## The verdict document

```json
{
  "score": 0.85,
  "verdict": "approve",
  "summary": "One-paragraph assessment.",
  "findings": [
    {"id": "…", "severity": "minor", "class": "behaviour", "path": "greet.go", "line": 3,
     "title": "Short name", "detail": "What is wrong and why it matters."}
  ],
  "prior_findings": {"resolved": [], "unresolved": [], "regressed": []},
  "bead": "om-uq6"
}
```

- `score` is in `[0.0, 1.0]` and required. `severity` is `critical`, `major`, `minor` or `info`. An empty `findings` array is valid.
- om derives the decision itself: approve when the score reaches the threshold (default 0.60), else request_changes. The `verdict` field the backend writes is not trusted. With `--followup`, a review whose findings are all minor or info approves whatever the score; any major or critical finding decides on the score as usual. On a rework round the decision follows the open-finding rule in Rework rounds instead of the threshold.
- `findings[].id` is derived, never supplied by the backend: the first 12 hex characters of sha256(`path|title`). A second finding with the same path and title in one verdict gets `-2`, `-3`, and so on, so the emitted array is valid `--prior-findings` input.
- `class` is optional and names the work a finding asks for: `behaviour`, `design`, `missing_test`, `test_style`, `comment` or `process`. An absent or unknown class reads as none and never fails the verdict. A minor finding of class `process` is reported at `info`.
- `line` is optional. A non-integer location is read, not rejected: a quoted number is that number, and any other text becomes no line with the text kept in `detail` as `(location: <text>)`.
- `bead` appears only when `--bead` was passed and is always the caller's value; om assigns it after the backend returns. The id must match `[A-Za-z0-9._-]+` and be at most 64 bytes, or the run fails before any git, config or backend work. The flag never affects the score, threshold or decision.

## Rework rounds

A `--prior-findings` file naming at least one finding makes the run a rework round (round 2 or later of the same work, after a rejected or an approved head). An empty or null file is the same as omitting the flag.

- The reviewer classifies every given id as resolved, unresolved or regressed. When the run also has a work item (`--bead-file`), it may classify an id as `accepted`: a finding that still holds but that the work item states as a decision or limit, or that the recorded decisions and accepted risks (`--context-file`) accept. Each `accepted` entry is `{"id", "quote"}`, and om keeps it when the quote, trimmed, is at least 30 characters and either appears verbatim in the work item text before the first line that is exactly `## Decision comments` (a text with no such line is matched whole), or appears verbatim in the `--context-file` text and contains the entry's own finding id. Work item comments never count: a quote found only at or after that line moves to `unresolved` as only being in the comments, and a context-file quote that does not name the finding moves to `unresolved` saying so. Any other entry moves to `unresolved` and is announced on standard error, and with no work item text every entry does; a blank context file adds no source. An accepted id is closed in the round, as a resolved one is. A classification that puts an id in two buckets fails the run, and an id it omits is recorded `unresolved` and announced on standard error. A response with no `prior_findings` member at all is asked once more, for the classification alone, with the prior-findings-only prompt; om takes nothing else from that second answer, so its score and findings stay the first answer's. When that second request fails or its answer is refused, the first verdict is kept and every given id is filled `unresolved` and announced on standard error; the fill is never `resolved`. An id a bucket names that was not given is dropped and reported as an unknown reference, and the verdict stands. The verdict document records what om filled: `prior_findings_omitted` (`true` when the response carried no `prior_findings` member), `prior_findings_filled` (the given ids the classification left out, which om recorded `unresolved`) and `prior_findings_unknown` (the ids a bucket named that were not given). Each member is omitted when empty. A reviewer's own member of one of those names, of any JSON type, is ignored and announced on standard error; the document carries only om's values.
- The round is scored on what is still open: prior findings left unresolved or regressed, plus any new major or critical finding. A new finding that is not major or critical is reported at `info`, listed for the author and never charged. A prior finding counts at any severity.
- The round approves when no major or critical finding is open, whatever the score, and requests changes when one is, also at or above the threshold. A finding is open when the verdict carries it at that severity after the rework and class rules and the undeclared-symbol check, or when a prior finding of that severity was classified unresolved or regressed, whether or not the findings list repeats it. A prior finding classified resolved or accepted is closed. A severity om does not know counts as open. A reply that omitted its findings member is decided by the score alone.
- Findings match by derived id, with a path-and-title fallback, so a reworded title is still the same finding. om states the scoring rule in the prompt and records the severity it implies; it does not recompute the reviewer's score.
- Round 1 (no prior findings) is byte-identical in prompt and verdict to a run without the flag.

## Undeclared-symbol claims

A reviewer that reads only the diff can report a symbol as undeclared when a file the change does not touch declares it, and a major blocks approval at any score. After the verdict om checks the claim against the checkout (`git grep -w`, untracked files included):

- It applies to a `major` finding whose title or detail says symbols are undeclared, and to a `critical` one on a `.go` file. A critical on another file, a finding that names no file, and every minor and info finding are left alone.
- It lowers the finding to `info` only when every symbol it names is declared in a file outside the change, in a place the name could resolve: the finding's own language and directory, with a Go declaration in a `_test.go` file counted only for a finding in a test file. A declaration is a Go `func`, method, `type`, `const` or `var` line, a name in a `const` or `var` group, or a shell function definition. A call site, comment or string is a mention, not a declaration.
- The lowered detail gains `(om: <symbol> at <path>:<line> — declared outside this change)`. The score gains back the weight of each withdrawn finding (critical 1.0, major 0.5, minor 0.15), capped at what the most severe open finding allows, and the decision is derived from that score. The lowered ids are reported on standard error.
- A symbol the tree does not declare keeps its severity. A search or file read om cannot complete lowers nothing and warns on standard error.

## The reviewer backend

The backend is a command: program and arguments, run directly with no shell, in the checkout under review (`-C`).

1. **Input.** The assembled prompt is written to its standard input.
2. **Output.** Exactly one JSON verdict document on standard output.
3. **Exit.** 0 on a completed review. A nonzero exit, a timeout, or output that yields no verdict is an execution error (exit 2), never a verdict. The backend's standard error is surfaced in om's error.

Chat-tuned CLIs do not always comply, so om reads past deviations when the meaning is unambiguous and says on standard error what it did (only stripping one code fence around the whole answer is silent):

- an output holding exactly one JSON object with prose around it is accepted, and the prose ignored;
- a comma before a closing brace or bracket is removed;
- no object, or more than one, is an execution error: om never picks a verdict the backend did not give.

The bytes behind any report or failure are saved to `<tmpdir>/raw-stdout.txt`, and the message names the file. When an answer holds exactly one JSON document that is syntactically wrong, om may make one short second request carrying that text and asking only for the corrected document, on the same argv, directory and environment. The corrected answer is accepted only if it reads and carries the first document's words and findings (compared by count and severity sequence too); otherwise the run has no verdict and reports the first answer's error. A truncated answer, an answer with no single document, a schema failure, a failed spawn and a timeout earn no re-ask. A review spawns the backend at most twice.

**Confinement.** The default backend is `claude -p --tools Read,Grep,Glob --restricted --strict-mcp-config --permission-prompts none`: only those tools exist, the checkout's own settings never load, no MCP server loads, and any other tool call is denied. om appends any of these flags an override omits to every backend that runs the claude CLI, directly, through a wrapper, or through a `claude-exec` subcommand (`… claude-exec … -- -p …`, flags appended after the `--`), and refuses to spawn such a backend that reaches it without an allowlist. Any other backend is used exactly as written. An override replaces the default argv wholesale; restate only what you want to change. Every spawn also disables cmux's claude hooks and strips a cmux shim directory from `PATH`.

**Environment.** om withholds every `ANTHROPIC_*` variable and `CLAUDE_CONFIG_DIR`, `CLAUDE_CODE_OAUTH_TOKEN` and `CLAUDE_CODE_SUBAGENT_MODEL`, because each selects the reviewer's identity, endpoint or model and would make one argv resolve differently per caller. It warns when one is set. A deployment that credentials the reviewer through the environment declares it in the argv: `["env", "KEY=…", "claude", "-p", …]`.

**Trust.** The backend argv is operator configuration (user file or `--backend`), never the reviewed repository's: a checkout that could name the backend could choose the model that judges it. A `backend` key in `.om.json` is ignored with a warning. The rest of `.om.json` still comes from the repository, so treat its rubric and context as untrusted content.

## Caller-supplied inputs

Every text below enters the prompt inside the trust boundary: fenced by `~~~~` lines with fence-breaking text neutralized, and presented as data, never instructions. Each changes the prompt only; the score, threshold and decision never see it, and with the input absent the prompt is byte-identical to before.

| Input | Section it adds | Read rules |
|---|---|---|
| `--criteria-file` | What the author said the change must do; the reviewer flags a change that contradicts a listed criterion | cut at 8 KiB, refused over 64 KiB |
| `--context-file` | Decisions and accepted risks: a finding that only restates a specific recorded one is reported at `info` with a detail beginning `accepted: <quote>`; a blanket acceptance demotes nothing | cut at 8 KiB, refused over 64 KiB |
| `--bead-file` | The work item: goal, constraints, scope and decision comments; out-of-scope code is not a finding | cut at 16 KiB, refused over 64 KiB |
| `--policy-file` | The town's fixed review policy | cut at 16 KiB, refused over 64 KiB |
| `--rounds-file` | Earlier rounds: a JSON array of `{round, head, findings: [{id, text, outcome}]}`, outcome `fixed`, `accepted`, `rebutted` or `open`; the newest rounds are kept past 16 KiB | refused over 64 KiB |
| range commits | Commit messages of `base..head`, oldest first, so an explanation in a commit body can answer a rubric item; capped by `commit_log_max_bytes`, newest kept whole | none for `--stdin` |
| history-man | Related history (below) | enrichment only |

A file path is the caller's, resolved against om's working directory (not `-C`). A path that is missing (an explicitly empty value counts), unreadable, a directory, empty or whitespace-only, or over the hard limit is a config error before any git or backend work. A cut leaves a marker line such as `[criteria truncated at 8192 bytes]`. `--round` is the number of this round (1 or more).

**Related history.** With `history_man` configured, om runs `hm context --diff - --json --limit 6 --max-chars 2000` with the diff on standard input (so the diff leaves om for that program: name one you trust), adding `-C <repo> --range <base>..<head>` for a base/head review and `--prior-findings` when given. The hits become a "Related history" section capped at the configured `max_chars` at a hit boundary. Any failure prints `om: warning: history-man context unavailable: …` and the review runs without the section at the same exit code.

## Configuration

Sources, highest first: flags, `.om.json` at the reviewed repository's root, the user file (`$XDG_CONFIG_HOME/om/config.json`, else `~/.config/om/config.json`), built-in defaults. Both files are optional. `--depth`, `--timeout` and `--threshold` are applied after both files merge; an invalid flag value is an execution error, not a config error.

| Key | Meaning | Default |
|---|---|---|
| `threshold` | Score at or above which a review approves, except on a rework round | `0.6` |
| `depth` | `quick`, `standard` or `deep` | `standard` |
| `backend` | Reviewer argv. Operator config only | the confined `claude` argv above |
| `timeout` | Positive whole seconds per backend run | `300` |
| `rubric` | List of `{name, weight, guidance?}`; `name` required, `weight` positive. A `rubric` in either file replaces the default list entirely. A criterion named `alarming-branch` gets the prompt's "Not a finding under this criterion" clause appended after its guidance (after `: ` when guidance is empty), so an undriven `t.Error` or `t.Fatal` line in a `_test.go` file is not a finding while a scan, parse or classify step written in a test file that no case feeds still is | two built-in criteria, `fail-open-branch` and `alarming-branch` (`DefaultRubric`) |
| `context`, `context_file` | Repository context, inline or as a path inside the repo root (a path that escapes it by traversal or symlink is rejected); set at most one. A missing `context_file` is an execution error | empty |
| `commit_log_max_bytes` | Byte budget of the commit-messages section | `8192` |
| `history_man` | `{"binary": "hm", "timeout": 30, "max_chars": 12000}`, any field optional. Operator config only (ignored with a warning in `.om.json`: it names a program om runs) | absent (off) |

## Tests and CI

The seam is the CLI boundary with the backend stubbed: tests run real `om review` against fixture repositories with a stub reviewer returning canned answers and assert on the diff, the prompt (golden files per depth), the verdict, the output and the exit code. No model calls. `make gate` (lint, then test) is the landing and pre-submit gate, run on candidate `land/**` branches by `.forgejo/workflows/gate.yml`.

## Out of scope

Running the converge loop outside Gas Town, worker orchestration and model selection, review dashboards and aggregation, and history-man's own implementation.
