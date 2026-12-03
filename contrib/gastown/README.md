# gastown overlay: om as a refinery pre-merge gate (legacy)

## Status: legacy flow

This directory is the refinery-era integration: `gt mq review`, `om-gate.sh`, the `mol-refinery-patrol` overlay and the refinery directive. Gastown retired the refinery agent and the merge queue on 2026-10-01; the files are kept for forks that still run it, and nothing here changes gastown or a live rig until a person runs the deploy.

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
| `deploy.sh` | Installs, updates or checks the three artifacts on a rig with a version-stamped manifest. |

## Install

`om` and `jq` must be on `PATH` where the refinery runs (`bd` and `gt` come with gastown).

```bash
go install github.com/sloanahrens/organic-mechanic/cmd/om@latest
./deploy.sh --rig <rig>            # --town <path> for a non-default town root
./deploy.sh --rig <rig> --check    # report drift, write nothing (exit 1 if out of sync)
```

The header of [deploy.sh](deploy.sh) is the reference for its options, exit codes, the artifact classifications (in sync, drifted, missing, hand-edited, stale, unmanaged) and the guards. In short:

- Each deploy writes `<town>/<rig>/.gastown-harness-manifest.json` (source commit and per-file sha256). A hand-edited or unmanaged file blocks the deploy until you merge your edits back or pass `--force`; a file that matches an older shipped revision is stale and upgrades without `--force`.
- A deploy exits 2 and writes nothing when run from a polecat worktree, from a HEAD that is not an ancestor of `origin/main`, or from a tree with uncommitted or untracked changes, so a stamp always names mainline content. `--check` runs none of these guards.
- `--all-rigs` (what `make deploy` runs) reads the rig list from `.registry.rigs` in `<town>/mayor/town.json`, falling back to `.rigs` in `<town>/rigs.json`. `make install` installs only the binary.
- The overlay and directive are prose the refinery loads at `gt prime`, so a deploy against a live rig leaves it running the old text. `deploy.sh` prints a `POST-DEPLOY` line naming what changed; have the refinery re-read before trusting it, because `--check` only proves the file is current.
- A rig that already has its own refinery directive or overlay should be merged by hand rather than deployed over.

Per-repo review behavior (rubric, threshold, depth, timeout) lives in the target repository's `.om.json`; see the [spec](../../docs/spec.md#configuration). `deploy.sh` stamps the sha256 of this repository's own `.om.json`, read from `origin/main` in the rig's `mayor/rig` clone (the working-tree file when there is no `origin/main` to read, and it says so).

## Does not

Modify gastown source, `gt done` or a formula's source of truth; touch a live rig before the deploy; force compliance (the directive is the policy backstop); choose the reviewer model (that is `.om.json`'s `backend` and om's config precedence).

To fork it for a different threshold or a deeper review of protected branches, copy the harness and adapt: `om-gate.sh` is argument-driven and holds no gastown state, and the overlay text is where refinery behavior is decided.
