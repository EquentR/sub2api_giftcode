package app

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"math"
	"strconv"
	"strings"

	"sub2api-giftcode/backend/internal/models"
	"sub2api-giftcode/backend/internal/sub2api"
)

type TargetUserConfig struct {
	TargetScope     string  `json:"target_scope"`
	ExcludeAdmin    bool    `json:"exclude_admin"`
	ExcludeDisabled bool    `json:"exclude_disabled"`
	SelectedUserIDs []int64 `json:"selected_user_ids"`
	ExcludedUserIDs []int64 `json:"excluded_user_ids"`
}

type BalanceOperationAdhocInput struct {
	Mode                string   `json:"mode"`
	Amount              float64  `json:"amount"`
	Note                string   `json:"note"`
	TargetScope         string   `json:"target_scope"`
	ExcludeAdmin        bool     `json:"exclude_admin"`
	ExcludeDisabled     bool     `json:"exclude_disabled"`
	SelectedUserIDs     []int64  `json:"selected_user_ids"`
	ExcludedUserIDs     []int64  `json:"excluded_user_ids"`
	ResetPlatformQuotas bool     `json:"reset_platform_quotas"`
	ResetPlatforms      []string `json:"reset_platforms"`
}

type BalanceOperationRunsFilter struct {
	RuleID      int64
	TriggerType string
	Status      string
	Page        int
	PageSize    int
}

type BalanceOperationRunsPage struct {
	Items    []models.BalanceOperationRun `json:"items"`
	Total    int64                        `json:"total"`
	Page     int                          `json:"page"`
	PageSize int                          `json:"page_size"`
	Pages    int                          `json:"pages"`
}

type QuotaWindowResetResult struct {
	Platform string `json:"platform"`
	Window   string `json:"window"`
	Status   string `json:"status"`
	Error    string `json:"error,omitempty"`
}

type UpstreamBalanceUserItem struct {
	ID       int64   `json:"id"`
	Email    string  `json:"email"`
	Username string  `json:"username"`
	Role     string  `json:"role"`
	Status   string  `json:"status"`
	Balance  float64 `json:"balance"`
}

func (s *Service) ListUpstreamUsersForBalanceMgmt(ctx context.Context, operator *SessionUser) ([]UpstreamBalanceUserItem, error) {
	if err := s.requireUpstreamClient(); err != nil {
		return nil, err
	}
	if operator == nil || !operator.IsAdmin {
		return nil, ErrForbidden
	}
	users, err := s.upstream.ListUsersAll(ctx)
	if err != nil {
		return nil, ErrUpstreamFailed
	}
	out := make([]UpstreamBalanceUserItem, 0, len(users))
	for _, u := range users {
		if u.DeletedAt != nil {
			continue
		}
		out = append(out, UpstreamBalanceUserItem{
			ID:       u.ID,
			Email:    strings.TrimSpace(u.Email),
			Username: strings.TrimSpace(u.Username),
			Role:     strings.TrimSpace(u.Role),
			Status:   strings.TrimSpace(u.Status),
			Balance:  u.Balance,
		})
	}
	return out, nil
}

func (s *Service) RunAdhocBalanceOperation(ctx context.Context, operator *SessionUser, input BalanceOperationAdhocInput) (*models.BalanceOperationRun, error) {
	if err := s.requireUpstreamClient(); err != nil {
		return nil, err
	}
	if s.db() == nil {
		return nil, errors.New("database not configured")
	}
	if operator == nil || !operator.IsAdmin {
		return nil, ErrForbidden
	}

	mode := strings.ToLower(strings.TrimSpace(input.Mode))
	amount := input.Amount
	if err := validateMaxRunes("note", strings.TrimSpace(input.Note), 500); err != nil {
		return nil, err
	}
	switch mode {
	case models.BalanceModeResetSet, models.BalanceModeAdd:
		if math.IsNaN(amount) || math.IsInf(amount, 0) || amount <= 0 || amount > 10000000 {
			return nil, withStableReason(ErrBadRequest, "amount must be between 0 and 10000000")
		}
	case models.BalanceModeReclaimZero:
		amount = 0
	default:
		return nil, withStableReason(ErrBadRequest, "invalid balance mode")
	}

	targetCfg, err := normalizeAndValidateTargetConfig(TargetUserConfig{
		TargetScope:     input.TargetScope,
		ExcludeAdmin:    input.ExcludeAdmin,
		ExcludeDisabled: input.ExcludeDisabled,
		SelectedUserIDs: input.SelectedUserIDs,
		ExcludedUserIDs: input.ExcludedUserIDs,
	})
	if err != nil {
		return nil, err
	}
	platforms, err := normalizeAndValidateQuotaPlatforms(input.ResetPlatforms)
	if err != nil {
		return nil, err
	}

	token, err := newRandomToken(10)
	if err != nil {
		return nil, err
	}
	now := s.now()
	runKey := fmt.Sprintf("manual-adhoc-%s", token)
	res, err := s.db().ExecContext(ctx, `
INSERT INTO balance_operation_runs (
  run_key, rule_id, rule_name_snapshot, trigger_type, mode, amount, note,
  reset_platform_quotas, reset_platforms_json, target_config_json,
  operator_upstream_user_id, operator_email, status, started_at, created_at
) VALUES (?, NULL, '', ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)
`,
		runKey,
		models.BalanceRunTriggerManualAdhoc,
		mode,
		amount,
		strings.TrimSpace(input.Note),
		boolToInt(input.ResetPlatformQuotas),
		marshalJSON(platforms),
		marshalJSON(targetCfg),
		operator.User.ID,
		actorEmailOrUsername(operator),
		models.BalanceRunStatusRunning,
		formatTime(now),
		formatTime(now),
	)
	if err != nil {
		return nil, err
	}
	runID, err := res.LastInsertId()
	if err != nil {
		return nil, err
	}
	if err := s.executeClaimedBalanceRun(ctx, runID); err != nil {
		return nil, err
	}
	return s.GetBalanceOperationRun(ctx, runID)
}

func (s *Service) TriggerBalanceScheduleRuleNow(ctx context.Context, operator *SessionUser, ruleID int64) (*models.BalanceOperationRun, error) {
	if err := s.requireUpstreamClient(); err != nil {
		return nil, err
	}
	if s.db() == nil {
		return nil, errors.New("database not configured")
	}
	if operator == nil || !operator.IsAdmin {
		return nil, ErrForbidden
	}
	rule, err := s.GetBalanceScheduleRule(ctx, ruleID)
	if err != nil {
		return nil, err
	}

	token, err := newRandomToken(10)
	if err != nil {
		return nil, err
	}
	now := s.now()
	runKey := fmt.Sprintf("manual-rule-%d-%s", rule.ID, token)
	targetCfg := TargetUserConfig{
		TargetScope:     rule.TargetScope,
		ExcludeAdmin:    rule.ExcludeAdmin,
		ExcludeDisabled: rule.ExcludeDisabled,
		SelectedUserIDs: rule.SelectedUserIDs,
		ExcludedUserIDs: rule.ExcludedUserIDs,
	}
	res, err := s.db().ExecContext(ctx, `
INSERT INTO balance_operation_runs (
  run_key, rule_id, rule_name_snapshot, trigger_type, mode, amount, note,
  reset_platform_quotas, reset_platforms_json, target_config_json,
  operator_upstream_user_id, operator_email, status, started_at, created_at
) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)
`,
		runKey,
		rule.ID,
		rule.Name,
		models.BalanceRunTriggerManualRule,
		rule.Mode,
		rule.Amount,
		rule.Note,
		boolToInt(rule.ResetPlatformQuotas),
		marshalJSON(rule.ResetPlatforms),
		marshalJSON(targetCfg),
		operator.User.ID,
		actorEmailOrUsername(operator),
		models.BalanceRunStatusRunning,
		formatTime(now),
		formatTime(now),
	)
	if err != nil {
		return nil, err
	}
	runID, err := res.LastInsertId()
	if err != nil {
		return nil, err
	}
	if err := s.executeClaimedBalanceRun(ctx, runID); err != nil {
		return nil, err
	}
	return s.GetBalanceOperationRun(ctx, runID)
}

func (s *Service) executeClaimedBalanceRun(ctx context.Context, runID int64) error {
	run, err := s.GetBalanceOperationRun(ctx, runID)
	if err != nil {
		return err
	}
	if err := s.requireUpstreamClient(); err != nil {
		return s.finalizeFailedBalanceRun(ctx, run, err)
	}

	users, err := s.upstream.ListUsersAll(ctx)
	if err != nil {
		return s.finalizeFailedBalanceRun(ctx, run, err)
	}

	targetCfg := safeUnmarshalRaw(run.TargetConfigJSON, TargetUserConfig{
		TargetScope:     models.TargetScopeAll,
		ExcludeAdmin:    true,
		ExcludeDisabled: true,
	})
	matched := s.filterTargetUsers(users, targetCfg)
	run.TotalUsers = countActiveNonDeletedUsers(users)
	run.MatchedUsers = len(matched)
	persistCtx := context.WithoutCancel(ctx)
	if _, err := s.db().ExecContext(persistCtx, `
UPDATE balance_operation_runs
SET total_users = ?, matched_users = ?
WHERE id = ?
`, run.TotalUsers, run.MatchedUsers, run.ID); err != nil {
		return err
	}

	for _, user := range matched {
		detail := s.processBalanceRunUser(ctx, run, user)
		if err := s.insertBalanceOperationRunDetail(persistCtx, detail); err != nil {
			return err
		}
	}

	return s.recalculateAndFinalizeBalanceRun(persistCtx, run.ID, "execute_run", auditActorTypeForRun(run.TriggerType), run.OperatorUpstreamUserID, run.OperatorEmail)
}

func (s *Service) RetryFailedBalanceOperationRun(ctx context.Context, operator *SessionUser, runID int64) (*models.BalanceOperationRun, error) {
	if err := s.requireUpstreamClient(); err != nil {
		return nil, err
	}
	if s.db() == nil {
		return nil, errors.New("database not configured")
	}
	if operator == nil || !operator.IsAdmin {
		return nil, ErrForbidden
	}
	run, err := s.GetBalanceOperationRun(ctx, runID)
	if err != nil {
		return nil, err
	}
	if run.Status == models.BalanceRunStatusRunning {
		return nil, withStableReason(ErrConflict, "balance run is still running")
	}
	if run.Status != models.BalanceRunStatusCompletedWithFailures && run.Status != models.BalanceRunStatusFailed {
		return nil, withStableReason(ErrBadRequest, "no failed items to retry")
	}

	details, err := s.ListBalanceOperationRunDetails(ctx, runID)
	if err != nil {
		return nil, err
	}
	hasFailedDetail := false
	for _, detail := range details {
		if detail.Status == models.ItemStatusFailed {
			hasFailedDetail = true
			break
		}
	}
	if !hasFailedDetail {
		return nil, withStableReason(ErrBadRequest, "no failed items to retry")
	}

	claimRes, err := s.db().ExecContext(ctx, `
UPDATE balance_operation_runs
SET status = ?
WHERE id = ? AND status IN (?, ?)
`, models.BalanceRunStatusRunning, runID, models.BalanceRunStatusCompletedWithFailures, models.BalanceRunStatusFailed)
	if err != nil {
		return nil, err
	}
	claimed, _ := claimRes.RowsAffected()
	if claimed == 0 {
		return nil, withStableReason(ErrConflict, "balance run is still running")
	}

	persistCtx := context.WithoutCancel(ctx)
	details, err = s.ListBalanceOperationRunDetails(persistCtx, runID)
	if err != nil {
		_ = s.recalculateAndFinalizeBalanceRun(persistCtx, run.ID, "retry_failed", models.AuditActorAdmin, operator.User.ID, actorEmailOrUsername(operator))
		return nil, err
	}
	for _, detail := range details {
		if detail.Status != models.ItemStatusFailed {
			continue
		}
		retrySuffix, err := newRandomToken(6)
		if err != nil {
			_ = s.recalculateAndFinalizeBalanceRun(persistCtx, run.ID, "retry_failed", models.AuditActorAdmin, operator.User.ID, actorEmailOrUsername(operator))
			return nil, err
		}
		updated := s.retryBalanceRunDetail(ctx, run, detail, retrySuffix)
		if err := s.updateBalanceOperationRunDetail(persistCtx, updated); err != nil {
			_ = s.recalculateAndFinalizeBalanceRun(persistCtx, run.ID, "retry_failed", models.AuditActorAdmin, operator.User.ID, actorEmailOrUsername(operator))
			return nil, err
		}
	}

	if err := s.recalculateAndFinalizeBalanceRun(persistCtx, run.ID, "retry_failed", models.AuditActorAdmin, operator.User.ID, actorEmailOrUsername(operator)); err != nil {
		return nil, err
	}
	return s.GetBalanceOperationRun(persistCtx, run.ID)
}

func (s *Service) processBalanceRunUser(ctx context.Context, run *models.BalanceOperationRun, user sub2api.User) models.BalanceOperationRunDetail {
	now := s.now()
	detail := models.BalanceOperationRunDetail{
		RunID:                 run.ID,
		DetailKey:             fmt.Sprintf("%s:%d", run.RunKey, user.ID),
		UpstreamUserID:        user.ID,
		Email:                 strings.TrimSpace(user.Email),
		Username:              strings.TrimSpace(user.Username),
		UserRole:              strings.TrimSpace(user.Role),
		UserStatus:            strings.TrimSpace(user.Status),
		BeforeBalance:         user.Balance,
		AfterBalance:          user.Balance,
		QuotaResetStatus:      models.QuotaResetStatusNotRequested,
		QuotaResetDetailJSON:  "[]",
		UpstreamReferenceJSON: "{}",
		CreatedAt:             now,
		UpdatedAt:             now,
	}

	idempPrefix := fmt.Sprintf("giftcode-bal-%s-u%d", run.RunKey, user.ID)
	res := s.executeUserBalanceAction(ctx, idempPrefix, run.Mode, run.Amount, run.Note, user)
	detail.BeforeBalance = res.beforeBalance
	detail.AfterBalance = res.afterBalance
	detail.ReclaimedAmount = res.reclaimedAmount
	detail.GrantedAmount = res.grantedAmount
	detail.BalanceStatus = res.status
	detail.BalanceError = res.errMsg
	detail.UpstreamReferenceJSON = res.refJSON

	if run.ResetPlatformQuotas {
		if detail.BalanceStatus == models.ItemStatusFailed {
			detail.QuotaResetStatus = models.QuotaResetStatusNotRequested
		} else {
			qStatus, qResults, qErr := s.resetUserPlatformQuotasAllWindows(ctx, user.ID, run.ResetPlatforms)
			detail.QuotaResetStatus = qStatus
			detail.QuotaResetDetailJSON = marshalJSON(qResults)
			detail.QuotaResetError = qErr
		}
	}

	detail.Status = computeBalanceDetailStatus(detail.BalanceStatus, detail.QuotaResetStatus, run.ResetPlatformQuotas)
	detail.UpdatedAt = s.now()
	return detail
}

func (s *Service) retryBalanceRunDetail(ctx context.Context, run *models.BalanceOperationRun, detail models.BalanceOperationRunDetail, retrySuffix string) models.BalanceOperationRunDetail {
	detail.UpdatedAt = s.now()
	if detail.BalanceStatus == models.ItemStatusFailed {
		freshUser, err := s.upstream.GetUser(ctx, detail.UpstreamUserID)
		if err != nil {
			detail.BalanceError = err.Error()
			detail.Status = models.ItemStatusFailed
			return detail
		}
		idempPrefix := fmt.Sprintf("giftcode-bal-%s-u%d-r-%s", run.RunKey, detail.UpstreamUserID, retrySuffix)
		res := s.executeUserBalanceAction(ctx, idempPrefix, run.Mode, run.Amount, run.Note, *freshUser)
		detail.BeforeBalance = res.beforeBalance
		detail.AfterBalance = res.afterBalance
		detail.ReclaimedAmount = res.reclaimedAmount
		detail.GrantedAmount = res.grantedAmount
		detail.BalanceStatus = res.status
		detail.BalanceError = res.errMsg
		detail.UpstreamReferenceJSON = res.refJSON
	}

	if run.ResetPlatformQuotas && detail.BalanceStatus != models.ItemStatusFailed &&
		detail.QuotaResetStatus != models.QuotaResetStatusSuccess &&
		detail.QuotaResetStatus != models.QuotaResetStatusSkipped {
		qStatus, qResults, qErr := s.resetUserPlatformQuotasAllWindows(ctx, detail.UpstreamUserID, run.ResetPlatforms)
		detail.QuotaResetStatus = qStatus
		detail.QuotaResetDetailJSON = marshalJSON(qResults)
		detail.QuotaResetError = qErr
	}

	detail.Status = computeBalanceDetailStatus(detail.BalanceStatus, detail.QuotaResetStatus, run.ResetPlatformQuotas)
	detail.UpdatedAt = s.now()
	return detail
}

func computeBalanceDetailStatus(balanceStatus, quotaResetStatus string, resetRequested bool) string {
	if balanceStatus == models.ItemStatusFailed {
		return models.ItemStatusFailed
	}
	if resetRequested && quotaResetStatus == models.QuotaResetStatusFailed {
		return models.ItemStatusFailed
	}
	if balanceStatus == models.ItemStatusSuccess || (resetRequested && quotaResetStatus == models.QuotaResetStatusSuccess) {
		return models.ItemStatusSuccess
	}
	return models.ItemStatusSkipped
}

type balanceActionResult struct {
	beforeBalance   float64
	afterBalance    float64
	reclaimedAmount float64
	grantedAmount   float64
	status          string
	errMsg          string
	refJSON         string
}

func (s *Service) executeUserBalanceAction(ctx context.Context, idempPrefix, mode string, amount float64, customNote string, user sub2api.User) balanceActionResult {
	before := user.Balance
	out := balanceActionResult{
		beforeBalance: before,
		afterBalance:  before,
		refJSON:       "{}",
	}

	switch mode {
	case models.BalanceModeResetSet:
		reclaimed := 0.0
		if before > 0 {
			reclaimed = before
		}
		notes := buildBalanceActionNote(mode, before, reclaimed, amount, customNote)
		updated, err := s.upstream.UpdateUserBalance(ctx, idempPrefix+"-set", user.ID, "set", amount, notes)
		if err != nil {
			out.status = models.ItemStatusFailed
			out.errMsg = err.Error()
			return out
		}
		out.afterBalance = updated.Balance
		out.reclaimedAmount = reclaimed
		out.grantedAmount = amount
		out.status = models.ItemStatusSuccess
		out.refJSON = marshalJSON(map[string]any{"operation": "set", "target": amount, "notes": notes})
		return out

	case models.BalanceModeAdd:
		notes := buildBalanceActionNote(mode, before, 0, amount, customNote)
		if before+amount >= 0 {
			updated, err := s.upstream.UpdateUserBalance(ctx, idempPrefix+"-add", user.ID, "add", amount, notes)
			if err == nil {
				out.afterBalance = updated.Balance
				out.grantedAmount = amount
				out.status = models.ItemStatusSuccess
				out.refJSON = marshalJSON(map[string]any{"operation": "add", "amount": amount, "notes": notes})
				return out
			}
			if !isUpstreamNegativeBalanceErr(err) {
				out.status = models.ItemStatusFailed
				out.errMsg = err.Error()
				return out
			}
		}
		// Large negative debt where before + amount < 0: use create-and-redeem which has no >= 0 guard.
		shortCode := fmt.Sprintf("bm-%s", hashToken(idempPrefix)[:24])
		redeemed, err := s.upstream.CreateAndRedeemCode(ctx, idempPrefix+"-redeem", sub2api.CreateAndRedeemCodeInput{
			Code:   shortCode,
			Type:   "balance",
			Value:  amount,
			UserID: user.ID,
			Notes:  notes,
		})
		if err == nil {
			err = validateDirectChargeRedeemed(redeemed, user.ID)
		}
		if err != nil {
			out.status = models.ItemStatusFailed
			out.errMsg = err.Error()
			return out
		}
		after := before + amount
		if fresh, getErr := s.upstream.GetUser(ctx, user.ID); getErr == nil {
			after = fresh.Balance
		}
		out.afterBalance = after
		out.grantedAmount = amount
		out.status = models.ItemStatusSuccess
		out.refJSON = marshalJSON(map[string]any{"operation": "create_and_redeem", "code": redeemed.Code, "code_id": redeemed.ID, "notes": notes})
		return out

	case models.BalanceModeReclaimZero:
		if before <= 0 {
			out.status = models.ItemStatusSkipped
			out.refJSON = marshalJSON(map[string]any{"operation": "reclaim_zero", "reason": "non_positive_balance"})
			return out
		}
		cur := before
		for attempt := 0; attempt < 3; attempt++ {
			notes := buildBalanceActionNote(mode, before, cur, 0, customNote)
			idempKey := fmt.Sprintf("%s-sub-%d", idempPrefix, attempt)
			updated, err := s.upstream.UpdateUserBalance(ctx, idempKey, user.ID, "subtract", cur, notes)
			if err == nil {
				out.afterBalance = updated.Balance
				out.reclaimedAmount = cur
				out.status = models.ItemStatusSuccess
				out.refJSON = marshalJSON(map[string]any{"operation": "subtract", "subtracted": cur, "attempt": attempt, "notes": notes})
				return out
			}
			if !isUpstreamNegativeBalanceErr(err) {
				out.status = models.ItemStatusFailed
				out.errMsg = err.Error()
				return out
			}
			fresh, getErr := s.upstream.GetUser(ctx, user.ID)
			if getErr != nil {
				out.status = models.ItemStatusFailed
				out.errMsg = getErr.Error()
				return out
			}
			if fresh.Balance <= 0 {
				out.afterBalance = fresh.Balance
				out.reclaimedAmount = 0
				out.status = models.ItemStatusSuccess
				out.refJSON = marshalJSON(map[string]any{"operation": "reclaim_zero", "resolved_concurrent_deduct": true})
				return out
			}
			cur = fresh.Balance
		}
		out.status = models.ItemStatusFailed
		out.errMsg = "reclaim_zero exhausted retries due to concurrent balance deductions"
		return out

	default:
		out.status = models.ItemStatusFailed
		out.errMsg = "unsupported balance mode"
		return out
	}
}

func buildBalanceActionNote(mode string, before, reclaimed, granted float64, customNote string) string {
	var base string
	switch mode {
	case models.BalanceModeResetSet:
		if before < 0 {
			base = fmt.Sprintf("余额下发与回收：上期透支 %.2f USD（已重置抹平），下发余额 %.2f USD", -before, granted)
		} else {
			base = fmt.Sprintf("余额下发与回收：回收结余 %.2f USD，下发余额 %.2f USD", reclaimed, granted)
		}
	case models.BalanceModeAdd:
		base = fmt.Sprintf("余额下发：下发 %.2f USD，回收 0.00 USD", granted)
	case models.BalanceModeReclaimZero:
		base = fmt.Sprintf("余额回收清零：回收结余 %.2f USD，下发 0.00 USD", reclaimed)
	default:
		base = "余额操作"
	}
	if trimmed := strings.TrimSpace(customNote); trimmed != "" {
		return base + "（" + trimmed + "）"
	}
	return base
}

func isUpstreamNegativeBalanceErr(err error) bool {
	if err == nil {
		return false
	}
	return strings.Contains(strings.ToLower(err.Error()), "balance cannot be negative")
}

func (s *Service) resetUserPlatformQuotasAllWindows(ctx context.Context, userID int64, targetPlatforms []string) (string, []QuotaWindowResetResult, string) {
	existing, err := s.upstream.GetUserPlatformQuotas(ctx, userID)
	if err != nil {
		return models.QuotaResetStatusFailed, []QuotaWindowResetResult{}, err.Error()
	}

	configuredSet := make(map[string]struct{}, len(existing))
	configuredList := make([]string, 0, len(existing))
	for _, q := range existing {
		p := sub2api.NormalizeQuotaPlatform(q.Platform)
		if p == "" {
			continue
		}
		if _, ok := configuredSet[p]; !ok {
			configuredSet[p] = struct{}{}
			configuredList = append(configuredList, p)
		}
	}

	var platforms []string
	if len(targetPlatforms) == 0 {
		platforms = configuredList
	} else {
		for _, target := range targetPlatforms {
			p := sub2api.NormalizeQuotaPlatform(target)
			if _, ok := configuredSet[p]; ok {
				platforms = append(platforms, p)
			}
		}
	}

	if len(platforms) == 0 {
		return models.QuotaResetStatusSkipped, []QuotaWindowResetResult{}, ""
	}

	results := make([]QuotaWindowResetResult, 0, len(platforms)*len(sub2api.QuotaResetWindows))
	failedMsgs := make([]string, 0)
	for _, platform := range platforms {
		for _, window := range sub2api.QuotaResetWindows {
			_, resetErr := s.upstream.ResetUserPlatformQuotaWindow(ctx, userID, platform, window)
			item := QuotaWindowResetResult{
				Platform: platform,
				Window:   window,
				Status:   models.ItemStatusSuccess,
			}
			if resetErr != nil {
				item.Status = models.ItemStatusFailed
				item.Error = resetErr.Error()
				failedMsgs = append(failedMsgs, fmt.Sprintf("%s/%s: %s", platform, window, resetErr.Error()))
			}
			results = append(results, item)
		}
	}

	if len(failedMsgs) > 0 {
		return models.QuotaResetStatusFailed, results, strings.Join(failedMsgs, "; ")
	}
	return models.QuotaResetStatusSuccess, results, ""
}

func (s *Service) finalizeFailedBalanceRun(ctx context.Context, run *models.BalanceOperationRun, cause error) error {
	now := s.now()
	errMsg := cause.Error()
	if _, err := s.db().ExecContext(ctx, `
UPDATE balance_operation_runs
SET status = ?, error_message = ?, completed_at = ?
WHERE id = ?
`, models.BalanceRunStatusFailed, errMsg, formatTime(now), run.ID); err != nil {
		return err
	}
	if run.RuleID != nil {
		_, _ = s.db().ExecContext(ctx, `
UPDATE balance_schedule_rules
SET last_run_at = ?, last_run_status = ?, updated_at = ?
WHERE id = ?
`, formatTime(now), models.BalanceRunStatusFailed, formatTime(now), *run.RuleID)
	}
	s.recordAuditBestEffort(ctx, BalanceMgmtAuditInput{
		Category:     models.AuditCategoryBalanceRun,
		Action:       "execute_run",
		ActorType:    auditActorTypeForRun(run.TriggerType),
		ActorID:      run.OperatorUpstreamUserID,
		ActorLabel:   run.OperatorEmail,
		TargetType:   "balance_operation_run",
		TargetID:     strconv.FormatInt(run.ID, 10),
		TargetLabel:  run.RunKey,
		Summary:      fmt.Sprintf("余额执行批次 %s 失败", run.RunKey),
		Status:       models.AuditStatusFailed,
		ErrorMessage: errMsg,
	})
	return nil
}

func (s *Service) recalculateAndFinalizeBalanceRun(ctx context.Context, runID int64, auditAction, actorType string, actorID int64, actorLabel string) error {
	details, err := s.ListBalanceOperationRunDetails(ctx, runID)
	if err != nil {
		return err
	}
	run, err := s.GetBalanceOperationRun(ctx, runID)
	if err != nil {
		return err
	}

	var succeeded, failed, skipped int
	var totalReclaimed, totalGranted float64
	for _, d := range details {
		totalReclaimed += d.ReclaimedAmount
		totalGranted += d.GrantedAmount
		switch d.Status {
		case models.ItemStatusSuccess:
			succeeded++
		case models.ItemStatusFailed:
			failed++
		case models.ItemStatusSkipped:
			skipped++
		}
	}

	status := models.BalanceRunStatusCompleted
	auditStatus := models.AuditStatusSuccess
	if failed > 0 {
		status = models.BalanceRunStatusCompletedWithFailures
		auditStatus = models.AuditStatusPartialSuccess
		if succeeded == 0 && skipped == 0 {
			auditStatus = models.AuditStatusFailed
		}
	}

	now := s.now()
	if _, err := s.db().ExecContext(ctx, `
UPDATE balance_operation_runs
SET total_users = ?, matched_users = ?, succeeded_users = ?, failed_users = ?, skipped_users = ?,
    total_reclaimed_amount = ?, total_granted_amount = ?, status = ?, completed_at = ?
WHERE id = ?
`, run.TotalUsers, run.MatchedUsers, succeeded, failed, skipped, totalReclaimed, totalGranted, status, formatTime(now), run.ID); err != nil {
		return err
	}
	if run.RuleID != nil {
		_, _ = s.db().ExecContext(ctx, `
UPDATE balance_schedule_rules
SET last_run_at = ?, last_run_status = ?, updated_at = ?
WHERE id = ?
`, formatTime(now), status, formatTime(now), *run.RuleID)
	}

	if actorType == "" {
		actorType = auditActorTypeForRun(run.TriggerType)
	}
	s.recordAuditBestEffort(ctx, BalanceMgmtAuditInput{
		Category:    models.AuditCategoryBalanceRun,
		Action:      auditAction,
		ActorType:   actorType,
		ActorID:     actorID,
		ActorLabel:  actorLabel,
		TargetType:  "balance_operation_run",
		TargetID:    strconv.FormatInt(run.ID, 10),
		TargetLabel: run.RunKey,
		Summary:     fmt.Sprintf("余额批次(%s/%s)：匹配%d人，成功%d，失败%d，跳过%d，回收%.2f USD，下发%.2f USD", run.TriggerType, run.Mode, run.MatchedUsers, succeeded, failed, skipped, totalReclaimed, totalGranted),
		Status:      auditStatus,
		MetadataJSON: marshalJSON(map[string]any{
			"rule_id":         run.RuleID,
			"mode":            run.Mode,
			"amount":          run.Amount,
			"succeeded_users": succeeded,
			"failed_users":    failed,
			"skipped_users":   skipped,
		}),
	})
	return nil
}

func auditActorTypeForRun(triggerType string) string {
	if triggerType == models.BalanceRunTriggerScheduled {
		return models.AuditActorScheduler
	}
	return models.AuditActorAdmin
}

func normalizeAndValidateTargetConfig(cfg TargetUserConfig) (TargetUserConfig, error) {
	out := cfg
	out.TargetScope = strings.ToLower(strings.TrimSpace(out.TargetScope))
	if out.TargetScope == "" {
		out.TargetScope = models.TargetScopeAll
	}
	switch out.TargetScope {
	case models.TargetScopeAll:
		out.SelectedUserIDs = []int64{}
		out.ExcludedUserIDs = dedupInt64Slice(out.ExcludedUserIDs)
	case models.TargetScopeSelected:
		out.SelectedUserIDs = dedupInt64Slice(out.SelectedUserIDs)
		out.ExcludedUserIDs = []int64{}
		if len(out.SelectedUserIDs) == 0 {
			return out, withStableReason(ErrBadRequest, "selected_user_ids is required when target_scope is selected")
		}
	default:
		return out, withStableReason(ErrBadRequest, "invalid target_scope")
	}
	return out, nil
}

func countActiveNonDeletedUsers(users []sub2api.User) int {
	total := 0
	for _, u := range users {
		if u.DeletedAt == nil {
			total++
		}
	}
	return total
}

func (s *Service) filterTargetUsers(users []sub2api.User, cfg TargetUserConfig) []sub2api.User {
	selectedSet := make(map[int64]struct{}, len(cfg.SelectedUserIDs))
	for _, id := range cfg.SelectedUserIDs {
		selectedSet[id] = struct{}{}
	}
	excludedSet := make(map[int64]struct{}, len(cfg.ExcludedUserIDs))
	for _, id := range cfg.ExcludedUserIDs {
		excludedSet[id] = struct{}{}
	}

	out := make([]sub2api.User, 0, len(users))
	for _, u := range users {
		if u.DeletedAt != nil {
			continue
		}
		if _, excluded := excludedSet[u.ID]; excluded {
			continue
		}
		if cfg.TargetScope == models.TargetScopeSelected {
			if _, ok := selectedSet[u.ID]; !ok {
				continue
			}
		}
		if cfg.ExcludeAdmin && s.isAdminRole(u.Role) {
			continue
		}
		if cfg.ExcludeDisabled && !strings.EqualFold(strings.TrimSpace(u.Status), "active") {
			continue
		}
		out = append(out, u)
	}
	return out
}

func (s *Service) ListBalanceOperationRuns(ctx context.Context, filter BalanceOperationRunsFilter) (*BalanceOperationRunsPage, error) {
	if s.db() == nil {
		return nil, errors.New("database not configured")
	}
	page, pageSize := normalizePagination(filter.Page, filter.PageSize, 20, 100)
	clauses := make([]string, 0, 3)
	args := make([]any, 0, 5)
	if filter.RuleID > 0 {
		clauses = append(clauses, "rule_id = ?")
		args = append(args, filter.RuleID)
	}
	if v := strings.TrimSpace(filter.TriggerType); v != "" {
		clauses = append(clauses, "trigger_type = ?")
		args = append(args, v)
	}
	if v := strings.TrimSpace(filter.Status); v != "" {
		clauses = append(clauses, "status = ?")
		args = append(args, v)
	}
	whereSQL := ""
	if len(clauses) > 0 {
		whereSQL = "WHERE " + strings.Join(clauses, " AND ")
	}
	var total int64
	if err := s.db().QueryRowContext(ctx, `SELECT COUNT(1) FROM balance_operation_runs `+whereSQL, args...).Scan(&total); err != nil {
		return nil, err
	}
	offset := (page - 1) * pageSize
	queryArgs := append(append([]any(nil), args...), pageSize, offset)
	rows, err := s.db().QueryContext(ctx, `
SELECT id, run_key, rule_id, rule_name_snapshot, trigger_type, mode, amount, note,
       reset_platform_quotas, reset_platforms_json, target_config_json,
       operator_upstream_user_id, operator_email, status,
       total_users, matched_users, succeeded_users, failed_users, skipped_users,
       total_reclaimed_amount, total_granted_amount, error_message,
       scheduled_at, started_at, completed_at, created_at
FROM balance_operation_runs
`+whereSQL+`
ORDER BY id DESC
LIMIT ? OFFSET ?
`, queryArgs...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	items := make([]models.BalanceOperationRun, 0)
	for rows.Next() {
		item, err := scanBalanceOperationRun(rows)
		if err != nil {
			return nil, err
		}
		items = append(items, item)
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	return &BalanceOperationRunsPage{
		Items:    items,
		Total:    total,
		Page:     page,
		PageSize: pageSize,
		Pages:    calcTotalPages(total, pageSize),
	}, nil
}

func (s *Service) GetBalanceOperationRun(ctx context.Context, runID int64) (*models.BalanceOperationRun, error) {
	if s.db() == nil {
		return nil, errors.New("database not configured")
	}
	if runID <= 0 {
		return nil, ErrBadRequest
	}
	row := s.db().QueryRowContext(ctx, `
SELECT id, run_key, rule_id, rule_name_snapshot, trigger_type, mode, amount, note,
       reset_platform_quotas, reset_platforms_json, target_config_json,
       operator_upstream_user_id, operator_email, status,
       total_users, matched_users, succeeded_users, failed_users, skipped_users,
       total_reclaimed_amount, total_granted_amount, error_message,
       scheduled_at, started_at, completed_at, created_at
FROM balance_operation_runs
WHERE id = ?
`, runID)
	item, err := scanBalanceOperationRun(row)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, ErrNotFound
	}
	if err != nil {
		return nil, err
	}
	return &item, nil
}

func (s *Service) ListBalanceOperationRunDetails(ctx context.Context, runID int64) ([]models.BalanceOperationRunDetail, error) {
	if s.db() == nil {
		return nil, errors.New("database not configured")
	}
	if _, err := s.GetBalanceOperationRun(ctx, runID); err != nil {
		return nil, err
	}
	rows, err := s.db().QueryContext(ctx, `
SELECT id, run_id, detail_key, upstream_user_id, email, username, user_role, user_status,
       before_balance, after_balance, reclaimed_amount, granted_amount,
       balance_status, balance_error, quota_reset_status, quota_reset_detail_json, quota_reset_error,
       status, upstream_reference_json, created_at, updated_at
FROM balance_operation_run_details
WHERE run_id = ?
ORDER BY id ASC
`, runID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	items := make([]models.BalanceOperationRunDetail, 0)
	for rows.Next() {
		var d models.BalanceOperationRunDetail
		var createdAtRaw, updatedAtRaw string
		if err := rows.Scan(
			&d.ID,
			&d.RunID,
			&d.DetailKey,
			&d.UpstreamUserID,
			&d.Email,
			&d.Username,
			&d.UserRole,
			&d.UserStatus,
			&d.BeforeBalance,
			&d.AfterBalance,
			&d.ReclaimedAmount,
			&d.GrantedAmount,
			&d.BalanceStatus,
			&d.BalanceError,
			&d.QuotaResetStatus,
			&d.QuotaResetDetailJSON,
			&d.QuotaResetError,
			&d.Status,
			&d.UpstreamReferenceJSON,
			&createdAtRaw,
			&updatedAtRaw,
		); err != nil {
			return nil, err
		}
		if d.CreatedAt, err = parseNonNullTime(createdAtRaw); err != nil {
			return nil, err
		}
		if d.UpdatedAt, err = parseNonNullTime(updatedAtRaw); err != nil {
			return nil, err
		}
		items = append(items, d)
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	return items, nil
}

func (s *Service) insertBalanceOperationRunDetail(ctx context.Context, d models.BalanceOperationRunDetail) error {
	_, err := s.db().ExecContext(ctx, `
INSERT INTO balance_operation_run_details (
  run_id, detail_key, upstream_user_id, email, username, user_role, user_status,
  before_balance, after_balance, reclaimed_amount, granted_amount,
  balance_status, balance_error, quota_reset_status, quota_reset_detail_json, quota_reset_error,
  status, upstream_reference_json, created_at, updated_at
) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)
`,
		d.RunID, d.DetailKey, d.UpstreamUserID, d.Email, d.Username, d.UserRole, d.UserStatus,
		d.BeforeBalance, d.AfterBalance, d.ReclaimedAmount, d.GrantedAmount,
		d.BalanceStatus, d.BalanceError, d.QuotaResetStatus, d.QuotaResetDetailJSON, d.QuotaResetError,
		d.Status, d.UpstreamReferenceJSON, formatTime(d.CreatedAt), formatTime(d.UpdatedAt),
	)
	return err
}

func (s *Service) updateBalanceOperationRunDetail(ctx context.Context, d models.BalanceOperationRunDetail) error {
	_, err := s.db().ExecContext(ctx, `
UPDATE balance_operation_run_details
SET before_balance = ?, after_balance = ?, reclaimed_amount = ?, granted_amount = ?,
    balance_status = ?, balance_error = ?, quota_reset_status = ?, quota_reset_detail_json = ?, quota_reset_error = ?,
    status = ?, upstream_reference_json = ?, updated_at = ?
WHERE id = ?
`,
		d.BeforeBalance, d.AfterBalance, d.ReclaimedAmount, d.GrantedAmount,
		d.BalanceStatus, d.BalanceError, d.QuotaResetStatus, d.QuotaResetDetailJSON, d.QuotaResetError,
		d.Status, d.UpstreamReferenceJSON, formatTime(d.UpdatedAt), d.ID,
	)
	return err
}

func scanBalanceOperationRun(scanner interface{ Scan(...any) error }) (models.BalanceOperationRun, error) {
	var item models.BalanceOperationRun
	var ruleID sql.NullInt64
	var resetQuotasInt int
	var resetPlatformsJSON string
	var scheduledAtRaw, completedAtRaw sql.NullString
	var startedAtRaw, createdAtRaw string

	err := scanner.Scan(
		&item.ID,
		&item.RunKey,
		&ruleID,
		&item.RuleNameSnapshot,
		&item.TriggerType,
		&item.Mode,
		&item.Amount,
		&item.Note,
		&resetQuotasInt,
		&resetPlatformsJSON,
		&item.TargetConfigJSON,
		&item.OperatorUpstreamUserID,
		&item.OperatorEmail,
		&item.Status,
		&item.TotalUsers,
		&item.MatchedUsers,
		&item.SucceededUsers,
		&item.FailedUsers,
		&item.SkippedUsers,
		&item.TotalReclaimedAmount,
		&item.TotalGrantedAmount,
		&item.ErrorMessage,
		&scheduledAtRaw,
		&startedAtRaw,
		&completedAtRaw,
		&createdAtRaw,
	)
	if err != nil {
		return item, err
	}
	item.RuleID = parseNullableInt64(ruleID)
	item.ResetPlatformQuotas = resetQuotasInt != 0
	if item.ResetPlatforms, err = decodeStringSliceJSON(resetPlatformsJSON); err != nil {
		return item, err
	}
	if item.ScheduledAt, err = scanMaybeTime(scheduledAtRaw); err != nil {
		return item, err
	}
	if item.StartedAt, err = parseNonNullTime(startedAtRaw); err != nil {
		return item, err
	}
	if item.CompletedAt, err = scanMaybeTime(completedAtRaw); err != nil {
		return item, err
	}
	if item.CreatedAt, err = parseNonNullTime(createdAtRaw); err != nil {
		return item, err
	}
	return item, nil
}

func (s *Service) RecoverStaleBalanceOperations(ctx context.Context) error {
	if s == nil || s.db() == nil {
		return errors.New("database not configured")
	}
	now := formatTime(s.now())
	tx, err := s.db().BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback() }()

	if _, err := tx.ExecContext(ctx, `
UPDATE balance_operation_runs
SET status = ?, error_message = CASE WHEN error_message = '' THEN 'interrupted by server restart' ELSE error_message END, completed_at = ?
WHERE status = ?
`, models.BalanceRunStatusFailed, now, models.BalanceRunStatusRunning); err != nil {
		return err
	}

	if _, err := tx.ExecContext(ctx, `
UPDATE platform_quota_batches
SET status = ?, error_message = CASE WHEN error_message = '' THEN 'interrupted by server restart' ELSE error_message END, completed_at = ?
WHERE status = ?
`, models.BalanceRunStatusFailed, now, models.BalanceRunStatusRunning); err != nil {
		return err
	}

	if _, err := tx.ExecContext(ctx, `
UPDATE oa_balance_recharges
SET status = ?, error_message = 'interrupted by server restart before quota reset completed', updated_at = ?
WHERE status = ? AND balance_status = ?
`, models.OARechargeStatusPartialSuccess, now, models.OARechargeStatusPending, models.OARechargeStatusSucceeded); err != nil {
		return err
	}

	if _, err := tx.ExecContext(ctx, `
UPDATE oa_balance_recharges
SET status = ?, balance_status = ?, error_message = 'interrupted by server restart', updated_at = ?
WHERE status = ? AND balance_status != ?
`, models.OARechargeStatusFailed, models.OARechargeStatusFailed, now, models.OARechargeStatusPending, models.OARechargeStatusSucceeded); err != nil {
		return err
	}

	return tx.Commit()
}
