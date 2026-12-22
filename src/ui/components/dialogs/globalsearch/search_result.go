package globalsearch

import (
	"fmt"
	"strings"

	"github.com/atm1020/jenktui/src/context"
	"github.com/atm1020/jenktui/src/jobref"
	"github.com/atm1020/jenktui/src/ui/dialogshell"
	"github.com/atm1020/jenktui/src/ui/styles"
	"github.com/atm1020/jenktui/src/ui/util"

	"charm.land/bubbles/v2/key"
	"charm.land/bubbles/v2/spinner"
	"charm.land/bubbles/v2/textinput"
	tea "charm.land/bubbletea/v2"
	"charm.land/lipgloss/v2"
	"charm.land/log/v2"
	"github.com/atm1020/gojenkins"
	"github.com/charmbracelet/x/ansi"
)

const resultFilterPrompt = "Find: "

// SearchResultItemSelectedMsg carries the navigation target of the picked
// result. Modern Jenkins search reports each suggestion's class, so a
// searched-for folder keeps its classification instead of being rediscovered.
// HandleJobTarget rejects non-item URLs; destinations classify unknown kinds.
type SearchResultItemSelectedMsg struct {
	Target jobref.Target
}

type resultItem interface {
	FilterValue() string
}

type SearchResultItem struct {
	*gojenkins.Suggestion
}

func (d SearchResultItem) FilterValue() string {
	return d.Name
}

func (d SearchResultItem) Title() string {
	return d.Name
}

func (d SearchResultItem) Description() string {
	return fmt.Sprintf("%s [%s]", d.Group, d.URL)
}

func NewSearchResultItem(suggestion *gojenkins.Suggestion) SearchResultItem {
	return SearchResultItem{
		Suggestion: suggestion,
	}
}

type LegacySearchResultItem struct {
	*gojenkins.LegacySuggestion
}

func (d LegacySearchResultItem) FilterValue() string { return d.Name }
func (d LegacySearchResultItem) Title() string       { return d.Name }
func (d LegacySearchResultItem) Description() string {
	return fmt.Sprintf("Items [%s]", d.URL)
}

type filterState uint8

const (
	filterUnfiltered filterState = iota
	filterTyping
	filterApplied
)

type SearchResultModel struct {
	wWidth      int
	wHeight     int
	items       []resultItem
	filtered    []resultItem
	cursor      int
	yOffset     int
	filterState filterState
	filterInput textinput.Model
	filterQuery string
	keyMap      SearchResultKeyMap
	spinner     spinner.Model
	isLoading   bool
	loadingText string
	focused     bool
	emptyText   string
	errorText   string
	ctx         *context.ProgramContext
}

func NewSearcResultModel(ctx *context.ProgramContext, width, height int, keymapConf context.GlobalsearchDialogKeyMapConfig) *SearchResultModel {
	spin := spinner.New()
	spin.Spinner = spinner.Dot
	spin.Style = styles.GetTheme().S().Base.Foreground(styles.GetTheme().Primary)

	fi := textinput.New()
	fi.Prompt = resultFilterPrompt
	fi.Placeholder = "Filter results..."
	fi.CharLimit = 64
	fi.SetWidth(max(4, width-dialogshell.HorizontalPadding*2-ansi.StringWidth(resultFilterPrompt)))
	applyDialogInputStyles(&fi, resultFilterPrompt)

	return &SearchResultModel{
		wWidth:      max(1, width),
		wHeight:     max(1, height),
		keyMap:      UserSearchResultKeyMap(keymapConf),
		filterInput: fi,
		spinner:     spin,
		loadingText: "Searching...",
		ctx:         ctx,
		emptyText:   "No results found",
	}
}

func (s *SearchResultModel) Init() tea.Cmd {
	return nil
}

func (s *SearchResultModel) Update(msg tea.Msg) (*SearchResultModel, tea.Cmd) {
	switch msg := msg.(type) {
	case tea.WindowSizeMsg:
		return s, s.handleWindowSize(msg)
	case tea.KeyPressMsg:
		return s, s.handleKeyPress(msg)
	case spinner.TickMsg:
		return s, s.handleSpinnerTick(msg)
	default:
		return s, s.updateFilterInput(msg)
	}
}

func (s *SearchResultModel) View() string {
	t := styles.GetTheme()
	base := t.S().Base
	s.spinner.Style = base.Foreground(t.Primary)

	if s.isLoading {
		label := s.loadingText
		if label == "" {
			label = "Searching..."
		}
		body := lipgloss.JoinHorizontal(
			lipgloss.Left,
			s.spinner.View(),
			base.Render(" "+label),
		)
		return s.renderCenteredState(body, s.wHeight)
	}

	if s.errorText != "" && len(s.items) == 0 {
		msg := base.Foreground(t.Error).Render(ansi.Truncate(s.errorText, max(1, s.wWidth-4), "…"))
		return s.renderCenteredState(msg, s.wHeight)
	}

	if len(s.items) == 0 {
		msg := base.Foreground(t.SubtleText).Italic(true).Render(ansi.Truncate(s.emptyText, max(1, s.wWidth-4), "…"))
		return s.renderCenteredState(msg, s.wHeight)
	}

	div := base.Foreground(t.FaintBorder).Render(strings.Repeat("─", s.wWidth))
	lines := make([]string, 0, s.wHeight)
	filterH := s.filterHeaderLines()
	if filterH > 0 {
		lines = append(lines, s.renderFilterBar())
		if filterH >= 2 {
			lines = append(lines, div)
		}
	}

	bodyH := max(1, s.wHeight-len(lines))
	if len(s.filtered) == 0 {
		if len(lines) < s.wHeight {
			msg := base.Foreground(t.SubtleText).Italic(true).Render(ansi.Truncate("No matching results", max(1, s.wWidth-4), "…"))
			lines = append(lines, strings.Split(s.renderCenteredState(msg, bodyH), "\n")...)
		}
		if len(lines) > s.wHeight {
			lines = lines[:s.wHeight]
		}
		return strings.Join(lines, "\n")
	}

	s.ensureCursorVisible()
	end := min(s.yOffset+s.visibleItemCount(), len(s.filtered))
	for i := s.yOffset; i < end; i++ {
		if i > s.yOffset {
			lines = append(lines, div)
		}
		selected := s.focused && i == s.cursor
		lines = append(lines, strings.Split(renderResultRow(s.filtered[i], s.wWidth, selected), "\n")...)
	}

	blank := strings.Repeat(" ", s.wWidth)
	for len(lines) < s.wHeight {
		lines = append(lines, blank)
	}
	if len(lines) > s.wHeight {
		lines = lines[:s.wHeight]
	}
	return strings.Join(lines, "\n")
}

func (s *SearchResultModel) renderCenteredState(content string, height int) string {
	return lipgloss.Place(
		s.wWidth,
		max(1, height),
		lipgloss.Center,
		lipgloss.Center,
		content,
	)
}

func (s *SearchResultModel) renderFilterBar() string {
	t := styles.GetTheme()
	base := t.S().Base
	padX := min(dialogshell.HorizontalPadding, max(0, (s.wWidth-1)/2))
	avail := max(1, s.wWidth-padX*2)

	var text string
	if s.filterState == filterTyping {
		applyDialogInputStyles(&s.filterInput, resultFilterPrompt)
		text = ansi.Truncate(s.filterInput.View(), avail, "")
	} else {
		label := fmt.Sprintf("Filter: %q  (Esc clears)", strings.TrimSpace(s.filterQuery))
		text = base.Foreground(t.SubtleText).Render(ansi.Truncate(label, avail, "…"))
	}

	padLeft := strings.Repeat(" ", padX)
	rightW := max(0, s.wWidth-padX-ansi.StringWidth(text))
	return padLeft + text + strings.Repeat(" ", rightW)
}

func (s *SearchResultModel) filterHeaderLines() int {
	switch s.filterState {
	case filterUnfiltered:
		return 0
	case filterTyping:
		if s.wHeight >= rowHeight+2 {
			return 2
		}
		return 1
	case filterApplied:
		if len(s.filtered) == 0 {
			if s.wHeight >= 3 {
				return 2
			}
			return 1
		}
		// Never let the applied-filter summary consume the last rows needed to
		// display the active selection (the top-right border still shows shown/total).
		if s.wHeight >= rowHeight+2 {
			return 2
		}
		if s.wHeight >= rowHeight+1 {
			return 1
		}
		return 0
	default:
		return 0
	}
}

// visibleItemCount returns how many 2-line items separated by 1-line dividers
// fit inside the current results height budget.
func (s *SearchResultModel) visibleItemCount() int {
	rowsH := max(rowHeight, s.wHeight-s.filterHeaderLines())
	return max(1, (rowsH+1)/(rowHeight+1))
}

func (s *SearchResultModel) ensureCursorVisible() {
	if len(s.filtered) == 0 {
		s.cursor = 0
		s.yOffset = 0
		return
	}
	s.cursor = clampInt(s.cursor, 0, len(s.filtered)-1)
	vis := s.visibleItemCount()
	maxOff := max(0, len(s.filtered)-vis)
	y := clampInt(s.yOffset, 0, maxOff)
	if s.cursor < y {
		y = s.cursor
	} else if s.cursor >= y+vis {
		y = s.cursor - vis + 1
	}
	s.yOffset = clampInt(y, 0, maxOff)
}

func (s *SearchResultModel) handleKeyPressMsg(msg tea.KeyPressMsg) tea.Cmd {
	switch {
	case key.Matches(msg, s.keyMap.Filter):
		return s.startFilter()
	case key.Matches(msg, s.keyMap.Down) || msg.String() == "down":
		s.moveCursor(1)
	case key.Matches(msg, s.keyMap.Up) || msg.String() == "up":
		s.moveCursor(-1)
	case key.Matches(msg, s.keyMap.NextPage) || msg.String() == "pgdown":
		s.moveCursor(s.visibleItemCount())
	case key.Matches(msg, s.keyMap.PrevPage) || msg.String() == "pgup":
		s.moveCursor(-s.visibleItemCount())
	case msg.String() == "home":
		s.setCursor(0)
	case msg.String() == "end":
		s.setCursor(len(s.filtered) - 1)
	case key.Matches(msg, s.keyMap.Select):
		return s.selectItem()
	}
	return nil
}

func (s *SearchResultModel) moveCursor(delta int) {
	if len(s.filtered) == 0 {
		return
	}
	s.setCursor(s.cursor + delta)
}

func (s *SearchResultModel) setCursor(idx int) {
	if len(s.filtered) == 0 {
		s.cursor = 0
		s.yOffset = 0
		return
	}
	s.cursor = clampInt(idx, 0, len(s.filtered)-1)
	s.ensureCursorVisible()
}

func (s *SearchResultModel) selectedItem() resultItem {
	if len(s.filtered) == 0 {
		return nil
	}
	return s.filtered[clampInt(s.cursor, 0, len(s.filtered)-1)]
}

func (s *SearchResultModel) selectItem() tea.Cmd {
	switch item := s.selectedItem().(type) {
	case favoriteItem:
		return util.CmdHandler(SearchResultItemSelectedMsg{Target: item.target()})
	case SearchResultItem:
		log.Debug("SearchResultModel item selected", "item", item)
		return util.CmdHandler(s.resultSelectedMsg(item.Name, item.URL, jobref.KindFromClass(item.Type)))
	case LegacySearchResultItem:
		log.Debug("LegacySearchResultModel item selected", "item", item)
		return func() tea.Msg {
			ctx, cancel := s.ctx.RequestContext()
			defer cancel()
			resolved, err := item.Resolve(ctx, s.ctx.Jenkins)
			if err != nil {
				return util.ErrorMsg{Title: "Could not resolve", Error: err}
			}
			// The legacy HTML endpoint carries no class, so the target
			// stays unknown and the destination classifies it.
			return s.resultSelectedMsg(resolved.Name, resolved.URL, jobref.KindUnknown)
		}
	}
	return nil
}

// resultSelectedMsg turns a picked suggestion into a navigation target.
// Non-item URLs are rejected by HandleJobTarget; unsupported job kinds show
// the same warning text in the destination after classification.
func (s *SearchResultModel) resultSelectedMsg(name, resultURL string, kind jobref.Kind) tea.Msg {
	return SearchResultItemSelectedMsg{Target: jobref.Target{
		URL:  jobref.ToAbsolute(s.ctx.Jenkins.Server, resultURL),
		Name: name,
		Kind: kind,
	}}
}

// IsFiltering reports whether the results list is actively capturing a filter
// query, so the parent dialog can hand it every keystroke instead of consuming them
// with its own focus/quit bindings.
func (s *SearchResultModel) IsFiltering() bool {
	return s.filterState == filterTyping
}

func (s *SearchResultModel) HasActiveFilter() bool {
	return s.filterState != filterUnfiltered && strings.TrimSpace(s.filterQuery) != ""
}

func (s *SearchResultModel) counts() (shown, total int) {
	return len(s.filtered), len(s.items)
}

func (s *SearchResultModel) positionText() string {
	if len(s.filtered) == 0 || s.isLoading {
		return ""
	}
	return fmt.Sprintf("%d/%d", clampInt(s.cursor, 0, len(s.filtered)-1)+1, len(s.filtered))
}

func (s *SearchResultModel) startFilter() tea.Cmd {
	if len(s.items) == 0 {
		return nil
	}
	s.filterState = filterTyping
	s.filterInput.Focus()
	return textinput.Blink
}

func (s *SearchResultModel) clearFilter() {
	s.filterState = filterUnfiltered
	s.filterQuery = ""
	s.filterInput.SetValue("")
	s.filterInput.Blur()
	s.filtered = s.items
	s.cursor = 0
	s.yOffset = 0
}

func (s *SearchResultModel) applyFilter() {
	query := strings.ToLower(strings.TrimSpace(s.filterQuery))
	if query == "" {
		s.filtered = s.items
		s.ensureCursorVisible()
		return
	}
	matched := make([]resultItem, 0, len(s.items))
	for _, item := range s.items {
		if strings.Contains(strings.ToLower(item.FilterValue()), query) {
			matched = append(matched, item)
		}
	}
	s.filtered = matched
	s.ensureCursorVisible()
}

func (s *SearchResultModel) startLoading(label string) tea.Cmd {
	s.isLoading = true
	s.errorText = ""
	if label != "" {
		s.loadingText = label
	}
	return s.spinner.Tick
}

func (s *SearchResultModel) handleFetchResults() tea.Cmd {
	return s.startLoading("Searching...")
}

func (s *SearchResultModel) handleWindowSize(msg tea.WindowSizeMsg) tea.Cmd {
	s.setSize(msg.Width, msg.Height)
	return nil
}

func (s *SearchResultModel) setSize(width, height int) {
	s.wWidth = max(1, width)
	s.wHeight = max(1, height)
	s.filterInput.SetWidth(max(4, s.wWidth-dialogshell.HorizontalPadding*2-ansi.StringWidth(resultFilterPrompt)))
	s.ensureCursorVisible()
}

func (s *SearchResultModel) setFocused(focused bool) {
	s.focused = focused
}

func (s *SearchResultModel) setItems(items []resultItem) {
	s.items = items
	s.filtered = items
	s.filterState = filterUnfiltered
	s.filterQuery = ""
	s.filterInput.SetValue("")
	s.filterInput.Blur()
	s.cursor = 0
	s.yOffset = 0
	s.isLoading = false
	s.errorText = ""
}

func (s *SearchResultModel) handleKeyPress(msg tea.KeyPressMsg) tea.Cmd {
	switch s.filterState {
	case filterTyping:
		switch msg.String() {
		case "esc":
			s.clearFilter()
			return nil
		case "enter":
			s.filterInput.Blur()
			if strings.TrimSpace(s.filterQuery) == "" {
				s.filterState = filterUnfiltered
			} else {
				s.filterState = filterApplied
			}
			return nil
		default:
			return s.updateFilterInput(msg)
		}
	case filterApplied:
		if msg.String() == "esc" {
			s.clearFilter()
			return nil
		}
	}
	return s.handleKeyPressMsg(msg)
}

func (s *SearchResultModel) handleSpinnerTick(msg spinner.TickMsg) tea.Cmd {
	if !s.isLoading {
		return nil
	}
	var cmd tea.Cmd
	s.spinner, cmd = s.spinner.Update(msg)
	return cmd
}

func (s *SearchResultModel) updateFilterInput(msg tea.Msg) tea.Cmd {
	if s.filterState != filterTyping {
		return nil
	}
	var cmd tea.Cmd
	s.filterInput, cmd = s.filterInput.Update(msg)
	if v := s.filterInput.Value(); v != s.filterQuery {
		s.filterQuery = v
		s.applyFilter()
	}
	return cmd
}

func clampInt(v, low, high int) int {
	if v < low {
		return low
	}
	if v > high {
		return high
	}
	return v
}
