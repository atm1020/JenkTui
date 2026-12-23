package util

import (
	"strings"
	"testing"

	"github.com/charmbracelet/x/ansi"
)

func TestSanitizeDisplayText(t *testing.T) {
	tests := []struct {
		name string
		in   string
		want string
	}{
		{name: "plain ascii", in: "linux-worker-1", want: "linux-worker-1"},
		{name: "printable utf8", in: "deploy · prod ✓", want: "deploy · prod ✓"},
		{name: "csi sgr sequence", in: "node-\x1b[31mred\x1b[0m", want: "node-red"},
		{name: "osc52 clipboard injection", in: "safe\x1b]52;c;ZWFzdGVy\x07text", want: "safetext"},
		{name: "c0 and del controls", in: "a\x00b\x07c\x7fd\ne\rf", want: "abcdef"},
		{name: "c1 control rune", in: "foo\u009b31mbar", want: "foo31mbar"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if got := SanitizeDisplayText(tt.in); got != tt.want {
				t.Fatalf("SanitizeDisplayText(%q) = %q, want %q", tt.in, got, tt.want)
			}
		})
	}
}

func TestSanitizeSingleLine(t *testing.T) {
	tests := []struct {
		name string
		in   string
		want string
	}{
		{name: "printable ascii fast path", in: "build-agent-01", want: "build-agent-01"},
		{name: "printable utf8 fast path", in: "deploy · prod ✓", want: "deploy · prod ✓"},
		{name: "crlf flattened to space", in: "line1\r\nline2", want: "line1 line2"},
		{name: "lf and cr flattened to spaces", in: "a\nb\rc\r\nd", want: "a b c d"},
		{name: "ansi and controls combined with newlines", in: "\x1b[31merr\x1b[0m:\r\n\x07step\x7f\n\u009b32mok\r\x00done", want: "err: step 32mok done"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if got := SanitizeSingleLine(tt.in); got != tt.want {
				t.Fatalf("SanitizeSingleLine(%q) = %q, want %q", tt.in, got, tt.want)
			}
		})
	}
}

func TestTruncateMiddle(t *testing.T) {
	t.Run("non-positive maxWidth returns empty", func(t *testing.T) {
		for _, w := range []int{0, -1, -20} {
			if got := TruncateMiddle("hello-world", w); got != "" {
				t.Fatalf("TruncateMiddle(..., %d) = %q, want \"\"", w, got)
			}
		}
	})

	t.Run("string within maxWidth returned unchanged", func(t *testing.T) {
		for _, tc := range []struct {
			in       string
			maxWidth int
		}{
			{in: "", maxWidth: 5},
			{in: "a", maxWidth: 1},
			{in: "exact", maxWidth: 5},
			{in: "short", maxWidth: 10},
		} {
			if got := TruncateMiddle(tc.in, tc.maxWidth); got != tc.in {
				t.Fatalf("TruncateMiddle(%q, %d) = %q, want %q", tc.in, tc.maxWidth, got, tc.in)
			}
		}
	})

	t.Run("maxWidth one returns ellipsis when truncated", func(t *testing.T) {
		if got := TruncateMiddle("overflow", 1); got != "…" {
			t.Fatalf("TruncateMiddle(\"overflow\", 1) = %q, want \"…\"", got)
		}
	})

	t.Run("even and odd splits preserve head and tail", func(t *testing.T) {
		pod := "k8s-worker-pool-prod-useast1-7d9f8c6b5-xz9q2"
		// Even maxWidth=12 -> rem=11 -> headW=6, tailW=5.
		even := TruncateMiddle(pod, 12)
		if even != "k8s-wo…xz9q2" {
			t.Fatalf("even split TruncateMiddle = %q, want %q", even, "k8s-wo…xz9q2")
		}
		if w := ansi.StringWidth(even); w != 12 {
			t.Fatalf("even split width = %d, want 12", w)
		}

		// Odd maxWidth=11 -> rem=10 -> headW=5, tailW=5.
		odd := TruncateMiddle(pod, 11)
		if odd != "k8s-w…xz9q2" {
			t.Fatalf("odd split TruncateMiddle = %q, want %q", odd, "k8s-w…xz9q2")
		}
		if w := ansi.StringWidth(odd); w != 11 {
			t.Fatalf("odd split width = %d, want 11", w)
		}
	})

	t.Run("ansi styled string preserves ends within maxWidth", func(t *testing.T) {
		styled := "\x1b[36mjenkins-agent-\x1b[0m\x1b[33m7d9f8c6b5-xz9q2\x1b[0m"
		got := TruncateMiddle(styled, 13)
		if w := ansi.StringWidth(got); w != 13 {
			t.Fatalf("styled TruncateMiddle width = %d, want 13 (%q)", w, got)
		}
		if plain := ansi.Strip(got); plain != "jenkin…-xz9q2" {
			t.Fatalf("styled TruncateMiddle plain = %q, want %q", plain, "jenkin…-xz9q2")
		}
	})

	t.Run("wide characters never exceed maxWidth", func(t *testing.T) {
		wide := "あいうえおかきくけこ" // 10 wide runes = 20 cells
		for _, maxW := range []int{6, 7, 9} {
			got := TruncateMiddle(wide, maxW)
			if w := ansi.StringWidth(got); w > maxW {
				t.Fatalf("wide TruncateMiddle(%d) width = %d, want <= %d (%q)", maxW, w, maxW, got)
			}
			if !strings.Contains(got, "…") || !strings.HasPrefix(got, "あ") || !strings.HasSuffix(got, "こ") {
				t.Fatalf("wide TruncateMiddle(%d) = %q, expected head + … + tail", maxW, got)
			}
		}
	})
}
