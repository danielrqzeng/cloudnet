package mgr

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/danielrqzeng/cloudnet/internal/configstore"
)

func TestStatAPIReadsBucketsAndFilters(t *testing.T) {
	s, ts := testServer(t)
	defer ts.Close()
	kv := configstore.NewMemoryKV()
	s.SetStat(kv, "/cloudnet")
	ctx := context.Background()
	for key, value := range map[string]string{
		"/cloudnet/stat/300/1/session":  `{"created":2,"closed":1}`,
		"/cloudnet/stat/300/1/self":     `{"packets":3,"bytes":30}`,
		"/cloudnet/stat/300/1/external": `{"packets":4,"bytes":40}`,
		"/cloudnet/stat/300/2/session":  `{"created":1,"closed":0}`,
		"/cloudnet/stat/600/1/self":     `{"packets":5,"bytes":50}`,
	} {
		if err := kv.Put(ctx, key, value); err != nil {
			t.Fatal(err)
		}
	}
	get := func(query map[string]any) statResponse {
		t.Helper()
		resp := doAPI(t, ts.URL+"/cloudnet/mgr/api/v1/sessions/stat", "", query)
		env := readAPIEnvelope(t, resp)
		if resp.StatusCode != http.StatusOK || env.Code != 0 {
			t.Fatalf("%v status %d: code=%d msg=%s", query, resp.StatusCode, env.Code, env.Msg)
		}
		var out statResponse
		if err := json.Unmarshal(env.Data, &out); err != nil {
			t.Fatal(err)
		}
		return out
	}
	got := get(map[string]any{"day": "1970-01-01", "timezone": "UTC"})
	if len(got.Rows) != 3 {
		t.Fatalf("rows = %+v", got.Rows)
	}
	first := got.Rows[0]
	if first.Bucket != 300 || first.NodeID != 1 || first.NodeLabel != "embed-1" {
		t.Fatalf("first = %+v", first)
	}
	if first.SessionCreated != 2 || first.SessionClosed != 1 || first.SelfPackets != 3 || first.SelfBytes != 30 || first.ExternalPackets != 4 || first.ExternalBytes != 40 {
		t.Fatalf("first metrics = %+v", first)
	}
	if got.Rows[1].NodeID != 2 || got.Rows[2].NodeID != 1 || got.Rows[2].Bucket != 600 {
		t.Fatalf("ordering = %+v", got.Rows)
	}
	node := get(map[string]any{"day": "1970-01-01", "timezone": "UTC", "node": "1"})
	if len(node.Rows) != 2 {
		t.Fatalf("node filter rows = %+v", node.Rows)
	}
	self := get(map[string]any{"day": "1970-01-01", "timezone": "UTC", "node": "1", "type": "self"})
	if len(self.Rows) != 2 || self.Rows[0].SessionCreated != 0 || self.Rows[0].SelfBytes != 30 || self.Rows[0].ExternalBytes != 0 {
		t.Fatalf("type filter rows = %+v", self.Rows)
	}
	session := get(map[string]any{"day": "1970-01-01", "timezone": "UTC", "type": "session"})
	if len(session.Rows) != 2 || session.Rows[1].NodeID != 2 || session.Rows[1].SessionCreated != 1 {
		t.Fatalf("session filter rows = %+v", session.Rows)
	}
	bounded := get(map[string]any{"timezone": "UTC", "from": "300", "to": "300", "node": "1"})
	if len(bounded.Rows) != 1 || bounded.Rows[0].Bucket != 300 || bounded.Rows[0].NodeID != 1 {
		t.Fatalf("from/to rows = %+v", bounded.Rows)
	}
	for _, query := range []map[string]any{{"type": "bad"}, {"node": "abc"}, {"day": "bad"}} {
		resp := doAPI(t, ts.URL+"/cloudnet/mgr/api/v1/sessions/stat", "", query)
		resp.Body.Close()
		if resp.StatusCode != http.StatusBadRequest {
			t.Fatalf("%v status %d", query, resp.StatusCode)
		}
	}
}

func TestStatAPITimezoneAndDayHour(t *testing.T) {
	s, ts := testServer(t)
	defer ts.Close()
	loc, _ := time.LoadLocation("Asia/Shanghai")
	bucket := time.Date(2026, 12, 14, 23, 0, 0, 0, loc).Unix()
	kv := configstore.NewMemoryKV()
	s.SetStat(kv, "/cloudnet")
	if err := kv.Put(context.Background(), "/cloudnet/stat/"+strconv.FormatInt(bucket, 10)+"/1/session", `{"created":1}`); err != nil {
		t.Fatal(err)
	}
	resp := doAPI(t, ts.URL+"/cloudnet/mgr/api/v1/sessions/stat", "", map[string]any{"day": "2026-12-14", "hour": 23, "timezone": "Asia/Shanghai"})
	var got statResponse
	decodeAPIData(t, resp, &got)
	if len(got.Rows) != 1 || got.Timezone != "Asia/Shanghai" || !strings.Contains(got.Rows[0].Time, "+08:00") {
		t.Fatalf("shanghai rows = %+v", got)
	}
	utcResp := doAPI(t, ts.URL+"/cloudnet/mgr/api/v1/sessions/stat", "", map[string]any{"day": "2026-12-14", "hour": 15, "timezone": "UTC"})
	var utc statResponse
	decodeAPIData(t, utcResp, &utc)
	if len(utc.Rows) != 1 || utc.Rows[0].Bucket != bucket {
		t.Fatalf("utc rows = %+v", utc)
	}
	wrongResp := doAPI(t, ts.URL+"/cloudnet/mgr/api/v1/sessions/stat", "", map[string]any{"day": "2026-12-14", "hour": 23, "timezone": "UTC"})
	var wrong statResponse
	decodeAPIData(t, wrongResp, &wrong)
	if len(wrong.Rows) != 0 {
		t.Fatalf("utc hour 23 should be empty: %+v", wrong.Rows)
	}
}

func TestSessionsPageUsesStatAPI(t *testing.T) {
	_, ts := testServer(t)
	defer ts.Close()
	resp, err := http.Get(ts.URL + "/cloudnet/mgr/sessions")
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	body, _ := io.ReadAll(resp.Body)
	text := string(body)
	for _, want := range []string{"sessions/stat", "stat-rows", "stat-day", "会话统计"} {
		if !strings.Contains(text, want) {
			t.Fatalf("sessions page missing %q", want)
		}
	}
	for _, unwanted := range []string{"/api/v1/sessions?limit=100", "session-detail"} {
		if strings.Contains(text, unwanted) {
			t.Fatalf("sessions page still contains %q", unwanted)
		}
	}
}
