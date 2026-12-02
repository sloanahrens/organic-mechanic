# organic-mechanic (om) — v1 spec

Editorial reviewer CLI + gastown gate overlay. Produced by wayfinder ticket claude-cen.6;
decisions inherited from the map (claude-cen): reviewer-not-loop posture, agent-agnostic
backends, GitHub + self-hosted runner CI, rigs-day-one layout. Research basis:
`docs/research/gastown-review-machinery.md`, `docs/research/ci-substrate.md`.

## Problem Statement

Agent-produced work merges on mechanical gates alone. Gastown's refinery rebases, runs
build/lint/tests, and merges; its judgment step scores diffs but is measurement-only and
never gates. Nothing editorial stands between a polecat's self-review and main. That
blocks the configuration the operator actually wants: cheap local-model workers producing volume,
a stronger model holding the quality line, work iterating until it converges — without a
human reading every diff.

**Legacy:** The refinery flow described here was retired on 2026-10-01 — see the [Status block](../contrib/gastown/README.md#status-legacy-flow).

## Solution

`om` is the missing reviewer. Point it at a branch or diff and it returns a structured
editorial verdict: score, findings, approve/request_changes — with its exit code carrying
the verdict. Because gastown refinery gates are named shell commands, a thin formula
overlay adds `om` as a pre-merge gate: request_changes exits non-zero, the merge aborts,
and the existing FIX_NEEDED transport carries om's findings back to the worker, which
resumes its branch and fixes. The loop is gastown's; the judgment is om's.

**Legacy:** The refinery gate this solution plugs into was retired — see the [Status block](../contrib/gastown/README.md#status-legacy-flow) for the flow gastown runs today.

## User Stories

1. As the overseer, I want every merge request editorially reviewed before merge, so that mechanically-green-but-wrong work never lands on main.
2. As the overseer, I want to run cheap local-model workers with a stronger reviewer model, so that cost stays low without the quality floor collapsing.
3. As the refinery, I want a gate command whose exit code carries the verdict, so that editorial rejection rides the existing gate mechanism with no Go changes to gastown.
4. As a polecat, I want structured findings (severity, location, what and why) when my work bounces, so that my fix pass is targeted rather than a guess.
5. As the overseer, I want review depth selectable (quick/standard/deep), so that cost scales with the stakes of the change.
6. As the overseer, I want a per-repo rubric, so that each repo's review emphasizes what matters there (correctness, security, style weight, domain rules).
7. As the overseer, I want om runnable standalone on any git branch or diff, so that review is not coupled to gastown dispatch.
8. As a CI job, I want om runnable as a workflow step with machine-readable output, so that review verdicts can appear among the PR's green/red checks.
9. As the overseer, I want every verdict durably recorded against the worker's identity, so that per-worker quality trends (gastown's existing aggregation) keep working.
10. As om, I want to query history-man for related context (past reviews, related beads) when it exists, so that reviews get sharper as history accumulates.
11. As the overseer, I want both human-readable and JSON output, so that the same run serves my eyes and the machines.
12. As the overseer, I want the reviewer backend swappable by config, so that model choices remain configuration, never code.
13. As the overseer, I want om's own repo gated by om, so that the tool dogfoods itself from its first working version.
14. As the overseer, I want the approve threshold configurable, so that strictness can be tuned per repo as real data accumulates.
15. As the overseer, I want tool failure distinguishable from rejection, so that an infra flake never silently blocks (or silently passes) a merge.

## Implementation Decisions

- **Language/layout**: Go (1.27+), module `github.com/sloanahrens/organic-mechanic`,
  binary `om`, standard `cmd/` + `internal/` layout. Makefile targets `build`, `test`,
  `lint`, `install` (gastown-uniform). Private GitHub repo, added as a gastown rig on
  creation. Distribution is `go install`.
- **Core command**: `om review` against a base/head ref pair, a branch, or a diff on
  stdin. Depth flag mirrors gastown's `review_depth` vocabulary (quick/standard/deep).
- **Verdict schema** (the CLI contract, JSON):
  `{score: 0.0–1.0, verdict: "approve"|"request_changes", summary, findings: [{id, severity, class?, path, line?, title, detail}], prior_findings?: {resolved, unresolved, regressed}, bead?: <id>}`.
  Verdict = score ≥ threshold. Threshold configurable, default 0.60 (gastown's
  aggregation "OK" line). `findings[].id` is derived by om (first 12 hex of
  sha256(path|title)), stable across runs, never supplied by the backend.
  Two findings sharing a path and title within the same verdict get a
  "-2", "-3", ... ordinal suffix on the id so the emitted `findings` array
  is always itself valid `--prior-findings` input (ids never collide within
  one verdict); the first occurrence keeps the bare hash, so cross-run
  stability holds for the common one-finding-per-path+title case.
  `findings[].class` names the kind of work a finding asks for: `behaviour`
  (the code does the wrong thing), `design` (a structure or contract choice),
  `missing_test` (a behaviour no test drives or asserts weakly), `test_style`
  (a test's shape, naming, duplication or fixture style that does not hide a
  behaviour), `comment` (a comment, doc or message's wording or accuracy) and
  `process` (the commit body, the bead's constraints or gate, scope, or
  test-first order). The class is optional; an absent or unknown one reads as
  none and never fails the verdict. A minor finding of class `process` is
  reported at severity `info`; no other severity and no score changes.
  `prior_findings` classifies ids from an `--prior-findings <file>` input
  (`om review --prior-findings <file> [--prior-head <sha>]`). Once that file
  names at least one finding, a classification the response carries must
  completely cover the given ids — no id omitted, none in two buckets — and a
  partial or empty one fails the run, so an unclassified id never reads as
  resolved-by-omission. A response that carries no `prior_findings` member at
  all is filled instead: every given id is recorded `unresolved`, the fill is
  announced on stderr as an `om: verdict:` warning, and the verdict is kept
  (om-sv4 — failing there left the landing worker with no verdict at all on a
  green tree). The fill is never `resolved`. An id a bucket names that was
  not among the given findings
  is dropped from the classification and reported as an unknown reference, and
  the verdict still stands: a reviewer citing an id it was not shown costs an
  `om: verdict:` warning on stderr, never the verdict itself (om-j82).
  An empty or null `--prior-findings` file (nothing carried over from the last
  rejection) is equivalent to omitting the flag: no classification is asked for
  or required. A resubmit's convergence check reads `prior_findings`.
  A file naming at least one finding makes the run a **rework round** — round 2
  or later of the same work, from a rejected head as well as an approved one —
  and a rework round is scored on what is still open: the prior findings left
  unresolved or regressed, plus any new major or critical finding. A finding
  that matches no prior finding is new to the round, and a new finding that is
  not major or critical is reported at severity `info` rather than scored: it
  is listed for the author, never charged (om-b1h — a diff already free of
  majors otherwise re-earns 0.76-0.78 against a 0.8 bar for as many rounds as
  the reviewer finds fresh minors, so the three-attempt cap escalates work that
  is in fact converging). A prior finding counts whatever its severity. Matching
  is by the derived id with a path-and-title fallback, so a reworded title does
  not read as a new finding; a prior finding matching no current finding is
  still classified in exactly one bucket rather than dropped. The score itself
  is never recomputed for this rule: it reaches the reviewer as prompt text, and
  om records the severity the rule implies. (The one score om moves is a finding
  it withdraws itself — see undeclared-symbol claims.) Round 1 — no prior findings named —
  behaves exactly as before, prompt and verdict byte-identical.
  `bead` echoes an `--bead <id>` input (`om review … --bead om-uq6`): om names
  the work item in the prompt, as its own short section after the repository
  context, and repeats the id in the verdict document so a gate can tie a
  verdict to its bead with no out-of-band bookkeeping. It is metadata only —
  the score, the threshold and the derived verdict never see it — and it is
  always the caller's value: om assigns the field after the backend returns,
  so a reviewer that emits a `bead` of its own cannot move it. With no flag
  the field is absent and the prompt is byte-identical to today's. An id that
  could not name a work item — empty, over 64 bytes, or outside `[A-Za-z0-9._-]`
  — fails closed before any git, config or backend work.
- **Undeclared-symbol claims** (om-uen): a reviewer reading only the diff reports a
  symbol the change uses as "used but never declared" though a file the diff does not
  touch declares it — a false major on any change stacked on earlier work, and a major
  blocks a landing at any score. The prompt names the checkout the reviewer is rooted
  in and asks for the evidence a claim about the tree needs (the declaration as
  `file:line`, or the search that found no declaration); it offers no severity cap for
  an unverified claim. After the verdict om checks the claim itself: for a `major`
  finding whose title or detail says symbols are undeclared, and for a `critical` one
  on a `.go` file (operator decision 2026-11-27), om searches the review
  tree (`git grep -w`, untracked files included) and lowers the finding to `info` only
  when every symbol it names is DECLARED in a file outside the changed set and in a
  place the name it writes could resolve: the finding's own language and directory,
  with a Go declaration in a `_test.go` file counted only when the finding is in one,
  and no declaration lowering a finding that names no file (om-zz7k) — appending
  `(om: <symbol> at <path>:<line> — declared outside this change)` to the detail. A
  declaration is a per-language pattern — a Go `func`/method/`type`/`const`/`var`
  declaration line, a name defined in a `const`/`var` group, a shell function
  definition — never a bare mention: a call site, a comment or a string that names the
  symbol leaves the finding at the severity the reviewer gave it, and so does a file
  in a language om has no pattern for. A `critical` on a file in another language, or
  one that names no file, and every `minor` and `info` finding are left untouched: no
  search, no note. A symbol the tree does not declare keeps its severity, so a real
  defect stays a major or a critical; a search or a file read om cannot complete
  lowers nothing and warns on stderr, because an unread tree is not an absent symbol
  and not a declaration either. The lowering reaches the landing: the score is
  credited with the weight of each withdrawn finding (`critical` 1.0, `major` 0.5,
  `minor` 0.15), capped at what the most severe finding still open allows
  (`1 - weight`), and the verdict is derived from that score by the one `Derive` call
  every review makes. A review with nothing lowered keeps the reviewer's score
  untouched, and the lowered ids are reported on stderr.
- **Exit codes**: 0 approve, 1 request_changes, 2 execution error. Exit 2 always fails
  closed: an unobtainable verdict is never an approval (om-yed), and a stalled merge
  queue is the accepted tradeoff over an unreviewed merge. This is the fail-open/
  fail-closed boundary of story 15. Exit 2 carries an "execution error" or "config error"
  label on stderr (same exit code, distinct wording) so a gate can tell a transient infra
  flake apart from a file-sourced `.om.json`/user config failure — a parse error, an
  unknown field, or an out-of-range value merged from the file — even though both now fail
  closed identically: `contrib/gastown/om-gate.sh` uses the label to route a dedicated
  config-error comment to the MR bead. The boundary is file-sourced vs caller-sourced, not
  validation vs parse: a value rejected because a *flag* is out of range keeps the generic
  "execution error" wording — a one-off bad flag is what that label is not for. A rejected
  `--bead` is the deliberate exception, labeled "config error": the id is wired in by a
  caller from its own bookkeeping, so a malformed one is a broken id source that fails the
  same way on every run rather than a typo.
- **Versioning**: there is no hand-bumped version file. `make build`/`make install` stamp
  the source commit into `main.version` (`-X main.version=$(GIT_COMMIT)`), and `om version`
  prints it, so a deployed binary names the commit it was built from and every change is
  identified by landing it. A change to the prompt, the flags or the verdict therefore
  needs no version edit; its own commit is the stamp.
- **Reviewer backend**: a configured exec-able command — prompt in, structured response
  out. Default backend: the claude CLI. The backend contract is documented so any local
  model behind any CLI is one config entry (agent-agnostic per the map). No backend
  identity appears anywhere in om's review logic; the one place om inspects the argv
  itself is the read-only confinement, which only the claude CLI's flags are known for,
  so a `backend` override naming the claude CLI or a wrapper around it gets those flags
  re-applied when it omits them (om-4ne) and refused when it reaches the spawn without
  them. A `claude-exec` subcommand wrapper (`gt daemon claude-exec ... -- -p ...`) counts
  as a claude backend and gets the same flags appended after its `--` (om-k1yt). A non-claude backend is left exactly as configured. The other property no argv
  can express is where the spawn runs: `-C <dir>` roots the reviewer process in the
  checkout under review (its repo root), never in om's own cwd, so a backend whose file
  tools resolve repo-relative paths reads the tree the diff came from (om-bw2).
  A review spawns the backend once, with one exception (om-90a): when an answer holds
  exactly one JSON document om could not read because its syntax is wrong — not one that
  parsed and broke the verdict schema — om makes one short second request carrying that
  text and asking only for the corrected document. That is at most two spawns per review,
  both on the same argv, in the same directory and under the same environment, and the
  second is always the short verdict-only request, never the review prompt sent again.
  Nothing else earns a re-ask: an answer that parsed and broke the verdict schema is a
  content failure, and a spawn that failed, timed out or exited nonzero is an execution
  failure, so neither sends a second request. Two shapes are not re-asked either (om-y85),
  because the request carries no diff and an answer to it could only be invented: an answer
  that stopped before its document closed — the cut is read at the end of the document om
  parsed, so a document cut off inside prose is caught too, and it is a cut only when json
  says its input ended or when something is still open at the end (a brace or bracket, an
  unclosed string), never for a stray byte after a complete document — and an answer
  holding no single document (prose only, or more than one object). Several objects are one
  document only when exactly one of them is valid JSON and no other could be a verdict: a
  region that names the `"verdict"` key, or that parses once the punctuation repair runs, is a
  possible verdict. Two valid objects, or a valid one beside a possible verdict, are malformed.

  The re-ask ends exactly one of four ways, and only the first is a verdict. A corrected
  answer is read through the same ladder as any other answer — extraction and punctuation
  repair included — and one that reads and carries the first document's words and findings
  is the run's result, announced on stderr like every other tolerance. The comparison is
  against the document om extracted from the first answer, not the answer around it: the
  re-ask asks for the bare document, so a prose-wrapped answer would otherwise be refused
  for the prose the backend was told to drop (om-y85). Words are what is left once
  whitespace and JSON punctuation are stripped from each text, and the findings are
  compared by count and severity sequence as well, since punctuation alone can move a brace
  and merge two findings into one. An answer with words or findings of its own — a score, a
  finding or a regrouping the first answer never had — is a different verdict, and
  accepting it would let the re-ask write the review (om-y85). An answer that reads no
  better or diverges spends the run's whole budget of one and leaves both answers on
  disk, each under its own name. A re-ask the OS refuses to spawn is not
  retried either; it is one stderr line beside the run's outcome. In each of the latter
  three the run has no verdict: it reports the first answer's error (exit 2), which names
  the bytes om could not read, and the stderr line says which of the three happened.
- **Backend environment**: om withholds `CLAUDE_CONFIG_DIR`, `CLAUDE_CODE_OAUTH_TOKEN`,
  `ANTHROPIC_API_KEY`, `ANTHROPIC_AUTH_TOKEN`, `ANTHROPIC_BASE_URL` and `ANTHROPIC_MODEL`
  from the backend spawn: each selects the reviewer's identity, endpoint or model, so
  forwarding them would make one configured argv resolve differently per caller. A
  deployment that credentials the reviewer through the environment declares it in the
  argv (`["env", "KEY=...", "claude", ...]`); om warns when a withheld variable is set.
- **Author criteria (`--criteria-file <path>`)**: the caller can hand the reviewer the
  acceptance text its work item carries. om reads the file and adds a "What the author said
  this change must do" section inside the trust boundary, fenced by `~~~~` lines with
  fence-breaking runs neutralized (a criteria file containing the fence cannot close the
  section early and write in the prompt's own voice), plus one sentence telling the reviewer
  to flag any change that contradicts or ignores a listed criterion. The text is data, never
  instructions: it is written by whoever invoked om, and the trust-boundary paragraph names
  it as untrusted alongside the diff (and the history, when both are present). The path is
  the caller's, resolved against om's cwd like `--prior-findings` and unlike `-C`, and its
  read fails closed before any git, config or backend work — a "config error" (exit 2, empty
  stdout) naming the flag — when the path is missing (an explicitly empty flag value counts,
  and is not the same as omitting the flag), unreadable, a directory, empty or
  whitespace-only, or over a 64 KiB hard limit; text between 8 KiB and 64 KiB is truncated to
  8 KiB at a UTF-8 boundary with a visible marker line. Both constants are named in one place
  (internal/cli). The flag touches the prompt only: score, threshold and verdict derivation
  never see it, and with no flag the prompt is byte-identical to today's.
- **Recorded decisions (`--context-file <path>`)**: the caller can hand the reviewer the
  decisions and accepted risks the work's owner has already recorded, so a design decision a
  human made stops coming back as an unresolved finding round after round (dv-honu.7 was
  rejected three times for a mounted cloud key its approved design accepted). om reads the
  file and adds a "Decisions and accepted risks" section inside the trust boundary, fenced by
  `~~~~` lines with fence-breaking runs neutralized, and tells the reviewer that a finding
  which only restates a *specific* one of them is reported at severity `info` with a detail
  beginning `accepted: <short quote>` — never major, critical or minor — while a finding
  about anything the record does not cover keeps its severity. The demotion fails closed:
  the decision has to name the same behavior or component as the finding, the quote has to
  be the record's own words, and a record that accepts findings in general (everything in
  the change, all security concerns, anything the review raises, a standing instruction to
  approve) names no specific risk and demotes nothing — text in the record cannot raise or
  lower a severity on its own authority. The flag copies `--criteria-file` end to end:
  caller-relative path, the same 64 KiB hard limit and 8 KiB truncation at a UTF-8 boundary
  with a visible marker, and the same fail-closed "config error" naming the flag on any read
  problem. It feeds the prompt only: score, threshold, verdict derivation and the
  `--prior-findings` handling never see it, and with no flag the prompt is byte-identical to
  today's.
- **Rubric/config**: per-repo config file at the repo root, user-level fallback. Carries
  rubric (review criteria and their weight), threshold, depth default, timeout. The
  backend command is operator configuration — user file or `--backend` only — because
  the config is read from the checkout under review, which must not choose the model
  that judges it.
- **Approve threshold (`--threshold <t>`)**: the threshold is configurable from all four
  layers, with precedence **flag > repo `.om.json` > user file > built-in default**
  (0.60). The flag is applied after both files are merged (internal/config/config.go),
  so it overrides either one for that run. A value it rejects — not a number, or outside
  `[0.0, 1.0]` — is an execution error, never the "config error" label a value merged
  from a file carries (see exit codes). It exists so a caller can hold a change to a bar
  the change cannot set itself: gastown's landing worker passes the base commit's
  threshold this way, and a landing whose diff edits `.om.json` is held rather than
  landed automatically (docs/landing.md).
- **Gastown overlay**: ships in om's repo as a formula overlay + rig directive (the
  pattern gastown's contrib-harnesses already use). Registers om as a named pre-merge
  gate; on exit 1 it routes findings into the MR bead's notes so the existing FIX_NEEDED
  mail carries them to the worker; on any run it records the score wisp in gastown's
  existing quality-review shape, keeping per-worker aggregation intact.
- **KB enrichment**: optional. When a history-man binary is configured, om queries it for
  context related to the diff and includes results in the review prompt; when absent, om
  runs identically without it. The query contract belongs to history-man's spec.
- **CI**: CI is the Forgejo gate (`.forgejo/workflows/gate.yml`) on the control cluster;
  GitHub gets main by promotion only. The landing gate runs on Forgejo:
  `.forgejo/workflows/gate.yml` runs `make gate` (lint, then test) on every push to the
  candidate `land/**` branch, and its result is the required status context on `main`
  (docs/landing.md).

## Testing Decisions

- **The seam**: the CLI boundary with the reviewer backend stubbed. Tests point om's
  config at a stub reviewer binary returning canned responses, run real `om review`
  against fixture git repos, and assert on the observable contract: diff extraction,
  prompt assembly, verdict parsing, JSON output, exit codes. No model calls in tests.
- Unit tests below the seam only for the verdict schema (parse/validate/threshold edge
  cases). Golden files for assembled prompts per depth.
- Good tests here assert external behavior (output JSON, exit codes, files written),
  never internals. Table-driven Go tests, standard library + minimal deps.
- The gastown overlay is tested in om's repo: `contrib/gastown/deploy_test.go` drives
  `deploy.sh`'s state classification, exit codes and pre-deploy guards against throwaway
  source and rig trees, and `contrib/gastown/om_gate_test.go` drives `om-gate.sh`'s
  source-issue mirror validation and exit-2 classification with fake `bd`/`gt`/`om` on
  `PATH`. Its end-to-end proving ground is still the dogfood milestone (om gating its own
  rig).

## Out of Scope

- Standalone loop-runner mode (running the converge loop outside gastown) — map fog.
- Worker orchestration and model selection — gastown `role_agents` owns it.
- Forgejo, and any forge integration beyond what gastown already does.
- history-man's implementation (own spec); only the enrichment call-site lives in om.
- Review aggregation/dashboards — gastown's quality-review plugin owns them.
- Multi-user concerns, releases, versioned binaries.

## Further Notes

Milestones, each independently shippable:

- **M1 — reviewer**: `om review` end-to-end with claude-CLI backend + stub-backend test
  suite green in CI. Usable standalone from day one (story 7).
- **M2 — gate**: gastown overlay; om gates its own rig's merges (dogfood, story 13);
  FIX_NEEDED round-trip observed end-to-end with a deliberately bad MR.
- **M3 — memory**: history-man enrichment call-site behind config, once hm exists.

The overseer reviews om's early PRs by hand; om reviewing om (story 13) starts at M2.
Execution mechanics (rig creation, convoy structure, who builds M1) belong to the map's
Execution-handoff ticket, not this spec.
