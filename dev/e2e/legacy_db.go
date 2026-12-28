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
	"strings"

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
		return "", errors.New("legacy DB fixture requires non-empty serverID")
	}
	if jenkinsURL == "" {
		return "", errors.New("legacy DB fixture requires non-empty jenkinsURL")
	}
	// Matches pre-actor schema DDL in src/store (v1/v2); keep aligned if store migrations change.
	const baseSchema = `
CREATE TABLE schema_version (version INTEGER NOT NULL);
INSERT INTO schema_version (version) VALUES ({version});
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
	var version, seed string
	switch kind {
	case LegacyDBV1Upgrade:
		version = "1"
		seed = `
INSERT INTO runs VALUES
	('{jenkinsURL}/job/legacy-alpha/#1', '{serverID}', 'legacy-alpha', '{jenkinsURL}/job/legacy-alpha/', '1', 'SUCCESS', 1700000000000, 1700000010000, 10000, 1700000000000),
	('{jenkinsURL}/job/legacy-beta/#2', '{serverID}', 'legacy-beta', '{jenkinsURL}/job/legacy-beta/', '2', 'FAILURE', 1700000100000, 1700000120000, 20000, 1700000100000);
INSERT INTO favorites VALUES ('{jenkinsURL}/job/legacy-fav/', '{serverID}', 'legacy-fav', 'job', 1700000000000);
INSERT INTO trigger_intents VALUES
	('legacy-intent-1', '{serverID}', '{jenkinsURL}/job/legacy-alpha/', 0, 11, '1', 'resolved', 1700000000000, 1700000001000, 1700086400000, 1700000002000);
`
	case LegacyDBV2Beta:
		version = "2"
		seed = `
INSERT INTO runs VALUES
	('{jenkinsURL}/job/beta-row/#7', '{serverID}', 'beta-row', '{jenkinsURL}/job/beta-row/', '7', 'SUCCESS', 1700000200000, 1700000210000, 10000, 1700000200000);
`
	default:
		return "", fmt.Errorf("unknown legacy DB fixture kind %q", kind)
	}
	replacer := strings.NewReplacer(
		"{version}", version,
		"{serverID}", serverID,
		"{jenkinsURL}", strings.TrimRight(jenkinsURL, "/"),
	)
	return replacer.Replace(baseSchema + seed), nil
}
