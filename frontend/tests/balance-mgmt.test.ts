import assert from 'node:assert/strict'
import { readFileSync } from 'node:fs'
import { dirname, resolve } from 'node:path'
import { fileURLToPath } from 'node:url'
import { test } from 'node:test'

import {
  buildPlatformQuotaPatchPayload,
  computeBatchProgressPercent,
  detectBrowserTimezone,
  formatBalanceModeLabel,
  formatScheduleSummary,
  generateClientRequestID,
  getProcessedUserCount,
  isAsyncActiveStatus,
  PLATFORM_LABELS,
} from '../src/utils/balanceMgmt.ts'
import {
  buildOAExamples,
  buildOAMarkdownDoc,
  OA_ALLOWED_PLATFORMS,
  OA_ENVELOPE_FIELDS,
  OA_MONTHLY_STATS_PARAMS,
  OA_MONTHLY_STATS_RESPONSE_FIELDS,
  OA_RECHARGE_PARAMS,
  OA_RECHARGE_RESPONSE_FIELDS,
  OA_STATUS_ERROR_MATRIX,
} from '../src/utils/oaDocs.ts'

const __dirname = dirname(fileURLToPath(import.meta.url))
const readSource = (path: string) => readFileSync(resolve(__dirname, path), 'utf8')

test('detectBrowserTimezone falls back cleanly and rejects Local', () => {
  const tz = detectBrowserTimezone()
  assert.ok(tz.length > 0)
  assert.notEqual(tz.toLowerCase(), 'local')
})

test('formatScheduleSummary formats monthly, weekly, daily, and cron rules', () => {
  assert.match(
    formatScheduleSummary({
      schedule_type: 'monthly',
      timezone: 'Asia/Shanghai',
      day_of_month: 31,
      weekday: 1,
      interval_value: 1,
      time_of_day: '00:00:00',
      anchor_date: '',
      cron_expr: '',
    }),
    /每月 31 日.*00:00:00.*Asia\/Shanghai/,
  )

  assert.match(
    formatScheduleSummary({
      schedule_type: 'weekly',
      timezone: 'UTC',
      day_of_month: 1,
      weekday: 5,
      interval_value: 2,
      time_of_day: '09:30:00',
      anchor_date: '2026-12-01',
      cron_expr: '',
    }),
    /每 2 周.*周五.*09:30:00.*UTC/,
  )

  assert.match(
    formatScheduleSummary({
      schedule_type: 'daily',
      timezone: 'Asia/Shanghai',
      day_of_month: 1,
      weekday: 1,
      interval_value: 3,
      time_of_day: '08:00:00',
      anchor_date: '2026-12-01',
      cron_expr: '',
    }),
    /每 3 天.*08:00:00/,
  )

  assert.match(
    formatScheduleSummary({
      schedule_type: 'cron',
      timezone: 'Asia/Shanghai',
      day_of_month: 1,
      weekday: 1,
      interval_value: 1,
      time_of_day: '00:00:00',
      anchor_date: '',
      cron_expr: '0 0 0 1 * *',
    }),
    /Cron: 0 0 0 1 \* \*/,
  )
})

test('buildPlatformQuotaPatchPayload formats three-state dimensions and preserves labels', () => {
  const payload = buildPlatformQuotaPatchPayload([
    {
      platform: 'openai',
      dailyOp: 'set',
      dailyValue: 15,
      weeklyOp: 'unchanged',
      weeklyValue: null,
      monthlyOp: 'clear',
      monthlyValue: null,
    },
  ])
  assert.deepEqual(payload, [
    {
      platform: 'openai',
      daily: { op: 'set', value: 15 },
      weekly: { op: 'unchanged' },
      monthly: { op: 'clear' },
    },
  ])
  assert.equal(formatBalanceModeLabel('reset_set'), '重置覆盖')
  assert.equal(PLATFORM_LABELS.openai, 'OpenAI')
})

test('balance management and OA integration routes and views wire expected contracts', () => {
  const routerSource = readSource('../src/router/index.ts')
  assert.match(routerSource, /\/admin\/balance-management/)
  assert.match(routerSource, /\/admin\/oa-integration/)
  assert.match(routerSource, /\/admin\/oa-integration\/docs/)

  const layoutSource = readSource('../src/components/AppLayout.vue')
  assert.match(layoutSource, /index="\/admin\/balance-management"/)
  assert.match(layoutSource, /index="\/admin\/oa-integration"/)
  assert.match(layoutSource, /activeMenuPath/)
  assert.match(layoutSource, /class="app-workspace"/)
  assert.match(layoutSource, /class="page app-main"/)
  assert.match(layoutSource, /\.app-sidebar[\s\S]*?overflow-y:\s*auto/)
  assert.match(layoutSource, /\.app-main[\s\S]*?overflow:\s*auto/)

  const pickerSource = readSource('../src/components/ScheduleConfigPicker.vue')
  assert.match(pickerSource, /detectBrowserTimezone/)
  assert.match(pickerSource, /previewBalanceScheduleNextRuns/)
  assert.match(pickerSource, /小月自动取月末/)
  assert.match(pickerSource, /previewSeq/)
  assert.match(pickerSource, /function emitCurrent\(\)[\s\S]*?cron_expr:\s*local\.cron_expr \?\? ''/)

  const progressCardSource = readSource('../src/components/AsyncBatchProgressCard.vue')
  assert.match(progressCardSource, /computeBatchProgressPercent/)
  assert.match(progressCardSource, /getProcessedUserCount/)
  assert.match(progressCardSource, /emit\('details'\)/)
  assert.match(progressCardSource, /emit\('dismiss'\)/)
  assert.match(progressCardSource, /v-if="!isActive && dismissible"/)

  const balViewSource = readSource('../src/views/AdminBalanceManagementView.vue')
  assert.match(balViewSource, /auditFilter\.action/)
  assert.match(balViewSource, /auditFilter\.timeRange/)
  assert.match(balViewSource, /daily_window_resets_at/)
  assert.match(balViewSource, /notifyBatchOutcome/)
  assert.match(balViewSource, /trackedBalanceRun/)
  assert.match(balViewSource, /trackedQuotaBatch/)
  assert.match(balViewSource, /cardQuotaSetBatch/)
  assert.match(balViewSource, /cardQuotaResetBatch/)
  assert.match(balViewSource, /syncCardQuotaBatch/)
  assert.match(balViewSource, /syncTrackedQuotaCardsFromItems/)
  assert.match(balViewSource, /AsyncBatchProgressCard/)
  assert.match(balViewSource, /balance_operation_in_progress/)
  assert.match(balViewSource, /platform_quota_batch_in_progress/)
  assert.match(balViewSource, /discoverActiveBalanceRun/)
  assert.match(balViewSource, /discoverActiveQuotaBatch/)
  assert.match(balViewSource, /runsListReqSeq/)
  assert.match(balViewSource, /runDetailsReqSeq/)
  assert.match(balViewSource, /resettingUserId/)
  assert.match(balViewSource, /resettingPlatformKey/)
  assert.match(balViewSource, /sync:\s*true/)
  assert.match(balViewSource, /onBeforeUnmount/)
  assert.match(balViewSource, /usersPage\.items/)
  assert.match(balViewSource, /usersListReqSeq/)
  assert.match(balViewSource, /onUsersPageSizeChange/)
  assert.match(balViewSource, /quotaMaintenanceForm/)
  assert.match(balViewSource, /saveQuotaMaintenanceRule/)
  assert.match(balViewSource, /triggerQuotaMaintenanceNow/)
  assert.match(balViewSource, /loadQuotaScheduleRule/)

  const statusTagSource = readSource('../src/components/StatusTag.vue')
  assert.match(statusTagSource, /skipped_all/)

  const pickerUserSource = readSource('../src/components/TargetUserPicker.vue')
  assert.match(pickerUserSource, /remoteSearchUsers/)
  assert.match(pickerUserSource, /hydrateMissingIDs/)
  assert.match(pickerUserSource, /seedUsers/)
  assert.match(pickerUserSource, /totalUsers/)

  const apiSource = readSource('../src/api/balanceMgmt.ts')
  assert.match(apiSource, /getBalanceOperationRun/)
  assert.match(apiSource, /getPlatformQuotaBatch/)
  assert.match(apiSource, /client_request_id\?:\s*string/)
  assert.match(apiSource, /UpstreamBalanceUsersPage/)
  assert.match(apiSource, /ids\?:\s*number\[\]/)
  assert.match(apiSource, /getPlatformQuotaScheduleRule/)
  assert.match(apiSource, /savePlatformQuotaScheduleRule/)
  assert.match(apiSource, /runPlatformQuotaScheduleRuleNow/)

  const oaViewSource = readSource('../src/views/AdminOAIntegrationView.vue')
  assert.match(oaViewSource, /\/api\/external\/oa\/balance\/monthly-stats/)
  assert.match(oaViewSource, /\/api\/external\/oa\/balance\/recharge/)
  assert.match(oaViewSource, /balance_status/)
  assert.match(oaViewSource, /quota_reset_detail_json/)
  assert.match(oaViewSource, /@closed="createdPlainSecret = ''"/)
  assert.match(oaViewSource, /openStandaloneDocs/)
  assert.match(oaViewSource, /copyFullMarkdownDocs/)
  assert.match(oaViewSource, /\/admin\/oa-integration\/docs/)

  const oaDocsViewSource = readSource('../src/views/AdminOAIntegrationDocsView.vue')
  assert.match(oaDocsViewSource, /OA_MONTHLY_STATS_PARAMS/)
  assert.match(oaDocsViewSource, /OA_MONTHLY_STATS_RESPONSE_FIELDS/)
  assert.match(oaDocsViewSource, /OA_RECHARGE_PARAMS/)
  assert.match(oaDocsViewSource, /OA_RECHARGE_RESPONSE_FIELDS/)
  assert.match(oaDocsViewSource, /buildOAExamples/)
  assert.match(oaDocsViewSource, /buildOAMarkdownDoc/)
  assert.match(oaDocsViewSource, /\.docs-toc[\s\S]*?position:\s*sticky/)
  assert.match(oaDocsViewSource, /\.doc-section[\s\S]*?scroll-margin-top:\s*16px/)
})

test('async progress helpers track active states and percentages safely', () => {
  assert.equal(isAsyncActiveStatus('pending'), true)
  assert.equal(isAsyncActiveStatus('running'), true)
  assert.equal(isAsyncActiveStatus('completed'), false)

  assert.equal(getProcessedUserCount({ succeeded_users: 5, failed_users: 1, skipped_users: 2 }), 8)
  assert.equal(computeBatchProgressPercent({ matched_users: 0, succeeded_users: 0 }), 0)
  assert.equal(computeBatchProgressPercent({ matched_users: 10, succeeded_users: 4, failed_users: 1, skipped_users: 0 }), 50)
  assert.equal(computeBatchProgressPercent({ matched_users: 10, succeeded_users: 15 }), 100)

  const id1 = generateClientRequestID('adhoc')
  const id2 = generateClientRequestID('adhoc')
  assert.match(id1, /^adhoc-/)
  assert.notEqual(id1, id2)
})

test('oaDocs exports accurate schemas, examples, and markdown export', () => {
  assert.equal(OA_ALLOWED_PLATFORMS.length, 13)
  assert.ok(OA_ALLOWED_PLATFORMS.includes('openai'))
  assert.ok(OA_ALLOWED_PLATFORMS.includes('antigravity'))
  assert.ok(OA_ALLOWED_PLATFORMS.includes('opencode_go'))
  assert.ok(OA_ALLOWED_PLATFORMS.includes('cline'))

  assert.deepEqual(
    OA_ENVELOPE_FIELDS.map((item) => item.field),
    ['code', 'message', 'reason', 'data'],
  )
  assert.ok(OA_MONTHLY_STATS_PARAMS.some((item) => item.name === 'email' && item.required))
  assert.ok(OA_MONTHLY_STATS_PARAMS.some((item) => item.name === 'timezone' && !item.required))

  const statsFields = OA_MONTHLY_STATS_RESPONSE_FIELDS.map((item) => item.field)
  for (const requiredField of [
    'data.email',
    'data.user_exists',
    'data.current_balance',
    'data.monthly_success_count',
    'data.monthly_success_amount',
  ]) {
    assert.ok(statsFields.includes(requiredField), `missing ${requiredField}`)
  }

  const rechargeParamNames = OA_RECHARGE_PARAMS.map((item) => item.name)
  for (const requiredParam of ['order_no', 'email', 'amount', 'reset_platform_quotas', 'reset_platforms', 'note']) {
    assert.ok(rechargeParamNames.includes(requiredParam), `missing ${requiredParam}`)
  }

  const rechargeFields = OA_RECHARGE_RESPONSE_FIELDS.map((item) => item.field)
  for (const requiredField of [
    'data.balance_status',
    'data.quota_reset_status',
    'data.quota_reset_results',
    'data.upstream_code',
    'data.monthly_success_count',
    'data.monthly_success_amount',
  ]) {
    assert.ok(rechargeFields.includes(requiredField), `missing ${requiredField}`)
  }

  const httpStatuses = new Set(OA_STATUS_ERROR_MATRIX.map((row) => row.httpStatus))
  for (const status of [200, 400, 401, 403, 404, 409, 413, 502]) {
    assert.ok(httpStatuses.has(status), `missing HTTP status ${status}`)
  }

  const examples = buildOAExamples('https://gift.example.com/')
  assert.match(examples.statsCurlGet, /https:\/\/gift\.example\.com\/api\/external\/oa\/balance\/monthly-stats/)
  assert.match(examples.rechargePartialJson, /partial_success_quota_reset_failed/)
  assert.match(examples.rechargeConflictJson, /order_no_parameter_mismatch/)

  const markdown = buildOAMarkdownDoc('https://gift.example.com/')
  assert.match(markdown, /https:\/\/gift\.example\.com\/api\/external\/oa\/balance\/monthly-stats/)
  assert.match(markdown, /data\.monthly_success_amount/)
  assert.match(markdown, /data\.quota_reset_results/)
  assert.match(markdown, /partial_success_quota_reset_failed/)
})
