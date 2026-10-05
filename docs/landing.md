# How a change lands in om

A polecat or crew member commits on a branch and submits it with `gt done`.
Nothing is pushed to `main` by hand.

The daemon's landing worker then merges the submitted branch onto the rig's
current `main` and pushes the result as a candidate branch named `land/<bead>`.
That merged tree — not the submitter's own branch — is what the landing checks
test.

The Forgejo gate (`.forgejo/workflows/gate.yml`) runs on every push to a
`land/**` branch and executes `make gate`, which lints and then tests exactly
that merged tree. Its result is the required status context on the protected
`main` branch.

An automated editorial review (`om review`) also runs on the merged tree. An
approve verdict lets the landing continue; a request_changes verdict rejects it
and puts the findings on the work bead for rework.

Once the gate is green and the review approves, the worker merges the candidate
through a pull request on the protected branch. Forgejo's `main` is the source
of truth. After the merge, the worker runs the rig's post-landing check
(`make test`) on the new `main` and, only when it is green, fast-forwards
GitHub's `main` to that exact commit over a deploy key. Only `main` is promoted
this way; branches and tags are not pushed to GitHub.

A rejected landing returns to dispatch labeled rework. `gt land requeue` puts a
rejected landing whose branch head is unchanged back in the queue.
