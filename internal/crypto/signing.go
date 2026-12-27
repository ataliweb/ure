package crypto

import (
	"crypto/ed25519"
	"crypto/rand"
	"crypto/x509"
	"encoding/hex"
	"encoding/pem"
	"os"
	"path/filepath"
	"strings"

	"github.com/universal-recovery-engine/ure/internal/config"
	uerr "github.com/universal-recovery-engine/ure/internal/errors"
)

// GenerateEd25519Keypair creates an Ed25519 signing keypair in outDir:
//   - ed25519.key (0600, PKCS#8 PEM)
//   - ed25519.pub (0644, PKIX PEM)
//
// It refuses to replace an existing private key: checkpoints signed with it could no longer be verified.
func GenerateEd25519Keypair(outDir string) (privPath, pubPath, fingerprint string, err error) {
	privPath = filepath.Join(outDir, "ed25519.key")
	pubPath = filepath.Join(outDir, "ed25519.pub")
	for _, p := range []string{privPath, pubPath} {
		if _, serr := os.Lstat(p); serr == nil {
			return "", "", "", uerr.InvalidInputf("%s already exists; move it away or choose another --out-dir to rotate keys", p)
		}
	}
	if err = os.MkdirAll(outDir, 0o700); err != nil {
		return "", "", "", uerr.IO("create key directory", err)
	}
	pub, priv, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		return "", "", "", uerr.Crypto("generate Ed25519 keypair", err)
	}
	privDER, err := x509.MarshalPKCS8PrivateKey(priv)
	if err != nil {
		return "", "", "", uerr.Crypto("marshal PKCS#8 private key", err)
	}
	pubDER, err := x509.MarshalPKIXPublicKey(pub)
	if err != nil {
		return "", "", "", uerr.Crypto("marshal PKIX public key", err)
	}

	privPEM := pem.EncodeToMemory(&pem.Block{Type: "PRIVATE KEY", Bytes: privDER})
	pubPEM := pem.EncodeToMemory(&pem.Block{Type: "PUBLIC KEY", Bytes: pubDER})

	if err = config.AtomicWriteFile(privPath, privPEM, 0o600); err != nil {
		return "", "", "", err
	}
	if err = config.AtomicWriteFile(pubPath, pubPEM, 0o644); err != nil {
		return "", "", "", err
	}
	return privPath, pubPath, PublicKeyFingerprint(pub), nil
}

// PublicKeyFingerprint returns the SHA-256 hex fingerprint (first 16 bytes) of pub.
func PublicKeyFingerprint(pub ed25519.PublicKey) string {
	sum := SHA256Hex(pub)
	return sum[:32]
}

// LoadPrivateKey loads a PKCS#8 PEM-encoded Ed25519 private key.
func LoadPrivateKey(path string) (ed25519.PrivateKey, error) {
	raw, err := os.ReadFile(path)
	if err != nil {
		return nil, uerr.NotFoundf("read private key %s: %v", path, err)
	}
	block, _ := pem.Decode(raw)
	if block == nil {
		return nil, uerr.Signature("invalid PEM private key in "+path, nil)
	}
	key, err := x509.ParsePKCS8PrivateKey(block.Bytes)
	if err != nil {
		return nil, uerr.Signature("parse PKCS#8 private key in "+path, err)
	}
	priv, ok := key.(ed25519.PrivateKey)
	if !ok {
		return nil, uerr.Signature("key in "+path+" is not an Ed25519 private key", nil)
	}
	return priv, nil
}

// LoadPublicKey loads a PKIX PEM-encoded Ed25519 public key.
func LoadPublicKey(path string) (ed25519.PublicKey, error) {
	raw, err := os.ReadFile(path)
	if err != nil {
		return nil, uerr.NotFoundf("read public key %s: %v", path, err)
	}
	block, _ := pem.Decode(raw)
	if block == nil {
		return nil, uerr.Signature("invalid PEM public key in "+path, nil)
	}
	key, err := x509.ParsePKIXPublicKey(block.Bytes)
	if err != nil {
		return nil, uerr.Signature("parse PKIX public key in "+path, err)
	}
	pub, ok := key.(ed25519.PublicKey)
	if !ok {
		return nil, uerr.Signature("key in "+path+" is not an Ed25519 public key", nil)
	}
	return pub, nil
}

// SignBytes signs data with Ed25519 private key.
func SignBytes(priv ed25519.PrivateKey, data []byte) []byte {
	return ed25519.Sign(priv, data)
}

// SaveDetachedSignature writes a hex-encoded detached signature file atomically.
func SaveDetachedSignature(path string, sig []byte) error {
	return config.AtomicWriteFile(path, []byte(hex.EncodeToString(sig)+"\n"), 0o644)
}

// LoadDetachedSignature reads a hex-encoded detached signature file.
func LoadDetachedSignature(path string) ([]byte, error) {
	raw, err := os.ReadFile(path)
	if err != nil {
		return nil, uerr.Signature("read signature file "+path, err)
	}
	sig, err := hex.DecodeString(strings.TrimSpace(string(raw)))
	if err != nil || len(sig) != ed25519.SignatureSize {
		return nil, uerr.Signature("malformed Ed25519 signature in "+path, err)
	}
	return sig, nil
}

// VerifySignature checks an Ed25519 detached signature against data.
func VerifySignature(pub ed25519.PublicKey, data, sig []byte) error {
	if len(pub) != ed25519.PublicKeySize {
		return uerr.Signature("invalid Ed25519 public key length", nil)
	}
	if len(sig) != ed25519.SignatureSize {
		return uerr.Signature("invalid Ed25519 signature length", nil)
	}
	if !ed25519.Verify(pub, data, sig) {
		return uerr.Signature("Ed25519 manifest signature verification failed", nil)
	}
	return nil
}
