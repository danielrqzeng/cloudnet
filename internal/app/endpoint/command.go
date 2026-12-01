package appendpoint

import (
	"context"
	"encoding/base64"
	"fmt"
	"os/signal"
	"syscall"
	"time"

	"github.com/spf13/cobra"

	"github.com/danielrqzeng/cloudnet/internal/clock"
	"github.com/danielrqzeng/cloudnet/internal/configfile"
	"github.com/danielrqzeng/cloudnet/internal/endpoint"
	"github.com/danielrqzeng/cloudnet/internal/httpgw"
	"github.com/danielrqzeng/cloudnet/internal/types"
)

type fileConfig struct {
	// Listen is the local TCP ingress. Empty disables TCP access.
	Listen string `yaml:"listen"`
	// UDPListen is the optional local UDP ingress.
	UDPListen string `yaml:"udpListen"`
	// ForwardNode is the destination node id for accepted connections.
	ForwardNode uint32 `yaml:"forwardNode"`
	// ForwardPort is the destination service port.
	ForwardPort uint16 `yaml:"forwardPort"`
	// ProxyIngress is the primary local proxy ingress address.
	ProxyIngress string `yaml:"proxyIngress"`
	// ProxyIngresses are additional first-hop candidates.
	ProxyIngresses []string `yaml:"proxyIngresses"`
	// Socket is the optional local UDS for overlay delivery.
	Socket string `yaml:"socket"`

	// HTTPListen is the optional HTTP L7 ingress address.
	HTTPListen string `yaml:"httpListen"`
	// HTTPRoutes are host/path=node:port L7 routes.
	HTTPRoutes []string `yaml:"httpRoute"`
	// HTTPTLSCert is the HTTP ingress certificate path.
	HTTPTLSCert string `yaml:"httpTLSCert"`
	// HTTPTLSKey is the HTTP ingress private-key path.
	HTTPTLSKey string `yaml:"httpTLSKey"`
	// HTTPMaxBody is the maximum request body in bytes; zero means unlimited.
	HTTPMaxBody int64 `yaml:"httpMaxBody"`
	// HTTPTimeoutSecond is the upstream timeout in integer seconds.
	HTTPTimeoutSecond int64 `yaml:"httpTimeoutSecond"`
	// HTTPRPS is the per-second request limit; zero disables limiting.
	HTTPRPS float64 `yaml:"httpRPS"`
	// HTTPBurst is the rate-limit burst size.
	HTTPBurst int `yaml:"httpBurst"`

	// SessionKey is a base64 end-to-end PSK (16/24/32 bytes).
	SessionKey string `yaml:"sessionKey"`
	// SessionPrivateKey is a base64 X25519 private key (32 bytes).
	SessionPrivateKey string `yaml:"sessionPrivateKey"`
	// SessionSigningKey is a base64 Ed25519 signing key (32 or 64 bytes).
	SessionSigningKey string `yaml:"sessionSigningKey"`
	// EmbedPublicKeys are trusted embed Ed25519 public keys (base64, 32 bytes).
	EmbedPublicKeys []string `yaml:"embedPublicKey"`
	// KeyBundleURL is the mgr URL for trusted embed public keys.
	KeyBundleURL string `yaml:"keyBundleURL"`
	// KeyWatchURL is the mgr SSE URL for live key revocation.
	KeyWatchURL string `yaml:"keyWatchURL"`

	// NTPServer is the NTP server. Empty uses the host clock in development.
	NTPServer string `yaml:"ntpServer"`
	// NTPIntervalSecond is the NTP resync interval in integer seconds.
	NTPIntervalSecond int64 `yaml:"ntpIntervalSecond"`
}

// NewCommand builds the cloudnet-endpoint command. Startup is configured only by YAML.
func NewCommand() *cobra.Command {
	var configFile string
	cmd := &cobra.Command{
		Use:   types.BinaryEndpoint,
		Short: "Run a local endpoint agent",
		RunE: func(cmd *cobra.Command, args []string) error {
			if configFile == "" {
				return fmt.Errorf("--config is required")
			}
			var fc fileConfig
			if err := configfile.LoadInto(configFile, &fc); err != nil {
				return err
			}
			key, err := decodeOptional(fc.SessionKey, 16, 24, 32)
			if err != nil {
				return fmt.Errorf("sessionKey: %w", err)
			}
			priv, err := decodeOptional(fc.SessionPrivateKey, 32)
			if err != nil {
				return fmt.Errorf("sessionPrivateKey: %w", err)
			}
			sign, err := decodeOptional(fc.SessionSigningKey, 32, 64)
			if err != nil {
				return fmt.Errorf("sessionSigningKey: %w", err)
			}
			var embedPubs [][]byte
			for _, raw := range fc.EmbedPublicKeys {
				k, err := decodeOptional(raw, 32)
				if err != nil {
					return fmt.Errorf("embedPublicKey: %w", err)
				}
				embedPubs = append(embedPubs, k)
			}
			httpTimeout := secondsOr(fc.HTTPTimeoutSecond, types.DefaultHTTPTimeout)
			ntpInterval := secondsOr(fc.NTPIntervalSecond, types.DefaultNTPInterval)

			e := endpoint.New(endpoint.Config{
				ListenAddr: fc.Listen, UDPListenAddr: fc.UDPListen,
				ForwardNode: fc.ForwardNode, ForwardPort: fc.ForwardPort,
				ProxyIngress: fc.ProxyIngress, ProxyIngresses: fc.ProxyIngresses,
				Socket: fc.Socket, SessionKey: key, SessionPrivateKey: priv,
				SessionSigningKey: sign, EmbedPublicKeys: embedPubs,
				KeyBundleURL: fc.KeyBundleURL, KeyWatchURL: fc.KeyWatchURL,
			})
			ctx, stop := signal.NotifyContext(context.Background(), syscall.SIGINT, syscall.SIGTERM)
			defer stop()

			var clk clock.Clock = clock.System{}
			if fc.NTPServer != "" {
				ntp := clock.NewNTP(fc.NTPServer, ntpInterval)
				if err := ntp.Run(ctx); err != nil {
					return fmt.Errorf("initial ntp sync: %w", err)
				}
				clk = ntp
			}
			e.SetClock(clk)

			if fc.HTTPListen != "" {
				routes := make([]httpgw.Route, 0, len(fc.HTTPRoutes))
				for _, raw := range fc.HTTPRoutes {
					r, err := httpgw.ParseRoute(raw)
					if err != nil {
						return err
					}
					routes = append(routes, r)
				}
				gw := httpgw.New(httpgw.Config{
					ListenAddr: fc.HTTPListen, ProxyIngress: fc.ProxyIngress, Routes: routes,
					TLSCertFile: fc.HTTPTLSCert, TLSKeyFile: fc.HTTPTLSKey,
					MaxBodyBytes: fc.HTTPMaxBody, UpstreamTimeout: httpTimeout,
					RequestsPerSec: fc.HTTPRPS, Burst: fc.HTTPBurst,
				})
				go func() { _ = gw.Run(ctx) }()
			}
			return e.Run(ctx)
		},
	}
	cmd.Flags().StringVarP(&configFile, "config", "c", "", "YAML config file")
	return cmd
}

// decodeOptional decodes an optional base64 value and checks its allowed lengths.
func decodeOptional(raw string, sizes ...int) ([]byte, error) {
	if raw == "" {
		return nil, nil
	}
	b, err := base64.StdEncoding.DecodeString(raw)
	if err != nil {
		return nil, err
	}
	for _, size := range sizes {
		if len(b) == size {
			return b, nil
		}
	}
	return nil, fmt.Errorf("decoded length %d is not one of %v", len(b), sizes)
}

// secondsOr converts integer seconds to a duration, using fallback for zero or negative values.
func secondsOr(seconds int64, fallback time.Duration) time.Duration {
	if seconds <= 0 {
		return fallback
	}
	return time.Duration(seconds) * time.Second
}
