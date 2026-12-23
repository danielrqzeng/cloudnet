package embed

import (
	"fmt"
	"regexp"
	"strings"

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
