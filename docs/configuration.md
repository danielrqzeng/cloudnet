# 配置方式

三个模块的入口都收敛为一个配置参数：

```bash
cloudnet-mgr      --config /etc/cloudnet/mgr.yaml
cloudnet-proxy    --config /etc/cloudnet/proxy.yaml
cloudnet-endpoint --config /etc/cloudnet/endpoint.yaml
```

也支持 `-c`。

## 优先级

```text
内置默认值 < YAML 配置 < 显式命令行参数
```

- 旧 flag 仍保留兼容，但默认隐藏；
- YAML 中没有显式出现在命令行的 flag 才会生效；
- 配置里未知的 key 会直接报错，避免拼写错误静默失效。

## 环境变量渲染

配置加载前会先做：

```go
os.ExpandEnv(string(raw))
```

因此：

```yaml
adminToken: "${CLOUDNET_ADMIN_TOKEN}"
ntpServer: "${CLOUDNET_NTP_SERVER}"
listen: "0.0.0.0:${PORT}"
```

都可以工作。

## 键名映射

YAML 使用 lowerCamelCase，映射到 kebab-case flag：

```text
httpTLSCert   -> --http-tls-cert
keyBundleURL  -> --key-bundle-url
sessionDB     -> --session-db
routeTTL      -> --route-ttl
embedPublicKey -> --embed-public-key
```

缩写连续大写也支持。

## 示例

- [endpoint.yaml](../configs/endpoint.yaml)
- [proxy.yaml](../configs/proxy.yaml)
- [mgr.yaml](../configs/mgr.yaml)
- [.env.example](../configs/.env.example)

生产环境必须覆盖示例里的证书、地址、token、NTP 等值。
