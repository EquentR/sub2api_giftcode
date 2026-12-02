package httpapi

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strconv"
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
	userListCalls int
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
			m.userListCalls++
			search := strings.ToLower(strings.TrimSpace(r.URL.Query().Get("search")))
			matched := make([]sub2api.User, 0)
			for _, id := range m.userOrder {
				u := *m.users[id]
				if search == "" || strings.Contains(strings.ToLower(u.Email), search) || strings.Contains(strings.ToLower(u.Username), search) {
					matched = append(matched, u)
				}
			}
			page, _ := strconv.Atoi(r.URL.Query().Get("page"))
			if page <= 0 {
				page = 1
			}
			pageSize, _ := strconv.Atoi(r.URL.Query().Get("page_size"))
			if pageSize <= 0 {
				pageSize = 100
			}
			total := len(matched)
			start := (page - 1) * pageSize
			var paged []sub2api.User
			if start >= total {
				paged = []sub2api.User{}
			} else {
				end := start + pageSize
				if end > total {
					end = total
				}
				paged = matched[start:end]
			}
			pages := 0
			if total > 0 {
				pages = (total + pageSize - 1) / pageSize
			}
			writeTestEnvelope(w, map[string]any{
				"items":     paged,
				"total":     total,
				"page":      page,
				"page_size": pageSize,
				"pages":     pages,
			})

		case r.Method == http.MethodGet && strings.HasPrefix(r.URL.Path, "/api/v1/admin/users/") && !strings.Contains(strings.TrimPrefix(r.URL.Path, "/api/v1/admin/users/"), "/"):
			var id int64
			_, _ = fmt.Sscanf(r.URL.Path, "/api/v1/admin/users/%d", &id)
			u := m.users[id]
			if u == nil {
				w.WriteHeader(http.StatusNotFound)
				_ = json.NewEncoder(w).Encode(map[string]any{"code": 404, "message": "not found"})
				return
			}
			writeTestEnvelope(w, u)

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
	svcCtx, cancelWorkers := context.WithCancel(context.Background())
	var wg sync.WaitGroup
	wg.Add(2)
	go func() {
		defer wg.Done()
		svc.RunBalanceOperationLoop(svcCtx)
	}()
	go func() {
		defer wg.Done()
		svc.RunPlatformQuotaLoop(svcCtx)
	}()
	t.Cleanup(func() {
		cancelWorkers()
		wg.Wait()
	})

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

	// Run schedule now -> returns 202 Accepted immediately; verify 409 conflict & idempotent replay & async completion
	runNowResp := doAuthJSONRequest(r, http.MethodPost, fmt.Sprintf("/api/admin/balance-schedules/%d/run-now", ruleEnv.Data.ID), adminToken, `{"client_request_id":"http-rule-req-1"}`)
	require.Equal(t, http.StatusAccepted, runNowResp.Code)
	var runEnv struct {
		Code int `json:"code"`
		Data struct {
			ID     int64  `json:"id"`
			Status string `json:"status"`
		} `json:"data"`
	}
	require.NoError(t, json.Unmarshal(runNowResp.Body.Bytes(), &runEnv))
	require.Positive(t, runEnv.Data.ID)

	// Replaying with the exact same client_request_id returns the existing run instead of conflicting.
	replayResp := doAuthJSONRequest(r, http.MethodPost, fmt.Sprintf("/api/admin/balance-schedules/%d/run-now", ruleEnv.Data.ID), adminToken, `{"client_request_id":"http-rule-req-1"}`)
	require.Equal(t, http.StatusAccepted, replayResp.Code)
	var replayEnv struct {
		Data struct {
			ID int64 `json:"id"`
		} `json:"data"`
	}
	require.NoError(t, json.Unmarshal(replayResp.Body.Bytes(), &replayEnv))
	require.Equal(t, runEnv.Data.ID, replayEnv.Data.ID)

	require.Eventually(t, func() bool {
		getResp := doAuthJSONRequest(r, http.MethodGet, fmt.Sprintf("/api/admin/balance-operations/runs/%d", runEnv.Data.ID), adminToken, "")
		if getResp.Code != http.StatusOK {
			return false
		}
		var env struct {
			Data struct {
				Status         string `json:"status"`
				SucceededUsers int    `json:"succeeded_users"`
			} `json:"data"`
		}
		if err := json.Unmarshal(getResp.Body.Bytes(), &env); err != nil {
			return false
		}
		return env.Data.Status == "completed" && env.Data.SucceededUsers == 2
	}, 5*time.Second, 20*time.Millisecond)
	require.Equal(t, 200.0, mock.users[2].Balance)
	require.Equal(t, 200.0, mock.users[3].Balance)

	// Sync single-user platform quota update returns 201 Created immediately; sync=true with all users rejected with 400.
	badSyncResp := doAuthJSONRequest(r, http.MethodPost, "/api/admin/platform-quotas/batch-set", adminToken, `{
		"sync":true,
		"patches":[{"platform":"openai","daily":{"op":"set","value":30},"weekly":{"op":"unchanged"},"monthly":{"op":"unchanged"}}],
		"target_scope":"all"
	}`)
	require.Equal(t, http.StatusBadRequest, badSyncResp.Code)

	syncSetResp := doAuthJSONRequest(r, http.MethodPost, "/api/admin/platform-quotas/batch-set", adminToken, `{
		"sync":true,
		"patches":[{"platform":"openai","daily":{"op":"set","value":30},"weekly":{"op":"unchanged"},"monthly":{"op":"unchanged"}}],
		"target_scope":"selected",
		"selected_user_ids":[2]
	}`)
	require.Equal(t, http.StatusCreated, syncSetResp.Code)
	require.Equal(t, 30.0, *mock.quotas[2][0].DailyLimitUSD)

	// Async platform quota batch returns 202 Accepted and completes via worker + GET /batches/:id
	asyncResetResp := doAuthJSONRequest(r, http.MethodPost, "/api/admin/platform-quotas/batch-reset", adminToken, `{
		"client_request_id":"http-pq-reset-1",
		"platforms":["openai"],
		"target_scope":"selected",
		"selected_user_ids":[2]
	}`)
	require.Equal(t, http.StatusAccepted, asyncResetResp.Code)
	var batchEnv struct {
		Data struct {
			ID int64 `json:"id"`
		} `json:"data"`
	}
	require.NoError(t, json.Unmarshal(asyncResetResp.Body.Bytes(), &batchEnv))
	require.Eventually(t, func() bool {
		getBatchResp := doAuthJSONRequest(r, http.MethodGet, fmt.Sprintf("/api/admin/platform-quotas/batches/%d", batchEnv.Data.ID), adminToken, "")
		if getBatchResp.Code != http.StatusOK {
			return false
		}
		var env struct {
			Data struct {
				Status         string `json:"status"`
				SucceededUsers int    `json:"succeeded_users"`
			} `json:"data"`
		}
		if err := json.Unmarshal(getBatchResp.Body.Bytes(), &env); err != nil {
			return false
		}
		return env.Data.Status == "completed" && env.Data.SucceededUsers == 1
	}, 5*time.Second, 20*time.Millisecond)

	// Query single user's platform quotas
	userQuotaResp := doAuthJSONRequest(r, http.MethodGet, "/api/admin/balance-mgmt/users/2/platform-quotas", adminToken, "")
	require.Equal(t, http.StatusOK, userQuotaResp.Code)
	require.Contains(t, userQuotaResp.Body.String(), `"daily_limit_usd":30`)

	// Query audit logs (verify client_ip preserved across async worker & invalid numeric queries rejected)
	auditResp := doAuthJSONRequest(r, http.MethodGet, "/api/admin/balance-mgmt/audit-logs?page=1&page_size=20", adminToken, "")
	require.Equal(t, http.StatusOK, auditResp.Code)
	require.Contains(t, auditResp.Body.String(), `"create_rule"`)
	require.Contains(t, auditResp.Body.String(), `"execute_run"`)
	require.Contains(t, auditResp.Body.String(), `"set_limits"`)
	require.Contains(t, auditResp.Body.String(), `"reset_windows"`)
	require.Contains(t, auditResp.Body.String(), `"client_ip":"192.0.2.1"`)

	require.Equal(t, http.StatusBadRequest, doAuthJSONRequest(r, http.MethodGet, "/api/admin/balance-operations/runs?rule_id=abc", adminToken, "").Code)
	require.Equal(t, http.StatusNotFound, doAuthJSONRequest(r, http.MethodGet, "/api/admin/balance-operations/runs/9999", adminToken, "").Code)
	require.Equal(t, http.StatusNotFound, doAuthJSONRequest(r, http.MethodGet, "/api/admin/balance-operations/runs/9999/details", adminToken, "").Code)
	require.Equal(t, http.StatusNotFound, doAuthJSONRequest(r, http.MethodGet, "/api/admin/platform-quotas/batches/9999", adminToken, "").Code)
	require.Equal(t, http.StatusNotFound, doAuthJSONRequest(r, http.MethodGet, "/api/admin/platform-quotas/batches/9999/details", adminToken, "").Code)
}

func TestBalanceMgmtHTTPAsyncConflictReturns409(t *testing.T) {
	gin.SetMode(gin.TestMode)
	store, err := db.Open("sqlite", ":memory:")
	require.NoError(t, err)
	t.Cleanup(func() { _ = store.Close() })
	require.NoError(t, store.Migrate(context.Background()))

	mock := newHTTPMockSub2API()
	entered := make(chan struct{})
	release := make(chan struct{})
	var enteredOnce sync.Once
	blockingSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
		if req.Method == http.MethodPost && strings.HasSuffix(req.URL.Path, "/balance") {
			enteredOnce.Do(func() { close(entered) })
			<-release
		}
		mock.handler().ServeHTTP(w, req)
	}))
	defer blockingSrv.Close()

	cfg := &config.RuntimeConfig{}
	cfg.Session.CookieSecret = "test-cookie-secret"
	svc := app.New(cfg, store, sub2api.NewClient(blockingSrv.URL, "admin-key"), mail.New(mail.Config{}))
	adminSess, err := svc.LoginWithAccessToken(context.Background(), "admin-token", nil)
	require.NoError(t, err)
	adminToken, err := sessionTokenFor(cfg.Session.CookieSecret, adminSess.Session.ID)
	require.NoError(t, err)

	loopCtx, cancelLoop := context.WithCancel(context.Background())
	var wg sync.WaitGroup
	wg.Add(1)
	go func() {
		defer wg.Done()
		svc.RunBalanceOperationLoop(loopCtx)
	}()
	t.Cleanup(func() {
		cancelLoop()
		wg.Wait()
	})

	r := NewRouter(cfg, svc)
	firstResp := doAuthJSONRequest(r, http.MethodPost, "/api/admin/balance-operations/run", adminToken, `{
		"client_request_id":"adhoc-lock-1",
		"mode":"add",
		"amount":10,
		"target_scope":"selected",
		"selected_user_ids":[2]
	}`)
	require.Equal(t, http.StatusAccepted, firstResp.Code)
	<-entered

	// Concurrent manual submission with a different client_request_id is rejected with 409 Conflict
	conflictResp := doAuthJSONRequest(r, http.MethodPost, "/api/admin/balance-operations/run", adminToken, `{
		"client_request_id":"adhoc-lock-2",
		"mode":"add",
		"amount":10,
		"target_scope":"selected",
		"selected_user_ids":[3]
	}`)
	require.Equal(t, http.StatusConflict, conflictResp.Code)
	require.Contains(t, conflictResp.Body.String(), `"balance_operation_in_progress"`)

	close(release)
	var firstEnv struct {
		Data struct {
			ID int64 `json:"id"`
		} `json:"data"`
	}
	require.NoError(t, json.Unmarshal(firstResp.Body.Bytes(), &firstEnv))
	require.Eventually(t, func() bool {
		getResp := doAuthJSONRequest(r, http.MethodGet, fmt.Sprintf("/api/admin/balance-operations/runs/%d", firstEnv.Data.ID), adminToken, "")
		return strings.Contains(getResp.Body.String(), `"status":"completed"`)
	}, 5*time.Second, 20*time.Millisecond)
}

func TestBalanceMgmtUsersPaginationSearchAndIDs(t *testing.T) {
	r, mock, adminToken, userToken := setupBalanceHTTPTestRouter(t)

	// Guard: unauthorized & non-admin rejected
	require.Equal(t, http.StatusUnauthorized, doAuthJSONRequest(r, http.MethodGet, "/api/admin/balance-mgmt/users", "", "").Code)
	mock.currentRole = "user"
	require.Equal(t, http.StatusForbidden, doAuthJSONRequest(r, http.MethodGet, "/api/admin/balance-mgmt/users", userToken, "").Code)
	mock.currentRole = "admin"

	// Validation guards
	require.Equal(t, http.StatusBadRequest, doAuthJSONRequest(r, http.MethodGet, "/api/admin/balance-mgmt/users?page=0", adminToken, "").Code)
	require.Equal(t, http.StatusBadRequest, doAuthJSONRequest(r, http.MethodGet, "/api/admin/balance-mgmt/users?page_size=-1", adminToken, "").Code)
	require.Equal(t, http.StatusBadRequest, doAuthJSONRequest(r, http.MethodGet, "/api/admin/balance-mgmt/users?ids=abc", adminToken, "").Code)
	require.Equal(t, http.StatusBadRequest, doAuthJSONRequest(r, http.MethodGet, "/api/admin/balance-mgmt/users?ids=2,0", adminToken, "").Code)

	mock.mu.Lock()
	mock.userListCalls = 0
	mock.mu.Unlock()

	type usersPageEnv struct {
		Code int `json:"code"`
		Data struct {
			Items            []app.UpstreamBalanceUserItem `json:"items"`
			Total            int64                         `json:"total"`
			Page             int                           `json:"page"`
			PageSize         int                           `json:"page_size"`
			Pages            int                           `json:"pages"`
			AllowedPlatforms []string                      `json:"allowed_platforms"`
		} `json:"data"`
	}

	// Page 1 (2 of 3 users) - single upstream request only
	resp1 := doAuthJSONRequest(r, http.MethodGet, "/api/admin/balance-mgmt/users?page=1&page_size=2", adminToken, "")
	require.Equal(t, http.StatusOK, resp1.Code)
	var p1 usersPageEnv
	require.NoError(t, json.Unmarshal(resp1.Body.Bytes(), &p1))
	require.Equal(t, int64(3), p1.Data.Total)
	require.Equal(t, 1, p1.Data.Page)
	require.Equal(t, 2, p1.Data.PageSize)
	require.Equal(t, 2, p1.Data.Pages)
	require.Len(t, p1.Data.Items, 2)
	require.Equal(t, int64(1), p1.Data.Items[0].ID)
	require.Equal(t, int64(2), p1.Data.Items[1].ID)
	require.NotEmpty(t, p1.Data.AllowedPlatforms)
	mock.mu.Lock()
	require.Equal(t, 1, mock.userListCalls)
	mock.mu.Unlock()

	// Page 2 (remaining 1 user)
	resp2 := doAuthJSONRequest(r, http.MethodGet, "/api/admin/balance-mgmt/users?page=2&page_size=2", adminToken, "")
	require.Equal(t, http.StatusOK, resp2.Code)
	var p2 usersPageEnv
	require.NoError(t, json.Unmarshal(resp2.Body.Bytes(), &p2))
	require.Equal(t, int64(3), p2.Data.Total)
	require.Equal(t, 2, p2.Data.Page)
	require.Len(t, p2.Data.Items, 1)
	require.Equal(t, int64(3), p2.Data.Items[0].ID)

	// Keyword search
	searchResp := doAuthJSONRequest(r, http.MethodGet, "/api/admin/balance-mgmt/users?page=1&page_size=10&search=bob", adminToken, "")
	require.Equal(t, http.StatusOK, searchResp.Code)
	var pSearch usersPageEnv
	require.NoError(t, json.Unmarshal(searchResp.Body.Bytes(), &pSearch))
	require.Equal(t, int64(1), pSearch.Data.Total)
	require.Len(t, pSearch.Data.Items, 1)
	require.Equal(t, "bob@example.com", pSearch.Data.Items[0].Email)

	// Numeric ID fallback search
	idSearchResp := doAuthJSONRequest(r, http.MethodGet, "/api/admin/balance-mgmt/users?page=1&page_size=10&search=2", adminToken, "")
	require.Equal(t, http.StatusOK, idSearchResp.Code)
	var pIDSearch usersPageEnv
	require.NoError(t, json.Unmarshal(idSearchResp.Body.Bytes(), &pIDSearch))
	require.Equal(t, int64(1), pIDSearch.Data.Total)
	require.Len(t, pIDSearch.Data.Items, 1)
	require.Equal(t, int64(2), pIDSearch.Data.Items[0].ID)

	// Hydrate explicit IDs (skips missing 999 cleanly without full user list scan)
	mock.mu.Lock()
	callsBeforeIDs := mock.userListCalls
	mock.mu.Unlock()
	idsResp := doAuthJSONRequest(r, http.MethodGet, "/api/admin/balance-mgmt/users?ids=2,999,3", adminToken, "")
	require.Equal(t, http.StatusOK, idsResp.Code)
	var pIDs usersPageEnv
	require.NoError(t, json.Unmarshal(idsResp.Body.Bytes(), &pIDs))
	require.Equal(t, int64(2), pIDs.Data.Total)
	require.Len(t, pIDs.Data.Items, 2)
	require.Equal(t, int64(2), pIDs.Data.Items[0].ID)
	require.Equal(t, int64(3), pIDs.Data.Items[1].ID)
	mock.mu.Lock()
	require.Equal(t, callsBeforeIDs, mock.userListCalls)
	mock.mu.Unlock()
}

func TestPlatformQuotaScheduleRuleHTTPEndpoints(t *testing.T) {
	r, mock, adminToken, userToken := setupBalanceHTTPTestRouter(t)

	// Guard: unauthorized & non-admin rejected
	require.Equal(t, http.StatusUnauthorized, doAuthJSONRequest(r, http.MethodGet, "/api/admin/platform-quotas/schedule-rule", "", "").Code)
	mock.currentRole = "user"
	require.Equal(t, http.StatusForbidden, doAuthJSONRequest(r, http.MethodGet, "/api/admin/platform-quotas/schedule-rule", userToken, "").Code)
	require.Equal(t, http.StatusForbidden, doAuthJSONRequest(r, http.MethodPut, "/api/admin/platform-quotas/schedule-rule", userToken, `{}`).Code)
	mock.currentRole = "admin"

	// Default unconfigured rule
	getResp := doAuthJSONRequest(r, http.MethodGet, "/api/admin/platform-quotas/schedule-rule", adminToken, "")
	require.Equal(t, http.StatusOK, getResp.Code)
	require.Contains(t, getResp.Body.String(), `"enabled":false`)
	require.Contains(t, getResp.Body.String(), `"interval_hours":1`)

	// Reject clear op and out-of-range interval_hours
	clearResp := doAuthJSONRequest(r, http.MethodPut, "/api/admin/platform-quotas/schedule-rule", adminToken, `{
		"enabled":true,
		"interval_hours":1,
		"timezone":"Asia/Shanghai",
		"patches":[{"platform":"openai","daily":{"op":"clear"},"weekly":{"op":"unchanged"},"monthly":{"op":"unchanged"}}],
		"target_scope":"all"
	}`)
	require.Equal(t, http.StatusBadRequest, clearResp.Code)

	badIntervalResp := doAuthJSONRequest(r, http.MethodPut, "/api/admin/platform-quotas/schedule-rule", adminToken, `{
		"enabled":true,
		"interval_hours":200,
		"timezone":"Asia/Shanghai",
		"patches":[{"platform":"openai","daily":{"op":"set","value":30},"weekly":{"op":"unchanged"},"monthly":{"op":"unchanged"}}],
		"target_scope":"all"
	}`)
	require.Equal(t, http.StatusBadRequest, badIntervalResp.Code)

	// Save valid single maintenance rule (fill missing openai daily=30, weekly=150)
	saveResp := doAuthJSONRequest(r, http.MethodPut, "/api/admin/platform-quotas/schedule-rule", adminToken, `{
		"enabled":true,
		"interval_hours":2,
		"timezone":"Asia/Shanghai",
		"patches":[{"platform":"openai","daily":{"op":"set","value":30},"weekly":{"op":"set","value":150},"monthly":{"op":"unchanged"}}],
		"target_scope":"all",
		"exclude_admin":true,
		"exclude_disabled":true
	}`)
	require.Equal(t, http.StatusOK, saveResp.Code)
	require.Contains(t, saveResp.Body.String(), `"enabled":true`)
	require.Contains(t, saveResp.Body.String(), `"interval_hours":2`)
	require.Contains(t, saveResp.Body.String(), `"next_run_at"`)

	// Trigger immediate backfill run via run-now -> preserves Alice's existing daily=20 while filling weekly=150, and fills Bob's daily=30 & weekly=150
	runNowResp := doAuthJSONRequest(r, http.MethodPost, "/api/admin/platform-quotas/schedule-rule/run-now", adminToken, `{"client_request_id":"pq-sched-run-now-1"}`)
	require.Equal(t, http.StatusAccepted, runNowResp.Code)
	var batchEnv struct {
		Data struct {
			ID          int64 `json:"id"`
			FillMissing bool  `json:"fill_missing"`
		} `json:"data"`
	}
	require.NoError(t, json.Unmarshal(runNowResp.Body.Bytes(), &batchEnv))
	require.True(t, batchEnv.Data.FillMissing)

	require.Eventually(t, func() bool {
		getBatchResp := doAuthJSONRequest(r, http.MethodGet, fmt.Sprintf("/api/admin/platform-quotas/batches/%d", batchEnv.Data.ID), adminToken, "")
		return strings.Contains(getBatchResp.Body.String(), `"status":"completed"`) && strings.Contains(getBatchResp.Body.String(), `"succeeded_users":2`)
	}, 5*time.Second, 20*time.Millisecond)

	mock.mu.Lock()
	aliceQuotas := mock.quotas[2]
	bobQuotas := mock.quotas[3]
	mock.mu.Unlock()
	require.Len(t, aliceQuotas, 1)
	require.NotNil(t, aliceQuotas[0].DailyLimitUSD)
	require.Equal(t, 20.0, *aliceQuotas[0].DailyLimitUSD)
	require.NotNil(t, aliceQuotas[0].WeeklyLimitUSD)
	require.Equal(t, 150.0, *aliceQuotas[0].WeeklyLimitUSD)
	require.Len(t, bobQuotas, 1)
	require.Equal(t, 30.0, *bobQuotas[0].DailyLimitUSD)
	require.Equal(t, 150.0, *bobQuotas[0].WeeklyLimitUSD)
}
