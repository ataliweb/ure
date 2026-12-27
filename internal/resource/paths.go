package resource

import (
	"path"
	"path/filepath"
	"runtime"
	"strings"

	uerr "github.com/universal-recovery-engine/ure/internal/errors"
)

// NormalizeRelPath converts a relative path to canonical POSIX forward-slash form
// and rejects path traversal (`..`), absolute paths, drive letters, and NUL bytes.
func NormalizeRelPath(rel string) (string, error) {
	if rel == "" {
		return "", uerr.InvalidInput("empty relative path")
	}
	if strings.ContainsRune(rel, '\x00') {
		return "", uerr.InvalidInput("path contains NUL byte")
	}
	// Reject Windows drive prefixes like "C:" or UNC paths.
	if len(rel) >= 2 && rel[1] == ':' && ((rel[0] >= 'a' && rel[0] <= 'z') || (rel[0] >= 'A' && rel[0] <= 'Z')) {
		return "", uerr.Policy("absolute Windows drive path rejected: " + rel)
	}
	if strings.HasPrefix(rel, "/") || strings.HasPrefix(rel, "\\") {
		return "", uerr.Policy("absolute path rejected in manifest: " + rel)
	}
	replaced := strings.ReplaceAll(rel, "\\", "/")
	parts := strings.Split(replaced, "/")
	for _, p := range parts {
		if p == ".." {
			return "", uerr.Policy("path traversal ('..') rejected: " + rel)
		}
	}
	cleaned := path.Clean(replaced)
	if cleaned == "." || cleaned == "" || cleaned == ".." || strings.HasPrefix(cleaned, "../") || strings.HasPrefix(cleaned, "/") {
		return "", uerr.Policy("invalid normalized relative path: " + rel)
	}
	return cleaned, nil
}

// CanonicalizeRoot resolves root to a clean absolute path and resolves symlinks on the root itself when it exists.
func CanonicalizeRoot(root string) (string, error) {
	if root == "" {
		return "", uerr.InvalidInput("empty resource root path")
	}
	if strings.ContainsRune(root, '\x00') {
		return "", uerr.InvalidInput("root path contains NUL byte")
	}
	abs, err := filepath.Abs(root)
	if err != nil {
		return "", uerr.IO("resolve absolute path "+root, err)
	}
	abs = filepath.Clean(abs)
	if resolved, err := filepath.EvalSymlinks(abs); err == nil {
		return filepath.Clean(resolved), nil
	}
	return abs, nil
}

// IsWithinRoot reports whether target is equal to or strictly inside root.
func IsWithinRoot(root, target string) bool {
	rootClean := filepath.Clean(root)
	targetClean := filepath.Clean(target)
	if runtime.GOOS == "windows" {
		rootClean = strings.ToLower(rootClean)
		targetClean = strings.ToLower(targetClean)
	}
	rel, err := filepath.Rel(rootClean, targetClean)
	if err != nil {
		return false
	}
	if rel == "." {
		return true
	}
	if rel == ".." || strings.HasPrefix(rel, ".."+string(filepath.Separator)) {
		return false
	}
	return !filepath.IsAbs(rel)
}

// ResolveConfined resolves rel under root, validates no path traversal occurs,
// and checks existing symlinks along the path against escaping root.
func ResolveConfined(root, rel, symlinkPolicy string) (string, error) {
	norm, err := NormalizeRelPath(rel)
	if err != nil {
		return "", err
	}
	canonRoot, err := CanonicalizeRoot(root)
	if err != nil {
		return "", err
	}
	joined := filepath.Join(canonRoot, filepath.FromSlash(norm))
	if !IsWithinRoot(canonRoot, joined) {
		return "", uerr.Policy("path escapes resource root: " + rel)
	}

	// Walk up existing prefixes to verify no intermediate directory symlink escapes root.
	check := joined
	for {
		resolved, err := filepath.EvalSymlinks(check)
		if err == nil {
			if !IsWithinRoot(canonRoot, resolved) {
				return "", uerr.Policy("symlink escapes resource root: " + rel)
			}
			break
		}
		parent := filepath.Dir(check)
		if parent == check || !IsWithinRoot(canonRoot, parent) {
			break
		}
		check = parent
	}
	return joined, nil
}

// ValidateSymlinkTarget ensures a relative symlink stored inside relPath stays confined under root.
func ValidateSymlinkTarget(root, relPath, linkTarget string) error {
	if linkTarget == "" {
		return uerr.Policy("empty symlink target")
	}
	if filepath.IsAbs(linkTarget) || strings.HasPrefix(linkTarget, "/") || strings.HasPrefix(linkTarget, "\\") {
		return uerr.Policy("absolute symlink target rejected: " + linkTarget)
	}
	if len(linkTarget) >= 2 && linkTarget[1] == ':' {
		return uerr.Policy("drive-letter symlink target rejected: " + linkTarget)
	}
	normRel, err := NormalizeRelPath(relPath)
	if err != nil {
		return err
	}
	canonRoot, err := CanonicalizeRoot(root)
	if err != nil {
		return err
	}
	linkAbs := filepath.Join(canonRoot, filepath.FromSlash(normRel))
	dest := filepath.Clean(filepath.Join(filepath.Dir(linkAbs), filepath.FromSlash(linkTarget)))
	if !IsWithinRoot(canonRoot, dest) {
		return uerr.Policy("symlink target escapes resource root: " + linkTarget)
	}
	return nil
}

// MatchGlob matches a canonical forward-slash relative path against a glob pattern
// supporting `*`, `?`, and `**` (globstar across directories).
func MatchGlob(rel, pattern string) bool {
	rel = strings.ReplaceAll(rel, "\\", "/")
	pattern = strings.ReplaceAll(pattern, "\\", "/")
	if runtime.GOOS == "windows" {
		rel = strings.ToLower(rel)
		pattern = strings.ToLower(pattern)
	}
	return matchGlobSegs(strings.Split(rel, "/"), strings.Split(pattern, "/"))
}

func matchGlobSegs(pathSegs, patSegs []string) bool {
	if len(patSegs) == 0 {
		return len(pathSegs) == 0
	}
	if patSegs[0] == "**" {
		// Match zero or more segments.
		if matchGlobSegs(pathSegs, patSegs[1:]) {
			return true
		}
		if len(pathSegs) > 0 {
			return matchGlobSegs(pathSegs[1:], patSegs)
		}
		return false
	}
	if len(pathSegs) == 0 {
		return false
	}
	matched, err := path.Match(patSegs[0], pathSegs[0])
	if err != nil || !matched {
		return false
	}
	return matchGlobSegs(pathSegs[1:], patSegs[1:])
}

// MatchAnyGlob checks whether rel matches any of the supplied patterns.
// Also matches patterns without slashes against the base filename.
func MatchAnyGlob(rel string, patterns []string) bool {
	base := path.Base(strings.ReplaceAll(rel, "\\", "/"))
	for _, pat := range patterns {
		pat = strings.TrimSpace(pat)
		if pat == "" {
			continue
		}
		if MatchGlob(rel, pat) {
			return true
		}
		if !strings.Contains(pat, "/") && !strings.Contains(pat, "\\") {
			if MatchGlob(base, pat) {
				return true
			}
		}
	}
	return false
}
