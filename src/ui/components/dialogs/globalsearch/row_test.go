package globalsearch

import (
	"image/color"
	"strings"
	"testing"

	"github.com/atm1020/jenktui/src/store"
	"github.com/atm1020/jenktui/src/ui/styles"

	tea "charm.land/bubbletea/v2"
	"charm.land/lipgloss/v2"
	"github.com/atm1020/gojenkins"
	"github.com/charmbracelet/x/ansi"
)

func renderRowLines(t *testing.T, item resultItem, width int, selected bool) []string {
	t.Helper()
	out := renderResultRow(item, width, selected)
	lines := strings.Split(out, "\n")
	if len(lines) != rowHeight {
		t.Fatalf("row has %d lines, want %d: %q", len(lines), rowHeight, out)
	}
	return lines
}

func foregroundSeq(t *testing.T, c color.Color) string {
	t.Helper()
	sample := lipgloss.NewStyle().Foreground(c).Render("#")
	idx := strings.Index(sample, "#")
	if idx <= 0 {
		t.Fatalf("could not locate color sequence in sample %q", sample)
	}
	return strings.TrimSuffix(sample[:idx], "m")
}

func TestRow_DimsNonJobURLsAndMarksNotOpenable(t *testing.T) {
	styles.SwitchTheme(styles.Github)
	jobItem := NewSearchResultItem(&gojenkins.Suggestion{
		Name:  "pipeline",
		Type:  "org.jenkinsci.plugins.workflow.job.WorkflowJob",
		Group: "Items",
		URL:   "/job/pipeline/",
	})
	nodeItem := NewSearchResultItem(&gojenkins.Suggestion{
		Name:  "Built-In Node",
		Group: "Nodes",
		URL:   "/computer/(built-in)/",
	})

	jobRow := renderResultRow(jobItem, 60, false)
	nodeRow := renderResultRow(nodeItem, 60, false)
	selectedNode := renderResultRow(nodeItem, 60, true)

	if !strings.Contains(ansi.Strip(jobRow), "pipeline") || !strings.Contains(ansi.Strip(jobRow), "Pipeline") {
		t.Fatalf("job row missing name or type metadata: %q", ansi.Strip(jobRow))
	}
	if !strings.Contains(ansi.Strip(nodeRow), "Built-In Node") || !strings.Contains(ansi.Strip(nodeRow), "Not openable") {
		t.Fatalf("node row missing name or non-openable badge: %q", ansi.Strip(nodeRow))
	}

	dimSeq := foregroundSeq(t, styles.GetTheme().SubtleText)
	if !strings.Contains(nodeRow, dimSeq) {
		t.Errorf("unselected node row should use SubtleText: %q", nodeRow)
	}
	if !strings.Contains(selectedNode, dimSeq) {
		t.Errorf("selected node row should stay dimmed: %q", selectedNode)
	}
}

func TestRow_AlignsTypeIconsAndShowsMetadata(t *testing.T) {
	styles.SwitchTheme(styles.Github)
	cases := []struct {
		item      resultItem
		name      string
		icon      string
		wantBadge string
	}{
		{
			item:      favoriteItem{FavoriteRecord: store.FavoriteRecord{Name: "job", URL: "http://jenkins/job/job/", Kind: "job"}},
			name:      "job",
			icon:      styles.WorkflowJobIcon,
			wantBadge: "Job",
		},
		{
			item:      favoriteItem{FavoriteRecord: store.FavoriteRecord{Name: "folder", URL: "http://jenkins/job/folder/", Kind: "folder"}},
			name:      "folder",
			icon:      strings.TrimSpace(styles.FolderIcon),
			wantBadge: "Folder",
		},
		{
			item:      favoriteItem{FavoriteRecord: store.FavoriteRecord{Name: "branches", URL: "http://jenkins/job/branches/", Kind: "multibranch"}},
			name:      "branches",
			icon:      styles.BranchIcon,
			wantBadge: "Multibranch",
		},
		{
			item:      NewSearchResultItem(&gojenkins.Suggestion{Name: "other", URL: "/job/other/", Icon: "symbol-status-blue"}),
			name:      "other",
			icon:      "•",
			wantBadge: styles.SuccessIcon + " Item",
		},
	}

	var expectedCol int
	for i, tc := range cases {
		line := ansi.Strip(renderRowLines(t, tc.item, 60, false)[0])
		prefix, _, found := strings.Cut(line, tc.name)
		if !found {
			t.Fatalf("%s: name not found in %q", tc.name, line)
		}
		if strings.TrimSpace(prefix) != tc.icon {
			t.Errorf("%s: icon = %q, want %q in %q", tc.name, strings.TrimSpace(prefix), tc.icon, line)
		}
		col := lipgloss.Width(prefix)
		if i == 0 {
			expectedCol = col
		} else if col != expectedCol {
			t.Errorf("%s: leaf starts at col %d, want %d in %q", tc.name, col, expectedCol, line)
		}
		if !strings.Contains(line, tc.wantBadge) {
			t.Errorf("%s: missing metadata %q in %q", tc.name, tc.wantBadge, line)
		}
	}
}

func TestRow_StacksLeafOverAlignedBreadcrumb(t *testing.T) {
	styles.SwitchTheme(styles.Github)
	item := NewSearchResultItem(&gojenkins.Suggestion{
		Name: "Ops » Monitoring » long-running-scan",
		URL:  "/job/Ops/job/Monitoring/job/long-running-scan/",
	})
	lines := renderRowLines(t, item, 60, true)

	title, path := ansi.Strip(lines[0]), ansi.Strip(lines[1])
	if !strings.Contains(title, "▸") {
		t.Errorf("selected row should show ▸ pointer: %q", title)
	}
	if !strings.Contains(title, "long-running-scan") || strings.Contains(title, "Monitoring") {
		t.Errorf("title line should hold only the leaf: %q", title)
	}
	if strings.TrimSpace(path) != "Ops » Monitoring" {
		t.Errorf("path line = %q, want breadcrumb", path)
	}
	if strings.Contains(title+path, "/job/") {
		t.Errorf("URL should not be rendered: %q / %q", title, path)
	}
	if lipgloss.Width(title[:strings.Index(title, "long")]) != lipgloss.Width(path[:strings.Index(path, "Ops")]) {
		t.Errorf("breadcrumb should align under the leaf:\n%q\n%q", title, path)
	}
}

func TestRow_PlaceholderWithoutBreadcrumb(t *testing.T) {
	styles.SwitchTheme(styles.Github)
	rootJob := NewSearchResultItem(&gojenkins.Suggestion{Name: "pipeline", Group: "Items", URL: "/job/pipeline/"})
	node := NewSearchResultItem(&gojenkins.Suggestion{Name: "Built-In Node", Group: "Nodes", URL: "/computer/(built-in)/"})

	if got := strings.TrimSpace(ansi.Strip(renderRowLines(t, rootJob, 60, false)[1])); got != "(root)" {
		t.Errorf("root job path line = %q, want (root)", got)
	}
	if got := strings.TrimSpace(ansi.Strip(renderRowLines(t, node, 60, false)[1])); got != "Nodes" {
		t.Errorf("node path line = %q, want group label", got)
	}
}

func TestRow_SelectionPaintsBothLinesFullWidth(t *testing.T) {
	styles.SwitchTheme(styles.Github)
	item := NewSearchResultItem(&gojenkins.Suggestion{Name: "Ops » scan", URL: "/job/Ops/job/scan/"})
	bg := lipgloss.NewStyle().Background(styles.GetTheme().SelectedBackground).Render("#")
	bgSeq := bg[strings.Index(bg, "[")+1 : strings.Index(bg, "m")]
	for i, line := range renderRowLines(t, item, 44, true) {
		if w := lipgloss.Width(line); w != 44 {
			t.Errorf("selected line %d width = %d, want 44", i, w)
		}
		if !strings.Contains(line, bgSeq) {
			t.Errorf("selected line %d missing SelectedBackground: %q", i, line)
		}
	}
}

func TestRow_TruncatesToWidthWithoutOverflow(t *testing.T) {
	styles.SwitchTheme(styles.Github)
	item := NewSearchResultItem(&gojenkins.Suggestion{
		Name: "Platform » Infrastructure » Team-A » Nightly » a-very-long-job-name-that-overflows",
		URL:  "/job/Platform/job/Infrastructure/job/Team-A/job/Nightly/job/a-very-long-job-name-that-overflows/",
	})
	lines := renderRowLines(t, item, 30, false)
	for i, line := range lines {
		if w := lipgloss.Width(line); w != 30 {
			t.Errorf("line %d width = %d, want 30: %q", i, w, ansi.Strip(line))
		}
	}
	title, path := ansi.Strip(lines[0]), ansi.Strip(lines[1])
	if !strings.Contains(title, "a-very") || !strings.Contains(title, "…") {
		t.Errorf("leaf should be cut from the right with ellipsis: %q", title)
	}
	path = strings.TrimSpace(path)
	if !strings.HasPrefix(path, "…") || !strings.HasSuffix(path, "Nightly") {
		t.Errorf("breadcrumb should be cut from the left: %q", path)
	}
}

func TestSearchResultModel_RendersRowSeparatorsAndResizes(t *testing.T) {
	styles.SwitchTheme(styles.Github)
	m := NewSearcResultModel(nil, 40, 10, testKeymapConf())
	m.setFocused(true)
	m.setItems([]resultItem{
		NewSearchResultItem(&gojenkins.Suggestion{Name: "Ops » alpha", URL: "/job/Ops/job/alpha/"}),
		NewSearchResultItem(&gojenkins.Suggestion{Name: "Ops » beta", URL: "/job/Ops/job/beta/"}),
	})
	m.handleWindowSize(tea.WindowSizeMsg{Width: 70, Height: 10})

	lines := strings.Split(m.View(), "\n")
	if len(lines) != 10 {
		t.Fatalf("rendered height = %d, want 10", len(lines))
	}
	for i, line := range lines {
		if w := lipgloss.Width(line); w != 70 {
			t.Errorf("line %d width after resize = %d, want 70: %q", i, w, ansi.Strip(line))
		}
	}
	// Line 2 sits between the two 2-line rows and must be a subtle horizontal rule.
	if sep := ansi.Strip(lines[2]); sep != strings.Repeat("─", 70) {
		t.Errorf("row separator line = %q, want 70-wide horizontal rule", sep)
	}
}
