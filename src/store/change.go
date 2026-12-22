package store

import (
	"context"
	"database/sql"
)

// ChangeToken identifies the database state seen by the store. Two different
// tokens mean another connection may have committed in between; the store's own
// writes do not change it. SQLite's data_version is only comparable within one
// connection, so the token also carries the connection it was read from: when
// the pool replaces it, the token differs rather than hiding a change.
type ChangeToken struct {
	conn    any
	version int64
}

// ChangeToken reads the current token without scanning any table.
func (s *Store) ChangeToken(ctx context.Context) (ChangeToken, error) {
	if err := s.errIfBroken(); err != nil {
		return ChangeToken{}, err
	}
	conn, err := s.db.Conn(ctx)
	if err != nil {
		return ChangeToken{}, err
	}
	defer func() { _ = conn.Close() }()
	return readChangeToken(ctx, conn)
}

func readChangeToken(ctx context.Context, conn *sql.Conn) (ChangeToken, error) {
	var token ChangeToken
	if err := conn.Raw(func(driverConn any) error {
		token.conn = driverConn
		return nil
	}); err != nil {
		return ChangeToken{}, err
	}
	if err := conn.QueryRowContext(ctx, `PRAGMA data_version`).Scan(&token.version); err != nil {
		return ChangeToken{}, err
	}
	return token, nil
}
