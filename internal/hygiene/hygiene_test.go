package hygiene

import (
	"fmt"
	"slices"
	"strings"
	"testing"
	"testing/fstest"
)

// plantedName is a blocked word, built from pieces so that no test file holds
// it whole. The same goes for every fixture that would match a rule.
func plantedName() string { return "sl" + "oan" }

// plantedHandle is the GitHub handle, the one word a URL line excuses.
func plantedHandle() string { return plantedName() + "ah" + "rens" }

func TestScanReportsFindings(t *testing.T) {
	blocked := map[string]bool{HashWord(plantedName()): true}
	fsys := fstest.MapFS{
		"notes/a.txt": {Data: []byte(strings.Join([]string{
			"owner " + plantedName(),
			"path /Users/" + "jdoe/bin",
			"contact dev@" + "mail.net",
		}, "\n") + "\n")},
		"bin/tool": {Data: []byte("\x7fELF\x00" + plantedName())},
	}

	findings, err := Scan(fsys, []string{"notes/a.txt", "bin/tool"}, DefaultRules(), blocked, nil)
	if err != nil {
		t.Fatalf("Scan: %v", err)
	}
	want := []Finding{
		{Path: "notes/a.txt", Line: 1, Rule: RuleBlockedWord},
		{Path: "notes/a.txt", Line: 2, Rule: RuleHomePath},
		{Path: "notes/a.txt", Line: 3, Rule: RuleEmail},
		{Path: "bin/tool", Line: 0, Rule: RuleBinaryFile},
	}
	if !slices.Equal(findings, want) {
		t.Errorf("findings = %+v, want %+v", findings, want)
	}
}

func TestTrackedBinaryIsAFinding(t *testing.T) {
	blocked := map[string]bool{HashWord(plantedName()): true}
	// The binary holds a blocked word, but its content is never scanned: the
	// only finding is the binary itself.
	fsys := fstest.MapFS{"bin/tool": {Data: []byte("\x7fELF\x00" + plantedName())}}

	t.Run("unexcused binary is one whole-file finding", func(t *testing.T) {
		findings, err := Scan(fsys, []string{"bin/tool"}, DefaultRules(), blocked, nil)
		if err != nil {
			t.Fatalf("Scan: %v", err)
		}
		want := []Finding{{Path: "bin/tool", Line: 0, Rule: RuleBinaryFile}}
		if !slices.Equal(findings, want) {
			t.Errorf("findings = %+v, want %+v", findings, want)
		}
	})
	t.Run("binary excused by path is clean", func(t *testing.T) {
		excused := []Allow{{Path: "bin/tool", Rule: RuleBinaryFile, Reason: "icon"}}
		findings, err := Scan(fsys, []string{"bin/tool"}, DefaultRules(), blocked, excused)
		if err != nil {
			t.Fatalf("Scan: %v", err)
		}
		if len(findings) != 0 {
			t.Errorf("findings = %+v, want none: the path excuses the binary", findings)
		}
	})
}

func TestBlockedWordsWholeWord(t *testing.T) {
	blocked := map[string]bool{HashWord(plantedName()): true}
	name := plantedName()
	cases := []struct {
		line string
		want bool
	}{
		{"plain " + name, true},
		{"(" + name + ")", true},
		{name + "-be-wgs", true},
		{"crew/" + name, true},
		{name + "_x", true},
		{strings.ToUpper(name), true},
		{"x" + name, false},
		{name + "x", false},
		{name + "2x", false},
		{name + "Config", false},
		{name + "é", false},
	}
	for i, c := range cases {
		t.Run(fmt.Sprintf("case %d", i), func(t *testing.T) {
			fsys := fstest.MapFS{"a.txt": {Data: []byte(c.line + "\n")}}
			findings, err := Scan(fsys, []string{"a.txt"}, DefaultRules(), blocked, nil)
			if err != nil {
				t.Fatalf("Scan: %v", err)
			}
			if got := len(findings) == 1; got != c.want {
				t.Errorf("finding = %v, want %v (findings %+v)", got, c.want, findings)
			}
		})
	}
}

func TestAllowlistIsValid(t *testing.T) {
	emailLine := "contact dev@" + "mail.net"
	fsys := fstest.MapFS{
		"docs/a.md": {Data: []byte("intro\n" + emailLine + "\n")},
		"bin/tool":  {Data: []byte("\x7fELF\x00" + plantedName())},
		"go.mod":    {Data: []byte("module example.test/fixture\n")},
	}
	tracked := []string{"docs/a.md", "bin/tool", "go.mod"}
	lineHash := HashLine(emailLine)

	// wantReason is the refusal each bad entry must get, so that every refusal
	// branch is the one that fires. An empty wantReason means the entry passes.
	cases := []struct {
		name       string
		allow      []Allow
		wantReason string
	}{
		{"line-hashed entry on a tracked line", []Allow{{Path: "docs/a.md", Rule: RuleEmail, LineSHA256: lineHash, Reason: "fixture"}}, ""},
		{"binary entry by path", []Allow{{Path: "bin/tool", Rule: RuleBinaryFile, Reason: "icon"}}, ""},
		{"empty reason", []Allow{{Path: "docs/a.md", Rule: RuleEmail, LineSHA256: lineHash}}, "has no reason"},
		{"whitespace reason", []Allow{{Path: "docs/a.md", Rule: RuleEmail, LineSHA256: lineHash, Reason: "  "}}, "has no reason"},
		{"empty path", []Allow{{Rule: RuleEmail, LineSHA256: lineHash, Reason: "fixture"}}, "empty path"},
		{"file-scoped text excuse", []Allow{{Path: "docs/a.md", Rule: RuleEmail, Reason: "fixture"}}, "file-scoped"},
		{"stale line hash", []Allow{{Path: "docs/a.md", Rule: RuleEmail, LineSHA256: HashLine("gone"), Reason: "fixture"}}, "stale hash"},
		{"path matches no tracked file", []Allow{{Path: "gone.md", Rule: RuleEmail, LineSHA256: lineHash, Reason: "fixture"}}, "matches no tracked file"},
		{"binary excuse on a text file", []Allow{{Path: "docs/a.md", Rule: RuleBinaryFile, Reason: "icon"}}, "matches no binary file"},
		{"binary excuse carrying a line hash", []Allow{{Path: "bin/tool", Rule: RuleBinaryFile, LineSHA256: lineHash, Reason: "icon"}}, "by path only"},
		{"text excuse on a binary file", []Allow{{Path: "bin/tool", Rule: RuleEmail, LineSHA256: lineHash, Reason: "fixture"}}, "is a binary file"},
		{"unknown rule", []Allow{{Path: "docs/a.md", Rule: "made-up", LineSHA256: lineHash, Reason: "fixture"}}, "no known rule"},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			err := ValidateAllow(c.allow, fsys, tracked)
			if c.wantReason == "" {
				if err != nil {
					t.Errorf("ValidateAllow error = %v, want none", err)
				}
				return
			}
			if err == nil || !strings.Contains(err.Error(), c.wantReason) {
				t.Errorf("ValidateAllow error = %v, want a refusal containing %q", err, c.wantReason)
			}
		})
	}

	t.Run("line excuse covers only its line", func(t *testing.T) {
		blocked := map[string]bool{HashWord(plantedName()): true}
		body := fstest.MapFS{"docs/a.md": {Data: []byte(emailLine + "\n" + emailLine + " again\n")}}
		excused := []Allow{{Path: "docs/a.md", Rule: RuleEmail, LineSHA256: lineHash, Reason: "fixture"}}

		findings, err := Scan(body, []string{"docs/a.md"}, DefaultRules(), blocked, excused)
		if err != nil {
			t.Fatalf("Scan: %v", err)
		}
		want := []Finding{{Path: "docs/a.md", Line: 2, Rule: RuleEmail}}
		if !slices.Equal(findings, want) {
			t.Errorf("findings = %+v, want %+v: the excuse covers line 1 only", findings, want)
		}
	})

	t.Run("excuse names its rule", func(t *testing.T) {
		blocked := map[string]bool{HashWord(plantedName()): true}
		excused := []Allow{{Path: "docs/a.md", Rule: RuleHomePath, LineSHA256: lineHash, Reason: "fixture"}}

		findings, err := Scan(fsys, []string{"docs/a.md"}, DefaultRules(), blocked, excused)
		if err != nil {
			t.Fatalf("Scan: %v", err)
		}
		if len(findings) != 1 || findings[0].Rule != RuleEmail {
			t.Errorf("findings = %+v, want the email finding: a home-path excuse does not cover it", findings)
		}
	})
}

func TestLineExcuseCoversOnlyTheHandle(t *testing.T) {
	blocked, err := LoadEmbeddedBlocked()
	if err != nil {
		t.Fatalf("LoadEmbeddedBlocked: %v", err)
	}
	name := plantedName()
	handle := plantedHandle()
	cases := []struct {
		name string
		line string
		want []string
	}{
		{"handle in a module import is excused", `import "github.com/` + handle + `/x"`, nil},
		{"handle in a clone URL is excused", "git@github.com:" + handle + "/x.git", nil},
		{"name on a URL line is still a finding", "git@github.com:" + handle + "/x and " + name, []string{RuleBlockedWord}},
		{"email on a URL line is still a finding", "github.com/" + handle + " mail dev@" + "mail.net", []string{RuleEmail}},
		{"home path on a URL line is still a finding", "github.com/" + handle + " at /Users/" + "jdoe", []string{RuleHomePath}},
		{"handle outside a URL is a finding", "the handle alone is " + handle, []string{RuleBlockedWord}},
		{"name inside a URL is a finding", "https://github.com/" + name + "/x", []string{RuleBlockedWord}},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			fsys := fstest.MapFS{"a.go": {Data: []byte(c.line + "\n")}}
			findings, err := Scan(fsys, []string{"a.go"}, DefaultRules(), blocked, nil)
			if err != nil {
				t.Fatalf("Scan: %v", err)
			}
			var got []string
			for _, f := range findings {
				got = append(got, f.Rule)
			}
			if !slices.Equal(got, c.want) {
				t.Errorf("rules = %q, want %q", got, c.want)
			}
		})
	}
}

func TestScanRefusesUnreadableAndUnguardedInput(t *testing.T) {
	blocked := map[string]bool{HashWord(plantedName()): true}

	t.Run("missing tracked path is an error", func(t *testing.T) {
		_, err := Scan(fstest.MapFS{}, []string{"missing.txt"}, DefaultRules(), blocked, nil)
		if err == nil {
			t.Error("Scan of a missing path returned no error; it must not pass as clean")
		}
	})
	t.Run("no blocked digests is an error", func(t *testing.T) {
		fsys := fstest.MapFS{"a.txt": {Data: []byte("clean\n")}}
		if _, err := Scan(fsys, []string{"a.txt"}, DefaultRules(), nil, nil); err == nil {
			t.Error("Scan with no blocked digests returned no error; it would find nothing and read as clean")
		}
	})
	t.Run("no rules is an error", func(t *testing.T) {
		fsys := fstest.MapFS{"a.txt": {Data: []byte("clean\n")}}
		if _, err := Scan(fsys, []string{"a.txt"}, nil, blocked, nil); err == nil {
			t.Error("Scan with no rules returned no error; it would find nothing and read as clean")
		}
	})
}

func TestBlockedListHoldsOnlyDigests(t *testing.T) {
	if _, err := LoadEmbeddedBlocked(); err != nil {
		t.Fatalf("embedded blocked list: %v", err)
	}
	cases := []struct {
		name    string
		source  string
		wantErr bool
	}{
		{"digest with comments and blanks", "# note\n\n" + HashWord("x") + "\n", false},
		{"plain word is refused", plantedName() + "\n", true},
		{"comments only is refused", "# nothing here\n", true},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			_, err := LoadBlocked(strings.NewReader(c.source))
			if got := err != nil; got != c.wantErr {
				t.Errorf("LoadBlocked error = %v, want error %v", err, c.wantErr)
			}
		})
	}
}
