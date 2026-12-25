package db

import (
	"context"
	"database/sql"
	"fmt"
	"math"
	"time"
)

// A new database notes when it was made, in SQLite's user_version: a number in the file's header that is no part of the
// schema and goes along with a backup and a restore. The sweeps of the receipt files need it: a new, empty database
// beside receipts (DATABASE_URL names the wrong file) knows none of them, but what is older than the database can't be
// left over from it. Databases from before have 0 there. It is not the schema's version, which is in alembic_version.

// noteBorn notes that the database is made now.
func noteBorn(tx *sql.Tx) error {
	// user_version has 32 bits, enough until 2038; from then on databases look as if made on its last day
	seconds := min(time.Now().Unix(), math.MaxInt32)
	_, err := tx.Exec(fmt.Sprintf("PRAGMA user_version = %d", seconds))
	return err
}

// Born is when the database was made; the zero time for one from before that was noted.
func Born(ctx context.Context, conn *sql.DB) (time.Time, error) {
	var seconds int64
	if err := conn.QueryRowContext(ctx, "PRAGMA user_version").Scan(&seconds); err != nil {
		return time.Time{}, fmt.Errorf("db: %w", err)
	}
	if seconds <= 0 {
		return time.Time{}, nil
	}
	return time.Unix(seconds, 0), nil
}
