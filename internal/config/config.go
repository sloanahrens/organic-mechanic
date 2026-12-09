// Package config loads om's configuration: rubric (review criteria and
// weights), approve threshold, reviewer backend command, and default review
// depth. Sources merge per field with precedence:
//
//	flags > repo file (.om.json) > user file > built-in defaults
//
// The reviewer backend is the exception: it is named only by flags or the
// user file, never by the repo file. The repo says what good code looks
// like; the machine running the review says which model judges it. A repo
// file that sets "backend" is accepted, ignored, and warned about.
//
// The user file lives at $XDG_CONFIG_HOME/om/config.json, falling back to
// ~/.config/om/config.json. Missing files are not errors; malformed or
// invalid files are.
package config

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strings"

	"github.com/sloanahrens/organic-mechanic/internal/verdict"
)

// RepoFileName is the per-repo config file, looked up at the repo root.
const RepoFileName = ".om.json"

// DefaultTimeoutSeconds bounds one backend run when no config or flag says
// otherwise. Generous enough for a deep review by a slow model, small
// enough that a hung reviewer cannot stall a merge gate indefinitely.
const DefaultTimeoutSeconds = 300

// DefaultCommitLogMaxBytes bounds the "Commit messages" section of the
// review prompt when no config says otherwise (om-t2t).
const DefaultCommitLogMaxBytes = 8 * 1024

// Depth selects how much effort a review spends.
type Depth string

const (
	DepthQuick    Depth = "quick"
	DepthStandard Depth = "standard"
	DepthDeep     Depth = "deep"
)

// Criterion is one rubric entry: a named review emphasis and its relative
// weight. Guidance optionally elaborates what the criterion means for this
// repo; it is passed through to the review prompt.
type Criterion struct {
	Name     string  `json:"name"`
	Weight   float64 `json:"weight"`
	Guidance string  `json:"guidance,omitempty"`
}

// DefaultRubric is the built-in rubric skeleton every repo inherits when it
// sets no rubric of its own. It exists to generalize the fail-open lesson
// (om-cx0): a defect class stated only in prose has to be remembered by
// every future reviewer, but as a rubric criterion it fires on every merge
// automatically. A repo's own "rubric" key in .om.json replaces this slice
// entirely rather than merging into it (see mergeFile) — validate warns,
// but does not fail, when that replacement leaves the criterion out.
var DefaultRubric = []Criterion{
	{
		Name:   "fail-open-branch",
		Weight: 2,
		Guidance: "Any check, gate, guard, or measurement whose failure path " +
			"emits the same value as its success path is a finding, even " +
			"when the local change is correct.",
	},
	{
		Name:   "alarming-branch",
		Weight: 3,
		Guidance: "Any check, guard, probe or alarm needs a test that drives " +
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
			"on its own; name the missing assertion.",
	},
}

// Config is the fully resolved configuration.
type Config struct {
	// Rubric lists review criteria and weights. Starts as DefaultRubric; a
	// repo or user file's own "rubric" key replaces it entirely rather than
	// adding to it, per mergeFile.
	Rubric []Criterion
	// Threshold is the score at or above which a review approves.
	Threshold float64
	// Backend is the reviewer command as argv (program + args), executed
	// without a shell: prompt in, structured response out. It comes from
	// the user file or --backend only — never from the reviewed repo, which
	// would let a checkout choose the model that judges it.
	Backend []string
	// Depth is the default review depth when no flag selects one.
	Depth Depth
	// TimeoutSeconds bounds one backend run; expiry is an execution
	// error, never a verdict.
	TimeoutSeconds int
	// Context is optional free-prose injected into the review prompt as
	// its own section. Set via the file schema's "context" (inline
	// string) or "context_file" (path to a repo file, confined to the
	// repo root — traversal or symlinks escaping it are rejected) — never
	// both. Empty means the section is omitted, the unchanged default
	// behavior.
	Context string
	// CommitLogMaxBytes caps the rendered commit messages of the reviewed
	// range in the prompt (file key "commit_log_max_bytes"). A range whose
	// messages exceed it keeps the newest commits whole and says so.
	CommitLogMaxBytes int

	// contextFile and contextFileSrc track a still-unresolved context_file
	// setting from the highest-precedence source merged so far. Resolution
	// (the actual file read) is deferred until every file has merged, so a
	// repo file can override a user file's context_file even when the
	// user's path does not exist in this repo — see resolveContextFile.
	contextFile    string
	contextFileSrc string

	// HistoryMan, when non-nil, enriches the prompt with related history
	// from history-man (hm context). Operator configuration only: it names
	// a program om runs, so, like Backend, a repo file cannot set it. Nil
	// (the default) leaves the prompt unchanged.
	HistoryMan *HistoryMan

	// Warnings holds non-fatal issues found during validate(), such as a
	// rubric that replaced DefaultRubric without keeping its criteria. They
	// are advisory: Load still succeeds and returns the config as merged.
	Warnings []string
}

// HistoryMan configures the history-man call. Every failure of that call
// is a warning and an unenriched review, never an om error: the history is
// context for the reviewer, not a gate.
type HistoryMan struct {
	Binary         string // hm program; "hm" resolves on PATH
	TimeoutSeconds int    // bound on one hm context run
	MaxChars       int    // soft cap, in bytes, on the rendered hits, cut at a hit boundary
}

// Defaults for a history_man block that leaves a field out.
const (
	DefaultHistoryManBinary   = "hm"
	DefaultHistoryManTimeout  = 30
	DefaultHistoryManMaxChars = 12000
)

// historyManFile is history_man's on-disk shape; pointers tell an absent
// field (take the default) from one set to an invalid zero value.
type historyManFile struct {
	Binary   *string `json:"binary"`
	Timeout  *int    `json:"timeout"`
	MaxChars *int    `json:"max_chars"`
}

// Overrides carries flag-level settings, the highest-precedence source.
// Nil/absent fields leave the file- or default-derived value in place.
type Overrides struct {
	Threshold *float64
	Backend   []string
	Depth     *Depth
	Timeout   *int
}

// Default returns the built-in configuration: the DefaultRubric skeleton,
// the verdict package's default threshold, the claude CLI backend run with
// a read-only tool allowlist, standard depth.
//
// The reviewed checkout is untrusted end to end, not just the diff text
// (see the trust-boundary note the prompt package places ahead of it): an
// instruction injected into the diff can steer the reviewer, and the
// checkout's own .claude/settings.json can grant permissions or declare
// hooks that run before the reviewer ever sees a prompt. bypassPermissions
// used to be granted wholesale to keep a headless run from blocking
// indefinitely on a PermissionRequest no UI can answer, but that grant
// covered Bash, Write, Edit, and everything else too — exactly what an
// injected instruction or a malicious settings file would want. This keeps
// the no-hang property without the blast radius: --tools Read,Grep,Glob so
// those are the only tools that exist for the session (an allowlist, not a
// denylist that must enumerate every writing/executing tool), --restricted
// so project- and local-level settings from the untrusted checkout never
// load and bypassPermissions is refused even if something tries to request
// it, --strict-mcp-config with no --mcp-config so no MCP server (and
// therefore no MCP tool) ever loads, and --permission-prompts none so any
// tool call the allowlist doesn't cover is denied outright rather than
// left waiting on a prompt — see internal/backend's cmux-shim guard for
// the companion fix at the process-spawn level (om-xij).
//
// These flags are not a floor: Backend is replaced wholesale by a file or
// flag override, so Load re-applies them to any claude-CLI backend through
// HardenBackend (om-4ne).
func Default() *Config {
	return &Config{
		Rubric:    append([]Criterion(nil), DefaultRubric...),
		Threshold: verdict.DefaultThreshold,
		Backend: []string{
			"claude",
			"-p",
			"--tools", "Read,Grep,Glob",
			"--restricted",
			"--strict-mcp-config",
			"--permission-prompts", "none",
		},
		Depth:          DepthStandard,
		TimeoutSeconds: DefaultTimeoutSeconds,

		CommitLogMaxBytes: DefaultCommitLogMaxBytes,
	}
}

// claudeExecSubcommand is the gt daemon subcommand that runs the claude CLI
// for a reviewer (see isClaudeBackend).
const claudeExecSubcommand = "claude-exec"

// confinementFlags is Default()'s read-only confinement, as flag/value
// pairs in the order Default() lists them (value empty when the flag takes
// none). HardenBackend re-applies whichever of these a configured backend
// is missing.
var confinementFlags = []struct{ name, value string }{
	{"--tools", "Read,Grep,Glob"},
	{"--restricted", ""},
	{"--strict-mcp-config", ""},
	{"--permission-prompts", "none"},
}

// HardenBackend returns argv with the reviewer's read-only confinement
// applied: when argv names the claude CLI or a wrapper around it, every
// confinementFlag it does not already carry is appended. A flag argv does
// carry keeps its own value — a repo that spells out a wider allowlist
// (--tools Read,Grep,Glob,Bash, say) has made a deliberate choice, and the
// escape hatch from the default is to state the flags, which is exactly
// what an override is for. A non-claude backend is returned unchanged, as
// is an empty argv.
//
// This exists because Default()'s hardening is not a floor, it is part of
// the default argv that mergeFile and Load replace wholesale: an override
// that exists only to pick a different model or add a flag — every rig
// routing the reviewer through a wrapper, e.g. gastown's
// ["/path/claude-deepseek-pro", "-p"] — silently discarded the allowlist
// and ran the reviewer over the untrusted checkout with its CLI's default
// tool set (om-4ne; observed as Bash calls and a /tmp write in a hand-run
// review). Load applies this after every source has merged, including flag
// overrides, so no path through config can drop the confinement.
//
// Only the claude CLI's flags are known here, so only a claude CLI is
// recognized; appending them to a backend that does not speak them would
// break the "any model behind any CLI is one config entry" contract
// (docs/spec.md). A wrapper whose own name does not say claude — a shell
// script named "reviewer", say — is not recognized either, unless it runs
// the claude CLI through a claude-exec subcommand (see isClaudeBackend).
func HardenBackend(argv []string) []string {
	if !isClaudeBackend(argv) {
		return argv
	}
	out := append([]string(nil), argv...)
	for _, f := range confinementFlags {
		if hasArg(out, f.name) {
			continue
		}
		out = append(out, f.name)
		if f.value != "" {
			out = append(out, f.value)
		}
	}
	return out
}

// ClaudeBackendUnconfined reports whether argv names the claude CLI or a
// wrapper around it while carrying no --tools allowlist — the unhardened
// state om-4ne found in the wild, in which the reviewer gets its CLI's
// default tool set over an untrusted checkout. HardenBackend repairs
// exactly this predicate, and backend.Run refuses to spawn when it still
// holds, so a caller that reaches the executor without going through Load
// cannot silently review with an unrestricted agent.
func ClaudeBackendUnconfined(argv []string) bool {
	return isClaudeBackend(argv) && !hasArg(argv, "--tools")
}

// isClaudeBackend reports whether argv[0] names the claude CLI or a wrapper
// around it, judged by the program's base name: "claude", "/path/to/claude",
// and "/path/to/claude-deepseek-pro" all match. So does the program behind a
// leading `env NAME=value` (see envProgram). So does an argv with an
// element equal to "claude-exec" (`gt daemon claude-exec ... -- -p ...`):
// the flags HardenBackend appends land after the `--`, so they reach claude.
func isClaudeBackend(argv []string) bool {
	if len(argv) == 0 {
		return false
	}
	if slices.Contains(argv, claudeExecSubcommand) {
		return true
	}
	program := argv[0]
	if strings.ToLower(filepath.Base(program)) == "env" {
		program = envProgram(argv[1:])
	}
	base := strings.ToLower(filepath.Base(program))

	// Reject "non-claude" and "pre-claude" patterns where "claude" is
	// not a meaningful part of the name but rather an object of a prefix.
	// These should NOT be treated as claude backends.
	if strings.HasPrefix(base, "non-claude") || strings.HasPrefix(base, "pre-claude") {
		return false
	}

	// Match "claude" anywhere in the name (including adjacent to other
	// alphanumeric characters) to catch cases like "claudecode", "myclaude",
	// etc. The broad Contains is safe because we've already excluded the
	// explicit prefix forms that were causing false positives.
	return strings.Contains(base, "claude")
}

// envProgram returns the first element after `env` that has no "=" and does
// not start with "-", the program env runs. It returns "" when there is none.
// Options that take a value (`-u NAME`, `-C DIR`, `-S`) are not parsed: their
// value reads as the program.
func envProgram(args []string) string {
	for _, a := range args {
		if !strings.Contains(a, "=") && !strings.HasPrefix(a, "-") {
			return a
		}
	}
	return ""
}

// hasArg reports whether argv carries flag in either form the claude CLI
// accepts: a separate element ("--tools", "Read,Grep,Glob") or a single
// "--tools=Read,Grep,Glob".
func hasArg(argv []string, flag string) bool {
	for _, a := range argv {
		if a == flag || strings.HasPrefix(a, flag+"=") {
			return true
		}
	}
	return false
}

// hardenBackend applies HardenBackend to the merged backend, recording a
// warning when it changed anything: the flags are added rather than asked
// for, so a rig that wrote its own argv should be able to see why the
// resolved one differs.
func (c *Config) hardenBackend() {
	original := c.Backend
	hardened := HardenBackend(original)
	if len(hardened) == len(original) {
		return
	}
	c.Backend = hardened
	c.Warnings = append(c.Warnings, fmt.Sprintf(
		"config: backend %q is a claude CLI or wrapper without the reviewer's read-only confinement; appended %q (om-4ne)",
		original[0], strings.Join(hardened[len(original):], " ")))
}

// fileConfig is the on-disk schema. Pointers distinguish "absent" from
// "set to the zero value" so lower-precedence values survive partial files.
type fileConfig struct {
	Rubric      []Criterion     `json:"rubric"`
	Threshold   *float64        `json:"threshold"`
	Backend     []string        `json:"backend"`
	Depth       *Depth          `json:"depth"`
	Timeout     *int            `json:"timeout"`
	Context     *string         `json:"context"`
	ContextFile *string         `json:"context_file"`
	HistoryMan  *historyManFile `json:"history_man"`

	CommitLogMaxBytes *int `json:"commit_log_max_bytes"`
}

// Load resolves configuration for the repo rooted at repoRoot, applying
// flag overrides last. Missing config files are skipped silently.
func Load(repoRoot string, ov Overrides) (*Config, error) {
	cfg := Default()

	// The user config is the only source of the reviewer backend, so a path
	// that cannot be resolved must not read as "no user config": that failure
	// path would emit the same value as success — a review run under a
	// reviewer the operator never chose, at a normal exit code.
	userPath, err := UserConfigPath()
	if err != nil {
		// Not fatal — om still runs where there is no HOME (containers, CI)
		// — but it must not read as "no user config". The operator config is
		// the only source of the reviewer backend, so this path otherwise
		// emits the same value as success: a review under a reviewer nobody
		// chose, at a normal exit code. runReview prints Warnings.
		cfg.Warnings = append(cfg.Warnings, fmt.Sprintf(
			"config: cannot locate the operator config that names the reviewer (%v); reviewing with the built-in default backend", err))
	} else if err := mergeFile(cfg, userPath, true); err != nil {
		return nil, err
	}
	if err := mergeFile(cfg, filepath.Join(repoRoot, RepoFileName), false); err != nil {
		return nil, err
	}
	if err := cfg.resolveContextFile(repoRoot); err != nil {
		return nil, err
	}

	if ov.Threshold != nil {
		cfg.Threshold = *ov.Threshold
	}
	if ov.Backend != nil {
		cfg.Backend = ov.Backend
	}
	if ov.Depth != nil {
		cfg.Depth = *ov.Depth
	}
	if ov.Timeout != nil {
		cfg.TimeoutSeconds = *ov.Timeout
	}

	// Confinement is re-applied after every source has merged, including
	// the flag override above, since each of them replaces Backend
	// wholesale rather than merging into it — see HardenBackend.
	cfg.hardenBackend()

	if err := cfg.validate(ov); err != nil {
		return nil, err
	}
	return cfg, nil
}

// UserConfigPath returns the user-level config file location:
// $XDG_CONFIG_HOME/om/config.json when XDG_CONFIG_HOME is set, else
// ~/.config/om/config.json.
func UserConfigPath() (string, error) {
	if x := os.Getenv("XDG_CONFIG_HOME"); x != "" {
		return filepath.Join(x, "om", "config.json"), nil
	}
	home, err := os.UserHomeDir()
	if err != nil {
		return "", fmt.Errorf("config: locate user config: %w", err)
	}
	return filepath.Join(home, ".config", "om", "config.json"), nil
}

// FileError wraps an error encountered loading or parsing a config file (the
// user file or the repo's .om.json) — unreadable, malformed JSON, an
// unrecognized field, a conflicting field combination, or a post-merge
// validate() failure whose value could only have come from a file. A
// validate() failure is wrapped only when it could not equally stem from a
// CLI flag override — see validate's doc comment — since a flag-triggered
// failure carries no such guarantee.
//
// The distinction matters to callers: a FileError is deterministic across
// every run against this repo at this commit — the same file fails the
// same way until a human edits it — so a gate consuming om (see
// contrib/gastown/om-gate.sh) always fails closed on it rather than
// defaulting to the fail-open behavior appropriate for a transient
// execution error.
type FileError struct {
	err error
}

func (e *FileError) Error() string { return e.err.Error() }
func (e *FileError) Unwrap() error { return e.err }

// mergeFile overlays settings from path onto cfg. A missing file is a
// no-op; unreadable, malformed, or unrecognized content is an error,
// always a *FileError. A context_file setting is recorded but not read
// yet — see resolveContextFile — so a lower-precedence file's
// context_file can be overridden before it is ever opened.
//
// allowBackend distinguishes the operator's user config, which chooses the
// reviewer, from a repo's .om.json, which does not: the backend names the
// model and the credentials that review the repo, and letting a checkout
// choose those made the reviewer both expensive to change (sha-pinned in
// every Gas Town rig's harness manifest) and dependent on which checkout it
// was read from. A repo file's "backend" is accepted and ignored rather than
// rejected, because Load uses DisallowUnknownFields and every .om.json in the
// fleet still carries one; the operator is warned, and runReview prints it.
func mergeFile(cfg *Config, path string, allowBackend bool) error {
	data, err := os.ReadFile(path)
	if errors.Is(err, fs.ErrNotExist) {
		return nil
	}
	if err != nil {
		return &FileError{fmt.Errorf("config: read %s: %w", path, err)}
	}
	dec := json.NewDecoder(bytes.NewReader(data))
	dec.DisallowUnknownFields()
	var fc fileConfig
	if err := dec.Decode(&fc); err != nil {
		return &FileError{fmt.Errorf("config: parse %s: %w", path, err)}
	}
	if fc.Rubric != nil {
		cfg.Rubric = fc.Rubric
	}
	if fc.Threshold != nil {
		cfg.Threshold = *fc.Threshold
	}
	if fc.Backend != nil {
		if allowBackend {
			cfg.Backend = fc.Backend
		} else {
			cfg.Warnings = append(cfg.Warnings, fmt.Sprintf(
				"config: %q in %s is ignored — the reviewer backend is operator configuration; set it in %s",
				"backend", path, userConfigHint()))
		}
	}
	if fc.HistoryMan != nil {
		if !allowBackend {
			cfg.Warnings = append(cfg.Warnings, fmt.Sprintf(
				"config: %q in %s is ignored — it names a program om runs, which is operator configuration; set it in %s",
				"history_man", path, userConfigHint()))
		} else {
			hm, err := fc.HistoryMan.resolve()
			if err != nil {
				return &FileError{fmt.Errorf("config: %s: history_man: %w", path, err)}
			}
			cfg.HistoryMan = hm
		}
	}
	if fc.Depth != nil {
		cfg.Depth = *fc.Depth
	}
	if fc.Timeout != nil {
		cfg.TimeoutSeconds = *fc.Timeout
	}
	if fc.CommitLogMaxBytes != nil {
		cfg.CommitLogMaxBytes = *fc.CommitLogMaxBytes
	}
	if fc.Context != nil && fc.ContextFile != nil {
		return &FileError{fmt.Errorf("config: %s: cannot set both context and context_file", path)}
	}
	if fc.ContextFile != nil {
		cfg.contextFile = *fc.ContextFile
		cfg.contextFileSrc = path
		cfg.Context = ""
	} else if fc.Context != nil {
		cfg.Context = *fc.Context
		cfg.contextFile = ""
		cfg.contextFileSrc = ""
	}
	return nil
}

// resolve fills defaults and rejects values no call could use.
func (f *historyManFile) resolve() (*HistoryMan, error) {
	hm := &HistoryMan{Binary: DefaultHistoryManBinary, TimeoutSeconds: DefaultHistoryManTimeout, MaxChars: DefaultHistoryManMaxChars}
	if f.Binary != nil {
		if *f.Binary == "" {
			return nil, errors.New("binary must name a program")
		}
		hm.Binary = *f.Binary
	}
	if f.Timeout != nil {
		if *f.Timeout <= 0 {
			return nil, fmt.Errorf("timeout %d must be a positive number of seconds", *f.Timeout)
		}
		hm.TimeoutSeconds = *f.Timeout
	}
	if f.MaxChars != nil {
		if *f.MaxChars <= 0 {
			return nil, fmt.Errorf("max_chars %d must be positive", *f.MaxChars)
		}
		hm.MaxChars = *f.MaxChars
	}
	return hm, nil
}

// resolveContextFile reads the context_file recorded by the
// highest-precedence source that set one, now that every config file has
// merged and any lower-precedence context_file has had a chance to be
// overridden. A missing file is still a loud error, never a silent skip,
// and always a *FileError: the referenced path is committed alongside the
// config that names it, so failure to read it is exactly as deterministic
// across runs against this repo commit as a malformed config file. The
// read is confined to repoRoot via os.OpenInRoot, regardless of which file
// (user or repo) set it — an absolute path or a traversal (e.g.
// "../../etc/passwd") is rejected rather than escaping the repo.
func (cfg *Config) resolveContextFile(repoRoot string) error {
	if cfg.contextFile == "" {
		return nil
	}
	f, err := os.OpenInRoot(repoRoot, cfg.contextFile)
	if err != nil {
		return &FileError{fmt.Errorf("config: %s: read context_file %q: %w", cfg.contextFileSrc, cfg.contextFile, err)}
	}
	defer f.Close()
	content, err := io.ReadAll(f)
	if err != nil {
		return &FileError{fmt.Errorf("config: %s: read context_file %q: %w", cfg.contextFileSrc, cfg.contextFile, err)}
	}
	cfg.Context = string(content)
	return nil
}

// validate checks the fully merged configuration. Rubric has no Overrides
// field at all, so a rubric violation can only originate from a config file
// and is always wrapped as a *FileError. Threshold, Depth, TimeoutSeconds,
// and Backend do have an Overrides equivalent: a violation on any of them is
// wrapped as a *FileError only when ov left the corresponding field unset,
// since Default's own values are always valid — an unset override means the
// invalid value now in effect could only have come from a merged file, never
// from the caller.
//
// Backend belongs on that list even though runReview registers no --backend
// flag today: Load is a package contract, and a caller passing
// Overrides{Backend: []string{""}} would otherwise get back a *FileError
// that no edit to any config file could fix — the same mislabeling this
// distinction exists to eliminate, just reached from the other side.
func (c *Config) validate(ov Overrides) error {
	if !(c.Threshold >= 0 && c.Threshold <= 1) {
		err := fmt.Errorf("config: threshold %v out of range [0.0, 1.0]", c.Threshold)
		if ov.Threshold == nil {
			return &FileError{err}
		}
		return err
	}
	switch c.Depth {
	case DepthQuick, DepthStandard, DepthDeep:
	default:
		err := fmt.Errorf("config: depth %q must be %q, %q, or %q",
			c.Depth, DepthQuick, DepthStandard, DepthDeep)
		if ov.Depth == nil {
			return &FileError{err}
		}
		return err
	}
	if len(c.Backend) == 0 || c.Backend[0] == "" {
		err := errors.New("config: backend command must name a program")
		if ov.Backend == nil {
			return &FileError{err}
		}
		return err
	}
	if c.TimeoutSeconds <= 0 {
		err := fmt.Errorf("config: timeout %d must be a positive number of seconds", c.TimeoutSeconds)
		if ov.Timeout == nil {
			return &FileError{err}
		}
		return err
	}
	if c.CommitLogMaxBytes <= 0 {
		return &FileError{fmt.Errorf("config: commit_log_max_bytes %d must be a positive number of bytes", c.CommitLogMaxBytes)}
	}
	hasFailOpenBranch := false
	hasAlarmingBranch := false
	for i, cr := range c.Rubric {
		if cr.Name == "" {
			return &FileError{fmt.Errorf("config: rubric[%d]: name is required", i)}
		}
		if cr.Weight <= 0 {
			return &FileError{fmt.Errorf("config: rubric[%d] (%s): weight %v must be positive", i, cr.Name, cr.Weight)}
		}
		if cr.Name == "fail-open-branch" {
			hasFailOpenBranch = true
		}
		if cr.Name == "alarming-branch" {
			hasAlarmingBranch = true
		}
	}
	// A repo's own rubric replaces DefaultRubric wholesale (see mergeFile),
	// so it is easy to lose a default criterion without noticing. Each
	// omission is a finding worth surfacing, not a reason to fail the load:
	// an intentionally scoped or not-yet-updated rubric must still load. The
	// two warnings are independent, so a rubric missing both gets both.
	if !hasFailOpenBranch {
		c.Warnings = append(c.Warnings, `config: rubric omits "fail-open-branch" — merges in this repo are not gated on the fail-open defect class (see om-cx0)`)
	}
	if !hasAlarmingBranch {
		c.Warnings = append(c.Warnings, `config: rubric omits "alarming-branch" — merges in this repo are not gated on the alarming-branch defect class (see gt-07mfu)`)
	}
	return nil
}

// userConfigHint names the operator config file for warnings, falling back to
// the conventional path when the real one cannot be resolved.
func userConfigHint() string {
	if p, err := UserConfigPath(); err == nil {
		return p
	}
	return "~/.config/om/config.json"
}
