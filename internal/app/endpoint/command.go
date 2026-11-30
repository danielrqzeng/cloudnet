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

func NewCommand() *cobra.Command {
	var (
		configFile     string
		listen         string
		udpListen      string
		forwardNode    uint32
		forwardPort    uint16
		proxyIngress   string
		proxyIngresses []string
		socket         string
		httpListen     string
		httpRoutes     []string
		httpTLSCert    string
		httpTLSKey     string
		httpMaxBody    int64
		httpTimeout    time.Duration
		httpRPS        float64
		httpBurst      int
		sessionKey     string
		sessionPriv    string
		sessionSign    string
		embedPubKeys   []string
		keyBundleURL   string
		keyWatchURL    string
		ntpServer      string
		ntpInterval    time.Duration
	)
	cmd := &cobra.Command{
		Use:   types.BinaryEndpoint,
		Short: "Run a local endpoint agent",
		RunE: func(cmd *cobra.Command, args []string) error {
			if err := configfile.Apply(cmd, configFile); err != nil {
				return err
			}
			var key []byte
			if sessionKey != "" {
				k, err := base64.StdEncoding.DecodeString(sessionKey)
				if err != nil || (len(k) != 16 && len(k) != 24 && len(k) != 32) {
					return fmt.Errorf("session-key must be base64 16/24/32 bytes")
				}
				key = k
			}
			var priv []byte
			if sessionPriv != "" {
				k, err := base64.StdEncoding.DecodeString(sessionPriv)
				if err != nil || len(k) != 32 {
					return fmt.Errorf("session-private-key must be base64 32 bytes")
				}
				priv = k
			}
			var sign []byte
			if sessionSign != "" {
				k, err := base64.StdEncoding.DecodeString(sessionSign)
				if err != nil || (len(k) != 32 && len(k) != 64) {
					return fmt.Errorf("session-signing-key must be base64 32/64 bytes")
				}
				sign = k
			}
			var embedPubs [][]byte
			for _, raw := range embedPubKeys {
				k, err := base64.StdEncoding.DecodeString(raw)
				if err != nil || len(k) != 32 {
					return fmt.Errorf("embed-public-key must be base64 32 bytes")
				}
				embedPubs = append(embedPubs, k)
			}
			var clk clock.Clock = clock.System{}
			e := endpoint.New(endpoint.Config{
				ListenAddr: listen, UDPListenAddr: udpListen, ForwardNode: forwardNode, ForwardPort: forwardPort,
				ProxyIngress: proxyIngress, ProxyIngresses: proxyIngresses,
				Socket: socket, SessionKey: key, SessionPrivateKey: priv,
				SessionSigningKey: sign, EmbedPublicKeys: embedPubs,
				KeyBundleURL: keyBundleURL, KeyWatchURL: keyWatchURL,
			})
			ctx, stop := signal.NotifyContext(context.Background(), syscall.SIGINT, syscall.SIGTERM)
			defer stop()
			if ntpServer != "" {
				ntp := clock.NewNTP(ntpServer, ntpInterval)
				if err := ntp.Run(ctx); err != nil {
					return fmt.Errorf("initial ntp sync: %w", err)
				}
				clk = ntp
			}
			e.SetClock(clk)
			if httpListen != "" {
				routes := make([]httpgw.Route, 0, len(httpRoutes))
				for _, raw := range httpRoutes {
					r, err := httpgw.ParseRoute(raw)
					if err != nil {
						return err
					}
					routes = append(routes, r)
				}
				gw := httpgw.New(httpgw.Config{
					ListenAddr: httpListen, ProxyIngress: proxyIngress, Routes: routes,
					TLSCertFile: httpTLSCert, TLSKeyFile: httpTLSKey,
					MaxBodyBytes: httpMaxBody, UpstreamTimeout: httpTimeout,
					RequestsPerSec: httpRPS, Burst: httpBurst,
				})
				go func() { _ = gw.Run(ctx) }()
			}
			return e.Run(ctx)
		},
	}
	cmd.Flags().StringVarP(&configFile, "config", "c", "", "YAML config file")
	cmd.Flags().StringVar(&listen, "listen", types.DefaultEndpointListen, "local TCP ingress")
	cmd.Flags().StringVar(&udpListen, "udp-listen", "", "local UDP ingress (optional)")
	cmd.Flags().Uint32Var(&forwardNode, "forward-node", types.DefaultForwardNode, "destination node id")
	cmd.Flags().Uint16Var(&forwardPort, "forward-port", types.DefaultForwardPort, "destination service port")
	cmd.Flags().StringVar(&proxyIngress, "proxy-ingress", types.DefaultProxyIngress, "local proxy ingress")
	cmd.Flags().StringArrayVar(&proxyIngresses, "proxy-ingresses", nil, "additional proxy ingress candidates (repeatable)")
	cmd.Flags().StringVar(&socket, "socket", "", "UDS for overlay delivery (optional)")
	cmd.Flags().StringVar(&httpListen, "http-listen", "", "HTTP L7 ingress (optional)")
	cmd.Flags().StringArrayVar(&httpRoutes, "http-route", nil, "route host/path=node:port (repeatable)")
	cmd.Flags().StringVar(&httpTLSCert, "http-tls-cert", "", "HTTP ingress TLS certificate")
	cmd.Flags().StringVar(&httpTLSKey, "http-tls-key", "", "HTTP ingress TLS key")
	cmd.Flags().Int64Var(&httpMaxBody, "http-max-body", 0, "max request body bytes (0 = unlimited)")
	cmd.Flags().DurationVar(&httpTimeout, "http-timeout", types.DefaultHTTPTimeout, "upstream timeout")
	cmd.Flags().Float64Var(&httpRPS, "http-rps", 0, "requests per second limit (0 = unlimited)")
	cmd.Flags().IntVar(&httpBurst, "http-burst", 1, "rate limit burst")
	cmd.Flags().StringVar(&sessionKey, "session-key", "", "base64 end-to-end PSK (16/24/32 bytes)")
	cmd.Flags().StringVar(&sessionPriv, "session-private-key", "", "base64 X25519 private key (32 bytes)")
	cmd.Flags().StringVar(&sessionSign, "session-signing-key", "", "base64 Ed25519 signing key (32/64 bytes)")
	cmd.Flags().StringArrayVar(&embedPubKeys, "embed-public-key", nil, "trusted embed Ed25519 public key (repeatable, base64 32 bytes)")
	cmd.Flags().StringVar(&keyBundleURL, "key-bundle-url", "", "mgr key bundle URL for embed public keys")
	cmd.Flags().StringVar(&keyWatchURL, "key-watch-url", "", "mgr key bundle SSE URL for live revocation")
	cmd.Flags().StringVar(&ntpServer, "ntp-server", "", "NTP server (required in production)")
	cmd.Flags().DurationVar(&ntpInterval, "ntp-interval", types.DefaultNTPInterval, "NTP resync interval")
	configfile.HideFlagsExcept(cmd, "config")
	return cmd
}
