# gastown overlay: om as a pre-merge editorial gate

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
3. Every completed review records a score wisp in gastown's
   quality-review-result shape, keeping per-worker quality aggregation
   working unchanged.
4. An om execution error is **fail-open by default**: loudly logged,
   never a fake rejection (and never a claimed approval). Install with
   `--fail-closed` to block instead.

## What's in here

| File | Purpose |
|------|---------|
| `om-gate.sh` | The gate script. Wraps `om review`, maps exit codes to gate semantics, routes findings to the MR bead, records the score wisp. Shellcheck-clean. |
| `formula-overlays/mol-refinery-patrol.toml` | Formula overlay that turns the refinery's measurement-only `quality-review` step into the om-editorial gate. |
| `directives/refinery.md` | Rig directive: the editorial-gate policy the refinery operates under, whatever formula it runs. |

Both layers are intentional (same shape as gastown's `polecat-pr-flow`
harness): the directive sets rig-level policy, the overlay wires the
concrete command into the workflow the refinery actually sees at
`gt prime` time.

## Why a formula overlay and not `merge_queue.gates`?

Gastown's config-level gates (`merge_queue.gates` in rig settings) are
static shell commands run with **no per-MR context** — no branch name, no
MR bead id, no worker identity reaches the command. om's gate needs all
three (to review the right diff, route findings, and label the score
wisp). The agent-driven `mol-refinery-patrol` formula has that context at
the `quality-review` step, so the overlay registers the gate there. The
gate is still a named shell command with exit-code semantics — the
mechanism the refinery already understands.

## Install

Prerequisites on the machine that runs the refinery: `om` and `jq` on
PATH (`bd` and `gt` are already there in any gastown install).

```bash
# 1. The om binary
go install github.com/sloanahrens/organic-mechanic/cmd/om@latest

# 2. The gate script (rig-scoped)
mkdir -p ~/gt/<rig>/scripts
cp om-gate.sh ~/gt/<rig>/scripts/om-gate.sh
chmod +x ~/gt/<rig>/scripts/om-gate.sh

# 3. Formula overlay (rig-scoped)
mkdir -p ~/gt/<rig>/formula-overlays
cp formula-overlays/mol-refinery-patrol.toml ~/gt/<rig>/formula-overlays/mol-refinery-patrol.toml

# 4. Rig directive (rig-scoped)
mkdir -p ~/gt/<rig>/directives
cp directives/refinery.md ~/gt/<rig>/directives/refinery.md
```

Replace `<rig>` with your rig's name. If your rig already has a refinery
directive or a `mol-refinery-patrol` overlay, merge this content into the
existing files rather than overwriting them.

Per-repo review behavior (rubric, threshold, backend, depth) lives in the
target repo's `.om.json` — see the top-level README. This repo's own
`.om.json` (claude backend, threshold 0.6, standard depth) is the
dogfood configuration om is gated with.

## Verify it's active

```bash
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
should carry om's findings, and a `quality-review-result` wisp should
exist for the run:

```bash
bd list --json --all -l type:plugin-run,plugin:quality-review-result --created-after=-1h
```

## What this does / does not do

**Does:**

- Gate every refinery merge on an om editorial verdict
- Route every verdict — rejection findings and approvals — into the MR
  bead's comments (`bd comments add`, which exists in bd 1.2.2; `bd
  update --append-notes` does not), rider on the existing FIX_NEEDED
  transport
- Record per-run score wisps compatible with the quality-review plugin's
  aggregation (`worker:`, `rig:`, `score:`, `recommendation:` labels)
- Distinguish infra failure from rejection (om exit 2 vs 1), fail-open by
  default and explicitly logged either way; usage errors always exit 2 so
  a misinvocation never reads as a verdict

**Does not:**

- Modify gastown Go source, `gt done`, or any formula source-of-truth
- Touch a live rig (copying the files above is the opt-in)
- Force compliance via framework validation (agents can still misbehave —
  the directive is the policy backstop)
- Choose the reviewer model — that's the target repo's `.om.json`
  (`backend`), per om's config precedence

## When to fork this

Different threshold per rig, a fail-closed posture, deeper review for
protected branches, or a different wisp taxonomy: copy the harness and
adapt. `om-gate.sh` is argument-driven and has no gastown-specific state;
the overlay text is where refinery behavior is decided.
