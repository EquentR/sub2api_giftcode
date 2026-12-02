export interface ScheduleConfigFields {
  schedule_type: 'monthly' | 'weekly' | 'daily' | 'cron'
  timezone: string
  day_of_month: number
  weekday: number
  interval_value: number
  time_of_day: string
  anchor_date: string
  cron_expr: string
}

export type QuotaOpType = 'unchanged' | 'set' | 'clear'

export interface PlatformQuotaFormRow {
  platform: string
  dailyOp: QuotaOpType
  dailyValue: number | null
  weeklyOp: QuotaOpType
  weeklyValue: number | null
  monthlyOp: QuotaOpType
  monthlyValue: number | null
}

export interface PlatformLimitDimensionPayload {
  op: QuotaOpType
  value?: number
}

export interface PlatformQuotaPatchPayload {
  platform: string
  daily: PlatformLimitDimensionPayload
  weekly: PlatformLimitDimensionPayload
  monthly: PlatformLimitDimensionPayload
}

export const COMMON_TIMEZONES = [
  { label: 'Asia/Shanghai (UTC+8 中国标准时间)', value: 'Asia/Shanghai' },
  { label: 'Asia/Tokyo (UTC+9)', value: 'Asia/Tokyo' },
  { label: 'Asia/Singapore (UTC+8)', value: 'Asia/Singapore' },
  { label: 'UTC (协调世界时)', value: 'UTC' },
  { label: 'Europe/London (伦敦)', value: 'Europe/London' },
  { label: 'America/New_York (美东)', value: 'America/New_York' },
  { label: 'America/Los_Angeles (美西)', value: 'America/Los_Angeles' },
]

export const WEEKDAY_OPTIONS = [
  { label: '周一', value: 1 },
  { label: '周二', value: 2 },
  { label: '周三', value: 3 },
  { label: '周四', value: 4 },
  { label: '周五', value: 5 },
  { label: '周六', value: 6 },
  { label: '周日', value: 7 },
]

export const PLATFORM_LABELS: Record<string, string> = {
  openai: 'OpenAI',
  anthropic: 'Anthropic',
  gemini: 'Gemini',
  antigravity: 'Antigravity',
  grok: 'Grok',
  kimi: 'Kimi',
  zhipu: 'Zhipu (智谱)',
  deepseek: 'DeepSeek',
  minimax: 'MiniMax',
  opencode_go: 'OpenCode Go',
  typesafe: 'Typesafe',
  command_code: 'Command Code',
  cline: 'Cline',
}

export function platformDisplayName(platform: string): string {
  const key = platform?.toLowerCase?.() ?? ''
  return PLATFORM_LABELS[key] ?? platform
}

export function detectBrowserTimezone(): string {
  try {
    const tz = Intl.DateTimeFormat().resolvedOptions().timeZone?.trim()
    if (!tz || tz.toLowerCase() === 'local') {
      return 'Asia/Shanghai'
    }
    return tz
  } catch {
    return 'Asia/Shanghai'
  }
}

export function todayDateString(timezone: string): string {
  try {
    const parts = new Intl.DateTimeFormat('en-CA', {
      timeZone: timezone || 'Asia/Shanghai',
      year: 'numeric',
      month: '2-digit',
      day: '2-digit',
    }).formatToParts(new Date())
    const year = parts.find((p) => p.type === 'year')?.value ?? '2026'
    const month = parts.find((p) => p.type === 'month')?.value ?? '01'
    const day = parts.find((p) => p.type === 'day')?.value ?? '01'
    return `${year}-${month}-${day}`
  } catch {
    return new Date().toISOString().slice(0, 10)
  }
}

export function formatBalanceModeLabel(mode: string): string {
  switch (mode) {
    case 'reset_set':
      return '重置覆盖'
    case 'add':
      return '累计下发'
    case 'reclaim_zero':
      return '回收清零'
    default:
      return mode
  }
}

export function formatTriggerTypeLabel(trigger: string): string {
  switch (trigger) {
    case 'scheduled':
      return '定时触发'
    case 'manual_rule':
      return '手动触发规则'
    case 'manual_adhoc':
      return '手动一次性执行'
    default:
      return trigger
  }
}

export function formatScheduleSummary(cfg: ScheduleConfigFields): string {
  const tz = cfg.timezone || 'Asia/Shanghai'
  const tod = cfg.time_of_day || '00:00:00'
  switch (cfg.schedule_type) {
    case 'monthly':
      return `每月 ${cfg.day_of_month} 日（小月自适应月末）${tod} · ${tz}`
    case 'weekly': {
      const wd = WEEKDAY_OPTIONS.find((item) => item.value === cfg.weekday)?.label ?? `周${cfg.weekday}`
      return `每 ${Math.max(1, cfg.interval_value || 1)} 周 ${wd} ${tod} · ${tz}`
    }
    case 'daily':
      return `每 ${Math.max(1, cfg.interval_value || 1)} 天 ${tod} · ${tz}`
    case 'cron':
      return `Cron: ${cfg.cron_expr} · ${tz}`
    default:
      return `${cfg.schedule_type} · ${tz}`
  }
}

function toDimensionPayload(op: QuotaOpType, value: number | null): PlatformLimitDimensionPayload {
  if (op === 'set') {
    return { op: 'set', value: Number(value ?? 0) }
  }
  return { op }
}

export function buildPlatformQuotaPatchPayload(rows: PlatformQuotaFormRow[]): PlatformQuotaPatchPayload[] {
  return rows.map((row) => ({
    platform: row.platform,
    daily: toDimensionPayload(row.dailyOp, row.dailyValue),
    weekly: toDimensionPayload(row.weeklyOp, row.weeklyValue),
    monthly: toDimensionPayload(row.monthlyOp, row.monthlyValue),
  }))
}

export function formatDateTime(raw?: string | null): string {
  if (!raw) return '-'
  const parsed = new Date(raw)
  if (Number.isNaN(parsed.getTime())) return raw
  return parsed.toLocaleString('zh-CN', { hour12: false })
}

export function isAsyncActiveStatus(status?: string | null): boolean {
  return status === 'pending' || status === 'running'
}

export interface AsyncBatchProgressShape {
  matched_users?: number
  succeeded_users?: number
  failed_users?: number
  skipped_users?: number
}

export function getProcessedUserCount(row?: AsyncBatchProgressShape | null): number {
  if (!row) return 0
  return Math.max(0, (row.succeeded_users ?? 0) + (row.failed_users ?? 0) + (row.skipped_users ?? 0))
}

export function computeBatchProgressPercent(row?: AsyncBatchProgressShape | null): number {
  if (!row || !row.matched_users || row.matched_users <= 0) {
    return 0
  }
  const done = getProcessedUserCount(row)
  return Math.min(100, Math.max(0, Math.round((done / row.matched_users) * 100)))
}

export function generateClientRequestID(prefix = 'req'): string {
  if (typeof globalThis.crypto?.randomUUID === 'function') {
    return `${prefix}-${globalThis.crypto.randomUUID()}`
  }
  return `${prefix}-${Date.now().toString(36)}-${Math.random().toString(36).slice(2, 10)}`
}
