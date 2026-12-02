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
	}

	for _, index := range expectedIndexes {
		var name string
		err := store.DB.QueryRowContext(ctx, `SELECT name FROM sqlite_master WHERE type = 'index' AND name = ?`, index).Scan(&name)
		require.NoError(t, err, "expected index %s to exist", index)
		require.Equal(t, index, name)
	}
}
