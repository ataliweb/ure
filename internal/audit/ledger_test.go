package audit

import (
	"bytes"
	"context"
	"path/filepath"
	"strings"
	"testing"

	uerr "github.com/universal-recovery-engine/ure/internal/errors"
	"github.com/universal-recovery-engine/ure/internal/meta"
)

func TestAuditHashChainAndTamperDetection(t *testing.T) {
	ctx := context.Background()
	dbPath := filepath.Join(t.TempDir(), "metadata.db")
	store, err := meta.OpenSQLite(dbPath)
	if err != nil {
		t.Fatalf("OpenSQLite: %v", err)
	}
	defer store.Close()

	ledger := NewLedger(store)
	_, err = ledger.Log(ctx, "c1", "workspace.init", "system", map[string]any{"token": "secret-123"})
	if err != nil {
		t.Fatalf("Log 1: %v", err)
	}
	_, err = ledger.Log(ctx, "c2", "checkpoint.create", "cli", map[string]any{"id": "chk-1"})
	if err != nil {
		t.Fatalf("Log 2: %v", err)
	}
	_, err = ledger.Log(ctx, "c3", "recovery.commit", "cli", map[string]any{"id": "chk-1"})
	if err != nil {
		t.Fatalf("Log 3: %v", err)
	}

	res, err := ledger.VerifyChain(ctx)
	if err != nil || !res.Valid || res.Entries != 3 {
		t.Fatalf("VerifyChain expected valid 3 entries, got %+v err=%v", res, err)
	}

	var buf bytes.Buffer
	n, err := ledger.ExportJSONL(ctx, &buf)
	if err != nil || n != 3 {
		t.Fatalf("ExportJSONL: n=%d err=%v", n, err)
	}
	if strings.Contains(buf.String(), "secret-123") {
		t.Fatalf("secret leaked in exported audit JSONL: %s", buf.String())
	}

	// Tamper row 2 directly in SQLite and verify chain catches modification!
	if _, err := store.DB().Exec(`UPDATE audit SET details_json='{"id":"forged"}' WHERE seq=2`); err != nil {
		t.Fatalf("tamper SQL: %v", err)
	}
	badRes, err := ledger.VerifyChain(ctx)
	if err == nil || badRes.Valid || badRes.BrokenSeq != 2 || !uerr.IsCode(err, uerr.CodeIntegrity) {
		t.Fatalf("expected tamper detection at seq=2, got %+v err=%v", badRes, err)
	}

	// Delete row 1 and verify sequence gap/reorder is caught!
	if _, err := store.DB().Exec(`DELETE FROM audit WHERE seq=1`); err != nil {
		t.Fatalf("delete SQL: %v", err)
	}
	gapRes, err := ledger.VerifyChain(ctx)
	if err == nil || gapRes.Valid || !uerr.IsCode(err, uerr.CodeIntegrity) {
		t.Fatalf("expected deletion detection, got %+v err=%v", gapRes, err)
	}
}
