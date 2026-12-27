package driver

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"time"
)

// ErrCIUpdateForbidden is returned when a caller attempts to write or rewrite
// a visual snapshot baseline while running in a CI environment.
var ErrCIUpdateForbidden = errors.New("refusing to update snapshot baseline in CI")

// ErrSnapshotMismatch is returned when a live or offline snapshot comparison
// finds unmasked differences or a geometry mismatch.
var ErrSnapshotMismatch = errors.New("snapshot mismatch")

// SnapshotMetadata records the reference rendering environment alongside each
// checked-in visual snapshot baseline.
type SnapshotMetadata struct {
	SchemaVersion int            `json:"schema_version"`
	Name          string         `json:"name"`
	Region        string         `json:"region"`
	Theme         string         `json:"theme"`
	Locale        string         `json:"locale"`
	Terminal      string         `json:"terminal"`
	TmuxVersion   string         `json:"tmux_version"`
	Width         int            `json:"width"`
	Height        int            `json:"height"`
	CapturedAt    string         `json:"captured_at,omitempty"`
	Masks         []SnapshotMask `json:"masks,omitempty"`
}

// SnapshotBaseline is a loaded reference snapshot baseline from disk.
type SnapshotBaseline struct {
	BasePath string
	Metadata SnapshotMetadata
	ANSI     string
	Frame    *Frame
}

// SnapshotOptions configures CompareSnapshot and Session.CompareSnapshot.
type SnapshotOptions struct {
	Name        string
	Region      RegionSpec
	Masks       []SnapshotMask
	Update      bool
	Metadata    SnapshotMetadata
	EvidenceDir string
}

// ciEnvVars lists environment variables that indicate a CI runner where
// rewriting or auto-accepting visual snapshot baselines is forbidden.
// JENKINS_URL is intentionally excluded because developers working on JenkTui
// frequently export it locally.
var ciEnvVars = []string{
	"CI",
	"GITHUB_ACTIONS",
	"BUILDKITE",
	"GITLAB_CI",
	"CIRCLECI",
	"TRAVIS",
	"TF_BUILD",
}

// IsCIEnv reports whether any standard CI environment variable is set to a
// non-empty, non-"false", non-"0" value.
func IsCIEnv() bool {
	for _, key := range ciEnvVars {
		v := strings.TrimSpace(strings.ToLower(os.Getenv(key)))
		if v != "" && v != "false" && v != "0" {
			return true
		}
	}
	return false
}

// ThemeFromConfigJSON extracts the configured theme name from a JenkTui
// config.json snippet, returning "default" when unset or unparseable.
func ThemeFromConfigJSON(raw string) string {
	var parsed struct {
		Theme string `json:"theme"`
	}
	if err := json.Unmarshal([]byte(raw), &parsed); err != nil {
		return "default"
	}
	if strings.TrimSpace(parsed.Theme) == "" {
		return "default"
	}
	return parsed.Theme
}

// CurrentLocale returns the effective terminal locale from LC_ALL, LC_CTYPE,
// or LANG, or "unknown" when none is set.
func CurrentLocale() string {
	for _, key := range []string{"LC_ALL", "LC_CTYPE", "LANG"} {
		if v := strings.TrimSpace(os.Getenv(key)); v != "" {
			return v
		}
	}
	return "unknown"
}

// CurrentTerminalCaps describes the tmux terminal capabilities used for capture.
func CurrentTerminalCaps() string {
	term := "tmux-256color"
	if ct := strings.TrimSpace(os.Getenv("COLORTERM")); ct != "" {
		return term + " (colorterm=" + ct + ")"
	}
	return term
}

// CaptureTmuxVersion returns the output of `tmux -V`, or "unknown" if unavailable.
func CaptureTmuxVersion(ctx context.Context) string {
	out, err := exec.CommandContext(ctx, "tmux", "-V").Output()
	if err != nil {
		return "unknown"
	}
	return strings.TrimSpace(string(out))
}

// SnapshotEnvironment records theme, locale, terminal capabilities, tmux version,
// and terminal geometry for the session.
func (s *Session) SnapshotEnvironment(ctx context.Context) SnapshotMetadata {
	return SnapshotMetadata{
		SchemaVersion: SnapshotSchemaVersion,
		Theme:         ThemeFromConfigJSON(s.cfg.ConfigJSON),
		Locale:        CurrentLocale(),
		Terminal:      CurrentTerminalCaps(),
		TmuxVersion:   CaptureTmuxVersion(ctx),
		Width:         s.cfg.Cols,
		Height:        s.cfg.Rows,
	}
}

// BaselinePaths returns the metadata, ANSI, and plain-text paths for basePath.
func BaselinePaths(basePath string) (metaPath, ansiPath, txtPath string) {
	return basePath + ".meta.json", basePath + ".ansi", basePath + ".txt"
}

// SaveBaseline writes a visual snapshot baseline (<basePath>.meta.json, .ansi, .txt).
// It refuses unless update is explicitly true and never writes inside CI.
func SaveBaseline(basePath string, meta SnapshotMetadata, frame *Frame, masks []SnapshotMask, update bool) error {
	if !update {
		return fmt.Errorf("%w: baseline update requires explicit update=true", ErrInvalidArg)
	}
	if IsCIEnv() {
		return ErrCIUpdateForbidden
	}
	if frame == nil {
		return fmt.Errorf("%w: frame must not be nil", ErrInvalidArg)
	}
	if err := ValidateMasks(masks, frame.Width(), frame.Height()); err != nil {
		return err
	}
	if err := os.MkdirAll(filepath.Dir(basePath), 0o755); err != nil {
		return fmt.Errorf("creating baseline dir: %w", err)
	}

	meta.SchemaVersion = SnapshotSchemaVersion
	meta.Width = frame.Width()
	meta.Height = frame.Height()
	if meta.Name == "" {
		meta.Name = filepath.Base(basePath)
	}
	if meta.CapturedAt == "" {
		meta.CapturedAt = time.Now().UTC().Format(time.RFC3339)
	}
	if len(masks) > 0 {
		meta.Masks = append([]SnapshotMask(nil), masks...)
	} else {
		meta.Masks = nil
	}

	metaBytes, err := json.MarshalIndent(meta, "", "  ")
	if err != nil {
		return fmt.Errorf("encoding snapshot metadata: %w", err)
	}
	metaBytes = append(metaBytes, '\n')

	ansiContent := RenderANSI(frame) + "\n"
	txtContent := frame.PlainText() + "\n"

	metaPath, ansiPath, txtPath := BaselinePaths(basePath)
	if err := os.WriteFile(metaPath, metaBytes, 0o644); err != nil {
		return fmt.Errorf("writing %s: %w", metaPath, err)
	}
	if err := os.WriteFile(ansiPath, []byte(ansiContent), 0o644); err != nil {
		return fmt.Errorf("writing %s: %w", ansiPath, err)
	}
	if err := os.WriteFile(txtPath, []byte(txtContent), 0o644); err != nil {
		return fmt.Errorf("writing %s: %w", txtPath, err)
	}
	return nil
}

// LoadBaseline reads and parses a reference snapshot baseline from disk.
func LoadBaseline(basePath string) (SnapshotBaseline, error) {
	metaPath, ansiPath, _ := BaselinePaths(basePath)
	metaBytes, err := os.ReadFile(metaPath)
	if err != nil {
		return SnapshotBaseline{}, fmt.Errorf("reading snapshot metadata %s: %w", metaPath, err)
	}
	var meta SnapshotMetadata
	if err := json.Unmarshal(metaBytes, &meta); err != nil {
		return SnapshotBaseline{}, fmt.Errorf("parsing snapshot metadata %s: %w", metaPath, err)
	}
	if meta.SchemaVersion != SnapshotSchemaVersion {
		return SnapshotBaseline{}, fmt.Errorf("unsupported snapshot schema version %d in %s (want %d)",
			meta.SchemaVersion, metaPath, SnapshotSchemaVersion)
	}
	ansiBytes, err := os.ReadFile(ansiPath)
	if err != nil {
		return SnapshotBaseline{}, fmt.Errorf("reading snapshot ANSI %s: %w", ansiPath, err)
	}
	ansiStr := string(ansiBytes)
	frame := ParseFrame(ansiStr)
	if frame.Width() == 0 || frame.Height() == 0 {
		return SnapshotBaseline{}, fmt.Errorf("empty snapshot frame in %s", ansiPath)
	}
	if meta.Width > 0 && meta.Height > 0 && (frame.Width() != meta.Width || frame.Height() != meta.Height) {
		return SnapshotBaseline{}, fmt.Errorf("snapshot dimension mismatch in %s: meta=%dx%d ansi=%dx%d",
			metaPath, meta.Width, meta.Height, frame.Width(), frame.Height())
	}
	if err := ValidateMasks(meta.Masks, frame.Width(), frame.Height()); err != nil {
		return SnapshotBaseline{}, fmt.Errorf("invalid masks in %s: %w", metaPath, err)
	}
	return SnapshotBaseline{
		BasePath: basePath,
		Metadata: meta,
		ANSI:     ansiStr,
		Frame:    frame,
	}, nil
}

// WriteMismatchEvidence writes expected, actual, highlighted diff, and summary
// artifacts into dir so failures can be reviewed visually.
func WriteMismatchEvidence(dir string, res SnapshotResult, expected, actual *Frame, meta SnapshotMetadata) (SnapshotEvidence, error) {
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return SnapshotEvidence{}, fmt.Errorf("creating evidence dir: %w", err)
	}
	ev := SnapshotEvidence{
		Dir:          dir,
		ExpectedTxt:  filepath.Join(dir, "expected.txt"),
		ExpectedANSI: filepath.Join(dir, "expected.ansi"),
		ActualTxt:    filepath.Join(dir, "actual.txt"),
		ActualANSI:   filepath.Join(dir, "actual.ansi"),
		DiffTxt:      filepath.Join(dir, "diff.txt"),
		DiffANSI:     filepath.Join(dir, "diff.ansi"),
		SummaryJSON:  filepath.Join(dir, "summary.json"),
	}
	files := map[string][]byte{
		ev.ExpectedTxt:  []byte(expected.PlainText() + "\n"),
		ev.ExpectedANSI: []byte(RenderANSI(expected) + "\n"),
		ev.ActualTxt:    []byte(actual.PlainText() + "\n"),
		ev.ActualANSI:   []byte(RenderANSI(actual) + "\n"),
		ev.DiffTxt:      []byte(FormatDiff(res)),
		ev.DiffANSI:     []byte(FormatDiffANSI(res)),
	}
	for p, data := range files {
		if err := os.WriteFile(p, data, 0o644); err != nil {
			return SnapshotEvidence{}, fmt.Errorf("writing %s: %w", p, err)
		}
	}
	summaryPayload := struct {
		Result   SnapshotResult   `json:"result"`
		Metadata SnapshotMetadata `json:"metadata"`
		Evidence SnapshotEvidence `json:"evidence"`
	}{
		Result:   res,
		Metadata: meta,
		Evidence: ev,
	}
	summaryBytes, err := json.MarshalIndent(summaryPayload, "", "  ")
	if err != nil {
		return SnapshotEvidence{}, fmt.Errorf("encoding snapshot summary: %w", err)
	}
	summaryBytes = append(summaryBytes, '\n')
	if err := os.WriteFile(ev.SummaryJSON, summaryBytes, 0o644); err != nil {
		return SnapshotEvidence{}, fmt.Errorf("writing %s: %w", ev.SummaryJSON, err)
	}
	return ev, nil
}

// CompareSnapshot compares actual against the baseline at basePath (or updates
// the baseline when opts.Update is explicitly true outside CI). On mismatch, it
// writes expected/actual/diff evidence to opts.EvidenceDir if set and returns
// both the populated SnapshotResult and ErrSnapshotMismatch.
func CompareSnapshot(basePath string, actual *Frame, opts SnapshotOptions) (SnapshotResult, error) {
	if actual == nil {
		return SnapshotResult{}, fmt.Errorf("%w: actual frame must not be nil", ErrInvalidArg)
	}
	name := opts.Name
	if name == "" {
		name = filepath.Base(basePath)
	}
	if opts.Update {
		meta := opts.Metadata
		meta.Name = name
		if meta.Region == "" {
			meta.Region = opts.Region.String()
		}
		if err := SaveBaseline(basePath, meta, actual, opts.Masks, true); err != nil {
			return SnapshotResult{}, err
		}
		return SnapshotResult{
			Name:      name,
			Match:     true,
			Updated:   true,
			ExpectedW: actual.Width(),
			ExpectedH: actual.Height(),
			ActualW:   actual.Width(),
			ActualH:   actual.Height(),
			Summary:   fmt.Sprintf("updated baseline %s (%dx%d)", name, actual.Width(), actual.Height()),
		}, nil
	}

	baseline, err := LoadBaseline(basePath)
	if err != nil {
		return SnapshotResult{}, err
	}
	masks := baseline.Metadata.Masks
	if len(opts.Masks) > 0 {
		masks = append(append([]SnapshotMask(nil), masks...), opts.Masks...)
	}

	res, err := CompareFrames(baseline.Frame, actual, masks)
	if err != nil {
		return SnapshotResult{}, err
	}
	res.Name = name
	if res.Match {
		return res, nil
	}

	if opts.EvidenceDir != "" {
		ev, evErr := WriteMismatchEvidence(opts.EvidenceDir, res, baseline.Frame, actual, baseline.Metadata)
		if evErr != nil {
			return res, errors.Join(fmt.Errorf("%w: %s: %s", ErrSnapshotMismatch, name, res.Summary), evErr)
		}
		res.Evidence = &ev
	}
	return res, fmt.Errorf("%w: %s: %s", ErrSnapshotMismatch, name, res.Summary)
}

// CompareSnapshot captures the live session's current ANSI screen, extracts
// opts.Region, records environment metadata (when updating), and compares
// against (or explicitly updates) the baseline at basePath.
func (s *Session) CompareSnapshot(ctx context.Context, basePath string, opts SnapshotOptions) (SnapshotResult, error) {
	if err := s.needAlive(ctx); err != nil {
		return SnapshotResult{}, err
	}
	raw, err := s.captureScreen(ctx, true)
	if err != nil {
		return SnapshotResult{}, err
	}
	full := ParseFrame(raw)
	sub, _, err := ExtractRegionFrame(full, opts.Region)
	if err != nil {
		return SnapshotResult{}, err
	}
	if opts.Update {
		envMeta := s.SnapshotEnvironment(ctx)
		if opts.Metadata.Theme != "" {
			envMeta.Theme = opts.Metadata.Theme
		}
		if opts.Metadata.Locale != "" {
			envMeta.Locale = opts.Metadata.Locale
		}
		if opts.Metadata.Terminal != "" {
			envMeta.Terminal = opts.Metadata.Terminal
		}
		if opts.Metadata.TmuxVersion != "" {
			envMeta.TmuxVersion = opts.Metadata.TmuxVersion
		}
		envMeta.Region = opts.Region.String()
		opts.Metadata = envMeta
	}
	return CompareSnapshot(basePath, sub, opts)
}
