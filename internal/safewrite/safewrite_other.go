//go:build !(linux || darwin || freebsd || netbsd || openbsd || dragonfly || solaris)

package safewrite

import (
	"fmt"
	"os"
)

func overwriteImpl(path string, _ []byte, _ os.FileMode) error {
	return fmt.Errorf("%w: overwrite %s", ErrUnsupported, path)
}

func seedImpl(path string, _ []byte, _ os.FileMode) (bool, error) {
	return false, fmt.Errorf("%w: seed %s", ErrUnsupported, path)
}

func appendImpl(path string, _ os.FileMode, _ ...[]byte) (int, error) {
	return 0, fmt.Errorf("%w: append %s", ErrUnsupported, path)
}

func lstatRegularNoFollowImpl(path string) (EntryState, string, error) {
	return EntryUnknown, "", fmt.Errorf("%w: inspect %s", ErrUnsupported, path)
}

func readRegularNoFollowImpl(path string) ([]byte, error) {
	return nil, fmt.Errorf("%w: read %s", ErrUnsupported, path)
}

func writeUnderRootImpl(_, _, dst string, _ []byte, _ os.FileMode) error {
	return fmt.Errorf("%w: write under root %s", ErrUnsupported, dst)
}
