package tunnel

import (
	"crypto/ed25519"
	"crypto/sha256"
	"encoding/binary"
)

const authPrefix = "cloudnet-session-auth-v1"
const clientAuthPrefix = "cloudnet-session-client-v1"

// SessionAuthTranscript builds the bytes signed by the endpoint.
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

// SignSessionAuth signs the endpoint session-auth transcript.
func SignSessionAuth(priv ed25519.PrivateKey, session uint64, embedPub, endpointPub []byte) []byte {
	return ed25519.Sign(priv, SessionAuthTranscript(session, embedPub, endpointPub))
}

// SessionClientAuthTranscript builds the bytes signed by the embed client.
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

// SignSessionClientAuth signs the client session-auth transcript.
func SignSessionClientAuth(priv ed25519.PrivateKey, session uint64, embedPub, endpointPub []byte) []byte {
	return ed25519.Sign(priv, SessionClientAuthTranscript(session, embedPub, endpointPub))
}

// VerifySessionClientAuth verifies one client signature.
func VerifySessionClientAuth(pub ed25519.PublicKey, session uint64, embedPub, endpointPub, sig []byte) bool {
	if len(pub) != ed25519.PublicKeySize || len(sig) != ed25519.SignatureSize {
		return false
	}
	return ed25519.Verify(pub, SessionClientAuthTranscript(session, embedPub, endpointPub), sig)
}

// VerifySessionAuth verifies one endpoint signature.
func VerifySessionAuth(pub ed25519.PublicKey, session uint64, embedPub, endpointPub, sig []byte) bool {
	if len(pub) != ed25519.PublicKeySize || len(sig) != ed25519.SignatureSize {
		return false
	}
	return ed25519.Verify(pub, SessionAuthTranscript(session, embedPub, endpointPub), sig)
}

// VerifySessionAuthAny accepts any trusted endpoint key.
func VerifySessionAuthAny(pubs []ed25519.PublicKey, session uint64, embedPub, endpointPub, sig []byte) bool {
	for _, pub := range pubs {
		if VerifySessionAuth(pub, session, embedPub, endpointPub, sig) {
			return true
		}
	}
	return false
}

// VerifySessionClientAuthAny accepts any trusted client key.
func VerifySessionClientAuthAny(pubs []ed25519.PublicKey, session uint64, embedPub, endpointPub, sig []byte) bool {
	for _, pub := range pubs {
		if VerifySessionClientAuth(pub, session, embedPub, endpointPub, sig) {
			return true
		}
	}
	return false
}

// KeyID returns the first 8 bytes of the SHA-256 public-key hash.
func KeyID(pub []byte) [8]byte {
	sum := sha256.Sum256(pub)
	var id [8]byte
	copy(id[:], sum[:8])
	return id
}

// SignSessionAuthAck signs the endpoint auth acknowledgement.
func SignSessionAuthAck(priv ed25519.PrivateKey, session uint64, embedPub, endpointPub []byte) []byte {
	id := KeyID(priv.Public().(ed25519.PublicKey))
	sig := SignSessionAuth(priv, session, embedPub, endpointPub)
	return append(id[:], sig...)
}

// VerifySessionAuthAck verifies an endpoint auth acknowledgement.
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

// SignSessionClientAuthPayload signs a full client auth payload.
func SignSessionClientAuthPayload(priv ed25519.PrivateKey, session uint64, embedPub, endpointPub []byte) []byte {
	id := KeyID(priv.Public().(ed25519.PublicKey))
	sig := SignSessionClientAuth(priv, session, embedPub, endpointPub)
	out := make([]byte, 0, 8+ed25519.SignatureSize)
	out = append(out, id[:]...)
	out = append(out, sig...)
	return out
}

// VerifySessionClientAuthPayload verifies a full client auth payload.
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
