package registry

import (
	"context"
	"errors"
	"testing"

	"github.com/danielrqzeng/cloudnet/internal/model"
)

func testNode(id string, labels map[string]string) model.NodeRegistration {
	return model.NodeRegistration{
		ID:     id,
		Labels: labels,
		Inner:  model.Inner{Scheme: "quic", ExternalAddr: "1.2.3.4:4433"},
	}
}

func TestMemoryPutGetList(t *testing.T) {
	ctx := context.Background()
	s := NewMemory()
	if err := s.PutNode(ctx, testNode("a", map[string]string{"region": "hk"})); err != nil {
		t.Fatal(err)
	}
	if err := s.PutNode(ctx, testNode("b", map[string]string{"region": "deu"})); err != nil {
		t.Fatal(err)
	}

	got, err := s.GetNode(ctx, "a")
	if err != nil || got.ID != "a" {
		t.Fatalf("get: %+v %v", got, err)
	}

	all, err := s.ListNodes(ctx, nil)
	if err != nil || len(all) != 2 || all[0].ID != "a" || all[1].ID != "b" {
		t.Fatalf("list all: %+v %v", all, err)
	}

	hk, err := s.ListNodes(ctx, map[string]string{"region": "hk"})
	if err != nil || len(hk) != 1 || hk[0].ID != "a" {
		t.Fatalf("list hk: %+v %v", hk, err)
	}
}

func TestMemoryNotFoundAndDelete(t *testing.T) {
	ctx := context.Background()
	s := NewMemory()
	if _, err := s.GetNode(ctx, "missing"); !errors.Is(err, ErrNotFound) {
		t.Fatalf("expected ErrNotFound, got %v", err)
	}
	if err := s.DeleteNode(ctx, "missing"); !errors.Is(err, ErrNotFound) {
		t.Fatalf("expected ErrNotFound, got %v", err)
	}

	if err := s.PutNode(ctx, testNode("a", nil)); err != nil {
		t.Fatal(err)
	}
	if err := s.DeleteNode(ctx, "a"); err != nil {
		t.Fatal(err)
	}
	if _, err := s.GetNode(ctx, "a"); !errors.Is(err, ErrNotFound) {
		t.Fatalf("expected ErrNotFound, got %v", err)
	}
}
