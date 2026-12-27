package crypto

import (
	"crypto/aes"
	"crypto/cipher"
	"crypto/rand"
	"encoding/binary"
	"encoding/hex"
	"fmt"
	"os"
	"strings"
	"sync"

	"golang.org/x/crypto/argon2"
	"golang.org/x/crypto/chacha20poly1305"

	uerr "github.com/universal-recovery-engine/ure/internal/errors"
)

const (
	CipherNone              = "none"
	CipherAES256GCM         = "aes-256-gcm"
	CipherXChaCha20Poly1305 = "xchacha20-poly1305"

	envelopeMagic   = "UREE"
	envelopeVersion = byte(1)

	cipherIDAES256GCM         = byte(1)
	cipherIDXChaCha20Poly1305 = byte(2)

	kdfIDRawMasterKey = byte(1)
	kdfIDArgon2id     = byte(2)

	// Argon2id parameters balancing security and interactive CLI responsiveness.
	argonTime    uint32 = 1
	argonMemory  uint32 = 64 * 1024 // 64 MiB
	argonThreads uint8  = 4
	argonKeyLen  uint32 = 32
	saltLen             = 16
	dekLen              = 32
)

// EnvelopeCipher implements AEAD envelope encryption where a KEK (derived via Argon2id
// from URE_PASSPHRASE or provided directly as 32-byte hex URE_MASTER_KEY) wraps a unique
// random 256-bit DEK per object with AAD binding the object digest.
type EnvelopeCipher struct {
	cipherName    string
	masterKey     []byte // nil if using passphrase
	passphrase    []byte // nil if using masterKey
	workspaceSalt []byte // cached salt for Argon2id on encrypt

	keyVerified bool // the key matches the workspace's key check value

	mu       sync.RWMutex
	kekCache map[string][]byte // saltHex -> derived 32-byte KEK
}

// NewEnvelopeCipher creates an EnvelopeCipher from explicit key material or environment vars.
// If cipherName is "none", no key material is required.
func NewEnvelopeCipher(cipherName, kdfSaltHex string) (*EnvelopeCipher, error) {
	if cipherName == "" {
		cipherName = CipherNone
	}
	switch cipherName {
	case CipherNone, CipherAES256GCM, CipherXChaCha20Poly1305:
	default:
		return nil, uerr.InvalidInputf("unsupported cipher %q", cipherName)
	}
	ec := &EnvelopeCipher{
		cipherName: cipherName,
		kekCache:   make(map[string][]byte),
	}
	if kdfSaltHex != "" {
		salt, err := hex.DecodeString(kdfSaltHex)
		if err != nil || len(salt) != saltLen {
			return nil, uerr.Config("invalid kdf_salt_hex in config (expected 32 hex chars)", err)
		}
		ec.workspaceSalt = salt
	}
	rawKey := os.Getenv("URE_MASTER_KEY")
	if path := os.Getenv("URE_MASTER_KEY_FILE"); rawKey == "" && path != "" {
		data, err := os.ReadFile(path)
		if err != nil {
			return nil, uerr.Crypto("read URE_MASTER_KEY_FILE", err)
		}
		if rawKey = strings.TrimSpace(string(data)); rawKey == "" {
			return nil, uerr.Crypto("URE_MASTER_KEY_FILE "+path+" is empty", nil)
		}
	}
	if rawKey != "" {
		key, err := hex.DecodeString(rawKey)
		if err != nil || len(key) != 32 {
			return nil, uerr.Crypto("URE_MASTER_KEY (or the content of URE_MASTER_KEY_FILE) must be a 64-character hex string (32 bytes)", err)
		}
		ec.masterKey = key
	} else if pass := os.Getenv("URE_PASSPHRASE"); pass != "" {
		ec.passphrase = []byte(pass)
	}
	return ec, nil
}

// NewEnvelopeCipherWithPassphrase creates an EnvelopeCipher with an explicit passphrase (primarily for SDK/tests).
func NewEnvelopeCipherWithPassphrase(cipherName, passphrase string, kdfSalt []byte) (*EnvelopeCipher, error) {
	if cipherName == "" {
		cipherName = CipherNone
	}
	ec := &EnvelopeCipher{
		cipherName:    cipherName,
		passphrase:    []byte(passphrase),
		workspaceSalt: append([]byte(nil), kdfSalt...),
		kekCache:      make(map[string][]byte),
	}
	switch cipherName {
	case CipherNone, CipherAES256GCM, CipherXChaCha20Poly1305:
	default:
		return nil, uerr.InvalidInputf("unsupported cipher %q", cipherName)
	}
	return ec, nil
}

// NewEnvelopeCipherWithMasterKey creates an EnvelopeCipher with an explicit 32-byte master KEK.
func NewEnvelopeCipherWithMasterKey(cipherName string, masterKey []byte) (*EnvelopeCipher, error) {
	if cipherName != CipherNone && len(masterKey) != 32 {
		return nil, uerr.Crypto("master key must be exactly 32 bytes", nil)
	}
	ec := &EnvelopeCipher{
		cipherName: cipherName,
		masterKey:  append([]byte(nil), masterKey...),
		kekCache:   make(map[string][]byte),
	}
	return ec, nil
}

// CipherName returns the configured encryption algorithm name.
func (e *EnvelopeCipher) CipherName() string {
	if e == nil {
		return CipherNone
	}
	return e.cipherName
}

// Enabled reports whether encryption is active.
func (e *EnvelopeCipher) Enabled() bool {
	return e != nil && e.cipherName != CipherNone
}

const keyCheckID, keyCheckText = "ure-key-check", "URE key check"

// HasKey reports whether key material was supplied.
func (e *EnvelopeCipher) HasKey() bool {
	return e != nil && (len(e.masterKey) > 0 || len(e.passphrase) > 0)
}

// KeyVerified reports whether CheckKey accepted the key.
func (e *EnvelopeCipher) KeyVerified() bool { return e != nil && e.keyVerified }

// NewKeyCheck returns a value that lets CheckKey recognize the current key later.
func (e *EnvelopeCipher) NewKeyCheck() (string, error) {
	sealed, err := e.Encrypt(keyCheckID, []byte(keyCheckText))
	return hex.EncodeToString(sealed), err
}

// CheckKey refuses a key other than the one check was created with. Without it, a mistyped passphrase
// would only be noticed when a checkpoint is needed.
func (e *EnvelopeCipher) CheckKey(check string) error {
	raw, err := hex.DecodeString(check)
	if err != nil {
		return uerr.Config("invalid key_check in config", err)
	}
	if _, err := e.Decrypt(keyCheckID, raw); err != nil {
		return uerr.Crypto("the supplied encryption key is not the one this workspace was created with", err)
	}
	e.keyVerified = true
	return nil
}

// Close zeros cached key material in memory.
func (e *EnvelopeCipher) Close() {
	if e == nil {
		return
	}
	e.mu.Lock()
	defer e.mu.Unlock()
	zeroBytes(e.masterKey)
	zeroBytes(e.passphrase)
	for k, v := range e.kekCache {
		zeroBytes(v)
		delete(e.kekCache, k)
	}
}

func zeroBytes(b []byte) {
	for i := range b {
		b[i] = 0
	}
}

// IsEncrypted reports whether payload begins with the URE envelope header magic.
func IsEncrypted(payload []byte) bool {
	return len(payload) >= 4 && string(payload[:4]) == envelopeMagic
}

// Encrypt wraps plaintext into a binary AEAD envelope bound to objectDigest via AAD.
// If cipher is "none", returns plaintext unchanged.
func (e *EnvelopeCipher) Encrypt(objectDigest string, plaintext []byte) ([]byte, error) {
	if !e.Enabled() {
		return plaintext, nil
	}
	cID, err := cipherToID(e.cipherName)
	if err != nil {
		return nil, err
	}

	kek, kdfID, salt, err := e.resolveEncryptKEK()
	if err != nil {
		return nil, err
	}

	dek := make([]byte, dekLen)
	if _, err := rand.Read(dek); err != nil {
		return nil, uerr.Crypto("generate per-object DEK", err)
	}
	defer zeroBytes(dek)

	kekAEAD, err := newAEAD(cID, kek)
	if err != nil {
		return nil, err
	}
	wrapNonce := make([]byte, kekAEAD.NonceSize())
	if _, err := rand.Read(wrapNonce); err != nil {
		return nil, uerr.Crypto("generate DEK wrap nonce", err)
	}
	dekAAD := []byte("ure:dek:" + objectDigest)
	wrappedDEK := kekAEAD.Seal(nil, wrapNonce, dek, dekAAD)

	dekAEAD, err := newAEAD(cID, dek)
	if err != nil {
		return nil, err
	}
	dataNonce := make([]byte, dekAEAD.NonceSize())
	if _, err := rand.Read(dataNonce); err != nil {
		return nil, uerr.Crypto("generate data nonce", err)
	}
	objAAD := []byte("ure:obj:" + objectDigest)
	ct := dekAEAD.Seal(nil, dataNonce, plaintext, objAAD)

	// Header + wrapped DEK + nonce + ciphertext
	total := 4 + 1 + 1 + 1 + 1 + len(salt) + 1 + len(wrapNonce) + 2 + len(wrappedDEK) + 1 + len(dataNonce) + len(ct)
	out := make([]byte, 0, total)
	out = append(out, envelopeMagic...)
	out = append(out, envelopeVersion, cID, kdfID, byte(len(salt)))
	out = append(out, salt...)
	out = append(out, byte(len(wrapNonce)))
	out = append(out, wrapNonce...)
	var lenBuf [2]byte
	binary.BigEndian.PutUint16(lenBuf[:], uint16(len(wrappedDEK)))
	out = append(out, lenBuf[:]...)
	out = append(out, wrappedDEK...)
	out = append(out, byte(len(dataNonce)))
	out = append(out, dataNonce...)
	out = append(out, ct...)
	return out, nil
}

// Decrypt unwraps and authenticates an AEAD envelope, verifying AAD matches objectDigest.
// If cipher is "none" and payload is not encrypted, returns payload unchanged.
func (e *EnvelopeCipher) Decrypt(objectDigest string, payload []byte) ([]byte, error) {
	if !IsEncrypted(payload) {
		if e.Enabled() {
			return nil, uerr.Crypto("expected encrypted envelope for object "+objectDigest, nil)
		}
		return payload, nil
	}
	if len(payload) < 8 {
		return nil, uerr.Crypto("truncated envelope header", nil)
	}
	if payload[4] != envelopeVersion {
		return nil, uerr.Crypto(fmt.Sprintf("unsupported envelope version %d", payload[4]), nil)
	}
	cID := payload[5]
	kdfID := payload[6]
	pos := 7

	sLen := int(payload[pos])
	pos++
	if pos+sLen > len(payload) {
		return nil, uerr.Crypto("truncated envelope salt", nil)
	}
	salt := payload[pos : pos+sLen]
	pos += sLen

	if pos >= len(payload) {
		return nil, uerr.Crypto("truncated envelope wrap nonce length", nil)
	}
	wnLen := int(payload[pos])
	pos++
	if pos+wnLen+2 > len(payload) {
		return nil, uerr.Crypto("truncated envelope wrap nonce", nil)
	}
	wrapNonce := payload[pos : pos+wnLen]
	pos += wnLen

	wdekLen := int(binary.BigEndian.Uint16(payload[pos : pos+2]))
	pos += 2
	if pos+wdekLen+1 > len(payload) {
		return nil, uerr.Crypto("truncated envelope wrapped DEK", nil)
	}
	wrappedDEK := payload[pos : pos+wdekLen]
	pos += wdekLen

	dnLen := int(payload[pos])
	pos++
	if pos+dnLen > len(payload) {
		return nil, uerr.Crypto("truncated envelope data nonce", nil)
	}
	dataNonce := payload[pos : pos+dnLen]
	pos += dnLen
	ct := payload[pos:]

	kek, err := e.resolveDecryptKEK(kdfID, salt)
	if err != nil {
		return nil, err
	}
	kekAEAD, err := newAEAD(cID, kek)
	if err != nil {
		return nil, err
	}
	if len(wrapNonce) != kekAEAD.NonceSize() {
		return nil, uerr.Crypto("invalid wrap nonce length in envelope", nil)
	}
	dekAAD := []byte("ure:dek:" + objectDigest)
	dek, err := kekAEAD.Open(nil, wrapNonce, wrappedDEK, dekAAD)
	if err != nil {
		return nil, uerr.Crypto("DEK unwrap failed (wrong key or tampered envelope)", err)
	}
	defer zeroBytes(dek)

	dekAEAD, err := newAEAD(cID, dek)
	if err != nil {
		return nil, err
	}
	if len(dataNonce) != dekAEAD.NonceSize() {
		return nil, uerr.Crypto("invalid data nonce length in envelope", nil)
	}
	objAAD := []byte("ure:obj:" + objectDigest)
	pt, err := dekAEAD.Open(nil, dataNonce, ct, objAAD)
	if err != nil {
		return nil, uerr.Crypto("object AEAD authentication failed (tampered ciphertext or wrong AAD)", err)
	}
	return pt, nil
}

func (e *EnvelopeCipher) resolveEncryptKEK() (kek []byte, kdfID byte, salt []byte, err error) {
	if len(e.masterKey) == 32 {
		return e.masterKey, kdfIDRawMasterKey, nil, nil
	}
	if len(e.passphrase) == 0 {
		return nil, 0, nil, uerr.Crypto("encryption enabled ("+e.cipherName+") but neither URE_PASSPHRASE nor URE_MASTER_KEY is set", nil)
	}
	e.mu.Lock()
	if len(e.workspaceSalt) != saltLen {
		s := make([]byte, saltLen)
		if _, rerr := rand.Read(s); rerr != nil {
			e.mu.Unlock()
			return nil, 0, nil, uerr.Crypto("generate Argon2id salt", rerr)
		}
		e.workspaceSalt = s
	}
	salt = append([]byte(nil), e.workspaceSalt...)
	e.mu.Unlock()

	kek = e.deriveCachedArgon2id(salt)
	return kek, kdfIDArgon2id, salt, nil
}

func (e *EnvelopeCipher) resolveDecryptKEK(kdfID byte, salt []byte) ([]byte, error) {
	switch kdfID {
	case kdfIDRawMasterKey:
		if len(e.masterKey) != 32 {
			return nil, uerr.Crypto("envelope encrypted with URE_MASTER_KEY, but URE_MASTER_KEY is not set", nil)
		}
		return e.masterKey, nil
	case kdfIDArgon2id:
		if len(e.passphrase) == 0 {
			return nil, uerr.Crypto("envelope encrypted with Argon2id passphrase, but URE_PASSPHRASE is not set", nil)
		}
		if len(salt) != saltLen {
			return nil, uerr.Crypto("invalid Argon2id salt length in envelope", nil)
		}
		return e.deriveCachedArgon2id(salt), nil
	default:
		return nil, uerr.Crypto(fmt.Sprintf("unsupported KDF ID %d in envelope", kdfID), nil)
	}
}

func (e *EnvelopeCipher) deriveCachedArgon2id(salt []byte) []byte {
	key := hex.EncodeToString(salt)
	e.mu.RLock()
	if cached, ok := e.kekCache[key]; ok {
		e.mu.RUnlock()
		return cached
	}
	e.mu.RUnlock()

	derived := argon2.IDKey(e.passphrase, salt, argonTime, argonMemory, argonThreads, argonKeyLen)
	e.mu.Lock()
	e.kekCache[key] = derived
	e.mu.Unlock()
	return derived
}

func cipherToID(name string) (byte, error) {
	switch name {
	case CipherAES256GCM:
		return cipherIDAES256GCM, nil
	case CipherXChaCha20Poly1305:
		return cipherIDXChaCha20Poly1305, nil
	default:
		return 0, uerr.InvalidInputf("unsupported encryption cipher %q", name)
	}
}

func newAEAD(cID byte, key []byte) (cipher.AEAD, error) {
	switch cID {
	case cipherIDAES256GCM:
		block, err := aes.NewCipher(key)
		if err != nil {
			return nil, uerr.Crypto("init AES-256 cipher", err)
		}
		return cipher.NewGCM(block)
	case cipherIDXChaCha20Poly1305:
		return chacha20poly1305.NewX(key)
	default:
		return nil, uerr.Crypto(fmt.Sprintf("unsupported cipher ID %d", cID), nil)
	}
}
