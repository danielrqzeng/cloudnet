package mgr

import (
	"context"
	"net/http"
	"testing"

	"github.com/danielrqzeng/cloudnet/internal/configstore"
	"github.com/danielrqzeng/cloudnet/internal/drain"
	"github.com/danielrqzeng/cloudnet/internal/model"
)

func TestDrainByIndex(t *testing.T) {
	s, ts := testServer(t)
	defer ts.Close()
	kv := configstore.NewMemoryKV()
	s.SetDrain(kv, "/cloudnet")
	ctx := context.Background()
	if err := s.store.PutNode(ctx, model.NodeRegistration{ID: "proxy-300", Index: 300, Type: "proxy"}); err != nil {
		t.Fatal(err)
	}
	resp := doAPI(t, ts.URL+"/cloudnet/mgr/api/v1/nodes/drain", s.adminToken, map[string]any{"node": "300", "grace_seconds": 30})
	if resp.StatusCode != http.StatusOK {
		resp.Body.Close()
		t.Fatalf("status %d", resp.StatusCode)
	}
	var st drain.State
	decodeAPIData(t, resp, &st)
	if st.NodeID != 300 || st.GraceSeconds != 30 {
		t.Fatalf("state %+v", st)
	}
	got, ok, err := drain.Get(ctx, kv, "/cloudnet", 300)
	if err != nil || !ok || got.ExitAt.Sub(got.CloseAt).Seconds() != 30 {
		t.Fatalf("stored %+v ok=%v err=%v", got, ok, err)
	}
}
