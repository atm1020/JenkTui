package main

import (
	"flag"
	"fmt"
	"io"
	"strconv"
	"strings"

	"github.com/atm1020/jenktui/dev/driver"
)

const inspectUsage = "jt inspect BUNDLE [--frame before|failure] [--dialog TITLE | --pane TITLE] [--cell ROW,COL]\n" +
	"jt inspect BUNDLE --assertions\n" +
	"jt inspect BUNDLE --event SEQ [--frame before|failure]"

func cmdInspect(args []string, out io.Writer) error {
	if len(args) > 0 && (isHelp(args[0]) || isHelp(args[len(args)-1])) {
		fmt.Fprintln(out, inspectUsage)
		return nil
	}
	if len(args) == 0 {
		return usageErr("inspect needs a bundle directory", inspectUsage)
	}
	fs := flag.NewFlagSet("inspect", flag.ContinueOnError)
	fs.SetOutput(io.Discard)
	frame := fs.String("frame", "failure", "saved frame: before or failure")
	dialog := fs.String("dialog", "", "exact dialog title")
	pane := fs.String("pane", "", "exact pane title")
	cell := fs.String("cell", "", "inspect one terminal cell (zero-based row,col)")
	list := fs.Bool("assertions", false, "list recorded assertion sequence numbers")
	seq := fs.Int("event", 0, "evaluate a recorded assertion against the selected frame")
	if err := fs.Parse(args[1:]); err != nil {
		return usageErr(err.Error(), inspectUsage)
	}
	set := make(map[string]bool)
	fs.Visit(func(f *flag.Flag) { set[f.Name] = true })
	if fs.NArg() != 0 || (*frame != "before" && *frame != "failure") || (set["dialog"] && set["pane"]) {
		return usageErr("choose a before or failure frame and at most one region", inspectUsage)
	}
	if (set["event"] && *seq <= 0) || (*list && (set["event"] || set["frame"])) ||
		((*list || *seq > 0) && (set["dialog"] || set["pane"] || set["cell"])) {
		return usageErr("use --assertions by itself or --event with a positive sequence and optional --frame", inspectUsage)
	}
	row, col := 0, 0
	if *cell != "" {
		r, c, _ := strings.Cut(*cell, ",")
		var rowErr, colErr error
		row, rowErr = strconv.Atoi(r)
		col, colErr = strconv.Atoi(c)
		if rowErr != nil || colErr != nil || row < 0 || col < 0 {
			return usageErr("cell must be a non-negative ROW,COL pair", inspectUsage)
		}
	}
	b, err := openInspectBundle(args[0])
	if err != nil {
		return err
	}
	defer b.root.Close()
	if *list || *seq > 0 {
		return inspectAssertions(out, b, *frame, *list, *seq)
	}
	f, err := b.frame(*frame)
	if err != nil {
		return err
	}
	region := driver.ScreenRegion()
	switch {
	case *dialog != "":
		region = driver.DialogRegion(*dialog)
	case *pane != "":
		region = driver.PaneRegion(*pane)
	}
	fmt.Fprintf(out, "Bundle %q scenario %q (%q)\n", b.manifest.ID, b.manifest.Scenario.ID, b.manifest.Status)
	if b.manifest.Expected != "" || b.manifest.Actual != "" {
		fmt.Fprintf(out, "Recorded expected: %q\nRecorded actual:   %q\n", b.manifest.Expected, b.manifest.Actual)
	}
	fmt.Fprintf(out, "Frame %q: %dx%d (zero-based display cells)\n", f.artifact.Path, f.Width(), f.Height())
	if f.artifact.Redacted {
		fmt.Fprintln(out, "Frame was sanitized; observations may have changed.")
	}
	if !f.styled {
		fmt.Fprintln(out, "Plain-text capture only; styles and highlights are unavailable.")
	}
	printInspectRegions(out, f.Frame)
	resolved, err := driver.LocateRegion(f.Frame, region)
	if err != nil {
		return fmt.Errorf("region lookup: %q", err.Error())
	}
	fmt.Fprintf(out, "Region %s outer=%s inner=%s\n", resolved.Spec, resolved.Outer, resolved.Inner)
	for row := resolved.Inner.Y; row < resolved.Inner.Bottom(); row++ {
		fmt.Fprintf(out, "row %d: %q\n", row, resolved.VisibleRowText(f.Frame, row))
	}
	if f.styled {
		printInspectHighlights(out, f.Frame, resolved)
	}
	if *cell != "" {
		return printInspectCell(out, f, row, col)
	}
	return nil
}

func printInspectRegions(out io.Writer, f *driver.Frame) {
	boxes, malformed := driver.LocateBoxes(f)
	for _, box := range boxes {
		fmt.Fprintf(out, "Box title=%q note=%q outer=%s inner=%s dialog=%t pane=%t occluded-by=%v\n",
			box.Title, box.Note, box.Rect, box.Inner, box.IsDialog, box.IsPane, box.OccludedBy)
	}
	for _, bad := range malformed {
		fmt.Fprintf(out, "Malformed border row=%d col=%d title=%q: %q\n", bad.Row, bad.Col, bad.Title, bad.Reason)
	}
	if footer, err := driver.LocateRegion(f, driver.FooterRegion()); err == nil {
		fmt.Fprintf(out, "Footer %s\n", footer.Outer)
	}
}

func printInspectHighlights(out io.Writer, f *driver.Frame, region driver.ResolvedRegion) {
	bands := region.SelectedItems(f)
	if len(bands) == 0 {
		fmt.Fprintln(out, "Highlights: none detected in region")
	}
	for _, band := range bands {
		fmt.Fprintf(out, "Highlight rows %d..%d: bg=%s reverse=%t pointer=%t bold=%t text=%q\n",
			band.StartRow, band.EndRow, band.BG, band.Reverse, band.HasPointer, band.HasBold, band.Text)
	}
}

func printInspectCell(out io.Writer, f inspectFrame, row, col int) error {
	cell, ok := f.Cell(row, col)
	if !ok {
		return fmt.Errorf("cell row=%d col=%d is outside frame %dx%d", row, col, f.Width(), f.Height())
	}
	lead := cell
	for lead.Continuation && lead.Col > 0 {
		lead, _ = f.Cell(row, lead.Col-1)
	}
	fmt.Fprintf(out, "Cell row=%d col=%d: text=%q width=%d continuation=%t", row, col, cell.Text, cell.Width, cell.Continuation)
	if cell.Continuation {
		fmt.Fprintf(out, " lead-col=%d glyph=%q glyph-width=%d", lead.Col, lead.Text, lead.Width)
	}
	if f.styled {
		fmt.Fprintf(out, " fg=%s bg=%s emphasis=%s", cell.Style.FG, cell.Style.BG, cell.Style.Emphasis)
	}
	fmt.Fprintln(out)
	return nil
}
