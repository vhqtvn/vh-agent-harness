//go:build linux || darwin || freebsd || netbsd || openbsd || dragonfly || solaris

package safewrite

import (
	"errors"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"syscall"
)

func classifyOpenError(path string, err error) error {
	if errors.Is(err, syscall.ELOOP) || errors.Is(err, syscall.EISDIR) || errors.Is(err, syscall.ENXIO) || errors.Is(err, syscall.EOPNOTSUPP) {
		kind := inspectKindFallback(path, err)
		return &NonRegularError{
			Path:   path,
			Kind:   kind,
			Remedy: defaultRemedy,
			Err:    err,
		}
	}
	return err
}

func inspectKindFallback(path string, openErr error) string {
	if info, lerr := os.Lstat(path); lerr == nil && !info.Mode().IsRegular() {
		return EntryKind(info)
	}
	switch {
	case errors.Is(openErr, syscall.ELOOP):
		return "a symbolic link"
	case errors.Is(openErr, syscall.EISDIR):
		return "a directory"
	case errors.Is(openErr, syscall.ENXIO):
		return "a named pipe"
	case errors.Is(openErr, syscall.EOPNOTSUPP):
		return "a socket"
	default:
		return "a non-regular entry"
	}
}

func lstatRegularNoFollowImpl(path string) (EntryState, string, error) {
	info, err := os.Lstat(path)
	if err != nil {
		if errors.Is(err, fs.ErrNotExist) {
			return EntryAbsent, "absent", nil
		}
		return EntryUnknown, "", err
	}
	kind := EntryKind(info)
	if info.Mode().IsRegular() {
		return EntryRegular, kind, nil
	}
	return EntryNonRegular, kind, &NonRegularError{
		Path:   path,
		Kind:   kind,
		Remedy: defaultRemedy,
		Err:    ErrNonRegular,
	}
}

func overwriteImpl(path string, data []byte, perm os.FileMode) error {
	// Open without O_TRUNC so a non-regular entry is never truncated before
	// Fstat validates the descriptor.
	flags := os.O_WRONLY | os.O_CREATE | syscall.O_NOFOLLOW | syscall.O_NONBLOCK
	f, err := os.OpenFile(path, flags, perm)
	if err != nil {
		return classifyOpenError(path, err)
	}
	info, err := f.Stat()
	if err != nil {
		f.Close()
		return err
	}
	if !info.Mode().IsRegular() {
		f.Close()
		return &NonRegularError{
			Path:   path,
			Kind:   EntryKind(info),
			Remedy: defaultRemedy,
			Err:    ErrNonRegular,
		}
	}
	if err := f.Truncate(0); err != nil {
		f.Close()
		return err
	}
	if len(data) > 0 {
		if _, err := f.Write(data); err != nil {
			f.Close()
			return err
		}
	}
	return f.Close()
}

func seedImpl(path string, data []byte, perm os.FileMode) (bool, error) {
	flags := os.O_WRONLY | os.O_CREATE | os.O_EXCL | syscall.O_NOFOLLOW | syscall.O_NONBLOCK
	f, err := os.OpenFile(path, flags, perm)
	if err != nil {
		if errors.Is(err, os.ErrExist) || errors.Is(err, syscall.EEXIST) {
			return false, nil
		}
		return false, err
	}
	if len(data) > 0 {
		if _, err := f.Write(data); err != nil {
			f.Close()
			return false, err
		}
	}
	if err := f.Close(); err != nil {
		return false, err
	}
	return true, nil
}

func appendImpl(path string, perm os.FileMode, records ...[]byte) (int, error) {
	flags := os.O_APPEND | os.O_WRONLY | os.O_CREATE | syscall.O_NOFOLLOW | syscall.O_NONBLOCK
	f, err := os.OpenFile(path, flags, perm)
	if err != nil {
		return 0, classifyOpenError(path, err)
	}
	info, err := f.Stat()
	if err != nil {
		f.Close()
		return 0, err
	}
	if !info.Mode().IsRegular() {
		f.Close()
		return 0, &NonRegularError{
			Path:   path,
			Kind:   EntryKind(info),
			Remedy: defaultRemedy,
			Err:    ErrNonRegular,
		}
	}
	written := 0
	for _, rec := range records {
		if _, err := f.Write(rec); err != nil {
			f.Close()
			return written, err
		}
		written++
	}
	if err := f.Close(); err != nil {
		return written, err
	}
	return written, nil
}

func readRegularNoFollowImpl(path string) ([]byte, error) {
	flags := os.O_RDONLY | syscall.O_NOFOLLOW | syscall.O_NONBLOCK
	f, err := os.OpenFile(path, flags, 0)
	if err != nil {
		return nil, classifyOpenError(path, err)
	}
	defer f.Close()
	info, err := f.Stat()
	if err != nil {
		return nil, err
	}
	if !info.Mode().IsRegular() {
		return nil, &NonRegularError{
			Path:   path,
			Kind:   EntryKind(info),
			Remedy: defaultRemedy,
			Err:    ErrNonRegular,
		}
	}
	return io.ReadAll(f)
}

func writeUnderRootImpl(cleanRoot, cleanRel, dst string, data []byte, perm os.FileMode) error {
	rootInfo, err := os.Lstat(cleanRoot)
	if err != nil {
		return err
	}
	if !rootInfo.IsDir() {
		return &NonRegularError{
			Path:   cleanRoot,
			Kind:   EntryKind(rootInfo),
			Remedy: defaultRemedy,
			Err:    ErrNonRegular,
		}
	}
	parentRel := filepath.Dir(cleanRel)
	if parentRel != "" && parentRel != "." {
		cur := cleanRoot
		for _, part := range strings.Split(filepath.ToSlash(parentRel), "/") {
			if part == "" || part == "." {
				continue
			}
			cur = filepath.Join(cur, part)
			info, lerr := os.Lstat(cur)
			switch {
			case lerr == nil:
				if !info.IsDir() {
					return &NonRegularError{
						Path:   cur,
						Kind:   EntryKind(info),
						Remedy: defaultRemedy,
						Err:    ErrNonRegular,
					}
				}
			case errors.Is(lerr, fs.ErrNotExist):
				if mkErr := os.Mkdir(cur, 0o755); mkErr != nil {
					if errors.Is(mkErr, os.ErrExist) {
						info2, lerr2 := os.Lstat(cur)
						if lerr2 == nil && info2.IsDir() {
							continue
						}
						if lerr2 == nil {
							return &NonRegularError{
								Path:   cur,
								Kind:   EntryKind(info2),
								Remedy: defaultRemedy,
								Err:    ErrNonRegular,
							}
						}
					}
					return mkErr
				}
			default:
				return lerr
			}
		}
	}
	return overwriteImpl(dst, data, perm)
}
