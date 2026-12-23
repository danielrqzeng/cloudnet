package topology

import (
	"testing"
)

func TestShortestPathAvoidsSlowDirect(t *testing.T) {
	g := New()
	g.SetLink(1, 2, Metrics{RTTms: 210})
	g.SetLink(1, 3, Metrics{RTTms: 12})
	g.SetLink(3, 2, Metrics{RTTms: 28})

	path, cost, err := g.ShortestPath(1, 2)
	if err != nil {
		t.Fatal(err)
	}
	if cost < 39.9 || cost > 40.1 {
		t.Fatalf("cost %v", cost)
	}
	if len(path) != 3 || path[0] != 1 || path[1] != 3 || path[2] != 2 {
		t.Fatalf("path %v", path)
	}
}

func TestShortestPathUnreachable(t *testing.T) {
	g := New()
	g.SetLink(1, 2, Metrics{RTTms: 10})
	if _, _, err := g.ShortestPath(1, 3); err != ErrNoPath {
		t.Fatalf("got %v", err)
	}
}

func TestShortestPathSameNode(t *testing.T) {
	g := New()
	path, cost, err := g.ShortestPath(1, 1)
	if err != nil || cost != 0 || len(path) != 1 {
		t.Fatalf("path %v cost %v err %v", path, cost, err)
	}
}

func TestShortestPathPrefersLowerLoss(t *testing.T) {
	g := New()
	g.SetLink(1, 2, Metrics{
		RTTms: 10,
		Loss:  0.2,
	})
	g.SetLink(1, 3, Metrics{RTTms: 15})
	g.SetLink(3, 2, Metrics{RTTms: 5})
	path, _, err := g.ShortestPath(1, 2)
	if err != nil {
		t.Fatal(err)
	}
	if len(path) != 3 || path[1] != 3 {
		t.Fatalf("path %v", path)
	}
}

func TestShortestPathAvoiding(t *testing.T) {
	g := New()
	g.SetLink(1, 3, Metrics{RTTms: 1})
	g.SetLink(3, 2, Metrics{RTTms: 1})
	g.SetLink(1, 2, Metrics{RTTms: 100})
	path, _, err := g.ShortestPathAvoiding(1, 2, map[uint32]bool{3: true})
	if err != nil {
		t.Fatal(err)
	}
	if len(path) != 2 || path[1] != 2 {
		t.Fatalf("path %v", path)
	}
}
