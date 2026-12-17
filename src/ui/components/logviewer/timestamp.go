package logviewer

import (
	"strings"

	"github.com/atm1020/jenktui/src/context"
)

// TimestampMode controls how leading log timestamps are displayed in the viewer.
type TimestampMode uint8

const (
	// TimestampCompact shortens leading timestamps to dimmed HH:MM:SS and
	// collapses duplicate adjacent timestamps into one.
	TimestampCompact TimestampMode = iota
	// TimestampHide strips leading timestamps for maximum horizontal space.
	TimestampHide
	// TimestampFull renders the original unmodified log line.
	TimestampFull
)

// ParseTimestampMode parses a config string into a TimestampMode, defaulting to
// TimestampCompact for empty or unrecognized values.
func ParseTimestampMode(s string) TimestampMode {
	switch strings.ToLower(strings.TrimSpace(s)) {
	case context.LogTimestampHide:
		return TimestampHide
	case context.LogTimestampFull:
		return TimestampFull
	default:
		return TimestampCompact
	}
}

// String returns the canonical config/display name of the mode.
func (m TimestampMode) String() string {
	switch m {
	case TimestampHide:
		return context.LogTimestampHide
	case TimestampFull:
		return context.LogTimestampFull
	default:
		return context.LogTimestampCompact
	}
}

// Next cycles compact -> hide -> full -> compact.
func (m TimestampMode) Next() TimestampMode {
	switch m {
	case TimestampCompact:
		return TimestampHide
	case TimestampHide:
		return TimestampFull
	default:
		return TimestampCompact
	}
}

// StyleLogLine applies timestamp display formatting and DefaultLogStyle to a
// single raw log line.
func StyleLogLine(line string, mode TimestampMode) string {
	return styleLogLineWith(line, mode, captureLogLineStyles())
}

func styleLogLineWith(line string, mode TimestampMode, s logLineStyles) string {
	if line == "" {
		return ""
	}
	if mode == TimestampFull {
		return defaultLogStyleWith(line, s)
	}

	compactTS, body, ok := SplitLeadingTimestamps(line)
	if !ok {
		return defaultLogStyleWith(line, s)
	}
	if mode == TimestampHide {
		if body == "" {
			return ""
		}
		return defaultLogStyleWith(body, s)
	}

	renderedTS := s.logPipeline.Render(compactTS)
	if body == "" {
		return renderedTS
	}
	return renderedTS + " " + defaultLogStyleWith(body, s)
}

// StripLeadingTimestamps removes up to two leading timestamps (and separating
// spaces) from line, returning the remainder. Used by plain-text log indexers
// so `[2026-12-05T09:24:31.680Z] [Pipeline] { (Stage)` still matches markers.
func StripLeadingTimestamps(line string) string {
	_, body, ok := SplitLeadingTimestamps(line)
	if !ok {
		return line
	}
	return body
}

// SplitLeadingTimestamps parses up to two consecutive leading timestamps from
// line. When at least one is found, it returns the first timestamp's compact
// HH:MM:SS form, the remaining line body after separating whitespace, and true.
func SplitLeadingTimestamps(line string) (compactTS, body string, ok bool) {
	pos := 0
	for count := 0; count < 2; count++ {
		hhmmss, end, matched := parseSingleTimestamp(line[pos:])
		if !matched {
			break
		}
		if count == 0 {
			compactTS = hhmmss
		}
		pos += end
		for pos < len(line) && (line[pos] == ' ' || line[pos] == '\t') {
			pos++
		}
		ok = true
	}
	if !ok {
		return "", line, false
	}
	return compactTS, line[pos:], true
}

func parseSingleTimestamp(s string) (hhmmss string, end int, ok bool) {
	if len(s) < 8 {
		return "", 0, false
	}

	bracketed := s[0] == '['
	start := 0
	if bracketed {
		start = 1
	}

	rest := s[start:]
	var consumed int
	if ts, n, matched := parseDateTime(rest); matched {
		hhmmss, consumed = ts, n
	} else if ts, n, matched := parseSyslogTime(rest); matched {
		hhmmss, consumed = ts, n
	} else if ts, n, matched := parseClockOrElapsed(rest); matched {
		hhmmss, consumed = ts, n
	} else {
		return "", 0, false
	}

	end = start + consumed
	if bracketed {
		if end >= len(s) || s[end] != ']' {
			return "", 0, false
		}
		end++
	}

	if end < len(s) && s[end] != ' ' && s[end] != '\t' {
		return "", 0, false
	}
	return hhmmss, end, true
}

// parseDateTime matches YYYY-MM-DD or YYYY/MM/DD followed by T/' ' and HH:MM:SS
// with optional fractional seconds and timezone.
func parseDateTime(s string) (hhmmss string, end int, ok bool) {
	if len(s) < 19 {
		return "", 0, false
	}
	sep := s[4]
	if (sep != '-' && sep != '/') || s[7] != sep {
		return "", 0, false
	}
	if !is4Digits(s[0:4]) || !isValidRange2(s[5:7], 1, 12) || !isValidRange2(s[8:10], 1, 31) {
		return "", 0, false
	}
	if s[10] != 'T' && s[10] != 't' && s[10] != ' ' {
		return "", 0, false
	}
	if !isValidHMS(s[11:19], 23) {
		return "", 0, false
	}
	hhmmss = s[11:19]
	pos := 19
	pos += consumeFraction(s[pos:])
	pos += consumeTimezone(s[pos:])
	return hhmmss, pos, true
}

// parseSyslogTime matches RFC 3164 "Mon DD HH:MM:SS" or "Mon  D HH:MM:SS".
func parseSyslogTime(s string) (hhmmss string, end int, ok bool) {
	if len(s) < 15 {
		return "", 0, false
	}
	if !isShortMonth(s[0:3]) || s[3] != ' ' {
		return "", 0, false
	}
	pos := 4
	if s[pos] == ' ' {
		pos++
	}
	dayStart := pos
	for pos < len(s) && pos-dayStart < 2 && isDigit(s[pos]) {
		pos++
	}
	if pos == dayStart || pos >= len(s) || s[pos] != ' ' {
		return "", 0, false
	}
	day := parseInt(s[dayStart:pos])
	if day < 1 || day > 31 {
		return "", 0, false
	}
	pos++
	if pos+8 > len(s) || !isValidHMS(s[pos:pos+8], 23) {
		return "", 0, false
	}
	return s[pos : pos+8], pos + 8, true
}

// parseClockOrElapsed matches optional '+' + HH:MM:SS + optional fraction +
// optional AM/PM.
func parseClockOrElapsed(s string) (hhmmss string, end int, ok bool) {
	pos := 0
	if len(s) > 0 && s[0] == '+' {
		pos = 1
	}
	if pos+8 > len(s) || !isValidHMS(s[pos:pos+8], 99) {
		return "", 0, false
	}
	hhmmss = s[pos : pos+8]
	pos += 8
	pos += consumeFraction(s[pos:])

	// Optional " AM" / " PM"
	if pos+3 <= len(s) && s[pos] == ' ' && (s[pos+1] == 'A' || s[pos+1] == 'P' || s[pos+1] == 'a' || s[pos+1] == 'p') && (s[pos+2] == 'M' || s[pos+2] == 'm') {
		next := pos + 3
		if next == len(s) || s[next] == ' ' || s[next] == '\t' || s[next] == ']' {
			pos = next
		}
	}
	return hhmmss, pos, true
}

func consumeFraction(s string) int {
	if len(s) < 2 || (s[0] != '.' && s[0] != ',') || !isDigit(s[1]) {
		return 0
	}
	pos := 1
	for pos < len(s) && pos <= 10 && isDigit(s[pos]) {
		pos++
	}
	return pos
}

func consumeTimezone(s string) int {
	if len(s) == 0 {
		return 0
	}
	if s[0] == 'Z' || s[0] == 'z' {
		return 1
	}
	if s[0] == '+' || s[0] == '-' {
		if len(s) >= 6 && isValidRange2(s[1:3], 0, 23) && s[3] == ':' && isValidRange2(s[4:6], 0, 59) {
			return 6
		}
		if len(s) >= 5 && isValidRange2(s[1:3], 0, 23) && isValidRange2(s[3:5], 0, 59) {
			return 5
		}
	}
	// Optional space + short TZ abbrev (UTC, GMT, CET, CEST, PST, EST, etc.).
	if len(s) >= 4 && s[0] == ' ' {
		end := 1
		for end < len(s) && end <= 5 && s[end] >= 'A' && s[end] <= 'Z' {
			end++
		}
		tz := s[1:end]
		if (len(tz) == 3 || len(tz) == 4) && isCommonTZ(tz) {
			if end == len(s) || s[end] == ' ' || s[end] == '\t' || s[end] == ']' {
				return end
			}
		}
	}
	return 0
}

func isCommonTZ(tz string) bool {
	switch tz {
	case "UTC", "GMT", "EST", "EDT", "CST", "CDT", "MST", "MDT", "PST", "PDT", "CET", "CEST", "BST", "IST", "JST", "AEST", "AEDT":
		return true
	default:
		return false
	}
}

func isShortMonth(m string) bool {
	switch m {
	case "Jan", "Feb", "Mar", "Apr", "May", "Jun", "Jul", "Aug", "Sep", "Oct", "Nov", "Dec":
		return true
	default:
		return false
	}
}

func isValidHMS(s string, maxHour int) bool {
	return len(s) == 8 && s[2] == ':' && s[5] == ':' &&
		isValidRange2(s[0:2], 0, maxHour) &&
		isValidRange2(s[3:5], 0, 59) &&
		isValidRange2(s[6:8], 0, 59)
}

func isDigit(b byte) bool { return b >= '0' && b <= '9' }

func is4Digits(s string) bool {
	return len(s) == 4 && isDigit(s[0]) && isDigit(s[1]) && isDigit(s[2]) && isDigit(s[3])
}

func isValidRange2(s string, lo, hi int) bool {
	if len(s) != 2 || !isDigit(s[0]) || !isDigit(s[1]) {
		return false
	}
	v := int(s[0]-'0')*10 + int(s[1]-'0')
	return v >= lo && v <= hi
}

func parseInt(s string) int {
	v := 0
	for i := 0; i < len(s); i++ {
		v = v*10 + int(s[i]-'0')
	}
	return v
}
