package audit

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"time"

	"github.com/universal-recovery-engine/ure/internal/crypto"
	uerr "github.com/universal-recovery-engine/ure/internal/errors"
	"github.com/universal-recovery-engine/ure/internal/meta"
)

// Ledger manages the hash-chained tamper-evident audit trail.
type Ledger struct {
	store meta.MetadataStore
}

func NewLedger(store meta.MetadataStore) *Ledger {
	return &Ledger{store: store}
}

// ComputeEntryHash computes SHA256(seq|timestamp|event_type|actor|details_json|prev_hash).
func ComputeEntryHash(seq int64, timestamp, eventType, actor, detailsJSON, prevHash string) string {
	canonical := fmt.Sprintf("%d|%s|%s|%s|%s|%s", seq, timestamp, eventType, actor, detailsJSON, prevHash)
	return crypto.SHA256Hex([]byte(canonical))
}

// Log scrubs secrets from details and appends a cryptographically chained entry.
func (l *Ledger) Log(ctx context.Context, correlationID, eventType, actor string, details map[string]any) (*meta.AuditEntry, error) {
	if actor == "" {
		actor = "system"
	}
	if correlationID == "" {
		rid, _ := crypto.RandomHex(8)
		correlationID = "corr-" + rid
	}
	scrubbed := crypto.ScrubMap(details)
	if scrubbed == nil {
		scrubbed = map[string]any{}
	}
	// correlation_id is a column of its own, which the entry hash does not cover; details are covered.
	scrubbed["correlation_id"] = correlationID
	// encoding/json sorts map keys canonically.
	rawDetails, err := json.Marshal(scrubbed)
	if err != nil {
		return nil, uerr.Internal("marshal audit details", err)
	}
	ts := time.Now().UTC().Format(time.RFC3339Nano)
	return l.store.AppendAudit(ctx, ts, correlationID, eventType, crypto.ScrubString(actor), string(rawDetails), ComputeEntryHash)
}

// VerifyResult reports the integrity state of the entire hash-chained audit ledger.
type VerifyResult struct {
	Valid       bool   `json:"valid"`
	Entries     int    `json:"entries"`
	HeadHash    string `json:"head_hash"`
	BrokenSeq   int64  `json:"broken_seq,omitempty"`
	FailureDesc string `json:"failure_desc,omitempty"`
}

// VerifyChain validates sequential numbering, prev_hash links, and recomputed entry hashes
// to detect any modification, deletion, or reordering of audit rows. Removing the newest rows leaves a
// valid shorter chain; VerifyChainFrom detects that.
func (l *Ledger) VerifyChain(ctx context.Context) (*VerifyResult, error) {
	return l.VerifyChainFrom(ctx, "")
}

// VerifyChainFrom also requires the chain to contain expectHead, a head hash noted earlier and kept
// outside the workspace.
func (l *Ledger) VerifyChainFrom(ctx context.Context, expectHead string) (*VerifyResult, error) {
	entries, err := l.store.GetAllAudit(ctx)
	if err != nil {
		return nil, err
	}
	res := &VerifyResult{
		Valid:    true,
		Entries:  len(entries),
		HeadHash: meta.GenesisHash,
	}
	expectedPrev := meta.GenesisHash
	expectedSeq := int64(1)
	headSeen := expectHead == "" || expectHead == meta.GenesisHash
	for _, e := range entries {
		if e.Seq != expectedSeq {
			res.Valid = false
			res.BrokenSeq = e.Seq
			res.FailureDesc = fmt.Sprintf("sequence gap or reorder: expected seq %d, found %d", expectedSeq, e.Seq)
			return res, uerr.Integrity(res.FailureDesc, nil)
		}
		if e.PrevHash != expectedPrev {
			res.Valid = false
			res.BrokenSeq = e.Seq
			res.FailureDesc = fmt.Sprintf("prev_hash mismatch at seq %d: expected %s, found %s", e.Seq, expectedPrev, e.PrevHash)
			return res, uerr.Integrity(res.FailureDesc, nil)
		}
		recomputed := ComputeEntryHash(e.Seq, e.Timestamp, e.EventType, e.Actor, e.DetailsJSON, e.PrevHash)
		if e.EntryHash != recomputed {
			res.Valid = false
			res.BrokenSeq = e.Seq
			res.FailureDesc = fmt.Sprintf("entry_hash tamper detected at seq %d: expected %s, found %s", e.Seq, recomputed, e.EntryHash)
			return res, uerr.Integrity(res.FailureDesc, nil)
		}
		var details struct {
			CorrelationID *string `json:"correlation_id"`
		}
		if json.Unmarshal([]byte(e.DetailsJSON), &details) == nil && details.CorrelationID != nil && *details.CorrelationID != e.CorrelationID {
			res.Valid = false
			res.BrokenSeq = e.Seq
			res.FailureDesc = fmt.Sprintf("correlation_id tamper detected at seq %d", e.Seq)
			return res, uerr.Integrity(res.FailureDesc, nil)
		}
		headSeen = headSeen || e.EntryHash == expectHead
		expectedPrev = e.EntryHash
		res.HeadHash = e.EntryHash
		expectedSeq++
	}
	if !headSeen {
		res.Valid = false
		res.FailureDesc = "expected head " + expectHead + " is not in the chain: entries were removed or the ledger was replaced"
		return res, uerr.Integrity(res.FailureDesc, nil)
	}
	return res, nil
}

func (l *Ledger) List(ctx context.Context, limit int) ([]meta.AuditEntry, error) {
	return l.store.ListAudit(ctx, limit)
}

func (l *Ledger) ExportJSONL(ctx context.Context, w io.Writer) (int, error) {
	entries, err := l.store.GetAllAudit(ctx)
	if err != nil {
		return 0, err
	}
	enc := json.NewEncoder(w)
	for _, e := range entries {
		if err := enc.Encode(e); err != nil {
			return 0, uerr.IO("export audit entry", err)
		}
	}
	return len(entries), nil
}
