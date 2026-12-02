<template>
  <div class="target-user-picker">
    <el-form-item label="目标用户范围" required>
      <div class="scope-row">
        <el-radio-group v-model="local.target_scope" @change="emitUpdate">
          <el-radio-button value="all">全量用户</el-radio-button>
          <el-radio-button value="selected">指定用户</el-radio-button>
        </el-radio-group>
        <el-tag type="info" effect="light">预计命中 {{ matchedCount }} 人</el-tag>
      </div>
    </el-form-item>

    <el-form-item label="过滤选项">
      <div class="checkbox-row">
        <el-checkbox v-model="local.exclude_admin" @change="emitUpdate">排除管理员 (admin)</el-checkbox>
        <el-checkbox v-model="local.exclude_disabled" @change="emitUpdate">排除禁用用户 (disabled)</el-checkbox>
      </div>
    </el-form-item>

    <el-form-item v-if="local.target_scope === 'selected'" label="勾选目标用户" required>
      <el-select
        v-model="local.selected_user_ids"
        multiple
        filterable
        collapse-tags
        collapse-tags-tooltip
        placeholder="按邮箱或用户名搜索并勾选目标用户"
        style="width: 100%"
        @change="emitUpdate"
      >
        <el-option
          v-for="user in users"
          :key="user.id"
          :label="userOptionLabel(user)"
          :value="user.id"
        />
      </el-select>
    </el-form-item>

    <el-form-item v-else label="手动排除用户（可选）">
      <el-select
        v-model="local.excluded_user_ids"
        multiple
        filterable
        collapse-tags
        collapse-tags-tooltip
        placeholder="选择要从全量中排除的用户"
        style="width: 100%"
        @change="emitUpdate"
      >
        <el-option
          v-for="user in users"
          :key="user.id"
          :label="userOptionLabel(user)"
          :value="user.id"
        />
      </el-select>
    </el-form-item>
  </div>
</template>

<script setup lang="ts">
import { computed, reactive, watch } from 'vue'
import type { TargetUserConfigPayload, UpstreamBalanceUser } from '@/api/balanceMgmt'

const props = defineProps<{
  modelValue: TargetUserConfigPayload
  users: UpstreamBalanceUser[]
}>()

const emit = defineEmits<{
  (e: 'update:modelValue', value: TargetUserConfigPayload): void
}>()

const local = reactive<TargetUserConfigPayload>({
  target_scope: props.modelValue.target_scope || 'all',
  exclude_admin: props.modelValue.exclude_admin ?? true,
  exclude_disabled: props.modelValue.exclude_disabled ?? true,
  selected_user_ids: [...(props.modelValue.selected_user_ids ?? [])],
  excluded_user_ids: [...(props.modelValue.excluded_user_ids ?? [])],
})

watch(
  () => props.modelValue,
  (val) => {
    if (!val) return
    local.target_scope = val.target_scope || 'all'
    local.exclude_admin = val.exclude_admin ?? true
    local.exclude_disabled = val.exclude_disabled ?? true
    local.selected_user_ids = [...(val.selected_user_ids ?? [])]
    local.excluded_user_ids = [...(val.excluded_user_ids ?? [])]
  },
  { deep: true },
)

function emitUpdate() {
  emit('update:modelValue', {
    target_scope: local.target_scope,
    exclude_admin: local.exclude_admin,
    exclude_disabled: local.exclude_disabled,
    selected_user_ids: local.target_scope === 'selected' ? [...local.selected_user_ids] : [],
    excluded_user_ids: local.target_scope === 'all' ? [...local.excluded_user_ids] : [],
  })
}

function userOptionLabel(user: UpstreamBalanceUser): string {
  const name = user.username || user.email || `用户 ${user.id}`
  const tags: string[] = []
  if (user.role?.toLowerCase() === 'admin') tags.push('管理员')
  if (user.status?.toLowerCase() !== 'active') tags.push(user.status || '非活跃')
  const suffix = tags.length > 0 ? ` [${tags.join('/')}]` : ''
  return `${name} · ${user.email} (余额 $${Number(user.balance ?? 0).toFixed(2)})${suffix}`
}

const matchedCount = computed(() => {
  const selectedSet = new Set(local.selected_user_ids)
  const excludedSet = new Set(local.excluded_user_ids)
  return props.users.filter((u) => {
    if (local.target_scope === 'all' && excludedSet.has(u.id)) return false
    if (local.target_scope === 'selected' && !selectedSet.has(u.id)) return false
    if (local.exclude_admin && u.role?.toLowerCase() === 'admin') return false
    if (local.exclude_disabled && u.status?.toLowerCase() !== 'active') return false
    return true
  }).length
})
</script>

<style scoped>
.scope-row {
  display: flex;
  align-items: center;
  flex-wrap: wrap;
  gap: 12px;
}

.checkbox-row {
  display: flex;
  flex-wrap: wrap;
  gap: 16px;
}
</style>
