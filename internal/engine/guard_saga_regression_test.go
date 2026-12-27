package engine_test

import (
	"context"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/universal-recovery-engine/ure/internal/agent"
	"github.com/universal-recovery-engine/ure/internal/checkpoint"
	"github.com/universal-recovery-engine/ure/internal/config"
	"github.com/universal-recovery-engine/ure/internal/engine"
	uerr "github.com/universal-recovery-engine/ure/internal/errors"
	"github.com/universal-recovery-engine/ure/internal/meta"
	"github.com/universal-recovery-engine/ure/internal/recovery"
)

// noTests keeps a child from running the whole suite again, and so starting itself without end,
// should TEST_AGENT ever get lost on the way.
const noTests = "-test.run=^$"

// TestMain lets the test binary act as the guarded agent, so no shell is needed.
func TestMain(m *testing.M) {
	dir := os.Getenv("TEST_AGENT_DIR") // not URE_*: the guard removes those
	switch os.Getenv("TEST_AGENT") {
	case "":
		os.Exit(m.Run())
	case "wipe":
		_ = os.RemoveAll(dir)
	case "symlink":
		// Replace a directory with a link that leads out of the workspace.
		_ = os.RemoveAll(filepath.Join(dir, "sub"))
		if err := os.Symlink(filepath.Dir(dir), filepath.Join(dir, "sub")); err != nil {
			os.Exit(77)
		}
	case "env":
		for _, kv := range os.Environ() {
			if strings.HasPrefix(kv, "URE_") {
				fmt.Println(kv)
			}
		}
	case "excluded":
		_ = os.WriteFile(filepath.Join(dir, ".env"), []byte("stolen"), 0o644)
	case "background":
		// Leave a process behind that damages a file after the command itself has finished.
		exe, _ := os.Executable()
		cmd := exec.Command(exe, noTests)
		cmd.Env = append(os.Environ(), "TEST_AGENT=late")
		_ = cmd.Start()
	case "late":
		time.Sleep(1500 * time.Millisecond)
		_ = os.WriteFile(filepath.Join(dir, "late.txt"), []byte("late"), 0o644)
	}
	os.Exit(0)
}

func runAgent(t *testing.T, eng *engine.Engine, mode, dir string, opts agent.GuardOptions) (*agent.GuardReport, error) {
	t.Helper()
	t.Setenv("TEST_AGENT", mode)
	t.Setenv("TEST_AGENT_DIR", dir)
	exe, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	opts.Command, opts.Args, opts.CaptureOutput, opts.AutoRevert = exe, []string{noTests}, true, true
	return eng.Agent.Run(context.Background(), opts)
}

func TestGuardRevertsWhenAgentDeletesWholeRoot(t *testing.T) {
	ctx, _, dataDir, eng := setupWorkspace(t)
	writeFile(t, filepath.Join(dataDir, "sub", "a.txt"), "keep")
	// Operator-recovery rules must not disarm the guard.
	p, err := eng.Policy.Get(ctx)
	if err != nil {
		t.Fatal(err)
	}
	p.RequireSigned, p.RequireApproval, p.MaxRecoveriesPerHr = true, true, 1
	if err := eng.SetPolicy(ctx, *p, "", "test"); err != nil {
		t.Fatal(err)
	}
	for i := 0; i < 2; i++ {
		rep, err := runAgent(t, eng, "wipe", dataDir, agent.GuardOptions{MaxDeleted: 0})
		if err == nil || rep == nil || !rep.Reverted {
			t.Fatalf("run %d: rep=%+v err=%v", i, rep, err)
		}
		assertFile(t, filepath.Join(dataDir, "sub", "a.txt"), "keep")
	}
}

func TestGuardRevertsEscapingSymlink(t *testing.T) {
	_, _, dataDir, eng := setupWorkspace(t)
	writeFile(t, filepath.Join(dataDir, "sub", "a.txt"), "keep")
	rep, err := runAgent(t, eng, "symlink", dataDir, agent.GuardOptions{MaxDeleted: 0})
	if rep != nil && rep.CommandExitCode == 77 {
		t.Skip("symlinks unavailable")
	}
	if err == nil || rep == nil || !rep.Reverted {
		t.Fatalf("rep=%+v err=%v", rep, err)
	}
	assertFile(t, filepath.Join(dataDir, "sub", "a.txt"), "keep")
	if info, err := os.Lstat(filepath.Join(dataDir, "sub")); err != nil || !info.IsDir() {
		t.Fatalf("sub is not a real directory: %v %v", info, err)
	}
	if _, err := os.Stat(filepath.Join(filepath.Dir(dataDir), "a.txt")); !os.IsNotExist(err) {
		t.Fatalf("restore wrote through the symlink, stat err=%v", err)
	}
}

func TestGuardHidesSecretsAndReportsMissingCommand(t *testing.T) {
	_, _, dataDir, eng := setupWorkspace(t)
	writeFile(t, filepath.Join(dataDir, "a.txt"), "x")
	t.Setenv("URE_PASSPHRASE", "p")
	t.Setenv("URE_API_TOKEN", "t")
	t.Setenv("URE_MASTER_KEY", "m")
	t.Setenv("URE_S3_SECRET_ACCESS_KEY", "s")
	rep, err := runAgent(t, eng, "env", dataDir, agent.GuardOptions{MaxDeleted: -1})
	if err != nil {
		t.Fatal(err)
	}
	if out := strings.TrimSpace(rep.CommandStdout); strings.Contains(out, "URE_") {
		t.Fatalf("agent saw secrets: %s", out)
	}
	_, err = eng.Agent.Run(context.Background(), agent.GuardOptions{Command: "no-such-command-ure", MaxDeleted: -1})
	if err == nil || !strings.Contains(err.Error(), "could not be started") {
		t.Fatalf("err = %v", err)
	}
}

// An abort refused by policy must not have fired its external side effects already.
func TestAbortChecksPolicyBeforeCompensating(t *testing.T) {
	ctx, _, dataDir, eng := setupWorkspace(t)
	a := filepath.Join(dataDir, "a.txt")
	writeFile(t, a, "before")
	var hits atomic.Int32
	var fail atomic.Bool
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if fail.Load() && r.URL.Path == "/first" {
			w.WriteHeader(http.StatusInternalServerError)
			return
		}
		hits.Add(1)
	}))
	defer srv.Close()

	p, _ := eng.Policy.Get(ctx)
	p.RequireApproval, p.RequireSigned = true, true
	if err := eng.SetPolicy(ctx, *p, "", "test"); err != nil {
		t.Fatal(err)
	}
	tx, err := eng.Saga.Begin(ctx, "deploy", "", "", "test")
	if err != nil {
		t.Fatal(err)
	}
	for _, n := range []string{"first", "second"} {
		if _, err := eng.AddCompensation(ctx, tx.ID, n, "http", srv.URL+"/"+n, "", "", "", "test"); err != nil {
			t.Fatal(err)
		}
	}
	writeFile(t, a, "after")
	if _, err := eng.Saga.Abort(ctx, tx.ID, false, "", "test"); !uerr.IsCode(err, uerr.CodeFor(uerr.ApprovalRequired(""))) {
		t.Fatalf("err = %v, want approval required", err)
	}
	if hits.Load() != 0 {
		t.Fatalf("%d compensations ran before the policy check", hits.Load())
	}

	// A failed compensation leaves the transaction retryable, and finished ones are not repeated.
	fail.Store(true)
	if _, err := eng.Saga.Abort(ctx, tx.ID, true, "", "test"); err == nil {
		t.Fatal("expected failed compensation")
	}
	fail.Store(false)
	res, err := eng.Saga.Abort(ctx, tx.ID, true, "", "test")
	if err != nil || res.Transaction.Status != "aborted" {
		t.Fatalf("retry: res=%+v err=%v", res, err)
	}
	if hits.Load() != 2 {
		t.Fatalf("hits = %d, want each compensation exactly once", hits.Load())
	}
	assertFile(t, a, "before")
}

func TestCompensationTargetsAreValidatedUpFront(t *testing.T) {
	ctx, _, dataDir, eng := setupWorkspace(t)
	writeFile(t, filepath.Join(dataDir, "a.txt"), "x")
	tx, err := eng.Saga.Begin(ctx, "t", "", "", "test")
	if err != nil {
		t.Fatal(err)
	}
	for _, c := range [][3]string{{"sql", "app.db", "SELECT 1"}, {"sql", "sqlite:app.db", ""}, {"http", "ftp://x/y", ""}, {"http", "/rel", ""}} {
		if _, err := eng.AddCompensation(ctx, tx.ID, "c", c[0], c[1], "", c[2], "", "test"); err == nil {
			t.Errorf("accepted %v", c)
		}
	}
	c, err := eng.AddCompensation(ctx, tx.ID, "c", "file_delete", "rel.tmp", "", "", "", "test")
	if err != nil || !filepath.IsAbs(c.Target) {
		t.Fatalf("c=%+v err=%v", c, err)
	}
	if err := eng.Checkpoints.Delete(ctx, tx.BaselineCheckpointID, "", "test"); err == nil {
		t.Fatal("deleted the baseline of an active transaction")
	}
}

func TestRateLimitAllowsConfiguredNumber(t *testing.T) {
	ctx, _, dataDir, eng := setupWorkspace(t)
	writeFile(t, filepath.Join(dataDir, "a.txt"), "x")
	cp, _, err := eng.CreateCheckpoint(ctx, checkpoint.CreateOptions{Label: "v1"})
	if err != nil {
		t.Fatal(err)
	}
	p, _ := eng.Policy.Get(ctx)
	p.MaxRecoveriesPerHr, p.RequireApproval = 2, true
	if err := eng.SetPolicy(ctx, *p, "", "test"); err != nil {
		t.Fatal(err)
	}
	if _, err := eng.ExecuteRecovery(ctx, recovery.ExecuteOptions{CheckpointID: cp.ID}); err == nil {
		t.Fatal("expected approval error") // refused, so it must not use up the budget
	}
	for i := 1; i <= 3; i++ {
		_, err := eng.ExecuteRecovery(ctx, recovery.ExecuteOptions{CheckpointID: cp.ID, Approve: true})
		if (err == nil) != (i <= 2) {
			t.Fatalf("recovery %d: err=%v", i, err)
		}
	}
}

// A lock file left by a crashed process must not block the workspace, not even for doctor.
func TestLeftoverLockFileDoesNotBlock(t *testing.T) {
	ctx, _, dataDir, eng := setupWorkspace(t)
	writeFile(t, filepath.Join(dataDir, "a.txt"), "x")
	if err := os.WriteFile(eng.Layout.LockPath(), []byte(`{"pid":999999,"hostname":"crashed"}`), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, _, err := eng.CreateCheckpoint(ctx, checkpoint.CreateOptions{Label: "v1"}); err != nil {
		t.Fatal(err)
	}
	l, err := config.AcquireLock(eng.Layout)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := config.AcquireLock(eng.Layout); err == nil || !strings.Contains(err.Error(), fmt.Sprint(os.Getpid())) {
		t.Fatalf("second lock: err=%v, want one that names the holder", err)
	}
	if err := l.Release(); err != nil {
		t.Fatal(err)
	}
}

func TestPruneKeepsNewestProtectedAndInUse(t *testing.T) {
	ctx, _, dataDir, eng := setupWorkspace(t)
	writeFile(t, filepath.Join(dataDir, "a.txt"), "x")
	worm, _, err := eng.CreateCheckpoint(ctx, checkpoint.CreateOptions{Label: "worm", WormHours: 1})
	if err != nil {
		t.Fatal(err)
	}
	tx, err := eng.Saga.Begin(ctx, "t", "", "", "test")
	if err != nil {
		t.Fatal(err)
	}
	var ids []string
	for i := 0; i < 4; i++ {
		cp, _, err := eng.CreateCheckpoint(ctx, checkpoint.CreateOptions{Label: fmt.Sprint(i)})
		if err != nil {
			t.Fatal(err)
		}
		ids = append(ids, cp.ID)
	}
	p, _ := eng.Policy.Get(ctx)
	p.RetainCount, p.RetainMaxAgeHours = 2, 0
	if err := eng.SetPolicy(ctx, *p, "", "test"); err != nil {
		t.Fatal(err)
	}
	dry, err := eng.Checkpoints.Prune(ctx, true, "", "test")
	if err != nil || len(dry.Pruned) != 2 {
		t.Fatalf("dry=%+v err=%v", dry, err)
	}
	if left, _ := eng.Checkpoints.List(ctx); len(left) != 6 {
		t.Fatalf("dry run deleted checkpoints: %d left", len(left))
	}
	rep, err := eng.Checkpoints.Prune(ctx, false, "", "test")
	if err != nil || len(rep.Pruned) != 2 {
		t.Fatalf("rep=%+v err=%v", rep, err)
	}
	left, _ := eng.Checkpoints.List(ctx)
	got := map[string]bool{}
	for _, c := range left {
		got[c.ID] = true
	}
	for _, id := range []string{worm.ID, tx.BaselineCheckpointID, ids[2], ids[3]} {
		if !got[id] {
			t.Errorf("checkpoint %s was pruned", id)
		}
	}
	p.RetainMaxAgeHours = 1
	_ = eng.SetPolicy(ctx, meta.Policy(*p), "", "test")
	if rep, err := eng.Checkpoints.Prune(ctx, false, "", "test"); err != nil || len(rep.Pruned) != 0 {
		t.Fatalf("pruned checkpoints younger than the age limit: %+v %v", rep, err)
	}
}
