package table

import (
	"fmt"
	"strings"
	"testing"

	"github.com/atm1020/jenktui/src/ui/block"

	"charm.land/bubbles/v2/key"
	tea "charm.land/bubbletea/v2"
	"github.com/charmbracelet/x/ansi"
)

type item struct{ id, name string }

func newTable(n int) *Model[item] {
	spec := Spec[item]{
		ID:          func(i item) string { return i.id },
		Match:       func(i item, q string) bool { return strings.Contains(strings.ToLower(i.name), q) },
		Header:      func(int) string { return "  NAME" },
		Row:         func(i item, r Row) string { return r.Pointer() + r.Base.Render(i.name) },
		EmptyText:   "No items",
		NoMatchText: "No matching items",
	}
	keys := KeyMap{
		Up:     key.NewBinding(key.WithKeys("up", "k")),
		Down:   key.NewBinding(key.WithKeys("down", "j")),
		Search: key.NewBinding(key.WithKeys("/")),
	}
	m := New(spec, keys)
	m.SetSize(40, 10) // 6 visible rows
	items := make([]item, n)
	for i := range items {
		items[i] = item{id: fmt.Sprint(i), name: fmt.Sprintf("job-%d", i)}
	}
	m.SetItems(items)
	return m
}

func press(m *Model[item], keys ...string) {
	for _, k := range keys {
		var msg tea.KeyPressMsg
		switch k {
		case "esc":
			msg = tea.KeyPressMsg{Code: tea.KeyEscape}
		case "enter":
			msg = tea.KeyPressMsg{Code: tea.KeyEnter}
		case "pgdown":
			msg = tea.KeyPressMsg{Code: tea.KeyPgDown}
		default:
			r := []rune(k)[0]
			msg = tea.KeyPressMsg{Code: r, Text: k}
		}
		m.HandleKey(msg)
	}
}

func typeText(m *Model[item], s string) {
	for _, r := range s {
		m.HandleKey(tea.KeyPressMsg{Code: r, Text: string(r)})
	}
}

func selectedID(t *testing.T, m *Model[item]) string {
	t.Helper()
	it, ok := m.Selected()
	if !ok {
		t.Fatal("no selection")
	}
	return it.id
}

func TestSetItemsKeepsSelectionByID(t *testing.T) {
	m := newTable(5)
	press(m, "j", "j")
	if got := selectedID(t, m); got != "2" {
		t.Fatalf("selected %q, want 2", got)
	}
	// Item 2 moves to the front: the cursor follows it.
	m.SetItems([]item{{"2", "job-2"}, {"0", "job-0"}, {"1", "job-1"}})
	if got, cur := selectedID(t, m), m.Cursor(); got != "2" || cur != 0 {
		t.Fatalf("selected %q at %d, want 2 at 0", got, cur)
	}
	// Item 2 disappears: the cursor clamps instead of pointing past the end.
	m.SetItems([]item{{"0", "job-0"}})
	if got := selectedID(t, m); got != "0" {
		t.Fatalf("selected %q, want 0", got)
	}
}

func TestNavigationClampsAndScrolls(t *testing.T) {
	m := newTable(20)
	press(m, "k")
	if m.Cursor() != 0 {
		t.Fatalf("cursor %d, want 0", m.Cursor())
	}
	press(m, "G")
	if m.Cursor() != 19 {
		t.Fatalf("cursor %d, want 19", m.Cursor())
	}
	view := m.View(block.FrameOpts{Title: "items"})
	if !strings.Contains(view, "job-19") || strings.Contains(view, "job-0 ") {
		t.Fatalf("view did not scroll to the end:\n%s", view)
	}
	if !strings.Contains(view, "20/20") {
		t.Fatalf("missing pos/total readout:\n%s", view)
	}
	press(m, "g", "pgdown")
	if m.Cursor() != 6 {
		t.Fatalf("pgdown moved to %d, want one page (6)", m.Cursor())
	}
}

func TestFilterLifecycle(t *testing.T) {
	m := newTable(12)
	press(m, "/")
	if !m.IsFiltering() {
		t.Fatal("/ did not open the filter")
	}
	typeText(m, "1")
	if shown, total := m.Counts(); shown != 3 || total != 12 { // job-1, job-10, job-11
		t.Fatalf("counts %d/%d, want 3/12", shown, total)
	}
	press(m, "enter")
	if m.IsFiltering() || m.FilterQuery() != "1" {
		t.Fatalf("enter should commit: filtering=%v query=%q", m.IsFiltering(), m.FilterQuery())
	}
	if !strings.Contains(m.View(block.FrameOpts{}), `Filter: "1"`) {
		t.Fatal("applied filter not shown in header")
	}
	press(m, "esc")
	if m.HasActiveFilter() {
		t.Fatal("esc should clear an applied filter")
	}
	if shown, _ := m.Counts(); shown != 12 {
		t.Fatalf("shown %d after clearing, want 12", shown)
	}
}

func TestFilterKeepsSourceOrder(t *testing.T) {
	m := newTable(12)
	press(m, "/")
	typeText(m, "1")
	var ids []string
	for _, it := range m.Visible() {
		ids = append(ids, it.id)
	}
	if got := strings.Join(ids, ","); got != "1,10,11" {
		t.Fatalf("visible %s, want 1,10,11", got)
	}
}

func TestEscWhileTypingDropsQuery(t *testing.T) {
	m := newTable(5)
	press(m, "/")
	typeText(m, "zzz")
	if !strings.Contains(m.View(block.FrameOpts{}), "No matching items") {
		t.Fatal("missing no-match state")
	}
	press(m, "esc")
	if m.IsFiltering() || m.HasActiveFilter() {
		t.Fatal("esc while typing should close and clear the filter")
	}
}

func TestSearchDisabledWithoutMatch(t *testing.T) {
	m := newTable(3)
	m.spec.Match = nil
	press(m, "/")
	if m.IsFiltering() {
		t.Fatal("filter opened without a Match func")
	}
}

func TestUnhandledKeysFallThrough(t *testing.T) {
	m := newTable(3)
	if handled, _ := m.HandleKey(tea.KeyPressMsg{Code: 'F', Text: "F"}); handled {
		t.Fatal("page keys must not be consumed by the table")
	}
	if handled, _ := m.HandleKey(tea.KeyPressMsg{Code: tea.KeyEscape}); handled {
		t.Fatal("esc without a filter belongs to the page")
	}
}

func TestViewFillsFrameExactly(t *testing.T) {
	for _, n := range []int{0, 3, 50} {
		m := newTable(n)
		m.SetItems(append(m.Items(), item{"long", strings.Repeat("x", 200)}))
		press(m, "G")
		lines := strings.Split(m.View(block.FrameOpts{Title: "items", Right: "51 items"}), "\n")
		if len(lines) != 10 {
			t.Fatalf("n=%d: %d lines, want 10", n, len(lines))
		}
		for i, l := range lines {
			if w := ansi.StringWidth(l); w != 40 {
				t.Fatalf("n=%d line %d width %d, want 40: %q", n, i, w, l)
			}
		}
	}
}

func TestEmptyState(t *testing.T) {
	m := newTable(0)
	view := m.View(block.FrameOpts{Title: "items"})
	if !strings.Contains(view, "No items") {
		t.Fatalf("missing empty state:\n%s", view)
	}
	if _, ok := m.Selected(); ok {
		t.Fatal("empty table reports a selection")
	}
	press(m, "/", "j")
	if m.IsFiltering() {
		t.Fatal("filter opened on an empty table")
	}
}

// TestFrameLeavesActiveToThePage: the accent border marks the focused pane
// among several, so the table must not force it on a single-pane page.
func TestFrameLeavesActiveToThePage(t *testing.T) {
	m := newTable(3)
	if m.Frame(block.FrameOpts{}).Active {
		t.Fatal("table turned the accent border on by itself")
	}
	if !m.Frame(block.FrameOpts{Active: true}).Active {
		t.Fatal("table dropped the page's Active choice")
	}
}

func TestRowSeparatorRendersBetweenRowsAndAdjustsPaging(t *testing.T) {
	m := newTable(10)
	m.spec.RowSeparator = true
	m.SetSize(40, 10) // innerH=8, bodyHeight=6 -> 3 visible rows (row, sep, row, sep, row = 5 lines)

	view := m.View(block.FrameOpts{Title: "items"})
	lines := strings.Split(view, "\n")
	if len(lines) != 10 {
		t.Fatalf("got %d lines, want 10", len(lines))
	}
	for i, l := range lines {
		if w := ansi.StringWidth(l); w != 40 {
			t.Fatalf("line %d width %d, want 40: %q", i, w, ansi.Strip(l))
		}
	}

	stripped := ansi.Strip(view)
	// Visible rows: job-0, job-1, job-2; job-3 is scrolled off.
	for _, want := range []string{"job-0", "job-1", "job-2"} {
		if !strings.Contains(stripped, want) {
			t.Fatalf("missing %s in view:\n%s", want, stripped)
		}
	}
	if strings.Contains(stripped, "job-3") {
		t.Fatalf("job-3 should be off-screen when row separators are enabled:\n%s", stripped)
	}

	// Count horizontal divider lines inside the frame (header divider + 2 row separators = 3).
	rule := "│" + strings.Repeat("─", 38) + "│"
	divCount := 0
	for _, l := range lines {
		if ansi.Strip(l) == rule {
			divCount++
		}
	}
	if divCount != 3 {
		t.Fatalf("divider line count = %d, want 3 (1 header + 2 between 3 rows):\n%s", divCount, stripped)
	}

	// Paging advances by one visible page (3 rows), not the raw body line count (6).
	press(m, "pgdown")
	if m.Cursor() != 3 {
		t.Fatalf("pgdown moved to %d, want 3", m.Cursor())
	}

	// Jumping to the end shows the last row inside the frame without overflowing.
	press(m, "G")
	if m.Cursor() != 9 {
		t.Fatalf("G moved to %d, want 9", m.Cursor())
	}
	endView := ansi.Strip(m.View(block.FrameOpts{Title: "items"}))
	if !strings.Contains(endView, "job-9") || strings.Contains(endView, "job-0") {
		t.Fatalf("view did not scroll to end:\n%s", endView)
	}
	if got := len(strings.Split(endView, "\n")); got != 10 {
		t.Fatalf("end view has %d lines, want 10", got)
	}

	// Single item has only the header divider, no trailing row separator.
	m.SetItems([]item{{id: "0", name: "only"}})
	singleLines := strings.Split(m.View(block.FrameOpts{Title: "items"}), "\n")
	divCount = 0
	for _, l := range singleLines {
		if ansi.Strip(l) == rule {
			divCount++
		}
	}
	if divCount != 1 {
		t.Fatalf("single-item divider count = %d, want 1 (header only)", divCount)
	}
}

func TestBracketedPasteUpdatesFilterImmediately(t *testing.T) {
	m := newTable(5)
	press(m, "/")
	m.Update(tea.PasteMsg{Content: "job-3"})

	if got := m.FilterQuery(); got != "job-3" {
		t.Fatalf("FilterQuery after paste = %q, want %q", got, "job-3")
	}
	shown, total := m.Counts()
	if shown != 1 || total != 5 {
		t.Fatalf("counts after paste = %d/%d, want 1/5", shown, total)
	}
	if got := m.SelectedID(); got != "3" {
		t.Fatalf("selected after paste = %q, want 3", got)
	}
}

func TestShortHeightKeepsSelectedRowVisible(t *testing.T) {
	m := newTable(3)
	m.SetSize(30, 4) // innerH=2: omit header divider so 1 row stays visible

	view := ansi.Strip(m.View(block.FrameOpts{Title: "items"}))
	if got := len(strings.Split(view, "\n")); got != 4 {
		t.Fatalf("got %d lines, want 4:\n%s", got, view)
	}
	if !strings.Contains(view, "job-0") {
		t.Fatalf("selected row clipped at height 4:\n%s", view)
	}
}
