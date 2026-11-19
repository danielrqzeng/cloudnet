# 单 mgr 部署 Runbook

当前推荐部署模式：**一个 mgr + 一个 etcd（可选但推荐）+ 多 proxy/endpoint**。

单 mgr 是管理面单点，但**不影响已建立的数据面**：mgr 挂了，overlay 转发、探测、矩阵分发仍继续；只是新的 join、证书续期、管理 API 暂时不可用。

---

## 1. 目录与用户

```bash
sudo useradd --system --home /var/lib/cloudnet --shell /usr/sbin/nologin cloudnet
sudo mkdir -p /var/lib/cloudnet/{mgr,node} /etc/cloudnet
sudo chown -R cloudnet:cloudnet /var/lib/cloudnet /etc/cloudnet
```

- `/var/lib/cloudnet/mgr`：CA 与 mgr 状态；
- `/var/lib/cloudnet/node`：节点证书与 etcd 凭据；
- `/etc/cloudnet`：环境文件。

---

## 2. 安装

```bash
make build
sudo install -m 0755 bin/cloudnet-mgr /usr/local/bin/cloudnet-mgr
sudo install -m 0755 bin/cloudnet-proxy /usr/local/bin/cloudnet-proxy
sudo install -m 0755 bin/cloudnet-endpoint /usr/local/bin/cloudnet-endpoint
sudo install -m 0644 deploy/systemd/cloudnet-mgr.service /etc/systemd/system/
```

---

## 3. etcd（推荐）

单 mgr 也可以不用 etcd，但用了之后才有：

- 节点自动发现；
- 矩阵分发；
- 共享一次性 Join Token；
- 配置中心。

最小单节点 etcd：

```bash
etcd --data-dir /var/lib/etcd \
     --listen-client-urls http://127.0.0.1:2379 \
     --advertise-client-urls http://127.0.0.1:2379
```

生产建议开 TLS 和 auth，命令见 [M4 文档](../superpowers/plans/2026-10-30-cloudnet-m4.md)。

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
- 注意这组文件是 **mgr HTTPS 的 CA**，节点证书 CA 由 mgr 自己生成在 `--state-dir` 里，两者可以不同。

### 4.2 启动

```bash
cloudnet-mgr \
  --listen 0.0.0.0:8443 \
  --tls-cert /etc/cloudnet/mgr.pem \
  --tls-key /etc/cloudnet/mgr-key.pem \
  --state-dir /var/lib/cloudnet/mgr \
  --session-db /var/lib/cloudnet/mgr/sessions.db \
  --session-key-file /var/lib/cloudnet/mgr/session-keys.json \
  --admin-token "$CLOUDNET_ADMIN_TOKEN" \
  --join-secret "$CLOUDNET_JOIN_SECRET" \
  --etcd 127.0.0.1:2379 \
  --etcd-user root --etcd-password "$ETCD_ROOT_PASSWORD" \
  --collector
```

- `--state-dir` 持久化 CA，重启不换 CA；
- `--join-secret` 固定；单 mgr 不固定也能跑，但重启后旧 token 失效；
- `--collector` 让 mgr 承担矩阵聚合；
- 不开 etcd 时去掉 `--etcd*` 和 `--collector`，节点发现/矩阵分发退化为静态配置。

### 4.3 签发第一个 Join Token

```bash
cloudnet-mgr ctl --mgr https://127.0.0.1:8443 --token "$CLOUDNET_ADMIN_TOKEN" \
  issue-token proxy-1 --ttl 3600
```

或启动时打印：

```bash
cloudnet-mgr ... --issue-token-for proxy-1
```

---

## 5. 节点 join

```bash
cloudnet-mgr join \
  --mgr https://mgr.internal:8443 \
  --mgr-ca /etc/cloudnet/ca.pem \
  --token "$CLOUDNET_JOIN_TOKEN" \
  --node-id proxy-1 \
  --index 1 \
  --external 10.0.0.11:4433 \
  --state-dir /var/lib/cloudnet/node
```

产出：

```text
ca.pem
node.pem
node-key.pem
etcd-user
etcd-pass
```

---

## 6. 启动 proxy

```bash
cloudnet-proxy \
  --node-id 1 --node-name proxy-1 \
  --listen 0.0.0.0:4433 \
  --ingress 127.0.0.1:17000 \
  --cert /var/lib/cloudnet/node/node.pem \
  --key /var/lib/cloudnet/node/node-key.pem \
  --ca /var/lib/cloudnet/node/ca.pem \
  --endpoint-socket /run/cloudnet/endpoint.sock \
  --etcd 127.0.0.1:2379 \
  --etcd-user "$(cat /var/lib/cloudnet/node/etcd-user)" \
  --etcd-password "$(cat /var/lib/cloudnet/node/etcd-pass)" \
  --mgr https://mgr.internal:8443 \
  --auto-renew
```

- `--mgr` + `--auto-renew`：证书到期前自动续；
- 没有 etcd 时去掉 `--etcd*`，用静态 `--peer` 建链。

---

## 7. 启动 endpoint

TCP：

```bash
cloudnet-endpoint \
  --listen 0.0.0.0:18080 \
  --forward-node 2 --forward-port 9000 \
  --proxy-ingress 127.0.0.1:17000 \
  --socket /run/cloudnet/endpoint.sock
```

HTTP L7：

```bash
cloudnet-endpoint \
  --http-listen 0.0.0.0:8080 \
  --http-route 'app.example.com/=2:8080' \
  --proxy-ingress 127.0.0.1:17000
```

UDP：

```bash
cloudnet-endpoint \
  --udp-listen 0.0.0.0:5353 \
  --forward-node 2 --forward-port 5353 \
  --proxy-ingress 127.0.0.1:17000
```

---

## 8. 验证

```bash
curl -k https://127.0.0.1:8443/healthz
curl -k https://127.0.0.1:8443/readyz
cloudnet-mgr ctl --mgr https://127.0.0.1:8443 --token "$ADMIN" nodes
cloudnet-mgr ctl ... topology
```

数据面：

```bash
# 通过 endpoint A 访问 endpoint B
nc 127.0.0.1 18080
```

---

## 9. 单 mgr 的边界

- **管理面单点**：mgr 挂掉不影响已建立的数据面，但新 join/续期/管理不可用；
- **CA 只有一份**：必须备份 `/var/lib/cloudnet/mgr/ca-key.pem`；
- **collector 单实例**：mgr 挂了矩阵停止刷新，现有矩阵仍可用；
- **Join Token**：etcd 模式重启不丢；纯内存模式重启后未使用的 token 失效；
- **mgr HTTPS 证书**：需要单独轮转，不跟节点证书一起自动续。

## 10. 备份

```bash
# CA（最重要）
tar czf cloudnet-ca-$(date +%F).tgz -C /var/lib/cloudnet/mgr ca.pem ca-key.pem

# 会话质量库（可选）
cp /var/lib/cloudnet/mgr/sessions.db /var/backups/sessions-$(date +%F).db

# etcd
etcdctl snapshot save /var/backups/etcd-$(date +%F).db
```

CA 私钥只应保存在 mgr 主机的受控目录，不要放到节点或 etcd 明文里。
