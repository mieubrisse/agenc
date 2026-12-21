package database

import (
	"database/sql"
	"encoding/json"

	"github.com/mieubrisse/stacktrace"
)

// SQL migration statements
const (
	createMissionsTableSQL             = `CREATE TABLE IF NOT EXISTS missions (id TEXT PRIMARY KEY, prompt TEXT NOT NULL DEFAULT '', status TEXT NOT NULL DEFAULT 'active', created_at TEXT NOT NULL, updated_at TEXT NOT NULL);`
	dropMissionDescriptionsTableSQL    = `DROP TABLE IF EXISTS mission_descriptions;`
	addGitRepoColumnSQL                = `ALTER TABLE missions ADD COLUMN git_repo TEXT NOT NULL DEFAULT '';`
	addLastHeartbeatColumnSQL          = `ALTER TABLE missions ADD COLUMN last_heartbeat TEXT;`
	addShortIDColumnSQL                = `ALTER TABLE missions ADD COLUMN short_id TEXT NOT NULL DEFAULT '';`
	backfillShortIDSQL                 = `UPDATE missions SET short_id = SUBSTR(id, 1, 8) WHERE short_id = '';`
	createShortIDIndexSQL              = `CREATE INDEX IF NOT EXISTS idx_missions_short_id ON missions(short_id);`
	addSessionNameColumnSQL            = `ALTER TABLE missions ADD COLUMN session_name TEXT NOT NULL DEFAULT '';`
	addSessionNameUpdatedAtColumnSQL   = `ALTER TABLE missions ADD COLUMN session_name_updated_at TEXT;`
	addCronIDColumnSQL                 = `ALTER TABLE missions ADD COLUMN cron_id TEXT;`
	addCronNameColumnSQL               = `ALTER TABLE missions ADD COLUMN cron_name TEXT;`
	addConfigCommitColumnSQL           = `ALTER TABLE missions ADD COLUMN config_commit TEXT;`
	addTmuxPaneColumnSQL               = `ALTER TABLE missions ADD COLUMN tmux_pane TEXT;`
	addPromptCountColumnSQL            = `ALTER TABLE missions ADD COLUMN prompt_count INTEGER NOT NULL DEFAULT 0;`
	addLastSummaryPromptCountColumnSQL = `ALTER TABLE missions ADD COLUMN last_summary_prompt_count INTEGER NOT NULL DEFAULT 0;`
	addAISummaryColumnSQL              = `ALTER TABLE missions ADD COLUMN ai_summary TEXT NOT NULL DEFAULT '';`
	addTmuxWindowTitleColumnSQL        = `ALTER TABLE missions ADD COLUMN tmux_window_title TEXT NOT NULL DEFAULT '';`
	clearTmuxWindowTitleColumnSQL      = `UPDATE missions SET tmux_window_title = '' WHERE tmux_window_title != '';`
	addLastUserPromptAtColumnSQL       = `ALTER TABLE missions ADD COLUMN last_user_prompt_at TEXT;`
	addSourceColumnSQL                 = `ALTER TABLE missions ADD COLUMN source TEXT;`
	addSourceIDColumnSQL               = `ALTER TABLE missions ADD COLUMN source_id TEXT;`
	addSourceMetadataColumnSQL         = `ALTER TABLE missions ADD COLUMN source_metadata TEXT;`
	addClaudePassthroughArgsColumnSQL  = `ALTER TABLE missions ADD COLUMN claude_passthrough_args TEXT;`
	addClaudeEnvColumnSQL              = `ALTER TABLE missions ADD COLUMN claude_env TEXT;`
	addUnattendedColumnSQL             = `ALTER TABLE missions ADD COLUMN unattended INTEGER;`

	createSessionsTableSQL = `CREATE TABLE IF NOT EXISTS sessions (
	id TEXT PRIMARY KEY,
	mission_id TEXT NOT NULL,
	custom_title TEXT NOT NULL DEFAULT '',
	auto_summary TEXT NOT NULL DEFAULT '',
	last_scanned_offset INTEGER NOT NULL DEFAULT 0,
	created_at TEXT NOT NULL,
	updated_at TEXT NOT NULL,
	FOREIGN KEY (mission_id) REFERENCES missions(id) ON DELETE CASCADE
);`
	createSessionsMissionIDIndexSQL = `CREATE INDEX IF NOT EXISTS idx_sessions_mission_id ON sessions(mission_id);`

	addAgencCustomTitleColumnSQL = `ALTER TABLE sessions ADD COLUMN agenc_custom_title TEXT NOT NULL DEFAULT '';`

	addSessionShortIDColumnSQL   = `ALTER TABLE sessions ADD COLUMN short_id TEXT NOT NULL DEFAULT '';`
	backfillSessionShortIDSQL    = `UPDATE sessions SET short_id = SUBSTR(id, 1, 8) WHERE short_id = '';`
	createSessionShortIDIndexSQL = `CREATE INDEX IF NOT EXISTS idx_sessions_short_id ON sessions(short_id);`

	cleanOrphanedSessionsSQL = `DELETE FROM sessions WHERE mission_id NOT IN (SELECT id FROM missions);`

	createMissionSearchIndexSQL = `CREATE VIRTUAL TABLE IF NOT EXISTS mission_search_index USING fts5(
	mission_id UNINDEXED,
	session_id UNINDEXED,
	content,
	tokenize='porter unicode61'
);`

	addKnownFileSizeColumnSQL     = `ALTER TABLE sessions ADD COLUMN known_file_size INTEGER;`
	addLastIndexedOffsetColumnSQL = `ALTER TABLE sessions ADD COLUMN last_indexed_offset INTEGER NOT NULL DEFAULT 0;`

	createNotificationsTableSQL = `CREATE TABLE IF NOT EXISTS notifications (
	id              TEXT    PRIMARY KEY,
	kind            TEXT    NOT NULL,
	source_repo     TEXT,
	title           TEXT    NOT NULL,
	body_markdown   TEXT    NOT NULL,
	created_at      TEXT    NOT NULL,
	read_at         TEXT
);`
	createNotificationsUnreadIndexSQL = `CREATE INDEX IF NOT EXISTS idx_notifications_unread ON notifications(read_at) WHERE read_at IS NULL;`

	addNotificationsMissionIDColumnSQL = `ALTER TABLE notifications ADD COLUMN mission_id TEXT;`

	createCronMonitorStateTableSQL = `CREATE TABLE IF NOT EXISTS cron_monitor_state (
	cron_id            TEXT    PRIMARY KEY,
	first_seen_at      TEXT    NOT NULL,
	quiet_notified_at  TEXT
);`

	createWriteableCopyPausesTableSQL = `CREATE TABLE IF NOT EXISTS writeable_copy_pauses (
	repo_name              TEXT    PRIMARY KEY,
	paused_at              TEXT    NOT NULL,
	paused_reason          TEXT    NOT NULL,
	local_head_at_pause    TEXT    NOT NULL,
	notification_id        TEXT    NOT NULL REFERENCES notifications(id)
);`
)

// stripTmuxPanePercentSQL removes the leading "%" from tmux_pane values that
// were stored with the $TMUX_PANE format (%42) rather than the canonical
// number-only format (42) used by tmux's #{pane_id} format variable.
// REPLACE is idempotent — values already without "%" are unaffected.
const stripTmuxPanePercentSQL = `UPDATE missions SET tmux_pane = REPLACE(tmux_pane, '%', '') WHERE tmux_pane IS NOT NULL;`

// getColumnNames returns a set of column names present in the missions table.
func getColumnNames(conn *sql.DB) (map[string]bool, error) {
	rows, err := conn.Query("PRAGMA table_info(missions)")
	if err != nil {
		return nil, stacktrace.Propagate(err, "failed to read missions table info")
	}
	defer rows.Close()

	columns := make(map[string]bool)
	for rows.Next() {
		var cid int
		var name, colType string
		var notNull int
		var dfltValue sql.NullString
		var pk int
		if err := rows.Scan(&cid, &name, &colType, &notNull, &dfltValue, &pk); err != nil {
			return nil, stacktrace.Propagate(err, "failed to scan table_info row")
		}
		columns[name] = true
	}
	if err := rows.Err(); err != nil {
		return nil, stacktrace.Propagate(err, "error iterating table_info rows")
	}
	return columns, nil
}

// migrateWorktreeSourceToGitRepo ensures the missions table has a git_repo
// column. Handles three states idempotently:
//   - Neither column exists (new DB): adds git_repo
//   - worktree_source exists (old DB): renames it to git_repo
//   - git_repo already exists (already migrated): no-op
func migrateWorktreeSourceToGitRepo(conn *sql.DB) error {
	columns, err := getColumnNames(conn)
	if err != nil {
		return err
	}

	switch {
	case columns["git_repo"]:
		return nil // already migrated
	case columns["worktree_source"]:
		_, err := conn.Exec("ALTER TABLE missions RENAME COLUMN worktree_source TO git_repo")
		return err
	default:
		_, err := conn.Exec(addGitRepoColumnSQL)
		return err
	}
}

// migrateAddLastHeartbeat idempotently adds the last_heartbeat column.
func migrateAddLastHeartbeat(conn *sql.DB) error {
	columns, err := getColumnNames(conn)
	if err != nil {
		return err
	}

	if columns["last_heartbeat"] {
		return nil
	}

	_, err = conn.Exec(addLastHeartbeatColumnSQL)
	return err
}

// migrateAddShortID idempotently adds the short_id column, backfills it from
// existing IDs, and creates an index.
func migrateAddShortID(conn *sql.DB) error {
	columns, err := getColumnNames(conn)
	if err != nil {
		return err
	}

	if columns["short_id"] {
		return nil
	}

	if _, err := conn.Exec(addShortIDColumnSQL); err != nil {
		return stacktrace.Propagate(err, "failed to add short_id column")
	}
	if _, err := conn.Exec(backfillShortIDSQL); err != nil {
		return stacktrace.Propagate(err, "failed to backfill short_id column")
	}
	if _, err := conn.Exec(createShortIDIndexSQL); err != nil {
		return stacktrace.Propagate(err, "failed to create short_id index")
	}
	return nil
}

// migrateAddSessionName idempotently adds the session_name and
// session_name_updated_at columns for caching resolved session names.
func migrateAddSessionName(conn *sql.DB) error {
	columns, err := getColumnNames(conn)
	if err != nil {
		return err
	}

	if !columns["session_name"] {
		if _, err := conn.Exec(addSessionNameColumnSQL); err != nil {
			return stacktrace.Propagate(err, "failed to add session_name column")
		}
	}

	if !columns["session_name_updated_at"] {
		if _, err := conn.Exec(addSessionNameUpdatedAtColumnSQL); err != nil {
			return stacktrace.Propagate(err, "failed to add session_name_updated_at column")
		}
	}

	return nil
}

// migrateAddCronColumns idempotently adds the cron_id and cron_name columns
// for tracking cron-spawned missions.
func migrateAddCronColumns(conn *sql.DB) error {
	columns, err := getColumnNames(conn)
	if err != nil {
		return err
	}

	if !columns["cron_id"] {
		if _, err := conn.Exec(addCronIDColumnSQL); err != nil {
			return stacktrace.Propagate(err, "failed to add cron_id column")
		}
	}

	if !columns["cron_name"] {
		if _, err := conn.Exec(addCronNameColumnSQL); err != nil {
			return stacktrace.Propagate(err, "failed to add cron_name column")
		}
	}

	return nil
}

// migrateAddConfigCommit idempotently adds the config_commit column
// for tracking which config source commit was used when the mission was created.
func migrateAddConfigCommit(conn *sql.DB) error {
	columns, err := getColumnNames(conn)
	if err != nil {
		return err
	}

	if columns["config_commit"] {
		return nil
	}

	_, err = conn.Exec(addConfigCommitColumnSQL)
	return err
}

// migrateAddTmuxPane idempotently adds the tmux_pane column for tracking
// which tmux pane a mission's wrapper is running in.
func migrateAddTmuxPane(conn *sql.DB) error {
	columns, err := getColumnNames(conn)
	if err != nil {
		return err
	}

	if columns["tmux_pane"] {
		return nil
	}

	_, err = conn.Exec(addTmuxPaneColumnSQL)
	return err
}

// migrateAddAISummary idempotently adds the prompt_count,
// last_summary_prompt_count, and ai_summary columns for server-driven
// AI mission summarization.
func migrateAddAISummary(conn *sql.DB) error {
	columns, err := getColumnNames(conn)
	if err != nil {
		return err
	}

	if !columns["prompt_count"] {
		if _, err := conn.Exec(addPromptCountColumnSQL); err != nil {
			return stacktrace.Propagate(err, "failed to add prompt_count column")
		}
	}

	if !columns["last_summary_prompt_count"] {
		if _, err := conn.Exec(addLastSummaryPromptCountColumnSQL); err != nil {
			return stacktrace.Propagate(err, "failed to add last_summary_prompt_count column")
		}
	}

	if !columns["ai_summary"] {
		if _, err := conn.Exec(addAISummaryColumnSQL); err != nil {
			return stacktrace.Propagate(err, "failed to add ai_summary column")
		}
	}

	return nil
}

// migrateAddQueryIndices idempotently adds database indices to improve query
// performance for common operations: activity-based sorting, tmux pane lookup,
// cron job lookups, and summary eligibility checks.
func migrateAddQueryIndices(conn *sql.DB) error {
	indices := []string{
		"CREATE INDEX IF NOT EXISTS idx_missions_activity ON missions(last_heartbeat DESC)",
		"CREATE INDEX IF NOT EXISTS idx_missions_tmux_pane ON missions(tmux_pane) WHERE tmux_pane IS NOT NULL",
		"CREATE INDEX IF NOT EXISTS idx_missions_cron_name ON missions(cron_name) WHERE cron_name IS NOT NULL",
	}

	for _, indexSQL := range indices {
		if _, err := conn.Exec(indexSQL); err != nil {
			return stacktrace.Propagate(err, "failed to create index")
		}
	}

	return nil
}

// migrateDropAgentTemplate idempotently drops the agent_template column
// from the missions table. Agent templates have been removed from AgenC.
func migrateDropAgentTemplate(conn *sql.DB) error {
	columns, err := getColumnNames(conn)
	if err != nil {
		return err
	}

	if !columns["agent_template"] {
		return nil
	}

	_, err = conn.Exec("ALTER TABLE missions DROP COLUMN agent_template")
	return err
}

// migrateAddTmuxWindowTitle idempotently adds the tmux_window_title column
// for tracking what title AgenC last set on the tmux window tab.
func migrateAddTmuxWindowTitle(conn *sql.DB) error {
	columns, err := getColumnNames(conn)
	if err != nil {
		return err
	}

	if columns["tmux_window_title"] {
		return nil
	}

	_, err = conn.Exec(addTmuxWindowTitleColumnSQL)
	return err
}

// migrateClearTmuxWindowTitle blanks out all tmux_window_title values.
// This column is being retired; clearing it ensures no stale data remains
// while the column still exists in the schema.
func migrateClearTmuxWindowTitle(conn *sql.DB) error {
	_, err := conn.Exec(clearTmuxWindowTitleColumnSQL)
	return err
}

// migrateDropLastActive idempotently drops the last_active column and
// recreates the activity index to cover only last_heartbeat.
func migrateDropLastActive(conn *sql.DB) error {
	columns, err := getColumnNames(conn)
	if err != nil {
		return err
	}

	if !columns["last_active"] {
		return nil
	}

	// Drop the index first — SQLite refuses to drop a column that is
	// referenced by an existing index.
	if _, err := conn.Exec("DROP INDEX IF EXISTS idx_missions_activity"); err != nil {
		return stacktrace.Propagate(err, "failed to drop old activity index")
	}

	if _, err := conn.Exec("ALTER TABLE missions DROP COLUMN last_active"); err != nil {
		return stacktrace.Propagate(err, "failed to drop last_active column")
	}

	if _, err := conn.Exec("CREATE INDEX IF NOT EXISTS idx_missions_activity ON missions(last_heartbeat DESC)"); err != nil {
		return stacktrace.Propagate(err, "failed to create new activity index")
	}

	return nil
}

// migrateAddAgencCustomTitle idempotently adds the agenc_custom_title column
// to the sessions table for user-set window titles via the CLI.
func migrateAddAgencCustomTitle(conn *sql.DB) error {
	rows, err := conn.Query("PRAGMA table_info(sessions)")
	if err != nil {
		return stacktrace.Propagate(err, "failed to read sessions table info")
	}
	defer rows.Close()

	columns := make(map[string]bool)
	for rows.Next() {
		var cid int
		var name, colType string
		var notNull int
		var dfltValue sql.NullString
		var pk int
		if err := rows.Scan(&cid, &name, &colType, &notNull, &dfltValue, &pk); err != nil {
			return stacktrace.Propagate(err, "failed to scan table_info row")
		}
		columns[name] = true
	}
	if err := rows.Err(); err != nil {
		return stacktrace.Propagate(err, "error iterating table_info rows")
	}

	if columns["agenc_custom_title"] {
		return nil
	}

	_, err = conn.Exec(addAgencCustomTitleColumnSQL)
	return err
}

// migrateCreateSessionsTable idempotently creates the sessions table and its
// mission_id index for tracking per-session metadata from JSONL files.
func migrateCreateSessionsTable(conn *sql.DB) error {
	if _, err := conn.Exec(createSessionsTableSQL); err != nil {
		return stacktrace.Propagate(err, "failed to create sessions table")
	}
	if _, err := conn.Exec(createSessionsMissionIDIndexSQL); err != nil {
		return stacktrace.Propagate(err, "failed to create sessions mission_id index")
	}
	return nil
}

// migrateAddSessionShortID idempotently adds the short_id column to the
// sessions table, backfills it from existing IDs, and creates an index.
func migrateAddSessionShortID(conn *sql.DB) error {
	columns, err := getSessionColumnNames(conn)
	if err != nil {
		return err
	}

	if columns["short_id"] {
		return nil
	}

	if _, err := conn.Exec(addSessionShortIDColumnSQL); err != nil {
		return stacktrace.Propagate(err, "failed to add short_id column to sessions")
	}
	if _, err := conn.Exec(backfillSessionShortIDSQL); err != nil {
		return stacktrace.Propagate(err, "failed to backfill sessions short_id column")
	}
	if _, err := conn.Exec(createSessionShortIDIndexSQL); err != nil {
		return stacktrace.Propagate(err, "failed to create sessions short_id index")
	}
	return nil
}

// migrateCleanOrphanedSessions removes sessions whose mission_id does not
// reference an existing mission. These orphans could accumulate from periods
// when foreign key constraints were not enforced.
func migrateCleanOrphanedSessions(conn *sql.DB) error {
	_, err := conn.Exec(cleanOrphanedSessionsSQL)
	return err
}

// migrateAddLastUserPromptAt idempotently adds the last_user_prompt_at column.
func migrateAddLastUserPromptAt(conn *sql.DB) error {
	columns, err := getColumnNames(conn)
	if err != nil {
		return err
	}

	if columns["last_user_prompt_at"] {
		return nil
	}

	_, err = conn.Exec(addLastUserPromptAtColumnSQL)
	return err
}

// migrateAddSourceColumns idempotently adds the source, source_id, and
// source_metadata columns for generic mission origin tracking.
func migrateAddSourceColumns(conn *sql.DB) error {
	columns, err := getColumnNames(conn)
	if err != nil {
		return err
	}

	if !columns["source"] {
		if _, err := conn.Exec(addSourceColumnSQL); err != nil {
			return stacktrace.Propagate(err, "failed to add source column")
		}
	}

	if !columns["source_id"] {
		if _, err := conn.Exec(addSourceIDColumnSQL); err != nil {
			return stacktrace.Propagate(err, "failed to add source_id column")
		}
	}

	if !columns["source_metadata"] {
		if _, err := conn.Exec(addSourceMetadataColumnSQL); err != nil {
			return stacktrace.Propagate(err, "failed to add source_metadata column")
		}
	}

	// Migrate existing cron data to source columns
	_, err = conn.Exec(`UPDATE missions SET source = 'cron', source_id = cron_id, source_metadata = json_object('cron_name', cron_name) WHERE cron_id IS NOT NULL AND source IS NULL`)
	if err != nil {
		return stacktrace.Propagate(err, "failed to migrate cron data to source columns")
	}

	// Create composite index for efficient source-based lookups
	_, err = conn.Exec(`CREATE INDEX IF NOT EXISTS idx_missions_source ON missions(source, source_id, created_at DESC)`)
	if err != nil {
		return stacktrace.Propagate(err, "failed to create source index")
	}

	return nil
}

// getSessionColumnNames returns a set of column names present in the sessions table.
func getSessionColumnNames(conn *sql.DB) (map[string]bool, error) {
	rows, err := conn.Query("PRAGMA table_info(sessions)")
	if err != nil {
		return nil, stacktrace.Propagate(err, "failed to read sessions table info")
	}
	defer rows.Close()

	columns := make(map[string]bool)
	for rows.Next() {
		var cid int
		var name, colType string
		var notNull int
		var dfltValue sql.NullString
		var pk int
		if err := rows.Scan(&cid, &name, &colType, &notNull, &dfltValue, &pk); err != nil {
			return nil, stacktrace.Propagate(err, "failed to scan table_info row")
		}
		columns[name] = true
	}
	if err := rows.Err(); err != nil {
		return nil, stacktrace.Propagate(err, "error iterating table_info rows")
	}
	return columns, nil
}

// migrateSearchIndex idempotently creates the FTS5 virtual table for full-text
// mission search, renames last_scanned_offset to last_custom_title_scan_offset
// (via the intermediate last_title_update_offset), and adds the
// known_file_size, last_indexed_offset, and last_auto_summary_scan_offset
// columns for the session processing pipeline.
func migrateSearchIndex(conn *sql.DB) error {
	// Create FTS5 table. Virtual tables don't appear in PRAGMA table_info,
	// so check sqlite_master directly.
	var count int
	err := conn.QueryRow("SELECT COUNT(*) FROM sqlite_master WHERE type='table' AND name='mission_search_index'").Scan(&count)
	if err != nil {
		return stacktrace.Propagate(err, "failed to check for mission_search_index table")
	}
	if count == 0 {
		if _, err := conn.Exec(createMissionSearchIndexSQL); err != nil {
			return stacktrace.Propagate(err, "failed to create mission_search_index table")
		}
	}

	columns, err := getSessionColumnNames(conn)
	if err != nil {
		return err
	}

	// Rename last_scanned_offset → last_title_update_offset
	if columns["last_scanned_offset"] && !columns["last_title_update_offset"] {
		if _, err := conn.Exec("ALTER TABLE sessions RENAME COLUMN last_scanned_offset TO last_title_update_offset"); err != nil {
			return stacktrace.Propagate(err, "failed to rename last_scanned_offset to last_title_update_offset")
		}
	}

	// Re-read columns after rename
	columns, err = getSessionColumnNames(conn)
	if err != nil {
		return err
	}

	// Add known_file_size column (nullable, NULL = never checked)
	if !columns["known_file_size"] {
		if _, err := conn.Exec(addKnownFileSizeColumnSQL); err != nil {
			return stacktrace.Propagate(err, "failed to add known_file_size column")
		}
	}

	// Add last_indexed_offset column
	if !columns["last_indexed_offset"] {
		if _, err := conn.Exec(addLastIndexedOffsetColumnSQL); err != nil {
			return stacktrace.Propagate(err, "failed to add last_indexed_offset column")
		}
	}

	// Rename last_title_update_offset → last_custom_title_scan_offset.
	// The custom-title scan and auto-summary scan now have independent offsets
	// (see runCustomTitleLoop / runAutoSummaryLoop) so the original name is no
	// longer accurate.
	columns, err = getSessionColumnNames(conn)
	if err != nil {
		return err
	}
	if columns["last_title_update_offset"] && !columns["last_custom_title_scan_offset"] {
		if _, err := conn.Exec("ALTER TABLE sessions RENAME COLUMN last_title_update_offset TO last_custom_title_scan_offset"); err != nil {
			return stacktrace.Propagate(err, "failed to rename last_title_update_offset to last_custom_title_scan_offset")
		}
	}

	// Add last_auto_summary_scan_offset column. Default 0 means existing rows
	// with empty auto_summary are naturally re-scanned (and re-summarized) by
	// the new auto-summary loop; rows that already have a non-empty
	// auto_summary are filtered out by the loop's WHERE clause.
	columns, err = getSessionColumnNames(conn)
	if err != nil {
		return err
	}
	if !columns["last_auto_summary_scan_offset"] {
		if _, err := conn.Exec("ALTER TABLE sessions ADD COLUMN last_auto_summary_scan_offset INTEGER NOT NULL DEFAULT 0"); err != nil {
			return stacktrace.Propagate(err, "failed to add last_auto_summary_scan_offset column")
		}
	}

	return nil
}

// migrateCreateNotificationsTable idempotently creates the notifications
// table and its unread index. Notifications are append-only — the only
// mutation is setting read_at.
func migrateCreateNotificationsTable(conn *sql.DB) error {
	if _, err := conn.Exec(createNotificationsTableSQL); err != nil {
		return stacktrace.Propagate(err, "failed to create notifications table")
	}
	if _, err := conn.Exec(createNotificationsUnreadIndexSQL); err != nil {
		return stacktrace.Propagate(err, "failed to create notifications unread index")
	}
	return nil
}

// migrateAddNotificationsMissionID idempotently adds the mission_id column to
// the notifications table. The column is nullable: notifications without an
// associated mission (e.g. writeable_copy.conflict) leave it NULL, while
// cron-triggered notifications populate it so the picker can attach to the
// linked mission on ENTER.
func migrateAddNotificationsMissionID(conn *sql.DB) error {
	rows, err := conn.Query("PRAGMA table_info(notifications)")
	if err != nil {
		return stacktrace.Propagate(err, "failed to read notifications table info")
	}
	defer rows.Close()

	hasColumn := false
	for rows.Next() {
		var cid int
		var name, colType string
		var notNull int
		var dfltValue sql.NullString
		var pk int
		if err := rows.Scan(&cid, &name, &colType, &notNull, &dfltValue, &pk); err != nil {
			return stacktrace.Propagate(err, "failed to scan notifications table_info row")
		}
		if name == "mission_id" {
			hasColumn = true
		}
	}
	if err := rows.Err(); err != nil {
		return stacktrace.Propagate(err, "error iterating notifications table_info rows")
	}

	if hasColumn {
		return nil
	}

	if _, err := conn.Exec(addNotificationsMissionIDColumnSQL); err != nil {
		return stacktrace.Propagate(err, "failed to add mission_id column to notifications")
	}
	return nil
}

// migrateCreateWriteableCopyPausesTable idempotently creates the
// writeable_copy_pauses table. A row exists only while a writeable copy's
// sync loop has an unresolved failure it has already notified about; rows are
// deleted once a tick reconciles the copy fully.
func migrateCreateWriteableCopyPausesTable(conn *sql.DB) error {
	if _, err := conn.Exec(createWriteableCopyPausesTableSQL); err != nil {
		return stacktrace.Propagate(err, "failed to create writeable_copy_pauses table")
	}
	return nil
}

// migrateCreateCronMonitorStateTable idempotently creates the
// cron_monitor_state table, which holds the cron monitor's memory between
// cycles: when each cron was first seen, and whether the user has already been
// told it went quiet. A row exists for every cron the monitor currently watches
// and is deleted when the cron is removed or disabled.
func migrateCreateCronMonitorStateTable(conn *sql.DB) error {
	if _, err := conn.Exec(createCronMonitorStateTableSQL); err != nil {
		return stacktrace.Propagate(err, "failed to create cron_monitor_state table")
	}
	return nil
}

// migrateAddCronMissedFireColumns idempotently adds the two columns the cron
// health loop needs to notice a single scheduled firing that never launched:
//
//   - last_launch_at is the loop's own record of the most recent scheduled
//     launch it has seen. Missions are not a durable record of that, because
//     the nightly mission prune deletes them, so a launch is copied here the
//     first cycle it is visible.
//   - missed_fire_checked_through is the latest scheduled fire time the loop
//     has already judged. Every fire is judged once, which is what keeps one
//     missed firing to one notification. NULL means the loop has not started
//     watching this cron's firings yet; it is set to the current time on the
//     first cycle, so fires from before this column existed are never judged
//     against a launch record that was never kept.
func migrateAddCronMissedFireColumns(conn *sql.DB) error {
	rows, err := conn.Query("PRAGMA table_info(cron_monitor_state)")
	if err != nil {
		return stacktrace.Propagate(err, "failed to read cron_monitor_state table info")
	}
	columns := make(map[string]bool)
	for rows.Next() {
		var cid int
		var name, colType string
		var notNull int
		var dfltValue sql.NullString
		var pk int
		if err := rows.Scan(&cid, &name, &colType, &notNull, &dfltValue, &pk); err != nil {
			rows.Close()
			return stacktrace.Propagate(err, "failed to scan cron_monitor_state table_info row")
		}
		columns[name] = true
	}
	if err := rows.Err(); err != nil {
		rows.Close()
		return stacktrace.Propagate(err, "error iterating cron_monitor_state table_info rows")
	}
	rows.Close()

	for _, column := range []string{"last_launch_at", "missed_fire_checked_through"} {
		if columns[column] {
			continue
		}
		if _, err := conn.Exec("ALTER TABLE cron_monitor_state ADD COLUMN " + column + " TEXT"); err != nil {
			return stacktrace.Propagate(err, "failed to add column '%v' to cron_monitor_state", column)
		}
	}
	return nil
}

// migrateAddClaudePassthroughArgs idempotently adds the
// claude_passthrough_args column, which holds a JSON array of the verbatim
// Claude CLI argv a caller passed to `agenc mission new` after the `--`
// separator. An array rather than an object because order is meaningful and the
// same flag may legitimately repeat, which is exactly what the keyed
// claude_args column cannot express.
func migrateAddClaudePassthroughArgs(conn *sql.DB) error {
	columns, err := getColumnNames(conn)
	if err != nil {
		return err
	}

	if columns["claude_passthrough_args"] {
		return nil
	}

	_, err = conn.Exec(addClaudePassthroughArgsColumnSQL)
	return err
}

// legacyKeyedClaudeArgFlag maps one key of the retired claude_args JSON object
// to the Claude CLI flag it stood for.
type legacyKeyedClaudeArgFlag struct {
	key  string
	flag string
}

// legacyKeyedClaudeArgFlags is the retired claude_args allowlist, frozen here
// because the fold migration must reproduce exactly what the old spawn path
// emitted. Order is load-bearing: it is the order the old code put the flags
// on Claude's command line (model, then effort), ahead of the passthrough
// args. Nothing outside this migration may use it — AgenC no longer knows what
// a model or an effort is.
var legacyKeyedClaudeArgFlags = []legacyKeyedClaudeArgFlag{
	{key: "model", flag: "--model"},
	{key: "effort", flag: "--effort"},
}

// migrateFoldClaudeArgsIntoPassthroughArgs retires the claude_args column. A
// mission used to carry its Claude flags in two places: claude_args, a JSON
// object allowing only {"model", "effort"}, and claude_passthrough_args, an
// ordered argv array. Each row's claude_args object is rendered as argv and
// prepended to its claude_passthrough_args array, which reproduces the order
// the old spawn path emitted them in, and then the column is dropped.
//
// Idempotent: it does nothing once claude_args is gone. It runs in one
// transaction, so a failure part-way leaves both columns as they were.
//
// Keys outside the allowlist, and empty values, are dropped: the old spawn path
// dropped them too, so dropping them here keeps every mission's flags the same.
func migrateFoldClaudeArgsIntoPassthroughArgs(conn *sql.DB) error {
	columns, err := getColumnNames(conn)
	if err != nil {
		return err
	}
	if !columns["claude_args"] {
		return nil
	}

	tx, err := conn.Begin()
	if err != nil {
		return stacktrace.Propagate(err, "failed to begin the claude_args fold transaction")
	}
	shouldRollback := true
	defer func() {
		if shouldRollback {
			_ = tx.Rollback()
		}
	}()

	foldedArgsByMissionID, err := computeFoldedClaudeArgs(tx)
	if err != nil {
		return err
	}
	for missionID, foldedArgs := range foldedArgsByMissionID {
		if err := storeFoldedClaudeArgs(tx, missionID, foldedArgs); err != nil {
			return err
		}
	}

	if _, err := tx.Exec("ALTER TABLE missions DROP COLUMN claude_args"); err != nil {
		return stacktrace.Propagate(err, "failed to drop the claude_args column")
	}
	if err := tx.Commit(); err != nil {
		return stacktrace.Propagate(err, "failed to commit the claude_args fold")
	}
	shouldRollback = false
	return nil
}

// computeFoldedClaudeArgs reads every mission that still has claude_args and
// returns, by mission ID, the single ordered argv it should carry from now on.
// Rows are fully read before any is written, so no update runs under an open
// cursor.
func computeFoldedClaudeArgs(tx *sql.Tx) (map[string][]string, error) {
	rows, err := tx.Query("SELECT id, claude_args, claude_passthrough_args FROM missions WHERE claude_args IS NOT NULL AND claude_args != ''")
	if err != nil {
		return nil, stacktrace.Propagate(err, "failed to read missions with claude_args")
	}
	defer rows.Close()

	foldedArgsByMissionID := map[string][]string{}
	for rows.Next() {
		var missionID, storedKeyedArgs string
		var storedPassthroughArgs sql.NullString
		if err := rows.Scan(&missionID, &storedKeyedArgs, &storedPassthroughArgs); err != nil {
			return nil, stacktrace.Propagate(err, "failed to scan a mission with claude_args")
		}

		var keyedArgs map[string]string
		if err := json.Unmarshal([]byte(storedKeyedArgs), &keyedArgs); err != nil {
			return nil, stacktrace.Propagate(err, "failed to parse claude_args '%v' of mission '%v'", storedKeyedArgs, missionID)
		}
		passthroughArgs, err := unmarshalClaudePassthroughArgs(storedPassthroughArgs)
		if err != nil {
			return nil, stacktrace.Propagate(err, "failed to parse claude_passthrough_args of mission '%v'", missionID)
		}

		foldedArgsByMissionID[missionID] = append(renderLegacyKeyedClaudeArgs(keyedArgs), passthroughArgs...)
	}
	if err := rows.Err(); err != nil {
		return nil, stacktrace.Propagate(err, "failed iterating missions with claude_args")
	}
	return foldedArgsByMissionID, nil
}

// renderLegacyKeyedClaudeArgs renders a claude_args object as argv in
// legacyKeyedClaudeArgFlags order.
func renderLegacyKeyedClaudeArgs(keyedArgs map[string]string) []string {
	var argv []string
	for _, legacyFlag := range legacyKeyedClaudeArgFlags {
		value, found := keyedArgs[legacyFlag.key]
		if !found || value == "" {
			continue
		}
		argv = append(argv, legacyFlag.flag, value)
	}
	return argv
}

// storeFoldedClaudeArgs writes one mission's folded argv. An empty result (a
// claude_args object holding nothing the old spawn path would emit) stores
// NULL, the same "no args" representation CreateMission uses.
func storeFoldedClaudeArgs(tx *sql.Tx, missionID string, foldedArgs []string) error {
	foldedArgsJSON, err := marshalClaudePassthroughArgs(foldedArgs)
	if err != nil {
		return stacktrace.Propagate(err, "failed to serialize folded Claude args '%v' of mission '%v'", foldedArgs, missionID)
	}
	if _, err := tx.Exec("UPDATE missions SET claude_passthrough_args = ? WHERE id = ?", foldedArgsJSON, missionID); err != nil {
		return stacktrace.Propagate(err, "failed to store folded Claude args of mission '%v'", missionID)
	}
	return nil
}

// migrateAddClaudeEnv idempotently adds the claude_env column, which holds a
// JSON object of the environment variables a caller attached to a mission with
// `agenc mission new --env`. An object rather than an array because a process
// environment holds one value per name, so a name can appear only once — the
// opposite of claude_passthrough_args, where order matters and a flag may
// legitimately repeat.
func migrateAddClaudeEnv(conn *sql.DB) error {
	columns, err := getColumnNames(conn)
	if err != nil {
		return err
	}

	if columns["claude_env"] {
		return nil
	}

	_, err = conn.Exec(addClaudeEnvColumnSQL)
	return err
}

// migrateAddUnattended idempotently adds the unattended column, which records
// whether nobody is expected to be at the mission's terminal: 1 for a cron or
// headless mission, 0 for one a person started. Nullable, with no backfill, so
// rows created before this migration stay NULL and IsUnattended falls back to
// the mission's source for them.
func migrateAddUnattended(conn *sql.DB) error {
	columns, err := getColumnNames(conn)
	if err != nil {
		return err
	}

	if columns["unattended"] {
		return nil
	}

	_, err = conn.Exec(addUnattendedColumnSQL)
	return err
}
