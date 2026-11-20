package servicetoken

import (
	"bytes"
	"crypto"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rsa"
	"crypto/x509"
	"encoding/asn1"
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
// P-256 keys. The input must hold exactly one unencrypted private key block,
// optionally after an EC PARAMETERS block, and nothing else but whitespace.
// Errors never include key material.
func ParsePrivateKeyPEM(data []byte) (crypto.Signer, error) {
	block, err := singleKeyBlock(data)
	if err != nil {
		return nil, err
	}
	// The parser's error is dropped because its wording is not guaranteed to
	// leave out the bytes it failed on.
	key, err := keyParsers[block.Type](block.Bytes)
	if err != nil || !singleDERValue(block.Bytes) {
		return nil, fmt.Errorf("servicetoken: cannot parse %s block", block.Type)
	}
	return checkKeyPolicy(key)
}

func singleDERValue(b []byte) bool {
	rest, err := asn1.Unmarshal(b, &asn1.RawValue{})
	return err == nil && len(rest) == 0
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
	blocks, err := strictPEMBlocks(data)
	if err != nil {
		return nil, err
	}
	var found *pem.Block
	for _, b := range blocks {
		switch {
		case b.Type == "EC PARAMETERS":
			continue
		case b.Type == "ENCRYPTED PRIVATE KEY" || strings.Contains(b.Headers["Proc-Type"], "ENCRYPTED"):
			return nil, errors.New("servicetoken: encrypted private keys are not supported")
		case keyParsers[b.Type] == nil:
			return nil, errors.New("servicetoken: unsupported PEM block type")
		case found != nil:
			return nil, errors.New("servicetoken: PEM holds more than one private key")
		}
		found = b
	}
	if found == nil {
		return nil, errors.New("servicetoken: no private key PEM block found")
	}
	return found, nil
}

var (
	pemBegin = []byte("-----BEGIN")
	pemEnd   = []byte("-----END ")
)

// strictPEMBlocks decodes data as PEM blocks separated only by whitespace.
// pem.Decode alone skips any text it cannot decode, so a block with a broken
// END line, or a block nested inside another, would pass unnoticed. Each
// block is therefore cut at the first END line and must hold exactly one
// BEGIN line.
func strictPEMBlocks(data []byte) ([]*pem.Block, error) {
	malformed := errors.New("servicetoken: malformed PEM")
	var blocks []*pem.Block
	for {
		data = bytes.TrimLeft(data, " \t\r\n")
		if len(data) == 0 {
			return blocks, nil
		}
		end := bytes.Index(data, pemEnd)
		if !bytes.HasPrefix(data, pemBegin) || end < 0 {
			return nil, malformed
		}
		segment := data
		if nl := bytes.IndexByte(data[end:], '\n'); nl >= 0 {
			segment = data[:end+nl+1]
		}
		if bytes.Count(segment, pemBegin) != 1 {
			return nil, malformed
		}
		block, rest := pem.Decode(segment)
		if block == nil || len(bytes.TrimSpace(rest)) != 0 {
			return nil, malformed
		}
		blocks = append(blocks, block)
		data = data[len(segment):]
	}
}
