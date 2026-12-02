<template>
  <div class="card-progress-box" :class="`card-progress-box--${statusModifier}`">
    <div class="card-progress-box__head">
      <div class="card-progress-box__meta">
        <strong>{{ title }}</strong>
        <StatusTag :status="batch.status" />
        <span class="card-progress-box__summary">{{ summaryText }}</span>
      </div>
      <div class="card-progress-box__actions">
        <el-button size="small" type="primary" plain @click="emit('details')">查看详情</el-button>
        <el-button v-if="!isActive && dismissible" size="small" text @click="emit('dismiss')">收起</el-button>
      </div>
    </div>

    <el-progress
      style="margin-top: 8px"
      :percentage="progressPercent"
      :status="progressBarStatus"
      :indeterminate="isIndeterminate"
      :stroke-width="8"
    />

    <div v-if="batch.error_message && !isActive" class="card-progress-box__error">
      {{ batch.error_message }}
    </div>
  </div>
</template>

<script setup lang="ts">
import { computed } from 'vue'
import StatusTag from '@/components/StatusTag.vue'
import { computeBatchProgressPercent, getProcessedUserCount, isAsyncActiveStatus } from '@/utils/balanceMgmt'

const props = withDefaults(
  defineProps<{
    batch: {
      id: number
      status: string
      matched_users: number
      succeeded_users: number
      failed_users: number
      skipped_users: number
      error_message?: string
    }
    title: string
    indeterminate?: boolean
    dismissible?: boolean
  }>(),
  {
    indeterminate: false,
    dismissible: true,
  },
)

const emit = defineEmits<{
  details: []
  dismiss: []
}>()

const isActive = computed(() => isAsyncActiveStatus(props.batch.status))
const processed = computed(() => getProcessedUserCount(props.batch))
const progressPercent = computed(() => {
  if (!isActive.value && props.batch.matched_users === 0) {
    return 100
  }
  return computeBatchProgressPercent(props.batch)
})

const isIndeterminate = computed(
  () => props.indeterminate || (isActive.value && (props.batch.status === 'pending' || props.batch.matched_users === 0)),
)

const progressBarStatus = computed(() => {
  if (isActive.value) return ''
  if (props.batch.status === 'completed') return 'success'
  if (props.batch.status === 'completed_with_failures') return 'warning'
  if (props.batch.status === 'failed') return 'exception'
  return ''
})

const statusModifier = computed(() => {
  if (isActive.value) return 'active'
  if (props.batch.status === 'completed') return 'success'
  if (props.batch.status === 'completed_with_failures') return 'warning'
  if (props.batch.status === 'failed') return 'danger'
  return 'default'
})

const summaryText = computed(() => {
  const b = props.batch
  if (b.status === 'pending') {
    return '排队等待后台执行中...'
  }
  if (b.status === 'running') {
    return `执行中：${processed.value} / ${b.matched_users}（成功 ${b.succeeded_users}，失败 ${b.failed_users}，跳过 ${b.skipped_users}）`
  }
  return `匹配 ${b.matched_users} 人：成功 ${b.succeeded_users}，失败 ${b.failed_users}，跳过 ${b.skipped_users}`
})
</script>

<style scoped>
.card-progress-box {
  margin-bottom: 14px;
  padding: 10px 12px;
  border-radius: 6px;
  border: 1px solid #dbeafe;
  background: #f8fafc;
}

.card-progress-box--success {
  border-color: #bbf7d0;
  background: #f0fdf4;
}

.card-progress-box--warning {
  border-color: #fde68a;
  background: #fffbeb;
}

.card-progress-box--danger {
  border-color: #fecaca;
  background: #fef2f2;
}

.card-progress-box__head {
  display: flex;
  align-items: center;
  justify-content: space-between;
  gap: 8px;
  flex-wrap: wrap;
}

.card-progress-box__meta {
  display: flex;
  align-items: center;
  gap: 8px;
  flex-wrap: wrap;
  font-size: 13px;
}

.card-progress-box__summary {
  color: #4b5563;
  font-size: 12.5px;
}

.card-progress-box__actions {
  display: flex;
  align-items: center;
  gap: 4px;
}

.card-progress-box__error {
  margin-top: 6px;
  font-size: 12px;
  color: #dc2626;
}
</style>
