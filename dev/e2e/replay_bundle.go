package main

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"net/url"
	"os"
	"regexp"
	"strconv"
	"strings"
	"unicode/utf8"

	"github.com/atm1020/jenktui/dev/driver"
)

const replayMarker = "replay-v1:"

// Only the checked-in recipe supplies executable operations. These descriptors
// validate the recorder trace; neither assertion summaries nor action text
// from the bundle are interpreted as instructions.
type replayTrace struct {
	kind                driver.EventKind
	name, target, input string
	sensitive           bool
}

func (t replayTrace) matches(e driver.RecordedEvent) bool {
	return e.Kind == t.kind && e.Name == t.name && e.Target == t.target && e.Input == t.input && e.Sensitive == t.sensitive
}

type replayStepSpec struct {
	id           string
	precondition bool
	trace        []replayTrace
}

type replayPlan struct {
	terminal BundleTerminalInfo
	fixture  string
	failure  replayFailure
}

type replayFailure struct {
	step    string
	seq     int
	outcome driver.EventOutcome
	signal  string
}

// replayInputError carries only fixed diagnostics and trusted step IDs. The
// bundle can contain arbitrary strings even in fields marked as sanitized.
type replayInputError struct{ step, reason string }

func (e *replayInputError) Error() string { return e.step + ": " + e.reason }

func replayReject(step, reason string) error { return &replayInputError{step, reason} }

func loadReplayPlan(dir string, scenario Scenario, steps []replayStepSpec) (replayPlan, error) {
	root, err := os.OpenRoot(dir)
	if err != nil {
		return replayPlan{}, replayReject("bundle", "cannot open bundle directory")
	}
	defer root.Close()
	manifest, err := readReplayFile(root, bundleManifestFile)
	var m FailureBundleManifest
	if err != nil || decodeReplayJSON(manifest, &m) != nil || m.Validate() != nil {
		return replayPlan{}, replayReject("manifest", "missing or invalid v1 failure manifest")
	}
	if m.Status != "failed" || m.Scenario.ID != scenario.ID || m.Scenario.Suite != scenario.Suite ||
		m.Scenario.SeedProfile != scenario.SeedProfile || m.Environment.SeedProfile != scenario.SeedProfile {
		return replayPlan{}, replayReject("scenario", "unsupported scenario, status, suite or seed profile")
	}
	if !replayLoopback(m.Environment.JenkinsURL) {
		return replayPlan{}, replayReject("environment", "original target must be a disposable loopback HTTP endpoint")
	}
	fixture := replayFixtureDigest(m.Environment.FixtureVersion)
	if fixture == "" {
		return replayPlan{}, replayReject("fixture", "missing fixture digest")
	}
	t := m.Terminal
	if t.Cols < 80 || t.Cols > 300 || t.Rows < 24 || t.Rows > 100 || t.SecondServer || t.HasEditor ||
		t.Term != "xterm-256color" || t.ColorTerm != "truecolor" {
		return replayPlan{}, replayReject("terminal", "unsupported terminal configuration")
	}
	data, err := readReplayEvents(root, m.Artifacts)
	if err != nil {
		return replayPlan{}, err
	}
	var events []driver.RecordedEvent
	if len(data) > 0 && data[0] == '"' {
		// v1's sanitizer may wrap the event array in a JSON string.
		var encoded string
		if decodeReplayJSON(data, &encoded) != nil {
			return replayPlan{}, replayReject("events", "invalid event encoding")
		}
		data = []byte(encoded)
	}
	if decodeReplayJSON(data, &events) != nil {
		return replayPlan{}, replayReject("events", "invalid event array")
	}
	failure, err := validateReplayTrace(events, steps, m.FailedStep)
	return replayPlan{terminal: t, fixture: fixture, failure: failure}, err
}

var fixtureDigestPattern = regexp.MustCompile(`^[a-f0-9]{64}$`)

func replayFixtureDigest(version string) string {
	fields := strings.Fields(version)
	if len(fields) > 0 {
		digest, ok := strings.CutPrefix(fields[len(fields)-1], "sha256:")
		if ok && fixtureDigestPattern.MatchString(digest) {
			return digest
		}
	}
	return ""
}

func replayLoopback(raw string) bool {
	u, err := url.Parse(raw)
	if err != nil || u.Hostname() != "127.0.0.1" || u.Scheme != "http" {
		return false
	}
	port, err := strconv.Atoi(u.Port())
	return err == nil && port >= 1024 && port <= 65535 && !protectedDevPorts[port] &&
		raw == fmt.Sprintf("http://127.0.0.1:%d", port)
}

func readReplayEvents(root *os.Root, artifacts []BundleArtifact) ([]byte, error) {
	limits := DefaultBundleSizeLimits()
	paths := make(map[string]bool, len(artifacts))
	var size int64
	var entry BundleArtifact
	for _, a := range artifacts {
		if !fs.ValidPath(a.Path) || a.Path == "." || strings.ContainsAny(a.Path, "\\:\x00") || paths[a.Path] ||
			a.SizeBytes < 0 || a.SizeBytes > int64(limits.MaxArtifactBytes) {
			return nil, replayReject("manifest", "invalid artifact index")
		}
		paths[a.Path] = true
		size += a.SizeBytes
		if size > int64(limits.MaxTotalBytes) {
			return nil, replayReject("manifest", "artifact index exceeds bundle limit")
		}
		if a.Path == bundleEventsFile {
			entry = a
		}
	}
	if entry.Path == "" || entry.Category != "replay" || entry.Truncated {
		return nil, replayReject("events", "missing or truncated event artifact")
	}
	data, err := readReplayFile(root, bundleEventsFile)
	digest := sha256.Sum256(data)
	if err != nil || int64(len(data)) != entry.SizeBytes || entry.SHA256 != hex.EncodeToString(digest[:8]) {
		return nil, replayReject("events", "missing event file or integrity mismatch")
	}
	return bytes.TrimSpace(data), nil
}

// readReplayFile is only called with fixed top-level filenames. The root
// confines path resolution; nonblocking open prevents a swapped FIFO hanging
// the reader, and SameFile detects replacement between stat and open.
func readReplayFile(root *os.Root, name string) ([]byte, error) {
	limit := int64(DefaultBundleSizeLimits().MaxArtifactBytes)
	info, err := root.Lstat(name)
	if err != nil || !info.Mode().IsRegular() || info.Size() > limit {
		return nil, errors.New("not a bounded regular file")
	}
	f, err := root.OpenFile(name, replayReadFlags, 0)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	opened, err := f.Stat()
	if err != nil || !os.SameFile(info, opened) || !opened.Mode().IsRegular() {
		return nil, errors.New("file changed during open")
	}
	data, err := io.ReadAll(io.LimitReader(f, limit+1))
	if int64(len(data)) > limit {
		return nil, errors.New("file exceeds size limit")
	}
	return data, err
}

func decodeReplayJSON(data []byte, dst any) error {
	if !utf8.Valid(data) {
		return errors.New("invalid UTF-8")
	}
	dec := json.NewDecoder(bytes.NewReader(data))
	dec.DisallowUnknownFields()
	if err := dec.Decode(dst); err != nil {
		return err
	}
	if dec.Decode(new(any)) != io.EOF {
		return errors.New("trailing JSON data")
	}
	return nil
}

func validateReplayTrace(events []driver.RecordedEvent, steps []replayStepSpec, failed *BundleStepRef) (replayFailure, error) {
	if failed == nil || len(events) == 0 || len(events) > DefaultBundleSizeLimits().MaxEvents {
		return replayFailure{}, replayReject("events", "missing complete trace and original failure reference")
	}
	for i, e := range events {
		if e.Seq != i+1 {
			return replayFailure{}, replayReject("events", "event sequence has gaps or is out of order")
		}
	}
	var failure replayFailure
	pos := 0
	for _, step := range steps {
		if failure.step != "" {
			break
		}
		complete := true
		start := pos
		for _, child := range step.trace {
			if pos == len(events) || !child.matches(events[pos]) {
				complete = false
				break
			}
			outcome := events[pos].Outcome
			pos++
			if outcome != driver.OutcomeOK {
				complete = false
				if !validReplayFailure(outcome) {
					return replayFailure{}, replayReject(step.id, "invalid observation outcome")
				}
				break
			}
		}
		marker := replayTrace{kind: driver.EventAssert, name: replayMarker + step.id}
		if pos == len(events) || !marker.matches(events[pos]) {
			return replayFailure{}, replayReject(step.id, "missing step marker or unexpected action/observation")
		}
		e := events[pos]
		pos++
		if e.Outcome == driver.OutcomeOK {
			if !complete || e.Actual != "" || e.Error != "" {
				return replayFailure{}, replayReject(step.id, "passing step lacks its required observations")
			}
			continue
		}
		if (!step.precondition && (start == pos-1 || events[pos-2].Outcome != e.Outcome)) ||
			!validReplayFailure(e.Outcome) || e.Error == "" || !validReplaySignal(e.Actual) ||
			failed.Seq != e.Seq || failed.Name != e.Name || failed.Kind != string(e.Kind) {
			return replayFailure{}, replayReject(step.id, "failure marker does not match the manifest")
		}
		failure = replayFailure{step: step.id, seq: e.Seq, outcome: e.Outcome, signal: e.Actual}
	}
	if failure.step == "" {
		return replayFailure{}, replayReject("events", "no supported failed step in trace")
	}
	// The shared runner may collect these after the failing step. Neither is
	// replayed and no other action or check may occur beyond the boundary.
	tail := []replayTrace{{kind: driver.EventSnap, name: "snap", target: "after"}, {kind: driver.EventPrecondition, name: "doctor", target: "after"}}
	for _, e := range events[pos:] {
		for len(tail) > 0 && !tail[0].matches(e) {
			tail = tail[1:]
		}
		if len(tail) == 0 || (e.Outcome != driver.OutcomeOK && !validReplayFailure(e.Outcome)) {
			return replayFailure{}, replayReject(failure.step, "unexpected event after failure")
		}
		tail = tail[1:]
	}
	return failure, nil
}

func validReplaySignal(signal string) bool {
	return signal == "mismatch" || signal == "region" || signal == "error"
}

func validReplayFailure(outcome driver.EventOutcome) bool {
	return outcome == driver.OutcomeFailed || outcome == driver.OutcomeTimeout || outcome == driver.OutcomeDead
}
