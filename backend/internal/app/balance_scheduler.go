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
	_ "time/tzdata"

	"github.com/robfig/cron/v3"

	"sub2api-giftcode/backend/internal/models"
	"sub2api-giftcode/backend/internal/sub2api"
)

const balanceScheduleMissedGrace = 5 * time.Minute

type BalanceSchedulePreviewInput struct {
	ScheduleType  string `json:"schedule_type"`
	Timezone      string `json:"timezone"`
	DayOfMonth    int    `json:"day_of_month"`
	Weekday       int    `json:"weekday"`
	IntervalValue int    `json:"interval_value"`
	TimeOfDay     string `json:"time_of_day"`
	AnchorDate    string `json:"anchor_date"`
	CronExpr      string `json:"cron_expr"`
}

type BalanceScheduleNextRunPreview struct {
	ScheduledAtUTC time.Time `json:"scheduled_at_utc"`
	FormattedLocal string    `json:"formatted_local"`
	Weekday        string    `json:"weekday"`
	Timezone       string    `json:"timezone"`
}

type BalanceScheduleRuleInput struct {
	Name                string   `json:"name"`
	Enabled             bool     `json:"enabled"`
	Mode                string   `json:"mode"`
	Amount              float64  `json:"amount"`
	Note                string   `json:"note"`
	ScheduleType        string   `json:"schedule_type"`
	Timezone            string   `json:"timezone"`
	DayOfMonth          int      `json:"day_of_month"`
	Weekday             int      `json:"weekday"`
	IntervalValue       int      `json:"interval_value"`
	TimeOfDay           string   `json:"time_of_day"`
	AnchorDate          string   `json:"anchor_date"`
	CronExpr            string   `json:"cron_expr"`
	TargetScope         string   `json:"target_scope"`
	ExcludeAdmin        bool     `json:"exclude_admin"`
	ExcludeDisabled     bool     `json:"exclude_disabled"`
	SelectedUserIDs     []int64  `json:"selected_user_ids"`
	ExcludedUserIDs     []int64  `json:"excluded_user_ids"`
	ResetPlatformQuotas bool     `json:"reset_platform_quotas"`
	ResetPlatforms      []string `json:"reset_platforms"`
}

type balanceScheduleSpec struct {
	ScheduleType  string
	Timezone      string
	DayOfMonth    int
	Weekday       int
	IntervalValue int
	TimeOfDay     string
	AnchorDate    string
	CronExpr      string
	hour          int
	minute        int
	second        int
	loc           *time.Location
	anchorParsed  time.Time
	cronSched     cron.Schedule
}

var chineseWeekdays = [...]string{"星期日", "星期一", "星期二", "星期三", "星期四", "星期五", "星期六"}

func (s *Service) PreviewBalanceScheduleNextRuns(input BalanceSchedulePreviewInput, count int) ([]BalanceScheduleNextRunPreview, error) {
	if count <= 0 || count > 20 {
		count = 5
	}
	spec, err := normalizeAndValidateScheduleSpec(balanceScheduleSpec{
		ScheduleType:  input.ScheduleType,
		Timezone:      input.Timezone,
		DayOfMonth:    input.DayOfMonth,
		Weekday:       input.Weekday,
		IntervalValue: input.IntervalValue,
		TimeOfDay:     input.TimeOfDay,
		AnchorDate:    input.AnchorDate,
		CronExpr:      input.CronExpr,
	}, s.now())
	if err != nil {
		return nil, err
	}

	out := make([]BalanceScheduleNextRunPreview, 0, count)
	cursor := s.now()
	for i := 0; i < count; i++ {
		next, err := nextScheduleOccurrence(spec, cursor)
		if err != nil {
			return nil, err
		}
		localTime := next.In(spec.loc)
		out = append(out, BalanceScheduleNextRunPreview{
			ScheduledAtUTC: next,
			FormattedLocal: localTime.Format("2006-01-02 15:04:05"),
			Weekday:        chineseWeekdays[localTime.Weekday()],
			Timezone:       spec.Timezone,
		})
		cursor = next
	}
	return out, nil
}

func (s *Service) ListBalanceScheduleRules(ctx context.Context) ([]models.BalanceScheduleRule, error) {
	if s.db() == nil {
		return nil, errors.New("database not configured")
	}
	rows, err := s.db().QueryContext(ctx, `
SELECT id, name, enabled, mode, amount, note,
       schedule_type, timezone, day_of_month, weekday, interval_value, time_of_day, anchor_date, cron_expr,
       target_scope, exclude_admin, exclude_disabled, selected_user_ids_json, excluded_user_ids_json,
       reset_platform_quotas, reset_platforms_json,
       next_run_at, last_run_at, last_run_status, created_by_upstream_user_id, created_at, updated_at
FROM balance_schedule_rules
ORDER BY id DESC
`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	rules := make([]models.BalanceScheduleRule, 0)
	for rows.Next() {
		rule, err := scanBalanceScheduleRule(rows)
		if err != nil {
			return nil, err
		}
		rules = append(rules, rule)
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	return rules, nil
}

func (s *Service) GetBalanceScheduleRule(ctx context.Context, ruleID int64) (*models.BalanceScheduleRule, error) {
	if s.db() == nil {
		return nil, errors.New("database not configured")
	}
	if ruleID <= 0 {
		return nil, ErrBadRequest
	}
	row := s.db().QueryRowContext(ctx, `
SELECT id, name, enabled, mode, amount, note,
       schedule_type, timezone, day_of_month, weekday, interval_value, time_of_day, anchor_date, cron_expr,
       target_scope, exclude_admin, exclude_disabled, selected_user_ids_json, excluded_user_ids_json,
       reset_platform_quotas, reset_platforms_json,
       next_run_at, last_run_at, last_run_status, created_by_upstream_user_id, created_at, updated_at
FROM balance_schedule_rules
WHERE id = ?
`, ruleID)
	rule, err := scanBalanceScheduleRule(row)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, ErrNotFound
	}
	if err != nil {
		return nil, err
	}
	return &rule, nil
}

func (s *Service) CreateBalanceScheduleRule(ctx context.Context, operator *SessionUser, input BalanceScheduleRuleInput) (*models.BalanceScheduleRule, error) {
	if s.db() == nil {
		return nil, errors.New("database not configured")
	}
	if operator == nil || !operator.IsAdmin {
		return nil, ErrForbidden
	}
	now := s.now()
	normalized, spec, err := normalizeAndValidateRuleInput(input, now)
	if err != nil {
		return nil, err
	}

	var nextRunAt *time.Time
	if normalized.Enabled {
		next, err := nextScheduleOccurrence(spec, now)
		if err != nil {
			return nil, err
		}
		nextRunAt = &next
	}

	res, err := s.db().ExecContext(ctx, `
INSERT INTO balance_schedule_rules (
  name, enabled, mode, amount, note,
  schedule_type, timezone, day_of_month, weekday, interval_value, time_of_day, anchor_date, cron_expr,
  target_scope, exclude_admin, exclude_disabled, selected_user_ids_json, excluded_user_ids_json,
  reset_platform_quotas, reset_platforms_json,
  next_run_at, last_run_at, last_run_status, created_by_upstream_user_id, created_at, updated_at
) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, NULL, '', ?, ?, ?)
`,
		normalized.Name,
		boolToInt(normalized.Enabled),
		normalized.Mode,
		normalized.Amount,
		normalized.Note,
		spec.ScheduleType,
		spec.Timezone,
		spec.DayOfMonth,
		spec.Weekday,
		spec.IntervalValue,
		spec.TimeOfDay,
		spec.AnchorDate,
		spec.CronExpr,
		normalized.TargetScope,
		boolToInt(normalized.ExcludeAdmin),
		boolToInt(normalized.ExcludeDisabled),
		marshalJSON(normalized.SelectedUserIDs),
		marshalJSON(normalized.ExcludedUserIDs),
		boolToInt(normalized.ResetPlatformQuotas),
		marshalJSON(normalized.ResetPlatforms),
		formatNullableTime(nextRunAt),
		operator.User.ID,
		formatTime(now),
		formatTime(now),
	)
	if err != nil {
		return nil, err
	}
	ruleID, err := res.LastInsertId()
	if err != nil {
		return nil, err
	}
	created, err := s.GetBalanceScheduleRule(ctx, ruleID)
	if err != nil {
		return nil, err
	}

	s.recordAuditBestEffort(ctx, BalanceMgmtAuditInput{
		Category:    models.AuditCategoryBalanceSchedule,
		Action:      "create_rule",
		ActorType:   models.AuditActorAdmin,
		ActorID:     operator.User.ID,
		ActorLabel:  actorEmailOrUsername(operator),
		TargetType:  "balance_schedule_rule",
		TargetID:    strconv.FormatInt(created.ID, 10),
		TargetLabel: created.Name,
		Summary:     fmt.Sprintf("创建余额定时规则「%s」（%s）", created.Name, created.Mode),
		AfterJSON:   marshalJSON(created),
		Status:      models.AuditStatusSuccess,
	})
	s.wakeBalanceScheduler()
	return created, nil
}

func (s *Service) UpdateBalanceScheduleRule(ctx context.Context, operator *SessionUser, ruleID int64, input BalanceScheduleRuleInput) (*models.BalanceScheduleRule, error) {
	if s.db() == nil {
		return nil, errors.New("database not configured")
	}
	if operator == nil || !operator.IsAdmin {
		return nil, ErrForbidden
	}
	existing, err := s.GetBalanceScheduleRule(ctx, ruleID)
	if err != nil {
		return nil, err
	}

	now := s.now()
	normalized, spec, err := normalizeAndValidateRuleInput(input, now)
	if err != nil {
		return nil, err
	}

	var nextRunAt *time.Time
	if normalized.Enabled {
		next, err := nextScheduleOccurrence(spec, now)
		if err != nil {
			return nil, err
		}
		nextRunAt = &next
	}

	if _, err := s.db().ExecContext(ctx, `
UPDATE balance_schedule_rules
SET name = ?, enabled = ?, mode = ?, amount = ?, note = ?,
    schedule_type = ?, timezone = ?, day_of_month = ?, weekday = ?, interval_value = ?,
    time_of_day = ?, anchor_date = ?, cron_expr = ?,
    target_scope = ?, exclude_admin = ?, exclude_disabled = ?,
    selected_user_ids_json = ?, excluded_user_ids_json = ?,
    reset_platform_quotas = ?, reset_platforms_json = ?,
    next_run_at = ?, updated_at = ?
WHERE id = ?
`,
		normalized.Name,
		boolToInt(normalized.Enabled),
		normalized.Mode,
		normalized.Amount,
		normalized.Note,
		spec.ScheduleType,
		spec.Timezone,
		spec.DayOfMonth,
		spec.Weekday,
		spec.IntervalValue,
		spec.TimeOfDay,
		spec.AnchorDate,
		spec.CronExpr,
		normalized.TargetScope,
		boolToInt(normalized.ExcludeAdmin),
		boolToInt(normalized.ExcludeDisabled),
		marshalJSON(normalized.SelectedUserIDs),
		marshalJSON(normalized.ExcludedUserIDs),
		boolToInt(normalized.ResetPlatformQuotas),
		marshalJSON(normalized.ResetPlatforms),
		formatNullableTime(nextRunAt),
		formatTime(now),
		ruleID,
	); err != nil {
		return nil, err
	}

	updated, err := s.GetBalanceScheduleRule(ctx, ruleID)
	if err != nil {
		return nil, err
	}
	s.recordAuditBestEffort(ctx, BalanceMgmtAuditInput{
		Category:    models.AuditCategoryBalanceSchedule,
		Action:      "update_rule",
		ActorType:   models.AuditActorAdmin,
		ActorID:     operator.User.ID,
		ActorLabel:  actorEmailOrUsername(operator),
		TargetType:  "balance_schedule_rule",
		TargetID:    strconv.FormatInt(updated.ID, 10),
		TargetLabel: updated.Name,
		Summary:     fmt.Sprintf("更新余额定时规则「%s」", updated.Name),
		BeforeJSON:  marshalJSON(existing),
		AfterJSON:   marshalJSON(updated),
		Status:      models.AuditStatusSuccess,
	})
	s.wakeBalanceScheduler()
	return updated, nil
}

func (s *Service) ToggleBalanceScheduleRule(ctx context.Context, operator *SessionUser, ruleID int64, enabled bool) (*models.BalanceScheduleRule, error) {
	if s.db() == nil {
		return nil, errors.New("database not configured")
	}
	if operator == nil || !operator.IsAdmin {
		return nil, ErrForbidden
	}
	existing, err := s.GetBalanceScheduleRule(ctx, ruleID)
	if err != nil {
		return nil, err
	}

	now := s.now()
	var nextRunAt *time.Time
	if enabled {
		spec, err := specFromRule(*existing, now)
		if err != nil {
			return nil, err
		}
		next, err := nextScheduleOccurrence(spec, now)
		if err != nil {
			return nil, err
		}
		nextRunAt = &next
	}

	if _, err := s.db().ExecContext(ctx, `
UPDATE balance_schedule_rules
SET enabled = ?, next_run_at = ?, updated_at = ?
WHERE id = ?
`, boolToInt(enabled), formatNullableTime(nextRunAt), formatTime(now), ruleID); err != nil {
		return nil, err
	}

	updated, err := s.GetBalanceScheduleRule(ctx, ruleID)
	if err != nil {
		return nil, err
	}
	action := "disable_rule"
	if enabled {
		action = "enable_rule"
	}
	s.recordAuditBestEffort(ctx, BalanceMgmtAuditInput{
		Category:    models.AuditCategoryBalanceSchedule,
		Action:      action,
		ActorType:   models.AuditActorAdmin,
		ActorID:     operator.User.ID,
		ActorLabel:  actorEmailOrUsername(operator),
		TargetType:  "balance_schedule_rule",
		TargetID:    strconv.FormatInt(updated.ID, 10),
		TargetLabel: updated.Name,
		Summary:     fmt.Sprintf("%s余额定时规则「%s」", map[bool]string{true: "启用", false: "禁用"}[enabled], updated.Name),
		BeforeJSON:  marshalJSON(existing),
		AfterJSON:   marshalJSON(updated),
		Status:      models.AuditStatusSuccess,
	})
	s.wakeBalanceScheduler()
	return updated, nil
}

func (s *Service) DeleteBalanceScheduleRule(ctx context.Context, operator *SessionUser, ruleID int64) error {
	if s.db() == nil {
		return errors.New("database not configured")
	}
	if operator == nil || !operator.IsAdmin {
		return ErrForbidden
	}
	existing, err := s.GetBalanceScheduleRule(ctx, ruleID)
	if err != nil {
		return err
	}
	if _, err := s.db().ExecContext(ctx, `DELETE FROM balance_schedule_rules WHERE id = ?`, ruleID); err != nil {
		return err
	}
	s.recordAuditBestEffort(ctx, BalanceMgmtAuditInput{
		Category:    models.AuditCategoryBalanceSchedule,
		Action:      "delete_rule",
		ActorType:   models.AuditActorAdmin,
		ActorID:     operator.User.ID,
		ActorLabel:  actorEmailOrUsername(operator),
		TargetType:  "balance_schedule_rule",
		TargetID:    strconv.FormatInt(existing.ID, 10),
		TargetLabel: existing.Name,
		Summary:     fmt.Sprintf("删除余额定时规则「%s」", existing.Name),
		BeforeJSON:  marshalJSON(existing),
		Status:      models.AuditStatusSuccess,
	})
	s.wakeBalanceScheduler()
	return nil
}

func (s *Service) RunBalanceScheduleLoop(ctx context.Context) {
	if s == nil || s.db() == nil {
		return
	}
	for {
		if ctx.Err() != nil {
			return
		}
		err := s.EnqueueDueBalanceSchedules(ctx)
		if err != nil && !errors.Is(err, context.Canceled) {
			log.Printf("reconcile balance schedules failed: %v", err)
		}
		wait := s.nextBalanceScheduleWait(ctx, err != nil)
		timer := time.NewTimer(wait)
		select {
		case <-ctx.Done():
			timer.Stop()
			return
		case <-s.balanceScheduleWake:
			timer.Stop()
		case <-timer.C:
		}
	}
}

func (s *Service) nextBalanceScheduleWait(ctx context.Context, backoff bool) time.Duration {
	const defaultWait = 30 * time.Second
	const maxWait = 1 * time.Minute
	rules, err := s.ListBalanceScheduleRules(ctx)
	if err != nil {
		return defaultWait
	}
	now := s.now()
	var earliest *time.Time
	for _, rule := range rules {
		if !rule.Enabled || rule.NextRunAt == nil {
			continue
		}
		if earliest == nil || rule.NextRunAt.Before(*earliest) {
			t := *rule.NextRunAt
			earliest = &t
		}
	}
	if earliest == nil {
		return maxWait
	}
	d := earliest.Sub(now)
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

func (s *Service) wakeBalanceScheduler() {
	if s == nil || s.balanceScheduleWake == nil {
		return
	}
	select {
	case s.balanceScheduleWake <- struct{}{}:
	default:
	}
}

func (s *Service) ReconcileBalanceSchedules(ctx context.Context) error {
	if err := s.EnqueueDueBalanceSchedules(ctx); err != nil {
		return err
	}
	return s.ProcessPendingBalanceOperations(ctx)
}

func (s *Service) EnqueueDueBalanceSchedules(ctx context.Context) error {
	if s == nil || s.db() == nil {
		return errors.New("database not configured")
	}
	s.balanceScheduleMu.Lock()
	defer s.balanceScheduleMu.Unlock()

	rules, err := s.ListBalanceScheduleRules(ctx)
	if err != nil {
		return err
	}
	now := s.now()
	var errs []error
	for _, rule := range rules {
		if !rule.Enabled || rule.NextRunAt == nil {
			continue
		}
		slot := rule.NextRunAt.UTC().Truncate(time.Second)
		if slot.After(now) {
			continue
		}
		if err := s.reconcileDueBalanceScheduleRule(ctx, rule, slot, now); err != nil {
			errs = append(errs, fmt.Errorf("rule %d: %w", rule.ID, err))
		}
	}
	return errors.Join(errs...)
}

func (s *Service) reconcileDueBalanceScheduleRule(ctx context.Context, rule models.BalanceScheduleRule, slot, now time.Time) error {
	spec, err := specFromRule(rule, now)
	if err != nil {
		return err
	}
	nextRun, err := nextScheduleOccurrence(spec, now)
	if err != nil {
		return err
	}
	runKey := fmt.Sprintf("rule-%d-slot-%d", rule.ID, slot.Unix())
	targetConfigJSON := marshalJSON(map[string]any{
		"target_scope":      rule.TargetScope,
		"exclude_admin":     rule.ExcludeAdmin,
		"exclude_disabled":  rule.ExcludeDisabled,
		"selected_user_ids": rule.SelectedUserIDs,
		"excluded_user_ids": rule.ExcludedUserIDs,
	})

	if now.Sub(slot) > balanceScheduleMissedGrace {
		tx, err := s.db().BeginTx(ctx, nil)
		if err != nil {
			return err
		}
		defer func() { _ = tx.Rollback() }()

		updRes, err := tx.ExecContext(ctx, `
UPDATE balance_schedule_rules
SET next_run_at = ?, last_run_at = ?, last_run_status = ?, updated_at = ?
WHERE id = ? AND enabled = 1 AND next_run_at = ?
`, formatTime(nextRun), formatTime(now), models.BalanceRunStatusSkippedMissed, formatTime(now), rule.ID, formatTime(*rule.NextRunAt))
		if err != nil {
			return err
		}
		claimedRule, _ := updRes.RowsAffected()
		if claimedRule == 0 {
			return nil
		}

		res, err := tx.ExecContext(ctx, `
INSERT OR IGNORE INTO balance_operation_runs (
  run_key, rule_id, rule_name_snapshot, trigger_type, mode, amount, note,
  reset_platform_quotas, reset_platforms_json, target_config_json,
  operator_upstream_user_id, operator_email, status, error_message,
  scheduled_at, started_at, completed_at, created_at
) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, 0, 'scheduler', ?, ?, ?, ?, ?, ?)
`,
			runKey, rule.ID, rule.Name, models.BalanceRunTriggerScheduled, rule.Mode, rule.Amount, rule.Note,
			boolToInt(rule.ResetPlatformQuotas), marshalJSON(rule.ResetPlatforms), targetConfigJSON,
			models.BalanceRunStatusSkippedMissed, "missed schedule window (>5m grace period)",
			formatTime(slot), formatTime(now), formatTime(now), formatTime(now),
		)
		if err != nil {
			return err
		}
		inserted, _ := res.RowsAffected()

		if err := tx.Commit(); err != nil {
			return err
		}
		if inserted > 0 {
			s.recordAuditBestEffort(ctx, BalanceMgmtAuditInput{
				Category:     models.AuditCategoryBalanceSchedule,
				Action:       "skip_missed_slot",
				ActorType:    models.AuditActorScheduler,
				ActorID:      rule.ID,
				ActorLabel:   "scheduler",
				TargetType:   "balance_schedule_rule",
				TargetID:     strconv.FormatInt(rule.ID, 10),
				TargetLabel:  rule.Name,
				Summary:      fmt.Sprintf("定时规则「%s」计划时间 %s 已超过 5 分钟宽限期，自动跳过并推进下次时间", rule.Name, slot.In(spec.loc).Format("2006-01-02 15:04:05")),
				MetadataJSON: marshalJSON(map[string]any{"run_key": runKey, "scheduled_at": slot, "next_run_at": nextRun}),
				Status:       models.AuditStatusFailed,
				ErrorMessage: "missed schedule window (>5m grace period)",
			})
		}
		return nil
	}

	tx, err := s.db().BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback() }()

	updRes, err := tx.ExecContext(ctx, `
UPDATE balance_schedule_rules
SET next_run_at = ?, updated_at = ?
WHERE id = ? AND enabled = 1 AND next_run_at = ?
`, formatTime(nextRun), formatTime(now), rule.ID, formatTime(*rule.NextRunAt))
	if err != nil {
		return err
	}
	claimedRule, _ := updRes.RowsAffected()
	if claimedRule == 0 {
		return nil
	}

	res, err := tx.ExecContext(ctx, `
INSERT OR IGNORE INTO balance_operation_runs (
  run_key, rule_id, rule_name_snapshot, trigger_type, pending_action, mode, amount, note,
  reset_platform_quotas, reset_platforms_json, target_config_json,
  operator_upstream_user_id, operator_email, status,
  scheduled_at, started_at, created_at
) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, 0, 'scheduler', ?, ?, ?, ?)
`,
		runKey, rule.ID, rule.Name, models.BalanceRunTriggerScheduled, models.BalanceRunPendingActionExecute, rule.Mode, rule.Amount, rule.Note,
		boolToInt(rule.ResetPlatformQuotas), marshalJSON(rule.ResetPlatforms), targetConfigJSON,
		models.BalanceRunStatusPending,
		formatTime(slot), formatTime(now), formatTime(now),
	)
	if err != nil {
		return err
	}
	inserted, _ := res.RowsAffected()

	if err := tx.Commit(); err != nil {
		return err
	}
	if inserted == 0 {
		return nil
	}

	s.WakeBalanceRunWorker()
	return nil
}

func normalizeAndValidateRuleInput(input BalanceScheduleRuleInput, now time.Time) (BalanceScheduleRuleInput, balanceScheduleSpec, error) {
	out := input
	out.Name = strings.TrimSpace(input.Name)
	out.Note = strings.TrimSpace(input.Note)
	out.Mode = strings.ToLower(strings.TrimSpace(input.Mode))
	out.TargetScope = strings.ToLower(strings.TrimSpace(input.TargetScope))

	if out.Name == "" {
		return out, balanceScheduleSpec{}, withStableReason(ErrBadRequest, "rule name is required")
	}
	if err := validateMaxRunes("name", out.Name, 100); err != nil {
		return out, balanceScheduleSpec{}, err
	}
	if err := validateMaxRunes("note", out.Note, 500); err != nil {
		return out, balanceScheduleSpec{}, err
	}
	switch out.Mode {
	case models.BalanceModeResetSet, models.BalanceModeAdd:
		if math.IsNaN(out.Amount) || math.IsInf(out.Amount, 0) || out.Amount <= 0 || out.Amount > 10000000 {
			return out, balanceScheduleSpec{}, withStableReason(ErrBadRequest, "amount must be between 0 and 10000000")
		}
	case models.BalanceModeReclaimZero:
		out.Amount = 0
	default:
		return out, balanceScheduleSpec{}, withStableReason(ErrBadRequest, "invalid balance mode")
	}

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
			return out, balanceScheduleSpec{}, withStableReason(ErrBadRequest, "selected_user_ids is required when target_scope is selected")
		}
	default:
		return out, balanceScheduleSpec{}, withStableReason(ErrBadRequest, "invalid target_scope")
	}

	normalizedPlatforms, err := normalizeAndValidateQuotaPlatforms(out.ResetPlatforms)
	if err != nil {
		return out, balanceScheduleSpec{}, err
	}
	out.ResetPlatforms = normalizedPlatforms

	spec, err := normalizeAndValidateScheduleSpec(balanceScheduleSpec{
		ScheduleType:  input.ScheduleType,
		Timezone:      input.Timezone,
		DayOfMonth:    input.DayOfMonth,
		Weekday:       input.Weekday,
		IntervalValue: input.IntervalValue,
		TimeOfDay:     input.TimeOfDay,
		AnchorDate:    input.AnchorDate,
		CronExpr:      input.CronExpr,
	}, now)
	if err != nil {
		return out, balanceScheduleSpec{}, err
	}
	return out, spec, nil
}

func normalizeAndValidateQuotaPlatforms(platforms []string) ([]string, error) {
	if len(platforms) == 0 {
		return []string{}, nil
	}
	seen := make(map[string]struct{}, len(platforms))
	out := make([]string, 0, len(platforms))
	for _, raw := range platforms {
		normalized := sub2api.NormalizeQuotaPlatform(raw)
		if normalized == "" {
			continue
		}
		if !sub2api.IsAllowedQuotaPlatform(normalized) {
			return nil, withStableReason(ErrBadRequest, fmt.Sprintf("unsupported platform: %s", raw))
		}
		if _, ok := seen[normalized]; ok {
			continue
		}
		seen[normalized] = struct{}{}
		out = append(out, normalized)
	}
	return out, nil
}

func normalizeAndValidateScheduleSpec(spec balanceScheduleSpec, now time.Time) (balanceScheduleSpec, error) {
	spec.ScheduleType = strings.ToLower(strings.TrimSpace(spec.ScheduleType))
	spec.Timezone = strings.TrimSpace(spec.Timezone)
	if spec.Timezone == "" {
		spec.Timezone = "Asia/Shanghai"
	}
	if strings.EqualFold(spec.Timezone, "Local") {
		return spec, withStableReason(ErrBadRequest, "timezone cannot be Local")
	}
	loc, err := time.LoadLocation(spec.Timezone)
	if err != nil {
		return spec, withStableReason(ErrBadRequest, fmt.Sprintf("invalid timezone: %s", spec.Timezone))
	}
	spec.loc = loc

	if spec.ScheduleType == models.ScheduleTypeCron {
		spec.CronExpr = strings.TrimSpace(spec.CronExpr)
		if spec.CronExpr == "" {
			return spec, withStableReason(ErrBadRequest, "cron_expr is required")
		}
		sched, err := parseCronExpr(spec.CronExpr)
		if err != nil {
			return spec, withStableReason(ErrBadRequest, fmt.Sprintf("invalid cron_expr: %v", err))
		}
		spec.cronSched = sched
		if strings.TrimSpace(spec.TimeOfDay) == "" {
			spec.TimeOfDay = "00:00:00"
		}
		if spec.DayOfMonth <= 0 {
			spec.DayOfMonth = 1
		}
		if spec.Weekday <= 0 {
			spec.Weekday = 1
		}
		if spec.IntervalValue <= 0 {
			spec.IntervalValue = 1
		}
		return spec, nil
	}

	hh, mm, ss, formattedTOD, err := parseTimeOfDay(spec.TimeOfDay)
	if err != nil {
		return spec, withStableReason(ErrBadRequest, err.Error())
	}
	spec.hour, spec.minute, spec.second = hh, mm, ss
	spec.TimeOfDay = formattedTOD

	switch spec.ScheduleType {
	case models.ScheduleTypeMonthly:
		if spec.DayOfMonth < 1 || spec.DayOfMonth > 31 {
			return spec, withStableReason(ErrBadRequest, "day_of_month must be between 1 and 31")
		}
		if spec.Weekday <= 0 {
			spec.Weekday = 1
		}
		if spec.IntervalValue <= 0 {
			spec.IntervalValue = 1
		}
	case models.ScheduleTypeWeekly:
		if spec.Weekday < 1 || spec.Weekday > 7 {
			return spec, withStableReason(ErrBadRequest, "weekday must be between 1 and 7")
		}
		if spec.IntervalValue <= 0 {
			spec.IntervalValue = 1
		}
		if spec.IntervalValue > 520 {
			return spec, withStableReason(ErrBadRequest, "weekly interval_value must be <= 520")
		}
		anchor, formattedAnchor, err := parseOrDefaultAnchorDate(spec.AnchorDate, now.In(loc))
		if err != nil {
			return spec, withStableReason(ErrBadRequest, err.Error())
		}
		spec.anchorParsed = anchor
		spec.AnchorDate = formattedAnchor
		if spec.DayOfMonth <= 0 {
			spec.DayOfMonth = 1
		}
	case models.ScheduleTypeDaily:
		if spec.IntervalValue <= 0 {
			spec.IntervalValue = 1
		}
		if spec.IntervalValue > 3650 {
			return spec, withStableReason(ErrBadRequest, "daily interval_value must be <= 3650")
		}
		anchor, formattedAnchor, err := parseOrDefaultAnchorDate(spec.AnchorDate, now.In(loc))
		if err != nil {
			return spec, withStableReason(ErrBadRequest, err.Error())
		}
		spec.anchorParsed = anchor
		spec.AnchorDate = formattedAnchor
		if spec.DayOfMonth <= 0 {
			spec.DayOfMonth = 1
		}
		if spec.Weekday <= 0 {
			spec.Weekday = 1
		}
	default:
		return spec, withStableReason(ErrBadRequest, "invalid schedule_type")
	}
	return spec, nil
}

func parseTimeOfDay(raw string) (int, int, int, string, error) {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" {
		return 0, 0, 0, "00:00:00", nil
	}
	parts := strings.Split(trimmed, ":")
	if len(parts) != 2 && len(parts) != 3 {
		return 0, 0, 0, "", fmt.Errorf("time_of_day must be HH:MM:SS")
	}
	hh, err := strconv.Atoi(parts[0])
	if err != nil || hh < 0 || hh > 23 {
		return 0, 0, 0, "", fmt.Errorf("invalid hour in time_of_day")
	}
	mm, err := strconv.Atoi(parts[1])
	if err != nil || mm < 0 || mm > 59 {
		return 0, 0, 0, "", fmt.Errorf("invalid minute in time_of_day")
	}
	ss := 0
	if len(parts) == 3 {
		ss, err = strconv.Atoi(parts[2])
		if err != nil || ss < 0 || ss > 59 {
			return 0, 0, 0, "", fmt.Errorf("invalid second in time_of_day")
		}
	}
	return hh, mm, ss, fmt.Sprintf("%02d:%02d:%02d", hh, mm, ss), nil
}

func parseOrDefaultAnchorDate(raw string, nowLocal time.Time) (time.Time, string, error) {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" {
		anchor := time.Date(nowLocal.Year(), nowLocal.Month(), nowLocal.Day(), 0, 0, 0, 0, time.UTC)
		return anchor, anchor.Format("2006-01-02"), nil
	}
	parsed, err := time.Parse("2006-01-02", trimmed)
	if err != nil {
		return time.Time{}, "", fmt.Errorf("anchor_date must be YYYY-MM-DD")
	}
	anchor := time.Date(parsed.Year(), parsed.Month(), parsed.Day(), 0, 0, 0, 0, time.UTC)
	return anchor, trimmed, nil
}

func parseCronExpr(expr string) (cron.Schedule, error) {
	trimmed := strings.TrimSpace(expr)
	if len(trimmed) > 128 {
		return nil, fmt.Errorf("cron_expr exceeds 128 characters")
	}
	upper := strings.ToUpper(trimmed)
	if strings.Contains(upper, "CRON_TZ=") || strings.Contains(upper, "TZ=") {
		return nil, fmt.Errorf("cron_expr cannot override rule timezone")
	}
	fields := strings.Fields(trimmed)
	if strings.HasPrefix(trimmed, "@") || len(fields) == 5 {
		parser := cron.NewParser(cron.Minute | cron.Hour | cron.Dom | cron.Month | cron.Dow | cron.Descriptor)
		return parser.Parse(trimmed)
	}
	if len(fields) == 6 {
		parser := cron.NewParser(cron.Second | cron.Minute | cron.Hour | cron.Dom | cron.Month | cron.Dow | cron.Descriptor)
		return parser.Parse(trimmed)
	}
	return nil, fmt.Errorf("expected 5 or 6 cron fields, got %d", len(fields))
}

func calendarDaysSinceUnixEpoch(calDate time.Time) int64 {
	y := int64(calDate.Year())
	m := int64(calDate.Month())
	d := int64(calDate.Day())
	if m <= 2 {
		y--
	}
	var era int64
	if y >= 0 {
		era = y / 400
	} else {
		era = (y - 399) / 400
	}
	yoe := y - era*400
	var adjMonth int64
	if m > 2 {
		adjMonth = m - 3
	} else {
		adjMonth = m + 9
	}
	doy := (153*adjMonth+2)/5 + d - 1
	doe := yoe*365 + yoe/4 - yoe/100 + doy
	return era*146097 + doe - 719468
}

func nextScheduleOccurrence(spec balanceScheduleSpec, afterUTC time.Time) (time.Time, error) {
	if spec.loc == nil || (spec.ScheduleType != models.ScheduleTypeCron && spec.TimeOfDay == "") || (spec.ScheduleType == models.ScheduleTypeCron && spec.cronSched == nil) {
		var err error
		spec, err = normalizeAndValidateScheduleSpec(spec, afterUTC)
		if err != nil {
			return time.Time{}, err
		}
	}

	afterLocal := afterUTC.In(spec.loc)
	switch spec.ScheduleType {
	case models.ScheduleTypeMonthly:
		for monthOffset := 0; monthOffset <= 24; monthOffset++ {
			year, month := addYearMonths(afterLocal.Year(), afterLocal.Month(), monthOffset)
			days := daysInYearMonth(year, month)
			day := spec.DayOfMonth
			if day > days {
				day = days
			}
			candidate := time.Date(year, month, day, spec.hour, spec.minute, spec.second, 0, spec.loc)
			if candidate.After(afterLocal) {
				return candidate.UTC(), nil
			}
		}
		return time.Time{}, withStableReason(ErrBadRequest, "unable to compute next monthly occurrence")

	case models.ScheduleTypeDaily:
		interval := spec.IntervalValue
		if interval <= 0 {
			interval = 1
		}
		todayCal := time.Date(afterLocal.Year(), afterLocal.Month(), afterLocal.Day(), 0, 0, 0, 0, time.UTC)
		diffDays := calendarDaysSinceUnixEpoch(todayCal) - calendarDaysSinceUnixEpoch(spec.anchorParsed)
		var k int64
		if diffDays > 0 {
			k = diffDays / int64(interval)
		}
		for step := int64(0); step <= 2; step++ {
			offsetDays := int((k + step) * int64(interval))
			d := spec.anchorParsed.AddDate(0, 0, offsetDays)
			candidate := time.Date(d.Year(), d.Month(), d.Day(), spec.hour, spec.minute, spec.second, 0, spec.loc)
			if candidate.After(afterLocal) {
				return candidate.UTC(), nil
			}
		}
		return time.Time{}, withStableReason(ErrBadRequest, "unable to compute next daily occurrence")

	case models.ScheduleTypeWeekly:
		interval := spec.IntervalValue
		if interval <= 0 {
			interval = 1
		}
		anchorMon := isoWeekMondayUTC(spec.anchorParsed)
		afterCal := time.Date(afterLocal.Year(), afterLocal.Month(), afterLocal.Day(), 0, 0, 0, 0, time.UTC)
		afterMon := isoWeekMondayUTC(afterCal)
		diffWeeks := (calendarDaysSinceUnixEpoch(afterMon) - calendarDaysSinceUnixEpoch(anchorMon)) / 7
		var k int64
		if diffWeeks > 0 {
			k = diffWeeks / int64(interval)
		}
		for step := int64(0); step <= 2; step++ {
			offsetDays := int((k + step) * int64(interval) * 7)
			weekStart := anchorMon.AddDate(0, 0, offsetDays)
			targetDate := weekStart.AddDate(0, 0, spec.Weekday-1)
			candidate := time.Date(targetDate.Year(), targetDate.Month(), targetDate.Day(), spec.hour, spec.minute, spec.second, 0, spec.loc)
			if candidate.After(afterLocal) {
				return candidate.UTC(), nil
			}
		}
		return time.Time{}, withStableReason(ErrBadRequest, "unable to compute next weekly occurrence")

	case models.ScheduleTypeCron:
		next := spec.cronSched.Next(afterLocal)
		if next.IsZero() {
			return time.Time{}, withStableReason(ErrBadRequest, "cron expression has no future occurrence")
		}
		return next.UTC(), nil

	default:
		return time.Time{}, withStableReason(ErrBadRequest, "invalid schedule_type")
	}
}

func addYearMonths(year int, month time.Month, offset int) (int, time.Month) {
	totalMonths := year*12 + int(month-1) + offset
	newYear := totalMonths / 12
	newMonth := time.Month(totalMonths%12 + 1)
	return newYear, newMonth
}

func daysInYearMonth(year int, month time.Month) int {
	return time.Date(year, month+1, 0, 0, 0, 0, 0, time.UTC).Day()
}

func isoWeekMondayUTC(calDate time.Time) time.Time {
	wd := int(calDate.Weekday())
	if wd == 0 {
		wd = 7
	}
	return calDate.AddDate(0, 0, -(wd - 1))
}

func specFromRule(rule models.BalanceScheduleRule, now time.Time) (balanceScheduleSpec, error) {
	return normalizeAndValidateScheduleSpec(balanceScheduleSpec{
		ScheduleType:  rule.ScheduleType,
		Timezone:      rule.Timezone,
		DayOfMonth:    rule.DayOfMonth,
		Weekday:       rule.Weekday,
		IntervalValue: rule.IntervalValue,
		TimeOfDay:     rule.TimeOfDay,
		AnchorDate:    rule.AnchorDate,
		CronExpr:      rule.CronExpr,
	}, now)
}

func scanBalanceScheduleRule(scanner interface{ Scan(...any) error }) (models.BalanceScheduleRule, error) {
	var item models.BalanceScheduleRule
	var enabledInt int
	var excludeAdminInt int
	var excludeDisabledInt int
	var resetQuotasInt int
	var selectedJSON string
	var excludedJSON string
	var resetPlatformsJSON string
	var nextRunRaw sql.NullString
	var lastRunRaw sql.NullString
	var createdAtRaw string
	var updatedAtRaw string

	err := scanner.Scan(
		&item.ID,
		&item.Name,
		&enabledInt,
		&item.Mode,
		&item.Amount,
		&item.Note,
		&item.ScheduleType,
		&item.Timezone,
		&item.DayOfMonth,
		&item.Weekday,
		&item.IntervalValue,
		&item.TimeOfDay,
		&item.AnchorDate,
		&item.CronExpr,
		&item.TargetScope,
		&excludeAdminInt,
		&excludeDisabledInt,
		&selectedJSON,
		&excludedJSON,
		&resetQuotasInt,
		&resetPlatformsJSON,
		&nextRunRaw,
		&lastRunRaw,
		&item.LastRunStatus,
		&item.CreatedByUpstreamUser,
		&createdAtRaw,
		&updatedAtRaw,
	)
	if err != nil {
		return item, err
	}
	item.Enabled = enabledInt != 0
	item.ExcludeAdmin = excludeAdminInt != 0
	item.ExcludeDisabled = excludeDisabledInt != 0
	item.ResetPlatformQuotas = resetQuotasInt != 0

	if item.SelectedUserIDs, err = decodeInt64SliceJSON(selectedJSON); err != nil {
		return item, err
	}
	if item.ExcludedUserIDs, err = decodeInt64SliceJSON(excludedJSON); err != nil {
		return item, err
	}
	if item.ResetPlatforms, err = decodeStringSliceJSON(resetPlatformsJSON); err != nil {
		return item, err
	}
	if item.NextRunAt, err = scanMaybeTime(nextRunRaw); err != nil {
		return item, err
	}
	if item.LastRunAt, err = scanMaybeTime(lastRunRaw); err != nil {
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

func actorEmailOrUsername(operator *SessionUser) string {
	if operator == nil {
		return ""
	}
	if email := strings.TrimSpace(operator.User.Email); email != "" {
		return email
	}
	return strings.TrimSpace(operator.User.Username)
}

func safeUnmarshalRaw[T any](raw string, fallback T) T {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" {
		return fallback
	}
	var out T
	if err := json.Unmarshal([]byte(trimmed), &out); err != nil {
		return fallback
	}
	return out
}
