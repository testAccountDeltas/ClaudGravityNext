package toolsig

import (
	"database/sql"
	"fmt"
	"path/filepath"
	"testing"

	_ "modernc.org/sqlite"
)

// TestClosePersistence_WaitsForInFlightWrites proves AUDIT_DEEP_2026-12-07.md
// round 2, finding #5: persistSet fires its INSERT in an unawaited goroutine,
// so ClosePersistence closing persistDB immediately after could race it and
// silently drop the final write with a "sql: database is closed" error.
// Repeated across many fresh db files to make the race reliably observable
// instead of timing-dependent on a single run.
func TestClosePersistence_WaitsForInFlightWrites(t *testing.T) {
	dir := t.TempDir()
	for i := 0; i < 200; i++ {
		path := filepath.Join(dir, fmt.Sprintf("sig-%d.db", i))
		if err := InitPersistence(path); err != nil {
			t.Fatal(err)
		}
		key := fmt.Sprintf("k-%d", i)
		persistSet(key, "sig-value", "fam-value")
		ClosePersistence()

		db, err := sql.Open("sqlite", path+"?_pragma=busy_timeout(5000)")
		if err != nil {
			t.Fatal(err)
		}
		var sig, fam string
		err = db.QueryRow("SELECT signature, family FROM thought_signatures WHERE key = ?", key).Scan(&sig, &fam)
		_ = db.Close()
		if err != nil {
			t.Fatalf("iteration %d: write lost after ClosePersistence: %v", i, err)
		}
		if sig != "sig-value" || fam != "fam-value" {
			t.Fatalf("iteration %d: got signature=%q family=%q", i, sig, fam)
		}
	}
}
