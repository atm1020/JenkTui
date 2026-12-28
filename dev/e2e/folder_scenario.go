package main

import (
	"context"
	"fmt"
	"regexp"
	"time"

	"github.com/atm1020/jenktui/dev/driver"
)

const (
	scenarioFolderNestedNavigation = "folder-nested-navigation"
	folderRootName                 = "DevTeam"
	folderBackendName              = "Backend"
	folderFrontendName             = "Frontend"
	folderOpsName                  = "Ops"
	folderOpsChildName             = "Monitoring"
	folderChildJobName             = "mobile-app"
	folderLoadingText              = "Loading children..."
	folderErrorText                = "Could not load children."
	folderSingleItemCheckID        = "folder-single-item-pluralization"
)

var (
	folderRootCrumbRe              = regexp.MustCompile(`│\s+DevTeam\s+(?:│\s+)?\? help\s*$`)
	folderFrontendCrumbRe          = regexp.MustCompile(`│\s+DevTeam  Frontend\s+(?:│\s+)?\? help\s*$`)
	folderOpsCrumbRe               = regexp.MustCompile(`│\s+Ops\s+(?:│\s+)?\? help\s*$`)
	folderItemsPaneRe              = regexp.MustCompile(`^items$`)
	folderCountRe                  = regexp.MustCompile(`^[0-9]+ items?$`)
	folderSingleCountRe            = regexp.MustCompile(`^1 items?$`)
	folderExactSingleCountBorderRe = regexp.MustCompile(`─\s+1 item\s+─╮`)
	folderTwoCountRe               = regexp.MustCompile(`^2 items$`)
	folderFilteredCountRe          = regexp.MustCompile(`^1/2 items$`)
)

// readyFolderCheck distinguishes a loaded folder listing from a still-loading
// spinner ("Loading children...") or a failed load ("Could not load children.").
func readyFolderCheck(clauses ...driver.Clause) driver.CheckSpec {
	base := []driver.Clause{
		driver.Present("NAME"),
		driver.Absent(folderLoadingText),
		driver.Absent(folderErrorText),
	}
	base = append(base, clauses...)
	return driver.CheckSpec{
		Region:  driver.PaneRegionRegex(folderItemsPaneRe),
		Clauses: base,
	}
}

func waitPaneRightMeta(ctx context.Context, sess DriverSession, paneRe, wantRightRe *regexp.Regexp, timeout time.Duration) error {
	return waitRegionRightMeta(ctx, sess, driver.PaneRegionRegex(paneRe),
		wantRightRe.MatchString,
		fmt.Sprintf("match %s", wantRightRe), timeout)
}

// runFolderNestedNavigation exercises opening a folder from Global Search,
// filtering and clearing the listing, opening a nested folder and child job,
// and navigating Back (`b`) and Forward (`]`).
func runFolderNestedNavigation(ctx context.Context, sc *ScenarioContext) error {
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
	buildInfo, err := fetchFixtureBuild(ctx, sess, navJobURLPath)
	if err != nil {
		return err
	}

	// 1. Open DevTeam folder from Global Search.
	if err := openFolderViaGlobalSearch(ctx, sess, folderRootName, `(root)`, folderRootCrumbRe); err != nil {
		return err
	}
	if err := waitPaneRightMeta(ctx, sess, folderItemsPaneRe, folderCountRe, driver.DefaultWaitTimeout); err != nil {
		return err
	}
	if err := waitNavCheck(ctx, sess, "waiting for ready DevTeam folder listing",
		readyFolderCheck(driver.Present(folderBackendName), driver.Present(folderFrontendName)),
	); err != nil {
		return err
	}
	if err := snap(ctx, sess, "folder-01-devteam-ready"); err != nil {
		return err
	}

	// 2. Filter DevTeam with `/` -> Backend (1/2 items), keep with Enter, clear with Esc.
	if err := verifyFolderFilterAndClear(ctx, sess); err != nil {
		return err
	}

	// 3. Select Frontend nested folder and open it (folder-from-folder).
	if err := openNestedFrontendFolder(ctx, sess); err != nil {
		return err
	}

	// 4. Open mobile-app child job from DevTeam/Frontend (job-from-folder).
	if err := openMobileAppFromFolder(ctx, sess, buildInfo.Number); err != nil {
		return err
	}

	// 5. Back (`b`) to DevTeam/Frontend preserving mobile-app selection, then Forward (`]`).
	if err := verifyFolderBackAndForward(ctx, sess, buildInfo.Number); err != nil {
		return err
	}

	// 6. Open single-item Ops folder and assert exact "1 item" border text (expected failure: ATM-70).
	return verifySingleItemFolderPluralization(ctx, sess)
}

func openFolderViaGlobalSearch(
	ctx context.Context,
	sess DriverSession,
	folderName string,
	parentLabel string,
	crumbRe *regexp.Regexp,
) error {
	searchDialog := driver.DialogRegion(navSearchTitle)
	if err := sess.SendKeys(ctx, "C-p"); err != nil {
		return fmt.Errorf("opening Global Search for folder %q: %w", folderName, err)
	}
	if err := mustWait(ctx, sess, "waiting for Global Search dialog", searchDialog,
		driver.Present("Global Search..."),
	); err != nil {
		return err
	}
	if err := sess.SendKeys(ctx, "C-r"); err != nil {
		return fmt.Errorf("clearing Global Search input: %w", err)
	}
	if err := sess.Type(ctx, folderName); err != nil {
		return fmt.Errorf("typing folder %q in Global Search: %w", folderName, err)
	}
	if err := sess.SendKeys(ctx, "Enter"); err != nil {
		return fmt.Errorf("submitting Global Search for folder %q: %w", folderName, err)
	}
	if err := waitDialogRightMeta(ctx, sess, navSearchTitle, "1 item", driver.DefaultWaitTimeout); err != nil {
		return fmt.Errorf("waiting for 1 item result for folder %q: %w", folderName, err)
	}
	leafRe := regexp.MustCompile(`\s` + regexp.QuoteMeta(folderName) + `(?:\s|$)`)
	parentRe := regexp.MustCompile(`^\s*` + regexp.QuoteMeta(parentLabel) + `\s*$`)
	if err := mustWait(ctx, sess, fmt.Sprintf("waiting for %s folder result selected in Global Search", folderName), searchDialog,
		driver.SelectedRegex(leafRe),
		driver.PresentRegex(parentRe),
	); err != nil {
		return err
	}
	if err := sess.SendKeys(ctx, "Enter"); err != nil {
		return fmt.Errorf("opening folder %q from Global Search: %w", folderName, err)
	}
	if err := sess.WaitRegionGone(ctx, searchDialog, driver.DefaultWaitTimeout); err != nil {
		return fmt.Errorf("waiting for Global Search to close after opening %q: %w", folderName, err)
	}
	if _, err := sess.WaitCrumb(ctx, crumbRe, driver.DefaultWaitTimeout); err != nil {
		return fmt.Errorf("waiting for %q folder breadcrumb: %w", folderName, err)
	}
	return nil
}

func verifyFolderFilterAndClear(ctx context.Context, sess DriverSession) error {
	itemsPane := driver.PaneRegionRegex(folderItemsPaneRe)

	if err := sess.SendKeys(ctx, "/"); err != nil {
		return fmt.Errorf("opening folder filter with /: %w", err)
	}
	if err := mustWait(ctx, sess, "waiting for folder filter prompt", itemsPane,
		driver.Present(" / "),
	); err != nil {
		return err
	}
	if err := sess.Type(ctx, folderBackendName); err != nil {
		return fmt.Errorf("typing folder filter %q: %w", folderBackendName, err)
	}
	if err := waitPaneRightMeta(ctx, sess, folderItemsPaneRe, folderFilteredCountRe, driver.DefaultWaitTimeout); err != nil {
		return err
	}
	if err := mustWait(ctx, sess, "waiting for filtered DevTeam folder (1/2 items)",
		itemsPane,
		driver.Absent(folderLoadingText),
		driver.Absent(folderErrorText),
		driver.Present(folderBackendName),
		driver.Absent(folderFrontendName),
	); err != nil {
		return err
	}
	if err := sess.SendKeys(ctx, "Enter"); err != nil {
		return fmt.Errorf("keeping folder filter with Enter: %w", err)
	}
	if err := mustWait(ctx, sess, "verifying applied folder filter summary", itemsPane,
		driver.Present(fmt.Sprintf(`Filter: "%s"`, folderBackendName)),
		driver.Present(folderBackendName),
		driver.Absent(folderFrontendName),
	); err != nil {
		return err
	}
	if err := snap(ctx, sess, "folder-02-devteam-filtered"); err != nil {
		return err
	}

	if err := sess.SendKeys(ctx, "Escape"); err != nil {
		return fmt.Errorf("clearing folder filter with Escape: %w", err)
	}
	if err := waitPaneRightMeta(ctx, sess, folderItemsPaneRe, folderTwoCountRe, driver.DefaultWaitTimeout); err != nil {
		return err
	}
	return waitNavCheck(ctx, sess, "verifying cleared DevTeam folder restores both child folders",
		readyFolderCheck(
			driver.Absent(fmt.Sprintf(`Filter: "%s"`, folderBackendName)),
			driver.Present(folderBackendName),
			driver.Present(folderFrontendName),
		),
	)
}

func openNestedFrontendFolder(ctx context.Context, sess DriverSession) error {
	itemsPane := driver.PaneRegionRegex(folderItemsPaneRe)
	if err := mustWait(ctx, sess, "waiting for Backend initially selected in DevTeam", itemsPane,
		driver.Selected(folderBackendName),
	); err != nil {
		return err
	}
	if err := sess.SendKeys(ctx, "j"); err != nil {
		return fmt.Errorf("moving folder selection to %s: %w", folderFrontendName, err)
	}
	if err := mustWait(ctx, sess, "waiting for Frontend selected in DevTeam", itemsPane,
		driver.Selected(folderFrontendName),
	); err != nil {
		return err
	}
	if err := sess.SendKeys(ctx, "Enter"); err != nil {
		return fmt.Errorf("opening nested %s folder: %w", folderFrontendName, err)
	}
	if _, err := sess.WaitCrumb(ctx, folderFrontendCrumbRe, driver.DefaultWaitTimeout); err != nil {
		return fmt.Errorf("waiting for DevTeam/Frontend breadcrumb: %w", err)
	}
	if err := waitPaneRightMeta(ctx, sess, folderItemsPaneRe, folderTwoCountRe, driver.DefaultWaitTimeout); err != nil {
		return err
	}
	if err := waitNavCheck(ctx, sess, "waiting for ready DevTeam/Frontend folder listing",
		readyFolderCheck(
			driver.Selected(folderChildJobName),
		),
	); err != nil {
		return err
	}
	return snap(ctx, sess, "folder-03-frontend-nested")
}

func openMobileAppFromFolder(ctx context.Context, sess DriverSession, wantBuildNum int) error {
	if err := sess.SendKeys(ctx, "Enter"); err != nil {
		return fmt.Errorf("opening %s job from DevTeam/Frontend folder: %w", folderChildJobName, err)
	}
	if _, err := sess.WaitCrumb(ctx, navJobCrumbRe, driver.DefaultWaitTimeout); err != nil {
		return fmt.Errorf("waiting for %s breadcrumb after opening from folder: %w", navJobPath, err)
	}
	if err := waitJobBuildSelected(ctx, sess, wantBuildNum); err != nil {
		return err
	}
	return snap(ctx, sess, "folder-04-child-job-opened")
}

func verifyFolderBackAndForward(ctx context.Context, sess DriverSession, wantBuildNum int) error {
	// Back to DevTeam/Frontend; selection should remain on mobile-app.
	if err := sess.SendKeys(ctx, "b"); err != nil {
		return fmt.Errorf("navigating back from %s to DevTeam/Frontend: %w", navJobPath, err)
	}
	if _, err := sess.WaitCrumb(ctx, folderFrontendCrumbRe, driver.DefaultWaitTimeout); err != nil {
		return fmt.Errorf("waiting for DevTeam/Frontend breadcrumb after back: %w", err)
	}
	if err := waitPaneRightMeta(ctx, sess, folderItemsPaneRe, folderTwoCountRe, driver.DefaultWaitTimeout); err != nil {
		return err
	}
	if err := waitNavCheck(ctx, sess, "verifying mobile-app remains selected after back",
		readyFolderCheck(
			driver.Selected(folderChildJobName),
		),
	); err != nil {
		return err
	}
	if err := snap(ctx, sess, "folder-05-back-to-frontend"); err != nil {
		return err
	}

	// Forward (`]`) reopens mobile-app.
	if err := sess.SendKeys(ctx, "]"); err != nil {
		return fmt.Errorf("navigating forward to %s with ]: %w", navJobPath, err)
	}
	if _, err := sess.WaitCrumb(ctx, navJobCrumbRe, driver.DefaultWaitTimeout); err != nil {
		return fmt.Errorf("waiting for %s breadcrumb after forward: %w", navJobPath, err)
	}
	if err := waitJobBuildSelected(ctx, sess, wantBuildNum); err != nil {
		return err
	}
	return snap(ctx, sess, "folder-06-forward-to-job")
}

// verifySingleItemFolderPluralization opens the 1-item Ops folder and asserts
// the exact singular "1 item" border readout. Tracked under ATM-70:
// src/ui/components/folder/folder.go currently renders "1 items".
func verifySingleItemFolderPluralization(ctx context.Context, sess DriverSession) error {
	if err := openFolderViaGlobalSearch(ctx, sess, folderOpsName, `(root)`, folderOpsCrumbRe); err != nil {
		return err
	}
	if err := waitPaneRightMeta(ctx, sess, folderItemsPaneRe, folderSingleCountRe, driver.DefaultWaitTimeout); err != nil {
		return err
	}
	if err := waitNavCheck(ctx, sess, "waiting for ready Ops folder listing",
		readyFolderCheck(driver.Present(folderOpsChildName)),
	); err != nil {
		return err
	}
	if err := snap(ctx, sess, "folder-07-ops-single-item"); err != nil {
		return err
	}
	_, err := sess.AssertNow(ctx, driver.CheckSpec{
		Region:  driver.ScreenRegion(),
		Clauses: []driver.Clause{driver.PresentRegex(folderExactSingleCountBorderRe)},
	})
	return atScenarioCheck(folderSingleItemCheckID, err)
}
