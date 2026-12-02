# 用户余额管理、平台限额与外部 OA 充值接入实施计划

规格来源：`docs/superpowers/specs/2026-12-01-balance-management-and-oa-integration-design.md`

本文档将完整需求拆分为 9 个低耦合、可独立测试验证的实施任务，按依赖顺序推进，每个任务均要求先补齐测试再实现并运行目标测试与构建验证。

---

## Task TASK-BAL-001: 扩展上游 `sub2api.Client` 与依赖准备

### Goal
在 `backend/go.mod` 引入 `github.com/robfig/cron/v3`，并在 `backend/internal/sub2api/client.go` 中补全余额多操作（`set`/`add`/`subtract`）、按精确邮箱查询用户、平台限额查询/更新/窗口重置等上游客户端方法与常量定义。

### Acceptance
- `backend/go.mod` 引入 `github.com/robfig/cron/v3`，`go mod tidy` 干净无多余改动。
- `sub2api.Client` 新增并导出：
  - `AllowedQuotaPlatforms`（13 个具体平台）与 `IsAllowedQuotaPlatform(platform string) bool`；
  - `UpdateUserBalance(ctx, idempotencyKey, userID, operation, amount, notes)`（校验 `operation` 为 `set`/`add`/`subtract` 且 `amount > 0`）；
  - `FindUserByExactEmail(ctx, email)`（分页调用 `GET /api/v1/admin/users?search=<email>&include_subscriptions=false`，忽略大小写精确匹配邮箱；0 命中返回 `ErrNotFound`，多条命中返回 `ErrConflict`）；
  - `GetUserPlatformQuotas(ctx, userID)`（`GET /api/v1/admin/users/{id}/platform-quotas`）；
  - `UpdateUserPlatformQuotas(ctx, userID, quotas)`（`PUT /api/v1/admin/users/{id}/platform-quotas`）；
  - `ResetUserPlatformQuotaWindow(ctx, userID, platform, window)`（`POST /api/v1/admin/users/{id}/platform-quotas/reset`）。
- 原有 `AddUserBalance` 行为与测试保持完全兼容。

### Dependencies
- None

### Test seam
- `backend/internal/sub2api/client_test.go`：基于 `httptest.NewServer` 覆盖所有新方法的请求路径、Header（`x-api-key`、`Idempotency-Key`）、JSON 序列化、分页精确邮箱匹配、404/409/500 错误映射。

### Checklist
- [ ] 为新客户端方法编写单元测试（TDD）
- [ ] 引入 `github.com/robfig/cron/v3` 并实现 `client.go` 扩展
- [ ] 运行 `go test ./internal/sub2api/...` 全部通过

---

## Task TASK-BAL-002: 数据库模型与 SQLite 迁移 + 统一审计日志底层

### Goal
在 `backend/internal/models/` 和 `backend/internal/db/migrate.go` 中定义并迁移本次大功能所需的全部 9 张数据表及索引，并在 `backend/internal/app/` 中实现统一重要操作审计日志的写入与分页筛选查询服务。

### Acceptance
- `backend/internal/db/migrate.go` 幂等创建以下表及索引：
  - `balance_schedule_rules`
  - `balance_operation_runs`
  - `balance_operation_run_details`
  - `platform_quota_batches`
  - `platform_quota_batch_details`
  - `oa_app_secrets`
  - `oa_balance_recharges`（含 `(upstream_user_id, month_key_utc8, balance_status)` 索引）
  - `oa_api_call_logs`
  - `balance_mgmt_audit_logs`（含 `(category, created_at DESC)` 与 `(created_at DESC)` 索引）
- `backend/internal/models/balance_mgmt.go` 定义清晰结构体与枚举常量。
- `app.Service` 提供 `RecordBalanceMgmtAuditLog(...)`（内部辅助）与 `ListBalanceMgmtAuditLogs(ctx, filter)`（支持 `category`、`action`、`actor`、`status`、`search`、`start_at`、`end_at`、分页）。

### Dependencies
- TASK-BAL-001

### Test seam
- 真实内存 SQLite（`db.Open("sqlite", ":memory:")` + 连续两次 `store.Migrate` 验证幂等性）。
- 审计日志写入与多维度筛选查询测试。

### Checklist
- [ ] 编写迁移幂等与审计日志查询测试
- [ ] 新增模型定义、SQLite 迁移 SQL 与审计日志读写方法
- [ ] 运行 `go test ./internal/db/... ./internal/app/...` 通过

---

## Task TASK-BAL-003: 调度计算器（多时区 + 月末自适应 + 间隔 + Cron）与精准调度引擎

### Goal
实现支持任意 IANA 时区（内嵌 `time/tzdata`）、月末自适应、`x` 周/`x` 天间隔锚点、6/5 字段自定义 Cron 的调度时间计算器与 `PreviewNextRuns(5)` 能力，并实现基于 `Timer + wakeCh` 的精准后台调度循环与宕机过期槽位处理。

### Acceptance
- `backend/cmd/server/main.go` 与调度包引入 `_ "time/tzdata"`，任意有效 IANA 时区（如 `Asia/Shanghai`、`UTC`、`America/New_York`）在无系统 tzdata 容器中均可正常解析；非法时区返回 `ErrBadRequest`。
- 调度计算器准确支持：
  - `monthly`：`day_of_month` 1..31 + `HH:MM:SS`，2 月 28/29 日及 30 天小月自适应取月末最后一天；
  - `weekly`：`interval_value >= 1` 周 + `weekday` 1..7 + `anchor_date` + `HH:MM:SS`；
  - `daily`：`interval_value >= 1` 天 + `anchor_date` + `HH:MM:SS`；
  - `cron`：同时支持 6 字段秒级和 5 字段标准 Cron 表达式。
- 提供 `PreviewBalanceScheduleNextRuns(input, count=5)` 返回未来 5 次执行时间（含目标时区格式化时间、UTC 时间、星期几）。
- 后台 `RunBalanceScheduleLoop(ctx)` 在规则变更时即时唤醒重算，触发时以唯一 `run_key` 事务抢占防重；错过超过 5 分钟的陈旧槽位记录 `skipped_missed` 批次与审计日志并推进 `next_run_at`。
- 规则 CRUD / 启停 / 删除全部写入 `balance_mgmt_audit_logs`。

### Dependencies
- TASK-BAL-002

### Test seam
- 纯单元测试（注入可控时钟 `nowFunc`）：覆盖平年/闰年 2 月、小月 31 号自适应、跨年、每 2 周/每 3 天锚点、6/5 字段 Cron、不同时区转换、宕机跳过 5 分钟宽限期、唯一 `run_key` 幂等防重。

### Checklist
- [ ] 编写调度计算器与调度循环单元测试（TDD）
- [ ] 实现调度计算器、规则 CRUD 与 `RunBalanceScheduleLoop`
- [ ] 在 `backend/cmd/server/main.go` 注册并优雅启停调度循环
- [ ] 运行 `go test ./internal/app/...` 通过

---

## Task TASK-BAL-004: 余额执行引擎（三种模式 + 负余额策略 + 顺带重置限额 + 失败重试）

### Goal
实现统一的用户筛选器与余额操作执行引擎，支持定时触发、手动触发指定规则、一次性手动批量执行以及对历史批次失败项的幂等重试。

### Acceptance
- 用户筛选支持 `target_scope`（`all` / `selected`）、`exclude_admin`、`exclude_disabled`、`selected_user_ids`、`excluded_user_ids`。
- 三种余额模式严格符合规格：
  - `reset_set`：遇正余额/0/负余额（如 `-0.45`）均直接 `operation: "set", balance: X`，用户余额直接归整为 `X`（选 A），`notes` 明确记录回收结余与下发目标余额；
  - `add`：默认 `operation: "add", balance: X`；若因大额负余额导致 `before + X < 0` 触发上游拒绝，自动降级调用 `CreateAndRedeemCode`（`type: "balance"`）完成入账；
  - `reclaim_zero`：`before <= 0`（含负余额）记 `skipped`；`before > 0` 调用 `subtract`，遇并发扣费负余额错误时 `GetUser` 刷新余额最多重试 2 次（若变为 `<= 0` 则视为成功）。
- 可选顺带重置平台限额：对每个成功/符合条件的用户，读取其已配置平台与目标平台取交集（留空=全部已配置平台），依次重置 `daily`/`weekly`/`monthly` 三个窗口；未配置平台记 `skipped`。
- `RetryFailedBalanceOperationRun(ctx, operator, runID)` 仅对 `balance_status == "failed"` 或 `quota_reset_status == "failed"` 的明细行补跑未完成部分，绝不重复执行已成功的余额变动。
- 手动执行、定时执行、失败重试均写入 `balance_operation_runs`、`balance_operation_run_details` 与 `balance_mgmt_audit_logs`。

### Dependencies
- TASK-BAL-002
- TASK-BAL-003

### Test seam
- `app` 层集成测试（内存 SQLite + Fake Sub2API HTTP）：完整覆盖三种模式、负余额 `-0.45 -> 200.00`、大额负余额 `add` 降级、`reclaim_zero` 并发重试、顺带重置限额、部分失败重试幂等性及审计日志断言。

### Checklist
- [ ] 编写余额执行引擎与失败重试集成测试（TDD）
- [ ] 实现用户筛选、三种余额模式、顺带重置限额与失败重试服务
- [ ] 运行 `go test ./internal/app/...` 通过

---

## Task TASK-BAL-005: 平台日/周/月限额合并设置与全窗口重置服务

### Goal
实现单用户实时平台限额查询、批量/单用户合并模式设置平台限额（方案 A，不支持设为 0）以及单独/批量重置指定平台全部窗口的服务与审计落库。

### Acceptance
- `GetUpstreamUserPlatformQuotas(ctx, operator, userID)` 返回指定用户的实时平台限额与使用进度。
- `RunBatchSetPlatformQuotas(ctx, operator, input)`：
  - 校验目标平台在 `AllowedQuotaPlatforms` 内；
  - 校验每个维度的操作为 `unchanged` / `set` / `clear`，`set` 时金额必须 `> 0`（拒绝 `0` 或负数）；至少有一个平台存在非 `unchanged` 操作；
  - 对每个匹配用户执行 `GET -> 合并 -> PUT`，保留非目标平台及其他 `unchanged` 维度原值；若某平台合并后三项全为 `null` 则从列表中移除以清理限额；
  - 记录 `platform_quota_batches`、`platform_quota_batch_details`（含前后快照）及 `balance_mgmt_audit_logs`。
- `RunBatchResetPlatformQuotas(ctx, operator, input)`：
  - 支持指定平台列表或留空（重置该用户已配置的全部平台），固定重置 `daily` + `weekly` + `monthly` 三个窗口；
  - 未配置匹配平台的用户标记 `skipped`；记录批次明细与审计日志。

### Dependencies
- TASK-BAL-001
- TASK-BAL-002
- TASK-BAL-004（复用用户筛选逻辑与全窗口重置辅助方法）

### Test seam
- `app` 层集成测试（内存 SQLite + Fake Sub2API HTTP）：验证多平台合并保留、单维度清空、三维度全清空删除平台行、拒绝 `0` 限额、批量/单用户全窗口重置与跳过未配置用户、审计日志完整记录。

### Checklist
- [ ] 编写平台限额合并设置与重置集成测试（TDD）
- [ ] 实现平台限额查询、批量合并设置、批量重置与审计记录
- [ ] 运行 `go test ./internal/app/...` 通过

---

## Task TASK-BAL-006: `app_secret` 管理器与外部 OA 业务服务

### Goal
实现 `app_secret` 生命周期管理、密钥鉴权校验、OA 本自然月成功申请次数查询、以及基于 `CreateAndRedeemCode` 的 OA 强幂等余额充值与平台限额重置服务。

### Acceptance
- `app_secret` 管理：
  - 创建生成高熵密钥 `sk_oa_<64hex>`，仅创建响应返回一次明文，数据库存 `SHA-256` 哈希与脱敏前缀；
  - 支持列表、修改名称/备注、启用/禁用、永久吊销（不可逆）、删除；
  - 全部生命周期操作写入 `balance_mgmt_audit_logs`。
- `AuthenticateOASecret(ctx, rawSecret)`：常量时间/哈希查库，仅 `active` 状态通过并更新 `last_used_at`；`disabled`/`revoked` 返回明确错误供 HTTP 层返回 403，未知密钥返回 401。
- `QueryOAMonthlyBalanceStats(ctx, secret, email, tz)`：
  - 仅统计本自然月（默认 `Asia/Shanghai`，可选有效 IANA `timezone`）内 `oa_balance_recharges` 中 `balance_status == "succeeded"` 的次数与总金额；
  - 实时调用 `FindUserByExactEmail` 返回 `user_exists`、`upstream_user_id`、`username`、`user_status`、`current_balance`（用户不存在返回 `user_exists: false` 而非报错）。
- `ExecuteOABalanceRecharge(ctx, secret, input)`：
  - 校验 `order_no`、`email`、`amount > 0`；
  - 复用 `CreateAndRedeemCode`（`type: "balance"`，短码 `oa-<sha256(order_no)[:24]>`，`Idempotency-Key: giftcode-oa-recharge-<sha256(order_no)>`，`notes` 含原始 `order_no`）；
  - 当 `reset_platform_quotas: true` 且 `reset_platforms` 未传/为空时，重置该用户已配置的全部平台全部窗口；传了则重置指定平台全部窗口；
  - 强幂等：同单号同参数已成功直接重放不重复计数；同单号不同邮箱/金额返回 `ErrConflict`；余额已入账但限额重置失败（`partial_success`）时，重试同单号跳过充值仅补做限额重置；
  - 写入 `oa_balance_recharges` 与 `balance_mgmt_audit_logs`。
- `RecordOAAPICallLog` 与 `ListOAAPICallLogs`、`ListOABalanceRecharges` 完整记录并支持管理端查询。

### Dependencies
- TASK-BAL-001
- TASK-BAL-002
- TASK-BAL-004（复用全窗口重置辅助方法）

### Test seam
- `app` 层集成测试（内存 SQLite + Fake Sub2API HTTP）：验证密钥创建/禁用/吊销拦截、自然月跨月边界与仅计 OA 成功次数、用户不存在返回结构、同单号幂等重放、参数冲突 409、部分失败补跑不重复充值、短码长度 `<= 32`、审计与调用日志落库。

### Checklist
- [ ] 编写 `app_secret` 与 OA 业务服务集成测试（TDD）
- [ ] 实现密钥管理、月度统计、幂等充值与审计日志
- [ ] 运行 `go test ./internal/app/...` 通过

---

## Task TASK-BAL-007: HTTP API 路由、OA 鉴权中间件与全链路集成测试

### Goal
在 `backend/internal/httpapi/` 中注册所有管理员路由与外部 OA 路由，实现 `oaSecretAuthRequired` 中间件与 OA 接口全量调用日志记录，并完成端到端 HTTP 集成测试。

### Acceptance
- 在 `backend/internal/httpapi/router.go` 注册：
  - Admin 路由：`/api/admin/balance-mgmt/*`、`/api/admin/balance-schedules/*`、`/api/admin/balance-operations/*`、`/api/admin/platform-quotas/*`、`/api/admin/oa-secrets/*`、`/api/admin/oa-recharges`、`/api/admin/oa-call-logs`（均受 `authRequired` + `adminRequired` 保护）。
  - External OA 路由：`/api/external/oa/balance/monthly-stats`（GET & POST）、`/api/external/oa/balance/recharge`（POST），均受 `oaSecretAuthRequired` 保护（支持 `X-App-Secret`、`Authorization: Bearer` 及 POST Body `app_secret` 兼容，优先 Header）。
- 每次外部 OA 调用（含 401 鉴权失败、403 禁用/吊销、400 参数错误、404 用户不存在、409 冲突、200 成功）均写入 `oa_api_call_logs`（含脱敏请求摘要、耗时、IP）。
- 所有响应严格遵守现有 `{code, message, reason, data}` 信封约定。

### Dependencies
- TASK-BAL-003
- TASK-BAL-004
- TASK-BAL-005
- TASK-BAL-006

### Test seam
- `backend/internal/httpapi/balance_mgmt_handlers_test.go` & `oa_handlers_test.go`：通过 `NewRouter(cfg, svc)` 走完整 HTTP 链路测试管理员权限拦截、定时规则 CRUD + 预览接口、平台限额批量操作、OA 鉴权与接口完整闭环。

### Checklist
- [ ] 编写 HTTP 路由与中间件集成测试（TDD）
- [ ] 实现 Admin handlers、OA middleware 与 External OA handlers
- [ ] 运行 `go test ./...` 后端全量测试通过

---

## Task TASK-BAL-008: 前端余额与限额管理页面（含定时设置器与审计视图）

### Goal
在 `frontend/src/` 实现 API 封装、类型定义、参考 `pcmspf1a-web-databackuptool` 简洁风格的定时任务设置器组件（支持默认浏览器时区与手动切换时区及最近 5 次运行时间预览）、用户范围选择器组件，以及 `/admin/balance-management` 管理页面。

### Acceptance
- 新增 `frontend/src/api/balanceMgmt.ts` 与相应类型定义，完整对接后端管理接口。
- 新增 `frontend/src/components/ScheduleConfigPicker.vue`：
  - 支持按月（自适应月末说明）、按周（含 x 周间隔）、按天（含 x 天间隔）、自定义 Cron 四种模式；
  - 句式化简洁配置交互 + 时区选择（默认浏览器时区 `Intl.DateTimeFormat().resolvedOptions().timeZone`）；
  - 实时调用 `/api/admin/balance-schedules/preview-next-runs` 展示最近 5 次预计运行时间及星期几。
- 新增 `frontend/src/components/TargetUserPicker.vue`：支持全量/手动指定、排除管理员、排除禁用、全量模式下手动排除指定用户。
- 新增 `frontend/src/views/AdminBalanceManagementView.vue`，包含“定时余额任务”、“平台限额管理”、“操作审计日志”三个 Tab，覆盖规则增删改查/启停/立即执行、一次性手动下发/回收、批次明细与失败重试、平台限额批量合并设置/批量重置/单用户实时查看与操作、审计日志检索与快照展开。
- 在 `frontend/src/router/index.ts` 与 `frontend/src/components/AppLayout.vue` 注册路由和侧边栏入口。

### Dependencies
- TASK-BAL-007

### Test seam
- `npm run build`（`vue-tsc` + Vite 生产构建）零错误通过；验证无未定义类型与缺失导入。

### Checklist
- [ ] 新增 `balanceMgmt.ts` API 与类型定义
- [ ] 实现 `ScheduleConfigPicker.vue` 与 `TargetUserPicker.vue`
- [ ] 实现 `AdminBalanceManagementView.vue` 并接入路由与侧边栏
- [ ] 运行前端类型检查与构建通过

---

## Task TASK-BAL-009: 前端 OA 外部接入管理页面与全量回归验证

### Goal
实现 `/admin/oa-integration` 管理页面（`app_secret` 管理 + OA 充值流水 + 接口调用日志 + 接入示例文档），并执行前后端全量测试、构建与端到端冒烟验证。

### Acceptance
- 新增 `frontend/src/views/AdminOAIntegrationView.vue`，包含：
  - `app_secret` 管理 Tab：创建（一次性明文弹窗 + 一键复制）、编辑名称/备注、启用/禁用开关、永久吊销二次确认、删除、内置可折叠 OA 接入接口文档与 `curl` 示例；
  - OA 充值流水 Tab：支持按单号、邮箱、月份、状态、密钥筛选；
  - 接口调用日志 Tab：展示全部外部调用与错误详情。
- 在 `frontend/src/router/index.ts` 与 `frontend/src/components/AppLayout.vue` 注册 `/admin/oa-integration` 入口。
- 后端全量 `go test ./...`（含 `-race` 检测）与前端 `npm run build` 全部通过。

### Dependencies
- TASK-BAL-007
- TASK-BAL-008

### Test seam
- `go test -race ./...`、`npm run build`，以及核对所有设计规格验收项与审计覆盖点。

### Checklist
- [ ] 实现 `AdminOAIntegrationView.vue` 并接入路由与侧边栏
- [ ] 运行 `go test -race ./...` 全部通过
- [ ] 运行前端 `npm run build` 全部通过
- [ ] 对照设计规格完成最终验收核对

---

## 执行顺序与依赖关系

```text
TASK-BAL-001 (sub2api Client + cron 依赖)
  └── TASK-BAL-002 (DB 迁移 + 模型 + 审计日志)
        └── TASK-BAL-003 (调度计算器 + 精准调度引擎)
              └── TASK-BAL-004 (余额执行引擎 + 顺带重置限额 + 失败重试)
                    ├── TASK-BAL-005 (平台限额合并设置与重置)
                    └── TASK-BAL-006 (app_secret 管理 + OA 月度统计与幂等充值)
                          └── TASK-BAL-007 (HTTP 路由 + OA 中间件 + 集成测试)
                                └── TASK-BAL-008 (前端余额与限额管理 + 定时设置器)
                                      └── TASK-BAL-009 (前端 OA 接入管理 + 全量回归验证)
```
