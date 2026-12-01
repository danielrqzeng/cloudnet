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

// fetchCRL downloads a CRL with a bounded response body.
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

// mgrHTTPClient builds an HTTP client that trusts the configured mgr CA.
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

type fileConfig struct {
	// NodeID is the numeric proxy id used in etcd and frame routing.
	NodeID uint32 `yaml:"nodeID"`
	// Listen is the QUIC/TCP listen address.
	Listen string `yaml:"listen"`
	// Peer is a single static peer address for the simple two-node mode.
	Peer string `yaml:"peer"`
	// Ingress is the local endpoint ingress address.
	Ingress string `yaml:"ingress"`
	// EndpointSocket is the local endpoint UDS used for overlay delivery.
	EndpointSocket string `yaml:"endpointSocket"`
	// Cert, Key and CA are the node certificate material paths.
	Cert string `yaml:"cert"`
	Key  string `yaml:"key"`
	CA   string `yaml:"ca"`
	// Etcd is the comma-separated etcd endpoint list.
	Etcd string `yaml:"etcd"`
	// NodeName is the human-readable node id written to etcd.
	NodeName string `yaml:"nodeName"`
	// Internal is the private/VPC address advertised to peers.
	Internal string `yaml:"internal"`
	// WSListen is the optional WebSocket listen address.
	WSListen string `yaml:"wsListen"`
	// WSExternal and WSInternal are WebSocket addresses advertised to peers.
	WSExternal string `yaml:"wsExternal"`
	WSInternal string `yaml:"wsInternal"`
	// Label are additional node labels written to etcd.
	Label []string `yaml:"label"`
	// Transit marks this proxy as a cross-region transit anchor.
	Transit bool `yaml:"transit"`
	// Transport selects quic, tcp, both, ws, or all.
	Transport string `yaml:"transport"`
	// PreferTransport selects the preferred transport when Transport is both.
	PreferTransport string `yaml:"preferTransport"`
	// Passive disables listening and only dials configured peers.
	Passive bool `yaml:"passive"`
	// EtcdCA, EtcdCert, EtcdKey, EtcdUser and EtcdPassword authenticate to etcd.
	EtcdCA       string `yaml:"etcdCA"`
	EtcdCert     string `yaml:"etcdCert"`
	EtcdKey      string `yaml:"etcdKey"`
	EtcdUser     string `yaml:"etcdUser"`
	EtcdPassword string `yaml:"etcdPassword"`
	// CRL is a local CRL PEM used to verify peer certificates.
	CRL string `yaml:"crl"`
	// Mgr is the mgr base URL used for certificate renewal.
	Mgr string `yaml:"mgr"`
	// AutoRenew reloads certificates per handshake when enabled.
	AutoRenew bool `yaml:"autoRenew"`
	// CRLURL is the mgr CRL URL fetched periodically.
	CRLURL string `yaml:"crlURL"`
	// MgrCA is the CA used to verify the mgr HTTPS endpoint.
	MgrCA string `yaml:"mgrCA"`
	// CRLRefreshSecond is the CRL refresh interval in integer seconds.
	CRLRefreshSecond int64 `yaml:"crlRefreshSecond"`
	// NTPServer is the NTP server. Empty uses the host clock in development.
	NTPServer string `yaml:"ntpServer"`
	// NTPIntervalSecond is the NTP resync interval in integer seconds.
	NTPIntervalSecond int64 `yaml:"ntpIntervalSecond"`
	// RouteTTLSecond is the route-cache TTL in integer seconds.
	RouteTTLSecond int64 `yaml:"routeTTLSecond"`
}

// NewCommand builds the cloudnet-proxy command. Startup is configured only by YAML.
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
			if configFile == "" {
				return fmt.Errorf("--config is required")
			}
			var fc fileConfig
			if err := configfile.LoadInto(configFile, &fc); err != nil {
				return err
			}
			nodeID, listen, peer, ingress = fc.NodeID, fc.Listen, fc.Peer, fc.Ingress
			endpointSocket, certFile, keyFile, caFile = fc.EndpointSocket, fc.Cert, fc.Key, fc.CA
			etcdEndpoints, nodeName, internalAddr = fc.Etcd, fc.NodeName, fc.Internal
			wsListen, wsExternal, wsInternal = fc.WSListen, fc.WSExternal, fc.WSInternal
			labelFlags, transit, transport, preferTransport, passive = fc.Label, fc.Transit, fc.Transport, fc.PreferTransport, fc.Passive
			etcdCA, etcdCert, etcdKey, etcdUser, etcdPass = fc.EtcdCA, fc.EtcdCert, fc.EtcdKey, fc.EtcdUser, fc.EtcdPassword
			crlFile, mgrURL, autoRenew, crlURL, mgrCA = fc.CRL, fc.Mgr, fc.AutoRenew, fc.CRLURL, fc.MgrCA
			ntpServer = fc.NTPServer
			if transport == "" {
				transport = types.TransportQUIC
			}
			crlRefresh = secondsOr(fc.CRLRefreshSecond, types.DefaultCRLRefresh)
			ntpInterval = secondsOr(fc.NTPIntervalSecond, types.DefaultNTPInterval)
			routeTTL = secondsOr(fc.RouteTTLSecond, types.DefaultRouteTTL)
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
				WSListenAddr: wsListen, RouteTTL: routeTTL,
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
					cfg.ProbeInterval = cs.Seconds(ctx, types.ConfigProbeIntervalSecond, cfg.ProbeInterval)
					cfg.PathProbeInterval = cs.Seconds(ctx, types.ConfigPathProbeIntervalSecond, cfg.PathProbeInterval)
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
	return cmd
}

// secondsOr converts integer seconds to a duration, using fallback for zero or negative values.
func secondsOr(seconds int64, fallback time.Duration) time.Duration {
	if seconds <= 0 {
		return fallback
	}
	return time.Duration(seconds) * time.Second
}
