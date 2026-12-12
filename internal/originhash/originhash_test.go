package originhash

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/vhqtvn/vh-agent-harness/internal/safewrite"
)

func TestStore_RoundTripPreservesEntries(t *testing.T) {
	dir := t.TempDir()
	s := New()
	s.OriginHashes[".vh-agent-harness/AGENTS.core.md"] = Digest([]byte("core v1"))
	s.OriginHashes[".opencode/agents/build.md"] = Digest([]byte("agent v1"))

	if err := s.Write(dir); err != nil {
		t.Fatalf("Write: %v", err)
	}

	got, err := Read(dir)
	if err != nil {
		t.Fatalf("Read: %v", err)
	}
	if got == nil {
		t.Fatal("Read returned nil store after a Write")
	}
	if got.SchemaVersion != SchemaVersion {
		t.Errorf("schema version: want %q, got %q", SchemaVersion, got.SchemaVersion)
	}
	if len(got.OriginHashes) != 2 {
		t.Fatalf("entry count: want 2, got %d (%+v)", len(got.OriginHashes), got.OriginHashes)
	}
	for _, rel := range []string{".vh-agent-harness/AGENTS.core.md", ".opencode/agents/build.md"} {
		h, ok := got.Lookup(rel)
		if !ok {
			t.Errorf("Lookup(%q): missing after round-trip", rel)
			continue
		}
		if !strings.HasPrefix(h, DigestPrefix) {
			t.Errorf("Lookup(%q): digest %q missing %q prefix", rel, h, DigestPrefix)
		}
	}
}

func TestStore_MissingFileReturnsNilBootstrap(t *testing.T) {
	dir := t.TempDir() // no store written
	got, err := Read(dir)
	if err != nil {
		t.Fatalf("Read on missing store: want nil error, got %v", err)
	}
	if got != nil {
		t.Fatalf("Read on missing store: want nil store (bootstrap), got %+v", got)
	}
	// Lookup on a nil store must be safe and report "not recorded".
	if h, ok := got.Lookup("anything"); ok || h != "" {
		t.Errorf("Lookup on nil store: want (\"\",false), got (%q,%v)", h, ok)
	}
}

func TestStore_WriteIsDeterministic(t *testing.T) {
	write := func(dir string) string {
		s := New()
		// Insert in non-sorted order to prove Write sorts.
		s.OriginHashes[".opencode/agents/build.md"] = Digest([]byte("b"))
		s.OriginHashes[".vh-agent-harness/AGENTS.core.md"] = Digest([]byte("a"))
		if err := s.Write(dir); err != nil {
			t.Fatalf("Write: %v", err)
		}
		b, err := os.ReadFile(FilePath(dir))
		if err != nil {
			t.Fatalf("ReadFile: %v", err)
		}
		return string(b)
	}
	first := write(t.TempDir())
	second := write(t.TempDir())
	if first != second {
		t.Errorf("origin-hash store is not deterministic across writes:\n--- first ---\n%s\n--- second ---\n%s", first, second)
	}
}

func TestStore_UnsupportedSchemaVersionIsError(t *testing.T) {
	dir := t.TempDir()
	p := FilePath(dir)
	if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(p, []byte(`{"schema_version":"99","origin_hashes":{}}`), 0o644); err != nil {
		t.Fatal(err)
	}
	if _, err := Read(dir); err == nil {
		t.Fatal("Read on unsupported schema_version: want error, got nil")
	}
}

func TestStore_ReadNoFollow_RefusesNonRegular(t *testing.T) {
	runBounded := func(t *testing.T, fn func() error) error {
		t.Helper()
		ch := make(chan error, 1)
		go func() { ch <- fn() }()
		select {
		case err := <-ch:
			return err
		case <-time.After(2 * time.Second):
			t.Fatal("originhash read hung for >2s")
			return nil
		}
	}

	cases := []struct {
		name     string
		wantKind string
		plant    func(t *testing.T, storePath, sentinelDir string) (sentinel, neverCreated string)
	}{
		{
			name:     "fifo_bounded",
			wantKind: "a named pipe",
			plant: func(t *testing.T, storePath, _ string) (string, string) {
				if err := syscall.Mkfifo(storePath, 0o600); err != nil {
					t.Fatalf("mkfifo: %v", err)
				}
				return "", ""
			},
		},
		{
			name:     "symlink",
			wantKind: "a symbolic link",
			plant: func(t *testing.T, storePath, sentinelDir string) (string, string) {
				sentinel := filepath.Join(sentinelDir, "origin-sentinel.json")
				if err := os.WriteFile(sentinel, []byte(`{"schema_version":"1","origin_hashes":{}}`+"\n"), 0o644); err != nil {
					t.Fatalf("write sentinel: %v", err)
				}
				if err := os.Symlink(sentinel, storePath); err != nil {
					t.Fatalf("symlink: %v", err)
				}
				return sentinel, ""
			},
		},
		{
			name:     "directory",
			wantKind: "a directory",
			plant: func(t *testing.T, storePath, _ string) (string, string) {
				if err := os.Mkdir(storePath, 0o755); err != nil {
					t.Fatalf("mkdir: %v", err)
				}
				return "", ""
			},
		},
		{
			name:     "dangling_symlink",
			wantKind: "a symbolic link",
			plant: func(t *testing.T, storePath, sentinelDir string) (string, string) {
				never := filepath.Join(sentinelDir, "origin-never-created.json")
				if err := os.Symlink(never, storePath); err != nil {
					t.Fatalf("dangling symlink: %v", err)
				}
				return "", never
			},
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			dir := t.TempDir()
			sentinelDir := t.TempDir()
			storePath := FilePath(dir)
			if err := os.MkdirAll(filepath.Dir(storePath), 0o755); err != nil {
				t.Fatalf("mkdir dir: %v", err)
			}
			sentinel, neverCreated := tc.plant(t, storePath, sentinelDir)

			for _, reader := range []struct {
				label string
				fn    func(string) (*Store, error)
			}{
				{"ReadNoFollow", ReadNoFollow},
				{"Read", Read},
			} {
				err := runBounded(t, func() error {
					s, rerr := reader.fn(dir)
					if s != nil {
						t.Errorf("%s returned non-nil store on %s", reader.label, tc.name)
					}
					return rerr
				})
				if !errors.Is(err, safewrite.ErrNonRegular) {
					t.Fatalf("%s(%s): expected safewrite.ErrNonRegular, got %v", reader.label, tc.name, err)
				}
				for _, want := range []string{"originhash: read store:", storePath, tc.wantKind, "remove or move the entry aside by hand"} {
					if !strings.Contains(err.Error(), want) {
						t.Fatalf("%s(%s): error %q missing %q", reader.label, tc.name, err.Error(), want)
					}
				}
			}
			if sentinel != "" {
				got, err := os.ReadFile(sentinel)
				if err != nil || string(got) != `{"schema_version":"1","origin_hashes":{}}`+"\n" {
					t.Fatalf("sentinel modified: got %q err=%v", got, err)
				}
			}
			if neverCreated != "" {
				if _, err := os.Lstat(neverCreated); !os.IsNotExist(err) {
					t.Fatalf("dangling symlink target must not be created: %v", err)
				}
			}
		})
	}

	t.Run("absent_control", func(t *testing.T) {
		got, err := ReadNoFollow(t.TempDir())
		if err != nil || got != nil {
			t.Fatalf("ReadNoFollow absent: got (%+v, %v), want (nil, nil)", got, err)
		}
	})

	t.Run("regular_control", func(t *testing.T) {
		dir := t.TempDir()
		s := New()
		s.OriginHashes[".opencode/agents/build.md"] = Digest([]byte("build"))
		if err := s.Write(dir); err != nil {
			t.Fatalf("Write: %v", err)
		}
		got, err := ReadNoFollow(dir)
		if err != nil || got == nil {
			t.Fatalf("ReadNoFollow regular: got (%+v, %v)", got, err)
		}
		if h, ok := got.Lookup(".opencode/agents/build.md"); !ok || h != Digest([]byte("build")) {
			t.Fatalf("ReadNoFollow regular lookup: got (%q, %v)", h, ok)
		}
	})
}
