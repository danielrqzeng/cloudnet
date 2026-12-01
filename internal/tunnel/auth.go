package tunnel

import (
	"crypto/ed25519"
	"crypto/sha256"
	"encoding/binary"
)

const authPrefix = "cloudnet-session-auth-v1"
const clientAuthPrefix = "cloudnet-session-client-v1"

// SessionAuthTranscript 构建由端点签名的字节。
func SessionAuthTranscript(session uint64, embedPub, endpointPub []byte) []byte {
	out := make([]byte, 0, len(authPrefix)+8+32+32)
	out = append(out, authPrefix...)
	var s [8]byte
	binary.BigEndian.PutUint64(s[:], session)
	out = append(out, s[:]...)
	out = append(out, embedPub...)
	out = append(out, endpointPub...)
	return out
}

// SignSessionAuth 对端点会话认证原文签名。
func SignSessionAuth(priv ed25519.PrivateKey, session uint64, embedPub, endpointPub []byte) []byte {
	return ed25519.Sign(priv, SessionAuthTranscript(session, embedPub, endpointPub))
}

// SessionClientAuthTranscript 构建由 embed 客户端签名的字节。
func SessionClientAuthTranscript(session uint64, embedPub, endpointPub []byte) []byte {
	out := make([]byte, 0, len(clientAuthPrefix)+8+32+32)
	out = append(out, clientAuthPrefix...)
	var s [8]byte
	binary.BigEndian.PutUint64(s[:], session)
	out = append(out, s[:]...)
	out = append(out, embedPub...)
	out = append(out, endpointPub...)
	return out
}

// SignSessionClientAuth 对客户端会话认证原文签名。
func SignSessionClientAuth(priv ed25519.PrivateKey, session uint64, embedPub, endpointPub []byte) []byte {
	return ed25519.Sign(priv, SessionClientAuthTranscript(session, embedPub, endpointPub))
}

// VerifySessionClientAuth 校验一个客户端签名。
func VerifySessionClientAuth(pub ed25519.PublicKey, session uint64, embedPub, endpointPub, sig []byte) bool {
	if len(pub) != ed25519.PublicKeySize || len(sig) != ed25519.SignatureSize {
		return false
	}
	return ed25519.Verify(pub, SessionClientAuthTranscript(session, embedPub, endpointPub), sig)
}

// VerifySessionAuth 校验一个端点签名。
func VerifySessionAuth(pub ed25519.PublicKey, session uint64, embedPub, endpointPub, sig []byte) bool {
	if len(pub) != ed25519.PublicKeySize || len(sig) != ed25519.SignatureSize {
		return false
	}
	return ed25519.Verify(pub, SessionAuthTranscript(session, embedPub, endpointPub), sig)
}

// VerifySessionAuthAny 接受任一受信任的端点密钥。
func VerifySessionAuthAny(pubs []ed25519.PublicKey, session uint64, embedPub, endpointPub, sig []byte) bool {
	for _, pub := range pubs {
		if VerifySessionAuth(pub, session, embedPub, endpointPub, sig) {
			return true
		}
	}
	return false
}

// VerifySessionClientAuthAny 接受任一受信任的客户端密钥。
func VerifySessionClientAuthAny(pubs []ed25519.PublicKey, session uint64, embedPub, endpointPub, sig []byte) bool {
	for _, pub := range pubs {
		if VerifySessionClientAuth(pub, session, embedPub, endpointPub, sig) {
			return true
		}
	}
	return false
}

// KeyID 返回 SHA-256 公钥哈希的前 8 个字节。
func KeyID(pub []byte) [8]byte {
	sum := sha256.Sum256(pub)
	var id [8]byte
	copy(id[:], sum[:8])
	return id
}

// SignSessionAuthAck 对端点认证确认签名。
func SignSessionAuthAck(priv ed25519.PrivateKey, session uint64, embedPub, endpointPub []byte) []byte {
	id := KeyID(priv.Public().(ed25519.PublicKey))
	sig := SignSessionAuth(priv, session, embedPub, endpointPub)
	return append(id[:], sig...)
}

// VerifySessionAuthAck 校验端点认证确认。
func VerifySessionAuthAck(pubs []ed25519.PublicKey, session uint64, embedPub, endpointPub, payload []byte) bool {
	if len(payload) != 8+ed25519.SignatureSize {
		return false
	}
	var id [8]byte
	copy(id[:], payload[:8])
	sig := payload[8:]
	for _, pub := range pubs {
		if KeyID(pub) == id && VerifySessionAuth(pub, session, embedPub, endpointPub, sig) {
			return true
		}
	}
	for _, pub := range pubs {
		if VerifySessionAuth(pub, session, embedPub, endpointPub, sig) {
			return true
		}
	}
	return false
}

// SignSessionClientAuthPayload 对完整客户端认证载荷签名。
func SignSessionClientAuthPayload(priv ed25519.PrivateKey, session uint64, embedPub, endpointPub []byte) []byte {
	id := KeyID(priv.Public().(ed25519.PublicKey))
	sig := SignSessionClientAuth(priv, session, embedPub, endpointPub)
	out := make([]byte, 0, 8+ed25519.SignatureSize)
	out = append(out, id[:]...)
	out = append(out, sig...)
	return out
}

// VerifySessionClientAuthPayload 校验完整客户端认证载荷。
func VerifySessionClientAuthPayload(pubs []ed25519.PublicKey, session uint64, embedPub, endpointPub, payload []byte) bool {
	if len(payload) != 8+ed25519.SignatureSize {
		return false
	}
	var id [8]byte
	copy(id[:], payload[:8])
	sig := payload[8:]
	for _, pub := range pubs {
		if KeyID(pub) == id && VerifySessionClientAuth(pub, session, embedPub, endpointPub, sig) {
			return true
		}
	}
	for _, pub := range pubs {
		if VerifySessionClientAuth(pub, session, embedPub, endpointPub, sig) {
			return true
		}
	}
	return false
}
