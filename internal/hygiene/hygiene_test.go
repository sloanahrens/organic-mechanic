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
	}

	findings, err := Scan(fsys, []string{"notes/a.txt"}, DefaultRules(), blocked, nil)
	if err != nil {
		t.Fatalf("Scan: %v", err)
	}
	want := []Finding{
		{Path: "notes/a.txt", Line: 1, Rule: RuleBlockedWord},
		{Path: "notes/a.txt", Line: 2, Rule: RuleHomePath},
		{Path: "notes/a.txt", Line: 3, Rule: RuleEmail},
	}
	if !slices.Equal(findings, want) {
		t.Errorf("findings = %+v, want %+v", findings, want)
	}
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
		{strings.ToUpper(name), true},
		{"x" + name, false},
		{name + "x", false},
		{name + "Config", false},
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
	tracked := []string{"docs/a.md", "go.mod"}

	cases := []struct {
		name    string
		allow   []Allow
		wantErr bool
	}{
		{"reasoned entry on a tracked file", []Allow{{Path: "docs/a.md", Rule: RuleEmail, Reason: "fixture"}}, false},
		{"reasoned prefix over tracked files", []Allow{{Path: "docs/", Rule: RuleEmail, Reason: "fixture"}}, false},
		{"empty reason", []Allow{{Path: "docs/a.md", Rule: RuleEmail}}, true},
		{"whitespace reason", []Allow{{Path: "docs/a.md", Rule: RuleEmail, Reason: "  "}}, true},
		{"file matches no tracked file", []Allow{{Path: "gone.md", Rule: RuleEmail, Reason: "fixture"}}, true},
		{"prefix matches no tracked file", []Allow{{Path: "scratch/", Rule: RuleEmail, Reason: "fixture"}}, true},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			err := ValidateAllow(c.allow, tracked)
			if got := err != nil; got != c.wantErr {
				t.Errorf("ValidateAllow error = %v, want error %v", err, c.wantErr)
			}
		})
	}

	t.Run("entry excuses only its rule", func(t *testing.T) {
		blocked := map[string]bool{HashWord(plantedName()): true}
		fsys := fstest.MapFS{"docs/a.md": {Data: []byte("contact dev@" + "mail.net\n")}}
		excused := []Allow{{Path: "docs/a.md", Rule: RuleEmail, Reason: "fixture"}}

		findings, err := Scan(fsys, []string{"docs/a.md"}, DefaultRules(), blocked, excused)
		if err != nil {
			t.Fatalf("Scan: %v", err)
		}
		if len(findings) != 0 {
			t.Errorf("findings = %+v, want none: the email rule is excused", findings)
		}

		other := []Allow{{Path: "docs/a.md", Rule: RuleHomePath, Reason: "fixture"}}
		findings, err = Scan(fsys, []string{"docs/a.md"}, DefaultRules(), blocked, other)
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
