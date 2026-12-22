package store

import (
	"bytes"
	"context"
	"database/sql"
	"database/sql/driver"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
)

// v1Schema is the released version 1 layout, spelled out so that later schema
// edits cannot change what the upgrade is tested against.
const v1Schema = `
	CREATE TABLE schema_version (version INTEGER NOT NULL);
	INSERT INTO schema_version (version) VALUES (1);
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
	INSERT INTO runs VALUES
		('http://j/job/a/#1', 'local', 'a', 'http://j/job/a/', '1', 'SUCCESS', 10, 20, 10, 5),
		('http://j/job/a/#2', 'local', 'a', 'http://j/job/a/', '2', 'IN_PROGRESS', 30, 0, 0, 25);
	INSERT INTO favorites VALUES ('http://j/job/a/', 'local', 'a', 'job', 1);
	INSERT INTO trigger_intents VALUES
		('intent-1', 'local', 'http://j/job/a/', 2, 7, '', 'accepted', 40, 41, 99, 0);`

// writeDB creates runs.db from literal SQL and returns its directory.
func writeDB(t *testing.T, statements string) string {
	t.Helper()
	dir := t.TempDir()
	db := openRaw(t, dir)
	if _, err := db.ExecContext(t.Context(), statements); err != nil {
		t.Fatal(err)
	}
	if err := db.Close(); err != nil {
		t.Fatal(err)
	}
	return dir
}

// openRaw opens runs.db without the store, so nothing migrates it.
func openRaw(t *testing.T, dir string) *sql.DB {
	t.Helper()
	db, err := sql.Open("sqlite", "file:"+filepath.Join(dir, runsFileName))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = db.Close() })
	return db
}

func queryText(t *testing.T, db *sql.DB, query string) string {
	t.Helper()
	var value string
	if err := db.QueryRowContext(t.Context(), query).Scan(&value); err != nil {
		t.Fatalf("%s: %v", query, err)
	}
	return value
}

func TestMigrateV1KeepsRowsAndMarksThemHuman(t *testing.T) {
	s := NewForServer(writeDB(t, v1Schema), "local")
	t.Cleanup(func() { _ = s.Close() })

	runs, err := s.GetAll()
	if err != nil || len(runs) != 2 {
		t.Fatalf("runs = %#v, %v, want both version 1 rows", runs, err)
	}
	want := RunRecord{
		ID: "http://j/job/a/#1", ServerID: "local", JobName: "a", JobURL: "http://j/job/a/", BuildID: "1",
		Status: "SUCCESS", StartTime: 10, EndTime: 20, Duration: 10, CreatedAt: 5, Actor: ActorHuman,
	}
	if runs[1] != want || runs[0].Actor != ActorHuman {
		t.Fatalf("runs = %#v, want %#v and a human build 2", runs, want)
	}
	intents, err := s.UnresolvedTriggerIntents(t.Context())
	if err != nil || len(intents) != 1 || intents[0].Actor != ActorHuman || *intents[0].QueueID != 7 {
		t.Fatalf("intents = %#v, %v, want the human queue 7 intent", intents, err)
	}
	if favorites, err := s.GetAllFavorites(); err != nil || len(favorites) != 1 {
		t.Fatalf("favorites = %#v, %v", favorites, err)
	}
	if got := queryText(t, s.db, `SELECT group_concat(version) FROM schema_version`); got != "3" {
		t.Fatalf("schema version = %s, want 3", got)
	}
}

// v1.0.0-beta.2 wrote version 1 before the other tables existed.
func TestMigrateV1WithOnlyRunsTable(t *testing.T) {
	dir := writeDB(t, v1Schema+`DROP TABLE favorites; DROP TABLE completion_outbox; DROP TABLE trigger_intents;`)
	s := NewForServer(dir, "local")
	t.Cleanup(func() { _ = s.Close() })
	if runs, err := s.GetAll(); err != nil || len(runs) != 2 {
		t.Fatalf("runs = %#v, %v", runs, err)
	}
	if intents, err := s.UnresolvedTriggerIntents(t.Context()); err != nil || len(intents) != 0 {
		t.Fatalf("intents = %#v, %v", intents, err)
	}
}

func TestFailedMigrationLeavesV1Unchanged(t *testing.T) {
	// The second ALTER fails on this file, after runs was already altered.
	dir := writeDB(t, v1Schema+`ALTER TABLE trigger_intents ADD COLUMN actor TEXT;`)
	s := New(dir)
	if _, err := s.GetAll(); err == nil {
		t.Fatal("error = nil, want the failed migration")
	}
	_ = s.Close()

	db := openRaw(t, dir)
	if got := queryText(t, db, `SELECT version FROM schema_version`); got != "1" {
		t.Fatalf("schema version = %s, want 1", got)
	}
	if got := queryText(t, db, `SELECT COUNT(*) FROM pragma_table_info('runs') WHERE name = 'actor'`); got != "0" {
		t.Fatal("runs kept the actor column of a failed migration")
	}
	if got := queryText(t, db, `SELECT COUNT(*) FROM runs`); got != "2" {
		t.Fatalf("runs = %s, want 2", got)
	}
}

func TestUnsupportedSchemasAreRefusedUntouched(t *testing.T) {
	setVersion := func(version string) string {
		return v1Schema + `UPDATE schema_version SET version = ` + version + `;`
	}
	tests := []struct {
		name, statements, wantErr string
	}{
		{"beta version 2", setVersion("2"), "schema version 2"},
		{"beta version 2 in WAL mode", `PRAGMA journal_mode=WAL;` + setVersion("2"), "schema version 2"},
		{"development version 3 without actors", setVersion("3"), "schema version 3"},
		{"newer version", setVersion("4"), "schema version 4"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			dir := writeDB(t, tt.statements)
			path := filepath.Join(dir, runsFileName)
			before, err := os.ReadFile(path)
			if err != nil {
				t.Fatal(err)
			}

			s := New(dir)
			if err := s.AddRun(sampleRun("a")); err == nil || !strings.Contains(err.Error(), tt.wantErr) {
				t.Fatalf("AddRun error = %v, want it to mention %q", err, tt.wantErr)
			}
			if _, err := s.ChangeToken(t.Context()); err == nil {
				t.Fatal("ChangeToken accepted a refused database")
			}
			if err := s.Close(); err != nil {
				t.Fatal(err)
			}

			after, err := os.ReadFile(path)
			if err != nil {
				t.Fatal(err)
			}
			if !bytes.Equal(before, after) {
				t.Fatal("refused database file was modified")
			}
		})
	}
}

func TestConcurrentOpenMigratesOnce(t *testing.T) {
	for name, statements := range map[string]string{
		"new database":        "",
		"version 1":           v1Schema,
		"version 1 in WAL":    `PRAGMA journal_mode=WAL;` + v1Schema,
		"empty version table": `CREATE TABLE schema_version (version INTEGER NOT NULL);`,
	} {
		t.Run(name, func(t *testing.T) {
			for range 10 {
				dir := writeDB(t, statements)
				stores := make([]*Store, 4)
				var wg sync.WaitGroup
				for i := range stores {
					wg.Go(func() { stores[i] = New(dir) })
				}
				wg.Wait()
				for i, s := range stores {
					if _, err := s.GetAll(); err != nil {
						t.Fatalf("store %d: %v", i, err)
					}
				}
				if got := queryText(t, stores[0].db, `SELECT group_concat(version) FROM schema_version`); got != "3" {
					t.Fatalf("schema version = %s, want 3", got)
				}
				for i, s := range stores {
					if got := queryText(t, s.db, `PRAGMA journal_mode`); got != "wal" {
						t.Fatalf("store %d journal mode = %s, want wal", i, got)
					}
					if err := s.Close(); err != nil {
						t.Fatal(err)
					}
				}
			}
		})
	}
}

// replaceConnection makes the pool drop its connection, as it does after an
// interrupted query, and open another one.
func replaceConnection(t *testing.T, s *Store) {
	t.Helper()
	conn, err := s.db.Conn(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	_ = conn.Raw(func(any) error { return driver.ErrBadConn })
	_ = conn.Close()
}

func TestReplacedConnectionKeepsSettings(t *testing.T) {
	dir := t.TempDir()
	s := New(dir)
	t.Cleanup(func() { _ = s.Close() })
	replaceConnection(t, s)

	if got := queryText(t, s.db, `PRAGMA journal_mode`); got != "wal" {
		t.Fatalf("journal mode = %s, want wal", got)
	}
	if got := queryText(t, s.db, `PRAGMA busy_timeout`); got != "5000" {
		t.Fatalf("busy timeout = %s, want 5000", got)
	}
	if err := s.AddRun(sampleRun("a")); err != nil {
		t.Fatal(err)
	}
	if runs, err := s.GetAll(); err != nil || len(runs) != 1 {
		t.Fatalf("runs = %#v, %v", runs, err)
	}
}

func TestChangeTokenSeesOnlyOtherConnections(t *testing.T) {
	dir := t.TempDir()
	s, other := New(dir), New(dir)
	t.Cleanup(func() { _ = s.Close(); _ = other.Close() })
	token := func() ChangeToken {
		t.Helper()
		got, err := s.ChangeToken(t.Context())
		if err != nil {
			t.Fatal(err)
		}
		return got
	}

	start := token()
	if err := s.AddRun(sampleRun("own")); err != nil {
		t.Fatal(err)
	}
	if got := token(); got != start {
		t.Fatal("the store's own write changed its token")
	}
	if err := other.AddRun(sampleRun("other")); err != nil {
		t.Fatal(err)
	}
	// An own write after the foreign one must not hide it.
	if err := s.AddRun(sampleRun("own-2")); err != nil {
		t.Fatal(err)
	}
	changed := token()
	if changed == start {
		t.Fatal("another store's write did not change the token")
	}
	if token() != changed {
		t.Fatal("the token changed without a write")
	}
	// Neither does a write transaction that changes nothing, so two managers
	// polling the same runs do not wake each other forever.
	if err := other.DeleteRun("missing"); err != nil {
		t.Fatal(err)
	}
	if token() != changed {
		t.Fatal("an empty write changed the token")
	}

	replaceConnection(t, s)
	if token() == changed {
		t.Fatal("a replaced connection kept the token of the old one")
	}
}
