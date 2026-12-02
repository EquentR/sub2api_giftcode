import { request } from './http'
import { asArray } from './arrays'
import type { PlatformQuotaPatchPayload, ScheduleConfigFields } from '@/utils/balanceMgmt'

export interface UpstreamBalanceUser {
  id: number
  email: string
  username: string
  role: string
  status: string
  balance: number
}

export interface PlatformQuota {
  platform: string
  daily_usage_usd: number
  daily_limit_usd: number | null
  daily_window_resets_at: string | null
  daily_window_start: string | null
  weekly_usage_usd: number
  weekly_limit_usd: number | null
  weekly_window_resets_at: string | null
  weekly_window_start: string | null
  monthly_usage_usd: number
  monthly_limit_usd: number | null
  monthly_window_resets_at: string | null
  monthly_window_start: string | null
}

export interface TargetUserConfigPayload {
  target_scope: 'all' | 'selected'
  exclude_admin: boolean
  exclude_disabled: boolean
  selected_user_ids: number[]
  excluded_user_ids: number[]
}

export interface BalanceScheduleRule extends ScheduleConfigFields, TargetUserConfigPayload {
  id: number
  name: string
  enabled: boolean
  mode: 'reset_set' | 'add' | 'reclaim_zero'
  amount: number
  note: string
  reset_platform_quotas: boolean
  reset_platforms: string[]
  next_run_at?: string | null
  last_run_at?: string | null
  last_run_status: string
  created_by_upstream_user_id: number
  created_at: string
  updated_at: string
}

export interface BalanceScheduleRuleInput extends ScheduleConfigFields, TargetUserConfigPayload {
  name: string
  enabled: boolean
  mode: 'reset_set' | 'add' | 'reclaim_zero'
  amount: number
  note: string
  reset_platform_quotas: boolean
  reset_platforms: string[]
}

export interface BalanceScheduleNextRunPreview {
  scheduled_at_utc: string
  formatted_local: string
  weekday: string
  timezone: string
}

export interface BalanceOperationAdhocInput extends TargetUserConfigPayload {
  client_request_id?: string
  mode: 'reset_set' | 'add' | 'reclaim_zero'
  amount: number
  note: string
  reset_platform_quotas: boolean
  reset_platforms: string[]
}

export interface BalanceOperationRun {
  id: number
  run_key: string
  client_request_id?: string
  rule_id?: number | null
  rule_name_snapshot: string
  trigger_type: 'scheduled' | 'manual_rule' | 'manual_adhoc'
  pending_action?: 'execute' | 'retry_failed'
  mode: 'reset_set' | 'add' | 'reclaim_zero'
  amount: number
  note: string
  reset_platform_quotas: boolean
  reset_platforms: string[]
  target_config_json: string
  operator_upstream_user_id: number
  operator_email: string
  status: string
  total_users: number
  matched_users: number
  succeeded_users: number
  failed_users: number
  skipped_users: number
  total_reclaimed_amount: number
  total_granted_amount: number
  error_message: string
  scheduled_at?: string | null
  started_at: string
  completed_at?: string | null
  created_at: string
}

export interface BalanceOperationRunDetail {
  id: number
  run_id: number
  detail_key: string
  upstream_user_id: number
  email: string
  username: string
  user_role: string
  user_status: string
  before_balance: number
  after_balance: number
  reclaimed_amount: number
  granted_amount: number
  balance_status: string
  balance_error: string
  quota_reset_status: string
  quota_reset_detail_json: string
  quota_reset_error: string
  status: string
  upstream_reference_json: string
  created_at: string
  updated_at: string
}

export interface PlatformQuotaBatch {
  id: number
  batch_key: string
  client_request_id?: string
  trigger_type?: 'manual' | 'scheduled'
  fill_missing?: boolean
  action_type: 'set_limits' | 'reset_windows'
  request_json: string
  operator_upstream_user_id: number
  operator_email: string
  status: string
  total_users: number
  matched_users: number
  succeeded_users: number
  failed_users: number
  skipped_users: number
  error_message: string
  created_at: string
  completed_at?: string | null
}

export interface PlatformQuotaScheduleRule extends TargetUserConfigPayload {
  id: number
  enabled: boolean
  patches: PlatformQuotaPatchPayload[]
  interval_hours: number
  timezone: string
  next_run_at?: string | null
  last_run_at?: string | null
  last_run_status: string
  last_run_summary: string
  updated_by_upstream_user_id: number
  created_at?: string | null
  updated_at?: string | null
}

export interface PlatformQuotaScheduleRuleInput extends TargetUserConfigPayload {
  enabled: boolean
  patches: PlatformQuotaPatchPayload[]
  interval_hours: number
  timezone: string
}

export interface PlatformQuotaBatchDetail {
  id: number
  batch_id: number
  detail_key: string
  upstream_user_id: number
  email: string
  username: string
  status: string
  before_quotas_json: string
  after_quotas_json: string
  result_detail_json: string
  error_message: string
  created_at: string
}

export interface OAAppSecret {
  id: number
  name: string
  description: string
  secret_prefix: string
  status: 'active' | 'disabled' | 'revoked'
  last_used_at?: string | null
  revoked_at?: string | null
  created_by_upstream_user_id: number
  created_at: string
  updated_at: string
}

export interface OASecretCreateResult {
  secret: OAAppSecret
  plain_secret: string
}

export interface OABalanceRecharge {
  id: number
  order_no: string
  app_secret_id: number
  app_secret_name_snapshot: string
  email: string
  upstream_user_id: number
  username: string
  amount: number
  note: string
  reset_platform_quotas: boolean
  reset_platforms: string[]
  upstream_code: string
  upstream_code_id?: number | null
  balance_status: string
  quota_reset_status: string
  quota_reset_detail_json: string
  status: string
  error_message: string
  month_key_utc8: string
  created_at: string
  updated_at: string
  completed_at?: string | null
}

export interface OAAPICallLog {
  id: number
  app_secret_id?: number | null
  app_secret_name: string
  endpoint: string
  http_method: string
  order_no: string
  target_email: string
  request_summary_json: string
  http_status: number
  result_status: string
  error_message: string
  client_ip: string
  duration_ms: number
  created_at: string
}

export interface BalanceMgmtAuditLog {
  id: number
  category: string
  action: string
  actor_type: string
  actor_id: number
  actor_label: string
  target_type: string
  target_id: string
  target_label: string
  summary: string
  before_json: string
  after_json: string
  metadata_json: string
  status: string
  error_message: string
  client_ip: string
  created_at: string
}

export interface PaginatedResult<T> {
  items: T[]
  total: number
  page: number
  page_size: number
  pages: number
}

export interface UpstreamBalanceUsersPage extends PaginatedResult<UpstreamBalanceUser> {
  allowed_platforms: string[]
}

export function listBalanceMgmtUsers(params?: {
  page?: number
  page_size?: number
  search?: string
  ids?: number[]
}) {
  const query: Record<string, string | number> = {}
  if (params?.page) query.page = params.page
  if (params?.page_size) query.page_size = params.page_size
  if (params?.search?.trim()) query.search = params.search.trim()
  if (params?.ids && params.ids.length > 0) query.ids = params.ids.join(',')
  return request<UpstreamBalanceUsersPage>({
    method: 'GET',
    url: '/admin/balance-mgmt/users',
    params: query,
  })
}

export function getUserPlatformQuotas(userID: number) {
  return request<{ platform_quotas: PlatformQuota[] }>({
    method: 'GET',
    url: `/admin/balance-mgmt/users/${userID}/platform-quotas`,
  })
}

export function previewBalanceScheduleNextRuns(payload: ScheduleConfigFields) {
  return request<{ next_runs: BalanceScheduleNextRunPreview[] }>({
    method: 'POST',
    url: '/admin/balance-schedules/preview-next-runs',
    data: payload,
  })
}

export function listBalanceScheduleRules() {
  return request<BalanceScheduleRule[] | null>({
    method: 'GET',
    url: '/admin/balance-schedules',
  }).then(asArray)
}

export function createBalanceScheduleRule(payload: BalanceScheduleRuleInput) {
  return request<BalanceScheduleRule>({
    method: 'POST',
    url: '/admin/balance-schedules',
    data: payload,
  })
}

export function updateBalanceScheduleRule(id: number, payload: BalanceScheduleRuleInput) {
  return request<BalanceScheduleRule>({
    method: 'PUT',
    url: `/admin/balance-schedules/${id}`,
    data: payload,
  })
}

export function deleteBalanceScheduleRule(id: number) {
  return request<{ deleted: boolean }>({
    method: 'DELETE',
    url: `/admin/balance-schedules/${id}`,
  })
}

export function toggleBalanceScheduleRule(id: number, enabled: boolean) {
  return request<BalanceScheduleRule>({
    method: 'POST',
    url: `/admin/balance-schedules/${id}/toggle`,
    data: { enabled },
  })
}

export function runBalanceScheduleRuleNow(id: number, payload?: { client_request_id?: string }) {
  return request<BalanceOperationRun>({
    method: 'POST',
    url: `/admin/balance-schedules/${id}/run-now`,
    data: payload ?? {},
  })
}

export function runAdhocBalanceOperation(payload: BalanceOperationAdhocInput) {
  return request<BalanceOperationRun>({
    method: 'POST',
    url: '/admin/balance-operations/run',
    data: payload,
  })
}

export function listBalanceOperationRuns(params: {
  rule_id?: number
  trigger_type?: string
  status?: string
  page?: number
  page_size?: number
}) {
  return request<PaginatedResult<BalanceOperationRun>>({
    method: 'GET',
    url: '/admin/balance-operations/runs',
    params,
  })
}

export function getBalanceOperationRun(runID: number) {
  return request<BalanceOperationRun>({
    method: 'GET',
    url: `/admin/balance-operations/runs/${runID}`,
  })
}

export function listBalanceOperationRunDetails(runID: number) {
  return request<BalanceOperationRunDetail[] | null>({
    method: 'GET',
    url: `/admin/balance-operations/runs/${runID}/details`,
  }).then(asArray)
}

export function retryFailedBalanceOperationRun(runID: number, payload?: { client_request_id?: string }) {
  return request<BalanceOperationRun>({
    method: 'POST',
    url: `/admin/balance-operations/runs/${runID}/retry-failed`,
    data: payload ?? {},
  })
}

export function batchSetPlatformQuotas(
  payload: { patches: PlatformQuotaPatchPayload[]; client_request_id?: string; sync?: boolean; fill_missing?: boolean } & TargetUserConfigPayload,
) {
  return request<PlatformQuotaBatch>({
    method: 'POST',
    url: '/admin/platform-quotas/batch-set',
    data: payload,
  })
}

export function batchResetPlatformQuotas(
  payload: { platforms: string[]; client_request_id?: string; sync?: boolean } & TargetUserConfigPayload,
) {
  return request<PlatformQuotaBatch>({
    method: 'POST',
    url: '/admin/platform-quotas/batch-reset',
    data: payload,
  })
}

export function listPlatformQuotaBatches(params: {
  action_type?: string
  trigger_type?: string
  status?: string
  page?: number
  page_size?: number
}) {
  return request<PaginatedResult<PlatformQuotaBatch>>({
    method: 'GET',
    url: '/admin/platform-quotas/batches',
    params,
  })
}

export function getPlatformQuotaScheduleRule() {
  return request<PlatformQuotaScheduleRule>({
    method: 'GET',
    url: '/admin/platform-quotas/schedule-rule',
  })
}

export function savePlatformQuotaScheduleRule(payload: PlatformQuotaScheduleRuleInput) {
  return request<PlatformQuotaScheduleRule>({
    method: 'PUT',
    url: '/admin/platform-quotas/schedule-rule',
    data: payload,
  })
}

export function runPlatformQuotaScheduleRuleNow(payload?: { client_request_id?: string }) {
  return request<PlatformQuotaBatch>({
    method: 'POST',
    url: '/admin/platform-quotas/schedule-rule/run-now',
    data: payload ?? {},
  })
}

export function getPlatformQuotaBatch(batchID: number) {
  return request<PlatformQuotaBatch>({
    method: 'GET',
    url: `/admin/platform-quotas/batches/${batchID}`,
  })
}

export function listPlatformQuotaBatchDetails(batchID: number) {
  return request<PlatformQuotaBatchDetail[] | null>({
    method: 'GET',
    url: `/admin/platform-quotas/batches/${batchID}/details`,
  }).then(asArray)
}

export function listOASecrets() {
  return request<OAAppSecret[] | null>({
    method: 'GET',
    url: '/admin/oa-secrets',
  }).then(asArray)
}

export function createOASecret(payload: { name: string; description: string }) {
  return request<OASecretCreateResult>({
    method: 'POST',
    url: '/admin/oa-secrets',
    data: payload,
  })
}

export function updateOASecret(id: number, payload: { name: string; description: string }) {
  return request<OAAppSecret>({
    method: 'PUT',
    url: `/admin/oa-secrets/${id}`,
    data: payload,
  })
}

export function setOASecretStatus(id: number, status: 'active' | 'disabled') {
  return request<OAAppSecret>({
    method: 'POST',
    url: `/admin/oa-secrets/${id}/status`,
    data: { status },
  })
}

export function revokeOASecret(id: number) {
  return request<OAAppSecret>({
    method: 'POST',
    url: `/admin/oa-secrets/${id}/revoke`,
  })
}

export function deleteOASecret(id: number) {
  return request<{ deleted: boolean }>({
    method: 'DELETE',
    url: `/admin/oa-secrets/${id}`,
  })
}

export function listOABalanceRecharges(params: {
  order_no?: string
  email?: string
  month?: string
  status?: string
  app_secret_id?: number
  page?: number
  page_size?: number
}) {
  return request<PaginatedResult<OABalanceRecharge>>({
    method: 'GET',
    url: '/admin/oa-recharges',
    params,
  })
}

export function listOAAPICallLogs(params: {
  app_secret_id?: number
  endpoint?: string
  order_no?: string
  email?: string
  result_status?: string
  http_status?: number
  page?: number
  page_size?: number
}) {
  return request<PaginatedResult<OAAPICallLog>>({
    method: 'GET',
    url: '/admin/oa-call-logs',
    params,
  })
}

export function listBalanceMgmtAuditLogs(params: {
  category?: string
  action?: string
  actor?: string
  status?: string
  search?: string
  start_at?: string
  end_at?: string
  page?: number
  page_size?: number
}) {
  return request<PaginatedResult<BalanceMgmtAuditLog>>({
    method: 'GET',
    url: '/admin/balance-mgmt/audit-logs',
    params,
  })
}
