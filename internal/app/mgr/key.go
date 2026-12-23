package appmgr

import (
	"crypto/ecdsa"
	"crypto/x509"
	"encoding/pem"
)

// marshalKey 把 ECDSA 私钥编码为 SEC1 PEM，供节点私钥文件使用。
func marshalKey(key *ecdsa.PrivateKey) ([]byte, error) {
	der, err := x509.MarshalECPrivateKey(key)
	if err != nil {
		return nil, err
	}
	return pem.EncodeToMemory(&pem.Block{
		Type:  "EC PRIVATE KEY",
		Bytes: der,
	}), nil
}
