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

type PlatformLimitDimension struct {
	Op    string   `json:"op"`
	Value *float64 `json:"value,omitempty"`
}

type PlatformQuotaPatch struct {
	Platform string                 `json:"platform"`
	Daily    PlatformLimitDimension `json:"daily"`
	Weekly   PlatformLimitDimension `json:"weekly"`
	Monthly  PlatformLimitDimension `json:"monthly"`
}

type BatchSetPlatformQuotasInput struct {
	Patches         []PlatformQuotaPatch `json:"patches"`
	TargetScope     string               `json:"target_scope"`
	ExcludeAdmin    bool                 `json:"exclude_admin"`
	ExcludeDisabled bool                 `json:"exclude_disabled"`
	SelectedUserIDs []int64              `json:"selected_user_ids"`
	ExcludedUserIDs []int64              `json:"excluded_user_ids"`
}

type BatchResetPlatformQuotasInput struct {
	Platforms       []string `json:"platforms"`
	TargetScope     string   `json:"target_scope"`
	ExcludeAdmin    bool     `json:"exclude_admin"`
	ExcludeDisabled bool     `json:"exclude_disabled"`
	SelectedUserIDs []int64  `json:"selected_user_ids"`
	ExcludedUserIDs []int64  `json:"excluded_user_ids"`
}

type PlatformQuotaBatchesFilter struct {
	ActionType string
	Status     string
	Page       int
	PageSize   int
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

func (s *Service) RunBatchSetPlatformQuotas(ctx context.Context, operator *SessionUser, input BatchSetPlatformQuotasInput) (*models.PlatformQuotaBatch, error) {
	if err := s.requireUpstreamClient(); err != nil {
		return nil, err
	}
	if s.db() == nil {
		return nil, errors.New("database not configured")
	}
	if operator == nil || !operator.IsAdmin {
		return nil, ErrForbidden
	}
	patches, err := normalizeAndValidateQuotaPatches(input.Patches)
	if err != nil {
		return nil, err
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

	reqJSON := marshalJSON(map[string]any{
		"patches": patches,
		"target":  targetCfg,
	})
	return s.runPlatformQuotaBatch(ctx, operator, models.QuotaActionSetLimits, reqJSON, targetCfg, func(user sub2api.User, batchKey string) models.PlatformQuotaBatchDetail {
		return s.applyPlatformQuotaPatchesForUser(ctx, batchKey, user, patches)
	}, func(b *models.PlatformQuotaBatch) string {
		platforms := make([]string, 0, len(patches))
		for _, p := range patches {
			platforms = append(platforms, p.Platform)
		}
		return fmt.Sprintf("批量设置平台限额（%s）：匹配%d人，成功%d，失败%d", strings.Join(platforms, ","), b.MatchedUsers, b.SucceededUsers, b.FailedUsers)
	})
}

func (s *Service) RunBatchResetPlatformQuotas(ctx context.Context, operator *SessionUser, input BatchResetPlatformQuotasInput) (*models.PlatformQuotaBatch, error) {
	if err := s.requireUpstreamClient(); err != nil {
		return nil, err
	}
	if s.db() == nil {
		return nil, errors.New("database not configured")
	}
	if operator == nil || !operator.IsAdmin {
		return nil, ErrForbidden
	}
	platforms, err := normalizeAndValidateQuotaPlatforms(input.Platforms)
	if err != nil {
		return nil, err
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

	reqJSON := marshalJSON(map[string]any{
		"platforms": platforms,
		"target":    targetCfg,
	})
	return s.runPlatformQuotaBatch(ctx, operator, models.QuotaActionResetWindows, reqJSON, targetCfg, func(user sub2api.User, batchKey string) models.PlatformQuotaBatchDetail {
		return s.resetPlatformQuotasForBatchUser(ctx, batchKey, user, platforms)
	}, func(b *models.PlatformQuotaBatch) string {
		scopeLabel := "全部已配置平台"
		if len(platforms) > 0 {
			scopeLabel = strings.Join(platforms, ",")
		}
		return fmt.Sprintf("批量重置平台限额（%s）：匹配%d人，成功%d，跳过%d，失败%d", scopeLabel, b.MatchedUsers, b.SucceededUsers, b.SkippedUsers, b.FailedUsers)
	})
}

func (s *Service) runPlatformQuotaBatch(
	ctx context.Context,
	operator *SessionUser,
	actionType string,
	reqJSON string,
	targetCfg TargetUserConfig,
	perUser func(user sub2api.User, batchKey string) models.PlatformQuotaBatchDetail,
	summaryFn func(b *models.PlatformQuotaBatch) string,
) (*models.PlatformQuotaBatch, error) {
	token, err := newRandomToken(10)
	if err != nil {
		return nil, err
	}
	now := s.now()
	batchKey := fmt.Sprintf("pq-%s-%s", actionType, token)
	res, err := s.db().ExecContext(ctx, `
INSERT INTO platform_quota_batches (
  batch_key, action_type, request_json, operator_upstream_user_id, operator_email, status, created_at
) VALUES (?, ?, ?, ?, ?, ?, ?)
`, batchKey, actionType, reqJSON, operator.User.ID, actorEmailOrUsername(operator), models.BalanceRunStatusRunning, formatTime(now))
	if err != nil {
		return nil, err
	}
	batchID, err := res.LastInsertId()
	if err != nil {
		return nil, err
	}

	users, err := s.upstream.ListUsersAll(ctx)
	persistCtx := context.WithoutCancel(ctx)
	if err != nil {
		completedAt := s.now()
		_, _ = s.db().ExecContext(persistCtx, `
UPDATE platform_quota_batches
SET status = ?, error_message = ?, completed_at = ?
WHERE id = ?
`, models.BalanceRunStatusFailed, err.Error(), formatTime(completedAt), batchID)
		s.recordAuditBestEffort(persistCtx, BalanceMgmtAuditInput{
			Category:     models.AuditCategoryPlatformQuota,
			Action:       actionType,
			ActorType:    models.AuditActorAdmin,
			ActorID:      operator.User.ID,
			ActorLabel:   actorEmailOrUsername(operator),
			TargetType:   "platform_quota_batch",
			TargetID:     strconv.FormatInt(batchID, 10),
			TargetLabel:  batchKey,
			Summary:      fmt.Sprintf("平台限额批量任务(%s)拉取用户列表失败", actionType),
			Status:       models.AuditStatusFailed,
			ErrorMessage: err.Error(),
		})
		return s.GetPlatformQuotaBatch(persistCtx, batchID)
	}

	matched := s.filterTargetUsers(users, targetCfg)
	totalUsers := countActiveNonDeletedUsers(users)
	matchedUsers := len(matched)

	var succeeded, failed, skipped int
	for _, user := range matched {
		detail := perUser(user, batchKey)
		detail.BatchID = batchID
		if err := s.insertPlatformQuotaBatchDetail(persistCtx, detail); err != nil {
			return nil, err
		}
		switch detail.Status {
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
	completedAt := s.now()
	if _, err := s.db().ExecContext(persistCtx, `
UPDATE platform_quota_batches
SET total_users = ?, matched_users = ?, succeeded_users = ?, failed_users = ?, skipped_users = ?, status = ?, completed_at = ?
WHERE id = ?
`, totalUsers, matchedUsers, succeeded, failed, skipped, status, formatTime(completedAt), batchID); err != nil {
		return nil, err
	}

	batch, err := s.GetPlatformQuotaBatch(persistCtx, batchID)
	if err != nil {
		return nil, err
	}
	s.recordAuditBestEffort(persistCtx, BalanceMgmtAuditInput{
		Category:     models.AuditCategoryPlatformQuota,
		Action:       actionType,
		ActorType:    models.AuditActorAdmin,
		ActorID:      operator.User.ID,
		ActorLabel:   actorEmailOrUsername(operator),
		TargetType:   "platform_quota_batch",
		TargetID:     strconv.FormatInt(batch.ID, 10),
		TargetLabel:  batch.BatchKey,
		Summary:      summaryFn(batch),
		AfterJSON:    reqJSON,
		Status:       auditStatus,
		MetadataJSON: marshalJSON(map[string]any{"succeeded": succeeded, "failed": failed, "skipped": skipped}),
	})
	return batch, nil
}

func (s *Service) applyPlatformQuotaPatchesForUser(ctx context.Context, batchKey string, user sub2api.User, patches []PlatformQuotaPatch) models.PlatformQuotaBatchDetail {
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

	merged := mergePlatformQuotas(existing, patches)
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
	patchByPlatform := make(map[string]PlatformQuotaPatch, len(patches))
	patchOrder := make([]string, 0, len(patches))
	for _, p := range patches {
		patchByPlatform[p.Platform] = p
		patchOrder = append(patchOrder, p.Platform)
	}

	out := make([]sub2api.PlatformQuotaInput, 0, len(existing)+len(patches))
	seen := make(map[string]struct{}, len(existing)+len(patches))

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
			merged.DailyLimitUSD = applyDimensionPatch(merged.DailyLimitUSD, patch.Daily)
			merged.WeeklyLimitUSD = applyDimensionPatch(merged.WeeklyLimitUSD, patch.Weekly)
			merged.MonthlyLimitUSD = applyDimensionPatch(merged.MonthlyLimitUSD, patch.Monthly)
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
		merged := sub2api.PlatformQuotaInput{
			Platform:        p,
			DailyLimitUSD:   applyDimensionPatch(nil, patch.Daily),
			WeeklyLimitUSD:  applyDimensionPatch(nil, patch.Weekly),
			MonthlyLimitUSD: applyDimensionPatch(nil, patch.Monthly),
		}
		if merged.DailyLimitUSD != nil || merged.WeeklyLimitUSD != nil || merged.MonthlyLimitUSD != nil {
			out = append(out, merged)
		}
	}

	return out
}

func applyDimensionPatch(prev *float64, dim PlatformLimitDimension) *float64 {
	switch dim.Op {
	case models.QuotaOpSet:
		return copyFloatPtr(dim.Value)
	case models.QuotaOpClear:
		return nil
	default:
		return copyFloatPtr(prev)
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
SELECT id, batch_key, action_type, request_json, operator_upstream_user_id, operator_email,
       status, total_users, matched_users, succeeded_users, failed_users, skipped_users,
       error_message, created_at, completed_at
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
SELECT id, batch_key, action_type, request_json, operator_upstream_user_id, operator_email,
       status, total_users, matched_users, succeeded_users, failed_users, skipped_users,
       error_message, created_at, completed_at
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
	var createdAtRaw string
	var completedAtRaw sql.NullString
	err := scanner.Scan(
		&item.ID,
		&item.BatchKey,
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
	if item.CreatedAt, err = parseNonNullTime(createdAtRaw); err != nil {
		return item, err
	}
	if item.CompletedAt, err = scanMaybeTime(completedAtRaw); err != nil {
		return item, err
	}
	return item, nil
}
