# mgr 运维：优雅下线与流量

mgr 提供两个运维能力：节点优雅下线、按 5 分钟桶查看流量。两者都只读写 etcd，不进入数据面。

## 登录与权限

浏览器登录 `/login`，会话保存在 HttpOnly cookie 中，有效期 12 小时。账号在 `configs/mgr.yaml` 的 `mgrAccounts` 配置；未配置时使用内置账号：

| 账号 | 初始密码 | 角色 |
|---|---|---|
| `admin` | `admin123` | admin |
| `operator` | `operator123` | operator |
| `viewer` | `viewer123` | viewer |

生产环境必须用 `mgrAccounts` 覆盖密码，或设置 `disableDefaultAccounts: true` 强制配置账号。密码只保存 bcrypt hash。

权限：

- `viewer`：读取节点、拓扑、流量、会话；
- `operator`：在 viewer 基础上执行节点 drain/undrain；
- `admin`：在 operator 基础上管理节点、join token、配置、吊销。

`adminToken` 仍可用于命令行和自动化，等价于 admin。节点面的 `/api/v1/join`、`/renew`、`/crl` 和 `/session-batches` 保持原有协议，不使用 mgr 登录 cookie。

## 优雅下线

管理页的“下线”按钮调用：

```text
POST /api/v1/nodes/{id-or-index}/drain
Cookie: cloudnet_mgr_session=<session>   # admin 或 operator
Content-Type: application/json

{"grace_seconds": 300}
```

`grace_seconds` 记为 `N`，范围 30–86400 秒，默认 300。`adminToken`（`Authorization: Bearer ...`）也可用于自动化。mgr 写入：

```text
/cloudnet/drain/{index} = {"version":1,"node_id":...,"started_at":...,"grace_seconds":N,"close_at":...,"exit_at":...}
```

### 时间语义

- 写入后立即进入 draining：proxy 不再把该节点作为下一跳，endpoint 不再接受新的 `LISTEN`/`CONNECT`，也不再接受新的外部 TCP 连接/UDP 首包；已建立的会话继续。
- 到 `N`：proxy 关闭本节点监听器和全部链路；endpoint 关闭 mesh 监听器、所有已接受的 mesh 会话和外部租约。
- 到 `2N`：节点进程自动退出（`Run` 返回 nil），退出前删除 `/cloudnet/drain/{index}`，避免重启后继续处于下线状态。
- 在 `N` 之前调用 `DELETE /api/v1/nodes/{id-or-index}/drain` 可取消；已经到 `N` 并关闭监听器后不能原地恢复，需要重启进程。

`GET /api/v1/nodes` 同时返回 `drains`，管理页据此显示 `draining` 徽标和本次 `N`。

### 各角色

- **proxy**：从本地最快路径中排除 draining 节点；到点关闭监听器和链路。
- **endpoint**：拒绝新的 `LISTEN`/`CONNECT`（错误码 `draining`）；到点关闭 mesh 会话与外部租约。embed 收到 `draining` 后应换节点。
- **embed**：无进程内 drain 状态；由 mgr/etcd 的 endpoint 状态和 `draining` 错误驱动。
- **mgr 自身**：不参与数据面，管理页不提供自身下线按钮。

## 流量桶

每个 proxy/endpoint 进程内有一个 `trafficstats.Collector`，每 5 分钟 flush 一次：

```text
/cloudnet/traffic/{node}/{bucket}/{direction}/{from}/{to}
{"packets":N,"bytes":M}
```

- `bucket` 是 Unix 秒向下取整到 300 秒，例如 `1765620000` 表示 10:00–10:05。
- 方向是节点本地视角：
  - `in`：`from -> node`，即从上游节点进入本节点；
  - `out`：`node -> to`，即本节点发往下游。
- `from`/`to` 必须是直接邻居：endpoint 通过 EdgeLink 连到哪个 proxy，就记录那个 proxy，**不记录 lease 的 embed owner**；embed 与 endpoint 之间即使没有直接链路，也不会出现 `embed -> endpoint` 的本地流量。
- proxy 只在业务流（`OPEN` 会话）上计数，探测/控制帧不计入流量桶。
- 因此同一条链路在两端各有一条记录；mgr 不做端到端去重。
- 字节为 TCP/WS/QUIC 流上实际搬运的 payload；包数为 I/O 次数近似值，不是链路层报文数。
- 页面按所选 IANA 时区（默认 `Asia/Shanghai`）日期/小时聚合；一天的
  `hours[24]` 是各小时入/出总和，`buckets` 可选小时下钻。

### API

```text
GET /api/v1/traffic?day=2026-12-13
GET /api/v1/traffic?day=2026-12-13&hour=10
```

返回：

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

## endpoint 5 分钟会话统计

会话统计由**终端 endpoint**写入 etcd，proxy 和 embed 不写这些 key；旧的入口
proxy 会话摘要和 `/api/v1/session-batches` 仍保留为兼容诊断路径，不进入新统计。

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
- key 不带 etcd TTL；进程崩溃可能丢失当次内存桶。一个 endpoint 只写自己的
  `nodeID` 下的统计。

查询接口：

```text
GET /api/v1/stat?day=2026-12-14
GET /api/v1/stat?day=2026-12-14&hour=23
GET /api/v1/stat?from=2026-12-14T23:00:00%2B08:00&to=2026-12-15T00:00:00%2B08:00
```

可带 `node` 和 `type=session|self|external` 过滤；返回 `rows` 的 `node_label` 为
`endpoint-<id>`，`time` 按请求时区显示。

## 页面

- 左侧固定导航进入六个页面：`/` 概况、`/config` 配置与管理、`/nodes` 节点与优雅下线、`/topology` 拓扑、`/traffic` 流量、`/sessions` 会话。窄屏时导航折叠到顶部，页面内容使用内部横向滚动，不产生整页横向溢出。
- `/`：只做概况，显示节点/链路/会话 KPI、按类型的节点汇总和最近 5 条会话；不承载配置表单或全量表格。
- `/config`：固定三个集群配置字段，以及签发 Join Token、吊销证书；仅 admin 可操作。
- `/nodes`：节点状态、优雅下线/取消；表格窄屏可横向滚动。
- `/traffic`：最近 7 天按小时的 7×24 热力图，可切换总量/入站/出站；点击小时看 12 个 5 分钟桶，点击桶看节点与邻居明细。时间按所选 IANA 时区（默认 `Asia/Shanghai`）。
- `/topology`：实时拓扑，保留点击节点高亮相关边和节点流量视图；Markdown 折叠在侧栏。
- `/sessions`：读取 `/api/v1/stat` 显示 endpoint 的 5 分钟桶（创建/关闭、自生/网外
  包数/字节），可按天、小时、节点、统计类型筛选；旧逐会话列表不再被页面加载。

页面和读接口需要 mgr 登录（admin/operator/viewer 都可读）；drain/undrain 需要 operator 或 admin；配置、节点管理、Join Token、吊销需要 admin。命令行/自动化使用 `Authorization: Bearer <adminToken>`，等价于 admin。
