package httpapi

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/stretchr/testify/require"
)

func TestExternalOAHTTPIntegrationAndAuditLogging(t *testing.T) {
	r, mock, adminToken, _ := setupBalanceHTTPTestRouter(t)

	// 1. Admin creates OA app_secret
	createSecretResp := doAuthJSONRequest(r, http.MethodPost, "/api/admin/oa-secrets", adminToken, `{
		"name":"OA Prod",
		"description":"HR/OA system"
	}`)
	require.Equal(t, http.StatusCreated, createSecretResp.Code)
	var secretEnv struct {
		Code int `json:"code"`
		Data struct {
			Secret struct {
				ID int64 `json:"id"`
			} `json:"secret"`
			PlainSecret string `json:"plain_secret"`
		} `json:"data"`
	}
	require.NoError(t, json.Unmarshal(createSecretResp.Body.Bytes(), &secretEnv))
	plainSecret := secretEnv.Data.PlainSecret
	require.True(t, strings.HasPrefix(plainSecret, "sk_oa_"))

	// 2. Unauthorized without secret
	unauthReq := httptest.NewRequest(http.MethodGet, "/api/external/oa/balance/monthly-stats?email=alice@example.com", nil)
	unauthW := httptest.NewRecorder()
	r.ServeHTTP(unauthW, unauthReq)
	require.Equal(t, http.StatusUnauthorized, unauthW.Code)

	// 3. GET monthly-stats with X-App-Secret
	statsReq := httptest.NewRequest(http.MethodGet, "/api/external/oa/balance/monthly-stats?email=alice@example.com", nil)
	statsReq.Header.Set("X-App-Secret", plainSecret)
	statsW := httptest.NewRecorder()
	r.ServeHTTP(statsW, statsReq)
	require.Equal(t, http.StatusOK, statsW.Code)
	require.Contains(t, statsW.Body.String(), `"monthly_success_count":0`)
	require.Contains(t, statsW.Body.String(), `"current_balance":15`)

	// 4. POST recharge with app_secret in Authorization: Bearer
	rechargeBody := `{"order_no":"OA-HTTP-001","email":"alice@example.com","amount":50,"reset_platform_quotas":true,"note":"审批通过"}`
	rechargeReq := httptest.NewRequest(http.MethodPost, "/api/external/oa/balance/recharge", strings.NewReader(rechargeBody))
	rechargeReq.Header.Set("Content-Type", "application/json")
	rechargeReq.Header.Set("Authorization", "Bearer "+plainSecret)
	rechargeW := httptest.NewRecorder()
	r.ServeHTTP(rechargeW, rechargeReq)
	require.Equal(t, http.StatusOK, rechargeW.Code)
	require.Equal(t, 65.0, mock.users[2].Balance)
	require.Contains(t, rechargeW.Body.String(), `"monthly_success_count":1`)
	require.Contains(t, rechargeW.Body.String(), `"quota_reset_status":"succeeded"`)

	// 5. POST recharge with case-insensitive "App_Secret" inside JSON body (replay same order) -> secret redacted from call logs
	bodyAuthReq := httptest.NewRequest(http.MethodPost, "/api/external/oa/balance/recharge", strings.NewReader(fmt.Sprintf(`{"App_Secret":%q,"order_no":"OA-HTTP-001","email":"alice@example.com","amount":50,"reset_platform_quotas":true}`, plainSecret)))
	bodyAuthReq.Header.Set("Content-Type", "application/json")
	bodyAuthW := httptest.NewRecorder()
	r.ServeHTTP(bodyAuthW, bodyAuthReq)
	require.Equal(t, http.StatusOK, bodyAuthW.Code)
	require.Contains(t, bodyAuthW.Body.String(), `"idempotent_replay":true`)
	require.Equal(t, 65.0, mock.users[2].Balance)

	// 5b. "Bearer<secret>" without whitespace must be rejected as 401
	badBearerReq := httptest.NewRequest(http.MethodGet, "/api/external/oa/balance/monthly-stats?email=alice@example.com", nil)
	badBearerReq.Header.Set("Authorization", "Bearer"+plainSecret)
	badBearerW := httptest.NewRecorder()
	r.ServeHTTP(badBearerW, badBearerReq)
	require.Equal(t, http.StatusUnauthorized, badBearerW.Code)

	// 6. Disable secret -> 403
	disableResp := doAuthJSONRequest(r, http.MethodPost, fmt.Sprintf("/api/admin/oa-secrets/%d/status", secretEnv.Data.Secret.ID), adminToken, `{"status":"disabled"}`)
	require.Equal(t, http.StatusOK, disableResp.Code)
	disReq := httptest.NewRequest(http.MethodPost, "/api/external/oa/balance/monthly-stats", strings.NewReader(`{"email":"alice@example.com"}`))
	disReq.Header.Set("Content-Type", "application/json")
	disReq.Header.Set("X-App-Secret", plainSecret)
	disW := httptest.NewRecorder()
	r.ServeHTTP(disW, disReq)
	require.Equal(t, http.StatusForbidden, disW.Code)

	// 7. Admin checks OA recharge list and OA API call logs (all 5 external calls logged, plain secret NOT leaked)
	rechargesResp := doAuthJSONRequest(r, http.MethodGet, "/api/admin/oa-recharges?order_no=OA-HTTP-001", adminToken, "")
	require.Equal(t, http.StatusOK, rechargesResp.Code)
	require.Contains(t, rechargesResp.Body.String(), `"OA-HTTP-001"`)

	logsResp := doAuthJSONRequest(r, http.MethodGet, "/api/admin/oa-call-logs?page=1&page_size=20", adminToken, "")
	require.Equal(t, http.StatusOK, logsResp.Code)
	require.NotContains(t, logsResp.Body.String(), plainSecret)
	var logsEnv struct {
		Data struct {
			Total int64 `json:"total"`
		} `json:"data"`
	}
	require.NoError(t, json.Unmarshal(logsResp.Body.Bytes(), &logsEnv))
	require.Equal(t, int64(6), logsEnv.Data.Total)

	// Verify 413 Request Entity Too Large and invalid integer query parameters return 400
	oversized := strings.Repeat("a", (1<<20)+16)
	tooLargeReq := httptest.NewRequest(http.MethodPost, "/api/external/oa/balance/recharge", strings.NewReader(oversized))
	tooLargeReq.Header.Set("X-App-Secret", plainSecret)
	tooLargeW := httptest.NewRecorder()
	r.ServeHTTP(tooLargeW, tooLargeReq)
	require.Equal(t, http.StatusRequestEntityTooLarge, tooLargeW.Code)

	require.Equal(t, http.StatusBadRequest, doAuthJSONRequest(r, http.MethodGet, "/api/admin/oa-call-logs?http_status=abc", adminToken, "").Code)

	// Re-enable secret and verify HTTP 404 (missing user), 409 (order_no param conflict), and 502 partial_success with data payload
	enableResp := doAuthJSONRequest(r, http.MethodPost, fmt.Sprintf("/api/admin/oa-secrets/%d/status", secretEnv.Data.Secret.ID), adminToken, `{"status":"active"}`)
	require.Equal(t, http.StatusOK, enableResp.Code)

	notFoundReq := httptest.NewRequest(http.MethodPost, "/api/external/oa/balance/recharge", strings.NewReader(`{"order_no":"OA-HTTP-404","email":"nobody@example.com","amount":10}`))
	notFoundReq.Header.Set("Content-Type", "application/json")
	notFoundReq.Header.Set("X-App-Secret", plainSecret)
	notFoundW := httptest.NewRecorder()
	r.ServeHTTP(notFoundW, notFoundReq)
	require.Equal(t, http.StatusNotFound, notFoundW.Code)
	require.Contains(t, notFoundW.Body.String(), `"upstream_user_not_found"`)

	conflictReq := httptest.NewRequest(http.MethodPost, "/api/external/oa/balance/recharge", strings.NewReader(`{"order_no":"OA-HTTP-001","email":"alice@example.com","amount":99}`))
	conflictReq.Header.Set("Content-Type", "application/json")
	conflictReq.Header.Set("X-App-Secret", plainSecret)
	conflictW := httptest.NewRecorder()
	r.ServeHTTP(conflictW, conflictReq)
	require.Equal(t, http.StatusConflict, conflictW.Code)
	require.Contains(t, conflictW.Body.String(), `"order_no_parameter_mismatch"`)

	mock.mu.Lock()
	mock.failResetOnce = true
	mock.mu.Unlock()
	partialReq := httptest.NewRequest(http.MethodPost, "/api/external/oa/balance/recharge", strings.NewReader(`{"order_no":"OA-HTTP-PARTIAL","email":"alice@example.com","amount":10,"reset_platform_quotas":true}`))
	partialReq.Header.Set("Content-Type", "application/json")
	partialReq.Header.Set("X-App-Secret", plainSecret)
	partialW := httptest.NewRecorder()
	r.ServeHTTP(partialW, partialReq)
	require.Equal(t, http.StatusBadGateway, partialW.Code)
	require.Contains(t, partialW.Body.String(), `"partial_success_quota_reset_failed"`)
	require.Contains(t, partialW.Body.String(), `"balance_status":"succeeded"`)
	require.Contains(t, partialW.Body.String(), `"upstream_code"`)
}
