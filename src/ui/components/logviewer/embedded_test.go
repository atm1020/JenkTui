package logviewer

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"

	tea "charm.land/bubbletea/v2"
	"github.com/charmbracelet/x/ansi"
)

func TestEmbeddedModelRendersCompactToolbarAndExitsSearchOnEsc(t *testing.T) {
	_, path := testModelWithFile(t, 25)
	m := NewEmbeddedModel(testContext(), 110, 18, path)
	t.Cleanup(func() { _ = m.CleanUp() })

	m.SetEmbeddedToolbar("full", false)
	_, cmd := m.Update(FileReadyMsg{FilePath: path, LineCount: 25})
	if cmd == nil {
		t.Fatal("FileReadyMsg did not return a chunk load command")
	}
	// Load initial lines directly via ChunkLoadedMsg.
	lines := make([]string, 25)
	for i := range lines {
		lines[i] = DefaultLogStyle("[INFO] line output")
	}
	_, _ = m.Update(ChunkLoadedMsg{Lines: lines})

	if got := m.LineCountLabel(); got != "25 lines" {
		t.Fatalf("LineCountLabel() = %q, want %q", got, "25 lines")
	}

	view := ansi.Strip(m.View())
	if !strings.Contains(view, "[s]") || !strings.Contains(view, "full") || !strings.Contains(view, "stage") || !strings.Contains(view, "outside") || !strings.Contains(view, "[z] zoom") || !strings.Contains(view, "Loaded:") {
		t.Fatalf("embedded view missing compact toolbar or stats:\n%s", view)
	}
	for i, line := range strings.Split(view, "\n") {
		if w := ansi.StringWidth(line); w > 110 {
			t.Fatalf("embedded line %d overflowed width 110 (got %d): %q", i, w, line)
		}
	}

	// FocusSearch enters SearchView; Esc exits cleanly back to LogView.
	_ = m.FocusSearch()
	if !m.InSearchView() || !m.IsCapturingInput() {
		t.Fatal("FocusSearch did not enter search capture mode")
	}
	_, _ = m.Update(makeKeyPress("esc"))
	if m.InSearchView() || m.IsCapturingInput() {
		t.Fatal("Esc did not exit SearchView")
	}

	// Resize shrinks cleanly without overflowing narrow widths.
	m.Resize(48, 10)
	narrow := ansi.Strip(m.View())
	for i, line := range strings.Split(narrow, "\n") {
		if w := ansi.StringWidth(line); w > 48 {
			t.Fatalf("narrow embedded line %d overflowed width 48 (got %d): %q", i, w, line)
		}
	}
}

func runLogViewerCmds(t *testing.T, m *Model, cmd tea.Cmd) {
	t.Helper()
	queue := []tea.Cmd{cmd}
	for len(queue) > 0 {
		cur := queue[0]
		queue = queue[1:]
		if cur == nil {
			continue
		}
		msg := cur()
		switch typed := msg.(type) {
		case tea.BatchMsg:
			queue = append(queue, typed...)
		case FileReadyMsg, ChunkLoadedMsg, SearchCompletedMsg:
			_, next := m.Update(typed)
			queue = append(queue, next)
		}
	}
}

func TestEmbeddedModelStartAtBottomAndDynamicAppendFollowVsPaused(t *testing.T) {
	_, path := testModelWithFile(t, 450)
	m := NewEmbeddedModel(testContext(), 120, 20, path)
	t.Cleanup(func() { _ = m.CleanUp() })

	m.SetStartAtBottom(true)
	m.SetEmbeddedToolbar("full", false)
	m.SetEmbeddedFollow(true, true, "F")
	runLogViewerCmds(t, m, m.Init())

	if got := m.TotalLines(); got != 450 {
		t.Fatalf("TotalLines() = %d, want 450", got)
	}
	if got := m.CursorLine(); got != 450 {
		t.Fatalf("StartAtBottom CursorLine() = %d, want 450", got)
	}

	view := ansi.Strip(m.View())
	if !strings.Contains(view, "[F] ■ follow") {
		t.Fatalf("embedded live view missing active follow hint:\n%s", view)
	}

	// Appending lines while following advances cursor to the new tail and keeps
	// the in-memory sliding window bounded.
	extra := make([]string, 30)
	for i := range extra {
		extra[i] = fmt.Sprintf("live appended line %d", 451+i)
	}
	f, err := os.OpenFile(path, os.O_WRONLY|os.O_APPEND, 0o600)
	if err != nil {
		t.Fatal(err)
	}
	for _, l := range extra {
		_, _ = fmt.Fprintln(f, l)
	}
	_ = f.Close()

	if cmd := m.AppendLines(extra, true); cmd != nil {
		runLogViewerCmds(t, m, cmd)
	}
	if got := m.TotalLines(); got != 480 {
		t.Fatalf("after follow append TotalLines() = %d, want 480", got)
	}
	if got := m.CursorLine(); got != 480 {
		t.Fatalf("after follow append CursorLine() = %d, want 480", got)
	}
	if !strings.Contains(ansi.Strip(m.View()), "live appended line 480") {
		t.Fatalf("tail line 480 not visible in viewport:\n%s", ansi.Strip(m.View()))
	}

	// Scrolling up emits FollowEventPause; subsequent paused appends grow TotalLines
	// without pulling the cursor or viewport down.
	_, _ = m.Update(makeKeyPress("k"))
	if ev := m.ConsumeFollowEvent(); ev != FollowEventPause {
		t.Fatalf("ConsumeFollowEvent() after 'k' = %v, want FollowEventPause", ev)
	}
	pausedCursor := m.CursorLine()
	pausedY := m.bufferedViewport.YOffset()
	m.SetEmbeddedFollow(true, false, "F")
	if !strings.Contains(ansi.Strip(m.View()), "[F] □ follow") {
		t.Fatalf("paused live view missing inactive follow hint:\n%s", ansi.Strip(m.View()))
	}

	pausedExtra := []string{"paused line 481", "paused line 482"}
	if cmd := m.AppendLines(pausedExtra, false); cmd != nil {
		runLogViewerCmds(t, m, cmd)
	}
	if got := m.TotalLines(); got != 482 {
		t.Fatalf("after paused append TotalLines() = %d, want 482", got)
	}
	if got := m.CursorLine(); got != pausedCursor {
		t.Fatalf("paused append moved cursor from %d to %d", pausedCursor, got)
	}
	if got := m.bufferedViewport.YOffset(); got != pausedY {
		t.Fatalf("paused append moved YOffset from %d to %d", pausedY, got)
	}

	// Horizontal scroll and wrap toggle do not emit follow events.
	_, _ = m.Update(makeKeyPress("w"))
	if ev := m.ConsumeFollowEvent(); ev != FollowEventNone {
		t.Fatalf("wrap toggle emitted follow event %v, want FollowEventNone", ev)
	}
	_, _ = m.Update(makeKeyPress("l"))
	if ev := m.ConsumeFollowEvent(); ev != FollowEventNone {
		t.Fatalf("horizontal scroll emitted follow event %v, want FollowEventNone", ev)
	}

	// Pressing 'G' jumps back to bottom and emits FollowEventResume.
	_, cmd := m.Update(makeKeyPress("G"))
	runLogViewerCmds(t, m, cmd)
	if ev := m.ConsumeFollowEvent(); ev != FollowEventResume {
		t.Fatalf("ConsumeFollowEvent() after 'G' = %v, want FollowEventResume", ev)
	}
	if got := m.CursorLine(); got != 482 {
		t.Fatalf("after 'G' CursorLine() = %d, want 482", got)
	}
	// Pressing 'G' again while already at last line still emits FollowEventResume.
	_, _ = m.Update(makeKeyPress("G"))
	if ev := m.ConsumeFollowEvent(); ev != FollowEventResume {
		t.Fatalf("ConsumeFollowEvent() after 'G' at last line = %v, want FollowEventResume", ev)
	}
}

func TestEmbeddedViewerIgnoresMessagesFromReplacedInstance(t *testing.T) {
	ctx := testContext()
	fileA := filepath.Join(t.TempDir(), "full.log")
	fileB := filepath.Join(t.TempDir(), "stage.log")
	if err := os.WriteFile(fileA, []byte("FULL-LINE-1\nFULL-LINE-2\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(fileB, []byte("STAGE-LINE-1\n"), 0o600); err != nil {
		t.Fatal(err)
	}

	v1 := NewEmbeddedModel(ctx, 80, 12, fileA)
	v2 := NewEmbeddedModel(ctx, 80, 12, fileB)

	// Start both viewers so both have session=1 and chunkGeneration=1.
	init1 := v1.Init()
	runLogViewerCmds(t, v2, v2.Init())

	// Produce FileReadyMsg and ChunkLoadedMsg from v1 and deliver them to v2.
	var staleReady FileReadyMsg
	for _, fn := range init1().(tea.BatchMsg) {
		if fn == nil {
			continue
		}
		if ready, ok := fn().(FileReadyMsg); ok {
			staleReady = ready
		}
	}
	if staleReady.LineCount != 2 {
		t.Fatalf("v1 FileReadyMsg = %+v, want LineCount 2", staleReady)
	}

	// Capture v1's chunk message before discarding v1.
	_, chunkBatch := v1.Update(staleReady)
	var staleChunk ChunkLoadedMsg
	var extractChunk func(tea.Cmd)
	extractChunk = func(cmd tea.Cmd) {
		if cmd == nil {
			return
		}
		switch msg := cmd().(type) {
		case ChunkLoadedMsg:
			staleChunk = msg
		case tea.BatchMsg:
			for _, sub := range msg {
				extractChunk(sub)
			}
		}
	}
	extractChunk(chunkBatch)
	if len(staleChunk.Lines) == 0 {
		t.Fatal("failed to capture stale ChunkLoadedMsg from v1")
	}

	_, _ = v2.Update(staleReady)
	_, _ = v2.Update(staleChunk)

	if got := v2.TotalLines(); got != 1 {
		t.Fatalf("v2 TotalLines() = %d after stale v1 FileReadyMsg, want 1", got)
	}
	if view := ansi.Strip(v2.View()); strings.Contains(view, "FULL-LINE-1") || !strings.Contains(view, "STAGE-LINE-1") {
		t.Fatalf("v2 rendered stale v1 content:\n%s", view)
	}
}
