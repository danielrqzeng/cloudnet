# Embed 业务能力发现与节点间调用

## 边界

- **网络能力**：`externalTraffic` / `internalTraffic` 描述端口、协议、`mode`、网关监听与出口访问，解决“数据怎么进出”。
- **业务能力**：embed 自己定义的业务标签（如 `tts`、`asr`、`sip`）和说明，解决“谁能做什么”。CloudNet 不维护业务能力枚举，也不解释标签。
- `tags` 只用于节点目录发现，不参与路由、过滤或准入。

## 节点目录

embed 在 `embed.Config` 中声明 `Description`、`Tags`、`Region`：

```go
node, err := embed.New(embed.Config{
    SelfNodeID:   12,
    Name:         "tts-hkg-1",
    Description:  "TTS service",
    Region:       "hkg",
    Tags:         []string{"tts", "asr"},
    ManagerURL:   "https://mgr.example:8443",
    ControlTokenFile: "/var/lib/cloudnet/control-token",
    NodeIDFile:   "/var/lib/cloudnet/node-id",
    // ProxyIngress 仅在独立运行 / manager 不可用时作为回退；
    // 配置 ManagerURL 后会从 sync 下发的在线 proxy 列表自动连接。
})
```

- 节点的实时注册（包括 `Description`、`Tags`、`Region`、地址和能力）由节点每次 sync 写入 mgr Redis 在线目录，TTL 45 秒；离线后从目录和 `GetEmbedList` 消失。mgr SQLite 只保留身份/token/证书等持久记录。
- `Description`：去除首尾空白，最长 256 个 Unicode code point。
- `Tags`：最多 32 项、每项 64 个 code point、非空且不重复；trim 后排序形成规范值。
- `Region`：可选地域字符串；只用于展示和调用方筛选。
- mgr 节点页展示名称、描述、地域、业务标签以及在线/注册状态；这些字段不改变路由。

## 发现：`GetEmbedList`

```go
list, err := node.GetEmbedList(ctx)
for _, e := range list.Embeds {
    if e.Online && e.Region == "hkg" && hasTag(e.Tags, "tts") {
        // 调用方自行选择目标
        conn, err := node.DialNode(ctx, e.NodeID)
        ...
    }
}
```

返回 `embed.EmbedList`（`internal/model.EmbedList` 的公开别名）：

| 字段 | 含义 |
| --- | --- |
| `embeds[]` | 当前在线的 embed（Redis 在线目录；离线节点不返回） |
| `embeds[].node_id` | mgr 分配的节点 ID |
| `embeds[].name` | 注册名称 |
| `embeds[].description` | 节点说明 |
| `embeds[].region` | 地域 |
| `embeds[].online` | presence 中是否在线 |
| `embeds[].tags` | 业务标签（规范形式） |
| `topology.version` | 在线拓扑快照版本 |
| `topology.nodes[]` | 在线节点：`node_id`、`name`、`type`、`region` |
| `topology.edges[]` | 在线有向边：`from`、`to`、`rtt_ms`、`loss`、`jitter`、`cost`、`updated` |

HTTP 接口（均为 JSON 信封，`POST`）：

- 节点：`POST /cloudnet/node/api/v1/embeds/list`（节点自己的控制 token）
- 管理面：`POST /cloudnet/mgr/api/v1/embeds/list`（已登录会话或 admin token）

`GetEmbedList` 不返回代理/管理节点、IP 地址、`internalTraffic`/`externalTraffic`、端口、mgr 内部 URL 或任何网关配置。控制面不可用时返回错误；不会自动选择目标或自动重试到其他节点。

## 首跳 proxy 自动发现

配置 `ManagerURL`、`ControlToken` 和 `NodeIDFile` 的 embed 不需要手工填写 `ProxyIngress`：
节点 sync 会同时获取 manager 下发的在线 proxy 注册信息（`Inner` 地址和 `Access` 能力），
自动选择一个可达的 proxy 建立 EdgeLink。`Listen`、`Dial`、`DialPacket`、`DialSession`
都使用同一份候选列表；`ProxyTransport` 非空时只尝试对应协议。`ProxyIngress` /
`ProxyIngresses` 仍可用于独立运行或 manager 不可用时的本地回退；没有可用候选时返回明确错误。

## 调用：`ListenNode` / `DialNode`

```go
// 目标 embed：只接受其他 embed 通过 DialNode 建立的不透明字节流。
ln, err := target.ListenNode()
defer ln.Close()
conn, err := ln.Accept()
...

// 调用方：只提供目标 node ID，不传端口、service 或协议。
ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
defer cancel()
conn, err := caller.DialNode(ctx, e.NodeID)
```

- `ListenNode()` 返回 `net.Listener`，`Accept` 返回 `net.Conn`，其也实现 `SourceNodeID() uint32`。它是进程内逻辑监听器，不绑定端口、不需要 `externalTraffic`、不创建网关租约；每个 `Node` 同时只能有一个活动节点监听器。
- `DialNode(ctx, targetNodeID)` 校验目标是其他 embed（1–299）且当前存在可用 EdgeLink，只发送目标节点 ID；成功返回可读写 `net.Conn`。它不打开业务端口，也不建立外部连接。
- 目标 `Accept` 排队的逻辑连接由 EdgeLink 上的 `FlagNodeCall` 承载；目标尚未 `ListenNode`、已离线、被 drain、路由不可达或排队已满时，调用方收到错误/EOF，不会退回其他目标。
- CloudNet 不解析载荷、不做业务协议转换。两个 embed 自行约定消息格式；业务能力匹配由调用方依据 `Tags` 等目录信息完成。

## 节点 ID 分配

`cloudnet-mgr join --type embed --index 0`（省略 `--index` 同样为 0）不要求预先给出节点编号：

- mgr 在 SQLite 事务内分配 1–299 范围内最小的未占用 ID，并把 ID 写入 join 响应的 `node_index`。
- join 客户端把结果写入状态目录的 `node-id`（0600）；SDK 在 `SelfNodeID` 为零时读取 `NodeIDFile`（默认与 `control-token` 同目录的 `node-id`）。
- 同名同类型节点重新 join 复用已有 ID；显式指定已占用 ID、跨类型复用名称/ID 会失败。join token 在同一事务内消费，失败不消耗 token。

## 与网络能力的关系

`ListenNode`/`DialNode` 是 embed 间业务字节流，不替代 `Listen`/`DialVia` 等网关 API；后者继续用于网外端口和金丝雀出口。一个 embed 可以同时是网关、服务能力声明者和业务节点监听者。
