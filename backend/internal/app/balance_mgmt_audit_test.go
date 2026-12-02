package app

import (
	"context"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"sub2api-giftcode/backend/internal/db"
	"sub2api-giftcode/backend/internal/models"
)

func TestBalanceMgmtAuditLogRecordAndQuery(t *testing.T) {
	store, err := db.Open("sqlite", ":memory:")
	require.NoError(t, err)
	t.Cleanup(func() { _ = store.Close() })
	require.NoError(t, store.Migrate(context.Background()))

	svc := New(nil, store, nil, nil)
	base := time.Date(2026, 12, 1, 10, 0, 0, 0, time.UTC)
	times := []time.Time{
		base,
		base.Add(1 * time.Hour),
		base.Add(2 * time.Hour),
	}
	idx := 0
	svc.nowFunc = func() time.Time {
		t := times[idx]
		if idx < len(times)-1 {
			idx++
		}
		return t
	}

	ctx := context.Background()
	require.NoError(t, svc.RecordBalanceMgmtAuditLog(ctx, BalanceMgmtAuditInput{
		Category:    models.AuditCategoryBalanceSchedule,
		Action:      "create_rule",
		ActorType:   models.AuditActorAdmin,
		ActorID:     1,
		ActorLabel:  "admin@example.com",
		TargetType:  "balance_schedule_rule",
		TargetID:    "10",
		TargetLabel: "Monthly Team Reset",
		Summary:     "Created monthly balance schedule",
		AfterJSON:   `{"amount":200}`,
		Status:      models.AuditStatusSuccess,
		ClientIP:    "10.0.0.1",
	}))
	require.NoError(t, svc.RecordBalanceMgmtAuditLog(ctx, BalanceMgmtAuditInput{
		Category:    models.AuditCategoryPlatformQuota,
		Action:      "batch_set",
		ActorType:   models.AuditActorAdmin,
		ActorID:     1,
		ActorLabel:  "admin@example.com",
		TargetType:  "platform_quota_batch",
		TargetID:    "22",
		TargetLabel: "openai",
		Summary:     "Updated OpenAI daily limit to 50",
		BeforeJSON:  `{"daily":10}`,
		AfterJSON:   `{"daily":50}`,
		Status:      models.AuditStatusPartialSuccess,
		ClientIP:    "10.0.0.2",
	}))
	require.NoError(t, svc.RecordBalanceMgmtAuditLog(ctx, BalanceMgmtAuditInput{
		Category:     models.AuditCategoryOARecharge,
		Action:       "oa_recharge",
		ActorType:    models.AuditActorOASecret,
		ActorID:      3,
		ActorLabel:   "oa-prod",
		TargetType:   "user",
		TargetID:     "42",
		TargetLabel:  "alice@example.com",
		Summary:      "OA recharge failed",
		Status:       models.AuditStatusFailed,
		ErrorMessage: "upstream timeout",
		ClientIP:     "10.0.0.3",
	}))

	// Unfiltered paginated query returns newest first.
	res, err := svc.ListBalanceMgmtAuditLogs(ctx, BalanceMgmtAuditFilter{Page: 1, PageSize: 2})
	require.NoError(t, err)
	require.Equal(t, int64(3), res.Total)
	require.Equal(t, 2, res.Pages)
	require.Len(t, res.Items, 2)
	require.Equal(t, "oa_recharge", res.Items[0].Action)
	require.Equal(t, "batch_set", res.Items[1].Action)

	// Filter by category + status + search.
	res, err = svc.ListBalanceMgmtAuditLogs(ctx, BalanceMgmtAuditFilter{
		Category: models.AuditCategoryPlatformQuota,
		Status:   models.AuditStatusPartialSuccess,
		Search:   "OpenAI",
	})
	require.NoError(t, err)
	require.Equal(t, int64(1), res.Total)
	require.Len(t, res.Items, 1)
	require.Equal(t, `{"daily":10}`, res.Items[0].BeforeJSON)
	require.Equal(t, `{"daily":50}`, res.Items[0].AfterJSON)

	// Filter by actor + time range.
	startAt := base.Add(30 * time.Minute)
	endAt := base.Add(90 * time.Minute)
	res, err = svc.ListBalanceMgmtAuditLogs(ctx, BalanceMgmtAuditFilter{
		Actor:   "admin@example.com",
		StartAt: &startAt,
		EndAt:   &endAt,
	})
	require.NoError(t, err)
	require.Equal(t, int64(1), res.Total)
	require.Equal(t, "batch_set", res.Items[0].Action)
}
