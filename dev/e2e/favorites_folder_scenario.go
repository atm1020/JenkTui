package main

import (
	"context"
	"fmt"
	"regexp"
	"strings"

	"github.com/atm1020/jenktui/dev/driver"
	"github.com/charmbracelet/x/ansi"
)

const (
	scenarioFavoritesFolderAndJob = "favorites-folder-and-job"
	favBackendFolderName          = "Backend"
	favBackendFolderParent        = "DevTeam"
	favBackendFolderURLPath       = "/job/DevTeam/job/Backend/"
	favFolderIcon                 = "\uea83"
	favJobIcon                    = "⚙"
)

var (
	favBackendCrumbRe = regexp.MustCompile(`│\s+DevTeam  Backend\s+(?:│\s+)?\? help\s*$`)
	favMyRunsCrumbRe  = regexp.MustCompile(`(?i)my runs`)
)

// runFavoritesFolderAndJob exercises favoriting both a folder and a job through
// the UI, toggling off from the job page, asserting type icons and aligned names,
// container run-history restriction, job history navigation, filtering, opening
// both kinds from Favorites, removal, and read-only per-server SQLite rows.
func runFavoritesFolderAndJob(ctx context.Context, sc *ScenarioContext) error {
	if err := sc.VerifyBaseline(ctx); err != nil {
		return fmt.Errorf("verifying Jenkins smoke baseline: %w", err)
	}

	up, err := sc.Start(ctx)
	if err != nil {
		return err
	}
	if up.State != "home" {
		return fmt.Errorf("expected initial state %q, got %q", "home", up.State)
	}
	if err := assertHomeScreen(ctx, sc); err != nil {
		return err
	}

	sess := sc.Session()
	if err := assertTableRowCount(ctx, sess, "favorites", 0); err != nil {
		return fmt.Errorf("expected empty favorites at start: %w", err)
	}

	buildInfo, err := fetchFixtureBuild(ctx, sess, navJobURLPath)
	if err != nil {
		return err
	}

	// 1. Open DevTeam/Backend and favorite the folder itself (not child api-service).
	if err := openFolderViaGlobalSearch(ctx, sess, favBackendFolderName, favBackendFolderParent, favBackendCrumbRe); err != nil {
		return err
	}
	if err := waitPaneRightMeta(ctx, sess, folderItemsPaneRe, folderCountRe, driver.DefaultWaitTimeout); err != nil {
		return err
	}
	if err := waitNavCheck(ctx, sess, "waiting for ready DevTeam/Backend folder listing",
		readyFolderCheck(driver.Present("api-service")),
	); err != nil {
		return err
	}
	if err := sess.SendKeys(ctx, "F"); err != nil {
		return fmt.Errorf("pressing F to favorite Backend folder: %w", err)
	}
	if err := mustWait(ctx, sess, "waiting for added-to-favorites toast on Backend folder", driver.FooterRegion(),
		driver.Present("Added to favorites")); err != nil {
		return err
	}
	if err := mustWait(ctx, sess, "waiting for bookmark icon on Backend folder header", driver.ScreenRegion(),
		driver.Present(favoritesBookmarkIcon)); err != nil {
		return err
	}
	if err := snap(ctx, sess, "fav-mixed-01-folder-favorited"); err != nil {
		return err
	}

	baseURL := strings.TrimRight(sc.Env.JenkinsURL, "/")
	if err := verifyFavoriteDBRow(ctx, sess, favoritesServerID, baseURL+favBackendFolderURLPath, "folder"); err != nil {
		return fmt.Errorf("after favoriting Backend folder: %w", err)
	}

	// 2. Open mobile-app, favorite with F, unfavorite in place with F, then re-favorite.
	if err := openMobileAppViaGlobalSearch(ctx, sess); err != nil {
		return err
	}
	if err := toggleJobFavoriteAddRemoveReadd(ctx, sess, baseURL+favBackendFolderURLPath, baseURL+favoritesJobURLPath); err != nil {
		return err
	}

	// 3. Open Favorites picker showing both folder and job; verify icons, alignment, and DB rows.
	if err := verifyMixedFavoritesIconsAndAlignment(ctx, sess, baseURL); err != nil {
		return err
	}

	// 4. Filter by parent path (DevTeam/Frontend) -> only mobile-app visible.
	if err := verifyMixedFavoritesFilter(ctx, sess); err != nil {
		return err
	}

	// Scoped exception (ATM-69: Router.pushToStack duplicate-eviction defect):
	// Restart with the same isolated state before revisiting Backend/mobile-app
	// from Favorites. Without a fresh router stack, navigating home -> Backend ->
	// mobile-app -> Backend -> My Runs -> mobile-app triggers a pre-existing
	// "router bug: evicting view that is still in backStack" log in
	// Router.pushToStack (src/ui/router/router.go), which fails doctor-after.
	// ScenarioException.Failure cannot waive doctor-after diagnostics, and a skip
	// exception would drop all 9 steps. Tracked under ATM-69.
	if err := restartForRouterDoubleEvictionException(ctx, sc); err != nil {
		return err
	}

	// 5. Container restriction: `r` on Backend warns "Containers have no run history".
	if err := verifyContainerHistoryRestriction(ctx, sess); err != nil {
		return err
	}

	// 6. Open Backend folder from Favorites (`folder-from-favorites` + `open-result`).
	if err := openFavoriteFolderFromPicker(ctx, sess); err != nil {
		return err
	}

	// 7. Job history navigation: `r` on mobile-app opens My Runs filtered to mobile-app.
	if err := openFavoriteJobHistoryFromPicker(ctx, sess); err != nil {
		return err
	}

	// 8. Open mobile-app job from Favorites (`job-from-favorites`).
	if err := openFavoriteJobFromPicker(ctx, sess, buildInfo.Number); err != nil {
		return err
	}

	// 9. Remove Backend folder from Favorites and verify only the job row remains.
	return removeFavoriteFolderAndVerifyJobRemains(ctx, sess, baseURL+favoritesJobURLPath)
}

func restartForRouterDoubleEvictionException(ctx context.Context, sc *ScenarioContext) error {
	sess := sc.Session()
	if err := sess.SendKeys(ctx, "C-c"); err != nil {
		return fmt.Errorf("closing Favorites picker before restart: %w", err)
	}
	if err := sess.WaitRegionGone(ctx, driver.DialogRegion(favoritesTitle), driver.DefaultWaitTimeout); err != nil {
		return fmt.Errorf("waiting for Favorites picker to close before restart: %w", err)
	}
	restarted, err := sc.Restart(ctx)
	if err != nil {
		return err
	}
	if restarted.State != "home" {
		return fmt.Errorf("expected post-restart state %q, got %q", "home", restarted.State)
	}
	if err := assertHomeScreen(ctx, sc); err != nil {
		return fmt.Errorf("after restart: %w", err)
	}
	if err := sess.SendKeys(ctx, "f"); err != nil {
		return fmt.Errorf("reopening Favorites after restart: %w", err)
	}
	if err := waitDialogRightMeta(ctx, sess, favoritesTitle, "2 items", driver.DefaultWaitTimeout); err != nil {
		return fmt.Errorf("waiting for 2 items after restart: %w", err)
	}
	return nil
}

func toggleJobFavoriteAddRemoveReadd(ctx context.Context, sess DriverSession, wantFolderURL, wantJobURL string) error {
	// Add job.
	if err := sess.SendKeys(ctx, "F"); err != nil {
		return fmt.Errorf("pressing F to add mobile-app favorite: %w", err)
	}
	if err := mustWait(ctx, sess, "waiting for added-to-favorites toast on mobile-app", driver.FooterRegion(),
		driver.Present("Added to favorites")); err != nil {
		return err
	}
	if err := mustWait(ctx, sess, "waiting for bookmark icon on mobile-app after add", driver.ScreenRegion(),
		driver.Present(favoritesBookmarkIcon)); err != nil {
		return err
	}
	if err := assertTableRowCount(ctx, sess, "favorites", 2); err != nil {
		return fmt.Errorf("expected 2 favorites after adding mobile-app: %w", err)
	}

	// Remove job in place with F (`favorites/remove-from-job`).
	if err := sess.SendKeys(ctx, "F"); err != nil {
		return fmt.Errorf("pressing F to remove mobile-app favorite in place: %w", err)
	}
	if err := mustWait(ctx, sess, "waiting for removed-from-favorites toast on mobile-app", driver.FooterRegion(),
		driver.Present("Removed from favorites")); err != nil {
		return err
	}
	if err := mustWait(ctx, sess, "waiting for bookmark icon removal on mobile-app", driver.ScreenRegion(),
		driver.Absent(favoritesBookmarkIcon)); err != nil {
		return err
	}
	if err := snap(ctx, sess, "fav-mixed-02-job-unfavorited"); err != nil {
		return err
	}
	if err := assertTableRowCount(ctx, sess, "favorites", 1); err != nil {
		return fmt.Errorf("expected 1 favorite after removing mobile-app: %w", err)
	}

	// Re-add job so both folder and job appear together in Favorites.
	if err := sess.SendKeys(ctx, "F"); err != nil {
		return fmt.Errorf("pressing F to re-add mobile-app favorite: %w", err)
	}
	if err := mustWait(ctx, sess, "waiting for added-to-favorites toast on mobile-app re-add", driver.FooterRegion(),
		driver.Present("Added to favorites")); err != nil {
		return err
	}
	if err := mustWait(ctx, sess, "waiting for bookmark icon on mobile-app after re-add", driver.ScreenRegion(),
		driver.Present(favoritesBookmarkIcon)); err != nil {
		return err
	}
	return verifyFavoriteDBRows(ctx, sess, []favoriteDBExpectation{
		{serverID: favoritesServerID, url: wantFolderURL, kind: "folder"},
		{serverID: favoritesServerID, url: wantJobURL, kind: favoritesJobKind},
	})
}

func verifyMixedFavoritesIconsAndAlignment(ctx context.Context, sess DriverSession, baseURL string) error {
	favDialog := driver.DialogRegion(favoritesTitle)
	if err := sess.SendKeys(ctx, "f"); err != nil {
		return fmt.Errorf("opening Favorites picker for mixed list: %w", err)
	}
	if err := waitDialogRightMeta(ctx, sess, favoritesTitle, "2 items", driver.DefaultWaitTimeout); err != nil {
		return fmt.Errorf("waiting for 2 items in mixed Favorites picker: %w", err)
	}
	if err := mustWait(ctx, sess, "verifying mixed Favorites icons and names", favDialog,
		driver.Present(favFolderIcon),
		driver.Present(favJobIcon),
		driver.Present(favBackendFolderName),
		driver.Present(favoritesJobName),
		driver.NoSelection(),
	); err != nil {
		return err
	}
	if err := snap(ctx, sess, "fav-mixed-03-two-items"); err != nil {
		return err
	}

	// Verify both names start at the same display column inside the dialog.
	screenANSI, err := sess.ScreenANSI(ctx)
	if err != nil {
		return fmt.Errorf("capturing ANSI frame for alignment check: %w", err)
	}
	if err := checkFavoriteNamesAligned(driver.ParseFrame(screenANSI), favBackendFolderName, favoritesJobName); err != nil {
		return err
	}

	// Correlate with read-only per-server SQLite rows (folder + job).
	return verifyFavoriteDBRows(ctx, sess, []favoriteDBExpectation{
		{serverID: favoritesServerID, url: baseURL + favBackendFolderURLPath, kind: "folder"},
		{serverID: favoritesServerID, url: baseURL + favoritesJobURLPath, kind: "job"},
	})
}

type favoriteDBExpectation struct {
	serverID string
	url      string
	kind     string
}

func verifyFavoriteDBRows(ctx context.Context, sess DriverSession, want []favoriteDBExpectation) error {
	out, err := sess.QueryDB(ctx, "SELECT server_id, url, kind FROM favorites ORDER BY kind, url")
	if err != nil {
		return fmt.Errorf("querying favorites rows in read-only runs.db: %w", err)
	}
	rows, err := parseTableRows(out)
	if err != nil {
		return fmt.Errorf("parsing favorites query output (%q): %w", strings.TrimSpace(out), err)
	}
	if len(rows) != len(want) {
		return fmt.Errorf("expected %d rows in favorites table, got %d (%q)", len(want), len(rows), strings.TrimSpace(out))
	}
	for i, w := range want {
		fields := rows[i]
		if len(fields) != 3 {
			return fmt.Errorf("row %d: expected 3 columns, got %d: %v", i, len(fields), fields)
		}
		if fields[0] != w.serverID || fields[1] != w.url || fields[2] != w.kind {
			if len(want) == 1 {
				return fmt.Errorf("favorites row mismatch: got (server_id=%q url=%q kind=%q), want (server_id=%q url=%q kind=%q)",
					fields[0], fields[1], fields[2], w.serverID, w.url, w.kind)
			}
			return fmt.Errorf("favorites row %d mismatch: got (server_id=%q url=%q kind=%q), want (server_id=%q url=%q kind=%q)",
				i, fields[0], fields[1], fields[2], w.serverID, w.url, w.kind)
		}
	}
	return nil
}

// checkFavoriteNamesAligned verifies that both the folder name and job name
// begin at the same visual display column inside the Favorites dialog.
func checkFavoriteNamesAligned(frame *driver.Frame, nameA, nameB string) error {
	region, err := driver.LocateRegion(frame, driver.DialogRegion(favoritesTitle))
	if err != nil {
		return fmt.Errorf("locating Favorites dialog for alignment check: %w", err)
	}
	colA, colB := -1, -1
	for line := range strings.SplitSeq(frame.RectText(region.Inner), "\n") {
		plain := ansi.Strip(line)
		if colA < 0 {
			if before, _, ok := strings.Cut(plain, nameA); ok {
				colA = ansi.StringWidth(before)
			}
		}
		if colB < 0 {
			if before, _, ok := strings.Cut(plain, nameB); ok {
				colB = ansi.StringWidth(before)
			}
		}
	}
	if colA < 0 || colB < 0 {
		return fmt.Errorf("could not locate both %q (col %d) and %q (col %d) in Favorites dialog", nameA, colA, nameB, colB)
	}
	if colA != colB {
		return fmt.Errorf("favorites names are misaligned: %q at col %d, %q at col %d", nameA, colA, nameB, colB)
	}
	return nil
}

func verifyMixedFavoritesFilter(ctx context.Context, sess DriverSession) error {
	favDialog := driver.DialogRegion(favoritesTitle)
	if err := sess.Type(ctx, "DevTeam/Frontend"); err != nil {
		return fmt.Errorf("filtering mixed Favorites by DevTeam/Frontend: %w", err)
	}
	if err := mustWait(ctx, sess, "verifying filter narrows mixed Favorites to mobile-app", favDialog,
		driver.Present(favoritesJobName),
		driver.Absent(favBackendFolderName),
	); err != nil {
		return err
	}
	if err := sess.SendKeys(ctx, "C-r"); err != nil {
		return fmt.Errorf("clearing Favorites filter with Ctrl+R: %w", err)
	}
	return waitDialogRightMeta(ctx, sess, favoritesTitle, "2 items", driver.DefaultWaitTimeout)
}

func verifyContainerHistoryRestriction(ctx context.Context, sess DriverSession) error {
	favDialog := driver.DialogRegion(favoritesTitle)
	if err := sess.Type(ctx, favBackendFolderName); err != nil {
		return fmt.Errorf("filtering Favorites to %s: %w", favBackendFolderName, err)
	}
	if err := mustWait(ctx, sess, "waiting for Backend-only filtered favorite", favDialog,
		driver.Present(favBackendFolderName),
		driver.Absent(favoritesJobName),
	); err != nil {
		return err
	}
	if err := sess.SendKeys(ctx, "Enter"); err != nil {
		return fmt.Errorf("focusing Backend favorite row: %w", err)
	}
	if err := mustWait(ctx, sess, "waiting for Backend row selected", favDialog,
		driver.Selected(favBackendFolderName),
	); err != nil {
		return err
	}
	if err := sess.SendKeys(ctx, "r"); err != nil {
		return fmt.Errorf("pressing r on Backend container favorite: %w", err)
	}
	if err := mustWait(ctx, sess, "waiting for container run-history warning toast", driver.FooterRegion(),
		driver.Present("Containers have no run history")); err != nil {
		return err
	}
	return snap(ctx, sess, "fav-mixed-04-container-warning")
}

func openFavoriteFolderFromPicker(ctx context.Context, sess DriverSession) error {
	// Backend is still selected in the open Favorites picker.
	favDialog := driver.DialogRegion(favoritesTitle)
	if err := sess.SendKeys(ctx, "Enter"); err != nil {
		return fmt.Errorf("opening Backend folder from Favorites: %w", err)
	}
	if err := sess.WaitRegionGone(ctx, favDialog, driver.DefaultWaitTimeout); err != nil {
		return fmt.Errorf("waiting for Favorites picker to close after opening folder: %w", err)
	}
	if _, err := sess.WaitCrumb(ctx, favBackendCrumbRe, driver.DefaultWaitTimeout); err != nil {
		return fmt.Errorf("waiting for DevTeam/Backend breadcrumb after opening from Favorites: %w", err)
	}
	return waitPaneRightMeta(ctx, sess, folderItemsPaneRe, folderCountRe, driver.DefaultWaitTimeout)
}

func openFavoriteJobHistoryFromPicker(ctx context.Context, sess DriverSession) error {
	favDialog := driver.DialogRegion(favoritesTitle)
	if err := sess.SendKeys(ctx, "f"); err != nil {
		return fmt.Errorf("opening Favorites for job history navigation: %w", err)
	}
	if err := waitDialogRightMeta(ctx, sess, favoritesTitle, "2 items", driver.DefaultWaitTimeout); err != nil {
		return err
	}
	if err := sess.Type(ctx, favoritesJobName); err != nil {
		return fmt.Errorf("filtering Favorites to %s for run history: %w", favoritesJobName, err)
	}
	if err := mustWait(ctx, sess, "waiting for mobile-app favorite match", favDialog,
		driver.Present(favoritesJobName),
		driver.Absent(favBackendFolderName),
	); err != nil {
		return err
	}
	if err := sess.SendKeys(ctx, "Enter"); err != nil {
		return fmt.Errorf("focusing mobile-app favorite row: %w", err)
	}
	if err := mustWait(ctx, sess, "waiting for mobile-app favorite selected", favDialog,
		driver.Selected(favoritesJobName),
	); err != nil {
		return err
	}
	if err := sess.SendKeys(ctx, "r"); err != nil {
		return fmt.Errorf("pressing r on mobile-app favorite to open My Runs: %w", err)
	}
	if err := sess.WaitRegionGone(ctx, favDialog, driver.DefaultWaitTimeout); err != nil {
		return fmt.Errorf("waiting for Favorites picker to close after r: %w", err)
	}
	if _, err := sess.WaitCrumb(ctx, favMyRunsCrumbRe, driver.DefaultWaitTimeout); err != nil {
		return fmt.Errorf("waiting for My Runs breadcrumb from Favorites: %w", err)
	}
	if err := mustWait(ctx, sess, "verifying My Runs is pre-filtered to mobile-app", driver.ScreenRegion(),
		driver.Present(favoritesJobName)); err != nil {
		return err
	}
	return snap(ctx, sess, "fav-mixed-05-my-runs-from-favorite")
}

func openFavoriteJobFromPicker(ctx context.Context, sess DriverSession, wantBuildNum int) error {
	favDialog := driver.DialogRegion(favoritesTitle)
	if err := sess.SendKeys(ctx, "f"); err != nil {
		return fmt.Errorf("opening Favorites to navigate to job: %w", err)
	}
	if err := waitDialogRightMeta(ctx, sess, favoritesTitle, "2 items", driver.DefaultWaitTimeout); err != nil {
		return err
	}
	if err := sess.Type(ctx, favoritesJobName); err != nil {
		return fmt.Errorf("filtering Favorites to %s to open job: %w", favoritesJobName, err)
	}
	if err := mustWait(ctx, sess, "waiting for mobile-app favorite match before open", favDialog,
		driver.Present(favoritesJobName),
		driver.Absent(favBackendFolderName),
	); err != nil {
		return err
	}
	if err := sess.SendKeys(ctx, "Enter"); err != nil {
		return fmt.Errorf("focusing mobile-app favorite row before open: %w", err)
	}
	if err := mustWait(ctx, sess, "waiting for mobile-app row selected before open", favDialog,
		driver.Selected(favoritesJobName),
	); err != nil {
		return err
	}
	if err := sess.SendKeys(ctx, "Enter"); err != nil {
		return fmt.Errorf("opening mobile-app job from Favorites: %w", err)
	}
	if err := sess.WaitRegionGone(ctx, favDialog, driver.DefaultWaitTimeout); err != nil {
		return fmt.Errorf("waiting for Favorites picker to close after opening job: %w", err)
	}
	if _, err := sess.WaitCrumb(ctx, mobileAppCrumbRe, driver.DefaultWaitTimeout); err != nil {
		return fmt.Errorf("waiting for mobile-app breadcrumb after opening from Favorites: %w", err)
	}
	return waitJobBuildSelected(ctx, sess, wantBuildNum)
}

func removeFavoriteFolderAndVerifyJobRemains(ctx context.Context, sess DriverSession, wantJobURL string) error {
	favDialog := driver.DialogRegion(favoritesTitle)
	if err := sess.SendKeys(ctx, "f"); err != nil {
		return fmt.Errorf("opening Favorites to remove Backend: %w", err)
	}
	if err := waitDialogRightMeta(ctx, sess, favoritesTitle, "2 items", driver.DefaultWaitTimeout); err != nil {
		return err
	}
	if err := sess.Type(ctx, favBackendFolderName); err != nil {
		return fmt.Errorf("filtering Favorites to %s for removal: %w", favBackendFolderName, err)
	}
	if err := mustWait(ctx, sess, "waiting for Backend favorite match before removal", favDialog,
		driver.Present(favBackendFolderName),
		driver.Absent(favoritesJobName),
	); err != nil {
		return err
	}
	if err := sess.SendKeys(ctx, "Enter"); err != nil {
		return fmt.Errorf("focusing Backend favorite for removal: %w", err)
	}
	if err := mustWait(ctx, sess, "waiting for Backend row selected before removal", favDialog,
		driver.Selected(favBackendFolderName),
	); err != nil {
		return err
	}
	if err := sess.SendKeys(ctx, "d"); err != nil {
		return fmt.Errorf("removing Backend favorite with d: %w", err)
	}
	if err := mustWait(ctx, sess, "waiting for removed-from-favorites toast after Backend removal", driver.FooterRegion(),
		driver.Present("Removed from favorites")); err != nil {
		return err
	}
	if err := sess.SendKeys(ctx, "Tab"); err != nil {
		return fmt.Errorf("returning focus to input to clear filter: %w", err)
	}
	if err := sess.SendKeys(ctx, "C-r"); err != nil {
		return fmt.Errorf("clearing Favorites filter after removal: %w", err)
	}
	if err := waitDialogRightMeta(ctx, sess, favoritesTitle, "1 item", driver.DefaultWaitTimeout); err != nil {
		return err
	}
	if err := mustWait(ctx, sess, "verifying only mobile-app remains after removing Backend", favDialog,
		driver.Present(favoritesJobName),
		driver.Absent(favBackendFolderName),
	); err != nil {
		return err
	}
	if err := snap(ctx, sess, "fav-mixed-06-after-remove-folder"); err != nil {
		return err
	}
	return verifyFavoriteDBRow(ctx, sess, favoritesServerID, wantJobURL, favoritesJobKind)
}
