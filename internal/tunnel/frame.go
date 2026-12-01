package tunnel

import (
	"encoding/binary"
	"errors"
	"fmt"
)

const (
	Version    = 1
	HeaderSize = 40

	TypeOpen           uint8 = 1
	TypeData           uint8 = 2
	TypeFin            uint8 = 3
	TypeRst            uint8 = 4
	TypeDatagram       uint8 = 5
	TypePing           uint8 = 6
	TypePong           uint8 = 7
	TypeUnreach        uint8 = 8
	TypeHello          uint8 = 9
	TypeHelloAck       uint8 = 10
	TypeDatagramStats  uint8 = 11
	TypeAck            uint8 = 12
	TypeSelect         uint8 = 13
	TypeFinAck         uint8 = 14
	TypeSack           uint8 = 15
	TypeHalfFin        uint8 = 16
	TypeKeyExchange    uint8 = 17
	TypeKeyExchangeAck uint8 = 18
)

const (
	tlvHopList uint8 = 1
	// FlagUDP 标记载荷为成帧数据报的 OPEN 帧。
	FlagUDP uint16 = 1
	// FlagSession 标记可靠有序会话。
	FlagSession uint16 = 4
	// FlagEncrypted 标记其 DATA 载荷使用端到端 AEAD 的 OPEN 帧。
	FlagEncrypted uint16 = 8
	// FlagECDH 标记协商每会话 X25519 密钥的 OPEN 帧。
	FlagECDH uint16 = 16
	// FlagAuth 要求端点对密钥交换签名。
	FlagAuth uint16 = 32
	// FlagClientAuth 要求 embed 对密钥交换签名。
	FlagClientAuth uint16 = 64
	// FlagHopByHop 允许每个代理根据自己的视图重新计算下一跳。
	FlagHopByHop uint16 = 128
)

var (
	ErrShortFrame    = errors.New("short frame")
	ErrBadVersion    = errors.New("bad frame version")
	ErrBadHeaderLen  = errors.New("bad header length")
	ErrBadPayloadLen = errors.New("bad payload length")
	ErrBadTLV        = errors.New("bad tlv")
)

// Frame 是 overlay 线路格式。固定头部为 40 字节；TLV
// 块承载源路由（跳列表）。
type Frame struct {
	// Version 是线路版本。
	Version uint8
	// Type 为 Open、Data、Fin、Ping、Pong、Rst、Datagram 或 DatagramStats。
	Type uint8
	// Flags 携带逐跳、UDP、加密和认证标志位。
	Flags uint16
	// Session 是 overlay 会话 ID。
	Session uint64
	// Stream 是 UDP 报文时间戳或流 ID。
	Stream uint32
	// Seq 是数据报/可靠序列号。
	Seq uint32
	// DstNode 和 SrcNode 标识目的节点和源节点。
	DstNode uint32
	SrcNode uint32
	// TTL 和 Hops 限定并统计源路由跳数。
	TTL  uint8
	Hops uint8
	// HopList 是剩余的源路由。
	HopList []uint32
	// Payload 是帧体。
	Payload []byte
}

// Encode 将帧序列化为固定头部加 TLV 块。
func Encode(f Frame) ([]byte, error) {
	if f.Version == 0 {
		f.Version = Version
	}
	tlv, err := encodeTLV(f.HopList)
	if err != nil {
		return nil, err
	}
	hdrLen := HeaderSize + len(tlv)
	buf := make([]byte, hdrLen+len(f.Payload))

	buf[0] = f.Version
	buf[1] = f.Type
	binary.BigEndian.PutUint16(buf[2:4], f.Flags)
	binary.BigEndian.PutUint16(buf[4:6], uint16(hdrLen))
	binary.BigEndian.PutUint16(buf[6:8], 0)
	binary.BigEndian.PutUint64(buf[8:16], f.Session)
	binary.BigEndian.PutUint32(buf[16:20], f.Stream)
	binary.BigEndian.PutUint32(buf[20:24], f.Seq)
	binary.BigEndian.PutUint32(buf[24:28], f.DstNode)
	binary.BigEndian.PutUint32(buf[28:32], f.SrcNode)
	buf[32] = f.TTL
	buf[33] = f.Hops
	binary.BigEndian.PutUint16(buf[34:36], 0)
	binary.BigEndian.PutUint32(buf[36:40], uint32(len(f.Payload)))
	copy(buf[HeaderSize:], tlv)
	copy(buf[hdrLen:], f.Payload)
	return buf, nil
}

// Decode 解析并校验线上帧。
func Decode(b []byte) (Frame, error) {
	if len(b) < HeaderSize {
		return Frame{}, ErrShortFrame
	}
	f := Frame{
		Version: b[0],
		Type:    b[1],
		Flags:   binary.BigEndian.Uint16(b[2:4]),
		Session: binary.BigEndian.Uint64(b[8:16]),
		Stream:  binary.BigEndian.Uint32(b[16:20]),
		Seq:     binary.BigEndian.Uint32(b[20:24]),
		DstNode: binary.BigEndian.Uint32(b[24:28]),
		SrcNode: binary.BigEndian.Uint32(b[28:32]),
		TTL:     b[32],
		Hops:    b[33],
	}
	if f.Version != Version {
		return Frame{}, ErrBadVersion
	}
	hdrLen := int(binary.BigEndian.Uint16(b[4:6]))
	payloadLen := int(binary.BigEndian.Uint32(b[36:40]))
	if hdrLen < HeaderSize || hdrLen > len(b) {
		return Frame{}, ErrBadHeaderLen
	}
	if payloadLen != len(b)-hdrLen {
		return Frame{}, ErrBadPayloadLen
	}
	hops, err := decodeTLV(b[HeaderSize:hdrLen])
	if err != nil {
		return Frame{}, err
	}
	f.HopList = hops
	f.Payload = b[hdrLen:]
	return f, nil
}

func encodeTLV(hops []uint32) ([]byte, error) {
	if len(hops) == 0 {
		return nil, nil
	}
	if len(hops) > 255 {
		return nil, fmt.Errorf("too many hops: %d", len(hops))
	}
	buf := make([]byte, 3+4*len(hops))
	buf[0] = tlvHopList
	binary.BigEndian.PutUint16(buf[1:3], uint16(4*len(hops)))
	for i, h := range hops {
		binary.BigEndian.PutUint32(buf[3+4*i:], h)
	}
	return buf, nil
}

func decodeTLV(b []byte) ([]uint32, error) {
	var hops []uint32
	for len(b) > 0 {
		if len(b) < 3 {
			return nil, ErrBadTLV
		}
		typ := b[0]
		n := int(binary.BigEndian.Uint16(b[1:3]))
		if len(b) < 3+n {
			return nil, ErrBadTLV
		}
		val := b[3 : 3+n]
		if typ == tlvHopList {
			if n%4 != 0 {
				return nil, ErrBadTLV
			}
			for i := 0; i < n; i += 4 {
				hops = append(hops, binary.BigEndian.Uint32(val[i:i+4]))
			}
		}
		b = b[3+n:]
	}
	return hops, nil
}

// PortPayload 在 OPEN 帧载荷中编码目标服务端口。
func PortPayload(port uint16) []byte {
	b := make([]byte, 2)
	binary.BigEndian.PutUint16(b, port)
	return b
}

// ParsePort 从 OPEN 帧载荷中解码目标服务端口。
func ParsePort(b []byte) (uint16, error) {
	if len(b) < 2 {
		return 0, ErrShortFrame
	}
	return binary.BigEndian.Uint16(b[:2]), nil
}
