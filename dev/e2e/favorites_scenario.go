package main

import (
	"context"
	"errors"
	"fmt"
	"regexp"
	"strings"
	"time"

	"github.com/atm1020/jenktui/dev/driver"
	"github.com/atm1020/jenktui/src/ui/styles"
)

const (
	favoritesJobName    = "mobile-app"
	favoritesJobPath    = "DevTeam/Frontend/mobile-app"
	favoritesJobURLPath = "/job/DevTeam/job/Frontend/job/mobile-app/"
	favoritesServerID   = "local"
	favoritesJobKind    = "job"
	favoritesTitle      = "Favorites"
)

var (
	selectedBuildRowRe    = regexp.MustCompile(`│▸ .*#[0-9]+`)
	mobileAppCrumbRe      = regexp.MustCompile(`Frontend.*mobile-app`)
	favoritesBookmarkIcon = strings.TrimSpace(styles.BookmarkIcon)
)

type assertCapableSession interface {
	AssertNow(ctx context.Context, spec driver.CheckSpec) (driver.CheckResult, error)
	WaitAssert(ctx context.Context, spec driver.CheckSpec, timeout time.Duration) (driver.CheckResult, error)
	WaitRegionGone(ctx context.Context, region driver.RegionSpec, timeout time.Duration) error
}

// runFavoritesLifecycle exercises the Favorites entry point (`f`) end to end
// against the disposable smoke Jenkins instance.
func runFavoritesLifecycle(ctx context.Context, sc *ScenarioContext) error {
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
	if _, err := sess.Snap(ctx, "favorites-empty-home"); err != nil {
		return fmt.Errorf("capturing favorites-empty-home snap: %w", err)
	}

	if err := openMobileAppViaGlobalSearch(ctx, sess); err != nil {
		return err
	}
	if _, err := sess.Snap(ctx, "favorites-before-add"); err != nil {
		return fmt.Errorf("capturing favorites-before-add snap: %w", err)
	}

	// Add the job to favorites and verify the footer toast and header bookmark.
	if err := sess.SendKeys(ctx, "F"); err != nil {
		return fmt.Errorf("pressing F to add favorite: %w", err)
	}
	if err := waitAssert(ctx, sess, driver.CheckSpec{
		Region:  driver.FooterRegion(),
		Clauses: []driver.Clause{driver.Present("Added to favorites")},
	}, driver.DefaultWaitTimeout); err != nil {
		return fmt.Errorf("waiting for added-to-favorites toast: %w", err)
	}
	if err := waitAssert(ctx, sess, driver.CheckSpec{
		Region:  driver.ScreenRegion(),
		Clauses: []driver.Clause{driver.Present(favoritesBookmarkIcon)},
	}, driver.DefaultWaitTimeout); err != nil {
		return fmt.Errorf("waiting for bookmark icon on %s job header: %w", favoritesJobPath, err)
	}
	if _, err := sess.Snap(ctx, "favorites-after-add"); err != nil {
		return fmt.Errorf("capturing favorites-after-add snap: %w", err)
	}

	if err := verifyFavoritesOpenAndSelect(ctx, sess); err != nil {
		return err
	}
	if err := verifyFavoritesRejectsUnderlyingJob(ctx, sess); err != nil {
		return err
	}

	// Verify exact server_id, url, and kind in read-only runs.db.
	expectedURL := strings.TrimRight(sc.Env.JenkinsURL, "/") + favoritesJobURLPath
	if err := verifyFavoriteDBRow(ctx, sess, favoritesServerID, expectedURL, favoritesJobKind); err != nil {
		return err
	}

	// Restart with the same isolated state and prove the favorite persists.
	pidBefore, err := sess.PanePID(ctx)
	if err != nil {
		return fmt.Errorf("reading process PID before restart: %w", err)
	}
	restarted, err := sc.Restart(ctx)
	if err != nil {
		return err
	}
	if restarted.State != "home" {
		return fmt.Errorf("expected post-restart state %q, got %q", "home", restarted.State)
	}
	pidAfter, err := sess.PanePID(ctx)
	if err != nil {
		return fmt.Errorf("reading process PID after restart: %w", err)
	}
	if pidAfter == pidBefore {
		return fmt.Errorf("restart did not launch a fresh process (PID remained %d)", pidAfter)
	}
	if err := assertHomeScreen(ctx, sc); err != nil {
		return fmt.Errorf("after restart: %w", err)
	}

	if err := verifyFavoritePersistsAndRemove(ctx, sess); err != nil {
		return err
	}

	return nil
}

func verifyFavoritePersistsAndRemove(ctx context.Context, sess DriverSession) error {
	favDialog := driver.DialogRegion(favoritesTitle)
	if err := sess.SendKeys(ctx, "f"); err != nil {
		return fmt.Errorf("reopening Favorites after restart: %w", err)
	}
	if err := waitDialogRightMeta(ctx, sess, favoritesTitle, "1 item", driver.DefaultWaitTimeout); err != nil {
		return fmt.Errorf("verifying Favorites item count after restart: %w", err)
	}
	if err := waitAssert(ctx, sess, driver.CheckSpec{
		Region: favDialog,
		Clauses: []driver.Clause{
			driver.Present("Search Favorites..."),
			driver.Present(favoritesJobName),
			driver.NoSelection(),
		},
	}, driver.DefaultWaitTimeout); err != nil {
		return fmt.Errorf("verifying favorite persisted after restart: %w", err)
	}
	if _, err := sess.Snap(ctx, "favorites-persisted-after-restart"); err != nil {
		return fmt.Errorf("capturing favorites-persisted-after-restart snap: %w", err)
	}

	// Select the favorite row and delete it with `d`.
	if err := sess.SendKeys(ctx, "Enter"); err != nil {
		return fmt.Errorf("focusing persisted favorite row: %w", err)
	}
	if err := waitAssert(ctx, sess, driver.CheckSpec{
		Region: favDialog,
		Clauses: []driver.Clause{
			driver.Selected(favoritesJobName),
			driver.Present("d remove favorite"),
		},
	}, driver.DefaultWaitTimeout); err != nil {
		return fmt.Errorf("waiting for persisted favorite row selection: %w", err)
	}
	if err := sess.SendKeys(ctx, "d"); err != nil {
		return fmt.Errorf("pressing d to remove favorite: %w", err)
	}
	if err := waitAssert(ctx, sess, driver.CheckSpec{
		Region:  driver.FooterRegion(),
		Clauses: []driver.Clause{driver.Present("Removed from favorites")},
	}, driver.DefaultWaitTimeout); err != nil {
		return fmt.Errorf("waiting for removed-from-favorites toast: %w", err)
	}
	if err := waitAssert(ctx, sess, driver.CheckSpec{
		Region: favDialog,
		Clauses: []driver.Clause{
			driver.Present("No saved favorites"),
			driver.Absent(favoritesJobName),
		},
	}, driver.DefaultWaitTimeout); err != nil {
		return fmt.Errorf("verifying empty Favorites list after removal: %w", err)
	}
	if _, err := sess.Snap(ctx, "favorites-after-remove"); err != nil {
		return fmt.Errorf("capturing favorites-after-remove snap: %w", err)
	}

	if err := assertTableRowCount(ctx, sess, "favorites", 0); err != nil {
		return fmt.Errorf("verifying empty favorites table after removal: %w", err)
	}

	// Close and reopen Favorites to prove deletion persisted.
	if err := sess.SendKeys(ctx, "C-c"); err != nil {
		return fmt.Errorf("closing Favorites picker after removal: %w", err)
	}
	if err := waitRegionGone(ctx, sess, favDialog, driver.DefaultWaitTimeout); err != nil {
		return fmt.Errorf("waiting for Favorites picker to close: %w", err)
	}
	if err := sess.SendKeys(ctx, "f"); err != nil {
		return fmt.Errorf("reopening Favorites picker to confirm deletion: %w", err)
	}
	if err := waitAssert(ctx, sess, driver.CheckSpec{
		Region: favDialog,
		Clauses: []driver.Clause{
			driver.Present("Search Favorites..."),
			driver.Present("No saved favorites"),
			driver.Absent(favoritesJobName),
		},
	}, driver.DefaultWaitTimeout); err != nil {
		return fmt.Errorf("verifying Favorites remains empty after reopen: %w", err)
	}
	if _, err := sess.Snap(ctx, "favorites-reopened-empty"); err != nil {
		return fmt.Errorf("capturing favorites-reopened-empty snap: %w", err)
	}
	if err := sess.SendKeys(ctx, "C-c"); err != nil {
		return fmt.Errorf("closing empty Favorites picker: %w", err)
	}
	if err := waitRegionGone(ctx, sess, favDialog, driver.DefaultWaitTimeout); err != nil {
		return fmt.Errorf("waiting for empty Favorites picker to close: %w", err)
	}
	return nil
}

func verifyFavoriteDBRow(ctx context.Context, sess DriverSession, wantServerID, wantURL, wantKind string) error {
	out, err := sess.QueryDB(ctx, "SELECT server_id, url, kind FROM favorites")
	if err != nil {
		return fmt.Errorf("querying favorites row in read-only runs.db: %w", err)
	}
	rows, err := parseTableRows(out)
	if err != nil {
		return fmt.Errorf("parsing favorites query output (%q): %w", strings.TrimSpace(out), err)
	}
	if len(rows) != 1 {
		return fmt.Errorf("expected 1 row in favorites table, got %d (%q)", len(rows), strings.TrimSpace(out))
	}
	fields := rows[0]
	if len(fields) != 3 {
		return fmt.Errorf("expected 3 columns (server_id, url, kind) in favorites row, got %d: %v", len(fields), fields)
	}
	gotServerID, gotURL, gotKind := fields[0], fields[1], fields[2]
	if gotServerID != wantServerID || gotURL != wantURL || gotKind != wantKind {
		return fmt.Errorf("favorites row mismatch: got (server_id=%q url=%q kind=%q), want (server_id=%q url=%q kind=%q)",
			gotServerID, gotURL, gotKind, wantServerID, wantURL, wantKind)
	}
	return nil
}

func parseTableRows(out string) ([][]string, error) {
	lines := strings.Split(strings.TrimSpace(out), "\n")
	if len(lines) < 2 {
		return nil, fmt.Errorf("expected header and separator lines, got %d line(s)", len(lines))
	}
	var rows [][]string
	for _, line := range lines[2:] {
		trimmed := strings.TrimSpace(line)
		if trimmed == "" {
			continue
		}
		rows = append(rows, strings.Fields(trimmed))
	}
	return rows, nil
}

// verifyFavoritesOpenAndSelect opens Favorites with `f`, verifies the dialog title,
// item count, focused input, and no selected result, then presses Enter and verifies
// the correct row is highlighted and help updates without opening the job.
func verifyFavoritesOpenAndSelect(ctx context.Context, sess DriverSession) error {
	favDialog := driver.DialogRegion(favoritesTitle)
	if err := sess.SendKeys(ctx, "f"); err != nil {
		return fmt.Errorf("opening Favorites picker: %w", err)
	}
	if err := waitDialogRightMeta(ctx, sess, favoritesTitle, "1 item", driver.DefaultWaitTimeout); err != nil {
		return fmt.Errorf("verifying Favorites item count on open: %w", err)
	}
	if err := waitAssert(ctx, sess, driver.CheckSpec{
		Region: favDialog,
		Clauses: []driver.Clause{
			driver.Present("Search Favorites..."),
			driver.Present("S switch scope"),
			driver.Present("enter focus results"),
			driver.NoSelection(),
		},
	}, driver.DefaultWaitTimeout); err != nil {
		return fmt.Errorf("verifying Favorites initial open state: %w", err)
	}

	if _, err := sess.Snap(ctx, "favorites-open-input-focused"); err != nil {
		return fmt.Errorf("capturing favorites-open-input-focused snap: %w", err)
	}

	// Enter focuses and highlights the first row without navigating away.
	if err := sess.SendKeys(ctx, "Enter"); err != nil {
		return fmt.Errorf("pressing Enter to focus Favorites results: %w", err)
	}
	if err := waitAssert(ctx, sess, driver.CheckSpec{
		Region: favDialog,
		Clauses: []driver.Clause{
			driver.Selected(favoritesJobName),
			driver.Present("enter navigate"),
			driver.Present("d remove favorite"),
			driver.Present("r go to run history"),
		},
	}, driver.DefaultWaitTimeout); err != nil {
		return fmt.Errorf("verifying Favorites selection and updated help after Enter: %w", err)
	}
	if _, err := sess.Snap(ctx, "favorites-row-selected"); err != nil {
		return fmt.Errorf("capturing favorites-row-selected snap: %w", err)
	}
	return nil
}

// verifyFavoritesRejectsUnderlyingJob proves that checking inside the Favorites
// overlay does not match `mobile-app` from the job page rendered behind it.
func verifyFavoritesRejectsUnderlyingJob(ctx context.Context, sess DriverSession) error {
	favDialog := driver.DialogRegion(favoritesTitle)
	if err := sess.SendKeys(ctx, "Tab"); err != nil {
		return fmt.Errorf("returning focus to Favorites input: %w", err)
	}
	if err := waitAssert(ctx, sess, driver.CheckSpec{
		Region: favDialog,
		Clauses: []driver.Clause{
			driver.Present("enter focus results"),
			driver.NoSelection(),
		},
	}, driver.DefaultWaitTimeout); err != nil {
		return fmt.Errorf("waiting for Favorites input focus after Tab: %w", err)
	}
	if err := sess.Type(ctx, "zzz-no-such-favorite"); err != nil {
		return fmt.Errorf("typing non-matching filter in Favorites: %w", err)
	}
	if err := waitAssert(ctx, sess, driver.CheckSpec{
		Region: favDialog,
		Clauses: []driver.Clause{
			driver.Present("No matching favorites"),
			driver.Absent(favoritesJobName),
		},
	}, driver.DefaultWaitTimeout); err != nil {
		return fmt.Errorf("verifying Favorites overlay excludes underlying %s job: %w", favoritesJobName, err)
	}
	// Prove DialogRegion scoping is active: the underlying screen still contains
	// mobile-app, while Present(mobile-app) scoped to the dialog must fail.
	if err := waitAssert(ctx, sess, driver.CheckSpec{
		Region:  driver.ScreenRegion(),
		Clauses: []driver.Clause{driver.Present(favoritesJobName)},
	}, driver.DefaultWaitTimeout); err != nil {
		return fmt.Errorf("verifying underlying screen still renders %s behind Favorites overlay: %w", favoritesJobName, err)
	}
	var assertErr *driver.AssertError
	if err := assertNow(ctx, sess, driver.CheckSpec{
		Region:  favDialog,
		Clauses: []driver.Clause{driver.Present(favoritesJobName)},
	}); err == nil {
		return fmt.Errorf("expected DialogRegion(%q) Present(%q) to fail while filter hides it behind overlay", favoritesTitle, favoritesJobName)
	} else if !errors.As(err, &assertErr) {
		return fmt.Errorf("checking DialogRegion(%q) scoping against underlying %s: %w", favoritesTitle, favoritesJobName, err)
	}
	// Restore the unfiltered Favorites view.
	if err := sess.SendKeys(ctx, "C-r"); err != nil {
		return fmt.Errorf("clearing Favorites filter: %w", err)
	}
	if err := waitDialogRightMeta(ctx, sess, favoritesTitle, "1 item", driver.DefaultWaitTimeout); err != nil {
		return fmt.Errorf("waiting for Favorites item count after clearing filter: %w", err)
	}
	if err := waitAssert(ctx, sess, driver.CheckSpec{
		Region: favDialog,
		Clauses: []driver.Clause{
			driver.Present(favoritesJobName),
		},
	}, driver.DefaultWaitTimeout); err != nil {
		return fmt.Errorf("waiting for Favorites list to restore after clearing filter: %w", err)
	}
	return nil
}

func openMobileAppViaGlobalSearch(ctx context.Context, sess DriverSession) error {
	searchDialog := driver.DialogRegion("Global Search")
	if err := sess.SendKeys(ctx, "C-p"); err != nil {
		return fmt.Errorf("opening Global Search: %w", err)
	}
	if err := waitAssert(ctx, sess, driver.CheckSpec{
		Region:  searchDialog,
		Clauses: []driver.Clause{driver.Present("Global Search")},
	}, driver.DefaultWaitTimeout); err != nil {
		return fmt.Errorf("waiting for Global Search dialog: %w", err)
	}
	if err := sess.SendKeys(ctx, "C-r"); err != nil {
		return fmt.Errorf("clearing Global Search input: %w", err)
	}
	if err := waitAssert(ctx, sess, driver.CheckSpec{
		Region:  searchDialog,
		Clauses: []driver.Clause{driver.Present("Global Search")},
	}, driver.DefaultWaitTimeout); err != nil {
		return fmt.Errorf("waiting for Global Search dialog after clear: %w", err)
	}
	if err := sess.Type(ctx, favoritesJobName); err != nil {
		return fmt.Errorf("typing %q in Global Search: %w", favoritesJobName, err)
	}
	if err := waitAssert(ctx, sess, driver.CheckSpec{
		Region:  searchDialog,
		Clauses: []driver.Clause{driver.Present(favoritesJobName)},
	}, driver.DefaultWaitTimeout); err != nil {
		return fmt.Errorf("waiting for %s result in Global Search: %w", favoritesJobPath, err)
	}
	if err := sess.SendKeys(ctx, "Enter"); err != nil {
		return fmt.Errorf("focusing Global Search results: %w", err)
	}
	if err := waitAssert(ctx, sess, driver.CheckSpec{
		Region:  searchDialog,
		Clauses: []driver.Clause{driver.Selected(favoritesJobName)},
	}, driver.DefaultWaitTimeout); err != nil {
		return fmt.Errorf("waiting for %s row selection in Global Search: %w", favoritesJobPath, err)
	}
	if err := sess.SendKeys(ctx, "Enter"); err != nil {
		return fmt.Errorf("opening %s from Global Search: %w", favoritesJobPath, err)
	}
	if _, err := sess.WaitCrumb(ctx, mobileAppCrumbRe, driver.DefaultWaitTimeout); err != nil {
		return fmt.Errorf("waiting for %s breadcrumb: %w", favoritesJobPath, err)
	}
	if _, err := sess.Wait(ctx, selectedBuildRowRe, driver.DefaultWaitTimeout); err != nil {
		return fmt.Errorf("waiting for selected build row on %s job page: %w", favoritesJobPath, err)
	}
	return nil
}

func assertNow(ctx context.Context, sess DriverSession, spec driver.CheckSpec) error {
	if ac, ok := sess.(assertCapableSession); ok {
		_, err := ac.AssertNow(ctx, spec)
		return err
	}
	ansi, err := sess.ScreenANSI(ctx)
	if err != nil {
		return err
	}
	frame := driver.ParseFrame(ansi)
	res := driver.Evaluate(frame, spec)
	if res.OK {
		return nil
	}
	var rect *driver.Rect
	if res.HasRegion {
		r := res.Region.Outer
		rect = &r
	}
	return &driver.AssertError{
		Err:           res.RegionErr,
		Spec:          spec,
		ResolvedRect:  rect,
		Mode:          "now",
		FramesChecked: 1,
		Failures:      res.Failures,
		LastFrame:     frame,
	}
}

func waitAssert(ctx context.Context, sess DriverSession, spec driver.CheckSpec, timeout time.Duration) error {
	if ac, ok := sess.(assertCapableSession); ok {
		_, err := ac.WaitAssert(ctx, spec, timeout)
		return err
	}
	if timeout <= 0 {
		timeout = driver.DefaultWaitTimeout
	}
	deadline := time.Now().Add(timeout)
	ticker := time.NewTicker(50 * time.Millisecond)
	defer ticker.Stop()

	start := time.Now()
	frames := 0
	for {
		if err := ctx.Err(); err != nil {
			return err
		}
		ansi, err := sess.ScreenANSI(ctx)
		if err != nil {
			return err
		}
		frames++
		frame := driver.ParseFrame(ansi)
		res := driver.Evaluate(frame, spec)
		if res.OK {
			return nil
		}
		if time.Now().After(deadline) {
			var rect *driver.Rect
			if res.HasRegion {
				r := res.Region.Outer
				rect = &r
			}
			return &driver.AssertError{
				Err:           res.RegionErr,
				Spec:          spec,
				ResolvedRect:  rect,
				Mode:          "wait",
				Timeout:       timeout,
				Elapsed:       time.Since(start),
				FramesChecked: frames,
				Failures:      res.Failures,
				LastFrame:     frame,
			}
		}
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-ticker.C:
		}
	}
}

func waitRegionGone(ctx context.Context, sess DriverSession, region driver.RegionSpec, timeout time.Duration) error {
	if ac, ok := sess.(assertCapableSession); ok {
		return ac.WaitRegionGone(ctx, region, timeout)
	}
	return waitAssert(ctx, sess, driver.CheckSpec{
		Region:     region,
		RegionGone: true,
	}, timeout)
}

func waitDialogRightMeta(ctx context.Context, sess DriverSession, title, wantRight string, timeout time.Duration) error {
	if timeout <= 0 {
		timeout = driver.DefaultWaitTimeout
	}
	deadline := time.Now().Add(timeout)
	ticker := time.NewTicker(50 * time.Millisecond)
	defer ticker.Stop()

	spec := driver.DialogRegion(title)
	var lastErr error
	for {
		if err := ctx.Err(); err != nil {
			return err
		}
		ansi, err := sess.ScreenANSI(ctx)
		if err != nil {
			return err
		}
		region, locErr := driver.LocateRegion(driver.ParseFrame(ansi), spec)
		if locErr != nil {
			lastErr = locErr
		} else if region.Right == wantRight {
			return nil
		} else {
			lastErr = fmt.Errorf("dialog(%q) top-border right metadata = %q, want %q", title, region.Right, wantRight)
		}
		if time.Now().After(deadline) {
			return fmt.Errorf("timed out after %s waiting for dialog(%q) metadata %q: %w", timeout, title, wantRight, lastErr)
		}
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-ticker.C:
		}
	}
}
