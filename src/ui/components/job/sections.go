package job

import (
	"github.com/atm1020/jenktui/src/ui/block"
	"github.com/atm1020/jenktui/src/ui/styles"

	"charm.land/lipgloss/v2"
	"github.com/atm1020/gojenkins"
)

// sectionKey is what every cached section depends on. Each section carries its
// own revision so stage-only navigation does not invalidate build rows or
// insights, and parameter loads do not invalidate header/builds/stages.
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

type stagesSectionKey struct {
	spinnerKey
	yOffset int
}

type buildsPaneKey struct {
	spinnerKey
	yOffset     int
	selectedIdx int
}

type buildRowKey struct {
	run      *gojenkins.PipelineRun
	selected bool
	focused  bool
	agent    bool
	theme    *styles.Theme
	width    int
	cols     buildsColumns
	spinner  string
}

type pageRenderKey struct {
	headerRev     uint64
	buildsRev     uint64
	insightsRev   uint64
	stagesRev     uint64
	theme         *styles.Theme
	width, height int
	favorite      bool
	loading       bool
	active        ActiveView
	headerSpinner string
	buildsSpinner string
	stagesSpinner string
	buildsOffset  int
	stagesOffset  int
}

// pageSections caches the Job page by section: the compact framed job header,
// the [1] builds pane (with per-visible-row memos), the static insights card
// below it, the [2] stages timeline pane, and the final composed page string.
// An animation frame re-renders only sections that animate and reuses static
// sections verbatim; an unchanged page returns the cached string directly.
type pageSections struct {
	headerRev   uint64
	buildsRev   uint64
	insightsRev uint64
	stagesRev   uint64

	header   block.Memo[spinnerKey]
	builds   buildsSections
	insights block.Memo[sectionKey]
	stages   block.Memo[stagesSectionKey]

	pageKey pageRenderKey
	pageStr string
	pageOK  bool
}

func (p *pageSections) invalidate() {
	p.headerRev++
	p.buildsRev++
	p.insightsRev++
	p.stagesRev++
	p.pageOK = false
}

func (p *pageSections) invalidateBuilds() {
	p.buildsRev++
	p.pageOK = false
}

func (p *pageSections) invalidateInsights() {
	p.insightsRev++
	p.pageOK = false
}

func (p *pageSections) invalidateStages() {
	p.stagesRev++
	p.pageOK = false
}

func (p *pageSections) reset() {
	*p = pageSections{
		headerRev:   p.headerRev + 1,
		buildsRev:   p.buildsRev + 1,
		insightsRev: p.insightsRev + 1,
		stagesRev:   p.stagesRev + 1,
	}
}

func (m *Model) renderSections() string {
	m.syncPaneSizes()
	theme := styles.GetTheme()
	base := sectionKey{
		theme:    theme,
		width:    m.wWidth,
		height:   m.wHeight,
		favorite: m.isFavorite,
		loading:  m.loading,
		active:   m.activeView,
	}

	headerSpinner := m.spinnerModel.View()
	loadingSpinner := m.loadingSpinner.View()
	spinnerFrames := len(m.spinnerModel.Spinner.Frames)

	headerSpin := ""
	if m.animating {
		headerSpin = headerSpinner
	}
	buildsSpin := ""
	buildsOffset := 0
	if m.buildsPane != nil {
		if m.loading {
			buildsSpin = loadingSpinner
		} else if m.buildsPane.hasExecutingRun() {
			buildsSpin = headerSpinner
		}
		buildsOffset, _ = m.buildsPane.visibleRange()
	}
	stagesSpin := ""
	stagesOffset := 0
	if m.stagesPane != nil {
		switch {
		case m.loading:
			stagesSpin = loadingSpinner
		case m.stagesPane.hasRunningStage():
			if pb := m.stagesPane.pulseBar(); pb != nil {
				stagesSpin = pb.View()
			}
		}
		if m.stagesPane.pane != nil {
			stagesOffset = m.stagesPane.pane.YOffset()
		}
	}

	pKey := pageRenderKey{
		headerRev:     m.sections.headerRev,
		buildsRev:     m.sections.buildsRev,
		insightsRev:   m.sections.insightsRev,
		stagesRev:     m.sections.stagesRev,
		theme:         theme,
		width:         m.wWidth,
		height:        m.wHeight,
		favorite:      m.isFavorite,
		loading:       m.loading,
		active:        m.activeView,
		headerSpinner: headerSpin,
		buildsSpinner: buildsSpin,
		stagesSpinner: stagesSpin,
		buildsOffset:  buildsOffset,
		stagesOffset:  stagesOffset,
	}
	if m.sections.pageOK && m.sections.pageKey == pKey {
		return m.sections.pageStr
	}

	headerSecKey := base
	headerSecKey.rev = m.sections.headerRev
	headerKey := spinnerKey{sectionKey: headerSecKey, spinner: headerSpin}
	m.sections.header.Keep = spinnerFrames
	top := m.sections.header.Get(headerKey, func() block.Block {
		return block.Measure(m.renderJobHeader(headerSpinner))
	})

	buildsW, stagesW := m.splitPaneWidths()
	var bottom block.Block
	switch {
	case buildsW > 0 && stagesW > 0:
		leftBlock := m.cachedLeftColumnBlock(base, headerSpinner, loadingSpinner, spinnerFrames)
		stagesBlock := m.cachedStagesBlock(base, loadingSpinner, spinnerFrames, stagesSpin, stagesOffset)
		bottom = block.JoinHorizontal(lipgloss.Top, leftBlock, stagesBlock)
	case buildsW > 0:
		bottom = m.cachedLeftColumnBlock(base, headerSpinner, loadingSpinner, spinnerFrames)
	case stagesW > 0:
		bottom = m.cachedStagesBlock(base, loadingSpinner, spinnerFrames, stagesSpin, stagesOffset)
	default:
		bottom = block.Measure("")
	}

	page := block.JoinVertical(lipgloss.Left, top, bottom)
	rendered := block.Place(m.wWidth, m.wHeight, lipgloss.Left, lipgloss.Top, page).String()
	m.sections.pageKey = pKey
	m.sections.pageStr = rendered
	m.sections.pageOK = true
	return rendered
}

func (m *Model) cachedLeftColumnBlock(base sectionKey, spinnerView, loadingSpinner string, spinnerFrames int) block.Block {
	buildsBlock := m.cachedBuildsBlock(base, spinnerView, loadingSpinner, spinnerFrames)
	if m.insightsPane == nil || m.insightsPane.wHeight <= 0 {
		return buildsBlock
	}
	insightsBlock := m.cachedInsightsBlock(base)
	return block.JoinVertical(lipgloss.Left, buildsBlock, insightsBlock)
}

func (m *Model) cachedInsightsBlock(base sectionKey) block.Block {
	insightsKey := base
	insightsKey.rev = m.sections.insightsRev
	insightsKey.width = m.insightsPane.wWidth
	insightsKey.height = m.insightsPane.wHeight
	return m.sections.insights.Get(insightsKey, func() block.Block {
		var runs []*gojenkins.PipelineRun
		var selected *gojenkins.PipelineRun
		if m.buildsPane != nil {
			runs = m.buildsPane.allRuns
			selected, _ = m.buildsPane.selectedRun()
		}
		return block.Measure(m.insightsPane.render(runs, m.runsRev, selected, m.job, m.insightsRunParamsState()))
	})
}

func (m *Model) cachedBuildsBlock(base sectionKey, spinnerView, loadingSpinner string, spinnerFrames int) block.Block {
	if m.buildsPane == nil {
		return block.Measure("")
	}
	buildsKey := base
	buildsKey.rev = m.sections.buildsRev
	return m.buildsPane.cachedBlock(&m.sections.builds, buildsKey, spinnerView, m.loading, loadingSpinner, spinnerFrames)
}

func (m *Model) cachedStagesBlock(base sectionKey, loadingSpinner string, spinnerFrames int, stagesSpin string, yOffset int) block.Block {
	if m.stagesPane == nil {
		return block.Measure("")
	}
	secKey := base
	secKey.rev = m.sections.stagesRev
	stagesKey := stagesSectionKey{
		spinnerKey: spinnerKey{sectionKey: secKey, spinner: stagesSpin},
		yOffset:    yOffset,
	}
	switch {
	case m.loading:
		m.sections.stages.Keep = spinnerFrames
	case m.stagesPane.hasRunningStage():
		if pb := m.stagesPane.pulseBar(); pb != nil {
			m.sections.stages.Keep = pb.Frames()
		}
	default:
		m.sections.stages.Keep = 1
	}
	return m.sections.stages.Get(stagesKey, func() block.Block {
		return block.Measure(m.stagesPane.render(m.loading, loadingSpinner))
	})
}

// buildsSections caches the [1] builds pane: its pinned header/filter bar,
// visible row slots (with per-run keys so selection moves only re-render the
// two affected rows), and its outer rounded frame chrome.
type buildsSections struct {
	pane    block.Memo[buildsPaneKey]
	loading block.Memo[spinnerKey]
	empty   block.Memo[sectionKey]
	header  block.Memo[sectionKey]
	noMatch block.Memo[sectionKey]
	rows    []block.Memo[buildRowKey]

	chromeKey sectionKey
	chrome    block.FrameChrome
	chromeOK  bool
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

	start, end := b.visibleRange()
	paneKey := buildsPaneKey{
		spinnerKey:  spinnerKey{sectionKey: key},
		yOffset:     start,
		selectedIdx: b.selectedIdx,
	}
	hasExec := false
	for i := start; i < end; i++ {
		if runShowsSpinner(b.filtered[i]) {
			hasExec = true
			break
		}
	}
	if hasExec {
		paneKey.spinner = spinnerView
		c.pane.Keep = spinnerFrames
	} else {
		c.pane.Keep = 1
	}

	return c.pane.Get(paneKey, func() block.Block {
		iw, ih := b.innerSize()
		if iw <= 0 || ih <= 0 {
			return block.Measure(b.render(spinnerView, false, loadingSpinner))
		}
		if !c.chromeOK || c.chromeKey != key {
			c.chrome = block.BuildFrameChrome(b.frameOpts())
			c.chromeKey = key
			c.chromeOK = true
		}
		content := b.visibleContentBlock(c, key, start, end, spinnerView, spinnerFrames)
		if content.Height() > ih {
			return block.Measure(b.render(spinnerView, false, loadingSpinner))
		}
		fitted := block.Fit(content, iw, ih)
		return c.chrome.WrapFitted(fitted, iw, ih)
	})
}

func (b *buildsPane) visibleContentBlock(
	c *buildsSections,
	key sectionKey,
	start, end int,
	spinnerView string,
	spinnerFrames int,
) block.Block {
	header := c.header.Get(key, func() block.Block {
		return block.Measure(b.renderHeader())
	})
	iw, ih := b.innerSize()
	if len(b.filtered) == 0 {
		missing := c.noMatch.Get(key, func() block.Block {
			t := styles.GetTheme()
			return block.Place(iw, max(1, ih-buildsHeaderLines), lipgloss.Center, lipgloss.Center,
				block.Measure(t.S().Base.Foreground(t.Grey).Italic(true).Render("No matching builds")))
		})
		return block.JoinVertical(lipgloss.Left, header, missing)
	}

	visibleCount := max(0, end-start)
	if len(c.rows) < visibleCount {
		next := make([]block.Memo[buildRowKey], visibleCount)
		copy(next, c.rows)
		c.rows = next
	} else if len(c.rows) > visibleCount {
		c.rows = c.rows[:visibleCount]
	}

	cols := b.columns(iw)
	parts := make([]block.Block, 0, visibleCount+1)
	parts = append(parts, header)
	for slot := range visibleCount {
		idx := start + slot
		run := b.filtered[idx]
		rowKey := buildRowKey{
			run:      run,
			selected: idx == b.selectedIdx,
			focused:  b.isFocused,
			agent:    b.isAgentRun(run),
			theme:    key.theme,
			width:    iw,
			cols:     cols,
		}
		if runShowsSpinner(run) {
			rowKey.spinner = spinnerView
			c.rows[slot].Keep = spinnerFrames
		} else {
			c.rows[slot].Keep = 1
		}
		parts = append(parts, c.rows[slot].Get(rowKey, func() block.Block {
			return block.Measure(b.renderRow(run, idx == b.selectedIdx, spinnerView, iw, cols))
		}))
	}
	return block.Concat(parts...)
}
