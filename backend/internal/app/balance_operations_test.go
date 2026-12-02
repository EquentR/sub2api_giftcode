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

type mockBalanceSub2API struct {
	mu               sync.Mutex
	users            map[int64]*sub2api.User
	userOrder        []int64
	quotas           map[int64][]sub2api.PlatformQuota
	balanceCalls     []string
	redeemCalls      []string
	resetCalls       []string
	failNextBalance  map[int64]bool
	failNextReset    map[string]bool
	concurrentDeduct map[int64]float64
}

func newMockBalanceSub2API(users []sub2api.User, quotas map[int64][]sub2api.PlatformQuota) *mockBalanceSub2API {
	m := &mockBalanceSub2API{
		users:            make(map[int64]*sub2api.User, len(users)),
		userOrder:        make([]int64, 0, len(users)),
		quotas:           quotas,
		failNextBalance:  make(map[int64]bool),
		failNextReset:    make(map[string]bool),
		concurrentDeduct: make(map[int64]float64),
	}
	if m.quotas == nil {
		m.quotas = make(map[int64][]sub2api.PlatformQuota)
	}
	for _, u := range users {
		cp := u
		m.users[u.ID] = &cp
		m.userOrder = append(m.userOrder, u.ID)
	}
	return m
}

func (m *mockBalanceSub2API) handler() http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		m.mu.Lock()
		defer m.mu.Unlock()

		switch {
		case r.Method == http.MethodGet && r.URL.Path == "/api/v1/admin/users":
			items := make([]sub2api.User, 0, len(m.userOrder))
			for _, id := range m.userOrder {
				items = append(items, *m.users[id])
			}
			writeJSONEnvelope(w, http.StatusOK, map[string]any{
				"items":     items,
				"total":     len(items),
				"page":      1,
				"page_size": 100,
				"pages":     1,
			})
		case r.Method == http.MethodGet && strings.HasPrefix(r.URL.Path, "/api/v1/admin/users/") && !strings.Contains(strings.TrimPrefix(r.URL.Path, "/api/v1/admin/users/"), "/"):
			var id int64
			_, _ = fmt.Sscanf(r.URL.Path, "/api/v1/admin/users/%d", &id)
			u, ok := m.users[id]
			if !ok {
				writeJSONError(w, http.StatusNotFound, "not found", "")
				return
			}
			writeJSONEnvelope(w, http.StatusOK, u)
		case r.Method == http.MethodPost && strings.HasSuffix(r.URL.Path, "/balance"):
			var id int64
			_, _ = fmt.Sscanf(r.URL.Path, "/api/v1/admin/users/%d/balance", &id)
			raw, _ := io.ReadAll(r.Body)
			var body struct {
				Balance   float64 `json:"balance"`
				Operation string  `json:"operation"`
				Notes     string  `json:"notes"`
			}
			_ = json.Unmarshal(raw, &body)
			m.balanceCalls = append(m.balanceCalls, fmt.Sprintf("%d:%s:%.2f:%s", id, body.Operation, body.Balance, body.Notes))

			if m.failNextBalance[id] {
				delete(m.failNextBalance, id)
				writeJSONError(w, http.StatusInternalServerError, "temporary balance failure", "")
				return
			}

			u := m.users[id]
			if deduct, ok := m.concurrentDeduct[id]; ok {
				delete(m.concurrentDeduct, id)
				u.Balance -= deduct
			}

			switch body.Operation {
			case "set":
				u.Balance = body.Balance
			case "add":
				if u.Balance+body.Balance < 0 {
					writeJSONError(w, http.StatusInternalServerError, fmt.Sprintf("balance cannot be negative, current balance: %.2f, requested operation would result in: %.2f", u.Balance, u.Balance+body.Balance), "")
					return
				}
				u.Balance += body.Balance
			case "subtract":
				if u.Balance-body.Balance < 0 {
					writeJSONError(w, http.StatusInternalServerError, fmt.Sprintf("balance cannot be negative, current balance: %.2f, requested operation would result in: %.2f", u.Balance, u.Balance-body.Balance), "")
					return
				}
				u.Balance -= body.Balance
			}
			writeJSONEnvelope(w, http.StatusOK, u)

		case r.Method == http.MethodPost && r.URL.Path == "/api/v1/admin/redeem-codes/create-and-redeem":
			raw, _ := io.ReadAll(r.Body)
			var body struct {
				Code   string  `json:"code"`
				Type   string  `json:"type"`
				Value  float64 `json:"value"`
				UserID int64   `json:"user_id"`
				Notes  string  `json:"notes"`
			}
			_ = json.Unmarshal(raw, &body)
			m.redeemCalls = append(m.redeemCalls, fmt.Sprintf("%d:%s:%.2f:%s", body.UserID, body.Code, body.Value, body.Notes))
			u := m.users[body.UserID]
			u.Balance += body.Value
			now := time.Now().UTC()
			writeJSONEnvelope(w, http.StatusOK, map[string]any{
				"redeem_code": sub2api.RedeemCode{
					ID:     900,
					Code:   body.Code,
					Type:   body.Type,
					Value:  body.Value,
					Status: "used",
					UsedBy: &body.UserID,
					UsedAt: &now,
				},
			})

		case r.Method == http.MethodGet && strings.HasSuffix(r.URL.Path, "/platform-quotas"):
			var id int64
			_, _ = fmt.Sscanf(r.URL.Path, "/api/v1/admin/users/%d/platform-quotas", &id)
			writeJSONEnvelope(w, http.StatusOK, map[string]any{
				"platform_quotas": m.quotas[id],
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
			key := fmt.Sprintf("%d:%s:%s", id, body.Platform, body.Window)
			m.resetCalls = append(m.resetCalls, key)
			if m.failNextReset[key] {
				delete(m.failNextReset, key)
				writeJSONError(w, http.StatusBadGateway, "reset failed", "")
				return
			}
			writeJSONEnvelope(w, http.StatusOK, map[string]any{
				"platform_quotas": m.quotas[id],
			})

		default:
			http.NotFound(w, r)
		}
	})
}

func writeJSONEnvelope(w http.ResponseWriter, status int, data any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(map[string]any{
		"code":    0,
		"message": "success",
		"data":    data,
	})
}

func writeJSONError(w http.ResponseWriter, status int, msg, reason string) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(map[string]any{
		"code":    status,
		"message": msg,
		"reason":  reason,
	})
}

func TestRunBalanceOperationResetSetOptionAAndQuotaReset(t *testing.T) {
	store, err := db.Open("sqlite", ":memory:")
	require.NoError(t, err)
	t.Cleanup(func() { _ = store.Close() })
	require.NoError(t, store.Migrate(context.Background()))

	daily := 10.0
	mock := newMockBalanceSub2API(
		[]sub2api.User{
			{ID: 1, Email: "admin@example.com", Username: "admin", Role: "admin", Status: "active", Balance: 50},
			{ID: 2, Email: "disabled@example.com", Username: "dis", Role: "user", Status: "disabled", Balance: 20},
			{ID: 3, Email: "pos@example.com", Username: "pos", Role: "user", Status: "active", Balance: 35},
			{ID: 4, Email: "neg@example.com", Username: "neg", Role: "user", Status: "active", Balance: -0.45},
			{ID: 5, Email: "excluded@example.com", Username: "exc", Role: "user", Status: "active", Balance: 10},
		},
		map[int64][]sub2api.PlatformQuota{
			3: {{Platform: "openai", DailyLimitUSD: &daily}},
			// User 4 has no platform quotas configured -> should be marked skipped on quota reset, not 404.
		},
	)
	srv := httptest.NewServer(mock.handler())
	defer srv.Close()

	svc := New(nil, store, sub2api.NewClient(srv.URL, "admin-key"), nil)
	admin := &SessionUser{User: sub2api.User{ID: 1, Email: "admin@example.com", Role: "admin"}, IsAdmin: true}
	ctx := context.Background()

	run, err := svc.RunAdhocBalanceOperation(ctx, admin, BalanceOperationAdhocInput{
		Mode:                models.BalanceModeResetSet,
		Amount:              200,
		Note:                "12月团队额度",
		TargetScope:         models.TargetScopeAll,
		ExcludeAdmin:        true,
		ExcludeDisabled:     true,
		ExcludedUserIDs:     []int64{5},
		ResetPlatformQuotas: true,
		ResetPlatforms:      []string{"openai"},
	})
	require.NoError(t, err)
	require.Equal(t, models.BalanceRunStatusCompleted, run.Status)
	require.Equal(t, 5, run.TotalUsers)
	require.Equal(t, 2, run.MatchedUsers)
	require.Equal(t, 2, run.SucceededUsers)
	require.Equal(t, 0, run.FailedUsers)
	require.Equal(t, 35.0, run.TotalReclaimedAmount)
	require.Equal(t, 400.0, run.TotalGrantedAmount)

	// Option A: negative user (-0.45) becomes literally 200.00!
	require.Equal(t, 200.0, mock.users[3].Balance)
	require.Equal(t, 200.0, mock.users[4].Balance)
	// Excluded users untouched
	require.Equal(t, 50.0, mock.users[1].Balance)
	require.Equal(t, 20.0, mock.users[2].Balance)
	require.Equal(t, 10.0, mock.users[5].Balance)

	// Only user 3 had openai configured, so 3 reset calls (daily, weekly, monthly).
	require.Equal(t, []string{"3:openai:daily", "3:openai:weekly", "3:openai:monthly"}, mock.resetCalls)

	details, err := svc.ListBalanceOperationRunDetails(ctx, run.ID)
	require.NoError(t, err)
	require.Len(t, details, 2)
	require.Equal(t, models.QuotaResetStatusSuccess, details[0].QuotaResetStatus)
	require.Equal(t, models.QuotaResetStatusSkipped, details[1].QuotaResetStatus)
	require.Contains(t, mock.balanceCalls[0], "回收结余 35.00 USD")
	require.Contains(t, mock.balanceCalls[1], "上期透支 0.45 USD")
}

func TestRunBalanceOperationAddFallbackAndReclaimZeroRetry(t *testing.T) {
	store, err := db.Open("sqlite", ":memory:")
	require.NoError(t, err)
	t.Cleanup(func() { _ = store.Close() })
	require.NoError(t, store.Migrate(context.Background()))

	mock := newMockBalanceSub2API(
		[]sub2api.User{
			{ID: 10, Email: "smallneg@example.com", Role: "user", Status: "active", Balance: -0.45},
			{ID: 11, Email: "bigneg@example.com", Role: "user", Status: "active", Balance: -250.0},
			{ID: 12, Email: "reclaim@example.com", Role: "user", Status: "active", Balance: 30.0},
			{ID: 13, Email: "zero@example.com", Role: "user", Status: "active", Balance: -1.0},
		},
		nil,
	)
	// User 12 incurs concurrent deduction of 5.0 right when subtract is called, triggering negative balance and retry with fresh 25.0.
	mock.concurrentDeduct[12] = 5.0

	srv := httptest.NewServer(mock.handler())
	defer srv.Close()

	svc := New(nil, store, sub2api.NewClient(srv.URL, "admin-key"), nil)
	admin := &SessionUser{User: sub2api.User{ID: 1, Email: "admin@example.com", Role: "admin"}, IsAdmin: true}
	ctx := context.Background()

	// Test ADD mode on user 10 (-0.45 -> 199.55) & user 11 (-250 + 200 = -50 via create-and-redeem fallback)
	addRun, err := svc.RunAdhocBalanceOperation(ctx, admin, BalanceOperationAdhocInput{
		Mode:            models.BalanceModeAdd,
		Amount:          200,
		TargetScope:     models.TargetScopeSelected,
		SelectedUserIDs: []int64{10, 11},
	})
	require.NoError(t, err)
	require.Equal(t, models.BalanceRunStatusCompleted, addRun.Status)
	require.InDelta(t, 199.55, mock.users[10].Balance, 0.001)
	require.InDelta(t, -50.0, mock.users[11].Balance, 0.001)
	require.Len(t, mock.redeemCalls, 1)

	// Test RECLAIM_ZERO mode on user 12 (concurrent deduction retry) & user 13 (skipped because <= 0)
	reclaimRun, err := svc.RunAdhocBalanceOperation(ctx, admin, BalanceOperationAdhocInput{
		Mode:            models.BalanceModeReclaimZero,
		TargetScope:     models.TargetScopeSelected,
		SelectedUserIDs: []int64{12, 13},
	})
	require.NoError(t, err)
	require.Equal(t, models.BalanceRunStatusCompleted, reclaimRun.Status)
	require.Equal(t, 1, reclaimRun.SucceededUsers)
	require.Equal(t, 1, reclaimRun.SkippedUsers)
	require.Equal(t, 0.0, mock.users[12].Balance)
	require.Equal(t, -1.0, mock.users[13].Balance) // untouched
	require.Equal(t, 25.0, reclaimRun.TotalReclaimedAmount)
}

func TestRetryFailedBalanceOperationRunIdempotency(t *testing.T) {
	store, err := db.Open("sqlite", ":memory:")
	require.NoError(t, err)
	t.Cleanup(func() { _ = store.Close() })
	require.NoError(t, store.Migrate(context.Background()))

	daily := 20.0
	mock := newMockBalanceSub2API(
		[]sub2api.User{
			{ID: 21, Email: "bal-fail@example.com", Role: "user", Status: "active", Balance: 10},
			{ID: 22, Email: "quota-fail@example.com", Role: "user", Status: "active", Balance: 10},
		},
		map[int64][]sub2api.PlatformQuota{
			21: {{Platform: "openai", DailyLimitUSD: &daily}},
			22: {{Platform: "openai", DailyLimitUSD: &daily}},
		},
	)
	mock.failNextBalance[21] = true
	mock.failNextReset["22:openai:weekly"] = true

	srv := httptest.NewServer(mock.handler())
	defer srv.Close()

	svc := New(nil, store, sub2api.NewClient(srv.URL, "admin-key"), nil)
	admin := &SessionUser{User: sub2api.User{ID: 1, Email: "admin@example.com", Role: "admin"}, IsAdmin: true}
	ctx := context.Background()

	run, err := svc.RunAdhocBalanceOperation(ctx, admin, BalanceOperationAdhocInput{
		Mode:                models.BalanceModeAdd,
		Amount:              50,
		TargetScope:         models.TargetScopeSelected,
		SelectedUserIDs:     []int64{21, 22},
		ResetPlatformQuotas: true,
	})
	require.NoError(t, err)
	require.Equal(t, models.BalanceRunStatusCompletedWithFailures, run.Status)
	require.Equal(t, 2, run.FailedUsers)
	require.Equal(t, 10.0, mock.users[21].Balance) // failed
	require.Equal(t, 60.0, mock.users[22].Balance) // succeeded

	// Retry failed items: user 21 gets +50 and quota reset; user 22 MUST NOT receive another +50, only retries quota reset!
	retried, err := svc.RetryFailedBalanceOperationRun(ctx, admin, run.ID)
	require.NoError(t, err)
	require.Equal(t, models.BalanceRunStatusCompleted, retried.Status)
	require.Equal(t, 2, retried.SucceededUsers)
	require.Equal(t, 0, retried.FailedUsers)
	require.Equal(t, 60.0, mock.users[21].Balance)
	require.Equal(t, 60.0, mock.users[22].Balance) // NOT 110!

	// Trigger rule manually
	rule, err := svc.CreateBalanceScheduleRule(ctx, admin, BalanceScheduleRuleInput{
		Name:         "Manual Trigger Rule",
		Enabled:      true,
		Mode:         models.BalanceModeAdd,
		Amount:       5,
		ScheduleType: models.ScheduleTypeDaily,
		Timezone:     "Asia/Shanghai",
		TimeOfDay:    "00:00:00",
		TargetScope:  models.TargetScopeSelected,
		SelectedUserIDs: []int64{21},
	})
	require.NoError(t, err)
	manualRun, err := svc.TriggerBalanceScheduleRuleNow(ctx, admin, rule.ID)
	require.NoError(t, err)
	require.Equal(t, models.BalanceRunTriggerManualRule, manualRun.TriggerType)
	require.Equal(t, 65.0, mock.users[21].Balance)

	// Audit log for manual run must have actor_type == admin (not scheduler)
	audits, err := svc.ListBalanceMgmtAuditLogs(ctx, BalanceMgmtAuditFilter{
		Category: models.AuditCategoryBalanceRun,
		Action:   "execute_run",
	})
	require.NoError(t, err)
	require.GreaterOrEqual(t, audits.Total, int64(2))
	require.Equal(t, models.AuditActorAdmin, audits.Items[0].ActorType)

	// Startup recovery transitions stale running runs/batches and pending OA recharges
	_, err = store.DB.ExecContext(ctx, `
INSERT INTO balance_operation_runs (
  run_key, trigger_type, mode, amount, status, started_at, created_at
) VALUES ('stale-run-1', 'manual_adhoc', 'add', 10, 'running', '2026-12-01T00:00:00Z', '2026-12-01T00:00:00Z')
`)
	require.NoError(t, err)
	_, err = store.DB.ExecContext(ctx, `
INSERT INTO platform_quota_batches (
  batch_key, action_type, status, created_at
) VALUES ('stale-pq-1', 'reset_windows', 'running', '2026-12-01T00:00:00Z')
`)
	require.NoError(t, err)
	_, err = store.DB.ExecContext(ctx, `
INSERT INTO oa_balance_recharges (
  order_no, app_secret_id, email, upstream_user_id, amount, reset_platform_quotas, request_digest,
  balance_status, quota_reset_status, status, month_key_utc8, created_at, updated_at
) VALUES ('stale-oa-partial', 1, 'a@b.com', 21, 10, 1, 'd1', 'succeeded', 'not_requested', 'pending', '2026-12', '2026-12-01T00:00:00Z', '2026-12-01T00:00:00Z'),
         ('stale-oa-fail', 1, 'a@b.com', 21, 10, 0, 'd2', 'pending', 'not_requested', 'pending', '2026-12', '2026-12-01T00:00:00Z', '2026-12-01T00:00:00Z')
`)
	require.NoError(t, err)

	require.NoError(t, svc.RecoverStaleBalanceOperations(ctx))

	var runStatus, batchStatus, oaPartialStatus, oaFailStatus string
	require.NoError(t, store.DB.QueryRowContext(ctx, `SELECT status FROM balance_operation_runs WHERE run_key = 'stale-run-1'`).Scan(&runStatus))
	require.NoError(t, store.DB.QueryRowContext(ctx, `SELECT status FROM platform_quota_batches WHERE batch_key = 'stale-pq-1'`).Scan(&batchStatus))
	require.NoError(t, store.DB.QueryRowContext(ctx, `SELECT status FROM oa_balance_recharges WHERE order_no = 'stale-oa-partial'`).Scan(&oaPartialStatus))
	require.NoError(t, store.DB.QueryRowContext(ctx, `SELECT status FROM oa_balance_recharges WHERE order_no = 'stale-oa-fail'`).Scan(&oaFailStatus))
	require.Equal(t, models.BalanceRunStatusFailed, runStatus)
	require.Equal(t, models.BalanceRunStatusFailed, batchStatus)
	require.Equal(t, models.OARechargeStatusPartialSuccess, oaPartialStatus)
	require.Equal(t, models.OARechargeStatusFailed, oaFailStatus)

	// Concurrent RetryFailedBalanceOperationRun must only run once while the second returns ErrConflict
	gate := make(chan struct{})
	released := make(chan struct{})
	var gateOnce sync.Once
	blockingMock := newMockBalanceSub2API(
		[]sub2api.User{{ID: 31, Email: "conc@example.com", Role: "user", Status: "active", Balance: 0}},
		nil,
	)
	blockingMock.failNextBalance[31] = true
	blockingSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method == http.MethodPost && strings.HasSuffix(r.URL.Path, "/balance") && blockingMock.failNextBalance[31] == false {
			gateOnce.Do(func() { close(gate) })
			<-released
		}
		blockingMock.handler().ServeHTTP(w, r)
	}))
	defer blockingSrv.Close()

	concSvc := New(nil, store, sub2api.NewClient(blockingSrv.URL, "admin-key"), nil)
	concRun, err := concSvc.RunAdhocBalanceOperation(ctx, admin, BalanceOperationAdhocInput{
		Mode:            models.BalanceModeAdd,
		Amount:          100,
		TargetScope:     models.TargetScopeSelected,
		SelectedUserIDs: []int64{31},
	})
	require.NoError(t, err)
	require.Equal(t, models.BalanceRunStatusCompletedWithFailures, concRun.Status)

	errCh := make(chan error, 1)
	go func() {
		_, retryErr := concSvc.RetryFailedBalanceOperationRun(ctx, admin, concRun.ID)
		errCh <- retryErr
	}()
	<-gate
	_, secondErr := concSvc.RetryFailedBalanceOperationRun(ctx, admin, concRun.ID)
	require.Error(t, secondErr)
	require.True(t, errors.Is(secondErr, ErrConflict))
	close(released)
	require.NoError(t, <-errCh)
	require.Equal(t, 100.0, blockingMock.users[31].Balance) // credited once, not twice
}

func TestBalanceOperationsAsyncQueueProgressConflictAndScheduledQueue(t *testing.T) {
	store, err := db.Open("sqlite", ":memory:")
	require.NoError(t, err)
	t.Cleanup(func() { _ = store.Close() })
	require.NoError(t, store.Migrate(context.Background()))

	mock := newMockBalanceSub2API(
		[]sub2api.User{
			{ID: 41, Email: "u41@example.com", Role: "user", Status: "active", Balance: 0},
			{ID: 42, Email: "u42@example.com", Role: "user", Status: "active", Balance: 0},
		},
		nil,
	)
	user42Entered := make(chan struct{})
	releaseUser42 := make(chan struct{})
	var u42Once sync.Once
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method == http.MethodPost && r.URL.Path == "/api/v1/admin/users/42/balance" {
			u42Once.Do(func() { close(user42Entered) })
			<-releaseUser42
		}
		mock.handler().ServeHTTP(w, r)
	}))
	defer srv.Close()

	svc := New(nil, store, sub2api.NewClient(srv.URL, "admin-key"), nil)
	ctx := context.Background()
	admin := &SessionUser{User: sub2api.User{ID: 1, Email: "admin@example.com", Role: "admin"}, IsAdmin: true}

	loc, _ := time.LoadLocation("Asia/Shanghai")
	svc.nowFunc = func() time.Time {
		return time.Date(2026, 12, 1, 0, 0, 0, 0, loc).UTC()
	}
	rule, err := svc.CreateBalanceScheduleRule(ctx, admin, BalanceScheduleRuleInput{
		Name:         "Scheduled After Manual",
		Enabled:      true,
		Mode:         models.BalanceModeAdd,
		Amount:       10,
		ScheduleType: models.ScheduleTypeDaily,
		Timezone:     "Asia/Shanghai",
		IntervalValue: 1,
		TimeOfDay:    "00:05:00",
		AnchorDate:   "2026-12-01",
		TargetScope:  models.TargetScopeSelected,
		SelectedUserIDs: []int64{41},
	})
	require.NoError(t, err)
	require.NotNil(t, rule.NextRunAt)

	// Start manual async operation
	run, err := svc.StartAdhocBalanceOperation(ctx, admin, BalanceOperationAdhocInput{
		ClientRequestID: "app-async-1",
		Mode:            models.BalanceModeAdd,
		Amount:          50,
		TargetScope:     models.TargetScopeSelected,
		SelectedUserIDs: []int64{41, 42},
	})
	require.NoError(t, err)
	require.Equal(t, models.BalanceRunStatusPending, run.Status)

	// Same client_request_id replays while pending
	replayed, err := svc.StartAdhocBalanceOperation(ctx, admin, BalanceOperationAdhocInput{
		ClientRequestID: "app-async-1",
		Mode:            models.BalanceModeAdd,
		Amount:          50,
		TargetScope:     models.TargetScopeSelected,
		SelectedUserIDs: []int64{41, 42},
	})
	require.NoError(t, err)
	require.Equal(t, run.ID, replayed.ID)

	// Different manual run rejected with ErrConflict while pending
	_, conflictErr := svc.StartBalanceScheduleRuleNow(ctx, admin, rule.ID, "rule-now-conflict")
	require.True(t, errors.Is(conflictErr, ErrConflict))
	require.Equal(t, "balance_operation_in_progress", StableReason(conflictErr))

	// Process manual run in background; pause right before user 42 finishes
	procErrCh := make(chan error, 1)
	go func() {
		procErrCh <- svc.ProcessPendingBalanceOperations(ctx)
	}()
	<-user42Entered

	// While user 42 is still blocked, live progress already reflects user 41 succeeded!
	midRun, err := svc.GetBalanceOperationRun(ctx, run.ID)
	require.NoError(t, err)
	require.Equal(t, models.BalanceRunStatusRunning, midRun.Status)
	require.Equal(t, 2, midRun.MatchedUsers)
	require.Equal(t, 1, midRun.SucceededUsers)
	require.InDelta(t, 50.0, midRun.TotalGrantedAmount, 0.001)

	// Meanwhile, a scheduled run due at 00:05:00 can enqueue cleanly without 409!
	svc.nowFunc = func() time.Time {
		return time.Date(2026, 12, 1, 0, 5, 10, 0, loc).UTC()
	}
	require.NoError(t, svc.EnqueueDueBalanceSchedules(ctx))

	var pendingScheduledCount int
	require.NoError(t, store.DB.QueryRowContext(ctx, `SELECT COUNT(1) FROM balance_operation_runs WHERE rule_id = ? AND status = ?`, rule.ID, models.BalanceRunStatusPending).Scan(&pendingScheduledCount))
	require.Equal(t, 1, pendingScheduledCount)

	// Release user 42 -> ProcessPendingBalanceOperations finishes manual run AND then drains queued scheduled run serially!
	close(releaseUser42)
	require.NoError(t, <-procErrCh)

	finalManual, err := svc.GetBalanceOperationRun(ctx, run.ID)
	require.NoError(t, err)
	require.Equal(t, models.BalanceRunStatusCompleted, finalManual.Status)
	require.Equal(t, 2, finalManual.SucceededUsers)
	require.InDelta(t, 60.0, mock.users[41].Balance, 0.001) // 50 from manual + 10 from queued scheduled run
	require.InDelta(t, 50.0, mock.users[42].Balance, 0.001)

	// Reusing client_request_id with mismatched payload returns ErrConflict(client_request_id_conflict)
	_, mismatchErr := svc.StartAdhocBalanceOperation(ctx, admin, BalanceOperationAdhocInput{
		ClientRequestID: "app-async-1",
		Mode:            models.BalanceModeAdd,
		Amount:          99,
		TargetScope:     models.TargetScopeSelected,
		SelectedUserIDs: []int64{41, 42},
	})
	require.True(t, errors.Is(mismatchErr, ErrConflict))
	require.Equal(t, "client_request_id_conflict", StableReason(mismatchErr))
}

func TestBalanceOperationsRetryIdempotencyAndIncompleteRecovery(t *testing.T) {
	store, err := db.Open("sqlite", ":memory:")
	require.NoError(t, err)
	t.Cleanup(func() { _ = store.Close() })
	require.NoError(t, store.Migrate(context.Background()))

	mock := newMockBalanceSub2API(
		[]sub2api.User{
			{ID: 51, Email: "u51@example.com", Role: "user", Status: "active", Balance: 0},
			{ID: 52, Email: "u52@example.com", Role: "user", Status: "active", Balance: 0},
		},
		nil,
	)
	mock.failNextBalance[51] = true
	srv := httptest.NewServer(mock.handler())
	defer srv.Close()

	svc := New(nil, store, sub2api.NewClient(srv.URL, "admin-key"), nil)
	ctx := context.Background()
	admin := &SessionUser{User: sub2api.User{ID: 1, Email: "admin@example.com", Role: "admin"}, IsAdmin: true}

	// Create run with client_request_id = "orig-req-51" -> user 51 fails, user 52 succeeds
	run, err := svc.RunAdhocBalanceOperation(ctx, admin, BalanceOperationAdhocInput{
		ClientRequestID: "orig-req-51",
		Mode:            models.BalanceModeAdd,
		Amount:          20,
		TargetScope:     models.TargetScopeSelected,
		SelectedUserIDs: []int64{51, 52},
	})
	require.NoError(t, err)
	require.Equal(t, models.BalanceRunStatusCompletedWithFailures, run.Status)

	// Attempting retry with original creation client_request_id must fail with client_request_id_conflict
	_, reuseOrigErr := svc.StartRetryFailedBalanceOperationRun(ctx, admin, run.ID, "orig-req-51")
	require.True(t, errors.Is(reuseOrigErr, ErrConflict))
	require.Equal(t, "client_request_id_conflict", StableReason(reuseOrigErr))

	// Retry with dedicated retry client_request_id preserves original client_request_id and replays cleanly
	_, err = svc.StartRetryFailedBalanceOperationRun(ctx, admin, run.ID, "retry-req-51")
	require.NoError(t, err)
	require.NoError(t, svc.ProcessPendingBalanceOperations(ctx))

	retriedReplay, err := svc.StartRetryFailedBalanceOperationRun(ctx, admin, run.ID, "retry-req-51")
	require.NoError(t, err)
	require.Equal(t, models.BalanceRunStatusCompleted, retriedReplay.Status)
	require.Equal(t, "orig-req-51", retriedReplay.ClientRequestID)
	require.Equal(t, "retry-req-51", retriedReplay.RetryClientRequestID)

	// Interrupted mid-run crash recovery: 1 detail inserted out of matched_users=3, scheduled rule updated,
	// and retrying that 1 failed detail marks the run failed (incomplete) instead of falsely completed.
	_, err = store.DB.ExecContext(ctx, `
INSERT INTO balance_schedule_rules (
  id, name, enabled, mode, amount, schedule_type, timezone, target_scope, created_at, updated_at
) VALUES (99, 'CrashRule', 1, 'add', 10, 'daily', 'Asia/Shanghai', 'all', '2026-12-01T00:00:00Z', '2026-12-01T00:00:00Z')
`)
	require.NoError(t, err)
	_, err = store.DB.ExecContext(ctx, `
INSERT INTO balance_operation_runs (
  id, run_key, rule_id, rule_name_snapshot, trigger_type, mode, amount, status, total_users, matched_users, started_at, created_at
) VALUES (999, 'crashed-partial', 99, 'CrashRule', 'scheduled', 'add', 10, 'running', 3, 3, '2026-12-01T00:00:00Z', '2026-12-01T00:00:00Z')
`)
	require.NoError(t, err)
	_, err = store.DB.ExecContext(ctx, `
INSERT INTO balance_operation_run_details (
  run_id, detail_key, upstream_user_id, email, balance_status, quota_reset_status, status, created_at, updated_at
) VALUES (999, 'crashed-partial:51', 51, 'u51@example.com', 'failed', 'not_requested', 'failed', '2026-12-01T00:00:00Z', '2026-12-01T00:00:00Z')
`)
	require.NoError(t, err)

	require.NoError(t, svc.RecoverStaleBalanceOperations(ctx))
	recoveredRule, err := svc.GetBalanceScheduleRule(ctx, 99)
	require.NoError(t, err)
	require.Equal(t, models.BalanceRunStatusFailed, recoveredRule.LastRunStatus)

	retriedCrashed, err := svc.RetryFailedBalanceOperationRun(ctx, admin, 999)
	require.NoError(t, err)
	require.Equal(t, models.BalanceRunStatusFailed, retriedCrashed.Status)
	require.Contains(t, retriedCrashed.ErrorMessage, "1/3")
}
