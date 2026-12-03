// Package ci pins the post-land workflow text in post-land.workflow.yml.
//
// go.mod has no YAML library, so the checks read the file line by line. They
// cover the shape this rig uses and refuse any line or key they do not
// recognise, so an unfamiliar shape fails rather than passing unexamined.
//
// The rig setting merge_queue.post_land_status_context lives outside the repo,
// so no test here can read it. The status context is the workflow name plus the
// job key, which the checks below pin.
package ci

import (
	"bytes"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"testing"
)

const (
	workflowFile = "post-land.workflow.yml"
	// liveCopy is the copy the operator commits under .forgejo/workflows. It is
	// absent until the operator commits it, and the byte comparison skips it then.
	liveCopy = "../.forgejo/workflows/post-land.yml"
)

var keyPattern = regexp.MustCompile(`^[A-Za-z][A-Za-z0-9_-]*$`)

// node is one "key: value" line. A list item's key sits two columns past its
// dash, so it shares an indent with the other keys of the same item.
type node struct {
	line   int
	indent int
	item   bool
	key    string
	value  string
}

func parse(src []byte) ([]node, error) {
	var nodes []node
	for i, raw := range strings.Split(string(src), "\n") {
		text := strings.TrimSpace(raw)
		if text == "" || strings.HasPrefix(text, "#") {
			continue
		}
		if strings.Contains(raw, "\t") {
			return nil, fmt.Errorf("line %d: tab in indentation; YAML indents with spaces", i+1)
		}
		indent := len(raw) - len(strings.TrimLeft(raw, " "))
		body := raw[indent:]
		item := false
		if rest, ok := strings.CutPrefix(body, "- "); ok {
			item, body, indent = true, rest, indent+2
		}
		key, value, ok := strings.Cut(body, ":")
		if !ok || !keyPattern.MatchString(key) {
			return nil, fmt.Errorf("line %d: %q is not a key: value line", i+1, text)
		}
		nodes = append(nodes, node{
			line:   i + 1,
			indent: indent,
			item:   item,
			key:    key,
			value:  strings.TrimSpace(value),
		})
	}
	return nodes, nil
}

// shallowest returns the least indent in block, or -1 for an empty block.
func shallowest(block []node) int {
	least := -1
	for _, n := range block {
		if least < 0 || n.indent < least {
			least = n.indent
		}
	}
	return least
}

// fields returns the direct children of a block: its entries at the shallowest indent.
func fields(block []node) []node {
	top := shallowest(block)
	var out []node
	for _, n := range block {
		if n.indent == top {
			out = append(out, n)
		}
	}
	return out
}

func keysOf(block []node) []string {
	var keys []string
	for _, n := range fields(block) {
		keys = append(keys, n.key)
	}
	return keys
}

// field returns the direct child named key, and the entries nested under it.
func field(block []node, key string) (node, []node, bool) {
	top := shallowest(block)
	for i, n := range block {
		if n.indent != top || n.key != key {
			continue
		}
		end := i + 1
		for end < len(block) && block[end].indent > top {
			end++
		}
		return n, block[i+1 : end], true
	}
	return node{}, nil, false
}

// steps splits a steps block into its list items. An item starts at a "- " line
// at the shallowest indent, and the entries after it belong to it until the next
// item. A leading entry that is not an item starts its own group, so the step
// checks refuse it instead of dropping it.
func steps(block []node) [][]node {
	top := shallowest(block)
	var groups [][]node
	for _, n := range block {
		if len(groups) == 0 || (n.item && n.indent == top) {
			groups = append(groups, nil)
		}
		groups[len(groups)-1] = append(groups[len(groups)-1], n)
	}
	return groups
}

// checkWorkflow reports the ways src departs from the pinned shape, joined into
// one error. It returns nil only when the shape holds.
func checkWorkflow(src []byte) error {
	nodes, err := parse(src)
	if err != nil {
		return err
	}
	var errs []error
	fail := func(format string, args ...any) {
		errs = append(errs, fmt.Errorf(format, args...))
	}

	for i, n := range nodes {
		if n.value != "" && i+1 < len(nodes) && nodes[i+1].indent > n.indent {
			fail("line %d: %s has a value and nested lines", n.line, n.key)
		}
		text := strings.ToLower(n.key + " " + n.value)
		for _, word := range []string{"secret", "token", "password", "credential"} {
			if strings.Contains(text, word) {
				fail("line %d: %q names a %s; the workflow holds no secrets or credentials", n.line, n.key, word)
			}
		}
	}

	for _, n := range fields(nodes) {
		if !slices.Contains([]string{"name", "on", "jobs"}, n.key) {
			fail("line %d: unexpected top-level key %q", n.line, n.key)
		}
	}
	name, _, _ := field(nodes, "name")
	if name.value != "post-land" {
		fail(`name is %q, want "post-land"`, name.value)
	}

	_, on, _ := field(nodes, "on")
	if got := keysOf(on); !slices.Equal(got, []string{"push"}) {
		fail("on must hold only push, got %v", got)
	}
	_, push, _ := field(on, "push")
	if got := keysOf(push); !slices.Equal(got, []string{"branches"}) {
		fail("push must hold only branches, got %v", got)
	}
	branches, _, _ := field(push, "branches")
	if branches.value != "[main]" {
		fail("push must target only main: branches is %q", branches.value)
	}

	_, jobs, _ := field(nodes, "jobs")
	if got := keysOf(jobs); !slices.Equal(got, []string{"check"}) {
		fail("jobs must hold exactly one job, check, got %v", got)
	}
	_, job, _ := field(jobs, "check")
	if got := keysOf(job); !slices.Equal(got, []string{"runs-on", "steps"}) {
		fail("check must hold runs-on and steps only, got %v", got)
	}
	runsOn, _, _ := field(job, "runs-on")
	if runsOn.value != "ci-aux" {
		fail("runs-on is %q, want ci-aux", runsOn.value)
	}

	_, stepsBlock, _ := field(job, "steps")
	listItems, stepItems := 0, 0
	for _, n := range nodes {
		if n.item {
			listItems++
		}
	}
	for _, n := range stepsBlock {
		if n.item {
			stepItems++
		}
	}
	if listItems != stepItems {
		fail("list items are allowed only under steps")
	}
	groups := steps(stepsBlock)
	if len(groups) != 2 {
		fail("steps must be a checkout followed by make gate; found %d steps", len(groups))
		return errors.Join(errs...)
	}
	checkout, run := groups[0], groups[1]
	if got := keysOf(checkout); !slices.Equal(got, []string{"uses", "with"}) {
		fail("checkout step must hold uses and with, got %v", got)
	}
	uses, _, _ := field(checkout, "uses")
	if uses.value != "actions/checkout@11d5960a326750d5838078e36cf38b85af677262" {
		fail("checkout step uses %q, want actions/checkout@11d5960a326750d5838078e36cf38b85af677262", uses.value)
	}
	_, with, _ := field(checkout, "with")
	if got := keysOf(with); !slices.Equal(got, []string{"fetch-depth", "fetch-tags"}) {
		fail("checkout with must hold fetch-depth and fetch-tags, got %v", got)
	}
	depth, _, _ := field(with, "fetch-depth")
	tags, _, _ := field(with, "fetch-tags")
	if depth.value != "0" || tags.value != "false" {
		fail("checkout must set fetch-depth: 0 and fetch-tags: false, got %s and %s", depth.value, tags.value)
	}

	if got := keysOf(run); !slices.Equal(got, []string{"run"}) {
		fail("make gate step must hold run only, got %v", got)
	}
	runCmd, _, _ := field(run, "run")
	if runCmd.value != "make gate" {
		fail("run step runs %q, want make gate", runCmd.value)
	}

	return errors.Join(errs...)
}

// compareLiveCopy checks that the live workflow at path is byte-identical to src
// when it exists. An absent file is not an error: the operator commits the live
// copy by hand, after this text is ready.
func compareLiveCopy(path string, src []byte) error {
	live, err := os.ReadFile(path)
	if errors.Is(err, fs.ErrNotExist) {
		return nil
	}
	if err != nil {
		return fmt.Errorf("read live copy %s: %w", path, err)
	}
	if !bytes.Equal(live, src) {
		return fmt.Errorf("%s differs from %s", path, workflowFile)
	}
	return nil
}

func readWorkflow(t *testing.T) []byte {
	t.Helper()
	src, err := os.ReadFile(workflowFile)
	if err != nil {
		t.Fatalf("read %s: %v", workflowFile, err)
	}
	return src
}

func TestWorkflowPinsShape(t *testing.T) {
	if err := checkWorkflow(readWorkflow(t)); err != nil {
		t.Fatalf("%s departs from the pinned shape:\n%v", workflowFile, err)
	}
}

func TestWorkflowRefusesDrift(t *testing.T) {
	src := string(readWorkflow(t))
	tests := []struct {
		name string
		old  string
		new  string
		want string
	}{
		{
			name: "job key renamed",
			old:  "\n  check:\n",
			new:  "\n  gate:\n",
			want: "[gate]",
		},
		{
			name: "run step removed",
			old:  "      - run: make gate\n",
			new:  "",
			want: "found 1 steps",
		},
		{
			name: "run step runs something else",
			old:  "      - run: make gate\n",
			new:  "      - run: make test\n",
			want: "make test",
		},
		{
			name: "concurrency block added at top level",
			old:  "jobs:\n",
			new:  "concurrency: post-land\njobs:\n",
			want: `unexpected top-level key "concurrency"`,
		},
		{
			name: "concurrency added under the job",
			old:  "    runs-on: ci-aux\n",
			new:  "    runs-on: ci-aux\n    concurrency: post-land\n",
			want: "check must hold runs-on and steps only",
		},
		{
			name: "list item outside steps",
			old:  "    runs-on: ci-aux\n",
			new:  "    runs-on: ci-aux\n    - env: x\n",
			want: "list items are allowed only under steps",
		},
		{
			name: "trigger widened to pull requests",
			old:  "  push:\n",
			new:  "  pull_request:\n  push:\n",
			want: "on must hold only push",
		},
		{
			name: "push targets another branch",
			old:  "    branches: [main]\n",
			new:  "    branches: [dev]\n",
			want: "[dev]",
		},
		{
			name: "step failure tolerated",
			old:  "      - run: make gate\n",
			new:  "      - run: make gate\n        continue-on-error: true\n",
			want: "continue-on-error",
		},
		{
			name: "runner changed",
			old:  "runs-on: ci-aux",
			new:  "runs-on: ubuntu-latest",
			want: "ubuntu-latest",
		},
		{
			name: "tags fetched",
			old:  "fetch-tags: false",
			new:  "fetch-tags: true",
			want: "fetch-tags: false",
		},
		{
			name: "secret read in the run step",
			old:  "run: make gate",
			new:  "run: make gate ${{ secrets.TOKEN }}",
			want: "names a secret",
		},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			edited := strings.Replace(src, tc.old, tc.new, 1)
			if edited == src {
				t.Fatalf("edit did not apply: %q is not in the workflow", tc.old)
			}
			err := checkWorkflow([]byte(edited))
			if err == nil || !strings.Contains(err.Error(), tc.want) {
				t.Fatalf("checkWorkflow error = %v, want it to contain %q", err, tc.want)
			}
		})
	}
}

func TestLiveCopyMatchesWhenPresent(t *testing.T) {
	src := readWorkflow(t)
	tests := []struct {
		name    string
		setup   func(path string) error // nil leaves the path absent
		wantErr bool
	}{
		{
			name: "not committed yet",
		},
		{
			name: "identical copy",
			setup: func(path string) error {
				return os.WriteFile(path, src, 0o644)
			},
		},
		{
			name: "edited copy",
			setup: func(path string) error {
				return os.WriteFile(path, []byte(string(src)+"# drift\n"), 0o644)
			},
			wantErr: true,
		},
		{
			name: "path is a directory",
			setup: func(path string) error {
				return os.Mkdir(path, 0o755)
			},
			wantErr: true,
		},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			path := filepath.Join(t.TempDir(), "post-land.yml")
			if tc.setup != nil {
				if err := tc.setup(path); err != nil {
					t.Fatalf("setup: %v", err)
				}
			}
			err := compareLiveCopy(path, src)
			if (err != nil) != tc.wantErr {
				t.Fatalf("compareLiveCopy error = %v, wantErr %v", err, tc.wantErr)
			}
		})
	}
}

// TestLiveCopyIsIdenticalToPinnedText runs the comparison against the repo's
// live path. The rig setting that points at the live workflow's status context
// is outside the repo and is not read here.
func TestLiveCopyIsIdenticalToPinnedText(t *testing.T) {
	if _, err := os.Stat(liveCopy); errors.Is(err, fs.ErrNotExist) {
		t.Logf("%s is not committed yet; the byte comparison is not run", liveCopy)
	}
	if err := compareLiveCopy(liveCopy, readWorkflow(t)); err != nil {
		t.Fatal(err)
	}
}
