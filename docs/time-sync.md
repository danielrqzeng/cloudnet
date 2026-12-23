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
- proxy 通过 `Config.Clock` 注入；网关通过 `SetClock` 注入；mgr 启动时执行同一强制对时校验。

## 使用

```yaml
ntpServer: "0.cn.pool.ntp.org"
ntpIntervalSecond: 60
```

- **`ntpServer` 是 mgr/proxy 启动的必要条件**；可写 `host` 或 `host:port`，省略端口时用 123；
- **启动时首次同步失败，进程直接退出**；
- 启动成功后按 `ntpIntervalSecond` 秒周期同步；
- 周期同步失败只记录 `LastError`，保留上一次 offset，不退出；
- `clock.System` 仅保留给测试或嵌入式调用，服务进程不再使用主机时钟兜底；
- `Offset()` / `LastSync()` / `LastError()` 可观测。

## 哪些时间用 NTP，哪些不用

这是关键区分：

| 用途 | 使用 |
| --- | --- |
| 跨节点包时间戳、UDP `Stream` 时间 | NTP 墙钟 |
| 会话 `Start/End`、日志展示时间 | NTP 墙钟 |
| 单机内耗时、RTT、jitter | 单调时钟 `time.Since` |
| 会话 `DurationMS`、bucket 间隔 | 单调时钟 |

原因：

- NTP 校正可能让墙钟向前/向后跳；
- 用墙钟算 `end - start` 可能得到负数或巨大值；
- 单机耗时必须用单调时钟；
- 跨节点比较时间才需要 NTP。

当前实现：

- proxy 会话 `Start/End` 用 NTP；
- `DurationMS` 用 `time.Since(startMono)`；
- session tracker 的 `Stats.Start` 用 NTP，`DurationMS` 用单调时钟；
- RTT/探测仍用本地单调时长，不受 NTP 影响；
- 网关的 UDP `Stream` 时间戳通过 `Gateway` 的 Clock；
- embed 的 UDP `Stream` 时间戳可通过 `Config.Now` 注入。

## 验证

```bash
go test ./internal/clock ./internal/session
```

## 后续

- 路径矩阵版本使用统一时间；
- 对时异常时在 mgr 指标里告警。
