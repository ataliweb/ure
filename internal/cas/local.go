package cas

import (
	"context"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"runtime"
	"sort"
	"strings"
	"time"

	"github.com/universal-recovery-engine/ure/internal/crypto"
	uerr "github.com/universal-recovery-engine/ure/internal/errors"
)

// LocalStore implements an atomic sharded content-addressed filesystem store.
// Layout: `<root>/<algo>/<hex[0:2]>/<hex[2:4]>/<hex>` (colon omitted for Windows compatibility).
type LocalStore struct {
	root  string
	codec *Codec
}

func NewLocalStore(root string, codec *Codec) (*LocalStore, error) {
	if root == "" {
		return nil, uerr.InvalidInput("empty CAS root directory")
	}
	if err := os.MkdirAll(root, 0o700); err != nil {
		return nil, uerr.IO("create CAS root "+root, err)
	}
	if err := os.MkdirAll(filepath.Join(root, ".tmp"), 0o700); err != nil {
		return nil, uerr.IO("create CAS temp dir", err)
	}
	return &LocalStore{root: filepath.Clean(root), codec: codec}, nil
}

func (s *LocalStore) chunkPath(digest string) (string, error) {
	algo, hexStr, err := crypto.ParseDigest(digest)
	if err != nil {
		return "", err
	}
	return filepath.Join(s.root, algo, hexStr[0:2], hexStr[2:4], hexStr), nil
}

func (s *LocalStore) PutChunk(ctx context.Context, digest string, plaintext []byte) (int64, bool, error) {
	if err := ctx.Err(); err != nil {
		return 0, false, err
	}
	if err := crypto.VerifyDigest(digest, plaintext); err != nil {
		return 0, false, err
	}
	dst, err := s.chunkPath(digest)
	if err != nil {
		return 0, false, err
	}
	if raw, err := os.ReadFile(dst); err == nil {
		// Reuse only what still decodes to the same bytes: a new checkpoint must not inherit old damage.
		if _, derr := s.codec.Decode(digest, raw); derr == nil {
			return int64(len(raw)), true, nil
		} else if !s.codec.KeyTrusted() {
			return 0, false, uerr.Integrity("stored chunk "+digest+" is damaged or was written with another key", derr)
		}
		_ = os.Chmod(dst, 0o600) // Windows does not replace read-only files
	}

	encoded, err := s.codec.Encode(digest, plaintext)
	if err != nil {
		return 0, false, err
	}

	parent := filepath.Dir(dst)
	if err := os.MkdirAll(parent, 0o700); err != nil {
		return 0, false, uerr.IO("create shard directory "+parent, err)
	}

	tmpDir := filepath.Join(s.root, ".tmp")
	tmp, err := os.CreateTemp(tmpDir, "chunk-*")
	if err != nil {
		return 0, false, uerr.IO("create temp chunk file", err)
	}
	tmpPath := tmp.Name()
	cleanup := true
	defer func() {
		if cleanup {
			_ = os.Remove(tmpPath)
		}
	}()

	if _, err := tmp.Write(encoded); err != nil {
		_ = tmp.Close()
		return 0, false, uerr.IO("write temp chunk file", err)
	}
	if err := tmp.Sync(); err != nil {
		_ = tmp.Close()
		return 0, false, uerr.IO("fsync temp chunk file", err)
	}
	if err := tmp.Close(); err != nil {
		return 0, false, uerr.IO("close temp chunk file", err)
	}

	if err := os.Rename(tmpPath, dst); err != nil {
		// A concurrent writer may have stored the identical chunk first.
		if raw, rerr := os.ReadFile(dst); rerr == nil {
			if _, derr := s.codec.Decode(digest, raw); derr == nil {
				return int64(len(raw)), true, nil
			}
		}
		return 0, false, uerr.IO(fmt.Sprintf("commit chunk %s", digest), err)
	}
	cleanup = false

	// Apply read-only WORM bit on POSIX/Windows (best effort; non-fatal if filesystem ignores it).
	_ = os.Chmod(dst, 0o444)
	return int64(len(encoded)), false, nil
}

func (s *LocalStore) GetChunk(ctx context.Context, digest string) ([]byte, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	p, err := s.chunkPath(digest)
	if err != nil {
		return nil, err
	}
	raw, err := os.ReadFile(p)
	if err != nil {
		if os.IsNotExist(err) {
			return nil, uerr.Integrity("missing CAS chunk "+digest, err)
		}
		return nil, uerr.IO("read CAS chunk "+digest, err)
	}
	return s.codec.Decode(digest, raw)
}

func (s *LocalStore) HasChunk(ctx context.Context, digest string) (bool, error) {
	if err := ctx.Err(); err != nil {
		return false, err
	}
	p, err := s.chunkPath(digest)
	if err != nil {
		return false, err
	}
	info, err := os.Stat(p)
	if err != nil {
		if os.IsNotExist(err) {
			return false, nil
		}
		return false, uerr.IO("stat CAS chunk "+digest, err)
	}
	return !info.IsDir(), nil
}

func (s *LocalStore) DeleteChunk(ctx context.Context, digest string) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	p, err := s.chunkPath(digest)
	if err != nil {
		return err
	}
	if _, err := os.Stat(p); os.IsNotExist(err) {
		return nil
	}
	// On Windows, read-only attribute must be cleared before removal.
	if runtime.GOOS == "windows" {
		_ = os.Chmod(p, 0o600)
	} else {
		_ = os.Chmod(p, 0o600)
	}
	if err := os.Remove(p); err != nil && !os.IsNotExist(err) {
		return uerr.IO("delete CAS chunk "+digest, err)
	}
	return nil
}

func (s *LocalStore) ListChunks(ctx context.Context) ([]string, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	var digests []string
	err := filepath.WalkDir(s.root, func(p string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if err := ctx.Err(); err != nil {
			return err
		}
		if d.IsDir() {
			if filepath.Base(p) == ".tmp" && filepath.Dir(p) == s.root {
				return filepath.SkipDir
			}
			return nil
		}
		rel, rerr := filepath.Rel(s.root, p)
		if rerr != nil {
			return nil
		}
		parts := strings.Split(filepath.ToSlash(rel), "/")
		if len(parts) != 4 {
			return nil
		}
		candidate := parts[0] + ":" + parts[3]
		if _, _, perr := crypto.ParseDigest(candidate); perr == nil {
			digests = append(digests, candidate)
		}
		return nil
	})
	if err != nil {
		return nil, uerr.IO("list CAS chunks", err)
	}
	sort.Strings(digests)
	return digests, nil
}

// SetRetention marks the local chunk file read-only to harden against accidental overwrites.
func (s *LocalStore) SetRetention(ctx context.Context, digest string, retainUntil time.Time, mode string) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	p, err := s.chunkPath(digest)
	if err != nil {
		return err
	}
	if _, err := os.Stat(p); err != nil {
		return uerr.NotFoundf("chunk %s not found for retention lock", digest)
	}
	if err := os.Chmod(p, 0o444); err != nil {
		return uerr.IO("set read-only WORM bit on chunk "+digest, err)
	}
	return nil
}

func (s *LocalStore) Close() error {
	if s.codec != nil {
		s.codec.Close()
	}
	return nil
}
