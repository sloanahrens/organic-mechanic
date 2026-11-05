package hygiene

import (
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"testing"
)

func TestNoOperatorNameInTree(t *testing.T) {
	wd, err := os.Getwd()
	if err != nil {
		t.Fatalf("getwd: %v", err)
	}
	root, err := FindRoot(wd)
	if err != nil {
		t.Fatalf("find repository root: %v", err)
	}
	blocked, err := LoadEmbeddedBlocked()
	if err != nil {
		t.Fatalf("load blocked list: %v", err)
	}
	tracked, err := TrackedFiles(root)
	if err != nil {
		t.Fatalf("list tracked files: %v", err)
	}
	if len(tracked) == 0 {
		t.Fatal("git lists no files in the repository: refusing to pass an empty scan")
	}
	if err := ValidateAllow(DefaultAllow, os.DirFS(root), tracked); err != nil {
		t.Fatalf("allowlist: %v", err)
	}
	findings, err := Scan(os.DirFS(root), tracked, DefaultRules(), blocked, DefaultAllow)
	if err != nil {
		t.Fatalf("scan repository: %v", err)
	}
	for _, f := range findings {
		t.Errorf("%s:%d: %s finding (matched text withheld)", f.Path, f.Line, f.Rule)
	}
}

func TestTreeScanWorksInLinkedWorktree(t *testing.T) {
	blocked := map[string]bool{HashWord(plantedName()): true}

	repo := t.TempDir()
	writeFile(t, repo, "go.mod", "module example.test/fixture\n\ngo 1.27\n")
	writeFile(t, repo, "docs/notes.md", "owner "+plantedName()+"\nhome /Users/"+"jdoe"+"\n")
	gitRun(t, repo, "init", "-q")
	gitRun(t, repo, "add", "-A")
	gitRun(t, repo, "-c", "user.name=fixture", "-c", "user.email=fixture@example.test",
		"-c", "commit.gpgsign=false", "commit", "-q", "-m", "fixture")

	wt := filepath.Join(t.TempDir(), "linked")
	gitRun(t, repo, "worktree", "add", "--detach", wt, "HEAD")
	info, err := os.Stat(filepath.Join(wt, ".git"))
	if err != nil {
		t.Fatalf("stat .git in worktree: %v", err)
	}
	if info.IsDir() {
		t.Fatal("worktree .git is a directory: the test needs a linked worktree, where it is a file")
	}

	want := scanTree(t, repo, blocked)
	got := scanTree(t, wt, blocked)
	if len(want) != 2 {
		t.Fatalf("fixture repository: got %d findings, want 2: %+v", len(want), want)
	}
	if !slices.Equal(got, want) {
		t.Errorf("linked worktree findings = %+v, want %+v", got, want)
	}

	gitRun(t, repo, "worktree", "remove", "--force", wt)
	if _, err := os.Stat(wt); !os.IsNotExist(err) {
		t.Errorf("worktree directory still present after remove: stat err = %v", err)
	}
}

// scanTree scans every file git lists in root, as the real-tree test does.
func scanTree(t *testing.T, root string, blocked map[string]bool) []Finding {
	t.Helper()
	tracked, err := TrackedFiles(root)
	if err != nil {
		t.Fatalf("list tracked files in %s: %v", root, err)
	}
	findings, err := Scan(os.DirFS(root), tracked, DefaultRules(), blocked, nil)
	if err != nil {
		t.Fatalf("scan %s: %v", root, err)
	}
	return findings
}

// gitRun runs git in dir. Its output is discarded, so a failure message names
// the arguments and never the text git printed.
func gitRun(t *testing.T, dir string, args ...string) {
	t.Helper()
	cmd := exec.Command("git", append([]string{"-C", dir}, args...)...)
	if err := cmd.Run(); err != nil {
		t.Fatalf("git %v: %v", args, err)
	}
}

func writeFile(t *testing.T, root, rel, content string) {
	t.Helper()
	path := filepath.Join(root, filepath.FromSlash(rel))
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatalf("mkdir for %s: %v", rel, err)
	}
	if err := os.WriteFile(path, []byte(content), 0o644); err != nil {
		t.Fatalf("write %s: %v", rel, err)
	}
}
