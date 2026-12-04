package githubapp

import (
	"bytes"
	"context"
	"crypto"
	"crypto/rsa"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/pem"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestFileSignerSignsAndVerifies(t *testing.T) {
	for name, path := range map[string]string{"pkcs1": writePKCS1(t), "pkcs8": writePKCS8(t)} {
		t.Run(name, func(t *testing.T) {
			s, err := NewFileSigner(path)
			if err != nil {
				t.Fatal(err)
			}
			digest := sha256.Sum256([]byte("header.payload"))
			sig, err := s.Sign(context.Background(), digest[:])
			if err != nil {
				t.Fatal(err)
			}
			if err := rsa.VerifyPKCS1v15(&testKey(t).PublicKey, crypto.SHA256, digest[:], sig); err != nil {
				t.Errorf("signature does not verify: %v", err)
			}
		})
	}
}

func TestFileSignerRejectsBadDigest(t *testing.T) {
	s, err := NewFileSigner(writePKCS1(t))
	if err != nil {
		t.Fatal(err)
	}
	for _, n := range []int{0, 20, 31, 33, 64} {
		if sig, err := s.Sign(context.Background(), make([]byte, n)); err == nil {
			t.Errorf("digest of %d bytes accepted, sig %d bytes", n, len(sig))
		}
	}
	if _, err := s.Sign(context.Background(), nil); err == nil {
		t.Error("nil digest accepted")
	}
}

func TestFileSignerCanceledContext(t *testing.T) {
	s, err := NewFileSigner(writePKCS1(t))
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	d := sha256.Sum256([]byte("x"))
	_, err = s.Sign(ctx, d[:])
	if err == nil || !errors.Is(err, ctx.Err()) {
		t.Errorf("err = %v, want one matching %v", err, ctx.Err())
	}
}

func TestNewFileSignerErrors(t *testing.T) {
	dir := t.TempDir()
	write := func(name string, data []byte) string {
		p := filepath.Join(dir, name)
		if err := os.WriteFile(p, data, 0o600); err != nil {
			t.Fatal(err)
		}
		return p
	}
	const secret = "secretbytes"
	tests := map[string]string{
		"missing":     filepath.Join(dir, "does-not-exist.pem"),
		"garbage":     write("garbage.pem", []byte("this is not pem at all\n")),
		"empty":       write("empty.pem", nil),
		"certificate": write("cert.pem", pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: []byte("not really a cert")})),
		"ec pkcs8":    writeECPKCS8(t),
		"bad body":    write("badbody.pem", pem.EncodeToMemory(&pem.Block{Type: "RSA PRIVATE KEY", Bytes: []byte(strings.Repeat(secret, 10))})),
	}
	for name, path := range tests {
		t.Run(name, func(t *testing.T) {
			s, err := NewFileSigner(path)
			if err == nil {
				t.Fatalf("got signer %v, want error", s)
			}
			if !strings.Contains(err.Error(), path) {
				t.Errorf("error %q does not name path %q", err, path)
			}
			if strings.Contains(err.Error(), secret) {
				t.Errorf("error leaks key material: %q", err)
			}
		})
	}
}

func TestFileSignerErrorsHaveNoPEMBody(t *testing.T) {
	path := writeECPKCS8(t)
	raw, err := os.ReadFile(filepath.Clean(path))
	if err != nil {
		t.Fatal(err)
	}
	_, err = NewFileSigner(path)
	if err == nil {
		t.Fatal("want error")
	}
	for _, line := range strings.Split(string(raw), "\n") {
		line = strings.TrimSpace(line)
		if len(line) >= 16 && !strings.HasPrefix(line, "-") && strings.Contains(err.Error(), line) {
			t.Errorf("error contains PEM body line %q", line)
		}
	}
}

// TestFileSignerParseErrorsLeakNothing checks that no parse-error path echoes
// a PEM body line or an encoding of the block bytes.
func TestFileSignerParseErrorsLeakNothing(t *testing.T) {
	dir := t.TempDir()
	corrupt := bytes.Repeat([]byte{0x30, 0x82, 0x01, 0x0a, 0xde, 0xad, 0xbe, 0xef}, 40)
	ecDER := func() []byte {
		raw, err := os.ReadFile(writeECPKCS8(t))
		if err != nil {
			t.Fatal(err)
		}
		b, _ := pem.Decode(raw)
		return b.Bytes
	}()
	keyLike := "-----BEGIN RSA PRIVATE KEY-----\n" + strings.Repeat("TUlJRXBBSUJBQUtDQVFFQXNlY3JldGJ5dGVz\n", 5)
	tests := map[string]struct {
		content []byte
		block   []byte // raw bytes whose encodings must not appear
	}{
		"corrupt pkcs1":   {pem.EncodeToMemory(&pem.Block{Type: "RSA PRIVATE KEY", Bytes: corrupt}), corrupt},
		"corrupt pkcs8":   {pem.EncodeToMemory(&pem.Block{Type: "PRIVATE KEY", Bytes: corrupt}), corrupt},
		"certificate":     {pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: corrupt}), corrupt},
		"ec key":          {pem.EncodeToMemory(&pem.Block{Type: "PRIVATE KEY", Bytes: ecDER}), ecDER},
		"key-like no pem": {[]byte(keyLike), nil},
	}
	for name, tc := range tests {
		t.Run(name, func(t *testing.T) {
			path := filepath.Join(dir, strings.ReplaceAll(name, " ", "_")+".pem")
			if err := os.WriteFile(path, tc.content, 0o600); err != nil {
				t.Fatal(err)
			}
			_, err := NewFileSigner(path)
			if err == nil {
				t.Fatal("want error")
			}
			text := err.Error()
			if !strings.Contains(text, path) {
				t.Errorf("error %q does not name the path", text)
			}
			for _, line := range strings.Split(string(tc.content), "\n") {
				line = strings.TrimSpace(line)
				if len(line) >= 8 && !strings.HasPrefix(line, "-") && strings.Contains(text, line) {
					t.Errorf("error contains PEM body line %q", line)
				}
			}
			if len(tc.block) == 0 {
				return
			}
			encodings := []string{
				base64.StdEncoding.EncodeToString(tc.block), base64.RawStdEncoding.EncodeToString(tc.block),
				base64.URLEncoding.EncodeToString(tc.block), base64.RawURLEncoding.EncodeToString(tc.block),
				hex.EncodeToString(tc.block), strings.ToUpper(hex.EncodeToString(tc.block)),
			}
			for _, e := range encodings {
				// A 24-char window catches partial dumps of the block.
				if strings.Contains(text, e[:min(24, len(e))]) {
					t.Errorf("error contains an encoding of the block bytes: %q", text)
				}
			}
		})
	}
}
