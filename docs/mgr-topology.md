# mgr 拓扑页

mgr 自带一个只读拓扑页，数据来自节点通过控制面上报、mgr 汇总在控制面中的有向边：

```text
/cloudnet/topology/matrix/{from}/{to}
```

边挂在 `TTL = 3 × 探测间隔` 的租约上。节点正常退出时 `Revoke`，进程崩溃后
由 mgr 的 TTL/在线 presence 清理，所以页面不需要仅靠“最后更新时间”猜测节点是否还活着。

## 页面

| 地址 | 用途 |
|---|---|
| `http://<mgr>:8443/` | 概况：KPI、节点状态图表、今日流量图表、今日会话统计与最近会话 |
| `http://<mgr>:8443/config` | 配置与管理：Join Token、吊销证书、配置写入 |
| `http://<mgr>:8443/nodes` | 节点：状态与优雅下线 |
| `http://<mgr>:8443/traffic` | 流量：7×24 小时热力图、5 分钟桶、流向矩阵、节点流量柱图与节点明细 |
| `http://<mgr>:8443/sessions` | 会话：网关 5 分钟桶统计、节点会话柱图（产生/处理）与逐会话详情 |
| `http://<mgr>:8443/topology` | 拓扑页：分层拓扑图 + 边明细 + Markdown 源码 |
| `http://<mgr>:8443/topology?fullscreen=1` | 大屏模式，隐藏导航和明细，适合轮播/投屏 |

拓扑页每 5 秒自动刷新。图中固定从左到右为三列：
`embed-服务` → `proxy` → `embed-网关`，mgr 与没有 externalTraffic 的普通 embed
不显示；只画跨角色链路，同层链路（如 proxy↔proxy）不画线，避免全连接
把图打乱。节点角色由注册记录中的
`service[].effective mode` 决定：`listen`（或省略 mode）进入“embed-网关”，
只有 `capability` 进入“embed-服务”；同时具备两种服务时只显示在“embed-网关”，
并带“服务·网关”双标记。`internalTraffic` 不参与角色判断。

点击某个节点时，跨层邻接边继续保留；同层连接不再画线，而是改成节点下方的
“同层邻居”小框，每行一个邻居，两个数字分别是“本节点→邻居 / 邻居→本节点”，
再点邻居小框可以切换选中。这样同列 proxy 再多也不会把线挤成一束。

按“节点对”过滤时，只要一个方向成功，这一对就保留；失败方向不画数字。
两个方向都失败或尚未建链的节点对不画。
`100% 丢包` 表示该方向在统计窗口内探测包全部丢失，不是另一条物理链路；
这是探测结果，页面不显示这种方向的数字或行。控制面和 API 仍保留原始失败
方向，便于排查。

右侧明细表也只列跨层方向；同层数据只用于点击节点后的邻居小框，不再单独
展开成表格行。From/To 统一显示 `{type}-{id}`（如 `网关-1`、`proxy-100`、
`embed-200`），不再同时显示编号和名称两列。类型优先取节点注册记录，缺少注册
记录时按 ID 区间推断。

图里每对节点只画一条中性色实线，不加箭头。两个方向的 RTT 数字分别贴在
各自源节点一侧的线上，颜色跟随来源节点（embed 黄、proxy 蓝），单位统一为
ms，不在每个数字后重复。

proxy 使用同一蓝色系：每个 ID 映射到一个稳定的蓝色深浅，节点边框、
线标签和右侧表格的 From 色块使用同一个颜色，proxy 数量多时仍能按 ID 区分。

点击节点会只保留该节点的跨层邻接边和标签，同层邻居进入小框；再点该节点或
空白处恢复默认视图。也可以直接用 `?node=1` 打开时选中节点，方便分享定位。

点击拓扑节点只保留图内高亮和同层邻居小框，不再展开节点流量面板。节点流量
面板已迁到 `/cloudnet/mgr/traffic` 页面：在流量页点击节点柱或选择节点后，左侧显示流入
该节点的邻居，右侧显示从该节点流出的邻居，连线和箭头表示方向，宽度表示
字节数。它按节点本地的流量桶聚合，不把入站和出站拼成端到端守恒量；默认
显示最近 1 小时，可切换最近 5 分钟、当前小时或当天。窗口按浏览器/页面选择
的时区计算，桶仍然是节点每 5 分钟 flush 的节点本地上/下游流量。每侧最多
画出流量最大的 8 个邻居，其余行数会明确提示；没有数据时显示空态。

拓扑图标题右侧会显示“图中 N 条”，N 是当前可见的有向边数；顶部摘要里的
“共 N 条”始终是 API 返回的全部边数。

页面的线条和颜色是自定义 SVG 画的。下载/复制的 Mermaid Markdown 仍按有向边
逐条输出，保留方向信息；Mermaid 不支持同一条边两端分别着色。

页面使用内置的 `topology.js`（`internal/mgr/assets/`）做固定分层 SVG 布局，
不依赖外网 CDN，也不依赖 Mermaid 的自动布局。Mermaid 只用于下载的 Markdown。

## API

### `POST /cloudnet/mgr/api/v1/topology/get`

请求体是统一 JSON 信封（`data` 为空对象）：`{"request_id":"topo-1","time":1765620000000,"data":{}}`。响应外层也是统一信封，`data` 示例：

```json
{
  "version": 1,
  "generated_at": "2026-12-13T02:52:35Z",
  "nodes": [
    {"id": "网关-1", "index": 1, "type": "网关"}
  ],
  "edges": [
    {
      "from": 1,
      "to": 100,
      "rtt_ms": 1.03,
      "loss": 0,
      "jitter": 0,
      "cost": 0,
      "updated": 1797130357431705000
    }
  ],
  "markdown": "%% CloudNet topology\ngraph LR\n..."
}
```

JSON 的 `edges` 包含全部方向（含 100% 丢包的诊断数据）；`markdown` 只输出
有成功方向的数据，不包含 100% 丢包的边。

### `POST /cloudnet/mgr/api/v1/topology/markdown`

同样使用统一 JSON 信封，响应 `data.markdown` 是 Mermaid 源码字符串，适合：

- `curl` 定时保存成 `.md`；
- 交给支持 Mermaid 的 Markdown 渲染器；
- 轮播系统读取后重新渲染。

```bash
curl -fsS -X POST http://127.0.0.1:8443/cloudnet/mgr/api/v1/topology/markdown \
  -H "Authorization: Bearer $CLOUDNET_ADMIN_TOKEN" \
  -H "Content-Type: application/json" \
  -d '{"request_id":"topo-1","time":1765620000000,"data":{}}'

```

生成的格式是：

```mermaid
graph LR
  subgraph g_service["embed-服务"]
    direction TB
    n201["201"]
  end
  subgraph g_proxy["proxy"]
    direction TB
    n300["300"]
  end
  subgraph g_gateway["embed-网关"]
    direction TB
    n200["200"]
  end
  g_service ~~~ g_proxy
  g_proxy ~~~ g_gateway
  n200 -->|0.71ms| n300
  n300 -->|0.37ms| n200
  n300 -->|1.03ms| n201
  n201 -->|0.86ms| n300
  linkStyle 0 stroke:#d97706,color:#d97706,stroke-width:1.8px;
  linkStyle 1 stroke:#1a73e8,color:#1a73e8,stroke-width:1.8px;
  linkStyle 2 stroke:#1a73e8,color:#1a73e8,stroke-width:1.8px;
  linkStyle 3 stroke:#d97706,color:#d97706,stroke-width:1.8px;
  classDef proxy fill:#e8f0fe,stroke:#1a73e8;
  classDef embed fill:#fef7e0,stroke:#f9ab00;
  classDef gateway stroke-width:2.8px;
  classDef service stroke-dasharray:4 3;
  class n200 embed;
  class n200 gateway;
  class n200 service;
  class n201 embed;
  class n201 service;
  class n300 proxy;
```

分组顺序为 `service`（embed-服务）、`proxy`、`gateway`（embed-网关），空组不输出。`g_* ~~~ g_*`
是不可见连线，只约束 Mermaid 的层顺序，不会在图上画箭头。Mermaid 的自动布局
在双向边成环时可能调整分组位置；页面本身使用固定坐标，不受这个影响。

embed 通过控制面向 mgr 注册（未配置 `Name` 时为 `embed-<SelfNodeID>`）；节点在线状态由 mgr 的 Redis presence 决定，拓扑只显示在线节点。mgr 会把注册节点和只有链路数据的合成节点合并，避免重复显示；但只有边、没有注册角色的节点无法判断角色，不会显示在拓扑中。
节点 ID 区间为 embed 1–299、proxy 300–399、mgr 400–499。注册节点的 embed 类型表示“提供服务的节点”，`service[]` 中 `listen` 模式表示同时具备网关能力；节点可同时显示“服务·网关”。

## 认证与暴露面

拓扑页面和读接口需要 mgr 登录；admin/operator/viewer 均可读。写操作（节点、配置、吊销、Join Token）需要 admin。命令行/自动化可继续使用 `Authorization: Bearer <adminToken>`（等价 admin）。

拓扑页会暴露节点 ID、类型和链路指标。生产环境应把 mgr 的 HTTP(S) 监听放在
内网或反向代理认证之后，不要直接暴露到公网。

## `POST /cloudnet/mgr/api/v1/traffic/flow`

流量页使用本接口绘制节点中心流量面板；拓扑页不再调用它。查询某个节点的
本地入/出流量邻居：

```bash
curl -fsS -X POST http://127.0.0.1:8443/cloudnet/mgr/api/v1/traffic/flow \
  -H "Authorization: Bearer $CLOUDNET_ADMIN_TOKEN" \
  -H "Content-Type: application/json" \
  -d '{"request_id":"flow-1","time":1765620000000,"data":{"node":"300","window":"1h","timezone":"Asia/Shanghai"}}'
```

`data` 参数：`node` 必填，节点 ID；`window` 可选 `5m`、`1h`（默认）、`hour`、`day`；
`timezone` 可选 IANA 时区，缺省沿用 cookie/默认 `Asia/Shanghai`。返回 `data` 的 `in` 只
聚合 `traffic/{node}/.../in/{from}/{node}`，`out` 只聚合
`traffic/{node}/.../out/{node}/{to}`，并按字节数从大到小排列；`from`/`to`
行不会重复出现在同一个节点视图里。`in_bytes`/`out_bytes` 是两个方向的
节点本地总计，不是端到端总流量。
