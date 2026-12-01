package tunnel

import (
	"context"
	"crypto/tls"
	"crypto/x509"
	"fmt"
	"net"
	"time"

	"github.com/quic-go/quic-go"

	"github.com/danielrqzeng/cloudnet/internal/pki"
)

const ALPN = "cloudnet/1"

func quicConfig() *quic.Config {
	return &quic.Config{
		KeepAlivePeriod: 10 * time.Second,
		MaxIdleTimeout:  30 * time.Second,
	}
}

// Listener accepts QUIC links over mTLS.
type Listener struct {
	ln *quic.Listener
}

// Listen starts a QUIC listener over mTLS.
func Listen(addr string, tlsConf *tls.Config) (*Listener, error) {
	ln, err := quic.ListenAddr(addr, tlsConf, quicConfig())
	if err != nil {
		return nil, err
	}
	return &Listener{ln: ln}, nil
}

// Addr returns the QUIC listener address.
func (l *Listener) Addr() net.Addr { return l.ln.Addr() }

// Close stops the QUIC listener.
func (l *Listener) Close() error { return l.ln.Close() }

// Accept accepts one QUIC connection as a Link.
func (l *Listener) Accept(ctx context.Context) (*Link, error) {
	conn, err := l.ln.Accept(ctx)
	if err != nil {
		return nil, err
	}
	return &Link{conn: conn}, nil
}

// Link is one QUIC connection between two proxies.
type Link struct {
	conn quic.Connection
}

// Dial opens a QUIC link to a peer.
func Dial(ctx context.Context, addr string, tlsConf *tls.Config) (*Link, error) {
	conn, err := quic.DialAddr(ctx, addr, tlsConf, quicConfig())
	if err != nil {
		return nil, err
	}
	return &Link{conn: conn}, nil
}

// OpenStream opens a raw QUIC stream.
func (l *Link) OpenStream(ctx context.Context) (quic.Stream, error) {
	return l.conn.OpenStreamSync(ctx)
}

// Open implements Linker.
func (l *Link) Open(ctx context.Context) (Stream, error) {
	return l.OpenStream(ctx)
}

// AcceptStream accepts a raw QUIC stream.
func (l *Link) AcceptStream(ctx context.Context) (quic.Stream, error) {
	return l.conn.AcceptStream(ctx)
}

// RemoteAddr returns the peer address.
func (l *Link) RemoteAddr() net.Addr { return l.conn.RemoteAddr() }

// Close closes the QUIC connection.
func (l *Link) Close() error {
	return l.conn.CloseWithError(0, "closed")
}

// ServerTLS requires a client certificate signed by caPEM.
// ServerTLS builds an mTLS server config.
func ServerTLS(certPEM, keyPEM, caPEM []byte) (*tls.Config, error) {
	cert, err := tls.X509KeyPair(certPEM, keyPEM)
	if err != nil {
		return nil, err
	}
	pool := x509.NewCertPool()
	if !pool.AppendCertsFromPEM(caPEM) {
		return nil, fmt.Errorf("bad ca pem")
	}
	return &tls.Config{
		Certificates: []tls.Certificate{cert},
		ClientCAs:    pool,
		ClientAuth:   tls.RequireAndVerifyClientCert,
		MinVersion:   tls.VersionTLS13,
		NextProtos:   []string{ALPN},
	}, nil
}

// ClientTLS verifies the server certificate against caPEM. M0 certificates
// carry only URI SANs, so hostname verification is replaced by a CA check.
// ClientTLS builds an mTLS client config.
func ClientTLS(certPEM, keyPEM, caPEM []byte) (*tls.Config, error) {
	cert, err := tls.X509KeyPair(certPEM, keyPEM)
	if err != nil {
		return nil, err
	}
	pool := x509.NewCertPool()
	if !pool.AppendCertsFromPEM(caPEM) {
		return nil, fmt.Errorf("bad ca pem")
	}
	return &tls.Config{
		Certificates:       []tls.Certificate{cert},
		MinVersion:         tls.VersionTLS13,
		NextProtos:         []string{ALPN},
		InsecureSkipVerify: true, // replaced by VerifyPeerCertificate below
		VerifyPeerCertificate: func(rawCerts [][]byte, _ [][]*x509.Certificate) error {
			if len(rawCerts) == 0 {
				return fmt.Errorf("no server certificate")
			}
			leaf, err := x509.ParseCertificate(rawCerts[0])
			if err != nil {
				return err
			}
			_, err = leaf.Verify(x509.VerifyOptions{
				Roots:     pool,
				KeyUsages: []x509.ExtKeyUsage{x509.ExtKeyUsageServerAuth},
			})
			return err
		},
	}, nil
}

// ServerTLSWithCRL adds a CRL check on top of the normal mTLS verification.
// ServerTLSWithCRL builds an mTLS server config with CRL checking.
func ServerTLSWithCRL(certPEM, keyPEM, caPEM, crlPEM []byte) (*tls.Config, error) {
	cfg, err := ServerTLS(certPEM, keyPEM, caPEM)
	if err != nil {
		return nil, err
	}
	verify, err := pki.CRLVerifier(crlPEM)
	if err != nil {
		return nil, err
	}
	cfg.VerifyPeerCertificate = verify
	return cfg, nil
}

// ClientTLSWithCRL builds an mTLS client config with CRL checking.
func ClientTLSWithCRL(certPEM, keyPEM, caPEM, crlPEM []byte) (*tls.Config, error) {
	cfg, err := ClientTLS(certPEM, keyPEM, caPEM)
	if err != nil {
		return nil, err
	}
	verify, err := pki.CRLVerifier(crlPEM)
	if err != nil {
		return nil, err
	}
	cfg.VerifyPeerCertificate = verify
	return cfg, nil
}
