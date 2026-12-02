import assert from 'node:assert/strict'
import { readFileSync } from 'node:fs'
import { dirname, resolve } from 'node:path'
import { fileURLToPath } from 'node:url'
import { test } from 'node:test'

import {
  buildPlatformQuotaPatchPayload,
  detectBrowserTimezone,
  formatBalanceModeLabel,
  formatScheduleSummary,
  PLATFORM_LABELS,
} from '../src/utils/balanceMgmt.ts'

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

  const layoutSource = readSource('../src/components/AppLayout.vue')
  assert.match(layoutSource, /index="\/admin\/balance-management"/)
  assert.match(layoutSource, /index="\/admin\/oa-integration"/)

  const pickerSource = readSource('../src/components/ScheduleConfigPicker.vue')
  assert.match(pickerSource, /detectBrowserTimezone/)
  assert.match(pickerSource, /previewBalanceScheduleNextRuns/)
  assert.match(pickerSource, /小月自动取月末/)
  assert.match(pickerSource, /previewSeq/)
  assert.match(pickerSource, /function emitCurrent\(\)[\s\S]*?cron_expr:\s*local\.cron_expr \?\? ''/)

  const balViewSource = readSource('../src/views/AdminBalanceManagementView.vue')
  assert.match(balViewSource, /auditFilter\.action/)
  assert.match(balViewSource, /auditFilter\.timeRange/)
  assert.match(balViewSource, /daily_window_resets_at/)
  assert.match(balViewSource, /notifyBatchOutcome/)

  const oaViewSource = readSource('../src/views/AdminOAIntegrationView.vue')
  assert.match(oaViewSource, /\/api\/external\/oa\/balance\/monthly-stats/)
  assert.match(oaViewSource, /\/api\/external\/oa\/balance\/recharge/)
  assert.match(oaViewSource, /balance_status/)
  assert.match(oaViewSource, /quota_reset_detail_json/)
  assert.match(oaViewSource, /@closed="createdPlainSecret = ''"/)
})
