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
# alone) can classify each artifact as in sync, drifted, missing, hand-edited
# since the last deploy, or unmanaged (differs from source with no manifest
# record — e.g. installed via the old bare-cp steps), instead of relying on
# an agent's habit of running an ad hoc md5 check.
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
#   1   drift detected (--check), or a hand-edited/unmanaged file blocked
#       deploy, or a copy failed
#   2   usage error, missing dependency (jq), or a source artifact is missing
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

# Copy src_path to target_path, error-checking both the mkdir and the cp
# (neither is checked by `set -u -o pipefail` alone — a read-only rig dir,
# full disk, or immutable target must not be reported as a successful
# deploy). Returns non-zero on failure.
deploy_file() {
  local src_path="$1" target_path="$2"
  mkdir -p "$(dirname "$target_path")" && cp "$src_path" "$target_path"
}

i=0
while [ "$i" -lt "${#sources[@]}" ]; do
  src="${sources[$i]}"
  target_rel="${targets[$i]}"
  src_path="$script_dir/$src"
  target_path="$rig_dir/$target_rel"

  if [ ! -f "$src_path" ]; then
    log "FATAL: source artifact missing: $src_path"
    exit 2
  fi
  src_hash="$(sha256_of "$src_path")"

  if [ ! -f "$target_path" ]; then
    state="MISSING"
  else
    installed_hash="$(sha256_of "$target_path")"
    if [ "$installed_hash" = "$src_hash" ]; then
      state="IN_SYNC"
    else
      manifest_hash="$(printf '%s' "$manifest_json" | jq -r --arg f "$target_rel" '.files[$f] // empty')"
      if [ -z "$manifest_hash" ]; then
        # No manifest entry: we cannot tell "stale copy from the old bare-cp
        # install steps" from "hand-merged content" apart — treat it as
        # unmanaged and require --force rather than silently overwriting
        # (om-24o #1).
        state="UNMANAGED"
      elif [ "$manifest_hash" != "$installed_hash" ]; then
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
    HAND_EDITED|UNMANAGED)
      if [ "$force" = "yes" ]; then
        log "$target_rel: $state since last deploy — overwriting (--force)"
        if deploy_file "$src_path" "$target_path"; then
          deployed_hashes[i]="$src_hash"
        else
          log "$target_rel: ERROR — failed to write $target_path"
          deployed_hashes[i]="$(sha256_of "$target_path" 2>/dev/null || true)"
          status=1
        fi
      else
        if [ "$state" = "UNMANAGED" ]; then
          log "$target_rel: differs from source with no deploy record — NOT overwriting (rerun with --force if this is stale content you want replaced, or hand-merge your changes into $src and rerun to record it)"
        else
          log "$target_rel: hand-edited since last deploy — NOT overwriting (rerun with --force to replace, or merge your edits back into $src)"
        fi
        deployed_hashes[i]="$(sha256_of "$target_path")"
        status=1
      fi
      ;;
    MISSING|DRIFTED)
      if deploy_file "$src_path" "$target_path"; then
        log "$target_rel: deployed ($state -> IN_SYNC)"
        deployed_hashes[i]="$src_hash"
      else
        log "$target_rel: ERROR — failed to deploy $target_path"
        deployed_hashes[i]="$(sha256_of "$target_path" 2>/dev/null || true)"
        status=1
      fi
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

# Always record what is actually on disk, even when this run is blocked or
# a copy failed — deployed_hashes already holds the correct current hash for
# every file, deployed or not. A stale manifest (written only on full
# success) misclassifies the *other*, untouched files as HAND_EDITED on the
# next run, wedging the harness (om-24o #2). The non-zero exit code alone
# signals an incomplete run.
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
if [ "$status" -eq 0 ]; then
  log "manifest written: $manifest (source commit $source_commit)"
else
  log "manifest updated to reflect actual on-disk state: $manifest — deploy incomplete (resolve blocked/failed files above, or rerun with --force)"
fi

exit "$status"
