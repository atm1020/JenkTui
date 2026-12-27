package driver

import (
	"bytes"
	"context"
	"database/sql"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"text/tabwriter"
	"time"
)

// WaitError is returned when waiting for a screen or footer pattern fails due
// to timeout or process exit. Screen holds the last captured plain screen.
type WaitError struct {
	Err     error
	Pattern string
	Timeout time.Duration
	Screen  string
}

func (e *WaitError) Error() string {
	switch {
	case errors.Is(e.Err, ErrPaneDead):
		return fmt.Sprintf("app exited while waiting for /%s/", e.Pattern)
	case errors.Is(e.Err, ErrTimeout):
		return fmt.Sprintf("timed out after %s waiting for /%s/", e.Timeout, e.Pattern)
	case e.Err != nil:
		return fmt.Sprintf("wait for /%s/ failed: %v", e.Pattern, e.Err)
	default:
		return fmt.Sprintf("wait for /%s/ failed", e.Pattern)
	}
}

func (e *WaitError) Unwrap() error { return e.Err }

// SnapResult holds the paths written by Session.Snap.
type SnapResult struct {
	TxtPath  string
	ANSIPath string
}

// SendKeys sends tmux key names (or single characters) to the live session.
// It fails with ErrPaneDead if the app process in the pane has already exited.
func (s *Session) SendKeys(ctx context.Context, keys ...string) error {
	return s.sendKeys(ctx, false, keys...)
}

// SendKeysSensitive behaves like SendKeys but marks the recorded event as
// sensitive so failure-bundle export redacts the input as [REDACTED_INPUT].
func (s *Session) SendKeysSensitive(ctx context.Context, keys ...string) error {
	return s.sendKeys(ctx, true, keys...)
}

func (s *Session) sendKeys(ctx context.Context, sensitive bool, keys ...string) error {
	start := time.Now()
	if len(keys) == 0 {
		err := fmt.Errorf("%w: keys requires at least one key", ErrInvalidArg)
		s.recordEvent(RecordedEvent{Kind: EventAction, Name: "keys", Outcome: OutcomeFailed, Error: err.Error(), Sensitive: sensitive, DurationMS: time.Since(start).Milliseconds()})
		return err
	}
	joined := strings.Join(keys, " ")
	if err := s.needRunning(ctx); err != nil {
		s.recordEvent(RecordedEvent{Kind: EventAction, Name: "keys", Input: joined, Outcome: outcomeForError(err), Error: err.Error(), Sensitive: sensitive, DurationMS: time.Since(start).Milliseconds()})
		return err
	}
	s.history.add(HistoryKindKeys, "")
	if _, err := s.runTmux(ctx, sensitive, append([]string{"send-keys", "-t", "jt"}, keys...)...); err != nil {
		s.recordEvent(RecordedEvent{Kind: EventAction, Name: "keys", Input: joined, Outcome: outcomeForError(err), Error: err.Error(), Sensitive: sensitive, DurationMS: time.Since(start).Milliseconds()})
		return err
	}
	var err error
	if sensitive {
		err = s.transcriptf("keys: [REDACTED]")
	} else {
		err = s.transcriptf("keys: %s", joined)
	}
	s.recordEvent(RecordedEvent{Kind: EventAction, Name: "keys", Input: joined, Outcome: outcomeForError(err), Error: errString(err), Sensitive: sensitive, DurationMS: time.Since(start).Milliseconds()})
	return err
}

// Type sends literal text to the live session without tmux key-name parsing.
// It fails with ErrPaneDead if the app process in the pane has already exited.
// Recorded type events are marked Sensitive by default so failure-bundle export
// redacts arbitrary typed text as [REDACTED_INPUT].
func (s *Session) Type(ctx context.Context, text string) error {
	return s.typeText(ctx, text, false)
}

// TypeRedacted types text literally into the active tmux pane without recording
// the plaintext value in the transcript or event recorder.
func (s *Session) TypeRedacted(ctx context.Context, text string) error {
	return s.typeText(ctx, text, true)
}

func (s *Session) typeText(ctx context.Context, text string, redacted bool) error {
	start := time.Now()
	logged := text
	if redacted {
		logged = "<redacted>"
	}
	if err := s.needRunning(ctx); err != nil {
		s.recordEvent(RecordedEvent{Kind: EventAction, Name: "type", Input: logged, Outcome: outcomeForError(err), Error: err.Error(), Sensitive: true, DurationMS: time.Since(start).Milliseconds()})
		return err
	}
	s.history.add("type", "")
	if _, err := s.runTmux(ctx, true, "send-keys", "-t", "jt", "-l", "--", text); err != nil {
		s.recordEvent(RecordedEvent{Kind: EventAction, Name: "type", Input: logged, Outcome: outcomeForError(err), Error: err.Error(), Sensitive: true, DurationMS: time.Since(start).Milliseconds()})
		return err
	}
	err := s.transcriptf("type: %s", logged)
	s.recordEvent(RecordedEvent{Kind: EventAction, Name: "type", Input: logged, Outcome: outcomeForError(err), Error: errString(err), Sensitive: true, DurationMS: time.Since(start).Milliseconds()})
	return err
}

// Resize resizes the live tmux pane to cols x rows and updates the session's
// tracked dimensions so margin-tab expansion matches the new terminal width.
func (s *Session) Resize(ctx context.Context, cols, rows int) error {
	if cols <= 0 || rows <= 0 {
		return fmt.Errorf("%w: invalid terminal size %dx%d", ErrInvalidArg, cols, rows)
	}
	if err := s.needRunning(ctx); err != nil {
		return err
	}
	if _, err := s.runTmux(ctx, false, "resize-window", "-t", "jt", "-x", fmt.Sprint(cols), "-y", fmt.Sprint(rows)); err != nil {
		return fmt.Errorf("resizing pane to %dx%d: %w", cols, rows, err)
	}
	s.cfg.Cols = cols
	s.cfg.Rows = rows
	return nil
}

func errString(err error) string {
	if err == nil {
		return ""
	}
	return err.Error()
}

// Wait polls the entire screen until pattern matches, returning the matched screen.
func (s *Session) Wait(ctx context.Context, pattern *regexp.Regexp, timeout time.Duration) (string, error) {
	return s.waitNamed(ctx, "wait", pattern, timeout, false)
}

// WaitCrumb polls the footer row (last non-blank row) until pattern matches,
// returning the matched screen.
func (s *Session) WaitCrumb(ctx context.Context, pattern *regexp.Regexp, timeout time.Duration) (string, error) {
	return s.waitNamed(ctx, "crumb", pattern, timeout, true)
}

func (s *Session) waitNamed(ctx context.Context, name string, pattern *regexp.Regexp, timeout time.Duration, footerOnly bool) (string, error) {
	start := time.Now()
	if err := s.needAlive(ctx); err != nil {
		s.recordEvent(RecordedEvent{Kind: EventWait, Name: name, Outcome: outcomeForError(err), Error: err.Error(), DurationMS: time.Since(start).Milliseconds()})
		return "", err
	}
	if pattern == nil {
		err := fmt.Errorf("%w: pattern must not be nil", ErrInvalidArg)
		s.recordEvent(RecordedEvent{Kind: EventWait, Name: name, Outcome: OutcomeFailed, Error: err.Error(), DurationMS: time.Since(start).Milliseconds()})
		return "", err
	}
	if timeout <= 0 {
		err := fmt.Errorf("%w: timeout must be positive", ErrInvalidArg)
		s.recordEvent(RecordedEvent{Kind: EventWait, Name: name, Expected: "/" + pattern.String() + "/", Outcome: OutcomeFailed, Error: err.Error(), DurationMS: time.Since(start).Milliseconds()})
		return "", err
	}
	target := "screen"
	if footerOnly {
		target = "footer"
	}
	screen, err := s.waitFor(ctx, pattern, timeout, footerOnly)
	if err != nil {
		var tErr error
		switch {
		case errors.Is(err, ErrPaneDead):
			tErr = s.transcriptf("%s DEAD: /%s/", name, pattern.String())
		case errors.Is(err, ErrTimeout):
			tErr = s.transcriptf("%s TIMEOUT: /%s/ after %s", name, pattern.String(), timeout)
		case errors.Is(err, context.Canceled):
			tErr = s.transcriptf("%s CANCELED: /%s/", name, pattern.String())
		case errors.Is(err, context.DeadlineExceeded):
			tErr = s.transcriptf("%s DEADLINE EXCEEDED: /%s/", name, pattern.String())
		default:
			tErr = s.transcriptf("%s ERROR: /%s/: %v", name, pattern.String(), err)
		}
		joined := errors.Join(err, tErr)
		s.recordEvent(RecordedEvent{
			Kind:       EventWait,
			Name:       name,
			Target:     target,
			Expected:   "/" + pattern.String() + "/",
			Outcome:    outcomeForError(err),
			Error:      joined.Error(),
			DurationMS: time.Since(start).Milliseconds(),
		})
		return "", joined
	}
	if err := s.transcriptf("%s ok: /%s/", name, pattern.String()); err != nil {
		s.recordEvent(RecordedEvent{Kind: EventWait, Name: name, Target: target, Expected: "/" + pattern.String() + "/", Outcome: OutcomeFailed, Error: err.Error(), DurationMS: time.Since(start).Milliseconds()})
		return "", err
	}
	s.recordEvent(RecordedEvent{Kind: EventWait, Name: name, Target: target, Expected: "/" + pattern.String() + "/", Outcome: OutcomeOK, DurationMS: time.Since(start).Milliseconds()})
	return screen, nil
}

// FooterRow returns the last non-blank row: breadcrumb plus toast.
func FooterRow(screen string) string {
	lines := strings.Split(screen, "\n")
	for _, line := range slices.Backward(lines) {
		if strings.TrimSpace(line) != "" {
			return line
		}
	}
	return ""
}

func (s *Session) waitFor(ctx context.Context, re *regexp.Regexp, timeout time.Duration, footerOnly bool) (string, error) {
	deadline := time.Now().Add(timeout)
	interval := s.cfg.PollInterval
	if interval <= 0 {
		interval = DefaultPollInterval
	}
	timer := time.NewTimer(interval)
	defer timer.Stop()
	for {
		if err := ctx.Err(); err != nil {
			return "", err
		}
		screen, err := s.plainScreen(ctx)
		if err == nil {
			region := screen
			if footerOnly {
				region = FooterRow(screen)
			}
			if re.MatchString(region) {
				return screen, nil
			}
		}
		if err := ctx.Err(); err != nil {
			return "", err
		}
		if s.PaneDead(ctx) {
			if err := ctx.Err(); err != nil {
				return "", err
			}
			captured, _ := s.plainScreen(ctx)
			return "", &WaitError{
				Err:     ErrPaneDead,
				Pattern: re.String(),
				Timeout: timeout,
				Screen:  captured,
			}
		}
		if time.Now().After(deadline) {
			captured, _ := s.plainScreen(ctx)
			return "", &WaitError{
				Err:     ErrTimeout,
				Pattern: re.String(),
				Timeout: timeout,
				Screen:  captured,
			}
		}
		timer.Reset(interval)
		select {
		case <-ctx.Done():
			return "", ctx.Err()
		case <-timer.C:
		}
	}
}

// Screen returns the current plain-text screen capture.
func (s *Session) Screen(ctx context.Context) (string, error) {
	if err := s.needAlive(ctx); err != nil {
		return "", err
	}
	return s.plainScreen(ctx)
}

// ScreenANSI returns the current screen capture including ANSI escape sequences.
func (s *Session) ScreenANSI(ctx context.Context) (string, error) {
	if err := s.needAlive(ctx); err != nil {
		return "", err
	}
	return s.captureScreen(ctx, true)
}

var snapName = regexp.MustCompile(`^[A-Za-z0-9._-]+$`)

// Snap saves plain (.txt) and colored (.ansi) screen captures into the evidence folder.
func (s *Session) Snap(ctx context.Context, name string) (SnapResult, error) {
	if err := s.needAlive(ctx); err != nil {
		return SnapResult{}, err
	}
	if name == "." || name == ".." || !snapName.MatchString(name) {
		return SnapResult{}, fmt.Errorf("%w: snap NAME %q must match [A-Za-z0-9._-]+ (not . or ..)", ErrInvalidArg, name)
	}
	if err := os.MkdirAll(s.evid, evidDirMode); err != nil {
		return SnapResult{}, err
	}
	plain, err := s.plainScreen(ctx)
	if err != nil {
		return SnapResult{}, err
	}
	colored, err := s.captureScreen(ctx, true)
	if err != nil {
		return SnapResult{}, err
	}
	txt := filepath.Join(s.evid, name+".txt")
	ansi := filepath.Join(s.evid, name+".ansi")
	if err := os.WriteFile(txt, []byte(plain), 0o644); err != nil {
		return SnapResult{}, err
	}
	if err := os.WriteFile(ansi, []byte(colored), 0o644); err != nil {
		return SnapResult{}, err
	}
	if err := s.transcriptf("snap: %s", name); err != nil {
		s.recordEvent(RecordedEvent{Kind: EventSnap, Name: "snap", Target: name, Outcome: OutcomeFailed, Error: err.Error()})
		return SnapResult{}, err
	}
	s.recordEvent(RecordedEvent{Kind: EventSnap, Name: "snap", Target: name, Outcome: OutcomeOK})
	return SnapResult{TxtPath: txt, ANSIPath: ansi}, nil
}

// Note appends a timestamped note line to the evidence transcript.
func (s *Session) Note(text string) error {
	err := s.transcriptf("note: %s", text)
	s.recordEvent(RecordedEvent{Kind: EventNote, Name: "note", Input: text, Outcome: outcomeForError(err), Error: errString(err)})
	return err
}

// QueryDB executes a read-only SQL query against the session's runs.db, appends
// the query and formatted table to the transcript, and returns the formatted output.
func (s *Session) QueryDB(ctx context.Context, query string) (string, error) {
	start := time.Now()
	if _, err := os.Stat(s.DBPath()); err != nil {
		err = fmt.Errorf("no runs.db yet at %s", s.DBPath())
		s.recordEvent(RecordedEvent{Kind: EventDB, Name: "db", Input: query, Outcome: OutcomeFailed, Error: err.Error(), DurationMS: time.Since(start).Milliseconds()})
		return "", err
	}
	db, err := openReadOnly(s.DBPath())
	if err != nil {
		s.recordEvent(RecordedEvent{Kind: EventDB, Name: "db", Input: query, Outcome: OutcomeFailed, Error: err.Error(), DurationMS: time.Since(start).Milliseconds()})
		return "", err
	}
	defer db.Close()
	var out bytes.Buffer
	if err := queryTable(ctx, db, query, &out); err != nil {
		s.recordEvent(RecordedEvent{Kind: EventDB, Name: "db", Input: query, Outcome: outcomeForError(err), Error: err.Error(), DurationMS: time.Since(start).Milliseconds()})
		return "", err
	}
	var entry strings.Builder
	fmt.Fprintf(&entry, "%s db: %s\n", time.Now().Format("15:04:05"), query)
	for line := range strings.SplitAfterSeq(out.String(), "\n") {
		if line != "" {
			entry.WriteString("    " + line)
		}
	}
	if err := s.appendTranscript(entry.String()); err != nil {
		s.recordEvent(RecordedEvent{Kind: EventDB, Name: "db", Input: query, Outcome: OutcomeFailed, Error: err.Error(), DurationMS: time.Since(start).Milliseconds()})
		return "", err
	}
	s.recordEvent(RecordedEvent{Kind: EventDB, Name: "db", Input: query, Outcome: OutcomeOK, DurationMS: time.Since(start).Milliseconds()})
	return out.String(), nil
}

// queryTable prints rows like `sqlite3 -header -column`.
func queryTable(ctx context.Context, db *sql.DB, query string, w io.Writer) error {
	rows, err := db.QueryContext(ctx, query)
	if err != nil {
		return err
	}
	defer rows.Close()
	cols, err := rows.Columns()
	if err != nil {
		return err
	}
	tw := tabwriter.NewWriter(w, 0, 0, 2, ' ', 0)
	fmt.Fprintln(tw, strings.Join(cols, "\t"))
	dashes := make([]string, len(cols))
	for i, c := range cols {
		dashes[i] = strings.Repeat("-", max(len(c), 3))
	}
	fmt.Fprintln(tw, strings.Join(dashes, "\t"))
	values := make([]sql.NullString, len(cols))
	ptrs := make([]any, len(cols))
	for i := range values {
		ptrs[i] = &values[i]
	}
	for rows.Next() {
		if err := rows.Scan(ptrs...); err != nil {
			return err
		}
		cells := make([]string, len(cols))
		for i, v := range values {
			cells[i] = strings.ReplaceAll(v.String, "\n", " ")
		}
		fmt.Fprintln(tw, strings.Join(cells, "\t"))
	}
	if err := rows.Err(); err != nil {
		return err
	}
	return tw.Flush()
}

// Jenkins performs an authenticated GET for path (which must start with /)
// against the configured local Jenkins and fails on non-2xx responses.
func (s *Session) Jenkins(ctx context.Context, path string) ([]byte, error) {
	return s.jenkins(ctx, path, s.JenkinsGet)
}

func (s *Session) jenkins(ctx context.Context, path string, get func(context.Context, string) (int, []byte, error)) ([]byte, error) {
	start := time.Now()
	if !strings.HasPrefix(path, "/") {
		err := fmt.Errorf("%w: PATH %q must start with /", ErrInvalidArg, path)
		s.recordEvent(RecordedEvent{Kind: EventJenkins, Name: "jenkins_get", Target: path, Outcome: OutcomeFailed, Error: err.Error(), DurationMS: time.Since(start).Milliseconds()})
		return nil, err
	}
	code, body, err := get(ctx, path)
	if err != nil {
		s.recordEvent(RecordedEvent{Kind: EventJenkins, Name: "jenkins_get", Target: path, Outcome: outcomeForError(err), Error: err.Error(), DurationMS: time.Since(start).Milliseconds()})
		return nil, err
	}
	if code < 200 || code > 299 {
		err = fmt.Errorf("GET %s: HTTP %d", path, code)
		s.recordEvent(RecordedEvent{Kind: EventJenkins, Name: "jenkins_get", Target: path, Actual: fmt.Sprintf("HTTP %d", code), Outcome: OutcomeFailed, Error: err.Error(), DurationMS: time.Since(start).Milliseconds()})
		return nil, err
	}
	s.recordEvent(RecordedEvent{Kind: EventJenkins, Name: "jenkins_get", Target: path, Actual: fmt.Sprintf("HTTP %d", code), Outcome: OutcomeOK, DurationMS: time.Since(start).Milliseconds()})
	return body, nil
}

// LogTail returns the last n lines of the session's jenktui.log.
func (s *Session) LogTail(n int) (string, error) {
	if n < 1 {
		return "", fmt.Errorf("%w: N must be a positive integer", ErrInvalidArg)
	}
	data, err := os.ReadFile(s.LogPath())
	if errors.Is(err, os.ErrNotExist) {
		return "", fmt.Errorf("no log yet at %s", s.LogPath())
	}
	if err != nil {
		return "", err
	}
	lines := strings.SplitAfter(string(data), "\n")
	if lines[len(lines)-1] == "" {
		lines = lines[:len(lines)-1]
	}
	return strings.Join(lines[max(0, len(lines)-n):], ""), nil
}
