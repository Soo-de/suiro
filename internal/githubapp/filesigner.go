package githubapp

import (
	"context"
	"crypto/rsa"
)

// FileSigner signs with an RSA key read once from a PEM file.
type FileSigner struct{ key *rsa.PrivateKey }

// NewFileSigner reads and parses the key at path.
func NewFileSigner(path string) (*FileSigner, error) { return nil, errNotImplemented }

// Sign implements Signer.
func (s *FileSigner) Sign(ctx context.Context, digest []byte) ([]byte, error) {
	return nil, errNotImplemented
}

var _ Signer = (*FileSigner)(nil)
