package engine

import (
	"context"
	"encoding/hex"
	"fmt"
	"os"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/universal-recovery-engine/ure/internal/agent"
	"github.com/universal-recovery-engine/ure/internal/audit"
	"github.com/universal-recovery-engine/ure/internal/cas"
	"github.com/universal-recovery-engine/ure/internal/checkpoint"
	"github.com/universal-recovery-engine/ure/internal/config"
	"github.com/universal-recovery-engine/ure/internal/crypto"
	uerr "github.com/universal-recovery-engine/ure/internal/errors"
	"github.com/universal-recovery-engine/ure/internal/meta"
	"github.com/universal-recovery-engine/ure/internal/policy"
	"github.com/universal-recovery-engine/ure/internal/recovery"
	"github.com/universal-recovery-engine/ure/internal/resource"
	"github.com/universal-recovery-engine/ure/internal/saga"
	"github.com/universal-recovery-engine/ure/internal/version"
)

// Metrics stores atomic counters exposed in Prometheus exposition format.
type Metrics struct {
	CheckpointsCreated atomic.Int64
	RecoveriesExecuted atomic.Int64
	RecoveriesRolledBk atomic.Int64
	HealthFailures     atomic.Int64
	VerifyFailures     atomic.Int64
	HTTPRequests       atomic.Int64
}

// Engine is the unified URE core engine facade shared by CLI, HTTP REST, MCP, and Go SDK.
type Engine struct {
	Layout      config.Layout
	Config      *config.Config
	Store       meta.MetadataStore
	CAS         cas.ObjectStore
	Cipher      *crypto.EnvelopeCipher
	Audit       *audit.Ledger
	Checkpoints *checkpoint.Manager
	Recovery    *recovery.Orchestrator
	Saga        *saga.Manager
	Policy      *policy.Evaluator
	Agent       *agent.Guard
	Metrics     *Metrics

	mu sync.Mutex // serializes in-process mutations for concurrent HTTP/SDK callers
}

type InitOptions struct {
	StorageDir    string
	HashAlgo      string
	Cipher        string
	Compression   string
	RetainCount   int
	SymlinkPolicy string
	PostgresDSN   string
}

type StatusReport struct {
	Version         string `json:"version"`
	StorageDir      string `json:"storage_dir"`
	HashAlgo        string `json:"hash_algo"`
	Cipher          string `json:"cipher"`
	Compression     string `json:"compression"`
	MetadataBackend string `json:"metadata_backend"`
	CASBackend      string `json:"cas_backend"`
	ResourceCount   int    `json:"resource_count"`
	CheckpointCount int    `json:"checkpoint_count"`
	AuditEntries    int    `json:"audit_entries"`
	ActiveTxCount   int    `json:"active_tx_count"`
	PendingOps      int    `json:"pending_ops"`
	Healthy         bool   `json:"healthy"`
}

// Init creates a URE workspace at opts.StorageDir and returns the opened Engine. Repeating it with the
// same options opens the existing workspace unchanged; anything else is refused,
// because replacing the configuration (and its KDF salt) would make existing checkpoints unreadable.
func Init(ctx context.Context, opts InitOptions) (*Engine, error) {
	layout := config.NewLayout(opts.StorageDir)
	cfg := config.Default()
	cfg.StorageDir = layout.Root
	if opts.HashAlgo != "" {
		cfg.HashAlgo = opts.HashAlgo
	}
	if opts.Cipher != "" {
		cfg.Cipher = opts.Cipher
	}
	if opts.Compression != "" {
		cfg.Compression = opts.Compression
	}
	if opts.RetainCount > 0 {
		cfg.RetainCount = opts.RetainCount
	}
	if opts.SymlinkPolicy != "" {
		cfg.SymlinkPolicy = opts.SymlinkPolicy
	}
	if opts.PostgresDSN != "" {
		cfg.PostgresDSN = opts.PostgresDSN
	}
	if _, err := os.Stat(layout.ConfigPath()); err == nil {
		eng, err := Open(ctx, layout.Root)
		if err != nil {
			return nil, err
		}
		have := eng.Config
		differs := func(asked, have string) bool { return asked != "" && asked != have }
		if differs(opts.HashAlgo, have.HashAlgo) || differs(opts.Cipher, have.Cipher) || differs(opts.Compression, have.Compression) {
			_ = eng.Close()
			return nil, uerr.InvalidInputf("workspace %s is already initialized with hash=%s cipher=%s compression=%s",
				layout.Root, have.HashAlgo, have.Cipher, have.Compression)
		}
		return eng, nil
	}
	if err := cfg.Validate(); err != nil {
		return nil, err
	}
	if err := layout.EnsureDirs(); err != nil {
		return nil, err
	}
	if cfg.Cipher != crypto.CipherNone && cfg.KDFSaltHex == "" {
		salt, err := crypto.RandomHex(16)
		if err != nil {
			return nil, err
		}
		cfg.KDFSaltHex = salt
	}
	ec, err := crypto.NewEnvelopeCipher(cfg.Cipher, cfg.KDFSaltHex)
	if err != nil {
		return nil, err
	}
	if ec.Enabled() && ec.HasKey() {
		cfg.KeyCheck, err = ec.NewKeyCheck()
	}
	ec.Close()
	if err != nil {
		return nil, err
	}
	if err := config.Save(layout, cfg); err != nil {
		return nil, err
	}

	// Ensure a 0600 256-bit API token exists for `ure serve`.
	if _, err := os.Stat(layout.TokenPath()); os.IsNotExist(err) {
		tok, terr := crypto.GenerateToken()
		if terr != nil {
			return nil, terr
		}
		if werr := config.AtomicWriteFile(layout.TokenPath(), []byte(tok+"\n"), 0o600); werr != nil {
			return nil, werr
		}
	}

	eng, err := Open(ctx, layout.Root)
	if err != nil {
		return nil, err
	}
	if eng.Policy != nil {
		p, _ := eng.Policy.Get(ctx)
		if p != nil && opts.RetainCount > 0 {
			p.RetainCount = opts.RetainCount
			_ = eng.Policy.Set(ctx, *p)
		}
	}
	_, _ = eng.Audit.Log(ctx, "", "workspace.init", "system", map[string]any{
		"storage_dir": layout.Root,
		"hash_algo":   cfg.HashAlgo,
		"cipher":      cfg.Cipher,
		"compression": cfg.Compression,
	})
	return eng, nil
}

// Open opens an existing initialized URE workspace.
func Open(ctx context.Context, storageDir string) (*Engine, error) {
	layout := config.NewLayout(storageDir)
	cfg, err := config.Load(layout)
	if err != nil {
		return nil, err
	}
	if err := layout.EnsureDirs(); err != nil {
		return nil, err
	}

	ec, err := crypto.NewEnvelopeCipher(cfg.Cipher, cfg.KDFSaltHex)
	if err != nil {
		return nil, err
	}
	if err := checkKey(cfg, ec); err != nil {
		ec.Close()
		return nil, err
	}
	codec, err := cas.NewCodec(cfg.Compression, ec)
	if err != nil {
		ec.Close()
		return nil, err
	}

	var objStore cas.ObjectStore
	if cfg.S3 != nil && cfg.S3.Endpoint != "" && cfg.S3.Bucket != "" {
		s3s, serr := cas.NewS3Store(*cfg.S3, codec)
		if serr != nil {
			codec.Close()
			ec.Close()
			return nil, serr
		}
		objStore = s3s
	} else {
		ls, lerr := cas.NewLocalStore(layout.ObjectsDir(), codec)
		if lerr != nil {
			codec.Close()
			ec.Close()
			return nil, lerr
		}
		objStore = ls
	}

	var store meta.MetadataStore
	if cfg.PostgresDSN != "" {
		pgs, perr := meta.OpenPostgres(ctx, cfg.PostgresDSN)
		if perr != nil {
			_ = objStore.Close()
			ec.Close()
			return nil, perr
		}
		store = pgs
	} else {
		sq, serr := meta.OpenSQLite(layout.MetadataDBPath())
		if serr != nil {
			_ = objStore.Close()
			ec.Close()
			return nil, serr
		}
		store = sq
	}

	ledger := audit.NewLedger(store)
	pol := policy.NewEvaluator(store)
	chkMgr := checkpoint.NewManager(layout, cfg, store, objStore, ledger)
	recOrch := recovery.NewOrchestrator(layout, cfg, store, objStore, chkMgr, pol, ledger)
	sagaMgr := saga.NewManager(store, chkMgr, recOrch, ledger)
	guard := agent.NewGuard(store, chkMgr, recOrch, ledger)

	return &Engine{
		Layout:      layout,
		Config:      cfg,
		Store:       store,
		CAS:         objStore,
		Cipher:      ec,
		Audit:       ledger,
		Checkpoints: chkMgr,
		Recovery:    recOrch,
		Saga:        sagaMgr,
		Policy:      pol,
		Agent:       guard,
		Metrics:     &Metrics{},
	}, nil
}

// checkKey refuses a wrong key right away. Without a key the workspace still opens, for commands that
// do not read or write protected content.
func checkKey(cfg *config.Config, ec *crypto.EnvelopeCipher) error {
	if cfg.KeyCheck == "" || !ec.Enabled() || !ec.HasKey() {
		return nil
	}
	return ec.CheckKey(cfg.KeyCheck)
}

// OpenWithCipher opens an existing workspace injecting an explicit EnvelopeCipher (for embedded SDK / tests).
func OpenWithCipher(ctx context.Context, storageDir string, ec *crypto.EnvelopeCipher) (*Engine, error) {
	eng, err := Open(ctx, storageDir)
	if err != nil {
		return nil, err
	}
	if ec != nil {
		if err := checkKey(eng.Config, ec); err != nil {
			_ = eng.Close()
			return nil, err
		}
		eng.Cipher.Close()
		eng.Cipher = ec
		_ = eng.CAS.Close()
		codec, cerr := cas.NewCodec(eng.Config.Compression, ec)
		if cerr != nil {
			_ = eng.Store.Close()
			return nil, cerr
		}
		if eng.Config.S3 != nil && eng.Config.S3.Endpoint != "" && eng.Config.S3.Bucket != "" {
			s3s, serr := cas.NewS3Store(*eng.Config.S3, codec)
			if serr != nil {
				_ = eng.Store.Close()
				return nil, serr
			}
			eng.CAS = s3s
		} else {
			ls, lerr := cas.NewLocalStore(eng.Layout.ObjectsDir(), codec)
			if lerr != nil {
				_ = eng.Store.Close()
				return nil, lerr
			}
			eng.CAS = ls
		}
		eng.Checkpoints = checkpoint.NewManager(eng.Layout, eng.Config, eng.Store, eng.CAS, eng.Audit)
		eng.Recovery = recovery.NewOrchestrator(eng.Layout, eng.Config, eng.Store, eng.CAS, eng.Checkpoints, eng.Policy, eng.Audit)
		eng.Saga = saga.NewManager(eng.Store, eng.Checkpoints, eng.Recovery, eng.Audit)
		eng.Agent = agent.NewGuard(eng.Store, eng.Checkpoints, eng.Recovery, eng.Audit)
	}
	return eng, nil
}

func (e *Engine) Close() error {
	if e == nil {
		return nil
	}
	var firstErr error
	if e.CAS != nil {
		if err := e.CAS.Close(); err != nil && firstErr == nil {
			firstErr = err
		}
	}
	if e.Store != nil {
		if err := e.Store.Close(); err != nil && firstErr == nil {
			firstErr = err
		}
	}
	if e.Cipher != nil {
		e.Cipher.Close()
	}
	return firstErr
}

// WithWriteLock serializes mutating operations both in-process and cross-process via workspace.lock.
func (e *Engine) WithWriteLock(fn func() error) error {
	e.mu.Lock()
	defer e.mu.Unlock()
	lock, err := config.AcquireLock(e.Layout)
	if err != nil {
		return err
	}
	defer func() { _ = lock.Release() }()
	return fn()
}

// ResolveAPIToken reads the Bearer token from the specified env var (default URE_API_TOKEN)
// or `<storage>/api.token`, generating one if missing.
func (e *Engine) ResolveAPIToken(tokenEnv string) (string, error) {
	if tokenEnv == "" {
		tokenEnv = "URE_API_TOKEN"
	}
	if tok := strings.TrimSpace(os.Getenv(tokenEnv)); tok != "" {
		return tok, nil
	}
	raw, err := os.ReadFile(e.Layout.TokenPath())
	if err == nil {
		tok := strings.TrimSpace(string(raw))
		if tok != "" {
			return tok, nil
		}
	}
	tok, err := crypto.GenerateToken()
	if err != nil {
		return "", err
	}
	if err := config.AtomicWriteFile(e.Layout.TokenPath(), []byte(tok+"\n"), 0o600); err != nil {
		return "", err
	}
	return tok, nil
}

func (e *Engine) Status(ctx context.Context) (*StatusReport, error) {
	resources, err := e.Store.ListResources(ctx)
	if err != nil {
		return nil, err
	}
	cps, err := e.Store.ListCheckpoints(ctx)
	if err != nil {
		return nil, err
	}
	audits, err := e.Store.GetAllAudit(ctx)
	if err != nil {
		return nil, err
	}
	txs, err := e.Store.ListTransactions(ctx)
	if err != nil {
		return nil, err
	}
	activeTx := 0
	for _, tx := range txs {
		if tx.Status == "active" {
			activeTx++
		}
	}
	doc, err := e.Recovery.Doctor(ctx, false, "", "system")
	if err != nil {
		return nil, err
	}
	metaBackend := "sqlite"
	if e.Config.PostgresDSN != "" {
		metaBackend = "postgres"
	}
	casBackend := "local"
	if e.Config.S3 != nil && e.Config.S3.Endpoint != "" {
		casBackend = "s3"
	}
	return &StatusReport{
		Version:         version.Version,
		StorageDir:      e.Layout.Root,
		HashAlgo:        e.Config.HashAlgo,
		Cipher:          e.Config.Cipher,
		Compression:     e.Config.Compression,
		MetadataBackend: metaBackend,
		CASBackend:      casBackend,
		ResourceCount:   len(resources),
		CheckpointCount: len(cps),
		AuditEntries:    len(audits),
		ActiveTxCount:   activeTx,
		PendingOps:      len(doc.Findings),
		Healthy:         doc.Healthy,
	}, nil
}

// RedactResource hides the password inside a resource's DSN, for output to clients and agents.
func RedactResource(r meta.Resource) meta.Resource {
	r.DSN = crypto.ScrubString(r.DSN)
	return r
}

func (e *Engine) ListResourcesRedacted(ctx context.Context) ([]meta.Resource, error) {
	list, err := e.Store.ListResources(ctx)
	for i := range list {
		list[i] = RedactResource(list[i])
	}
	return list, err
}

func (e *Engine) AddResource(ctx context.Context, r meta.Resource, corrID, actor string) (*meta.Resource, error) {
	if err := resource.ValidateResource(&r, e.Layout.Root); err != nil {
		return nil, err
	}
	r.CreatedAt = time.Now().UTC().Format(time.RFC3339Nano)
	err := e.WithWriteLock(func() error {
		if uerr := e.Store.UpsertResource(ctx, r); uerr != nil {
			return uerr
		}
		_, _ = e.Audit.Log(ctx, corrID, "resource.add", actor, map[string]any{
			"id":   r.ID,
			"kind": r.Kind,
			"path": r.Path,
			"dsn":  r.DSN,
		})
		return nil
	})
	if err != nil {
		return nil, err
	}
	return &r, nil
}

func (e *Engine) RemoveResource(ctx context.Context, id, corrID, actor string) error {
	return e.WithWriteLock(func() error {
		if err := e.Store.DeleteResource(ctx, id); err != nil {
			return err
		}
		_, _ = e.Audit.Log(ctx, corrID, "resource.remove", actor, map[string]any{"id": id})
		return nil
	})
}

func (e *Engine) CreateCheckpoint(ctx context.Context, opts checkpoint.CreateOptions) (*meta.CheckpointRecord, *checkpoint.Manifest, error) {
	var rec *meta.CheckpointRecord
	var man *checkpoint.Manifest
	err := e.WithWriteLock(func() error {
		var cerr error
		rec, man, cerr = e.Checkpoints.Create(ctx, opts)
		return cerr
	})
	if err != nil {
		return nil, nil, err
	}
	e.Metrics.CheckpointsCreated.Add(1)
	return rec, man, nil
}

// The methods below take the write lock and audit changes that the lower layers do not.

func (e *Engine) AddCompensation(ctx context.Context, txID, name, kind, target, method, payload, corrID, actor string) (*meta.CompensationRecord, error) {
	var c *meta.CompensationRecord
	err := e.WithWriteLock(func() error {
		var cerr error
		if c, cerr = e.Saga.AddCompensation(ctx, txID, name, kind, target, method, payload); cerr != nil {
			return cerr
		}
		_, cerr = e.Audit.Log(ctx, corrID, "tx.compensate", actor, map[string]any{"tx_id": txID, "name": name, "kind": kind, "target": crypto.ScrubString(target)})
		return cerr
	})
	return c, err
}

func (e *Engine) CommitTransaction(ctx context.Context, txID, corrID, actor string) (*meta.TransactionRecord, error) {
	var tx *meta.TransactionRecord
	err := e.WithWriteLock(func() error {
		var cerr error
		tx, cerr = e.Saga.Commit(ctx, txID, corrID, actor)
		return cerr
	})
	return tx, err
}

func (e *Engine) SetPolicy(ctx context.Context, p meta.Policy, corrID, actor string) error {
	return e.WithWriteLock(func() error {
		before, err := e.Policy.Get(ctx)
		if err != nil {
			return err
		}
		if err := e.Policy.Set(ctx, p); err != nil {
			return err
		}
		_, err = e.Audit.Log(ctx, corrID, "policy.set", actor, map[string]any{"before": before, "after": p})
		return err
	})
}

func (e *Engine) GC(ctx context.Context, dryRun bool, corrID, actor string) (*checkpoint.GCReport, error) {
	var rep *checkpoint.GCReport
	err := e.WithWriteLock(func() error {
		var gerr error
		rep, gerr = e.Checkpoints.GC(ctx, dryRun, corrID, actor)
		return gerr
	})
	return rep, err
}

func (e *Engine) Prune(ctx context.Context, dryRun bool, corrID, actor string) (*checkpoint.PruneReport, error) {
	var rep *checkpoint.PruneReport
	err := e.WithWriteLock(func() error {
		var perr error
		rep, perr = e.Checkpoints.Prune(ctx, dryRun, corrID, actor)
		return perr
	})
	return rep, err
}

func (e *Engine) DeleteCheckpoint(ctx context.Context, id, corrID, actor string) error {
	return e.WithWriteLock(func() error { return e.Checkpoints.Delete(ctx, id, corrID, actor) })
}

func (e *Engine) Doctor(ctx context.Context, heal bool, corrID, actor string) (*recovery.DoctorReport, error) {
	var rep *recovery.DoctorReport
	err := e.WithWriteLock(func() error {
		var derr error
		rep, derr = e.Recovery.Doctor(ctx, heal, corrID, actor)
		return derr
	})
	return rep, err
}

func (e *Engine) ExecuteRecovery(ctx context.Context, opts recovery.ExecuteOptions) (*recovery.ExecuteReport, error) {
	var rep *recovery.ExecuteReport
	err := e.WithWriteLock(func() error {
		var rerr error
		rep, rerr = e.Recovery.Execute(ctx, opts)
		return rerr
	})
	e.Metrics.RecoveriesExecuted.Add(1)
	if rep != nil && rep.RolledBack {
		e.Metrics.RecoveriesRolledBk.Add(1)
	}
	if uerr.IsCode(err, uerr.CodeHealthCheckFailed) {
		e.Metrics.HealthFailures.Add(1)
	}
	return rep, err
}

func (e *Engine) VerifyCheckpoint(ctx context.Context, id, pubKeyPath string) (*checkpoint.VerifyReport, error) {
	rep, err := e.Checkpoints.Verify(ctx, id, pubKeyPath)
	if err != nil {
		e.Metrics.VerifyFailures.Add(1)
	}
	return rep, err
}

func (e *Engine) PrometheusMetrics(ctx context.Context) string {
	st, _ := e.Status(ctx)
	resCount, cpCount, auditCount, pendingOps := 0, 0, 0, 0
	if st != nil {
		resCount = st.ResourceCount
		cpCount = st.CheckpointCount
		auditCount = st.AuditEntries
		pendingOps = st.PendingOps
	}
	return fmt.Sprintf(
		"# HELP ure_resources_total Total registered protected resources.\n"+
			"# TYPE ure_resources_total gauge\n"+
			"ure_resources_total %d\n"+
			"# HELP ure_checkpoints_total Total stored checkpoints.\n"+
			"# TYPE ure_checkpoints_total gauge\n"+
			"ure_checkpoints_total %d\n"+
			"# HELP ure_audit_entries_total Total tamper-evident audit entries.\n"+
			"# TYPE ure_audit_entries_total gauge\n"+
			"ure_audit_entries_total %d\n"+
			"# HELP ure_pending_ops_total Non-terminal WAIJ operations detected.\n"+
			"# TYPE ure_pending_ops_total gauge\n"+
			"ure_pending_ops_total %d\n"+
			"# HELP ure_checkpoints_created_total Checkpoints created since process start.\n"+
			"# TYPE ure_checkpoints_created_total counter\n"+
			"ure_checkpoints_created_total %d\n"+
			"# HELP ure_recoveries_executed_total Recovery executions since process start.\n"+
			"# TYPE ure_recoveries_executed_total counter\n"+
			"ure_recoveries_executed_total %d\n"+
			"# HELP ure_recoveries_rolled_back_total Rolled-back recoveries since process start.\n"+
			"# TYPE ure_recoveries_rolled_back_total counter\n"+
			"ure_recoveries_rolled_back_total %d\n"+
			"# HELP ure_health_failures_total Post-recovery health check failures since process start.\n"+
			"# TYPE ure_health_failures_total counter\n"+
			"ure_health_failures_total %d\n"+
			"# HELP ure_verify_failures_total Checkpoint verification failures since process start.\n"+
			"# TYPE ure_verify_failures_total counter\n"+
			"ure_verify_failures_total %d\n"+
			"# HELP ure_http_requests_total HTTP API requests handled since process start.\n"+
			"# TYPE ure_http_requests_total counter\n"+
			"ure_http_requests_total %d\n",
		resCount, cpCount, auditCount, pendingOps,
		e.Metrics.CheckpointsCreated.Load(),
		e.Metrics.RecoveriesExecuted.Load(),
		e.Metrics.RecoveriesRolledBk.Load(),
		e.Metrics.HealthFailures.Load(),
		e.Metrics.VerifyFailures.Load(),
		e.Metrics.HTTPRequests.Load(),
	)
}

var _ = hex.EncodeToString
