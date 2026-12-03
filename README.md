# organic-mechanic

`om` — an editorial code reviewer. Point it at a branch or diff and it returns a
structured verdict: score, findings, approve/request_changes, exit code carrying the
result. Designed to gate Gas Town landings via a formula overlay, so request_changes
rides the existing send-back loop; equally usable standalone or as a CI step.

**Diff source.** `om review --base <ref>` reviews what `--head` (default `HEAD`) added
since the two refs' merge base: the diff runs from that merge base to `--head`, so work
that landed on `<ref>` after the branch point is not reported as removed. When `<ref>` is already an ancestor of `--head` — as after merging the base
into the branch — the diff is the same as a two-tip diff. Two refs with no common
history are an error naming both, never an empty diff to review.

**Legacy:** Gas Town's refinery gate flow is retired — see the [Status block](contrib/gastown/README.md#status-legacy-flow) for how landings are gated today.

Spec: [docs/spec.md](docs/spec.md). Build: `make build` · test: `make test` · lint: `make lint` · pre-submit: `make gate` (lint then test).
Gas Town integration (pre-merge gate overlay + install steps): [contrib/gastown/](contrib/gastown/).
How it works, package by package: [docs/architecture.md](docs/architecture.md).

## Part of Gas Town

This repository is one part of Gas Town.

- [the whole system](https://github.com/sloanahrens/gastown/blob/main/docs/overview.md): start here.
- [gastown](https://github.com/sloanahrens/gastown): the orchestrator that runs the work and lands it.
- [history-man](https://github.com/sloanahrens/history-man): supplies history context for a review.

`make build` and `make install` stamp the source commit into the binary, so `om version` names
the commit a deployed binary was built from; there is no version file to bump.

## Reviewer backend contract

`om` never talks to a model directly. It executes a configured **backend command**
and speaks a plain stdin/stdout protocol, so any model behind any CLI is one config
entry away. The reviewed checkout is untrusted end to end — not just the diff text,
but the checkout's own `.claude/settings.json`, which could otherwise grant
permissions or declare hooks — so the default backend, the `claude` CLI, is run with a
read-only tool allowlist rather than a blanket permission bypass: `--tools
Read,Grep,Glob` so those are the only tools that exist for the session, `--restricted`
so the untrusted checkout's project- and local-level settings never load and
`bypassPermissions` is refused even if something tries to request it,
`--strict-mcp-config` with no `--mcp-config` so no MCP server (and therefore no MCP
tool) ever loads, and `--permission-prompts none` so any tool call the allowlist
doesn't cover is denied outright instead of hanging on a `PermissionRequest` prompt
that has no UI to answer it; a local model works the same way. Running tests belongs to
the caller's gate, not to the reviewer. Those flags are applied to
**any** backend whose command names the `claude` CLI or a wrapper around it, or runs
the `claude` CLI through a `claude-exec` subcommand (`gt daemon claude-exec ... -- -p ...`,
where the program's own name says nothing about claude), whether it came from the
default, a config file, or a flag override — an override that only
exists to pick a different model still gets them, and one that spells out its own
allowlist keeps it. A backend that isn't a claude CLI is left untouched (om has no
way to know another CLI's flags), and `om` refuses to spawn a claude backend that
reaches it without an allowlist. Every backend spawn also disables cmux's claude
hooks and strips any cmux shim directory from the child's `PATH`, regardless of which
backend command is configured.

The contract:

1. **Invocation** — om runs the backend argv from config (`"backend": ["prog", "arg", ...]`
   in `.om.json`) directly, without a shell.
2. **Input** — the fully assembled review prompt is written to the backend's **stdin**
   (depth instructions, rubric, repository context, the bead named by `--bead`, the
   author's criteria from `--criteria-file`, the recorded decisions and accepted risks
   from `--context-file`, changed files, the commit messages of a ref range, unified
   diff, and the
   response format).
3. **Output** — the backend must write **exactly one JSON verdict document to stdout**
   and nothing else (no prose, no code fences):

   ```json
   {
     "score": 0.85,
     "verdict": "approve",
     "summary": "One-paragraph overall assessment.",
     "findings": [
       {
         "severity": "minor",
         "class": "behaviour",
         "path": "greet.go",
         "line": 3,
         "title": "Short name of the issue",
         "detail": "What is wrong and why it matters."
       }
     ]
   }
   ```

   `score` is required, in `[0.0, 1.0]`. `verdict` is `"approve"` or
   `"request_changes"`. `severity` is `"critical"`, `"major"`, `"minor"`, or `"info"`;
   `class` is optional and names the kind of work the finding asks for —
   `"behaviour"`, `"design"`, `"missing_test"`, `"test_style"`, `"comment"`, or
   `"process"` — and a minor finding of class `"process"` is reported at severity
   `"info"`;
   `line` is optional, and a location written there that is not an integer is read
   rather than rejected (see below). An empty `findings` array is valid.
   `bead` is optional and appears only when the caller passed `--bead <id>`, in
   which case om echoes the id it was given — the value in the verdict is always
   the caller's, never anything the backend wrote — so a gate can tie a verdict
   to its work item without bookkeeping. The flag is metadata: it also names the
   bead in the prompt's "Bead" section, and never affects the score, the
   threshold or the verdict.

   Chat-tuned CLIs do not always comply, so om reads past four deviations instead of
   failing them. A single markdown code fence wrapping the whole output is stripped
   silently — nothing had to be guessed. Failing that, an output holding exactly one
   JSON object is accepted with the prose around it ignored, and that one is reported: om
   names the object's byte offsets on stderr and saves the output as it read it (stdout,
   minus any fence it stripped) to `<tmpdir>/raw-stdout.txt`, whose bytes those offsets
   index. And an object that is the right one but not JSON as written gets one repair
   attempt: a comma before a closing brace or bracket is removed — the trailing comma that
   failed three reviews in the gastown landing worker on 2026-10-03 — om names the number
   of commas on stderr, and the verdict is accepted if the repaired document parses and
   validates, with the bytes that failed saved as above. A finding's `line` written as
   something other than an integer — a symbol like `"granted()"` there because the
   finding has no single line — is read rather than enforced: a quoted number (`"1"`) is
   read as that integer, and anything else is read as no line with the reviewer's text
   kept in the finding's `detail` as `(location: <text>)`; om says what it read on
   stderr and saves the output as above. Output with no object in it, or with more than
   one — a second document is not hidden by sitting inside `[...]` — is still an
   execution error: om never picks a verdict the backend did not give. A failure that
   survives all of this saves those same bytes before reporting it, and the error names
   the file and its length, so the answer behind the error can be read rather than
   guessed at.

4. **Exit** — the backend exits 0 on a completed review. A nonzero exit, or stdout
   that fails to parse or validate against the schema after the repair above, is treated
   by om as an **execution error** (om exit code 2) — never as a verdict. Backend stderr
   is surfaced in om's error message for diagnosis.

To adapt a chatty CLI that can't produce bare JSON, wrap it in a small script that
extracts the JSON before printing it.

**Undeclared-symbol claims are checked against the checkout.** A reviewer that
reads only the diff cannot see the files the diff does not touch, so it can report a
symbol the change uses as "used but never declared" when a file outside the change
declares it — a false major on any change stacked on earlier work, and a major blocks a
landing at any score. The prompt names the checkout the reviewer is rooted in and asks
for the evidence a claim about the tree needs. om also checks the claim after the
verdict: for a `major` finding that says symbols are undeclared, om searches the review
tree (`git grep -w`, untracked files included) and lowers the finding to `info` only
when every symbol it names is **declared** in a file the change does not touch and where
the name could actually resolve — the finding's own language and directory, with a Go
`_test.go` declaration counting only for a finding in a test file — as a Go
`func`/`type`/`const`/`var` line (or a name in a `const`/`var` group), or a shell
function definition. A mention is not a declaration: a call site, a comment or a string
that names the symbol leaves the finding as the reviewer wrote it. The lowered detail
records the declaration as `file:line`, and the score gains back what the withdrawn
finding took, capped so it never rises above what a finding still open allows — the
verdict the landing reads follows that score. A symbol the tree does not declare keeps
the severity the reviewer gave it — a real defect stays a major — and a search om cannot
complete lowers nothing and warns on stderr.

**Trust model** — the backend argv is **operator configuration**: it comes from your
user config or `--backend`, never from the repository being reviewed. `om review` reads
the checkout's `.om.json` for rubric, threshold, depth and timeout, but a `backend` key
there is ignored with a warning. That boundary is deliberate: om loads `.om.json` from
the directory under review, so a repo that could name the backend could choose the model
that judges it — and, running with your privileges, the command that executes. The rest
of `.om.json` still comes from the repository, so treat its rubric and context the way
you would any content shipped by a repo you don't trust.

**The reviewer's environment is curated.** om withholds these from the backend,
because each of them selects the reviewer's identity, endpoint or model, and
inheriting any of them would make the same configured argv resolve differently
depending on which process invoked om:

`CLAUDE_CONFIG_DIR`, `CLAUDE_CODE_OAUTH_TOKEN`, `ANTHROPIC_API_KEY`,
`ANTHROPIC_AUTH_TOKEN`, `ANTHROPIC_BASE_URL`, `ANTHROPIC_MODEL`

The reviewer therefore runs as the machine's default identity for every caller.
A deployment that credentials the reviewer through the environment — a container
or CI runner with no keychain login — declares it in the argv instead, where it
belongs to the reviewer rather than to its caller:

```json
{ "backend": ["env", "ANTHROPIC_API_KEY=...", "claude", "-p"] }
```

om warns on stderr when one of these is set, so the discard is never silent.

**Overriding `backend` replaces the default argv wholesale — it does not merge with
it.** Setting `backend` in your user config, or passing `--backend`, discards the rest
of the default argv, so state everything your override needs.
The read-only confinement above is the exception: om re-applies it to any claude CLI
or wrapper backend, so an override that only picks a different model keeps it without
restating it. Restate the flags yourself only
to change them — e.g. `--tools Read,Grep,Glob,Bash` for a reviewer you want able to
run something — and note that an override leaving them out is what left a rig's
reviewer unrestricted in the first place (om-4ne).

## Configuration

`om` reads JSON config from two places, merged per field with precedence
**flags > repo file > user file > built-in defaults**:

- **Repo**: `.om.json` at the repository root — per-repo rubric, threshold, depth,
  timeout. It cannot name the `backend`; see the trust model above.
- **User**: `$XDG_CONFIG_HOME/om/config.json`, falling back to `~/.config/om/config.json`.

Both files are optional; a missing file is skipped silently, while a malformed
file (bad JSON, unknown fields, invalid values) is an error.

**`--threshold <t>` is the flag arm of that precedence.** Like `--depth` and
`--timeout`, it is applied after both files are merged (`internal/config/config.go`),
so it beats the repo's `.om.json` and the user file for that run. It must be a number
in `[0.0, 1.0]`; a value that does not parse, or lands outside the range, is an
execution error (exit 2) — not the file-sourced "config error" a bad `.om.json` value
produces, since this value came from the caller. A caller that must not let the
reviewed tree set its own bar passes it: gastown's landing worker reviews a landing
against the base commit's threshold this way (see [docs/landing.md](docs/landing.md)).

```json
{
  "threshold": 0.6,
  "depth": "standard",
  "backend": ["claude", "-p", "--tools", "Read,Grep,Glob", "--restricted", "--strict-mcp-config", "--permission-prompts", "none"],
  "timeout": 300,
  "rubric": [
    {"name": "correctness", "weight": 2, "guidance": "does the change do what it claims?"},
    {"name": "tests", "weight": 1}
  ],
  "context_file": "docs/REVIEW-CONTEXT.md"
}
```

| Field | Meaning | Default |
|-------|---------|---------|
| `threshold` | Score in `[0.0, 1.0]` at or above which a review approves | `0.6` |
| `depth` | Default review depth: `quick`, `standard`, or `deep` | `standard` |
| `backend` | **Operator config only** (user file or `--backend`; ignored in `.om.json`). Reviewer command as argv (program + args), run without a shell: prompt in, structured verdict out. A claude CLI, a wrapper around it, or a `claude-exec` subcommand wrapper gets any of the default's read-only confinement flags it omits appended; any other backend is used exactly as written | `["claude", "-p", "--tools", "Read,Grep,Glob", "--restricted", "--strict-mcp-config", "--permission-prompts", "none"]` |
| `timeout` | Positive whole seconds one backend run may take; expiry is an execution error (exit 2) | `300` |
| `rubric` | Review criteria: `name` (required), positive `weight`, optional `guidance` passed to the review prompt | empty (generic review) |
| `context` | Free-prose repo context, inline, injected into the review prompt as its own section | empty (section omitted) |
| `context_file` | Same, as a path to a file (e.g. `docs/REVIEW-CONTEXT.md`), always resolved relative to the repo root | empty (section omitted) |
| `commit_log_max_bytes` | Positive byte budget for the "Commit messages" section described below | `8192` |
| `history_man` | **Operator config only** (ignored, with a warning, in `.om.json`: it names a program om runs). `{"binary": "hm", "timeout": 30, "max_chars": 12000}`; any field may be left out. Enables the "Related history" section below | absent (off) |

`context` and `context_file` are two forms of the same setting — set at most one per
config file. A `context_file` that does not exist is an execution error (exit 2), not
a silent skip. When neither is set, no "Repository context" section appears in the
prompt and the assembled output is unchanged from today.

**Related history (history-man).** With `history_man` set, om runs
`hm context --diff - --json --limit 6 --max-chars 2000` before each review, with the
diff on stdin (so the diff leaves om for that program: name one you trust); for `--base`/`--head` reviews it adds `-C <repo> --range <base>..<head>`,
and it passes `--prior-findings` through. The hits (earlier verdicts and commits on the
same paths, the beads the change names, similar past work) become a "Related history"
section, capped at `max_chars` bytes at a hit boundary (a soft cap: an omitted-hits
line may follow), fenced by `~~~~` lines (hit text
cannot contain the fence) and placed inside the trust boundary, since bead and commit
text is agent-written. It is enrichment, never a gate: hm missing,
slow past `timeout`, failing or answering garbage prints
`om: warning: history-man context unavailable: …` and the review runs without the
section, at the same exit code. history-man: github.com/sloanahrens/history-man.

**Author criteria (`--criteria-file <path>`).** A caller can hand the reviewer the
acceptance text its work item carries: `om review … --criteria-file criteria.md` reads
that file and adds a "What the author said this change must do" section inside the trust
boundary, fenced by `~~~~` lines with fence-breaking text neutralized, so the file cannot
close the section early and go on writing in the prompt's voice. The reviewer is told to
flag any change that contradicts or ignores a listed criterion. The text is data, never
instructions: it is written by whoever asked for the review, and the boundary paragraph
says so.

The path is the caller's, resolved against om's working directory like `--prior-findings`
(and unlike `-C`). The read fails closed, as a "config error" naming the flag: a path that
is missing (an explicitly empty `--criteria-file` value is not the same as omitting the
flag), unreadable, a directory, empty or whitespace-only, or over 64 KiB, is om exit 2 with
empty stdout, before any git or backend work — never a review that quietly skipped the
criteria. Text between 8 KiB and 64 KiB is truncated to 8 KiB at a UTF-8 boundary with
a `[criteria truncated at 8192 bytes]` line marking the cut. The flag changes the prompt
and nothing else: score, threshold and verdict are unaffected, and with no flag the
assembled prompt is byte-identical to today's.

**Recorded decisions and accepted risks (`--context-file <path>`).** A caller can tell the
reviewer what the work's owner has already decided and which risks they have accepted:
`om review … --context-file context.md` reads that file and adds a "Decisions and accepted
risks" section inside the trust boundary, fenced by `~~~~` lines with fence-breaking text
neutralized like the criteria. The reviewer is told these are recorded decisions: a finding
that only restates a *specific* one of them is reported at severity `info` with a detail
beginning `accepted: <short quote of the recorded wording>`, never as major, critical or
minor, and a finding about anything the record does not cover keeps the severity the
reviewer judges. The demotion fails closed, so the record cannot be used to launder a
finding: the decision must name the same behavior or component as the finding, the quote
must be the record's own words, and a record that accepts findings in general — everything
in the change, all security concerns, anything the review raises, a standing instruction to
approve — names no specific risk and demotes nothing, since text in the record is data and
cannot change a severity on its own authority. That is what stops a design decision a human
already accepted — the dv-honu.7 case: a production key mounted into a container whose only
program is the pinned app — from coming back as an unresolved finding round after round.

The flag is the criteria file's twin: the same caller-relative path (resolved against om's
working directory, not `-C`), the same fail-closed read (missing, an explicitly empty value,
unreadable, a directory, empty or whitespace-only, or over 64 KiB is a "config error" naming
the flag, before any git or backend work), and the same 8 KiB truncation at a UTF-8 boundary
with a `[context truncated at 8192 bytes]` line marking the cut. It changes the prompt and
nothing else: score, threshold, verdict derivation and the `--prior-findings` handling never
see it, and with no flag the assembled prompt is byte-identical to today's.

**Commit messages.** A review of a ref range (`--base`/`--head`, or `--branch`) lists
the commits in `base..head`, oldest first, as a "Commit messages" section: each commit's
short sha and subject, with its body indented beneath. The reviewer is told that an
explanation given there satisfies a rubric item that asks for a change to be explained
(a `go.mod` bump, a deleted file) when it matches the diff, so a commit body can answer
what a rubric would otherwise flag on every rework round. The section is fenced by
`~~~~` lines and sits inside the trust boundary, since commit text is agent-written.
`commit_log_max_bytes` caps it (a soft cap: a note line may follow): a longer range keeps
the newest commits whole and says how many earlier ones it left out, and a single commit
over the cap is cut at a UTF-8 boundary with a note. A diff read from `--stdin` has no
commits, so it gets no section and its prompt is byte-identical to before. The section
changes the prompt only; score, threshold and verdict are unaffected.

**Rework rounds (`--prior-findings`).** A caller that carries the previous round's
findings forward — `om review … --prior-findings prior.json`, from a rejected head as
well as from an approved one — gets a *rework round*, round 2 or later of the same work.
The reviewer is asked to classify each carried-over finding as resolved, unresolved or
regressed. Once the file names one, a classification that leaves a given id out is
malformed output (exit 2), so an id is never read as resolved by omission; a response with
no `prior_findings` member at all is instead filled with every id unresolved, announced on
stderr, and its verdict kept (om-sv4). The round is scored on what is still open: the
prior findings left unresolved or regressed, plus any new major or critical finding. A
finding the earlier round did not raise is new to this round, and a new finding that is
not major or critical
is reported at severity `info` — listed for the author, never counted against the score.
A prior finding counts whatever its severity, so an unfixed minor still costs; the round
converges when its outstanding majors are fixed, not when its list of fresh observations
is empty.

om matches a finding to a carried-over one by the id it derives, with a path-and-title
fallback, so a finding whose title was reworded is still recognized as the same finding
rather than re-charged as new. The score stays the reviewer's own number: om states the
round's scoring rule in the prompt and records the severity that rule implies, and never
recomputes the score. A file naming no findings (an empty array, or the flag unused) is
round 1, where every finding is new by construction and nothing is rewritten — the prompt
and the verdict for round 1 are byte-identical to before.

**Follow-up fixes (`--followup`).** A caller reviewing the fix of an om follow-up bead
passes `--followup`, and a review carrying only minor and info findings then approves
whatever the score — the findings it answers were a nit, not grounds for a second trip
through the gate — while a major or critical finding still decides on the score as usual.
