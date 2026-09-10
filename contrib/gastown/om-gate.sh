#!/usr/bin/env bash
# om-gate.sh — gastown pre-merge editorial gate wrapping `om review`.
#
# Invoked by the refinery (via the mol-refinery-patrol formula overlay in
# this directory) against the rehearsal merge of an MR branch. Maps om's
# exit codes onto gate semantics:
#
#   om exit 0 (approve)          -> gate exit 0 (merge proceeds; the
#                                   verdict is recorded as a comment on
#                                   the MR bead so approvals leave a
#                                   durable audit trail)
#   om exit 1 (request_changes)  -> gate exit 1 (editorial rejection:
#                                   findings are recorded as a comment on
#                                   the MR bead so the FIX_NEEDED mail
#                                   carries them to the worker)
#   om exit 2 (execution error)  -> fail-closed: log loudly and exit 2,
#                                   blocking the merge. An unobtainable
#                                   verdict is never an approval. This used
#                                   to fail open by default (--fail-closed
#                                   was an opt-in) until a backend flake
#                                   nearly let an unreviewed branch merge —
#                                   see om-yed. There is no fail-open mode.
#   om exit 2, stderr says       -> Same fail-closed exit 2 as any other
#   "om: config error:"             execution error. A malformed .om.json
#                                    (or user config) is deterministic: the
#                                    same repo at the same commit fails the
#                                    same way on every run until a human
#                                    fixes the file — that is exactly how
#                                    om-cix happened, two merges landed
#                                    unreviewed before the fail-open of the
#                                    time was caught.
#
# Usage errors (bad flags, missing --base/--head) always exit 2: a
# misinvocation must never read as a verdict.
#
# Every completed review — approve or reject — records a score wisp in
# gastown's quality-review-result shape, keeping per-worker aggregation
# intact. The verdict is also mirrored as a comment on the MR bead's
# source issue (not just the MR bead itself): MR beads/wisps are ephemeral
# and get purged after merge, so a receipt that lives only there does not
# survive to be audited later (om-5cu). Wisp recording and comment routing
# are best-effort: their failure never changes the gate verdict, but it is
# never a silent "warning: continuing" either — see record_failure_loud.
# A gate that reviews merges but cannot prove it happened is indistinguishable
# from a gate that never ran at all (om-5cu).
#
# Usage:
#   om-gate.sh --base <ref> --head <ref> [options]
#
# Options:
#   --base <ref>      base of the diff (e.g. origin/main)         [required]
#   --head <ref>      head of the diff (e.g. temp)                [required]
#   --dir <path>      repository directory (default "."); -C is an
#                     accepted alias, matching `om review -C`
#   --mr <bead-id>    MR bead: the verdict (approve or rejection findings)
#                     is recorded as a comment on it, and mirrored onto the
#                     MR's source_issue when the MR bead's description
#                     names one (see source_issue_for)
#   --worker <name>   polecat name for the score wisp (default "unknown")
#   --rig <name>      rig name for the score wisp (default "unknown")
#   --fail-closed     accepted for backward compatibility; no-op (fail-
#                     closed is the only behavior now — see om-yed)
#
# Requires: om, jq. bd and gt are used when present (comment routing, wisp
# recording) and skipped with a warning when absent. Comment routing uses
# `bd comments add`, which exists in bd 1.2.2 and shows up in `bd show`;
# `bd update --append-notes` does not exist in all deployed bd versions.

set -u -o pipefail

log() { printf 'om-gate: %s\n' "$*" >&2; }

# usage_error exits 2 unconditionally. Reaching a verdict exit code (0 or
# 1) from a bad invocation would fake an approval or a rejection.
usage_error() {
  log "usage error: $*"
  log "usage: om-gate.sh --base <ref> --head <ref> [--dir <path>] [--mr <bead-id>] [--worker <name>] [--rig <name>] [--fail-closed]"
  exit 2
}

base=""
head=""
dir="."
mr=""
worker="unknown"
rig="unknown"

# Flag values are checked explicitly: `${2:?}` would abort with exit 1,
# which the refinery reads as an editorial rejection.
need_value() { [ $# -ge 2 ] || usage_error "$1 needs a value"; }
while [ $# -gt 0 ]; do
  case "$1" in
    --base) need_value "$@"; base="$2"; shift 2 ;;
    --head) need_value "$@"; head="$2"; shift 2 ;;
    --dir|-C) need_value "$@"; dir="$2"; shift 2 ;;
    --mr) need_value "$@"; mr="$2"; shift 2 ;;
    --worker) need_value "$@"; worker="$2"; shift 2 ;;
    --rig) need_value "$@"; rig="$2"; shift 2 ;;
    # No-op: fail-closed is the only behavior now (om-yed). Accepted so
    # any caller already passing it keeps working unchanged.
    --fail-closed) shift ;;
    *) usage_error "unknown argument: $1" ;;
  esac
done

[ -n "$base" ] || usage_error "--base is required"
[ -n "$head" ] || usage_error "--head is required"

# fail_infra handles anything that is not a verdict: missing tools, om
# exit 2, unreadable output. Fails closed unconditionally: an unobtainable
# verdict is never an approval (om-yed). Always logged so a blocked merge
# is never a silent mystery.
fail_infra() {
  log "execution error: $*"
  record_wisp_failure "$*"
  log "fail-closed: blocking the merge (exit 2)"
  exit 2
}

# fail_config handles a deterministic config-loading failure (om's stderr
# starts with "om: config error:" — see internal/cli/cli.go). Exits the
# same way as fail_infra, but additionally routes a dedicated "config
# error" comment to the MR bead: a malformed .om.json fails identically on
# every run until a human fixes the file, which is worth calling out
# distinctly from a transient backend flake in the durable record.
fail_config() {
  log "config error: $*"
  record_wisp_failure "$*"
  route_comment "om gate: config error — merge blocked (fail-closed)
$*" "config error"
  log "fail-closed: blocking the merge (exit 2); config errors always fail closed"
  exit 2
}

# record_failure_loud <what> <err> — makes a telemetry-recording failure
# impossible to miss. Before om-5cu, this was a passive "warning:
# continuing" log line that nobody read: the gate reviewed merges but
# reported nothing, and the silence was indistinguishable from "the gate
# never ran". It still never changes the gate verdict — a missing receipt
# is not a code defect in the reviewed branch — but a human now gets paged
# instead of a log line nobody tails. Escalation is itself best-effort
# (if `gt` is broken too, there is nothing left to page with) but its
# failure is still logged, so degradation is never fully silent.
record_failure_loud() {
  local what="$1" err="$2"
  log "RECORD FAILURE: $what could not be recorded (verdict unchanged): ${err:-no error output}"
  command -v gt >/dev/null 2>&1 || return 0
  gt escalate "om-gate: $what recording failed (rig=$rig worker=$worker mr=${mr:-none})" \
    --severity high --source om-gate.sh \
    --reason "${err:-no error output}" \
    --fingerprint "om-gate:record-failure:$rig:$what" >/dev/null 2>&1 \
    || log "RECORD FAILURE: escalation itself failed; nothing further will surface this"
}

# record_wisp <score> <recommendation> <description> — the shape gastown's
# quality-review plugin aggregates (see plugins/quality-review/plugin.md).
record_wisp() {
  command -v gt >/dev/null 2>&1 || { log "warning: gt not found; skipping score wisp"; return 0; }
  local err
  if ! err="$(gt plugin record-run --plugin quality-review-result --result success --rig "$rig" \
    --label "worker:$worker" --label "score:$1" --label "recommendation:$2" \
    --title "quality-review: Score $1, $2" \
    --description "$3" 2>&1 >/dev/null)"; then
    record_failure_loud "quality-review-result score wisp" "$err"
  fi
}

record_wisp_failure() {
  command -v gt >/dev/null 2>&1 || return 0
  local err
  if ! err="$(gt plugin record-run --plugin quality-review-result --result failure --rig "$rig" \
    --label "worker:$worker" \
    --title "quality-review: om execution error" \
    --description "om gate execution error: $1" 2>&1 >/dev/null)"; then
    record_failure_loud "execution-error wisp" "$err"
  fi
}

# source_issue_for <mr-bead> — extract the "source_issue: <id>" line that
# `gt done`/mq_submit writes into every MR bead's description. Best-effort:
# echoes nothing if bd/jq are missing, the bead can't be read, or the line
# isn't present (e.g. a hand-crafted MR bead in a test).
source_issue_for() {
  command -v bd >/dev/null 2>&1 || return 0
  command -v jq >/dev/null 2>&1 || return 0
  local desc
  desc="$(bd show "$1" --json 2>/dev/null | jq -r '.[0].description // empty' 2>/dev/null)" || return 0
  printf '%s\n' "$desc" | sed -n 's/^source_issue:[[:space:]]*//p' | head -n1
}

# route_comment <text> <what> — record the verdict as a comment on the MR
# bead via `bd comments add` (visible in `bd show <mr>`), and mirror it
# onto the MR's source issue when one can be found. MR beads/wisps are
# ephemeral and get purged after merge (om-5cu); the source issue is not,
# so the source issue copy is the one that survives to be audited later.
# Never changes the gate verdict; every failure is loud (record_failure_loud).
route_comment() {
  [ -n "$mr" ] || { log "no --mr given; $2 not routed to a bead (verdict unchanged)"; return 0; }
  command -v bd >/dev/null 2>&1 \
    || { log "warning: bd not found; $2 not routed to MR bead (verdict unchanged)"; return 0; }
  local err
  if err="$(bd comments add "$mr" "$1" 2>&1 >/dev/null)"; then
    log "$2 recorded as comment on MR bead $mr"
  else
    record_failure_loud "$2 comment on MR bead $mr" "$err"
  fi

  local source_issue
  source_issue="$(source_issue_for "$mr")"
  if [ -n "$source_issue" ] && [ "$source_issue" != "$mr" ]; then
    if err="$(bd comments add "$source_issue" "$1" 2>&1 >/dev/null)"; then
      log "$2 mirrored to source issue $source_issue (survives MR bead purge)"
    else
      record_failure_loud "$2 comment on source issue $source_issue" "$err"
    fi
  else
    log "no source_issue found on MR bead $mr; $2 not mirrored beyond the MR bead"
  fi
}

command -v om >/dev/null 2>&1 || fail_infra "om binary not found on PATH"
command -v jq >/dev/null 2>&1 || fail_infra "jq not found on PATH"

# Log this script's own hash on every run: the cheapest possible defense
# against silently running a drifted copy (om-c05). Deploy.sh's manifest
# records the same hash under deploy, so "which version actually executed"
# is answerable from the gate's own log line, not just from a separate
# drift check that only runs when an agent remembers to run it.
self_path="${BASH_SOURCE[0]:-$0}"
if [ -r "$self_path" ]; then
  self_hash="$(sha256sum "$self_path" 2>/dev/null | awk '{print $1}')"
  [ -n "$self_hash" ] || self_hash="$(shasum -a 256 "$self_path" 2>/dev/null | awk '{print $1}')"
  [ -n "$self_hash" ] && log "gate script sha256: $self_hash ($self_path)"
fi

verdict_file="$(mktemp "${TMPDIR:-/tmp}/om-verdict.XXXXXX")" \
  || fail_infra "mktemp failed"
stderr_file="$(mktemp "${TMPDIR:-/tmp}/om-stderr.XXXXXX")" \
  || fail_infra "mktemp failed"
trap 'rm -f "$verdict_file" "$stderr_file"' EXIT

log "reviewing $base..$head in $dir"
# Captured (not streamed) so the gate can inspect the full text below to
# tell a config error (routes a dedicated bead comment) apart from any
# other execution error before it decides anything; both fail closed.
# Replayed to stderr right after so nothing is lost from the CI log.
om review -C "$dir" --base "$base" --head "$head" --out "$verdict_file" \
  2>"$stderr_file"
om_exit=$?
om_stderr="$(cat "$stderr_file" 2>/dev/null)"
[ -z "$om_stderr" ] || printf '%s\n' "$om_stderr" >&2

case "$om_exit" in
  0|1) ;;
  *)
    detail="om review exited $om_exit: $om_stderr"
    case "$om_stderr" in
      *"om: config error:"*) fail_config "$detail" ;;
      *) fail_infra "$detail" ;;
    esac
    ;;
esac

# Validate the verdict shape before trusting any field: `jq -r` renders a
# missing key as the string "null", which would otherwise propagate into
# wisp labels and bead comments unnoticed.
jq -e 'type == "object"
  and (.score | type == "number")
  and (.verdict | type == "string")
  and (.findings | type == "array")' "$verdict_file" >/dev/null 2>&1 \
  || fail_infra "verdict file is not valid JSON or is missing score/verdict/findings"

score="$(jq -r '.score' "$verdict_file")"
recommendation="$(jq -r '.verdict' "$verdict_file")"
finding_count="$(jq -r '.findings | length' "$verdict_file")"
severity_breakdown="$(jq -r \
  '[.findings[].severity] | group_by(.) | map("\(length) \(.[0])") | join(", ")' \
  "$verdict_file")"

description="Score: $score, $recommendation. Findings: $finding_count"
if [ -n "$severity_breakdown" ]; then
  description="$description ($severity_breakdown)"
fi
record_wisp "$score" "$recommendation" "$description"

if [ "$om_exit" -eq 0 ]; then
  log "approve (score $score) — merge may proceed"
  # Approvals need a durable record too: the wisp is best-effort, and an
  # approved merge with no persisted verdict is unauditable.
  route_comment "om editorial review — approve (score $score)
Summary: $(jq -r '.summary // "(none)"' "$verdict_file")
Findings: $finding_count${severity_breakdown:+ ($severity_breakdown)}" \
    "approval verdict"
  exit 0
fi

log "request_changes (score $score) — editorial rejection"

# Route findings onto the MR bead so the existing FIX_NEEDED mail (which
# carries MR-Bead-ID) leads the worker straight to them.
findings_comment="$(jq -r '
  "om editorial review — request_changes (score \(.score))\n"
  + "Summary: \(.summary // "(none)")\n"
  + "Findings (\(.findings | length)):"
  + (if (.findings | length) > 0 then
      "\n" + ([.findings[]
        | "- [\(.severity)] \(.path)\(if .line and .line > 0 then ":\(.line)" else "" end) — \(.title): \(.detail)"
      ] | join("\n"))
    else "" end)' "$verdict_file")"
route_comment "$findings_comment" "rejection findings"

exit 1
