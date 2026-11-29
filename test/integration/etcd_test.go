package integration

import (
	"context"
	"encoding/json"
	"fmt"
	"net"
	"net/url"
	"testing"
	"time"

	clientv3 "go.etcd.io/etcd/client/v3"
	"go.etcd.io/etcd/server/v3/embed"

	"github.com/danielrqzeng/cloudnet/internal/matrix"
	"github.com/danielrqzeng/cloudnet/internal/model"
	"github.com/danielrqzeng/cloudnet/internal/node"
	"github.com/danielrqzeng/cloudnet/internal/topology"
)

func freePort(t *testing.T) int {
	t.Helper()
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer ln.Close()
	return ln.Addr().(*net.TCPAddr).Port
}

func startEtcd(t *testing.T) *clientv3.Client {
	t.Helper()
	clientPort, peerPort := freePort(t), freePort(t)
	dir := t.TempDir()

	cfg := embed.NewConfig()
	cfg.Name = "test"
	cfg.Dir = dir
	cfg.LogLevel = "error"
	cfg.ListenClientUrls = []url.URL{{Scheme: "http", Host: fmt.Sprintf("127.0.0.1:%d", clientPort)}}
	cfg.AdvertiseClientUrls = cfg.ListenClientUrls
	cfg.ListenPeerUrls = []url.URL{{Scheme: "http", Host: fmt.Sprintf("127.0.0.1:%d", peerPort)}}
	cfg.AdvertisePeerUrls = cfg.ListenPeerUrls
	cfg.InitialCluster = fmt.Sprintf("test=http://127.0.0.1:%d", peerPort)
	cfg.ClusterState = embed.ClusterStateFlagNew

	e, err := embed.StartEtcd(cfg)
	if err != nil {
		t.Fatal(err)
	}
	select {
	case <-e.Server.ReadyNotify():
	case <-time.After(30 * time.Second):
		e.Close()
		t.Fatal("etcd not ready")
	}
	t.Cleanup(e.Close)

	cli, err := clientv3.New(clientv3.Config{
		Endpoints:   []string{fmt.Sprintf("127.0.0.1:%d", clientPort)},
		DialTimeout: 5 * time.Second,
	})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = cli.Close() })
	return cli
}

func TestEtcdMatrixDistribution(t *testing.T) {
	cli := startEtcd(t)
	kv := matrix.NewEtcdKV(cli)
	prefix := fmt.Sprintf("/cloudnet-test-%d", time.Now().UnixNano())

	local1 := matrix.New()
	local1.Seed(1, 3, topology.Metrics{RTTms: 12})
	local2 := matrix.New()
	local2.Seed(3, 2, topology.Metrics{RTTms: 28})
	global := matrix.New()
	paths := matrix.NewPathStore()

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	go matrix.NewReporter(kv, prefix, 1, local1, 50*time.Millisecond).Run(ctx)
	go matrix.NewReporter(kv, prefix, 3, local2, 50*time.Millisecond).Run(ctx)
	go matrix.NewCollectorKV(kv, prefix, 50*time.Millisecond, paths).Run(ctx)
	go matrix.NewWatcher(kv, prefix, global, paths).Run(ctx)

	deadline := time.Now().Add(10 * time.Second)
	for {
		if global.Has(1, 3) && global.Has(3, 2) {
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("matrix not distributed via etcd")
		}
		time.Sleep(20 * time.Millisecond)
	}
	path, cost, err := global.Graph().ShortestPath(1, 2)
	if err != nil {
		t.Fatal(err)
	}
	if cost < 39.9 || cost > 40.1 || len(path) != 3 {
		t.Fatalf("path %v cost %v", path, cost)
	}
}

func TestEtcdCollectorElected(t *testing.T) {
	cli := startEtcd(t)
	kv := matrix.NewEtcdKV(cli)
	prefix := fmt.Sprintf("/cloudnet-test-%d", time.Now().UnixNano())
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	snap := matrix.Snapshot{Links: []matrix.LinkMetric{{From: 1, To: 2, RTTms: 10}}}
	b, _ := json.Marshal(snap)
	if err := kv.Put(ctx, prefix+"/stats/1", string(b)); err != nil {
		t.Fatal(err)
	}

	go matrix.NewEtcdCollector(cli, prefix, 50*time.Millisecond, nil).Run(ctx)

	deadline := time.Now().Add(10 * time.Second)
	for {
		raw, ok, err := kv.Get(ctx, prefix+"/topology/matrix")
		if err == nil && ok {
			var got matrix.Snapshot
			if err := json.Unmarshal([]byte(raw), &got); err != nil {
				t.Fatal(err)
			}
			if len(got.Links) == 1 && got.Links[0].From == 1 {
				return
			}
		}
		if time.Now().After(deadline) {
			t.Fatal("collector did not publish matrix")
		}
		time.Sleep(20 * time.Millisecond)
	}
}

func TestEtcdDiscovery(t *testing.T) {
	cli := startEtcd(t)
	prefix := fmt.Sprintf("/cloudnet-test-%d", time.Now().UnixNano())
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	rec := model.NodeRegistration{
		ID: "peer", Index: 2,
		Inner: model.Inner{Scheme: "quic", ExternalAddr: "127.0.0.1:4433"},
	}
	b, _ := json.Marshal(rec)
	if _, err := cli.Put(ctx, prefix+"/nodes/peer", string(b)); err != nil {
		t.Fatal(err)
	}

	got := make(chan uint32, 1)
	d := node.NewDiscovery(cli, prefix, 1, func(index uint32, addr string) { got <- index })
	go d.Run(ctx)

	select {
	case idx := <-got:
		if idx != 2 {
			t.Fatalf("index %d", idx)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("discovery did not fire")
	}
}
