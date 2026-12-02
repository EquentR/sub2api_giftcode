# 用户余额管理、平台限额与外部 OA 充值接入设计规格

## 1. 背景与问题陈述

当前 `sub2api_giftcode` 主要面向用户自助提交兑换码/直充申请以及订阅分组配额重置，但对于采用**账户余额模式**管理额度的团队或组织，仍缺少完整的余额治理与外部流程对接能力：

1. **周期性余额治理缺失**：订阅分组难以按自然月或自定义精确时间重置使用额度，团队希望基于账户余额实现周期性余额下发与上周期结余回收，并能顺带重置平台限额。
2. **平台日/周/月限额管理效率低**：上游 `Wei-Shaw/sub2api`（`v0.2.25+`）虽然原生提供每用户每平台的日/周/月限额接口（`platform-quotas`），但缺乏批量合并设置与批量全窗口重置能力，且其 `PUT` 接口采用全量替换语义，直接调用容易误删其他平台或维度配置。
3. **外部 OA 审批系统无法安全接入**：企业内部常由 OA 流程完成额外额度申请与干系人审批，需要本系统提供基于永久 `app_secret` 授权的外部接口，供 OA 查询用户本自然月已成功申请次数，并在审批通过后触发幂等充值与平台限额重置。
4. **全链路审计需求**：涉及批量资金变动、定时规则变更、限额修改与外部密钥调用，所有重要操作均需留痕可追溯。

本设计完全基于上游 `Wei-Shaw/sub2api`（`v0.2.25+`）现有 Admin API（`x-api-key`），不维护 `sub2api` Fork。

---

## 2. 已确认需求与核心约束

### 2.1 环境与上游前提
- 目标上游版本：`Wei-Shaw/sub2api` `v0.2.25+`（已完整支持 13 个具体平台的 `platform-quotas` 与 `set`/`add`/`subtract` 余额操作）。
- 本系统新增零传递依赖标准库 `github.com/robfig/cron/v3` 解析自定义 Cron，并通过 Go 标准库 `time/tzdata` 内嵌 IANA 时区数据，确保精简容器下任意 IANA 时区均可准确解析。

### 2.2 余额下发与回收语义
- 同时支持三种模式（手动批量与定时任务共用同一执行引擎）：
  1. **重置覆盖模式（`reset_set`）**：回收全部当前余额（含管理员与 OA 额外充值），并下发目标余额 `X`（`X > 0`）。
     - **负余额处理策略（已确认选 A）**：因 `sub2api` 网关采用透支策略允许用户余额扣至负数（如 `-0.45`），执行 `reset_set` 下发 `200` 时直接调用 `POST /api/v1/admin/users/:id/balance` (`operation: "set", balance: 200`)，**用户余额直接覆写为 `200.00`**（自动抹平上周期微小透支，上游 `admin_balance` 流水差值自动记为 `+200.45`）。
  2. **累计下发模式（`add`）**：不回收结余，直接增加 `X`（`X > 0`）。若用户余额为负（如 `-0.45`），累加 `200` 后显示 `199.55`（抵扣透支）。注意：因上游 `POST .../balance (add)` SQL 带有 `balance + delta >= 0` 守卫，当用户大额欠费导致 `before + X < 0` 时，自动降级走 `create-and-redeem`（无 `>= 0` 限制）保证入账成功。
  3. **回收清零模式（`reclaim_zero`）**：清空用户全部正余额结余。若用户当前余额 `<= 0`（含负余额）则标记 `skipped`，不抹除欠费；若 `before > 0`，调用 `POST .../balance (operation: "subtract", balance: cur)`，若遇并发扣费触发负余额错误则重新 `GetUser` 读取最新余额最多重试 2 次（若变为 `<= 0` 则视为成功）。
- 上游 `notes` 均清晰记录下发金额、回收金额及自定义备注，不强制拆成两条上游流水。

### 2.3 定时任务调度与用户筛选
- 允许多条定时规则独立运行。
- 支持 4 种调度类型（均支持精确到秒 `HH:MM:SS`）：
  - **按月（`monthly`）**：每月 `1..31` 日的 `HH:MM:SS`，遇到天数不足的小月（如 2 月、4 月）**自适应在当月最后一天执行**。
  - **按周（`weekly`）**：每 `x` 周（`interval_value >= 1`）的周一至周日 `HH:MM:SS`（基于锚点日期 `anchor_date` 精确计算间隔周）。
  - **按天（`daily`）**：每 `x` 天（`interval_value >= 1`）的 `HH:MM:SS`（基于锚点日期 `anchor_date` 精确计算间隔天）。
  - **自定义 Cron（`cron`）**：支持 6 字段秒级 Cron（`秒 分 时 日 月 周`）并兼容标准 5 字段 Cron（`分 时 日 月 周`）。
- **时区支持**：每条规则持久化 IANA `timezone` 字段；前端新建时**默认读取浏览器时区**（`Intl.DateTimeFormat().resolvedOptions().timeZone || "Asia/Shanghai"`），支持手动切换任意常用或自定义 IANA 时区。
- **用户筛选**：支持全量用户（`all`）或手动勾选指定用户（`selected`），支持勾选**排除管理员（`exclude_admin`，默认开启）**、**排除禁用用户（`exclude_disabled`，默认开启）**，并在全量模式下支持手动取消勾选排除个别用户（`excluded_user_ids`）。
- **宕机错过策略**：服务重启时若某规则的计划槽位已过期超过 5 分钟宽限期，不自动补跑，写入一条 `skipped_missed` 批次记录与审计日志，并将 `next_run_at` 推进到未来下一次计划时间；管理员可随时点击“立即执行一次”手动补跑。

### 2.4 平台日/周/月限额设置与重置
- **批量/单用户设置（合并模式 A）**：
  - 按所选目标平台对每个用户执行 `GET -> 合并 -> PUT`。
  - 保留用户其他未选中平台的全部现有配置与已用进度。
  - 目标平台的日、周、月三个维度各自支持三态：`unchanged`（不修改/保持原值，默认）、`set`（设为指定正数 USD，`> 0`）、`clear`（显式清空为 `null` 不限制）。
  - **暂不支持显式将限额设为 `0`**（后端与前端均拒绝 `<= 0` 的 `set` 值）。
  - 若某平台合并后日/周/月全为 `null`，按 `sub2api v0.2.5+` 语义从 `PUT` 列表中移除该平台以清理限额行。
- **单独/批量/定时任务顺带重置**：
  - 需选择目标平台（单个/多选，或留空表示“用户已配置的全部平台”）。
  - **重置窗口固定为全部重置**（`daily` + `weekly` + `monthly`）。
  - 仅对用户实际已配置的匹配平台调用重置接口，未配置该平台限额的用户记为 `skipped` 而非报错 404。

### 2.5 外部 OA 集成与 `app_secret` 管理器
- **`app_secret` 管理器**：提供基础增删改查、启用/禁用、永久吊销与调用记录查询；密钥创建时仅展示一次完整明文，服务端仅存 `SHA-256` 哈希与脱敏前缀。
- **接口 1（查询本自然月已成功申请次数）**：
  - 统计口径：**仅统计经由 OA 充值接口成功入账的次数**（跨密钥按用户全系统自然月汇总，默认自然月时区 `Asia/Shanghai`，可选 `timezone` 查询参数）。
  - 同时返回用户是否存在、上游用户 ID、用户名、账号状态、实时余额、本月已成功总金额等字段，辅助 OA 审批展示与判断。
- **接口 2（OA 审批通过后执行充值与限额重置）**：
  - 必传 OA 唯一单号 `order_no`、用户邮箱 `email`、充值金额 `amount`（`> 0`）；可选 `reset_platform_quotas`（布尔）、`reset_platforms`（**默认不传即重置该用户已配置的全部平台的全部窗口**；传入时仅重置指定平台的全部窗口）、`note`。
  - 底层充值复用现有用户直充机制 `POST /api/v1/admin/redeem-codes/create-and-redeem`（`type: "balance"`）。因上游 DB `redeem_codes.code` 最大长度 32 字符，短码使用 `oa-<sha256(order_no)前24位>`（27 字符），`Idempotency-Key` 使用 `giftcode-oa-recharge-<sha256(order_no)>`，原始 `order_no` 完整保存在本系统表与上游 `notes` 中。
  - 强幂等：同单号同参数已成功直接重放结果且不重复计数；同单号不同关键参数返回 `409 Conflict`；若余额已入账但限额重置失败（`partial_success`），重试同单号仅补做未完成的限额重置，绝不重复充值。

### 2.6 全链路重要操作审计
- 所有管理后台写操作、定时调度触发/跳过事件、平台限额变更/重置、`app_secret` 全生命周期操作、外部 OA 充值与调用均落入审计表，可在后台按分类、动作、操作主体、状态、关键字、时间范围检索并查看变更前后快照。

---

## 3. 总体架构与上游 API 映射

```mermaid
flowchart LR
    AdminUI["管理后台 Vue3 + Element Plus"] --> AdminAPI["/api/admin/* (Session + Admin)"]
    OA["外部 OA 系统"] -->|"X-App-Secret / Bearer"| ExtAPI["/api/external/oa/*"]

    AdminAPI --> Svc["app.Service"]
    ExtAPI --> Svc
    Sched["精准定时调度器 (Timer + WakeCh)"] --> Svc

    Svc --> DB[("SQLite WAL")]
    Svc --> Client["sub2api.Client (x-api-key)"]

    Client -->|"POST /api/v1/admin/users/:id/balance"| Sub2API["Wei-Shaw/sub2api v0.2.25+"]
    Client -->|"POST /api/v1/admin/redeem-codes/create-and-redeem"| Sub2API
    Client -->|"GET/PUT /api/v1/admin/users/:id/platform-quotas"| Sub2API
    Client -->|"POST /api/v1/admin/users/:id/platform-quotas/reset"| Sub2API
    Client -->|"GET /api/v1/admin/users & /:id"| Sub2API
```

### 上游 `sub2api.Client` 扩展清单（`backend/internal/sub2api/client.go`）
1. `UpdateUserBalance(ctx, idempotencyKey, userID, operation, amount, notes)` → `POST /api/v1/admin/users/{id}/balance`（`operation`: `"set"` | `"add"` | `"subtract"`）
2. `FindUserByExactEmail(ctx, email)` → 分页遍历 `GET /api/v1/admin/users?search=<email>&include_subscriptions=false`，做忽略大小写的精确 `email` 匹配（未找到返回 `ErrNotFound`，多条异常返回 `ErrConflict`）
3. `GetUserPlatformQuotas(ctx, userID)` → `GET /api/v1/admin/users/{id}/platform-quotas`
4. `UpdateUserPlatformQuotas(ctx, userID, quotas)` → `PUT /api/v1/admin/users/{id}/platform-quotas`
5. `ResetUserPlatformQuotaWindow(ctx, userID, platform, window)` → `POST /api/v1/admin/users/{id}/platform-quotas/reset`
6. 常量 `AllowedQuotaPlatforms`：`openai`, `anthropic`, `gemini`, `antigravity`, `grok`, `kimi`, `zhipu`, `deepseek`, `minimax`, `opencode_go`, `typesafe`, `command_code`, `cline`。

---

## 4. 用户故事

1. 作为管理员，我希望创建多条定期余额任务（支持按月自适应月末、按 x 周、按 x 天、自定义 Cron，并可设置时区且默认浏览器时区），以便为不同用户群自动完成定期余额下发和结余回收。
2. 作为管理员，我希望在配置定时任务时能像 `databackuptool` 的计划生成器一样通过简洁表单选择频率，并实时预览未来 5 次预计运行时间，以便确认触发时间完全符合预期。
3. 作为管理员，我希望在定时或手动执行余额操作时能在“重置覆盖 / 累计下发 / 回收清零”三种模式中自由选择，并可选择顺带重置指定平台或全部已配置平台的日/周/月限额。
4. 作为管理员，我希望按全量、排除管理员、排除禁用用户、手动勾选或排除指定用户来圈选操作对象，以便精准控制影响范围。
5. 作为管理员，我希望查看每次余额执行批次的逐用户明细（含操作前余额、回收金额、下发金额、操作后余额、限额重置结果），并能一键重试失败项而不重复执行已成功用户。
6. 作为管理员，我希望批量或单用户修改某个平台的日/周/月限额时只更新我显式填写的维度，不覆盖该用户其他平台或其他维度原有配置，也能显式清空某项限额为不限制。
7. 作为管理员，我希望一键对单个、批量或全量用户重置指定平台（或全部已配置平台）的全部日/周/月限额窗口。
8. 作为管理员，我希望在后台统一管理外部 OA 的 `app_secret`（创建、复制一次性明文、修改备注、启用/禁用、永久吊销、删除）并查看所有调用与充值记录。
9. 作为外部 OA 系统，我希望通过 `app_secret` 查询某邮箱用户在本自然月内经 OA 成功充值的次数与实时余额，以便 OA 流程判断是否允许继续发起申请。
10. 作为外部 OA 系统，我希望在审批通过后携带 `app_secret`、唯一单号、用户邮箱、金额以及是否重置平台限额调用充值接口，安全幂等地完成充值和限额重置。
11. 作为管理员，我希望在审计日志中集中检索所有重要管理操作与系统执行记录（含操作前后快照），以便事后核查与排障。

---

## 5. 数据模型设计（SQLite WAL）

所有时间字段遵循现有 `RFC3339Nano` UTC 字符串约定，布尔使用 `INTEGER` (`0`/`1`)，复杂结构使用 `*_json TEXT`。

### 5.1 `balance_schedule_rules`（定期余额任务规则）
| 字段 | 类型与约束 | 说明 |
|---|---|---|
| `id` | `INTEGER PRIMARY KEY AUTOINCREMENT` | 规则 ID |
| `name` | `TEXT NOT NULL` | 规则名称 |
| `enabled` | `INTEGER NOT NULL DEFAULT 1` | 是否启用 |
| `mode` | `TEXT NOT NULL` | `reset_set` / `add` / `reclaim_zero` |
| `amount` | `REAL NOT NULL DEFAULT 0` | 目标/下发金额（`reclaim_zero` 为 0） |
| `note` | `TEXT NOT NULL DEFAULT ''` | 附加备注 |
| `schedule_type` | `TEXT NOT NULL` | `monthly` / `weekly` / `daily` / `cron` |
| `timezone` | `TEXT NOT NULL DEFAULT 'Asia/Shanghai'` | IANA 时区名称 |
| `day_of_month` | `INTEGER NOT NULL DEFAULT 1` | `monthly`: 1..31 |
| `weekday` | `INTEGER NOT NULL DEFAULT 1` | `weekly`: 1(周一)..7(周日) |
| `interval_value` | `INTEGER NOT NULL DEFAULT 1` | `weekly`/`daily` 间隔数 `>= 1` |
| `time_of_day` | `TEXT NOT NULL DEFAULT '00:00:00'` | `HH:MM:SS` |
| `anchor_date` | `TEXT NOT NULL DEFAULT ''` | `YYYY-MM-DD`（间隔周期基准日） |
| `cron_expr` | `TEXT NOT NULL DEFAULT ''` | 6 字段秒级或 5 字段标准 Cron |
| `target_scope` | `TEXT NOT NULL DEFAULT 'all'` | `all` / `selected` |
| `exclude_admin` | `INTEGER NOT NULL DEFAULT 1` | 是否排除 admin |
| `exclude_disabled` | `INTEGER NOT NULL DEFAULT 1` | 是否排除 disabled |
| `selected_user_ids_json` | `TEXT NOT NULL DEFAULT '[]'` | `selected` 模式勾选用户 |
| `excluded_user_ids_json` | `TEXT NOT NULL DEFAULT '[]'` | `all` 模式手动排除用户 |
| `reset_platform_quotas` | `INTEGER NOT NULL DEFAULT 0` | 是否顺带重置平台限额 |
| `reset_platforms_json` | `TEXT NOT NULL DEFAULT '[]'` | 空=全部已配置平台，非空=指定平台 |
| `next_run_at` | `TEXT` | 下次计划触发时间（UTC RFC3339Nano） |
| `last_run_at` | `TEXT` | 最近执行时间 |
| `last_run_status` | `TEXT NOT NULL DEFAULT ''` | 最近执行状态 |
| `created_by_upstream_user_id` | `INTEGER NOT NULL` | 创建人上游用户 ID |
| `created_at` / `updated_at` | `TEXT NOT NULL` | 创建/更新时间 |

### 5.2 `balance_operation_runs` & `balance_operation_run_details`
- **`balance_operation_runs`**：`id`, `run_key` (`UNIQUE`), `rule_id` (nullable), `rule_name_snapshot`, `trigger_type` (`scheduled`|`manual_rule`|`manual_adhoc`), `mode`, `amount`, `note`, `reset_platform_quotas`, `reset_platforms_json`, `target_config_json`, `operator_upstream_user_id`, `operator_email`, `status` (`running`|`completed`|`completed_with_failures`|`failed`|`skipped_missed`), `total_users`, `matched_users`, `succeeded_users`, `failed_users`, `skipped_users`, `total_reclaimed_amount`, `total_granted_amount`, `error_message`, `scheduled_at`, `started_at`, `completed_at`, `created_at`。
- **`balance_operation_run_details`**：`id`, `run_id` (FK), `detail_key` (`UNIQUE`), `upstream_user_id`, `email`, `username`, `user_role`, `user_status`, `before_balance`, `after_balance`, `reclaimed_amount`, `granted_amount`, `balance_status` (`success`|`failed`|`skipped`), `balance_error`, `quota_reset_status` (`not_requested`|`success`|`failed`|`skipped`), `quota_reset_detail_json`, `quota_reset_error`, `status` (`success`|`failed`|`skipped`), `upstream_reference_json`, `created_at`, `updated_at`。

### 5.3 `platform_quota_batches` & `platform_quota_batch_details`
- **`platform_quota_batches`**：`id`, `batch_key` (`UNIQUE`), `action_type` (`set_limits`|`reset_windows`), `request_json`, `operator_upstream_user_id`, `operator_email`, `status` (`running`|`completed`|`completed_with_failures`|`failed`), `total_users`, `matched_users`, `succeeded_users`, `failed_users`, `skipped_users`, `error_message`, `created_at`, `completed_at`。
- **`platform_quota_batch_details`**：`id`, `batch_id` (FK), `detail_key` (`UNIQUE`), `upstream_user_id`, `email`, `username`, `status` (`success`|`failed`|`skipped`), `before_quotas_json`, `after_quotas_json`, `result_detail_json`, `error_message`, `created_at`。

### 5.4 `oa_app_secrets`
- `id`, `name`, `description`, `secret_prefix`, `secret_hash` (`UNIQUE`), `status` (`active`|`disabled`|`revoked`), `last_used_at`, `revoked_at`, `created_by_upstream_user_id`, `created_at`, `updated_at`。

### 5.5 `oa_balance_recharges`
- `id`, `order_no` (`UNIQUE`), `app_secret_id`, `app_secret_name_snapshot`, `email`, `upstream_user_id`, `username`, `amount`, `note`, `reset_platform_quotas`, `reset_platforms_json`, `request_digest`, `upstream_code`, `upstream_code_id`, `balance_status` (`pending`|`succeeded`|`failed`), `quota_reset_status` (`not_requested`|`succeeded`|`failed`|`skipped`), `quota_reset_detail_json`, `status` (`pending`|`succeeded`|`partial_success`|`failed`), `error_message`, `month_key_utc8` (如 `"2026-12"`), `created_at`, `updated_at`, `completed_at`。
- 索引：`idx_oa_recharges_user_month_status (upstream_user_id, month_key_utc8, balance_status)` 与 `idx_oa_recharges_created_at (created_at DESC)`。

### 5.6 `oa_api_call_logs`
- `id`, `app_secret_id` (nullable), `app_secret_name`, `endpoint`, `http_method`, `order_no`, `target_email`, `request_summary_json`, `http_status`, `result_status`, `error_message`, `client_ip`, `duration_ms`, `created_at`。

### 5.7 `balance_mgmt_audit_logs`（重要操作统一审计日志）
- `id`, `category` (`balance_schedule`|`balance_run`|`platform_quota`|`oa_secret`|`oa_recharge`), `action`, `actor_type` (`admin`|`scheduler`|`oa_secret`), `actor_id`, `actor_label`, `target_type`, `target_id`, `target_label`, `summary`, `before_json`, `after_json`, `metadata_json`, `status` (`success`|`partial_success`|`failed`), `error_message`, `client_ip`, `created_at`。
- 索引：`idx_bm_audit_category_created (category, created_at DESC)` 与 `idx_bm_audit_created (created_at DESC)`。

---

## 6. 接口契约

### 6.1 管理员接口（`/api/admin/...`，需 `authRequired` + `adminRequired`）

#### 用户与限额实时查询
- `GET /api/admin/balance-mgmt/users`：返回 `sub2api` 用户实时列表（id、email、username、role、status、balance）及系统支持的 `allowed_platforms` 列表。
- `GET /api/admin/balance-mgmt/users/:userId/platform-quotas`：查询单用户当前各平台日/周/月限额与已用进度。

#### 定时余额规则与执行批次
- `POST /api/admin/balance-schedules/preview-next-runs`：传入调度配置（`schedule_type`、`timezone`、频率参数、`cron_expr`），返回最近 5 次预计执行时间（含目标时区格式化字符串与星期几）。
- `GET /api/admin/balance-schedules` / `POST /api/admin/balance-schedules` / `PUT /api/admin/balance-schedules/:id` / `DELETE /api/admin/balance-schedules/:id`
- `POST /api/admin/balance-schedules/:id/toggle`：`{"enabled": true|false}`
- `POST /api/admin/balance-schedules/:id/run-now`：立即手动触发该规则一次
- `POST /api/admin/balance-operations/run`：一次性手动批量执行余额下发/重置/回收（可顺带重置平台限额）
- `GET /api/admin/balance-operations/runs`：查询执行批次列表（支持按 `rule_id`、`trigger_type`、`status` 筛选）
- `GET /api/admin/balance-operations/runs/:id/details`：查看单批次逐用户明细
- `POST /api/admin/balance-operations/runs/:id/retry-failed`：对单批次中失败的用户项补跑未完成步骤

#### 平台限额批量设置与重置
- `POST /api/admin/platform-quotas/batch-set`：批量/单用户合并设置平台限额（每个目标平台包含 `daily`/`weekly`/`monthly` 的 `{op: "unchanged"|"set"|"clear", value?: number}`）
- `POST /api/admin/platform-quotas/batch-reset`：批量/单用户重置指定平台（空=全部已配置平台）的全部日/周/月窗口
- `GET /api/admin/platform-quotas/batches` / `GET /api/admin/platform-quotas/batches/:id/details`

#### OA `app_secret` 与审计查询
- `GET /api/admin/oa-secrets` / `POST /api/admin/oa-secrets` / `PUT /api/admin/oa-secrets/:id` / `DELETE /api/admin/oa-secrets/:id`
- `POST /api/admin/oa-secrets/:id/status`：`{"status": "active"|"disabled"}`
- `POST /api/admin/oa-secrets/:id/revoke`：永久吊销
- `GET /api/admin/oa-recharges`：查询 OA 充值流水（支持按 `order_no`、`email`、`month`、`status`、`app_secret_id` 筛选）
- `GET /api/admin/oa-call-logs`：查询 OA 接口调用明细日志
- `GET /api/admin/balance-mgmt/audit-logs`：查询本功能模块统一重要操作审计日志（支持 `category`、`action`、`actor`、`status`、`search`、`start_at`、`end_at`、分页）

### 6.2 外部 OA 接口（`/api/external/oa/...`，需 `oaSecretAuthRequired`）

- 鉴权方式：优先读取 `X-App-Secret` 请求头，其次兼容 `Authorization: Bearer <secret>`；`POST` 请求体亦兼容 `app_secret` 字段。鉴权失败返回 `401`，禁用或已吊销返回 `403`，所有调用（含失败）均记录 `oa_api_call_logs`。
- **`GET /api/external/oa/balance/monthly-stats?email=<email>&timezone=<optional>`**（并支持 `POST` JSON `{"email": "...", "timezone": "..."}`）：
  - 返回 `email`, `user_exists`, `upstream_user_id`, `username`, `user_status`, `current_balance`, `month`, `timezone`, `monthly_success_count`, `monthly_success_amount`。
- **`POST /api/external/oa/balance/recharge`**：
  - 请求体：`order_no`（必填）、`email`（必填）、`amount`（必填 `>0`）、`reset_platform_quotas`（可选默认 `false`）、`reset_platforms`（可选，默认不传即重置全部已配置平台的全窗口）、`note`（可选）。
  - 响应：`order_no`, `idempotent_replay`, `status`, `email`, `upstream_user_id`, `amount`, `upstream_code`, `balance_status`, `quota_reset_status`, `quota_reset_results`, `monthly_success_count`, `monthly_success_amount`。

---

## 7. 前端界面与交互设计

在 [AppLayout.vue](file:///home/raolejia/data/myprojects/sub2api_giftcode/frontend/src/components/AppLayout.vue) 管理员侧边栏新增两个菜单入口，遵循现有 Element Plus + `.surface.section` + `.toolbar` 视觉规范：

### 7.1 余额与限额管理（`/admin/balance-management`）
- **Tab 1：定时余额任务与手动下发**
  - 规则卡片列表：展示模式标签（重置覆盖/累计下发/回收清零）、金额、调度摘要与时区、下次预计执行时间、顺带重置平台标签、启停开关、立即执行/编辑/删除按钮。
  - **定时任务设置器组件（`ScheduleConfigPicker.vue`）**：参考 `pcmspf1a-web-databackuptool` 的 `Cron.vue` 简洁自然语言交互风格，升级支持：
    - 调度类型单选：`按月运行` / `按周运行` / `按天运行` / `自定义 Cron`；
    - 句式化行内控件（如：`每月第 [1] 日（小月自动取月末），在 [00:00:00] 执行`、`每 [1] 周的 [周一]，在 [00:00:00] 执行`、`每 [1] 天，在 [00:00:00] 执行`）；
    - **时区选择器**：默认自动填充浏览器时区（`Intl.DateTimeFormat().resolvedOptions().timeZone`），支持下拉切换常用时区或手动输入有效 IANA 时区；
    - **最近 5 次预计运行时间预览区**：变更参数时防抖请求后端 `/preview-next-runs` 接口实时展示 5 条带星期几的本地化时间，无效配置展示错误提示。
  - **目标人群选择器组件（`TargetUserPicker.vue`）**：全量/手动指定切换 + 排除管理员勾选 + 排除禁用用户勾选 + 全量模式下的“排除特定用户”多选框 / 指定模式下的“选择用户”多选框（带邮箱搜索）。
  - 顶部提供“一次性手动执行”弹窗入口；下方为执行批次列表与逐用户明细（带“重试失败项”按钮）。
- **Tab 2：平台限额管理**
  - 左侧/上方为“批量设置平台限额”与“批量重置平台限额”表单卡片：
    - 批量设置：多选平台，针对每个平台分别设置日/周/月三态（不修改 / 设为金额 / 清空不限制），搭配 `TargetUserPicker`。
    - 批量重置：选择目标平台（可勾选“全部已配置平台”）+ `TargetUserPicker`，一键重置全部窗口。
  - 用户实时限额查看表格：点击“查看/操作限额”展开抽屉或弹窗，实时展示该用户各平台日/周/月已用额度、上限与重置时间，支持单用户快捷修改与一键重置。
  - 下方展示平台限额操作批次与逐用户变更前后明细。
- **Tab 3：操作审计日志**
  - 展示本模块所有重要操作审计日志（筛选条件：分类、动作、状态、关键字、时间范围），点击可展开查看操作前/后 JSON 快照。

### 7.2 OA 外部接入（`/admin/oa-integration`）
- **Tab 1：`app_secret` 管理**：密钥列表（名称、备注、脱敏前缀、状态标签、最近使用时间、创建时间）、创建弹窗（生成后一次性明文展示 + 一键复制提示）、编辑、启用/禁用、吊销确认、删除，以及可折叠的“OA 接口接入说明与 `curl` 示例”面板。
- **Tab 2：OA 充值流水**：按单号、邮箱、月份、状态筛选，展示充值金额、上游码、余额状态、限额重置详情。
- **Tab 3：接口调用日志**：展示全部外部 API 请求日志（含鉴权失败、参数错误、耗时与客户端 IP）。

---

## 8. 调度器与并发可靠性设计

- **精准触发循环**：`RunBalanceScheduleLoop(ctx)` 计算全部启用规则中最早的 `next_run_at`，使用 `time.NewTimer` 休眠等待，同时监听 `ctx.Done()` 与 `balanceScheduleWake`（规则变更/启停时唤醒重算）。
- **进程内锁与幂等**：`balanceScheduleMu` 保护调度推进；每条触发槽位以唯一 `run_key = "rule-<id>-slot-<unix>"` 抢占落库，确保不会重复执行。
- **优雅退出**：接入 [backend/cmd/server/main.go](file:///home/raolejia/data/myprojects/sub2api_giftcode/backend/cmd/server/main.go) 现有 goroutine 生命周期与 `SIGTERM`/`SIGINT` 优雅等待机制。

---

## 9. 测试决策

- **纯逻辑单元测试**：调度器时间计算（月末 28/29/30/31 自适应、闰年、跨年、x 周/x 天锚点、6/5 字段 Cron、多时区与 DST 边界）。
- **应用层 + 真实 SQLite + Fake Sub2API 集成测试**：
  - `reset_set` 遇正余额、0 余额、负余额（验证 `-0.45` 直接覆写为 `200.00`）；
  - `add` 遇正常余额、负余额（`-0.45 -> 199.55`）及大额负余额降级 `create-and-redeem`；
  - `reclaim_zero` 遇正余额、`<= 0` 跳过、并发扣费触发负余额错误后的自动刷新重试；
  - 顺带重置平台限额（仅重置已配置平台、未配置跳过、失败项可独立重试且不重复扣/充余额）；
  - 平台限额合并模式（保留其他平台及其他维度、显式清空全为 `null` 时移除平台行、拒绝 `<= 0`）；
  - 定时任务宕机跳过过期槽位 (`skipped_missed`) 与准时触发唯一 `run_key` 防重；
  - `app_secret` 启用/禁用/吊销/删除、OA 月度仅统计成功 OA 次数、OA 同单号幂等重放/参数冲突 `409`/部分失败补跑；
  - 所有重要操作均生成对应的 `balance_mgmt_audit_logs` 记录。
- **HTTP 路由与鉴权测试**：覆盖管理员 401/403、OA 401/403/400/404/409、完整 JSON envelope 校验。
- **前端构建与类型检查**：`npm run build`（含 `vue-tsc`）通过，核心表单和接口类型严格对齐。

---

## 10. 范围之外与后续演进（本期不实施）

1. **按部门/用户自定义属性筛选下发**：后续可读取 `sub2api` 管理员配置的用户自定义属性（`user_attribute_values` / `GET /api/v1/admin/users?attr[id]=...`）并回填本系统，实现按部门/组织自动分组定时下发余额与限额。
2. **平台限额显式设为 `0`（禁用特定平台）**：本期不支持将平台限额设为 `0`，后续有封禁单平台需求时可在三态模型中扩展 `disable` 状态。
3. **OA 高级风控**：单次充值上限、按 `app_secret` 独立限流/IP 白名单、本系统侧月度限次硬拦截等暂不纳入本期。
