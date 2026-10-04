// Package gastown tests deploy.sh — the om harness install/update/check
// script in this directory — against the five-state classification
// (MISSING/IN_SYNC/DRIFTED/HAND_EDITED/UNMANAGED), its exit-code contract,
// and the pre-deploy guards, all documented in its own header (om-24o #4,
// om-io1). Each test shells out to a throwaway copy of deploy.sh plus the
// shipped artifacts under a temp "source" tree, deployed into a temp --town
// root, so mutating "source" or "installed" content never touches the real
// repo or a real rig. Guard tests point that source tree at a real,
// hermetic git checkout (see initSourceRepo) — the guards refuse a deploy
// whose source worktree is not visibly mainline, and the only way to tell a
// working guard from a deleted one is to build the state it refuses.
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
	return sha256Bytes(data)
}

func sha256Bytes(b []byte) string {
	sum := sha256.Sum256(b)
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
//
// gitRoot is where git commands for the source tree run (see initSourceRepo,
// commitAll): normally the same directory as srcRoot, but newNestedHarness
// sets it to srcRoot's parent so script_dir (srcRoot) is a subdirectory of
// the worktree root, matching this repo's real shape (deploy.sh's
// script_dir is contrib/gastown/, not the repo root).
type harness struct {
	t       *testing.T
	srcRoot string
	gitRoot string
	town    string
	rig     string
}

func newHarness(t *testing.T) *harness {
	t.Helper()
	return newHarnessAt(t, t.TempDir(), t.TempDir())
}

// newHarnessAt is newHarness with both roots chosen by the caller: the guard
// tests need a source tree at a specific path shape (e.g. under */polecats/*,
// or a checkout that also contains the town root).
func newHarnessAt(t *testing.T, srcRoot, town string) *harness {
	t.Helper()
	return newHarnessWithGitRoot(t, srcRoot, srcRoot, town)
}

// newNestedHarness shapes the source tree like this repo: the copied
// artifacts live under contrib/gastown/ inside a git worktree whose root is
// the directory above that, so script_dir != the worktree root. The default
// harness (newHarness/newHarnessAt) flattens srcRoot to BE the worktree
// root, which erases exactly this distinction — historical_match_rev's
// `git show "$rev:$rel"` resolves $rel against the worktree root regardless
// of script_dir, a bug the flattened layout can never surface (om-i5f).
func newNestedHarness(t *testing.T) *harness {
	t.Helper()
	repoRoot := t.TempDir()
	srcRoot := filepath.Join(repoRoot, "contrib", "gastown")
	return newHarnessWithGitRoot(t, srcRoot, repoRoot, t.TempDir())
}

func newHarnessWithGitRoot(t *testing.T, srcRoot, gitRoot, town string) *harness {
	t.Helper()
	for _, rel := range []string{"deploy.sh", "om-gate.sh", relOverlay, relDirective} {
		copyFile(t, rel, filepath.Join(srcRoot, rel))
	}
	return &harness{t: t, srcRoot: srcRoot, gitRoot: gitRoot, town: town, rig: "testrig"}
}

// gitRun runs git in dir with a hermetic identity: no system or global config
// is read (GIT_CONFIG_NOSYSTEM, GIT_CONFIG_GLOBAL), and the identity every
// commit needs is passed per invocation — so the guard tests neither depend
// on a developer's ~/.gitconfig nor write to it.
func gitRun(t *testing.T, dir string, args ...string) string {
	t.Helper()
	full := append([]string{
		"-c", "user.name=deploy-test",
		"-c", "user.email=deploy-test@example.invalid",
		"-c", "commit.gpgsign=false",
		"-C", dir,
	}, args...)
	cmd := exec.Command("git", full...)
	cmd.Env = append(os.Environ(), "GIT_CONFIG_NOSYSTEM=1", "GIT_CONFIG_GLOBAL=/dev/null")
	out, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("git %v in %s: %v\n%s", args, dir, err, out)
	}
	return string(out)
}

// initSourceRepo turns the harness's (normally non-git) source tree into a
// real checkout whose HEAD is committed and whose origin/main ref points at
// that same commit — the clean, mainline case every guard must allow. The
// remote-tracking ref is written with update-ref: no remote, no network, and
// exactly the ref a fetch would have left behind.
func (h *harness) initSourceRepo(t *testing.T) {
	t.Helper()
	gitRun(t, h.gitRoot, "init", "-q", "-b", "main")
	gitRun(t, h.gitRoot, "add", "-A")
	gitRun(t, h.gitRoot, "commit", "-q", "-m", "harness source")
	gitRun(t, h.gitRoot, "update-ref", "refs/remotes/origin/main", "HEAD")
}

// commitAll stages and commits everything in the source tree.
func (h *harness) commitAll(t *testing.T, msg string) {
	t.Helper()
	gitRun(t, h.gitRoot, "add", "-A")
	gitRun(t, h.gitRoot, "commit", "-q", "-m", msg)
}

// shellTools are the external commands deploy.sh calls, and therefore the
// whole contents of the PATH binDirWithout hands a test run. The list is a
// contract, not a convenience: a tool omitted here is missing from the run,
// and a guard that shells out to a missing tool reads as a guard that passed
// (om-d4p: find, which drives the non-git branch of check_rig_dirty).
var shellTools = []string{
	"jq", "awk", "shasum", "sha256sum", "dirname", "basename", "cat", "cp",
	"mv", "mkdir", "rm", "date", "mktemp", "chmod", "diff", "ls", "find",
}

// binDirWithout links the shellTools into a fresh directory except the ones
// named, so a test can run deploy.sh with a tool genuinely absent from PATH
// — the difference between "the guard was skipped" and "the guard could not
// run" is the whole point of the fail-closed cases.
//
// Because the directory becomes the whole PATH, the excluded tool is gone and
// so is everything shellTools does not list — which is the trap the list sets
// for whoever edits deploy.sh next (om-d4p). Two properties are asserted
// rather than left to the call site to assume: a named tool really was on the
// real PATH (subtracting one that was never there tests nothing), and it is
// really unresolvable through the PATH this returns.
func binDirWithout(t *testing.T, exclude ...string) string {
	t.Helper()
	skip := map[string]bool{}
	for _, e := range exclude {
		skip[e] = true
		if _, err := exec.LookPath(e); err != nil {
			t.Fatalf("binDirWithout(%v): %s is not on the real PATH — nothing to remove, and the run would not differ from an unpatched one: %v", exclude, e, err)
		}
	}
	dir := t.TempDir()
	for _, tool := range shellTools {
		if skip[tool] {
			continue
		}
		path, err := exec.LookPath(tool)
		if err != nil {
			if tool == "jq" || tool == "awk" {
				t.Fatalf("deploy.sh needs %s and this test environment has none: %v", tool, err)
			}
			continue
		}
		if err := os.Symlink(path, filepath.Join(dir, tool)); err != nil {
			t.Fatal(err)
		}
	}
	// The property the fail-closed tests rest on, probed on the filesystem
	// rather than inferred from the loop above: nothing named here resolves
	// through the PATH this returns, so "git is not on PATH" is a fact about
	// the run and not a reading of the call site.
	for _, e := range exclude {
		if _, err := os.Lstat(filepath.Join(dir, e)); !os.IsNotExist(err) {
			t.Fatalf("binDirWithout(%v): %s is still resolvable in the mirror PATH (lstat err=%v)", exclude, e, err)
		}
	}
	return dir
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

// rewriteFakeOMBinary overwrites an existing fake om binary in place with a
// different sha256 but the same reported version — standing in for a real
// `go build` rerun on unchanged source: Go builds are not bit-reproducible,
// so the bytes differ even though nothing meaningful changed. marker just
// needs to make the script content unique.
func rewriteFakeOMBinary(t *testing.T, path, version, marker string) {
	t.Helper()
	content := "#!/usr/bin/env bash\n# rebuild-marker: " + marker + "\nif [ \"${1:-}\" = version ]; then echo \"om version " + version + "\"; fi\n"
	writeExecutable(t, path, content)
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

func readManifestString(t *testing.T, manifestPath, field string) string {
	t.Helper()
	data, err := os.ReadFile(manifestPath)
	if err != nil {
		t.Fatal(err)
	}
	var m map[string]any
	if err := json.Unmarshal(data, &m); err != nil {
		t.Fatalf("parse manifest: %v", err)
	}
	v, _ := m[field].(string)
	return v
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

// om-i5f: a target with no manifest record that matches an OLDER shipped
// revision of the source file (not the current one) is stale shipped
// content, not a hand edit — it must auto-upgrade to the current source
// without needing --force, the same as ordinary drift.
func TestDeployStaleNoManifestDiffAutoUpgrades(t *testing.T) {
	h := newHarness(t)
	h.initSourceRepo(t) // commits the original (rev1) content, sets origin/main

	// Advance source to rev2; the installed content below will match only
	// rev1, which is no longer HEAD.
	appendLine(t, h.source("om-gate.sh"), "# upstream rev2")
	h.commitAll(t, "rev2")
	gitRun(t, h.srcRoot, "update-ref", "refs/remotes/origin/main", "HEAD")

	rev1 := strings.TrimSpace(gitRun(t, h.srcRoot, "rev-parse", "HEAD~1"))
	rev1Content := gitRun(t, h.srcRoot, "show", rev1+":om-gate.sh")

	// Simulate an old bare-cp install: rev1 content on disk, no manifest.
	target := h.target(relOMGate)
	if err := os.MkdirAll(filepath.Dir(target), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(target, []byte(rev1Content), 0o644); err != nil {
		t.Fatal(err)
	}

	out, code := h.run() // no --force
	if code != 0 {
		t.Fatalf("stale no-manifest diff: exit %d, want 0\n%s", code, out)
	}
	if !strings.Contains(out, relOMGate+": deployed (STALE") {
		t.Fatalf("output doesn't report the STALE auto-upgrade:\n%s", out)
	}
	if got, want := sha256File(t, target), sha256File(t, h.source("om-gate.sh")); got != want {
		t.Fatalf("target not upgraded to current source: got %s want %s", got, want)
	}
}

// om-i5f: same as TestDeployStaleNoManifestDiffAutoUpgrades, but against a
// source tree shaped like the real repo — deploy.sh's script_dir
// (contrib/gastown/) nested under the git worktree root, not the worktree
// root itself. TestDeployStaleNoManifestDiffAutoUpgrades uses the default
// flattened harness, where srcRoot IS the worktree root; that equality is
// exactly what let historical_match_rev's `git show "$rev:$rel"` bug pass
// unnoticed, because rev:$rel resolves against the worktree root and the
// flattened layout makes script_dir and the worktree root the same
// directory. This test fails on the pre-fix code (STALE never detected,
// falls back to UNMANAGED) and only passes once historical_match_rev
// resolves $rel relative to script_dir instead.
func TestDeployStaleNoManifestDiffAutoUpgradesRealSourceLayout(t *testing.T) {
	h := newNestedHarness(t)
	h.initSourceRepo(t) // commits the original (rev1) content, sets origin/main

	// Advance source to rev2; the installed content below will match only
	// rev1, which is no longer HEAD.
	appendLine(t, h.source("om-gate.sh"), "# upstream rev2")
	h.commitAll(t, "rev2")
	gitRun(t, h.gitRoot, "update-ref", "refs/remotes/origin/main", "HEAD")

	rev1 := strings.TrimSpace(gitRun(t, h.gitRoot, "rev-parse", "HEAD~1"))
	rev1Content := gitRun(t, h.gitRoot, "show", rev1+":contrib/gastown/om-gate.sh")

	// Simulate an old bare-cp install: rev1 content on disk, no manifest.
	target := h.target(relOMGate)
	if err := os.MkdirAll(filepath.Dir(target), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(target, []byte(rev1Content), 0o644); err != nil {
		t.Fatal(err)
	}

	out, code := h.run() // no --force
	if code != 0 {
		t.Fatalf("stale no-manifest diff (nested source layout): exit %d, want 0\n%s", code, out)
	}
	if !strings.Contains(out, relOMGate+": deployed (STALE") {
		t.Fatalf("output doesn't report the STALE auto-upgrade for the nested source layout:\n%s", out)
	}
	if got, want := sha256File(t, target), sha256File(t, h.source("om-gate.sh")); got != want {
		t.Fatalf("target not upgraded to current source: got %s want %s", got, want)
	}
}

// om-i5f: --check must report STALE (not UNMANAGED) for the same case,
// while still treating it as drift (exit 1) and writing nothing.
func TestDeployCheckReportsStaleWithoutWriting(t *testing.T) {
	h := newHarness(t)
	h.initSourceRepo(t)

	appendLine(t, h.source("om-gate.sh"), "# upstream rev2")
	h.commitAll(t, "rev2")
	gitRun(t, h.srcRoot, "update-ref", "refs/remotes/origin/main", "HEAD")

	rev1 := strings.TrimSpace(gitRun(t, h.srcRoot, "rev-parse", "HEAD~1"))
	rev1Content := gitRun(t, h.srcRoot, "show", rev1+":om-gate.sh")

	target := h.target(relOMGate)
	if err := os.MkdirAll(filepath.Dir(target), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(target, []byte(rev1Content), 0o644); err != nil {
		t.Fatal(err)
	}
	before := sha256File(t, target)

	out, code := h.run("--check")
	if code != 1 {
		t.Fatalf("--check on stale no-manifest diff: exit %d, want 1\n%s", code, out)
	}
	if !strings.Contains(out, relOMGate+": STALE") {
		t.Fatalf("--check output doesn't classify as STALE:\n%s", out)
	}
	if got := sha256File(t, target); got != before {
		t.Fatalf("--check modified the target: got %s want unchanged %s", got, before)
	}
	if _, err := os.Stat(h.manifest()); !os.IsNotExist(err) {
		t.Fatalf("--check wrote a manifest: err=%v", err)
	}
}

// om-i5f: a no-manifest diff that matches NO historical revision (genuine
// local content, never shipped) must stay UNMANAGED and blocked, even
// though the source is a git checkout with real history to search.
func TestDeployNoManifestDiffWithNoHistoricalMatchStillBlocked(t *testing.T) {
	h := newHarness(t)
	h.initSourceRepo(t)
	appendLine(t, h.source("om-gate.sh"), "# upstream rev2")
	h.commitAll(t, "rev2")
	gitRun(t, h.srcRoot, "update-ref", "refs/remotes/origin/main", "HEAD")

	target := h.target(relOMGate)
	if err := os.MkdirAll(filepath.Dir(target), 0o755); err != nil {
		t.Fatal(err)
	}
	// Content that never existed at any commit of om-gate.sh.
	if err := os.WriteFile(target, []byte("#!/usr/bin/env bash\n# never shipped, purely local\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	before := sha256File(t, target)

	out, code := h.run()
	if code != 1 {
		t.Fatalf("unmatched no-manifest diff: exit %d, want 1\n%s", code, out)
	}
	if !strings.Contains(out, relOMGate+": differs from source with no deploy record") {
		t.Fatalf("output doesn't report UNMANAGED:\n%s", out)
	}
	if got := sha256File(t, target); got != before {
		t.Fatalf("unmatched no-manifest diff was clobbered: got %s want %s", got, before)
	}
}

// om-i5f: the history walk only applies to the no-manifest (UNMANAGED) case.
// A file the manifest already covers, whose installed content now diverges
// from what THIS tool last deployed, is unambiguously a hand edit relative
// to that record — even if it happens to also match some older shipped
// revision — and must stay blocked pending --force.
func TestDeployHandEditedNotReclassifiedByHistory(t *testing.T) {
	h := newHarness(t)
	h.initSourceRepo(t)
	appendLine(t, h.source("om-gate.sh"), "# upstream rev2")
	h.commitAll(t, "rev2")
	gitRun(t, h.srcRoot, "update-ref", "refs/remotes/origin/main", "HEAD")

	rev1 := strings.TrimSpace(gitRun(t, h.srcRoot, "rev-parse", "HEAD~1"))
	rev1Content := gitRun(t, h.srcRoot, "show", rev1+":om-gate.sh")

	// Deploy rev2 for real, so the manifest records rev2's hash.
	out, code := h.run()
	if code != 0 {
		t.Fatalf("initial deploy: exit %d, want 0\n%s", code, out)
	}

	// Hand-revert the target back to rev1 — a real historical revision, but
	// not what the manifest says this tool deployed.
	target := h.target(relOMGate)
	if err := os.WriteFile(target, []byte(rev1Content), 0o644); err != nil {
		t.Fatal(err)
	}

	out, code = h.run()
	if code != 1 {
		t.Fatalf("hand-edit matching old history: exit %d, want 1\n%s", code, out)
	}
	if !strings.Contains(out, relOMGate+": hand-edited since last deploy") {
		t.Fatalf("output doesn't report HAND_EDITED (history match wrongly applied):\n%s", out)
	}
	if got, want := sha256File(t, target), sha256Bytes([]byte(rev1Content)); got != want {
		t.Fatalf("hand-edited target was modified: got %s want unchanged %s", got, want)
	}
}

// om-n7i: a blocked run (a hand-edited target left in place, so zero bytes
// from the run's source_commit actually landed) must not re-stamp
// deployed_at/source_commit as if the rig were now at that commit — only
// carried-forward values (or per-file hashes for what did change) may move.
func TestDeployBlockedRunDoesNotRefreshTimestampOrCommit(t *testing.T) {
	h := newHarness(t)
	h.initSourceRepo(t)

	out, code := h.run()
	if code != 0 {
		t.Fatalf("initial run: exit %d, want 0\n%s", code, out)
	}
	firstCommit := readManifestString(t, h.manifest(), "source_commit")
	firstDeployedAt := readManifestString(t, h.manifest(), "deployed_at")
	if firstCommit == "" || firstDeployedAt == "" {
		t.Fatalf("initial manifest missing source_commit/deployed_at: commit=%q deployed_at=%q", firstCommit, firstDeployedAt)
	}

	// Hand-edit a deployed target so the next run is blocked on it.
	appendLine(t, h.target(relOMGate), "# local hand edit")

	// Advance the source repo's HEAD without touching any of the three
	// copied artifacts, so the only thing distinguishing the blocked run
	// from the first is which commit it would stamp if the bug were still
	// present.
	if err := os.WriteFile(filepath.Join(h.srcRoot, "UNRELATED.txt"), []byte("unrelated change\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	h.commitAll(t, "unrelated change")
	gitRun(t, h.srcRoot, "update-ref", "refs/remotes/origin/main", "HEAD")

	out, code = h.run()
	if code != 1 {
		t.Fatalf("blocked run: exit %d, want 1\n%s", code, out)
	}
	if got := readManifestString(t, h.manifest(), "source_commit"); got != firstCommit {
		t.Fatalf("blocked run re-stamped source_commit: got %q want carried-forward %q", got, firstCommit)
	}
	if got := readManifestString(t, h.manifest(), "deployed_at"); got != firstDeployedAt {
		t.Fatalf("blocked run re-stamped deployed_at: got %q want carried-forward %q", got, firstDeployedAt)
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

// om-ag0: an unchecked sha256_of failure (unreadable source file — the
// preflight loop only checks -f, which is satisfied by an unreadable regular
// file) must not fall through as an empty hash, since the manifest already
// uses "" to mean "never deployed" (UNMANAGED). Silently writing that same
// empty string into a real files[] record would make a hash-command failure
// indistinguishable from a legitimate never-deployed sentinel on the next
// run.
func TestDeploySourceHashFailureIsSurfaced(t *testing.T) {
	if os.Geteuid() == 0 {
		t.Skip("running as root bypasses the permission check this test relies on")
	}
	h := newHarness(t)
	h.run() // establish a clean deployed state with a real recorded hash

	before := readManifestHash(t, h.manifest(), relOMGate)
	if before == "" {
		t.Fatal("setup: expected a real manifest hash after the first deploy")
	}

	src := h.source("om-gate.sh")
	if err := os.Chmod(src, 0o000); err != nil {
		t.Fatal(err)
	}
	defer os.Chmod(src, 0o644)

	out, code := h.run()
	if code != 1 {
		t.Fatalf("unreadable source: exit %d, want 1\n%s", code, out)
	}
	if !strings.Contains(out, relOMGate+": ERROR — sha256 of source") {
		t.Fatalf("sha256 failure not logged as a source-hash error naming the file:\n%s", out)
	}

	got := readManifestHash(t, h.manifest(), relOMGate)
	if got != before {
		t.Fatalf("manifest record corrupted by sha256 failure: got %q, want prior hash %q", got, before)
	}
}

// om-ag0: same guard, target side — an unreadable installed file (still
// satisfies -f) must not compute as an empty installed_hash and get taken
// for a legitimate state transition.
func TestDeployTargetHashFailureIsSurfaced(t *testing.T) {
	if os.Geteuid() == 0 {
		t.Skip("running as root bypasses the permission check this test relies on")
	}
	h := newHarness(t)
	h.run() // establish a clean deployed state with a real recorded hash

	before := readManifestHash(t, h.manifest(), relOMGate)
	if before == "" {
		t.Fatal("setup: expected a real manifest hash after the first deploy")
	}

	target := h.target(relOMGate)
	if err := os.Chmod(target, 0o000); err != nil {
		t.Fatal(err)
	}
	defer os.Chmod(target, 0o644)

	out, code := h.run()
	if code != 1 {
		t.Fatalf("unreadable target: exit %d, want 1\n%s", code, out)
	}
	if !strings.Contains(out, relOMGate+": ERROR — sha256 of installed file") {
		t.Fatalf("sha256 failure not logged as an installed-file-hash error naming the file:\n%s", out)
	}

	got := readManifestHash(t, h.manifest(), relOMGate)
	if got != before {
		t.Fatalf("manifest record corrupted by sha256 failure: got %q, want prior hash %q", got, before)
	}
}

// om-7te: the om binary stamp has the same empty-sha256 fail-open risk as
// the copied files above — an unreadable binary (still satisfies -f) must
// not compute as an empty hash and get silently treated as "no binary
// resolved", the sentinel this script also uses for "not installed". Left
// unguarded, that would also let the empty hash get compared against the
// prior stamp and misreported as a genuine binary change.
func TestDeployOMBinaryHashFailureIsSurfaced(t *testing.T) {
	if os.Geteuid() == 0 {
		t.Skip("running as root bypasses the permission check this test relies on")
	}
	h := newHarness(t)
	binPath := h.writeFakeOMBinary("1.4.0")
	h.run("--om-binary", binPath) // establish baseline

	before := readManifestField(t, h.manifest())
	if before.OMBinary.SHA256 == "" {
		t.Fatal("setup: expected a real om_binary.sha256 after the first deploy")
	}

	if err := os.Chmod(binPath, 0o000); err != nil {
		t.Fatal(err)
	}
	defer os.Chmod(binPath, 0o755)

	out, code := h.run("--om-binary", binPath)
	if code != 1 {
		t.Fatalf("unreadable om binary: exit %d, want 1\n%s", code, out)
	}
	if !strings.Contains(out, "om binary: ERROR — sha256 of "+binPath) {
		t.Fatalf("sha256 failure not logged as an om-binary-hash error naming the file:\n%s", out)
	}
	if strings.Contains(out, "om binary: CHANGED") {
		t.Fatalf("hash failure wrongly reported as a genuine binary change:\n%s", out)
	}

	got := readManifestField(t, h.manifest())
	if got.OMBinary.SHA256 != before.OMBinary.SHA256 {
		t.Fatalf("manifest om_binary record corrupted by sha256 failure: got %q, want prior hash %q", got.OMBinary.SHA256, before.OMBinary.SHA256)
	}
}

// om-7te: same guard for the rubric (.om.json) stamp.
func TestDeployRubricHashFailureIsSurfaced(t *testing.T) {
	if os.Geteuid() == 0 {
		t.Skip("running as root bypasses the permission check this test relies on")
	}
	h := newHarness(t)
	rubricPath := filepath.Join(h.town, "fixtures", ".om.json")
	if err := os.MkdirAll(filepath.Dir(rubricPath), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(rubricPath, []byte(`{"rubric":[]}`), 0o644); err != nil {
		t.Fatal(err)
	}
	h.run("--rubric", rubricPath) // establish baseline

	before := readManifestField(t, h.manifest())
	if before.Rubric.SHA256 == "" {
		t.Fatal("setup: expected a real rubric.sha256 after the first deploy")
	}

	if err := os.Chmod(rubricPath, 0o000); err != nil {
		t.Fatal(err)
	}
	defer os.Chmod(rubricPath, 0o644)

	out, code := h.run("--rubric", rubricPath)
	if code != 1 {
		t.Fatalf("unreadable rubric: exit %d, want 1\n%s", code, out)
	}
	if !strings.Contains(out, "rubric: ERROR — sha256 of "+rubricPath) {
		t.Fatalf("sha256 failure not logged as a rubric-hash error naming the file:\n%s", out)
	}
	if strings.Contains(out, ".om.json (rubric): CHANGED") {
		t.Fatalf("hash failure wrongly reported as a genuine rubric change:\n%s", out)
	}

	got := readManifestField(t, h.manifest())
	if got.Rubric.SHA256 != before.Rubric.SHA256 {
		t.Fatalf("manifest rubric record corrupted by sha256 failure: got %q, want prior hash %q", got.Rubric.SHA256, before.Rubric.SHA256)
	}
}

// om-aag: an explicit --rubric pointing at a path that does not exist must
// not abort the script under `set -u` — the resolution branch for an
// explicit --rubric arg left rubric_hash unassigned when the path was
// missing, and every later reference to $rubric_hash then crashed the whole
// run (including the 3 files that had nothing to do with the rubric).
func TestDeployMissingRubricArgDoesNotAbort(t *testing.T) {
	h := newHarness(t)
	out, code := h.run("--rubric", filepath.Join(h.town, "does-not-exist", ".om.json"))
	if code != 0 {
		t.Fatalf("missing --rubric path: exit %d, want 0\n%s", code, out)
	}
	if strings.Contains(out, "unbound variable") {
		t.Fatalf("deploy.sh crashed on unbound rubric_hash:\n%s", out)
	}
	if !strings.Contains(out, "rubric not found at") {
		t.Fatalf("output doesn't report the missing rubric path:\n%s", out)
	}
	if got, want := sha256File(t, h.target(relOMGate)), sha256File(t, h.source("om-gate.sh")); got != want {
		t.Fatalf("target hash = %s, want %s — files should still deploy despite the missing rubric", got, want)
	}
}

// om-aag: the rubric and om binary aren't copied by this script (see the
// comment above their resolution) — they're resolved and stamped, not
// deployed. A hash failure on either must therefore not suppress
// deployed_at/source_commit when the 3 files this script actually writes
// all landed in sync; that would be a genuinely blocked run's signature
// (TestDeployBlockedRunDoesNotRefreshTimestampOrCommit), and this isn't one.
func TestDeployRubricHashFailureDoesNotSuppressStamp(t *testing.T) {
	if os.Geteuid() == 0 {
		t.Skip("running as root bypasses the permission check this test relies on")
	}
	h := newHarness(t)
	rubricPath := filepath.Join(h.town, "fixtures", ".om.json")
	if err := os.MkdirAll(filepath.Dir(rubricPath), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(rubricPath, []byte(`{"rubric":[]}`), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(rubricPath, 0o000); err != nil {
		t.Fatal(err)
	}
	defer os.Chmod(rubricPath, 0o644)

	out, code := h.run("--rubric", rubricPath)
	if code != 1 {
		t.Fatalf("unreadable rubric: exit %d, want 1\n%s", code, out)
	}
	if !strings.Contains(out, "rubric: ERROR — sha256 of "+rubricPath) {
		t.Fatalf("sha256 failure not logged as a rubric-hash error naming the file:\n%s", out)
	}

	if got := readManifestString(t, h.manifest(), "deployed_at"); got == "" {
		t.Fatalf("rubric hash failure suppressed deployed_at stamp despite all 3 files landing in sync")
	}
	if got := readManifestHash(t, h.manifest(), relOMGate); got == "" {
		t.Fatalf("rubric hash failure left the deployed file's hash unrecorded")
	}
	if !strings.Contains(out, "manifest written:") {
		t.Fatalf("output doesn't confirm the manifest was written:\n%s", out)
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

// --check must not treat a same-source rebuild of the om binary as drift:
// Go builds are not bit-reproducible, so rebuilding from unchanged source
// (same version, different bytes) would otherwise flag every `make install`
// after a bare rebuild as drifted, for no real change (om-jqq).
func TestDeployCheckToleratesSameSourceOMBinaryRebuild(t *testing.T) {
	h := newHarness(t)
	binPath := h.writeFakeOMBinary("abc123")
	h.run("--om-binary", binPath) // establish baseline

	rewriteFakeOMBinary(t, binPath, "abc123", "rebuild-1")

	out, code := h.run("--check", "--om-binary", binPath)
	if code != 0 {
		t.Fatalf("check after same-source rebuild: exit %d, want 0\n%s", code, out)
	}
	if !strings.Contains(out, "same-source rebuild") {
		t.Fatalf("check output doesn't explain the tolerated rebuild:\n%s", out)
	}
	if strings.Contains(out, "om binary: CHANGED") {
		t.Fatalf("check output wrongly reports the rebuild as CHANGED:\n%s", out)
	}
}

// --check must NOT tolerate a hash difference when both binaries are
// stamped "unknown" — the Makefile's GIT_COMMIT fallback when `git
// rev-parse` fails (no git, or a source tree that isn't a checkout). Unlike
// a real source-commit stamp, "unknown" can't distinguish one source tree
// from another, so two "unknown"-stamped binaries are not proof of a
// same-source rebuild and must still be flagged as changed (om-k20).
func TestDeployCheckDoesNotTolerateUnknownVersionOMBinaryRebuild(t *testing.T) {
	h := newHarness(t)
	binPath := h.writeFakeOMBinary("unknown")
	h.run("--om-binary", binPath) // establish baseline

	rewriteFakeOMBinary(t, binPath, "unknown", "rebuild-1")

	out, code := h.run("--check", "--om-binary", binPath)
	if code != 1 {
		t.Fatalf("check after unknown-version binary change: exit %d, want 1\n%s", code, out)
	}
	if !strings.Contains(out, "om binary: CHANGED since last deploy") {
		t.Fatalf("check output doesn't report the change:\n%s", out)
	}
	if strings.Contains(out, "same-source rebuild") {
		t.Fatalf("check output wrongly trusts \"unknown\" as a version stamp:\n%s", out)
	}
}

// --check must still flag a genuine om binary change (a different version,
// meaning different source) as drift, even though the tolerance above
// exists — the version match is what makes a hash difference safe to
// ignore, not the mere fact that it's an om binary.
func TestDeployCheckFlagsGenuineOMBinaryChange(t *testing.T) {
	h := newHarness(t)
	binPath := h.writeFakeOMBinary("abc123")
	h.run("--om-binary", binPath) // establish baseline

	rewriteFakeOMBinary(t, binPath, "def456", "rebuild-1")

	out, code := h.run("--check", "--om-binary", binPath)
	if code != 1 {
		t.Fatalf("check after genuine om binary change: exit %d, want 1\n%s", code, out)
	}
	if !strings.Contains(out, "om binary: CHANGED since last deploy") {
		t.Fatalf("check output doesn't report the genuine change:\n%s", out)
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

const fakeGTMailFailScript = `#!/usr/bin/env bash
if [ "${1:-}" = "mail" ] && [ "${2:-}" = "send" ]; then
  exit 1
fi
exit 0
`

// om-5o2: a --notify mail failure must still exit non-zero (the operator
// needs to know the refinery wasn't told) but must NOT be mistaken for a
// blocked deploy — every targeted artifact landed, so deployed_at and
// source_commit must advance exactly as they would on an unnotified success,
// not get suppressed/carried-forward the way TestDeployBlockedRunDoesNot
// RefreshTimestampOrCommit expects for a genuinely blocked run.
func TestDeployNotifyFailureDoesNotSuppressStamp(t *testing.T) {
	h := newHarness(t)
	h.initSourceRepo(t)
	h.run() // establish a clean baseline

	appendLine(t, h.source("om-gate.sh"), "# upstream change to trigger --notify")
	h.commitAll(t, "change om-gate.sh")
	gitRun(t, h.srcRoot, "update-ref", "refs/remotes/origin/main", "HEAD")
	wantCommit := strings.TrimSpace(gitRun(t, h.srcRoot, "rev-parse", "HEAD"))

	binDir := t.TempDir()
	writeExecutable(t, filepath.Join(binDir, "gt"), fakeGTMailFailScript)

	out, code := h.runEnv([]string{
		"PATH=" + binDir + ":" + os.Getenv("PATH"),
	}, "--notify")
	if code != 1 {
		t.Fatalf("--notify deploy with failing mail: exit %d, want 1\n%s", code, out)
	}
	if !strings.Contains(out, "notify: ERROR") {
		t.Fatalf("output doesn't report the notify failure:\n%s", out)
	}

	if got := readManifestString(t, h.manifest(), "source_commit"); got != wantCommit {
		t.Fatalf("notify failure suppressed source_commit stamp: got %q want %q", got, wantCommit)
	}
	if got := readManifestString(t, h.manifest(), "deployed_at"); got == "" {
		t.Fatalf("notify failure suppressed deployed_at stamp")
	}
	if got := readManifestHash(t, h.manifest(), relOMGate); got == "" {
		t.Fatalf("notify failure left the changed file's hash unrecorded")
	}

	m := readManifestField(t, h.manifest())
	if m.NotifiedAt != "" {
		t.Fatalf("notified_at set despite the mail send failing: %q", m.NotifiedAt)
	}
	if !strings.Contains(out, "manifest written:") {
		t.Fatalf("output doesn't confirm the manifest was written as a normal success:\n%s", out)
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

// --- guards (om-io1) -------------------------------------------------------
//
// source_commit is what `gt mq review` asserts the harness against, so a
// stamp taken from a worktree that is not visibly mainline describes content
// mainline does not have. Each test below builds one of the three states the
// guards refuse (and the two they must skip), so that deleting a guard turns
// its test red rather than leaving it passing.

// A polecat worktree is refused on sight, whatever its git state: it exists
// to hold unmerged work. The refusal is path-shaped and git-INDEPENDENT — this
// source tree is not a checkout at all — because the path alone is the
// signal (2026-09-19T16:44Z: a polecat re-stamped all five rigs with its own
// unmerged WIP commit from exactly such a worktree).
func TestDeployGuardRefusesPolecatPath(t *testing.T) {
	h := newHarnessAt(t, filepath.Join(t.TempDir(), "polecats", "quartz", "om"), t.TempDir())
	out, code := h.run()
	if code != 2 {
		t.Fatalf("deploy from a polecat worktree: exit %d, want 2\n%s", code, out)
	}
	if !strings.Contains(out, "/polecats/") {
		t.Fatalf("refusal does not name the polecat path it matched:\n%s", out)
	}
	if _, err := os.Stat(h.target(relOMGate)); !os.IsNotExist(err) {
		t.Fatalf("polecat-path refusal still deployed an artifact: err=%v", err)
	}
	if _, err := os.Stat(h.manifest()); !os.IsNotExist(err) {
		t.Fatalf("polecat-path refusal wrote a manifest: err=%v", err)
	}
}

// A clean checkout sitting on an unmerged commit — a polecat branch, or any
// unpushed work — is refused. The tree is clean, so ancestry is the only
// thing that can catch it.
func TestDeployGuardRefusesNonAncestorHead(t *testing.T) {
	h := newHarness(t)
	h.initSourceRepo(t)
	appendLine(t, h.source("om-gate.sh"), "# unmerged wip")
	h.commitAll(t, "wip")

	out, code := h.run()
	if code != 2 {
		t.Fatalf("deploy from an unmerged HEAD: exit %d, want 2\n%s", code, out)
	}
	if !strings.Contains(out, "not an ancestor of origin/main") {
		t.Fatalf("refusal does not name the ancestry guard:\n%s", out)
	}
	if _, err := os.Stat(h.target(relOMGate)); !os.IsNotExist(err) {
		t.Fatalf("ancestry refusal still deployed an artifact: err=%v", err)
	}
}

// A dirty worktree is refused in both shapes that matter: a modification to a
// tracked source file (the bytes deployed would not be the committed ones) and
// a stray untracked file (work the stamp would silently cover).
func TestDeployGuardRefusesDirtyWorktree(t *testing.T) {
	cases := []struct {
		name  string
		dirty func(t *testing.T, h *harness)
	}{
		{"tracked modification", func(t *testing.T, h *harness) {
			appendLine(t, h.source(relOverlay), "# uncommitted edit")
		}},
		{"untracked file", func(t *testing.T, h *harness) {
			if err := os.WriteFile(filepath.Join(h.srcRoot, "scratch.txt"), []byte("wip\n"), 0o644); err != nil {
				t.Fatal(err)
			}
		}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			h := newHarness(t)
			h.initSourceRepo(t)
			tc.dirty(t, h)

			out, code := h.run()
			if code != 2 {
				t.Fatalf("deploy from a dirty worktree: exit %d, want 2\n%s", code, out)
			}
			if !strings.Contains(out, "uncommitted or untracked") {
				t.Fatalf("refusal does not name the dirty guard:\n%s", out)
			}
			if _, err := os.Stat(h.manifest()); !os.IsNotExist(err) {
				t.Fatalf("dirty refusal wrote a manifest: err=%v", err)
			}
		})
	}
}

// The guards must let the ordinary case through: a clean checkout whose HEAD
// is mainline deploys exactly as before, and stamps that commit.
func TestDeployGuardAllowsCleanMainlineSource(t *testing.T) {
	h := newHarness(t)
	h.initSourceRepo(t)

	out, code := h.run()
	if code != 0 {
		t.Fatalf("deploy from a clean mainline checkout: exit %d, want 0\n%s", code, out)
	}
	if got, want := sha256File(t, h.target(relOMGate)), sha256File(t, h.source("om-gate.sh")); got != want {
		t.Fatalf("target hash = %s, want %s", got, want)
	}
}

// git stays OPTIONAL for stamping: a source tree that is not a checkout still
// deploys (source_commit "unknown"), with the skip logged rather than silent.
// The log assertion is what makes a deleted guard fail this test.
func TestDeployGuardSkipsNonGitSourceLogged(t *testing.T) {
	h := newHarness(t)
	out, code := h.run()
	if code != 0 {
		t.Fatalf("deploy from a non-git source tree: exit %d, want 0\n%s", code, out)
	}
	if !strings.Contains(out, "not a git worktree") {
		t.Fatalf("guard skip was silent — no log line explaining it:\n%s", out)
	}
	if _, err := os.Stat(h.target(relOMGate)); err != nil {
		t.Fatalf("non-git source tree must still deploy: %v", err)
	}
}

// A checkout with no origin/main yet (a fresh clone before its first fetch, or
// a repo whose remote is named otherwise) is a logged skip, not a refusal.
func TestDeployGuardSkipsWithoutOriginMainLogged(t *testing.T) {
	h := newHarness(t)
	gitRun(t, h.srcRoot, "init", "-q", "-b", "main")
	h.commitAll(t, "harness source")
	// Note: the source must be clean; the dirty check is still armed even when
	// origin/main is missing - only the HEAD-ancestry check is skipped.

	out, code := h.run()
	if code != 0 {
		t.Fatalf("deploy with no origin/main: exit %d, want 0\n%s", code, out)
	}
	if !strings.Contains(out, "no origin/main") {
		t.Fatalf("missing origin/main skip was silent:\n%s", out)
	}
}

// The dirty guard is INDEPENDENT of origin/main, and that independence is the
// load-bearing part: an earlier revision nested it under the ancestry check, so
// the one case where ancestry cannot run at all — no origin/main ref — also
// passed a worktree full of uncommitted work straight through (om-648). A
// missing ref skips the ancestry guard and only that one.
func TestDeployGuardRefusesDirtyWorktreeWithoutOriginMain(t *testing.T) {
	cases := []struct {
		name  string
		dirty func(t *testing.T, h *harness)
	}{
		{"tracked modification", func(t *testing.T, h *harness) {
			appendLine(t, h.source(relOverlay), "# uncommitted edit")
		}},
		{"untracked file", func(t *testing.T, h *harness) {
			if err := os.WriteFile(filepath.Join(h.srcRoot, "scratch.txt"), []byte("wip\n"), 0o644); err != nil {
				t.Fatal(err)
			}
		}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			h := newHarness(t)
			gitRun(t, h.srcRoot, "init", "-q", "-b", "main")
			h.commitAll(t, "harness source")
			// No update-ref: there is no origin/main for the ancestry guard to
			// read, which is exactly the state that used to buy a free pass.
			tc.dirty(t, h)

			out, code := h.run()
			if code != 2 {
				t.Fatalf("deploy from a dirty worktree with no origin/main: exit %d, want 2 (fail-open)\n%s", code, out)
			}
			if !strings.Contains(out, "no origin/main") {
				t.Fatalf("the ancestry skip was silent:\n%s", out)
			}
			if !strings.Contains(out, "uncommitted or untracked") {
				t.Fatalf("refusal does not name the dirty guard:\n%s", out)
			}
			if _, err := os.Stat(h.manifest()); !os.IsNotExist(err) {
				t.Fatalf("dirty refusal wrote a manifest: err=%v", err)
			}
			if _, err := os.Stat(h.target(relOMGate)); !os.IsNotExist(err) {
				t.Fatalf("dirty refusal still deployed an artifact: err=%v", err)
			}
		})
	}
}

// The dirty check must not count this script's own output as dirt. Here the
// guarded worktree contains the rig dir it deploys into, so a second run over
// files this script wrote one run earlier would otherwise refuse itself.
func TestDeployGuardIgnoresOwnArtifactsInGuardedWorktree(t *testing.T) {
	root := t.TempDir()
	h := newHarnessAt(t, filepath.Join(root, "checkout"), filepath.Join(root, "checkout", "town"))
	h.initSourceRepo(t)

	if out, code := h.run(); code != 0 {
		t.Fatalf("first deploy into a rig dir inside the worktree: exit %d, want 0\n%s", code, out)
	}
	out, code := h.run()
	if code != 0 {
		t.Fatalf("second run refused on deploy.sh's own output: exit %d, want 0\n%s", code, out)
	}
	if !strings.Contains(out, relOMGate+": already in sync") {
		t.Fatalf("second run was not the expected no-op:\n%s", out)
	}
}

// --check is read-only and stays that way: it reports drift (0/1) from a
// dirty, divergent worktree that a deploy run would refuse outright.
func TestDeployCheckStaysReadOnlyOnDirtyDivergentWorktree(t *testing.T) {
	h := newHarness(t)
	h.initSourceRepo(t)
	if out, code := h.run(); code != 0 {
		t.Fatalf("baseline deploy: exit %d, want 0\n%s", code, out)
	}

	appendLine(t, h.source("om-gate.sh"), "# wip")
	h.commitAll(t, "wip")                                           // HEAD now diverges from origin/main
	appendLine(t, h.source(relOverlay), "# and uncommitted on top") // ... and the tree is dirty
	before := sha256File(t, h.manifest())

	out, code := h.run("--check")
	if code != 1 {
		t.Fatalf("--check on a dirty/divergent worktree: exit %d, want 1 (guards must not run under --check)\n%s", code, out)
	}
	if strings.Contains(out, "guard:") {
		t.Fatalf("--check hit a deploy guard:\n%s", out)
	}
	if got := sha256File(t, h.manifest()); got != before {
		t.Fatalf("--check modified the manifest: %s -> %s", before, got)
	}

	out, code = h.run()
	if code != 2 {
		t.Fatalf("the write path must still refuse that worktree: exit %d, want 2\n%s", code, out)
	}
}

// A git subcommand that fails is a refusal, not a pass: an unevaluable guard
// must never print the same result as a satisfied one.
func TestDeployGuardFailsClosedWhenGitSubcommandErrors(t *testing.T) {
	h := newHarness(t)
	binDir := t.TempDir()
	writeExecutable(t, filepath.Join(binDir, "git"), "#!/usr/bin/env bash\necho 'fatal: simulated git failure' >&2\nexit 128\n")

	out, code := h.runEnv([]string{"PATH=" + binDir + ":" + os.Getenv("PATH")})
	if code != 2 {
		t.Fatalf("deploy with a failing git: exit %d, want 2\n%s", code, out)
	}
	if !strings.Contains(out, "git failed while probing") {
		t.Fatalf("refusal does not name the git failure:\n%s", out)
	}
	if _, err := os.Stat(h.target(relOMGate)); !os.IsNotExist(err) {
		t.Fatalf("deployed despite an unevaluable guard: err=%v", err)
	}
}

// git missing from PATH while the source tree IS a checkout: the guard cannot
// be evaluated and the intent to guard is visible (.git present), so this
// refuses. Same missing git without a checkout is the supported non-git case
// and must still deploy — the two cases are one character apart on disk, so
// they are asserted together.
func TestDeployGuardFailsClosedWhenGitMissing(t *testing.T) {
	t.Run("checkout", func(t *testing.T) {
		h := newHarness(t)
		h.initSourceRepo(t)

		out, code := h.runEnv([]string{"PATH=" + binDirWithout(t, "git")})
		if code != 2 {
			t.Fatalf("deploy with git missing from PATH in a checkout: exit %d, want 2\n%s", code, out)
		}
		if !strings.Contains(out, "git is not on PATH") {
			t.Fatalf("refusal does not name the missing tool:\n%s", out)
		}
	})
	t.Run("no checkout", func(t *testing.T) {
		h := newHarness(t)

		out, code := h.runEnv([]string{"PATH=" + binDirWithout(t, "git")})
		if code != 0 {
			t.Fatalf("deploy with git missing from PATH and no checkout: exit %d, want 0\n%s", code, out)
		}
		if !strings.Contains(out, "git is not on PATH") {
			t.Fatalf("skip was silent:\n%s", out)
		}
	})
}

// Removing git from PATH must remove ONLY git. binDirWithout builds the run's
// PATH by listing shellTools, so a tool it omits is absent from the run too,
// and the non-git branch of check_rig_dirty is driven by `find`: with find off
// PATH that loop reads zero items and reports any target clean, i.e. the guard
// silently passes instead of refusing. That is exactly the failure a
// fail-closed test exists to catch, so it gets its own case here (om-d4p).
func TestDeployGuardRefusesUntrackedTargetWithoutGit(t *testing.T) {
	h := newHarness(t) // no checkout: this is the non-git guard branch
	if err := os.MkdirAll(filepath.Join(h.town, h.rig), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(h.town, h.rig, "leftover.txt"), []byte("wip\n"), 0o644); err != nil {
		t.Fatal(err)
	}

	out, code := h.runEnv([]string{"PATH=" + binDirWithout(t, "git")})
	if code != 2 {
		t.Fatalf("deploy with git off PATH onto a target holding an untracked file: exit %d, want 2\n%s", code, out)
	}
	if !strings.Contains(out, "untracked content") {
		t.Fatalf("refusal does not name the untracked-content guard:\n%s", out)
	}
	if _, err := os.Stat(h.target(relOMGate)); !os.IsNotExist(err) {
		t.Fatalf("deployed onto a target with untracked content: err=%v", err)
	}
}

// The deployed gate must be executable: the README's smoke test runs
// $rig_dir/scripts/om-gate.sh directly, and the exec bit lives in the source
// checkout's mode — which a copy out of a tarball or a 0644 fixture does not
// carry. deploy.sh re-asserts it.
func TestDeployDeployedGateIsExecutable(t *testing.T) {
	h := newHarness(t)
	if err := os.Chmod(h.source("om-gate.sh"), 0o644); err != nil {
		t.Fatal(err)
	}

	out, code := h.run()
	if code != 0 {
		t.Fatalf("deploy: exit %d, want 0\n%s", code, out)
	}
	info, err := os.Stat(h.target(relOMGate))
	if err != nil {
		t.Fatal(err)
	}
	if info.Mode().Perm()&0o111 == 0 {
		t.Fatalf("deployed gate mode = %v, want an executable bit\n%s", info.Mode(), out)
	}
}

// The default rubric must be stamped from origin/main's content, not from the
// mayor/rig clone's working tree: that clone is a dev checkout, and the hash
// recorded here is the baseline `gt mq review` asserts against afterwards, so
// a stale or hand-edited working copy would pin the wrong contract.
func TestDeployRubricDefaultResolvesFromOriginMain(t *testing.T) {
	h := newHarness(t)
	clone := filepath.Join(h.town, h.rig, "mayor", "rig")
	if err := os.MkdirAll(clone, 0o755); err != nil {
		t.Fatal(err)
	}
	mainRubric := []byte(`{"rubric":["mainline"]}`)
	if err := os.WriteFile(filepath.Join(clone, ".om.json"), mainRubric, 0o644); err != nil {
		t.Fatal(err)
	}
	gitRun(t, clone, "init", "-q", "-b", "main")
	gitRun(t, clone, "add", "-A")
	gitRun(t, clone, "commit", "-q", "-m", "rubric at mainline")
	gitRun(t, clone, "update-ref", "refs/remotes/origin/main", "HEAD")

	stale := filepath.Join(clone, ".om.json")
	if err := os.WriteFile(stale, []byte(`{"rubric":["stale","working tree"]}`), 0o644); err != nil {
		t.Fatal(err)
	}

	out, code := h.run()
	if code != 0 {
		t.Fatalf("deploy: exit %d, want 0\n%s", code, out)
	}
	m := readManifestField(t, h.manifest())
	if want := sha256Bytes(mainRubric); m.Rubric.SHA256 != want {
		t.Fatalf("rubric.sha256 = %s, want the origin/main content %s (working-tree read gives %s)",
			m.Rubric.SHA256, want, sha256File(t, stale))
	}
	if !strings.Contains(out, "stamping origin/main:.om.json") {
		t.Fatalf("divergence from origin/main was not logged:\n%s", out)
	}
}

// ... and the working-tree copy remains the fallback when there is nothing to
// resolve from origin/main, with the weaker stamp said out loud.
func TestDeployRubricFallsBackToWorkingTreeLogged(t *testing.T) {
	h := newHarness(t)
	clone := filepath.Join(h.town, h.rig, "mayor", "rig")
	if err := os.MkdirAll(clone, 0o755); err != nil {
		t.Fatal(err)
	}
	rubric := filepath.Join(clone, ".om.json")
	content := []byte(`{"rubric":["local"]}`)
	if err := os.WriteFile(rubric, content, 0o644); err != nil {
		t.Fatal(err)
	}
	gitRun(t, clone, "init", "-q", "-b", "main") // a checkout, but nothing fetched yet

	out, code := h.run()
	if code != 0 {
		t.Fatalf("deploy: exit %d, want 0\n%s", code, out)
	}
	m := readManifestField(t, h.manifest())
	if want := sha256Bytes(content); m.Rubric.SHA256 != want {
		t.Fatalf("rubric.sha256 = %s, want the working-tree content %s", m.Rubric.SHA256, want)
	}
	if !strings.Contains(out, "stamping the working-tree copy") {
		t.Fatalf("working-tree fallback was not logged:\n%s", out)
	}
}

// --- --all-rigs mode tests (om-0qk) ---------------------------------------

// writeRigsJson creates a rigs.json with the given rig names
// Uses object shape {"rigs": {"rig1": {}, "rig2": {}}} to match real town format
func writeRigsJson(t *testing.T, town string, rigs ...string) {
	t.Helper()
	// Create object with empty config for each rig (matches real town format)
	rigsObj := make(map[string]interface{})
	for _, rig := range rigs {
		rigsObj[rig] = map[string]interface{}{}
	}
	data := map[string]interface{}{"rigs": rigsObj}
	jsonData, err := json.Marshal(data)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(town, "rigs.json"), jsonData, 0o644); err != nil {
		t.Fatal(err)
	}
}

// writeTownJson creates the mayor/town.json a migrated town reads its rig
// list from: .registry.rigs, keys as an object, same shape writeRigsJson
// writes under .rigs (gt config migrate moved the registry there and retired
// rigs.json).
func writeTownJson(t *testing.T, town string, rigs ...string) {
	t.Helper()
	rigsObj := make(map[string]interface{})
	for _, rig := range rigs {
		rigsObj[rig] = map[string]interface{}{}
	}
	data := map[string]interface{}{
		"registry": map[string]interface{}{"rigs": rigsObj},
	}
	jsonData, err := json.Marshal(data)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Join(town, "mayor"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(town, "mayor", "town.json"), jsonData, 0o644); err != nil {
		t.Fatal(err)
	}
}

// runAllRigs invokes deploy.sh with --all-rigs instead of --rig
func (h *harness) runAllRigs(args ...string) (output string, exitCode int) {
	h.t.Helper()
	full := append([]string{filepath.Join(h.srcRoot, "deploy.sh"), "--all-rigs", "--town", h.town}, args...)
	cmd := exec.Command("bash", full...)
	cmd.Env = append(os.Environ(), h.extraEnvForRun()...)
	out, err := cmd.CombinedOutput()
	if err != nil {
		exitErr, ok := err.(*exec.ExitError)
		if !ok {
			h.t.Fatalf("run deploy.sh --all-rigs %v: %v\n%s", args, err, out)
		}
		return string(out), exitErr.ExitCode()
	}
	return string(out), 0
}

// extraEnvForRun returns environment variables to pass to deploy.sh
func (h *harness) extraEnvForRun() []string {
	// Override the rig name so the harness can track which rig is being deployed
	return []string{"GT_RIG_OVERRIDE=" + h.rig}
}

// TestDeployAllRigsMutuallyExclusiveWithRig tests that --rig and --all-rigs
// cannot be used together (usage error, exit 2, writes nothing)
func TestDeployAllRigsMutuallyExclusiveWithRig(t *testing.T) {
	town := t.TempDir()
	h := newHarnessAt(t, t.TempDir(), town)
	h.rig = "rig1"
	writeRigsJson(t, town, "rig1")

	out, code := h.run("--all-rigs")
	if code != 2 {
		t.Fatalf("deploy with both --rig and --all-rigs: exit %d, want 2\n%s", code, out)
	}
	if !strings.Contains(out, "usage error") {
		t.Fatalf("usage error message not shown:\n%s", out)
	}
	// Verify no files were written
	if _, err := os.Stat(filepath.Join(town, "rig1", "scripts", "om-gate.sh")); !os.IsNotExist(err) {
		t.Fatalf("target file was deployed despite usage error")
	}
	if _, err := os.Stat(filepath.Join(town, "rig1", ".gastown-harness-manifest.json")); !os.IsNotExist(err) {
		t.Fatalf("manifest was written despite usage error")
	}
}

// TestDeployAllRigsFreshInstall tests that --all-rigs deploys to all rigs
func TestDeployAllRigsFreshInstall(t *testing.T) {
	town := t.TempDir()
	h1 := newHarnessAt(t, t.TempDir(), town)
	h1.rig = "rig1"
	h2 := newHarnessAt(t, t.TempDir(), town)
	h2.rig = "rig2"

	// Create rigs.json
	writeRigsJson(t, town, "rig1", "rig2")

	// Deploy to rig1
	out, code := h1.run()
	if code != 0 {
		t.Fatalf("deploy rig1: exit %d, want 0\n%s", code, out)
	}

	// Deploy to rig2 using --all-rigs
	out, code = h1.runAllRigs()
	if code != 0 {
		t.Fatalf("deploy --all-rigs: exit %d, want 0\n%s", code, out)
	}
}

// TestDeployAllRigsRefusesWhenRigDirty tests that --all-rigs refuses if any rig is dirty
func TestDeployAllRigsRefusesWhenRigDirty(t *testing.T) {
	town := t.TempDir()
	h := newHarnessAt(t, t.TempDir(), town)
	h.rig = "rig1"

	// Create rigs.json with one rig
	writeRigsJson(t, town, "rig1")

	// Make the rig's target directory dirty (add untracked file)
	rigDir := filepath.Join(town, "rig1")
	if err := os.MkdirAll(rigDir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(rigDir, "scratch.txt"), []byte("wip\n"), 0o644); err != nil {
		t.Fatal(err)
	}

	// The deploy should refuse because the rig dir is dirty
	// Phase 1 guard checks target rigs for untracked content and refuses if found
	out, code := h.runAllRigs()
	if code != 2 {
		t.Fatalf("deploy --all-rigs with dirty target: exit %d, want 2\n%s", code, out)
	}
	// Verify nothing was deployed (no manifest, no target files)
	if _, err := os.Stat(filepath.Join(rigDir, "scripts", "om-gate.sh")); !os.IsNotExist(err) {
		t.Fatalf("target file was deployed despite dirty directory")
	}
	if _, err := os.Stat(filepath.Join(rigDir, ".gastown-harness-manifest.json")); !os.IsNotExist(err) {
		t.Fatalf("manifest was written despite dirty directory")
	}
}

// TestDeployAllRigsAllCleanDeploys tests that --all-rigs deploys to all clean rigs
func TestDeployAllRigsAllCleanDeploys(t *testing.T) {
	town := t.TempDir()
	h1 := newHarnessAt(t, t.TempDir(), town)
	h1.rig = "rig1"
	h2 := newHarnessAt(t, t.TempDir(), town)
	h2.rig = "rig2"

	// Create rigs.json
	writeRigsJson(t, town, "rig1", "rig2")

	// Deploy to both rigs using --all-rigs
	out, code := h1.runAllRigs()
	if code != 0 {
		t.Fatalf("deploy --all-rigs to clean rigs: exit %d, want 0\n%s", code, out)
	}

	// Verify both rigs were deployed to
	if _, err := os.Stat(h1.target(relOMGate)); err != nil {
		t.Fatalf("rig1 was not deployed: %v", err)
	}
	if _, err := os.Stat(h2.target(relOMGate)); err != nil {
		t.Fatalf("rig2 was not deployed: %v", err)
	}
}

// TestDeployAllRigsCheckReportsDriftOnly tests that --check --all-rigs reports drift without refusing
func TestDeployAllRigsCheckReportsDriftOnly(t *testing.T) {
	town := t.TempDir()
	h := newHarnessAt(t, t.TempDir(), town)
	h.rig = "rig1"

	// Create rigs.json
	writeRigsJson(t, town, "rig1")

	// Deploy first
	out, code := h.runAllRigs()
	if code != 0 {
		t.Fatalf("initial deploy: exit %d, want 0\n%s", code, out)
	}

	// Modify source to create drift
	appendLine(t, h.source("om-gate.sh"), "# upstream change")

	// --check should report drift (exit 1) but not refuse or write
	out, code = h.runAllRigs("--check")
	if code != 1 {
		t.Fatalf("--check on drifted rig: exit %d, want 1 (drift detected)\n%s", code, out)
	}
	if strings.Contains(out, "guard:") {
		t.Fatalf("--check hit a guard (should be read-only):\n%s", out)
	}
}

// TestDeployAllRigsPhase1RefusesAllOrNothing tests the two-phase split:
// phase 1 (preflight) checks all rigs, phase 2 (write) only runs if phase 1 passes
func TestDeployAllRigsPhase1RefusesAllOrNothing(t *testing.T) {
	town := t.TempDir()
	h1 := newHarnessAt(t, t.TempDir(), town)
	h1.rig = "rig1"
	h2 := newHarnessAt(t, t.TempDir(), town)
	h2.rig = "rig2"
	h3 := newHarnessAt(t, t.TempDir(), town)
	h3.rig = "rig3"

	// Create rigs.json with three rigs
	writeRigsJson(t, town, "rig1", "rig2", "rig3")

	// Deploy to rig1 and rig2 to establish clean state
	h1.run()
	h2.run()

	// Make rig3 dirty
	rig3Dir := filepath.Join(town, "rig3")
	if err := os.MkdirAll(rig3Dir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(rig3Dir, "scratch.txt"), []byte("wip\n"), 0o644); err != nil {
		t.Fatal(err)
	}

	// Record which manifests existed before runAllRigs (rig3 has none yet)
	manifestBefore := map[string]bool{}
	for _, rig := range []string{"rig1", "rig2", "rig3"} {
		manifestPath := filepath.Join(town, rig, ".gastown-harness-manifest.json")
		_, err := os.Stat(manifestPath)
		manifestBefore[manifestPath] = err == nil // true if existed before
	}

	// Phase 1 should refuse the whole run (exit 2) and write NOTHING
	// This verifies the atomicity invariant: no partial writes
	out, code := h1.runAllRigs()
	if code != 2 {
		t.Fatalf("phase 1 should have refused (exit 2), but got %d\n%s", code, out)
	}

	// Verify no NEW manifests were written for any rig (phase 2 never ran)
	for _, rig := range []string{"rig1", "rig2", "rig3"} {
		manifestPath := filepath.Join(town, rig, ".gastown-harness-manifest.json")
		_, err := os.Stat(manifestPath)
		existedAfter := err == nil
		if existedAfter && !manifestBefore[manifestPath] {
			t.Fatalf("manifest was written for %s despite phase 1 refusal", rig)
		}
	}
}

// TestDeployAllRigsTownJsonRegistry tests that --all-rigs reads the rig list
// from mayor/town.json's .registry.rigs when the town has no rigs.json — the
// layout `gt config migrate` left behind (om-b2e).
func TestDeployAllRigsTownJsonRegistry(t *testing.T) {
	town := t.TempDir()
	h1 := newHarnessAt(t, t.TempDir(), town)
	h1.rig = "rig1"
	h2 := newHarnessAt(t, t.TempDir(), town)
	h2.rig = "rig2"

	writeTownJson(t, town, "rig1", "rig2")

	out, code := h1.runAllRigs()
	if code != 0 {
		t.Fatalf("deploy --all-rigs from town.json: exit %d, want 0\n%s", code, out)
	}
	if !strings.Contains(out, filepath.Join(town, "mayor", "town.json")) {
		t.Fatalf("log did not name town.json as the rig list source:\n%s", out)
	}
	if _, err := os.Stat(h1.target(relOMGate)); err != nil {
		t.Fatalf("rig1 was not deployed: %v", err)
	}
	if _, err := os.Stat(h2.target(relOMGate)); err != nil {
		t.Fatalf("rig2 was not deployed: %v", err)
	}
}

// TestDeployAllRigsTownJsonWinsOverRigsJson tests the precedence when both
// registry files exist: town.json's .registry.rigs is authoritative and the
// rigs only it lists are the ones deployed to (om-b2e).
func TestDeployAllRigsTownJsonWinsOverRigsJson(t *testing.T) {
	town := t.TempDir()
	h := newHarnessAt(t, t.TempDir(), town)
	h.rig = "rig1"

	writeTownJson(t, town, "rig1", "rig2")
	writeRigsJson(t, town, "rig3")

	out, code := h.runAllRigs()
	if code != 0 {
		t.Fatalf("deploy --all-rigs with both registries: exit %d, want 0\n%s", code, out)
	}
	if !strings.Contains(out, filepath.Join(town, "mayor", "town.json")) {
		t.Fatalf("log did not name town.json as the winning source:\n%s", out)
	}
	if _, err := os.Stat(filepath.Join(town, "rig1", relOMGate)); err != nil {
		t.Fatalf("rig1 (listed in town.json) was not deployed: %v", err)
	}
	if _, err := os.Stat(filepath.Join(town, "rig2", relOMGate)); err != nil {
		t.Fatalf("rig2 (listed in town.json) was not deployed: %v", err)
	}
	if _, err := os.Stat(filepath.Join(town, "rig3", relOMGate)); !os.IsNotExist(err) {
		t.Fatalf("rig3 is listed only in the retired rigs.json but was deployed to")
	}
}

// TestDeployAllRigsNoRegistry tests that --all-rigs with neither registry file
// exits 2 and names both paths it looked for (om-b2e).
func TestDeployAllRigsNoRegistry(t *testing.T) {
	town := t.TempDir()
	h := newHarnessAt(t, t.TempDir(), town)

	out, code := h.runAllRigs()
	if code != 2 {
		t.Fatalf("deploy --all-rigs with no registry: exit %d, want 2\n%s", code, out)
	}
	if !strings.Contains(out, filepath.Join(town, "mayor", "town.json")) {
		t.Fatalf("error did not name mayor/town.json:\n%s", out)
	}
	if !strings.Contains(out, filepath.Join(town, "rigs.json")) {
		t.Fatalf("error did not name rigs.json:\n%s", out)
	}
}
