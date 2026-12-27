package engine_test

import (
	"bytes"
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/universal-recovery-engine/ure/internal/checkpoint"
	"github.com/universal-recovery-engine/ure/internal/crypto"
	"github.com/universal-recovery-engine/ure/internal/engine"
	"github.com/universal-recovery-engine/ure/internal/health"
	"github.com/universal-recovery-engine/ure/internal/mcp"
	"github.com/universal-recovery-engine/ure/internal/meta"
	"github.com/universal-recovery-engine/ure/internal/recovery"
	"github.com/universal-recovery-engine/ure/internal/server"
)

func httpCall(t *testing.T, h http.Handler, method, path, body string) (int, string) {
	t.Helper()
	r := httptest.NewRequest(method, path, strings.NewReader(body))
	r.Header.Set("Authorization", "Bearer secret")
	w := httptest.NewRecorder()
	h.ServeHTTP(w, r)
	return w.Code, w.Body.String()
}

func TestServerRejectsBodiesItDoesNotUnderstand(t *testing.T) {
	ctx, _, dataDir, eng := setupWorkspace(t)
	writeFile(t, filepath.Join(dataDir, "a.txt"), "only in the first checkpoint")
	cp, _, err := eng.CreateCheckpoint(ctx, checkpoint.CreateOptions{Label: "v1"})
	if err != nil {
		t.Fatal(err)
	}
	if err := eng.Checkpoints.Delete(ctx, cp.ID, "", "test"); err != nil {
		t.Fatal(err)
	}
	h := server.New(eng, server.Options{Token: "secret"}).Handler()
	for _, body := range []string{`{"dry_run":"true"}`, `{"dryRun":true}`, `{dry_run`} {
		if code, out := httpCall(t, h, "POST", "/v1/gc", body); code != http.StatusBadRequest {
			t.Errorf("%s: %d %s", body, code, out)
		}
	}
	if chunks, _ := eng.CAS.ListChunks(ctx); len(chunks) == 0 {
		t.Fatal("a malformed preview request ran a real GC")
	}
}

func TestPartialPolicyUpdateKeepsOtherControls(t *testing.T) {
	ctx, _, _, eng := setupWorkspace(t)
	h := server.New(eng, server.Options{Token: "secret"}).Handler()
	if code, out := httpCall(t, h, "PUT", "/v1/policy", `{"require_approval":true,"immutable_globs":["*.key"]}`); code != 200 {
		t.Fatal(code, out)
	}
	if code, out := httpCall(t, h, "PUT", "/v1/policy", `{"retain_count":5}`); code != 200 {
		t.Fatal(code, out)
	}
	p, _ := eng.Policy.Get(ctx)
	if !p.RequireApproval || p.RetainCount != 5 || len(p.ImmutableGlobs) != 1 {
		t.Fatalf("policy = %+v", p)
	}
	entries, err := eng.Audit.List(ctx, 10)
	if err != nil {
		t.Fatal(err)
	}
	n := 0
	for _, e := range entries {
		if e.EventType == "policy.set" {
			n++
		}
	}
	if n != 2 {
		t.Fatalf("policy.set audit entries = %d, want 2", n)
	}
}

func TestDSNPasswordIsNotListed(t *testing.T) {
	ctx, _, _, eng := setupWorkspace(t)
	if _, err := eng.AddResource(ctx, meta.Resource{ID: "pg", Kind: "postgres", DSN: "postgres://u:hunter2@db/x"}, "", "test"); err != nil {
		t.Fatal(err)
	}
	h := server.New(eng, server.Options{Token: "secret"}).Handler()
	if _, out := httpCall(t, h, "GET", "/v1/resources", ""); strings.Contains(out, "hunter2") || !strings.Contains(out, "postgres://u:") {
		t.Fatalf("resources = %s", out)
	}
}

func TestTLSNeedsBothFiles(t *testing.T) {
	_, _, _, eng := setupWorkspace(t)
	s := server.New(eng, server.Options{Addr: "127.0.0.1:0", Token: "secret"})
	if err := s.ListenAndServe("cert.pem", ""); err == nil || !strings.Contains(err.Error(), "TLS") {
		t.Fatalf("err = %v", err)
	}
}

func TestMCPAgentCannotApproveItself(t *testing.T) {
	ctx, _, dataDir, eng := setupWorkspace(t)
	writeFile(t, filepath.Join(dataDir, "a.txt"), "x")
	cp, _, err := eng.CreateCheckpoint(ctx, checkpoint.CreateOptions{Label: "v1"})
	if err != nil {
		t.Fatal(err)
	}
	p, _ := eng.Policy.Get(ctx)
	p.RequireApproval = true
	if err := eng.SetPolicy(ctx, *p, "", "test"); err != nil {
		t.Fatal(err)
	}
	for _, allowed := range []bool{false, true} {
		s := mcp.NewServer(eng)
		if allowed {
			s.AllowApproval()
		}
		req, _ := json.Marshal(map[string]any{"jsonrpc": "2.0", "id": 1, "method": "tools/call", "params": map[string]any{
			"name": "ure_recovery_execute", "arguments": map[string]any{"checkpoint_id": cp.ID, "approve": true}}})
		var out bytes.Buffer
		if err := s.Serve(ctx, bytes.NewReader(append(req, '\n')), &out); err != nil {
			t.Fatal(err)
		}
		if refused := strings.Contains(out.String(), `"isError":true`); refused == allowed {
			t.Fatalf("allowed=%t: %s", allowed, out.String())
		}
	}
}

func TestInitDoesNotReplaceAnExistingWorkspace(t *testing.T) {
	ctx := context.Background()
	t.Setenv("URE_PASSPHRASE", "p")
	dir := filepath.Join(t.TempDir(), ".ure")
	open := func(cipher string) error {
		eng, err := engine.Init(ctx, engine.InitOptions{StorageDir: dir, Cipher: cipher})
		if err == nil {
			_ = eng.Close()
		}
		return err
	}
	if err := open(crypto.CipherAES256GCM); err != nil {
		t.Fatal(err)
	}
	before, _ := os.ReadFile(filepath.Join(dir, "config.json"))
	if err := open(crypto.CipherAES256GCM); err != nil {
		t.Fatalf("repeating the same init: %v", err)
	}
	if err := open(crypto.CipherNone); err == nil {
		t.Fatal("init replaced the configuration of an existing workspace")
	}
	if after, _ := os.ReadFile(filepath.Join(dir, "config.json")); !bytes.Equal(before, after) {
		t.Fatal("config.json changed")
	}
	keys := filepath.Join(dir, "keys")
	if _, _, _, err := crypto.GenerateEd25519Keypair(keys); err != nil {
		t.Fatal(err)
	}
	if _, _, _, err := crypto.GenerateEd25519Keypair(keys); err == nil {
		t.Fatal("keygen replaced an existing private key")
	}
}

func TestMasterKeyFile(t *testing.T) {
	path := filepath.Join(t.TempDir(), "master.hex")
	writeFile(t, path, strings.Repeat("ab", 32)+"\n")
	t.Setenv("URE_MASTER_KEY_FILE", path)
	ctx, dir := context.Background(), filepath.Join(t.TempDir(), ".ure")
	data := filepath.Join(t.TempDir(), "d")
	writeFile(t, filepath.Join(data, "a.txt"), "secret")
	eng, err := engine.Init(ctx, engine.InitOptions{StorageDir: dir, Cipher: crypto.CipherXChaCha20Poly1305})
	if err != nil {
		t.Fatal(err)
	}
	defer eng.Close()
	if _, err := eng.AddResource(ctx, meta.Resource{ID: "d", Kind: "directory", Path: data}, "", "test"); err != nil {
		t.Fatal(err)
	}
	cp, _, err := eng.CreateCheckpoint(ctx, checkpoint.CreateOptions{Label: "v1"})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := eng.VerifyCheckpoint(ctx, cp.ID, ""); err != nil {
		t.Fatal(err)
	}
	t.Setenv("URE_MASTER_KEY_FILE", path+".missing")
	if _, err := engine.Open(ctx, dir); err == nil {
		t.Fatal("a missing key file was ignored")
	}
}

// A rehearsal probes the rehearsed copy, not the live file it is meant to stand in for.
func TestRehearsalProbesTheSandbox(t *testing.T) {
	ctx, _, dataDir, eng := setupWorkspace(t)
	a := filepath.Join(dataDir, "a.txt")
	writeFile(t, a, "good")
	cp, _, err := eng.CreateCheckpoint(ctx, checkpoint.CreateOptions{Label: "v1"})
	if err != nil {
		t.Fatal(err)
	}
	if err := os.Remove(a); err != nil {
		t.Fatal(err)
	}
	rep, err := eng.Recovery.Rehearse(ctx, recovery.RehearseOptions{
		CheckpointID: cp.ID,
		HealthProbes: []health.Probe{{Kind: "file_hash", Target: a}},
	})
	if err != nil || !rep.Passed {
		t.Fatalf("rep=%+v err=%v", rep, err)
	}
	if _, err := eng.Recovery.Rehearse(ctx, recovery.RehearseOptions{CheckpointID: cp.ID, PubKeyPath: "no-such.pub"}); err == nil {
		t.Fatal("rehearsal ignored the requested signature check")
	}
}
