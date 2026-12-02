package httpapi

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/require"

	"sub2api-giftcode/backend/internal/app"
	"sub2api-giftcode/backend/internal/config"
	"sub2api-giftcode/backend/internal/db"
	"sub2api-giftcode/backend/internal/mail"
	"sub2api-giftcode/backend/internal/sub2api"
)

type httpMockSub2API struct {
	mu            sync.Mutex
	users         map[int64]*sub2api.User
	userOrder     []int64
	quotas        map[int64][]sub2api.PlatformQuota
	currentRole   string
	failResetOnce bool
}

func newHTTPMockSub2API() *httpMockSub2API {
	daily := 20.0
	return &httpMockSub2API{
		currentRole: "admin",
		users: map[int64]*sub2api.User{
			1: {ID: 1, Email: "admin@example.com", Username: "admin", Role: "admin", Status: "active", Balance: 100},
			2: {ID: 2, Email: "alice@example.com", Username: "alice", Role: "user", Status: "active", Balance: 15},
			3: {ID: 3, Email: "bob@example.com", Username: "bob", Role: "user", Status: "active", Balance: -0.45},
		},
		userOrder: []int64{1, 2, 3},
		quotas: map[int64][]sub2api.PlatformQuota{
			2: {{Platform: "openai", DailyLimitUSD: &daily}},
		},
	}
}

func (m *httpMockSub2API) handler() http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		m.mu.Lock()
		defer m.mu.Unlock()

		switch {
		case r.URL.Path == "/api/v1/auth/me":
			if m.currentRole == "user" {
				writeTestEnvelope(w, sub2api.User{ID: 2, Email: "alice@example.com", Username: "alice", Role: "user", Status: "active"})
				return
			}
			writeTestEnvelope(w, sub2api.User{ID: 1, Email: "admin@example.com", Username: "admin", Role: "admin", Status: "active"})

		case r.Method == http.MethodGet && r.URL.Path == "/api/v1/admin/users":
			search := strings.ToLower(strings.TrimSpace(r.URL.Query().Get("search")))
			items := make([]sub2api.User, 0)
			for _, id := range m.userOrder {
				u := *m.users[id]
				if search == "" || strings.Contains(strings.ToLower(u.Email), search) {
					items = append(items, u)
				}
			}
			writeTestEnvelope(w, map[string]any{
				"items":     items,
				"total":     len(items),
				"page":      1,
				"page_size": 100,
				"pages":     1,
			})

		case r.Method == http.MethodGet && strings.HasPrefix(r.URL.Path, "/api/v1/admin/users/") && !strings.Contains(strings.TrimPrefix(r.URL.Path, "/api/v1/admin/users/"), "/"):
			var id int64
			_, _ = fmt.Sscanf(r.URL.Path, "/api/v1/admin/users/%d", &id)
			writeTestEnvelope(w, m.users[id])

		case r.Method == http.MethodPost && strings.HasSuffix(r.URL.Path, "/balance"):
			var id int64
			_, _ = fmt.Sscanf(r.URL.Path, "/api/v1/admin/users/%d/balance", &id)
			raw, _ := io.ReadAll(r.Body)
			var body struct {
				Balance   float64 `json:"balance"`
				Operation string  `json:"operation"`
			}
			_ = json.Unmarshal(raw, &body)
			u := m.users[id]
			switch body.Operation {
			case "set":
				u.Balance = body.Balance
			case "add":
				u.Balance += body.Balance
			case "subtract":
				u.Balance -= body.Balance
			}
			writeTestEnvelope(w, u)

		case r.Method == http.MethodPost && r.URL.Path == "/api/v1/admin/redeem-codes/create-and-redeem":
			raw, _ := io.ReadAll(r.Body)
			var body struct {
				Code   string  `json:"code"`
				Type   string  `json:"type"`
				Value  float64 `json:"value"`
				UserID int64   `json:"user_id"`
			}
			_ = json.Unmarshal(raw, &body)
			u := m.users[body.UserID]
			u.Balance += body.Value
			now := time.Now().UTC()
			writeTestEnvelope(w, map[string]any{
				"redeem_code": sub2api.RedeemCode{
					ID:     888,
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
			writeTestEnvelope(w, map[string]any{"platform_quotas": m.quotas[id]})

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
			writeTestEnvelope(w, map[string]any{"platform_quotas": updated})

		case r.Method == http.MethodPost && strings.HasSuffix(r.URL.Path, "/platform-quotas/reset"):
			var id int64
			_, _ = fmt.Sscanf(r.URL.Path, "/api/v1/admin/users/%d/platform-quotas/reset", &id)
			if m.failResetOnce {
				m.failResetOnce = false
				w.Header().Set("Content-Type", "application/json")
				w.WriteHeader(http.StatusBadGateway)
				_ = json.NewEncoder(w).Encode(map[string]any{"code": 502, "message": "reset failed"})
				return
			}
			writeTestEnvelope(w, map[string]any{"platform_quotas": m.quotas[id]})

		default:
			http.NotFound(w, r)
		}
	})
}

func setupBalanceHTTPTestRouter(t *testing.T) (*gin.Engine, *httpMockSub2API, string, string) {
	t.Helper()
	gin.SetMode(gin.TestMode)
	store, err := db.Open("sqlite", ":memory:")
	require.NoError(t, err)
	t.Cleanup(func() { _ = store.Close() })
	require.NoError(t, store.Migrate(context.Background()))

	mock := newHTTPMockSub2API()
	upstream := httptest.NewServer(mock.handler())
	t.Cleanup(upstream.Close)

	cfg := &config.RuntimeConfig{}
	cfg.Session.CookieSecret = "test-cookie-secret"
	svc := app.New(cfg, store, sub2api.NewClient(upstream.URL, "admin-key"), mail.New(mail.Config{}))

	mock.currentRole = "admin"
	adminSess, err := svc.LoginWithAccessToken(context.Background(), "admin-token", nil)
	require.NoError(t, err)
	adminToken, err := sessionTokenFor(cfg.Session.CookieSecret, adminSess.Session.ID)
	require.NoError(t, err)

	mock.currentRole = "user"
	userSess, err := svc.LoginWithAccessToken(context.Background(), "user-token", nil)
	require.NoError(t, err)
	userToken, err := sessionTokenFor(cfg.Session.CookieSecret, userSess.Session.ID)
	require.NoError(t, err)

	mock.currentRole = "admin"
	return NewRouter(cfg, svc), mock, adminToken, userToken
}

func doAuthJSONRequest(r http.Handler, method, path, token, body string) *httptest.ResponseRecorder {
	req := httptest.NewRequest(method, path, strings.NewReader(body))
	if body != "" {
		req.Header.Set("Content-Type", "application/json")
	}
	if token != "" {
		req.Header.Set("Authorization", "Bearer "+token)
	}
	w := httptest.NewRecorder()
	r.ServeHTTP(w, req)
	return w
}

func TestBalanceManagementAdminHTTPRoutesAndAuth(t *testing.T) {
	r, mock, adminToken, userToken := setupBalanceHTTPTestRouter(t)

	// Auth & Admin guard
	require.Equal(t, http.StatusUnauthorized, doAuthJSONRequest(r, http.MethodGet, "/api/admin/balance-schedules", "", "").Code)
	mock.currentRole = "user"
	require.Equal(t, http.StatusForbidden, doAuthJSONRequest(r, http.MethodGet, "/api/admin/balance-schedules", userToken, "").Code)
	mock.currentRole = "admin"

	// Preview next runs
	previewResp := doAuthJSONRequest(r, http.MethodPost, "/api/admin/balance-schedules/preview-next-runs", adminToken, `{
		"schedule_type":"monthly",
		"timezone":"Asia/Shanghai",
		"day_of_month":31,
		"time_of_day":"00:00:00"
	}`)
	require.Equal(t, http.StatusOK, previewResp.Code)
	var previewEnv struct {
		Code int `json:"code"`
		Data struct {
			NextRuns []app.BalanceScheduleNextRunPreview `json:"next_runs"`
		} `json:"data"`
	}
	require.NoError(t, json.Unmarshal(previewResp.Body.Bytes(), &previewEnv))
	require.Len(t, previewEnv.Data.NextRuns, 5)

	// Create schedule rule
	createRuleResp := doAuthJSONRequest(r, http.MethodPost, "/api/admin/balance-schedules", adminToken, `{
		"name":"每月200重置",
		"enabled":true,
		"mode":"reset_set",
		"amount":200,
		"schedule_type":"monthly",
		"timezone":"Asia/Shanghai",
		"day_of_month":1,
		"time_of_day":"00:00:00",
		"target_scope":"all",
		"exclude_admin":true,
		"exclude_disabled":true,
		"reset_platform_quotas":true
	}`)
	require.Equal(t, http.StatusCreated, createRuleResp.Code)
	var ruleEnv struct {
		Code int `json:"code"`
		Data struct {
			ID int64 `json:"id"`
		} `json:"data"`
	}
	require.NoError(t, json.Unmarshal(createRuleResp.Body.Bytes(), &ruleEnv))
	require.Positive(t, ruleEnv.Data.ID)

	// Run schedule now
	runNowResp := doAuthJSONRequest(r, http.MethodPost, fmt.Sprintf("/api/admin/balance-schedules/%d/run-now", ruleEnv.Data.ID), adminToken, ``)
	require.Equal(t, http.StatusOK, runNowResp.Code)
	require.Equal(t, 200.0, mock.users[2].Balance)
	require.Equal(t, 200.0, mock.users[3].Balance)

	// Batch set platform quotas
	batchSetResp := doAuthJSONRequest(r, http.MethodPost, "/api/admin/platform-quotas/batch-set", adminToken, `{
		"patches":[{"platform":"openai","daily":{"op":"set","value":30},"weekly":{"op":"unchanged"},"monthly":{"op":"unchanged"}}],
		"target_scope":"selected",
		"selected_user_ids":[2]
	}`)
	require.Equal(t, http.StatusCreated, batchSetResp.Code)
	require.Equal(t, 30.0, *mock.quotas[2][0].DailyLimitUSD)

	// Query single user's platform quotas
	userQuotaResp := doAuthJSONRequest(r, http.MethodGet, "/api/admin/balance-mgmt/users/2/platform-quotas", adminToken, "")
	require.Equal(t, http.StatusOK, userQuotaResp.Code)
	require.Contains(t, userQuotaResp.Body.String(), `"daily_limit_usd":30`)

	// Query audit logs (verify client_ip populated & invalid numeric queries rejected)
	auditResp := doAuthJSONRequest(r, http.MethodGet, "/api/admin/balance-mgmt/audit-logs?page=1&page_size=20", adminToken, "")
	require.Equal(t, http.StatusOK, auditResp.Code)
	require.Contains(t, auditResp.Body.String(), `"create_rule"`)
	require.Contains(t, auditResp.Body.String(), `"set_limits"`)
	require.Contains(t, auditResp.Body.String(), `"client_ip":"192.0.2.1"`)

	require.Equal(t, http.StatusBadRequest, doAuthJSONRequest(r, http.MethodGet, "/api/admin/balance-operations/runs?rule_id=abc", adminToken, "").Code)
	require.Equal(t, http.StatusNotFound, doAuthJSONRequest(r, http.MethodGet, "/api/admin/balance-operations/runs/9999/details", adminToken, "").Code)
	require.Equal(t, http.StatusNotFound, doAuthJSONRequest(r, http.MethodGet, "/api/admin/platform-quotas/batches/9999/details", adminToken, "").Code)
}
