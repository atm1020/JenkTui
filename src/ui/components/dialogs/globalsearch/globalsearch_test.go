package globalsearch

import (
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	appcontext "github.com/atm1020/jenktui/src/context"
	"github.com/atm1020/jenktui/src/jobref"
	"github.com/atm1020/jenktui/src/store"
	"github.com/atm1020/jenktui/src/ui/styles"
	"github.com/atm1020/jenktui/src/ui/util"

	tea "charm.land/bubbletea/v2"
	"charm.land/lipgloss/v2"
	"github.com/atm1020/gojenkins"
	"github.com/charmbracelet/x/ansi"
)

func testDialogContext() *appcontext.ProgramContext {
	ctx := &appcontext.ProgramContext{Config: &appcontext.Config{}}
	ctx.Config.KeyMapConfig.Dialog.Globalsearch = testKeymapConf()
	ctx.Config.KeyMapConfig.Dialog.Globalsearch.ToggleScope = appcontext.KeyBinding{"S"}
	ctx.Config.KeyMapConfig.Favorites.Delete = appcontext.KeyBinding{"d"}
	ctx.Config.KeyMapConfig.Favorites.OpenRuns = appcontext.KeyBinding{"r"}
	return ctx
}

func TestFramedShellScopeDividerFocusLineAndHints(t *testing.T) {
	styles.SwitchTheme(styles.Github)
	dialog := NewFavoritesDialog(testDialogContext(), 160, 45)
	focusSeq := foregroundSeq(t, styles.GetTheme().Warning)

	rawInputView := dialog.View()
	inputView := ansi.Strip(rawInputView)
	if !strings.HasPrefix(inputView, "╭─ Favorites") {
		t.Fatalf("favorites dialog should open with framed Favorites title:\n%s", inputView)
	}
	inputLines := strings.Split(inputView, "\n")
	if strings.Contains(inputLines[2], "Favorites") {
		t.Fatalf("input divider should not repeat scope label on the right: %q", inputLines[2])
	}
	if !strings.Contains(inputView, "No saved favorites") {
		t.Fatalf("expected empty favorites state:\n%s", inputView)
	}
	rawInputLines := strings.Split(rawInputView, "\n")
	if !strings.Contains(rawInputLines[2], focusSeq) {
		t.Fatalf("expected input divider to carry focus highlight while input is focused: %q", rawInputLines[2])
	}
	if strings.Contains(rawInputLines[len(rawInputLines)-3], focusSeq) {
		t.Fatalf("results bottom divider should not carry focus highlight while input is focused: %q", rawInputLines[len(rawInputLines)-3])
	}
	if !strings.Contains(inputView, "S switch scope") || !strings.Contains(inputView, "enter focus results") {
		t.Fatalf("expected scope and focus-results hints in footer:\n%s", inputView)
	}

	dialog.focusToSearchResult()
	rawResultsView := dialog.View()
	resultsView := ansi.Strip(rawResultsView)
	rawResultsLines := strings.Split(rawResultsView, "\n")
	if strings.Contains(rawResultsLines[2], focusSeq) {
		t.Fatalf("input divider should dim when results are focused: %q", rawResultsLines[2])
	}
	if !strings.Contains(rawResultsLines[len(rawResultsLines)-4], focusSeq) {
		t.Fatalf("expected results bottom divider to carry focus highlight when results are focused: %q", rawResultsLines[len(rawResultsLines)-4])
	}
	for _, want := range []string{"S switch scope", "enter navigate", "d remove favorite", "r go to run history"} {
		if !strings.Contains(resultsView, want) {
			t.Errorf("expected footer hint %q when Favorites results are focused:\n%s", want, resultsView)
		}
	}

	// Switching to Jenkins scope updates the top-border title and hints, with a plain input divider.
	dialog.toggleScope()
	jenkinsView := ansi.Strip(dialog.View())
	if !strings.HasPrefix(jenkinsView, "╭─ Global Search") {
		t.Fatalf("jenkins scope should render framed Global Search title:\n%s", jenkinsView)
	}
	if jenkinsLines := strings.Split(jenkinsView, "\n"); strings.Contains(jenkinsLines[2], "Jenkins") {
		t.Fatalf("input divider should not show scope label on the right: %q", jenkinsLines[2])
	}
	if !strings.Contains(jenkinsView, "enter search") {
		t.Fatalf("expected enter search hint in Jenkins scope:\n%s", jenkinsView)
	}
	if !strings.Contains(jenkinsView, "Type a query and press Enter to search Jenkins") {
		t.Fatalf("expected initial Jenkins empty prompt:\n%s", jenkinsView)
	}
}

func TestLegacySearchNoticeAndExpandedHelp(t *testing.T) {
	styles.SwitchTheme(styles.Github)
	ctx := testDialogContext()
	dialog := NewGlobalSearchDialogCmp(ctx, 140, 40)
	dialog.isLegacySearch = true
	dialog.syncLayout()

	view := ansi.Strip(dialog.View())
	if !strings.Contains(view, "Legacy search enabled (server version < 2.492)") {
		t.Fatalf("expected legacy search notice in Jenkins scope:\n%s", view)
	}

	// Toggle expanded help via ctrl+g.
	dialog.Update(tea.KeyPressMsg{Code: 'g', Mod: tea.ModCtrl})
	expanded := ansi.Strip(dialog.View())
	if !strings.Contains(expanded, "ctrl+j focus down") || !strings.Contains(expanded, "ctrl+r clear input") {
		t.Fatalf("expected expanded help bindings after ctrl+g:\n%s", expanded)
	}

	// Favorites scope hides the Jenkins legacy notice.
	dialog.toggleScope()
	favView := ansi.Strip(dialog.View())
	if strings.Contains(favView, "Legacy search enabled") {
		t.Fatalf("favorites scope should not show Jenkins legacy search notice:\n%s", favView)
	}
}

func TestGlobalSearchResizeMatchesDimensionsWithoutOverflow(t *testing.T) {
	styles.SwitchTheme(styles.Github)
	dialog := NewFavoritesDialog(testDialogContext(), 160, 45)
	records := make([]store.FavoriteRecord, 0, 12)
	for i := range 12 {
		records = append(records, store.FavoriteRecord{
			Name: fmt.Sprintf("Platform » Services » Team-Alpha » deploy-service-%02d", i+1),
			URL:  fmt.Sprintf("http://jenkins/job/Platform/job/Services/job/Team-Alpha/job/deploy-service-%02d/", i+1),
			Kind: "job",
		})
	}
	dialog.Update(favoritesLoadedMsg{owner: dialog, records: records})
	dialog.focusToSearchResult()

	for _, sz := range []struct{ w, h int }{
		{160, 45},
		{100, 30},
		{80, 24},
		{50, 18},
		{40, 14},
		{28, 10},
	} {
		dialog.Update(tea.WindowSizeMsg{Width: sz.w, Height: sz.h})
		view := dialog.View()
		dimW, dimH := dialog.Dimensions()
		gotW, gotH := lipgloss.Width(view), lipgloss.Height(view)

		if gotW != dimW || gotH != dimH {
			t.Errorf("size %dx%d: View() = %dx%d, Dimensions() = %dx%d", sz.w, sz.h, gotW, gotH, dimW, dimH)
		}
		if gotW > sz.w {
			t.Errorf("size %dx%d: rendered width %d overflows window", sz.w, sz.h, gotW)
		}
		if gotH > max(3, sz.h-3) {
			t.Errorf("size %dx%d: rendered height %d exceeds overlay budget %d", sz.w, sz.h, gotH, max(3, sz.h-3))
		}
		for i, line := range strings.Split(view, "\n") {
			if lw := ansi.StringWidth(line); lw != gotW {
				t.Errorf("size %dx%d line %d width = %d, want %d: %q", sz.w, sz.h, i, lw, gotW, ansi.Strip(line))
			}
		}
	}
}

func TestGlobalSearchEmptyLoadingAndErrorStates(t *testing.T) {
	styles.SwitchTheme(styles.Github)
	dialog := NewFavoritesDialog(testDialogContext(), 120, 35)

	// Loading state
	dialog.favoritesLoading = true
	dialog.refreshFavorites()
	loadingView := ansi.Strip(dialog.View())
	if !strings.Contains(loadingView, "Loading favorites...") || !strings.Contains(loadingView, "Loading…") {
		t.Fatalf("expected favorites loading state:\n%s", loadingView)
	}

	// Error state
	dialog.Update(favoritesLoadedMsg{owner: dialog, err: errors.New("db locked")})
	errView := ansi.Strip(dialog.View())
	if !strings.Contains(errView, "Could not load favorites") || !strings.Contains(errView, "Error") {
		t.Fatalf("expected favorites error state:\n%s", errView)
	}
}

type deadlineRecordingTransport struct {
	sawDeadline bool
}

func (t *deadlineRecordingTransport) RoundTrip(request *http.Request) (*http.Response, error) {
	_, t.sawDeadline = request.Context().Deadline()
	return nil, fmt.Errorf("stop after inspecting request context")
}

func TestGlobalSearchUsesRequestDeadline(t *testing.T) {
	transport := &deadlineRecordingTransport{}
	jenkins := gojenkins.CreateJenkins(&http.Client{Transport: transport}, "http://jenkins")
	dialog := &GlobalSearchDialogCmp{
		ctx:            &appcontext.ProgramContext{Jenkins: jenkins},
		isLegacySearch: true,
	}

	_ = dialog.fetchGlobalSearchResults("demo")()

	if !transport.sawDeadline {
		t.Fatal("global search Jenkins request had no deadline")
	}
}

func TestModernAndLegacyJenkinsSearchFlow(t *testing.T) {
	styles.SwitchTheme(styles.Github)

	t.Run("modern_search", func(t *testing.T) {
		server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			w.Header().Set("Content-Type", "application/json")
			_, _ = w.Write([]byte(`{"suggestions":[
				{"name":"DevTeam » Frontend » mobile-app","group":"Items","type":"org.jenkinsci.plugins.workflow.job.WorkflowJob","icon":"symbol-status-blue","url":"/job/DevTeam/job/Frontend/job/mobile-app/"},
				{"name":"DevTeam » Backend","group":"Items","type":"com.cloudbees.hudson.plugins.folder.Folder","url":"/job/DevTeam/job/Backend/"}
			]}`))
		}))
		defer server.Close()

		ctx := testDialogContext()
		ctx.Jenkins = gojenkins.CreateJenkins(server.Client(), server.URL)
		dialog := NewGlobalSearchDialogCmp(ctx, 120, 35)
		dialog.isLegacySearch = false

		msg := dialog.fetchGlobalSearchResults("mobile")()
		dialog.Update(msg)

		if dialog.focusedView != SearchRresult {
			t.Fatalf("expected results to auto-focus after fetch, got %v", dialog.focusedView)
		}
		view := ansi.Strip(dialog.View())
		for _, want := range []string{"2 items", "mobile-app", "DevTeam » Frontend", "Pipeline", "Backend", "Folder", "1/2"} {
			if !strings.Contains(view, want) {
				t.Errorf("modern search view missing %q:\n%s", want, view)
			}
		}

		_, cmd := dialog.Update(tea.KeyPressMsg{Code: tea.KeyEnter})
		sel, ok := cmd().(SearchResultItemSelectedMsg)
		if !ok || sel.Target.Kind != jobref.KindPipeline || sel.Target.URL != server.URL+"/job/DevTeam/job/Frontend/job/mobile-app/" {
			t.Fatalf("unexpected selection target: %#v", sel)
		}
	})

	t.Run("legacy_search_and_resolve", func(t *testing.T) {
		server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			switch {
			case strings.Contains(r.URL.Path, "/search/suggest"):
				w.Header().Set("Content-Type", "application/json")
				_, _ = w.Write([]byte(`{"suggestions":[{"name":"legacy-app"}]}`))
			case r.URL.Path == "/search/":
				http.Redirect(w, r, "/job/DevTeam/job/legacy-app/", http.StatusFound)
			default:
				w.WriteHeader(http.StatusOK)
			}
		}))
		defer server.Close()

		ctx := testDialogContext()
		ctx.Jenkins = gojenkins.CreateJenkins(server.Client(), server.URL)
		dialog := NewGlobalSearchDialogCmp(ctx, 120, 35)
		dialog.isLegacySearch = true

		msg := dialog.fetchGlobalSearchResults("legacy")()
		dialog.Update(msg)

		view := ansi.Strip(dialog.View())
		if !strings.Contains(view, "Legacy search enabled (server version < 2.492)") || !strings.Contains(view, "legacy-app") {
			t.Fatalf("legacy search view missing notice or item:\n%s", view)
		}

		_, cmd := dialog.Update(tea.KeyPressMsg{Code: tea.KeyEnter})
		sel, ok := cmd().(SearchResultItemSelectedMsg)
		if !ok || sel.Target.Kind != jobref.KindUnknown || !strings.HasSuffix(sel.Target.URL, "/job/DevTeam/job/legacy-app/") {
			t.Fatalf("unexpected legacy resolved target: %#v", sel)
		}
	})

	t.Run("search_error_emits_error_msg", func(t *testing.T) {
		ctx := testDialogContext()
		dialog := NewGlobalSearchDialogCmp(ctx, 120, 35)
		_, cmd := dialog.Update(searchFetchedMsg{owner: dialog, request: dialog.request, err: errors.New("boom")})
		errMsg, ok := cmd().(util.ErrorMsg)
		if !ok || errMsg.Title != "Could not get result" {
			t.Fatalf("expected util.ErrorMsg, got %#v", errMsg)
		}
	})
}

func TestFavoriteRemovalPersistsAndNotifies(t *testing.T) {
	styles.SwitchTheme(styles.Github)
	db := store.NewForServer(t.TempDir(), "local")
	if err := db.AddFavorite(store.FavoriteRecord{URL: "http://jenkins/job/DevTeam/job/Backend/", Name: "Backend", Kind: "folder"}); err != nil {
		t.Fatalf("AddFavorite: %v", err)
	}
	if err := db.AddFavorite(store.FavoriteRecord{URL: "http://jenkins/job/DevTeam/job/mobile-app/", Name: "mobile-app", Kind: "job"}); err != nil {
		t.Fatalf("AddFavorite: %v", err)
	}

	ctx := testDialogContext()
	ctx.RunStore = db
	dialog := NewFavoritesDialog(ctx, 120, 35)
	dialog.Update(dialog.loadFavorites()())
	dialog.focusToSearchResult()

	if shown, total := dialog.searchResultModel.counts(); shown != 2 || total != 2 {
		t.Fatalf("initial favorites counts = (%d, %d), want (2, 2)", shown, total)
	}

	_, removeCmd := dialog.Update(tea.KeyPressMsg{Code: 'd', Text: "d"})
	if removeCmd == nil {
		t.Fatal("d key produced no remove command")
	}
	removedMsg := removeCmd()
	_, afterCmd := dialog.Update(removedMsg)
	if afterCmd == nil {
		t.Fatal("favoriteRemovedMsg produced no follow-up command")
	}

	remaining, err := db.GetAllFavorites()
	if err != nil {
		t.Fatalf("GetAllFavorites: %v", err)
	}
	if len(remaining) != 1 {
		t.Fatalf("remaining favorites in DB = %d, want 1", len(remaining))
	}
}

func TestGlobalSearchKeepsTransparentCanvasExceptSelectedRow(t *testing.T) {
	styles.SwitchTheme(styles.Github)
	dialog := NewFavoritesDialog(testDialogContext(), 120, 35)
	dialog.Update(favoritesLoadedMsg{owner: dialog, records: []store.FavoriteRecord{
		{Name: "Backend", URL: "http://jenkins/job/DevTeam/job/Backend/", Kind: "folder"},
		{Name: "mobile-app", URL: "http://jenkins/job/DevTeam/job/mobile-app/", Kind: "job"},
	}})

	// While input is focused (no selected row), no cell may paint a background SGR.
	if view := dialog.View(); strings.Contains(view, "[48;") || strings.Contains(view, ";48;") {
		t.Fatalf("unfocused dialog painted a background SGR instead of staying transparent:\n%q", view)
	}

	// When results are focused, only the selected row's two lines carry SelectedBackground.
	dialog.focusToSearchResult()
	bgLines := 0
	for _, line := range strings.Split(dialog.View(), "\n") {
		if strings.Contains(line, "[48;") || strings.Contains(line, ";48;") {
			bgLines++
		}
	}
	if bgLines != rowHeight {
		t.Fatalf("expected exactly %d lines with selection background, got %d", rowHeight, bgLines)
	}
}

func TestAppliedFavoritesFilterKeepsSelectedMatchVisibleOnShortTerminal(t *testing.T) {
	styles.SwitchTheme(styles.Github)

	for _, height := range []int{11, 10, 9, 8} {
		t.Run(fmt.Sprintf("160x%d", height), func(t *testing.T) {
			ctx := testDialogContext()
			dialog := NewFavoritesDialog(ctx, 160, height)
			dialog.Update(favoritesLoadedMsg{owner: dialog, records: []store.FavoriteRecord{
				{Name: "Backend", URL: "http://jenkins/job/DevTeam/job/Backend/", Kind: "folder"},
				{Name: "mobile-app", URL: "http://jenkins/job/DevTeam/job/Frontend/job/mobile-app/", Kind: "job"},
			}})

			// Focus Favorites results, start inline filter with "/", type "mobile", apply with Enter.
			dialog.Update(tea.KeyPressMsg{Code: tea.KeyEnter})
			dialog.Update(tea.KeyPressMsg{Code: '/', Text: "/"})
			for _, r := range "mobile" {
				dialog.Update(tea.KeyPressMsg{Code: r, Text: string(r)})
			}
			dialog.Update(tea.KeyPressMsg{Code: tea.KeyEnter})

			if !dialog.searchResultModel.HasActiveFilter() || dialog.searchResultModel.IsFiltering() {
				t.Fatalf("expected applied filter state, got filtering=%v active=%v",
					dialog.searchResultModel.IsFiltering(), dialog.searchResultModel.HasActiveFilter())
			}

			view := ansi.Strip(dialog.View())
			if !strings.Contains(view, "▸") || !strings.Contains(view, "mobile-app") {
				t.Fatalf("applied Favorites filter hid selected match at 160x%d:\n%s", height, view)
			}
			if height >= 9 && !strings.Contains(view, "DevTeam » Frontend") {
				t.Fatalf("expected full 2-line selected match (including breadcrumb) at 160x%d:\n%s", height, view)
			}
			if !strings.Contains(view, "1/2 items") {
				t.Fatalf("expected filtered count in top border at 160x%d:\n%s", height, view)
			}
			if gotH := lipgloss.Height(view); gotH > max(3, height-3) {
				t.Fatalf("dialog height %d exceeded overlay budget %d at 160x%d", gotH, max(3, height-3), height)
			}
		})
	}
}

func TestAppliedJenkinsFilterKeepsSelectedMatchVisibleOnTenLineTerminal(t *testing.T) {
	styles.SwitchTheme(styles.Github)
	ctx := testDialogContext()
	ctx.Jenkins = gojenkins.CreateJenkins(nil, "http://jenkins")
	dialog := NewGlobalSearchDialogCmp(ctx, 120, 10)
	dialog.isLegacySearch = false
	dialog.Update(searchFetchedMsg{
		owner:   dialog,
		request: dialog.request,
		items: []resultItem{
			NewSearchResultItem(&gojenkins.Suggestion{Name: "DevTeam » alpha", URL: "/job/DevTeam/job/alpha/"}),
			NewSearchResultItem(&gojenkins.Suggestion{Name: "DevTeam » beta", URL: "/job/DevTeam/job/beta/"}),
		},
	})

	dialog.Update(tea.KeyPressMsg{Code: '/', Text: "/"})
	for _, r := range "beta" {
		dialog.Update(tea.KeyPressMsg{Code: r, Text: string(r)})
	}
	dialog.Update(tea.KeyPressMsg{Code: tea.KeyEnter})

	view := ansi.Strip(dialog.View())
	if !strings.Contains(view, "▸") || !strings.Contains(view, "beta") {
		t.Fatalf("applied Jenkins filter hid selected match on 10-line terminal:\n%s", view)
	}
	_, cmd := dialog.Update(tea.KeyPressMsg{Code: tea.KeyEnter})
	sel, ok := cmd().(SearchResultItemSelectedMsg)
	if !ok || !strings.HasSuffix(sel.Target.URL, "/job/DevTeam/job/beta/") {
		t.Fatalf("Enter selected %#v, want visible match beta", sel)
	}
}
