package endpoint

import (
	"context"
	"os"
	"path/filepath"
	"testing"
	"time"

	"google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/credentials/insecure"
	"google.golang.org/grpc/status"

	"github.com/yourorg/cloudnet/internal/model"
	pb "github.com/yourorg/cloudnet/pkg/cloudnetpb/cloudnet/v1"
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

func TestLeaseConflictAndRelease(t *testing.T) {
	ctl := startControl(t, Config{})
	conn, err := grpc.NewClient("unix://"+ctl, grpc.WithTransportCredentials(insecure.NewCredentials()))
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close()
	client := pb.NewAgentClient(conn)
	ctx := context.Background()

	first, err := client.Listen(ctx, &pb.ListenRequest{
		Scheme: "tcp", Addr: "127.0.0.1:0", DataSocket: filepath.Join(t.TempDir(), "d.sock"),
	})
	if err != nil {
		t.Fatal(err)
	}
	if first.LeaseId == "" || first.Addr == "" {
		t.Fatalf("bad response %+v", first)
	}

	if _, err := client.Listen(ctx, &pb.ListenRequest{
		Scheme: "tcp", Addr: first.Addr, DataSocket: filepath.Join(t.TempDir(), "d2.sock"),
	}); status.Code(err) != codes.AlreadyExists {
		t.Fatalf("second listen: %v", err)
	}

	if _, err := client.Release(ctx, &pb.ReleaseRequest{LeaseId: first.LeaseId}); err != nil {
		t.Fatal(err)
	}
	second, err := client.Listen(ctx, &pb.ListenRequest{
		Scheme: "tcp", Addr: first.Addr, DataSocket: filepath.Join(t.TempDir(), "d3.sock"),
	})
	if err != nil {
		t.Fatalf("re-listen after release: %v", err)
	}
	_, _ = client.Release(ctx, &pb.ReleaseRequest{LeaseId: second.LeaseId})
}

func TestLeasePortRange(t *testing.T) {
	ctl := startControl(t, Config{PortRanges: []model.PortRange{{Start: 20000, End: 20010}}})
	conn, err := grpc.NewClient("unix://"+ctl, grpc.WithTransportCredentials(insecure.NewCredentials()))
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close()
	client := pb.NewAgentClient(conn)

	_, err = client.Listen(context.Background(), &pb.ListenRequest{
		Scheme: "tcp", Addr: "127.0.0.1:20050", DataSocket: "/tmp/unused.sock",
	})
	if status.Code(err) != codes.InvalidArgument {
		t.Fatalf("got %v, want InvalidArgument", err)
	}
}
