<template>
  <AppLayout title="OA 外部接入" subtitle="管理永久授权外部系统的 app_secret 密钥、OA 审批余额充值流水与全量接口调用日志">
    <el-tabs v-model="activeTab" class="surface section">
      <!-- Tab 1: app_secret 管理器 -->
      <el-tab-pane label="app_secret 管理" name="secrets">
        <div class="toolbar">
          <div>
            <div class="section-title">外部系统密钥管理器</div>
            <div class="muted">持有有效 app_secret 的外部 OA/审批系统可通过接口查询用户本月成功次数并下发余额充值。密钥仅在创建时展示一次明文。</div>
          </div>
          <div class="toolbar-actions">
            <el-button :icon="Document" type="info" plain @click="openStandaloneDocs">完整接入文档（独立页）</el-button>
            <el-button :icon="Refresh" :loading="loadingSecrets" @click="loadSecrets">刷新</el-button>
            <el-button type="primary" :icon="Plus" @click="openCreateSecretDialog">创建 app_secret</el-button>
          </div>
        </div>

        <el-collapse style="margin-bottom: 16px">
          <el-collapse-item title="快速接入摘要与示例（完整入参、响应结构与状态码解析请见独立文档页）" name="docs">
            <div class="doc-block">
              <div style="display: flex; align-items: center; justify-content: space-between; flex-wrap: wrap; gap: 8px; margin-bottom: 10px">
                <span><strong>鉴权方式：</strong>请求头传入 <code>X-App-Secret: sk_oa_xxx</code>（或 <code>Authorization: Bearer sk_oa_xxx</code>）。</span>
                <div style="display: flex; gap: 8px; flex-wrap: wrap">
                  <el-button size="small" :icon="DocumentCopy" @click="copyFullMarkdownDocs">复制完整 Markdown 文档</el-button>
                  <el-button size="small" type="primary" plain :icon="Document" @click="openStandaloneDocs">进入完整独立文档页</el-button>
                </div>
              </div>
              <p><strong>接口 1 · 查询用户本自然月 OA 成功次数/金额与实时余额：</strong></p>
              <pre class="code-pre">curl -G "{{ originURL }}/api/external/oa/balance/monthly-stats" \
  -H "X-App-Secret: &lt;YOUR_APP_SECRET&gt;" \
  --data-urlencode "email=user@example.com"</pre>
              <p class="muted" style="margin: 6px 0 12px">返回 <code>data</code>：包含 <code>user_exists</code>、<code>user_status</code>、<code>current_balance</code>、<code>monthly_success_count</code>（成功笔数）与 <code>monthly_success_amount</code>（累计成功金额）。</p>
              <p><strong>接口 2 · OA 审批通过后执行余额充值（可选重置全部平台限额）：</strong></p>
              <pre class="code-pre">curl -X POST "{{ originURL }}/api/external/oa/balance/recharge" \
  -H "Content-Type: application/json" \
  -H "X-App-Secret: &lt;YOUR_APP_SECRET&gt;" \
  -d '{
    "order_no": "OA-20261201-000123",
    "email": "user@example.com",
    "amount": 50.0,
    "reset_platform_quotas": true,
    "note": "OA 流程审批通过"
  }'</pre>
              <p class="muted" style="margin: 6px 0 0">返回 <code>data</code>：包含 <code>idempotent_replay</code>、<code>status</code>（<code>succeeded</code>/<code>partial_success</code>/<code>failed</code>）、<code>upstream_code</code>、<code>balance_status</code>、<code>quota_reset_status</code>、<code>quota_reset_results[]</code> 与更新后的月度次数/金额。</p>
            </div>
          </el-collapse-item>
        </el-collapse>

        <el-table :data="secrets" stripe size="small" style="width: 100%">
          <el-table-column prop="id" label="ID" width="65" />
          <el-table-column prop="name" label="名称" min-width="150" />
          <el-table-column prop="description" label="备注说明" min-width="190" show-overflow-tooltip />
          <el-table-column prop="secret_prefix" label="密钥前缀" width="165">
            <template #default="{ row }"><code>{{ row.secret_prefix }}</code></template>
          </el-table-column>
          <el-table-column label="状态" width="105">
            <template #default="{ row }"><StatusTag :status="row.status" /></template>
          </el-table-column>
          <el-table-column label="启停控制" width="105">
            <template #default="{ row }">
              <el-switch
                :model-value="row.status === 'active'"
                :disabled="row.status === 'revoked'"
                @change="(val: unknown) => onToggleSecretStatus(row, Boolean(val))"
              />
            </template>
          </el-table-column>
          <el-table-column label="最近调用" min-width="165">
            <template #default="{ row }">{{ formatDateTime(row.last_used_at) }}</template>
          </el-table-column>
          <el-table-column label="创建时间" min-width="165">
            <template #default="{ row }">{{ formatDateTime(row.created_at) }}</template>
          </el-table-column>
          <el-table-column label="操作" width="220" fixed="right">
            <template #default="{ row }">
              <el-button size="small" :icon="Edit" @click="openEditSecretDialog(row)">编辑</el-button>
              <el-button v-if="row.status !== 'revoked'" size="small" type="warning" plain @click="onRevokeSecret(row)">吊销</el-button>
              <el-button size="small" type="danger" plain :icon="Delete" @click="onDeleteSecret(row)">删除</el-button>
            </template>
          </el-table-column>
        </el-table>
      </el-tab-pane>

      <!-- Tab 2: OA 充值流水 -->
      <el-tab-pane label="OA 充值记录" name="recharges">
        <div class="toolbar">
          <div class="toolbar-actions">
            <el-input v-model="rechargeFilter.order_no" clearable placeholder="OA 单号" style="width: 170px" @keyup.enter="loadRecharges(1)" />
            <el-input v-model="rechargeFilter.email" clearable placeholder="用户邮箱" style="width: 190px" @keyup.enter="loadRecharges(1)" />
            <el-input v-model="rechargeFilter.month" clearable placeholder="月份 YYYY-MM" style="width: 130px" @keyup.enter="loadRecharges(1)" />
            <el-select v-model="rechargeFilter.status" clearable placeholder="状态" style="width: 130px" @change="loadRecharges(1)">
              <el-option label="成功" value="succeeded" />
              <el-option label="部分成功" value="partial_success" />
              <el-option label="失败" value="failed" />
            </el-select>
            <el-select v-model="rechargeFilter.app_secret_id" clearable placeholder="来源密钥" style="width: 150px" @change="loadRecharges(1)">
              <el-option v-for="sec in secrets" :key="sec.id" :label="sec.name" :value="sec.id" />
            </el-select>
            <el-button type="primary" :icon="Search" @click="loadRecharges(1)">查询</el-button>
          </div>
          <el-button :icon="Refresh" @click="loadRecharges(rechargeFilter.page)">刷新</el-button>
        </div>

        <el-table :data="rechargesPage.items" stripe size="small" style="width: 100%">
          <el-table-column prop="order_no" label="OA 单号" min-width="180" />
          <el-table-column prop="app_secret_name_snapshot" label="来源系统" width="135" />
          <el-table-column prop="email" label="用户邮箱" min-width="190" />
          <el-table-column label="金额 (USD)" width="110">
            <template #default="{ row }">${{ Number(row.amount).toFixed(2) }}</template>
          </el-table-column>
          <el-table-column prop="upstream_code" label="上游码" min-width="170">
            <template #default="{ row }"><code>{{ row.upstream_code || '-' }}</code></template>
          </el-table-column>
          <el-table-column label="余额状态" width="95">
            <template #default="{ row }"><StatusTag :status="row.balance_status" /></template>
          </el-table-column>
          <el-table-column label="限额重置" width="120">
            <template #default="{ row }">
              <div style="display: flex; align-items: center; gap: 6px">
                <StatusTag :status="row.quota_reset_status" />
                <el-button
                  v-if="row.reset_platform_quotas"
                  link
                  type="primary"
                  size="small"
                  @click="openRechargeQuotaDetail(row)"
                >
                  详情
                </el-button>
              </div>
            </template>
          </el-table-column>
          <el-table-column label="总状态" width="105">
            <template #default="{ row }"><StatusTag :status="row.status" /></template>
          </el-table-column>
          <el-table-column prop="error_message" label="错误" min-width="180" show-overflow-tooltip />
          <el-table-column label="时间" width="165">
            <template #default="{ row }">{{ formatDateTime(row.created_at) }}</template>
          </el-table-column>
        </el-table>

        <el-pagination
          v-if="rechargesPage.total > 0"
          class="list-pagination"
          layout="total, prev, pager, next"
          :total="rechargesPage.total"
          :current-page="rechargesPage.page"
          :page-size="rechargesPage.page_size"
          @current-change="loadRecharges"
        />
      </el-tab-pane>

      <!-- Tab 3: 接口调用日志 -->
      <el-tab-pane label="接口调用日志" name="logs">
        <div class="toolbar">
          <div class="toolbar-actions">
            <el-select v-model="callLogFilter.app_secret_id" clearable placeholder="来源密钥" style="width: 150px" @change="loadCallLogs(1)">
              <el-option v-for="sec in secrets" :key="sec.id" :label="sec.name" :value="sec.id" />
            </el-select>
            <el-input v-model="callLogFilter.order_no" clearable placeholder="OA 单号" style="width: 165px" @keyup.enter="loadCallLogs(1)" />
            <el-input v-model="callLogFilter.email" clearable placeholder="目标邮箱" style="width: 185px" @keyup.enter="loadCallLogs(1)" />
            <el-select v-model="callLogFilter.result_status" clearable placeholder="结果状态" style="width: 135px" @change="loadCallLogs(1)">
              <el-option label="成功" value="succeeded" />
              <el-option label="幂等重放" value="idempotent_replay" />
              <el-option label="部分成功" value="partial_success" />
              <el-option label="参数错误" value="bad_request" />
              <el-option label="鉴权失败" value="auth_failed" />
              <el-option label="失败" value="failed" />
            </el-select>
            <el-input v-model="callLogFilter.http_status" clearable placeholder="HTTP 状态码" style="width: 115px" @keyup.enter="loadCallLogs(1)" />
            <el-button type="primary" :icon="Search" @click="loadCallLogs(1)">查询</el-button>
          </div>
          <el-button :icon="Refresh" @click="loadCallLogs(callLogFilter.page)">刷新</el-button>
        </div>

        <el-table :data="callLogsPage.items" stripe size="small" style="width: 100%">
          <el-table-column label="时间" width="165">
            <template #default="{ row }">{{ formatDateTime(row.created_at) }}</template>
          </el-table-column>
          <el-table-column label="密钥" width="130">
            <template #default="{ row }">{{ row.app_secret_name || '-' }}</template>
          </el-table-column>
          <el-table-column label="接口" min-width="230">
            <template #default="{ row }"><code>{{ row.http_method }} {{ row.endpoint }}</code></template>
          </el-table-column>
          <el-table-column prop="order_no" label="单号" width="150" show-overflow-tooltip />
          <el-table-column prop="target_email" label="邮箱" min-width="170" show-overflow-tooltip />
          <el-table-column prop="http_status" label="HTTP" width="70" />
          <el-table-column label="结果" width="105">
            <template #default="{ row }"><StatusTag :status="row.result_status" /></template>
          </el-table-column>
          <el-table-column label="耗时" width="85">
            <template #default="{ row }">{{ row.duration_ms }}ms</template>
          </el-table-column>
          <el-table-column prop="client_ip" label="IP" width="120" />
          <el-table-column prop="error_message" label="错误详情" min-width="190" show-overflow-tooltip />
        </el-table>

        <el-pagination
          v-if="callLogsPage.total > 0"
          class="list-pagination"
          layout="total, prev, pager, next"
          :total="callLogsPage.total"
          :current-page="callLogsPage.page"
          :page-size="callLogsPage.page_size"
          @current-change="loadCallLogs"
        />
      </el-tab-pane>
    </el-tabs>

    <!-- 创建/编辑密钥弹窗 -->
    <el-dialog v-model="secretDialogVisible" :title="editingSecretId ? '编辑 app_secret' : '创建 app_secret'" width="min(520px, calc(100vw - 24px))">
      <el-form label-width="90px" @submit.prevent>
        <el-form-item label="系统名称" required>
          <el-input v-model="secretForm.name" maxlength="80" placeholder="例如：企业 OA 审批系统" />
        </el-form-item>
        <el-form-item label="备注说明">
          <el-input v-model="secretForm.description" type="textarea" :rows="3" maxlength="255" placeholder="用途、负责人或接入环境说明" />
        </el-form-item>
      </el-form>
      <template #footer>
        <el-button @click="secretDialogVisible = false">取消</el-button>
        <el-button type="primary" :loading="savingSecret" @click="saveSecret">保存</el-button>
      </template>
    </el-dialog>

    <!-- 一次性明文展示弹窗 -->
    <el-dialog v-model="createdSecretModalVisible" title="app_secret 创建成功（仅展示一次）" width="min(560px, calc(100vw - 24px))" :close-on-click-modal="false" @closed="createdPlainSecret = ''">
      <el-alert title="请立即复制并妥善保存此密钥，关闭弹窗后服务端将不再保留或展示明文！" type="warning" :closable="false" style="margin-bottom: 14px" />
      <el-input :model-value="createdPlainSecret" readonly>
        <template #append>
          <el-button @click="copyCreatedSecret">复制密钥</el-button>
        </template>
      </el-input>
      <template #footer>
        <el-button type="primary" @click="createdSecretModalVisible = false">我已妥善保存</el-button>
      </template>
    </el-dialog>

    <!-- 限额重置详情弹窗 -->
    <el-dialog v-model="quotaDetailModalVisible" :title="`限额重置详情 · ${activeRecharge?.order_no ?? ''}`" width="min(680px, calc(100vw - 24px))">
      <div v-if="activeRecharge" style="margin-bottom: 10px" class="muted">
        目标用户：{{ activeRecharge.email }} · 重置状态：<StatusTag :status="activeRecharge.quota_reset_status" />
      </div>
      <el-table :data="parsedRechargeQuotaResults" stripe size="small">
        <el-table-column label="平台" width="130">
          <template #default="{ row }">{{ platformDisplayName(row.platform) }}</template>
        </el-table-column>
        <el-table-column prop="window" label="窗口" width="100" />
        <el-table-column label="状态" width="95">
          <template #default="{ row }"><StatusTag :status="row.status" /></template>
        </el-table-column>
        <el-table-column prop="error" label="错误信息" min-width="200" show-overflow-tooltip />
      </el-table>
      <div v-if="parsedRechargeQuotaResults.length === 0" class="muted" style="padding: 12px 0">无窗口重置明细（可能该用户未配置匹配平台限额）。</div>
    </el-dialog>
  </AppLayout>
</template>

<script setup lang="ts">
import { computed, onMounted, reactive, ref } from 'vue'
import { useRouter } from 'vue-router'
import { Delete, Document, DocumentCopy, Edit, Plus, Refresh, Search } from '@element-plus/icons-vue'
import { ElMessage, ElMessageBox } from 'element-plus'
import AppLayout from '@/components/AppLayout.vue'
import StatusTag from '@/components/StatusTag.vue'
import {
  createOASecret,
  deleteOASecret,
  listOAAPICallLogs,
  listOABalanceRecharges,
  listOASecrets,
  revokeOASecret,
  setOASecretStatus,
  updateOASecret,
  type OAAPICallLog,
  type OAAppSecret,
  type OABalanceRecharge,
  type PaginatedResult,
} from '@/api/balanceMgmt'
import { formatDateTime, platformDisplayName } from '@/utils/balanceMgmt'
import { copyText } from '@/utils/clipboard'
import { buildOAMarkdownDoc } from '@/utils/oaDocs'

const router = useRouter()
const activeTab = ref('secrets')
const originURL = computed(() => (typeof window !== 'undefined' ? window.location.origin : 'https://your-host'))

function openStandaloneDocs() {
  void router.push('/admin/oa-integration/docs')
}

async function copyFullMarkdownDocs() {
  const ok = await copyText(buildOAMarkdownDoc(originURL.value))
  if (ok) {
    ElMessage.success('完整 Markdown 接口文档已复制到剪贴板')
  }
}

const secrets = ref<OAAppSecret[]>([])
const loadingSecrets = ref(false)
const secretDialogVisible = ref(false)
const editingSecretId = ref<number | null>(null)
const savingSecret = ref(false)
const secretForm = reactive({ name: '', description: '' })

const createdSecretModalVisible = ref(false)
const createdPlainSecret = ref('')
const quotaDetailModalVisible = ref(false)
const activeRecharge = ref<OABalanceRecharge | null>(null)
const parsedRechargeQuotaResults = computed(() => {
  const raw = activeRecharge.value?.quota_reset_detail_json
  if (!raw) return [] as Array<{ platform: string; window: string; status: string; error?: string }>
  try {
    const parsed = JSON.parse(raw)
    return Array.isArray(parsed) ? parsed : []
  } catch {
    return []
  }
})

function openRechargeQuotaDetail(rec: OABalanceRecharge) {
  activeRecharge.value = rec
  quotaDetailModalVisible.value = true
}

const rechargesPage = ref<PaginatedResult<OABalanceRecharge>>({ items: [], total: 0, page: 1, page_size: 15, pages: 0 })
const rechargeFilter = reactive({
  order_no: '',
  email: '',
  month: '',
  status: '',
  app_secret_id: undefined as number | undefined,
  page: 1,
})

const callLogsPage = ref<PaginatedResult<OAAPICallLog>>({ items: [], total: 0, page: 1, page_size: 15, pages: 0 })
const callLogFilter = reactive({
  app_secret_id: undefined as number | undefined,
  order_no: '',
  email: '',
  result_status: '',
  http_status: '',
  page: 1,
})

async function loadSecrets() {
  loadingSecrets.value = true
  try {
    secrets.value = await listOASecrets()
  } catch (err: any) {
    ElMessage.error(err?.message || '加载 app_secret 列表失败')
  } finally {
    loadingSecrets.value = false
  }
}

async function loadRecharges(page = 1) {
  rechargeFilter.page = page
  try {
    rechargesPage.value = await listOABalanceRecharges({
      order_no: rechargeFilter.order_no.trim() || undefined,
      email: rechargeFilter.email.trim() || undefined,
      month: rechargeFilter.month.trim() || undefined,
      status: rechargeFilter.status || undefined,
      app_secret_id: rechargeFilter.app_secret_id,
      page,
      page_size: 15,
    })
  } catch (err: any) {
    ElMessage.error(err?.message || '加载 OA 充值记录失败')
  }
}

async function loadCallLogs(page = 1) {
  callLogFilter.page = page
  try {
    const parsedHTTP = Number(callLogFilter.http_status.trim())
    callLogsPage.value = await listOAAPICallLogs({
      app_secret_id: callLogFilter.app_secret_id,
      order_no: callLogFilter.order_no.trim() || undefined,
      email: callLogFilter.email.trim() || undefined,
      result_status: callLogFilter.result_status || undefined,
      http_status: Number.isInteger(parsedHTTP) && parsedHTTP > 0 ? parsedHTTP : undefined,
      page,
      page_size: 15,
    })
  } catch (err: any) {
    ElMessage.error(err?.message || '加载接口调用日志失败')
  }
}

function openCreateSecretDialog() {
  editingSecretId.value = null
  secretForm.name = ''
  secretForm.description = ''
  secretDialogVisible.value = true
}

function openEditSecretDialog(secret: OAAppSecret) {
  editingSecretId.value = secret.id
  secretForm.name = secret.name
  secretForm.description = secret.description
  secretDialogVisible.value = true
}

async function saveSecret() {
  if (!secretForm.name.trim()) {
    ElMessage.warning('请填写系统名称')
    return
  }
  savingSecret.value = true
  try {
    if (editingSecretId.value) {
      await updateOASecret(editingSecretId.value, {
        name: secretForm.name.trim(),
        description: secretForm.description.trim(),
      })
      ElMessage.success('密钥信息已更新')
    } else {
      const res = await createOASecret({
        name: secretForm.name.trim(),
        description: secretForm.description.trim(),
      })
      createdPlainSecret.value = res.plain_secret
      createdSecretModalVisible.value = true
    }
    secretDialogVisible.value = false
    await loadSecrets()
  } catch (err: any) {
    ElMessage.error(err?.message || '保存失败')
  } finally {
    savingSecret.value = false
  }
}

async function copyCreatedSecret() {
  const ok = await copyText(createdPlainSecret.value)
  if (ok) {
    ElMessage.success('已复制到剪贴板')
  }
}

async function onToggleSecretStatus(secret: OAAppSecret, active: boolean) {
  try {
    await setOASecretStatus(secret.id, active ? 'active' : 'disabled')
    ElMessage.success(active ? '密钥已启用' : '密钥已禁用')
    await loadSecrets()
  } catch (err: any) {
    ElMessage.error(err?.message || '状态更新失败')
  }
}

async function onRevokeSecret(secret: OAAppSecret) {
  try {
    await ElMessageBox.confirm(`确认永久吊销密钥「${secret.name}」吗？吊销后无法再恢复启用。`, '永久吊销确认', { type: 'error' })
  } catch {
    return
  }
  try {
    await revokeOASecret(secret.id)
    ElMessage.success('密钥已永久吊销')
    await loadSecrets()
  } catch (err: any) {
    ElMessage.error(err?.message || '吊销失败')
  }
}

async function onDeleteSecret(secret: OAAppSecret) {
  try {
    await ElMessageBox.confirm(`确认删除密钥「${secret.name}」吗？历史充值记录与调用日志仍会保留。`, '删除确认', { type: 'warning' })
  } catch {
    return
  }
  try {
    await deleteOASecret(secret.id)
    ElMessage.success('密钥已删除')
    await loadSecrets()
  } catch (err: any) {
    ElMessage.error(err?.message || '删除失败')
  }
}

onMounted(() => {
  void Promise.all([loadSecrets(), loadRecharges(1), loadCallLogs(1)])
})
</script>

<style scoped>
.section-title {
  font-size: 15px;
  font-weight: 700;
}

.toolbar-actions {
  display: flex;
  align-items: center;
  gap: 8px;
  flex-wrap: wrap;
}

.doc-block {
  font-size: 13px;
  line-height: 1.6;
}

.code-pre {
  background: #0f172a;
  color: #e2e8f0;
  padding: 10px 12px;
  border-radius: 6px;
  overflow-x: auto;
  font-size: 12px;
}
</style>
