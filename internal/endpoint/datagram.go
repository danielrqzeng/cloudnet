package endpoint

import (
	"sync"

	"github.com/danielrqzeng/cloudnet/internal/sessionstats"
	"github.com/danielrqzeng/cloudnet/internal/transport"
	"github.com/danielrqzeng/cloudnet/internal/tunnel"
)

// serveDatagramStream 把一条 overlay 流适配成 UDP socket。
// 每个 TypeDatagram 帧对应一个 UDP 数据报；流关闭时同时关闭 socket。
func serveDatagramStream(stream transport.Stream, conn interface {
	Read([]byte) (int, error)
	Write([]byte) (int, error)
	Close() error
}, session *sessionstats.Session) {
	var once sync.Once
	closeAll := func() {
		once.Do(func() {
			_ = conn.Close()
			_ = stream.Close()
		})
	}
	done := make(chan struct{})
	go func() {
		defer close(done)
		for {
			f, err := tunnel.ReadFrame(stream)
			if err != nil {
				closeAll()
				return
			}
			if f.Type != tunnel.TypeDatagram {
				continue
			}
			if _, err := conn.Write(f.Payload); err != nil {
				closeAll()
				return
			}
			if session != nil {
				session.AddSelf(1, uint64(len(f.Payload)))
			}
		}
	}()
	buf := make([]byte, 65535)
	for {
		n, err := conn.Read(buf)
		if err != nil {
			closeAll()
			break
		}
		payload := append([]byte(nil), buf[:n]...)
		if err := tunnel.WriteFrame(stream, tunnel.Frame{Type: tunnel.TypeDatagram, Payload: payload}); err != nil {
			closeAll()
			break
		}
		if session != nil {
			session.AddExternal(1, uint64(n))
		}
	}
	<-done
}
