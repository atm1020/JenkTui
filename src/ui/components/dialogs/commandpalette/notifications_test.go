package commandpalette

import (
	"strings"
	"testing"

	tea "charm.land/bubbletea/v2"
	"github.com/atm1020/jenktui/src/config"
	"github.com/atm1020/jenktui/src/context"
	"github.com/atm1020/jenktui/src/ui/dialogshell"
	"github.com/atm1020/jenktui/src/ui/util"
	"github.com/charmbracelet/x/ansi"
)

func TestNotificationStyleChooser(t *testing.T) {
	for _, tc := range []struct {
		name      string
		current   context.NotificationConfig
		want      Action
		wantTitle string
	}{
		{"off", context.NotificationConfig{}, NotificationsOff, "Off"},
		{"silent", context.NotificationConfig{DesktopEnabled: true}, NotificationsSilent, "On without bell"},
		{"bell", context.NotificationConfig{DesktopEnabled: true, SoundEnabled: true}, NotificationsBell, "On with bell"},
		{"disabled with stale sound", context.NotificationConfig{SoundEnabled: true}, NotificationsOff, "Off"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			d := NewNotificationStyle(tc.current, 100, 30, config.GetDefaultConfig().KeyMapConfig.Dialog.CommandPalette)
			plain := ansi.Strip(d.View())
			lines := strings.Split(plain, "\n")
			if !strings.HasPrefix(lines[0], "╭─ Notification Style ") || !strings.HasSuffix(lines[0], "╮") {
				t.Fatalf("expected Notification Style embedded in top rounded border, got %q", lines[0])
			}
			if !strings.Contains(plain, " · ") {
				t.Fatalf("expected framed dialog footer key hints:\n%s", plain)
			}
			activeLine := findLineContaining(plain, tc.wantTitle)
			if activeLine == "" || !strings.Contains(activeLine, "current") {
				t.Fatalf("expected current marker on %q row:\n%s", tc.wantTitle, plain)
			}
			if strings.Count(plain, "current") != 1 {
				t.Fatalf("expected exactly one current marker:\n%s", plain)
			}

			_ = d.Init()
			assertAction(t, d, tc.want)
			_, _ = d.Update(tea.PasteMsg{Content: "silent"})
			assertAction(t, d, NotificationsSilent)
			_, cmd := d.Update(tea.KeyPressMsg{Code: tea.KeyEscape})
			if msg, ok := cmd().(util.CloseDialogMsg); !ok || msg.Dialog != d {
				t.Fatal("cancel did not close this chooser")
			}

			short := NewNotificationStyle(tc.current, 30, 8, config.GetDefaultConfig().KeyMapConfig.Dialog.CommandPalette)
			shortPlain := ansi.Strip(short.View())
			w, h := short.Dimensions()
			if w > 30 || h > dialogshell.MaxOverlayHeight(8) {
				t.Fatalf("chooser exceeds small terminal: %dx%d\n%s", w, h, shortPlain)
			}
			if !strings.Contains(shortPlain, tc.wantTitle) {
				t.Fatalf("expected active option %q visible on short terminal:\n%s", tc.wantTitle, shortPlain)
			}
		})
	}
}
