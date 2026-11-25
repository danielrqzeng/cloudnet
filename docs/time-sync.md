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
```

- 默认不启用 NTP，直接使用主机时钟；
- 启动时首次同步，之后按 `--ntp-interval` 周期同步；
- 同步失败保留上一次 offset，不会 panic；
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
