package main

import (
	"bytes"
	"strings"
	"testing"

	"github.com/charmbracelet/x/ansi"
)

func inspectPicker(selected int) string {
	const width = 24
	const title = "─ Favorites "
	var frame strings.Builder
	frame.WriteString("╭" + title + strings.Repeat("─", width-ansi.StringWidth(title)) + "╮\n")
	for i, item := range []string{"界alpha", "beta"} {
		style, pointer := "", "  "
		if i == selected {
			style, pointer = "\x1b[1;38;5;222;44m", "▸ "
		}
		line := pointer + item
		frame.WriteString("│" + style + line + strings.Repeat(" ", width-ansi.StringWidth(line)) + "\x1b[0m│\n")
	}
	frame.WriteString("╰" + strings.Repeat("─", width) + "╯\n")
	return frame.String()
}

func runInspect(t *testing.T, dir string, args ...string) (int, string, string) {
	t.Helper()
	t.Setenv("JT_COLS", "not-a-terminal-width") // offline dispatch must not load live config
	var out, stderr bytes.Buffer
	code := run(t.Context(), append([]string{"inspect", dir}, args...), &out, &stderr)
	return code, out.String(), stderr.String()
}

func TestInspectHelp(t *testing.T) {
	t.Setenv("JT_COLS", "not-a-terminal-width")
	for _, tc := range []struct {
		args []string
		want string
	}{
		{[]string{"--help"}, "inspect BUNDLE"},
		{[]string{"inspect", "--help"}, "does not replay actions"},
	} {
		var out, stderr bytes.Buffer
		if code := run(t.Context(), tc.args, &out, &stderr); code != 0 || !strings.Contains(out.String(), tc.want) {
			t.Errorf("help %v: exit %d: %s\n%s", tc.args, code, stderr.String(), out.String())
		}
	}
}

func TestInspectSavedPickerFrame(t *testing.T) {
	dir := inspectFixture(t, map[string]string{
		"screens/before.ansi": inspectPicker(0), "screens/failure.ansi": inspectPicker(1),
	}, func(m *inspectManifest) {
		m.Expected = "highlight 界alpha\x1b]8;;https://invalid.test\a"
		m.Actual = "highlight beta\r\nnext line"
	})
	code, out, stderr := runInspect(t, dir, "--frame", "before", "--dialog", "Favorites", "--cell", "1,4")
	if code != 0 {
		t.Fatalf("inspect exit %d: %s\n%s", code, stderr, out)
	}
	for _, want := range []string{
		`Recorded expected: "highlight 界alpha\x1b]8;`, `Recorded actual:   "highlight beta\r\nnext line"`,
		`Frame "screens/before.ansi": 26x4`, `Box title="Favorites"`, `row 1: "▸ 界alpha"`,
		`Highlight rows 1..1: bg=ansi(4)`, `row=1 col=4: text="" width=0 continuation=true lead-col=3 glyph="界" glyph-width=2 fg=idx(222) bg=ansi(4) emphasis=bold`,
	} {
		if !strings.Contains(out, want) {
			t.Errorf("missing %q in:\n%s", want, out)
		}
	}
	if strings.ContainsAny(out, "\x1b\a\r") {
		t.Errorf("raw control leaked: %q", out)
	}
	code, out, stderr = runInspect(t, dir, "--dialog", "Favorites")
	if code != 0 || !strings.Contains(out, `Highlight rows 2..2:`) || !strings.Contains(out, `text="▸ beta"`) {
		t.Fatalf("failure frame exit %d: %s\n%s", code, stderr, out)
	}
}

func TestInspectRejectsUnsafeFrames(t *testing.T) {
	for _, raw := range []string{
		"\x1b[99999999Cboom", "\x1b]8;;https://invalid.test\aClick", "\x1b[31", "\u009b31mX", "\xff",
		strings.Repeat("界", inspectMaxAxis/2+1), strings.Repeat("\n", inspectMaxAxis+1),
		strings.Repeat("┌", inspectMaxCorners+1), strings.Repeat(strings.Repeat("x", inspectMaxAxis)+"\n", 300),
	} {
		dir := inspectFixture(t, map[string]string{"screens/failure.ansi": raw}, nil)
		code, out, stderr := runInspect(t, dir)
		if code != 1 || out != "" || !strings.Contains(stderr, "screens/failure.ansi:") || strings.ContainsAny(stderr, "\x1b\a") {
			t.Errorf("unsafe frame (%d bytes): exit=%d, stdout=%q, stderr=%q", len(raw), code, out, stderr)
		}
	}
}

func TestInspectPlainAndMissingFrame(t *testing.T) {
	dir := inspectFixture(t, map[string]string{"screens/before.txt": "plain 界\n"}, nil)
	code, out, stderr := runInspect(t, dir, "--frame", "before", "--cell", "0,7")
	if code != 0 || !strings.Contains(out, "styles and highlights are unavailable") || !strings.Contains(out, `glyph="界"`) {
		t.Fatalf("plain frame exit %d: %s\n%s", code, stderr, out)
	}
	code, _, stderr = runInspect(t, dir)
	if code != 1 || !strings.Contains(stderr, "missing observation") {
		t.Fatalf("missing frame exit %d: %s", code, stderr)
	}
}
