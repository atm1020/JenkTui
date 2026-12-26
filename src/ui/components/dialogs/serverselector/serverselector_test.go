package serverselector

import (
	"fmt"
	"strings"
	"testing"

	tea "charm.land/bubbletea/v2"
	"github.com/atm1020/jenktui/src/config"
	"github.com/atm1020/jenktui/src/context"
	"github.com/atm1020/jenktui/src/ui/dialogshell"
	"github.com/atm1020/jenktui/src/ui/styles"
	"github.com/atm1020/jenktui/src/ui/util"
	"github.com/charmbracelet/x/ansi"
)

func testServers() []context.ServerConfig {
	return []context.ServerConfig{
		{ID: "local", Name: "Local", JenkinsURL: "http://localhost:8080", Username: "admin", APIToken: "secret-local-token"},
		{ID: "prod", Name: "Production EU", JenkinsURL: "https://jenkins.prod.internal:8443", Username: "ops", APIToken: "secret-prod-token"},
	}
}

func TestManagementActionsCarryOnlyIdentity(t *testing.T) {
	conf := config.GetDefaultConfig().KeyMapConfig.Dialog.ServerSelector
	conf.Add = context.KeyBinding{"n"}
	conf.Edit = context.KeyBinding{"r"}
	d := New([]context.ServerConfig{{ID: "stable", Name: "Local", APIToken: "not-for-form"}}, 100, 30, conf)
	for _, tc := range []struct {
		code rune
		id   string
	}{{'n', ""}, {'r', "stable"}} {
		_, cmd := d.Update(tea.KeyPressMsg{Code: tc.code})
		if cmd == nil {
			t.Fatal("configured management key not handled")
		}
		msg, ok := cmd().(SetupMsg)
		if !ok || msg.ID != tc.id {
			t.Fatal("management action did not carry expected identity")
		}
	}
}

func TestServerSelectorRendersInFramedDialogShell(t *testing.T) {
	conf := config.GetDefaultConfig().KeyMapConfig.Dialog.ServerSelector
	d := New(testServers(), 100, 30, conf)
	d.SetActiveServerID("prod")

	view := d.View()
	plain := ansi.Strip(view)
	lines := strings.Split(plain, "\n")
	if len(lines) < 6 {
		t.Fatalf("expected framed dialog with rows and footer hints:\n%s", plain)
	}
	if !strings.HasPrefix(lines[0], "╭─ Select Jenkins server ") || !strings.Contains(lines[0], "2 servers") || !strings.HasSuffix(lines[0], "╮") {
		t.Fatalf("unexpected top border: %q", lines[0])
	}
	if strings.TrimSpace(strings.Trim(lines[1], "│")) != "" {
		t.Fatalf("expected top breathing row below top border:\n%s", plain)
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
	if !strings.Contains(plain, " · ") {
		t.Fatalf("expected dialogshell footer hints:\n%s", plain)
	}
	if !strings.Contains(plain, "d delete") || !strings.Contains(plain, "ctrl+c close") {
		t.Fatalf("expected delete and close hints in footer:\n%s", plain)
	}
	if strings.Contains(plain, "secret-local-token") || strings.Contains(plain, "secret-prod-token") {
		t.Fatalf("server selector leaked API token:\n%s", plain)
	}

	localRow := findLineContaining(plain, "Local")
	prodRow := findLineContaining(plain, "Production EU")
	if !strings.Contains(localRow, "▸") || strings.Contains(localRow, "current") {
		t.Fatalf("expected initial cursor on first row without current tag: %q", localRow)
	}
	if strings.Contains(prodRow, "▸") || !strings.Contains(prodRow, "current") {
		t.Fatalf("expected active server row to show current badge: %q", prodRow)
	}

	// Move down and select second server.
	_, _ = d.Update(tea.KeyPressMsg{Code: 'j'})
	moved := ansi.Strip(d.View())
	if !strings.Contains(findLineContaining(moved, "Production EU"), "▸") {
		t.Fatalf("expected pointer on second row after j:\n%s", moved)
	}
	_, cmd := d.Update(tea.KeyPressMsg{Code: tea.KeyEnter})
	if cmd == nil {
		t.Fatal("expected SelectedMsg command")
	}
	msg, ok := cmd().(SelectedMsg)
	if !ok || msg.Server.ID != "prod" {
		t.Fatalf("expected prod selection, got %+v", msg)
	}

	var _ util.JenkTuiDialogModel = d
}

func TestServerSelectorAlignsNameAndURLAndTruncatesNarrowly(t *testing.T) {
	conf := config.GetDefaultConfig().KeyMapConfig.Dialog.ServerSelector
	t.Run("URLs align to one column across varying server names", func(t *testing.T) {
		d := New(testServers(), 120, 30, conf)
		plain := ansi.Strip(d.View())
		localLine := findLineContaining(plain, "Local")
		prodLine := findLineContaining(plain, "Production EU")
		localURLCol := ansi.StringWidth(localLine[:strings.Index(localLine, "http://localhost:8080")])
		prodURLCol := ansi.StringWidth(prodLine[:strings.Index(prodLine, "https://jenkins.prod.internal:8443")])
		if localURLCol != prodURLCol {
			t.Fatalf("URL columns misaligned: local=%d prod=%d\n%s", localURLCol, prodURLCol, plain)
		}
	})

	t.Run("narrow widths truncate without breaking uniform frame width", func(t *testing.T) {
		servers := []context.ServerConfig{
			{ID: "a", Name: "Very Long Production Cluster Name", JenkinsURL: "https://very-long-jenkins-hostname.internal.example.com:8443/jenkins"},
			{ID: "b", Name: "Local", JenkinsURL: "http://localhost:8080"},
		}
		d := New(servers, 100, 30, conf)
		d.SetActiveServerID("a")

		for _, w := range []int{44, 28, 20} {
			_, _ = d.Update(tea.WindowSizeMsg{Width: w, Height: 24})
			plain := ansi.Strip(d.View())
			lines := strings.Split(plain, "\n")
			outerW := ansi.StringWidth(lines[0])
			if outerW > w {
				t.Fatalf("width=%d: dialog outerW=%d exceeds terminal width:\n%s", w, outerW, plain)
			}
			for i, line := range lines {
				if got := ansi.StringWidth(line); got != outerW {
					t.Fatalf("width=%d: line %d width=%d, want uniform %d:\n%s", w, i, got, outerW, plain)
				}
			}
			if !strings.Contains(plain, "…") {
				t.Fatalf("width=%d: expected ellipsis truncation on long row:\n%s", w, plain)
			}
		}
	})
}

func TestServerSelectorScrollsLongListAndClampsShortViewport(t *testing.T) {
	conf := config.GetDefaultConfig().KeyMapConfig.Dialog.ServerSelector
	servers := make([]context.ServerConfig, 12)
	for i := range servers {
		servers[i] = context.ServerConfig{
			ID:         fmt.Sprintf("srv-%02d", i+1),
			Name:       fmt.Sprintf("Server %02d", i+1),
			JenkinsURL: fmt.Sprintf("https://jenkins-%02d.example.com", i+1),
		}
	}

	d := New(servers, 80, 11, conf)
	w, h := d.Dimensions()
	maxH := dialogshell.MaxOverlayHeight(11)
	if w > 80 || h > maxH {
		t.Fatalf("dialog %dx%d exceeds overlay bounds 80x%d", w, h, maxH)
	}
	plain := ansi.Strip(d.View())
	if !strings.Contains(plain, "Server 01") || !strings.Contains(plain, "/12") {
		t.Fatalf("expected top rows and scroll range indicator:\n%s", plain)
	}

	// Scroll to the bottom server.
	for range len(servers) {
		_, _ = d.Update(tea.KeyPressMsg{Code: tea.KeyDown})
	}
	bottom := ansi.Strip(d.View())
	if !strings.Contains(bottom, "Server 12") || !strings.Contains(bottom, "-12/12") {
		t.Fatalf("expected bottom server visible with updated range:\n%s", bottom)
	}
	_, cmd := d.Update(tea.KeyPressMsg{Code: tea.KeyEnter})
	if cmd == nil {
		t.Fatal("expected selection command at bottom")
	}
	if msg, ok := cmd().(SelectedMsg); !ok || msg.Server.ID != "srv-12" {
		t.Fatalf("expected srv-12, got %+v", msg)
	}

	// Scroll back up to first row.
	for range len(servers) {
		_, _ = d.Update(tea.KeyPressMsg{Code: tea.KeyUp})
	}
	top := ansi.Strip(d.View())
	if !strings.Contains(top, "Server 01") || !strings.Contains(top, "1-") {
		t.Fatalf("expected Server 01 visible after scrolling up:\n%s", top)
	}

	// Empty list renders safely.
	empty := New(nil, 80, 24, conf)
	if !strings.Contains(ansi.Strip(empty.View()), "No Jenkins servers configured") {
		t.Fatalf("expected empty state message:\n%s", ansi.Strip(empty.View()))
	}
}

func TestServerSelectorKeepsTransparentCanvasExceptSelectedRow(t *testing.T) {
	prevTheme := styles.GetCurrentThemeType()
	styles.SwitchTheme(styles.Github)
	t.Cleanup(func() { styles.SwitchTheme(prevTheme) })

	conf := config.GetDefaultConfig().KeyMapConfig.Dialog.ServerSelector
	d := New(testServers(), 100, 30, conf)
	d.SetActiveServerID("local")

	bgLines := 0
	for line := range strings.SplitSeq(d.View(), "\n") {
		if strings.Contains(line, "[48;") || strings.Contains(line, ";48;") {
			bgLines++
		}
	}
	if bgLines != 1 {
		t.Fatalf("expected only the 1 selected row to paint a background SGR, got %d:\n%q", bgLines, d.View())
	}

	empty := New(nil, 100, 30, conf)
	if view := empty.View(); strings.Contains(view, "[48;") || strings.Contains(view, ";48;") {
		t.Fatalf("empty server selector painted a background SGR instead of staying transparent:\n%q", view)
	}
}

func TestServerSelectorDeleteActionAndCursorClamping(t *testing.T) {
	conf := config.GetDefaultConfig().KeyMapConfig.Dialog.ServerSelector
	conf.Delete = context.KeyBinding{"x"}
	d := New(testServers(), 100, 30, conf)

	// Help lists include delete.
	if len(d.keys.ShortHelp()) < 4 || d.keys.ShortHelp()[3].Help().Desc != "delete" {
		t.Fatalf("expected delete in ShortHelp, got %+v", d.keys.ShortHelp())
	}
	if len(d.keys.FullHelp()) == 0 || len(d.keys.FullHelp()[0]) != len(d.keys.ShortHelp()) {
		t.Fatalf("expected FullHelp to include delete binding, got %+v", d.keys.FullHelp())
	}

	// SetCursor clamps out-of-bounds indices cleanly.
	d.SetCursor(99)
	if d.cursor != 1 {
		t.Fatalf("cursor = %d, want clamped 1", d.cursor)
	}
	_, cmd := d.Update(tea.KeyPressMsg{Code: 'x'})
	if cmd == nil {
		t.Fatal("configured delete key not handled")
	}
	msg, ok := cmd().(DeleteMsg)
	if !ok || msg.ID != "prod" || msg.Name != "Production EU" || msg.Cursor != 1 {
		t.Fatalf("unexpected DeleteMsg: %+v", msg)
	}

	d.SetCursor(-5)
	if d.cursor != 0 {
		t.Fatalf("cursor = %d, want clamped 0", d.cursor)
	}

	// Deleting on an empty list is a no-op.
	empty := New(nil, 100, 30, conf)
	if _, emptyCmd := empty.Update(tea.KeyPressMsg{Code: 'x'}); emptyCmd != nil {
		t.Fatal("delete on empty list should return nil cmd")
	}
}

func findLineContaining(s, substr string) string {
	for line := range strings.SplitSeq(s, "\n") {
		if strings.Contains(line, substr) {
			return line
		}
	}
	return ""
}
