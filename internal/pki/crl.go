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

	"github.com/danielrqzeng/cloudnet/internal/matrix"
)

// Revocations stores revoked certificate serials (hex).
type Revocations interface {
	Revoke(ctx context.Context, serialHex string) error
	List(ctx context.Context) ([]string, error)
}

// MemoryRevocations keeps revoked serials in memory.
type MemoryRevocations struct {
	mu sync.RWMutex
	m  map[string]time.Time
}

// NewMemoryRevocations creates an in-memory revocation list.
func NewMemoryRevocations() *MemoryRevocations {
	return &MemoryRevocations{m: make(map[string]time.Time)}
}

// Revoke records a revoked serial.
func (s *MemoryRevocations) Revoke(_ context.Context, serialHex string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.m[serialHex] = time.Now()
	return nil
}

// List returns revoked serials.
func (s *MemoryRevocations) List(_ context.Context) ([]string, error) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	out := make([]string, 0, len(s.m))
	for serial := range s.m {
		out = append(out, serial)
	}
	return out, nil
}

// KVRevocations shares the revocation list between mgr replicas.
type KVRevocations struct {
	kv     matrix.KV
	prefix string
}

// NewKVRevocations creates a KV-backed revocation list.
func NewKVRevocations(kv matrix.KV, prefix string) *KVRevocations {
	return &KVRevocations{kv: kv, prefix: prefix}
}

// Revoke records a revoked serial in KV.
func (s *KVRevocations) Revoke(ctx context.Context, serialHex string) error {
	return s.kv.Put(ctx, s.prefix+"/revoked/"+serialHex, time.Now().UTC().Format(time.RFC3339))
}

// List returns revoked serials from KV.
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

// CRL builds a signed X.509 CRL for the given serials.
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
	return pem.EncodeToMemory(&pem.Block{Type: "X509 CRL", Bytes: der}), nil
}

// ParseCRL parses a PEM CRL.
func ParseCRL(crlPEM []byte) (*x509.RevocationList, error) {
	block, _ := pem.Decode(crlPEM)
	if block == nil {
		return nil, fmt.Errorf("invalid CRL PEM")
	}
	return x509.ParseRevocationList(block.Bytes)
}

// CRLSet is a hot-swappable CRL used by long-lived TLS configs.
type CRLSet struct {
	mu   sync.RWMutex
	list *x509.RevocationList
}

// NewCRLSet creates a reloadable CRL verifier.
func NewCRLSet() *CRLSet { return &CRLSet{} }

// Update replaces the active CRL.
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

// Verifier returns a TLS peer-certificate verifier.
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

// CRLVerifier returns a tls.Config.VerifyPeerCertificate callback that rejects
// certificates whose serial appears in the CRL.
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
