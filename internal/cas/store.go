package cas

import (
	"context"
	"encoding/binary"
	"fmt"
	"sync"
	"time"

	"github.com/klauspost/compress/zstd"

	"github.com/universal-recovery-engine/ure/internal/crypto"
	uerr "github.com/universal-recovery-engine/ure/internal/errors"
)

const (
	CompressionZstd = "zstd"
	CompressionNone = "none"

	frameMagic      = "UREC"
	frameVersion    = byte(1)
	compNone        = byte(0)
	compZstd        = byte(1)
	frameHeaderSize = 14               // 4 magic + 1 ver + 1 comp + 8 uncompressed len
	maxChunkSize    = 64 * 1024 * 1024 // 64 MiB hard cap against decompression bombs
)

// ObjectStore is the content-addressed chunk storage backend interface.
type ObjectStore interface {
	PutChunk(ctx context.Context, digest string, plaintext []byte) (storedBytes int64, deduplicated bool, err error)
	GetChunk(ctx context.Context, digest string) ([]byte, error)
	HasChunk(ctx context.Context, digest string) (bool, error)
	DeleteChunk(ctx context.Context, digest string) error
	ListChunks(ctx context.Context) ([]string, error)
	Close() error
}

// RetentionCapable is implemented by ObjectStores supporting WORM retention locks.
type RetentionCapable interface {
	SetRetention(ctx context.Context, digest string, retainUntil time.Time, mode string) error
}

// Codec handles compression framing ("UREC") and optional AEAD envelope encryption ("UREE").
type Codec struct {
	compression string
	cipher      *crypto.EnvelopeCipher

	mu  sync.Mutex
	enc *zstd.Encoder
	dec *zstd.Decoder
}

func NewCodec(compression string, cipher *crypto.EnvelopeCipher) (*Codec, error) {
	if compression == "" {
		compression = CompressionZstd
	}
	if compression != CompressionZstd && compression != CompressionNone {
		return nil, uerr.InvalidInputf("unsupported compression %q", compression)
	}
	c := &Codec{
		compression: compression,
		cipher:      cipher,
	}
	if compression == CompressionZstd {
		enc, err := zstd.NewWriter(nil, zstd.WithEncoderLevel(zstd.SpeedDefault))
		if err != nil {
			return nil, uerr.Internal("init zstd encoder", err)
		}
		c.enc = enc
	}
	dec, err := zstd.NewReader(nil, zstd.WithDecoderMaxMemory(maxChunkSize))
	if err != nil {
		if c.enc != nil {
			_ = c.enc.Close()
		}
		return nil, uerr.Internal("init zstd decoder", err)
	}
	c.dec = dec
	return c, nil
}

func (c *Codec) Close() {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.enc != nil {
		_ = c.enc.Close()
		c.enc = nil
	}
	if c.dec != nil {
		c.dec.Close()
		c.dec = nil
	}
}

// KeyTrusted reports whether a chunk that cannot be decoded is certainly damaged, rather than written
// with a different encryption key.
func (c *Codec) KeyTrusted() bool {
	return !c.cipher.Enabled() || c.cipher.KeyVerified()
}

// Encode compresses (if smaller) and optionally encrypts plaintext bound to digest.
func (c *Codec) Encode(digest string, plaintext []byte) ([]byte, error) {
	if len(plaintext) > maxChunkSize {
		return nil, uerr.InvalidInputf("chunk exceeds max size (%d > %d)", len(plaintext), maxChunkSize)
	}
	compType := compNone
	payload := plaintext

	if c.compression == CompressionZstd && len(plaintext) >= 64 {
		c.mu.Lock()
		compressed := c.enc.EncodeAll(plaintext, make([]byte, 0, len(plaintext)/2))
		c.mu.Unlock()
		if len(compressed) < len(plaintext) {
			compType = compZstd
			payload = compressed
		}
	}

	frame := make([]byte, frameHeaderSize+len(payload))
	copy(frame[0:4], frameMagic)
	frame[4] = frameVersion
	frame[5] = compType
	binary.BigEndian.PutUint64(frame[6:14], uint64(len(plaintext)))
	copy(frame[frameHeaderSize:], payload)

	if c.cipher != nil && c.cipher.Enabled() {
		return c.cipher.Encrypt(digest, frame)
	}
	return frame, nil
}

// Decode decrypts (if encrypted), decompresses, and cryptographically verifies digest matches plaintext.
func (c *Codec) Decode(digest string, stored []byte) ([]byte, error) {
	frame := stored
	if c.cipher != nil {
		var err error
		frame, err = c.cipher.Decrypt(digest, stored)
		if err != nil {
			return nil, err
		}
	} else if crypto.IsEncrypted(stored) {
		return nil, uerr.Crypto("chunk "+digest+" is encrypted but no cipher/key is configured", nil)
	}

	if len(frame) < frameHeaderSize {
		return nil, uerr.Integrity("truncated chunk frame for "+digest, nil)
	}
	if string(frame[0:4]) != frameMagic {
		return nil, uerr.Integrity("invalid chunk frame magic for "+digest, nil)
	}
	if frame[4] != frameVersion {
		return nil, uerr.Integrity(fmt.Sprintf("unsupported chunk frame version %d for %s", frame[4], digest), nil)
	}
	compType := frame[5]
	expectedLen := binary.BigEndian.Uint64(frame[6:14])
	if expectedLen > maxChunkSize {
		return nil, uerr.Integrity(fmt.Sprintf("chunk uncompressed size %d exceeds limit for %s", expectedLen, digest), nil)
	}

	var plaintext []byte
	switch compType {
	case compNone:
		raw := frame[frameHeaderSize:]
		if uint64(len(raw)) != expectedLen {
			return nil, uerr.Integrity("uncompressed chunk length mismatch for "+digest, nil)
		}
		plaintext = make([]byte, len(raw))
		copy(plaintext, raw)
	case compZstd:
		c.mu.Lock()
		dec, err := c.dec.DecodeAll(frame[frameHeaderSize:], make([]byte, 0, expectedLen))
		c.mu.Unlock()
		if err != nil {
			return nil, uerr.Integrity("zstd decompress failed for "+digest, err)
		}
		if uint64(len(dec)) != expectedLen {
			return nil, uerr.Integrity("decompressed chunk length mismatch for "+digest, nil)
		}
		plaintext = dec
	default:
		return nil, uerr.Integrity(fmt.Sprintf("unknown compression code %d for %s", compType, digest), nil)
	}

	if err := crypto.VerifyDigest(digest, plaintext); err != nil {
		return nil, err
	}
	return plaintext, nil
}
