package main

import (
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"

	"github.com/atm1020/jenktui/dev/driver"
)

func inspectRecordedEvent(spec driver.CheckSpec) driver.RecordedEvent {
	return driver.RecordedEvent{
		Seq: 9, Kind: driver.EventAssert, Name: "assert", Target: spec.Region.String(), Expected: spec.Summary(),
		Actual: "wrong item highlighted", Outcome: driver.OutcomeFailed,
	}
}

func inspectEventsJSON(t *testing.T, events ...driver.RecordedEvent) string {
	t.Helper()
	data, err := json.Marshal(events)
	if err != nil {
		t.Fatal(err)
	}
	return string(data)
}

func TestInspectReevaluatesRecordedPicker(t *testing.T) {
	font := driver.IndexedColor(222)
	spec := driver.CheckSpec{Region: driver.DialogRegion("Favorites"), Clauses: []driver.Clause{
		driver.Present("beta"), driver.AbsentRegex(regexp.MustCompile(`^obsolete`)),
		driver.Selected("界alpha"), driver.AtColumn("界alpha", 2), driver.HasStyle("界alpha", driver.StyleMatcher{FG: &font, Emphasis: driver.EmphasisBold}),
	}}
	marker := filepath.Join(t.TempDir(), "not-created")
	action := driver.RecordedEvent{Seq: 5, Kind: driver.EventAction, Name: "keys", Input: "$(touch " + marker + ")", Outcome: driver.OutcomeOK}
	// Match the existing collector: the typed slice is marshaled and then
	// encoded as a single string by bundleWriter.writeJSON.
	negative := inspectRecordedEvent(driver.CheckSpec{Region: spec.Region, Clauses: []driver.Clause{driver.Absent("beta")}})
	negative.Seq = 10
	wrapped, err := json.Marshal(inspectEventsJSON(t, action, inspectRecordedEvent(spec), negative))
	if err != nil {
		t.Fatal(err)
	}
	dir := inspectFixture(t, map[string]string{
		"events.json": string(wrapped), "screens/before.ansi": inspectPicker(0), "screens/failure.ansi": inspectPicker(1),
	}, nil)
	code, out, stderr := runInspect(t, dir, "--assertions")
	if code != 0 || !strings.Contains(out, `#9 "assert" recorded="failed"`) || strings.Contains(out, "touch") {
		t.Fatalf("list exit %d: %s\n%s", code, stderr, out)
	}
	code, out, stderr = runInspect(t, dir, "--event", "9", "--frame", "before")
	if code != 0 || !strings.Contains(out, "Frame verdict: PASS") || !strings.Contains(out, "original assertion-time frames and timing are not recorded") {
		t.Fatalf("passing frame exit %d: %s\n%s", code, stderr, out)
	}
	code, out, stderr = runInspect(t, dir, "--event", "9")
	for _, want := range []string{"Frame verdict: FAIL", `selected(\"界alpha\")`, "beta", `cell col=3 \"界\"`, "wrong item highlighted"} {
		if code != 1 || !strings.Contains(out, want) {
			t.Errorf("failing frame exit %d; missing %q: %s\n%s", code, want, stderr, out)
		}
	}
	code, out, stderr = runInspect(t, dir, "--event", "10")
	if code != 1 || !strings.Contains(out, "Frame verdict: FAIL") || !strings.Contains(out, `absent(\"beta\")`) {
		t.Fatalf("negative assertion exit %d: %s\n%s", code, stderr, out)
	}
	if _, err := os.Stat(marker); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("recorded action must not run: %v", err)
	}
}

func TestInspectMissingAssertionObservations(t *testing.T) {
	assert := inspectRecordedEvent(driver.CheckSpec{Region: driver.DialogRegion("Favorites"), Clauses: []driver.Clause{driver.NoSelection()}})
	events := inspectEventsJSON(t, assert)
	for _, tc := range []struct {
		name   string
		files  map[string]string
		mutate func(*inspectManifest)
		want   string
	}{
		{"missing events", nil, nil, "missing observation"},
		{"missing frame", map[string]string{"events.json": events}, nil, "missing observation"},
		{"plain frame", map[string]string{"events.json": events, "screens/failure.txt": "text"}, nil, "no intact styled observation"},
		{"truncated frame", map[string]string{"events.json": events, "screens/failure.ansi": "partial"}, func(m *inspectManifest) {
			for i := range m.Artifacts {
				m.Artifacts[i].Truncated = m.Artifacts[i].Path == "screens/failure.ansi"
			}
		}, "empty or truncated"},
		{"redacted frame", map[string]string{"events.json": events, "screens/failure.ansi": inspectPicker(1)}, func(m *inspectManifest) {
			for i := range m.Artifacts {
				m.Artifacts[i].Redacted = m.Artifacts[i].Path == "screens/failure.ansi"
			}
		}, "no intact styled observation"},
		{"nonterminal observation", map[string]string{"events.json": inspectEventsJSON(t, driver.RecordedEvent{
			Seq: 9, Kind: driver.EventAssert, Name: "db rows", Expected: "favorite exists", Outcome: driver.OutcomeFailed,
		})}, nil, "no recorded terminal predicate"},
		{"corrupt events", map[string]string{"events.json": `"[{broken"`}, nil, "expected a UTF-8 JSON event array"},
		{"duplicate event", map[string]string{"events.json": inspectEventsJSON(t, assert, assert)}, nil, "invalid sequence"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			dir := inspectFixture(t, tc.files, tc.mutate)
			code, out, stderr := runInspect(t, dir, "--event", "9")
			if code != 1 || strings.Contains(out, "Frame verdict:") || !strings.Contains(stderr, "no verdict:") || !strings.Contains(stderr, tc.want) {
				t.Fatalf("exit %d, want no verdict (%s): %s\n%s", code, tc.want, stderr, out)
			}
		})
	}
}

func TestRecordedCheckRoundTrip(t *testing.T) {
	rx := regexp.MustCompile(`^(it|entry)\b`)
	bg := driver.BasicColor(2)
	specs := []driver.CheckSpec{
		{Region: driver.PaneRegionRegex(rx), RegionGone: true},
		{Region: driver.DialogRegion(""), Clauses: []driver.Clause{driver.NoSelection(), driver.BorderNoteRegex(rx)}},
		{Region: driver.FooterRegion(), Clauses: []driver.Clause{driver.Absent(`quote\", absent("x")`), driver.PresentRegex(rx)}},
		{Region: driver.RectRegion(driver.Rect{X: 2, Y: 3, W: 6, H: 7}), Clauses: []driver.Clause{
			driver.ColumnsAligned(`comma,`, `), present("x"`), driver.NoClipping(), driver.NotClipped("word"),
			driver.SelectedRegex(regexp.MustCompile(`path/to/item`)), driver.Aligned("x", driver.AlignCenter, 2),
			driver.HasStyle("x", driver.StyleMatcher{RequireFG: true, BG: &bg, Emphasis: driver.EmphasisBold | driver.EmphasisUnderline, AbsentEmphasis: driver.EmphasisBlink}),
		}},
	}
	for _, want := range specs {
		got, err := recordedCheck(inspectRecordedEvent(want))
		if err != nil || got.Summary() != want.Summary() {
			t.Errorf("round trip %q: got %q, err=%v", want.Summary(), got.Summary(), err)
		}
	}
	for _, summary := range []string{
		`screen [present("ok"), absent("ok")]`, `screen [present("ok"), shell("touch marker")]`,
		`screen [present(/\Qx/), absent(/y/)]`, `screen [present("[REDACTED]")]`, `screen [no-selection, ]`,
	} {
		if _, err := recordedCheck(driver.RecordedEvent{Name: "assert", Target: "screen", Expected: summary}); err == nil {
			t.Errorf("accepted %q", summary)
		}
	}
}
