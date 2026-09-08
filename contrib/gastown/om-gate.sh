#!/usr/bin/env bash
# om-gate.sh — gastown pre-merge editorial gate wrapping `om review`.
#
# Invoked by the refinery (via the mol-refinery-patrol formula overlay in
# this directory) against the rehearsal merge of an MR branch. Maps om's
# exit codes onto gate semantics:
#
#   om exit 0 (approve)          -> gate exit 0 (merge proceeds)
#   om exit 1 (request_changes)  -> gate exit 1 (editorial rejection:
#                                   findings are appended to the MR bead's
#                                   notes so the FIX_NEEDED mail carries
#                                   them to the worker)
#   om exit 2 (execution error)  -> fail-open by default: log loudly and
#                                   exit 0 (an infra flake must not fake a
#                                   rejection). --fail-closed exits 2.
#
# Every completed review — approve or reject — records a score wisp in
# gastown's quality-review-result shape, keeping per-worker aggregation
# intact. Wisp recording and notes routing are best-effort: their failure
# never changes the gate verdict.
#
# Usage:
#   om-gate.sh --base <ref> --head <ref> [options]
#
# Options:
#   --base <ref>      base of the diff (e.g. origin/main)         [required]
#   --head <ref>      head of the diff (e.g. temp)                [required]
#   --dir <path>      repository directory (default ".")
#   --mr <bead-id>    MR bead: rejection findings are appended to its notes
#   --worker <name>   polecat name for the score wisp (default "unknown")
#   --rig <name>      rig name for the score wisp (default "unknown")
#   --fail-closed     exit 2 on om execution error instead of failing open
#
# Requires: om, jq. bd and gt are used when present (notes routing, wisp
# recording) and skipped with a warning when absent.

set -u -o pipefail

log() { printf 'om-gate: %s\n' "$*" >&2; }

base=""
head=""
dir="."
mr=""
worker="unknown"
rig="unknown"
fail_closed="no"

while [ $# -gt 0 ]; do
  case "$1" in
    --base) base="${2:?om-gate: --base needs a value}"; shift 2 ;;
    --head) head="${2:?om-gate: --head needs a value}"; shift 2 ;;
    --dir) dir="${2:?om-gate: --dir needs a value}"; shift 2 ;;
    --mr) mr="${2:?om-gate: --mr needs a value}"; shift 2 ;;
    --worker) worker="${2:?om-gate: --worker needs a value}"; shift 2 ;;
    --rig) rig="${2:?om-gate: --rig needs a value}"; shift 2 ;;
    --fail-closed) fail_closed="yes"; shift ;;
    *) log "unknown argument: $1"; exit 2 ;;
  esac
done

# fail_infra handles anything that is not a verdict: missing tools, om
# exit 2, unreadable output. Fail-open is the spec default — explicitly
# logged either way so a silent pass is never truly silent.
fail_infra() {
  log "execution error: $*"
  record_wisp_failure "$*"
  if [ "$fail_closed" = "yes" ]; then
    log "fail-closed: blocking the merge (exit 2)"
    exit 2
  fi
  log "fail-open: NOT blocking the merge (exit 0); this was an infra failure, not an approval"
  exit 0
}

# record_wisp <score> <recommendation> <description> — the shape gastown's
# quality-review plugin aggregates (see plugins/quality-review/plugin.md).
record_wisp() {
  command -v gt >/dev/null 2>&1 || { log "warning: gt not found; skipping score wisp"; return 0; }
  gt plugin record-run --plugin quality-review-result --result success --rig "$rig" \
    --label "worker:$worker" --label "score:$1" --label "recommendation:$2" \
    --title "quality-review: Score $1, $2" \
    --description "$3" >/dev/null 2>&1 \
    || log "warning: score wisp recording failed (continuing)"
}

record_wisp_failure() {
  command -v gt >/dev/null 2>&1 || return 0
  gt plugin record-run --plugin quality-review-result --result failure --rig "$rig" \
    --label "worker:$worker" \
    --title "quality-review: om execution error" \
    --description "om gate execution error: $1" >/dev/null 2>&1 || true
}

[ -n "$base" ] || fail_infra "--base is required"
[ -n "$head" ] || fail_infra "--head is required"
command -v om >/dev/null 2>&1 || fail_infra "om binary not found on PATH"
command -v jq >/dev/null 2>&1 || fail_infra "jq not found on PATH"

verdict_file="$(mktemp "${TMPDIR:-/tmp}/om-verdict.XXXXXX")" \
  || fail_infra "mktemp failed"
trap 'rm -f "$verdict_file"' EXIT

log "reviewing $base..$head in $dir"
om review -C "$dir" --base "$base" --head "$head" --out "$verdict_file"
om_exit=$?

case "$om_exit" in
  0|1) ;;
  *) fail_infra "om review exited $om_exit" ;;
esac

score="$(jq -r '.score' "$verdict_file" 2>/dev/null)" \
  || fail_infra "verdict file is not valid JSON"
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
  exit 0
fi

log "request_changes (score $score) — editorial rejection"

# Route findings onto the MR bead so the existing FIX_NEEDED mail (which
# carries MR-Bead-ID) leads the worker straight to them.
if [ -n "$mr" ]; then
  if command -v bd >/dev/null 2>&1; then
    notes="$(jq -r '
      "om editorial review — request_changes (score \(.score))\n"
      + "Summary: \(.summary // "(none)")\n"
      + "Findings (\(.findings | length)):"
      + (if (.findings | length) > 0 then
          "\n" + ([.findings[]
            | "- [\(.severity)] \(.path)\(if .line and .line > 0 then ":\(.line)" else "" end) — \(.title): \(.detail)"
          ] | join("\n"))
        else "" end)' "$verdict_file")"
    if bd update "$mr" --append-notes "$notes" >/dev/null 2>&1; then
      log "findings appended to MR bead $mr notes"
    else
      log "warning: could not append findings to MR bead $mr (rejection stands)"
    fi
  else
    log "warning: bd not found; findings not routed to MR bead (rejection stands)"
  fi
else
  log "no --mr given; findings not routed to a bead (rejection stands)"
fi

exit 1
