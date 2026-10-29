# CloudNet

跨云覆盖网络（应用层 mesh）：把分布在各云的节点连成一张网中网，业务以**服务名**互相访问，不关心 IP、云区域与 NAT。

当前状态：**v0.16 设计确认稿；M0 实现计划已就绪，尚未开始编码。**

## 文档

- [系统设计文档](docs/superpowers/specs/2026-10-21-cloudnet-design.md)
- [M0 实现计划](docs/superpowers/plans/2026-10-28-cloudnet-m0.md)
- [总体架构图](docs/diagrams/architecture.svg)（由 [生成脚本](docs/diagrams/gen_architecture.py) 产出）

## 设计要点

| 组件 | 角色 |
| --- | --- |
| etcd | 注册/配置的事实源，仅内网 |
| mgr | 控制面：入网、鉴权、拓扑聚合、配置下发、Web/API |
| proxy | 数据面：QUIC mesh、中继、探测、源路由 |
| endpoint | 接入面：TCP/UDP/HTTP 监听与转发 |
| embed | SDK：让应用按需申请端口、以服务名收发 |

三条核心判断：

1. 注册中心不暴露公网，mgr 是唯一入口；
2. 心跳与探测结果由 mgr 聚合，不写 etcd；
3. 拓扑快照 + 入口源路由，中间节点无状态转发。

## 目录

```text
docs/
├── diagrams/          # 架构图与生成脚本
└── superpowers/specs/ # 设计文档
```
