package etcdutil

import (
	"crypto/tls"
	"crypto/x509"
	"fmt"
	"os"
	"time"

	clientv3 "go.etcd.io/etcd/client/v3"
)

// TLSConfig 构建客户端 TLS 配置。仅提供 caFile 时，它校验
// 服务端；同时提供 cert/key 时，它还会出示客户端证书（mTLS）。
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

// New 创建一个带可选 mTLS 的 etcd 客户端。
func New(endpoints []string, caFile, certFile, keyFile string) (*clientv3.Client, error) {
	return NewWithAuth(endpoints, caFile, certFile, keyFile, "", "")
}

// NewWithAuth 创建一个带可选 mTLS 和用户名/密码的 etcd 客户端。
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
