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

func TestRunCanceledContext(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	_, err := Run(ctx, []string{stubPath, "good"}, "prompt", nil)
	if err == nil || !strings.Contains(err.Error(), context.Canceled.Error()) {
		t.Errorf("Run error = %v, want context canceled", err)
	}
}
