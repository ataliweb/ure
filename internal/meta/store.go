package meta

import (
	"context"
	"time"
)

// Resource represents an explicitly registered protected asset.
type Resource struct {
	ID        string   `json:"id"`
	Kind      string   `json:"kind"` // file, directory, sqlite, postgres, custom
	Path      string   `json:"path"`
	Excludes  []string `json:"excludes,omitempty"`
	DSN       string   `json:"dsn,omitempty"`
	CreatedAt string   `json:"created_at"`
}

// CheckpointRecord holds indexed checkpoint metadata stored in MetadataStore.
type CheckpointRecord struct {
	ID              string            `json:"id"`
	ParentID        string            `json:"parent_id,omitempty"`
	Label           string            `json:"label"`
	Tags            map[string]string `json:"tags,omitempty"`
	MerkleRoot      string            `json:"merkle_root"`
	HashAlgo        string            `json:"hash_algo"`
	Cipher          string            `json:"cipher"`
	Compression     string            `json:"compression"`
	LogicalBytes    int64             `json:"logical_bytes"`
	StoredBytes     int64             `json:"stored_bytes"`
	DedupRatio      float64           `json:"dedup_ratio"`
	FileCount       int               `json:"file_count"`
	ChunkCount      int               `json:"chunk_count"`
	AvgEntropy      float64           `json:"avg_entropy"`
	Signed          bool              `json:"signed"`
	KeyFingerprint  string            `json:"key_fingerprint,omitempty"`
	WormRetainUntil string            `json:"worm_retain_until,omitempty"`
	ManifestPath    string            `json:"manifest_path"`
	CreatedAt       string            `json:"created_at"`
}

// OperationRecord persists WAIJ operation state inside MetadataStore.
type OperationRecord struct {
	OpID                    string `json:"op_id"`
	Kind                    string `json:"kind"`
	TargetCheckpointID      string `json:"target_checkpoint_id,omitempty"`
	PreRecoveryCheckpointID string `json:"pre_recovery_checkpoint_id,omitempty"`
	State                   string `json:"state"`
	JournalPath             string `json:"journal_path"`
	Error                   string `json:"error,omitempty"`
	StartedAt               string `json:"started_at"`
	UpdatedAt               string `json:"updated_at"`
	CompletedAt             string `json:"completed_at,omitempty"`
}

// TransactionRecord represents a distributed saga recovery transaction.
type TransactionRecord struct {
	ID                   string `json:"id"`
	Label                string `json:"label"`
	IdempotencyKey       string `json:"idempotency_key,omitempty"`
	BaselineCheckpointID string `json:"baseline_checkpoint_id"`
	Status               string `json:"status"` // active, committed, aborted, failed
	Error                string `json:"error,omitempty"`
	CreatedAt            string `json:"created_at"`
	UpdatedAt            string `json:"updated_at"`
}

// CompensationRecord is an ordered compensating step attached to a transaction.
type CompensationRecord struct {
	ID        int64  `json:"id"`
	TxID      string `json:"tx_id"`
	Seq       int    `json:"seq"`
	Name      string `json:"name"`
	Kind      string `json:"kind"` // http, file_delete, sql
	Target    string `json:"target"`
	Method    string `json:"method,omitempty"`
	Payload   string `json:"payload,omitempty"`
	Status    string `json:"status"` // pending, executed, failed
	Error     string `json:"error,omitempty"`
	CreatedAt string `json:"created_at"`
}

// Policy defines deterministic safety, retention, signature, and entropy guardrails.
type Policy struct {
	RequireApproval    bool     `json:"require_approval"`
	MaxRecoveriesPerHr int      `json:"max_recoveries_per_hour"`
	RetainCount        int      `json:"retain_count"`
	RetainMaxAgeHours  int      `json:"retain_max_age_hours"`
	RequireSigned      bool     `json:"require_signed"`
	MaxEntropyDelta    float64  `json:"max_entropy_delta"`
	ImmutableGlobs     []string `json:"immutable_globs,omitempty"`
	UpdatedAt          string   `json:"updated_at"`
}

// DefaultPolicy returns safe, balanced default workspace policy settings.
func DefaultPolicy() Policy {
	return Policy{
		RequireApproval:    false,
		MaxRecoveriesPerHr: 60,
		RetainCount:        10,
		RetainMaxAgeHours:  0,
		RequireSigned:      false,
		MaxEntropyDelta:    1.5,
		UpdatedAt:          time.Now().UTC().Format(time.RFC3339Nano),
	}
}

// AuditEntry is a single row in the hash-chained tamper-evident audit ledger.
type AuditEntry struct {
	Seq           int64  `json:"seq"`
	Timestamp     string `json:"timestamp"`
	CorrelationID string `json:"correlation_id"`
	EventType     string `json:"event_type"`
	Actor         string `json:"actor"`
	DetailsJSON   string `json:"details_json"`
	PrevHash      string `json:"prev_hash"`
	EntryHash     string `json:"entry_hash"`
}

// PolicyRefusedPrefix starts the error of recoveries that policy refused before they did anything.
// They do not count towards max_recoveries_per_hour.
const PolicyRefusedPrefix = "policy refused: "

// MetadataStore abstracts SQLite WAL and PostgreSQL persistence backends.
type MetadataStore interface {
	Close() error

	UpsertResource(ctx context.Context, r Resource) error
	GetResource(ctx context.Context, id string) (*Resource, error)
	DeleteResource(ctx context.Context, id string) error
	ListResources(ctx context.Context) ([]Resource, error)

	CreateCheckpoint(ctx context.Context, cp CheckpointRecord) error
	GetCheckpoint(ctx context.Context, id string) (*CheckpointRecord, error)
	UpdateCheckpoint(ctx context.Context, cp CheckpointRecord) error
	DeleteCheckpoint(ctx context.Context, id string) error
	ListCheckpoints(ctx context.Context) ([]CheckpointRecord, error)

	UpsertOperation(ctx context.Context, op OperationRecord) error
	GetOperation(ctx context.Context, opID string) (*OperationRecord, error)
	ListOperations(ctx context.Context, limit int) ([]OperationRecord, error)
	CountRecoveriesSince(ctx context.Context, sinceRFC3339 string) (int, error)

	CreateTransaction(ctx context.Context, tx TransactionRecord) error
	GetTransaction(ctx context.Context, id string) (*TransactionRecord, error)
	GetTransactionByIdempotencyKey(ctx context.Context, key string) (*TransactionRecord, error)
	UpdateTransaction(ctx context.Context, tx TransactionRecord) error
	ListTransactions(ctx context.Context) ([]TransactionRecord, error)

	AddCompensation(ctx context.Context, c CompensationRecord) (*CompensationRecord, error)
	ListCompensations(ctx context.Context, txID string) ([]CompensationRecord, error)
	UpdateCompensation(ctx context.Context, c CompensationRecord) error

	GetPolicy(ctx context.Context) (*Policy, error)
	SetPolicy(ctx context.Context, p Policy) error

	AppendAudit(ctx context.Context, timestamp, correlationID, eventType, actor, detailsJSON string, hashFn func(seq int64, ts, eventType, actor, detailsJSON, prevHash string) string) (*AuditEntry, error)
	ListAudit(ctx context.Context, limit int) ([]AuditEntry, error)
	GetAllAudit(ctx context.Context) ([]AuditEntry, error)
}
