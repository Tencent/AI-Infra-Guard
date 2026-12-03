package database

import (
	"os"
	"testing"

	"github.com/stretchr/testify/require"
)

// TestInitMigratesPreRescanSessions simulates a database created before the
// rescan columns existed. AutoMigrate must add parent_session_id/rescan_kind
// without breaking existing rows, and old rows must stay visible because the
// list filter treats NULL rescan_kind as a normal task.
func TestInitMigratesPreRescanSessions(t *testing.T) {
	f, err := os.CreateTemp("", "aig-migrate-*.db")
	require.NoError(t, err)
	path := f.Name()
	f.Close()
	defer os.Remove(path)

	db, err := InitDB(NewConfig(path))
	require.NoError(t, err)
	sqlDB, err := db.DB()
	require.NoError(t, err)
	defer sqlDB.Close()

	// Pre-PR schema: no parent_session_id / rescan_kind columns.
	require.NoError(t, db.Exec(`CREATE TABLE sessions (
		id text PRIMARY KEY,
		username text NOT NULL,
		title text,
		task_type text NOT NULL,
		content text NOT NULL,
		params json,
		attachments json,
		status text NOT NULL DEFAULT 'todo',
		assigned_agent text,
		contry_iso_code text,
		started_at integer,
		completed_at integer,
		created_at integer NOT NULL,
		updated_at integer NOT NULL,
		share numeric NOT NULL DEFAULT false
	)`).Error)
	require.NoError(t, db.Exec(`INSERT INTO sessions (id, username, task_type, content, status, created_at, updated_at)
		VALUES ('old1', 'alice', 'AI-Infra-Scan', 'x', 'done', 1, 1)`).Error)

	ts := NewTaskStore(db)
	require.NoError(t, ts.Init())

	// A row explicitly carrying NULL (how some pre-migration rows surface) must
	// also stay visible: the filter only hides an explicit 'reverify'.
	require.NoError(t, db.Exec(`INSERT INTO sessions (id, username, task_type, content, status, created_at, updated_at, rescan_kind)
		VALUES ('old2', 'alice', 'AI-Infra-Scan', 'x', 'done', 2, 2, NULL)`).Error)

	sessions, err := ts.GetUserSessions("alice")
	require.NoError(t, err)
	require.Len(t, sessions, 2)
	kinds := map[string]string{}
	for _, s := range sessions {
		kinds[s.ID] = s.RescanKind
	}
	// Existing rows are backfilled with the column default (or stay NULL); either
	// way they must not be mistaken for a hidden re-verify task.
	require.Contains(t, kinds, "old1")
	require.Contains(t, kinds, "old2")
	require.NotEqual(t, "reverify", kinds["old1"])
	require.NotEqual(t, "reverify", kinds["old2"])

	// The new columns are readable and old rows are not treated as derived tasks.
	sourceID, conclusion, claimed, err := ts.ConcludeReverify("old1", nil)
	require.NoError(t, err)
	require.False(t, claimed)
	require.Empty(t, sourceID)
	require.Nil(t, conclusion)
}
