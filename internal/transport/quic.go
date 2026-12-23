package transport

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

// QUICListener 在 mTLS 上接受 QUIC 链路。
type QUICListener struct {
	ln *quic.Listener
}

// Listen 启动基于 mTLS 的 QUIC 监听器。
func Listen(addr string, tlsConf *tls.Config) (*QUICListener, error) {
	ln, err := quic.ListenAddr(addr, tlsConf, quicConfig())
	if err != nil {
		return nil, err
	}
	return &QUICListener{ln: ln}, nil
}

// Addr 返回 QUIC 监听器地址。
func (l *QUICListener) Addr() net.Addr { return l.ln.Addr() }

// Close 停止 QUIC 监听器。
func (l *QUICListener) Close() error { return l.ln.Close() }

// Accept 接受一个 QUIC 连接作为 Session。
func (l *QUICListener) Accept(ctx context.Context) (Session, error) {
	conn, err := l.ln.Accept(ctx)
	if err != nil {
		return nil, err
	}
	return NewQUICSession(&Link{conn: conn}), nil
}

// Link 是两个代理之间的一条 QUIC 连接。
type Link struct {
	conn quic.Connection
}

// Dial 向对端打开一条 QUIC 链路。
func Dial(ctx context.Context, addr string, tlsConf *tls.Config) (*QUICSession, error) {
	conn, err := quic.DialAddr(ctx, addr, tlsConf, quicConfig())
	if err != nil {
		return nil, err
	}
	return NewQUICSession(&Link{conn: conn}), nil
}

// OpenStream 打开一条原始 QUIC 流。
func (l *Link) OpenStream(ctx context.Context) (quic.Stream, error) {
	return l.conn.OpenStreamSync(ctx)
}

// Open 实现 Linker 接口。
func (l *Link) Open(ctx context.Context) (Stream, error) {
	return l.OpenStream(ctx)
}

// AcceptStream 接受一条原始 QUIC 流。
func (l *Link) AcceptStream(ctx context.Context) (quic.Stream, error) {
	return l.conn.AcceptStream(ctx)
}

// RemoteAddr 返回对端地址。
func (l *Link) RemoteAddr() net.Addr { return l.conn.RemoteAddr() }

// Close 关闭 QUIC 连接。
func (l *Link) Close() error {
	return l.conn.CloseWithError(0, "closed")
}

// ServerTLS 要求客户端证书由 caPEM 签发。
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

// ClientTLS 依据 caPEM 校验服务端证书。M0 证书
// 只带 URI SAN，因此用 CA 校验替代主机名校验。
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
		InsecureSkipVerify: true, // 由下方的 VerifyPeerCertificate 接管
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

// ServerTLSWithCRL 在常规 mTLS 校验之上增加 CRL 检查。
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

// ClientTLSWithCRL 构建带 CRL 检查的 mTLS 客户端配置。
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

// QUICSession 是 QUIC Link 的服务层会话包装。
type QUICSession struct {
	link *Link
}

// NewQUICSession 把一条 QUIC Link 包装成可接受流的会话。
func NewQUICSession(link *Link) *QUICSession {
	return &QUICSession{link: link}
}

// Open 打开一条流。
func (s *QUICSession) Open(ctx context.Context) (Stream, error) {
	return s.link.Open(ctx)
}

// AcceptStream 接受一条流。
func (s *QUICSession) AcceptStream(ctx context.Context) (Stream, error) {
	return s.link.AcceptStream(ctx)
}

// Close 关闭 QUIC 连接。
func (s *QUICSession) Close() error { return s.link.Close() }

// RemoteAddr 返回对端地址。
func (s *QUICSession) RemoteAddr() net.Addr { return s.link.RemoteAddr() }
