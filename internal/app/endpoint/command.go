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
	Listen         string   `yaml:"listen"`
	UDPListen      string   `yaml:"udpListen"`
	ForwardNode    uint32   `yaml:"forwardNode"`
	ForwardPort    uint16   `yaml:"forwardPort"`
	ProxyIngress   string   `yaml:"proxyIngress"`
	ProxyIngresses []string `yaml:"proxyIngresses"`
	Socket         string   `yaml:"socket"`

	HTTPListen  string   `yaml:"httpListen"`
	HTTPRoutes  []string `yaml:"httpRoute"`
	HTTPTLSCert string   `yaml:"httpTLSCert"`
	HTTPTLSKey  string   `yaml:"httpTLSKey"`
	HTTPMaxBody int64    `yaml:"httpMaxBody"`
	HTTPTimeout string   `yaml:"httpTimeout"`
	HTTPRPS     float64  `yaml:"httpRPS"`
	HTTPBurst   int      `yaml:"httpBurst"`

	SessionKey        string   `yaml:"sessionKey"`
	SessionPrivateKey string   `yaml:"sessionPrivateKey"`
	SessionSigningKey string   `yaml:"sessionSigningKey"`
	EmbedPublicKeys   []string `yaml:"embedPublicKey"`
	KeyBundleURL      string   `yaml:"keyBundleURL"`
	KeyWatchURL       string   `yaml:"keyWatchURL"`

	NTPServer   string `yaml:"ntpServer"`
	NTPInterval string `yaml:"ntpInterval"`
}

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
			httpTimeout, err := durationOr(fc.HTTPTimeout, types.DefaultHTTPTimeout)
			if err != nil {
				return fmt.Errorf("httpTimeout: %w", err)
			}
			ntpInterval, err := durationOr(fc.NTPInterval, types.DefaultNTPInterval)
			if err != nil {
				return fmt.Errorf("ntpInterval: %w", err)
			}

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

func durationOr(raw string, fallback time.Duration) (time.Duration, error) {
	if raw == "" {
		return fallback, nil
	}
	return time.ParseDuration(raw)
}
