# 单实例 mgr 控制面（去 etcd）Implementation Plan

> **For agentic workers:** REQUIRED: Use superpowers:subagent-driven-development (if subagents available) or superpowers:executing-plans to implement this plan. Steps use checkbox (`- [ ]`) syntax for tracking.

**Goal:** 移除 CloudNet 运行期 etcd 依赖，改为单实例 mgr（SQLite 权威 + Redis 临时状态）、节点短轮询 sync、mgr 网内通知和节点本地 SQLite outbox。

**Architecture:** 新增 `internal/controlstore`（SQLite）和 Redis 适配层；新增 `internal/controlclient` 供 proxy/embed 共用的短轮询客户端，并通过本地 `ControlKV`/`registry` 适配器保持现有数据面与探测逻辑不变；mgr 新增 token 鉴权的 `/api/v1/node/*` 接口；节点统计先落本地 outbox 再批量上报 mgr。

**Tech Stack:** Go 1.23、modernc.org/sqlite、go-redis/v9、现有 CloudNet 数据面包。

**Spec:** `docs/superpowers/specs/2026-12-22-mgr-control-plane-design.md`

---

## Chunk 1: 控制面存储、token 和 Redis 状态

### Task 1: SQLite control store

**Files:**
- Create: `internal/controlstore/store.go`, `internal/controlstore/schema.go`
- Test: `internal/controlstore/store_test.go`

- [ ] 定义 Node、Token、ConfigEntry、Command、StatRow、JoinToken、Revocation 结构和 Store.Open(path)。
- [ ] schema 建立 nodes（id/index/type/.../cert_serial）、node_tokens、config/meta、commands、traffic、session_stats、stat_ingest、join_tokens/join_used、revocations；index 唯一，token_hash 唯一。
- [ ] 实现 UpsertNode（校验已有节点的 index/type 不可变）、IssueNodeToken/RevokeToken/AuthenticateNodeToken、Get/Put/Delete Config 并递增 config_revision、CreateCommand/ListUnackedCommands/AckCommand、IngestStats（按 node_id,row_id 幂等）、EnsureJoinToken/ConsumeJoinToken/AddRevocation、UpdateCertSerial（与 revoke 串行）。
- [ ] 测试覆盖持久化重开、index/type 冲突、token 哈希/吊销、命令 ack 幂等、统计重复上传幂等、join token 一次性。
- [ ] Run: `go test ./internal/controlstore`
- [ ] Commit: `feat: add sqlite manager control store`

### Task 2: Redis presence and edge state

**Files:**
- Create: `internal/controlredis/redis.go`, `internal/controlredis/redis_test.go`
- Modify: `go.mod`（加入 `github.com/redis/go-redis/v9`）

- [ ] 定义 `Store` 接口：Ping/Ready、TouchPresence、ListPresence、ReplaceEdges、ListEdges、ClearNode。
- [ ] 实现 Redis 版本：presence 键 `cloudnet:presence:<id>` TTL；edge 键 `cloudnet:topology:edge:<from>:<to>` TTL；使用 SCAN 列出；节点退出/吊销清理。
- [ ] 测试使用本地 fake 或 miniredis 覆盖 TTL、ReplaceEdges 删除不再出现的边、断开连接错误。
- [ ] Run: `go test ./internal/controlredis`
- [ ] Commit: `feat: add redis presence and topology edge store`

## Chunk 2: 控制协议与节点接入

### Task 3: mgr node control HTTP API

**Files:**
- Create: `internal/mgr/control.go`, `internal/mgr/control_test.go`
- Modify: `internal/mgr/server.go`, `internal/join/join.go`, `internal/app/mgr/join.go`, `internal/app/mgr/renew.go`, `internal/mgr/api.go`

- [ ] `POST /api/v1/node/sync` Bearer token 认证；处理 node upsert、edges 替换、acks、返回 config/topology/draining/commands。
- [ ] `POST /api/v1/node/stats` 批量幂等入 SQLite；`POST /api/v1/session-telemetry` 校验 token 节点身份。
- [ ] join 响应下发 control_url/control_token/control_interval_seconds；节点 token 只在 join 时显示一次；renew 更新 cert_serial。
- [ ] Token 仅允许访问 `/api/v1/node/*` 和 `/api/v1/session-telemetry`；管理认证保持不变。
- [ ] 测试覆盖 401/409/503、revision 未变不返回、draining 全局列表、命令 ack、统计幂等。
- [ ] Run: `go test ./internal/mgr ./internal/join`
- [ ] Commit: `feat: add mgr node control endpoints`

### Task 4: controlclient + adapters + proxy/embed wiring

**Files:**
- Create: `internal/controlclient/client.go`, `internal/controlclient/kv.go`, `internal/controlclient/registry.go`, `internal/controlclient/outbox.go`, `internal/controlclient/client_test.go`
- Modify: `internal/app/proxy/command.go`, `pkg/embed/embed.go`, `pkg/embed/control.go`, `internal/proxy/proxy.go`（仅接口适配）

- [ ] `Client` 长驻 sync loop：带 token、节点元数据、config/topology revision、edges、acks；响应写入本地 `ControlKV` 缓存与命令队列。
- [ ] `ControlKV` 实现 `configstore.KV`（config/drain/topology list 缓存；按 prefix 返回远程拓扑和 draining 键；矩阵 reporter 的 Put 只记录本地待上报边）。
- [ ] `Registry` 适配器把 sync 节点快照转换为 `registry.NodeEvent`，供现有 `node.Discovery` 更新 proxy 候选；节点注册改为 sync 上报。
- [ ] 节点本地 SQLite 状态库：outbox（traffic/session）、control_cache、active_commands；`trafficstats`/`sessionstats` Flush 使用可选 Outbox 接口写行。
- [ ] `pkg/embed.Config` 移除 KV/Etcd*/Registry，增加 ControlToken/ControlTokenFile/ControlInterval/StateDB/ManagerURL 控制；proxy app 移除 openProxyBackend/etcd/agent/发现，启动 controlclient。
- [ ] 测试：缓存更新、配置 watch、拓扑 discovery、outbox 重试、节点不可达缓存。
- [ ] Run: `go test ./internal/controlclient ./internal/proxy ./pkg/embed ./internal/app/proxy`
- [ ] Commit: `feat: add node control client and wire proxy/embed`

## Chunk 3: 配置、下线、拓扑数据源

### Task 5: manager config/topology/drain commands over SQLite/Redis

**Files:**
- Modify: `internal/mgr/api.go`, `internal/mgr/config.go`（若存在）、`internal/mgr/drain.go`, `internal/mgr/topology.go`, `internal/mgr/server.go`, `internal/app/mgr/command.go`

- [ ] config API 改读写 SQLite；每次写入递增 revision；节点 sync 返回全量配置。
- [ ] drain/undrain 生成命令（带每节点 seq、绝对 close_at/exit_at）；节点 token 拉取；全局 draining 集合由最新命令状态构建。
- [ ] topology API/页面从 Redis 边 + SQLite 在线节点生成；保持现有 JSON/Mermaid 字段。
- [ ] 删除 mgr 对 configstore.KV 的运行期 etcd 依赖；管理 API 旧响应形状保持。
- [ ] 测试：配置 revision、命令序列/幂等、drain 全局列表、拓扑离线节点过滤。
- [ ] Run: `go test ./internal/mgr ./internal/app/mgr`
- [ ] Commit: `feat: drive mgr config/drain/topology from control stores`

## Chunk 4: 统计与清理

### Task 6: node outbox upload & mgr SQLite stat queries

**Files:**
- Modify: `internal/trafficstats/collector.go`, `internal/sessionstats/collector.go`, `internal/mgr/traffic.go`, `internal/mgr/stat.go`, `internal/mgr/telemetry.go`, `internal/app/proxy/command.go`, `pkg/embed/embed.go`
- Test: `internal/trafficstats/*`, `internal/sessionstats/*`, `internal/mgr/*`

- [ ] Flush 可选 Outbox 接口；节点 SQLite 持久化 traffic/session 行，上传成功后删除，失败保留。
- [ ] mgr `/api/v1/node/stats` 事务幂等入 SQLite；traffic/stat/session-nodes API 查询 SQLite；7 天清理（统计、去重表、session telemetry）。
- [ ] 节点 token 鉴权 session telemetry 并校验 writer 节点。
- [ ] 测试重复上传幂等、失败重试、7 天清理、页面API一致。
- [ ] Run: `go test ./internal/trafficstats ./internal/sessionstats ./internal/mgr`
- [ ] Commit: `feat: persist node statistics outbox in sqlite`

## Chunk 5: 通知帧与最终清理

### Task 7: mgr mesh notice + TypeNodeNotice

**Files:**
- Modify: `internal/tunnel/frame.go`, `internal/proxy/proxy.go`, `internal/gateway/engine.go`, `pkg/embed/control.go`, `internal/mgr/server.go`
- Create: `internal/meshclient/client.go`, `internal/meshclient/client_test.go`

- [ ] 增加 `TypeNodeNotice=18`；proxy 收到目标为自身时唤醒控制客户端，否则转发；gateway/embed 处理自身 notice；mgr 建立到入口 proxy 的 EdgeLink 并发送通知。
- [ ] proxy 对 payload=`mgr` 的 Hello 会话不加入 links/拓扑/探测。
- [ ] 通知仅为提示，失败不影响短轮询；测试通知帧转发、mgr 隔离、无链路仍可 sync。
- [ ] Run: `go test ./internal/meshclient ./internal/proxy ./internal/gateway ./pkg/embed`
- [ ] Commit: `feat: add mgr mesh notifications`

### Task 8: remove etcd, docs, end-to-end

**Files:**
- Delete: `internal/backend`, `internal/configstore/etcd.go`, `internal/etcdrbac`, `internal/etcdutil`, `internal/matrix/etcd.go`, `internal/pki/etcd_token.go`, `internal/registry/etcd.go`, `internal/app/mgr/etcd_bootstrap.go`, etcd integration tests
- Modify: `go.mod`, `configs/*.yaml`, `docs/*.md`, `test/e2e`, `Makefile`
- Test: full suite.

- [ ] 删除 etcd 依赖/配置/命令/文档，保留 store/token 等必要抽象。
- [ ] 更新示例配置：mgr redisAddr/controlDB/controlURL/mesh；proxy mgr/controlTokenFile/stateDB；embed ManagerURL/ControlToken。
- [ ] 移除/改写 etcd 集成测试；e2e 使用 SQLite/Redis（miniredis 或真实）验证 proxy+embed 445、拓扑、会话、统计、drain、故障恢复。
- [ ] Run: `go test ./...`, `go test -race ./...`, `make verify`
- [ ] Commit: `refactor: remove etcd control plane dependency`
