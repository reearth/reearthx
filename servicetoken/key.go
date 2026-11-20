package servicetoken

import (
	"crypto"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rsa"
	"crypto/x509"
	"encoding/pem"
	"errors"
	"fmt"
	"strings"
)

const minRSABits = 2048

var keyParsers = map[string]func([]byte) (any, error){
	"PRIVATE KEY":     x509.ParsePKCS8PrivateKey,
	"RSA PRIVATE KEY": func(b []byte) (any, error) { return x509.ParsePKCS1PrivateKey(b) },
	"EC PRIVATE KEY":  func(b []byte) (any, error) { return x509.ParseECPrivateKey(b) },
}

// ParsePrivateKeyPEM parses the client's signing key from PEM: PKCS#8, PKCS#1
// RSA, or SEC1 EC. It accepts only RSA keys of at least 2048 bits and ECDSA
// P-256 keys, and the input must hold exactly one unencrypted private key.
// Errors never include key material.
func ParsePrivateKeyPEM(data []byte) (crypto.Signer, error) {
	block, err := singleKeyBlock(data)
	if err != nil {
		return nil, err
	}
	parse, ok := keyParsers[block.Type]
	if !ok {
		return nil, fmt.Errorf("servicetoken: unsupported PEM block type %q", block.Type)
	}
	// The parser's error is dropped because its wording is not guaranteed to
	// leave out the bytes it failed on.
	key, err := parse(block.Bytes)
	if err != nil {
		return nil, fmt.Errorf("servicetoken: cannot parse %s block", block.Type)
	}
	return checkKeyPolicy(key)
}

// checkKeyPolicy accepts only RSA keys of at least minRSABits and ECDSA P-256
// keys, as concrete types, because jwt signs only with those.
func checkKeyPolicy(key any) (crypto.Signer, error) {
	switch k := key.(type) {
	case *rsa.PrivateKey:
		if bits := k.N.BitLen(); bits < minRSABits {
			return nil, fmt.Errorf("servicetoken: RSA key has %d bits, want at least %d", bits, minRSABits)
		}
		return k, nil
	case *ecdsa.PrivateKey:
		if k.Curve != elliptic.P256() {
			return nil, errors.New("servicetoken: ECDSA key must use P-256")
		}
		return k, nil
	}
	return nil, fmt.Errorf("servicetoken: unsupported key type %T", key)
}

func singleKeyBlock(data []byte) (*pem.Block, error) {
	var found *pem.Block
	for {
		var block *pem.Block
		block, data = pem.Decode(data)
		if block == nil {
			break
		}
		if !strings.HasSuffix(block.Type, "PRIVATE KEY") {
			continue
		}
		if found != nil {
			return nil, errors.New("servicetoken: PEM holds more than one private key")
		}
		if block.Type == "ENCRYPTED PRIVATE KEY" || strings.Contains(block.Headers["Proc-Type"], "ENCRYPTED") {
			return nil, errors.New("servicetoken: encrypted private keys are not supported")
		}
		found = block
	}
	if found == nil {
		return nil, errors.New("servicetoken: no private key PEM block found")
	}
	return found, nil
}
