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

type mockOASub2API struct {
	mu            sync.Mutex
	users         []sub2api.User
	quotas        map[int64][]sub2api.PlatformQuota
	redeemCalls   []sub2api.CreateAndRedeemCodeInput
	resetCalls    []string
	failResetOnce map[string]bool
	failRedeem    bool
}

func (m *mockOASub2API) handler() http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		m.mu.Lock()
		defer m.mu.Unlock()

		switch {
		case r.Method == http.MethodGet && r.URL.Path == "/api/v1/admin/users":
			search := strings.ToLower(strings.TrimSpace(r.URL.Query().Get("search")))
			matched := make([]sub2api.User, 0)
			for _, u := range m.users {
				if search == "" || strings.Contains(strings.ToLower(u.Email), search) {
					matched = append(matched, u)
				}
			}
			writeJSONEnvelope(w, http.StatusOK, map[string]any{
				"items":     matched,
				"total":     len(matched),
				"page":      1,
				"page_size": 100,
				"pages":     1,
			})
		case r.Method == http.MethodPost && r.URL.Path == "/api/v1/admin/redeem-codes/create-and-redeem":
			if m.failRedeem {
				writeJSONError(w, http.StatusBadGateway, "upstream redeem down", "")
				return
			}
			raw, _ := io.ReadAll(r.Body)
			var body struct {
				Code   string  `json:"code"`
				Type   string  `json:"type"`
				Value  float64 `json:"value"`
				UserID int64   `json:"user_id"`
				Notes  string  `json:"notes"`
			}
			_ = json.Unmarshal(raw, &body)
			m.redeemCalls = append(m.redeemCalls, sub2api.CreateAndRedeemCodeInput{
				Code:   body.Code,
				Type:   body.Type,
				Value:  body.Value,
				UserID: body.UserID,
				Notes:  body.Notes,
			})
			for i := range m.users {
				if m.users[i].ID == body.UserID {
					m.users[i].Balance += body.Value
				}
			}
			now := time.Now().UTC()
			writeJSONEnvelope(w, http.StatusOK, map[string]any{
				"redeem_code": sub2api.RedeemCode{
					ID:     777,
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
			if m.failResetOnce[key] {
				delete(m.failResetOnce, key)
				writeJSONError(w, http.StatusBadGateway, "reset temporary error", "")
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

func TestOASecretLifecycleAndAuthentication(t *testing.T) {
	store, err := db.Open("sqlite", ":memory:")
	require.NoError(t, err)
	t.Cleanup(func() { _ = store.Close() })
	require.NoError(t, store.Migrate(context.Background()))

	svc := New(nil, store, nil, nil)
	admin := &SessionUser{User: sub2api.User{ID: 1, Email: "admin@example.com", Role: "admin"}, IsAdmin: true}
	ctx := context.Background()

	// Create
	created, err := svc.CreateOASecret(ctx, admin, OASecretCreateInput{
		Name:        "OA Prod",
		Description: "Production OA workflow",
	})
	require.NoError(t, err)
	require.True(t, strings.HasPrefix(created.PlainSecret, "sk_oa_"))
	require.Equal(t, models.OASecretStatusActive, created.Secret.Status)
	require.NotEmpty(t, created.Secret.SecretPrefix)

	// Auth succeeds
	authed, err := svc.AuthenticateOASecret(ctx, created.PlainSecret)
	require.NoError(t, err)
	require.Equal(t, created.Secret.ID, authed.ID)

	// Update name/description
	updated, err := svc.UpdateOASecret(ctx, admin, created.Secret.ID, OASecretCreateInput{
		Name:        "OA Prod v2",
		Description: "Updated",
	})
	require.NoError(t, err)
	require.Equal(t, "OA Prod v2", updated.Name)

	// Disable blocks auth with ErrForbidden
	_, err = svc.SetOASecretStatus(ctx, admin, created.Secret.ID, models.OASecretStatusDisabled)
	require.NoError(t, err)
	_, err = svc.AuthenticateOASecret(ctx, created.PlainSecret)
	require.True(t, errors.Is(err, ErrForbidden))

	// Re-enable works
	_, err = svc.SetOASecretStatus(ctx, admin, created.Secret.ID, models.OASecretStatusActive)
	require.NoError(t, err)
	_, err = svc.AuthenticateOASecret(ctx, created.PlainSecret)
	require.NoError(t, err)

	// Revoke is permanent
	revoked, err := svc.RevokeOASecret(ctx, admin, created.Secret.ID)
	require.NoError(t, err)
	require.Equal(t, models.OASecretStatusRevoked, revoked.Status)
	require.NotNil(t, revoked.RevokedAt)
	_, err = svc.SetOASecretStatus(ctx, admin, created.Secret.ID, models.OASecretStatusActive)
	require.True(t, errors.Is(err, ErrConflict))
	_, err = svc.AuthenticateOASecret(ctx, created.PlainSecret)
	require.True(t, errors.Is(err, ErrForbidden))

	// Unknown secret -> ErrUnauthorized
	_, err = svc.AuthenticateOASecret(ctx, "sk_oa_invalid")
	require.True(t, errors.Is(err, ErrUnauthorized))

	// Delete removes secret
	require.NoError(t, svc.DeleteOASecret(ctx, admin, created.Secret.ID))
	secrets, err := svc.ListOASecrets(ctx)
	require.NoError(t, err)
	require.Empty(t, secrets)

	// Audit logs recorded for create, update, disable, enable, revoke, delete = 6
	audits, err := svc.ListBalanceMgmtAuditLogs(ctx, BalanceMgmtAuditFilter{
		Category: models.AuditCategoryOASecret,
	})
	require.NoError(t, err)
	require.Equal(t, int64(6), audits.Total)
}

func TestOAMonthlyStatsAndIdempotentRechargeWithPartialRetry(t *testing.T) {
	store, err := db.Open("sqlite", ":memory:")
	require.NoError(t, err)
	t.Cleanup(func() { _ = store.Close() })
	require.NoError(t, store.Migrate(context.Background()))

	daily := 20.0
	mock := &mockOASub2API{
		users: []sub2api.User{
			{ID: 42, Email: "alice@example.com", Username: "alice", Role: "user", Status: "active", Balance: 15.0},
			{ID: 43, Email: "super-alice@example.com", Username: "super", Role: "user", Status: "active", Balance: 99.0},
		},
		quotas: map[int64][]sub2api.PlatformQuota{
			42: {
				{Platform: "openai", DailyLimitUSD: &daily},
				{Platform: "anthropic", DailyLimitUSD: &daily},
			},
		},
		failResetOnce: map[string]bool{
			"42:anthropic:weekly": true,
		},
	}
	srv := httptest.NewServer(mock.handler())
	defer srv.Close()

	svc := New(nil, store, sub2api.NewClient(srv.URL, "admin-key"), nil)
	loc, _ := time.LoadLocation("Asia/Shanghai")
	now := time.Date(2026, 12, 1, 10, 0, 0, 0, loc).UTC()
	svc.nowFunc = func() time.Time { return now }

	admin := &SessionUser{User: sub2api.User{ID: 1, Email: "admin@example.com", Role: "admin"}, IsAdmin: true}
	ctx := context.Background()

	// Create a consumed web-UI redeem_access_request in DB to prove monthly OA stats ONLY counts OA recharges!
	_, err = store.DB.ExecContext(ctx, `
INSERT INTO redeem_access_requests (
  requestor_upstream_user_id, requestor_email, requestor_username, tier_id, code_type, tier_label,
  amount, pay_amount_cny, status, approval_token_hash, approval_token_expires_at, consumed_at, created_at, updated_at
) VALUES (42, 'alice@example.com', 'alice', 1, 'balance', 'Web Topup', 50, 50, 'consumed', 'h', ?, ?, ?, ?)
`, formatTime(now), formatTime(now), formatTime(now), formatTime(now))
	require.NoError(t, err)

	secRes, err := svc.CreateOASecret(ctx, admin, OASecretCreateInput{Name: "OA Flow"})
	require.NoError(t, err)

	// Non-existent user stats returns user_exists=false without error
	missingStats, err := svc.QueryOAMonthlyBalanceStats(ctx, &secRes.Secret, "nobody@example.com", "")
	require.NoError(t, err)
	require.False(t, missingStats.UserExists)
	require.Equal(t, 0, missingStats.MonthlySuccessCount)

	// Existing user initial stats: 0 OA count despite web request
	stats0, err := svc.QueryOAMonthlyBalanceStats(ctx, &secRes.Secret, "ALICE@example.com", "")
	require.NoError(t, err)
	require.True(t, stats0.UserExists)
	require.Equal(t, int64(42), stats0.UpstreamUserID)
	require.Equal(t, 15.0, stats0.CurrentBalance)
	require.Equal(t, 0, stats0.MonthlySuccessCount)

	// Recharge #1 with reset_platform_quotas=true and NO reset_platforms -> resets ALL configured platforms (openai + anthropic)
	// Mock fails anthropic:weekly once -> returns partial_success error while balance IS credited!
	longOrderNo := "OA-ORDER-VERY-LONG-IDENTIFIER-20261201-000001-EXTRA"
	res1, err := svc.ExecuteOABalanceRecharge(ctx, &secRes.Secret, OABalanceRechargeInput{
		OrderNo:             longOrderNo,
		Email:               "alice@example.com",
		Amount:              50,
		ResetPlatformQuotas: true,
		Note:                "加班额度申请",
	})
	require.Error(t, err)
	require.NotNil(t, res1)
	require.Equal(t, models.OARechargeStatusPartialSuccess, res1.Status)
	require.Equal(t, 65.0, mock.users[0].Balance)
	require.Len(t, mock.redeemCalls, 1)
	require.LessOrEqual(t, len(mock.redeemCalls[0].Code), 32)
	require.Contains(t, mock.redeemCalls[0].Notes, longOrderNo)

	// Retry same order_no -> MUST NOT call CreateAndRedeemCode again! Only completes quota reset.
	resRetry, err := svc.ExecuteOABalanceRecharge(ctx, &secRes.Secret, OABalanceRechargeInput{
		OrderNo:             longOrderNo,
		Email:               "alice@example.com",
		Amount:              50,
		ResetPlatformQuotas: true,
		Note:                "加班额度申请",
	})
	require.NoError(t, err)
	require.Equal(t, models.OARechargeStatusSucceeded, resRetry.Status)
	require.False(t, resRetry.IdempotentReplay)
	require.Equal(t, 65.0, mock.users[0].Balance)
	require.Len(t, mock.redeemCalls, 1)
	require.Equal(t, 1, resRetry.MonthlySuccessCount)
	require.Equal(t, 50.0, resRetry.MonthlySuccessAmount)

	// Replay same order_no again -> idempotent_replay=true, no upstream calls
	callsBeforeReplay := len(mock.resetCalls)
	resReplay, err := svc.ExecuteOABalanceRecharge(ctx, &secRes.Secret, OABalanceRechargeInput{
		OrderNo:             longOrderNo,
		Email:               "alice@example.com",
		Amount:              50,
		ResetPlatformQuotas: true,
	})
	require.NoError(t, err)
	require.True(t, resReplay.IdempotentReplay)
	require.Len(t, mock.redeemCalls, 1)
	require.Equal(t, callsBeforeReplay, len(mock.resetCalls))

	// Same order_no with different amount -> ErrConflict
	_, err = svc.ExecuteOABalanceRecharge(ctx, &secRes.Secret, OABalanceRechargeInput{
		OrderNo:             longOrderNo,
		Email:               "alice@example.com",
		Amount:              80,
		ResetPlatformQuotas: true,
	})
	require.True(t, errors.Is(err, ErrConflict))

	// Custom timezone America/New_York at 2026-12-01 10:00 CST (= 2026-11-30 21:00 EST -> November 2026)
	statsNYNov, err := svc.QueryOAMonthlyBalanceStats(ctx, &secRes.Secret, "alice@example.com", "America/New_York")
	require.NoError(t, err)
	require.Equal(t, "2026-11", statsNYNov.Month)
	require.Equal(t, 1, statsNYNov.MonthlySuccessCount)
	require.Equal(t, 50.0, statsNYNov.MonthlySuccessAmount)

	// Next calendar month (2027-01 in UTC+8) resets monthly stats to 0 in UTC+8,
	// while America/New_York is 2026-12-31 11:05 EST (December 2026, where no recharge occurred).
	now = time.Date(2027, 1, 1, 0, 5, 0, 0, loc).UTC()
	statsNextMonth, err := svc.QueryOAMonthlyBalanceStats(ctx, &secRes.Secret, "alice@example.com", "")
	require.NoError(t, err)
	require.Equal(t, "2027-01", statsNextMonth.Month)
	require.Equal(t, 0, statsNextMonth.MonthlySuccessCount)

	statsNYDec, err := svc.QueryOAMonthlyBalanceStats(ctx, &secRes.Secret, "alice@example.com", "America/New_York")
	require.NoError(t, err)
	require.Equal(t, "2026-12", statsNYDec.Month)
	require.Equal(t, 0, statsNYDec.MonthlySuccessCount)
}
