package folder

import (
	"strings"
	"testing"

	"github.com/atm1020/jenktui/src/jobref"
	"github.com/atm1020/jenktui/src/ui/styles"
	"github.com/atm1020/jenktui/src/ui/util"

	"github.com/atm1020/gojenkins"
	"github.com/charmbracelet/x/ansi"
)

func boolPtr(b bool) *bool { return &b }

// glyphOf strips a rendered icon down to its glyph, so assertions don't
// depend on which base style (selected or not) it was rendered with.
func glyphOf(rendered string) string {
	return ansi.Strip(rendered)
}

func trimmed(icon string) string { return strings.TrimSpace(icon) }

func TestGetWeatherIcon(t *testing.T) {
	t.Parallel()
	theme := styles.GetTheme()

	t.Run("no_health_data_is_unavailable", func(t *testing.T) {
		t.Parallel()
		if got := glyphOf(child{HealthReport: nil}.weatherIcon(theme.S().Base)); got != trimmed(styles.NotAvailable) {
			t.Errorf("missing health data = %q, want the unavailable indicator %q", got, styles.NotAvailable)
		}
	})

	tests := []struct {
		name  string
		score int64
		want  string
	}{
		{"sunny_at_100", 100, trimmed(styles.SunnyIcon)},
		{"sunny_at_80_boundary", 80, trimmed(styles.SunnyIcon)},
		{"one_cloud_at_79_boundary", 79, trimmed(styles.OvercastIcon)},
		{"one_cloud_at_60_boundary", 60, trimmed(styles.OvercastIcon)},
		{"cloudy_at_59_boundary", 59, trimmed(styles.CloudyIcon)},
		{"cloudy_at_40_boundary", 40, trimmed(styles.CloudyIcon)},
		{"storm_at_39_boundary", 39, trimmed(styles.ThunderStormIcon)},
		{"storm_at_0", 0, trimmed(styles.ThunderStormIcon)},
	}
	for _, tt := range tests {
		got := glyphOf(child{HealthReport: []gojenkins.HealthReport{{Score: tt.score}}}.weatherIcon(theme.S().Base))
		if got != tt.want {
			t.Errorf("%s: weatherIcon(score=%d) = %q, want %q", tt.name, tt.score, got, tt.want)
		}
	}
}

// TestGetWeatherIcon_UsesLowestOfSeveralReports covers the case Jenkins
// actually produces on a job with more than one health metric (build
// stability plus test results, say): the weather column must show the most
// concerning of them, not whichever happened to be listed first.
func TestGetWeatherIcon_UsesLowestOfSeveralReports(t *testing.T) {
	t.Parallel()
	theme := styles.GetTheme()

	got := glyphOf(child{HealthReport: []gojenkins.HealthReport{
		{Score: 100},
		{Score: 20},
		{Score: 65},
	}}.weatherIcon(theme.S().Base))
	if want := trimmed(styles.ThunderStormIcon); got != want {
		t.Errorf("getWeatherIcon(100,20,65) = %q, want storm %q from the lowest score", got, want)
	}
}

func TestIsOrphaned(t *testing.T) {
	t.Parallel()
	const pipelineClass = "org.jenkinsci.plugins.workflow.job.WorkflowJob"
	tests := []struct {
		name string
		item child
		want bool
	}{
		{
			// Jenkins omits buildable for kinds it does not apply to, so an
			// absent value means "not applicable" and must not disable a row.
			name: "absent_buildable_is_not_disabled",
			item: child{Class: pipelineClass, Buildable: nil},
			want: false,
		},
		{
			name: "orphaned_branch",
			item: child{Class: pipelineClass, Buildable: boolPtr(false)},
			want: true,
		},
		{
			name: "active_branch",
			item: child{Class: pipelineClass, Buildable: boolPtr(true)},
			want: false,
		},
		{
			// Regression: a plain sub-folder is never "buildable" either, so
			// without the class check every folder child would render as
			// struck-through/disabled.
			name: "plain_subfolder_never_orphaned",
			item: child{Class: "com.cloudbees.hudson.plugins.folder.Folder", Buildable: boolPtr(false)},
			want: false,
		},
		{
			name: "multibranch_container_never_orphaned",
			item: child{Class: "org.jenkinsci.plugins.workflow.multibranch.WorkflowMultiBranchProject", Buildable: boolPtr(false)},
			want: false,
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			if got := tt.item.isOrphaned(); got != tt.want {
				t.Errorf("isOrphaned(%+v) = %v, want %v", tt.item, got, tt.want)
			}
		})
	}
}

func TestFormatBuildRefTime(t *testing.T) {
	t.Parallel()

	if got := formatBuildRefTime(nil); got != "N/A" {
		t.Errorf("nil ref = %q, want N/A", got)
	}
	const timestamp = int64(1731000000000)
	got := formatBuildRefTime(&gojenkins.BuildRef{Number: 5, Timestamp: timestamp})
	if !strings.Contains(got, "#5") {
		t.Errorf("formatBuildRefTime = %q, want it to carry the build number #5", got)
	}
	if want := util.FormatStartTime(timestamp); !strings.Contains(got, want) {
		t.Errorf("formatBuildRefTime = %q, want it to carry the build timestamp %q", got, want)
	}
}

func TestFormatLastBuildDuration(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name string
		item child
		want string
	}{
		{
			name: "no_last_build",
			item: child{Color: "notbuilt"},
			want: "N/A",
		},
		{
			name: "completed_build_shows_duration",
			item: child{Color: "blue", LastBuild: &gojenkins.BuildRef{Duration: 26000}},
			want: "26s",
		},
		{
			// Jenkins reports duration 0 while a build is running, so without
			// the animated-color check an in-progress job claims it finished
			// instantly.
			name: "running_build_is_not_zero_duration",
			item: child{Color: "blue_anime", LastBuild: &gojenkins.BuildRef{Duration: 0}},
			want: "Running",
		},
		{
			name: "first_ever_run_is_running",
			item: child{Color: "notbuilt_anime", LastBuild: &gojenkins.BuildRef{Duration: 0}},
			want: "Running",
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			if got := tt.item.lastBuildDuration(); got != tt.want {
				t.Errorf("formatLastBuildDuration(%+v) = %q, want %q", tt.item, got, tt.want)
			}
		})
	}
}

// TestAnimatedColorsKeepMeaningfulStatus guards against in-progress jobs
// falling through to "Unknown": Jenkins encodes "building" as an "_anime"
// suffix on the outcome color, not as a distinct color.
func TestAnimatedColorsKeepMeaningfulStatus(t *testing.T) {
	t.Parallel()
	theme := styles.GetTheme()

	for _, color := range []string{"blue_anime", "red_anime", "yellow_anime", "notbuilt_anime"} {
		if got := (child{Color: color}).statusLabel(); got != "Running" {
			t.Errorf("statusLabel(%q) = %q, want Running", color, got)
		}
		if got := glyphOf(child{Color: color}.statusIcon(theme.S().Base)); got != trimmed(styles.WaitingIcon) {
			t.Errorf("statusIcon(%q) = %q, want the running icon", color, got)
		}
	}

	// Non-animated colors are unaffected.
	if got := (child{Color: "blue"}).statusLabel(); got != "Success" {
		t.Errorf(`statusLabel("blue") = %q, want Success`, got)
	}
	if got := (child{Color: "wat"}).statusLabel(); got != "Unknown" {
		t.Errorf(`statusLabel("wat") = %q, want Unknown`, got)
	}
}

// TestChildTypeReflectsItsContainer: a branch of a MultiBranch Pipeline is an
// ordinary WorkflowJob under the hood, so class alone renders it as
// "Pipeline". Inside a MultiBranch page that's technically true and
// practically useless — every row would say the same thing. The container's
// own kind is what makes the row meaningful.
func TestChildTypeReflectsItsContainer(t *testing.T) {
	t.Parallel()
	theme := styles.GetTheme()

	const (
		pipelineClass    = "org.jenkinsci.plugins.workflow.job.WorkflowJob"
		folderClass      = "com.cloudbees.hudson.plugins.folder.Folder"
		multiBranchClass = "org.jenkinsci.plugins.workflow.multibranch.WorkflowMultiBranchProject"
	)

	tests := []struct {
		name      string
		item      child
		wantLabel string
		wantIcon  string
	}{
		{
			name:      "workflow_job_inside_multibranch_is_a_branch",
			item:      child{Class: pipelineClass, ParentKind: jobref.KindMultiBranch},
			wantLabel: "Branch",
			wantIcon:  styles.BranchIcon,
		},
		{
			name:      "workflow_job_inside_a_folder_is_a_pipeline",
			item:      child{Class: pipelineClass, ParentKind: jobref.KindFolder},
			wantLabel: "Pipeline",
			wantIcon:  styles.WorkflowJobIcon,
		},
		{
			// An Organization Folder's children are MultiBranch projects;
			// those keep their own identity regardless of the parent.
			name:      "multibranch_inside_a_folder_stays_multibranch",
			item:      child{Class: multiBranchClass, ParentKind: jobref.KindFolder},
			wantLabel: "Multibranch",
			wantIcon:  styles.BranchIcon,
		},
		{
			name:      "nested_folder_is_unaffected_by_its_parent",
			item:      child{Class: folderClass, ParentKind: jobref.KindMultiBranch},
			wantLabel: "Folder",
			wantIcon:  styles.FolderIcon,
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			if got := tt.item.classLabel(); got != tt.wantLabel {
				t.Errorf("classLabel = %q, want %q", got, tt.wantLabel)
			}
			if got := glyphOf(tt.item.classIcon(theme.S().Base)); got != trimmed(tt.wantIcon) {
				t.Errorf("classIcon = %q, want %q", got, tt.wantIcon)
			}
		})
	}
}
