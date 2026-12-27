package chunker

import (
	"crypto/sha256"
	"encoding/binary"
	"io"
	"math"
)

// Canonical FastCDC parameters per URE v1 specification.
const (
	MinSize = 16 * 1024  // 16 KiB
	AvgSize = 64 * 1024  // 64 KiB
	MaxSize = 256 * 1024 // 256 KiB

	// Normalized FastCDC masks for AvgSize = 64 KiB.
	// maskS has 17 set bits (stricter before AvgSize) and maskL has 15 set bits (looser after AvgSize).
	maskS uint64 = 0x0003590703530000
	maskL uint64 = 0x0000d90003530000
)

// Chunk represents a single content-defined chunk emitted by FastCDC.
type Chunk struct {
	Index  int
	Offset int64
	Data   []byte
}

// gearTable holds 256 deterministic pseudo-random 64-bit integers derived from a fixed seed.
var gearTable = buildGearTable()

func buildGearTable() [256]uint64 {
	var table [256]uint64
	seed := sha256.Sum256([]byte("universal-recovery-engine-fastcdc-gear-v1"))
	var ctr uint64
	for i := 0; i < 256; i++ {
		var buf [40]byte
		copy(buf[:32], seed[:])
		binary.LittleEndian.PutUint64(buf[32:], ctr)
		h := sha256.Sum256(buf[:])
		table[i] = binary.LittleEndian.Uint64(h[:8])
		ctr++
	}
	return table
}

// Chunker splits byte streams deterministically using Gear-hash FastCDC.
type Chunker struct {
	MinSize int
	AvgSize int
	MaxSize int
	MaskS   uint64
	MaskL   uint64
}

// Default returns a Chunker configured with the canonical URE FastCDC parameters.
func Default() *Chunker {
	return &Chunker{
		MinSize: MinSize,
		AvgSize: AvgSize,
		MaxSize: MaxSize,
		MaskS:   maskS,
		MaskL:   maskL,
	}
}

// cutPoint determines the next FastCDC boundary length in buf.
// Buffers smaller than AvgSize are always returned whole as a single chunk.
func (c *Chunker) cutPoint(buf []byte) int {
	n := len(buf)
	if n <= c.MinSize || n < c.AvgSize {
		return n
	}
	maxPos := c.MaxSize
	if n < maxPos {
		maxPos = n
	}
	normal := c.AvgSize
	if maxPos < normal {
		normal = maxPos
	}

	var fp uint64
	// Phase 1: from MinSize to normal (AvgSize) using stricter maskS.
	i := c.MinSize
	for ; i < normal; i++ {
		fp = (fp << 1) + gearTable[buf[i]]
		if (fp & c.MaskS) == 0 {
			return i + 1
		}
	}
	// Phase 2: from normal (AvgSize) to maxPos using looser maskL.
	for ; i < maxPos; i++ {
		fp = (fp << 1) + gearTable[buf[i]]
		if (fp & c.MaskL) == 0 {
			return i + 1
		}
	}
	return maxPos
}

// SplitReader streams chunks from r with bounded O(MaxSize) memory.
// Note: Chunk.Data passed to fn is copied into its own slice so callers may retain it safely
// or process it across goroutines.
func (c *Chunker) SplitReader(r io.Reader, fn func(Chunk) error) error {
	buf := make([]byte, 0, c.MaxSize)
	scratch := make([]byte, c.MaxSize)
	var offset int64
	idx := 0
	eof := false

	for {
		for !eof && len(buf) < c.MaxSize {
			want := cap(buf) - len(buf)
			if want <= 0 {
				break
			}
			n, err := r.Read(scratch[:want])
			if n > 0 {
				buf = append(buf, scratch[:n]...)
			}
			if err == io.EOF {
				eof = true
				break
			}
			if err != nil {
				return err
			}
		}

		if len(buf) == 0 {
			return nil
		}

		// Single-chunk rule for files strictly smaller than AvgSize when EOF has been reached.
		var cut int
		if eof && offset == 0 && len(buf) < c.AvgSize {
			cut = len(buf)
		} else if eof && len(buf) <= c.MinSize {
			cut = len(buf)
		} else {
			cut = c.cutPoint(buf)
		}

		data := make([]byte, cut)
		copy(data, buf[:cut])
		if err := fn(Chunk{Index: idx, Offset: offset, Data: data}); err != nil {
			return err
		}
		offset += int64(cut)
		idx++

		rem := copy(buf, buf[cut:])
		buf = buf[:rem]
		if eof && len(buf) == 0 {
			return nil
		}
	}
}

// SplitBytes splits an in-memory slice deterministically using FastCDC.
func (c *Chunker) SplitBytes(data []byte) []Chunk {
	if len(data) == 0 {
		return nil
	}
	if len(data) < c.AvgSize {
		return []Chunk{{Index: 0, Offset: 0, Data: data}}
	}
	var chunks []Chunk
	var offset int64
	idx := 0
	pos := 0
	for pos < len(data) {
		cut := c.cutPoint(data[pos:])
		chunks = append(chunks, Chunk{
			Index:  idx,
			Offset: offset,
			Data:   data[pos : pos+cut],
		})
		pos += cut
		offset += int64(cut)
		idx++
	}
	return chunks
}

// ShannonEntropy computes the Shannon entropy of data in bits per byte (range 0.0..8.0).
func ShannonEntropy(data []byte) float64 {
	if len(data) == 0 {
		return 0.0
	}
	var freq [256]uint64
	for _, b := range data {
		freq[b]++
	}
	return entropyFromCounts(freq, uint64(len(data)))
}

// EntropyAccumulator computes exact streaming Shannon entropy across multiple chunks.
type EntropyAccumulator struct {
	freq  [256]uint64
	total uint64
}

func (e *EntropyAccumulator) Write(data []byte) {
	for _, b := range data {
		e.freq[b]++
	}
	e.total += uint64(len(data))
}

func (e *EntropyAccumulator) Sum() float64 {
	return entropyFromCounts(e.freq, e.total)
}

func (e *EntropyAccumulator) TotalBytes() uint64 {
	return e.total
}

func entropyFromCounts(freq [256]uint64, total uint64) float64 {
	if total == 0 {
		return 0.0
	}
	ft := float64(total)
	var h float64
	for _, c := range freq {
		if c == 0 {
			continue
		}
		p := float64(c) / ft
		h -= p * math.Log2(p)
	}
	if h < 0 {
		return 0
	}
	if h > 8 {
		return 8
	}
	return h
}
