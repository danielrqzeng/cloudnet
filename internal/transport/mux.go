// mux.go 在单个 net.Conn 上实现多流复用（CNMUX1）。
//
// 一条物理连接承载一条 MuxSession，会话内每条逻辑流有独立的
// stream ID。initiator 使用奇数 ID，acceptor 使用偶数 ID，
// 因此两端可以在同一连接上同时 Open，不会分配出冲突的 ID。
//
// 帧格式（网络字节序）：
//
//	+--------+-----------+----------------+
//	| type   | stream id | payload length |
//	| 1 byte | 4 bytes   | 4 bytes        |
//	+--------+-----------+----------------+
//
// 帧类型：SYN(1) / DATA(2) / FIN(3) / RST(4)。SYN 和 FIN 不带
// payload；单个 DATA 帧的 payload 上限为 64KB，较大的 Write 会被
// 拆成多帧。
//
// 读方向只有一个后台读循环：它解析帧并按 stream ID 分发到每条流
// 的缓冲 channel。写方向由会话级 mutex 串行化，保证帧不会交错。
// 该层不做拥塞控制和重传：底层连接断开即整个会话终止。
package transport

import (
	"bufio"
	"context"
	"encoding/binary"
	"errors"
	"fmt"
	"io"
	"net"
	"sync"
	"time"
)

const (
	muxMagic      = "CNMUX1\n"
	muxHeaderLen  = 9
	muxMaxPayload = 64 * 1024
	muxReadBuf    = 16
)

// muxFrameType 是帧头里的 1 字节类型。
type muxFrameType byte

const (
	muxFrameSYN  muxFrameType = 1
	muxFrameDATA muxFrameType = 2
	muxFrameFIN  muxFrameType = 3
	muxFrameRST  muxFrameType = 4
)

var (
	// ErrMuxSessionClosed 表示会话已关闭，其上的流不再可用。
	ErrMuxSessionClosed = errors.New("transport: mux session closed")
	// ErrMuxStreamClosed 表示流已被本端关闭。
	ErrMuxStreamClosed = errors.New("transport: mux stream closed")
	// ErrMuxStreamReset 表示对端用 RST 重置了流。
	ErrMuxStreamReset = errors.New("transport: mux stream reset by peer")
)

// MuxSession 是一条物理连接上的多流会话。
//
// 它同时实现 Session 和 Linker：既可以 AcceptStream 接受对端
// 打开的流，也可以 Open 主动打开流。
type MuxSession struct {
	conn      io.ReadWriteCloser
	initiator bool

	// mu 保护 streams、nextID 和 closed。
	mu      sync.RWMutex
	streams map[uint32]*MuxStream
	nextID  uint32
	closed  bool

	// writeMu 串行化整帧写入，避免多流并发写导致帧交错。
	writeMu sync.Mutex

	// accept 队列用切片加通知 channel 实现，避免读循环因等待
	// AcceptStream 而阻塞。
	acceptMu     sync.Mutex
	acceptQ      []*MuxStream
	acceptNotify chan struct{}

	done      chan struct{}
	closeOnce sync.Once

	errMu sync.Mutex
	err   error
}

// NewMuxSession 在 conn 上建立一条 mux 会话并启动后台读循环。
//
// initiator 为 true 的一侧先写入魔数，另一侧读取并校验。魔数
// 握手是同步的，因此调用方通常让两端在各自 goroutine 中调用。
func NewMuxSession(conn net.Conn, initiator bool) (*MuxSession, error) {
	return NewMuxSessionStream(conn, initiator)
}

// NewMuxSessionStream 在任意双向字节流上建立 mux 会话。
// TCP/WebSocket 的底层流不一定是 net.Conn，因此统一用 Stream。
func NewMuxSessionStream(conn io.ReadWriteCloser, initiator bool) (*MuxSession, error) {
	if conn == nil {
		return nil, errors.New("transport: mux session requires a connection")
	}
	s := &MuxSession{
		conn:         conn,
		initiator:    initiator,
		streams:      make(map[uint32]*MuxStream),
		acceptNotify: make(chan struct{}, 1),
		done:         make(chan struct{}),
		nextID:       2,
	}
	if initiator {
		s.nextID = 1
		if err := writeAll(conn, []byte(muxMagic)); err != nil {
			return nil, fmt.Errorf("transport: mux write magic: %w", err)
		}
	} else {
		buf := make([]byte, len(muxMagic))
		if _, err := io.ReadFull(conn, buf); err != nil {
			return nil, fmt.Errorf("transport: mux read magic: %w", err)
		}
		if string(buf) != muxMagic {
			return nil, fmt.Errorf("transport: mux bad magic %q", buf)
		}
	}
	go s.readLoop()
	return s, nil
}

// Open 分配一个新的 stream ID，发送 SYN 帧并返回对应的流。
//
// ctx 只用于进入调用前的快速失败；底层 conn 的写没有 context
// 语义，写入阻塞时不会因 ctx 取消而中断。
func (s *MuxSession) Open(ctx context.Context) (Stream, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	st, err := s.openStream()
	if err != nil {
		return nil, err
	}
	if err := s.writeFrame(muxFrameSYN, st.id, nil); err != nil {
		s.removeStream(st.id)
		st.finish(err)
		return nil, err
	}
	return st, nil
}

// AcceptStream 阻塞等待对端发送 SYN，返回对应的流。
// ctx 取消或会话关闭时返回错误。
func (s *MuxSession) AcceptStream(ctx context.Context) (Stream, error) {
	for {
		if st := s.popAccept(); st != nil {
			if st.terminated() {
				if s.isClosed() {
					return nil, s.Err()
				}
				continue
			}
			return st, nil
		}
		select {
		case <-ctx.Done():
			return nil, ctx.Err()
		case <-s.done:
			return nil, s.Err()
		case <-s.acceptNotify:
		}
	}
}

// Close 关闭会话和底层连接，并唤醒所有等待中的流和 AcceptStream。
func (s *MuxSession) Close() error {
	return s.shutdown(ErrMuxSessionClosed)
}

// Err 返回会话的终止原因；会话尚未终止时返回 nil。
func (s *MuxSession) Err() error {
	s.errMu.Lock()
	defer s.errMu.Unlock()
	return s.err
}

// RemoteAddr 返回底层连接的对端地址。
func (s *MuxSession) RemoteAddr() net.Addr {
	if c, ok := s.conn.(net.Conn); ok {
		return c.RemoteAddr()
	}
	return nil
}

// openStream 在 mu 保护下分配 ID 并登记流。
func (s *MuxSession) openStream() (*MuxStream, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.closed {
		return nil, s.Err()
	}
	id := s.nextID
	s.nextID += 2
	if s.nextID == 0 { // uint32 回绕，保证 ID 不为 0 且奇偶性正确
		if s.initiator {
			s.nextID = 1
		} else {
			s.nextID = 2
		}
	}
	st := newMuxStream(s, id)
	s.streams[id] = st
	return st, nil
}

// handleSYN 校验对端 SYN 并把它放入 accept 队列。
func (s *MuxSession) handleSYN(id uint32) error {
	// initiator 自己分配奇数 ID，因此它只应收到对端的偶数 SYN；
	// acceptor 反之。
	if s.initiator == (id%2 == 1) {
		return fmt.Errorf("transport: mux SYN carries stream id %d from wrong side", id)
	}
	s.mu.Lock()
	if s.closed {
		s.mu.Unlock()
		return s.Err()
	}
	if _, exists := s.streams[id]; exists {
		s.mu.Unlock()
		return fmt.Errorf("transport: mux duplicate stream id %d", id)
	}
	st := newMuxStream(s, id)
	s.streams[id] = st
	s.mu.Unlock()

	s.acceptMu.Lock()
	s.acceptQ = append(s.acceptQ, st)
	s.acceptMu.Unlock()

	select {
	case s.acceptNotify <- struct{}{}:
	default: // 已有未消费的通知
	}
	return nil
}

// popAccept 从 accept 队列取出最早的一条流。
func (s *MuxSession) popAccept() *MuxStream {
	s.acceptMu.Lock()
	defer s.acceptMu.Unlock()
	if len(s.acceptQ) == 0 {
		return nil
	}
	st := s.acceptQ[0]
	s.acceptQ = s.acceptQ[1:]
	return st
}

// lookup 按 ID 查找流；不存在时返回 nil。
func (s *MuxSession) lookup(id uint32) *MuxStream {
	s.mu.RLock()
	defer s.mu.RUnlock()
	return s.streams[id]
}

// removeStream 从会话表中删除流。
func (s *MuxSession) removeStream(id uint32) {
	s.mu.Lock()
	delete(s.streams, id)
	s.mu.Unlock()
}

// closeStream 删除本地流登记并发送 FIN。
func (s *MuxSession) closeStream(id uint32) error {
	s.removeStream(id)
	if s.isClosed() {
		return nil
	}
	err := s.writeFrame(muxFrameFIN, id, nil)
	if err != nil && s.isClosed() {
		return nil
	}
	return err
}

// writeFrame 写入一整帧。调用方负责把 payload 控制在 64KB 以内。
func (s *MuxSession) writeFrame(typ muxFrameType, id uint32, payload []byte) error {
	if len(payload) > muxMaxPayload {
		return fmt.Errorf("transport: mux payload %d exceeds limit %d", len(payload), muxMaxPayload)
	}
	s.writeMu.Lock()
	defer s.writeMu.Unlock()

	if s.isClosed() {
		return s.Err()
	}
	var hdr [muxHeaderLen]byte
	hdr[0] = byte(typ)
	binary.BigEndian.PutUint32(hdr[1:5], id)
	binary.BigEndian.PutUint32(hdr[5:9], uint32(len(payload)))
	if err := writeAll(s.conn, hdr[:]); err != nil {
		return err
	}
	if len(payload) > 0 {
		if err := writeAll(s.conn, payload); err != nil {
			return err
		}
	}
	return nil
}

// isClosed 报告会话是否已关闭。
func (s *MuxSession) isClosed() bool {
	select {
	case <-s.done:
		return true
	default:
		return false
	}
}

// shutdown 只执行一次：记录原因、关闭 done、失败所有流并关闭连接。
func (s *MuxSession) shutdown(cause error) error {
	var cerr error
	s.closeOnce.Do(func() {
		if cause == nil {
			cause = ErrMuxSessionClosed
		}
		s.errMu.Lock()
		s.err = cause
		s.errMu.Unlock()

		s.mu.Lock()
		s.closed = true
		streams := make([]*MuxStream, 0, len(s.streams))
		for _, st := range s.streams {
			streams = append(streams, st)
		}
		s.streams = nil
		s.mu.Unlock()

		s.acceptMu.Lock()
		s.acceptQ = nil
		s.acceptMu.Unlock()

		close(s.done)
		for _, st := range streams {
			st.finish(cause)
		}
		cerr = s.conn.Close()
	})
	return cerr
}

// readLoop 是唯一的读端：解析帧并按 stream ID 分发。
func (s *MuxSession) readLoop() {
	var err error
	defer func() {
		// 对端正常关闭连接时统一报告会话关闭；半帧截断保留原始错误。
		if err == nil || errors.Is(err, io.EOF) || errors.Is(err, net.ErrClosed) ||
			errors.Is(err, io.ErrClosedPipe) {
			err = ErrMuxSessionClosed
		}
		_ = s.shutdown(err)
	}()

	hdr := make([]byte, muxHeaderLen)
	for {
		if _, err = io.ReadFull(s.conn, hdr); err != nil {
			return
		}
		typ := muxFrameType(hdr[0])
		id := binary.BigEndian.Uint32(hdr[1:5])
		n := binary.BigEndian.Uint32(hdr[5:9])
		if n > muxMaxPayload {
			err = fmt.Errorf("transport: mux frame payload %d exceeds limit %d", n, muxMaxPayload)
			return
		}
		var payload []byte
		if n > 0 {
			payload = make([]byte, n)
			if _, err = io.ReadFull(s.conn, payload); err != nil {
				return
			}
		}
		if id == 0 {
			err = errors.New("transport: mux frame carries zero stream id")
			return
		}

		switch typ {
		case muxFrameSYN:
			if len(payload) != 0 {
				err = errors.New("transport: mux SYN frame carries payload")
				return
			}
			if err = s.handleSYN(id); err != nil {
				return
			}
		case muxFrameDATA:
			// 流已被本端关闭或重置时，迟到的 DATA 直接丢弃。
			if st := s.lookup(id); st != nil {
				st.deliver(muxReadEvent{data: payload})
			}
		case muxFrameFIN:
			if len(payload) != 0 {
				err = errors.New("transport: mux FIN frame carries payload")
				return
			}
			if st := s.lookup(id); st != nil {
				st.deliver(muxReadEvent{fin: true})
			}
		case muxFrameRST:
			if st := s.lookup(id); st != nil {
				s.removeStream(id)
				st.finish(ErrMuxStreamReset)
			}
		default:
			err = fmt.Errorf("transport: mux unknown frame type %d", typ)
			return
		}
	}
}

// DetectMux 判断一条新连接上是否承载 CNMUX1 会话。
//
// 代理同时接受旧客户端（直接写 tunnel.Frame）和 embed 的 mux
// 客户端，因此不能仅凭监听协议决定。Peek 只读取 6 字节，非 mux
// 连接会把这些字节原样交给返回的单流会话。
func DetectMux(stream Stream) (Session, error) {
	var deadline time.Time
	if c, ok := stream.(net.Conn); ok {
		deadline = time.Now().Add(5 * time.Second)
		_ = c.SetReadDeadline(deadline)
	}
	br := bufio.NewReader(stream)
	hdr, err := br.Peek(len(muxMagic))
	if c, ok := stream.(net.Conn); ok {
		_ = c.SetReadDeadline(time.Time{})
	}
	if err != nil {
		_ = stream.Close()
		return nil, err
	}
	rs := &bufferedStream{r: br, stream: stream}
	if string(hdr) != muxMagic {
		return NewSingleSession(rs), nil
	}
	mux, err := NewMuxSessionStream(rs, false)
	if err != nil {
		_ = stream.Close()
		return nil, err
	}
	return mux, nil
}

// bufferedStream 把 bufio.Reader 的预读字节和底层流重新拼成一个流。
type bufferedStream struct {
	r      *bufio.Reader
	stream Stream
}

func (s *bufferedStream) Read(p []byte) (int, error)  { return s.r.Read(p) }
func (s *bufferedStream) Write(p []byte) (int, error) { return s.stream.Write(p) }
func (s *bufferedStream) Close() error                { return s.stream.Close() }

// muxReadEvent 是读循环交给单条流的一个有序事件。
type muxReadEvent struct {
	data []byte
	fin  bool
}

// MuxStream 是 MuxSession 上的一条双向流。
//
// Read 读取对端 DATA；对端发 FIN 后返回 io.EOF。Write 在数据超过
// 64KB 时自动拆帧。Close 发送 FIN 并让本端后续 Read 返回 io.EOF、
// Write 返回 ErrMuxStreamClosed。
type MuxStream struct {
	sess *MuxSession
	id   uint32

	readCh chan muxReadEvent

	readMu    sync.Mutex
	pending   []byte
	remoteFin bool

	writeMu sync.Mutex

	closeOnce sync.Once
	done      chan struct{}

	termOnce sync.Once
	term     chan struct{}
	termErr  error
}

func newMuxStream(sess *MuxSession, id uint32) *MuxStream {
	return &MuxStream{
		sess:   sess,
		id:     id,
		readCh: make(chan muxReadEvent, muxReadBuf),
		done:   make(chan struct{}),
		term:   make(chan struct{}),
	}
}

// ID 返回流的标识。initiator 打开的流为奇数，acceptor 打开的为偶数。
func (s *MuxStream) ID() uint32 { return s.id }

// Read 从流的接收缓冲读取数据。
func (s *MuxStream) Read(p []byte) (int, error) {
	if len(p) == 0 {
		return 0, nil
	}
	s.readMu.Lock()
	defer s.readMu.Unlock()
	for {
		if len(s.pending) > 0 {
			n := copy(p, s.pending)
			s.pending = s.pending[n:]
			if len(s.pending) == 0 {
				s.pending = nil
			}
			return n, nil
		}
		if s.remoteFin {
			return 0, io.EOF
		}
		select {
		case ev := <-s.readCh:
			if len(ev.data) > 0 {
				s.pending = ev.data
				continue
			}
			if ev.fin {
				s.remoteFin = true
			}
		case <-s.term:
			return 0, s.termErr
		case <-s.done:
			return 0, io.EOF
		}
	}
}

// Write 把 p 拆成不超过 64KB 的 DATA 帧写入会话。
func (s *MuxStream) Write(p []byte) (int, error) {
	if len(p) == 0 {
		return 0, nil
	}
	if err := s.writeErr(); err != nil {
		return 0, err
	}
	s.writeMu.Lock()
	defer s.writeMu.Unlock()

	written := 0
	for len(p) > 0 {
		if err := s.writeErr(); err != nil {
			return written, err
		}
		n := min(len(p), muxMaxPayload)
		if err := s.sess.writeFrame(muxFrameDATA, s.id, p[:n]); err != nil {
			return written, err
		}
		written += n
		p = p[n:]
	}
	return written, nil
}

// Close 发送 FIN 并关闭本端的流。若此时仍有 Write 在进行，Close 会
// 等已入队的 DATA 帧写完后再发 FIN，避免 FIN 之后还出现 DATA。
func (s *MuxStream) Close() error {
	var err error
	s.closeOnce.Do(func() {
		close(s.done)
		s.writeMu.Lock()
		defer s.writeMu.Unlock()
		err = s.sess.closeStream(s.id)
	})
	return err
}

// writeErr 返回流当前不可写的错误，可写时返回 nil。
func (s *MuxStream) writeErr() error {
	select {
	case <-s.term:
		return s.termErr
	case <-s.done:
		return ErrMuxStreamClosed
	default:
		return nil
	}
}

// finish 记录终止原因并唤醒所有等待中的 Read/Write。
func (s *MuxStream) finish(err error) {
	s.termOnce.Do(func() {
		s.termErr = err
		close(s.term)
	})
}

// terminated 报告流是否已被终止。
func (s *MuxStream) terminated() bool {
	select {
	case <-s.term:
		return true
	default:
		return false
	}
}

// deliver 把一个读事件交给流；流已关闭时丢弃。
func (s *MuxStream) deliver(ev muxReadEvent) {
	select {
	case s.readCh <- ev:
	case <-s.done:
	case <-s.term:
	case <-s.sess.done:
	}
}

// writeAll 把整个 p 写到 w，兼容不保证一次写完的 Writer。
func writeAll(w io.Writer, p []byte) error {
	for len(p) > 0 {
		n, err := w.Write(p)
		if err != nil {
			return err
		}
		if n <= 0 {
			return io.ErrShortWrite
		}
		p = p[n:]
	}
	return nil
}

// 编译期确认实现满足服务层接口。
var (
	_ Session     = (*MuxSession)(nil)
	_ Linker      = (*MuxSession)(nil)
	_ Multiplexed = (*MuxSession)(nil)
	_ Stream      = (*MuxStream)(nil)
)
