# Decision Memo: om Editorial Gate Policy and Pending Review Decisions

**To:** Sloan (overseer)
**From:** om rig (polecat granite, on assignment from mayor)
**Date:** 2026-09-09
**Bead:** om-299

## Why you're reading this

Overnight on 2026-09-08/09, a configuration bug let two code changes merge into the `organic-mechanic` (`om`) repo without editorial review. `om` is this project's own code-review tool: a CLI (`om review`) that a Claude backend uses to grade a diff and hand back a verdict (approve/reject + a score). The "editorial gate" is a shell script, `om-gate.sh`, that the merge automation (the "refinery") runs before merging any branch — it calls `om review` and only allows the merge if the verdict is a pass.

That review-bypass incident is now fixed for the specific failure mode that caused it, but the same investigation surfaced two more places where the gate can still fail silently, plus two smaller pieces of hardening work waiting on your go-ahead. This memo lays out three decisions and asks for your call on each. It assumes no memory of tonight's incident thread — everything is explained from scratch, and every bead ID cited (`om-xxx`, `gt-xxx`) can be pulled up with `bd show <id>` if you want the primary source.

## Background: what happened overnight

Around 2026-09-09 00:20Z, a rubric config file in this repo (`.om.json`) was edited to add a `description` field that the installed `om` binary didn't recognize. `om review` responded to the malformed config by exiting with an error code (exit 2) rather than a verdict. The gate script's handling of *any* exit-2 error — malformed config or otherwise — was to log a warning and let the merge proceed anyway ("fail open"). That is what "fail open" means throughout this memo: when the review tool can't produce a verdict, the gate treats the absence of a verdict as if it were a passing one, rather than blocking the merge.

Because the gate failed open, two branches merged to `main` with zero editorial review during the ~5-minute window before anyone noticed: `om-3pf` (a CI workflow change, commit `be2c233`) and `om-byp` (a config-loading change, commits `a3301d0` + `650cd91`). The config bug itself was a one-line rubric-schema mistake and was hotfixed within the hour (`om-cix`, closed). The more consequential finding was that **the gate's own error handling was, and partly still is, unsafe by default**.

Two follow-on efforts happened next:
- A code fix landed so that *deterministic config errors* (a malformed `.om.json` — the exact bug that caused this incident) now always fail closed, i.e. always block the merge rather than let it through. This is the `fail_config` code path referenced below. It shipped as part of the `om-cix` fix and was later found to not be reaching production due to a separate deployment gap (`om-rym`, closed — the installed copy of the gate script was stale and didn't have the fix; it has since been redeployed and verified).
- A retro-review was ordered against the two merges that slipped through unreviewed (`om-e48`). It found a real security bug in `om-byp` — a path traversal vulnerability, tracked as `om-7ae` — and fixed it. `om-3pf` was also retro-reviewed; see Decision 2 below for why its status is less clean-cut than `om-byp`'s.

What the `om-cix` fix did **not** cover: errors that come from `om review` actually running and failing mid-execution — a backend timeout, a truncated response, a rate limit — as opposed to a config file that's malformed from the start. That gap is Decision 1, and it already caused a second near-miss a few hours later.

---

## Decision 1: Should the gate fail closed on backend execution errors, not just config errors?

**Bead:** `om-yed` (P1, open)

### Background

At 2026-09-09T02:09Z — after the config-error fix above had already landed — the gate hit a *different* kind of exit-2 error while reviewing an unrelated branch: the Claude backend that powers `om review` returned a malformed/incomplete response (`malformed output: verdict: parse: unexpected end of JSON input`). This is not a config problem; it's a transient failure of the review backend itself. The gate's code still treats this class of error as "infra failure" and fails open by default — it logged `fail-open: NOT blocking the merge` and would have let the branch merge unreviewed.

What actually stopped it: the merge automation (refinery) has its own internal policy, encoded in prose instructions it follows each cycle, of not trusting a fail-open result and retrying — and the retry got a real verdict (approve, score 0.82) on the second attempt. In other words, **a human-written operating instruction followed by one particular agent is currently the only thing standing between a backend hiccup and an unreviewed merge.** Any other consumer of the gate, or a future version of the refinery that doesn't happen to encode that same retry-and-distrust policy, would merge unreviewed code and log it as a normal pass.

### Current state

The gate script (`contrib/gastown/om-gate.sh` in the repo, deployed to `~/gt/om/scripts/om-gate.sh`) has a `--fail-closed` command-line flag, but it only governs the backend/infra error path (`fail_infra`) — with it set, a backend execution error blocks the merge instead of letting it through. Config errors (`fail_config`) already always fail closed unconditionally and explicitly ignore `--fail-closed`, as of the `om-cix` fix. The flag exists and works for the backend path; it is simply never passed. The gate is invoked once per merge cycle by prose instructions embedded in a workflow template (`~/gt/om/formula-overlays/mol-refinery-patrol.toml`, step `quality-review`, lines ~23–28) — not by a checked-in script wrapper — and that invocation omits the flag. So this isn't a missing code branch; it's an unmade policy choice, narrower than it might sound, that happens to default to the less safe option for backend errors specifically.

### The tradeoff

- **Turn on `--fail-closed` for all exit-2 errors (config and backend alike):** A backend flake — timeout, rate limit, garbled response — now blocks that merge instead of letting it through. Per the refinery's current operating instructions (`directives/refinery.md:20`), a blocked merge means: skip that merge request, escalate to Witness (the monitoring agent), and don't attempt an automatic fix. Under sustained backend trouble, this could stall the merge queue entirely until someone intervenes. It is unambiguously safer against the failure mode that already happened twice tonight.
- **Leave it fail-open (status quo):** Merges keep flowing even when the review backend is unhealthy, but every one of those merges lands with zero review, and nothing distinguishes "reviewed and approved" from "review never ran" in the record. That is exactly how `om-7ae` — a real, shipped security hole — got into `main` for several hours tonight.

### Middle options

- **Retry-then-block:** Have the gate itself retry the backend a fixed number of times (rather than relying on refinery's ad hoc prose retry logic), and only fail closed once retries are exhausted. This absorbs single transient blips without stalling the queue, at the cost of slower merges during a real outage and more gate code to maintain and test.
- **Fail-open-with-loud-escalation + auto-retro-review:** Keep merges flowing during backend trouble, but make the "review didn't run" state impossible to miss — post a highly visible flag on the merge (not just a log line) and automatically queue a retro-review job (like `om-e48`, but automatic rather than mayor-initiated) for every merge that landed on a fail-open. This preserves throughput but accepts a review-latency gap instead of a review-skip; its safety depends entirely on the retro-review actually running promptly and someone acting on what it finds.

### Recommendation

Recommend **retry-then-block**, moved into `om-gate.sh` itself rather than left as refinery-side prose (see the process note below on why that matters). A small number of retries (e.g., 2–3 with backoff) would likely have absorbed tonight's single malformed-response flake without ever exposing an unreviewed merge, while still failing closed — and stalling the queue — if the backend is genuinely down rather than just blipping. Plain `--fail-closed` with no retry is the safer fallback if you'd rather not carry the added retry-logic complexity; plain fail-open, even with better escalation, is the one option that structurally repeats tonight's incident.

**Separate from the fail-open/fail-closed axis:** whichever option you choose, right now both the "gate had a real problem" detection (the fail-config/fail-infra branch) *and* the successful mitigation tonight (refinery's retry) live as prose instructions an agent reads and executes each cycle, not as tested code in `om-gate.sh`. Only the config-error half of that logic has actually been moved into the script. Recommend the backend-retry logic (whichever variant above) be implemented the same way, in the gate script, where it is version-controlled and testable — not as a second piece of institutional prose that depends on every future agent reading and following it correctly. This is also linked to a deployment-integrity gap: `om-c05` shipped versioned deploy plus drift detection (a manifest with per-file sha256, and self-hash logging in the deployed gate) so drift between the checked-in gate script and what's installed can now be *detected*. It does not, by itself, close the gap — nothing yet signals a running agent to re-read after a deploy, so an agent already holding the old prose in context keeps acting on it even though the on-disk files are correct; the drift check reports IN_SYNC in exactly that failure state. That remainder is tracked as `om-sn6` (P2, open).

---

## Decision 2: Does `om-3pf` need a fresh, independently-verified review?

**Beads:** `om-e48` (P2, closed), for context also `om-byp`/`om-7ae` (both closed)

### Background

Both unreviewed merges from the incident window got a "retro-review" — someone ran `om review` against the already-merged diff after the fact, to check for anything a real review would have caught. For `om-byp`, that retro-review is solid: it found a genuine, shipped P1 security bug (`om-7ae`, a path-traversal vulnerability that could let a reviewed repo's config file make `om` read and leak arbitrary files) and it also found and fixed a real config-precedence bug on the spot, with regression tests added. That trail is externally verifiable — you can point at the security fix commit and the new tests.

`om-3pf` is thinner. The retro-review bead (`om-e48`) does record a verdict for it — "APPROVE, score 0.72" — with one finding filed as a follow-up (`om-owb`, P3, a pre-existing CI runner risk unrelated to this change) and two other findings dismissed as non-issues. But that verdict exists only as a note the reviewing polecat wrote on the `om-e48` bead itself, not as a comment on `om-3pf`'s own merge record the way the gate normally documents a verdict — and unlike `om-byp`, it didn't turn up anything that required a fix. So there is a self-reported pass, but not the same standard of corroborating evidence (a fix, a test, an externally-checkable artifact) that makes `om-byp`'s review convincing on its own terms.

### Concretely, what's actually at risk

`om-3pf`'s merged diff (commit `be2c233`) is small and low-sensitivity: 26 added lines in `.github/workflows/ci.yml`, adding a per-package test-coverage report to CI. It does not touch application code, config parsing, or anything security-sensitive, and the coverage step itself is explicitly non-gating (`continue-on-error`, so it can't itself break or mask a build). This is a materially smaller and lower-risk change than `om-byp`'s (which touched config-loading logic and did contain a real vulnerability).

### Options

1. **You run `om review` yourself, standalone, against the merged diff** — an independent check outside the polecat/gate pipeline that produced the existing self-reported verdict.
2. **File and dispatch a fresh review bead** — same idea as option 1, but done by a new polecat through the normal process, which would produce a verdict recorded the standard way (as a comment on a tracked bead) rather than as a note on an already-closed retro-review bead.
3. **Accept the existing retro-review as sufficient**, on the grounds that the diff is small, non-sensitive, non-gating, and already got a passing verdict with one (unrelated, pre-existing) finding filed separately.

### Recommendation

Given the diff's small size and low sensitivity, recommend option 3 (accept as-is) unless you want the evidentiary bar for "reviewed" to be uniform across both merges — in which case option 2 is the cleaner fix, since it produces the same kind of durable, checkable record `om-byp` already has, without much cost given how small the diff is.

---

## Decision 3 (brief): Two queued P2s awaiting dispatch approval

These are unrelated to the gate incident above but are sitting in the queue waiting for a go-ahead, and both are recurrence-pattern bugs rather than one-off annoyances.

**`gt-9pn` — derive the tripwire's known-actor list from runtime, instead of hand-maintaining it.** There's a safety check ("tripwire") that runs on every merge gate town-wide and flags unrecognized agent identities as suspicious. Its list of legitimate agent-name patterns is a hand-maintained list in code, and it has already been wrong twice in two separate incidents (once missing `"unknown"`, once missing `"dog"` — bead IDs `gt-ro0` and `gt-kvc`), each requiring a manual patch. Two recurrences of the same class of gap is a pattern, and each false alarm makes the tripwire something agents learn to route around rather than trust — which is the exact erosion path that eventually lets a real problem through unflagged. The fix is to generate the list from the code that actually constructs agent identities, so it can't drift out of sync again. This can wait — it's a reliability/trust issue with a monitoring tool, not an active hole — but it's the same shape of problem as the gate issues above (a safety mechanism that's silently less strict than believed), so it's included here for visibility.

**`gt-2bj` — test fixtures are creating real tmux sessions on the production server.** A recurring test-isolation bug: some test suite spawns real terminal sessions on the live multi-agent server instead of an isolated one, and those sessions then show up as confusing "zombie" worker entries in production monitoring. It has already recurred after a prior fix (`gt-2nu`) and is the same defect *class* as a separate, already-resolved incident from earlier the same day (escalation `hq-wisp-sloih`), where test code polluted the production database instead of the production terminal server — different resource, same root cause: tests not being sufficiently isolated from production infrastructure. This one is lower urgency in the moment (it produces confusing noise, not incorrect merges or data loss) but is worth prioritizing because it's now recurred at least three times across two different resources, suggesting a systemic gap in how test isolation is enforced rather than a one-off bug.

---

## Summary of asks

1. **Decision 1 (`om-yed`):** pick a policy for backend-execution-error handling in the gate — fail-open (status quo), fail-closed, retry-then-block (recommended), or fail-open-with-escalation.
2. **Decision 2 (`om-e48`/`om-3pf`):** accept the existing retro-review verdict, or commission a fresh, independently-recorded review.
3. **Decision 3 (`gt-9pn`, `gt-2bj`):** approve dispatch of both, on your own timeline — neither is time-critical, but both are recurring-defect patterns worth closing out.
