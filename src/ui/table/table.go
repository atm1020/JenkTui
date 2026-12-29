// Package table is the framed, single-line-row list used by the list pages
// (Folder, My Runs). It owns selection, scrolling, and the inline `/` filter
// the Job page's builds pane introduced, and leaves row content to the page.
//
// A page supplies a Spec (how to identify, match, and draw an item) and
// renders the table inside a block.RenderFrame; the table fills in the
// frame's size, focus color, and the "pos/total" readout.
package table

import (
	"fmt"
	"strings"

	"github.com/atm1020/jenktui/src/ui/block"
	"github.com/atm1020/jenktui/src/ui/styles"

	"charm.land/bubbles/v2/key"
	"charm.land/bubbles/v2/textinput"
	tea "charm.land/bubbletea/v2"
	"charm.land/lipgloss/v2"
	"github.com/charmbracelet/x/ansi"
)

// headerLines is the column/filter line plus the divider under it.
const headerLines = 2

// PointerWidth is the cell width of the "▸ " selection pointer every row
// starts with. Column headers must be indented by it to line up.
const PointerWidth = 2

// rowCacheScreens bounds the row memo, in screenfuls of rows.
const rowCacheScreens = 16

// Spec describes the items a table shows. ID and Row are required.
type Spec[T any] struct {
	// ID identifies an item across SetItems calls so the selection follows
	// the item rather than its index.
	ID func(T) string
	// Match reports whether item matches the lower-cased filter query. A nil
	// Match disables the inline filter.
	Match func(item T, lowerQuery string) bool
	// Header returns the column header text for an inner width, already
	// indented by PointerWidth. It is rendered in the subtle header style.
	Header func(innerW int) string
	// Row renders one item as a single line of exactly r.Width cells or
	// fewer; the table pads and truncates it.
	Row func(item T, r Row) string

	// RowSeparator draws a faint horizontal rule between consecutive visible
	// rows.
	RowSeparator bool
	// Memoize keeps rendered rows until the items, filter, theme or width
	// change. Row must then draw from nothing but its item, r, and whatever
	// RowVariant reports.
	Memoize bool
	// RowVariant names what else currently changes a memoized item's row,
	// such as a spinner frame. Nil means nothing does.
	RowVariant func(T) string

	EmptyText   string
	NoMatchText string
	Placeholder string
}

// Row is what a Spec.Row callback needs to draw one line.
type Row struct {
	Selected bool
	Focused  bool
	// Width is the inner width available for the row, pointer included.
	Width int
	// Base carries the selected-row background when Selected, so every
	// styled cell the row renders keeps the highlight unbroken.
	Base lipgloss.Style
}

// Pointer renders the two-cell selection pointer (or blank cells) for r.
func (r Row) Pointer() string {
	if !r.Selected {
		return r.Pad(PointerWidth)
	}
	t := styles.GetTheme()
	color := t.StageFocusedBorder
	if !r.Focused {
		color = t.SubtleText
	}
	return r.Base.Foreground(color).Bold(true).Render("▸ ")
}

// Pad returns n blank cells. Only a selected row needs them styled, to carry
// its background; elsewhere plain spaces look the same and cost nothing.
func (r Row) Pad(n int) string {
	if n <= 0 {
		return ""
	}
	blank := strings.Repeat(" ", n)
	if !r.Selected {
		return blank
	}
	return r.Base.Render(blank)
}

// Cell fits styled content into a column of width cells, keeping the last
// cell as a gutter so neighbouring columns never touch. A zero width hides
// it.
func (r Row) Cell(s string, width int) string {
	if width <= 0 {
		return ""
	}
	w := ansi.StringWidth(s)
	if w > width-1 {
		s = ansi.Truncate(s, width-1, "…")
		// A wide rune at the cut can leave s a cell short, so measure again.
		w = ansi.StringWidth(s)
	}
	return s + r.Pad(width-w)
}

// KeyMap holds the configurable keys. Paging and jump keys (g/G, home/end,
// pgup/pgdown, h/l, left/right) are fixed, matching the Job builds pane.
type KeyMap struct {
	Up     key.Binding
	Down   key.Binding
	Search key.Binding
}

// Model is a scrollable, filterable list of T rendered one line per item.
type Model[T any] struct {
	spec Spec[T]
	keys KeyMap

	width, height int
	focused       bool

	items       []T
	filtered    []T
	selectedIdx int
	selectedID  string
	yOffset     int

	filtering   bool
	filterInput textinput.Model
	filterQuery string

	chrome    block.FrameChrome
	chromeKey chromeKey

	// rows memoizes rendered lines for rowsTheme and rowsWidth.
	rows      map[rowKey]string
	rowsTheme *styles.Theme
	rowsWidth int
}

// rowKey is what tells two renderings of the same items apart, beyond the
// theme and width the whole memo is drawn for.
type rowKey struct {
	id       string
	selected bool
	focused  bool
	variant  string
}

// chromeKey is everything the frame's border chrome is drawn from. The theme
// pointer changes on a theme switch and while a dialog dims the focus accent.
type chromeKey struct {
	theme *styles.Theme
	opts  block.FrameOpts
}

// New returns an empty, focused table.
func New[T any](spec Spec[T], keys KeyMap) *Model[T] {
	ti := textinput.New()
	ti.Prompt = ""
	ti.Placeholder = spec.Placeholder
	ti.CharLimit = 64
	return &Model[T]{
		spec:        spec,
		keys:        keys,
		width:       4,
		height:      4,
		focused:     true,
		filterInput: ti,
	}
}

// SetSize sets the outer frame size, borders included.
func (m *Model[T]) SetSize(width, height int) {
	m.width = max(4, width)
	m.height = max(4, height)
	iw, _ := m.innerSize()
	m.filterInput.SetWidth(max(4, iw-4))
	m.ensureSelectedVisible()
}

func (m *Model[T]) SetFocused(focused bool) {
	m.focused = focused
}

// SetItems replaces the items, keeping the selection on the same item ID
// when it is still present and clamping the cursor otherwise.
func (m *Model[T]) SetItems(items []T) {
	prev := m.SelectedID()
	m.items = items
	m.applyFilter(prev)
}

func (m *Model[T]) Items() []T {
	return m.items
}

// Visible returns the items that pass the current filter, in source order.
func (m *Model[T]) Visible() []T {
	return m.filtered
}

// Counts returns how many items pass the filter and how many there are.
func (m *Model[T]) Counts() (shown, total int) {
	return len(m.filtered), len(m.items)
}

// Selected returns the highlighted item, if any.
func (m *Model[T]) Selected() (T, bool) {
	var zero T
	if len(m.filtered) == 0 {
		return zero, false
	}
	return m.filtered[clamp(m.selectedIdx, 0, len(m.filtered)-1)], true
}

// SelectedID returns the highlighted item's ID, or the last known one while
// the filter hides it.
func (m *Model[T]) SelectedID() string {
	if item, ok := m.Selected(); ok {
		return m.spec.ID(item)
	}
	return m.selectedID
}

// Cursor returns the highlighted row's index among the visible items.
func (m *Model[T]) Cursor() int {
	return m.selectedIdx
}

// Select moves the cursor to the visible item with id and reports whether
// it was found.
func (m *Model[T]) Select(id string) bool {
	for i, item := range m.filtered {
		if m.spec.ID(item) == id {
			m.setCursor(i)
			return true
		}
	}
	return false
}

// SelectIndex moves the cursor to a visible index, clamped to the list.
func (m *Model[T]) SelectIndex(i int) {
	if len(m.filtered) == 0 {
		return
	}
	m.setCursor(clamp(i, 0, len(m.filtered)-1))
}

// IsFiltering reports whether the filter input has focus. Pages return it
// from IsCapturingInput so the shell's letter shortcuts stay out of it.
func (m *Model[T]) IsFiltering() bool {
	return m.filtering
}

func (m *Model[T]) HasActiveFilter() bool {
	return strings.TrimSpace(m.filterQuery) != ""
}

func (m *Model[T]) FilterQuery() string {
	return strings.TrimSpace(m.filterQuery)
}

// ClearFilter closes the filter input and drops the query.
func (m *Model[T]) ClearFilter() {
	m.filtering = false
	m.filterInput.Blur()
	m.filterInput.SetValue("")
	m.filterQuery = ""
	m.applyFilter(m.SelectedID())
}

// HandleKey applies navigation and filter keys. It reports whether the key
// was consumed; unconsumed keys are the page's to handle.
func (m *Model[T]) HandleKey(msg tea.KeyPressMsg) (bool, tea.Cmd) {
	if m.filtering {
		return true, m.updateFilterInput(msg)
	}
	switch {
	case m.spec.Match != nil && key.Matches(msg, m.keys.Search):
		return true, m.startFilter()
	case msg.String() == "esc" && m.HasActiveFilter():
		m.ClearFilter()
		return true, nil
	}
	return m.handleNavigation(msg), nil
}

// Update forwards non-key messages, such as cursor blink or bracketed paste,
// to the filter input while it is open. Pages call it for messages they do not
// handle.
func (m *Model[T]) Update(msg tea.Msg) tea.Cmd {
	if !m.filtering {
		return nil
	}
	if keyMsg, ok := msg.(tea.KeyPressMsg); ok {
		_, cmd := m.HandleKey(keyMsg)
		return cmd
	}
	return m.syncFilterInput(msg)
}

func (m *Model[T]) handleNavigation(msg tea.KeyPressMsg) bool {
	n := len(m.filtered)
	next := m.selectedIdx
	switch {
	case key.Matches(msg, m.keys.Down):
		next++
	case key.Matches(msg, m.keys.Up):
		next--
	default:
		switch msg.String() {
		case "pgdown", "right", "l":
			next += m.visibleRows()
		case "pgup", "left", "h":
			next -= m.visibleRows()
		case "home", "g":
			next = 0
		case "end", "G":
			next = n - 1
		default:
			return false
		}
	}
	if n > 0 {
		m.setCursor(clamp(next, 0, n-1))
	}
	return true
}

func (m *Model[T]) startFilter() tea.Cmd {
	if len(m.items) == 0 {
		return nil
	}
	m.filtering = true
	m.filterInput.SetValue(m.filterQuery)
	m.filterInput.CursorEnd()
	return m.filterInput.Focus()
}

func (m *Model[T]) commitFilter() {
	m.filtering = false
	m.filterInput.Blur()
	m.filterQuery = m.filterInput.Value()
	m.applyFilter(m.SelectedID())
}

func (m *Model[T]) updateFilterInput(msg tea.KeyPressMsg) tea.Cmd {
	switch msg.String() {
	case "enter":
		m.commitFilter()
		return nil
	case "esc":
		m.ClearFilter()
		return nil
	case "up", "down":
		if m.HasActiveFilter() && len(m.filtered) > 0 {
			m.commitFilter()
			return nil
		}
	}
	return m.syncFilterInput(msg)
}

func (m *Model[T]) syncFilterInput(msg tea.Msg) tea.Cmd {
	var cmd tea.Cmd
	m.filterInput, cmd = m.filterInput.Update(msg)
	if next := m.filterInput.Value(); next != m.filterQuery {
		m.filterQuery = next
		m.applyFilter(m.SelectedID())
	}
	return cmd
}

// applyFilter runs on every change to the items or the query, so it also
// drops the memoized rows.
func (m *Model[T]) applyFilter(preserveID string) {
	m.rows = nil
	query := strings.ToLower(strings.TrimSpace(m.filterQuery))
	if query == "" || m.spec.Match == nil {
		m.filtered = m.items
	} else {
		matched := make([]T, 0, len(m.items))
		for _, item := range m.items {
			if m.spec.Match(item, query) {
				matched = append(matched, item)
			}
		}
		m.filtered = matched
	}
	if len(m.filtered) == 0 {
		m.selectedIdx = 0
		m.yOffset = 0
		return
	}
	if preserveID != "" && m.Select(preserveID) {
		return
	}
	m.setCursor(clamp(m.selectedIdx, 0, len(m.filtered)-1))
}

func (m *Model[T]) setCursor(i int) {
	m.selectedIdx = i
	m.selectedID = m.spec.ID(m.filtered[i])
	m.ensureSelectedVisible()
}

func (m *Model[T]) innerSize() (w, h int) {
	return max(1, m.width-2), max(1, m.height-2)
}

func (m *Model[T]) headerHeight() int {
	_, ih := m.innerSize()
	if ih <= headerLines {
		return 1
	}
	return headerLines
}

func (m *Model[T]) bodyHeight() int {
	_, ih := m.innerSize()
	return max(1, ih-m.headerHeight())
}

func (m *Model[T]) visibleRows() int {
	h := m.bodyHeight()
	if m.spec.RowSeparator {
		return (h + 1) / 2
	}
	return h
}

func (m *Model[T]) ensureSelectedVisible() {
	if len(m.filtered) == 0 {
		m.yOffset = 0
		return
	}
	rowsH := m.visibleRows()
	maxOffset := max(0, len(m.filtered)-rowsH)
	y := clamp(m.yOffset, 0, maxOffset)
	if m.selectedIdx < y {
		y = m.selectedIdx
	} else if m.selectedIdx >= y+rowsH {
		y = m.selectedIdx - rowsH + 1
	}
	m.yOffset = clamp(y, 0, maxOffset)
}

// Frame completes opts with the table's size and a "pos/total" bottom
// readout. Title, Note, Right, and Active stay the page's: the accent
// border marks which of several panes has focus, so a page whose table is
// its only pane leaves Active false.
func (m *Model[T]) Frame(opts block.FrameOpts) block.FrameOpts {
	opts.Width = m.width
	opts.Height = m.height
	if opts.BottomRight == "" && len(m.filtered) > 0 {
		opts.BottomRight = fmt.Sprintf("%d/%d", m.selectedIdx+1, len(m.filtered))
	}
	return opts
}

// View renders the framed table: header, divider, and visible rows, or a
// centered empty state.
func (m *Model[T]) View(opts block.FrameOpts) string {
	opts = m.Frame(opts)
	if len(m.items) == 0 {
		return m.Message(opts, Muted(m.spec.EmptyText))
	}
	iw, ih := m.innerSize()
	div := m.divider(iw)
	hdrH := m.headerHeight()
	lines := make([]string, 0, ih)
	lines = append(lines, fitLine(m.renderHeader(iw), iw, Row{}))
	if hdrH >= headerLines {
		lines = append(lines, div)
	}
	if len(m.filtered) == 0 {
		lines = append(lines, lipgloss.Place(iw, m.bodyHeight(), lipgloss.Center, lipgloss.Center, Muted(m.spec.NoMatchText)))
		return block.RenderFrame(opts, strings.Join(lines, "\n"))
	}
	end := min(m.yOffset+m.visibleRows(), len(m.filtered))
	for i := m.yOffset; i < end; i++ {
		if i > m.yOffset && m.spec.RowSeparator {
			lines = append(lines, div)
		}
		lines = append(lines, m.renderRow(i, iw))
	}
	if len(lines) < ih {
		blank := strings.Repeat(" ", iw)
		for len(lines) < ih {
			lines = append(lines, blank)
		}
	}
	return m.frameChrome(opts).Join(lines)
}

// frameChrome returns the border chrome for opts, redrawn only when something
// it shows has changed.
func (m *Model[T]) frameChrome(opts block.FrameOpts) block.FrameChrome {
	key := chromeKey{theme: styles.GetTheme(), opts: opts}
	if key != m.chromeKey {
		m.chrome, m.chromeKey = block.BuildFrameChrome(opts), key
	}
	return m.chrome
}

// Message renders an already-styled body centered inside the table's frame,
// for loading, error, and empty states.
func (m *Model[T]) Message(opts block.FrameOpts, body string) string {
	opts = m.Frame(opts)
	opts.BottomRight = ""
	iw, ih := m.innerSize()
	return block.RenderFrame(opts, lipgloss.Place(iw, ih, lipgloss.Center, lipgloss.Center, body))
}

// Muted styles text as a grey italic empty-state notice.
func Muted(text string) string {
	t := styles.GetTheme()
	return t.S().Base.Foreground(t.Grey).Italic(true).Render(text)
}

func (m *Model[T]) divider(iw int) string {
	t := styles.GetTheme()
	return t.S().Base.Foreground(t.FaintBorder).Render(strings.Repeat("─", iw))
}

func (m *Model[T]) renderHeader(iw int) string {
	t := styles.GetTheme()
	if m.filtering {
		prefix := t.S().Base.Foreground(t.StageFocusedBorder).Bold(true).Render(" / ")
		return prefix + m.filterInput.View()
	}
	subtle := t.S().Base.Foreground(t.SubtleText)
	if m.HasActiveFilter() {
		label := fmt.Sprintf(" Filter: %q  (Esc clears)", m.FilterQuery())
		return subtle.Render(ansi.Truncate(label, iw, "…"))
	}
	if m.spec.Header == nil {
		return ""
	}
	return subtle.Render(m.spec.Header(iw))
}

// renderRow returns row i, from the memo when the Spec allows it.
func (m *Model[T]) renderRow(i, iw int) string {
	if !m.spec.Memoize {
		return m.drawRow(i, iw)
	}
	if theme := styles.GetTheme(); theme != m.rowsTheme || iw != m.rowsWidth {
		m.rows, m.rowsTheme, m.rowsWidth = nil, theme, iw
	}
	key := rowKey{id: m.spec.ID(m.filtered[i]), selected: i == m.selectedIdx, focused: m.focused}
	if m.spec.RowVariant != nil {
		key.variant = m.spec.RowVariant(m.filtered[i])
	}
	if line, ok := m.rows[key]; ok {
		return line
	}
	// Dropping everything when full is enough: the visible rows are back in
	// the memo within one frame.
	if m.rows == nil || len(m.rows) >= rowCacheScreens*m.visibleRows() {
		m.rows = make(map[rowKey]string)
	}
	line := m.drawRow(i, iw)
	m.rows[key] = line
	return line
}

func (m *Model[T]) drawRow(i, iw int) string {
	t := styles.GetTheme()
	selected := i == m.selectedIdx
	base := t.S().Base
	if selected {
		base = base.Background(t.SelectedBackground)
	}
	r := Row{Selected: selected, Focused: m.focused, Width: iw, Base: base}
	return fitLine(m.spec.Row(m.filtered[i], r), iw, r)
}

// fitLine truncates or pads line to exactly width cells, padding with r so a
// selected row's highlight spans the whole frame.
func fitLine(line string, width int, r Row) string {
	w := ansi.StringWidth(line)
	if w > width {
		line = ansi.Truncate(line, width, "")
		// A wide rune at the cut can leave line a cell short.
		w = ansi.StringWidth(line)
	}
	return line + r.Pad(width-w)
}

// PadRight pads s with spaces to width cells, or truncates it with an
// ellipsis. Row callbacks use it to lay out fixed-width columns.
func PadRight(s string, width int) string {
	if width <= 0 {
		return ""
	}
	w := ansi.StringWidth(s)
	if w > width {
		return ansi.Truncate(s, width, "…")
	}
	return s + strings.Repeat(" ", width-w)
}

// FuzzyMatch reports whether every rune of lowerQuery appears in order in
// target (case-insensitive). Callers pass table's already lower-cased query.
func FuzzyMatch(target, lowerQuery string) bool {
	if lowerQuery == "" {
		return true
	}
	tRunes := []rune(strings.ToLower(target))
	ti := 0
	for _, qr := range lowerQuery {
		found := false
		for ti < len(tRunes) {
			if tRunes[ti] == qr {
				ti++
				found = true
				break
			}
			ti++
		}
		if !found {
			return false
		}
	}
	return true
}

func clamp(v, low, high int) int {
	return max(low, min(v, high))
}
