#!/usr/bin/env python3
"""Generate the CloudNet architecture diagram as SVG.

Kept as code (not a hand-edited SVG) so the layout is reproducible.
Run: python3 docs/diagrams/gen_architecture.py
"""

from pathlib import Path

W, H = 1240, 904

BG = "#ffffff"
INK = "#202124"
SUB = "#5f6368"

FONT = "'PingFang SC', 'Hiragino Sans GB', 'Microsoft YaHei', 'Helvetica Neue', Arial, sans-serif"

parts = []
parts.append(
    f'<svg xmlns="http://www.w3.org/2000/svg" width="{W}" height="{H}" '
    f'viewBox="0 0 {W} {H}" font-family="{FONT}">'
)
parts.append(
    """
<defs>
  <marker id="ag" viewBox="0 0 10 10" refX="9" refY="5" markerWidth="7" markerHeight="7" orient="auto-start-reverse">
    <path d="M 0 0 L 10 5 L 0 10 z" fill="#137333"/>
  </marker>
  <marker id="ao" viewBox="0 0 10 10" refX="9" refY="5" markerWidth="7" markerHeight="7" orient="auto-start-reverse">
    <path d="M 0 0 L 10 5 L 0 10 z" fill="#e8710a"/>
  </marker>
  <marker id="ax" viewBox="0 0 10 10" refX="9" refY="5" markerWidth="7" markerHeight="7" orient="auto-start-reverse">
    <path d="M 0 0 L 10 5 L 0 10 z" fill="#5f6368"/>
  </marker>
  <filter id="shadow" x="-5%" y="-5%" width="110%" height="115%">
    <feDropShadow dx="0" dy="2" stdDeviation="3" flood-color="#202124" flood-opacity="0.10"/>
  </filter>
</defs>
"""
)
parts.append(f'<rect x="0" y="0" width="{W}" height="{H}" fill="{BG}"/>')


def rect(x, y, w, h, fill, stroke, rx=12, dash=None, sw=1.4, shadow=True, opacity=1.0):
    d = f' stroke-dasharray="{dash}"' if dash else ""
    sh = ' filter="url(#shadow)"' if shadow else ""
    parts.append(
        f'<rect x="{x}" y="{y}" width="{w}" height="{h}" rx="{rx}" '
        f'fill="{fill}" fill-opacity="{opacity}" stroke="{stroke}" stroke-width="{sw}"{d}{sh}/>'
    )


def text(x, y, s, size=14, weight=400, color=INK, anchor="middle", opacity=1.0):
    parts.append(
        f'<text x="{x}" y="{y}" font-size="{size}" font-weight="{weight}" fill="{color}" '
        f'text-anchor="{anchor}" opacity="{opacity}">{s}</text>'
    )


def line(x1, y1, x2, y2, color, width=1.6, dash=None, marker=None, start_marker=None):
    d = f' stroke-dasharray="{dash}"' if dash else ""
    m = f' marker-end="url(#{marker})"' if marker else ""
    sm = f' marker-start="url(#{start_marker})"' if start_marker else ""
    parts.append(
        f'<line x1="{x1}" y1="{y1}" x2="{x2}" y2="{y2}" stroke="{color}" '
        f'stroke-width="{width}"{d}{m}{sm} stroke-linecap="round"/>'
    )


def path(d, color, width=1.6, dash=None, marker=None, start_marker=None):
    da = f' stroke-dasharray="{dash}"' if dash else ""
    m = f' marker-end="url(#{marker})"' if marker else ""
    sm = f' marker-start="url(#{start_marker})"' if start_marker else ""
    parts.append(
        f'<path d="{d}" fill="none" stroke="{color}" stroke-width="{width}"{da}{m}{sm} '
        f'stroke-linecap="round"/>'
    )


def edge_label(x, y, s, size=11.5, color=SUB, anchor="middle"):
    parts.append(
        f'<text x="{x}" y="{y}" font-size="{size}" fill="{color}" text-anchor="{anchor}" '
        f'style="paint-order:stroke;stroke:#ffffff;stroke-width:5px;stroke-linejoin:round">{s}</text>'
    )


# ---------------------------------------------------------------- control plane
rect(40, 30, 1160, 200, "#f5f8ff", "#c7d7f5", rx=16, dash="7 6", shadow=False)
text(62, 58, "控制面 · Control Plane", 16, 600, "#1a4fa0", anchor="start")
text(1178, 58, "仅 mgr 暴露公网 :443　|　etcd 不出网", 12, 400, "#5b7bb5", anchor="end")

# etcd
rect(110, 88, 250, 108, "#e8f0fe", "#4285f4")
text(235, 116, "etcd 集群 ×3", 17, 600, "#174ea6")
text(235, 140, "节点成员 · 服务定义", 12.5, 400, SUB)
text(235, 159, "配置 · 拓扑快照", 12.5, 400, SUB)
text(235, 181, "仅内网 :2379", 11.5, 500, "#5b7bb5")

# mgr
rect(475, 78, 300, 128, "#dbe9ff", "#1a73e8")
text(625, 108, "mgr ×3（leader 聚合）", 17, 600, "#0b4ea2")
text(625, 133, "认证鉴权 · 拓扑聚合", 12.5, 400, SUB)
text(625, 152, "证书签发 · REST / gRPC / UI", 12.5, 400, SUB)
text(625, 178, "唯一公网入口 :443（mTLS）", 12, 600, "#1a73e8")

# pki
rect(885, 88, 250, 108, "#f5e9fd", "#9334e6")
text(1010, 116, "PKI / KMS", 17, 600, "#6a1b9a")
text(1010, 140, "离线根 CA · 在线中间 CA", 12.5, 400, SUB)
text(1010, 159, "短证书 24h", 12.5, 400, SUB)
text(1010, 181, "自动轮转 · CRL", 11.5, 500, "#8e5bb5")

line(360, 142, 475, 142, "#5f6368", 1.5, "5 4", marker="ax")
edge_label(417, 132, "内网 mTLS", 11)
line(775, 142, 885, 142, "#5f6368", 1.5, "5 4", marker="ax")
edge_label(830, 132, "签发/轮转", 11)

# ---------------------------------------------------------------- data plane frame
rect(40, 262, 1160, 598, "#f6fbf7", "#cfe6d6", rx=16, dash="7 6", shadow=False)
text(62, 290, "数据面 · Data Plane", 16, 600, "#137333", anchor="start")
text(1178, 290, "全局时延矩阵 · 最小时延寻路 · fail-static", 12, 400, "#4d7a5c", anchor="end")

# ---------------------------------------------------------------- control bus (drawn above proxies)
BUS_Y = 246
line(625, 206, 625, BUS_Y, "#5f6368", 1.5, "5 4")
line(235, BUS_Y, 995, BUS_Y, "#5f6368", 1.5, "5 4")
for x in (235, 735, 995):
    line(x, BUS_Y, x, 340, "#5f6368", 1.5, "5 4")
edge_label(852, 238, "控制流：心跳 / 链路指标 / 拓扑快照", 11.5)

# ---------------------------------------------------------------- proxies
PROXY_Y, PROXY_H = 340, 90

rect(140, PROXY_Y, 190, PROXY_H, "#e6f4ea", "#137333")
text(235, 368, "proxy A", 16.5, 600, "#0b5a2a")
text(235, 391, "阿里云 · 上海", 12, 400, SUB)
text(235, 412, "QUIC :4433", 11.5, 500, "#137333")

rect(400, PROXY_Y, 170, PROXY_H, "#e6f4ea", "#137333")
text(485, 367, "proxy R 香港", 15.5, 600, "#0b5a2a")
text(485, 390, "公网 · 可作附着点", 11.5, 400, SUB)
text(485, 411, "中间转发 · 带宽配额", 10.5, 500, "#137333")

rect(640, PROXY_Y, 190, PROXY_H, "#e6f4ea", "#137333")
text(735, 368, "proxy B", 16.5, 600, "#0b5a2a")
text(735, 391, "AWS · 法兰克福", 12, 400, SUB)
text(735, 412, "QUIC :4433", 11.5, 500, "#137333")

rect(900, PROXY_Y, 190, PROXY_H, "#e6f4ea", "#137333")
text(995, 368, "proxy C", 16.5, 600, "#0b5a2a")
text(995, 391, "自建机房 · 新加坡", 11.5, 400, SUB)
text(995, 412, "QUIC :4433", 11.5, 500, "#137333")

# ---------------------------------------------------------------- endpoints
EP_Y, EP_H = 652, 84
rect(140, EP_Y, 190, EP_H, "#fef7e0", "#f9ab00")
text(235, 679, "endpoint A", 15, 600, "#8a5a00")
text(235, 700, "入口 · TCP :18080", 11.5, 400, SUB)
text(235, 720, "→ payments.api", 11, 500, "#b07a10")

rect(640, EP_Y, 190, EP_H, "#fef7e0", "#f9ab00")
text(735, 679, "endpoint B", 15, 600, "#8a5a00")
text(735, 700, "提供方 · 后端 :8080", 11.5, 400, SUB)
text(735, 720, "provider · 健康检查", 11, 500, "#b07a10")

rect(900, EP_Y, 190, EP_H, "#fef7e0", "#f9ab00")
text(995, 679, "endpoint C", 15, 600, "#8a5a00")
text(995, 700, "HTTP :8080", 11.5, 400, SUB)
text(995, 720, "L7 路由 · TLS 终止", 11, 500, "#b07a10")

# ---------------------------------------------------------------- clients / embed
rect(100, 778, 330, 72, "#f1f3f4", "#5f6368")
text(265, 806, "客户端", 16, 600, INK)
text(265, 830, "TCP / UDP / HTTP（普通协议接入）", 11.5, 400, SUB)

rect(810, 778, 330, 72, "#f5e9fd", "#9334e6")
text(975, 806, "业务进程 + embed SDK", 16, 600, "#6a1b9a")
text(975, 830, "Listen(port) / Dial(service) · 同机 UDS", 11.5, 400, SUB)

# ---------------------------------------------------------------- data links
line(330, 386, 400, 386, "#137333", 2.0, marker="ag", start_marker="ag")
edge_label(365, 373, "12ms", 11)

line(570, 386, 640, 386, "#137333", 2.0, marker="ag", start_marker="ag")
edge_label(605, 373, "28ms", 11)

line(830, 386, 900, 386, "#137333", 2.0, marker="ag", start_marker="ag")
edge_label(865, 373, "180ms", 11)

# direct A <-> B link, arc over the relay
path("M 320 340 Q 485 286 650 340", "#137333", 1.5, marker="ag", start_marker="ag")
edge_label(485, 300, "直连 210ms", 11)

# local delivery
line(235, 652, 235, 430, "#5f6368", 1.7, "2 4", marker="ax", start_marker="ax")
edge_label(262, 622, "同机 UDS", 11)

line(735, 430, 735, 652, "#5f6368", 1.7, "2 4", marker="ax", start_marker="ax")
edge_label(762, 622, "同机 UDS", 11)

line(995, 430, 995, 652, "#5f6368", 1.7, "2 4", marker="ax", start_marker="ax")
edge_label(1022, 622, "同机 UDS", 11)

# client -> endpoint A
line(235, 778, 235, 736, "#5f6368", 1.8, marker="ax")
edge_label(210, 760, "访问 :18080", 11)

# embed -> endpoint C
line(995, 778, 995, 736, "#9334e6", 1.8, "2 4", marker="ax")
edge_label(1022, 760, "UDS + fd", 11)

# routing note under the relay
text(485, 470, "入口按矩阵算路：A → R → B = 40ms", 11.5, 600, "#137333")
text(485, 490, "直连 210ms，经 R 仅 40ms；中间节点只按 hop 转发", 10.5, 400, SUB)

# ---------------------------------------------------------------- legend
LY = 884
line(62, LY, 112, LY, "#137333", 2.0, marker="ag")
text(122, LY + 4, "数据面链路（QUIC，mTLS）", 11.5, 400, SUB, anchor="start")
line(310, LY, 360, LY, "#5f6368", 1.5, "5 4", marker="ax")
text(370, LY + 4, "控制流（gRPC over mTLS）", 11.5, 400, SUB, anchor="start")
line(590, LY, 640, LY, "#5f6368", 1.8, "2 4")
text(650, LY + 4, "同机 UDS / 回退链路", 11.5, 400, SUB, anchor="start")
text(1178, LY + 4, "v0.4 · 2026-10-27", 11, 400, "#9aa0a6", anchor="end")

parts.append("</svg>")

out = Path(__file__).with_name("architecture.svg")
out.write_text("\n".join(parts), encoding="utf-8")
print(f"wrote {out} ({len(''.join(parts))} bytes)")
