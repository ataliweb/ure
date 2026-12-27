package resource

import (
	"context"
	"os"
	"path/filepath"
	"testing"

	"github.com/jackc/pgx/v5"
)

// Needs a disposable database: URE_TEST_POSTGRES_DSN=postgres://... go test ./internal/resource
func TestPostgresSnapshotRestoreRoundTrip(t *testing.T) {
	dsn := os.Getenv("URE_TEST_POSTGRES_DSN")
	if dsn == "" {
		t.Skip("URE_TEST_POSTGRES_DSN not set")
	}
	ctx := context.Background()
	conn, err := pgx.Connect(ctx, dsn)
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close(ctx)
	exec := func(q string) {
		t.Helper()
		if _, err := conn.Exec(ctx, q); err != nil {
			t.Fatalf("%s: %v", q, err)
		}
	}
	exec(`DROP SCHEMA IF EXISTS ure_it CASCADE; CREATE SCHEMA ure_it; SET search_path = ure_it;
		-- "a_child" sorts before the table it references, and "node" references itself.
		CREATE TABLE z_parent (id int GENERATED ALWAYS AS IDENTITY PRIMARY KEY, name text);
		CREATE TABLE a_child (id serial PRIMARY KEY, parent int NOT NULL REFERENCES z_parent, note varchar(20));
		CREATE TABLE node (id int PRIMARY KEY, up int REFERENCES node);
		CREATE TABLE types (b bytea, n numeric(20,10), ts timestamptz, j jsonb, arr text[], u uuid, iv interval, f float8,
			big bigint, double_big bigint GENERATED ALWAYS AS (big * 2) STORED);
		CREATE TABLE part (k int, v text) PARTITION BY RANGE (k);
		CREATE TABLE part_1 PARTITION OF part FOR VALUES FROM (0) TO (100);
		CREATE FUNCTION upcase() RETURNS trigger LANGUAGE plpgsql AS $$ BEGIN NEW.name = upper(NEW.name); RETURN NEW; END $$;
		INSERT INTO z_parent(name) VALUES ('one'), ('two');
		CREATE TRIGGER t BEFORE INSERT ON z_parent FOR EACH ROW EXECUTE FUNCTION upcase();
		INSERT INTO a_child(parent, note) VALUES (1, 'x'), (2, NULL);
		INSERT INTO node VALUES (1, NULL), (2, 1);
		INSERT INTO types(b, n, ts, j, arr, u, iv, f, big) VALUES ('\x00ff', 1234567890.0123456789, '2024-02-29 12:00:00.123456+03',
			'{"a":[1,null]}', ARRAY['a,b', NULL, '"q"'], 'a0eebc99-9c0b-4ef8-bb6d-6bb9bd380a11', '1 mon 2 days', 0.1, 9007199254740993);
		INSERT INTO part VALUES (5, 'five')`)
	defer exec(`DROP SCHEMA ure_it CASCADE`)

	before := filepath.Join(t.TempDir(), "before.json")
	if _, err := SnapshotPostgres(ctx, dsn, before); err != nil {
		t.Fatal(err)
	}
	exec(`DELETE FROM a_child; DELETE FROM z_parent; INSERT INTO z_parent(name) VALUES ('junk'); UPDATE types SET n = 0, b = NULL;
		DELETE FROM node; INSERT INTO part VALUES (6, 'six'); SELECT nextval('a_child_id_seq')`)
	if err := RestorePostgres(ctx, dsn, before); err != nil {
		t.Fatal(err)
	}
	after := filepath.Join(t.TempDir(), "after.json")
	if _, err := SnapshotPostgres(ctx, dsn, after); err != nil {
		t.Fatal(err)
	}
	a, _ := os.ReadFile(before)
	b, _ := os.ReadFile(after)
	if string(a) != string(b) {
		t.Fatalf("restored content differs:\n%s\n---\n%s", a, b)
	}
	// Keys, triggers and sequences work again.
	if _, err := conn.Exec(ctx, `INSERT INTO a_child(parent) VALUES (999)`); err == nil {
		t.Error("foreign key was not re-created")
	}
	var id int
	var name string
	if err := conn.QueryRow(ctx, `INSERT INTO z_parent(name) VALUES ('three') RETURNING id, name`).Scan(&id, &name); err != nil || id != 3 || name != "THREE" {
		t.Errorf("id=%d name=%q err=%v, want 3 THREE", id, name, err)
	}
}
