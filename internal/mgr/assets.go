package mgr

import (
	_ "embed"
	"net/http"
)

// 拓扑页的分层 SVG 渲染器。页面不依赖 Mermaid 的自动布局，因为双向边
// 会让 dagre 把分组顺序排乱；Mermaid 只用于下载的 Markdown。
//
//go:embed assets/topology.js
var topologyJS []byte

func (s *Server) topologyAsset(w http.ResponseWriter, _ *http.Request) {
	w.Header().Set("Content-Type", "application/javascript; charset=utf-8")
	w.Header().Set("Cache-Control", "no-cache")
	_, _ = w.Write(topologyJS)
}

// 流量页的交互脚本：小时热力图、5 分钟桶、流向矩阵与节点流量流向面板。
//
//go:embed assets/traffic.js
var trafficJS []byte

func (s *Server) trafficAsset(w http.ResponseWriter, _ *http.Request) {
	w.Header().Set("Content-Type", "application/javascript; charset=utf-8")
	w.Header().Set("Cache-Control", "no-cache")
	_, _ = w.Write(trafficJS)
}

// 会话页的交互脚本：合并会话列表、方向详情与 5 秒流量稳定性图。
//
//go:embed assets/sessions.js
var sessionsJS []byte

func (s *Server) sessionsAsset(w http.ResponseWriter, _ *http.Request) {
	w.Header().Set("Content-Type", "application/javascript; charset=utf-8")
	w.Header().Set("Cache-Control", "no-cache")
	_, _ = w.Write(sessionsJS)
}

// 共享的前端 API helper：生成 POST 信封、解包响应并统一处理 401 登录跳转。
//
//go:embed assets/api.js
var apiJS []byte

func (s *Server) apiJSAsset(w http.ResponseWriter, _ *http.Request) {
	w.Header().Set("Content-Type", "application/javascript; charset=utf-8")
	w.Header().Set("Cache-Control", "no-cache")
	_, _ = w.Write(apiJS)
}
