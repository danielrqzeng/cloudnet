# mgr 登录、语言与时区设计

日期：2026-12-13

## 目标

mgr 从“浏览器里手动填 admin token”升级为可登录的运维控制台：

- 固定账号登录，区分 admin / operator / viewer 三种角色；
- 中文 / English 切换，默认中文；
- 右上角 IANA 时区选择，默认 `Asia/Shanghai`；
- 页面显示和流量按天/小时分桶都跟随所选时区，存储不迁移。

## 非目标

- 不做 OIDC、LDAP、密码找回、账号注册、审计日志；
- 不把会话持久化到 etcd/SQLite，mgr 重启后重新登录；
- 不改变 proxy/endpoint 的 etcd 注册和数据面路径；
- 不把节点入网、续证等节点侧接口改成浏览器会话。

## 认证与权限

### 账号

内置三个账号，首次启动即可使用：

| 用户名 | 默认密码 | 角色 |
|---|---|---|
| `admin` | `admin123` | admin |
| `operator` | `operator123` | operator |
| `viewer` | `viewer123` | viewer |

`mgr.yaml` 可以用 `mgrAccounts` 覆盖：

```yaml
mgrAccounts:
  - username: admin
    password: "change-me"
    role: admin
  - username: viewer
    passwordHash: "$2a$10$..." # bcrypt
    role: viewer
mgrTrustedProxies: [] # 可选；只有这些 CIDR 的 RemoteAddr 才信任 X-Forwarded-For
```

- `password` 在启动时用 bcrypt 哈希到内存，不把明文留在进程状态；
- `passwordHash` 直接使用 bcrypt 哈希；
- 用户名必须唯一，角色必须是 `admin`、`operator`、`viewer` 之一；
- 每个账号必须且只能提供 `password` 或 `passwordHash` 之一，不能为空；
- 覆盖后的账号列表必须至少有一个 admin；
- 违反上述任一约束时 mgr 启动失败并指出具体账号，不静默跳过；
- 配置了 `mgrAccounts` 就**替换**内置列表，不是追加；上面的 admin+viewer 示例不会保留 `operator/operator123`；
- 没有配置 `mgrAccounts` 时使用上表默认账号，并在启动日志中提示“使用内置账号，生产环境请覆盖密码”；
- `mgr.yaml` 可设置 `disableDefaultAccounts: true`，此时必须配置 `mgrAccounts`，否则启动失败；
- `adminToken` 仍是启动必填项；它与账号体系独立，Bearer 校验通过时等价于 admin 角色。

### 角色权限

| 操作 | viewer | operator | admin |
|---|---:|---:|---:|
| 查看概览、节点、会话、拓扑、流量 | ✓ | ✓ | ✓ |
| 优雅下线 / 取消下线 |  | ✓ | ✓ |
| 查看 `GET /api/v1/config/{key}` |  |  | ✓ |
| 修改节点、签发 join token、吊销证书、改配置 |  |  | ✓ |

角色是包含关系：admin 拥有 operator 和 viewer 的全部权限，operator 拥有 viewer 的全部权限。`RequireRole(minimum)` 表示“至少这个角色”，不是精确相等。

普通读取接口允许三种角色；配置读取只允许 admin，因为配置值可能含敏感信息。写接口按上表在 handler 内校验。operator/viewer 的页面上不显示配置读取入口。

### 登录会话

- `GET /login`：登录页；
- `POST /api/v1/login`：JSON `{username,password}`，成功返回 `{user:{username,role}}`；
- `POST /api/v1/logout`：删除会话；
- `GET /api/v1/me`：返回当前用户，未登录返回 401；
- 会话保存在 mgr 进程内存：随机 32 字节 token，12 小时固定过期，不滑动续期；
- Cookie 名 `cloudnet_mgr_session`，`HttpOnly`、`SameSite=Lax`、`Path=/`、`Max-Age=43200`，并设置对应 `Expires`；请求是 HTTPS 时加 `Secure`；
- 不信任 `X-Forwarded-Proto` 决定 `Secure`；TLS 在反向代理终止时由部署层保证；
- 登录失败返回 401 `{"error":"invalid_credentials"}`，页面按词表显示“用户名或密码错误”，不区分用户是否存在；
- 限流键是客户端 IP：用 `net.SplitHostPort(r.RemoteAddr)` 去掉端口，IPv6 也归一化；不能直接把 `IP:port` 当键，否则每个 TCP 连接一个新桶；
- 默认不信任 `X-Forwarded-For`；`mgrTrustedProxies` 可配置 CIDR 列表，只有 `RemoteAddr` 命中这些 CIDR 时才采用 XFF 第一个地址。反向代理部署必须配置它，否则所有请求共享代理 IP，限流会变成全局；
- 同一 IP 每分钟最多 10 次失败登录，超过返回 429 `{"error":"too_many_attempts"}` 并带 `Retry-After: 60`；成功登录清零；
- 被限流时即使密码正确也返回 429，避免绕过；
- `mgr_lang`、`mgr_tz` 是偏好 cookie，`SameSite=Lax`、`Path=/`、一年过期，不加 `HttpOnly`（前端需要切换/显示）；HTTPS 时加 `Secure`；
- 会话存在进程内存，因此登录态只支持单 mgr 副本；多副本部署需要粘性会话或另行实现共享会话，当前不在本设计范围。

### 保护范围

所有 mgr 管理页面和管理 API 默认要求登录：

- 页面：`/`、`/topology`、`/traffic` 未登录时 302 到 `/login?next=...`；
- 管理 API：`/api/v1/nodes*`、`/api/v1/topology*`、`/api/v1/traffic*`、`GET /api/v1/sessions*`、`GET /api/v1/config*`、`POST /api/v1/join-tokens`、`POST /api/v1/revoke` 等；
- 未登录 API 返回 401 JSON；已登录但角色不足返回 403 JSON。

保留原有 `Authorization: Bearer <adminToken>`：它等价于 admin 角色，供 `cloudnet-mgr ctl` 和自动化继续使用。

兼容性要求：`cloudnet-mgr ctl` 的只读子命令当前用 `http.Get`，不附带 Authorization。本设计必须同时修改 `internal/app/mgr/ctl.go` 的 `get()`：`--token` 非空时加 Bearer 头；`--token` 为空时明确提示 `--token`（adminToken），因为 ctl 没有浏览器 cookie jar，不能靠登录态。`docs/mgr-operations.md`、`docs/mgr-topology.md` 中“读接口不需要 token”的描述同步改成“读接口需要登录，CLI 需要 `--token`”；同时给拓扑文档里的 cron `curl` 加 `-H "Authorization: Bearer $CLOUDNET_ADMIN_TOKEN"`，并把流量文档的“UTC 日期/小时”改为“所选时区日期/小时”，补 `timezone` 响应字段说明。

明确不要求浏览器会话的接口：

- `GET /healthz`、`GET /readyz`；
- `GET /login`、`POST /api/v1/login`、`POST /api/v1/logout`；
- `POST /api/v1/join`：仍用 join token；
- `POST /api/v1/renew`：仍用旧证书 + CSR 签名证明；
- `GET /api/v1/crl`：CRL 本身公开；
- `POST /api/v1/session-batches`：节点上报会话，保持原有调用方式；只有这一个 POST 公开，`GET /api/v1/sessions*` 仍要求登录；
- `GET /assets/topology.js`：静态脚本，可公开读取。

这些接口不是“mgr 管理操作”，不进入角色校验；节点注册本身仍走 etcd，不经过 mgr。

### 安全边界

- 使用 cookie 鉴权的写请求校验 `Origin`：存在 Origin 时解析其 `Host`，必须与请求 `r.Host` 相同（比较 host，不比较 scheme，因为 TLS 可能在反向代理终止），否则 403；`POST /api/v1/login` 也做同样的 Origin 检查（有 Origin 时），测试同源通过、跨源 403；
- 不使用 localStorage/sessionStorage 存会话；
- 登录页不回显密码，不把 token 写进 URL；
- `next` 校验必须用 `url.Parse`：拒绝任何控制字符（含 `%09`、`%0a`、`%0d` 解码后的字符）、`\`、`Scheme != ""`、`Host != ""`、`Path` 不以单个 `/` 开头或 `Path` 以 `//` 开头；空值回退 `/`；
- `next` 不在登录页 HTML/JS 中反射；中间件把校验后的值放进短时 `mgr_next` HttpOnly cookie，登录成功再读 cookie 并重新校验，`Location` 用 `url.URL{Path:...}.String()` 重新编码；
- 登录页错误只显示词表 key，不把 `next` 或用户输入拼进 HTML；增加 `%09`、`%0a`、`%22`、`//evil.com` 测试；
- 默认账号只用于开发/首启，文档和日志明确提示生产必须覆盖；生产可设置 `disableDefaultAccounts: true` 强制自定义账号。

## 语言

- 支持 `zh`（默认）和 `en`；
- Cookie `mgr_lang`，值只接受 `zh`/`en`；
- 导航右侧语言选择器切换后写 cookie 并刷新；
- 登录页、导航、页面标题、字段名、按钮、提示、状态、空态、错误提示使用同一份词表；
- 后端返回的技术错误（如 etcd 连接错误）保留原文，避免翻译造成排障歧义；
- 动态状态（`ACCEPTING`、`DRAINING`、`EXPIRED`）在前端词表中映射；
- Go 词表是唯一事实源；`T(lang,key)` 用于服务端渲染标题、导航和首屏文案；静态页面 HTML 统一经过 `localizeHTML(html, lang)` 做服务端词条替换（覆盖字段名、按钮、提示、状态、空态），同一个词表序列化成 `window.__MGR_I18N__` 供前端动态状态使用；
- 首屏文案必须服务端按 lang 输出，不能先渲染中文再等 JS 替换，避免闪烁；
- 用户可见错误使用词表 key：登录页把 401 映射为 `invalid_credentials`、429 映射为 `too_many_attempts`；页面对 403 显示词表中 `forbidden` 对应的当前语言文案，不写死中文；网络故障等后端原文可以保留。

## 时区

### 默认与存储

- 默认时区 `Asia/Shanghai`（UTC+8）；
- Cookie `mgr_tz`，值为 IANA 名称，例如 `Asia/Shanghai`、`UTC`、`America/New_York`；
- 服务端用 `time.LoadLocation` 校验；`?tz=` 非法时回退到有效 cookie，再回退 `Asia/Shanghai`；cookie 非法时回退默认；mgr 二进制嵌入 `time/tzdata`，不依赖宿主机 zoneinfo；
- etcd/数据库中的时间仍是 Unix 秒或 UTC RFC3339，**不做数据迁移**；
- 时区只影响“如何解释和显示时间”，不改变同一时刻的绝对时间。

### 页面

- 导航右侧提供 IANA 时区下拉，默认 `Asia/Shanghai`；
- 选项优先用浏览器 `Intl.supportedValuesOf('timeZone')` 生成完整列表；不支持时回退到常用时区列表，并始终包含 `Asia/Shanghai` 和 `UTC`；
- 选择后写 cookie 并刷新；
- 概览会话时间、拓扑“更新于”、下线倒计时、流量桶时间都按所选时区显示；
- 顶部显示当前时区缩写/偏移，例如 `Asia/Shanghai · UTC+08:00`。
- 流量页默认日期不能用 `new Date().toISOString()`（这是 UTC）；页面从服务端注入当前时区，用 `Intl.DateTimeFormat(..., {timeZone})` 生成 `YYYY-MM-DD`；未手动选择日期时不传 `day`，由 API 按所选时区决定“今天”。

### 流量 API 分桶

`GET /api/v1/traffic` 新增时区语义：

- 读取顺序：`?tz=` > cookie `mgr_tz` > `Asia/Shanghai`；
- 不传 `day` 时，使用该时区的“今天”；
- `day=YYYY-MM-DD` 和 `hour=0..23` 都按该时区解释；
- etcd 中的 bucket 仍是 Unix 秒，按 `bucket.In(loc)` 归入本地日期/小时；
- 返回的 `start` 使用带偏移的 RFC3339，例如 `2026-12-13T11:30:00+08:00`；
- `hours[24]` 表示所选时区的 0–23 点；
- 响应增加 `timezone` 字段，回显实际使用的 IANA 名称。

这会让“当天”在 UTC+8 下从本地 00:00 开始，而不是 UTC 00:00；这是本设计要修复的行为。

### 其他时间

- 会话 API 仍返回 UTC 时间戳；页面用 `Intl.DateTimeFormat` 按所选时区格式化；
- 拓扑 API 的 `generated_at` 仍为 UTC；页面格式化；
- 下线状态中的 `started_at/close_at/exit_at` 仍为 UTC；页面格式化，倒计时使用绝对时间差；
- 后端不把时区写进 etcd 键。

## 页面与交互

### 登录页

- 居中单张 framed-sheet，冷灰背景，标题用词表 key `login_title`（zh=`CloudNet · 登录`，en=`CloudNet · Sign in`）；
- 用户名、密码、语言选择、登录按钮；
- 错误信息在表单内按 lang 显示，不发散到控制台；
- 登录成功跳回 `next`，没有 next 则 `/`；`next` 只接受站内相对路径，按上面的规则防止开放重定向。

### 登录后的导航

- 左侧保持 CloudNet 和现有菜单；
- 右侧新增：语言下拉、时区下拉、用户名 + 角色、退出按钮；
- 移除页面上的 `admin token` 输入框和所有 `Bearer token()` 调用；
- 移动端右侧控件换行，不挤压主导航。

### 登录后的页面行为

- 页面 HTML 不再包含可写的 token 输入；
- 写操作按角色显示/隐藏按钮只是体验优化，最终权限由后端校验；
- viewer 看不到“下线/取消下线”按钮；operator 看不到配置、签发 token、吊销证书、改节点入口；
- 401 时页面跳转 `/login?next=当前路径`；403 显示当前语言的“没有权限”。

## 组件边界

### `internal/mgr/auth.go`

- `Role`、`Account`、`LoginSession`、`LoginSessionStore`、`authSessions`（避免和现有数据面 `session.Store`/`s.sessionStore` 重名）；
- `mgrAccountConfig` 与 `LoadAccounts([]mgrAccountConfig, allowDefaults bool)`：默认账号 + YAML 覆盖，bcrypt 校验，启动失败返回带账号名的错误；
- `Login/Logout/Me` handlers；
- `RequireAuth`、`RequireRole` 中间件；
- 会话过期清理和失败登录限流；
- 只依赖 `net/http`、`crypto/rand`、`bcrypt`，不依赖页面渲染。

### `internal/mgr/i18n.go`

- `Lang`、词表、`T(lang, key)`；
- 页面注入 JSON 词表；
- 不负责业务状态，只负责文案。

### `internal/mgr/timezone.go`

- `LoadTimezone(name)`、`DefaultTimezone`、cookie 读写；
- 流量 handler 的本地日期/小时换算；
- 页面时区选择器的选项数据；
- 不改变存储层接口。

### `internal/mgr/server.go`

- 组装 auth、i18n、timezone；
- 路由分为 `public`、`authenticated`、`admin`、`operator` 四组；
- 认证中间件和角色判断包裹现有 handler；traffic handler 因时区分桶需要改内部计算，其余业务 handler 保持接口不变。

### 页面

- `login_ui.go` 新增登录页；
- `ui.go` 去掉 token 输入；`topology_ui.go`、`traffic_ui.go` 没有 token 输入，只需注入语言/时区/当前用户；
- `nav.go` 负责右侧控件和退出。

### `internal/app/mgr/ctl.go` 与文档

- `get()` 在 `--token` 非空时带 `Authorization: Bearer ...`；
- 更新 `configs/mgr.yaml` 的 `mgrAccounts`/`disableDefaultAccounts` 示例；
- 更新 `docs/configuration.md`、`docs/mgr-operations.md`、`docs/mgr-topology.md`：读接口需要登录、CLI 需要 token、drain 角色、默认账号风险。

## 错误处理

- 登录失败：401 `invalid_credentials`；限流：429 `too_many_attempts` + `Retry-After`；
- 未登录页面：302 `/login?next=...`；
- 未登录 API：401 JSON；
- 角色不足：403 JSON；
- 无效时区：`?tz=` 先回退 cookie，再回退默认，不报 500；
- 时区加载失败（编译缺失 tzdata）：启动时失败，避免静默使用错误时区；
- 会话过期：清除 cookie，下一次请求按未登录处理；
- 节点接口保持原错误码，不因新中间件改变。

## 测试

- auth：三种角色登录、错误密码、过期会话、`GET /api/v1/me`、退出清 cookie、Bearer adminToken、401/403、开放重定向拦截（含 `//`/`\`、`%09`/`%0a`/`%22`）、Cookie 属性、429 与 `Retry-After`、成功清零、限流键忽略端口、Origin 同源通过/跨源 403；
- permissions：viewer 不能 drain、不能读配置，operator 能 drain 但不能读配置/改配置，admin 全部；`RequireRole` 的包含关系；
- accounts：重复用户名、非法角色、空密码、同时给 password/passwordHash、无 admin、`disableDefaultAccounts` 无账号均启动失败；配置 `mgrAccounts` 后内置账号不再存在；
- i18n：中文默认、英文切换、登录页和三个主页面关键文案；
- timezone：默认 `Asia/Shanghai`、UTC、`America/New_York` 的流量日/小时边界，跨 UTC 日期但同一 +8 日的桶；`America/New_York` 的 2026-03-08 / 2026-11-01 DST 切换日 `hours[24]` 不丢/不重；
- traffic API：`?tz=` 优先于 cookie，非法或空 `?tz=` 视为未提供并回退 cookie，再回退默认；`start` 带正确偏移；
- traffic 页面：未选日期时不传 `day`，东八区凌晨不会请求 UTC 昨天；显式选日期时按所选时区；
- CLI：`ctl get` 带 `--token` 能读，不带 token 明确报错；
- 页面：登录页、导航右侧控件、无 token 输入、移动端 390/768 宽度；
- 回归：现有 mgr 测试改用登录 helper 或 Bearer adminToken；`go test ./...`、`make verify`、`make race`。

## 实施顺序

1. auth 包、账号配置、会话和中间件；
2. ctl 读命令带 Bearer、配置示例和文档同步；
3. 登录页、导航用户/退出、去掉 token 输入；
4. i18n 词表和页面接入；
5. timezone cookie、流量 API 分桶、页面格式化；
6. 测试、浏览器截图、`make verify`/`make race`。
