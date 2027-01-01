package main

import (
	"bytes"
	"encoding/json"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"unicode"
	"unicode/utf8"
)

var (
	// AllowlistedLogFiles defines the only log basenames exported into a failure bundle.
	AllowlistedLogFiles = map[string]bool{
		"jenktui.log": true,
		"jenkins.log": true,
	}

	// AllowlistedDBTables defines the only SQLite tables queried for read-only
	// observations inside a failure bundle. Whole databases are never copied in.
	AllowlistedDBTables = []string{
		"runs",
		"favorites",
		"trigger_intents",
		"completion_outbox",
	}

	// sgrSeqRe matches standard ANSI SGR color/style sequences (\x1b[...m).
	sgrSeqRe = regexp.MustCompile(`\x1b\[[0-9;:]*m`)
	// oscSeqRe matches OSC escape sequences (BEL or ST terminated), e.g. OSC 52 clipboard or OSC 8 hyperlinks.
	oscSeqRe = regexp.MustCompile(`\x1b\][^\x07\x1b]*(?:\x07|\x1b\\)`)
	// dcsApcPmRe matches DCS, APC, PM, SOS escape sequences.
	dcsApcPmRe = regexp.MustCompile(`\x1b[P_^X][^\x1b]*\x1b\\`)
	// otherCSIRe matches non-SGR CSI sequences.
	otherCSIRe = regexp.MustCompile(`\x1b\[[0-9;?]*[ -/]*[@-ln-~]`)

	// Credential & secret text patterns.
	authHeaderRe = regexp.MustCompile(`(?i)\b(authorization|proxy-authorization)\s*[:=]\s*(?:basic|bearer|digest|token)\s+[^\s"',;]+`)
	cookieRe     = regexp.MustCompile(`(?i)\b(cookie|set-cookie|jsessionid)\s*[:=]\s*[^\r\n;]+`)
	jsonSecretRe = regexp.MustCompile(`(?i)("(?:api_token|apitoken|token|password|passwd|secret|client_secret|private_key|access_key|authorization|cookie|csrf|crumb)"\s*:\s*)"(?:\\.|[^"\\])*"`)
	urlUserRe    = regexp.MustCompile(`(?i)\b([a-z][a-z0-9+.-]*://)[^/?#\s"']+@`)
	kvSecretRe   = regexp.MustCompile(`(?i)\b(api[_-]?token|password|passwd|secret|access[_-]?token|auth[_-]?token|bearer|private[_-]?key|jenkins[_-]?token)\s*([=:])\s*([^\s"',;&]+)`)

	// Sensitive JSON key substrings (lowercase).
	sensitiveKeyFragments = []string{
		"api_token",
		"apitoken",
		"password",
		"passwd",
		"secret",
		"authorization",
		"cookie",
		"credential",
		"api_key",
		"apikey",
		"private_key",
		"token",
	}

	unsafeFileCharsRe = regexp.MustCompile(`[^A-Za-z0-9._-]+`)
)

// Sanitizer redacts secrets, credentials, raw user homes, and unsafe terminal
// sequences while bounding artifact and string sizes before export.
type Sanitizer struct {
	Secrets  []string
	HomeDir  string
	RealHome string
	StateDir string
	RepoRoot string
	Limits   BundleSizeLimits
}

// NewSanitizer returns a Sanitizer with default size bounds when limits are unset.
func NewSanitizer(s Sanitizer) *Sanitizer {
	if s.Limits.MaxArtifactBytes <= 0 {
		s.Limits = DefaultBundleSizeLimits()
	}
	// Deduplicate and drop empty secrets; sort longest-first so shorter
	// substrings do not leave trailing fragments behind.
	var cleaned []string
	for _, sec := range s.Secrets {
		if sec != "" && !slices.Contains(cleaned, sec) {
			cleaned = append(cleaned, sec)
		}
	}
	slices.SortFunc(cleaned, func(a, b string) int {
		return len(b) - len(a)
	})
	s.Secrets = cleaned
	return &s
}

// IsAllowlistedLog reports whether a log filename may be exported.
func IsAllowlistedLog(name string) bool {
	base := strings.ToLower(filepath.Base(name))
	return AllowlistedLogFiles[base]
}

// IsAllowlistedTable reports whether a SQLite table name may be queried.
func IsAllowlistedTable(name string) bool {
	return slices.Contains(AllowlistedDBTables, strings.ToLower(strings.TrimSpace(name)))
}

// SanitizeFilename produces a safe, bounded, single-component filename.
// Traversal attempts, separators, null bytes, and reserved credential filenames
// are replaced with safe slugs.
func (s *Sanitizer) SanitizeFilename(raw string) string {
	base := strings.ReplaceAll(raw, "\\", "/")
	base = filepath.Base(base)
	base = strings.ReplaceAll(base, "\x00", "")
	base = unsafeFileCharsRe.ReplaceAllString(base, "_")
	base = strings.Trim(base, "._-")
	if base == "" || base == "." || base == ".." {
		return "artifact"
	}
	if strings.EqualFold(base, "server.json") || strings.EqualFold(base, "runs.db") {
		return "omitted-sensitive"
	}
	if len(base) > 64 {
		base = base[:64]
	}
	return base
}

// SanitizeText redacts known secrets, credential patterns, raw paths, and
// non-printable control characters (preserving \n, \r, \t).
func (s *Sanitizer) SanitizeText(raw string) (string, bool) {
	redacted := false
	out := raw

	for _, sec := range s.Secrets {
		if sec != "" && strings.Contains(out, sec) {
			out = strings.ReplaceAll(out, sec, "[REDACTED]")
			redacted = true
		}
	}

	out, r := replaceAllMark(out, authHeaderRe, "$1: [REDACTED]")
	redacted = redacted || r
	out, r = replaceAllMark(out, cookieRe, "$1=[REDACTED]")
	redacted = redacted || r
	out, r = replaceAllMark(out, jsonSecretRe, `$1"[REDACTED]"`)
	redacted = redacted || r
	out, r = replaceAllMark(out, kvSecretRe, "$1$2[REDACTED]")
	redacted = redacted || r
	out, r = replaceAllMark(out, urlUserRe, "$1[REDACTED]@")
	redacted = redacted || r

	for _, pair := range []struct{ path, placeholder string }{
		{s.HomeDir, "<HOME>"},
		{s.RealHome, "<USER_HOME>"},
		{s.StateDir, "<STATE>"},
		{s.RepoRoot, "<REPO>"},
	} {
		if pair.path != "" && strings.Contains(out, pair.path) {
			out = strings.ReplaceAll(out, pair.path, pair.placeholder)
			redacted = true
		}
	}

	out = stripControlRunes(out)
	return out, redacted
}

// SanitizeANSI preserves safe SGR color sequences while stripping OSC/DCS/APC
// and non-SGR CSI control sequences, and redacting secrets even when split
// across SGR escape boundaries.
func (s *Sanitizer) SanitizeANSI(raw string) (string, bool) {
	redacted := false
	out := raw

	for _, re := range []*regexp.Regexp{oscSeqRe, dcsApcPmRe, otherCSIRe} {
		if re.MatchString(out) {
			out = re.ReplaceAllString(out, "")
			redacted = true
		}
	}

	// If a known secret was split across SGR codes (e.g. "\x1b[31mabc\x1b[0mdef"),
	// check the stripped plain text; if found, strip SGR codes on the entire
	// payload so we can redact cleanly without leaking fragments.
	plain := sgrSeqRe.ReplaceAllString(out, "")
	for _, sec := range s.Secrets {
		if sec != "" && strings.Contains(plain, sec) && !strings.Contains(out, sec) {
			out = plain
			redacted = true
			break
		}
	}

	clean, r := s.SanitizeText(out)
	return clean, redacted || r
}

// SanitizeTypedInput redacts typed input that contains known secrets or looks
// like a credential, and otherwise strips control characters and bounds length.
func (s *Sanitizer) SanitizeTypedInput(raw string, markedSensitive bool) (string, bool) {
	if markedSensitive {
		return "[REDACTED_INPUT]", true
	}
	clean, redacted := s.SanitizeText(raw)
	if len(clean) > s.Limits.MaxStringBytes {
		b, _ := s.BoundBytes([]byte(clean), s.Limits.MaxStringBytes)
		clean = string(b)
	}
	return clean, redacted
}

// SanitizeKeySequence sanitizes a space-separated SendKeys sequence, also
// detecting known secrets that were typed as separate single-character keys
// (e.g. "s e c r e t").
func (s *Sanitizer) SanitizeKeySequence(raw string, markedSensitive bool) (string, bool) {
	if markedSensitive {
		return "[REDACTED_INPUT]", true
	}
	if len(s.Secrets) > 0 && strings.Contains(raw, " ") {
		collapsed := strings.ReplaceAll(raw, " ", "")
		for _, sec := range s.Secrets {
			if sec != "" && strings.Contains(collapsed, sec) {
				return "[REDACTED]", true
			}
		}
	}
	return s.SanitizeTypedInput(raw, false)
}

// SanitizeJSONValue recursively sanitizes maps, slices, and strings, redacting
// values under sensitive key names.
func (s *Sanitizer) SanitizeJSONValue(v any) (any, bool) {
	redacted := false
	switch val := v.(type) {
	case map[string]any:
		out := make(map[string]any, len(val))
		for k, item := range val {
			if isSensitiveKey(k) {
				out[k] = "[REDACTED]"
				redacted = true
				continue
			}
			cleanKey, rk := s.SanitizeText(k)
			cleanItem, rv := s.SanitizeJSONValue(item)
			out[cleanKey] = cleanItem
			redacted = redacted || rk || rv
		}
		return out, redacted
	case []any:
		out := make([]any, len(val))
		for i, item := range val {
			cleanItem, r := s.SanitizeJSONValue(item)
			out[i] = cleanItem
			redacted = redacted || r
		}
		return out, redacted
	case string:
		return s.SanitizeText(val)
	case json.Number, bool, float64, int, int64, uint64, nil:
		return val, false
	default:
		b, err := json.Marshal(val)
		if err != nil {
			return "", false
		}
		return s.SanitizeText(string(b))
	}
}

// IsUnsafe performs a final safety check on sanitized output. If it returns
// true, the artifact MUST be omitted from the exported bundle.
func (s *Sanitizer) IsUnsafe(data []byte) bool {
	if bytes.Contains(data, []byte(`"api_token"`)) && !bytes.Contains(data, []byte(`"api_token": "[REDACTED]"`)) && !bytes.Contains(data, []byte(`"api_token":"[REDACTED]"`)) {
		return true
	}
	for _, sec := range s.Secrets {
		if sec != "" && bytes.Contains(data, []byte(sec)) {
			return true
		}
	}
	plain := sgrSeqRe.ReplaceAll(data, nil)
	for _, sec := range s.Secrets {
		if sec != "" && bytes.Contains(plain, []byte(sec)) {
			return true
		}
	}
	return false
}

// BoundBytes truncates data on a valid UTF-8 rune boundary if it exceeds maxBytes.
func (s *Sanitizer) BoundBytes(data []byte, maxBytes int) ([]byte, bool) {
	if maxBytes <= 0 || len(data) <= maxBytes {
		return data, false
	}
	const marker = "\n...[TRUNCATED]\n"
	if maxBytes <= len(marker) {
		return data[:maxBytes], true
	}
	limit := maxBytes - len(marker)
	for limit > 0 && !utf8.RuneStart(data[limit]) {
		limit--
	}
	out := make([]byte, 0, limit+len(marker))
	out = append(out, data[:limit]...)
	out = append(out, marker...)
	return out, true
}

func replaceAllMark(s string, re *regexp.Regexp, repl string) (string, bool) {
	if !re.MatchString(s) {
		return s, false
	}
	return re.ReplaceAllString(s, repl), true
}

func isSensitiveKey(key string) bool {
	lower := strings.ToLower(strings.TrimSpace(key))
	return slices.ContainsFunc(sensitiveKeyFragments, func(frag string) bool {
		return strings.Contains(lower, frag)
	})
}

func stripControlRunes(s string) string {
	var b strings.Builder
	b.Grow(len(s))
	for i := 0; i < len(s); {
		if s[i] == '\x1b' {
			// Keep already-validated ANSI escape byte when present.
			b.WriteByte(s[i])
			i++
			continue
		}
		r, size := utf8.DecodeRuneInString(s[i:])
		if r == utf8.RuneError && size == 1 {
			i++
			continue
		}
		if unicode.IsControl(r) && r != '\n' && r != '\r' && r != '\t' {
			i += size
			continue
		}
		b.WriteRune(r)
		i += size
	}
	return b.String()
}
