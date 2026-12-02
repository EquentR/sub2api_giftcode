package app

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"sub2api-giftcode/backend/internal/db"
	"sub2api-giftcode/backend/internal/models"
	"sub2api-giftcode/backend/internal/sub2api"
)

func TestNextScheduleOccurrenceMonthlyAdaptiveAndTimezones(t *testing.T) {
	// Non-leap year 2026: Jan 31 -> Feb 28 -> Mar 31 -> Apr 30 (UTC+8)
	spec := balanceScheduleSpec{
		ScheduleType:  models.ScheduleTypeMonthly,
		Timezone:      "Asia/Shanghai",
		DayOfMonth:    31,
		TimeOfDay:     "00:00:00",
		IntervalValue: 1,
		Weekday:       1,
	}
	loc, err := time.LoadLocation("Asia/Shanghai")
	require.NoError(t, err)

	after := time.Date(2026, 1, 31, 0, 0, 0, 0, loc).UTC()
	next1, err := nextScheduleOccurrence(spec, after)
	require.NoError(t, err)
	require.Equal(t, time.Date(2026, 2, 28, 0, 0, 0, 0, loc).UTC(), next1)

	next2, err := nextScheduleOccurrence(spec, next1)
	require.NoError(t, err)
	require.Equal(t, time.Date(2026, 3, 31, 0, 0, 0, 0, loc).UTC(), next2)

	next3, err := nextScheduleOccurrence(spec, next2)
	require.NoError(t, err)
	require.Equal(t, time.Date(2026, 4, 30, 0, 0, 0, 0, loc).UTC(), next3)

	// Leap year 2024: Feb has 29 days
	leapAfter := time.Date(2024, 2, 1, 10, 0, 0, 0, loc).UTC()
	leapNext, err := nextScheduleOccurrence(spec, leapAfter)
	require.NoError(t, err)
	require.Equal(t, time.Date(2024, 2, 29, 0, 0, 0, 0, loc).UTC(), leapNext)

	// America/New_York DST check: 08:30:00 in winter (-05) vs summer (-04)
	nyLoc, err := time.LoadLocation("America/New_York")
	require.NoError(t, err)
	nySpec := balanceScheduleSpec{
		ScheduleType:  models.ScheduleTypeMonthly,
		Timezone:      "America/New_York",
		DayOfMonth:    15,
		TimeOfDay:     "08:30:00",
		IntervalValue: 1,
		Weekday:       1,
	}
	nyNextWinter, err := nextScheduleOccurrence(nySpec, time.Date(2026, 2, 1, 0, 0, 0, 0, nyLoc).UTC())
	require.NoError(t, err)
	require.Equal(t, time.Date(2026, 2, 15, 8, 30, 0, 0, nyLoc).UTC(), nyNextWinter)

	nyNextSummer, err := nextScheduleOccurrence(nySpec, time.Date(2026, 4, 1, 0, 0, 0, 0, nyLoc).UTC())
	require.NoError(t, err)
	require.Equal(t, time.Date(2026, 4, 15, 8, 30, 0, 0, nyLoc).UTC(), nyNextSummer)
}

func TestNextScheduleOccurrenceDailyWeeklyAndCron(t *testing.T) {
	loc, err := time.LoadLocation("Asia/Shanghai")
	require.NoError(t, err)

	// Daily every 3 days anchored at 2026-12-01 09:15:30
	dailySpec := balanceScheduleSpec{
		ScheduleType:  models.ScheduleTypeDaily,
		Timezone:      "Asia/Shanghai",
		IntervalValue: 3,
		TimeOfDay:     "09:15:30",
		AnchorDate:    "2026-12-01",
	}
	d1, err := nextScheduleOccurrence(dailySpec, time.Date(2026, 12, 1, 9, 15, 30, 0, loc).UTC())
	require.NoError(t, err)
	require.Equal(t, time.Date(2026, 12, 4, 9, 15, 30, 0, loc).UTC(), d1)

	// Weekly every 2 weeks on Friday (weekday=5), anchored 2026-12-01 (Tuesday)
	weeklySpec := balanceScheduleSpec{
		ScheduleType:  models.ScheduleTypeWeekly,
		Timezone:      "Asia/Shanghai",
		IntervalValue: 2,
		Weekday:       5,
		TimeOfDay:     "18:00:00",
		AnchorDate:    "2026-12-01",
	}
	w1, err := nextScheduleOccurrence(weeklySpec, time.Date(2026, 12, 1, 10, 0, 0, 0, loc).UTC())
	require.NoError(t, err)
	require.Equal(t, time.Date(2026, 12, 4, 18, 0, 0, 0, loc).UTC(), w1)
	w2, err := nextScheduleOccurrence(weeklySpec, w1)
	require.NoError(t, err)
	require.Equal(t, time.Date(2026, 12, 18, 18, 0, 0, 0, loc).UTC(), w2)

	// 6-field second-precision Cron
	cron6 := balanceScheduleSpec{
		ScheduleType: models.ScheduleTypeCron,
		Timezone:     "Asia/Shanghai",
		CronExpr:     "30 0 0 1 * *",
	}
	c6, err := nextScheduleOccurrence(cron6, time.Date(2026, 11, 30, 23, 59, 0, 0, loc).UTC())
	require.NoError(t, err)
	require.Equal(t, time.Date(2026, 12, 1, 0, 0, 30, 0, loc).UTC(), c6)

	// 5-field standard Cron
	cron5 := balanceScheduleSpec{
		ScheduleType: models.ScheduleTypeCron,
		Timezone:     "UTC",
		CronExpr:     "15 2 * * 1",
	}
	c5, err := nextScheduleOccurrence(cron5, time.Date(2026, 12, 1, 0, 0, 0, 0, time.UTC))
	require.NoError(t, err)
	require.Equal(t, time.Date(2026, 12, 7, 2, 15, 0, 0, time.UTC), c5)
}

func TestPreviewBalanceScheduleNextRunsAndValidation(t *testing.T) {
	store, err := db.Open("sqlite", ":memory:")
	require.NoError(t, err)
	t.Cleanup(func() { _ = store.Close() })
	require.NoError(t, store.Migrate(context.Background()))

	svc := New(nil, store, nil, nil)
	svc.nowFunc = func() time.Time {
		return time.Date(2026, 12, 1, 10, 0, 0, 0, time.UTC)
	}

	previews, err := svc.PreviewBalanceScheduleNextRuns(BalanceSchedulePreviewInput{
		ScheduleType: models.ScheduleTypeMonthly,
		Timezone:     "Asia/Shanghai",
		DayOfMonth:   31,
		TimeOfDay:    "23:59:59",
	}, 5)
	require.NoError(t, err)
	require.Len(t, previews, 5)
	require.Equal(t, "2026-12-31 23:59:59", previews[0].FormattedLocal)
	require.Equal(t, "2027-01-31 23:59:59", previews[1].FormattedLocal)
	require.Equal(t, "2027-02-28 23:59:59", previews[2].FormattedLocal)
	require.Equal(t, "星期四", previews[0].Weekday)

	// Invalid timezone rejected
	_, err = svc.PreviewBalanceScheduleNextRuns(BalanceSchedulePreviewInput{
		ScheduleType: models.ScheduleTypeMonthly,
		Timezone:     "Mars/Olympus",
		DayOfMonth:   1,
		TimeOfDay:    "00:00:00",
	}, 5)
	require.True(t, errors.Is(err, ErrBadRequest))

	// Invalid cron rejected
	_, err = svc.PreviewBalanceScheduleNextRuns(BalanceSchedulePreviewInput{
		ScheduleType: models.ScheduleTypeCron,
		Timezone:     "Asia/Shanghai",
		CronExpr:     "bad cron",
	}, 5)
	require.True(t, errors.Is(err, ErrBadRequest))

	// CRON_TZ= rejected so rule timezone is respected
	_, err = svc.PreviewBalanceScheduleNextRuns(BalanceSchedulePreviewInput{
		ScheduleType: models.ScheduleTypeCron,
		Timezone:     "Asia/Shanghai",
		CronExpr:     "CRON_TZ=UTC 0 0 * * *",
	}, 5)
	require.True(t, errors.Is(err, ErrBadRequest))

	// Far-past anchor_date (>292 years ago) works without time.Duration overflow
	farPastDaily := balanceScheduleSpec{
		ScheduleType:  models.ScheduleTypeDaily,
		Timezone:      "UTC",
		IntervalValue: 7,
		TimeOfDay:     "12:00:00",
		AnchorDate:    "1700-01-01",
	}
	farNext, err := nextScheduleOccurrence(farPastDaily, time.Date(2026, 12, 1, 0, 0, 0, 0, time.UTC))
	require.NoError(t, err)
	require.True(t, farNext.After(time.Date(2026, 12, 1, 0, 0, 0, 0, time.UTC)))
}

func TestBalanceScheduleRuleCRUDToggleDeleteAndAudit(t *testing.T) {
	store, err := db.Open("sqlite", ":memory:")
	require.NoError(t, err)
	t.Cleanup(func() { _ = store.Close() })
	require.NoError(t, store.Migrate(context.Background()))

	svc := New(nil, store, nil, nil)
	svc.nowFunc = func() time.Time {
		return time.Date(2026, 12, 1, 10, 0, 0, 0, time.UTC)
	}
	admin := &SessionUser{User: sub2api.User{ID: 1, Email: "admin@example.com", Role: "admin"}, IsAdmin: true}
	ctx := context.Background()

	// Create
	rule, err := svc.CreateBalanceScheduleRule(ctx, admin, BalanceScheduleRuleInput{
		Name:                "月度 200 重置",
		Enabled:             true,
		Mode:                models.BalanceModeResetSet,
		Amount:              200,
		Note:                "月度团队额度",
		ScheduleType:        models.ScheduleTypeMonthly,
		Timezone:            "Asia/Shanghai",
		DayOfMonth:          1,
		TimeOfDay:           "00:00:00",
		TargetScope:         models.TargetScopeAll,
		ExcludeAdmin:        true,
		ExcludeDisabled:     true,
		ExcludedUserIDs:     []int64{99},
		ResetPlatformQuotas: true,
		ResetPlatforms:      []string{"OpenAI", "anthropic"},
	})
	require.NoError(t, err)
	require.Equal(t, "月度 200 重置", rule.Name)
	require.Equal(t, []string{"openai", "anthropic"}, rule.ResetPlatforms)
	require.NotNil(t, rule.NextRunAt)

	// Update
	updated, err := svc.UpdateBalanceScheduleRule(ctx, admin, rule.ID, BalanceScheduleRuleInput{
		Name:            "清空余额规则",
		Enabled:         true,
		Mode:            models.BalanceModeReclaimZero,
		Amount:          999, // normalized to 0 for reclaim_zero
		ScheduleType:    models.ScheduleTypeDaily,
		Timezone:        "Asia/Shanghai",
		IntervalValue:   2,
		TimeOfDay:       "01:02:03",
		AnchorDate:      "2026-12-01",
		TargetScope:     models.TargetScopeSelected,
		SelectedUserIDs: []int64{10, 20},
	})
	require.NoError(t, err)
	require.Equal(t, float64(0), updated.Amount)
	require.Equal(t, []int64{10, 20}, updated.SelectedUserIDs)

	// Toggle off -> next_run_at cleared
	toggled, err := svc.ToggleBalanceScheduleRule(ctx, admin, rule.ID, false)
	require.NoError(t, err)
	require.False(t, toggled.Enabled)
	require.Nil(t, toggled.NextRunAt)

	// List
	rules, err := svc.ListBalanceScheduleRules(ctx)
	require.NoError(t, err)
	require.Len(t, rules, 1)

	// Delete
	require.NoError(t, svc.DeleteBalanceScheduleRule(ctx, admin, rule.ID))
	rules, err = svc.ListBalanceScheduleRules(ctx)
	require.NoError(t, err)
	require.Empty(t, rules)

	// Verify audit logs captured create, update, toggle, delete
	audits, err := svc.ListBalanceMgmtAuditLogs(ctx, BalanceMgmtAuditFilter{
		Category: models.AuditCategoryBalanceSchedule,
	})
	require.NoError(t, err)
	require.Equal(t, int64(4), audits.Total)
}

func TestReconcileBalanceSchedulesSkippedMissedAndOnTimeDedup(t *testing.T) {
	store, err := db.Open("sqlite", ":memory:")
	require.NoError(t, err)
	t.Cleanup(func() { _ = store.Close() })
	require.NoError(t, store.Migrate(context.Background()))

	fakeUpstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/api/v1/admin/users":
			w.Header().Set("Content-Type", "application/json")
			_ = json.NewEncoder(w).Encode(map[string]any{
				"code":    0,
				"message": "success",
				"data": map[string]any{
					"items":     []sub2api.User{},
					"total":     0,
					"page":      1,
					"page_size": 100,
					"pages":     0,
				},
			})
		default:
			http.NotFound(w, r)
		}
	}))
	defer fakeUpstream.Close()

	upstream := sub2api.NewClient(fakeUpstream.URL, "admin-key")
	svc := New(nil, store, upstream, nil)
	ctx := context.Background()
	admin := &SessionUser{User: sub2api.User{ID: 1, Email: "admin@example.com", Role: "admin"}, IsAdmin: true}

	// Create rule at 2026-12-01 00:00:00 UTC+8 (which is 2026-11-30 16:00:00 UTC),
	// with creation clock at 2026-11-30 15:50:00 UTC.
	loc, _ := time.LoadLocation("Asia/Shanghai")
	svc.nowFunc = func() time.Time {
		return time.Date(2026, 11, 30, 15, 50, 0, 0, time.UTC)
	}
	rule1, err := svc.CreateBalanceScheduleRule(ctx, admin, BalanceScheduleRuleInput{
		Name:         "Missed Rule",
		Enabled:      true,
		Mode:         models.BalanceModeAdd,
		Amount:       10,
		ScheduleType: models.ScheduleTypeMonthly,
		Timezone:     "Asia/Shanghai",
		DayOfMonth:   1,
		TimeOfDay:    "00:00:00",
		TargetScope:  models.TargetScopeAll,
	})
	require.NoError(t, err)
	require.Equal(t, time.Date(2026, 12, 1, 0, 0, 0, 0, loc).UTC(), *rule1.NextRunAt)

	// Second rule due at 2026-12-01 00:10:00 UTC+8 (16:10:00 UTC)
	rule2, err := svc.CreateBalanceScheduleRule(ctx, admin, BalanceScheduleRuleInput{
		Name:         "OnTime Rule",
		Enabled:      true,
		Mode:         models.BalanceModeAdd,
		Amount:       25,
		ScheduleType: models.ScheduleTypeMonthly,
		Timezone:     "Asia/Shanghai",
		DayOfMonth:   1,
		TimeOfDay:    "00:10:00",
		TargetScope:  models.TargetScopeAll,
	})
	require.NoError(t, err)

	// Advance clock to 2026-12-01 00:12:00 UTC+8 (16:12:00 UTC):
	// rule1 is 12m overdue (>5m grace -> skipped_missed), rule2 is 2m overdue (<=5m grace -> runs).
	svc.nowFunc = func() time.Time {
		return time.Date(2026, 12, 1, 0, 12, 0, 0, loc).UTC()
	}
	require.NoError(t, svc.ReconcileBalanceSchedules(ctx))

	// Check rule1 skipped_missed
	got1, err := svc.GetBalanceScheduleRule(ctx, rule1.ID)
	require.NoError(t, err)
	require.Equal(t, models.BalanceRunStatusSkippedMissed, got1.LastRunStatus)
	require.Equal(t, time.Date(2027, 1, 1, 0, 0, 0, 0, loc).UTC(), *got1.NextRunAt)

	// Check rule2 executed once
	got2, err := svc.GetBalanceScheduleRule(ctx, rule2.ID)
	require.NoError(t, err)
	require.Equal(t, models.BalanceRunStatusCompleted, got2.LastRunStatus)
	require.Equal(t, time.Date(2027, 1, 1, 0, 10, 0, 0, loc).UTC(), *got2.NextRunAt)

	// Calling ReconcileBalanceSchedules again does not create duplicate runs.
	require.NoError(t, svc.ReconcileBalanceSchedules(ctx))
	var runCount int
	require.NoError(t, store.DB.QueryRowContext(ctx, `SELECT COUNT(1) FROM balance_operation_runs`).Scan(&runCount))
	require.Equal(t, 2, runCount)
}
