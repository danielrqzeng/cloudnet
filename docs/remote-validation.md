> **注意：** 当前模块启动只接受 `-config`。本文下面部分命令仍带有旧 flag，仅作为参数语义参考；实际启动请使用 [配置方式](configuration.md) 和 [configs](../configs) 中的 YAML。

# 本机 Mac + 云服务器验证

目标：验证这条真实链路：

```text
Mac 业务客户端
  → Mac endpoint
  → Mac proxy
  → 公网 TCP/TLS
  → 云服务器 proxy
  → 云服务器 endpoint
  → 云服务器 echo
```

这条路径不需要 mgr/etcd；先用静态证书把数据面跑通。

## 0. 前置

- 云服务器有公网 IP，记为 `CLOUD_IP`；
- 云安全组放行 **TCP 4433**（本验证用 TCP，避免 UDP 被拦截）；
- Mac 能出站访问 `CLOUD_IP:4433`；
- 两边使用同一份 `ca.pem`。

## 1. 在 Mac 上构建和生成证书

```bash
cd /path/to/cloudnet
make build

mkdir -p remote-certs
./bin/cloudnet-mgr pki --dir ./remote-certs --nodes proxy-1,proxy-2
```

产出：

```text
remote-certs/ca.pem
remote-certs/proxy-1.pem
remote-certs/proxy-1-key.pem
remote-certs/proxy-2.pem
remote-certs/proxy-2-key.pem
```

构建 Linux 二进制（按云服务器架构选择）：

```bash
# x86_64 云服务器
GOOS=linux GOARCH=amd64 go build -o bin/cloudnet-mgr-linux ./cmd/cloudnet-mgr
GOOS=linux GOARCH=amd64 go build -o bin/cloudnet-proxy-linux ./cmd/cloudnet-proxy
GOOS=linux GOARCH=amd64 go build -o bin/cloudnet-endpoint-linux ./cmd/cloudnet-endpoint

# ARM64 云服务器把 GOARCH 换成 arm64
```

## 2. 上传到云服务器

```bash
ssh USER@CLOUD_IP 'mkdir -p /opt/cloudnet/certs /tmp/cloudnet'
scp bin/cloudnet-mgr-linux USER@CLOUD_IP:/opt/cloudnet/cloudnet-mgr
scp bin/cloudnet-proxy-linux USER@CLOUD_IP:/opt/cloudnet/cloudnet-proxy
scp bin/cloudnet-endpoint-linux USER@CLOUD_IP:/opt/cloudnet/cloudnet-endpoint
scp remote-certs/proxy-2.pem remote-certs/proxy-2-key.pem remote-certs/ca.pem \
  USER@CLOUD_IP:/opt/cloudnet/certs/
ssh USER@CLOUD_IP 'chmod +x /opt/cloudnet/cloudnet-mgr /opt/cloudnet/cloudnet-proxy /opt/cloudnet/cloudnet-endpoint'
```

## 3. 云服务器启动 B 端

登录云服务器，依次启动：

```bash
cd /opt/cloudnet

./cloudnet-mgr echo --listen 127.0.0.1:9000 \
  >/tmp/cloudnet/echo.log 2>&1 &

./cloudnet-endpoint --listen "" --socket /tmp/cloudnet/ep-b.sock \
  --forward-node 2 --forward-port 9000 \
  >/tmp/cloudnet/env-b.log 2>&1 &

./cloudnet-proxy --node-id 2 --node-name proxy-2 \
  --transport tcp --listen 0.0.0.0:4433 --ingress "" \
  --endpoint-socket /tmp/cloudnet/ep-b.sock \
  --cert /opt/cloudnet/certs/proxy-2.pem \
  --key /opt/cloudnet/certs/proxy-2-key.pem \
  --ca /opt/cloudnet/certs/ca.pem \
  >/tmp/cloudnet/proxy-b.log 2>&1 &
```

检查：

```bash
ss -lntp | grep 4433
tail -5 /tmp/cloudnet/proxy-b.log
```

安全组/防火墙需要允许 **TCP 4433**。

## 4. Mac 启动 A 端

```bash
cd /path/to/cloudnet

./bin/cloudnet-proxy --node-id 1 --node-name proxy-1 \
  --transport tcp --listen 127.0.0.1:4434 \
  --peer CLOUD_IP:4433 \
  --ingress 127.0.0.1:17000 \
  --endpoint-socket /tmp/cloudnet-ep-a.sock \
  --cert remote-certs/proxy-1.pem \
  --key remote-certs/proxy-1-key.pem \
  --ca remote-certs/ca.pem \
  >/tmp/cn-proxy-a.log 2>&1 &

./bin/cloudnet-endpoint --listen 127.0.0.1:18080 \
  --forward-node 2 --forward-port 9000 \
  --proxy-ingress 127.0.0.1:17000 \
  >/tmp/cn-endpoint-a.log 2>&1 &
```

## 5. 验证

Mac 上优先用 Python（macOS 自带 `nc` 在连接关闭时可能不打印响应）：

```bash
python3 - <<'PY'
import socket
s = socket.create_connection(("127.0.0.1", 18080), timeout=3)
s.sendall(b"hello\n")
s.settimeout(3)
print(s.recv(1024).decode(), end="")
s.close()
PY
```

预期输出：

```text
hello
```

## 6. 可选：改用 QUIC

如果云安全组允许 UDP 4433：

- 云服务器：`--transport both`（同时监听 TCP/UDP）；
- Mac：`--transport both --prefer-transport tcp`；
- 或者两端都用 `--transport quic`，并放行 UDP 4433。

先用 TCP 排除防火墙问题，再切 QUIC。

## 7. 可选：加密会话

把上面的 TCP 换成可靠会话，并使用 X25519 + Ed25519：

```bash
# 生成两套
./bin/cloudnet-mgr session-key
```

云服务器 endpoint 加：

```bash
--session-private-key <endpoint-x25519-private> \
--session-signing-key <endpoint-ed25519-private> \
--embed-public-key <embed-ed25519-public>
```

Mac 使用：

```bash
go run ./examples/embed \
  --proxy 127.0.0.1:17000 --node 2 --port 9000 \
  --endpoint-public-key <endpoint-x25519-public> \
  --endpoint-signing-key <endpoint-ed25519-public> \
  --embed-signing-key <embed-ed25519-private> \
  --data hello
```

预期输出 `hello`。

## 8. 常见问题

- `connection refused`：云安全组没放行 TCP 4433，或 proxy B 没监听 `0.0.0.0`；
- TLS 错误：两端 `ca.pem` 不一致，或证书/私钥配错；
- `nc` 无响应：先看 Mac `cn-proxy-a.log` 和云 `proxy-b.log`；
- 本地 proxy 没连上：确认 `--peer CLOUD_IP:4433`，且本地出站未被限制；
- Mac 端口被占用：改 `--ingress` / `--listen` 端口；
- 这是静态证书 demo，不适合直接当生产部署；生产走 mgr/join/etcd，见 [单 mgr Runbook](deploy-single-mgr.md)。
