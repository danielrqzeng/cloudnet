# 逐会话遥测、方向记录与会话 ID

`/cloudnet/mgr/sessions` 页面同时展示两类数据：按创建时间归入 5 分钟桶的聚合计数，以及
按方向记录的逐会话明细。本文说明方向记录、SessionID、采样和查询链路。

## SessionID

- 传输层只使用一种业务会话标识：非零 `uint64`。不再引入业务层 `FlowID`；
  传输层内部 stream / 连接编号不参与业务统计。
- SIP 与 RTP 各自是独立会话；Call-ID 等业务标识的映射属于上层应用。
- 默认由入口网关在接入外部连接时生成：
  `uint64(nodeID)<<48 | random48`（非零），并写入该会话的入站帧；后端目标
  直接复用同一个 ID。nodeID 必须 ≤ 65535。
- 应用需要稳定业务 ID 时，可以在 `embed.Config.SessionIDGenerator` 提供
  `func(SessionIDInfo) uint64`；返回 0 会回退到默认生成器。生成器负责在
  保留窗口内保持全局唯一。
- 同一个会话的 `in`（目标记录）和 `out`（入口记录）共用 SessionID；目标
  侧 `SessionConn.SetSessionID` 仍保留为本地 API，但不会跨节点改名，也不
  是业务 ID 的来源。

## 方向记录

一次外部 TCP/UDP 会话通常有两条独立记录：

- `out`：入口网关记录，节点是本机；路径在目标报告到达后改为回包方向
  （目标 → … → 网关）。计量外部侧读写的包/字节，以及反向观测延迟。
- `in`：目标 embed 记录，节点是目标；路径是入口 → … → 目标。计量目标
  应用读写的包/字节，并使用目标侧入站分块/数据报观测延迟。

记录字段：

```json
{
  "session_id": "9001",
  "node_id": 200,
  "direction": "out",
  "gateway_node_id": 200,
  "target_node_id": 201,
  "protocol": "tcp",
  "capability_id": "in-tcp",
  "port": 8445,
  "remote": "127.0.0.1:54321",
  "start": 1766000000,
  "end": 1766000015,
  "nodes": [201, 300, 200],
  "packets": 14,
  "bytes": 16240,
  "latency": {"counts": [0, 0, 0, 0, 0, 0, 0, 0, 0, 0, 0, 0, 0, 0, 0, 0]},
  "samples": [{"at": 1766000005, "packets": 3, "bytes": 512}]
}
```

- 查询 API 返回的 `session_id` 是字符串，避免浏览器对 53 位以上整数丢精度；
  上报和内部存储仍是 `uint64`。
- 路径节点来自帧的 `Frame.Path`；同机直连等路径可少于 3 个节点。`nodes`
  为空或包含 0 的记录在节点图表中跳过。
- 延迟样本按每个应用读写块/数据报记录，按固定上界
  `0.1/0.25/0.5/1/2/5/10/20/50/100/200/500/1000/2000/5000` 毫秒直方图统计，
  查询时返回 TP50/TP75/TP90/TP99；这一版不支持 TCP 网络包级重传统计。
- 当前方向记录覆盖 embed gateway 的 `externalTraffic` 入站 TCP/UDP；经由
  `DialVia` / `DialPacketVia` 发起的出口会话仍只走数据面与兼容诊断路径。

## 5 秒稳定性样本

- 节点 Recorder 每 5 秒生成一个增量样本，记录该区间的包量/字节；无流量
  区间也写入 0 样本，便于看出稳定性/断流。
- 每个方向最多保留最近 720 个样本（约 1 小时）；超出丢弃最旧样本，但总
  包量/总字节和各方向延迟分位不受影响。
- 会话结束时补写最后一个不足 5 秒、但有流量的区间；完全不足 5 秒且没有
  任何流量的短会话可能没有样本。

## 存储、订阅与上报

- 节点本地 SQLite（`TelemetryDB`）使用 `session_directions` 表，主键为
  `(node_id, session_id, direction)`，并保存 `revision` 与
  `published_revision`。旧 `session_details` 表保留但不读不写。
- `TelemetryDB` 与注入的 `Telemetry *sessiontelemetry.Recorder` 二选一；
  配置了 `TelemetryDB` 且未注入时自动创建本地 Recorder。
- 节点 `ManagerURL` 开启后，入口网关和目标 embed 都 best-effort 上报已完成
  的方向记录；发布确认后从 Recorder 内存移除，但本地 SQLite 保留最多 7 天，
  未发布成功的记录不清理。mgr 的 SQLite 也按 7 天保留。
- 上报接口：

```text
POST /cloudnet/node/api/v1/session-telemetry/report
```

mgr 失败不会阻塞数据面；没有配置 `sessionTelemetryDB` 或 `stateDir` 时
mgr 返回 503，页面保留已有内容并显示错误。

## 查询 API

```text
POST /cloudnet/mgr/api/v1/sessions/list
{"request_id":"q1","time":1766000000000,"data":{"q":"","limit":"10","node":"201","protocol":"tcp","since":"1766000000","until":"1766000100"}}
```

- 按 SessionID 合并 `in`/`out`，只返回已结束记录；一行对应一个会话。
- `limit` 默认 10，最大 200；`q` 匹配 SessionID 前缀或协议子串（不区分大小写）。
- 返回统一信封，`data` 形如 `{"timezone":"Asia/Shanghai","sessions":[...]}`，每项包含
  `in_present` / `out_present`、方向各自包量/字节、路径、入口/目标节点、
  服务/端口、远端地址等。

```text
POST /cloudnet/mgr/api/v1/sessions/get
{"request_id":"q2","time":1766000000000,"data":{"session_id":"9001"}}
```

- 返回统一信封，`data` 为 `{"session": {...}, "records": [...]}`，`records` 是按方向拆开的
  完整记录（含 `samples` 和延迟直方图/分位值）。缺失的方向不会出现在
  `records` 中，页面必须显示“缺失方向”。

## 节点会话统计

`POST /cloudnet/mgr/api/v1/sessions/nodes`（`data:{"tz":"Asia/Shanghai","day":"2026-12-20","hour":12}`）只统计已完成
会话并按 SessionID 去重（优先入向记录），用方向记录里的：

- `gateway_node_id`：产生一次（入口网关）
- `target_node_id`：处理一次（目标 embed）

不再使用路径首尾节点，因此同一会话的 `in`/`out` 不会被当成两个会话。节点
标签取注册表 `NodeRegistration.ID`（按 index 匹配），未注册时回退数字 ID。
时间窗口按请求时区解释，`[since, until)` 半开区间；非法或缺少节点角色的
记录跳过。顶部日期/小时筛选同时刷新桶表和该图表，节点下拉只影响桶表；
逐会话记录列表/详情由“会话记录”的查询/刷新按钮独立控制。
