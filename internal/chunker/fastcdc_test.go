package chunker

import (
	"bytes"
	"crypto/rand"
	"encoding/binary"
	"math"
	"testing"
)

func deterministicPayload(size int) []byte {
	buf := make([]byte, size)
	// Xorshift64* PRNG for fast, reproducible pseudo-random bytes across runs.
	var x uint64 = 0x9e3779b97f4a7c15
	for i := 0; i < size; i += 8 {
		x ^= x >> 12
		x ^= x << 25
		x ^= x >> 27
		v := x * 0x2545f4914f6cdd1d
		rem := size - i
		if rem >= 8 {
			binary.LittleEndian.PutUint64(buf[i:i+8], v)
		} else {
			var tmp [8]byte
			binary.LittleEndian.PutUint64(tmp[:], v)
			copy(buf[i:], tmp[:rem])
		}
	}
	return buf
}

func TestFastCDCDeterminismAndSmallFile(t *testing.T) {
	c := Default()

	// Files < 64 KiB must be emitted as a single chunk.
	small := deterministicPayload(40 * 1024)
	bs := c.SplitBytes(small)
	if len(bs) != 1 || len(bs[0].Data) != len(small) {
		t.Fatalf("expected single chunk for <64KiB payload, got %d chunks", len(bs))
	}
	var rs []Chunk
	if err := c.SplitReader(bytes.NewReader(small), func(ch Chunk) error {
		rs = append(rs, ch)
		return nil
	}); err != nil {
		t.Fatalf("SplitReader small: %v", err)
	}
	if len(rs) != 1 || !bytes.Equal(rs[0].Data, small) {
		t.Fatalf("SplitReader small mismatch")
	}

	// Large payload: SplitBytes and SplitReader must emit identical boundaries & bytes.
	large := deterministicPayload(4 * 1024 * 1024)
	bChunks := c.SplitBytes(large)
	if len(bChunks) < 16 {
		t.Fatalf("expected >=16 FastCDC chunks for 4MiB payload, got %d", len(bChunks))
	}
	var rChunks []Chunk
	if err := c.SplitReader(bytes.NewReader(large), func(ch Chunk) error {
		rChunks = append(rChunks, ch)
		return nil
	}); err != nil {
		t.Fatalf("SplitReader large: %v", err)
	}
	if len(bChunks) != len(rChunks) {
		t.Fatalf("chunk count mismatch: bytes=%d reader=%d", len(bChunks), len(rChunks))
	}
	var total int64
	for i := range bChunks {
		if bChunks[i].Offset != rChunks[i].Offset || !bytes.Equal(bChunks[i].Data, rChunks[i].Data) {
			t.Fatalf("chunk %d mismatch", i)
		}
		if i < len(bChunks)-1 && (len(bChunks[i].Data) < MinSize || len(bChunks[i].Data) > MaxSize) {
			t.Fatalf("chunk %d size %d outside [%d,%d]", i, len(bChunks[i].Data), MinSize, MaxSize)
		}
		total += int64(len(bChunks[i].Data))
	}
	if total != int64(len(large)) {
		t.Fatalf("total bytes mismatch: got %d want %d", total, len(large))
	}
}

func TestFastCDCDeduplicationOnShiftedLargeBuffer(t *testing.T) {
	c := Default()
	base := deterministicPayload(4 * 1024 * 1024)

	// Insert 137 bytes near the front to prove rolling boundaries resynchronize!
	insert := make([]byte, 137)
	for i := range insert {
		insert[i] = byte(i * 7)
	}
	modified := make([]byte, 0, len(base)+len(insert))
	modified = append(modified, base[:1024]...)
	modified = append(modified, insert...)
	modified = append(modified, base[1024:]...)

	baseChunks := c.SplitBytes(base)
	baseSet := make(map[string]int, len(baseChunks))
	for _, ch := range baseChunks {
		baseSet[string(ch.Data)] = len(ch.Data)
	}

	modChunks := c.SplitBytes(modified)
	var reusedBytes, totalBytes int64
	for _, ch := range modChunks {
		totalBytes += int64(len(ch.Data))
		if _, ok := baseSet[string(ch.Data)]; ok {
			reusedBytes += int64(len(ch.Data))
		}
	}
	ratio := float64(reusedBytes) / float64(totalBytes)
	if ratio < 0.90 {
		t.Fatalf("expected >90%% FastCDC chunk reuse after front insertion, got %.2f%% (%d/%d bytes)",
			ratio*100, reusedBytes, totalBytes)
	}
	t.Logf("FastCDC front-insert reuse: %.2f%% (%d/%d bytes)", ratio*100, reusedBytes, totalBytes)
}

func TestShannonEntropy(t *testing.T) {
	zeros := make([]byte, 64*1024)
	if h := ShannonEntropy(zeros); h != 0 {
		t.Fatalf("expected entropy 0 for zeros, got %f", h)
	}
	uniform := make([]byte, 256*100)
	for i := range uniform {
		uniform[i] = byte(i % 256)
	}
	if h := ShannonEntropy(uniform); math.Abs(h-8.0) > 1e-6 {
		t.Fatalf("expected entropy 8.0 for uniform bytes, got %f", h)
	}
	rnd := make([]byte, 128*1024)
	_, _ = rand.Read(rnd)
	if h := ShannonEntropy(rnd); h < 7.9 {
		t.Fatalf("expected high entropy >7.9 for CSPRNG bytes, got %f", h)
	}
	text := bytes.Repeat([]byte("configuration key = value\n"), 2000)
	if h := ShannonEntropy(text); h < 3.0 || h > 5.0 {
		t.Fatalf("unexpected entropy for plain text: %f", h)
	}
}

func BenchmarkFastCDC_4MB(b *testing.B) {
	c := Default()
	data := deterministicPayload(4 * 1024 * 1024)
	b.SetBytes(int64(len(data)))
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		chunks := c.SplitBytes(data)
		if len(chunks) == 0 {
			b.Fatal("no chunks")
		}
	}
}

func BenchmarkShannonEntropy_1MB(b *testing.B) {
	data := deterministicPayload(1024 * 1024)
	b.SetBytes(int64(len(data)))
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		_ = ShannonEntropy(data)
	}
}
