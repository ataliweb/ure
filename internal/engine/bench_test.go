package engine_test

import (
	"context"
	"encoding/binary"
	"os"
	"path/filepath"
	"testing"

	"github.com/universal-recovery-engine/ure/internal/checkpoint"
	"github.com/universal-recovery-engine/ure/internal/crypto"
	"github.com/universal-recovery-engine/ure/internal/engine"
	"github.com/universal-recovery-engine/ure/internal/meta"
	"github.com/universal-recovery-engine/ure/internal/recovery"
)

func makeBenchData(size int) []byte {
	buf := make([]byte, size)
	var x uint64 = 0xd1b54a32d192ed03
	for i := 0; i < size; i += 8 {
		x ^= x >> 12
		x ^= x << 25
		x ^= x >> 27
		v := x * 0x2545f4914f6cdd1d
		if size-i >= 8 {
			binary.LittleEndian.PutUint64(buf[i:i+8], v)
		}
	}
	return buf
}

func setupBenchWorkspace(b *testing.B, size int) (context.Context, string, *engine.Engine, string) {
	b.Helper()
	ctx := context.Background()
	base := b.TempDir()
	storage := filepath.Join(base, ".ure")
	dataDir := filepath.Join(base, "data")
	if err := os.MkdirAll(dataDir, 0o755); err != nil {
		b.Fatal(err)
	}
	filePath := filepath.Join(dataDir, "dataset.bin")
	if err := os.WriteFile(filePath, makeBenchData(size), 0o644); err != nil {
		b.Fatal(err)
	}
	eng, err := engine.Init(ctx, engine.InitOptions{
		StorageDir:  storage,
		HashAlgo:    crypto.HashSHA256,
		Cipher:      crypto.CipherNone,
		Compression: "zstd",
	})
	if err != nil {
		b.Fatal(err)
	}
	b.Cleanup(func() { _ = eng.Close() })
	if _, err := eng.AddResource(ctx, meta.Resource{ID: "bench", Kind: "directory", Path: dataDir}, "", "bench"); err != nil {
		b.Fatal(err)
	}
	return ctx, filePath, eng, storage
}

func BenchmarkCheckpointFull_2MB(b *testing.B) {
	const sz = 2 * 1024 * 1024
	b.SetBytes(sz)
	for i := 0; i < b.N; i++ {
		b.StopTimer()
		ctx, _, eng, _ := setupBenchWorkspace(b, sz)
		b.StartTimer()
		if _, _, err := eng.CreateCheckpoint(ctx, checkpoint.CreateOptions{Label: "full"}); err != nil {
			b.Fatal(err)
		}
	}
}

func BenchmarkCheckpointIncremental_2MB(b *testing.B) {
	const sz = 2 * 1024 * 1024
	ctx, _, eng, _ := setupBenchWorkspace(b, sz)
	base, _, err := eng.CreateCheckpoint(ctx, checkpoint.CreateOptions{Label: "base"})
	if err != nil {
		b.Fatal(err)
	}
	b.SetBytes(sz)
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		if _, _, err := eng.CreateCheckpoint(ctx, checkpoint.CreateOptions{Label: "inc", ParentID: base.ID}); err != nil {
			b.Fatal(err)
		}
	}
}

func BenchmarkVerify_2MB(b *testing.B) {
	const sz = 2 * 1024 * 1024
	ctx, _, eng, _ := setupBenchWorkspace(b, sz)
	cp, _, err := eng.CreateCheckpoint(ctx, checkpoint.CreateOptions{Label: "base"})
	if err != nil {
		b.Fatal(err)
	}
	b.SetBytes(sz)
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		if _, err := eng.VerifyCheckpoint(ctx, cp.ID, ""); err != nil {
			b.Fatal(err)
		}
	}
}

func BenchmarkRecover_2MB(b *testing.B) {
	const sz = 2 * 1024 * 1024
	ctx, _, eng, _ := setupBenchWorkspace(b, sz)
	cp, _, err := eng.CreateCheckpoint(ctx, checkpoint.CreateOptions{Label: "base"})
	if err != nil {
		b.Fatal(err)
	}
	b.SetBytes(sz)
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		if _, err := eng.ExecuteRecovery(ctx, recovery.ExecuteOptions{CheckpointID: cp.ID, SkipSafety: true}); err != nil {
			b.Fatal(err)
		}
	}
}
