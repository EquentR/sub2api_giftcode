package httpapi

import (
	"encoding/json"
	"io"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/gin-gonic/gin"

	"sub2api-giftcode/backend/internal/app"
)

type toggleRuleRequest struct {
	Enabled bool `json:"enabled"`
}

type optionalClientRequestIDBody struct {
	ClientRequestID string `json:"client_request_id"`
}

func bindOptionalClientRequestID(c *gin.Context) (string, bool) {
	if c.Request.Body == nil {
		return "", true
	}
	raw, err := io.ReadAll(io.LimitReader(c.Request.Body, 4096))
	if err != nil {
		writeError(c, http.StatusBadRequest, "invalid request body")
		return "", false
	}
	trimmed := strings.TrimSpace(string(raw))
	if trimmed == "" {
		return "", true
	}
	var body optionalClientRequestIDBody
	if err := json.Unmarshal(raw, &body); err != nil {
		writeError(c, http.StatusBadRequest, "invalid request body")
		return "", false
	}
	return body.ClientRequestID, true
}

func parseIDParam(c *gin.Context, name string) (int64, bool) {
	id, err := strconv.ParseInt(c.Param(name), 10, 64)
	if err != nil || id <= 0 {
		writeError(c, http.StatusBadRequest, "invalid "+name)
		return 0, false
	}
	return id, true
}

func parsePageQuery(c *gin.Context) (int, int, bool) {
	page, ok := parseOptionalIntQuery(c, "page")
	if !ok {
		return 0, 0, false
	}
	pageSize, ok := parseOptionalIntQuery(c, "page_size")
	if !ok {
		return 0, 0, false
	}
	return page, pageSize, true
}

func parseOptionalIntQuery(c *gin.Context, name string) (int, bool) {
	raw := strings.TrimSpace(c.Query(name))
	if raw == "" {
		return 0, true
	}
	val, err := strconv.Atoi(raw)
	if err != nil || val <= 0 {
		writeError(c, http.StatusBadRequest, "invalid "+name)
		return 0, false
	}
	return val, true
}

func parseOptionalInt64Query(c *gin.Context, name string) (int64, bool) {
	raw := strings.TrimSpace(c.Query(name))
	if raw == "" {
		return 0, true
	}
	val, err := strconv.ParseInt(raw, 10, 64)
	if err != nil || val <= 0 {
		writeError(c, http.StatusBadRequest, "invalid "+name)
		return 0, false
	}
	return val, true
}

func parseOptionalIDListQuery(c *gin.Context, name string, maxCount int) ([]int64, bool) {
	raw := strings.TrimSpace(c.Query(name))
	if raw == "" {
		return nil, true
	}
	parts := strings.Split(raw, ",")
	seen := make(map[int64]struct{}, len(parts))
	out := make([]int64, 0, len(parts))
	for _, part := range parts {
		trimmed := strings.TrimSpace(part)
		if trimmed == "" {
			writeError(c, http.StatusBadRequest, "invalid "+name)
			return nil, false
		}
		id, err := strconv.ParseInt(trimmed, 10, 64)
		if err != nil || id <= 0 {
			writeError(c, http.StatusBadRequest, "invalid "+name)
			return nil, false
		}
		if _, dup := seen[id]; dup {
			continue
		}
		seen[id] = struct{}{}
		out = append(out, id)
		if maxCount > 0 && len(out) > maxCount {
			writeError(c, http.StatusBadRequest, "too many "+name)
			return nil, false
		}
	}
	return out, true
}

func (h *Handlers) ListBalanceMgmtUsers(c *gin.Context) {
	page, pageSize, ok := parsePageQuery(c)
	if !ok {
		return
	}
	ids, ok := parseOptionalIDListQuery(c, "ids", 50)
	if !ok {
		return
	}
	sessionUser, _ := getSessionUser(c)
	usersPage, err := h.service.ListUpstreamUsersForBalanceMgmt(c.Request.Context(), sessionUser, app.UpstreamBalanceUsersFilter{
		Page:     page,
		PageSize: pageSize,
		Search:   strings.TrimSpace(c.Query("search")),
		IDs:      ids,
	})
	if err != nil {
		writeServiceError(c, err)
		return
	}
	writeSuccess(c, usersPage)
}

func (h *Handlers) GetUserPlatformQuotas(c *gin.Context) {
	userID, ok := parseIDParam(c, "userId")
	if !ok {
		return
	}
	sessionUser, _ := getSessionUser(c)
	quotas, err := h.service.GetUpstreamUserPlatformQuotas(c.Request.Context(), sessionUser, userID)
	if err != nil {
		writeServiceError(c, err)
		return
	}
	writeSuccess(c, gin.H{
		"platform_quotas": quotas,
	})
}

func (h *Handlers) PreviewBalanceScheduleNextRuns(c *gin.Context) {
	var req app.BalanceSchedulePreviewInput
	if err := c.ShouldBindJSON(&req); err != nil {
		writeError(c, http.StatusBadRequest, "invalid request body")
		return
	}
	previews, err := h.service.PreviewBalanceScheduleNextRuns(req, 5)
	if err != nil {
		writeServiceError(c, err)
		return
	}
	writeSuccess(c, gin.H{
		"next_runs": previews,
	})
}

func (h *Handlers) ListBalanceScheduleRules(c *gin.Context) {
	items, err := h.service.ListBalanceScheduleRules(c.Request.Context())
	if err != nil {
		writeServiceError(c, err)
		return
	}
	writeSuccess(c, items)
}

func (h *Handlers) CreateBalanceScheduleRule(c *gin.Context) {
	var req app.BalanceScheduleRuleInput
	if err := c.ShouldBindJSON(&req); err != nil {
		writeError(c, http.StatusBadRequest, "invalid request body")
		return
	}
	sessionUser, _ := getSessionUser(c)
	created, err := h.service.CreateBalanceScheduleRule(c.Request.Context(), sessionUser, req)
	if err != nil {
		writeServiceError(c, err)
		return
	}
	writeCreated(c, created)
}

func (h *Handlers) UpdateBalanceScheduleRule(c *gin.Context) {
	id, ok := parseIDParam(c, "id")
	if !ok {
		return
	}
	var req app.BalanceScheduleRuleInput
	if err := c.ShouldBindJSON(&req); err != nil {
		writeError(c, http.StatusBadRequest, "invalid request body")
		return
	}
	sessionUser, _ := getSessionUser(c)
	updated, err := h.service.UpdateBalanceScheduleRule(c.Request.Context(), sessionUser, id, req)
	if err != nil {
		writeServiceError(c, err)
		return
	}
	writeSuccess(c, updated)
}

func (h *Handlers) DeleteBalanceScheduleRule(c *gin.Context) {
	id, ok := parseIDParam(c, "id")
	if !ok {
		return
	}
	sessionUser, _ := getSessionUser(c)
	if err := h.service.DeleteBalanceScheduleRule(c.Request.Context(), sessionUser, id); err != nil {
		writeServiceError(c, err)
		return
	}
	writeSuccess(c, gin.H{"deleted": true})
}

func (h *Handlers) ToggleBalanceScheduleRule(c *gin.Context) {
	id, ok := parseIDParam(c, "id")
	if !ok {
		return
	}
	var req toggleRuleRequest
	if err := c.ShouldBindJSON(&req); err != nil {
		writeError(c, http.StatusBadRequest, "invalid request body")
		return
	}
	sessionUser, _ := getSessionUser(c)
	updated, err := h.service.ToggleBalanceScheduleRule(c.Request.Context(), sessionUser, id, req.Enabled)
	if err != nil {
		writeServiceError(c, err)
		return
	}
	writeSuccess(c, updated)
}

func (h *Handlers) RunBalanceScheduleRuleNow(c *gin.Context) {
	id, ok := parseIDParam(c, "id")
	if !ok {
		return
	}
	clientRequestID, ok := bindOptionalClientRequestID(c)
	if !ok {
		return
	}
	sessionUser, _ := getSessionUser(c)
	run, err := h.service.StartBalanceScheduleRuleNow(c.Request.Context(), sessionUser, id, clientRequestID)
	if err != nil {
		writeServiceError(c, err)
		return
	}
	writeAccepted(c, run)
}

func (h *Handlers) RunAdhocBalanceOperation(c *gin.Context) {
	var req app.BalanceOperationAdhocInput
	if err := c.ShouldBindJSON(&req); err != nil {
		writeError(c, http.StatusBadRequest, "invalid request body")
		return
	}
	sessionUser, _ := getSessionUser(c)
	run, err := h.service.StartAdhocBalanceOperation(c.Request.Context(), sessionUser, req)
	if err != nil {
		writeServiceError(c, err)
		return
	}
	writeAccepted(c, run)
}

func (h *Handlers) ListBalanceOperationRuns(c *gin.Context) {
	page, pageSize, ok := parsePageQuery(c)
	if !ok {
		return
	}
	ruleID, ok := parseOptionalInt64Query(c, "rule_id")
	if !ok {
		return
	}
	res, err := h.service.ListBalanceOperationRuns(c.Request.Context(), app.BalanceOperationRunsFilter{
		RuleID:      ruleID,
		TriggerType: c.Query("trigger_type"),
		Status:      c.Query("status"),
		Page:        page,
		PageSize:    pageSize,
	})
	if err != nil {
		writeServiceError(c, err)
		return
	}
	writeSuccess(c, res)
}

func (h *Handlers) GetBalanceOperationRun(c *gin.Context) {
	id, ok := parseIDParam(c, "id")
	if !ok {
		return
	}
	run, err := h.service.GetBalanceOperationRun(c.Request.Context(), id)
	if err != nil {
		writeServiceError(c, err)
		return
	}
	writeSuccess(c, run)
}

func (h *Handlers) ListBalanceOperationRunDetails(c *gin.Context) {
	id, ok := parseIDParam(c, "id")
	if !ok {
		return
	}
	details, err := h.service.ListBalanceOperationRunDetails(c.Request.Context(), id)
	if err != nil {
		writeServiceError(c, err)
		return
	}
	writeSuccess(c, details)
}

func (h *Handlers) RetryFailedBalanceOperationRun(c *gin.Context) {
	id, ok := parseIDParam(c, "id")
	if !ok {
		return
	}
	clientRequestID, ok := bindOptionalClientRequestID(c)
	if !ok {
		return
	}
	sessionUser, _ := getSessionUser(c)
	run, err := h.service.StartRetryFailedBalanceOperationRun(c.Request.Context(), sessionUser, id, clientRequestID)
	if err != nil {
		writeServiceError(c, err)
		return
	}
	writeAccepted(c, run)
}

func (h *Handlers) BatchSetPlatformQuotas(c *gin.Context) {
	var req app.BatchSetPlatformQuotasInput
	if err := c.ShouldBindJSON(&req); err != nil {
		writeError(c, http.StatusBadRequest, "invalid request body")
		return
	}
	sessionUser, _ := getSessionUser(c)
	batch, err := h.service.SubmitBatchSetPlatformQuotas(c.Request.Context(), sessionUser, req)
	if err != nil {
		writeServiceError(c, err)
		return
	}
	if req.Sync {
		writeCreated(c, batch)
		return
	}
	writeAccepted(c, batch)
}

func (h *Handlers) BatchResetPlatformQuotas(c *gin.Context) {
	var req app.BatchResetPlatformQuotasInput
	if err := c.ShouldBindJSON(&req); err != nil {
		writeError(c, http.StatusBadRequest, "invalid request body")
		return
	}
	sessionUser, _ := getSessionUser(c)
	batch, err := h.service.SubmitBatchResetPlatformQuotas(c.Request.Context(), sessionUser, req)
	if err != nil {
		writeServiceError(c, err)
		return
	}
	if req.Sync {
		writeCreated(c, batch)
		return
	}
	writeAccepted(c, batch)
}

func (h *Handlers) ListPlatformQuotaBatches(c *gin.Context) {
	page, pageSize, ok := parsePageQuery(c)
	if !ok {
		return
	}
	res, err := h.service.ListPlatformQuotaBatches(c.Request.Context(), app.PlatformQuotaBatchesFilter{
		ActionType:  c.Query("action_type"),
		TriggerType: c.Query("trigger_type"),
		Status:      c.Query("status"),
		Page:        page,
		PageSize:    pageSize,
	})
	if err != nil {
		writeServiceError(c, err)
		return
	}
	writeSuccess(c, res)
}

func (h *Handlers) GetPlatformQuotaScheduleRule(c *gin.Context) {
	rule, err := h.service.GetPlatformQuotaScheduleRule(c.Request.Context())
	if err != nil {
		writeServiceError(c, err)
		return
	}
	writeSuccess(c, rule)
}

func (h *Handlers) SavePlatformQuotaScheduleRule(c *gin.Context) {
	var req app.PlatformQuotaScheduleRuleInput
	if err := c.ShouldBindJSON(&req); err != nil {
		writeError(c, http.StatusBadRequest, "invalid request body")
		return
	}
	sessionUser, _ := getSessionUser(c)
	saved, err := h.service.SavePlatformQuotaScheduleRule(c.Request.Context(), sessionUser, req)
	if err != nil {
		writeServiceError(c, err)
		return
	}
	writeSuccess(c, saved)
}

func (h *Handlers) RunPlatformQuotaScheduleRuleNow(c *gin.Context) {
	clientRequestID, ok := bindOptionalClientRequestID(c)
	if !ok {
		return
	}
	sessionUser, _ := getSessionUser(c)
	batch, err := h.service.RunPlatformQuotaScheduleRuleNow(c.Request.Context(), sessionUser, clientRequestID)
	if err != nil {
		writeServiceError(c, err)
		return
	}
	writeAccepted(c, batch)
}

func (h *Handlers) GetPlatformQuotaBatch(c *gin.Context) {
	id, ok := parseIDParam(c, "id")
	if !ok {
		return
	}
	batch, err := h.service.GetPlatformQuotaBatch(c.Request.Context(), id)
	if err != nil {
		writeServiceError(c, err)
		return
	}
	writeSuccess(c, batch)
}

func (h *Handlers) ListPlatformQuotaBatchDetails(c *gin.Context) {
	id, ok := parseIDParam(c, "id")
	if !ok {
		return
	}
	details, err := h.service.ListPlatformQuotaBatchDetails(c.Request.Context(), id)
	if err != nil {
		writeServiceError(c, err)
		return
	}
	writeSuccess(c, details)
}

func (h *Handlers) ListBalanceMgmtAuditLogs(c *gin.Context) {
	page, pageSize, ok := parsePageQuery(c)
	if !ok {
		return
	}
	startAt, err := parseOptionalRFC3339(c.Query("start_at"))
	if err != nil {
		writeError(c, http.StatusBadRequest, "invalid start_at")
		return
	}
	endAt, err := parseOptionalRFC3339(c.Query("end_at"))
	if err != nil {
		writeError(c, http.StatusBadRequest, "invalid end_at")
		return
	}
	res, err := h.service.ListBalanceMgmtAuditLogs(c.Request.Context(), app.BalanceMgmtAuditFilter{
		Category: c.Query("category"),
		Action:   c.Query("action"),
		Actor:    c.Query("actor"),
		Status:   c.Query("status"),
		Search:   c.Query("search"),
		StartAt:  startAt,
		EndAt:    endAt,
		Page:     page,
		PageSize: pageSize,
	})
	if err != nil {
		writeServiceError(c, err)
		return
	}
	writeSuccess(c, res)
}

func parseOptionalRFC3339(raw string) (*time.Time, error) {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" {
		return nil, nil
	}
	parsed, err := time.Parse(time.RFC3339, trimmed)
	if err != nil {
		parsed, err = time.Parse(time.RFC3339Nano, trimmed)
		if err != nil {
			return nil, err
		}
	}
	utc := parsed.UTC()
	return &utc, nil
}
