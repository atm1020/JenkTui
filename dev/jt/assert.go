package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"io"
	"regexp"
	"strconv"
	"strings"
	"time"

	"github.com/atm1020/jenktui/dev/driver"
)

type multiFlag []string

func (m *multiFlag) String() string { return strings.Join(*m, ",") }

func (m *multiFlag) Set(v string) error {
	*m = append(*m, v)
	return nil
}

func cmdAssert(ctx context.Context, s *driver.Session, args []string, stdout, _ io.Writer) error {
	spec, opts, err := parseAssertArgs(args)
	if err != nil {
		return err
	}
	if _, err := s.Assert(ctx, spec, opts); err != nil {
		if errors.Is(err, driver.ErrInvalidArg) {
			return usageErr(strings.TrimPrefix(err.Error(), driver.ErrInvalidArg.Error()+": "), exampleOf(helpAssert))
		}
		return mapNotRunning(err, s.RunID())
	}
	fmt.Fprintf(stdout, "assert ok: %s\n", spec.Summary())
	return nil
}

func parseAssertArgs(args []string) (driver.CheckSpec, driver.AssertOptions, error) {
	fs := flag.NewFlagSet("assert", flag.ContinueOnError)
	fs.SetOutput(io.Discard)

	var (
		dialogTitle string
		dialogAny   bool
		dialogRe    string
		paneTitle   string
		paneRe      string
		footerFlag  bool
		screenFlag  bool
		goneFlag    bool

		present     multiFlag
		presentRe   multiFlag
		absent      multiFlag
		absentRe    multiFlag
		selected    multiFlag
		selectedRe  multiFlag
		noSelection bool
		alignSpecs  multiFlag
		notClipped  multiFlag
		noClipping  bool
		styleSpecs  multiFlag
		timeoutStr  string
		stableStr   string
		pollStr     string
	)

	fs.StringVar(&dialogTitle, "dialog", "", "exact framed dialog title")
	fs.BoolVar(&dialogAny, "dialog-any", false, "match the sole open dialog")
	fs.StringVar(&dialogRe, "dialog-re", "", "regex matching framed dialog title")
	fs.StringVar(&paneTitle, "pane", "", "exact framed pane title")
	fs.StringVar(&paneRe, "pane-re", "", "regex matching framed pane title")
	fs.BoolVar(&footerFlag, "footer", false, "target the footer bar")
	fs.BoolVar(&screenFlag, "screen", false, "target the whole screen")
	fs.BoolVar(&goneFlag, "gone", false, "assert the target dialog or pane is not present")

	fs.Var(&present, "present", "literal text must be present in region (repeatable)")
	fs.Var(&presentRe, "present-re", "regex must match in region (repeatable)")
	fs.Var(&absent, "absent", "literal text must be absent in region (repeatable)")
	fs.Var(&absentRe, "absent-re", "regex must not match in region (repeatable)")
	fs.Var(&selected, "selected", "highlighted row must contain literal text (repeatable)")
	fs.Var(&selectedRe, "selected-re", "highlighted row must match regex (repeatable)")
	fs.BoolVar(&noSelection, "no-selection", false, "no row in region may be highlighted")
	fs.Var(&alignSpecs, "align", "alignment spec: left|right|center|col=N|columns:TEXT (repeatable)")
	fs.Var(&notClipped, "not-clipped", "literal text must appear unclipped in region (repeatable)")
	fs.BoolVar(&noClipping, "no-clipping", false, "region must have no truncation ellipsis or split wide chars")
	fs.Var(&styleSpecs, "style", "style spec: attr[,attr]:TEXT (repeatable)")

	fs.StringVar(&timeoutStr, "timeout", "", "bounded readiness timeout (e.g. 5s, 500ms, or seconds)")
	fs.StringVar(&stableStr, "stable", "", "stability window duration (e.g. 500ms, 1s)")
	fs.StringVar(&pollStr, "poll", "", "poll interval override (e.g. 100ms)")

	if err := fs.Parse(args); err != nil {
		return driver.CheckSpec{}, driver.AssertOptions{}, usageErr(err.Error(), exampleOf(helpAssert))
	}
	if fs.NArg() > 0 {
		return driver.CheckSpec{}, driver.AssertOptions{}, usageErr(
			fmt.Sprintf("unexpected positional argument(s): %s", strings.Join(fs.Args(), " ")),
			exampleOf(helpAssert),
		)
	}

	// Track which region flags were explicitly provided so conflicting flags fail clearly.
	setFlags := make(map[string]bool)
	fs.Visit(func(f *flag.Flag) { setFlags[f.Name] = true })

	regionCount := 0
	for _, name := range []string{"dialog", "dialog-any", "dialog-re", "pane", "pane-re", "footer", "screen"} {
		if setFlags[name] {
			regionCount++
		}
	}
	if regionCount > 1 {
		return driver.CheckSpec{}, driver.AssertOptions{}, usageErr(
			"specify at most one region flag (--dialog, --dialog-any, --dialog-re, --pane, --pane-re, --footer, --screen)",
			exampleOf(helpAssert),
		)
	}

	var region driver.RegionSpec
	switch {
	case setFlags["dialog"]:
		if dialogTitle == "" {
			return driver.CheckSpec{}, driver.AssertOptions{}, usageErr("--dialog requires a non-empty title (use --dialog-any for any dialog)", exampleOf(helpAssert))
		}
		region = driver.DialogRegion(dialogTitle)
	case dialogAny:
		region = driver.DialogRegion("")
	case setFlags["dialog-re"]:
		re, err := regexp.Compile(dialogRe)
		if err != nil {
			return driver.CheckSpec{}, driver.AssertOptions{}, usageErr(fmt.Sprintf("bad --dialog-re: %v", err), exampleOf(helpAssert))
		}
		region = driver.DialogRegionRegex(re)
	case setFlags["pane"]:
		if paneTitle == "" {
			return driver.CheckSpec{}, driver.AssertOptions{}, usageErr("--pane requires a non-empty title", exampleOf(helpAssert))
		}
		region = driver.PaneRegion(paneTitle)
	case setFlags["pane-re"]:
		re, err := regexp.Compile(paneRe)
		if err != nil {
			return driver.CheckSpec{}, driver.AssertOptions{}, usageErr(fmt.Sprintf("bad --pane-re: %v", err), exampleOf(helpAssert))
		}
		region = driver.PaneRegionRegex(re)
	case footerFlag:
		region = driver.FooterRegion()
	default:
		_ = screenFlag
		region = driver.ScreenRegion()
	}

	var clauses []driver.Clause
	for _, text := range present {
		clauses = append(clauses, driver.Present(text))
	}
	for _, raw := range presentRe {
		re, err := regexp.Compile(raw)
		if err != nil {
			return driver.CheckSpec{}, driver.AssertOptions{}, usageErr(fmt.Sprintf("bad --present-re %q: %v", raw, err), exampleOf(helpAssert))
		}
		clauses = append(clauses, driver.PresentRegex(re))
	}
	for _, text := range absent {
		clauses = append(clauses, driver.Absent(text))
	}
	for _, raw := range absentRe {
		re, err := regexp.Compile(raw)
		if err != nil {
			return driver.CheckSpec{}, driver.AssertOptions{}, usageErr(fmt.Sprintf("bad --absent-re %q: %v", raw, err), exampleOf(helpAssert))
		}
		clauses = append(clauses, driver.AbsentRegex(re))
	}
	for _, text := range selected {
		clauses = append(clauses, driver.Selected(text))
	}
	for _, raw := range selectedRe {
		re, err := regexp.Compile(raw)
		if err != nil {
			return driver.CheckSpec{}, driver.AssertOptions{}, usageErr(fmt.Sprintf("bad --selected-re %q: %v", raw, err), exampleOf(helpAssert))
		}
		clauses = append(clauses, driver.SelectedRegex(re))
	}
	if noSelection {
		clauses = append(clauses, driver.NoSelection())
	}
	for _, raw := range alignSpecs {
		c, err := parseAlignSpec(raw)
		if err != nil {
			return driver.CheckSpec{}, driver.AssertOptions{}, usageErr(err.Error(), exampleOf(helpAssert))
		}
		clauses = append(clauses, c)
	}
	if noClipping {
		clauses = append(clauses, driver.NoClipping())
	}
	for _, text := range notClipped {
		clauses = append(clauses, driver.NotClipped(text))
	}
	for _, raw := range styleSpecs {
		c, err := parseStyleSpec(raw)
		if err != nil {
			return driver.CheckSpec{}, driver.AssertOptions{}, usageErr(err.Error(), exampleOf(helpAssert))
		}
		clauses = append(clauses, c)
	}

	opts := driver.AssertOptions{}
	if timeoutStr != "" {
		d, err := parseDurationOrSeconds(timeoutStr)
		if err != nil || d < 0 {
			return driver.CheckSpec{}, driver.AssertOptions{}, usageErr(fmt.Sprintf("bad --timeout %q: expected non-negative duration (e.g. 5s, 500ms, or 5)", timeoutStr), exampleOf(helpAssert))
		}
		opts.Timeout = d
	}
	if stableStr != "" {
		d, err := parseDurationOrSeconds(stableStr)
		if err != nil || d < 0 {
			return driver.CheckSpec{}, driver.AssertOptions{}, usageErr(fmt.Sprintf("bad --stable %q: expected non-negative duration (e.g. 500ms, 1s)", stableStr), exampleOf(helpAssert))
		}
		opts.StableFor = d
	}
	if pollStr != "" {
		d, err := parseDurationOrSeconds(pollStr)
		if err != nil || d <= 0 {
			return driver.CheckSpec{}, driver.AssertOptions{}, usageErr(fmt.Sprintf("bad --poll %q: expected positive duration (e.g. 100ms)", pollStr), exampleOf(helpAssert))
		}
		opts.PollInterval = d
	}

	spec := driver.CheckSpec{
		Region:     region,
		Clauses:    clauses,
		RegionGone: goneFlag,
	}
	if err := spec.Validate(); err != nil {
		return driver.CheckSpec{}, driver.AssertOptions{}, usageErr(strings.TrimPrefix(err.Error(), driver.ErrInvalidArg.Error()+": "), exampleOf(helpAssert))
	}
	if err := opts.Validate(); err != nil {
		return driver.CheckSpec{}, driver.AssertOptions{}, usageErr(strings.TrimPrefix(err.Error(), driver.ErrInvalidArg.Error()+": "), exampleOf(helpAssert))
	}
	return spec, opts, nil
}

func parseDurationOrSeconds(raw string) (time.Duration, error) {
	if d, err := time.ParseDuration(raw); err == nil {
		return d, nil
	}
	secs, err := strconv.ParseFloat(raw, 64)
	if err != nil {
		return 0, err
	}
	return time.Duration(secs * float64(time.Second)), nil
}

func parseAlignSpec(raw string) (driver.Clause, error) {
	kind, rest, ok := strings.Cut(raw, ":")
	if !ok || rest == "" {
		return nil, fmt.Errorf("bad --align %q: expected MODE:TEXT (e.g. left:TEXT, right:TEXT, center:TEXT, col=5:TEXT, columns:A,B)", raw)
	}
	kind = strings.TrimSpace(strings.ToLower(kind))
	switch {
	case kind == "columns":
		parts := strings.Split(rest, ",")
		if len(parts) < 2 {
			return nil, fmt.Errorf("bad --align %q: columns requires at least two comma-separated tokens", raw)
		}
		return driver.ColumnsAligned(parts...), nil
	case strings.HasPrefix(kind, "col="):
		n, err := strconv.Atoi(strings.TrimPrefix(kind, "col="))
		if err != nil || n < 0 {
			return nil, fmt.Errorf("bad --align %q: col must be a non-negative integer", raw)
		}
		return driver.AtColumn(rest, n), nil
	default:
		align, tol, err := parseAlignMode(kind)
		if err != nil {
			return nil, fmt.Errorf("bad --align %q: %w", raw, err)
		}
		return driver.Aligned(rest, align, tol), nil
	}
}

func parseAlignMode(spec string) (driver.Alignment, int, error) {
	mode := spec
	tol := -1
	if open := strings.IndexByte(spec, '('); open >= 0 && strings.HasSuffix(spec, ")") {
		n, err := strconv.Atoi(spec[open+1 : len(spec)-1])
		if err != nil || n < 0 {
			return 0, 0, fmt.Errorf("invalid alignment tolerance in %q", spec)
		}
		mode = spec[:open]
		tol = n
	}
	switch mode {
	case "left":
		if tol < 0 {
			tol = 2
		}
		return driver.AlignLeft, tol, nil
	case "right":
		if tol < 0 {
			tol = 2
		}
		return driver.AlignRight, tol, nil
	case "center":
		if tol < 0 {
			tol = 1
		}
		return driver.AlignCenter, tol, nil
	default:
		return 0, 0, fmt.Errorf("unknown alignment mode %q (use left, right, center, col=N, or columns)", mode)
	}
}

func parseStyleSpec(raw string) (driver.Clause, error) {
	attrsRaw, text, ok := strings.Cut(raw, ":")
	if !ok || strings.TrimSpace(attrsRaw) == "" || text == "" {
		return nil, fmt.Errorf("bad --style %q: expected ATTR[,ATTR]:TEXT (e.g. bold:mobile-app, fg=#f38ba8,bold:Error)", raw)
	}
	var m driver.StyleMatcher
	for part := range strings.SplitSeq(attrsRaw, ",") {
		tok := strings.TrimSpace(strings.ToLower(part))
		switch {
		case tok == "bold":
			m.Emphasis |= driver.EmphasisBold
		case tok == "not-bold":
			m.AbsentEmphasis |= driver.EmphasisBold
		case tok == "faint":
			m.Emphasis |= driver.EmphasisFaint
		case tok == "italic":
			m.Emphasis |= driver.EmphasisItalic
		case tok == "not-italic":
			m.AbsentEmphasis |= driver.EmphasisItalic
		case tok == "underline":
			m.Emphasis |= driver.EmphasisUnderline
		case tok == "reverse":
			m.Emphasis |= driver.EmphasisReverse
		case tok == "strikethrough":
			m.Emphasis |= driver.EmphasisStrikethrough
		case strings.HasPrefix(tok, "fg="):
			val := strings.TrimPrefix(tok, "fg=")
			if val == "nondefault" {
				m.RequireFG = true
			} else {
				c, err := driver.ParseColor(val)
				if err != nil {
					return nil, fmt.Errorf("bad --style %q: %w", raw, err)
				}
				m.FG = &c
			}
		case strings.HasPrefix(tok, "bg="):
			val := strings.TrimPrefix(tok, "bg=")
			if val == "nondefault" {
				m.RequireBG = true
			} else {
				c, err := driver.ParseColor(val)
				if err != nil {
					return nil, fmt.Errorf("bad --style %q: %w", raw, err)
				}
				m.BG = &c
			}
		default:
			return nil, fmt.Errorf("bad --style %q: unknown attribute %q", raw, tok)
		}
	}
	return driver.HasStyle(text, m), nil
}
