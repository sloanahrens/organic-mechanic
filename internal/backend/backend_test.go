package backend

import (
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/sloanahrens/organic-mechanic/internal/verdict"
)

// stubPath is the stub backend binary, built once for the package by
// TestMain from testdata/stub.
var stubPath string

func TestMain(m *testing.M) {
	dir, err := os.MkdirTemp("", "om-backend-test")
	if err != nil {
		fmt.Fprintln(os.Stderr, "mktemp:", err)
		os.Exit(1)
	}
	stubPath = filepath.Join(dir, "stub")
	build := exec.Command("go", "build", "-o", stubPath, "./testdata/stub")
	out, err := build.CombinedOutput()
	if err != nil {
		fmt.Fprintf(os.Stderr, "build stub backend: %v\n%s", err, out)
		os.RemoveAll(dir)
		os.Exit(1)
	}
	code := m.Run()
	os.RemoveAll(dir)
	os.Exit(code)
}

func TestRunGood(t *testing.T) {
	prompt := "review this diff please\n"
	res, err := Run(context.Background(), []string{stubPath, "good"}, prompt, nil)
	if err != nil {
		t.Fatalf("Run: %v", err)
	}
	if res.Score != 0.85 || res.Verdict != verdict.Approve {
		t.Errorf("got score=%v verdict=%q, want 0.85 approve", res.Score, res.Verdict)
	}
	// The stub reports how many prompt bytes it read; this proves the
	// prompt crossed the stdin pipe intact.
	wantSummary := fmt.Sprintf("read %d prompt bytes", len(prompt))
	if res.Summary != wantSummary {
		t.Errorf("summary = %q, want %q", res.Summary, wantSummary)
	}
	if len(res.Findings) != 1 || res.Findings[0].Severity != verdict.SeverityMinor || res.Findings[0].Path != "greet.go" {
		t.Errorf("findings = %+v, want one minor finding on greet.go", res.Findings)
	}
}

// TestRunFenced covers om-5rh: a backend that wraps the verdict document in
// a markdown code fence is answering the question, just with a wrapper;
// Run must unwrap exactly that shape and nothing looser (the loose shapes
// are in TestRunMalformed's table).
func TestRunFenced(t *testing.T) {
	for _, mode := range []string{"fenced", "fenced-bare"} {
		t.Run(mode, func(t *testing.T) {
			res, err := Run(context.Background(), []string{stubPath, mode}, "prompt", nil)
			if err != nil {
				t.Fatalf("Run: %v", err)
			}
			if res.Score != 0.85 || res.Verdict != verdict.Approve || res.Summary != mode {
				t.Errorf("got score=%v verdict=%q summary=%q, want 0.85 approve %q", res.Score, res.Verdict, res.Summary, mode)
			}
		})
	}
}

func TestUnfence(t *testing.T) {
	doc := `{"score":1}`
	cases := []struct{ name, in, want string }{
		{"bare json untouched", doc, doc},
		{"json fence", "```json\n" + doc + "\n```", doc},
		{"bare fence", "```\n" + doc + "\n```\n", doc},
		{"surrounding whitespace", "\n\n```json\n" + doc + "\n```\n\n", doc},
		{"crlf fence", "```json\r\n" + doc + "\r\n```\r\n", doc},
		{"fence with space in tag untouched", "``` json\n" + doc + "\n```", "``` json\n" + doc + "\n```"},
		{"preamble untouched", "verdict:\n```json\n" + doc + "\n```", "verdict:\n```json\n" + doc + "\n```"},
		{"trailing text untouched", "```json\n" + doc + "\n```\nbye", "```json\n" + doc + "\n```\nbye"},
		{"unterminated untouched", "```json\n" + doc, "```json\n" + doc},
		{"fence only untouched", "```json\n```", "```json\n```"},
		{"empty untouched", "", ""},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if got := unfence(tc.in); got != tc.want {
				t.Errorf("unfence(%q) = %q, want %q", tc.in, got, tc.want)
			}
		})
	}
}

// TestRunRequiresPriorFindings covers the requirePriorFindings contract: a
// response that omits prior_findings is malformed output once the caller
// asked for classification, but the same response is fine when it didn't.
func TestRunRequiresPriorFindings(t *testing.T) {
	priorIDs := []string{"aaaaaaaaaaaa", "bbbbbbbbbbbb"}
	if _, err := Run(context.Background(), []string{stubPath, "good"}, "prompt", priorIDs); err == nil || !strings.Contains(err.Error(), "prior_findings") {
		t.Fatalf("Run with priorFindingIDs set on a response without it: err = %v, want error mentioning prior_findings", err)
	}
	res, err := Run(context.Background(), []string{stubPath, "prior-findings"}, "prompt", priorIDs)
	if err != nil {
		t.Fatalf("Run: %v", err)
	}
	if res.PriorFindings == nil {
		t.Fatal("PriorFindings = nil, want populated")
	}
	if len(res.PriorFindings.Resolved) != 1 || len(res.PriorFindings.Unresolved) != 1 {
		t.Errorf("PriorFindings = %+v, want one resolved and one unresolved", res.PriorFindings)
	}
}

// TestRunBadOutput covers the malformed-output contract: whatever the
// backend writes, if it is not a single valid verdict document the run is
// an execution error and no verdict is returned.
func TestRunBadOutput(t *testing.T) {
	cases := []struct {
		mode string
		want string
	}{
		{"malformed", "malformed output"},
		{"trailing-junk", "malformed output"},
		{"fenced-preamble", "malformed output"},
		{"fenced-junk", "malformed output"},
		{"fenced-unterminated", "malformed output"},
		{"missing-score", "score is required"},
		{"bad-enum", `verdict "maybe"`},
		{"empty", "malformed output"},
	}
	for _, tc := range cases {
		t.Run(tc.mode, func(t *testing.T) {
			res, err := Run(context.Background(), []string{stubPath, tc.mode}, "prompt", nil)
			if res != nil {
				t.Errorf("got verdict %+v from %s output, want none", res, tc.mode)
			}
			if err == nil || !strings.Contains(err.Error(), tc.want) {
				t.Errorf("Run error = %v, want containing %q", err, tc.want)
			}
		})
	}
}

func TestRunBackendFailure(t *testing.T) {
	res, err := Run(context.Background(), []string{stubPath, "fail"}, "prompt", nil)
	if res != nil {
		t.Errorf("got verdict %+v from failing backend, want none", res)
	}
	if err == nil || !strings.Contains(err.Error(), "exit status 3") {
		t.Errorf("Run error = %v, want exit status 3", err)
	}
	if !strings.Contains(err.Error(), "model backend exploded") {
		t.Errorf("Run error = %v, want backend stderr included", err)
	}
}

func TestRunExecErrors(t *testing.T) {
	if _, err := Run(context.Background(), nil, "prompt", nil); err == nil || !strings.Contains(err.Error(), "must name a program") {
		t.Errorf("empty argv error = %v", err)
	}
	if _, err := Run(context.Background(), []string{"/nonexistent/om-backend"}, "prompt", nil); err == nil {
		t.Error("nonexistent program: want error, got nil")
	}
}

// TestRunRefusesUnconfinedClaudeBackend pins the om-4ne runtime assertion:
// a claude CLI or wrapper with no --tools allowlist reviews the untrusted
// checkout with its CLI's default tool set, which is how a hand-run review
// came to make Bash calls and write to /tmp. config.Load hardens that away,
// so an argv like this one can only have bypassed config — refusing beats
// reviewing with an unrestricted agent. The program path does not exist, so
// the assertion is also what keeps this from reaching exec: an attempted
// spawn would report "no such file" instead.
func TestRunRefusesUnconfinedClaudeBackend(t *testing.T) {
	for _, argv := range [][]string{
		{"/nonexistent/claude-deepseek-pro", "-p"},
		{"claude", "-p"},
	} {
		res, err := Run(context.Background(), argv, "prompt", nil)
		if res != nil {
			t.Errorf("Run(%v) = %+v, want no verdict", argv, res)
		}
		if err == nil || !strings.Contains(err.Error(), "--tools") {
			t.Errorf("Run(%v) error = %v, want a refusal naming --tools", argv, err)
		}
	}
}

// TestRunTimeout: a backend that outlives its deadline is killed and
// reported as a deadline error — with whatever it said on stderr before
// dying preserved, so a backend that was failing at expiry is not masked
// as a bare timeout.
func TestRunTimeout(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 500*time.Millisecond)
	defer cancel()
	res, err := Run(ctx, []string{stubPath, "sleep"}, "prompt", nil)
	if res != nil {
		t.Errorf("got verdict %+v from timed-out backend, want none", res)
	}
	if !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("Run error = %v, want deadline exceeded", err)
	}
	if !strings.Contains(err.Error(), "still thinking") {
		t.Errorf("Run error = %v, want stderr tail retained", err)
	}
}

// TestRunTimeoutNoAPITraffic: a backend that hangs with zero output on
// either stream is reported distinctly from an ordinary timeout, so a
// human reading gate logs can tell "infra never even started" apart from
// "the model is taking a while" (om-xij).
func TestRunTimeoutNoAPITraffic(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 200*time.Millisecond)
	defer cancel()
	res, err := Run(ctx, []string{stubPath, "silent-hang"}, "prompt", nil)
	if res != nil {
		t.Errorf("got verdict %+v from timed-out backend, want none", res)
	}
	if !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("Run error = %v, want deadline exceeded", err)
	}
	if !strings.Contains(err.Error(), "no API traffic") {
		t.Errorf("Run error = %v, want it to report no API traffic", err)
	}
}

// TestRunGuardsAgainstCmuxShim: the backend spawn must always disable cmux
// hooks and strip the shim directory from PATH, regardless of what the
// parent process's environment contains — see guardedEnv (om-xij).
func TestRunGuardsAgainstCmuxShim(t *testing.T) {
	oldPath := os.Getenv("PATH")
	oldGuard, hadGuard := os.LookupEnv("CMUX_CLAUDE_HOOKS_DISABLED")
	t.Cleanup(func() {
		os.Setenv("PATH", oldPath)
		if hadGuard {
			os.Setenv("CMUX_CLAUDE_HOOKS_DISABLED", oldGuard)
		} else {
			os.Unsetenv("CMUX_CLAUDE_HOOKS_DISABLED")
		}
	})
	os.Unsetenv("CMUX_CLAUDE_HOOKS_DISABLED")
	shimDir := filepath.Join(string(filepath.Separator), "opt", "cmux-cli-shims", "bin")
	os.Setenv("PATH", shimDir+string(os.PathListSeparator)+oldPath)

	res, err := Run(context.Background(), []string{stubPath, "printenv"}, "prompt", nil)
	if err != nil {
		t.Fatalf("Run: %v", err)
	}
	if !strings.Contains(res.Summary, "hooks=1") {
		t.Errorf("summary = %q, want CMUX_CLAUDE_HOOKS_DISABLED=1 forwarded to backend", res.Summary)
	}
	if strings.Contains(res.Summary, shimDir) {
		t.Errorf("summary = %q, want %q stripped from backend PATH", res.Summary, shimDir)
	}
}

func TestRunCanceledContext(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	_, err := Run(ctx, []string{stubPath, "good"}, "prompt", nil)
	if err == nil || !strings.Contains(err.Error(), context.Canceled.Error()) {
		t.Errorf("Run error = %v, want context canceled", err)
	}
}
