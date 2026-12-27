package checkpoint

import (
	"encoding/json"
	"fmt"
	"os"
	"sort"
	"strings"

	"github.com/universal-recovery-engine/ure/internal/config"
	"github.com/universal-recovery-engine/ure/internal/crypto"
	uerr "github.com/universal-recovery-engine/ure/internal/errors"
	"github.com/universal-recovery-engine/ure/internal/resource"
)

const ManifestSchemaVersion = 1

// Manifest is the canonical, immutable Merkle-DAG manifest written to `<storage>/manifests/<id>.json`.
type Manifest struct {
	SchemaVersion   int                `json:"schema_version"`
	ID              string             `json:"id"`
	ParentID        string             `json:"parent_id,omitempty"`
	Label           string             `json:"label"`
	Tags            map[string]string  `json:"tags,omitempty"`
	CreatedAt       string             `json:"created_at"`
	HashAlgo        string             `json:"hash_algo"`
	Cipher          string             `json:"cipher"`
	Compression     string             `json:"compression"`
	MerkleRoot      string             `json:"merkle_root"`
	LogicalBytes    int64              `json:"logical_bytes"`
	StoredBytes     int64              `json:"stored_bytes"`
	DedupRatio      float64            `json:"dedup_ratio"`
	FileCount       int                `json:"file_count"`
	ChunkCount      int                `json:"chunk_count"`
	AvgEntropy      float64            `json:"avg_entropy"`
	WormRetainUntil string             `json:"worm_retain_until,omitempty"`
	Resources       []ResourceManifest `json:"resources"`
}

// ResourceManifest captures the state of a single registered resource in a checkpoint.
type ResourceManifest struct {
	ID         string      `json:"id"`
	Kind       string      `json:"kind"`
	RootPath   string      `json:"root_path"`
	SchemaHash string      `json:"schema_hash,omitempty"`
	Files      []FileEntry `json:"files"`
}

// FileEntry captures a single file or confined symlink with its ordered FastCDC chunks.
type FileEntry struct {
	RelPath       string     `json:"rel_path"`
	Size          int64      `json:"size"`
	Mode          uint32     `json:"mode"`
	ModTimeNano   int64      `json:"mod_time_nano"`
	IsSymlink     bool       `json:"is_symlink,omitempty"`
	SymlinkTarget string     `json:"symlink_target,omitempty"`
	ContentDigest string     `json:"content_digest,omitempty"`
	Entropy       float64    `json:"entropy"`
	Chunks        []ChunkRef `json:"chunks,omitempty"`
}

// ChunkRef points to an immutable content-addressed chunk in CAS.
type ChunkRef struct {
	Index  int    `json:"index"`
	Offset int64  `json:"offset"`
	Size   int64  `json:"size"`
	Digest string `json:"digest"`
}

// ComputeMerkleRoot calculates a deterministic binary Merkle tree root over sorted resources,
// sorted files, file metadata, and ordered FastCDC chunk digests.
func ComputeMerkleRoot(algo string, resources []ResourceManifest) (string, error) {
	sortedRes := make([]ResourceManifest, len(resources))
	copy(sortedRes, resources)
	sort.Slice(sortedRes, func(i, j int) bool { return sortedRes[i].ID < sortedRes[j].ID })

	var leaves []string
	for _, r := range sortedRes {
		files := make([]FileEntry, len(r.Files))
		copy(files, r.Files)
		sort.Slice(files, func(i, j int) bool { return files[i].RelPath < files[j].RelPath })

		resLeaf := fmt.Sprintf("RES|%s|%s|%s", r.ID, r.Kind, r.SchemaHash)
		rh, err := crypto.DigestBytes(algo, []byte(resLeaf))
		if err != nil {
			return "", err
		}
		leaves = append(leaves, rh)

		for _, f := range files {
			var chunkSpec strings.Builder
			for i, c := range f.Chunks {
				if i > 0 {
					chunkSpec.WriteByte(',')
				}
				fmt.Fprintf(&chunkSpec, "%d:%d:%d:%s", c.Index, c.Offset, c.Size, c.Digest)
			}
			fileLeaf := fmt.Sprintf("FILE|%s|%s|%d|%d|%t|%s|%s|%s",
				r.ID, f.RelPath, f.Size, f.Mode, f.IsSymlink, f.SymlinkTarget, f.ContentDigest, chunkSpec.String())
			fh, err := crypto.DigestBytes(algo, []byte(fileLeaf))
			if err != nil {
				return "", err
			}
			leaves = append(leaves, fh)
		}
	}

	if len(leaves) == 0 {
		return crypto.DigestBytes(algo, []byte("URE:EMPTY-MERKLE-TREE:v1"))
	}

	level := leaves
	for len(level) > 1 {
		next := make([]string, 0, (len(level)+1)/2)
		for i := 0; i < len(level); i += 2 {
			left := level[i]
			right := left
			if i+1 < len(level) {
				right = level[i+1]
			}
			node, err := crypto.DigestBytes(algo, []byte("NODE|"+left+"|"+right))
			if err != nil {
				return "", err
			}
			next = append(next, node)
		}
		level = next
	}
	return level[0], nil
}

// WriteManifest writes m canonically to path and returns the exact serialized bytes.
func WriteManifest(path string, m *Manifest) ([]byte, error) {
	// Ensure deterministic sorting before serializing.
	sort.Slice(m.Resources, func(i, j int) bool { return m.Resources[i].ID < m.Resources[j].ID })
	for i := range m.Resources {
		sort.Slice(m.Resources[i].Files, func(a, b int) bool {
			return m.Resources[i].Files[a].RelPath < m.Resources[i].Files[b].RelPath
		})
	}
	raw, err := json.MarshalIndent(m, "", "  ")
	if err != nil {
		return nil, uerr.Internal("marshal manifest", err)
	}
	raw = append(raw, '\n')
	if err := config.AtomicWriteFile(path, raw, 0o644); err != nil {
		return nil, err
	}
	return raw, nil
}

// ReadManifest loads a manifest JSON file and returns both parsed struct and raw bytes (for signature verification).
func ReadManifest(path string) (*Manifest, []byte, error) {
	raw, err := os.ReadFile(path)
	if err != nil {
		if os.IsNotExist(err) {
			return nil, nil, uerr.NotFoundf("manifest not found at %s", path)
		}
		return nil, nil, uerr.IO("read manifest "+path, err)
	}
	var m Manifest
	if err := json.Unmarshal(raw, &m); err != nil {
		return nil, nil, uerr.Integrity("corrupt manifest JSON at "+path, err)
	}
	// These IDs become directory names in staging and rehearsal sandboxes.
	for _, r := range m.Resources {
		if !resource.ValidResourceID(r.ID) {
			return nil, nil, uerr.Integrity(fmt.Sprintf("manifest %s contains the invalid resource id %q", path, r.ID), nil)
		}
	}
	return &m, raw, nil
}

// ReferencedChunks returns the deduplicated set of all CAS chunk digests referenced by m.
func (m *Manifest) ReferencedChunks() map[string]struct{} {
	set := make(map[string]struct{})
	for _, r := range m.Resources {
		for _, f := range r.Files {
			for _, c := range f.Chunks {
				set[c.Digest] = struct{}{}
			}
		}
	}
	return set
}
