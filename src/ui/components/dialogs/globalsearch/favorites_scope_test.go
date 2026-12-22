package globalsearch

import (
	"strings"
	"testing"

	appcontext "github.com/atm1020/jenktui/src/context"
	"github.com/atm1020/jenktui/src/jobref"
	"github.com/atm1020/jenktui/src/store"
	"github.com/atm1020/jenktui/src/ui/components/myruns"
	"github.com/atm1020/jenktui/src/ui/router"
	"github.com/atm1020/jenktui/src/ui/styles"
	"github.com/atm1020/jenktui/src/ui/util"

	tea "charm.land/bubbletea/v2"
	"charm.land/lipgloss/v2"
	"github.com/charmbracelet/x/ansi"
)

func TestFavoritesScopeFiltersAcrossKindsAndPreservesQuery(t *testing.T) {
	styles.SwitchTheme(styles.Github)
	ctx := testDialogContext()
	m := NewFavoritesDialog(ctx, 100, 35)
	m.Update(favoritesLoadedMsg{owner: m, records: []store.FavoriteRecord{
		{Name: "Payments", URL: "http://jenkins/job/Payments/", Kind: "folder"},
		{Name: "Deploy", URL: "http://jenkins/job/Payments/job/Deploy/", Kind: "job"},
		{Name: "API", URL: "http://jenkins/job/Payments/job/API/", Kind: "multibranch"},
		{Name: "Nightly", URL: "http://jenkins/job/Platform/job/Nightly/", Kind: "job"},
	}})
	bgSample := lipgloss.NewStyle().Background(styles.GetTheme().SelectedBackground).Render("row")
	highlight := bgSample[strings.Index(bgSample, "[")+1 : strings.Index(bgSample, "m")]
	if highlight == "" || strings.Contains(m.searchResultModel.View(), highlight) {
		t.Fatal("the unfocused list should not highlight its first result")
	}
	m.Update(tea.PasteMsg{Content: "payments"})
	if got := len(m.searchResultModel.items); got != 3 {
		t.Fatalf("payments returned %d items, want three kinds", got)
	}
	if view := ansi.Strip(m.View()); !strings.Contains(view, "3 items") {
		t.Fatalf("expected item count in top border:\n%s", view)
	}
	_, cmd := m.Update(tea.KeyPressMsg{Code: tea.KeyEnter})
	if cmd != nil || m.focusedView != SearchRresult || !strings.Contains(m.searchResultModel.View(), highlight) {
		t.Fatal("first Enter should focus and highlight results without opening anything")
	}
	_, cmd = m.Update(tea.KeyPressMsg{Code: tea.KeyEnter})
	if got := cmd().(SearchResultItemSelectedMsg).Target.Kind; got != jobref.KindFolder {
		t.Fatalf("selected kind = %v, want folder", got)
	}
	// Container warns on run-history action, job navigates to scoped My Runs.
	_, cmd = m.Update(tea.KeyPressMsg{Code: 'r', Text: "r"})
	noti, ok := cmd().(util.FooterNotiMsg)
	if !ok || noti.Type != util.NotiWarning || !strings.Contains(noti.Message, "Containers have no run history") {
		t.Fatalf("expected container run-history warning, got %#v", noti)
	}
	m.Update(tea.KeyPressMsg{Code: 'j', Text: "j"})
	_, cmd = m.Update(tea.KeyPressMsg{Code: 'r', Text: "r"})
	nav, ok := cmd().(router.NavigateMsg)
	if !ok {
		t.Fatalf("expected NavigateMsg for job run history, got %T", cmd())
	}
	if _, ok := nav.Model.(*myruns.Model); !ok {
		t.Fatalf("expected *myruns.Model destination, got %T", nav.Model)
	}

	m.focusToSearchInput()
	if strings.Contains(m.searchResultModel.View(), highlight) {
		t.Fatal("returning to input should hide the highlight again")
	}
	m.Update(tea.KeyPressMsg{Code: 's', Text: "s"})
	if !m.favoritesScope || m.searchInputModel.textInput.Value() != "paymentss" {
		t.Fatal("lowercase s should enter text without switching scopes")
	}
	m.Update(tea.KeyPressMsg{Code: tea.KeyBackspace})
	m.Update(tea.KeyPressMsg{Code: 'S', Text: "S"})
	if m.favoritesScope {
		t.Fatal("toggle did not switch to Jenkins")
	}
	m.Update(tea.KeyPressMsg{Code: 'S', Text: "S"})
	if !m.favoritesScope || m.searchInputModel.textInput.Value() != "payments" || len(m.searchResultModel.items) != 3 {
		t.Fatal("toggle did not restore favorite results with the same query")
	}
}

func TestScopedSearchIgnoresStaleJenkinsResults(t *testing.T) {
	m := NewGlobalSearchDialogCmp(&appcontext.ProgramContext{Config: &appcontext.Config{}}, 100, 35)
	request := m.request
	m.toggleScope()
	m.toggleScope()
	m.Update(searchFetchedMsg{owner: m, request: request, items: []resultItem{favoriteItem{}}})
	m.Update(searchFetchedMsg{owner: &GlobalSearchDialogCmp{}, request: m.request, items: []resultItem{favoriteItem{}}})
	if len(m.searchResultModel.items) != 0 {
		t.Fatal("stale Jenkins results changed current scope")
	}
}
