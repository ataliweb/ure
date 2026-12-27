package meta

import (
	"context"
	"database/sql"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"time"

	_ "modernc.org/sqlite"

	uerr "github.com/universal-recovery-engine/ure/internal/errors"
)

const GenesisHash = "0000000000000000000000000000000000000000000000000000000000000000"

// SQLiteStore implements MetadataStore on top of pure-Go modernc.org/sqlite in WAL mode.
type SQLiteStore struct {
	db   *sql.DB
	path string
}

func OpenSQLite(dbPath string) (*SQLiteStore, error) {
	if err := os.MkdirAll(filepath.Dir(dbPath), 0o700); err != nil {
		return nil, uerr.IO("create metadata db directory", err)
	}
	// Use URI pragmas required by the contract (WAL, busy_timeout=5000, foreign_keys=1).
	dsn := filepath.ToSlash(dbPath) + "?_pragma=journal_mode(WAL)&_pragma=busy_timeout(5000)&_pragma=foreign_keys(1)&_pragma=synchronous(NORMAL)"
	db, err := sql.Open("sqlite", dsn)
	if err != nil {
		return nil, uerr.IO("open sqlite metadata db", err)
	}
	// Single connection eliminates in-process SQLITE_BUSY contention while WAL allows concurrent readers.
	db.SetMaxOpenConns(1)
	db.SetMaxIdleConns(1)

	s := &SQLiteStore{db: db, path: dbPath}
	if err := s.migrate(context.Background()); err != nil {
		_ = db.Close()
		return nil, err
	}
	return s, nil
}

// DB exposes the underlying *sql.DB strictly for integrity/tamper testing within the module.
func (s *SQLiteStore) DB() *sql.DB { return s.db }

func (s *SQLiteStore) Close() error {
	if s == nil || s.db == nil {
		return nil
	}
	return s.db.Close()
}

func (s *SQLiteStore) migrate(ctx context.Context) error {
	stmts := []string{
		`CREATE TABLE IF NOT EXISTS resources (
			id TEXT PRIMARY KEY,
			kind TEXT NOT NULL,
			path TEXT NOT NULL,
			excludes_json TEXT NOT NULL DEFAULT '[]',
			dsn TEXT NOT NULL DEFAULT '',
			created_at TEXT NOT NULL
		);`,
		`CREATE TABLE IF NOT EXISTS checkpoints (
			id TEXT PRIMARY KEY,
			parent_id TEXT NOT NULL DEFAULT '',
			label TEXT NOT NULL DEFAULT '',
			tags_json TEXT NOT NULL DEFAULT '{}',
			merkle_root TEXT NOT NULL,
			hash_algo TEXT NOT NULL,
			cipher TEXT NOT NULL,
			compression TEXT NOT NULL,
			logical_bytes INTEGER NOT NULL DEFAULT 0,
			stored_bytes INTEGER NOT NULL DEFAULT 0,
			dedup_ratio REAL NOT NULL DEFAULT 1.0,
			file_count INTEGER NOT NULL DEFAULT 0,
			chunk_count INTEGER NOT NULL DEFAULT 0,
			avg_entropy REAL NOT NULL DEFAULT 0.0,
			signed INTEGER NOT NULL DEFAULT 0,
			key_fingerprint TEXT NOT NULL DEFAULT '',
			worm_retain_until TEXT NOT NULL DEFAULT '',
			manifest_path TEXT NOT NULL,
			created_at TEXT NOT NULL
		);`,
		`CREATE INDEX IF NOT EXISTS idx_checkpoints_created_at ON checkpoints(created_at DESC);`,
		`CREATE TABLE IF NOT EXISTS operations (
			op_id TEXT PRIMARY KEY,
			kind TEXT NOT NULL,
			target_checkpoint_id TEXT NOT NULL DEFAULT '',
			pre_recovery_checkpoint_id TEXT NOT NULL DEFAULT '',
			state TEXT NOT NULL,
			journal_path TEXT NOT NULL,
			error TEXT NOT NULL DEFAULT '',
			started_at TEXT NOT NULL,
			updated_at TEXT NOT NULL,
			completed_at TEXT NOT NULL DEFAULT ''
		);`,
		`CREATE INDEX IF NOT EXISTS idx_operations_started_at ON operations(started_at DESC);`,
		`CREATE TABLE IF NOT EXISTS transactions (
			id TEXT PRIMARY KEY,
			label TEXT NOT NULL DEFAULT '',
			idempotency_key TEXT NOT NULL DEFAULT '',
			baseline_checkpoint_id TEXT NOT NULL,
			status TEXT NOT NULL,
			error TEXT NOT NULL DEFAULT '',
			created_at TEXT NOT NULL,
			updated_at TEXT NOT NULL
		);`,
		`CREATE UNIQUE INDEX IF NOT EXISTS idx_transactions_idem ON transactions(idempotency_key) WHERE idempotency_key != '';`,
		`CREATE TABLE IF NOT EXISTS compensations (
			id INTEGER PRIMARY KEY AUTOINCREMENT,
			tx_id TEXT NOT NULL REFERENCES transactions(id) ON DELETE CASCADE,
			seq INTEGER NOT NULL,
			name TEXT NOT NULL,
			kind TEXT NOT NULL,
			target TEXT NOT NULL,
			method TEXT NOT NULL DEFAULT '',
			payload TEXT NOT NULL DEFAULT '',
			status TEXT NOT NULL,
			error TEXT NOT NULL DEFAULT '',
			created_at TEXT NOT NULL
		);`,
		`CREATE INDEX IF NOT EXISTS idx_compensations_tx_seq ON compensations(tx_id, seq);`,
		`CREATE TABLE IF NOT EXISTS policy (
			id INTEGER PRIMARY KEY CHECK (id = 1),
			policy_json TEXT NOT NULL,
			updated_at TEXT NOT NULL
		);`,
		`CREATE TABLE IF NOT EXISTS audit (
			seq INTEGER PRIMARY KEY,
			timestamp TEXT NOT NULL,
			correlation_id TEXT NOT NULL DEFAULT '',
			event_type TEXT NOT NULL,
			actor TEXT NOT NULL,
			details_json TEXT NOT NULL,
			prev_hash TEXT NOT NULL,
			entry_hash TEXT NOT NULL
		);`,
	}
	for _, stmt := range stmts {
		if _, err := s.db.ExecContext(ctx, stmt); err != nil {
			return uerr.IO("sqlite migrate", err)
		}
	}
	// Ensure default policy row exists.
	var cnt int
	if err := s.db.QueryRowContext(ctx, `SELECT COUNT(*) FROM policy WHERE id = 1`).Scan(&cnt); err != nil {
		return uerr.IO("check default policy row", err)
	}
	if cnt == 0 {
		def := DefaultPolicy()
		raw, _ := json.Marshal(def)
		if _, err := s.db.ExecContext(ctx, `INSERT INTO policy(id, policy_json, updated_at) VALUES (1, ?, ?)`, string(raw), def.UpdatedAt); err != nil {
			return uerr.IO("insert default policy", err)
		}
	}
	return nil
}

func (s *SQLiteStore) UpsertResource(ctx context.Context, r Resource) error {
	if r.CreatedAt == "" {
		r.CreatedAt = time.Now().UTC().Format(time.RFC3339Nano)
	}
	excl, err := json.Marshal(r.Excludes)
	if err != nil {
		return uerr.Internal("marshal excludes", err)
	}
	_, err = s.db.ExecContext(ctx, `
		INSERT INTO resources (id, kind, path, excludes_json, dsn, created_at)
		VALUES (?, ?, ?, ?, ?, ?)
		ON CONFLICT(id) DO UPDATE SET
			kind=excluded.kind,
			path=excluded.path,
			excludes_json=excluded.excludes_json,
			dsn=excluded.dsn`,
		r.ID, r.Kind, r.Path, string(excl), r.DSN, r.CreatedAt)
	if err != nil {
		return uerr.IO("upsert resource "+r.ID, err)
	}
	return nil
}

func (s *SQLiteStore) GetResource(ctx context.Context, id string) (*Resource, error) {
	var r Resource
	var excl string
	err := s.db.QueryRowContext(ctx, `SELECT id, kind, path, excludes_json, dsn, created_at FROM resources WHERE id = ?`, id).
		Scan(&r.ID, &r.Kind, &r.Path, &excl, &r.DSN, &r.CreatedAt)
	if err == sql.ErrNoRows {
		return nil, uerr.NotFoundf("resource %q not found", id)
	}
	if err != nil {
		return nil, uerr.IO("get resource "+id, err)
	}
	if excl != "" {
		_ = json.Unmarshal([]byte(excl), &r.Excludes)
	}
	return &r, nil
}

func (s *SQLiteStore) DeleteResource(ctx context.Context, id string) error {
	res, err := s.db.ExecContext(ctx, `DELETE FROM resources WHERE id = ?`, id)
	if err != nil {
		return uerr.IO("delete resource "+id, err)
	}
	n, _ := res.RowsAffected()
	if n == 0 {
		return uerr.NotFoundf("resource %q not found", id)
	}
	return nil
}

func (s *SQLiteStore) ListResources(ctx context.Context) ([]Resource, error) {
	rows, err := s.db.QueryContext(ctx, `SELECT id, kind, path, excludes_json, dsn, created_at FROM resources ORDER BY id ASC`)
	if err != nil {
		return nil, uerr.IO("list resources", err)
	}
	defer rows.Close()
	out := make([]Resource, 0)
	for rows.Next() {
		var r Resource
		var excl string
		if err := rows.Scan(&r.ID, &r.Kind, &r.Path, &excl, &r.DSN, &r.CreatedAt); err != nil {
			return nil, uerr.IO("scan resource", err)
		}
		if excl != "" {
			_ = json.Unmarshal([]byte(excl), &r.Excludes)
		}
		out = append(out, r)
	}
	return out, rows.Err()
}

func (s *SQLiteStore) CreateCheckpoint(ctx context.Context, cp CheckpointRecord) error {
	tagsRaw, _ := json.Marshal(cp.Tags)
	if cp.Tags == nil {
		tagsRaw = []byte("{}")
	}
	signedInt := 0
	if cp.Signed {
		signedInt = 1
	}
	_, err := s.db.ExecContext(ctx, `
		INSERT INTO checkpoints (
			id, parent_id, label, tags_json, merkle_root, hash_algo, cipher, compression,
			logical_bytes, stored_bytes, dedup_ratio, file_count, chunk_count, avg_entropy,
			signed, key_fingerprint, worm_retain_until, manifest_path, created_at
		) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`,
		cp.ID, cp.ParentID, cp.Label, string(tagsRaw), cp.MerkleRoot, cp.HashAlgo, cp.Cipher, cp.Compression,
		cp.LogicalBytes, cp.StoredBytes, cp.DedupRatio, cp.FileCount, cp.ChunkCount, cp.AvgEntropy,
		signedInt, cp.KeyFingerprint, cp.WormRetainUntil, cp.ManifestPath, cp.CreatedAt)
	if err != nil {
		return uerr.IO("create checkpoint record "+cp.ID, err)
	}
	return nil
}

func (s *SQLiteStore) GetCheckpoint(ctx context.Context, id string) (*CheckpointRecord, error) {
	var cp CheckpointRecord
	var tagsRaw string
	var signedInt int
	err := s.db.QueryRowContext(ctx, `
		SELECT id, parent_id, label, tags_json, merkle_root, hash_algo, cipher, compression,
			logical_bytes, stored_bytes, dedup_ratio, file_count, chunk_count, avg_entropy,
			signed, key_fingerprint, worm_retain_until, manifest_path, created_at
		FROM checkpoints WHERE id = ?`, id).Scan(
		&cp.ID, &cp.ParentID, &cp.Label, &tagsRaw, &cp.MerkleRoot, &cp.HashAlgo, &cp.Cipher, &cp.Compression,
		&cp.LogicalBytes, &cp.StoredBytes, &cp.DedupRatio, &cp.FileCount, &cp.ChunkCount, &cp.AvgEntropy,
		&signedInt, &cp.KeyFingerprint, &cp.WormRetainUntil, &cp.ManifestPath, &cp.CreatedAt)
	if err == sql.ErrNoRows {
		return nil, uerr.NotFoundf("checkpoint %q not found", id)
	}
	if err != nil {
		return nil, uerr.IO("get checkpoint "+id, err)
	}
	cp.Signed = signedInt != 0
	if tagsRaw != "" {
		_ = json.Unmarshal([]byte(tagsRaw), &cp.Tags)
	}
	return &cp, nil
}

func (s *SQLiteStore) UpdateCheckpoint(ctx context.Context, cp CheckpointRecord) error {
	tagsRaw, _ := json.Marshal(cp.Tags)
	if cp.Tags == nil {
		tagsRaw = []byte("{}")
	}
	signedInt := 0
	if cp.Signed {
		signedInt = 1
	}
	res, err := s.db.ExecContext(ctx, `
		UPDATE checkpoints SET label=?, tags_json=?, signed=?, key_fingerprint=?, worm_retain_until=?
		WHERE id=?`,
		cp.Label, string(tagsRaw), signedInt, cp.KeyFingerprint, cp.WormRetainUntil, cp.ID)
	if err != nil {
		return uerr.IO("update checkpoint "+cp.ID, err)
	}
	n, _ := res.RowsAffected()
	if n == 0 {
		return uerr.NotFoundf("checkpoint %q not found", cp.ID)
	}
	return nil
}

func (s *SQLiteStore) DeleteCheckpoint(ctx context.Context, id string) error {
	res, err := s.db.ExecContext(ctx, `DELETE FROM checkpoints WHERE id = ?`, id)
	if err != nil {
		return uerr.IO("delete checkpoint "+id, err)
	}
	n, _ := res.RowsAffected()
	if n == 0 {
		return uerr.NotFoundf("checkpoint %q not found", id)
	}
	return nil
}

func (s *SQLiteStore) ListCheckpoints(ctx context.Context) ([]CheckpointRecord, error) {
	rows, err := s.db.QueryContext(ctx, `
		SELECT id, parent_id, label, tags_json, merkle_root, hash_algo, cipher, compression,
			logical_bytes, stored_bytes, dedup_ratio, file_count, chunk_count, avg_entropy,
			signed, key_fingerprint, worm_retain_until, manifest_path, created_at
		FROM checkpoints ORDER BY created_at DESC, id DESC`)
	if err != nil {
		return nil, uerr.IO("list checkpoints", err)
	}
	defer rows.Close()
	out := make([]CheckpointRecord, 0)
	for rows.Next() {
		var cp CheckpointRecord
		var tagsRaw string
		var signedInt int
		if err := rows.Scan(
			&cp.ID, &cp.ParentID, &cp.Label, &tagsRaw, &cp.MerkleRoot, &cp.HashAlgo, &cp.Cipher, &cp.Compression,
			&cp.LogicalBytes, &cp.StoredBytes, &cp.DedupRatio, &cp.FileCount, &cp.ChunkCount, &cp.AvgEntropy,
			&signedInt, &cp.KeyFingerprint, &cp.WormRetainUntil, &cp.ManifestPath, &cp.CreatedAt); err != nil {
			return nil, uerr.IO("scan checkpoint", err)
		}
		cp.Signed = signedInt != 0
		if tagsRaw != "" {
			_ = json.Unmarshal([]byte(tagsRaw), &cp.Tags)
		}
		out = append(out, cp)
	}
	return out, rows.Err()
}

func (s *SQLiteStore) UpsertOperation(ctx context.Context, op OperationRecord) error {
	_, err := s.db.ExecContext(ctx, `
		INSERT INTO operations (
			op_id, kind, target_checkpoint_id, pre_recovery_checkpoint_id, state,
			journal_path, error, started_at, updated_at, completed_at
		) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?)
		ON CONFLICT(op_id) DO UPDATE SET
			pre_recovery_checkpoint_id=excluded.pre_recovery_checkpoint_id,
			state=excluded.state,
			journal_path=excluded.journal_path,
			error=excluded.error,
			updated_at=excluded.updated_at,
			completed_at=excluded.completed_at`,
		op.OpID, op.Kind, op.TargetCheckpointID, op.PreRecoveryCheckpointID, op.State,
		op.JournalPath, op.Error, op.StartedAt, op.UpdatedAt, op.CompletedAt)
	if err != nil {
		return uerr.IO("upsert operation "+op.OpID, err)
	}
	return nil
}

func (s *SQLiteStore) GetOperation(ctx context.Context, opID string) (*OperationRecord, error) {
	var op OperationRecord
	err := s.db.QueryRowContext(ctx, `
		SELECT op_id, kind, target_checkpoint_id, pre_recovery_checkpoint_id, state,
			journal_path, error, started_at, updated_at, completed_at
		FROM operations WHERE op_id = ?`, opID).Scan(
		&op.OpID, &op.Kind, &op.TargetCheckpointID, &op.PreRecoveryCheckpointID, &op.State,
		&op.JournalPath, &op.Error, &op.StartedAt, &op.UpdatedAt, &op.CompletedAt)
	if err == sql.ErrNoRows {
		return nil, uerr.NotFoundf("operation %q not found", opID)
	}
	if err != nil {
		return nil, uerr.IO("get operation "+opID, err)
	}
	return &op, nil
}

func (s *SQLiteStore) ListOperations(ctx context.Context, limit int) ([]OperationRecord, error) {
	if limit <= 0 {
		limit = 100
	}
	rows, err := s.db.QueryContext(ctx, `
		SELECT op_id, kind, target_checkpoint_id, pre_recovery_checkpoint_id, state,
			journal_path, error, started_at, updated_at, completed_at
		FROM operations ORDER BY started_at DESC, op_id DESC LIMIT ?`, limit)
	if err != nil {
		return nil, uerr.IO("list operations", err)
	}
	defer rows.Close()
	out := make([]OperationRecord, 0)
	for rows.Next() {
		var op OperationRecord
		if err := rows.Scan(
			&op.OpID, &op.Kind, &op.TargetCheckpointID, &op.PreRecoveryCheckpointID, &op.State,
			&op.JournalPath, &op.Error, &op.StartedAt, &op.UpdatedAt, &op.CompletedAt); err != nil {
			return nil, uerr.IO("scan operation", err)
		}
		out = append(out, op)
	}
	return out, rows.Err()
}

func (s *SQLiteStore) CountRecoveriesSince(ctx context.Context, sinceRFC3339 string) (int, error) {
	var cnt int
	err := s.db.QueryRowContext(ctx, `
		SELECT COUNT(*) FROM operations
		WHERE kind = 'recovery' AND started_at >= ?
		AND state NOT IN ('INIT', 'VALIDATING_POLICY')
		AND error NOT LIKE '`+PolicyRefusedPrefix+`%'`, sinceRFC3339).Scan(&cnt)
	if err != nil {
		return 0, uerr.IO("count recoveries", err)
	}
	return cnt, nil
}

func (s *SQLiteStore) CreateTransaction(ctx context.Context, tx TransactionRecord) error {
	_, err := s.db.ExecContext(ctx, `
		INSERT INTO transactions (id, label, idempotency_key, baseline_checkpoint_id, status, error, created_at, updated_at)
		VALUES (?, ?, ?, ?, ?, ?, ?, ?)`,
		tx.ID, tx.Label, tx.IdempotencyKey, tx.BaselineCheckpointID, tx.Status, tx.Error, tx.CreatedAt, tx.UpdatedAt)
	if err != nil {
		if strings.Contains(err.Error(), "UNIQUE") {
			return uerr.InvalidInput("duplicate transaction or idempotency key")
		}
		return uerr.IO("create transaction "+tx.ID, err)
	}
	return nil
}

func (s *SQLiteStore) GetTransaction(ctx context.Context, id string) (*TransactionRecord, error) {
	var tx TransactionRecord
	err := s.db.QueryRowContext(ctx, `
		SELECT id, label, idempotency_key, baseline_checkpoint_id, status, error, created_at, updated_at
		FROM transactions WHERE id = ?`, id).Scan(
		&tx.ID, &tx.Label, &tx.IdempotencyKey, &tx.BaselineCheckpointID, &tx.Status, &tx.Error, &tx.CreatedAt, &tx.UpdatedAt)
	if err == sql.ErrNoRows {
		return nil, uerr.NotFoundf("transaction %q not found", id)
	}
	if err != nil {
		return nil, uerr.IO("get transaction "+id, err)
	}
	return &tx, nil
}

func (s *SQLiteStore) GetTransactionByIdempotencyKey(ctx context.Context, key string) (*TransactionRecord, error) {
	if key == "" {
		return nil, nil
	}
	var tx TransactionRecord
	err := s.db.QueryRowContext(ctx, `
		SELECT id, label, idempotency_key, baseline_checkpoint_id, status, error, created_at, updated_at
		FROM transactions WHERE idempotency_key = ?`, key).Scan(
		&tx.ID, &tx.Label, &tx.IdempotencyKey, &tx.BaselineCheckpointID, &tx.Status, &tx.Error, &tx.CreatedAt, &tx.UpdatedAt)
	if err == sql.ErrNoRows {
		return nil, nil
	}
	if err != nil {
		return nil, uerr.IO("get transaction by idempotency key", err)
	}
	return &tx, nil
}

func (s *SQLiteStore) UpdateTransaction(ctx context.Context, tx TransactionRecord) error {
	res, err := s.db.ExecContext(ctx, `
		UPDATE transactions SET status=?, error=?, updated_at=? WHERE id=?`,
		tx.Status, tx.Error, tx.UpdatedAt, tx.ID)
	if err != nil {
		return uerr.IO("update transaction "+tx.ID, err)
	}
	n, _ := res.RowsAffected()
	if n == 0 {
		return uerr.NotFoundf("transaction %q not found", tx.ID)
	}
	return nil
}

func (s *SQLiteStore) ListTransactions(ctx context.Context) ([]TransactionRecord, error) {
	rows, err := s.db.QueryContext(ctx, `
		SELECT id, label, idempotency_key, baseline_checkpoint_id, status, error, created_at, updated_at
		FROM transactions ORDER BY created_at DESC, id DESC`)
	if err != nil {
		return nil, uerr.IO("list transactions", err)
	}
	defer rows.Close()
	out := make([]TransactionRecord, 0)
	for rows.Next() {
		var tx TransactionRecord
		if err := rows.Scan(&tx.ID, &tx.Label, &tx.IdempotencyKey, &tx.BaselineCheckpointID, &tx.Status, &tx.Error, &tx.CreatedAt, &tx.UpdatedAt); err != nil {
			return nil, uerr.IO("scan transaction", err)
		}
		out = append(out, tx)
	}
	return out, rows.Err()
}

func (s *SQLiteStore) AddCompensation(ctx context.Context, c CompensationRecord) (*CompensationRecord, error) {
	dbtx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return nil, uerr.IO("begin add compensation tx", err)
	}
	defer func() { _ = dbtx.Rollback() }()

	var maxSeq int
	if err := dbtx.QueryRowContext(ctx, `SELECT COALESCE(MAX(seq), 0) FROM compensations WHERE tx_id = ?`, c.TxID).Scan(&maxSeq); err != nil {
		return nil, uerr.IO("query compensation seq", err)
	}
	c.Seq = maxSeq + 1
	if c.CreatedAt == "" {
		c.CreatedAt = time.Now().UTC().Format(time.RFC3339Nano)
	}
	if c.Status == "" {
		c.Status = "pending"
	}
	res, err := dbtx.ExecContext(ctx, `
		INSERT INTO compensations (tx_id, seq, name, kind, target, method, payload, status, error, created_at)
		VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`,
		c.TxID, c.Seq, c.Name, c.Kind, c.Target, c.Method, c.Payload, c.Status, c.Error, c.CreatedAt)
	if err != nil {
		return nil, uerr.IO("insert compensation", err)
	}
	id, _ := res.LastInsertId()
	c.ID = id
	if err := dbtx.Commit(); err != nil {
		return nil, uerr.IO("commit add compensation tx", err)
	}
	return &c, nil
}

func (s *SQLiteStore) ListCompensations(ctx context.Context, txID string) ([]CompensationRecord, error) {
	rows, err := s.db.QueryContext(ctx, `
		SELECT id, tx_id, seq, name, kind, target, method, payload, status, error, created_at
		FROM compensations WHERE tx_id = ? ORDER BY seq ASC`, txID)
	if err != nil {
		return nil, uerr.IO("list compensations", err)
	}
	defer rows.Close()
	out := make([]CompensationRecord, 0)
	for rows.Next() {
		var c CompensationRecord
		if err := rows.Scan(&c.ID, &c.TxID, &c.Seq, &c.Name, &c.Kind, &c.Target, &c.Method, &c.Payload, &c.Status, &c.Error, &c.CreatedAt); err != nil {
			return nil, uerr.IO("scan compensation", err)
		}
		out = append(out, c)
	}
	return out, rows.Err()
}

func (s *SQLiteStore) UpdateCompensation(ctx context.Context, c CompensationRecord) error {
	_, err := s.db.ExecContext(ctx, `UPDATE compensations SET status=?, error=? WHERE id=?`, c.Status, c.Error, c.ID)
	if err != nil {
		return uerr.IO("update compensation", err)
	}
	return nil
}

func (s *SQLiteStore) GetPolicy(ctx context.Context) (*Policy, error) {
	var raw string
	err := s.db.QueryRowContext(ctx, `SELECT policy_json FROM policy WHERE id = 1`).Scan(&raw)
	if err == sql.ErrNoRows {
		def := DefaultPolicy()
		return &def, nil
	}
	if err != nil {
		return nil, uerr.IO("get policy", err)
	}
	var p Policy
	if err := json.Unmarshal([]byte(raw), &p); err != nil {
		return nil, uerr.Config("parse policy_json", err)
	}
	return &p, nil
}

func (s *SQLiteStore) SetPolicy(ctx context.Context, p Policy) error {
	p.UpdatedAt = time.Now().UTC().Format(time.RFC3339Nano)
	raw, err := json.Marshal(p)
	if err != nil {
		return uerr.Internal("marshal policy", err)
	}
	_, err = s.db.ExecContext(ctx, `
		INSERT INTO policy (id, policy_json, updated_at) VALUES (1, ?, ?)
		ON CONFLICT(id) DO UPDATE SET policy_json=excluded.policy_json, updated_at=excluded.updated_at`,
		string(raw), p.UpdatedAt)
	if err != nil {
		return uerr.IO("set policy", err)
	}
	return nil
}

func (s *SQLiteStore) AppendAudit(
	ctx context.Context,
	timestamp, correlationID, eventType, actor, detailsJSON string,
	hashFn func(seq int64, ts, eventType, actor, detailsJSON, prevHash string) string,
) (*AuditEntry, error) {
	dbtx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return nil, uerr.IO("begin audit append tx", err)
	}
	defer func() { _ = dbtx.Rollback() }()

	var prevSeq int64
	var prevHash string
	err = dbtx.QueryRowContext(ctx, `SELECT seq, entry_hash FROM audit ORDER BY seq DESC LIMIT 1`).Scan(&prevSeq, &prevHash)
	if err == sql.ErrNoRows {
		prevSeq = 0
		prevHash = GenesisHash
	} else if err != nil {
		return nil, uerr.IO("read last audit row", err)
	}

	nextSeq := prevSeq + 1
	entryHash := hashFn(nextSeq, timestamp, eventType, actor, detailsJSON, prevHash)
	entry := &AuditEntry{
		Seq:           nextSeq,
		Timestamp:     timestamp,
		CorrelationID: correlationID,
		EventType:     eventType,
		Actor:         actor,
		DetailsJSON:   detailsJSON,
		PrevHash:      prevHash,
		EntryHash:     entryHash,
	}
	if _, err := dbtx.ExecContext(ctx, `
		INSERT INTO audit (seq, timestamp, correlation_id, event_type, actor, details_json, prev_hash, entry_hash)
		VALUES (?, ?, ?, ?, ?, ?, ?, ?)`,
		entry.Seq, entry.Timestamp, entry.CorrelationID, entry.EventType, entry.Actor, entry.DetailsJSON, entry.PrevHash, entry.EntryHash); err != nil {
		return nil, uerr.IO("insert audit entry", err)
	}
	if err := dbtx.Commit(); err != nil {
		return nil, uerr.IO("commit audit append tx", err)
	}
	return entry, nil
}

func (s *SQLiteStore) ListAudit(ctx context.Context, limit int) ([]AuditEntry, error) {
	if limit <= 0 {
		limit = 100
	}
	rows, err := s.db.QueryContext(ctx, `
		SELECT seq, timestamp, correlation_id, event_type, actor, details_json, prev_hash, entry_hash
		FROM audit ORDER BY seq DESC LIMIT ?`, limit)
	if err != nil {
		return nil, uerr.IO("list audit", err)
	}
	defer rows.Close()
	out := make([]AuditEntry, 0)
	for rows.Next() {
		var e AuditEntry
		if err := rows.Scan(&e.Seq, &e.Timestamp, &e.CorrelationID, &e.EventType, &e.Actor, &e.DetailsJSON, &e.PrevHash, &e.EntryHash); err != nil {
			return nil, uerr.IO("scan audit entry", err)
		}
		out = append(out, e)
	}
	return out, rows.Err()
}

func (s *SQLiteStore) GetAllAudit(ctx context.Context) ([]AuditEntry, error) {
	rows, err := s.db.QueryContext(ctx, `
		SELECT seq, timestamp, correlation_id, event_type, actor, details_json, prev_hash, entry_hash
		FROM audit ORDER BY seq ASC`)
	if err != nil {
		return nil, uerr.IO("get all audit entries", err)
	}
	defer rows.Close()
	out := make([]AuditEntry, 0)
	for rows.Next() {
		var e AuditEntry
		if err := rows.Scan(&e.Seq, &e.Timestamp, &e.CorrelationID, &e.EventType, &e.Actor, &e.DetailsJSON, &e.PrevHash, &e.EntryHash); err != nil {
			return nil, uerr.IO("scan audit entry", err)
		}
		out = append(out, e)
	}
	return out, rows.Err()
}

var _ = fmt.Sprintf
