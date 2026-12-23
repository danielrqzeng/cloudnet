package node

import (
	"context"
	"net"
	"strconv"
	"strings"

	"github.com/danielrqzeng/cloudnet/internal/model"
	"github.com/danielrqzeng/cloudnet/internal/proxy"
	"github.com/danielrqzeng/cloudnet/internal/registry"
	"github.com/danielrqzeng/cloudnet/internal/types"
)

// Discovery 监听注册表变化，并对每个具有可用地址的其他节点调用 add。
// 该回调应当是幂等的。
type Discovery struct {
	registry      registry.Registry
	self          uint32
	selfLabels    map[string]string
	add           func(index uint32, addr string)
	addCandidates func(index uint32, cands []proxy.Candidate)
	remove        func(index uint32)
	known         map[string]uint32
}

// NewDiscovery 创建一个简单的对等节点发现监听器。
func NewDiscovery(reg registry.Registry, self uint32, add func(uint32, string)) *Discovery {
	return &Discovery{
		registry: reg,
		self:     self,
		add:      add,
		known:    make(map[string]uint32),
	}
}

// NewDiscoveryCandidates 启用私网优先的候选地址选择。
func NewDiscoveryCandidates(reg registry.Registry, self uint32, selfLabels map[string]string, add func(uint32, []proxy.Candidate)) *Discovery {
	return NewDiscoveryCandidatesWithRemove(reg, self, selfLabels, add, nil)
}

// NewDiscoveryCandidatesWithRemove 创建一个带删除回调的候选地址监听器。
func NewDiscoveryCandidatesWithRemove(reg registry.Registry, self uint32, selfLabels map[string]string, add func(uint32, []proxy.Candidate), remove func(uint32)) *Discovery {
	return &Discovery{
		registry:      reg,
		self:          self,
		selfLabels:    selfLabels,
		addCandidates: add,
		remove:        remove,
		known:         make(map[string]uint32),
	}
}

// Run 消费注册表快照和后续变化，直到 ctx 被取消。
func (d *Discovery) Run(ctx context.Context) {
	events, err := d.registry.WatchNodes(ctx, nil)
	if err != nil {
		return
	}
	for ev := range events {
		switch ev.Type {
		case registry.EventDelete:
			d.removeID(ev.Node.ID)
		case registry.EventPut:
			d.apply([]model.NodeRegistration{ev.Node})
		}
	}
}

func (d *Discovery) removeID(id string) {
	if id == "" {
		return
	}
	idx, ok := d.known[id]
	if !ok {
		return
	}
	delete(d.known, id)
	if d.remove != nil {
		d.remove(idx)
	}
}

func (d *Discovery) apply(regs []model.NodeRegistration) {
	for _, r := range regs {
		d.applyOne(r)
	}
}

func (d *Discovery) applyOne(r model.NodeRegistration) {
	d.known[r.ID] = r.Index
	if r.Index == 0 || r.Index == d.self {
		return
	}
	// 只有代理参与数据面候选；embed、mgr 等不能作为下一跳。
	if r.Type != "" && r.Type != types.NodeTypeProxy {
		return
	}
	if r.Inner.ExternalAddr == "" && r.Inner.InternalAddr == "" &&
		r.Inner.WSExternalAddr == "" && r.Inner.WSInternalAddr == "" &&
		r.ExternalIP == "" && r.InternalIP == "" && len(r.Access) == 0 {
		return
	}
	peerLabels := r.Labels
	if r.Region != "" && peerLabels["region"] == "" {
		peerLabels = copyLabels(peerLabels)
		peerLabels["region"] = r.Region
	}
	if !d.allow(peerLabels) {
		return
	}
	r.Labels = peerLabels
	if d.addCandidates != nil {
		cands := candidatesFor(d.selfLabels, r)
		if len(cands) > 0 {
			d.addCandidates(r.Index, cands)
		}
		return
	}
	d.add(r.Index, r.Inner.ExternalAddr)
}

func (d *Discovery) allow(peerLabels map[string]string) bool {
	// 未配置 region：保留旧的全连接行为。
	if d.selfLabels["region"] == "" {
		return true
	}
	if sameRegion(d.selfLabels, peerLabels) {
		return true
	}
	return peerLabels["transit"] == "true"
}

func sameRegion(a, b map[string]string) bool {
	if a["region"] == "" || b["region"] == "" {
		return false
	}
	if a["provider"] != "" && b["provider"] != "" && a["provider"] != b["provider"] {
		return false
	}
	return a["region"] == b["region"]
}

// accessCandidates 按 internalTraffic 的协议和端口范围生成候选地址。
// 内网 IP 先试，公网 IP 后试；同一地址不会重复加入。
func accessCandidates(selfLabels map[string]string, reg model.NodeRegistration) []proxy.Candidate {
	if len(reg.Access) == 0 || (reg.InternalIP == "" && reg.ExternalIP == "") {
		return nil
	}
	// 只有明确属于不同 provider/region/network 时才跳过内网地址；
	// 未配置这些标签时仍然优先尝试内网 IP，连不上再走公网。
	useInternal := reg.InternalIP != ""
	for _, k := range []string{"provider", "region", "network"} {
		if selfLabels[k] != "" && reg.Labels[k] != "" && selfLabels[k] != reg.Labels[k] {
			useInternal = false
			break
		}
	}
	var out []proxy.Candidate
	seen := make(map[string]struct{})
	add := func(protocol, ip, scope string, port uint16, cost float64) {
		if ip == "" {
			return
		}
		addr := net.JoinHostPort(ip, strconv.Itoa(int(port)))
		key := protocol + "|" + scope + "|" + addr
		if _, ok := seen[key]; ok {
			return
		}
		seen[key] = struct{}{}
		out = append(out, proxy.Candidate{
			Addr:      addr,
			Scope:     scope,
			Transport: protocol,
			Cost:      cost,
		})
	}
	for _, a := range reg.Access {
		if a.Direction != types.AccessIn && a.Direction != types.AccessBoth {
			continue
		}
		switch a.Protocol {
		case types.NetworkTCP, types.TransportQUIC, types.TransportWS:
		default:
			continue
		}
		for _, r := range a.Ports {
			for port := int(r.Start); port <= int(r.End); port++ {
				if useInternal {
					add(a.Protocol, reg.InternalIP, "private", uint16(port), 0)
				}
				add(a.Protocol, reg.ExternalIP, "public", uint16(port), 1)
			}
		}
	}
	return out
}

func candidatesFor(selfLabels map[string]string, reg model.NodeRegistration) []proxy.Candidate {
	// 新注册记录把连接方式写在 Access 中，地址由 IP 和协议端口拼成：
	// 内网地址优先，公网地址兜底。旧记录没有 Access 时才回退到 Inner。
	if cands := accessCandidates(selfLabels, reg); len(cands) > 0 {
		return cands
	}
	transports := transportsFor(reg.Labels["transports"])
	var allowed []string
	for _, tr := range transports {
		if reg.AllowsInbound(tr) {
			allowed = append(allowed, tr)
		}
	}
	transports = allowed
	if len(transports) == 0 {
		return nil
	}
	baseTransports := make([]string, 0, len(transports))
	wsAllowed := false
	for _, tr := range transports {
		switch tr {
		case types.TransportWS:
			wsAllowed = true
		default:
			baseTransports = append(baseTransports, tr)
		}
	}
	var out []proxy.Candidate
	add := func(addr, scope string, cost float64) {
		if addr == "" {
			return
		}
		for _, tr := range baseTransports {
			out = append(out, proxy.Candidate{
				Addr:      addr,
				Scope:     scope,
				Transport: tr,
				Cost:      cost,
			})
		}
	}
	if reg.Inner.InternalAddr != "" && sameNetwork(selfLabels, reg.Labels) {
		add(reg.Inner.InternalAddr, "private", 0)
	}
	add(reg.Inner.ExternalAddr, "public", 1)
	if wsAllowed && reg.Inner.WSInternalAddr != "" && sameNetwork(selfLabels, reg.Labels) {
		out = append(out, proxy.Candidate{
			Addr:      reg.Inner.WSInternalAddr,
			Scope:     "private",
			Transport: types.TransportWS,
			Cost:      0,
		})
	}
	if wsAllowed && reg.Inner.WSExternalAddr != "" {
		out = append(out, proxy.Candidate{
			Addr:      reg.Inner.WSExternalAddr,
			Scope:     "public",
			Transport: types.TransportWS,
			Cost:      1,
		})
	}
	return out
}

func transportsFor(label string) []string {
	hasQ, hasT, hasWS := false, false, false
	for _, part := range strings.Split(label, ",") {
		switch strings.TrimSpace(part) {
		case types.TransportQUIC:
			hasQ = true
		case types.TransportTCP:
			hasT = true
		case types.TransportBoth:
			hasQ, hasT = true, true
		case types.TransportAll:
			hasQ, hasT, hasWS = true, true, true
		case types.TransportWS:
			hasWS = true
		}
	}
	var out []string
	if hasQ {
		out = append(out, types.TransportQUIC)
	}
	if hasT {
		out = append(out, types.TransportTCP)
	}
	if hasWS {
		out = append(out, types.TransportWS)
	}
	if len(out) == 0 {
		return []string{types.TransportQUIC}
	}
	return out
}

func sameNetwork(a, b map[string]string) bool {
	for _, k := range []string{"provider", "region", "network"} {
		if a[k] == "" || a[k] != b[k] {
			return false
		}
	}
	return true
}

// copyLabels 返回标签 map 的浅拷贝，避免修改注册表反序列化结果。
func copyLabels(in map[string]string) map[string]string {
	out := make(map[string]string, len(in)+1)
	for k, v := range in {
		out[k] = v
	}
	return out
}
