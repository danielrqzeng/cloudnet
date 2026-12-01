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

type fileConfig struct {
	NodeID          uint32   `yaml:"nodeID"`
	Listen          string   `yaml:"listen"`
	Peer            string   `yaml:"peer"`
	Ingress         string   `yaml:"ingress"`
	EndpointSocket  string   `yaml:"endpointSocket"`
	Cert            string   `yaml:"cert"`
	Key             string   `yaml:"key"`
	CA              string   `yaml:"ca"`
	Etcd            string   `yaml:"etcd"`
	NodeName        string   `yaml:"nodeName"`
	Internal        string   `yaml:"internal"`
	WSListen        string   `yaml:"wsListen"`
	WSExternal      string   `yaml:"wsExternal"`
	WSInternal      string   `yaml:"wsInternal"`
	Label           []string `yaml:"label"`
	Transit         bool     `yaml:"transit"`
	Transport       string   `yaml:"transport"`
	PreferTransport string   `yaml:"preferTransport"`
	Passive         bool     `yaml:"passive"`
	EtcdCA          string   `yaml:"etcdCA"`
	EtcdCert        string   `yaml:"etcdCert"`
	EtcdKey         string   `yaml:"etcdKey"`
	EtcdUser        string   `yaml:"etcdUser"`
	EtcdPassword    string   `yaml:"etcdPassword"`
	CRL             string   `yaml:"crl"`
	Mgr             string   `yaml:"mgr"`
	AutoRenew       bool     `yaml:"autoRenew"`
	CRLURL          string   `yaml:"crlURL"`
	MgrCA           string   `yaml:"mgrCA"`
	CRLRefresh      string   `yaml:"crlRefresh"`
	NTPServer       string   `yaml:"ntpServer"`
	NTPInterval     string   `yaml:"ntpInterval"`
	RouteTTL        string   `yaml:"routeTTL"`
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
			var err error
			crlRefresh, err = durationOr(fc.CRLRefresh, types.DefaultCRLRefresh)
			if err != nil {
				return fmt.Errorf("crlRefresh: %w", err)
			}
			ntpInterval, err = durationOr(fc.NTPInterval, types.DefaultNTPInterval)
			if err != nil {
				return fmt.Errorf("ntpInterval: %w", err)
			}
			routeTTL, err = durationOr(fc.RouteTTL, types.DefaultRouteTTL)
			if err != nil {
				return fmt.Errorf("routeTTL: %w", err)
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
	return cmd
}

func durationOr(raw string, fallback time.Duration) (time.Duration, error) {
	if raw == "" {
		return fallback, nil
	}
	return time.ParseDuration(raw)
}
