// Package db opens the SQLite database and checks that it is at the schema of version 0024, the last migration (Alembic)
// of the Python backend. The Go backend does not migrate: an empty database gets the schema, a database at 0024 is used
// as it is, anything else is refused.
package db

import (
	"context"
	"database/sql"
	_ "embed"
	"errors"
	"fmt"
	"log/slog"
	"maps"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"

	_ "github.com/mattn/go-sqlite3"

	"github.com/frankandreas/family-budget-dashboard/backend/internal/db/q"
)

// Chunk is the most ids of one query with a list of them (SQLite takes 32766 variables).
const Chunk = 500

// Head is the schema version this backend works on (in the table alembic_version, named by the tool that began it).
const Head = "0024"

// create_0024.sql holds the statements Alembic ran, so a new database has the same schema as an older one.
//
//go:embed create_0024.sql
var createSchema string

// Open opens the database of a URL (sqlite:///relative.db, sqlite:////absolute.db), creating its
// folder. Every connection enforces foreign keys; there is exactly one connection, which serialises all access
// (SQLite allows one writer anyway, and the default rollback journal blocks readers during a write: one handle
// avoids "database is locked" without retries). No WAL. A transaction takes the write lock at its start, waiting for
// another process (a command beside the server): taking it only after a read would fail at once.
func Open(url string) (*sql.DB, error) {
	const prefix = "sqlite:///"
	path, ok := strings.CutPrefix(url, prefix)
	if !ok || path == "" {
		return nil, fmt.Errorf("db: %w", errNotSQLite(url))
	}
	dsn := "file::memory:"
	if path != ":memory:" {
		if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
			return nil, fmt.Errorf("db: %w", err)
		}
		dsn = fileURI(path)
	}
	conn, err := sql.Open("sqlite3", dsn+"?_foreign_keys=on&_busy_timeout=5000&_txlock=immediate")
	if err != nil {
		return nil, fmt.Errorf("db: %w", err)
	}
	conn.SetMaxOpenConns(1)
	if err := conn.Ping(); err != nil {
		conn.Close()
		return nil, fmt.Errorf("db: %w", err)
	}
	return conn, nil
}

// fileURI is the "file:" address of a path. SQLite reads the address as a URI, where "%" starts an escape, "?" the
// options and "#" a fragment: unescaped, "a#b.db" would open another file, a new and empty one.
func fileURI(path string) string {
	return "file:" + uriEscapes.Replace(path)
}

var uriEscapes = strings.NewReplacer("%", "%25", "?", "%3f", "#", "%23")

var schemeOf = regexp.MustCompile(`^([a-z][a-z0-9+.-]*)://`)

// errNotSQLite says what is wrong with DATABASE_URL, with no more of it than its scheme: a URL of another kind of
// database may have a password.
func errNotSQLite(url string) error {
	if strings.HasPrefix(url, "sqlite://") {
		return errors.New("DATABASE_URL names no file after sqlite:///; it must be like sqlite:////app/data/budget.db")
	}
	if scheme := schemeOf.FindStringSubmatch(url); scheme != nil {
		return fmt.Errorf("DATABASE_URL must be the sqlite:/// URL of a file, not this %s:// one", scheme[1])
	}
	return errors.New("DATABASE_URL must be the sqlite:/// URL of a file")
}

// Setup creates the schema in an empty database (and records version 0024) and refuses every other version with an error
// naming what it found. As database_setup.setup, it then logs the rows whose links point nowhere.
func Setup(conn *sql.DB) error {
	var versioned, tables int
	if err := conn.QueryRow(`SELECT
			coalesce(sum(name = 'alembic_version'), 0), count(*)
		FROM sqlite_master WHERE type = 'table' AND name NOT LIKE 'sqlite\_%' ESCAPE '\'`).Scan(&versioned, &tables); err != nil {
		return fmt.Errorf("db: %w", err)
	}
	switch {
	case tables == 0:
		if err := create(conn); err != nil {
			return err
		}
	case versioned == 0:
		return errors.New("db: the database has tables but no alembic_version: not a family budget database, or one of" +
			" before its migrations (start the last Python backend on it first)")
	default:
		versions, err := q.New(conn).AlembicVersion(context.Background())
		if err != nil {
			return fmt.Errorf("db: %w", err)
		}
		if len(versions) != 1 || versions[0] != Head {
			return fmt.Errorf("db: the database is at version %q, this backend needs %s", strings.Join(versions, ","), Head)
		}
	}
	return logBrokenLinks(conn)
}

// logBrokenLinks is database_setup.log_broken_links: rows whose links point nowhere (left by versions before the links
// were enforced); the app runs anyway.
func logBrokenLinks(conn *sql.DB) error {
	rows, err := conn.Query("PRAGMA foreign_key_check")
	if err != nil {
		return fmt.Errorf("db: %w", err)
	}
	defer rows.Close()
	counts := map[string]int{}
	for rows.Next() {
		var table, parent string
		var row sql.NullInt64
		var link int
		if err := rows.Scan(&table, &row, &parent, &link); err != nil {
			return fmt.Errorf("db: %w", err)
		}
		counts[table]++
	}
	if err := rows.Err(); err != nil {
		return fmt.Errorf("db: %w", err)
	}
	for _, table := range slices.Sorted(maps.Keys(counts)) {
		plural := "s"
		if counts[table] == 1 {
			plural = ""
		}
		slog.Warn(fmt.Sprintf("Broken links in the database: %s: %d row%s", table, counts[table], plural))
	}
	return nil
}

func create(conn *sql.DB) error {
	tx, err := conn.Begin()
	if err != nil {
		return fmt.Errorf("db: %w", err)
	}
	defer tx.Rollback()
	if _, err := tx.Exec(createSchema); err != nil {
		return fmt.Errorf("db: creating the schema: %w", err)
	}
	if err := noteBorn(tx); err != nil {
		return fmt.Errorf("db: %w", err)
	}
	queries := q.New(tx)
	if err := queries.RecordVersion(context.Background(), Head); err != nil {
		return fmt.Errorf("db: %w", err)
	}
	return tx.Commit()
}

// InTx runs fn in a transaction: committed when fn returns nil, rolled back when it returns an error or panics (the
// panic goes on). There is one database connection: inside fn use the tx, never the *sql.DB, which would wait for
// the connection the transaction holds. A write must run with a detached context (context.WithoutCancel of the
// request's), so it finishes when the client hangs up instead of being rolled back half way. When ctx ends before the commit, the error is ctx's.
func InTx(ctx context.Context, conn *sql.DB, fn func(tx *q.Queries) error) error {
	tx, err := conn.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	done := false
	defer func() {
		if !done {
			_ = tx.Rollback()
		}
	}()
	if err := fn(q.New(tx)); err != nil {
		return err
	}
	done = true
	err = tx.Commit()
	if errors.Is(err, sql.ErrTxDone) && ctx.Err() != nil {
		// database/sql has rolled back already because ctx ended, and says only that the transaction is over
		return ctx.Err()
	}
	return err
}
