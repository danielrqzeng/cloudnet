package endpoint

import (
	"context"
	"errors"
	"io"
	"net"
	"testing"
	"time"

	"github.com/danielrqzeng/cloudnet/internal/configstore"
	"github.com/danielrqzeng/cloudnet/internal/sessionstats"
	"github.com/danielrqzeng/cloudnet/internal/transport"
	"github.com/danielrqzeng/cloudnet/internal/tunnel"
	"github.com/danielrqzeng/cloudnet/internal/types"
)

type fakeMultiplexed struct {
	opened  chan struct{}
	release chan struct{}
	stream  transport.Stream
}

func (f *fakeMultiplexed) Open(context.Context) (transport.Stream, error) {
	if f.opened != nil {
		close(f.opened)
	}
	<-f.release
	if f.stream == nil {
		return nil, errors.New("no stream")
	}
	return f.stream, nil
}

func (f *fakeMultiplexed) AcceptStream(context.Context) (transport.Stream, error) {
	return nil, io.EOF
}

func (f *fakeMultiplexed) Close() error { return nil }

func TestSessionStatsBridgeJoinsBothDirections(t *testing.T) {
	now := time.Unix(600, 0).UTC()
	c := sessionstats.NewCollectorWithClock(1, func() time.Time { return now })
	sess := c.Start(300)
	a, aPeer := net.Pipe()
	b, bPeer := net.Pipe()
	done := make(chan struct{})
	go func() {
		bridgeStats(a, b, func(n int) { sess.AddSelf(1, uint64(n)) }, func(n int) { sess.AddExternal(1, uint64(n)) })
		close(done)
	}()
	aGot := make(chan struct{})
	bGot := make(chan struct{})
	go func() {
		buf := make([]byte, 4)
		_, _ = io.ReadFull(aPeer, buf)
		close(aGot)
		_, _ = io.Copy(io.Discard, aPeer)
	}()
	go func() {
		buf := make([]byte, 8)
		_, _ = io.ReadFull(bPeer, buf)
		close(bGot)
		_, _ = io.Copy(io.Discard, bPeer)
	}()
	go func() { _, _ = io.WriteString(bPeer, "self") }()
	<-aGot
	go func() { _, _ = io.WriteString(aPeer, "external") }()
	<-bGot
	_ = aPeer.Close()
	_ = bPeer.Close()
	<-done
	sess.Close()
	kv := configstore.NewMemoryKV()
	if err := c.Flush(context.Background(), kv, "/p", now); err != nil {
		t.Fatal(err)
	}
	if got, _, _ := kv.Get(context.Background(), "/p/stat/300/1/self"); got != `{"packets":1,"bytes":4}` {
		t.Fatalf("self = %q", got)
	}
	if got, _, _ := kv.Get(context.Background(), "/p/stat/300/1/external"); got != `{"packets":1,"bytes":8}` {
		t.Fatalf("external = %q", got)
	}
}

func TestIngressSessionCountsSelfAndExternal(t *testing.T) {
	fake := &fakeClock{now: time.Unix(300, 0)}
	c := sessionstats.NewCollectorWithClock(1, func() time.Time { return fake.now })
	e := New(Config{NodeID: 1, Clock: fake, SessionStats: c})
	streamLocal, streamPeer := net.Pipe()
	release := make(chan struct{})
	opened := make(chan struct{})
	el := &edgeLink{id: 1, link: &fakeMultiplexed{opened: opened, release: release, stream: streamLocal}}
	e.edges["test"] = el
	connLocal, connPeer := net.Pipe()
	ls := &lease{id: "lease-1", owner: 200, cap: types.ServiceCapability{ID: "web", Protocol: types.TransportTCP}}
	done := make(chan struct{})
	go func() {
		e.forwardIngress(ls, connLocal)
		close(done)
	}()
	<-opened
	fake.now = time.Unix(600, 0)
	close(release)
	go func() {
		f, err := tunnel.ReadFrame(streamPeer)
		if err != nil || f.Type != tunnel.TypeOpen || f.Flags&tunnel.FlagIngress == 0 {
			return
		}
		_, _ = streamPeer.Write([]byte("reply"))
		buf := make([]byte, len("request"))
		if _, err := io.ReadFull(streamPeer, buf); err == nil {
			_ = streamPeer.Close()
		}
	}()
	go func() {
		_, _ = io.WriteString(connPeer, "request")
		buf := make([]byte, len("reply"))
		_, _ = io.ReadFull(connPeer, buf)
		_ = connPeer.Close()
	}()
	<-done
	kv := configstore.NewMemoryKV()
	if err := c.Flush(context.Background(), kv, "/p", time.Unix(900, 0)); err != nil {
		t.Fatal(err)
	}
	if got, _, _ := kv.Get(context.Background(), "/p/stat/300/1/self"); got != `{"packets":1,"bytes":5}` {
		t.Fatalf("self = %q", got)
	}
	if got, _, _ := kv.Get(context.Background(), "/p/stat/300/1/external"); got != `{"packets":1,"bytes":7}` {
		t.Fatalf("external = %q", got)
	}
	if got, _, _ := kv.Get(context.Background(), "/p/stat/300/1/session"); got != `{"created":1,"closed":1}` {
		t.Fatalf("session = %q", got)
	}
}

func TestServeDatagramStreamSessionStats(t *testing.T) {
	now := time.Unix(600, 0).UTC()
	c := sessionstats.NewCollectorWithClock(1, func() time.Time { return now })
	sess := c.Start(300)
	streamLocal, streamPeer := net.Pipe()
	connLocal, connPeer := net.Pipe()
	done := make(chan struct{})
	go func() {
		serveDatagramStream(streamLocal, connLocal, sess)
		close(done)
	}()

	go func() {
		if err := tunnel.WriteFrame(streamPeer, tunnel.Frame{Type: tunnel.TypeDatagram, Payload: []byte("self")}); err != nil {
			return
		}
	}()
	buf := make([]byte, 4)
	if _, err := io.ReadFull(connPeer, buf); err != nil {
		t.Fatalf("read stream->conn: %v", err)
	}
	go func() {
		_, _ = connPeer.Write([]byte("ext"))
	}()
	f, err := tunnel.ReadFrame(streamPeer)
	if err != nil {
		t.Fatalf("read conn->stream: %v", err)
	}
	if f.Type != tunnel.TypeDatagram || string(f.Payload) != "ext" {
		t.Fatalf("frame = %+v", f)
	}
	_ = connPeer.Close()
	_ = streamPeer.Close()
	<-done
	sess.Close()
	kv := configstore.NewMemoryKV()
	if err := c.Flush(context.Background(), kv, "/p", now); err != nil {
		t.Fatal(err)
	}
	if got, _, _ := kv.Get(context.Background(), "/p/stat/300/1/self"); got != `{"packets":1,"bytes":4}` {
		t.Fatalf("self = %q", got)
	}
	if got, _, _ := kv.Get(context.Background(), "/p/stat/300/1/external"); got != `{"packets":1,"bytes":3}` {
		t.Fatalf("external = %q", got)
	}
}

func TestUDPConnectSessionStats(t *testing.T) {
	target, err := net.ListenPacket("udp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer target.Close()
	go func() {
		buf := make([]byte, 64)
		n, addr, err := target.ReadFrom(buf)
		if err != nil {
			return
		}
		_, _ = target.WriteTo(append([]byte("pong"), buf[:n]...), addr)
	}()
	targetAddr := target.LocalAddr().(*net.UDPAddr)
	sourcePC, err := net.ListenPacket("udp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	sourcePort := uint16(sourcePC.LocalAddr().(*net.UDPAddr).Port)
	_ = sourcePC.Close()
	fake := &fakeClock{now: time.Unix(300, 0)}
	stats := sessionstats.NewCollectorWithClock(1, func() time.Time { return fake.now })
	e := New(Config{
		NodeID:       1,
		Clock:        fake,
		SessionStats: stats,
		Services: []types.ServiceCapability{{
			ID:        "udp-out",
			Protocol:  types.NetworkUDP,
			Direction: types.AccessOut,
			BindIP:    "127.0.0.1",
			Ports:     []types.PortRange{{Start: sourcePort, End: sourcePort}},
		}},
	})
	server, client := net.Pipe()
	req := tunnel.ControlRequest{
		Version:      1,
		Op:           tunnel.ControlConnect,
		RequestID:    "r1",
		CapabilityID: "udp-out",
		Protocol:     types.NetworkUDP,
		Target:       targetAddr.String(),
		CreatedAt:    300,
	}
	payload, _ := tunnel.EncodeControl(req)
	done := make(chan struct{})
	go func() {
		e.handleControl(server, tunnel.Frame{
			Type: tunnel.TypeControl, SrcNode: 7, DstNode: 1, Session: 1, Payload: payload,
		}, 7)
		close(done)
	}()
	f, err := tunnel.ReadFrame(client)
	if err != nil {
		t.Fatal(err)
	}
	var resp tunnel.ControlResponse
	if err := tunnel.DecodeControl(f.Payload, &resp); err != nil || !resp.OK {
		t.Fatalf("connect resp = %+v / %v", resp, err)
	}
	if err := tunnel.WriteFrame(client, tunnel.Frame{Type: tunnel.TypeDatagram, Payload: []byte("ping")}); err != nil {
		t.Fatal(err)
	}
	reply, err := tunnel.ReadFrame(client)
	if err != nil {
		t.Fatal(err)
	}
	if reply.Type != tunnel.TypeDatagram || string(reply.Payload) != "pongping" {
		t.Fatalf("reply = %+v", reply)
	}
	_ = client.Close()
	<-done
	kv := configstore.NewMemoryKV()
	if err := stats.Flush(context.Background(), kv, "/p", time.Unix(600, 0)); err != nil {
		t.Fatal(err)
	}
	if got, _, _ := kv.Get(context.Background(), "/p/stat/300/1/self"); got != `{"packets":1,"bytes":4}` {
		t.Fatalf("self = %q", got)
	}
	if got, _, _ := kv.Get(context.Background(), "/p/stat/300/1/external"); got != `{"packets":1,"bytes":8}` {
		t.Fatalf("external = %q", got)
	}
	if got, _, _ := kv.Get(context.Background(), "/p/stat/300/1/session"); got != `{"created":1,"closed":1}` {
		t.Fatalf("session = %q", got)
	}
}

func TestTCPConnectSessionStats(t *testing.T) {
	target, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer target.Close()
	go func() {
		conn, err := target.Accept()
		if err != nil {
			return
		}
		defer conn.Close()
		buf := make([]byte, 4)
		n, _ := conn.Read(buf)
		_, _ = conn.Write(append([]byte("pong"), buf[:n]...))
	}()
	sourcePort := freeTCPPort(t)
	fake := &fakeClock{now: time.Unix(300, 0)}
	stats := sessionstats.NewCollectorWithClock(1, func() time.Time { return fake.now })
	e := New(Config{
		NodeID:       1,
		Clock:        fake,
		SessionStats: stats,
		Services: []types.ServiceCapability{{
			ID:        "tcp-out",
			Protocol:  types.TransportTCP,
			Direction: types.AccessOut,
			BindIP:    "127.0.0.1",
			Ports:     []types.PortRange{{Start: sourcePort, End: sourcePort}},
		}},
	})
	server, client := net.Pipe()
	req := tunnel.ControlRequest{
		Version:      1,
		Op:           tunnel.ControlConnect,
		RequestID:    "r1",
		CapabilityID: "tcp-out",
		Protocol:     types.TransportTCP,
		Target:       target.Addr().String(),
		SourcePort:   sourcePort,
		CreatedAt:    300,
	}
	payload, _ := tunnel.EncodeControl(req)
	done := make(chan struct{})
	go func() {
		e.handleControl(server, tunnel.Frame{
			Type: tunnel.TypeControl, SrcNode: 7, DstNode: 1, Session: 1, Payload: payload,
		}, 7)
		close(done)
	}()
	f, err := tunnel.ReadFrame(client)
	if err != nil {
		t.Fatal(err)
	}
	var resp tunnel.ControlResponse
	if err := tunnel.DecodeControl(f.Payload, &resp); err != nil || !resp.OK {
		t.Fatalf("connect resp = %+v / %v", resp, err)
	}
	if _, err := client.Write([]byte("ping")); err != nil {
		t.Fatal(err)
	}
	reply := make([]byte, 8)
	if _, err := io.ReadFull(client, reply); err != nil {
		t.Fatal(err)
	}
	if string(reply) != "pongping" {
		t.Fatalf("reply = %q", reply)
	}
	_ = client.Close()
	<-done
	kv := configstore.NewMemoryKV()
	if err := stats.Flush(context.Background(), kv, "/p", time.Unix(600, 0)); err != nil {
		t.Fatal(err)
	}
	if got, _, _ := kv.Get(context.Background(), "/p/stat/300/1/self"); got != `{"packets":1,"bytes":4}` {
		t.Fatalf("self = %q", got)
	}
	if got, _, _ := kv.Get(context.Background(), "/p/stat/300/1/external"); got != `{"packets":1,"bytes":8}` {
		t.Fatalf("external = %q", got)
	}
	if got, _, _ := kv.Get(context.Background(), "/p/stat/300/1/session"); got != `{"created":1,"closed":1}` {
		t.Fatalf("session = %q", got)
	}
}

func TestUDPIngressSessionStats(t *testing.T) {
	fake := &fakeClock{now: time.Unix(300, 0)}
	stats := sessionstats.NewCollectorWithClock(1, func() time.Time { return fake.now })
	e := New(Config{NodeID: 1, Clock: fake, SessionStats: stats})
	streamLocal, streamPeer := net.Pipe()
	release := make(chan struct{})
	close(release)
	opened := make(chan struct{})
	el := &edgeLink{id: 1, link: &fakeMultiplexed{opened: opened, release: release, stream: streamLocal}}
	e.edges["test"] = el
	pc, err := net.ListenPacket("udp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer pc.Close()
	client, err := net.DialUDP("udp", nil, pc.LocalAddr().(*net.UDPAddr))
	if err != nil {
		t.Fatal(err)
	}
	defer client.Close()
	ls := &lease{
		id:    "lease-1",
		owner: 200,
		cap:   types.ServiceCapability{ID: "udp-in", Protocol: types.NetworkUDP},
		pc:    pc,
	}
	go func() {
		if _, err := tunnel.ReadFrame(streamPeer); err != nil {
			return
		}
		if _, err := tunnel.ReadFrame(streamPeer); err != nil {
			return
		}
		_ = tunnel.WriteFrame(streamPeer, tunnel.Frame{Type: tunnel.TypeDatagram, Payload: []byte("out")})
		_ = streamPeer.Close()
	}()
	done := make(chan struct{})
	go func() {
		e.forwardUDP(ls, client.LocalAddr().(*net.UDPAddr), []byte("in"))
		close(done)
	}()
	buf := make([]byte, 16)
	_ = client.SetReadDeadline(time.Now().Add(2 * time.Second))
	n, err := client.Read(buf)
	if err != nil {
		t.Fatal(err)
	}
	if string(buf[:n]) != "out" {
		t.Fatalf("reply = %q", buf[:n])
	}
	<-done
	// The reader may still be closing its session; wait for it to finish.
	deadline := time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) {
		kv := configstore.NewMemoryKV()
		_ = stats.Flush(context.Background(), kv, "/p", time.Unix(900, 0))
		if got, _, _ := kv.Get(context.Background(), "/p/stat/300/1/session"); got == `{"created":1,"closed":1}` {
			if self, _, _ := kv.Get(context.Background(), "/p/stat/300/1/self"); self != `{"packets":1,"bytes":3}` {
				t.Fatalf("self = %q", self)
			}
			if ext, _, _ := kv.Get(context.Background(), "/p/stat/300/1/external"); ext != `{"packets":1,"bytes":2}` {
				t.Fatalf("external = %q", ext)
			}
			return
		}
		time.Sleep(10 * time.Millisecond)
	}
	t.Fatal("UDP ingress session did not close")
}
