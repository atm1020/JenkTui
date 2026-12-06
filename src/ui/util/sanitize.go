package util

import (
	"strings"
	"unicode"

	"github.com/charmbracelet/x/ansi"
)

// SanitizeDisplayText strips ANSI/VT escape sequences and remaining Unicode
// control characters (C0, DEL, C1) from untrusted text before terminal
// rendering. Printable strings take a zero-allocation fast path.
func SanitizeDisplayText(s string) string {
	if !hasControlRune(s) {
		return s
	}
	stripped := ansi.Strip(s)
	var b strings.Builder
	b.Grow(len(stripped))
	for _, r := range stripped {
		if unicode.IsControl(r) {
			continue
		}
		b.WriteRune(r)
	}
	return b.String()
}

func hasControlRune(s string) bool {
	for i := 0; i < len(s); i++ {
		c := s[i]
		if c < 0x20 || c == 0x7f {
			return true
		}
		if c >= 0x80 {
			for _, r := range s[i:] {
				if unicode.IsControl(r) {
					return true
				}
			}
			return false
		}
	}
	return false
}
