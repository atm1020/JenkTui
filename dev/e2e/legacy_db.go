package main

import (
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"errors"
	"fmt"
	"os"
	"path/filepath"

	_ "modernc.org/sqlite"
)

// LegacyDBKind identifies a synthetic pre-current runs.db fixture written into
// a scenario's isolated data directory before JenkTui launches.
type LegacyDBKind string

const (
	LegacyDBV1Upgrade LegacyDBKind = "v1-upgrade"
	LegacyDBV2Beta    LegacyDBKind = "v2-beta"
)

// PrepareLegacyDB creates a disposable synthetic runs.db inside this
// scenario's isolated data directory (never a developer database) before Start
// is called, returning the SHA-256 hex digest of the initial file.
func (sc *ScenarioContext) PrepareLegacyDB(ctx context.Context, kind LegacyDBKind, serverID string) (string, error) {
	if sc.started {
		return "", errors.New("cannot prepare legacy DB after Start")
	}
	if sc.stateRoot == "" || sc.runID == "" {
		return "", errors.New("missing isolated state root for legacy DB fixture")
	}
	dataDir := filepath.Join(sc.stateRoot, sc.runID, "home", ".local", "share", "JenkTui")
	if err := os.MkdirAll(dataDir, 0o700); err != nil {
		return "", fmt.Errorf("creating isolated data dir: %w", err)
	}
	dbPath := filepath.Join(dataDir, "runs.db")
	_ = os.Remove(dbPath)

	sqlText, err := legacyDBFixtureSQL(kind, serverID, sc.Env.JenkinsURL)
	if err != nil {
		return "", err
	}
	db, err := sql.Open("sqlite", "file:"+dbPath)
	if err != nil {
		return "", fmt.Errorf("opening synthetic runs.db: %w", err)
	}
	_, execErr := db.ExecContext(ctx, sqlText)
	closeErr := db.Close()
	if err := errors.Join(execErr, closeErr); err != nil {
		return "", fmt.Errorf("seeding synthetic %s runs.db: %w", kind, err)
	}
	return FileSHA256(dbPath)
}

// FileSHA256 returns the lowercase hex SHA-256 digest of path.
func FileSHA256(path string) (string, error) {
	raw, err := os.ReadFile(path)
	if err != nil {
		return "", err
	}
	sum := sha256.Sum256(raw)
	return hex.EncodeToString(sum[:]), nil
}

func legacyDBFixtureSQL(kind LegacyDBKind, serverID, jenkinsURL string) (string, error) {
	if serverID == "" {
		serverID = "local"
	}
	if jenkinsURL == "" {
		jenkinsURL = "http://127.0.0.1:8080"
	}
	baseSchema := `
CREATE TABLE schema_version (version INTEGER NOT NULL);
INSERT INTO schema_version (version) VALUES (%d);
CREATE TABLE runs (
	id TEXT NOT NULL, server_id TEXT NOT NULL DEFAULT '', job_name TEXT NOT NULL,
	job_url TEXT NOT NULL, build_id TEXT NOT NULL, status TEXT NOT NULL,
	start_time INTEGER NOT NULL DEFAULT 0, end_time INTEGER NOT NULL DEFAULT 0,
	duration INTEGER NOT NULL DEFAULT 0, created_at INTEGER NOT NULL,
	PRIMARY KEY (id, server_id));
CREATE TABLE favorites (
	url TEXT NOT NULL, server_id TEXT NOT NULL DEFAULT '', name TEXT NOT NULL,
	kind TEXT NOT NULL, created_at INTEGER NOT NULL, PRIMARY KEY (url, server_id));
CREATE TABLE completion_outbox (
	server_id TEXT NOT NULL DEFAULT '', job_url TEXT NOT NULL, build_id TEXT NOT NULL,
	kind TEXT NOT NULL, job_name TEXT NOT NULL, status TEXT NOT NULL,
	start_time INTEGER NOT NULL DEFAULT 0, end_time INTEGER NOT NULL DEFAULT 0,
	duration INTEGER NOT NULL DEFAULT 0, created_at INTEGER NOT NULL, delivered_at INTEGER,
	PRIMARY KEY (server_id, job_url, build_id, kind));
CREATE TABLE trigger_intents (
	intent_id TEXT NOT NULL, server_id TEXT NOT NULL DEFAULT '', job_url TEXT NOT NULL,
	baseline_build INTEGER NOT NULL DEFAULT 0, queue_id INTEGER, build_id TEXT NOT NULL DEFAULT '',
	state TEXT NOT NULL, created_at INTEGER NOT NULL, accepted_at INTEGER NOT NULL DEFAULT 0,
	expires_at INTEGER NOT NULL, resolved_at INTEGER NOT NULL DEFAULT 0,
	PRIMARY KEY (intent_id, server_id));
`
	switch kind {
	case LegacyDBV1Upgrade:
		return fmt.Sprintf(baseSchema, 1) + fmt.Sprintf(`
INSERT INTO runs VALUES
	('%s/job/legacy-alpha/#1', '%s', 'legacy-alpha', '%s/job/legacy-alpha/', '1', 'SUCCESS', 1700000000000, 1700000010000, 10000, 1700000000000),
	('%s/job/legacy-beta/#2', '%s', 'legacy-beta', '%s/job/legacy-beta/', '2', 'FAILURE', 1700000100000, 1700000120000, 20000, 1700000100000);
INSERT INTO favorites VALUES ('%s/job/legacy-fav/', '%s', 'legacy-fav', 'job', 1700000000000);
INSERT INTO trigger_intents VALUES
	('legacy-intent-1', '%s', '%s/job/legacy-alpha/', 0, 11, '1', 'resolved', 1700000000000, 1700000001000, 1700086400000, 1700000002000);
`, jenkinsURL, serverID, jenkinsURL, jenkinsURL, serverID, jenkinsURL, jenkinsURL, serverID, serverID, jenkinsURL), nil
	case LegacyDBV2Beta:
		return fmt.Sprintf(baseSchema, 2) + fmt.Sprintf(`
INSERT INTO runs VALUES
	('%s/job/beta-row/#7', '%s', 'beta-row', '%s/job/beta-row/', '7', 'SUCCESS', 1700000200000, 1700000210000, 10000, 1700000200000);
`, jenkinsURL, serverID, jenkinsURL), nil
	default:
		return "", fmt.Errorf("unknown legacy DB fixture kind %q", kind)
	}
}
