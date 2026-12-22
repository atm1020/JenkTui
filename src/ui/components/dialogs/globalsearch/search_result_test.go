package globalsearch

import (
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/atm1020/jenktui/src/context"
	"github.com/atm1020/jenktui/src/jobref"
	"github.com/atm1020/jenktui/src/ui/styles"
	"github.com/atm1020/jenktui/src/ui/util"

	tea "charm.land/bubbletea/v2"
	"github.com/atm1020/gojenkins"
	"github.com/charmbracelet/x/ansi"
)

func testKeymapConf() context.GlobalsearchDialogKeyMapConfig {
	return context.GlobalsearchDialogKeyMapConfig{
		Help:        context.KeyBinding{"ctrl+g"},
		Quit:        context.KeyBinding{"ctrl+c"},
		ToggleFocus: context.KeyBinding{"tab"},
		FocusUp:     context.KeyBinding{"ctrl+k"},
		FocusDown:   context.KeyBinding{"ctrl+j"},
		Search:      context.KeyBinding{"enter"},
		ClearInput:  context.KeyBinding{"ctrl+r"},
		Down:        context.KeyBinding{"j"},
		Up:          context.KeyBinding{"k"},
		NextPage:    context.KeyBinding{"l"},
		PrevPage:    context.KeyBinding{"h"},
		Select:      context.KeyBinding{"enter"},
		Filter:      context.KeyBinding{"/"},
	}
}

func newResultModelWithItems(t *testing.T, names ...string) *SearchResultModel {
	t.Helper()
	m := NewSearcResultModel(nil, 40, 12, testKeymapConf())
	items := make([]resultItem, 0, len(names))
	for _, n := range names {
		items = append(items, NewSearchResultItem(&gojenkins.Suggestion{
			Name: n,
			URL:  "/job/" + n + "/",
		}))
	}
	m.setItems(items)
	return m
}

func TestFilterKeyStartsFiltering(t *testing.T) {
	m := newResultModelWithItems(t, "alpha", "beta", "gamma")

	if m.IsFiltering() {
		t.Fatal("model should not be filtering before the filter key is pressed")
	}

	m, _ = m.Update(tea.KeyPressMsg{Code: '/', Text: "/"})

	if !m.IsFiltering() {
		t.Fatal("filter key did not put the results list into filtering state")
	}
}

func TestFilterReceivesTypedQueryAndAppliesOrClears(t *testing.T) {
	styles.SwitchTheme(styles.Github)
	m := newResultModelWithItems(t, "alpha", "beta", "gamma")
	m.setFocused(true)

	m, _ = m.Update(tea.KeyPressMsg{Code: '/', Text: "/"})
	for _, r := range "alp" {
		m, _ = m.Update(tea.KeyPressMsg{Code: r, Text: string(r)})
	}

	if !m.IsFiltering() {
		t.Fatal("model stopped filtering while the query was being typed")
	}
	if got := m.filterInput.Value(); got != "alp" {
		t.Fatalf("filter input did not receive typed query: got %q, want %q", got, "alp")
	}
	if shown, total := m.counts(); shown != 1 || total != 3 {
		t.Fatalf("counts() = (%d, %d), want (1, 3)", shown, total)
	}
	if view := ansi.Strip(m.View()); !strings.Contains(view, "Find:") || !strings.Contains(view, "alpha") || strings.Contains(view, "beta") {
		t.Fatalf("filter view did not narrow visible rows:\n%s", view)
	}

	// Enter applies the filter and returns to navigation over filtered rows.
	m, _ = m.Update(tea.KeyPressMsg{Code: tea.KeyEnter})
	if m.IsFiltering() || !m.HasActiveFilter() {
		t.Fatalf("expected applied filter state, got filtering=%v active=%v", m.IsFiltering(), m.HasActiveFilter())
	}
	if view := ansi.Strip(m.View()); !strings.Contains(view, `Filter: "alp"`) {
		t.Fatalf("expected applied filter header:\n%s", view)
	}

	// Esc clears an applied filter and restores all items.
	m, _ = m.Update(tea.KeyPressMsg{Code: tea.KeyEsc})
	if m.HasActiveFilter() {
		t.Fatal("Esc did not clear applied filter")
	}
	if shown, total := m.counts(); shown != 3 || total != 3 {
		t.Fatalf("counts() after Esc = (%d, %d), want (3, 3)", shown, total)
	}
}

func TestAppliedFilterSacrificesSummaryBeforeHidingMatches(t *testing.T) {
	styles.SwitchTheme(styles.Github)
	ctx := &context.ProgramContext{Jenkins: gojenkins.CreateJenkins(nil, "http://jenkins")}
	m := NewSearcResultModel(ctx, 40, 12, testKeymapConf())
	m.setItems([]resultItem{
		NewSearchResultItem(&gojenkins.Suggestion{Name: "alpha", URL: "/job/alpha/"}),
		NewSearchResultItem(&gojenkins.Suggestion{Name: "beta-one", URL: "/job/beta-one/"}),
		NewSearchResultItem(&gojenkins.Suggestion{Name: "beta-two", URL: "/job/beta-two/"}),
	})
	m.setFocused(true)

	m, _ = m.Update(tea.KeyPressMsg{Code: '/', Text: "/"})
	for _, r := range "beta" {
		m, _ = m.Update(tea.KeyPressMsg{Code: r, Text: string(r)})
	}
	m, _ = m.Update(tea.KeyPressMsg{Code: tea.KeyEnter})

	for _, h := range []int{1, 2, 3, 4} {
		m.setSize(40, h)
		m.setCursor(0)
		view := ansi.Strip(m.View())
		if !strings.Contains(view, "▸") || !strings.Contains(view, "beta-one") {
			t.Fatalf("height %d: applied filter hid first matching row:\n%s", h, view)
		}
		if gotLines := len(strings.Split(view, "\n")); gotLines != h {
			t.Fatalf("height %d: rendered %d lines, want %d:\n%s", h, gotLines, h, view)
		}

		// Cursor movement and Enter must stay aligned with the visible match.
		m, _ = m.Update(tea.KeyPressMsg{Code: 'j', Text: "j"})
		movedView := ansi.Strip(m.View())
		if !strings.Contains(movedView, "▸") || !strings.Contains(movedView, "beta-two") {
			t.Fatalf("height %d: cursor move hid second matching row:\n%s", h, movedView)
		}
		_, cmd := m.Update(tea.KeyPressMsg{Code: tea.KeyEnter})
		sel, ok := cmd().(SearchResultItemSelectedMsg)
		if !ok || sel.Target.Name != "beta-two" {
			t.Fatalf("height %d: Enter opened %#v, want visible match beta-two", h, sel)
		}
	}
}

func TestPaginationAndScrollingWindowOnResize(t *testing.T) {
	styles.SwitchTheme(styles.Github)
	names := make([]string, 10)
	for i := range names {
		names[i] = fmt.Sprintf("job-%02d", i+1)
	}
	m := newResultModelWithItems(t, names...)
	m.setFocused(true)
	// Height 8 fits (8+1)/3 = 3 two-line items with 2 separators (3*2 + 2 = 8 lines).
	m.setSize(50, 8)
	if got := m.visibleItemCount(); got != 3 {
		t.Fatalf("visibleItemCount() = %d, want 3", got)
	}

	m, _ = m.Update(tea.KeyPressMsg{Code: 'l', Text: "l"}) // next page
	if m.cursor != 3 {
		t.Fatalf("cursor after NextPage = %d, want 3", m.cursor)
	}
	if got := m.positionText(); got != "4/10" {
		t.Fatalf("positionText() = %q, want 4/10", got)
	}
	if view := ansi.Strip(m.View()); !strings.Contains(view, "job-04") || strings.Contains(view, "job-01") {
		t.Fatalf("expected scrolled window showing job-04:\n%s", view)
	}

	// Shrink height to 5 (fits 2 items) and confirm cursor remains visible.
	m.setSize(50, 5)
	if got := m.visibleItemCount(); got != 2 {
		t.Fatalf("visibleItemCount() after shrink = %d, want 2", got)
	}
	if m.cursor < m.yOffset || m.cursor >= m.yOffset+m.visibleItemCount() {
		t.Fatalf("cursor %d outside visible window [%d, %d)", m.cursor, m.yOffset, m.yOffset+m.visibleItemCount())
	}

	m, _ = m.Update(tea.KeyPressMsg{Code: 'h', Text: "h"}) // prev page
	if m.cursor != 1 {
		t.Fatalf("cursor after PrevPage = %d, want 1", m.cursor)
	}
}

func TestSelect_NonJobURLStillEmitsTarget(t *testing.T) {
	tests := []struct {
		name       string
		resultName string
		url        string
	}{
		{name: "node", resultName: "Built-In Node", url: "/computer/(built-in)/"},
		{name: "view", resultName: "All", url: "/"},
		{name: "user", resultName: "admin", url: "/user/admin"},
		{name: "administration_page", resultName: "Manage Jenkins", url: "/manage"},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			m := NewSearcResultModel(
				&context.ProgramContext{Jenkins: gojenkins.CreateJenkins(nil, "http://jenkins")},
				40, 12, testKeymapConf(),
			)
			m.setItems([]resultItem{NewSearchResultItem(&gojenkins.Suggestion{
				Name: tt.resultName,
				URL:  tt.url,
			})})

			cmd := m.handleKeyPressMsg(tea.KeyPressMsg{Code: tea.KeyEnter})
			if cmd == nil {
				t.Fatal("selecting a result produced no command")
			}
			msg, ok := cmd().(SearchResultItemSelectedMsg)
			if !ok {
				t.Fatalf("got %T, want SearchResultItemSelectedMsg", cmd())
			}
			if msg.Target.Name != tt.resultName {
				t.Errorf("Name = %q, want %q", msg.Target.Name, tt.resultName)
			}
			if want := "http://jenkins" + tt.url; msg.Target.URL != want {
				t.Errorf("URL = %q, want %q", msg.Target.URL, want)
			}
		})
	}
}

func TestResultSelectedMsg_EmptyNameStillEmitsTarget(t *testing.T) {
	m := NewSearcResultModel(
		&context.ProgramContext{Jenkins: gojenkins.CreateJenkins(nil, "http://jenkins")},
		40, 12, testKeymapConf(),
	)

	msg := m.resultSelectedMsg("", "/computer/(built-in)/", jobref.KindUnknown)
	got, ok := msg.(SearchResultItemSelectedMsg)
	if !ok {
		t.Fatalf("got %T, want SearchResultItemSelectedMsg", msg)
	}
	if got.Target.Name != "" {
		t.Errorf("Name = %q, want empty", got.Target.Name)
	}
	if want := "http://jenkins/computer/(built-in)/"; got.Target.URL != want {
		t.Errorf("URL = %q, want %q", got.Target.URL, want)
	}
}

func TestUnknownSearchSelectionRoutesWithoutClassificationRequest(t *testing.T) {
	var requests atomic.Int64
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		requests.Add(1)
		http.Error(w, "unexpected discovery", http.StatusInternalServerError)
	}))
	defer server.Close()
	ctx := &context.ProgramContext{Jenkins: gojenkins.CreateJenkins(nil, server.URL)}
	m := NewSearcResultModel(ctx, 40, 12, testKeymapConf())
	m.setItems([]resultItem{NewSearchResultItem(&gojenkins.Suggestion{Name: "target", URL: "/job/team/job/target/"})})
	selected := m.handleKeyPressMsg(tea.KeyPressMsg{Code: tea.KeyEnter})().(SearchResultItemSelectedMsg)
	msg := util.HandleJobTarget(selected.Target, ctx)()
	open, ok := msg.(util.OpenJobComponentMsg)
	if !ok || open.Job != nil || open.URL != server.URL+"/job/team/job/target/" || open.Name != "target" {
		t.Fatalf("selection did not route URL-only: %#v", msg)
	}
	if requests.Load() != 0 {
		t.Fatalf("selection made %d discovery requests", requests.Load())
	}
}

// TestSelect_PreservesSuggestionClassification pins how a search hit becomes
// a navigation target. When Jenkins reports a class in "type", a searched-for
// folder can open straight into its container page. Anything that isn't a class
// JenkTui recognises stays KindUnknown and is classified in the destination.
func TestSelect_PreservesSuggestionClassification(t *testing.T) {
	tests := []struct {
		name           string
		suggestionType string
		wantKind       jobref.Kind
	}{
		{"folder_class", "com.cloudbees.hudson.plugins.folder.Folder", jobref.KindFolder},
		{"multibranch_class", "org.jenkinsci.plugins.workflow.multibranch.WorkflowMultiBranchProject", jobref.KindMultiBranch},
		{"pipeline_class", "org.jenkinsci.plugins.workflow.job.WorkflowJob", jobref.KindPipeline},
		{"unrecognised_type_falls_back_to_discovery", "symbol-folder", jobref.KindUnknown},
		{"absent_type_falls_back_to_discovery", "", jobref.KindUnknown},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			m := NewSearcResultModel(
				&context.ProgramContext{Jenkins: gojenkins.CreateJenkins(nil, "http://jenkins")},
				40, 12, testKeymapConf(),
			)
			m.setItems([]resultItem{NewSearchResultItem(&gojenkins.Suggestion{
				Name: "target",
				Type: tt.suggestionType,
				URL:  "/job/team/job/target/",
			})})

			cmd := m.handleKeyPressMsg(tea.KeyPressMsg{Code: tea.KeyEnter})
			if cmd == nil {
				t.Fatal("selecting a result produced no command")
			}
			msg, ok := cmd().(SearchResultItemSelectedMsg)
			if !ok {
				t.Fatalf("got %T, want SearchResultItemSelectedMsg", cmd())
			}
			if msg.Target.Kind != tt.wantKind {
				t.Errorf("Kind = %v, want %v", msg.Target.Kind, tt.wantKind)
			}
			// A relative suggestion URL is made absolute here, where the
			// server is known.
			if want := "http://jenkins/job/team/job/target/"; msg.Target.URL != want {
				t.Errorf("URL = %q, want %q", msg.Target.URL, want)
			}
		})
	}
}
