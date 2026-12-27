package resource

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"github.com/jackc/pgx/v5"

	"github.com/universal-recovery-engine/ure/internal/config"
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
	Method       string `json:"method"`
}

const pgDumpFormat = "ure-pg-logical-v2"

type pgLogicalDump struct {
	Format     string        `json:"format"`
	SchemaHash string        `json:"schema_hash"`
	Tables     []pgTableDump `json:"tables"`
	Sequences  []pgSequence  `json:"sequences"`
}

// pgTableDump stores every value as the text PostgreSQL itself produces for it (NULL as null). Casting
// that text back to the column type is lossless for every type, which a trip through Go or JSON is not.
type pgTableDump struct {
	Schema  string         `json:"schema"`
	Name    string         `json:"name"`
	Columns []pgColumnMeta `json:"columns"`
	Rows    [][]*string    `json:"rows"`
}

type pgColumnMeta struct {
	Name string `json:"name"`
	Type string `json:"type"`
}

type pgSequence struct {
	Schema    string `json:"schema"`
	Name      string `json:"name"`
	LastValue *int64 `json:"last_value"` // nil when the sequence has never been used
	Start     int64  `json:"start"`
}

// pgUserTables selects ordinary tables, including partitions but not their parents (which would list
// the same rows twice). URE's own metadata tables are left out: restoring them along with the data
// would rewind the record of the recovery that is running.
const pgUserTables = `
	SELECT c.oid, n.nspname, c.relname
	FROM pg_class c JOIN pg_namespace n ON n.oid = c.relnamespace
	WHERE c.relkind = 'r' AND n.nspname NOT LIKE 'pg\_%' AND n.nspname <> 'information_schema'
	  AND c.relname NOT IN ('ure_resources', 'ure_checkpoints', 'ure_operations', 'ure_transactions', 'ure_compensations', 'ure_policy', 'ure_audit')
	ORDER BY n.nspname, c.relname`

// pgTextFormat makes the text form of values independent of server and role settings.
const pgTextFormat = `
	SET LOCAL DateStyle = 'ISO, YMD';
	SET LOCAL IntervalStyle = 'postgres';
	SET LOCAL TimeZone = 'UTC';
	SET LOCAL bytea_output = 'hex';
	SET LOCAL extra_float_digits = 3;
	SET LOCAL synchronize_seqscans = off`

// validPgType accepts what format_type() produces. Type names end up in SQL text and cannot be bound
// as parameters.
func validPgType(t string) bool {
	quoted := false
	for _, r := range t {
		switch {
		case r == '"':
			quoted = !quoted
		case quoted, r >= 'a' && r <= 'z', r >= 'A' && r <= 'Z', r >= '0' && r <= '9', strings.ContainsRune("_ .,()[]", r):
		case r == '-': // numeric(3,-2), but never a comment
			if strings.Contains(t, "--") {
				return false
			}
		default:
			return false
		}
	}
	return t != "" && !quoted
}

func pgIdent(parts ...string) string { return pgx.Identifier(parts).Sanitize() }

// SnapshotPostgres captures a consistent repeatable-read logical snapshot using pure-Go pgx/v5.
// Returns honest diagnostic errors if the PostgreSQL server is unreachable.
func SnapshotPostgres(ctx context.Context, dsn, destPath string) (*PostgresSnapshotInfo, error) {
	if dsn == "" {
		return nil, uerr.InvalidInput("postgres resource DSN is required")
	}
	if err := os.MkdirAll(filepath.Dir(destPath), 0o700); err != nil {
		return nil, uerr.IO("create postgres snapshot dir", err)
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
	defer func() { _ = tx.Rollback(context.WithoutCancel(ctx)) }()
	if _, err := tx.Exec(ctx, pgTextFormat); err != nil {
		return nil, uerr.IO("prepare PostgreSQL snapshot session", err)
	}

	type tblRef struct {
		OID    uint32
		Schema string
		Name   string
	}
	tRows, err := tx.Query(ctx, pgUserTables)
	if err != nil {
		return nil, uerr.IO("query PostgreSQL tables", err)
	}
	tables, err := pgx.CollectRows(tRows, pgx.RowToStructByPos[tblRef])
	if err != nil {
		return nil, uerr.IO("read PostgreSQL table list", err)
	}

	dump := pgLogicalDump{Format: pgDumpFormat, Tables: []pgTableDump{}}
	var schemaBuf strings.Builder
	var totalRows int64
	for _, tr := range tables {
		ident := pgIdent(tr.Schema, tr.Name)
		cRows, err := tx.Query(ctx, `
			SELECT attname, format_type(atttypid, atttypmod)
			FROM pg_attribute
			WHERE attrelid = $1 AND attnum > 0 AND NOT attisdropped AND attgenerated = ''
			ORDER BY attnum`, tr.OID)
		if err != nil {
			return nil, uerr.IO("query columns of "+ident, err)
		}
		cols, err := pgx.CollectRows(cRows, pgx.RowToStructByPos[pgColumnMeta])
		if err != nil {
			return nil, uerr.IO("read columns of "+ident, err)
		}
		exprs := make([]string, len(cols))
		for i, c := range cols {
			exprs[i] = pgIdent(c.Name) + "::text"
			fmt.Fprintf(&schemaBuf, "%s.%s:%s\n", ident, pgIdent(c.Name), c.Type)
		}
		dRows, err := tx.Query(ctx, "SELECT ARRAY["+strings.Join(exprs, ", ")+"]::text[] FROM ONLY "+ident)
		if err != nil {
			return nil, uerr.IO("export rows from "+ident, err)
		}
		rows, err := pgx.CollectRows(dRows, pgx.RowTo[[]*string])
		if err != nil {
			return nil, uerr.IO("read rows from "+ident, err)
		}
		totalRows += int64(len(rows))
		dump.Tables = append(dump.Tables, pgTableDump{Schema: tr.Schema, Name: tr.Name, Columns: cols, Rows: rows})
	}

	sRows, err := tx.Query(ctx, `
		SELECT schemaname, sequencename, last_value, start_value FROM pg_sequences
		WHERE sequencename NOT LIKE 'ure\_%' ORDER BY schemaname, sequencename`)
	if err != nil {
		return nil, uerr.IO("query PostgreSQL sequences", err)
	}
	if dump.Sequences, err = pgx.CollectRows(sRows, pgx.RowToStructByPos[pgSequence]); err != nil {
		return nil, uerr.IO("read PostgreSQL sequences", err)
	}

	dump.SchemaHash = "sha256:" + crypto.SHA256Hex([]byte(schemaBuf.String()))
	encoded, err := json.MarshalIndent(dump, "", "  ")
	if err != nil {
		return nil, uerr.Internal("marshal PostgreSQL logical snapshot", err)
	}
	if err := config.AtomicWriteFile(destPath, encoded, 0o600); err != nil {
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

// RestorePostgres restores a PostgreSQL snapshot produced by SnapshotPostgres in one transaction:
// either every captured table and sequence returns to its captured content, or nothing changes.
// Tables created after the snapshot keep their rows, provided they still satisfy their foreign keys.
func RestorePostgres(ctx context.Context, dsn, snapshotPath string) error {
	if dsn == "" {
		return uerr.InvalidInput("postgres DSN is required for restore")
	}
	raw, err := os.ReadFile(snapshotPath)
	if err != nil {
		return uerr.IO("read postgres snapshot "+snapshotPath, err)
	}

	var dump pgLogicalDump
	if jerr := json.Unmarshal(raw, &dump); jerr != nil || dump.Format != pgDumpFormat {
		return uerr.Integrity(fmt.Sprintf("unsupported PostgreSQL snapshot format %q (this version restores %s)", dump.Format, pgDumpFormat), jerr)
	}
	for _, t := range dump.Tables {
		for _, c := range t.Columns {
			if !validPgType(c.Type) {
				return uerr.Integrity(fmt.Sprintf("invalid type %q for column %s.%s in the snapshot", c.Type, t.Name, c.Name), nil)
			}
		}
	}

	conn, err := pgx.Connect(ctx, dsn)
	if err != nil {
		return uerr.IO("cannot reach PostgreSQL server for restore ("+crypto.ScrubString(dsn)+")", err)
	}
	defer conn.Close(context.WithoutCancel(ctx))

	tx, err := conn.Begin(ctx)
	if err != nil {
		return uerr.IO("begin postgres restore transaction", err)
	}
	defer func() { _ = tx.Rollback(context.WithoutCancel(ctx)) }()
	exec := func(what, sql string, args ...any) error {
		if _, err := tx.Exec(ctx, sql, args...); err != nil {
			return uerr.IO("postgres restore: "+what, err)
		}
		return nil
	}
	if err := exec("prepare session", pgTextFormat); err != nil {
		return err
	}

	// Foreign keys and user triggers would reject or alter rows while tables are half loaded. DDL is
	// transactional, so take them away and put them back; re-adding a key validates the restored data.
	type ddl struct{ Table, Name, Def string }
	collect := func(what, sql string) ([]ddl, error) {
		rows, err := tx.Query(ctx, sql)
		if err != nil {
			return nil, uerr.IO("postgres restore: list "+what, err)
		}
		out, err := pgx.CollectRows(rows, pgx.RowToStructByPos[ddl])
		if err != nil {
			return nil, uerr.IO("postgres restore: list "+what, err)
		}
		return out, nil
	}
	const userSchema = `n.nspname NOT LIKE 'pg\_%' AND n.nspname <> 'information_schema' AND c.relname NOT LIKE 'ure\_%'`
	fks, err := collect("foreign keys", `
		SELECT format('%I.%I', n.nspname, c.relname), k.conname::text, pg_get_constraintdef(k.oid)
		FROM pg_constraint k JOIN pg_class c ON c.oid = k.conrelid JOIN pg_namespace n ON n.oid = c.relnamespace
		WHERE k.contype = 'f' AND k.conparentid = 0 AND `+userSchema+` ORDER BY k.oid`)
	if err != nil {
		return err
	}
	triggers, err := collect("triggers", `
		SELECT format('%I.%I', n.nspname, c.relname), t.tgname::text, t.tgenabled::text
		FROM pg_trigger t JOIN pg_class c ON c.oid = t.tgrelid JOIN pg_namespace n ON n.oid = c.relnamespace
		WHERE NOT t.tgisinternal AND t.tgenabled <> 'D' AND c.relkind = 'r' AND `+userSchema+` ORDER BY t.oid`)
	if err != nil {
		return err
	}
	for _, k := range fks {
		if err := exec("suspend "+k.Name, "ALTER TABLE "+k.Table+" DROP CONSTRAINT "+pgIdent(k.Name)); err != nil {
			return err
		}
	}
	for _, t := range triggers {
		if err := exec("suspend "+t.Name, "ALTER TABLE "+t.Table+" DISABLE TRIGGER "+pgIdent(t.Name)); err != nil {
			return err
		}
	}

	for _, tbl := range dump.Tables {
		ident := pgIdent(tbl.Schema, tbl.Name)
		if err := exec("empty "+ident, "TRUNCATE TABLE ONLY "+ident); err != nil {
			return err
		}
		if len(tbl.Rows) == 0 || len(tbl.Columns) == 0 {
			continue
		}
		names := make([]string, len(tbl.Columns))
		values := make([]string, len(tbl.Columns))
		for i, c := range tbl.Columns {
			names[i] = pgIdent(c.Name)
			values[i] = fmt.Sprintf("($1::text[])[%d]::%s", i+1, c.Type)
		}
		insert := fmt.Sprintf("INSERT INTO %s (%s) OVERRIDING SYSTEM VALUE VALUES (%s)", ident, strings.Join(names, ", "), strings.Join(values, ", "))
		for start := 0; start < len(tbl.Rows); start += 1000 {
			batch := &pgx.Batch{}
			for _, row := range tbl.Rows[start:min(start+1000, len(tbl.Rows))] {
				if len(row) != len(tbl.Columns) {
					return uerr.Integrity("postgres snapshot row of "+ident+" does not match its columns", nil)
				}
				batch.Queue(insert, row)
			}
			if err := tx.SendBatch(ctx, batch).Close(); err != nil {
				return uerr.IO("postgres restore: insert into "+ident, err)
			}
		}
	}

	for _, s := range dump.Sequences {
		value, used := s.Start, false
		if s.LastValue != nil {
			value, used = *s.LastValue, true
		}
		if err := exec("reset sequence "+s.Name, "SELECT setval($1::text::regclass, $2, $3)", pgIdent(s.Schema, s.Name), value, used); err != nil {
			return err
		}
	}
	// Fire anything deferred now: ALTER TABLE is refused while trigger events are pending.
	if err := exec("check deferred constraints", "SET CONSTRAINTS ALL IMMEDIATE"); err != nil {
		return err
	}
	for _, t := range triggers {
		mode := "ENABLE"
		switch t.Def {
		case "A":
			mode = "ENABLE ALWAYS"
		case "R":
			mode = "ENABLE REPLICA"
		}
		if err := exec("resume "+t.Name, "ALTER TABLE "+t.Table+" "+mode+" TRIGGER "+pgIdent(t.Name)); err != nil {
			return err
		}
	}
	for _, k := range fks {
		if err := exec("resume "+k.Name, "ALTER TABLE "+k.Table+" ADD CONSTRAINT "+pgIdent(k.Name)+" "+k.Def); err != nil {
			return err
		}
	}
	if err := tx.Commit(ctx); err != nil {
		return uerr.IO("commit postgres restore transaction", err)
	}
	return nil
}
