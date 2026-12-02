package app

import (
	"context"
	"crypto/subtle"
	"database/sql"
	"errors"
	"fmt"
	"math"
	"sort"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"

	"sub2api-giftcode/backend/internal/models"
	"sub2api-giftcode/backend/internal/sub2api"
)

type OASecretCreateInput struct {
	Name        string `json:"name"`
	Description string `json:"description"`
}

type OASecretCreateResult struct {
	Secret      models.OAAppSecret `json:"secret"`
	PlainSecret string             `json:"plain_secret"`
}

type OAMonthlyBalanceStats struct {
	Email                string  `json:"email"`
	UserExists           bool    `json:"user_exists"`
	UpstreamUserID       int64   `json:"upstream_user_id,omitempty"`
	Username             string  `json:"username,omitempty"`
	UserStatus           string  `json:"user_status,omitempty"`
	CurrentBalance       float64 `json:"current_balance"`
	Month                string  `json:"month"`
	Timezone             string  `json:"timezone"`
	MonthlySuccessCount  int     `json:"monthly_success_count"`
	MonthlySuccessAmount float64 `json:"monthly_success_amount"`
}

type OABalanceRechargeInput struct {
	OrderNo             string   `json:"order_no"`
	Email               string   `json:"email"`
	Amount              float64  `json:"amount"`
	ResetPlatformQuotas bool     `json:"reset_platform_quotas"`
	ResetPlatforms      []string `json:"reset_platforms"`
	Note                string   `json:"note"`
}

type OABalanceRechargeResult struct {
	OrderNo              string                   `json:"order_no"`
	IdempotentReplay     bool                     `json:"idempotent_replay"`
	Status               string                   `json:"status"`
	Email                string                   `json:"email"`
	UpstreamUserID       int64                    `json:"upstream_user_id"`
	Username             string                   `json:"username"`
	Amount               float64                  `json:"amount"`
	UpstreamCode         string                   `json:"upstream_code"`
	BalanceStatus        string                   `json:"balance_status"`
	QuotaResetStatus     string                   `json:"quota_reset_status"`
	QuotaResetResults    []QuotaWindowResetResult `json:"quota_reset_results"`
	MonthlySuccessCount  int                      `json:"monthly_success_count"`
	MonthlySuccessAmount float64                  `json:"monthly_success_amount"`
	ErrorMessage         string                   `json:"error_message,omitempty"`
}

type OABalanceRechargeFilter struct {
	OrderNo     string
	Email       string
	Month       string
	Status      string
	AppSecretID int64
	Page        int
	PageSize    int
}

type OABalanceRechargePage struct {
	Items    []models.OABalanceRecharge `json:"items"`
	Total    int64                      `json:"total"`
	Page     int                        `json:"page"`
	PageSize int                        `json:"page_size"`
	Pages    int                        `json:"pages"`
}

type OAAPICallLogInput struct {
	AppSecretID        *int64
	AppSecretName      string
	Endpoint           string
	HTTPMethod         string
	OrderNo            string
	TargetEmail        string
	RequestSummaryJSON string
	HTTPStatus         int
	ResultStatus       string
	ErrorMessage       string
	ClientIP           string
	DurationMs         int64
}

type OAAPICallLogFilter struct {
	AppSecretID  int64
	Endpoint     string
	OrderNo      string
	Email        string
	ResultStatus string
	HTTPStatus   int
	Page         int
	PageSize     int
}

type OAAPICallLogPage struct {
	Items    []models.OAAPICallLog `json:"items"`
	Total    int64                 `json:"total"`
	Page     int                   `json:"page"`
	PageSize int                   `json:"page_size"`
	Pages    int                   `json:"pages"`
}

func (s *Service) ListOASecrets(ctx context.Context) ([]models.OAAppSecret, error) {
	if s.db() == nil {
		return nil, errors.New("database not configured")
	}
	rows, err := s.db().QueryContext(ctx, `
SELECT id, name, description, secret_prefix, secret_hash, status,
       last_used_at, revoked_at, created_by_upstream_user_id, created_at, updated_at
FROM oa_app_secrets
ORDER BY id DESC
`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	items := make([]models.OAAppSecret, 0)
	for rows.Next() {
		item, err := scanOASecret(rows)
		if err != nil {
			return nil, err
		}
		items = append(items, item)
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	return items, nil
}

func (s *Service) GetOASecret(ctx context.Context, secretID int64) (*models.OAAppSecret, error) {
	if s.db() == nil {
		return nil, errors.New("database not configured")
	}
	if secretID <= 0 {
		return nil, ErrBadRequest
	}
	row := s.db().QueryRowContext(ctx, `
SELECT id, name, description, secret_prefix, secret_hash, status,
       last_used_at, revoked_at, created_by_upstream_user_id, created_at, updated_at
FROM oa_app_secrets
WHERE id = ?
`, secretID)
	item, err := scanOASecret(row)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, ErrNotFound
	}
	if err != nil {
		return nil, err
	}
	return &item, nil
}

func (s *Service) CreateOASecret(ctx context.Context, operator *SessionUser, input OASecretCreateInput) (*OASecretCreateResult, error) {
	if s.db() == nil {
		return nil, errors.New("database not configured")
	}
	if operator == nil || !operator.IsAdmin {
		return nil, ErrForbidden
	}
	name, desc, err := normalizeAndValidateOASecretInput(input)
	if err != nil {
		return nil, err
	}

	rawHex, err := newRandomToken(32)
	if err != nil {
		return nil, err
	}
	plainSecret := "sk_oa_" + rawHex
	secretPrefix := plainSecret[:12] + "..." + plainSecret[len(plainSecret)-4:]
	secretHash := hashToken(plainSecret)
	now := s.now()

	res, err := s.db().ExecContext(ctx, `
INSERT INTO oa_app_secrets (
  name, description, secret_prefix, secret_hash, status,
  created_by_upstream_user_id, created_at, updated_at
) VALUES (?, ?, ?, ?, ?, ?, ?, ?)
`, name, desc, secretPrefix, secretHash, models.OASecretStatusActive, operator.User.ID, formatTime(now), formatTime(now))
	if err != nil {
		return nil, err
	}
	id, err := res.LastInsertId()
	if err != nil {
		return nil, err
	}
	created, err := s.GetOASecret(ctx, id)
	if err != nil {
		return nil, err
	}

	s.recordAuditBestEffort(ctx, BalanceMgmtAuditInput{
		Category:    models.AuditCategoryOASecret,
		Action:      "create_secret",
		ActorType:   models.AuditActorAdmin,
		ActorID:     operator.User.ID,
		ActorLabel:  actorEmailOrUsername(operator),
		TargetType:  "oa_app_secret",
		TargetID:    strconv.FormatInt(created.ID, 10),
		TargetLabel: created.Name,
		Summary:     fmt.Sprintf("创建 OA app_secret「%s」（%s）", created.Name, created.SecretPrefix),
		AfterJSON:   marshalJSON(created),
		Status:      models.AuditStatusSuccess,
	})
	return &OASecretCreateResult{
		Secret:      *created,
		PlainSecret: plainSecret,
	}, nil
}

func (s *Service) UpdateOASecret(ctx context.Context, operator *SessionUser, secretID int64, input OASecretCreateInput) (*models.OAAppSecret, error) {
	if s.db() == nil {
		return nil, errors.New("database not configured")
	}
	if operator == nil || !operator.IsAdmin {
		return nil, ErrForbidden
	}
	existing, err := s.GetOASecret(ctx, secretID)
	if err != nil {
		return nil, err
	}
	name, desc, err := normalizeAndValidateOASecretInput(input)
	if err != nil {
		return nil, err
	}
	now := s.now()
	if _, err := s.db().ExecContext(ctx, `
UPDATE oa_app_secrets
SET name = ?, description = ?, updated_at = ?
WHERE id = ?
`, name, desc, formatTime(now), secretID); err != nil {
		return nil, err
	}
	updated, err := s.GetOASecret(ctx, secretID)
	if err != nil {
		return nil, err
	}
	s.recordAuditBestEffort(ctx, BalanceMgmtAuditInput{
		Category:    models.AuditCategoryOASecret,
		Action:      "update_secret",
		ActorType:   models.AuditActorAdmin,
		ActorID:     operator.User.ID,
		ActorLabel:  actorEmailOrUsername(operator),
		TargetType:  "oa_app_secret",
		TargetID:    strconv.FormatInt(updated.ID, 10),
		TargetLabel: updated.Name,
		Summary:     fmt.Sprintf("修改 OA app_secret「%s」", updated.Name),
		BeforeJSON:  marshalJSON(existing),
		AfterJSON:   marshalJSON(updated),
		Status:      models.AuditStatusSuccess,
	})
	return updated, nil
}

func (s *Service) SetOASecretStatus(ctx context.Context, operator *SessionUser, secretID int64, status string) (*models.OAAppSecret, error) {
	if s.db() == nil {
		return nil, errors.New("database not configured")
	}
	if operator == nil || !operator.IsAdmin {
		return nil, ErrForbidden
	}
	normalizedStatus := strings.ToLower(strings.TrimSpace(status))
	if normalizedStatus != models.OASecretStatusActive && normalizedStatus != models.OASecretStatusDisabled {
		return nil, withStableReason(ErrBadRequest, "status must be active or disabled")
	}
	existing, err := s.GetOASecret(ctx, secretID)
	if err != nil {
		return nil, err
	}
	if existing.Status == models.OASecretStatusRevoked {
		return nil, withStableReason(ErrConflict, "revoked secret cannot change status")
	}
	now := s.now()
	if _, err := s.db().ExecContext(ctx, `
UPDATE oa_app_secrets
SET status = ?, updated_at = ?
WHERE id = ?
`, normalizedStatus, formatTime(now), secretID); err != nil {
		return nil, err
	}
	updated, err := s.GetOASecret(ctx, secretID)
	if err != nil {
		return nil, err
	}
	action := "disable_secret"
	if normalizedStatus == models.OASecretStatusActive {
		action = "enable_secret"
	}
	s.recordAuditBestEffort(ctx, BalanceMgmtAuditInput{
		Category:    models.AuditCategoryOASecret,
		Action:      action,
		ActorType:   models.AuditActorAdmin,
		ActorID:     operator.User.ID,
		ActorLabel:  actorEmailOrUsername(operator),
		TargetType:  "oa_app_secret",
		TargetID:    strconv.FormatInt(updated.ID, 10),
		TargetLabel: updated.Name,
		Summary:     fmt.Sprintf("%s OA app_secret「%s」", map[string]string{models.OASecretStatusActive: "启用", models.OASecretStatusDisabled: "禁用"}[normalizedStatus], updated.Name),
		BeforeJSON:  marshalJSON(existing),
		AfterJSON:   marshalJSON(updated),
		Status:      models.AuditStatusSuccess,
	})
	return updated, nil
}

func (s *Service) RevokeOASecret(ctx context.Context, operator *SessionUser, secretID int64) (*models.OAAppSecret, error) {
	if s.db() == nil {
		return nil, errors.New("database not configured")
	}
	if operator == nil || !operator.IsAdmin {
		return nil, ErrForbidden
	}
	existing, err := s.GetOASecret(ctx, secretID)
	if err != nil {
		return nil, err
	}
	if existing.Status == models.OASecretStatusRevoked {
		return existing, nil
	}
	now := s.now()
	if _, err := s.db().ExecContext(ctx, `
UPDATE oa_app_secrets
SET status = ?, revoked_at = ?, updated_at = ?
WHERE id = ?
`, models.OASecretStatusRevoked, formatTime(now), formatTime(now), secretID); err != nil {
		return nil, err
	}
	updated, err := s.GetOASecret(ctx, secretID)
	if err != nil {
		return nil, err
	}
	s.recordAuditBestEffort(ctx, BalanceMgmtAuditInput{
		Category:    models.AuditCategoryOASecret,
		Action:      "revoke_secret",
		ActorType:   models.AuditActorAdmin,
		ActorID:     operator.User.ID,
		ActorLabel:  actorEmailOrUsername(operator),
		TargetType:  "oa_app_secret",
		TargetID:    strconv.FormatInt(updated.ID, 10),
		TargetLabel: updated.Name,
		Summary:     fmt.Sprintf("永久吊销 OA app_secret「%s」", updated.Name),
		BeforeJSON:  marshalJSON(existing),
		AfterJSON:   marshalJSON(updated),
		Status:      models.AuditStatusSuccess,
	})
	return updated, nil
}

func (s *Service) DeleteOASecret(ctx context.Context, operator *SessionUser, secretID int64) error {
	if s.db() == nil {
		return errors.New("database not configured")
	}
	if operator == nil || !operator.IsAdmin {
		return ErrForbidden
	}
	existing, err := s.GetOASecret(ctx, secretID)
	if err != nil {
		return err
	}
	if _, err := s.db().ExecContext(ctx, `DELETE FROM oa_app_secrets WHERE id = ?`, secretID); err != nil {
		return err
	}
	s.recordAuditBestEffort(ctx, BalanceMgmtAuditInput{
		Category:    models.AuditCategoryOASecret,
		Action:      "delete_secret",
		ActorType:   models.AuditActorAdmin,
		ActorID:     operator.User.ID,
		ActorLabel:  actorEmailOrUsername(operator),
		TargetType:  "oa_app_secret",
		TargetID:    strconv.FormatInt(existing.ID, 10),
		TargetLabel: existing.Name,
		Summary:     fmt.Sprintf("删除 OA app_secret「%s」", existing.Name),
		BeforeJSON:  marshalJSON(existing),
		Status:      models.AuditStatusSuccess,
	})
	return nil
}

func (s *Service) AuthenticateOASecret(ctx context.Context, rawSecret string) (*models.OAAppSecret, error) {
	if s.db() == nil {
		return nil, errors.New("database not configured")
	}
	trimmed := strings.TrimSpace(rawSecret)
	if trimmed == "" {
		return nil, ErrUnauthorized
	}
	hashed := hashToken(trimmed)
	row := s.db().QueryRowContext(ctx, `
SELECT id, name, description, secret_prefix, secret_hash, status,
       last_used_at, revoked_at, created_by_upstream_user_id, created_at, updated_at
FROM oa_app_secrets
WHERE secret_hash = ?
`, hashed)
	secret, err := scanOASecret(row)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, ErrUnauthorized
	}
	if err != nil {
		return nil, err
	}
	if subtle.ConstantTimeCompare([]byte(secret.SecretHash), []byte(hashed)) != 1 {
		return nil, ErrUnauthorized
	}
	if secret.Status != models.OASecretStatusActive {
		return &secret, withStableReason(ErrForbidden, "app_secret_"+secret.Status)
	}
	now := s.now()
	_, _ = s.db().ExecContext(ctx, `UPDATE oa_app_secrets SET last_used_at = ? WHERE id = ?`, formatTime(now), secret.ID)
	secret.LastUsedAt = &now
	return &secret, nil
}

func (s *Service) QueryOAMonthlyBalanceStats(ctx context.Context, _ *models.OAAppSecret, email, tzName string) (*OAMonthlyBalanceStats, error) {
	if err := s.requireUpstreamClient(); err != nil {
		return nil, err
	}
	if s.db() == nil {
		return nil, errors.New("database not configured")
	}
	cleanEmail := strings.TrimSpace(email)
	if cleanEmail == "" {
		return nil, withStableReason(ErrBadRequest, "email is required")
	}
	tz, loc, err := resolveTimeLocation(tzName)
	if err != nil {
		return nil, err
	}
	now := s.now()
	monthStr := now.In(loc).Format("2006-01")

	user, err := s.upstream.FindUserByExactEmail(ctx, cleanEmail)
	if errors.Is(err, sub2api.ErrUserNotFound) {
		return &OAMonthlyBalanceStats{
			Email:                cleanEmail,
			UserExists:           false,
			Month:                monthStr,
			Timezone:             tz,
			MonthlySuccessCount:  0,
			MonthlySuccessAmount: 0,
		}, nil
	}
	if errors.Is(err, sub2api.ErrDuplicateUserEmail) {
		return nil, withStableReason(ErrConflict, "duplicate_upstream_user_email")
	}
	if err != nil {
		return nil, fmt.Errorf("%w: %w", ErrUpstreamFailed, err)
	}

	count, totalAmount, err := s.countOAMonthlyBalanceSuccesses(ctx, user.ID, tz, loc, now)
	if err != nil {
		return nil, err
	}
	return &OAMonthlyBalanceStats{
		Email:                strings.TrimSpace(user.Email),
		UserExists:           true,
		UpstreamUserID:       user.ID,
		Username:             strings.TrimSpace(user.Username),
		UserStatus:           strings.TrimSpace(user.Status),
		CurrentBalance:       user.Balance,
		Month:                monthStr,
		Timezone:             tz,
		MonthlySuccessCount:  count,
		MonthlySuccessAmount: totalAmount,
	}, nil
}

func (s *Service) ExecuteOABalanceRecharge(ctx context.Context, secret *models.OAAppSecret, input OABalanceRechargeInput) (*OABalanceRechargeResult, error) {
	if err := s.requireUpstreamClient(); err != nil {
		return nil, err
	}
	if s.db() == nil {
		return nil, errors.New("database not configured")
	}
	if secret == nil || secret.Status != models.OASecretStatusActive {
		return nil, ErrForbidden
	}

	orderNo := strings.TrimSpace(input.OrderNo)
	email := strings.TrimSpace(input.Email)
	note := strings.TrimSpace(input.Note)
	if orderNo == "" || utf8.RuneCountInString(orderNo) > 128 {
		return nil, withStableReason(ErrBadRequest, "order_no is required and must be <= 128 characters")
	}
	if email == "" || utf8.RuneCountInString(email) > 255 {
		return nil, withStableReason(ErrBadRequest, "email is required and must be <= 255 characters")
	}
	if err := validateMaxRunes("note", note, 500); err != nil {
		return nil, err
	}
	if math.IsNaN(input.Amount) || math.IsInf(input.Amount, 0) || input.Amount <= 0 || input.Amount > 10000000 {
		return nil, withStableReason(ErrBadRequest, "amount must be between 0 and 10000000")
	}

	var resetPlatforms []string
	var err error
	if input.ResetPlatformQuotas {
		resetPlatforms, err = normalizeAndValidateQuotaPlatforms(input.ResetPlatforms)
		if err != nil {
			return nil, err
		}
	} else {
		resetPlatforms = []string{}
	}

	digest := computeOARechargeDigest(email, input.Amount, input.ResetPlatformQuotas, resetPlatforms)
	existing, err := s.getOABalanceRechargeByOrderNo(ctx, orderNo)
	if err != nil && !errors.Is(err, ErrNotFound) {
		return nil, err
	}

	persistCtx := context.WithoutCancel(ctx)
	var rec *models.OABalanceRecharge
	if existing != nil {
		if existing.RequestDigest != digest {
			return nil, withStableReason(ErrConflict, "order_no_parameter_mismatch")
		}
		if existing.Status == models.OARechargeStatusSucceeded {
			return s.buildOARechargeResult(ctx, existing, true)
		}
		if existing.Status == models.OARechargeStatusPending {
			return nil, withStableReason(ErrConflict, "order_no_in_progress")
		}
		// Atomically claim retry on failed / partial_success to prevent concurrent double execution.
		claimRes, claimErr := s.db().ExecContext(ctx, `
UPDATE oa_balance_recharges
SET status = ?, updated_at = ?
WHERE id = ? AND status IN (?, ?)
`, models.OARechargeStatusPending, formatTime(s.now()), existing.ID, models.OARechargeStatusFailed, models.OARechargeStatusPartialSuccess)
		if claimErr != nil {
			return nil, claimErr
		}
		claimed, _ := claimRes.RowsAffected()
		if claimed == 0 {
			return nil, withStableReason(ErrConflict, "order_no_in_progress")
		}
		rec = existing
		rec.Status = models.OARechargeStatusPending
	} else {
		user, lookupErr := s.upstream.FindUserByExactEmail(ctx, email)
		if errors.Is(lookupErr, sub2api.ErrUserNotFound) {
			return nil, withStableReason(ErrNotFound, "upstream_user_not_found")
		}
		if errors.Is(lookupErr, sub2api.ErrDuplicateUserEmail) {
			return nil, withStableReason(ErrConflict, "duplicate_upstream_user_email")
		}
		if lookupErr != nil {
			return nil, fmt.Errorf("%w: %w", ErrUpstreamFailed, lookupErr)
		}

		now := s.now()
		utc8Loc := mustUTC8Location()
		monthKey := now.In(utc8Loc).Format("2006-01")
		rec, err = s.insertPendingOABalanceRecharge(ctx, models.OABalanceRecharge{
			OrderNo:               orderNo,
			AppSecretID:           secret.ID,
			AppSecretNameSnapshot: secret.Name,
			Email:                 strings.TrimSpace(user.Email),
			UpstreamUserID:        user.ID,
			Username:              strings.TrimSpace(user.Username),
			Amount:                input.Amount,
			Note:                  note,
			ResetPlatformQuotas:   input.ResetPlatformQuotas,
			ResetPlatforms:        resetPlatforms,
			RequestDigest:         digest,
			BalanceStatus:         models.OARechargeStatusPending,
			QuotaResetStatus:      models.QuotaResetStatusNotRequested,
			QuotaResetDetailJSON:  "[]",
			Status:                models.OARechargeStatusPending,
			MonthKeyUTC8:          monthKey,
			CreatedAt:             now,
			UpdatedAt:             now,
		})
		if err != nil {
			return nil, err
		}
	}

	// Step 1: Charge balance via CreateAndRedeemCode (unless already succeeded in a prior partial attempt).
	if rec.BalanceStatus != models.OARechargeStatusSucceeded {
		codeHash := hashToken(orderNo)
		shortCode := "oa-" + codeHash[:24]
		idempKey := "giftcode-oa-recharge-" + codeHash
		upstreamNotes := fmt.Sprintf("OA充值[单号:%s]", orderNo)
		if note != "" {
			upstreamNotes += " " + note
		}
		created, chargeErr := s.upstream.CreateAndRedeemCode(ctx, idempKey, sub2api.CreateAndRedeemCodeInput{
			Code:   shortCode,
			Type:   "balance",
			Value:  rec.Amount,
			UserID: rec.UpstreamUserID,
			Notes:  upstreamNotes,
		})
		if chargeErr == nil {
			chargeErr = validateDirectChargeRedeemed(created, rec.UpstreamUserID)
		}
		if chargeErr != nil {
			now := s.now()
			rec.BalanceStatus = models.OARechargeStatusFailed
			rec.Status = models.OARechargeStatusFailed
			rec.ErrorMessage = chargeErr.Error()
			rec.UpdatedAt = now
			if updErr := s.updateOABalanceRecharge(persistCtx, rec); updErr != nil {
				return nil, updErr
			}
			s.recordAuditBestEffort(persistCtx, BalanceMgmtAuditInput{
				Category:     models.AuditCategoryOARecharge,
				Action:       "oa_recharge",
				ActorType:    models.AuditActorOASecret,
				ActorID:      secret.ID,
				ActorLabel:   secret.Name,
				TargetType:   "user",
				TargetID:     strconv.FormatInt(rec.UpstreamUserID, 10),
				TargetLabel:  rec.Email,
				Summary:      fmt.Sprintf("OA 充值失败[单号:%s] 金额 %.2f USD", rec.OrderNo, rec.Amount),
				Status:       models.AuditStatusFailed,
				ErrorMessage: chargeErr.Error(),
			})
			result, _ := s.buildOARechargeResult(persistCtx, rec, false)
			var apiErr *sub2api.APIError
			if errors.As(chargeErr, &apiErr) && apiErr.Status == 409 {
				return result, ErrConflict
			}
			return result, fmt.Errorf("%w: %w", ErrUpstreamFailed, chargeErr)
		}

		now := s.now()
		rec.BalanceStatus = models.OARechargeStatusSucceeded
		rec.UpstreamCode = created.Code
		rec.UpstreamCodeID = &created.ID
		rec.UpdatedAt = now
		if err := s.updateOABalanceRecharge(persistCtx, rec); err != nil {
			return nil, err
		}
	}

	// Step 2: Optionally reset platform quotas across all windows.
	if rec.ResetPlatformQuotas {
		qStatus, qResults, qErr := s.resetUserPlatformQuotasAllWindows(ctx, rec.UpstreamUserID, rec.ResetPlatforms)
		rec.QuotaResetDetailJSON = marshalJSON(qResults)
		switch qStatus {
		case models.QuotaResetStatusSuccess:
			rec.QuotaResetStatus = models.QuotaResetStatusSucceeded
		case models.QuotaResetStatusSkipped:
			rec.QuotaResetStatus = models.QuotaResetStatusSkipped
		default:
			rec.QuotaResetStatus = models.QuotaResetStatusFailed
			rec.Status = models.OARechargeStatusPartialSuccess
			rec.ErrorMessage = qErr
			rec.UpdatedAt = s.now()
			if err := s.updateOABalanceRecharge(persistCtx, rec); err != nil {
				return nil, err
			}
			s.recordAuditBestEffort(persistCtx, BalanceMgmtAuditInput{
				Category:     models.AuditCategoryOARecharge,
				Action:       "oa_recharge",
				ActorType:    models.AuditActorOASecret,
				ActorID:      secret.ID,
				ActorLabel:   secret.Name,
				TargetType:   "user",
				TargetID:     strconv.FormatInt(rec.UpstreamUserID, 10),
				TargetLabel:  rec.Email,
				Summary:      fmt.Sprintf("OA 充值部分成功[单号:%s]：余额 %.2f USD 已入账，平台限额重置失败", rec.OrderNo, rec.Amount),
				Status:       models.AuditStatusPartialSuccess,
				ErrorMessage: qErr,
			})
			result, _ := s.buildOARechargeResult(persistCtx, rec, false)
			return result, withStableReason(ErrUpstreamFailed, "partial_success_quota_reset_failed")
		}
	} else {
		rec.QuotaResetStatus = models.QuotaResetStatusNotRequested
		rec.QuotaResetDetailJSON = "[]"
	}

	now := s.now()
	rec.Status = models.OARechargeStatusSucceeded
	rec.ErrorMessage = ""
	rec.UpdatedAt = now
	rec.CompletedAt = &now
	if err := s.updateOABalanceRecharge(persistCtx, rec); err != nil {
		return nil, err
	}

	s.recordAuditBestEffort(persistCtx, BalanceMgmtAuditInput{
		Category:    models.AuditCategoryOARecharge,
		Action:      "oa_recharge",
		ActorType:   models.AuditActorOASecret,
		ActorID:     secret.ID,
		ActorLabel:  secret.Name,
		TargetType:  "user",
		TargetID:    strconv.FormatInt(rec.UpstreamUserID, 10),
		TargetLabel: rec.Email,
		Summary:     fmt.Sprintf("OA 充值成功[单号:%s]：金额 %.2f USD，限额重置=%s", rec.OrderNo, rec.Amount, rec.QuotaResetStatus),
		AfterJSON:   marshalJSON(rec),
		Status:      models.AuditStatusSuccess,
	})
	return s.buildOARechargeResult(persistCtx, rec, false)
}

func (s *Service) buildOARechargeResult(ctx context.Context, rec *models.OABalanceRecharge, replay bool) (*OABalanceRechargeResult, error) {
	utc8Loc := mustUTC8Location()
	count, totalAmount, err := s.countOAMonthlyBalanceSuccesses(ctx, rec.UpstreamUserID, "Asia/Shanghai", utc8Loc, s.now())
	if err != nil {
		count = 0
		totalAmount = 0
	}
	results := safeUnmarshalRaw(rec.QuotaResetDetailJSON, []QuotaWindowResetResult{})
	return &OABalanceRechargeResult{
		OrderNo:              rec.OrderNo,
		IdempotentReplay:     replay,
		Status:               rec.Status,
		Email:                rec.Email,
		UpstreamUserID:       rec.UpstreamUserID,
		Username:             rec.Username,
		Amount:               rec.Amount,
		UpstreamCode:         rec.UpstreamCode,
		BalanceStatus:        rec.BalanceStatus,
		QuotaResetStatus:     rec.QuotaResetStatus,
		QuotaResetResults:    results,
		MonthlySuccessCount:  count,
		MonthlySuccessAmount: totalAmount,
		ErrorMessage:         rec.ErrorMessage,
	}, nil
}

func (s *Service) RecordOAAPICallLog(ctx context.Context, input OAAPICallLogInput) error {
	if s.db() == nil {
		return nil
	}
	now := formatTime(s.now())
	_, err := s.db().ExecContext(context.WithoutCancel(ctx), `
INSERT INTO oa_api_call_logs (
  app_secret_id, app_secret_name, endpoint, http_method, order_no, target_email,
  request_summary_json, http_status, result_status, error_message, client_ip, duration_ms, created_at
) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)
`,
		input.AppSecretID,
		strings.TrimSpace(input.AppSecretName),
		strings.TrimSpace(input.Endpoint),
		strings.TrimSpace(input.HTTPMethod),
		strings.TrimSpace(input.OrderNo),
		strings.TrimSpace(input.TargetEmail),
		emptyJSONObject(input.RequestSummaryJSON),
		input.HTTPStatus,
		strings.TrimSpace(input.ResultStatus),
		strings.TrimSpace(input.ErrorMessage),
		strings.TrimSpace(input.ClientIP),
		input.DurationMs,
		now,
	)
	return err
}

func (s *Service) ListOABalanceRecharges(ctx context.Context, filter OABalanceRechargeFilter) (*OABalanceRechargePage, error) {
	if s.db() == nil {
		return nil, errors.New("database not configured")
	}
	page, pageSize := normalizePagination(filter.Page, filter.PageSize, 20, 100)
	clauses := make([]string, 0, 5)
	args := make([]any, 0, 8)
	if v := strings.TrimSpace(filter.OrderNo); v != "" {
		clauses = append(clauses, `order_no LIKE ? ESCAPE '\'`)
		args = append(args, likeContainsPattern(v))
	}
	if v := strings.TrimSpace(filter.Email); v != "" {
		clauses = append(clauses, `email LIKE ? ESCAPE '\'`)
		args = append(args, likeContainsPattern(v))
	}
	if v := strings.TrimSpace(filter.Month); v != "" {
		clauses = append(clauses, "month_key_utc8 = ?")
		args = append(args, v)
	}
	if v := strings.TrimSpace(filter.Status); v != "" {
		clauses = append(clauses, "status = ?")
		args = append(args, v)
	}
	if filter.AppSecretID > 0 {
		clauses = append(clauses, "app_secret_id = ?")
		args = append(args, filter.AppSecretID)
	}
	whereSQL := ""
	if len(clauses) > 0 {
		whereSQL = "WHERE " + strings.Join(clauses, " AND ")
	}
	var total int64
	if err := s.db().QueryRowContext(ctx, `SELECT COUNT(1) FROM oa_balance_recharges `+whereSQL, args...).Scan(&total); err != nil {
		return nil, err
	}
	offset := (page - 1) * pageSize
	queryArgs := append(append([]any(nil), args...), pageSize, offset)
	rows, err := s.db().QueryContext(ctx, `
SELECT id, order_no, app_secret_id, app_secret_name_snapshot, email, upstream_user_id, username,
       amount, note, reset_platform_quotas, reset_platforms_json, request_digest,
       upstream_code, upstream_code_id, balance_status, quota_reset_status, quota_reset_detail_json,
       status, error_message, month_key_utc8, created_at, updated_at, completed_at
FROM oa_balance_recharges
`+whereSQL+`
ORDER BY id DESC
LIMIT ? OFFSET ?
`, queryArgs...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	items := make([]models.OABalanceRecharge, 0)
	for rows.Next() {
		item, err := scanOABalanceRecharge(rows)
		if err != nil {
			return nil, err
		}
		items = append(items, item)
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	return &OABalanceRechargePage{
		Items:    items,
		Total:    total,
		Page:     page,
		PageSize: pageSize,
		Pages:    calcTotalPages(total, pageSize),
	}, nil
}

func (s *Service) ListOAAPICallLogs(ctx context.Context, filter OAAPICallLogFilter) (*OAAPICallLogPage, error) {
	if s.db() == nil {
		return nil, errors.New("database not configured")
	}
	page, pageSize := normalizePagination(filter.Page, filter.PageSize, 20, 100)
	clauses := make([]string, 0, 6)
	args := make([]any, 0, 8)
	if filter.AppSecretID > 0 {
		clauses = append(clauses, "app_secret_id = ?")
		args = append(args, filter.AppSecretID)
	}
	if v := strings.TrimSpace(filter.Endpoint); v != "" {
		clauses = append(clauses, `endpoint LIKE ? ESCAPE '\'`)
		args = append(args, likeContainsPattern(v))
	}
	if v := strings.TrimSpace(filter.OrderNo); v != "" {
		clauses = append(clauses, `order_no LIKE ? ESCAPE '\'`)
		args = append(args, likeContainsPattern(v))
	}
	if v := strings.TrimSpace(filter.Email); v != "" {
		clauses = append(clauses, `target_email LIKE ? ESCAPE '\'`)
		args = append(args, likeContainsPattern(v))
	}
	if v := strings.TrimSpace(filter.ResultStatus); v != "" {
		clauses = append(clauses, "result_status = ?")
		args = append(args, v)
	}
	if filter.HTTPStatus > 0 {
		clauses = append(clauses, "http_status = ?")
		args = append(args, filter.HTTPStatus)
	}
	whereSQL := ""
	if len(clauses) > 0 {
		whereSQL = "WHERE " + strings.Join(clauses, " AND ")
	}
	var total int64
	if err := s.db().QueryRowContext(ctx, `SELECT COUNT(1) FROM oa_api_call_logs `+whereSQL, args...).Scan(&total); err != nil {
		return nil, err
	}
	offset := (page - 1) * pageSize
	queryArgs := append(append([]any(nil), args...), pageSize, offset)
	rows, err := s.db().QueryContext(ctx, `
SELECT id, app_secret_id, app_secret_name, endpoint, http_method, order_no, target_email,
       request_summary_json, http_status, result_status, error_message, client_ip, duration_ms, created_at
FROM oa_api_call_logs
`+whereSQL+`
ORDER BY id DESC
LIMIT ? OFFSET ?
`, queryArgs...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	items := make([]models.OAAPICallLog, 0)
	for rows.Next() {
		var item models.OAAPICallLog
		var appSecretID sql.NullInt64
		var createdAtRaw string
		if err := rows.Scan(
			&item.ID,
			&appSecretID,
			&item.AppSecretName,
			&item.Endpoint,
			&item.HTTPMethod,
			&item.OrderNo,
			&item.TargetEmail,
			&item.RequestSummaryJSON,
			&item.HTTPStatus,
			&item.ResultStatus,
			&item.ErrorMessage,
			&item.ClientIP,
			&item.DurationMs,
			&createdAtRaw,
		); err != nil {
			return nil, err
		}
		item.AppSecretID = parseNullableInt64(appSecretID)
		if item.CreatedAt, err = parseNonNullTime(createdAtRaw); err != nil {
			return nil, err
		}
		items = append(items, item)
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	return &OAAPICallLogPage{
		Items:    items,
		Total:    total,
		Page:     page,
		PageSize: pageSize,
		Pages:    calcTotalPages(total, pageSize),
	}, nil
}

func resolveTimeLocation(tzName string) (string, *time.Location, error) {
	tz := strings.TrimSpace(tzName)
	if tz == "" {
		tz = "Asia/Shanghai"
	}
	if strings.EqualFold(tz, "Local") {
		return "", nil, withStableReason(ErrBadRequest, "timezone cannot be Local")
	}
	loc, err := time.LoadLocation(tz)
	if err != nil {
		return "", nil, withStableReason(ErrBadRequest, fmt.Sprintf("invalid timezone: %s", tz))
	}
	return tz, loc, nil
}

func mustUTC8Location() *time.Location {
	if loc, err := time.LoadLocation("Asia/Shanghai"); err == nil && loc != nil {
		return loc
	}
	return time.FixedZone("Asia/Shanghai", 8*3600)
}

func (s *Service) countOAMonthlyBalanceSuccesses(ctx context.Context, upstreamUserID int64, tzName string, loc *time.Location, now time.Time) (int, float64, error) {
	if tzName == "Asia/Shanghai" {
		monthKey := now.In(loc).Format("2006-01")
		var count int
		var totalAmount float64
		if err := s.db().QueryRowContext(ctx, `
SELECT COUNT(1), COALESCE(SUM(amount), 0)
FROM oa_balance_recharges
WHERE upstream_user_id = ? AND month_key_utc8 = ? AND balance_status = ?
`, upstreamUserID, monthKey, models.OARechargeStatusSucceeded).Scan(&count, &totalAmount); err != nil {
			return 0, 0, err
		}
		return count, totalAmount, nil
	}

	localNow := now.In(loc)
	monthStartUTC := time.Date(localNow.Year(), localNow.Month(), 1, 0, 0, 0, 0, loc).UTC()
	nextMonthStartUTC := time.Date(localNow.Year(), localNow.Month()+1, 1, 0, 0, 0, 0, loc).UTC()
	rows, err := s.db().QueryContext(ctx, `
SELECT amount, created_at
FROM oa_balance_recharges
WHERE upstream_user_id = ? AND balance_status = ?
`, upstreamUserID, models.OARechargeStatusSucceeded)
	if err != nil {
		return 0, 0, err
	}
	defer rows.Close()

	count := 0
	totalAmount := 0.0
	for rows.Next() {
		var amount float64
		var createdAtRaw string
		if err := rows.Scan(&amount, &createdAtRaw); err != nil {
			return 0, 0, err
		}
		createdAt, err := parseNonNullTime(createdAtRaw)
		if err != nil {
			return 0, 0, err
		}
		if !createdAt.Before(monthStartUTC) && createdAt.Before(nextMonthStartUTC) {
			count++
			totalAmount += amount
		}
	}
	if err := rows.Err(); err != nil {
		return 0, 0, err
	}
	return count, totalAmount, nil
}

func computeOARechargeDigest(email string, amount float64, resetQuotas bool, resetPlatforms []string) string {
	sorted := append([]string(nil), resetPlatforms...)
	sort.Strings(sorted)
	payload := marshalJSON(map[string]any{
		"email":                 strings.ToLower(strings.TrimSpace(email)),
		"amount":                amount,
		"reset_platform_quotas": resetQuotas,
		"reset_platforms":       sorted,
	})
	return hashToken(payload)
}

func (s *Service) getOABalanceRechargeByOrderNo(ctx context.Context, orderNo string) (*models.OABalanceRecharge, error) {
	row := s.db().QueryRowContext(ctx, `
SELECT id, order_no, app_secret_id, app_secret_name_snapshot, email, upstream_user_id, username,
       amount, note, reset_platform_quotas, reset_platforms_json, request_digest,
       upstream_code, upstream_code_id, balance_status, quota_reset_status, quota_reset_detail_json,
       status, error_message, month_key_utc8, created_at, updated_at, completed_at
FROM oa_balance_recharges
WHERE order_no = ?
`, orderNo)
	item, err := scanOABalanceRecharge(row)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, ErrNotFound
	}
	if err != nil {
		return nil, err
	}
	return &item, nil
}

func (s *Service) insertPendingOABalanceRecharge(ctx context.Context, rec models.OABalanceRecharge) (*models.OABalanceRecharge, error) {
	res, err := s.db().ExecContext(ctx, `
INSERT INTO oa_balance_recharges (
  order_no, app_secret_id, app_secret_name_snapshot, email, upstream_user_id, username,
  amount, note, reset_platform_quotas, reset_platforms_json, request_digest,
  upstream_code, upstream_code_id, balance_status, quota_reset_status, quota_reset_detail_json,
  status, error_message, month_key_utc8, created_at, updated_at, completed_at
) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, '', NULL, ?, ?, ?, ?, '', ?, ?, ?, NULL)
`,
		rec.OrderNo, rec.AppSecretID, rec.AppSecretNameSnapshot, rec.Email, rec.UpstreamUserID, rec.Username,
		rec.Amount, rec.Note, boolToInt(rec.ResetPlatformQuotas), marshalJSON(rec.ResetPlatforms), rec.RequestDigest,
		rec.BalanceStatus, rec.QuotaResetStatus, rec.QuotaResetDetailJSON,
		rec.Status, rec.MonthKeyUTC8, formatTime(rec.CreatedAt), formatTime(rec.UpdatedAt),
	)
	if err != nil {
		if strings.Contains(strings.ToLower(err.Error()), "unique") {
			return nil, withStableReason(ErrConflict, "order_no_in_progress")
		}
		return nil, err
	}
	id, err := res.LastInsertId()
	if err != nil {
		return nil, err
	}
	rec.ID = id
	return &rec, nil
}

func (s *Service) updateOABalanceRecharge(ctx context.Context, rec *models.OABalanceRecharge) error {
	_, err := s.db().ExecContext(ctx, `
UPDATE oa_balance_recharges
SET upstream_code = ?, upstream_code_id = ?, balance_status = ?,
    quota_reset_status = ?, quota_reset_detail_json = ?, status = ?,
    error_message = ?, updated_at = ?, completed_at = ?
WHERE id = ?
`,
		rec.UpstreamCode, rec.UpstreamCodeID, rec.BalanceStatus,
		rec.QuotaResetStatus, rec.QuotaResetDetailJSON, rec.Status,
		rec.ErrorMessage, formatTime(rec.UpdatedAt), formatNullableTime(rec.CompletedAt), rec.ID,
	)
	return err
}

func scanOASecret(scanner interface{ Scan(...any) error }) (models.OAAppSecret, error) {
	var item models.OAAppSecret
	var lastUsedRaw, revokedRaw sql.NullString
	var createdAtRaw, updatedAtRaw string
	err := scanner.Scan(
		&item.ID,
		&item.Name,
		&item.Description,
		&item.SecretPrefix,
		&item.SecretHash,
		&item.Status,
		&lastUsedRaw,
		&revokedRaw,
		&item.CreatedByUpstreamUser,
		&createdAtRaw,
		&updatedAtRaw,
	)
	if err != nil {
		return item, err
	}
	if item.LastUsedAt, err = scanMaybeTime(lastUsedRaw); err != nil {
		return item, err
	}
	if item.RevokedAt, err = scanMaybeTime(revokedRaw); err != nil {
		return item, err
	}
	if item.CreatedAt, err = parseNonNullTime(createdAtRaw); err != nil {
		return item, err
	}
	if item.UpdatedAt, err = parseNonNullTime(updatedAtRaw); err != nil {
		return item, err
	}
	return item, nil
}

func scanOABalanceRecharge(scanner interface{ Scan(...any) error }) (models.OABalanceRecharge, error) {
	var item models.OABalanceRecharge
	var resetQuotasInt int
	var resetPlatformsJSON string
	var upstreamCodeID sql.NullInt64
	var createdAtRaw, updatedAtRaw string
	var completedAtRaw sql.NullString

	err := scanner.Scan(
		&item.ID,
		&item.OrderNo,
		&item.AppSecretID,
		&item.AppSecretNameSnapshot,
		&item.Email,
		&item.UpstreamUserID,
		&item.Username,
		&item.Amount,
		&item.Note,
		&resetQuotasInt,
		&resetPlatformsJSON,
		&item.RequestDigest,
		&item.UpstreamCode,
		&upstreamCodeID,
		&item.BalanceStatus,
		&item.QuotaResetStatus,
		&item.QuotaResetDetailJSON,
		&item.Status,
		&item.ErrorMessage,
		&item.MonthKeyUTC8,
		&createdAtRaw,
		&updatedAtRaw,
		&completedAtRaw,
	)
	if err != nil {
		return item, err
	}
	item.ResetPlatformQuotas = resetQuotasInt != 0
	item.UpstreamCodeID = parseNullableInt64(upstreamCodeID)
	if item.ResetPlatforms, err = decodeStringSliceJSON(resetPlatformsJSON); err != nil {
		return item, err
	}
	if item.CreatedAt, err = parseNonNullTime(createdAtRaw); err != nil {
		return item, err
	}
	if item.UpdatedAt, err = parseNonNullTime(updatedAtRaw); err != nil {
		return item, err
	}
	if item.CompletedAt, err = scanMaybeTime(completedAtRaw); err != nil {
		return item, err
	}
	return item, nil
}

func normalizeAndValidateOASecretInput(input OASecretCreateInput) (string, string, error) {
	name := strings.TrimSpace(input.Name)
	desc := strings.TrimSpace(input.Description)
	if name == "" {
		return "", "", withStableReason(ErrBadRequest, "secret name is required")
	}
	if err := validateMaxRunes("name", name, 80); err != nil {
		return "", "", err
	}
	if err := validateMaxRunes("description", desc, 255); err != nil {
		return "", "", err
	}
	return name, desc, nil
}
