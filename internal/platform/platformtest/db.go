// Package platformtest is the single test fixture for every package that
// needs a real SQLite database: a fresh temporary file per test, closed on
// cleanup. It is a test-only import, so production binaries never link
// testing (plan v13 E13). Not a junk-drawer: it holds exactly one helper.
package platformtest

import (
	"path/filepath"
	"testing"

	"goga/internal/platform"
)

// OpenDB opens a fresh temporary database for one test and closes it on
// cleanup.
func OpenDB(t *testing.T) *platform.DB {
	t.Helper()
	db, err := platform.Open(platform.Config{Path: filepath.Join(t.TempDir(), "goga.db")})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { db.Close() })
	return db
}

// OpenCountingDB is OpenDB with statement counting on: db.QueryCount()
// reports how many statements ran (plan v16 K3).
func OpenCountingDB(t *testing.T) *platform.DB {
	t.Helper()
	db, err := platform.Open(platform.Config{
		Path:         filepath.Join(t.TempDir(), "goga.db"),
		CountQueries: true,
	})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { db.Close() })
	return db
}
