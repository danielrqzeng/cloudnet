# mgr 运维：优雅下线与流量

mgr 提供两个运维能力：节点优雅下线、按 5 分钟桶查看流量。mgr 在 SQLite/Redis 中保存权威状态，节点通过控制面接收命令并上传统计，mgr 不进入数据面。

## 登录与权限

浏览器登录 `/cloudnet/mgr/login`，会话保存在 HttpOnly cookie 中，有效期 12 小时。账号在 `configs/mgr.yaml` 的 `mgrAccounts` 中显式配置，留空启动失败：

```yaml
mgrAccounts:
  - username: "admin"
    password: "admin123"       # 示例账密，生产环境请修改；或使用 passwordHash（二选一）
    role: "admin"
  - username: "operator"
    password: "operator123"
    role: "operator"
  - username: "viewer"
    password: "viewer123"
    role: "viewer"
```

密码只保存 bcrypt hash；至少配置一个 admin；用户名唯一。

权限：

- `viewer`：读取节点、拓扑、流量、会话；
- `operator`：在 viewer 基础上执行节点 drain/undrain；
- `admin`：在 operator 基础上管理节点、join token、配置、吊销。

`adminToken` 仍可用于命令行和自动化，等价于 admin。节点面的 `/cloudnet/node/api/v1/{join,renew,crl,sync,stats,session-telemetry/report}` 不使用 mgr 登录 cookie（join/renew 使用各自引导凭据，CRL 公开，其余使用节点 API Key）。

## 优雅下线

管理页的“下线”按钮调用：

```text
POST /cloudnet/mgr/api/v1/nodes/drain
Cookie: cloudnet_mgr_session=<session>   # admin 或 operator
Content-Type: application/json

{"request_id":"drain-1","time":1765620000000,"data":{"node":"proxy-300","grace_seconds":300}}
```

`data.node` 接受节点名或数值 ID；`grace_seconds` 记为 `N`，范围 30–86400 秒，默认 300。`adminToken`（`Authorization: Bearer ...`）也可用于自动化。mgr 把下线状态写入控制面并给该节点排入一条 `drain` 命令；节点下一次同步（或 mesh 提示）后执行，命令确认后 mgr 标记完成。响应 `data` 中的状态字段：

```text
{"version":1,"node_id":...,"started_at":...,"grace_seconds":N,"close_at":...,"exit_at":...}
```

### 时间语义

- 写入后立即进入 draining：proxy 不再把该节点作为下一跳，网关不再接受新的 `LISTEN`/`CONNECT`，也不再接受新的外部 TCP 连接/UDP 首包；已建立的会话继续。
- 到 `N`：proxy 关闭本节点监听器和全部链路；网关关闭 mesh 监听器、所有已接受的 mesh 会话和外部租约。
- 到 `2N`：节点进程自动退出（`Run` 返回 nil）；mgr 可清理对应的下线状态，避免重启后继续处于下线状态。
- 在 `N` 之前调用 `POST /cloudnet/mgr/api/v1/nodes/undrain`（`data:{"node":"proxy-300"}`）可取消；已经到 `N` 并关闭监听器后不能原地恢复，需要重启进程。

`POST /cloudnet/mgr/api/v1/nodes/list`（`data:{}`）同时返回 `drains`（来自节点同步/控制面），管理页据此显示 `draining` 徽标和本次 `N`。查询单个节点下线状态用 `POST /cloudnet/mgr/api/v1/nodes/drain-status`（`data:{"node":"proxy-300"}`）。

### 各角色

- **proxy**：从本地最快路径中排除 draining 节点；到点关闭监听器和链路。
- **网关**：拒绝新的 `LISTEN`/`CONNECT`（错误码 `draining`）；到点关闭 mesh 会话与外部租约。embed 收到 `draining` 后应换节点。
- **embed**：网关通过控制面收到 drain 状态并执行关闭；普通服务 embed 通过 `draining` 错误和节点状态感知。
- **mgr 自身**：不参与数据面，管理页不提供自身下线按钮。

## 流量桶

每个 proxy/网关进程内有一个 `trafficstats.Collector`，每 5 分钟 flush 到节点 SQLite outbox，再随控制面上传 mgr；mgr 在 SQLite/Redis 中保存：

```text
{prefix}/traffic/{node}/{bucket}/{direction}/{from}/{to}
{"packets":N,"bytes":M}
```

- `bucket` 是 Unix 秒向下取整到 300 秒，例如 `1765620000` 表示 10:00–10:05。
- 方向是节点本地视角：
  - `in`：`from -> node`，即从上游节点进入本节点；
  - `out`：`node -> to`，即本节点发往下游。
- `from`/`to` 必须是直接邻居：网关通过 EdgeLink 连到哪个 proxy，就记录那个 proxy，**不记录 lease 的 embed owner**；embed 与 网关之间即使没有直接链路，也不会出现 `embed -> 网关` 的本地流量。
- proxy 只在业务流（`OPEN` 会话）上计数，探测/控制帧不计入流量桶。
- 因此同一条链路在两端各有一条记录；mgr 不做端到端去重。
- 字节为 TCP/WS/QUIC 流上实际搬运的 payload；包数为 I/O 次数近似值，不是链路层报文数。
- 页面按所选 IANA 时区（默认 `Asia/Shanghai`）日期/小时聚合；一天的
  `hours[24]` 是各小时入/出总和，`buckets` 可选小时下钻。

### API

```text
POST /cloudnet/mgr/api/v1/traffic/query
{"request_id":"t1","time":1765620000000,"data":{"day":"2026-12-13"}}

POST /cloudnet/mgr/api/v1/traffic/query
{"request_id":"t2","time":1765620000000,"data":{"day":"2026-12-13","hour":10,"timezone":"Asia/Shanghai"}}
```

返回的 `data`（响应外层仍为统一信封）：

```json
{
  "day": "2026-12-13",
  "hour": 10,
  "in_bytes": 123,
  "out_bytes": 456,
  "timezone": "Asia/Shanghai",
  "hours": [{"hour":0,"in_bytes":0,"out_bytes":0}],
  "buckets": [{"bucket":1765620000,"start":"...","direction":"in","node":100,"from":200,"to":100,"packets":2,"bytes":123}]
}
```

## 网关5 分钟会话统计

会话统计由**终端 网关/服务节点**生成并上传到 mgr，proxy 不写这些 key；旧的入口
proxy 会话摘要和旧批量会话接口已移除，不进入新统计。

```text
{prefix}/stat/{bucket}/{nodeID}/{type}
{"created":3,"closed":2}          # type=session
{"packets":12,"bytes":8192}       # type=self | external
```

- key 按会话创建时间归入 UTC 5 分钟桶；长会话后续流量和关闭仍回写创建桶。
- `session` 计会话创建/关闭次数；`self` 是 embed 产生并进入会话的字节；
  `external` 是外部网络产生并进入会话的字节。每个字节只归一类，不按上下行重复；
- `packets` 是成功转发的数据块（UDP 为数据报）数，`bytes` 不含 CloudNet/mTLS
  开销；建立失败的尝试不计数；
- 节点断网时统计先进入节点 SQLite outbox，恢复后上传；mgr 按保留策略清理历史。一个节点只写自己的 `nodeID` 下的统计。

查询接口：

```text
POST /cloudnet/mgr/api/v1/sessions/stat
{"request_id":"s1","time":1765620000000,"data":{"day":"2026-12-14"}}

POST /cloudnet/mgr/api/v1/sessions/stat
{"request_id":"s2","time":1765620000000,"data":{"day":"2026-12-14","hour":23}}

POST /cloudnet/mgr/api/v1/sessions/stat
{"request_id":"s3","time":1765620000000,"data":{"from":"2026-12-14T23:00:00+08:00","to":"2026-12-15T00:00:00+08:00"}}
```

`data` 可带 `node` 和 `type=session|self|external` 过滤；返回 `data.rows` 的 `node_label` 是
节点注册名（未注册回退数值 ID），`time` 按请求时区显示。

## 页面

- 左侧固定导航进入六个页面：`/cloudnet/mgr/` 概况、`/cloudnet/mgr/config` 配置与管理、`/cloudnet/mgr/nodes` 节点与优雅下线、`/cloudnet/mgr/topology` 拓扑、`/cloudnet/mgr/traffic` 流量、`/cloudnet/mgr/sessions` 会话。窄屏时导航折叠到顶部，页面内容使用内部横向滚动，不产生整页横向溢出。
- `/cloudnet/mgr/`：只做概况，显示节点/链路/会话/流量 KPI、节点状态图表、今日流量 24 小时图表、今日会话统计和最近 5 条会话；不承载配置表单或全量表格。
- `/cloudnet/mgr/config`：固定三个集群配置字段，以及签发 Join Token、吊销证书；仅 admin 可操作。
- `/cloudnet/mgr/nodes`：节点状态、优雅下线/取消；表格窄屏可横向滚动。
- `/cloudnet/mgr/traffic`：最近 7 天按小时的 7×24 热力图，可切换总量/入站/出站；默认选中当前时区日期与小时，点击小时看 12 个 5 分钟桶。选中桶同时更新节点流量面板、节点入站/出站字节和包数柱图（节点使用注册名，未注册回退数字 ID，零流量节点隐藏）、Top 8 有向流向矩阵和节点/邻居明细。流向矩阵可按字节或包量查看并按节点筛选，点击格子选中对应桶；节点流量面板支持 5 分钟/1 小时/当前小时/当天时间窗。时间按所选 IANA 时区（默认 `Asia/Shanghai`）。
- `/cloudnet/mgr/topology`：只显示 `embed-服务 → proxy → embed-网关` 三列，mgr 与没有 externalTraffic 的普通 embed 隐藏；点击节点只做图内高亮和同层邻居卡片，不再显示节点流量视图；Markdown 折叠在侧栏。
- `/cloudnet/mgr/sessions`：读取 `/cloudnet/mgr/api/v1/sessions/stat` 显示网关的 5 分钟桶（创建/关闭、自生/网外包数/字节），顶部日期/小时/节点筛选；同时显示基于已完成方向 telemetry 的节点会话柱图（产生=入口网关，处理=目标 embed）和独立的逐会话记录列表/详情。列表按 SessionID 合并 `in`/`out` 方向记录；详情显示产生信息、路径、服务/端口、两个方向的记录和 5 秒采样稳定性图，缺失方向/样本有明确提示。顶部筛选同时刷新桶表与节点柱图，节点下拉只影响桶表；逐会话记录的查询/刷新不改变顶部筛选或其他区域。

页面和读接口需要 mgr 登录（admin/operator/viewer 都可读）；drain/undrain 需要 operator 或 admin；配置、节点管理、Join Token、吊销需要 admin。命令行/自动化使用 `Authorization: Bearer <adminToken>`，等价于 admin。
