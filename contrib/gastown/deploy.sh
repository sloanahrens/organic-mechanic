#!/usr/bin/env bash
# deploy.sh — single command to install, update, or check the om gastown
# editorial harness (om-gate.sh, the refinery-patrol formula overlay, the
# refinery directive) on a rig.
#
# Replaces the manual `cp` steps the README's Install section once gave, which
# had no version stamp, no checksum, and no way to tell "up to date" from "drifted"
# apart from a human eyeballing md5sums (see om-c05, om-rym). Every deploy
# writes a manifest — source commit + per-file sha256 — to
# <town>/<rig>/.gastown-harness-manifest.json, so a later run (or --check
# alone) can classify each artifact as in sync, drifted, missing, hand-edited
# since the last deploy, stale (differs from source with no manifest record,
# but matches an older shipped revision — see below), or unmanaged (differs
# from source with no manifest record AND no match in source history —
# e.g. installed via the old bare-cp steps and then hand-edited), instead of
# relying on an agent's habit of running an ad hoc md5 check.
#
# UNMANAGED vs STALE (om-i5f): a target with no manifest record always
# differs from the CURRENT source, but that alone doesn't mean a human
# touched it — it may simply have been installed from an older revision of
# the same file, before this script tracked hashes (every rig deployed via
# the old bare-cp steps). To tell those apart, deploy.sh walks the source
# file's git history (in the checkout containing this script) and hashes
# each historical revision: a match means the installed content is stale
# shipped content, safe to auto-upgrade like ordinary drift (STALE); no
# match means it really is unexplained local content, and --force is still
# required (UNMANAGED). This only runs when the installed content has no
# manifest record — a file the manifest DOES cover that no longer matches
# its recorded hash is unambiguously a hand-edit relative to what this tool
# itself last deployed, and skips the history walk (HAND_EDITED, as before).
# The walk requires git and a full (non-shallow-enough) history at the
# source location; when either is unavailable it logs and falls back to the
# conservative UNMANAGED classification rather than guessing.
#
# Usage:
#   deploy.sh --rig <name> [--town <path>] [--check] [--force] [--notify]
#             [--om-binary <path>] [--rubric <path>]
#   deploy.sh --all-rigs [--town <path>] [--check] [--force] [--notify]
#             [--om-binary <path>] [--rubric <path>]
#
# Options:
#   --rig <name>       rig to deploy to (required, not compatible with --all-rigs)
#   --town <path>      town root (default: $HOME/gt)
#   --check            report drift only; never write anything
#   --force            overwrite a file even if it was hand-edited since the
#                      last deploy (diverges from the recorded manifest hash)
#   --notify           after a deploy that actually changed something, mail
#                      <rig>/refinery ("HARNESS_CHANGED <commit>") listing
#                      what changed, and record notified_at on the manifest.
#                      No-op (and no mail) when nothing changed. Requires gt.
#   --om-binary <path> om binary to stamp in the manifest (default: the
#                      first `om` found on PATH)
#   --rubric <path>    rubric (.om.json) to stamp in the manifest. Default:
#                      origin/main's copy in <rig_dir>/mayor/rig (the target
#                      repo's clone), falling back — logged — to that clone's
#                      working-tree file when the ref or git isn't available
#   --all-rigs         iterate over the rigs registered in the town: the keys
#                      of .registry.rigs in <town>/mayor/town.json, falling
#                      back to the keys of .rigs in <town>/rigs.json when the
#                      town has no town.json; --rig is not required when this
#                      is used
#
# Exit codes:
#   0   in sync (--check) or deploy completed with nothing blocked
#   1   drift detected (--check), or a hand-edited/unmanaged file blocked
#       deploy, or a copy failed, or --notify was requested but failed
#   2   usage error, missing dependency (jq), a source artifact is missing,
#       or a pre-deploy guard refused (see "Guards" below)
#
# Guards — on the stamp/write path only, never under --check:
#   source_commit is what a consumer (`gt mq review`) asserts against, so it
#   has to name content that is actually on mainline. deploy.sh therefore
#   refuses to stamp (exit 2, before anything is written) when any of:
#
#     1. the resolved script dir matches */polecats/* — always, git or not.
#        A polecat worktree exists to hold unmerged work; it is never a valid
#        harness source. (2026-09-19T16:44Z: a polecat re-stamped all five
#        rigs with its own unmerged WIP commit exactly that way.)
#     2. the worktree's HEAD is not an ancestor of origin/main.
#     3. the worktree has uncommitted or untracked changes, so the bytes
#        being deployed are not the ones source_commit names.
#
#   A checkout with no origin/main ref yet (a fresh clone before its first
#   fetch, or a remote named otherwise) skips 2 and only 2: 3 reads the
#   worktree, not any ref, so uncommitted work is refused with or without a
#   remote-tracking branch. Nesting 3 under the ref check once made the one
#   state where ancestry cannot run (no origin/main) a free pass for a dirty
#   worktree (om-648).
#
#   "The worktree" is the git worktree containing this script — the one both
#   the deployed content and the stamped commit come from. It is not $town/$rig:
#   a rig root is typically not a checkout at all, and its content is output.
#
# Requires: jq. git is used to stamp the source commit when available and is
# skipped (source_commit "unknown") when absent — a source tree that is not a
# checkout still deploys, with the guards skipped and LOGGED, never silently.
# The guards fail CLOSED when git is the broken part instead: git missing from
# PATH while the source tree does look like a checkout (.git present), or a git
# subcommand that errors, is a refusal, so "could not evaluate the guard" never
# prints the same result as "guard passed".
#
# Version discipline: the manifest also stamps two artifacts this script
# does not copy anywhere — the om binary and the target repo's rubric
# (.om.json) — so a consumer (`gt mq review`) can assert both against a
# pinned baseline instead of trusting whatever happens to be installed at
# review time. Unlike the three copied artifacts, these are never blocked
# or force-overwritten: a deploy run always re-stamps them to their current
# on-disk state (that IS the "blessing" action — there is nothing to copy),
# and when neither is found this run, the previous manifest entry is
# carried forward unchanged rather than dropped.
#
# Go builds are not bit-reproducible, so `om version` is stamped at build
# time with the source commit (see the om repo's Makefile, main.version)
# rather than left as a build-id. --check treats an om binary sha256 that
# differs from the manifest as drift UNLESS the binary's version matches
# the manifest's recorded version — that's a same-source rebuild, not a
# real change, and is logged as such instead of failing the check.

set -u -o pipefail

log() { printf 'deploy: %s\n' "$*" >&2; }

usage_error() {
  log "usage error: $*"
  log "usage: deploy.sh --rig <name> [--town <path>] [--check] [--force] [--notify] [--om-binary <path>] [--rubric <path>]"
  log "       deploy.sh --all-rigs [--town <path>] [--check] [--force] [--notify] [--om-binary <path>] [--rubric <path>]"
  exit 2
}

rig=""
town="${HOME}/gt"
check_only="no"
force="no"
notify="no"
om_binary_arg=""
rubric_arg=""
all_rigs="no"

need_value() { [ $# -ge 2 ] || usage_error "$1 needs a value"; }
while [ $# -gt 0 ]; do
  case "$1" in
    --rig) need_value "$@"; rig="$2"; shift 2 ;;
    --town) need_value "$@"; town="$2"; shift 2 ;;
    --check) check_only="yes"; shift ;;
    --force) force="yes"; shift ;;
    --notify) notify="yes"; shift ;;
    --om-binary) need_value "$@"; om_binary_arg="$2"; shift 2 ;;
    --rubric) need_value "$@"; rubric_arg="$2"; shift 2 ;;
    --all-rigs) all_rigs="yes"; shift ;;
    *) usage_error "unknown argument: $1" ;;
  esac
done

# --all-rigs and --rig are mutually exclusive
if [ "$all_rigs" = "yes" ] && [ -n "$rig" ]; then
  usage_error "--rig is not compatible with --all-rigs"
fi

# When --all-rigs is not set, --rig is required
if [ "$all_rigs" != "yes" ] && [ -z "$rig" ]; then
  usage_error "--rig is required (or use --all-rigs)"
fi

command -v jq >/dev/null 2>&1 || { log "jq is required"; exit 2; }

if command -v sha256sum >/dev/null 2>&1; then
  sha256_of() { sha256sum "$1" | awk '{print $1}'; }
  sha256_of_stdin() { sha256sum | awk '{print $1}'; }
elif command -v shasum >/dev/null 2>&1; then
  sha256_of() { shasum -a 256 "$1" | awk '{print $1}'; }
  sha256_of_stdin() { shasum -a 256 | awk '{print $1}'; }
else
  log "no sha256 tool found (need sha256sum or shasum)"
  exit 2
fi

# Resolved (physical) path, not whatever form the invocation used: the guards
# below match on this string, so a symlinked or relative invocation must not be
# able to describe itself as something other than where it really is.
script_dir="$(cd -P "$(dirname "${BASH_SOURCE[0]}")" && pwd -P)"

source_commit="unknown"
if command -v git >/dev/null 2>&1; then
  source_commit="$(git -C "$script_dir" rev-parse HEAD 2>/dev/null || echo unknown)"
fi

# --- guards (stamp/write path only — --check never reaches this) ----------
# The three refusals and the skip/fail-closed rules are in the header. These
# run before anything else is probed or written, so a refused run has no
# partial effects to undo.

guard_refuse() {
  log "guard: $*"
  exit 2
}

# is_under <path> <dir> — true when <path> is <dir> or lives under it
is_under() {
  local path="$1" dir="$2"
  # Empty dir means "under nothing", so return false
  [ -z "$dir" ] && return 1
  case "$path" in
    "$dir"|"$dir"/*) return 0 ;;
  esac
  return 1
}

# physical_path <dir> — the directory's real path, symlinks resolved. git
# reports physical paths; --town may be reached through a symlink (macOS
# /var -> /private/var, a symlinked town root), and the two have to be
# comparable before anything is compared against anything.
physical_path() {
  if [ -d "$1" ]; then
    (cd -P "$1" 2>/dev/null && pwd -P) || printf '%s' "$1"
  else
    printf '%s' "$1"
  fi
}

# has_git_ancestor <dir> — does <dir> or any ancestor hold a .git entry?
# git's own discovery rule, reimplemented here because the one case that
# needs it is git itself missing from PATH.
has_git_ancestor() {
  local d="$1" parent
  while :; do
    [ -e "$d/.git" ] && return 0
    [ "$d" = "/" ] && return 1
    parent="$(dirname "$d")"
    [ "$parent" = "$d" ] && return 1
    d="$parent"
  done
}

# git_worktree_root <dir> — print the worktree root containing <dir>.
# Exit 0 with the root on stdout; 10 when <dir> is simply not in a git
# worktree (the supported "deploy from a non-checkout source tree" case); 20
# on any other git failure, with git's message on stderr. The caller refuses
# on 20: a probe that failed for an unknown reason must not be read as "no
# repo here", or a broken checkout would look exactly like a clean one.
git_worktree_root() {
  local out
  out="$(git -C "$1" rev-parse --show-toplevel 2>&1)" || {
    case "$out" in
      *"not a git repository"*) return 10 ;;
      *) printf '%s' "$out" >&2; return 20 ;;
    esac
  }
  printf '%s' "$out"
}

# check_rig_dirty <rig_dir> <guard_root> <guard_skip> — check if a rig's
# target directory has uncommitted changes. The guard_skip is the portion
# of the worktree to exclude from the dirty check (the rig dir being
# deployed into, since its output shouldn't count as dirt).
# Returns 0 if clean, 1 if dirty (or on git failure).
#
# When guard_root is non-empty (source IS a git worktree):
#   - Check the worktree for uncommitted changes (the entire worktree)
# When guard_root is empty (source is NOT a git worktree):
#   - Check the target rig directory directly for untracked content
check_rig_dirty() {
  local rig_dir="$1" guard_root="$2" guard_skip="$3"
  local guard_status guard_status_rc guard_dirty=0 guard_shown=0 guard_path

  # If guard_root is empty (not a git worktree), check the target directory directly
  if [ -z "$guard_root" ]; then
    # Target is not inside a git worktree; check for untracked files directly
    if [ -d "$rig_dir" ]; then
      # Expected deployment files/dirs (skip these - they're output, not input)
      # Also skip .git directories (git repos inside the rig may be created by tests)
      # and mayor/ (rubric config directory)
      local expected_files="scripts formula-overlays directives .git mayor"
      # Also skip .om.json (rubric config file) and .gastown-harness-manifest.json (deploy output)
      # Count non-empty directories and files (excluding manifest and expected files)
      local count=0
      while IFS= read -r -d '' item; do
        # Skip the manifest file itself (it's expected output)
        case "$item" in
          */.gastown-harness-manifest.json) continue ;;
          */.om.json) continue ;;
        esac
        # Skip .git directories and their contents (any level of nesting)
        case "$item" in
          */.git|*/.git/*) continue ;;
        esac
        # Skip expected deployment directories and their contents
        local skip=0
        for exp in $expected_files; do
          case "$item" in
            "$rig_dir/$exp"|"$rig_dir/$exp"/*) skip=1; break ;;
          esac
        done
        [ "$skip" -eq 1 ] && continue

        # Check if it's a directory with content or a file
        if [ -d "$item" ]; then
          # Only count non-empty directories
          [ -n "$(ls -A "$item" 2>/dev/null)" ] && count=$((count + 1))
        elif [ -f "$item" ]; then
          count=$((count + 1))
        fi
      done < <(find "$rig_dir" -mindepth 1 \( -type f -o -type d \) -print0 2>/dev/null)
      if [ "$count" -gt 0 ]; then
        log "guard: $rig_dir has untracked content ($count items)"
        return 1  # Dirty
      fi
    fi
    return 0  # Clean (no target directory, or empty)
  fi

  # Guard root is non-empty: source IS a git worktree.
  # Check the entire worktree for uncommitted changes.
  # The guard_skip is the portion to exclude (the rig dir, if it's inside the worktree).
  if [ -n "$guard_skip" ]; then
    # Only check files NOT under guard_skip
    guard_status="$(cd "$guard_root" && git status --porcelain --untracked-files=all 2>&1)"
    guard_status_rc=$?
    if [ "$guard_status_rc" -ne 0 ]; then
      log "guards: git status failed in $guard_root (exit $guard_status_rc)"
      return 1
    fi

    while IFS= read -r guard_line; do
      [ -n "$guard_line" ] || continue
      guard_path="${guard_line#???}"
      case "$guard_path" in
        *" -> "*) guard_path="${guard_path##* -> }" ;;
      esac
      case "$guard_path" in "$guard_skip"*) continue ;; esac
      guard_dirty=$((guard_dirty + 1))
      if [ "$guard_shown" -lt 10 ]; then
        log "  $guard_line"
        guard_shown=$((guard_shown + 1))
      fi
    done <<GUARD_STATUS
$guard_status
GUARD_STATUS
  else
    # No skip needed, check the entire worktree
    guard_status="$(git -C "$guard_root" status --porcelain --untracked-files=all 2>&1)"
    guard_status_rc=$?
    if [ "$guard_status_rc" -ne 0 ]; then
      log "guards: git status failed in $guard_root (exit $guard_status_rc)"
      return 1
    fi

    while IFS= read -r guard_line; do
      [ -n "$guard_line" ] || continue
      guard_path="${guard_line#???}"
      case "$guard_path" in
        *" -> "*) guard_path="${guard_path##* -> }" ;;
      esac
      guard_dirty=$((guard_dirty + 1))
      if [ "$guard_shown" -lt 10 ]; then
        log "  $guard_line"
        guard_shown=$((guard_shown + 1))
      fi
    done <<GUARD_STATUS
$guard_status
GUARD_STATUS
  fi

  if [ "$guard_dirty" -gt 0 ]; then
    return 1  # Dirty
  fi
  return 0  # Clean
}

# read_rig_names — resolve the town's rig list into the global `rig_names`
# (newline-separated, as jq emits it). The town config migration
# (`gt config migrate`) retired rigs.json and moved the registry to
# mayor/town.json's .registry.rigs, but a town that has not migrated still
# keeps its rigs in rigs.json, so both layouts are read. town.json wins when
# both are present. Neither file existing is the same refusal rigs.json's
# absence used to be — exit 2, with both paths named.
read_rig_names() {
  local registry_file
  if [ -f "$town/mayor/town.json" ]; then
    registry_file="$town/mayor/town.json"
    rig_names="$(jq -r '.registry.rigs | keys[]' "$registry_file" 2>/dev/null)"
  elif [ -f "$town/rigs.json" ]; then
    registry_file="$town/rigs.json"
    rig_names="$(jq -r '.rigs | keys[]' "$registry_file" 2>/dev/null)"
  else
    log "ERROR: --all-rigs requires a rig registry: neither $town/mayor/town.json nor $town/rigs.json exists"
    exit 2
  fi
  if [ -z "$rig_names" ]; then
    log "ERROR: no rigs found in $registry_file"
    exit 2
  fi
  log "rigs: read the rig list from $registry_file"
}

rig_names=""
if [ "$all_rigs" = "yes" ]; then
  read_rig_names
fi

# Phase 1: Pre-flight guard checks (before any writes)
# For --all-rigs: check all rigs; if ANY fail, refuse the whole run.
# For single-rig: check that one rig.
# For --check: skip guards entirely (read-only mode)
if [ "$check_only" = "no" ]; then
  # Guard 1: polecat worktree check (rig-independent)
  case "$script_dir" in
    */polecats/*)
      guard_refuse "refusing to deploy from a polecat worktree: resolved script dir $script_dir matches */polecats/*. A polecat worktree holds unmerged work by design and is never a valid harness source — deploy from a mainline checkout. (--check is read-only and unaffected.)"
      ;;
  esac

  # Guard 2 & 3: git-based guards (rig-independent)
  # guard_root is set when git is available and source is a checkout;
  # otherwise it remains empty and the dirty check skips the git worktree check
  guard_root=""
  if ! command -v git >/dev/null 2>&1; then
    if has_git_ancestor "$script_dir"; then
      guard_refuse "git is not on PATH, but $script_dir is inside a checkout (.git present) — cannot check that HEAD is an ancestor of origin/main, so refusing to stamp. Install git, or deploy from a source tree that is not a checkout."
    fi
    log "guards: git is not on PATH and $script_dir is not a checkout — HEAD-ancestry and uncommitted-change guards skipped"
  else
    guard_root="$(git_worktree_root "$script_dir")"
    guard_rc=$?
    case "$guard_rc" in
      10)
        log "guards: $script_dir is not a git worktree — HEAD-ancestry and uncommitted-change guards skipped"
        ;;
      20)
        guard_refuse "git failed while probing $script_dir (exit $guard_rc) — refusing to stamp an unverified source"
        ;;
      0)
        if ! git -C "$guard_root" rev-parse --verify --quiet "origin/main^{commit}" >/dev/null 2>&1; then
          log "guards: $guard_root has no origin/main — HEAD-ancestry guard skipped"
        else
          guard_head="$(git -C "$guard_root" rev-parse HEAD 2>/dev/null)"
          git -C "$guard_root" merge-base --is-ancestor HEAD origin/main
          guard_anc_rc=$?
          if [ "$guard_anc_rc" -eq 1 ]; then
            guard_refuse "refusing to stamp: $guard_root HEAD (${guard_head:-unknown}) is not an ancestor of origin/main ($(git -C "$guard_root" rev-parse --short origin/main 2>/dev/null)) — that commit is unmerged, so the stamp would name harness content mainline does not have. Deploy from a mainline checkout (fetch or merge first)."
          elif [ "$guard_anc_rc" -ne 0 ]; then
            guard_refuse "git merge-base --is-ancestor failed in $guard_root (exit $guard_anc_rc) — refusing to stamp an unverified source"
          fi
        fi
        ;;
    esac
  fi

  # Phase 1: Rig-dependent dirty checks
  if [ "$all_rigs" = "yes" ]; then
    # rig_names was resolved by read_rig_names above (town.json's
    # .registry.rigs, or rigs.json's .rigs as a fallback).

    # Pre-flight check for each rig
    for current_rig in $rig_names; do
      rig_dir="$(physical_path "$town")/$current_rig"
      # Compute guard_skip for this specific rig
      guard_skip=""
      if [ "$guard_root" != "$rig_dir" ] && is_under "$rig_dir" "$guard_root" && ! is_under "$script_dir" "$rig_dir"; then
        guard_skip="${rig_dir#"$guard_root"/}/"
      fi

      if ! check_rig_dirty "$rig_dir" "$guard_root" "$guard_skip"; then
        log "guard: $rig_dir has uncommitted or untracked changes — refusing to deploy to this rig"
        guard_refuse "one or more rigs are dirty; aborting to preserve atomicity (no partial writes)"
      fi
    done
    log "guards: all rigs passed pre-flight checks"
  else
    # Single rig mode
    rig_dir="$(physical_path "$town")/$rig"
    guard_skip=""
    if [ "$guard_root" != "$rig_dir" ] && is_under "$rig_dir" "$guard_root" && ! is_under "$script_dir" "$rig_dir"; then
      guard_skip="${rig_dir#"$guard_root"/}/"
    fi

    if ! check_rig_dirty "$rig_dir" "$guard_root" "$guard_skip"; then
      log "guard: $rig_dir has uncommitted or untracked changes"
      guard_refuse "refusing to stamp: $rig_dir has uncommitted or untracked change(s) — source_commit would not describe the bytes being deployed. Commit or stash them first."
    fi
  fi
fi

# historical_match_rev <rel_source_path> <target_hash> — walks the git
# history of <rel_source_path> in the checkout containing this script
# (script_dir), looking for a commit whose content at that path hashes to
# <target_hash>. Prints the matching commit's SHA and returns 0 on the first
# match found (most recent first, since `git log`'s default order is
# newest-first); prints nothing and returns 1 when git is unavailable,
# script_dir isn't a git worktree, or no historical revision matches. Used
# to tell "stale shipped content" (safe to auto-upgrade) apart from a
# genuine hand-edit when no manifest record exists for a target — see the
# header comment.
historical_match_rev() {
  local rel="$1" target_hash="$2" rev rev_hash show_rc
  command -v git >/dev/null 2>&1 || { log "$rel: git not found on PATH — skipping history walk, falling back to UNMANAGED"; return 1; }
  git -C "$script_dir" rev-parse --is-inside-work-tree >/dev/null 2>&1 || { log "$rel: $script_dir is not a git worktree — skipping history walk, falling back to UNMANAGED"; return 1; }
  while IFS= read -r rev; do
    [ -n "$rev" ] || continue
    # rev:./rel (not rev:rel) — the ":./" prefix resolves rel against the
    # cwd git -C set (script_dir), not the worktree root. Without it, a
    # script_dir that is itself a subdirectory of the worktree (as it is in
    # this repo, contrib/gastown/) makes every lookup fail (om-i5f).
    rev_hash="$(git -C "$script_dir" show "$rev:./$rel" 2>/dev/null | sha256_of_stdin)"
    show_rc=$? # set -o pipefail (line ~116): reflects git show, not just the trailing sha256_of_stdin
    if [ "$show_rc" -eq 0 ] && [ "$rev_hash" = "$target_hash" ]; then
      printf '%s' "$rev"
      return 0
    fi
  done < <(git -C "$script_dir" log --format=%H -- "$rel" 2>/dev/null)
  return 1
}

# om_version_of <binary> — parse "om version <semver>" down to just the
# version token. Empty on any failure (binary not runnable, unexpected
# output) rather than aborting the deploy over a stamp we can't get.
om_version_of() {
  local out
  out="$("$1" version 2>/dev/null)" || { printf ''; return 0; }
  printf '%s' "$out" | awk '{print $NF}'
}

# Resolve the om binary and rubric (.om.json) to stamp. Neither is copied
# anywhere by this script — the binary is installed separately (go install,
# homebrew, ...) and the rubric is rig content living in the target repo,
# reviewed like code — so "resolve" here means "find what's already there
# and record it", never "write it".
om_binary_path=""
if [ -n "$om_binary_arg" ]; then
  om_binary_path="$om_binary_arg"
elif command -v om >/dev/null 2>&1; then
  om_binary_path="$(command -v om)"
fi
om_binary_hash=""
om_binary_version=""
om_binary_hash_failed="no"
if [ -n "$om_binary_path" ] && [ -f "$om_binary_path" ]; then
  om_binary_hash="$(sha256_of "$om_binary_path")"
  if [ -z "$om_binary_hash" ]; then
    log "om binary: ERROR — sha256 of $om_binary_path came back empty (sha256sum/shasum failed?); leaving manifest record untouched"
    om_binary_hash_failed="yes"
  fi
  om_binary_version="$(om_version_of "$om_binary_path")"
else
  [ -z "$om_binary_arg" ] || log "om binary not found at $om_binary_arg"
  om_binary_path=""
fi

# Parallel indexed arrays (not associative — this script targets bash 3.2,
# the macOS default, which has no `declare -A`).
sources=("om-gate.sh" "formula-overlays/mol-refinery-patrol.toml" "directives/refinery.md")
targets=("scripts/om-gate.sh" "formula-overlays/mol-refinery-patrol.toml" "directives/refinery.md")

# When --all-rigs is used, iterate over the rigs read_rig_names resolved above.
# Otherwise, process the single specified rig.
if [ "$all_rigs" != "yes" ]; then
  rig_names="$rig"
fi

# Phase 2: Write loop - only runs if Phase 1 passed (or for --check)
# Overall status for --all-rigs mode (max of all rig statuses)
overall_status=0

for current_rig in $rig_names; do
  rig="$current_rig"
  rig_dir="$town/$rig"
  manifest="$rig_dir/.gastown-harness-manifest.json"
  manifest_json="{}"
  [ -f "$manifest" ] && manifest_json="$(cat "$manifest")"

  status=0
  # files_status tracks only the 3 managed files (om-gate.sh, the formula
  # overlay, the directive) — the artifacts this script actually writes.
  # om_binary_hash_failed/rubric_hash_failed below also raise $status (so
  # --check and the exit code still flag them), but content_status further
  # down must stay narrower: the om binary and rubric aren't copied by this
  # script (see the comment above their resolution), so a hash failure on
  # either must not suppress deployed_at/source_commit when the 3 files that
  # were actually deployed landed cleanly.
  files_status=0
  rubric_hash_failed="no"
  if [ "$om_binary_hash_failed" = "yes" ]; then
    status=1
  fi

  # Resolve rubric path for this rig (default: the target repo's own rubric)
  rubric_path="$rubric_arg"
  if [ -z "$rubric_path" ]; then
    # Default: the target repo's own rubric, resolved from origin/main CONTENT
    # rather than from the mayor/rig clone's working tree.
    rubric_path="$rig_dir/mayor/rig/.om.json"
    rubric_clone="$rig_dir/mayor/rig"
    if command -v git >/dev/null 2>&1 && git -C "$rubric_clone" cat-file -e "origin/main:.om.json" 2>/dev/null; then
      rubric_hash="$(git -C "$rubric_clone" show "origin/main:.om.json" | sha256_of_stdin)"
      if [ -z "$rubric_hash" ]; then
        log "rubric: ERROR — sha256 of origin/main:.om.json content came back empty (sha256sum/shasum failed?); leaving manifest record untouched"
        status=1
        rubric_hash_failed="yes"
      elif [ -f "$rubric_path" ] && [ "$(sha256_of "$rubric_path")" != "$rubric_hash" ]; then
        log "rubric: $rubric_clone working tree differs from origin/main — stamping origin/main:.om.json"
      fi
    elif [ -f "$rubric_path" ]; then
      rubric_hash="$(sha256_of "$rubric_path")"
      if [ -z "$rubric_hash" ]; then
        log "rubric: ERROR — sha256 of $rubric_path came back empty (sha256sum/shasum failed?); leaving manifest record untouched"
        status=1
        rubric_hash_failed="yes"
      else
        log "rubric: no origin/main:.om.json in $rubric_clone — stamping the working-tree copy ($rubric_path)"
      fi
    else
      rubric_path=""
      rubric_hash=""
    fi
  else
    if [ -f "$rubric_path" ]; then
      rubric_hash="$(sha256_of "$rubric_path")"
      if [ -z "$rubric_hash" ]; then
        log "rubric: ERROR — sha256 of $rubric_path came back empty (sha256sum/shasum failed?); leaving manifest record untouched"
        status=1
        rubric_hash_failed="yes"
      fi
    else
      log "rubric not found at $rubric_arg"
      rubric_path=""
      rubric_hash=""
    fi
  fi

  prior_om_binary_hash="$(printf '%s' "$manifest_json" | jq -r '.om_binary.sha256 // empty')"
  prior_om_binary_version="$(printf '%s' "$manifest_json" | jq -r '.om_binary.version // empty')"
  prior_rubric_hash="$(printf '%s' "$manifest_json" | jq -r '.rubric.sha256 // empty')"

  # om_binary_is_rebuild — true when the sha256 differs from what's stamped
  # but the version (a build-time source-commit stamp, see Makefile) is the
  # same: Go builds are not bit-reproducible, so rebuilding unchanged source
  # produces a different binary hash with no source change behind it. Only
  # trusted when both versions are non-empty and neither is a fallback stamp
  # that can't distinguish one source tree from another: "dev" (the unstamped
  # default) or "unknown" (Makefile's GIT_COMMIT when git rev-parse fails —
  # any two binaries built outside a checkout would share it).
  om_binary_is_rebuild() {
    [ -n "$om_binary_version" ] && [ "$om_binary_version" != "dev" ] \
      && [ "$om_binary_version" != "unknown" ] \
      && [ "$om_binary_version" = "$prior_om_binary_version" ]
  }

  did_force="no"
  deployed_hashes=("" "" "")
  written=("no" "no" "no")
  consumer_descriptions=("" "prose formula overlay loaded by om/refinery at prime time" "prose directive loaded by om/refinery at prime time")

  # Copy src_path to target_path via write-to-temp + same-filesystem rename
  deploy_file() {
    local src_path="$1" target_path="$2"
    local tmp_path="$target_path.tmp.$$"
    mkdir -p "$(dirname "$target_path")" || return 1
    if [ -e "$target_path" ] && [ ! -w "$target_path" ]; then
      return 1
    fi
    if cp "$src_path" "$tmp_path" && mv "$tmp_path" "$target_path"; then
      return 0
    else
      rm -f "$tmp_path"
      return 1
    fi
  }

  # Pre-flight: every source artifact must exist before any target is touched
  i=0
  while [ "$i" -lt "${#sources[@]}" ]; do
    src_path="$script_dir/${sources[$i]}"
    if [ ! -f "$src_path" ]; then
      log "FATAL: source artifact missing: $src_path"
      exit 2
    fi
    i=$((i + 1))
  done

  i=0
  while [ "$i" -lt "${#sources[@]}" ]; do
    src="${sources[$i]}"
    target_rel="${targets[$i]}"
    src_path="$script_dir/$src"
    target_path="$rig_dir/$target_rel"
    stale_rev=""

    manifest_hash="$(printf '%s' "$manifest_json" | jq -r --arg f "$target_rel" '.files[$f] // empty')"
    deployed_hashes[i]="$manifest_hash"

    src_hash="$(sha256_of "$src_path")"
    if [ -z "$src_hash" ]; then
      log "$target_rel: ERROR — sha256 of source $src_path came back empty (sha256sum/shasum failed?); leaving manifest record untouched"
      status=1
      files_status=1
      i=$((i + 1))
      continue
    fi

    if [ ! -f "$target_path" ]; then
      state="MISSING"
    else
      installed_hash="$(sha256_of "$target_path")"
      if [ -z "$installed_hash" ]; then
        log "$target_rel: ERROR — sha256 of installed file $target_path came back empty (sha256sum/shasum failed?); leaving manifest record untouched"
        status=1
        files_status=1
        i=$((i + 1))
        continue
      fi
      if [ "$installed_hash" = "$src_hash" ]; then
        state="IN_SYNC"
      elif [ -z "$manifest_hash" ]; then
        if stale_rev="$(historical_match_rev "$src" "$installed_hash")"; then
          state="STALE"
        else
          state="UNMANAGED"
        fi
      elif [ "$manifest_hash" != "$installed_hash" ]; then
        state="HAND_EDITED"
      else
        state="DRIFTED"
      fi
    fi

    if [ "$check_only" = "yes" ]; then
      if [ "$state" = "STALE" ]; then
        log "$target_rel: $state (matches historical revision ${stale_rev:0:8} — no hand edits detected, safe to auto-upgrade)"
      else
        log "$target_rel: $state"
      fi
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
          log "$target_rel: $state since last deploy — overwriting (--force); diff below is what gets discarded"
          diff -u -L "a/$target_rel" -L "b/$target_rel" "$target_path" "$src_path"
          if deploy_file "$src_path" "$target_path"; then
            deployed_hashes[i]="$src_hash"
            written[i]="yes"
            did_force="yes"
          else
            log "$target_rel: ERROR — failed to write $target_path"
            status=1
            files_status=1
          fi
        else
          if [ "$state" = "UNMANAGED" ]; then
            log "$target_rel: differs from source with no deploy record — NOT overwriting (rerun with --force if this is stale content you want replaced, or hand-merge your changes into $src and rerun to record it)"
          else
            log "$target_rel: hand-edited since last deploy — NOT overwriting (rerun with --force to replace, or merge your edits back into $src)"
          fi
          status=1
          files_status=1
        fi
        ;;
      MISSING|DRIFTED|STALE)
        if deploy_file "$src_path" "$target_path"; then
          if [ "$state" = "STALE" ]; then
            log "$target_rel: deployed (STALE, matched historical revision ${stale_rev:0:8} -> IN_SYNC)"
          else
            log "$target_rel: deployed ($state -> IN_SYNC)"
          fi
          deployed_hashes[i]="$src_hash"
          written[i]="yes"
        else
          log "$target_rel: ERROR — failed to deploy $target_path"
          status=1
          files_status=1
        fi
        ;;
    esac
    i=$((i + 1))
  done

  if [ "$check_only" = "yes" ]; then
    if [ "$om_binary_hash_failed" != "yes" ] && [ -n "$om_binary_hash$prior_om_binary_hash" ] && [ "$om_binary_hash" != "$prior_om_binary_hash" ]; then
      if om_binary_is_rebuild; then
        log "om binary: sha256 differs from last deploy but version matches ($om_binary_version) — same-source rebuild, not treated as drift"
      else
        log "om binary: CHANGED since last deploy${om_binary_path:+ ($om_binary_path)}"
        status=1
      fi
    fi
    if [ "$rubric_hash_failed" != "yes" ] && [ -n "$rubric_hash$prior_rubric_hash" ] && [ "$rubric_hash" != "$prior_rubric_hash" ]; then
      log ".om.json (rubric): CHANGED since last deploy${rubric_path:+ ($rubric_path)}"
      status=1
    fi

    if [ "$status" -eq 0 ]; then
      log "$rig: all artifacts in sync"
    else
      log "$rig: drift detected"
    fi
    [ "$status" -gt "$overall_status" ] && overall_status=$status
    continue
  fi

  [ -f "$rig_dir/scripts/om-gate.sh" ] && chmod +x "$rig_dir/scripts/om-gate.sh"

  # om-sn6: notify consumers about stale content
  i=0
  while [ "$i" -lt "${#targets[@]}" ]; do
    if [ "${written[$i]}" = "yes" ] && [ -n "${consumer_descriptions[$i]}" ]; then
      log "POST-DEPLOY: ${targets[$i]} changed — this is a ${consumer_descriptions[$i]}, and it will NOT notice the change on its own. Re-read is required before its behavior reflects this deploy (a green --check afterwards only confirms the file, not the consumer)."
    fi
    i=$((i + 1))
  done

  # om-5o2: snapshot deploy status before the notify step below can taint it.
  # $status is reused as the mail-send outcome next, but the manifest stamp
  # further down must reflect whether the deployed *content* landed, not
  # whether the follow-up notification succeeded.
  #
  # om-aag: use $files_status, not $status — $status also carries
  # om_binary_hash_failed/rubric_hash_failed, and neither the om binary nor
  # the rubric is copied by this script (they're resolved, not deployed), so
  # a hash failure on either must not suppress deployed_at/source_commit when
  # the 3 files this script actually writes are all in sync.
  content_status="$files_status"

  # --notify: tell the refinery a harness change landed
  changed_items=()
  i=0
  while [ "$i" -lt "${#targets[@]}" ]; do
    [ "${written[$i]}" = "yes" ] && changed_items+=("${targets[$i]}")
    i=$((i + 1))
  done
  if [ "$om_binary_hash_failed" != "yes" ] && [ "$om_binary_hash" != "$prior_om_binary_hash" ] && [ -n "$om_binary_hash$prior_om_binary_hash" ] && ! om_binary_is_rebuild; then
    changed_items+=("om binary")
  fi
  if [ "$rubric_hash_failed" != "yes" ] && [ "$rubric_hash" != "$prior_rubric_hash" ] && [ -n "$rubric_hash$prior_rubric_hash" ]; then
    changed_items+=(".om.json (rubric)")
  fi

  notified_at=""
  if [ "$notify" = "yes" ] && [ "${#changed_items[@]}" -gt 0 ]; then
    subject="HARNESS_CHANGED $source_commit"
    body="Changed:
$(printf '  - %s\n' "${changed_items[@]}")
re-read overlay and directive before the next cycle; restart if mid-cycle"
    if command -v gt >/dev/null 2>&1 && gt mail send "$rig/refinery" -s "$subject" -m "$body" >/dev/null 2>&1; then
      notified_at="$(date -u +%Y-%m-%dT%H:%M:%SZ)"
      log "notify: mailed $rig/refinery: $subject"
    else
      log "notify: ERROR — failed to mail $rig/refinery (gt missing, or mail send failed)"
      status=1
    fi
  fi

  # Always (re)write the manifest
  om_binary_path_out="$om_binary_path" om_binary_hash_out="$om_binary_hash" om_binary_version_out="$om_binary_version"
  if [ -z "$om_binary_hash_out" ]; then
    om_binary_path_out="$(printf '%s' "$manifest_json" | jq -r '.om_binary.path // empty')"
    om_binary_hash_out="$(printf '%s' "$manifest_json" | jq -r '.om_binary.sha256 // empty')"
    om_binary_version_out="$(printf '%s' "$manifest_json" | jq -r '.om_binary.version // empty')"
  fi
  rubric_hash_out="$rubric_hash"
  if [ -z "$rubric_hash_out" ]; then
    rubric_hash_out="$(printf '%s' "$manifest_json" | jq -r '.rubric.sha256 // empty')"
  fi

  # om-n7i: deployed_at/source_commit assert "the rig is at this commit" —
  # only true when the run actually landed everything it could (content_status
  # 0). A blocked run (HAND_EDITED/UNMANAGED left in place, or a copy failure)
  # installs zero bytes from source_commit, so re-stamping it here would
  # claim a commit the rig never received. Carry the prior manifest's
  # timestamp/commit forward instead (or omit them if it had none) — the
  # per-file hashes above are already correctly preserved either way.
  #
  # om-5o2: this must key off content_status, not $status — a --notify mail
  # failure sets $status=1 too, but doesn't mean the deployed content failed
  # to land, so it must not suppress the stamp.
  if [ "$content_status" -eq 0 ]; then
    manifest_ts="$(date -u +%Y-%m-%dT%H:%M:%SZ)"
    manifest_commit="$source_commit"
  else
    manifest_ts="$(printf '%s' "$manifest_json" | jq -r '.deployed_at // empty')"
    manifest_commit="$(printf '%s' "$manifest_json" | jq -r '.source_commit // empty')"
  fi

  tmp_manifest="$(mktemp "${TMPDIR:-/tmp}/gastown-manifest.XXXXXX")"
  if jq -n \
    --arg ts "$manifest_ts" \
    --arg commit "$manifest_commit" \
    --arg f0 "${targets[0]}" --arg h0 "${deployed_hashes[0]}" \
    --arg f1 "${targets[1]}" --arg h1 "${deployed_hashes[1]}" \
    --arg f2 "${targets[2]}" --arg h2 "${deployed_hashes[2]}" \
    --arg ob_path "$om_binary_path_out" --arg ob_sha "$om_binary_hash_out" --arg ob_ver "$om_binary_version_out" \
    --arg rb_sha "$rubric_hash_out" \
    --arg notified_at "$notified_at" \
    --arg forced "$did_force" \
    '{files: {($f0): $h0, ($f1): $h1, ($f2): $h2}}
     + (if $ts != "" then {deployed_at: $ts} else {} end)
     + (if $commit != "" then {source_commit: $commit} else {} end)
     + (if $ob_sha != "" then {om_binary: {path: $ob_path, sha256: $ob_sha, version: $ob_ver}} else {} end)
     + (if $rb_sha != "" then {rubric: {path: ".om.json", sha256: $rb_sha}} else {} end)
     + (if $notified_at != "" then {notified_at: $notified_at} else {} end)
     + (if $forced == "yes" then {forced: true} else {} end)' \
    > "$tmp_manifest" && mkdir -p "$rig_dir" && mv "$tmp_manifest" "$manifest"; then
    if [ "$content_status" -eq 0 ]; then
      log "$rig: manifest written: $manifest (source commit $source_commit)"
    else
      log "$rig: manifest updated to reflect actual on-disk state: $manifest — deploy incomplete (resolve blocked/failed files above, or rerun with --force)"
    fi
  else
    log "ERROR — failed to write manifest: $manifest"
    rm -f "$tmp_manifest"
    status=1
  fi

  [ "$status" -gt "$overall_status" ] && overall_status=$status
done

# If processing multiple rigs, return the max status; otherwise return the
# single rig's status
if [ "$all_rigs" = "yes" ]; then
  exit "$overall_status"
else
  exit "$status"
fi
