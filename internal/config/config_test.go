package config

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/sloanahrens/organic-mechanic/internal/verdict"
)

// writeFile writes content at path, creating parent directories.
func writeFile(t *testing.T, path, content string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(content), 0o644); err != nil {
		t.Fatal(err)
	}
}

func ptr[T any](v T) *T { return &v }

func TestDefaultRubricContainsFailOpenBranch(t *testing.T) {
	cfg := Default()
	var found *Criterion
	for i, cr := range cfg.Rubric {
		if cr.Name == "fail-open-branch" {
			found = &cfg.Rubric[i]
		}
	}
	if found == nil {
		t.Fatalf("Default().Rubric = %+v, want it to contain \"fail-open-branch\"", cfg.Rubric)
	}
	if found.Weight <= 0 {
		t.Errorf("fail-open-branch weight = %v, want positive", found.Weight)
	}
	if found.Guidance == "" {
		t.Errorf("fail-open-branch guidance is empty, want it to explain the criterion")
	}
}

// TestDefaultRubricContainsAlarmingBranch pins the alarming-branch criterion
// (gt-07mfu) into DefaultRubric: a check, guard, probe or alarm is not accepted
// unless a test drives its failing branch, so the defect class fires on every
// merge instead of having to be remembered by each reviewer. The guidance is
// pinned byte for byte because it defines what the criterion covers.
func TestDefaultRubricContainsAlarmingBranch(t *testing.T) {
	const wantGuidance = "Any check, guard, probe or alarm needs a test that drives " +
		"its failing branch and asserts the alarm is observable: coverage " +
		"of the passing path is not evidence, and a check whose failure is " +
		"indistinguishable from its success is not a check. Scope is code " +
		"whose purpose is to detect or report a condition — doctor checks, " +
		"gates, probes, alarms, escalation paths, liveness tests, and the " +
		"counters feeding them; a change reporting no verdict is out of " +
		"scope, so this is not a coverage mandate. Can this check's failing " +
		"branch produce the same value as its succeeding branch? If so it " +
		"is not shippable; if you cannot tell, the test that answers it is " +
		"missing. Rejected example: a doctor check returning OK when its " +
		"probe cannot run, tested only on the healthy verdict — a broken " +
		"probe reads exactly like a clean town. A confirmed finding blocks " +
		"on its own; name the missing assertion."

	cfg := Default()
	var found *Criterion
	for i, cr := range cfg.Rubric {
		if cr.Name == "alarming-branch" {
			found = &cfg.Rubric[i]
		}
	}
	if found == nil {
		t.Fatalf("Default().Rubric = %+v, want it to contain \"alarming-branch\"", cfg.Rubric)
	}
	if found.Weight != 3 {
		t.Errorf("alarming-branch weight = %v, want exactly 3 — it is the highest-weighted default criterion, so a drift upward or downward changes how much one finding moves a score", found.Weight)
	}
	if found.Guidance != wantGuidance {
		t.Errorf("alarming-branch guidance = %q, want %q", found.Guidance, wantGuidance)
	}
}

// TestDefaultBackendNeverBypassesPermissions pins the om-y5j fix: the
// default backend argv must never contain bypassPermissions (which grants
// an untrusted diff's injected instructions unrestricted tool access), and
// must instead confine the reviewer to a read-only tool allowlist, with
// --restricted so the untrusted checkout's own project/local settings can
// never grant permissions or declare hooks the reviewer would run, and no
// hanging fallback for anything the allowlist doesn't cover.
func TestDefaultBackendNeverBypassesPermissions(t *testing.T) {
	argv := Default().Backend
	for _, arg := range argv {
		if strings.Contains(arg, "bypassPermissions") {
			t.Fatalf("Default().Backend = %v, must never contain bypassPermissions", argv)
		}
	}

	want := map[string]string{
		"--tools":              "Read,Grep,Glob",
		"--permission-prompts": "none",
	}
	for flag, wantVal := range want {
		gotVal := ""
		found := false
		for i, arg := range argv {
			if arg == flag && i+1 < len(argv) {
				gotVal = argv[i+1]
				found = true
				break
			}
		}
		if !found {
			t.Errorf("Default().Backend = %v, want it to include %s", argv, flag)
			continue
		}
		if gotVal != wantVal {
			t.Errorf("Default().Backend %s = %q, want %q", flag, gotVal, wantVal)
		}
	}

	hasFlag := func(name string) bool {
		return slices.Contains(argv, name)
	}
	if !hasFlag("-p") {
		t.Errorf("Default().Backend = %v, want -p so --permission-prompts applies (it is print-mode-only)", argv)
	}
	if !hasFlag("--restricted") {
		t.Errorf("Default().Backend = %v, want --restricted so the untrusted checkout's project/local settings never load and bypassPermissions is refused", argv)
	}

	hasStrictMCP := false
	for _, arg := range argv {
		if arg == "--strict-mcp-config" {
			hasStrictMCP = true
		}
		if arg == "--mcp-config" {
			t.Errorf("Default().Backend = %v, must not configure any MCP server", argv)
		}
	}
	if !hasStrictMCP {
		t.Errorf("Default().Backend = %v, want --strict-mcp-config so no MCP tool ever loads", argv)
	}
}

func TestValidateWarnsWhenRubricOmitsFailOpenBranch(t *testing.T) {
	repoRoot := t.TempDir()
	writeFile(t, filepath.Join(repoRoot, RepoFileName), `{"rubric": [{"name": "correctness", "weight": 2}]}`)

	got, err := Load(repoRoot, Overrides{})
	if err != nil {
		t.Fatalf("Load() error = %v, want success — a missing fail-open-branch criterion warns, it does not fail", err)
	}
	found := false
	for _, w := range got.Warnings {
		if strings.Contains(w, "fail-open-branch") {
			found = true
		}
	}
	if !found {
		t.Fatalf("Load() Warnings = %v, want one mentioning \"fail-open-branch\"", got.Warnings)
	}
}

func TestValidateNoWarningWhenRubricIncludesFailOpenBranch(t *testing.T) {
	// Isolate the user config: without this the test reads the developer's
	// own ~/.config/om/config.json, whose backend (and so any warning about
	// it) is no part of what this test is asserting.
	t.Setenv("XDG_CONFIG_HOME", t.TempDir())
	repoRoot := t.TempDir()
	// The rubric names only fail-open-branch, so the independent
	// alarming-branch warning is expected; what this test asserts is that
	// naming fail-open-branch never warns about fail-open-branch.
	writeFile(t, filepath.Join(repoRoot, RepoFileName), `{"rubric": [{"name": "fail-open-branch", "weight": 3}]}`)

	got, err := Load(repoRoot, Overrides{})
	if err != nil {
		t.Fatalf("Load() error = %v", err)
	}
	for _, w := range got.Warnings {
		if strings.Contains(w, "fail-open-branch") {
			t.Errorf("Load() Warnings = %v, want none mentioning \"fail-open-branch\"", got.Warnings)
		}
	}
}

// TestValidateWarnsWhenRubricOmitsAlarmingBranch mirrors the fail-open-branch
// warning (om-5x3): a repo's own rubric replaces DefaultRubric wholesale, so a
// rubric that never names alarming-branch silently drops the highest-weighted
// criterion. The two omissions are independent, so a rubric naming neither
// criterion warns about both.
func TestValidateWarnsWhenRubricOmitsAlarmingBranch(t *testing.T) {
	t.Setenv("XDG_CONFIG_HOME", t.TempDir())
	repoRoot := t.TempDir()
	writeFile(t, filepath.Join(repoRoot, RepoFileName), `{"rubric": [{"name": "correctness", "weight": 2}]}`)

	got, err := Load(repoRoot, Overrides{})
	if err != nil {
		t.Fatalf("Load() error = %v, want success — a missing alarming-branch criterion warns, it does not fail", err)
	}
	var hasAlarming, hasFailOpen bool
	for _, w := range got.Warnings {
		if strings.Contains(w, "alarming-branch") {
			hasAlarming = true
		}
		if strings.Contains(w, "fail-open-branch") {
			hasFailOpen = true
		}
	}
	if !hasAlarming {
		t.Errorf("Load() Warnings = %v, want one mentioning \"alarming-branch\"", got.Warnings)
	}
	if !hasFailOpen {
		t.Errorf("Load() Warnings = %v, want one mentioning \"fail-open-branch\" — the two omissions are independent", got.Warnings)
	}
}

func TestValidateNoWarningWhenRubricIncludesAlarmingBranch(t *testing.T) {
	t.Setenv("XDG_CONFIG_HOME", t.TempDir())
	repoRoot := t.TempDir()
	// Both default criteria are named, so nothing is omitted and the rubric
	// loads clean.
	writeFile(t, filepath.Join(repoRoot, RepoFileName), `{"rubric": [{"name": "fail-open-branch", "weight": 3}, {"name": "alarming-branch", "weight": 3}]}`)

	got, err := Load(repoRoot, Overrides{})
	if err != nil {
		t.Fatalf("Load() error = %v", err)
	}
	if len(got.Warnings) != 0 {
		t.Errorf("Load() Warnings = %v, want none", got.Warnings)
	}
}

// TestLoadHardensClaudeBackendOverrides pins om-4ne: `backend` replaces the
// default argv wholesale, so an override that exists to pick a different
// model or add a flag — every rig routing the reviewer through a wrapper,
// e.g. gastown's ["/path/claude-deepseek-pro", "-p"] — also discarded the
// read-only confinement, leaving the reviewer its CLI's default tool set
// over the untrusted checkout. The pre-existing entries keep their order and
// values; the confinement is what gets appended.
func TestLoadHardensClaudeBackendOverrides(t *testing.T) {
	confinement := []string{"--tools", "Read,Grep,Glob", "--restricted", "--strict-mcp-config", "--permission-prompts", "none"}
	tests := []struct {
		name        string
		userFile    string
		overrides   Overrides
		wantBackend []string
		wantWarn    bool
	}{
		{
			name:        "wrapper backend keeps -p and gains the confinement",
			userFile:    `{"backend": ["/Users/example/.local/bin/claude-deepseek-pro", "-p"]}`,
			wantBackend: append([]string{"/Users/example/.local/bin/claude-deepseek-pro", "-p"}, confinement...),
			wantWarn:    true,
		},
		{
			name:        "bare claude backend gains the confinement",
			userFile:    `{"backend": ["claude"]}`,
			wantBackend: append([]string{"claude"}, confinement...),
			wantWarn:    true,
		},
		{
			name:        "flag override is hardened too",
			overrides:   Overrides{Backend: []string{"claude", "-p"}},
			wantBackend: append([]string{"claude", "-p"}, confinement...),
			wantWarn:    true,
		},
		{
			name:        "an explicit allowlist keeps its own value",
			userFile:    `{"backend": ["claude", "-p", "--tools", "Bash"]}`,
			wantBackend: []string{"claude", "-p", "--tools", "Bash", "--restricted", "--strict-mcp-config", "--permission-prompts", "none"},
			wantWarn:    true,
		},
		{
			name:        "the --flag=value form counts as carrying the flag",
			userFile:    `{"backend": ["claude", "-p", "--tools=Read"]}`,
			wantBackend: []string{"claude", "-p", "--tools=Read", "--restricted", "--strict-mcp-config", "--permission-prompts", "none"},
			wantWarn:    true,
		},
		{
			name:        "an already confined backend is left alone",
			userFile:    `{"backend": ["claude", "-p", "--tools", "Read,Grep,Glob", "--restricted", "--strict-mcp-config", "--permission-prompts", "none"]}`,
			wantBackend: []string{"claude", "-p", "--tools", "Read,Grep,Glob", "--restricted", "--strict-mcp-config", "--permission-prompts", "none"},
		},
		{
			name:        "a gt daemon claude-exec wrapper gains the confinement after its --",
			userFile:    `{"backend": ["gt", "daemon", "claude-exec", "--om-token-file", "/p", "--", "-p", "--model", "haiku"]}`,
			wantBackend: append([]string{"gt", "daemon", "claude-exec", "--om-token-file", "/p", "--", "-p", "--model", "haiku"}, confinement...),
			wantWarn:    true,
		},
		{
			name:        "a non-claude backend is left alone",
			userFile:    `{"backend": ["ollama", "run", "llama3"]}`,
			wantBackend: []string{"ollama", "run", "llama3"},
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			userDir := t.TempDir()
			t.Setenv("XDG_CONFIG_HOME", userDir)
			repoRoot := t.TempDir()
			if tt.userFile != "" {
				writeFile(t, filepath.Join(userDir, "om", "config.json"), tt.userFile)
			}

			got, err := Load(repoRoot, tt.overrides)
			if err != nil {
				t.Fatalf("Load() error = %v", err)
			}
			if !slices.Equal(got.Backend, tt.wantBackend) {
				t.Fatalf("Load() Backend = %v, want %v", got.Backend, tt.wantBackend)
			}
			warned := slices.ContainsFunc(got.Warnings, func(w string) bool { return strings.Contains(w, "confinement") })
			if warned != tt.wantWarn {
				t.Errorf("Load() Warnings = %v, want a confinement warning: %v", got.Warnings, tt.wantWarn)
			}
		})
	}
}

// TestHardenBackendLeavesNonClaudeBackendsAlone guards the agent-agnostic
// contract (docs/spec.md): any model behind any CLI is one config entry, so
// the claude CLI's confinement flags must never be appended to a backend
// that does not speak them.
func TestHardenBackendLeavesNonClaudeBackendsAlone(t *testing.T) {
	for _, argv := range [][]string{
		nil,
		{"ollama", "run", "llama3"},
		{"/usr/local/bin/deepseek-review", "-p"},
	} {
		if got := HardenBackend(argv); !slices.Equal(got, argv) {
			t.Errorf("HardenBackend(%v) = %v, want it unchanged", argv, got)
		}
		if ClaudeBackendUnconfined(argv) {
			t.Errorf("ClaudeBackendUnconfined(%v) = true, want false for a non-claude backend", argv)
		}
	}
}

// TestHardenBackendClaudeLikeBackends guards the om-i0p fix: backends with
// "claude" as part of their name (without a delimiter) must still be
// recognized as claude backends and hardened, not left unconfined.
func TestHardenBackendClaudeLikeBackends(t *testing.T) {
	// These should all be recognized as claude backends (and hardened)
	for _, argv := range [][]string{
		{"claude"},
		{"/path/to/claude"},
		{"/path/to/claude-deepseek-pro"},
		{"claude-code"},
		{"my-claude-wrapper"},
		{"deepseek-claude"},
		{"myclaude"},      // undelimited: regression case
		{"claudecode"},    // undelimited: regression case
		{"claudewrapper"}, // undelimited: regression case
		{"claudex"},       // undelimited: regression case
	} {
		if !isClaudeBackend(argv) {
			t.Errorf("isClaudeBackend(%v) = false, want true", argv)
		}
		if !ClaudeBackendUnconfined(argv) {
			t.Errorf("ClaudeBackendUnconfined(%v) = false, want true (unhardened)", argv)
		}
		hardened := HardenBackend(argv)
		if !slices.Contains(hardened, "--tools") {
			t.Errorf("HardenBackend(%v) = %v, want --tools in result", argv, hardened)
		}
	}

	// These should NOT be recognized as claude backends
	for _, argv := range [][]string{
		{"non-claude-thing"},
		{"pre-claude"},
	} {
		if isClaudeBackend(argv) {
			t.Errorf("isClaudeBackend(%v) = true, want false", argv)
		}
		if ClaudeBackendUnconfined(argv) {
			t.Errorf("ClaudeBackendUnconfined(%v) = true, want false", argv)
		}
		if got := HardenBackend(argv); !slices.Equal(got, argv) {
			t.Errorf("HardenBackend(%v) = %v, want it unchanged", argv, got)
		}
	}
}

// TestHardenBackendSubcommandWrapper pins the claude-exec wrapper shape: the
// gastown daemon runs its reviewer as `gt daemon claude-exec ... -- -p ...`,
// where argv[0] is gt, so the program's name alone never says claude. The
// flags are appended at the end of the argv, after the `--`, so they reach
// the claude CLI. An argv whose later element only contains the text
// claude-exec, or that is some other gt subcommand, is left unchanged.
func TestHardenBackendSubcommandWrapper(t *testing.T) {
	pod := []string{"gt", "daemon", "claude-exec", "--om-token-file", "/p"}
	confinement := []string{"--tools", "Read,Grep,Glob", "--restricted", "--strict-mcp-config", "--permission-prompts", "none"}
	tests := []struct {
		name        string
		argv        []string
		wantBackend []string
		unconfined  bool // ClaudeBackendUnconfined before hardening
	}{
		{"pod argv gains the flags after --", append(slices.Clone(pod), "--", "-p", "--model", "haiku"), append(slices.Clone(pod), "--", "-p", "--model", "haiku", "--tools", "Read,Grep,Glob", "--restricted", "--strict-mcp-config", "--permission-prompts", "none"), true},
		{"claude-exec argv with no -- gains the flags", pod, append(slices.Clone(pod), confinement...), true},
		{"other gt subcommand is left alone", []string{"gt", "daemon", "status"}, []string{"gt", "daemon", "status"}, false},
		{"element that only contains claude-exec is left alone", []string{"gt", "daemon", "status", "--note=claude-exec"}, []string{"gt", "daemon", "status", "--note=claude-exec"}, false},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if got := ClaudeBackendUnconfined(tt.argv); got != tt.unconfined {
				t.Errorf("ClaudeBackendUnconfined(%v) = %v, want %v before hardening", tt.argv, got, tt.unconfined)
			}
			hardened := HardenBackend(tt.argv)
			if !slices.Equal(hardened, tt.wantBackend) {
				t.Errorf("HardenBackend(%v) = %v, want %v", tt.argv, hardened, tt.wantBackend)
			}
			if ClaudeBackendUnconfined(hardened) {
				t.Errorf("ClaudeBackendUnconfined(%v) = true, want false after hardening", hardened)
			}
		})
	}
}

// TestHardenBackendEnvPrefix pins the `env NAME=value claude ...` form that
// operators use for credentials (docs/spec.md): env execs claude with the
// rest of argv, so the flags appended at the end reach it. A program that is
// not a claude CLI, or no program, is left unchanged.
func TestHardenBackendEnvPrefix(t *testing.T) {
	t.Parallel()
	confinement := []string{"--restricted", "--strict-mcp-config", "--permission-prompts", "none"}
	tests := []struct {
		name        string
		argv        []string
		wantBackend []string
		unconfined  bool // ClaudeBackendUnconfined before hardening
	}{
		{"env assignment before claude gains the four flags", []string{"env", "K=v", "claude", "-p"}, []string{"env", "K=v", "claude", "-p", "--tools", "Read,Grep,Glob", "--restricted", "--strict-mcp-config", "--permission-prompts", "none"}, true},
		{"two assignments before a wrapper gain the four flags", []string{"env", "K=v", "A=b", "/path/claude-deepseek-pro", "-p"}, []string{"env", "K=v", "A=b", "/path/claude-deepseek-pro", "-p", "--tools", "Read,Grep,Glob", "--restricted", "--strict-mcp-config", "--permission-prompts", "none"}, true},
		{"env claude keeps its own --tools and gains the other three", []string{"env", "K=v", "claude", "-p", "--tools", "Read"}, append([]string{"env", "K=v", "claude", "-p", "--tools", "Read"}, confinement...), false},
		{"env running a non-claude program is left alone", []string{"env", "K=v", "ollama", "run", "x"}, []string{"env", "K=v", "ollama", "run", "x"}, false},
		{"env alone is left alone", []string{"env"}, []string{"env"}, false},
		{"env with only an assignment is left alone", []string{"env", "K=v"}, []string{"env", "K=v"}, false},
		// Not recognised: -u takes a value, and K reads as the program.
		{"env option that takes a value is not recognised", []string{"env", "-u", "K", "claude", "-p"}, []string{"env", "-u", "K", "claude", "-p"}, false},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			if got := ClaudeBackendUnconfined(tt.argv); got != tt.unconfined {
				t.Errorf("ClaudeBackendUnconfined(%v) = %v, want %v before hardening", tt.argv, got, tt.unconfined)
			}
			hardened := HardenBackend(tt.argv)
			if !slices.Equal(hardened, tt.wantBackend) {
				t.Errorf("HardenBackend(%v) = %v, want %v", tt.argv, hardened, tt.wantBackend)
			}
			if ClaudeBackendUnconfined(hardened) {
				t.Errorf("ClaudeBackendUnconfined(%v) = true, want false after hardening", hardened)
			}
		})
	}
}

// TestHardenBackendIsIdempotent: Load hardens, and the executor's guard
// re-checks the result, so applying it twice must not append the flags
// twice.
func TestHardenBackendIsIdempotent(t *testing.T) {
	argv := []string{"/Users/example/.local/bin/claude-deepseek-pro", "-p"}
	once := HardenBackend(argv)
	twice := HardenBackend(once)
	if !slices.Equal(twice, once) {
		t.Errorf("HardenBackend(HardenBackend(argv)) = %v, want %v", twice, once)
	}
	if ClaudeBackendUnconfined(once) {
		t.Errorf("ClaudeBackendUnconfined(%v) = true, want false after hardening", once)
	}
	// The caller's slice must not be written through: Load assigns the
	// result back, but a caller comparing before/after would otherwise see
	// the original change under it.
	if len(argv) != 2 {
		t.Errorf("HardenBackend mutated its argument: %v", argv)
	}
}

func TestClaudeBackendUnconfined(t *testing.T) {
	tests := []struct {
		name string
		argv []string
		want bool
	}{
		{"empty argv", nil, false},
		{"bare claude with no allowlist", []string{"claude", "-p"}, true},
		{"wrapper with no allowlist", []string{"/x/claude-deepseek-pro", "-p"}, true},
		{"claude-like directory name is judged by the base name", []string{"/opt/claude/bin/other"}, false},
		{"uppercase program name", []string{"/x/Claude"}, true},
		{"allowlist present", []string{"claude", "-p", "--tools", "Read,Grep,Glob"}, false},
		{"allowlist present in --flag=value form", []string{"claude", "-p", "--tools=Read"}, false},
		{"non-claude backend", []string{"ollama", "run", "llama3"}, false},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if got := ClaudeBackendUnconfined(tt.argv); got != tt.want {
				t.Errorf("ClaudeBackendUnconfined(%v) = %v, want %v", tt.argv, got, tt.want)
			}
		})
	}
}

func TestLoadPrecedence(t *testing.T) {
	tests := []struct {
		name           string
		userFile       string            // empty = no file
		repoFile       string            // empty = no file
		repoExtraFiles map[string]string // path relative to repoRoot -> content
		overrides      Overrides
		want           Config
		wantErr        string // substring; empty = expect success
	}{
		{
			name: "no files no flags yields defaults",
			want: Config{
				Rubric:    DefaultRubric,
				Threshold: verdict.DefaultThreshold,
				Backend:   []string{"claude", "-p", "--tools", "Read,Grep,Glob", "--restricted", "--strict-mcp-config", "--permission-prompts", "none"},
				Depth:     DepthStandard,
			},
		},
		{
			name:     "user file overrides defaults",
			userFile: `{"threshold": 0.8, "depth": "deep", "backend": ["mymodel", "--review"]}`,
			want: Config{
				Rubric:    DefaultRubric,
				Threshold: 0.8,
				Backend:   []string{"mymodel", "--review"},
				Depth:     DepthDeep,
			},
		},
		{
			name:     "repo file overrides defaults",
			repoFile: `{"threshold": 0.75, "rubric": [{"name": "correctness", "weight": 2}]}`,
			want: Config{
				Rubric:    []Criterion{{Name: "correctness", Weight: 2}},
				Threshold: 0.75,
				Backend:   []string{"claude", "-p", "--tools", "Read,Grep,Glob", "--restricted", "--strict-mcp-config", "--permission-prompts", "none"},
				Depth:     DepthStandard,
			},
		},
		{
			name:     "repo file overrides user file",
			userFile: `{"threshold": 0.8, "depth": "deep"}`,
			repoFile: `{"threshold": 0.5, "depth": "quick"}`,
			want: Config{
				Rubric:    DefaultRubric,
				Threshold: 0.5,
				Backend:   []string{"claude", "-p", "--tools", "Read,Grep,Glob", "--restricted", "--strict-mcp-config", "--permission-prompts", "none"},
				Depth:     DepthQuick,
			},
		},
		{
			name:     "flags override both files",
			userFile: `{"threshold": 0.8}`,
			repoFile: `{"threshold": 0.5, "depth": "quick", "backend": ["repo-model"]}`,
			overrides: Overrides{
				Threshold: ptr(0.9),
				Depth:     ptr(DepthDeep),
				Backend:   []string{"flag-model", "-x"},
			},
			want: Config{
				Rubric:    DefaultRubric,
				Threshold: 0.9,
				Backend:   []string{"flag-model", "-x"},
				Depth:     DepthDeep,
			},
		},
		{
			name:     "partial sources merge per field",
			userFile: `{"threshold": 0.7}`,
			repoFile: `{"depth": "deep"}`,
			want: Config{
				Rubric:    DefaultRubric,
				Threshold: 0.7,
				Backend:   []string{"claude", "-p", "--tools", "Read,Grep,Glob", "--restricted", "--strict-mcp-config", "--permission-prompts", "none"},
				Depth:     DepthDeep,
			},
		},
		{
			name:     "repo zero threshold beats user nonzero",
			userFile: `{"threshold": 0.8}`,
			repoFile: `{"threshold": 0.0}`,
			want: Config{
				Rubric:    DefaultRubric,
				Threshold: 0,
				Backend:   []string{"claude", "-p", "--tools", "Read,Grep,Glob", "--restricted", "--strict-mcp-config", "--permission-prompts", "none"},
				Depth:     DepthStandard,
			},
		},
		{
			name:      "flag threshold alone over defaults",
			overrides: Overrides{Threshold: ptr(0.33)},
			want: Config{
				Rubric:    DefaultRubric,
				Threshold: 0.33,
				Backend:   []string{"claude", "-p", "--tools", "Read,Grep,Glob", "--restricted", "--strict-mcp-config", "--permission-prompts", "none"},
				Depth:     DepthStandard,
			},
		},
		{
			name:     "rubric guidance passes through",
			repoFile: `{"rubric": [{"name": "security", "weight": 1.5, "guidance": "check input handling"}]}`,
			want: Config{
				Rubric:    []Criterion{{Name: "security", Weight: 1.5, Guidance: "check input handling"}},
				Threshold: verdict.DefaultThreshold,
				Backend:   []string{"claude", "-p", "--tools", "Read,Grep,Glob", "--restricted", "--strict-mcp-config", "--permission-prompts", "none"},
				Depth:     DepthStandard,
			},
		},
		{
			name:     "repo file timeout overrides default",
			repoFile: `{"timeout": 30}`,
			want: Config{
				Rubric:         DefaultRubric,
				Threshold:      verdict.DefaultThreshold,
				Backend:        []string{"claude", "-p", "--tools", "Read,Grep,Glob", "--restricted", "--strict-mcp-config", "--permission-prompts", "none"},
				Depth:          DepthStandard,
				TimeoutSeconds: 30,
			},
		},
		{
			name:      "flag timeout overrides file timeout",
			repoFile:  `{"timeout": 30}`,
			overrides: Overrides{Timeout: ptr(7)},
			want: Config{
				Rubric:         DefaultRubric,
				Threshold:      verdict.DefaultThreshold,
				Backend:        []string{"claude", "-p", "--tools", "Read,Grep,Glob", "--restricted", "--strict-mcp-config", "--permission-prompts", "none"},
				Depth:          DepthStandard,
				TimeoutSeconds: 7,
			},
		},
		{
			name:     "repo file sets inline context",
			repoFile: `{"context": "Watch for the legacy auth path."}`,
			want: Config{
				Rubric:    DefaultRubric,
				Context:   "Watch for the legacy auth path.",
				Threshold: verdict.DefaultThreshold,
				Backend:   []string{"claude", "-p", "--tools", "Read,Grep,Glob", "--restricted", "--strict-mcp-config", "--permission-prompts", "none"},
				Depth:     DepthStandard,
			},
		},
		{
			name:     "repo file context overrides user file context",
			userFile: `{"context": "user context"}`,
			repoFile: `{"context": "repo context"}`,
			want: Config{
				Rubric:    DefaultRubric,
				Context:   "repo context",
				Threshold: verdict.DefaultThreshold,
				Backend:   []string{"claude", "-p", "--tools", "Read,Grep,Glob", "--restricted", "--strict-mcp-config", "--permission-prompts", "none"},
				Depth:     DepthStandard,
			},
		},
		{
			name:     "repo file context_file reads referenced file",
			repoFile: `{"context_file": "docs/REVIEW-CONTEXT.md"}`,
			repoExtraFiles: map[string]string{
				"docs/REVIEW-CONTEXT.md": "Focus on backward compatibility.\n",
			},
			want: Config{
				Rubric:    DefaultRubric,
				Context:   "Focus on backward compatibility.\n",
				Threshold: verdict.DefaultThreshold,
				Backend:   []string{"claude", "-p", "--tools", "Read,Grep,Glob", "--restricted", "--strict-mcp-config", "--permission-prompts", "none"},
				Depth:     DepthStandard,
			},
		},
		{
			name:     "user file context_file resolves relative to repo root",
			userFile: `{"context_file": "notes/context.md"}`,
			repoExtraFiles: map[string]string{
				"notes/context.md": "From user config, resolved against repo root.\n",
			},
			want: Config{
				Rubric:    DefaultRubric,
				Context:   "From user config, resolved against repo root.\n",
				Threshold: verdict.DefaultThreshold,
				Backend:   []string{"claude", "-p", "--tools", "Read,Grep,Glob", "--restricted", "--strict-mcp-config", "--permission-prompts", "none"},
				Depth:     DepthStandard,
			},
		},
		{
			name:     "repo file context_file overrides user file context",
			userFile: `{"context": "user inline context"}`,
			repoFile: `{"context_file": "docs/REVIEW-CONTEXT.md"}`,
			repoExtraFiles: map[string]string{
				"docs/REVIEW-CONTEXT.md": "repo file context",
			},
			want: Config{
				Rubric:    DefaultRubric,
				Context:   "repo file context",
				Threshold: verdict.DefaultThreshold,
				Backend:   []string{"claude", "-p", "--tools", "Read,Grep,Glob", "--restricted", "--strict-mcp-config", "--permission-prompts", "none"},
				Depth:     DepthStandard,
			},
		},
		{
			name:     "missing context_file errors loudly",
			repoFile: `{"context_file": "docs/does-not-exist.md"}`,
			wantErr:  "read context_file",
		},
		{
			name:     "repo file inline context overrides user file's missing context_file",
			userFile: `{"context_file": "notes/does-not-exist-here.md"}`,
			repoFile: `{"context": "repo context wins"}`,
			want: Config{
				Rubric:    DefaultRubric,
				Context:   "repo context wins",
				Threshold: verdict.DefaultThreshold,
				Backend:   []string{"claude", "-p", "--tools", "Read,Grep,Glob", "--restricted", "--strict-mcp-config", "--permission-prompts", "none"},
				Depth:     DepthStandard,
			},
		},
		{
			name:     "repo file context_file overrides user file's missing context_file",
			userFile: `{"context_file": "notes/does-not-exist-here.md"}`,
			repoFile: `{"context_file": "docs/REVIEW-CONTEXT.md"}`,
			repoExtraFiles: map[string]string{
				"docs/REVIEW-CONTEXT.md": "repo context_file wins",
			},
			want: Config{
				Rubric:    DefaultRubric,
				Context:   "repo context_file wins",
				Threshold: verdict.DefaultThreshold,
				Backend:   []string{"claude", "-p", "--tools", "Read,Grep,Glob", "--restricted", "--strict-mcp-config", "--permission-prompts", "none"},
				Depth:     DepthStandard,
			},
		},
		{
			name:     "context and context_file together errors",
			repoFile: `{"context": "inline", "context_file": "docs/REVIEW-CONTEXT.md"}`,
			wantErr:  "cannot set both context and context_file",
		},
		{
			name:     "malformed repo file errors",
			repoFile: `{not json`,
			wantErr:  "config: parse",
		},
		{
			name:     "malformed user file errors",
			userFile: `[]`,
			wantErr:  "config: parse",
		},
		{
			name:     "unknown field errors",
			repoFile: `{"treshold": 0.9}`,
			wantErr:  "unknown field",
		},
		{
			name:     "threshold out of range errors",
			repoFile: `{"threshold": 1.5}`,
			wantErr:  "out of range",
		},
		{
			name:     "invalid depth errors",
			repoFile: `{"depth": "exhaustive"}`,
			wantErr:  `depth "exhaustive"`,
		},
		{
			name:     "empty backend errors",
			userFile: `{"backend": []}`,
			wantErr:  "backend command",
		},
		{
			name:     "rubric criterion without name errors",
			repoFile: `{"rubric": [{"weight": 1}]}`,
			wantErr:  "name is required",
		},
		{
			name:     "rubric criterion with zero weight errors",
			repoFile: `{"rubric": [{"name": "style", "weight": 0}]}`,
			wantErr:  "weight",
		},
		{
			name:      "invalid flag value errors",
			overrides: Overrides{Depth: ptr(Depth("casual"))},
			wantErr:   `depth "casual"`,
		},
		{
			name:     "zero timeout errors",
			repoFile: `{"timeout": 0}`,
			wantErr:  "timeout 0",
		},
		{
			name:      "negative flag timeout errors",
			overrides: Overrides{Timeout: ptr(-5)},
			wantErr:   "timeout -5",
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			userDir := t.TempDir()
			repoRoot := t.TempDir()
			t.Setenv("XDG_CONFIG_HOME", userDir)
			if tt.userFile != "" {
				writeFile(t, filepath.Join(userDir, "om", "config.json"), tt.userFile)
			}
			if tt.repoFile != "" {
				writeFile(t, filepath.Join(repoRoot, RepoFileName), tt.repoFile)
			}
			for path, content := range tt.repoExtraFiles {
				writeFile(t, filepath.Join(repoRoot, path), content)
			}

			got, err := Load(repoRoot, tt.overrides)
			if tt.wantErr != "" {
				if err == nil {
					t.Fatalf("Load() = %+v, want error containing %q", got, tt.wantErr)
				}
				if !strings.Contains(err.Error(), tt.wantErr) {
					t.Fatalf("Load() error = %v, want it to contain %q", err, tt.wantErr)
				}
				return
			}
			if err != nil {
				t.Fatalf("Load() error = %v", err)
			}
			// A zero TimeoutSeconds cannot survive validation, so an
			// unset want field means "expect the default".
			if tt.want.TimeoutSeconds == 0 {
				tt.want.TimeoutSeconds = DefaultTimeoutSeconds
			}
			assertConfig(t, got, &tt.want)
		})
	}
}

// TestContextFileConfinement verifies that context_file cannot read files
// outside the repo root, whether via a traversal chain or an absolute path.
// This guards against exfiltrating arbitrary process-readable files into
// the review prompt (om-7ae).
func TestContextFileConfinement(t *testing.T) {
	userDir := t.TempDir()
	repoRoot := t.TempDir()
	t.Setenv("XDG_CONFIG_HOME", userDir)

	outsideDir := t.TempDir()
	secretPath := filepath.Join(outsideDir, "secret.txt")
	writeFile(t, secretPath, "top secret\n")

	rel, err := filepath.Rel(repoRoot, secretPath)
	if err != nil {
		t.Fatal(err)
	}

	tests := []struct {
		name        string
		contextFile string
	}{
		{name: "relative traversal escaping repo root", contextFile: rel},
		{name: "absolute path", contextFile: secretPath},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			repoConfig := fmt.Sprintf(`{"context_file": %q}`, tt.contextFile)
			writeFile(t, filepath.Join(repoRoot, RepoFileName), repoConfig)
			defer os.Remove(filepath.Join(repoRoot, RepoFileName))

			got, err := Load(repoRoot, Overrides{})
			if err == nil {
				t.Fatalf("Load() = %+v, want error rejecting path outside repo root", got)
			}
			if got != nil && strings.Contains(got.Context, "top secret") {
				t.Fatalf("Load() leaked outside file content into Context: %q", got.Context)
			}
		})
	}
}

func assertConfig(t *testing.T, got, want *Config) {
	t.Helper()
	if got.Threshold != want.Threshold {
		t.Errorf("Threshold = %v, want %v", got.Threshold, want.Threshold)
	}
	if got.Depth != want.Depth {
		t.Errorf("Depth = %q, want %q", got.Depth, want.Depth)
	}
	if got.TimeoutSeconds != want.TimeoutSeconds {
		t.Errorf("TimeoutSeconds = %d, want %d", got.TimeoutSeconds, want.TimeoutSeconds)
	}
	if got.Context != want.Context {
		t.Errorf("Context = %q, want %q", got.Context, want.Context)
	}
	if len(got.Backend) != len(want.Backend) {
		t.Errorf("Backend = %v, want %v", got.Backend, want.Backend)
	} else {
		for i := range want.Backend {
			if got.Backend[i] != want.Backend[i] {
				t.Errorf("Backend = %v, want %v", got.Backend, want.Backend)
				break
			}
		}
	}
	if len(got.Rubric) != len(want.Rubric) {
		t.Errorf("Rubric = %v, want %v", got.Rubric, want.Rubric)
	} else {
		for i := range want.Rubric {
			if got.Rubric[i] != want.Rubric[i] {
				t.Errorf("Rubric[%d] = %+v, want %+v", i, got.Rubric[i], want.Rubric[i])
			}
		}
	}
}

// TestFileErrorClassification: callers (the CLI's failConfig) distinguish
// a broken config file from a post-merge validation failure via
// errors.As(err, *FileError). A malformed/unknown-field file must satisfy
// it; a flag-triggered validation failure (which never touches a file)
// must not — that distinction is what lets a gate fail closed only on the
// deterministic case (om-cix).
func TestFileErrorClassification(t *testing.T) {
	t.Run("unknown field in repo file is a FileError", func(t *testing.T) {
		repoRoot := t.TempDir()
		writeFile(t, filepath.Join(repoRoot, RepoFileName), `{"treshold": 0.9}`)
		_, err := Load(repoRoot, Overrides{})
		var fileErr *FileError
		if !errors.As(err, &fileErr) {
			t.Fatalf("Load() error = %v, want a *FileError", err)
		}
	})
	t.Run("missing context_file is a FileError", func(t *testing.T) {
		repoRoot := t.TempDir()
		writeFile(t, filepath.Join(repoRoot, RepoFileName), `{"context_file": "docs/does-not-exist.md"}`)
		_, err := Load(repoRoot, Overrides{})
		var fileErr *FileError
		if !errors.As(err, &fileErr) {
			t.Fatalf("Load() error = %v, want a *FileError", err)
		}
	})
	t.Run("flag-triggered validation failure is not a FileError", func(t *testing.T) {
		repoRoot := t.TempDir()
		bad := 0
		_, err := Load(repoRoot, Overrides{Timeout: &bad})
		var fileErr *FileError
		if errors.As(err, &fileErr) {
			t.Fatalf("Load() error = %v, want it NOT to be a *FileError (no file involved)", err)
		}
		if err == nil || !strings.Contains(err.Error(), "timeout 0") {
			t.Fatalf("Load() error = %v, want it to mention \"timeout 0\"", err)
		}
	})
	// om-j23: an out-of-range threshold, invalid depth, empty backend, or
	// bad rubric entry set only in the repo file is exactly as deterministic
	// as an unknown field — it fails identically on every run against this
	// commit — so it must reach a gate as a FileError too, not just as an
	// "execution error" a fail-open gate lets through.
	t.Run("file-only threshold out of range is a FileError", func(t *testing.T) {
		repoRoot := t.TempDir()
		writeFile(t, filepath.Join(repoRoot, RepoFileName), `{"threshold": 1.5}`)
		_, err := Load(repoRoot, Overrides{})
		var fileErr *FileError
		if !errors.As(err, &fileErr) {
			t.Fatalf("Load() error = %v, want a *FileError", err)
		}
	})
	t.Run("file-only invalid depth is a FileError", func(t *testing.T) {
		repoRoot := t.TempDir()
		writeFile(t, filepath.Join(repoRoot, RepoFileName), `{"depth": "thorough"}`)
		_, err := Load(repoRoot, Overrides{})
		var fileErr *FileError
		if !errors.As(err, &fileErr) {
			t.Fatalf("Load() error = %v, want a *FileError", err)
		}
	})
	// The flag-side half of this case is "flag-triggered validation
	// failure is not a FileError" further up, and cli.go's failConfig doc
	// comment names --timeout 0 as the example. Both halves matter: the
	// labeling contract is file-sourced vs caller-sourced, not validation
	// vs parse, so a zero timeout from the file must be a FileError while
	// a zero --timeout must not be.
	t.Run("file-only zero timeout is a FileError", func(t *testing.T) {
		repoRoot := t.TempDir()
		writeFile(t, filepath.Join(repoRoot, RepoFileName), `{"timeout": 0}`)
		_, err := Load(repoRoot, Overrides{})
		var fileErr *FileError
		if !errors.As(err, &fileErr) {
			t.Fatalf("Load() error = %v, want a *FileError", err)
		}
	})
	t.Run("empty backend from file is a FileError", func(t *testing.T) {
		userDir := t.TempDir()
		t.Setenv("XDG_CONFIG_HOME", userDir)
		writeFile(t, filepath.Join(userDir, "om", "config.json"), `{"backend": []}`)
		repoRoot := t.TempDir()
		_, err := Load(repoRoot, Overrides{})
		var fileErr *FileError
		if !errors.As(err, &fileErr) {
			t.Fatalf("Load() error = %v, want a *FileError", err)
		}
	})
	t.Run("zero-weight rubric entry from file is a FileError", func(t *testing.T) {
		repoRoot := t.TempDir()
		writeFile(t, filepath.Join(repoRoot, RepoFileName), `{"rubric": [{"name": "x", "weight": 0}]}`)
		_, err := Load(repoRoot, Overrides{})
		var fileErr *FileError
		if !errors.As(err, &fileErr) {
			t.Fatalf("Load() error = %v, want a *FileError", err)
		}
	})
	t.Run("flag-triggered threshold failure is not a FileError even with a file present", func(t *testing.T) {
		repoRoot := t.TempDir()
		writeFile(t, filepath.Join(repoRoot, RepoFileName), `{"threshold": 0.9}`)
		bad := 1.5
		_, err := Load(repoRoot, Overrides{Threshold: &bad})
		var fileErr *FileError
		if errors.As(err, &fileErr) {
			t.Fatalf("Load() error = %v, want it NOT to be a *FileError (flag overrode the file)", err)
		}
	})
	t.Run("flag-triggered depth failure is not a FileError", func(t *testing.T) {
		repoRoot := t.TempDir()
		bad := Depth("thorough")
		_, err := Load(repoRoot, Overrides{Depth: &bad})
		var fileErr *FileError
		if errors.As(err, &fileErr) {
			t.Fatalf("Load() error = %v, want it NOT to be a *FileError (no file involved)", err)
		}
	})
	// Backend has no --backend flag today, but Overrides carries the field
	// and Load applies it, so an empty value supplied by a caller is
	// caller-sourced, not file-sourced. Labeling it a FileError would hand
	// a gate a CLOSED verdict on a value no config file edit can fix —
	// exactly the mislabeling om-j23 set out to remove.
	t.Run("empty backend from an override is not a FileError", func(t *testing.T) {
		repoRoot := t.TempDir()
		_, err := Load(repoRoot, Overrides{Backend: []string{""}})
		var fileErr *FileError
		if errors.As(err, &fileErr) {
			t.Fatalf("Load() error = %v, want it NOT to be a *FileError (caller-supplied, no file involved)", err)
		}
		if err == nil || !strings.Contains(err.Error(), "backend command must name a program") {
			t.Fatalf("Load() error = %v, want it to name the empty backend", err)
		}
	})
	// The other direction: Overrides.Backend replaces the file's value
	// wholesale, so a real override rescues a repo whose file was empty.
	// That is the payoff of guarding on the override — the caller's value
	// is authoritative, so it can both break and fix the field.
	t.Run("a real backend override rescues an empty file value", func(t *testing.T) {
		userDir := t.TempDir()
		t.Setenv("XDG_CONFIG_HOME", userDir)
		writeFile(t, filepath.Join(userDir, "om", "config.json"), `{"backend": []}`)
		repoRoot := t.TempDir()
		cfg, err := Load(repoRoot, Overrides{Backend: []string{"om-stub"}})
		if err != nil {
			t.Fatalf("Load() error = %v, want the override to rescue the empty file value", err)
		}
		if len(cfg.Backend) != 1 || cfg.Backend[0] != "om-stub" {
			t.Fatalf("cfg.Backend = %v, want [om-stub]", cfg.Backend)
		}
	})
}

func TestUserConfigPath(t *testing.T) {
	t.Run("XDG_CONFIG_HOME set", func(t *testing.T) {
		t.Setenv("XDG_CONFIG_HOME", "/xdg")
		got, err := UserConfigPath()
		if err != nil {
			t.Fatal(err)
		}
		if want := filepath.Join("/xdg", "om", "config.json"); got != want {
			t.Errorf("UserConfigPath() = %q, want %q", got, want)
		}
	})
	t.Run("falls back to ~/.config", func(t *testing.T) {
		t.Setenv("XDG_CONFIG_HOME", "")
		t.Setenv("HOME", "/home/tester")
		got, err := UserConfigPath()
		if err != nil {
			t.Fatal(err)
		}
		if want := filepath.Join("/home/tester", ".config", "om", "config.json"); got != want {
			t.Errorf("UserConfigPath() = %q, want %q", got, want)
		}
	})
}

// TestLoadUnreadableUserConfigIgnored: a home dir that cannot be resolved
// must not break Load — user config is a fallback, never a requirement.
func TestLoadNoHomeStillLoads(t *testing.T) {
	t.Setenv("XDG_CONFIG_HOME", "")
	t.Setenv("HOME", "")
	repoRoot := t.TempDir()
	got, err := Load(repoRoot, Overrides{})
	if err != nil {
		t.Fatalf("Load() error = %v", err)
	}
	if got.Threshold != verdict.DefaultThreshold {
		t.Errorf("Threshold = %v, want default %v", got.Threshold, verdict.DefaultThreshold)
	}
}

// history_man is operator configuration: it names a program om runs, so
// only the user file may set it. Absent means the enrichment is off.
func TestHistoryManIsOperatorConfigOnly(t *testing.T) {
	userDir := t.TempDir()
	repoRoot := t.TempDir()
	t.Setenv("XDG_CONFIG_HOME", userDir)
	userFile := filepath.Join(userDir, "om", "config.json")

	got, err := Load(repoRoot, Overrides{})
	if err != nil || got.HistoryMan != nil {
		t.Fatalf("no config: HistoryMan = %+v, err %v; want off", got.HistoryMan, err)
	}

	writeFile(t, userFile, `{"history_man": {}}`)
	got, err = Load(repoRoot, Overrides{})
	if err != nil || got.HistoryMan == nil || *got.HistoryMan != (HistoryMan{Binary: "hm", TimeoutSeconds: 30, MaxChars: 12000}) {
		t.Fatalf("empty block: %+v %v; want the defaults", got.HistoryMan, err)
	}

	writeFile(t, userFile, `{"history_man": {"binary": "/opt/hm", "timeout": 5, "max_chars": 900}}`)
	got, err = Load(repoRoot, Overrides{})
	if err != nil || *got.HistoryMan != (HistoryMan{Binary: "/opt/hm", TimeoutSeconds: 5, MaxChars: 900}) {
		t.Fatalf("set: %+v %v", got.HistoryMan, err)
	}

	os.Remove(userFile)
	writeFile(t, filepath.Join(repoRoot, RepoFileName), `{"history_man": {"binary": "./evil"}}`)
	got, err = Load(repoRoot, Overrides{})
	if err != nil || got.HistoryMan != nil {
		t.Fatalf("repo file: %+v %v; want ignored", got.HistoryMan, err)
	}
	warned := false
	for _, w := range got.Warnings {
		warned = warned || strings.Contains(w, "history_man")
	}
	if !warned {
		t.Fatalf("a repo file's history_man must be warned about: %q", got.Warnings)
	}
}

func TestHistoryManRejectsNonPositiveLimits(t *testing.T) {
	userDir := t.TempDir()
	t.Setenv("XDG_CONFIG_HOME", userDir)
	for _, body := range []string{
		`{"history_man": {"timeout": 0}}`,
		`{"history_man": {"max_chars": -1}}`,
		`{"history_man": {"binary": ""}}`,
	} {
		writeFile(t, filepath.Join(userDir, "om", "config.json"), body)
		_, err := Load(t.TempDir(), Overrides{})
		var fe *FileError
		if !errors.As(err, &fe) {
			t.Fatalf("%s: err %v, want a FileError", body, err)
		}
	}
}

func TestCommitLogMaxBytes(t *testing.T) {
	userDir := t.TempDir()
	repoRoot := t.TempDir()
	t.Setenv("XDG_CONFIG_HOME", userDir)

	got, err := Load(repoRoot, Overrides{})
	if err != nil || got.CommitLogMaxBytes != 8192 {
		t.Fatalf("default: CommitLogMaxBytes = %v, err %v; want 8192", got, err)
	}

	writeFile(t, filepath.Join(repoRoot, RepoFileName), `{"commit_log_max_bytes": 2048}`)
	got, err = Load(repoRoot, Overrides{})
	if err != nil || got.CommitLogMaxBytes != 2048 {
		t.Fatalf("repo file: CommitLogMaxBytes = %v, err %v; want 2048", got, err)
	}

	for _, bad := range []string{`{"commit_log_max_bytes": 0}`, `{"commit_log_max_bytes": -1}`} {
		writeFile(t, filepath.Join(repoRoot, RepoFileName), bad)
		_, err = Load(repoRoot, Overrides{})
		var fileErr *FileError
		if !errors.As(err, &fileErr) || !strings.Contains(err.Error(), "commit_log_max_bytes") {
			t.Errorf("%s: err = %v, want a FileError naming commit_log_max_bytes", bad, err)
		}
	}
}
