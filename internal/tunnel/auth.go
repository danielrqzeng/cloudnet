package tunnel

import (
	"crypto/ed25519"
	"encoding/binary"
)

const authPrefix = "cloudnet-session-auth-v1"
const clientAuthPrefix = "cloudnet-session-client-v1"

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

func SignSessionAuth(priv ed25519.PrivateKey, session uint64, embedPub, endpointPub []byte) []byte {
	return ed25519.Sign(priv, SessionAuthTranscript(session, embedPub, endpointPub))
}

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

func SignSessionClientAuth(priv ed25519.PrivateKey, session uint64, embedPub, endpointPub []byte) []byte {
	return ed25519.Sign(priv, SessionClientAuthTranscript(session, embedPub, endpointPub))
}

func VerifySessionClientAuth(pub ed25519.PublicKey, session uint64, embedPub, endpointPub, sig []byte) bool {
	if len(pub) != ed25519.PublicKeySize || len(sig) != ed25519.SignatureSize {
		return false
	}
	return ed25519.Verify(pub, SessionClientAuthTranscript(session, embedPub, endpointPub), sig)
}

func VerifySessionAuth(pub ed25519.PublicKey, session uint64, embedPub, endpointPub, sig []byte) bool {
	if len(pub) != ed25519.PublicKeySize || len(sig) != ed25519.SignatureSize {
		return false
	}
	return ed25519.Verify(pub, SessionAuthTranscript(session, embedPub, endpointPub), sig)
}

func VerifySessionAuthAny(pubs []ed25519.PublicKey, session uint64, embedPub, endpointPub, sig []byte) bool {
	for _, pub := range pubs {
		if VerifySessionAuth(pub, session, embedPub, endpointPub, sig) {
			return true
		}
	}
	return false
}

func VerifySessionClientAuthAny(pubs []ed25519.PublicKey, session uint64, embedPub, endpointPub, sig []byte) bool {
	for _, pub := range pubs {
		if VerifySessionClientAuth(pub, session, embedPub, endpointPub, sig) {
			return true
		}
	}
	return false
}
