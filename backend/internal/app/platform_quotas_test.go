package app

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"sub2api-giftcode/backend/internal/db"
	"sub2api-giftcode/backend/internal/models"
	"sub2api-giftcode/backend/internal/sub2api"
)

type mockQuotaSub2API struct {
	mu         sync.Mutex
	users      []sub2api.User
	quotas     map[int64][]sub2api.PlatformQuota
	resetCalls []string
}

func (m *mockQuotaSub2API) handler() http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		m.mu.Lock()
		defer m.mu.Unlock()

		switch {
		case r.Method == http.MethodGet && r.URL.Path == "/api/v1/admin/users":
			writeJSONEnvelope(w, http.StatusOK, map[string]any{
				"items":     m.users,
				"total":     len(m.users),
				"page":      1,
				"page_size": 100,
				"pages":     1,
			})
		case r.Method == http.MethodGet && strings.HasSuffix(r.URL.Path, "/platform-quotas"):
			var id int64
			_, _ = fmt.Sscanf(r.URL.Path, "/api/v1/admin/users/%d/platform-quotas", &id)
			writeJSONEnvelope(w, http.StatusOK, map[string]any{
				"platform_quotas": m.quotas[id],
			})
		case r.Method == http.MethodPut && strings.HasSuffix(r.URL.Path, "/platform-quotas"):
			var id int64
			_, _ = fmt.Sscanf(r.URL.Path, "/api/v1/admin/users/%d/platform-quotas", &id)
			raw, _ := io.ReadAll(r.Body)
			var body struct {
				Quotas []sub2api.PlatformQuotaInput `json:"quotas"`
			}
			_ = json.Unmarshal(raw, &body)
			updated := make([]sub2api.PlatformQuota, 0, len(body.Quotas))
			for _, q := range body.Quotas {
				updated = append(updated, sub2api.PlatformQuota{
					Platform:        q.Platform,
					DailyLimitUSD:   q.DailyLimitUSD,
					WeeklyLimitUSD:  q.WeeklyLimitUSD,
					MonthlyLimitUSD: q.MonthlyLimitUSD,
				})
			}
			m.quotas[id] = updated
			writeJSONEnvelope(w, http.StatusOK, map[string]any{
				"platform_quotas": updated,
			})
		case r.Method == http.MethodPost && strings.HasSuffix(r.URL.Path, "/platform-quotas/reset"):
			var id int64
			_, _ = fmt.Sscanf(r.URL.Path, "/api/v1/admin/users/%d/platform-quotas/reset", &id)
			raw, _ := io.ReadAll(r.Body)
			var body struct {
				Platform string `json:"platform"`
				Window   string `json:"window"`
			}
			_ = json.Unmarshal(raw, &body)
			m.resetCalls = append(m.resetCalls, fmt.Sprintf("%d:%s:%s", id, body.Platform, body.Window))
			writeJSONEnvelope(w, http.StatusOK, map[string]any{
				"platform_quotas": m.quotas[id],
			})
		default:
			http.NotFound(w, r)
		}
	})
}

func ptrFloat(v float64) *float64 {
	return &v
}

func TestBatchSetPlatformQuotasMergeAndValidation(t *testing.T) {
	store, err := db.Open("sqlite", ":memory:")
	require.NoError(t, err)
	t.Cleanup(func() { _ = store.Close() })
	require.NoError(t, store.Migrate(context.Background()))

	mock := &mockQuotaSub2API{
		users: []sub2api.User{
			{ID: 1, Email: "admin@example.com", Role: "admin", Status: "active"},
			{ID: 2, Email: "u2@example.com", Role: "user", Status: "active"},
			{ID: 3, Email: "u3@example.com", Role: "user", Status: "active"},
		},
		quotas: map[int64][]sub2api.PlatformQuota{
			2: {
				{Platform: "openai", DailyLimitUSD: ptrFloat(10), WeeklyLimitUSD: ptrFloat(50), MonthlyLimitUSD: ptrFloat(200)},
				{Platform: "anthropic", DailyLimitUSD: ptrFloat(20)},
			},
			3: {
				{Platform: "anthropic", MonthlyLimitUSD: ptrFloat(80)},
			},
		},
	}
	srv := httptest.NewServer(mock.handler())
	defer srv.Close()

	svc := New(nil, store, sub2api.NewClient(srv.URL, "admin-key"), nil)
	admin := &SessionUser{User: sub2api.User{ID: 1, Email: "admin@example.com", Role: "admin"}, IsAdmin: true}
	ctx := context.Background()

	// Reject explicit 0 limit (temporarily unsupported per spec)
	_, err = svc.RunBatchSetPlatformQuotas(ctx, admin, BatchSetPlatformQuotasInput{
		Patches: []PlatformQuotaPatch{
			{Platform: "openai", Daily: PlatformLimitDimension{Op: models.QuotaOpSet, Value: ptrFloat(0)}},
		},
		TargetScope: models.TargetScopeAll,
	})
	require.True(t, errors.Is(err, ErrBadRequest))

	// Merge update: set openai daily=15, clear monthly, keep weekly unchanged; keep anthropic untouched!
	batch, err := svc.RunBatchSetPlatformQuotas(ctx, admin, BatchSetPlatformQuotasInput{
		Patches: []PlatformQuotaPatch{
			{
				Platform: "openai",
				Daily:    PlatformLimitDimension{Op: models.QuotaOpSet, Value: ptrFloat(15)},
				Weekly:   PlatformLimitDimension{Op: models.QuotaOpUnchanged},
				Monthly:  PlatformLimitDimension{Op: models.QuotaOpClear},
			},
		},
		TargetScope:     models.TargetScopeAll,
		ExcludeAdmin:    true,
		ExcludeDisabled: true,
	})
	require.NoError(t, err)
	require.Equal(t, models.BalanceRunStatusCompleted, batch.Status)
	require.Equal(t, 2, batch.SucceededUsers)

	// User 2: openai keeps weekly=50, daily updated to 15, monthly cleared to nil; anthropic preserved!
	u2Quotas := mock.quotas[2]
	require.Len(t, u2Quotas, 2)
	require.Equal(t, "openai", u2Quotas[0].Platform)
	require.Equal(t, 15.0, *u2Quotas[0].DailyLimitUSD)
	require.Equal(t, 50.0, *u2Quotas[0].WeeklyLimitUSD)
	require.Nil(t, u2Quotas[0].MonthlyLimitUSD)
	require.Equal(t, "anthropic", u2Quotas[1].Platform)
	require.Equal(t, 20.0, *u2Quotas[1].DailyLimitUSD)

	// User 3: openai added with daily=15, anthropic preserved
	u3Quotas := mock.quotas[3]
	require.Len(t, u3Quotas, 2)
	require.Equal(t, "anthropic", u3Quotas[0].Platform)
	require.Equal(t, "openai", u3Quotas[1].Platform)
	require.Equal(t, 15.0, *u3Quotas[1].DailyLimitUSD)

	// Clear all limits of anthropic on user 2 -> anthropic row removed from PUT payload
	_, err = svc.RunBatchSetPlatformQuotas(ctx, admin, BatchSetPlatformQuotasInput{
		Patches: []PlatformQuotaPatch{
			{
				Platform: "anthropic",
				Daily:    PlatformLimitDimension{Op: models.QuotaOpClear},
				Weekly:   PlatformLimitDimension{Op: models.QuotaOpClear},
				Monthly:  PlatformLimitDimension{Op: models.QuotaOpClear},
			},
		},
		TargetScope:     models.TargetScopeSelected,
		SelectedUserIDs: []int64{2},
	})
	require.NoError(t, err)
	require.Len(t, mock.quotas[2], 1)
	require.Equal(t, "openai", mock.quotas[2][0].Platform)

	// Audit log recorded
	audits, err := svc.ListBalanceMgmtAuditLogs(ctx, BalanceMgmtAuditFilter{
		Category: models.AuditCategoryPlatformQuota,
	})
	require.NoError(t, err)
	require.Equal(t, int64(2), audits.Total)
}

func TestBatchResetPlatformQuotasAllWindowsAndSkipUnconfigured(t *testing.T) {
	store, err := db.Open("sqlite", ":memory:")
	require.NoError(t, err)
	t.Cleanup(func() { _ = store.Close() })
	require.NoError(t, store.Migrate(context.Background()))

	mock := &mockQuotaSub2API{
		users: []sub2api.User{
			{ID: 2, Email: "u2@example.com", Role: "user", Status: "active"},
			{ID: 3, Email: "u3@example.com", Role: "user", Status: "active"},
		},
		quotas: map[int64][]sub2api.PlatformQuota{
			2: {{Platform: "openai", DailyLimitUSD: ptrFloat(10)}, {Platform: "gemini", MonthlyLimitUSD: ptrFloat(50)}},
			3: {},
		},
	}
	srv := httptest.NewServer(mock.handler())
	defer srv.Close()

	svc := New(nil, store, sub2api.NewClient(srv.URL, "admin-key"), nil)
	admin := &SessionUser{User: sub2api.User{ID: 1, Email: "admin@example.com", Role: "admin"}, IsAdmin: true}
	ctx := context.Background()

	// Reset with empty platforms -> resets ALL configured platforms on user 2, skips user 3
	batch, err := svc.RunBatchResetPlatformQuotas(ctx, admin, BatchResetPlatformQuotasInput{
		TargetScope:     models.TargetScopeAll,
		ExcludeAdmin:    true,
		ExcludeDisabled: true,
	})
	require.NoError(t, err)
	require.Equal(t, models.BalanceRunStatusCompleted, batch.Status)
	require.Equal(t, 1, batch.SucceededUsers)
	require.Equal(t, 1, batch.SkippedUsers)
	require.Equal(t, []string{
		"2:openai:daily", "2:openai:weekly", "2:openai:monthly",
		"2:gemini:daily", "2:gemini:weekly", "2:gemini:monthly",
	}, mock.resetCalls)

	details, err := svc.ListPlatformQuotaBatchDetails(ctx, batch.ID)
	require.NoError(t, err)
	require.Len(t, details, 2)
	require.Equal(t, models.ItemStatusSuccess, details[0].Status)
	require.Equal(t, models.ItemStatusSkipped, details[1].Status)
}

func TestPlatformQuotasAsyncQueueConflictProgressAndSyncMode(t *testing.T) {
	store, err := db.Open("sqlite", ":memory:")
	require.NoError(t, err)
	t.Cleanup(func() { _ = store.Close() })
	require.NoError(t, store.Migrate(context.Background()))

	mock := &mockQuotaSub2API{
		users: []sub2api.User{
			{ID: 2, Email: "u2@example.com", Role: "user", Status: "active"},
			{ID: 3, Email: "u3@example.com", Role: "user", Status: "active"},
		},
		quotas: map[int64][]sub2api.PlatformQuota{
			2: {{Platform: "openai", DailyLimitUSD: ptrFloat(10)}},
			3: {{Platform: "openai", DailyLimitUSD: ptrFloat(20)}},
		},
	}
	u3Gate := make(chan struct{})
	releaseU3 := make(chan struct{})
	var u3Once sync.Once
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method == http.MethodPut && r.URL.Path == "/api/v1/admin/users/3/platform-quotas" {
			u3Once.Do(func() { close(u3Gate) })
			<-releaseU3
		}
		mock.handler().ServeHTTP(w, r)
	}))
	defer srv.Close()

	svc := New(nil, store, sub2api.NewClient(srv.URL, "admin-key"), nil)
	admin := &SessionUser{User: sub2api.User{ID: 1, Email: "admin@example.com", Role: "admin"}, IsAdmin: true}
	ctx := context.Background()

	// sync=true rejected for target_scope=all or multiple users
	_, err = svc.SubmitBatchResetPlatformQuotas(ctx, admin, BatchResetPlatformQuotasInput{
		Sync:        true,
		TargetScope: models.TargetScopeAll,
	})
	require.True(t, errors.Is(err, ErrBadRequest))

	// sync=true succeeds immediately for single user when queue is idle
	syncBatch, err := svc.SubmitBatchSetPlatformQuotas(ctx, admin, BatchSetPlatformQuotasInput{
		Sync:            true,
		TargetScope:     models.TargetScopeSelected,
		SelectedUserIDs: []int64{2},
		Patches: []PlatformQuotaPatch{
			{Platform: "openai", Daily: PlatformLimitDimension{Op: models.QuotaOpSet, Value: ptrFloat(12)}},
		},
	})
	require.NoError(t, err)
	require.Equal(t, models.BalanceRunStatusCompleted, syncBatch.Status)
	require.Equal(t, 12.0, *mock.quotas[2][0].DailyLimitUSD)

	// Submit async batch for users 2 and 3
	asyncBatch, err := svc.SubmitBatchSetPlatformQuotas(ctx, admin, BatchSetPlatformQuotasInput{
		ClientRequestID: "pq-async-1",
		TargetScope:     models.TargetScopeSelected,
		SelectedUserIDs: []int64{2, 3},
		Patches: []PlatformQuotaPatch{
			{Platform: "openai", Daily: PlatformLimitDimension{Op: models.QuotaOpSet, Value: ptrFloat(25)}},
		},
	})
	require.NoError(t, err)
	require.Equal(t, models.BalanceRunStatusPending, asyncBatch.Status)

	// Replay same client_request_id succeeds idempotently
	replayBatch, err := svc.SubmitBatchSetPlatformQuotas(ctx, admin, BatchSetPlatformQuotasInput{
		ClientRequestID: "pq-async-1",
		TargetScope:     models.TargetScopeSelected,
		SelectedUserIDs: []int64{2, 3},
		Patches: []PlatformQuotaPatch{
			{Platform: "openai", Daily: PlatformLimitDimension{Op: models.QuotaOpSet, Value: ptrFloat(25)}},
		},
	})
	require.NoError(t, err)
	require.Equal(t, asyncBatch.ID, replayBatch.ID)

	// Concurrent quota reset/sync blocked with ErrConflict while async batch is active
	_, conflictErr := svc.SubmitBatchResetPlatformQuotas(ctx, admin, BatchResetPlatformQuotasInput{
		Sync:            true,
		TargetScope:     models.TargetScopeSelected,
		SelectedUserIDs: []int64{2},
	})
	require.True(t, errors.Is(conflictErr, ErrConflict))
	require.Equal(t, "platform_quota_batch_in_progress", StableReason(conflictErr))

	// Process async batch, pause mid-batch right on user 3 and verify live progress == 1/2
	procErrCh := make(chan error, 1)
	go func() {
		procErrCh <- svc.ProcessPendingPlatformQuotaBatches(ctx)
	}()
	<-u3Gate

	midBatch, err := svc.GetPlatformQuotaBatch(ctx, asyncBatch.ID)
	require.NoError(t, err)
	require.Equal(t, models.BalanceRunStatusRunning, midBatch.Status)
	require.Equal(t, 2, midBatch.MatchedUsers)
	require.Equal(t, 1, midBatch.SucceededUsers)

	close(releaseU3)
	require.NoError(t, <-procErrCh)

	finalBatch, err := svc.GetPlatformQuotaBatch(ctx, asyncBatch.ID)
	require.NoError(t, err)
	require.Equal(t, models.BalanceRunStatusCompleted, finalBatch.Status)
	require.Equal(t, 2, finalBatch.SucceededUsers)
	require.Equal(t, 25.0, *mock.quotas[2][0].DailyLimitUSD)
	require.Equal(t, 25.0, *mock.quotas[3][0].DailyLimitUSD)

	// Reusing client_request_id with mismatched payload/action returns ErrConflict(client_request_id_conflict)
	_, mismatchErr := svc.SubmitBatchResetPlatformQuotas(ctx, admin, BatchResetPlatformQuotasInput{
		ClientRequestID: "pq-async-1",
		TargetScope:     models.TargetScopeAll,
	})
	require.True(t, errors.Is(mismatchErr, ErrConflict))
	require.Equal(t, "client_request_id_conflict", StableReason(mismatchErr))

	// Canceled shutdown context during execution finalizes batch cleanly as failed instead of wedging 'running'
	cancelCtx, cancel := context.WithCancel(ctx)
	cancelSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method == http.MethodPut && r.URL.Path == "/api/v1/admin/users/2/platform-quotas" {
			cancel()
		}
		mock.handler().ServeHTTP(w, r)
	}))
	defer cancelSrv.Close()

	cancelSvc := New(nil, store, sub2api.NewClient(cancelSrv.URL, "admin-key"), nil)
	canceledBatch, err := cancelSvc.SubmitBatchSetPlatformQuotas(ctx, admin, BatchSetPlatformQuotasInput{
		TargetScope:     models.TargetScopeSelected,
		SelectedUserIDs: []int64{2, 3},
		Patches: []PlatformQuotaPatch{
			{Platform: "openai", Daily: PlatformLimitDimension{Op: models.QuotaOpSet, Value: ptrFloat(35)}},
		},
	})
	require.NoError(t, err)
	err = cancelSvc.ProcessPendingPlatformQuotaBatches(cancelCtx)
	require.ErrorIs(t, err, context.Canceled)

	afterCancel, err := cancelSvc.GetPlatformQuotaBatch(ctx, canceledBatch.ID)
	require.NoError(t, err)
	require.Equal(t, models.BalanceRunStatusFailed, afterCancel.Status)
}

func TestMergePlatformQuotasFillMissingMode(t *testing.T) {
	existing := []sub2api.PlatformQuota{
		{
			Platform:      "openai",
			DailyLimitUSD: ptrFloat(50),
			WeeklyLimitUSD: nil,
		},
		{
			Platform:        "anthropic",
			DailyLimitUSD:   ptrFloat(15),
			WeeklyLimitUSD:  ptrFloat(60),
			MonthlyLimitUSD: ptrFloat(200),
		},
	}
	patches := []PlatformQuotaPatch{
		{
			Platform: "openai",
			Daily:    PlatformLimitDimension{Op: models.QuotaOpSet, Value: ptrFloat(20)},
			Weekly:   PlatformLimitDimension{Op: models.QuotaOpSet, Value: ptrFloat(100)},
			Monthly:  PlatformLimitDimension{Op: models.QuotaOpUnchanged},
		},
		{
			Platform: "anthropic",
			Daily:    PlatformLimitDimension{Op: models.QuotaOpSet, Value: ptrFloat(10)},
			Weekly:   PlatformLimitDimension{Op: models.QuotaOpUnchanged},
			Monthly:  PlatformLimitDimension{Op: models.QuotaOpClear},
		},
		{
			Platform: "gemini",
			Daily:    PlatformLimitDimension{Op: models.QuotaOpSet, Value: ptrFloat(30)},
			Weekly:   PlatformLimitDimension{Op: models.QuotaOpUnchanged},
			Monthly:  PlatformLimitDimension{Op: models.QuotaOpUnchanged},
		},
	}

	merged, changed := mergePlatformQuotasWithMode(existing, patches, true)
	require.True(t, changed)
	require.Len(t, merged, 3)

	// OpenAI kept custom daily=50, filled missing weekly=100
	require.Equal(t, "openai", merged[0].Platform)
	require.Equal(t, 50.0, *merged[0].DailyLimitUSD)
	require.Equal(t, 100.0, *merged[0].WeeklyLimitUSD)
	require.Nil(t, merged[0].MonthlyLimitUSD)

	// Anthropic preserved all existing values and ignored Clear op
	require.Equal(t, "anthropic", merged[1].Platform)
	require.Equal(t, 15.0, *merged[1].DailyLimitUSD)
	require.Equal(t, 60.0, *merged[1].WeeklyLimitUSD)
	require.Equal(t, 200.0, *merged[1].MonthlyLimitUSD)

	// Gemini newly added with daily=30
	require.Equal(t, "gemini", merged[2].Platform)
	require.Equal(t, 30.0, *merged[2].DailyLimitUSD)

	// Running fill-missing when everything is already populated yields changed == false
	alreadyPopulated := []sub2api.PlatformQuota{
		{Platform: "openai", DailyLimitUSD: ptrFloat(50), WeeklyLimitUSD: ptrFloat(100)},
		{Platform: "anthropic", DailyLimitUSD: ptrFloat(15), WeeklyLimitUSD: ptrFloat(60), MonthlyLimitUSD: ptrFloat(200)},
		{Platform: "gemini", DailyLimitUSD: ptrFloat(30)},
	}
	_, changedAgain := mergePlatformQuotasWithMode(alreadyPopulated, patches, true)
	require.False(t, changedAgain)
}

func TestPlatformQuotaHourlyMaintenanceSchedulerFillAndPrune(t *testing.T) {
	store, err := db.Open("sqlite", ":memory:")
	require.NoError(t, err)
	t.Cleanup(func() { _ = store.Close() })
	ctx := context.Background()
	require.NoError(t, store.Migrate(ctx))

	var putMu sync.Mutex
	putCounts := make(map[int64]int)
	mock := &mockQuotaSub2API{
		users: []sub2api.User{
			{ID: 1, Email: "admin@example.com", Username: "admin", Role: "admin", Status: "active"},
			{ID: 2, Email: "alice@example.com", Username: "alice", Role: "user", Status: "active"},
			{ID: 3, Email: "bob@example.com", Username: "bob", Role: "user", Status: "active"},
		},
		quotas: map[int64][]sub2api.PlatformQuota{
			// Alice already has custom openai daily=80 & weekly=400 -> must NOT be overwritten or PUT
			2: {{Platform: "openai", DailyLimitUSD: ptrFloat(80), WeeklyLimitUSD: ptrFloat(400)}},
		},
	}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method == http.MethodPut && strings.HasSuffix(r.URL.Path, "/platform-quotas") {
			var id int64
			_, _ = fmt.Sscanf(r.URL.Path, "/api/v1/admin/users/%d/platform-quotas", &id)
			putMu.Lock()
			putCounts[id]++
			putMu.Unlock()
		}
		mock.handler().ServeHTTP(w, r)
	}))
	defer srv.Close()

	svc := New(nil, store, sub2api.NewClient(srv.URL, "admin-key"), nil)
	nowClock := time.Date(2026, 12, 2, 5, 25, 0, 0, time.UTC) // 13:25 Asia/Shanghai
	svc.nowFunc = func() time.Time { return nowClock }

	admin := &SessionUser{User: sub2api.User{ID: 1, Email: "admin@example.com", Role: "admin"}, IsAdmin: true}

	// 1. Validation rejects clear op and out-of-range interval
	_, err = svc.SavePlatformQuotaScheduleRule(ctx, admin, PlatformQuotaScheduleRuleInput{
		Enabled:       true,
		IntervalHours: 1,
		Timezone:      "Asia/Shanghai",
		TargetScope:   models.TargetScopeAll,
		Patches: []PlatformQuotaPatch{
			{Platform: "openai", Daily: PlatformLimitDimension{Op: models.QuotaOpClear}},
		},
	})
	require.True(t, errors.Is(err, ErrBadRequest))

	// 2. Save hourly maintenance rule: every 2 hours, fill openai daily=20, weekly=100
	saved, err := svc.SavePlatformQuotaScheduleRule(ctx, admin, PlatformQuotaScheduleRuleInput{
		Enabled:         true,
		IntervalHours:   2,
		Timezone:        "Asia/Shanghai",
		TargetScope:     models.TargetScopeAll,
		ExcludeAdmin:    true,
		ExcludeDisabled: true,
		Patches: []PlatformQuotaPatch{
			{
				Platform: "openai",
				Daily:    PlatformLimitDimension{Op: models.QuotaOpSet, Value: ptrFloat(20)},
				Weekly:   PlatformLimitDimension{Op: models.QuotaOpSet, Value: ptrFloat(100)},
				Monthly:  PlatformLimitDimension{Op: models.QuotaOpUnchanged},
			},
		},
	})
	require.NoError(t, err)
	require.True(t, saved.Enabled)
	require.NotNil(t, saved.NextRunAt)
	// Next hourly occurrence for top-of-hour 05:00 + 2h = 07:00 UTC (15:00 Asia/Shanghai)
	expectedSlot1 := time.Date(2026, 12, 2, 7, 0, 0, 0, time.UTC)
	require.True(t, saved.NextRunAt.Equal(expectedSlot1), "expected %s got %s", expectedSlot1, saved.NextRunAt)

	// Before due slot -> enqueues nothing
	require.NoError(t, svc.EnqueueDuePlatformQuotaSchedule(ctx))
	batchesPage, err := svc.ListPlatformQuotaBatches(ctx, PlatformQuotaBatchesFilter{Page: 1, PageSize: 10})
	require.NoError(t, err)
	require.Equal(t, int64(0), batchesPage.Total)

	// 3. Advance clock to 07:00 UTC -> enqueue + execute fills ONLY Bob (user 3), leaves Alice untouched
	nowClock = expectedSlot1
	require.NoError(t, svc.EnqueueDuePlatformQuotaSchedule(ctx))
	require.NoError(t, svc.ProcessPendingPlatformQuotaBatches(ctx))

	batchesPage, err = svc.ListPlatformQuotaBatches(ctx, PlatformQuotaBatchesFilter{Page: 1, PageSize: 10})
	require.NoError(t, err)
	require.Equal(t, int64(1), batchesPage.Total)
	b1 := batchesPage.Items[0]
	require.Equal(t, models.QuotaBatchTriggerScheduled, b1.TriggerType)
	require.True(t, b1.FillMissing)
	require.Equal(t, models.BalanceRunStatusCompleted, b1.Status)
	require.Equal(t, 2, b1.MatchedUsers)
	require.Equal(t, 1, b1.SucceededUsers)
	require.Equal(t, 1, b1.SkippedUsers)
	require.Equal(t, 0, b1.FailedUsers)

	putMu.Lock()
	require.Equal(t, 0, putCounts[2], "Alice had all target quotas and must not be PUT")
	require.Equal(t, 1, putCounts[3], "Bob should be filled once")
	putMu.Unlock()

	mock.mu.Lock()
	require.Equal(t, 80.0, *mock.quotas[2][0].DailyLimitUSD)
	require.Equal(t, 20.0, *mock.quotas[3][0].DailyLimitUSD)
	require.Equal(t, 100.0, *mock.quotas[3][0].WeeklyLimitUSD)
	mock.mu.Unlock()

	afterSlot1Rule, err := svc.GetPlatformQuotaScheduleRule(ctx)
	require.NoError(t, err)
	require.Equal(t, models.BalanceRunStatusCompleted, afterSlot1Rule.LastRunStatus)
	expectedSlot2 := time.Date(2026, 12, 2, 9, 0, 0, 0, time.UTC)
	require.NotNil(t, afterSlot1Rule.NextRunAt)
	require.True(t, afterSlot1Rule.NextRunAt.Equal(expectedSlot2))

	// 4. Advance clock to 09:00 UTC when ALL users already have quotas -> pruned (no batch row left)
	nowClock = expectedSlot2
	require.NoError(t, svc.EnqueueDuePlatformQuotaSchedule(ctx))
	require.NoError(t, svc.ProcessPendingPlatformQuotaBatches(ctx))

	batchesAfterPrune, err := svc.ListPlatformQuotaBatches(ctx, PlatformQuotaBatchesFilter{Page: 1, PageSize: 10})
	require.NoError(t, err)
	require.Equal(t, int64(1), batchesAfterPrune.Total, "all-skipped scheduled run must not leave a redundant batch record")

	afterSlot2Rule, err := svc.GetPlatformQuotaScheduleRule(ctx)
	require.NoError(t, err)
	require.Equal(t, models.QuotaScheduleStatusSkippedAll, afterSlot2Rule.LastRunStatus)
	require.Contains(t, afterSlot2Rule.LastRunSummary, "跳过2")
	expectedSlot3 := time.Date(2026, 12, 2, 11, 0, 0, 0, time.UTC)
	require.NotNil(t, afterSlot2Rule.NextRunAt)
	require.True(t, afterSlot2Rule.NextRunAt.Equal(expectedSlot3))

	// 5. New user Dave joins later -> next due slot detects missing quota and fills ONLY Dave
	mock.mu.Lock()
	mock.users = append(mock.users, sub2api.User{ID: 4, Email: "dave@example.com", Username: "dave", Role: "user", Status: "active"})
	mock.mu.Unlock()

	nowClock = expectedSlot3
	require.NoError(t, svc.EnqueueDuePlatformQuotaSchedule(ctx))
	require.NoError(t, svc.ProcessPendingPlatformQuotaBatches(ctx))

	batchesAfterDave, err := svc.ListPlatformQuotaBatches(ctx, PlatformQuotaBatchesFilter{Page: 1, PageSize: 10})
	require.NoError(t, err)
	require.Equal(t, int64(2), batchesAfterDave.Total)
	b3 := batchesAfterDave.Items[0]
	require.Equal(t, 3, b3.MatchedUsers)
	require.Equal(t, 1, b3.SucceededUsers)
	require.Equal(t, 2, b3.SkippedUsers)
	mock.mu.Lock()
	require.Len(t, mock.quotas[4], 1)
	require.Equal(t, 20.0, *mock.quotas[4][0].DailyLimitUSD)
	require.Equal(t, 100.0, *mock.quotas[4][0].WeeklyLimitUSD)
	mock.mu.Unlock()
}
