package engine_test

import (
	"bytes"
	"context"
	"crypto/rand"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"

	"github.com/universal-recovery-engine/ure/internal/agent"
	"github.com/universal-recovery-engine/ure/internal/checkpoint"
	"github.com/universal-recovery-engine/ure/internal/engine"
	uerr "github.com/universal-recovery-engine/ure/internal/errors"
	"github.com/universal-recovery-engine/ure/internal/health"
	"github.com/universal-recovery-engine/ure/internal/mcp"
	"github.com/universal-recovery-engine/ure/internal/meta"
	"github.com/universal-recovery-engine/ure/internal/recovery"
	"github.com/universal-recovery-engine/ure/internal/server"
	"github.com/universal-recovery-engine/ure/pkg/uresdk"
)

func checkpointNow(t *testing.T, eng *engine.Engine, opts checkpoint.CreateOptions) *meta.CheckpointRecord {
	t.Helper()
	rec, _, err := eng.CreateCheckpoint(context.Background(), opts)
	if err != nil {
		t.Fatal(err)
	}
	return rec
}

func wantCode(t *testing.T, err error, code string) {
	t.Helper()
	if !uerr.IsCode(err, code) {
		t.Fatalf("err = %v, want %s", err, code)
	}
}

func crashAt(eng *engine.Engine, state recovery.State) {
	eng.Recovery.SetFaultInjector(func(s recovery.State, _ string) error {
		if s == state {
			return errors.New("injected fault")
		}
		return nil
	})
}

// The default storage directory lies inside the project: it must neither be captured nor overwritten.
func TestStorageInsideResourceIsLeftAlone(t *testing.T) {
	ctx := context.Background()
	project := t.TempDir()
	eng, err := engine.Init(ctx, engine.InitOptions{StorageDir: filepath.Join(project, ".ure")})
	if err != nil {
		t.Fatal(err)
	}
	defer eng.Close()
	if _, err := eng.AddResource(ctx, meta.Resource{ID: "p", Kind: "directory", Path: project}, "", "test"); err != nil {
		t.Fatal(err)
	}
	writeFile(t, filepath.Join(project, "a.txt"), "v1")
	cp := checkpointNow(t, eng, checkpoint.CreateOptions{})
	man, _, err := eng.Checkpoints.LoadManifest(ctx, cp.ID)
	if err != nil || len(man.Resources[0].Files) != 1 {
		t.Fatalf("captured %+v err=%v", man, err)
	}
	writeFile(t, filepath.Join(project, "a.txt"), "v2")
	if _, err := eng.ExecuteRecovery(ctx, recovery.ExecuteOptions{CheckpointID: cp.ID}); err != nil {
		t.Fatal(err)
	}
	assertFile(t, filepath.Join(project, "a.txt"), "v1")
	_, err = eng.AddResource(ctx, meta.Resource{ID: "self", Kind: "directory", Path: filepath.Join(project, ".ure", "keys")}, "", "test")
	wantCode(t, err, uerr.CodeInvalidInput)
}

// Two recoveries crashed one after the other: undoing them must end at the state before the first.
func TestDoctorUndoesNewestRecoveryFirst(t *testing.T) {
	ctx, _, dataDir, eng := setupWorkspace(t)
	a := filepath.Join(dataDir, "a.txt")
	writeFile(t, a, "v1")
	c1 := checkpointNow(t, eng, checkpoint.CreateOptions{})
	writeFile(t, a, "v2")
	c2 := checkpointNow(t, eng, checkpoint.CreateOptions{})
	writeFile(t, a, "live")
	crashAt(eng, recovery.StateProbingHealth)
	for _, id := range []string{c1.ID, c2.ID} {
		_, _ = eng.ExecuteRecovery(ctx, recovery.ExecuteOptions{CheckpointID: id})
	}
	eng.Recovery.SetFaultInjector(nil)
	rep, err := eng.Doctor(ctx, true, "", "test")
	if err != nil || !rep.Healthy {
		t.Fatalf("doctor=%+v err=%v", rep, err)
	}
	assertFile(t, a, "live")
}

// A later recovery of one resource must not keep the others half restored.
func TestDoctorRollsBackResourcesNotSuperseded(t *testing.T) {
	ctx, _, dataDir, eng := setupWorkspace(t)
	other := t.TempDir()
	if _, err := eng.AddResource(ctx, meta.Resource{ID: "other", Kind: "directory", Path: other}, "", "test"); err != nil {
		t.Fatal(err)
	}
	a, b := filepath.Join(dataDir, "a.txt"), filepath.Join(other, "b.txt")
	writeFile(t, a, "a1")
	writeFile(t, b, "b1")
	both := checkpointNow(t, eng, checkpoint.CreateOptions{})
	onlyOther := checkpointNow(t, eng, checkpoint.CreateOptions{ResourceIDs: []string{"other"}})
	writeFile(t, a, "a-live")
	writeFile(t, b, "b-live")
	crashAt(eng, recovery.StateProbingHealth)
	_, _ = eng.ExecuteRecovery(ctx, recovery.ExecuteOptions{CheckpointID: both.ID})
	eng.Recovery.SetFaultInjector(nil)
	if _, err := eng.ExecuteRecovery(ctx, recovery.ExecuteOptions{CheckpointID: onlyOther.ID}); err != nil {
		t.Fatal(err)
	}
	rep, err := eng.Doctor(ctx, true, "", "test")
	if err != nil || !rep.Healthy {
		t.Fatalf("doctor=%+v err=%v", rep, err)
	}
	assertFile(t, a, "a-live")
	assertFile(t, b, "b1")
	if rep, _ := eng.Doctor(ctx, false, "", "test"); !rep.Healthy {
		t.Fatalf("second doctor=%+v", rep)
	}
}

func TestRecoveryNeedsTheResourceRegistered(t *testing.T) {
	ctx, _, dataDir, eng := setupWorkspace(t)
	a := filepath.Join(dataDir, "a.txt")
	writeFile(t, a, "v1")
	cp := checkpointNow(t, eng, checkpoint.CreateOptions{})
	list, _ := eng.Store.ListResources(ctx)
	for _, r := range list {
		if err := eng.RemoveResource(ctx, r.ID, "", "test"); err != nil {
			t.Fatal(err)
		}
	}
	writeFile(t, a, "v2")
	_, err := eng.ExecuteRecovery(ctx, recovery.ExecuteOptions{CheckpointID: cp.ID})
	wantCode(t, err, uerr.CodeInvalidInput)
	assertFile(t, a, "v2")
}

func TestDoctorRefusesForgedJournalPaths(t *testing.T) {
	ctx, storageDir, dataDir, eng := setupWorkspace(t)
	writeFile(t, filepath.Join(dataDir, "a.txt"), "v1")
	list, _ := eng.Store.ListResources(ctx)
	victim := filepath.Join(t.TempDir(), "victim.txt")
	writeFile(t, victim, "precious")
	raw, _ := json.Marshal(recovery.Journal{OpID: "rec-forged", State: recovery.StateAtomicSwapping, StartedAt: time.Now().UTC().Format(time.RFC3339Nano),
		SwappedFiles: []recovery.SwappedEntry{{ResourceID: list[0].ID, TargetPath: victim, Action: "create"}}})
	writeFile(t, filepath.Join(storageDir, "journal", "rec-forged.json"), string(raw))
	rep, err := eng.Doctor(ctx, true, "", "test")
	if err != nil || rep.Healthy {
		t.Fatalf("doctor=%+v err=%v", rep, err)
	}
	assertFile(t, victim, "precious")
}

func TestImmutableGlobsNeedApproval(t *testing.T) {
	ctx, _, dataDir, eng := setupWorkspace(t)
	ledger := filepath.Join(dataDir, "ledger.txt")
	writeFile(t, ledger, "v1")
	cp := checkpointNow(t, eng, checkpoint.CreateOptions{})
	p, _ := eng.Policy.Get(ctx)
	p.ImmutableGlobs = []string{"ledger.txt"}
	if err := eng.SetPolicy(ctx, *p, "", "test"); err != nil {
		t.Fatal(err)
	}
	if _, err := eng.ExecuteRecovery(ctx, recovery.ExecuteOptions{CheckpointID: cp.ID}); err != nil {
		t.Fatalf("nothing changes, so nothing is violated: %v", err)
	}
	writeFile(t, ledger, "v2")
	plan, err := eng.Recovery.Plan(ctx, cp.ID)
	if err != nil || plan.PolicyAllowed {
		t.Fatalf("plan=%+v err=%v", plan, err)
	}
	_, err = eng.ExecuteRecovery(ctx, recovery.ExecuteOptions{CheckpointID: cp.ID})
	wantCode(t, err, uerr.CodePolicy)
	assertFile(t, ledger, "v2")
	if _, err := eng.ExecuteRecovery(ctx, recovery.ExecuteOptions{CheckpointID: cp.ID, Approve: true}); err != nil {
		t.Fatal(err)
	}
	assertFile(t, ledger, "v1")
}

// A checkpoint taken after bit rot must repair the chunk instead of referring to the damaged one.
func TestCheckpointRepairsDamagedChunk(t *testing.T) {
	ctx, storageDir, dataDir, eng := setupWorkspace(t)
	writeFile(t, filepath.Join(dataDir, "a.txt"), "some content")
	checkpointNow(t, eng, checkpoint.CreateOptions{})
	_ = filepath.WalkDir(filepath.Join(storageDir, "objects"), func(p string, d os.DirEntry, _ error) error {
		if !d.IsDir() {
			_ = os.Chmod(p, 0o600)
			_ = os.WriteFile(p, []byte("rot"), 0o600)
		}
		return nil
	})
	cp := checkpointNow(t, eng, checkpoint.CreateOptions{})
	if _, err := eng.VerifyCheckpoint(ctx, cp.ID, ""); err != nil {
		t.Fatal(err)
	}
}

func TestWrongKeyIsRefusedOnOpen(t *testing.T) {
	ctx := context.Background()
	storage := filepath.Join(t.TempDir(), "s")
	data := t.TempDir()
	writeFile(t, filepath.Join(data, "a.txt"), "secret")
	t.Setenv("URE_PASSPHRASE", "right")
	eng, err := engine.Init(ctx, engine.InitOptions{StorageDir: storage, Cipher: "aes-256-gcm"})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := eng.AddResource(ctx, meta.Resource{ID: "d", Kind: "directory", Path: data}, "", "test"); err != nil {
		t.Fatal(err)
	}
	cp := checkpointNow(t, eng, checkpoint.CreateOptions{})
	_ = eng.Close()
	t.Setenv("URE_PASSPHRASE", "wrong")
	_, err = engine.Open(ctx, storage)
	wantCode(t, err, uerr.CodeCrypto)
	t.Setenv("URE_PASSPHRASE", "right")
	if eng, err = engine.Open(ctx, storage); err != nil {
		t.Fatal(err)
	}
	defer eng.Close()
	writeFile(t, filepath.Join(data, "a.txt"), "changed")
	if _, err := eng.ExecuteRecovery(ctx, recovery.ExecuteOptions{CheckpointID: cp.ID}); err != nil {
		t.Fatal(err)
	}
	assertFile(t, filepath.Join(data, "a.txt"), "secret")
}

func TestSQLiteCheckpointLeavesDatabaseAlone(t *testing.T) {
	ctx, _, _, eng := setupWorkspace(t)
	dbPath := filepath.Join(t.TempDir(), "app.db")
	db, err := sql.Open("sqlite", filepath.ToSlash(dbPath))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	db.SetMaxOpenConns(1)
	if _, err := db.Exec(`CREATE TABLE t (x); INSERT INTO t VALUES (1)`); err != nil {
		t.Fatal(err)
	}
	if _, err := eng.AddResource(ctx, meta.Resource{ID: "db", Kind: "sqlite", Path: dbPath}, "", "test"); err != nil {
		t.Fatal(err)
	}
	cp := checkpointNow(t, eng, checkpoint.CreateOptions{ResourceIDs: []string{"db"}})
	var mode string
	if err := db.QueryRow(`PRAGMA journal_mode`).Scan(&mode); err != nil || mode != "delete" {
		t.Fatalf("journal_mode=%s err=%v", mode, err)
	}
	// A locked database must stop checkpoint and recovery, not be copied while it is being written.
	if _, err := db.Exec(`BEGIN EXCLUSIVE; INSERT INTO t VALUES (2)`); err != nil {
		t.Fatal(err)
	}
	if _, err := eng.ExecuteRecovery(ctx, recovery.ExecuteOptions{CheckpointID: cp.ID}); err == nil {
		t.Fatal("recovery ran over a locked database")
	}
	if _, err := db.Exec(`COMMIT`); err != nil {
		t.Fatal(err)
	}
	var n int
	if err := db.QueryRow(`SELECT COUNT(*) FROM t`).Scan(&n); err != nil || n != 2 {
		t.Fatalf("rows=%d err=%v", n, err)
	}
}

func TestFileReplacedByNestedDirectories(t *testing.T) {
	ctx, _, dataDir, eng := setupWorkspace(t)
	x := filepath.Join(dataDir, "x")
	writeFile(t, x, "file")
	cp := checkpointNow(t, eng, checkpoint.CreateOptions{})
	_ = os.Remove(x)
	writeFile(t, filepath.Join(x, "sub", "deep", "b.txt"), "new")
	bad := []health.Probe{{Kind: "tcp", Target: "127.0.0.1:1", TimeoutMS: 200}}
	_, err := eng.ExecuteRecovery(ctx, recovery.ExecuteOptions{CheckpointID: cp.ID, HealthProbes: bad})
	wantCode(t, err, uerr.CodeHealthCheckFailed)
	assertFile(t, filepath.Join(x, "sub", "deep", "b.txt"), "new")
	if _, err := eng.ExecuteRecovery(ctx, recovery.ExecuteOptions{CheckpointID: cp.ID}); err != nil {
		t.Fatal(err)
	}
	assertFile(t, x, "file")
}

// Encrypting under a new name shows up as deleted plus added files, never as modified ones.
func TestPruneFrozenWhenNewestCheckpointIsEncrypted(t *testing.T) {
	ctx, _, dataDir, eng := setupWorkspace(t)
	doc := filepath.Join(dataDir, "report.txt")
	writeFile(t, doc, strings.Repeat("quarterly report ", 400))
	good := checkpointNow(t, eng, checkpoint.CreateOptions{})
	_ = os.Remove(doc)
	noise := make([]byte, 8192)
	_, _ = rand.Read(noise)
	writeFile(t, doc+".locked", string(noise))
	checkpointNow(t, eng, checkpoint.CreateOptions{})
	p, _ := eng.Policy.Get(ctx)
	p.RetainCount = 1
	if err := eng.SetPolicy(ctx, *p, "", "test"); err != nil {
		t.Fatal(err)
	}
	_, err := eng.Prune(ctx, false, "", "test")
	wantCode(t, err, uerr.CodePolicy)
	if _, err := eng.Store.GetCheckpoint(ctx, good.ID); err != nil {
		t.Fatal("the last good checkpoint was pruned")
	}
}

func TestCompensationsCannotTouchTheWorkspace(t *testing.T) {
	ctx, storageDir, dataDir, eng := setupWorkspace(t)
	writeFile(t, filepath.Join(dataDir, "a.txt"), "x")
	tx, err := eng.Saga.Begin(ctx, "t", "key-1", "", "test")
	if err != nil {
		t.Fatal(err)
	}
	db := filepath.Join(storageDir, "metadata.db")
	_, err = eng.Saga.AddCompensation(ctx, tx.ID, "c", "sql", "sqlite:"+db, "", "DELETE FROM audit")
	wantCode(t, err, uerr.CodePolicy)
	_, err = eng.Saga.AddCompensation(ctx, tx.ID, "c", "file_delete", db, "", "")
	wantCode(t, err, uerr.CodePolicy)
	own := filepath.Join(t.TempDir(), "own.db")
	if _, err := eng.Saga.AddCompensation(ctx, tx.ID, "c", "sql", "sqlite:"+own, "", "ATTACH '"+filepath.ToSlash(db)+"' AS m"); err != nil {
		t.Fatal(err)
	}
	if _, err := eng.Saga.Abort(ctx, tx.ID, true, "", "test"); err == nil {
		t.Fatal("ATTACH reached the workspace database")
	}
	_, err = eng.Saga.Begin(ctx, "t", "key-1", "", "test")
	wantCode(t, err, uerr.CodeInvalidInput)
}

func TestMCPAgentCannotRedirectResource(t *testing.T) {
	ctx, _, _, eng := setupWorkspace(t)
	list, _ := eng.Store.ListResources(ctx)
	call := func(id string) string {
		req, _ := json.Marshal(map[string]any{"jsonrpc": "2.0", "id": 1, "method": "tools/call", "params": map[string]any{
			"name": "ure_resource_add", "arguments": map[string]any{"id": id, "kind": "directory", "path": t.TempDir()}}})
		var out bytes.Buffer
		if err := mcp.NewServer(eng).Serve(ctx, bytes.NewReader(append(req, '\n')), &out); err != nil {
			t.Fatal(err)
		}
		return out.String()
	}
	if out := call(list[0].ID); !strings.Contains(out, `"isError":true`) {
		t.Fatal(out)
	}
	if out := call("brand-new"); strings.Contains(out, `"isError":true`) {
		t.Fatal(out)
	}
}

func TestGuardReportsExcludedFilesAndStopsLeftovers(t *testing.T) {
	ctx, _, dataDir, eng := setupWorkspace(t)
	writeFile(t, filepath.Join(dataDir, "a.txt"), "x")
	writeFile(t, filepath.Join(dataDir, ".env"), "KEY=1")
	list, _ := eng.Store.ListResources(ctx)
	r := list[0]
	r.Excludes = []string{".env"}
	if _, err := eng.AddResource(ctx, r, "", "test"); err != nil {
		t.Fatal(err)
	}
	rep, err := runAgent(t, eng, "excluded", dataDir, agent.GuardOptions{MaxDeleted: -1, DenyGlobs: []string{".env"}})
	wantCode(t, err, uerr.CodePolicy)
	if len(rep.Violations) != 1 || !strings.Contains(rep.Violations[0], "excluded") {
		t.Fatalf("violations=%v", rep.Violations)
	}
	if _, err := runAgent(t, eng, "background", dataDir, agent.GuardOptions{MaxDeleted: -1}); err != nil {
		t.Fatal(err)
	}
	time.Sleep(2500 * time.Millisecond)
	if _, err := os.Stat(filepath.Join(dataDir, "late.txt")); !os.IsNotExist(err) {
		t.Fatal("a process left behind by the agent kept running")
	}
}

// A root that is replaced by a link would redirect the whole recovery.
func TestRootReplacedByLinkIsRefused(t *testing.T) {
	ctx, _, dataDir, eng := setupWorkspace(t)
	writeFile(t, filepath.Join(dataDir, "a.txt"), "v1")
	cp := checkpointNow(t, eng, checkpoint.CreateOptions{})
	victim := t.TempDir()
	writeFile(t, filepath.Join(victim, "mine.txt"), "mine")
	if err := os.Rename(dataDir, dataDir+"-old"); err != nil {
		t.Fatal(err)
	}
	link := func() error { return os.Symlink(victim, dataDir) }
	if runtime.GOOS == "windows" { // junctions need no privilege
		link = func() error { return exec.Command("cmd", "/c", "mklink", "/J", dataDir, victim).Run() }
	}
	if err := link(); err != nil {
		t.Skip("links unavailable: ", err)
	}
	_, err := eng.ExecuteRecovery(ctx, recovery.ExecuteOptions{CheckpointID: cp.ID})
	wantCode(t, err, uerr.CodePolicy)
	assertFile(t, filepath.Join(victim, "mine.txt"), "mine")
	if _, err := os.Stat(filepath.Join(victim, "a.txt")); !os.IsNotExist(err) {
		t.Fatal("recovery wrote through the link")
	}
}

func TestMovedWorkspaceKeepsWorking(t *testing.T) {
	ctx := context.Background()
	base, data := t.TempDir(), t.TempDir()
	writeFile(t, filepath.Join(data, "a.txt"), "v1")
	eng, err := engine.Init(ctx, engine.InitOptions{StorageDir: filepath.Join(base, "old")})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := eng.AddResource(ctx, meta.Resource{ID: "d", Kind: "directory", Path: data}, "", "test"); err != nil {
		t.Fatal(err)
	}
	cp := checkpointNow(t, eng, checkpoint.CreateOptions{})
	_ = eng.Close()
	if err := os.Rename(filepath.Join(base, "old"), filepath.Join(base, "new")); err != nil {
		t.Fatal(err)
	}
	if eng, err = engine.Open(ctx, filepath.Join(base, "new")); err != nil {
		t.Fatal(err)
	}
	defer eng.Close()
	writeFile(t, filepath.Join(data, "a.txt"), "v2")
	if _, err := eng.ExecuteRecovery(ctx, recovery.ExecuteOptions{CheckpointID: cp.ID}); err != nil {
		t.Fatal(err)
	}
	assertFile(t, filepath.Join(data, "a.txt"), "v1")
}

func TestCheckpointOptionsAreValidated(t *testing.T) {
	ctx, _, dataDir, eng := setupWorkspace(t)
	writeFile(t, filepath.Join(dataDir, "a.txt"), "x")
	_, _, err := eng.CreateCheckpoint(ctx, checkpoint.CreateOptions{ResourceIDs: []string{"typo"}})
	wantCode(t, err, uerr.CodeNotFound)
	for _, h := range []int{-1, 1 << 40} {
		_, _, err = eng.CreateCheckpoint(ctx, checkpoint.CreateOptions{WormHours: h})
		wantCode(t, err, uerr.CodeInvalidInput)
	}
}

func TestAuditDetectsTruncationAndForgedCorrelation(t *testing.T) {
	ctx, storageDir, _, eng := setupWorkspace(t)
	for i := 0; i < 3; i++ {
		if _, err := eng.Audit.Log(ctx, fmt.Sprint("corr-", i), "test", "me", nil); err != nil {
			t.Fatal(err)
		}
	}
	head, err := eng.Audit.VerifyChain(ctx)
	if err != nil {
		t.Fatal(err)
	}
	db, err := sql.Open("sqlite", filepath.ToSlash(filepath.Join(storageDir, "metadata.db")))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	var table string
	if err := db.QueryRow(`SELECT name FROM sqlite_master WHERE type='table' AND name LIKE '%audit%'`).Scan(&table); err != nil {
		t.Fatal(err)
	}
	if _, err := db.Exec(`DELETE FROM ` + table + ` WHERE seq = (SELECT MAX(seq) FROM ` + table + `)`); err != nil {
		t.Fatal(err)
	}
	if _, err := eng.Audit.VerifyChain(ctx); err != nil {
		t.Fatalf("a truncated chain is consistent in itself: %v", err)
	}
	_, err = eng.Audit.VerifyChainFrom(ctx, head.HeadHash)
	wantCode(t, err, uerr.CodeIntegrity)
	if _, err := db.Exec(`UPDATE ` + table + ` SET correlation_id = 'forged' WHERE seq = 2`); err != nil {
		t.Fatal(err)
	}
	_, err = eng.Audit.VerifyChain(ctx)
	wantCode(t, err, uerr.CodeIntegrity)
}

func TestGoSDKOverHTTP(t *testing.T) {
	ctx, _, dataDir, eng := setupWorkspace(t)
	a := filepath.Join(dataDir, "a.txt")
	writeFile(t, a, "v1")
	srv := httptest.NewServer(server.New(eng, server.Options{Token: "tok"}).Handler())
	defer srv.Close()
	c := uresdk.NewHTTPClient(srv.URL, "tok")
	cp, err := c.CreateCheckpoint(ctx, uresdk.CheckpointRequest{Label: "v1"})
	if err != nil {
		t.Fatal(err)
	}
	writeFile(t, a, "v2")
	rep, err := c.Recover(ctx, uresdk.RecoverRequest{CheckpointID: cp.ID, HealthChecks: []uresdk.Probe{{Kind: "tcp", Target: "127.0.0.1:1", TimeoutMS: 200}}})
	var ue *uresdk.Error
	if !errors.As(err, &ue) || ue.Code != uerr.CodeHealthCheckFailed || ue.ExitCode != 6 || !rep.RolledBack {
		t.Fatalf("rep=%+v err=%#v", rep, err)
	}
	if doc, err := c.Doctor(ctx, false); err != nil || !doc.Healthy {
		t.Fatalf("doctor=%+v err=%v", doc, err)
	}
	p, err := c.GetPolicy(ctx)
	if err != nil {
		t.Fatal(err)
	}
	p.RetainCount = 1
	if err := c.SetPolicy(ctx, *p); err != nil {
		t.Fatal(err)
	}
	if pr, err := c.PruneCheckpoints(ctx, true); err != nil || !pr.DryRun || len(pr.Pruned) != 1 {
		t.Fatalf("prune=%+v err=%v", pr, err)
	}
	if err := c.DeleteCheckpoint(ctx, cp.ID); err != nil {
		t.Fatal(err)
	}
	if _, err := c.GC(ctx, false); err != nil {
		t.Fatal(err)
	}
	if ops, err := c.History(ctx, 5); err != nil || len(ops) != 1 {
		t.Fatalf("history=%+v err=%v", ops, err)
	}
	if list, err := c.ListAudit(ctx, 3); err != nil || len(list) != 3 {
		t.Fatalf("audit=%+v err=%v", list, err)
	}
	_, err = uresdk.NewHTTPClient(srv.URL, "nope").Status(ctx)
	if !errors.As(err, &ue) || ue.Code != "ERR_UNAUTHORIZED" {
		t.Fatalf("err=%v", err)
	}
}
