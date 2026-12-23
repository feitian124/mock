// Package testutil builds a tiny in-memory-style fixture database for tests.
package testutil

import (
	"database/sql"
	"path/filepath"
	"testing"

	_ "modernc.org/sqlite"

	"mockaddress/internal/store"
)

// NewStore creates a temporary fixture DB with 5 addresses in CA and NY:
//
//	1  123 N MAIN ST APT 4  LOS ANGELES CA 90001
//	2  456 W 5TH ST         LOS ANGELES CA 90001
//	3  789 ROSE AVE         LOS ANGELES CA 90002 (no ZIP metadata)
//	4   10 BROADWAY         NEW YORK    NY 10001
//	5   20 WALL ST          NEW YORK    NY 10001
func NewStore(t *testing.T) *store.Store {
	t.Helper()
	path := filepath.Join(t.TempDir(), "fixture.sqlite")
	db, err := sql.Open("sqlite", "file:"+filepath.ToSlash(path))
	if err != nil {
		t.Fatalf("open fixture: %v", err)
	}
	stmts := []string{
		`CREATE TABLE addresses (
			id INTEGER PRIMARY KEY,
			number TEXT NOT NULL,
			street TEXT NOT NULL,
			street2 TEXT NOT NULL DEFAULT '',
			city TEXT NOT NULL,
			state TEXT NOT NULL,
			zip TEXT NOT NULL,
			source_id INTEGER NOT NULL
		)`,
		`CREATE TABLE zipcodes (
			zip TEXT PRIMARY KEY,
			city TEXT NOT NULL,
			state TEXT NOT NULL,
			county TEXT NOT NULL DEFAULT '',
			latitude REAL,
			longitude REAL
		) WITHOUT ROWID`,
		`CREATE TABLE state_stats (
			state TEXT PRIMARY KEY,
			count INTEGER NOT NULL,
			min_id INTEGER NOT NULL,
			max_id INTEGER NOT NULL
		) WITHOUT ROWID`,
		`CREATE TABLE meta (key TEXT PRIMARY KEY, value TEXT NOT NULL) WITHOUT ROWID`,
		`INSERT INTO addresses(id, number, street, street2, city, state, zip, source_id) VALUES
			(1, '123', 'N MAIN ST', 'APT 4', 'LOS ANGELES', 'CA', '90001', 11),
			(2, '456', 'W 5TH ST', '', 'LOS ANGELES', 'CA', '90001', 12),
			(3, '789', 'ROSE AVE', '', 'LOS ANGELES', 'CA', '90002', 13),
			(4, '10', 'BROADWAY', '', 'NEW YORK', 'NY', '10001', 14),
			(5, '20', 'WALL ST', '', 'NEW YORK', 'NY', '10001', 15)`,
		`INSERT INTO zipcodes(zip, city, state, county, latitude, longitude) VALUES
			('90001', 'Los Angeles', 'CA', 'Los Angeles County', 33.97, -118.24),
			('10001', 'New York', 'NY', 'New York County', 40.75, -73.99)`,
		`INSERT INTO state_stats(state, count, min_id, max_id) VALUES
			('CA', 3, 1, 3),
			('NY', 2, 4, 5)`,
		`INSERT INTO meta(key, value) VALUES
			('schema_version', '1'),
			('db_version', 'test-1'),
			('addresses', '5'),
			('zipcodes', '2')`,
		`CREATE INDEX idx_addresses_state_city ON addresses(state, city)`,
		`CREATE INDEX idx_addresses_zip ON addresses(zip)`,
	}
	for _, s := range stmts {
		if _, err := db.Exec(s); err != nil {
			db.Close()
			t.Fatalf("fixture exec failed: %v\n%s", err, s)
		}
	}
	if err := db.Close(); err != nil {
		t.Fatalf("close fixture: %v", err)
	}
	st, err := store.Open(path, 8)
	if err != nil {
		t.Fatalf("store.Open: %v", err)
	}
	t.Cleanup(func() { _ = st.Close() })
	return st
}
