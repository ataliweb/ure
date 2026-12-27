package engine_test

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"runtime"
	"testing"
	"time"

	"github.com/universal-recovery-engine/ure/internal/checkpoint"
	"github.com/universal-recovery-engine/ure/internal/health"
	"github.com/universal-recovery-engine/ure/internal/meta"
	"github.com/universal-recovery-engine/ure/internal/recovery"
)

func writeFile(t *testing.T, path, body string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(body), 0o644); err != nil {
		t.Fatal(err)
	}
}

func assertFile(t *testing.T, path, want string) {
	t.Helper()
	got, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("read %s: %v", path, err)
	}
	if string(got) != want {
		t.Fatalf("%s = %q, want %q", filepath.Base(path), got, want)
	}
}

func readJournal(t *testing.T, storageDir, opID string) recovery.Journal {
	t.Helper()
	raw, err := os.ReadFile(filepath.Join(storageDir, "journal", opID+".json"))
	if err != nil {
		t.Fatal(err)
	}
	var j recovery.Journal
	if err := json.Unmarshal(raw, &j); err != nil {
		t.Fatal(err)
	}
	return j
}

// A client disconnect or Ctrl+C in the middle of the swap must not leave a mix of old and new files.
func TestRecoveryCancelledMidSwapRestoresLiveState(t *testing.T) {
	_, storageDir, dataDir, eng := setupWorkspace(t)
	a, b := filepath.Join(dataDir, "a.txt"), filepath.Join(dataDir, "b.txt")
	writeFile(t, a, "v1-a")
	writeFile(t, b, "v1-b")
	cp, _, err := eng.CreateCheckpoint(context.Background(), checkpoint.CreateOptions{Label: "v1"})
	if err != nil {
		t.Fatal(err)
	}
	writeFile(t, a, "live-a")
	writeFile(t, b, "live-b")

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	var opID string
	eng.Recovery.SetFaultInjector(func(s recovery.State, id string) error {
		if s == recovery.StateAtomicSwapping {
			opID = id
			cancel()
		}
		return nil
	})
	rep, err := eng.ExecuteRecovery(ctx, recovery.ExecuteOptions{CheckpointID: cp.ID})
	if err == nil {
		t.Fatal("expected an error for a cancelled recovery")
	}
	assertFile(t, a, "live-a")
	assertFile(t, b, "live-b")
	if rep == nil || rep.State != recovery.StateRolledBack {
		t.Fatalf("report = %+v, want ROLLED_BACK", rep)
	}
	if j := readJournal(t, storageDir, opID); j.State != recovery.StateRolledBack {
		t.Fatalf("journal state = %s, want ROLLED_BACK", j.State)
	}
}

// If rollback itself fails, backups are the only copy of the live data: they must survive,
// the result must not claim ROLLED_BACK, and doctor --heal must be able to finish the job.
func TestFailedRollbackKeepsBackupsAndDoctorRetries(t *testing.T) {
	ctx, storageDir, dataDir, eng := setupWorkspace(t)
	a, b := filepath.Join(dataDir, "a.txt"), filepath.Join(dataDir, "b.txt")
	writeFile(t, a, "v1-a")
	writeFile(t, b, "v1-b")
	cp, _, err := eng.CreateCheckpoint(ctx, checkpoint.CreateOptions{Label: "v1"})
	if err != nil {
		t.Fatal(err)
	}
	writeFile(t, a, "live-a")
	writeFile(t, b, "live-b")

	var opID string
	eng.Recovery.SetFaultInjector(func(s recovery.State, id string) error {
		if s != recovery.StateAtomicSwapping {
			return nil
		}
		opID = id
		// Block the rollback of a.txt with a non-empty directory at its path.
		_ = os.Remove(a)
		writeFile(t, filepath.Join(a, "blocker"), "x")
		return errors.New("disk failure")
	})
	rep, err := eng.ExecuteRecovery(ctx, recovery.ExecuteOptions{CheckpointID: cp.ID})
	if err == nil {
		t.Fatal("expected swap failure")
	}
	if rep == nil || rep.State != recovery.StateQuarantined || rep.RolledBack {
		t.Fatalf("report = %+v, want QUARANTINED and RolledBack=false", rep)
	}
	rep2, err := eng.Recovery.Doctor(ctx, true, "", "test")
	if err != nil || rep2.Healthy {
		t.Fatalf("doctor must stay unhealthy while the rollback is blocked: %+v err=%v", rep2, err)
	}
	if err := os.RemoveAll(a); err != nil {
		t.Fatal(err)
	}
	rep3, err := eng.Recovery.Doctor(ctx, true, "", "test")
	if err != nil || !rep3.Healthy {
		t.Fatalf("doctor should finish the rollback: %+v err=%v", rep3, err)
	}
	assertFile(t, a, "live-a")
	assertFile(t, b, "live-b")
	if _, err := os.Stat(filepath.Join(storageDir, "staging", opID)); !os.IsNotExist(err) {
		t.Fatalf("staging should be removed after a clean rollback, stat err=%v", err)
	}
}

// Doctor must not report a clean rollback, nor delete anything, when backups are missing.
func TestDoctorRefusesRollbackWithMissingBackups(t *testing.T) {
	ctx, storageDir, dataDir, eng := setupWorkspace(t)
	a, b := filepath.Join(dataDir, "a.txt"), filepath.Join(dataDir, "b.txt")
	writeFile(t, a, "v1-a")
	writeFile(t, b, "v1-b")
	cp, _, err := eng.CreateCheckpoint(ctx, checkpoint.CreateOptions{Label: "v1"})
	if err != nil {
		t.Fatal(err)
	}
	writeFile(t, a, "live-a")
	_ = os.Remove(b) // recovery will create b.txt

	var opID string
	eng.Recovery.SetFaultInjector(func(s recovery.State, id string) error {
		if s == recovery.StateProbingHealth {
			opID = id
			return errors.New("injected fault")
		}
		return nil
	})
	if _, err := eng.ExecuteRecovery(ctx, recovery.ExecuteOptions{CheckpointID: cp.ID}); err == nil {
		t.Fatal("expected injected fault")
	}
	if err := os.RemoveAll(filepath.Join(storageDir, "staging", opID)); err != nil {
		t.Fatal(err)
	}
	rep, err := eng.Recovery.Doctor(ctx, true, "", "test")
	if err != nil {
		t.Fatal(err)
	}
	if rep.Healthy {
		t.Fatalf("doctor claimed success without backups: %+v", rep)
	}
	assertFile(t, a, "v1-a")
	assertFile(t, b, "v1-b")
}

// Recovery exists for deleted data, so a missing registered root must not block it.
func TestRecoveryWhenRegisteredRootWasDeleted(t *testing.T) {
	ctx, _, dataDir, eng := setupWorkspace(t)
	single := filepath.Join(filepath.Dir(dataDir), "single.conf")
	writeFile(t, single, "conf")
	if _, err := eng.AddResource(ctx, meta.Resource{ID: "single", Kind: "file", Path: single}, "", "test"); err != nil {
		t.Fatal(err)
	}
	writeFile(t, filepath.Join(dataDir, "sub", "a.txt"), "v1-a")
	cp, _, err := eng.CreateCheckpoint(ctx, checkpoint.CreateOptions{Label: "v1"})
	if err != nil {
		t.Fatal(err)
	}
	if err := os.RemoveAll(dataDir); err != nil {
		t.Fatal(err)
	}
	if err := os.Remove(single); err != nil {
		t.Fatal(err)
	}
	if _, err := eng.Checkpoints.Diff(ctx, cp.ID, "working"); err != nil {
		t.Fatalf("diff against a deleted root: %v", err)
	}
	rep, err := eng.ExecuteRecovery(ctx, recovery.ExecuteOptions{CheckpointID: cp.ID})
	if err != nil || rep.State != recovery.StateCommitted {
		t.Fatalf("rep=%+v err=%v", rep, err)
	}
	assertFile(t, filepath.Join(dataDir, "sub", "a.txt"), "v1-a")
	assertFile(t, single, "conf")
}

// Rollback restores the live file's own metadata, not the checkpoint's.
func TestRollbackRestoresOriginalMetadata(t *testing.T) {
	ctx, _, dataDir, eng := setupWorkspace(t)
	a := filepath.Join(dataDir, "a.txt")
	writeFile(t, a, "v1")
	cp, _, err := eng.CreateCheckpoint(ctx, checkpoint.CreateOptions{Label: "v1"})
	if err != nil {
		t.Fatal(err)
	}
	writeFile(t, a, "live")
	if runtime.GOOS != "windows" {
		if err := os.Chmod(a, 0o600); err != nil {
			t.Fatal(err)
		}
	}
	want := time.Date(2020, 1, 2, 3, 4, 5, 0, time.UTC)
	if err := os.Chtimes(a, want, want); err != nil {
		t.Fatal(err)
	}
	rep, err := eng.ExecuteRecovery(ctx, recovery.ExecuteOptions{
		CheckpointID: cp.ID,
		HealthProbes: []health.Probe{{Kind: "file_hash", Target: filepath.Join(dataDir, "missing")}},
	})
	if err == nil || !rep.RolledBack {
		t.Fatalf("expected health rollback, rep=%+v err=%v", rep, err)
	}
	info, err := os.Stat(a)
	if err != nil {
		t.Fatal(err)
	}
	if !info.ModTime().Equal(want) {
		t.Errorf("mtime = %v, want %v", info.ModTime().UTC(), want)
	}
	if runtime.GOOS != "windows" && info.Mode().Perm() != 0o600 {
		t.Errorf("mode = %v, want 0600", info.Mode().Perm())
	}
}

// An unknown checkpoint touches nothing live, so it must not leave a quarantined operation behind.
func TestUnknownCheckpointIsNotQuarantined(t *testing.T) {
	ctx, _, _, eng := setupWorkspace(t)
	if _, err := eng.ExecuteRecovery(ctx, recovery.ExecuteOptions{CheckpointID: "chk-missing"}); err == nil {
		t.Fatal("expected not found")
	}
	rep, err := eng.Recovery.Doctor(ctx, false, "", "test")
	if err != nil || !rep.Healthy {
		t.Fatalf("doctor = %+v err=%v", rep, err)
	}
}

// A WAL created by the restored database must not be replayed onto the rolled-back one.
func TestSQLiteRollbackDropsForeignWAL(t *testing.T) {
	ctx, _, dataDir, eng := setupWorkspace(t)
	dbPath := filepath.Join(filepath.Dir(dataDir), "app.db")
	exec := func(q string) {
		t.Helper()
		db, err := sql.Open("sqlite", dbPath)
		if err != nil {
			t.Fatal(err)
		}
		defer db.Close()
		if _, err := db.Exec(q); err != nil {
			t.Fatal(err)
		}
	}
	exec("CREATE TABLE t(v TEXT); INSERT INTO t VALUES('v1')")
	if _, err := eng.AddResource(ctx, meta.Resource{ID: "db", Kind: "sqlite", Path: dbPath}, "", "test"); err != nil {
		t.Fatal(err)
	}
	cp, _, err := eng.CreateCheckpoint(ctx, checkpoint.CreateOptions{Label: "v1"})
	if err != nil {
		t.Fatal(err)
	}
	exec("UPDATE t SET v='live'")
	eng.Recovery.SetFaultInjector(func(s recovery.State, _ string) error {
		if s == recovery.StateAtomicSwapping {
			writeFile(t, dbPath+"-wal", "foreign wal")
		}
		return nil
	})
	rep, err := eng.ExecuteRecovery(ctx, recovery.ExecuteOptions{
		CheckpointID: cp.ID,
		HealthProbes: []health.Probe{{Kind: "file_hash", Target: filepath.Join(dataDir, "missing")}},
	})
	if err == nil || !rep.RolledBack {
		t.Fatalf("expected rollback, rep=%+v err=%v", rep, err)
	}
	if _, err := os.Stat(dbPath + "-wal"); !os.IsNotExist(err) {
		t.Fatalf("foreign -wal still present, stat err=%v", err)
	}
	db, err := sql.Open("sqlite", dbPath)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	var v string
	if err := db.QueryRow("SELECT v FROM t").Scan(&v); err != nil || v != "live" {
		t.Fatalf("v=%q err=%v, want live", v, err)
	}
}

// Symlinks replaced or removed by a recovery come back on rollback.
func TestRollbackRestoresSymlinks(t *testing.T) {
	ctx, _, dataDir, eng := setupWorkspace(t)
	eng.Config.SymlinkPolicy = "preserve"
	writeFile(t, filepath.Join(dataDir, "real.txt"), "real")
	cp, _, err := eng.CreateCheckpoint(ctx, checkpoint.CreateOptions{Label: "v1"})
	if err != nil {
		t.Fatal(err)
	}
	link := filepath.Join(dataDir, "link.txt")
	if err := os.Symlink("real.txt", link); err != nil {
		t.Skipf("symlinks unavailable: %v", err)
	}
	rep, err := eng.ExecuteRecovery(ctx, recovery.ExecuteOptions{
		CheckpointID: cp.ID,
		HealthProbes: []health.Probe{{Kind: "file_hash", Target: filepath.Join(dataDir, "missing")}},
	})
	if err == nil || rep == nil || !rep.RolledBack {
		t.Fatalf("expected rollback, rep=%+v err=%v", rep, err)
	}
	if got, err := os.Readlink(link); err != nil || got != "real.txt" {
		t.Fatalf("link = %q err=%v", got, err)
	}
}

// The live tree may hold a directory where the checkpoint has a file, and the other way round.
func TestRecoveryAcrossFileDirectoryConflicts(t *testing.T) {
	for _, unhealthy := range []bool{false, true} {
		ctx, _, dataDir, eng := setupWorkspace(t)
		writeFile(t, filepath.Join(dataDir, "a"), "file")
		writeFile(t, filepath.Join(dataDir, "b", "c", "d"), "nested")
		cp, _, err := eng.CreateCheckpoint(ctx, checkpoint.CreateOptions{Label: "v1"})
		if err != nil {
			t.Fatal(err)
		}
		_ = os.Remove(filepath.Join(dataDir, "a"))
		_ = os.RemoveAll(filepath.Join(dataDir, "b"))
		writeFile(t, filepath.Join(dataDir, "a", "x"), "live-x")
		writeFile(t, filepath.Join(dataDir, "b"), "live-b")
		opts := recovery.ExecuteOptions{CheckpointID: cp.ID}
		if unhealthy {
			opts.HealthProbes = []health.Probe{{Kind: "file_hash", Target: filepath.Join(dataDir, "missing")}}
		}
		rep, err := eng.ExecuteRecovery(ctx, opts)
		if unhealthy {
			if err == nil || !rep.RolledBack {
				t.Fatalf("rep=%+v err=%v", rep, err)
			}
			assertFile(t, filepath.Join(dataDir, "a", "x"), "live-x")
			assertFile(t, filepath.Join(dataDir, "b"), "live-b")
			continue
		}
		if err != nil {
			t.Fatal(err)
		}
		assertFile(t, filepath.Join(dataDir, "a"), "file")
		assertFile(t, filepath.Join(dataDir, "b", "c", "d"), "nested")
	}
}

// Healing an old quarantined operation must not overwrite what a later recovery restored.
func TestDoctorDoesNotUndoLaterRecovery(t *testing.T) {
	ctx, _, dataDir, eng := setupWorkspace(t)
	a := filepath.Join(dataDir, "a.txt")
	writeFile(t, a, "v1")
	cp, _, err := eng.CreateCheckpoint(ctx, checkpoint.CreateOptions{Label: "v1"})
	if err != nil {
		t.Fatal(err)
	}
	writeFile(t, a, "damaged")
	eng.Recovery.SetFaultInjector(func(s recovery.State, _ string) error {
		if s == recovery.StateProbingHealth {
			return errors.New("injected fault")
		}
		return nil
	})
	_, _ = eng.ExecuteRecovery(ctx, recovery.ExecuteOptions{CheckpointID: cp.ID})
	eng.Recovery.SetFaultInjector(nil)
	if _, err := eng.ExecuteRecovery(ctx, recovery.ExecuteOptions{CheckpointID: cp.ID}); err != nil {
		t.Fatal(err)
	}
	rep, err := eng.Recovery.Doctor(ctx, true, "", "test")
	if err != nil || !rep.Healthy || len(rep.Findings) != 1 {
		t.Fatalf("doctor=%+v err=%v", rep, err)
	}
	assertFile(t, a, "v1")
	if rep, _ := eng.Recovery.Doctor(ctx, false, "", "test"); !rep.Healthy {
		t.Fatalf("second doctor=%+v", rep)
	}
}

func TestDiffUnchangedSQLiteIsClean(t *testing.T) {
	ctx, _, dataDir, eng := setupWorkspace(t)
	dbPath := filepath.Join(filepath.Dir(dataDir), "app.db")
	db, err := sql.Open("sqlite", dbPath)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := db.Exec("CREATE TABLE t(v TEXT); INSERT INTO t VALUES('a'),('b'); DELETE FROM t WHERE v='a'"); err != nil {
		t.Fatal(err)
	}
	_ = db.Close()
	if _, err := eng.AddResource(ctx, meta.Resource{ID: "db", Kind: "sqlite", Path: dbPath}, "", "test"); err != nil {
		t.Fatal(err)
	}
	cp, _, err := eng.CreateCheckpoint(ctx, checkpoint.CreateOptions{Label: "v1"})
	if err != nil {
		t.Fatal(err)
	}
	d, err := eng.Checkpoints.Diff(ctx, cp.ID, "working")
	if err != nil || d.TotalChangedFiles != 0 {
		t.Fatalf("diff=%+v err=%v", d, err)
	}
}
