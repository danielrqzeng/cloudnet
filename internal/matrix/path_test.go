package matrix

import (
	"context"
	"testing"
	"time"

	"github.com/danielrqzeng/cloudnet/internal/topology"
)

func TestPathMatrix(t *testing.T) {
	s := New()
	s.Seed(1, 2, topology.Metrics{RTTms: 210})
	s.Seed(1, 3, topology.Metrics{RTTms: 12})
	s.Seed(3, 2, topology.Metrics{RTTms: 28})

	pm := s.PathMatrix()
	p, ok := pm[topology.Edge{
		From: 1,
		To:   2,
	}]
	if !ok {
		t.Fatal("missing 1->2")
	}
	if p.Cost < 39.9 || p.Cost > 40.1 {
		t.Fatalf("cost %v", p.Cost)
	}
	if len(p.Nodes) != 3 || p.Nodes[1] != 3 {
		t.Fatalf("nodes %v", p.Nodes)
	}
}

func TestCollectorRefresh(t *testing.T) {
	s := New()
	c := NewCollector(s, 10*time.Millisecond)
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	go c.Run(ctx)

	s.Seed(1, 2, topology.Metrics{RTTms: 10})
	deadline := time.Now().Add(time.Second)
	for {
		if _, ok := c.Latest()[topology.Edge{
			From: 1,
			To:   2,
		}]; ok {
			return
		}
		if time.Now().After(deadline) {
			t.Fatal("collector did not refresh")
		}
		time.Sleep(10 * time.Millisecond)
	}
}
