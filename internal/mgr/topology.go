package mgr

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"sort"
	"strings"
	"time"

	"github.com/danielrqzeng/cloudnet/internal/configstore"
	"github.com/danielrqzeng/cloudnet/internal/model"
)

// topologyEdge 是 mgr 读取到的一条有向链路。
type topologyEdge struct {
	From      uint32  `json:"from"`
	To        uint32  `json:"to"`
	FromLabel string  `json:"from_label,omitempty"`
	ToLabel   string  `json:"to_label,omitempty"`
	RTTms     float64 `json:"rtt_ms"`
	Loss      float64 `json:"loss"`
	Jitter    float64 `json:"jitter"`
	Cost      float64 `json:"cost"`
	// Updated 是发布方写入的 UnixNano 时间戳；租约后端只用于展示。
	Updated int64 `json:"updated,omitempty"`
}

type topologySnapshot struct {
	Version     int                      `json:"version"`
	GeneratedAt time.Time                `json:"generated_at"`
	Nodes       []model.NodeRegistration `json:"nodes"`
	Edges       []topologyEdge           `json:"edges"`
	Markdown    string                   `json:"markdown"`
}

// topologyEdges 读取每个节点发布的有向边。
//
// etcd 和 MemoryKV 都实现了 configstore.LeaseKV，边挂在 TTL=3×探测间隔
// 的租约上，崩溃后由后端删除；只有不支持租约的 KV 才按 Updated 兜底过滤。
func (s *Server) topologyEdges(ctx context.Context) ([]topologyEdge, error) {
	if s.topologyKV == nil || s.topologyPrefix == "" {
		return nil, nil
	}
	prefix := s.topologyPrefix + "/topology/matrix/"
	values, err := s.topologyKV.List(ctx, prefix)
	if err != nil {
		return nil, err
	}
	_, leaseBacked := s.topologyKV.(configstore.LeaseKV)
	now := time.Now()
	edges := make([]topologyEdge, 0, len(values))
	for key, raw := range values {
		if !strings.HasPrefix(key, prefix) {
			continue
		}
		var e topologyEdge
		if err := json.Unmarshal([]byte(raw), &e); err != nil {
			continue
		}
		if e.From == 0 || e.To == 0 || e.From == e.To {
			continue
		}
		if !leaseBacked && e.Updated > 0 {
			if now.Sub(time.Unix(0, e.Updated)) > 30*time.Second {
				continue
			}
		}
		edges = append(edges, e)
	}
	sort.Slice(edges, func(i, j int) bool {
		if edges[i].From != edges[j].From {
			return edges[i].From < edges[j].From
		}
		return edges[i].To < edges[j].To
	})
	return edges, nil
}

func (s *Server) topologySnapshot(ctx context.Context) (topologySnapshot, error) {
	edges, err := s.topologyEdges(ctx)
	if err != nil {
		return topologySnapshot{}, err
	}
	nodes, err := s.store.ListNodes(ctx, nil)
	if err != nil {
		return topologySnapshot{}, err
	}
	nodes = withTopologySyntheticNodes(nodes, edges)
	byIndex := make(map[uint32]model.NodeRegistration, len(nodes))
	for _, n := range nodes {
		byIndex[n.Index] = n
	}
	for i := range edges {
		edges[i].FromLabel = topologyEdgeLabel(edges[i].From, byIndex)
		edges[i].ToLabel = topologyEdgeLabel(edges[i].To, byIndex)
	}
	// 按“节点对”而不是单方向过滤：只要一个方向成功，就把反方向也
	// 留在图里，合并成双向边。否则只剩下的失败方向会把 Mermaid
	// 的分组顺序拉反，页面看起来像 endpoint 在 proxy 左边。
	// 100% 丢包的方向仍保留在 JSON edges 里供诊断，但不出现在图/Markdown。
	type pair [2]uint32
	success := make(map[pair]bool, len(edges))
	for _, e := range edges {
		if e.Loss < 1 {
			success[pair{min(e.From, e.To), max(e.From, e.To)}] = true
		}
	}
	graphEdges := make([]topologyEdge, 0, len(edges))
	for _, e := range edges {
		if success[pair{min(e.From, e.To), max(e.From, e.To)}] {
			graphEdges = append(graphEdges, e)
		}
	}
	sort.Slice(nodes, func(i, j int) bool { return nodes[i].Index < nodes[j].Index })
	return topologySnapshot{
		Version:     1,
		GeneratedAt: time.Now().UTC(),
		Nodes:       nodes,
		Edges:       edges,
		Markdown:    topologyMermaid(nodes, graphEdges, time.Now()),
	}, nil
}

func topologyEdgeLabel(id uint32, byIndex map[uint32]model.NodeRegistration) string {
	typ := ""
	if n, ok := byIndex[id]; ok {
		typ = n.Type
	}
	if typ == "" {
		typ = topologyNodeType(id)
	}
	return fmt.Sprintf("%s-%d", typ, id)
}

// withTopologySyntheticNodes 为只有链路、没有 registry 记录的节点补最小展示记录。
// embed 通过 EdgeLink 参与拓扑但不一定写 nodes/*；调用方负责按 Index 排序。
func withTopologySyntheticNodes(nodes []model.NodeRegistration, edges []topologyEdge) []model.NodeRegistration {
	out := append([]model.NodeRegistration(nil), nodes...)
	known := make(map[uint32]struct{}, len(nodes))
	for _, n := range out {
		known[n.Index] = struct{}{}
	}
	for _, e := range edges {
		for _, id := range []uint32{e.From, e.To} {
			if _, ok := known[id]; ok || id == 0 {
				continue
			}
			known[id] = struct{}{}
			typ := topologyNodeType(id)
			out = append(out, model.NodeRegistration{
				ID:    fmt.Sprintf("%s-%d", typ, id),
				Index: id,
				Type:  typ,
			})
		}
	}
	return out
}

func (s *Server) topology(w http.ResponseWriter, r *http.Request) {
	snap, err := s.topologySnapshot(r.Context())
	if err != nil {
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}
	w.Header().Set("Cache-Control", "no-store")
	writeJSON(w, http.StatusOK, snap)
}

func (s *Server) topologyMarkdown(w http.ResponseWriter, r *http.Request) {
	snap, err := s.topologySnapshot(r.Context())
	if err != nil {
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}
	w.Header().Set("Content-Type", "text/markdown; charset=utf-8")
	w.Header().Set("Cache-Control", "no-store")
	_, _ = w.Write([]byte(snap.Markdown))
}

// topologyMermaid 生成可直接交给 Markdown/Mermaid 的有向图。
// 按 embed / proxy / endpoint / mgr 分组，组的顺序固定为从左到右。
func topologyMermaid(nodes []model.NodeRegistration, edges []topologyEdge, now time.Time) string {
	var b strings.Builder
	b.WriteString("%% CloudNet topology\n")
	b.WriteString("%% generated: ")
	b.WriteString(now.UTC().Format(time.RFC3339))
	b.WriteString("\n")
	b.WriteString("graph LR\n")

	byIndex := make(map[uint32]model.NodeRegistration, len(nodes))
	for _, n := range nodes {
		byIndex[n.Index] = n
	}
	classOf := make(map[uint32]string, len(nodes))
	groups := []struct {
		key   string
		label string
		ids   []uint32
	}{
		{"embed", "embed", nil},
		{"proxy", "proxy", nil},
		{"endpoint", "endpoint", nil},
		{"mgr", "mgr", nil},
		{"other", "other", nil},
	}
	groupIndex := map[string]int{"embed": 0, "proxy": 1, "endpoint": 2, "mgr": 3}

	addNode := func(id uint32) {
		if id == 0 {
			return
		}
		class := mermaidClass(byIndex[id].Type)
		classOf[id] = class
		gi, ok := groupIndex[class]
		if !ok {
			gi = 4
		}
		groups[gi].ids = append(groups[gi].ids, id)
	}

	sortedNodes := append([]model.NodeRegistration(nil), nodes...)
	sort.Slice(sortedNodes, func(i, j int) bool { return sortedNodes[i].Index < sortedNodes[j].Index })
	for _, n := range sortedNodes {
		addNode(n.Index)
	}
	for _, e := range edges {
		for _, id := range []uint32{e.From, e.To} {
			if _, ok := classOf[id]; !ok {
				addNode(id)
			}
		}
	}
	if len(classOf) == 0 {
		b.WriteString("  empty[\"暂无拓扑数据\"]\n")
		return b.String()
	}

	for _, g := range groups {
		if len(g.ids) == 0 {
			continue
		}
		sort.Slice(g.ids, func(i, j int) bool { return g.ids[i] < g.ids[j] })
		fmt.Fprintf(&b, "  subgraph g_%s[%q]\n", g.key, g.label)
		b.WriteString("    direction TB\n")
		for _, id := range g.ids {
			fmt.Fprintf(&b, "    n%d[%q]\n", id, fmt.Sprint(id))
		}
		b.WriteString("  end\n")
	}

	// 用不可见连线固定分组顺序。Mermaid 默认按边关系排版，仅靠 subgraph
	// 声明顺序不能保证 embed 在左、endpoint 在右。
	var layerIDs []string
	for _, g := range groups {
		if len(g.ids) > 0 {
			layerIDs = append(layerIDs, "g_"+g.key)
		}
	}
	for i := 1; i < len(layerIDs); i++ {
		fmt.Fprintf(&b, "  %s ~~~ %s\n", layerIDs[i-1], layerIDs[i])
	}

	// 每条有向边单独输出：双向链路就是两条有向边，不合并。这样页面上
	// 能分别看到 a→b 和 b→a 的 RTT，颜色由起点类型决定。
	edgeIndex := 0
	for _, e := range edges {
		if e.Loss >= 1 {
			continue
		}
		color := mermaidEdgeColor(classOf[e.From])
		label := fmt.Sprintf("%.2fms", e.RTTms)
		fmt.Fprintf(&b, "  n%d -->|%s| n%d\n", e.From, mermaidLabel(label), e.To)
		fmt.Fprintf(&b, "  linkStyle %d stroke:%s,color:%s,stroke-width:1.8px;\n", edgeIndex, color, color)
		edgeIndex++
	}

	// classDef 放在最后；Mermaid 允许先使用 class 再定义样式。
	b.WriteString("  classDef proxy fill:#e8f0fe,stroke:#1a73e8,color:#0b3d91;\n")
	b.WriteString("  classDef endpoint fill:#e6f4ea,stroke:#188038,color:#0d652d;\n")
	b.WriteString("  classDef embed fill:#fef7e0,stroke:#f9ab00,color:#7a5900;\n")
	b.WriteString("  classDef mgr fill:#f3e8fd,stroke:#9334e6,color:#5b1d8f;\n")
	b.WriteString("  classDef unknown fill:#f1f3f4,stroke:#5f6368,color:#3c4043;\n")
	classes := make([]uint32, 0, len(classOf))
	for id := range classOf {
		classes = append(classes, id)
	}
	sort.Slice(classes, func(i, j int) bool { return classes[i] < classes[j] })
	for _, id := range classes {
		fmt.Fprintf(&b, "  class n%d %s;\n", id, classOf[id])
	}
	return b.String()
}

func topologyNodeType(index uint32) string {
	switch {
	case index >= 1 && index <= 99:
		return "endpoint"
	case index >= 100 && index <= 199:
		return "proxy"
	case index >= 200 && index <= 299:
		return "embed"
	case index >= 300 && index <= 399:
		return "mgr"
	default:
		return "unknown"
	}
}

func mermaidEdgeColor(class string) string {
	switch class {
	case "embed":
		return "#d97706"
	case "proxy":
		return "#1a73e8"
	case "endpoint":
		return "#188038"
	case "mgr":
		return "#9334e6"
	default:
		return "#5f6368"
	}
}

func mermaidClass(typ string) string {
	switch typ {
	case "proxy":
		return "proxy"
	case "endpoint":
		return "endpoint"
	case "embed":
		return "embed"
	case "mgr":
		return "mgr"
	default:
		return "unknown"
	}
}

// mermaidLabel 去掉会破坏 Mermaid 语法/HTML 标签的字符。
func mermaidLabel(s string) string {
	s = strings.ReplaceAll(s, "\r", " ")
	s = strings.ReplaceAll(s, "\n", " ")
	s = strings.ReplaceAll(s, `"`, "'")
	s = strings.ReplaceAll(s, "|", "/")
	s = strings.ReplaceAll(s, "[", "(")
	s = strings.ReplaceAll(s, "]", ")")
	return strings.TrimSpace(s)
}

func min(a, b uint32) uint32 {
	if a < b {
		return a
	}
	return b
}

func max(a, b uint32) uint32 {
	if a > b {
		return a
	}
	return b
}
