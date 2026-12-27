package crypto

import (
	"crypto/rand"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/hex"
	"fmt"
	"hash"
	"strings"

	"golang.org/x/crypto/blake2b"

	uerr "github.com/universal-recovery-engine/ure/internal/errors"
)

const (
	HashSHA256     = "sha256"
	HashBLAKE2b256 = "blake2b-256"
)

// ValidateHashAlgo checks that algo is a supported cryptographic hash algorithm.
func ValidateHashAlgo(algo string) error {
	switch algo {
	case HashSHA256, HashBLAKE2b256:
		return nil
	default:
		return uerr.InvalidInputf("unsupported hash algorithm %q", algo)
	}
}

// NewHasher returns a fresh hash.Hash for algo.
func NewHasher(algo string) (hash.Hash, error) {
	switch algo {
	case HashSHA256:
		return sha256.New(), nil
	case HashBLAKE2b256:
		return blake2b.New256(nil)
	default:
		return nil, uerr.InvalidInputf("unsupported hash algorithm %q", algo)
	}
}

// DigestBytes hashes data using algo and returns `<algo>:<lowercase-hex>`.
func DigestBytes(algo string, data []byte) (string, error) {
	switch algo {
	case HashSHA256:
		sum := sha256.Sum256(data)
		return HashSHA256 + ":" + hex.EncodeToString(sum[:]), nil
	case HashBLAKE2b256:
		sum := blake2b.Sum256(data)
		return HashBLAKE2b256 + ":" + hex.EncodeToString(sum[:]), nil
	default:
		return "", uerr.InvalidInputf("unsupported hash algorithm %q", algo)
	}
}

// SHA256Hex returns the lowercase hex SHA-256 digest of data without algorithm prefix.
func SHA256Hex(data []byte) string {
	sum := sha256.Sum256(data)
	return hex.EncodeToString(sum[:])
}

// ParseDigest splits and strictly validates `<algo>:<hex>`.
func ParseDigest(digest string) (algo string, hexStr string, err error) {
	parts := strings.SplitN(digest, ":", 2)
	if len(parts) != 2 {
		return "", "", uerr.InvalidInputf("malformed digest %q (expected <algo>:<hex>)", digest)
	}
	algo, hexStr = parts[0], parts[1]
	if err := ValidateHashAlgo(algo); err != nil {
		return "", "", err
	}
	if len(hexStr) != 64 {
		return "", "", uerr.InvalidInputf("malformed digest hex length for %q (got %d, want 64)", digest, len(hexStr))
	}
	for i := 0; i < len(hexStr); i++ {
		c := hexStr[i]
		if !((c >= '0' && c <= '9') || (c >= 'a' && c <= 'f')) {
			return "", "", uerr.InvalidInputf("malformed lowercase hex digest %q", digest)
		}
	}
	return algo, hexStr, nil
}

// VerifyDigest recomputes data's digest under digest's algorithm and compares in constant time.
func VerifyDigest(digest string, data []byte) error {
	algo, _, err := ParseDigest(digest)
	if err != nil {
		return uerr.Integrity("invalid expected digest", err)
	}
	actual, err := DigestBytes(algo, data)
	if err != nil {
		return uerr.Integrity("compute digest", err)
	}
	if subtle.ConstantTimeCompare([]byte(actual), []byte(digest)) != 1 {
		return uerr.Integrity(fmt.Sprintf("digest mismatch: expected %s, got %s", digest, actual), nil)
	}
	return nil
}

// GenerateToken returns a cryptographically random 256-bit lowercase hex bearer token.
func GenerateToken() (string, error) {
	b := make([]byte, 32)
	if _, err := rand.Read(b); err != nil {
		return "", uerr.Crypto("generate random token", err)
	}
	return hex.EncodeToString(b), nil
}

// EqualToken performs a constant-time comparison of authentication tokens.
func EqualToken(a, b string) bool {
	if a == "" || b == "" {
		return false
	}
	return subtle.ConstantTimeCompare([]byte(a), []byte(b)) == 1
}

// RandomHex returns n random bytes encoded as lowercase hex.
func RandomHex(n int) (string, error) {
	b := make([]byte, n)
	if _, err := rand.Read(b); err != nil {
		return "", uerr.Crypto("read random bytes", err)
	}
	return hex.EncodeToString(b), nil
}
