# gastown overlay: om as a refinery pre-merge gate (legacy)

## Status: legacy flow

This directory is the refinery-era integration: `gt mq review`, `om-gate.sh`, the `mol-refinery-patrol` overlay and the refinery directive. Gastown retired the refinery agent and the merge queue on 2026-10-01; the files are kept for forks that still run it, and nothing here changes gastown or a live rig until a person copies the files into place.

Today gastown's daemon landing worker lands one bead at a time per rig. After the lint and test gates it runs `om review` once on the merged tree, with a 5-minute timeout per attempt and one retry when om returns no verdict because it failed to run. An approve verdict lets the landing proceed; request_changes rejects it and puts om's findings on the work bead for rework. The rubric is the repository's `.om.json` and the backend is the user's om config. See [docs/landing.md](../../docs/landing.md).

## What the overlay does

Per merge request, the refinery's rehearsal merge is reviewed by `om review` and the exit code carries the verdict (0 approve, 1 request_changes). Rejection and approval are both recorded as a comment on the MR bead (`bd comments add`), so the FIX_NEEDED mail that carries `MR-Bead-ID` leads the worker to the findings. An om execution error fails closed: it is logged, blocks the merge and is never read as an approval; there is no fail-open mode. `om-gate.sh` only invokes om and routes the verdict; the durable record (a git note and a receipt bead) is written by `gt mq review`, the only supported way to run the gate.

The overlay and the directive are separate layers on purpose: the directive sets rig policy, and the overlay wires the command into the formula the refinery reads at `gt prime`. The gate is an overlay because gastown's static `merge_queue.gates` run with no per-MR context, and om needs the branch, the MR bead id and the worker identity.

## Files

| File | Purpose |
|---|---|
| `om-gate.sh` | Invoker only: wraps `om review`, maps exit codes to gate semantics and routes findings to the MR bead. Called by `gt mq review`, never directly. |
| `formula-overlays/mol-refinery-patrol.toml` | Turns the refinery's measurement-only `quality-review` step into the om-editorial gate. |
| `directives/refinery.md` | Rig policy: the gate contract, the exit-2 failure-class table (the single source of truth for what each class means) and the fail-closed boundary. |

## Install

`om` and `jq` must be on `PATH` where the refinery runs (`bd` and `gt` come with gastown).

```bash
go install github.com/sloanahrens/organic-mechanic/cmd/om@latest
```

Per-repo review behavior (rubric, threshold, depth, timeout) lives in the target repository's `.om.json`; see the [spec](../../docs/spec.md#configuration).

## Does not

Modify gastown source, `gt done` or a formula's source of truth; touch a live rig; force compliance (the directive is the policy backstop); choose the reviewer model (that is `.om.json`'s `backend` and om's config precedence).

To fork it for a different threshold or a deeper review of protected branches, copy the harness and adapt: `om-gate.sh` is argument-driven and holds no gastown state, and the overlay text is where refinery behavior is decided.
