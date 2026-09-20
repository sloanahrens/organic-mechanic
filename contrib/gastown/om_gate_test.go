// om_gate_test.go exercises om-gate.sh's source-issue mirror validation
// (om-vmu). The candidate id parsed from an MR bead's free-text description
// is attacker-influenceable: the polecat under review can rewrite that
// description via `bd update` before the gate ever runs. The gate must
// therefore validate the candidate's shape and existence, and independently
// corroborate it (a tracks dependency, or the GH#2599 "MR created: <mr>"
// back-link comment written to the real source issue at MR-creation time)
// before ever writing a verdict comment to it.
//
// These tests fake bd/gt/om on PATH and drive the real om-gate.sh through
// its approve path, then inspect which bead ids actually received a
// comment — the two attack shapes from om-vmu (a well-formed foreign bead
// id, and a leading-dash id) must both result in the mirror being skipped,
// with the rejection logged and escalated rather than silent.
//
// A second group (om-v12) drives the exit-2 path instead: which of
// fail_config and fail_infra an execution error lands in. The two exit
// identically, so the observable difference is the "config error" comment
// fail_config routes — and the classification had no coverage until two
// fail-open defects had already shipped through it.
package gastown

import (
	"bytes"
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"testing"
)

const fakeBDScript = `#!/usr/bin/env bash
set -eu
state="$FAKE_BD_STATE"
add_log="$FAKE_BD_ADD_LOG"
cmd="${1:-}"; shift || true

case "$cmd" in
  show)
    json=0
    id=""
    while [ $# -gt 0 ]; do
      case "$1" in
        --json) json=1 ;;
        --) ;;
        *) id="$1" ;;
      esac
      shift
    done
    exists="$(jq -r --arg id "$id" 'has($id)' "$state")"
    if [ "$exists" != "true" ]; then
      echo "fake bd: not found: $id" >&2
      exit 1
    fi
    if [ "$json" = "1" ]; then
      jq --arg id "$id" '[{description: (.[$id].description // "")}]' "$state"
    fi
    exit 0
    ;;
  comments)
    if [ "${1:-}" = "add" ]; then
      shift
      id=""
      while [ $# -gt 0 ]; do
        case "$1" in
          --) ;;
          *) if [ -z "$id" ]; then id="$1"; fi ;;
        esac
        shift
      done
      printf '%s\n' "$id" >> "$add_log"
      exit 0
    fi
    json=0
    id=""
    while [ $# -gt 0 ]; do
      case "$1" in
        --json) json=1 ;;
        --) ;;
        *) id="$1" ;;
      esac
      shift
    done
    jq --arg id "$id" '.[$id].comments // []' "$state"
    exit 0
    ;;
  dep)
    # Always empty: these tests exercise the back-link-comment corroboration
    # path, since no gastown code currently wires a tracks dependency
    # between an MR bead and its source issue.
    echo '[]'
    exit 0
    ;;
  *)
    echo "fake bd: unhandled command: $cmd $*" >&2
    exit 1
    ;;
esac
`

// om-v3b: record_wisp/record_wisp_failure were removed from om-gate.sh
// (receipts move to `gt mq review`, Go-side). This stub fails loudly if
// anything still calls `gt plugin record-run` — the only thing those
// functions ever invoked `gt` for — so a regression is a hard test
// failure, not a silent gap.
const fakeGTScript = `#!/usr/bin/env bash
set -eu
log="${FAKE_GT_ESCALATE_LOG:-/dev/null}"
case "${1:-}" in
  escalate)
    printf '%s\n' "$*" >> "$log"
    exit 0
    ;;
  plugin)
    if [ "${2:-}" = "record-run" ]; then
      echo "fake gt: plugin record-run must not be invoked (wisp recording removed from om-gate.sh)" >&2
      exit 1
    fi
    exit 0
    ;;
  *)
    exit 0
    ;;
esac
`

// fakeOMScript writes the verdict to whatever --out path it's given (om-
// gate.sh must pass its own --out value straight through, om-v3b) and, when
// FAKE_OM_ARGS_LOG is set, records what was forwarded for --prior-findings
// and --timeout. The value is logged even when the flag was never passed
// (empty), so a test can assert omission as well as forwarding.
const fakeOMScript = `#!/usr/bin/env bash
set -eu
# Failure injection (om-v12): with FAKE_OM_FAIL_STDERR set, emit exactly that
# on stderr and exit FAKE_OM_FAIL_EXIT (default 2) instead of writing a
# verdict — enough to drive om-gate.sh's exit-2 classification arms without
# a real config problem. Set at the very top so the failure precedes any
# --out handling, matching a real om that dies before producing a verdict.
if [ -n "${FAKE_OM_FAIL_STDERR:-}" ]; then
  printf '%s\n' "$FAKE_OM_FAIL_STDERR" >&2
  exit "${FAKE_OM_FAIL_EXIT:-2}"
fi
out=""
prior=""
timeout=""
prev=""
for a in "$@"; do
  if [ "$prev" = "--out" ]; then
    out="$a"
  elif [ "$prev" = "--prior-findings" ]; then
    prior="$a"
  elif [ "$prev" = "--timeout" ]; then
    timeout="$a"
  fi
  prev="$a"
done
if [ -n "${FAKE_OM_ARGS_LOG:-}" ]; then
  printf 'prior-findings=%s\n' "$prior" >> "$FAKE_OM_ARGS_LOG"
  printf 'timeout=%s\n' "$timeout" >> "$FAKE_OM_ARGS_LOG"
fi
if [ -n "${FAKE_OM_ENV_LOG:-}" ]; then
  printf 'CMUX_CLAUDE_HOOKS_DISABLED=%s\n' "${CMUX_CLAUDE_HOOKS_DISABLED:-}" >> "$FAKE_OM_ENV_LOG"
  printf 'PATH=%s\n' "$PATH" >> "$FAKE_OM_ENV_LOG"
fi
cat > "$out" <<'EOF'
{"score": 0.9, "verdict": "approve", "summary": "ok", "findings": []}
EOF
exit 0
`

type gateHarness struct {
	t         *testing.T
	dir       string
	binDir    string
	stateFile string
	addLog    string
	escLog    string
}

func writeExecutable(t *testing.T, path, content string) {
	t.Helper()
	if err := os.WriteFile(path, []byte(content), 0o755); err != nil {
		t.Fatal(err)
	}
}

func newGateHarness(t *testing.T, state map[string]any) *gateHarness {
	t.Helper()
	dir := t.TempDir()
	binDir := filepath.Join(dir, "bin")
	if err := os.MkdirAll(binDir, 0o755); err != nil {
		t.Fatal(err)
	}

	stateFile := filepath.Join(dir, "state.json")
	data, err := json.Marshal(state)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(stateFile, data, 0o644); err != nil {
		t.Fatal(err)
	}

	writeExecutable(t, filepath.Join(binDir, "bd"), fakeBDScript)
	writeExecutable(t, filepath.Join(binDir, "gt"), fakeGTScript)
	writeExecutable(t, filepath.Join(binDir, "om"), fakeOMScript)

	return &gateHarness{
		t:         t,
		dir:       dir,
		binDir:    binDir,
		stateFile: stateFile,
		addLog:    filepath.Join(dir, "add.log"),
		escLog:    filepath.Join(dir, "escalate.log"),
	}
}

// run invokes the real om-gate.sh (not a copy — there is nothing in this
// repo that mutates it) against the fake bd/gt/om on PATH.
func (h *gateHarness) run(mrID string) (stdout, stderr string, exitCode int) {
	h.t.Helper()
	return h.runWith(mrID, nil, nil)
}

// runWith is like run but allows extra om-gate.sh args and extra env vars,
// for exercising --out/--prior-findings passthrough.
func (h *gateHarness) runWith(mrID string, extraArgs, extraEnv []string) (stdout, stderr string, exitCode int) {
	h.t.Helper()
	args := []string{
		"--base", "HEAD~1",
		"--head", "HEAD",
		"--dir", h.dir,
		"--mr", mrID,
		"--worker", "amber",
		"--rig", "testrig",
	}
	args = append(args, extraArgs...)
	cmd := exec.Command("bash", append([]string{"om-gate.sh"}, args...)...)
	env := append(os.Environ(),
		"PATH="+h.binDir+":"+os.Getenv("PATH"),
		"FAKE_BD_STATE="+h.stateFile,
		"FAKE_BD_ADD_LOG="+h.addLog,
		"FAKE_GT_ESCALATE_LOG="+h.escLog,
	)
	env = append(env, extraEnv...)
	cmd.Env = env
	var outBuf, errBuf bytes.Buffer
	cmd.Stdout = &outBuf
	cmd.Stderr = &errBuf
	err := cmd.Run()
	code := 0
	if err != nil {
		if exitErr, ok := err.(*exec.ExitError); ok {
			code = exitErr.ExitCode()
		} else {
			h.t.Fatalf("run om-gate.sh: %v\nstdout:\n%s\nstderr:\n%s", err, outBuf.String(), errBuf.String())
		}
	}
	return outBuf.String(), errBuf.String(), code
}

// runWithGuardEnv drives om-gate.sh with an explicit, deduplicated PATH (a
// synthetic cmux shim directory ahead of the fake bin dir, then the real
// PATH) so TestGateExportsCmuxGuard can assert exactly what environment
// om-gate.sh hands to `om` — a hand-built env avoids the ambiguous
// last-one-wins-or-not semantics of a PATH set twice in the same envp.
func (h *gateHarness) runWithGuardEnv(mrID, shimDir, envLog string) (stdout, stderr string, exitCode int) {
	h.t.Helper()
	args := []string{
		"--base", "HEAD~1",
		"--head", "HEAD",
		"--dir", h.dir,
		"--mr", mrID,
		"--worker", "amber",
		"--rig", "testrig",
	}
	cmd := exec.Command("bash", append([]string{"om-gate.sh"}, args...)...)
	cmd.Env = []string{
		"HOME=" + os.Getenv("HOME"),
		"PATH=" + shimDir + string(os.PathListSeparator) + h.binDir + string(os.PathListSeparator) + os.Getenv("PATH"),
		"FAKE_BD_STATE=" + h.stateFile,
		"FAKE_BD_ADD_LOG=" + h.addLog,
		"FAKE_GT_ESCALATE_LOG=" + h.escLog,
		"FAKE_OM_ENV_LOG=" + envLog,
	}
	var outBuf, errBuf bytes.Buffer
	cmd.Stdout = &outBuf
	cmd.Stderr = &errBuf
	err := cmd.Run()
	code := 0
	if err != nil {
		if exitErr, ok := err.(*exec.ExitError); ok {
			code = exitErr.ExitCode()
		} else {
			h.t.Fatalf("run om-gate.sh: %v\nstdout:\n%s\nstderr:\n%s", err, outBuf.String(), errBuf.String())
		}
	}
	return outBuf.String(), errBuf.String(), code
}

// runWithOMStderr drives om-gate.sh with a fake om that exits `exit` and
// writes exactly omStderr to its stderr, for exercising the gate's exit-2
// classification arms (config error vs infra).
func (h *gateHarness) runWithOMStderr(mrID, omStderr string, exit int) (stdout, stderr string, exitCode int) {
	h.t.Helper()
	return h.runWith(mrID, nil, []string{
		"FAKE_OM_FAIL_STDERR=" + omStderr,
		"FAKE_OM_FAIL_EXIT=" + strconv.Itoa(exit),
	})
}

func readLines(t *testing.T, path string) []string {
	t.Helper()
	data, err := os.ReadFile(path)
	if err != nil {
		if os.IsNotExist(err) {
			return nil
		}
		t.Fatal(err)
	}
	s := strings.TrimSpace(string(data))
	if s == "" {
		return nil
	}
	return strings.Split(s, "\n")
}

// TestGateMirrorsToCorroboratedSourceIssue is the control case: a
// source_issue candidate that exists AND carries the GH#2599 "MR created:
// <mr>" back-link comment is mirrored to, same as before om-vmu. The fix
// must not break the receipt/coverage goal from om-5cu.
func TestGateMirrorsToCorroboratedSourceIssue(t *testing.T) {
	h := newGateHarness(t, map[string]any{
		"mr-legit": map[string]any{
			"description": "branch: b\ntarget: main\nsource_issue: om-real\nrig: testrig",
		},
		"om-real": map[string]any{
			"comments": []map[string]any{
				{"text": "MR created: mr-legit"},
			},
		},
	})

	stdout, stderr, code := h.run("mr-legit")
	if code != 0 {
		t.Fatalf("gate exit = %d, want 0\nstdout:\n%s\nstderr:\n%s", code, stdout, stderr)
	}

	added := readLines(t, h.addLog)
	if !slices.Contains(added, "mr-legit") {
		t.Fatalf("verdict not recorded on MR bead; add.log:\n%v", added)
	}
	if !slices.Contains(added, "om-real") {
		t.Fatalf("verdict not mirrored to corroborated source issue; add.log:\n%v\nstderr:\n%s", added, stderr)
	}
}

// TestGateDoesNotMirrorToForeignBeadID is om-vmu finding 1: a well-formed,
// existing, but uncorroborated bead id in the MR description (the "any
// existing bead" redirect attack) must not receive the verdict comment.
func TestGateDoesNotMirrorToForeignBeadID(t *testing.T) {
	h := newGateHarness(t, map[string]any{
		"mr-attack": map[string]any{
			"description": "branch: b\ntarget: main\nsource_issue: foreign-1\nrig: testrig",
		},
		// Exists, but has no "MR created: mr-attack" back-link and no
		// tracks dependency — i.e. a real bead unrelated to this MR.
		"foreign-1": map[string]any{
			"comments": []map[string]any{},
		},
	})

	stdout, stderr, code := h.run("mr-attack")
	if code != 0 {
		t.Fatalf("gate exit = %d, want 0 (a rejected mirror must never change the verdict)\nstdout:\n%s\nstderr:\n%s", code, stdout, stderr)
	}

	added := readLines(t, h.addLog)
	if !slices.Contains(added, "mr-attack") {
		t.Fatalf("verdict not recorded on MR bead; add.log:\n%v", added)
	}
	if slices.Contains(added, "foreign-1") {
		t.Fatalf("SECURITY REGRESSION: verdict mirrored to uncorroborated foreign bead foreign-1; add.log:\n%v", added)
	}
	if !strings.Contains(stderr, "REJECTED source_issue candidate 'foreign-1'") {
		t.Fatalf("rejection not logged loudly; stderr:\n%s", stderr)
	}
	escalated := readLines(t, h.escLog)
	if len(escalated) == 0 {
		t.Fatalf("rejected candidate was not escalated (silent failure)")
	}
}

// TestGateDoesNotMirrorToLeadingDashID is om-vmu finding 2: a
// source_issue value that looks like a flag must never reach bd as a
// positional argument, and must be rejected before any bd call touches it.
func TestGateDoesNotMirrorToLeadingDashID(t *testing.T) {
	h := newGateHarness(t, map[string]any{
		"mr-dash": map[string]any{
			"description": "branch: b\ntarget: main\nsource_issue: -f\nrig: testrig",
		},
	})

	stdout, stderr, code := h.run("mr-dash")
	if code != 0 {
		t.Fatalf("gate exit = %d, want 0\nstdout:\n%s\nstderr:\n%s", code, stdout, stderr)
	}

	added := readLines(t, h.addLog)
	if !slices.Contains(added, "mr-dash") {
		t.Fatalf("verdict not recorded on MR bead; add.log:\n%v", added)
	}
	if slices.Contains(added, "-f") {
		t.Fatalf("SECURITY REGRESSION: leading-dash candidate reached bd comments add; add.log:\n%v", added)
	}
	if !strings.Contains(stderr, "does not match bead-id shape") {
		t.Fatalf("shape rejection not logged; stderr:\n%s", stderr)
	}
	escalated := readLines(t, h.escLog)
	if len(escalated) == 0 {
		t.Fatalf("rejected candidate was not escalated (silent failure)")
	}
}

// TestGateNoSourceIssueIsQuiet is the pre-existing benign case (a
// hand-crafted MR bead with no source_issue line at all, per the script's
// own docs): it must stay a quiet no-op, not an escalation. Only a
// candidate that is present-but-invalid is security-relevant.
func TestGateNoSourceIssueIsQuiet(t *testing.T) {
	h := newGateHarness(t, map[string]any{
		"mr-none": map[string]any{
			"description": "branch: b\ntarget: main\nrig: testrig",
		},
	})

	stdout, stderr, code := h.run("mr-none")
	if code != 0 {
		t.Fatalf("gate exit = %d, want 0\nstdout:\n%s\nstderr:\n%s", code, stdout, stderr)
	}

	added := readLines(t, h.addLog)
	if !slices.Contains(added, "mr-none") {
		t.Fatalf("verdict not recorded on MR bead; add.log:\n%v", added)
	}
	if len(added) != 1 {
		t.Fatalf("unexpected extra mirror with no source_issue present; add.log:\n%v", added)
	}
	escalated := readLines(t, h.escLog)
	if len(escalated) != 0 {
		t.Fatalf("benign missing-source_issue case must not escalate; escalate.log:\n%v", escalated)
	}
}

// om-v3b: om-gate.sh must pass its own caller-provided --out straight
// through to `om review --out`, instead of always writing to an internal
// mktemp path the caller can't reach — so `gt mq review` (T5) can read the
// raw verdict back after the gate exits.
func TestGatePassesOutFlagThroughToOM(t *testing.T) {
	h := newGateHarness(t, map[string]any{
		"mr-out": map[string]any{
			"description": "branch: b\ntarget: main\nrig: testrig",
		},
	})
	outPath := filepath.Join(h.dir, "verdict-out.json")

	stdout, stderr, code := h.runWith("mr-out", []string{"--out", outPath}, nil)
	if code != 0 {
		t.Fatalf("gate exit = %d, want 0\nstdout:\n%s\nstderr:\n%s", code, stdout, stderr)
	}

	data, err := os.ReadFile(outPath)
	if err != nil {
		t.Fatalf("--out file was not written by om-gate.sh: %v", err)
	}
	var v struct {
		Verdict string `json:"verdict"`
	}
	if err := json.Unmarshal(data, &v); err != nil {
		t.Fatalf("--out file is not valid JSON: %v\n%s", err, data)
	}
	if v.Verdict != "approve" {
		t.Fatalf("verdict in --out file = %q, want approve", v.Verdict)
	}
}

// A caller-supplied --out file is the caller's to keep — om-gate.sh must
// not delete it on exit the way it cleans up its own internal mktemp
// verdict file.
func TestGateOutFlagFileSurvivesExit(t *testing.T) {
	h := newGateHarness(t, map[string]any{
		"mr-out": map[string]any{
			"description": "branch: b\ntarget: main\nrig: testrig",
		},
	})
	outPath := filepath.Join(h.dir, "verdict-out.json")

	_, stderr, code := h.runWith("mr-out", []string{"--out", outPath}, nil)
	if code != 0 {
		t.Fatalf("gate exit = %d, want 0\nstderr:\n%s", code, stderr)
	}
	if _, err := os.Stat(outPath); err != nil {
		t.Fatalf("--out file did not survive gate exit: %v", err)
	}
}

// om-v3b: --prior-findings must be forwarded to `om review` unchanged, so
// the reviewer can classify resolved/unresolved/regressed findings from a
// prior attempt.
func TestGatePassesPriorFindingsFlagThroughToOM(t *testing.T) {
	h := newGateHarness(t, map[string]any{
		"mr-prior": map[string]any{
			"description": "branch: b\ntarget: main\nrig: testrig",
		},
	})
	priorPath := filepath.Join(h.dir, "prior-findings.json")
	if err := os.WriteFile(priorPath, []byte(`[]`), 0o644); err != nil {
		t.Fatal(err)
	}
	argsLog := filepath.Join(h.dir, "fake-om-args.log")

	stdout, stderr, code := h.runWith(
		"mr-prior",
		[]string{"--prior-findings", priorPath},
		[]string{"FAKE_OM_ARGS_LOG=" + argsLog},
	)
	if code != 0 {
		t.Fatalf("gate exit = %d, want 0\nstdout:\n%s\nstderr:\n%s", code, stdout, stderr)
	}

	data, err := os.ReadFile(argsLog)
	if err != nil {
		t.Fatalf("fake om was not invoked, or didn't log its args: %v", err)
	}
	if !strings.Contains(string(data), "prior-findings="+priorPath) {
		t.Fatalf("--prior-findings not forwarded to om review; fake-om saw:\n%s", data)
	}
}

// fakeOMArgValue returns the value the fake om logged for a pass-through
// flag of om-gate.sh's. An empty result means om-gate.sh never forwarded
// that flag at all (or forwarded it with an empty value, which om-gate.sh
// cannot produce: every value is preceded by an explicit need_value check).
func fakeOMArgValue(t *testing.T, logPath, key string) string {
	t.Helper()
	data, err := os.ReadFile(logPath)
	if err != nil {
		t.Fatalf("fake om was not invoked, or didn't log its args: %v", err)
	}
	prefix := key + "="
	for _, line := range strings.Split(string(data), "\n") {
		if strings.HasPrefix(line, prefix) {
			return strings.TrimPrefix(line, prefix)
		}
	}
	t.Fatalf("fake om logged no %q line; log:\n%s", key, data)
	return ""
}

// om-zv8: om-gate.sh must forward a caller-supplied --timeout through to
// `om review --timeout` unchanged, so `gt mq review --timeout N` can raise
// the bound for a review whose diff alone exceeds the rig's default (the
// evidence: MR gt-wisp-dm5v took 622s against a 300s bound). Without this
// the flag dies on the gate's strict case block as an unknown argument,
// which exits 2 and fails the merge closed.
func TestGatePassesTimeoutFlagThroughToOM(t *testing.T) {
	h := newGateHarness(t, map[string]any{
		"mr-timeout": map[string]any{
			"description": "branch: b\ntarget: main\nrig: testrig",
		},
	})
	argsLog := filepath.Join(h.dir, "fake-om-args.log")

	stdout, stderr, code := h.runWith(
		"mr-timeout",
		[]string{"--timeout", "900"},
		[]string{"FAKE_OM_ARGS_LOG=" + argsLog},
	)
	if code != 0 {
		t.Fatalf("gate exit = %d, want 0\nstdout:\n%s\nstderr:\n%s", code, stdout, stderr)
	}

	if got := fakeOMArgValue(t, argsLog, "timeout"); got != "900" {
		t.Fatalf("om review saw timeout=%q, want %q", got, "900")
	}
}

// The other half of om-zv8, and the one that protects the default path:
// with no --timeout given, om review must see no --timeout at all. gt only
// appends the flag when the user sets it, but the gate is the thing that
// decides what om actually receives — if it started synthesizing a default
// here, every review would silently stop honoring the rig's .om.json
// backend timeout.
func TestGateOmitsTimeoutFlagWhenNotGiven(t *testing.T) {
	h := newGateHarness(t, map[string]any{
		"mr-no-timeout": map[string]any{
			"description": "branch: b\ntarget: main\nrig: testrig",
		},
	})
	argsLog := filepath.Join(h.dir, "fake-om-args.log")

	stdout, stderr, code := h.runWith(
		"mr-no-timeout",
		nil,
		[]string{"FAKE_OM_ARGS_LOG=" + argsLog},
	)
	if code != 0 {
		t.Fatalf("gate exit = %d, want 0\nstdout:\n%s\nstderr:\n%s", code, stdout, stderr)
	}

	if got := fakeOMArgValue(t, argsLog, "timeout"); got != "" {
		t.Fatalf("om review saw timeout=%q with no --timeout given, want it omitted", got)
	}
}

// A --timeout with no value is a misinvocation, not a verdict: it must be
// rejected at parse time (exit 2) rather than reaching om, where a
// swallowed following flag could turn a review into something else.
func TestGateTimeoutWithoutValueIsUsageError(t *testing.T) {
	h := newGateHarness(t, map[string]any{
		"mr-bad-timeout": map[string]any{
			"description": "branch: b\ntarget: main\nrig: testrig",
		},
	})
	argsLog := filepath.Join(h.dir, "fake-om-args.log")

	stdout, stderr, code := h.runWith(
		"mr-bad-timeout",
		[]string{"--timeout"},
		[]string{"FAKE_OM_ARGS_LOG=" + argsLog},
	)
	if code != 2 {
		t.Fatalf("gate exit = %d, want 2 (usage error)\nstdout:\n%s\nstderr:\n%s", code, stdout, stderr)
	}
	if !strings.Contains(stderr, "usage error") {
		t.Fatalf("stderr does not name a usage error:\n%s", stderr)
	}
	if _, err := os.Stat(argsLog); err == nil {
		t.Fatalf("om review was invoked despite the usage error; log:\n%s", argsLog)
	}
}

// TestGateExportsCmuxGuard: om-gate.sh must export CMUX_CLAUDE_HOOKS_DISABLED=1
// and strip any cmux shim directory from PATH before invoking `om`, so a
// deployed gate-script copy stays safe against the cmux claude shim's
// synchronous PermissionRequest hook even when running an om binary built
// before the Go-side fix (internal/backend's own guard) landed (om-xij).
func TestGateExportsCmuxGuard(t *testing.T) {
	h := newGateHarness(t, map[string]any{
		"mr-guard": map[string]any{
			"description": "branch: b\ntarget: main\nrig: testrig",
		},
	})
	shimDir := filepath.Join(h.dir, "cmux-cli-shims", "bin")
	if err := os.MkdirAll(shimDir, 0o755); err != nil {
		t.Fatal(err)
	}
	envLog := filepath.Join(h.dir, "fake-om-env.log")

	stdout, stderr, code := h.runWithGuardEnv("mr-guard", shimDir, envLog)
	if code != 0 {
		t.Fatalf("gate exit = %d, want 0\nstdout:\n%s\nstderr:\n%s", code, stdout, stderr)
	}

	data, err := os.ReadFile(envLog)
	if err != nil {
		t.Fatalf("fake om was not invoked, or didn't log its env: %v", err)
	}
	env := string(data)
	if !strings.Contains(env, "CMUX_CLAUDE_HOOKS_DISABLED=1") {
		t.Fatalf("om was not run with CMUX_CLAUDE_HOOKS_DISABLED=1; fake-om saw:\n%s", env)
	}
	if strings.Contains(env, shimDir) {
		t.Fatalf("cmux shim directory %q was not stripped from om's PATH; fake-om saw:\n%s", shimDir, env)
	}
}

// TestGateRoutesConfigErrorToFailConfig is the regression test the
// om-wisp-6fj rejection demanded: the exit-2 config-error arm was the one
// classification in om-gate.sh with no coverage at all, and two fail-open
// defects shipped through it behind a green suite — first a matcher
// anchored so tightly it could not match its own producer, then the
// loosening that replaced it, which was a substring match wide enough to
// catch the phrase embedded inside a backend's error message.
//
// A misroute is not cosmetic. fail_infra and fail_config both exit 2, so
// the exit code cannot distinguish them; what differs is that only
// fail_config routes the dedicated "config error" comment onto the MR
// bead. That routing is the whole point of the split (om-cix): a
// deterministic, file-sourced failure must never read like a transient
// infra flake in the durable record.
func TestGateRoutesConfigErrorToFailConfig(t *testing.T) {
	h := newGateHarness(t, map[string]any{
		"mr-cfg": map[string]any{"description": "", "comments": []map[string]any{}},
	})

	// The literal shape internal/cli/cli.go failConfig writes, space after
	// the colon included: fmt.Fprintln(stderr, "om: config error:", err).
	_, stderr, code := h.runWithOMStderr("mr-cfg",
		`om: config error: config: parse .om.json: json: unknown field "treshold"`, 2)

	if code != 2 {
		t.Fatalf("gate exit = %d, want 2 (fail closed either way)\nstderr:\n%s", code, stderr)
	}
	if !strings.Contains(stderr, "om-gate: config error:") {
		t.Errorf("stderr should carry fail_config's log line, got:\n%s", stderr)
	}
	if !strings.Contains(stderr, "config errors always fail closed") {
		t.Errorf("stderr should confirm the config-error arm ran, got:\n%s", stderr)
	}
	if strings.Contains(stderr, "om-gate: execution error:") {
		t.Errorf("config error was routed to fail_infra instead; stderr:\n%s", stderr)
	}
	if added := readLines(t, h.addLog); !slices.Contains(added, "mr-cfg") {
		t.Errorf("config-error comment was not routed to the MR bead; add.log:\n%v\nstderr:\n%s", added, stderr)
	}
}

// TestGateKeepsInfraErrorsOffTheConfigPath is the negative control for the
// test above. Both arms exit 2, so the exit code alone cannot tell them
// apart; the discriminators asserted here are fail_config's own log line
// and the comment it routes, neither of which an infra failure may emit.
func TestGateKeepsInfraErrorsOffTheConfigPath(t *testing.T) {
	cases := map[string]string{
		// An ordinary transient failure: a backend that exited non-zero.
		"backend flake": "om: execution error: backend exited 1: connection reset by peer",
		// The misclassification the om-j23 loosening admitted. A backend
		// error can EMBED the config-error phrase — a backend reviewing a
		// diff of om's own gate tests prints it verbatim — so the label is
		// only a contract at the START of stderr. Anchoring the matcher is
		// what keeps this routed to fail_infra.
		"backend error quoting the phrase": `om: execution error: backend exited 1: om: config error: config: parse .om.json: json: unknown field "treshold"`,
		// A leading byte ahead of the label is not a config error either:
		// om's failConfig is the first and only writer on that path.
		"label not at the start of stderr": `warning: backend slow
om: config error: config: parse .om.json: json: unknown field "treshold"`,
	}
	for name, omStderr := range cases {
		t.Run(name, func(t *testing.T) {
			h := newGateHarness(t, map[string]any{
				"mr-infra": map[string]any{"description": "", "comments": []map[string]any{}},
			})

			_, stderr, code := h.runWithOMStderr("mr-infra", omStderr, 2)

			if code != 2 {
				t.Fatalf("gate exit = %d, want 2 (fail closed)\nstderr:\n%s", code, stderr)
			}
			if !strings.Contains(stderr, "om-gate: execution error:") {
				t.Errorf("stderr should carry fail_infra's log line, got:\n%s", stderr)
			}
			if strings.Contains(stderr, "om-gate: config error:") {
				t.Errorf("non-config error was mislabeled a config error; stderr:\n%s", stderr)
			}
			if added := readLines(t, h.addLog); len(added) != 0 {
				t.Errorf("a non-config error must not route a config-error comment; add.log:\n%v", added)
			}
		})
	}
}

// om-v3b: record_wisp/record_wisp_failure are removed — receipt recording
// moves to `gt mq review` in Go. This is the explicit regression test named
// in the task's acceptance criteria; the shared fakeGTScript used by every
// other test in this file enforces the same thing implicitly.
func TestGateNeverInvokesPluginRecordRun(t *testing.T) {
	h := newGateHarness(t, map[string]any{
		"mr-none": map[string]any{
			"description": "branch: b\ntarget: main\nrig: testrig",
		},
	})
	stdout, stderr, code := h.run("mr-none")
	if code != 0 {
		t.Fatalf("gate exit = %d, want 0 (a fake gt that fails on plugin record-run must never fire)\nstdout:\n%s\nstderr:\n%s", code, stdout, stderr)
	}
}
