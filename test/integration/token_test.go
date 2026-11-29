package integration

import (
	"errors"
	"fmt"
	"testing"
	"time"

	"github.com/danielrqzeng/cloudnet/internal/pki"
)

func TestEtcdJoinTokens(t *testing.T) {
	cli := startEtcd(t)
	prefix := fmt.Sprintf("/cloudnet-test-%d", time.Now().UnixNano())
	secret := []byte("shared-secret")

	issuer := pki.NewEtcdTokenStore(cli, prefix, secret)
	consumer := pki.NewEtcdTokenStore(cli, prefix, secret)

	tok, err := issuer.Issue("node-a", nil, time.Minute)
	if err != nil {
		t.Fatal(err)
	}
	if err := consumer.Consume(tok, "node-a"); err != nil {
		t.Fatalf("first consume: %v", err)
	}
	if err := consumer.Consume(tok, "node-a"); !errors.Is(err, pki.ErrTokenUsed) {
		t.Fatalf("second consume: %v", err)
	}
	if err := consumer.Consume(tok, "node-b"); !errors.Is(err, pki.ErrTokenInvalid) {
		t.Fatalf("wrong subject: %v", err)
	}
}
