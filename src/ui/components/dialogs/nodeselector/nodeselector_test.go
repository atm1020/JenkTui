package nodeselector

import (
	"fmt"
	"reflect"
	"strings"
	"testing"

	"github.com/atm1020/jenktui/src/config"
	appcontext "github.com/atm1020/jenktui/src/context"
	"github.com/atm1020/jenktui/src/ui/dialogshell"
	"github.com/atm1020/jenktui/src/ui/styles"
	"github.com/atm1020/jenktui/src/ui/util"

	tea "charm.land/bubbletea/v2"
	"charm.land/lipgloss/v2"
	"github.com/charmbracelet/x/ansi"
)

func testNodes() []NodeItem {
	return []NodeItem{
		NewNodeItem("linux-agent-01", []string{"Checkout", "Build"}),
		NewNodeItem("jenkins-agent-from-template-with-a-very-long-pod-suffix-lz8kq", []string{"Integration"}),
		NewNodeItem("", []string{"Deploy"}),
	}
}

func newTestDialog(nodes []NodeItem, width, height int) *Dialog {
	cfg := config.GetDefaultConfig()
	return New(&appcontext.ProgramContext{Config: cfg}, nodes, width, height)
}

func findLineContaining(s, substr string) string {
	for line := range strings.SplitSeq(s, "\n") {
		if strings.Contains(line, substr) {
			return line
		}
	}
	return ""
}

func TestNodeSelectorRendersInFramedDialogShell(t *testing.T) {
	d := newTestDialog(testNodes(), 100, 30)

	plain := ansi.Strip(d.View())
	lines := strings.Split(plain, "\n")
	if len(lines) < 8 {
		t.Fatalf("expected framed dialog with rows and footer hints:\n%s", plain)
	}
	if !strings.HasPrefix(lines[0], "╭─ Select node to copy ") || !strings.Contains(lines[0], "3 nodes") || !strings.HasSuffix(lines[0], "╮") {
		t.Fatalf("unexpected top border: %q", lines[0])
	}
	last := lines[len(lines)-1]
	if !strings.HasPrefix(last, "╰") || !strings.HasSuffix(last, "╯") {
		t.Fatalf("unexpected bottom border: %q", last)
	}
	outerW := ansi.StringWidth(lines[0])
	divider := "│" + strings.Repeat("─", outerW-2) + "│"
	if !strings.Contains(plain, divider) {
		t.Fatalf("expected full-width footer divider:\n%s", plain)
	}
	if !strings.Contains(plain, " · ") || !strings.Contains(plain, "copy") {
		t.Fatalf("expected dialogshell footer hints:\n%s", plain)
	}

	firstRow := findLineContaining(plain, "linux-agent-01")
	if !strings.Contains(firstRow, "▸") {
		t.Fatalf("expected cursor pointer on first node row: %q", firstRow)
	}
	if !strings.Contains(plain, "Stages: Checkout, Build") || !strings.Contains(plain, "built-in") {
		t.Fatalf("expected stages and built-in display name:\n%s", plain)
	}

	var _ util.JenkTuiDialogModel = d
}

func TestRenderNodeRowMiddleTruncatesLongNameAndSanitizesMultilineStages(t *testing.T) {
	t.Run("long node name fits in two lines within width", func(t *testing.T) {
		item := NewNodeItem("jenkins-agent-from-template-with-a-very-long-pod-suffix-lz8kq", []string{"Build", "Integration"})
		m := dialogshell.RowLayout{OuterW: 20, InnerW: 18, PadX: 1, ContentW: 16}
		rendered := ansi.Strip(renderNodeRow(item, true, false, m, styles.GetTheme()))
		if got := lipgloss.Height(rendered); got != 2 {
			t.Fatalf("row height = %d, want 2:\n%q", got, rendered)
		}
		lines := strings.Split(rendered, "\n")
		for i, line := range lines {
			if got := ansi.StringWidth(line); got != m.InnerW {
				t.Fatalf("line %d width = %d, want %d: %q", i, got, m.InnerW, line)
			}
		}
		if !strings.Contains(lines[0], "…") || !strings.Contains(lines[0], "lz8kq") {
			t.Fatalf("expected middle-truncated pod name preserving suffix: %q", lines[0])
		}
	})

	t.Run("multiline stage names sanitize into single stages line", func(t *testing.T) {
		item := NewNodeItem("linux-1", []string{"Build\nline2\nline3"})
		m := dialogshell.RowLayout{OuterW: 64, InnerW: 62, PadX: 2, ContentW: 58}
		rendered := ansi.Strip(renderNodeRow(item, false, false, m, styles.GetTheme()))
		lines := strings.Split(rendered, "\n")
		if len(lines) != 2 {
			t.Fatalf("row produced %d lines, want 2:\n%q", len(lines), rendered)
		}
		if !strings.Contains(lines[1], "Stages: Build line2 line3") {
			t.Fatalf("unexpected sanitized stages line: %q", lines[1])
		}
	})
}

func TestSelectCopiesRawBuiltInAndNamedNodeAndCloses(t *testing.T) {
	t.Run("built-in empty node", func(t *testing.T) {
		dialog := newTestDialog([]NodeItem{NewNodeItem("", []string{"Build"})}, 80, 30)

		_, cmd := dialog.Update(tea.KeyPressMsg{Code: tea.KeyEnter})
		if cmd == nil {
			t.Fatal("select returned nil command")
		}
		batch, ok := cmd().(tea.BatchMsg)
		if !ok || len(batch) != 3 {
			t.Fatalf("select returned %T, want three-command BatchMsg", cmd())
		}
		if got, want := batch[0](), tea.SetClipboard("")(); !reflect.DeepEqual(got, want) {
			t.Fatalf("clipboard message = %#v, want %#v", got, want)
		}
		notification, ok := batch[1]().(util.FooterNotiMsg)
		if !ok || notification.Message != "Copied node: built-in (empty)" || notification.Type != util.NotiSuccess {
			t.Fatalf("notification = %#v, want NotiSuccess built-in message", notification)
		}
		if _, ok := batch[2]().(util.CloseDialogMsg); !ok {
			t.Fatalf("close message = %T, want CloseDialogMsg", batch[2]())
		}
	})

	t.Run("navigating down copies second node and close cancels", func(t *testing.T) {
		dialog := newTestDialog(testNodes(), 80, 30)
		_, _ = dialog.Update(tea.KeyPressMsg{Code: 'j'})
		_, cmd := dialog.Update(tea.KeyPressMsg{Code: tea.KeyEnter})
		batch, ok := cmd().(tea.BatchMsg)
		if !ok || len(batch) != 3 {
			t.Fatalf("select returned %T, want three-command BatchMsg", cmd())
		}
		wantName := testNodes()[1].Name
		if got, want := batch[0](), tea.SetClipboard(wantName)(); !reflect.DeepEqual(got, want) {
			t.Fatalf("clipboard message = %#v, want %#v", got, want)
		}
		noti, ok := batch[1]().(util.FooterNotiMsg)
		if !ok || noti.Type != util.NotiSuccess || !strings.HasSuffix(noti.Message, "lz8kq") {
			t.Fatalf("notification = %#v, want truncated pod suffix", noti)
		}

		_, closeCmd := dialog.Update(tea.KeyPressMsg{Code: 'c', Mod: tea.ModCtrl})
		if closeCmd == nil {
			t.Fatal("close returned nil command")
		}
		if _, ok := closeCmd().(util.CloseDialogMsg); !ok {
			t.Fatalf("close returned %T, want CloseDialogMsg", closeCmd())
		}
	})
}

func TestCopyNotificationIncludesNodeNameAndTruncatesLongPods(t *testing.T) {
	named := CopyNotification("linux-1")
	if named.Type != util.NotiSuccess || named.Message != "Copied node: linux-1" {
		t.Fatalf("named notification = %#v", named)
	}

	longPod := "jenkins-agent-go-1-24-multi-region-canary-verification-worker-x7k9p"
	podNoti := CopyNotification(longPod)
	if podNoti.Type != util.NotiSuccess || !strings.HasPrefix(podNoti.Message, "Copied node: ") ||
		!strings.Contains(podNoti.Message, "…") || !strings.HasSuffix(podNoti.Message, "x7k9p") {
		t.Fatalf("long pod notification = %#v", podNoti)
	}

	injected := CopyNotification("linux-\x1b[31m1\x1b[0m\x07\n")
	if injected.Message != "Copied node: linux-1" {
		t.Fatalf("injected notification = %q, want %q", injected.Message, "Copied node: linux-1")
	}
}

func TestNodeSelectorClampsAndScrollsAcrossNarrowAndShortViewports(t *testing.T) {
	nodes := make([]NodeItem, 8)
	for i := range nodes {
		nodes[i] = NewNodeItem(fmt.Sprintf("agent-worker-%02d", i+1), []string{fmt.Sprintf("Stage %02d", i+1)})
	}

	d := newTestDialog(nodes, 80, 12)
	w, h := d.Dimensions()
	maxH := dialogshell.MaxOverlayHeight(12)
	if w > 80 || h > maxH {
		t.Fatalf("dialog %dx%d exceeds overlay bounds 80x%d", w, h, maxH)
	}
	plain := ansi.Strip(d.View())
	if !strings.Contains(plain, "agent-worker-01") || !strings.Contains(plain, "/8") {
		t.Fatalf("expected top node and scroll range indicator:\n%s", plain)
	}

	// Scroll to bottom node and copy it.
	for range len(nodes) {
		_, _ = d.Update(tea.KeyPressMsg{Code: tea.KeyDown})
	}
	bottom := ansi.Strip(d.View())
	if !strings.Contains(bottom, "agent-worker-08") || !strings.Contains(bottom, "-8/8") {
		t.Fatalf("expected bottom node visible with updated scroll range:\n%s", bottom)
	}

	// Narrow widths keep uniform outer frame width within terminal bounds.
	for _, width := range []int{44, 28, 20} {
		_, _ = d.Update(tea.WindowSizeMsg{Width: width, Height: 24})
		narrow := ansi.Strip(d.View())
		lines := strings.Split(narrow, "\n")
		outerW := ansi.StringWidth(lines[0])
		if outerW > width {
			t.Fatalf("width=%d: outerW=%d exceeds terminal width:\n%s", width, outerW, narrow)
		}
		for i, line := range lines {
			if got := ansi.StringWidth(line); got != outerW {
				t.Fatalf("width=%d: line %d width=%d, want %d:\n%s", width, i, got, outerW, narrow)
			}
		}
	}

	// Ultra-short terminal falls back to compact 1-line row without exceeding bounds.
	_, _ = d.Update(tea.WindowSizeMsg{Width: 60, Height: 7})
	compactW, compactH := d.Dimensions()
	if compactW > 60 || compactH > dialogshell.MaxOverlayHeight(7) {
		t.Fatalf("compact dialog %dx%d exceeds bounds 60x%d", compactW, compactH, dialogshell.MaxOverlayHeight(7))
	}
	if !strings.Contains(ansi.Strip(d.View()), "agent-worker-08") {
		t.Fatalf("expected active node visible in compact mode:\n%s", ansi.Strip(d.View()))
	}

	// Empty list renders safely.
	empty := newTestDialog(nil, 80, 24)
	if !strings.Contains(ansi.Strip(empty.View()), "No nodes available") {
		t.Fatalf("expected empty state message:\n%s", ansi.Strip(empty.View()))
	}
}

func TestNodeSelectorKeepsTransparentCanvasExceptSelectedNode(t *testing.T) {
	prevTheme := styles.GetCurrentThemeType()
	styles.SwitchTheme(styles.Github)
	t.Cleanup(func() { styles.SwitchTheme(prevTheme) })

	d := newTestDialog(testNodes(), 100, 30)
	bgLines := 0
	for line := range strings.SplitSeq(d.View(), "\n") {
		if strings.Contains(line, "[48;") || strings.Contains(line, ";48;") {
			bgLines++
		}
	}
	// Selected node occupies 2 lines (name + stages).
	if bgLines != 2 {
		t.Fatalf("expected only the 2 selected node lines to paint a background SGR, got %d:\n%q", bgLines, d.View())
	}

	empty := newTestDialog(nil, 100, 30)
	if view := empty.View(); strings.Contains(view, "[48;") || strings.Contains(view, ";48;") {
		t.Fatalf("empty node selector painted background SGR instead of staying transparent:\n%q", view)
	}
}
