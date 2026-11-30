package appproxy

import (
	"context"
	"crypto/tls"
	"crypto/x509"
	"fmt"
	"io"
	"log"
	"net/http"
	"os"
	"os/signal"
	"path/filepath"
	"strings"
	"syscall"
	"time"

	"github.com/spf13/cobra"
	clientv3 "go.etcd.io/etcd/client/v3"

	"github.com/danielrqzeng/cloudnet/internal/clock"
	"github.com/danielrqzeng/cloudnet/internal/config"
	"github.com/danielrqzeng/cloudnet/internal/configfile"
	"github.com/danielrqzeng/cloudnet/internal/etcdutil"
	"github.com/danielrqzeng/cloudnet/internal/matrix"
	"github.com/danielrqzeng/cloudnet/internal/model"
	"github.com/danielrqzeng/cloudnet/internal/node"
	"github.com/danielrqzeng/cloudnet/internal/pki"
	"github.com/danielrqzeng/cloudnet/internal/proxy"
	"github.com/danielrqzeng/cloudnet/internal/renew"
	"github.com/danielrqzeng/cloudnet/internal/session"
	"github.com/danielrqzeng/cloudnet/internal/tunnel"
	"github.com/danielrqzeng/cloudnet/internal/types"
)

func fetchCRL(ctx context.Context, url string) ([]byte, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, url, nil)
	if err != nil {
		return nil, err
	}
	resp, err := (&http.Client{Timeout: 15 * time.Second}).Do(req)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("crl status %s", resp.Status)
	}
	return io.ReadAll(io.LimitReader(resp.Body, 4<<20))
}

func mgrHTTPClient(caFile string) (*http.Client, error) {
	tr := &http.Transport{}
	if caFile != "" {
		pemBytes, err := os.ReadFile(caFile)
		if err != nil {
			return nil, err
		}
		pool := x509.NewCertPool()
		if !pool.AppendCertsFromPEM(pemBytes) {
			return nil, fmt.Errorf("invalid mgr CA")
		}
		tr.TLSClientConfig = &tls.Config{MinVersion: tls.VersionTLS12, RootCAs: pool}
	}
	return &http.Client{Transport: tr, Timeout: 10 * time.Second}, nil
}

func NewCommand() *cobra.Command {
	var (
		configFile      string
		nodeID          uint32
		listen          string
		peer            string
		ingress         string
		endpointSocket  string
		certFile        string
		keyFile         string
		caFile          string
		etcdEndpoints   string
		nodeName        string
		transport       string
		preferTransport string
		passive         bool
		etcdCA          string
		etcdCert        string
		etcdKey         string
		crlFile         string
		internalAddr    string
		wsListen        string
		wsExternal      string
		wsInternal      string
		transit         bool
		labelFlags      []string
		mgrURL          string
		autoRenew       bool
		crlURL          string
		crlRefresh      time.Duration
		mgrCA           string
		etcdUser        string
		etcdPass        string
		ntpServer       string
		ntpInterval     time.Duration
		routeTTL        time.Duration
	)
	cmd := &cobra.Command{
		Use:   types.BinaryProxy,
		Short: "Run a data-plane proxy",
		RunE: func(cmd *cobra.Command, args []string) error {
			if err := configfile.Apply(cmd, configFile); err != nil {
				return err
			}
			certPEM, err := os.ReadFile(certFile)
			if err != nil {
				return err
			}
			keyPEM, err := os.ReadFile(keyFile)
			if err != nil {
				return err
			}
			caPEM, err := os.ReadFile(caFile)
			if err != nil {
				return err
			}
			serverTLS, err := tunnel.ServerTLS(certPEM, keyPEM, caPEM)
			if err != nil {
				return err
			}
			clientTLS, err := tunnel.ClientTLS(certPEM, keyPEM, caPEM)
			if err != nil {
				return err
			}
			if autoRenew {
				serverTLS, err = tunnel.ServerTLSFromFiles(certFile, keyFile, caFile)
				if err != nil {
					return err
				}
				clientTLS, err = tunnel.ClientTLSFromFiles(certFile, keyFile, caFile)
				if err != nil {
					return err
				}
			}
			if crlFile != "" {
				crlPEM, err := os.ReadFile(crlFile)
				if err != nil {
					return err
				}
				verify, err := pki.CRLVerifier(crlPEM)
				if err != nil {
					return err
				}
				serverTLS.VerifyPeerCertificate = verify
				clientTLS.VerifyPeerCertificate = verify
			}
			ctx, stop := signal.NotifyContext(context.Background(), syscall.SIGINT, syscall.SIGTERM)
			defer stop()

			if crlURL != "" {
				set := pki.NewCRLSet()
				pemBytes, err := fetchCRL(ctx, crlURL)
				if err != nil {
					return fmt.Errorf("initial crl fetch: %w", err)
				}
				if err := set.Update(pemBytes); err != nil {
					return err
				}
				serverTLS.VerifyPeerCertificate = set.Verifier()
				clientTLS.VerifyPeerCertificate = set.Verifier()
				go func() {
					every := crlRefresh
					if every <= 0 {
						every = time.Hour
					}
					ticker := time.NewTicker(every)
					defer ticker.Stop()
					for {
						select {
						case <-ctx.Done():
							return
						case <-ticker.C:
							if pemBytes, err := fetchCRL(ctx, crlURL); err == nil {
								_ = set.Update(pemBytes)
							}
						}
					}
				}()
			}
			scheme := types.TransportQUIC
			if transport == types.TransportTCP {
				scheme = types.TransportTCP
			} else if transport == types.TransportWS {
				scheme = types.TransportWS
			}
			labels := map[string]string{"role": types.RoleProxy, "transports": transport}
			if transit {
				labels["transit"] = "true"
			}
			switch transport {
			case types.TransportBoth:
				labels["transports"] = types.TransportQUIC + "," + types.TransportTCP
			case types.TransportAll:
				labels["transports"] = types.TransportQUIC + "," + types.TransportTCP + "," + types.TransportWS
			}
			if wsListen != "" && !strings.Contains(labels["transports"], types.TransportWS) {
				labels["transports"] += "," + types.TransportWS
			}
			if wsExternal == "" {
				wsExternal = wsListen
			}
			for _, raw := range labelFlags {
				k, v, ok := strings.Cut(raw, "=")
				if !ok || k == "" {
					return fmt.Errorf("invalid --label %q", raw)
				}
				labels[k] = v
			}
			cfg := proxy.Config{
				NodeID: nodeID, ListenAddr: listen, PeerAddr: peer,
				IngressAddr: ingress, EndpointSocket: endpointSocket,
				ServerTLS: serverTLS, ClientTLS: clientTLS,
				Transport: transport, PreferTransport: preferTransport, Passive: passive,
				WSListenAddr: wsListen,
			}
			if mgrURL != "" {
				client, err := mgrHTTPClient(mgrCA)
				if err != nil {
					return err
				}
				sink := session.NewHTTPSink(mgrURL+"/api/v1/session-batches", client)
				defer sink.Close()
				cfg.SessionSink = sink
			}

			var etcdCli *clientv3.Client
			if etcdEndpoints != "" {
				cli, err := etcdutil.NewWithAuth(strings.Split(etcdEndpoints, ","), etcdCA, etcdCert, etcdKey, etcdUser, etcdPass)
				if err != nil {
					log.Printf("etcd: %v (data plane continues)", err)
				} else {
					defer cli.Close()
					reg := model.NodeRegistration{
						ID:     nodeName,
						Index:  nodeID,
						Labels: labels,
						Inner: model.Inner{
							Scheme: scheme, ExternalAddr: listen, InternalAddr: internalAddr,
							WSExternalAddr: wsExternal, WSInternalAddr: wsInternal,
						},
					}
					go func() {
						if err := node.NewAgent(cli, types.DefaultPrefix, reg, 30*time.Second).Run(ctx); err != nil && ctx.Err() == nil {
							log.Printf("etcd register: %v", err)
						}
					}()
					cfg.KV = matrix.NewEtcdKV(cli)
					cfg.Matrix = matrix.New()
					cfg.Local = matrix.New()
					cfg.Prefix = types.DefaultPrefix
					cs := config.New(cfg.KV, types.DefaultPrefix)
					cfg.ProbeInterval = cs.Duration(ctx, "probe_interval", cfg.ProbeInterval)
					cfg.PathProbeInterval = cs.Duration(ctx, "path_probe_interval", cfg.PathProbeInterval)
					cfg.ConfigStore = cs
					etcdCli = cli
				}
			}

			var clk clock.Clock = clock.System{}
			if ntpServer != "" {
				ntp := clock.NewNTP(ntpServer, ntpInterval)
				if err := ntp.Run(ctx); err != nil {
					return fmt.Errorf("initial ntp sync: %w", err)
				}
				clk = ntp
			}
			cfg.Clock = clk
			p := proxy.New(cfg)
			p.SetContext(ctx)
			if etcdCli != nil {
				go node.NewDiscoveryCandidatesWithRemove(etcdCli, types.DefaultPrefix, nodeID, labels, p.AddPeerCandidates, p.RemovePeer).Run(ctx)
			}
			if autoRenew && mgrURL != "" {
				go renew.Run(ctx, renew.Config{
					MgrURL: mgrURL, MgrCA: mgrCA, StateDir: filepath.Dir(certFile),
					RenewBefore: 24 * time.Hour, Interval: time.Hour,
				})
			}
			return p.Run(ctx)
		},
	}
	cmd.Flags().StringVarP(&configFile, "config", "c", "", "YAML config file")
	cmd.Flags().Uint32Var(&nodeID, "node-id", 1, "numeric node id")
	cmd.Flags().StringVar(&listen, "listen", types.DefaultProxyListen, "QUIC listen address")
	cmd.Flags().StringVar(&peer, "peer", "", "peer QUIC address")
	cmd.Flags().StringVar(&ingress, "ingress", types.DefaultProxyIngress, "local endpoint ingress address")
	cmd.Flags().StringVar(&endpointSocket, "endpoint-socket", types.DefaultEndpointSocket, "local endpoint UDS")
	cmd.Flags().StringVar(&certFile, "cert", "", "node certificate PEM")
	cmd.Flags().StringVar(&keyFile, "key", "", "node key PEM")
	cmd.Flags().StringVar(&caFile, "ca", "", "CA certificate PEM")
	cmd.Flags().StringVar(&etcdEndpoints, "etcd", "", "comma-separated etcd endpoints (optional)")
	cmd.Flags().StringVar(&nodeName, "node-name", types.DefaultProxyNodeName, "node id written to etcd")
	cmd.Flags().StringVar(&internalAddr, "internal", "", "private/VPC address advertised to peers")
	cmd.Flags().StringVar(&wsListen, "ws-listen", "", "WebSocket listen address, e.g. 0.0.0.0:8443")
	cmd.Flags().StringVar(&wsExternal, "ws-external", "", "WebSocket public address advertised to peers")
	cmd.Flags().StringVar(&wsInternal, "ws-internal", "", "WebSocket private address advertised to peers")
	cmd.Flags().StringArrayVar(&labelFlags, "label", nil, "node label key=value (repeatable)")
	cmd.Flags().BoolVar(&transit, "transit", false, "act as a cross-region transit anchor")
	cmd.Flags().StringVar(&transport, "transport", types.TransportQUIC, "transport: quic, tcp, both, ws, or all")
	cmd.Flags().StringVar(&preferTransport, "prefer-transport", "", "preferred transport when --transport=both: quic or tcp")
	cmd.Flags().BoolVar(&passive, "passive", false, "do not listen; only dial peers (QUIC)")
	cmd.Flags().StringVar(&etcdCA, "etcd-ca", "", "etcd CA certificate PEM")
	cmd.Flags().StringVar(&etcdCert, "etcd-cert", "", "etcd client certificate PEM")
	cmd.Flags().StringVar(&etcdKey, "etcd-key", "", "etcd client key PEM")
	cmd.Flags().StringVar(&crlFile, "crl", "", "CRL PEM for peer certificate checks")
	cmd.Flags().StringVar(&mgrURL, "mgr", "", "mgr base URL for certificate renewal")
	cmd.Flags().BoolVar(&autoRenew, "auto-renew", false, "renew the certificate and reload it per handshake")
	cmd.Flags().StringVar(&crlURL, "crl-url", "", "mgr CRL URL to fetch periodically")
	cmd.Flags().StringVar(&mgrCA, "mgr-ca", "", "mgr HTTPS CA certificate")
	cmd.Flags().DurationVar(&crlRefresh, "crl-refresh", types.DefaultCRLRefresh, "CRL refresh interval")
	cmd.Flags().StringVar(&etcdUser, "etcd-user", "", "etcd username")
	cmd.Flags().StringVar(&etcdPass, "etcd-password", "", "etcd password")
	cmd.Flags().StringVar(&ntpServer, "ntp-server", "", "NTP server (empty uses host clock)")
	cmd.Flags().DurationVar(&ntpInterval, "ntp-interval", types.DefaultNTPInterval, "NTP resync interval")
	cmd.Flags().DurationVar(&routeTTL, "route-ttl", types.DefaultRouteTTL, "flow route cache TTL")
	configfile.HideFlagsExcept(cmd, "config")
	return cmd
}
