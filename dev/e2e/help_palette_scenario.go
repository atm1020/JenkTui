package main

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"regexp"

	"github.com/atm1020/jenktui/dev/driver"
)

const scenarioHelpPaletteControls = "help-palette-controls"

var (
	notificationSavedCrumbRe = regexp.MustCompile(`Notification style saved`)
	helpLocalMoreRe          = regexp.MustCompile(`ctrl\+g\s+more`)
	helpPaletteHintRe        = regexp.MustCompile(`P\s+commands`)
	helpGlobalThemeRe        = regexp.MustCompile(`ctrl\+t`)
	helpGlobalSearchRe       = regexp.MustCompile(`ctrl\+p`)
	helpZoomStagesRe         = regexp.MustCompile(`zoom stages`)
	helpZoomLogRe            = regexp.MustCompile(`zoom log`)
	noMatchingCommandsRe     = regexp.MustCompile(`No matching commands`)
	helpCtrlGAbsentRe        = regexp.MustCompile(`ctrl\+g\s+more`)
)

func registerHelpPaletteScenarios(reg *Registry) error {
	return reg.Register(Scenario{
		ID: scenarioHelpPaletteControls,
		Routes: []string{
			"home-theme-help/help-key",
			"home-theme-help/help-palette",
			"command-palette/open-key",
			"command-palette/input-capture",
			"command-palette/empty-filter",
			"command-palette/notification-style",
			"job-and-build/build-help",
		},
		Suite:       "full",
		SeedProfile: SeedProfileSmoke,
		Description: "Local vs expanded global help, pane-sensitive build help, command palette transparency/empty-filter/input-capture/dispatch, and notification-style persistence and cancel",
		Run:         runHelpPaletteControls,
	})
}

func runHelpPaletteControls(ctx context.Context, sc *ScenarioContext) error {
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
	if err := verifyHomeHelpToggle(ctx, sess); err != nil {
		return err
	}
	if err := verifyCommandPaletteGuardsAndDispatch(ctx, sess); err != nil {
		return err
	}
	if err := verifyNotificationStyleLifecycle(ctx, sess); err != nil {
		return err
	}
	if err := verifyBuildPaneSensitiveHelp(ctx, sess); err != nil {
		return err
	}

	// Dismissing dialogs and browsing help must not create runs or favorites.
	if err := assertTableRowCount(ctx, sess, "favorites", 0); err != nil {
		return err
	}
	if err := assertTableRowCount(ctx, sess, "runs", 0); err != nil {
		return err
	}
	return nil
}

func verifyHomeHelpToggle(ctx context.Context, sess DriverSession) error {
	// Toggle local help on Home.
	if err := sess.SendKeys(ctx, "?"); err != nil {
		return fmt.Errorf("opening local help: %w", err)
	}
	if _, err := sess.Wait(ctx, helpLocalMoreRe, driver.DefaultWaitTimeout); err != nil {
		return fmt.Errorf("local help missing ctrl+g more hint: %w", err)
	}
	if _, err := sess.Wait(ctx, helpPaletteHintRe, driver.DefaultWaitTimeout); err != nil {
		return fmt.Errorf("local help missing P commands hint: %w", err)
	}
	if err := snap(ctx, sess, "help-local-home"); err != nil {
		return err
	}

	// Expand to full global help via Ctrl+G.
	if err := sess.SendKeys(ctx, "C-g"); err != nil {
		return fmt.Errorf("expanding global help: %w", err)
	}
	if _, err := sess.Wait(ctx, helpGlobalThemeRe, driver.DefaultWaitTimeout); err != nil {
		return fmt.Errorf("expanded global help missing ctrl+t binding: %w", err)
	}
	if _, err := sess.Wait(ctx, helpGlobalSearchRe, driver.DefaultWaitTimeout); err != nil {
		return fmt.Errorf("expanded global help missing ctrl+p binding: %w", err)
	}
	if err := snap(ctx, sess, "help-global-home"); err != nil {
		return err
	}

	// Collapse help via ?.
	if err := sess.SendKeys(ctx, "?"); err != nil {
		return fmt.Errorf("collapsing help: %w", err)
	}
	if err := driver.PollObservation(ctx, driver.DefaultWaitTimeout, driver.DefaultPollInterval, func(ctx context.Context) (bool, error) {
		screen, err := sess.Screen(ctx)
		if err != nil {
			return false, err
		}
		return !helpCtrlGAbsentRe.MatchString(screen) && !helpGlobalThemeRe.MatchString(screen), nil
	}); err != nil {
		return fmt.Errorf("help did not collapse on ?: %w", err)
	}
	return nil
}

func verifyCommandPaletteGuardsAndDispatch(ctx context.Context, sess DriverSession) error {
	// Input capture: typing P inside Global Search text input must NOT open Command Palette.
	if err := sess.SendKeys(ctx, "C-p"); err != nil {
		return fmt.Errorf("opening Global Search for input capture check: %w", err)
	}
	if err := mustWait(ctx, sess, "Global Search open",
		driver.DialogRegion("Global Search"),
		driver.Present("Global Search"),
	); err != nil {
		return err
	}
	if err := sess.SendKeys(ctx, "P"); err != nil {
		return fmt.Errorf("typing P in Global Search input: %w", err)
	}
	if err := mustWait(ctx, sess, "P captured inside Global Search input",
		driver.DialogRegion("Global Search"),
		driver.Present("P"),
	); err != nil {
		return err
	}
	if _, err := sess.AssertNow(ctx, driver.CheckSpec{
		Region:     driver.DialogRegion("Command Palette"),
		RegionGone: true,
	}); err != nil {
		return fmt.Errorf("command palette opened while Global Search input had focus: %w", err)
	}
	if err := snap(ctx, sess, "palette-input-capture"); err != nil {
		return err
	}
	if err := sess.SendKeys(ctx, "C-c"); err != nil {
		return fmt.Errorf("closing Global Search: %w", err)
	}
	if err := sess.WaitRegionGone(ctx, driver.DialogRegion("Global Search"), driver.DefaultWaitTimeout); err != nil {
		return fmt.Errorf("global search did not close: %w", err)
	}

	// Open Command Palette, verify transparency, empty filter, and dismissal.
	if err := sess.SendKeys(ctx, "P"); err != nil {
		return fmt.Errorf("opening Command Palette: %w", err)
	}
	if err := mustWait(ctx, sess, "Command Palette open",
		driver.DialogRegion("Command Palette"),
		driver.Present("Type to filter commands"),
		driver.Selected("Search Jenkins"),
	); err != nil {
		return err
	}
	if err := assertSurfaceBGLineCount(ctx, sess, 1, "Command Palette open"); err != nil {
		return err
	}
	if err := snap(ctx, sess, "palette-open"); err != nil {
		return err
	}

	if err := sess.Type(ctx, "zzzzz"); err != nil {
		return fmt.Errorf("typing unmatched palette query: %w", err)
	}
	if err := mustWait(ctx, sess, "empty command palette state",
		driver.DialogRegion("Command Palette"),
		driver.PresentRegex(noMatchingCommandsRe),
		driver.NoSelection(),
	); err != nil {
		return err
	}
	if err := sess.SendKeys(ctx, "Enter"); err != nil {
		return fmt.Errorf("pressing Enter in empty palette state: %w", err)
	}
	if _, err := sess.AssertNow(ctx, driver.CheckSpec{
		Region: driver.DialogRegion("Command Palette"),
		Clauses: []driver.Clause{
			driver.PresentRegex(noMatchingCommandsRe),
			driver.NoSelection(),
		},
	}); err != nil {
		return fmt.Errorf("pressing Enter on empty command palette did not stay in empty state: %w", err)
	}
	if err := snap(ctx, sess, "palette-empty-filter"); err != nil {
		return err
	}
	if err := sess.SendKeys(ctx, "Escape"); err != nil {
		return fmt.Errorf("dismissing Command Palette with Escape: %w", err)
	}
	if err := sess.WaitRegionGone(ctx, driver.DialogRegion("Command Palette"), driver.DefaultWaitTimeout); err != nil {
		return fmt.Errorf("command palette did not disappear on Escape: %w", err)
	}

	// Dispatch Show Help via Command Palette (alias: keybindings).
	if err := sess.SendKeys(ctx, "P"); err != nil {
		return fmt.Errorf("reopening Command Palette for Show Help: %w", err)
	}
	if err := mustWait(ctx, sess, "Command Palette reopened",
		driver.DialogRegion("Command Palette"),
		driver.Present("Type to filter commands"),
	); err != nil {
		return err
	}
	if err := sess.Type(ctx, "keybindings"); err != nil {
		return fmt.Errorf("typing keybindings alias: %w", err)
	}
	if err := mustWait(ctx, sess, "Show Help selected in palette",
		driver.DialogRegion("Command Palette"),
		driver.Selected("Show Help"),
	); err != nil {
		return err
	}
	if err := sess.SendKeys(ctx, "Enter"); err != nil {
		return fmt.Errorf("dispatching Show Help: %w", err)
	}
	if err := sess.WaitRegionGone(ctx, driver.DialogRegion("Command Palette"), driver.DefaultWaitTimeout); err != nil {
		return fmt.Errorf("command palette did not disappear after Show Help: %w", err)
	}
	if _, err := sess.Wait(ctx, helpGlobalThemeRe, driver.DefaultWaitTimeout); err != nil {
		return fmt.Errorf("dispatching Show Help from palette did not open full global help: %w", err)
	}
	if err := snap(ctx, sess, "help-from-palette"); err != nil {
		return err
	}
	if err := sess.SendKeys(ctx, "?"); err != nil {
		return fmt.Errorf("collapsing help opened from palette: %w", err)
	}
	if err := driver.PollObservation(ctx, driver.DefaultWaitTimeout, driver.DefaultPollInterval, func(ctx context.Context) (bool, error) {
		screen, err := sess.Screen(ctx)
		if err != nil {
			return false, err
		}
		return !helpGlobalThemeRe.MatchString(screen), nil
	}); err != nil {
		return fmt.Errorf("help opened from palette did not collapse: %w", err)
	}
	return nil
}

func verifyNotificationStyleLifecycle(ctx context.Context, sess DriverSession) error {
	steps := []struct {
		query       string
		wantDesktop bool
		wantSound   bool
		snapName    string
	}{
		{query: "silent", wantDesktop: true, wantSound: false, snapName: "notif-silent"},
		{query: "sound", wantDesktop: true, wantSound: true, snapName: "notif-sound"},
		{query: "Off", wantDesktop: false, wantSound: false, snapName: "notif-off"},
	}

	for _, st := range steps {
		if err := openNotificationStyleFromPalette(ctx, sess); err != nil {
			return err
		}
		if err := sess.Type(ctx, st.query); err != nil {
			return fmt.Errorf("filtering notification style %q: %w", st.query, err)
		}
		if err := sess.SendKeys(ctx, "Enter"); err != nil {
			return fmt.Errorf("selecting notification style %q: %w", st.query, err)
		}
		if err := sess.WaitRegionGone(ctx, driver.DialogRegion("Notification Style"), driver.DefaultWaitTimeout); err != nil {
			return fmt.Errorf("notification style dialog did not close after %q: %w", st.query, err)
		}
		if _, err := sess.WaitCrumb(ctx, notificationSavedCrumbRe, driver.DefaultWaitTimeout); err != nil {
			return fmt.Errorf("missing save toast after notification style %q: %w", st.query, err)
		}
		gotDesktop, gotSound, err := readConfigNotification(sess.HomeDir())
		if err != nil {
			return err
		}
		if gotDesktop != st.wantDesktop || gotSound != st.wantSound {
			return fmt.Errorf("notification style %q persisted desktop=%v sound=%v, want desktop=%v sound=%v",
				st.query, gotDesktop, gotSound, st.wantDesktop, st.wantSound)
		}
		if err := snap(ctx, sess, st.snapName); err != nil {
			return err
		}
	}

	// Cancel path: reopen, move selection, Escape leaves config unchanged.
	if err := openNotificationStyleFromPalette(ctx, sess); err != nil {
		return err
	}
	if err := mustWait(ctx, sess, "Notification Style marks Off as current",
		driver.DialogRegion("Notification Style"),
		driver.Selected("Off"),
		driver.Present("current"),
	); err != nil {
		return err
	}
	if err := sess.SendKeys(ctx, "j"); err != nil {
		return fmt.Errorf("moving Notification Style cursor: %w", err)
	}
	if err := sess.SendKeys(ctx, "Escape"); err != nil {
		return fmt.Errorf("canceling Notification Style dialog: %w", err)
	}
	if err := sess.WaitRegionGone(ctx, driver.DialogRegion("Notification Style"), driver.DefaultWaitTimeout); err != nil {
		return fmt.Errorf("notification style dialog did not disappear on Escape: %w", err)
	}
	gotDesktop, gotSound, err := readConfigNotification(sess.HomeDir())
	if err != nil {
		return err
	}
	if gotDesktop || gotSound {
		return fmt.Errorf("canceling Notification Style mutated config: desktop=%v sound=%v, want false/false", gotDesktop, gotSound)
	}
	return nil
}

func openNotificationStyleFromPalette(ctx context.Context, sess DriverSession) error {
	if err := sess.SendKeys(ctx, "P"); err != nil {
		return fmt.Errorf("opening Command Palette for Notification Style: %w", err)
	}
	if err := mustWait(ctx, sess, "Command Palette open",
		driver.DialogRegion("Command Palette"),
		driver.Present("Type to filter commands"),
		driver.Selected("Search Jenkins"),
	); err != nil {
		return err
	}
	if err := sess.Type(ctx, "notification"); err != nil {
		return fmt.Errorf("typing notification query: %w", err)
	}
	if err := mustWait(ctx, sess, "Notification Style selected in palette",
		driver.DialogRegion("Command Palette"),
		driver.Selected("Notification Style"),
	); err != nil {
		return err
	}
	if err := sess.SendKeys(ctx, "Enter"); err != nil {
		return fmt.Errorf("opening Notification Style dialog: %w", err)
	}
	if err := sess.WaitRegionGone(ctx, driver.DialogRegion("Command Palette"), driver.DefaultWaitTimeout); err != nil {
		return fmt.Errorf("command palette did not disappear before Notification Style: %w", err)
	}
	return mustWait(ctx, sess, "Notification Style dialog open",
		driver.DialogRegion("Notification Style"),
		driver.Present("On without bell"),
	)
}

func verifyBuildPaneSensitiveHelp(ctx context.Context, sess DriverSession) error {
	build, err := fetchFixtureBuild(ctx, sess, favoritesJobURLPath)
	if err != nil {
		return fmt.Errorf("fetching mobile-app fixture build for pane help check: %w", err)
	}
	if err := openMobileAppViaGlobalSearch(ctx, sess); err != nil {
		return fmt.Errorf("opening mobile-app for build pane help check: %w", err)
	}
	if err := waitJobBuildSelected(ctx, sess, build.Number); err != nil {
		return fmt.Errorf("mobile-app build #%d did not load: %w", build.Number, err)
	}
	if err := sess.SendKeys(ctx, "Enter"); err != nil {
		return fmt.Errorf("opening latest build #%d for pane help check: %w", build.Number, err)
	}
	if _, err := sess.WaitCrumb(ctx, navCrumbRegex(fmt.Sprintf("  %d", build.Number)), driver.DefaultWaitTimeout); err != nil {
		return fmt.Errorf("build #%d breadcrumb did not appear: %w", build.Number, err)
	}

	// Default Stages pane shows "zoom stages" and NOT "zoom log".
	if err := sess.SendKeys(ctx, "?"); err != nil {
		return fmt.Errorf("opening Stages pane help: %w", err)
	}
	if _, err := sess.Wait(ctx, helpZoomStagesRe, driver.DefaultWaitTimeout); err != nil {
		return fmt.Errorf("stages pane help missing 'zoom stages': %w", err)
	}
	if screen, err := sess.Screen(ctx); err != nil {
		return err
	} else if helpZoomLogRe.MatchString(screen) {
		return fmt.Errorf("stages pane help unexpectedly showed 'zoom log'")
	}
	if err := snap(ctx, sess, "help-build-stages"); err != nil {
		return err
	}

	// Collapse, focus Log pane (3), reopen help -> shows "zoom log".
	if err := sess.SendKeys(ctx, "?"); err != nil {
		return fmt.Errorf("collapsing Stages pane help: %w", err)
	}
	if err := sess.SendKeys(ctx, "3"); err != nil {
		return fmt.Errorf("focusing build Log pane: %w", err)
	}
	if err := sess.SendKeys(ctx, "?"); err != nil {
		return fmt.Errorf("opening Log pane help: %w", err)
	}
	if _, err := sess.Wait(ctx, helpZoomLogRe, driver.DefaultWaitTimeout); err != nil {
		return fmt.Errorf("log pane help missing 'zoom log': %w", err)
	}
	if screen, err := sess.Screen(ctx); err != nil {
		return err
	} else if helpZoomStagesRe.MatchString(screen) {
		return fmt.Errorf("log pane help unexpectedly showed 'zoom stages'")
	}
	if err := snap(ctx, sess, "help-build-log"); err != nil {
		return err
	}
	if err := sess.SendKeys(ctx, "?"); err != nil {
		return fmt.Errorf("collapsing Log pane help: %w", err)
	}
	return nil
}

func readConfigNotification(homeDir string) (desktop, sound bool, err error) {
	cfgPath := filepath.Join(homeDir, ".config", "JenkTui", "config.json")
	raw, err := os.ReadFile(cfgPath)
	if err != nil {
		return false, false, fmt.Errorf("reading isolated config.json (%s): %w", cfgPath, err)
	}
	var parsed struct {
		Notification struct {
			DesktopEnabled bool `json:"desktop_enabled"`
			SoundEnabled   bool `json:"sound_enabled"`
		} `json:"notification"`
	}
	if err := json.Unmarshal(raw, &parsed); err != nil {
		return false, false, fmt.Errorf("parsing isolated config.json (%s): %w", cfgPath, err)
	}
	return parsed.Notification.DesktopEnabled, parsed.Notification.SoundEnabled, nil
}
