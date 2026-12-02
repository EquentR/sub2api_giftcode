package httpapi

import (
	"bytes"
	"encoding/json"
	"io"
	"net/http"
	"strings"
	"time"

	"github.com/gin-gonic/gin"

	"sub2api-giftcode/backend/internal/app"
	"sub2api-giftcode/backend/internal/models"
)

const (
	oaSecretContextKey       contextKey = "oa_app_secret"
	oaCallResultStatusKey               = "oa_call_result_status"
	oaCallErrorMessageKey               = "oa_call_error_message"
	oaCallOrderNoKey                    = "oa_call_order_no"
	oaCallTargetEmailKey                = "oa_call_target_email"
)

type oaSecretStatusRequest struct {
	Status string `json:"status" binding:"required"`
}

type oaMonthlyStatsBodyRequest struct {
	Email     string `json:"email"`
	Timezone  string `json:"timezone"`
	AppSecret string `json:"app_secret"`
}

type oaBalanceRechargeBodyRequest struct {
	AppSecret           string   `json:"app_secret"`
	OrderNo             string   `json:"order_no"`
	Email               string   `json:"email"`
	Amount              float64  `json:"amount"`
	ResetPlatformQuotas bool     `json:"reset_platform_quotas"`
	ResetPlatforms      []string `json:"reset_platforms"`
	Note                string   `json:"note"`
}

func (h *Handlers) ListOASecrets(c *gin.Context) {
	items, err := h.service.ListOASecrets(c.Request.Context())
	if err != nil {
		writeServiceError(c, err)
		return
	}
	writeSuccess(c, items)
}

func (h *Handlers) CreateOASecret(c *gin.Context) {
	var req app.OASecretCreateInput
	if err := c.ShouldBindJSON(&req); err != nil {
		writeError(c, http.StatusBadRequest, "invalid request body")
		return
	}
	sessionUser, _ := getSessionUser(c)
	created, err := h.service.CreateOASecret(c.Request.Context(), sessionUser, req)
	if err != nil {
		writeServiceError(c, err)
		return
	}
	writeCreated(c, created)
}

func (h *Handlers) UpdateOASecret(c *gin.Context) {
	id, ok := parseIDParam(c, "id")
	if !ok {
		return
	}
	var req app.OASecretCreateInput
	if err := c.ShouldBindJSON(&req); err != nil {
		writeError(c, http.StatusBadRequest, "invalid request body")
		return
	}
	sessionUser, _ := getSessionUser(c)
	updated, err := h.service.UpdateOASecret(c.Request.Context(), sessionUser, id, req)
	if err != nil {
		writeServiceError(c, err)
		return
	}
	writeSuccess(c, updated)
}

func (h *Handlers) SetOASecretStatus(c *gin.Context) {
	id, ok := parseIDParam(c, "id")
	if !ok {
		return
	}
	var req oaSecretStatusRequest
	if err := c.ShouldBindJSON(&req); err != nil {
		writeError(c, http.StatusBadRequest, "invalid request body")
		return
	}
	sessionUser, _ := getSessionUser(c)
	updated, err := h.service.SetOASecretStatus(c.Request.Context(), sessionUser, id, req.Status)
	if err != nil {
		writeServiceError(c, err)
		return
	}
	writeSuccess(c, updated)
}

func (h *Handlers) RevokeOASecret(c *gin.Context) {
	id, ok := parseIDParam(c, "id")
	if !ok {
		return
	}
	sessionUser, _ := getSessionUser(c)
	updated, err := h.service.RevokeOASecret(c.Request.Context(), sessionUser, id)
	if err != nil {
		writeServiceError(c, err)
		return
	}
	writeSuccess(c, updated)
}

func (h *Handlers) DeleteOASecret(c *gin.Context) {
	id, ok := parseIDParam(c, "id")
	if !ok {
		return
	}
	sessionUser, _ := getSessionUser(c)
	if err := h.service.DeleteOASecret(c.Request.Context(), sessionUser, id); err != nil {
		writeServiceError(c, err)
		return
	}
	writeSuccess(c, gin.H{"deleted": true})
}

func (h *Handlers) ListOABalanceRecharges(c *gin.Context) {
	page, pageSize, ok := parsePageQuery(c)
	if !ok {
		return
	}
	secretID, ok := parseOptionalInt64Query(c, "app_secret_id")
	if !ok {
		return
	}
	res, err := h.service.ListOABalanceRecharges(c.Request.Context(), app.OABalanceRechargeFilter{
		OrderNo:     c.Query("order_no"),
		Email:       c.Query("email"),
		Month:       c.Query("month"),
		Status:      c.Query("status"),
		AppSecretID: secretID,
		Page:        page,
		PageSize:    pageSize,
	})
	if err != nil {
		writeServiceError(c, err)
		return
	}
	writeSuccess(c, res)
}

func (h *Handlers) ListOAAPICallLogs(c *gin.Context) {
	page, pageSize, ok := parsePageQuery(c)
	if !ok {
		return
	}
	secretID, ok := parseOptionalInt64Query(c, "app_secret_id")
	if !ok {
		return
	}
	httpStatus, ok := parseOptionalIntQuery(c, "http_status")
	if !ok {
		return
	}
	res, err := h.service.ListOAAPICallLogs(c.Request.Context(), app.OAAPICallLogFilter{
		AppSecretID:  secretID,
		Endpoint:     c.Query("endpoint"),
		OrderNo:      c.Query("order_no"),
		Email:        c.Query("email"),
		ResultStatus: c.Query("result_status"),
		HTTPStatus:   httpStatus,
		Page:         page,
		PageSize:     pageSize,
	})
	if err != nil {
		writeServiceError(c, err)
		return
	}
	writeSuccess(c, res)
}

func oaSecretAuthAndAudit(service *app.Service) gin.HandlerFunc {
	const maxOABodyBytes = 1 << 20
	return func(c *gin.Context) {
		start := time.Now()
		var bodySecret, bodyOrderNo, bodyEmail string
		summaryJSON := "{}"

		if c.Request.Body != nil && c.Request.Method != http.MethodGet {
			raw, err := io.ReadAll(io.LimitReader(c.Request.Body, maxOABodyBytes+1))
			if err != nil {
				summaryJSON = `{"raw_redacted":true}`
			} else if len(raw) > maxOABodyBytes {
				summaryJSON = `{"raw_redacted":true,"too_large":true}`
				writeError(c, http.StatusRequestEntityTooLarge, "request body too large")
				c.Abort()
				_ = service.RecordOAAPICallLog(c.Request.Context(), app.OAAPICallLogInput{
					Endpoint:           c.FullPath(),
					HTTPMethod:         c.Request.Method,
					RequestSummaryJSON: summaryJSON,
					HTTPStatus:         http.StatusRequestEntityTooLarge,
					ResultStatus:       "bad_request",
					ErrorMessage:       "request body too large",
					ClientIP:           c.ClientIP(),
					DurationMs:         time.Since(start).Milliseconds(),
				})
				return
			} else {
				c.Request.Body = io.NopCloser(bytes.NewReader(raw))
				if len(bytes.TrimSpace(raw)) > 0 {
					var parsed map[string]any
					if json.Unmarshal(raw, &parsed) == nil && parsed != nil {
						for k, v := range parsed {
							if strings.EqualFold(k, "app_secret") {
								if s, ok := v.(string); ok && bodySecret == "" {
									bodySecret = strings.TrimSpace(s)
								}
								delete(parsed, k)
								continue
							}
							if strings.EqualFold(k, "order_no") && bodyOrderNo == "" {
								if s, ok := v.(string); ok {
									bodyOrderNo = strings.TrimSpace(s)
								}
							}
							if strings.EqualFold(k, "email") && bodyEmail == "" {
								if s, ok := v.(string); ok {
									bodyEmail = strings.TrimSpace(s)
								}
							}
						}
						if sanitized, err := json.Marshal(parsed); err == nil {
							summaryJSON = string(sanitized)
						} else {
							summaryJSON = `{"raw_redacted":true}`
						}
					} else {
						summaryJSON = `{"raw_redacted":true}`
					}
				}
			}
		} else {
			bodyEmail = strings.TrimSpace(c.Query("email"))
			bodyOrderNo = strings.TrimSpace(c.Query("order_no"))
			if bodyEmail != "" || strings.TrimSpace(c.Query("timezone")) != "" {
				if encoded, err := json.Marshal(map[string]string{
					"email":    bodyEmail,
					"timezone": strings.TrimSpace(c.Query("timezone")),
				}); err == nil {
					summaryJSON = string(encoded)
				}
			}
		}

		rawSecret := extractOASecretHeaderOrBody(c, bodySecret)
		secret, authErr := service.AuthenticateOASecret(c.Request.Context(), rawSecret)

		var secretIDPtr *int64
		var secretName string
		if secret != nil {
			id := secret.ID
			secretIDPtr = &id
			secretName = secret.Name
		}

		if authErr != nil {
			status, msg, reason := statusForError(authErr)
			if reason != "" {
				writeErrorReason(c, status, msg, reason)
			} else {
				writeError(c, status, msg)
			}
			c.Abort()
			_ = service.RecordOAAPICallLog(c.Request.Context(), app.OAAPICallLogInput{
				AppSecretID:        secretIDPtr,
				AppSecretName:      secretName,
				Endpoint:           c.FullPath(),
				HTTPMethod:         c.Request.Method,
				OrderNo:            bodyOrderNo,
				TargetEmail:        bodyEmail,
				RequestSummaryJSON: summaryJSON,
				HTTPStatus:         status,
				ResultStatus:       "auth_failed",
				ErrorMessage:       authErr.Error(),
				ClientIP:           c.ClientIP(),
				DurationMs:         time.Since(start).Milliseconds(),
			})
			return
		}

		c.Set(string(oaSecretContextKey), secret)
		c.Request = c.Request.WithContext(app.WithAuditClientIP(c.Request.Context(), c.ClientIP()))
		c.Next()

		orderNo := c.GetString(oaCallOrderNoKey)
		if orderNo == "" {
			orderNo = bodyOrderNo
		}
		targetEmail := c.GetString(oaCallTargetEmailKey)
		if targetEmail == "" {
			targetEmail = bodyEmail
		}
		resultStatus := c.GetString(oaCallResultStatusKey)
		if resultStatus == "" {
			if c.Writer.Status() >= 400 {
				resultStatus = "failed"
			} else {
				resultStatus = "succeeded"
			}
		}
		errMsg := c.GetString(oaCallErrorMessageKey)

		_ = service.RecordOAAPICallLog(c.Request.Context(), app.OAAPICallLogInput{
			AppSecretID:        secretIDPtr,
			AppSecretName:      secretName,
			Endpoint:           c.FullPath(),
			HTTPMethod:         c.Request.Method,
			OrderNo:            orderNo,
			TargetEmail:        targetEmail,
			RequestSummaryJSON: summaryJSON,
			HTTPStatus:         c.Writer.Status(),
			ResultStatus:       resultStatus,
			ErrorMessage:       errMsg,
			ClientIP:           c.ClientIP(),
			DurationMs:         time.Since(start).Milliseconds(),
		})
	}
}

func extractOASecretHeaderOrBody(c *gin.Context, bodySecret string) string {
	if s := strings.TrimSpace(c.GetHeader("X-App-Secret")); s != "" {
		return s
	}
	authHeader := strings.TrimSpace(c.GetHeader("Authorization"))
	if len(authHeader) > 7 && strings.EqualFold(authHeader[:6], "Bearer") && (authHeader[6] == ' ' || authHeader[6] == '\t') {
		if s := strings.TrimSpace(authHeader[7:]); s != "" {
			return s
		}
	}
	return bodySecret
}

func getAuthenticatedOASecret(c *gin.Context) *models.OAAppSecret {
	raw, ok := c.Get(string(oaSecretContextKey))
	if !ok {
		return nil
	}
	sec, _ := raw.(*models.OAAppSecret)
	return sec
}

func (h *Handlers) ExternalOAGetMonthlyStats(c *gin.Context) {
	email := strings.TrimSpace(c.Query("email"))
	tz := strings.TrimSpace(c.Query("timezone"))
	if c.Request.Method == http.MethodPost {
		var req oaMonthlyStatsBodyRequest
		if err := c.ShouldBindJSON(&req); err != nil {
			c.Set(oaCallResultStatusKey, "bad_request")
			c.Set(oaCallErrorMessageKey, err.Error())
			writeError(c, http.StatusBadRequest, "invalid request body")
			return
		}
		if strings.TrimSpace(req.Email) != "" {
			email = strings.TrimSpace(req.Email)
		}
		if strings.TrimSpace(req.Timezone) != "" {
			tz = strings.TrimSpace(req.Timezone)
		}
	}
	c.Set(oaCallTargetEmailKey, email)

	stats, err := h.service.QueryOAMonthlyBalanceStats(c.Request.Context(), getAuthenticatedOASecret(c), email, tz)
	if err != nil {
		c.Set(oaCallResultStatusKey, "failed")
		c.Set(oaCallErrorMessageKey, err.Error())
		writeServiceError(c, err)
		return
	}
	c.Set(oaCallResultStatusKey, "succeeded")
	writeSuccess(c, stats)
}

func (h *Handlers) ExternalOABalanceRecharge(c *gin.Context) {
	var req oaBalanceRechargeBodyRequest
	if err := c.ShouldBindJSON(&req); err != nil {
		c.Set(oaCallResultStatusKey, "bad_request")
		c.Set(oaCallErrorMessageKey, err.Error())
		writeError(c, http.StatusBadRequest, "invalid request body")
		return
	}
	c.Set(oaCallOrderNoKey, strings.TrimSpace(req.OrderNo))
	c.Set(oaCallTargetEmailKey, strings.TrimSpace(req.Email))

	res, err := h.service.ExecuteOABalanceRecharge(c.Request.Context(), getAuthenticatedOASecret(c), app.OABalanceRechargeInput{
		OrderNo:             req.OrderNo,
		Email:               req.Email,
		Amount:              req.Amount,
		ResetPlatformQuotas: req.ResetPlatformQuotas,
		ResetPlatforms:      req.ResetPlatforms,
		Note:                req.Note,
	})
	if err != nil {
		if res != nil && res.Status != "" {
			c.Set(oaCallResultStatusKey, res.Status)
		} else {
			c.Set(oaCallResultStatusKey, "failed")
		}
		c.Set(oaCallErrorMessageKey, err.Error())
		if res != nil && res.Status == models.OARechargeStatusPartialSuccess {
			status, message, reason := statusForError(err)
			c.JSON(status, Response{
				Code:    status,
				Message: message,
				Reason:  reason,
				Data:    res,
			})
			return
		}
		writeServiceError(c, err)
		return
	}
	if res.IdempotentReplay {
		c.Set(oaCallResultStatusKey, "idempotent_replay")
	} else {
		c.Set(oaCallResultStatusKey, "succeeded")
	}
	writeSuccess(c, res)
}
