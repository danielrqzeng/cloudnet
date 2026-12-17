package registry

import (
	"context"
	"errors"
	"os"
	"testing"
	"time"

	"github.com/danielrqzeng/cloudnet/internal/model"
)

func TestEtcdPutGetList(t *testing.T) {
	ep := os.Getenv("ETCD_ENDPOINTS")
	if ep == "" {
		t.Skip("ETCD_ENDPOINTS not set")
	}
	s, err := NewEtcd([]string{ep}, "/cloudnet-test")
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()

	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()

	n := testNode("etcd-a", map[string]string{"region": "hk"})
	if err := s.PutNode(ctx, n); err != nil {
		t.Fatal(err)
	}
	defer func() { _ = s.DeleteNode(context.Background(), n.ID) }()

	got, err := s.GetNode(ctx, n.ID)
	if err != nil || got.ID != n.ID {
		t.Fatalf("get: %+v %v", got, err)
	}
	list, err := s.ListNodes(ctx, map[string]string{"region": "hk"})
	if err != nil || len(list) != 1 {
		t.Fatalf("list: %+v %v", list, err)
	}
	if _, err := s.GetNode(ctx, "missing"); !errors.Is(err, ErrNotFound) {
		t.Fatalf("missing: %v", err)
	}
}

func TestEtcdClaimConflictAndTakeover(t *testing.T) {
	ep := os.Getenv("ETCD_ENDPOINTS")
	if ep == "" {
		t.Skip("ETCD_ENDPOINTS not set")
	}
	s, err := NewEtcd([]string{ep}, "/cloudnet-claim-test")
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()

	first, err := s.Claim(ctx, model.NodeRegistration{ID: "claim", Index: 200, Type: "embed"}, 30*time.Second)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = first.Close() }()
	defer func() { _ = s.DeleteNode(context.Background(), "claim") }()
	if _, err := s.Claim(ctx, model.NodeRegistration{ID: "claim", Index: 201, Type: "embed"}, 30*time.Second); !errors.Is(err, ErrNodeClaimed) {
		t.Fatalf("index conflict: %v", err)
	}
	if _, err := s.Claim(ctx, model.NodeRegistration{ID: "claim", Index: 200, Type: "proxy"}, 30*time.Second); !errors.Is(err, ErrNodeClaimed) {
		t.Fatalf("type conflict: %v", err)
	}
	old, err := s.Claim(ctx, model.NodeRegistration{ID: "claim", Index: 200, Type: "embed"}, 30*time.Second)
	if err != nil {
		t.Fatal(err)
	}
	cur, err := s.Claim(ctx, model.NodeRegistration{ID: "claim", Index: 200, Type: "embed", Region: "takeover"}, 30*time.Second)
	if err != nil {
		t.Fatal(err)
	}
	if err := old.Close(); err != nil {
		t.Fatal(err)
	}
	got, err := s.GetNode(ctx, "claim")
	if err != nil || got.Region != "takeover" {
		t.Fatalf("old lease removed new node: %+v %v", got, err)
	}
	if err := cur.Close(); err != nil {
		t.Fatal(err)
	}
}
