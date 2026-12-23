package matrix

import (
	"testing"

	"github.com/danielrqzeng/cloudnet/internal/topology"
)

func TestStoreGraph(t *testing.T) {
	s := New()
	s.Seed(1, 2, topology.Metrics{RTTms: 210})
	s.Seed(1, 3, topology.Metrics{RTTms: 12})
	s.Seed(3, 2, topology.Metrics{RTTms: 28})

	path, cost, err := s.Graph().ShortestPath(1, 2)
	if err != nil {
		t.Fatal(err)
	}
	if cost < 39.9 || cost > 40.1 {
		t.Fatalf("cost %v", cost)
	}
	if len(path) != 3 || path[1] != 3 {
		t.Fatalf("path %v", path)
	}
}

func TestObservePreservesCost(t *testing.T) {
	s := New()
	s.Seed(1, 2, topology.Metrics{
		RTTms: 100,
		Cost:  50,
	})
	s.Observe(1, 2, 10, 0)
	m, ok := s.Get(1, 2)
	if !ok {
		t.Fatal("missing")
	}
	if m.RTTms != 10 || m.Cost != 50 {
		t.Fatalf("metrics %+v", m)
	}
	if !s.Has(1, 2) {
		t.Fatal("has")
	}
}
