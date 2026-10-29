package node

import (
	"testing"

	"github.com/yourorg/cloudnet/internal/model"
)

func TestDiscoveryApply(t *testing.T) {
	got := map[uint32]string{}
	d := NewDiscovery(nil, "/cloudnet", 1, func(index uint32, addr string) {
		got[index] = addr
	})
	d.apply([]model.NodeRegistration{
		{ID: "self", Index: 1, Inner: model.Inner{ExternalAddr: "1.1.1.1:4433"}},
		{ID: "peer", Index: 2, Inner: model.Inner{ExternalAddr: "2.2.2.2:4433"}},
		{ID: "passive", Index: 3, Inner: model.Inner{ExternalAddr: ""}},
		{ID: "unindexed", Index: 0, Inner: model.Inner{ExternalAddr: "4.4.4.4:4433"}},
	})
	if len(got) != 1 || got[2] != "2.2.2.2:4433" {
		t.Fatalf("got %+v", got)
	}
}
