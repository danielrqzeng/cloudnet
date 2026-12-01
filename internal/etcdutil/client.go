package etcdutil

import (
	"crypto/tls"
	"crypto/x509"
	"fmt"
	"os"
	"time"

	clientv3 "go.etcd.io/etcd/client/v3"
)

// TLSConfig builds a client TLS config. With only caFile it verifies the
// server; with cert/key it also presents a client certificate (mTLS).
func TLSConfig(caFile, certFile, keyFile string) (*tls.Config, error) {
	if caFile == "" && certFile == "" && keyFile == "" {
		return nil, nil
	}
	cfg := &tls.Config{MinVersion: tls.VersionTLS12}
	if caFile != "" {
		pem, err := os.ReadFile(caFile)
		if err != nil {
			return nil, err
		}
		pool := x509.NewCertPool()
		if !pool.AppendCertsFromPEM(pem) {
			return nil, fmt.Errorf("invalid etcd CA %s", caFile)
		}
		cfg.RootCAs = pool
	}
	if certFile != "" || keyFile != "" {
		if certFile == "" || keyFile == "" {
			return nil, fmt.Errorf("both etcd cert and key are required")
		}
		cert, err := tls.LoadX509KeyPair(certFile, keyFile)
		if err != nil {
			return nil, err
		}
		cfg.Certificates = []tls.Certificate{cert}
	}
	return cfg, nil
}

// New creates an etcd client with optional mTLS.
func New(endpoints []string, caFile, certFile, keyFile string) (*clientv3.Client, error) {
	return NewWithAuth(endpoints, caFile, certFile, keyFile, "", "")
}

// NewWithAuth creates an etcd client with optional mTLS and username/password.
func NewWithAuth(endpoints []string, caFile, certFile, keyFile, username, password string) (*clientv3.Client, error) {
	tlsCfg, err := TLSConfig(caFile, certFile, keyFile)
	if err != nil {
		return nil, err
	}
	return clientv3.New(clientv3.Config{
		Endpoints:   endpoints,
		DialTimeout: 5 * time.Second,
		TLS:         tlsCfg,
		Username:    username,
		Password:    password,
	})
}
