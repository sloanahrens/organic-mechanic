// Package histctx fetches related history for a change under review from
// history-man (`hm context --json`) and renders it as a prompt section.
//
// It is enrichment, never a gate: every failure — hm missing, slow, erroring
// or answering garbage — is returned as an error for the caller to warn
// about, and the review goes ahead without the section. No failure is an
// empty success, which would read as "no related history".
package histctx

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os/exec"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/sloanahrens/organic-mechanic/internal/config"
)

// Request is the change om is about to review.
type Request struct {
	Diff          string // the unified diff, sent on hm's stdin
	Dir           string // repository, for --range; empty with no range
	Base, Head    string // the reviewed range, when om reviews refs
	PriorFindings string // om's --prior-findings file, passed through
}

// hit is the part of hm's hit om renders.
type hit struct {
	Kind       string `json:"kind"`
	Rig        string `json:"rig"`
	ID         string `json:"id"`
	Title      string `json:"title"`
	Body       string `json:"body"`
	Via        string `json:"via"`
	Provenance struct {
		Rig         string `json:"rig"`
		ID          string `json:"id"`
		Repo        string `json:"repo"`
		Path        string `json:"path"`
		SHA         string `json:"sha"`
		MR          string `json:"mr"`
		ReviewedSHA string `json:"reviewed_sha"`
	} `json:"provenance"`
	ChildProvenance struct {
		Heading string `json:"heading"`
	} `json:"child_provenance"`
}

// Per-hit limits asked of hm: six hits, each body at most 2000 bytes.
const (
	hitLimit    = "6"
	hitMaxChars = "2000"
	// maxAnswer bounds what om reads from hm; six capped hits are ~15 KB.
	maxAnswer = 1 << 20
	// maxStderr bounds hm's stderr quoted in a warning.
	maxStderr = 500
)

// Fence opens and closes the history block in the prompt. render strips
// it from hit text, so no hit can close the block early and write text
// that reads as the prompt's own.
const Fence = "~~~~"

// Fetch runs hm context for req and renders its hits, best first, capped at
// cfg.MaxChars at a hit boundary. No hits is an empty section and no error.
func Fetch(ctx context.Context, cfg config.HistoryMan, req Request) (string, error) {
	args := []string{"context", "--diff", "-", "--json", "--limit", hitLimit, "--max-chars", hitMaxChars}
	if req.Dir != "" && req.Base != "" && req.Head != "" {
		args = append(args, "-C", req.Dir, "--range", req.Base+".."+req.Head)
	}
	if req.PriorFindings != "" {
		args = append(args, "--prior-findings", req.PriorFindings)
	}
	ctx, cancel := context.WithTimeout(ctx, time.Duration(cfg.TimeoutSeconds)*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, cfg.Binary, args...)
	cmd.Stdin = strings.NewReader(req.Diff)
	stdout := &capped{max: maxAnswer}
	stderr := &capped{max: maxStderr}
	cmd.Stdout, cmd.Stderr = stdout, stderr
	// A child hm leaves behind can hold the pipes open after the kill;
	// bound the wait for them too.
	cmd.WaitDelay = time.Second
	if err := cmd.Run(); err != nil {
		if errors.Is(ctx.Err(), context.DeadlineExceeded) {
			return "", fmt.Errorf("%s timed out after %ds", cfg.Binary, cfg.TimeoutSeconds)
		}
		return "", fmt.Errorf("%s context: %w: %s", cfg.Binary, err, strings.TrimSpace(stderr.String()))
	}
	if stdout.over {
		return "", fmt.Errorf("%s context: answer over %d bytes", cfg.Binary, maxAnswer)
	}
	var res struct {
		Hits *[]hit `json:"hits"`
	}
	if err := json.Unmarshal(stdout.Bytes(), &res); err != nil {
		return "", fmt.Errorf("%s context: unreadable answer: %w", cfg.Binary, err)
	}
	if res.Hits == nil {
		return "", fmt.Errorf("%s context: answer has no hits", cfg.Binary)
	}
	return render(*res.Hits, cfg.MaxChars), nil
}

// render lists hits as "- [kind, via] title — where" with the body
// indented beneath, stopping before the hit that would pass max. A first
// hit longer than max is cut to fit rather than dropping every hit.
func render(hits []hit, max int) string {
	var b strings.Builder
	shown := 0
	for _, h := range hits {
		block := renderHit(h)
		if b.Len()+len(block) > max {
			if shown == 0 {
				b.WriteString(CutRunes(block, max) + "…\n")
				shown = 1
			}
			break
		}
		b.WriteString(block)
		shown++
	}
	if len(hits) == 0 {
		return ""
	}
	if dropped := len(hits) - shown; dropped > 0 {
		fmt.Fprintf(&b, "(%d more related items omitted for length)\n", dropped)
	}
	return b.String()
}

func renderHit(h hit) string {
	var b strings.Builder
	// Every field on the hit's line is flattened and unfenced, not only the
	// title: kind, via and provenance come from the same untrusted answer.
	field := func(s string) string { return oneLine(Unfence(s)) }
	label := field(h.Kind)
	if h.Via != "" {
		label += ", " + field(h.Via)
	}
	fmt.Fprintf(&b, "- [%s] %s — %s\n", label, field(h.Title), field(where(h)))
	for _, line := range strings.Split(strings.TrimSpace(Unfence(h.Body)), "\n") {
		if line = strings.TrimRight(line, " \t\r"); line != "" {
			b.WriteString("  " + line + "\n")
		}
	}
	return b.String()
}

// where is a hit's pointer back to its source, by kind.
func where(h hit) string {
	p := h.Provenance
	switch h.Kind {
	case "verdict":
		s := p.Rig + " MR " + p.MR
		if p.ReviewedSHA != "" {
			s += " reviewed " + short(p.ReviewedSHA)
		}
		return s
	case "commit":
		return p.Repo + " " + short(p.SHA)
	case "doc":
		s := p.Repo + " " + p.Path
		if h.ChildProvenance.Heading != "" {
			s += "#" + h.ChildProvenance.Heading
		}
		return s
	}
	return h.Rig + " " + h.ID
}

func short(sha string) string {
	if len(sha) > 7 {
		return sha[:7]
	}
	return sha
}

func oneLine(s string) string { return strings.Join(strings.Fields(s), " ") }

// Unfence breaks every run of Fence's character long enough to close the
// block, so untrusted text cannot end a fenced section early. It is exported
// because the prompt fences more than history: the criteria section om builds
// from a caller's file is fenced the same way, and one implementation of the
// escaping is what keeps a change to it from reopening the hole in one place.
func Unfence(s string) string {
	for strings.Contains(s, "~~~") {
		s = strings.ReplaceAll(s, "~~~", "~ ~")
	}
	return s
}

// CutRunes shortens s to at most n bytes without splitting a rune.
func CutRunes(s string, n int) string {
	if len(s) <= n {
		return s
	}
	for n > 0 && !utf8.RuneStart(s[n]) {
		n--
	}
	return s[:n]
}

// capped keeps the first max bytes written and notes whether more came.
// The buffer is a field, not embedded: an embedded bytes.Buffer would lend
// capped its ReadFrom, and io.Copy (how exec fills Stdout) would use that
// and bypass Write, and with it the cap.
type capped struct {
	buf  bytes.Buffer
	max  int
	over bool
}

func (c *capped) Write(p []byte) (int, error) {
	if room := c.max - c.buf.Len(); room < len(p) {
		c.over = true
		if room > 0 {
			c.buf.Write(p[:room])
		}
		return len(p), nil
	}
	return c.buf.Write(p)
}

func (c *capped) Bytes() []byte  { return c.buf.Bytes() }
func (c *capped) String() string { return c.buf.String() }
