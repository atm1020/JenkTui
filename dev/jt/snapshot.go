package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"io"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"

	"github.com/atm1020/jenktui/dev/driver"
)

var snapshotNameRe = regexp.MustCompile(`^[A-Za-z0-9._-]+$`)

func cmdSnapshot(ctx context.Context, s *driver.Session, args []string, stdout, stderr io.Writer) error {
	name, opts, dir, err := parseSnapshotArgs(args)
	if err != nil {
		return err
	}
	basePath := filepath.Join(dir, name)
	if opts.EvidenceDir == "" && !opts.Update {
		opts.EvidenceDir = filepath.Join(s.EvidenceDir(), "snapshot-diff", name)
	}
	opts.Name = name

	res, err := s.CompareSnapshot(ctx, basePath, opts)
	if err != nil {
		if errors.Is(err, driver.ErrSnapshotMismatch) {
			fmt.Fprint(stderr, driver.FormatDiff(res))
			if res.Evidence != nil {
				fmt.Fprintf(stderr, "evidence:\n  expected: %s (%s)\n  actual:   %s (%s)\n  diff:     %s (%s)\n  summary:  %s\n",
					res.Evidence.ExpectedTxt, res.Evidence.ExpectedANSI,
					res.Evidence.ActualTxt, res.Evidence.ActualANSI,
					res.Evidence.DiffTxt, res.Evidence.DiffANSI,
					res.Evidence.SummaryJSON,
				)
			}
			return err
		}
		if errors.Is(err, driver.ErrInvalidArg) {
			return usageErr(strings.TrimPrefix(err.Error(), driver.ErrInvalidArg.Error()+": "), exampleOf(helpSnapshot))
		}
		return mapNotRunning(err, s.RunID())
	}
	if res.Updated {
		fmt.Fprintf(stdout, "snapshot updated: %s (%dx%d) -> %s\n", name, res.ActualW, res.ActualH, basePath)
		return nil
	}
	fmt.Fprintf(stdout, "snapshot ok: %s (%s)\n", name, res.Summary)
	return nil
}

func parseSnapshotArgs(args []string) (string, driver.SnapshotOptions, string, error) {
	if len(args) == 0 {
		return "", driver.SnapshotOptions{}, "", usageErr("snapshot needs a NAME", exampleOf(helpSnapshot))
	}
	name := args[0]
	if name == "." || name == ".." || !snapshotNameRe.MatchString(name) {
		return "", driver.SnapshotOptions{}, "", usageErr(
			fmt.Sprintf("snapshot NAME %q must match [A-Za-z0-9._-]+ (not . or ..)", name),
			exampleOf(helpSnapshot),
		)
	}

	fs := flag.NewFlagSet("snapshot", flag.ContinueOnError)
	fs.SetOutput(io.Discard)

	var (
		dir         string
		evidenceDir string
		update      bool
		dialogTitle string
		dialogAny   bool
		dialogRe    string
		paneTitle   string
		paneRe      string
		footerFlag  bool
		screenFlag  bool
		maskSpecs   multiFlag
	)

	fs.StringVar(&dir, "dir", "", "baseline directory (required)")
	fs.StringVar(&evidenceDir, "evidence", "", "directory for expected/actual/diff mismatch evidence")
	fs.BoolVar(&update, "update", false, "explicitly create/update baseline locally (forbidden in CI)")
	fs.StringVar(&dialogTitle, "dialog", "", "exact framed dialog title")
	fs.BoolVar(&dialogAny, "dialog-any", false, "match the sole open dialog")
	fs.StringVar(&dialogRe, "dialog-re", "", "regex matching framed dialog title")
	fs.StringVar(&paneTitle, "pane", "", "exact framed pane title")
	fs.StringVar(&paneRe, "pane-re", "", "regex matching framed pane title")
	fs.BoolVar(&footerFlag, "footer", false, "target the footer bar")
	fs.BoolVar(&screenFlag, "screen", false, "target the whole screen")
	fs.Var(&maskSpecs, "mask", "documented dynamic mask: x,y,w,h:REASON (repeatable)")

	if err := fs.Parse(args[1:]); err != nil {
		return "", driver.SnapshotOptions{}, "", usageErr(err.Error(), exampleOf(helpSnapshot))
	}
	if fs.NArg() > 0 {
		return "", driver.SnapshotOptions{}, "", usageErr(
			fmt.Sprintf("unexpected positional argument(s): %s", strings.Join(fs.Args(), " ")),
			exampleOf(helpSnapshot),
		)
	}
	if strings.TrimSpace(dir) == "" {
		return "", driver.SnapshotOptions{}, "", usageErr("--dir is required", exampleOf(helpSnapshot))
	}

	setFlags := make(map[string]bool)
	fs.Visit(func(f *flag.Flag) { setFlags[f.Name] = true })

	regionCount := 0
	for _, flagName := range []string{"dialog", "dialog-any", "dialog-re", "pane", "pane-re", "footer", "screen"} {
		if setFlags[flagName] {
			regionCount++
		}
	}
	if regionCount > 1 {
		return "", driver.SnapshotOptions{}, "", usageErr(
			"specify at most one region flag (--dialog, --dialog-any, --dialog-re, --pane, --pane-re, --footer, --screen)",
			exampleOf(helpSnapshot),
		)
	}

	var region driver.RegionSpec
	switch {
	case setFlags["dialog"]:
		if dialogTitle == "" {
			return "", driver.SnapshotOptions{}, "", usageErr("--dialog requires a non-empty title", exampleOf(helpSnapshot))
		}
		region = driver.DialogRegion(dialogTitle)
	case dialogAny:
		region = driver.DialogRegion("")
	case setFlags["dialog-re"]:
		re, err := regexp.Compile(dialogRe)
		if err != nil {
			return "", driver.SnapshotOptions{}, "", usageErr(fmt.Sprintf("bad --dialog-re: %v", err), exampleOf(helpSnapshot))
		}
		region = driver.DialogRegionRegex(re)
	case setFlags["pane"]:
		if paneTitle == "" {
			return "", driver.SnapshotOptions{}, "", usageErr("--pane requires a non-empty title", exampleOf(helpSnapshot))
		}
		region = driver.PaneRegion(paneTitle)
	case setFlags["pane-re"]:
		re, err := regexp.Compile(paneRe)
		if err != nil {
			return "", driver.SnapshotOptions{}, "", usageErr(fmt.Sprintf("bad --pane-re: %v", err), exampleOf(helpSnapshot))
		}
		region = driver.PaneRegionRegex(re)
	case footerFlag:
		region = driver.FooterRegion()
	default:
		_ = screenFlag
		region = driver.ScreenRegion()
	}

	var masks []driver.SnapshotMask
	for _, raw := range maskSpecs {
		m, err := parseMaskSpec(raw)
		if err != nil {
			return "", driver.SnapshotOptions{}, "", usageErr(err.Error(), exampleOf(helpSnapshot))
		}
		masks = append(masks, m)
	}

	return name, driver.SnapshotOptions{
		Name:        name,
		Region:      region,
		Masks:       masks,
		Update:      update,
		EvidenceDir: evidenceDir,
	}, dir, nil
}

func parseMaskSpec(raw string) (driver.SnapshotMask, error) {
	coordsRaw, reason, ok := strings.Cut(raw, ":")
	if !ok || strings.TrimSpace(reason) == "" {
		return driver.SnapshotMask{}, fmt.Errorf("bad --mask %q: expected x,y,w,h:REASON", raw)
	}
	parts := strings.Split(coordsRaw, ",")
	if len(parts) != 4 {
		return driver.SnapshotMask{}, fmt.Errorf("bad --mask %q: expected 4 comma-separated integers x,y,w,h", raw)
	}
	var vals [4]int
	for i, p := range parts {
		n, err := strconv.Atoi(strings.TrimSpace(p))
		if err != nil {
			return driver.SnapshotMask{}, fmt.Errorf("bad --mask %q: invalid integer %q", raw, p)
		}
		vals[i] = n
	}
	return driver.SnapshotMask{
		X:      vals[0],
		Y:      vals[1],
		W:      vals[2],
		H:      vals[3],
		Reason: strings.TrimSpace(reason),
	}, nil
}
