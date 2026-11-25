# 统一时钟与 NTP

新项目此前没有统一对时逻辑；现在补了 `internal/clock`。

## 时钟接口

```go
type Clock interface {
    Now() time.Time
}
```

- `clock.System`：使用主机时钟；
- `clock.NTPClock`：NTP 偏移 + 主机时钟；
- proxy 通过 `Config.Clock` 注入。

## 使用

```bash
cloudnet-proxy \
  --ntp-server 0.cn.pool.ntp.org \
  --ntp-interval 1m

cloudnet-endpoint --ntp-server 0.cn.pool.ntp.org ...
cloudnet-mgr --ntp-server 0.cn.pool.ntp.org ...
```

- 生产环境必须配置 `--ntp-server`；
- **启动时首次同步失败，进程直接退出**；
- 启动成功后按 `--ntp-interval` 周期同步；
- 周期同步失败只记录 `LastError`，保留上一次 offset，不退出；
- 未配置 `--ntp-server` 时使用主机时钟，仅用于本地 demo/开发；
- `Offset()` / `LastSync()` / `LastError()` 可观测。

## 影响范围

- proxy 会话 `Start/End` 时间；
- session tracker 的桶时间和最终摘要；
- 不影响 RTT 测量：RTT 使用本地单调时长，不受 NTP offset 影响。

## 验证

```bash
go test ./internal/clock ./internal/session
```

## 后续

- endpoint/mgr 也注入同一 Clock；
- 路径矩阵版本使用统一时间；
- 对时异常时在 mgr 指标里告警。
