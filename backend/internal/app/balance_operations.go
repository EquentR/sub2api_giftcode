package app

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"log"
	"math"
	"net/http"
	"strconv"
	"strings"
	"time"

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
	ClientRequestID     string   `json:"client_request_id,omitempty"`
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

type UpstreamBalanceUsersFilter struct {
	Page     int
	PageSize int
	Search   string
	IDs      []int64
}

type UpstreamBalanceUsersPage struct {
	Items            []UpstreamBalanceUserItem `json:"items"`
	Total            int64                     `json:"total"`
	Page             int                       `json:"page"`
	PageSize         int                       `json:"page_size"`
	Pages            int                       `json:"pages"`
	AllowedPlatforms []string                  `json:"allowed_platforms"`
}

func toUpstreamBalanceUserItem(u sub2api.User) UpstreamBalanceUserItem {
	return UpstreamBalanceUserItem{
		ID:       u.ID,
		Email:    strings.TrimSpace(u.Email),
		Username: strings.TrimSpace(u.Username),
		Role:     strings.TrimSpace(u.Role),
		Status:   strings.TrimSpace(u.Status),
		Balance:  u.Balance,
	}
}

func isUpstreamNotFoundError(err error) bool {
	var apiErr *sub2api.APIError
	return errors.As(err, &apiErr) && apiErr.Status == http.StatusNotFound
}

func (s *Service) ListUpstreamUsersForBalanceMgmt(ctx context.Context, operator *SessionUser, filter UpstreamBalanceUsersFilter) (*UpstreamBalanceUsersPage, error) {
	if err := s.requireUpstreamClient(); err != nil {
		return nil, err
	}
	if operator == nil || !operator.IsAdmin {
		return nil, ErrForbidden
	}

	if len(filter.IDs) > 0 {
		if len(filter.IDs) > 50 {
			return nil, withStableReason(ErrBadRequest, "too many user ids requested")
		}
		out := make([]UpstreamBalanceUserItem, 0, len(filter.IDs))
		seen := make(map[int64]struct{}, len(filter.IDs))
		for _, id := range filter.IDs {
			if id <= 0 {
				continue
			}
			if _, dup := seen[id]; dup {
				continue
			}
			seen[id] = struct{}{}
			u, err := s.upstream.GetUser(ctx, id)
			if err != nil {
				if isUpstreamNotFoundError(err) {
					continue
				}
				return nil, ErrUpstreamFailed
			}
			if u == nil || u.ID <= 0 || u.DeletedAt != nil {
				continue
			}
			out = append(out, toUpstreamBalanceUserItem(*u))
		}
		pageSize := len(out)
		if pageSize == 0 {
			pageSize = 10
		}
		pages := 0
		if len(out) > 0 {
			pages = 1
		}
		return &UpstreamBalanceUsersPage{
			Items:            out,
			Total:            int64(len(out)),
			Page:             1,
			PageSize:         pageSize,
			Pages:            pages,
			AllowedPlatforms: append([]string(nil), sub2api.AllowedQuotaPlatforms...),
		}, nil
	}

	page, pageSize := normalizePagination(filter.Page, filter.PageSize, 10, 100)
	search := strings.TrimSpace(filter.Search)
	upPage, err := s.upstream.ListUsersPage(ctx, page, pageSize, search)
	if err != nil {
		return nil, ErrUpstreamFailed
	}

	out := make([]UpstreamBalanceUserItem, 0, len(upPage.Items))
	for _, u := range upPage.Items {
		if u.DeletedAt != nil {
			continue
		}
		out = append(out, toUpstreamBalanceUserItem(u))
	}
	total := upPage.Total

	if len(out) == 0 && page == 1 && search != "" {
		if parsedID, parseErr := strconv.ParseInt(search, 10, 64); parseErr == nil && parsedID > 0 {
			u, getErr := s.upstream.GetUser(ctx, parsedID)
			if getErr != nil && !isUpstreamNotFoundError(getErr) {
				return nil, ErrUpstreamFailed
			}
			if getErr == nil && u != nil && u.ID > 0 && u.DeletedAt == nil {
				out = append(out, toUpstreamBalanceUserItem(*u))
				total = 1
			}
		}
	}

	return &UpstreamBalanceUsersPage{
		Items:            out,
		Total:            total,
		Page:             page,
		PageSize:         pageSize,
		Pages:            calcTotalPages(total, pageSize),
		AllowedPlatforms: append([]string(nil), sub2api.AllowedQuotaPlatforms...),
	}, nil
}

const balanceOperationRunSelectCols = `id, run_key, client_request_id, retry_client_request_id, request_digest, client_ip, rule_id, rule_name_snapshot, trigger_type, pending_action, mode, amount, note,
       reset_platform_quotas, reset_platforms_json, target_config_json,
       operator_upstream_user_id, operator_email, status,
       total_users, matched_users, succeeded_users, failed_users, skipped_users,
       total_reclaimed_amount, total_granted_amount, error_message,
       scheduled_at, started_at, completed_at, created_at`

func normalizeClientRequestID(raw string) (string, error) {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" {
		return "", nil
	}
	if err := validateMaxRunes("client_request_id", trimmed, 128); err != nil {
		return "", err
	}
	return trimmed, nil
}

func (s *Service) WakeBalanceRunWorker() {
	if s == nil || s.balanceRunWake == nil {
		return
	}
	select {
	case s.balanceRunWake <- struct{}{}:
	default:
	}
}

func (s *Service) RunBalanceOperationLoop(ctx context.Context) {
	if s == nil || s.db() == nil {
		return
	}
	ticker := time.NewTicker(5 * time.Second)
	defer ticker.Stop()
	for {
		if err := s.ProcessPendingBalanceOperations(ctx); err != nil && !errors.Is(err, context.Canceled) {
			log.Printf("process pending balance operations failed: %v", err)
		}
		select {
		case <-ctx.Done():
			return
		case <-s.balanceRunWake:
		case <-ticker.C:
		}
	}
}

func (s *Service) ProcessPendingBalanceOperations(ctx context.Context) error {
	if s == nil || s.db() == nil {
		return errors.New("database not configured")
	}
	for {
		if ctx.Err() != nil {
			return ctx.Err()
		}
		var nextID int64
		err := s.db().QueryRowContext(ctx, `
SELECT id FROM balance_operation_runs
WHERE status = ?
ORDER BY created_at ASC, id ASC
LIMIT 1
`, models.BalanceRunStatusPending).Scan(&nextID)
		if errors.Is(err, sql.ErrNoRows) {
			return nil
		}
		if err != nil {
			return err
		}
		if err := s.processSpecificBalanceOperationRun(ctx, nextID); err != nil {
			return err
		}
	}
}

func (s *Service) getBalanceOperationRunByClientRequestIDTx(ctx context.Context, tx *sql.Tx, clientRequestID string) (*models.BalanceOperationRun, error) {
	if clientRequestID == "" {
		return nil, ErrNotFound
	}
	row := tx.QueryRowContext(ctx, `
SELECT `+balanceOperationRunSelectCols+`
FROM balance_operation_runs
WHERE client_request_id = ? OR retry_client_request_id = ?
`, clientRequestID, clientRequestID)
	item, err := scanBalanceOperationRun(row)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, ErrNotFound
	}
	if err != nil {
		return nil, err
	}
	return &item, nil
}

func (s *Service) enqueueBalanceOperationRun(ctx context.Context, clientRequestID, requestDigest string, runInline bool, fn func(tx *sql.Tx, initialStatus string) (int64, error)) (*models.BalanceOperationRun, bool, error) {
	runID, replayed, err := func() (int64, *models.BalanceOperationRun, error) {
		s.balanceEnqueueMu.Lock()
		defer s.balanceEnqueueMu.Unlock()

		tx, err := s.db().BeginTx(ctx, nil)
		if err != nil {
			return 0, nil, err
		}
		defer func() { _ = tx.Rollback() }()

		if clientRequestID != "" {
			existing, lookupErr := s.getBalanceOperationRunByClientRequestIDTx(ctx, tx, clientRequestID)
			if lookupErr == nil {
				if existing.RetryClientRequestID == clientRequestID || existing.RequestDigest != requestDigest {
					return 0, nil, withStableReason(ErrConflict, "client_request_id_conflict")
				}
				return existing.ID, existing, nil
			}
			if !errors.Is(lookupErr, ErrNotFound) {
				return 0, nil, lookupErr
			}
		}

		var activeCount int
		if err := tx.QueryRowContext(ctx, `
SELECT COUNT(1) FROM balance_operation_runs
WHERE status IN (?, ?)
`, models.BalanceRunStatusPending, models.BalanceRunStatusRunning).Scan(&activeCount); err != nil {
			return 0, nil, err
		}
		if activeCount > 0 {
			return 0, nil, withStableReason(ErrConflict, "balance_operation_in_progress")
		}

		initialStatus := models.BalanceRunStatusPending
		if runInline {
			initialStatus = models.BalanceRunStatusRunning
		}
		id, err := fn(tx, initialStatus)
		if err != nil {
			return 0, nil, err
		}
		if err := tx.Commit(); err != nil {
			return 0, nil, err
		}
		return id, nil, nil
	}()
	if err != nil {
		return nil, false, err
	}
	if replayed != nil {
		return replayed, true, nil
	}
	if !runInline {
		s.WakeBalanceRunWorker()
	}
	run, err := s.GetBalanceOperationRun(context.WithoutCancel(ctx), runID)
	return run, false, err
}

func (s *Service) StartAdhocBalanceOperation(ctx context.Context, operator *SessionUser, input BalanceOperationAdhocInput) (*models.BalanceOperationRun, error) {
	return s.submitOrRunAdhocBalanceOperation(ctx, operator, input, false)
}

func (s *Service) RunAdhocBalanceOperation(ctx context.Context, operator *SessionUser, input BalanceOperationAdhocInput) (*models.BalanceOperationRun, error) {
	return s.submitOrRunAdhocBalanceOperation(ctx, operator, input, true)
}

func (s *Service) submitOrRunAdhocBalanceOperation(ctx context.Context, operator *SessionUser, input BalanceOperationAdhocInput, forceInline bool) (*models.BalanceOperationRun, error) {
	if err := s.requireUpstreamClient(); err != nil {
		return nil, err
	}
	if s.db() == nil {
		return nil, errors.New("database not configured")
	}
	if operator == nil || !operator.IsAdmin {
		return nil, ErrForbidden
	}

	clientReqID, err := normalizeClientRequestID(input.ClientRequestID)
	if err != nil {
		return nil, err
	}
	mode := strings.ToLower(strings.TrimSpace(input.Mode))
	amount := input.Amount
	cleanNote := strings.TrimSpace(input.Note)
	if err := validateMaxRunes("note", cleanNote, 500); err != nil {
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
	clientIP := auditClientIPFromContext(ctx)
	digest := hashToken(marshalJSON(map[string]any{
		"trigger":               models.BalanceRunTriggerManualAdhoc,
		"mode":                  mode,
		"amount":                amount,
		"note":                  cleanNote,
		"reset_platform_quotas": input.ResetPlatformQuotas,
		"reset_platforms":       platforms,
		"target":                targetCfg,
	}))

	run, replayed, err := s.enqueueBalanceOperationRun(ctx, clientReqID, digest, forceInline, func(tx *sql.Tx, initialStatus string) (int64, error) {
		res, err := tx.ExecContext(ctx, `
INSERT INTO balance_operation_runs (
  run_key, client_request_id, retry_client_request_id, request_digest, client_ip, rule_id, rule_name_snapshot, trigger_type, pending_action,
  mode, amount, note, reset_platform_quotas, reset_platforms_json, target_config_json,
  operator_upstream_user_id, operator_email, status, started_at, created_at
) VALUES (?, ?, '', ?, ?, NULL, '', ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)
`,
			runKey,
			clientReqID,
			digest,
			clientIP,
			models.BalanceRunTriggerManualAdhoc,
			models.BalanceRunPendingActionExecute,
			mode,
			amount,
			cleanNote,
			boolToInt(input.ResetPlatformQuotas),
			marshalJSON(platforms),
			marshalJSON(targetCfg),
			operator.User.ID,
			actorEmailOrUsername(operator),
			initialStatus,
			formatTime(now),
			formatTime(now),
		)
		if err != nil {
			return 0, err
		}
		return res.LastInsertId()
	})
	if err != nil || replayed || !forceInline {
		return run, err
	}
	if err := s.executeInlineBalanceOperationRun(ctx, run.ID, false); err != nil {
		return nil, err
	}
	return s.GetBalanceOperationRun(context.WithoutCancel(ctx), run.ID)
}

func (s *Service) StartBalanceScheduleRuleNow(ctx context.Context, operator *SessionUser, ruleID int64, clientRequestID string) (*models.BalanceOperationRun, error) {
	return s.submitOrRunBalanceScheduleRuleNow(ctx, operator, ruleID, clientRequestID, false)
}

func (s *Service) TriggerBalanceScheduleRuleNow(ctx context.Context, operator *SessionUser, ruleID int64) (*models.BalanceOperationRun, error) {
	return s.submitOrRunBalanceScheduleRuleNow(ctx, operator, ruleID, "", true)
}

func (s *Service) submitOrRunBalanceScheduleRuleNow(ctx context.Context, operator *SessionUser, ruleID int64, clientRequestID string, forceInline bool) (*models.BalanceOperationRun, error) {
	if err := s.requireUpstreamClient(); err != nil {
		return nil, err
	}
	if s.db() == nil {
		return nil, errors.New("database not configured")
	}
	if operator == nil || !operator.IsAdmin {
		return nil, ErrForbidden
	}
	clientReqID, err := normalizeClientRequestID(clientRequestID)
	if err != nil {
		return nil, err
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
	clientIP := auditClientIPFromContext(ctx)
	digest := hashToken(marshalJSON(map[string]any{
		"trigger":               models.BalanceRunTriggerManualRule,
		"rule_id":               rule.ID,
		"mode":                  rule.Mode,
		"amount":                rule.Amount,
		"note":                  rule.Note,
		"reset_platform_quotas": rule.ResetPlatformQuotas,
		"reset_platforms":       rule.ResetPlatforms,
		"target":                targetCfg,
	}))

	run, replayed, err := s.enqueueBalanceOperationRun(ctx, clientReqID, digest, forceInline, func(tx *sql.Tx, initialStatus string) (int64, error) {
		res, err := tx.ExecContext(ctx, `
INSERT INTO balance_operation_runs (
  run_key, client_request_id, retry_client_request_id, request_digest, client_ip, rule_id, rule_name_snapshot, trigger_type, pending_action,
  mode, amount, note, reset_platform_quotas, reset_platforms_json, target_config_json,
  operator_upstream_user_id, operator_email, status, started_at, created_at
) VALUES (?, ?, '', ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)
`,
			runKey,
			clientReqID,
			digest,
			clientIP,
			rule.ID,
			rule.Name,
			models.BalanceRunTriggerManualRule,
			models.BalanceRunPendingActionExecute,
			rule.Mode,
			rule.Amount,
			rule.Note,
			boolToInt(rule.ResetPlatformQuotas),
			marshalJSON(rule.ResetPlatforms),
			marshalJSON(targetCfg),
			operator.User.ID,
			actorEmailOrUsername(operator),
			initialStatus,
			formatTime(now),
			formatTime(now),
		)
		if err != nil {
			return 0, err
		}
		return res.LastInsertId()
	})
	if err != nil || replayed || !forceInline {
		return run, err
	}
	if err := s.executeInlineBalanceOperationRun(ctx, run.ID, false); err != nil {
		return nil, err
	}
	return s.GetBalanceOperationRun(context.WithoutCancel(ctx), run.ID)
}

func (s *Service) processSpecificBalanceOperationRun(ctx context.Context, runID int64) error {
	s.balanceExecMu.Lock()
	defer s.balanceExecMu.Unlock()

	persistCtx := context.WithoutCancel(ctx)
	claimRes, err := s.db().ExecContext(persistCtx, `
UPDATE balance_operation_runs
SET status = ?, started_at = ?
WHERE id = ? AND status = ?
`, models.BalanceRunStatusRunning, formatTime(s.now()), runID, models.BalanceRunStatusPending)
	if err != nil {
		return err
	}
	claimed, _ := claimRes.RowsAffected()
	if claimed == 0 {
		return nil
	}

	run, err := s.GetBalanceOperationRun(persistCtx, runID)
	if err != nil {
		_ = s.ensureBalanceRunNotStuckRunning(persistCtx, runID, "execute_run", err)
		return err
	}
	return s.runClaimedBalanceRunWithGuard(ctx, run, run.PendingAction == models.BalanceRunPendingActionRetryFailed)
}

func (s *Service) executeInlineBalanceOperationRun(ctx context.Context, runID int64, isRetry bool) error {
	s.balanceExecMu.Lock()
	defer s.balanceExecMu.Unlock()

	persistCtx := context.WithoutCancel(ctx)
	run, err := s.GetBalanceOperationRun(persistCtx, runID)
	if err != nil {
		auditAction := "execute_run"
		if isRetry {
			auditAction = "retry_failed"
		}
		_ = s.ensureBalanceRunNotStuckRunning(persistCtx, runID, auditAction, err)
		return err
	}
	return s.runClaimedBalanceRunWithGuard(ctx, run, isRetry)
}

func (s *Service) runClaimedBalanceRunWithGuard(ctx context.Context, run *models.BalanceOperationRun, isRetry bool) (retErr error) {
	auditAction := "execute_run"
	if isRetry {
		auditAction = "retry_failed"
	}
	persistCtx := WithAuditClientIP(context.WithoutCancel(ctx), run.ClientIP)
	defer func() {
		if r := recover(); r != nil {
			panicErr := fmt.Errorf("panic while running balance operation: %v", r)
			_ = s.ensureBalanceRunNotStuckRunning(persistCtx, run.ID, auditAction, panicErr)
			panic(r)
		}
		if retErr != nil {
			_ = s.ensureBalanceRunNotStuckRunning(persistCtx, run.ID, auditAction, retErr)
		}
	}()

	runCtx := WithAuditClientIP(ctx, run.ClientIP)
	if isRetry {
		retErr = s.executeRetryBalanceOperationRun(runCtx, run)
		return retErr
	}
	retErr = s.executeClaimedBalanceRun(runCtx, run.ID)
	return retErr
}

func (s *Service) ensureBalanceRunNotStuckRunning(ctx context.Context, runID int64, auditAction string, cause error) error {
	run, err := s.GetBalanceOperationRun(ctx, runID)
	if err != nil {
		return err
	}
	if run.Status != models.BalanceRunStatusRunning {
		return nil
	}
	if cause == nil {
		cause = errors.New("balance operation failed unexpectedly")
	}
	return s.finalizeFailedBalanceRunWithAction(ctx, run, auditAction, cause)
}

func (s *Service) syncBalanceRunProgress(ctx context.Context, runID int64) error {
	var succeeded, failed, skipped int
	var totalReclaimed, totalGranted float64
	if err := s.db().QueryRowContext(ctx, `
SELECT COALESCE(SUM(CASE WHEN status = 'success' THEN 1 ELSE 0 END), 0),
       COALESCE(SUM(CASE WHEN status = 'failed' THEN 1 ELSE 0 END), 0),
       COALESCE(SUM(CASE WHEN status = 'skipped' THEN 1 ELSE 0 END), 0),
       COALESCE(SUM(reclaimed_amount), 0),
       COALESCE(SUM(granted_amount), 0)
FROM balance_operation_run_details
WHERE run_id = ?
`, runID).Scan(&succeeded, &failed, &skipped, &totalReclaimed, &totalGranted); err != nil {
		return err
	}
	_, err := s.db().ExecContext(ctx, `
UPDATE balance_operation_runs
SET succeeded_users = ?, failed_users = ?, skipped_users = ?,
    total_reclaimed_amount = ?, total_granted_amount = ?
WHERE id = ?
`, succeeded, failed, skipped, totalReclaimed, totalGranted, runID)
	return err
}

func (s *Service) executeClaimedBalanceRun(ctx context.Context, runID int64) error {
	persistCtx := context.WithoutCancel(ctx)
	run, err := s.GetBalanceOperationRun(persistCtx, runID)
	if err != nil {
		return err
	}
	persistCtx = WithAuditClientIP(persistCtx, run.ClientIP)

	if err := s.requireUpstreamClient(); err != nil {
		return s.finalizeFailedBalanceRun(persistCtx, run, err)
	}

	users, err := s.upstream.ListUsersAll(ctx)
	if err != nil {
		return s.finalizeFailedBalanceRun(persistCtx, run, err)
	}

	targetCfg := safeUnmarshalRaw(run.TargetConfigJSON, TargetUserConfig{
		TargetScope:     models.TargetScopeAll,
		ExcludeAdmin:    true,
		ExcludeDisabled: true,
	})
	matched := s.filterTargetUsers(users, targetCfg)
	run.TotalUsers = countActiveNonDeletedUsers(users)
	run.MatchedUsers = len(matched)
	if _, err := s.db().ExecContext(persistCtx, `
UPDATE balance_operation_runs
SET total_users = ?, matched_users = ?
WHERE id = ?
`, run.TotalUsers, run.MatchedUsers, run.ID); err != nil {
		return s.finalizeFailedBalanceRun(persistCtx, run, err)
	}

	for _, user := range matched {
		if ctx.Err() != nil {
			return s.finalizeFailedBalanceRun(persistCtx, run, ctx.Err())
		}
		detail := s.processBalanceRunUser(ctx, run, user)
		if err := s.insertBalanceOperationRunDetail(persistCtx, detail); err != nil {
			return s.finalizeFailedBalanceRun(persistCtx, run, err)
		}
		if err := s.syncBalanceRunProgress(persistCtx, run.ID); err != nil {
			return s.finalizeFailedBalanceRun(persistCtx, run, err)
		}
	}

	return s.recalculateAndFinalizeBalanceRun(persistCtx, run.ID, "execute_run", auditActorTypeForRun(run.TriggerType), run.OperatorUpstreamUserID, run.OperatorEmail)
}

func (s *Service) StartRetryFailedBalanceOperationRun(ctx context.Context, operator *SessionUser, runID int64, clientRequestID string) (*models.BalanceOperationRun, error) {
	return s.submitOrRunRetryFailedBalanceOperationRun(ctx, operator, runID, clientRequestID, false)
}

func (s *Service) RetryFailedBalanceOperationRun(ctx context.Context, operator *SessionUser, runID int64) (*models.BalanceOperationRun, error) {
	return s.submitOrRunRetryFailedBalanceOperationRun(ctx, operator, runID, "", true)
}

func (s *Service) submitOrRunRetryFailedBalanceOperationRun(ctx context.Context, operator *SessionUser, runID int64, clientRequestID string, forceInline bool) (*models.BalanceOperationRun, error) {
	if err := s.requireUpstreamClient(); err != nil {
		return nil, err
	}
	if s.db() == nil {
		return nil, errors.New("database not configured")
	}
	if operator == nil || !operator.IsAdmin {
		return nil, ErrForbidden
	}
	if runID <= 0 {
		return nil, ErrBadRequest
	}
	clientReqID, err := normalizeClientRequestID(clientRequestID)
	if err != nil {
		return nil, err
	}
	clientIP := auditClientIPFromContext(ctx)

	run, replayed, err := func() (*models.BalanceOperationRun, bool, error) {
		s.balanceEnqueueMu.Lock()
		defer s.balanceEnqueueMu.Unlock()

		tx, err := s.db().BeginTx(ctx, nil)
		if err != nil {
			return nil, false, err
		}
		defer func() { _ = tx.Rollback() }()

		if clientReqID != "" {
			existing, lookupErr := s.getBalanceOperationRunByClientRequestIDTx(ctx, tx, clientReqID)
			if lookupErr == nil {
				if existing.ID != runID || existing.ClientRequestID == clientReqID {
					return nil, false, withStableReason(ErrConflict, "client_request_id_conflict")
				}
				return existing, true, nil
			}
			if !errors.Is(lookupErr, ErrNotFound) {
				return nil, false, lookupErr
			}
		}

		var activeCount int
		if err := tx.QueryRowContext(ctx, `
SELECT COUNT(1) FROM balance_operation_runs
WHERE status IN (?, ?)
`, models.BalanceRunStatusPending, models.BalanceRunStatusRunning).Scan(&activeCount); err != nil {
			return nil, false, err
		}
		if activeCount > 0 {
			return nil, false, withStableReason(ErrConflict, "balance_operation_in_progress")
		}

		row := tx.QueryRowContext(ctx, `SELECT `+balanceOperationRunSelectCols+` FROM balance_operation_runs WHERE id = ?`, runID)
		targetRun, err := scanBalanceOperationRun(row)
		if errors.Is(err, sql.ErrNoRows) {
			return nil, false, ErrNotFound
		}
		if err != nil {
			return nil, false, err
		}
		if targetRun.Status != models.BalanceRunStatusCompletedWithFailures && targetRun.Status != models.BalanceRunStatusFailed {
			return nil, false, withStableReason(ErrBadRequest, "no failed items to retry")
		}
		var failedCount int
		if err := tx.QueryRowContext(ctx, `SELECT COUNT(1) FROM balance_operation_run_details WHERE run_id = ? AND status = ?`, runID, models.ItemStatusFailed).Scan(&failedCount); err != nil {
			return nil, false, err
		}
		if failedCount == 0 {
			return nil, false, withStableReason(ErrBadRequest, "no failed items to retry")
		}

		nextStatus := models.BalanceRunStatusPending
		if forceInline {
			nextStatus = models.BalanceRunStatusRunning
		}
		if _, err := tx.ExecContext(ctx, `
UPDATE balance_operation_runs
SET status = ?, pending_action = ?, error_message = '', completed_at = NULL,
    started_at = ?,
    operator_upstream_user_id = ?, operator_email = ?, client_ip = ?,
    retry_client_request_id = CASE WHEN ? <> '' THEN ? ELSE retry_client_request_id END
WHERE id = ? AND status IN (?, ?)
`, nextStatus, models.BalanceRunPendingActionRetryFailed, formatTime(s.now()), operator.User.ID, actorEmailOrUsername(operator), clientIP, clientReqID, clientReqID, runID, models.BalanceRunStatusCompletedWithFailures, models.BalanceRunStatusFailed); err != nil {
			return nil, false, err
		}
		if err := tx.Commit(); err != nil {
			return nil, false, err
		}
		return &targetRun, false, nil
	}()
	if err != nil {
		return nil, err
	}
	if replayed {
		return run, nil
	}
	if !forceInline {
		s.WakeBalanceRunWorker()
		return s.GetBalanceOperationRun(context.WithoutCancel(ctx), runID)
	}
	if err := s.executeInlineBalanceOperationRun(ctx, runID, true); err != nil {
		return nil, err
	}
	return s.GetBalanceOperationRun(context.WithoutCancel(ctx), runID)
}

func (s *Service) executeRetryBalanceOperationRun(ctx context.Context, run *models.BalanceOperationRun) error {
	persistCtx := WithAuditClientIP(context.WithoutCancel(ctx), run.ClientIP)
	if err := s.requireUpstreamClient(); err != nil {
		return s.finalizeFailedBalanceRunWithAction(persistCtx, run, "retry_failed", err)
	}
	details, err := s.ListBalanceOperationRunDetails(persistCtx, run.ID)
	if err != nil {
		_ = s.recalculateAndFinalizeBalanceRun(persistCtx, run.ID, "retry_failed", models.AuditActorAdmin, run.OperatorUpstreamUserID, run.OperatorEmail)
		return err
	}
	for _, detail := range details {
		if detail.Status != models.ItemStatusFailed {
			continue
		}
		if ctx.Err() != nil {
			_ = s.finalizeFailedBalanceRunWithAction(persistCtx, run, "retry_failed", ctx.Err())
			return ctx.Err()
		}
		retrySuffix, err := newRandomToken(6)
		if err != nil {
			_ = s.recalculateAndFinalizeBalanceRun(persistCtx, run.ID, "retry_failed", models.AuditActorAdmin, run.OperatorUpstreamUserID, run.OperatorEmail)
			return err
		}
		updated := s.retryBalanceRunDetail(ctx, run, detail, retrySuffix)
		if err := s.updateBalanceOperationRunDetail(persistCtx, updated); err != nil {
			_ = s.recalculateAndFinalizeBalanceRun(persistCtx, run.ID, "retry_failed", models.AuditActorAdmin, run.OperatorUpstreamUserID, run.OperatorEmail)
			return err
		}
		if err := s.syncBalanceRunProgress(persistCtx, run.ID); err != nil {
			_ = s.recalculateAndFinalizeBalanceRun(persistCtx, run.ID, "retry_failed", models.AuditActorAdmin, run.OperatorUpstreamUserID, run.OperatorEmail)
			return err
		}
	}
	return s.recalculateAndFinalizeBalanceRun(persistCtx, run.ID, "retry_failed", models.AuditActorAdmin, run.OperatorUpstreamUserID, run.OperatorEmail)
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
	return s.finalizeFailedBalanceRunWithAction(ctx, run, "execute_run", cause)
}

func (s *Service) finalizeFailedBalanceRunWithAction(ctx context.Context, run *models.BalanceOperationRun, auditAction string, cause error) error {
	now := s.now()
	errMsg := cause.Error()
	if _, err := s.db().ExecContext(ctx, `
UPDATE balance_operation_runs
SET status = ?, pending_action = ?, error_message = ?, completed_at = ?
WHERE id = ?
`, models.BalanceRunStatusFailed, models.BalanceRunPendingActionExecute, errMsg, formatTime(now), run.ID); err != nil {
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
		Action:       auditAction,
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

	processedCount := succeeded + failed + skipped
	incomplete := run.MatchedUsers > 0 && processedCount < run.MatchedUsers
	status := models.BalanceRunStatusCompleted
	auditStatus := models.AuditStatusSuccess
	errMsg := ""
	if incomplete {
		status = models.BalanceRunStatusFailed
		auditStatus = models.AuditStatusFailed
		errMsg = fmt.Sprintf("run interrupted before all matched users were processed (%d/%d)", processedCount, run.MatchedUsers)
	} else if failed > 0 {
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
    total_reclaimed_amount = ?, total_granted_amount = ?, status = ?, pending_action = ?, error_message = ?, completed_at = ?
WHERE id = ?
`, run.TotalUsers, run.MatchedUsers, succeeded, failed, skipped, totalReclaimed, totalGranted, status, models.BalanceRunPendingActionExecute, errMsg, formatTime(now), run.ID); err != nil {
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
SELECT `+balanceOperationRunSelectCols+`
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
SELECT `+balanceOperationRunSelectCols+`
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
		&item.ClientRequestID,
		&item.RetryClientRequestID,
		&item.RequestDigest,
		&item.ClientIP,
		&ruleID,
		&item.RuleNameSnapshot,
		&item.TriggerType,
		&item.PendingAction,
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
UPDATE balance_schedule_rules
SET last_run_at = ?, last_run_status = ?, updated_at = ?
WHERE id IN (
  SELECT rule_id FROM balance_operation_runs
  WHERE rule_id IS NOT NULL AND status = ?
)
`, now, models.BalanceRunStatusFailed, now, models.BalanceRunStatusRunning); err != nil {
		return err
	}

	if _, err := tx.ExecContext(ctx, `
UPDATE balance_operation_runs
SET status = ?, pending_action = ?, error_message = CASE WHEN error_message = '' THEN 'interrupted by server restart' ELSE error_message END, completed_at = ?
WHERE status = ?
`, models.BalanceRunStatusFailed, models.BalanceRunPendingActionExecute, now, models.BalanceRunStatusRunning); err != nil {
		return err
	}

	if _, err := tx.ExecContext(ctx, `
UPDATE platform_quota_schedule_rules
SET last_run_at = ?, last_run_status = ?, last_run_summary = ?, updated_at = ?
WHERE EXISTS (
  SELECT 1 FROM platform_quota_batches
  WHERE trigger_type = ? AND status = ?
)
`, now, models.BalanceRunStatusFailed, "interrupted by server restart", now, models.QuotaBatchTriggerScheduled, models.BalanceRunStatusRunning); err != nil {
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
