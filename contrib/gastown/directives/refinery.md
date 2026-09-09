## om Editorial Gate Policy

> **Rig Policy — overrides formula instructions where they conflict.**

This rig runs `om` as a named pre-merge editorial gate (**om-editorial**).
Every merge request is editorially reviewed before merge; a
`request_changes` verdict blocks the merge and rides the existing
FIX_NEEDED loop back to the worker. Quality review in this rig is NOT
measurement-only.

### The gate contract

The gate script (`~/gt/<rig>/scripts/om-gate.sh`) wraps `om review` and
carries the verdict in its exit code:

| Exit | Meaning | Refinery action |
|------|---------|-----------------|
| 0 | approve | proceed with the merge |
| 1 | request_changes — editorial rejection | abort merge, FIX_NEEDED to the polecat (`Failure-Type: om-editorial`) |
| 2 | infra error (always fails closed) | skip the MR, escalate to Witness, do NOT send FIX_NEEDED |

### Findings routing

The script records om's verdict as a **comment on the MR bead** — the
rejection summary and findings, and approvals too, so every verdict has
a durable record. Your FIX_NEEDED mail already carries `MR-Bead-ID`;
point the worker at `bd show <mr-bead-id>` for the findings. Do not
paraphrase findings into the mail body — the bead comments are the
record.

### Score wisps

The script records one quality-review-result wisp per completed review
(approve and reject alike), in the shape gastown's quality-review plugin
aggregates. Do not record a duplicate wisp for merges the gate reviewed.

### Fail-closed boundary

An om execution error (exit 2 from `om review`) is infrastructure
trouble, never a verdict. The gate fails closed: it logs the error,
records a failure wisp, and exits 2 so an unobtainable verdict can never
be mistaken for an approval (om-yed). This trades throughput for safety —
sustained infra trouble stalls the queue instead of admitting unreviewed
merges, which is the accepted tradeoff. A fail-closed skip is always
logged as such — if you see "fail-closed: blocking the merge" in gate
output, escalate to the Witness per the table above and mention it in
your merge summary.

### Do NOT

- Merge an MR whose om gate exited 1.
- Re-review the diff yourself when the gate is installed — om is the
  editorial authority; your job is routing its verdict.
- Treat exit 2 as an approval by om.
