package main

import (
	"bytes"
	"strings"
	"testing"
)

func TestSanitizerSentinelFiltering(t *testing.T) {
	t.Parallel()

	const (
		tokSentinel  = "SENTINEL_TOKEN_9f8e7d6c5b4a"
		passSentinel = "SENTINEL_PASS_1a2b3c4d"
		homeSentinel = "/home/sentinel-user"
		isoHome      = "/tmp/iso-run-home"
		isoState     = "/tmp/iso-run-state"
		repoRoot     = "/work/jenktui"
	)

	san := NewSanitizer(Sanitizer{
		Secrets:  []string{tokSentinel, passSentinel},
		HomeDir:  isoHome,
		RealHome: homeSentinel,
		StateDir: isoState,
		RepoRoot: repoRoot,
	})

	t.Run("text redacts tokens, headers, cookies, json secrets, and paths", func(t *testing.T) {
		t.Parallel()
		raw := strings.Join([]string{
			"token=" + tokSentinel,
			"Authorization: Basic dXNlcjpzZWNyZXQ=",
			"Authorization: Bearer eyJhbGciOiJIUzI1NiJ9.payload.sig",
			"Cookie: JSESSIONID=ABC123XYZ",
			`{"api_token":"` + tokSentinel + `","password":"` + passSentinel + `","ok":"yes"}`,
			"home=" + homeSentinel + "/.config iso=" + isoHome + " state=" + isoState + " repo=" + repoRoot,
		}, "\n")

		clean, redacted := san.SanitizeText(raw)
		if !redacted {
			t.Fatal("expected redacted=true")
		}
		for _, forbidden := range []string{tokSentinel, passSentinel, "dXNlcjpzZWNyZXQ=", "eyJhbGciOiJIUzI1NiJ9", "ABC123XYZ", homeSentinel, isoHome, isoState, repoRoot} {
			if strings.Contains(clean, forbidden) {
				t.Errorf("sanitized text leaked %q:\n%s", forbidden, clean)
			}
		}
		if !strings.Contains(clean, "<USER_HOME>") || !strings.Contains(clean, "<HOME>") || !strings.Contains(clean, "<STATE>") || !strings.Contains(clean, "<REPO>") {
			t.Errorf("expected path placeholders in output:\n%s", clean)
		}
	})

	t.Run("ansi preserves SGR colors, strips OSC52/OSC8, and catches split secrets", func(t *testing.T) {
		t.Parallel()
		split := tokSentinel[:10] + "\x1b[31m" + tokSentinel[10:] + "\x1b[0m"
		raw := "\x1b[32mOK\x1b[0m \x1b]52;c;c2VjcmV0\x07 \x1b]8;;https://example.com\x1b\\link\x1b]8;;\x1b\\ " + split

		clean, redacted := san.SanitizeANSI(raw)
		if !redacted {
			t.Fatal("expected redacted=true")
		}
		if strings.Contains(clean, tokSentinel) || strings.Contains(clean, tokSentinel[:10]) || strings.Contains(clean, tokSentinel[10:]) {
			t.Fatalf("split secret leaked in ANSI output: %q", clean)
		}
		if strings.Contains(clean, "]52;") || strings.Contains(clean, "]8;;") {
			t.Fatalf("dangerous OSC sequence survived: %q", clean)
		}

		// When no secret is split across SGR, SGR color codes remain intact.
		colored, _ := san.SanitizeANSI("\x1b[32mhello\x1b[0m")
		if !strings.Contains(colored, "\x1b[32m") {
			t.Fatalf("expected safe SGR sequence preserved, got %q", colored)
		}
	})

	t.Run("typed input redacts marked sensitive and credential content", func(t *testing.T) {
		t.Parallel()
		clean, redacted := san.SanitizeTypedInput("anything", true)
		if !redacted || clean != "[REDACTED_INPUT]" {
			t.Fatalf("got (%q, %v), want ([REDACTED_INPUT], true)", clean, redacted)
		}
		clean, redacted = san.SanitizeTypedInput("prefix "+tokSentinel, false)
		if !redacted || strings.Contains(clean, tokSentinel) {
			t.Fatalf("typed input leaked secret: (%q, %v)", clean, redacted)
		}
	})

	t.Run("structured json redacts nested sensitive keys", func(t *testing.T) {
		t.Parallel()
		in := map[string]any{
			"name":     "safe",
			"apiToken": "should-be-hidden",
			"nested": map[string]any{
				"password":      "pw-123",
				"authorization": "Bearer xyz",
				"detail":        "saw " + tokSentinel,
			},
			"items": []any{
				map[string]any{"secret": "s1", "ok": true},
			},
		}
		out, redacted := san.SanitizeJSONValue(in)
		if !redacted {
			t.Fatal("expected redacted=true")
		}
		m := out.(map[string]any)
		if m["apiToken"] != "[REDACTED]" {
			t.Errorf("apiToken=%v", m["apiToken"])
		}
		nested := m["nested"].(map[string]any)
		if nested["password"] != "[REDACTED]" || nested["authorization"] != "[REDACTED]" {
			t.Errorf("nested secrets not redacted: %+v", nested)
		}
		if strings.Contains(nested["detail"].(string), tokSentinel) {
			t.Errorf("nested detail leaked sentinel: %v", nested["detail"])
		}
	})

	t.Run("filenames strip traversal, reserved names, and unsafe chars", func(t *testing.T) {
		t.Parallel()
		cases := map[string]string{
			"../../etc/passwd": "passwd",
			"server.json":      "omitted-sensitive",
			"runs.db":          "omitted-sensitive",
			`dir\evil:name*`:   "evil_name",
			"":                 "artifact",
		}
		for in, want := range cases {
			if got := san.SanitizeFilename(in); got != want {
				t.Errorf("SanitizeFilename(%q)=%q, want %q", in, got, want)
			}
		}
	})

	t.Run("size bounds truncate safely on UTF-8 boundary", func(t *testing.T) {
		t.Parallel()
		data := bytes.Repeat([]byte("héllo"), 100)
		bounded, trunc := san.BoundBytes(data, 64)
		if !trunc {
			t.Fatal("expected truncated=true")
		}
		if len(bounded) > 64 {
			t.Fatalf("bounded len=%d > 64", len(bounded))
		}
		if !strings.Contains(string(bounded), "[TRUNCATED]") {
			t.Fatalf("missing truncation marker: %q", string(bounded))
		}
	})

	t.Run("unsafe detection catches surviving sentinel and unredacted api_token", func(t *testing.T) {
		t.Parallel()
		if !san.IsUnsafe([]byte("oops " + tokSentinel)) {
			t.Error("expected IsUnsafe=true for surviving sentinel")
		}
		if !san.IsUnsafe([]byte(`{"api_token":"rawvalue"}`)) {
			t.Error("expected IsUnsafe=true for unredacted api_token")
		}
		if san.IsUnsafe([]byte(`{"api_token": "[REDACTED]"}`)) {
			t.Error("expected IsUnsafe=false for redacted api_token")
		}
	})

	t.Run("allowlists exclude arbitrary logs and tables", func(t *testing.T) {
		t.Parallel()
		if !IsAllowlistedLog("jenktui.log") || !IsAllowlistedLog("jenkins.log") {
			t.Error("expected jenktui.log and jenkins.log allowlisted")
		}
		if IsAllowlistedLog("server.json") || IsAllowlistedLog("secret.log") {
			t.Error("unexpected file allowlisted")
		}
		if !IsAllowlistedTable("runs") || !IsAllowlistedTable("favorites") {
			t.Error("expected runs and favorites allowlisted")
		}
		if IsAllowlistedTable("credentials") || IsAllowlistedTable("sqlite_master") {
			t.Error("unexpected table allowlisted")
		}
	})
}
