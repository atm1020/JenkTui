package myruns

import (
	"strings"
	"testing"
	"time"

	"github.com/atm1020/jenktui/src/store"
	"github.com/atm1020/jenktui/src/ui/styles"
	"github.com/atm1020/jenktui/src/ui/table"

	"charm.land/lipgloss/v2"
	"github.com/charmbracelet/x/ansi"
)

// TestLayoutColumns_DropsLeastUsefulFirst verifies that narrowing the window
// hides metadata in a fixed order and never squeezes JOB below minJobWidth
// while optional metadata remains.
func TestLayoutColumns_DropsLeastUsefulFirst(t *testing.T) {
	t.Parallel()
	wide := layoutColumns(160)
	if wide.duration == 0 || wide.started == 0 || wide.build == 0 || !wide.statusLabel || wide.status != statusFullWidth {
		t.Fatalf("a wide window should show every column at full width: %+v", wide)
	}
	prev := wide
	for w := 159; w >= 20; w-- {
		c := layoutColumns(w)
		dropped := func(was, now bool) bool { return was && !now }
		switch {
		case dropped(prev.duration > 0, c.duration > 0) && c.status == statusFullWidth,
			dropped(prev.started > 0, c.started > 0) && c.duration > 0,
			dropped(prev.statusLabel, c.statusLabel) && c.started > 0,
			dropped(prev.build > 0, c.build > 0) && c.statusLabel:
			t.Fatalf("width %d dropped a column out of order: %+v -> %+v", w, prev, c)
		}
		if c.build > 0 && c.job < minJobWidth {
			t.Fatalf("width %d: JOB squeezed to %d while optional columns remain", w, c.job)
		}
		if got := table.PointerWidth + c.fixed() + c.job + 1; got > w && c.job > 1 {
			t.Fatalf("width %d: columns need %d cells", w, got)
		}
		prev = c
	}
}

// TestWideColumnsFitCommonContent ensures wide terminals fit worst-case
// status labels, timestamps, and long durations without truncation.
func TestWideColumnsFitCommonContent(t *testing.T) {
	t.Parallel()
	c := layoutColumns(118) // 120-col terminal inner width
	base := styles.GetTheme().S().Base

	for name, tc := range map[string]struct {
		value string
		width int
	}{
		"spinner in-progress status": {
			renderStatusCell(store.RunRecord{Status: "IN_PROGRESS"}, base, true, "⣾", ""),
			c.status,
		},
		"longest status": {
			renderStatusCell(store.RunRecord{Status: "PAUSED_PENDING_INPUT"}, base, true, "", ""),
			c.status,
		},
		"start time":    {"2026-07-05 10:51", c.started},
		"long duration": {"1473min 43s", c.duration},
		"build number":  {"#123456", c.build},
	} {
		if got := ansi.StringWidth(tc.value); got > tc.width-1 {
			t.Errorf("%s: content width %d does not fit column width %d with a 1-cell gutter",
				name, got, tc.width)
		}
	}
}

// TestRenderRunRow_SingleLineAcrossWidths checks that worst-case run records
// never wrap and never exceed the target inner width across breakpoints.
func TestRenderRunRow_SingleLineAcrossWidths(t *testing.T) {
	t.Parallel()
	ts := time.Date(2026, 7, 5, 10, 51, 0, 0, time.UTC).UnixMilli()
	records := []store.RunRecord{
		{
			ID:        "a#25",
			JobName:   "Ops > Monitoring > long-running-scan",
			BuildID:   "25",
			Status:    "IN_PROGRESS",
			StartTime: ts,
			Duration:  (3*60 + 52) * 1000,
		},
		{
			ID:        "a#24",
			JobName:   "Ops > Monitoring > long-running-scan",
			BuildID:   "24",
			Status:    "FAILED",
			StartTime: ts,
			Duration:  (1473*60 + 43) * 1000,
		},
		{
			ID:        "a#123456",
			JobName:   "a-very-long-folder-name > and-a-very-long-job-name-that-truncates",
			BuildID:   "123456",
			Status:    "PAUSED_PENDING_INPUT",
			StartTime: ts,
			Duration:  12_000,
		},
	}
	for _, rec := range records[:3] {
		rec.Actor = store.ActorAgent
		records = append(records, rec)
	}
	base := styles.GetTheme().S().Base
	widths := []int{20, 28, 40, 55, 62, 78, 90, 118, 158, 198}

	for _, rec := range records {
		for _, innerW := range widths {
			for _, selected := range []bool{false, true} {
				rowBase := base
				if selected {
					rowBase = rowBase.Background(styles.GetTheme().SelectedBackground)
				}
				c := layoutColumns(innerW)
				line := renderRunRow(rec, table.Row{
					Selected: selected,
					Focused:  true,
					Width:    innerW,
					Base:     rowBase,
				}, c, "⣾", "")

				if got := lipgloss.Height(line); got != 1 {
					t.Errorf("id=%s innerW=%d selected=%v: wrapped to %d lines:\n%s", rec.ID, innerW, selected, got, line)
				}
				if got := ansi.StringWidth(line); got > innerW {
					t.Errorf("id=%s innerW=%d selected=%v: width %d exceeds innerW %d", rec.ID, innerW, selected, got, innerW)
				}
			}
		}
	}
}

func TestRenderStatusCell_TriggeringOverridesTerminalStatus(t *testing.T) {
	t.Parallel()
	base := styles.GetTheme().S().Base
	rec := store.RunRecord{ID: "demo#42", Status: "SUCCESS", EndTime: 1000}

	got := ansi.Strip(renderStatusCell(rec, base, true, "⣾ ", "demo#42"))
	if !strings.Contains(got, "⣾") || !strings.Contains(got, "Triggering") {
		t.Fatalf("triggering status cell = %q, want spinner + Triggering", got)
	}
	if strings.Contains(got, "Success") {
		t.Fatalf("triggering status cell leaked terminal label: %q", got)
	}

	narrow := ansi.Strip(renderStatusCell(rec, base, false, "⣾ ", "demo#42"))
	if narrow != "⣾" {
		t.Fatalf("icon-only triggering cell = %q, want %q", narrow, "⣾")
	}
}

func TestAgentTag(t *testing.T) {
	t.Parallel()
	base := styles.GetTheme().S().Base
	render := func(actor store.Actor, innerW int) string {
		rec := store.RunRecord{ID: "a#7", JobName: "folder > a-rather-long-job-name", BuildID: "7", Status: "SUCCESS", EndTime: 1, Actor: actor}
		return ansi.Strip(renderRunRow(rec, table.Row{Width: innerW, Base: base}, layoutColumns(innerW), "", ""))
	}
	wantIcon := " " + styles.AgentIcon + " #7 "
	for _, innerW := range []int{40, 62, 78, 118, 158} {
		agent, human := render(store.ActorAgent, innerW), render(store.ActorHuman, innerW)
		if !strings.Contains(agent, wantIcon) || !strings.Contains(agent, "folder") || strings.Contains(agent, "agent") {
			t.Errorf("innerW=%d: agent row = %q, want the job name and %q beside the build without text", innerW, agent, wantIcon)
		}
		if human != render("", innerW) || strings.Contains(human, "human") || strings.Contains(human, "agent") || strings.Contains(human, styles.AgentIcon) {
			t.Errorf("innerW=%d: human row = %q, want no label or agent icon", innerW, human)
		}
		if ansi.StringWidth(agent) != ansi.StringWidth(human) {
			t.Errorf("innerW=%d: the icon moved the columns", innerW)
		}
	}
	if tiny := render(store.ActorAgent, 14); !strings.Contains(tiny, "folder") || strings.Contains(tiny, "agent") || strings.Contains(tiny, styles.AgentIcon) {
		t.Errorf("tiny row = %q, want the job name to win", tiny)
	}
}
