package cas

import (
	"bytes"
	"context"
	"encoding/xml"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"

	"github.com/universal-recovery-engine/ure/internal/config"
	"github.com/universal-recovery-engine/ure/internal/crypto"
	uerr "github.com/universal-recovery-engine/ure/internal/errors"
)

func TestLocalStoreRoundtripBitFlipAndTraversal(t *testing.T) {
	ctx := context.Background()
	dir := t.TempDir()
	ec, _ := crypto.NewEnvelopeCipherWithPassphrase(crypto.CipherXChaCha20Poly1305, "cas-test-pass", nil)
	defer ec.Close()
	codec, err := NewCodec(CompressionZstd, ec)
	if err != nil {
		t.Fatalf("NewCodec: %v", err)
	}
	store, err := NewLocalStore(dir, codec)
	if err != nil {
		t.Fatalf("NewLocalStore: %v", err)
	}
	defer store.Close()

	// Compressible payload should shrink significantly.
	data := bytes.Repeat([]byte("deterministic recovery engine chunk "), 2000)
	digest, _ := crypto.DigestBytes(crypto.HashBLAKE2b256, data)

	stored, dedup, err := store.PutChunk(ctx, digest, data)
	if err != nil {
		t.Fatalf("PutChunk: %v", err)
	}
	if dedup || stored >= int64(len(data)) {
		t.Fatalf("expected compressed non-dedup write, got dedup=%t stored=%d raw=%d", dedup, stored, len(data))
	}
	_, dedup2, err := store.PutChunk(ctx, digest, data)
	if err != nil || !dedup2 {
		t.Fatalf("expected second PutChunk dedup=true, got err=%v dedup=%t", err, dedup2)
	}
	got, err := store.GetChunk(ctx, digest)
	if err != nil || !bytes.Equal(got, data) {
		t.Fatalf("GetChunk mismatch: err=%v", err)
	}
	list, err := store.ListChunks(ctx)
	if err != nil || len(list) != 1 || list[0] != digest {
		t.Fatalf("ListChunks unexpected: %v err=%v", list, err)
	}

	// Adversarial path traversal digest rejected.
	if _, err := store.HasChunk(ctx, "sha256:../../etc/passwd"); err == nil {
		t.Fatal("expected traversal digest error")
	}

	// Simulate disk bit-rot on the stored CAS object!
	algo, hexStr, _ := crypto.ParseDigest(digest)
	objPath := filepath.Join(dir, algo, hexStr[0:2], hexStr[2:4], hexStr)
	_ = os.Chmod(objPath, 0o600)
	raw, _ := os.ReadFile(objPath)
	raw[len(raw)-1] ^= 0xFF
	_ = os.WriteFile(objPath, raw, 0o444)

	if _, err := store.GetChunk(ctx, digest); err == nil {
		t.Fatal("expected bit-flipped chunk to fail integrity/AEAD verification")
	} else if uerr.ExitCodeFor(err) != uerr.ExitIntegrity {
		t.Fatalf("expected exit code 4 on bit-flip, got %d (%v)", uerr.ExitCodeFor(err), err)
	}

	if err := store.DeleteChunk(ctx, digest); err != nil {
		t.Fatalf("DeleteChunk: %v", err)
	}
	if has, _ := store.HasChunk(ctx, digest); has {
		t.Fatal("chunk still present after DeleteChunk")
	}
}

func TestS3StoreSigV4MockFullCycle(t *testing.T) {
	ctx := context.Background()
	var mu sync.Mutex
	objects := make(map[string][]byte)
	var sawSigV4, sawLockMode, sawRetainUntil, sawContentMD5 bool

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		auth := r.Header.Get("Authorization")
		if !strings.HasPrefix(auth, "AWS4-HMAC-SHA256 Credential=testkey/") {
			w.WriteHeader(http.StatusForbidden)
			_, _ = w.Write([]byte("missing SigV4 header"))
			return
		}
		mu.Lock()
		sawSigV4 = true
		mu.Unlock()

		key := strings.TrimPrefix(r.URL.Path, "/mybucket/")
		if r.Method == http.MethodGet && r.URL.Query().Get("list-type") == "2" {
			prefix := r.URL.Query().Get("prefix")
			type obj struct {
				Key string `xml:"Key"`
			}
			var contents []obj
			mu.Lock()
			for k := range objects {
				if strings.HasPrefix(k, prefix) {
					contents = append(contents, obj{Key: k})
				}
			}
			mu.Unlock()
			out, _ := xml.Marshal(struct {
				XMLName     xml.Name `xml:"ListBucketResult"`
				IsTruncated bool     `xml:"IsTruncated"`
				Contents    []obj    `xml:"Contents"`
			}{Contents: contents})
			w.Header().Set("Content-Type", "application/xml")
			_, _ = w.Write(out)
			return
		}

		switch r.Method {
		case http.MethodPut:
			if r.Header.Get("x-amz-object-lock-mode") == "COMPLIANCE" {
				sawLockMode = true
			}
			if r.Header.Get("x-amz-object-lock-retain-until-date") != "" {
				sawRetainUntil = true
			}
			if r.Header.Get("Content-MD5") != "" {
				sawContentMD5 = true
			}
			b, _ := io.ReadAll(r.Body)
			mu.Lock()
			objects[key] = b
			mu.Unlock()
			w.WriteHeader(http.StatusOK)

		case http.MethodHead:
			mu.Lock()
			_, ok := objects[key]
			mu.Unlock()
			if !ok {
				w.WriteHeader(http.StatusNotFound)
				return
			}
			w.WriteHeader(http.StatusOK)

		case http.MethodGet:
			mu.Lock()
			b, ok := objects[key]
			mu.Unlock()
			if !ok {
				w.WriteHeader(http.StatusNotFound)
				return
			}
			w.WriteHeader(http.StatusOK)
			_, _ = w.Write(b)

		case http.MethodDelete:
			mu.Lock()
			delete(objects, key)
			mu.Unlock()
			w.WriteHeader(http.StatusNoContent)

		default:
			w.WriteHeader(http.StatusMethodNotAllowed)
		}
	}))
	defer srv.Close()

	codec, err := NewCodec(CompressionZstd, nil)
	if err != nil {
		t.Fatalf("NewCodec: %v", err)
	}
	store, err := NewS3Store(config.S3Config{
		Endpoint:              srv.URL,
		Region:                "us-east-1",
		Bucket:                "mybucket",
		Prefix:                "prod",
		AccessKeyID:           "testkey",
		SecretAccessKey:       "testsecret",
		ForcePathStyle:        true,
		ObjectLockMode:        "COMPLIANCE",
		ObjectLockRetainHours: 48,
	}, codec)
	if err != nil {
		t.Fatalf("NewS3Store: %v", err)
	}
	defer store.Close()

	payload := []byte("s3 sigv4 object lock verified payload")
	digest, _ := crypto.DigestBytes(crypto.HashSHA256, payload)

	if has, err := store.HasChunk(ctx, digest); err != nil || has {
		t.Fatalf("expected missing chunk initially, got has=%t err=%v", has, err)
	}
	if _, dedup, err := store.PutChunk(ctx, digest, payload); err != nil || dedup {
		t.Fatalf("PutChunk S3 failed: dedup=%t err=%v", dedup, err)
	}
	if !sawSigV4 || !sawLockMode || !sawRetainUntil || !sawContentMD5 {
		t.Fatalf("missing expected S3 headers: sigv4=%t lock=%t retain=%t md5=%t",
			sawSigV4, sawLockMode, sawRetainUntil, sawContentMD5)
	}
	if has, err := store.HasChunk(ctx, digest); err != nil || !has {
		t.Fatalf("HasChunk after PUT failed: has=%t err=%v", has, err)
	}
	got, err := store.GetChunk(ctx, digest)
	if err != nil || !bytes.Equal(got, payload) {
		t.Fatalf("GetChunk S3 mismatch: err=%v", err)
	}
	listed, err := store.ListChunks(ctx)
	if err != nil || len(listed) != 1 || listed[0] != digest {
		t.Fatalf("ListChunks S3 unexpected: %v err=%v", listed, err)
	}
	if err := store.DeleteChunk(ctx, digest); err != nil {
		t.Fatalf("DeleteChunk S3 failed: %v", err)
	}
	if has, _ := store.HasChunk(ctx, digest); has {
		t.Fatal("chunk still present in S3 mock after DELETE")
	}
}
