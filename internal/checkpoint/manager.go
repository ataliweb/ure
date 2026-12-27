package checkpoint

import (
	"context"
	"crypto/ed25519"
	"fmt"
	"io"
	"math"
	"os"
	"path/filepath"
	"runtime"
	"sort"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/universal-recovery-engine/ure/internal/audit"
	"github.com/universal-recovery-engine/ure/internal/cas"
	"github.com/universal-recovery-engine/ure/internal/chunker"
	"github.com/universal-recovery-engine/ure/internal/config"
	"github.com/universal-recovery-engine/ure/internal/crypto"
	uerr "github.com/universal-recovery-engine/ure/internal/errors"
	"github.com/universal-recovery-engine/ure/internal/meta"
	"github.com/universal-recovery-engine/ure/internal/policy"
	"github.com/universal-recovery-engine/ure/internal/resource"
)

// Manager orchestrates checkpoint capture, lineage, diffing, verification, tagging, deletion, and GC.
type Manager struct {
	layout  config.Layout
	cfg     *config.Config
	store   meta.MetadataStore
	cas     cas.ObjectStore
	audit   *audit.Ledger
	chunker *chunker.Chunker
}

func NewManager(layout config.Layout, cfg *config.Config, store meta.MetadataStore, objStore cas.ObjectStore, ledger *audit.Ledger) *Manager {
	return &Manager{
		layout:  layout,
		cfg:     cfg,
		store:   store,
		cas:     objStore,
		audit:   ledger,
		chunker: chunker.Default(),
	}
}

type CreateOptions struct {
	Label              string
	Tags               map[string]string
	ParentID           string
	SignKeyPath        string
	WormHours          int
	ResourceIDs        []string
	AllowCorruptSQLite bool // Used strictly by recovery pre-safety checkpoints so corrupt DBs don't block recovery.
	CorrelationID      string
	Actor              string
}

type InspectResult struct {
	Record   *meta.CheckpointRecord `json:"record"`
	Manifest *Manifest              `json:"manifest"`
}

// DiffEntry describes a single changed file across a checkpoint diff.
type DiffEntry struct {
	ResourceID    string  `json:"resource_id"`
	RelPath       string  `json:"rel_path"`
	Status        string  `json:"status"` // added, modified, deleted
	BytesBefore   int64   `json:"bytes_before"`
	BytesAfter    int64   `json:"bytes_after"`
	EntropyBefore float64 `json:"entropy_before"`
	EntropyAfter  float64 `json:"entropy_after"`
	EntropyDelta  float64 `json:"entropy_delta"`
}

// DiffReport summarizes structural and Shannon-entropy differences between two states.
type DiffReport struct {
	BaseID               string      `json:"base_id"`
	TargetID             string      `json:"target_id"`
	Added                []DiffEntry `json:"added"`
	Modified             []DiffEntry `json:"modified"`
	Deleted              []DiffEntry `json:"deleted"`
	TotalChangedFiles    int         `json:"total_changed_files"`
	BytesDelta           int64       `json:"bytes_delta"`
	EntropyBefore        float64     `json:"entropy_before"`
	EntropyAfter         float64     `json:"entropy_after"`
	EntropyDelta         float64     `json:"entropy_delta"`
	MaxFileEntropyDelta  float64     `json:"max_file_entropy_delta"`
	BlastRadiusScore     float64     `json:"blast_radius_score"`
	EntropySpikeDetected bool        `json:"entropy_spike_detected"`
	ImmutableViolations  []string    `json:"immutable_violations,omitempty"`
}

// VerifyReport holds cryptographic verification outcomes for a checkpoint.
type VerifyReport struct {
	CheckpointID   string   `json:"checkpoint_id"`
	Valid          bool     `json:"valid"`
	MerkleValid    bool     `json:"merkle_valid"`
	SignatureValid *bool    `json:"signature_valid,omitempty"`
	VerifiedFiles  int      `json:"verified_files"`
	VerifiedChunks int      `json:"verified_chunks"`
	Errors         []string `json:"errors,omitempty"`
}

// GCReport summarizes safe mark-and-sweep garbage collection.
type GCReport struct {
	DryRun           bool     `json:"dry_run"`
	TotalChunks      int      `json:"total_chunks"`
	LiveChunks       int      `json:"live_chunks"`
	OrphanedChunks   int      `json:"orphaned_chunks"`
	DeletedChunks    int      `json:"deleted_chunks"`
	ProtectedWORM    int      `json:"protected_worm_checkpoints"`
	ReclaimedDigests []string `json:"reclaimed_digests,omitempty"`
}

func (m *Manager) Create(ctx context.Context, opts CreateOptions) (*meta.CheckpointRecord, *Manifest, error) {
	resources, err := m.store.ListResources(ctx)
	if err != nil {
		return nil, nil, err
	}
	if len(opts.ResourceIDs) > 0 {
		want := make(map[string]bool, len(opts.ResourceIDs))
		for _, id := range opts.ResourceIDs {
			want[id] = true
		}
		var filtered []meta.Resource
		for _, r := range resources {
			if want[r.ID] {
				filtered = append(filtered, r)
			}
		}
		resources = filtered
	}
	if len(resources) == 0 {
		return nil, nil, uerr.InvalidInput("no registered resources to checkpoint (run 'ure resource add')")
	}

	// Optional parent manifest for incremental reuse.
	var parentIndex map[string]FileEntry // key = resourceID + "\x00" + relPath
	parentID := opts.ParentID
	if parentID != "" {
		pm, _, perr := m.LoadManifest(ctx, parentID)
		if perr != nil {
			return nil, nil, perr
		}
		if pm.HashAlgo != m.cfg.HashAlgo {
			return nil, nil, uerr.InvalidInputf("parent checkpoint hash_algo %s differs from workspace %s", pm.HashAlgo, m.cfg.HashAlgo)
		}
		parentIndex = make(map[string]FileEntry)
		for _, rm := range pm.Resources {
			for _, f := range rm.Files {
				parentIndex[rm.ID+"\x00"+f.RelPath] = f
			}
		}
	}

	randSuffix, err := crypto.RandomHex(4)
	if err != nil {
		return nil, nil, err
	}
	now := time.Now().UTC()
	chkID := fmt.Sprintf("chk-%s-%s", now.Format("20060102T150405Z"), randSuffix)

	var wormUntil string
	var wormTime time.Time
	if opts.WormHours > 0 {
		wormTime = now.Add(time.Duration(opts.WormHours) * time.Hour)
		wormUntil = wormTime.Format(time.RFC3339Nano)
	}

	var totalLogical int64
	var totalStored int64
	var totalFiles int
	seenChunks := make(map[string]bool)
	var entropyWeightedSum float64
	var entropyWeightBytes int64
	var mu sync.Mutex

	resManifests := make([]ResourceManifest, 0, len(resources))

	for _, res := range resources {
		if err := ctx.Err(); err != nil {
			return nil, nil, err
		}
		switch res.Kind {
		case "sqlite":
			tmpSnap := filepath.Join(m.layout.StagingDir(), "snap-"+chkID+"-"+res.ID+".db")
			var snapPath string
			var schemaHash string
			info, serr := resource.SnapshotSQLite(ctx, res.Path, tmpSnap)
			if serr != nil {
				if !opts.AllowCorruptSQLite {
					return nil, nil, serr
				}
				// Preserve raw forensic bytes when capturing a pre-recovery safety point of a corrupt DB.
				if _, statErr := os.Stat(res.Path); statErr != nil {
					continue
				}
				snapPath = res.Path
				schemaHash = "forensic-raw"
			} else {
				snapPath = tmpSnap
				schemaHash = info.SchemaHash
			}
			fe, storedDelta, cerr := m.ingestFile(ctx, res.ID, filepath.Base(res.Path), snapPath, 0o644, now.UnixNano(), nil, seenChunks, &mu)
			if snapPath == tmpSnap {
				_ = os.Remove(tmpSnap)
			}
			if cerr != nil {
				return nil, nil, cerr
			}
			totalLogical += fe.Size
			totalStored += storedDelta
			totalFiles++
			if fe.Size > 0 {
				entropyWeightedSum += fe.Entropy * float64(fe.Size)
				entropyWeightBytes += fe.Size
			}
			resManifests = append(resManifests, ResourceManifest{
				ID:         res.ID,
				Kind:       res.Kind,
				RootPath:   res.Path,
				SchemaHash: schemaHash,
				Files:      []FileEntry{fe},
			})

		case "postgres":
			tmpSnap := filepath.Join(m.layout.StagingDir(), "snap-"+chkID+"-"+res.ID+".pg.json")
			info, serr := resource.SnapshotPostgres(ctx, res.DSN, tmpSnap, false)
			if serr != nil {
				return nil, nil, serr
			}
			name := filepath.Base(res.Path)
			if name == "" || name == "." {
				name = res.ID + ".pgdump.json"
			}
			fe, storedDelta, cerr := m.ingestFile(ctx, res.ID, name, tmpSnap, 0o600, now.UnixNano(), nil, seenChunks, &mu)
			_ = os.Remove(tmpSnap)
			if cerr != nil {
				return nil, nil, cerr
			}
			totalLogical += fe.Size
			totalStored += storedDelta
			totalFiles++
			if fe.Size > 0 {
				entropyWeightedSum += fe.Entropy * float64(fe.Size)
				entropyWeightBytes += fe.Size
			}
			resManifests = append(resManifests, ResourceManifest{
				ID:         res.ID,
				Kind:       res.Kind,
				RootPath:   res.Path,
				SchemaHash: info.SchemaHash,
				Files:      []FileEntry{fe},
			})

		default:
			rootDir, scanned, serr := resource.ScanResource(res, m.cfg.SymlinkPolicy)
			if serr != nil {
				return nil, nil, serr
			}
			entries := make([]FileEntry, len(scanned))

			// Parallel worker pool bounded by GOMAXPROCS.
			workers := runtime.GOMAXPROCS(0)
			if workers > 8 {
				workers = 8
			}
			if workers < 1 {
				workers = 1
			}
			type job struct {
				idx int
				sf  resource.ScannedFile
			}
			jobs := make(chan job, len(scanned))
			for i, sf := range scanned {
				jobs <- job{idx: i, sf: sf}
			}
			close(jobs)

			var firstErr error
			var errOnce sync.Once
			var wg sync.WaitGroup
			var localLogical int64
			var localStored int64
			var localFiles int64

			for w := 0; w < workers; w++ {
				wg.Add(1)
				go func() {
					defer wg.Done()
					for j := range jobs {
						if ctx.Err() != nil {
							errOnce.Do(func() { firstErr = ctx.Err() })
							return
						}
						if j.sf.IsSymlink {
							entries[j.idx] = FileEntry{
								RelPath:       j.sf.RelPath,
								Size:          0,
								Mode:          uint32(j.sf.Mode),
								ModTimeNano:   j.sf.ModTimeNano,
								IsSymlink:     true,
								SymlinkTarget: j.sf.SymlinkTarget,
							}
							atomic.AddInt64(&localFiles, 1)
							continue
						}
						fe, storedDelta, ierr := m.ingestFile(ctx, res.ID, j.sf.RelPath, j.sf.AbsPath, uint32(j.sf.Mode), j.sf.ModTimeNano, parentIndex, seenChunks, &mu)
						if ierr != nil {
							errOnce.Do(func() { firstErr = ierr })
							return
						}
						entries[j.idx] = fe
						atomic.AddInt64(&localLogical, fe.Size)
						atomic.AddInt64(&localStored, storedDelta)
						atomic.AddInt64(&localFiles, 1)
						if fe.Size > 0 {
							mu.Lock()
							entropyWeightedSum += fe.Entropy * float64(fe.Size)
							entropyWeightBytes += fe.Size
							mu.Unlock()
						}
					}
				}()
			}
			wg.Wait()
			if firstErr != nil {
				return nil, nil, firstErr
			}
			totalLogical += localLogical
			totalStored += localStored
			totalFiles += int(localFiles)

			resManifests = append(resManifests, ResourceManifest{
				ID:       res.ID,
				Kind:     res.Kind,
				RootPath: rootDir,
				Files:    entries,
			})
		}
	}

	sort.Slice(resManifests, func(i, j int) bool { return resManifests[i].ID < resManifests[j].ID })
	merkleRoot, err := ComputeMerkleRoot(m.cfg.HashAlgo, resManifests)
	if err != nil {
		return nil, nil, err
	}

	dedupRatio := 1.0
	if totalStored > 0 {
		dedupRatio = float64(totalLogical) / float64(totalStored)
	}
	avgEntropy := 0.0
	if entropyWeightBytes > 0 {
		avgEntropy = entropyWeightedSum / float64(entropyWeightBytes)
	}

	manifest := &Manifest{
		SchemaVersion:   ManifestSchemaVersion,
		ID:              chkID,
		ParentID:        parentID,
		Label:           opts.Label,
		Tags:            opts.Tags,
		CreatedAt:       now.Format(time.RFC3339Nano),
		HashAlgo:        m.cfg.HashAlgo,
		Cipher:          m.cfg.Cipher,
		Compression:     m.cfg.Compression,
		MerkleRoot:      merkleRoot,
		LogicalBytes:    totalLogical,
		StoredBytes:     totalStored,
		DedupRatio:      math.Round(dedupRatio*100) / 100,
		FileCount:       totalFiles,
		ChunkCount:      len(seenChunks),
		AvgEntropy:      math.Round(avgEntropy*10000) / 10000,
		WormRetainUntil: wormUntil,
		Resources:       resManifests,
	}

	mPath := m.layout.ManifestPath(chkID)
	rawManifest, err := WriteManifest(mPath, manifest)
	if err != nil {
		return nil, nil, err
	}

	signed := false
	keyFP := ""
	if opts.SignKeyPath != "" {
		priv, lerr := crypto.LoadPrivateKey(opts.SignKeyPath)
		if lerr != nil {
			_ = os.Remove(mPath)
			return nil, nil, lerr
		}
		sig := crypto.SignBytes(priv, rawManifest)
		if serr := crypto.SaveDetachedSignature(m.layout.ManifestSigPath(chkID), sig); serr != nil {
			_ = os.Remove(mPath)
			return nil, nil, serr
		}
		pub := priv.Public().(ed25519.PublicKey)
		keyFP = crypto.PublicKeyFingerprint(pub)
		signed = true
	}

	if opts.WormHours > 0 {
		if rc, ok := m.cas.(cas.RetentionCapable); ok {
			for d := range seenChunks {
				_ = rc.SetRetention(ctx, d, wormTime, "GOVERNANCE")
			}
		}
	}

	rec := &meta.CheckpointRecord{
		ID:              chkID,
		ParentID:        parentID,
		Label:           opts.Label,
		Tags:            opts.Tags,
		MerkleRoot:      merkleRoot,
		HashAlgo:        m.cfg.HashAlgo,
		Cipher:          m.cfg.Cipher,
		Compression:     m.cfg.Compression,
		LogicalBytes:    totalLogical,
		StoredBytes:     totalStored,
		DedupRatio:      manifest.DedupRatio,
		FileCount:       totalFiles,
		ChunkCount:      len(seenChunks),
		AvgEntropy:      manifest.AvgEntropy,
		Signed:          signed,
		KeyFingerprint:  keyFP,
		WormRetainUntil: wormUntil,
		ManifestPath:    mPath,
		CreatedAt:       manifest.CreatedAt,
	}
	if err := m.store.CreateCheckpoint(ctx, *rec); err != nil {
		return nil, nil, err
	}
	if m.audit != nil {
		_, _ = m.audit.Log(ctx, opts.CorrelationID, "checkpoint.create", opts.Actor, map[string]any{
			"checkpoint_id": chkID,
			"label":         opts.Label,
			"parent_id":     parentID,
			"merkle_root":   merkleRoot,
			"logical_bytes": totalLogical,
			"stored_bytes":  totalStored,
			"signed":        signed,
			"worm_until":    wormUntil,
		})
	}
	return rec, manifest, nil
}

func (m *Manager) ingestFile(
	ctx context.Context,
	resID, relPath, absPath string,
	mode uint32,
	modTimeNano int64,
	parentIndex map[string]FileEntry,
	seenChunks map[string]bool,
	mu *sync.Mutex,
) (FileEntry, int64, error) {
	// Fast incremental check: reuse parent chunks if size & mtime match and chunks still exist in CAS.
	if parentIndex != nil {
		if prev, ok := parentIndex[resID+"\x00"+relPath]; ok && !prev.IsSymlink && prev.ModTimeNano == modTimeNano {
			if fi, serr := os.Stat(absPath); serr == nil && fi.Size() == prev.Size {
				allPresent := true
				for _, c := range prev.Chunks {
					has, herr := m.cas.HasChunk(ctx, c.Digest)
					if herr != nil || !has {
						allPresent = false
						break
					}
				}
				if allPresent {
					mu.Lock()
					for _, c := range prev.Chunks {
						seenChunks[c.Digest] = true
					}
					mu.Unlock()
					return prev, 0, nil
				}
			}
		}
	}

	f, err := os.Open(absPath)
	if err != nil {
		return FileEntry{}, 0, uerr.IO("open file "+absPath, err)
	}
	defer f.Close()

	hasher, err := crypto.NewHasher(m.cfg.HashAlgo)
	if err != nil {
		return FileEntry{}, 0, err
	}
	var entAcc chunker.EntropyAccumulator
	var refs []ChunkRef
	var totalSize int64
	var storedDelta int64

	serr := m.chunker.SplitReader(f, func(ch chunker.Chunk) error {
		if err := ctx.Err(); err != nil {
			return err
		}
		hasher.Write(ch.Data)
		entAcc.Write(ch.Data)
		digest, derr := crypto.DigestBytes(m.cfg.HashAlgo, ch.Data)
		if derr != nil {
			return derr
		}
		sBytes, dedup, perr := m.cas.PutChunk(ctx, digest, ch.Data)
		if perr != nil {
			return perr
		}
		if !dedup {
			storedDelta += sBytes
		}
		mu.Lock()
		seenChunks[digest] = true
		mu.Unlock()

		refs = append(refs, ChunkRef{
			Index:  ch.Index,
			Offset: ch.Offset,
			Size:   int64(len(ch.Data)),
			Digest: digest,
		})
		totalSize += int64(len(ch.Data))
		return nil
	})
	if serr != nil {
		return FileEntry{}, 0, uerr.IO("chunk file "+absPath, serr)
	}

	contentDigest := fmt.Sprintf("%s:%x", m.cfg.HashAlgo, hasher.Sum(nil))
	return FileEntry{
		RelPath:       relPath,
		Size:          totalSize,
		Mode:          mode,
		ModTimeNano:   modTimeNano,
		ContentDigest: contentDigest,
		Entropy:       math.Round(entAcc.Sum()*10000) / 10000,
		Chunks:        refs,
	}, storedDelta, nil
}

func (m *Manager) LoadManifest(ctx context.Context, id string) (*Manifest, []byte, error) {
	rec, err := m.store.GetCheckpoint(ctx, id)
	if err != nil {
		return nil, nil, err
	}
	path := rec.ManifestPath
	if path == "" {
		path = m.layout.ManifestPath(id)
	}
	return ReadManifest(path)
}

func (m *Manager) List(ctx context.Context) ([]meta.CheckpointRecord, error) {
	return m.store.ListCheckpoints(ctx)
}

func (m *Manager) Inspect(ctx context.Context, id string) (*InspectResult, error) {
	rec, err := m.store.GetCheckpoint(ctx, id)
	if err != nil {
		return nil, err
	}
	man, _, err := ReadManifest(rec.ManifestPath)
	if err != nil {
		return nil, err
	}
	return &InspectResult{Record: rec, Manifest: man}, nil
}

func (m *Manager) Tag(ctx context.Context, id string, tags map[string]string, corrID, actor string) (*meta.CheckpointRecord, error) {
	rec, err := m.store.GetCheckpoint(ctx, id)
	if err != nil {
		return nil, err
	}
	if rec.Tags == nil {
		rec.Tags = make(map[string]string)
	}
	for k, v := range tags {
		rec.Tags[k] = v
	}
	if err := m.store.UpdateCheckpoint(ctx, *rec); err != nil {
		return nil, err
	}
	if m.audit != nil {
		_, _ = m.audit.Log(ctx, corrID, "checkpoint.tag", actor, map[string]any{
			"checkpoint_id": id,
			"tags":          tags,
		})
	}
	return rec, nil
}

func (m *Manager) Delete(ctx context.Context, id string, corrID, actor string) error {
	rec, err := m.store.GetCheckpoint(ctx, id)
	if err != nil {
		return err
	}
	if policy.IsWORMLocked(rec.WormRetainUntil, time.Now().UTC()) {
		return uerr.WORMLocked(fmt.Sprintf("checkpoint %s is WORM-locked until %s", id, rec.WormRetainUntil))
	}
	if err := m.store.DeleteCheckpoint(ctx, id); err != nil {
		return err
	}
	_ = os.Remove(rec.ManifestPath)
	_ = os.Remove(m.layout.ManifestSigPath(id))
	if m.audit != nil {
		_, _ = m.audit.Log(ctx, corrID, "checkpoint.delete", actor, map[string]any{
			"checkpoint_id": id,
		})
	}
	return nil
}

func (m *Manager) Verify(ctx context.Context, id, pubKeyPath string) (*VerifyReport, error) {
	rec, err := m.store.GetCheckpoint(ctx, id)
	if err != nil {
		return nil, err
	}
	report := &VerifyReport{
		CheckpointID: id,
		Valid:        true,
	}

	man, rawManifest, err := ReadManifest(rec.ManifestPath)
	if err != nil {
		report.Valid = false
		report.Errors = append(report.Errors, err.Error())
		return report, err
	}

	// 1. Recompute Merkle root and check against both manifest and DB index.
	recomputed, rerr := ComputeMerkleRoot(man.HashAlgo, man.Resources)
	if rerr != nil {
		report.Valid = false
		report.Errors = append(report.Errors, rerr.Error())
		return report, uerr.Integrity("failed to compute merkle root", rerr)
	}
	if recomputed != man.MerkleRoot || recomputed != rec.MerkleRoot {
		report.Valid = false
		report.MerkleValid = false
		msg := fmt.Sprintf("merkle root mismatch: manifest=%s db=%s computed=%s", man.MerkleRoot, rec.MerkleRoot, recomputed)
		report.Errors = append(report.Errors, msg)
	} else {
		report.MerkleValid = true
	}

	// 2. Signature verification (if pubKeyPath provided, policy requires it, or .sig exists).
	pol, _ := m.store.GetPolicy(ctx)
	sigPath := m.layout.ManifestSigPath(id)
	_, sigStatErr := os.Stat(sigPath)
	sigExists := sigStatErr == nil
	needSig := pubKeyPath != "" || (pol != nil && pol.RequireSigned) || sigExists || rec.Signed

	if needSig {
		sigOK := false
		keyPath := pubKeyPath
		if keyPath == "" {
			keyPath = m.layout.DefaultPubKey()
		}
		if !sigExists {
			report.Valid = false
			report.Errors = append(report.Errors, "missing detached signature file "+sigPath)
		} else {
			pub, lerr := crypto.LoadPublicKey(keyPath)
			if lerr != nil {
				report.Valid = false
				report.Errors = append(report.Errors, "load public key failed: "+lerr.Error())
			} else {
				sig, serr := crypto.LoadDetachedSignature(sigPath)
				if serr != nil {
					report.Valid = false
					report.Errors = append(report.Errors, serr.Error())
				} else if verr := crypto.VerifySignature(pub, rawManifest, sig); verr != nil {
					report.Valid = false
					report.Errors = append(report.Errors, verr.Error())
				} else {
					sigOK = true
				}
			}
		}
		report.SignatureValid = &sigOK
	}

	// 3. Verify every unique CAS chunk (decryption + decompression + digest re-verification).
	chunkSet := man.ReferencedChunks()
	digests := make([]string, 0, len(chunkSet))
	for d := range chunkSet {
		digests = append(digests, d)
	}
	sort.Strings(digests)

	workers := runtime.GOMAXPROCS(0)
	if workers > 8 {
		workers = 8
	}
	jobs := make(chan string, len(digests))
	for _, d := range digests {
		jobs <- d
	}
	close(jobs)

	var errMu sync.Mutex
	var verifiedChunks int64
	var wg sync.WaitGroup
	for w := 0; w < workers; w++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for d := range jobs {
				if _, gerr := m.cas.GetChunk(ctx, d); gerr != nil {
					errMu.Lock()
					report.Valid = false
					report.Errors = append(report.Errors, fmt.Sprintf("chunk %s: %v", d, gerr))
					errMu.Unlock()
					continue
				}
				atomic.AddInt64(&verifiedChunks, 1)
			}
		}()
	}
	wg.Wait()
	report.VerifiedChunks = int(verifiedChunks)
	report.VerifiedFiles = man.FileCount

	if !report.Valid {
		if report.SignatureValid != nil && !*report.SignatureValid && len(report.Errors) == 1 {
			return report, uerr.Signature(report.Errors[0], nil)
		}
		return report, uerr.Integrity(strings.Join(report.Errors, "; "), nil)
	}
	return report, nil
}

// Diff compares baseID against either another checkpoint ID or "working" (live registered resources).
func (m *Manager) Diff(ctx context.Context, baseID, targetIDOrWorking string) (*DiffReport, error) {
	if targetIDOrWorking == "" {
		targetIDOrWorking = "working"
	}
	baseMan, _, err := m.LoadManifest(ctx, baseID)
	if err != nil {
		return nil, err
	}

	type fileSnapshot struct {
		resID         string
		relPath       string
		size          int64
		contentDigest string
		isSymlink     bool
		symlinkTarget string
		entropy       float64
	}
	toMap := func(man *Manifest) map[string]fileSnapshot {
		mp := make(map[string]fileSnapshot)
		for _, r := range man.Resources {
			for _, f := range r.Files {
				mp[r.ID+"\x00"+f.RelPath] = fileSnapshot{
					resID:         r.ID,
					relPath:       f.RelPath,
					size:          f.Size,
					contentDigest: f.ContentDigest,
					isSymlink:     f.IsSymlink,
					symlinkTarget: f.SymlinkTarget,
					entropy:       f.Entropy,
				}
			}
		}
		return mp
	}

	baseMap := toMap(baseMan)
	targetMap := make(map[string]fileSnapshot)
	var targetAvgEntropy float64

	if targetIDOrWorking == "working" {
		resources, rerr := m.store.ListResources(ctx)
		if rerr != nil {
			return nil, rerr
		}
		var entSum float64
		var entBytes int64
		for _, res := range resources {
			if res.Kind == "sqlite" {
				info, herr := os.Stat(res.Path)
				if herr != nil {
					continue
				}
				d, e, ferr := hashAndEntropyFile(m.cfg.HashAlgo, res.Path)
				if ferr != nil {
					continue
				}
				rel := filepath.Base(res.Path)
				targetMap[res.ID+"\x00"+rel] = fileSnapshot{
					resID:         res.ID,
					relPath:       rel,
					size:          info.Size(),
					contentDigest: d,
					entropy:       e,
				}
				entSum += e * float64(info.Size())
				entBytes += info.Size()
				continue
			}
			if res.Kind == "postgres" {
				// Copy base reference so postgres resources without live export aren't falsely flagged deleted.
				for k, v := range baseMap {
					if v.resID == res.ID {
						targetMap[k] = v
					}
				}
				continue
			}
			_, scanned, serr := resource.ScanResource(res, m.cfg.SymlinkPolicy)
			if serr != nil {
				return nil, serr
			}
			for _, sf := range scanned {
				if sf.IsSymlink {
					targetMap[res.ID+"\x00"+sf.RelPath] = fileSnapshot{
						resID:         res.ID,
						relPath:       sf.RelPath,
						isSymlink:     true,
						symlinkTarget: sf.SymlinkTarget,
					}
					continue
				}
				d, e, ferr := hashAndEntropyFile(m.cfg.HashAlgo, sf.AbsPath)
				if ferr != nil {
					return nil, ferr
				}
				targetMap[res.ID+"\x00"+sf.RelPath] = fileSnapshot{
					resID:         res.ID,
					relPath:       sf.RelPath,
					size:          sf.Size,
					contentDigest: d,
					entropy:       e,
				}
				if sf.Size > 0 {
					entSum += e * float64(sf.Size)
					entBytes += sf.Size
				}
			}
		}
		if entBytes > 0 {
			targetAvgEntropy = math.Round((entSum/float64(entBytes))*10000) / 10000
		}
	} else {
		tgtMan, _, terr := m.LoadManifest(ctx, targetIDOrWorking)
		if terr != nil {
			return nil, terr
		}
		targetMap = toMap(tgtMan)
		targetAvgEntropy = tgtMan.AvgEntropy
	}

	report := &DiffReport{
		BaseID:        baseID,
		TargetID:      targetIDOrWorking,
		Added:         []DiffEntry{},
		Modified:      []DiffEntry{},
		Deleted:       []DiffEntry{},
		EntropyBefore: baseMan.AvgEntropy,
		EntropyAfter:  targetAvgEntropy,
		EntropyDelta:  math.Round((targetAvgEntropy-baseMan.AvgEntropy)*10000) / 10000,
	}

	var changedPaths []string
	var maxFileDelta float64

	for key, tv := range targetMap {
		bv, exists := baseMap[key]
		if !exists {
			report.Added = append(report.Added, DiffEntry{
				ResourceID:   tv.resID,
				RelPath:      tv.relPath,
				Status:       "added",
				BytesAfter:   tv.size,
				EntropyAfter: tv.entropy,
				EntropyDelta: tv.entropy,
			})
			report.BytesDelta += tv.size
			changedPaths = append(changedPaths, tv.relPath)
			continue
		}
		if bv.size != tv.size || bv.contentDigest != tv.contentDigest || bv.isSymlink != tv.isSymlink || bv.symlinkTarget != tv.symlinkTarget {
			ed := math.Round((tv.entropy-bv.entropy)*10000) / 10000
			if ed > maxFileDelta {
				maxFileDelta = ed
			}
			report.Modified = append(report.Modified, DiffEntry{
				ResourceID:    tv.resID,
				RelPath:       tv.relPath,
				Status:        "modified",
				BytesBefore:   bv.size,
				BytesAfter:    tv.size,
				EntropyBefore: bv.entropy,
				EntropyAfter:  tv.entropy,
				EntropyDelta:  ed,
			})
			report.BytesDelta += tv.size - bv.size
			changedPaths = append(changedPaths, tv.relPath)
		}
	}
	for key, bv := range baseMap {
		if _, exists := targetMap[key]; !exists {
			report.Deleted = append(report.Deleted, DiffEntry{
				ResourceID:    bv.resID,
				RelPath:       bv.relPath,
				Status:        "deleted",
				BytesBefore:   bv.size,
				EntropyBefore: bv.entropy,
				EntropyDelta:  -bv.entropy,
			})
			report.BytesDelta -= bv.size
			changedPaths = append(changedPaths, bv.relPath)
		}
	}

	sort.Slice(report.Added, func(i, j int) bool { return report.Added[i].RelPath < report.Added[j].RelPath })
	sort.Slice(report.Modified, func(i, j int) bool { return report.Modified[i].RelPath < report.Modified[j].RelPath })
	sort.Slice(report.Deleted, func(i, j int) bool { return report.Deleted[i].RelPath < report.Deleted[j].RelPath })

	report.TotalChangedFiles = len(report.Added) + len(report.Modified) + len(report.Deleted)
	report.MaxFileEntropyDelta = maxFileDelta

	pol, _ := m.store.GetPolicy(ctx)
	if pol != nil {
		report.ImmutableViolations = policy.CheckImmutableViolations(pol, changedPaths)
		if pol.MaxEntropyDelta > 0 && (report.EntropyDelta > pol.MaxEntropyDelta || report.MaxFileEntropyDelta > pol.MaxEntropyDelta) {
			report.EntropySpikeDetected = true
		}
	}

	// Deterministic blast-radius score in [0, 100].
	baseCount := len(baseMap)
	if baseCount < 1 {
		baseCount = 1
	}
	churnRatio := float64(len(report.Modified)+len(report.Added)) / float64(baseCount)
	delRatio := float64(len(report.Deleted)) / float64(baseCount)
	score := math.Min(40, churnRatio*30) + math.Min(40, delRatio*50)
	if report.MaxFileEntropyDelta > 0 {
		score += math.Min(20, (report.MaxFileEntropyDelta/3.0)*20)
	}
	if len(report.ImmutableViolations) > 0 {
		score = math.Min(100, score+25)
	}
	report.BlastRadiusScore = math.Round(math.Min(100, score)*100) / 100
	return report, nil
}

// GC performs safe mark-and-sweep garbage collection of unreferenced CAS chunks.
// Refuses to prune if an active ransomware entropy spike is detected against the latest checkpoint.
func (m *Manager) GC(ctx context.Context, dryRun bool, corrID, actor string) (*GCReport, error) {
	checkpoints, err := m.store.ListCheckpoints(ctx)
	if err != nil {
		return nil, err
	}
	pol, err := m.store.GetPolicy(ctx)
	if err != nil {
		return nil, err
	}

	// Entropy-spike ransomware tripwire: freeze pruning if working tree shows anomalous encryption!
	if len(checkpoints) > 0 && pol.MaxEntropyDelta > 0 {
		latest := checkpoints[0]
		if diff, derr := m.Diff(ctx, latest.ID, "working"); derr == nil {
			if diff.EntropySpikeDetected {
				return nil, uerr.Policy(fmt.Sprintf(
					"GC frozen by entropy-spike ransomware tripwire (delta=%.3f, max_file_delta=%.3f, threshold=%.3f)",
					diff.EntropyDelta, diff.MaxFileEntropyDelta, pol.MaxEntropyDelta,
				))
			}
		}
	}

	liveSet := make(map[string]struct{})
	protectedWORM := 0
	now := time.Now().UTC()
	for _, cp := range checkpoints {
		if policy.IsWORMLocked(cp.WormRetainUntil, now) {
			protectedWORM++
		}
		man, _, merr := ReadManifest(cp.ManifestPath)
		if merr != nil {
			return nil, uerr.Integrity("GC aborted: cannot read live manifest "+cp.ID, merr)
		}
		for d := range man.ReferencedChunks() {
			liveSet[d] = struct{}{}
		}
	}

	allChunks, err := m.cas.ListChunks(ctx)
	if err != nil {
		return nil, err
	}

	report := &GCReport{
		DryRun:        dryRun,
		TotalChunks:   len(allChunks),
		LiveChunks:    len(liveSet),
		ProtectedWORM: protectedWORM,
	}
	for _, d := range allChunks {
		if _, live := liveSet[d]; live {
			continue
		}
		report.OrphanedChunks++
		report.ReclaimedDigests = append(report.ReclaimedDigests, d)
		if !dryRun {
			if derr := m.cas.DeleteChunk(ctx, d); derr != nil {
				return nil, derr
			}
			report.DeletedChunks++
		}
	}
	if m.audit != nil {
		_, _ = m.audit.Log(ctx, corrID, "cas.gc", actor, map[string]any{
			"dry_run":         dryRun,
			"total_chunks":    report.TotalChunks,
			"live_chunks":     report.LiveChunks,
			"orphaned_chunks": report.OrphanedChunks,
			"deleted_chunks":  report.DeletedChunks,
		})
	}
	return report, nil
}

func hashAndEntropyFile(algo, path string) (string, float64, error) {
	f, err := os.Open(path)
	if err != nil {
		return "", 0, uerr.IO("open file for diff "+path, err)
	}
	defer f.Close()
	h, err := crypto.NewHasher(algo)
	if err != nil {
		return "", 0, err
	}
	var ent chunker.EntropyAccumulator
	buf := make([]byte, 64*1024)
	for {
		n, rerr := f.Read(buf)
		if n > 0 {
			h.Write(buf[:n])
			ent.Write(buf[:n])
		}
		if rerr != nil {
			if rerr == io.EOF {
				break
			}
			return "", 0, uerr.IO("read file for diff "+path, rerr)
		}
	}
	return fmt.Sprintf("%s:%x", algo, h.Sum(nil)), math.Round(ent.Sum()*10000) / 10000, nil
}
