package globalsearch

import (
	stdctx "context"
	"fmt"
	"image/color"
	"strings"

	"github.com/atm1020/jenktui/src/context"
	"github.com/atm1020/jenktui/src/store"
	"github.com/atm1020/jenktui/src/ui/block"
	"github.com/atm1020/jenktui/src/ui/dialogshell"
	"github.com/atm1020/jenktui/src/ui/styles"
	"github.com/atm1020/jenktui/src/ui/util"

	"charm.land/bubbles/v2/help"
	"charm.land/bubbles/v2/key"
	tea "charm.land/bubbletea/v2"
	"github.com/charmbracelet/x/ansi"
)

type FocusedView int

const (
	SearchInput FocusedView = iota
	SearchRresult
)

// minimum server version that supports new global search
const newGlobalSearchReleasedServerVersion = "2.492"

const (
	defaultDialogHeight = 22
	minDialogHeight     = 12
	maxDialogHeight     = 32
)

var (
	filterApplyBinding  = key.NewBinding(key.WithKeys("enter"), key.WithHelp("enter", "apply filter"))
	filterCancelBinding = key.NewBinding(key.WithKeys("esc"), key.WithHelp("esc", "cancel"))
)

type searchFetchedMsg struct {
	owner   *GlobalSearchDialogCmp
	request uint64
	items   []resultItem
	err     error
}

type GlobalSearchDialogCmp struct {
	ctx                 *context.ProgramContext
	wWidth              int
	wHeight             int
	keyMap              SearchInputKeyMap
	help                help.Model
	focusedView         FocusedView
	searchResultModel   *SearchResultModel
	searchInputModel    *SearchInputModel
	isLegacySearch      bool
	favoritesScope      bool
	favoriteKeys        favoriteKeys
	favorites           []store.FavoriteRecord
	favoritesLoading    bool
	favoritesError      error
	appWidth, appHeight int
	request             uint64
	cancelSearch        stdctx.CancelFunc
}

func NewGlobalSearchDialogCmp(ctx *context.ProgramContext, width, height int) *GlobalSearchDialogCmp {
	return newSearchDialog(ctx, width, height, false)
}

func NewFavoritesDialog(ctx *context.ProgramContext, width, height int) *GlobalSearchDialogCmp {
	return newSearchDialog(ctx, width, height, true)
}

func newSearchDialog(ctx *context.ProgramContext, width, height int, favoritesScope bool) *GlobalSearchDialogCmp {
	keymapConf := ctx.Config.KeyMapConfig.Dialog.Globalsearch
	keymap := UserSearchInputKeyMap(keymapConf)

	m := &GlobalSearchDialogCmp{
		appWidth:          width,
		appHeight:         height,
		favoritesScope:    favoritesScope,
		favoriteKeys:      newFavoriteKeys(ctx.Config.KeyMapConfig.Favorites),
		favoritesLoading:  ctx.RunStore != nil,
		help:              help.New(),
		keyMap:            keymap,
		ctx:               ctx,
		focusedView:       SearchInput,
		searchResultModel: NewSearcResultModel(ctx, 1, 1, keymapConf),
		searchInputModel:  NewSearchInputModel(keymapConf),
		isLegacySearch:    ctx.Jenkins != nil && !ctx.Jenkins.IsVersionGreaterOrEqual(newGlobalSearchReleasedServerVersion),
	}
	m.syncLayout()
	m.updateScopeInput()
	return m
}

func (m *GlobalSearchDialogCmp) Init() tea.Cmd {
	cmds := []tea.Cmd{m.searchInputModel.Init(), m.loadFavorites()}
	if m.favoritesScope && m.favoritesLoading {
		cmds = append(cmds, m.searchResultModel.startLoading("Loading favorites..."))
	}
	return tea.Batch(cmds...)
}

func (m *GlobalSearchDialogCmp) Update(msg tea.Msg) (util.JenkTuiDialogModel, tea.Cmd) {
	switch msg := msg.(type) {
	case tea.KeyPressMsg:
		return m, m.handleKeyPressMsg(msg)
	case tea.WindowSizeMsg:
		return m, m.resize(msg)
	case SearchResultItemSelectedMsg:
		return m, util.CmdHandler(util.OpenJobTargetMsg{Target: msg.Target})
	case searchFetchedMsg:
		return m, m.handleSearchFetched(msg)
	case favoritesLoadedMsg:
		return m, m.handleFavoritesLoaded(msg)
	case favoriteRemovedMsg:
		return m, m.handleFavoriteRemoved(msg)
	}
	before := m.searchInputModel.textInput.Value()
	cmd := m.updateComponents(msg)
	m.refreshOnInputChange(before)
	return m, cmd
}

type dialogLayout struct {
	outerW, outerH    int
	innerW, innerH    int
	padX, contentW    int
	resultsH          int
	showInputDivider  bool
	showBottomDivider bool
	helpLines         []string
	showLegacyNotice  bool
}

func (m *GlobalSearchDialogCmp) View() string {
	layout := m.computeLayout()

	t := styles.GetTheme()
	base := t.S().Base

	searchLineColor := t.Border
	resultLineColor := t.Warning
	if m.focusedView == SearchInput {
		searchLineColor = t.Warning
		resultLineColor = t.Border
	}

	padLine := func(s string) string {
		if layout.padX == 0 {
			return ansi.Truncate(s, layout.innerW, "")
		}
		return strings.Repeat(" ", layout.padX) + ansi.Truncate(s, layout.contentW, "")
	}

	parts := []string{
		padLine(m.searchInputModel.View()),
	}
	if layout.showInputDivider {
		parts = append(parts, m.focusDivider(layout.innerW, searchLineColor))
	}
	parts = append(parts, m.searchResultModel.View())
	if layout.showBottomDivider {
		parts = append(parts, m.focusDivider(layout.innerW, resultLineColor))
	}
	for _, line := range layout.helpLines {
		parts = append(parts, padLine(line))
	}

	if layout.showLegacyNotice {
		notice := fmt.Sprintf("Legacy search enabled (server version < %s)", newGlobalSearchReleasedServerVersion)
		parts = append(parts,
			m.focusDivider(layout.innerW, t.FaintBorder),
			padLine(base.Foreground(t.Warning).Italic(true).Render(ansi.Truncate(notice, layout.contentW, "…"))),
		)
	}

	bottomRight := ""
	if pos := m.searchResultModel.positionText(); pos != "" {
		bottomRight = base.Foreground(t.SubtleText).Render(pos)
	}

	return block.RenderFrame(block.FrameOpts{
		Title:       m.dialogTitle(),
		Right:       m.topSubtitle(),
		BottomRight: bottomRight,
		Width:       layout.outerW,
		Height:      layout.outerH,
		Active:      true,
	}, strings.Join(parts, "\n"))
}

func (m *GlobalSearchDialogCmp) UpdateFooter() tea.Cmd {
	return util.CmdFooterUrl("Global Search")
}

func (m *GlobalSearchDialogCmp) CleanUp() tea.Cmd {
	m.stopSearch()
	m.searchInputModel.textInput.Blur()
	return nil
}

func (m *GlobalSearchDialogCmp) Dimensions() (int, int) {
	return m.wWidth, m.wHeight
}

func (m *GlobalSearchDialogCmp) KeyMap() help.KeyMap {
	return m.keyMap
}

func (m *GlobalSearchDialogCmp) dialogTitle() string {
	if m.favoritesScope {
		return "Favorites"
	}
	return "Global Search"
}

func (m *GlobalSearchDialogCmp) topSubtitle() string {
	t := styles.GetTheme()
	base := t.S().Base
	if m.searchResultModel.isLoading {
		return base.Foreground(t.SubtleText).Render("Loading…")
	}
	if m.searchResultModel.errorText != "" && len(m.searchResultModel.items) == 0 {
		return base.Foreground(t.Error).Render("Error")
	}
	shown, total := m.searchResultModel.counts()
	if total == 0 {
		return ""
	}
	var label string
	switch {
	case m.searchResultModel.HasActiveFilter() || shown != total:
		label = fmt.Sprintf("%d/%d items", shown, total)
	case total == 1:
		label = "1 item"
	default:
		label = fmt.Sprintf("%d items", total)
	}
	return base.Foreground(t.SubtleText).Render(label)
}

func (m *GlobalSearchDialogCmp) showLegacyNotice() bool {
	return m.isLegacySearch && !m.favoritesScope
}

func (m *GlobalSearchDialogCmp) outerWidth() int {
	return dialogshell.Width(m.appWidth)
}

func (m *GlobalSearchDialogCmp) outerHeight() int {
	if m.appHeight <= 0 {
		return defaultDialogHeight
	}
	maxH := dialogshell.MaxOverlayHeight(m.appHeight)
	preferred := max(dialogshell.Height(m.appHeight)+6, m.appHeight*2/3)
	clamped := clampInt(preferred, minDialogHeight, maxDialogHeight)
	return min(maxH, clamped)
}

func (m *GlobalSearchDialogCmp) syncLayout() {
	m.computeLayout()
}

func (m *GlobalSearchDialogCmp) computeLayout() dialogLayout {
	outerW := m.outerWidth()
	outerH := m.outerHeight()
	m.wWidth = outerW
	m.wHeight = outerH

	innerW := dialogshell.InnerWidth(outerW)
	innerH := max(1, outerH-dialogshell.VerticalFrame)
	padX := min(dialogshell.HorizontalPadding, max(0, (innerW-1)/2))
	contentW := max(1, innerW-padX*2)

	m.searchInputModel.SetWidth(max(4, contentW-ansi.StringWidth(queryInputPrompt)))

	showInputDivider := innerH >= 3
	topChrome := 1
	if showInputDivider {
		topChrome++
	}
	availAfterTop := max(1, innerH-topChrome)

	// Reserve space for at least one visible result row (plus the filter bar
	// when filtering fits) before spending lines on optional help chrome.
	desiredMinResults := rowHeight
	if m.searchResultModel.filterState != filterUnfiltered {
		desiredMinResults = rowHeight + 1
	}
	minResultsH := min(availAfterTop, desiredMinResults)
	optionalBudget := max(0, availAfterTop-minResultsH)

	showLegacy := false
	if m.showLegacyNotice() && optionalBudget >= 2 {
		showLegacy = true
		optionalBudget -= 2
	}

	var helpLines []string
	showBottomDivider := false
	rawHelp := m.renderHelp(contentW)
	if rawHelp != "" {
		allHelp := strings.Split(rawHelp, "\n")
		switch {
		case optionalBudget >= len(allHelp)+1:
			showBottomDivider = true
			helpLines = allHelp
			optionalBudget -= len(allHelp) + 1
		case optionalBudget >= 2:
			showBottomDivider = true
			helpLines = allHelp[:optionalBudget-1]
			optionalBudget = 0
		case optionalBudget == 1:
			showBottomDivider = true
			optionalBudget = 0
		}
	} else if optionalBudget >= 1 {
		showBottomDivider = true
		optionalBudget--
	}

	resultsH := max(1, minResultsH+optionalBudget)
	m.searchResultModel.setSize(innerW, resultsH)

	return dialogLayout{
		outerW:            outerW,
		outerH:            outerH,
		innerW:            innerW,
		innerH:            innerH,
		padX:              padX,
		contentW:          contentW,
		resultsH:          resultsH,
		showInputDivider:  showInputDivider,
		showBottomDivider: showBottomDivider,
		helpLines:         helpLines,
		showLegacyNotice:  showLegacy,
	}
}

func (m *GlobalSearchDialogCmp) renderHelp(contentW int) string {
	m.help.Styles = help.DefaultStyles(styles.GetTheme().IsDark())
	m.help.SetWidth(contentW)

	if m.focusedView == SearchRresult && m.searchResultModel.IsFiltering() {
		return m.help.ShortHelpView([]key.Binding{filterApplyBinding, filterCancelBinding})
	}

	var keyMap help.KeyMap
	if m.focusedView == SearchInput {
		inputKeys := m.searchInputModel.keyMap
		if m.favoritesScope {
			inputKeys.Search.SetHelp(inputKeys.Search.Help().Key, "focus results")
		}
		keyMap = inputKeys
	} else {
		keyMap = m.searchResultModel.keyMap
	}

	out := m.help.View(keyMap)
	if m.favoritesScope && m.focusedView == SearchRresult {
		if actions := m.help.ShortHelpView([]key.Binding{m.favoriteKeys.remove, m.favoriteKeys.runs}); actions != "" {
			out += "\n" + actions
		}
	}
	return out
}

func (m *GlobalSearchDialogCmp) focusDivider(width int, lineColor color.Color) string {
	if width <= 0 {
		return ""
	}
	return styles.GetTheme().S().Base.Foreground(lineColor).Render(strings.Repeat("─", width))
}

func (m *GlobalSearchDialogCmp) resize(msg tea.WindowSizeMsg) tea.Cmd {
	m.appWidth, m.appHeight = msg.Width, msg.Height
	m.syncLayout()
	return nil
}

func (m *GlobalSearchDialogCmp) updateComponents(msg tea.Msg) tea.Cmd {
	var cmds []tea.Cmd
	var cmd tea.Cmd

	_, cmd = m.searchInputModel.Update(msg)
	cmds = append(cmds, cmd)

	_, cmd = m.searchResultModel.Update(msg)
	cmds = append(cmds, cmd)

	return tea.Batch(cmds...)
}

func (m *GlobalSearchDialogCmp) fetchGlobalSearchResults(query string) tea.Cmd {
	m.stopSearch()
	ctx, cancel := m.ctx.RequestContext()
	m.cancelSearch = cancel
	jenkins, legacy, request := m.ctx.Jenkins, m.isLegacySearch, m.request
	return func() tea.Msg {
		defer cancel()
		msg := searchFetchedMsg{owner: m, request: request}
		if legacy {
			result, err := jenkins.GlobalSearchLegacy(ctx, query)
			msg.err = err
			if err == nil {
				for _, item := range result.Suggestions {
					msg.items = append(msg.items, LegacySearchResultItem{LegacySuggestion: item})
				}
			}
		} else {
			result, err := jenkins.GlobalSearch(ctx, query)
			msg.err = err
			if err == nil {
				for _, item := range result.Suggestions {
					msg.items = append(msg.items, NewSearchResultItem(item))
				}
			}
		}
		return msg
	}
}

func (m *GlobalSearchDialogCmp) stopSearch() {
	m.request++
	if m.cancelSearch != nil {
		m.cancelSearch()
		m.cancelSearch = nil
	}
}

func (m *GlobalSearchDialogCmp) startSearch() tea.Cmd {
	query := strings.TrimSpace(m.searchInputModel.textInput.Value())
	if query == "" || m.ctx.Jenkins == nil {
		return nil
	}
	m.searchResultModel.setItems(nil)
	return tea.Batch(m.searchResultModel.handleFetchResults(), m.fetchGlobalSearchResults(query))
}

func (m *GlobalSearchDialogCmp) handleKeyPressMsg(msg tea.KeyPressMsg) tea.Cmd {
	if key.Matches(msg, m.keyMap.ToggleScope) {
		return m.toggleScope()
	}
	// While the results list is capturing a filter query, every key belongs to it
	// (typing, enter to apply, esc to cancel). Route straight to it so the dialog's
	// own focus/quit bindings don't steal keystrokes.
	if m.focusedView == SearchRresult && m.searchResultModel.IsFiltering() {
		_, cmd := m.searchResultModel.Update(msg)
		m.syncLayout()
		return cmd
	}

	if key.Matches(msg, m.keyMap.Help) {
		m.help.ShowAll = !m.help.ShowAll
		m.syncLayout()
		return nil
	}

	if key.Matches(msg, m.keyMap.Quit) {
		return util.CmdHandler(util.CloseDialogMsg{Dialog: m})
	}

	if key.Matches(msg, m.keyMap.ToggleFocus) {
		if m.focusedView == SearchInput {
			return m.focusToSearchResult()
		}
		return m.focusToSearchInput()
	}

	if key.Matches(msg, m.keyMap.FocusDown) {
		if m.focusedView == SearchInput {
			return m.focusToSearchResult()
		}
		return nil
	}

	if key.Matches(msg, m.keyMap.FocusUp) {
		if m.focusedView == SearchRresult {
			return m.focusToSearchInput()
		}
		return nil
	}

	if m.focusedView == SearchInput {
		return m.handleInputKey(msg)
	}
	if m.favoritesScope {
		if cmd, handled := m.handleFavoriteAction(msg); handled {
			return cmd
		}
	}
	_, cmd := m.searchResultModel.Update(msg)
	m.syncLayout()
	return cmd
}

func (m *GlobalSearchDialogCmp) handleInputKey(msg tea.KeyPressMsg) tea.Cmd {
	if key.Matches(msg, m.searchInputModel.keyMap.Search) {
		if m.favoritesScope {
			if len(m.searchResultModel.filtered) > 0 {
				return m.focusToSearchResult()
			}
			return nil
		}
		return m.startSearch()
	}
	before := m.searchInputModel.textInput.Value()
	_, cmd := m.searchInputModel.Update(msg)
	m.refreshOnInputChange(before)
	return cmd
}

func (m *GlobalSearchDialogCmp) refreshOnInputChange(before string) {
	if before == m.searchInputModel.textInput.Value() {
		return
	}
	if m.favoritesScope {
		m.refreshFavorites()
	} else if m.searchResultModel.isLoading {
		m.stopSearch()
		m.searchResultModel.isLoading = false
	}
}

func (m *GlobalSearchDialogCmp) handleSearchFetched(msg searchFetchedMsg) tea.Cmd {
	if msg.owner != m || msg.request != m.request || m.favoritesScope {
		return nil
	}
	m.searchResultModel.setItems(msg.items)
	m.searchResultModel.emptyText = "No Jenkins results found"
	if msg.err != nil {
		return util.CmdHandler(util.ErrorMsg{Title: "Could not get result", Error: msg.err})
	}
	if len(msg.items) > 0 {
		return m.focusToSearchResult()
	}
	return nil
}

func (m *GlobalSearchDialogCmp) focusToSearchResult() tea.Cmd {
	if m.focusedView == SearchRresult {
		return nil
	}
	m.searchInputModel.textInput.Blur()
	m.focusedView = SearchRresult
	m.searchResultModel.setFocused(true)
	m.syncLayout()
	return nil
}

func (m *GlobalSearchDialogCmp) focusToSearchInput() tea.Cmd {
	if m.focusedView == SearchInput {
		return nil
	}
	cmd := m.searchInputModel.textInput.Focus()
	m.focusedView = SearchInput
	m.searchResultModel.setFocused(false)
	m.syncLayout()
	return cmd
}
