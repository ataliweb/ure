package resource

import (
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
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

var resourceID = regexp.MustCompile(`^[^/\\:\x00-\x20<>"|?*]+$`)

// ValidResourceID reports whether id is safe to use as a file name.
func ValidResourceID(id string) bool {
	return resourceID.MatchString(id) && strings.Trim(id, ".") != ""
}

// ValidateResource checks and canonicalizes a descriptor before registration. storageDir is the URE
// workspace, which must never protect or overwrite itself.
func ValidateResource(r *meta.Resource, storageDir string) error {
	r.ID = strings.TrimSpace(r.ID)
	if r.ID == "" {
		return uerr.InvalidInput("resource id is required")
	}
	if !ValidResourceID(r.ID) {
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
	// Links are resolved now, so that replacing a directory by a link later is noticed.
	if r.Kind == "file" || r.Kind == "custom" {
		parent, err := CanonicalizeRoot(filepath.Dir(abs))
		if err != nil {
			return err
		}
		r.Path = filepath.Join(parent, filepath.Base(abs))
	} else if r.Path, err = CanonicalizeRoot(abs); err != nil {
		return err
	}
	if _, err := LiveTarget(*r); err != nil {
		return err
	}
	if _, inside := RelInside(storageDir, r.Path); inside {
		return uerr.InvalidInputf("%s is part of the URE storage directory and cannot be protected by it", r.Path)
	}
	return nil
}

// LiveTarget returns where the files of a registered resource live: the root of a directory, or the
// path of a single file or database. It refuses a location that now leads elsewhere through a link.
func LiveTarget(r meta.Resource) (string, error) {
	switch r.Kind {
	case "postgres":
		return r.Path, nil
	case "directory":
		return LiveRoot(r.Path)
	}
	parent, err := LiveRoot(filepath.Dir(r.Path))
	if err != nil {
		return "", err
	}
	return filepath.Join(parent, filepath.Base(r.Path)), nil
}

// SymlinkAny lists every symlink as it is, without confinement checks. It is for inspecting and
// cleaning up live state that untrusted code may have changed, never for reading through the link,
// and it is not a valid workspace symlink_policy.
const SymlinkAny = "any"

// ScanResource enumerates files under r in deterministic sorted RelPath order.
// Enforces symlink escape detection and exclude globs. storageDir, the URE workspace, is always skipped:
// it holds keys and tokens, and a recovery must not overwrite it.
func ScanResource(r meta.Resource, symlinkPolicy, storageDir string) (rootDir string, files []ScannedFile, err error) {
	if symlinkPolicy == "" {
		symlinkPolicy = "deny"
	}
	switch r.Kind {
	case "file", "custom":
		info, lerr := os.Lstat(r.Path)
		if lerr != nil {
			return "", nil, uerr.NotFoundf("stat resource %s (%s): %v", r.ID, r.Path, lerr)
		}
		if symlinkPolicy == SymlinkAny && info.IsDir() {
			return filepath.Dir(r.Path), nil, nil
		}
		if symlinkPolicy == SymlinkAny && IsLink(info.Mode()) {
			target, _ := os.Readlink(r.Path)
			return filepath.Dir(r.Path), []ScannedFile{{
				RelPath:       filepath.Base(r.Path),
				AbsPath:       r.Path,
				IsSymlink:     true,
				SymlinkTarget: filepath.ToSlash(target),
			}}, nil
		}
		if IsLink(info.Mode()) {
			return "", nil, uerr.Policy("resource root file cannot be a symlink under policy: " + r.Path)
		}
		if info.IsDir() {
			return "", nil, uerr.InvalidInputf("resource %s has kind=%s but path %s is a directory", r.ID, r.Kind, r.Path)
		}
		if !info.Mode().IsRegular() {
			return "", nil, uerr.InvalidInputf("resource %s: %s is not a regular file", r.ID, r.Path)
		}
		if _, inside := RelInside(storageDir, r.Path); inside {
			return "", nil, uerr.Policy("resource " + r.ID + " lies inside the URE storage directory")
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
		canonRoot, cerr := LiveRoot(r.Path)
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
		if _, inside := RelInside(storageDir, canonRoot); inside {
			return "", nil, uerr.Policy("resource " + r.ID + " lies inside the URE storage directory")
		}
		storageRel, _ := RelInside(canonRoot, storageDir)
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
			slashed := filepath.ToSlash(relOS)
			if d.IsDir() && storageRel != "" && SamePath(slashed, storageRel) {
				return filepath.SkipDir
			}
			// Excludes come first, so that a file which cannot be stored can be left out.
			if MatchAnyGlob(slashed, r.Excludes) {
				if d.IsDir() {
					return filepath.SkipDir
				}
				return nil
			}
			rel, nerr := NormalizeRelPath(slashed)
			if nerr != nil {
				return nerr
			}
			linfo, lerr := os.Lstat(p)
			if lerr != nil {
				return lerr
			}
			if IsLink(linfo.Mode()) {
				target, terr := os.Readlink(p)
				if terr != nil && symlinkPolicy != SymlinkAny {
					return uerr.IO("read symlink "+p, terr)
				}
				// Always verify whether symlink escapes root (even if resolved).
				if verr := ValidateSymlinkTarget(canonRoot, rel, target); verr != nil && symlinkPolicy != SymlinkAny {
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
