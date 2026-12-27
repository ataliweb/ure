package meta

import (
	"context"
	"encoding/json"
	"errors"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/jackc/pgx/v5/pgxpool"

	uerr "github.com/universal-recovery-engine/ure/internal/errors"
)

// PostgresStore implements MetadataStore backed by pure-Go pgx/v5 connection pooling.
type PostgresStore struct {
	pool *pgxpool.Pool
}

func OpenPostgres(ctx context.Context, dsn string) (*PostgresStore, error) {
	if dsn == "" {
		return nil, uerr.InvalidInput("empty PostgreSQL DSN")
	}
	pool, err := pgxpool.New(ctx, dsn)
	if err != nil {
		return nil, uerr.IO("connect postgres metadata store", err)
	}
	if err := pool.Ping(ctx); err != nil {
		pool.Close()
		return nil, uerr.IO("ping postgres metadata store", err)
	}
	s := &PostgresStore{pool: pool}
	if err := s.migrate(ctx); err != nil {
		pool.Close()
		return nil, err
	}
	return s, nil
}

func (s *PostgresStore) Close() error {
	if s != nil && s.pool != nil {
		s.pool.Close()
	}
	return nil
}

func (s *PostgresStore) migrate(ctx context.Context) error {
	stmts := []string{
		`CREATE TABLE IF NOT EXISTS ure_resources (
			id TEXT PRIMARY KEY,
			kind TEXT NOT NULL,
			path TEXT NOT NULL,
			excludes_json TEXT NOT NULL DEFAULT '[]',
			dsn TEXT NOT NULL DEFAULT '',
			created_at TEXT NOT NULL
		)`,
		`CREATE TABLE IF NOT EXISTS ure_checkpoints (
			id TEXT PRIMARY KEY,
			parent_id TEXT NOT NULL DEFAULT '',
			label TEXT NOT NULL DEFAULT '',
			tags_json TEXT NOT NULL DEFAULT '{}',
			merkle_root TEXT NOT NULL,
			hash_algo TEXT NOT NULL,
			cipher TEXT NOT NULL,
			compression TEXT NOT NULL,
			logical_bytes BIGINT NOT NULL DEFAULT 0,
			stored_bytes BIGINT NOT NULL DEFAULT 0,
			dedup_ratio DOUBLE PRECISION NOT NULL DEFAULT 1.0,
			file_count INTEGER NOT NULL DEFAULT 0,
			chunk_count INTEGER NOT NULL DEFAULT 0,
			avg_entropy DOUBLE PRECISION NOT NULL DEFAULT 0.0,
			signed BOOLEAN NOT NULL DEFAULT FALSE,
			key_fingerprint TEXT NOT NULL DEFAULT '',
			worm_retain_until TEXT NOT NULL DEFAULT '',
			manifest_path TEXT NOT NULL,
			created_at TEXT NOT NULL
		)`,
		`CREATE TABLE IF NOT EXISTS ure_operations (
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
		)`,
		`CREATE TABLE IF NOT EXISTS ure_transactions (
			id TEXT PRIMARY KEY,
			label TEXT NOT NULL DEFAULT '',
			idempotency_key TEXT NOT NULL DEFAULT '',
			baseline_checkpoint_id TEXT NOT NULL,
			status TEXT NOT NULL,
			error TEXT NOT NULL DEFAULT '',
			created_at TEXT NOT NULL,
			updated_at TEXT NOT NULL
		)`,
		`CREATE UNIQUE INDEX IF NOT EXISTS idx_ure_tx_idem ON ure_transactions(idempotency_key) WHERE idempotency_key <> ''`,
		`CREATE TABLE IF NOT EXISTS ure_compensations (
			id BIGSERIAL PRIMARY KEY,
			tx_id TEXT NOT NULL REFERENCES ure_transactions(id) ON DELETE CASCADE,
			seq INTEGER NOT NULL,
			name TEXT NOT NULL,
			kind TEXT NOT NULL,
			target TEXT NOT NULL,
			method TEXT NOT NULL DEFAULT '',
			payload TEXT NOT NULL DEFAULT '',
			status TEXT NOT NULL,
			error TEXT NOT NULL DEFAULT '',
			created_at TEXT NOT NULL
		)`,
		`CREATE TABLE IF NOT EXISTS ure_policy (
			id INTEGER PRIMARY KEY CHECK (id = 1),
			policy_json TEXT NOT NULL,
			updated_at TEXT NOT NULL
		)`,
		`CREATE TABLE IF NOT EXISTS ure_audit (
			seq BIGINT PRIMARY KEY,
			timestamp TEXT NOT NULL,
			correlation_id TEXT NOT NULL DEFAULT '',
			event_type TEXT NOT NULL,
			actor TEXT NOT NULL,
			details_json TEXT NOT NULL,
			prev_hash TEXT NOT NULL,
			entry_hash TEXT NOT NULL
		)`,
	}
	for _, stmt := range stmts {
		if _, err := s.pool.Exec(ctx, stmt); err != nil {
			return uerr.IO("postgres migrate", err)
		}
	}
	def := DefaultPolicy()
	raw, _ := json.Marshal(def)
	if _, err := s.pool.Exec(ctx, `INSERT INTO ure_policy (id, policy_json, updated_at) VALUES (1, $1, $2) ON CONFLICT (id) DO NOTHING`, string(raw), def.UpdatedAt); err != nil {
		return uerr.IO("postgres init default policy", err)
	}
	return nil
}

func (s *PostgresStore) UpsertResource(ctx context.Context, r Resource) error {
	if r.CreatedAt == "" {
		r.CreatedAt = time.Now().UTC().Format(time.RFC3339Nano)
	}
	excl, _ := json.Marshal(r.Excludes)
	_, err := s.pool.Exec(ctx, `
		INSERT INTO ure_resources (id, kind, path, excludes_json, dsn, created_at)
		VALUES ($1, $2, $3, $4, $5, $6)
		ON CONFLICT (id) DO UPDATE SET kind=EXCLUDED.kind, path=EXCLUDED.path, excludes_json=EXCLUDED.excludes_json, dsn=EXCLUDED.dsn`,
		r.ID, r.Kind, r.Path, string(excl), r.DSN, r.CreatedAt)
	if err != nil {
		return uerr.IO("postgres upsert resource", err)
	}
	return nil
}

func (s *PostgresStore) GetResource(ctx context.Context, id string) (*Resource, error) {
	var r Resource
	var excl string
	err := s.pool.QueryRow(ctx, `SELECT id, kind, path, excludes_json, dsn, created_at FROM ure_resources WHERE id=$1`, id).
		Scan(&r.ID, &r.Kind, &r.Path, &excl, &r.DSN, &r.CreatedAt)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, uerr.NotFoundf("resource %q not found", id)
	}
	if err != nil {
		return nil, uerr.IO("postgres get resource", err)
	}
	if excl != "" {
		_ = json.Unmarshal([]byte(excl), &r.Excludes)
	}
	return &r, nil
}

func (s *PostgresStore) DeleteResource(ctx context.Context, id string) error {
	tag, err := s.pool.Exec(ctx, `DELETE FROM ure_resources WHERE id=$1`, id)
	if err != nil {
		return uerr.IO("postgres delete resource", err)
	}
	if tag.RowsAffected() == 0 {
		return uerr.NotFoundf("resource %q not found", id)
	}
	return nil
}

func (s *PostgresStore) ListResources(ctx context.Context) ([]Resource, error) {
	rows, err := s.pool.Query(ctx, `SELECT id, kind, path, excludes_json, dsn, created_at FROM ure_resources ORDER BY id ASC`)
	if err != nil {
		return nil, uerr.IO("postgres list resources", err)
	}
	defer rows.Close()
	out := make([]Resource, 0)
	for rows.Next() {
		var r Resource
		var excl string
		if err := rows.Scan(&r.ID, &r.Kind, &r.Path, &excl, &r.DSN, &r.CreatedAt); err != nil {
			return nil, uerr.IO("postgres scan resource", err)
		}
		if excl != "" {
			_ = json.Unmarshal([]byte(excl), &r.Excludes)
		}
		out = append(out, r)
	}
	return out, rows.Err()
}

func (s *PostgresStore) CreateCheckpoint(ctx context.Context, cp CheckpointRecord) error {
	tagsRaw, _ := json.Marshal(cp.Tags)
	if cp.Tags == nil {
		tagsRaw = []byte("{}")
	}
	_, err := s.pool.Exec(ctx, `
		INSERT INTO ure_checkpoints (
			id, parent_id, label, tags_json, merkle_root, hash_algo, cipher, compression,
			logical_bytes, stored_bytes, dedup_ratio, file_count, chunk_count, avg_entropy,
			signed, key_fingerprint, worm_retain_until, manifest_path, created_at
		) VALUES ($1,$2,$3,$4,$5,$6,$7,$8,$9,$10,$11,$12,$13,$14,$15,$16,$17,$18,$19)`,
		cp.ID, cp.ParentID, cp.Label, string(tagsRaw), cp.MerkleRoot, cp.HashAlgo, cp.Cipher, cp.Compression,
		cp.LogicalBytes, cp.StoredBytes, cp.DedupRatio, cp.FileCount, cp.ChunkCount, cp.AvgEntropy,
		cp.Signed, cp.KeyFingerprint, cp.WormRetainUntil, cp.ManifestPath, cp.CreatedAt)
	if err != nil {
		return uerr.IO("postgres create checkpoint", err)
	}
	return nil
}

func (s *PostgresStore) GetCheckpoint(ctx context.Context, id string) (*CheckpointRecord, error) {
	var cp CheckpointRecord
	var tagsRaw string
	err := s.pool.QueryRow(ctx, `
		SELECT id, parent_id, label, tags_json, merkle_root, hash_algo, cipher, compression,
			logical_bytes, stored_bytes, dedup_ratio, file_count, chunk_count, avg_entropy,
			signed, key_fingerprint, worm_retain_until, manifest_path, created_at
		FROM ure_checkpoints WHERE id=$1`, id).Scan(
		&cp.ID, &cp.ParentID, &cp.Label, &tagsRaw, &cp.MerkleRoot, &cp.HashAlgo, &cp.Cipher, &cp.Compression,
		&cp.LogicalBytes, &cp.StoredBytes, &cp.DedupRatio, &cp.FileCount, &cp.ChunkCount, &cp.AvgEntropy,
		&cp.Signed, &cp.KeyFingerprint, &cp.WormRetainUntil, &cp.ManifestPath, &cp.CreatedAt)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, uerr.NotFoundf("checkpoint %q not found", id)
	}
	if err != nil {
		return nil, uerr.IO("postgres get checkpoint", err)
	}
	if tagsRaw != "" {
		_ = json.Unmarshal([]byte(tagsRaw), &cp.Tags)
	}
	return &cp, nil
}

func (s *PostgresStore) UpdateCheckpoint(ctx context.Context, cp CheckpointRecord) error {
	tagsRaw, _ := json.Marshal(cp.Tags)
	if cp.Tags == nil {
		tagsRaw = []byte("{}")
	}
	tag, err := s.pool.Exec(ctx, `
		UPDATE ure_checkpoints SET label=$1, tags_json=$2, signed=$3, key_fingerprint=$4, worm_retain_until=$5 WHERE id=$6`,
		cp.Label, string(tagsRaw), cp.Signed, cp.KeyFingerprint, cp.WormRetainUntil, cp.ID)
	if err != nil {
		return uerr.IO("postgres update checkpoint", err)
	}
	if tag.RowsAffected() == 0 {
		return uerr.NotFoundf("checkpoint %q not found", cp.ID)
	}
	return nil
}

func (s *PostgresStore) DeleteCheckpoint(ctx context.Context, id string) error {
	tag, err := s.pool.Exec(ctx, `DELETE FROM ure_checkpoints WHERE id=$1`, id)
	if err != nil {
		return uerr.IO("postgres delete checkpoint", err)
	}
	if tag.RowsAffected() == 0 {
		return uerr.NotFoundf("checkpoint %q not found", id)
	}
	return nil
}

func (s *PostgresStore) ListCheckpoints(ctx context.Context) ([]CheckpointRecord, error) {
	rows, err := s.pool.Query(ctx, `
		SELECT id, parent_id, label, tags_json, merkle_root, hash_algo, cipher, compression,
			logical_bytes, stored_bytes, dedup_ratio, file_count, chunk_count, avg_entropy,
			signed, key_fingerprint, worm_retain_until, manifest_path, created_at
		FROM ure_checkpoints ORDER BY created_at DESC, id DESC`)
	if err != nil {
		return nil, uerr.IO("postgres list checkpoints", err)
	}
	defer rows.Close()
	out := make([]CheckpointRecord, 0)
	for rows.Next() {
		var cp CheckpointRecord
		var tagsRaw string
		if err := rows.Scan(
			&cp.ID, &cp.ParentID, &cp.Label, &tagsRaw, &cp.MerkleRoot, &cp.HashAlgo, &cp.Cipher, &cp.Compression,
			&cp.LogicalBytes, &cp.StoredBytes, &cp.DedupRatio, &cp.FileCount, &cp.ChunkCount, &cp.AvgEntropy,
			&cp.Signed, &cp.KeyFingerprint, &cp.WormRetainUntil, &cp.ManifestPath, &cp.CreatedAt); err != nil {
			return nil, uerr.IO("postgres scan checkpoint", err)
		}
		if tagsRaw != "" {
			_ = json.Unmarshal([]byte(tagsRaw), &cp.Tags)
		}
		out = append(out, cp)
	}
	return out, rows.Err()
}

func (s *PostgresStore) UpsertOperation(ctx context.Context, op OperationRecord) error {
	_, err := s.pool.Exec(ctx, `
		INSERT INTO ure_operations (
			op_id, kind, target_checkpoint_id, pre_recovery_checkpoint_id, state,
			journal_path, error, started_at, updated_at, completed_at
		) VALUES ($1,$2,$3,$4,$5,$6,$7,$8,$9,$10)
		ON CONFLICT (op_id) DO UPDATE SET
			pre_recovery_checkpoint_id=EXCLUDED.pre_recovery_checkpoint_id,
			state=EXCLUDED.state, journal_path=EXCLUDED.journal_path,
			error=EXCLUDED.error, updated_at=EXCLUDED.updated_at, completed_at=EXCLUDED.completed_at`,
		op.OpID, op.Kind, op.TargetCheckpointID, op.PreRecoveryCheckpointID, op.State,
		op.JournalPath, op.Error, op.StartedAt, op.UpdatedAt, op.CompletedAt)
	if err != nil {
		return uerr.IO("postgres upsert operation", err)
	}
	return nil
}

func (s *PostgresStore) GetOperation(ctx context.Context, opID string) (*OperationRecord, error) {
	var op OperationRecord
	err := s.pool.QueryRow(ctx, `
		SELECT op_id, kind, target_checkpoint_id, pre_recovery_checkpoint_id, state,
			journal_path, error, started_at, updated_at, completed_at
		FROM ure_operations WHERE op_id=$1`, opID).Scan(
		&op.OpID, &op.Kind, &op.TargetCheckpointID, &op.PreRecoveryCheckpointID, &op.State,
		&op.JournalPath, &op.Error, &op.StartedAt, &op.UpdatedAt, &op.CompletedAt)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, uerr.NotFoundf("operation %q not found", opID)
	}
	if err != nil {
		return nil, uerr.IO("postgres get operation", err)
	}
	return &op, nil
}

func (s *PostgresStore) ListOperations(ctx context.Context, limit int) ([]OperationRecord, error) {
	if limit <= 0 {
		limit = 100
	}
	rows, err := s.pool.Query(ctx, `
		SELECT op_id, kind, target_checkpoint_id, pre_recovery_checkpoint_id, state,
			journal_path, error, started_at, updated_at, completed_at
		FROM ure_operations ORDER BY started_at DESC, op_id DESC LIMIT $1`, limit)
	if err != nil {
		return nil, uerr.IO("postgres list operations", err)
	}
	defer rows.Close()
	out := make([]OperationRecord, 0)
	for rows.Next() {
		var op OperationRecord
		if err := rows.Scan(
			&op.OpID, &op.Kind, &op.TargetCheckpointID, &op.PreRecoveryCheckpointID, &op.State,
			&op.JournalPath, &op.Error, &op.StartedAt, &op.UpdatedAt, &op.CompletedAt); err != nil {
			return nil, uerr.IO("postgres scan operation", err)
		}
		out = append(out, op)
	}
	return out, rows.Err()
}

func (s *PostgresStore) CountRecoveriesSince(ctx context.Context, sinceRFC3339 string) (int, error) {
	var cnt int
	if err := s.pool.QueryRow(ctx, `SELECT COUNT(*) FROM ure_operations WHERE kind='recovery' AND started_at >= $1
		AND state NOT IN ('INIT', 'VALIDATING_POLICY') AND error NOT LIKE '`+PolicyRefusedPrefix+`%'`, sinceRFC3339).Scan(&cnt); err != nil {
		return 0, uerr.IO("postgres count recoveries", err)
	}
	return cnt, nil
}

func (s *PostgresStore) CreateTransaction(ctx context.Context, tx TransactionRecord) error {
	_, err := s.pool.Exec(ctx, `
		INSERT INTO ure_transactions (id, label, idempotency_key, baseline_checkpoint_id, status, error, created_at, updated_at)
		VALUES ($1,$2,$3,$4,$5,$6,$7,$8)`,
		tx.ID, tx.Label, tx.IdempotencyKey, tx.BaselineCheckpointID, tx.Status, tx.Error, tx.CreatedAt, tx.UpdatedAt)
	var pgErr *pgconn.PgError
	if errors.As(err, &pgErr) && pgErr.Code == "23505" { // unique_violation
		return uerr.InvalidInput("duplicate transaction or idempotency key")
	}
	if err != nil {
		return uerr.IO("postgres create transaction", err)
	}
	return nil
}

func (s *PostgresStore) GetTransaction(ctx context.Context, id string) (*TransactionRecord, error) {
	var tx TransactionRecord
	err := s.pool.QueryRow(ctx, `
		SELECT id, label, idempotency_key, baseline_checkpoint_id, status, error, created_at, updated_at
		FROM ure_transactions WHERE id=$1`, id).Scan(
		&tx.ID, &tx.Label, &tx.IdempotencyKey, &tx.BaselineCheckpointID, &tx.Status, &tx.Error, &tx.CreatedAt, &tx.UpdatedAt)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, uerr.NotFoundf("transaction %q not found", id)
	}
	if err != nil {
		return nil, uerr.IO("postgres get transaction", err)
	}
	return &tx, nil
}

func (s *PostgresStore) GetTransactionByIdempotencyKey(ctx context.Context, key string) (*TransactionRecord, error) {
	if key == "" {
		return nil, nil
	}
	var tx TransactionRecord
	err := s.pool.QueryRow(ctx, `
		SELECT id, label, idempotency_key, baseline_checkpoint_id, status, error, created_at, updated_at
		FROM ure_transactions WHERE idempotency_key=$1`, key).Scan(
		&tx.ID, &tx.Label, &tx.IdempotencyKey, &tx.BaselineCheckpointID, &tx.Status, &tx.Error, &tx.CreatedAt, &tx.UpdatedAt)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, nil
	}
	if err != nil {
		return nil, uerr.IO("postgres get transaction by idem key", err)
	}
	return &tx, nil
}

func (s *PostgresStore) UpdateTransaction(ctx context.Context, tx TransactionRecord) error {
	tag, err := s.pool.Exec(ctx, `UPDATE ure_transactions SET status=$1, error=$2, updated_at=$3 WHERE id=$4`,
		tx.Status, tx.Error, tx.UpdatedAt, tx.ID)
	if err != nil {
		return uerr.IO("postgres update transaction", err)
	}
	if tag.RowsAffected() == 0 {
		return uerr.NotFoundf("transaction %q not found", tx.ID)
	}
	return nil
}

func (s *PostgresStore) ListTransactions(ctx context.Context) ([]TransactionRecord, error) {
	rows, err := s.pool.Query(ctx, `
		SELECT id, label, idempotency_key, baseline_checkpoint_id, status, error, created_at, updated_at
		FROM ure_transactions ORDER BY created_at DESC, id DESC`)
	if err != nil {
		return nil, uerr.IO("postgres list transactions", err)
	}
	defer rows.Close()
	out := make([]TransactionRecord, 0)
	for rows.Next() {
		var tx TransactionRecord
		if err := rows.Scan(&tx.ID, &tx.Label, &tx.IdempotencyKey, &tx.BaselineCheckpointID, &tx.Status, &tx.Error, &tx.CreatedAt, &tx.UpdatedAt); err != nil {
			return nil, uerr.IO("postgres scan transaction", err)
		}
		out = append(out, tx)
	}
	return out, rows.Err()
}

func (s *PostgresStore) AddCompensation(ctx context.Context, c CompensationRecord) (*CompensationRecord, error) {
	dbtx, err := s.pool.Begin(ctx)
	if err != nil {
		return nil, uerr.IO("postgres begin add compensation", err)
	}
	defer func() { _ = dbtx.Rollback(ctx) }()

	var maxSeq int
	if err := dbtx.QueryRow(ctx, `SELECT COALESCE(MAX(seq), 0) FROM ure_compensations WHERE tx_id=$1`, c.TxID).Scan(&maxSeq); err != nil {
		return nil, uerr.IO("postgres query compensation seq", err)
	}
	c.Seq = maxSeq + 1
	if c.CreatedAt == "" {
		c.CreatedAt = time.Now().UTC().Format(time.RFC3339Nano)
	}
	if c.Status == "" {
		c.Status = "pending"
	}
	if err := dbtx.QueryRow(ctx, `
		INSERT INTO ure_compensations (tx_id, seq, name, kind, target, method, payload, status, error, created_at)
		VALUES ($1,$2,$3,$4,$5,$6,$7,$8,$9,$10) RETURNING id`,
		c.TxID, c.Seq, c.Name, c.Kind, c.Target, c.Method, c.Payload, c.Status, c.Error, c.CreatedAt).Scan(&c.ID); err != nil {
		return nil, uerr.IO("postgres insert compensation", err)
	}
	if err := dbtx.Commit(ctx); err != nil {
		return nil, uerr.IO("postgres commit compensation", err)
	}
	return &c, nil
}

func (s *PostgresStore) ListCompensations(ctx context.Context, txID string) ([]CompensationRecord, error) {
	rows, err := s.pool.Query(ctx, `
		SELECT id, tx_id, seq, name, kind, target, method, payload, status, error, created_at
		FROM ure_compensations WHERE tx_id=$1 ORDER BY seq ASC`, txID)
	if err != nil {
		return nil, uerr.IO("postgres list compensations", err)
	}
	defer rows.Close()
	out := make([]CompensationRecord, 0)
	for rows.Next() {
		var c CompensationRecord
		if err := rows.Scan(&c.ID, &c.TxID, &c.Seq, &c.Name, &c.Kind, &c.Target, &c.Method, &c.Payload, &c.Status, &c.Error, &c.CreatedAt); err != nil {
			return nil, uerr.IO("postgres scan compensation", err)
		}
		out = append(out, c)
	}
	return out, rows.Err()
}

func (s *PostgresStore) UpdateCompensation(ctx context.Context, c CompensationRecord) error {
	_, err := s.pool.Exec(ctx, `UPDATE ure_compensations SET status=$1, error=$2 WHERE id=$3`, c.Status, c.Error, c.ID)
	if err != nil {
		return uerr.IO("postgres update compensation", err)
	}
	return nil
}

func (s *PostgresStore) GetPolicy(ctx context.Context) (*Policy, error) {
	var raw string
	err := s.pool.QueryRow(ctx, `SELECT policy_json FROM ure_policy WHERE id=1`).Scan(&raw)
	if errors.Is(err, pgx.ErrNoRows) {
		def := DefaultPolicy()
		return &def, nil
	}
	if err != nil {
		return nil, uerr.IO("postgres get policy", err)
	}
	var p Policy
	if err := json.Unmarshal([]byte(raw), &p); err != nil {
		return nil, uerr.Config("parse postgres policy_json", err)
	}
	return &p, nil
}

func (s *PostgresStore) SetPolicy(ctx context.Context, p Policy) error {
	p.UpdatedAt = time.Now().UTC().Format(time.RFC3339Nano)
	raw, _ := json.Marshal(p)
	_, err := s.pool.Exec(ctx, `
		INSERT INTO ure_policy (id, policy_json, updated_at) VALUES (1, $1, $2)
		ON CONFLICT (id) DO UPDATE SET policy_json=EXCLUDED.policy_json, updated_at=EXCLUDED.updated_at`,
		string(raw), p.UpdatedAt)
	if err != nil {
		return uerr.IO("postgres set policy", err)
	}
	return nil
}

func (s *PostgresStore) AppendAudit(
	ctx context.Context,
	timestamp, correlationID, eventType, actor, detailsJSON string,
	hashFn func(seq int64, ts, eventType, actor, detailsJSON, prevHash string) string,
) (*AuditEntry, error) {
	dbtx, err := s.pool.Begin(ctx)
	if err != nil {
		return nil, uerr.IO("postgres begin audit tx", err)
	}
	defer func() { _ = dbtx.Rollback(ctx) }()

	// Serialize audit hash-chain appends strictly across multi-node writers.
	if _, err := dbtx.Exec(ctx, `SELECT pg_advisory_xact_lock(789123456)`); err != nil {
		return nil, uerr.IO("postgres advisory lock for audit", err)
	}

	var prevSeq int64
	var prevHash string
	err = dbtx.QueryRow(ctx, `SELECT seq, entry_hash FROM ure_audit ORDER BY seq DESC LIMIT 1`).Scan(&prevSeq, &prevHash)
	if errors.Is(err, pgx.ErrNoRows) {
		prevSeq = 0
		prevHash = GenesisHash
	} else if err != nil {
		return nil, uerr.IO("postgres read last audit", err)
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
	if _, err := dbtx.Exec(ctx, `
		INSERT INTO ure_audit (seq, timestamp, correlation_id, event_type, actor, details_json, prev_hash, entry_hash)
		VALUES ($1,$2,$3,$4,$5,$6,$7,$8)`,
		entry.Seq, entry.Timestamp, entry.CorrelationID, entry.EventType, entry.Actor, entry.DetailsJSON, entry.PrevHash, entry.EntryHash); err != nil {
		return nil, uerr.IO("postgres insert audit entry", err)
	}
	if err := dbtx.Commit(ctx); err != nil {
		return nil, uerr.IO("postgres commit audit tx", err)
	}
	return entry, nil
}

func (s *PostgresStore) ListAudit(ctx context.Context, limit int) ([]AuditEntry, error) {
	if limit <= 0 {
		limit = 100
	}
	rows, err := s.pool.Query(ctx, `
		SELECT seq, timestamp, correlation_id, event_type, actor, details_json, prev_hash, entry_hash
		FROM ure_audit ORDER BY seq DESC LIMIT $1`, limit)
	if err != nil {
		return nil, uerr.IO("postgres list audit", err)
	}
	defer rows.Close()
	out := make([]AuditEntry, 0)
	for rows.Next() {
		var e AuditEntry
		if err := rows.Scan(&e.Seq, &e.Timestamp, &e.CorrelationID, &e.EventType, &e.Actor, &e.DetailsJSON, &e.PrevHash, &e.EntryHash); err != nil {
			return nil, uerr.IO("postgres scan audit", err)
		}
		out = append(out, e)
	}
	return out, rows.Err()
}

func (s *PostgresStore) GetAllAudit(ctx context.Context) ([]AuditEntry, error) {
	rows, err := s.pool.Query(ctx, `
		SELECT seq, timestamp, correlation_id, event_type, actor, details_json, prev_hash, entry_hash
		FROM ure_audit ORDER BY seq ASC`)
	if err != nil {
		return nil, uerr.IO("postgres get all audit", err)
	}
	defer rows.Close()
	out := make([]AuditEntry, 0)
	for rows.Next() {
		var e AuditEntry
		if err := rows.Scan(&e.Seq, &e.Timestamp, &e.CorrelationID, &e.EventType, &e.Actor, &e.DetailsJSON, &e.PrevHash, &e.EntryHash); err != nil {
			return nil, uerr.IO("postgres scan audit", err)
		}
		out = append(out, e)
	}
	return out, rows.Err()
}
