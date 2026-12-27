package main

import (
	"os"
	"strings"
	"testing"

	"github.com/atm1020/jenktui/dev/driver"
)

func TestCountBackgroundLinesAboveFooter(t *testing.T) {
	t.Parallel()

	cases := []struct {
		name string
		raw  string
		want int
	}{
		{
			name: "empty screen",
			raw:  "",
			want: 0,
		},
		{
			name: "only footer with background",
			raw:  "\x1b[48;2;20;20;20madmin · Local │ home  ? help\x1b[0m\n",
			want: 0,
		},
		{
			name: "clean home above themed footer",
			raw:  "Server    http://127.0.0.1:8080\nJenkins   2.541.2\n\x1b[48;2;20;20;20madmin │ home  ? help\x1b[0m\n",
			want: 0,
		},
		{
			name: "dialog with single selected row",
			raw:  "╭─ Select Theme ─╮\n│ \x1b[48;2;50;60;70m▸ ● GitHub Dark\x1b[0m │\n│ ○ Gruvbox │\n\x1b[48;2;20;20;20madmin │ home  ? help\x1b[0m\n",
			want: 1,
		},
		{
			name: "combined SGR parameter with background leak",
			raw:  "Server \x1b[1;48;5;236mhttp://127.0.0.1:8080\x1b[0m\n\x1b[48;2;20;20;20mfooter\x1b[0m\n",
			want: 1,
		},
		{
			name: "truecolor foreground RGB containing 48 is not a background",
			raw:  "\x1b[38;2;10;48;200mgreen=48\x1b[0m \x1b[38;2;48;10;20mred=48\x1b[0m \x1b[38;2;10;20;48mblue=48\x1b[0m\n\x1b[48;2;20;20;20mfooter\x1b[0m\n",
			want: 0,
		},
		{
			name: "256-color foreground index 48 is not a background",
			raw:  "\x1b[38;5;48mcolor48\x1b[0m\n\x1b[48;2;20;20;20mfooter\x1b[0m\n",
			want: 0,
		},
		{
			name: "truecolor foreground RGB 48 followed by real SGR 48 background",
			raw:  "\x1b[38;2;10;48;200;48;2;50;60;70mselected\x1b[0m\n\x1b[48;2;20;20;20mfooter\x1b[0m\n",
			want: 1,
		},
		{
			name: "underline color with 48 component is not a background",
			raw:  "\x1b[58;2;10;48;200munderlined\x1b[0m\n\x1b[48;2;20;20;20mfooter\x1b[0m\n",
			want: 0,
		},
		{
			name: "colon-subparam truecolor foreground and background",
			raw:  "\x1b[38:2::10:48:200mfg-only\x1b[0m\n\x1b[48:2::50:60:70mbg-paint\x1b[0m\n\x1b[48;2;20;20;20mfooter\x1b[0m\n",
			want: 1,
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			if got := countBackgroundLinesAboveFooter(tc.raw); got != tc.want {
				t.Fatalf("countBackgroundLinesAboveFooter() = %d, want %d", got, tc.want)
			}
		})
	}
}

func TestMinSizeGuardBaselineOffline(t *testing.T) {
	t.Parallel()

	base, err := driver.LoadBaseline("baselines/guard/min-size-guard-79x24")
	if err != nil {
		t.Fatalf("LoadBaseline guard: %v", err)
	}
	m := base.Metadata
	if m.SchemaVersion != driver.SnapshotSchemaVersion ||
		m.Region != "full" ||
		m.Width != 75 || m.Height != 24 ||
		m.Theme == "" || m.Locale == "" || m.Terminal == "" || m.TmuxVersion == "" {
		t.Fatalf("unexpected metadata for min-size guard baseline: %+v", m)
	}
	want := "Terminal too small: need at least 80x24, have 79x24. Resize to continue."
	if got := strings.Join(strings.Fields(base.Frame.PlainText()), " "); !strings.Contains(got, want) {
		t.Fatalf("expected guard baseline to contain %q, got %q", want, got)
	}
	raw, err := os.ReadFile("baselines/guard/min-size-guard-79x24.ansi")
	if err != nil {
		t.Fatalf("ReadFile guard ansi: %v", err)
	}
	if got := countAllBackgroundLines(string(raw)); got != 0 {
		t.Fatalf("expected 0 SGR 48 background lines in guard baseline, got %d", got)
	}
}
