<template>
  <AppLayout title="余额与限额管理" subtitle="配置定期余额下发与回收、设置或重置用户平台日周月限额，并查看全链路操作审计">
    <el-tabs v-model="activeTab" class="surface section">
      <!-- Tab 1: 定时余额与手动批量下发 -->
      <el-tab-pane label="定时余额与下发" name="schedules">
        <div class="toolbar">
          <div>
            <div class="section-title">定时余额任务规则</div>
            <div class="muted">支持按月（自适应月末）、按周、按天、自定义 Cron 精确到秒执行，支持重置覆盖 / 累计下发 / 回收清零。</div>
          </div>
          <div class="toolbar-actions">
            <el-button :icon="Refresh" :loading="loadingSchedules" @click="refreshSchedulesTab">刷新</el-button>
            <el-button
              type="warning"
              plain
              :icon="CaretRight"
              :disabled="hasActiveBalanceRun"
              :loading="submittingAdhoc"
              @click="openAdhocDialog"
            >
              {{ hasActiveBalanceRun ? '任务执行中...' : '一次性手动下发/回收' }}
            </el-button>
            <el-button type="primary" :icon="Plus" @click="openCreateRuleDialog">新建定时规则</el-button>
          </div>
        </div>

        <el-alert
          v-if="trackedBalanceRun && isAsyncActiveStatus(trackedBalanceRun.status)"
          type="info"
          :closable="false"
          class="async-banner"
        >
          <template #title>
            <div class="async-banner__head">
              <div>
                <strong>
                  余额任务 #{{ trackedBalanceRun.id }}（{{ formatTriggerTypeLabel(trackedBalanceRun.trigger_type)
                  }}{{ trackedBalanceRun.rule_name_snapshot ? ` · ${trackedBalanceRun.rule_name_snapshot}` : '' }}）
                </strong>
                <span class="async-banner__desc">
                  {{
                    trackedBalanceRun.status === 'pending'
                      ? '排队等待后台执行中，暂不允许重复提交...'
                      : trackedBalanceRun.pending_action === 'retry_failed'
                        ? `重试失败项执行中：剩余待重试 ${trackedBalanceRun.failed_users} 人（已成功 ${trackedBalanceRun.succeeded_users}，跳过 ${trackedBalanceRun.skipped_users}）`
                        : `后台执行中：已处理 ${getProcessedUserCount(trackedBalanceRun)} / ${trackedBalanceRun.matched_users}（成功 ${trackedBalanceRun.succeeded_users}，失败 ${trackedBalanceRun.failed_users}，跳过 ${trackedBalanceRun.skipped_users}）`
                  }}
                </span>
              </div>
              <el-button size="small" plain @click="openRunDetails(trackedBalanceRun)">查看实时明细</el-button>
            </div>
            <el-progress
              style="margin-top: 8px"
              :percentage="computeBatchProgressPercent(trackedBalanceRun)"
              :indeterminate="trackedBalanceRun.status === 'pending' || trackedBalanceRun.matched_users === 0 || trackedBalanceRun.pending_action === 'retry_failed'"
              :stroke-width="10"
            />
          </template>
        </el-alert>

        <div v-if="rules.length === 0" class="empty-box muted">暂无定时余额规则，点击右上角“新建定时规则”开始配置。</div>
        <div v-else class="rule-cards">
          <div v-for="rule in rules" :key="rule.id" class="rule-card">
            <div class="rule-card__header">
              <div class="rule-card__title-group">
                <strong>{{ rule.name }}</strong>
                <el-tag size="small" :type="rule.mode === 'reclaim_zero' ? 'danger' : rule.mode === 'reset_set' ? 'warning' : 'success'" effect="light">
                  {{ formatBalanceModeLabel(rule.mode) }}
                  <template v-if="rule.mode !== 'reclaim_zero'"> · ${{ Number(rule.amount).toFixed(2) }}</template>
                </el-tag>
                <el-tag v-if="rule.reset_platform_quotas" size="small" type="info" effect="plain">
                  顺带重置限额 ({{ rule.reset_platforms?.length ? rule.reset_platforms.map(platformDisplayName).join(', ') : '全部已配置平台' }})
                </el-tag>
                <StatusTag v-if="rule.last_run_status" :status="rule.last_run_status" />
              </div>
              <div class="rule-card__actions">
                <el-switch :model-value="rule.enabled" active-text="启用" inactive-text="停用" @change="(val: unknown) => onToggleRule(rule, Boolean(val))" />
                <el-button
                  size="small"
                  type="primary"
                  plain
                  :disabled="hasActiveBalanceRun || runningRuleId !== null"
                  :loading="runningRuleId === rule.id"
                  @click="onRunRuleNow(rule)"
                >
                  立即执行
                </el-button>
                <el-button size="small" :icon="Edit" @click="openEditRuleDialog(rule)">编辑</el-button>
                <el-button size="small" type="danger" plain :icon="Delete" @click="onDeleteRule(rule)">删除</el-button>
              </div>
            </div>
            <div class="rule-card__meta">
              <span><strong>调度：</strong>{{ formatScheduleSummary(rule) }}</span>
              <span><strong>下次触发：</strong>{{ rule.enabled ? formatDateTime(rule.next_run_at) : '已停用' }}</span>
              <span><strong>上次执行：</strong>{{ formatDateTime(rule.last_run_at) }}</span>
              <span><strong>范围：</strong>{{ rule.target_scope === 'all' ? `全量用户${rule.excluded_user_ids?.length ? `（已排除 ${rule.excluded_user_ids.length} 人）` : ''}` : `指定 ${rule.selected_user_ids?.length ?? 0} 人` }}{{ rule.exclude_admin ? ' · 排除管理员' : '' }}{{ rule.exclude_disabled ? ' · 排除禁用' : '' }}</span>
            </div>
            <div v-if="rule.note" class="muted" style="font-size: 12px; margin-top: 6px">备注：{{ rule.note }}</div>
          </div>
        </div>

        <el-divider />

        <div class="toolbar">
          <div>
            <div class="section-title">余额执行批次记录</div>
            <div class="muted">展示定时触发、手动规则触发与一次性手动执行的逐批次统计。点击“查看明细”可排查用户并重试失败项。</div>
          </div>
          <div class="toolbar-actions">
            <el-select v-model="runFilter.trigger_type" clearable placeholder="全部触发方式" style="width: 150px" @change="loadRuns(1)">
              <el-option label="定时触发" value="scheduled" />
              <el-option label="手动触发规则" value="manual_rule" />
              <el-option label="一次性执行" value="manual_adhoc" />
            </el-select>
            <el-select v-model="runFilter.status" clearable placeholder="全部状态" style="width: 140px" @change="loadRuns(1)">
              <el-option label="待处理(排队)" value="pending" />
              <el-option label="执行中" value="running" />
              <el-option label="已完成" value="completed" />
              <el-option label="部分失败" value="completed_with_failures" />
              <el-option label="失败" value="failed" />
              <el-option label="已跳过(错过)" value="skipped_missed" />
            </el-select>
          </div>
        </div>

        <el-table :data="runsPage.items" stripe size="small" style="width: 100%">
          <el-table-column prop="id" label="ID" width="70" />
          <el-table-column label="触发方式 / 规则" min-width="190">
            <template #default="{ row }">
              <div>{{ formatTriggerTypeLabel(row.trigger_type) }}</div>
              <div class="muted" style="font-size: 12px">{{ row.rule_name_snapshot || row.run_key }}</div>
            </template>
          </el-table-column>
          <el-table-column label="模式 / 金额" width="150">
            <template #default="{ row }">
              {{ formatBalanceModeLabel(row.mode) }}
              <span v-if="row.mode !== 'reclaim_zero'"> (${{ Number(row.amount).toFixed(2) }})</span>
            </template>
          </el-table-column>
          <el-table-column label="状态" width="120">
            <template #default="{ row }">
              <StatusTag :status="row.status" />
            </template>
          </el-table-column>
          <el-table-column label="统计 (匹配/成/败/跳)" min-width="175">
            <template #default="{ row }">
              <div>{{ row.matched_users }} / {{ row.succeeded_users }} / {{ row.failed_users }} / {{ row.skipped_users }}</div>
              <el-progress
                v-if="isAsyncActiveStatus(row.status)"
                style="margin-top: 4px"
                :percentage="computeBatchProgressPercent(row)"
                :indeterminate="row.status === 'pending' || row.matched_users === 0 || row.pending_action === 'retry_failed'"
                :stroke-width="6"
                :show-text="false"
              />
            </template>
          </el-table-column>
          <el-table-column label="回收 / 下发 (USD)" min-width="170">
            <template #default="{ row }">
              -${{ Number(row.total_reclaimed_amount).toFixed(2) }} / +${{ Number(row.total_granted_amount).toFixed(2) }}
            </template>
          </el-table-column>
          <el-table-column label="执行时间" min-width="165">
            <template #default="{ row }">{{ formatDateTime(row.started_at) }}</template>
          </el-table-column>
          <el-table-column label="操作" width="180" fixed="right">
            <template #default="{ row }">
              <el-button size="small" plain @click="openRunDetails(row)">查看明细</el-button>
              <el-button
                v-if="row.failed_users > 0 && (row.status === 'completed_with_failures' || row.status === 'failed')"
                size="small"
                type="warning"
                plain
                :disabled="hasActiveBalanceRun || retryingRunId !== null"
                :loading="retryingRunId === row.id"
                @click="onRetryRun(row)"
              >
                重试失败项
              </el-button>
            </template>
          </el-table-column>
        </el-table>

        <el-pagination
          v-if="runsPage.total > 0"
          class="list-pagination"
          layout="total, prev, pager, next"
          :total="runsPage.total"
          :current-page="runsPage.page"
          :page-size="runsPage.page_size"
          @current-change="loadRuns"
        />
      </el-tab-pane>

      <!-- Tab 2: 平台限额管理 -->
      <el-tab-pane label="平台限额管理" name="quotas">
        <el-alert
          v-if="trackedQuotaBatch && isAsyncActiveStatus(trackedQuotaBatch.status)"
          type="info"
          :closable="false"
          class="async-banner"
        >
          <template #title>
            <div class="async-banner__head">
              <div>
                <strong>
                  限额批处理 #{{ trackedQuotaBatch.id }}（{{ trackedQuotaBatch.action_type === 'set_limits' ? '批量设置' : '批量重置' }}）
                </strong>
                <span class="async-banner__desc">
                  {{
                    trackedQuotaBatch.status === 'pending'
                      ? '排队等待后台执行中，暂不允许重复提交限额操作...'
                      : `后台执行中：已处理 ${getProcessedUserCount(trackedQuotaBatch)} / ${trackedQuotaBatch.matched_users}（成功 ${trackedQuotaBatch.succeeded_users}，失败 ${trackedQuotaBatch.failed_users}，跳过 ${trackedQuotaBatch.skipped_users}）`
                  }}
                </span>
              </div>
              <el-button size="small" plain @click="openQuotaBatchDetails(trackedQuotaBatch)">查看实时明细</el-button>
            </div>
            <el-progress
              style="margin-top: 8px"
              :percentage="computeBatchProgressPercent(trackedQuotaBatch)"
              :indeterminate="trackedQuotaBatch.status === 'pending' || trackedQuotaBatch.matched_users === 0"
              :stroke-width="10"
            />
          </template>
        </el-alert>

        <div class="quota-grid">
          <!-- 批量设置平台限额 -->
          <div class="sub-card">
              <div class="toolbar">
              <div>
                <div class="section-title">批量设置平台日/周/月限额（合并更新）</div>
                <div class="muted">仅更新显式指定“设置”或“清空”的维度，保留未选平台及未修改维度的原配置；可开启按小时定时补全缺失维护。</div>
              </div>
              <el-button
                type="primary"
                :disabled="hasActiveQuotaBatch || submittingQuotaReset"
                :loading="submittingQuotaSet"
                @click="submitBatchSetQuotas"
              >
                {{ hasActiveQuotaBatch ? '批处理执行中...' : '执行批量设置' }}
              </el-button>
            </div>

            <AsyncBatchProgressCard
              v-if="cardQuotaSetBatch"
              :batch="cardQuotaSetBatch"
              :title="`设置批次 #${cardQuotaSetBatch.id}`"
              @details="openQuotaBatchDetails(cardQuotaSetBatch)"
              @dismiss="cardQuotaSetBatch = null"
            />

            <el-form label-position="top">
              <el-form-item label="选择目标平台（可多选）" required>
                <el-select v-model="selectedPatchPlatforms" multiple filterable collapse-tags placeholder="选择平台，如 openai" style="width: 100%" @change="syncQuotaFormRows">
                  <el-option v-for="p in allowedPlatforms" :key="p" :label="platformDisplayName(p)" :value="p" />
                </el-select>
              </el-form-item>

              <div v-if="quotaPatchRows.length > 0" class="patch-rows">
                <div v-for="row in quotaPatchRows" :key="row.platform" class="patch-row">
                  <div class="patch-platform">{{ platformDisplayName(row.platform) }}</div>
                  <div class="patch-dims">
                    <div class="dim-item">
                      <span class="dim-label">日限额 (USD)</span>
                      <el-select v-model="row.dailyOp" size="small" style="width: 105px">
                        <el-option label="不修改" value="unchanged" />
                        <el-option label="设为金额" value="set" />
                        <el-option label="清空不限" value="clear" />
                      </el-select>
                      <el-input-number v-if="row.dailyOp === 'set'" v-model="row.dailyValue" :min="0.01" :precision="2" size="small" style="width: 120px" />
                    </div>
                    <div class="dim-item">
                      <span class="dim-label">周限额 (USD)</span>
                      <el-select v-model="row.weeklyOp" size="small" style="width: 105px">
                        <el-option label="不修改" value="unchanged" />
                        <el-option label="设为金额" value="set" />
                        <el-option label="清空不限" value="clear" />
                      </el-select>
                      <el-input-number v-if="row.weeklyOp === 'set'" v-model="row.weeklyValue" :min="0.01" :precision="2" size="small" style="width: 120px" />
                    </div>
                    <div class="dim-item">
                      <span class="dim-label">月限额 (USD)</span>
                      <el-select v-model="row.monthlyOp" size="small" style="width: 105px">
                        <el-option label="不修改" value="unchanged" />
                        <el-option label="设为金额" value="set" />
                        <el-option label="清空不限" value="clear" />
                      </el-select>
                      <el-input-number v-if="row.monthlyOp === 'set'" v-model="row.monthlyValue" :min="0.01" :precision="2" size="small" style="width: 120px" />
                    </div>
                  </div>
                </div>
              </div>

              <TargetUserPicker v-model="quotaSetTarget" :seed-users="usersPage.items" :total-users="usersPage.total" />

              <div class="maintenance-box">
                <div class="maintenance-box__head">
                  <div class="maintenance-box__title">
                    <span>定时自动补全（按小时）</span>
                    <el-tag size="small" :type="quotaMaintenanceForm.enabled ? 'success' : 'info'" effect="light">
                      {{ quotaMaintenanceForm.enabled ? '已开启' : '未启用' }}
                    </el-tag>
                    <el-tag v-if="quotaMaintenanceDirty" size="small" type="warning" effect="plain">未保存更改</el-tag>
                  </div>
                  <el-switch v-model="quotaMaintenanceForm.enabled" />
                </div>
                <div class="muted maintenance-box__desc">
                  使用上方已选平台、金额与人群过滤规则按小时巡检；仅补全尚未配置或当前为“不限”的维度（不覆盖已有数值）；全部跳过时不保留空批次记录。
                </div>
                <div class="maintenance-box__controls">
                  <div class="maintenance-box__field">
                    <span>每</span>
                    <el-input-number
                      v-model="quotaMaintenanceForm.interval_hours"
                      :min="1"
                      :max="168"
                      size="small"
                      controls-position="right"
                      style="width: 96px"
                    />
                    <span>小时检查一次</span>
                  </div>
                  <el-select
                    v-model="quotaMaintenanceForm.timezone"
                    filterable
                    allow-create
                    default-first-option
                    size="small"
                    placeholder="时区"
                    style="width: 215px"
                  >
                    <el-option v-for="tz in COMMON_TIMEZONES" :key="tz.value" :label="tz.label" :value="tz.value" />
                  </el-select>
                  <div class="maintenance-box__actions">
                    <el-button size="small" type="primary" plain :loading="savingQuotaSchedule" @click="saveQuotaMaintenanceRule">
                      保存定时配置
                    </el-button>
                    <el-button
                      size="small"
                      :disabled="hasActiveQuotaBatch || !hasSavedQuotaMaintenancePatches || quotaMaintenanceDirty"
                      :loading="runningQuotaScheduleNow"
                      @click="triggerQuotaMaintenanceNow"
                    >
                      立即补全一次
                    </el-button>
                  </div>
                </div>
                <div v-if="quotaScheduleRule?.created_at" class="maintenance-box__status muted">
                  <div>
                    <span>已保存策略：</span>
                    <StatusTag :status="quotaScheduleRule.enabled ? 'enabled' : 'disabled'" />
                    <span> · {{ formatQuotaScheduleRuleScope(quotaScheduleRule) }}</span>
                    <span v-if="quotaScheduleRule.enabled && quotaScheduleRule.next_run_at">
                      · 下次巡检：{{ formatDateTime(quotaScheduleRule.next_run_at) }}
                    </span>
                  </div>
                  <div v-if="quotaScheduleRule.last_run_at" style="margin-top: 4px">
                    <span>上次巡检：{{ formatDateTime(quotaScheduleRule.last_run_at) }} · </span>
                    <StatusTag :status="quotaScheduleRule.last_run_status" />
                    <span v-if="quotaScheduleRule.last_run_summary"> · {{ quotaScheduleRule.last_run_summary }}</span>
                  </div>
                </div>
              </div>
            </el-form>
          </div>

          <!-- 批量重置平台限额 -->
          <div class="sub-card">
            <div class="toolbar">
              <div>
                <div class="section-title">批量/单独重置平台限额窗口</div>
                <div class="muted">选定平台后将统一重置其日、周、月全部窗口已用额度；未配置匹配平台的用户自动跳过。</div>
              </div>
              <el-button
                type="warning"
                :disabled="hasActiveQuotaBatch || submittingQuotaSet"
                :loading="submittingQuotaReset"
                @click="submitBatchResetQuotas"
              >
                {{ hasActiveQuotaBatch ? '批处理执行中...' : '一键重置全窗口' }}
              </el-button>
            </div>

            <AsyncBatchProgressCard
              v-if="cardQuotaResetBatch"
              :batch="cardQuotaResetBatch"
              :title="`重置批次 #${cardQuotaResetBatch.id}`"
              @details="openQuotaBatchDetails(cardQuotaResetBatch)"
              @dismiss="cardQuotaResetBatch = null"
            />

            <el-form label-position="top">
              <el-form-item label="目标平台（留空代表全部已配置平台）">
                <el-select v-model="quotaResetPlatforms" multiple filterable clearable collapse-tags placeholder="留空则重置用户全部已配置平台" style="width: 100%">
                  <el-option v-for="p in allowedPlatforms" :key="p" :label="platformDisplayName(p)" :value="p" />
                </el-select>
              </el-form-item>

              <TargetUserPicker v-model="quotaResetTarget" :seed-users="usersPage.items" :total-users="usersPage.total" />
            </el-form>
          </div>
        </div>

        <el-divider />

        <!-- 用户实时余额与单用户限额查看 -->
        <div class="toolbar">
          <div>
            <div class="section-title">用户实时余额与平台限额查询</div>
            <div class="muted">支持按邮箱、用户名或 ID 分页查询当前账户余额与各平台日/周/月已用额度，并快捷设置或重置单用户限额。</div>
          </div>
          <div class="toolbar-actions">
            <el-input
              v-model="userSearch"
              :prefix-icon="Search"
              clearable
              placeholder="搜索邮箱、用户名或 ID"
              style="width: 240px"
              @keyup.enter="loadUsers(1)"
              @clear="loadUsers(1)"
            />
            <el-button type="primary" :icon="Search" :loading="loadingUsers" @click="loadUsers(1)">查询</el-button>
            <el-button :icon="Refresh" :loading="loadingUsers" @click="loadUsers(usersPage.page)">刷新用户</el-button>
          </div>
        </div>

        <el-table v-loading="loadingUsers" :data="usersPage.items" stripe size="small" style="width: 100%">
          <el-table-column prop="id" label="ID" width="75" />
          <el-table-column prop="email" label="邮箱" min-width="210" />
          <el-table-column prop="username" label="用户名" min-width="140" />
          <el-table-column label="角色" width="95">
            <template #default="{ row }">
              <StatusTag :status="row.role" />
            </template>
          </el-table-column>
          <el-table-column label="状态" width="95">
            <template #default="{ row }">
              <StatusTag :status="row.status" />
            </template>
          </el-table-column>
          <el-table-column label="当前余额 (USD)" width="140">
            <template #default="{ row }">
              <span :class="{ 'neg-balance': row.balance < 0 }">${{ Number(row.balance).toFixed(2) }}</span>
            </template>
          </el-table-column>
          <el-table-column label="操作" width="210" fixed="right">
            <template #default="{ row }">
              <el-button size="small" plain @click="openUserQuotaDrawer(row)">查看/管理限额</el-button>
              <el-button
                size="small"
                type="warning"
                plain
                :disabled="hasActiveQuotaBatch || resettingUserId !== null || resettingPlatformKey !== null"
                :loading="resettingUserId === row.id"
                @click="quickResetSingleUserAllQuotas(row)"
              >
                重置限额
              </el-button>
            </template>
          </el-table-column>
        </el-table>
        <el-pagination
          v-if="usersPage.total > 0"
          class="list-pagination"
          layout="total, sizes, prev, pager, next"
          :page-sizes="[10, 20, 50]"
          :total="usersPage.total"
          :current-page="usersPage.page"
          :page-size="usersPage.page_size"
          @current-change="loadUsers"
          @size-change="onUsersPageSizeChange"
        />

        <el-divider />

        <div class="toolbar">
          <div class="section-title">平台限额批量操作记录</div>
          <el-button :icon="Refresh" size="small" @click="loadQuotaBatches(1)">刷新批次</el-button>
        </div>
        <el-table :data="quotaBatchesPage.items" stripe size="small" style="width: 100%">
          <el-table-column prop="id" label="ID" width="70" />
          <el-table-column label="类型" width="150">
            <template #default="{ row }">
              <span>{{ row.action_type === 'set_limits' ? (row.fill_missing ? '补全限额' : '批量设置') : '批量重置' }}</span>
              <el-tag v-if="row.trigger_type === 'scheduled'" size="small" type="info" effect="plain" style="margin-left: 6px">定时</el-tag>
            </template>
          </el-table-column>
          <el-table-column label="状态" width="120">
            <template #default="{ row }">
              <StatusTag :status="row.status" />
            </template>
          </el-table-column>
          <el-table-column label="统计 (匹配/成/败/跳)" width="180">
            <template #default="{ row }">
              <div>{{ row.matched_users }} / {{ row.succeeded_users }} / {{ row.failed_users }} / {{ row.skipped_users }}</div>
              <el-progress
                v-if="isAsyncActiveStatus(row.status)"
                style="margin-top: 4px"
                :percentage="computeBatchProgressPercent(row)"
                :indeterminate="row.status === 'pending' || row.matched_users === 0"
                :stroke-width="6"
                :show-text="false"
              />
            </template>
          </el-table-column>
          <el-table-column prop="operator_email" label="操作人" min-width="170" />
          <el-table-column label="时间" min-width="165">
            <template #default="{ row }">{{ formatDateTime(row.created_at) }}</template>
          </el-table-column>
          <el-table-column label="操作" width="110" fixed="right">
            <template #default="{ row }">
              <el-button size="small" plain @click="openQuotaBatchDetails(row)">明细</el-button>
            </template>
          </el-table-column>
        </el-table>
        <el-pagination
          v-if="quotaBatchesPage.total > 0"
          class="list-pagination"
          layout="total, prev, pager, next"
          :total="quotaBatchesPage.total"
          :current-page="quotaBatchesPage.page"
          :page-size="quotaBatchesPage.page_size"
          @current-change="loadQuotaBatches"
        />
      </el-tab-pane>

      <!-- Tab 3: 操作审计日志 -->
      <el-tab-pane label="操作审计日志" name="audit">
        <div class="toolbar">
          <div class="toolbar-actions" style="flex-wrap: wrap">
            <el-select v-model="auditFilter.category" clearable placeholder="全部分类" style="width: 150px" @change="loadAuditLogs(1)">
              <el-option label="定时规则" value="balance_schedule" />
              <el-option label="余额执行" value="balance_run" />
              <el-option label="平台限额" value="platform_quota" />
              <el-option label="OA 密钥" value="oa_secret" />
              <el-option label="OA 充值" value="oa_recharge" />
            </el-select>
            <el-select v-model="auditFilter.status" clearable placeholder="全部状态" style="width: 130px" @change="loadAuditLogs(1)">
              <el-option label="成功" value="success" />
              <el-option label="部分成功" value="partial_success" />
              <el-option label="失败" value="failed" />
            </el-select>
            <el-input v-model="auditFilter.action" clearable placeholder="动作(如 create_rule)" style="width: 160px" @keyup.enter="loadAuditLogs(1)" />
            <el-input v-model="auditFilter.actor" clearable placeholder="操作人筛选" style="width: 145px" @keyup.enter="loadAuditLogs(1)" />
            <el-input v-model="auditFilter.search" clearable placeholder="搜索摘要/对象/错误信息" style="width: 210px" @keyup.enter="loadAuditLogs(1)" />
            <el-date-picker
              v-model="auditFilter.timeRange"
              type="datetimerange"
              range-separator="至"
              start-placeholder="开始时间"
              end-placeholder="结束时间"
              style="width: 340px"
              @change="loadAuditLogs(1)"
            />
            <el-button type="primary" :icon="Search" @click="loadAuditLogs(1)">查询</el-button>
          </div>
          <el-button :icon="Refresh" :loading="loadingAudit" @click="loadAuditLogs(auditFilter.page)">刷新</el-button>
        </div>

        <el-table :data="auditPage.items" stripe size="small" style="width: 100%">
          <el-table-column prop="id" label="ID" width="70" />
          <el-table-column label="时间" width="165">
            <template #default="{ row }">{{ formatDateTime(row.created_at) }}</template>
          </el-table-column>
          <el-table-column prop="category" label="分类" width="130" />
          <el-table-column prop="action" label="动作" width="135" />
          <el-table-column label="操作主体" min-width="150">
            <template #default="{ row }">{{ row.actor_label || row.actor_type }}</template>
          </el-table-column>
          <el-table-column label="目标对象" min-width="160">
            <template #default="{ row }">{{ row.target_label || row.target_id || '-' }}</template>
          </el-table-column>
          <el-table-column label="状态" width="105">
            <template #default="{ row }">
              <StatusTag :status="row.status" />
            </template>
          </el-table-column>
          <el-table-column prop="summary" label="摘要" min-width="260" show-overflow-tooltip />
          <el-table-column label="快照" width="90" fixed="right">
            <template #default="{ row }">
              <el-button size="small" plain @click="openAuditSnapshot(row)">详情</el-button>
            </template>
          </el-table-column>
        </el-table>

        <el-pagination
          v-if="auditPage.total > 0"
          class="list-pagination"
          layout="total, prev, pager, next"
          :total="auditPage.total"
          :current-page="auditPage.page"
          :page-size="auditPage.page_size"
          @current-change="loadAuditLogs"
        />
      </el-tab-pane>
    </el-tabs>

    <!-- 新建/编辑定时规则弹窗 -->
    <el-dialog v-model="ruleDialogVisible" :title="editingRuleId ? '编辑定时规则' : '新建定时规则'" width="min(760px, calc(100vw - 24px))">
      <el-form label-width="110px" @submit.prevent>
        <el-form-item label="规则名称" required>
          <el-input v-model="ruleForm.name" maxlength="100" placeholder="例如：团队每月1日200美元重置" />
        </el-form-item>
        <el-form-item label="启用状态">
          <el-switch v-model="ruleForm.enabled" />
        </el-form-item>
        <el-form-item label="余额操作模式" required>
          <el-radio-group v-model="ruleForm.mode">
            <el-radio value="reset_set">重置覆盖（回收全部结余并设新余额）</el-radio>
            <el-radio value="add">累计下发（保留结余并累加）</el-radio>
            <el-radio value="reclaim_zero">回收清零（清空正余额）</el-radio>
          </el-radio-group>
        </el-form-item>
        <el-form-item v-if="ruleForm.mode !== 'reclaim_zero'" label="金额 (USD)" required>
          <el-input-number v-model="ruleForm.amount" :min="0.01" :precision="2" :step="10" />
        </el-form-item>
        <el-form-item label="下发说明">
          <el-input v-model="ruleForm.note" maxlength="200" placeholder="可选，将拼入上游余额记录 notes（默认已带下发和回收明细）" />
        </el-form-item>

        <ScheduleConfigPicker v-model="ruleScheduleModel" />

        <el-divider style="margin: 14px 0" />
        <TargetUserPicker v-model="ruleTargetModel" :seed-users="usersPage.items" :total-users="usersPage.total" />

        <el-form-item label="顺带重置限额">
          <el-checkbox v-model="ruleForm.reset_platform_quotas">执行后顺带重置用户平台限额（日/周/月全窗口）</el-checkbox>
        </el-form-item>
        <el-form-item v-if="ruleForm.reset_platform_quotas" label="指定重置平台">
          <el-select v-model="ruleForm.reset_platforms" multiple clearable filterable placeholder="留空表示重置用户已配置的全部平台" style="width: 100%">
            <el-option v-for="p in allowedPlatforms" :key="p" :label="platformDisplayName(p)" :value="p" />
          </el-select>
        </el-form-item>
      </el-form>
      <template #footer>
        <el-button @click="ruleDialogVisible = false">取消</el-button>
        <el-button type="primary" :loading="savingRule" @click="saveRule">保存规则</el-button>
      </template>
    </el-dialog>

    <!-- 一次性手动执行弹窗 -->
    <el-dialog v-model="adhocDialogVisible" title="一次性手动下发/回收余额" width="min(700px, calc(100vw - 24px))">
      <el-alert title="将立即按当前选项对匹配用户执行上游余额变更，请仔细核对模式、金额与人群范围。" type="warning" :closable="false" style="margin-bottom: 14px" />
      <el-form label-width="110px" @submit.prevent>
        <el-form-item label="操作模式" required>
          <el-radio-group v-model="adhocForm.mode">
            <el-radio value="reset_set">重置覆盖</el-radio>
            <el-radio value="add">累计下发</el-radio>
            <el-radio value="reclaim_zero">回收清零</el-radio>
          </el-radio-group>
        </el-form-item>
        <el-form-item v-if="adhocForm.mode !== 'reclaim_zero'" label="金额 (USD)" required>
          <el-input-number v-model="adhocForm.amount" :min="0.01" :precision="2" :step="10" />
        </el-form-item>
        <el-form-item label="操作备注">
          <el-input v-model="adhocForm.note" maxlength="200" placeholder="可选备注" />
        </el-form-item>
        <TargetUserPicker v-model="adhocTargetModel" :seed-users="usersPage.items" :total-users="usersPage.total" />
        <el-form-item label="顺带重置限额">
          <el-checkbox v-model="adhocForm.reset_platform_quotas">顺带重置用户平台限额（全部窗口）</el-checkbox>
        </el-form-item>
        <el-form-item v-if="adhocForm.reset_platform_quotas" label="指定平台">
          <el-select v-model="adhocForm.reset_platforms" multiple clearable filterable placeholder="留空表示重置全部已配置平台" style="width: 100%">
            <el-option v-for="p in allowedPlatforms" :key="p" :label="platformDisplayName(p)" :value="p" />
          </el-select>
        </el-form-item>
      </el-form>
      <template #footer>
        <el-button @click="adhocDialogVisible = false">取消</el-button>
        <el-button type="danger" :disabled="hasActiveBalanceRun" :loading="submittingAdhoc" @click="submitAdhocRun">确认执行</el-button>
      </template>
    </el-dialog>

    <!-- 余额执行明细弹窗 -->
    <el-dialog v-model="runDetailDialogVisible" title="余额执行明细" width="min(980px, calc(100vw - 24px))">
      <div v-if="activeRun" style="margin-bottom: 12px">
        <div style="display: flex; justify-content: space-between; align-items: center; flex-wrap: wrap; gap: 8px">
          <div class="muted" style="display: flex; align-items: center; gap: 8px; flex-wrap: wrap">
            <span>批次：{{ activeRun.run_key }} · 模式：{{ formatBalanceModeLabel(activeRun.mode) }}</span>
            <StatusTag :status="activeRun.status" />
            <span>
              (匹配 {{ activeRun.matched_users }} · 成功 {{ activeRun.succeeded_users }} · 失败 {{ activeRun.failed_users }} · 跳过 {{ activeRun.skipped_users }})
            </span>
          </div>
          <el-button
            v-if="activeRun.failed_users > 0 && !isAsyncActiveStatus(activeRun.status)"
            type="warning"
            size="small"
            :disabled="hasActiveBalanceRun || retryingRunId !== null"
            :loading="retryingRunId === activeRun.id"
            @click="onRetryRun(activeRun)"
          >
            重试失败项
          </el-button>
        </div>
        <el-progress
          v-if="isAsyncActiveStatus(activeRun.status)"
          style="margin-top: 8px"
          :percentage="computeBatchProgressPercent(activeRun)"
          :indeterminate="activeRun.status === 'pending' || activeRun.matched_users === 0 || activeRun.pending_action === 'retry_failed'"
          :stroke-width="8"
        />
      </div>
      <el-table v-loading="loadingRunDetails" :data="runDetails" stripe size="small" max-height="460">
        <el-table-column prop="email" label="邮箱" min-width="190" />
        <el-table-column label="操作前/后 (USD)" min-width="140">
          <template #default="{ row }">${{ row.before_balance.toFixed(2) }} → ${{ row.after_balance.toFixed(2) }}</template>
        </el-table-column>
        <el-table-column label="回收/下发" min-width="140">
          <template #default="{ row }">-{{ row.reclaimed_amount.toFixed(2) }} / +{{ row.granted_amount.toFixed(2) }}</template>
        </el-table-column>
        <el-table-column label="余额状态" width="95">
          <template #default="{ row }"><StatusTag :status="row.balance_status" /></template>
        </el-table-column>
        <el-table-column label="限额重置" width="100">
          <template #default="{ row }"><StatusTag :status="row.quota_reset_status" /></template>
        </el-table-column>
        <el-table-column label="错误信息" min-width="220">
          <template #default="{ row }">{{ row.balance_error || row.quota_reset_error || '-' }}</template>
        </el-table-column>
      </el-table>
    </el-dialog>

    <!-- 平台限额批次回放弹窗 -->
    <el-dialog v-model="quotaDetailDialogVisible" title="平台限额批次明细" width="min(920px, calc(100vw - 24px))">
      <div v-if="activeQuotaBatch" style="margin-bottom: 12px" class="muted">
        <div style="display: flex; align-items: center; gap: 8px; flex-wrap: wrap">
          <span>批次：{{ activeQuotaBatch.batch_key }}</span>
          <StatusTag :status="activeQuotaBatch.status" />
          <span>
            (匹配 {{ activeQuotaBatch.matched_users }} · 成功 {{ activeQuotaBatch.succeeded_users }} · 失败 {{ activeQuotaBatch.failed_users }} · 跳过 {{ activeQuotaBatch.skipped_users }})
          </span>
        </div>
        <el-progress
          v-if="isAsyncActiveStatus(activeQuotaBatch.status)"
          style="margin-top: 8px"
          :percentage="computeBatchProgressPercent(activeQuotaBatch)"
          :indeterminate="activeQuotaBatch.status === 'pending' || activeQuotaBatch.matched_users === 0"
          :stroke-width="8"
        />
      </div>
      <el-table v-loading="loadingQuotaDetails" :data="quotaBatchDetails" stripe size="small" max-height="460">
        <el-table-column prop="email" label="邮箱" min-width="190" />
        <el-table-column label="状态" width="95">
          <template #default="{ row }"><StatusTag :status="row.status" /></template>
        </el-table-column>
        <el-table-column prop="before_quotas_json" label="操作前" min-width="200" show-overflow-tooltip />
        <el-table-column prop="after_quotas_json" label="操作后" min-width="200" show-overflow-tooltip />
        <el-table-column prop="result_detail_json" label="执行详情" min-width="200" show-overflow-tooltip />
        <el-table-column prop="error_message" label="错误" min-width="160" show-overflow-tooltip />
      </el-table>
    </el-dialog>

    <!-- 单用户实时限额抽屉 -->
    <el-drawer v-model="userQuotaDrawerVisible" :title="`用户平台限额 · ${inspectedUser?.email ?? ''}`" size="min(620px, 95vw)">
      <div v-if="inspectedUser" style="margin-bottom: 14px; display: flex; justify-content: space-between; align-items: center">
        <div>当前账户余额：<strong>${{ Number(inspectedUser.balance).toFixed(2) }}</strong></div>
        <div style="display: flex; gap: 8px">
          <el-button size="small" :loading="loadingUserQuotas" @click="reloadInspectedUserQuotas">刷新</el-button>
          <el-button
            size="small"
            type="warning"
            :disabled="hasActiveQuotaBatch || resettingUserId !== null || resettingPlatformKey !== null"
            :loading="resettingUserId === inspectedUser.id"
            @click="quickResetSingleUserAllQuotas(inspectedUser)"
          >
            重置全部已配置平台
          </el-button>
        </div>
      </div>

      <el-table v-loading="loadingUserQuotas" :data="inspectedUserQuotas" stripe size="small" style="margin-bottom: 16px">
        <el-table-column label="平台" width="110">
          <template #default="{ row }">{{ platformDisplayName(row.platform) }}</template>
        </el-table-column>
        <el-table-column label="日 (已用/上限/重置)" min-width="145">
          <template #default="{ row }">
            <div>${{ row.daily_usage_usd.toFixed(2) }} / {{ row.daily_limit_usd != null ? `$${row.daily_limit_usd}` : '不限' }}</div>
            <div v-if="row.daily_window_resets_at" class="muted" style="font-size: 11px">重置: {{ formatDateTime(row.daily_window_resets_at) }}</div>
          </template>
        </el-table-column>
        <el-table-column label="周 (已用/上限/重置)" min-width="145">
          <template #default="{ row }">
            <div>${{ row.weekly_usage_usd.toFixed(2) }} / {{ row.weekly_limit_usd != null ? `$${row.weekly_limit_usd}` : '不限' }}</div>
            <div v-if="row.weekly_window_resets_at" class="muted" style="font-size: 11px">重置: {{ formatDateTime(row.weekly_window_resets_at) }}</div>
          </template>
        </el-table-column>
        <el-table-column label="月 (已用/上限/重置)" min-width="145">
          <template #default="{ row }">
            <div>${{ row.monthly_usage_usd.toFixed(2) }} / {{ row.monthly_limit_usd != null ? `$${row.monthly_limit_usd}` : '不限' }}</div>
            <div v-if="row.monthly_window_resets_at" class="muted" style="font-size: 11px">重置: {{ formatDateTime(row.monthly_window_resets_at) }}</div>
          </template>
        </el-table-column>
        <el-table-column label="操作" width="90">
          <template #default="{ row }">
            <el-button
              size="small"
              plain
              :disabled="hasActiveQuotaBatch || resettingUserId !== null || resettingPlatformKey !== null"
              :loading="resettingPlatformKey === `${inspectedUser!.id}:${row.platform}`"
              @click="resetSingleUserSinglePlatform(inspectedUser!, row.platform)"
            >
              重置
            </el-button>
          </template>
        </el-table-column>
      </el-table>

      <div v-if="inspectedUserQuotas.length === 0 && !loadingUserQuotas" class="muted" style="margin-bottom: 16px">该用户暂未配置任何平台限额。</div>

      <el-divider>单用户快捷修改限额</el-divider>
      <el-form label-width="95px" size="small">
        <el-form-item label="目标平台">
          <el-select v-model="singleUserPatch.platform" style="width: 100%">
            <el-option v-for="p in allowedPlatforms" :key="p" :label="platformDisplayName(p)" :value="p" />
          </el-select>
        </el-form-item>
        <el-form-item label="日限额">
          <div class="inline-dim">
            <el-select v-model="singleUserPatch.dailyOp" style="width: 105px">
              <el-option label="不修改" value="unchanged" />
              <el-option label="设为金额" value="set" />
              <el-option label="清空不限" value="clear" />
            </el-select>
            <el-input-number v-if="singleUserPatch.dailyOp === 'set'" v-model="singleUserPatch.dailyValue" :min="0.01" :precision="2" />
          </div>
        </el-form-item>
        <el-form-item label="周限额">
          <div class="inline-dim">
            <el-select v-model="singleUserPatch.weeklyOp" style="width: 105px">
              <el-option label="不修改" value="unchanged" />
              <el-option label="设为金额" value="set" />
              <el-option label="清空不限" value="clear" />
            </el-select>
            <el-input-number v-if="singleUserPatch.weeklyOp === 'set'" v-model="singleUserPatch.weeklyValue" :min="0.01" :precision="2" />
          </div>
        </el-form-item>
        <el-form-item label="月限额">
          <div class="inline-dim">
            <el-select v-model="singleUserPatch.monthlyOp" style="width: 105px">
              <el-option label="不修改" value="unchanged" />
              <el-option label="设为金额" value="set" />
              <el-option label="清空不限" value="clear" />
            </el-select>
            <el-input-number v-if="singleUserPatch.monthlyOp === 'set'" v-model="singleUserPatch.monthlyValue" :min="0.01" :precision="2" />
          </div>
        </el-form-item>
        <el-form-item>
          <el-button
            type="primary"
            :disabled="hasActiveQuotaBatch || resettingUserId !== null || resettingPlatformKey !== null"
            :loading="savingSingleUserQuota"
            @click="submitSingleUserQuotaPatch"
          >
            应用到该用户
          </el-button>
        </el-form-item>
      </el-form>
    </el-drawer>

    <!-- 审计快照详情弹窗 -->
    <el-dialog v-model="auditSnapshotVisible" title="审计日志变更快照" width="min(720px, calc(100vw - 24px))">
      <div v-if="activeAuditLog" class="audit-snapshot">
        <div><strong>摘要：</strong>{{ activeAuditLog.summary }}</div>
        <div v-if="activeAuditLog.error_message" class="neg-balance"><strong>错误：</strong>{{ activeAuditLog.error_message }}</div>
        <div v-if="activeAuditLog.before_json">
          <div class="snapshot-label">操作前 (before_json)</div>
          <pre class="json-pre">{{ prettyJSON(activeAuditLog.before_json) }}</pre>
        </div>
        <div v-if="activeAuditLog.after_json">
          <div class="snapshot-label">操作后 (after_json)</div>
          <pre class="json-pre">{{ prettyJSON(activeAuditLog.after_json) }}</pre>
        </div>
        <div v-if="activeAuditLog.metadata_json">
          <div class="snapshot-label">附加元数据 (metadata_json)</div>
          <pre class="json-pre">{{ prettyJSON(activeAuditLog.metadata_json) }}</pre>
        </div>
      </div>
    </el-dialog>
  </AppLayout>
</template>

<script setup lang="ts">
import { computed, onBeforeUnmount, onMounted, reactive, ref, watch } from 'vue'
import { CaretRight, Delete, Edit, Plus, Refresh, Search } from '@element-plus/icons-vue'
import { ElMessage, ElMessageBox } from 'element-plus'
import AppLayout from '@/components/AppLayout.vue'
import AsyncBatchProgressCard from '@/components/AsyncBatchProgressCard.vue'
import StatusTag from '@/components/StatusTag.vue'
import ScheduleConfigPicker from '@/components/ScheduleConfigPicker.vue'
import TargetUserPicker from '@/components/TargetUserPicker.vue'
import {
  batchResetPlatformQuotas,
  batchSetPlatformQuotas,
  createBalanceScheduleRule,
  deleteBalanceScheduleRule,
  getBalanceOperationRun,
  getPlatformQuotaBatch,
  getPlatformQuotaScheduleRule,
  getUserPlatformQuotas,
  listBalanceMgmtAuditLogs,
  listBalanceMgmtUsers,
  listBalanceOperationRunDetails,
  listBalanceOperationRuns,
  listBalanceScheduleRules,
  listPlatformQuotaBatchDetails,
  listPlatformQuotaBatches,
  retryFailedBalanceOperationRun,
  runAdhocBalanceOperation,
  runBalanceScheduleRuleNow,
  runPlatformQuotaScheduleRuleNow,
  savePlatformQuotaScheduleRule,
  toggleBalanceScheduleRule,
  updateBalanceScheduleRule,
  type BalanceMgmtAuditLog,
  type BalanceOperationRun,
  type BalanceOperationRunDetail,
  type BalanceScheduleRule,
  type PaginatedResult,
  type PlatformQuota,
  type PlatformQuotaBatch,
  type PlatformQuotaBatchDetail,
  type PlatformQuotaScheduleRule,
  type TargetUserConfigPayload,
  type UpstreamBalanceUser,
  type UpstreamBalanceUsersPage,
} from '@/api/balanceMgmt'
import {
  buildPlatformQuotaPatchPayload,
  COMMON_TIMEZONES,
  computeBatchProgressPercent,
  detectBrowserTimezone,
  formatBalanceModeLabel,
  formatDateTime,
  formatScheduleSummary,
  formatTriggerTypeLabel,
  generateClientRequestID,
  getProcessedUserCount,
  isAsyncActiveStatus,
  platformDisplayName,
  todayDateString,
  type PlatformQuotaFormRow,
  type ScheduleConfigFields,
} from '@/utils/balanceMgmt'

const activeTab = ref('schedules')
const usersPage = ref<UpstreamBalanceUsersPage>({
  items: [],
  total: 0,
  page: 1,
  page_size: 10,
  pages: 0,
  allowed_platforms: [],
})
const allowedPlatforms = ref<string[]>([])
const loadingUsers = ref(false)

// Schedules & runs
const rules = ref<BalanceScheduleRule[]>([])
const loadingSchedules = ref(false)
const runningRuleId = ref<number | null>(null)
const retryingRunId = ref<number | null>(null)
const runsPage = ref<PaginatedResult<BalanceOperationRun>>({ items: [], total: 0, page: 1, page_size: 10, pages: 0 })
const runFilter = reactive({ trigger_type: '', status: '' })

// Rule dialog
const ruleDialogVisible = ref(false)
const editingRuleId = ref<number | null>(null)
const savingRule = ref(false)
const ruleForm = reactive({
  name: '',
  enabled: true,
  mode: 'reset_set' as 'reset_set' | 'add' | 'reclaim_zero',
  amount: 200,
  note: '',
  reset_platform_quotas: false,
  reset_platforms: [] as string[],
})
const ruleScheduleModel = ref<ScheduleConfigFields>(defaultScheduleConfig())
const ruleTargetModel = ref<TargetUserConfigPayload>(defaultTargetConfig())

// Adhoc dialog
const adhocDialogVisible = ref(false)
const submittingAdhoc = ref(false)
const adhocForm = reactive({
  mode: 'reset_set' as 'reset_set' | 'add' | 'reclaim_zero',
  amount: 200,
  note: '',
  reset_platform_quotas: false,
  reset_platforms: [] as string[],
})
const adhocTargetModel = ref<TargetUserConfigPayload>(defaultTargetConfig())

// Run details dialog
const runDetailDialogVisible = ref(false)
const activeRun = ref<BalanceOperationRun | null>(null)
const runDetails = ref<BalanceOperationRunDetail[]>([])
const loadingRunDetails = ref(false)

// Platform quota batch set/reset
const selectedPatchPlatforms = ref<string[]>([])
const quotaPatchRows = ref<PlatformQuotaFormRow[]>([])
const quotaSetTarget = ref<TargetUserConfigPayload>(defaultTargetConfig())
const submittingQuotaSet = ref(false)
const quotaScheduleRule = ref<PlatformQuotaScheduleRule | null>(null)
const quotaScheduleHydrated = ref(false)
const savingQuotaSchedule = ref(false)
const runningQuotaScheduleNow = ref(false)
const quotaMaintenanceRunNowReqID = ref(generateClientRequestID('qmaint'))
const quotaMaintenanceForm = reactive({
  enabled: false,
  interval_hours: 1,
  timezone: detectBrowserTimezone(),
})

function canonicalQuotaMaintenanceSnapshot(params: {
  enabled: boolean
  interval_hours: number
  timezone: string
  patches: ReturnType<typeof buildPlatformQuotaPatchPayload>
  target: TargetUserConfigPayload
}) {
  return JSON.stringify({
    enabled: Boolean(params.enabled),
    interval_hours: Number(params.interval_hours || 1),
    timezone: (params.timezone || 'Asia/Shanghai').trim(),
    patches: [...(params.patches ?? [])].sort((a, b) => a.platform.localeCompare(b.platform)),
    target: {
      target_scope: params.target.target_scope || 'all',
      exclude_admin: Boolean(params.target.exclude_admin),
      exclude_disabled: Boolean(params.target.exclude_disabled),
      selected_user_ids: [...(params.target.selected_user_ids ?? [])].sort((a, b) => a - b),
      excluded_user_ids: [...(params.target.excluded_user_ids ?? [])].sort((a, b) => a - b),
    },
  })
}

const hasSavedQuotaMaintenancePatches = computed(() =>
  (quotaScheduleRule.value?.patches ?? []).some(
    (p) => p.daily?.op === 'set' || p.weekly?.op === 'set' || p.monthly?.op === 'set',
  ),
)

const quotaMaintenanceDirty = computed(() => {
  const saved = quotaScheduleRule.value
  if (!saved || !saved.created_at) {
    return quotaMaintenanceForm.enabled
  }
  const currentSnap = canonicalQuotaMaintenanceSnapshot({
    enabled: quotaMaintenanceForm.enabled,
    interval_hours: quotaMaintenanceForm.interval_hours,
    timezone: quotaMaintenanceForm.timezone,
    patches: buildPlatformQuotaPatchPayload(quotaPatchRows.value),
    target: quotaSetTarget.value,
  })
  const savedSnap = canonicalQuotaMaintenanceSnapshot({
    enabled: saved.enabled,
    interval_hours: saved.interval_hours,
    timezone: saved.timezone,
    patches: saved.patches ?? [],
    target: saved,
  })
  return currentSnap !== savedSnap
})

function formatQuotaScheduleRuleScope(rule: PlatformQuotaScheduleRule): string {
  const platforms = (rule.patches ?? []).map((p) => platformDisplayName(p.platform)).join('、') || '未配置平台'
  const scope = rule.target_scope === 'selected' ? `指定 ${rule.selected_user_ids?.length ?? 0} 人` : '全量用户'
  return `${platforms} · ${scope} · 每 ${rule.interval_hours} 小时`
}

const quotaResetPlatforms = ref<string[]>([])
const quotaResetTarget = ref<TargetUserConfigPayload>(defaultTargetConfig())
const submittingQuotaReset = ref(false)

const userSearch = ref('')
let usersListReqSeq = 0

const quotaBatchesPage = ref<PaginatedResult<PlatformQuotaBatch>>({ items: [], total: 0, page: 1, page_size: 10, pages: 0 })
const quotaDetailDialogVisible = ref(false)
const activeQuotaBatch = ref<PlatformQuotaBatch | null>(null)
const quotaBatchDetails = ref<PlatformQuotaBatchDetail[]>([])
const loadingQuotaDetails = ref(false)

// Async tracking & duplicate submission prevention
const trackedBalanceRun = ref<BalanceOperationRun | null>(null)
const trackedQuotaBatch = ref<PlatformQuotaBatch | null>(null)
const cardQuotaSetBatch = ref<PlatformQuotaBatch | null>(null)
const cardQuotaResetBatch = ref<PlatformQuotaBatch | null>(null)
const hasActiveBalanceRun = computed(() => isAsyncActiveStatus(trackedBalanceRun.value?.status))
const hasActiveQuotaBatch = computed(() => isAsyncActiveStatus(trackedQuotaBatch.value?.status))

function syncCardQuotaBatch(batch: PlatformQuotaBatch) {
  if (batch.action_type === 'set_limits') {
    cardQuotaSetBatch.value = batch
  } else if (batch.action_type === 'reset_windows') {
    cardQuotaResetBatch.value = batch
  }
}

function syncTrackedQuotaCardsFromItems(items: PlatformQuotaBatch[]) {
  for (const item of items) {
    if (
      isAsyncActiveStatus(item.status) ||
      cardQuotaSetBatch.value?.id === item.id ||
      cardQuotaResetBatch.value?.id === item.id
    ) {
      syncCardQuotaBatch(item)
    }
  }
}
const adhocClientRequestID = ref('')
const quotaSetClientRequestID = ref(generateClientRequestID('qset'))
const quotaResetClientRequestID = ref(generateClientRequestID('qreset'))
const resettingUserId = ref<number | null>(null)
const resettingPlatformKey = ref<string | null>(null)
let pollTimer: number | undefined
let pollInFlight = false
let runsListReqSeq = 0
let batchesListReqSeq = 0
let runDetailsReqSeq = 0
let quotaDetailsReqSeq = 0
let userQuotasReqSeq = 0

watch([adhocForm, adhocTargetModel], () => {
  if (adhocDialogVisible.value) {
    adhocClientRequestID.value = generateClientRequestID('adhoc')
  }
}, { deep: true })

watch([quotaPatchRows, quotaSetTarget], () => {
  quotaSetClientRequestID.value = generateClientRequestID('qset')
}, { deep: true })

watch([quotaResetPlatforms, quotaResetTarget], () => {
  quotaResetClientRequestID.value = generateClientRequestID('qreset')
}, { deep: true })

// Single user quota drawer
const userQuotaDrawerVisible = ref(false)
const inspectedUser = ref<UpstreamBalanceUser | null>(null)
const inspectedUserQuotas = ref<PlatformQuota[]>([])
const loadingUserQuotas = ref(false)
const savingSingleUserQuota = ref(false)
const singleUserPatch = reactive<PlatformQuotaFormRow>({
  platform: 'openai',
  dailyOp: 'unchanged',
  dailyValue: 10,
  weeklyOp: 'unchanged',
  weeklyValue: 50,
  monthlyOp: 'unchanged',
  monthlyValue: 200,
})

// Audit logs
const loadingAudit = ref(false)
const auditPage = ref<PaginatedResult<BalanceMgmtAuditLog>>({ items: [], total: 0, page: 1, page_size: 15, pages: 0 })
const auditFilter = reactive({
  category: '',
  action: '',
  status: '',
  actor: '',
  search: '',
  timeRange: null as [Date, Date] | null,
  page: 1,
})
const auditSnapshotVisible = ref(false)
const activeAuditLog = ref<BalanceMgmtAuditLog | null>(null)

function defaultScheduleConfig(): ScheduleConfigFields {
  const tz = detectBrowserTimezone()
  return {
    schedule_type: 'monthly',
    timezone: tz,
    day_of_month: 1,
    weekday: 1,
    interval_value: 1,
    time_of_day: '00:00:00',
    anchor_date: todayDateString(tz),
    cron_expr: '0 0 0 1 * *',
  }
}

function defaultTargetConfig(): TargetUserConfigPayload {
  return {
    target_scope: 'all',
    exclude_admin: true,
    exclude_disabled: true,
    selected_user_ids: [],
    excluded_user_ids: [],
  }
}

async function loadUsers(page = usersPage.value.page || 1) {
  const seq = ++usersListReqSeq
  loadingUsers.value = true
  try {
    const res = await listBalanceMgmtUsers({
      page,
      page_size: usersPage.value.page_size || 10,
      search: userSearch.value.trim() || undefined,
    })
    if (seq !== usersListReqSeq) {
      return
    }
    usersPage.value = res
    allowedPlatforms.value = res.allowed_platforms ?? []
    if (inspectedUser.value) {
      const updated = res.items.find((u) => u.id === inspectedUser.value?.id)
      if (updated) {
        inspectedUser.value = updated
      }
    }
  } catch (err: any) {
    if (seq === usersListReqSeq) {
      ElMessage.error(err?.message || '加载用户列表失败')
    }
  } finally {
    if (seq === usersListReqSeq) {
      loadingUsers.value = false
    }
  }
}

function onUsersPageSizeChange(size: number) {
  usersPage.value.page_size = size
  void loadUsers(1)
}

async function loadSchedules() {
  loadingSchedules.value = true
  try {
    rules.value = await listBalanceScheduleRules()
  } catch (err: any) {
    ElMessage.error(err?.message || '加载定时规则失败')
  } finally {
    loadingSchedules.value = false
  }
}

async function loadRuns(page = 1) {
  const seq = ++runsListReqSeq
  try {
    const res = await listBalanceOperationRuns({
      trigger_type: runFilter.trigger_type || undefined,
      status: runFilter.status || undefined,
      page,
      page_size: 10,
    })
    if (seq !== runsListReqSeq) {
      return
    }
    runsPage.value = res
    if (!hasActiveBalanceRun.value) {
      const active = res.items.find((item) => isAsyncActiveStatus(item.status))
      if (active) {
        trackedBalanceRun.value = active
        ensurePolling()
      }
    }
  } catch (err: any) {
    ElMessage.error(err?.message || '加载执行批次失败')
  }
}

async function loadQuotaBatches(page = 1) {
  const seq = ++batchesListReqSeq
  try {
    const res = await listPlatformQuotaBatches({ page, page_size: 10 })
    if (seq !== batchesListReqSeq) {
      return
    }
    quotaBatchesPage.value = res
    syncTrackedQuotaCardsFromItems(res.items)
    if (!hasActiveQuotaBatch.value) {
      const active = res.items.find((item) => isAsyncActiveStatus(item.status))
      if (active) {
        trackedQuotaBatch.value = active
        ensurePolling()
      }
    }
  } catch (err: any) {
    ElMessage.error(err?.message || '加载限额批次失败')
  }
}

async function discoverActiveBalanceRun() {
  try {
    const res = await listBalanceOperationRuns({ page: 1, page_size: 10 })
    const active = res.items.find((item) => isAsyncActiveStatus(item.status))
    if (active) {
      trackedBalanceRun.value = active
      ensurePolling()
    }
    if (!runFilter.trigger_type && !runFilter.status && (runsPage.value.page || 1) === 1) {
      runsPage.value = res
    } else {
      await loadRuns(runsPage.value.page || 1)
    }
  } catch {
    // Ignore transient discovery error
  }
}

async function discoverActiveQuotaBatch() {
  try {
    const res = await listPlatformQuotaBatches({ page: 1, page_size: 10 })
    syncTrackedQuotaCardsFromItems(res.items)
    const active = res.items.find((item) => isAsyncActiveStatus(item.status))
    if (active) {
      trackedQuotaBatch.value = active
      ensurePolling()
    }
    if ((quotaBatchesPage.value.page || 1) === 1) {
      quotaBatchesPage.value = res
    } else {
      await loadQuotaBatches(quotaBatchesPage.value.page || 1)
    }
  } catch {
    // Ignore transient discovery error
  }
}

function stopPolling() {
  if (pollTimer !== undefined) {
    window.clearInterval(pollTimer)
    pollTimer = undefined
  }
}

function ensurePolling() {
  if (!hasActiveBalanceRun.value && !hasActiveQuotaBatch.value) {
    stopPolling()
    return
  }
  if (pollTimer !== undefined) {
    return
  }
  pollTimer = window.setInterval(() => {
    void pollActiveTasksTick()
  }, 1500)
}

async function pollBalanceRunTick() {
  const runningBalance = trackedBalanceRun.value
  if (!runningBalance || !isAsyncActiveStatus(runningBalance.status)) {
    return
  }
  const freshRun = await getBalanceOperationRun(runningBalance.id)
  if (runDetailDialogVisible.value && activeRun.value?.id === freshRun.id) {
    const detailSeq = ++runDetailsReqSeq
    activeRun.value = freshRun
    const details = await listBalanceOperationRunDetails(freshRun.id)
    if (detailSeq === runDetailsReqSeq && runDetailDialogVisible.value && activeRun.value?.id === freshRun.id) {
      runDetails.value = details
    }
  }
  if (isAsyncActiveStatus(freshRun.status)) {
    trackedBalanceRun.value = freshRun
    await loadRuns(runsPage.value.page || 1)
    return
  }
  trackedBalanceRun.value = null
  notifyBatchOutcome(freshRun, formatTriggerTypeLabel(freshRun.trigger_type))
  const tasks: Promise<unknown>[] = [
    loadUsers(),
    loadSchedules(),
    loadRuns(runsPage.value.page || 1),
    loadAuditLogs(auditFilter.page || 1),
  ]
  if (freshRun.reset_platform_quotas && userQuotaDrawerVisible.value && inspectedUser.value) {
    tasks.push(reloadInspectedUserQuotas())
  }
  await Promise.all(tasks)
}

async function pollQuotaBatchTick() {
  const runningBatch = trackedQuotaBatch.value
  if (!runningBatch || !isAsyncActiveStatus(runningBatch.status)) {
    return
  }
  let freshBatch: PlatformQuotaBatch
  try {
    freshBatch = await getPlatformQuotaBatch(runningBatch.id)
  } catch (err: any) {
    if (err?.status === 404) {
      trackedQuotaBatch.value = null
      if (cardQuotaSetBatch.value?.id === runningBatch.id) {
        cardQuotaSetBatch.value = null
      }
      if (quotaDetailDialogVisible.value && activeQuotaBatch.value?.id === runningBatch.id) {
        quotaDetailDialogVisible.value = false
      }
      ElMessage.info('定时限额补全检查完成：匹配用户均已有配置，已自动跳过')
      await Promise.all([
        loadQuotaScheduleRule(),
        loadQuotaBatches(quotaBatchesPage.value.page || 1),
        loadAuditLogs(auditFilter.page || 1),
      ])
      return
    }
    throw err
  }
  syncCardQuotaBatch(freshBatch)
  if (quotaDetailDialogVisible.value && activeQuotaBatch.value?.id === freshBatch.id) {
    const detailSeq = ++quotaDetailsReqSeq
    activeQuotaBatch.value = freshBatch
    const details = await listPlatformQuotaBatchDetails(freshBatch.id)
    if (detailSeq === quotaDetailsReqSeq && quotaDetailDialogVisible.value && activeQuotaBatch.value?.id === freshBatch.id) {
      quotaBatchDetails.value = details
    }
  }
  if (isAsyncActiveStatus(freshBatch.status)) {
    trackedQuotaBatch.value = freshBatch
    await loadQuotaBatches(quotaBatchesPage.value.page || 1)
    return
  }
  trackedQuotaBatch.value = null
  notifyBatchOutcome(
    freshBatch,
    freshBatch.action_type === 'set_limits' ? (freshBatch.fill_missing ? '平台限额补全' : '平台限额设置') : '平台限额重置',
  )
  const tasks: Promise<unknown>[] = [
    loadQuotaBatches(quotaBatchesPage.value.page || 1),
    loadAuditLogs(auditFilter.page || 1),
  ]
  if (freshBatch.action_type === 'set_limits') {
    tasks.push(loadQuotaScheduleRule())
  }
  if (userQuotaDrawerVisible.value && inspectedUser.value) {
    tasks.push(reloadInspectedUserQuotas())
  }
  await Promise.all(tasks)
}

async function pollActiveTasksTick() {
  if (pollInFlight) {
    return
  }
  if (!hasActiveBalanceRun.value && !hasActiveQuotaBatch.value) {
    stopPolling()
    return
  }
  pollInFlight = true
  try {
    await Promise.allSettled([pollBalanceRunTick(), pollQuotaBatchTick()])
  } finally {
    pollInFlight = false
    if (!hasActiveBalanceRun.value && !hasActiveQuotaBatch.value) {
      stopPolling()
    }
  }
}

function startTrackingBalanceRun(run: BalanceOperationRun, label: string) {
  if (!isAsyncActiveStatus(run.status)) {
    notifyBatchOutcome(run, label)
    void refreshSchedulesTab()
    return
  }
  trackedBalanceRun.value = run
  ElMessage.info(`${label}已提交，正在后台执行`)
  ensurePolling()
  void loadRuns(1)
}

function startTrackingQuotaBatch(batch: PlatformQuotaBatch, label: string) {
  syncCardQuotaBatch(batch)
  if (!isAsyncActiveStatus(batch.status)) {
    notifyBatchOutcome(batch, label)
    void Promise.all([loadQuotaBatches(1), loadAuditLogs(auditFilter.page || 1)])
    return
  }
  trackedQuotaBatch.value = batch
  ElMessage.info(`${label}已提交，正在后台执行`)
  ensurePolling()
  void loadQuotaBatches(1)
}

function showAsyncConflictOrError(err: any, fallback: string) {
  const reason = err?.reason
  if (reason === 'balance_operation_in_progress') {
    ElMessage.warning('已有余额任务正在后台执行，请等待完成后再提交')
    void discoverActiveBalanceRun()
    return
  }
  if (reason === 'platform_quota_batch_in_progress') {
    ElMessage.warning('已有平台限额批处理正在后台执行，请等待完成后再提交')
    void discoverActiveQuotaBatch()
    return
  }
  if (reason === 'client_request_id_conflict') {
    ElMessage.warning('请求标识冲突，请刷新后重试')
    return
  }
  ElMessage.error(err?.message || fallback)
}

async function loadAuditLogs(page = 1) {
  loadingAudit.value = true
  auditFilter.page = page
  try {
    const startAt = auditFilter.timeRange?.[0] ? auditFilter.timeRange[0].toISOString() : undefined
    const endAt = auditFilter.timeRange?.[1] ? auditFilter.timeRange[1].toISOString() : undefined
    auditPage.value = await listBalanceMgmtAuditLogs({
      category: auditFilter.category || undefined,
      action: auditFilter.action.trim() || undefined,
      status: auditFilter.status || undefined,
      actor: auditFilter.actor.trim() || undefined,
      search: auditFilter.search.trim() || undefined,
      start_at: startAt,
      end_at: endAt,
      page,
      page_size: 15,
    })
  } catch (err: any) {
    ElMessage.error(err?.message || '加载审计日志失败')
  } finally {
    loadingAudit.value = false
  }
}

async function refreshSchedulesTab() {
  await Promise.all([loadUsers(), loadSchedules(), loadRuns(runsPage.value.page || 1), loadAuditLogs(auditFilter.page || 1)])
}

function openCreateRuleDialog() {
  editingRuleId.value = null
  ruleForm.name = ''
  ruleForm.enabled = true
  ruleForm.mode = 'reset_set'
  ruleForm.amount = 200
  ruleForm.note = ''
  ruleForm.reset_platform_quotas = false
  ruleForm.reset_platforms = []
  ruleScheduleModel.value = defaultScheduleConfig()
  ruleTargetModel.value = defaultTargetConfig()
  ruleDialogVisible.value = true
}

function openEditRuleDialog(rule: BalanceScheduleRule) {
  editingRuleId.value = rule.id
  ruleForm.name = rule.name
  ruleForm.enabled = rule.enabled
  ruleForm.mode = rule.mode
  ruleForm.amount = rule.mode === 'reclaim_zero' ? 200 : rule.amount
  ruleForm.note = rule.note
  ruleForm.reset_platform_quotas = rule.reset_platform_quotas
  ruleForm.reset_platforms = [...(rule.reset_platforms ?? [])]
  ruleScheduleModel.value = {
    schedule_type: rule.schedule_type,
    timezone: rule.timezone,
    day_of_month: rule.day_of_month,
    weekday: rule.weekday,
    interval_value: rule.interval_value,
    time_of_day: rule.time_of_day,
    anchor_date: rule.anchor_date,
    cron_expr: rule.cron_expr,
  }
  ruleTargetModel.value = {
    target_scope: rule.target_scope,
    exclude_admin: rule.exclude_admin,
    exclude_disabled: rule.exclude_disabled,
    selected_user_ids: [...(rule.selected_user_ids ?? [])],
    excluded_user_ids: [...(rule.excluded_user_ids ?? [])],
  }
  ruleDialogVisible.value = true
}

async function saveRule() {
  if (!ruleForm.name.trim()) {
    ElMessage.warning('请填写规则名称')
    return
  }
  savingRule.value = true
  try {
    const payload = {
      name: ruleForm.name.trim(),
      enabled: ruleForm.enabled,
      mode: ruleForm.mode,
      amount: ruleForm.mode === 'reclaim_zero' ? 0 : Number(ruleForm.amount),
      note: ruleForm.note.trim(),
      ...ruleScheduleModel.value,
      timezone: ruleScheduleModel.value.timezone.trim(),
      cron_expr: ruleScheduleModel.value.cron_expr.trim(),
      ...ruleTargetModel.value,
      reset_platform_quotas: ruleForm.reset_platform_quotas,
      reset_platforms: ruleForm.reset_platform_quotas ? ruleForm.reset_platforms : [],
    }
    if (editingRuleId.value) {
      await updateBalanceScheduleRule(editingRuleId.value, payload)
      ElMessage.success('定时规则已更新')
    } else {
      await createBalanceScheduleRule(payload)
      ElMessage.success('定时规则已创建')
    }
    ruleDialogVisible.value = false
    await refreshSchedulesTab()
  } catch (err: any) {
    ElMessage.error(err?.message || '保存失败')
  } finally {
    savingRule.value = false
  }
}

async function onToggleRule(rule: BalanceScheduleRule, enabled: boolean) {
  try {
    await toggleBalanceScheduleRule(rule.id, enabled)
    ElMessage.success(enabled ? '规则已启用' : '规则已停用')
    await refreshSchedulesTab()
  } catch (err: any) {
    ElMessage.error(err?.message || '切换状态失败')
  }
}

function notifyBatchOutcome(
  res: { status: string; succeeded_users: number; failed_users: number; skipped_users: number; error_message?: string },
  title: string,
) {
  const summary = `成功 ${res.succeeded_users}，失败 ${res.failed_users}，跳过 ${res.skipped_users}`
  if (res.status === 'failed' || (res.succeeded_users === 0 && res.failed_users > 0)) {
    ElMessage.error(res.error_message ? `${title}失败：${res.error_message}` : `${title}失败（${summary}）`)
    return
  }
  if (res.failed_users > 0 || res.status === 'completed_with_failures') {
    ElMessage.warning(`${title}部分失败：${summary}`)
    return
  }
  ElMessage.success(`${title}完成：${summary}`)
}

async function onDeleteRule(rule: BalanceScheduleRule) {
  try {
    await ElMessageBox.confirm(`确认删除定时规则「${rule.name}」吗？历史执行记录仍会保留。`, '删除确认', { type: 'warning' })
  } catch {
    return
  }
  try {
    await deleteBalanceScheduleRule(rule.id)
    ElMessage.success('规则已删除')
    await refreshSchedulesTab()
  } catch (err: any) {
    ElMessage.error(err?.message || '删除失败')
  }
}

async function onRunRuleNow(rule: BalanceScheduleRule) {
  try {
    await ElMessageBox.confirm(`确认立即执行规则「${rule.name}」（${formatBalanceModeLabel(rule.mode)}）吗？`, '立即执行确认', { type: 'warning' })
  } catch {
    return
  }
  runningRuleId.value = rule.id
  try {
    const run = await runBalanceScheduleRuleNow(rule.id, {
      client_request_id: generateClientRequestID(`rule-${rule.id}`),
    })
    startTrackingBalanceRun(run, `规则「${rule.name}」`)
  } catch (err: any) {
    showAsyncConflictOrError(err, '执行失败')
  } finally {
    runningRuleId.value = null
  }
}

function openAdhocDialog() {
  adhocForm.mode = 'reset_set'
  adhocForm.amount = 200
  adhocForm.note = ''
  adhocForm.reset_platform_quotas = false
  adhocForm.reset_platforms = []
  adhocTargetModel.value = defaultTargetConfig()
  adhocClientRequestID.value = generateClientRequestID('adhoc')
  adhocDialogVisible.value = true
}

async function submitAdhocRun() {
  submittingAdhoc.value = true
  try {
    const run = await runAdhocBalanceOperation({
      client_request_id: adhocClientRequestID.value || generateClientRequestID('adhoc'),
      mode: adhocForm.mode,
      amount: adhocForm.mode === 'reclaim_zero' ? 0 : Number(adhocForm.amount),
      note: adhocForm.note.trim(),
      ...adhocTargetModel.value,
      reset_platform_quotas: adhocForm.reset_platform_quotas,
      reset_platforms: adhocForm.reset_platform_quotas ? adhocForm.reset_platforms : [],
    })
    adhocClientRequestID.value = ''
    adhocDialogVisible.value = false
    startTrackingBalanceRun(run, '一次性手动执行')
  } catch (err: any) {
    showAsyncConflictOrError(err, '执行失败')
  } finally {
    submittingAdhoc.value = false
  }
}

async function openRunDetails(run: BalanceOperationRun) {
  const detailSeq = ++runDetailsReqSeq
  activeRun.value = run
  runDetails.value = []
  loadingRunDetails.value = true
  runDetailDialogVisible.value = true
  try {
    const [freshRun, details] = await Promise.all([
      getBalanceOperationRun(run.id),
      listBalanceOperationRunDetails(run.id),
    ])
    if (detailSeq !== runDetailsReqSeq || !runDetailDialogVisible.value || activeRun.value?.id !== run.id) {
      return
    }
    activeRun.value = freshRun
    runDetails.value = details
  } catch (err: any) {
    if (detailSeq === runDetailsReqSeq) {
      ElMessage.error(err?.message || '加载执行明细失败')
    }
  } finally {
    if (detailSeq === runDetailsReqSeq) {
      loadingRunDetails.value = false
    }
  }
}

async function onRetryRun(run: BalanceOperationRun) {
  retryingRunId.value = run.id
  try {
    const updated = await retryFailedBalanceOperationRun(run.id, {
      client_request_id: generateClientRequestID(`retry-${run.id}`),
    })
    if (runDetailDialogVisible.value && activeRun.value?.id === run.id) {
      const detailSeq = ++runDetailsReqSeq
      activeRun.value = updated
      const details = await listBalanceOperationRunDetails(run.id)
      if (detailSeq === runDetailsReqSeq && runDetailDialogVisible.value && activeRun.value?.id === run.id) {
        runDetails.value = details
      }
    }
    startTrackingBalanceRun(updated, '重试失败项')
  } catch (err: any) {
    showAsyncConflictOrError(err, '重试失败')
  } finally {
    retryingRunId.value = null
  }
}

function syncQuotaFormRows() {
  const existingMap = new Map(quotaPatchRows.value.map((r) => [r.platform, r]))
  quotaPatchRows.value = selectedPatchPlatforms.value.map((platform) => {
    const existing = existingMap.get(platform)
    if (existing) return existing
    return {
      platform,
      dailyOp: 'unchanged',
      dailyValue: 10,
      weeklyOp: 'unchanged',
      weeklyValue: 50,
      monthlyOp: 'unchanged',
      monthlyValue: 200,
    }
  })
}

async function loadQuotaScheduleRule() {
  try {
    const rule = await getPlatformQuotaScheduleRule()
    quotaScheduleRule.value = rule
    if (!quotaScheduleHydrated.value) {
      quotaScheduleHydrated.value = true
      quotaMaintenanceForm.enabled = Boolean(rule.enabled)
      quotaMaintenanceForm.interval_hours = rule.interval_hours || 1
      quotaMaintenanceForm.timezone = rule.timezone || detectBrowserTimezone()
      if ((rule.patches ?? []).length > 0 && selectedPatchPlatforms.value.length === 0) {
        selectedPatchPlatforms.value = rule.patches.map((p) => p.platform)
        quotaPatchRows.value = rule.patches.map((p) => ({
          platform: p.platform,
          dailyOp: p.daily?.op === 'clear' ? 'unchanged' : (p.daily?.op ?? 'unchanged'),
          dailyValue: p.daily?.value ?? 10,
          weeklyOp: p.weekly?.op === 'clear' ? 'unchanged' : (p.weekly?.op ?? 'unchanged'),
          weeklyValue: p.weekly?.value ?? 50,
          monthlyOp: p.monthly?.op === 'clear' ? 'unchanged' : (p.monthly?.op ?? 'unchanged'),
          monthlyValue: p.monthly?.value ?? 200,
        }))
        quotaSetTarget.value = {
          target_scope: rule.target_scope || 'all',
          exclude_admin: rule.exclude_admin ?? true,
          exclude_disabled: rule.exclude_disabled ?? true,
          selected_user_ids: [...(rule.selected_user_ids ?? [])],
          excluded_user_ids: [...(rule.excluded_user_ids ?? [])],
        }
      }
    }
  } catch {
    // Non-blocking: card can still be used manually
  }
}

async function saveQuotaMaintenanceRule() {
  const patches = buildPlatformQuotaPatchPayload(quotaPatchRows.value)
  const hasClear = quotaPatchRows.value.some(
    (r) => r.dailyOp === 'clear' || r.weeklyOp === 'clear' || r.monthlyOp === 'clear',
  )
  if (hasClear) {
    ElMessage.warning('定时补全维护仅支持“设为金额”或“不修改”，不支持“清空不限”')
    return
  }
  const hasSet = quotaPatchRows.value.some(
    (r) => r.dailyOp === 'set' || r.weeklyOp === 'set' || r.monthlyOp === 'set',
  )
  if (quotaMaintenanceForm.enabled && (!quotaPatchRows.value.length || !hasSet)) {
    ElMessage.warning('开启定时维护前，请先选择至少一个平台并设定至少一个维度金额')
    return
  }
  if (quotaSetTarget.value.target_scope === 'selected' && quotaSetTarget.value.selected_user_ids.length === 0) {
    ElMessage.warning('目标范围为“指定用户”时请至少勾选一位用户')
    return
  }

  savingQuotaSchedule.value = true
  try {
    const saved = await savePlatformQuotaScheduleRule({
      enabled: quotaMaintenanceForm.enabled,
      interval_hours: Math.max(1, Math.min(168, Number(quotaMaintenanceForm.interval_hours) || 1)),
      timezone: quotaMaintenanceForm.timezone || detectBrowserTimezone(),
      patches,
      ...quotaSetTarget.value,
    })
    quotaScheduleRule.value = saved
    quotaMaintenanceForm.enabled = Boolean(saved.enabled)
    quotaMaintenanceForm.interval_hours = saved.interval_hours || 1
    quotaMaintenanceForm.timezone = saved.timezone
    ElMessage.success(saved.enabled ? '定时限额补全配置已保存并启用' : '定时限额补全配置已保存（未启用）')
    await loadAuditLogs(auditFilter.page || 1)
  } catch (err: any) {
    ElMessage.error(err?.message || '保存定时维护配置失败')
  } finally {
    savingQuotaSchedule.value = false
  }
}

async function triggerQuotaMaintenanceNow() {
  runningQuotaScheduleNow.value = true
  try {
    const batch = await runPlatformQuotaScheduleRuleNow({
      client_request_id: quotaMaintenanceRunNowReqID.value,
    })
    quotaMaintenanceRunNowReqID.value = generateClientRequestID('qmaint')
    startTrackingQuotaBatch(batch, '平台限额补全检查')
  } catch (err: any) {
    showAsyncConflictOrError(err, '触发补全失败')
  } finally {
    runningQuotaScheduleNow.value = false
  }
}

async function submitBatchSetQuotas() {
  if (quotaPatchRows.value.length === 0) {
    ElMessage.warning('请至少选择一个目标平台')
    return
  }
  submittingQuotaSet.value = true
  try {
    const batch = await batchSetPlatformQuotas({
      client_request_id: quotaSetClientRequestID.value,
      patches: buildPlatformQuotaPatchPayload(quotaPatchRows.value),
      ...quotaSetTarget.value,
    })
    quotaSetClientRequestID.value = generateClientRequestID('qset')
    startTrackingQuotaBatch(batch, '平台限额批量设置')
  } catch (err: any) {
    showAsyncConflictOrError(err, '批量设置失败')
  } finally {
    submittingQuotaSet.value = false
  }
}

async function submitBatchResetQuotas() {
  try {
    await ElMessageBox.confirm('确认重置匹配用户在所选平台上的全部日/周/月已用额度吗？', '重置确认', { type: 'warning' })
  } catch {
    return
  }
  submittingQuotaReset.value = true
  try {
    const batch = await batchResetPlatformQuotas({
      client_request_id: quotaResetClientRequestID.value,
      platforms: quotaResetPlatforms.value,
      ...quotaResetTarget.value,
    })
    quotaResetClientRequestID.value = generateClientRequestID('qreset')
    startTrackingQuotaBatch(batch, '平台限额批量重置')
  } catch (err: any) {
    showAsyncConflictOrError(err, '批量重置失败')
  } finally {
    submittingQuotaReset.value = false
  }
}

async function openQuotaBatchDetails(batch: PlatformQuotaBatch) {
  const detailSeq = ++quotaDetailsReqSeq
  activeQuotaBatch.value = batch
  quotaBatchDetails.value = []
  loadingQuotaDetails.value = true
  quotaDetailDialogVisible.value = true
  try {
    const [freshBatch, details] = await Promise.all([
      getPlatformQuotaBatch(batch.id),
      listPlatformQuotaBatchDetails(batch.id),
    ])
    if (detailSeq !== quotaDetailsReqSeq || !quotaDetailDialogVisible.value || activeQuotaBatch.value?.id !== batch.id) {
      return
    }
    activeQuotaBatch.value = freshBatch
    quotaBatchDetails.value = details
  } catch (err: any) {
    if (detailSeq === quotaDetailsReqSeq) {
      ElMessage.error(err?.message || '加载批次明细失败')
    }
  } finally {
    if (detailSeq === quotaDetailsReqSeq) {
      loadingQuotaDetails.value = false
    }
  }
}

async function openUserQuotaDrawer(user: UpstreamBalanceUser) {
  inspectedUser.value = user
  inspectedUserQuotas.value = []
  singleUserPatch.platform = allowedPlatforms.value[0] || 'openai'
  singleUserPatch.dailyOp = 'unchanged'
  singleUserPatch.weeklyOp = 'unchanged'
  singleUserPatch.monthlyOp = 'unchanged'
  userQuotaDrawerVisible.value = true
  await reloadInspectedUserQuotas()
}

async function reloadInspectedUserQuotas() {
  const targetUser = inspectedUser.value
  if (!targetUser) return
  const seq = ++userQuotasReqSeq
  loadingUserQuotas.value = true
  try {
    const res = await getUserPlatformQuotas(targetUser.id)
    if (seq !== userQuotasReqSeq || inspectedUser.value?.id !== targetUser.id) {
      return
    }
    inspectedUserQuotas.value = res.platform_quotas ?? []
  } catch (err: any) {
    if (seq === userQuotasReqSeq) {
      ElMessage.error(err?.message || '查询用户限额失败')
    }
  } finally {
    if (seq === userQuotasReqSeq) {
      loadingUserQuotas.value = false
    }
  }
}

async function quickResetSingleUserAllQuotas(user: UpstreamBalanceUser) {
  try {
    await ElMessageBox.confirm(`确认重置用户 ${user.email} 全部已配置平台的日/周/月限额吗？`, '重置确认', { type: 'warning' })
  } catch {
    return
  }
  resettingUserId.value = user.id
  try {
    const batch = await batchResetPlatformQuotas({
      sync: true,
      platforms: [],
      target_scope: 'selected',
      exclude_admin: false,
      exclude_disabled: false,
      selected_user_ids: [user.id],
      excluded_user_ids: [],
    })
    notifyBatchOutcome(batch, '重置限额')
    if (inspectedUser.value?.id === user.id && userQuotaDrawerVisible.value) {
      await reloadInspectedUserQuotas()
    }
    await Promise.all([loadQuotaBatches(1), loadAuditLogs(auditFilter.page || 1)])
  } catch (err: any) {
    showAsyncConflictOrError(err, '重置失败')
  } finally {
    resettingUserId.value = null
  }
}

async function resetSingleUserSinglePlatform(user: UpstreamBalanceUser, platform: string) {
  const key = `${user.id}:${platform}`
  resettingPlatformKey.value = key
  try {
    const batch = await batchResetPlatformQuotas({
      sync: true,
      platforms: [platform],
      target_scope: 'selected',
      exclude_admin: false,
      exclude_disabled: false,
      selected_user_ids: [user.id],
      excluded_user_ids: [],
    })
    notifyBatchOutcome(batch, `${platformDisplayName(platform)} 限额重置`)
    if (inspectedUser.value?.id === user.id && userQuotaDrawerVisible.value) {
      await reloadInspectedUserQuotas()
    }
    await Promise.all([loadQuotaBatches(1), loadAuditLogs(auditFilter.page || 1)])
  } catch (err: any) {
    showAsyncConflictOrError(err, '重置失败')
  } finally {
    resettingPlatformKey.value = null
  }
}

async function submitSingleUserQuotaPatch() {
  const targetUser = inspectedUser.value
  if (!targetUser) return
  savingSingleUserQuota.value = true
  try {
    const batch = await batchSetPlatformQuotas({
      sync: true,
      patches: buildPlatformQuotaPatchPayload([singleUserPatch]),
      target_scope: 'selected',
      exclude_admin: false,
      exclude_disabled: false,
      selected_user_ids: [targetUser.id],
      excluded_user_ids: [],
    })
    notifyBatchOutcome(batch, '用户平台限额更新')
    if (inspectedUser.value?.id === targetUser.id && userQuotaDrawerVisible.value) {
      await reloadInspectedUserQuotas()
    }
    await Promise.all([loadQuotaBatches(1), loadAuditLogs(auditFilter.page || 1)])
  } catch (err: any) {
    showAsyncConflictOrError(err, '更新失败')
  } finally {
    savingSingleUserQuota.value = false
  }
}

function openAuditSnapshot(log: BalanceMgmtAuditLog) {
  activeAuditLog.value = log
  auditSnapshotVisible.value = true
}

function prettyJSON(raw: string): string {
  try {
    return JSON.stringify(JSON.parse(raw), null, 2)
  } catch {
    return raw
  }
}

onMounted(() => {
  void Promise.all([
    loadUsers(1),
    loadSchedules(),
    loadRuns(1),
    loadQuotaScheduleRule(),
    loadQuotaBatches(1),
    loadAuditLogs(1),
  ])
})

onBeforeUnmount(() => {
  stopPolling()
})
</script>

<style scoped>
.section-title {
  font-size: 15px;
  font-weight: 700;
}

.async-banner {
  margin-bottom: 14px;
}

.async-banner__head {
  display: flex;
  align-items: center;
  justify-content: space-between;
  gap: 12px;
  flex-wrap: wrap;
}

.async-banner__desc {
  margin-left: 8px;
  font-size: 13px;
  font-weight: 400;
}

.toolbar-actions {
  display: flex;
  align-items: center;
  gap: 8px;
  flex-wrap: wrap;
}

.empty-box {
  padding: 28px 16px;
  text-align: center;
  border: 1px dashed #d1d5db;
  border-radius: 8px;
}

.rule-cards {
  display: flex;
  flex-direction: column;
  gap: 12px;
}

.rule-card {
  border: 1px solid #e5e7eb;
  border-radius: 8px;
  padding: 14px 16px;
  background: #fafafa;
}

.rule-card__header {
  display: flex;
  align-items: center;
  justify-content: space-between;
  gap: 12px;
  flex-wrap: wrap;
}

.rule-card__title-group {
  display: flex;
  align-items: center;
  gap: 8px;
  flex-wrap: wrap;
}

.rule-card__actions {
  display: flex;
  align-items: center;
  gap: 8px;
  flex-wrap: wrap;
}

.rule-card__meta {
  display: flex;
  flex-wrap: wrap;
  gap: 16px;
  font-size: 13px;
  color: #374151;
  margin-top: 8px;
}

.quota-grid {
  display: grid;
  grid-template-columns: repeat(auto-fit, minmax(420px, 1fr));
  gap: 16px;
}

.sub-card {
  border: 1px solid #e5e7eb;
  border-radius: 8px;
  padding: 14px 16px;
  background: #fcfcfd;
}

.patch-rows {
  display: flex;
  flex-direction: column;
  gap: 10px;
  margin-bottom: 14px;
}

.patch-row {
  border: 1px solid #e5e7eb;
  border-radius: 6px;
  padding: 10px 12px;
  background: #fff;
}

.patch-platform {
  font-weight: 700;
  margin-bottom: 8px;
}

.patch-dims {
  display: flex;
  flex-direction: column;
  gap: 8px;
}

.dim-item {
  display: flex;
  align-items: center;
  gap: 8px;
  flex-wrap: wrap;
}

.dim-label {
  width: 92px;
  font-size: 12px;
  color: #4b5563;
}

.inline-dim {
  display: flex;
  align-items: center;
  gap: 8px;
}

.neg-balance {
  color: #dc2626;
  font-weight: 600;
}

.audit-snapshot {
  display: flex;
  flex-direction: column;
  gap: 10px;
}

.snapshot-label {
  font-size: 12px;
  font-weight: 600;
  color: #4b5563;
  margin-bottom: 4px;
}

.json-pre {
  margin: 0;
  padding: 10px;
  border-radius: 6px;
  background: #0f172a;
  color: #e2e8f0;
  font-size: 12px;
  overflow: auto;
  max-height: 220px;
}

.maintenance-box {
  margin-top: 8px;
  padding: 12px 14px;
  border-radius: 8px;
  border: 1px solid #dbeafe;
  background: #f8fafc;
}

.maintenance-box__head {
  display: flex;
  align-items: center;
  justify-content: space-between;
  gap: 10px;
  flex-wrap: wrap;
}

.maintenance-box__title {
  display: flex;
  align-items: center;
  gap: 8px;
  flex-wrap: wrap;
  font-size: 13.5px;
  font-weight: 700;
  color: #1e3a8a;
}

.maintenance-box__desc {
  margin-top: 6px;
  font-size: 12px;
  line-height: 1.5;
}

.maintenance-box__controls {
  margin-top: 10px;
  display: flex;
  align-items: center;
  gap: 10px;
  flex-wrap: wrap;
}

.maintenance-box__field {
  display: flex;
  align-items: center;
  gap: 6px;
  font-size: 13px;
  color: #374151;
}

.maintenance-box__actions {
  display: flex;
  align-items: center;
  gap: 8px;
  flex-wrap: wrap;
}

.maintenance-box__status {
  margin-top: 10px;
  padding-top: 8px;
  border-top: 1px dashed #cbd5e1;
  font-size: 12px;
  line-height: 1.6;
}
</style>
