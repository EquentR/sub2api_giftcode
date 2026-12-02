package models

import "time"

const (
	BalanceModeResetSet    = "reset_set"
	BalanceModeAdd         = "add"
	BalanceModeReclaimZero = "reclaim_zero"

	ScheduleTypeMonthly = "monthly"
	ScheduleTypeWeekly  = "weekly"
	ScheduleTypeDaily   = "daily"
	ScheduleTypeCron    = "cron"

	TargetScopeAll      = "all"
	TargetScopeSelected = "selected"

	BalanceRunTriggerScheduled   = "scheduled"
	BalanceRunTriggerManualRule  = "manual_rule"
	BalanceRunTriggerManualAdhoc = "manual_adhoc"

	BalanceRunStatusPending               = "pending"
	BalanceRunStatusRunning               = "running"
	BalanceRunStatusCompleted             = "completed"
	BalanceRunStatusCompletedWithFailures = "completed_with_failures"
	BalanceRunStatusFailed                = "failed"
	BalanceRunStatusSkippedMissed         = "skipped_missed"

	BalanceRunPendingActionExecute     = "execute"
	BalanceRunPendingActionRetryFailed = "retry_failed"

	ItemStatusSuccess = "success"
	ItemStatusFailed  = "failed"
	ItemStatusSkipped = "skipped"

	QuotaResetStatusNotRequested = "not_requested"
	QuotaResetStatusSuccess      = "success"
	QuotaResetStatusSucceeded    = "succeeded"
	QuotaResetStatusFailed       = "failed"
	QuotaResetStatusSkipped      = "skipped"

	QuotaActionSetLimits    = "set_limits"
	QuotaActionResetWindows = "reset_windows"

	QuotaBatchTriggerManual    = "manual"
	QuotaBatchTriggerScheduled = "scheduled"

	QuotaScheduleStatusSkippedAll = "skipped_all"

	QuotaOpUnchanged = "unchanged"
	QuotaOpSet       = "set"
	QuotaOpClear     = "clear"

	OASecretStatusActive   = "active"
	OASecretStatusDisabled = "disabled"
	OASecretStatusRevoked  = "revoked"

	OARechargeStatusPending        = "pending"
	OARechargeStatusSucceeded      = "succeeded"
	OARechargeStatusPartialSuccess = "partial_success"
	OARechargeStatusFailed         = "failed"

	AuditCategoryBalanceSchedule = "balance_schedule"
	AuditCategoryBalanceRun      = "balance_run"
	AuditCategoryPlatformQuota   = "platform_quota"
	AuditCategoryOASecret        = "oa_secret"
	AuditCategoryOARecharge      = "oa_recharge"

	AuditActorAdmin     = "admin"
	AuditActorScheduler = "scheduler"
	AuditActorOASecret  = "oa_secret"

	AuditStatusSuccess        = "success"
	AuditStatusPartialSuccess = "partial_success"
	AuditStatusFailed         = "failed"
)

type BalanceScheduleRule struct {
	ID                    int64      `json:"id"`
	Name                  string     `json:"name"`
	Enabled               bool       `json:"enabled"`
	Mode                  string     `json:"mode"`
	Amount                float64    `json:"amount"`
	Note                  string     `json:"note"`
	ScheduleType          string     `json:"schedule_type"`
	Timezone              string     `json:"timezone"`
	DayOfMonth            int        `json:"day_of_month"`
	Weekday               int        `json:"weekday"`
	IntervalValue         int        `json:"interval_value"`
	TimeOfDay             string     `json:"time_of_day"`
	AnchorDate            string     `json:"anchor_date"`
	CronExpr              string     `json:"cron_expr"`
	TargetScope           string     `json:"target_scope"`
	ExcludeAdmin          bool       `json:"exclude_admin"`
	ExcludeDisabled       bool       `json:"exclude_disabled"`
	SelectedUserIDs       []int64    `json:"selected_user_ids"`
	ExcludedUserIDs       []int64    `json:"excluded_user_ids"`
	ResetPlatformQuotas   bool       `json:"reset_platform_quotas"`
	ResetPlatforms        []string   `json:"reset_platforms"`
	NextRunAt             *time.Time `json:"next_run_at,omitempty"`
	LastRunAt             *time.Time `json:"last_run_at,omitempty"`
	LastRunStatus         string     `json:"last_run_status"`
	CreatedByUpstreamUser int64      `json:"created_by_upstream_user_id"`
	CreatedAt             time.Time  `json:"created_at"`
	UpdatedAt             time.Time  `json:"updated_at"`
}

type BalanceOperationRun struct {
	ID                     int64      `json:"id"`
	RunKey                 string     `json:"run_key"`
	ClientRequestID        string     `json:"client_request_id,omitempty"`
	RetryClientRequestID   string     `json:"retry_client_request_id,omitempty"`
	RequestDigest          string     `json:"-"`
	ClientIP               string     `json:"-"`
	RuleID                 *int64     `json:"rule_id,omitempty"`
	RuleNameSnapshot       string     `json:"rule_name_snapshot"`
	TriggerType            string     `json:"trigger_type"`
	PendingAction          string     `json:"pending_action,omitempty"`
	Mode                   string     `json:"mode"`
	Amount                 float64    `json:"amount"`
	Note                   string     `json:"note"`
	ResetPlatformQuotas    bool       `json:"reset_platform_quotas"`
	ResetPlatforms         []string   `json:"reset_platforms"`
	TargetConfigJSON       string     `json:"target_config_json"`
	OperatorUpstreamUserID int64      `json:"operator_upstream_user_id"`
	OperatorEmail          string     `json:"operator_email"`
	Status                 string     `json:"status"`
	TotalUsers             int        `json:"total_users"`
	MatchedUsers           int        `json:"matched_users"`
	SucceededUsers         int        `json:"succeeded_users"`
	FailedUsers            int        `json:"failed_users"`
	SkippedUsers           int        `json:"skipped_users"`
	TotalReclaimedAmount   float64    `json:"total_reclaimed_amount"`
	TotalGrantedAmount     float64    `json:"total_granted_amount"`
	ErrorMessage           string     `json:"error_message"`
	ScheduledAt            *time.Time `json:"scheduled_at,omitempty"`
	StartedAt              time.Time  `json:"started_at"`
	CompletedAt            *time.Time `json:"completed_at,omitempty"`
	CreatedAt              time.Time  `json:"created_at"`
}

type BalanceOperationRunDetail struct {
	ID                    int64     `json:"id"`
	RunID                 int64     `json:"run_id"`
	DetailKey             string    `json:"detail_key"`
	UpstreamUserID        int64     `json:"upstream_user_id"`
	Email                 string    `json:"email"`
	Username              string    `json:"username"`
	UserRole              string    `json:"user_role"`
	UserStatus            string    `json:"user_status"`
	BeforeBalance         float64   `json:"before_balance"`
	AfterBalance          float64   `json:"after_balance"`
	ReclaimedAmount       float64   `json:"reclaimed_amount"`
	GrantedAmount         float64   `json:"granted_amount"`
	BalanceStatus         string    `json:"balance_status"`
	BalanceError          string    `json:"balance_error"`
	QuotaResetStatus      string    `json:"quota_reset_status"`
	QuotaResetDetailJSON  string    `json:"quota_reset_detail_json"`
	QuotaResetError       string    `json:"quota_reset_error"`
	Status                string    `json:"status"`
	UpstreamReferenceJSON string    `json:"upstream_reference_json"`
	CreatedAt             time.Time `json:"created_at"`
	UpdatedAt             time.Time `json:"updated_at"`
}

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

type PlatformQuotaScheduleRule struct {
	ID                    int64                `json:"id"`
	Enabled               bool                 `json:"enabled"`
	Patches               []PlatformQuotaPatch `json:"patches"`
	TargetScope           string               `json:"target_scope"`
	ExcludeAdmin          bool                 `json:"exclude_admin"`
	ExcludeDisabled       bool                 `json:"exclude_disabled"`
	SelectedUserIDs       []int64              `json:"selected_user_ids"`
	ExcludedUserIDs       []int64              `json:"excluded_user_ids"`
	IntervalHours         int                  `json:"interval_hours"`
	Timezone              string               `json:"timezone"`
	NextRunAt             *time.Time           `json:"next_run_at,omitempty"`
	LastRunAt             *time.Time           `json:"last_run_at,omitempty"`
	LastRunStatus         string               `json:"last_run_status"`
	LastRunSummary        string               `json:"last_run_summary"`
	UpdatedByUpstreamUser int64                `json:"updated_by_upstream_user_id"`
	CreatedAt             *time.Time           `json:"created_at,omitempty"`
	UpdatedAt             *time.Time           `json:"updated_at,omitempty"`
}

type PlatformQuotaBatch struct {
	ID                     int64      `json:"id"`
	BatchKey               string     `json:"batch_key"`
	ClientRequestID        string     `json:"client_request_id,omitempty"`
	RequestDigest          string     `json:"-"`
	ClientIP               string     `json:"-"`
	TriggerType            string     `json:"trigger_type"`
	FillMissing            bool       `json:"fill_missing"`
	ActionType             string     `json:"action_type"`
	RequestJSON            string     `json:"request_json"`
	OperatorUpstreamUserID int64      `json:"operator_upstream_user_id"`
	OperatorEmail          string     `json:"operator_email"`
	Status                 string     `json:"status"`
	TotalUsers             int        `json:"total_users"`
	MatchedUsers           int        `json:"matched_users"`
	SucceededUsers         int        `json:"succeeded_users"`
	FailedUsers            int        `json:"failed_users"`
	SkippedUsers           int        `json:"skipped_users"`
	ErrorMessage           string     `json:"error_message"`
	CreatedAt              time.Time  `json:"created_at"`
	CompletedAt            *time.Time `json:"completed_at,omitempty"`
}

type PlatformQuotaBatchDetail struct {
	ID               int64     `json:"id"`
	BatchID          int64     `json:"batch_id"`
	DetailKey        string    `json:"detail_key"`
	UpstreamUserID   int64     `json:"upstream_user_id"`
	Email            string    `json:"email"`
	Username         string    `json:"username"`
	Status           string    `json:"status"`
	BeforeQuotasJSON string    `json:"before_quotas_json"`
	AfterQuotasJSON  string    `json:"after_quotas_json"`
	ResultDetailJSON string    `json:"result_detail_json"`
	ErrorMessage     string    `json:"error_message"`
	CreatedAt        time.Time `json:"created_at"`
}

type OAAppSecret struct {
	ID                     int64      `json:"id"`
	Name                   string     `json:"name"`
	Description            string     `json:"description"`
	SecretPrefix           string     `json:"secret_prefix"`
	SecretHash             string     `json:"-"`
	Status                 string     `json:"status"`
	LastUsedAt             *time.Time `json:"last_used_at,omitempty"`
	RevokedAt              *time.Time `json:"revoked_at,omitempty"`
	CreatedByUpstreamUser  int64      `json:"created_by_upstream_user_id"`
	CreatedAt              time.Time  `json:"created_at"`
	UpdatedAt              time.Time  `json:"updated_at"`
}

type OABalanceRecharge struct {
	ID                    int64      `json:"id"`
	OrderNo               string     `json:"order_no"`
	AppSecretID           int64      `json:"app_secret_id"`
	AppSecretNameSnapshot string     `json:"app_secret_name_snapshot"`
	Email                 string     `json:"email"`
	UpstreamUserID        int64      `json:"upstream_user_id"`
	Username              string     `json:"username"`
	Amount                float64    `json:"amount"`
	Note                  string     `json:"note"`
	ResetPlatformQuotas   bool       `json:"reset_platform_quotas"`
	ResetPlatforms        []string   `json:"reset_platforms"`
	RequestDigest         string     `json:"-"`
	UpstreamCode          string     `json:"upstream_code"`
	UpstreamCodeID        *int64     `json:"upstream_code_id,omitempty"`
	BalanceStatus         string     `json:"balance_status"`
	QuotaResetStatus      string     `json:"quota_reset_status"`
	QuotaResetDetailJSON  string     `json:"quota_reset_detail_json"`
	Status                string     `json:"status"`
	ErrorMessage          string     `json:"error_message"`
	MonthKeyUTC8          string     `json:"month_key_utc8"`
	CreatedAt             time.Time  `json:"created_at"`
	UpdatedAt             time.Time  `json:"updated_at"`
	CompletedAt           *time.Time `json:"completed_at,omitempty"`
}

type OAAPICallLog struct {
	ID                 int64     `json:"id"`
	AppSecretID        *int64    `json:"app_secret_id,omitempty"`
	AppSecretName      string    `json:"app_secret_name"`
	Endpoint           string    `json:"endpoint"`
	HTTPMethod         string    `json:"http_method"`
	OrderNo            string    `json:"order_no"`
	TargetEmail        string    `json:"target_email"`
	RequestSummaryJSON string    `json:"request_summary_json"`
	HTTPStatus         int       `json:"http_status"`
	ResultStatus       string    `json:"result_status"`
	ErrorMessage       string    `json:"error_message"`
	ClientIP           string    `json:"client_ip"`
	DurationMs         int64     `json:"duration_ms"`
	CreatedAt          time.Time `json:"created_at"`
}

type BalanceMgmtAuditLog struct {
	ID           int64     `json:"id"`
	Category     string    `json:"category"`
	Action       string    `json:"action"`
	ActorType    string    `json:"actor_type"`
	ActorID      int64     `json:"actor_id"`
	ActorLabel   string    `json:"actor_label"`
	TargetType   string    `json:"target_type"`
	TargetID     string    `json:"target_id"`
	TargetLabel  string    `json:"target_label"`
	Summary      string    `json:"summary"`
	BeforeJSON   string    `json:"before_json"`
	AfterJSON    string    `json:"after_json"`
	MetadataJSON string    `json:"metadata_json"`
	Status       string    `json:"status"`
	ErrorMessage string    `json:"error_message"`
	ClientIP     string    `json:"client_ip"`
	CreatedAt    time.Time `json:"created_at"`
}
