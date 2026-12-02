//go:build linux || darwin || freebsd || netbsd || openbsd || dragonfly || solaris

package cli

import (
	"errors"
	"fmt"
	"os"
	"syscall"
)

// On these platforms the syscall package carries O_NOFOLLOW, so
// accept-platform writes the live path IN PLACE with it (the shared
// writeAcceptLiveNoFollow seam; every other platform keeps the portable
// rename form, writeAcceptLiveByRename). A symbolic link at the FINAL
// component fails the open with ELOOP and nothing is written, where the
// former os.WriteFile would have truncated and overwritten the link's
// target. Everything else is os.WriteFile's own semantics —
// O_WRONLY|O_CREATE|O_TRUNC, perm applied on create, the same inode and
// mode for an existing regular file — so a recovered path lands exactly as
// the next `update` writes it.
//
// Intermediate components are still resolved by the kernel: a symlinked
// parent directory is the adopter's own layout, not an entry at a managed
// path, and the harness writes into it as before.
//
// The constraint is an explicit list rather than `unix` because the stdlib
// syscall package is not guaranteed to carry O_NOFOLLOW on every GOOS that
// tag admits; a platform outside the list gets the rename form, which never
// writes through a link either.
func init() {
	writeAcceptLiveNoFollow = writeAcceptLiveInPlace
}

// writeAcceptLiveInPlace opens livePath with O_NOFOLLOW and writes the
// platform bytes through it. A symbolic link at the final component is
// reported as errAcceptNonRegularEntry (wrapped), so acceptOnePath names the
// entry and the remedy instead of a bare "too many levels of symbolic links".
func writeAcceptLiveInPlace(livePath string, data []byte, perm os.FileMode) error {
	f, err := os.OpenFile(livePath, os.O_WRONLY|os.O_CREATE|os.O_TRUNC|syscall.O_NOFOLLOW, perm)
	if err != nil {
		if errors.Is(err, syscall.ELOOP) {
			return fmt.Errorf("%w: %w", errAcceptNonRegularEntry, err)
		}
		return err
	}
	if _, werr := f.Write(data); werr != nil {
		f.Close()
		return werr
	}
	return f.Close()
}
