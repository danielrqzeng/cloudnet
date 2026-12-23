package gateway

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"fmt"
	"net"
	"strconv"
	"sync"
	"time"

	"github.com/danielrqzeng/cloudnet/internal/clock"
	"github.com/danielrqzeng/cloudnet/internal/tunnel"
	"github.com/danielrqzeng/cloudnet/internal/types"
)

// lease 是一条 externalTraffic 能力对应的运行时租约。
// TCP/HTTP 租约持有 net.Listener，UDP 租约持有 net.PacketConn。
type lease struct {
	id      string
	owner   uint32
	cap     types.ServiceCapability
	port    uint16
	ln      net.Listener
	pc      net.PacketConn
	expires time.Time

	streamsMu sync.Mutex
	streams   map[string]transportStream
}

// leaseManager 管理 网关上由 embed LISTEN 激活的外部监听器。
// 它只绑定 externalTraffic 已声明的能力，不读取 internalTraffic。
type leaseManager struct {
	mu       sync.Mutex
	services map[string]types.ServiceCapability
	leases   map[string]*lease
	ttl      time.Duration
	renew    time.Duration
	clock    clock.Clock
	onTCP    func(*lease, net.Conn)
	onUDP    func(*lease, net.PacketConn)
	policy   types.EgressPolicy
	draining bool
}

// newLeaseManager 根据 externalTraffic 能力创建租约管理器。
func newLeaseManager(services []types.ServiceCapability, policy types.EgressPolicy, ttl, renew time.Duration, clk clock.Clock) *leaseManager {
	if clk == nil {
		clk = clock.System{}
	}
	if ttl <= 0 {
		ttl = 60 * time.Second
	}
	if renew <= 0 || renew >= ttl {
		renew = ttl / 3
	}
	m := &leaseManager{
		services: make(map[string]types.ServiceCapability, len(services)),
		leases:   make(map[string]*lease),
		ttl:      ttl,
		renew:    renew,
		clock:    clk,
		policy:   policy,
	}
	for _, svc := range services {
		if svc.EffectiveMode() != types.ServiceModeListen {
			continue
		}
		m.services[svc.ID] = svc
	}
	return m
}

// Listen 按能力声明绑定一个外部端口，并创建租约。
func (m *leaseManager) Listen(owner uint32, req tunnel.ControlRequest) tunnel.ControlResponse {
	if owner == 0 {
		return controlFailure(tunnel.ControlErrPermission, "owner node is required")
	}
	if req.CapabilityID == "" {
		return controlFailure(tunnel.ControlErrInvalidRequest, "capability_id is required")
	}
	if req.Version != 0 && req.Version != 1 {
		return controlFailure(tunnel.ControlErrInvalidRequest, "unsupported control version")
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.draining {
		return controlFailure(tunnel.ControlErrDraining, "node is draining")
	}
	svc, ok := m.services[req.CapabilityID]
	if !ok {
		return controlFailure(tunnel.ControlErrCapabilityNotFound, "capability not found")
	}
	if dir := svc.EffectiveDirection(); dir != types.AccessIn && dir != types.AccessBoth {
		return controlFailure(tunnel.ControlErrDirection, "capability does not allow inbound")
	}
	protocol := req.Protocol
	if protocol == "" {
		protocol = svc.Protocol
	}
	if !protocolMatches(svc.Protocol, protocol) {
		return controlFailure(tunnel.ControlErrProtocol, "protocol does not match capability")
	}
	port, addr, err := m.pickPort(svc, req.Port)
	if err != nil {
		return controlFailure(errorCode(err), err.Error())
	}
	expires := m.clock.Now().Add(m.ttl)
	ls := &lease{
		id:      newLeaseID(),
		owner:   owner,
		cap:     svc,
		port:    port,
		expires: expires,
	}
	if svc.Protocol == types.NetworkUDP {
		pc, err := net.ListenPacket("udp", addr)
		if err != nil {
			return controlFailure(tunnel.ControlErrPortInUse, err.Error())
		}
		ls.pc = pc
	} else {
		ln, err := net.Listen("tcp", addr)
		if err != nil {
			if isAddrInUse(err) {
				return controlFailure(tunnel.ControlErrPortInUse, err.Error())
			}
			return controlFailure(tunnel.ControlErrResource, err.Error())
		}
		ls.ln = ln
	}
	m.leases[ls.id] = ls
	if ls.ln != nil {
		go m.acceptTCP(ls)
	}
	if ls.pc != nil && m.onUDP != nil {
		go m.onUDP(ls, ls.pc)
	}
	return tunnel.ControlResponse{
		Version:    1,
		OK:         true,
		LeaseID:    ls.id,
		Port:       ls.port,
		BoundAddr:  boundAddr(ls),
		ExpiresIn:  int(m.ttl.Seconds()),
		RenewAfter: int(m.renew.Seconds()),
	}
}

// Renew 延长租约并返回新的剩余时间。
func (m *leaseManager) Renew(owner uint32, leaseID string) tunnel.ControlResponse {
	m.mu.Lock()
	defer m.mu.Unlock()
	ls, ok := m.leases[leaseID]
	if !ok || ls.owner != owner {
		return controlFailure(tunnel.ControlErrLeaseNotFound, "lease not found")
	}
	ls.expires = m.clock.Now().Add(m.ttl)
	return tunnel.ControlResponse{
		Version:    1,
		OK:         true,
		LeaseID:    ls.id,
		Port:       ls.port,
		BoundAddr:  boundAddr(ls),
		ExpiresIn:  int(m.ttl.Seconds()),
		RenewAfter: int(m.renew.Seconds()),
	}
}

// Release 关闭租约对应的监听器。
func (m *leaseManager) Release(owner uint32, leaseID string) tunnel.ControlResponse {
	m.mu.Lock()
	ls, ok := m.leases[leaseID]
	if !ok || ls.owner != owner {
		m.mu.Unlock()
		return controlFailure(tunnel.ControlErrLeaseNotFound, "lease not found")
	}
	delete(m.leases, leaseID)
	m.mu.Unlock()
	closeLease(ls)
	return tunnel.ControlResponse{Version: 1, OK: true, LeaseID: leaseID}
}

// Close 关闭所有租约。
func (m *leaseManager) Close() {
	m.mu.Lock()
	list := make([]*lease, 0, len(m.leases))
	for _, ls := range m.leases {
		list = append(list, ls)
	}
	m.leases = make(map[string]*lease)
	m.mu.Unlock()
	for _, ls := range list {
		closeLease(ls)
	}
}

// cleanup 定期回收过期租约。
func (m *leaseManager) cleanup(ctx context.Context) {
	interval := m.ttl / 3
	if interval < time.Second {
		interval = time.Second
	}
	ticker := time.NewTicker(interval)
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
			m.expire()
		}
	}
}

func (m *leaseManager) expire() {
	now := m.clock.Now()
	m.mu.Lock()
	var expired []*lease
	for id, ls := range m.leases {
		if now.After(ls.expires) {
			delete(m.leases, id)
			expired = append(expired, ls)
		}
	}
	m.mu.Unlock()
	for _, ls := range expired {
		closeLease(ls)
	}
}

func (m *leaseManager) acceptTCP(ls *lease) {
	for {
		conn, err := ls.ln.Accept()
		if err != nil {
			return
		}
		if m.Draining() || m.onTCP == nil {
			_ = conn.Close()
			continue
		}
		go m.onTCP(ls, conn)
	}
}

// SetDraining 控制是否继续接受新的外部 TCP/UDP 流量。已建立的流不受影响。
func (m *leaseManager) SetDraining(v bool) {
	m.mu.Lock()
	m.draining = v
	m.mu.Unlock()
}

// Draining 返回当前是否拒绝新流量。
func (m *leaseManager) Draining() bool {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.draining
}

// pickPort 在能力的端口范围内选择一个可用端口。
// reqPort 为 0 时从范围起点开始逐个尝试，否则必须是范围内端口。
func (m *leaseManager) pickPort(svc types.ServiceCapability, reqPort uint16) (uint16, string, error) {
	bind := svc.BindIP
	if bind == "" {
		bind = "0.0.0.0"
	}
	if reqPort != 0 {
		if !portInRanges(reqPort, svc.Ports) {
			return 0, "", &leaseError{code: tunnel.ControlErrPortNotAllowed, msg: "port is not allowed by capability"}
		}
		return reqPort, net.JoinHostPort(bind, strconv.Itoa(int(reqPort))), nil
	}
	for _, pr := range svc.Ports {
		for p := int(pr.Start); p <= int(pr.End); p++ {
			addr := net.JoinHostPort(bind, strconv.Itoa(p))
			ln, err := net.Listen("tcp", addr)
			if err != nil {
				continue
			}
			_ = ln.Close()
			return uint16(p), addr, nil
		}
	}
	return 0, "", &leaseError{code: tunnel.ControlErrPortInUse, msg: "no free port in capability range"}
}

func portInRanges(port uint16, ranges []types.PortRange) bool {
	for _, pr := range ranges {
		if port >= pr.Start && port <= pr.End {
			return true
		}
	}
	return false
}

func protocolMatches(capability, requested string) bool {
	if requested == "" {
		return true
	}
	if capability == requested {
		return true
	}
	// http 使用 TCP 端口空间，控制面允许 embed 用 http 申请。
	return capability == types.ServiceHTTP && requested == types.TransportTCP
}

func boundAddr(ls *lease) string {
	if ls.ln != nil {
		return ls.ln.Addr().String()
	}
	if ls.pc != nil {
		return ls.pc.LocalAddr().String()
	}
	return ""
}

func closeLease(ls *lease) {
	if ls.ln != nil {
		_ = ls.ln.Close()
	}
	if ls.pc != nil {
		_ = ls.pc.Close()
	}
	ls.streamsMu.Lock()
	streams := ls.streams
	ls.streams = nil
	ls.streamsMu.Unlock()
	for _, s := range streams {
		_ = s.Close()
	}
}

func (ls *lease) addStream(key string, stream transportStream) {
	ls.streamsMu.Lock()
	if ls.streams == nil {
		ls.streams = make(map[string]transportStream)
	}
	ls.streams[key] = stream
	ls.streamsMu.Unlock()
}

func (ls *lease) removeStream(key string) {
	ls.streamsMu.Lock()
	delete(ls.streams, key)
	ls.streamsMu.Unlock()
}

type leaseError struct {
	code string
	msg  string
}

func (e *leaseError) Error() string { return e.msg }

func errorCode(err error) string {
	if le, ok := err.(*leaseError); ok {
		return le.code
	}
	return tunnel.ControlErrResource
}

func isAddrInUse(err error) bool {
	if err == nil {
		return false
	}
	return contains(err.Error(), "address already in use")
}

func contains(s, sub string) bool {
	for i := 0; i+len(sub) <= len(s); i++ {
		if s[i:i+len(sub)] == sub {
			return true
		}
	}
	return false
}

func controlFailure(code, msg string) tunnel.ControlResponse {
	return tunnel.ControlResponse{Version: 1, OK: false, Code: code, Error: msg}
}

func newLeaseID() string {
	var b [8]byte
	if _, err := rand.Read(b[:]); err == nil {
		return "ls-" + hex.EncodeToString(b[:])
	}
	return fmt.Sprintf("ls-%d", time.Now().UnixNano())
}

// Connect 使用 网关的出口能力建立到 embed 指定目标的连接。
// TCP/HTTP 返回流连接；UDP 返回已 connect 的 UDP socket，packet=true。
// 只接受 IP:port 目标，不接受域名；源端口必须落在能力的本地端口范围内。
func (m *leaseManager) Connect(owner uint32, req tunnel.ControlRequest) (tunnel.ControlResponse, net.Conn, bool) {
	if owner == 0 {
		return controlFailure(tunnel.ControlErrPermission, "owner node is required"), nil, false
	}
	m.mu.Lock()
	if m.draining {
		m.mu.Unlock()
		return controlFailure(tunnel.ControlErrDraining, "node is draining"), nil, false
	}
	svc, ok := m.services[req.CapabilityID]
	m.mu.Unlock()
	if !ok {
		return controlFailure(tunnel.ControlErrCapabilityNotFound, "capability not found"), nil, false
	}
	if dir := svc.EffectiveDirection(); dir != types.AccessOut && dir != types.AccessBoth {
		return controlFailure(tunnel.ControlErrDirection, "capability does not allow outbound"), nil, false
	}
	protocol := req.Protocol
	if protocol == "" {
		protocol = svc.Protocol
	}
	if !protocolMatches(svc.Protocol, protocol) {
		return controlFailure(tunnel.ControlErrProtocol, "protocol does not match capability"), nil, false
	}
	host, portStr, err := net.SplitHostPort(req.Target)
	if err != nil {
		return controlFailure(tunnel.ControlErrTargetInvalid, "target must be IP:port"), nil, false
	}
	ip := net.ParseIP(host)
	if ip == nil || ip.IsUnspecified() || ip.IsMulticast() {
		return controlFailure(tunnel.ControlErrTargetInvalid, "target must be a unicast IP:port"), nil, false
	}
	port, err := strconv.Atoi(portStr)
	if err != nil || port < 1 || port > 65535 {
		return controlFailure(tunnel.ControlErrTargetInvalid, "target port is invalid"), nil, false
	}
	if !m.policy.Allows(ip, port) {
		return controlFailure(tunnel.ControlErrPermission, "target is not allowed by egress policy"), nil, false
	}
	source := int(req.SourcePort)
	if source != 0 && !portInRanges(req.SourcePort, svc.Ports) {
		return controlFailure(tunnel.ControlErrPortNotAllowed, "source port is not allowed by capability"), nil, false
	}
	udp := protocol == types.NetworkUDP
	if source == 0 {
		source = m.pickSourcePort(svc, udp)
		if source == 0 {
			return controlFailure(tunnel.ControlErrResource, "no free source port in capability range"), nil, false
		}
	}
	bind := svc.BindIP
	if bind == "" {
		bind = "0.0.0.0"
	}
	if udp {
		local, err := net.ResolveUDPAddr("udp", net.JoinHostPort(bind, strconv.Itoa(source)))
		if err != nil {
			return controlFailure(tunnel.ControlErrTargetInvalid, err.Error()), nil, true
		}
		remote, err := net.ResolveUDPAddr("udp", req.Target)
		if err != nil {
			return controlFailure(tunnel.ControlErrTargetInvalid, err.Error()), nil, true
		}
		conn, err := net.DialUDP("udp", local, remote)
		if err != nil {
			if isAddrInUse(err) {
				return controlFailure(tunnel.ControlErrPortInUse, err.Error()), nil, true
			}
			return controlFailure(tunnel.ControlErrTargetInvalid, err.Error()), nil, true
		}
		return tunnel.ControlResponse{Version: 1, OK: true, BoundAddr: conn.LocalAddr().String()}, conn, true
	}
	local := &net.TCPAddr{Port: source}
	if svc.BindIP != "" {
		local.IP = net.ParseIP(svc.BindIP)
	}
	dialer := &net.Dialer{LocalAddr: local, Timeout: 5 * time.Second}
	conn, err := dialer.Dial("tcp", req.Target)
	if err != nil {
		if isAddrInUse(err) {
			return controlFailure(tunnel.ControlErrPortInUse, err.Error()), nil, false
		}
		return controlFailure(tunnel.ControlErrTargetInvalid, err.Error()), nil, false
	}
	return tunnel.ControlResponse{Version: 1, OK: true, BoundAddr: conn.LocalAddr().String()}, conn, false
}

// pickSourcePort 在能力范围内找一个可绑定的本地源端口。
func (m *leaseManager) pickSourcePort(svc types.ServiceCapability, udp bool) int {
	bind := svc.BindIP
	if bind == "" {
		bind = "0.0.0.0"
	}
	network := "tcp"
	if udp {
		network = "udp"
	}
	for _, pr := range svc.Ports {
		for p := int(pr.Start); p <= int(pr.End); p++ {
			ln, err := net.ListenPacket(network, net.JoinHostPort(bind, strconv.Itoa(p)))
			if err != nil {
				continue
			}
			_ = ln.Close()
			return p
		}
	}
	return 0
}
