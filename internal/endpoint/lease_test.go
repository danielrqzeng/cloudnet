package endpoint

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/danielrqzeng/cloudnet/internal/model"
)

func startControl(t *testing.T, cfg Config) string {
	t.Helper()
	dir := t.TempDir()
	ctl := filepath.Join(dir, "ctl.sock")
	cfg.ControlSocket = ctl
	ctx, cancel := context.WithCancel(context.Background())
	t.Cleanup(cancel)
	go func() { _ = New(cfg).Run(ctx) }()

	deadline := time.Now().Add(3 * time.Second)
	for {
		if _, err := os.Stat(ctl); err == nil {
			return ctl
		}
		if time.Now().After(deadline) {
			t.Fatal("control socket not ready")
		}
		time.Sleep(20 * time.Millisecond)
	}
}

func controlHTTP(t *testing.T, socket string) *http.Client {
	t.Helper()
	tr := &http.Transport{
		DialContext: func(ctx context.Context, _, _ string) (net.Conn, error) {
			var d net.Dialer
			return d.DialContext(ctx, "unix", socket)
		},
	}
	return &http.Client{Transport: tr, Timeout: 3 * time.Second}
}

func controlPost(t *testing.T, client *http.Client, path string, body any) (int, map[string]any) {
	t.Helper()
	b, _ := json.Marshal(body)
	resp, err := client.Post("http://endpoint"+path, "application/json", bytes.NewReader(b))
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	data, _ := io.ReadAll(resp.Body)
	var out map[string]any
	_ = json.Unmarshal(data, &out)
	return resp.StatusCode, out
}

func TestLeaseConflictAndRelease(t *testing.T) {
	ctl := startControl(t, Config{})
	client := controlHTTP(t, ctl)

	status, first := controlPost(t, client, "/v1/listen", map[string]string{
		"scheme": "tcp", "addr": "127.0.0.1:0",
		"data_socket": filepath.Join(t.TempDir(), "d.sock"),
	})
	if status != http.StatusOK {
		t.Fatalf("listen status %d: %v", status, first)
	}
	addr, _ := first["addr"].(string)
	leaseID, _ := first["lease_id"].(string)
	if addr == "" || leaseID == "" {
		t.Fatalf("bad response %+v", first)
	}

	status, _ = controlPost(t, client, "/v1/listen", map[string]string{
		"scheme": "tcp", "addr": addr,
		"data_socket": filepath.Join(t.TempDir(), "d2.sock"),
	})
	if status != http.StatusConflict {
		t.Fatalf("second listen status %d", status)
	}

	status, _ = controlPost(t, client, "/v1/release", map[string]string{"lease_id": leaseID})
	if status != http.StatusOK {
		t.Fatalf("release status %d", status)
	}
	status, second := controlPost(t, client, "/v1/listen", map[string]string{
		"scheme": "tcp", "addr": addr,
		"data_socket": filepath.Join(t.TempDir(), "d3.sock"),
	})
	if status != http.StatusOK {
		t.Fatalf("re-listen status %d: %v", status, second)
	}
	_, _ = controlPost(t, client, "/v1/release", map[string]string{"lease_id": second["lease_id"].(string)})
}

func TestLeasePortRange(t *testing.T) {
	ctl := startControl(t, Config{PortRanges: []model.PortRange{{Start: 20000, End: 20010}}})
	client := controlHTTP(t, ctl)
	status, body := controlPost(t, client, "/v1/listen", map[string]string{
		"scheme": "tcp", "addr": "127.0.0.1:20050", "data_socket": "/tmp/unused.sock",
	})
	if status != http.StatusBadRequest {
		t.Fatalf("status %d body %v", status, body)
	}
}

func TestUDPLeaseControl(t *testing.T) {
	ctl := startControl(t, Config{})
	client := controlHTTP(t, ctl)
	data, err := net.ListenUDP("udp", &net.UDPAddr{IP: net.ParseIP("127.0.0.1"), Port: 0})
	if err != nil {
		t.Fatal(err)
	}
	defer data.Close()

	status, body := controlPost(t, client, "/v1/listen", map[string]string{
		"scheme": "udp", "addr": "127.0.0.1:0", "data_addr": data.LocalAddr().String(),
	})
	if status != http.StatusOK {
		t.Fatalf("status %d body %v", status, body)
	}
	if body["addr"] == "" || body["lease_id"] == "" {
		t.Fatalf("bad response %+v", body)
	}
	_, _ = controlPost(t, client, "/v1/release", map[string]string{"lease_id": body["lease_id"].(string)})
}
