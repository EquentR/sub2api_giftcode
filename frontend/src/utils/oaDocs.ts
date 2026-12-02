export interface OADocParamRow {
  name: string
  location: 'Header' | 'Query' | 'Body' | 'Query / Body'
  type: string
  required: boolean
  defaultOrConstraint: string
  description: string
}

export interface OADocResponseFieldRow {
  field: string
  type: string
  presence: string
  description: string
}

export interface OADocStatusRow {
  httpStatus: number
  code: number
  reason: string
  scenario: string
  oaAction: string
}

export const OA_ALLOWED_PLATFORMS = [
  'openai',
  'anthropic',
  'gemini',
  'antigravity',
  'grok',
  'kimi',
  'zhipu',
  'deepseek',
  'minimax',
  'opencode_go',
  'typesafe',
  'command_code',
  'cline',
] as const

export const OA_ENVELOPE_FIELDS: OADocResponseFieldRow[] = [
  {
    field: 'code',
    type: 'number',
    presence: '必返回',
    description: '业务状态码。成功固定为 0；失败时通常与 HTTP 状态码一致（如 400、401、403、404、409、413、502）。',
  },
  {
    field: 'message',
    type: 'string',
    presence: '必返回',
    description: '人类可读状态提示。成功固定为 "success"；失败时返回简要原因描述（如 "unauthorized"、"conflict" 等）。',
  },
  {
    field: 'reason',
    type: 'string',
    presence: '按需返回',
    description: '稳定机器可读错误原因码，建议 OA 系统优先根据此字段做分支处理（如 "app_secret_disabled"、"order_no_parameter_mismatch"、"partial_success_quota_reset_failed"）。',
  },
  {
    field: 'data',
    type: 'object',
    presence: '成功时返回；502 部分成功时亦返回',
    description: '业务负载对象。注意：当充值接口返回 HTTP 502 且 reason 为 "partial_success_quota_reset_failed" 时，data 依然存在，表明余额已入账、仅限额重置失败。',
  },
]

export const OA_MONTHLY_STATS_PARAMS: OADocParamRow[] = [
  {
    name: 'X-App-Secret / Authorization',
    location: 'Header',
    type: 'string',
    required: true,
    defaultOrConstraint: '格式 sk_oa_<64hex>',
    description: '推荐使用请求头 X-App-Secret: sk_oa_xxx 或 Authorization: Bearer sk_oa_xxx（Bearer 后须带空格）。POST 时也可放 Body app_secret。',
  },
  {
    name: 'email',
    location: 'Query / Body',
    type: 'string',
    required: true,
    defaultOrConstraint: '非空，自动 trim',
    description: '待查询用户邮箱。服务端按精确邮箱（忽略大小写，自动跳过已软删除账号）匹配上游 Sub2API 用户；POST 时 Body 非空值覆盖 Query。',
  },
  {
    name: 'timezone',
    location: 'Query / Body',
    type: 'string',
    required: false,
    defaultOrConstraint: '默认 "Asia/Shanghai"',
    description: '标准 IANA 时区名称（如 "Asia/Shanghai"、"UTC"、"America/New_York"）。用于决定“本自然月”边界；禁止传 "Local"。',
  },
]

export const OA_MONTHLY_STATS_RESPONSE_FIELDS: OADocResponseFieldRow[] = [
  {
    field: 'data.email',
    type: 'string',
    presence: '必返回',
    description: '用户邮箱。若用户存在，返回上游记录中的规范邮箱；若不存在，回显清洗后的请求入参邮箱。',
  },
  {
    field: 'data.user_exists',
    type: 'boolean',
    presence: '必返回',
    description: '目标邮箱在上游 Sub2API 中是否存在未删除账号。即使用户不存在，本接口仍返回 HTTP 200，由该字段显式告知 OA。',
  },
  {
    field: 'data.upstream_user_id',
    type: 'number',
    presence: '仅 user_exists = true 时返回',
    description: '上游 Sub2API 系统中的用户数字 ID（user_exists 为 false 时省略该字段）。',
  },
  {
    field: 'data.username',
    type: 'string',
    presence: '仅 user_exists = true 时返回',
    description: '上游用户的用户名快照（user_exists 为 false 时省略该字段）。',
  },
  {
    field: 'data.user_status',
    type: 'string',
    presence: '仅 user_exists = true 时返回',
    description: '上游用户当前状态（如 "active" 表示正常启用，"disabled" 表示已停用）。OA 可据此拦截停用账号的申请。',
  },
  {
    field: 'data.current_balance',
    type: 'number',
    presence: '必返回',
    description: '上游用户当前实时账户余额（单位 USD）。由于上游允许超额扣费，该值可能为负数；用户不存在时固定为 0。',
  },
  {
    field: 'data.month',
    type: 'string',
    presence: '必返回',
    description: '本次统计所归属的自然月（格式 "YYYY-MM"，基于传入 timezone 下的当前系统时间）。',
  },
  {
    field: 'data.timezone',
    type: 'string',
    presence: '必返回',
    description: '本次统计实际使用的 IANA 时区名称（未传时为 "Asia/Shanghai"）。',
  },
  {
    field: 'data.monthly_success_count',
    type: 'number',
    presence: '必返回',
    description: '本自然月内通过 OA 接口成功完成余额入账的总笔数（仅统计 balance_status = "succeeded" 的 OA 记录，不含自助充值/定时下发/人工调账）。',
  },
  {
    field: 'data.monthly_success_amount',
    type: 'number',
    presence: '必返回',
    description: '本自然月内通过 OA 接口成功完成余额入账的累计金额（USD，统计口径与 monthly_success_count 完全一致，含余额已入账但限额重置失败的订单）。',
  },
]

export const OA_RECHARGE_PARAMS: OADocParamRow[] = [
  {
    name: 'X-App-Secret / Authorization',
    location: 'Header',
    type: 'string',
    required: true,
    defaultOrConstraint: '格式 sk_oa_<64hex>',
    description: '推荐使用请求头 X-App-Secret 或 Authorization: Bearer <secret>；也支持 Body 中传 app_secret（日志中自动脱敏）。',
  },
  {
    name: 'order_no',
    location: 'Body',
    type: 'string',
    required: true,
    defaultOrConstraint: '1 ~ 128 字符，强幂等键',
    description: 'OA 审批流程唯一单号。相同 order_no 重复调用时，参数一致则触发幂等重放或续做限额重置；参数不一致返回 409。',
  },
  {
    name: 'email',
    location: 'Body',
    type: 'string',
    required: true,
    defaultOrConstraint: '1 ~ 255 字符',
    description: '目标用户邮箱（精确大小写不敏感匹配上游未删除用户；找不到用户返回 404 upstream_user_not_found）。',
  },
  {
    name: 'amount',
    location: 'Body',
    type: 'number',
    required: true,
    defaultOrConstraint: '0 < amount <= 10000000',
    description: '本次充值的美元金额（USD，有限正数）。通过上游 create-and-redeem（balance 类型）累计到用户余额中。',
  },
  {
    name: 'reset_platform_quotas',
    location: 'Body',
    type: 'boolean',
    required: false,
    defaultOrConstraint: '默认 false',
    description: '余额充值成功后，是否顺带将该用户对应平台的日/周/月（daily、weekly、monthly）已用额度全部清零重置。',
  },
  {
    name: 'reset_platforms',
    location: 'Body',
    type: 'string[]',
    required: false,
    defaultOrConstraint: '默认 []（全部已配置平台）',
    description: '仅当 reset_platform_quotas=true 时生效。不传或传空数组 [] 表示重置该用户在上游已配置限额的全部平台；指定平台时须在 13 个支持平台枚举内。',
  },
  {
    name: 'note',
    location: 'Body',
    type: 'string',
    required: false,
    defaultOrConstraint: '最多 500 字符',
    description: '审批备注说明，会拼接为 "OA充值[单号:<order_no>] <note>" 写入上游余额流水备注（note 不参与幂等摘要比对）。',
  },
]

export const OA_RECHARGE_RESPONSE_FIELDS: OADocResponseFieldRow[] = [
  {
    field: 'data.order_no',
    type: 'string',
    presence: '必返回',
    description: '本次充值对应的 OA 流程单号。',
  },
  {
    field: 'data.idempotent_replay',
    type: 'boolean',
    presence: '必返回',
    description: '是否为幂等重放。首次处理成功时为 false；原单已成功（status="succeeded"）且同参数重复调用时为 true，不会重复入账。',
  },
  {
    field: 'data.status',
    type: 'string',
    presence: '必返回',
    description: '整单最终状态："succeeded"（全部完成）、"partial_success"（仅 502 时出现：余额已入账但限额重置失败）、"failed"（充值未成功）。',
  },
  {
    field: 'data.email',
    type: 'string',
    presence: '必返回',
    description: '上游用户的规范邮箱地址。',
  },
  {
    field: 'data.upstream_user_id',
    type: 'number',
    presence: '必返回',
    description: '上游 Sub2API 用户数字 ID。',
  },
  {
    field: 'data.username',
    type: 'string',
    presence: '必返回',
    description: '上游用户名称。',
  },
  {
    field: 'data.amount',
    type: 'number',
    presence: '必返回',
    description: '本单入账余额金额（USD）。',
  },
  {
    field: 'data.upstream_code',
    type: 'string',
    presence: '必返回',
    description: '本系统生成的 27 位上游幂等兑换码（格式 oa-<sha256(order_no)[:24]>），用于与上游对账。',
  },
  {
    field: 'data.balance_status',
    type: 'string',
    presence: '必返回',
    description: '余额入账步骤状态："succeeded"（已到账）、"failed"（入账失败）、"pending"（处理中）。',
  },
  {
    field: 'data.quota_reset_status',
    type: 'string',
    presence: '必返回',
    description: '平台限额重置状态："not_requested"（未开启重置）、"succeeded"（已重置全部匹配窗口）、"skipped"（用户无匹配平台配额，跳过不报错）、"failed"（至少一个窗口重置失败）。',
  },
  {
    field: 'data.quota_reset_results',
    type: 'Array<object>',
    presence: '必返回',
    description: '逐平台逐窗口重置结果明细（未请求或跳过时为空数组 []）。每项包含 platform、window（daily/weekly/monthly）、status（success/failed）及失败时的 error。',
  },
  {
    field: 'data.monthly_success_count',
    type: 'number',
    presence: '必返回',
    description: '本次处理后，该用户在当前 UTC+8（Asia/Shanghai）自然月累计 OA 成功入账的总次数。',
  },
  {
    field: 'data.monthly_success_amount',
    type: 'number',
    presence: '必返回',
    description: '本次处理后，该用户在当前 UTC+8（Asia/Shanghai）自然月累计 OA 成功入账的总金额（USD）。',
  },
  {
    field: 'data.error_message',
    type: 'string',
    presence: '失败/部分成功时返回',
    description: '失败或部分成功（如某些窗口重置出错）时的具体错误详情（成功时为空并省略）。',
  },
]

export const OA_STATUS_ERROR_MATRIX: OADocStatusRow[] = [
  {
    httpStatus: 200,
    code: 0,
    reason: '-',
    scenario: '查询成功；充值首次成功或 idempotent_replay 幂等重放成功（含 quota_reset_status="skipped"）。',
    oaAction: '正常流转下一节点，记录 upstream_code 与最新月度累计次数/金额。',
  },
  {
    httpStatus: 400,
    code: 400,
    reason: '输入错误描述（或空）',
    scenario: 'JSON 语法错误、缺少 email / order_no、amount <= 0 或 > 10000000、note 超 500 字符、timezone 非法或为 Local、reset_platforms 含不支持的平台。',
    oaAction: '修正请求参数，禁止直接原样无限重试。',
  },
  {
    httpStatus: 401,
    code: 401,
    reason: '-',
    scenario: '缺少 app_secret、密钥不存在，或 Authorization 头写成 Bearerxxx 缺少空格。',
    oaAction: '检查 OA 配置的密钥与请求头格式。',
  },
  {
    httpStatus: 403,
    code: 403,
    reason: 'app_secret_disabled / app_secret_revoked',
    scenario: '密钥已被管理员停用（disabled）或永久吊销（revoked）。',
    oaAction: '联系管理员恢复启用或重新签发新 app_secret。',
  },
  {
    httpStatus: 404,
    code: 404,
    reason: 'upstream_user_not_found',
    scenario: '仅充值接口：目标邮箱在上游不存在未删除账号（查询接口不存在用户时返回 200 + user_exists: false）。',
    oaAction: '引导员工确认账号邮箱或先完成账号开通。',
  },
  {
    httpStatus: 409,
    code: 409,
    reason: 'order_no_parameter_mismatch',
    scenario: '使用已存在的 order_no，但 email / amount / reset_platform_quotas / reset_platforms（忽略 note）与首次提交不同。',
    oaAction: '禁止复用旧单号篡改金额或对象；若确需新充值请生成全新 order_no。',
  },
  {
    httpStatus: 409,
    code: 409,
    reason: 'order_no_in_progress',
    scenario: '同一 order_no 并发请求尚未完成（上一笔仍为 pending）。',
    oaAction: '等待 1~3 秒后使用原 order_no 与原参数重试。',
  },
  {
    httpStatus: 409,
    code: 409,
    reason: 'duplicate_upstream_user_email',
    scenario: '上游存在多条相同邮箱的有效用户记录，无法唯一识别目标用户。',
    oaAction: '通知管理员排查上游重复邮箱数据。',
  },
  {
    httpStatus: 413,
    code: 413,
    reason: '-',
    scenario: '非 GET 请求体超过 1 MiB 限制。',
    oaAction: '检查请求构造，精简 payload 至正常大小。',
  },
  {
    httpStatus: 502,
    code: 502,
    reason: 'partial_success_quota_reset_failed',
    scenario: '余额已真实充值成功，但后续重置平台限额窗口失败。响应体携带完整 data（含 balance_status="succeeded" 与 quota_reset_results）。',
    oaAction: '直接用相同 order_no + 相同参数重试！重试会跳过余额充值，仅续做平台限额重置。',
  },
  {
    httpStatus: 502,
    code: 502,
    reason: '（无特定 reason）',
    scenario: '调用上游 Sub2API 发生网络错误或 5xx（此时余额可能尚未入账）。',
    oaAction: '保留原 order_no 与原参数重试，依赖服务端幂等码保证不重复扣发。',
  },
]

export function buildOAExamples(originURL: string) {
  const base = originURL.replace(/\/+$/, '')

  return {
    statsCurlGet: `curl -G "${base}/api/external/oa/balance/monthly-stats" \\
  -H "X-App-Secret: <YOUR_APP_SECRET>" \\
  --data-urlencode "email=alice@example.com" \\
  --data-urlencode "timezone=Asia/Shanghai"`,

    statsCurlPost: `curl -X POST "${base}/api/external/oa/balance/monthly-stats" \\
  -H "Content-Type: application/json" \\
  -H "Authorization: Bearer <YOUR_APP_SECRET>" \\
  -d '{
    "email": "alice@example.com",
    "timezone": "Asia/Shanghai"
  }'`,

    statsSuccessJson: JSON.stringify(
      {
        code: 0,
        message: 'success',
        data: {
          email: 'alice@example.com',
          user_exists: true,
          upstream_user_id: 1024,
          username: 'alice',
          user_status: 'active',
          current_balance: 18.5,
          month: '2026-12',
          timezone: 'Asia/Shanghai',
          monthly_success_count: 1,
          monthly_success_amount: 50,
        },
      },
      null,
      2,
    ),

    statsMissingUserJson: JSON.stringify(
      {
        code: 0,
        message: 'success',
        data: {
          email: 'nobody@example.com',
          user_exists: false,
          current_balance: 0,
          month: '2026-12',
          timezone: 'Asia/Shanghai',
          monthly_success_count: 0,
          monthly_success_amount: 0,
        },
      },
      null,
      2,
    ),

    rechargeCurl: `curl -X POST "${base}/api/external/oa/balance/recharge" \\
  -H "Content-Type: application/json" \\
  -H "X-App-Secret: <YOUR_APP_SECRET>" \\
  -d '{
    "order_no": "OA-20261202-000123",
    "email": "alice@example.com",
    "amount": 50.0,
    "reset_platform_quotas": true,
    "reset_platforms": [],
    "note": "部门主管审批通过-12月额度补充"
  }'`,

    rechargeSuccessJson: JSON.stringify(
      {
        code: 0,
        message: 'success',
        data: {
          order_no: 'OA-20261202-000123',
          idempotent_replay: false,
          status: 'succeeded',
          email: 'alice@example.com',
          upstream_user_id: 1024,
          username: 'alice',
          amount: 50,
          upstream_code: 'oa-7f8a9b1c2d3e4f5a6b7c8d9e',
          balance_status: 'succeeded',
          quota_reset_status: 'succeeded',
          quota_reset_results: [
            { platform: 'openai', window: 'daily', status: 'success' },
            { platform: 'openai', window: 'weekly', status: 'success' },
            { platform: 'openai', window: 'monthly', status: 'success' },
          ],
          monthly_success_count: 2,
          monthly_success_amount: 100,
        },
      },
      null,
      2,
    ),

    rechargePartialJson: JSON.stringify(
      {
        code: 502,
        message: 'upstream failed',
        reason: 'partial_success_quota_reset_failed',
        data: {
          order_no: 'OA-20261202-000124',
          idempotent_replay: false,
          status: 'partial_success',
          email: 'alice@example.com',
          upstream_user_id: 1024,
          username: 'alice',
          amount: 50,
          upstream_code: 'oa-9a8b7c6d5e4f3a2b1c0d9e8f',
          balance_status: 'succeeded',
          quota_reset_status: 'failed',
          quota_reset_results: [
            { platform: 'openai', window: 'daily', status: 'success' },
            { platform: 'openai', window: 'weekly', status: 'failed', error: 'upstream 502 reset failed' },
            { platform: 'openai', window: 'monthly', status: 'success' },
          ],
          monthly_success_count: 3,
          monthly_success_amount: 150,
          error_message: 'openai/weekly: upstream 502 reset failed',
        },
      },
      null,
      2,
    ),

    rechargeConflictJson: JSON.stringify(
      {
        code: 409,
        message: 'conflict',
        reason: 'order_no_parameter_mismatch',
      },
      null,
      2,
    ),
  }
}

function mdRow(cells: string[]): string {
  return `| ${cells.map((c) => c.replaceAll('|', '\\|').replaceAll('\n', ' ')).join(' | ')} |`
}

export function buildOAMarkdownDoc(originURL: string): string {
  const base = originURL.replace(/\/+$/, '')
  const ex = buildOAExamples(base)

  const envelopeTable = [
    '| 字段 | 类型 | 返回时机 | 详细说明 |',
    '| :--- | :--- | :--- | :--- |',
    ...OA_ENVELOPE_FIELDS.map((r) => mdRow([`\`${r.field}\``, `\`${r.type}\``, r.presence, r.description])),
  ].join('\n')

  const statsParamTable = [
    '| 参数名 | 位置 | 类型 | 必填 | 默认值 / 约束 | 说明 |',
    '| :--- | :--- | :--- | :--- | :--- | :--- |',
    ...OA_MONTHLY_STATS_PARAMS.map((r) =>
      mdRow([`\`${r.name}\``, r.location, `\`${r.type}\``, r.required ? '是' : '否', r.defaultOrConstraint, r.description]),
    ),
  ].join('\n')

  const statsRespTable = [
    '| 字段路径 | 类型 | 返回条件 | 详细解析 |',
    '| :--- | :--- | :--- | :--- |',
    ...OA_MONTHLY_STATS_RESPONSE_FIELDS.map((r) => mdRow([`\`${r.field}\``, `\`${r.type}\``, r.presence, r.description])),
  ].join('\n')

  const rechargeParamTable = [
    '| 参数名 | 位置 | 类型 | 必填 | 默认值 / 约束 | 说明 |',
    '| :--- | :--- | :--- | :--- | :--- | :--- |',
    ...OA_RECHARGE_PARAMS.map((r) =>
      mdRow([`\`${r.name}\``, r.location, `\`${r.type}\``, r.required ? '是' : '否', r.defaultOrConstraint, r.description]),
    ),
  ].join('\n')

  const rechargeRespTable = [
    '| 字段路径 | 类型 | 返回条件 | 详细解析 |',
    '| :--- | :--- | :--- | :--- |',
    ...OA_RECHARGE_RESPONSE_FIELDS.map((r) => mdRow([`\`${r.field}\``, `\`${r.type}\``, r.presence, r.description])),
  ].join('\n')

  const errorTable = [
    '| HTTP | code | reason | 触发场景 | OA 处理建议 |',
    '| :--- | :--- | :--- | :--- | :--- |',
    ...OA_STATUS_ERROR_MATRIX.map((r) =>
      mdRow([String(r.httpStatus), String(r.code), r.reason === '-' ? '-' : `\`${r.reason}\``, r.scenario, r.oaAction]),
    ),
  ].join('\n')

  return `# OA 外部系统接入接口文档

- **Base URL**：\`${base}\`
- **认证密钥格式**：\`sk_oa_<64位hex>\`（在管理后台「OA 外部接入」创建，仅签发时展示一次明文，服务端只存 SHA-256 哈希）
- **请求体上限**：非 GET 请求体最大 **1 MiB**（超出返回 HTTP \`413\`）

## 1. 鉴权方式

支持以下任意一种方式传递 \`app_secret\`（按优先级顺序读取）：
1. 请求头 \`X-App-Secret: sk_oa_xxx\`（**推荐**）
2. 请求头 \`Authorization: Bearer sk_oa_xxx\`（\`Bearer\` 与密钥之间必须有空格或制表符）
3. POST JSON Body 字段 \`app_secret\`（大小写不敏感，调用日志会自动脱敏移除该字段）

---

## 2. 全局统一响应结构（Envelope）

${envelopeTable}

---

## 3. 接口一：查询用户本自然月 OA 成功申请统计与实时余额

- **Endpoint**：\`GET ${base}/api/external/oa/balance/monthly-stats\` 或 \`POST ${base}/api/external/oa/balance/monthly-stats\`
- **用途**：用户在 OA 发起余额申请时，用于校验用户是否存在、账号状态是否可用、当前账户余额，以及本自然月已通过 OA 成功充值的**次数**（\`monthly_success_count\`）与**累计金额**（\`monthly_success_amount\`）。

### 3.1 入参解析

${statsParamTable}

### 3.2 响应解析（\`data\` 字段）

${statsRespTable}

### 3.3 请求与响应示例

\`\`\`bash
${ex.statsCurlGet}
\`\`\`

\`\`\`bash
${ex.statsCurlPost}
\`\`\`

**用户存在时返回示例（HTTP 200）：**

\`\`\`json
${ex.statsSuccessJson}
\`\`\`

**用户不存在时返回示例（HTTP 200，\`user_exists: false\`）：**

\`\`\`json
${ex.statsMissingUserJson}
\`\`\`

---

## 4. 接口二：OA 审批通过后执行余额充值（可选联动重置平台限额）

- **Endpoint**：\`POST ${base}/api/external/oa/balance/recharge\`
- **用途**：OA 审批流通过后触发，向目标用户账户入账指定金额；若开启 \`reset_platform_quotas\`，充值成功后顺带重置其对应平台 \`daily\` / \`weekly\` / \`monthly\` 全窗口已用额度。

### 4.1 入参解析

${rechargeParamTable}

> **支持传入 \`reset_platforms\` 的 13 个平台标识**：\`${OA_ALLOWED_PLATFORMS.join('`, `')}\`

### 4.2 响应解析（\`data\` 字段）

${rechargeRespTable}

### 4.3 请求与响应示例

\`\`\`bash
${ex.rechargeCurl}
\`\`\`

**充值与限额重置均成功（HTTP 200）：**

\`\`\`json
${ex.rechargeSuccessJson}
\`\`\`

**部分成功（HTTP 502 · 余额已入账但限额重置失败，携带 \`data\`）：**

\`\`\`json
${ex.rechargePartialJson}
\`\`\`

**同单号参数冲突（HTTP 409）：**

\`\`\`json
${ex.rechargeConflictJson}
\`\`\`

---

## 5. HTTP 状态码与 \`reason\` 错误码速查

${errorTable}

## 6. OA 对接幂等与重试最佳实践

1. **发起审批前准入判断**：调用「接口一」检查 \`data.user_exists === true\` 且 \`data.user_status === "active"\`，再按团队策略校验 \`monthly_success_count\`（次数上限）或 \`monthly_success_amount\`（总额上限）。
2. **唯一流程单号作为幂等键**：审批通过回调「接口二」时，固定使用当前 OA 审批实例的全局唯一单号作为 \`order_no\`。
3. **安全重试策略**：若遇到网络超时、HTTP \`502\`（尤其是 \`partial_success_quota_reset_failed\`）或 \`409 order_no_in_progress\`，请**保留原 \`order_no\` 与原核心参数**原样重试，切勿更换新 \`order_no\`，避免重复入账。
`
}
