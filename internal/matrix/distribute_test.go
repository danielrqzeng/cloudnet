package matrix

import (
	"context"
	"sync"
	"testing"
	"time"

	"github.com/danielrqzeng/cloudnet/internal/configstore"
	"github.com/danielrqzeng/cloudnet/internal/topology"
)

func TestKVDistribution(t *testing.T) {
	kv := NewMemoryKV()
	local1 := New()
	local1.Seed(1, 3, topology.Metrics{RTTms: 12})
	local2 := New()
	local2.Seed(3, 2, topology.Metrics{RTTms: 28})
	global := New()
	paths := NewPathStore()
	gotPaths := NewPathStore()

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	paths.Observe(1, 2, 42, 0)
	go NewReporter(kv, "/cn", 1, local1, 10*time.Millisecond, paths).Run(ctx)
	go NewReporter(kv, "/cn", 3, local2, 10*time.Millisecond).Run(ctx)
	// 不依赖 collector：watcher 直接读 per-edge 键。
	go NewWatcher(kv, "/cn", global, gotPaths, 10*time.Millisecond).Run(ctx)

	deadline := time.Now().Add(3 * time.Second)
	for {
		if global.Has(1, 3) && global.Has(3, 2) {
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("matrix not distributed")
		}
		time.Sleep(10 * time.Millisecond)
	}

	p, cost, err := global.Graph().ShortestPath(1, 2)
	if err != nil {
		t.Fatal(err)
	}
	if cost < 39.9 || cost > 40.1 {
		t.Fatalf("cost %v", cost)
	}
	if len(p) != 3 || p[1] != 3 {
		t.Fatalf("path %v", p)
	}
	pm, ok := gotPaths.Get(1, 2)
	if !ok || pm.RTTms != 42 {
		t.Fatalf("path metrics %+v ok=%v", pm, ok)
	}
}

func TestMemoryKVWatchLatest(t *testing.T) {
	kv := NewMemoryKV()
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	if err := kv.Put(ctx, "k", "v1"); err != nil {
		t.Fatal(err)
	}
	ch, err := kv.Watch(ctx, "k")
	if err != nil {
		t.Fatal(err)
	}
	if got := <-ch; got != "v1" {
		t.Fatalf("got %q", got)
	}
	_ = kv.Put(ctx, "k", "v2")
	if got := <-ch; got != "v2" {
		t.Fatalf("got %q", got)
	}
}

func TestReporterPublishesPerEdgeAndCleansUp(t *testing.T) {
	kv := NewMemoryKV()
	store := New()
	store.Seed(1, 2, topology.Metrics{RTTms: 11})
	// 非本节点出发的边不能被本节点发布。
	store.Seed(2, 3, topology.Metrics{RTTms: 22})
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	go NewReporter(kv, "/cn", 1, store, 10*time.Millisecond).Run(ctx)

	edgeKey := "/cn/topology/matrix/1/2"
	deadline := time.Now().Add(2 * time.Second)
	for {
		if _, ok, _ := kv.Get(ctx, edgeKey); ok {
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("edge key not published")
		}
		time.Sleep(10 * time.Millisecond)
	}
	if _, ok, _ := kv.Get(ctx, "/cn/topology/matrix/2/3"); ok {
		t.Fatal("reporter published another node's edge")
	}
	if _, ok, _ := kv.Get(ctx, "/cn/stats/1"); ok {
		t.Fatal("legacy stats key should not be used")
	}

	cancel()
	deadline = time.Now().Add(2 * time.Second)
	for {
		if _, ok, _ := kv.Get(context.Background(), edgeKey); !ok {
			return
		}
		if time.Now().After(deadline) {
			t.Fatal("edge key not removed on shutdown")
		}
		time.Sleep(10 * time.Millisecond)
	}
}

func TestReporterLeaseExpiresWithoutKeepAlive(t *testing.T) {
	ctx := context.Background()
	kv := NewMemoryKV()
	store := New()
	store.Seed(1, 2, topology.Metrics{RTTms: 3})
	r := NewReporter(kv, "/cn", 1, store, 40*time.Millisecond)
	r.acquireLease(ctx, r.leaseTTL)
	r.publish(ctx)
	key := "/cn/topology/matrix/1/2"
	if _, ok, _ := kv.Get(ctx, key); !ok {
		t.Fatal("edge not published")
	}
	// 不再 keepalive；3*interval 到期后租约应自动删除边。
	time.Sleep(250 * time.Millisecond)
	if _, ok, _ := kv.Get(ctx, key); ok {
		t.Fatal("expired lease did not remove edge")
	}
}

type trackingKV struct {
	*configstore.MemoryKV
	mu      sync.Mutex
	grants  []time.Duration
	revokes int
}

func (k *trackingKV) Grant(ctx context.Context, ttl time.Duration) (configstore.Lease, error) {
	k.mu.Lock()
	k.grants = append(k.grants, ttl)
	k.mu.Unlock()
	return &trackingLease{kv: k}, nil
}

func (k *trackingKV) grantCount() int {
	k.mu.Lock()
	defer k.mu.Unlock()
	return len(k.grants)
}

func (k *trackingKV) lastGrant() time.Duration {
	k.mu.Lock()
	defer k.mu.Unlock()
	if len(k.grants) == 0 {
		return 0
	}
	return k.grants[len(k.grants)-1]
}

type trackingLease struct{ kv *trackingKV }

func (l *trackingLease) Put(ctx context.Context, key, value string) error {
	return l.kv.MemoryKV.Put(ctx, key, value)
}

func (l *trackingLease) KeepAliveOnce(context.Context) error { return nil }

func (l *trackingLease) Revoke(ctx context.Context) error {
	l.kv.mu.Lock()
	l.kv.revokes++
	l.kv.mu.Unlock()
	return nil
}

func TestReporterIntervalChangeReacquiresLease(t *testing.T) {
	kv := &trackingKV{MemoryKV: configstore.NewMemoryKV()}
	store := New()
	store.Seed(1, 2, topology.Metrics{RTTms: 5})
	r := NewReporter(kv, "/cn", 1, store, 5*time.Second)
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	go r.Run(ctx)

	deadline := time.Now().Add(2 * time.Second)
	for kv.grantCount() == 0 {
		if time.Now().After(deadline) {
			t.Fatal("initial lease was not granted")
		}
		time.Sleep(5 * time.Millisecond)
	}
	if got := kv.lastGrant(); got != 15*time.Second {
		t.Fatalf("initial lease TTL = %v, want 15s", got)
	}
	r.SetInterval(60 * time.Second)
	deadline = time.Now().Add(2 * time.Second)
	for kv.grantCount() < 2 || kv.lastGrant() != 180*time.Second {
		if time.Now().After(deadline) {
			t.Fatalf("lease was not reacquired: grants=%v", kv.grants)
		}
		time.Sleep(5 * time.Millisecond)
	}
	kv.mu.Lock()
	revokes := kv.revokes
	kv.mu.Unlock()
	if revokes == 0 {
		t.Fatal("old lease was not revoked")
	}
}

func TestReporterSetIntervalConcurrent(t *testing.T) {
	kv := &trackingKV{MemoryKV: configstore.NewMemoryKV()}
	store := New()
	store.Seed(1, 2, topology.Metrics{RTTms: 5})
	r := NewReporter(kv, "/cn", 1, store, 50*time.Millisecond)
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	go r.Run(ctx)
	var wg sync.WaitGroup
	for i := 1; i <= 20; i++ {
		wg.Add(1)
		go func(d time.Duration) {
			defer wg.Done()
			r.SetInterval(d)
		}(time.Duration(i+1) * 20 * time.Millisecond)
	}
	wg.Wait()
	time.Sleep(100 * time.Millisecond)
}
