package logviewer

import (
	"testing"

	"github.com/atm1020/jenktui/src/ui/styles"
	"github.com/charmbracelet/x/ansi"
)

func TestSplitLeadingTimestamps(t *testing.T) {
	tests := []struct {
		name      string
		line      string
		wantTS    string
		wantBody  string
		wantMatch bool
	}{
		{
			name:      "ISO-8601 UTC seconds",
			line:      "2026-12-05T09:13:47Z INFO starting",
			wantTS:    "09:13:47",
			wantBody:  "INFO starting",
			wantMatch: true,
		},
		{
			name:      "ISO-8601 nanoseconds (Docker/K8s)",
			line:      "2026-12-05T09:13:47.123456789Z stdout F ok",
			wantTS:    "09:13:47",
			wantBody:  "stdout F ok",
			wantMatch: true,
		},
		{
			name:      "ISO-8601 timezone offset",
			line:      "2026-12-05T10:13:48.450+01:00 WARN queue",
			wantTS:    "10:13:48",
			wantBody:  "WARN queue",
			wantMatch: true,
		},
		{
			name:      "Jenkins Pipeline Timestamper bracketed ISO",
			line:      "[2026-12-05T09:24:31.680Z] [Pipeline] { (Build)",
			wantTS:    "09:24:31",
			wantBody:  "[Pipeline] { (Build)",
			wantMatch: true,
		},
		{
			name:      "Log4j / Python comma-ms",
			line:      "2026-12-05 09:13:47,123 INFO [main] App",
			wantTS:    "09:13:47",
			wantBody:  "INFO [main] App",
			wantMatch: true,
		},
		{
			name:      "Date time with UTC abbrev",
			line:      "2026-12-05 09:13:48.012 UTC [pg-migrate] done",
			wantTS:    "09:13:48",
			wantBody:  "[pg-migrate] done",
			wantMatch: true,
		},
		{
			name:      "Go stdlib log slash date",
			line:      "2026/12/05 09:13:49.204115 server.go:92: ready",
			wantTS:    "09:13:49",
			wantBody:  "server.go:92: ready",
			wantMatch: true,
		},
		{
			name:      "Short clock time",
			line:      "09:13:47  Building project...",
			wantTS:    "09:13:47",
			wantBody:  "Building project...",
			wantMatch: true,
		},
		{
			name:      "Bracketed short clock",
			line:      "[09:13:47] Starting 'compile'...",
			wantTS:    "09:13:47",
			wantBody:  "Starting 'compile'...",
			wantMatch: true,
		},
		{
			name:      "12-hour clock with AM",
			line:      "09:13:48 AM [INFO] 142 tests",
			wantTS:    "09:13:48",
			wantBody:  "[INFO] 142 tests",
			wantMatch: true,
		},
		{
			name:      "Bracketed elapsed time",
			line:      "[+00:01:23]   Elapsed step",
			wantTS:    "00:01:23",
			wantBody:  "Elapsed step",
			wantMatch: true,
		},
		{
			name:      "Syslog RFC 3164",
			line:      "Dec  5 09:13:47 ci-agent-04 systemd[1]: Started.",
			wantTS:    "09:13:47",
			wantBody:  "ci-agent-04 systemd[1]: Started.",
			wantMatch: true,
		},
		{
			name:      "Double-timestamped (Timestamper + ISO tool)",
			line:      "09:24:32 2026-12-05T09:24:32.123Z INFO rollout ready",
			wantTS:    "09:24:32",
			wantBody:  "INFO rollout ready",
			wantMatch: true,
		},
		{
			name:      "Double-timestamped (bracketed ISO + Log4j)",
			line:      "[2026-12-05T09:24:32.001Z] 2026-12-05 09:24:32,456 WARN skipped",
			wantTS:    "09:24:32",
			wantBody:  "WARN skipped",
			wantMatch: true,
		},
		{
			name:      "Timestamp-only line",
			line:      "[2026-12-05T09:24:31.680Z] ",
			wantTS:    "09:24:31",
			wantBody:  "",
			wantMatch: true,
		},
		{
			name:      "Plain log line untouched",
			line:      "[INFO] Processing batch 1",
			wantBody:  "[INFO] Processing batch 1",
			wantMatch: false,
		},
		{
			name:      "MAC address not mistaken for timestamp",
			line:      "12:34:56:78:9a:bc eth0 up",
			wantBody:  "12:34:56:78:9a:bc eth0 up",
			wantMatch: false,
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			ts, body, ok := SplitLeadingTimestamps(tc.line)
			if ok != tc.wantMatch || ts != tc.wantTS || body != tc.wantBody {
				t.Fatalf("SplitLeadingTimestamps(%q) = (%q, %q, %v), want (%q, %q, %v)",
					tc.line, ts, body, ok, tc.wantTS, tc.wantBody, tc.wantMatch)
			}
		})
	}
}

func TestStyleLogLineModes(t *testing.T) {
	styles.SwitchTheme(styles.Github)
	raw := "2026-12-05T09:13:47.123456789Z INFO ready"

	compact := ansi.Strip(StyleLogLine(raw, TimestampCompact))
	if compact != "09:13:47 INFO ready" {
		t.Errorf("compact = %q, want %q", compact, "09:13:47 INFO ready")
	}

	hidden := ansi.Strip(StyleLogLine(raw, TimestampHide))
	if hidden != "INFO ready" {
		t.Errorf("hide = %q, want %q", hidden, "INFO ready")
	}

	full := ansi.Strip(StyleLogLine(raw, TimestampFull))
	if full != raw {
		t.Errorf("full = %q, want %q", full, raw)
	}
}

func TestTimestampModeCycle(t *testing.T) {
	m := ParseTimestampMode("")
	if m != TimestampCompact {
		t.Fatalf("default = %v, want compact", m)
	}
	if m = m.Next(); m != TimestampHide {
		t.Fatalf("after 1st Next = %v, want hide", m)
	}
	if m = m.Next(); m != TimestampFull {
		t.Fatalf("after 2nd Next = %v, want full", m)
	}
	if m = m.Next(); m != TimestampCompact {
		t.Fatalf("after 3rd Next = %v, want compact", m)
	}
}
