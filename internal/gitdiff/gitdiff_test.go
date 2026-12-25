package gitdiff

import (
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

// git runs a git command in dir, failing the test on error. Identity is passed
// per-invocation so fixtures never depend on the host's git config.
func git(t *testing.T, dir string, args ...string) string {
	t.Helper()
	base := []string{
		"-c", "user.name=test", "-c", "user.email=test@example.com",
		"-c", "commit.gpgsign=false", "-c", "core.autocrlf=false",
	}
	cmd := exec.Command("git", append(base, args...)...)
	cmd.Dir = dir
	out, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("git %v: %v\n%s", args, err, out)
	}
	return string(out)
}

// initRepo creates a fixture repo with an initial commit on branch main.
func initRepo(t *testing.T) string {
	t.Helper()
	dir := t.TempDir()
	git(t, dir, "init", "-b", "main")
	writeFile(t, dir, "README.md", "hello\n")
	git(t, dir, "add", ".")
	git(t, dir, "commit", "-m", "initial")
	return dir
}

func writeFile(t *testing.T, dir, name, content string) {
	t.Helper()
	path := filepath.Join(dir, name)
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(content), 0o644); err != nil {
		t.Fatal(err)
	}
}

func TestFromRefsBasic(t *testing.T) {
	dir := initRepo(t)
	writeFile(t, dir, "a.txt", "one\n")
	writeFile(t, dir, "b.txt", "two\n")
	git(t, dir, "add", ".")
	git(t, dir, "commit", "-m", "add a and b")

	res, err := FromRefs(dir, "HEAD~1", "HEAD")
	if err != nil {
		t.Fatalf("FromRefs: %v", err)
	}
	if !strings.Contains(res.Text, "+one") || !strings.Contains(res.Text, "+two") {
		t.Errorf("diff text missing added lines:\n%s", res.Text)
	}
	wantFiles := []string{"a.txt", "b.txt"}
	if len(res.Files) != 2 || res.Files[0] != wantFiles[0] || res.Files[1] != wantFiles[1] {
		t.Errorf("Files = %v, want %v", res.Files, wantFiles)
	}
}

// TestFromRefsWideDiffCarriesTheWholeFunction pins the guard-line and 96 KiB
// limits of Result.Wide (om-eyrk).
func TestFromRefsWideDiffCarriesTheWholeFunction(t *testing.T) {
	t.Parallel()
	t.Run("guard line", func(t *testing.T) {
		t.Parallel()
		dir := initRepo(t)
		base := "package g\n\nfunc f() int {\n\tif guard {\n\t\treturn 0\n\t}\n\ta := 1\n\tb := 2\n\tc := 3\n\td := 4\n\treturn d + a + b + c\n}\n"
		writeFile(t, dir, "g.go", base)
		git(t, dir, "add", ".")
		git(t, dir, "commit", "-m", "add g")
		writeFile(t, dir, "g.go", strings.Replace(base, "d := 4", "d := 5", 1))
		git(t, dir, "commit", "-am", "change d")
		res, err := FromRefs(dir, "HEAD~1", "HEAD")
		if err != nil {
			t.Fatalf("FromRefs: %v", err)
		}
		if strings.Contains(res.Text, "if guard") || !strings.Contains(res.Wide, "if guard") || !strings.Contains(res.Wide, "d := 5") {
			t.Errorf("Text=%q\nWide=%q", res.Text, res.Wide)
		}
	})
	t.Run("over limit", func(t *testing.T) {
		t.Parallel()
		dir := initRepo(t)
		base := "package g\n\nfunc big() {\n" + strings.Repeat("\t_ = \""+strings.Repeat("x", 5000)+"\"\n", 20) + "\tv := 1\n\t_ = v\n}\n"
		writeFile(t, dir, "big.go", base)
		git(t, dir, "add", ".")
		git(t, dir, "commit", "-m", "add big")
		writeFile(t, dir, "big.go", strings.Replace(base, "v := 1", "v := 2", 1))
		git(t, dir, "commit", "-am", "change v")
		res, err := FromRefs(dir, "HEAD~1", "HEAD")
		if err != nil {
			t.Fatalf("FromRefs: %v", err)
		}
		if res.Wide != "" || !strings.Contains(res.Text, "+	v := 2") {
			t.Errorf("Wide=%d bytes, want empty over %d; Text=%q", len(res.Wide), maxWideDiffBytes, res.Text)
		}
	})
}

func TestFromRefsEmptyDiff(t *testing.T) {
	dir := initRepo(t)

	res, err := FromRefs(dir, "HEAD", "HEAD")
	if err != nil {
		t.Fatalf("FromRefs: %v", err)
	}
	if res.Text != "" {
		t.Errorf("Text = %q, want empty", res.Text)
	}
	if len(res.Files) != 0 {
		t.Errorf("Files = %v, want none", res.Files)
	}
}

func TestFromRefsBadRef(t *testing.T) {
	dir := initRepo(t)

	_, err := FromRefs(dir, "no-such-ref", "HEAD")
	if err == nil {
		t.Fatal("FromRefs with bad ref: want error, got nil")
	}
	if !strings.Contains(err.Error(), "no-such-ref") {
		t.Errorf("error should mention the bad ref: %v", err)
	}
}

func TestFromRefsRename(t *testing.T) {
	dir := initRepo(t)
	writeFile(t, dir, "old.txt", "stable content that git can match\nline two\nline three\n")
	git(t, dir, "add", ".")
	git(t, dir, "commit", "-m", "add old.txt")
	git(t, dir, "mv", "old.txt", "new.txt")
	git(t, dir, "commit", "-m", "rename to new.txt")

	res, err := FromRefs(dir, "HEAD~1", "HEAD")
	if err != nil {
		t.Fatalf("FromRefs: %v", err)
	}
	if !strings.Contains(res.Text, "rename from old.txt") || !strings.Contains(res.Text, "rename to new.txt") {
		t.Errorf("diff text should record the rename:\n%s", res.Text)
	}
	if len(res.Files) != 1 || res.Files[0] != "new.txt" {
		t.Errorf("Files = %v, want [new.txt] (new path for renames)", res.Files)
	}
}

func TestFromRefsMergeBaseAdvancedBase(t *testing.T) {
	dir := initRepo(t)
	git(t, dir, "checkout", "-b", "feature")
	writeFile(t, dir, "feature.txt", "feature work\n")
	git(t, dir, "add", ".")
	git(t, dir, "commit", "-m", "feature commit")
	// Advance the base past the branch point. A two-tip diff would report
	// mainline.txt as removed by the branch; a merge-base diff must not.
	git(t, dir, "checkout", "main")
	writeFile(t, dir, "mainline.txt", "later main work\n")
	git(t, dir, "add", ".")
	git(t, dir, "commit", "-m", "main moves on")

	res, err := FromRefs(dir, "main", "feature")
	if err != nil {
		t.Fatalf("FromRefs: %v", err)
	}
	if !strings.Contains(res.Text, "+feature work") {
		t.Errorf("diff should contain the branch change:\n%s", res.Text)
	}
	if strings.Contains(res.Text, "mainline.txt") {
		t.Errorf("diff must not show main's post-branch commit as removed by the branch:\n%s", res.Text)
	}
	if len(res.Files) != 1 || res.Files[0] != "feature.txt" {
		t.Errorf("Files = %v, want [feature.txt]", res.Files)
	}
	if len(res.Commits) != 1 || res.Commits[0].Subject != "feature commit" {
		t.Errorf("Commits = %+v, want only [feature commit]", res.Commits)
	}
}

func TestFromRefsBaseAncestorMatchesTwoTip(t *testing.T) {
	dir := initRepo(t)
	git(t, dir, "checkout", "-b", "feature")
	writeFile(t, dir, "feature.txt", "feature work\n")
	git(t, dir, "add", ".")
	git(t, dir, "commit", "-m", "feature commit")

	want := git(t, dir, "diff", "--no-color", "--no-ext-diff", "-M", "main", "feature", "--")

	res, err := FromRefs(dir, "main", "feature")
	if err != nil {
		t.Fatalf("FromRefs: %v", err)
	}
	if res.Text != want {
		t.Errorf("base an ancestor of head must equal the two-tip diff:\ngot:\n%s\nwant:\n%s", res.Text, want)
	}
}

func TestFromRefsNoCommonHistory(t *testing.T) {
	dir := initRepo(t)
	git(t, dir, "checkout", "--orphan", "other")
	git(t, dir, "rm", "-rf", ".")
	writeFile(t, dir, "other.txt", "unrelated history\n")
	git(t, dir, "add", ".")
	git(t, dir, "commit", "-m", "unrelated root")

	_, err := FromRefs(dir, "main", "other")
	if err == nil {
		t.Fatal("FromRefs with no common history: want error, got nil")
	}
	if !strings.Contains(err.Error(), "main") || !strings.Contains(err.Error(), "other") {
		t.Errorf("error should name both refs: %v", err)
	}
}

func TestFromBranchUsesMergeBase(t *testing.T) {
	dir := initRepo(t)
	git(t, dir, "checkout", "-b", "feature")
	writeFile(t, dir, "feature.txt", "feature work\n")
	git(t, dir, "add", ".")
	git(t, dir, "commit", "-m", "feature commit")
	// Advance main past the branch point; this change must NOT appear in
	// the branch diff (merge-base semantics, not tip-vs-tip).
	git(t, dir, "checkout", "main")
	writeFile(t, dir, "mainline.txt", "later main work\n")
	git(t, dir, "add", ".")
	git(t, dir, "commit", "-m", "main moves on")
	git(t, dir, "checkout", "feature")

	res, err := FromBranch(dir, "feature")
	if err != nil {
		t.Fatalf("FromBranch: %v", err)
	}
	if !strings.Contains(res.Text, "+feature work") {
		t.Errorf("diff should contain the branch change:\n%s", res.Text)
	}
	if strings.Contains(res.Text, "mainline.txt") {
		t.Errorf("diff must not include main's post-branch commit:\n%s", res.Text)
	}
	if len(res.Files) != 1 || res.Files[0] != "feature.txt" {
		t.Errorf("Files = %v, want [feature.txt]", res.Files)
	}
}

func TestFromBranchMasterFallback(t *testing.T) {
	dir := t.TempDir()
	git(t, dir, "init", "-b", "master")
	writeFile(t, dir, "README.md", "hello\n")
	git(t, dir, "add", ".")
	git(t, dir, "commit", "-m", "initial")
	git(t, dir, "checkout", "-b", "feature")
	writeFile(t, dir, "feature.txt", "feature work\n")
	git(t, dir, "add", ".")
	git(t, dir, "commit", "-m", "feature commit")

	res, err := FromBranch(dir, "feature")
	if err != nil {
		t.Fatalf("FromBranch: %v", err)
	}
	if len(res.Files) != 1 || res.Files[0] != "feature.txt" {
		t.Errorf("Files = %v, want [feature.txt]", res.Files)
	}
}

func TestFromBranchNoDefaultBranch(t *testing.T) {
	dir := t.TempDir()
	git(t, dir, "init", "-b", "trunk")
	writeFile(t, dir, "README.md", "hello\n")
	git(t, dir, "add", ".")
	git(t, dir, "commit", "-m", "initial")

	_, err := FromBranch(dir, "trunk")
	if err == nil {
		t.Fatal("FromBranch without main/master/origin: want error, got nil")
	}
	if !strings.Contains(err.Error(), "default branch") {
		t.Errorf("error should explain the default-branch failure: %v", err)
	}
}

func TestFromBranchBadBranch(t *testing.T) {
	dir := initRepo(t)

	_, err := FromBranch(dir, "no-such-branch")
	if err == nil {
		t.Fatal("FromBranch with bad branch: want error, got nil")
	}
}

func TestFromReaderBasic(t *testing.T) {
	diff := `diff --git a/a.txt b/a.txt
index e69de29..d00491f 100644
--- a/a.txt
+++ b/a.txt
@@ -0,0 +1 @@
+one
diff --git a/dir/b.txt b/dir/b.txt
index e69de29..0cfbf08 100644
--- a/dir/b.txt
+++ b/dir/b.txt
@@ -0,0 +1 @@
+two
`
	res, err := FromReader(strings.NewReader(diff))
	if err != nil {
		t.Fatalf("FromReader: %v", err)
	}
	if res.Text != diff {
		t.Errorf("Text should be the input diff verbatim")
	}
	want := []string{"a.txt", "dir/b.txt"}
	if len(res.Files) != 2 || res.Files[0] != want[0] || res.Files[1] != want[1] {
		t.Errorf("Files = %v, want %v", res.Files, want)
	}
}

func TestFromReaderRename(t *testing.T) {
	diff := `diff --git a/old.txt b/new.txt
similarity index 100%
rename from old.txt
rename to new.txt
`
	res, err := FromReader(strings.NewReader(diff))
	if err != nil {
		t.Fatalf("FromReader: %v", err)
	}
	if len(res.Files) != 1 || res.Files[0] != "new.txt" {
		t.Errorf("Files = %v, want [new.txt] (new path for renames)", res.Files)
	}
}

func TestFromReaderBinaryAndDeletion(t *testing.T) {
	diff := `diff --git a/blob.bin b/blob.bin
new file mode 100644
index 0000000..ce542ef
Binary files /dev/null and b/blob.bin differ
diff --git a/gone.txt b/gone.txt
deleted file mode 100644
index d00491f..0000000
--- a/gone.txt
+++ /dev/null
@@ -1 +0,0 @@
-one
`
	res, err := FromReader(strings.NewReader(diff))
	if err != nil {
		t.Fatalf("FromReader: %v", err)
	}
	want := []string{"blob.bin", "gone.txt"}
	if len(res.Files) != 2 || res.Files[0] != want[0] || res.Files[1] != want[1] {
		t.Errorf("Files = %v, want %v", res.Files, want)
	}
}

func TestFromReaderQuotedPath(t *testing.T) {
	// git C-quotes paths containing special characters (here a tab).
	diff := "diff --git \"a/wei\\trd.txt\" \"b/wei\\trd.txt\"\n" +
		"index e69de29..d00491f 100644\n" +
		"--- \"a/wei\\trd.txt\"\n" +
		"+++ \"b/wei\\trd.txt\"\n" +
		"@@ -0,0 +1 @@\n" +
		"+one\n"
	res, err := FromReader(strings.NewReader(diff))
	if err != nil {
		t.Fatalf("FromReader: %v", err)
	}
	if len(res.Files) != 1 || res.Files[0] != "wei\trd.txt" {
		t.Errorf("Files = %v, want [wei\\trd.txt] unquoted", res.Files)
	}
}

func TestFromReaderEmpty(t *testing.T) {
	res, err := FromReader(strings.NewReader(""))
	if err != nil {
		t.Fatalf("FromReader: %v", err)
	}
	if res.Text != "" || len(res.Files) != 0 {
		t.Errorf("empty input: Text=%q Files=%v, want empty", res.Text, res.Files)
	}
}

// TestRoundTrip feeds a git-produced diff back through FromReader and
// requires the same file list FromRefs reported — the stdin parser must not
// diverge from git's own accounting.
func TestRoundTrip(t *testing.T) {
	dir := initRepo(t)
	writeFile(t, dir, "old.txt", "stable content that git can match\nline two\nline three\n")
	if err := os.WriteFile(filepath.Join(dir, "blob.bin"), []byte{0x00, 0x01, 0xff}, 0o644); err != nil {
		t.Fatal(err)
	}
	git(t, dir, "add", ".")
	git(t, dir, "commit", "-m", "setup")
	git(t, dir, "mv", "old.txt", "renamed.txt")
	if err := os.WriteFile(filepath.Join(dir, "blob.bin"), []byte{0xfe, 0xfd, 0x02}, 0o644); err != nil {
		t.Fatal(err)
	}
	writeFile(t, dir, "README.md", "hello edited\n")
	git(t, dir, "add", ".")
	git(t, dir, "commit", "-m", "rename, binary change, edit")

	fromRefs, err := FromRefs(dir, "HEAD~1", "HEAD")
	if err != nil {
		t.Fatalf("FromRefs: %v", err)
	}
	fromReader, err := FromReader(strings.NewReader(fromRefs.Text))
	if err != nil {
		t.Fatalf("FromReader: %v", err)
	}
	if len(fromReader.Files) != len(fromRefs.Files) {
		t.Fatalf("file lists diverge: FromRefs=%v FromReader=%v", fromRefs.Files, fromReader.Files)
	}
	for i := range fromRefs.Files {
		if fromReader.Files[i] != fromRefs.Files[i] {
			t.Errorf("file %d: FromRefs=%q FromReader=%q", i, fromRefs.Files[i], fromReader.Files[i])
		}
	}
	if fromReader.Text != fromRefs.Text {
		t.Error("FromReader should preserve diff text verbatim")
	}
}

func TestFromRefsBinaryFile(t *testing.T) {
	dir := initRepo(t)
	if err := os.WriteFile(filepath.Join(dir, "blob.bin"), []byte{0x00, 0x01, 0xff, 0xfe, 0x00}, 0o644); err != nil {
		t.Fatal(err)
	}
	git(t, dir, "add", ".")
	git(t, dir, "commit", "-m", "add binary")

	res, err := FromRefs(dir, "HEAD~1", "HEAD")
	if err != nil {
		t.Fatalf("FromRefs: %v", err)
	}
	if !strings.Contains(res.Text, "Binary files") {
		t.Errorf("diff text should mark binary change:\n%s", res.Text)
	}
	if len(res.Files) != 1 || res.Files[0] != "blob.bin" {
		t.Errorf("Files = %v, want [blob.bin]", res.Files)
	}
}

func TestFromRefsCommitsOldestFirstWithBodies(t *testing.T) {
	dir := initRepo(t)
	writeFile(t, dir, "a.txt", "one\n")
	git(t, dir, "add", ".")
	git(t, dir, "commit", "-m", "add a", "-m", "First paragraph.\n\nSecond paragraph (om-t2t).")
	writeFile(t, dir, "b.txt", "two\n")
	git(t, dir, "add", ".")
	git(t, dir, "commit", "-m", "add b")

	res, err := FromRefs(dir, "HEAD~2", "HEAD")
	if err != nil {
		t.Fatalf("FromRefs: %v", err)
	}
	if len(res.Commits) != 2 {
		t.Fatalf("Commits = %+v, want 2", res.Commits)
	}
	first, second := res.Commits[0], res.Commits[1]
	if first.Subject != "add a" || first.Body != "First paragraph.\n\nSecond paragraph (om-t2t)." {
		t.Errorf("first commit = %+v", first)
	}
	if second.Subject != "add b" || second.Body != "" {
		t.Errorf("second commit = %+v, want subject only", second)
	}
	if first.SHA == "" || first.SHA == second.SHA {
		t.Errorf("shas = %q, %q; want distinct and non-empty", first.SHA, second.SHA)
	}
}

func TestFromBranchCommitsStopAtMergeBase(t *testing.T) {
	dir := initRepo(t)
	git(t, dir, "checkout", "-b", "feature")
	writeFile(t, dir, "a.txt", "one\n")
	git(t, dir, "add", ".")
	git(t, dir, "commit", "-m", "feature work", "-m", "why")
	git(t, dir, "checkout", "main")
	writeFile(t, dir, "m.txt", "main\n")
	git(t, dir, "add", ".")
	git(t, dir, "commit", "-m", "main moved on")

	res, err := FromBranch(dir, "feature")
	if err != nil {
		t.Fatalf("FromBranch: %v", err)
	}
	if len(res.Commits) != 1 || res.Commits[0].Subject != "feature work" || res.Commits[0].Body != "why" {
		t.Errorf("Commits = %+v, want only the branch's own commit", res.Commits)
	}
}

func TestFromRefsEmptyRangeHasNoCommits(t *testing.T) {
	dir := initRepo(t)
	res, err := FromRefs(dir, "HEAD", "HEAD")
	if err != nil {
		t.Fatalf("FromRefs: %v", err)
	}
	if len(res.Commits) != 0 {
		t.Errorf("Commits = %+v, want none", res.Commits)
	}
}

func TestFromReaderHasNoCommits(t *testing.T) {
	res, err := FromReader(strings.NewReader("diff --git a/x b/x\n"))
	if err != nil {
		t.Fatal(err)
	}
	if res.Commits != nil {
		t.Errorf("Commits = %+v, want nil: a stream carries no history", res.Commits)
	}
}

// parseLog is the fake-git seam: it takes git's output as a string, so the
// record framing is tested without running git.
func TestParseLog(t *testing.T) {
	out := "aaa1111\x1fadd x\x1fbody line\n\nmore\n\x1e\nbbb2222\x1fno body\x1f\x1e\n"
	got := parseLog(out)
	want := []Commit{
		{SHA: "aaa1111", Subject: "add x", Body: "body line\n\nmore"},
		{SHA: "bbb2222", Subject: "no body"},
	}
	if len(got) != len(want) || got[0] != want[0] || got[1] != want[1] {
		t.Errorf("parseLog = %+v, want %+v", got, want)
	}
	if got := parseLog(""); len(got) != 0 {
		t.Errorf("parseLog(\"\") = %+v, want none", got)
	}
}

// fakeGit is a Runner whose answer the test writes down, and which records the
// arguments git was asked for. Nothing here starts a process: the real binary
// is exercised by the e2e review tests, which is where a change to git grep's
// framing would show up.
type fakeGit struct {
	stdout string
	stderr string
	exit   int
	err    error

	gotDir  string
	gotArgs []string
}

func (f *fakeGit) run(dir string, args ...string) (string, string, int, error) {
	f.gotDir, f.gotArgs = dir, args
	return f.stdout, f.stderr, f.exit, f.err
}

// TestOccurrences pins the framing and the failure reading that check a
// reviewer's "undeclared" claim against the review tree (om-uen). The bytes
// are the ones git grep -n -z writes: path NUL line NUL text NEWLINE.
func TestOccurrences(t *testing.T) {
	t.Run("reads path, line and text of every match", func(t *testing.T) {
		// A path holding a colon is why the separators are NUL: split on the
		// colon instead and this record names the wrong file, so a claim about
		// a symbol in it is checked against a path that does not exist.
		f := &fakeGit{stdout: "internal/util/decl.go\x0041\x00type failingWriter struct{}\n" +
			"cmd/a:b.go\x0012\x00failingWriter{}\n"}
		got, err := occurrences(f.run, "/checkout", "failingWriter")
		if err != nil {
			t.Fatalf("occurrences: %v", err)
		}
		want := []Match{
			{Path: "internal/util/decl.go", Line: 41, Text: "type failingWriter struct{}"},
			{Path: "cmd/a:b.go", Line: 12, Text: "failingWriter{}"},
		}
		if len(got) != len(want) {
			t.Fatalf("occurrences = %+v, want %+v", got, want)
		}
		for i := range want {
			if got[i] != want[i] {
				t.Errorf("match %d = %+v, want %+v", i, got[i], want[i])
			}
		}
		if f.gotDir != "/checkout" {
			t.Errorf("git ran in %q, want the review tree", f.gotDir)
		}
	})

	t.Run("asks for a literal whole word in the working tree", func(t *testing.T) {
		f := &fakeGit{}
		if _, err := occurrences(f.run, "/checkout", "failingWriter"); err != nil {
			t.Fatalf("occurrences: %v", err)
		}
		joined := strings.Join(f.gotArgs, " ")
		for _, want := range []string{"grep", "--untracked", "-w", "-F", "-- failingWriter"} {
			if !strings.Contains(joined, want) {
				t.Errorf("git args %q do not ask for %q", joined, want)
			}
		}
	})

	t.Run("no match is an answer, not an error", func(t *testing.T) {
		got, err := occurrences((&fakeGit{exit: 1}).run, "/checkout", "failingWriter")
		if err != nil {
			t.Fatalf("occurrences: %v", err)
		}
		if len(got) != 0 {
			t.Errorf("occurrences = %+v, want none", got)
		}
	})

	t.Run("a failed lookup is an error, never an absent symbol", func(t *testing.T) {
		// git grep exits 1 with something on stderr when it could not look
		// (outside a repository, for one), and reading that as "no match"
		// would lower a finding on a tree nobody read.
		_, err := occurrences((&fakeGit{exit: 1, stderr: "fatal: not a git repository"}).run, "/checkout", "failingWriter")
		if err == nil {
			t.Fatal("a grep that failed with a message returned no error")
		}
		if !strings.Contains(err.Error(), "not a git repository") {
			t.Errorf("error = %v, want git's own explanation", err)
		}
	})

	t.Run("git that cannot start is an error", func(t *testing.T) {
		if _, err := occurrences((&fakeGit{exit: -1, err: errors.New("exec: git: not found")}).run, "/checkout", "failingWriter"); err == nil {
			t.Fatal("a git that could not be run returned no error")
		}
	})

	t.Run("a record without its separators is a failure, not a match", func(t *testing.T) {
		_, err := occurrences((&fakeGit{stdout: "decl.go\x0041\x00type failingWriter struct{}\nnot a record\n"}).run, "/checkout", "failingWriter")
		if err == nil {
			t.Fatal("a malformed record was read as a match")
		}
		if strings.Contains(err.Error(), "not a record") {
			t.Errorf("error = %v, want it to leave the reviewed tree's text out", err)
		}
	})

	t.Run("an empty word is refused", func(t *testing.T) {
		if _, err := occurrences((&fakeGit{}).run, "/checkout", ""); err == nil {
			t.Fatal("an empty word was searched for")
		}
	})
}
