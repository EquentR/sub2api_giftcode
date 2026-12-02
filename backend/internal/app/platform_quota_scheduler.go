package app

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"log"
	"strings"
	"time"

	"sub2api-giftcode/backend/internal/models"
	"sub2api-giftcode/backend/internal/sub2api"
)

const platformQuotaScheduleRuleID int64 = 1

type PlatformQuotaScheduleRuleInput struct {
	Enabled         bool                 `json:"enabled"`
	Patches         []PlatformQuotaPatch `json:"patches"`
	TargetScope     string               `json:"target_scope"`
	ExcludeAdmin    bool                 `json:"exclude_admin"`
	ExcludeDisabled bool                 `json:"exclude_disabled"`
	SelectedUserIDs []int64              `json:"selected_user_ids"`
	ExcludedUserIDs []int64              `json:"excluded_user_ids"`
	IntervalHours   int                  `json:"interval_hours"`
	Timezone        string               `json:"timezone"`
}

func (s *Service) wakeQuotaScheduler() {
	if s == nil || s.quotaScheduleWake == nil {
		return
	}
	select {
	case s.quotaScheduleWake <- struct{}{}:
	default:
	}
}

func defaultPlatformQuotaScheduleRule() *models.PlatformQuotaScheduleRule {
	return &models.PlatformQuotaScheduleRule{
		ID:              platformQuotaScheduleRuleID,
		Enabled:         false,
		Patches:         []PlatformQuotaPatch{},
		TargetScope:     models.TargetScopeAll,
		ExcludeAdmin:    true,
		ExcludeDisabled: true,
		SelectedUserIDs: []int64{},
		ExcludedUserIDs: []int64{},
		IntervalHours:   1,
		Timezone:        "Asia/Shanghai",
	}
}

func (s *Service) GetPlatformQuotaScheduleRule(ctx context.Context) (*models.PlatformQuotaScheduleRule, error) {
	if s == nil || s.db() == nil {
		return nil, errors.New("database not configured")
	}
	row := s.db().QueryRowContext(ctx, `
SELECT id, enabled, patches_json, target_scope, exclude_admin, exclude_disabled,
       selected_user_ids_json, excluded_user_ids_json, interval_hours, timezone,
       next_run_at, last_run_at, last_run_status, last_run_summary,
       updated_by_upstream_user_id, created_at, updated_at
FROM platform_quota_schedule_rules
WHERE id = ?
`, platformQuotaScheduleRuleID)
	rule, err := scanPlatformQuotaScheduleRule(row)
	if errors.Is(err, sql.ErrNoRows) {
		return defaultPlatformQuotaScheduleRule(), nil
	}
	if err != nil {
		return nil, err
	}
	return &rule, nil
}

func (s *Service) SavePlatformQuotaScheduleRule(ctx context.Context, operator *SessionUser, input PlatformQuotaScheduleRuleInput) (*models.PlatformQuotaScheduleRule, error) {
	if s == nil || s.db() == nil {
		return nil, errors.New("database not configured")
	}
	if operator == nil || !operator.IsAdmin {
		return nil, ErrForbidden
	}

	normalized, loc, err := normalizeAndValidateQuotaScheduleInput(input)
	if err != nil {
		return nil, err
	}

	now := s.now()
	var nextRunRaw any = nil
	if normalized.Enabled {
		nextAt := nextHourlyMaintenanceOccurrence(now, loc, normalized.IntervalHours)
		nextRunRaw = formatTime(nextAt)
	}

	beforeRule, _ := s.GetPlatformQuotaScheduleRule(ctx)
	nowStr := formatTime(now)
	if _, err := s.db().ExecContext(ctx, `
INSERT INTO platform_quota_schedule_rules (
  id, enabled, patches_json, target_scope, exclude_admin, exclude_disabled,
  selected_user_ids_json, excluded_user_ids_json, interval_hours, timezone,
  next_run_at, updated_by_upstream_user_id, created_at, updated_at
) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)
ON CONFLICT(id) DO UPDATE SET
  enabled = excluded.enabled,
  patches_json = excluded.patches_json,
  target_scope = excluded.target_scope,
  exclude_admin = excluded.exclude_admin,
  exclude_disabled = excluded.exclude_disabled,
  selected_user_ids_json = excluded.selected_user_ids_json,
  excluded_user_ids_json = excluded.excluded_user_ids_json,
  interval_hours = excluded.interval_hours,
  timezone = excluded.timezone,
  next_run_at = excluded.next_run_at,
  updated_by_upstream_user_id = excluded.updated_by_upstream_user_id,
  updated_at = excluded.updated_at
`,
		platformQuotaScheduleRuleID,
		boolToInt(normalized.Enabled),
		marshalJSON(normalized.Patches),
		normalized.TargetScope,
		boolToInt(normalized.ExcludeAdmin),
		boolToInt(normalized.ExcludeDisabled),
		marshalJSON(normalized.SelectedUserIDs),
		marshalJSON(normalized.ExcludedUserIDs),
		normalized.IntervalHours,
		normalized.Timezone,
		nextRunRaw,
		operator.User.ID,
		nowStr,
		nowStr,
	); err != nil {
		return nil, err
	}

	saved, err := s.GetPlatformQuotaScheduleRule(ctx)
	if err != nil {
		return nil, err
	}

	stateLabel := "停用"
	if saved.Enabled {
		stateLabel = "启用"
	}
	s.recordAuditBestEffort(ctx, BalanceMgmtAuditInput{
		Category:    models.AuditCategoryPlatformQuota,
		Action:      "save_schedule_rule",
		ActorType:   models.AuditActorAdmin,
		ActorID:     operator.User.ID,
		ActorLabel:  actorEmailOrUsername(operator),
		TargetType:  "platform_quota_schedule_rule",
		TargetID:    "1",
		TargetLabel: "平台限额定时补全维护",
		Summary:     fmt.Sprintf("保存平台限额定时补全配置：%s，每 %d 小时巡检一次（%s）", stateLabel, saved.IntervalHours, saved.Timezone),
		BeforeJSON:  marshalJSON(beforeRule),
		AfterJSON:   marshalJSON(saved),
		Status:      models.AuditStatusSuccess,
	})

	s.wakeQuotaScheduler()
	return saved, nil
}

func (s *Service) RunPlatformQuotaScheduleRuleNow(ctx context.Context, operator *SessionUser, rawClientRequestID string) (*models.PlatformQuotaBatch, error) {
	if err := s.validateQuotaOperatorAndDB(operator); err != nil {
		return nil, err
	}
	rule, err := s.GetPlatformQuotaScheduleRule(ctx)
	if err != nil {
		return nil, err
	}
	patches, err := normalizeAndValidateQuotaBackfillPatches(rule.Patches, true)
	if err != nil {
		return nil, withStableReason(ErrBadRequest, "please save platform quota maintenance rules with at least one set amount before running")
	}
	targetCfg := TargetUserConfig{
		TargetScope:     rule.TargetScope,
		ExcludeAdmin:    rule.ExcludeAdmin,
		ExcludeDisabled: rule.ExcludeDisabled,
		SelectedUserIDs: rule.SelectedUserIDs,
		ExcludedUserIDs: rule.ExcludedUserIDs,
	}
	clientReqID, err := normalizeClientRequestID(rawClientRequestID)
	if err != nil {
		return nil, err
	}
	normalizedTarget, err := normalizeAndValidateTargetConfig(targetCfg)
	if err != nil {
		return nil, err
	}
	payload := storedQuotaBatchRequest{
		Patches:     patches,
		FillMissing: true,
		Target:      normalizedTarget,
	}
	reqJSON := marshalJSON(payload)
	digest := hashToken(marshalJSON(map[string]any{
		"action_type":  models.QuotaActionSetLimits,
		"trigger_type": models.QuotaBatchTriggerManual,
		"fill_missing": true,
		"request":      payload,
	}))
	batch, _, err := s.enqueuePlatformQuotaBatch(ctx, operator, models.QuotaActionSetLimits, models.QuotaBatchTriggerManual, true, clientReqID, digest, reqJSON, false)
	if err != nil {
		return nil, err
	}
	return batch, nil
}

func (s *Service) RunPlatformQuotaScheduleLoop(ctx context.Context) {
	if s == nil || s.db() == nil {
		return
	}
	for {
		if ctx.Err() != nil {
			return
		}
		err := s.EnqueueDuePlatformQuotaSchedule(ctx)
		if err != nil && !errors.Is(err, context.Canceled) {
			log.Printf("reconcile platform quota maintenance schedule failed: %v", err)
		}
		wait := s.nextQuotaScheduleWait(ctx, err != nil)
		timer := time.NewTimer(wait)
		select {
		case <-ctx.Done():
			timer.Stop()
			return
		case <-s.quotaScheduleWake:
			timer.Stop()
		case <-timer.C:
		}
	}
}

func (s *Service) nextQuotaScheduleWait(ctx context.Context, backoff bool) time.Duration {
	const defaultWait = 30 * time.Second
	const maxWait = 1 * time.Minute
	rule, err := s.GetPlatformQuotaScheduleRule(ctx)
	if err != nil {
		return defaultWait
	}
	if !rule.Enabled || rule.NextRunAt == nil {
		return maxWait
	}
	d := rule.NextRunAt.Sub(s.now())
	if d <= 0 {
		if backoff {
			return 5 * time.Second
		}
		return 100 * time.Millisecond
	}
	if d > maxWait {
		return maxWait
	}
	return d
}

func (s *Service) EnqueueDuePlatformQuotaSchedule(ctx context.Context) error {
	if s == nil || s.db() == nil {
		return errors.New("database not configured")
	}
	s.quotaScheduleMu.Lock()
	defer s.quotaScheduleMu.Unlock()

	rule, err := s.GetPlatformQuotaScheduleRule(ctx)
	if err != nil {
		return err
	}
	if !rule.Enabled || rule.NextRunAt == nil {
		return nil
	}
	now := s.now()
	slot := rule.NextRunAt.UTC().Truncate(time.Second)
	if slot.After(now) {
		return nil
	}

	patches, err := normalizeAndValidateQuotaBackfillPatches(rule.Patches, true)
	if err != nil {
		return err
	}
	targetCfg, err := normalizeAndValidateTargetConfig(TargetUserConfig{
		TargetScope:     rule.TargetScope,
		ExcludeAdmin:    rule.ExcludeAdmin,
		ExcludeDisabled: rule.ExcludeDisabled,
		SelectedUserIDs: rule.SelectedUserIDs,
		ExcludedUserIDs: rule.ExcludedUserIDs,
	})
	if err != nil {
		return err
	}

	intervalHours := rule.IntervalHours
	if intervalHours <= 0 {
		intervalHours = 1
	}
	nextRun := advanceHourlyMaintenanceSlot(slot, now, intervalHours)
	batchKey := fmt.Sprintf("pq-sched-slot-%d", slot.Unix())
	payload := storedQuotaBatchRequest{
		Patches:     patches,
		FillMissing: true,
		Target:      targetCfg,
	}
	reqJSON := marshalJSON(payload)
	digest := hashToken(reqJSON)

	tx, err := s.db().BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback() }()

	updRes, err := tx.ExecContext(ctx, `
UPDATE platform_quota_schedule_rules
SET next_run_at = ?, updated_at = ?
WHERE id = ? AND enabled = 1 AND next_run_at = ?
`, formatTime(nextRun), formatTime(now), platformQuotaScheduleRuleID, formatTime(*rule.NextRunAt))
	if err != nil {
		return err
	}
	claimed, _ := updRes.RowsAffected()
	if claimed == 0 {
		return nil
	}

	var activeSchedCount int
	if err := tx.QueryRowContext(ctx, `
SELECT COUNT(1) FROM platform_quota_batches
WHERE status IN (?, ?) AND trigger_type = ?
`, models.BalanceRunStatusPending, models.BalanceRunStatusRunning, models.QuotaBatchTriggerScheduled).Scan(&activeSchedCount); err != nil {
		return err
	}
	if activeSchedCount > 0 {
		return tx.Commit()
	}

	res, err := tx.ExecContext(ctx, `
INSERT OR IGNORE INTO platform_quota_batches (
  batch_key, client_request_id, request_digest, client_ip, trigger_type, fill_missing, action_type, request_json,
  operator_upstream_user_id, operator_email, status, created_at
) VALUES (?, '', ?, '', ?, 1, ?, ?, 0, 'scheduler', ?, ?)
`, batchKey, digest, models.QuotaBatchTriggerScheduled, models.QuotaActionSetLimits, reqJSON, models.BalanceRunStatusPending, formatTime(now))
	if err != nil {
		return err
	}
	inserted, _ := res.RowsAffected()
	if err := tx.Commit(); err != nil {
		return err
	}
	if inserted > 0 {
		s.WakePlatformQuotaWorker()
	}
	return nil
}

func (s *Service) updatePlatformQuotaScheduleLastRunTx(ctx context.Context, tx interface {
	ExecContext(ctx context.Context, query string, args ...any) (sql.Result, error)
}, now time.Time, status, summary string) error {
	_, err := tx.ExecContext(ctx, `
UPDATE platform_quota_schedule_rules
SET last_run_at = ?, last_run_status = ?, last_run_summary = ?, updated_at = ?
WHERE id = ?
`, formatTime(now), status, summary, formatTime(now), platformQuotaScheduleRuleID)
	return err
}

func normalizeAndValidateQuotaScheduleInput(input PlatformQuotaScheduleRuleInput) (PlatformQuotaScheduleRuleInput, *time.Location, error) {
	out := input
	out.Timezone = strings.TrimSpace(input.Timezone)
	if out.Timezone == "" {
		out.Timezone = "Asia/Shanghai"
	}
	if strings.EqualFold(out.Timezone, "Local") {
		return out, nil, withStableReason(ErrBadRequest, "timezone cannot be Local")
	}
	loc, err := time.LoadLocation(out.Timezone)
	if err != nil {
		return out, nil, withStableReason(ErrBadRequest, fmt.Sprintf("invalid timezone: %s", out.Timezone))
	}

	if out.IntervalHours == 0 {
		out.IntervalHours = 1
	}
	if out.IntervalHours < 1 || out.IntervalHours > 168 {
		return out, nil, withStableReason(ErrBadRequest, "interval_hours must be between 1 and 168")
	}

	targetCfg, err := normalizeAndValidateTargetConfig(TargetUserConfig{
		TargetScope:     input.TargetScope,
		ExcludeAdmin:    input.ExcludeAdmin,
		ExcludeDisabled: input.ExcludeDisabled,
		SelectedUserIDs: input.SelectedUserIDs,
		ExcludedUserIDs: input.ExcludedUserIDs,
	})
	if err != nil {
		return out, nil, err
	}
	out.TargetScope = targetCfg.TargetScope
	out.ExcludeAdmin = targetCfg.ExcludeAdmin
	out.ExcludeDisabled = targetCfg.ExcludeDisabled
	out.SelectedUserIDs = targetCfg.SelectedUserIDs
	out.ExcludedUserIDs = targetCfg.ExcludedUserIDs

	patches, err := normalizeAndValidateQuotaBackfillPatches(input.Patches, input.Enabled)
	if err != nil {
		return out, nil, err
	}
	out.Patches = patches
	return out, loc, nil
}

func normalizeAndValidateQuotaBackfillPatches(patches []PlatformQuotaPatch, requireSet bool) ([]PlatformQuotaPatch, error) {
	if len(patches) == 0 {
		if requireSet {
			return nil, withStableReason(ErrBadRequest, "patches cannot be empty when maintenance is enabled")
		}
		return []PlatformQuotaPatch{}, nil
	}
	seen := make(map[string]struct{}, len(patches))
	out := make([]PlatformQuotaPatch, 0, len(patches))
	hasSet := false

	for _, patch := range patches {
		p := sub2api.NormalizeQuotaPlatform(patch.Platform)
		if !sub2api.IsAllowedQuotaPlatform(p) {
			return nil, withStableReason(ErrBadRequest, fmt.Sprintf("unsupported platform: %s", patch.Platform))
		}
		if _, dup := seen[p]; dup {
			return nil, withStableReason(ErrBadRequest, fmt.Sprintf("duplicate platform in patches: %s", p))
		}
		seen[p] = struct{}{}

		d, setD, err := normalizeAndValidateBackfillDimension("daily", patch.Daily)
		if err != nil {
			return nil, err
		}
		w, setW, err := normalizeAndValidateBackfillDimension("weekly", patch.Weekly)
		if err != nil {
			return nil, err
		}
		m, setM, err := normalizeAndValidateBackfillDimension("monthly", patch.Monthly)
		if err != nil {
			return nil, err
		}
		if setD || setW || setM {
			hasSet = true
		}
		out = append(out, PlatformQuotaPatch{
			Platform: p,
			Daily:    d,
			Weekly:   w,
			Monthly:  m,
		})
	}
	if requireSet && !hasSet {
		return nil, withStableReason(ErrBadRequest, "at least one quota dimension set value is required when maintenance is enabled")
	}
	return out, nil
}

func normalizeAndValidateBackfillDimension(name string, dim PlatformLimitDimension) (PlatformLimitDimension, bool, error) {
	op := strings.ToLower(strings.TrimSpace(dim.Op))
	if op == "" {
		op = models.QuotaOpUnchanged
	}
	if op == models.QuotaOpClear {
		return dim, false, withStableReason(ErrBadRequest, fmt.Sprintf("%s limit maintenance only supports set or unchanged operations", name))
	}
	return normalizeAndValidateDimension(name, dim)
}

func nextHourlyMaintenanceOccurrence(afterUTC time.Time, loc *time.Location, intervalHours int) time.Time {
	if intervalHours <= 0 {
		intervalHours = 1
	}
	local := afterUTC.In(loc)
	topOfHour := time.Date(local.Year(), local.Month(), local.Day(), local.Hour(), 0, 0, 0, loc)
	step := time.Duration(intervalHours) * time.Hour
	candidate := topOfHour.Add(step)
	for !candidate.After(afterUTC) {
		candidate = candidate.Add(step)
	}
	return candidate.UTC()
}

func advanceHourlyMaintenanceSlot(slotUTC, nowUTC time.Time, intervalHours int) time.Time {
	if intervalHours <= 0 {
		intervalHours = 1
	}
	step := time.Duration(intervalHours) * time.Hour
	next := slotUTC.UTC().Truncate(time.Second).Add(step)
	for !next.After(nowUTC) {
		next = next.Add(step)
	}
	return next
}

func scanPlatformQuotaScheduleRule(scanner interface{ Scan(...any) error }) (models.PlatformQuotaScheduleRule, error) {
	var item models.PlatformQuotaScheduleRule
	var enabledInt int
	var excludeAdminInt int
	var excludeDisabledInt int
	var patchesJSON string
	var selectedJSON string
	var excludedJSON string
	var nextRunRaw sql.NullString
	var lastRunRaw sql.NullString
	var createdAtRaw string
	var updatedAtRaw string

	err := scanner.Scan(
		&item.ID,
		&enabledInt,
		&patchesJSON,
		&item.TargetScope,
		&excludeAdminInt,
		&excludeDisabledInt,
		&selectedJSON,
		&excludedJSON,
		&item.IntervalHours,
		&item.Timezone,
		&nextRunRaw,
		&lastRunRaw,
		&item.LastRunStatus,
		&item.LastRunSummary,
		&item.UpdatedByUpstreamUser,
		&createdAtRaw,
		&updatedAtRaw,
	)
	if err != nil {
		return item, err
	}
	item.Enabled = enabledInt != 0
	item.ExcludeAdmin = excludeAdminInt != 0
	item.ExcludeDisabled = excludeDisabledInt != 0
	if err := json.Unmarshal([]byte(patchesJSON), &item.Patches); err != nil {
		return item, err
	}
	if item.Patches == nil {
		item.Patches = []PlatformQuotaPatch{}
	}
	if item.SelectedUserIDs, err = decodeInt64SliceJSON(selectedJSON); err != nil {
		return item, err
	}
	if item.ExcludedUserIDs, err = decodeInt64SliceJSON(excludedJSON); err != nil {
		return item, err
	}
	if item.NextRunAt, err = scanMaybeTime(nextRunRaw); err != nil {
		return item, err
	}
	if item.LastRunAt, err = scanMaybeTime(lastRunRaw); err != nil {
		return item, err
	}
	createdAt, err := parseNonNullTime(createdAtRaw)
	if err != nil {
		return item, err
	}
	updatedAt, err := parseNonNullTime(updatedAtRaw)
	if err != nil {
		return item, err
	}
	item.CreatedAt = &createdAt
	item.UpdatedAt = &updatedAt
	return item, nil
}
