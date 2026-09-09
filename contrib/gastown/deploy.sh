#!/usr/bin/env bash
# deploy.sh — single command to install, update, or check the om gastown
# editorial harness (om-gate.sh, the refinery-patrol formula overlay, the
# refinery directive) on a rig.
#
# Replaces the bare `cp` steps in README.md's Install section, which had no
# version stamp, no checksum, and no way to tell "up to date" from "drifted"
# apart from a human eyeballing md5sums (see om-c05, om-rym). Every deploy
# writes a manifest — source commit + per-file sha256 — to
# <town>/<rig>/.gastown-harness-manifest.json, so a later run (or --check
# alone) can classify each artifact as in sync, drifted, missing, or
# hand-edited since the last deploy, instead of relying on an agent's habit
# of running an ad hoc md5 check.
#
# Usage:
#   deploy.sh --rig <name> [--town <path>] [--check] [--force]
#
# Options:
#   --rig <name>    rig to deploy to (required)
#   --town <path>   town root (default: $HOME/gt)
#   --check         report drift only; never write anything
#   --force         overwrite a file even if it was hand-edited since the
#                   last deploy (diverges from the recorded manifest hash)
#
# Exit codes:
#   0   in sync (--check) or deploy completed with nothing blocked
#   1   drift detected (--check), or a hand-edited file blocked deploy
#   2   usage error or missing dependency (jq)
#
# Requires: jq. git is used to stamp the source commit when available and
# is skipped (source_commit "unknown") when absent.

set -u -o pipefail

log() { printf 'deploy: %s\n' "$*" >&2; }

usage_error() {
  log "usage error: $*"
  log "usage: deploy.sh --rig <name> [--town <path>] [--check] [--force]"
  exit 2
}

rig=""
town="${HOME}/gt"
check_only="no"
force="no"

need_value() { [ $# -ge 2 ] || usage_error "$1 needs a value"; }
while [ $# -gt 0 ]; do
  case "$1" in
    --rig) need_value "$@"; rig="$2"; shift 2 ;;
    --town) need_value "$@"; town="$2"; shift 2 ;;
    --check) check_only="yes"; shift ;;
    --force) force="yes"; shift ;;
    *) usage_error "unknown argument: $1" ;;
  esac
done
[ -n "$rig" ] || usage_error "--rig is required"

command -v jq >/dev/null 2>&1 || { log "jq is required"; exit 2; }

if command -v sha256sum >/dev/null 2>&1; then
  sha256_of() { sha256sum "$1" | awk '{print $1}'; }
elif command -v shasum >/dev/null 2>&1; then
  sha256_of() { shasum -a 256 "$1" | awk '{print $1}'; }
else
  log "no sha256 tool found (need sha256sum or shasum)"
  exit 2
fi

script_dir="$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)"

source_commit="unknown"
if command -v git >/dev/null 2>&1; then
  source_commit="$(git -C "$script_dir" rev-parse HEAD 2>/dev/null || echo unknown)"
fi

rig_dir="$town/$rig"
manifest="$rig_dir/.gastown-harness-manifest.json"
manifest_json="{}"
[ -f "$manifest" ] && manifest_json="$(cat "$manifest")"

# Parallel indexed arrays (not associative — this script targets bash 3.2,
# the macOS default, which has no `declare -A`).
sources=("om-gate.sh" "formula-overlays/mol-refinery-patrol.toml" "directives/refinery.md")
targets=("scripts/om-gate.sh" "formula-overlays/mol-refinery-patrol.toml" "directives/refinery.md")

status=0
deployed_hashes=("" "" "")

i=0
while [ "$i" -lt "${#sources[@]}" ]; do
  src="${sources[$i]}"
  target_rel="${targets[$i]}"
  src_path="$script_dir/$src"
  target_path="$rig_dir/$target_rel"
  src_hash="$(sha256_of "$src_path")"

  if [ ! -f "$target_path" ]; then
    state="MISSING"
  else
    installed_hash="$(sha256_of "$target_path")"
    if [ "$installed_hash" = "$src_hash" ]; then
      state="IN_SYNC"
    else
      manifest_hash="$(printf '%s' "$manifest_json" | jq -r --arg f "$target_rel" '.files[$f] // empty')"
      if [ -n "$manifest_hash" ] && [ "$manifest_hash" != "$installed_hash" ]; then
        state="HAND_EDITED"
      else
        state="DRIFTED"
      fi
    fi
  fi

  if [ "$check_only" = "yes" ]; then
    log "$target_rel: $state"
    [ "$state" = "IN_SYNC" ] || status=1
    i=$((i + 1))
    continue
  fi

  case "$state" in
    IN_SYNC)
      log "$target_rel: already in sync"
      deployed_hashes[i]="$src_hash"
      ;;
    HAND_EDITED)
      if [ "$force" = "yes" ]; then
        log "$target_rel: hand-edited since last deploy — overwriting (--force)"
        mkdir -p "$(dirname "$target_path")"
        cp "$src_path" "$target_path"
        deployed_hashes[i]="$src_hash"
      else
        log "$target_rel: hand-edited since last deploy — NOT overwriting (rerun with --force to replace, or merge your edits back into $src)"
        installed_hash="$(sha256_of "$target_path")"
        deployed_hashes[i]="$installed_hash"
        status=1
      fi
      ;;
    MISSING|DRIFTED)
      mkdir -p "$(dirname "$target_path")"
      cp "$src_path" "$target_path"
      log "$target_rel: deployed ($state -> IN_SYNC)"
      deployed_hashes[i]="$src_hash"
      ;;
  esac
  i=$((i + 1))
done

if [ "$check_only" = "yes" ]; then
  if [ "$status" -eq 0 ]; then
    log "all artifacts in sync"
  else
    log "drift detected"
  fi
  exit "$status"
fi

[ -f "$rig_dir/scripts/om-gate.sh" ] && chmod +x "$rig_dir/scripts/om-gate.sh"

if [ "$status" -eq 0 ]; then
  tmp_manifest="$(mktemp "${TMPDIR:-/tmp}/gastown-manifest.XXXXXX")"
  jq -n \
    --arg ts "$(date -u +%Y-%m-%dT%H:%M:%SZ)" \
    --arg commit "$source_commit" \
    --arg f0 "${targets[0]}" --arg h0 "${deployed_hashes[0]}" \
    --arg f1 "${targets[1]}" --arg h1 "${deployed_hashes[1]}" \
    --arg f2 "${targets[2]}" --arg h2 "${deployed_hashes[2]}" \
    '{deployed_at: $ts, source_commit: $commit, files: {($f0): $h0, ($f1): $h1, ($f2): $h2}}' \
    > "$tmp_manifest"
  mkdir -p "$rig_dir"
  mv "$tmp_manifest" "$manifest"
  log "manifest written: $manifest (source commit $source_commit)"
else
  log "deploy incomplete — manifest NOT updated (resolve hand-edited files above, or rerun with --force)"
fi

exit "$status"
