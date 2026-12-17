package embed

import (
	"context"
	"fmt"
	"regexp"
	"strings"
	"time"

	"github.com/danielrqzeng/cloudnet/internal/model"
	"github.com/danielrqzeng/cloudnet/internal/types"
)

var validName = regexp.MustCompile(`^[A-Za-z0-9._-]+$`)

func validateEmbedName(name string) error {
	name = strings.TrimSpace(name)
	if name != "" && !validName.MatchString(name) {
		return fmt.Errorf("invalid embed name %q", name)
	}
	return nil
}

func registrationName(cfg Config) (string, error) {
	name := strings.TrimSpace(cfg.Name)
	if name == "" {
		if cfg.SelfNodeID == 0 {
			return "", fmt.Errorf("embed self node id is required for registration")
		}
		name = fmt.Sprintf("embed-%d", cfg.SelfNodeID)
	}
	if err := validateEmbedName(name); err != nil {
		return "", err
	}
	return name, nil
}

func registrationScheme(cfg Config) (string, error) {
	scheme := strings.ToLower(strings.TrimSpace(cfg.ProxyTransport))
	if scheme == "" {
		scheme = types.TransportQUIC
	}
	switch scheme {
	case types.TransportQUIC, types.TransportTCP, types.TransportWS:
		return scheme, nil
	default:
		return "", fmt.Errorf("unsupported embed proxy transport %q", cfg.ProxyTransport)
	}
}

func (n *Node) register(ctx context.Context) error {
	if n.cfg.Registry == nil {
		return nil
	}
	name, err := registrationName(n.cfg)
	if err != nil {
		return err
	}
	scheme, err := registrationScheme(n.cfg)
	if err != nil {
		return err
	}
	r, err := n.cfg.Registry.Claim(ctx, model.NodeRegistration{
		ID:    name,
		Index: n.cfg.SelfNodeID,
		Type:  types.NodeTypeEmbed,
		Inner: model.Inner{Scheme: scheme},
	}, 30*time.Second)
	if err != nil {
		return fmt.Errorf("embed register %s: %w", name, err)
	}
	n.mu.Lock()
	n.registration = r
	n.mu.Unlock()
	return nil
}
