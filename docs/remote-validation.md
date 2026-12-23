# 跨机验证

早期版本的静态 `peer`、`ingress`、`网关Socket` 已删除，proxy 只通过 mgr 控制面
发现对端和接入点，数据面统一走对方 `internalTraffic` 的监听。因此本文原来的
“Mac proxy 静态连云端 proxy + 本机 ingress” 步骤不再适用。

请按以下文档部署：

- [配置说明](configuration.md)：`cloudnet.externalTraffic` 描述入口/出口能力，
  `cloudnet.internalTraffic` 既声明又启动监听；
- [单 mgr 部署](deploy-single-mgr.md)：mgr、Redis、proxy、网关的启动顺序；
- [EdgeLink 路由](edge-routing.md)：网关/embed 如何通过控制面找到 proxy。

跨机验证时确认：

1. 两端使用同一 CA，各节点持有自己的证书和私钥；
2. 安全组/防火墙放行 `internalTraffic` 中声明的 TCP/QUIC/WS 端口；
3. 客户端或 embed 从控制面同步的 `access` 记录拿到候选地址后直连 proxy；
4. proxy 之间根据控制面节点快照自动建链，不再需要 `peer` 配置。
