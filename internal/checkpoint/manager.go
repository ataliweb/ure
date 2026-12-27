package checkpoint

import (
	"context"
	"crypto/ed25519"
	"errors"
	"fmt"
	"io"
	"math"
	"os"
	"path"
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

// StorageDir returns the root of the workspace, which is never part of a resource.
func (m *Manager) StorageDir() string { return m.layout.Root }

type CreateOptions struct {
	Label              string
	Tags               map[string]string
	ParentID           string
	SignKeyPath        string
	WormHours          int
	ResourceIDs        []string
	AllowMissing       bool // Skip resources whose path no longer exists (recovery safety checkpoints of deleted data).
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

// maxWormHours (100 years) keeps the retention time from overflowing into the past.
const maxWormHours = 100 * 366 * 24

func (m *Manager) Create(ctx context.Context, opts CreateOptions) (*meta.CheckpointRecord, *Manifest, error) {
	if opts.WormHours < 0 || opts.WormHours > maxWormHours {
		return nil, nil, uerr.InvalidInputf("worm_hours must be between 0 and %d", maxWormHours)
	}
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
				delete(want, r.ID)
			}
		}
		for id := range want {
			return nil, nil, uerr.NotFoundf("resource %q is not registered", id)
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
		if opts.AllowMissing && resourceMissing(res) {
			continue
		}
		switch res.Kind {
		case "sqlite":
			tmpSnap := filepath.Join(m.layout.StagingDir(), "snap-"+chkID+"-"+res.ID+".db")
			var snapPath string
			var schemaHash string
			dbMode := uint32(0o644)
			if fi, err := os.Stat(res.Path); err == nil {
				dbMode = uint32(fi.Mode().Perm())
			}
			info, serr := resource.SnapshotSQLite(ctx, res.Path, tmpSnap)
			if serr != nil {
				// Only damage justifies a raw copy. A locked database must stop the recovery instead: the
				// copy could be torn, and its application is still running.
				if !opts.AllowCorruptSQLite || !uerr.IsCode(serr, uerr.CodeIntegrity) {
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
			fe, storedDelta, cerr := m.ingestFile(ctx, res.ID, filepath.Base(res.Path), snapPath, dbMode, now.UnixNano(), nil, seenChunks, &mu)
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
			info, serr := resource.SnapshotPostgres(ctx, res.DSN, tmpSnap)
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
			rootDir, scanned, serr := resource.ScanResource(res, m.cfg.SymlinkPolicy, m.layout.Root)
			if serr != nil && opts.AllowMissing {
				// Untrusted code may have planted symlinks the policy refuses. They must not block the
				// recovery that removes them, so the safety checkpoint leaves symlinks out.
				if rootDir, scanned, serr = resource.ScanResource(res, resource.SymlinkAny, m.layout.Root); serr == nil {
					regular := scanned[:0]
					for _, sf := range scanned {
						if !sf.IsSymlink {
							regular = append(regular, sf)
						}
					}
					scanned = regular
				}
			}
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
				if err := rc.SetRetention(ctx, d, wormTime, "GOVERNANCE"); err != nil {
					_ = os.Remove(mPath)
					_ = os.Remove(m.layout.ManifestSigPath(chkID))
					return nil, nil, err
				}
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
					prev.Mode = mode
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

// LoadManifest reads the manifest of a recorded checkpoint. The path is derived from the workspace
// rather than taken from the record, so that a workspace which was moved keeps working.
func (m *Manager) LoadManifest(ctx context.Context, id string) (*Manifest, []byte, error) {
	if _, err := m.store.GetCheckpoint(ctx, id); err != nil {
		return nil, nil, err
	}
	man, raw, err := ReadManifest(m.layout.ManifestPath(id))
	if err == nil && man.ID != id {
		return nil, nil, uerr.Integrity(fmt.Sprintf("manifest of checkpoint %s belongs to %q", id, man.ID), nil)
	}
	return man, raw, err
}

func (m *Manager) List(ctx context.Context) ([]meta.CheckpointRecord, error) {
	return m.store.ListCheckpoints(ctx)
}

func (m *Manager) Inspect(ctx context.Context, id string) (*InspectResult, error) {
	rec, err := m.store.GetCheckpoint(ctx, id)
	if err != nil {
		return nil, err
	}
	man, _, err := m.LoadManifest(ctx, id)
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
	inUse, err := m.checkpointsInUse(ctx)
	if err != nil {
		return err
	}
	if why := inUse[id]; why != "" {
		return uerr.Policy(fmt.Sprintf("checkpoint %s is still needed by %s", id, why))
	}
	if err := m.store.DeleteCheckpoint(ctx, id); err != nil {
		return err
	}
	_ = os.Remove(m.layout.ManifestPath(id))
	_ = os.Remove(m.layout.ManifestSigPath(id))
	if m.audit != nil {
		_, _ = m.audit.Log(ctx, corrID, "checkpoint.delete", actor, map[string]any{
			"checkpoint_id": id,
		})
	}
	return nil
}

func (m *Manager) Verify(ctx context.Context, id, pubKeyPath string) (*VerifyReport, error) {
	pol, err := m.store.GetPolicy(ctx)
	if err != nil {
		return nil, err
	}
	return m.verify(ctx, id, pubKeyPath, pol.RequireSigned)
}

// VerifyOwnBaseline checks a checkpoint the engine captured itself for a guard session or transaction.
// Such baselines are unsigned, so require_signed does not apply; every other check does.
func (m *Manager) VerifyOwnBaseline(ctx context.Context, id string) (*VerifyReport, error) {
	return m.verify(ctx, id, "", false)
}

func (m *Manager) verify(ctx context.Context, id, pubKeyPath string, requireSigned bool) (*VerifyReport, error) {
	rec, err := m.store.GetCheckpoint(ctx, id)
	if err != nil {
		return nil, err
	}
	report := &VerifyReport{
		CheckpointID: id,
		Valid:        true,
	}

	man, rawManifest, err := m.LoadManifest(ctx, id)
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
	sigPath := m.layout.ManifestSigPath(id)
	_, sigStatErr := os.Stat(sigPath)
	sigExists := sigStatErr == nil
	needSig := pubKeyPath != "" || requireSigned || sigExists || rec.Signed

	if needSig {
		sigOK := false
		keyPath := pubKeyPath
		if keyPath == "" {
			keyPath = os.Getenv("URE_TRUSTED_PUBKEY")
		}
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

	if targetIDOrWorking == "working" {
		resources, rerr := m.store.ListResources(ctx)
		if rerr != nil {
			return nil, rerr
		}
		inBase := make(map[string]bool, len(baseMan.Resources))
		for _, r := range baseMan.Resources {
			inBase[r.ID] = true
		}
		for _, res := range resources {
			if !inBase[res.ID] {
				continue // the checkpoint says nothing about it, and a recovery would not touch it
			}
			if res.Kind == "sqlite" {
				if resourceMissing(res) {
					continue
				}
				// Checkpoints hold a consistent snapshot, not the raw file, so compare like with like.
				// A database that cannot be snapshotted is compared raw and shows up as modified.
				suffix, rerr := crypto.RandomHex(4)
				if rerr != nil {
					return nil, rerr
				}
				src := filepath.Join(m.layout.StagingDir(), "diff-"+suffix+".db")
				defer os.Remove(src)
				if _, serr := resource.SnapshotSQLite(ctx, res.Path, src); serr != nil {
					src = res.Path
				}
				info, herr := os.Stat(src)
				if herr != nil {
					return nil, uerr.IO("stat "+src, herr)
				}
				d, e, ferr := HashFile(m.cfg.HashAlgo, src)
				if ferr != nil {
					return nil, ferr
				}
				rel := filepath.Base(res.Path)
				targetMap[res.ID+"\x00"+rel] = fileSnapshot{
					resID:         res.ID,
					relPath:       rel,
					size:          info.Size(),
					contentDigest: d,
					entropy:       e,
				}
				continue
			}
			if res.Kind == "postgres" {
				suffix, rerr := crypto.RandomHex(4)
				if rerr != nil {
					return nil, rerr
				}
				src := filepath.Join(m.layout.StagingDir(), "diff-"+suffix+".pg.json")
				defer os.Remove(src)
				if _, serr := resource.SnapshotPostgres(ctx, res.DSN, src); serr != nil {
					return nil, serr
				}
				d, e, ferr := HashFile(m.cfg.HashAlgo, src)
				if ferr != nil {
					return nil, ferr
				}
				info, herr := os.Stat(src)
				if herr != nil {
					return nil, uerr.IO("stat "+src, herr)
				}
				for k, v := range baseMap {
					if v.resID == res.ID {
						v.size, v.contentDigest, v.entropy = info.Size(), d, e
						targetMap[k] = v
					}
				}
				continue
			}
			if resourceMissing(res) {
				continue // every checkpointed file is then reported as deleted
			}
			// Report whatever is there, including links the policy refuses, instead of failing on it.
			_, scanned, serr := resource.ScanResource(res, resource.SymlinkAny, m.layout.Root)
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
				d, e, ferr := HashFile(m.cfg.HashAlgo, sf.AbsPath)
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
			}
		}
	} else {
		tgtMan, _, terr := m.LoadManifest(ctx, targetIDOrWorking)
		if terr != nil {
			return nil, terr
		}
		targetMap = toMap(tgtMan)
	}
	// Only resources present on both sides are comparable: covering another resource is not a change.
	resourcesOf := func(files map[string]fileSnapshot) map[string]bool {
		ids := make(map[string]bool)
		for _, f := range files {
			ids[f.resID] = true
		}
		return ids
	}
	average := func(files map[string]fileSnapshot, other map[string]bool) float64 {
		var sum, bytes float64
		for _, f := range files {
			if other[f.resID] {
				sum += f.entropy * float64(f.size)
				bytes += float64(f.size)
			}
		}
		if bytes == 0 {
			return 0
		}
		return math.Round(sum/bytes*10000) / 10000
	}
	baseAvgEntropy := average(baseMap, resourcesOf(targetMap))
	targetAvgEntropy := average(targetMap, resourcesOf(baseMap))

	report := &DiffReport{
		BaseID:        baseID,
		TargetID:      targetIDOrWorking,
		Added:         []DiffEntry{},
		Modified:      []DiffEntry{},
		Deleted:       []DiffEntry{},
		EntropyBefore: baseAvgEntropy,
		EntropyAfter:  targetAvgEntropy,
		EntropyDelta:  math.Round((targetAvgEntropy-baseAvgEntropy)*10000) / 10000,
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

	maxFileDelta = math.Max(maxFileDelta, renamedEntropyDelta(report.Added, report.Deleted))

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

// renamedEntropyDelta finds files that were encrypted under a new name, which a comparison by path sees
// as one deleted and one added file: "a.txt" becoming "a.txt.locked" or "a.locked", or many files
// replaced by high-entropy ones with unrelated names.
func renamedEntropyDelta(added, deleted []DiffEntry) float64 {
	if len(added) == 0 || len(deleted) == 0 {
		return 0
	}
	stem := func(e DiffEntry) string {
		dir, base := path.Split(e.RelPath)
		name, _, _ := strings.Cut(strings.TrimLeft(base, "."), ".")
		return e.ResourceID + "\x00" + dir + name
	}
	before := make(map[string]float64, len(deleted))
	var sum float64
	for _, d := range deleted {
		k := stem(d)
		if old, ok := before[k]; !ok || d.EntropyBefore < old {
			before[k] = d.EntropyBefore
		}
		sum += d.EntropyBefore
	}
	mean := sum / float64(len(deleted))
	const minBytes = 512 // the entropy of very small files says nothing
	var maxDelta, addedSum float64
	high := 0
	for _, a := range added {
		if a.BytesAfter < minBytes {
			continue
		}
		if old, ok := before[stem(a)]; ok {
			maxDelta = math.Max(maxDelta, a.EntropyAfter-old)
		}
		if a.EntropyAfter > 7.5 {
			high++
			addedSum += a.EntropyAfter
		}
	}
	if len(deleted) >= 5 && high*2 >= len(deleted) {
		maxDelta = math.Max(maxDelta, addedSum/float64(high)-mean)
	}
	return math.Round(maxDelta*10000) / 10000
}

// checkEntropyTripwire refuses to discard data while the live files, or the newest checkpoint, look
// encrypted compared with older states. what names the refused operation.
func (m *Manager) checkEntropyTripwire(ctx context.Context, pol *meta.Policy, newest string, older []string, what string) error {
	if pol.MaxEntropyDelta <= 0 {
		return nil
	}
	check := func(base, target string) error {
		diff, err := m.Diff(ctx, base, target)
		if err != nil {
			return uerr.Wrap(uerr.CodeFor(err), uerr.ExitCodeFor(err), what+" refused: entropy tripwire could not be evaluated", err)
		}
		if diff.EntropySpikeDetected {
			return uerr.Policy(fmt.Sprintf(
				"%s frozen by entropy-spike ransomware tripwire (%s -> %s: delta=%.3f, max_file_delta=%.3f, threshold=%.3f)",
				what, base, target, diff.EntropyDelta, diff.MaxFileEntropyDelta, pol.MaxEntropyDelta,
			))
		}
		return nil
	}
	if err := check(newest, "working"); err != nil {
		return err
	}
	for _, id := range older {
		if err := check(id, newest); err != nil {
			return err
		}
	}
	return nil
}

// checkpointsInUse maps checkpoints that an unfinished transaction or recovery depends on to the reason.
func (m *Manager) checkpointsInUse(ctx context.Context) (map[string]string, error) {
	inUse := make(map[string]string)
	txs, err := m.store.ListTransactions(ctx)
	if err != nil {
		return nil, err
	}
	for _, tx := range txs {
		if tx.Status == "active" || tx.Status == "failed" {
			inUse[tx.BaselineCheckpointID] = "transaction " + tx.ID + " (" + tx.Status + ")"
		}
	}
	ops, err := m.store.ListOperations(ctx, math.MaxInt32)
	if err != nil {
		return nil, err
	}
	for _, op := range ops {
		if op.State == "COMMITTED" || op.State == "ROLLED_BACK" || strings.HasPrefix(op.Error, "superseded by ") {
			continue
		}
		reason := "unfinished recovery " + op.OpID + " (" + op.State + ")"
		inUse[op.TargetCheckpointID] = reason
		inUse[op.PreRecoveryCheckpointID] = reason
	}
	delete(inUse, "")
	return inUse, nil
}

// PruneReport lists the checkpoints that the retention policy removes and the ones it had to keep.
type PruneReport struct {
	DryRun    bool              `json:"dry_run"`
	Kept      int               `json:"kept"`
	Pruned    []string          `json:"pruned"`
	Protected map[string]string `json:"protected"`
}

// Prune applies the retention policy: the newest retain_count checkpoints always stay, and older ones
// are deleted once they exceed retain_max_age_hours (0 = no age requirement). WORM-locked checkpoints
// and those in use stay regardless. retain_count 0 disables pruning.
func (m *Manager) Prune(ctx context.Context, dryRun bool, corrID, actor string) (*PruneReport, error) {
	pol, err := m.store.GetPolicy(ctx)
	if err != nil {
		return nil, err
	}
	if pol.RetainCount <= 0 {
		return nil, uerr.InvalidInput("retention is disabled: set 'ure policy set --retain-count <n>' first")
	}
	cps, err := m.store.ListCheckpoints(ctx)
	if err != nil {
		return nil, err
	}
	inUse, err := m.checkpointsInUse(ctx)
	if err != nil {
		return nil, err
	}
	sort.SliceStable(cps, func(i, j int) bool { return cps[i].CreatedAt > cps[j].CreatedAt })
	now := time.Now().UTC()
	rep := &PruneReport{DryRun: dryRun, Pruned: []string{}, Protected: map[string]string{}}
	var candidates []string
	for i, cp := range cps {
		if i < pol.RetainCount {
			rep.Kept++
			continue
		}
		if pol.RetainMaxAgeHours > 0 {
			created, perr := time.Parse(time.RFC3339Nano, cp.CreatedAt)
			if perr != nil || now.Sub(created) < time.Duration(pol.RetainMaxAgeHours)*time.Hour {
				rep.Kept++
				continue
			}
		}
		why := inUse[cp.ID]
		if policy.IsWORMLocked(cp.WormRetainUntil, now) {
			why = "WORM-locked until " + cp.WormRetainUntil
		}
		if why != "" {
			rep.Kept++
			rep.Protected[cp.ID] = why
			continue
		}
		candidates = append(candidates, cp.ID)
	}
	if len(candidates) > 0 {
		// The newest checkpoint may already hold encrypted files, and these may be the last good copies.
		if err := m.checkEntropyTripwire(ctx, pol, cps[0].ID, candidates, "prune"); err != nil {
			return nil, err
		}
	}
	for _, id := range candidates {
		if !dryRun {
			if err := m.Delete(ctx, id, corrID, actor); err != nil {
				return rep, err
			}
		}
		rep.Pruned = append(rep.Pruned, id)
	}
	return rep, nil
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

	if len(checkpoints) > 0 {
		if err := m.checkEntropyTripwire(ctx, pol, checkpoints[0].ID, nil, "GC"); err != nil {
			return nil, err
		}
	}

	liveSet := make(map[string]struct{})
	protectedWORM := 0
	now := time.Now().UTC()
	for _, cp := range checkpoints {
		if policy.IsWORMLocked(cp.WormRetainUntil, now) {
			protectedWORM++
		}
		man, _, merr := m.LoadManifest(ctx, cp.ID)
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

// resourceMissing reports whether a file-based resource no longer exists on disk.
func resourceMissing(res meta.Resource) bool {
	if res.Kind == "postgres" {
		return false
	}
	_, err := os.Lstat(res.Path)
	return errors.Is(err, os.ErrNotExist)
}

// HashFile returns the digest and the Shannon entropy of a file.
func HashFile(algo, path string) (string, float64, error) {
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
