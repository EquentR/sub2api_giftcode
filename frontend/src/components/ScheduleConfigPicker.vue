<template>
  <div class="schedule-picker">
    <el-form-item label="任务周期" required>
      <el-radio-group v-model="local.schedule_type" @change="onConfigChange">
        <el-radio value="monthly">按月运行</el-radio>
        <el-radio value="weekly">按周运行</el-radio>
        <el-radio value="daily">按天运行</el-radio>
        <el-radio value="cron">自定义 Cron</el-radio>
      </el-radio-group>
    </el-form-item>

    <el-form-item v-if="local.schedule_type === 'monthly'" label="执行规则" required>
      <div class="inline-sentence">
        <span>每月第</span>
        <el-input-number v-model="local.day_of_month" :min="1" :max="31" controls-position="right" style="width: 105px" @change="onConfigChange" />
        <span>日（小月自动取月末），在</span>
        <el-time-picker
          v-model="local.time_of_day"
          format="HH:mm:ss"
          value-format="HH:mm:ss"
          :clearable="false"
          style="width: 130px"
          @change="onConfigChange"
        />
        <span>执行</span>
      </div>
    </el-form-item>

    <template v-else-if="local.schedule_type === 'weekly'">
      <el-form-item label="执行规则" required>
        <div class="inline-sentence">
          <span>每</span>
          <el-input-number v-model="local.interval_value" :min="1" :max="52" controls-position="right" style="width: 100px" @change="onConfigChange" />
          <span>周的</span>
          <el-select v-model="local.weekday" style="width: 105px" @change="onConfigChange">
            <el-option v-for="wd in WEEKDAY_OPTIONS" :key="wd.value" :label="wd.label" :value="wd.value" />
          </el-select>
          <span>，在</span>
          <el-time-picker
            v-model="local.time_of_day"
            format="HH:mm:ss"
            value-format="HH:mm:ss"
            :clearable="false"
            style="width: 130px"
            @change="onConfigChange"
          />
          <span>执行</span>
        </div>
      </el-form-item>
      <el-form-item label="起始基准日">
        <div class="inline-sentence">
          <el-date-picker
            v-model="local.anchor_date"
            type="date"
            value-format="YYYY-MM-DD"
            placeholder="选择起始周日期"
            :clearable="false"
            style="width: 165px"
            @change="onConfigChange"
          />
          <span class="muted">用于计算“每 x 周”间隔的起始基准周</span>
        </div>
      </el-form-item>
    </template>

    <template v-else-if="local.schedule_type === 'daily'">
      <el-form-item label="执行规则" required>
        <div class="inline-sentence">
          <span>每</span>
          <el-input-number v-model="local.interval_value" :min="1" :max="365" controls-position="right" style="width: 105px" @change="onConfigChange" />
          <span>天，在</span>
          <el-time-picker
            v-model="local.time_of_day"
            format="HH:mm:ss"
            value-format="HH:mm:ss"
            :clearable="false"
            style="width: 130px"
            @change="onConfigChange"
          />
          <span>执行</span>
        </div>
      </el-form-item>
      <el-form-item label="起始基准日">
        <div class="inline-sentence">
          <el-date-picker
            v-model="local.anchor_date"
            type="date"
            value-format="YYYY-MM-DD"
            placeholder="选择起始日期"
            :clearable="false"
            style="width: 165px"
            @change="onConfigChange"
          />
          <span class="muted">用于计算“每 x 天”间隔的基准日期</span>
        </div>
      </el-form-item>
    </template>

    <el-form-item v-else label="Cron 表达式" required>
      <div style="width: 100%">
        <el-input
          v-model="local.cron_expr"
          placeholder="例如：0 0 0 1 * *（每月1日 00:00:00）或 0 0 1 * *"
          @input="onConfigChange"
        />
        <div class="muted field-note">支持 6 字段秒级 Cron（秒 分 时 日 月 周）以及标准 5 字段 Cron（分 时 日 月 周）。</div>
      </div>
    </el-form-item>

    <el-form-item label="执行时区" required>
      <div class="inline-sentence" style="width: 100%">
        <el-select
          v-model="local.timezone"
          filterable
          allow-create
          default-first-option
          placeholder="选择或输入 IANA 时区"
          style="width: 300px"
          @change="onConfigChange"
        >
          <el-option v-for="tz in timezoneOptions" :key="tz.value" :label="tz.label" :value="tz.value" />
        </el-select>
        <el-button size="small" plain @click="useBrowserTimezone">使用浏览器时区 ({{ browserTimezone }})</el-button>
      </div>
    </el-form-item>

    <el-divider style="margin: 14px 0" />
    <div class="preview-section">
      <div class="preview-title">
        最近 5 次预计运行时间 ({{ local.timezone || browserTimezone }}):
        <span v-if="previewLoading" class="muted" style="font-weight: 400; margin-left: 6px">计算中...</span>
      </div>
      <el-alert v-if="previewError" :title="previewError" type="error" :closable="false" show-icon />
      <div v-else-if="nextRuns.length > 0" class="preview-list">
        <div v-for="(item, idx) in nextRuns" :key="idx" class="preview-item">
          <span class="preview-index">#{{ idx + 1 }}</span>
          <span class="preview-time">{{ item.formatted_local }}</span>
          <el-tag size="small" effect="plain">{{ item.weekday }}</el-tag>
        </div>
      </div>
      <div v-else class="muted">暂无预览结果</div>
    </div>
  </div>
</template>

<script setup lang="ts">
import { computed, onBeforeUnmount, onMounted, reactive, ref, watch } from 'vue'
import { previewBalanceScheduleNextRuns, type BalanceScheduleNextRunPreview } from '@/api/balanceMgmt'
import {
  COMMON_TIMEZONES,
  detectBrowserTimezone,
  todayDateString,
  WEEKDAY_OPTIONS,
  type ScheduleConfigFields,
} from '@/utils/balanceMgmt'

const props = defineProps<{
  modelValue: ScheduleConfigFields
}>()

const emit = defineEmits<{
  (e: 'update:modelValue', value: ScheduleConfigFields): void
}>()

const browserTimezone = detectBrowserTimezone()

const local = reactive<ScheduleConfigFields>({
  schedule_type: props.modelValue.schedule_type || 'monthly',
  timezone: props.modelValue.timezone || browserTimezone,
  day_of_month: props.modelValue.day_of_month || 1,
  weekday: props.modelValue.weekday || 1,
  interval_value: props.modelValue.interval_value || 1,
  time_of_day: props.modelValue.time_of_day || '00:00:00',
  anchor_date: props.modelValue.anchor_date || todayDateString(props.modelValue.timezone || browserTimezone),
  cron_expr: props.modelValue.cron_expr || '0 0 0 1 * *',
})

const nextRuns = ref<BalanceScheduleNextRunPreview[]>([])
const previewLoading = ref(false)
const previewError = ref('')
let debounceTimer: ReturnType<typeof setTimeout> | undefined
let previewSeq = 0

const timezoneOptions = computed(() => {
  const list = [...COMMON_TIMEZONES]
  const current = local.timezone?.trim()
  if (current && !list.some((item) => item.value === current)) {
    list.unshift({ label: `${current} (当前选择)`, value: current })
  }
  if (browserTimezone && !list.some((item) => item.value === browserTimezone)) {
    list.unshift({ label: `${browserTimezone} (浏览器时区)`, value: browserTimezone })
  }
  return list
})

watch(
  () => props.modelValue,
  (val) => {
    if (!val) return
    const nextTz = val.timezone ?? browserTimezone
    const changed =
      local.schedule_type !== val.schedule_type ||
      local.timezone !== nextTz ||
      local.day_of_month !== val.day_of_month ||
      local.weekday !== val.weekday ||
      local.interval_value !== val.interval_value ||
      local.time_of_day !== val.time_of_day ||
      local.anchor_date !== val.anchor_date ||
      local.cron_expr !== val.cron_expr
    if (!changed) return
    local.schedule_type = val.schedule_type || 'monthly'
    local.timezone = val.timezone ?? browserTimezone
    local.day_of_month = val.day_of_month || 1
    local.weekday = val.weekday || 1
    local.interval_value = val.interval_value || 1
    local.time_of_day = val.time_of_day || '00:00:00'
    local.anchor_date = val.anchor_date || todayDateString(nextTz)
    local.cron_expr = val.cron_expr ?? ''
    schedulePreview()
  },
  { deep: true },
)

function emitCurrent() {
  emit('update:modelValue', {
    schedule_type: local.schedule_type,
    timezone: local.timezone ?? browserTimezone,
    day_of_month: Number(local.day_of_month || 1),
    weekday: Number(local.weekday || 1),
    interval_value: Number(local.interval_value || 1),
    time_of_day: local.time_of_day || '00:00:00',
    anchor_date: local.anchor_date || todayDateString(local.timezone || browserTimezone),
    cron_expr: local.cron_expr ?? '',
  })
}

function onConfigChange() {
  if (!local.anchor_date) {
    local.anchor_date = todayDateString(local.timezone || browserTimezone)
  }
  emitCurrent()
  schedulePreview()
}

function useBrowserTimezone() {
  local.timezone = browserTimezone
  onConfigChange()
}

function schedulePreview() {
  if (debounceTimer) clearTimeout(debounceTimer)
  debounceTimer = setTimeout(() => {
    void refreshPreview()
  }, 180)
}

async function refreshPreview() {
  const seq = ++previewSeq
  previewLoading.value = true
  previewError.value = ''
  try {
    const res = await previewBalanceScheduleNextRuns({
      schedule_type: local.schedule_type,
      timezone: local.timezone?.trim() || browserTimezone,
      day_of_month: Number(local.day_of_month || 1),
      weekday: Number(local.weekday || 1),
      interval_value: Number(local.interval_value || 1),
      time_of_day: local.time_of_day || '00:00:00',
      anchor_date: local.anchor_date || todayDateString(local.timezone || browserTimezone),
      cron_expr: local.cron_expr?.trim() || '',
    })
    if (seq !== previewSeq) return
    nextRuns.value = res.next_runs ?? []
  } catch (err: any) {
    if (seq !== previewSeq) return
    nextRuns.value = []
    previewError.value = err?.message || '无法解析当前调度配置'
  } finally {
    if (seq === previewSeq) {
      previewLoading.value = false
    }
  }
}

onMounted(() => {
  void refreshPreview()
})

onBeforeUnmount(() => {
  if (debounceTimer) clearTimeout(debounceTimer)
})
</script>

<style scoped>
.inline-sentence {
  display: flex;
  flex-wrap: wrap;
  align-items: center;
  gap: 8px;
}

.field-note {
  font-size: 12px;
  margin-top: 4px;
}

.preview-section {
  background: #f8fafc;
  border: 1px solid #e2e8f0;
  border-radius: 8px;
  padding: 12px 14px;
}

.preview-title {
  font-size: 13px;
  font-weight: 600;
  margin-bottom: 8px;
}

.preview-list {
  display: flex;
  flex-direction: column;
  gap: 6px;
}

.preview-item {
  display: flex;
  align-items: center;
  gap: 10px;
  font-size: 13px;
}

.preview-index {
  color: #6b7280;
  font-family: ui-monospace, SFMono-Regular, Menlo, monospace;
  width: 24px;
}

.preview-time {
  font-family: ui-monospace, SFMono-Regular, Menlo, monospace;
  font-weight: 500;
}
</style>
