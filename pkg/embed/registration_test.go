package embed

import (
	"context"
	"errors"
	"testing"

	"github.com/danielrqzeng/cloudnet/internal/matrix"
	"github.com/danielrqzeng/cloudnet/internal/model"
	"github.com/danielrqzeng/cloudnet/internal/registry"
	"github.com/danielrqzeng/cloudnet/internal/types"
)

func TestEmbedRegistersByName(t *testing.T) {
	reg := registry.NewMemory()
	n, err := New(Config{
		Name:           "tts",
		SelfNodeID:     200,
		ProxyIngress:   "127.0.0.1:1",
		ProxyTransport: "quic",
		Registry:       reg,
	})
	if err != nil {
		t.Fatal(err)
	}
	got, err := reg.GetNode(context.Background(), "tts")
	if err != nil || got.ID != "tts" || got.Index != 200 || got.Type != types.NodeTypeEmbed {
		t.Fatalf("registration: %+v, %v", got, err)
	}
	if got.Inner.Scheme != types.TransportQUIC || got.Region != "" || got.ExternalIP != "" || got.InternalIP != "" || len(got.Labels) != 0 || len(got.Service) != 0 || len(got.Access) != 0 {
		t.Fatalf("unexpected registration fields: %+v", got)
	}
	if err := n.Close(); err != nil {
		t.Fatal(err)
	}
	if _, err := reg.GetNode(context.Background(), "tts"); !errors.Is(err, registry.ErrNotFound) {
		t.Fatalf("registration not released: %v", err)
	}
}

func TestEmbedRegistrationDefaultsAndRules(t *testing.T) {
	reg := registry.NewMemory()
	n, err := New(Config{SelfNodeID: 200, ProxyIngress: "127.0.0.1:1", Registry: reg})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := reg.GetNode(context.Background(), "embed-200"); err != nil {
		t.Fatalf("fallback name: %v", err)
	}
	if err := n.Close(); err != nil {
		t.Fatal(err)
	}

	if _, err := New(Config{SelfNodeID: 200, Name: "a/b", ProxyIngress: "127.0.0.1:1", Registry: reg}); err == nil {
		t.Fatal("invalid name accepted")
	}
	if _, err := New(Config{ProxyIngress: "127.0.0.1:1", Registry: reg}); err == nil {
		t.Fatal("registration without self node id accepted")
	}
	if n, err := New(Config{ProxyIngress: "127.0.0.1:1"}); err != nil {
		t.Fatalf("local mode: %v", err)
	} else {
		_ = n.Close()
	}
	if n, err := New(Config{ProxyIngress: "127.0.0.1:1", KV: matrix.NewMemoryKV()}); err != nil {
		t.Fatalf("KV-only mode: %v", err)
	} else {
		_ = n.Close()
	}
}

func TestEmbedRegistrationConflict(t *testing.T) {
	reg := registry.NewMemory()
	if _, err := reg.Claim(context.Background(), model.NodeRegistration{ID: "shared", Index: 200, Type: types.NodeTypeEmbed}, 0); err != nil {
		t.Fatal(err)
	}
	_, err := New(Config{SelfNodeID: 201, Name: "shared", ProxyIngress: "127.0.0.1:1", Registry: reg})
	if !errors.Is(err, registry.ErrNodeClaimed) {
		t.Fatalf("conflict err = %v", err)
	}
}
