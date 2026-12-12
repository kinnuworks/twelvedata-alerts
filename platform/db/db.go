// Package db opens the engine's SQLite database and keeps its schema current.
package db

import (
	"context"
	"database/sql"
	"fmt"
	"os"
	"path/filepath"

	_ "modernc.org/sqlite" // the pure-Go SQLite driver
)

// Open opens (creating if needed) the database at path, in WAL mode, which survives a kill -9
// without losing a committed transaction.
func Open(ctx context.Context, path string) (*sql.DB, error) {
	if dir := filepath.Dir(path); dir != "." {
		if err := os.MkdirAll(dir, 0o755); err != nil {
			return nil, fmt.Errorf("create data dir: %w", err)
		}
	}
	dsn := "file:" + path + "?_pragma=journal_mode(WAL)&_pragma=synchronous(NORMAL)&_pragma=busy_timeout(10000)&_pragma=foreign_keys(ON)&_txlock=immediate"
	d, err := sql.Open("sqlite", dsn)
	if err != nil {
		return nil, err
	}
	// One writer at a time is how SQLite works; a single connection also keeps WAL readers simple.
	d.SetMaxOpenConns(1)
	if err := d.PingContext(ctx); err != nil {
		return nil, fmt.Errorf("open %s: %w", path, err)
	}
	for _, stmt := range schema {
		if _, err := d.ExecContext(ctx, stmt); err != nil {
			return nil, fmt.Errorf("migrate: %w", err)
		}
	}
	return d, nil
}

var schema = []string{
	`CREATE TABLE IF NOT EXISTS rules (
		id TEXT PRIMARY KEY,
		user_id TEXT NOT NULL,
		name TEXT NOT NULL,
		symbols TEXT NOT NULL,
		condition TEXT NOT NULL,
		mode TEXT NOT NULL,
		created_at INTEGER NOT NULL,
		tick_seq INTEGER NOT NULL DEFAULT 0
	)`,
	`CREATE INDEX IF NOT EXISTS rules_user ON rules(user_id, created_at)`,
	`CREATE TABLE IF NOT EXISTS rule_state (
		rule_id TEXT NOT NULL REFERENCES rules(id) ON DELETE CASCADE,
		symbol TEXT NOT NULL,
		state TEXT NOT NULL,
		PRIMARY KEY (rule_id, symbol)
	)`,
	`CREATE TABLE IF NOT EXISTS alerts (
		id TEXT PRIMARY KEY,
		user_id TEXT NOT NULL,
		rule_id TEXT NOT NULL,
		symbol TEXT NOT NULL,
		event_key TEXT NOT NULL,
		triggered_at INTEGER NOT NULL,
		detected_at INTEGER NOT NULL,
		vals TEXT NOT NULL,
		UNIQUE (rule_id, symbol, event_key)
	)`,
	`CREATE INDEX IF NOT EXISTS alerts_user ON alerts(user_id, detected_at)`,
	`CREATE TABLE IF NOT EXISTS eval_ticks (
		seq INTEGER PRIMARY KEY AUTOINCREMENT,
		symbol TEXT NOT NULL,
		price REAL NOT NULL,
		ts INTEGER NOT NULL
	)`,
	// The news items each rule has handled on a symbol ("" marks the rule's baseline).
	`CREATE TABLE IF NOT EXISTS news_handled (
		rule_id TEXT NOT NULL REFERENCES rules(id) ON DELETE CASCADE,
		symbol TEXT NOT NULL,
		item_id TEXT NOT NULL,
		PRIMARY KEY (rule_id, symbol, item_id)
	)`,
	// Until 12 Dec 2026 handled items were kept per symbol (news_seen). They move to each news rule
	// that had handled news on that symbol, so the upgrade fires nothing twice; then the old table
	// goes. On a database that never had it, these three statements do nothing.
	`CREATE TABLE IF NOT EXISTS news_seen (symbol TEXT NOT NULL, item_id TEXT NOT NULL, PRIMARY KEY (symbol, item_id))`,
	`INSERT OR IGNORE INTO news_handled (rule_id, symbol, item_id)
		SELECT rs.rule_id, s.symbol, s.item_id FROM news_seen s
		JOIN rule_state rs ON rs.symbol = s.symbol
		JOIN rules r ON r.id = rs.rule_id AND r.mode = 'news'`,
	`DROP TABLE news_seen`,
}

// Boot records one more start of the engine and returns how many starts there have been.
func Boot(ctx context.Context, db *sql.DB) (int64, error) {
	if _, err := db.ExecContext(ctx, `CREATE TABLE IF NOT EXISTS meta (k TEXT PRIMARY KEY, v INTEGER NOT NULL)`); err != nil {
		return 0, err
	}
	var n int64
	err := db.QueryRowContext(ctx, `INSERT INTO meta (k, v) VALUES ('boots', 1)
		ON CONFLICT (k) DO UPDATE SET v = v + 1 RETURNING v`).Scan(&n)
	return n, err
}
