package servicetoken

import (
	"context"
	"crypto/ecdsa"
	"crypto/ed25519"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/rsa"
	"crypto/x509"
	"encoding/pem"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func pemBlock(typ string, b []byte) []byte {
	return pem.EncodeToMemory(&pem.Block{Type: typ, Bytes: b})
}

func pkcs8(t *testing.T, key any) []byte {
	t.Helper()
	b, err := x509.MarshalPKCS8PrivateKey(key)
	require.NoError(t, err)
	return pemBlock("PRIVATE KEY", b)
}

func TestParsePrivateKeyPEM_RSA(t *testing.T) {
	key, err := rsa.GenerateKey(rand.Reader, 2048)
	require.NoError(t, err)

	for name, data := range map[string][]byte{
		"PKCS#8": pkcs8(t, key),
		"PKCS#1": pemBlock("RSA PRIVATE KEY", x509.MarshalPKCS1PrivateKey(key)),
	} {
		t.Run(name, func(t *testing.T) {
			signer, err := ParsePrivateKeyPEM(data)
			require.NoError(t, err)
			assert.True(t, key.PublicKey.Equal(signer.Public()))

			idp := newFakeIdP(t, &key.PublicKey)
			s, err := New(Config{TokenURL: idp.tokenURL(), ClientID: "c", Audience: "a", Key: signer})
			require.NoError(t, err)
			_, err = s.Token(context.Background())
			assert.NoError(t, err, "the identity provider accepts an assertion signed with the parsed key")
		})
	}
}

func TestParsePrivateKeyPEM_EC(t *testing.T) {
	key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	require.NoError(t, err)
	sec1, err := x509.MarshalECPrivateKey(key)
	require.NoError(t, err)

	for name, data := range map[string][]byte{
		"PKCS#8":                pkcs8(t, key),
		"SEC1":                  pemBlock("EC PRIVATE KEY", sec1),
		"SEC1 after parameters": append(pemBlock("EC PARAMETERS", []byte{0x06, 0x08, 0x2a, 0x86, 0x48, 0xce, 0x3d, 0x03, 0x01, 0x07}), pemBlock("EC PRIVATE KEY", sec1)...),
	} {
		t.Run(name, func(t *testing.T) {
			signer, err := ParsePrivateKeyPEM(data)
			require.NoError(t, err)
			assert.True(t, key.PublicKey.Equal(signer.Public()))
		})
	}
}

func TestParsePrivateKeyPEM_Rejects(t *testing.T) {
	rsa1024, err := rsa.GenerateKey(rand.Reader, 1024)
	require.NoError(t, err)
	rsa2048, err := rsa.GenerateKey(rand.Reader, 2048)
	require.NoError(t, err)
	p384, err := ecdsa.GenerateKey(elliptic.P384(), rand.Reader)
	require.NoError(t, err)
	_, ed, err := ed25519.GenerateKey(rand.Reader)
	require.NoError(t, err)
	legacyEncrypted := pem.EncodeToMemory(&pem.Block{
		Type:    "RSA PRIVATE KEY",
		Headers: map[string]string{"Proc-Type": "4,ENCRYPTED", "DEK-Info": "AES-256-CBC,00000000000000000000000000000000"},
		Bytes:   []byte("ciphertext"),
	})

	for name, data := range map[string][]byte{
		"RSA 1024":             pemBlock("RSA PRIVATE KEY", x509.MarshalPKCS1PrivateKey(rsa1024)),
		"RSA 1024 PKCS#8":      pkcs8(t, rsa1024),
		"P-384":                pkcs8(t, p384),
		"Ed25519":              pkcs8(t, ed),
		"garbage":              []byte("not a key"),
		"empty":                nil,
		"public key only":      pemBlock("PUBLIC KEY", []byte("x")),
		"two keys":             append(pkcs8(t, rsa2048), pkcs8(t, rsa2048)...),
		"PKCS#8 encrypted":     pemBlock("ENCRYPTED PRIVATE KEY", []byte("ciphertext")),
		"legacy encrypted PEM": legacyEncrypted,
		"OpenSSH key":          pemBlock("OPENSSH PRIVATE KEY", []byte("x")),
	} {
		t.Run(name, func(t *testing.T) {
			signer, err := ParsePrivateKeyPEM(data)
			assert.Error(t, err)
			assert.Nil(t, signer)
		})
	}
}

func TestParsePrivateKeyPEM_ErrorOmitsKeyBytes(t *testing.T) {
	secret := []byte("SECRETKEYMATERIAL-0123456789")
	_, err := ParsePrivateKeyPEM(pemBlock("PRIVATE KEY", secret))
	require.Error(t, err)
	assert.NotContains(t, err.Error(), string(secret))
	assert.NotContains(t, err.Error(), "SECRETKEY")
	assert.NotContains(t, err.Error(), "U0VDUkVU", "nor its base64 form")
}
