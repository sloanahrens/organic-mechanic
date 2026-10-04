# gastown overlay: om as a pre-merge editorial gate

## Status: legacy flow

This overlay documents the refinery-based flow — `gt mq review`, `om-gate.sh`, the
`mol-refinery-patrol` overlay and the refinery directive. Gastown retired the refinery agent and the
merge queue on 2026-10-01; this flow is legacy, kept for forks that still run it.

Today gastown's daemon landing worker lands one bead at a time per rig. After the lint and
test gates it runs `om review` once on the merged tree — a 5-minute timeout per attempt, with
one retry when om fails to run, not when it returns a verdict. An approve verdict lets the
landing proceed; request_changes rejects the landing and puts om's findings on the work bead
for rework. The rubric is the repo's `.om.json`, and the backend is the user's om config.

A contributor harness (the pattern gastown's `docs/contrib-harnesses/`
examples use) that registers **om** as a named pre-merge gate —
**om-editorial** — for a rig's refinery. Nothing here changes gastown's
Go source or any live rig; installation is a deliberate human step.

What it does, per merge request:

1. The refinery's rehearsal merge is reviewed by `om review`; the gate
   script's exit code carries the verdict (0 approve, 1 request_changes).
2. On rejection, om's summary and findings are recorded as a **comment
   on the MR bead** (`bd comments add`, visible in `bd show`), so the
   existing FIX_NEEDED mail (which carries `MR-Bead-ID`) leads the
   worker straight to them. Approvals get a comment too, so every
   verdict leaves a durable record.
3. `om-gate.sh` itself only invokes om and routes its verdict — it does
   not record anything durable on its own. That's `gt mq review`'s job:
   it writes a git note (the proof) and a receipt bead (for per-worker
   aggregation) on every verdict, and is the only supported way to run
   this gate. Never invoke `om-gate.sh` directly from refinery automation.
4. An om execution error **fails closed**: loudly logged, and blocks the
   merge rather than risk a fake rejection or a fake approval — an
   unobtainable verdict is never treated as a pass (om-yed). There is no
   fail-open mode.

## What's in here

| File | Purpose |
|------|---------|
| `om-gate.sh` | The gate invoker. Wraps `om review`, maps exit codes to gate semantics, routes findings to the MR bead. Invoker-only — called by `gt mq review`, never directly; recording (note + receipt) is `gt mq review`'s job. Logs its own sha256 on every run. Shellcheck-clean. |
| `formula-overlays/mol-refinery-patrol.toml` | Formula overlay that turns the refinery's measurement-only `quality-review` step into the om-editorial gate. |
| `directives/refinery.md` | Rig directive: the editorial-gate policy the refinery operates under, whatever formula it runs. |
| `deploy.sh` | Installs, updates, or checks all three artifacts on a rig in one command, with a version-stamped manifest. Use this instead of the bare `cp` below. |

Both layers are intentional (same shape as gastown's `polecat-pr-flow`
harness): the directive sets rig-level policy, the overlay wires the
concrete command into the workflow the refinery actually sees at
`gt prime` time.

## Why a formula overlay and not `merge_queue.gates`?

Gastown's config-level gates (`merge_queue.gates` in rig settings) are
static shell commands run with **no per-MR context** — no branch name, no
MR bead id, no worker identity reaches the command. om's gate needs all
three: the branch to review the right diff, the MR bead id to route
findings, and worker identity for escalation context if recording fails.
The agent-driven `mol-refinery-patrol` formula has that context at the
`quality-review` step, so the overlay registers the gate there. The
gate is still a named shell command with exit-code semantics — the
mechanism the refinery already understands.

## Install

Prerequisites on the machine that runs the refinery: `om` and `jq` on
PATH (`bd` and `gt` are already there in any gastown install).

```bash
# 1. The om binary
go install github.com/sloanahrens/organic-mechanic/cmd/om@latest

# 2. The three harness artifacts (gate script, formula overlay, directive)
./deploy.sh --rig <rig>
```

Replace `<rig>` with your rig's name (deploys under `~/gt/<rig>/` by
default; pass `--town <path>` for a non-default town root).

`deploy.sh` replaces the old bare-`cp` install steps. It writes a
version-stamped manifest (source commit + per-file sha256) to
`~/gt/<rig>/.gastown-harness-manifest.json`, and on every subsequent run
classifies each artifact as already in sync, needing an update, missing,
hand-edited since the last deploy, or — when there's no manifest record at
all (e.g. installed via the old bare-`cp` steps, or never yet deployed
once) — stale or unmanaged. Those last two are distinguished by walking the
source file's git history: content that matches an *older* shipped
revision is stale, and auto-upgrades to the current source just like
ordinary drift, no `--force` needed; content that matches no revision at
all is unmanaged, and is treated like a hand edit — never silently
clobbered. Rerun with `--force` to replace an unmanaged or hand-edited file
anyway, or merge your edits back into the source file here first. Run
`./deploy.sh --rig <rig> --check` any time to report drift without
writing anything (exit 1 if anything is out of sync) — this is the
"belongs in the tooling" version of the installed-vs-repo check the
refinery used to run by hand each cycle (om-c05).

`deploy.sh --all-rigs` — what `make deploy` runs — takes the rig list from
the town's registry: the keys of `.registry.rigs` in
`~/gt/mayor/town.json`, falling back to the keys of `.rigs` in
`~/gt/rigs.json` for a town the config migration has not reached. It logs
which file it read; with neither present it exits 2 naming both paths
(om-b2e). `make install` installs only the binary and no longer runs
`deploy.sh --check --all-rigs` to gate on harness drift: the refinery that
harness targeted was removed from the town, so the check failed on a clean
tree and every install needed `FORCE=1` (om-ffc).

**A deploy refuses to stamp a harness that isn't visibly mainline.** The
manifest's `source_commit` is what a consumer asserts the deployed content
against, so a stamp taken from unmerged work misdescribes which harness a
rig is running — and that is not hypothetical: a polecat once re-stamped
all five rigs with its own WIP commit exactly that way (2026-09-19T16:44Z,
om-io1). A deploy run therefore exits 2 without writing anything when the
worktree it is run *from* is a polecat worktree (any path matching
`*/polecats/*`, git or no git), when that worktree's HEAD is not an
ancestor of `origin/main`, or when it has uncommitted or untracked
changes. `--check` never runs these guards: it is read-only, and stays
safe to run from anywhere — including the worktree a deploy would refuse.
git stays optional for stamping, as documented in the script header: a
source tree that is not a checkout deploys as before (`source_commit`
`"unknown"`), with the skipped guards logged rather than silent. A worktree
with no `origin/main` ref at all — a fresh clone before its first fetch —
skips only the ancestry guard: the uncommitted/untracked check reads the
worktree rather than a ref, so a dirty checkout is refused either way
(om-648). What is
*not* optional is a git that is broken — missing from PATH while the
source tree does look like a checkout, or a git command that fails — which
refuses, so an unevaluable guard never prints the same result as a passed
one.

If your rig already has a refinery directive or a `mol-refinery-patrol`
overlay with content beyond this harness, merge this content into the
existing files by hand instead of running `deploy.sh` over them — a rig
in that state has no manifest yet, so `deploy.sh` will report each
artifact as unmanaged and exit 1 rather than upgrade it (unless the
installed content turns out to match an older shipped revision, in which
case it's classified stale and upgraded automatically — see above), until
you either run `--force` (only once you've confirmed the diff is safe to
lose) or hand-merge the differences and let a clean run establish the
manifest.

**After a deploy that changes the overlay or directive, re-read is your
job, not the tooling's.** `om-gate.sh` is invoked fresh on every gate run,
so it can't go stale. The overlay and directive are different: they're
prose an already-running om/refinery loads once at `gt prime` time, so a
deploy against a live rig leaves it executing the old content with no
self-detected signal — a subsequent `--check` reports `IN_SYNC` because
that only proves the *file* is current, not what the refinery has loaded
(om-sn6, following up on om-c05). `deploy.sh` prints an explicit
`POST-DEPLOY` line naming which of these it changed; treat that as an
instruction to have the refinery re-read (`gt prime` again, or a targeted
nudge/mail) before trusting its behavior reflects the deploy.

Per-repo review behavior (rubric, threshold, backend, depth) lives in the
target repo's `.om.json` — see the top-level README. This repo's own
`.om.json` (claude backend, threshold 0.6, standard depth) is the
dogfood configuration om is gated with. `deploy.sh` stamps that file's
sha256 into the manifest, and it reads the copy on `origin/main` in the
rig's `mayor/rig` clone rather than the clone's working tree — the clone
is a dev checkout, and the hash recorded here becomes the baseline a later
review asserts against, so a stale or hand-edited working copy would pin
the wrong contract. When there is no `origin/main` to read (fresh clone,
git absent, a remote named otherwise) it falls back to the working-tree
file and says so in its output.

## Verify it's active

```bash
# All three artifacts match this repo, or say exactly how they don't
./deploy.sh --rig <rig> --check

# Overlay step IDs validate against the current formula
gt doctor
# Expect: overlay-health: N overlay(s) healthy

# Inspect the rendered formula with the overlay applied
gt formula overlay show mol-refinery-patrol --rig <rig>

# See the directive text injected at prime time
gt directive show refinery --rig <rig>

# Gate script smoke test against any repo (no gastown machinery needed).
# --dir is the gate's flag for the repo directory (it forwards it to
# `om review -C`; the gate accepts -C as an alias):
~/gt/<rig>/scripts/om-gate.sh --dir <repo> --base origin/main --head HEAD \
  --worker smoke-test --rig <rig>; echo "gate exit: $?"
```

End-to-end proving ground: submit a deliberately bad MR and watch the
FIX_NEEDED round-trip — the MR bead's comments (`bd show <mr-bead>`)
should carry om's findings, and (once `gt mq review` runs it, not the raw
gate script above) `git notes --ref om show <head-sha>` should show the
recorded verdict.

## What this does / does not do

**Does:**

- Gate every refinery merge on an om editorial verdict
- Route every verdict — rejection findings and approvals — into the MR
  bead's comments (`bd comments add`, which exists in bd 1.2.2; `bd
  update --append-notes` does not), rider on the existing FIX_NEEDED
  transport
- Distinguish infra failure from rejection (om exit 2 vs 1); an infra
  failure fails closed and is explicitly logged; usage errors always
  exit 2 so a misinvocation never reads as a verdict

**Does not:**

- Modify gastown Go source, `gt done`, or any formula source-of-truth
- Touch a live rig (copying the files above is the opt-in)
- Force compliance via framework validation (agents can still misbehave —
  the directive is the policy backstop)
- Choose the reviewer model — that's the target repo's `.om.json`
  (`backend`), per om's config precedence

## When to fork this

Different threshold per rig, or deeper review for protected branches: copy
the harness and adapt. `om-gate.sh` is argument-driven and has no
gastown-specific state; the overlay text is where refinery behavior is
decided.
