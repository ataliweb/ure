package resource

import (
	"context"
	"database/sql"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"

	_ "modernc.org/sqlite"

	"github.com/universal-recovery-engine/ure/internal/crypto"
	uerr "github.com/universal-recovery-engine/ure/internal/errors"
)

// SQLiteSnapshotInfo describes a verified consistent SQLite online snapshot.
type SQLiteSnapshotInfo struct {
	SnapshotPath string `json:"snapshot_path"`
	Size         int64  `json:"size"`
	SchemaHash   string `json:"schema_hash"`
	IntegrityOK  bool   `json:"integrity_ok"`
	Method       string `json:"method"` // vacuum_into or wal_checkpoint_copy
}

// SnapshotSQLite creates a consistent online snapshot of srcPath at destPath,
// verifies it with PRAGMA integrity_check, and computes its schema hash.
// All file/DB handles are explicitly closed before returning (safe on Windows).
func SnapshotSQLite(ctx context.Context, srcPath, destPath string) (*SQLiteSnapshotInfo, error) {
	if _, err := os.Stat(srcPath); err != nil {
		return nil, uerr.NotFoundf("sqlite source %s not found: %v", srcPath, err)
	}
	if err := os.MkdirAll(filepath.Dir(destPath), 0o700); err != nil {
		return nil, uerr.IO("create sqlite snapshot dir", err)
	}
	_ = os.Remove(destPath)

	srcDSN := filepath.ToSlash(srcPath) + "?_pragma=busy_timeout(5000)&_pragma=journal_mode(WAL)"
	db, err := sql.Open("sqlite", srcDSN)
	if err != nil {
		return nil, uerr.IO("open sqlite source "+srcPath, err)
	}
	db.SetMaxOpenConns(1)

	method := "vacuum_into"
	escapedDest := strings.ReplaceAll(filepath.ToSlash(destPath), "'", "''")
	_, vacErr := db.ExecContext(ctx, fmt.Sprintf("VACUUM INTO '%s'", escapedDest))
	if vacErr != nil {
		// Fallback for empty/new SQLite files or filesystems where VACUUM INTO fails.
		method = "wal_checkpoint_copy"
		_, _ = db.ExecContext(ctx, "PRAGMA wal_checkpoint(TRUNCATE)")
		_ = db.Close()
		if cerr := copyRegularFile(srcPath, destPath); cerr != nil {
			return nil, uerr.IO(fmt.Sprintf("sqlite backup fallback copy failed (vacuum err: %v)", vacErr), cerr)
		}
	} else {
		_ = db.Close()
	}

	ok, schemaHash, detail, verr := VerifySQLite(ctx, destPath)
	if verr != nil {
		_ = os.Remove(destPath)
		return nil, verr
	}
	if !ok {
		_ = os.Remove(destPath)
		return nil, uerr.Integrity("sqlite snapshot failed PRAGMA integrity_check: "+detail, nil)
	}
	fi, err := os.Stat(destPath)
	if err != nil {
		return nil, uerr.IO("stat sqlite snapshot", err)
	}
	return &SQLiteSnapshotInfo{
		SnapshotPath: destPath,
		Size:         fi.Size(),
		SchemaHash:   schemaHash,
		IntegrityOK:  true,
		Method:       method,
	}, nil
}

// VerifySQLite runs PRAGMA integrity_check and computes the canonical schema hash.
func VerifySQLite(ctx context.Context, dbPath string) (ok bool, schemaHash string, detail string, err error) {
	if _, serr := os.Stat(dbPath); serr != nil {
		return false, "", serr.Error(), uerr.NotFoundf("sqlite db %s not found", dbPath)
	}
	dsn := filepath.ToSlash(dbPath) + "?mode=ro&_pragma=busy_timeout(5000)"
	db, err := sql.Open("sqlite", dsn)
	if err != nil {
		return false, "", err.Error(), uerr.IO("open sqlite db for verify", err)
	}
	defer db.Close()
	db.SetMaxOpenConns(1)

	rows, err := db.QueryContext(ctx, "PRAGMA integrity_check")
	if err != nil {
		return false, "", err.Error(), nil
	}
	var msgs []string
	for rows.Next() {
		var s string
		if serr := rows.Scan(&s); serr == nil {
			msgs = append(msgs, s)
		}
	}
	_ = rows.Close()
	if err := rows.Err(); err != nil {
		return false, "", err.Error(), nil
	}
	if len(msgs) != 1 || strings.ToLower(msgs[0]) != "ok" {
		return false, "", strings.Join(msgs, "; "), nil
	}

	sRows, err := db.QueryContext(ctx, "SELECT type, name, tbl_name, sql FROM sqlite_master WHERE sql IS NOT NULL ORDER BY type, name")
	if err != nil {
		return true, "", "ok", nil
	}
	var schemaBuilder strings.Builder
	for sRows.Next() {
		var t, n, tbl, q string
		if serr := sRows.Scan(&t, &n, &tbl, &q); serr == nil {
			schemaBuilder.WriteString(t)
			schemaBuilder.WriteByte('|')
			schemaBuilder.WriteString(n)
			schemaBuilder.WriteByte('|')
			schemaBuilder.WriteString(tbl)
			schemaBuilder.WriteByte('|')
			schemaBuilder.WriteString(q)
			schemaBuilder.WriteByte('\n')
		}
	}
	_ = sRows.Close()
	hash := "sha256:" + crypto.SHA256Hex([]byte(schemaBuilder.String()))
	return true, hash, "ok", nil
}

func copyRegularFile(src, dst string) error {
	in, err := os.Open(src)
	if err != nil {
		return err
	}
	defer in.Close()

	out, err := os.Create(dst)
	if err != nil {
		return err
	}
	if _, err := io.Copy(out, in); err != nil {
		_ = out.Close()
		return err
	}
	if err := out.Sync(); err != nil {
		_ = out.Close()
		return err
	}
	return out.Close()
}
