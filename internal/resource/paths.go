package resource

import (
	"errors"
	"io/fs"
	"os"
	"path"
	"path/filepath"
	"runtime"
	"strings"
	"syscall"

	uerr "github.com/universal-recovery-engine/ure/internal/errors"
)

// NormalizeRelPath converts a relative path to canonical forward-slash form and rejects path traversal
// (`..`), absolute paths, drive letters, NUL bytes, and on Windows every name the system would
// silently turn into something else. Outside Windows a backslash is an ordinary file name character.
func NormalizeRelPath(rel string) (string, error) {
	return normalizeRelPath(rel, runtime.GOOS == "windows")
}

func normalizeRelPath(rel string, windows bool) (string, error) {
	if rel == "" {
		return "", uerr.InvalidInput("empty relative path")
	}
	if strings.ContainsRune(rel, '\x00') {
		return "", uerr.InvalidInput("path contains NUL byte")
	}
	slashed := strings.ReplaceAll(rel, "\\", "/")
	for _, p := range strings.Split(slashed, "/") {
		if p == ".." {
			return "", uerr.Policy("path traversal ('..') rejected: " + rel)
		}
	}
	isLetter := rel[0] >= 'a' && rel[0] <= 'z' || rel[0] >= 'A' && rel[0] <= 'Z'
	if len(slashed) >= 3 && isLetter && slashed[1:3] == ":/" {
		return "", uerr.Policy("absolute Windows drive path rejected: " + rel)
	}
	if strings.HasPrefix(rel, "/") || (windows && strings.HasPrefix(rel, "\\")) {
		return "", uerr.Policy("absolute path rejected in manifest: " + rel)
	}
	if !windows {
		slashed = rel
	}
	cleaned := path.Clean(slashed)
	if cleaned == "." || cleaned == "" {
		return "", uerr.Policy("invalid normalized relative path: " + rel)
	}
	if windows {
		for _, p := range strings.Split(cleaned, "/") {
			if why := windowsNameProblem(p); why != "" {
				return "", uerr.Policy("file name cannot be stored on Windows (" + why + "): " + rel)
			}
		}
	}
	return cleaned, nil
}

func windowsNameProblem(name string) string {
	if strings.Contains(name, ":") {
		return "contains a colon"
	}
	if strings.HasSuffix(name, ".") || strings.HasSuffix(name, " ") {
		return "ends with a dot or space"
	}
	stem, _, _ := strings.Cut(name, ".")
	stem = strings.ToUpper(strings.TrimRight(stem, " "))
	switch stem {
	case "CON", "PRN", "AUX", "NUL", "CONIN$", "CONOUT$":
		return "reserved device name"
	}
	if len(stem) == 4 && (strings.HasPrefix(stem, "COM") || strings.HasPrefix(stem, "LPT")) && stem[3] >= '1' && stem[3] <= '9' {
		return "reserved device name"
	}
	return ""
}

// IsLink reports whether mode belongs to a symlink or, on Windows, to a junction or another reparse
// point that redirects elsewhere.
func IsLink(mode fs.FileMode) bool {
	return mode&os.ModeSymlink != 0 || (runtime.GOOS == "windows" && mode&os.ModeIrregular != 0)
}

func isMissing(err error) bool {
	return errors.Is(err, fs.ErrNotExist) || errors.Is(err, syscall.ENOTDIR)
}

// RelInside returns the path of p relative to root when p is root itself (".") or lies inside it.
// It compares directory identity, so links, short names and letter case cannot hide the relation.
func RelInside(root, p string) (string, bool) {
	rootInfo, err := os.Stat(root)
	if err != nil {
		return "", false
	}
	p, err = filepath.Abs(p)
	if err != nil {
		return "", false
	}
	rel := "."
	for {
		if info, err := os.Stat(p); err == nil && os.SameFile(rootInfo, info) {
			return filepath.ToSlash(rel), true
		}
		parent := filepath.Dir(p)
		if parent == p {
			return "", false
		}
		rel = filepath.Join(filepath.Base(p), rel)
		p = parent
	}
}

// SamePath compares two cleaned paths the way the platform's default file system does.
func SamePath(a, b string) bool {
	if runtime.GOOS == "windows" || runtime.GOOS == "darwin" {
		return strings.EqualFold(filepath.Clean(a), filepath.Clean(b))
	}
	return filepath.Clean(a) == filepath.Clean(b)
}

// CanonicalizeRoot resolves root to a clean absolute path with every symlink resolved. When the end of
// the path does not exist, the part that does is resolved.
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
	rest := ""
	for dir := abs; ; {
		resolved, err := filepath.EvalSymlinks(dir)
		if err == nil {
			return filepath.Join(resolved, rest), nil
		}
		if _, lerr := os.Lstat(dir); lerr == nil || !isMissing(err) {
			return "", uerr.IO("resolve path "+dir, err) // a dangling link or an unreadable parent
		}
		parent := filepath.Dir(dir)
		if parent == dir {
			return abs, nil
		}
		rest = filepath.Join(filepath.Base(dir), rest)
		dir = parent
	}
}

// LiveRoot returns the root of a registered directory. It refuses a root that has been replaced by a
// link since registration, because everything below would then be read from and written to elsewhere.
func LiveRoot(path string) (string, error) {
	if info, err := os.Lstat(path); err == nil && IsLink(info.Mode()) {
		return "", uerr.Policy("resource root is a link: " + path + " (register the directory it points to)")
	}
	canon, err := CanonicalizeRoot(path)
	if err != nil {
		return "", err
	}
	if !SamePath(canon, path) {
		return "", uerr.Policy("resource root " + path + " now leads to " + canon + "; register it again if that is intended")
	}
	return canon, nil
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

// ResolveConfined resolves rel under root and refuses traversal and every link on the way that leaves
// root. With symlink policy "deny" any link on the way is refused.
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
	cur := canonRoot
	for _, part := range strings.Split(norm, "/") {
		cur = filepath.Join(cur, part)
		info, err := os.Lstat(cur)
		if isMissing(err) {
			break
		}
		if err != nil {
			return "", uerr.IO("inspect "+cur, err)
		}
		if !IsLink(info.Mode()) {
			continue
		}
		resolved, err := filepath.EvalSymlinks(cur)
		if info.Mode()&os.ModeSymlink == 0 || err != nil || !IsWithinRoot(canonRoot, resolved) {
			return "", uerr.Policy("symlink escapes resource root: " + rel)
		}
		if symlinkPolicy != "preserve" {
			return "", uerr.Policy("symlink on the path rejected under symlink_policy=deny: " + rel)
		}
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
