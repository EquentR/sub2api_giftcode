<template>
  <div class="target-user-picker">
    <el-form-item label="目标用户范围" required>
      <div class="scope-row">
        <el-radio-group v-model="local.target_scope" @change="emitUpdate">
          <el-radio-button value="all">全量用户</el-radio-button>
          <el-radio-button value="selected">指定用户</el-radio-button>
        </el-radio-group>
        <el-tag type="info" effect="light">{{ scopeHintText }}</el-tag>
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
        remote
        reserve-keyword
        collapse-tags
        collapse-tags-tooltip
        :remote-method="remoteSearchUsers"
        :loading="searchingUsers"
        placeholder="输入邮箱、用户名或 ID 搜索并勾选目标用户"
        style="width: 100%"
        @visible-change="onDropdownVisibleChange"
        @change="emitUpdate"
      >
        <el-option
          v-for="user in displayOptions"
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
        remote
        reserve-keyword
        collapse-tags
        collapse-tags-tooltip
        :remote-method="remoteSearchUsers"
        :loading="searchingUsers"
        placeholder="输入邮箱、用户名或 ID 搜索要排除的用户"
        style="width: 100%"
        @visible-change="onDropdownVisibleChange"
        @change="emitUpdate"
      >
        <el-option
          v-for="user in displayOptions"
          :key="user.id"
          :label="userOptionLabel(user)"
          :value="user.id"
        />
      </el-select>
    </el-form-item>
  </div>
</template>

<script setup lang="ts">
import { computed, reactive, ref, watch } from 'vue'
import { listBalanceMgmtUsers, type TargetUserConfigPayload, type UpstreamBalanceUser } from '@/api/balanceMgmt'

const props = defineProps<{
  modelValue: TargetUserConfigPayload
  seedUsers?: UpstreamBalanceUser[]
  totalUsers?: number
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

const userCache = reactive<Record<number, UpstreamBalanceUser>>({})
const searchOptions = ref<UpstreamBalanceUser[]>([])
const searchingUsers = ref(false)
const attemptedIDs = new Set<number>()
let searchSeq = 0

function rememberUsers(list: UpstreamBalanceUser[]) {
  for (const user of list) {
    if (!user || !user.id) continue
    userCache[user.id] = user
    attemptedIDs.add(user.id)
  }
}

async function hydrateMissingIDs(ids: number[]) {
  const missing: number[] = []
  for (const id of ids) {
    if (id > 0 && !userCache[id] && !attemptedIDs.has(id)) {
      attemptedIDs.add(id)
      missing.push(id)
    }
  }
  for (let i = 0; i < missing.length; i += 50) {
    const chunk = missing.slice(i, i + 50)
    try {
      const res = await listBalanceMgmtUsers({ ids: chunk })
      rememberUsers(res.items ?? [])
    } catch {
      // Allow retry if transient error
      for (const id of chunk) {
        if (!userCache[id]) attemptedIDs.delete(id)
      }
    }
  }
}

async function remoteSearchUsers(query: string) {
  const seq = ++searchSeq
  searchingUsers.value = true
  try {
    const res = await listBalanceMgmtUsers({
      page: 1,
      page_size: 20,
      search: query.trim() || undefined,
    })
    if (seq !== searchSeq) {
      return
    }
    const items = res.items ?? []
    rememberUsers(items)
    searchOptions.value = items
  } catch {
    // Keep existing options on transient error
  } finally {
    if (seq === searchSeq) {
      searchingUsers.value = false
    }
  }
}

function onDropdownVisibleChange(visible: boolean) {
  if (visible && searchOptions.value.length === 0) {
    void remoteSearchUsers('')
  }
}

watch(
  () => props.seedUsers,
  (list) => {
    const safeList = list ?? []
    rememberUsers(safeList)
    if (searchOptions.value.length === 0 && safeList.length > 0) {
      searchOptions.value = [...safeList]
    }
  },
  { immediate: true, deep: true },
)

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

watch(
  [() => local.selected_user_ids, () => local.excluded_user_ids],
  ([selected, excluded]) => {
    void hydrateMissingIDs([...selected, ...excluded])
  },
  { immediate: true, deep: true },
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

const displayOptions = computed(() => {
  const activeIDs = local.target_scope === 'selected' ? local.selected_user_ids : local.excluded_user_ids
  const out: UpstreamBalanceUser[] = []
  const seen = new Set<number>()
  for (const id of activeIDs) {
    const cached = userCache[id]
    if (cached && !seen.has(cached.id)) {
      seen.add(cached.id)
      out.push(cached)
    }
  }
  for (const user of searchOptions.value) {
    if (!seen.has(user.id)) {
      seen.add(user.id)
      out.push(user)
    }
  }
  return out
})

function userOptionLabel(user: UpstreamBalanceUser): string {
  const name = user.username || user.email || `用户 ${user.id}`
  const tags: string[] = []
  if (user.role?.toLowerCase() === 'admin') tags.push('管理员')
  if (user.status?.toLowerCase() !== 'active') tags.push(user.status || '非活跃')
  const suffix = tags.length > 0 ? ` [${tags.join('/')}]` : ''
  return `${name} · ${user.email} (余额 $${Number(user.balance ?? 0).toFixed(2)})${suffix}`
}

const scopeHintText = computed(() => {
  if (local.target_scope === 'selected') {
    return `已指定 ${local.selected_user_ids.length} 人`
  }
  const total = typeof props.totalUsers === 'number' ? props.totalUsers : 0
  const base = total > 0 ? `总用户约 ${total} 人（执行时按过滤条件实时匹配）` : '全量范围（执行时按过滤条件实时匹配）'
  if (local.excluded_user_ids.length > 0) {
    return `${base} · 已手动排除 ${local.excluded_user_ids.length} 人`
  }
  return base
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
