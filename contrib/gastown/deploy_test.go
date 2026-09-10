// Package gastown tests deploy.sh — the om harness install/update/check
// script in this directory — against the five-state classification
// (MISSING/IN_SYNC/DRIFTED/HAND_EDITED/UNMANAGED) and exit-code contract
// documented in its own header (om-24o #4). Each test shells out to a
// throwaway copy of deploy.sh plus the shipped artifacts under a temp
// "source" tree, deployed into a temp --town root, so mutating "source" or
// "installed" content never touches the real repo or a real rig.
package gastown

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

const (
	relOMGate    = "scripts/om-gate.sh"
	relOverlay   = "formula-overlays/mol-refinery-patrol.toml"
	relDirective = "directives/refinery.md"
)

func sha256File(t *testing.T, path string) string {
	t.Helper()
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("read %s: %v", path, err)
	}
	sum := sha256.Sum256(data)
	return hex.EncodeToString(sum[:])
}

func copyFile(t *testing.T, src, dst string) {
	t.Helper()
	data, err := os.ReadFile(src)
	if err != nil {
		t.Fatalf("read %s: %v", src, err)
	}
	if err := os.MkdirAll(filepath.Dir(dst), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(dst, data, 0o644); err != nil {
		t.Fatal(err)
	}
}

func appendLine(t *testing.T, path, line string) {
	t.Helper()
	f, err := os.OpenFile(path, os.O_APPEND|os.O_WRONLY, 0o644)
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	if _, err := f.WriteString(line + "\n"); err != nil {
		t.Fatal(err)
	}
}

// harness is an isolated copy of deploy.sh plus the three shipped
// artifacts (source), and a temp --town root to deploy into (target).
type harness struct {
	t       *testing.T
	srcRoot string
	town    string
	rig     string
}

func newHarness(t *testing.T) *harness {
	t.Helper()
	srcRoot := t.TempDir()
	for _, rel := range []string{"deploy.sh", "om-gate.sh", relOverlay, relDirective} {
		copyFile(t, rel, filepath.Join(srcRoot, rel))
	}
	return &harness{t: t, srcRoot: srcRoot, town: t.TempDir(), rig: "testrig"}
}

// run invokes the copied deploy.sh via bash (not the exec bit directly —
// some CI runners mount temp dirs noexec) against the harness's town/rig.
func (h *harness) run(args ...string) (output string, exitCode int) {
	h.t.Helper()
	return h.runEnv(nil, args...)
}

// runEnv is like run but appends extraEnv on top of the test process's own
// environment — used to point deploy.sh at a fake `gt` for --notify tests
// without ever risking a real mail send.
func (h *harness) runEnv(extraEnv []string, args ...string) (output string, exitCode int) {
	h.t.Helper()
	full := append([]string{filepath.Join(h.srcRoot, "deploy.sh"), "--rig", h.rig, "--town", h.town}, args...)
	cmd := exec.Command("bash", full...)
	cmd.Env = append(os.Environ(), extraEnv...)
	out, err := cmd.CombinedOutput()
	if err != nil {
		exitErr, ok := err.(*exec.ExitError)
		if !ok {
			h.t.Fatalf("run deploy.sh %v: %v\n%s", args, err, out)
		}
		return string(out), exitErr.ExitCode()
	}
	return string(out), 0
}

// writeFakeOMBinary writes an executable at srcRoot/fake-om that answers
// `<path> version` the way the real om binary does ("om version <semver>"),
// so deploy.sh can stamp a version without needing a real om install.
func (h *harness) writeFakeOMBinary(version string) string {
	h.t.Helper()
	path := filepath.Join(h.srcRoot, "fake-om")
	content := "#!/usr/bin/env bash\nif [ \"${1:-}\" = version ]; then echo \"om version " + version + "\"; fi\n"
	writeExecutable(h.t, path, content)
	return path
}

func (h *harness) target(rel string) string { return filepath.Join(h.town, h.rig, rel) }
func (h *harness) source(rel string) string { return filepath.Join(h.srcRoot, rel) }
func (h *harness) manifest() string {
	return filepath.Join(h.town, h.rig, ".gastown-harness-manifest.json")
}

func readManifestHash(t *testing.T, manifestPath, rel string) string {
	t.Helper()
	data, err := os.ReadFile(manifestPath)
	if err != nil {
		t.Fatal(err)
	}
	var m struct {
		Files map[string]string `json:"files"`
	}
	if err := json.Unmarshal(data, &m); err != nil {
		t.Fatalf("parse manifest: %v", err)
	}
	return m.Files[rel]
}

func TestDeployFreshInstall(t *testing.T) {
	h := newHarness(t)
	out, code := h.run()
	if code != 0 {
		t.Fatalf("fresh install: exit %d, want 0\n%s", code, out)
	}
	if got, want := sha256File(t, h.target(relOMGate)), sha256File(t, h.source("om-gate.sh")); got != want {
		t.Fatalf("target hash = %s, want %s", got, want)
	}
}

func TestDeployNoOpIsInSync(t *testing.T) {
	h := newHarness(t)
	h.run()
	out, code := h.run()
	if code != 0 {
		t.Fatalf("no-op run: exit %d, want 0\n%s", code, out)
	}
}

func TestDeployDriftedSourceAutoRepairs(t *testing.T) {
	h := newHarness(t)
	h.run()
	appendLine(t, h.source("om-gate.sh"), "# upstream change")
	out, code := h.run()
	if code != 0 {
		t.Fatalf("drifted repair: exit %d, want 0\n%s", code, out)
	}
	if got, want := sha256File(t, h.target(relOMGate)), sha256File(t, h.source("om-gate.sh")); got != want {
		t.Fatalf("target not updated: got %s want %s", got, want)
	}
}

// The hand-edit protection must survive across consecutive blocked runs,
// not just the first one — a manifest write that records the blocked
// file's own (hand-edited) hash would make the second run reclassify it
// as DRIFTED and silently overwrite it (om-24o gate finding, deploy.sh:165).
func TestDeployHandEditedBlockedWithoutForce(t *testing.T) {
	h := newHarness(t)
	h.run()
	appendLine(t, h.target(relOMGate), "# local hand edit")
	before := sha256File(t, h.target(relOMGate))
	for attempt := 1; attempt <= 2; attempt++ {
		out, code := h.run()
		if code != 1 {
			t.Fatalf("hand-edited run %d: exit %d, want 1\n%s", attempt, code, out)
		}
		if got := sha256File(t, h.target(relOMGate)); got != before {
			t.Fatalf("hand-edited target was modified on run %d: got %s want %s", attempt, got, before)
		}
	}
}

func TestDeployForceReplacesHandEdit(t *testing.T) {
	h := newHarness(t)
	h.run()
	appendLine(t, h.target(relOMGate), "# local hand edit")
	out, code := h.run("--force")
	if code != 0 {
		t.Fatalf("--force run: exit %d, want 0\n%s", code, out)
	}
	if got, want := sha256File(t, h.target(relOMGate)), sha256File(t, h.source("om-gate.sh")); got != want {
		t.Fatalf("--force did not replace: got %s want %s", got, want)
	}
}

// om-24o #1: with no manifest present — every rig installed via the old
// bare-cp steps — a target that merely differs from source must be
// classified UNMANAGED and blocked pending --force, not silently
// overwritten as if the difference were harmless drift.
// UNMANAGED protection must also survive across consecutive blocked runs:
// a manifest write must not fabricate an entry for a file it never
// deployed, or the second run would see installed_hash == manifest_hash
// and reclassify DRIFTED instead of UNMANAGED, silently overwriting it.
func TestDeployNoManifestDiffIsBlockedNotClobbered(t *testing.T) {
	h := newHarness(t)
	h.run()
	if err := os.Remove(h.manifest()); err != nil {
		t.Fatal(err)
	}
	appendLine(t, h.target(relOMGate), "# hand-merged content, no manifest yet")
	before := sha256File(t, h.target(relOMGate))
	for attempt := 1; attempt <= 2; attempt++ {
		out, code := h.run()
		if code != 1 {
			t.Fatalf("no-manifest diff run %d: exit %d, want 1\n%s", attempt, code, out)
		}
		if got := sha256File(t, h.target(relOMGate)); got != before {
			t.Fatalf("no-manifest diff was clobbered on run %d: got %s want %s", attempt, got, before)
		}
		if _, err := os.Stat(h.manifest()); err != nil {
			t.Fatalf("manifest not (re)written after blocked run %d: %v", attempt, err)
		}
		if got := readManifestHash(t, h.manifest(), relOMGate); got != "" {
			t.Fatalf("blocked unmanaged file got a manifest entry on run %d: %q", attempt, got)
		}
	}
}

func TestDeployCheckOnCleanTreeExitsZero(t *testing.T) {
	h := newHarness(t)
	h.run()
	out, code := h.run("--check")
	if code != 0 {
		t.Fatalf("--check on clean tree: exit %d, want 0\n%s", code, out)
	}
}

// --check is documented ("report drift only; never write anything") as
// always safe to run, including against a rig that has never been
// deployed to at all.
func TestDeployCheckNeverWrites(t *testing.T) {
	h := newHarness(t)
	out, code := h.run("--check")
	if code != 1 { // nothing installed yet: every artifact reports MISSING
		t.Fatalf("--check on empty rig: exit %d, want 1\n%s", code, out)
	}
	if _, err := os.Stat(h.manifest()); !os.IsNotExist(err) {
		t.Fatalf("--check created a manifest: err=%v", err)
	}
	if _, err := os.Stat(h.target(relOMGate)); !os.IsNotExist(err) {
		t.Fatalf("--check wrote a target file: err=%v", err)
	}
}

// A blocked hand-edit must still read as HAND_EDITED (not DRIFTED) under
// --check afterward — the same manifest-poisoning failure mode as
// TestDeployHandEditedBlockedWithoutForce, observed through --check
// instead of a plain run.
func TestDeployCheckPreservesHandEditedClassification(t *testing.T) {
	h := newHarness(t)
	h.run()
	appendLine(t, h.target(relOMGate), "# local hand edit")
	h.run() // blocked; must not poison the manifest

	out, code := h.run("--check")
	if code != 1 {
		t.Fatalf("--check after blocked run: exit %d, want 1\n%s", code, out)
	}
	if !strings.Contains(out, relOMGate+": HAND_EDITED") {
		t.Fatalf("hand-edited file misclassified after blocked run:\n%s", out)
	}
}

// om-24o #2: a blocked file must not poison the manifest for the other,
// untouched-or-freshly-deployed files — the manifest must always reflect
// what's actually on disk, not just what happened on a fully successful
// run, or the next run misclassifies a clean file as HAND_EDITED.
func TestDeployBlockedFileDoesNotPoisonOthers(t *testing.T) {
	h := newHarness(t)
	h.run("--force") // clean slate: correct manifest for all three files

	appendLine(t, h.source(relOverlay), "# upstream overlay update")
	appendLine(t, h.target(relOMGate), "# local hand edit blocks this file")

	out, code := h.run()
	if code != 1 {
		t.Fatalf("mixed blocked+drifted run: exit %d, want 1\n%s", code, out)
	}

	overlayDisk := sha256File(t, h.target(relOverlay))
	overlaySrc := sha256File(t, h.source(relOverlay))
	if overlayDisk != overlaySrc {
		t.Fatalf("drifted overlay should still auto-update despite blocked sibling: disk=%s src=%s", overlayDisk, overlaySrc)
	}

	manifestHash := readManifestHash(t, h.manifest(), relOverlay)
	if manifestHash != overlayDisk {
		t.Fatalf("manifest not updated for the freshly-deployed file (blocked sibling poisoned it): manifest=%s disk=%s", manifestHash, overlayDisk)
	}

	out, code = h.run("--check")
	if code != 1 { // om-gate.sh is still hand-edited, so overall check still reports drift
		t.Fatalf("--check after mixed run: exit %d, want 1\n%s", code, out)
	}
	if !strings.Contains(out, relOverlay+": IN_SYNC") {
		t.Fatalf("overlay misclassified after blocked sibling run:\n%s", out)
	}
}

// om-24o #3: a failed copy (permission denied, read-only target, etc.) must
// be surfaced as a failure, not silently reported as a successful deploy
// with a manifest asserting a deployment that never happened.
func TestDeployCopyFailureIsSurfaced(t *testing.T) {
	if os.Geteuid() == 0 {
		t.Skip("running as root bypasses the permission check this test relies on")
	}
	h := newHarness(t)
	h.run() // establish a clean deployed state

	appendLine(t, h.source("om-gate.sh"), "# upstream change to trigger a copy attempt")
	target := h.target(relOMGate)
	before := sha256File(t, target)
	if err := os.Chmod(target, 0o444); err != nil {
		t.Fatal(err)
	}
	defer os.Chmod(target, 0o644)

	out, code := h.run()
	if code != 1 {
		t.Fatalf("copy failure: exit %d, want 1\n%s", code, out)
	}
	if !strings.Contains(out, "ERROR") {
		t.Fatalf("copy failure not logged as an error:\n%s", out)
	}
	if got := sha256File(t, target); got != before {
		t.Fatalf("target changed despite copy failure: got %s want %s", got, before)
	}
}

// om-1r1: a copy that fails partway (simulated here by making the target's
// directory unwritable, so the temp-file write can't even be created) must
// leave the existing target byte-for-byte untouched and must not leave a
// stray temp file behind. The write-to-temp-then-rename pattern only ever
// mutates target_path via the atomic rename, so a write that never reaches
// that step cannot desynchronize on-disk content from the manifest — the
// wedge this bead exists to close.
func TestDeployAtomicWriteLeavesTargetIntactOnDirFailure(t *testing.T) {
	if os.Geteuid() == 0 {
		t.Skip("running as root bypasses the permission check this test relies on")
	}
	h := newHarness(t)
	h.run() // establish a clean deployed state

	appendLine(t, h.source("om-gate.sh"), "# upstream change to trigger a copy attempt")
	target := h.target(relOMGate)
	before := sha256File(t, target)
	targetDir := filepath.Dir(target)
	if err := os.Chmod(targetDir, 0o555); err != nil {
		t.Fatal(err)
	}
	defer os.Chmod(targetDir, 0o755)

	out, code := h.run()
	if code != 1 {
		t.Fatalf("copy failure: exit %d, want 1\n%s", code, out)
	}
	if !strings.Contains(out, "ERROR") {
		t.Fatalf("copy failure not logged as an error:\n%s", out)
	}
	if got := sha256File(t, target); got != before {
		t.Fatalf("target changed despite copy failure: got %s want %s", got, before)
	}

	entries, err := os.ReadDir(targetDir)
	if err != nil {
		t.Fatal(err)
	}
	for _, e := range entries {
		if strings.Contains(e.Name(), ".tmp.") {
			t.Fatalf("leftover temp file after failed write: %s", e.Name())
		}
	}
}

func TestDeployMissingSourceArtifactFails(t *testing.T) {
	h := newHarness(t)
	if err := os.Remove(h.source("om-gate.sh")); err != nil {
		t.Fatal(err)
	}
	out, code := h.run()
	if code != 2 {
		t.Fatalf("missing source artifact: exit %d, want 2\n%s", code, out)
	}
}

// The source-existence check must run as a pre-flight pass, before any
// target is written — otherwise a missing source later in the list lets
// exit 2 fire mid-loop, after earlier targets are already deployed but the
// manifest write (which happens once, after the loop) never runs. That
// leaves those already-deployed targets with a stale-or-absent manifest
// entry, misclassified HAND_EDITED the next time their source changes
// (om-24o gate finding, deploy.sh:109). Removing the *last* source, not the
// first, is what exercises this: with a mid-loop check, om-gate.sh and the
// overlay would already be on disk by the time the missing directive is
// hit.
func TestDeployMissingSourceArtifactWritesNothing(t *testing.T) {
	h := newHarness(t)
	if err := os.Remove(h.source(relDirective)); err != nil {
		t.Fatal(err)
	}
	out, code := h.run()
	if code != 2 {
		t.Fatalf("missing source artifact: exit %d, want 2\n%s", code, out)
	}
	if _, err := os.Stat(h.target(relOMGate)); !os.IsNotExist(err) {
		t.Fatalf("om-gate.sh was written despite a later missing source: err=%v", err)
	}
	if _, err := os.Stat(h.target(relOverlay)); !os.IsNotExist(err) {
		t.Fatalf("overlay was written despite a later missing source: err=%v", err)
	}
	if _, err := os.Stat(h.manifest()); !os.IsNotExist(err) {
		t.Fatalf("manifest was written despite a fatal missing-source error: err=%v", err)
	}
}

// om-v3b: the manifest gains a version stamp for the two artifacts deploy.sh
// does not copy — the om binary and the target repo's rubric (.om.json) —
// so `gt mq review` can assert both against a pinned baseline instead of
// trusting whatever happens to be installed at review time.
func readManifestField(t *testing.T, manifestPath string) struct {
	OMBinary struct {
		Path    string `json:"path"`
		SHA256  string `json:"sha256"`
		Version string `json:"version"`
	} `json:"om_binary"`
	Rubric struct {
		Path   string `json:"path"`
		SHA256 string `json:"sha256"`
	} `json:"rubric"`
	NotifiedAt string `json:"notified_at"`
	Forced     bool   `json:"forced"`
} {
	t.Helper()
	data, err := os.ReadFile(manifestPath)
	if err != nil {
		t.Fatal(err)
	}
	var m struct {
		OMBinary struct {
			Path    string `json:"path"`
			SHA256  string `json:"sha256"`
			Version string `json:"version"`
		} `json:"om_binary"`
		Rubric struct {
			Path   string `json:"path"`
			SHA256 string `json:"sha256"`
		} `json:"rubric"`
		NotifiedAt string `json:"notified_at"`
		Forced     bool   `json:"forced"`
	}
	if err := json.Unmarshal(data, &m); err != nil {
		t.Fatalf("parse manifest: %v", err)
	}
	return m
}

func TestDeployManifestGainsOMBinaryAndRubricStamps(t *testing.T) {
	h := newHarness(t)
	binPath := h.writeFakeOMBinary("1.4.0")
	rubricPath := filepath.Join(h.town, "fixtures", ".om.json")
	if err := os.MkdirAll(filepath.Dir(rubricPath), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(rubricPath, []byte(`{"rubric":[]}`), 0o644); err != nil {
		t.Fatal(err)
	}

	out, code := h.run("--om-binary", binPath, "--rubric", rubricPath)
	if code != 0 {
		t.Fatalf("deploy: exit %d, want 0\n%s", code, out)
	}

	m := readManifestField(t, h.manifest())
	if want := sha256File(t, binPath); m.OMBinary.SHA256 != want {
		t.Fatalf("om_binary.sha256 = %s, want %s", m.OMBinary.SHA256, want)
	}
	if m.OMBinary.Version != "1.4.0" {
		t.Fatalf("om_binary.version = %q, want 1.4.0", m.OMBinary.Version)
	}
	if m.OMBinary.Path != binPath {
		t.Fatalf("om_binary.path = %q, want %q", m.OMBinary.Path, binPath)
	}
	if want := sha256File(t, rubricPath); m.Rubric.SHA256 != want {
		t.Fatalf("rubric.sha256 = %s, want %s", m.Rubric.SHA256, want)
	}
	if m.Rubric.Path != ".om.json" {
		t.Fatalf("rubric.path = %q, want .om.json", m.Rubric.Path)
	}
}

// --check must detect a rubric edited (a normal git commit to the target
// repo's .om.json) since the last deploy the same way it detects drift in
// the three copied artifacts — by naming the file so a human/agent knows
// what changed and that a fresh `deploy.sh` run is what re-pins the
// baseline `gt mq review` will assert against.
func TestDeployCheckDetectsRubricEditSinceLastDeploy(t *testing.T) {
	h := newHarness(t)
	binPath := h.writeFakeOMBinary("1.4.0")
	rubricPath := filepath.Join(h.town, "fixtures", ".om.json")
	if err := os.MkdirAll(filepath.Dir(rubricPath), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(rubricPath, []byte(`{"rubric":[]}`), 0o644); err != nil {
		t.Fatal(err)
	}
	h.run("--om-binary", binPath, "--rubric", rubricPath)

	appendLine(t, rubricPath, `// edited`)

	out, code := h.run("--check", "--om-binary", binPath, "--rubric", rubricPath)
	if code != 1 {
		t.Fatalf("check after rubric edit: exit %d, want 1\n%s", code, out)
	}
	if !strings.Contains(out, ".om.json") {
		t.Fatalf("check output doesn't name the edited rubric:\n%s", out)
	}
}

const fakeGTMailScript = `#!/usr/bin/env bash
set -eu
log="${FAKE_GT_MAIL_LOG:-/dev/null}"
if [ "${1:-}" = "mail" ] && [ "${2:-}" = "send" ]; then
  shift 2
  printf '%s\n' "$*" >> "$log"
  exit 0
fi
exit 0
`

// --notify must mail <rig>/refinery with subject HARNESS_CHANGED <commit>
// whenever a deploy actually changed a managed artifact, and record
// notified_at on the manifest so a later run can tell the refinery was
// told. It must never touch a real mail transport — the fake gt on PATH
// is the only thing standing in for `gt mail send`.
func TestDeployNotifyMailsRefineryOnChange(t *testing.T) {
	h := newHarness(t)
	h.run() // establish a clean baseline

	appendLine(t, h.source("om-gate.sh"), "# upstream change to trigger --notify")

	binDir := t.TempDir()
	writeExecutable(t, filepath.Join(binDir, "gt"), fakeGTMailScript)
	mailLog := filepath.Join(t.TempDir(), "mail.log")

	out, code := h.runEnv([]string{
		"PATH=" + binDir + ":" + os.Getenv("PATH"),
		"FAKE_GT_MAIL_LOG=" + mailLog,
	}, "--notify")
	if code != 0 {
		t.Fatalf("--notify deploy: exit %d, want 0\n%s", code, out)
	}

	logged, err := os.ReadFile(mailLog)
	if err != nil {
		t.Fatalf("mail stub was never invoked: %v\n%s", err, out)
	}
	if !strings.Contains(string(logged), h.rig+"/refinery") {
		t.Fatalf("mail not addressed to %s/refinery: %q", h.rig, logged)
	}
	if !strings.Contains(string(logged), "HARNESS_CHANGED") {
		t.Fatalf("mail subject missing HARNESS_CHANGED: %q", logged)
	}
	if !strings.Contains(string(logged), relOMGate) {
		t.Fatalf("mail body doesn't list the changed file %s: %q", relOMGate, logged)
	}

	m := readManifestField(t, h.manifest())
	if m.NotifiedAt == "" {
		t.Fatalf("manifest missing notified_at after a successful --notify")
	}
}

// --notify must stay silent (no mail, no notified_at) when nothing actually
// changed — an empty "changed files" notification would be pure noise.
func TestDeployNotifyIsQuietWhenNothingChanged(t *testing.T) {
	h := newHarness(t)
	h.run() // establish a clean baseline

	binDir := t.TempDir()
	writeExecutable(t, filepath.Join(binDir, "gt"), fakeGTMailScript)
	mailLog := filepath.Join(t.TempDir(), "mail.log")

	out, code := h.runEnv([]string{
		"PATH=" + binDir + ":" + os.Getenv("PATH"),
		"FAKE_GT_MAIL_LOG=" + mailLog,
	}, "--notify")
	if code != 0 {
		t.Fatalf("--notify no-op deploy: exit %d, want 0\n%s", code, out)
	}
	if _, err := os.Stat(mailLog); !os.IsNotExist(err) {
		t.Fatalf("mail stub was invoked despite nothing changing: err=%v", err)
	}
	m := readManifestField(t, h.manifest())
	if m.NotifiedAt != "" {
		t.Fatalf("notified_at set despite no mail being sent: %q", m.NotifiedAt)
	}
}

// --force must show what it's about to discard, not just silently
// overwrite a hand-edited file, and the manifest must record that this run
// used --force so a later audit can tell a forced overwrite from an
// ordinary drift repair.
func TestDeployForcePrintsDiscardedDiffAndRecordsForced(t *testing.T) {
	h := newHarness(t)
	h.run()
	appendLine(t, h.target(relOMGate), "# local hand edit")

	out, code := h.run("--force")
	if code != 0 {
		t.Fatalf("--force run: exit %d, want 0\n%s", code, out)
	}
	if !strings.Contains(out, "--- a/"+relOMGate) {
		t.Fatalf("--force output missing the discarded diff (want a unified diff header):\n%s", out)
	}

	m := readManifestField(t, h.manifest())
	if !m.Forced {
		t.Fatalf("manifest missing forced:true after a --force overwrite")
	}
}

// A --force run that finds nothing to force (everything already in sync)
// must not falsely claim forced:true — that field means "this run actually
// discarded a hand-edit," not "this run merely accepted --force."
func TestDeployForceWithNothingToForceDoesNotClaimForced(t *testing.T) {
	h := newHarness(t)
	h.run()

	out, code := h.run("--force")
	if code != 0 {
		t.Fatalf("--force no-op run: exit %d, want 0\n%s", code, out)
	}
	m := readManifestField(t, h.manifest())
	if m.Forced {
		t.Fatalf("forced:true recorded despite nothing needing to be forced:\n%s", out)
	}
}
