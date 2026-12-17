package myruns

import (
	"fmt"
	"testing"
	"time"

	"github.com/atm1020/jenktui/src/buildstatus"
	"github.com/atm1020/jenktui/src/config"
	"github.com/atm1020/jenktui/src/context"
	"github.com/atm1020/jenktui/src/store"
	"github.com/atm1020/jenktui/src/ui/perfprofile"
	"github.com/atm1020/jenktui/src/ui/util"

	tea "charm.land/bubbletea/v2"
)

// The myruns-scroll-v1 workload: a 160×50 My Runs page listing 200 runs
// (including live in-progress runs), the cursor stepping down one row every
// 50 ms and jumping back to the top at the end. It only uses the page's
// message API (window size, runs loaded, key presses, View), so the same file
// measures any version of the page.
const (
	profileWidth    = 160
	profileHeight   = 50
	profileRuns     = 200
	profileInterval = 50 * time.Millisecond
)

type (
	scrollProfilePage struct {
		*Model
		pos int
	}
	scrollTick struct{}
)

func (p *scrollProfilePage) ID() string { return "myruns-scroll-profile" }

func scrollCommand() tea.Cmd {
	return tea.Tick(profileInterval, func(time.Time) tea.Msg { return scrollTick{} })
}

func (p *scrollProfilePage) Update(msg tea.Msg) (util.JenkTuiModel, tea.Cmd) {
	if _, ok := msg.(scrollTick); ok {
		p.advance()
		return p, scrollCommand()
	}
	_, cmd := p.Model.Update(msg)
	return p, cmd
}

// advance moves the cursor one row down, or back to the first row after the
// last one.
func (p *scrollProfilePage) advance() {
	key := tea.KeyPressMsg{Code: 'j', Text: "j"}
	p.pos++
	if p.pos == profileRuns {
		key, p.pos = tea.KeyPressMsg{Code: 'g', Text: "g"}, 0
	}
	_, _ = p.Model.Update(key)
}

func profileRunList() []store.RunRecord {
	statuses := []buildstatus.PipelineStatus{
		"IN_PROGRESS",
		"SUCCESS",
		"FAILED",
		"ABORTED",
		"UNSTABLE",
		"PAUSED_PENDING_INPUT",
	}
	runs := make([]store.RunRecord, profileRuns)
	for i := range runs {
		status := statuses[i%len(statuses)]
		startTime := int64(1_765_000_000_000 - i*60_000)
		duration := int64((i%30 + 1) * 17_000)
		endTime := startTime + duration
		if status == "IN_PROGRESS" || status == "PAUSED_PENDING_INPUT" {
			endTime = 0
		}
		buildNum := fmt.Sprintf("%d", 1000+i)
		jobURL := fmt.Sprintf("http://jenkins/job/DevTeam/job/Backend/job/service-%03d/", i)
		runs[i] = store.RunRecord{
			ID:        fmt.Sprintf("%s#%s", jobURL, buildNum),
			JobName:   fmt.Sprintf("DevTeam > Backend > service-%03d-deploy-pipeline", i),
			JobURL:    jobURL,
			BuildID:   buildNum,
			Status:    status,
			StartTime: startTime,
			EndTime:   endTime,
			Duration:  duration,
			CreatedAt: startTime,
		}
	}
	return runs
}

func newScrollProfilePage() *scrollProfilePage {
	ctx := &context.ProgramContext{Config: config.GetDefaultConfig()}
	m := NewModel(ctx, profileWidth, profileHeight)
	_, _ = m.Update(tea.WindowSizeMsg{Width: profileWidth, Height: profileHeight})
	_, _ = m.Update(RunsLoadedMsg{Runs: profileRunList()})
	return &scrollProfilePage{Model: m}
}

func TestMyRunsScrollProfile(t *testing.T) {
	perfprofile.Run(t, func() perfprofile.Scenario {
		return perfprofile.Scenario{
			Page: newScrollProfilePage(), Start: scrollCommand(), Width: profileWidth, Height: profileHeight,
			Metrics: map[string]any{
				"scenario": "myruns-scroll-v1", "replay_benchmark": "BenchmarkMyRunsScrollFrame", "replay_views_per_op": 1,
				"runs": profileRuns, "input_interval_ms": profileInterval.Milliseconds(),
			},
		}
	})
}

// TestMyRunsScrollProfileChangesVisibleFrame keeps the workload honest: a
// step that does not change the screen would measure nothing.
func TestMyRunsScrollProfileChangesVisibleFrame(t *testing.T) {
	p := newScrollProfilePage()
	t.Cleanup(func() { _ = p.CleanUp() })
	before := p.View()
	p.advance()
	if before == p.View() {
		t.Fatal("a scroll step must change the visible frame")
	}
}

func BenchmarkMyRunsScrollFrame(b *testing.B) {
	p := newScrollProfilePage()
	b.Cleanup(func() { _ = p.CleanUp() })
	b.ReportAllocs()
	b.ResetTimer()
	for b.Loop() {
		p.advance()
		_ = p.View()
	}
	b.ReportMetric(1, "updates/op")
	b.ReportMetric(1, "views/op")
}
