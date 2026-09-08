package scratch

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestReportingAPIKey(t *testing.T) {
	t.Run("returns error when unset", func(t *testing.T) {
		t.Setenv(apiKeyEnvVar, "")
		if _, err := ReportingAPIKey(); err == nil {
			t.Fatal("expected error when key is unset, got nil")
		}
	})

	t.Run("returns configured key", func(t *testing.T) {
		t.Setenv(apiKeyEnvVar, "test-key")
		key, err := ReportingAPIKey()
		if err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		if key != "test-key" {
			t.Fatalf("got %q, want %q", key, "test-key")
		}
	})
}

func TestRunCommand(t *testing.T) {
	t.Run("passes arguments without shell interpretation", func(t *testing.T) {
		// If a shell interpreted this argument, it would expand or split;
		// direct exec must hand it to echo verbatim.
		arg := "hello; echo injected"
		out, err := RunCommand("echo", arg)
		if err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		if strings.TrimSpace(out) != arg {
			t.Fatalf("got %q, want %q", strings.TrimSpace(out), arg)
		}
	})

	t.Run("returns error for failing command", func(t *testing.T) {
		if _, err := RunCommand("false"); err == nil {
			t.Fatal("expected error from failing command, got nil")
		}
	})
}

func TestLoadFileUnder(t *testing.T) {
	root := t.TempDir()
	content := []byte("contents\n")
	if err := os.WriteFile(filepath.Join(root, "ok.txt"), content, 0o600); err != nil {
		t.Fatal(err)
	}

	t.Run("reads file inside root", func(t *testing.T) {
		data, err := LoadFileUnder(root, "ok.txt")
		if err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		if string(data) != string(content) {
			t.Fatalf("got %q, want %q", data, content)
		}
	})

	t.Run("rejects path traversal outside root", func(t *testing.T) {
		if _, err := LoadFileUnder(root, "../"+filepath.Base(root)+"/ok.txt"); err == nil {
			t.Fatal("expected traversal to be rejected, got nil error")
		}
	})

	t.Run("returns error for missing file", func(t *testing.T) {
		if _, err := LoadFileUnder(root, "missing.txt"); err == nil {
			t.Fatal("expected error for missing file, got nil")
		}
	})
}
