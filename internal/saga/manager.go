package saga

import (
	"bytes"
	"context"
	"database/sql"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"
	"modernc.org/sqlite"
	sqlite3 "modernc.org/sqlite/lib"

	"github.com/universal-recovery-engine/ure/internal/audit"
	"github.com/universal-recovery-engine/ure/internal/checkpoint"
	"github.com/universal-recovery-engine/ure/internal/crypto"
	uerr "github.com/universal-recovery-engine/ure/internal/errors"
	"github.com/universal-recovery-engine/ure/internal/meta"
	"github.com/universal-recovery-engine/ure/internal/recovery"
	"github.com/universal-recovery-engine/ure/internal/resource"
)

// Manager coordinates Recovery Transactions and Distributed Sagas with LIFO compensations.
type Manager struct {
	store       meta.MetadataStore
	checkpoints *checkpoint.Manager
	recovery    *recovery.Orchestrator
	audit       *audit.Ledger
	httpClient  *http.Client
}

func NewManager(store meta.MetadataStore, chk *checkpoint.Manager, rec *recovery.Orchestrator, ledger *audit.Ledger) *Manager {
	return &Manager{
		store:       store,
		checkpoints: chk,
		recovery:    rec,
		audit:       ledger,
		httpClient:  &http.Client{Timeout: 10 * time.Second},
	}
}

type AbortResult struct {
	Transaction   *meta.TransactionRecord   `json:"transaction"`
	Compensations []meta.CompensationRecord `json:"compensations"`
	Recovery      *recovery.ExecuteReport   `json:"recovery,omitempty"`
}

func (m *Manager) Begin(ctx context.Context, label, idempotencyKey, corrID, actor string) (*meta.TransactionRecord, error) {
	if idempotencyKey != "" {
		existing, err := m.store.GetTransactionByIdempotencyKey(ctx, idempotencyKey)
		if err != nil {
			return nil, err
		}
		if existing != nil {
			if existing.Status != "active" {
				return nil, uerr.InvalidInputf("idempotency key %q belongs to transaction %s, which is already %s; use a new key for new work", idempotencyKey, existing.ID, existing.Status)
			}
			return existing, nil
		}
	}
	randHex, err := crypto.RandomHex(4)
	if err != nil {
		return nil, err
	}
	now := time.Now().UTC()
	txID := fmt.Sprintf("tx-%s-%s", now.Format("20060102T150405Z"), randHex)

	chkRec, _, err := m.checkpoints.Create(ctx, checkpoint.CreateOptions{
		Label:         "tx:" + label,
		Tags:          map[string]string{"ure.tx_id": txID},
		CorrelationID: corrID,
		Actor:         actor,
	})
	if err != nil {
		return nil, err
	}

	tx := &meta.TransactionRecord{
		ID:                   txID,
		Label:                label,
		IdempotencyKey:       idempotencyKey,
		BaselineCheckpointID: chkRec.ID,
		Status:               "active",
		CreatedAt:            now.Format(time.RFC3339Nano),
		UpdatedAt:            now.Format(time.RFC3339Nano),
	}
	if err := m.store.CreateTransaction(ctx, *tx); err != nil {
		return nil, err
	}
	if m.audit != nil {
		_, _ = m.audit.Log(ctx, corrID, "tx.begin", actor, map[string]any{
			"tx_id":                  tx.ID,
			"label":                  tx.Label,
			"baseline_checkpoint_id": tx.BaselineCheckpointID,
			"idempotency_key":        tx.IdempotencyKey,
		})
	}
	return tx, nil
}

func (m *Manager) AddCompensation(ctx context.Context, txID, name, kind, target, method, payload string) (*meta.CompensationRecord, error) {
	tx, err := m.store.GetTransaction(ctx, txID)
	if err != nil {
		return nil, err
	}
	if tx.Status != "active" {
		return nil, uerr.InvalidInputf("transaction %s is %s (cannot add compensation)", txID, tx.Status)
	}
	switch kind {
	case "http", "file_delete", "sql":
	default:
		return nil, uerr.InvalidInputf("unsupported compensation kind %q (must be http, file_delete, or sql)", kind)
	}
	if target == "" {
		return nil, uerr.InvalidInput("compensation target is required")
	}
	// Reject what could only fail later, when the abort needs it.
	switch kind {
	case "http":
		if u, perr := url.Parse(target); perr != nil || (u.Scheme != "http" && u.Scheme != "https") || u.Host == "" {
			return nil, uerr.InvalidInputf("http compensation target %q must be an absolute http(s) URL", target)
		}
	case "file_delete":
		// The abort may run from another working directory.
		if target, err = filepath.Abs(target); err != nil {
			return nil, uerr.InvalidInputf("invalid file_delete target: %v", err)
		}
	case "sql":
		if !strings.HasPrefix(target, "sqlite:") && !strings.HasPrefix(target, "postgres:") && !strings.HasPrefix(target, "postgresql:") {
			return nil, uerr.InvalidInput("sql compensation target must be sqlite:<path> or a postgres:// DSN")
		}
		if strings.TrimSpace(payload) == "" {
			return nil, uerr.InvalidInput("sql compensation requires a payload with the SQL statement")
		}
		if p, ok := strings.CutPrefix(target, "sqlite:"); ok {
			abs, aerr := filepath.Abs(p)
			if aerr != nil {
				return nil, uerr.InvalidInputf("invalid sqlite target: %v", aerr)
			}
			target = "sqlite:" + abs
		}
	}
	if err := m.checkLocalTarget(kind, target); err != nil {
		return nil, err
	}
	if kind == "http" && method == "" {
		method = http.MethodPost
	}
	return m.store.AddCompensation(ctx, meta.CompensationRecord{
		TxID:    txID,
		Name:    name,
		Kind:    kind,
		Target:  target,
		Method:  strings.ToUpper(method),
		Payload: payload,
		Status:  "pending",
	})
}

// checkLocalTarget keeps compensations away from the workspace itself: editing its database or deleting
// its files would bypass retention, WORM locks and the audit ledger.
func (m *Manager) checkLocalTarget(kind, target string) error {
	p, isSQLite := strings.CutPrefix(target, "sqlite:")
	if kind != "file_delete" && (kind != "sql" || !isSQLite) {
		return nil
	}
	if _, inside := resource.RelInside(m.checkpoints.StorageDir(), p); inside {
		return uerr.Policy("compensation target lies inside the URE storage directory: " + p)
	}
	return nil
}

func (m *Manager) Commit(ctx context.Context, txID, corrID, actor string) (*meta.TransactionRecord, error) {
	tx, err := m.store.GetTransaction(ctx, txID)
	if err != nil {
		return nil, err
	}
	if tx.Status == "committed" {
		return tx, nil
	}
	if tx.Status != "active" {
		return nil, uerr.InvalidInputf("transaction %s is %s (cannot commit)", txID, tx.Status)
	}
	tx.Status = "committed"
	tx.UpdatedAt = time.Now().UTC().Format(time.RFC3339Nano)
	if err := m.store.UpdateTransaction(ctx, *tx); err != nil {
		return nil, err
	}
	if m.audit != nil {
		_, _ = m.audit.Log(ctx, corrID, "tx.commit", actor, map[string]any{
			"tx_id": tx.ID,
		})
	}
	return tx, nil
}

func (m *Manager) Abort(ctx context.Context, txID string, approve bool, corrID, actor string) (*AbortResult, error) {
	tx, err := m.store.GetTransaction(ctx, txID)
	if err != nil {
		return nil, err
	}
	if tx.Status == "aborted" {
		comps, _ := m.store.ListCompensations(ctx, txID)
		return &AbortResult{Transaction: tx, Compensations: comps}, nil
	}
	// A failed abort can be repeated once its cause is fixed.
	if tx.Status != "active" && tx.Status != "failed" {
		return nil, uerr.InvalidInputf("transaction %s is %s (cannot abort)", txID, tx.Status)
	}
	// Compensations have external effects, so refuse before the first one runs rather than after the last.
	if err := m.recovery.CheckOwnBaselinePolicy(ctx, approve); err != nil {
		return nil, err
	}

	comps, err := m.store.ListCompensations(ctx, txID)
	if err != nil {
		return nil, err
	}

	// Results must be recorded even when the caller goes away, or a retry would repeat finished steps.
	durable := context.WithoutCancel(ctx)
	var compErrs []string
	// Strict LIFO execution order.
	for i := len(comps) - 1; i >= 0; i-- {
		c := &comps[i]
		if c.Status == "executed" {
			continue
		}
		cerr := m.executeCompensationWithRetry(ctx, *c)
		if cerr != nil {
			c.Status = "failed"
			c.Error = crypto.ScrubString(cerr.Error())
			compErrs = append(compErrs, fmt.Sprintf("%s: %s", c.Name, c.Error))
		} else {
			c.Status = "executed"
			c.Error = ""
		}
		if uerr := m.store.UpdateCompensation(durable, *c); uerr != nil {
			compErrs = append(compErrs, fmt.Sprintf("%s: record result: %v", c.Name, uerr))
		}
	}

	recReport, recErr := m.recovery.Execute(ctx, recovery.ExecuteOptions{
		CheckpointID:  tx.BaselineCheckpointID,
		Approve:       approve,
		SkipSafety:    true,
		OwnBaseline:   true,
		CorrelationID: corrID,
		Actor:         actor,
	})

	tx.UpdatedAt = time.Now().UTC().Format(time.RFC3339Nano)
	if recErr != nil || len(compErrs) > 0 {
		tx.Status = "failed"
		var parts []string
		if len(compErrs) > 0 {
			parts = append(parts, "compensations failed: "+strings.Join(compErrs, "; "))
		}
		if recErr != nil {
			parts = append(parts, "baseline restore failed: "+recErr.Error())
		}
		tx.Error = strings.Join(parts, " | ")
	} else {
		tx.Status = "aborted"
		tx.Error = ""
	}
	storeErr := m.store.UpdateTransaction(durable, *tx)

	if m.audit != nil {
		_, _ = m.audit.Log(durable, corrID, "tx.abort", actor, map[string]any{
			"tx_id":                  tx.ID,
			"status":                 tx.Status,
			"baseline_checkpoint_id": tx.BaselineCheckpointID,
			"error":                  tx.Error,
		})
	}

	res := &AbortResult{
		Transaction:   tx,
		Compensations: comps,
		Recovery:      recReport,
	}
	if recErr != nil {
		return res, recErr
	}
	if len(compErrs) > 0 {
		return res, uerr.Internal(tx.Error, nil)
	}
	return res, storeErr
}

func (m *Manager) List(ctx context.Context) ([]meta.TransactionRecord, error) {
	return m.store.ListTransactions(ctx)
}

func (m *Manager) executeCompensationWithRetry(ctx context.Context, c meta.CompensationRecord) error {
	var lastErr error
	for attempt := 0; attempt < 3; attempt++ {
		if attempt > 0 {
			select {
			case <-ctx.Done():
				return ctx.Err()
			case <-time.After(time.Duration(attempt*100) * time.Millisecond):
			}
		}
		err := m.executeCompensation(ctx, c)
		if err == nil {
			return nil
		}
		lastErr = err
	}
	return lastErr
}

func (m *Manager) executeCompensation(ctx context.Context, c meta.CompensationRecord) error {
	if err := m.checkLocalTarget(c.Kind, c.Target); err != nil {
		return err
	}
	switch c.Kind {
	case "http":
		var body io.Reader
		if c.Payload != "" {
			body = bytes.NewBufferString(c.Payload)
		}
		method := c.Method
		if method == "" {
			method = http.MethodPost
		}
		req, err := http.NewRequestWithContext(ctx, method, c.Target, body)
		if err != nil {
			return err
		}
		if c.Payload != "" {
			req.Header.Set("Content-Type", "application/json")
		}
		resp, err := m.httpClient.Do(req)
		if err != nil {
			return err
		}
		defer resp.Body.Close()
		if resp.StatusCode < 200 || resp.StatusCode >= 300 {
			b, _ := io.ReadAll(io.LimitReader(resp.Body, 1024))
			return fmt.Errorf("webhook returned HTTP %d: %s", resp.StatusCode, string(b))
		}
		return nil

	case "file_delete":
		abs, err := filepath.Abs(c.Target)
		if err != nil {
			return err
		}
		if err := os.Remove(abs); err != nil && !os.IsNotExist(err) {
			return err
		}
		return nil

	case "sql":
		if strings.HasPrefix(c.Target, "sqlite:") {
			dbPath := strings.TrimPrefix(c.Target, "sqlite:")
			dsn := filepath.ToSlash(dbPath) + "?_pragma=busy_timeout(5000)"
			db, err := sql.Open("sqlite", dsn)
			if err != nil {
				return err
			}
			defer db.Close()
			conn, err := db.Conn(ctx)
			if err != nil {
				return err
			}
			defer conn.Close()
			// Without ATTACH the statement can only reach the database it names.
			if _, err := sqlite.Limit(conn, sqlite3.SQLITE_LIMIT_ATTACHED, 0); err != nil {
				return err
			}
			_, err = conn.ExecContext(ctx, c.Payload)
			return err
		}
		dsn := c.Target
		if !strings.HasPrefix(dsn, "postgres://") && !strings.HasPrefix(dsn, "postgresql://") {
			dsn = strings.TrimPrefix(dsn, "postgres:") // postgres:<keyword/value DSN>
		}
		conn, err := pgx.Connect(ctx, dsn)
		if err != nil {
			return err
		}
		defer conn.Close(ctx)
		_, err = conn.Exec(ctx, c.Payload)
		return err

	default:
		return uerr.InvalidInputf("unknown compensation kind %q", c.Kind)
	}
}
