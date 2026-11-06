# Embed 控制面 API（HTTP/JSON over Unix Socket）

embed SDK 与本地 endpoint 之间的控制面使用 **HTTP/1.1 + JSON**，监听 Unix Domain Socket。
数据面不走这个 API：`/v1/listen` 返回后，SDK 拿到的是裸 socket，不做 JSON/protobuf 编码。

Socket 默认权限 `0600`，由运行 endpoint 的用户持有。

---

## 1. Listen（TCP）

```http
POST /v1/listen
Content-Type: application/json

{
  "scheme": "tcp",
  "addr": "127.0.0.1:0",
  "data_socket": "/tmp/cloudnet-embed-xxx/data.sock"
}
```

响应：

```json
{
  "addr": "127.0.0.1:34567",
  "lease_id": "a1b2c3d4e5f60708"
}
```

- `addr`：对外监听的地址；
- `lease_id`：用于 `Release`；
- endpoint 收到外部连接后，会主动连 `data_socket`，先写 4 字节会话 ID，再原样转发字节；
- SDK 的 `Accept` 需要先读掉这 4 字节。

`curl` 示例：

```bash
curl --unix-socket /run/cloudnet/agent.sock \
  -H 'Content-Type: application/json' \
  -d '{"scheme":"tcp","addr":"127.0.0.1:0","data_socket":"/tmp/data.sock"}' \
  http://localhost/v1/listen
```

---

## 2. Listen（UDP）

```json
{
  "scheme": "udp",
  "addr": "127.0.0.1:0",
  "data_addr": "127.0.0.1:45678"
}
```

`data_addr` 是 SDK 自己绑定的 UDP socket 地址。

endpoint 收到公网 datagram 后，会向 `data_addr` 发送：

```text
1 字节版本(=1) | 4 字节客户端 IPv4 | 2 字节客户端端口 | payload
```

SDK 回复时，把同样格式的包发回 endpoint 的中继地址即可。

---

## 3. Release

```http
POST /v1/release
Content-Type: application/json

{"lease_id": "a1b2c3d4e5f60708"}
```

关闭对应监听并释放 `active_ports`。

---

## 4. Dial

```http
POST /v1/dial
```

当前返回 `501 Not Implemented`。出站 TCP 直接走 proxy ingress：

```text
TCP connect proxy_ingress
write OPEN frame(dst_node, port)
之后是裸 TCP 字节
```

---

## 5. 错误格式

非 200 时：

```json
{"error": "port is outside the allowed ranges"}
```

状态码：

| 状态 | 含义 |
| --- | --- |
| 400 | 参数错误 / 端口范围不允许 |
| 409 | 端口已被占用 |
| 501 | Dial 未实现 |
| 500 | 内部错误 |

---

## 6. 多语言接入

控制面是标准 HTTP/1.1 + JSON，语言侧只需要支持 Unix socket 的 HTTP 客户端：

- Go：`http.Transport.DialContext`；
- Python：`http.client.HTTPConnection` + 自定义 socket，或 `requests-unixsocket`；
- Node.js：`http.request({ socketPath })`；
- Java：`java.net.http` 不支持 UDS，可用 localhost TCP 或 JNI/JNA；
- Rust：`hyper` + `hyperlocal`；
- 浏览器：不能直接连 UDS，需要本地 agent 暴露 WebSocket。

数据面始终是裸 socket，不要求任何序列化库。

---

## 7. 为什么不用 protobuf

- 控制面消息很小，频率低；
- JSON 在所有语言里内置，调试直接可读；
- 不需要每个语言生成/维护 proto 代码；
- 数据面是流式和字节透传，protobuf 反而增加边界和缓冲成本。

节点之间的数据面仍然是自定义二进制帧 + QUIC/TLS，不走这个 API，也不走 protobuf。

## 会话签名密钥

```text
GET    /api/v1/session-keys?role=endpoint|embed
POST   /api/v1/session-keys        (admin)
DELETE /api/v1/session-keys/{id}   (admin)
```

POST body：

```json
{"role":"endpoint","public_key":"<base64 Ed25519 public key>"}
```

返回 `id`（KeyID hex）、`role`、`public_key`、`created`。DELETE 标记吊销。
