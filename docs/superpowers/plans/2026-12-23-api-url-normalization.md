# API URL / 认证 / JSON 信封规整 Implementation Plan

> **For agentic workers:** REQUIRED: Use superpowers:subagent-driven-development or superpowers:executing-plans to implement this plan. Steps use checkbox (`- [ ]`) syntax for tracking.

**Goal:** 将 mgr 与节点控制/上报接口统一到 `/cloudnet` 前缀下的 POST JSON API，使用 `/cloudnet/mgr/api/v1/...`、`/cloudnet/node/api/v1/...`、`/cloudnet/mgr/...` 页面路由和统一 `{request_id,time,data}` / `{code,msg,request_id,time,data}` 信封，并严格区分登录 Cookie、mgr 管理 API Key、节点 API Key。

**Architecture:** 新增一个无业务依赖的 `internal/api` 信封包，由 mgr 服务端与所有 HTTP 客户端共享。按两个可独立测试、可独立提交的迁移切片推进：切片 A 迁移 mgr 用户 API/页面/CLI，切片 B 迁移节点 API 与其客户端（包括 CRL、telemetry）。每个 Task 结束时代码可编译、相关测试为绿，不保留旧 URL 兼容。页面通过共享 `/cloudnet/mgr/assets/api.js` 发送 POST 信封。

**Tech Stack:** Go 1.22 net/http ServeMux、标准库 crypto/rand + encoding/json、现有 SQLite/Redis 控制面、原生 JS 页面。

**Spec:** `docs/superpowers/specs/2026-12-23-api-url-normalization-design.md`

---

## 文件结构

- 新增 `internal/api/envelope.go`、`internal/api/envelope_test.go`：请求/响应信封类型、请求 ID、请求构建、响应解码与 API 错误类型。
- 新增 `internal/mgr/envelope.go`、`internal/mgr/envelope_test.go`：服务端解析请求、写成功/失败信封、请求 ID 上下文。
- 修改 `internal/mgr/server.go`、`internal/mgr/authz.go`：分两阶段注册路由；页面 Cookie 认证、POST API 认证与 Origin 检查。
- 修改 `internal/mgr/api.go`、`auth.go`、`login_ui.go`、`nav.go`、`pages.go`、`ui.go`、`topology.go`、`topology_ui.go`、`traffic.go`、`traffic_flow.go`、`traffic_ui.go`、`stat.go`、`session_nodes.go`、`telemetry.go`、`drain.go`、`i18n.go`：参数改从信封 `data` 读取，响应改信封；页面/导航/登录路径迁移。
- 修改 `internal/mgr/assets.go`：新增 `//go:embed assets/api.js`、`apiAsset` 变量和 `GET /cloudnet/mgr/assets/api.js` 的 handler；所有静态资源路由改用 `/cloudnet/mgr/assets/...`。
- 新增 `internal/mgr/assets/api.js`；修改 `assets/topology.js`、`assets/traffic.js`、`assets/sessions.js`：统一 POST 调用、信封解包、新路径和下载逻辑。
- 修改 `internal/controlclient/client.go`、`client_test.go`：节点控制 sync/stats 新路径和信封。
- 修改 `internal/join/join.go`、`internal/renew/renew.go`、`pkg/embed/gateway.go`（telemetry 上报）中相应 HTTP 调用：新路径、信封、`api_key` 字段、CRL JSON。注意本仓库 `pkg/embed` 没有自身 join/renew 的 HTTP 实现；不要为计划虚构这些文件。
- 修改 `internal/app/mgr/ctl.go`：mgr API 改新路径/信封；`ctl crl` 改公开 `POST /cloudnet/node/api/v1/crl`（无需 `--token`，解析 `data.crl_pem`）。
- 修改 `internal/app/proxy/command.go`：`fetchCRL` 改 POST 信封/CRL JSON，并更新 `configs/proxy.yaml` 的 `crlURL` 说明。
- 修改 `internal/httpgw/httpgw.go` 及测试：health 路径改 `/cloudnet/system/healthz`。
- 修改 `internal/mgr/*_test.go`、`internal/httpgw/*_test.go`、客户端相关测试；`test/e2e` 不包含这些 HTTP 旧地址，无需改。
- 更新文档和源码注释：`docs/configuration.md`、`docs/deploy-single-mgr.md`、`docs/system-guide.md`、`docs/mgr-operations.md`、`docs/mgr-topology.md`、`docs/session-metrics.md`、`docs/session-telemetry.md`、`README.md`、`configs/proxy.yaml`；源码注释旧地址 `internal/controlproto/proto.go`、`pkg/embed/embed.go`、`internal/app/mgr/command.go`（`/readyz` 注释），全仓库再 grep 一遍 `/readyz`。`docs/control-api.md` 不存在，不创建。
- 存储层键（`/cloudnet/traffic/...`、`/cloudnet/sessions/...`、`/cloudnet/mgr/...` KV 前缀）不是 HTTP 路由，不能替换。

## Chunk 1: 共享信封与 mgr 用户面基线

### Task 1: 共享信封包

**Files:**
- Create: `internal/api/envelope.go`
- Test: `internal/api/envelope_test.go`

**核心接口：**
```go
package api

type Request struct {
	RequestID string          `json:"request_id"`
	Time      int64           `json:"time"`
	Data      json.RawMessage `json:"data"`
}

type Response struct {
	Code      int             `json:"code"`
	Msg       string          `json:"msg"`
	RequestID string          `json:"request_id"`
	Time      int64           `json:"time"`
	Data      json.RawMessage `json:"data"`
}

func NewRequestID() string
func EncodeRequest(data any) ([]byte, error)               // request_id + UnixMilli + JSON data
func DecodeRequest(body []byte, dst any) (Request, error)  // 校验 request_id/time/data 对象
func DecodeResponse(body []byte, dst any) error            // code != 0 返回 *Error，code == 0 解 data
type Error struct{ Code int; Msg string }
```

- `Data` 必须是 JSON object；缺失/为 null/数组时报错。`request_id` 非空，`time` > 0。
- `NewRequestID()` 使用 `crypto/rand` 16 字节十六进制。
- `DecodeRequest` 拒绝尾随垃圾 JSON，拒绝非正整数 time，拒绝空/缺失 data。
- `DecodeResponse` 对 HTTP 状态码 vs 信封 code 的不一致由调用方处理；包内只按 `code != 0` 返回 `*Error`。

**Steps:**
- [ ] **Step 1: 写失败测试并运行 `go test ./internal/api` 确认因包不存在失败。**
- [ ] **Step 2: 实现 `internal/api/envelope.go`。**
- [ ] **Step 3: 运行 `go test ./internal/api`，期望 PASS。**
- [ ] **Step 4: 检查 `gofmt -w internal/api`；只提交该包。**
  `git add internal/api && git commit -m "feat(api): add shared HTTP envelope"`

### Task 2: mgr 用户 API、页面、CLI 一次性迁移（节点 API 暂留旧路由到 Task 3）

**Files:**
- Create: `internal/mgr/envelope.go`, `internal/mgr/envelope_test.go`, `internal/mgr/assets/api.js`
- Modify: `internal/mgr/server.go`, `authz.go`, `api.go`, `drain.go`, `topology.go`, `traffic.go`, `traffic_flow.go`, `stat.go`, `session_nodes.go`, `telemetry.go`, `assets.go`, `login_ui.go`, `nav.go`, `pages.go`, `ui.go`, `topology_ui.go`, `traffic_ui.go`, `i18n.go`
- Modify pages: `assets/topology.js`, `assets/traffic.js`, `assets/sessions.js`
- Modify: `internal/app/mgr/ctl.go`, `internal/httpgw/httpgw.go` 及测试
- Test: `internal/mgr/*_test.go`（用户 API/页面/认证/路由矩阵）、`internal/httpgw/*_test.go`、`internal/app/mgr/*_test.go`

**关键实现：**
```go
// internal/mgr/envelope.go
func (s *Server) readAPI(w http.ResponseWriter, r *http.Request, dst any) bool
func (s *Server) apiData(w http.ResponseWriter, r *http.Request, data any)
func (s *Server) apiError(w http.ResponseWriter, r *http.Request, status int, msg string)
func requestIDOf(r *http.Request) string
```
- `apiData` 使用 HTTP 200、`code:0`、服务端 `time: time.Now().UnixMilli()`，data 为业务对象。
- `apiError` 的 `code=status`、`data={}`、`msg` 可读；解析失败时生成新 request_id 并回显。
- 认证：拆分 `sessionFromRequest` 的 key/Cookie 来源；`apiPrincipal` 返回 `(session, mode)`。有效 Bearer mgr API Key 优先 key 模式；`apiAuth` 对 Cookie 分支所有 POST 做 `sameOrigin`（403），key 模式跳过。`pageAuth` 只接受 Cookie/测试 bypass，不接受 Bearer；未登录跳 `/cloudnet/mgr/login?next=...`，cookie `Path=/`（保持 secure 等已有属性）。`requireRole` 只做角色，不做 Origin。
- `logout` 放在 `apiAuth` 后：无 Cookie/key 401；Cookie 跨源 403；成功 HTTP 200 返回完整信封 `{code:0,...,data:{}}`（不再 204），并清除 cookie。`login` 保留独立 `sameOrigin` 与限流，读取 `data.username/data.password`，成功 `data.user`、`data.redirect`，默认跳 `/cloudnet/mgr/`；`safeNext` 只允许 `/cloudnet/mgr` 前缀。
- 路由（Task 2 新增/修改这些；节点 API 旧路由 `POST /api/v1/node/sync|stats`、`POST /api/v1/join|renew`、`GET /api/v1/crl`、`POST /api/v1/session-telemetry` 留到 Task 3）：
  - `GET /cloudnet/system/healthz`、`GET /cloudnet/system/readyz`（plain text）
  - `GET /cloudnet/mgr/login`、`GET /cloudnet/mgr/{$}`（精确概览）、`GET /cloudnet/mgr/{config,nodes,sessions,topology,traffic}`
  - `GET /cloudnet/mgr/assets/{topology,traffic,sessions,api}.js`；`assets.go` 必须 embed `assets/api.js`（`//go:embed assets/api.js`）并注册 handler。
  - `GET /cloudnet/mgr` → 302 `/cloudnet/mgr/`
  - mgr 用户 API：spec §3.3 的 auth/login、auth/logout、auth/me、nodes/list、nodes/get、nodes/update、nodes/drain、nodes/drain-status、nodes/undrain、join-tokens/create、config/get/set/delete、topology/get、topology/markdown、traffic/query、traffic/flow、sessions/stat、sessions/nodes、sessions/list、sessions/get、certificates/revoke。全部 POST。
  - 删除旧的 mgr 用户 API 路由、旧页面/静态资产/`/login`、旧 health 路由；未知 `/cloudnet/mgr/...` 404。
  - `httpgw` 的保留 health 改为 `GET /cloudnet/system/healthz`，保留 `ok` 文本。
- Handler 参数全部从信封 `data` 读取：`labels []string`、`node string`、`data` 为 NodeRegistration、`grace_seconds`、`key`/`value`、`day`/`hour`/`timezone`、`window`、`from`/`to`/`type`、`session_id` 字符串等。`topology/markdown` 返回 `{"markdown":"..."}`；不再直接写原始 Markdown。
- 页面/JS：新增共享 `api.js` 导出 `window.mgrAPI(path, data, opts)`：生成 request 信封、POST `/cloudnet/mgr/api/v1/` + path、`credentials:'same-origin'`、401 跳新登录页、解析信封并在 `code!=0` 时抛 `Error(msg)`。登录页**不要**调用 `mgrAPI`（否则 401 会刷新登录页）：保留自己的 fetch 到 `/cloudnet/mgr/api/v1/auth/login`，解析 `data.redirect` 并显示 `data/msg` 错误。
- 所有页面内联脚本/三份 assets 改用 `mgrAPI`，路径按 spec §3.3；页面导航、`href`、assets、登录跳转全改 `/cloudnet/mgr/...`；拓扑 Markdown 按钮用 `mgrAPI('topology/markdown',{})` + Blob 下载，不再 `<a href>` 直链。保留页面 GET 参数（`?fullscreen=1`、`?session=` 等）。
- `ctl.go` 的用户 API 命令改 POST 信封；`ctl crl` 在 Task 3 迁移为公开节点接口，不要在 Task 2 给它编造 mgr CRL 路径。

**必须补的测试：**
- `envelope_test.go`：缺 request_id/非法 time/缺 data/非对象/data 尾随 JSON；成功/失败 data 为 `{}`、request_id 回显/生成。
- 认证矩阵：同时带有效 Cookie 和有效 mgr API Key 且携带跨源 Origin 的请求按 key 模式成功（spec 明确要求）；Bearer 有效时优先 key 模式且免 Origin；Cookie 跨源 POST（含只读节点列表和角色保护路由）403；登录跨源 403；`pageAuth` 拒绝 mgr admin Bearer 时按未登录页面跳转（不是 200）。Cookie 页面只接受 Cookie。
- 路由矩阵：`/cloudnet/mgr/unknown` → 404；`/cloudnet/mgr` → 302 `/cloudnet/mgr/`；旧 `/api/v1/nodes`、`/`、`/login`、`/assets/topology.js` 等 → 404；API 用 GET → 405；`/cloudnet/mgr/assets/api.js` → 200 且含 `mgrAPI`。
- `logout` 跨源 403、无凭据 401、成功 200 完整空信封（`code:0`、`data:{}`）。
- 页面测试断言新 API 路径和 `api.js`；`httpgw` health 测试改新路径。

**Steps:**
- [ ] **Step 1: 先写信封/认证/路由失败测试，按调用点更新 mgr 页面和用户 API 测试到新路径；节点 API 旧测试保持旧 helper/旧协议。**
- [ ] **Step 2: 实现 `internal/mgr/envelope.go`、`assets.go` 的 api.js embed/handler、认证与路由、`api.go` 用户 handler 参数/响应改造。**
- [ ] **Step 3: 迁移 login/nav/pages/ui/topology/traffic 内联脚本与三份 assets JS；`node --check` 所有改过的 JS。**
- [ ] **Step 4: 迁移 `ctl.go` 用户 API 调用和 `httpgw` health；保留 Task 3 节点接口/controlclient 为旧协议。**
- [ ] **Step 5: 运行 `gofmt -w` 与 `go test ./internal/api ./internal/mgr ./internal/app/mgr ./internal/httpgw`，期望全部 PASS。注意测试 helper：不要全局把 `doJSON` 改成新信封（例如 `internal/mgr/api_test.go` 同一文件混用新 token API 与旧 join，`internal/mgr/control_test.go` 调旧 `/api/v1/node/sync`，`internal/mgr/telemetry_test.go` 混用旧匿名 ingest/list）；按调用点分别使用旧直接 JSON helper（节点旧协议保留到 Task 3）或新信封 helper（mgr 用户 API）。**
- [ ] **Step 6: 只提交本 Task 相关文件（不要 `git add .`，工作区有大量历史未提交改动）。**

## Chunk 2: 节点 API 与客户端迁移

### Task 3: 节点 API、CRL、telemetry 与全部节点客户端一次性迁移

**Files:**
- Modify: `internal/mgr/server.go`, `api.go`, `control.go`, `telemetry.go`, `controladapters.go`（如需）
- Modify: `internal/controlclient/client.go`, `client_test.go`
- Modify: `internal/join/join.go`, `internal/renew/renew.go`
- Modify: `pkg/embed/gateway.go` telemetry 上报调用
- Modify: `internal/app/proxy/command.go` fetchCRL、`internal/app/mgr/ctl.go` 的 `crl`、`configs/proxy.yaml`
- Test: `internal/mgr/*_test.go`、`internal/controlclient/*`、`internal/join/*`、`internal/renew/*`、`pkg/embed/*`、`internal/app/proxy/*`、`internal/app/mgr/*`

**实现：**
- 节点 API 全部 POST、信封：`/cloudnet/node/api/v1/sync`、`/stats`、`/session-telemetry/report`、`/join`、`/renew`、`/crl`；删除旧 `/api/v1/node/*`、`/api/v1/join`、`/api/v1/renew`、`/api/v1/crl`、`/api/v1/session-telemetry` 路由。
- `sync`/`stats`：nodeAuth 后 `readAPI` 解原请求结构，业务对象放 `data`。
- `session-telemetry/report`：套 `nodeAuth`；`readAPI` 解 `sessiontelemetry.Record`；取 `controlNode(r).Registration.Index`，**严格校验** `record.NodeID == index`，不等于返回 400（不要信任 payload 或静默覆盖）；写 store；错误也用信封。删除匿名 `ingestTelemetry`。
- `join`：请求 `data` = `{token, csr, node}`；响应 `data` = `{cert, ca, api_key, control_url, control_interval_seconds}`；旧字段 `control_token` 改名 `api_key`，删除旧字段。
- `renew`：请求/响应信封，业务字段不变；续期证书序列号更新逻辑不变。
- `crl`：公开 **POST** `/cloudnet/node/api/v1/crl`，请求 `{}`；响应 `data.crl_pem`（PEM 字符串），HTTP 200 信封；不是 mgr 管理 API。
- `controlclient`：使用 `api.EncodeRequest` POST 新节点 URL，成功 HTTP 后 `api.DecodeResponse` 到原响应类型；失败状态保留并返回服务端 msg。节点 Bearer 不变。
- `join` 客户端：POST 新 join URL，请求/响应信封，读取 `data.api_key`、`data.cert`、`data.ca`、`data.control_url`、`data.control_interval_seconds`；写控制凭据文件逻辑不变。
- `renew` 客户端：POST 新 renew URL，请求/响应信封，响应 `data` 解 cert/ca。
- `pkg/embed/gateway.go`：telemetry 上报改新 URL/信封/节点 API Key；如存在 CRL 调用则改 POST/CRL JSON（仓库实际只有 telemetry 调用，按实际文件为准）。
- `internal/app/proxy/command.go` `fetchCRL`：POST 新节点 CRL URL，带信封、节点 API Key，解析 `data.crl_pem`；`configs/proxy.yaml` 的 `crlURL` 示例改 `/cloudnet/node/api/v1/crl` 并注明 POST。
- `ctl.go` 的 `crl`：调用公开 `POST /cloudnet/node/api/v1/crl`，请求 `{}`，读取 `data.crl_pem`；不需要 `--token`。

**必须补的测试：**
- 节点 API 新路径/信封、GET 405、旧路径 404；`sync`/`stats` 业务断言；`join` 响应 `api_key` 且无旧字段；`renew` 信封；`crl` POST 且 `data.crl_pem` 为 PEM（旧 GET 404）。
- telemetry：缺节点 API Key 401；无效 Key 401；payload 的 `node_id` 与服务端 key 对应节点 index 不一致时 400；正确时 200 且落库。
- 认证矩阵：节点 API Key 访问 `/cloudnet/mgr/` 页面时无 Cookie，`pageAuth` 应 302 跳 `/cloudnet/mgr/login?next=...`（不是 401/403，也不是 200）；节点 API Key 访问 `/cloudnet/mgr/api/v1/nodes/list` 返回 401 信封；mgr API Key 访问 `/cloudnet/node/api/v1/sync` 返回 401；CRL 公开无需 Key。保留 mgr Cookie 能调用管理 API 但页面仅 Cookie。
- 客户端测试断言新 URL + 请求信封 body，并让 httptest server 返回信封；join/renew/CRL 客户端测试；ctl crl 的 httptest。
- `internal/httpgw`、其他任何引用 health/CRL 的测试同步更新。

**Steps:**
- [ ] **Step 1: 先写节点 API 新协议/鉴权测试与客户端测试断言（会先失败）。**
- [ ] **Step 2: 改 server 节点路由、handler 信封与 telemetry 鉴权；删除旧节点路由。**
- [ ] **Step 3: 改 controlclient/join/renew/gateway telemetry/proxy fetchCRL/ctl crl。**
- [ ] **Step 4: `gofmt -w` 所有改过的 Go；运行 `go test ./internal/api ./internal/mgr ./internal/controlclient ./internal/join ./internal/renew ./pkg/embed ./internal/app/proxy ./internal/app/mgr ./internal/httpgw`，期望全部 PASS。**
- [ ] **Step 5: 只提交本 Task 相关文件。**

## Chunk 3: 清理与端到端验证

### Task 4: 全仓库旧路径、文档、注释清理与端到端验证

**Files:**
- Modify: 所有含旧 HTTP URL 的非目标测试/注释/文档（见文件结构清单）
- Modify/verify: `docs/configuration.md`、`docs/deploy-single-mgr.md`、`docs/system-guide.md`、`docs/mgr-operations.md`、`docs/mgr-topology.md`、`docs/session-metrics.md`、`docs/session-telemetry.md`、`README.md`、`configs/proxy.yaml`、`internal/controlproto/proto.go`、`pkg/embed/embed.go`
- Test: 全仓库

**Steps:**
- [ ] **Step 1: 用 grep 找旧 HTTP 路由（`/api/v1/`、旧 `/assets/`、`/healthz`、`/readyz`、`/login`、`/api/v1/crl`）并按域名迁移；用 `grep -R` 检查结果只剩负向“旧地址 404”测试、迁移说明、或 KV 存储键（`/cloudnet/traffic/...`、`/cloudnet/sessions/...`、`/cloudnet/mgr/...` 前缀）——不要误改存储键。**
- [ ] **Step 2: 更新 `controlproto`/`embed` 注释里的旧路径；无需修改不存在的 `docs/control-api.md`；`test/e2e` 无旧 HTTP 地址不改。**
- [ ] **Step 3: 更新文档中的 API 入口、curl 示例、CRL POST JSON、health、登录页、assets 路径、mgr/节点凭据术语。**
- [ ] **Step 4: `git diff --check`；检查 `git status --short`，只暂存本任务文件。**
- [ ] **Step 5: `gofmt -w` 修改文件；提交清理提交（确保提交内容包含格式化）。**
- [ ] **Step 6: 运行 `go test ./... -count=1`。**
- [ ] **Step 7: 运行 `go test -race ./internal/mgr ./internal/controlclient ./pkg/embed`（按 make race 目标补齐）；`make verify`、`make race`。**
- [ ] **Step 8: 本地真实栈验证（本地 demo mgr 端口为 `127.0.0.1:18443`；`configs/mgr.yaml` 默认端口为 8443，按实际配置端口验证）：`curl -i http://127.0.0.1:18443/cloudnet/system/healthz`；在真实浏览器中加载 `/cloudnet/mgr/login`、概览 `/cloudnet/mgr/`、配置、节点、拓扑、流量、会话这七个页面并确认 HTTP 200 与页面渲染；在配置页做一次保存写入并断言请求为 POST 新路径且 200 信封；在拓扑页点击下载 Markdown 确认触发 POST `topology/markdown` 并生成 `.md`；验证节点 sync/stats/telemetry/join 新路径、CRL POST `data.crl_pem`；确认旧 `/api/v1/...`、`/`、`/login` 返回 404。**
- [ ] **Step 9: `git diff --check`；最终提交并汇总测试证据。**

## 验收清单

- 页面与静态资源 GET，所有 JSON API 只接受 POST；旧路径返回 404，非法方法返回 405（路由不存在时 404 亦可，按 ServeMux 实际行为测试断言）。
- mgr 页面 Cookie-only；mgr API Cookie（POST 有 Origin 检查）或 mgr API Key；节点 API 节点 API Key；CRL 公开 POST 且返回 `data.crl_pem`；telemetry 上报严格校验节点 index。
- 所有请求/响应符合信封；错误 `code == HTTP status`，`data == {}`，request_id 回显/生成。
- `controlclient`、`pkg/embed`、`ctl`、proxy CRL、httpgw health 全部迁移且无旧路径。
- 全量测试、race、make verify、页面浏览器验证通过；每个 Task 的提交均保持相关测试为绿。
