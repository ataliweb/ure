package resource

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"

	"github.com/universal-recovery-engine/ure/internal/crypto"
	uerr "github.com/universal-recovery-engine/ure/internal/errors"
)

// PostgresSnapshotInfo describes a logical snapshot of a PostgreSQL database.
type PostgresSnapshotInfo struct {
	SnapshotPath string `json:"snapshot_path"`
	Size         int64  `json:"size"`
	SchemaHash   string `json:"schema_hash"`
	TableCount   int    `json:"table_count"`
	RowCount     int64  `json:"row_count"`
	Method       string `json:"method"` // pg_dump or pgx_repeatable_read
}

type pgLogicalDump struct {
	Format     string        `json:"format"`
	CapturedAt string        `json:"captured_at"`
	SchemaHash string        `json:"schema_hash"`
	Tables     []pgTableDump `json:"tables"`
}

type pgTableDump struct {
	Schema  string         `json:"schema"`
	Name    string         `json:"name"`
	Columns []pgColumnMeta `json:"columns"`
	Rows    [][]any        `json:"rows"`
}

type pgColumnMeta struct {
	Name string `json:"name"`
	Type string `json:"type"`
}

// SnapshotPostgres captures a consistent repeatable-read logical snapshot using pure-Go pgx/v5.
// If pg_dump is explicitly requested via usePgDump=true and present in PATH, delegates to pg_dump --format=plain.
// Returns honest diagnostic errors if the PostgreSQL server is unreachable.
func SnapshotPostgres(ctx context.Context, dsn, destPath string, usePgDump bool) (*PostgresSnapshotInfo, error) {
	if dsn == "" {
		return nil, uerr.InvalidInput("postgres resource DSN is required")
	}
	if err := os.MkdirAll(filepath.Dir(destPath), 0o700); err != nil {
		return nil, uerr.IO("create postgres snapshot dir", err)
	}

	if usePgDump {
		if pgDumpBin, err := exec.LookPath("pg_dump"); err == nil {
			cmd := exec.CommandContext(ctx, pgDumpBin, "--format=plain", "--no-owner", "--no-acl", "--file", destPath, dsn)
			if out, runErr := cmd.CombinedOutput(); runErr != nil {
				return nil, uerr.IO(fmt.Sprintf("pg_dump failed: %s", crypto.ScrubString(string(out))), runErr)
			}
			raw, rerr := os.ReadFile(destPath)
			if rerr != nil {
				return nil, uerr.IO("read pg_dump output", rerr)
			}
			return &PostgresSnapshotInfo{
				SnapshotPath: destPath,
				Size:         int64(len(raw)),
				SchemaHash:   "sha256:" + crypto.SHA256Hex(raw),
				Method:       "pg_dump",
			}, nil
		}
	}

	conn, err := pgx.Connect(ctx, dsn)
	if err != nil {
		return nil, uerr.IO("cannot reach PostgreSQL server ("+crypto.ScrubString(dsn)+")", err)
	}
	defer conn.Close(ctx)

	tx, err := conn.BeginTx(ctx, pgx.TxOptions{IsoLevel: pgx.RepeatableRead, AccessMode: pgx.ReadOnly})
	if err != nil {
		return nil, uerr.IO("start REPEATABLE READ snapshot transaction", err)
	}
	defer func() { _ = tx.Rollback(ctx) }()

	// Explicitly enforce REPEATABLE READ snapshot isolation.
	if _, err := tx.Exec(ctx, "SET TRANSACTION ISOLATION LEVEL REPEATABLE READ"); err != nil {
		// Already set by BeginTx; ignore benign error if already active.
		_ = err
	}

	tRows, err := tx.Query(ctx, `
		SELECT table_schema, table_name
		FROM information_schema.tables
		WHERE table_type = 'BASE TABLE' AND table_schema NOT IN ('pg_catalog', 'information_schema')
		ORDER BY table_schema, table_name`)
	if err != nil {
		return nil, uerr.IO("query PostgreSQL tables", err)
	}
	type tblRef struct{ schema, name string }
	var tables []tblRef
	for tRows.Next() {
		var tr tblRef
		if serr := tRows.Scan(&tr.schema, &tr.name); serr != nil {
			tRows.Close()
			return nil, uerr.IO("scan PostgreSQL table list", serr)
		}
		tables = append(tables, tr)
	}
	tRows.Close()

	dump := pgLogicalDump{
		Format:     "ure-pg-logical-v1",
		CapturedAt: time.Now().UTC().Format(time.RFC3339Nano),
	}
	var schemaBuf strings.Builder
	var totalRows int64

	for _, tr := range tables {
		cRows, err := tx.Query(ctx, `
			SELECT column_name, data_type
			FROM information_schema.columns
			WHERE table_schema = $1 AND table_name = $2
			ORDER BY ordinal_position`, tr.schema, tr.name)
		if err != nil {
			return nil, uerr.IO("query columns for "+tr.schema+"."+tr.name, err)
		}
		var cols []pgColumnMeta
		for cRows.Next() {
			var cm pgColumnMeta
			if serr := cRows.Scan(&cm.Name, &cm.Type); serr != nil {
				cRows.Close()
				return nil, uerr.IO("scan column metadata", serr)
			}
			cols = append(cols, cm)
			fmt.Fprintf(&schemaBuf, "%s.%s.%s:%s\n", tr.schema, tr.name, cm.Name, cm.Type)
		}
		cRows.Close()

		ident := pgx.Identifier{tr.schema, tr.name}.Sanitize()
		dRows, err := tx.Query(ctx, "SELECT * FROM "+ident)
		if err != nil {
			return nil, uerr.IO("export rows from "+ident, err)
		}
		var rows [][]any
		for dRows.Next() {
			vals, verr := dRows.Values()
			if verr != nil {
				dRows.Close()
				return nil, uerr.IO("read row values from "+ident, verr)
			}
			rows = append(rows, vals)
			totalRows++
		}
		dRows.Close()
		if err := dRows.Err(); err != nil {
			return nil, uerr.IO("iterate rows from "+ident, err)
		}

		dump.Tables = append(dump.Tables, pgTableDump{
			Schema:  tr.schema,
			Name:    tr.name,
			Columns: cols,
			Rows:    rows,
		})
	}

	dump.SchemaHash = "sha256:" + crypto.SHA256Hex([]byte(schemaBuf.String()))
	encoded, err := json.MarshalIndent(dump, "", "  ")
	if err != nil {
		return nil, uerr.Internal("marshal PostgreSQL logical snapshot", err)
	}
	if err := os.WriteFile(destPath, encoded, 0o600); err != nil {
		return nil, uerr.IO("write PostgreSQL snapshot", err)
	}
	return &PostgresSnapshotInfo{
		SnapshotPath: destPath,
		Size:         int64(len(encoded)),
		SchemaHash:   dump.SchemaHash,
		TableCount:   len(tables),
		RowCount:     totalRows,
		Method:       "pgx_repeatable_read",
	}, nil
}

// RestorePostgres restores a PostgreSQL snapshot produced by SnapshotPostgres.
// For JSON logical dumps it truncates and reloads each table inside a single transaction.
// For plain SQL dumps it delegates to psql.
func RestorePostgres(ctx context.Context, dsn, snapshotPath string) error {
	if dsn == "" {
		return uerr.InvalidInput("postgres DSN is required for restore")
	}
	raw, err := os.ReadFile(snapshotPath)
	if err != nil {
		return uerr.IO("read postgres snapshot "+snapshotPath, err)
	}

	var dump pgLogicalDump
	if err := json.Unmarshal(raw, &dump); err != nil || dump.Format != "ure-pg-logical-v1" {
		psqlBin, lerr := exec.LookPath("psql")
		if lerr != nil {
			return uerr.IO("snapshot is plain SQL but psql binary is not installed in PATH", lerr)
		}
		cmd := exec.CommandContext(ctx, psqlBin, "--single-transaction", "--set", "ON_ERROR_STOP=1", "--file", snapshotPath, dsn)
		if out, rerr := cmd.CombinedOutput(); rerr != nil {
			return uerr.IO("psql restore failed: "+crypto.ScrubString(string(out)), rerr)
		}
		return nil
	}

	conn, err := pgx.Connect(ctx, dsn)
	if err != nil {
		return uerr.IO("cannot reach PostgreSQL server for restore ("+crypto.ScrubString(dsn)+")", err)
	}
	defer conn.Close(ctx)

	tx, err := conn.Begin(ctx)
	if err != nil {
		return uerr.IO("begin postgres restore transaction", err)
	}
	defer func() { _ = tx.Rollback(ctx) }()

	for _, tbl := range dump.Tables {
		ident := pgx.Identifier{tbl.Schema, tbl.Name}.Sanitize()
		if _, err := tx.Exec(ctx, "TRUNCATE TABLE "+ident+" CASCADE"); err != nil {
			return uerr.IO("truncate "+ident, err)
		}
		if len(tbl.Rows) == 0 || len(tbl.Columns) == 0 {
			continue
		}
		colNames := make([]string, len(tbl.Columns))
		placeholders := make([]string, len(tbl.Columns))
		for i, c := range tbl.Columns {
			colNames[i] = pgx.Identifier{c.Name}.Sanitize()
			placeholders[i] = fmt.Sprintf("$%d", i+1)
		}
		insertSQL := fmt.Sprintf("INSERT INTO %s (%s) VALUES (%s)", ident, strings.Join(colNames, ", "), strings.Join(placeholders, ", "))
		for _, row := range tbl.Rows {
			if _, err := tx.Exec(ctx, insertSQL, row...); err != nil {
				return uerr.IO("insert row into "+ident, err)
			}
		}
	}
	if err := tx.Commit(ctx); err != nil {
		return uerr.IO("commit postgres restore transaction", err)
	}
	return nil
}
