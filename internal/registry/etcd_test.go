package registry

import (
	"context"
	"errors"
	"os"
	"testing"
	"time"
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
