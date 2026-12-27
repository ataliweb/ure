package resource

import (
	"context"
	"database/sql"
	"os"
	"path/filepath"
	"strings"
	"testing"

	_ "modernc.org/sqlite"

	uerr "github.com/universal-recovery-engine/ure/internal/errors"
)

func TestPathTraversalAndSymlinkEscapeRejection(t *testing.T) {
	root := t.TempDir()
	outside := filepath.Join(t.TempDir(), "secret.txt")
	if err := os.WriteFile(outside, []byte("top-secret"), 0o600); err != nil {
		t.Fatal(err)
	}

	cases := []string{
		"../../etc/passwd",
		"..\\..\\windows\\system32\\cmd.exe",
		"/etc/passwd",
		"C:\\Windows\\win.ini",
		"sub/../../escape.txt",
		"bad\x00name.txt",
		"",
	}
	for _, c := range cases {
		if _, err := NormalizeRelPath(c); err == nil {
			t.Fatalf("expected path %q to be rejected", c)
		}
	}

	if err := ValidateSymlinkTarget(root, "link.txt", "../../outside.txt"); !uerr.IsCode(err, uerr.CodePolicy) {
		t.Fatalf("expected policy error for escaping symlink target, got %v", err)
	}
	if err := ValidateSymlinkTarget(root, "sub/link.txt", "../ok.txt"); err != nil {
		t.Fatalf("expected confined relative symlink to be allowed, got %v", err)
	}

	// Real OS symlink escape test (skipped cleanly only if Windows lacks symlink privilege).
	linkPath := filepath.Join(root, "escape-link")
	if err := os.Symlink(outside, linkPath); err == nil {
		if _, err := ResolveConfined(root, "escape-link", "deny"); !uerr.IsCode(err, uerr.CodePolicy) {
			t.Fatalf("expected ResolveConfined to reject real escaping symlink, got %v", err)
		}
	} else {
		t.Logf("skipping real symlink creation test (OS privilege): %v", err)
	}

	// Globstar matching.
	if !MatchAnyGlob("node_modules/pkg/index.js", []string{"**/node_modules/**"}) {
		t.Fatal("expected globstar match")
	}
	if !MatchAnyGlob("logs/debug.tmp", []string{"*.tmp"}) {
		t.Fatal("expected extension glob match against basename")
	}
}

func TestSQLiteOnlineSnapshotAndIntegrity(t *testing.T) {
	ctx := context.Background()
	dir := t.TempDir()
	dbPath := filepath.Join(dir, "app.db")
	snapPath := filepath.Join(dir, "snap.db")

	db, err := sql.Open("sqlite", filepath.ToSlash(dbPath)+"?_pragma=journal_mode(WAL)")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := db.Exec(`CREATE TABLE users (id INTEGER PRIMARY KEY, email TEXT); INSERT INTO users (email) VALUES ('alice@example.com'), ('bob@example.com');`); err != nil {
		_ = db.Close()
		t.Fatal(err)
	}

	// Snapshot while source DB connection is still open (online snapshot!).
	info, err := SnapshotSQLite(ctx, dbPath, snapPath)
	_ = db.Close()
	if err != nil {
		t.Fatalf("SnapshotSQLite: %v", err)
	}
	if !info.IntegrityOK || !strings.HasPrefix(info.SchemaHash, "sha256:") || info.Size == 0 {
		t.Fatalf("unexpected sqlite snapshot info: %+v", info)
	}

	// Verify restored snapshot has both rows.
	rdb, err := sql.Open("sqlite", filepath.ToSlash(snapPath)+"?mode=ro")
	if err != nil {
		t.Fatal(err)
	}
	defer rdb.Close()
	var count int
	if err := rdb.QueryRow(`SELECT COUNT(*) FROM users`).Scan(&count); err != nil || count != 2 {
		t.Fatalf("expected 2 rows in snapshot, got count=%d err=%v", count, err)
	}

	// Corrupt snapshot bytes and verify VerifySQLite detects corruption.
	_ = rdb.Close()
	raw, _ := os.ReadFile(snapPath)
	for i := 0; i < len(raw) && i < 64; i++ {
		raw[i] = 0xAA
	}
	_ = os.WriteFile(snapPath, raw, 0o600)
	ok, _, _, _ := VerifySQLite(ctx, snapPath)
	if ok {
		t.Fatal("expected corrupted SQLite file to fail PRAGMA integrity_check")
	}
}

func TestPostgresUnreachableHonestDiagnosticsAndRedaction(t *testing.T) {
	ctx := context.Background()
	dest := filepath.Join(t.TempDir(), "pg.json")
	_, err := SnapshotPostgres(ctx, "postgres://user:supersecretpw@127.0.0.1:1/nonexistent?connect_timeout=1", dest, false)
	if err == nil {
		t.Fatal("expected error connecting to unreachable postgres server")
	}
	if strings.Contains(err.Error(), "supersecretpw") {
		t.Fatalf("password leaked in postgres diagnostic error: %v", err)
	}
}
