package util

import "testing"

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
