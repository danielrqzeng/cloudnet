package pki

import (
	"context"
	"crypto/rand"
	"crypto/x509"
	"encoding/pem"
	"fmt"
	"math/big"
	"sync"
	"time"

	"github.com/danielrqzeng/cloudnet/internal/configstore"
)

// Revocations 存储已吊销的证书序列号（十六进制）。
type Revocations interface {
	Revoke(ctx context.Context, serialHex string) error
	List(ctx context.Context) ([]string, error)
}

// MemoryRevocations 在内存中保存已吊销的序列号。
type MemoryRevocations struct {
	mu sync.RWMutex
	m  map[string]time.Time
}

// NewMemoryRevocations 创建一个内存吊销列表。
func NewMemoryRevocations() *MemoryRevocations {
	return &MemoryRevocations{m: make(map[string]time.Time)}
}

// Revoke 记录一个已吊销的序列号。
func (s *MemoryRevocations) Revoke(_ context.Context, serialHex string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.m[serialHex] = time.Now()
	return nil
}

// List 返回已吊销的序列号。
func (s *MemoryRevocations) List(_ context.Context) ([]string, error) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	out := make([]string, 0, len(s.m))
	for serial := range s.m {
		out = append(out, serial)
	}
	return out, nil
}

// KVRevocations 在 mgr 副本之间共享吊销列表。
type KVRevocations struct {
	kv     configstore.KV
	prefix string
}

// NewKVRevocations 创建一个基于 KV 的吊销列表。
func NewKVRevocations(kv configstore.KV, prefix string) *KVRevocations {
	return &KVRevocations{
		kv:     kv,
		prefix: prefix,
	}
}

// Revoke 在 KV 中记录一个已吊销的序列号。
func (s *KVRevocations) Revoke(ctx context.Context, serialHex string) error {
	return s.kv.Put(ctx, s.prefix+"/revoked/"+serialHex, time.Now().UTC().Format(time.RFC3339))
}

// List 从 KV 返回已吊销的序列号。
func (s *KVRevocations) List(ctx context.Context) ([]string, error) {
	all, err := s.kv.List(ctx, s.prefix+"/revoked/")
	if err != nil {
		return nil, err
	}
	out := make([]string, 0, len(all))
	for k := range all {
		out = append(out, k[len(s.prefix+"/revoked/"):])
	}
	return out, nil
}

// CRL 为给定的序列号构建已签名的 X.509 CRL。
func (ca *CA) CRL(serials []string, ttl time.Duration) ([]byte, error) {
	if ttl <= 0 {
		ttl = 24 * time.Hour
	}
	now := time.Now()
	entries := make([]x509.RevocationListEntry, 0, len(serials))
	for _, s := range serials {
		n, ok := new(big.Int).SetString(s, 16)
		if !ok {
			continue
		}
		entries = append(entries, x509.RevocationListEntry{
			SerialNumber:   n,
			RevocationTime: now,
		})
	}
	template := &x509.RevocationList{
		Number:                    big.NewInt(now.UnixNano()),
		ThisUpdate:                now,
		NextUpdate:                now.Add(ttl),
		RevokedCertificateEntries: entries,
	}
	der, err := x509.CreateRevocationList(rand.Reader, template, ca.Cert, ca.Key)
	if err != nil {
		return nil, err
	}
	return pem.EncodeToMemory(&pem.Block{
		Type:  "X509 CRL",
		Bytes: der,
	}), nil
}

// ParseCRL 解析 PEM CRL。
func ParseCRL(crlPEM []byte) (*x509.RevocationList, error) {
	block, _ := pem.Decode(crlPEM)
	if block == nil {
		return nil, fmt.Errorf("invalid CRL PEM")
	}
	return x509.ParseRevocationList(block.Bytes)
}

// CRLSet 是供长期存活的 TLS 配置使用的可热替换 CRL。
type CRLSet struct {
	mu   sync.RWMutex
	list *x509.RevocationList
}

// NewCRLSet 创建一个可重新加载的 CRL 校验器。
func NewCRLSet() *CRLSet { return &CRLSet{} }

// Update 替换当前生效的 CRL。
func (s *CRLSet) Update(crlPEM []byte) error {
	list, err := ParseCRL(crlPEM)
	if err != nil {
		return err
	}
	s.mu.Lock()
	s.list = list
	s.mu.Unlock()
	return nil
}

// Verifier 返回 TLS 对端证书校验函数。
func (s *CRLSet) Verifier() func(rawCerts [][]byte, chains [][]*x509.Certificate) error {
	return func(rawCerts [][]byte, _ [][]*x509.Certificate) error {
		if len(rawCerts) == 0 {
			return fmt.Errorf("no peer certificate")
		}
		cert, err := x509.ParseCertificate(rawCerts[0])
		if err != nil {
			return err
		}
		s.mu.RLock()
		list := s.list
		s.mu.RUnlock()
		if list == nil {
			return nil
		}
		for _, e := range list.RevokedCertificateEntries {
			if e.SerialNumber.Cmp(cert.SerialNumber) == 0 {
				return fmt.Errorf("certificate %s is revoked", cert.SerialNumber.Text(16))
			}
		}
		return nil
	}
}

// CRLVerifier 返回 tls.Config.VerifyPeerCertificate 回调，用于拒绝
// 序列号出现在 CRL 中的证书。
func CRLVerifier(crlPEM []byte) (func(rawCerts [][]byte, chains [][]*x509.Certificate) error, error) {
	list, err := ParseCRL(crlPEM)
	if err != nil {
		return nil, err
	}
	return func(rawCerts [][]byte, _ [][]*x509.Certificate) error {
		if len(rawCerts) == 0 {
			return fmt.Errorf("no peer certificate")
		}
		cert, err := x509.ParseCertificate(rawCerts[0])
		if err != nil {
			return err
		}
		for _, e := range list.RevokedCertificateEntries {
			if e.SerialNumber.Cmp(cert.SerialNumber) == 0 {
				return fmt.Errorf("certificate %s is revoked", cert.SerialNumber.Text(16))
			}
		}
		return nil
	}, nil
}
