package main

import (
	"context"
	"fmt"
	"regexp"
	"time"

	"github.com/atm1020/jenktui/dev/driver"
)

const (
	favoritesJobName      = "mobile-app"
	favoritesJobPath      = "DevTeam/Frontend/mobile-app"
	favoritesJobURLPath   = "/job/DevTeam/job/Frontend/job/mobile-app/"
	favoritesServerID     = "local"
	favoritesJobKind      = "job"
	favoritesBookmarkIcon = ""
)

var (
	selectedBuildRowRe = regexp.MustCompile(`│▸ .*#[0-9]+`)
	mobileAppCrumbRe   = regexp.MustCompile(`Frontend.*mobile-app`)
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
