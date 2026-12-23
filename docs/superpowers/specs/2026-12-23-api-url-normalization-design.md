# CloudNet API URL、认证与 JSON 信封规整设计

日期：2026-12-23

## 1. 背景

当前 HTTP 路由分散在 `internal/mgr` 和 `internal/app`：

- 页面、静态资源和 JSON API 混在一起；
- 管理接口和节点接口都使用 `/api/v1/...`，只能靠路径猜测功能域；
- 有 GET/POST/PUT/DELETE 多种方法，查询参数、路径参数和请求体混用；
- mgr 管理 Key、页面登录 Cookie、节点控制 Key 的边界不够明确；
- 响应有的直接返回 JSON 对象，有的返回原始 Markdown/证书内容，没有统一信封。

本次把控制面全部 HTTP 路由统一到 `/cloudnet` 项目前缀，并统一方法、认证和 JSON 信封。
数据面代理的节点间协议（QUIC/TCP/WS 和帧协议）不在本次范围内。

## 2. 已确认的决策

1. 路径骨架采用：
   - `/cloudnet/mgr/api/v1/...`：mgr 管理/查询 API；
   - `/cloudnet/node/api/v1/...`：节点控制和证书 API；
   - `/cloudnet/mgr/...`：mgr 页面；
   - `/cloudnet/mgr/assets/...`：页面静态资源；
   - `/cloudnet/system/...`：健康检查。
2. 所有 JSON API 改为 `POST`，参数全部放在 JSON 请求体中；不使用路径参数和查询参数。
3. 页面和静态资源保持 `GET`；健康检查保留 `GET`。
4. 旧 URL 不保留兼容别名，直接删除，仓库内所有调用方同步迁移。
5. 管理 API 使用登录 Cookie 或独立的 **mgr 管理 API Key**；节点 API 使用每个节点独立的 **节点 API Key**。
6. 响应保留 HTTP 状态码语义，响应体统一使用 `code/msg/request_id/time/data` 信封。

## 3. URL 清单

### 3.1 页面与静态资源（GET）

| 新路径 | 说明 |
| --- | --- |
| `/cloudnet/mgr/` | 概览页（精确路由 `GET /cloudnet/mgr/{$}`，不是子树匹配） |
| `/cloudnet/mgr/login` | 登录页 |
| `/cloudnet/mgr/config` | 配置页 |
| `/cloudnet/mgr/nodes` | 节点页 |
| `/cloudnet/mgr/topology` | 拓扑页 |
| `/cloudnet/mgr/traffic` | 流量页 |
| `/cloudnet/mgr/sessions` | 会话页 |
| `/cloudnet/mgr/assets/topology.js` | 拓扑前端脚本 |
| `/cloudnet/mgr/assets/traffic.js` | 流量前端脚本 |
| `/cloudnet/mgr/assets/sessions.js` | 会话前端脚本 |
| `/cloudnet/mgr/assets/api.js` | 共享的 POST 信封/认证/错误处理前端 helper |

页面页面内链接、脚本内的 fetch 地址、登录跳转和 `mgr_next` 都必须使用新前缀。`/` 不再提供页面，
访问 `/cloudnet/mgr` 时按现有方式跳转到登录页或概览页。

Go 1.22 ServeMux 必须把概览注册为精确模式 `GET /cloudnet/mgr/{$}`，不能注册成
`GET /cloudnet/mgr/` 子树；`GET /cloudnet/mgr` 只做跳转到 `/cloudnet/mgr/`。未知的
`/cloudnet/mgr/...` 路径和 GET 访问 API 路径必须返回 404/405，不能被概览页截获。

### 3.2 系统（GET）

| 新路径 | 说明 |
| --- | --- |
| `/cloudnet/system/healthz` | mgr 存活检查 |
| `/cloudnet/system/readyz` | mgr 就绪检查 |

数据面 `internal/httpgw` 的保留健康路径同时从 `/healthz` 改为 `/cloudnet/system/healthz`，
仍返回 `ok` 文本，避免公网数据面继续暴露无前缀的保留路径。它和 mgr 的 healthz 不冲突
（监听端口不同）。

### 3.3 mgr 管理/查询 API（全部 POST）

| 新路径 | 原路径 | 请求 `data` 字段 |
| --- | --- | --- |
| `/cloudnet/mgr/api/v1/auth/login` | `POST /api/v1/login` | `username`, `password` |
| `/cloudnet/mgr/api/v1/auth/logout` | `POST /api/v1/logout` | `{}` |
| `/cloudnet/mgr/api/v1/auth/me` | `GET /api/v1/me` | `{}` |
| `/cloudnet/mgr/api/v1/nodes/list` | `GET /api/v1/nodes` | `labels?`（字符串数组，沿用原 `label` 过滤语义） |
| `/cloudnet/mgr/api/v1/nodes/get` | `GET /api/v1/nodes/{id}` | `node`（节点名或数字 index） |
| `/cloudnet/mgr/api/v1/nodes/update` | `PUT /api/v1/nodes/{id}` | 节点注册对象（含 `id`，其余字段同原请求体） |
| `/cloudnet/mgr/api/v1/nodes/drain` | `POST /api/v1/nodes/{id}/drain` | `node`, `grace_seconds?`（默认 300） |
| `/cloudnet/mgr/api/v1/nodes/drain-status` | `GET /api/v1/nodes/{id}/drain` | `node` |
| `/cloudnet/mgr/api/v1/nodes/undrain` | `DELETE /api/v1/nodes/{id}/drain` | `node` |
| `/cloudnet/mgr/api/v1/join-tokens/create` | `POST /api/v1/join-tokens` | `node_id`, `ttl_seconds?`, `labels?` |
| `/cloudnet/mgr/api/v1/config/get` | `GET /api/v1/config/{key}` | `key` |
| `/cloudnet/mgr/api/v1/config/set` | `PUT /api/v1/config/{key}` | `key`, `value` |
| `/cloudnet/mgr/api/v1/config/delete` | `DELETE /api/v1/config/{key}` | `key` |
| `/cloudnet/mgr/api/v1/topology/get` | `GET /api/v1/topology` | `{}` |
| `/cloudnet/mgr/api/v1/topology/markdown` | `GET /api/v1/topology/markdown` | `{}` |
| `/cloudnet/mgr/api/v1/traffic/query` | `GET /api/v1/traffic` | `day?`, `hour?`, `timezone?` |
| `/cloudnet/mgr/api/v1/traffic/flow` | `GET /api/v1/traffic/flow` | `node`, `window?`, `timezone?` |
| `/cloudnet/mgr/api/v1/sessions/stat` | `GET /api/v1/stat` | `day?`, `hour?`, `from?`, `to?`, `node?`, `type?`, `timezone?` |
| `/cloudnet/mgr/api/v1/sessions/nodes` | `GET /api/v1/session-nodes` | `day`（必填）, `hour?`, `timezone?` |
| `/cloudnet/mgr/api/v1/sessions/list` | `GET /api/v1/session-telemetry` | `node?`, `q?`, `protocol?`, `since?`, `until?`, `limit?`, `timezone?` |
| `/cloudnet/mgr/api/v1/sessions/get` | `GET /api/v1/session-telemetry/{id}` | `session_id`（十进制字符串） |
| `/cloudnet/mgr/api/v1/certificates/revoke` | `POST /api/v1/revoke` | `serial` |

补充：

- 原 `/api/v1/session-telemetry` 的写入接口迁到节点 API（见 3.4），不再作为 mgr 用户 API。
- `topology/markdown` 改为返回 JSON 信封，Markdown 内容放在 `data.markdown`；页面下载按钮改为
  读取该字段后用 Blob 下载，不再直接 `href` 指向接口。
- 旧 page 的 `?fullscreen=1` 等页面参数继续由页面通过 GET query 处理，不属于 JSON API 参数；
  但 UI 调用的数据 API 不再携带 query。
- 当前 `timezone` 沿用 IANA 名称（例如 `Asia/Shanghai`）；若请求未提供，使用登录/页面设置的
  时区或默认时区。日期字段继续使用 `YYYY-MM-DD`，`hour` 为 0..23。

### 3.4 节点 API（全部 POST，公开接口也使用 POST）

| 新路径 | 原路径 | 请求 `data` | 认证 |
| --- | --- | --- | --- |
| `/cloudnet/node/api/v1/sync` | `POST /api/v1/node/sync` | 原 `SyncRequest` JSON | 节点 API Key |
| `/cloudnet/node/api/v1/stats` | `POST /api/v1/node/stats` | 原 stats 上报结构 | 节点 API Key |
| `/cloudnet/node/api/v1/session-telemetry/report` | `POST /api/v1/session-telemetry` | 原单条 `sessiontelemetry.Record` | 节点 API Key |
| `/cloudnet/node/api/v1/join` | `POST /api/v1/join` | `token`, `csr`, `node` | 一次性 join token |
| `/cloudnet/node/api/v1/renew` | `POST /api/v1/renew` | `cert`, `csr`, `nonce`, `signature` | 旧证书签名证明 |
| `/cloudnet/node/api/v1/crl` | `GET /api/v1/crl` | `{}` | 公开（POST，无凭据） |

节点接口的变化：

- `session-telemetry/report` 必须经过节点 API Key 鉴权，并从当前 API Key 对应的
  `controlstore.Node.Registration.Index` 得到节点 index。服务端校验 `record.node_id` 必须等于
  该 index；也可以由服务端覆盖为这个 index，但绝不能信任请求体里的 `node_id`。不能再匿名写入。
- `join` 响应的 `data` 字段使用 `cert`、`ca`、`api_key`、`control_url`、
  `control_interval_seconds`。原来的 `control_token` 字段更名为 `api_key`（底层仍是 mgr 签发、
  数据库中保存哈希的不透明凭据）。
- `crl` 的 `data` 为 `{"crl_pem": "<PEM 文本>"}`，不再直接返回非 JSON 内容。
- `sync`/`stats` 的业务 JSON 结构不变，只是外面增加统一信封。

## 4. 认证规则

### 4.1 三类凭据

| 凭据 | 用途 | 传递方式 |
| --- | --- | --- |
| mgr 登录会话 Cookie | `/cloudnet/mgr/...` 页面、mgr 管理 API | `cloudnet_mgr_session` Cookie；登录后由 mgr 设置 |
| mgr 管理 API Key | 自动化脚本/CLI 调用 mgr 管理 API | `Authorization: Bearer <mgr-api-key>` |
| 节点 API Key | 节点调用 `/cloudnet/node/api/v1/...` 控制/上报接口 | `Authorization: Bearer <node-api-key>` |

另外保留两类只用于证书引导的凭据：

- 一次性 join token：只用于 `/node/api/v1/join`；
- 节点旧证书的签名证明：只用于 `/node/api/v1/renew`。

### 4.2 边界

- 页面只接受登录 Cookie；mgr 管理 API Key 不用于页面登录。
- mgr 管理 API 同时接受登录 Cookie 和 mgr 管理 API Key；API Key 按 admin 角色处理。
- 节点 API Key 只能访问 `/cloudnet/node/api/v1/...`，不能访问 mgr 页面或管理 API。
- mgr 管理 API Key 不能访问节点 API；节点 API Key 不能访问管理 API。
- mgr API 认证 `apiAuth` 必须区分凭据来源解决 CSRF：有效 Bearer API Key 按 key 模式处理，
  不检查 Origin；Cookie 分支对所有 POST 都检查同源（Origin），包括读接口。若请求同时带有效
  Cookie 和有效 Bearer，按有效 Bearer 的 key 模式处理。`/login` 在 Cookie 建立前也必须
  保留独立的同源检查；不能只把 Origin 检查放在 `requireRole`。补齐跨源 Cookie POST 403、
  Bearer 绕过、两者同时存在、登录同源检查的测试。
- `crl` 公开，但仍是 POST JSON 接口；`healthz`/`readyz` 是公开 GET 非 JSON 接口。
- 认证失败统一返回 401（信封中的 `msg` 说明具体原因），权限不足返回 403。

当前 `adminToken` 配置项就是 mgr 管理 API Key；节点侧现有 `control-token` 凭据就是节点
API Key，底层签名/存储机制不变，本次只统一 API 边界、JSON 字段和文档术语。节点配置字段
保持兼容的 Go 名称，但对外 JSON 使用 `api_key`。

权限沿用现有角色：

- 任意已登录角色或 mgr API Key：`auth/me`、节点列表/详情/下线状态、拓扑、流量、会话查询；
- operator 及以上：`nodes/drain`、`nodes/undrain`；
- admin：`nodes/update`、`join-tokens/create`、`config/*`、`certificates/revoke`。

## 5. 统一 JSON 信封

### 5.1 请求

所有 `/cloudnet/{mgr,node}/api/v1/...` 请求体必须是：

```json
{
  "request_id": "01J6...",
  "time": 1766500000000,
  "data": {}
}
```

- `request_id`：必填，非空字符串；客户端生成，建议 UUID/ULID；服务端原样回显。
- `time`：必填，Unix 毫秒时间戳（正整数）；客户端发送时的时间；服务端只用于日志/追踪，
  不用它做鉴权时效判断。
- `data`：必填 JSON 对象；无参数接口传 `{}`。
- 服务端不依赖请求信封做幂等去重；“重试”由各调用方自行决定是否沿用同一个 `request_id`。

### 5.2 响应

成功示例：

```json
{
  "code": 0,
  "msg": "",
  "request_id": "01J6...",
  "time": 1766500000123,
  "data": {}
}
```

- `code`：`0` 表示成功；失败时等于对应的 HTTP 状态码（例如 400、401、403、404、409、
  413、429、500、503）。本次不引入额外业务错误码段。
- `msg`：失败时的可读错误信息；成功时为空字符串。
- `request_id`：回显请求中的值；请求体无法解析或未提供时，服务端生成一个值返回。
- `time`：服务端生成响应时的 Unix 毫秒时间戳。
- `data`：成功时的业务数据；失败时仍为 `{}`，不省略字段。

HTTP 状态码与响应体同时表达失败：业务成功一律 HTTP 200；参数校验失败 400；未认证 401；
无权限 403；不存在 404；冲突 409；请求体过大 413；限流 429；内部错误 500；依赖未就绪 503。
`logout` 也从原来的 204 改为 HTTP 200 的空信封。

### 5.3 适用边界

- 信封适用于所有 mgr/node JSON API，包括登录、节点同步/统计、加入/续期和 telemetry 上报。
- 页面、静态资源、健康检查不使用 envelope（仍然是普通 HTML/JS/纯文本）。
- 原本返回原始文本的两个接口改为 JSON：`topology/markdown` 返回 `data.markdown`，`crl` 返回
  `data.crl_pem`。

## 6. 服务端实现边界

- `internal/mgr/server.go` 改为注册新路由，删除全部旧路由和旧方法。
- 增加统一的请求解码和响应写入 helper：解码信封、校验 `request_id`/`time`/`data`，业务 handler
  只读取 `data`；所有成功/失败响应都走统一信封，保留 HTTP 状态码。
- 现有 handler 的业务逻辑尽量不变：返回对象整体作为 `data` 的内部内容；原本读
  `PathValue`/`URL.Query()` 的地方改为读取解码后的 `data` 字段。
- `apiAuth`：接受 mgr 登录 Cookie 或 mgr 管理 API Key；拒绝节点 API Key。
- 页面 auth：只接受登录 Cookie；登录成功后的跳转路径改为 `/cloudnet/mgr/...`。
- mgr API 的 `apiAuth` 在 Cookie 分支对每个 POST 做同源检查；有效 Bearer API Key 分支不做。
  登录 handler 保留独立的同源检查；权限只通过 `requireRole` 表达，不能把 CSRF 检查只放在那里。
- `nodeAuth`：只接受节点 API Key；应用到 `sync`、`stats`、`session-telemetry/report`。
- `join`/`renew`/`crl` 保持各自凭据校验，只改路径、方法和信封。
- 新路由注册完成后，旧的 `/api/v1/...`、`/assets/...`、`/healthz`、`/readyz`、`/login`
  以及根页面都返回 404（或按统一路由不存在处理），不再提供兼容转发。

## 7. 调用方迁移

以下位置必须同步修改，不能保留旧地址：

- `internal/mgr` 页面、登录页、公共导航和 `assets/*.js`：改用新路径、POST 和信封；读响应时
  从 `data` 取业务对象。
- `internal/app/mgr/ctl.go`：改用新路径和信封，继续使用 mgr 管理 API Key；CRL 从 JSON 的
  `data.crl_pem` 取内容（页面脚本读取 `data.markdown` 下载 Markdown）。
- `internal/controlclient`：同步、统计改到 `/cloudnet/node/api/v1/...`，请求包信封；
  继续使用节点 API Key Bearer。
- `pkg/embed` 的 join/renew/telemetry/Markdown 相关调用、`internal/join`、`internal/renew`：
  改用新路径、信封和 `api_key` 字段。
- `internal/app/proxy/command.go`：`fetchCRL` 改为 POST `/cloudnet/node/api/v1/crl`，发送统一
  请求信封，解析响应信封并读取 `data.crl_pem`；同步更新 `configs/proxy.yaml` 的 `crlURL`
  说明。
- `internal/httpgw`：保留路径改为 `/cloudnet/system/healthz`，相应 e2e 测试同步。
- 所有 Go 测试、e2e 测试、示例、脚本、文档中的旧路径全部替换；`go test ./...`、
  `make verify`、`make race` 及页面浏览器验证必须通过。

## 8. 测试与验收

1. 单元测试覆盖信封解析、缺失/非法 `request_id`/`time`/`data`、HTTP 状态与 `code` 的对应、
   失败时 `data:{}` 和 `request_id` 回显/生成。
2. 认证矩阵测试：mgr 页面只接受 Cookie；mgr API 接受 Cookie 或 mgr API Key；节点 API 接受
   节点 API Key；节点 Key 不能访问 mgr API，mgr Key 不能访问节点 API；telemetry 上报必须带
   节点 Key 且 `node_id` 一致。
3. 路由测试覆盖本节第 3 节所有新路径和“旧路径不存在”；验证所有 JSON API 只接受 POST，
   页面/静态/健康检查仍接受 GET。
4. 节点控制流程测试：join → api_key → sync/stats → telemetry report；续期和吊销；CRL 从 JSON
   读取 PEM。
5. 页面回归：登录页、概览、配置、节点、拓扑、流量、会话在浏览器中加载并完成至少一次写入
   操作；拓扑 Markdown 下载正常；无 404/旧路径请求。
6. 全量命令：`go test ./...`、`make verify`、`make race`。

## 9. 非目标与明确例外

- 不改变 QUIC/TCP/WS 节点间协议和控制协议业务字段（除信封和 `api_key` 字段外）。
- 不改变页面视觉设计。
- 不保留旧路径兼容、旧方法兼容或旧 JSON 响应格式兼容。
- 页面、静态资源、健康检查不使用 POST/JSON 信封。
- 数据面 `internal/httpgw` 只调整保留健康检查路径，其他用户自定义路由不变。
