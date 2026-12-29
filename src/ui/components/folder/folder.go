package folder

import (
	cc "context"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/atm1020/jenktui/src/context"
	"github.com/atm1020/jenktui/src/jobref"
	"github.com/atm1020/jenktui/src/store"
	"github.com/atm1020/jenktui/src/ui/block"
	"github.com/atm1020/jenktui/src/ui/styles"
	"github.com/atm1020/jenktui/src/ui/table"
	"github.com/atm1020/jenktui/src/ui/util"

	"charm.land/bubbles/v2/help"
	"charm.land/bubbles/v2/key"
	"charm.land/bubbles/v2/spinner"
	tea "charm.land/bubbletea/v2"
	"charm.land/log/v2"
	"github.com/atm1020/gojenkins"
	"github.com/charmbracelet/x/ansi"
)

// summaryHeight is the framed container summary above the listing.
const summaryHeight = 3

// Model is a container page: a Folder, an Organization Folder, or a
// MultiBranch Pipeline, rendered as a listing of its children.
//
// The page opens from what the caller already knew (target) and fills itself
// in from one request against job — it never needs the parent's own payload,
// so job's raw response may legitimately be empty.
type Model struct {
	target  jobref.Target
	job     *gojenkins.Job
	wWidth  int
	wHeight int

	keyMap *KeyMap

	table     *table.Model[child]
	ctx       *context.ProgramContext
	favorites map[string]bool
	// childSummary is breakdown() of the current children.
	childSummary string

	// loading is true from the moment the page opens until its child
	// request resolves. Row actions are withheld while it is set; global
	// navigation deliberately is not.
	loading bool
	spinner util.Spinner
	// loadFailed records that the request came back an error. Without it a
	// failed container is indistinguishable from an empty one once the user
	// dismisses the error dialog — both would render as "0 items".
	loadFailed bool

	// generation counts the child requests this page has issued. Re-entering
	// the page (Back/Forward re-runs Init) starts a new one, and only the
	// newest is allowed to write to the list.
	generation int
	// cancelRequest aborts the in-flight child request. Called on cleanup so
	// leaving the page doesn't leave a request running against a page nobody
	// is looking at.
	cancelRequest cc.CancelFunc
}

func NewModel(ctx *context.ProgramContext, wWidth, wHeight int, target jobref.Target, job *gojenkins.Job) *Model {
	keyMap := UserKeyMap(ctx.Config.KeyMapConfig.Folder)
	m := &Model{
		target:  target,
		job:     job,
		keyMap:  keyMap,
		table:   table.New(childSpec(), table.KeyMap{Up: keyMap.Up, Down: keyMap.Down, Search: keyMap.Search}),
		ctx:     ctx,
		spinner: util.NewSpinner("Loading children..."),
	}
	m.setSize(wWidth, wHeight)
	return m
}

// childSpec tells the table how to identify, filter, and draw a child row.
func childSpec() table.Spec[child] {
	layout := memoColumns()
	return table.Spec[child]{
		ID: func(c child) string { return c.URL },
		Match: func(c child, query string) bool {
			return table.FuzzyMatch(c.Name, query)
		},
		Header:       func(innerW int) string { return layout(innerW).header() },
		Row:          func(c child, r table.Row) string { return c.render(r, layout(r.Width)) },
		RowSeparator: true,
		Memoize:      true,
		EmptyText:    "No items",
		NoMatchText:  "No matching items",
		Placeholder:  "name…",
	}
}

func (m *Model) Init() tea.Cmd {
	return tea.Batch(m.loadFavorites(), m.startLoadingChildren())
}

func (m *Model) Update(msg tea.Msg) (util.JenkTuiModel, tea.Cmd) {
	switch msg := msg.(type) {
	case tea.WindowSizeMsg:
		m.setSize(msg.Width, msg.Height)
		return m, nil
	case tea.KeyPressMsg:
		return m, m.handleKeyMsg(msg)
	case FavoritesLoadedMsg:
		return m, m.handleFavoritesLoaded(msg)
	case FavoriteToggledMsg:
		return m, m.handleFavoriteToggled(msg)
	case ChildrenLoadedMsg:
		return m, m.handleChildrenLoaded(msg)
	case spinner.TickMsg:
		return m, m.spinner.Update(msg)
	}
	return m, m.table.Update(msg)
}

// View draws the framed container summary above the framed listing. While
// children load, or after they failed to, the listing frame keeps its place
// and shows the state centered inside it, so the page doesn't jump around
// once children arrive.
func (m Model) View() string {
	t := styles.GetTheme()
	opts := block.FrameOpts{Title: m.listTitle(), Right: m.countText(), Active: true}
	var listing string
	switch {
	case m.loading:
		listing = m.table.Message(opts, t.S().Base.Render(m.spinner.View()))
	case m.loadFailed:
		listing = m.table.Message(opts, t.S().Base.Foreground(t.Error).Render("Could not load children."))
	default:
		listing = m.table.View(opts)
	}
	return m.renderSummary() + "\n" + listing
}

func (m Model) ID() string {
	id := "job:/" + jobref.ToDisplayName(m.target.URL) + "/"
	log.Debug("folder: ID()", "jobURL", m.target.URL, "id", id)
	return id
}

func (m Model) UpdateFooter() tea.Cmd {
	return util.CmdFooterUrl(m.target.URL)
}

// CleanUp is called by the router when the page is left. Cancelling here is
// what keeps a slow container from holding a request open behind the user's
// back — and what stops its eventual answer from being treated as live.
func (m *Model) CleanUp() tea.Cmd {
	m.cancelInFlightRequest()
	m.spinner.Stop()
	return nil
}

func (m Model) KeyMap() help.KeyMap {
	return m.keyMap
}

// IsCapturingInput reports whether the filter input has focus, so the app
// shell withholds its global letter shortcuts (Back "b", MyRuns "m", Help
// "?") rather than firing them into the filter.
func (m *Model) IsCapturingInput() bool {
	return m.table.IsFiltering()
}

// renderSummary draws the framed container header: what the container is,
// its name, and what it holds. The breakdown is withheld until the list is
// genuinely known — "0 pipelines" would read as an empty container rather
// than an unanswered or failed request.
func (m Model) renderSummary() string {
	t := styles.GetTheme()
	width := max(4, m.wWidth)

	name := t.S().Title.Render(m.target.Name)
	if m.favorites[m.target.URL] {
		name = t.S().StyledIcons.BookMark + name
	}
	line := containerIcon(t, m.target.Kind) + name
	if m.childSummary != "" && !m.loading && !m.loadFailed {
		sep := t.S().Base.Foreground(t.SecondaryBorder).Render("  ·  ")
		line += sep + t.S().Base.Foreground(t.SubtleText).Render(m.childSummary)
	}

	title := "folder"
	if m.target.Kind == jobref.KindMultiBranch {
		title = "multibranch"
	}
	note := ""
	if display := jobref.ToDisplayName(m.target.URL); display != m.target.Name {
		note = display
	}
	return block.RenderFrame(block.FrameOpts{
		Title:  title,
		Note:   note,
		Width:  width,
		Height: summaryHeight,
	}, ansi.Truncate(line, width-2, "…"))
}

// breakdown counts the children by what they are ("8 pipelines · 4
// folders"), with orphaned branches counted separately from live ones.
func (m Model) breakdown() string {
	counts := map[string]int{}
	var order []string
	add := func(label string) {
		if counts[label] == 0 {
			order = append(order, label)
		}
		counts[label]++
	}
	for _, c := range m.table.Items() {
		if c.isBranch() && c.isOrphaned() {
			add("orphaned")
			continue
		}
		add(c.classLabel())
	}
	parts := make([]string, 0, len(order))
	for _, label := range order {
		parts = append(parts, pluralize(counts[label], strings.ToLower(label)))
	}
	return strings.Join(parts, "  ·  ")
}

func pluralize(n int, noun string) string {
	if n == 1 || noun == "orphaned" {
		return fmt.Sprintf("%d %s", n, noun)
	}
	if strings.HasSuffix(noun, "ch") {
		return fmt.Sprintf("%d %ses", n, noun)
	}
	return fmt.Sprintf("%d %ss", n, noun)
}

// listTitle names the listing by what a container of this kind holds.
func (m Model) listTitle() string {
	if m.target.Kind == jobref.KindMultiBranch {
		return "branches"
	}
	return "items"
}

// countText is the listing's "N items" readout ("3/12 items" while a filter
// hides some). It is withheld until the list is known; live verification
// waits on it as the page's readiness signal.
func (m Model) countText() string {
	if m.loading || m.loadFailed {
		return ""
	}
	shown, total := m.table.Counts()
	if m.table.HasActiveFilter() || m.table.IsFiltering() {
		return fmt.Sprintf("%d/%d items", shown, total)
	}
	return fmt.Sprintf("%d items", total)
}

// containerIcon picks the page's own icon from what the container actually
// is, so a MultiBranch Pipeline's header doesn't announce itself as a folder
// while its rows show branch icons two lines below. Organization Folders
// classify as KindFolder and keep the folder icon.
func containerIcon(t *styles.Theme, kind jobref.Kind) string {
	if kind == jobref.KindMultiBranch {
		return t.S().StyledIcons.Branch
	}
	return t.S().StyledIcons.Folder
}

func (m *Model) handleKeyMsg(msg tea.KeyPressMsg) tea.Cmd {
	// Row actions need a row. Until children arrive there isn't one, so the
	// page ignores its own keys — the app shell's global bindings (Back,
	// Forward, My Runs, …) are handled before this and stay available.
	if m.loading {
		return nil
	}
	// While the filter is open, the table owns every key. Outside filter
	// editing, explicit Folder actions take priority over hardcoded table
	// navigation keys so custom bindings (e.g. folder.enter = "right") still
	// work.
	if m.table.IsFiltering() {
		_, cmd := m.table.HandleKey(msg)
		return cmd
	}
	switch {
	case key.Matches(msg, m.keyMap.Enter):
		return m.openSelected()
	case key.Matches(msg, m.keyMap.Favorite):
		return m.toggleFavorite()
	}
	if handled, cmd := m.table.HandleKey(msg); handled {
		return cmd
	}
	return nil
}

func (m *Model) openSelected() tea.Cmd {
	c, ok := m.table.Selected()
	if !ok {
		return nil
	}
	log.Debug("folder: enter pressed on item", "name", c.Name, "url", c.URL, "currentFolderID", m.ID())
	// The row already knows what it is, so a child container opens without
	// being re-classified.
	return util.CmdHandler(util.OpenJobTargetMsg{Target: jobref.Target{
		URL:  c.URL,
		Name: c.Name,
		Kind: jobref.KindFromClass(c.Class),
	}})
}

func (m *Model) setSize(width, height int) {
	m.wWidth = width
	m.wHeight = height
	m.table.SetSize(width, height-summaryHeight)
}

func (m *Model) loadFavorites() tea.Cmd {
	return func() tea.Msg {
		favs, err := m.ctx.RunStore.GetAllFavorites()
		return FavoritesLoadedMsg{Favorites: favs, Error: err}
	}
}

func (m *Model) handleFavoritesLoaded(msg FavoritesLoadedMsg) tea.Cmd {
	if msg.Error != nil {
		return util.CmdHandler(util.FooterNotiMsg{
			Message: fmt.Sprintf("Failed to load favorites: %s", msg.Error),
			Type:    util.NotiError,
		})
	}
	m.favorites = make(map[string]bool, len(msg.Favorites))
	for _, f := range msg.Favorites {
		m.favorites[f.URL] = true
	}
	m.applyFavoritesToItems()
	return nil
}

// startLoadingChildren puts the page into its loading state and issues the
// one request that populates it. Called from Init, so re-entering the page
// through Back/Forward starts a fresh generation and abandons whatever the
// previous visit had in flight.
func (m *Model) startLoadingChildren() tea.Cmd {
	m.cancelInFlightRequest()
	m.loading = true
	m.loadFailed = false
	m.spinner.Start()
	return tea.Batch(m.spinner.Init(), m.loadChildren())
}

// loadChildren issues the container's single child request under a context
// this page owns, so it can be cancelled on the way out and can't outlive
// the configured request timeout.
func (m *Model) loadChildren() tea.Cmd {
	reqCtx, cancel := m.ctx.RequestContext()
	m.cancelRequest = cancel
	m.generation++

	// Snapshot everything the command needs: by the time it runs, the model
	// may already have moved on to another generation.
	generation := m.generation
	containerURL := m.target.URL
	job := m.job

	return func() tea.Msg {
		children, err := job.GetDetailedChildren(reqCtx)
		if err != nil {
			err = explainRequestFailure(reqCtx, job, err)
		}
		return ChildrenLoadedMsg{
			ContainerURL: containerURL,
			Generation:   generation,
			Children:     children,
			Error:        err,
		}
	}
}

// explainRequestFailure replaces an unreadable child-request error with one
// that says what Jenkins actually answered. The client decodes the response
// body before it looks at the status, so a Jenkins error page — a 403 from an
// expired session, a 404 for a container that has moved — reaches us as a JSON
// syntax error about the page's first character.
//
// Asking the same URL for the container's class alone is cheap and recovers
// the status that was lost. If that request comes back fine, the original
// failure was a real decoding problem and is passed through untouched.
func explainRequestFailure(ctx cc.Context, job *gojenkins.Job, err error) error {
	if errors.Is(err, cc.Canceled) || errors.Is(err, cc.DeadlineExceeded) {
		return err
	}

	// A *string response is read raw, so the status survives a body that
	// isn't JSON at all.
	var body string
	resp, probeErr := job.Jenkins.Requester.Get(ctx, job.Base+"/api/json", &body,
		map[string]string{"tree": "_class"})
	if probeErr != nil || resp == nil {
		return err
	}
	// The requester has already drained and closed the body.
	defer func() { _ = resp.Body.Close() }()

	if resp.StatusCode/100 == 2 {
		return err
	}
	return fmt.Errorf("the Jenkins server responded with %s", resp.Status)
}

// cancelInFlightRequest aborts the current child request, if any, and
// releases its context's timer.
func (m *Model) cancelInFlightRequest() {
	if m.cancelRequest != nil {
		m.cancelRequest()
		m.cancelRequest = nil
	}
}

func (m *Model) handleChildrenLoaded(msg ChildrenLoadedMsg) tea.Cmd {
	if msg.ContainerURL != m.target.URL || msg.Generation != m.generation {
		log.Debug("folder: dropping stale children result",
			"resultURL", msg.ContainerURL, "pageURL", m.target.URL,
			"resultGeneration", msg.Generation, "pageGeneration", m.generation)
		return nil
	}
	m.cancelInFlightRequest()

	if msg.Error != nil {
		// Cancellation is this page's own doing — the user left while
		// Jenkins was still answering — and is not something to report.
		if errors.Is(msg.Error, cc.Canceled) {
			log.Debug("folder: child request cancelled", "url", msg.ContainerURL)
			return nil
		}
		m.stopLoading()
		m.loadFailed = true
		return util.CmdHandler(util.ErrorMsg{
			Title: "Could not load children",
			Error: msg.Error,
		})
	}

	m.setChildren(msg.Children)
	m.stopLoading()
	return nil
}

func (m *Model) stopLoading() {
	m.loading = false
	m.spinner.Stop()
}

// setChildren replaces the list with Jenkins' authoritative child list, in
// the order it was returned. An empty response is a real answer — the list
// becomes empty rather than staying on the loader forever.
//
// The cursor stays on the row the user had highlighted (reloading a
// container on Back should not silently jump them to the top); when that row
// is gone it goes to the top.
func (m *Model) setChildren(children []gojenkins.DetailedInnerJob) {
	selected := m.selectedURL()
	rows := make([]child, 0, len(children))
	for _, c := range children {
		rows = append(rows, child{
			Class:               c.Class,
			ParentKind:          m.target.Kind,
			Name:                jobref.DecodeName(c.Name),
			URL:                 c.Url,
			Color:               c.Color,
			IsFavorite:          m.favorites[c.Url],
			Buildable:           c.Buildable,
			HealthReport:        c.HealthReport,
			LastSuccessfulBuild: c.LastSuccessfulBuild,
			LastFailedBuild:     c.LastFailedBuild,
			LastBuild:           c.LastBuild,
		})
	}
	m.table.SetItems(rows)
	m.childSummary = m.breakdown()
	if selected == "" || !m.table.Select(selected) {
		m.table.SelectIndex(0)
	}
}

// selectedURL returns the URL of the currently highlighted row, or "" when
// there is none.
func (m *Model) selectedURL() string {
	if c, ok := m.table.Selected(); ok {
		return c.URL
	}
	return ""
}

// applyFavoritesToItems refreshes each row's IsFavorite flag from
// m.favorites without disturbing the selection or scroll position.
func (m *Model) applyFavoritesToItems() {
	items := m.table.Items()
	rows := make([]child, len(items))
	for i, c := range items {
		c.IsFavorite = m.favorites[c.URL]
		rows[i] = c
	}
	m.table.SetItems(rows)
}

func (m *Model) toggleFavorite() tea.Cmd {
	wasFavorite := m.favorites[m.target.URL]
	rec := store.FavoriteRecord{
		URL:       m.target.URL,
		Name:      m.target.Name,
		Kind:      m.target.Kind.FavoriteKind(),
		CreatedAt: time.Now().UnixMilli(),
	}
	return func() tea.Msg {
		var err error
		if wasFavorite {
			err = m.ctx.RunStore.RemoveFavorite(rec.URL)
		} else {
			err = m.ctx.RunStore.AddFavorite(rec)
		}
		if err != nil {
			return util.FooterNotiMsg{
				Message: fmt.Sprintf("Failed to update favorite: %s", err),
				Type:    util.NotiError,
			}
		}
		return FavoriteToggledMsg{URL: rec.URL, Favorited: !wasFavorite}
	}
}

func (m *Model) handleFavoriteToggled(msg FavoriteToggledMsg) tea.Cmd {
	if m.favorites == nil {
		m.favorites = make(map[string]bool)
	}
	if msg.Favorited {
		m.favorites[msg.URL] = true
	} else {
		delete(m.favorites, msg.URL)
	}
	m.applyFavoritesToItems()

	message := "Removed from favorites"
	if msg.Favorited {
		message = "Added to favorites"
	}
	return util.CmdHandler(util.FooterNotiMsg{Message: message})
}
