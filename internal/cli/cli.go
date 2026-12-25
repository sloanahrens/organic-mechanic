// Package cli wires om's commands end-to-end: flag parsing, config
// resolution, diff acquisition, prompt assembly, backend execution, verdict
// derivation, and output. The exit code carries the verdict — 0 approve,
// 1 request_changes, 2 execution error — so a gate can consume om with no
// output parsing at all.
package cli

import (
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/sloanahrens/organic-mechanic/internal/backend"
	"github.com/sloanahrens/organic-mechanic/internal/config"
	"github.com/sloanahrens/organic-mechanic/internal/gitdiff"
	"github.com/sloanahrens/organic-mechanic/internal/histctx"
	"github.com/sloanahrens/organic-mechanic/internal/prompt"
	"github.com/sloanahrens/organic-mechanic/internal/symclaim"
	"github.com/sloanahrens/organic-mechanic/internal/verdict"
)

// Exit codes: the CLI contract from docs/spec.md. ExitError covers both
// execution failures and usage mistakes — anything that is not a verdict.
const (
	ExitApprove        = 0
	ExitRequestChanges = 1
	ExitError          = 2
)

// The size caps shared by the caller-supplied text files (--criteria-file and
// --context-file), named together because the truncation threshold only means
// anything against the hard limit: text is cut at the first, and a file over
// the second is refused outright. 64 KiB is the point where a caller is
// handing over a document rather than the acceptance lines for one change;
// the prompt carries what fits and says so.
const (
	inputTruncateBytes = 8 << 10
	inputMaxBytes      = 64 << 10
)

// The truncation markers are the lines left in place of the text cut at
// inputTruncateBytes, so the reviewer can see the text it reads is partial
// rather than trusting a silently shortened file as the whole of it. Each
// names its own input, so a prompt carrying both tells which was cut.
var (
	criteriaTruncatedMarker = truncatedMarker("criteria")
	contextTruncatedMarker  = truncatedMarker("context")
	workTruncatedMarker     = truncatedMarkerAt("work", workTruncateBytes)
	policyTruncatedMarker   = truncatedMarkerAt("policy", policyTruncateBytes)
)

func truncatedMarker(name string) string {
	return truncatedMarkerAt(name, inputTruncateBytes)
}

func truncatedMarkerAt(name string, n int) string {
	return fmt.Sprintf("[%s truncated at %d bytes]", name, n)
}

// The work item (--bead-file) and the town policy (--policy-file) are
// documents, not acceptance lines, so each keeps more of its text before it is
// cut; a file over inputMaxBytes is refused.
const (
	workTruncateBytes   = 16 << 10
	policyTruncateBytes = 16 << 10
)

const usage = `om — editorial reviewer

Usage:
  om review (--base <ref> [--head <ref>] | --branch <name> | --stdin) [options]
  om version

Review options:
  -C <dir>            repository directory (default "."); the reviewer
                      runs here, so its file tools read this tree
  --base <ref>        review --head's changes since its merge base
                      with this ref (the diff starts at the merge base)
  --head <ref>        end of the --base diff (default "HEAD")
  --branch <name>     review the branch's changes since its merge-base
                      with the default branch
  --stdin             review a unified diff read from stdin
  --depth <d>         review depth: quick, standard, or deep
  --threshold <t>     approve threshold in [0.0, 1.0]; ignored on a rework round
  --timeout <s>       backend run timeout in whole seconds (default 300)
  --backend <arg>     reviewer command, one argv element per flag, e.g.
                      --backend claude --backend -p. Overrides the operator
                      config; the reviewed repository can never set it
  --out <file>        write the JSON verdict to a file instead of stdout
  --prior-findings <file>
                      JSON array of prior findings to classify as
                      resolved, unresolved, or regressed; naming at
                      least one makes this a rework round, which
                      approves when no major or critical finding is
                      open, whatever the score — a new minor finding
                      is reported as info
  --prior-head <sha>  sha of the last approved review; only valid with
                      --prior-findings
  --bead <id>         work item this review belongs to; named in the review
                      prompt and echoed in the verdict JSON as "bead". Must
                      match [A-Za-z0-9._-]+ and be at most 64 bytes
  --criteria-file <path>
                      file of acceptance criteria the change's author wrote;
                      given to the reviewer as untrusted text, truncated past
                      8 KiB, and refused over 64 KiB
  --context-file <path>
                      file of decisions and accepted risks recorded by the
                      work's owner; a finding that only restates a specific
                      one of them is reported as info, while a blanket
                      acceptance demotes nothing. Given to the reviewer as
                      untrusted text, truncated past 8 KiB, and refused over
                      64 KiB
  --bead-file <path>  file of the work item: the bead's goal, constraints,
                      out-of-scope limits and decision comments. Given to the
                      reviewer as untrusted text, truncated past 16 KiB, and
                      refused over 64 KiB; out-of-scope code is not a finding
  --policy-file <path>
                      file of the town's fixed review policy. Given to the
                      reviewer as untrusted text, truncated past 16 KiB, and
                      refused over 64 KiB
  --round <n>         number of this review round of the work (1 or more)
  --rounds-file <path>
                      JSON array of the earlier rounds: {round, head, findings:
                      [{id, text, outcome}]}, outcome one of fixed, accepted,
                      rebutted, open. Given to the reviewer as untrusted text;
                      the newest rounds are kept past 16 KiB, and a file over
                      64 KiB is refused
  --followup          treat the change as the fix of an om follow-up bead: a
                      review carrying only minor and info findings approves
                      whatever the score, while a major or critical finding
                      still decides on the score as usual, except on a rework round

Exit codes: 0 approve, 1 request_changes, 2 execution error.
`

// Run executes om with the given arguments and streams, returning the
// process exit code.
func Run(args []string, version string, stdin io.Reader, stdout, stderr io.Writer) int {
	if len(args) == 0 {
		return failUsage(stderr, "a command is required")
	}
	switch args[0] {
	case "version":
		fmt.Fprintln(stdout, "om version", version)
		return ExitApprove
	case "review":
		return runReview(args[1:], stdin, stdout, stderr)
	default:
		return failUsage(stderr, fmt.Sprintf("unknown command %q", args[0]))
	}
}

// runReview drives one review end-to-end and maps its outcome to an exit
// code. Every failure path reports "execution error" (or, for a config
// load failure, "config error" — see failConfig) so a gate reading stderr
// can distinguish infra trouble from an editorial rejection.
func runReview(args []string, stdin io.Reader, stdout, stderr io.Writer) int {
	fs := flag.NewFlagSet("om review", flag.ContinueOnError)
	// Discard flag's own reporting: parse failures are re-reported through
	// failUsage so they carry the "execution error" wording like every
	// other exit-2 path.
	fs.SetOutput(io.Discard)
	dir := fs.String("C", ".", "repository directory")
	base := fs.String("base", "", "base ref; the diff starts at its merge base with --head")
	head := fs.String("head", "HEAD", "head ref of the diff")
	branch := fs.String("branch", "", "branch to review against its merge-base")
	useStdin := fs.Bool("stdin", false, "read a unified diff from stdin")
	depth := fs.String("depth", "", "review depth: quick, standard, or deep")
	threshold := fs.String("threshold", "", "approve threshold in [0.0, 1.0]")
	timeout := fs.String("timeout", "", "backend run timeout in whole seconds")
	var backendArgv argvFlag
	fs.Var(&backendArgv, "backend", "reviewer command, one argv element per flag; overrides the operator config")
	outFile := fs.String("out", "", "write the JSON verdict to this file")
	priorFindingsFile := fs.String("prior-findings", "", "JSON array of prior findings to classify")
	priorHead := fs.String("prior-head", "", "sha of the last approved review")
	bead := fs.String("bead", "", "work item this review belongs to")
	criteriaFile := fs.String("criteria-file", "", "file of acceptance criteria the change's author wrote")
	contextFile := fs.String("context-file", "", "file of decisions and accepted risks recorded by the work's owner")
	beadFile := fs.String("bead-file", "", "file of the work item: its goal, constraints, scope and decision comments")
	policyFile := fs.String("policy-file", "", "file of the town's fixed review policy")
	round := fs.Int("round", 0, "number of this review round of the work (1 or more)")
	roundsFile := fs.String("rounds-file", "", "JSON array of the earlier rounds' findings and their outcomes")
	followup := fs.Bool("followup", false, "the change is the fix of an om follow-up bead: minor and info findings do not withhold approval")
	if err := fs.Parse(args); err != nil {
		return failUsage(stderr, err.Error())
	}

	forms := 0
	for _, set := range []bool{*base != "", *branch != "", *useStdin} {
		if set {
			forms++
		}
	}
	if forms != 1 {
		return failUsage(stderr, "exactly one of --base, --branch, or --stdin is required")
	}
	// --head has a default, so its value cannot tell "unset" from "HEAD";
	// Visit reports only flags that were actually set. An explicit --head
	// with --branch or --stdin would be silently ignored — reject it. --bead
	// is read the same way, for the same reason: an empty value means one
	// thing when the flag was given (a bad id) and another when it was not
	// (no id at all). --criteria-file and --context-file too: a caller that
	// passed an empty path — an unset shell variable, the shape this arrives
	// in when a gate wires it from its own bookkeeping — must be told, not
	// quietly reviewed without the text it asked to have weighed.
	headSet, beadSet, criteriaSet, contextSet := false, false, false, false
	beadFileSet, policyFileSet := false, false
	roundSet, roundsFileSet := false, false
	fs.Visit(func(f *flag.Flag) {
		switch f.Name {
		case "head":
			headSet = true
		case "bead":
			beadSet = true
		case "criteria-file":
			criteriaSet = true
		case "context-file":
			contextSet = true
		case "bead-file":
			beadFileSet = true
		case "policy-file":
			policyFileSet = true
		case "round":
			roundSet = true
		case "rounds-file":
			roundsFileSet = true
		}
	})
	if headSet && *base == "" {
		return failUsage(stderr, "--head is only valid with --base")
	}
	if *priorHead != "" && *priorFindingsFile == "" {
		return failUsage(stderr, "--prior-head is only valid with --prior-findings")
	}
	// The bead id is written into the prompt and echoed in the verdict, so it
	// is validated before anything else runs — no git, no config, no backend.
	// Only a flag that was actually set is checked: an absent --bead is not
	// an empty id, it is no id.
	if beadSet {
		if err := validateBead(*bead); err != nil {
			return failConfig(stderr, err)
		}
	}
	// The criteria text is caller-supplied like --prior-findings, and read
	// here — after flag validation, before any git or backend work — so a bad
	// path fails closed on every run rather than reviewing without the
	// criteria the caller asked to have weighed (failConfig; see its comment
	// for why a broken input source gets the config-error label).
	var criteria string
	if criteriaSet {
		text, err := readCriteriaFile(*criteriaFile)
		if err != nil {
			return failConfig(stderr, err)
		}
		criteria = text
	}
	// The recorded decisions and accepted risks are read on the same path and
	// for the same reason: a caller that wired --context-file asked for the
	// reviewer to weigh it, so a broken path is a broken invocation, not a
	// review that quietly skipped the record.
	var decisions string
	if contextSet {
		text, err := readContextFile(*contextFile)
		if err != nil {
			return failConfig(stderr, err)
		}
		decisions = text
	}

	// The work item and the town policy are read on the same path as the
	// criteria and the record: a flag that was given asked for the text to be
	// weighed, so a broken path fails the invocation. Neither flag given leaves
	// the prompt exactly as it was.
	var work, policy string
	if beadFileSet {
		text, err := readBeadFile(*beadFile)
		if err != nil {
			return failConfig(stderr, err)
		}
		work = text
	}
	if policyFileSet {
		text, err := readPolicyFile(*policyFile)
		if err != nil {
			return failConfig(stderr, err)
		}
		policy = text
	}

	// The round number and the earlier rounds are read the same way: a given
	// flag asked for them to be weighed, so a bad value or file fails the run.
	// Neither given leaves the prompt as it was.
	var roundNumber int
	var rounds []verdict.Round
	if roundSet {
		if *round < 1 {
			return failConfig(stderr, fmt.Errorf("--round must be 1 or more, got %d", *round))
		}
		roundNumber = *round
	}
	if roundsFileSet {
		parsed, err := readRoundsFile(*roundsFile)
		if err != nil {
			return failConfig(stderr, err)
		}
		rounds = parsed
	}

	var priorFindings []verdict.PriorFinding
	if *priorFindingsFile != "" {
		data, err := os.ReadFile(*priorFindingsFile)
		if err != nil {
			return fail(stderr, fmt.Errorf("reading --prior-findings: %w", err))
		}
		if err := json.Unmarshal(data, &priorFindings); err != nil {
			return fail(stderr, fmt.Errorf("parsing --prior-findings: %w", err))
		}
		if err := validatePriorFindings(priorFindings); err != nil {
			return fail(stderr, fmt.Errorf("--prior-findings: %w", err))
		}
	}
	// An empty or null --prior-findings file (a resubmit with nothing
	// carried over) must behave like no flag was given at all: the prompt
	// only adds the classification section when there is something to
	// classify (prompt.Assemble gates on the same condition), so requiring
	// prior_findings in the response here too would guarantee exit 2.
	var priorFindingIDs []string
	for _, f := range priorFindings {
		priorFindingIDs = append(priorFindingIDs, f.ID)
	}

	ov := config.Overrides{}
	if *depth != "" {
		d := config.Depth(*depth)
		ov.Depth = &d
	}
	if *threshold != "" {
		v, err := strconv.ParseFloat(*threshold, 64)
		if err != nil {
			return fail(stderr, fmt.Errorf("--threshold %q is not a number", *threshold))
		}
		ov.Threshold = &v
	}
	if *timeout != "" {
		v, err := strconv.Atoi(*timeout)
		if err != nil {
			return fail(stderr, fmt.Errorf("--timeout %q is not a whole number of seconds", *timeout))
		}
		ov.Timeout = &v
	}
	// The reviewer comes from the operator config, never from the reviewed
	// checkout. This flag is the deployment escape hatch for a caller that
	// has no operator config to place — a CI runner, a container — and is
	// safe for the same reason the file is: it comes from whoever invoked
	// om, not from the tree under review.
	if len(backendArgv) > 0 {
		ov.Backend = backendArgv
	}

	// The checkout under review, resolved once and used for both config
	// lookup and the reviewer's own working directory. It is never om's
	// cwd: a reviewer CLI rootless in the caller's tree reports the files it
	// failed to find there as facts about the repo (om-bw2) — see
	// backend.Run.
	root := repoRoot(*dir)
	cfg, err := config.Load(root, ov)
	if err != nil {
		var fileErr *config.FileError
		if errors.As(err, &fileErr) {
			return failConfig(stderr, err)
		}
		return fail(stderr, err)
	}
	// Config warnings reach the operator or they are not warnings. An
	// ignored "backend" key in a repo file silently downgrades the reviewer
	// to the built-in default at an unchanged exit code and verdict shape,
	// so with nothing printed the failure is indistinguishable from success.
	for _, w := range cfg.Warnings {
		fmt.Fprintln(stderr, "om: warning:", w)
	}
	// om withholds the caller's credential and endpoint variables from the
	// backend so the reviewer's identity cannot vary with its caller. When
	// one was actually set, say so: otherwise a deployment that credentials
	// the reviewer through the environment sees only the backend's own
	// authentication failure, with nothing pointing at om.
	for _, kv := range os.Environ() {
		name, _, ok := strings.Cut(kv, "=")
		if ok && backend.IsWithheld(name) {
			fmt.Fprintf(stderr, "om: warning: %s is set but withheld from the reviewer; declare it in the backend argv instead, e.g. \"backend\": [\"env\", \"%s=...\", \"claude\", \"-p\"]\n", name, name)
		}
	}

	var diff *gitdiff.Result
	switch {
	case *useStdin:
		diff, err = gitdiff.FromReader(stdin)
	case *branch != "":
		diff, err = gitdiff.FromBranch(*dir, *branch)
	default:
		diff, err = gitdiff.FromRefs(*dir, *base, *head)
	}
	if err != nil {
		return fail(stderr, err)
	}

	// Related history is enrichment: when history-man is configured and
	// answers, the reviewer sees it; any failure is a warning and the
	// review goes ahead unenriched, never an execution error.
	var history string
	if cfg.HistoryMan != nil {
		req := histctx.Request{Diff: diff.Text}
		if *priorFindingsFile != "" {
			// hm runs against -C <repo>; a relative path must not depend on
			// whose working directory resolves it.
			req.PriorFindings = *priorFindingsFile
			if abs, err := filepath.Abs(*priorFindingsFile); err == nil {
				req.PriorFindings = abs
			}
		}
		if *base != "" {
			req.Dir, req.Base, req.Head = root, *base, *head
		}
		if history, err = histctx.Fetch(context.Background(), *cfg.HistoryMan, req); err != nil {
			fmt.Fprintln(stderr, "om: warning: history-man context unavailable:", err)
			history = ""
		}
	}

	p, err := prompt.Assemble(prompt.Input{
		Depth:         cfg.Depth,
		Rubric:        cfg.Rubric,
		Context:       cfg.Context,
		Diff:          diff,
		PriorFindings: priorFindings,
		PriorHead:     *priorHead,
		History:       history,
		Criteria:      criteria,
		Decisions:     decisions,
		Work:          work,
		Policy:        policy,
		Round:         roundNumber,
		Rounds:        rounds,
		Bead:          *bead,

		CommitLogMaxBytes: cfg.CommitLogMaxBytes,
	})
	if err != nil {
		return fail(stderr, err)
	}

	// The timeout is what makes om safe as a gate: a hung reviewer CLI
	// becomes a bounded execution error instead of a stalled pipeline.
	ctx, cancel := context.WithTimeout(context.Background(), time.Duration(cfg.TimeoutSeconds)*time.Second)
	defer cancel()
	res, err := backend.Run(ctx, cfg.Backend, root, p, priorFindingIDs, backend.Options{})
	if err != nil {
		if errors.Is(err, context.DeadlineExceeded) {
			err = fmt.Errorf("backend timed out after %ds: %w", cfg.TimeoutSeconds, err)
		}
		return fail(stderr, err)
	}
	// A reworded prior finding keeps its id before anything below keys on it (om-zm5n).
	if len(priorFindings) > 0 {
		for _, line := range res.AdoptPriorIDs() {
			fmt.Fprintf(stderr, "om: %s\n", line)
		}
		// An accepted prior finding holds only if its quote is in the work item (om-tx4t).
		for _, line := range res.CheckAccepted(work) {
			fmt.Fprintf(stderr, "om: %s\n", line)
		}
	}

	// A reviewer that read only the diff can call a symbol undeclared that
	// lives in a file the diff does not touch: the claim is true of the diff
	// and false of the checkout, and a major blocks a landing at any score
	// (om-uen). om checks the claim against the tree the reviewer was rooted
	// in — the same tree its Read/Grep/Glob saw — and lowers to info only a
	// finding whose every named symbol is DECLARED, in a file outside the
	// changed set. A symbol the tree does not declare, or a tree om cannot
	// read, leaves the finding at the severity the reviewer gave it. A
	// critical finding on a Go file is rechecked the same way (om-wirf); a
	// critical on any other file is not.
	lowered, lerr := symclaim.Resolve(res, diff.Files, diff.Text, reviewTree{root: root})
	for _, o := range lowered {
		fmt.Fprintf(stderr, "om: finding %s lowered to info: %s — declared outside the change\n",
			o.ID, strings.Join(o.Found, ", "))
	}
	if n := len(lowered); n > 0 {
		fmt.Fprintf(stderr, "om: %d finding(s) lowered to info: %s\n", n, loweredIDs(lowered))
	}
	if lerr != nil {
		fmt.Fprintln(stderr, "om: warning: undeclared-symbol check unavailable:", lerr)
	}

	// The threshold is om's contract, not the backend's opinion: the final
	// verdict is derived from score and threshold, except a rework round,
	// which follows DeriveReworkRound. A score
	// is credited for the findings om withdrew, so a false major no longer
	// blocks the landing it was filed against, and never above what the most
	// severe finding still open allows — one code path for a review om
	// changed and one it did not.
	res.Score = verdict.Credited(res.Score, loweredFrom(lowered), res.Findings)

	// With prior findings this is a rework round, and a finding new to it
	// that is not major or critical is reported as info rather than scored —
	// the difference between a review that converges and one that reopens on
	// each round's fresh minors (om-b1h). The score is left exactly as the
	// reviewer gave it: what om can enforce here is the severity its verdict
	// reports, and the round's scoring rule reaches the reviewer as prompt
	// text. A file naming no prior findings is round 1, and this does
	// nothing.
	if len(priorFindings) > 0 {
		res.ApplyReworkRound(priorFindings)
	}

	// Minor process findings are reported at info in every round (om-ao8d).
	res.ApplyClassRule()

	// The decision reads the findings after symclaim and the rework and class
	// rules: a rework round approves when no major or critical finding is
	// open, whatever the score; --followup follows DeriveFollowup, and an
	// omitted findings member is decided by the score (om-ujoq).
	switch {
	case len(priorFindings) > 0:
		res.Verdict = res.DeriveReworkRound(cfg.Threshold, priorFindings)
	case *followup && !res.FindingsOmitted:
		res.Verdict = verdict.DeriveFollowup(res.Score, cfg.Threshold, res.Findings)
	default:
		res.Verdict = verdict.Derive(res.Score, cfg.Threshold)
	}

	// The bead is the caller's, never the reviewer's: Parse is not strict, so
	// a backend that emits its own "bead" lands in this field, and assigning
	// unconditionally is what stops a reviewer choosing which work item its
	// verdict is filed against. It is metadata — the verdict above is already
	// derived, and nothing below reads it.
	res.Bead = *bead

	if err := writeJSON(res, *outFile, stdout); err != nil {
		return fail(stderr, err)
	}
	writeHuman(stderr, res, cfg.Threshold)

	if res.Verdict == verdict.Approve {
		return ExitApprove
	}
	return ExitRequestChanges
}

// loweredFrom is the severity each finding om lowered carried, which is the
// share of the score the review gains back (verdict.Credited).
func loweredFrom(lowered []symclaim.Outcome) []verdict.Severity {
	from := make([]verdict.Severity, 0, len(lowered))
	for _, o := range lowered {
		from = append(from, o.From)
	}
	return from
}

// loweredIDs names the lowered findings, so the operator's summary says which
// findings changed severity and not only how many.
func loweredIDs(lowered []symclaim.Outcome) string {
	ids := make([]string, 0, len(lowered))
	for _, o := range lowered {
		ids = append(ids, o.ID)
	}
	return strings.Join(ids, ", ")
}

// validatePriorFindings rejects a --prior-findings entry that could never
// be classified correctly: an empty or duplicate id makes the id the
// classification hinges on ambiguous, and a missing path/title or
// unrecognized severity means the entry cannot even be rendered into the
// prompt for the reviewer to see.
func validatePriorFindings(findings []verdict.PriorFinding) error {
	seen := make(map[string]bool, len(findings))
	for i, f := range findings {
		if f.ID == "" {
			return fmt.Errorf("entry %d: id is required", i)
		}
		if seen[f.ID] {
			return fmt.Errorf("entry %d: duplicate id %q", i, f.ID)
		}
		seen[f.ID] = true
		if f.Path == "" {
			return fmt.Errorf("entry %d (id %q): path is required", i, f.ID)
		}
		if f.Title == "" {
			return fmt.Errorf("entry %d (id %q): title is required", i, f.ID)
		}
		switch f.Severity {
		case verdict.SeverityCritical, verdict.SeverityMajor, verdict.SeverityMinor, verdict.SeverityInfo:
		default:
			return fmt.Errorf("entry %d (id %q): invalid severity %q", i, f.ID, f.Severity)
		}
	}
	return nil
}

// validateBead rejects a --bead value that could not name a work item. The
// value is written verbatim into the review prompt and into the verdict JSON,
// so the charset is what keeps a caller from putting structure of its own in
// either: whitespace or punctuation could fabricate a prompt section or break
// out of the JSON string. [A-Za-z0-9._-] covers the ids the town mints
// (<prefix>-<base36>) and the 64-byte ceiling bounds what one line of a
// prompt and one JSON field can carry.
func validateBead(s string) error {
	if s == "" {
		return errors.New("--bead requires a non-empty value")
	}
	if len(s) > 64 {
		return fmt.Errorf("--bead: %d bytes is longer than the 64-byte limit", len(s))
	}
	for i := 0; i < len(s); i++ {
		c := s[i]
		switch {
		case c >= 'a' && c <= 'z', c >= 'A' && c <= 'Z', c >= '0' && c <= '9', c == '.', c == '_', c == '-':
		default:
			return fmt.Errorf("--bead %q: character %q is not allowed; use A-Za-z0-9._-", s, string(s[i]))
		}
	}
	return nil
}

// readCriteriaFile reads the --criteria-file path into the text the prompt
// carries as the author's acceptance criteria. See readInputFile.
func readCriteriaFile(path string) (string, error) {
	return readInputFile("--criteria-file", criteriaTruncatedMarker, path)
}

// readContextFile reads the --context-file path into the text the prompt
// carries as the decisions and accepted risks recorded by the work's owner.
// It is read, capped and fenced exactly like --criteria-file: the two are the
// same kind of input, and a second set of caps would be a second rule to keep
// in step.
func readContextFile(path string) (string, error) {
	return readInputFile("--context-file", contextTruncatedMarker, path)
}

// readInputFile reads a caller-supplied text file into the text the prompt
// carries. The path is resolved against om's own working directory, like
// --prior-findings and unlike -C: the file belongs to whoever invoked om, not
// to the checkout under review.
//
// Every problem is an error for failConfig rather than a review that goes
// ahead without the text: the file is caller-supplied, so a missing,
// unreadable, directory, empty, whitespace-only or oversized path is a broken
// invocation that fails the same way on every run — the determinism that earns
// the config-error label (see failConfig) — and quietly reviewing without the
// input a caller asked to have weighed is the one outcome that caller cannot
// be told about afterwards.
func readInputFile(flagName, cutMarker string, path string) (string, error) {
	return readInputFileCapped(flagName, cutMarker, inputTruncateBytes, path)
}

// readInputFileCapped is readInputFile with the cut point given: the text is
// cut at truncateBytes and refused over inputMaxBytes.
func readInputFileCapped(flagName, cutMarker string, truncateBytes int, path string) (string, error) {
	data, err := readBoundedFile(flagName, path)
	if err != nil {
		return "", err
	}
	text := string(data)
	if strings.TrimSpace(text) == "" {
		return "", fmt.Errorf("%s: %s is empty", flagName, path)
	}
	if len(text) > truncateBytes {
		text = cutUTF8(text, truncateBytes) + "\n" + cutMarker + "\n"
	}
	return text, nil
}

// readBoundedFile reads a caller-supplied file whole, refusing one that is a
// directory or over inputMaxBytes. Every error names the flag. The read is
// bounded, not just the file's reported size: the size came from a separate
// stat and the file can grow past it in between. Reading the limit plus one
// byte is what tells "exactly at the limit" from "over it".
func readBoundedFile(flagName, path string) ([]byte, error) {
	f, err := os.Open(path)
	if err != nil {
		return nil, fmt.Errorf("%s: %w", flagName, err)
	}
	defer f.Close()
	info, err := f.Stat()
	if err != nil {
		return nil, fmt.Errorf("%s: %w", flagName, err)
	}
	// A directory opens fine; reading it is an error whose text differs by
	// platform, so name the flag and the reason instead.
	if info.IsDir() {
		return nil, fmt.Errorf("%s: %s is a directory, not a file", flagName, path)
	}
	data, err := io.ReadAll(io.LimitReader(f, inputMaxBytes+1))
	if err != nil {
		return nil, fmt.Errorf("%s: %w", flagName, err)
	}
	if len(data) > inputMaxBytes {
		return nil, fmt.Errorf("%s: %s is larger than the %d-byte limit", flagName, path, inputMaxBytes)
	}
	return data, nil
}

// readRoundsFile reads the --rounds-file path into the earlier rounds. It is
// refused over inputMaxBytes and never truncated: cutting a JSON document would
// hand the reviewer a different document. The cap for what the prompt carries
// is applied when the prompt is rendered, which keeps the newest rounds.
func readRoundsFile(path string) ([]verdict.Round, error) {
	data, err := readBoundedFile("--rounds-file", path)
	if err != nil {
		return nil, err
	}
	if strings.TrimSpace(string(data)) == "" {
		return nil, fmt.Errorf("--rounds-file: %s is empty", path)
	}
	rounds, err := verdict.ParseRounds(data)
	if err != nil {
		return nil, fmt.Errorf("--rounds-file: %w", err)
	}
	return rounds, nil
}

// readBeadFile reads the --bead-file path into the work item text the prompt
// carries: the bead's goal, constraints, scope and decision comments. The cut
// is workTruncateBytes; a file over inputMaxBytes is refused.
func readBeadFile(path string) (string, error) {
	return readInputFileCapped("--bead-file", workTruncatedMarker, workTruncateBytes, path)
}

// readPolicyFile reads the --policy-file path into the town policy text the
// prompt carries: the cut is policyTruncateBytes; a file over inputMaxBytes is
// refused.
func readPolicyFile(path string) (string, error) {
	return readInputFileCapped("--policy-file", policyTruncatedMarker, policyTruncateBytes, path)
}

// cutUTF8 shortens s to at most n bytes without splitting a rune, so a
// truncated criteria text never ends in half a character.
func cutUTF8(s string, n int) string {
	if len(s) <= n {
		return s
	}
	for n > 0 && !utf8.RuneStart(s[n]) {
		n--
	}
	return s[:n]
}

// fail reports an execution error and returns the error exit code. The
// "execution error" wording is load-bearing: it is how a fail-open gate
// tells infra trouble apart from a request_changes rejection. Every
// exit-2 path must go through fail, failConfig, or failUsage.
func fail(stderr io.Writer, err error) int {
	fmt.Fprintln(stderr, "om: execution error:", err)
	return ExitError
}

// failConfig reports a *config.FileError — an unreadable or malformed
// config file, an unknown field, a conflicting field combination, or an
// out-of-range value merged from a file — under its own "config error"
// wording, distinct from fail's generic "execution error". It also carries a
// rejected --bead value (validateBead), whose label is a deliberate per-flag
// choice rather than a rule about flags: the bead id is supplied by a caller
// that wires it from its own bookkeeping, so a malformed one is a broken id
// source — the same deterministic, human-must-fix-it failure on every run —
// not the one-off typo that keeps --timeout 0 on fail's generic wording.
//
// Both labels still exit 2 and both still fail closed (om-yed: there is no
// fail-open mode), so this is not a new verdict, only a louder and more
// durable label on an existing one. The distinction matters to a gate
// consumer because a config error is deterministic — the same repo, at the
// same commit, fails the same way on every run until a human fixes it — and
// so is worth routing as its own comment on the MR bead rather than left to
// read like a transient backend flake. Getting this wrong is how two merges
// once landed with editorial review silently disabled (om-cix).
//
// config.Load's own error already names the offending file and field
// (e.g. `config: parse .om.json: json: unknown field "description"`);
// this wrapper only adds the label a gate can match on.
func failConfig(stderr io.Writer, err error) int {
	fmt.Fprintln(stderr, "om: config error:", err)
	return ExitError
}

// failUsage reports a usage mistake as an execution error, echoing the
// usage text since the caller got the command line wrong.
func failUsage(stderr io.Writer, msg string) int {
	fmt.Fprintf(stderr, "om: execution error: %s\n\n%s", msg, usage)
	return ExitError
}

// repoRoot locates the repository root named by -C: the tree config is read
// from and the directory the reviewer backend runs in, so that both hang off
// the checkout under review rather than off om's cwd. Outside a git
// repository (e.g. reviewing a stdin diff anywhere), the directory itself
// is used and only user-level config applies.
//
// The git failure is not an error here — "-C ." outside a repo is a
// supported review of a stdin diff — but it is not a silent fallback
// either: the directory that comes back is still the caller's -C, so a -C
// naming a directory that does not exist reaches exec as a chdir failure
// (exit 2) rather than quietly becoming om's cwd.
func repoRoot(dir string) string {
	out, err := exec.Command("git", "-C", dir, "rev-parse", "--show-toplevel").Output()
	if err != nil {
		return dir
	}
	return strings.TrimSpace(string(out))
}

// writeJSON emits the verdict document to outFile, or stdout when outFile
// is empty.
func writeJSON(res *verdict.Result, outFile string, stdout io.Writer) error {
	data, err := json.MarshalIndent(res, "", "  ")
	if err != nil {
		return fmt.Errorf("encoding verdict: %w", err)
	}
	data = append(data, '\n')
	if outFile == "" {
		_, err = stdout.Write(data)
		return err
	}
	if err := os.WriteFile(outFile, data, 0o644); err != nil {
		return fmt.Errorf("writing verdict: %w", err)
	}
	return nil
}

// writeHuman renders the readable summary. It goes to stderr so the same
// run serves eyes and machines: stdout stays a clean JSON document.
func writeHuman(w io.Writer, res *verdict.Result, threshold float64) {
	fmt.Fprintf(w, "om review: %s — score %.2f (threshold %.2f)\n", res.Verdict, res.Score, threshold)
	if res.Summary != "" {
		fmt.Fprintf(w, "  %s\n", res.Summary)
	}
	if len(res.Findings) > 0 {
		fmt.Fprintf(w, "  findings (%d):\n", len(res.Findings))
		for _, f := range res.Findings {
			loc := f.Path
			if f.Line > 0 {
				loc = fmt.Sprintf("%s:%d", f.Path, f.Line)
			}
			fmt.Fprintf(w, "    [%s] %s — %s: %s\n", f.Severity, loc, f.Title, f.Detail)
		}
	}
}

// argvFlag collects a repeated flag into an argv slice, one element per
// occurrence. Splitting a single string on whitespace would give the caller
// no way to express an argument that contains a space — a rubric path, a
// model name, a quoted prompt fragment — and would split it silently.
type argvFlag []string

func (a *argvFlag) String() string {
	if a == nil {
		return ""
	}
	return strings.Join(*a, " ")
}

func (a *argvFlag) Set(v string) error {
	*a = append(*a, v)
	return nil
}
