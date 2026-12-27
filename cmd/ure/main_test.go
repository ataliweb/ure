package main

import (
	"bytes"
	"encoding/json"
	"io/fs"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/universal-recovery-engine/ure/internal/config"
	uerr "github.com/universal-recovery-engine/ure/internal/errors"
	"github.com/universal-recovery-engine/ure/internal/version"
)

// workspace runs commands through run(), so the tests always cover the current sources and never a
// binary that was built earlier.
type workspace struct {
	t             *testing.T
	storage, file string
}

func newWorkspace(t *testing.T) *workspace {
	t.Helper()
	for _, name := range []string{"URE_STORAGE", "URE_PASSPHRASE", "URE_MASTER_KEY", "URE_MASTER_KEY_FILE", "URE_POSTGRES_DSN", "URE_S3_ENDPOINT", "URE_S3_BUCKET"} {
		t.Setenv(name, "")
	}
	base := t.TempDir()
	w := &workspace{t: t, storage: filepath.Join(base, ".ure"), file: filepath.Join(base, "data", "a.txt")}
	if err := os.Mkdir(filepath.Dir(w.file), 0o755); err != nil {
		t.Fatal(err)
	}
	w.write("v1")
	w.expect(0, "init")
	w.expect(0, "resource", "add", "--id", "d", "--kind", "directory", "--path", filepath.Dir(w.file))
	return w
}

func (w *workspace) write(body string) {
	w.t.Helper()
	if err := os.WriteFile(w.file, []byte(body), 0o644); err != nil {
		w.t.Fatal(err)
	}
}

func (w *workspace) assertContent(want string) {
	w.t.Helper()
	if got, err := os.ReadFile(w.file); err != nil || string(got) != want {
		w.t.Fatalf("content = %q (%v), want %q", got, err, want)
	}
}

// expect runs one command with --json, checks its exit code, and returns the parsed object.
func (w *workspace) expect(code int, args ...string) map[string]any {
	w.t.Helper()
	var stdout, stderr bytes.Buffer
	if got := run(append([]string{"--storage", w.storage, "--json"}, args...), strings.NewReader(""), &stdout, &stderr); got != code {
		w.t.Fatalf("ure %s: exit %d, want %d\n%s%s", strings.Join(args, " "), got, code, &stdout, &stderr)
	}
	var out map[string]any
	if err := json.Unmarshal(stdout.Bytes(), &out); err != nil {
		w.t.Fatalf("ure %s: stdout is not a JSON object: %v\n%s", strings.Join(args, " "), err, &stdout)
	}
	if _, failed := out["error"].(map[string]any); failed != (code != 0) {
		w.t.Fatalf("ure %s: exit %d with output %s", strings.Join(args, " "), code, &stdout)
	}
	return out
}

func (w *workspace) expectError(code int, errCode string, args ...string) {
	w.t.Helper()
	if got := w.expect(code, args...)["error"].(map[string]any)["code"]; got != errCode {
		w.t.Fatalf("ure %s: error code %v, want %s", strings.Join(args, " "), got, errCode)
	}
}

func (w *workspace) checkpoint(args ...string) string {
	w.t.Helper()
	return w.expect(0, append([]string{"checkpoint", "create"}, args...)...)["id"].(string)
}

func TestSmoke(t *testing.T) {
	w := newWorkspace(t)
	if v := w.expect(0, "version"); v["version"] != version.Version || v["protocol_version"] != "v1" {
		t.Fatalf("version = %v", v)
	}
	id := w.checkpoint("--label", "v1", "--tag", "env=test")
	w.write("v2")
	w.expect(0, "checkpoint", "verify", id)
	w.expect(0, "recovery", "rehearsal", id)
	w.assertContent("v2")
	w.expect(0, "recovery", "execute", id)
	w.assertContent("v1")
	w.expect(0, "audit", "verify")
	w.expect(0, "doctor")
}

func TestExitInvalidInput(t *testing.T) {
	w := newWorkspace(t)
	id := w.checkpoint()
	for _, args := range [][]string{
		{"no-such-command"},
		{"checkpoint", "create", "--no-such-flag"},
		{"checkpoint", "create", "--tag", "novalue"},
		{"checkpoint", "verify"},
		{"checkpoint", "delete", id},
		{"init", "--hash", "md5"},
		{"serve", "--tls-cert", "cert.pem"},
	} {
		w.expectError(uerr.ExitInvalidInput, uerr.CodeInvalidInput, args...)
	}
	w.expect(0, "checkpoint", "inspect", id) // delete without --yes kept it

	var stdout, stderr bytes.Buffer
	if code := run(nil, strings.NewReader(""), &stdout, &stderr); code != uerr.ExitInvalidInput || stdout.Len() != 0 || !strings.Contains(stderr.String(), "Commands:") {
		t.Fatalf("no arguments: exit %d, stdout %q, stderr %q", code, &stdout, &stderr)
	}
}

func TestPruneNeedsConfirmation(t *testing.T) {
	w := newWorkspace(t)
	oldest := w.checkpoint()
	w.checkpoint()
	w.expect(0, "policy", "set", "--retain-count", "1")
	w.expectError(uerr.ExitInvalidInput, uerr.CodeInvalidInput, "checkpoint", "prune")
	if rep := w.expect(0, "checkpoint", "prune", "--dry-run"); len(rep["pruned"].([]any)) != 1 {
		t.Fatalf("dry run = %v", rep)
	}
	w.expect(0, "checkpoint", "inspect", oldest) // neither call deleted anything
	w.expect(0, "checkpoint", "prune", "--yes")
	w.expectError(uerr.ExitNotFound, uerr.CodeNotFound, "checkpoint", "inspect", oldest)
}

func TestExitNotFound(t *testing.T) {
	w := newWorkspace(t)
	w.expectError(uerr.ExitNotFound, uerr.CodeNotFound, "checkpoint", "verify", "chk-missing")
	w.expectError(uerr.ExitNotFound, uerr.CodeNotFound, "resource", "remove", "missing")
	w.storage += "-uninitialized"
	w.expectError(uerr.ExitNotFound, uerr.CodeNotFound, "status")
}

func TestExitIntegrity(t *testing.T) {
	w := newWorkspace(t)
	id := w.checkpoint()
	damaged := 0
	err := filepath.WalkDir(filepath.Join(w.storage, "objects"), func(path string, d fs.DirEntry, err error) error {
		if err != nil || d.IsDir() {
			return err
		}
		damaged++
		_ = os.Chmod(path, 0o600)
		return os.WriteFile(path, []byte("damaged"), 0o600)
	})
	if err != nil || damaged == 0 {
		t.Fatalf("damaged %d objects, err=%v", damaged, err)
	}
	w.write("v2")
	w.expect(uerr.ExitIntegrity, "checkpoint", "verify", id)
	w.expect(uerr.ExitIntegrity, "recovery", "execute", id)
	w.assertContent("v2")
}

func TestExitPolicy(t *testing.T) {
	w := newWorkspace(t)
	id := w.checkpoint("--worm-hours", "1")
	w.expectError(uerr.ExitPolicy, uerr.CodeWORMLocked, "checkpoint", "delete", id, "--yes")
	w.expect(0, "policy", "set", "--require-approval", "true")
	w.write("v2")
	w.expectError(uerr.ExitPolicy, uerr.CodeApprovalRequired, "recovery", "execute", id)
	w.assertContent("v2")
	w.expect(0, "recovery", "execute", id, "--approve")
	w.assertContent("v1")
}

func TestExitHealthCheckFailed(t *testing.T) {
	w := newWorkspace(t)
	id := w.checkpoint()
	w.write("v2")
	srv := httptest.NewServer(http.HandlerFunc(func(rw http.ResponseWriter, _ *http.Request) {
		rw.WriteHeader(http.StatusInternalServerError)
	}))
	defer srv.Close()
	w.expectError(uerr.ExitHealthCheckFail, uerr.CodeHealthCheckFailed, "recovery", "execute", id, "--health-http", srv.URL)
	w.assertContent("v2")
}

func TestExitLocked(t *testing.T) {
	w := newWorkspace(t)
	lock, err := config.AcquireLock(config.NewLayout(w.storage))
	if err != nil {
		t.Fatal(err)
	}
	defer lock.Release()
	w.expectError(uerr.ExitLocked, uerr.CodeLocked, "checkpoint", "create")
}

func TestDoctorExitsOneWhenUnhealthy(t *testing.T) {
	w := newWorkspace(t)
	journal := `{"op_id":"op-torn","state":"ATOMIC_SWAPPING"}`
	if err := os.WriteFile(config.NewLayout(w.storage).JournalPath("op-torn"), []byte(journal), 0o600); err != nil {
		t.Fatal(err)
	}
	var stdout, stderr bytes.Buffer
	code := run([]string{"--storage", w.storage, "doctor"}, strings.NewReader(""), &stdout, &stderr)
	if code != uerr.ExitGeneral || !strings.Contains(stdout.String(), "op-torn") {
		t.Fatalf("exit %d, stdout %q, stderr %q", code, &stdout, &stderr)
	}
}
