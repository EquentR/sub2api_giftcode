package app

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"log"
	"math"
	"strconv"
	"strings"
	"time"

	"sub2api-giftcode/backend/internal/models"
	"sub2api-giftcode/backend/internal/sub2api"
)

const platformQuotaBatchSelectCols = `id, batch_key, client_request_id, request_digest, client_ip, trigger_type, fill_missing, action_type, request_json, operator_upstream_user_id, operator_email,
       status, total_users, matched_users, succeeded_users, failed_users, skipped_users,
       error_message, created_at, completed_at`

type PlatformLimitDimension = models.PlatformLimitDimension

type PlatformQuotaPatch = models.PlatformQuotaPatch

type BatchSetPlatformQuotasInput struct {
	ClientRequestID string               `json:"client_request_id,omitempty"`
	Sync            bool                 `json:"sync,omitempty"`
	FillMissing     bool                 `json:"fill_missing,omitempty"`
	Patches         []PlatformQuotaPatch `json:"patches"`
	TargetScope     string               `json:"target_scope"`
	ExcludeAdmin    bool                 `json:"exclude_admin"`
	ExcludeDisabled bool                 `json:"exclude_disabled"`
	SelectedUserIDs []int64              `json:"selected_user_ids"`
	ExcludedUserIDs []int64              `json:"excluded_user_ids"`
}

type BatchResetPlatformQuotasInput struct {
	ClientRequestID string   `json:"client_request_id,omitempty"`
	Sync            bool     `json:"sync,omitempty"`
	Platforms       []string `json:"platforms"`
	TargetScope     string   `json:"target_scope"`
	ExcludeAdmin    bool     `json:"exclude_admin"`
	ExcludeDisabled bool     `json:"exclude_disabled"`
	SelectedUserIDs []int64  `json:"selected_user_ids"`
	ExcludedUserIDs []int64  `json:"excluded_user_ids"`
}

type storedQuotaBatchRequest struct {
	Patches     []PlatformQuotaPatch `json:"patches,omitempty"`
	Platforms   []string             `json:"platforms,omitempty"`
	FillMissing bool                 `json:"fill_missing,omitempty"`
	Target      TargetUserConfig     `json:"target"`
}

type PlatformQuotaBatchesFilter struct {
	ActionType  string
	TriggerType string
	Status      string
	Page        int
	PageSize    int
}

type PlatformQuotaBatchesPage struct {
	Items    []models.PlatformQuotaBatch `json:"items"`
	Total    int64                       `json:"total"`
	Page     int                         `json:"page"`
	PageSize int                         `json:"page_size"`
	Pages    int                         `json:"pages"`
}

func (s *Service) GetUpstreamUserPlatformQuotas(ctx context.Context, operator *SessionUser, userID int64) ([]sub2api.PlatformQuota, error) {
	if err := s.requireUpstreamClient(); err != nil {
		return nil, err
	}
	if operator == nil || !operator.IsAdmin {
		return nil, ErrForbidden
	}
	if userID <= 0 {
		return nil, ErrBadRequest
	}
	quotas, err := s.upstream.GetUserPlatformQuotas(ctx, userID)
	if err != nil {
		return nil, ErrUpstreamFailed
	}
	return quotas, nil
}

func (s *Service) WakePlatformQuotaWorker() {
	if s == nil || s.quotaBatchWake == nil {
		return
	}
	select {
	case s.quotaBatchWake <- struct{}{}:
	default:
	}
}

func (s *Service) RunPlatformQuotaLoop(ctx context.Context) {
	if s == nil || s.db() == nil {
		return
	}
	ticker := time.NewTicker(5 * time.Second)
	defer ticker.Stop()
	for {
		if err := s.ProcessPendingPlatformQuotaBatches(ctx); err != nil && !errors.Is(err, context.Canceled) {
			log.Printf("process pending platform quota batches failed: %v", err)
		}
		select {
		case <-ctx.Done():
			return
		case <-s.quotaBatchWake:
		case <-ticker.C:
		}
	}
}

func (s *Service) ProcessPendingPlatformQuotaBatches(ctx context.Context) error {
	if s == nil || s.db() == nil {
		return errors.New("database not configured")
	}
	for {
		if ctx.Err() != nil {
			return ctx.Err()
		}
		var nextID int64
		err := s.db().QueryRowContext(ctx, `
SELECT id FROM platform_quota_batches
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
		if err := s.claimAndExecutePlatformQuotaBatch(ctx, nextID); err != nil {
			return err
		}
	}
}

func (s *Service) getPlatformQuotaBatchByClientRequestIDTx(ctx context.Context, tx *sql.Tx, clientRequestID string) (*models.PlatformQuotaBatch, error) {
	if clientRequestID == "" {
		return nil, ErrNotFound
	}
	row := tx.QueryRowContext(ctx, `SELECT `+platformQuotaBatchSelectCols+` FROM platform_quota_batches WHERE client_request_id = ?`, clientRequestID)
	item, err := scanPlatformQuotaBatch(row)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, ErrNotFound
	}
	if err != nil {
		return nil, err
	}
	return &item, nil
}

func (s *Service) enqueuePlatformQuotaBatch(ctx context.Context, operator *SessionUser, actionType, triggerType string, fillMissing bool, clientRequestID, requestDigest, reqJSON string, runInline bool) (*models.PlatformQuotaBatch, bool, error) {
	if triggerType == "" {
		triggerType = models.QuotaBatchTriggerManual
	}
	batch, replayed, err := func() (*models.PlatformQuotaBatch, bool, error) {
		s.quotaEnqueueMu.Lock()
		defer s.quotaEnqueueMu.Unlock()

		tx, err := s.db().BeginTx(ctx, nil)
		if err != nil {
			return nil, false, err
		}
		defer func() { _ = tx.Rollback() }()

		if clientRequestID != "" {
			existing, lookupErr := s.getPlatformQuotaBatchByClientRequestIDTx(ctx, tx, clientRequestID)
			if lookupErr == nil {
				if existing.RequestDigest != requestDigest {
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
SELECT COUNT(1) FROM platform_quota_batches
WHERE status IN (?, ?)
`, models.BalanceRunStatusPending, models.BalanceRunStatusRunning).Scan(&activeCount); err != nil {
			return nil, false, err
		}
		if activeCount > 0 {
			return nil, false, withStableReason(ErrConflict, "platform_quota_batch_in_progress")
		}

		token, err := newRandomToken(10)
		if err != nil {
			return nil, false, err
		}
		now := s.now()
		batchKey := fmt.Sprintf("pq-%s-%s", actionType, token)
		initialStatus := models.BalanceRunStatusPending
		if runInline {
			initialStatus = models.BalanceRunStatusRunning
		}
		clientIP := auditClientIPFromContext(ctx)

		res, err := tx.ExecContext(ctx, `
INSERT INTO platform_quota_batches (
  batch_key, client_request_id, request_digest, client_ip, trigger_type, fill_missing, action_type, request_json, operator_upstream_user_id, operator_email, status, created_at
) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)
`, batchKey, clientRequestID, requestDigest, clientIP, triggerType, boolToInt(fillMissing), actionType, reqJSON, operator.User.ID, actorEmailOrUsername(operator), initialStatus, formatTime(now))
		if err != nil {
			return nil, false, err
		}
		batchID, err := res.LastInsertId()
		if err != nil {
			return nil, false, err
		}
		row := tx.QueryRowContext(ctx, `SELECT `+platformQuotaBatchSelectCols+` FROM platform_quota_batches WHERE id = ?`, batchID)
		created, err := scanPlatformQuotaBatch(row)
		if err != nil {
			return nil, false, err
		}
		if err := tx.Commit(); err != nil {
			return nil, false, err
		}
		return &created, false, nil
	}()
	if err != nil || replayed {
		return batch, replayed, err
	}
	if !runInline {
		s.WakePlatformQuotaWorker()
	}
	return batch, false, nil
}

func (s *Service) validateSingleUserSyncTarget(syncMode bool, targetCfg TargetUserConfig) error {
	if !syncMode {
		return nil
	}
	if targetCfg.TargetScope != models.TargetScopeSelected || len(targetCfg.SelectedUserIDs) != 1 {
		return withStableReason(ErrBadRequest, "sync execution is only allowed for a single selected user")
	}
	return nil
}

func (s *Service) SubmitBatchSetPlatformQuotas(ctx context.Context, operator *SessionUser, input BatchSetPlatformQuotasInput) (*models.PlatformQuotaBatch, error) {
	return s.submitOrRunBatchSetPlatformQuotas(ctx, operator, input, false)
}

func (s *Service) RunBatchSetPlatformQuotas(ctx context.Context, operator *SessionUser, input BatchSetPlatformQuotasInput) (*models.PlatformQuotaBatch, error) {
	return s.submitOrRunBatchSetPlatformQuotas(ctx, operator, input, true)
}

func (s *Service) submitOrRunBatchSetPlatformQuotas(ctx context.Context, operator *SessionUser, input BatchSetPlatformQuotasInput, forceInline bool) (*models.PlatformQuotaBatch, error) {
	var patches []PlatformQuotaPatch
	var err error
	if input.FillMissing {
		patches, err = normalizeAndValidateQuotaBackfillPatches(input.Patches, true)
	} else {
		patches, err = normalizeAndValidateQuotaPatches(input.Patches)
	}
	if err != nil {
		// Auth/db checks first to keep status semantics consistent.
		if preErr := s.validateQuotaOperatorAndDB(operator); preErr != nil {
			return nil, preErr
		}
		return nil, err
	}
	targetCfg := TargetUserConfig{
		TargetScope:     input.TargetScope,
		ExcludeAdmin:    input.ExcludeAdmin,
		ExcludeDisabled: input.ExcludeDisabled,
		SelectedUserIDs: input.SelectedUserIDs,
		ExcludedUserIDs: input.ExcludedUserIDs,
	}
	return s.submitOrRunPlatformQuotaBatch(ctx, operator, models.QuotaActionSetLimits, input.ClientRequestID, input.Sync, input.FillMissing, forceInline, targetCfg, storedQuotaBatchRequest{Patches: patches, FillMissing: input.FillMissing})
}

func (s *Service) SubmitBatchResetPlatformQuotas(ctx context.Context, operator *SessionUser, input BatchResetPlatformQuotasInput) (*models.PlatformQuotaBatch, error) {
	return s.submitOrRunBatchResetPlatformQuotas(ctx, operator, input, false)
}

func (s *Service) RunBatchResetPlatformQuotas(ctx context.Context, operator *SessionUser, input BatchResetPlatformQuotasInput) (*models.PlatformQuotaBatch, error) {
	return s.submitOrRunBatchResetPlatformQuotas(ctx, operator, input, true)
}

func (s *Service) submitOrRunBatchResetPlatformQuotas(ctx context.Context, operator *SessionUser, input BatchResetPlatformQuotasInput, forceInline bool) (*models.PlatformQuotaBatch, error) {
	platforms, err := normalizeAndValidateQuotaPlatforms(input.Platforms)
	if err != nil {
		if preErr := s.validateQuotaOperatorAndDB(operator); preErr != nil {
			return nil, preErr
		}
		return nil, err
	}
	targetCfg := TargetUserConfig{
		TargetScope:     input.TargetScope,
		ExcludeAdmin:    input.ExcludeAdmin,
		ExcludeDisabled: input.ExcludeDisabled,
		SelectedUserIDs: input.SelectedUserIDs,
		ExcludedUserIDs: input.ExcludedUserIDs,
	}
	return s.submitOrRunPlatformQuotaBatch(ctx, operator, models.QuotaActionResetWindows, input.ClientRequestID, input.Sync, false, forceInline, targetCfg, storedQuotaBatchRequest{Platforms: platforms})
}

func (s *Service) validateQuotaOperatorAndDB(operator *SessionUser) error {
	if err := s.requireUpstreamClient(); err != nil {
		return err
	}
	if s.db() == nil {
		return errors.New("database not configured")
	}
	if operator == nil || !operator.IsAdmin {
		return ErrForbidden
	}
	return nil
}

func (s *Service) submitOrRunPlatformQuotaBatch(
	ctx context.Context,
	operator *SessionUser,
	actionType string,
	rawClientRequestID string,
	syncFlag bool,
	fillMissing bool,
	forceInline bool,
	rawTarget TargetUserConfig,
	payload storedQuotaBatchRequest,
) (*models.PlatformQuotaBatch, error) {
	if err := s.validateQuotaOperatorAndDB(operator); err != nil {
		return nil, err
	}
	clientReqID, err := normalizeClientRequestID(rawClientRequestID)
	if err != nil {
		return nil, err
	}
	targetCfg, err := normalizeAndValidateTargetConfig(rawTarget)
	if err != nil {
		return nil, err
	}
	if !forceInline {
		if err := s.validateSingleUserSyncTarget(syncFlag, targetCfg); err != nil {
			return nil, err
		}
	}

	payload.Target = targetCfg
	payload.FillMissing = fillMissing
	reqJSON := marshalJSON(payload)
	digest := hashToken(marshalJSON(map[string]any{
		"action_type":  actionType,
		"sync":         syncFlag,
		"fill_missing": fillMissing,
		"request":      payload,
	}))
	runInline := forceInline || syncFlag
	batch, replayed, err := s.enqueuePlatformQuotaBatch(ctx, operator, actionType, models.QuotaBatchTriggerManual, fillMissing, clientReqID, digest, reqJSON, runInline)
	if err != nil || replayed || !runInline {
		return batch, err
	}
	if err := s.executeClaimedPlatformQuotaBatch(ctx, batch.ID); err != nil {
		return nil, err
	}
	return s.GetPlatformQuotaBatch(context.WithoutCancel(ctx), batch.ID)
}

func (s *Service) claimAndExecutePlatformQuotaBatch(ctx context.Context, batchID int64) error {
	s.quotaExecMu.Lock()
	defer s.quotaExecMu.Unlock()

	persistCtx := context.WithoutCancel(ctx)
	res, err := s.db().ExecContext(persistCtx, `
UPDATE platform_quota_batches
SET status = ?
WHERE id = ? AND status = ?
`, models.BalanceRunStatusRunning, batchID, models.BalanceRunStatusPending)
	if err != nil {
		return err
	}
	claimed, _ := res.RowsAffected()
	if claimed == 0 {
		return nil
	}
	return s.runClaimedPlatformQuotaBatchWithGuard(ctx, batchID)
}

func (s *Service) executeClaimedPlatformQuotaBatch(ctx context.Context, batchID int64) error {
	s.quotaExecMu.Lock()
	defer s.quotaExecMu.Unlock()
	return s.runClaimedPlatformQuotaBatchWithGuard(ctx, batchID)
}

func (s *Service) runClaimedPlatformQuotaBatchWithGuard(ctx context.Context, batchID int64) (retErr error) {
	persistCtx := context.WithoutCancel(ctx)
	defer func() {
		if r := recover(); r != nil {
			panicErr := fmt.Errorf("panic while running platform quota batch: %v", r)
			_ = s.ensurePlatformQuotaBatchNotStuckRunning(persistCtx, batchID, panicErr)
			panic(r)
		}
		if retErr != nil {
			_ = s.ensurePlatformQuotaBatchNotStuckRunning(persistCtx, batchID, retErr)
		}
	}()
	retErr = s.executeClaimedPlatformQuotaBatchLocked(ctx, batchID)
	return retErr
}

func (s *Service) ensurePlatformQuotaBatchNotStuckRunning(ctx context.Context, batchID int64, cause error) error {
	batch, err := s.GetPlatformQuotaBatch(ctx, batchID)
	if err != nil {
		return err
	}
	if batch.Status != models.BalanceRunStatusRunning {
		return nil
	}
	if cause == nil {
		cause = errors.New("platform quota batch failed unexpectedly")
	}
	return s.finalizeFailedPlatformQuotaBatch(WithAuditClientIP(ctx, batch.ClientIP), batch, cause)
}

func (s *Service) executeClaimedPlatformQuotaBatchLocked(ctx context.Context, batchID int64) error {
	persistCtx := context.WithoutCancel(ctx)
	batch, err := s.GetPlatformQuotaBatch(persistCtx, batchID)
	if err != nil {
		return err
	}
	persistCtx = WithAuditClientIP(persistCtx, batch.ClientIP)
	if err := s.requireUpstreamClient(); err != nil {
		return s.finalizeFailedPlatformQuotaBatch(persistCtx, batch, err)
	}

	var req storedQuotaBatchRequest
	if err := json.Unmarshal([]byte(batch.RequestJSON), &req); err != nil {
		return s.finalizeFailedPlatformQuotaBatch(persistCtx, batch, err)
	}

	users, err := s.upstream.ListUsersAll(ctx)
	if err != nil {
		return s.finalizeFailedPlatformQuotaBatch(persistCtx, batch, err)
	}

	matched := s.filterTargetUsers(users, req.Target)
	totalUsers := countActiveNonDeletedUsers(users)
	matchedUsers := len(matched)
	if _, err := s.db().ExecContext(persistCtx, `
UPDATE platform_quota_batches
SET total_users = ?, matched_users = ?
WHERE id = ?
`, totalUsers, matchedUsers, batch.ID); err != nil {
		return s.finalizeFailedPlatformQuotaBatch(persistCtx, batch, err)
	}

	fillMissing := batch.FillMissing || req.FillMissing
	var succeeded, failed, skipped int
	for _, user := range matched {
		if ctx.Err() != nil {
			return s.finalizeFailedPlatformQuotaBatch(persistCtx, batch, ctx.Err())
		}
		var detail models.PlatformQuotaBatchDetail
		switch batch.ActionType {
		case models.QuotaActionSetLimits:
			detail = s.applyPlatformQuotaPatchesForUser(ctx, batch.BatchKey, user, req.Patches, fillMissing)
		case models.QuotaActionResetWindows:
			detail = s.resetPlatformQuotasForBatchUser(ctx, batch.BatchKey, user, req.Platforms)
		default:
			detail = models.PlatformQuotaBatchDetail{
				DetailKey:        fmt.Sprintf("%s:%d", batch.BatchKey, user.ID),
				UpstreamUserID:   user.ID,
				Email:            strings.TrimSpace(user.Email),
				Username:         strings.TrimSpace(user.Username),
				Status:           models.ItemStatusFailed,
				BeforeQuotasJSON: "[]",
				AfterQuotasJSON:  "[]",
				ResultDetailJSON: "[]",
				ErrorMessage:     "unsupported quota action_type",
				CreatedAt:        s.now(),
			}
		}
		detail.BatchID = batch.ID
		if err := s.insertPlatformQuotaBatchDetail(persistCtx, detail); err != nil {
			return s.finalizeFailedPlatformQuotaBatch(persistCtx, batch, err)
		}
		switch detail.Status {
		case models.ItemStatusSuccess:
			succeeded++
		case models.ItemStatusFailed:
			failed++
		case models.ItemStatusSkipped:
			skipped++
		}
		if _, err := s.db().ExecContext(persistCtx, `
UPDATE platform_quota_batches
SET succeeded_users = ?, failed_users = ?, skipped_users = ?
WHERE id = ?
`, succeeded, failed, skipped, batch.ID); err != nil {
			return s.finalizeFailedPlatformQuotaBatch(persistCtx, batch, err)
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
	completedAt := s.now()

	var summary string
	if batch.ActionType == models.QuotaActionSetLimits {
		platforms := make([]string, 0, len(req.Patches))
		for _, p := range req.Patches {
			platforms = append(platforms, p.Platform)
		}
		switch {
		case fillMissing && batch.TriggerType == models.QuotaBatchTriggerScheduled:
			summary = fmt.Sprintf("定时补全限额（%s）：匹配%d人，补全%d，跳过%d，失败%d", strings.Join(platforms, ","), matchedUsers, succeeded, skipped, failed)
		case fillMissing:
			summary = fmt.Sprintf("补全平台限额（%s）：匹配%d人，补全%d，跳过%d，失败%d", strings.Join(platforms, ","), matchedUsers, succeeded, skipped, failed)
		default:
			summary = fmt.Sprintf("批量设置平台限额（%s）：匹配%d人，成功%d，失败%d", strings.Join(platforms, ","), matchedUsers, succeeded, failed)
		}
	} else {
		scopeLabel := "全部已配置平台"
		if len(req.Platforms) > 0 {
			scopeLabel = strings.Join(req.Platforms, ",")
		}
		summary = fmt.Sprintf("批量重置平台限额（%s）：匹配%d人，成功%d，跳过%d，失败%d", scopeLabel, matchedUsers, succeeded, skipped, failed)
	}

	if batch.ActionType == models.QuotaActionSetLimits && batch.TriggerType == models.QuotaBatchTriggerScheduled && fillMissing && succeeded == 0 && failed == 0 {
		tx, err := s.db().BeginTx(persistCtx, nil)
		if err != nil {
			return s.finalizeFailedPlatformQuotaBatch(persistCtx, batch, err)
		}
		defer func() { _ = tx.Rollback() }()
		if _, err := tx.ExecContext(persistCtx, `DELETE FROM platform_quota_batches WHERE id = ?`, batch.ID); err != nil {
			return s.finalizeFailedPlatformQuotaBatch(persistCtx, batch, err)
		}
		if err := s.updatePlatformQuotaScheduleLastRunTx(persistCtx, tx, completedAt, models.QuotaScheduleStatusSkippedAll, summary); err != nil {
			return s.finalizeFailedPlatformQuotaBatch(persistCtx, batch, err)
		}
		return tx.Commit()
	}

	if _, err := s.db().ExecContext(persistCtx, `
UPDATE platform_quota_batches
SET total_users = ?, matched_users = ?, succeeded_users = ?, failed_users = ?, skipped_users = ?, status = ?, completed_at = ?
WHERE id = ?
`, totalUsers, matchedUsers, succeeded, failed, skipped, status, formatTime(completedAt), batch.ID); err != nil {
		return s.finalizeFailedPlatformQuotaBatch(persistCtx, batch, err)
	}

	if batch.TriggerType == models.QuotaBatchTriggerScheduled {
		_ = s.updatePlatformQuotaScheduleLastRunTx(persistCtx, s.db(), completedAt, status, summary)
	}

	finalBatch, err := s.GetPlatformQuotaBatch(persistCtx, batch.ID)
	if err != nil {
		return err
	}

	actorType := models.AuditActorAdmin
	actorLabel := finalBatch.OperatorEmail
	if batch.TriggerType == models.QuotaBatchTriggerScheduled {
		actorType = models.AuditActorScheduler
		actorLabel = "scheduler"
	}

	s.recordAuditBestEffort(persistCtx, BalanceMgmtAuditInput{
		Category:     models.AuditCategoryPlatformQuota,
		Action:       batch.ActionType,
		ActorType:    actorType,
		ActorID:      finalBatch.OperatorUpstreamUserID,
		ActorLabel:   actorLabel,
		TargetType:   "platform_quota_batch",
		TargetID:     strconv.FormatInt(finalBatch.ID, 10),
		TargetLabel:  finalBatch.BatchKey,
		Summary:      summary,
		AfterJSON:    batch.RequestJSON,
		Status:       auditStatus,
		MetadataJSON: marshalJSON(map[string]any{"succeeded": succeeded, "failed": failed, "skipped": skipped, "fill_missing": fillMissing, "trigger_type": batch.TriggerType}),
	})
	return nil
}

func (s *Service) finalizeFailedPlatformQuotaBatch(ctx context.Context, batch *models.PlatformQuotaBatch, cause error) error {
	completedAt := s.now()
	_, _ = s.db().ExecContext(ctx, `
UPDATE platform_quota_batches
SET status = ?, error_message = ?, completed_at = ?
WHERE id = ?
`, models.BalanceRunStatusFailed, cause.Error(), formatTime(completedAt), batch.ID)
	actorType := models.AuditActorAdmin
	actorLabel := batch.OperatorEmail
	if batch.TriggerType == models.QuotaBatchTriggerScheduled {
		actorType = models.AuditActorScheduler
		actorLabel = "scheduler"
		_ = s.updatePlatformQuotaScheduleLastRunTx(ctx, s.db(), completedAt, models.BalanceRunStatusFailed, cause.Error())
	}
	s.recordAuditBestEffort(ctx, BalanceMgmtAuditInput{
		Category:     models.AuditCategoryPlatformQuota,
		Action:       batch.ActionType,
		ActorType:    actorType,
		ActorID:      batch.OperatorUpstreamUserID,
		ActorLabel:   actorLabel,
		TargetType:   "platform_quota_batch",
		TargetID:     strconv.FormatInt(batch.ID, 10),
		TargetLabel:  batch.BatchKey,
		Summary:      fmt.Sprintf("平台限额批量任务(%s)拉取用户列表失败", batch.ActionType),
		Status:       models.AuditStatusFailed,
		ErrorMessage: cause.Error(),
	})
	return nil
}

func (s *Service) applyPlatformQuotaPatchesForUser(ctx context.Context, batchKey string, user sub2api.User, patches []PlatformQuotaPatch, fillMissing bool) models.PlatformQuotaBatchDetail {
	detail := models.PlatformQuotaBatchDetail{
		DetailKey:        fmt.Sprintf("%s:%d", batchKey, user.ID),
		UpstreamUserID:   user.ID,
		Email:            strings.TrimSpace(user.Email),
		Username:         strings.TrimSpace(user.Username),
		BeforeQuotasJSON: "[]",
		AfterQuotasJSON:  "[]",
		ResultDetailJSON: "[]",
		CreatedAt:        s.now(),
	}

	existing, err := s.upstream.GetUserPlatformQuotas(ctx, user.ID)
	if err != nil {
		detail.Status = models.ItemStatusFailed
		detail.ErrorMessage = err.Error()
		return detail
	}
	detail.BeforeQuotasJSON = marshalJSON(existing)

	merged, changed := mergePlatformQuotasWithMode(existing, patches, fillMissing)
	if fillMissing && !changed {
		detail.AfterQuotasJSON = detail.BeforeQuotasJSON
		detail.ResultDetailJSON = "[]"
		detail.Status = models.ItemStatusSkipped
		return detail
	}
	updated, err := s.upstream.UpdateUserPlatformQuotas(ctx, user.ID, merged)
	if err != nil {
		detail.Status = models.ItemStatusFailed
		detail.ErrorMessage = err.Error()
		return detail
	}
	detail.AfterQuotasJSON = marshalJSON(updated)
	detail.ResultDetailJSON = marshalJSON(merged)
	detail.Status = models.ItemStatusSuccess
	return detail
}

func (s *Service) resetPlatformQuotasForBatchUser(ctx context.Context, batchKey string, user sub2api.User, platforms []string) models.PlatformQuotaBatchDetail {
	detail := models.PlatformQuotaBatchDetail{
		DetailKey:        fmt.Sprintf("%s:%d", batchKey, user.ID),
		UpstreamUserID:   user.ID,
		Email:            strings.TrimSpace(user.Email),
		Username:         strings.TrimSpace(user.Username),
		BeforeQuotasJSON: "[]",
		AfterQuotasJSON:  "[]",
		ResultDetailJSON: "[]",
		CreatedAt:        s.now(),
	}
	qStatus, results, errMsg := s.resetUserPlatformQuotasAllWindows(ctx, user.ID, platforms)
	detail.ResultDetailJSON = marshalJSON(results)
	detail.ErrorMessage = errMsg
	switch qStatus {
	case models.QuotaResetStatusSuccess:
		detail.Status = models.ItemStatusSuccess
	case models.QuotaResetStatusSkipped:
		detail.Status = models.ItemStatusSkipped
	default:
		detail.Status = models.ItemStatusFailed
	}
	return detail
}

func mergePlatformQuotas(existing []sub2api.PlatformQuota, patches []PlatformQuotaPatch) []sub2api.PlatformQuotaInput {
	merged, _ := mergePlatformQuotasWithMode(existing, patches, false)
	return merged
}

func mergePlatformQuotasWithMode(existing []sub2api.PlatformQuota, patches []PlatformQuotaPatch, fillMissing bool) ([]sub2api.PlatformQuotaInput, bool) {
	patchByPlatform := make(map[string]PlatformQuotaPatch, len(patches))
	patchOrder := make([]string, 0, len(patches))
	for _, p := range patches {
		patchByPlatform[p.Platform] = p
		patchOrder = append(patchOrder, p.Platform)
	}

	out := make([]sub2api.PlatformQuotaInput, 0, len(existing)+len(patches))
	seen := make(map[string]struct{}, len(existing)+len(patches))
	changed := false

	for _, item := range existing {
		p := sub2api.NormalizeQuotaPlatform(item.Platform)
		if p == "" {
			continue
		}
		seen[p] = struct{}{}
		merged := sub2api.PlatformQuotaInput{
			Platform:        p,
			DailyLimitUSD:   copyFloatPtr(item.DailyLimitUSD),
			WeeklyLimitUSD:  copyFloatPtr(item.WeeklyLimitUSD),
			MonthlyLimitUSD: copyFloatPtr(item.MonthlyLimitUSD),
		}
		if patch, ok := patchByPlatform[p]; ok {
			var chD, chW, chM bool
			merged.DailyLimitUSD, chD = applyDimensionPatchWithMode(merged.DailyLimitUSD, patch.Daily, fillMissing)
			merged.WeeklyLimitUSD, chW = applyDimensionPatchWithMode(merged.WeeklyLimitUSD, patch.Weekly, fillMissing)
			merged.MonthlyLimitUSD, chM = applyDimensionPatchWithMode(merged.MonthlyLimitUSD, patch.Monthly, fillMissing)
			if chD || chW || chM {
				changed = true
			}
		}
		if merged.DailyLimitUSD != nil || merged.WeeklyLimitUSD != nil || merged.MonthlyLimitUSD != nil {
			out = append(out, merged)
		}
	}

	for _, p := range patchOrder {
		if _, ok := seen[p]; ok {
			continue
		}
		patch := patchByPlatform[p]
		var chD, chW, chM bool
		dVal, chD := applyDimensionPatchWithMode(nil, patch.Daily, fillMissing)
		wVal, chW := applyDimensionPatchWithMode(nil, patch.Weekly, fillMissing)
		mVal, chM := applyDimensionPatchWithMode(nil, patch.Monthly, fillMissing)
		if chD || chW || chM {
			changed = true
		}
		merged := sub2api.PlatformQuotaInput{
			Platform:        p,
			DailyLimitUSD:   dVal,
			WeeklyLimitUSD:  wVal,
			MonthlyLimitUSD: mVal,
		}
		if merged.DailyLimitUSD != nil || merged.WeeklyLimitUSD != nil || merged.MonthlyLimitUSD != nil {
			out = append(out, merged)
		}
	}

	if !fillMissing {
		return out, true
	}
	return out, changed
}

func applyDimensionPatchWithMode(prev *float64, dim PlatformLimitDimension, fillMissing bool) (*float64, bool) {
	if fillMissing {
		if dim.Op == models.QuotaOpSet && prev == nil {
			return copyFloatPtr(dim.Value), true
		}
		return copyFloatPtr(prev), false
	}
	switch dim.Op {
	case models.QuotaOpSet:
		return copyFloatPtr(dim.Value), true
	case models.QuotaOpClear:
		return nil, prev != nil
	default:
		return copyFloatPtr(prev), false
	}
}

func copyFloatPtr(v *float64) *float64 {
	if v == nil {
		return nil
	}
	cp := *v
	return &cp
}

func normalizeAndValidateQuotaPatches(patches []PlatformQuotaPatch) ([]PlatformQuotaPatch, error) {
	if len(patches) == 0 {
		return nil, withStableReason(ErrBadRequest, "patches cannot be empty")
	}
	seen := make(map[string]struct{}, len(patches))
	out := make([]PlatformQuotaPatch, 0, len(patches))
	hasChange := false

	for _, patch := range patches {
		p := sub2api.NormalizeQuotaPlatform(patch.Platform)
		if !sub2api.IsAllowedQuotaPlatform(p) {
			return nil, withStableReason(ErrBadRequest, fmt.Sprintf("unsupported platform: %s", patch.Platform))
		}
		if _, dup := seen[p]; dup {
			return nil, withStableReason(ErrBadRequest, fmt.Sprintf("duplicate platform in patches: %s", p))
		}
		seen[p] = struct{}{}

		d, changedD, err := normalizeAndValidateDimension("daily", patch.Daily)
		if err != nil {
			return nil, err
		}
		w, changedW, err := normalizeAndValidateDimension("weekly", patch.Weekly)
		if err != nil {
			return nil, err
		}
		m, changedM, err := normalizeAndValidateDimension("monthly", patch.Monthly)
		if err != nil {
			return nil, err
		}
		if changedD || changedW || changedM {
			hasChange = true
		}
		out = append(out, PlatformQuotaPatch{
			Platform: p,
			Daily:    d,
			Weekly:   w,
			Monthly:  m,
		})
	}
	if !hasChange {
		return nil, withStableReason(ErrBadRequest, "at least one quota dimension change is required")
	}
	return out, nil
}

func normalizeAndValidateDimension(name string, dim PlatformLimitDimension) (PlatformLimitDimension, bool, error) {
	op := strings.ToLower(strings.TrimSpace(dim.Op))
	if op == "" {
		op = models.QuotaOpUnchanged
	}
	switch op {
	case models.QuotaOpUnchanged:
		return PlatformLimitDimension{Op: models.QuotaOpUnchanged}, false, nil
	case models.QuotaOpClear:
		return PlatformLimitDimension{Op: models.QuotaOpClear}, true, nil
	case models.QuotaOpSet:
		if dim.Value == nil || math.IsNaN(*dim.Value) || math.IsInf(*dim.Value, 0) || *dim.Value <= 0 {
			return dim, false, withStableReason(ErrBadRequest, fmt.Sprintf("%s limit value must be greater than 0", name))
		}
		val := *dim.Value
		return PlatformLimitDimension{Op: models.QuotaOpSet, Value: &val}, true, nil
	default:
		return dim, false, withStableReason(ErrBadRequest, fmt.Sprintf("invalid %s limit operation: %s", name, dim.Op))
	}
}

func (s *Service) ListPlatformQuotaBatches(ctx context.Context, filter PlatformQuotaBatchesFilter) (*PlatformQuotaBatchesPage, error) {
	if s.db() == nil {
		return nil, errors.New("database not configured")
	}
	page, pageSize := normalizePagination(filter.Page, filter.PageSize, 20, 100)
	clauses := make([]string, 0, 2)
	args := make([]any, 0, 4)
	if v := strings.TrimSpace(filter.ActionType); v != "" {
		clauses = append(clauses, "action_type = ?")
		args = append(args, v)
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
	if err := s.db().QueryRowContext(ctx, `SELECT COUNT(1) FROM platform_quota_batches `+whereSQL, args...).Scan(&total); err != nil {
		return nil, err
	}
	offset := (page - 1) * pageSize
	queryArgs := append(append([]any(nil), args...), pageSize, offset)
	rows, err := s.db().QueryContext(ctx, `
SELECT `+platformQuotaBatchSelectCols+`
FROM platform_quota_batches
`+whereSQL+`
ORDER BY id DESC
LIMIT ? OFFSET ?
`, queryArgs...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	items := make([]models.PlatformQuotaBatch, 0)
	for rows.Next() {
		item, err := scanPlatformQuotaBatch(rows)
		if err != nil {
			return nil, err
		}
		items = append(items, item)
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	return &PlatformQuotaBatchesPage{
		Items:    items,
		Total:    total,
		Page:     page,
		PageSize: pageSize,
		Pages:    calcTotalPages(total, pageSize),
	}, nil
}

func (s *Service) GetPlatformQuotaBatch(ctx context.Context, batchID int64) (*models.PlatformQuotaBatch, error) {
	if s.db() == nil {
		return nil, errors.New("database not configured")
	}
	if batchID <= 0 {
		return nil, ErrBadRequest
	}
	row := s.db().QueryRowContext(ctx, `
SELECT `+platformQuotaBatchSelectCols+`
FROM platform_quota_batches
WHERE id = ?
`, batchID)
	item, err := scanPlatformQuotaBatch(row)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, ErrNotFound
	}
	if err != nil {
		return nil, err
	}
	return &item, nil
}

func (s *Service) ListPlatformQuotaBatchDetails(ctx context.Context, batchID int64) ([]models.PlatformQuotaBatchDetail, error) {
	if s.db() == nil {
		return nil, errors.New("database not configured")
	}
	if _, err := s.GetPlatformQuotaBatch(ctx, batchID); err != nil {
		return nil, err
	}
	rows, err := s.db().QueryContext(ctx, `
SELECT id, batch_id, detail_key, upstream_user_id, email, username, status,
       before_quotas_json, after_quotas_json, result_detail_json, error_message, created_at
FROM platform_quota_batch_details
WHERE batch_id = ?
ORDER BY id ASC
`, batchID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	items := make([]models.PlatformQuotaBatchDetail, 0)
	for rows.Next() {
		var item models.PlatformQuotaBatchDetail
		var createdAtRaw string
		if err := rows.Scan(
			&item.ID,
			&item.BatchID,
			&item.DetailKey,
			&item.UpstreamUserID,
			&item.Email,
			&item.Username,
			&item.Status,
			&item.BeforeQuotasJSON,
			&item.AfterQuotasJSON,
			&item.ResultDetailJSON,
			&item.ErrorMessage,
			&createdAtRaw,
		); err != nil {
			return nil, err
		}
		if item.CreatedAt, err = parseNonNullTime(createdAtRaw); err != nil {
			return nil, err
		}
		items = append(items, item)
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	return items, nil
}

func (s *Service) insertPlatformQuotaBatchDetail(ctx context.Context, d models.PlatformQuotaBatchDetail) error {
	_, err := s.db().ExecContext(ctx, `
INSERT INTO platform_quota_batch_details (
  batch_id, detail_key, upstream_user_id, email, username, status,
  before_quotas_json, after_quotas_json, result_detail_json, error_message, created_at
) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)
`,
		d.BatchID, d.DetailKey, d.UpstreamUserID, d.Email, d.Username, d.Status,
		d.BeforeQuotasJSON, d.AfterQuotasJSON, d.ResultDetailJSON, d.ErrorMessage, formatTime(d.CreatedAt),
	)
	return err
}

func scanPlatformQuotaBatch(scanner interface{ Scan(...any) error }) (models.PlatformQuotaBatch, error) {
	var item models.PlatformQuotaBatch
	var fillMissingInt int
	var createdAtRaw string
	var completedAtRaw sql.NullString
	err := scanner.Scan(
		&item.ID,
		&item.BatchKey,
		&item.ClientRequestID,
		&item.RequestDigest,
		&item.ClientIP,
		&item.TriggerType,
		&fillMissingInt,
		&item.ActionType,
		&item.RequestJSON,
		&item.OperatorUpstreamUserID,
		&item.OperatorEmail,
		&item.Status,
		&item.TotalUsers,
		&item.MatchedUsers,
		&item.SucceededUsers,
		&item.FailedUsers,
		&item.SkippedUsers,
		&item.ErrorMessage,
		&createdAtRaw,
		&completedAtRaw,
	)
	if err != nil {
		return item, err
	}
	item.FillMissing = fillMissingInt != 0
	if item.CreatedAt, err = parseNonNullTime(createdAtRaw); err != nil {
		return item, err
	}
	if item.CompletedAt, err = scanMaybeTime(completedAtRaw); err != nil {
		return item, err
	}
	return item, nil
}
