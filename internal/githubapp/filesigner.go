package githubapp

import (
	"context"
	"crypto"
	"crypto/rand"
	"crypto/rsa"
	"crypto/sha256"
	"crypto/x509"
	"encoding/pem"
	"fmt"
	"os"
)

// FileSigner signs with an RSA key read once from a PEM file. Errors name
// the path and never carry key material.
type FileSigner struct{ key *rsa.PrivateKey }

// NewFileSigner reads the first PEM block of the file at path: PKCS#1
// ("RSA PRIVATE KEY") or PKCS#8 ("PRIVATE KEY") holding an RSA key.
func NewFileSigner(path string) (*FileSigner, error) {
	data, err := os.ReadFile(path) //nolint:gosec // the operator-configured key path is the point

	if err != nil {
		return nil, fmt.Errorf("githubapp: read key file %s: %w", path, err)
	}
	block, _ := pem.Decode(data)
	if block == nil {
		return nil, fmt.Errorf("githubapp: key file %s holds no PEM block", path)
	}
	switch block.Type {
	case "RSA PRIVATE KEY":
		key, err := x509.ParsePKCS1PrivateKey(block.Bytes)
		if err != nil {
			return nil, fmt.Errorf("githubapp: key file %s is not a valid PKCS#1 key", path)
		}
		return &FileSigner{key: key}, nil
	case "PRIVATE KEY":
		parsed, err := x509.ParsePKCS8PrivateKey(block.Bytes)
		if err != nil {
			return nil, fmt.Errorf("githubapp: key file %s is not a valid PKCS#8 key", path)
		}
		key, ok := parsed.(*rsa.PrivateKey)
		if !ok {
			return nil, fmt.Errorf("githubapp: key file %s is not an RSA key", path)
		}
		return &FileSigner{key: key}, nil
	default:
		return nil, fmt.Errorf("githubapp: key file %s holds a %q block, want an RSA private key", path, block.Type)
	}
}

// Sign implements Signer. It fails when ctx is done or digest is not 32 bytes.
func (s *FileSigner) Sign(ctx context.Context, digest []byte) ([]byte, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	if len(digest) != sha256.Size {
		return nil, fmt.Errorf("githubapp: digest is %d bytes, want %d", len(digest), sha256.Size)
	}
	sig, err := rsa.SignPKCS1v15(rand.Reader, s.key, crypto.SHA256, digest)
	if err != nil {
		return nil, fmt.Errorf("githubapp: sign: %w", err)
	}
	return sig, nil
}

var _ Signer = (*FileSigner)(nil)
