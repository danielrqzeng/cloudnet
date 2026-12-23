package embed

import (
	"reflect"
	"testing"

	"github.com/danielrqzeng/cloudnet/internal/tunnel"
)

func TestFrameRouteNodesUsesProxyPath(t *testing.T) {
	got := frameRouteNodes(tunnel.Frame{
		SrcNode: 200,
		Path:    []uint32{100, 101},
		HopList: []uint32{1},
		DstNode: 1,
	})
	want := []uint32{200, 100, 101, 1}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("route nodes = %v, want %v", got, want)
	}
}

func TestFrameRouteNodesFallsBackToHopList(t *testing.T) {
	got := frameRouteNodes(tunnel.Frame{
		SrcNode: 200,
		HopList: []uint32{101, 1},
		DstNode: 1,
	})
	want := []uint32{200, 101, 1}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("route nodes = %v, want %v", got, want)
	}
}
