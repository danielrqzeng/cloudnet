# UDP 会话加密与认证

UDP 会话复用可靠会话的 X25519 + Ed25519 + AES-GCM 机制，但保持不可靠语义。

## 建立

`embed.DialPacket` / `DialPacketMulti` / `DialPacketDual` 使用同一套 Node 配置：

```go
embed.Config{
    EndpointPublicKey:  endpointX25519Pub,
    EndpointSigningKeys: [][]byte{endpointSigningPub},
    EmbedSigningKey:    embedSigningPriv,
}
```

- endpoint 配置 `SessionPrivateKey`、`SessionSigningKey`、`EmbedPublicKeys`；
- 无 ECDH 时可用 PSK `SessionKey` / `--session-key`。

## 握手

```text
OPEN(FlagUDP|Encrypted|ECDH|Auth|ClientAuth)
  → TypeKeyExchange(embed ephemeral + client signature)
endpoint:
  verify client signature
  derive X25519/HKDF key
  → TypeKeyExchangeAck(endpoint signature)
embed:
  verify endpoint signature
  → encrypted datagrams
```

- 每个 datagram 用 `SealSession` 加密；
- 方向 0 上行、1 下行；
- datagram 仍带 `Seq`，endpoint 去重；
- 路径切换时重新发 KeyExchange，同一个 `session_id` 复用后端 UDP socket。

## 验证

`TestDialPacketThroughOverlay` 现在使用真实 X25519/Ed25519：

- 主备入口；
- 双发去重；
- 加密 datagram；
- 双向签名。

```bash
make test
make race
```
