package folder

import (
	"fmt"
	"testing"
	"time"

	"github.com/atm1020/jenktui/src/config"
	"github.com/atm1020/jenktui/src/context"
	"github.com/atm1020/jenktui/src/jobref"
	"github.com/atm1020/jenktui/src/ui/perfprofile"
	"github.com/atm1020/jenktui/src/ui/util"

	tea "charm.land/bubbletea/v2"
	"github.com/atm1020/gojenkins"
)

// The folder-scroll-v1 workload: a 160×50 folder listing 200 children, the
// cursor stepping down one row every 50 ms and jumping back to the top at
// the end. It only uses the page's message API (children loaded, key
// presses, View), so the same file measures any version of the page.
const (
	profileWidth    = 160
	profileHeight   = 50
	profileChildren = 200
	profileInterval = 50 * time.Millisecond
)

type (
	scrollProfilePage struct {
		*Model
		pos int
	}
	scrollTick struct{}
)

func (p *scrollProfilePage) ID() string { return "folder-scroll-profile" }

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
	if p.pos == profileChildren {
		key, p.pos = tea.KeyPressMsg{Code: 'g', Text: "g"}, 0
	}
	_, _ = p.Model.Update(key)
}

func profileChildList() []gojenkins.DetailedInnerJob {
	buildable := true
	colors := []string{"blue", "red", "yellow", "blue_anime", "notbuilt", "aborted"}
	children := make([]gojenkins.DetailedInnerJob, profileChildren)
	for i := range children {
		children[i] = gojenkins.DetailedInnerJob{
			Class:               "org.jenkinsci.plugins.workflow.job.WorkflowJob",
			Name:                fmt.Sprintf("service-%03d-deploy-pipeline", i),
			Url:                 fmt.Sprintf("http://jenkins/job/team/job/service-%03d/", i),
			Color:               colors[i%len(colors)],
			Buildable:           &buildable,
			HealthReport:        []gojenkins.HealthReport{{Score: int64(i * 7 % 101)}},
			LastSuccessfulBuild: &gojenkins.BuildRef{Number: int64(1000 + i), Timestamp: 1_765_000_000_000},
			LastFailedBuild:     &gojenkins.BuildRef{Number: int64(900 + i), Timestamp: 1_764_000_000_000},
			LastBuild:           &gojenkins.BuildRef{Number: int64(1000 + i), Duration: int64(i) * 1_000},
		}
	}
	return children
}

func newScrollProfilePage() *scrollProfilePage {
	ctx := &context.ProgramContext{Config: config.GetDefaultConfig()}
	target := jobref.Target{URL: "http://jenkins/job/team/", Name: "team", Kind: jobref.KindFolder}
	m := NewModel(ctx, profileWidth, profileHeight, target, nil)
	_, _ = m.Update(tea.WindowSizeMsg{Width: profileWidth, Height: profileHeight})
	_, _ = m.Update(ChildrenLoadedMsg{ContainerURL: target.URL, Generation: m.generation, Children: profileChildList()})
	return &scrollProfilePage{Model: m}
}

func TestFolderScrollProfile(t *testing.T) {
	perfprofile.Run(t, func() perfprofile.Scenario {
		return perfprofile.Scenario{
			Page: newScrollProfilePage(), Start: scrollCommand(), Width: profileWidth, Height: profileHeight,
			Metrics: map[string]any{
				"scenario": "folder-scroll-v1", "replay_benchmark": "BenchmarkFolderScrollFrame", "replay_views_per_op": 1,
				"children": profileChildren, "input_interval_ms": profileInterval.Milliseconds(),
			},
		}
	})
}

// TestFolderScrollProfileChangesVisibleFrame keeps the workload honest: a
// step that does not change the screen would measure nothing.
func TestFolderScrollProfileChangesVisibleFrame(t *testing.T) {
	p := newScrollProfilePage()
	t.Cleanup(func() { _ = p.CleanUp() })
	before := p.View()
	p.advance()
	if before == p.View() {
		t.Fatal("a scroll step must change the visible frame")
	}
}

func BenchmarkFolderScrollFrame(b *testing.B) {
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
