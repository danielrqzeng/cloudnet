package integration

import (
	"context"
	"testing"
	"time"

	clientv3 "go.etcd.io/etcd/client/v3"

	"github.com/danielrqzeng/cloudnet/internal/etcdrbac"
)

func TestEtcdNodeRBAC(t *testing.T) {
	cli := startEtcd(t)
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()

	if err := etcdrbac.Bootstrap(ctx, cli, "root", "rootpw"); err != nil {
		t.Fatal(err)
	}
	root, err := clientv3.New(clientv3.Config{
		Endpoints: cli.Endpoints(), DialTimeout: 5 * time.Second,
		Username: "root", Password: "rootpw",
	})
	if err != nil {
		t.Fatal(err)
	}
	defer root.Close()

	creds, err := etcdrbac.New(root, "/cloudnet").ProvisionNode(ctx, "node-a", 1)
	if err != nil {
		t.Fatal(err)
	}
	node, err := clientv3.New(clientv3.Config{
		Endpoints: cli.Endpoints(), DialTimeout: 5 * time.Second,
		Username: creds.User, Password: creds.Password,
	})
	if err != nil {
		t.Fatal(err)
	}
	defer node.Close()

	if _, err := node.Put(ctx, "/cloudnet/stats/1", "ok"); err != nil {
		t.Fatalf("own stats write: %v", err)
	}
	if _, err := node.Put(ctx, "/cloudnet/stats/2", "no"); err == nil {
		t.Fatal("node was allowed to write another node's stats")
	}
	if _, err := node.Get(ctx, "/cloudnet/topology/matrix"); err != nil {
		t.Fatalf("topology read: %v", err)
	}
}
