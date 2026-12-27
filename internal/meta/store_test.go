package meta

import (
	"context"
	"fmt"
	"net/url"
	"os"
	"path/filepath"
	"reflect"
	"sync"
	"testing"

	"github.com/jackc/pgx/v5"

	uerr "github.com/universal-recovery-engine/ure/internal/errors"
)

// Both backends must behave the same. PostgreSQL needs a disposable database:
// URE_TEST_POSTGRES_DSN=postgres://... go test ./internal/meta
func TestMetadataStore(t *testing.T) {
	t.Run("sqlite", func(t *testing.T) {
		path := filepath.Join(t.TempDir(), "metadata.db")
		testStore(t, func(t *testing.T) MetadataStore {
			s, err := OpenSQLite(path)
			if err != nil {
				t.Fatal(err)
			}
			return s
		})
	})
	t.Run("postgres", func(t *testing.T) {
		dsn := os.Getenv("URE_TEST_POSTGRES_DSN")
		if dsn == "" {
			t.Skip("URE_TEST_POSTGRES_DSN not set")
		}
		dsn = postgresTestSchema(t, dsn)
		testStore(t, func(t *testing.T) MetadataStore {
			s, err := OpenPostgres(context.Background(), dsn)
			if err != nil {
				t.Fatal(err)
			}
			return s
		})
	})
}

// postgresTestSchema returns a DSN (URL form) whose connections use a new, empty schema.
func postgresTestSchema(t *testing.T, dsn string) string {
	t.Helper()
	const schema = "ure_meta_it"
	ctx := context.Background()
	exec := func(q string) {
		t.Helper()
		conn, err := pgx.Connect(ctx, dsn)
		if err != nil {
			t.Fatal(err)
		}
		defer conn.Close(ctx)
		if _, err := conn.Exec(ctx, q); err != nil {
			t.Fatal(err)
		}
	}
	exec("DROP SCHEMA IF EXISTS " + schema + " CASCADE; CREATE SCHEMA " + schema)
	t.Cleanup(func() { exec("DROP SCHEMA IF EXISTS " + schema + " CASCADE") })
	u, err := url.Parse(dsn)
	if err != nil || u.Scheme == "" {
		t.Fatalf("URE_TEST_POSTGRES_DSN must be a postgres:// URL (%v)", err)
	}
	q := u.Query()
	q.Set("search_path", schema)
	u.RawQuery = q.Encode()
	return u.String()
}

func noErr(t *testing.T, err error) {
	t.Helper()
	if err != nil {
		t.Fatal(err)
	}
}

func same(t *testing.T, got, want any) {
	t.Helper()
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("got  %+v\nwant %+v", got, want)
	}
}

func notFound(t *testing.T, err error) {
	t.Helper()
	if !uerr.IsCode(err, uerr.CodeNotFound) {
		t.Fatalf("err = %v, want %s", err, uerr.CodeNotFound)
	}
}

// testStore runs its steps in order on one database. open connects to that same database again.
func testStore(t *testing.T, open func(*testing.T) MetadataStore) {
	ctx := context.Background()
	s := open(t)
	t.Cleanup(func() { _ = s.Close() })

	t.Run("resources", func(t *testing.T) {
		b := Resource{ID: "b", Kind: "directory", Path: "/data/ü 'x'", Excludes: []string{"*.tmp", "a,b"}, CreatedAt: "2026-01-02T00:00:00Z"}
		a := Resource{ID: "a", Kind: "postgres", Path: "a.json", DSN: "postgres://u:p@h/d", CreatedAt: "2026-01-01T00:00:00Z"}
		noErr(t, s.UpsertResource(ctx, b))
		noErr(t, s.UpsertResource(ctx, a))
		got, err := s.GetResource(ctx, "b")
		noErr(t, err)
		same(t, *got, b)

		changed := b
		changed.Path, changed.Excludes, changed.CreatedAt = "/new", nil, "2030-01-01T00:00:00Z"
		noErr(t, s.UpsertResource(ctx, changed))
		changed.CreatedAt = b.CreatedAt // an update keeps the registration time
		list, err := s.ListResources(ctx)
		noErr(t, err)
		same(t, list, []Resource{a, changed})

		noErr(t, s.DeleteResource(ctx, "b"))
		notFound(t, s.DeleteResource(ctx, "b"))
		_, err = s.GetResource(ctx, "b")
		notFound(t, err)
	})

	t.Run("checkpoints", func(t *testing.T) {
		old := CheckpointRecord{
			ID: "chk-1", ParentID: "chk-0", Label: "first", Tags: map[string]string{"env": "prod"}, MerkleRoot: "sha256:aa",
			HashAlgo: "sha256", Cipher: "aes-256-gcm", Compression: "zstd", LogicalBytes: 1 << 40, StoredBytes: 1 << 33,
			DedupRatio: 1.25, FileCount: 7, ChunkCount: 9, AvgEntropy: 7.99, Signed: true, KeyFingerprint: "fp",
			WormRetainUntil: "2030-01-01T00:00:00Z", ManifestPath: "/m/chk-1.json", CreatedAt: "2026-01-01T00:00:00Z",
		}
		newer := CheckpointRecord{ID: "chk-2", Tags: map[string]string{}, MerkleRoot: "sha256:bb", HashAlgo: "sha256",
			Cipher: "none", Compression: "none", DedupRatio: 1, ManifestPath: "/m/chk-2.json", CreatedAt: "2026-01-02T00:00:00Z"}
		noErr(t, s.CreateCheckpoint(ctx, old))
		noErr(t, s.CreateCheckpoint(ctx, newer))
		if err := s.CreateCheckpoint(ctx, old); err == nil {
			t.Fatal("a second checkpoint with the same id was accepted")
		}
		list, err := s.ListCheckpoints(ctx)
		noErr(t, err)
		same(t, list, []CheckpointRecord{newer, old})

		old.Label, old.Tags, old.Signed, old.WormRetainUntil = "renamed", map[string]string{"k": "v"}, false, ""
		noErr(t, s.UpdateCheckpoint(ctx, old))
		got, err := s.GetCheckpoint(ctx, old.ID)
		noErr(t, err)
		same(t, *got, old)

		noErr(t, s.DeleteCheckpoint(ctx, old.ID))
		notFound(t, s.DeleteCheckpoint(ctx, old.ID))
		notFound(t, s.UpdateCheckpoint(ctx, old))
		_, err = s.GetCheckpoint(ctx, old.ID)
		notFound(t, err)
	})

	t.Run("operations", func(t *testing.T) {
		op := func(id, kind, state, errText, started string) OperationRecord {
			return OperationRecord{OpID: id, Kind: kind, State: state, Error: errText, TargetCheckpointID: "chk-2",
				JournalPath: "/j/" + id, StartedAt: started, UpdatedAt: started}
		}
		before, start := "2026-01-01T00:00:00Z", "2026-01-02T00:00:00Z"
		done := op("op-1", "recovery", "INIT", "", start)
		noErr(t, s.UpsertOperation(ctx, done))
		done.State, done.PreRecoveryCheckpointID, done.CompletedAt = "COMMITTED", "chk-safety", "2026-01-02T00:01:00Z"
		noErr(t, s.UpsertOperation(ctx, done))
		got, err := s.GetOperation(ctx, "op-1")
		noErr(t, err)
		same(t, *got, done)
		_, err = s.GetOperation(ctx, "op-none")
		notFound(t, err)

		// Only op-1 used up the hourly budget: the others are too old, not started, refused, or no recovery.
		for _, o := range []OperationRecord{
			op("op-0", "recovery", "COMMITTED", "", before),
			op("op-2", "recovery", "INIT", "", start),
			op("op-3", "recovery", "ROLLED_BACK", PolicyRefusedPrefix+"needs approval", start),
			op("op-4", "other", "COMMITTED", "", start),
		} {
			noErr(t, s.UpsertOperation(ctx, o))
		}
		n, err := s.CountRecoveriesSince(ctx, start)
		noErr(t, err)
		same(t, n, 1)

		list, err := s.ListOperations(ctx, 2)
		noErr(t, err)
		if len(list) != 2 || list[0].OpID != "op-4" || list[1].OpID != "op-3" {
			t.Fatalf("newest two = %+v", list)
		}
	})

	t.Run("transactions", func(t *testing.T) {
		at := "2026-01-01T00:00:00Z"
		tx := TransactionRecord{ID: "tx-1", Label: "deploy", IdempotencyKey: "key", BaselineCheckpointID: "chk-2", Status: "active", CreatedAt: at, UpdatedAt: at}
		noErr(t, s.CreateTransaction(ctx, tx))
		dup := tx
		dup.ID = "tx-dup"
		if err := s.CreateTransaction(ctx, dup); err == nil {
			t.Fatal("a second transaction with the same idempotency key was accepted")
		}
		for _, id := range []string{"tx-2", "tx-3"} { // no key: must not collide
			noErr(t, s.CreateTransaction(ctx, TransactionRecord{ID: id, BaselineCheckpointID: "chk-2", Status: "active", CreatedAt: at, UpdatedAt: at}))
		}
		got, err := s.GetTransactionByIdempotencyKey(ctx, "key")
		noErr(t, err)
		same(t, *got, tx)
		for _, key := range []string{"", "unknown"} {
			if got, err := s.GetTransactionByIdempotencyKey(ctx, key); got != nil || err != nil {
				t.Fatalf("key %q: %+v %v", key, got, err)
			}
		}

		tx.Status, tx.Error, tx.UpdatedAt = "failed", "boom", "2026-01-01T00:05:00Z"
		noErr(t, s.UpdateTransaction(ctx, tx))
		got, err = s.GetTransaction(ctx, "tx-1")
		noErr(t, err)
		same(t, *got, tx)
		notFound(t, s.UpdateTransaction(ctx, TransactionRecord{ID: "tx-none"}))
		_, err = s.GetTransaction(ctx, "tx-none")
		notFound(t, err)
		list, err := s.ListTransactions(ctx)
		noErr(t, err)
		if len(list) != 3 || list[0].ID != "tx-3" || list[2].ID != "tx-1" {
			t.Fatalf("transactions = %+v", list)
		}

		for i, txID := range []string{"tx-1", "tx-1", "tx-2"} {
			c, err := s.AddCompensation(ctx, CompensationRecord{TxID: txID, Name: fmt.Sprint(i), Kind: "http", Target: "http://x", Method: "POST", Payload: `{"a":1}`})
			noErr(t, err)
			if want := []int{1, 2, 1}[i]; c.Seq != want || c.ID == 0 || c.Status != "pending" {
				t.Fatalf("compensation %d = %+v, want seq %d", i, c, want)
			}
		}
		comps, err := s.ListCompensations(ctx, "tx-1")
		noErr(t, err)
		if len(comps) != 2 || comps[0].Name != "0" || comps[1].Payload != `{"a":1}` {
			t.Fatalf("compensations = %+v", comps)
		}
		comps[0].Status, comps[0].Error = "failed", "refused"
		noErr(t, s.UpdateCompensation(ctx, comps[0]))
		after, err := s.ListCompensations(ctx, "tx-1")
		noErr(t, err)
		same(t, after, comps)
	})

	t.Run("policy", func(t *testing.T) {
		p, err := s.GetPolicy(ctx)
		noErr(t, err)
		want := DefaultPolicy()
		want.UpdatedAt = p.UpdatedAt
		same(t, *p, want)
		want.RequireApproval, want.RequireSigned, want.RetainCount, want.MaxEntropyDelta, want.ImmutableGlobs = true, true, 3, 0.5, []string{"*.key"}
		noErr(t, s.SetPolicy(ctx, want))

		// Opening the workspace again must not put the defaults back.
		again := open(t)
		defer again.Close()
		p, err = again.GetPolicy(ctx)
		noErr(t, err)
		want.UpdatedAt = p.UpdatedAt
		same(t, *p, want)
	})

	t.Run("audit", func(t *testing.T) {
		hash := func(seq int64, ts, event, actor, details, prev string) string {
			return fmt.Sprintf("%d|%s|%s|%s|%s|%d", seq, ts, event, actor, details, len(prev))
		}
		const writers = 8
		var wg sync.WaitGroup
		errs := make(chan error, writers)
		for i := range writers {
			wg.Add(1)
			go func() {
				defer wg.Done()
				_, err := s.AppendAudit(ctx, "2026-01-01T00:00:00Z", "corr", "event", "tester", fmt.Sprintf(`{"i":%d}`, i), hash)
				errs <- err
			}()
		}
		wg.Wait()
		close(errs)
		for err := range errs {
			noErr(t, err)
		}
		all, err := s.GetAllAudit(ctx)
		noErr(t, err)
		if len(all) != writers {
			t.Fatalf("%d entries, want %d", len(all), writers)
		}
		prev := GenesisHash
		for i, e := range all {
			if e.Seq != int64(i+1) || e.PrevHash != prev || e.EntryHash != hash(e.Seq, e.Timestamp, e.EventType, e.Actor, e.DetailsJSON, prev) {
				t.Fatalf("entry %d does not continue the chain: %+v", i, e)
			}
			prev = e.EntryHash
		}
		last, err := s.ListAudit(ctx, 2)
		noErr(t, err)
		same(t, last, []AuditEntry{all[writers-1], all[writers-2]})
	})
}
