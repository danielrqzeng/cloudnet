# 单 mgr 部署 Runbook

当前推荐部署模式：**一个 mgr + Redis + 多 proxy/embed 网关**。节点不再直连 etcd，也不需要把任何中心数据库暴露到公网。

- **mgr**：管理面与权威数据面（SQLite）——节点、证书、配置、下线命令、流量/会话统计；
- **Redis**：只给 mgr 使用的临时状态（presence、拓扑边、唤醒通知、路由缓存），断线后可重建；
- **proxy / embed**：各自默认只带自己的节点证书和控制 token，通过 mgr HTTPS 或云网同步控制面；节点本地 SQLite 保存待上传统计数据。

单 mgr 仍是管理面单点，但**不影响已建立的数据面**：mgr 或 Redis 临时不可用时，overlay 转发与探测继续；节点继续用本地缓存/探测数据；管理页、新的 join、证书续期和命令确认会暂停，恢复后继续。数据面不依赖 Redis。

---

## 1. 目录与用户

```bash
sudo useradd --system --home /var/lib/cloudnet --shell /usr/sbin/nologin cloudnet
sudo mkdir -p /var/lib/cloudnet/{mgr,node} /etc/cloudnet
sudo chown -R cloudnet:cloudnet /var/lib/cloudnet /etc/cloudnet
```

- `/var/lib/cloudnet/mgr`：CA、mgr `control.db`、逐会话 telemetry.db；
- `/var/lib/cloudnet/node`：节点证书、控制 token、节点 `node-state.db`；
- `/etc/cloudnet`：进程配置。

---

## 2. 安装

```bash
make build
sudo install -m 0755 bin/cloudnet-mgr /usr/local/bin/cloudnet-mgr
sudo install -m 0755 bin/cloudnet-proxy /usr/local/bin/cloudnet-proxy
sudo install -m 0644 deploy/systemd/cloudnet-mgr.service /etc/systemd/system/
sudo install -m 0644 configs/mgr.yaml /etc/cloudnet/mgr.yaml
sudo install -m 0644 configs/proxy.yaml /etc/cloudnet/proxy.yaml
```

---

## 3. Redis（mgr 专用，必填地址）

mgr 使用 Redis 保存 presence、拓扑边和排队控制状态；权威记录和统计在 mgr SQLite。只让 mgr 访问即可，推荐本机回环或仅内网可达：

```bash
redis-server --bind 127.0.0.1 --port 6379
```

`mgr.yaml`：

```yaml
redisAddr: "127.0.0.1:6379"
redisPassword: ""
redisDB: 0
redisTLS: false
```

`redisAddr` 是控制面的必填配置；Redis 已配置但暂时不可用时 mgr 仍启动 HTTP/SQLite，`/cloudnet/system/readyz` 报告降级，节点同步返回 503 并使用缓存。不要把 Redis 暴露到公网。节点不需要也不应该收到 Redis 地址或密码。

---

## 4. mgr

### 4.1 生成 mgr HTTPS 证书

mgr 的 HTTPS 证书需要客户端信任。内网可以用自己的 CA：

```bash
cloudnet-mgr pki --dir /etc/cloudnet --nodes mgr \
  --san mgr.internal --ip 127.0.0.1
# 产出 ca.pem / mgr.pem / mgr-key.pem
```

- `mgr.pem` / `mgr-key.pem` 作为 mgr 的 HTTPS 证书；
- `ca.pem` 分发给 join/ctl 客户端做 HTTPS 校验；
- 节点证书 CA 由 mgr 自己生成在 `stateDir`，这两组 CA 可以不同。

### 4.2 启动

```bash
cloudnet-mgr --config /etc/cloudnet/mgr.yaml
```

关键配置：

```yaml
stateDir: "/var/lib/cloudnet/mgr"
joinSecret: "replace-me"
controlDB: "/var/lib/cloudnet/mgr/control.db" # 默认 stateDir/control.db
redisAddr: "127.0.0.1:6379"
controlURL: "https://mgr.internal:8443" # 下发节点使用的管理面地址
controlIntervalSecond: 10
```

- `control.db` 保存节点身份记录（名称/ID/类型、控制 token、证书序列号）、join token、动态配置版本、控制命令（含 drain/undrain 与 ack）、流量/会话统计（包括 outbox 上传）；这些是权威持久数据。Redis 只保存可重建的在线节点目录、presence 和拓扑边，TTL 45 秒；备份 SQLite 和 CA 即可恢复 mgr 控制面；
- `meshProxyAddress`/`meshCert` 等可选：mgr 通过云网给节点发“尽快同步”的提示，提示不是可靠通道；没有它节点仍按 `controlIntervalSecond` 轮询；
- mgr 挂掉时数据面继续；恢复后节点自动追上最新配置/命令。

### 4.3 签发第一个 Join Token

```bash
cloudnet-mgr ctl --mgr https://127.0.0.1:8443 --token "$CLOUDNET_ADMIN_TOKEN" \
  issue-token proxy-1 --ttl 3600
```

或在 `mgr.yaml` 中设置：

```yaml
issueTokenFor: "proxy-1"
```

---

## 5. 节点 join

```bash
cloudnet-mgr join \
  --mgr https://mgr.internal:8443 \
  --mgr-ca /etc/cloudnet/ca.pem \
  --token "$CLOUDNET_JOIN_TOKEN" \
  --node-id proxy-1 \
  --index 300 \
  --external 10.0.0.11:4433 \
  --state-dir /var/lib/cloudnet/node
```

产出：

```text
ca.pem
node.pem
node-key.pem
control-url
control-token
control-interval
node-state.db
```

旧版的 `etcd-user` / `etcd-pass` 已不再生成。

---

## 6. 启动 proxy

```bash
cloudnet-proxy --config /etc/cloudnet/proxy.yaml
```

- `mgr` + `autoRenew`：证书到期前自动续；
- `controlTokenFile` 指向 join 产出的 `control-token`，`stateDB` 指向 `node-state.db`；
- proxy 通过 `internalTraffic` 启动网中监听，并只向 mgr 同步注册、矩阵、配置、流量桶和 outbox；
- proxy 之间不再依赖 etcd；节点发现使用 mgr 下发的节点快照。

---

## 7. 启动 embed 网关

embed 是 SDK，没有独立 YAML。`embed.Config` 设置 `ManagerURL`、`ControlTokenFile`、证书和 `StateDB`：

```go
node, _ := embed.New(embed.Config{
    SelfNodeID:       200,
    Name:             "embed-http-445",
    ManagerURL:       "https://mgr.internal:8443",
    ControlTokenFile: "/var/lib/cloudnet/node/control-token",
    StateDB:          "/var/lib/cloudnet/node/node-state.db",
    ExternalTraffic: []embed.ServiceCapability{{
        ID: "web-8445", Protocol: "tcp", Direction: "in",
        Ports: []embed.PortRange{{Start: 8445, End: 8445}}, Mode: embed.ServiceModeListen,
    }},
    // ProxyIngress 可省略：sync 会从 manager 获取在线 proxy 列表；
    // 仅在独立运行或 manager 不可用时配置为本地回退。
    TLSClient: clientTLS,
})
```

网关通过 `externalTraffic` 声明服务能力，`mode: listen` 的条目才会启动网关；`mode: capability` 只登记供其他 embed 选择/启用。HTTP、UDP、TCP 业务通过 `Listen`/`DialVia` 等控制请求按能力申请，不依赖独立 endpoint 进程。

控制链路恢复说明：

- embed 控制调用最多等待 5 秒；网关/代理无响应时会关闭该控制流并清除当前可疑 EdgeLink，下一次操作或续租会重建链路。
- listener 续租连续失败 3 次或收到 `lease_not_found` 时，embed 关闭本地 listener；应用重新 `Listen` 即可恢复。进程仍在但外部端口不监听时，先检查 EdgeLink、控制 token 和 lease 续租。

---

## 8. 验证

```bash
curl -k https://127.0.0.1:8443/cloudnet/system/healthz
curl -k https://127.0.0.1:8443/cloudnet/system/readyz
cloudnet-mgr ctl --mgr https://127.0.0.1:8443 --token "$ADMIN" nodes
```

数据面：启动 proxy 与 embed 网关后，使用 `curl`/应用连接 `externalTraffic` 声明的端口；在 mgr 页面确认：

- `/cloudnet/mgr/nodes`：节点页只展示当前在线的在线目录节点，以及服务/网关标签；离线节点保留在 SQLite 身份表中用于 join/吊销，但不出现在在线目录；
- `/cloudnet/mgr/topology`：只有在线节点的有向边；
- `/cloudnet/mgr/traffic`：节点级流量桶；
- `/cloudnet/mgr/sessions`：逐会话方向记录和统计。

---

## 9. 单 mgr 的边界

- **管理面单点**：mgr 挂掉不影响已建立的数据面，但新 join/续期/管理页不可用；恢复后节点自动重新同步；
- **Redis 非权威**：清空或重启 Redis 会暂时丢失在线节点目录、presence 和拓扑边；节点下一次 sync 会重新写入注册，探测边重新发布；SQLite 中的身份、token、证书序列号、join token、配置、命令和统计不受影响；
- **CA 只有一份**：必须备份 `stateDir` 里的 CA 私钥；
- **Join Token**：保存在 mgr SQLite，重启不丢；一次性使用后失效；
- **mgr HTTPS 证书**：需要单独轮转，不随节点证书自动续；
- **节点 token 与证书序列号绑定**：吊销节点当前 `cert_serial` 会同时停掉该节点控制 token 访问；续期会在同一事务里更新 `cert_serial`。

## 10. 备份

```bash
# CA（最重要）
tar czf cloudnet-ca-$(date +%F).tgz -C /var/lib/cloudnet/mgr ca.pem ca-key.pem

# 控制面权威数据（节点身份、token/证书序列号、join token、配置、命令、统计）
sqlite3 /var/lib/cloudnet/mgr/control.db ".backup '/var/backups/control-$(date +%F).db'"

# 逐会话 telemetry（可选）
cp /var/lib/cloudnet/mgr/telemetry.db /var/backups/telemetry-$(date +%F).db

# Redis 只是临时状态，无需备份
```

CA 私钥只应保存在 mgr 主机的受控目录。不要把控制 token、节点私钥或 Redis 密码放进公开仓库或聊天记录。
