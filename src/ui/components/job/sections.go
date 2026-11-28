package job

import (
	"github.com/atm1020/jenktui/src/ui/block"
	"github.com/atm1020/jenktui/src/ui/styles"

	"charm.land/bubbles/v2/viewport"
	"charm.land/lipgloss/v2"
	"github.com/atm1020/gojenkins"
)

// sectionKey is what every cached section depends on. rev changes on any
// message other than an animation frame, so a section only adds the animation
// state it renders. favorite and loading are included directly so even
// in-place field changes cannot reuse a stale frame.
type sectionKey struct {
	rev           uint64
	theme         *styles.Theme
	width, height int
	favorite      bool
	loading       bool
	active        ActiveView
}

type spinnerKey struct {
	sectionKey
	spinner string
}

// pageSections caches the Job page by section: the compact framed job header,
// the [1] builds pane (with per-row memos), the static insights card below it,
// and the [2] stages timeline pane. An animation frame re-renders only sections
// that animate and reuses static sections verbatim.
type pageSections struct {
	rev      uint64
	header   block.Memo[spinnerKey]
	builds   buildsSections
	insights block.Memo[sectionKey]
	stages   block.Memo[spinnerKey]
}

func (p *pageSections) invalidate() {
	p.rev++
}

func (p *pageSections) reset() {
	*p = pageSections{rev: p.rev + 1}
}

func (m *Model) renderSections() string {
	m.syncPaneSizes()
	key := sectionKey{
		rev:      m.sections.rev,
		theme:    styles.GetTheme(),
		width:    m.wWidth,
		height:   m.wHeight,
		favorite: m.isFavorite,
		loading:  m.loading,
		active:   m.activeView,
	}

	headerSpinner := m.spinnerModel.View()
	loadingSpinner := m.loadingSpinner.View()
	spinnerFrames := len(m.spinnerModel.Spinner.Frames)

	headerKey := spinnerKey{sectionKey: key}
	if m.animating {
		headerKey.spinner = headerSpinner
	}
	m.sections.header.Keep = spinnerFrames
	top := m.sections.header.Get(headerKey, func() block.Block {
		return block.Measure(m.renderJobHeader(headerSpinner))
	})

	buildsW, stagesW := m.splitPaneWidths()
	var bottom block.Block
	switch {
	case buildsW > 0 && stagesW > 0:
		leftBlock := m.cachedLeftColumnBlock(key, headerSpinner, loadingSpinner, spinnerFrames)
		stagesBlock := m.cachedStagesBlock(key, loadingSpinner, spinnerFrames)
		bottom = block.JoinHorizontal(lipgloss.Top, leftBlock, stagesBlock)
	case buildsW > 0:
		bottom = m.cachedLeftColumnBlock(key, headerSpinner, loadingSpinner, spinnerFrames)
	case stagesW > 0:
		bottom = m.cachedStagesBlock(key, loadingSpinner, spinnerFrames)
	default:
		bottom = block.Measure("")
	}

	page := block.JoinVertical(lipgloss.Left, top, bottom)
	return block.Place(m.wWidth, m.wHeight, lipgloss.Left, lipgloss.Top, page).String()
}

func (m *Model) cachedLeftColumnBlock(key sectionKey, spinnerView, loadingSpinner string, spinnerFrames int) block.Block {
	buildsBlock := m.cachedBuildsBlock(key, spinnerView, loadingSpinner, spinnerFrames)
	if m.insightsPane == nil || m.insightsPane.wHeight <= 0 {
		return buildsBlock
	}
	insightsBlock := m.cachedInsightsBlock(key)
	return block.JoinVertical(lipgloss.Left, buildsBlock, insightsBlock)
}

func (m *Model) cachedInsightsBlock(key sectionKey) block.Block {
	insightsKey := key
	insightsKey.width = m.insightsPane.wWidth
	insightsKey.height = m.insightsPane.wHeight
	return m.sections.insights.Get(insightsKey, func() block.Block {
		var runs []*gojenkins.PipelineRun
		var selected *gojenkins.PipelineRun
		if m.buildsPane != nil {
			runs = m.buildsPane.allRuns
			selected, _ = m.buildsPane.selectedRun()
		}
		return block.Measure(m.insightsPane.render(runs, selected, m.job, m.insightsRunParamsState()))
	})
}

func (m *Model) cachedBuildsBlock(key sectionKey, spinnerView, loadingSpinner string, spinnerFrames int) block.Block {
	if m.buildsPane == nil {
		return block.Measure("")
	}
	return m.buildsPane.cachedBlock(&m.sections.builds, key, spinnerView, m.loading, loadingSpinner, spinnerFrames)
}

func (m *Model) cachedStagesBlock(key sectionKey, loadingSpinner string, spinnerFrames int) block.Block {
	if m.stagesPane == nil {
		return block.Measure("")
	}
	stagesKey := spinnerKey{sectionKey: key}
	switch {
	case m.loading:
		stagesKey.spinner = loadingSpinner
		m.sections.stages.Keep = spinnerFrames
	case m.stagesPane.hasRunningStage():
		if pb := m.stagesPane.pulseBar(); pb != nil {
			stagesKey.spinner = pb.View()
			m.sections.stages.Keep = pb.Frames()
		}
	default:
		m.sections.stages.Keep = 1
	}
	return m.sections.stages.Get(stagesKey, func() block.Block {
		return block.Measure(m.stagesPane.render(m.loading, loadingSpinner))
	})
}

// buildsSections caches the [1] builds pane: its header/filter bar, one row
// per filtered build, and its outer rounded frame chrome. Only an executing
// build's row changes between animation frames.
type buildsSections struct {
	pane    block.Memo[spinnerKey]
	loading block.Memo[spinnerKey]
	empty   block.Memo[sectionKey]
	header  block.Memo[sectionKey]
	noMatch block.Memo[sectionKey]
	rows    []block.Memo[spinnerKey]

	chromeKey sectionKey
	chrome    block.FrameChrome
	chromeOK  bool

	syncedKey     sectionKey
	syncedLines   int
	syncedLongest int
}

func (b *buildsPane) cachedBlock(
	c *buildsSections,
	page sectionKey,
	spinnerView string,
	loading bool,
	loadingSpinner string,
	spinnerFrames int,
) block.Block {
	key := sectionKey{
		rev:      page.rev,
		theme:    page.theme,
		width:    b.wWidth,
		height:   b.wHeight,
		favorite: page.favorite,
		loading:  loading,
		active:   page.active,
	}
	if loading {
		c.loading.Keep = spinnerFrames
		return c.loading.Get(spinnerKey{sectionKey: key, spinner: loadingSpinner}, func() block.Block {
			return block.Measure(b.render(spinnerView, true, loadingSpinner))
		})
	}
	if len(b.allRuns) == 0 {
		return c.empty.Get(key, func() block.Block {
			return block.Measure(b.render(spinnerView, false, loadingSpinner))
		})
	}

	paneKey := spinnerKey{sectionKey: key}
	if b.hasExecutingRun() {
		paneKey.spinner = spinnerView
	}
	c.pane.Keep = spinnerFrames
	return c.pane.Get(paneKey, func() block.Block {
		content := b.contentBlock(c, key, spinnerView, spinnerFrames)
		b.syncViewport(c, key, content)
		window, ok := b.viewportWindow(c, key, content)
		if !ok {
			return block.Measure(b.render(spinnerView, false, loadingSpinner))
		}
		return window
	})
}

func (b *buildsPane) contentBlock(c *buildsSections, key sectionKey, spinnerView string, spinnerFrames int) block.Block {
	header := c.header.Get(key, func() block.Block {
		return block.Measure(b.renderHeader())
	})
	if len(b.filtered) == 0 {
		iw, ih := b.innerSize()
		missing := c.noMatch.Get(key, func() block.Block {
			t := styles.GetTheme()
			return block.Place(iw, max(1, ih-buildsHeaderLines), lipgloss.Center, lipgloss.Center,
				block.Measure(t.S().Base.Foreground(t.Grey).Italic(true).Render("No matching builds")))
		})
		return block.JoinVertical(lipgloss.Left, header, missing)
	}
	if len(c.rows) != len(b.filtered) {
		c.rows = make([]block.Memo[spinnerKey], len(b.filtered))
		for i := range c.rows {
			c.rows[i].Keep = spinnerFrames
		}
	}
	iw, _ := b.innerSize()
	cols := b.columns(iw)
	parts := make([]block.Block, 0, len(b.filtered)+1)
	parts = append(parts, header)
	for i, run := range b.filtered {
		rowKey := spinnerKey{sectionKey: key}
		if runShowsSpinner(run) {
			rowKey.spinner = spinnerView
		}
		parts = append(parts, c.rows[i].Get(rowKey, func() block.Block {
			return block.Measure(b.renderRow(run, i == b.selectedIdx, spinnerView, iw, cols))
		}))
	}
	return block.Concat(parts...)
}

func (b *buildsPane) syncViewport(c *buildsSections, key sectionKey, content block.Block) {
	if c.syncedKey == key && c.syncedLines == content.Height() && c.syncedLongest == content.Width {
		return
	}
	iw, ih := b.innerSize()
	b.viewport.SetWidth(iw)
	b.viewport.SetHeight(ih)
	b.viewport.Style = lipgloss.NewStyle()
	y, x := b.viewport.YOffset(), b.viewport.XOffset()
	b.viewport.SetContentLines(append([]string(nil), content.Lines...))
	b.viewport.SetYOffset(y)
	b.viewport.SetXOffset(x)
	c.syncedKey, c.syncedLines, c.syncedLongest = key, content.Height(), content.Width
}

func (b *buildsPane) viewportWindow(c *buildsSections, key sectionKey, content block.Block) (block.Block, bool) {
	vp := b.viewport
	if vp.SoftWrap || vp.FillHeight || vp.StyleLineFunc != nil || hasViewportGutter(vp) {
		return block.Block{}, false
	}
	iw, ih := b.innerSize()
	if iw <= 0 || ih <= 0 || vp.XOffset() != 0 || content.Width > iw {
		return block.Block{}, false
	}
	if !c.chromeOK || c.chromeKey != key {
		c.chrome = block.BuildFrameChrome(b.frameOpts())
		c.chromeKey = key
		c.chromeOK = true
	}
	start := min(vp.YOffset(), content.Height())
	end := min(start+ih, content.Height())
	visible := block.Block{Lines: content.Lines[start:end], Widths: content.Widths[start:end], Width: iw}
	fitted := block.Fit(visible, iw, ih)
	return c.chrome.WrapFitted(fitted, iw, ih), true
}

func hasViewportGutter(vp *viewport.Model) bool {
	return vp.LeftGutterFunc != nil && vp.LeftGutterFunc(viewport.GutterContext{}) != ""
}
