package mgr

import (
	"context"
	"io"
	"net/http"
	"strings"
	"testing"

	"github.com/danielrqzeng/cloudnet/internal/configstore"
	"github.com/danielrqzeng/cloudnet/internal/model"
)

func TestNodeListIncludesEdgeOnlyEmbed(t *testing.T) {
	s, ts := testServer(t)
	defer ts.Close()
	kv := configstore.NewMemoryKV()
	s.SetTopology(kv, "/cloudnet")
	ctx := context.Background()
	if err := s.store.PutNode(ctx, model.NodeRegistration{ID: "proxy-100", Index: 100, Type: "proxy"}); err != nil {
		t.Fatal(err)
	}
	if err := kv.Put(ctx, "/cloudnet/topology/matrix/200/100", `{"from":200,"to":100,"rtt_ms":1,"loss":0,"updated":1}`); err != nil {
		t.Fatal(err)
	}
	resp := doAPI(t, ts.URL+"/cloudnet/mgr/api/v1/nodes/list", "", nil)
	var out struct {
		Nodes []nodeView `json:"nodes"`
	}
	decodeAPIData(t, resp, &out)
	var found *nodeView
	for i := range out.Nodes {
		if out.Nodes[i].ID == "embed-200" {
			found = &out.Nodes[i]
		}
	}
	if found == nil || found.Index != 200 || found.Type != "embed" || found.Registered || !found.Synthetic {
		t.Fatalf("synthetic embed=%+v", found)
	}

	resp = doAPI(t, ts.URL+"/cloudnet/mgr/api/v1/nodes/get", "", map[string]string{"node": "embed-200"})
	var detail nodeView
	decodeAPIData(t, resp, &detail)
	if detail.ID != "embed-200" || detail.Registered || !detail.Synthetic {
		t.Fatalf("detail=%+v", detail)
	}
}

func TestNodeDetailPage(t *testing.T) {
	_, ts := testServer(t)
	defer ts.Close()
	resp, err := http.Get(ts.URL + "/cloudnet/mgr/nodes")
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	body, err := io.ReadAll(resp.Body)
	if err != nil {
		t.Fatal(err)
	}
	text := string(body)
	for _, want := range []string{"详情", "mgrAPI('nodes/get'", "mgrAPI('nodes/list'", "仅拓扑发现", "注册状态"} {
		if !strings.Contains(text, want) {
			t.Fatalf("nodes page missing %q", want)
		}
	}
}
