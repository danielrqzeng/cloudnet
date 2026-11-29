package node

import (
	"context"
	"os"
	"testing"
	"time"

	clientv3 "go.etcd.io/etcd/client/v3"

	"github.com/danielrqzeng/cloudnet/internal/model"
)

func TestRegisterWithLease(t *testing.T) {
	ep := os.Getenv("ETCD_ENDPOINTS")
	if ep == "" {
		t.Skip("ETCD_ENDPOINTS not set")
	}
	cli, err := clientv3.New(clientv3.Config{Endpoints: []string{ep}, DialTimeout: 5 * time.Second})
	if err != nil {
		t.Fatal(err)
	}
	defer cli.Close()

	reg := model.NodeRegistration{ID: "agent-test", Labels: map[string]string{"env": "test"}}
	a := NewAgent(cli, "/cloudnet-agent-test", reg, 30*time.Second)
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	go func() { _ = a.Run(ctx) }()

	deadline := time.Now().Add(5 * time.Second)
	for {
		resp, err := cli.Get(ctx, "/cloudnet-agent-test/nodes/agent-test")
		if err == nil && len(resp.Kvs) == 1 {
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("node key not registered")
		}
		time.Sleep(50 * time.Millisecond)
	}

	cancel()
	time.Sleep(200 * time.Millisecond)
	resp, err := cli.Get(context.Background(), "/cloudnet-agent-test/nodes/agent-test")
	if err == nil && len(resp.Kvs) != 0 {
		t.Fatal("lease not revoked")
	}
}
