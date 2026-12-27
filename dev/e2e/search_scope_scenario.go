package main

import (
	"context"
	"fmt"
	"regexp"

	"github.com/atm1020/jenktui/dev/driver"
)

const (
	scenarioSearchShortcutsPaletteScope = "search-shortcuts-palette-scope"
	paletteDialogTitle                  = "Command Palette"
	searchScopeEmptyQuery               = "zzz-no-such-item-atm58"
	searchScopeFolderQuery              = "Backend"
	searchScopeFolderParent             = "DevTeam"
	searchFolderLabelCheckID            = "search-folder-type-label"
)

var (
	searchScopeFolderLeafRe   = regexp.MustCompile(`\s` + regexp.QuoteMeta(searchScopeFolderQuery) + `(?:\s|$)`)
	searchScopeFolderParentRe = regexp.MustCompile(`^\s*` + regexp.QuoteMeta(searchScopeFolderParent) + `\s*$`)
	searchScopeHomeCrumbRe    = regexp.MustCompile(`(?i)Local.*home`)
	// Tracked under ATM-71: itemTypeLabel in
	// src/ui/components/dialogs/globalsearch/row.go falls through to "Item"
	// when Jenkins' search suggestion API omits class/group metadata for a
	// folder hit. Assert exact "Folder" as an expected failure.
	searchResultFolderLabelRe = regexp.MustCompile(`\bFolder\s*$`)
)

// runSearchShortcutsPaletteScope exercises direct shortcuts, command palette
// entry points for Global Search and Favorites, scope switching with preserved
// queries, query clearing with Ctrl+R, empty results, focus changes, and row
// selection without accidental navigation.
func runSearchShortcutsPaletteScope(ctx context.Context, sc *ScenarioContext) error {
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

	// 1. Open Global Search via Command Palette (P -> Search Jenkins).
	if err := openSearchViaPalette(ctx, sess); err != nil {
		return err
	}
	// Verify empty results, query clearing, focus toggle, and selection without navigation.
	if err := verifySearchEmptyClearFocusAndSelect(ctx, sess); err != nil {
		return err
	}
	// 2. Scope switch from Global Search to Favorites preserving the query (S).
	if err := verifyScopeSwitchSearchToFavorites(ctx, sess); err != nil {
		return err
	}
	// 3. Scope switch from Favorites back to Global Search preserving and submitting the query (S).
	if err := verifyScopeSwitchFavoritesToSearch(ctx, sess); err != nil {
		return err
	}
	// 4. Open Favorites directly via Command Palette (P -> Favorites).
	if err := openFavoritesViaPalette(ctx, sess); err != nil {
		return err
	}
	// 5. Assert exact "Folder" type label for a folder search hit (expected failure: ATM-71).
	return verifyFolderSearchTypeLabel(ctx, sess)
}

func openSearchViaPalette(ctx context.Context, sess DriverSession) error {
	paletteDialog := driver.DialogRegion(paletteDialogTitle)
	searchDialog := driver.DialogRegion(navSearchTitle)

	if err := sess.SendKeys(ctx, "P"); err != nil {
		return fmt.Errorf("opening Command Palette for Search Jenkins: %w", err)
	}
	if err := mustWait(ctx, sess, "waiting for Command Palette dialog", paletteDialog,
		driver.Present("Search Jenkins"),
		driver.Present("Favorites"),
	); err != nil {
		return err
	}
	if err := sess.Type(ctx, "Search Jenkins"); err != nil {
		return fmt.Errorf("filtering Command Palette for Search Jenkins: %w", err)
	}
	if err := mustWait(ctx, sess, "waiting for Search Jenkins selected in Command Palette", paletteDialog,
		driver.Selected("Search Jenkins"),
	); err != nil {
		return err
	}
	if err := snap(ctx, sess, "search-01-palette-search"); err != nil {
		return err
	}
	if err := sess.SendKeys(ctx, "Enter"); err != nil {
		return fmt.Errorf("dispatching Search Jenkins from Command Palette: %w", err)
	}
	if err := sess.WaitRegionGone(ctx, paletteDialog, driver.DefaultWaitTimeout); err != nil {
		return fmt.Errorf("waiting for Command Palette to close: %w", err)
	}
	if err := mustWait(ctx, sess, "waiting for Global Search opened from palette", searchDialog,
		driver.Present("Global Search..."),
		driver.NoSelection(),
	); err != nil {
		return err
	}
	return snap(ctx, sess, "search-02-opened-from-palette")
}

func verifySearchEmptyClearFocusAndSelect(ctx context.Context, sess DriverSession) error {
	searchDialog := driver.DialogRegion(navSearchTitle)

	// Unmatched query yields empty results without accidental navigation.
	if err := sess.Type(ctx, searchScopeEmptyQuery); err != nil {
		return fmt.Errorf("typing unmatched query in Global Search: %w", err)
	}
	if err := sess.SendKeys(ctx, "Enter"); err != nil {
		return fmt.Errorf("submitting unmatched query in Global Search: %w", err)
	}
	if err := mustWait(ctx, sess, "waiting for empty results in Global Search", searchDialog,
		driver.Present(searchScopeEmptyQuery),
		driver.Present("No Jenkins results found"),
		driver.NoSelection(),
	); err != nil {
		return err
	}
	if err := snap(ctx, sess, "search-03-empty-results"); err != nil {
		return err
	}

	// Ctrl+R clears the query while keeping the dialog open and input focused.
	if err := sess.SendKeys(ctx, "C-r"); err != nil {
		return fmt.Errorf("clearing Global Search query with Ctrl+R: %w", err)
	}
	if err := mustWait(ctx, sess, "verifying query cleared by Ctrl+R", searchDialog,
		driver.Absent(searchScopeEmptyQuery),
		driver.Present("Global Search..."),
		driver.NoSelection(),
	); err != nil {
		return err
	}

	// Query a folder; Enter focuses and selects the result without opening it.
	if err := sess.Type(ctx, searchScopeFolderQuery); err != nil {
		return fmt.Errorf("typing folder query %q in Global Search: %w", searchScopeFolderQuery, err)
	}
	if err := sess.SendKeys(ctx, "Enter"); err != nil {
		return fmt.Errorf("submitting folder query %q: %w", searchScopeFolderQuery, err)
	}
	if err := waitDialogRightMeta(ctx, sess, navSearchTitle, "1 item", driver.DefaultWaitTimeout); err != nil {
		return fmt.Errorf("waiting for 1 item folder result for %q: %w", searchScopeFolderQuery, err)
	}
	if err := mustWait(ctx, sess, "verifying folder result selected in Global Search", searchDialog,
		driver.SelectedRegex(searchScopeFolderLeafRe),
		driver.PresentRegex(searchScopeFolderParentRe),
	); err != nil {
		return err
	}
	if err := snap(ctx, sess, "search-04-folder-selected"); err != nil {
		return err
	}

	// Verify we stayed on home (selection did not accidentally navigate).
	if _, err := sess.WaitCrumb(ctx, searchScopeHomeCrumbRe, driver.DefaultWaitTimeout); err != nil {
		return fmt.Errorf("expected to stay on home after focusing search result: %w", err)
	}

	// Tab returns focus to the input (clearing row selection) while preserving the query.
	if err := sess.SendKeys(ctx, "Tab"); err != nil {
		return fmt.Errorf("returning focus to Global Search input via Tab: %w", err)
	}
	return mustWait(ctx, sess, "verifying input refocused with preserved query after Tab", searchDialog,
		driver.Present(searchScopeFolderQuery),
		driver.NoSelection(),
	)
}

func verifyScopeSwitchSearchToFavorites(ctx context.Context, sess DriverSession) error {
	searchDialog := driver.DialogRegion(navSearchTitle)
	favDialog := driver.DialogRegion(favoritesTitle)

	// Press S while the input has "Backend"; switch to Favorites preserving the query.
	if err := sess.SendKeys(ctx, "S"); err != nil {
		return fmt.Errorf("switching from Global Search to Favorites via S: %w", err)
	}
	if err := sess.WaitRegionGone(ctx, searchDialog, driver.DefaultWaitTimeout); err != nil {
		return fmt.Errorf("waiting for Global Search title to switch to Favorites: %w", err)
	}
	if err := mustWait(ctx, sess, "verifying Favorites scope preserved query and empty state", favDialog,
		driver.Present(searchScopeFolderQuery),
		driver.Present("No saved favorites"),
		driver.NoSelection(),
	); err != nil {
		return err
	}
	if err := snap(ctx, sess, "search-05-switched-to-favorites"); err != nil {
		return err
	}
	// Close and verify clean dismissal.
	if err := sess.SendKeys(ctx, "C-c"); err != nil {
		return fmt.Errorf("closing Favorites picker after scope switch: %w", err)
	}
	return sess.WaitRegionGone(ctx, favDialog, driver.DefaultWaitTimeout)
}

func verifyScopeSwitchFavoritesToSearch(ctx context.Context, sess DriverSession) error {
	favDialog := driver.DialogRegion(favoritesTitle)
	searchDialog := driver.DialogRegion(navSearchTitle)

	// Direct shortcut `f` opens Favorites directly.
	if err := sess.SendKeys(ctx, "f"); err != nil {
		return fmt.Errorf("opening Favorites via direct key f: %w", err)
	}
	if err := mustWait(ctx, sess, "waiting for empty Favorites picker", favDialog,
		driver.Present("Search Favorites..."),
		driver.Present("No saved favorites"),
		driver.NoSelection(),
	); err != nil {
		return err
	}
	if err := sess.Type(ctx, searchScopeFolderQuery); err != nil {
		return fmt.Errorf("typing %q in Favorites picker: %w", searchScopeFolderQuery, err)
	}
	if err := mustWait(ctx, sess, "verifying query typed in Favorites before scope switch", favDialog,
		driver.Present(searchScopeFolderQuery),
		driver.NoSelection(),
	); err != nil {
		return err
	}
	// Press S to switch to Global Search; nonempty query must be preserved and submitted.
	if err := sess.SendKeys(ctx, "S"); err != nil {
		return fmt.Errorf("switching from Favorites to Global Search via S: %w", err)
	}
	if err := sess.WaitRegionGone(ctx, favDialog, driver.DefaultWaitTimeout); err != nil {
		return fmt.Errorf("waiting for Favorites title to switch to Global Search: %w", err)
	}
	if err := waitDialogRightMeta(ctx, sess, navSearchTitle, "1 item", driver.DefaultWaitTimeout); err != nil {
		return fmt.Errorf("waiting for preserved %q query to submit in Global Search: %w", searchScopeFolderQuery, err)
	}
	if err := mustWait(ctx, sess, "verifying preserved folder query result in Global Search", searchDialog,
		driver.Present(searchScopeFolderQuery),
		driver.PresentRegex(searchScopeFolderLeafRe),
		driver.PresentRegex(searchScopeFolderParentRe),
	); err != nil {
		return err
	}
	if err := snap(ctx, sess, "search-06-switched-to-jenkins"); err != nil {
		return err
	}
	// Dismiss without navigating.
	if err := sess.SendKeys(ctx, "C-c"); err != nil {
		return fmt.Errorf("closing Global Search after scope switch: %w", err)
	}
	if err := sess.WaitRegionGone(ctx, searchDialog, driver.DefaultWaitTimeout); err != nil {
		return fmt.Errorf("waiting for Global Search to close: %w", err)
	}
	_, err := sess.WaitCrumb(ctx, searchScopeHomeCrumbRe, driver.DefaultWaitTimeout)
	return err
}

func openFavoritesViaPalette(ctx context.Context, sess DriverSession) error {
	paletteDialog := driver.DialogRegion(paletteDialogTitle)
	favDialog := driver.DialogRegion(favoritesTitle)

	if err := sess.SendKeys(ctx, "P"); err != nil {
		return fmt.Errorf("opening Command Palette for Favorites: %w", err)
	}
	if err := mustWait(ctx, sess, "waiting for Command Palette dialog", paletteDialog,
		driver.Present("Favorites"),
	); err != nil {
		return err
	}
	if err := sess.Type(ctx, "Favorites"); err != nil {
		return fmt.Errorf("filtering Command Palette for Favorites: %w", err)
	}
	if err := mustWait(ctx, sess, "waiting for Favorites selected in Command Palette", paletteDialog,
		driver.Selected("Favorites"),
	); err != nil {
		return err
	}
	if err := snap(ctx, sess, "search-07-palette-favorites"); err != nil {
		return err
	}
	if err := sess.SendKeys(ctx, "Enter"); err != nil {
		return fmt.Errorf("dispatching Favorites from Command Palette: %w", err)
	}
	if err := sess.WaitRegionGone(ctx, paletteDialog, driver.DefaultWaitTimeout); err != nil {
		return fmt.Errorf("waiting for Command Palette to close: %w", err)
	}
	if err := mustWait(ctx, sess, "waiting for Favorites opened from palette", favDialog,
		driver.Present("Search Favorites..."),
		driver.Present("No saved favorites"),
		driver.NoSelection(),
	); err != nil {
		return err
	}
	if err := snap(ctx, sess, "search-08-favorites-from-palette"); err != nil {
		return err
	}
	if err := sess.SendKeys(ctx, "C-c"); err != nil {
		return fmt.Errorf("closing Favorites opened from palette: %w", err)
	}
	return sess.WaitRegionGone(ctx, favDialog, driver.DefaultWaitTimeout)
}

// verifyFolderSearchTypeLabel asserts that a folder hit in Global Search renders
// the exact "Folder" type label. Tracked under ATM-71.
func verifyFolderSearchTypeLabel(ctx context.Context, sess DriverSession) error {
	searchDialog := driver.DialogRegion(navSearchTitle)
	if err := sess.SendKeys(ctx, "C-p"); err != nil {
		return fmt.Errorf("opening Global Search for folder type label check: %w", err)
	}
	if err := mustWait(ctx, sess, "waiting for Global Search dialog", searchDialog,
		driver.Present("Global Search..."),
	); err != nil {
		return err
	}
	if err := sess.SendKeys(ctx, "C-r"); err != nil {
		return fmt.Errorf("clearing Global Search input: %w", err)
	}
	if err := sess.Type(ctx, searchScopeFolderQuery); err != nil {
		return fmt.Errorf("typing folder query %q: %w", searchScopeFolderQuery, err)
	}
	if err := sess.SendKeys(ctx, "Enter"); err != nil {
		return fmt.Errorf("submitting folder query %q: %w", searchScopeFolderQuery, err)
	}
	if err := waitDialogRightMeta(ctx, sess, navSearchTitle, "1 item", driver.DefaultWaitTimeout); err != nil {
		return fmt.Errorf("waiting for 1 item folder result for %q: %w", searchScopeFolderQuery, err)
	}
	if err := mustWait(ctx, sess, "waiting for folder result selected before label check", searchDialog,
		driver.SelectedRegex(searchScopeFolderLeafRe),
		driver.PresentRegex(searchScopeFolderParentRe),
	); err != nil {
		return err
	}
	_, err := sess.AssertNow(ctx, driver.CheckSpec{
		Region:  searchDialog,
		Clauses: []driver.Clause{driver.PresentRegex(searchResultFolderLabelRe)},
	})
	return atScenarioCheck(searchFolderLabelCheckID, err)
}
