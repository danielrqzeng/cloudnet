package controlstore

import (
	"path/filepath"
	"testing"

	"github.com/danielrqzeng/cloudnet/internal/model"
)

func TestJoinNodeAllocatesAndReusesEmbedID(t *testing.T) {
	s, err := Open(filepath.Join(t.TempDir(), "control.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	first, err := s.JoinNode(t.Context(), model.NodeRegistration{ID: "embed-a", Type: "embed"}, "aa")
	if err != nil || first.Index != 1 {
		t.Fatalf("first join = %+v, err %v", first, err)
	}
	second, err := s.JoinNode(t.Context(), model.NodeRegistration{ID: "embed-b", Type: "embed"}, "bb")
	if err != nil || second.Index != 2 {
		t.Fatalf("second join = %+v, err %v", second, err)
	}
	again, err := s.JoinNode(t.Context(), model.NodeRegistration{ID: "embed-a", Type: "embed"}, "cc")
	if err != nil || again.Index != first.Index {
		t.Fatalf("rejoin = %+v, err %v", again, err)
	}
	if _, err := s.JoinNode(t.Context(), model.NodeRegistration{ID: "proxy-no-index", Type: "proxy"}, "dd"); err == nil {
		t.Fatal("proxy without index accepted")
	}
	if _, err := s.JoinNode(t.Context(), model.NodeRegistration{ID: "embed-c", Index: first.Index, Type: "embed"}, "ee"); err != ErrNodeClaimed {
		t.Fatalf("claimed index err = %v", err)
	}
}

func TestJoinNodeWithTokenRollsBackOnError(t *testing.T) {
	s, err := Open(filepath.Join(t.TempDir(), "control.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	if err := s.SaveJoinToken(t.Context(), "jti", "embed-token", 4102444800); err != nil {
		t.Fatal(err)
	}
	if _, err := s.JoinNodeWithToken(t.Context(), "jti", model.NodeRegistration{ID: "other", Type: "embed"}, "aa"); err != ErrJoinToken {
		t.Fatalf("wrong-node token err = %v", err)
	}
	reg, err := s.JoinNodeWithToken(t.Context(), "jti", model.NodeRegistration{ID: "embed-token", Type: "embed"}, "bb")
	if err != nil || reg.Index == 0 {
		t.Fatalf("join with token = %+v, err %v", reg, err)
	}
	if _, err := s.JoinNodeWithToken(t.Context(), "jti", model.NodeRegistration{ID: "embed-token", Type: "embed"}, "cc"); err != ErrJoinToken {
		t.Fatalf("replayed token err = %v", err)
	}
}
