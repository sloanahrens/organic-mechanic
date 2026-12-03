# How a change lands in om

A polecat or crew member commits on a branch and submits it with `gt done`. Nothing is pushed to `main` by hand. The mechanics belong to gastown (its `docs/architecture.md`, "The life of a piece of work"); this page says what om's repository contributes.

1. The daemon's landing worker merges the submitted branch onto the rig's current `main` and pushes the result as the candidate branch `land/<bead>`. That merged tree, not the submitter's branch, is what the checks test.
2. The Forgejo workflow `.forgejo/workflows/gate.yml` runs on every push to `land/**` and executes `make gate` (lint, then test). Its result is the required status `ci / gate (push)` on `main`.
3. `om review` runs on the same merged tree. The worker reads the approve threshold from `.om.json` at the base commit and passes it as `--threshold <t>`, so a landing cannot move the bar it is judged against. A base with no bar, or a bar of 0, passes no flag, and the merged tree's own `.om.json` sets it. An approve verdict becomes the required status `om / review`; request_changes rejects the landing and puts the findings on the work bead for rework.
4. A landing that edits the root `.om.json` is not decided by that path: the file sets the review bar, so the head waits for the overseer to review it and waive om's review.
5. With both statuses green the worker merges through a pull request on the protected `main`, pinned to the candidate commit. Forgejo's `main` is the source of truth.
6. `.forgejo/workflows/post-land.yml` runs `make gate` on every push to `main` and posts `post-land / check (push)`; the worker reads it as the verdict on its own `main`. GitHub's `main` is fast-forwarded later, to a commit the tier sweep found green, never by this repository's workflows.

A rejected landing returns to dispatch labeled rework. `gt land requeue` puts a rejected landing whose branch head is unchanged back in the queue.
