# endpoint 移除与 embed-only mgr 页面重做设计

日期：2026-12-19

## 目标

- 删除 endpoint 节点类型、独立二进制、配置、文档和测试入口；不保留兼容代码。
- 原 endpoint 的网关引擎能力保留在 embed 进程内，由 `internal/gateway` 提供，`pkg/embed` 托管。
- 节点 ID 统一重排：embed 1–299、proxy 300–399、mgr 400–499。
- mgr 页面按新架构重做，使用 embed 网关的语义，不出现 endpoint 节点类型和文案。

## 非目标

- 不保留 endpoint 二进制兼容模式、旧 `/api/v1/sessions` 页面入口。
- 不改变网关引擎的监听、租约、入站转发、流量统计、会话统计、逐会话遥测、探测和 drain 行为。
- 不新增 endpoint 兼容接口，不迁移旧 endpoint 节点类型数据。

## 节点与能力

- 节点类型只剩 `mgr`、`proxy`、`embed`。
- embed 配置了 `externalTraffic` 或 `internalTraffic` 时，在页面中视为“网关”；其注册记录继续通过 `NodeRegistration.Service` / `Access` 表达能力。
- embed 网关对外暴露入口服务能力，普通 embed 只作为服务节点。
- 新 ID 区间：embed 1–299、proxy 300–399、mgr 400–499；0 仍表示未配置。

## 代码结构

- 删除 `cmd/cloudnet-endpoint`、`internal/app/endpoint`、`configs/endpoint.yaml` 及 endpoint 启动文档。
- 将 `internal/endpoint` 的网关引擎移入 `internal/gateway`，类型改为 `gateway.Engine`，只由 `pkg/embed` 使用。
- `pkg/embed` 的 `GatewayNodeID` 等网关目标命名改为 `GatewayNodeID`；不再有任何 endpoint 兼容分支。
- mgr、RBAC、join、PKI、示例配置、脚本、测试和当前架构文档同步去掉 endpoint。
- 本地测试栈改为 embed 200、proxy 300–302、mgr 400。

## mgr 页面

### 概况

- KPI 展示节点数、网关数、代理数、下线中节点、可用链路、今日会话、今日流量。
- 节点状态图按 Proxy、Embed 网关、普通 Embed、Mgr 分组。
- 展示今日流量图、5 分钟会话趋势和最近会话；会话“经过节点”代替“路径”。

### 配置

- 保留三个集群配置项：`probe_interval_second`、`path_probe_interval_second`、`drain_default_second`。
- 保留 Join Token、证书吊销和管理操作。
- 删除 endpoint 相关说明。

### 节点

- 单一节点列表；节点名、类型、角色、ID、内网地址、网关能力、状态、操作、详情。
- embed 网关显示“网关”和入口服务能力；普通 embed 显示服务节点。
- 仅 proxy 和 embed 网关允许下线/取消下线；mgr 不可下线。
- 详情展示注册状态、Inner、Service、Access、Labels。

### 拓扑

- 仅保留 embed、proxy、mgr 三组，不渲染 endpoint 分组和 endpoint 颜色。
- embed 网关在 embed 组内显示网关标识。
- 连线、RTT、节点点击后的流量小图、链路明细保留；Mermaid 输出同步。
- 边标签继续使用 `{type}-{id}` 规范。

### 流量

- 保留 7 天小时热力图、5 分钟桶、节点邻居明细。
- 节点过滤不再出现 endpoint；节点类型只有 embed、proxy、mgr。

### 会话

- 上方 5 分钟汇总只按 embed 网关归属。
- 节点筛选只列出网关型 embed。
- 表头 `ENDPOINT` 改为 `GATEWAY`/网关；明细列“路径”改为“经过节点”。
- 删除旧 `GET /api/v1/sessions` 页面读取逻辑和 legacy proxy 会话入口。

## 验收

- 全仓不再构建或引用 endpoint 二进制、包、类型和旧 ID 区间。
- `go test ./...`、相关 `-race` 测试通过。
- 本地新栈（embed 200、proxy 300–302、mgr 400）可启动，六页无 endpoint 文案。
- 网关入站、流量、5 分钟会话统计、逐会话遥测和拓扑链路在页面可验证。
