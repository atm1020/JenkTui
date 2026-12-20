package scriptview

import (
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/atm1020/jenktui/src/config"
	"github.com/atm1020/jenktui/src/context"
	"github.com/atm1020/jenktui/src/ui/perfprofile"
	"github.com/atm1020/jenktui/src/ui/util"

	tea "charm.land/bubbletea/v2"
	"github.com/atm1020/gojenkins"
)

// The scriptview-scroll-v1 workload: a 160×50 Replay Script page holding a
// 200-line Groovy pipeline script, scrolling down one line every 50 ms until
// the bottom and then scrolling back up. It only uses the page's message API
// (window size, script fetched, key presses, View), so the same file measures
// any version of the page.
const (
	profileWidth    = 160
	profileHeight   = 50
	profileLines    = 200
	profileTravel   = 120
	profileInterval = 50 * time.Millisecond
)

type (
	scrollProfilePage struct {
		*Model
		step int
		down bool
	}
	scrollTick struct{}
)

func (p *scrollProfilePage) ID() string { return "scriptview-scroll-profile" }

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

func (p *scrollProfilePage) advance() {
	key := tea.KeyPressMsg{Code: 'j', Text: "j"}
	if !p.down {
		key = tea.KeyPressMsg{Code: 'k', Text: "k"}
	}
	_, _ = p.Model.Update(key)
	p.step++
	if p.step >= profileTravel {
		p.step = 0
		p.down = !p.down
	}
}

func profileGroovyScript() string {
	var b strings.Builder
	b.WriteString("pipeline {\n")
	b.WriteString("    agent any\n")
	b.WriteString("    stages {\n")
	for i := 1; i <= profileLines-6; i++ {
		fmt.Fprintf(&b, "        stage('Stage %03d') { steps { sh 'echo running step %03d on agent' } }\n", i, i)
	}
	b.WriteString("    }\n")
	b.WriteString("    post { always { echo 'done' } }\n")
	b.WriteString("}\n")
	return b.String()
}

func newScrollProfilePage() *scrollProfilePage {
	cfg := config.GetDefaultConfig()
	jenkins := gojenkins.CreateJenkins(nil, "http://jenkins.local")
	job := &gojenkins.Job{
		Jenkins: jenkins,
		Base:    "/job/DevTeam/job/Backend/job/artifact-generator",
		Raw: &gojenkins.JobResponse{
			Name: "artifact-generator",
			URL:  "http://jenkins.local/job/DevTeam/job/Backend/job/artifact-generator/",
		},
	}
	run := &gojenkins.PipelineRun{
		ID:   "42",
		Base: "/job/DevTeam/job/Backend/job/artifact-generator/42",
		Job:  job,
	}
	ctx := &context.ProgramContext{Config: cfg, Jenkins: jenkins}
	m := NewModel(ctx, profileWidth, profileHeight, job, run)
	_, _ = m.Update(tea.WindowSizeMsg{Width: profileWidth, Height: profileHeight})
	_, _ = m.Update(ScriptFetchedMsg{Generation: 0, Content: profileGroovyScript()})
	return &scrollProfilePage{Model: m, down: true}
}

func TestScriptViewScrollProfile(t *testing.T) {
	perfprofile.Run(t, func() perfprofile.Scenario {
		return perfprofile.Scenario{
			Page: newScrollProfilePage(), Start: scrollCommand(), Width: profileWidth, Height: profileHeight,
			Metrics: map[string]any{
				"scenario": "scriptview-scroll-v1", "replay_benchmark": "BenchmarkScriptViewScrollFrame", "replay_views_per_op": 1,
				"lines": profileLines, "input_interval_ms": profileInterval.Milliseconds(),
			},
		}
	})
}

// TestScriptViewScrollProfileChangesVisibleFrame keeps the workload honest: a
// step that does not change the screen would measure nothing.
func TestScriptViewScrollProfileChangesVisibleFrame(t *testing.T) {
	p := newScrollProfilePage()
	t.Cleanup(func() { _ = p.CleanUp() })
	before := p.View()
	p.advance()
	if before == p.View() {
		t.Fatal("a scroll step must change the visible frame")
	}
}

func BenchmarkScriptViewScrollFrame(b *testing.B) {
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
