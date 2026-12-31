package main

import (
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"runtime"
	"slices"
	"strings"
	"syscall"
	"time"

	"github.com/atm1020/jenktui/dev/driver"
	_ "modernc.org/sqlite"
)

// BundleCollectRequest supplies everything needed to capture a sanitized,
// agent-ready failure bundle BEFORE scenario cleanup and session teardown.
type BundleCollectRequest struct {
	BundleDir        string
	Scenario         Scenario
	SuiteRunID       string
	ScenarioRunID    string
	Index            int
	Env              EnvInfo
	EnvImage         string
	BinaryPath       string
	RepoRoot         string
	RealHome         string
	Terminal         BundleTerminalInfo
	CommandArgs      []string
	FailFast         bool
	Timeout          time.Duration
	PollInterval     time.Duration
	StartedAt        time.Time
	FailedAt         time.Time
	OriginalError    error
	Session          DriverSession
	Recorder         *driver.MemoryRecorder
	FrameHistory     driver.FrameHistory // frozen when the scenario first failed
	FailureCutoffSeq int
	DoctorReport     *driver.DoctorReport
	DoctorErr        error
	Limits           BundleSizeLimits
	JenkinsJobPaths  []string
	ExtraSecrets     []string
}

// frameCellSummary is a bounded, JSON-friendly snapshot of a parsed ANSI frame.
type frameCellSummary struct {
	Width      int              `json:"width"`
	Height     int              `json:"height"`
	TotalRows  int              `json:"total_rows"`
	Truncated  bool             `json:"truncated,omitempty"`
	FooterRow  string           `json:"footer_row,omitempty"`
	StyledRows []styledRowEntry `json:"styled_rows,omitempty"`
}

type styledRowEntry struct {
	Row        int    `json:"row"`
	Text       string `json:"text"`
	HasBG      bool   `json:"has_bg,omitempty"`
	HasReverse bool   `json:"has_reverse,omitempty"`
	HasBold    bool   `json:"has_bold,omitempty"`
	FirstFG    string `json:"first_fg,omitempty"`
	FirstBG    string `json:"first_bg,omitempty"`
}

type dbObservations struct {
	Available bool                 `json:"available"`
	Note      string               `json:"note,omitempty"`
	Tables    []dbTableObservation `json:"tables,omitempty"`
}

type dbTableObservation struct {
	Table     string           `json:"table"`
	Exists    bool             `json:"exists"`
	RowCount  int              `json:"row_count,omitempty"`
	Columns   []string         `json:"columns,omitempty"`
	Sample    []map[string]any `json:"sample,omitempty"`
	Truncated bool             `json:"truncated,omitempty"`
	Error     string           `json:"error,omitempty"`
}

type jenkinsStateSnapshot struct {
	Available bool                 `json:"available"`
	Summary   any                  `json:"summary,omitempty"`
	Queue     any                  `json:"queue,omitempty"`
	Jobs      []jenkinsJobSnapshot `json:"jobs,omitempty"`
	Errors    []string             `json:"errors,omitempty"`
}

type jenkinsJobSnapshot struct {
	Path         string `json:"path"`
	HTTPStatus   int    `json:"http_status"`
	State        any    `json:"state,omitempty"`
	ConsoleTail  string `json:"console_tail,omitempty"`
	ConsoleTrunc bool   `json:"console_truncated,omitempty"`
	Error        string `json:"error,omitempty"`
}

type resourceHealthSnapshot struct {
	OS            string               `json:"os"`
	Arch          string               `json:"arch"`
	GoVersion     string               `json:"go_version"`
	NumCPU        int                  `json:"num_cpu"`
	FreeDiskBytes uint64               `json:"free_disk_bytes,omitempty"`
	PanePID       int                  `json:"pane_pid,omitempty"`
	DoctorFailed  bool                 `json:"doctor_failed,omitempty"`
	DoctorError   string               `json:"doctor_error,omitempty"`
	DoctorChecks  []driver.DoctorCheck `json:"doctor_checks,omitempty"`
}

// CollectFailureBundle captures replay events, screens, ANSI, cell summary,
// diffs, allowlisted logs, read-only DB observations, Jenkins state, and
// resource health into req.BundleDir, sanitizing and bounding all output.
// Collection errors are recorded in manifest.CollectionErrors and never mask
// req.OriginalError.
func CollectFailureBundle(ctx context.Context, req BundleCollectRequest) (FailureBundleManifest, error) {
	colStart := time.Now().UTC()
	colCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 15*time.Second)
	defer cancel()

	limits := req.Limits
	if limits.MaxArtifactBytes <= 0 {
		limits = DefaultBundleSizeLimits()
	}

	var homeDir, stateDir, evidDir string
	if req.Session != nil {
		homeDir = req.Session.HomeDir()
		stateDir = req.Session.StateDir()
		evidDir = req.Session.EvidenceDir()
	}

	secrets := make([]string, 0, len(req.ExtraSecrets)+2)
	secrets = append(secrets, req.ExtraSecrets...)
	if req.Env.Token != "" {
		secrets = append(secrets, req.Env.Token)
	}
	san := NewSanitizer(Sanitizer{
		Secrets:  secrets,
		HomeDir:  homeDir,
		RealHome: req.RealHome,
		StateDir: stateDir,
		RepoRoot: req.RepoRoot,
		Limits:   limits,
	})

	failedAt := req.FailedAt
	if failedAt.IsZero() {
		failedAt = colStart
	}
	startedAt := req.StartedAt
	if startedAt.IsZero() {
		startedAt = failedAt
	}

	origErrStr := ""
	if req.OriginalError != nil {
		origErrStr, _ = san.SanitizeText(req.OriginalError.Error())
	}

	term := req.Terminal
	if term.Cols == 0 {
		term.Cols = driver.DefaultCols
	}
	if term.Rows == 0 {
		term.Rows = driver.DefaultRows
	}
	if term.Term == "" {
		term.Term = "xterm-256color"
	}
	if term.ColorTerm == "" {
		term.ColorTerm = "truecolor"
	}

	manifest := FailureBundleManifest{
		SchemaVersion: BundleSchemaVersion,
		BundleID:      san.SanitizeFilename(req.ScenarioRunID),
		CreatedAt:     colStart.Format(time.RFC3339Nano),
		Status:        "failed",
		Scenario: BundleScenarioInfo{
			ID:          req.Scenario.ID,
			RecipeID:    req.Scenario.RecipeID,
			Suite:       req.Scenario.Suite,
			Description: req.Scenario.Description,
			SeedProfile: req.Scenario.SeedProfile,
		},
		Revision: collectRevisionInfo(colCtx, req.RepoRoot, req.BinaryPath),
		Invocation: BundleInvocationInfo{
			SuiteRunID:     req.SuiteRunID,
			ScenarioRunID:  req.ScenarioRunID,
			Index:          req.Index,
			CommandArgs:    sanitizeSlice(san, req.CommandArgs),
			FailFast:       req.FailFast,
			TimeoutMS:      req.Timeout.Milliseconds(),
			PollIntervalMS: req.PollInterval.Milliseconds(),
		},
		Environment: BundleEnvironmentInfo{
			JenkinsURL:     req.Env.JenkinsURL,
			JenkinsVersion: req.Env.JenkinsVersion,
			SeedProfile:    req.Env.SeedProfile,
			FixtureVersion: req.Env.FixtureVersion,
			InstanceID:     req.Env.InstanceID,
			ContainerName:  req.Env.ContainerName,
			VolumeName:     req.Env.VolumeName,
			Image:          firstNonEmpty(req.EnvImage, req.Env.Image),
			OS:             runtime.GOOS,
			Arch:           runtime.GOARCH,
			StartupFacts:   req.Env.StartupFacts,
		},
		Terminal: term,
		Timing: BundleTimingInfo{
			StartedAt:       startedAt.UTC().Format(time.RFC3339Nano),
			FailedAt:        failedAt.UTC().Format(time.RFC3339Nano),
			BundleStartedAt: colStart.Format(time.RFC3339Nano),
			DurationMS:      max(0, failedAt.Sub(startedAt).Milliseconds()),
		},
		OriginalError: origErrStr,
	}

	if manifest.BundleID == "artifact" || manifest.BundleID == "" {
		manifest.BundleID = san.SanitizeFilename(req.Scenario.ID)
	}

	writer := &bundleWriter{
		dir:      req.BundleDir,
		san:      san,
		manifest: &manifest,
		limits:   limits,
	}

	// 1. Replay events (ordered, timestamped, sanitized).
	var events []driver.RecordedEvent
	if req.Recorder != nil {
		events = req.Recorder.Events()
		sanEvents := make([]driver.RecordedEvent, len(events))
		for i, ev := range events {
			if ev.Name == "keys" {
				ev.Input, _ = san.SanitizeKeySequence(ev.Input, ev.Sensitive)
			} else {
				ev.Input, _ = san.SanitizeTypedInput(ev.Input, ev.Sensitive)
			}
			ev.Name, _ = san.SanitizeText(ev.Name)
			ev.Target, _ = san.SanitizeText(ev.Target)
			ev.Expected, _ = san.SanitizeText(ev.Expected)
			ev.Actual, _ = san.SanitizeText(ev.Actual)
			ev.Error, _ = san.SanitizeText(ev.Error)
			sanEvents[i] = ev
		}
		if err := writer.writeJSON(bundleEventsFile, "replay", "Ordered timestamped replay events", sanEvents); err != nil {
			manifest.CollectionErrors = append(manifest.CollectionErrors, "events: "+sanitizeErrShort(san, err))
		}
		// Match raw errors, then use the corresponding sanitized fields for export.
		lastIndex, failIndex := selectBundleSteps(events, req.FailureCutoffSeq, req.OriginalError)
		if lastIndex >= 0 {
			last := sanEvents[lastIndex]
			detail := firstNonEmpty(last.Expected, last.Target, last.Input)
			manifest.LastPassingStep = &BundleStepRef{
				Seq:    last.Seq,
				Kind:   string(last.Kind),
				Name:   last.Name,
				At:     last.Timestamp,
				Detail: detail,
			}
		}
		if failIndex >= 0 {
			fail := sanEvents[failIndex]
			manifest.FailedStep = &BundleStepRef{
				Seq:      fail.Seq,
				Kind:     string(fail.Kind),
				Name:     fail.Name,
				At:       fail.Timestamp,
				Detail:   fail.Error,
				Expected: fail.Expected,
				Actual:   fail.Actual,
			}
			manifest.Expected = fail.Expected
			manifest.Actual = fail.Actual
		}
	} else {
		manifest.Omissions = append(manifest.Omissions, BundleOmission{
			Item:   bundleEventsFile,
			Reason: "no event recorder attached",
		})
	}

	if err := writer.writeFrameHistory(req.FrameHistory); err != nil {
		manifest.CollectionErrors = append(manifest.CollectionErrors, "frame history: "+sanitizeErrShort(san, err))
	}

	// 2. Screens (before + failure plain/ANSI + parsed cells + diff).
	var beforePlain, failPlain, failANSI string
	if evidDir != "" {
		if b, err := os.ReadFile(filepath.Join(evidDir, "before.txt")); err == nil {
			beforePlain = string(b)
			_ = writer.writeText("screens/before.txt", "screen", "Initial before screen (plain text)", beforePlain)
		}
		if b, err := os.ReadFile(filepath.Join(evidDir, "before.ansi")); err == nil {
			_ = writer.writeANSI("screens/before.ansi", "screen", "Initial before screen (ANSI)", string(b))
		}
	}
	if req.Session != nil {
		var err error
		failPlain, err = req.Session.Screen(colCtx)
		if err != nil {
			manifest.CollectionErrors = append(manifest.CollectionErrors, "failure screen: "+sanitizeErrShort(san, err))
		} else {
			_ = writer.writeText("screens/failure.txt", "screen", "Failure screen captured before teardown", failPlain)
		}
		failANSI, err = req.Session.ScreenANSI(colCtx)
		if err != nil {
			manifest.CollectionErrors = append(manifest.CollectionErrors, "failure ANSI screen: "+sanitizeErrShort(san, err))
		} else {
			_ = writer.writeANSI("screens/failure.ansi", "screen", "Failure ANSI screen captured before teardown", failANSI)
			cellSummary := buildFrameCellSummary(failANSI, limits.MaxCellRows, san)
			_ = writer.writeJSON("screens/failure-cells.json", "cells", "Parsed cell/style summary for failure screen", cellSummary)
		}
	}
	if beforePlain != "" && failPlain != "" {
		diff := computeLineDiff(beforePlain, failPlain, limits.MaxDiffBytes)
		_ = writer.writeText("screens/diff.txt", "diff", "Line diff between before and failure screens", diff)
	}

	// 3. Allowlisted application logs only.
	var jenktuiLogTail string
	if req.Session != nil {
		if tail, err := req.Session.LogTail(limits.MaxLogLines); err == nil {
			jenktuiLogTail = tail
			cleanTail, _ := san.SanitizeANSI(tail)
			bounded, _ := san.BoundBytes([]byte(cleanTail), limits.MaxLogBytes)
			_ = writer.writeANSI("logs/jenktui.log", "log", "Allowlisted tail of jenktui.log", string(bounded))
		} else {
			manifest.Omissions = append(manifest.Omissions, BundleOmission{
				Item:   "logs/jenktui.log",
				Reason: sanitizeErrShort(san, err),
			})
		}
		// Check for any other files in logs dir: export only allowlisted ones.
		logsDir := filepath.Join(req.Session.HomeDir(), ".local", "share", "JenkTui", "logs")
		if entries, err := os.ReadDir(logsDir); err == nil {
			for _, e := range entries {
				if e.IsDir() {
					continue
				}
				name := e.Name()
				if strings.EqualFold(name, "jenktui.log") {
					continue // already collected via LogTail
				}
				if !IsAllowlistedLog(name) {
					manifest.Omissions = append(manifest.Omissions, BundleOmission{
						Item:   "logs/" + san.SanitizeFilename(name),
						Reason: "not in log allowlist",
					})
					continue
				}
				raw, readErr := os.ReadFile(filepath.Join(logsDir, name))
				if readErr != nil {
					manifest.CollectionErrors = append(manifest.CollectionErrors, fmt.Sprintf("read log %s: %s", san.SanitizeFilename(name), sanitizeErrShort(san, readErr)))
					continue
				}
				tail := tailLines(string(raw), limits.MaxLogLines)
				clean, _ := san.SanitizeANSI(tail)
				bounded, _ := san.BoundBytes([]byte(clean), limits.MaxLogBytes)
				safeName := san.SanitizeFilename(name)
				_ = writer.writeANSI("logs/"+safeName, "log", "Allowlisted tail of "+safeName, string(bounded))
			}
		}
	}

	// 4. Read-only DB observations (NEVER copy whole runs.db into failure bundle).
	if req.Session != nil {
		obs := collectDBObservations(colCtx, req.Session.DBPath(), limits.MaxDBRows, san)
		_ = writer.writeJSON("db/observations.json", "db", "Read-only row counts and bounded sample rows for allowlisted tables", obs)
		manifest.Omissions = append(manifest.Omissions, BundleOmission{
			Item:   "runs.db",
			Reason: "whole database excluded; read-only observations exported in db/observations.json",
		})
	}

	// 5. Jenkins job/build/queue state and bounded console excerpts.
	var jenState jenkinsStateSnapshot
	if req.Session != nil {
		jobPaths := inferJenkinsJobPaths(req.JenkinsJobPaths, events, origErrStr)
		jenState = collectJenkinsState(colCtx, req.Session, jobPaths, limits.MaxConsoleBytes, san)
		_ = writer.writeJSON("jenkins/state.json", "jenkins", "Jenkins summary, queue, job/build state, and bounded console excerpts", jenState)
		if len(jenState.Errors) > 0 {
			manifest.CollectionErrors = append(manifest.CollectionErrors, jenState.Errors...)
		}
	}

	// 6. Resource health diagnostics.
	health := collectResourceHealth(colCtx, req.Session, req.DoctorReport, req.DoctorErr, san)
	_ = writer.writeJSON("diagnostics/health.json", "diagnostics", "Resource health and doctor check summary", health)

	// 7. Standard explicit exclusions for fresh-agent clarity.
	manifest.Omissions = append(manifest.Omissions,
		BundleOmission{Item: "server.json", Reason: "excluded: contains credentials"},
		BundleOmission{Item: "environment", Reason: "excluded: raw environment dumps are not exported"},
	)

	// 8. Classify failure using all observable signals collected before teardown.
	manifest.Classification = ClassifyFailure(ClassificationInput{
		OriginalError: origErrStr,
		DoctorReport:  req.DoctorReport,
		DoctorErr:     req.DoctorErr,
		LogTail:       jenktuiLogTail,
		Events:        events,
		JenkinsState:  jenState,
	})

	finishedAt := time.Now().UTC()
	manifest.Timing.BundleFinishedAt = finishedAt.Format(time.RFC3339Nano)
	manifest.Timing.CollectionMS = max(0, finishedAt.Sub(colStart).Milliseconds())

	if err := writeFailureBundle(req.BundleDir, manifest, san); err != nil {
		return manifest, err
	}
	return sanitizeManifest(san, manifest), nil
}

// selectBundleSteps chooses the last passing step and the failing step from
// events recorded up to cutoffSeq (zero means no cutoff). Only attribute a
// failure to an event when its error appears in the returned error chain.
func selectBundleSteps(events []driver.RecordedEvent, cutoffSeq int, originalErr error) (lastPassing, failed int) {
	lastPassing, failed = -1, -1
	for i, ev := range slices.Backward(events) {
		if cutoffSeq != 0 && ev.Seq > cutoffSeq {
			continue
		}
		switch ev.Outcome {
		case driver.OutcomeOK:
			if lastPassing < 0 {
				lastPassing = i
			}
		case driver.OutcomeSkipped:
		default:
			if failed < 0 && ev.Error != "" && errorChainContains(originalErr, ev.Error) {
				failed = i
			}
		}
		if lastPassing >= 0 && failed >= 0 {
			break
		}
	}
	return lastPassing, failed
}

func errorChainContains(err error, message string) bool {
	for err != nil {
		if err.Error() == message {
			return true
		}
		if joined, ok := err.(interface{ Unwrap() []error }); ok {
			return slices.ContainsFunc(joined.Unwrap(), func(e error) bool {
				return errorChainContains(e, message)
			})
		}
		err = errors.Unwrap(err)
	}
	return false
}

func sanitizeManifest(san *Sanitizer, m FailureBundleManifest) FailureBundleManifest {
	m.BundleID, _ = san.SanitizeText(m.BundleID)
	m.Status, _ = san.SanitizeText(m.Status)

	m.Classification.Confidence, _ = san.SanitizeText(m.Classification.Confidence)
	m.Classification.Summary, _ = san.SanitizeText(m.Classification.Summary)
	m.Classification.Signals = sanitizeSlice(san, m.Classification.Signals)

	m.Scenario.ID, _ = san.SanitizeText(m.Scenario.ID)
	m.Scenario.RecipeID, _ = san.SanitizeText(m.Scenario.RecipeID)
	m.Scenario.Suite, _ = san.SanitizeText(m.Scenario.Suite)
	m.Scenario.Description, _ = san.SanitizeText(m.Scenario.Description)

	m.Revision.GitCommit, _ = san.SanitizeText(m.Revision.GitCommit)
	m.Revision.GitDescribe, _ = san.SanitizeText(m.Revision.GitDescribe)
	m.Revision.GoVersion, _ = san.SanitizeText(m.Revision.GoVersion)
	m.Revision.BinaryName, _ = san.SanitizeText(m.Revision.BinaryName)
	m.Revision.BinarySHA, _ = san.SanitizeText(m.Revision.BinarySHA)

	m.Invocation.SuiteRunID, _ = san.SanitizeText(m.Invocation.SuiteRunID)
	m.Invocation.ScenarioRunID, _ = san.SanitizeText(m.Invocation.ScenarioRunID)
	m.Invocation.CommandArgs = sanitizeSlice(san, m.Invocation.CommandArgs)

	m.Environment.JenkinsURL, _ = san.SanitizeText(m.Environment.JenkinsURL)
	m.Environment.JenkinsVersion, _ = san.SanitizeText(m.Environment.JenkinsVersion)
	m.Environment.FixtureVersion, _ = san.SanitizeText(m.Environment.FixtureVersion)
	m.Environment.InstanceID, _ = san.SanitizeText(m.Environment.InstanceID)
	m.Environment.ContainerName, _ = san.SanitizeText(m.Environment.ContainerName)
	m.Environment.VolumeName, _ = san.SanitizeText(m.Environment.VolumeName)
	m.Environment.Image, _ = san.SanitizeText(m.Environment.Image)
	m.Environment.OS, _ = san.SanitizeText(m.Environment.OS)
	m.Environment.Arch, _ = san.SanitizeText(m.Environment.Arch)
	m.Environment.StartupFacts = m.Environment.sanitized(san)

	m.Terminal.Term, _ = san.SanitizeText(m.Terminal.Term)
	m.Terminal.ColorTerm, _ = san.SanitizeText(m.Terminal.ColorTerm)

	if m.LastPassingStep != nil {
		cp := *m.LastPassingStep
		cp.Kind, _ = san.SanitizeText(cp.Kind)
		cp.Name, _ = san.SanitizeText(cp.Name)
		cp.Detail, _ = san.SanitizeText(cp.Detail)
		cp.Expected, _ = san.SanitizeText(cp.Expected)
		cp.Actual, _ = san.SanitizeText(cp.Actual)
		m.LastPassingStep = &cp
	}
	if m.FailedStep != nil {
		cp := *m.FailedStep
		cp.Kind, _ = san.SanitizeText(cp.Kind)
		cp.Name, _ = san.SanitizeText(cp.Name)
		cp.Detail, _ = san.SanitizeText(cp.Detail)
		cp.Expected, _ = san.SanitizeText(cp.Expected)
		cp.Actual, _ = san.SanitizeText(cp.Actual)
		m.FailedStep = &cp
	}

	m.Expected, _ = san.SanitizeText(m.Expected)
	m.Actual, _ = san.SanitizeText(m.Actual)
	m.OriginalError, _ = san.SanitizeText(m.OriginalError)
	m.CollectionErrors = sanitizeSlice(san, m.CollectionErrors)

	if len(m.Omissions) > 0 {
		om := make([]BundleOmission, len(m.Omissions))
		for i, o := range m.Omissions {
			om[i].Item, _ = san.SanitizeText(o.Item)
			om[i].Reason, _ = san.SanitizeText(o.Reason)
		}
		m.Omissions = om
	}
	if len(m.Artifacts) > 0 {
		arts := make([]BundleArtifact, len(m.Artifacts))
		for i, a := range m.Artifacts {
			arts[i] = a
			arts[i].Category, _ = san.SanitizeText(a.Category)
			arts[i].Description, _ = san.SanitizeText(a.Description)
		}
		m.Artifacts = arts
	}
	return m
}

type bundleWriter struct {
	dir        string
	san        *Sanitizer
	manifest   *FailureBundleManifest
	limits     BundleSizeLimits
	totalBytes int
}

const frameHistoryPath = "screens/recent.json"

func (w *bundleWriter) writeFrameHistory(history driver.FrameHistory) error {
	if len(history.Entries) == 0 && history.DroppedFrames == 0 && history.DroppedMarkers == 0 {
		return nil
	}
	drop := func(entry driver.HistoryEntry) {
		if entry.Kind == driver.HistoryKindFrame {
			history.DroppedFrames++
		} else {
			history.DroppedMarkers++
		}
	}
	entries := make([]driver.HistoryEntry, 0, len(history.Entries))
	redacted := false
	for _, entry := range history.Entries {
		kind, kindRedacted := w.san.SanitizeText(entry.Kind)
		text, textRedacted := w.san.SanitizeANSI(entry.Text)
		redacted = redacted || kindRedacted || textRedacted
		if w.san.IsUnsafe([]byte(kind)) || w.san.IsUnsafe([]byte(text)) {
			drop(entry)
			redacted = true
			continue
		}
		entries = append(entries, driver.HistoryEntry{At: entry.At.UTC(), Kind: kind, Text: text})
	}
	history.Entries = entries

	// Account for JSON escaping as well as payload bytes. Drop whole oldest
	// entries instead of letting the generic writer truncate structured data.
	const maxHistoryArtifactBytes = 128 << 10
	budget := min(maxHistoryArtifactBytes, w.limits.MaxArtifactBytes, w.limits.MaxTotalBytes-w.totalBytes)
	for {
		data, err := json.Marshal(history)
		if err != nil {
			return err
		}
		if len(data)+1 <= budget {
			return w.writeRaw(frameHistoryPath, "screen", "Ordered recent terminal frames and key/assertion markers", append(data, '\n'), redacted)
		}
		if len(history.Entries) == 0 {
			w.manifest.Omissions = append(w.manifest.Omissions, BundleOmission{Item: frameHistoryPath, Reason: "frame history size limit reached"})
			return nil
		}
		drop(history.Entries[0])
		history.Entries = history.Entries[1:]
	}
}

func (w *bundleWriter) writeJSON(rel, category, desc string, v any) error {
	cleanVal, redacted := w.san.SanitizeJSONValue(v)
	data, err := json.MarshalIndent(cleanVal, "", "  ")
	if err != nil {
		return err
	}
	data = append(data, '\n')
	return w.writeRaw(rel, category, desc, data, redacted)
}

func (w *bundleWriter) writeText(rel, category, desc, raw string) error {
	clean, redacted := w.san.SanitizeText(raw)
	return w.writeRaw(rel, category, desc, []byte(clean), redacted)
}

func (w *bundleWriter) writeANSI(rel, category, desc, raw string) error {
	clean, redacted := w.san.SanitizeANSI(raw)
	return w.writeRaw(rel, category, desc, []byte(clean), redacted)
}

func (w *bundleWriter) writeRaw(rel, category, desc string, data []byte, redacted bool) error {
	if err := validateArtifactRelPath(rel); err != nil {
		w.manifest.Omissions = append(w.manifest.Omissions, BundleOmission{Item: rel, Reason: "unsafe artifact path"})
		return err
	}
	if w.san.IsUnsafe(data) {
		w.manifest.Omissions = append(w.manifest.Omissions, BundleOmission{
			Item:   rel,
			Reason: "unsafe output detected after sanitization; omitted",
		})
		return nil
	}
	bounded, truncated := w.san.BoundBytes(data, w.limits.MaxArtifactBytes)
	if w.totalBytes+len(bounded) > w.limits.MaxTotalBytes {
		remaining := w.limits.MaxTotalBytes - w.totalBytes
		if remaining <= 128 {
			w.manifest.Omissions = append(w.manifest.Omissions, BundleOmission{
				Item:   rel,
				Reason: "total bundle size limit reached",
			})
			return nil
		}
		bounded, _ = w.san.BoundBytes(bounded, remaining)
		truncated = true
	}
	// Re-check after truncation (defense in depth).
	if w.san.IsUnsafe(bounded) {
		w.manifest.Omissions = append(w.manifest.Omissions, BundleOmission{
			Item:   rel,
			Reason: "unsafe output detected after truncation; omitted",
		})
		return nil
	}

	fullPath := filepath.Join(w.dir, filepath.FromSlash(rel))
	if err := os.MkdirAll(filepath.Dir(fullPath), bundleDirMode); err != nil {
		return err
	}
	if err := os.WriteFile(fullPath, bounded, bundleFileMode); err != nil {
		return err
	}
	w.totalBytes += len(bounded)
	sum := sha256.Sum256(bounded)
	w.manifest.Artifacts = append(w.manifest.Artifacts, BundleArtifact{
		Path:        rel,
		Category:    category,
		SizeBytes:   int64(len(bounded)),
		Truncated:   truncated,
		Redacted:    redacted,
		SHA256:      hex.EncodeToString(sum[:8]),
		Description: desc,
	})
	return nil
}

func collectRevisionInfo(ctx context.Context, repoRoot, binPath string) BundleRevisionInfo {
	rev := BundleRevisionInfo{
		GoVersion: runtime.Version(),
	}
	if repoRoot != "" {
		if out, err := exec.CommandContext(ctx, "git", "-C", repoRoot, "rev-parse", "--short", "HEAD").Output(); err == nil {
			rev.GitCommit = strings.TrimSpace(string(out))
		}
		if out, err := exec.CommandContext(ctx, "git", "-C", repoRoot, "describe", "--always", "--dirty").Output(); err == nil {
			rev.GitDescribe = strings.TrimSpace(string(out))
		}
	}
	if binPath != "" {
		rev.BinaryName = filepath.Base(binPath)
		if data, err := os.ReadFile(binPath); err == nil && len(data) <= 128*1024*1024 {
			sum := sha256.Sum256(data)
			rev.BinarySHA = hex.EncodeToString(sum[:8])
		}
	}
	return rev
}

func buildFrameCellSummary(ansiScreen string, maxRows int, san *Sanitizer) frameCellSummary {
	frame := driver.ParseFrame(ansiScreen)
	w, h := frame.Width(), frame.Height()
	summary := frameCellSummary{
		Width:     w,
		Height:    h,
		TotalRows: h,
	}
	cleanFooter, _ := san.SanitizeText(strings.TrimSpace(driver.FooterRow(ansiScreen)))
	summary.FooterRow = cleanFooter

	if maxRows <= 0 {
		maxRows = 80
	}
	for r := range h {
		rowText := strings.TrimRight(frame.RowText(r), " ")
		if strings.TrimSpace(rowText) == "" {
			continue
		}
		var hasBG, hasReverse, hasBold bool
		var firstFG, firstBG string
		for c := range w {
			cell, ok := frame.Cell(r, c)
			if !ok {
				continue
			}
			if !cell.Style.BG.IsDefault() {
				hasBG = true
				if firstBG == "" {
					firstBG = cell.Style.BG.String()
				}
			}
			if !cell.Style.FG.IsDefault() && firstFG == "" {
				firstFG = cell.Style.FG.String()
			}
			if cell.Style.Emphasis.Has(driver.EmphasisReverse) {
				hasReverse = true
			}
			if cell.Style.Emphasis.Has(driver.EmphasisBold) {
				hasBold = true
			}
		}
		if len(summary.StyledRows) >= maxRows {
			summary.Truncated = true
			break
		}
		cleanRow, _ := san.SanitizeText(rowText)
		summary.StyledRows = append(summary.StyledRows, styledRowEntry{
			Row:        r,
			Text:       cleanRow,
			HasBG:      hasBG,
			HasReverse: hasReverse,
			HasBold:    hasBold,
			FirstFG:    firstFG,
			FirstBG:    firstBG,
		})
	}
	return summary
}

func computeLineDiff(before, after string, maxBytes int) string {
	bLines := strings.Split(strings.TrimRight(before, "\n"), "\n")
	aLines := strings.Split(strings.TrimRight(after, "\n"), "\n")
	var buf strings.Builder
	buf.WriteString("--- before.txt\n+++ failure.txt\n")
	maxLen := max(len(bLines), len(aLines))
	changes := 0
	for i := range maxLen {
		var bl, al string
		hasB, hasA := i < len(bLines), i < len(aLines)
		if hasB {
			bl = bLines[i]
		}
		if hasA {
			al = aLines[i]
		}
		if hasB && hasA && bl == al {
			continue
		}
		changes++
		if hasB {
			fmt.Fprintf(&buf, "-L%d: %s\n", i+1, bl)
		}
		if hasA {
			fmt.Fprintf(&buf, "+L%d: %s\n", i+1, al)
		}
		if buf.Len() >= maxBytes {
			buf.WriteString("...[DIFF TRUNCATED]\n")
			break
		}
	}
	if changes == 0 {
		buf.WriteString("(no differences)\n")
	}
	return buf.String()
}

func collectDBObservations(ctx context.Context, dbPath string, maxRows int, san *Sanitizer) dbObservations {
	if _, err := os.Stat(dbPath); err != nil {
		return dbObservations{Available: false, Note: "runs.db not present"}
	}
	uri := &url.URL{
		Scheme:   "file",
		Path:     filepath.ToSlash(dbPath),
		RawQuery: "mode=ro",
	}
	db, err := sql.Open("sqlite", uri.String())
	if err != nil {
		return dbObservations{Available: false, Note: sanitizeErrShort(san, err)}
	}
	defer db.Close()

	obs := dbObservations{Available: true}
	for _, table := range AllowlistedDBTables {
		tObs := dbTableObservation{Table: table}
		var exists int
		if err := db.QueryRowContext(ctx, "SELECT count(*) FROM sqlite_master WHERE type='table' AND name=?", table).Scan(&exists); err != nil {
			tObs.Error = sanitizeErrShort(san, err)
			obs.Tables = append(obs.Tables, tObs)
			continue
		}
		if exists == 0 {
			obs.Tables = append(obs.Tables, tObs)
			continue
		}
		tObs.Exists = true
		if err := db.QueryRowContext(ctx, "SELECT count(*) FROM "+table).Scan(&tObs.RowCount); err != nil {
			tObs.Error = sanitizeErrShort(san, err)
			obs.Tables = append(obs.Tables, tObs)
			continue
		}
		rows, err := db.QueryContext(ctx, fmt.Sprintf("SELECT * FROM %s LIMIT %d", table, maxRows+1))
		if err != nil {
			tObs.Error = sanitizeErrShort(san, err)
			obs.Tables = append(obs.Tables, tObs)
			continue
		}
		func() {
			defer rows.Close()
			cols, _ := rows.Columns()
			tObs.Columns = cols
			for rows.Next() {
				if len(tObs.Sample) >= maxRows {
					tObs.Truncated = true
					break
				}
				vals := make([]any, len(cols))
				ptrs := make([]any, len(cols))
				for i := range vals {
					ptrs[i] = &vals[i]
				}
				if scanErr := rows.Scan(ptrs...); scanErr != nil {
					tObs.Error = sanitizeErrShort(san, scanErr)
					break
				}
				rowMap := make(map[string]any, len(cols))
				for i, col := range cols {
					if isSensitiveKey(col) {
						rowMap[col] = "[REDACTED]"
						continue
					}
					switch v := vals[i].(type) {
					case []byte:
						clean, _ := san.SanitizeText(string(v))
						rowMap[col] = clean
					case string:
						clean, _ := san.SanitizeText(v)
						rowMap[col] = clean
					default:
						rowMap[col] = v
					}
				}
				tObs.Sample = append(tObs.Sample, rowMap)
			}
			if rowsErr := rows.Err(); rowsErr != nil && tObs.Error == "" {
				tObs.Error = sanitizeErrShort(san, rowsErr)
			}
		}()
		obs.Tables = append(obs.Tables, tObs)
	}
	return obs
}

var jobPathInTextRe = regexp.MustCompile(`/job/[A-Za-z0-9._/-]+`)

func inferJenkinsJobPaths(explicit []string, events []driver.RecordedEvent, origErr string) []string {
	seen := make(map[string]bool)
	var out []string
	add := func(p string) {
		p = strings.TrimSpace(p)
		p = strings.TrimSuffix(p, "/api/json")
		p = strings.TrimSuffix(p, "/consoleText")
		p = strings.TrimRight(p, "/")
		if p == "" || !strings.HasPrefix(p, "/job/") || seen[p] {
			return
		}
		seen[p] = true
		out = append(out, p)
	}
	for _, p := range explicit {
		add(p)
	}
	for _, ev := range events {
		for _, m := range jobPathInTextRe.FindAllString(ev.Target+" "+ev.Error, -1) {
			add(m)
		}
	}
	for _, m := range jobPathInTextRe.FindAllString(origErr, -1) {
		add(m)
	}
	// Default smoke fixture paths so missing fixtures are always visible.
	add("/job/DevTeam/job/Frontend/job/mobile-app")
	add("/job/QA/job/smoke-tests")
	return out
}

func collectJenkinsState(ctx context.Context, sess DriverSession, jobPaths []string, maxConsoleBytes int, san *Sanitizer) jenkinsStateSnapshot {
	snap := jenkinsStateSnapshot{}
	summaryBody, err := sess.Jenkins(ctx, "/api/json?tree=mode,nodeDescription,numExecutors,quietingDown,useSecurity,jobs[name,url,color,_class]")
	if err != nil {
		snap.Errors = append(snap.Errors, "jenkins summary: "+sanitizeErrShort(san, err))
	} else {
		snap.Available = true
		var parsed any
		if json.Unmarshal(summaryBody, &parsed) == nil {
			snap.Summary = parsed
		}
	}

	queueBody, err := sess.Jenkins(ctx, "/queue/api/json?tree=items[id,blocked,buildable,stuck,why,task[name,url]]")
	if err != nil {
		snap.Errors = append(snap.Errors, "jenkins queue: "+sanitizeErrShort(san, err))
	} else {
		snap.Available = true
		var parsed any
		if json.Unmarshal(queueBody, &parsed) == nil {
			snap.Queue = parsed
		}
	}

	for _, jp := range jobPaths {
		js := jenkinsJobSnapshot{Path: jp}
		body, err := sess.Jenkins(ctx, jp+"/api/json?tree=name,url,color,inQueue,lastBuild[number,result,building,duration,timestamp]")
		if err != nil {
			js.Error = sanitizeErrShort(san, err)
			if strings.Contains(err.Error(), "HTTP 404") {
				js.HTTPStatus = 404
			}
			snap.Jobs = append(snap.Jobs, js)
			continue
		}
		js.HTTPStatus = 200
		snap.Available = true
		var parsed any
		if json.Unmarshal(body, &parsed) == nil {
			js.State = parsed
		}
		// Fetch bounded console excerpt for last build when available.
		if m, ok := parsed.(map[string]any); ok {
			if lb, ok := m["lastBuild"].(map[string]any); ok {
				if num, ok := lb["number"].(float64); ok && num > 0 {
					consolePath := fmt.Sprintf("%s/%d/consoleText", jp, int(num))
					if cBody, cErr := sess.Jenkins(ctx, consolePath); cErr == nil {
						clean, _ := san.SanitizeANSI(string(cBody))
						bounded, trunc := tailBytes(san, []byte(clean), maxConsoleBytes)
						js.ConsoleTail = string(bounded)
						js.ConsoleTrunc = trunc
					}
				}
			}
		}
		snap.Jobs = append(snap.Jobs, js)
	}
	return snap
}

func collectResourceHealth(ctx context.Context, sess DriverSession, doc *driver.DoctorReport, docErr error, san *Sanitizer) resourceHealthSnapshot {
	h := resourceHealthSnapshot{
		OS:        runtime.GOOS,
		Arch:      runtime.GOARCH,
		GoVersion: runtime.Version(),
		NumCPU:    runtime.NumCPU(),
	}
	if sess != nil {
		if pid, err := sess.PanePID(ctx); err == nil {
			h.PanePID = pid
		}
		var st syscall.Statfs_t
		if err := syscall.Statfs(sess.EvidenceDir(), &st); err == nil {
			h.FreeDiskBytes = st.Bavail * uint64(st.Bsize)
		}
	}
	if doc != nil {
		h.DoctorFailed = doc.Failed()
		h.DoctorChecks = slices.Clone(doc.Checks)
	}
	if docErr != nil {
		h.DoctorError = sanitizeErrShort(san, docErr)
	}
	return h
}

func tailLines(s string, maxLines int) string {
	if maxLines <= 0 {
		return s
	}
	lines := strings.SplitAfter(s, "\n")
	if len(lines) > 0 && lines[len(lines)-1] == "" {
		lines = lines[:len(lines)-1]
	}
	if len(lines) <= maxLines {
		return s
	}
	return "...[LINES TRUNCATED]\n" + strings.Join(lines[len(lines)-maxLines:], "")
}

func tailBytes(san *Sanitizer, data []byte, maxBytes int) ([]byte, bool) {
	if maxBytes <= 0 || len(data) <= maxBytes {
		return data, false
	}
	const marker = "...[CONSOLE TAIL TRUNCATED]\n"
	if maxBytes <= len(marker) {
		return san.BoundBytes(data[len(data)-maxBytes:], maxBytes)
	}
	start := len(data) - (maxBytes - len(marker))
	for start < len(data)-1 && data[start] != '\n' {
		start++
	}
	if start < len(data) && data[start] == '\n' {
		start++
	}
	out := make([]byte, 0, len(marker)+len(data)-start)
	out = append(out, marker...)
	out = append(out, data[start:]...)
	return out, true
}

func sanitizeSlice(san *Sanitizer, items []string) []string {
	if len(items) == 0 {
		return nil
	}
	out := make([]string, len(items))
	for i, item := range items {
		out[i], _ = san.SanitizeText(item)
	}
	return out
}

func sanitizeErrShort(san *Sanitizer, err error) string {
	if err == nil {
		return ""
	}
	s, _ := san.SanitizeText(err.Error())
	if len(s) > 512 {
		s = s[:512] + "..."
	}
	return s
}

func firstNonEmpty(vals ...string) string {
	for _, v := range vals {
		if strings.TrimSpace(v) != "" {
			return v
		}
	}
	return ""
}
