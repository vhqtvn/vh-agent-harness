// Package safewrite owns final-component write-mode safety for live
// target-repository file operations (Overwrite, Seed, Append, the no-follow
// regular-file inspection LstatRegularNoFollow, and the regular-file descriptor
// read ReadRegularNoFollow) and runtime-confined staging writes
// (WriteUnderRoot).
//
// Scope of guarantee:
//   - Overwrite, Seed, Append, LstatRegularNoFollow, and ReadRegularNoFollow
//     provide final-component protection only. Ancestor-directory substitution,
//     hard-link aliases, and concurrent regular-file writes remain outside their
//     guarantee.
//   - WriteUnderRoot enforces runtime root confinement (filepath.IsLocal,
//     cleaned-root prefix verification, no-follow parent directory creation
//     under the root, and no-follow Overwrite at the leaf) so staging writes
//     are compliant safewrite calls rather than static-pin exceptions.
//
// Enforcement companion: TestSafewriteStaticPin in safewrite_test.go runs a
// type-checked go/types scan over the nine apply-path files (plus whole-package
// function-value checks across internal/cli, internal/substrate,
// internal/lineage, and internal/proposals, and repo-wide helper-caller
// verification; non-transitive and limited to the scan set).
package safewrite

import (
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
)

// ErrNonRegular marks a refusal because the target entry is not a regular file
// (e.g. a symbolic link, directory, named pipe, socket, or device).
var ErrNonRegular = errors.New("non-regular entry")

// ErrUnsupported marks a fail-closed refusal on a platform where no-follow
// descriptor semantics are not implemented.
var ErrUnsupported = errors.New("no-follow file operation unsupported on this platform")

const defaultRemedy = "remove or move the entry aside by hand, then re-run the command"

// NonRegularError is the typed refusal returned when a destination (or an
// ancestor checked by ValidateStandingPath) is not the expected regular file
// or directory. Callers inspect Path, Kind, and Remedy to preserve their own
// diagnostic policy.
type NonRegularError struct {
	Path   string
	Kind   string
	Remedy string
	Err    error
}

func (e *NonRegularError) Error() string {
	kind := e.Kind
	if kind == "" {
		kind = "a non-regular entry"
	}
	remedy := e.Remedy
	if remedy == "" {
		remedy = defaultRemedy
	}
	return fmt.Sprintf("%s is %s, not a regular file; nothing was written there (%s)", e.Path, kind, remedy)
}

func (e *NonRegularError) Unwrap() error {
	if e.Err != nil {
		return e.Err
	}
	return ErrNonRegular
}

// Is reports whether target matches ErrNonRegular or the wrapped error.
func (e *NonRegularError) Is(target error) bool {
	return target == ErrNonRegular || (e.Err != nil && errors.Is(e.Err, target))
}

// EntryKind classifies a non-regular os.FileInfo into the human-readable kind
// string used across update, doctor, and accept-platform diagnostics.
func EntryKind(info os.FileInfo) string {
	if info == nil {
		return "an entry that could not be inspected"
	}
	m := info.Mode()
	switch {
	case m.IsRegular():
		return "a regular file"
	case m&os.ModeSymlink != 0:
		return "a symbolic link"
	case info.IsDir():
		return "a directory"
	case m&os.ModeNamedPipe != 0:
		return "a named pipe"
	case m&os.ModeSocket != 0:
		return "a socket"
	case m&os.ModeDevice != 0, m&os.ModeCharDevice != 0:
		return "a device"
	default:
		return "a non-regular entry"
	}
}

var (
	overwriteBeforeOpen func(path string)
	overwriteAfterOpen  func(path string, err error)
)

// SetOverwriteTestHooks installs optional test-only callbacks invoked inside
// Overwrite immediately before and after the underlying no-follow overwrite. It
// returns a restore function suitable for t.Cleanup. Production code never
// calls it.
func SetOverwriteTestHooks(before func(path string), after func(path string, err error)) func() {
	prevBefore, prevAfter := overwriteBeforeOpen, overwriteAfterOpen
	overwriteBeforeOpen, overwriteAfterOpen = before, after
	return func() {
		overwriteBeforeOpen, overwriteAfterOpen = prevBefore, prevAfter
	}
}

// Overwrite writes data to path without following a symbolic link at the final
// component. It opens non-blocking WITHOUT O_TRUNC, validates via Fstat that
// the open descriptor is a regular file, then truncates and writes data. For an
// existing regular file this preserves the inode, mode, and owner.
func Overwrite(path string, data []byte, perm os.FileMode) error {
	if overwriteBeforeOpen != nil {
		overwriteBeforeOpen(path)
	}
	err := overwriteImpl(path, data, perm)
	if overwriteAfterOpen != nil {
		overwriteAfterOpen(path, err)
	}
	return err
}

var (
	seedBeforeOpen func(path string)
	seedAfterOpen  func(path string, created bool, err error)
)

// SetSeedTestHooks installs optional test-only callbacks invoked inside Seed
// immediately before and after the underlying exclusive-create open. It returns
// a restore function suitable for t.Cleanup. Production code never calls it.
func SetSeedTestHooks(before func(path string), after func(path string, created bool, err error)) func() {
	prevBefore, prevAfter := seedBeforeOpen, seedAfterOpen
	seedBeforeOpen, seedAfterOpen = before, after
	return func() {
		seedBeforeOpen, seedAfterOpen = prevBefore, prevAfter
	}
}

// Seed creates path exclusively (O_CREAT|O_EXCL, no-follow). If any entry
// already exists at path (regular file, symlink, dangling symlink, directory,
// FIFO, etc.), it is left untouched and Seed returns (false, nil).
func Seed(path string, data []byte, perm os.FileMode) (created bool, err error) {
	if seedBeforeOpen != nil {
		seedBeforeOpen(path)
	}
	created, err = seedImpl(path, data, perm)
	if seedAfterOpen != nil {
		seedAfterOpen(path, created, err)
	}
	return created, err
}

var (
	appendBeforeOpen func(path string)
	appendAfterOpen  func(path string, written int, err error)
)

// SetAppendTestHooks installs optional test-only callbacks invoked inside Append
// immediately before and after the underlying no-follow append (when records is
// non-empty). It returns a restore function suitable for t.Cleanup. Production
// code never calls it.
func SetAppendTestHooks(before func(path string), after func(path string, written int, err error)) func() {
	prevBefore, prevAfter := appendBeforeOpen, appendAfterOpen
	appendBeforeOpen, appendAfterOpen = before, after
	return func() {
		appendBeforeOpen, appendAfterOpen = prevBefore, prevAfter
	}
}

// Append opens path with O_NOFOLLOW|O_APPEND|O_WRONLY|O_CREAT|O_NONBLOCK,
// validates via Fstat that the descriptor is a regular file, and performs one
// os.File.Write per record. On a write error (including io.ErrShortWrite from
// os.File.Write) it stops immediately without truncating or retrying, closes
// the descriptor, and returns the count of completed records before the error.
// Descriptor Close errors are propagated rather than discarded. An empty
// records slice is a no-op returning (0, nil).
func Append(path string, perm os.FileMode, records ...[]byte) (written int, err error) {
	if len(records) == 0 {
		return 0, nil
	}
	if appendBeforeOpen != nil {
		appendBeforeOpen(path)
	}
	written, err = appendImpl(path, perm, records...)
	if appendAfterOpen != nil {
		appendAfterOpen(path, written, err)
	}
	return written, err
}

var (
	readRegularBeforeOpen func(path string)
	readRegularAfterOpen  func(path string, err error)
)

// SetReadRegularTestHook installs an optional test-only callback invoked inside
// ReadRegularNoFollow immediately before opening path. It returns a restore
// function suitable for t.Cleanup. Production code never calls it.
func SetReadRegularTestHook(before func(path string)) func() {
	prev := readRegularBeforeOpen
	readRegularBeforeOpen = before
	return func() {
		readRegularBeforeOpen = prev
	}
}

// SetReadRegularTestHooks installs optional test-only callbacks invoked inside
// ReadRegularNoFollow immediately before and after opening and reading path. It
// returns a restore function suitable for t.Cleanup. Production code never
// calls it.
func SetReadRegularTestHooks(before func(path string), after func(path string, err error)) func() {
	prevBefore, prevAfter := readRegularBeforeOpen, readRegularAfterOpen
	readRegularBeforeOpen, readRegularAfterOpen = before, after
	return func() {
		readRegularBeforeOpen, readRegularAfterOpen = prevBefore, prevAfter
	}
}

// EntryState classifies the result of LstatRegularNoFollow on a path.
type EntryState int

const (
	// EntryUnknown is returned alongside a non-nil error that prevented
	// classification (such as ENOTDIR, EACCES, or ErrUnsupported on unlisted
	// platforms).
	EntryUnknown EntryState = iota
	// EntryAbsent reports that nothing exists at path (fs.ErrNotExist).
	EntryAbsent
	// EntryRegular reports that path is a regular file (never following symlinks).
	EntryRegular
	// EntryNonRegular reports that path exists and is not a regular file
	// (symbolic link — live or dangling — directory, named pipe, socket, or
	// device). Returned with a typed *NonRegularError carrying Path, Kind, and
	// Remedy.
	EntryNonRegular
)

// LstatRegularNoFollow inspects path without following a symbolic link and
// without opening the entry, classifying it as EntryAbsent, EntryRegular,
// EntryNonRegular, or EntryUnknown (on Lstat error or unlisted platform).
//   - Absent (fs.ErrNotExist): returns (EntryAbsent, "absent", nil).
//   - Regular file: returns (EntryRegular, "a regular file", nil).
//   - Non-regular entry (symlink — live or dangling — directory, named pipe,
//     socket, device, etc.): returns (EntryNonRegular, kind, *NonRegularError)
//     where errors.Is(err, ErrNonRegular) is true.
//   - Other Lstat errors or unlisted platforms (ErrUnsupported): returns
//     (EntryUnknown, "", err).
func LstatRegularNoFollow(path string) (EntryState, string, error) {
	return lstatRegularNoFollowImpl(path)
}

// ReadRegularNoFollow opens path read-only with O_NOFOLLOW|O_NONBLOCK,
// validates via Fstat that the descriptor is a regular file, and returns its
// contents. Used by W17 (update --prune-orphans), W02 planning and armed-merge
// live reads, W06 post-preflight lineage reads, and live-entry readers in place
// of plain os.ReadFile.
func ReadRegularNoFollow(path string) ([]byte, error) {
	if readRegularBeforeOpen != nil {
		readRegularBeforeOpen(path)
	}
	data, err := readRegularNoFollowImpl(path)
	if readRegularAfterOpen != nil {
		readRegularAfterOpen(path, err)
	}
	return data, err
}

// WriteUnderRoot writes data to rel strictly beneath root using runtime-enforced
// confinement and this package's no-follow mechanics. It requires root to be
// non-empty and rel to satisfy filepath.IsLocal (rejecting empty, ".",
// absolute paths, "..", and any escaping traversal), joins rel under root,
// verifies that the cleaned destination remains strictly beneath the cleaned
// root, creates missing parent directories under root component-by-component
// without following any symbolic link, and writes the leaf via Overwrite
// (O_NOFOLLOW|O_NONBLOCK + Fstat regular-file validation before truncate/write;
// fails closed with ErrUnsupported on unlisted platforms).
func WriteUnderRoot(root, rel string, data []byte, perm os.FileMode) error {
	cleanRoot, cleanRel, dst, err := resolveConfinedPath(root, rel)
	if err != nil {
		return err
	}
	return writeUnderRootImpl(cleanRoot, cleanRel, dst, data, perm)
}

func resolveConfinedPath(root, rel string) (cleanRoot, cleanRel, dst string, err error) {
	if root == "" {
		return "", "", "", fmt.Errorf("safewrite: empty root path")
	}
	if rel == "" || strings.HasSuffix(rel, "/") || strings.HasSuffix(rel, string(filepath.Separator)) || !filepath.IsLocal(rel) {
		return "", "", "", fmt.Errorf("safewrite: relative path %q must be a non-empty local file path", rel)
	}
	for _, seg := range strings.FieldsFunc(rel, func(r rune) bool { return r == '/' || r == '\\' }) {
		if seg == ".." {
			return "", "", "", fmt.Errorf("safewrite: relative path %q must not contain \"..\"", rel)
		}
	}
	cleanRel = filepath.Clean(rel)
	if cleanRel == "" || cleanRel == "." || !filepath.IsLocal(cleanRel) {
		return "", "", "", fmt.Errorf("safewrite: relative path %q must stay beneath root", rel)
	}
	cleanRoot = filepath.Clean(root)
	absRoot, absErr := filepath.Abs(cleanRoot)
	if absErr != nil {
		return "", "", "", fmt.Errorf("safewrite: resolve root %q: %w", root, absErr)
	}
	dst = filepath.Clean(filepath.Join(cleanRoot, cleanRel))
	absDst := filepath.Clean(filepath.Join(absRoot, cleanRel))
	sep := string(filepath.Separator)
	absPrefix := absRoot
	if !strings.HasSuffix(absPrefix, sep) {
		absPrefix += sep
	}
	if absDst == absRoot || !strings.HasPrefix(absDst, absPrefix) {
		return "", "", "", fmt.Errorf("safewrite: path %q escapes root %q", rel, root)
	}
	if cleanRoot != "." {
		rootPrefix := cleanRoot
		if !strings.HasSuffix(rootPrefix, sep) {
			rootPrefix += sep
		}
		if dst == cleanRoot || !strings.HasPrefix(dst, rootPrefix) {
			return "", "", "", fmt.Errorf("safewrite: path %q escapes root %q", rel, root)
		}
	}
	checkedRel, relErr := filepath.Rel(absRoot, absDst)
	if relErr != nil || checkedRel == "" || checkedRel == "." || !filepath.IsLocal(checkedRel) {
		return "", "", "", fmt.Errorf("safewrite: path %q escapes root %q", rel, root)
	}
	return cleanRoot, cleanRel, dst, nil
}

// ValidateStandingPath inspects every ancestor directory from root down to rel
// and the leaf entry at rel using os.Lstat (nothing is opened). Any existing
// ancestor that is not a real directory, or an existing leaf that is not a
// regular file, is refused with *NonRegularError. Missing ancestors or a
// missing leaf return nil.
func ValidateStandingPath(root, rel string) error {
	clean := filepath.ToSlash(filepath.Clean(rel))
	if clean == "" || clean == "." || strings.HasPrefix(clean, "/") || clean == ".." || strings.HasPrefix(clean, "../") {
		return fmt.Errorf("invalid relative path %q", rel)
	}
	parts := strings.Split(clean, "/")
	cur := root
	for i, part := range parts {
		cur = filepath.Join(cur, part)
		info, err := os.Lstat(cur)
		if err != nil {
			if errors.Is(err, fs.ErrNotExist) {
				return nil
			}
			return err
		}
		isLeaf := i == len(parts)-1
		if !isLeaf {
			if !info.IsDir() {
				return &NonRegularError{
					Path:   cur,
					Kind:   EntryKind(info),
					Remedy: defaultRemedy,
					Err:    ErrNonRegular,
				}
			}
			continue
		}
		if !info.Mode().IsRegular() {
			return &NonRegularError{
				Path:   cur,
				Kind:   EntryKind(info),
				Remedy: defaultRemedy,
				Err:    ErrNonRegular,
			}
		}
	}
	return nil
}
