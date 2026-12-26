package driver

import (
	"context"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"
)

type fakeFrameStep struct {
	raw               string
	err               error
	dead              bool
	deadBeforeCapture bool
}

type fakeFrameSource struct {
	mu       sync.Mutex
	steps    []fakeFrameStep
	idx      int
	lastIdx  int
	captured bool
	interval time.Duration
}

func (f *fakeFrameSource) captureANSI(_ context.Context) (string, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if len(f.steps) == 0 {
		return "", errors.New("no frames configured")
	}
	cur := min(f.idx, len(f.steps)-1)
	step := f.steps[cur]
	f.lastIdx = cur
	f.captured = true
	if f.idx < len(f.steps)-1 {
		f.idx++
	}
	return step.raw, step.err
}

func (f *fakeFrameSource) paneDead(_ context.Context) bool {
	f.mu.Lock()
	defer f.mu.Unlock()
	if len(f.steps) == 0 {
		return false
	}
	if !f.captured {
		return f.steps[0].deadBeforeCapture
	}
	return f.steps[f.lastIdx].dead
}

func (f *fakeFrameSource) pollInterval() time.Duration {
	if f.interval > 0 {
		return f.interval
	}
	return 10 * time.Millisecond
}

func TestTimingReadinessImmediateDisappearanceAndStability(t *testing.T) {
	t.Parallel()

	bg := "Jenkins   2.492.1\n\n\n\n\n\n\n" + makeFooterLine(70, " admin · Local │ home   ? help ")
	stale := overlayAt(bg, makeBox("Global Search", "", 40, testAccentFG, []string{
		"  > Search...",
		"  other-job",
	}), 15, 1)
	favLoading := overlayAt(bg, makeBox("Favorites", "Loading…", 44, testAccentFG, []string{
		"  > Search Favorites...",
		"  Loading favorites...",
	}), 13, 1)
	favWrongSel := overlayAt(bg, makeBox("Favorites", "2 items", 44, testAccentFG, []string{
		makeSelectedLine(42, " ▸ ⚙  api-service"),
		"   ⚙  mobile-app",
	}), 13, 1)
	favReady := overlayAt(bg, makeBox("Favorites", "2 items", 44, testAccentFG, []string{
		"   ⚙  api-service",
		makeSelectedLine(42, " ▸ ⚙  mobile-app"),
	}), 13, 1)

	ctx := context.Background()

	t.Run("bounded readiness waits through stale dialog and wrong highlight", func(t *testing.T) {
		t.Parallel()
		src := &fakeFrameSource{
			interval: 10 * time.Millisecond,
			steps: []fakeFrameStep{
				{raw: stale},
				{raw: favLoading},
				{raw: favWrongSel},
				{raw: favReady},
			},
		}
		res, err := runAssert(ctx, src, CheckSpec{
			Region:  DialogRegion("Favorites"),
			Clauses: []Clause{Selected("mobile-app"), Present("api-service")},
		}, AssertOptions{Timeout: 500 * time.Millisecond, PollInterval: 10 * time.Millisecond})
		if err != nil || !res.OK {
			t.Fatalf("readiness poll failed: %v", err)
		}
	})

	t.Run("immediate check fails fast without waiting", func(t *testing.T) {
		t.Parallel()
		src := &fakeFrameSource{
			steps: []fakeFrameStep{{raw: favWrongSel}, {raw: favReady}},
		}
		_, err := runAssert(ctx, src, CheckSpec{
			Region:  DialogRegion("Favorites"),
			Clauses: []Clause{Selected("mobile-app")},
		}, AssertOptions{})
		var ae *AssertError
		if !errors.Is(err, ErrAssertionFailed) || !errors.As(err, &ae) {
			t.Fatalf("immediate check err = %v, want AssertError(ErrAssertionFailed)", err)
		}
		if ae.FramesChecked != 1 || ae.Mode != "immediate" {
			t.Errorf("AssertError metadata = mode:%s frames:%d", ae.Mode, ae.FramesChecked)
		}
		msg := ae.Error()
		for _, want := range []string{`region=dialog("Favorites")`, `selected("mobile-app")`, "api-service", "timeout=0s"} {
			if !strings.Contains(msg, want) {
				t.Errorf("AssertError missing %q:\n%s", want, msg)
			}
		}
	})

	t.Run("disappearance polls until dialog closes", func(t *testing.T) {
		t.Parallel()
		src := &fakeFrameSource{
			interval: 10 * time.Millisecond,
			steps: []fakeFrameStep{
				{raw: favReady},
				{raw: favReady},
				{raw: bg},
			},
		}
		res, err := runAssert(ctx, src, CheckSpec{
			Region:     DialogRegion("Favorites"),
			RegionGone: true,
		}, AssertOptions{Timeout: 500 * time.Millisecond, PollInterval: 10 * time.Millisecond})
		if err != nil || !res.OK {
			t.Fatalf("disappearance failed: %v", err)
		}
	})

	t.Run("stability passes when condition holds continuously", func(t *testing.T) {
		t.Parallel()
		src := &fakeFrameSource{
			interval: 10 * time.Millisecond,
			steps:    []fakeFrameStep{{raw: favReady}},
		}
		res, err := runAssert(ctx, src, CheckSpec{
			Region:  DialogRegion("Favorites"),
			Clauses: []Clause{Selected("mobile-app")},
		}, AssertOptions{StableFor: 40 * time.Millisecond, PollInterval: 10 * time.Millisecond})
		if err != nil || !res.OK {
			t.Fatalf("stability check failed: %v", err)
		}
	})

	t.Run("immediate stability fails when frame flickers", func(t *testing.T) {
		t.Parallel()
		src := &fakeFrameSource{
			interval: 10 * time.Millisecond,
			steps: []fakeFrameStep{
				{raw: favReady},
				{raw: favWrongSel},
			},
		}
		_, err := runAssert(ctx, src, CheckSpec{
			Region:  DialogRegion("Favorites"),
			Clauses: []Clause{Selected("mobile-app")},
		}, AssertOptions{StableFor: 80 * time.Millisecond, PollInterval: 10 * time.Millisecond})
		if !errors.Is(err, ErrAssertionFailed) || !strings.Contains(err.Error(), "stability broken") {
			t.Fatalf("flicker err = %v, want ErrAssertionFailed with stability broken", err)
		}
	})

	t.Run("wait+stable recovers after transient flicker and passes once steady", func(t *testing.T) {
		t.Parallel()
		src := &fakeFrameSource{
			interval: 10 * time.Millisecond,
			steps: []fakeFrameStep{
				{raw: favReady},
				{raw: favWrongSel}, // transient flicker resets stability window
				{raw: favReady},
			},
		}
		res, err := runAssert(ctx, src, CheckSpec{
			Region:  DialogRegion("Favorites"),
			Clauses: []Clause{Selected("mobile-app")},
		}, AssertOptions{Timeout: 400 * time.Millisecond, StableFor: 40 * time.Millisecond, PollInterval: 10 * time.Millisecond})
		if err != nil || !res.OK {
			t.Fatalf("wait+stable failed: %v", err)
		}
	})
}

func TestNegativeAssertionsNeverPassOnCaptureErrorMissingOrDeadPane(t *testing.T) {
	t.Parallel()

	ctx := context.Background()
	capErr := errors.New("tmux capture failed")

	t.Run("capture error never satisfies RegionGone", func(t *testing.T) {
		t.Parallel()
		src := &fakeFrameSource{
			interval: 10 * time.Millisecond,
			steps:    []fakeFrameStep{{err: capErr}},
		}
		_, err := runAssert(ctx, src, CheckSpec{
			Region:     DialogRegion("Favorites"),
			RegionGone: true,
		}, AssertOptions{Timeout: 60 * time.Millisecond, PollInterval: 10 * time.Millisecond})
		if !errors.Is(err, ErrTimeout) || !errors.Is(err, capErr) {
			t.Fatalf("RegionGone with capture error = %v, want ErrTimeout wrapping capture error", err)
		}
	})

	t.Run("capture error never satisfies Absent immediately", func(t *testing.T) {
		t.Parallel()
		src := &fakeFrameSource{steps: []fakeFrameStep{{err: capErr}}}
		_, err := runAssert(ctx, src, CheckSpec{
			Region:  ScreenRegion(),
			Clauses: []Clause{Absent("anything")},
		}, AssertOptions{})
		if !errors.Is(err, capErr) {
			t.Fatalf("Absent with capture error = %v, want capture error", err)
		}
	})

	t.Run("missing region never satisfies Absent or NoSelection on timeout", func(t *testing.T) {
		t.Parallel()
		bg := "Jenkins   2.492.1\n\n" + makeFooterLine(60, " admin │ home ")
		src := &fakeFrameSource{
			interval: 10 * time.Millisecond,
			steps:    []fakeFrameStep{{raw: bg}},
		}
		_, err := runAssert(ctx, src, CheckSpec{
			Region:  DialogRegion("Favorites"),
			Clauses: []Clause{Absent("mobile-app"), NoSelection()},
		}, AssertOptions{Timeout: 50 * time.Millisecond, PollInterval: 10 * time.Millisecond})
		if !errors.Is(err, ErrTimeout) || !errors.Is(err, ErrRegionNotFound) {
			t.Fatalf("Absent on missing region = %v, want ErrTimeout + ErrRegionNotFound", err)
		}
	})

	t.Run("dead pane fails immediately during wait", func(t *testing.T) {
		t.Parallel()
		src := &fakeFrameSource{
			interval: 10 * time.Millisecond,
			steps:    []fakeFrameStep{{raw: "CRASHED", dead: true}},
		}
		_, err := runAssert(ctx, src, CheckSpec{
			Region:  DialogRegion("Favorites"),
			Clauses: []Clause{Present("mobile-app")},
		}, AssertOptions{Timeout: 5 * time.Second, PollInterval: 10 * time.Millisecond})
		if !errors.Is(err, ErrPaneDead) {
			t.Fatalf("dead pane wait = %v, want ErrPaneDead", err)
		}
	})
}

func TestDeadPaneOnPassingFrameNeverPasses(t *testing.T) {
	t.Parallel()

	ctx := context.Background()
	bg := strings.Repeat(strings.Repeat(" ", 80)+"\n", 10) + makeFooterLine(80, " admin │ home ")
	openDlg := overlayAt(bg, makeBox("Favorites", "", 40, testAccentFG, []string{"  mobile-app"}), 20, 2)
	deadScreen := "Pane is dead\n" + makeFooterLine(80, " admin │ home ")

	goneSpec := CheckSpec{Region: DialogRegion("Favorites"), RegionGone: true}
	absentSpec := CheckSpec{Region: ScreenRegion(), Clauses: []Clause{Absent("mobile-app")}}

	cases := []struct {
		name  string
		spec  CheckSpec
		steps []fakeFrameStep
		opts  AssertOptions
	}{
		{
			name:  "polling with gone dies on passing frame",
			spec:  goneSpec,
			steps: []fakeFrameStep{{raw: openDlg}, {raw: deadScreen, dead: true}},
			opts:  AssertOptions{Timeout: 300 * time.Millisecond, PollInterval: 10 * time.Millisecond},
		},
		{
			name:  "polling with absent dies on passing frame",
			spec:  absentSpec,
			steps: []fakeFrameStep{{raw: openDlg}, {raw: deadScreen, dead: true}},
			opts:  AssertOptions{Timeout: 300 * time.Millisecond, PollInterval: 10 * time.Millisecond},
		},
		{
			name:  "polling+stable with gone dies inside stable window",
			spec:  goneSpec,
			steps: []fakeFrameStep{{raw: openDlg}, {raw: bg}, {raw: bg, dead: true}},
			opts:  AssertOptions{Timeout: 300 * time.Millisecond, StableFor: 40 * time.Millisecond, PollInterval: 10 * time.Millisecond},
		},
		{
			name:  "polling+stable with absent dies inside stable window",
			spec:  absentSpec,
			steps: []fakeFrameStep{{raw: openDlg}, {raw: bg}, {raw: bg, dead: true}},
			opts:  AssertOptions{Timeout: 300 * time.Millisecond, StableFor: 40 * time.Millisecond, PollInterval: 10 * time.Millisecond},
		},
		{
			name:  "immediate with gone dies during capture",
			spec:  goneSpec,
			steps: []fakeFrameStep{{raw: deadScreen, deadBeforeCapture: false, dead: true}},
			opts:  AssertOptions{},
		},
		{
			name:  "immediate with absent dies during capture",
			spec:  absentSpec,
			steps: []fakeFrameStep{{raw: deadScreen, deadBeforeCapture: false, dead: true}},
			opts:  AssertOptions{},
		},
		{
			name:  "immediate stability with gone dies on final frame",
			spec:  goneSpec,
			steps: []fakeFrameStep{{raw: bg}, {raw: bg, dead: true}},
			opts:  AssertOptions{StableFor: 15 * time.Millisecond, PollInterval: 20 * time.Millisecond},
		},
		{
			name:  "immediate stability with absent dies on final frame",
			spec:  absentSpec,
			steps: []fakeFrameStep{{raw: bg}, {raw: bg, dead: true}},
			opts:  AssertOptions{StableFor: 15 * time.Millisecond, PollInterval: 20 * time.Millisecond},
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			src := &fakeFrameSource{interval: 10 * time.Millisecond, steps: tc.steps}
			_, err := runAssert(ctx, src, tc.spec, tc.opts)
			if !errors.Is(err, ErrPaneDead) {
				t.Fatalf("runAssert() err = %v, want ErrPaneDead", err)
			}
		})
	}

	// Control: a live pane still passes across all four modes.
	for name, opts := range map[string]AssertOptions{
		"live immediate":           {},
		"live immediate stability": {StableFor: 30 * time.Millisecond, PollInterval: 10 * time.Millisecond},
		"live polling":             {Timeout: 200 * time.Millisecond, PollInterval: 10 * time.Millisecond},
		"live polling+stable":      {Timeout: 200 * time.Millisecond, StableFor: 30 * time.Millisecond, PollInterval: 10 * time.Millisecond},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			src := &fakeFrameSource{interval: 10 * time.Millisecond, steps: []fakeFrameStep{{raw: bg}}}
			if res, err := runAssert(ctx, src, goneSpec, opts); err != nil || !res.OK {
				t.Fatalf("live pane failed %s: res=%+v err=%v", name, res, err)
			}
			if res, err := runAssert(ctx, src, absentSpec, opts); err != nil || !res.OK {
				t.Fatalf("live pane failed %s absent: res=%+v err=%v", name, res, err)
			}
		})
	}
}

func TestAssertOptionsValidation(t *testing.T) {
	t.Parallel()

	for name, opts := range map[string]AssertOptions{
		"negative timeout": {Timeout: -time.Second},
		"negative stable":  {StableFor: -time.Second},
		"negative poll":    {PollInterval: -time.Millisecond},
		"stable > timeout": {Timeout: 100 * time.Millisecond, StableFor: 200 * time.Millisecond},
	} {
		if err := opts.Validate(); !errors.Is(err, ErrInvalidArg) {
			t.Errorf("%s: Validate() = %v, want ErrInvalidArg", name, err)
		}
	}
}

func TestSessionAssertIntegrationWithFakeTmuxApp(t *testing.T) {
	if _, err := exec.LookPath("tmux"); err != nil {
		t.Skip("tmux not installed")
	}
	jenkins := startFakeJenkins(t)
	bin := buildFakeApp(t)
	root := t.TempDir()
	bg := context.Background()

	s, err := NewSession(Config{
		BinaryPath:   bin,
		JenkinsURL:   jenkins.URL,
		StateRoot:    filepath.Join(root, "state"),
		EvidenceRoot: filepath.Join(root, "evidence"),
		PollInterval: 50 * time.Millisecond,
	}, "assert-tmux")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _, _ = s.Down(bg) })

	if _, err := s.Up(bg); err != nil {
		t.Fatalf("Up failed: %v", err)
	}

	// Footer and screen immediate assertions against real tmux capture-pane -e.
	if _, err := s.AssertNow(bg, CheckSpec{
		Region:  FooterRegion(),
		Clauses: []Clause{Present("footer: home"), Absent("bogus")},
	}); err != nil {
		t.Fatalf("AssertNow(footer) failed: %v", err)
	}

	// WaitAssert polls until typed input is echoed into the footer.
	if err := s.Type(bg, "hello-assert"); err != nil {
		t.Fatal(err)
	}
	if err := s.SendKeys(bg, "Enter"); err != nil {
		t.Fatal(err)
	}
	if _, err := s.WaitAssert(bg, CheckSpec{
		Region:  FooterRegion(),
		Clauses: []Clause{Present("footer: hello-assert")},
	}, 5*time.Second); err != nil {
		t.Fatalf("WaitAssert(footer) failed: %v", err)
	}

	// Confirm transcript recorded assert lines.
	rawTranscript, err := os.ReadFile(filepath.Join(s.EvidenceDir(), "transcript.log"))
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(rawTranscript), "assert ok: footer") {
		t.Errorf("transcript missing assert ok line:\n%s", rawTranscript)
	}
}
