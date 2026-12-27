package main

import (
	"context"
	"database/sql"
	"path/filepath"
	"strings"
	"testing"

	_ "modernc.org/sqlite"
)

func TestLegacyDBFixtureSQL(t *testing.T) {
	t.Parallel()

	if _, err := legacyDBFixtureSQL(LegacyDBV1Upgrade, "", "http://127.0.0.1:9999"); err == nil {
		t.Fatal("expected error for empty serverID")
	}
	if _, err := legacyDBFixtureSQL(LegacyDBV1Upgrade, "local", ""); err == nil {
		t.Fatal("expected error for empty jenkinsURL")
	}
	if _, err := legacyDBFixtureSQL(LegacyDBKind("unknown"), "local", "http://127.0.0.1:9999"); err == nil {
		t.Fatal("expected error for unknown fixture kind")
	}

	v1SQL, err := legacyDBFixtureSQL(LegacyDBV1Upgrade, "srv-1", "http://127.0.0.1:9999/")
	if err != nil {
		t.Fatalf("legacyDBFixtureSQL(v1) error: %v", err)
	}
	for _, want := range []string{
		"VALUES (1);",
		"'srv-1'",
		"'http://127.0.0.1:9999/job/legacy-alpha/'",
		"'legacy-intent-1'",
	} {
		if !strings.Contains(v1SQL, want) {
			t.Errorf("v1 SQL missing %q", want)
		}
	}
	if strings.Contains(v1SQL, "{") || strings.Contains(v1SQL, "}") {
		t.Errorf("v1 SQL contains unreplaced placeholder")
	}

	v2SQL, err := legacyDBFixtureSQL(LegacyDBV2Beta, "srv-2", "http://127.0.0.1:9998")
	if err != nil {
		t.Fatalf("legacyDBFixtureSQL(v2) error: %v", err)
	}
	if !strings.Contains(v2SQL, "VALUES (2);") || !strings.Contains(v2SQL, "'beta-row'") {
		t.Errorf("v2 SQL missing expected seed rows")
	}
	if strings.Contains(v2SQL, "{") || strings.Contains(v2SQL, "}") {
		t.Errorf("v2 SQL contains unreplaced placeholder")
	}
}

func TestPrepareLegacyDBAndFileSHA256(t *testing.T) {
	t.Parallel()

	ctx := context.Background()
	sc := &ScenarioContext{
		stateRoot: t.TempDir(),
		runID:     "legacy-01",
		Env:       EnvInfo{JenkinsURL: "http://127.0.0.1:18080"},
	}

	hash, err := sc.PrepareLegacyDB(ctx, LegacyDBV1Upgrade, "local")
	if err != nil {
		t.Fatalf("PrepareLegacyDB failed: %v", err)
	}
	if len(hash) != 64 {
		t.Fatalf("SHA-256 hex length = %d, want 64", len(hash))
	}

	dbPath := filepath.Join(sc.stateRoot, sc.runID, "home", ".local", "share", "JenkTui", "runs.db")
	again, err := FileSHA256(dbPath)
	if err != nil {
		t.Fatalf("FileSHA256 failed: %v", err)
	}
	if again != hash {
		t.Fatalf("hash mismatch: got %s, want %s", again, hash)
	}

	db, err := sql.Open("sqlite", "file:"+dbPath+"?mode=ro")
	if err != nil {
		t.Fatalf("opening seeded db: %v", err)
	}
	defer func() { _ = db.Close() }()

	var version, runs, favs, intents int
	if err := db.QueryRowContext(ctx, "SELECT version FROM schema_version LIMIT 1").Scan(&version); err != nil {
		t.Fatal(err)
	}
	if err := db.QueryRowContext(ctx, "SELECT count(*) FROM runs").Scan(&runs); err != nil {
		t.Fatal(err)
	}
	if err := db.QueryRowContext(ctx, "SELECT count(*) FROM favorites").Scan(&favs); err != nil {
		t.Fatal(err)
	}
	if err := db.QueryRowContext(ctx, "SELECT count(*) FROM trigger_intents").Scan(&intents); err != nil {
		t.Fatal(err)
	}
	if version != 1 || runs != 2 || favs != 1 || intents != 1 {
		t.Fatalf("seeded counts = (v=%d runs=%d favs=%d intents=%d), want (1, 2, 1, 1)", version, runs, favs, intents)
	}

	sc.started = true
	if _, err := sc.PrepareLegacyDB(ctx, LegacyDBV2Beta, "local"); err == nil {
		t.Fatal("PrepareLegacyDB after Start succeeded, want error")
	}
}
