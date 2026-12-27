package main

import (
	"context"
	"fmt"
	"strings"

	"github.com/atm1020/jenktui/dev/driver"
)

const (
	scenarioStoreUpgradeV1    = "store-upgrade-v1"
	scenarioStoreRefuseBetaV2 = "store-refuse-beta-v2"
)

func registerStoreSchemaScenarios(reg *Registry) error {
	for _, sc := range []Scenario{{
		ID:          scenarioStoreUpgradeV1,
		Routes:      []string{"trigger-and-my-runs/store-upgrade"},
		Suite:       "full",
		SeedProfile: SeedProfileSmoke,
		Description: "Launch against a disposable synthetic version 1 runs.db, verify schema upgrades to version 3 and retains existing runs and favorites without agent badges",
		Run:         runStoreUpgradeV1,
	}, {
		ID:          scenarioStoreRefuseBetaV2,
		Routes:      []string{"trigger-and-my-runs/store-beta-refused"},
		Suite:       "full",
		SeedProfile: SeedProfileSmoke,
		Description: "Launch against a disposable synthetic beta version 2 runs.db, verify safe refusal error in footer, empty My Runs, and unchanged database hash and schema version",
		Run:         runStoreRefuseBetaV2,
	}} {
		if err := reg.Register(sc); err != nil {
			return err
		}
	}
	return nil
}

func runStoreUpgradeV1(ctx context.Context, sc *ScenarioContext) error {
	if err := sc.VerifyBaseline(ctx); err != nil {
		return fmt.Errorf("verifying Jenkins smoke baseline: %w", err)
	}
	if _, err := sc.PrepareLegacyDB(ctx, LegacyDBV1Upgrade, favoritesServerID); err != nil {
		return err
	}
	if _, err := sc.Start(ctx); err != nil {
		return err
	}
	sess := sc.Session()
	if err := sess.SendKeys(ctx, "m"); err != nil {
		return fmt.Errorf("opening My Runs after v1 upgrade: %w", err)
	}
	if err := mustWait(ctx, sess, "verifying upgraded v1 runs are displayed without agent badges",
		driver.PaneRegion("runs"),
		driver.Present("legacy-alpha"),
		driver.Present("legacy-beta"),
		driver.Absent("agent"),
	); err != nil {
		return err
	}
	if err := snap(ctx, sess, "store-v1-upgraded-myruns"); err != nil {
		return err
	}
	if err := assertSchemaVersion(ctx, sess, 3); err != nil {
		return err
	}
	if err := assertTableRowCount(ctx, sess, "runs", 2); err != nil {
		return err
	}
	if err := assertTableRowCount(ctx, sess, "favorites", 1); err != nil {
		return err
	}
	out, err := sess.QueryDB(ctx, `SELECT json_group_array(json_object('job', job_name, 'server', server_id, 'build', build_id, 'status', status, 'actor', actor)) AS rows FROM runs ORDER BY build_id`)
	if err != nil {
		return err
	}
	rows, err := decodeActorRunRows(out)
	if err != nil {
		return err
	}
	if err := validateUpgradedV1Rows(rows); err != nil {
		return err
	}
	if err := sess.SendKeys(ctx, "f"); err != nil {
		return fmt.Errorf("opening Favorites after v1 upgrade: %w", err)
	}
	if err := mustWait(ctx, sess, "verifying retained favorite after v1 upgrade",
		driver.DialogRegion("Favorites"),
		driver.Present("legacy-fav"),
	); err != nil {
		return err
	}
	return snap(ctx, sess, "store-v1-upgraded-favorites")
}

func runStoreRefuseBetaV2(ctx context.Context, sc *ScenarioContext) error {
	if err := sc.VerifyBaseline(ctx); err != nil {
		return fmt.Errorf("verifying Jenkins smoke baseline: %w", err)
	}
	hashBefore, err := sc.PrepareLegacyDB(ctx, LegacyDBV2Beta, favoritesServerID)
	if err != nil {
		return err
	}
	if _, err := sc.Start(ctx); err != nil {
		return err
	}
	sess := sc.Session()
	if err := sess.SendKeys(ctx, "m"); err != nil {
		return fmt.Errorf("opening My Runs against beta v2 db: %w", err)
	}
	if err := mustWait(ctx, sess, "verifying beta v2 refusal message in footer",
		driver.FooterRegion(),
		driver.Present("Failed to load runs: runs.db uses beta schema version 2"),
	); err != nil {
		return err
	}
	if err := mustWait(ctx, sess, "verifying My Runs stays empty on refused beta v2 db",
		driver.PaneRegion("runs"),
		driver.Present("No runs yet"),
		driver.Absent("beta-row"),
	); err != nil {
		return err
	}
	if err := snap(ctx, sess, "store-v2-beta-refused"); err != nil {
		return err
	}
	hashAfter, err := FileSHA256(sess.DBPath())
	if err != nil {
		return fmt.Errorf("hashing runs.db after refusal: %w", err)
	}
	if hashAfter != hashBefore {
		return fmt.Errorf("refused beta v2 runs.db was modified: before=%s after=%s", hashBefore, hashAfter)
	}
	if err := assertSchemaVersion(ctx, sess, 2); err != nil {
		return err
	}
	return assertTableRowCount(ctx, sess, "runs", 1)
}

func assertSchemaVersion(ctx context.Context, sess DriverSession, want int) error {
	out, err := sess.QueryDB(ctx, "SELECT version FROM schema_version LIMIT 1")
	if err != nil {
		return err
	}
	got, err := parseCountQueryOutput(out)
	if err != nil {
		return fmt.Errorf("parsing schema_version (%q): %w", strings.TrimSpace(out), err)
	}
	if got != want {
		return fmt.Errorf("expected schema_version %d, got %d", want, got)
	}
	return nil
}

func validateUpgradedV1Rows(rows []actorRunRow) error {
	if len(rows) != 2 {
		return fmt.Errorf("expected 2 retained v1 runs, got %d: %+v", len(rows), rows)
	}
	if rows[0].Job != "legacy-alpha" || rows[0].Actor != "human" || rows[0].Status != "SUCCESS" {
		return fmt.Errorf("unexpected first upgraded row: %+v", rows[0])
	}
	if rows[1].Job != "legacy-beta" || rows[1].Actor != "human" || rows[1].Status != "FAILURE" {
		return fmt.Errorf("unexpected second upgraded row: %+v", rows[1])
	}
	return nil
}
