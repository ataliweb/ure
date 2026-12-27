package config

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"time"

	uerr "github.com/universal-recovery-engine/ure/internal/errors"
	"github.com/universal-recovery-engine/ure/internal/version"
)

const (
	SchemaVersion  = 1
	DefaultStorage = "./.ure"
)

// Symlink policies enforced during scanning and recovery.
const (
	SymlinkDeny     = "deny"
	SymlinkPreserve = "preserve"
)

// Config represents `<storage>/config.json`.
type Config struct {
	SchemaVersion int       `json:"schema_version"`
	Version       string    `json:"version"`
	StorageDir    string    `json:"storage_dir,omitempty"`
	HashAlgo      string    `json:"hash_algo"`
	Cipher        string    `json:"cipher"`
	Compression   string    `json:"compression"`
	RetainCount   int       `json:"retain_count"`
	SymlinkPolicy string    `json:"symlink_policy"`
	PostgresDSN   string    `json:"postgres_dsn,omitempty"`
	KDFSaltHex    string    `json:"kdf_salt_hex,omitempty"`
	KeyCheck      string    `json:"key_check,omitempty"`
	S3            *S3Config `json:"s3,omitempty"`
	CreatedAt     string    `json:"created_at"`
}

// S3Config configures optional S3-compatible CAS storage.
type S3Config struct {
	Endpoint              string `json:"endpoint"`
	Region                string `json:"region"`
	Bucket                string `json:"bucket"`
	Prefix                string `json:"prefix,omitempty"`
	AccessKeyID           string `json:"access_key_id,omitempty"`
	SecretAccessKey       string `json:"secret_access_key,omitempty"`
	SessionToken          string `json:"session_token,omitempty"`
	ForcePathStyle        bool   `json:"force_path_style"`
	ObjectLockMode        string `json:"object_lock_mode,omitempty"`
	ObjectLockRetainHours int    `json:"object_lock_retain_hours,omitempty"`
}

// Layout holds all canonical paths inside a URE storage directory.
type Layout struct {
	Root string
}

func NewLayout(storageDir string) Layout {
	if storageDir == "" {
		if env := os.Getenv("URE_STORAGE"); env != "" {
			storageDir = env
		} else {
			storageDir = DefaultStorage
		}
	}
	abs, err := filepath.Abs(storageDir)
	if err == nil {
		storageDir = abs
	}
	return Layout{Root: filepath.Clean(storageDir)}
}

func (l Layout) ConfigPath() string     { return filepath.Join(l.Root, "config.json") }
func (l Layout) TokenPath() string      { return filepath.Join(l.Root, "api.token") }
func (l Layout) LockPath() string       { return filepath.Join(l.Root, "workspace.lock") }
func (l Layout) MetadataDBPath() string { return filepath.Join(l.Root, "metadata.db") }
func (l Layout) ObjectsDir() string     { return filepath.Join(l.Root, "objects") }
func (l Layout) ManifestsDir() string   { return filepath.Join(l.Root, "manifests") }
func (l Layout) StagingDir() string     { return filepath.Join(l.Root, "staging") }
func (l Layout) JournalDir() string     { return filepath.Join(l.Root, "journal") }
func (l Layout) KeysDir() string        { return filepath.Join(l.Root, "keys") }
func (l Layout) DefaultPrivKey() string { return filepath.Join(l.KeysDir(), "ed25519.key") }
func (l Layout) DefaultPubKey() string  { return filepath.Join(l.KeysDir(), "ed25519.pub") }
func (l Layout) ManifestPath(id string) string {
	return filepath.Join(l.ManifestsDir(), id+".json")
}
func (l Layout) ManifestSigPath(id string) string {
	return filepath.Join(l.ManifestsDir(), id+".sig")
}
func (l Layout) JournalPath(opID string) string {
	return filepath.Join(l.JournalDir(), opID+".json")
}
func (l Layout) OpStagingDir(opID string) string {
	return filepath.Join(l.StagingDir(), opID)
}

func (l Layout) EnsureDirs() error {
	dirs := []string{
		l.Root,
		l.ObjectsDir(),
		l.ManifestsDir(),
		l.StagingDir(),
		l.JournalDir(),
		l.KeysDir(),
	}
	for _, d := range dirs {
		if err := os.MkdirAll(d, 0o700); err != nil {
			return uerr.IO(fmt.Sprintf("create directory %s", d), err)
		}
	}
	return nil
}

func Default() *Config {
	return &Config{
		SchemaVersion: SchemaVersion,
		Version:       version.Version,
		HashAlgo:      "sha256",
		Cipher:        "none",
		Compression:   "zstd",
		RetainCount:   10,
		SymlinkPolicy: SymlinkDeny,
		CreatedAt:     time.Now().UTC().Format(time.RFC3339Nano),
	}
}

func (c *Config) Validate() error {
	switch c.HashAlgo {
	case "sha256", "blake2b-256":
	default:
		return uerr.InvalidInputf("unsupported hash algorithm %q (must be sha256 or blake2b-256)", c.HashAlgo)
	}
	switch c.Cipher {
	case "none", "aes-256-gcm", "xchacha20-poly1305":
	default:
		return uerr.InvalidInputf("unsupported cipher %q (must be none, aes-256-gcm, or xchacha20-poly1305)", c.Cipher)
	}
	switch c.Compression {
	case "zstd", "none":
	default:
		return uerr.InvalidInputf("unsupported compression %q (must be zstd or none)", c.Compression)
	}
	if c.RetainCount < 0 {
		return uerr.InvalidInputf("retain_count must be >= 0, got %d", c.RetainCount)
	}
	if c.SymlinkPolicy == "" {
		c.SymlinkPolicy = SymlinkDeny
	}
	switch c.SymlinkPolicy {
	case SymlinkDeny, SymlinkPreserve:
	default:
		return uerr.InvalidInputf("unsupported symlink_policy %q (must be deny or preserve)", c.SymlinkPolicy)
	}
	return nil
}

// AtomicWriteFile writes data to a sibling temp file, fsyncs, closes, and atomically renames.
// Handles Windows handle-close-before-rename semantics cleanly.
func AtomicWriteFile(path string, data []byte, perm os.FileMode) error {
	dir := filepath.Dir(path)
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return uerr.IO(fmt.Sprintf("mkdir %s", dir), err)
	}
	tmp, err := os.CreateTemp(dir, ".ure-tmp-*")
	if err != nil {
		return uerr.IO(fmt.Sprintf("create temp file in %s", dir), err)
	}
	tmpPath := tmp.Name()
	cleanup := true
	defer func() {
		if cleanup {
			_ = os.Remove(tmpPath)
		}
	}()

	if _, err := tmp.Write(data); err != nil {
		_ = tmp.Close()
		return uerr.IO(fmt.Sprintf("write temp file %s", tmpPath), err)
	}
	if err := tmp.Sync(); err != nil {
		_ = tmp.Close()
		return uerr.IO(fmt.Sprintf("sync temp file %s", tmpPath), err)
	}
	if err := tmp.Close(); err != nil {
		return uerr.IO(fmt.Sprintf("close temp file %s", tmpPath), err)
	}
	if runtime.GOOS != "windows" {
		if err := os.Chmod(tmpPath, perm); err != nil {
			return uerr.IO(fmt.Sprintf("chmod temp file %s", tmpPath), err)
		}
	}
	if err := os.Rename(tmpPath, path); err != nil {
		return uerr.IO(fmt.Sprintf("rename %s -> %s", tmpPath, path), err)
	}
	if runtime.GOOS == "windows" && perm&0o222 == 0 {
		_ = os.Chmod(path, perm)
	}
	cleanup = false
	return nil
}

func Save(layout Layout, cfg *Config) error {
	if err := cfg.Validate(); err != nil {
		return err
	}
	data, err := json.MarshalIndent(cfg, "", "  ")
	if err != nil {
		return uerr.Config("marshal config", err)
	}
	data = append(data, '\n')
	return AtomicWriteFile(layout.ConfigPath(), data, 0o600)
}

func Load(layout Layout) (*Config, error) {
	data, err := os.ReadFile(layout.ConfigPath())
	if err != nil {
		if os.IsNotExist(err) {
			return nil, uerr.NotFoundf("workspace not initialized at %s (run 'ure init')", layout.Root)
		}
		return nil, uerr.IO(fmt.Sprintf("read config %s", layout.ConfigPath()), err)
	}
	var cfg Config
	if err := json.Unmarshal(data, &cfg); err != nil {
		return nil, uerr.Config("parse config.json", err)
	}
	if err := cfg.Validate(); err != nil {
		return nil, err
	}
	// Apply environment overrides without persisting secrets.
	if envDSN := os.Getenv("URE_POSTGRES_DSN"); envDSN != "" {
		cfg.PostgresDSN = envDSN
	}
	if endpoint := os.Getenv("URE_S3_ENDPOINT"); endpoint != "" || os.Getenv("URE_S3_BUCKET") != "" {
		if cfg.S3 == nil {
			cfg.S3 = &S3Config{}
		}
		if endpoint != "" {
			cfg.S3.Endpoint = endpoint
		}
		if v := os.Getenv("URE_S3_REGION"); v != "" {
			cfg.S3.Region = v
		}
		if v := os.Getenv("URE_S3_BUCKET"); v != "" {
			cfg.S3.Bucket = v
		}
		if v := os.Getenv("URE_S3_PREFIX"); v != "" {
			cfg.S3.Prefix = v
		}
		if v := os.Getenv("URE_S3_ACCESS_KEY_ID"); v != "" {
			cfg.S3.AccessKeyID = v
		}
		if v := os.Getenv("URE_S3_SECRET_ACCESS_KEY"); v != "" {
			cfg.S3.SecretAccessKey = v
		}
		if v := os.Getenv("URE_S3_SESSION_TOKEN"); v != "" {
			cfg.S3.SessionToken = v
		}
		if v := os.Getenv("URE_S3_OBJECT_LOCK_MODE"); v != "" {
			cfg.S3.ObjectLockMode = v
		}
	}
	return &cfg, nil
}

// FileLock is an exclusive cross-process lock on `<storage>/workspace.lock`. The operating system
// holds the lock on the open file, so it disappears with its owner: a crash or power loss can never
// leave a stale lock behind. The file itself stays in place; its content names the current holder.
type FileLock struct {
	path string
	file *os.File
}

type lockPayload struct {
	PID       int    `json:"pid"`
	Hostname  string `json:"hostname"`
	CreatedAt string `json:"created_at"`
}

func AcquireLock(layout Layout) (*FileLock, error) {
	return AcquireLockWithTimeout(layout, 0)
}

func AcquireLockWithTimeout(layout Layout, wait time.Duration) (*FileLock, error) {
	path := layout.LockPath()
	f, err := os.OpenFile(path, os.O_CREATE|os.O_RDWR, 0o600)
	if err != nil {
		return nil, uerr.IO(fmt.Sprintf("acquire lock %s", path), err)
	}
	deadline := time.Now().Add(wait)
	for {
		ok, lerr := tryLockFile(f)
		if lerr != nil {
			_ = f.Close()
			return nil, uerr.IO(fmt.Sprintf("acquire lock %s", path), lerr)
		}
		if ok {
			break
		}
		if wait <= 0 || time.Now().After(deadline) {
			_ = f.Close()
			holder, _ := os.ReadFile(path)
			return nil, uerr.Locked(fmt.Sprintf("workspace lock held at %s (%s)", path, holder), nil)
		}
		time.Sleep(15 * time.Millisecond)
	}
	host, _ := os.Hostname()
	payload, _ := json.Marshal(lockPayload{
		PID:       os.Getpid(),
		Hostname:  host,
		CreatedAt: time.Now().UTC().Format(time.RFC3339Nano),
	})
	// The payload is informational only; the lock is already held.
	if f.Truncate(0) == nil {
		_, _ = f.WriteAt(payload, 0)
	}
	return &FileLock{path: path, file: f}, nil
}

func (l *FileLock) Release() error {
	if l == nil || l.file == nil {
		return nil
	}
	f := l.file
	l.file = nil
	_ = f.Truncate(0)
	if err := f.Close(); err != nil { // closing releases the OS lock
		return uerr.IO(fmt.Sprintf("release lock %s", l.path), err)
	}
	return nil
}
