package driver

import (
	"fmt"
	"regexp"
	"slices"
	"strings"
)

// Alignment specifies horizontal placement within a region's interior.
type Alignment uint8

const (
	AlignLeft Alignment = iota
	AlignCenter
	AlignRight
	AlignColumn // exact 0-based column relative to the region's interior left edge
)

func (a Alignment) String() string {
	switch a {
	case AlignLeft:
		return "left"
	case AlignCenter:
		return "center"
	case AlignRight:
		return "right"
	case AlignColumn:
		return "column"
	default:
		return "unknown"
	}
}

// StyleMatcher specifies required foreground, background, or emphasis attributes
// on matched text cells.
type StyleMatcher struct {
	FG             *Color
	BG             *Color
	RequireFG      bool
	RequireBG      bool
	Emphasis       Emphasis
	AbsentEmphasis Emphasis
}

// String describes the expected style constraints for diagnostics.
func (m StyleMatcher) String() string {
	var parts []string
	if m.FG != nil {
		parts = append(parts, "fg="+m.FG.String())
	} else if m.RequireFG {
		parts = append(parts, "fg=nondefault")
	}
	if m.BG != nil {
		parts = append(parts, "bg="+m.BG.String())
	} else if m.RequireBG {
		parts = append(parts, "bg=nondefault")
	}
	if m.Emphasis != 0 {
		parts = append(parts, m.Emphasis.String())
	}
	if m.AbsentEmphasis != 0 {
		parts = append(parts, "not("+m.AbsentEmphasis.String()+")")
	}
	if len(parts) == 0 {
		return "any"
	}
	return strings.Join(parts, " ")
}

func (m StyleMatcher) matches(s Style) bool {
	if m.FG != nil && s.FG != *m.FG {
		return false
	}
	if m.RequireFG && s.FG.IsDefault() {
		return false
	}
	if m.BG != nil && s.BG != *m.BG {
		return false
	}
	if m.RequireBG && s.BG.IsDefault() {
		return false
	}
	if m.Emphasis != 0 && !s.Emphasis.Has(m.Emphasis) {
		return false
	}
	if m.AbsentEmphasis != 0 && s.Emphasis&m.AbsentEmphasis != 0 {
		return false
	}
	return true
}

// ClauseFailure describes one failed assertion clause together with the
// observed rows and cell styles that caused it to fail.
type ClauseFailure struct {
	Clause   string
	Reason   string
	Observed []string
}

// Clause evaluates a single condition against a resolved region of one Frame.
type Clause interface {
	Description() string
	Validate() error
	evaluate(f *Frame, region ResolvedRegion) *ClauseFailure
}

// CheckSpec groups a target region and all clauses that must hold together on
// one captured frame. When RegionGone is true, CheckSpec asserts that the
// target dialog or pane is not present on screen instead of checking clauses
// inside it.
type CheckSpec struct {
	Region     RegionSpec
	Clauses    []Clause
	RegionGone bool
}

// Validate checks that spec is structurally well-formed.
func (s CheckSpec) Validate() error {
	if s.RegionGone {
		if s.Region.Kind != RegionDialog && s.Region.Kind != RegionPane {
			return fmt.Errorf("%w: RegionGone requires a dialog or pane region, got %s", ErrInvalidArg, s.Region)
		}
		if len(s.Clauses) > 0 {
			return fmt.Errorf("%w: RegionGone cannot be combined with interior clauses", ErrInvalidArg)
		}
		return nil
	}
	if len(s.Clauses) == 0 {
		return fmt.Errorf("%w: at least one clause is required", ErrInvalidArg)
	}
	var (
		presentLiterals map[string]struct{}
		absentLiterals  map[string]struct{}
		presentRegexes  map[string]struct{}
		absentRegexes   map[string]struct{}
		hasSelected     bool
		hasNoSelection  bool
	)
	for _, c := range s.Clauses {
		if c == nil {
			return fmt.Errorf("%w: clause must not be nil", ErrInvalidArg)
		}
		if err := c.Validate(); err != nil {
			return err
		}
		switch v := c.(type) {
		case textClause:
			if v.re != nil {
				pat := v.re.String()
				if v.absent {
					if absentRegexes == nil {
						absentRegexes = make(map[string]struct{})
					}
					absentRegexes[pat] = struct{}{}
				} else {
					if presentRegexes == nil {
						presentRegexes = make(map[string]struct{})
					}
					presentRegexes[pat] = struct{}{}
				}
			} else {
				if v.absent {
					if absentLiterals == nil {
						absentLiterals = make(map[string]struct{})
					}
					absentLiterals[v.text] = struct{}{}
				} else {
					if presentLiterals == nil {
						presentLiterals = make(map[string]struct{})
					}
					presentLiterals[v.text] = struct{}{}
				}
			}
		case selectedClause:
			if v.none {
				hasNoSelection = true
			} else {
				hasSelected = true
			}
		}
	}
	for lit := range presentLiterals {
		if _, conflict := absentLiterals[lit]; conflict {
			return fmt.Errorf("%w: contradictory clauses: %q cannot be both present and absent", ErrInvalidArg, lit)
		}
	}
	for pat := range presentRegexes {
		if _, conflict := absentRegexes[pat]; conflict {
			return fmt.Errorf("%w: contradictory clauses: /%s/ cannot be both present and absent", ErrInvalidArg, pat)
		}
	}
	if hasSelected && hasNoSelection {
		return fmt.Errorf("%w: contradictory clauses: cannot combine selected with no-selection", ErrInvalidArg)
	}
	return nil
}

// Summary returns a concise description of spec for transcripts and stdout.
func (s CheckSpec) Summary() string {
	if s.RegionGone {
		return fmt.Sprintf("%s gone", s.Region)
	}
	descs := make([]string, len(s.Clauses))
	for i, c := range s.Clauses {
		descs[i] = c.Description()
	}
	return fmt.Sprintf("%s [%s]", s.Region, strings.Join(descs, ", "))
}

// CheckResult is the outcome of evaluating a CheckSpec against one Frame.
type CheckResult struct {
	OK        bool
	Region    ResolvedRegion
	HasRegion bool
	RegionErr error
	Failures  []ClauseFailure
}

// Evaluate checks all clauses of spec against one parsed Frame.
// Missing or ambiguous regions always fail for interior assertions (including
// negative clauses such as Absent and NoSelection).
func Evaluate(f *Frame, spec CheckSpec) CheckResult {
	if err := spec.Validate(); err != nil {
		return CheckResult{
			RegionErr: err,
			Failures: []ClauseFailure{{
				Clause: spec.Summary(),
				Reason: err.Error(),
			}},
		}
	}
	if f == nil || f.width == 0 || f.height == 0 {
		err := fmt.Errorf("%w: empty terminal frame", ErrRegionNotFound)
		return CheckResult{
			RegionErr: err,
			Failures: []ClauseFailure{{
				Clause: spec.Summary(),
				Reason: err.Error(),
			}},
		}
	}

	if spec.RegionGone {
		return evaluateRegionGone(f, spec.Region)
	}

	region, err := LocateRegion(f, spec.Region)
	if err != nil {
		return CheckResult{
			RegionErr: err,
			Failures: []ClauseFailure{{
				Clause:   fmt.Sprintf("region %s present", spec.Region),
				Reason:   err.Error(),
				Observed: observeFrameSummary(f),
			}},
		}
	}

	if (spec.Region.Kind == RegionScreen || spec.Region.Kind == RegionFooter || spec.Region.Kind == RegionRect) &&
		allClausesNegative(spec.Clauses) && !hasAppAnchor(f) {
		anchorErr := fmt.Errorf("%w: app was not recognised on screen (no styled footer bar or titled pane/dialog found)", ErrRegionNotFound)
		return CheckResult{
			Region:    region,
			HasRegion: true,
			RegionErr: anchorErr,
			Failures: []ClauseFailure{{
				Clause:   spec.Summary(),
				Reason:   anchorErr.Error(),
				Observed: observeFrameSummary(f),
			}},
		}
	}

	var failures []ClauseFailure
	for _, c := range spec.Clauses {
		if fail := c.evaluate(f, region); fail != nil {
			failures = append(failures, *fail)
		}
	}

	return CheckResult{
		OK:        len(failures) == 0,
		Region:    region,
		HasRegion: true,
		Failures:  failures,
	}
}

func evaluateRegionGone(f *Frame, spec RegionSpec) CheckResult {
	boxes, malformed := LocateBoxes(f)
	hasTitleFilter := spec.Title != "" || spec.TitlePattern != nil

	var stillOpen []FramedBox
	for _, b := range boxes {
		if hasTitleFilter {
			// Any same-title box (occluded, covered, inactive, dialog, or pane)
			// proves the target region is not gone.
			if boxMatchesSpec(b, spec) {
				stillOpen = append(stillOpen, b)
			}
			continue
		}
		switch spec.Kind {
		case RegionDialog:
			if b.IsDialog || (len(b.OccludedBy) > 0 && !b.IsPane) {
				stillOpen = append(stillOpen, b)
			}
		case RegionPane:
			if b.IsPane {
				stillOpen = append(stillOpen, b)
			}
		}
	}

	var stillBroken []MalformedBorder
	for _, mb := range malformed {
		if hasTitleFilter {
			if mb.Title != "" && titleMatchesSpec(mb.Title, spec) {
				stillBroken = append(stillBroken, mb)
			}
			continue
		}
		stillBroken = append(stillBroken, mb)
	}

	if len(stillOpen) == 0 && len(stillBroken) == 0 {
		return CheckResult{OK: true}
	}

	obs := make([]string, 0, len(stillOpen)+len(stillBroken)+4)
	var reasonParts []string
	for _, b := range stillOpen {
		state := "box"
		switch {
		case len(b.OccludedBy) > 0:
			state = "occluded box"
		case b.IsDialog:
			state = "open dialog"
		case b.IsPane:
			state = "open pane"
		}
		obs = append(obs, fmt.Sprintf("still present (%s): %q at %s", state, b.Title, b.Rect))
	}
	if len(stillOpen) > 0 {
		reasonParts = append(reasonParts, fmt.Sprintf("%d intact box(es) still present", len(stillOpen)))
		first := stillOpen[0]
		obs = append(obs, observeRegionRows(f, ResolvedRegion{Spec: spec, Outer: first.Rect, Inner: first.Inner}, 4)...)
	}
	for _, mb := range stillBroken {
		obs = append(obs, fmt.Sprintf("malformed border for %q at row=%d col=%d: %s", mb.Title, mb.Row, mb.Col, mb.Reason))
	}
	if len(stillBroken) > 0 {
		reasonParts = append(reasonParts, fmt.Sprintf("%d malformed/partial border(s) still present", len(stillBroken)))
	}

	res := CheckResult{
		OK: false,
		Failures: []ClauseFailure{{
			Clause:   fmt.Sprintf("%s gone", spec),
			Reason:   "region not proven gone: " + strings.Join(reasonParts, "; "),
			Observed: obs,
		}},
	}
	if len(stillOpen) > 0 {
		first := stillOpen[0]
		res.HasRegion = true
		res.Region = ResolvedRegion{Spec: spec, Outer: first.Rect, Inner: first.Inner, Title: first.Title, IsFramed: true}
	}
	return res
}

func isNegativeClause(c Clause) bool {
	switch v := c.(type) {
	case textClause:
		return v.absent
	case selectedClause:
		return v.none
	case clippingClause:
		return v.text == ""
	default:
		return false
	}
}

func allClausesNegative(clauses []Clause) bool {
	if len(clauses) == 0 {
		return false
	}
	for _, c := range clauses {
		if !isNegativeClause(c) {
			return false
		}
	}
	return true
}

// --- Present / Absent clauses ---

type textClause struct {
	text   string
	re     *regexp.Regexp
	absent bool
}

// Present asserts that literal text appears inside the region's visible content.
func Present(text string) Clause {
	return textClause{text: text}
}

// PresentRegex asserts that re matches inside the region's visible content.
func PresentRegex(re *regexp.Regexp) Clause {
	return textClause{re: re}
}

// Absent asserts that literal text does not appear inside the region's visible content.
func Absent(text string) Clause {
	return textClause{text: text, absent: true}
}

// AbsentRegex asserts that re does not match inside the region's visible content.
func AbsentRegex(re *regexp.Regexp) Clause {
	return textClause{re: re, absent: true}
}

func (c textClause) Validate() error {
	if c.re == nil && c.text == "" {
		return fmt.Errorf("%w: text clause requires non-empty text or regex", ErrInvalidArg)
	}
	return nil
}

func (c textClause) Description() string {
	verb := "present"
	if c.absent {
		verb = "absent"
	}
	if c.re != nil {
		return fmt.Sprintf("%s(/%s/)", verb, c.re.String())
	}
	return fmt.Sprintf("%s(%q)", verb, c.text)
}

type textMatch struct {
	row   int
	col   int
	width int
	text  string
}

func findMatchesInRegion(f *Frame, r ResolvedRegion, literal string, re *regexp.Regexp) []textMatch {
	var out []textMatch
	for row := r.Inner.Y; row < r.Inner.Bottom(); row++ {
		for _, iv := range r.VisibleIntervals(row) {
			if re != nil {
				if col, w, m, ok := f.MatchRegexInRow(row, iv[0], iv[1], re); ok {
					out = append(out, textMatch{row: row, col: col, width: w, text: m})
				}
			} else {
				if col, w, ok := f.MatchTextInRow(row, iv[0], iv[1], literal); ok {
					out = append(out, textMatch{row: row, col: col, width: w, text: literal})
				}
			}
		}
	}
	return out
}

func (r ResolvedRegion) describeOcclusions() string {
	parts := r.observeOcclusions()
	if len(parts) == 0 {
		return "an overlay"
	}
	return strings.Join(parts, ", ")
}

func (r ResolvedRegion) observeOcclusions() []string {
	if len(r.occlusions) > 0 {
		out := make([]string, len(r.occlusions))
		for i, occ := range r.occlusions {
			if occ.title != "" {
				out[i] = fmt.Sprintf("%q at %s", occ.title, occ.rect)
			} else {
				out[i] = occ.rect.String()
			}
		}
		return out
	}
	out := make([]string, len(r.OccludedBy))
	for i, rect := range r.OccludedBy {
		out[i] = rect.String()
	}
	return out
}

func (c textClause) evaluate(f *Frame, region ResolvedRegion) *ClauseFailure {
	if c.absent && len(region.OccludedBy) > 0 {
		return &ClauseFailure{
			Clause:   c.Description(),
			Reason:   fmt.Sprintf("region is partly covered by %s", region.describeOcclusions()),
			Observed: region.observeOcclusions(),
		}
	}
	matches := findMatchesInRegion(f, region, c.text, c.re)
	if !c.absent {
		if len(matches) > 0 {
			return nil
		}
		return &ClauseFailure{
			Clause:   c.Description(),
			Reason:   "text not found in region",
			Observed: observeRegionRows(f, region, 8),
		}
	}
	if len(matches) == 0 {
		return nil
	}
	obs := make([]string, 0, min(len(matches), 5))
	for i, m := range matches {
		if i >= 5 {
			break
		}
		obs = append(obs, formatObservedRow(f, region, m.row, fmt.Sprintf("matched %q at col=%d..%d", m.text, m.col, m.col+m.width-1)))
	}
	return &ClauseFailure{
		Clause:   c.Description(),
		Reason:   fmt.Sprintf("unexpected text found on %d row(s)", len(matches)),
		Observed: obs,
	}
}

// BorderNoteRegex asserts that the note next to a framed region's title matches re.
func BorderNoteRegex(re *regexp.Regexp) Clause { return borderNoteClause{re: re} }

type borderNoteClause struct{ re *regexp.Regexp }

func (c borderNoteClause) Description() string { return fmt.Sprintf("border-note(/%v/)", c.re) }

func (c borderNoteClause) Validate() error {
	if c.re == nil {
		return fmt.Errorf("%w: border note requires a regex", ErrInvalidArg)
	}
	return nil
}

func (c borderNoteClause) evaluate(_ *Frame, region ResolvedRegion) *ClauseFailure {
	if region.IsFramed && c.re.MatchString(region.Note) {
		return nil
	}
	return &ClauseFailure{
		Clause:   c.Description(),
		Reason:   "top-border note did not match",
		Observed: []string{fmt.Sprintf("note=%q", region.Note)},
	}
}

// --- Selection clauses ---

type selectedClause struct {
	text string
	re   *regexp.Regexp
	none bool
}

// Selected asserts that the highlighted/selected item inside the region contains literal text.
func Selected(text string) Clause {
	return selectedClause{text: text}
}

// SelectedRegex asserts that the highlighted/selected item inside the region matches re.
func SelectedRegex(re *regexp.Regexp) Clause {
	return selectedClause{re: re}
}

// NoSelection asserts that no row inside the region is visually highlighted/selected.
func NoSelection() Clause {
	return selectedClause{none: true}
}

func (c selectedClause) Validate() error {
	if !c.none && c.re == nil && c.text == "" {
		return fmt.Errorf("%w: selected clause requires non-empty text or regex", ErrInvalidArg)
	}
	return nil
}

func (c selectedClause) Description() string {
	if c.none {
		return "no-selection"
	}
	if c.re != nil {
		return fmt.Sprintf("selected(/%s/)", c.re.String())
	}
	return fmt.Sprintf("selected(%q)", c.text)
}

func (c selectedClause) evaluate(f *Frame, region ResolvedRegion) *ClauseFailure {
	if c.none && len(region.OccludedBy) > 0 {
		return &ClauseFailure{
			Clause:   c.Description(),
			Reason:   fmt.Sprintf("region is partly covered by %s", region.describeOcclusions()),
			Observed: region.observeOcclusions(),
		}
	}
	bands := region.SelectedItems(f)
	if c.none {
		if len(bands) == 0 {
			return nil
		}
		return &ClauseFailure{
			Clause:   c.Description(),
			Reason:   fmt.Sprintf("expected no highlighted row, found %d highlighted band(s)", len(bands)),
			Observed: observeSelectedBands(f, region, bands),
		}
	}

	if len(bands) == 0 {
		obs := observeRegionRows(f, region, 8)
		if hits := findMatchesInRegion(f, region, c.text, c.re); len(hits) > 0 {
			obs = append(obs, formatObservedRow(f, region, hits[0].row, "text appeared on an unselected row"))
		}
		return &ClauseFailure{
			Clause:   c.Description(),
			Reason:   "no highlighted row found in region",
			Observed: obs,
		}
	}
	if len(bands) > 1 {
		return &ClauseFailure{
			Clause:   c.Description(),
			Reason:   fmt.Sprintf("ambiguous selection: %d disjoint highlighted bands in region", len(bands)),
			Observed: observeSelectedBands(f, region, bands),
		}
	}

	band := bands[0]
	matched := false
	if c.re != nil {
		matched = c.re.MatchString(band.Text)
	} else {
		matched = strings.Contains(band.Text, c.text)
	}
	if matched {
		return nil
	}

	obs := observeSelectedBands(f, region, bands)
	if hits := findMatchesInRegion(f, region, c.text, c.re); len(hits) > 0 {
		obs = append(obs, formatObservedRow(f, region, hits[0].row, "expected text is on unselected row"))
	}
	reason := "highlighted row does not contain expected substring (use --selected-re / SelectedRegex for exact matches)"
	if c.re != nil {
		reason = "highlighted row does not match expected selection regex"
	}
	return &ClauseFailure{
		Clause:   c.Description(),
		Reason:   reason,
		Observed: obs,
	}
}

// --- Alignment clauses ---

type alignClause struct {
	text      string
	align     Alignment
	target    int // expected column for AlignColumn, or max margin/imbalance tolerance for Left/Right/Center
	tolerance int
}

// Aligned asserts that text appears inside the region with the given horizontal
// alignment (AlignLeft, AlignCenter, AlignRight) within tolerance cells.
func Aligned(text string, align Alignment, tolerance int) Clause {
	return alignClause{text: text, align: align, tolerance: tolerance}
}

// AtColumn asserts that text starts at 0-based interior display column col
// (relative to the region's left interior edge).
func AtColumn(text string, col int) Clause {
	return alignClause{text: text, align: AlignColumn, target: col}
}

func (c alignClause) Validate() error {
	if c.text == "" {
		return fmt.Errorf("%w: alignment clause requires non-empty text", ErrInvalidArg)
	}
	if c.tolerance < 0 || c.target < 0 {
		return fmt.Errorf("%w: alignment column/tolerance must be non-negative", ErrInvalidArg)
	}
	return nil
}

func (c alignClause) Description() string {
	if c.align == AlignColumn {
		return fmt.Sprintf("aligned(%q at col=%d)", c.text, c.target)
	}
	return fmt.Sprintf("aligned(%q %s tol=%d)", c.text, c.align, c.tolerance)
}

func (c alignClause) evaluate(f *Frame, region ResolvedRegion) *ClauseFailure {
	matches := findMatchesInRegion(f, region, c.text, nil)
	if len(matches) == 0 {
		return &ClauseFailure{
			Clause:   c.Description(),
			Reason:   fmt.Sprintf("target text %q not found in region", c.text),
			Observed: observeRegionRows(f, region, 8),
		}
	}

	m := matches[0]
	relCol := m.col - region.Inner.X
	rightGap := region.Inner.Right() - (m.col + m.width)

	switch c.align {
	case AlignColumn:
		if relCol == c.target {
			return nil
		}
		return &ClauseFailure{
			Clause: c.Description(),
			Reason: fmt.Sprintf("interior column mismatch: got col=%d, want col=%d", relCol, c.target),
			Observed: []string{
				formatObservedRow(f, region, m.row, fmt.Sprintf("matched %q at interior col=%d (screen col=%d, width=%d)", m.text, relCol, m.col, m.width)),
			},
		}
	case AlignLeft:
		if relCol <= c.tolerance {
			return nil
		}
		return &ClauseFailure{
			Clause: c.Description(),
			Reason: fmt.Sprintf("not left-aligned: left gap=%d exceeds tolerance=%d", relCol, c.tolerance),
			Observed: []string{
				formatObservedRow(f, region, m.row, fmt.Sprintf("leftGap=%d rightGap=%d width=%d", relCol, rightGap, m.width)),
			},
		}
	case AlignRight:
		if rightGap <= c.tolerance {
			return nil
		}
		return &ClauseFailure{
			Clause: c.Description(),
			Reason: fmt.Sprintf("not right-aligned: right gap=%d exceeds tolerance=%d", rightGap, c.tolerance),
			Observed: []string{
				formatObservedRow(f, region, m.row, fmt.Sprintf("leftGap=%d rightGap=%d width=%d", relCol, rightGap, m.width)),
			},
		}
	case AlignCenter:
		diff := relCol - rightGap
		if diff < 0 {
			diff = -diff
		}
		tol := max(1, c.tolerance)
		if diff <= tol {
			return nil
		}
		return &ClauseFailure{
			Clause: c.Description(),
			Reason: fmt.Sprintf("not centered: leftGap=%d rightGap=%d (diff=%d > tol=%d)", relCol, rightGap, diff, tol),
			Observed: []string{
				formatObservedRow(f, region, m.row, fmt.Sprintf("leftGap=%d rightGap=%d width=%d", relCol, rightGap, m.width)),
			},
		}
	default:
		return &ClauseFailure{
			Clause: c.Description(),
			Reason: fmt.Sprintf("unsupported alignment %d", c.align),
		}
	}
}

type columnsAlignedClause struct {
	texts []string
}

// ColumnsAligned asserts that every listed token appears inside the region and
// starts at the exact same interior display column (accounting for wide icons,
// CJK characters, and combining marks).
func ColumnsAligned(texts ...string) Clause {
	return columnsAlignedClause{texts: append([]string(nil), texts...)}
}

func (c columnsAlignedClause) Validate() error {
	if len(c.texts) < 2 {
		return fmt.Errorf("%w: ColumnsAligned requires at least 2 tokens", ErrInvalidArg)
	}
	if slices.Contains(c.texts, "") {
		return fmt.Errorf("%w: ColumnsAligned tokens must not be empty", ErrInvalidArg)
	}
	return nil
}

func (c columnsAlignedClause) Description() string {
	quoted := make([]string, len(c.texts))
	for i, t := range c.texts {
		quoted[i] = fmt.Sprintf("%q", t)
	}
	return fmt.Sprintf("columns-aligned(%s)", strings.Join(quoted, ", "))
}

func (c columnsAlignedClause) evaluate(f *Frame, region ResolvedRegion) *ClauseFailure {
	type colHit struct {
		token  string
		row    int
		relCol int
		col    int
	}
	hits := make([]colHit, 0, len(c.texts))
	for _, token := range c.texts {
		matches := findMatchesInRegion(f, region, token, nil)
		if len(matches) == 0 {
			return &ClauseFailure{
				Clause:   c.Description(),
				Reason:   fmt.Sprintf("token %q not found in region", token),
				Observed: observeRegionRows(f, region, 8),
			}
		}
		m := matches[0]
		hits = append(hits, colHit{token: token, row: m.row, relCol: m.col - region.Inner.X, col: m.col})
	}

	baseCol := hits[0].relCol
	mismatch := false
	for _, h := range hits[1:] {
		if h.relCol != baseCol {
			mismatch = true
			break
		}
	}
	if !mismatch {
		return nil
	}

	obs := make([]string, len(hits))
	for i, h := range hits {
		obs[i] = formatObservedRow(f, region, h.row, fmt.Sprintf("%q starts at interior col=%d (screen col=%d)", h.token, h.relCol, h.col))
	}
	return &ClauseFailure{
		Clause:   c.Description(),
		Reason:   fmt.Sprintf("column misalignment: %q at interior col=%d differs from sibling token(s)", hits[0].token, baseCol),
		Observed: obs,
	}
}

// --- Clipping clauses ---

type clippingClause struct {
	text string // empty means check the entire region for truncation/split-wide clipping
}

// NoClipping asserts that no visible row inside the region contains a
// truncation ellipsis ("…") or a wide character split across region boundaries.
func NoClipping() Clause {
	return clippingClause{}
}

// NotClipped asserts that text appears in full inside the region without
// adjacent truncation ellipsis ("…") and without wide-character splitting on its row.
func NotClipped(text string) Clause {
	return clippingClause{text: text}
}

func (c clippingClause) Validate() error { return nil }

func (c clippingClause) Description() string {
	if c.text == "" {
		return "no-clipping"
	}
	return fmt.Sprintf("not-clipped(%q)", c.text)
}

func (c clippingClause) evaluate(f *Frame, region ResolvedRegion) *ClauseFailure {
	if c.text == "" {
		if len(region.OccludedBy) > 0 {
			return &ClauseFailure{
				Clause:   c.Description(),
				Reason:   fmt.Sprintf("region is partly covered by %s", region.describeOcclusions()),
				Observed: region.observeOcclusions(),
			}
		}
		var obs []string
		for row := region.Inner.Y; row < region.Inner.Bottom(); row++ {
			for _, iv := range region.VisibleIntervals(row) {
				if splitCol, split := f.HasSplitWide(row, iv[0], iv[1]); split {
					obs = append(obs, formatObservedRow(f, region, row, fmt.Sprintf("wide character split at col=%d", splitCol)))
					continue
				}
				if col, _, ok := f.MatchTextInRow(row, iv[0], iv[1], "…"); ok {
					obs = append(obs, formatObservedRow(f, region, row, fmt.Sprintf("truncation ellipsis at col=%d", col)))
				}
			}
		}
		if len(obs) == 0 {
			return nil
		}
		return &ClauseFailure{
			Clause:   c.Description(),
			Reason:   fmt.Sprintf("clipped content detected on %d row(s)", len(obs)),
			Observed: obs[:min(len(obs), 6)],
		}
	}

	matches := findMatchesInRegion(f, region, c.text, nil)
	if len(matches) == 0 {
		return &ClauseFailure{
			Clause:   c.Description(),
			Reason:   fmt.Sprintf("full text %q not present in region (may be clipped or truncated)", c.text),
			Observed: observeRegionRows(f, region, 8),
		}
	}

	m := matches[0]
	for _, iv := range region.VisibleIntervals(m.row) {
		if m.col < iv[0] || m.col >= iv[1] {
			continue
		}
		if splitCol, split := f.HasSplitWide(m.row, iv[0], iv[1]); split {
			return &ClauseFailure{
				Clause:   c.Description(),
				Reason:   fmt.Sprintf("wide character split across boundary at col=%d on row %d", splitCol, m.row),
				Observed: []string{formatObservedRow(f, region, m.row, fmt.Sprintf("matched %q at col=%d..%d", m.text, m.col, m.col+m.width-1))},
			}
		}
		// Reject if immediately adjacent to a truncation ellipsis.
		if prevCol := m.col - 1; prevCol >= iv[0] {
			if prev, ok := f.Cell(m.row, prevCol); ok && prev.Text == "…" {
				return &ClauseFailure{
					Clause:   c.Description(),
					Reason:   fmt.Sprintf("text %q is left-truncated by ellipsis at col=%d", c.text, prevCol),
					Observed: []string{formatObservedRow(f, region, m.row, fmt.Sprintf("ellipsis at col=%d", prevCol))},
				}
			}
		}
		if nextCol := m.col + m.width; nextCol < iv[1] {
			if next, ok := f.Cell(m.row, nextCol); ok && next.Text == "…" {
				return &ClauseFailure{
					Clause:   c.Description(),
					Reason:   fmt.Sprintf("text %q is right-truncated by ellipsis at col=%d", c.text, nextCol),
					Observed: []string{formatObservedRow(f, region, m.row, fmt.Sprintf("ellipsis at col=%d", nextCol))},
				}
			}
		}
	}
	return nil
}

// --- Style clause ---

type styleClause struct {
	text  string
	match StyleMatcher
}

// HasStyle asserts that literal text appears inside the region and every
// non-space cell of that matched text satisfies matcher.
func HasStyle(text string, matcher StyleMatcher) Clause {
	return styleClause{text: text, match: matcher}
}

func (c styleClause) Validate() error {
	if c.text == "" {
		return fmt.Errorf("%w: style clause requires non-empty text", ErrInvalidArg)
	}
	return nil
}

func (c styleClause) Description() string {
	return fmt.Sprintf("style(%q: %s)", c.text, c.match)
}

func (c styleClause) evaluate(f *Frame, region ResolvedRegion) *ClauseFailure {
	matches := findMatchesInRegion(f, region, c.text, nil)
	if len(matches) == 0 {
		return &ClauseFailure{
			Clause:   c.Description(),
			Reason:   fmt.Sprintf("text %q not found in region", c.text),
			Observed: observeRegionRows(f, region, 8),
		}
	}

	var mismatchDetails []string
	for _, m := range matches {
		allMatch := true
		for col := m.col; col < m.col+m.width; col++ {
			cell, ok := f.Cell(m.row, col)
			if !ok || cell.Continuation || cell.Text == " " {
				continue
			}
			if !c.match.matches(cell.Style) {
				allMatch = false
				mismatchDetails = append(mismatchDetails,
					formatObservedRow(f, region, m.row, fmt.Sprintf("cell col=%d %q has style [%s], want [%s]", col, cell.Text, cell.Style, c.match)))
				break
			}
		}
		if allMatch {
			return nil
		}
	}

	return &ClauseFailure{
		Clause:   c.Description(),
		Reason:   fmt.Sprintf("style of %q did not match [%s]", c.text, c.match),
		Observed: mismatchDetails[:min(len(mismatchDetails), 4)],
	}
}

// --- Diagnostic formatting helpers ---

func observeFrameSummary(f *Frame) []string {
	if f == nil || f.height == 0 {
		return []string{"(empty frame)"}
	}
	var obs []string
	for r := 0; r < f.height && len(obs) < 8; r++ {
		text := f.RowText(r)
		if strings.TrimSpace(text) != "" {
			obs = append(obs, fmt.Sprintf("row %d: %q", r, truncateDiag(text, 120)))
		}
	}
	if len(obs) == 0 {
		return []string{"(all rows blank)"}
	}
	return obs
}

func observeRegionRows(f *Frame, region ResolvedRegion, limit int) []string {
	var obs []string
	for row := region.Inner.Y; row < region.Inner.Bottom() && len(obs) < limit; row++ {
		text := region.VisibleRowText(f, row)
		if strings.TrimSpace(text) == "" {
			continue
		}
		obs = append(obs, formatObservedRow(f, region, row, ""))
	}
	if len(obs) == 0 {
		return []string{fmt.Sprintf("(region %s has no non-blank interior rows)", region.Inner)}
	}
	return obs
}

func observeSelectedBands(f *Frame, region ResolvedRegion, bands []SelectedBand) []string {
	var obs []string
	for _, b := range bands {
		styleLabel := "bg=" + b.BG.String()
		if b.Reverse {
			styleLabel = "reverse"
		}
		if b.HasBold {
			styleLabel += " bold"
		}
		if b.HasPointer {
			styleLabel += " ptr=▸"
		}
		for i, line := range b.Lines {
			row := b.StartRow + i
			obs = append(obs, fmt.Sprintf("row %d (selected, %s): %q", row, styleLabel, truncateDiag(line, 120)))
		}
	}
	return obs
}

func formatObservedRow(f *Frame, region ResolvedRegion, row int, note string) string {
	text := region.VisibleRowText(f, row)
	spans := f.RowSpans(row, region.Inner.X, region.Inner.Right())
	var styled []string
	for _, sp := range spans {
		if sp.Style.IsDefault() || strings.TrimSpace(sp.Text) == "" {
			continue
		}
		styled = append(styled, fmt.Sprintf("col %d..%d(%s)", sp.Col, sp.Col+sp.Width-1, sp.Style))
		if len(styled) >= 3 {
			break
		}
	}
	var b strings.Builder
	fmt.Fprintf(&b, "row %d: %q", row, truncateDiag(text, 100))
	if len(styled) > 0 {
		fmt.Fprintf(&b, " [%s]", strings.Join(styled, ", "))
	}
	if note != "" {
		fmt.Fprintf(&b, " — %s", note)
	}
	return b.String()
}

func truncateDiag(s string, maxRunes int) string {
	runes := []rune(s)
	if len(runes) <= maxRunes {
		return s
	}
	return string(runes[:maxRunes-1]) + "…"
}
