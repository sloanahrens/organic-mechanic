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

An automated editorial review (`om review`) also runs on the merged tree, against the
base commit's bar: the worker reads the approve threshold from `.om.json` at the base
commit — the per-rig `main` the branch was merged onto — and passes it as
`--threshold <t>`. The flag overrides the threshold the merged tree's own `.om.json`
would set, so a landing cannot move the bar it is judged against. A base with no bar,
or a bar of 0, passes no flag, and the merged tree's own `.om.json` sets the bar. An
approve verdict at that bar lets the landing continue; a request_changes verdict rejects
it and puts the findings on the work bead for rework.

A landing that edits `.om.json` is held rather than landed on the strength of that
automatic path, because the file that sets the review bar is itself part of the change:
a bar taken from the base commit would not be the one the change ships, and a bar taken
from the change would be the reviewed tree grading itself. The hold is for a human to
decide; editing the bar is a deliberate way to retune a rig's review, not a move the
landing path makes on the worker's behalf.

Once the gate is green and the review approves, the worker merges the candidate
through a pull request on the protected branch. Forgejo's `main` is the source
of truth. After the merge, the worker runs the rig's post-landing check
(`make test`) on the new `main` and, only when it is green, fast-forwards
GitHub's `main` to that exact commit over a deploy key. Only `main` is promoted
this way; branches and tags are not pushed to GitHub.

A rejected landing returns to dispatch labeled rework. `gt land requeue` puts a
rejected landing whose branch head is unchanged back in the queue.
