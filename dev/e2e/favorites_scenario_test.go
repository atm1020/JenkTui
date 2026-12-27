package main

import (
	"context"
	"fmt"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/atm1020/jenktui/dev/driver"
)

// interactiveFavoritesFakeSession renders ANSI-styled frames matching JenkTui's
// Global Search, job page, and Favorites picker so favorites-lifecycle can be
// verified offline including negative selection and overlay-isolation checks.
type interactiveFavoritesFakeSession struct {
	*fakeDriverSession
	jenkinsVersion string
	route          string
	searchOpen     bool
	favOpen        bool
	resultsFocused bool
	query          string
	toast          string
	dbFavorites    []fakeFavoriteRow
	wrongSelection bool
	typedBuf       string
	snaps          []string
}

type fakeFavoriteRow struct {
	serverID string
	url      string
	kind     string
	name     string
}

func newInteractiveFavoritesFakeSession(cfg driver.Config, runID, jenkinsVersion string) *interactiveFavoritesFakeSession {
	base := newFakeDriverSession(cfg, runID)
	s := &interactiveFavoritesFakeSession{
		fakeDriverSession: base,
		jenkinsVersion:    jenkinsVersion,
		route:             "home",
	}
	s.render()
	return s
}

func (s *interactiveFavoritesFakeSession) isJobFavorited() bool {
	return len(s.dbFavorites) > 0
}

func (s *interactiveFavoritesFakeSession) render() {
	const (
		bgSel = "\x1b[44m"
		reset = "\x1b[0m"
		bgBar = "\x1b[48;5;236m"
	)
	var b strings.Builder
	if s.route == "home" {
		fmt.Fprintf(&b, "Server    %s\n", s.cfg.JenkinsURL)
		fmt.Fprintf(&b, "Jenkins   %s\n", s.jenkinsVersion)
		b.WriteString("JenkTui   dev\n")
	} else {
		mark := ""
		if s.isJobFavorited() {
			mark = " " + favoritesBookmarkIcon + " "
		}
		fmt.Fprintf(&b, "DevTeam/Frontend/mobile-app%s\n", mark)
		b.WriteString("Health Score: 100%\n")
		b.WriteString("│▸ #12  SUCCESS  1m 12s\n")
	}

	if s.searchOpen {
		inputText := s.query
		if inputText == "" {
			inputText = "Global Search"
		}
		b.WriteString("  ╭─ Global Search ──────────────────────────╮  \n")
		fmt.Fprintf(&b, "  │ > %-38s │  \n", inputText)
		b.WriteString("  │ ──────────────────────────────────────── │  \n")
		if s.query == "" || strings.Contains("mobile-app", s.query) {
			row := "  │ ⚙ mobile-app   DevTeam/Frontend          │  "
			if s.resultsFocused {
				row = fmt.Sprintf("  │ %s‣ ⚙ mobile-app   DevTeam/Frontend       %s │  ", bgSel, reset)
			}
			b.WriteString(row + "\n")
		} else {
			b.WriteString("  │ No matching jobs                         │  \n")
		}
		b.WriteString("  ╰──────────────────────────────────────────╯  \n")
	}

	if s.favOpen {
		inputText := s.query
		if inputText == "" {
			inputText = "Search Favorites..."
		}
		matches := s.matchingFavorites()
		topBorder := "  ╭─ Favorites ──────────────────────────────────────────────╮  \n"
		if len(matches) == 1 {
			topBorder = "  ╭─ Favorites ───────────────────────────────────── 1 item ─╮  \n"
		} else if len(matches) > 1 {
			topBorder = fmt.Sprintf("  ╭─ Favorites ──────────────────────────────────── %d items ─╮  \n", len(matches))
		}
		b.WriteString(topBorder)
		fmt.Fprintf(&b, "  │ > %-54s │  \n", inputText)
		b.WriteString("  │ ──────────────────────────────────────────────────────── │  \n")
		if len(s.dbFavorites) == 0 {
			b.WriteString("  │ No saved favorites                                       │  \n")
		} else if len(matches) == 0 {
			b.WriteString("  │ No matching favorites                                    │  \n")
		} else {
			for i, fav := range matches {
				display := fav.name
				if s.wrongSelection && i == 0 {
					display = "backend-api"
				}
				line := fmt.Sprintf("  │   ⚙ %-52s │  ", display)
				if s.resultsFocused && i == 0 {
					line = fmt.Sprintf("  │ %s▸ ⚙ %-52s%s │  ", bgSel, display, reset)
				}
				b.WriteString(line + "\n")
			}
		}
		if s.resultsFocused {
			b.WriteString("  │ enter navigate · d remove favorite · r go to run history │  \n")
		} else {
			b.WriteString("  │ S switch scope · enter focus results                     │  \n")
		}
		b.WriteString("  ╰──────────────────────────────────────────────────────────╯  \n")
	}

	crumb := "home"
	if s.route != "home" {
		crumb = "DevTeam  Frontend  mobile-app"
	}
	toastPart := ""
	if s.toast != "" {
		toastPart = "  " + s.toast
	}
	fmt.Fprintf(&b, "%s%s · Local │ %s%s  ? help%s\n", bgBar, s.cfg.User, crumb, toastPart, reset)
	s.screen = b.String()
}

func (s *interactiveFavoritesFakeSession) matchingFavorites() []fakeFavoriteRow {
	var out []fakeFavoriteRow
	for _, fav := range s.dbFavorites {
		if s.query == "" || strings.Contains(strings.ToLower(fav.name), strings.ToLower(s.query)) {
			out = append(out, fav)
		}
	}
	return out
}

func (s *interactiveFavoritesFakeSession) Up(ctx context.Context) (driver.UpResult, error) {
	res, err := s.fakeDriverSession.Up(ctx)
	if err != nil {
		return res, err
	}
	s.route = "home"
	s.searchOpen = false
	s.favOpen = false
	s.resultsFocused = false
	s.query = ""
	s.toast = ""
	s.render()
	return res, nil
}

func (s *interactiveFavoritesFakeSession) Restart(ctx context.Context) (driver.UpResult, error) {
	res, err := s.fakeDriverSession.Restart(ctx)
	if err != nil {
		return res, err
	}
	// Retain dbFavorites across restart to simulate isolated runs.db persistence.
	s.route = "home"
	s.searchOpen = false
	s.favOpen = false
	s.resultsFocused = false
	s.query = ""
	s.toast = ""
	s.render()
	return res, nil
}

func (s *interactiveFavoritesFakeSession) Snap(ctx context.Context, name string) (driver.SnapResult, error) {
	s.snaps = append(s.snaps, name)
	return s.fakeDriverSession.Snap(ctx, name)
}

func (s *interactiveFavoritesFakeSession) QueryDB(_ context.Context, query string) (string, error) {
	lower := strings.ToLower(query)
	if strings.Contains(lower, "count(*)") && strings.Contains(lower, "from favorites") {
		return fmt.Sprintf("cnt\n---\n%d\n", len(s.dbFavorites)), nil
	}
	if strings.Contains(lower, "select server_id, url, kind from favorites") {
		var b strings.Builder
		b.WriteString("server_id  url                                                            kind\n")
		b.WriteString("---------  -------------------------------------------------------------  ----\n")
		for _, fav := range s.dbFavorites {
			fmt.Fprintf(&b, "%-9s  %-61s  %s\n", fav.serverID, fav.url, fav.kind)
		}
		return b.String(), nil
	}
	return "cnt\n---\n0\n", nil
}

func (s *interactiveFavoritesFakeSession) Type(_ context.Context, text string) error {
	s.typedBuf += text
	if s.searchOpen || s.favOpen {
		s.query += text
	}
	s.render()
	return nil
}

func (s *interactiveFavoritesFakeSession) SendKeys(_ context.Context, keys ...string) error {
	for _, k := range keys {
		switch k {
		case "C-p":
			s.searchOpen = true
			s.favOpen = false
			s.resultsFocused = false
			s.query = ""
		case "f":
			if !s.searchOpen && !s.favOpen {
				s.favOpen = true
				s.resultsFocused = false
				s.query = ""
			}
		case "C-r":
			if s.searchOpen || s.favOpen {
				s.query = ""
				s.resultsFocused = false
			}
		case "Tab":
			if s.favOpen {
				s.resultsFocused = !s.resultsFocused
			}
		case "Enter":
			if s.searchOpen {
				if !s.resultsFocused {
					s.resultsFocused = true
				} else {
					s.searchOpen = false
					s.resultsFocused = false
					s.route = "DevTeam/Frontend/mobile-app"
				}
			} else if s.favOpen && !s.resultsFocused && len(s.matchingFavorites()) > 0 {
				s.resultsFocused = true
			}
		case "F":
			if s.route == "DevTeam/Frontend/mobile-app" && !s.searchOpen && !s.favOpen {
				if len(s.dbFavorites) == 0 {
					s.dbFavorites = append(s.dbFavorites, fakeFavoriteRow{
						serverID: favoritesServerID,
						url:      strings.TrimRight(s.cfg.JenkinsURL, "/") + favoritesJobURLPath,
						kind:     favoritesJobKind,
						name:     favoritesJobName,
					})
					s.toast = "Added to favorites"
				} else {
					s.dbFavorites = nil
					s.toast = "Removed from favorites"
				}
			}
		case "d":
			if s.favOpen && s.resultsFocused && len(s.matchingFavorites()) > 0 {
				s.dbFavorites = nil
				s.resultsFocused = false
				s.toast = "Removed from favorites"
			}
		case "C-c":
			if s.searchOpen {
				s.searchOpen = false
				s.resultsFocused = false
			} else if s.favOpen {
				s.favOpen = false
				s.resultsFocused = false
			}
		}
	}
	s.render()
	return nil
}

func TestFavoritesLifecyclePassesOffline(t *testing.T) {
	t.Parallel()

	var sess *interactiveFavoritesFakeSession
	reg := defaultRegistry()
	runner := NewSuiteRunner(reg, SuiteConfig{
		RepoRoot:     t.TempDir(),
		StateRoot:    t.TempDir(),
		EvidenceRoot: t.TempDir(),
		Selection:    Selection{ScenarioIDs: []string{scenarioFavoritesLifecycle}},
		Builder:      func(_ context.Context, _, out string) (string, error) { return out, nil },
		Env:          &fakeEnvBackend{},
		SessionFactory: func(cfg driver.Config, runID string) (DriverSession, error) {
			sess = newInteractiveFavoritesFakeSession(cfg, runID, "2.541.2")
			return sess, nil
		},
	})

	report, err := runner.Run(context.Background())
	if err != nil {
		t.Fatalf("Run(%s) failed: %v", scenarioFavoritesLifecycle, err)
	}
	if !report.Passed || len(report.Scenarios) != 1 {
		t.Fatalf("unexpected report: %+v", report)
	}

	wantSnaps := []string{
		"favorites-empty-home",
		"favorites-before-add",
		"favorites-after-add",
		"favorites-open-input-focused",
		"favorites-row-selected",
		"favorites-persisted-after-restart",
		"favorites-after-remove",
		"favorites-reopened-empty",
	}
	for _, want := range wantSnaps {
		if !slices.Contains(sess.snaps, want) {
			t.Errorf("missing expected snap %q (captured: %v)", want, sess.snaps)
		}
	}
}

func TestFavoritesWrongSelectionFailsUsefullyOffline(t *testing.T) {
	t.Parallel()

	sess := newInteractiveFavoritesFakeSession(driver.Config{
		JenkinsURL: "http://127.0.0.1:8080",
		User:       "admin",
	}, "neg-sel", "2.541.2")
	sess.route = "DevTeam/Frontend/mobile-app"
	sess.dbFavorites = []fakeFavoriteRow{{
		serverID: favoritesServerID,
		url:      "http://127.0.0.1:8080" + favoritesJobURLPath,
		kind:     favoritesJobKind,
		name:     favoritesJobName,
	}}
	sess.wrongSelection = true
	sess.favOpen = true
	sess.resultsFocused = true
	sess.render()

	_, err := sess.WaitAssert(context.Background(), driver.CheckSpec{
		Region:  driver.DialogRegion(favoritesTitle),
		Clauses: []driver.Clause{driver.Selected(favoritesJobName)},
	}, 150*time.Millisecond)
	if err == nil {
		t.Fatalf("expected wrong selection to fail, got nil")
	}
	msg := err.Error()
	if !strings.Contains(msg, favoritesJobName) || !strings.Contains(msg, "selected") {
		t.Fatalf("expected useful failure mentioning %q and selection, got:\n%s", favoritesJobName, msg)
	}
}

func TestFavoritesOverlayRejectsUnderlyingMatchOffline(t *testing.T) {
	t.Parallel()

	sess := newInteractiveFavoritesFakeSession(driver.Config{
		JenkinsURL: "http://127.0.0.1:8080",
		User:       "admin",
	}, "overlay-neg", "2.541.2")
	sess.route = "DevTeam/Frontend/mobile-app"
	sess.dbFavorites = []fakeFavoriteRow{{
		serverID: favoritesServerID,
		url:      "http://127.0.0.1:8080" + favoritesJobURLPath,
		kind:     favoritesJobKind,
		name:     favoritesJobName,
	}}
	sess.favOpen = true
	sess.query = "zzz-no-such-favorite"
	sess.render()

	frame := driver.ParseFrame(sess.screen)
	if !strings.Contains(sess.screen, favoritesJobName) {
		t.Fatalf("test setup error: underlying screen must contain %q", favoritesJobName)
	}

	presentRes := driver.Evaluate(frame, driver.CheckSpec{
		Region:  driver.DialogRegion(favoritesTitle),
		Clauses: []driver.Clause{driver.Present(favoritesJobName)},
	})
	if presentRes.OK {
		t.Fatalf("expected DialogRegion(Favorites) to reject underlying %q match behind overlay", favoritesJobName)
	}

	absentRes := driver.Evaluate(frame, driver.CheckSpec{
		Region: driver.DialogRegion(favoritesTitle),
		Clauses: []driver.Clause{
			driver.Present("No matching favorites"),
			driver.Absent(favoritesJobName),
		},
	})
	if !absentRes.OK {
		t.Fatalf("expected DialogRegion(Favorites) to confirm absence of %q inside overlay, failures: %+v", favoritesJobName, absentRes.Failures)
	}
}

func TestFavoritesDBRowMismatchFailsOffline(t *testing.T) {
	t.Parallel()

	cases := []struct {
		name string
		row  fakeFavoriteRow
	}{
		{"wrong server_id", fakeFavoriteRow{"other", "http://127.0.0.1:8080" + favoritesJobURLPath, "job", favoritesJobName}},
		{"wrong url", fakeFavoriteRow{"local", "http://127.0.0.1:8080/job/wrong/", "job", favoritesJobName}},
		{"wrong kind", fakeFavoriteRow{"local", "http://127.0.0.1:8080" + favoritesJobURLPath, "folder", favoritesJobName}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			sess := newInteractiveFavoritesFakeSession(driver.Config{JenkinsURL: "http://127.0.0.1:8080", User: "admin"}, "db-neg", "2.541.2")
			sess.dbFavorites = []fakeFavoriteRow{tc.row}
			err := verifyFavoriteDBRow(context.Background(), sess, "local", "http://127.0.0.1:8080"+favoritesJobURLPath, "job")
			if err == nil || !strings.Contains(err.Error(), "favorites row mismatch") {
				t.Fatalf("expected mismatch error for %s, got %v", tc.name, err)
			}
		})
	}
}

func TestFavoritesVisualBaselinesOffline(t *testing.T) {
	t.Parallel()

	cases := []struct {
		name  string
		path  string
		wantW int
		wantH int
	}{
		{"open-160x45", "baselines/favorites/favorites-open-160x45", 100, 28},
		{"selected-160x45", "baselines/favorites/favorites-selected-160x45", 100, 28},
		{"open-120x35", "baselines/favorites/favorites-open-120x35", 80, 22},
		{"open-80x24", "baselines/favorites/favorites-open-80x24", 53, 16},
		{"open-48x20", "baselines/favorites/favorites-open-48x20", 40, 14},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			base, err := driver.LoadBaseline(tc.path)
			if err != nil {
				t.Fatalf("LoadBaseline(%s): %v", tc.path, err)
			}
			m := base.Metadata
			if m.SchemaVersion != driver.SnapshotSchemaVersion ||
				m.Region != `dialog("Favorites")` ||
				m.Theme == "" || m.Locale == "" || m.Terminal == "" || m.TmuxVersion == "" ||
				m.Width != tc.wantW || m.Height != tc.wantH {
				t.Fatalf("unexpected metadata for %s: %+v", tc.name, m)
			}
			res, err := driver.CompareSnapshot(tc.path, base.Frame, driver.SnapshotOptions{Name: tc.name})
			if err != nil || !res.Match {
				t.Fatalf("self-compare failed for %s: res=%+v err=%v", tc.name, res, err)
			}
		})
	}

	// Prove the Go entry point detects selection highlight + focus differences
	// between the real captured Favorites frames.
	selected, err := driver.LoadBaseline("baselines/favorites/favorites-selected-160x45")
	if err != nil {
		t.Fatalf("LoadBaseline selected: %v", err)
	}
	res, err := driver.CompareSnapshot(
		"baselines/favorites/favorites-open-160x45",
		selected.Frame,
		driver.SnapshotOptions{Name: "favorites-selected-vs-open"},
	)
	if err == nil || res.Match || res.StyleDiffs == 0 || res.TextDiffs == 0 {
		t.Fatalf("expected selection mismatch between open and selected baselines, got res=%+v err=%v", res, err)
	}
}
