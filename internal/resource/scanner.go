package resource

import (
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"sort"
	"strings"

	uerr "github.com/universal-recovery-engine/ure/internal/errors"
	"github.com/universal-recovery-engine/ure/internal/meta"
)

// ScannedFile describes a single file or symlink discovered inside a resource root.
type ScannedFile struct {
	RelPath       string // Canonical forward-slash path relative to root
	AbsPath       string // Absolute path on disk
	Size          int64
	Mode          fs.FileMode
	ModTimeNano   int64
	IsSymlink     bool
	SymlinkTarget string
}

// ValidateResource checks descriptor fields before registration.
func ValidateResource(r *meta.Resource) error {
	r.ID = strings.TrimSpace(r.ID)
	if r.ID == "" {
		return uerr.InvalidInput("resource id is required")
	}
	if strings.ContainsAny(r.ID, "/\\:\x00 ") {
		return uerr.InvalidInputf("resource id %q contains invalid characters", r.ID)
	}
	switch r.Kind {
	case "file", "directory", "sqlite", "postgres", "custom":
	default:
		return uerr.InvalidInputf("unsupported resource kind %q (must be file, directory, sqlite, postgres, or custom)", r.Kind)
	}
	if r.Kind == "postgres" {
		if r.DSN == "" && r.Path == "" {
			return uerr.InvalidInput("postgres resource requires --dsn or --path")
		}
		if r.Path == "" {
			r.Path = r.ID + ".pgdump.json"
		}
		return nil
	}
	if r.Path == "" {
		return uerr.InvalidInput("resource path is required")
	}
	abs, err := filepath.Abs(r.Path)
	if err != nil {
		return uerr.InvalidInputf("invalid path %q: %v", r.Path, err)
	}
	r.Path = filepath.Clean(abs)
	return nil
}

// ScanResource enumerates files under r in deterministic sorted RelPath order.
// Enforces symlink escape detection and exclude globs.
func ScanResource(r meta.Resource, symlinkPolicy string) (rootDir string, files []ScannedFile, err error) {
	if symlinkPolicy == "" {
		symlinkPolicy = "deny"
	}
	switch r.Kind {
	case "file", "custom":
		info, lerr := os.Lstat(r.Path)
		if lerr != nil {
			return "", nil, uerr.NotFoundf("stat resource %s (%s): %v", r.ID, r.Path, lerr)
		}
		if info.Mode()&os.ModeSymlink != 0 {
			return "", nil, uerr.Policy("resource root file cannot be a symlink under policy: " + r.Path)
		}
		if info.IsDir() {
			return "", nil, uerr.InvalidInputf("resource %s has kind=%s but path %s is a directory", r.ID, r.Kind, r.Path)
		}
		rel, nerr := NormalizeRelPath(filepath.Base(r.Path))
		if nerr != nil {
			return "", nil, nerr
		}
		return filepath.Dir(r.Path), []ScannedFile{{
			RelPath:     rel,
			AbsPath:     r.Path,
			Size:        info.Size(),
			Mode:        info.Mode().Perm(),
			ModTimeNano: info.ModTime().UTC().UnixNano(),
		}}, nil

	case "directory":
		canonRoot, cerr := CanonicalizeRoot(r.Path)
		if cerr != nil {
			return "", nil, cerr
		}
		info, serr := os.Stat(canonRoot)
		if serr != nil {
			return "", nil, uerr.NotFoundf("stat directory resource %s (%s): %v", r.ID, canonRoot, serr)
		}
		if !info.IsDir() {
			return "", nil, uerr.InvalidInputf("resource %s has kind=directory but %s is not a directory", r.ID, canonRoot)
		}
		var out []ScannedFile
		werr := filepath.WalkDir(canonRoot, func(p string, d fs.DirEntry, err error) error {
			if err != nil {
				return err
			}
			if p == canonRoot {
				return nil
			}
			relOS, rerr := filepath.Rel(canonRoot, p)
			if rerr != nil {
				return rerr
			}
			rel, nerr := NormalizeRelPath(filepath.ToSlash(relOS))
			if nerr != nil {
				return nerr
			}
			if MatchAnyGlob(rel, r.Excludes) {
				if d.IsDir() {
					return filepath.SkipDir
				}
				return nil
			}
			linfo, lerr := os.Lstat(p)
			if lerr != nil {
				return lerr
			}
			if linfo.Mode()&os.ModeSymlink != 0 {
				target, terr := os.Readlink(p)
				if terr != nil {
					return uerr.IO("read symlink "+p, terr)
				}
				// Always verify whether symlink escapes root (even if resolved).
				if verr := ValidateSymlinkTarget(canonRoot, rel, target); verr != nil {
					return verr
				}
				if symlinkPolicy == "deny" {
					return uerr.Policy(fmt.Sprintf("symlink %q rejected under symlink_policy=deny", rel))
				}
				// Preserve confined relative symlink.
				out = append(out, ScannedFile{
					RelPath:       rel,
					AbsPath:       p,
					Mode:          linfo.Mode().Perm(),
					ModTimeNano:   linfo.ModTime().UTC().UnixNano(),
					IsSymlink:     true,
					SymlinkTarget: filepath.ToSlash(target),
				})
				return nil
			}
			if d.IsDir() {
				return nil
			}
			if !linfo.Mode().IsRegular() {
				return nil
			}
			out = append(out, ScannedFile{
				RelPath:     rel,
				AbsPath:     p,
				Size:        linfo.Size(),
				Mode:        linfo.Mode().Perm(),
				ModTimeNano: linfo.ModTime().UTC().UnixNano(),
			})
			return nil
		})
		if werr != nil {
			return "", nil, werr
		}
		sort.Slice(out, func(i, j int) bool { return out[i].RelPath < out[j].RelPath })
		return canonRoot, out, nil

	default:
		return "", nil, uerr.InvalidInputf("ScanResource called for database kind %q", r.Kind)
	}
}
