package saga

import (
	"bytes"
	"context"
	"database/sql"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"
	_ "modernc.org/sqlite"

	"github.com/universal-recovery-engine/ure/internal/audit"
	"github.com/universal-recovery-engine/ure/internal/checkpoint"
	"github.com/universal-recovery-engine/ure/internal/crypto"
	uerr "github.com/universal-recovery-engine/ure/internal/errors"
	"github.com/universal-recovery-engine/ure/internal/meta"
	"github.com/universal-recovery-engine/ure/internal/recovery"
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
	if tx.Status != "active" {
		return nil, uerr.InvalidInputf("transaction %s is %s (cannot abort)", txID, tx.Status)
	}

	comps, err := m.store.ListCompensations(ctx, txID)
	if err != nil {
		return nil, err
	}

	var compErrs []string
	// Strict LIFO execution order.
	for i := len(comps) - 1; i >= 0; i-- {
		c := &comps[i]
		cerr := m.executeCompensationWithRetry(ctx, *c)
		if cerr != nil {
			c.Status = "failed"
			c.Error = crypto.ScrubString(cerr.Error())
			compErrs = append(compErrs, fmt.Sprintf("%s: %s", c.Name, c.Error))
		} else {
			c.Status = "executed"
			c.Error = ""
		}
		_ = m.store.UpdateCompensation(ctx, *c)
	}

	recReport, recErr := m.recovery.Execute(ctx, recovery.ExecuteOptions{
		CheckpointID:  tx.BaselineCheckpointID,
		Approve:       approve,
		SkipSafety:    true,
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
	_ = m.store.UpdateTransaction(ctx, *tx)

	if m.audit != nil {
		_, _ = m.audit.Log(ctx, corrID, "tx.abort", actor, map[string]any{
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
	return res, nil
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
			_, err = db.ExecContext(ctx, c.Payload)
			return err
		}
		dsn := strings.TrimPrefix(c.Target, "postgres:")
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
