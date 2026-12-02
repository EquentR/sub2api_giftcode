<template>
  <AppLayout title="OA 外部接入接口文档" subtitle="面向外部 OA / 审批系统的完整接入规范、入参解析、响应解析与错误码参考">
    <div class="surface section doc-toolbar">
      <div class="doc-toolbar__left">
        <el-button :icon="ArrowLeft" @click="goBack">返回 OA 外部接入</el-button>
        <el-tag type="info" effect="plain">Base URL: {{ originURL }}</el-tag>
        <el-tag type="success" effect="light">2 个外部接口 · 强幂等支持</el-tag>
      </div>
      <div class="doc-toolbar__right">
        <el-button :icon="DocumentCopy" @click="copyMarkdownDoc">复制完整 Markdown 文档</el-button>
        <el-button type="primary" plain :icon="FullScreen" @click="openNewTab">新标签页打开</el-button>
      </div>
    </div>

    <div class="docs-shell">
      <aside class="surface docs-toc">
        <div class="docs-toc__title">文档目录</div>
        <a href="#auth" class="docs-toc__link" @click.prevent="scrollTo('auth')">1. 鉴权与请求约束</a>
        <a href="#envelope" class="docs-toc__link" @click.prevent="scrollTo('envelope')">2. 全局响应结构</a>
        <a href="#monthly-stats" class="docs-toc__link" @click.prevent="scrollTo('monthly-stats')">3. 接口一：查询本月统计</a>
        <a href="#balance-recharge" class="docs-toc__link" @click.prevent="scrollTo('balance-recharge')">4. 接口二：审批后余额充值</a>
        <a href="#errors" class="docs-toc__link" @click.prevent="scrollTo('errors')">5. 状态码与 reason 速查</a>
        <a href="#best-practices" class="docs-toc__link" @click.prevent="scrollTo('best-practices')">6. OA 流程对接最佳实践</a>
      </aside>

      <div class="docs-content">
        <!-- 1. 鉴权 -->
        <section id="auth" class="surface section doc-section">
          <div class="doc-section__title">1. 鉴权与请求约束</div>
          <p class="doc-p">
            外部 OA 或审批系统需持管理员在「OA 外部接入」页面签发的永久授权密钥（格式 <code>sk_oa_&lt;64位hex&gt;</code>）。密钥仅在创建时展示一次明文，服务端只存 SHA-256 哈希；被停用（<code>disabled</code>）或吊销（<code>revoked</code>）后将返回 HTTP <code>403</code>。
          </p>
          <ul class="doc-list">
            <li><strong>方式一（推荐）：</strong>请求头传入 <code>X-App-Secret: sk_oa_xxx</code></li>
            <li><strong>方式二：</strong>请求头传入 <code>Authorization: Bearer sk_oa_xxx</code>（<code>Bearer</code> 后必须有空格或制表符，紧连无空格会被拒为 <code>401</code>）</li>
            <li><strong>方式三：</strong>POST JSON Body 中传入 <code>app_secret</code>（大小写不敏感，服务端记审计日志时会自动脱敏移除）</li>
            <li><strong>请求体大小上限：</strong>非 GET 请求最大 <strong>1 MiB</strong>（<code>1048576</code> 字节），超出返回 HTTP <code>413</code>。</li>
          </ul>
        </section>

        <!-- 2. 全局统一响应信封 -->
        <section id="envelope" class="surface section doc-section">
          <div class="doc-section__title">2. 全局统一响应结构（Envelope）</div>
          <p class="doc-p">
            所有 OA 外部接口均返回统一 JSON 信封。<strong>判断请求结果时请同时关注 HTTP 状态码、<code>code</code>、<code>reason</code> 与 <code>data</code></strong>：
          </p>
          <el-table :data="OA_ENVELOPE_FIELDS" border size="small">
            <el-table-column prop="field" label="外层字段" width="130">
              <template #default="{ row }"><code>{{ row.field }}</code></template>
            </el-table-column>
            <el-table-column prop="type" label="类型" width="100">
              <template #default="{ row }"><code>{{ row.type }}</code></template>
            </el-table-column>
            <el-table-column prop="presence" label="出现时机" width="210" />
            <el-table-column prop="description" label="详细解析" min-width="320" />
          </el-table>
        </section>

        <!-- 3. 接口一：monthly-stats -->
        <section id="monthly-stats" class="surface section doc-section">
          <div class="doc-endpoint-head">
            <div>
              <div class="doc-section__title" style="margin-bottom: 6px">3. 接口一：查询用户本自然月 OA 成功统计与实时余额</div>
              <div class="endpoint-badges">
                <el-tag type="success" effect="dark" size="small">GET</el-tag>
                <el-tag type="primary" effect="dark" size="small">POST</el-tag>
                <code class="endpoint-path">/api/external/oa/balance/monthly-stats</code>
              </div>
            </div>
          </div>
          <p class="doc-p" style="margin-top: 10px">
            用于员工在 OA 提交余额申请前，校验该邮箱在上游 Sub2API 中是否存在、当前状态是否可用、实时剩余余额，以及本自然月内已通过 OA 成功充值的<strong>次数</strong>与<strong>累计金额</strong>，由 OA 据此决定是否放行审批。
          </p>

          <h4 class="doc-sub">3.1 入参解析</h4>
          <el-table :data="OA_MONTHLY_STATS_PARAMS" border size="small">
            <el-table-column label="参数名" min-width="190">
              <template #default="{ row }"><code>{{ row.name }}</code></template>
            </el-table-column>
            <el-table-column prop="location" label="位置" width="110" />
            <el-table-column label="类型" width="85">
              <template #default="{ row }"><code>{{ row.type }}</code></template>
            </el-table-column>
            <el-table-column label="必填" width="70">
              <template #default="{ row }">
                <el-tag :type="row.required ? 'danger' : 'info'" size="small" effect="light">{{ row.required ? '是' : '否' }}</el-tag>
              </template>
            </el-table-column>
            <el-table-column prop="defaultOrConstraint" label="默认值 / 约束" min-width="170" />
            <el-table-column prop="description" label="说明" min-width="260" />
          </el-table>

          <h4 class="doc-sub">3.2 响应解析（<code>data</code> 字段）</h4>
          <el-table :data="OA_MONTHLY_STATS_RESPONSE_FIELDS" border size="small">
            <el-table-column label="字段路径" min-width="195">
              <template #default="{ row }"><code>{{ row.field }}</code></template>
            </el-table-column>
            <el-table-column label="类型" width="90">
              <template #default="{ row }"><code>{{ row.type }}</code></template>
            </el-table-column>
            <el-table-column prop="presence" label="返回条件" width="180" />
            <el-table-column prop="description" label="详细解析" min-width="300" />
          </el-table>

          <h4 class="doc-sub">3.3 调用与返回示例</h4>
          <div class="code-card">
            <div class="code-card__head">
              <span>GET 请求示例（cURL）</span>
              <el-button link type="primary" size="small" @click="copyCode(examples.statsCurlGet, 'GET cURL')">复制</el-button>
            </div>
            <pre class="code-pre">{{ examples.statsCurlGet }}</pre>
          </div>
          <div class="code-card">
            <div class="code-card__head">
              <span>POST 请求示例（cURL）</span>
              <el-button link type="primary" size="small" @click="copyCode(examples.statsCurlPost, 'POST cURL')">复制</el-button>
            </div>
            <pre class="code-pre">{{ examples.statsCurlPost }}</pre>
          </div>

          <div class="example-grid">
            <div class="code-card">
              <div class="code-card__head">
                <span>用户存在时响应示例（HTTP 200）</span>
                <el-button link type="primary" size="small" @click="copyCode(examples.statsSuccessJson, '响应示例')">复制</el-button>
              </div>
              <pre class="code-pre">{{ examples.statsSuccessJson }}</pre>
            </div>
            <div class="code-card">
              <div class="code-card__head">
                <span>用户不存在时响应示例（HTTP 200 · user_exists: false）</span>
                <el-button link type="primary" size="small" @click="copyCode(examples.statsMissingUserJson, '响应示例')">复制</el-button>
              </div>
              <pre class="code-pre">{{ examples.statsMissingUserJson }}</pre>
            </div>
          </div>
        </section>

        <!-- 4. 接口二：recharge -->
        <section id="balance-recharge" class="surface section doc-section">
          <div class="doc-endpoint-head">
            <div>
              <div class="doc-section__title" style="margin-bottom: 6px">4. 接口二：OA 审批通过后执行余额充值（可选联动重置平台限额）</div>
              <div class="endpoint-badges">
                <el-tag type="primary" effect="dark" size="small">POST</el-tag>
                <code class="endpoint-path">/api/external/oa/balance/recharge</code>
              </div>
            </div>
          </div>
          <p class="doc-p" style="margin-top: 10px">
            OA 审批通过后调用本接口，对目标用户按单号 <code>order_no</code> 执行幂等充值；若传入 <code>reset_platform_quotas: true</code>，充值成功后顺带重置其对应平台的 <code>daily</code> / <code>weekly</code> / <code>monthly</code> 全部窗口已用额度。
          </p>

          <h4 class="doc-sub">4.1 入参解析</h4>
          <el-table :data="OA_RECHARGE_PARAMS" border size="small">
            <el-table-column label="参数名" min-width="190">
              <template #default="{ row }"><code>{{ row.name }}</code></template>
            </el-table-column>
            <el-table-column prop="location" label="位置" width="90" />
            <el-table-column label="类型" width="90">
              <template #default="{ row }"><code>{{ row.type }}</code></template>
            </el-table-column>
            <el-table-column label="必填" width="70">
              <template #default="{ row }">
                <el-tag :type="row.required ? 'danger' : 'info'" size="small" effect="light">{{ row.required ? '是' : '否' }}</el-tag>
              </template>
            </el-table-column>
            <el-table-column prop="defaultOrConstraint" label="默认值 / 约束" min-width="175" />
            <el-table-column prop="description" label="说明" min-width="260" />
          </el-table>

          <div class="platform-tags-box">
            <span class="muted" style="font-size: 12px; margin-right: 6px">支持填入 <code>reset_platforms</code> 的 13 个平台标识：</span>
            <el-tag v-for="p in OA_ALLOWED_PLATFORMS" :key="p" size="small" effect="plain" style="margin: 2px 4px 2px 0">
              <code>{{ p }}</code> ({{ platformDisplayName(p) }})
            </el-tag>
          </div>

          <h4 class="doc-sub">4.2 响应解析（<code>data</code> 字段）</h4>
          <el-table :data="OA_RECHARGE_RESPONSE_FIELDS" border size="small">
            <el-table-column label="字段路径" min-width="200">
              <template #default="{ row }"><code>{{ row.field }}</code></template>
            </el-table-column>
            <el-table-column label="类型" width="115">
              <template #default="{ row }"><code>{{ row.type }}</code></template>
            </el-table-column>
            <el-table-column prop="presence" label="返回条件" width="155" />
            <el-table-column prop="description" label="详细解析" min-width="310" />
          </el-table>

          <h4 class="doc-sub">4.3 调用与返回示例</h4>
          <div class="code-card">
            <div class="code-card__head">
              <span>POST 请求示例（cURL）</span>
              <el-button link type="primary" size="small" @click="copyCode(examples.rechargeCurl, '充值 cURL')">复制</el-button>
            </div>
            <pre class="code-pre">{{ examples.rechargeCurl }}</pre>
          </div>

          <div class="example-grid">
            <div class="code-card">
              <div class="code-card__head">
                <span>全部成功响应（HTTP 200 · status: "succeeded"）</span>
                <el-button link type="primary" size="small" @click="copyCode(examples.rechargeSuccessJson, '成功响应示例')">复制</el-button>
              </div>
              <pre class="code-pre">{{ examples.rechargeSuccessJson }}</pre>
            </div>
            <div class="code-card">
              <div class="code-card__head">
                <span>部分成功响应（HTTP 502 · 余额已入账，限额重置失败）</span>
                <el-button link type="primary" size="small" @click="copyCode(examples.rechargePartialJson, '部分成功示例')">复制</el-button>
              </div>
              <pre class="code-pre">{{ examples.rechargePartialJson }}</pre>
            </div>
          </div>

          <div class="code-card" style="margin-top: 12px">
            <div class="code-card__head">
              <span>同单号参数冲突响应示例（HTTP 409 · order_no_parameter_mismatch）</span>
              <el-button link type="primary" size="small" @click="copyCode(examples.rechargeConflictJson, '冲突示例')">复制</el-button>
            </div>
            <pre class="code-pre">{{ examples.rechargeConflictJson }}</pre>
          </div>
        </section>

        <!-- 5. 错误码表 -->
        <section id="errors" class="surface section doc-section">
          <div class="doc-section__title">5. HTTP 状态码与 <code>reason</code> 错误码速查</div>
          <el-table :data="OA_STATUS_ERROR_MATRIX" border size="small">
            <el-table-column prop="httpStatus" label="HTTP" width="75" />
            <el-table-column prop="code" label="code" width="70" />
            <el-table-column label="reason" min-width="210">
              <template #default="{ row }">
                <code v-if="row.reason !== '-'">{{ row.reason }}</code>
                <span v-else class="muted">-</span>
              </template>
            </el-table-column>
            <el-table-column prop="scenario" label="触发场景" min-width="260" />
            <el-table-column prop="oaAction" label="OA 侧处理建议" min-width="240" />
          </el-table>
        </section>

        <!-- 6. 对接流程建议 -->
        <section id="best-practices" class="surface section doc-section">
          <div class="doc-section__title">6. OA 审批流对接与幂等重试最佳实践</div>
          <ol class="doc-list">
            <li><strong>审批发起前置校验：</strong>用户打开或提交 OA 申请单时，调用「接口一」检查 <code>data.user_exists === true</code> 且 <code>data.user_status === "active"</code>，并依据团队策略校验 <code>monthly_success_count</code>（本月已成功申请次数）或 <code>monthly_success_amount</code>（本月累计成功充值金额）。</li>
            <li><strong>审批通过触发充值：</strong>OA 终审通过节点调用「接口二」，将 OA 审批实例全局唯一单号写入 <code>order_no</code>。该单号在底层会映射为固定 27 位上游幂等码 <code>oa-&lt;sha256(order_no)[:24]&gt;</code>。</li>
            <li><strong>超时或部分成功安全重试：</strong>若收到 HTTP <code>502</code>（包括 <code>partial_success_quota_reset_failed</code>）、<code>409 order_no_in_progress</code> 或网关超时，请<strong>使用完全相同的 <code>order_no</code> 与核心入参重试</strong>：若余额已入账，服务端会自动跳过充值阶段并仅续做平台限额重置，绝不重复加款。</li>
            <li><strong>禁止复用单号改参：</strong>切勿用历史已下单的 <code>order_no</code> 修改 <code>email</code>、<code>amount</code> 或 <code>reset_platform_quotas</code> / <code>reset_platforms</code> 后重新提交，否则将触发 <code>409 order_no_parameter_mismatch</code>。</li>
          </ol>
        </section>
      </div>
    </div>
  </AppLayout>
</template>

<script setup lang="ts">
import { computed } from 'vue'
import { useRouter } from 'vue-router'
import { ElMessage } from 'element-plus'
import { ArrowLeft, DocumentCopy, FullScreen } from '@element-plus/icons-vue'
import AppLayout from '@/components/AppLayout.vue'
import { platformDisplayName } from '@/utils/balanceMgmt'
import { copyText } from '@/utils/clipboard'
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
} from '@/utils/oaDocs'

const router = useRouter()
const originURL = computed(() => (typeof window !== 'undefined' ? window.location.origin : 'https://your-host'))
const examples = computed(() => buildOAExamples(originURL.value))

function goBack() {
  void router.push('/admin/oa-integration')
}

function openNewTab() {
  if (typeof window !== 'undefined') {
    window.open(router.resolve('/admin/oa-integration/docs').href, '_blank', 'noopener')
  }
}

function scrollTo(id: string) {
  if (typeof document === 'undefined') return
  const el = document.getElementById(id)
  if (el) {
    el.scrollIntoView({ behavior: 'smooth', block: 'start' })
  }
}

async function copyCode(text: string, label: string) {
  const ok = await copyText(text)
  if (ok) {
    ElMessage.success(`${label}已复制到剪贴板`)
  }
}

async function copyMarkdownDoc() {
  const ok = await copyText(buildOAMarkdownDoc(originURL.value))
  if (ok) {
    ElMessage.success('完整 Markdown 接口文档已复制到剪贴板')
  }
}
</script>

<style scoped>
.doc-toolbar {
  display: flex;
  align-items: center;
  justify-content: space-between;
  gap: 12px;
  flex-wrap: wrap;
  margin-bottom: 16px;
}

.doc-toolbar__left,
.doc-toolbar__right {
  display: flex;
  align-items: center;
  gap: 8px;
  flex-wrap: wrap;
}

.docs-shell {
  display: grid;
  grid-template-columns: 220px minmax(0, 1fr);
  gap: 16px;
  align-items: start;
}

.docs-toc {
  position: sticky;
  top: 16px;
  max-height: calc(100vh - 108px);
  max-height: calc(100dvh - 108px);
  overflow-y: auto;
  padding: 14px 12px;
  display: flex;
  flex-direction: column;
  gap: 6px;
}

.doc-section {
  scroll-margin-top: 16px;
}

.docs-toc__title {
  font-size: 13px;
  font-weight: 700;
  color: #374151;
  margin-bottom: 4px;
  padding-left: 8px;
}

.docs-toc__link {
  display: block;
  padding: 6px 8px;
  border-radius: 6px;
  color: #4b5563;
  text-decoration: none;
  font-size: 13px;
  line-height: 1.4;
}

.docs-toc__link:hover {
  background: #eff6ff;
  color: #1d4ed8;
}

.docs-content {
  display: flex;
  flex-direction: column;
  gap: 16px;
  min-width: 0;
}

.doc-section__title {
  font-size: 16px;
  font-weight: 700;
  color: #111827;
  margin-bottom: 10px;
}

.doc-sub {
  margin: 16px 0 8px;
  font-size: 14px;
  font-weight: 700;
  color: #1f2937;
}

.doc-p {
  margin: 0 0 10px;
  font-size: 13.5px;
  line-height: 1.65;
  color: #374151;
}

.doc-list {
  margin: 0;
  padding-left: 20px;
  font-size: 13.5px;
  line-height: 1.75;
  color: #374151;
}

.endpoint-badges {
  display: flex;
  align-items: center;
  gap: 8px;
  flex-wrap: wrap;
}

.endpoint-path {
  font-size: 13px;
  background: #f3f4f6;
  padding: 2px 8px;
  border-radius: 4px;
  color: #111827;
}

.platform-tags-box {
  margin-top: 10px;
  padding: 10px 12px;
  border-radius: 6px;
  background: #f9fafb;
  border: 1px solid #e5e7eb;
}

.example-grid {
  display: grid;
  grid-template-columns: repeat(auto-fit, minmax(340px, 1fr));
  gap: 12px;
  margin-top: 12px;
}

.code-card {
  border: 1px solid #e5e7eb;
  border-radius: 8px;
  overflow: hidden;
  background: #ffffff;
  margin-top: 10px;
}

.example-grid .code-card {
  margin-top: 0;
}

.code-card__head {
  display: flex;
  align-items: center;
  justify-content: space-between;
  padding: 6px 12px;
  background: #f8fafc;
  border-bottom: 1px solid #e5e7eb;
  font-size: 12px;
  font-weight: 600;
  color: #475569;
}

.code-pre {
  margin: 0;
  padding: 12px;
  background: #0f172a;
  color: #e2e8f0;
  font-size: 12px;
  line-height: 1.5;
  overflow-x: auto;
}

@media (max-width: 960px) {
  .docs-shell {
    grid-template-columns: 1fr;
  }

  .docs-toc {
    position: static;
    max-height: none;
    overflow-y: visible;
  }
}
</style>
