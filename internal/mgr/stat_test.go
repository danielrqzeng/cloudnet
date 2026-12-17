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
	get := func(query string) statResponse {
		t.Helper()
		resp, err := http.Get(ts.URL + "/api/v1/stat?" + query)
		if err != nil {
			t.Fatal(err)
		}
		defer resp.Body.Close()
		if resp.StatusCode != http.StatusOK {
			body, _ := io.ReadAll(resp.Body)
			t.Fatalf("%s status %d: %s", query, resp.StatusCode, body)
		}
		var out statResponse
		if err := json.NewDecoder(resp.Body).Decode(&out); err != nil {
			t.Fatal(err)
		}
		return out
	}
	got := get("day=1970-01-01&tz=UTC")
	if len(got.Rows) != 3 {
		t.Fatalf("rows = %+v", got.Rows)
	}
	first := got.Rows[0]
	if first.Bucket != 300 || first.NodeID != 1 || first.NodeLabel != "endpoint-1" {
		t.Fatalf("first = %+v", first)
	}
	if first.SessionCreated != 2 || first.SessionClosed != 1 || first.SelfPackets != 3 || first.SelfBytes != 30 || first.ExternalPackets != 4 || first.ExternalBytes != 40 {
		t.Fatalf("first metrics = %+v", first)
	}
	if got.Rows[1].NodeID != 2 || got.Rows[2].NodeID != 1 || got.Rows[2].Bucket != 600 {
		t.Fatalf("ordering = %+v", got.Rows)
	}
	node := get("day=1970-01-01&tz=UTC&node=1")
	if len(node.Rows) != 2 {
		t.Fatalf("node filter rows = %+v", node.Rows)
	}
	self := get("day=1970-01-01&tz=UTC&node=1&type=self")
	if len(self.Rows) != 2 || self.Rows[0].SessionCreated != 0 || self.Rows[0].SelfBytes != 30 || self.Rows[0].ExternalBytes != 0 {
		t.Fatalf("type filter rows = %+v", self.Rows)
	}
	session := get("day=1970-01-01&tz=UTC&type=session")
	if len(session.Rows) != 2 || session.Rows[1].NodeID != 2 || session.Rows[1].SessionCreated != 1 {
		t.Fatalf("session filter rows = %+v", session.Rows)
	}
	bounded := get("tz=UTC&from=300&to=300&node=1")
	if len(bounded.Rows) != 1 || bounded.Rows[0].Bucket != 300 || bounded.Rows[0].NodeID != 1 {
		t.Fatalf("from/to rows = %+v", bounded.Rows)
	}
	for _, query := range []string{"type=bad", "node=abc", "day=bad"} {
		resp, err := http.Get(ts.URL + "/api/v1/stat?" + query)
		if err != nil {
			t.Fatal(err)
		}
		resp.Body.Close()
		if resp.StatusCode != http.StatusBadRequest {
			t.Fatalf("%s status %d", query, resp.StatusCode)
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
	resp, err := http.Get(ts.URL + "/api/v1/stat?day=2026-12-14&hour=23&tz=Asia/Shanghai")
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	var got statResponse
	if err := json.NewDecoder(resp.Body).Decode(&got); err != nil {
		t.Fatal(err)
	}
	if len(got.Rows) != 1 || got.Timezone != "Asia/Shanghai" || !strings.Contains(got.Rows[0].Time, "+08:00") {
		t.Fatalf("shanghai rows = %+v", got)
	}
	utcResp, err := http.Get(ts.URL + "/api/v1/stat?day=2026-12-14&hour=15&tz=UTC")
	if err != nil {
		t.Fatal(err)
	}
	defer utcResp.Body.Close()
	var utc statResponse
	if err := json.NewDecoder(utcResp.Body).Decode(&utc); err != nil {
		t.Fatal(err)
	}
	if len(utc.Rows) != 1 || utc.Rows[0].Bucket != bucket {
		t.Fatalf("utc rows = %+v", utc)
	}
	wrongResp, err := http.Get(ts.URL + "/api/v1/stat?day=2026-12-14&hour=23&tz=UTC")
	if err != nil {
		t.Fatal(err)
	}
	defer wrongResp.Body.Close()
	var wrong statResponse
	if err := json.NewDecoder(wrongResp.Body).Decode(&wrong); err != nil {
		t.Fatal(err)
	}
	if len(wrong.Rows) != 0 {
		t.Fatalf("utc hour 23 should be empty: %+v", wrong.Rows)
	}
}

func TestSessionsPageUsesStatAPI(t *testing.T) {
	_, ts := testServer(t)
	defer ts.Close()
	resp, err := http.Get(ts.URL + "/sessions")
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	body, _ := io.ReadAll(resp.Body)
	text := string(body)
	for _, want := range []string{"/api/v1/stat", "stat-rows", "stat-day", "会话统计"} {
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
