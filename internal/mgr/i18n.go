package mgr

import (
	"net/http"
	"sort"
	"strings"
)

type Lang string

const (
	LangZH Lang = "zh"
	LangEN Lang = "en"
)

func (l Lang) valid() bool { return l == LangZH || l == LangEN }

func langFromRequest(r *http.Request) Lang {
	if raw := r.URL.Query().Get("lang"); raw != "" {
		l := Lang(raw)
		if l.valid() {
			return l
		}
	}
	if c, err := r.Cookie("mgr_lang"); err == nil {
		l := Lang(c.Value)
		if l.valid() {
			return l
		}
	}
	return LangZH
}

func langCookie(w http.ResponseWriter, r *http.Request, l Lang) {
	http.SetCookie(w, &http.Cookie{Name: "mgr_lang", Value: string(l), Path: "/", SameSite: http.SameSiteLaxMode, MaxAge: 365 * 24 * 60 * 60})
}

var translations = map[Lang]map[string]string{
	LangZH: {
		"login_title": "CloudNet · 登录", "login_sub": "管理平面", "login_user": "用户名", "login_password": "密码",
		"login_submit": "登录", "login_hint": "使用 mgr 账号登录；默认 admin / admin123。",
		"invalid_credentials": "用户名或密码错误", "too_many_attempts": "尝试过多，请稍后再试",
		"overview": "概况", "nodes": "节点", "sessions": "会话", "topology": "拓扑", "traffic": "流量", "config": "配置", "admin": "管理", "logout": "退出",
		"language": "语言", "timezone": "时区",
	},
	LangEN: {
		"login_title": "CloudNet · Sign in", "login_sub": "Management plane", "login_user": "Username", "login_password": "Password",
		"login_submit": "Sign in", "login_hint": "Sign in with a mgr account. Default: admin / admin123.",
		"invalid_credentials": "Invalid username or password", "too_many_attempts": "Too many attempts. Try again later.",
		"overview": "Overview", "nodes": "Nodes", "sessions": "Sessions", "topology": "Topology", "traffic": "Traffic", "config": "Config", "admin": "Admin", "logout": "Sign out",
		"language": "Language", "timezone": "Timezone",
	},
}

func T(lang Lang, key string) string {
	if m, ok := translations[lang]; ok {
		if v, ok := m[key]; ok {
			return v
		}
	}
	return translations[LangZH][key]
}

// localizeHTML 把模板中固定的中文短语替换为英文；中文原样返回。
// 动态数据（节点名、错误消息）保持原样。
func localizeHTML(html string, lang Lang) string {
	if lang != LangEN {
		return html
	}
	pairs := [][2]string{
		{"最近 7 天的逐小时流量。先看热力图，再点某一天的小时查看 5 分钟桶，最后看节点与邻居明细。", "Hourly traffic for the last 7 days. Start with the heatmap, click an hour for 5-minute buckets, then inspect node and neighbor details."},
		{"最近 7 天 · 每小时", "Last 7 days · hourly"}, {"按所选时区显示；每格为一天中的 1 小时。", "Hours are shown in the selected timezone; each cell is one hour of a day."},
		{"入站字节 · 7 天", "Ingress bytes · 7 days"}, {"出站字节 · 7 天", "Egress bytes · 7 days"},
		{"总量", "Total"}, {"<span>高</span>", "<span>High</span>"}, {"指标", "Metric"}, {"该 5 分钟桶没有流量", "No traffic in this bucket"}, {"节点与邻居明细", "Node and neighbor breakdown"},
		{"节点、链路与会话的当前状态。配置和下线操作在各自页面进行。", "Node, link, and session status at a glance. Configuration and drain actions live on their own pages."},
		{"节点状态", "Node status"}, {"查看节点", "View nodes"}, {"查看全部", "View all"}, {"总数", "Total"}, {"可接受", "Accepting"}, {"暂无节点", "No nodes"}, {"暂无会话", "No sessions"}, {"数量：总数 / 下线中。服务与网关可重叠", "Count: total / draining. A node can be both service and gateway."},
		{"签发节点加入令牌、吊销证书与写入配置。只有管理员可以操作。", "Issue join tokens, revoke certificates, and write configuration. Administrators only."},
		{"当前角色只能查看，配置操作需要管理员权限。", "This role is read-only. Configuration changes require an administrator."},
		{"查看节点状态并执行优雅下线。下线中的节点不再承接新流量；到 N 关闭现有会话，到 2N 自动退出。", "Inspect nodes and drain them. Draining nodes stop accepting new traffic; at N existing sessions close, and at 2N the node exits."},
		{"最近 24 小时的数据面会话。点击一行查看路径和方向统计。", "Data-plane sessions from the last 24 hours. Click a row for paths and direction totals."},
		{"按 5 分钟桶统计 embed 网关会话；按入口会话归属。", "Five-minute embed gateway session buckets, attributed to the ingress session."},
		{"网关", "Gateway"}, {"服务·网关", "GW · SVC"}, {"服务/端口", "Service / port"}, {"经过节点", "Via nodes"}, {"服务节点", "Embed"},
		{"embed · 服务 · 网关", "embed · service · gateway"}, {"embed · 网关", "embed · gateway"}, {"embed · 服务", "embed · service"},
		{"embed-服务", "embed · service"}, {"embed-网关", "embed · gateway"}, {"外→服务 TP50/90/99", "External→service TP50/90/99"}, {"服务→外 TP50/90/99", "Service→external TP50/90/99"}, {"暂无可见节点", "No visible nodes"}, {"服务", "Service"},
		{"逐会话详情", "Per-session details"}, {"该时间段没有逐会话详情", "No session details in this period"},
		{"按 SessionID 合并入向/出向记录；点击一行查看方向记录与 5 秒稳定性。", "Inbound and outbound records merged by SessionID. Click a row for direction records and 5-second stability."},
		{"入口节点接受外部连接时生成 SessionID；路径节点与方向记录见下。", "The entry node generates the SessionID when it accepts the external connection; path nodes and direction records are below."},
		{"每 5 秒采样，数值为该区间增量；超过 1 小时的样本只保留最近 720 个点", "Sampled every 5 seconds; values are per-interval deltas. For sessions longer than an hour only the most recent 720 points are kept."},
		{"会话记录", "Session records"}, {"会话 ID / 协议", "Session ID / protocol"}, {"会话 ID", "Session ID"},
		{"开始时间", "Started"}, {"耗时", "Duration"}, {"外部来源", "Remote"}, {"入口网关", "Entry gateway"},
		{"目标节点", "Target node"}, {"入向包/字节", "In packets / bytes"}, {"出向包/字节", "Out packets / bytes"},
		{"会话摘要", "Session summary"}, {"方向记录", "Direction records"}, {"记录节点", "Record node"}, {"入口节点", "Entry node"},
		{"开始/结束/耗时", "Start / end / duration"}, {"包量/字节", "Packets / bytes"}, {"延迟 TP50/75/90/99", "Latency TP50/75/90/99"},
		{"样本数", "Samples"}, {"流量稳定性", "Traffic stability"}, {"稳定性指标", "Stability metric"},
		{"入向", "Inbound"}, {"出向", "Outbound"}, {"无 in 记录", "No in record"}, {"无 out 记录", "No out record"},
		{"该时间段没有会话", "No sessions in this period"}, {"该方向没有采样数据", "No samples for this direction"}, {"无方向记录", "No direction records"},
		{"最大值", "Max"}, {"按 5 秒采样", "Sampled every 5 seconds"}, {"详情加载失败：", "Detail load failed: "},
		{"搜索", "Search"}, {"条数", "Rows"}, {"协议", "Protocol"}, {"路径", "Path"}, {"开始", "Start"}, {"结束", "End"},
		{"外部包", "External packets"}, {"外部字节", "External bytes"},
		{"会话统计", "Session statistics"}, {"全部节点", "All nodes"}, {"该时间段没有会话桶", "No session buckets in this period"},
		{"会话创建", "Sessions opened"}, {"会话关闭", "Sessions closed"}, {"自生包", "Self packets"}, {"自生字节", "Self bytes"}, {"网外包", "External packets"}, {"网外字节", "External bytes"},
		{"时区：", "Timezone: "}, {"按会话创建时间归入 5 分钟桶。", "Bucketed by session creation time."},
		{"会话详情", "Session detail"}, {"发送", "Sent"}, {"秒", "sec"}, {"刷新", "Refresh"},
		{"配置", "Config"}, {"链路", "Links"}, {"会话", "Sessions"}, {"丢包", "Loss"}, {" 个节点", " nodes"}, {" 条可用边", " usable edges"},
		{"管理节点", "Mgr"}, {"代理", "Proxy"}, {"嵌入", "Embed"},
		{"CloudNet 拓扑", "CloudNet topology"},
		{"节点会话", "Node sessions"}, {"产生", "Created"}, {"处理", "Handled"}, {"仅统计已完成会话；产生=入口网关，处理=目标 embed；按会话开始时间归桶。", "Completed sessions only; created=entry gateway, handled=target embed; bucketed by session start time."}, {"该时间段没有已完成会话", "No completed sessions in this period"}, {"节点流量", "Node traffic"}, {"包数", "Packets"}, {"该 5 分钟桶没有节点流量", "No node traffic in this 5-minute bucket"}, {"加载失败：", "Load failed: "}, {"加载中…", "Loading…"}, {"时间窗", "Window"}, {"最近 5 分钟", "Last 5 minutes"},
		{"最近 1 小时", "Last 1 hour"}, {"当前小时", "Current hour"}, {"当天", "Today"},
		{"收起", "Collapse"}, {"选择节点查看入站/出站流量", "Select a node to see ingress and egress flows"},
		{"流向矩阵", "Flow matrix"}, {"包量", "Packets"}, {"选择节点", "Select a node"}, {"矩阵指标", "Matrix metric"},
		{"整小时 Top 8 有向流向（from→to）；每格只累加源节点 direction=out 的行，一跳不重复计数；当前 5 分钟桶整行高亮。", "Top 8 directed flows (from→to) for the whole hour. A cell only sums source-side direction=out rows, so each hop is counted once; the selected 5-minute bucket row is highlighted."},
		{"左侧是流入本节点的邻居，右侧是从本节点流出的邻居；线宽表示字节数。这里是节点本地的入/出分解，不是端到端守恒量。", "Neighbors on the left flow into this node; neighbors on the right flow out. Width follows bytes. This is a local node view, not an end-to-end conserved total."},
		{"每 5 秒刷新", "Refreshes every 5 seconds"},
		{"节点与流量", "Nodes & traffic"},
		{"概况", "Overview"}, {"节点、拓扑与流量的当前状态。配置操作按登录角色授权。", "Node, topology, and traffic status at a glance. Configuration follows your role."},
		{"先看节点是否接受新流量，再看今天的入站与出站。管理操作需要 admin token。", "See which nodes accept new traffic, then today's ingress and egress."},
		{"管理操作需要 admin token。", "Admin actions require the admin role."},
		{"下线中的节点不再承接新流量；到 N 关闭现有会话，到 2N 自动退出。", "Draining nodes stop accepting new traffic; at N existing sessions close, at 2N the node exits."},
		{"管理操作", "Admin actions"}, {"配置与管理", "Configuration & management"}, {"签发 Join Token", "Issue join token"},
		{"查看流量", "View traffic"}, {"查看会话", "View sessions"},
		{"吊销证书", "Revoke certificate"}, {"保存配置", "Save config"},
		{"最近会话", "Recent sessions"}, {"最近 8 条数据面会话；点一行查看路径。", "Last 8 data-plane sessions; click a row for paths."},
		{"会话详情", "Session detail"}, {"未选择", "Not selected"},
		{"矩阵原始数据", "Raw matrix"}, {"节点", "Nodes"}, {"类型", "Type"}, {"内网地址", "Internal address"},
		{"状态", "Status"}, {"操作", "Actions"}, {"时间", "Time"}, {"源→目标", "Source → target"}, {"字节", "Bytes"},
		{"路径", "Path"}, {"刷新", "Refresh"}, {"拓扑图", "Topology"}, {"大屏", "TV mode"}, {"流量", "Traffic"},
		{"下线", "Drain"}, {"取消", "Cancel"}, {"优雅下线窗口", "Drain grace window"},
		{"接受新流量", "Accepting"}, {"下线中", "Draining"},
		{"只画跨层链路；点击节点后，同层连接改为节点下方的小框，其他邻接边保留。每对节点一条线，数字贴在边上，单位 ms，颜色跟随来源节点。", "Cross-layer links only. Click a node: same-layer links move into a card below it, other links stay. One line per pair; RTT in ms beside the line, colored by source node."},
		{"每对节点一条线；数字是 RTT，单位 ms，颜色跟随来源类型；100% 丢包不标。", "One line per node pair; RTT in ms, colored by source node type. 100% loss is not labeled."},
		{"每对节点一条线；数学是 RTT", "One line per node pair; numbers are RTT"},
		{"同层连接不画线；点击节点后以小框显示。", "Same-layer links are hidden; click a node to show them in a card."},
		{"显示 100% 丢包边", "Show 100% loss edges"},
		{"按小时", "Hourly"}, {"5 分钟桶", "5-minute buckets"}, {"全部小时", "All hours"},
		{"日期", "Date"}, {"小时", "Hour"}, {"查询", "Query"}, {"返回概览", "Back to overview"},
		{"每 5 分钟一个桶；先看当天 24 小时，再下钻到某个小时。入站/出站为本节点视角。", "5-minute buckets. Start with today's 24 hours, then drill into an hour. In/out is from the node's perspective."},
		{"UTC 小时，横条为本小时的入站/出站字节。", "Hours in the selected timezone; bars are ingress/egress bytes for that hour."},
		{"全部方向与节点对；空值表示还没有完成一次 flush。", "All directions and node pairs; empty means no flush has completed yet."},
		{"该时间段没有流量桶。", "No traffic buckets in this period."},
		{"链路明细", "Link details"}, {"更新于", "Updated"}, {"图中", "in graph"}, {"可用边", "usable edges"},
		{"返回首页", "Back home"}, {"复制 Markdown", "Copy Markdown"}, {"下载 .md", "Download .md"},
		{"总节点", "Total nodes"}, {"正在下线", "Draining"}, {"总边", "Edges"}, {"今日会话", "Sessions today"},
		{"最近 8 条数据面会话", "Last 8 data-plane sessions"}, {"查看", "View"},
		{"矩阵", "Matrix"}, {"登录", "Sign in"}, {"密码", "Password"}, {"用户名", "Username"}, {"方向", "Direction"},
		{"全部", "All"}, {"入站", "Ingress"}, {"出站", "Egress"}, {"包", "Packets"},
		{"该时间段没有流量桶", "No traffic buckets in this period"},
		{"左侧是流入本节点的邻居，右侧是从本节点流出的邻居；线与箭头表示方向，线宽表示字节数。这里是节点本地的入/出分解，不是端到端守恒量。", "Neighbors on the left flow into this node; neighbors on the right flow out. Lines and arrows show direction; width follows bytes. This is a local node view, not an end-to-end conserved total."},
		{"数量：总数 / 下线中", "Count: total / draining"},
		{"按会话创建时间归入 5 分钟桶", "Bucketed by session creation time"},
		{"可用链路", "Usable links"}, {"今日流量", "Traffic today"}, {"自生流量", "Self traffic"}, {"网外流量", "External traffic"},
		{"今日暂无流量", "No traffic today"}, {"今日暂无会话统计", "No session statistics today"},
		{"入站流量", "Ingress traffic"}, {"出站流量", "Egress traffic"},
	}
	out := html
	sort.SliceStable(pairs, func(i, j int) bool { return len(pairs[i][0]) > len(pairs[j][0]) })
	for _, p := range pairs {
		out = strings.ReplaceAll(out, p[0], p[1])
	}
	out = strings.Replace(out, `<html lang="zh">`, `<html lang="en">`, 1)
	return out
}

func i18nJSON(lang Lang) string {
	m := translations[lang]
	var b strings.Builder
	b.WriteString("{")
	first := true
	for k, v := range m {
		if !first {
			b.WriteString(",")
		}
		first = false
		b.WriteString(strconvQuote(k))
		b.WriteString(":")
		b.WriteString(strconvQuote(v))
	}
	b.WriteString("}")
	return b.String()
}

func strconvQuote(s string) string {
	// 这些文案只含常见字符，使用 JSON 安全的最小转义。
	r := strings.NewReplacer(`\`, `\\`, `"`, `\"`, "\n", `\n`, "\r", `\r`)
	return `"` + r.Replace(s) + `"`
}
