package mgr

import (
	"context"
	"net/http"
	"testing"
	"time"

	"github.com/danielrqzeng/cloudnet/internal/configstore"
)

func TestTrafficFlowAggregatesNodeInAndOut(t *testing.T) {
	s, ts := authServer(t)
	defer ts.Close()
	s.now = func() time.Time {
		return time.Date(2025, 12, 13, 10, 30, 0, 0, time.UTC)
	}
	kv := s.trafficKV
	ctx := context.Background()
	for _, item := range []struct {
		key, value string
	}{
		{"/cloudnet/traffic/300/1765620000/in/1/300", `{"packets":10,"bytes":1000}`},
		{"/cloudnet/traffic/300/1765620000/in/200/300", `{"packets":5,"bytes":500}`},
		{"/cloudnet/traffic/300/1765620000/out/300/1", `{"packets":8,"bytes":800}`},
		{"/cloudnet/traffic/300/1765620000/out/300/200", `{"packets":3,"bytes":300}`},
		{"/cloudnet/traffic/300/1765621500/in/1/300", `{"packets":1,"bytes":10}`},
		{"/cloudnet/traffic/300/1765621500/out/300/1", `{"packets":2,"bytes":20}`},
		// Older bucket must not leak into the one-hour window.
		{"/cloudnet/traffic/300/1765616400/in/1/300", `{"packets":99,"bytes":9999}`},
		// Another node's rows must not leak into node 100.
		{"/cloudnet/traffic/301/1765621500/in/300/301", `{"packets":77,"bytes":7777}`},
	} {
		if err := kv.Put(ctx, item.key, item.value); err != nil {
			t.Fatal(err)
		}
	}

	get := func(data map[string]any) *trafficFlowResponse {
		t.Helper()
		resp := doAPI(t, ts.URL+"/cloudnet/mgr/api/v1/traffic/flow", "admin-token", data)
		if resp.StatusCode != http.StatusOK {
			resp.Body.Close()
			t.Fatalf("status %d", resp.StatusCode)
		}
		var out trafficFlowResponse
		decodeAPIData(t, resp, &out)
		return &out
	}

	hour := get(map[string]any{"node": "300", "window": "1h", "timezone": "UTC"})
	if hour.Node != 300 || hour.NodeLabel != "proxy300" || hour.NodeType != "proxy" {
		t.Fatalf("node = %+v", hour)
	}
	if hour.InBytes != 1510 || hour.OutBytes != 1120 {
		t.Fatalf("totals in=%d out=%d", hour.InBytes, hour.OutBytes)
	}
	if len(hour.In) != 2 || hour.In[0].Neighbor != 1 || hour.In[0].Bytes != 1010 || hour.In[0].Label != "embed1" || hour.In[0].Type != "embed" {
		t.Fatalf("in = %+v", hour.In)
	}
	if len(hour.Out) != 2 || hour.Out[0].Neighbor != 1 || hour.Out[0].Bytes != 820 || hour.Out[0].Label != "embed1" {
		t.Fatalf("out = %+v", hour.Out)
	}

	short := get(map[string]any{"node": "300", "window": "5m", "timezone": "UTC"})
	if short.InBytes != 10 || short.OutBytes != 20 || len(short.In) != 1 || len(short.Out) != 1 {
		t.Fatalf("5m = %+v", short)
	}
	currentHour := get(map[string]any{"node": "300", "window": "hour", "timezone": "UTC"})
	if currentHour.InBytes != 1510 || currentHour.OutBytes != 1120 {
		t.Fatalf("current hour = %+v", currentHour)
	}
	day := get(map[string]any{"node": "300", "window": "day", "timezone": "UTC"})
	if day.InBytes != 11509 || day.OutBytes != 1120 {
		t.Fatalf("day = %+v", day)
	}

	resp := doAPI(t, ts.URL+"/cloudnet/mgr/api/v1/traffic/flow", "admin-token", map[string]any{"window": "1h", "timezone": "UTC"})
	resp.Body.Close()
	if resp.StatusCode != http.StatusBadRequest {
		t.Fatalf("missing node: status %d", resp.StatusCode)
	}
}

func TestTrafficFlowRejectsUnknownWindow(t *testing.T) {
	s, ts := authServer(t)
	defer ts.Close()
	s.SetTraffic(configstore.NewMemoryKV(), "/cloudnet")
	resp := doAPI(t, ts.URL+"/cloudnet/mgr/api/v1/traffic/flow", "admin-token", map[string]any{"node": "300", "window": "24h"})
	resp.Body.Close()
	if resp.StatusCode != http.StatusBadRequest {
		t.Fatalf("status %d", resp.StatusCode)
	}
}
