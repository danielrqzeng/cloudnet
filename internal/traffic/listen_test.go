package traffic

import (
	"testing"

	"github.com/danielrqzeng/cloudnet/internal/types"
)

func TestListenersExpandsInboundProtocols(t *testing.T) {
	listeners, err := Listeners([]types.AccessCapability{
		{
			Protocol:  types.NetworkTCP,
			Direction: types.AccessIn,
			BindIP:    "10.0.0.1",
			Ports: []types.PortRange{{
				Start: 18010,
				End:   18011,
			}},
		},
		{
			Protocol:  types.TransportQUIC,
			Direction: types.AccessBoth,
			Ports: []types.PortRange{{
				Start: 18020,
				End:   18020,
			}},
		},
		{
			Protocol:  types.TransportWS,
			Direction: types.AccessOut,
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	if len(listeners) != 3 {
		t.Fatalf("want 3 listeners, got %+v", listeners)
	}
	if listeners[0].Addr != "10.0.0.1:18010" || listeners[1].Addr != "10.0.0.1:18011" {
		t.Fatalf("unexpected tcp listeners: %+v", listeners[:2])
	}
	if listeners[2].Addr != "0.0.0.0:18020" || listeners[2].Protocol != types.TransportQUIC {
		t.Fatalf("unexpected quic listener: %+v", listeners[2])
	}
	if got := Protocols([]types.AccessCapability{
		{
			Protocol:  types.NetworkTCP,
			Direction: types.AccessIn,
		},
		{
			Protocol:  types.TransportQUIC,
			Direction: types.AccessOut,
		},
		{
			Protocol:  types.NetworkTCP,
			Direction: types.AccessBoth,
		},
	}); len(got) != 1 || got[0] != types.NetworkTCP {
		t.Fatalf("unexpected protocols: %+v", got)
	}
}

func TestListenersRejectsOutBindAndUDP(t *testing.T) {
	if _, err := Listeners([]types.AccessCapability{{
		Protocol:  types.NetworkTCP,
		Direction: types.AccessOut,
		BindIP:    "10.0.0.1",
	}}); err == nil {
		t.Fatal("expected out bindIP error")
	}
	if _, err := Listeners([]types.AccessCapability{{
		Protocol:  types.NetworkUDP,
		Direction: types.AccessIn,
		Ports: []types.PortRange{{
			Start: 9000,
			End:   9000,
		}},
	}}); err == nil {
		t.Fatal("expected unsupported udp listener error")
	}
}
