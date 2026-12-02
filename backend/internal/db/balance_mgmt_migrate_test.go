package db

import (
	"context"
	"testing"

	"github.com/stretchr/testify/require"
)

func TestMigrateCreatesBalanceMgmtAndOATablesIdempotently(t *testing.T) {
	store, err := Open("sqlite", ":memory:")
	require.NoError(t, err)
	t.Cleanup(func() { _ = store.Close() })

	ctx := context.Background()
	require.NoError(t, store.Migrate(ctx))
	// Verify second migration run is completely idempotent.
	require.NoError(t, store.Migrate(ctx))

	expectedTables := []string{
		"balance_schedule_rules",
		"balance_operation_runs",
		"balance_operation_run_details",
		"platform_quota_batches",
		"platform_quota_batch_details",
		"platform_quota_schedule_rules",
		"oa_app_secrets",
		"oa_balance_recharges",
		"oa_api_call_logs",
		"balance_mgmt_audit_logs",
	}

	for _, table := range expectedTables {
		var name string
		err := store.DB.QueryRowContext(ctx, `SELECT name FROM sqlite_master WHERE type = 'table' AND name = ?`, table).Scan(&name)
		require.NoError(t, err, "expected table %s to exist", table)
		require.Equal(t, table, name)
	}

	expectedIndexes := []string{
		"idx_balance_schedule_rules_enabled_next",
		"idx_balance_operation_runs_created",
		"idx_balance_operation_runs_rule",
		"idx_balance_operation_run_details_run",
		"idx_platform_quota_batches_created",
		"idx_platform_quota_batch_details_batch",
		"idx_oa_app_secrets_status",
		"idx_oa_recharges_user_month_status",
		"idx_oa_recharges_created_at",
		"idx_oa_api_call_logs_created",
		"idx_oa_api_call_logs_secret",
		"idx_bm_audit_category_created",
		"idx_bm_audit_created",
		"idx_balance_runs_client_req",
		"idx_balance_runs_retry_client_req",
		"idx_balance_runs_status_created",
		"idx_platform_quota_batches_client_req",
		"idx_platform_quota_batches_status_created",
	}

	for _, index := range expectedIndexes {
		var name string
		err := store.DB.QueryRowContext(ctx, `SELECT name FROM sqlite_master WHERE type = 'index' AND name = ?`, index).Scan(&name)
		require.NoError(t, err, "expected index %s to exist", index)
		require.Equal(t, index, name)
	}
}

func TestMigrateUpgradesLegacyBalanceRunsAndQuotaBatchesPreservingDetailsFK(t *testing.T) {
	store, err := Open("sqlite", ":memory:")
	require.NoError(t, err)
	t.Cleanup(func() { _ = store.Close() })

	ctx := context.Background()
	// Seed legacy versions of balance_operation_runs and platform_quota_batches (without 'pending' or client_request_id).
	for _, stmt := range []string{
		`CREATE TABLE balance_operation_runs (
  id INTEGER PRIMARY KEY AUTOINCREMENT,
  run_key TEXT NOT NULL UNIQUE,
  rule_id INTEGER NULL,
  rule_name_snapshot TEXT NOT NULL DEFAULT '',
  trigger_type TEXT NOT NULL CHECK (trigger_type IN ('scheduled', 'manual_rule', 'manual_adhoc')),
  mode TEXT NOT NULL CHECK (mode IN ('reset_set', 'add', 'reclaim_zero')),
  amount REAL NOT NULL DEFAULT 0,
  note TEXT NOT NULL DEFAULT '',
  reset_platform_quotas INTEGER NOT NULL DEFAULT 0,
  reset_platforms_json TEXT NOT NULL DEFAULT '[]',
  target_config_json TEXT NOT NULL DEFAULT '{}',
  operator_upstream_user_id INTEGER NOT NULL DEFAULT 0,
  operator_email TEXT NOT NULL DEFAULT '',
  status TEXT NOT NULL CHECK (status IN ('running', 'completed', 'completed_with_failures', 'failed', 'skipped_missed')),
  total_users INTEGER NOT NULL DEFAULT 0,
  matched_users INTEGER NOT NULL DEFAULT 0,
  succeeded_users INTEGER NOT NULL DEFAULT 0,
  failed_users INTEGER NOT NULL DEFAULT 0,
  skipped_users INTEGER NOT NULL DEFAULT 0,
  total_reclaimed_amount REAL NOT NULL DEFAULT 0,
  total_granted_amount REAL NOT NULL DEFAULT 0,
  error_message TEXT NOT NULL DEFAULT '',
  scheduled_at TEXT NULL,
  started_at TEXT NOT NULL,
  completed_at TEXT NULL,
  created_at TEXT NOT NULL
)`,
		`CREATE TABLE balance_operation_run_details (
  id INTEGER PRIMARY KEY AUTOINCREMENT,
  run_id INTEGER NOT NULL REFERENCES balance_operation_runs(id) ON DELETE CASCADE,
  detail_key TEXT NOT NULL UNIQUE,
  upstream_user_id INTEGER NOT NULL,
  email TEXT NOT NULL DEFAULT '',
  username TEXT NOT NULL DEFAULT '',
  user_role TEXT NOT NULL DEFAULT '',
  user_status TEXT NOT NULL DEFAULT '',
  before_balance REAL NOT NULL DEFAULT 0,
  after_balance REAL NOT NULL DEFAULT 0,
  reclaimed_amount REAL NOT NULL DEFAULT 0,
  granted_amount REAL NOT NULL DEFAULT 0,
  balance_status TEXT NOT NULL CHECK (balance_status IN ('success', 'failed', 'skipped')),
  balance_error TEXT NOT NULL DEFAULT '',
  quota_reset_status TEXT NOT NULL CHECK (quota_reset_status IN ('not_requested', 'success', 'failed', 'skipped')),
  quota_reset_detail_json TEXT NOT NULL DEFAULT '[]',
  quota_reset_error TEXT NOT NULL DEFAULT '',
  status TEXT NOT NULL CHECK (status IN ('success', 'failed', 'skipped')),
  upstream_reference_json TEXT NOT NULL DEFAULT '{}',
  created_at TEXT NOT NULL,
  updated_at TEXT NOT NULL
)`,
		`CREATE TABLE platform_quota_batches (
  id INTEGER PRIMARY KEY AUTOINCREMENT,
  batch_key TEXT NOT NULL UNIQUE,
  action_type TEXT NOT NULL CHECK (action_type IN ('set_limits', 'reset_windows')),
  request_json TEXT NOT NULL DEFAULT '{}',
  operator_upstream_user_id INTEGER NOT NULL DEFAULT 0,
  operator_email TEXT NOT NULL DEFAULT '',
  status TEXT NOT NULL CHECK (status IN ('running', 'completed', 'completed_with_failures', 'failed')),
  total_users INTEGER NOT NULL DEFAULT 0,
  matched_users INTEGER NOT NULL DEFAULT 0,
  succeeded_users INTEGER NOT NULL DEFAULT 0,
  failed_users INTEGER NOT NULL DEFAULT 0,
  skipped_users INTEGER NOT NULL DEFAULT 0,
  error_message TEXT NOT NULL DEFAULT '',
  created_at TEXT NOT NULL,
  completed_at TEXT NULL
)`,
		`CREATE TABLE platform_quota_batch_details (
  id INTEGER PRIMARY KEY AUTOINCREMENT,
  batch_id INTEGER NOT NULL REFERENCES platform_quota_batches(id) ON DELETE CASCADE,
  detail_key TEXT NOT NULL UNIQUE,
  upstream_user_id INTEGER NOT NULL,
  email TEXT NOT NULL DEFAULT '',
  username TEXT NOT NULL DEFAULT '',
  status TEXT NOT NULL CHECK (status IN ('success', 'failed', 'skipped')),
  before_quotas_json TEXT NOT NULL DEFAULT '[]',
  after_quotas_json TEXT NOT NULL DEFAULT '[]',
  result_detail_json TEXT NOT NULL DEFAULT '[]',
  error_message TEXT NOT NULL DEFAULT '',
  created_at TEXT NOT NULL
)`,
		`INSERT INTO balance_operation_runs (id, run_key, trigger_type, mode, amount, status, started_at, created_at) VALUES (10, 'legacy-run', 'manual_adhoc', 'add', 50, 'completed', '2026-12-01T00:00:00Z', '2026-12-01T00:00:00Z')`,
		`INSERT INTO balance_operation_run_details (run_id, detail_key, upstream_user_id, balance_status, quota_reset_status, status, created_at, updated_at) VALUES (10, 'legacy-run:2', 2, 'success', 'not_requested', 'success', '2026-12-01T00:00:00Z', '2026-12-01T00:00:00Z')`,
		`INSERT INTO platform_quota_batches (id, batch_key, action_type, status, created_at) VALUES (20, 'legacy-pq', 'set_limits', 'completed', '2026-12-01T00:00:00Z')`,
		`INSERT INTO platform_quota_batch_details (batch_id, detail_key, upstream_user_id, status, created_at) VALUES (20, 'legacy-pq:2', 2, 'success', '2026-12-01T00:00:00Z')`,
	} {
		_, err := store.DB.ExecContext(ctx, stmt)
		require.NoError(t, err)
	}

	require.NoError(t, store.Migrate(ctx))
	require.NoError(t, store.Migrate(ctx))

	// Existing rows and details preserved
	var detailCount, pqDetailCount int
	require.NoError(t, store.DB.QueryRowContext(ctx, `SELECT COUNT(1) FROM balance_operation_run_details WHERE run_id = 10`).Scan(&detailCount))
	require.NoError(t, store.DB.QueryRowContext(ctx, `SELECT COUNT(1) FROM platform_quota_batch_details WHERE batch_id = 20`).Scan(&pqDetailCount))
	require.Equal(t, 1, detailCount)
	require.Equal(t, 1, pqDetailCount)

	// New 'pending' status & retry_failed pending_action now permitted
	_, err = store.DB.ExecContext(ctx, `INSERT INTO balance_operation_runs (run_key, client_request_id, trigger_type, pending_action, mode, status, started_at, created_at) VALUES ('pending-run', 'req-1', 'manual_adhoc', 'retry_failed', 'add', 'pending', '2026-12-02T00:00:00Z', '2026-12-02T00:00:00Z')`)
	require.NoError(t, err)
	_, err = store.DB.ExecContext(ctx, `INSERT INTO platform_quota_batches (batch_key, client_request_id, action_type, status, created_at) VALUES ('pending-pq', 'req-2', 'reset_windows', 'pending', '2026-12-02T00:00:00Z')`)
	require.NoError(t, err)
	_, err = store.DB.ExecContext(ctx, `INSERT INTO platform_quota_batches (batch_key, client_request_id, trigger_type, fill_missing, action_type, status, created_at) VALUES ('sched-pq', 'req-3', 'scheduled', 1, 'set_limits', 'pending', '2026-12-02T00:00:00Z')`)
	require.NoError(t, err)
	_, err = store.DB.ExecContext(ctx, `INSERT INTO platform_quota_schedule_rules (id, enabled, patches_json, interval_hours, timezone, created_at, updated_at) VALUES (1, 1, '[]', 1, 'Asia/Shanghai', '2026-12-02T00:00:00Z', '2026-12-02T00:00:00Z')`)
	require.NoError(t, err)
	_, err = store.DB.ExecContext(ctx, `INSERT INTO platform_quota_schedule_rules (id, enabled, patches_json, interval_hours, timezone, created_at, updated_at) VALUES (2, 1, '[]', 1, 'Asia/Shanghai', '2026-12-02T00:00:00Z', '2026-12-02T00:00:00Z')`)
	require.Error(t, err)
}
