package config

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// The reviewer's backend is OPERATOR configuration, not repo configuration.
//
// It was repo configuration, and that is what made switching the reviewer's
// model expensive and dangerous: .om.json is sha-pinned by each Gas Town
// rig's harness manifest, so changing one word of argv meant editing every
// checked-out copy and re-stamping five rigs. The pressure that created led
// to the model being swapped in a wrapper script instead, which took the
// town's merge gate down. The repo still owns what good code looks like —
// rubric, threshold, context. The machine running the review owns which
// model performs it.
func TestLoad_RepoFileCannotSetBackend(t *testing.T) {
	userDir := t.TempDir()
	t.Setenv("XDG_CONFIG_HOME", userDir)
	if err := os.MkdirAll(filepath.Join(userDir, "om"), 0o755); err != nil {
		t.Fatalf("mkdir user config dir: %v", err)
	}
	writeFile(t, filepath.Join(userDir, "om", "config.json"), `{"backend": ["operator-choice", "-p"]}`)

	repoRoot := t.TempDir()
	writeFile(t, filepath.Join(repoRoot, RepoFileName), `{"backend": ["repo-choice", "-p"]}`)

	got, err := Load(repoRoot, Overrides{})
	if err != nil {
		t.Fatalf("Load() error = %v", err)
	}
	if got.Backend[0] != "operator-choice" {
		t.Errorf("Backend[0] = %q, want %q — the repo file must not override the operator's reviewer", got.Backend[0], "operator-choice")
	}
}

// A repo file that still carries a backend key must keep loading: every
// .om.json in the fleet has one today, and Load uses DisallowUnknownFields,
// so silently dropping the field from the schema would fail every review
// closed at once. It is ignored, and the operator is told where it went.
func TestLoad_RepoFileBackendIsIgnoredWithAWarning(t *testing.T) {
	t.Setenv("XDG_CONFIG_HOME", t.TempDir())
	repoRoot := t.TempDir()
	writeFile(t, filepath.Join(repoRoot, RepoFileName), `{"backend": ["repo-choice", "-p"], "threshold": 0.7}`)

	got, err := Load(repoRoot, Overrides{})
	if err != nil {
		t.Fatalf("Load() error = %v — a repo file carrying backend must still parse", err)
	}
	if got.Threshold != 0.7 {
		t.Errorf("Threshold = %v, want 0.7 — the rest of the repo file must still apply", got.Threshold)
	}
	var found string
	for _, w := range got.Warnings {
		if strings.Contains(w, "backend") {
			found = w
		}
	}
	if found == "" {
		t.Fatalf("Warnings = %v, want one naming the ignored backend key", got.Warnings)
	}
	if !strings.Contains(found, RepoFileName) {
		t.Errorf("warning %q does not name %s, so the operator cannot find the file to clean up", found, RepoFileName)
	}
}

// With no operator config present the default backend stands, rather than a
// repo file silently deciding which model reviews its own code.
func TestLoad_RepoBackendDoesNotLeakWhenNoUserConfig(t *testing.T) {
	t.Setenv("XDG_CONFIG_HOME", t.TempDir())
	repoRoot := t.TempDir()
	writeFile(t, filepath.Join(repoRoot, RepoFileName), `{"backend": ["repo-choice", "-p"]}`)

	got, err := Load(repoRoot, Overrides{})
	if err != nil {
		t.Fatalf("Load() error = %v", err)
	}
	if got.Backend[0] == "repo-choice" {
		t.Errorf("Backend[0] = %q — the repo file set the reviewer despite no operator config", got.Backend[0])
	}
	if got.Backend[0] != Default().Backend[0] {
		t.Errorf("Backend[0] = %q, want the default %q", got.Backend[0], Default().Backend[0])
	}
}

// An unresolvable operator config path must not read as "no user config":
// that source is the only place the reviewer is named, so its failure path
// would otherwise emit the same value as its success path.
func TestLoad_UnresolvableUserConfigWarnsRatherThanPassingSilently(t *testing.T) {
	t.Setenv("XDG_CONFIG_HOME", "")
	t.Setenv("HOME", "")

	got, err := Load(t.TempDir(), Overrides{})
	if err != nil {
		t.Fatalf("Load() error = %v, want it to still load where there is no HOME", err)
	}
	var found bool
	for _, w := range got.Warnings {
		if strings.Contains(w, "reviewer") {
			found = true
		}
	}
	if !found {
		t.Errorf("Warnings = %v, want one saying the reviewer fell back to the built-in default", got.Warnings)
	}
}
