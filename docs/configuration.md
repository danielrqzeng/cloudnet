# 配置方式

三个模块的入口都只有一个配置参数：

```bash
cloudnet-mgr      --config /etc/cloudnet/mgr.yaml
cloudnet-proxy    --config /etc/cloudnet/proxy.yaml
cloudnet-endpoint --config /etc/cloudnet/endpoint.yaml
```

也支持 `-c` 和单横线 `-config`。

## 规则

- 启动参数只有配置文件；
- 所有启动配置都来自 YAML；
- 旧的启动 flag 已移除；
- 配置里未知的 key 会直接报错；
- 配置加载前做 `${ENV}` 环境变量渲染。

## 环境变量渲染

```yaml
adminToken: "${CLOUDNET_ADMIN_TOKEN}"
ntpServer: "${CLOUDNET_NTP_SERVER}"
listen: "0.0.0.0:${PORT}"
```

## 时间字段统一

所有时间配置只允许：

- 整数秒：字段名以 `Second` 结尾；
- 或整数毫秒：字段名以 `Millisecond` 结尾。

不允许 `"1m"`、`"10s"`、`"500ms"` 这类字符串。

当前字段：

```yaml
# endpoint
httpTimeoutSecond: 30
ntpIntervalSecond: 60

# proxy
crlRefreshSecond: 3600
routeTTLSecond: 10
ntpIntervalSecond: 60

# mgr
ntpIntervalSecond: 60
```

etcd 动态配置同样使用秒：

```text
/config/probe_interval_second
/config/path_probe_interval_second
```

值为整数字符串，例如 `10`，不是 `"10s"`。

## 示例

- [endpoint.yaml](../configs/endpoint.yaml)
- [proxy.yaml](../configs/proxy.yaml)
- [mgr.yaml](../configs/mgr.yaml)
- [.env.example](../configs/.env.example)

生产环境必须覆盖示例里的证书、地址、token、NTP 等值。
