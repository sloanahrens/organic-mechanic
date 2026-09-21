#!/usr/bin/env bash
# om-gate.sh — backend-agnostic invoker wrapping `om review`.
#
# Invoker-only: this script's job is running om, parsing its verdict, and
# routing that verdict to the MR bead and source issue. It does not decide
# whether a merge may proceed and it does not record durable proof that a
# review happened — those are `gt mq review`'s job (the git note + receipt
# bead it writes on every verdict is the actual audit trail; see the om
# gate coverage design). Called only by `gt mq review`; never invoked
# directly by the refinery. Maps om's exit codes onto gate semantics:
#
#   om exit 0 (approve)          -> gate exit 0 (verdict is recorded as a
#                                   comment on the MR bead so approvals
#                                   leave a durable audit trail)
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
# Comment routing (verdict on the MR bead, mirrored onto its source issue)
# is best-effort: its failure never changes the gate verdict, but it is
# never a silent "warning: continuing" either — see record_failure_loud. A
# gate that reviews merges but cannot prove it happened is indistinguishable
# from a gate that never ran at all (om-5cu).
#
# Usage:
#   om-gate.sh --base <ref> --head <ref> [options]
#
# Options:
#   --base <ref>            base of the diff (e.g. origin/main)   [required]
#   --head <ref>             head of the diff (e.g. temp)         [required]
#   --dir <path>             repository directory (default "."); -C is an
#                            accepted alias, matching `om review -C`. The
#                            reviewer runs in this tree, so an invocation
#                            from elsewhere still reviews and reads --dir
#                            rather than the caller's cwd (om-bw2)
#   --mr <bead-id>           MR bead: the verdict (approve or rejection
#                            findings) is recorded as a comment on it, and
#                            mirrored onto the MR's source_issue when the MR
#                            bead's description names one (see
#                            source_issue_for)
#   --worker <name>          polecat name, included in escalations on a
#                            recording failure (default "unknown")
#   --rig <name>             rig name, included in escalations on a
#                            recording failure (default "unknown")
#   --out <file>             write the JSON verdict here instead of an
#                            internal temp file, forwarded straight to
#                            `om review --out`; the caller owns this file
#                            (never deleted by this script) and can read it
#                            after the gate exits
#   --prior-findings <file>  forwarded straight to `om review
#                            --prior-findings`, unexamined
#   --timeout <seconds>      forwarded straight to `om review --timeout`,
#                            unexamined: om owns the validation (a whole
#                            number of seconds, and a positive one — see
#                            internal/cli/cli.go) and exits 2 on anything
#                            else, which this script already maps to
#                            fail-closed. Absent means "use the rig's
#                            .om.json backend timeout", exactly as before
#                            this flag existed. `gt mq review --timeout N`
#                            appends it as two argv elements, and only when
#                            the user set the flag (gt-2s27) — a gate
#                            script predating this flag would reject that
#                            as an unknown argument and fail closed, so
#                            the default path is unaffected either way.
#   --fail-closed            accepted for backward compatibility; no-op
#                            (fail-closed is the only behavior now — see
#                            om-yed)
#
# Requires: om, jq. bd and gt are used when present (comment routing,
# escalation on a recording failure) and skipped with a warning when
# absent. Comment routing uses `bd comments add`, which exists in bd 1.2.2
# and shows up in `bd show`; `bd update --append-notes` does not exist in
# all deployed bd versions.

set -u -o pipefail

log() { printf 'om-gate: %s\n' "$*" >&2; }

# usage_error exits 2 unconditionally. Reaching a verdict exit code (0 or
# 1) from a bad invocation would fake an approval or a rejection.
usage_error() {
  log "usage error: $*"
  log "usage: om-gate.sh --base <ref> --head <ref> [--dir <path>] [--mr <bead-id>] [--worker <name>] [--rig <name>] [--out <file>] [--prior-findings <file>] [--timeout <seconds>] [--fail-closed]"
  exit 2
}

base=""
head=""
dir="."
mr=""
worker="unknown"
rig="unknown"
out_arg=""
prior_findings=""
timeout_secs=""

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
    --out) need_value "$@"; out_arg="$2"; shift 2 ;;
    --prior-findings) need_value "$@"; prior_findings="$2"; shift 2 ;;
    # Held, not validated: `om review --timeout` owns the whole-seconds and
    # positivity checks and exits 2 on a bad value (including 0, which
    # Atoi happily parses), which the case below already maps to
    # fail-closed. Validating here too would add a second place for the two
    # to disagree (om-zv8).
    --timeout) need_value "$@"; timeout_secs="$2"; shift 2 ;;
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

# Bead-id grammar (matches gastown's own issuePattern): lowercase prefix,
# hyphen, alphanumeric suffix, optional numeric sub-id.
bead_id_re='^[a-z]+-[a-z0-9]+(\.[0-9]+)?$'

# source_issue_tracks_mr <candidate> <mr-bead> — true only if <candidate> is
# independently corroborated as <mr-bead>'s real source issue, via either:
#   - a `tracks` dependency from the MR bead onto it, or
#   - the "MR created: <mr-bead>" back-link comment that mq_submit/`gt done`
#     writes onto the SOURCE ISSUE (never the MR bead) at MR-creation time
#     (gastown GH#2599).
# Both signals are written at creation time by gt itself, not parsed from
# the MR bead's own description — the thing the worker under review can
# rewrite after the fact via `bd update`. Forging either one requires a
# separate, separately-attributed write against the *candidate* bead, not
# just editing the MR bead's own description.
source_issue_tracks_mr() {
  local candidate="$1" mr_id="$2"
  if bd dep list --direction=down --type=tracks --json -- "$mr_id" 2>/dev/null \
    | jq -e --arg id "$candidate" 'any(.[]?; .id == $id)' \
      >/dev/null 2>&1
  then
    return 0
  fi
  bd comments --json -- "$candidate" 2>/dev/null \
    | jq -e --arg mr "$mr_id" 'any(.[]?; .text == ("MR created: " + $mr))' \
      >/dev/null 2>&1
}

# reject_source_issue <mr-bead> <candidate> <reason> — a candidate that
# fails validation is not a routine "nothing to mirror" case, it is
# security-relevant: log it loudly and escalate (record_failure_loud),
# per this file's own "a rejected id should not be silent" principle.
reject_source_issue() {
  local mr_id="$1" candidate="$2" reason="$3"
  log "REJECTED source_issue candidate '$candidate' on MR $mr_id: $reason (verdict unchanged, not mirrored)"
  record_failure_loud "source_issue validation for MR $mr_id" "candidate=$candidate reason=$reason"
}

# source_issue_for <mr-bead> — resolve, validate, and corroborate the
# source-issue mirror target. The MR bead's description is only ever a
# CANDIDATE, never a verdict: it is written by `gt done` at submit time,
# but nothing stops the polecat under review from rewriting it afterwards
# via `bd update` before this gate runs (om-vmu). Echoes nothing (never a
# bead id) unless the candidate passes all three checks: well-formed,
# exists, and independently corroborated (source_issue_tracks_mr).
source_issue_for() {
  local mr_id="$1"
  command -v bd >/dev/null 2>&1 || return 0
  command -v jq >/dev/null 2>&1 || return 0
  local desc candidate
  desc="$(bd show --json -- "$mr_id" 2>/dev/null | jq -r '.[0].description // empty' 2>/dev/null)" || return 0
  candidate="$(printf '%s\n' "$desc" | sed -n 's/^source_issue:[[:space:]]*//p' | head -n1)"
  [ -n "$candidate" ] || return 0

  if ! printf '%s' "$candidate" | grep -Eq "$bead_id_re"; then
    reject_source_issue "$mr_id" "$candidate" "does not match bead-id shape"
    return 0
  fi
  if ! bd show -- "$candidate" >/dev/null 2>&1; then
    reject_source_issue "$mr_id" "$candidate" "bead does not exist"
    return 0
  fi
  if ! source_issue_tracks_mr "$candidate" "$mr_id"; then
    reject_source_issue "$mr_id" "$candidate" "no tracks dependency or MR-created back-link comment corroborating it"
    return 0
  fi

  printf '%s\n' "$candidate"
}

# route_comment <text> <what> — record the verdict as a comment on the MR
# bead via `bd comments add` (visible in `bd show <mr>`), and mirror it
# onto the MR's source issue when one can be found and verified. MR
# beads/wisps are ephemeral and get purged after merge (om-5cu); the source
# issue is not, so the source issue copy is the one that survives to be
# audited later. Never changes the gate verdict; every failure is loud
# (record_failure_loud). `--` precedes every bead-id positional so a
# leading-dash id (validated out by source_issue_for, but defense in depth
# for $mr too) is never read as a flag by `bd comments add`.
route_comment() {
  [ -n "$mr" ] || { log "no --mr given; $2 not routed to a bead (verdict unchanged)"; return 0; }
  command -v bd >/dev/null 2>&1 \
    || { log "warning: bd not found; $2 not routed to MR bead (verdict unchanged)"; return 0; }
  local err
  if err="$(bd comments add -- "$mr" "$1" 2>&1 >/dev/null)"; then
    log "$2 recorded as comment on MR bead $mr"
  else
    record_failure_loud "$2 comment on MR bead $mr" "$err"
  fi

  local source_issue
  source_issue="$(source_issue_for "$mr")"
  if [ -n "$source_issue" ] && [ "$source_issue" != "$mr" ]; then
    if err="$(bd comments add -- "$source_issue" "$1" 2>&1 >/dev/null)"; then
      log "$2 mirrored to source issue $source_issue (survives MR bead purge)"
    else
      record_failure_loud "$2 comment on source issue $source_issue" "$err"
    fi
  else
    log "no verified source_issue found on MR bead $mr; $2 not mirrored beyond the MR bead"
  fi
}

command -v om >/dev/null 2>&1 || fail_infra "om binary not found on PATH"
command -v jq >/dev/null 2>&1 || fail_infra "jq not found on PATH"

# Guard against the cmux claude shim: when it sits first on PATH it merges
# its own settings into every child claude process and injects a
# synchronous PermissionRequest hook that blocks any invocation outside
# bypassPermissions — a round trip to a cmux UI a headless gate run can
# never reach (om-xij). `om` applies the same guard itself before spawning
# its backend (see internal/backend/backend.go), but this belt-and-suspenders
# copy keeps deployed gate-script installs safe even against an om binary
# built before that fix landed.
export CMUX_CLAUDE_HOOKS_DISABLED=1
guarded_path=""
saved_ifs="$IFS"
IFS=':'
for path_entry in $PATH; do
  case "$path_entry" in
    *cmux-cli-shims*) continue ;;
  esac
  guarded_path="${guarded_path:+$guarded_path:}$path_entry"
done
IFS="$saved_ifs"
export PATH="$guarded_path"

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

# A caller-supplied --out is the caller's file to keep (gt mq review needs
# to read the verdict back after this script exits) — only an internal
# mktemp fallback is cleaned up on exit.
if [ -n "$out_arg" ]; then
  verdict_file="$out_arg"
else
  verdict_file="$(mktemp "${TMPDIR:-/tmp}/om-verdict.XXXXXX")" \
    || fail_infra "mktemp failed"
fi
stderr_file="$(mktemp "${TMPDIR:-/tmp}/om-stderr.XXXXXX")" \
  || fail_infra "mktemp failed"
trap 'rm -f "$stderr_file"; [ -n "$out_arg" ] || rm -f "$verdict_file"' EXIT

log "reviewing $base..$head in $dir"
om_review_args=(-C "$dir" --base "$base" --head "$head" --out "$verdict_file")
[ -z "$prior_findings" ] || om_review_args+=(--prior-findings "$prior_findings")
# Logged when set: an override changes how long a review may run, and the
# gate's own log is where "which timeout actually executed" is answerable
# (same reasoning as the self-hash line above). Silent when unset so the
# default path's log stays byte-identical to a pre-om-zv8 gate.
if [ -n "$timeout_secs" ]; then
  log "backend timeout override: ${timeout_secs}s (forwarded to om review)"
  om_review_args+=(--timeout "$timeout_secs")
fi
# Captured (not streamed) so the gate can inspect the full text below to
# tell a config error (routes a dedicated bead comment) apart from any
# other execution error before it decides anything; both fail closed.
# Replayed to stderr right after so nothing is lost from the CI log.
om review "${om_review_args[@]}" 2>"$stderr_file"
om_exit=$?
om_stderr="$(cat "$stderr_file" 2>/dev/null)"
[ -z "$om_stderr" ] || printf '%s\n' "$om_stderr" >&2

case "$om_exit" in
  0|1) ;;
  *)
    detail="om review exited $om_exit: $om_stderr"
    # Anchored at the start of stderr, not a substring match. Nothing can
    # precede the label on the config-error path: runReview parses flags,
    # then calls config.Load, and only then does any diff or backend work
    # run — so a config-load failure is om's first write to stderr. (Other
    # errors reach stderr embedded INSIDE one of om's lines: gitdiff and
    # the backend both fold subprocess stderr into the returned error
    # rather than passing it through, and backend/extract.go's warnings
    # only happen well after a config that loaded.)
    # A substring match would therefore also catch a backend that crashed
    # while reviewing a diff containing the literal phrase, mislabeling a
    # transient infra flake as a deterministic config error. Reverting the
    # om-j23 loosening: the prefix already matched every case in scope.
    # Covered by TestGateRoutesConfigErrorToFailConfig and
    # TestGateKeepsInfraErrorsOffTheConfigPath in om_gate_test.go.
    case "$om_stderr" in
      "om: config error:"*) fail_config "$detail" ;;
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
finding_count="$(jq -r '.findings | length' "$verdict_file")"
severity_breakdown="$(jq -r \
  '[.findings[].severity] | group_by(.) | map("\(length) \(.[0])") | join(", ")' \
  "$verdict_file")"

if [ "$om_exit" -eq 0 ]; then
  log "approve (score $score) — merge may proceed"
  # Approvals need a durable record too: comment routing is best-effort,
  # and an approved merge with no persisted verdict is unauditable.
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
