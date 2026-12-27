package main

import (
	"context"
	"fmt"

	"github.com/atm1020/jenktui/dev/driver"
)

const scenarioThemeSelectorControls = "theme-selector-controls"

func registerThemeScenarios(reg *Registry) error {
	return reg.Register(Scenario{
		ID: scenarioThemeSelectorControls,
		Routes: []string{
			"home-theme-help/theme-key",
			"home-theme-help/theme-palette",
			"home-theme-help/theme-restart",
			"command-palette/open-key",
		},
		Suite:       "full",
		SeedProfile: SeedProfileSmoke,
		Description: "Theme selector opened by shortcut and palette: selected style, transparent surface, preview/cancel revert, inline filter, commit and restart persistence",
		Run:         runThemeSelectorControls,
	})
}

func runThemeSelectorControls(ctx context.Context, sc *ScenarioContext) error {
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

	sess := sc.Session()
	homeBeforeANSI, err := sess.ScreenANSI(ctx)
	if err != nil {
		return fmt.Errorf("capturing home ANSI before theme preview: %w", err)
	}

	if err := verifyThemeShortcutPreviewCancel(ctx, sess, homeBeforeANSI); err != nil {
		return err
	}
	if err := verifyThemePaletteFilterCommit(ctx, sess); err != nil {
		return err
	}
	if err := verifyThemePersistsAcrossRestart(ctx, sc); err != nil {
		return err
	}
	return nil
}

func verifyThemeShortcutPreviewCancel(ctx context.Context, sess DriverSession, homeBeforeANSI string) error {
	if err := sess.SendKeys(ctx, "C-t"); err != nil {
		return fmt.Errorf("opening theme selector via shortcut: %w", err)
	}
	if err := mustWait(ctx, sess, "theme selector open with default selected row",
		driver.DialogRegion("Select Theme"),
		driver.Selected("GitHub Dark"),
		driver.Present("● GitHub Dark"),
		driver.Present("current"),
		driver.HasStyle("GitHub Dark", driver.StyleMatcher{RequireBG: true}),
	); err != nil {
		return err
	}
	if err := waitDialogRightMeta(ctx, sess, "Select Theme", "11 themes", driver.DefaultWaitTimeout); err != nil {
		return err
	}
	if err := assertSurfaceBGLineCount(ctx, sess, 1, "Select Theme open via shortcut"); err != nil {
		return err
	}
	if err := snap(ctx, sess, "theme-open-shortcut"); err != nil {
		return err
	}

	dialogBeforeANSI, err := sess.ScreenANSI(ctx)
	if err != nil {
		return fmt.Errorf("capturing dialog ANSI before preview move: %w", err)
	}
	if err := sess.SendKeys(ctx, "j"); err != nil {
		return fmt.Errorf("moving theme preview selection down: %w", err)
	}
	if err := mustWait(ctx, sess, "theme preview moved to Gruvbox without saving",
		driver.DialogRegion("Select Theme"),
		driver.Selected("Gruvbox"),
		driver.Absent("● Gruvbox"),
	); err != nil {
		return err
	}
	dialogAfterANSI, err := sess.ScreenANSI(ctx)
	if err != nil {
		return fmt.Errorf("capturing dialog ANSI after preview move: %w", err)
	}
	if dialogAfterANSI == dialogBeforeANSI {
		return fmt.Errorf("moving selection to Gruvbox did not change rendered ANSI preview")
	}
	if err := snap(ctx, sess, "theme-preview"); err != nil {
		return err
	}

	if err := sess.SendKeys(ctx, "C-c"); err != nil {
		return fmt.Errorf("canceling theme preview: %w", err)
	}
	if err := sess.WaitRegionGone(ctx, driver.DialogRegion("Select Theme"), driver.DefaultWaitTimeout); err != nil {
		return fmt.Errorf("Select Theme dialog did not disappear on Ctrl+C: %w", err)
	}
	savedAfterCancel, err := readConfigTheme(sess.HomeDir())
	if err != nil {
		return err
	}
	if savedAfterCancel != "" && savedAfterCancel != "GitHub Dark" {
		return fmt.Errorf("cancel mutated config theme: got %q, want unset or %q", savedAfterCancel, "GitHub Dark")
	}
	homeAfterCancelANSI, err := sess.ScreenANSI(ctx)
	if err != nil {
		return fmt.Errorf("capturing home ANSI after cancel: %w", err)
	}
	if homeAfterCancelANSI != homeBeforeANSI {
		return fmt.Errorf("home ANSI did not revert to original theme after canceling preview")
	}
	return nil
}

func verifyThemePaletteFilterCommit(ctx context.Context, sess DriverSession) error {
	if err := sess.SendKeys(ctx, "P"); err != nil {
		return fmt.Errorf("opening command palette: %w", err)
	}
	if err := mustWait(ctx, sess, "command palette open",
		driver.DialogRegion("Command Palette"),
		driver.Present("Type to filter commands"),
		driver.Selected("Search Jenkins"),
	); err != nil {
		return err
	}
	if err := sess.Type(ctx, "apprnce"); err != nil {
		return fmt.Errorf("typing Change Theme alias: %w", err)
	}
	if err := mustWait(ctx, sess, "Change Theme filtered in command palette",
		driver.DialogRegion("Command Palette"),
		driver.Selected("Change Theme"),
	); err != nil {
		return err
	}
	if err := sess.SendKeys(ctx, "Enter"); err != nil {
		return fmt.Errorf("dispatching Change Theme from palette: %w", err)
	}
	if err := sess.WaitRegionGone(ctx, driver.DialogRegion("Command Palette"), driver.DefaultWaitTimeout); err != nil {
		return fmt.Errorf("command palette did not close after dispatching Change Theme: %w", err)
	}
	if err := mustWait(ctx, sess, "Select Theme opened from palette",
		driver.DialogRegion("Select Theme"),
		driver.Selected("GitHub Dark"),
		driver.Present("● GitHub Dark"),
	); err != nil {
		return err
	}
	if err := snap(ctx, sess, "theme-open-palette"); err != nil {
		return err
	}

	// Inline filter narrows list and removes non-matching default theme.
	if err := sess.SendKeys(ctx, "/"); err != nil {
		return fmt.Errorf("opening theme filter input: %w", err)
	}
	if err := sess.Type(ctx, "gruv"); err != nil {
		return fmt.Errorf("typing theme filter query: %w", err)
	}
	if err := sess.SendKeys(ctx, "Enter"); err != nil {
		return fmt.Errorf("applying theme filter: %w", err)
	}
	if err := mustWait(ctx, sess, "filtered theme list shows only Gruvbox",
		driver.DialogRegion("Select Theme"),
		driver.Selected("Gruvbox"),
		driver.Absent("GitHub Dark"),
	); err != nil {
		return err
	}
	if err := snap(ctx, sess, "theme-filtered"); err != nil {
		return err
	}

	if err := sess.SendKeys(ctx, "Enter"); err != nil {
		return fmt.Errorf("committing filtered theme: %w", err)
	}
	if err := sess.WaitRegionGone(ctx, driver.DialogRegion("Select Theme"), driver.DefaultWaitTimeout); err != nil {
		return fmt.Errorf("Select Theme did not close after committing theme: %w", err)
	}
	saved, err := readConfigTheme(sess.HomeDir())
	if err != nil {
		return err
	}
	if saved != "Gruvbox" {
		return fmt.Errorf("expected committed theme %q in config.json, got %q", "Gruvbox", saved)
	}
	return nil
}

func verifyThemePersistsAcrossRestart(ctx context.Context, sc *ScenarioContext) error {
	pidBefore, err := sc.Session().PanePID(ctx)
	if err != nil {
		return fmt.Errorf("reading PID before restart: %w", err)
	}
	restarted, err := sc.Restart(ctx)
	if err != nil {
		return err
	}
	if restarted.State != "home" {
		return fmt.Errorf("expected post-restart state %q, got %q", "home", restarted.State)
	}
	pidAfter, err := sc.Session().PanePID(ctx)
	if err != nil {
		return fmt.Errorf("reading PID after restart: %w", err)
	}
	if pidAfter == pidBefore {
		return fmt.Errorf("restart did not launch a new process (PID remained %d)", pidAfter)
	}

	sess := sc.Session()
	savedAfter, err := readConfigTheme(sess.HomeDir())
	if err != nil {
		return err
	}
	if savedAfter != "Gruvbox" {
		return fmt.Errorf("expected theme %q retained after restart, got %q", "Gruvbox", savedAfter)
	}

	if err := sess.SendKeys(ctx, "C-t"); err != nil {
		return fmt.Errorf("reopening theme selector after restart: %w", err)
	}
	if err := mustWait(ctx, sess, "persisted Gruvbox theme active after restart",
		driver.DialogRegion("Select Theme"),
		driver.Selected("Gruvbox"),
		driver.Present("● Gruvbox"),
		driver.Present("current"),
	); err != nil {
		return err
	}
	if err := snap(ctx, sess, "theme-persisted-after-restart"); err != nil {
		return err
	}
	if err := sess.SendKeys(ctx, "C-c"); err != nil {
		return fmt.Errorf("closing theme selector after restart: %w", err)
	}
	if err := sess.WaitRegionGone(ctx, driver.DialogRegion("Select Theme"), driver.DefaultWaitTimeout); err != nil {
		return fmt.Errorf("Select Theme did not close after restart check: %w", err)
	}
	return nil
}
