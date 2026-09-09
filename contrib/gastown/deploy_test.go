// Package gastown tests deploy.sh — the om harness install/update/check
// script in this directory — against the four-state classification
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
	full := append([]string{filepath.Join(h.srcRoot, "deploy.sh"), "--rig", h.rig, "--town", h.town}, args...)
	cmd := exec.Command("bash", full...)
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

func TestDeployHandEditedBlockedWithoutForce(t *testing.T) {
	h := newHarness(t)
	h.run()
	appendLine(t, h.target(relOMGate), "# local hand edit")
	before := sha256File(t, h.target(relOMGate))
	out, code := h.run()
	if code != 1 {
		t.Fatalf("hand-edited run: exit %d, want 1\n%s", code, out)
	}
	if got := sha256File(t, h.target(relOMGate)); got != before {
		t.Fatalf("hand-edited target was modified: got %s want %s", got, before)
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
func TestDeployNoManifestDiffIsBlockedNotClobbered(t *testing.T) {
	h := newHarness(t)
	h.run()
	if err := os.Remove(h.manifest()); err != nil {
		t.Fatal(err)
	}
	appendLine(t, h.target(relOMGate), "# hand-merged content, no manifest yet")
	before := sha256File(t, h.target(relOMGate))
	out, code := h.run()
	if code != 1 {
		t.Fatalf("no-manifest diff: exit %d, want 1\n%s", code, out)
	}
	if got := sha256File(t, h.target(relOMGate)); got != before {
		t.Fatalf("no-manifest diff was clobbered: got %s want %s", got, before)
	}
	if _, err := os.Stat(h.manifest()); err != nil {
		t.Fatalf("manifest not (re)written after blocked run: %v", err)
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
