package endpoint

import (
	"net"
	"testing"
	"time"

	"github.com/danielrqzeng/cloudnet/internal/tunnel"
	"github.com/danielrqzeng/cloudnet/internal/types"
)

func freeTCPPort(t *testing.T) uint16 {
	t.Helper()
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	port := uint16(ln.Addr().(*net.TCPAddr).Port)
	_ = ln.Close()
	return port
}

func TestLeaseListenRenewRelease(t *testing.T) {
	port := freeTCPPort(t)
	m := newLeaseManager([]types.ServiceCapability{{
		ID:        "http-test",
		Protocol:  types.ServiceHTTP,
		Direction: types.AccessIn,
		BindIP:    "127.0.0.1",
		Ports:     []types.PortRange{{Start: port, End: port}},
	}}, types.EgressPolicy{}, time.Minute, 20*time.Second, nil)
	defer m.Close()
	accepted := make(chan net.Conn, 1)
	m.onTCP = func(_ *lease, conn net.Conn) { accepted <- conn }

	resp := m.Listen(7, tunnel.ControlRequest{
		Version:      1,
		Op:           tunnel.ControlListen,
		CapabilityID: "http-test",
		Protocol:     types.TransportTCP,
	})
	if !resp.OK {
		t.Fatalf("listen failed: %+v", resp)
	}
	if resp.Port != port || resp.LeaseID == "" {
		t.Fatalf("unexpected response: %+v", resp)
	}
	conn, err := net.Dial("tcp", resp.BoundAddr)
	if err != nil {
		t.Fatal(err)
	}
	select {
	case got := <-accepted:
		_ = got.Close()
	case <-time.After(2 * time.Second):
		t.Fatal("listener did not accept")
	}
	_ = conn.Close()

	renew := m.Renew(7, resp.LeaseID)
	if !renew.OK || renew.LeaseID != resp.LeaseID {
		t.Fatalf("renew failed: %+v", renew)
	}
	if rel := m.Release(7, resp.LeaseID); !rel.OK {
		t.Fatalf("release failed: %+v", rel)
	}
	if _, err := net.DialTimeout("tcp", resp.BoundAddr, 200*time.Millisecond); err == nil {
		t.Fatal("listener still accepts after release")
	}
}

func TestLeaseRejectsInvalidRequests(t *testing.T) {
	port := freeTCPPort(t)
	m := newLeaseManager([]types.ServiceCapability{
		{
			ID:        "in-tcp",
			Protocol:  types.TransportTCP,
			Direction: types.AccessIn,
			BindIP:    "127.0.0.1",
			Ports:     []types.PortRange{{Start: port, End: port}},
		},
		{
			ID:        "out-udp",
			Protocol:  types.NetworkUDP,
			Direction: types.AccessOut,
			BindIP:    "127.0.0.1",
			Ports:     []types.PortRange{{Start: 30000, End: 30010}},
		},
	}, types.EgressPolicy{}, time.Minute, 20*time.Second, nil)
	defer m.Close()

	cases := []struct {
		name  string
		owner uint32
		req   tunnel.ControlRequest
		code  string
	}{
		{"owner", 0, tunnel.ControlRequest{CapabilityID: "in-tcp"}, tunnel.ControlErrPermission},
		{"missing capability", 7, tunnel.ControlRequest{CapabilityID: "nope"}, tunnel.ControlErrCapabilityNotFound},
		{"outbound only", 7, tunnel.ControlRequest{CapabilityID: "out-udp"}, tunnel.ControlErrDirection},
		{"protocol", 7, tunnel.ControlRequest{CapabilityID: "in-tcp", Protocol: types.NetworkUDP}, tunnel.ControlErrProtocol},
		{"port", 7, tunnel.ControlRequest{CapabilityID: "in-tcp", Port: port + 1}, tunnel.ControlErrPortNotAllowed},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			resp := m.Listen(tc.owner, tc.req)
			if resp.OK || resp.Code != tc.code {
				t.Fatalf("got %+v want code %s", resp, tc.code)
			}
		})
	}
}

func TestLeaseExpires(t *testing.T) {
	port := freeTCPPort(t)
	fake := &fakeClock{now: time.Unix(1000, 0)}
	m := newLeaseManager([]types.ServiceCapability{{
		ID:        "in-tcp",
		Protocol:  types.TransportTCP,
		Direction: types.AccessIn,
		BindIP:    "127.0.0.1",
		Ports:     []types.PortRange{{Start: port, End: port}},
	}}, types.EgressPolicy{}, 10*time.Second, 3*time.Second, fake)
	defer m.Close()
	m.onTCP = func(_ *lease, conn net.Conn) { _ = conn.Close() }

	resp := m.Listen(7, tunnel.ControlRequest{CapabilityID: "in-tcp"})
	if !resp.OK {
		t.Fatalf("listen failed: %+v", resp)
	}
	fake.now = fake.now.Add(11 * time.Second)
	m.expire()
	if _, err := net.DialTimeout("tcp", resp.BoundAddr, 200*time.Millisecond); err == nil {
		t.Fatal("expired lease still accepts")
	}
}

type fakeClock struct{ now time.Time }

func (f *fakeClock) Now() time.Time { return f.now }

func TestEndpointControlListenRenewRelease(t *testing.T) {
	port := freeTCPPort(t)
	e := New(Config{
		NodeID: 1,
		Services: []types.ServiceCapability{{
			ID:        "in-tcp",
			Protocol:  types.TransportTCP,
			Direction: types.AccessIn,
			BindIP:    "127.0.0.1",
			Ports:     []types.PortRange{{Start: port, End: port}},
		}},
	})
	defer e.leases.Close()

	req := tunnel.ControlRequest{
		Version:      1,
		Op:           tunnel.ControlListen,
		RequestID:    "r1",
		CapabilityID: "in-tcp",
		Protocol:     types.TransportTCP,
	}
	listen := controlRoundTrip(t, e, req)
	if !listen.OK || listen.LeaseID == "" || listen.Port != port {
		t.Fatalf("listen: %+v", listen)
	}
	renew := controlRoundTrip(t, e, tunnel.ControlRequest{
		Version:   1,
		Op:        tunnel.ControlRenew,
		RequestID: "r2",
		LeaseID:   listen.LeaseID,
	})
	if !renew.OK {
		t.Fatalf("renew: %+v", renew)
	}
	release := controlRoundTrip(t, e, tunnel.ControlRequest{
		Version:   1,
		Op:        tunnel.ControlRelease,
		RequestID: "r3",
		LeaseID:   listen.LeaseID,
	})
	if !release.OK {
		t.Fatalf("release: %+v", release)
	}
}

func controlRoundTrip(t *testing.T, e *Endpoint, req tunnel.ControlRequest) tunnel.ControlResponse {
	t.Helper()
	payload, err := tunnel.EncodeControl(req)
	if err != nil {
		t.Fatal(err)
	}
	server, client := net.Pipe()
	defer client.Close()
	done := make(chan struct{})
	go func() {
		defer close(done)
		e.handleControl(server, tunnel.Frame{
			Type:    tunnel.TypeControl,
			SrcNode: 7,
			DstNode: 1,
			Session: 9,
			Payload: payload,
		}, 7)
	}()
	f, err := tunnel.ReadFrame(client)
	if err != nil {
		t.Fatal(err)
	}
	if f.Type != tunnel.TypeControl || f.Session != 9 || f.DstNode != 7 {
		t.Fatalf("unexpected frame: %+v", f)
	}
	var resp tunnel.ControlResponse
	if err := tunnel.DecodeControl(f.Payload, &resp); err != nil {
		t.Fatal(err)
	}
	<-done
	return resp
}

func TestLeaseConnectEgress(t *testing.T) {
	target, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer target.Close()
	go func() {
		for {
			conn, err := target.Accept()
			if err != nil {
				return
			}
			go func() {
				defer conn.Close()
				buf := make([]byte, 4)
				_, _ = conn.Read(buf)
				_, _ = conn.Write([]byte("pong"))
			}()
		}
	}()
	source := freeTCPPort(t)
	m := newLeaseManager([]types.ServiceCapability{{
		ID:        "out-tcp",
		Protocol:  types.TransportTCP,
		Direction: types.AccessOut,
		BindIP:    "127.0.0.1",
		Ports:     []types.PortRange{{Start: source, End: source}},
	}}, types.EgressPolicy{}, time.Minute, 20*time.Second, nil)
	defer m.Close()

	resp, conn, _ := m.Connect(7, tunnel.ControlRequest{
		CapabilityID: "out-tcp",
		Protocol:     types.TransportTCP,
		Target:       target.Addr().String(),
		SourcePort:   source,
	})
	if !resp.OK || conn == nil {
		t.Fatalf("connect: %+v", resp)
	}
	defer conn.Close()
	if _, err := conn.Write([]byte("ping")); err != nil {
		t.Fatal(err)
	}
	buf := make([]byte, 4)
	if _, err := conn.Read(buf); err != nil || string(buf) != "pong" {
		t.Fatalf("read %q err %v", buf, err)
	}
}

func TestLeaseConnectRejects(t *testing.T) {
	source := freeTCPPort(t)
	m := newLeaseManager([]types.ServiceCapability{
		{
			ID:        "out-tcp",
			Protocol:  types.TransportTCP,
			Direction: types.AccessOut,
			BindIP:    "127.0.0.1",
			Ports:     []types.PortRange{{Start: source, End: source}},
		},
		{
			ID:        "in-only",
			Protocol:  types.TransportTCP,
			Direction: types.AccessIn,
			Ports:     []types.PortRange{{Start: source, End: source}},
		},
	}, types.EgressPolicy{}, time.Minute, 20*time.Second, nil)
	defer m.Close()
	cases := []struct {
		name string
		req  tunnel.ControlRequest
		code string
	}{
		{"direction", tunnel.ControlRequest{CapabilityID: "in-only", Target: "127.0.0.1:80"}, tunnel.ControlErrDirection},
		{"target", tunnel.ControlRequest{CapabilityID: "out-tcp", Target: "example.com:80"}, tunnel.ControlErrTargetInvalid},
		{"source", tunnel.ControlRequest{CapabilityID: "out-tcp", Target: "127.0.0.1:80", SourcePort: source + 1}, tunnel.ControlErrPortNotAllowed},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			resp, conn, _ := m.Connect(7, tc.req)
			if conn != nil {
				_ = conn.Close()
			}
			if resp.OK || resp.Code != tc.code {
				t.Fatalf("got %+v want %s", resp, tc.code)
			}
		})
	}
}

func TestLeaseConnectEgressPolicy(t *testing.T) {
	source := freeTCPPort(t)
	m := newLeaseManager([]types.ServiceCapability{{
		ID:        "out-tcp",
		Protocol:  types.TransportTCP,
		Direction: types.AccessOut,
		BindIP:    "127.0.0.1",
		Ports:     []types.PortRange{{Start: source, End: source}},
	}}, types.EgressPolicy{Allow: []string{"127.0.0.1:1"}}, time.Minute, 20*time.Second, nil)
	defer m.Close()
	resp, _, _ := m.Connect(7, tunnel.ControlRequest{
		CapabilityID: "out-tcp",
		Protocol:     types.TransportTCP,
		Target:       "127.0.0.1:2",
	})
	if resp.OK || resp.Code != tunnel.ControlErrPermission {
		t.Fatalf("resp = %+v", resp)
	}
}

func TestLeaseManagerRejectsNewTrafficWhileDraining(t *testing.T) {
	m := newLeaseManager(nil, types.EgressPolicy{}, time.Minute, 20*time.Second, nil)
	m.SetDraining(true)
	if resp := m.Listen(1, tunnel.ControlRequest{CapabilityID: "web"}); resp.Code != tunnel.ControlErrDraining {
		t.Fatalf("listen code = %q", resp.Code)
	}
	if resp, _, _ := m.Connect(1, tunnel.ControlRequest{CapabilityID: "web", Target: "127.0.0.1:80"}); resp.Code != tunnel.ControlErrDraining {
		t.Fatalf("connect code = %q", resp.Code)
	}
	m.SetDraining(false)
	if m.Draining() {
		t.Fatal("draining should be false")
	}
}
