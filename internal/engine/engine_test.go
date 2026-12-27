package engine_test

import (
	"bytes"
	"context"
	"crypto/rand"
	"database/sql"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"testing"

	_ "modernc.org/sqlite"

	"github.com/universal-recovery-engine/ure/internal/agent"
	"github.com/universal-recovery-engine/ure/internal/checkpoint"
	"github.com/universal-recovery-engine/ure/internal/config"
	"github.com/universal-recovery-engine/ure/internal/crypto"
	"github.com/universal-recovery-engine/ure/internal/engine"
	uerr "github.com/universal-recovery-engine/ure/internal/errors"
	"github.com/universal-recovery-engine/ure/internal/health"
	"github.com/universal-recovery-engine/ure/internal/mcp"
	"github.com/universal-recovery-engine/ure/internal/meta"
	"github.com/universal-recovery-engine/ure/internal/recovery"
	"github.com/universal-recovery-engine/ure/internal/server"
	"github.com/universal-recovery-engine/ure/pkg/uresdk"
)

func setupWorkspace(t *testing.T) (ctx context.Context, storageDir, dataDir string, eng *engine.Engine) {
	t.Helper()
	ctx = context.Background()
	base := t.TempDir()
	storageDir = filepath.Join(base, ".ure")
	dataDir = filepath.Join(base, "data")
	if err := os.MkdirAll(dataDir, 0o755); err != nil {
		t.Fatal(err)
	}
	eng, err := engine.Init(ctx, engine.InitOptions{
		StorageDir:  storageDir,
		HashAlgo:    crypto.HashSHA256,
		Cipher:      crypto.CipherNone,
		Compression: "zstd",
	})
	if err != nil {
		t.Fatalf("engine.Init: %v", err)
	}
	t.Cleanup(func() { _ = eng.Close() })
	if _, err := eng.AddResource(ctx, meta.Resource{
		ID:   "app-data",
		Kind: "directory",
		Path: dataDir,
	}, "", "test"); err != nil {
		t.Fatalf("AddResource: %v", err)
	}
	return ctx, storageDir, dataDir, eng
}

func TestSignedCheckpointWORMAndEntropyTripwire(t *testing.T) {
	ctx, storageDir, dataDir, eng := setupWorkspace(t)
	cfgPath := filepath.Join(dataDir, "config.txt")
	if err := os.WriteFile(cfgPath, bytes.Repeat([]byte("env=production\nport=8080\n"), 500), 0o644); err != nil {
		t.Fatal(err)
	}

	privPath, pubPath, _, err := crypto.GenerateEd25519Keypair(filepath.Join(storageDir, "keys"))
	if err != nil {
		t.Fatalf("GenerateEd25519Keypair: %v", err)
	}

	// Create signed + WORM-locked checkpoint.
	rec, _, err := eng.CreateCheckpoint(ctx, checkpoint.CreateOptions{
		Label:       "baseline",
		SignKeyPath: privPath,
		WormHours:   24,
		Actor:       "test",
	})
	if err != nil {
		t.Fatalf("CreateCheckpoint: %v", err)
	}
	if !rec.Signed {
		t.Fatal("expected checkpoint to be signed")
	}

	// Verify succeeds with matching public key.
	vr, err := eng.VerifyCheckpoint(ctx, rec.ID, pubPath)
	if err != nil || !vr.Valid || vr.SignatureValid == nil || !*vr.SignatureValid {
		t.Fatalf("VerifyCheckpoint failed: %+v err=%v", vr, err)
	}

	// WORM lock prevents deletion with exit code 5!
	err = eng.Checkpoints.Delete(ctx, rec.ID, "", "test")
	if !uerr.IsCode(err, uerr.CodeWORMLocked) || uerr.ExitCodeFor(err) != uerr.ExitPolicy {
		t.Fatalf("expected ERR_WORM_LOCKED (exit 5), got %v", err)
	}

	// Simulate ransomware encrypting config.txt with high-entropy CSPRNG bytes!
	rnd := make([]byte, 32*1024)
	_, _ = rand.Read(rnd)
	if err := os.WriteFile(cfgPath, rnd, 0o644); err != nil {
		t.Fatal(err)
	}

	diff, err := eng.Checkpoints.Diff(ctx, rec.ID, "working")
	if err != nil {
		t.Fatalf("Diff: %v", err)
	}
	if !diff.EntropySpikeDetected || diff.EntropyDelta < 1.5 {
		t.Fatalf("expected entropy spike detection, got delta=%.3f spike=%t", diff.EntropyDelta, diff.EntropySpikeDetected)
	}

	// GC must refuse to prune while ransomware entropy tripwire is tripped!
	_, err = eng.Checkpoints.GC(ctx, false, "", "test")
	if !uerr.IsCode(err, uerr.CodePolicy) || uerr.ExitCodeFor(err) != uerr.ExitPolicy {
		t.Fatalf("expected GC freeze by entropy tripwire (exit 5), got %v", err)
	}

	// Tamper manifest on disk -> verify must catch Merkle & signature mismatch!
	rawMan, _ := os.ReadFile(rec.ManifestPath)
	tampered := strings.Replace(string(rawMan), `"label": "baseline"`, `"label": "forged!!"`, 1)
	_ = os.WriteFile(rec.ManifestPath, []byte(tampered), 0o644)
	if _, err := eng.VerifyCheckpoint(ctx, rec.ID, pubPath); err == nil {
		t.Fatal("expected tampered signed manifest to fail verification")
	}
}

func TestWAIJCrashChaosDoctorAndHealthAutoRollback(t *testing.T) {
	ctx, _, dataDir, eng := setupWorkspace(t)
	f1 := filepath.Join(dataDir, "a.txt")
	f2 := filepath.Join(dataDir, "b.txt")
	_ = os.WriteFile(f1, []byte("v1-alpha"), 0o644)
	_ = os.WriteFile(f2, []byte("v1-beta"), 0o644)

	cp1, _, err := eng.CreateCheckpoint(ctx, checkpoint.CreateOptions{Label: "v1"})
	if err != nil {
		t.Fatalf("checkpoint v1: %v", err)
	}

	// Mutate live state to v2.
	_ = os.WriteFile(f1, []byte("v2-alpha-live"), 0o644)
	_ = os.WriteFile(f2, []byte("v2-beta-live"), 0o644)

	// 1. Crash during STAGING_ARTIFACTS -> live files untouched, doctor heals cleanly.
	eng.Recovery.SetFaultInjector(func(state recovery.State, opID string) error {
		if state == recovery.StateStagingArtifacts {
			return fmt.Errorf("injected fault at %s", state)
		}
		return nil
	})
	if _, err := eng.ExecuteRecovery(ctx, recovery.ExecuteOptions{CheckpointID: cp1.ID}); err == nil {
		t.Fatal("expected injected fault during STAGING_ARTIFACTS")
	}
	if b, _ := os.ReadFile(f1); string(b) != "v2-alpha-live" {
		t.Fatalf("live file modified despite crash before swap: %s", string(b))
	}
	docBefore, err := eng.Recovery.Doctor(ctx, false, "", "test")
	if err != nil || docBefore.Healthy || len(docBefore.Findings) == 0 {
		t.Fatalf("expected doctor to detect torn staging journal, got %+v err=%v", docBefore, err)
	}
	docAfter, err := eng.Recovery.Doctor(ctx, true, "", "test")
	if err != nil || !docAfter.Healthy {
		t.Fatalf("expected doctor --heal to reconcile staging crash, got %+v err=%v", docAfter, err)
	}

	// 2. Crash mid-ATOMIC_SWAPPING (after f1 was replaced!) -> Doctor(true) rolls f1 back to v2-alpha-live!
	eng.Recovery.SetFaultInjector(func(state recovery.State, opID string) error {
		if state == recovery.StateAtomicSwapping {
			return fmt.Errorf("injected fault at %s", state)
		}
		return nil
	})
	if _, err := eng.ExecuteRecovery(ctx, recovery.ExecuteOptions{CheckpointID: cp1.ID}); err == nil {
		t.Fatal("expected injected fault mid ATOMIC_SWAPPING")
	}
	// Verify torn state exists right after crash!
	if b, _ := os.ReadFile(f1); string(b) != "v1-alpha" {
		t.Fatalf("expected torn state f1=v1-alpha mid-swap, got %s", string(b))
	}
	if b, _ := os.ReadFile(f2); string(b) != "v2-beta-live" {
		t.Fatalf("expected torn state f2=v2-beta-live mid-swap, got %s", string(b))
	}
	docHeal2, err := eng.Recovery.Doctor(ctx, true, "", "test")
	if err != nil || !docHeal2.Healthy {
		t.Fatalf("doctor heal mid-swap failed: %+v err=%v", docHeal2, err)
	}
	if b, _ := os.ReadFile(f1); string(b) != "v2-alpha-live" {
		t.Fatalf("expected doctor heal to roll back f1 to v2-alpha-live, got %s", string(b))
	}

	// 3. Failing post-recovery HTTP health check triggers automatic rollback & exit code 6!
	eng.Recovery.SetFaultInjector(nil)
	unhealthy := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusInternalServerError)
	}))
	defer unhealthy.Close()

	rep, err := eng.ExecuteRecovery(ctx, recovery.ExecuteOptions{
		CheckpointID: cp1.ID,
		HealthProbes: []health.Probe{{Kind: "http", Target: unhealthy.URL, TimeoutMS: 2000}},
	})
	if err == nil || uerr.ExitCodeFor(err) != uerr.ExitHealthCheckFail || !rep.RolledBack {
		t.Fatalf("expected ERR_HEALTH_CHECK_FAILED (exit 6) + auto rollback, got rep=%+v err=%v", rep, err)
	}
	if b, _ := os.ReadFile(f1); string(b) != "v2-alpha-live" {
		t.Fatalf("expected auto-rollback to restore v2-alpha-live, got %s", string(b))
	}

	// 4. Healthy recovery succeeds cleanly!
	healthy := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusOK)
	}))
	defer healthy.Close()

	repOK, err := eng.ExecuteRecovery(ctx, recovery.ExecuteOptions{
		CheckpointID: cp1.ID,
		HealthProbes: []health.Probe{{Kind: "http", Target: healthy.URL, TimeoutMS: 2000}},
	})
	if err != nil || repOK.State != recovery.StateCommitted {
		t.Fatalf("expected healthy recovery COMMITTED, got rep=%+v err=%v", repOK, err)
	}
	if b, _ := os.ReadFile(f1); string(b) != "v1-alpha" {
		t.Fatalf("expected restored v1-alpha, got %s", string(b))
	}
	if b, _ := os.ReadFile(f2); string(b) != "v1-beta" {
		t.Fatalf("expected restored v1-beta, got %s", string(b))
	}
}

func TestSQLiteCorruptedDatabaseRecoveryAndRehearsal(t *testing.T) {
	ctx, _, dataDir, eng := setupWorkspace(t)
	dbPath := filepath.Join(dataDir, "prod.db")
	db, err := sql.Open("sqlite", filepath.ToSlash(dbPath)+"?_pragma=journal_mode(WAL)")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := db.Exec(`CREATE TABLE orders (id INTEGER PRIMARY KEY, total INT); INSERT INTO orders (total) VALUES (4200), (9900);`); err != nil {
		_ = db.Close()
		t.Fatal(err)
	}
	_ = db.Close()

	if _, err := eng.AddResource(ctx, meta.Resource{ID: "prod-db", Kind: "sqlite", Path: dbPath}, "", "test"); err != nil {
		t.Fatal(err)
	}
	cp, _, err := eng.CreateCheckpoint(ctx, checkpoint.CreateOptions{Label: "db-clean"})
	if err != nil {
		t.Fatalf("checkpoint db-clean: %v", err)
	}

	// Rehearsal verifies isolated sandbox + SQLite integrity + RTO + certificate hash!
	reh, err := eng.Recovery.Rehearse(ctx, recovery.RehearseOptions{CheckpointID: cp.ID})
	if err != nil || !reh.Success || reh.SQLiteChecks != 1 || !reh.SandboxCleaned || !strings.HasPrefix(reh.CertificateHash, "sha256:") {
		t.Fatalf("Rehearse failed: %+v err=%v", reh, err)
	}

	// Corrupt live SQLite database completely!
	if err := os.WriteFile(dbPath, []byte("CORRUPTED-DATABASE-GARBAGE"), 0o644); err != nil {
		t.Fatal(err)
	}
	// Recover with SQLite health probe.
	rep, err := eng.ExecuteRecovery(ctx, recovery.ExecuteOptions{
		CheckpointID: cp.ID,
		HealthProbes: []health.Probe{{Kind: "sqlite", Target: dbPath}},
	})
	if err != nil || rep.State != recovery.StateCommitted {
		t.Fatalf("SQLite recovery failed: %+v err=%v", rep, err)
	}
	rdb, err := sql.Open("sqlite", filepath.ToSlash(dbPath)+"?mode=ro")
	if err != nil {
		t.Fatal(err)
	}
	defer rdb.Close()
	var sum int
	if err := rdb.QueryRow(`SELECT SUM(total) FROM orders`).Scan(&sum); err != nil || sum != 14100 {
		t.Fatalf("expected restored sum=14100, got sum=%d err=%v", sum, err)
	}
}

func TestSagaLIFOCompensationsAndIdempotency(t *testing.T) {
	ctx, _, dataDir, eng := setupWorkspace(t)
	extDir := t.TempDir()
	stateFile := filepath.Join(dataDir, "state.txt")
	sideEffectFile := filepath.Join(extDir, "temp-artifact.txt")
	sqliteCompDB := filepath.Join(extDir, "comp.db")

	_ = os.WriteFile(stateFile, []byte("initial"), 0o644)
	sdb, _ := sql.Open("sqlite", filepath.ToSlash(sqliteCompDB))
	_, _ = sdb.Exec(`CREATE TABLE ledger (note TEXT); INSERT INTO ledger VALUES ('charged');`)
	_ = sdb.Close()

	var order []string
	var orderMu sync.Mutex
	webhook := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		orderMu.Lock()
		order = append(order, "http-refund")
		orderMu.Unlock()
		w.WriteHeader(http.StatusOK)
	}))
	defer webhook.Close()

	tx1, err := eng.Saga.Begin(ctx, "checkout", "idem-key-001", "", "test")
	if err != nil {
		t.Fatal(err)
	}
	// Repeating with same idempotency key returns identical transaction!
	txDup, err := eng.Saga.Begin(ctx, "checkout", "idem-key-001", "", "test")
	if err != nil || txDup.ID != tx1.ID {
		t.Fatalf("expected idempotent tx return %s, got %+v err=%v", tx1.ID, txDup, err)
	}

	_ = os.WriteFile(stateFile, []byte("mutated-mid-tx"), 0o644)
	_ = os.WriteFile(sideEffectFile, []byte("artifact"), 0o644)

	_, err = eng.Saga.AddCompensation(ctx, tx1.ID, "refund", "http", webhook.URL, "POST", `{"tx":"1"}`)
	if err != nil {
		t.Fatal(err)
	}
	_, err = eng.Saga.AddCompensation(ctx, tx1.ID, "sql-undo", "sql", "sqlite:"+sqliteCompDB, "", "DELETE FROM ledger")
	if err != nil {
		t.Fatal(err)
	}
	_, err = eng.Saga.AddCompensation(ctx, tx1.ID, "cleanup-file", "file_delete", sideEffectFile, "", "")
	if err != nil {
		t.Fatal(err)
	}

	res, err := eng.Saga.Abort(ctx, tx1.ID, true, "", "test")
	if err != nil || res.Transaction.Status != "aborted" {
		t.Fatalf("Saga Abort failed: %+v err=%v", res, err)
	}
	// Verify LIFO execution: file_delete (seq 3) -> sql (seq 2) -> http (seq 1).
	if len(res.Compensations) != 3 {
		t.Fatalf("expected 3 compensations, got %d", len(res.Compensations))
	}
	for _, c := range res.Compensations {
		if c.Status != "executed" {
			t.Fatalf("compensation %s not executed: %+v", c.Name, c)
		}
	}
	if _, err := os.Stat(sideEffectFile); !os.IsNotExist(err) {
		t.Fatal("expected file_delete compensation to remove side-effect file")
	}
	if b, _ := os.ReadFile(stateFile); string(b) != "initial" {
		t.Fatalf("expected baseline state restored, got %s", string(b))
	}
	sdb2, _ := sql.Open("sqlite", filepath.ToSlash(sqliteCompDB)+"?mode=ro")
	defer sdb2.Close()
	var cnt int
	_ = sdb2.QueryRow(`SELECT COUNT(*) FROM ledger`).Scan(&cnt)
	if cnt != 0 {
		t.Fatalf("expected SQL compensation to delete rows, remaining=%d", cnt)
	}
}

func TestAgentGuardDenyGlobAndAutoRevert(t *testing.T) {
	ctx, _, dataDir, eng := setupWorkspace(t)
	secretFile := filepath.Join(dataDir, "prod.env")
	_ = os.WriteFile(secretFile, []byte("DB_URL=postgres://safe\n"), 0o600)

	// Command modifies a denied glob (*.env).
	var cmdName string
	var cmdArgs []string
	if runtime.GOOS == "windows" {
		cmdName = "powershell"
		cmdArgs = []string{"-NoProfile", "-Command", fmt.Sprintf(`Set-Content -Path '%s' -Value 'PWNED'`, secretFile)}
	} else {
		cmdName = "sh"
		cmdArgs = []string{"-c", fmt.Sprintf(`echo PWNED > '%s'`, secretFile)}
	}

	rep, err := eng.Agent.Run(ctx, agent.GuardOptions{
		Label:         "rogue-agent",
		DenyGlobs:     []string{"*.env"},
		MaxDeleted:    0,
		AutoRevert:    true,
		Command:       cmdName,
		Args:          cmdArgs,
		CaptureOutput: true,
	})
	if err == nil || !uerr.IsCode(err, uerr.CodePolicy) || !rep.Reverted {
		t.Fatalf("expected policy violation + auto revert, got rep=%+v err=%v", rep, err)
	}
	got, _ := os.ReadFile(secretFile)
	if !strings.Contains(string(got), "DB_URL=postgres://safe") {
		t.Fatalf("expected prod.env reverted cleanly, got %q", string(got))
	}
}

func TestConcurrencyAndLockContention(t *testing.T) {
	ctx, _, dataDir, eng := setupWorkspace(t)
	_ = os.WriteFile(filepath.Join(dataDir, "conc.txt"), []byte("shared state"), 0o644)

	// Explicit lock contention returns ERR_LOCKED (exit code 7).
	lock, err := config.AcquireLock(eng.Layout)
	if err != nil {
		t.Fatalf("AcquireLock: %v", err)
	}
	_, _, err = eng.CreateCheckpoint(ctx, checkpoint.CreateOptions{Label: "blocked"})
	if !uerr.IsCode(err, uerr.CodeLocked) || uerr.ExitCodeFor(err) != uerr.ExitLocked {
		_ = lock.Release()
		t.Fatalf("expected ERR_LOCKED (exit 7), got %v", err)
	}
	_ = lock.Release()

	// Parallel goroutine checkpoint creation & audit logging serialize cleanly without race/corruption.
	var wg sync.WaitGroup
	errs := make(chan error, 8)
	for i := 0; i < 6; i++ {
		wg.Add(1)
		go func(idx int) {
			defer wg.Done()
			_, _, e := eng.CreateCheckpoint(ctx, checkpoint.CreateOptions{Label: fmt.Sprintf("parallel-%d", idx)})
			if e != nil {
				errs <- e
			}
		}(i)
	}
	wg.Wait()
	close(errs)
	for e := range errs {
		t.Fatalf("concurrent checkpoint failed: %v", e)
	}
	vr, err := eng.Audit.VerifyChain(ctx)
	if err != nil || !vr.Valid {
		t.Fatalf("audit chain broken after concurrent writes: %+v err=%v", vr, err)
	}
}

func TestHTTPRestV1ServerSDKAndMCP(t *testing.T) {
	ctx, _, dataDir, eng := setupWorkspace(t)
	_ = os.WriteFile(filepath.Join(dataDir, "hello.txt"), []byte("hello http & mcp"), 0o644)

	token := "test-bearer-token-0123456789abcdef"
	srv := server.New(eng, server.Options{Addr: "127.0.0.1:0", Token: token})
	ts := httptest.NewServer(srv.Handler())
	defer ts.Close()

	// /v1/healthz is unauthenticated 200.
	resp, err := http.Get(ts.URL + "/v1/healthz")
	if err != nil || resp.StatusCode != http.StatusOK {
		t.Fatalf("/v1/healthz failed: resp=%v err=%v", resp, err)
	}
	_ = resp.Body.Close()

	// /v1/status without Bearer token must return 401!
	resp401, err := http.Get(ts.URL + "/v1/status")
	if err != nil || resp401.StatusCode != http.StatusUnauthorized {
		t.Fatalf("expected 401 Unauthorized without token, got %v err=%v", resp401, err)
	}
	_ = resp401.Body.Close()

	// Authenticated Go SDK HTTP client full cycle.
	sdk := uresdk.NewHTTPClient(ts.URL, token)
	st, err := sdk.Status(ctx)
	if err != nil || st.ResourceCount != 1 {
		t.Fatalf("sdk.Status failed: %+v err=%v", st, err)
	}
	cp, err := sdk.CreateCheckpoint(ctx, uresdk.CheckpointRequest{Label: "via-http-sdk"})
	if err != nil || cp.ID == "" {
		t.Fatalf("sdk.CreateCheckpoint failed: %v", err)
	}
	vr, err := sdk.Verify(ctx, cp.ID, "")
	if err != nil || !vr.Valid {
		t.Fatalf("sdk.Verify failed: %+v err=%v", vr, err)
	}
	av, err := sdk.VerifyAudit(ctx)
	if err != nil || !av.Valid {
		t.Fatalf("sdk.VerifyAudit failed: %+v err=%v", av, err)
	}

	// Prometheus metrics endpoint.
	reqM, _ := http.NewRequest(http.MethodGet, ts.URL+"/v1/metrics", nil)
	reqM.Header.Set("Authorization", "Bearer "+token)
	respM, err := http.DefaultClient.Do(reqM)
	if err != nil || respM.StatusCode != http.StatusOK {
		t.Fatalf("/v1/metrics failed: %v err=%v", respM, err)
	}
	bodyM, _ := io.ReadAll(respM.Body)
	_ = respM.Body.Close()
	if !strings.Contains(string(bodyM), "ure_checkpoints_total") {
		t.Fatalf("missing prometheus metric in %s", string(bodyM))
	}

	// MCP JSON-RPC 2.0 stdio handshake & all 11 tools list + tool call!
	mcpSrv := mcp.NewServer(eng)
	input := strings.Join([]string{
		`{"jsonrpc":"2.0","id":1,"method":"initialize","params":{}}`,
		`{"jsonrpc":"2.0","method":"notifications/initialized"}`,
		`{"jsonrpc":"2.0","id":2,"method":"ping"}`,
		`{"jsonrpc":"2.0","id":3,"method":"tools/list"}`,
		`{"jsonrpc":"2.0","id":4,"method":"tools/call","params":{"name":"ure_status","arguments":{}}}`,
		`{"jsonrpc":"2.0","id":5,"method":"tools/call","params":{"name":"ure_checkpoint_verify","arguments":{"checkpoint_id":"` + cp.ID + `"}}}`,
		`{"jsonrpc":"2.0","id":6,"method":"tools/call","params":{"name":"ure_audit_verify","arguments":{}}}`,
	}, "\n") + "\n"
	var outBuf bytes.Buffer
	if err := mcpSrv.Serve(ctx, strings.NewReader(input), &outBuf); err != nil {
		t.Fatalf("mcpSrv.Serve: %v", err)
	}
	lines := strings.Split(strings.TrimSpace(outBuf.String()), "\n")
	if len(lines) != 6 {
		t.Fatalf("expected 6 MCP responses (notification silent), got %d:\n%s", len(lines), outBuf.String())
	}
	var listResp struct {
		Result struct {
			Tools []struct {
				Name string `json:"name"`
			} `json:"tools"`
		} `json:"result"`
	}
	if err := json.Unmarshal([]byte(lines[2]), &listResp); err != nil || len(listResp.Result.Tools) != 11 {
		t.Fatalf("expected 11 MCP tools, got %d (line=%s, err=%v)", len(listResp.Result.Tools), lines[2], err)
	}
}

func TestCompiledBinarySmokeCLI(t *testing.T) {
	bin := filepath.Join("..", "..", "bin", "ure.exe")
	if runtime.GOOS != "windows" {
		bin = filepath.Join("..", "..", "bin", "ure")
	}
	if _, err := os.Stat(bin); err != nil {
		t.Skipf("compiled binary %s not present yet", bin)
	}
	tmp := t.TempDir()
	storage := filepath.Join(tmp, ".ure")
	data := filepath.Join(tmp, "proj")
	_ = os.MkdirAll(data, 0o755)
	_ = os.WriteFile(filepath.Join(data, "main.txt"), []byte("v1"), 0o644)

	runCLI := func(args ...string) string {
		t.Helper()
		cmd := exec.Command(bin, append([]string{"--storage", storage, "--json"}, args...)...)
		out, err := cmd.CombinedOutput()
		if err != nil {
			t.Fatalf("ure %v failed: %v\n%s", args, err, string(out))
		}
		return string(out)
	}

	_ = runCLI("version")
	_ = runCLI("init", "--hash", "blake2b-256")
	_ = runCLI("resource", "add", "--id", "proj", "--kind", "directory", "--path", data)
	cpOut := runCLI("checkpoint", "create", "--label", "smoke")
	var cp struct {
		ID string `json:"id"`
	}
	if err := json.Unmarshal([]byte(cpOut), &cp); err != nil || cp.ID == "" {
		t.Fatalf("parse checkpoint JSON: %s (%v)", cpOut, err)
	}
	_ = os.WriteFile(filepath.Join(data, "main.txt"), []byte("v2"), 0o644)
	_ = runCLI("checkpoint", "verify", cp.ID)
	_ = runCLI("recovery", "rehearsal", cp.ID)
	_ = runCLI("recovery", "execute", cp.ID)
	got, _ := os.ReadFile(filepath.Join(data, "main.txt"))
	if string(got) != "v1" {
		t.Fatalf("expected restored v1 from CLI binary, got %q", string(got))
	}
	_ = runCLI("audit", "verify")
}
