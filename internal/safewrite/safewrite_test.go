package safewrite_test

import (
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"go/ast"
	"go/build"
	"go/importer"
	"go/parser"
	"go/token"
	"go/types"
	"io/fs"
	"net"
	"os"
	"path"
	"path/filepath"
	"regexp"
	"runtime"
	"sort"
	"strings"
	"sync"
	"syscall"
	"testing"
	"time"

	"github.com/vhqtvn/vh-agent-harness/internal/safewrite"
)

func sha256File(t *testing.T, path string) string {
	t.Helper()
	b, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("read %s: %v", path, err)
	}
	sum := sha256.Sum256(b)
	return hex.EncodeToString(sum[:])
}

func inodeOf(t *testing.T, path string) uint64 {
	t.Helper()
	info, err := os.Lstat(path)
	if err != nil {
		t.Fatalf("lstat %s: %v", path, err)
	}
	st, ok := info.Sys().(*syscall.Stat_t)
	if !ok {
		t.Fatalf("stat_t unavailable on %s", runtime.GOOS)
	}
	return st.Ino
}

func runBounded(t *testing.T, timeout time.Duration, fn func() error) error {
	t.Helper()
	ch := make(chan error, 1)
	go func() { ch <- fn() }()
	select {
	case err := <-ch:
		return err
	case <-time.After(timeout):
		t.Fatalf("operation hung for >%v", timeout)
		return nil
	}
}

func TestSafewrite_Overwrite_RegularFileControls(t *testing.T) {
	dir := t.TempDir()
	p := filepath.Join(dir, "reg.txt")
	if err := os.WriteFile(p, []byte("initial content\n"), 0o600); err != nil {
		t.Fatalf("seed: %v", err)
	}
	inoBefore := inodeOf(t, p)

	if err := safewrite.Overwrite(p, []byte("updated\n"), 0o644); err != nil {
		t.Fatalf("Overwrite: %v", err)
	}
	got, err := os.ReadFile(p)
	if err != nil {
		t.Fatalf("read: %v", err)
	}
	if string(got) != "updated\n" {
		t.Fatalf("got %q, want %q", got, "updated\n")
	}
	if inoAfter := inodeOf(t, p); inoAfter != inoBefore {
		t.Fatalf("inode changed: before=%d after=%d", inoBefore, inoAfter)
	}
	info, err := os.Lstat(p)
	if err != nil {
		t.Fatalf("lstat: %v", err)
	}
	if info.Mode().Perm() != 0o600 {
		t.Fatalf("mode changed: got %o, want 0600", info.Mode().Perm())
	}
}

func TestSafewrite_Overwrite_RefusesNonRegular(t *testing.T) {
	dir := t.TempDir()
	sentinel := filepath.Join(dir, "sentinel.txt")
	if err := os.WriteFile(sentinel, []byte("do not touch\n"), 0o644); err != nil {
		t.Fatalf("sentinel: %v", err)
	}
	before := sha256File(t, sentinel)

	t.Run("symlink", func(t *testing.T) {
		link := filepath.Join(dir, "link.txt")
		if err := os.Symlink(sentinel, link); err != nil {
			t.Fatalf("symlink: %v", err)
		}
		err := safewrite.Overwrite(link, []byte("pwned\n"), 0o644)
		if !errors.Is(err, safewrite.ErrNonRegular) {
			t.Fatalf("expected ErrNonRegular, got %v", err)
		}
		if got := sha256File(t, sentinel); got != before {
			t.Fatalf("sentinel modified: got %s want %s", got, before)
		}
	})

	t.Run("dangling_symlink", func(t *testing.T) {
		target := filepath.Join(dir, "never-created.txt")
		link := filepath.Join(dir, "dangling.txt")
		if err := os.Symlink(target, link); err != nil {
			t.Fatalf("symlink: %v", err)
		}
		err := safewrite.Overwrite(link, []byte("pwned\n"), 0o644)
		if !errors.Is(err, safewrite.ErrNonRegular) {
			t.Fatalf("expected ErrNonRegular, got %v", err)
		}
		if _, statErr := os.Lstat(target); !os.IsNotExist(statErr) {
			t.Fatalf("dangling target must not be created: %v", statErr)
		}
	})

	t.Run("directory", func(t *testing.T) {
		sub := filepath.Join(dir, "subdir")
		if err := os.Mkdir(sub, 0o755); err != nil {
			t.Fatalf("mkdir: %v", err)
		}
		err := safewrite.Overwrite(sub, []byte("pwned\n"), 0o644)
		if !errors.Is(err, safewrite.ErrNonRegular) {
			t.Fatalf("expected ErrNonRegular, got %v", err)
		}
	})

	t.Run("fifo_bounded", func(t *testing.T) {
		fifo := filepath.Join(dir, "pipe.fifo")
		if err := syscall.Mkfifo(fifo, 0o600); err != nil {
			t.Fatalf("mkfifo: %v", err)
		}
		err := runBounded(t, 2*time.Second, func() error {
			return safewrite.Overwrite(fifo, []byte("pwned\n"), 0o644)
		})
		if !errors.Is(err, safewrite.ErrNonRegular) {
			t.Fatalf("expected ErrNonRegular on FIFO, got %v", err)
		}
	})

	t.Run("socket", func(t *testing.T) {
		sock := filepath.Join(t.TempDir(), "s.sock")
		ln, serr := net.Listen("unix", sock)
		if serr != nil {
			t.Skipf("unix socket unavailable: %v", serr)
		}
		defer ln.Close()
		err := runBounded(t, 2*time.Second, func() error {
			return safewrite.Overwrite(sock, []byte("pwned\n"), 0o644)
		})
		if !errors.Is(err, safewrite.ErrNonRegular) {
			t.Fatalf("expected ErrNonRegular on socket, got %v", err)
		}
		if !strings.Contains(err.Error(), "a socket") {
			t.Fatalf("expected socket kind in error, got %v", err)
		}
	})
}

func TestSafewrite_Seed_ExclusiveAndNormalSkip(t *testing.T) {
	dir := t.TempDir()

	t.Run("absent_created", func(t *testing.T) {
		p := filepath.Join(dir, "fresh.txt")
		created, err := safewrite.Seed(p, []byte("seeded\n"), 0o644)
		if err != nil || !created {
			t.Fatalf("Seed absent: created=%v err=%v", created, err)
		}
		got, _ := os.ReadFile(p)
		if string(got) != "seeded\n" {
			t.Fatalf("got %q, want %q", got, "seeded\n")
		}
	})

	t.Run("existing_regular_preserved", func(t *testing.T) {
		p := filepath.Join(dir, "existing.txt")
		if err := os.WriteFile(p, []byte("keep me\n"), 0o600); err != nil {
			t.Fatalf("write: %v", err)
		}
		created, err := safewrite.Seed(p, []byte("clobber\n"), 0o644)
		if err != nil || created {
			t.Fatalf("Seed existing: created=%v err=%v", created, err)
		}
		got, _ := os.ReadFile(p)
		if string(got) != "keep me\n" {
			t.Fatalf("existing file clobbered: %q", got)
		}
	})

	t.Run("symlink_skipped_not_followed", func(t *testing.T) {
		sentinel := filepath.Join(dir, "seed-sentinel.txt")
		if err := os.WriteFile(sentinel, []byte("untouched\n"), 0o644); err != nil {
			t.Fatalf("sentinel: %v", err)
		}
		before := sha256File(t, sentinel)
		link := filepath.Join(dir, "seed-link.txt")
		if err := os.Symlink(sentinel, link); err != nil {
			t.Fatalf("symlink: %v", err)
		}
		created, err := safewrite.Seed(link, []byte("clobber\n"), 0o644)
		if err != nil || created {
			t.Fatalf("Seed symlink: created=%v err=%v (expected normal skip)", created, err)
		}
		if got := sha256File(t, sentinel); got != before {
			t.Fatalf("sentinel modified: %s != %s", got, before)
		}
	})
}

func TestSafewrite_Append_ControlsAndNonRegular(t *testing.T) {
	dir := t.TempDir()
	ledger := filepath.Join(dir, "ledger.jsonl")
	if err := os.WriteFile(ledger, []byte("{\"n\":1}\n"), 0o600); err != nil {
		t.Fatalf("seed ledger: %v", err)
	}
	inoBefore := inodeOf(t, ledger)

	n, err := safewrite.Append(ledger, 0o644, []byte("{\"n\":2}\n"), []byte("{\"n\":3}\n"))
	if err != nil || n != 2 {
		t.Fatalf("Append: n=%d err=%v", n, err)
	}
	got, _ := os.ReadFile(ledger)
	want := "{\"n\":1}\n{\"n\":2}\n{\"n\":3}\n"
	if string(got) != want {
		t.Fatalf("ledger mismatch:\ngot:  %q\nwant: %q", got, want)
	}
	if inoAfter := inodeOf(t, ledger); inoAfter != inoBefore {
		t.Fatalf("inode changed: before=%d after=%d", inoBefore, inoAfter)
	}
	info, err := os.Lstat(ledger)
	if err != nil {
		t.Fatalf("lstat ledger: %v", err)
	}
	if info.Mode().Perm() != 0o600 {
		t.Fatalf("append changed mode bits: got %o, want 0600", info.Mode().Perm())
	}

	t.Run("symlink_refused", func(t *testing.T) {
		sentinel := filepath.Join(dir, "append-sentinel.txt")
		if err := os.WriteFile(sentinel, []byte("orig\n"), 0o644); err != nil {
			t.Fatalf("sentinel: %v", err)
		}
		before := sha256File(t, sentinel)
		link := filepath.Join(dir, "append-link.jsonl")
		if err := os.Symlink(sentinel, link); err != nil {
			t.Fatalf("symlink: %v", err)
		}
		_, err := safewrite.Append(link, 0o644, []byte("bad\n"))
		if !errors.Is(err, safewrite.ErrNonRegular) {
			t.Fatalf("expected ErrNonRegular, got %v", err)
		}
		if got := sha256File(t, sentinel); got != before {
			t.Fatalf("sentinel modified")
		}
	})

	t.Run("dangling_symlink_refused", func(t *testing.T) {
		target := filepath.Join(dir, "append-never-created.jsonl")
		link := filepath.Join(dir, "append-dangling.jsonl")
		if err := os.Symlink(target, link); err != nil {
			t.Fatalf("symlink: %v", err)
		}
		_, err := safewrite.Append(link, 0o644, []byte("bad\n"))
		if !errors.Is(err, safewrite.ErrNonRegular) {
			t.Fatalf("expected ErrNonRegular on dangling symlink, got %v", err)
		}
		if _, statErr := os.Lstat(target); !os.IsNotExist(statErr) {
			t.Fatalf("dangling append target must not be created: %v", statErr)
		}
	})

	t.Run("directory_refused", func(t *testing.T) {
		sub := filepath.Join(dir, "append-dir")
		if err := os.Mkdir(sub, 0o755); err != nil {
			t.Fatalf("mkdir: %v", err)
		}
		_, err := safewrite.Append(sub, 0o644, []byte("bad\n"))
		if !errors.Is(err, safewrite.ErrNonRegular) {
			t.Fatalf("expected ErrNonRegular on directory, got %v", err)
		}
	})

	t.Run("fifo_bounded", func(t *testing.T) {
		fifo := filepath.Join(dir, "append.fifo")
		if err := syscall.Mkfifo(fifo, 0o600); err != nil {
			t.Fatalf("mkfifo: %v", err)
		}
		err := runBounded(t, 2*time.Second, func() error {
			_, aerr := safewrite.Append(fifo, 0o644, []byte("bad\n"))
			return aerr
		})
		if !errors.Is(err, safewrite.ErrNonRegular) {
			t.Fatalf("expected ErrNonRegular on FIFO, got %v", err)
		}
	})

	t.Run("socket", func(t *testing.T) {
		sock := filepath.Join(t.TempDir(), "a.sock")
		ln, serr := net.Listen("unix", sock)
		if serr != nil {
			t.Skipf("unix socket unavailable: %v", serr)
		}
		defer ln.Close()
		err := runBounded(t, 2*time.Second, func() error {
			_, aerr := safewrite.Append(sock, 0o644, []byte("bad\n"))
			return aerr
		})
		if !errors.Is(err, safewrite.ErrNonRegular) {
			t.Fatalf("expected ErrNonRegular on socket, got %v", err)
		}
		if !strings.Contains(err.Error(), "a socket") {
			t.Fatalf("expected socket kind in error, got %v", err)
		}
	})
}

func TestSafewrite_LstatRegularNoFollow(t *testing.T) {
	dir := t.TempDir()

	t.Run("absent", func(t *testing.T) {
		st, kind, err := safewrite.LstatRegularNoFollow(filepath.Join(dir, "missing.txt"))
		if st != safewrite.EntryAbsent || kind != "absent" || err != nil {
			t.Fatalf("absent: got (%v, %q, %v), want (EntryAbsent, \"absent\", nil)", st, kind, err)
		}
	})

	reg := filepath.Join(dir, "reg.txt")
	if err := os.WriteFile(reg, []byte("hello\n"), 0o644); err != nil {
		t.Fatalf("write reg: %v", err)
	}
	t.Run("regular", func(t *testing.T) {
		st, kind, err := safewrite.LstatRegularNoFollow(reg)
		if st != safewrite.EntryRegular || kind != "a regular file" || err != nil {
			t.Fatalf("regular: got (%v, %q, %v), want (EntryRegular, \"a regular file\", nil)", st, kind, err)
		}
	})

	t.Run("symlink", func(t *testing.T) {
		link := filepath.Join(dir, "sym.txt")
		if err := os.Symlink(reg, link); err != nil {
			t.Fatalf("symlink: %v", err)
		}
		st, kind, err := safewrite.LstatRegularNoFollow(link)
		if st != safewrite.EntryNonRegular || kind != "a symbolic link" || !errors.Is(err, safewrite.ErrNonRegular) {
			t.Fatalf("symlink: got (%v, %q, %v)", st, kind, err)
		}
		if !strings.Contains(err.Error(), link) || !strings.Contains(err.Error(), "a symbolic link") {
			t.Fatalf("symlink error missing path/kind: %v", err)
		}
	})

	t.Run("dangling_symlink", func(t *testing.T) {
		link := filepath.Join(dir, "dangling.txt")
		if err := os.Symlink(filepath.Join(dir, "nowhere"), link); err != nil {
			t.Fatalf("dangling symlink: %v", err)
		}
		st, kind, err := safewrite.LstatRegularNoFollow(link)
		if st != safewrite.EntryNonRegular || kind != "a symbolic link" || !errors.Is(err, safewrite.ErrNonRegular) {
			t.Fatalf("dangling symlink: got (%v, %q, %v)", st, kind, err)
		}
	})

	t.Run("directory", func(t *testing.T) {
		sub := filepath.Join(dir, "sub")
		if err := os.Mkdir(sub, 0o755); err != nil {
			t.Fatalf("mkdir: %v", err)
		}
		st, kind, err := safewrite.LstatRegularNoFollow(sub)
		if st != safewrite.EntryNonRegular || kind != "a directory" || !errors.Is(err, safewrite.ErrNonRegular) {
			t.Fatalf("directory: got (%v, %q, %v)", st, kind, err)
		}
	})

	t.Run("fifo_bounded", func(t *testing.T) {
		fifo := filepath.Join(dir, "lstat.fifo")
		if err := syscall.Mkfifo(fifo, 0o600); err != nil {
			t.Fatalf("mkfifo: %v", err)
		}
		var st safewrite.EntryState
		var kind string
		err := runBounded(t, 2*time.Second, func() error {
			var lerr error
			st, kind, lerr = safewrite.LstatRegularNoFollow(fifo)
			return lerr
		})
		if st != safewrite.EntryNonRegular || kind != "a named pipe" || !errors.Is(err, safewrite.ErrNonRegular) {
			t.Fatalf("fifo: got (%v, %q, %v)", st, kind, err)
		}
	})

	t.Run("socket", func(t *testing.T) {
		sock := filepath.Join(t.TempDir(), "l.sock")
		ln, serr := net.Listen("unix", sock)
		if serr != nil {
			t.Skipf("unix socket unavailable: %v", serr)
		}
		defer ln.Close()
		st, kind, err := safewrite.LstatRegularNoFollow(sock)
		if st != safewrite.EntryNonRegular || kind != "a socket" || !errors.Is(err, safewrite.ErrNonRegular) {
			t.Fatalf("socket: got (%v, %q, %v)", st, kind, err)
		}
	})

	t.Run("enotdir_unknown", func(t *testing.T) {
		st, kind, err := safewrite.LstatRegularNoFollow(filepath.Join(reg, "child"))
		if st != safewrite.EntryUnknown || kind != "" || err == nil || errors.Is(err, safewrite.ErrNonRegular) {
			t.Fatalf("enotdir: got (%v, %q, %v), want EntryUnknown + non-NonRegular err", st, kind, err)
		}
	})
}

func TestSafewrite_ReadRegularNoFollow_And_ValidateStandingPath(t *testing.T) {
	dir := t.TempDir()
	reg := filepath.Join(dir, "a.txt")
	if err := os.WriteFile(reg, []byte("hello"), 0o644); err != nil {
		t.Fatalf("write: %v", err)
	}
	b, err := safewrite.ReadRegularNoFollow(reg)
	if err != nil || string(b) != "hello" {
		t.Fatalf("ReadRegularNoFollow regular: %q %v", b, err)
	}

	link := filepath.Join(dir, "link.txt")
	if err := os.Symlink(reg, link); err != nil {
		t.Fatalf("symlink: %v", err)
	}
	if _, err := safewrite.ReadRegularNoFollow(link); !errors.Is(err, safewrite.ErrNonRegular) {
		t.Fatalf("expected ErrNonRegular on symlink, got %v", err)
	}

	fifo := filepath.Join(dir, "r.fifo")
	if err := syscall.Mkfifo(fifo, 0o600); err != nil {
		t.Fatalf("mkfifo: %v", err)
	}
	err = runBounded(t, 2*time.Second, func() error {
		_, rerr := safewrite.ReadRegularNoFollow(fifo)
		return rerr
	})
	if !errors.Is(err, safewrite.ErrNonRegular) {
		t.Fatalf("expected ErrNonRegular on FIFO read, got %v", err)
	}

	sock := filepath.Join(t.TempDir(), "r.sock")
	if ln, serr := net.Listen("unix", sock); serr == nil {
		defer ln.Close()
		err = runBounded(t, 2*time.Second, func() error {
			_, rerr := safewrite.ReadRegularNoFollow(sock)
			return rerr
		})
		if !errors.Is(err, safewrite.ErrNonRegular) || !strings.Contains(err.Error(), "a socket") {
			t.Fatalf("expected ErrNonRegular naming socket on socket read, got %v", err)
		}
	}

	// ValidateStandingPath: symlink ancestor refused.
	realDir := filepath.Join(dir, "real")
	_ = os.Mkdir(realDir, 0o755)
	_ = os.WriteFile(filepath.Join(realDir, "leaf.txt"), []byte("x"), 0o644)
	if err := os.Symlink(realDir, filepath.Join(dir, "symdir")); err != nil {
		t.Fatalf("symlink dir: %v", err)
	}
	if err := safewrite.ValidateStandingPath(dir, "symdir/leaf.txt"); !errors.Is(err, safewrite.ErrNonRegular) {
		t.Fatalf("expected ErrNonRegular for symlink ancestor, got %v", err)
	}
	if err := safewrite.ValidateStandingPath(dir, "real/leaf.txt"); err != nil {
		t.Fatalf("expected nil for valid standing path, got %v", err)
	}
}

func TestSafewrite_WriteUnderRoot(t *testing.T) {
	base := t.TempDir()
	root := filepath.Join(base, "staging")
	outside := filepath.Join(base, "outside")
	siblingPrefix := filepath.Join(base, "staging-sibling")
	for _, d := range []string{root, outside, siblingPrefix} {
		if err := os.MkdirAll(d, 0o755); err != nil {
			t.Fatalf("mkdir %s: %v", d, err)
		}
	}

	t.Run("safe_relative_top_level_and_overwrite_preserves_inode", func(t *testing.T) {
		if err := safewrite.WriteUnderRoot(root, "opencode.jsonc", []byte("v1\n"), 0o644); err != nil {
			t.Fatalf("WriteUnderRoot top-level: %v", err)
		}
		p := filepath.Join(root, "opencode.jsonc")
		inoBefore := inodeOf(t, p)
		if err := safewrite.WriteUnderRoot(root, "opencode.jsonc", []byte("v2\n"), 0o644); err != nil {
			t.Fatalf("WriteUnderRoot overwrite: %v", err)
		}
		got, err := os.ReadFile(p)
		if err != nil || string(got) != "v2\n" {
			t.Fatalf("got %q err=%v, want %q", got, err, "v2\n")
		}
		if inoAfter := inodeOf(t, p); inoAfter != inoBefore {
			t.Fatalf("inode changed: before=%d after=%d", inoBefore, inoAfter)
		}
	})

	t.Run("safe_relative_nested_creates_missing_parents", func(t *testing.T) {
		rel := filepath.Join(".opencode", "repo-configs", "allowed-commands.js")
		if err := safewrite.WriteUnderRoot(root, rel, []byte("export default [];\n"), 0o644); err != nil {
			t.Fatalf("WriteUnderRoot nested: %v", err)
		}
		got, err := os.ReadFile(filepath.Join(root, rel))
		if err != nil || string(got) != "export default [];\n" {
			t.Fatalf("got %q err=%v", got, err)
		}
	})

	t.Run("relative_root_dot_accepted", func(t *testing.T) {
		sub := t.TempDir()
		t.Chdir(sub)
		if err := safewrite.WriteUnderRoot(".", filepath.Join("a", "b.txt"), []byte("ok\n"), 0o644); err != nil {
			t.Fatalf("WriteUnderRoot relative root: %v", err)
		}
		got, err := os.ReadFile(filepath.Join(sub, "a", "b.txt"))
		if err != nil || string(got) != "ok\n" {
			t.Fatalf("got %q err=%v", got, err)
		}
	})

	t.Run("absolute_path_rejected", func(t *testing.T) {
		absTarget := filepath.Join(outside, "abs-escape.txt")
		if err := safewrite.WriteUnderRoot(root, absTarget, []byte("bad"), 0o644); err == nil {
			t.Fatalf("expected absolute path to be rejected")
		}
		if _, err := os.Lstat(absTarget); !os.IsNotExist(err) {
			t.Fatalf("absolute target must not be created: %v", err)
		}
	})

	t.Run("dotdot_rejected", func(t *testing.T) {
		for _, bad := range []string{"..", "../escape.txt", "sub/../escape.txt", "a/.."} {
			if err := safewrite.WriteUnderRoot(root, bad, []byte("bad"), 0o644); err == nil {
				t.Fatalf("expected %q to be rejected", bad)
			}
		}
		if _, err := os.Lstat(filepath.Join(base, "escape.txt")); !os.IsNotExist(err) {
			t.Fatalf("escaped file must not exist: %v", err)
		}
	})

	t.Run("empty_and_dot_and_empty_root_rejected", func(t *testing.T) {
		for _, bad := range []string{"", ".", "./", "dir/"} {
			if err := safewrite.WriteUnderRoot(root, bad, []byte("bad"), 0o644); err == nil {
				t.Fatalf("expected rel=%q to be rejected", bad)
			}
		}
		if err := safewrite.WriteUnderRoot("", "ok.txt", []byte("bad"), 0o644); err == nil {
			t.Fatalf("expected empty root to be rejected")
		}
	})

	t.Run("escapes_root_rejected", func(t *testing.T) {
		cases := []string{
			"a/../../outside/escaped.txt",
			filepath.Join("..", "staging-sibling", "prefix-escape.txt"),
			filepath.Join("..", "outside", "escaped2.txt"),
		}
		for _, bad := range cases {
			if err := safewrite.WriteUnderRoot(root, bad, []byte("bad"), 0o644); err == nil {
				t.Fatalf("expected escaping rel=%q to be rejected", bad)
			}
		}
		for _, p := range []string{
			filepath.Join(outside, "escaped.txt"),
			filepath.Join(outside, "escaped2.txt"),
			filepath.Join(siblingPrefix, "prefix-escape.txt"),
		} {
			if _, err := os.Lstat(p); !os.IsNotExist(err) {
				t.Fatalf("escaped target %s must not exist: %v", p, err)
			}
		}
	})

	t.Run("symlink_leaf_inside_root_pointing_outside_never_followed", func(t *testing.T) {
		sentinel := filepath.Join(outside, "sentinel.txt")
		if err := os.WriteFile(sentinel, []byte("untouched\n"), 0o644); err != nil {
			t.Fatalf("seed sentinel: %v", err)
		}
		before := sha256File(t, sentinel)

		link := filepath.Join(root, "link-out.txt")
		if err := os.Symlink(sentinel, link); err != nil {
			t.Fatalf("symlink: %v", err)
		}
		err := safewrite.WriteUnderRoot(root, "link-out.txt", []byte("pwned\n"), 0o644)
		if !errors.Is(err, safewrite.ErrNonRegular) {
			t.Fatalf("expected ErrNonRegular, got %v", err)
		}
		if got := sha256File(t, sentinel); got != before {
			t.Fatalf("sentinel modified: got %s want %s", got, before)
		}
	})

	t.Run("dangling_symlink_inside_root_pointing_outside_never_followed", func(t *testing.T) {
		never := filepath.Join(outside, "never-created.txt")
		link := filepath.Join(root, "dangling-out.txt")
		if err := os.Symlink(never, link); err != nil {
			t.Fatalf("symlink: %v", err)
		}
		err := safewrite.WriteUnderRoot(root, "dangling-out.txt", []byte("pwned\n"), 0o644)
		if !errors.Is(err, safewrite.ErrNonRegular) {
			t.Fatalf("expected ErrNonRegular, got %v", err)
		}
		if _, statErr := os.Lstat(never); !os.IsNotExist(statErr) {
			t.Fatalf("dangling outside target must not be created: %v", statErr)
		}
	})

	t.Run("symlink_parent_dir_inside_root_pointing_outside_never_followed", func(t *testing.T) {
		symDir := filepath.Join(root, "linked-dir")
		if err := os.Symlink(outside, symDir); err != nil {
			t.Fatalf("symlink dir: %v", err)
		}
		for _, rel := range []string{
			filepath.Join("linked-dir", "direct.txt"),
			filepath.Join("linked-dir", "deep", "nested.txt"),
		} {
			err := safewrite.WriteUnderRoot(root, rel, []byte("pwned\n"), 0o644)
			if !errors.Is(err, safewrite.ErrNonRegular) {
				t.Fatalf("rel=%q: expected ErrNonRegular, got %v", rel, err)
			}
		}
		for _, p := range []string{
			filepath.Join(outside, "direct.txt"),
			filepath.Join(outside, "deep"),
		} {
			if _, statErr := os.Lstat(p); !os.IsNotExist(statErr) {
				t.Fatalf("outside path %s must not be created: %v", p, statErr)
			}
		}
	})

	t.Run("root_itself_symlink_never_followed", func(t *testing.T) {
		rootLink := filepath.Join(base, "root-link")
		if err := os.Symlink(outside, rootLink); err != nil {
			t.Fatalf("symlink root: %v", err)
		}
		err := safewrite.WriteUnderRoot(rootLink, "via-root-link.txt", []byte("pwned\n"), 0o644)
		if !errors.Is(err, safewrite.ErrNonRegular) {
			t.Fatalf("expected ErrNonRegular for symlink root, got %v", err)
		}
		if _, statErr := os.Lstat(filepath.Join(outside, "via-root-link.txt")); !os.IsNotExist(statErr) {
			t.Fatalf("outside target via symlink root must not be created: %v", statErr)
		}
	})

	t.Run("fifo_inside_root_bounded", func(t *testing.T) {
		fifo := filepath.Join(root, "staged.fifo")
		if err := syscall.Mkfifo(fifo, 0o600); err != nil {
			t.Fatalf("mkfifo: %v", err)
		}
		err := runBounded(t, 2*time.Second, func() error {
			return safewrite.WriteUnderRoot(root, "staged.fifo", []byte("pwned\n"), 0o644)
		})
		if !errors.Is(err, safewrite.ErrNonRegular) {
			t.Fatalf("expected ErrNonRegular on FIFO, got %v", err)
		}
	})
}

// --- Type-checked static pin (Success Criterion 5) ---
//
// Engine: Go standard library only (`go/types` with
// `importer.ForCompiler(fset, "source", nil)` rooted at the repository root —
// zero external dependencies, zero changes to go.mod/go.sum).
//
// Scan set (the exact nine apply-path files; non-transitive; commands outside
// the apply path such as overlay_new.go, uninstall.go, selfupdate.go,
// diagnostics.go, pause_new_work.go, defer_triggers.go, release_inject.go, and
// roster_seam.go are outside this scan set and explicitly excluded on the card):
//   - internal/substrate/apply.go
//   - internal/lineage/lineage.go
//   - internal/proposals/ledger.go
//   - internal/cli/seam.go
//   - internal/cli/seam_inventory.go
//   - internal/cli/docs.go
//   - internal/cli/update.go
//   - internal/cli/accept_platform.go
//   - internal/cli/accept_platform_write_inplace.go
//
// Why each rule is sound given real `go/types` type information:
//
//   Write-capable type:
//     A callee type is write-capable iff its underlying type is a receiverless,
//     non-generic `*types.Signature` whose parameter and result types (ignoring
//     names) and variadic flag match one of the 12 write-family `os` functions
//     obtained directly from the type-checked `os` package (`os.WriteFile`,
//     `os.OpenFile`, `os.Create`, `os.CreateTemp`, `os.MkdirTemp`, `os.Rename`,
//     `os.Remove`, `os.RemoveAll`, `os.MkdirAll`, `os.Mkdir`, `os.Symlink`,
//     `os.Chmod`). Unwrapping `Underlying()` also catches named/aliased function
//     types.
//
//   Rule 1 (direct calls in the scan set):
//     `go/types` resolves every qualified, aliased, parenthesized, or
//     dot-imported call expression to its canonical `*types.Func` symbol. Any
//     direct call resolving to one of the 12 write-family `os` functions fails
//     unless `(file, enclosingFunc, callee)` matches an exact non-indirect
//     entry in `pinCallAllowList` within its exact call count. Dot-imports of
//     `"os"` in the scan set also fail unconditionally.
//
//   Rule 2 (function values across the four packages, scanned or not):
//     Across ALL non-test files of `internal/cli`, `internal/substrate`,
//     `internal/lineage`, and `internal/proposals`, any non-call reference
//     whose `info.Uses` resolves to a write-family `os` `*types.Func` fails
//     unless `(file, enclosing, callee)` matches `pinValueRefAllowList` within
//     its exact count. Soundness: in Go, no file in these four packages can
//     mint a function value referring to an `os` write-family function (whether
//     in a package variable, local, parameter, struct field, map/slice literal,
//     closure, return, or conversion) without a non-call AST reference whose
//     `info.Uses` denotes that `*types.Func`. Scanning whole packages closes
//     the cross-file alias bypass (an alias assigned in a non-scanned file of
//     the same package and called from the scan set).
//
//   Rule 3 (indirect calls in the scan set; conservative failure):
//     For every `*ast.CallExpr` in the scan set that is NOT a type conversion,
//     builtin, receiver-bearing method call (`MethodVal`/`MethodExpr` whose
//     declared `*types.Func` signature has `Recv() != nil`), or direct call to
//     a declared `*types.Func`:
//       - If the callee's type is absent, nil, contains `types.Invalid`, or is
//         not a `*types.Signature` -> FAIL conservatively (card criterion 5).
//       - If the callee's type is write-capable -> FAIL unless the site matches
//         an exact `Indirect: true` entry in `pinCallAllowList` (which binds
//         the callee to a specific package-level `*types.Var`, verified to be
//         initialized to `safewrite.Overwrite` with zero other production
//         assignments or non-call references across the package).
//     Soundness: because Go is statically typed, EVERY indirect call capable of
//     invoking an `os` write-family function — via a package var, local,
//     parameter, struct field, map/slice element, type assertion, or nested
//     call — must have a receiverless write-capable signature; checking types
//     directly eliminates all alias/dataflow heuristics, and any unresolvable
//     form fails closed. (Non-transitive boundary: a direct call to a declared
//     function outside the scan set is outside this pin's scope, as declared on
//     the card.)
//
//   Rule 4 (helpers containing allow-listed calls):
//     Every function declaration in the scan set whose body contains an
//     allow-listed call (Rule 1 or Rule 3) must be a package-level function
//     (`fd.Recv == nil`), must never be referenced as a non-call value anywhere
//     in the checked production packages, must be called ONLY from within the
//     nine-file scan set, and its exact `(callerFile, callerFunc) -> count`
//     map (resolved by `*types.Func` identity across the four packages plus
//     every production package in the repository that imports any of them) must
//     match `pinExpectedHelperCallers`.

const pinModulePath = "github.com/vhqtvn/vh-agent-harness"

var pinScanSet = []string{
	"internal/substrate/apply.go",
	"internal/lineage/lineage.go",
	"internal/proposals/ledger.go",
	"internal/cli/seam.go",
	"internal/cli/seam_inventory.go",
	"internal/cli/docs.go",
	"internal/cli/update.go",
	"internal/cli/accept_platform.go",
	"internal/cli/accept_platform_write_inplace.go",
}

// pinRule2PackageDirs are the four packages containing the nine scan-set files;
// Rule 2 inspects EVERY non-test file in these packages (scanned or not).
var pinRule2PackageDirs = []string{
	"internal/proposals",
	"internal/lineage",
	"internal/substrate",
	"internal/cli",
}

var osWriteFamilyNames = []string{
	"Chmod",
	"Create",
	"CreateTemp",
	"Mkdir",
	"MkdirAll",
	"MkdirTemp",
	"OpenFile",
	"Remove",
	"RemoveAll",
	"Rename",
	"Symlink",
	"WriteFile",
}

var osWriteFamily = func() map[string]bool {
	m := make(map[string]bool, len(osWriteFamilyNames))
	for _, name := range osWriteFamilyNames {
		m[name] = true
	}
	return m
}()

type allowListKey struct {
	File     string
	Func     string
	Callee   string
	Indirect bool
}

type allowListEntry struct {
	File            string
	Func            string
	Callee          string
	Indirect        bool
	SeamPkgPath     string
	SeamInitPkgPath string
	SeamInitFunc    string
	Count           int
	Reason          string
}

// pinCallAllowList enumerates every permitted write-family call site in the
// nine apply-path files:
//   - Rule 1 (Indirect: false, 9 entries): explicitly excluded directory
//     creates, host-temp staging lifecycle calls, and the retained W17 orphan
//     unlink justified directly by the task card. Zero live file writes appear
//     here; staging renderer writes go through safewrite.WriteUnderRoot.
//   - Rule 3 (Indirect: true, 2 entries): the package-scoped test-fault seam
//     `writeAcceptLiveNoFollow`, whose production initializer is verified by
//     the pin to be `safewrite.Overwrite` with zero other production writes or
//     non-call references in `internal/cli`.
var pinCallAllowList = []allowListEntry{
	{
		File:   "internal/substrate/apply.go",
		Func:   "writeArmedManaged",
		Callee: "os.MkdirAll",
		Count:  1,
		Reason: "Card explicit exclusion (W01): parent directory create before safewrite managed/seed/armed write.",
	},
	{
		File:   "internal/lineage/lineage.go",
		Func:   "ensureLineageDir",
		Callee: "os.MkdirAll",
		Count:  1,
		Reason: "Card explicit exclusion (W05): .vh-agent-harness directory create before safewrite lineage Overwrite.",
	},
	{
		File:   "internal/proposals/ledger.go",
		Func:   "Append",
		Callee: "os.MkdirAll",
		Count:  1,
		Reason: "Card explicit exclusion (W07): .vh-agent-harness directory create before safewrite ledger Append.",
	},
	{
		File:   "internal/cli/seam.go",
		Func:   "newStagingTempDir",
		Callee: "os.MkdirTemp",
		Count:  1,
		Reason: "Card explicit exclusion (W20/W21): host-temp staging directory creation (never target repo).",
	},
	{
		File:   "internal/cli/seam.go",
		Func:   "newStagingTempDir",
		Callee: "os.RemoveAll",
		Count:  1,
		Reason: "Card explicit exclusion (W20/W21): host-temp staging directory cleanup (never target repo).",
	},
	{
		File:   "internal/cli/seam.go",
		Func:   "seedAgentModelDefaults",
		Callee: "os.MkdirAll",
		Count:  1,
		Reason: "Card explicit exclusion (W11): .local/config/agent-model parent directory create before safewrite Seed.",
	},
	{
		File:   "internal/cli/seam_inventory.go",
		Func:   "ensureRealDir",
		Callee: "os.Mkdir",
		Count:  1,
		Reason: "Card explicit exclusion (W15): component-wise no-follow directory create for context documents.",
	},
	{
		File:   "internal/cli/update.go",
		Func:   "applyPruneOrphans",
		Callee: "os.Remove",
		Count:  1,
		Reason: "Card Item 2 (W17): retained orphan unlink after no-follow regular-checked digest verification.",
	},
	{
		File:   "internal/cli/accept_platform.go",
		Func:   "acceptOnePath",
		Callee: "os.MkdirAll",
		Count:  1,
		Reason: "Card explicit exclusion (W18): parent directory create before safewrite accept-platform Overwrite.",
	},
	{
		File:            "internal/cli/accept_platform.go",
		Func:            "acceptOnePath",
		Callee:          "writeAcceptLiveNoFollow",
		Indirect:        true,
		SeamPkgPath:     pinModulePath + "/internal/cli",
		SeamInitPkgPath: pinModulePath + "/internal/safewrite",
		SeamInitFunc:    "Overwrite",
		Count:           1,
		Reason:          "W19 accept-platform live-write test seam: package-level var pinned in production to safewrite.Overwrite with zero other production assignments.",
	},
	{
		File:            "internal/cli/seam_inventory.go",
		Func:            "writePostApply",
		Callee:          "writeAcceptLiveNoFollow",
		Indirect:        true,
		SeamPkgPath:     pinModulePath + "/internal/cli",
		SeamInitPkgPath: pinModulePath + "/internal/safewrite",
		SeamInitFunc:    "Overwrite",
		Count:           1,
		Reason:          "W10/W16 post-apply overwrite test seam: package-level var pinned in production to safewrite.Overwrite with zero other production assignments.",
	},
}

type valueRefAllowKey struct {
	File      string
	Enclosing string
	Callee    string
}

type valueRefAllowEntry struct {
	File      string
	Enclosing string
	Callee    string
	Count     int
	Reason    string
}

// pinValueRefAllowList enumerates every permitted non-call reference to a
// write-family `os` function across all files of the four packages
// (`internal/cli`, `internal/substrate`, `internal/lineage`,
// `internal/proposals`), scanned or not (Rule 2).
var pinValueRefAllowList = []valueRefAllowEntry{
	{
		File:      "internal/cli/pause_new_work.go",
		Enclosing: "var pauseRenameFile",
		Callee:    "os.Rename",
		Count:     1,
		Reason:    "Card explicit exclusion: pause-new-work is a non-apply command outside the apply path; package-level variable exists only for unit-test rename failure injection (and Rule 3 still rejects calling it from the scan set).",
	},
}

type helperKey struct {
	File string
	Func string
}

type pinHelperDef struct {
	key     helperKey
	pkgPath string
	funcObj *types.Func
}

type callerSite struct {
	File string
	Func string
}

// pinExpectedHelperCallers is the exact call-site table for Rule 4: every
// function declaration in the scan set whose body contains an allow-listed
// call (Rule 1 direct or Rule 3 indirect) must be called ONLY from these exact
// sites (all inside the scan set) with these exact reference counts.
var pinExpectedHelperCallers = map[helperKey]map[callerSite]int{
	{File: "internal/substrate/apply.go", Func: "writeArmedManaged"}: {
		{File: "internal/substrate/apply.go", Func: "executeOutcome"}: 1,
	},
	{File: "internal/lineage/lineage.go", Func: "ensureLineageDir"}: {
		{File: "internal/lineage/lineage.go", Func: "(*Lineage).Write"}: 1,
	},
	{File: "internal/proposals/ledger.go", Func: "Append"}: {
		{File: "internal/cli/seam.go", Func: "seamApply"}: 1,
	},
	{File: "internal/cli/seam.go", Func: "newStagingTempDir"}: {
		{File: "internal/cli/seam.go", Func: "prepareSeamStaging"}:      1,
		{File: "internal/cli/seam_inventory.go", Func: "seamInventory"}: 1,
	},
	{File: "internal/cli/seam.go", Func: "seedAgentModelDefaults"}: {
		{File: "internal/cli/seam.go", Func: "seamApply"}: 1,
	},
	{File: "internal/cli/seam_inventory.go", Func: "ensureRealDir"}: {
		{File: "internal/cli/docs.go", Func: "materializeContextDocs"}: 1,
	},
	{File: "internal/cli/seam_inventory.go", Func: "writePostApply"}: {
		{File: "internal/cli/docs.go", Func: "materializeContextDocs"}: 1,
		{File: "internal/cli/seam.go", Func: "composeAgentsMd"}:        1,
	},
	{File: "internal/cli/update.go", Func: "applyPruneOrphans"}: {
		{File: "internal/cli/update.go", Func: "executeRepoUpdate"}: 2,
	},
	{File: "internal/cli/accept_platform.go", Func: "acceptOnePath"}: {
		{File: "internal/cli/accept_platform.go", Func: "runAcceptPlatform"}: 1,
	},
}

type pinFileInput struct {
	relFile   string
	inScanSet bool
	src       []byte
}

// sharedPinBase caches the stdlib `source` importer and the reference `os`
// write-family signatures once per test binary so the real repo scan and every
// synthetic fixture share the EXACT same `*types.Package` for `"os"` (ensuring
// pointer-identical `*os.File` and `os.FileMode` named types in `types.Identical`).
var (
	sharedPinOnce sync.Once
	sharedPinEnv  *pinBaseEnv
	sharedPinErr  error
)

type pinBaseEnv struct {
	repoRoot    string
	baseFset    *token.FileSet
	baseImp     types.ImporterFrom
	osWriteSigs map[string]*types.Signature
}

func getPinBaseEnv(t *testing.T) *pinBaseEnv {
	t.Helper()
	sharedPinOnce.Do(func() {
		repoRoot, err := filepath.Abs(filepath.Join("..", ".."))
		if err != nil {
			sharedPinErr = fmt.Errorf("resolve repo root: %w", err)
			return
		}
		fset := token.NewFileSet()
		raw := importer.ForCompiler(fset, "source", nil)
		impFrom, ok := raw.(types.ImporterFrom)
		if !ok {
			sharedPinErr = fmt.Errorf("source importer %T does not implement types.ImporterFrom", raw)
			return
		}
		osPkg, err := impFrom.ImportFrom("os", repoRoot, 0)
		if err != nil {
			sharedPinErr = fmt.Errorf("import os from source: %w", err)
			return
		}
		sigs, err := loadOSWriteFamilySigs(osPkg)
		if err != nil {
			sharedPinErr = err
			return
		}
		sharedPinEnv = &pinBaseEnv{
			repoRoot:    repoRoot,
			baseFset:    fset,
			baseImp:     impFrom,
			osWriteSigs: sigs,
		}
	})
	if sharedPinErr != nil {
		t.Fatalf("init type-checked pin env: %v", sharedPinErr)
	}
	return sharedPinEnv
}

func loadOSWriteFamilySigs(osPkg *types.Package) (map[string]*types.Signature, error) {
	sigs := make(map[string]*types.Signature, len(osWriteFamilyNames))
	for _, name := range osWriteFamilyNames {
		obj := osPkg.Scope().Lookup(name)
		if obj == nil {
			return nil, fmt.Errorf("os.%s not found in type-checked os package", name)
		}
		fn, ok := obj.(*types.Func)
		if !ok {
			return nil, fmt.Errorf("os.%s is %T, want *types.Func", name, obj)
		}
		sig, ok := fn.Type().(*types.Signature)
		if !ok || sig.Recv() != nil {
			return nil, fmt.Errorf("os.%s signature is %v, want receiverless *types.Signature", name, fn.Type())
		}
		sigs[name] = sig
	}
	return sigs, nil
}

func sigEqualParamResultTypes(a, b *types.Signature) bool {
	if a == nil || b == nil {
		return false
	}
	if a.Recv() != nil || b.Recv() != nil {
		return false
	}
	if a.TypeParams().Len() != 0 || b.TypeParams().Len() != 0 {
		return false
	}
	if a.Variadic() != b.Variadic() {
		return false
	}
	if a.Params().Len() != b.Params().Len() || a.Results().Len() != b.Results().Len() {
		return false
	}
	for i := 0; i < a.Params().Len(); i++ {
		if !types.Identical(a.Params().At(i).Type(), b.Params().At(i).Type()) {
			return false
		}
	}
	for i := 0; i < a.Results().Len(); i++ {
		if !types.Identical(a.Results().At(i).Type(), b.Results().At(i).Type()) {
			return false
		}
	}
	return true
}

func matchWriteCapableSignature(t types.Type, refSigs map[string]*types.Signature) (string, bool) {
	if t == nil {
		return "", false
	}
	sig, ok := t.Underlying().(*types.Signature)
	if !ok || sig == nil || sig.Recv() != nil {
		return "", false
	}
	for _, name := range osWriteFamilyNames {
		if sigEqualParamResultTypes(sig, refSigs[name]) {
			return name, true
		}
	}
	return "", false
}

func isInvalidType(t types.Type) bool {
	if t == nil {
		return true
	}
	if b, ok := t.(*types.Basic); ok && b.Kind() == types.Invalid {
		return true
	}
	if sig, ok := t.Underlying().(*types.Signature); ok && sig != nil {
		for i := 0; i < sig.Params().Len(); i++ {
			if isInvalidType(sig.Params().At(i).Type()) {
				return true
			}
		}
		for i := 0; i < sig.Results().Len(); i++ {
			if isInvalidType(sig.Results().At(i).Type()) {
				return true
			}
		}
	}
	return false
}

func unwrapParens(e ast.Expr) ast.Expr {
	for {
		p, ok := e.(*ast.ParenExpr)
		if !ok {
			return e
		}
		e = p.X
	}
}

func funcDeclName(fd *ast.FuncDecl) string {
	if fd.Recv == nil || len(fd.Recv.List) == 0 {
		return fd.Name.Name
	}
	return fmt.Sprintf("(%s).%s", exprTypeName(fd.Recv.List[0].Type), fd.Name.Name)
}

func exprTypeName(e ast.Expr) string {
	switch t := unwrapParens(e).(type) {
	case *ast.StarExpr:
		return "*" + exprTypeName(t.X)
	case *ast.Ident:
		return t.Name
	case *ast.IndexExpr:
		return exprTypeName(t.X)
	case *ast.IndexListExpr:
		return exprTypeName(t.X)
	default:
		return "?"
	}
}

func isMethodCall(fun ast.Expr, info *types.Info) bool {
	sel, ok := unwrapParens(fun).(*ast.SelectorExpr)
	if !ok {
		return false
	}
	s := info.Selections[sel]
	if s == nil {
		return false
	}
	if s.Kind() != types.MethodVal && s.Kind() != types.MethodExpr {
		return false
	}
	fn, ok := s.Obj().(*types.Func)
	if !ok {
		return false
	}
	sig, ok := fn.Type().(*types.Signature)
	return ok && sig != nil && sig.Recv() != nil && !isInvalidType(sig)
}

func directCalleeFunc(fun ast.Expr, info *types.Info) *types.Func {
	base := unwrapParens(fun)
	switch b := base.(type) {
	case *ast.IndexExpr:
		base = unwrapParens(b.X)
	case *ast.IndexListExpr:
		base = unwrapParens(b.X)
	}
	switch e := base.(type) {
	case *ast.Ident:
		if fn, ok := info.Uses[e].(*types.Func); ok {
			return fn
		}
	case *ast.SelectorExpr:
		if info.Selections[e] == nil {
			if fn, ok := info.Uses[e.Sel].(*types.Func); ok {
				return fn
			}
		}
	}
	return nil
}

func isOSWriteFamilyFunc(obj types.Object) (*types.Func, bool) {
	fn, ok := obj.(*types.Func)
	if !ok || fn == nil || fn.Pkg() == nil || fn.Pkg().Path() != "os" {
		return nil, false
	}
	sig, ok := fn.Type().(*types.Signature)
	if !ok || sig == nil || sig.Recv() != nil {
		return nil, false
	}
	if !osWriteFamily[fn.Name()] {
		return nil, false
	}
	return fn, true
}

type checkedFile struct {
	relFile      string
	pkgDir       string
	pkgPath      string
	inScanSet    bool
	file         *ast.File
	callFunNodes map[ast.Node]bool
}

type checkedPackage struct {
	pkgDir   string
	pkgPath  string
	pkg      *types.Package
	info     *types.Info
	files    []*checkedFile
	typeErrs []error
}

// scopedPinImporter type-checks any package supplied in inputs on demand (so
// synthetic multi-package fixtures resolve against each other AND against the
// real repo/stdlib packages), and delegates every other import to baseImp
// rooted at repoRoot.
type scopedPinImporter struct {
	env      *pinBaseEnv
	fset     *token.FileSet
	byPkg    map[string][]*checkedFile
	checked  map[string]*checkedPackage
	checking map[string]bool
}

func (s *scopedPinImporter) Import(importPath string) (*types.Package, error) {
	return s.ImportFrom(importPath, s.env.repoRoot, 0)
}

func (s *scopedPinImporter) ImportFrom(importPath, dir string, mode types.ImportMode) (*types.Package, error) {
	if cp, ok := s.checked[importPath]; ok {
		return cp.pkg, nil
	}
	if _, isLocal := s.byPkg[importPath]; isLocal {
		if s.checking[importPath] {
			return nil, fmt.Errorf("import cycle involving %s", importPath)
		}
		cp, err := s.checkLocalPkg(importPath)
		if err != nil {
			return nil, err
		}
		return cp.pkg, nil
	}
	if dir == "" || !strings.HasPrefix(dir, s.env.repoRoot) {
		dir = s.env.repoRoot
	}
	return s.env.baseImp.ImportFrom(importPath, dir, mode)
}

func (s *scopedPinImporter) checkLocalPkg(pkgPath string) (*checkedPackage, error) {
	if cp, ok := s.checked[pkgPath]; ok {
		return cp, nil
	}
	s.checking[pkgPath] = true
	defer delete(s.checking, pkgPath)

	cfiles := s.byPkg[pkgPath]
	astFiles := make([]*ast.File, len(cfiles))
	for i, cf := range cfiles {
		astFiles[i] = cf.file
	}
	info := &types.Info{
		Types:      map[ast.Expr]types.TypeAndValue{},
		Defs:       map[*ast.Ident]types.Object{},
		Uses:       map[*ast.Ident]types.Object{},
		Selections: map[*ast.SelectorExpr]*types.Selection{},
		Instances:  map[*ast.Ident]types.Instance{},
	}
	var typeErrs []error
	conf := types.Config{
		Importer: s,
		Error: func(err error) {
			typeErrs = append(typeErrs, err)
		},
	}
	pkg, _ := conf.Check(pkgPath, s.fset, astFiles, info)
	cp := &checkedPackage{
		pkgDir:   cfiles[0].pkgDir,
		pkgPath:  pkgPath,
		pkg:      pkg,
		info:     info,
		files:    cfiles,
		typeErrs: typeErrs,
	}
	s.checked[pkgPath] = cp
	return cp, nil
}

func pkgPathForRelFile(relFile string) (pkgDir, pkgPath string) {
	pkgDir = path.Dir(relFile)
	if pkgDir == "." || pkgDir == "" {
		return ".", pinModulePath
	}
	return pkgDir, pinModulePath + "/" + pkgDir
}

func checkTypedPin(
	env *pinBaseEnv,
	inputs []pinFileInput,
	rule2PkgDirs []string,
	callAllowList []allowListEntry,
	valueRefAllowList []valueRefAllowEntry,
	expectedCallers map[helperKey]map[callerSite]int,
	requireAllAllowListUsed bool,
) ([]string, error) {
	callAllowMap := make(map[allowListKey]allowListEntry, len(callAllowList))
	callAllowHits := make(map[allowListKey]int, len(callAllowList))
	callAllowPositions := make(map[allowListKey][]string, len(callAllowList))
	seamEntriesByPkg := map[string][]allowListEntry{}
	for _, entry := range callAllowList {
		k := allowListKey{File: entry.File, Func: entry.Func, Callee: entry.Callee, Indirect: entry.Indirect}
		callAllowMap[k] = entry
		if entry.Indirect && entry.SeamPkgPath != "" {
			seamEntriesByPkg[entry.SeamPkgPath] = append(seamEntriesByPkg[entry.SeamPkgPath], entry)
		}
	}

	valAllowMap := make(map[valueRefAllowKey]valueRefAllowEntry, len(valueRefAllowList))
	valAllowHits := make(map[valueRefAllowKey]int, len(valueRefAllowList))
	valAllowPositions := make(map[valueRefAllowKey][]string, len(valueRefAllowList))
	for _, entry := range valueRefAllowList {
		k := valueRefAllowKey{File: entry.File, Enclosing: entry.Enclosing, Callee: entry.Callee}
		valAllowMap[k] = entry
	}

	rule2DirSet := make(map[string]bool, len(rule2PkgDirs))
	for _, d := range rule2PkgDirs {
		rule2DirSet[d] = true
	}

	fset := token.NewFileSet()
	byPkg := map[string][]*checkedFile{}
	var pkgOrder []string
	seenPkg := map[string]bool{}

	for _, in := range inputs {
		file, err := parser.ParseFile(fset, in.relFile, in.src, 0)
		if err != nil {
			return nil, fmt.Errorf("parse %s: %w", in.relFile, err)
		}
		pkgDir, pkgPath := pkgPathForRelFile(in.relFile)
		cf := &checkedFile{
			relFile:      in.relFile,
			pkgDir:       pkgDir,
			pkgPath:      pkgPath,
			inScanSet:    in.inScanSet,
			file:         file,
			callFunNodes: map[ast.Node]bool{},
		}
		ast.Inspect(file, func(n ast.Node) bool {
			if c, ok := n.(*ast.CallExpr); ok {
				cf.callFunNodes[unwrapParens(c.Fun)] = true
			}
			return true
		})
		byPkg[pkgPath] = append(byPkg[pkgPath], cf)
		if !seenPkg[pkgPath] {
			seenPkg[pkgPath] = true
			pkgOrder = append(pkgOrder, pkgPath)
		}
	}
	sort.Strings(pkgOrder)

	imp := &scopedPinImporter{
		env:      env,
		fset:     fset,
		byPkg:    byPkg,
		checked:  map[string]*checkedPackage{},
		checking: map[string]bool{},
	}
	checkedPkgs := make([]*checkedPackage, 0, len(pkgOrder))
	for _, pkgPath := range pkgOrder {
		cp, err := imp.checkLocalPkg(pkgPath)
		if err != nil {
			return nil, fmt.Errorf("type-check %s: %w", pkgPath, err)
		}
		checkedPkgs = append(checkedPkgs, cp)
	}

	discoveredHelpers := map[helperKey]*pinHelperDef{}
	var violations []string

	// Pass 1: Rules 1, 2, and 3 across checked packages.
	for _, cp := range checkedPkgs {
		inRule2Pkg := rule2DirSet[cp.pkgDir]
		hasScanFile := false
		for _, cf := range cp.files {
			if cf.inScanSet {
				hasScanFile = true
				break
			}
		}

		// Any type-check error in a package covered by the pin fails closed.
		if (hasScanFile || inRule2Pkg) && len(cp.typeErrs) > 0 {
			for _, terr := range cp.typeErrs {
				violations = append(violations, fmt.Sprintf("%s: Rule 3: type-check error (failing conservatively): %v", cp.pkgDir, terr))
			}
		}

		// Rule 2 (whole-package function-value check across the four packages,
		// scanned files and non-scanned files alike).
		if inRule2Pkg {
			for _, cf := range cp.files {
				for _, decl := range cf.file.Decls {
					switch d := decl.(type) {
					case *ast.FuncDecl:
						if d.Body == nil {
							continue
						}
						enclosing := funcDeclName(d)
						inspectValueRefs(fset, cf, cp.info, enclosing, d.Body, valAllowMap, valAllowHits, valAllowPositions, &violations)
					case *ast.GenDecl:
						for _, spec := range d.Specs {
							vs, ok := spec.(*ast.ValueSpec)
							if !ok {
								continue
							}
							if len(vs.Values) == len(vs.Names) {
								for i, val := range vs.Values {
									enclosing := "var " + vs.Names[i].Name
									inspectValueRefs(fset, cf, cp.info, enclosing, val, valAllowMap, valAllowHits, valAllowPositions, &violations)
								}
							} else {
								for _, val := range vs.Values {
									inspectValueRefs(fset, cf, cp.info, "<pkg-init>", val, valAllowMap, valAllowHits, valAllowPositions, &violations)
								}
							}
						}
					}
				}
			}
		}

		// Rules 1 and 3 on every file in the nine-file scan set.
		for _, cf := range cp.files {
			if !cf.inScanSet {
				continue
			}
			for _, impSpec := range cf.file.Imports {
				if strings.Trim(impSpec.Path.Value, `"`) == "os" && impSpec.Name != nil && impSpec.Name.Name == "." {
					pos := fset.Position(impSpec.Pos())
					violations = append(violations, fmt.Sprintf("%s:<import>:%s: Rule 1/2: dot-import of \"os\" is forbidden", cf.relFile, pos))
				}
			}
			for _, decl := range cf.file.Decls {
				enclosing := "<pkg-init>"
				var fd *ast.FuncDecl
				var walkRoot ast.Node = decl
				if fdecl, ok := decl.(*ast.FuncDecl); ok {
					if fdecl.Body == nil {
						continue
					}
					fd = fdecl
					enclosing = funcDeclName(fdecl)
					walkRoot = fdecl.Body
				}
				ast.Inspect(walkRoot, func(n ast.Node) bool {
					call, isCall := n.(*ast.CallExpr)
					if !isCall {
						return true
					}
					fun := unwrapParens(call.Fun)
					pos := fset.Position(call.Pos())
					tv, hasTV := cp.info.Types[fun]

					// Type conversions and Go builtins are not function calls.
					if hasTV && (tv.IsType() || tv.IsBuiltin()) {
						return true
					}

					// Conservative fail-closed check for unresolved / invalid callee types.
					if !hasTV || tv.Type == nil || isInvalidType(tv.Type) {
						violations = append(violations, fmt.Sprintf("%s:%s:%s: Rule 3: unresolved or invalid callee type (failing conservatively)", cf.relFile, enclosing, pos))
						return true
					}

					// Method calls (receiver-bearing signature) are not write-capable.
					if isMethodCall(fun, cp.info) {
						return true
					}

					// Direct calls to declared package-level functions (*types.Func).
					if fn := directCalleeFunc(fun, cp.info); fn != nil {
						if wfn, isOSWrite := isOSWriteFamilyFunc(fn); isOSWrite {
							callee := "os." + wfn.Name()
							key := allowListKey{File: cf.relFile, Func: enclosing, Callee: callee, Indirect: false}
							if _, allowed := callAllowMap[key]; !allowed {
								violations = append(violations, fmt.Sprintf("%s:%s:%s: Rule 1: unauthorized direct call %s", cf.relFile, enclosing, pos, callee))
								return true
							}
							callAllowHits[key]++
							callAllowPositions[key] = append(callAllowPositions[key], pos.String())
							if fd == nil {
								violations = append(violations, fmt.Sprintf("%s:%s:%s: Rule 1: allow-listed call in package-init is forbidden", cf.relFile, enclosing, pos))
								return true
							}
							if fd.Recv != nil {
								violations = append(violations, fmt.Sprintf("%s:%s:%s: Rule 4: allow-listed write call in method declaration (must be package-level function)", cf.relFile, enclosing, fset.Position(fd.Pos())))
								return true
							}
							registerHelper(cp, cf, fd, discoveredHelpers)
						}
						// Direct call to a declared non-write-family *types.Func passes Rules 1 & 3.
						return true
					}

					// Rule 3: indirect call (var, local, param, struct field,
					// map/slice element, type assertion, nested call, func lit).
					sig, ok := tv.Type.Underlying().(*types.Signature)
					if !ok || sig == nil {
						violations = append(violations, fmt.Sprintf("%s:%s:%s: Rule 3: non-signature indirect callee type %s (failing conservatively)", cf.relFile, enclosing, pos, tv.Type))
						return true
					}
					if sig.Recv() != nil {
						return true
					}
					matchedOp, writeCapable := matchWriteCapableSignature(sig, env.osWriteSigs)
					if !writeCapable {
						return true
					}

					// Write-capable indirect call: allowed ONLY if fun is a
					// package-level *types.Var matching an Indirect entry in
					// pinCallAllowList.
					if id, isIdent := fun.(*ast.Ident); isIdent {
						if v, isVar := cp.info.Uses[id].(*types.Var); isVar && v.Pkg() != nil && v.Parent() == v.Pkg().Scope() {
							key := allowListKey{File: cf.relFile, Func: enclosing, Callee: v.Name(), Indirect: true}
							if entry, allowed := callAllowMap[key]; allowed && v.Pkg().Path() == entry.SeamPkgPath {
								callAllowHits[key]++
								callAllowPositions[key] = append(callAllowPositions[key], pos.String())
								if fd == nil {
									violations = append(violations, fmt.Sprintf("%s:%s:%s: Rule 3: allow-listed indirect call in package-init is forbidden", cf.relFile, enclosing, pos))
									return true
								}
								if fd.Recv != nil {
									violations = append(violations, fmt.Sprintf("%s:%s:%s: Rule 4: allow-listed indirect write call in method declaration (must be package-level function)", cf.relFile, enclosing, fset.Position(fd.Pos())))
									return true
								}
								registerHelper(cp, cf, fd, discoveredHelpers)
								return true
							}
						}
					}
					violations = append(violations, fmt.Sprintf("%s:%s:%s: Rule 3: unauthorized indirect call of write-capable signature matching os.%s (%s)", cf.relFile, enclosing, pos, matchedOp, sig))
					return true
				})
			}
		}

		// Seam-var integrity for any Rule 3 Indirect allow-list entries owned by cp.
		if entries := seamEntriesByPkg[cp.pkgPath]; len(entries) > 0 {
			seenSeam := map[string]bool{}
			for _, entry := range entries {
				if seenSeam[entry.Callee] {
					continue
				}
				seenSeam[entry.Callee] = true
				verifyIndirectSeamVar(fset, cp, entry, requireAllAllowListUsed, &violations)
			}
		}
	}

	// Enforce exact allow-list counts (Rule 1 + Rule 3 + Rule 2).
	for _, entry := range callAllowList {
		k := allowListKey{File: entry.File, Func: entry.Func, Callee: entry.Callee, Indirect: entry.Indirect}
		ruleTag := "Rule 1"
		if entry.Indirect {
			ruleTag = "Rule 3"
		}
		got := callAllowHits[k]
		if entry.Count > 0 && got > entry.Count {
			violations = append(violations, fmt.Sprintf("%s:%s:%s: %s: too many allow-listed calls to %s (got %d, want %d)", entry.File, entry.Func, callAllowPositions[k][len(callAllowPositions[k])-1], ruleTag, entry.Callee, got, entry.Count))
		}
		if requireAllAllowListUsed && got != entry.Count {
			violations = append(violations, fmt.Sprintf("%s:%s: %s: allow-list entry count mismatch for %s (got %d, want %d)", entry.File, entry.Func, ruleTag, entry.Callee, got, entry.Count))
		}
	}
	for _, entry := range valueRefAllowList {
		k := valueRefAllowKey{File: entry.File, Enclosing: entry.Enclosing, Callee: entry.Callee}
		got := valAllowHits[k]
		if entry.Count > 0 && got > entry.Count {
			violations = append(violations, fmt.Sprintf("%s:%s:%s: Rule 2: too many allow-listed non-call references to %s (got %d, want %d)", entry.File, entry.Enclosing, valAllowPositions[k][len(valAllowPositions[k])-1], entry.Callee, got, entry.Count))
		}
		if requireAllAllowListUsed && got != entry.Count {
			violations = append(violations, fmt.Sprintf("%s:%s: Rule 2: allow-list entry count mismatch for %s (got %d, want %d)", entry.File, entry.Enclosing, entry.Callee, got, entry.Count))
		}
	}

	// Pass 2 (Rule 4): verify every reference to every discovered allow-listed
	// helper across ALL checked production packages using go/types symbol identity.
	orderedHelpers := make([]*pinHelperDef, 0, len(discoveredHelpers))
	helperBySymbol := map[string]*pinHelperDef{}
	for _, h := range discoveredHelpers {
		orderedHelpers = append(orderedHelpers, h)
		helperBySymbol[h.pkgPath+"."+h.key.Func] = h
	}
	sort.Slice(orderedHelpers, func(i, j int) bool {
		if orderedHelpers[i].key.File != orderedHelpers[j].key.File {
			return orderedHelpers[i].key.File < orderedHelpers[j].key.File
		}
		return orderedHelpers[i].key.Func < orderedHelpers[j].key.Func
	})

	observedCallers := make(map[helperKey]map[callerSite]int, len(orderedHelpers))
	observedPositions := make(map[helperKey]map[callerSite][]string, len(orderedHelpers))
	for _, h := range orderedHelpers {
		observedCallers[h.key] = map[callerSite]int{}
		observedPositions[h.key] = map[callerSite][]string{}
	}

	for _, cp := range checkedPkgs {
		for _, cf := range cp.files {
			for _, decl := range cf.file.Decls {
				enclosing := "<pkg-init>"
				var walkRoot ast.Node = decl
				if fd, ok := decl.(*ast.FuncDecl); ok {
					if fd.Body == nil {
						continue
					}
					enclosing = funcDeclName(fd)
					walkRoot = fd.Body
				}
				ast.Inspect(walkRoot, func(n ast.Node) bool {
					switch expr := n.(type) {
					case *ast.SelectorExpr:
						if cp.info.Selections[expr] != nil {
							return true
						}
						fn, ok := cp.info.Uses[expr.Sel].(*types.Func)
						if !ok || fn == nil || fn.Pkg() == nil {
							return true
						}
						h, tracked := helperBySymbol[fn.Pkg().Path()+"."+fn.Name()]
						if !tracked {
							return true
						}
						pos := fset.Position(expr.Pos())
						if !cf.callFunNodes[expr] {
							violations = append(violations, fmt.Sprintf("%s:%s:%s: Rule 4: non-call reference to allow-listed helper %s:%s", cf.relFile, enclosing, pos, h.key.File, h.key.Func))
							return false
						}
						if !cf.inScanSet {
							violations = append(violations, fmt.Sprintf("%s:%s:%s: Rule 4: allow-listed helper %s:%s called outside scan set", cf.relFile, enclosing, pos, h.key.File, h.key.Func))
							return false
						}
						site := callerSite{File: cf.relFile, Func: enclosing}
						observedCallers[h.key][site]++
						observedPositions[h.key][site] = append(observedPositions[h.key][site], pos.String())
						return false
					case *ast.Ident:
						fn, ok := cp.info.Uses[expr].(*types.Func)
						if !ok || fn == nil || fn.Pkg() == nil {
							return true
						}
						h, tracked := helperBySymbol[fn.Pkg().Path()+"."+fn.Name()]
						if !tracked {
							return true
						}
						pos := fset.Position(expr.Pos())
						if !cf.callFunNodes[expr] {
							violations = append(violations, fmt.Sprintf("%s:%s:%s: Rule 4: non-call reference to allow-listed helper %s:%s", cf.relFile, enclosing, pos, h.key.File, h.key.Func))
							return true
						}
						if !cf.inScanSet {
							violations = append(violations, fmt.Sprintf("%s:%s:%s: Rule 4: allow-listed helper %s:%s called outside scan set", cf.relFile, enclosing, pos, h.key.File, h.key.Func))
							return true
						}
						site := callerSite{File: cf.relFile, Func: enclosing}
						observedCallers[h.key][site]++
						observedPositions[h.key][site] = append(observedPositions[h.key][site], pos.String())
						return true
					}
					return true
				})
			}
		}
	}

	for _, h := range orderedHelpers {
		want, ok := expectedCallers[h.key]
		if !ok {
			violations = append(violations, fmt.Sprintf("%s:%s: Rule 4: allow-listed helper missing from expectedCallers table", h.key.File, h.key.Func))
			continue
		}
		got := observedCallers[h.key]
		for site, gotCount := range got {
			wantCount := want[site]
			if gotCount != wantCount {
				posStr := strings.Join(observedPositions[h.key][site], ", ")
				violations = append(violations, fmt.Sprintf("%s:%s: Rule 4: unexpected call count from %s:%s at %s (got %d, want %d)", h.key.File, h.key.Func, site.File, site.Func, posStr, gotCount, wantCount))
			}
		}
		for site, wantCount := range want {
			if got[site] == 0 && wantCount > 0 {
				violations = append(violations, fmt.Sprintf("%s:%s: Rule 4: missing expected caller %s:%s (got 0, want %d)", h.key.File, h.key.Func, site.File, site.Func, wantCount))
			}
		}
	}
	if requireAllAllowListUsed {
		for hk := range expectedCallers {
			if _, seen := discoveredHelpers[hk]; !seen {
				violations = append(violations, fmt.Sprintf("%s:%s: Rule 4: expectedCallers entry has no matching allow-listed helper declaration", hk.File, hk.Func))
			}
		}
	}

	sort.Strings(violations)
	return violations, nil
}

func registerHelper(cp *checkedPackage, cf *checkedFile, fd *ast.FuncDecl, discovered map[helperKey]*pinHelperDef) {
	hk := helperKey{File: cf.relFile, Func: fd.Name.Name}
	if _, exists := discovered[hk]; exists {
		return
	}
	fn, _ := cp.info.Defs[fd.Name].(*types.Func)
	discovered[hk] = &pinHelperDef{
		key:     hk,
		pkgPath: cp.pkgPath,
		funcObj: fn,
	}
}

func inspectValueRefs(
	fset *token.FileSet,
	cf *checkedFile,
	info *types.Info,
	enclosing string,
	root ast.Node,
	valAllowMap map[valueRefAllowKey]valueRefAllowEntry,
	valAllowHits map[valueRefAllowKey]int,
	valAllowPositions map[valueRefAllowKey][]string,
	violations *[]string,
) {
	ast.Inspect(root, func(n ast.Node) bool {
		switch expr := n.(type) {
		case *ast.SelectorExpr:
			if info.Selections[expr] != nil {
				return true
			}
			wfn, isW := isOSWriteFamilyFunc(info.Uses[expr.Sel])
			if !isW {
				return true
			}
			if cf.callFunNodes[expr] {
				// Direct call callee: handled by Rule 1; do not descend into expr.Sel.
				return false
			}
			recordValueRef(fset, cf, enclosing, expr, wfn.Name(), valAllowMap, valAllowHits, valAllowPositions, violations)
			return false
		case *ast.Ident:
			wfn, isW := isOSWriteFamilyFunc(info.Uses[expr])
			if !isW {
				return true
			}
			if cf.callFunNodes[expr] {
				return true
			}
			recordValueRef(fset, cf, enclosing, expr, wfn.Name(), valAllowMap, valAllowHits, valAllowPositions, violations)
			return true
		}
		return true
	})
}

func recordValueRef(
	fset *token.FileSet,
	cf *checkedFile,
	enclosing string,
	expr ast.Expr,
	op string,
	valAllowMap map[valueRefAllowKey]valueRefAllowEntry,
	valAllowHits map[valueRefAllowKey]int,
	valAllowPositions map[valueRefAllowKey][]string,
	violations *[]string,
) {
	pos := fset.Position(expr.Pos())
	callee := "os." + op
	key := valueRefAllowKey{File: cf.relFile, Enclosing: enclosing, Callee: callee}
	if _, allowed := valAllowMap[key]; !allowed {
		*violations = append(*violations, fmt.Sprintf("%s:%s:%s: Rule 2: unauthorized non-call reference to %s", cf.relFile, enclosing, pos, callee))
		return
	}
	valAllowHits[key]++
	valAllowPositions[key] = append(valAllowPositions[key], pos.String())
}

// verifyIndirectSeamVar verifies that an allow-listed package-level seam var
// (e.g. writeAcceptLiveNoFollow) is initialized in production code ONLY to its
// pinned safewrite function and has zero production assignments, address-of
// expressions, or non-call references anywhere in its declaring package.
func verifyIndirectSeamVar(
	fset *token.FileSet,
	cp *checkedPackage,
	entry allowListEntry,
	requireDeclared bool,
	violations *[]string,
) {
	if cp.pkg == nil {
		return
	}
	obj := cp.pkg.Scope().Lookup(entry.Callee)
	seamVar, ok := obj.(*types.Var)
	if !ok {
		if requireDeclared {
			*violations = append(*violations, fmt.Sprintf("%s: Rule 3: allow-listed seam var %s not found in %s", cp.pkgDir, entry.Callee, cp.pkgPath))
		}
		return
	}

	foundInit := false
	for _, cf := range cp.files {
		for _, decl := range cf.file.Decls {
			if gd, isGen := decl.(*ast.GenDecl); isGen && gd.Tok == token.VAR {
				for _, spec := range gd.Specs {
					vs, ok := spec.(*ast.ValueSpec)
					if !ok {
						continue
					}
					for i, name := range vs.Names {
						if cp.info.Defs[name] != seamVar {
							continue
						}
						foundInit = true
						pos := fset.Position(name.Pos())
						if i >= len(vs.Values) {
							*violations = append(*violations, fmt.Sprintf("%s:<pkg-init>:%s: Rule 3: seam var %s must be initialized to %s.%s", cf.relFile, pos, entry.Callee, entry.SeamInitPkgPath, entry.SeamInitFunc))
							continue
						}
						initFn := directCalleeFunc(vs.Values[i], cp.info)
						if initFn == nil || initFn.Pkg() == nil || initFn.Pkg().Path() != entry.SeamInitPkgPath || initFn.Name() != entry.SeamInitFunc {
							*violations = append(*violations, fmt.Sprintf("%s:<pkg-init>:%s: Rule 3: seam var %s initializer must be %s.%s", cf.relFile, pos, entry.Callee, entry.SeamInitPkgPath, entry.SeamInitFunc))
						}
					}
				}
			}

			enclosing := "<pkg-init>"
			var walkRoot ast.Node = decl
			if fd, ok := decl.(*ast.FuncDecl); ok {
				if fd.Body == nil {
					continue
				}
				enclosing = funcDeclName(fd)
				walkRoot = fd.Body
			}
			ast.Inspect(walkRoot, func(n ast.Node) bool {
				switch node := n.(type) {
				case *ast.AssignStmt:
					for _, lhs := range node.Lhs {
						if id, ok := unwrapParens(lhs).(*ast.Ident); ok && cp.info.Uses[id] == seamVar {
							pos := fset.Position(id.Pos())
							*violations = append(*violations, fmt.Sprintf("%s:%s:%s: Rule 3: production reassignment of allow-listed seam var %s is forbidden", cf.relFile, enclosing, pos, entry.Callee))
						}
					}
				case *ast.UnaryExpr:
					if node.Op == token.AND {
						if id, ok := unwrapParens(node.X).(*ast.Ident); ok && cp.info.Uses[id] == seamVar {
							pos := fset.Position(id.Pos())
							*violations = append(*violations, fmt.Sprintf("%s:%s:%s: Rule 3: taking address of allow-listed seam var %s is forbidden", cf.relFile, enclosing, pos, entry.Callee))
						}
					}
				case *ast.Ident:
					if cp.info.Uses[node] == seamVar && !cf.callFunNodes[node] {
						pos := fset.Position(node.Pos())
						*violations = append(*violations, fmt.Sprintf("%s:%s:%s: Rule 3: non-call reference to allow-listed seam var %s is forbidden in production code", cf.relFile, enclosing, pos, entry.Callee))
					}
				}
				return true
			})
		}
	}
	if !foundInit && requireDeclared {
		*violations = append(*violations, fmt.Sprintf("%s: Rule 3: allow-listed seam var %s declaration not found", cp.pkgDir, entry.Callee))
	}
}

// loadRepoPinFiles loads every non-test Go source file from the four scan-set
// packages (`internal/cli`, `internal/substrate`, `internal/lineage`,
// `internal/proposals`) PLUS every other production package in the repository
// that imports any of them (for Rule 4 repo-wide caller verification).
func loadRepoPinFiles(t *testing.T, repoRoot string) []pinFileInput {
	t.Helper()
	scanSetMap := make(map[string]bool, len(pinScanSet))
	for _, rel := range pinScanSet {
		scanSetMap[rel] = true
	}
	scanPkgPaths := make(map[string]bool, len(pinRule2PackageDirs))
	for _, d := range pinRule2PackageDirs {
		scanPkgPaths[pinModulePath+"/"+d] = true
	}

	pkgDirs := []string{"."}
	for _, top := range []string{"cmd", "internal"} {
		base := filepath.Join(repoRoot, top)
		err := filepath.WalkDir(base, func(p string, d fs.DirEntry, werr error) error {
			if werr != nil {
				return werr
			}
			if !d.IsDir() {
				return nil
			}
			rel, rerr := filepath.Rel(repoRoot, p)
			if rerr != nil {
				return rerr
			}
			pkgDirs = append(pkgDirs, filepath.ToSlash(rel))
			return nil
		})
		if err != nil {
			t.Fatalf("walk %s: %v", base, err)
		}
	}
	sort.Strings(pkgDirs)

	var inputs []pinFileInput
	foundScan := map[string]bool{}
	for _, relDir := range pkgDirs {
		absDir := repoRoot
		pkgPath := pinModulePath
		if relDir != "." {
			absDir = filepath.Join(repoRoot, filepath.FromSlash(relDir))
			pkgPath = pinModulePath + "/" + relDir
		}
		bp, err := build.Default.ImportDir(absDir, 0)
		if err != nil || len(bp.GoFiles) == 0 {
			continue
		}
		include := scanPkgPaths[pkgPath]
		if !include {
			for _, impPath := range bp.Imports {
				if scanPkgPaths[impPath] {
					include = true
					break
				}
			}
		}
		if !include {
			continue
		}
		sort.Strings(bp.GoFiles)
		for _, name := range bp.GoFiles {
			relFile := name
			if relDir != "." {
				relFile = relDir + "/" + name
			}
			src, rerr := os.ReadFile(filepath.Join(absDir, name))
			if rerr != nil {
				t.Fatalf("read %s: %v", relFile, rerr)
			}
			inScan := scanSetMap[relFile]
			if inScan {
				foundScan[relFile] = true
			}
			inputs = append(inputs, pinFileInput{
				relFile:   relFile,
				inScanSet: inScan,
				src:       src,
			})
		}
	}
	for _, rel := range pinScanSet {
		if !foundScan[rel] {
			t.Fatalf("scan-set file missing from repository: %s", rel)
		}
	}
	return inputs
}

// TestSafewriteStaticPin is the positive control over the real nine apply-path
// files (Rules 1 & 3), all non-test files of the four containing packages
// (Rule 2), and all repo production packages importing them (Rule 4).
func TestSafewriteStaticPin(t *testing.T) {
	t0 := time.Now()
	env := getPinBaseEnv(t)
	inputs := loadRepoPinFiles(t, env.repoRoot)
	violations, err := checkTypedPin(
		env,
		inputs,
		pinRule2PackageDirs,
		pinCallAllowList,
		pinValueRefAllowList,
		pinExpectedHelperCallers,
		true,
	)
	t.Logf("type-checked pin (stdlib go/types + source importer) checked %d files in %v", len(inputs), time.Since(t0))
	if err != nil {
		t.Fatalf("checkTypedPin: %v", err)
	}
	if len(violations) > 0 {
		t.Errorf("static pin violations:\n  %s", strings.Join(violations, "\n  "))
	}
}

func TestSafewriteStaticPin_Negative(t *testing.T) {
	env := getPinBaseEnv(t)

	type wantViolation struct {
		file       string
		ruleSubstr string
	}

	// Planted negative fixtures, each compiled and type-checked through the
	// exact same `go/types` engine against the real stdlib `os` and
	// `path/filepath` packages (plus `internal/safewrite` where referenced).
	failCases := []struct {
		name            string
		wants           []wantViolation
		files           []pinFileInput
		expectedCallers map[helperKey]map[callerSite]int
	}{
		{
			name:  "planted_direct_call_writefile",
			wants: []wantViolation{{file: "internal/substrate/apply.go", ruleSubstr: "Rule 1"}},
			files: []pinFileInput{{
				relFile:   "internal/substrate/apply.go",
				inScanSet: true,
				src: []byte(`package substrate
import "os"
func bad(p string) error { return os.WriteFile(p, []byte("x"), 0o644) }
`),
			}},
		},
		{
			name:  "planted_parenthesized_direct_call",
			wants: []wantViolation{{file: "internal/substrate/apply.go", ruleSubstr: "Rule 1"}},
			files: []pinFileInput{{
				relFile:   "internal/substrate/apply.go",
				inScanSet: true,
				src: []byte(`package substrate
import "os"
func bad(p string) error { return (os.WriteFile)(p, []byte("x"), 0o644) }
`),
			}},
		},
		{
			name:  "planted_aliased_os_import_direct_call",
			wants: []wantViolation{{file: "internal/cli/docs.go", ruleSubstr: "Rule 1"}},
			files: []pinFileInput{{
				relFile:   "internal/cli/docs.go",
				inScanSet: true,
				src: []byte(`package cli
import myos "os"
func bad(p string) error { return myos.Chmod(p, 0o644) }
`),
			}},
		},
		{
			name:  "planted_allow_listed_callee_at_non_listed_function",
			wants: []wantViolation{{file: "internal/substrate/apply.go", ruleSubstr: "Rule 1"}},
			files: []pinFileInput{{
				relFile:   "internal/substrate/apply.go",
				inScanSet: true,
				src: []byte(`package substrate
import "os"
func sneaky(p string) error { return os.MkdirAll(p, 0o755) }
`),
			}},
		},
		{
			name:  "planted_allow_listed_remove_at_non_listed_function",
			wants: []wantViolation{{file: "internal/cli/update.go", ruleSubstr: "Rule 1"}},
			files: []pinFileInput{{
				relFile:   "internal/cli/update.go",
				inScanSet: true,
				src: []byte(`package cli
import "os"
func sneaky(p string) error { return os.Remove(p) }
`),
			}},
		},
		{
			name:  "planted_extra_call_in_allow_listed_func",
			wants: []wantViolation{{file: "internal/cli/update.go", ruleSubstr: "Rule 1"}},
			files: []pinFileInput{{
				relFile:   "internal/cli/update.go",
				inScanSet: true,
				src: []byte(`package cli
import "os"
func applyPruneOrphans(a, b string) {
	_ = os.Remove(a)
	_ = os.Remove(b)
}
func executeRepoUpdate(a, b string) {
	applyPruneOrphans(a, b)
	applyPruneOrphans(a, b)
}
`),
			}},
			expectedCallers: map[helperKey]map[callerSite]int{
				{File: "internal/cli/update.go", Func: "applyPruneOrphans"}: {
					{File: "internal/cli/update.go", Func: "executeRepoUpdate"}: 2,
				},
			},
		},
		{
			name:  "planted_dot_import_os",
			wants: []wantViolation{{file: "internal/cli/seam.go", ruleSubstr: "Rule 1"}},
			files: []pinFileInput{{
				relFile:   "internal/cli/seam.go",
				inScanSet: true,
				src: []byte(`package cli
import . "os"
func bad(p string) error { return WriteFile(p, nil, 0o644) }
`),
			}},
		},
		{
			// Reviewer's cross-file bypass case: alias assigned in a NON-scanned
			// file of the same package and invoked from a scanned file. Both
			// Rule 2 (whole-package value ref in other.go) AND Rule 3 (indirect
			// write-capable call in docs.go) catch it independently.
			name: "planted_cross_file_alias_in_non_scanned_file_called_from_scanned_file",
			wants: []wantViolation{
				{file: "internal/cli/other.go", ruleSubstr: "Rule 2"},
				{file: "internal/cli/docs.go", ruleSubstr: "Rule 3"},
			},
			files: []pinFileInput{
				{
					relFile:   "internal/cli/other.go",
					inScanSet: false,
					src: []byte(`package cli
import "os"
var hiddenWrite = os.WriteFile
`),
				},
				{
					relFile:   "internal/cli/docs.go",
					inScanSet: true,
					src: []byte(`package cli
func bad(p string) error { return hiddenWrite(p, []byte("x"), 0o644) }
`),
				},
			},
		},
		{
			// Package-level var holding a write-family function declared in
			// another (non-scanned) file of the package, even if uncalled:
			// caught by Rule 2.
			name:  "planted_pkg_var_write_family_in_other_file_rule2",
			wants: []wantViolation{{file: "internal/cli/other.go", ruleSubstr: "Rule 2"}},
			files: []pinFileInput{{
				relFile:   "internal/cli/other.go",
				inScanSet: false,
				src: []byte(`package cli
import "os"
var sneakyRename = os.Rename
`),
			}},
		},
		{
			name: "planted_alias_by_assignment",
			wants: []wantViolation{
				{file: "internal/lineage/lineage.go", ruleSubstr: "Rule 2"},
				{file: "internal/lineage/lineage.go", ruleSubstr: "Rule 3"},
			},
			files: []pinFileInput{{
				relFile:   "internal/lineage/lineage.go",
				inScanSet: true,
				src: []byte(`package lineage
import "os"
func bad(p string) error {
	wf := os.WriteFile
	return wf(p, []byte("x"), 0o644)
}
`),
			}},
		},
		{
			name: "planted_alias_of_allow_listed_callee",
			wants: []wantViolation{
				{file: "internal/substrate/apply.go", ruleSubstr: "Rule 2"},
				{file: "internal/substrate/apply.go", ruleSubstr: "Rule 3"},
			},
			files: []pinFileInput{{
				relFile:   "internal/substrate/apply.go",
				inScanSet: true,
				src: []byte(`package substrate
import "os"
func writeArmedManaged(p string) error {
	mk := os.MkdirAll
	return mk(p, 0o755)
}
`),
			}},
		},
		{
			name: "planted_alias_passed_as_argument",
			wants: []wantViolation{
				{file: "internal/cli/docs.go", ruleSubstr: "Rule 2"},
				{file: "internal/cli/docs.go", ruleSubstr: "Rule 3"},
			},
			files: []pinFileInput{{
				relFile:   "internal/cli/docs.go",
				inScanSet: true,
				src: []byte(`package cli
import "os"
func invoke(fn func(string, []byte, os.FileMode) error, p string) error {
	return fn(p, []byte("x"), 0o644)
}
func bad(p string) error { return invoke(os.WriteFile, p) }
`),
			}},
		},
		{
			// Indirect call through a parameter with NO os.* reference anywhere
			// in the package: proves Rule 3 rejects by signature alone.
			name:  "planted_indirect_call_through_parameter_only",
			wants: []wantViolation{{file: "internal/cli/docs.go", ruleSubstr: "Rule 3"}},
			files: []pinFileInput{{
				relFile:   "internal/cli/docs.go",
				inScanSet: true,
				src: []byte(`package cli
import "os"
func invoke(fn func(string, []byte, os.FileMode) error, p string) error {
	return fn(p, []byte("x"), 0o644)
}
`),
			}},
		},
		{
			// Struct field of write-capable signature (FieldVal, not MethodVal).
			name:  "planted_indirect_call_through_struct_field",
			wants: []wantViolation{{file: "internal/proposals/ledger.go", ruleSubstr: "Rule 3"}},
			files: []pinFileInput{{
				relFile:   "internal/proposals/ledger.go",
				inScanSet: true,
				src: []byte(`package proposals
import "os"
type holder struct { w func(string, []byte, os.FileMode) error }
func bad(h holder, p string) error {
	return h.w(p, []byte("x"), 0o644)
}
`),
			}},
		},
		{
			name:  "planted_indirect_call_through_map_element",
			wants: []wantViolation{{file: "internal/cli/docs.go", ruleSubstr: "Rule 3"}},
			files: []pinFileInput{{
				relFile:   "internal/cli/docs.go",
				inScanSet: true,
				src: []byte(`package cli
import "os"
func bad(m map[string]func(string, []byte, os.FileMode) error, p string) error {
	return m["w"](p, []byte("x"), 0o644)
}
`),
			}},
		},
		{
			name:  "planted_indirect_call_through_slice_element",
			wants: []wantViolation{{file: "internal/cli/docs.go", ruleSubstr: "Rule 3"}},
			files: []pinFileInput{{
				relFile:   "internal/cli/docs.go",
				inScanSet: true,
				src: []byte(`package cli
import "os"
func bad(fns []func(string, []byte, os.FileMode) error, p string) error {
	return fns[0](p, []byte("x"), 0o644)
}
`),
			}},
		},
		{
			name:  "planted_indirect_call_through_type_assertion",
			wants: []wantViolation{{file: "internal/cli/docs.go", ruleSubstr: "Rule 3"}},
			files: []pinFileInput{{
				relFile:   "internal/cli/docs.go",
				inScanSet: true,
				src: []byte(`package cli
import "os"
func bad(v any, p string) error {
	return v.(func(string, []byte, os.FileMode) error)(p, []byte("x"), 0o644)
}
`),
			}},
		},
		{
			name:  "planted_indirect_call_through_nested_call",
			wants: []wantViolation{{file: "internal/cli/docs.go", ruleSubstr: "Rule 3"}},
			files: []pinFileInput{{
				relFile:   "internal/cli/docs.go",
				inScanSet: true,
				src: []byte(`package cli
import "os"
func getWriter() func(string, []byte, os.FileMode) error { return nil }
func bad(p string) error {
	return getWriter()(p, []byte("x"), 0o644)
}
`),
			}},
		},
		{
			name:  "planted_indirect_call_through_named_func_type",
			wants: []wantViolation{{file: "internal/cli/docs.go", ruleSubstr: "Rule 3"}},
			files: []pinFileInput{{
				relFile:   "internal/cli/docs.go",
				inScanSet: true,
				src: []byte(`package cli
import "os"
type writerFn func(string, []byte, os.FileMode) error
func bad(w writerFn, p string) error {
	return w(p, []byte("x"), 0o644)
}
`),
			}},
		},
		{
			name:  "planted_write_family_returned_or_compared",
			wants: []wantViolation{{file: "internal/cli/seam.go", ruleSubstr: "Rule 2"}},
			files: []pinFileInput{{
				relFile:   "internal/cli/seam.go",
				inScanSet: true,
				src: []byte(`package cli
import "os"
func leak() func(string) (*os.File, error) { return os.Create }
`),
			}},
		},
		{
			// Conservative failure on an unresolvable callee type (card criterion 5).
			name:  "planted_unresolved_callee_type",
			wants: []wantViolation{{file: "internal/cli/docs.go", ruleSubstr: "Rule 3"}},
			files: []pinFileInput{{
				relFile:   "internal/cli/docs.go",
				inScanSet: true,
				src: []byte(`package cli
func bad(p string) error {
	return unknownWriter(p, []byte("x"), 0o644)
}
`),
			}},
		},
		{
			// Even calling the allow-listed pauseRenameFile from a scanned file
			// is caught by Rule 3 (its signature matches os.Rename).
			name:  "planted_call_to_excluded_pause_rename_var_from_scan_set",
			wants: []wantViolation{{file: "internal/cli/seam.go", ruleSubstr: "Rule 3"}},
			files: []pinFileInput{
				{
					relFile:   "internal/cli/pause_new_work.go",
					inScanSet: false,
					src: []byte(`package cli
import "os"
var pauseRenameFile = os.Rename
`),
				},
				{
					relFile:   "internal/cli/seam.go",
					inScanSet: true,
					src: []byte(`package cli
func sneaky(a, b string) error { return pauseRenameFile(a, b) }
`),
				},
			},
		},
		{
			// Reassigning the allow-listed seam var in production code fails Rule 3.
			name:  "planted_allow_listed_seam_var_reassigned_in_prod",
			wants: []wantViolation{{file: "internal/cli/other.go", ruleSubstr: "Rule 3"}},
			files: []pinFileInput{
				{
					relFile:   "internal/cli/accept_platform.go",
					inScanSet: true,
					src: []byte(`package cli
import "github.com/vhqtvn/vh-agent-harness/internal/safewrite"
var writeAcceptLiveNoFollow = safewrite.Overwrite
`),
				},
				{
					relFile:   "internal/cli/other.go",
					inScanSet: false,
					src: []byte(`package cli
import "os"
func swap(fn func(string, []byte, os.FileMode) error) {
	writeAcceptLiveNoFollow = fn
}
`),
				},
			},
		},
		{
			name:  "new_caller_of_allow_listed_helper_inside_scan_set",
			wants: []wantViolation{{file: "internal/cli/seam.go", ruleSubstr: "Rule 4"}},
			files: []pinFileInput{
				{
					relFile:   "internal/cli/seam_inventory.go",
					inScanSet: true,
					src: []byte(`package cli
import "os"
func ensureRealDir(root, rel string) error { return os.Mkdir(root+"/"+rel, 0o755) }
`),
				},
				{
					relFile:   "internal/cli/docs.go",
					inScanSet: true,
					src: []byte(`package cli
func materializeContextDocs(root string) error { return ensureRealDir(root, "docs") }
`),
				},
				{
					relFile:   "internal/cli/seam.go",
					inScanSet: true,
					src: []byte(`package cli
func extraCaller(root string) error { return ensureRealDir(root, "sneaky") }
`),
				},
			},
			expectedCallers: map[helperKey]map[callerSite]int{
				{File: "internal/cli/seam_inventory.go", Func: "ensureRealDir"}: {
					{File: "internal/cli/docs.go", Func: "materializeContextDocs"}: 1,
				},
			},
		},
		{
			name:  "new_caller_of_allow_listed_helper_outside_scan_set_same_pkg",
			wants: []wantViolation{{file: "internal/cli/other.go", ruleSubstr: "Rule 4"}},
			files: []pinFileInput{
				{
					relFile:   "internal/cli/seam_inventory.go",
					inScanSet: true,
					src: []byte(`package cli
import "os"
func ensureRealDir(root, rel string) error { return os.Mkdir(root+"/"+rel, 0o755) }
`),
				},
				{
					relFile:   "internal/cli/docs.go",
					inScanSet: true,
					src: []byte(`package cli
func materializeContextDocs(root string) error { return ensureRealDir(root, "docs") }
`),
				},
				{
					relFile:   "internal/cli/other.go",
					inScanSet: false,
					src: []byte(`package cli
func rogue(root string) error { return ensureRealDir(root, "outside") }
`),
				},
			},
			expectedCallers: map[helperKey]map[callerSite]int{
				{File: "internal/cli/seam_inventory.go", Func: "ensureRealDir"}: {
					{File: "internal/cli/docs.go", Func: "materializeContextDocs"}: 1,
				},
			},
		},
		{
			name:  "new_caller_of_exported_allow_listed_helper_outside_scan_set",
			wants: []wantViolation{{file: "internal/cli/proposals.go", ruleSubstr: "Rule 4"}},
			files: []pinFileInput{
				{
					relFile:   "internal/proposals/ledger.go",
					inScanSet: true,
					src: []byte(`package proposals
import "os"
func Append(target string) error { return os.MkdirAll(target, 0o755) }
`),
				},
				{
					relFile:   "internal/cli/seam.go",
					inScanSet: true,
					src: []byte(`package cli
import "github.com/vhqtvn/vh-agent-harness/internal/proposals"
func seamApply(t string) error { return proposals.Append(t) }
`),
				},
				{
					relFile:   "internal/cli/proposals.go",
					inScanSet: false,
					src: []byte(`package cli
import "github.com/vhqtvn/vh-agent-harness/internal/proposals"
func rogue(t string) error { return proposals.Append(t) }
`),
				},
			},
			expectedCallers: map[helperKey]map[callerSite]int{
				{File: "internal/proposals/ledger.go", Func: "Append"}: {
					{File: "internal/cli/seam.go", Func: "seamApply"}: 1,
				},
			},
		},
		{
			name:  "non_call_value_reference_to_allow_listed_helper",
			wants: []wantViolation{{file: "internal/cli/seam.go", ruleSubstr: "Rule 4"}},
			files: []pinFileInput{
				{
					relFile:   "internal/cli/seam_inventory.go",
					inScanSet: true,
					src: []byte(`package cli
import "os"
func ensureRealDir(root, rel string) error { return os.Mkdir(root+"/"+rel, 0o755) }
`),
				},
				{
					relFile:   "internal/cli/docs.go",
					inScanSet: true,
					src: []byte(`package cli
func materializeContextDocs(root string) error { return ensureRealDir(root, "docs") }
`),
				},
				{
					relFile:   "internal/cli/seam.go",
					inScanSet: true,
					src: []byte(`package cli
func leakHelper() func(string, string) error { return ensureRealDir }
`),
				},
			},
			expectedCallers: map[helperKey]map[callerSite]int{
				{File: "internal/cli/seam_inventory.go", Func: "ensureRealDir"}: {
					{File: "internal/cli/docs.go", Func: "materializeContextDocs"}: 1,
				},
			},
		},
	}

	for _, tc := range failCases {
		t.Run(tc.name, func(t *testing.T) {
			violations, err := checkTypedPin(
				env,
				tc.files,
				pinRule2PackageDirs,
				pinCallAllowList,
				pinValueRefAllowList,
				tc.expectedCallers,
				false,
			)
			if err != nil {
				t.Fatalf("checkTypedPin: %v", err)
			}
			for _, w := range tc.wants {
				matched := false
				re := regexp.MustCompile(regexp.QuoteMeta(w.file) + `:\d+:\d+`)
				for _, v := range violations {
					if strings.Contains(v, w.ruleSubstr) && re.MatchString(v) {
						matched = true
						break
					}
				}
				if !matched {
					t.Errorf("expected violation mentioning %q at %s:line:col; got:\n  %s", w.ruleSubstr, w.file, strings.Join(violations, "\n  "))
				}
			}
		})
	}

	// Positive type-checked controls verifying zero false positives on methods
	// with write-like names, ordinary package-qualified calls, and
	// non-write-capable indirect hooks.
	passCases := []struct {
		name  string
		files []pinFileInput
	}{
		{
			name: "method_call_with_write_like_name_passes",
			files: []pinFileInput{{
				relFile:   "internal/cli/docs.go",
				inScanSet: true,
				src: []byte(`package cli
import "os"
type fakeWriter struct{}
func (fakeWriter) WriteFile(name string, data []byte, perm os.FileMode) error { return nil }
type writeIface interface{ Remove(string) error }
func ok(w fakeWriter, wi writeIface, p string) error {
	if err := w.WriteFile(p, []byte("ok"), 0o644); err != nil {
		return err
	}
	return wi.Remove(p)
}
`),
			}},
		},
		{
			name: "ordinary_package_qualified_calls_pass",
			files: []pinFileInput{{
				relFile:   "internal/cli/docs.go",
				inScanSet: true,
				src: []byte(`package cli
import (
	"os"
	"path/filepath"
	"github.com/vhqtvn/vh-agent-harness/internal/safewrite"
)
func ok(root, rel string, data []byte) error {
	joined := filepath.Join(root, rel)
	if _, err := filepath.Rel(root, joined); err != nil {
		return err
	}
	if f, err := os.Open(joined); err == nil {
		_ = f.Close()
	}
	return safewrite.Overwrite(joined, data, 0o644)
}
`),
			}},
		},
		{
			name: "non_write_capable_indirect_call_passes",
			files: []pinFileInput{{
				relFile:   "internal/cli/seam.go",
				inScanSet: true,
				src: []byte(`package cli
var hook func(string)
func ok(target string, cleanup func()) {
	if hook != nil {
		hook(target)
	}
	cleanup()
}
`),
			}},
		},
	}

	for _, tc := range passCases {
		t.Run(tc.name, func(t *testing.T) {
			violations, err := checkTypedPin(
				env,
				tc.files,
				pinRule2PackageDirs,
				pinCallAllowList,
				pinValueRefAllowList,
				nil,
				false,
			)
			if err != nil {
				t.Fatalf("checkTypedPin: %v", err)
			}
			if len(violations) > 0 {
				t.Fatalf("expected synthetic fixture to PASS, got violations:\n  %s", strings.Join(violations, "\n  "))
			}
		})
	}
}
