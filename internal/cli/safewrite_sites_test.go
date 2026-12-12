package cli

import (
	"bytes"
	"encoding/json"
	"errors"
	"net"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/vhqtvn/vh-agent-harness/internal/lineage"
	"github.com/vhqtvn/vh-agent-harness/internal/managedfile"
	"github.com/vhqtvn/vh-agent-harness/internal/originhash"
	"github.com/vhqtvn/vh-agent-harness/internal/proposals"
	"github.com/vhqtvn/vh-agent-harness/internal/renderstate"
	"github.com/vhqtvn/vh-agent-harness/internal/resolver"
	"github.com/vhqtvn/vh-agent-harness/internal/runshape"
	"github.com/vhqtvn/vh-agent-harness/internal/safewrite"
	"github.com/vhqtvn/vh-agent-harness/internal/schema"
	"github.com/vhqtvn/vh-agent-harness/internal/substrate"
)

func plantSentinel(t *testing.T, dir, name string) (string, string) {
	t.Helper()
	p := filepath.Join(dir, name)
	if err := os.WriteFile(p, []byte("sentinel-bytes-"+name+"\n"), 0o644); err != nil {
		t.Fatalf("plant sentinel %s: %v", name, err)
	}
	return p, fileSHA256Hex(t, p)
}

func withFaultHook(t *testing.T, fn func(target string)) {
	t.Helper()
	prev := seamApplyFaultHook
	t.Cleanup(func() { seamApplyFaultHook = prev })
	seamApplyFaultHook = fn
}

func runBoundedTest(t *testing.T, timeout time.Duration, fn func()) {
	t.Helper()
	done := make(chan struct{})
	go func() {
		defer close(done)
		fn()
	}()
	select {
	case <-done:
	case <-time.After(timeout):
		t.Fatalf("operation hung for >%v", timeout)
	}
}

func inodeOfPath(t *testing.T, p string) uint64 {
	t.Helper()
	info, err := os.Lstat(p)
	if err != nil {
		t.Fatalf("lstat %s: %v", p, err)
	}
	st, ok := info.Sys().(*syscall.Stat_t)
	if !ok {
		t.Fatalf("stat_t unavailable on %s", runtime.GOOS)
	}
	return st.Ino
}

func assertEarlierManagedWriteRetained(t *testing.T, root string, report *substrate.ApplyReport, earlierRel string) {
	t.Helper()
	if report == nil {
		t.Fatalf("expected non-nil report carrying partial-success outcomes")
	}
	found := false
	for _, o := range report.Outcomes {
		if o.Path == earlierRel {
			found = true
			if o.WriteState != substrate.WriteSucceeded {
				t.Fatalf("expected earlier managed file %s to be reported WriteSucceeded, got %s (action=%s note=%q)",
					earlierRel, o.WriteState, o.Action, o.Note)
			}
			break
		}
	}
	if !found {
		t.Fatalf("earlier managed file %s missing from report.Outcomes", earlierRel)
	}
	b, err := os.ReadFile(filepath.Join(root, filepath.FromSlash(earlierRel)))
	if err != nil || len(b) == 0 {
		t.Fatalf("earlier managed file %s must remain written on disk after mid-apply refusal: err=%v len=%d", earlierRel, err, len(b))
	}
}

func TestSafewritePerSite_SeamApplyFaultHook(t *testing.T) {
	// W02 managed overwrite: plant link at a mid-alphabet managed path after
	// preflight -> safewrite.Overwrite itself runs and refuses, sentinel
	// unchanged, partial application (nil err from seamApply + stderr warning),
	// GenerationFullyApplied=false, lineage not advanced, actionable Note, and
	// earlier writes remain on disk & reported.
	t.Run("W02_managed_overwrite", func(t *testing.T) {
		root := t.TempDir()
		sentinelDir := t.TempDir()
		sentinel, before := plantSentinel(t, sentinelDir, "w02-managed")
		const earlierRel = ".opencode/agents/build.md"
		const targetRel = ".opencode/repo-configs/allowed-commands.js"
		targetPath := filepath.Join(root, filepath.FromSlash(targetRel))
		withFaultHook(t, func(target string) {
			live := filepath.Join(target, filepath.FromSlash(targetRel))
			_ = os.MkdirAll(filepath.Dir(live), 0o755)
			_ = os.Remove(live)
			_ = os.Symlink(sentinel, live)
		})
		overwriteCalled := false
		var overwriteErr error
		restore := safewrite.SetOverwriteTestHooks(nil, func(p string, err error) {
			if p == targetPath {
				overwriteCalled = true
				overwriteErr = err
			}
		})
		t.Cleanup(restore)

		var report *substrate.ApplyReport
		var err error
		stderr := captureStderr(t, func() {
			report, _, err = seamApply(SeamApplyOptions{
				Target:  root,
				Answers: map[string]string{"project_name": "p", "project_slug": "p", "coordinator_dir": ".local/coordinator"},
			})
		})
		if err != nil {
			t.Fatalf("seamApply unexpected hard error (partial application must stay non-fatal here): %v", err)
		}
		if !overwriteCalled || !errors.Is(overwriteErr, safewrite.ErrNonRegular) {
			t.Fatalf("W02 managed must reach safewrite.Overwrite and fail with ErrNonRegular: called=%v err=%v", overwriteCalled, overwriteErr)
		}
		if got := fileSHA256Hex(t, sentinel); got != before {
			t.Fatalf("W02 managed sentinel modified: %s != %s", got, before)
		}
		if report.GenerationFullyApplied {
			t.Fatalf("expected GenerationFullyApplied=false when managed write refused")
		}
		if report.LineagePath != "" {
			t.Fatalf("lineage must not advance on partial failure; got LineagePath=%q", report.LineagePath)
		}
		if !strings.Contains(stderr, "seam: warning: generation did not fully apply") || !strings.Contains(stderr, targetRel) {
			t.Fatalf("expected stderr partial-apply warning naming %s; got:\n%s", targetRel, stderr)
		}
		foundFailed := false
		for _, o := range report.Outcomes {
			if o.Path == targetRel {
				if o.WriteState != substrate.WriteFailed {
					t.Fatalf("expected WriteFailed for %s, got %s", targetRel, o.WriteState)
				}
				if !strings.Contains(o.Note, "ERROR write:") || !strings.Contains(o.Note, "symbolic link") {
					t.Fatalf("expected actionable refusal Note for %s, got %q", targetRel, o.Note)
				}
				foundFailed = true
			}
		}
		if !foundFailed {
			t.Fatalf("target outcome %s missing from report", targetRel)
		}
		assertEarlierManagedWriteRetained(t, root, report, earlierRel)
	})

	// W02 armed merge (including whitespace-only existing file): must use
	// Overwrite, never Seed -> safewrite.Overwrite runs and refuses, sentinel
	// unchanged, WriteFailed with actionable refusal, warning on stderr,
	// partial successes retained.
	t.Run("W02_armed_merge_whitespace_existing", func(t *testing.T) {
		root := t.TempDir()
		sentinelDir := t.TempDir()
		sentinel := filepath.Join(sentinelDir, "w02-armed")
		if err := os.WriteFile(sentinel, []byte("   \n"), 0o644); err != nil {
			t.Fatalf("plant whitespace sentinel: %v", err)
		}
		before := fileSHA256Hex(t, sentinel)
		const earlierRel = ".opencode/agents/build.md"
		const armedRel = ".vh-agent-harness/vh-harness-profile.yml"
		armedPath := filepath.Join(root, filepath.FromSlash(armedRel))
		if err := os.MkdirAll(filepath.Dir(armedPath), 0o755); err != nil {
			t.Fatalf("mkdir: %v", err)
		}
		if err := os.WriteFile(armedPath, []byte("   \n  \n"), 0o644); err != nil {
			t.Fatalf("write whitespace armed file: %v", err)
		}
		withFaultHook(t, func(target string) {
			_ = os.Remove(armedPath)
			_ = os.Symlink(sentinel, armedPath)
		})
		overwriteCalled := false
		var overwriteErr error
		restore := safewrite.SetOverwriteTestHooks(nil, func(p string, err error) {
			if p == armedPath {
				overwriteCalled = true
				overwriteErr = err
			}
		})
		t.Cleanup(restore)

		var report *substrate.ApplyReport
		var err error
		stderr := captureStderr(t, func() {
			report, _, err = seamApply(SeamApplyOptions{
				Target:  root,
				Answers: map[string]string{"project_name": "p", "project_slug": "p", "coordinator_dir": ".local/coordinator"},
			})
		})
		if err != nil {
			t.Fatalf("seamApply unexpected hard error: %v", err)
		}
		if !overwriteCalled || !errors.Is(overwriteErr, safewrite.ErrNonRegular) {
			t.Fatalf("W02 armed whitespace-existing must reach safewrite.Overwrite and fail with ErrNonRegular: called=%v err=%v", overwriteCalled, overwriteErr)
		}
		if got := fileSHA256Hex(t, sentinel); got != before {
			t.Fatalf("W02 armed sentinel modified: %s != %s", got, before)
		}
		if report.GenerationFullyApplied {
			t.Fatalf("expected GenerationFullyApplied=false when armed merge refused")
		}
		if !strings.Contains(stderr, "seam: warning: generation did not fully apply") || !strings.Contains(stderr, armedRel) {
			t.Fatalf("expected stderr warning naming %s; got:\n%s", armedRel, stderr)
		}
		foundFailed := false
		for _, o := range report.Outcomes {
			if o.Path == armedRel {
				if o.Action != substrate.ActionArmedMerged || o.WriteState != substrate.WriteFailed {
					t.Fatalf("expected ActionArmedMerged+WriteFailed for %s (armed merge must use Overwrite, not Seed); got %+v", armedRel, o)
				}
				if !strings.Contains(o.Note, "ERROR write:") || !strings.Contains(o.Note, "symbolic link") {
					t.Fatalf("expected actionable refusal Note for %s, got %q", armedRel, o.Note)
				}
				foundFailed = true
			}
		}
		if !foundFailed {
			t.Fatalf("expected outcome for %s", armedRel)
		}
		assertEarlierManagedWriteRetained(t, root, report, earlierRel)
	})

	// W02 armed merge overwrite after re-derivation: when a real partial
	// profile passes BOTH planArmed and writeArmedManaged's re-derivation read,
	// planting a symlink at the moment safewrite.Overwrite opens the path proves
	// Overwrite itself refuses on the non-absent merge branch as well.
	t.Run("W02_armed_merge_overwrite_after_rederive", func(t *testing.T) {
		root := t.TempDir()
		sentinelDir := t.TempDir()
		sentinel, before := plantSentinel(t, sentinelDir, "w02-armed-overwrite")
		const earlierRel = ".opencode/agents/build.md"
		const armedRel = ".vh-agent-harness/vh-harness-profile.yml"
		armedPath := filepath.Join(root, filepath.FromSlash(armedRel))
		if err := os.MkdirAll(filepath.Dir(armedPath), 0o755); err != nil {
			t.Fatalf("mkdir: %v", err)
		}
		if err := os.WriteFile(armedPath, []byte("profile: minimal\nmodules: [core]\n"), 0o644); err != nil {
			t.Fatalf("seed partial profile: %v", err)
		}
		overwriteCalled := false
		var overwriteErr error
		restore := safewrite.SetOverwriteTestHooks(
			func(p string) {
				if p == armedPath {
					if err := os.Remove(armedPath); err != nil {
						t.Fatalf("remove armed file: %v", err)
					}
					if err := os.Symlink(sentinel, armedPath); err != nil {
						t.Fatalf("symlink armed path: %v", err)
					}
				}
			},
			func(p string, err error) {
				if p == armedPath {
					overwriteCalled = true
					overwriteErr = err
				}
			},
		)
		t.Cleanup(restore)

		var report *substrate.ApplyReport
		var err error
		stderr := captureStderr(t, func() {
			report, _, err = seamApply(SeamApplyOptions{
				Target:  root,
				Answers: map[string]string{"project_name": "p", "project_slug": "p", "coordinator_dir": ".local/coordinator"},
			})
		})
		if err != nil {
			t.Fatalf("seamApply unexpected hard error: %v", err)
		}
		if !overwriteCalled || !errors.Is(overwriteErr, safewrite.ErrNonRegular) {
			t.Fatalf("W02 armed merge must reach safewrite.Overwrite and fail with ErrNonRegular: called=%v err=%v", overwriteCalled, overwriteErr)
		}
		if got := fileSHA256Hex(t, sentinel); got != before {
			t.Fatalf("W02 armed overwrite sentinel modified: %s != %s", got, before)
		}
		if report.GenerationFullyApplied || report.LineagePath != "" {
			t.Fatalf("expected partial failure without lineage advance: fully=%v lineage=%q", report.GenerationFullyApplied, report.LineagePath)
		}
		if !strings.Contains(stderr, "seam: warning: generation did not fully apply") || !strings.Contains(stderr, armedRel) {
			t.Fatalf("expected stderr warning naming %s; got:\n%s", armedRel, stderr)
		}
		foundFailed := false
		for _, o := range report.Outcomes {
			if o.Path == armedRel {
				if o.Action != substrate.ActionArmedMerged || o.WriteState != substrate.WriteFailed {
					t.Fatalf("expected ActionArmedMerged+WriteFailed for %s, got %+v", armedRel, o)
				}
				if !strings.Contains(o.Note, "ERROR write:") || !strings.Contains(o.Note, "symbolic link") {
					t.Fatalf("expected actionable Overwrite refusal Note for %s, got %q", armedRel, o.Note)
				}
				foundFailed = true
			}
		}
		if !foundFailed {
			t.Fatalf("expected outcome for %s", armedRel)
		}
		assertEarlierManagedWriteRetained(t, root, report, earlierRel)
	})

	// W02 armed merge re-derivation live read (internal/substrate/apply.go
	// writeArmedManaged): when an existing regular armed file needs a real
	// schema merge (non-absent), planArmed reads it cleanly, then the entry is
	// swapped to a FIFO or symlink right before writeArmedManaged re-reads
	// livePath via safewrite.ReadRegularNoFollow. A FIFO must never block the
	// read (bounded goroutine with timeout), a symlink must never be followed
	// (sentinel unchanged), both refuse with an actionable WriteFailed error,
	// lineage does not advance, and earlier managed writes remain on disk.
	t.Run("W02_armed_merge_rederive_fifo_bounded", func(t *testing.T) {
		root := t.TempDir()
		const earlierRel = ".opencode/agents/build.md"
		const armedRel = ".vh-agent-harness/vh-harness-profile.yml"
		armedPath := filepath.Join(root, filepath.FromSlash(armedRel))
		if err := os.MkdirAll(filepath.Dir(armedPath), 0o755); err != nil {
			t.Fatalf("mkdir: %v", err)
		}
		// Partial valid profile missing defaults -> planArmed returns a real
		// non-absent ActionArmedMerged so writeArmedManaged enters the
		// re-derivation read branch.
		if err := os.WriteFile(armedPath, []byte("profile: minimal\nmodules: [core]\n"), 0o644); err != nil {
			t.Fatalf("seed partial profile: %v", err)
		}
		afterPreflight := false
		withFaultHook(t, func(target string) {
			afterPreflight = true
		})
		readCalls := 0
		var readErr error
		restore := safewrite.SetReadRegularTestHooks(
			func(p string) {
				if !afterPreflight || p != armedPath {
					return
				}
				readCalls++
				// After seamApplyFaultHook fires, call #1 is live planArmed and
				// call #2 is writeArmedManaged's armed-merge re-derivation read
				// immediately before safewrite.Overwrite.
				if readCalls == 2 {
					if err := os.Remove(armedPath); err != nil {
						t.Fatalf("remove armed file: %v", err)
					}
					if err := syscall.Mkfifo(armedPath, 0o600); err != nil {
						t.Fatalf("mkfifo armed path: %v", err)
					}
				}
			},
			func(p string, err error) {
				if afterPreflight && p == armedPath && readCalls == 2 {
					readErr = err
				}
			},
		)
		t.Cleanup(restore)

		var report *substrate.ApplyReport
		var err error
		var stderr string
		runBoundedTest(t, 2*time.Second, func() {
			stderr = captureStderr(t, func() {
				report, _, err = seamApply(SeamApplyOptions{
					Target:  root,
					Answers: map[string]string{"project_name": "p", "project_slug": "p", "coordinator_dir": ".local/coordinator"},
				})
			})
		})
		if err != nil {
			t.Fatalf("seamApply unexpected hard error: %v", err)
		}
		if readCalls < 2 || !errors.Is(readErr, safewrite.ErrNonRegular) {
			t.Fatalf("fixture guard: expected >=2 post-preflight ReadRegularNoFollow calls on %s with call #2 returning ErrNonRegular, got calls=%d err=%v", armedRel, readCalls, readErr)
		}
		if report.GenerationFullyApplied {
			t.Fatalf("expected GenerationFullyApplied=false when armed-merge re-derive read refused FIFO")
		}
		if report.LineagePath != "" {
			t.Fatalf("lineage must not advance on armed-merge FIFO refusal; got %q", report.LineagePath)
		}
		if !strings.Contains(stderr, "seam: warning: generation did not fully apply") || !strings.Contains(stderr, armedRel) {
			t.Fatalf("expected stderr warning naming %s; got:\n%s", armedRel, stderr)
		}
		foundFailed := false
		for _, o := range report.Outcomes {
			if o.Path == armedRel {
				if o.Action != substrate.ActionArmedMerged || o.WriteState != substrate.WriteFailed {
					t.Fatalf("expected ActionArmedMerged+WriteFailed for %s, got %+v", armedRel, o)
				}
				for _, want := range []string{"ERROR reading live armed file:", "a named pipe", "remove or move the entry aside by hand"} {
					if !strings.Contains(o.Note, want) {
						t.Fatalf("expected actionable FIFO refusal Note containing %q for %s, got %q", want, armedRel, o.Note)
					}
				}
				foundFailed = true
			}
		}
		if !foundFailed {
			t.Fatalf("expected outcome for %s", armedRel)
		}
		if info, lerr := os.Lstat(armedPath); lerr != nil || info.Mode()&os.ModeNamedPipe == 0 {
			t.Fatalf("FIFO must remain intact: info=%v err=%v", info, lerr)
		}
		assertEarlierManagedWriteRetained(t, root, report, earlierRel)
	})

	t.Run("W02_armed_merge_rederive_symlink", func(t *testing.T) {
		root := t.TempDir()
		sentinelDir := t.TempDir()
		sentinel := filepath.Join(sentinelDir, "w02-armed-rederive-sentinel.yml")
		if err := os.WriteFile(sentinel, []byte("profile: coordination\nmodules: [core]\n"), 0o644); err != nil {
			t.Fatalf("plant sentinel: %v", err)
		}
		before := fileSHA256Hex(t, sentinel)
		const earlierRel = ".opencode/agents/build.md"
		const armedRel = ".vh-agent-harness/vh-harness-profile.yml"
		armedPath := filepath.Join(root, filepath.FromSlash(armedRel))
		if err := os.MkdirAll(filepath.Dir(armedPath), 0o755); err != nil {
			t.Fatalf("mkdir: %v", err)
		}
		if err := os.WriteFile(armedPath, []byte("profile: minimal\nmodules: [core]\n"), 0o644); err != nil {
			t.Fatalf("seed partial profile: %v", err)
		}
		afterPreflight := false
		withFaultHook(t, func(target string) {
			afterPreflight = true
		})
		readCalls := 0
		var readErr error
		restore := safewrite.SetReadRegularTestHooks(
			func(p string) {
				if !afterPreflight || p != armedPath {
					return
				}
				readCalls++
				// After seamApplyFaultHook fires, call #1 is live planArmed and
				// call #2 is writeArmedManaged's re-derivation read.
				if readCalls == 2 {
					if err := os.Remove(armedPath); err != nil {
						t.Fatalf("remove armed file: %v", err)
					}
					if err := os.Symlink(sentinel, armedPath); err != nil {
						t.Fatalf("symlink armed path: %v", err)
					}
				}
			},
			func(p string, err error) {
				if afterPreflight && p == armedPath && readCalls == 2 {
					readErr = err
				}
			},
		)
		t.Cleanup(restore)

		var report *substrate.ApplyReport
		var err error
		stderr := captureStderr(t, func() {
			report, _, err = seamApply(SeamApplyOptions{
				Target:  root,
				Answers: map[string]string{"project_name": "p", "project_slug": "p", "coordinator_dir": ".local/coordinator"},
			})
		})
		if err != nil {
			t.Fatalf("seamApply unexpected hard error: %v", err)
		}
		if readCalls < 2 || !errors.Is(readErr, safewrite.ErrNonRegular) {
			t.Fatalf("fixture guard: expected >=2 post-preflight ReadRegularNoFollow calls on %s with call #2 returning ErrNonRegular, got calls=%d err=%v", armedRel, readCalls, readErr)
		}
		if got := fileSHA256Hex(t, sentinel); got != before {
			t.Fatalf("armed-merge re-derive symlink sentinel modified: %s != %s", got, before)
		}
		if report.GenerationFullyApplied {
			t.Fatalf("expected GenerationFullyApplied=false when armed-merge re-derive read refused symlink")
		}
		if report.LineagePath != "" {
			t.Fatalf("lineage must not advance on armed-merge symlink refusal; got %q", report.LineagePath)
		}
		if !strings.Contains(stderr, "seam: warning: generation did not fully apply") || !strings.Contains(stderr, armedRel) {
			t.Fatalf("expected stderr warning naming %s; got:\n%s", armedRel, stderr)
		}
		foundFailed := false
		for _, o := range report.Outcomes {
			if o.Path == armedRel {
				if o.Action != substrate.ActionArmedMerged || o.WriteState != substrate.WriteFailed {
					t.Fatalf("expected ActionArmedMerged+WriteFailed for %s, got %+v", armedRel, o)
				}
				for _, want := range []string{"ERROR reading live armed file:", "a symbolic link", "remove or move the entry aside by hand"} {
					if !strings.Contains(o.Note, want) {
						t.Fatalf("expected actionable symlink refusal Note containing %q for %s, got %q", want, armedRel, o.Note)
					}
				}
				foundFailed = true
			}
		}
		if !foundFailed {
			t.Fatalf("expected outcome for %s", armedRel)
		}
		if info, lerr := os.Lstat(armedPath); lerr != nil || info.Mode()&os.ModeSymlink == 0 {
			t.Fatalf("symlink must remain intact: info=%v err=%v", info, lerr)
		}
		assertEarlierManagedWriteRetained(t, root, report, earlierRel)
	})

	// Also prove that a FIFO swapped in between preflight and planArmed (via
	// seamApplyFaultHook) neither blocks planArmed nor writes through the FIFO,
	// reaching both ReadRegularNoFollow (planArmed) and Overwrite (writeArmedManaged).
	t.Run("W02_armed_merge_post_preflight_fifo_bounded", func(t *testing.T) {
		root := t.TempDir()
		const earlierRel = ".opencode/agents/build.md"
		const armedRel = ".vh-agent-harness/vh-harness-profile.yml"
		armedPath := filepath.Join(root, filepath.FromSlash(armedRel))
		if err := os.MkdirAll(filepath.Dir(armedPath), 0o755); err != nil {
			t.Fatalf("mkdir: %v", err)
		}
		if err := os.WriteFile(armedPath, []byte("profile: minimal\nmodules: [core]\n"), 0o644); err != nil {
			t.Fatalf("seed partial profile: %v", err)
		}
		afterPreflight := false
		withFaultHook(t, func(target string) {
			afterPreflight = true
			_ = os.Remove(armedPath)
			if err := syscall.Mkfifo(armedPath, 0o600); err != nil {
				t.Fatalf("mkfifo armed path: %v", err)
			}
		})
		readCalled := false
		var readErr error
		restoreRead := safewrite.SetReadRegularTestHooks(nil, func(p string, err error) {
			if afterPreflight && p == armedPath {
				readCalled = true
				readErr = err
			}
		})
		t.Cleanup(restoreRead)
		overwriteCalled := false
		var overwriteErr error
		restoreWrite := safewrite.SetOverwriteTestHooks(nil, func(p string, err error) {
			if p == armedPath {
				overwriteCalled = true
				overwriteErr = err
			}
		})
		t.Cleanup(restoreWrite)

		var report *substrate.ApplyReport
		var err error
		runBoundedTest(t, 2*time.Second, func() {
			captureStderr(t, func() {
				report, _, err = seamApply(SeamApplyOptions{
					Target:  root,
					Answers: map[string]string{"project_name": "p", "project_slug": "p", "coordinator_dir": ".local/coordinator"},
				})
			})
		})
		if err != nil {
			t.Fatalf("seamApply unexpected hard error: %v", err)
		}
		if !readCalled || !errors.Is(readErr, safewrite.ErrNonRegular) {
			t.Fatalf("expected post-preflight ReadRegularNoFollow to refuse FIFO: called=%v err=%v", readCalled, readErr)
		}
		if !overwriteCalled || !errors.Is(overwriteErr, safewrite.ErrNonRegular) {
			t.Fatalf("expected safewrite.Overwrite to refuse FIFO: called=%v err=%v", overwriteCalled, overwriteErr)
		}
		if report.GenerationFullyApplied {
			t.Fatalf("expected GenerationFullyApplied=false when armed-merge encountered post-preflight FIFO")
		}
		foundFailed := false
		for _, o := range report.Outcomes {
			if o.Path == armedRel {
				if o.Action != substrate.ActionArmedMerged || o.WriteState != substrate.WriteFailed {
					t.Fatalf("expected ActionArmedMerged+WriteFailed for %s, got %+v", armedRel, o)
				}
				if !strings.Contains(o.Note, "ERROR write:") || !strings.Contains(o.Note, "a named pipe") {
					t.Fatalf("expected actionable FIFO refusal Note for %s, got %q", armedRel, o.Note)
				}
				foundFailed = true
			}
		}
		if !foundFailed {
			t.Fatalf("expected outcome for %s", armedRel)
		}
		assertEarlierManagedWriteRetained(t, root, report, earlierRel)
	})

	// W02 true project seed: prove the exclusive-create normal-skip transition
	// itself (safewrite.Seed O_CREAT|O_EXCL -> EEXIST -> (false, nil) ->
	// apply.go ActionProjectPreserved / WriteNotAttempted) for both a racing
	// regular file and a racing symlink, rather than stopping at planOutcome.
	t.Run("W02_project_seed_normal_skip", func(t *testing.T) {
		const seedRel = "CLAUDE.md"
		const raceTransitionNote = "project_owned; already exists (preserved)"

		t.Run("regular_file_race_transition", func(t *testing.T) {
			root := t.TempDir()
			live := filepath.Join(root, seedRel)
			const wantBody = "raced-regular-w02\n"
			var inoBefore uint64
			seedCalled, seedCreated := false, true
			var seedErr error
			restore := safewrite.SetSeedTestHooks(
				func(p string) {
					if p == live {
						if err := os.WriteFile(live, []byte(wantBody), 0o600); err != nil {
							t.Fatalf("plant racing regular file: %v", err)
						}
						inoBefore = inodeOfPath(t, live)
					}
				},
				func(p string, created bool, err error) {
					if p == live {
						seedCalled = true
						seedCreated = created
						seedErr = err
					}
				},
			)
			t.Cleanup(restore)

			var report *substrate.ApplyReport
			var err error
			stderr := captureStderr(t, func() {
				report, _, err = seamApply(SeamApplyOptions{
					Target:  root,
					Answers: map[string]string{"project_name": "p", "project_slug": "p", "coordinator_dir": ".local/coordinator"},
				})
			})
			if err != nil {
				t.Fatalf("seamApply unexpected error: %v", err)
			}
			if !seedCalled || seedCreated || seedErr != nil {
				t.Fatalf("W02 exclusive-create normal-skip transition did not run: called=%v created=%v err=%v", seedCalled, seedCreated, seedErr)
			}
			if !report.GenerationFullyApplied {
				t.Fatalf("W02 seed normal skip must not fail generation; stderr:\n%s", stderr)
			}
			if got, rerr := os.ReadFile(live); rerr != nil || string(got) != wantBody {
				t.Fatalf("W02 racing regular file bytes changed: got %q err=%v want %q", got, rerr, wantBody)
			}
			if inoAfter := inodeOfPath(t, live); inoAfter != inoBefore {
				t.Fatalf("W02 racing regular file inode changed: before=%d after=%d", inoBefore, inoAfter)
			}
			if info, lerr := os.Lstat(live); lerr != nil || info.Mode().Perm() != 0o600 {
				t.Fatalf("W02 racing regular file mode changed: info=%v err=%v", info, lerr)
			}
			found := false
			for _, o := range report.Outcomes {
				if o.Path == seedRel {
					found = true
					if o.Action != substrate.ActionProjectPreserved || o.WriteState != substrate.WriteNotAttempted || o.Note != raceTransitionNote {
						t.Fatalf("W02 seed race expected ActionProjectPreserved/WriteNotAttempted/Note=%q, got %+v", raceTransitionNote, o)
					}
				}
			}
			if !found {
				t.Fatalf("seed outcome %s missing from report", seedRel)
			}
		})

		t.Run("symlink_race_transition", func(t *testing.T) {
			root := t.TempDir()
			sentinelDir := t.TempDir()
			sentinel, before := plantSentinel(t, sentinelDir, "w02-seed")
			live := filepath.Join(root, seedRel)
			seedCalled, seedCreated := false, true
			var seedErr error
			restore := safewrite.SetSeedTestHooks(
				func(p string) {
					if p == live {
						if err := os.Symlink(sentinel, live); err != nil {
							t.Fatalf("plant racing symlink: %v", err)
						}
					}
				},
				func(p string, created bool, err error) {
					if p == live {
						seedCalled = true
						seedCreated = created
						seedErr = err
					}
				},
			)
			t.Cleanup(restore)

			report, _, err := seamApply(SeamApplyOptions{
				Target:  root,
				Answers: map[string]string{"project_name": "p", "project_slug": "p", "coordinator_dir": ".local/coordinator"},
			})
			if err != nil {
				t.Fatalf("seamApply unexpected error: %v", err)
			}
			if !seedCalled || seedCreated || seedErr != nil {
				t.Fatalf("W02 symlink exclusive-create normal-skip transition did not run: called=%v created=%v err=%v", seedCalled, seedCreated, seedErr)
			}
			if !report.GenerationFullyApplied {
				t.Fatalf("W02 seed normal skip must not fail generation")
			}
			if got := fileSHA256Hex(t, sentinel); got != before {
				t.Fatalf("W02 seed sentinel modified: %s != %s", got, before)
			}
			if info, lerr := os.Lstat(live); lerr != nil || info.Mode()&os.ModeSymlink == 0 {
				t.Fatalf("W02 planted link must remain untouched: info=%v err=%v", info, lerr)
			}
			found := false
			for _, o := range report.Outcomes {
				if o.Path == seedRel {
					found = true
					if o.Action != substrate.ActionProjectPreserved || o.WriteState != substrate.WriteNotAttempted || o.Note != raceTransitionNote {
						t.Fatalf("W02 symlink race expected ActionProjectPreserved/WriteNotAttempted/Note=%q, got %+v", raceTransitionNote, o)
					}
				}
			}
			if !found {
				t.Fatalf("seed outcome %s missing from report", seedRel)
			}
		})

		t.Run("dangling_symlink_via_fault_hook", func(t *testing.T) {
			root := t.TempDir()
			sentinelDir := t.TempDir()
			neverCreated := filepath.Join(sentinelDir, "never-created-w02.md")
			live := filepath.Join(root, seedRel)
			withFaultHook(t, func(target string) {
				_ = os.Remove(filepath.Join(target, seedRel))
				_ = os.Symlink(neverCreated, filepath.Join(target, seedRel))
			})
			seedCalled, seedCreated := false, true
			var seedErr error
			restore := safewrite.SetSeedTestHooks(nil, func(p string, created bool, err error) {
				if p == live {
					seedCalled = true
					seedCreated = created
					seedErr = err
				}
			})
			t.Cleanup(restore)

			report, _, err := seamApply(SeamApplyOptions{
				Target:  root,
				Answers: map[string]string{"project_name": "p", "project_slug": "p", "coordinator_dir": ".local/coordinator"},
			})
			if err != nil {
				t.Fatalf("seamApply unexpected error: %v", err)
			}
			if !seedCalled || seedCreated || seedErr != nil {
				t.Fatalf("W02 dangling symlink exclusive-create normal-skip did not run: called=%v created=%v err=%v", seedCalled, seedCreated, seedErr)
			}
			if !report.GenerationFullyApplied {
				t.Fatalf("W02 seed normal skip must not fail generation")
			}
			if _, statErr := os.Lstat(neverCreated); !os.IsNotExist(statErr) {
				t.Fatalf("W02 dangling link target must not be created: %v", statErr)
			}
			for _, o := range report.Outcomes {
				if o.Path == seedRel {
					if o.Action != substrate.ActionProjectPreserved || o.WriteState != substrate.WriteNotAttempted || o.Note != raceTransitionNote {
						t.Fatalf("W02 dangling symlink expected ActionProjectPreserved/WriteNotAttempted/Note=%q, got %+v", raceTransitionNote, o)
					}
				}
			}
		})
	})

	// W06 lineage prior-read guard (renamed from W06_lineage): planting a link
	// via seamApplyFaultHook stops at apply.go:355's lineage.ReadNoFollow guard
	// BEFORE lin.Write (safewrite.Overwrite) runs. This test explicitly pins
	// that guard (readCalled && !overwriteCalled); W06_lineage_overwrite below
	// exercises safewrite.Overwrite itself after the read guard passes.
	t.Run("W06_lineage_prior_read_guard", func(t *testing.T) {
		root := t.TempDir()
		sentinelDir := t.TempDir()
		sentinel, before := plantSentinel(t, sentinelDir, "w06-lineage-guard")
		const earlierRel = ".opencode/agents/build.md"
		lp := lineage.FilePath(root)
		afterPreflight := false
		withFaultHook(t, func(target string) {
			afterPreflight = true
			_ = os.MkdirAll(filepath.Dir(lp), 0o755)
			_ = os.Remove(lp)
			_ = os.Symlink(sentinel, lp)
		})
		readCalled := false
		var readErr error
		restoreRead := safewrite.SetReadRegularTestHooks(nil, func(p string, err error) {
			if afterPreflight && p == lp {
				readCalled = true
				readErr = err
			}
		})
		t.Cleanup(restoreRead)
		overwriteCalled := false
		restoreWrite := safewrite.SetOverwriteTestHooks(nil, func(p string, _ error) {
			if p == lp {
				overwriteCalled = true
			}
		})
		t.Cleanup(restoreWrite)

		report, _, err := seamApply(SeamApplyOptions{
			Target:  root,
			Answers: map[string]string{"project_name": "p", "project_slug": "p", "coordinator_dir": ".local/coordinator"},
		})
		if err == nil {
			t.Fatalf("expected hard error when lineage.yml is a symlink")
		}
		if !readCalled || !errors.Is(readErr, safewrite.ErrNonRegular) {
			t.Fatalf("expected prior-lineage ReadRegularNoFollow to run and return ErrNonRegular: called=%v err=%v", readCalled, readErr)
		}
		if overwriteCalled {
			t.Fatalf("guard test expected prior-lineage read to stop before safewrite.Overwrite")
		}
		if !errors.Is(err, safewrite.ErrNonRegular) {
			t.Fatalf("expected error wrapping safewrite.ErrNonRegular, got %v", err)
		}
		for _, want := range []string{"write lineage: read prior lineage:", "symbolic link", "remove or move the entry aside by hand"} {
			if !strings.Contains(err.Error(), want) {
				t.Fatalf("expected W06 prior-read guard error to contain %q; got %v", want, err)
			}
		}
		if got := fileSHA256Hex(t, sentinel); got != before {
			t.Fatalf("W06 lineage sentinel modified: %s != %s", got, before)
		}
		assertEarlierManagedWriteRetained(t, root, report, earlierRel)
	})

	// W06 lineage Overwrite: let apply.go:355's lineage.ReadNoFollow pass
	// legitimately (absent lineage), then plant a symlink, bounded FIFO, or
	// directory at the exact moment lin.Write calls safewrite.Overwrite. Proves
	// safewrite.Overwrite itself runs and refuses with HARD ERROR from
	// seamApply (without "read prior lineage:"), sentinel unchanged, and
	// earlier managed writes retained.
	t.Run("W06_lineage_overwrite", func(t *testing.T) {
		const earlierRel = ".opencode/agents/build.md"
		cases := []struct {
			name     string
			wantKind string
			plant    func(t *testing.T, lp, sentinel string)
			check    func(t *testing.T, lp string)
		}{
			{
				name:     "symlink",
				wantKind: "a symbolic link",
				plant: func(t *testing.T, lp, sentinel string) {
					_ = os.Remove(lp)
					if err := os.Symlink(sentinel, lp); err != nil {
						t.Fatalf("symlink lineage: %v", err)
					}
				},
				check: func(t *testing.T, lp string) {
					if info, err := os.Lstat(lp); err != nil || info.Mode()&os.ModeSymlink == 0 {
						t.Fatalf("lineage symlink must remain intact: info=%v err=%v", info, err)
					}
				},
			},
			{
				name:     "fifo_bounded",
				wantKind: "a named pipe",
				plant: func(t *testing.T, lp, _ string) {
					_ = os.Remove(lp)
					if err := syscall.Mkfifo(lp, 0o600); err != nil {
						t.Fatalf("mkfifo lineage: %v", err)
					}
				},
				check: func(t *testing.T, lp string) {
					if info, err := os.Lstat(lp); err != nil || info.Mode()&os.ModeNamedPipe == 0 {
						t.Fatalf("lineage FIFO must remain intact: info=%v err=%v", info, err)
					}
				},
			},
			{
				name:     "directory",
				wantKind: "a directory",
				plant: func(t *testing.T, lp, _ string) {
					_ = os.Remove(lp)
					if err := os.Mkdir(lp, 0o755); err != nil {
						t.Fatalf("mkdir lineage: %v", err)
					}
				},
				check: func(t *testing.T, lp string) {
					if info, err := os.Lstat(lp); err != nil || !info.IsDir() {
						t.Fatalf("lineage directory must remain intact: info=%v err=%v", info, err)
					}
				},
			},
		}
		for _, tc := range cases {
			t.Run(tc.name, func(t *testing.T) {
				root := t.TempDir()
				sentinelDir := t.TempDir()
				sentinel, before := plantSentinel(t, sentinelDir, "w06-overwrite-"+tc.name)
				lp := lineage.FilePath(root)
				overwriteCalled := false
				var overwriteErr error
				restore := safewrite.SetOverwriteTestHooks(
					func(p string) {
						if p == lp {
							tc.plant(t, lp, sentinel)
						}
					},
					func(p string, err error) {
						if p == lp {
							overwriteCalled = true
							overwriteErr = err
						}
					},
				)
				t.Cleanup(restore)

				var report *substrate.ApplyReport
				var err error
				runBoundedTest(t, 5*time.Second, func() {
					report, _, err = seamApply(SeamApplyOptions{
						Target:  root,
						Answers: map[string]string{"project_name": "p", "project_slug": "p", "coordinator_dir": ".local/coordinator"},
					})
				})
				if !overwriteCalled || !errors.Is(overwriteErr, safewrite.ErrNonRegular) {
					t.Fatalf("W06 must reach safewrite.Overwrite and fail with ErrNonRegular: called=%v err=%v", overwriteCalled, overwriteErr)
				}
				if err == nil || !errors.Is(err, safewrite.ErrNonRegular) {
					t.Fatalf("expected hard error wrapping safewrite.ErrNonRegular, got %v", err)
				}
				if strings.Contains(err.Error(), "read prior lineage:") {
					t.Fatalf("W06 overwrite test must fail in lin.Write, not in read prior lineage: %v", err)
				}
				for _, want := range []string{"write lineage:", lp, tc.wantKind, "remove or move the entry aside by hand"} {
					if !strings.Contains(err.Error(), want) {
						t.Fatalf("expected W06 overwrite error to contain %q; got %v", want, err)
					}
				}
				if report.LineagePath != "" {
					t.Fatalf("expected empty LineagePath on lin.Write refusal, got %q", report.LineagePath)
				}
				if got := fileSHA256Hex(t, sentinel); got != before {
					t.Fatalf("W06 overwrite sentinel modified: %s != %s", got, before)
				}
				tc.check(t, lp)
				assertEarlierManagedWriteRetained(t, root, report, earlierRel)
			})
		}
	})

	// W08 proposals ledger: driven on its real caller path through seamApply +
	// seamApplyFaultHook by seeding an armed-profile conflict (ActionArmedProposal).
	// Proves safewrite.Append itself runs and returns ErrNonRegular for symlink,
	// bounded FIFO, and directory; caller policy preserved: WARNING on stderr
	// (non-fatal, err == nil), sentinel unchanged, managed writes retained.
	t.Run("W08_proposals_ledger_caller_path", func(t *testing.T) {
		const earlierRel = ".opencode/agents/build.md"
		conflictProfile := []byte("profile: experimental\nmodules: [core]\nfeatures:\n  backlog: false\noverlays: []\npolicy_packs: []\n")
		cases := []struct {
			name     string
			wantKind string
			plant    func(t *testing.T, lp, sentinel string)
		}{
			{
				name:     "symlink",
				wantKind: "a symbolic link",
				plant: func(t *testing.T, lp, sentinel string) {
					_ = os.MkdirAll(filepath.Dir(lp), 0o755)
					_ = os.Remove(lp)
					if err := os.Symlink(sentinel, lp); err != nil {
						t.Fatalf("symlink proposals ledger: %v", err)
					}
				},
			},
			{
				name:     "fifo_bounded",
				wantKind: "a named pipe",
				plant: func(t *testing.T, lp, _ string) {
					_ = os.MkdirAll(filepath.Dir(lp), 0o755)
					_ = os.Remove(lp)
					if err := syscall.Mkfifo(lp, 0o600); err != nil {
						t.Fatalf("mkfifo proposals ledger: %v", err)
					}
				},
			},
			{
				name:     "directory",
				wantKind: "a directory",
				plant: func(t *testing.T, lp, _ string) {
					_ = os.MkdirAll(filepath.Dir(lp), 0o755)
					_ = os.Remove(lp)
					if err := os.Mkdir(lp, 0o755); err != nil {
						t.Fatalf("mkdir proposals ledger: %v", err)
					}
				},
			},
		}
		for _, tc := range cases {
			t.Run(tc.name, func(t *testing.T) {
				root := t.TempDir()
				sentinelDir := t.TempDir()
				sentinel, before := plantSentinel(t, sentinelDir, "w08-proposals-"+tc.name)
				profilePath := filepath.Join(root, ".vh-agent-harness", "vh-harness-profile.yml")
				if err := os.MkdirAll(filepath.Dir(profilePath), 0o755); err != nil {
					t.Fatalf("mkdir profile dir: %v", err)
				}
				// An unknown profile enum triggers schema.OutcomePropose -> ActionArmedProposal
				// -> seamApply appends to proposals.jsonl.
				if err := os.WriteFile(profilePath, conflictProfile, 0o644); err != nil {
					t.Fatalf("write conflict profile: %v", err)
				}
				lp := proposals.FilePath(root)
				withFaultHook(t, func(target string) {
					tc.plant(t, lp, sentinel)
				})
				appendCalled := false
				appendWritten := -1
				var appendErr error
				restore := safewrite.SetAppendTestHooks(nil, func(p string, written int, err error) {
					if p == lp {
						appendCalled = true
						appendWritten = written
						appendErr = err
					}
				})
				t.Cleanup(restore)

				var report *substrate.ApplyReport
				var err error
				var stderr string
				runBoundedTest(t, 5*time.Second, func() {
					stderr = captureStderr(t, func() {
						report, _, err = seamApply(SeamApplyOptions{
							Target:  root,
							Answers: map[string]string{"project_name": "p", "project_slug": "p", "coordinator_dir": ".local/coordinator"},
						})
					})
				})
				if err != nil {
					t.Fatalf("W08 caller policy is warning-only (non-fatal); got hard error: %v", err)
				}
				if len(report.Proposals) == 0 {
					t.Fatalf("fixture guard: expected at least 1 armed proposal so W08 proposals.Append runs")
				}
				if !appendCalled || appendWritten != 0 || !errors.Is(appendErr, safewrite.ErrNonRegular) {
					t.Fatalf("W08 must reach safewrite.Append and fail with (0, ErrNonRegular): called=%v written=%d err=%v", appendCalled, appendWritten, appendErr)
				}
				for _, want := range []string{"seam: warning: proposal ledger write failed:", "proposals: open ledger:", tc.wantKind, "remove or move the entry aside by hand"} {
					if !strings.Contains(stderr, want) {
						t.Fatalf("expected W08 stderr warning to contain %q; got:\n%s", want, stderr)
					}
				}
				if got := fileSHA256Hex(t, sentinel); got != before {
					t.Fatalf("W08 proposals sentinel modified: %s != %s", got, before)
				}
				assertEarlierManagedWriteRetained(t, root, report, earlierRel)
			})
		}
	})

	// W08 proposals ledger controls: mode bits, inode, and prior ledger history
	// are preserved across proposals.Append.
	t.Run("W08_proposals_ledger_mode_and_history_preserved", func(t *testing.T) {
		root := t.TempDir()
		lp := proposals.FilePath(root)
		if err := os.MkdirAll(filepath.Dir(lp), 0o755); err != nil {
			t.Fatalf("mkdir: %v", err)
		}
		priorLine := "{\"timestamp\":\"2026-01-01T00:00:00Z\",\"harness_ref\":\"harness/v0\",\"path\":\"vh-harness-profile.yml\",\"class\":\"platform_armed\",\"proposals\":[]}\n"
		if err := os.WriteFile(lp, []byte(priorLine), 0o600); err != nil {
			t.Fatalf("seed ledger: %v", err)
		}
		inoBefore := inodeOfPath(t, lp)
		n, err := proposals.Append(root, "harness/v1", []proposals.Record{{Path: "vh-harness-profile.yml", Class: "platform_armed"}})
		if err != nil || n != 1 {
			t.Fatalf("proposals.Append: n=%d err=%v", n, err)
		}
		info, err := os.Lstat(lp)
		if err != nil {
			t.Fatalf("lstat ledger: %v", err)
		}
		if info.Mode().Perm() != 0o600 {
			t.Fatalf("proposals.Append changed ledger mode: got %o, want 0600", info.Mode().Perm())
		}
		if inoAfter := inodeOfPath(t, lp); inoAfter != inoBefore {
			t.Fatalf("proposals.Append changed ledger inode: before=%d after=%d", inoBefore, inoAfter)
		}
		body, err := os.ReadFile(lp)
		if err != nil {
			t.Fatalf("read ledger: %v", err)
		}
		if !strings.HasPrefix(string(body), priorLine) || !strings.Contains(string(body), "harness/v1") {
			t.Fatalf("ledger history not preserved:\n%s", body)
		}
	})

	// W08 proposals ledger partial-append semantics: each record is marshaled
	// immediately before safewrite.Append writes it (one write per record),
	// preserving the pre-change partial-success behavior: a valid record
	// followed by an unmarshalable record appends the valid record and returns
	// (1, marshal error) without truncating or retrying.
	t.Run("W08_proposals_ledger_partial_append_semantics", func(t *testing.T) {
		validRec := proposals.Record{
			Path:      "vh-harness-profile.yml",
			Class:     "platform_armed",
			Timestamp: "2026-12-12T00:00:00Z",
			Ref:       "harness/v1",
			Proposals: []schema.Proposal{{Field: "profile", Kind: "enum_removed", ProjectValue: "experimental"}},
		}
		validLineBytes, merr := json.Marshal(validRec)
		if merr != nil {
			t.Fatalf("marshal validRec: %v", merr)
		}
		validLine := string(validLineBytes) + "\n"
		unmarshalableRec := proposals.Record{
			Path:      "bad.yml",
			Class:     "platform_armed",
			Timestamp: "2026-12-12T00:00:00Z",
			Proposals: []schema.Proposal{{Field: "profile", Kind: "enum_removed", PlatformValue: func() {}}},
		}

		t.Run("mid_batch_marshal_failure_absent_ledger_appends_valid_prefix", func(t *testing.T) {
			root := t.TempDir()
			n, err := proposals.Append(root, "harness/v1", []proposals.Record{validRec, unmarshalableRec})
			if err == nil || !strings.Contains(err.Error(), `proposals: marshal record for "bad.yml":`) {
				t.Fatalf("expected marshal error, got n=%d err=%v", n, err)
			}
			if n != 1 {
				t.Fatalf("expected 1 record written on mid-batch marshal failure, got %d", n)
			}
			got, rerr := os.ReadFile(proposals.FilePath(root))
			if rerr != nil {
				t.Fatalf("read ledger after partial append: %v", rerr)
			}
			if string(got) != validLine {
				t.Fatalf("ledger bytes mismatch:\ngot:  %q\nwant: %q", got, validLine)
			}
		})

		t.Run("mid_batch_marshal_failure_existing_ledger_appends_valid_prefix", func(t *testing.T) {
			root := t.TempDir()
			lp := proposals.FilePath(root)
			if err := os.MkdirAll(filepath.Dir(lp), 0o755); err != nil {
				t.Fatalf("mkdir: %v", err)
			}
			prior := "{\"timestamp\":\"2026-01-01T00:00:00Z\",\"path\":\"vh-harness-profile.yml\",\"class\":\"platform_armed\",\"proposals\":[]}\n"
			if err := os.WriteFile(lp, []byte(prior), 0o600); err != nil {
				t.Fatalf("seed prior ledger: %v", err)
			}
			inoBefore := inodeOfPath(t, lp)
			n, err := proposals.Append(root, "harness/v1", []proposals.Record{validRec, unmarshalableRec})
			if err == nil || !strings.Contains(err.Error(), `proposals: marshal record for "bad.yml":`) || n != 1 {
				t.Fatalf("expected (1, marshal error), got (%d, %v)", n, err)
			}
			got, rerr := os.ReadFile(lp)
			if rerr != nil || string(got) != prior+validLine {
				t.Fatalf("existing ledger mismatch after partial append:\ngot:  %q (err=%v)\nwant: %q", got, rerr, prior+validLine)
			}
			if inoAfter := inodeOfPath(t, lp); inoAfter != inoBefore {
				t.Fatalf("existing ledger inode changed: before=%d after=%d", inoBefore, inoAfter)
			}
		})

		t.Run("unwritable_regular_ledger_error_path", func(t *testing.T) {
			if os.Geteuid() == 0 {
				t.Skip("root bypasses 0444 permission checks")
			}
			root := t.TempDir()
			lp := proposals.FilePath(root)
			if err := os.MkdirAll(filepath.Dir(lp), 0o755); err != nil {
				t.Fatalf("mkdir: %v", err)
			}
			prior := "{\"timestamp\":\"2026-01-01T00:00:00Z\",\"path\":\"vh-harness-profile.yml\",\"class\":\"platform_armed\",\"proposals\":[]}\n"
			if err := os.WriteFile(lp, []byte(prior), 0o444); err != nil {
				t.Fatalf("seed read-only ledger: %v", err)
			}
			t.Cleanup(func() { _ = os.Chmod(lp, 0o644) })
			n, err := proposals.Append(root, "harness/v1", []proposals.Record{validRec})
			if err == nil || !strings.Contains(err.Error(), "proposals: open ledger:") || n != 0 {
				t.Fatalf("expected (0, proposals: open ledger: ...), got (%d, %v)", n, err)
			}
			got, rerr := os.ReadFile(lp)
			if rerr != nil || string(got) != prior {
				t.Fatalf("read-only ledger modified: got %q err=%v", got, rerr)
			}
		})
	})

	// W09 run-shape seed: prove the exclusive-create normal-skip transition
	// itself (safewrite.Seed O_CREAT|O_EXCL -> EEXIST -> (false, nil)) for both
	// an existing regular file (bytes, mode, and inode preserved) and a symlink.
	t.Run("W09_run_shape_seed", func(t *testing.T) {
		t.Run("regular_file_race_transition", func(t *testing.T) {
			root := t.TempDir()
			rsPath := filepath.Join(root, runshape.DirName, runshape.FileName)
			const wantBody = "backend: custom-regular-w09\n"
			var inoBefore uint64
			withFaultHook(t, func(target string) {
				_ = os.MkdirAll(filepath.Dir(rsPath), 0o755)
				if err := os.WriteFile(rsPath, []byte(wantBody), 0o600); err != nil {
					t.Fatalf("plant regular run-shape: %v", err)
				}
				inoBefore = inodeOfPath(t, rsPath)
			})
			seedCalled, seedCreated := false, true
			var seedErr error
			restore := safewrite.SetSeedTestHooks(nil, func(p string, created bool, err error) {
				if p == rsPath {
					seedCalled = true
					seedCreated = created
					seedErr = err
				}
			})
			t.Cleanup(restore)

			var err error
			stderr := captureStderr(t, func() {
				_, _, err = seamApply(SeamApplyOptions{
					Target:  root,
					Answers: map[string]string{"project_name": "p", "project_slug": "p", "coordinator_dir": ".local/coordinator"},
				})
			})
			if err != nil {
				t.Fatalf("seamApply unexpected error: %v", err)
			}
			if !seedCalled || seedCreated || seedErr != nil {
				t.Fatalf("W09 exclusive-create normal-skip transition did not run: called=%v created=%v err=%v", seedCalled, seedCreated, seedErr)
			}
			if strings.Contains(stderr, "run-shape seed failed") {
				t.Fatalf("W09 seed must skip existing regular file normally, not warn; stderr:\n%s", stderr)
			}
			if got, rerr := os.ReadFile(rsPath); rerr != nil || string(got) != wantBody {
				t.Fatalf("W09 regular run-shape bytes changed: got %q err=%v want %q", got, rerr, wantBody)
			}
			if inoAfter := inodeOfPath(t, rsPath); inoAfter != inoBefore {
				t.Fatalf("W09 regular run-shape inode changed: before=%d after=%d", inoBefore, inoAfter)
			}
			if info, lerr := os.Lstat(rsPath); lerr != nil || info.Mode().Perm() != 0o600 {
				t.Fatalf("W09 regular run-shape mode changed: info=%v err=%v", info, lerr)
			}
		})

		t.Run("symlink_race_transition", func(t *testing.T) {
			root := t.TempDir()
			sentinelDir := t.TempDir()
			sentinel, before := plantSentinel(t, sentinelDir, "w09-runshape")
			rsPath := filepath.Join(root, runshape.DirName, runshape.FileName)
			withFaultHook(t, func(target string) {
				_ = os.MkdirAll(filepath.Dir(rsPath), 0o755)
				_ = os.Remove(rsPath)
				_ = os.Symlink(sentinel, rsPath)
			})
			seedCalled, seedCreated := false, true
			var seedErr error
			restore := safewrite.SetSeedTestHooks(nil, func(p string, created bool, err error) {
				if p == rsPath {
					seedCalled = true
					seedCreated = created
					seedErr = err
				}
			})
			t.Cleanup(restore)

			var err error
			stderr := captureStderr(t, func() {
				_, _, err = seamApply(SeamApplyOptions{
					Target:  root,
					Answers: map[string]string{"project_name": "p", "project_slug": "p", "coordinator_dir": ".local/coordinator"},
				})
			})
			if err != nil {
				t.Fatalf("seamApply unexpected error: %v", err)
			}
			if !seedCalled || seedCreated || seedErr != nil {
				t.Fatalf("W09 symlink exclusive-create normal-skip transition did not run: called=%v created=%v err=%v", seedCalled, seedCreated, seedErr)
			}
			if strings.Contains(stderr, "run-shape seed failed") {
				t.Fatalf("W09 seed must skip existing link normally, not warn; stderr:\n%s", stderr)
			}
			if info, lerr := os.Lstat(rsPath); lerr != nil || info.Mode()&os.ModeSymlink == 0 {
				t.Fatalf("W09 planted link must remain untouched: info=%v err=%v", info, lerr)
			}
			if got := fileSHA256Hex(t, sentinel); got != before {
				t.Fatalf("W09 run-shape sentinel modified: %s != %s", got, before)
			}
		})
	})

	// W10 composed AGENTS.md standing-Lstat guard (renamed from
	// W10_composed_agents_md): planting a link via seamApplyFaultHook stops at
	// writePostApply's os.Lstat guard (seam_inventory.go:540) BEFORE
	// safewrite.Overwrite runs. Explicitly asserts !overwriteCalled;
	// W10_composed_agents_md_overwrite below exercises safewrite.Overwrite
	// itself after the Lstat guard passes.
	t.Run("W10_composed_agents_md_lstat_guard", func(t *testing.T) {
		root := t.TempDir()
		sentinelDir := t.TempDir()
		sentinel, before := plantSentinel(t, sentinelDir, "w10-agents-guard")
		const earlierRel = ".opencode/agents/build.md"
		missionPath := filepath.Join(root, ".vh-agent-harness", "AGENTS.mission.md")
		_ = os.MkdirAll(filepath.Dir(missionPath), 0o755)
		_ = os.WriteFile(missionPath, []byte("# Mission\n"), 0o644)
		agentsPath := filepath.Join(root, "AGENTS.md")
		withFaultHook(t, func(target string) {
			_ = os.Remove(agentsPath)
			_ = os.Symlink(sentinel, agentsPath)
		})
		overwriteCalled := false
		restore := safewrite.SetOverwriteTestHooks(nil, func(p string, _ error) {
			if p == agentsPath {
				overwriteCalled = true
			}
		})
		t.Cleanup(restore)

		var report *substrate.ApplyReport
		var err error
		stderr := captureStderr(t, func() {
			report, _, err = seamApply(SeamApplyOptions{
				Target:  root,
				Answers: map[string]string{"project_name": "p", "project_slug": "p", "coordinator_dir": ".local/coordinator"},
			})
		})
		if err != nil {
			t.Fatalf("W10 caller policy is warning-only (non-fatal); got hard error: %v", err)
		}
		if overwriteCalled {
			t.Fatalf("guard test expected writePostApply's os.Lstat to stop before safewrite.Overwrite")
		}
		for _, want := range []string{"seam: warning: AGENTS.md compose failed:", "AGENTS.md is a symbolic link", "Remove or move it aside by hand"} {
			if !strings.Contains(stderr, want) {
				t.Fatalf("expected W10 stderr warning to contain %q; got:\n%s", want, stderr)
			}
		}
		if got := fileSHA256Hex(t, sentinel); got != before {
			t.Fatalf("W10 AGENTS.md sentinel modified: %s != %s", got, before)
		}
		assertEarlierManagedWriteRetained(t, root, report, earlierRel)
	})

	// W10 composed AGENTS.md Overwrite: let writePostApply's os.Lstat pass
	// legitimately (absent AGENTS.md), then plant a symlink, bounded FIFO, or
	// directory at the exact moment safewrite.Overwrite opens AGENTS.md. Proves
	// safewrite.Overwrite itself runs and refuses, writePostApply translates
	// ErrNonRegular into nonRegularWriteError, caller policy stays warning-only,
	// sentinel unchanged, and earlier managed writes remain retained.
	t.Run("W10_composed_agents_md_overwrite", func(t *testing.T) {
		const earlierRel = ".opencode/agents/build.md"
		cases := []struct {
			name     string
			wantKind string
			plant    func(t *testing.T, p, sentinel string)
		}{
			{
				name:     "symlink",
				wantKind: "a symbolic link",
				plant: func(t *testing.T, p, sentinel string) {
					_ = os.Remove(p)
					if err := os.Symlink(sentinel, p); err != nil {
						t.Fatalf("symlink AGENTS.md: %v", err)
					}
				},
			},
			{
				name:     "fifo_bounded",
				wantKind: "a named pipe",
				plant: func(t *testing.T, p, _ string) {
					_ = os.Remove(p)
					if err := syscall.Mkfifo(p, 0o600); err != nil {
						t.Fatalf("mkfifo AGENTS.md: %v", err)
					}
				},
			},
			{
				name:     "directory",
				wantKind: "a directory",
				plant: func(t *testing.T, p, _ string) {
					_ = os.Remove(p)
					if err := os.Mkdir(p, 0o755); err != nil {
						t.Fatalf("mkdir AGENTS.md: %v", err)
					}
				},
			},
		}
		for _, tc := range cases {
			t.Run(tc.name, func(t *testing.T) {
				root := t.TempDir()
				sentinelDir := t.TempDir()
				sentinel, before := plantSentinel(t, sentinelDir, "w10-overwrite-"+tc.name)
				missionPath := filepath.Join(root, ".vh-agent-harness", "AGENTS.mission.md")
				_ = os.MkdirAll(filepath.Dir(missionPath), 0o755)
				_ = os.WriteFile(missionPath, []byte("# Mission\n"), 0o644)
				agentsPath := filepath.Join(root, "AGENTS.md")

				overwriteCalled := false
				var overwriteErr error
				restore := safewrite.SetOverwriteTestHooks(
					func(p string) {
						if p == agentsPath {
							tc.plant(t, agentsPath, sentinel)
						}
					},
					func(p string, err error) {
						if p == agentsPath {
							overwriteCalled = true
							overwriteErr = err
						}
					},
				)
				t.Cleanup(restore)

				var report *substrate.ApplyReport
				var err error
				var stderr string
				runBoundedTest(t, 5*time.Second, func() {
					stderr = captureStderr(t, func() {
						report, _, err = seamApply(SeamApplyOptions{
							Target:  root,
							Answers: map[string]string{"project_name": "p", "project_slug": "p", "coordinator_dir": ".local/coordinator"},
						})
					})
				})
				if err != nil {
					t.Fatalf("W10 caller policy is warning-only (non-fatal); got hard error: %v", err)
				}
				if !overwriteCalled || !errors.Is(overwriteErr, safewrite.ErrNonRegular) {
					t.Fatalf("W10 must reach safewrite.Overwrite and fail with ErrNonRegular: called=%v err=%v", overwriteCalled, overwriteErr)
				}
				for _, want := range []string{"seam: warning: AGENTS.md compose failed:", "AGENTS.md is " + tc.wantKind, "Remove or move it aside by hand"} {
					if !strings.Contains(stderr, want) {
						t.Fatalf("expected W10 stderr warning to contain %q; got:\n%s", want, stderr)
					}
				}
				if got := fileSHA256Hex(t, sentinel); got != before {
					t.Fatalf("W10 AGENTS.md sentinel modified: %s != %s", got, before)
				}
				assertEarlierManagedWriteRetained(t, root, report, earlierRel)
			})
		}
	})

	// W12 agent-model selector seed: prove the exclusive-create normal-skip
	// transition itself (safewrite.Seed O_CREAT|O_EXCL -> EEXIST -> (false, nil))
	// for both an existing regular file (bytes, mode, and inode preserved) and a
	// symlink.
	t.Run("W12_agent_model_selector_seed", func(t *testing.T) {
		t.Run("regular_file_race_transition", func(t *testing.T) {
			root := t.TempDir()
			selPath := filepath.Join(root, ".local", "config", "agent-model", "build")
			const wantBody = "custom-model-w12\n"
			var inoBefore uint64
			withFaultHook(t, func(target string) {
				_ = os.MkdirAll(filepath.Dir(selPath), 0o755)
				if err := os.WriteFile(selPath, []byte(wantBody), 0o600); err != nil {
					t.Fatalf("plant regular selector: %v", err)
				}
				inoBefore = inodeOfPath(t, selPath)
			})
			seedCalled, seedCreated := false, true
			var seedErr error
			restore := safewrite.SetSeedTestHooks(nil, func(p string, created bool, err error) {
				if p == selPath {
					seedCalled = true
					seedCreated = created
					seedErr = err
				}
			})
			t.Cleanup(restore)

			var err error
			stderr := captureStderr(t, func() {
				_, _, err = seamApply(SeamApplyOptions{
					Target:  root,
					Answers: map[string]string{"project_name": "p", "project_slug": "p", "coordinator_dir": ".local/coordinator"},
				})
			})
			if err != nil {
				t.Fatalf("seamApply unexpected error: %v", err)
			}
			if !seedCalled || seedCreated || seedErr != nil {
				t.Fatalf("W12 exclusive-create normal-skip transition did not run: called=%v created=%v err=%v", seedCalled, seedCreated, seedErr)
			}
			if strings.Contains(stderr, "agent-model seed failed") {
				t.Fatalf("W12 seed must skip existing regular file normally, not warn; stderr:\n%s", stderr)
			}
			if got, rerr := os.ReadFile(selPath); rerr != nil || string(got) != wantBody {
				t.Fatalf("W12 regular selector bytes changed: got %q err=%v want %q", got, rerr, wantBody)
			}
			if inoAfter := inodeOfPath(t, selPath); inoAfter != inoBefore {
				t.Fatalf("W12 regular selector inode changed: before=%d after=%d", inoBefore, inoAfter)
			}
			if info, lerr := os.Lstat(selPath); lerr != nil || info.Mode().Perm() != 0o600 {
				t.Fatalf("W12 regular selector mode changed: info=%v err=%v", info, lerr)
			}
		})

		t.Run("symlink_race_transition", func(t *testing.T) {
			root := t.TempDir()
			sentinelDir := t.TempDir()
			sentinel, before := plantSentinel(t, sentinelDir, "w12-selector")
			selPath := filepath.Join(root, ".local", "config", "agent-model", "build")
			withFaultHook(t, func(target string) {
				_ = os.MkdirAll(filepath.Dir(selPath), 0o755)
				_ = os.Remove(selPath)
				_ = os.Symlink(sentinel, selPath)
			})
			seedCalled, seedCreated := false, true
			var seedErr error
			restore := safewrite.SetSeedTestHooks(nil, func(p string, created bool, err error) {
				if p == selPath {
					seedCalled = true
					seedCreated = created
					seedErr = err
				}
			})
			t.Cleanup(restore)

			var err error
			stderr := captureStderr(t, func() {
				_, _, err = seamApply(SeamApplyOptions{
					Target:  root,
					Answers: map[string]string{"project_name": "p", "project_slug": "p", "coordinator_dir": ".local/coordinator"},
				})
			})
			if err != nil {
				t.Fatalf("seamApply unexpected error: %v", err)
			}
			if !seedCalled || seedCreated || seedErr != nil {
				t.Fatalf("W12 symlink exclusive-create normal-skip transition did not run: called=%v created=%v err=%v", seedCalled, seedCreated, seedErr)
			}
			if strings.Contains(stderr, "agent-model seed failed") {
				t.Fatalf("W12 seed must skip existing link normally, not warn; stderr:\n%s", stderr)
			}
			if info, lerr := os.Lstat(selPath); lerr != nil || info.Mode()&os.ModeSymlink == 0 {
				t.Fatalf("W12 planted link must remain untouched: info=%v err=%v", info, lerr)
			}
			if got := fileSHA256Hex(t, sentinel); got != before {
				t.Fatalf("W12 selector sentinel modified: %s != %s", got, before)
			}
		})
	})

	// W16 context docs standing-Lstat guard (renamed from
	// W16_context_docs_caller_path): planting a link via seamApplyFaultHook
	// stops at writePostApply's os.Lstat guard (seam_inventory.go:540) BEFORE
	// safewrite.Overwrite runs. Explicitly asserts !overwriteCalled;
	// W16_context_docs_overwrite below exercises safewrite.Overwrite itself
	// after the Lstat guard passes.
	t.Run("W16_context_docs_lstat_guard", func(t *testing.T) {
		root := t.TempDir()
		sentinelDir := t.TempDir()
		sentinel, before := plantSentinel(t, sentinelDir, "w16-docs-guard")
		const earlierRel = ".opencode/agents/build.md"
		docRel := contextDocRel(contextDocKeys[0])
		docPath := filepath.Join(root, filepath.FromSlash(docRel))
		withFaultHook(t, func(target string) {
			_ = os.MkdirAll(filepath.Dir(docPath), 0o755)
			_ = os.Remove(docPath)
			_ = os.Symlink(sentinel, docPath)
		})
		overwriteCalled := false
		restore := safewrite.SetOverwriteTestHooks(nil, func(p string, _ error) {
			if p == docPath {
				overwriteCalled = true
			}
		})
		t.Cleanup(restore)

		var out bytes.Buffer
		report, _, err := executeRepoUpdate(repoUpdateOptions{
			Target: root,
			Out:    &out,
		})
		if err == nil {
			t.Fatalf("W16 caller policy is a hard error when materializeContextDocs fails; got nil")
		}
		if overwriteCalled {
			t.Fatalf("guard test expected writePostApply's os.Lstat to stop before safewrite.Overwrite")
		}
		for _, want := range []string{"materialize always-on context docs:", docRel + " is a symbolic link", "Remove or move it aside by hand"} {
			if !strings.Contains(err.Error(), want) {
				t.Fatalf("expected W16 hard error to contain %q; got %v", want, err)
			}
		}
		if got := fileSHA256Hex(t, sentinel); got != before {
			t.Fatalf("W16 context doc sentinel modified: %s != %s", got, before)
		}
		assertEarlierManagedWriteRetained(t, root, report, earlierRel)
	})

	// W16 context docs Overwrite: let writePostApply's os.Lstat pass
	// legitimately (absent context doc), then plant a symlink, bounded FIFO, or
	// directory at the exact moment safewrite.Overwrite opens docPath. Proves
	// safewrite.Overwrite itself runs and refuses, writePostApply translates
	// ErrNonRegular into nonRegularWriteError, executeRepoUpdate returns a HARD
	// ERROR wrapping errAcceptNonRegularEntry, sentinel unchanged, and earlier
	// managed writes remain retained on disk and on the partial report.
	t.Run("W16_context_docs_overwrite", func(t *testing.T) {
		const earlierRel = ".opencode/agents/build.md"
		docRel := contextDocRel(contextDocKeys[0])
		cases := []struct {
			name     string
			wantKind string
			plant    func(t *testing.T, p, sentinel string)
		}{
			{
				name:     "symlink",
				wantKind: "a symbolic link",
				plant: func(t *testing.T, p, sentinel string) {
					_ = os.Remove(p)
					if err := os.Symlink(sentinel, p); err != nil {
						t.Fatalf("symlink context doc: %v", err)
					}
				},
			},
			{
				name:     "fifo_bounded",
				wantKind: "a named pipe",
				plant: func(t *testing.T, p, _ string) {
					_ = os.Remove(p)
					if err := syscall.Mkfifo(p, 0o600); err != nil {
						t.Fatalf("mkfifo context doc: %v", err)
					}
				},
			},
			{
				name:     "directory",
				wantKind: "a directory",
				plant: func(t *testing.T, p, _ string) {
					_ = os.Remove(p)
					if err := os.Mkdir(p, 0o755); err != nil {
						t.Fatalf("mkdir context doc: %v", err)
					}
				},
			},
		}
		for _, tc := range cases {
			t.Run(tc.name, func(t *testing.T) {
				root := t.TempDir()
				sentinelDir := t.TempDir()
				sentinel, before := plantSentinel(t, sentinelDir, "w16-overwrite-"+tc.name)
				docPath := filepath.Join(root, filepath.FromSlash(docRel))

				overwriteCalled := false
				var overwriteErr error
				restore := safewrite.SetOverwriteTestHooks(
					func(p string) {
						if p == docPath {
							tc.plant(t, docPath, sentinel)
						}
					},
					func(p string, err error) {
						if p == docPath {
							overwriteCalled = true
							overwriteErr = err
						}
					},
				)
				t.Cleanup(restore)

				var out bytes.Buffer
				var report *substrate.ApplyReport
				var err error
				runBoundedTest(t, 5*time.Second, func() {
					report, _, err = executeRepoUpdate(repoUpdateOptions{
						Target: root,
						Out:    &out,
					})
				})
				if !overwriteCalled || !errors.Is(overwriteErr, safewrite.ErrNonRegular) {
					t.Fatalf("W16 must reach safewrite.Overwrite and fail with ErrNonRegular: called=%v err=%v", overwriteCalled, overwriteErr)
				}
				if err == nil || !errors.Is(err, errAcceptNonRegularEntry) {
					t.Fatalf("W16 caller policy is a hard error wrapping errAcceptNonRegularEntry; got %v", err)
				}
				for _, want := range []string{"materialize always-on context docs:", docRel + " is " + tc.wantKind, "Remove or move it aside by hand"} {
					if !strings.Contains(err.Error(), want) {
						t.Fatalf("expected W16 hard error to contain %q; got %v", want, err)
					}
				}
				if got := fileSHA256Hex(t, sentinel); got != before {
					t.Fatalf("W16 context doc sentinel modified: %s != %s", got, before)
				}
				assertEarlierManagedWriteRetained(t, root, report, earlierRel)
			})
		}
	})
}

// TestSafewritePerSite_W19_AcceptPlatform_CallerPath exercises W19 directly on
// its own accept-platform call path (seamApplyFaultHook is not on W19's path)
// for a symlink, a bounded FIFO, and a directory swapped in after step-2b
// inspection. Each must return a hard failure naming the path, entry kind, and
// remedy, with the sentinel unchanged.
func TestSafewritePerSite_W19_AcceptPlatform_CallerPath(t *testing.T) {
	cases := []struct {
		name     string
		wantKind string
		swap     func(t *testing.T, livePath, sentinel string)
	}{
		{
			name:     "symlink",
			wantKind: "a symbolic link",
			swap: func(t *testing.T, livePath, sentinel string) {
				if err := os.Remove(livePath); err != nil {
					t.Fatalf("remove live: %v", err)
				}
				if err := os.Symlink(sentinel, livePath); err != nil {
					t.Fatalf("symlink: %v", err)
				}
			},
		},
		{
			name:     "fifo_bounded",
			wantKind: "a named pipe",
			swap: func(t *testing.T, livePath, _ string) {
				if err := os.Remove(livePath); err != nil {
					t.Fatalf("remove live: %v", err)
				}
				if err := syscall.Mkfifo(livePath, 0o600); err != nil {
					t.Fatalf("mkfifo: %v", err)
				}
			},
		},
		{
			name:     "directory",
			wantKind: "a directory",
			swap: func(t *testing.T, livePath, _ string) {
				if err := os.Remove(livePath); err != nil {
					t.Fatalf("remove live: %v", err)
				}
				if err := os.Mkdir(livePath, 0o755); err != nil {
					t.Fatalf("mkdir: %v", err)
				}
			},
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			root := t.TempDir()
			sentinelDir := t.TempDir()
			sentinel, before := plantSentinel(t, sentinelDir, "w19-"+tc.name)
			isolateUserRoster(t)
			arrangeForeignLeafPrompt(t, root)

			livePath := filepath.Join(root, filepath.FromSlash(resolver.LeafPromptRelPath))
			realWrite := writeAcceptLiveNoFollow
			t.Cleanup(func() { writeAcceptLiveNoFollow = realWrite })
			swapped := false
			writeAcceptLiveNoFollow = func(p string, data []byte, perm os.FileMode) error {
				if !swapped {
					swapped = true
					tc.swap(t, p, sentinel)
				}
				return realWrite(p, data, perm)
			}
			overwriteCalled := false
			var overwriteErr error
			restore := safewrite.SetOverwriteTestHooks(nil, func(p string, err error) {
				if p == livePath {
					overwriteCalled = true
					overwriteErr = err
				}
			})
			t.Cleanup(restore)

			var ap string
			var aerr error
			runBoundedTest(t, 5*time.Second, func() {
				ap, aerr = seamAcceptPlatformOut(t, root, resolver.LeafPromptRelPath)
			})
			if !swapped || !overwriteCalled || !errors.Is(overwriteErr, safewrite.ErrNonRegular) {
				t.Fatalf("fixture guard: accept-platform must reach safewrite.Overwrite and fail with ErrNonRegular: swapped=%v called=%v err=%v", swapped, overwriteCalled, overwriteErr)
			}
			assertAcceptRefused(t, ap, aerr, resolver.LeafPromptRelPath, tc.wantKind)
			if got := fileSHA256Hex(t, sentinel); got != before {
				t.Fatalf("W19 sentinel modified: %s != %s", got, before)
			}
		})
	}
}

// TestSafewritePerSite_W17_PruneOrphans_StandingGuard (renamed from
// TestSafewritePerSite_W17_PruneOrphans_NonRegularRefused) exercises the
// standing ValidateStandingPath guard in renderstate.Compare ->
// readDiskDestination (and post-Compare ValidateStandingPath in
// applyPruneOrphans) for a symlink, a bounded FIFO, and a directory standing at
// an orphan destination BEFORE Compare runs. Explicitly asserts !readCalled
// (stopped at ValidateStandingPath before ReadRegularNoFollow);
// TestSafewritePerSite_W17_PruneOrphans_ReadRegularNoFollow below exercises
// safewrite.ReadRegularNoFollow itself after ValidateStandingPath passes.
func TestSafewritePerSite_W17_PruneOrphans_StandingGuard(t *testing.T) {
	const orphanRel = ".opencode/skills/ghost-skill/SKILL.md"

	cases := []struct {
		name     string
		wantKind string
		plant    func(t *testing.T, dest, sentinel string)
		check    func(t *testing.T, dest string)
	}{
		{
			name:     "symlink",
			wantKind: "a symbolic link",
			plant: func(t *testing.T, dest, sentinel string) {
				// Copy the rendered bytes into sentinel so even a digest-matching
				// symlink target is still refused rather than followed/unlinked.
				orig, err := os.ReadFile(dest)
				if err != nil {
					t.Fatalf("read rendered orphan: %v", err)
				}
				if err := os.WriteFile(sentinel, orig, 0o644); err != nil {
					t.Fatalf("seed sentinel with rendered bytes: %v", err)
				}
				if err := os.Remove(dest); err != nil {
					t.Fatalf("remove orphan file: %v", err)
				}
				if err := os.Symlink(sentinel, dest); err != nil {
					t.Fatalf("plant symlink at orphan: %v", err)
				}
			},
			check: func(t *testing.T, dest string) {
				info, err := os.Lstat(dest)
				if err != nil || info.Mode()&os.ModeSymlink == 0 {
					t.Fatalf("symlink must NOT be unlinked: info=%v err=%v", info, err)
				}
			},
		},
		{
			name:     "fifo_bounded",
			wantKind: "a named pipe",
			plant: func(t *testing.T, dest, _ string) {
				if err := os.Remove(dest); err != nil {
					t.Fatalf("remove orphan file: %v", err)
				}
				if err := syscall.Mkfifo(dest, 0o600); err != nil {
					t.Fatalf("plant fifo at orphan: %v", err)
				}
			},
			check: func(t *testing.T, dest string) {
				info, err := os.Lstat(dest)
				if err != nil || info.Mode()&os.ModeNamedPipe == 0 {
					t.Fatalf("FIFO must NOT be unlinked: info=%v err=%v", info, err)
				}
			},
		},
		{
			name:     "directory",
			wantKind: "a directory",
			plant: func(t *testing.T, dest, _ string) {
				if err := os.Remove(dest); err != nil {
					t.Fatalf("remove orphan file: %v", err)
				}
				if err := os.Mkdir(dest, 0o755); err != nil {
					t.Fatalf("plant directory at orphan: %v", err)
				}
			},
			check: func(t *testing.T, dest string) {
				info, err := os.Lstat(dest)
				if err != nil || !info.IsDir() {
					t.Fatalf("directory must NOT be unlinked: info=%v err=%v", info, err)
				}
			},
		},
	}

	for _, tc := range cases {
		for _, dryRun := range []bool{false, true} {
			modeName := "live"
			wantSummary := "0 file(s) deleted, 1 refused for manual removal, 0 skipped"
			if dryRun {
				modeName = "dry_run"
				wantSummary = "0 file(s) would be deleted, 1 refused for manual removal, 0 skipped"
			}
			t.Run(tc.name+"_"+modeName, func(t *testing.T) {
				root := renderBaseline(t)
				dest := renderedSkillFile(root, "ghost-skill")
				sentinelDir := t.TempDir()
				sentinel, _ := plantSentinel(t, sentinelDir, "w17-guard-"+tc.name+"-"+modeName)
				tc.plant(t, dest, sentinel)
				sentinelBefore := fileSHA256Hex(t, sentinel)
				removeTestSkillSource(t, root, "ghost-skill")

				readCalled := false
				restore := safewrite.SetReadRegularTestHooks(nil, func(p string, _ error) {
					if p == dest {
						readCalled = true
					}
				})
				t.Cleanup(restore)

				withPruneOrphans(t, true)
				withDryRun(t, dryRun)

				var out string
				var err error
				runBoundedTest(t, 5*time.Second, func() {
					out, err = runUpdateTarget(t, root)
				})
				if err != nil {
					t.Fatalf("update --prune-orphans (%s, %s): %v\nout:\n%s", tc.name, modeName, err, out)
				}
				if readCalled {
					t.Fatalf("standing-guard test expected ValidateStandingPath to refuse before ReadRegularNoFollow")
				}
				for _, want := range []string{
					"refuse (non-regular path or ancestor:",
					orphanRel,
					tc.wantKind,
					"nothing was unlinked",
					"remove or move the entry aside by hand",
					"prune-orphans summary:",
					wantSummary,
				} {
					if !strings.Contains(out, want) {
						t.Errorf("output missing %q;\ngot:\n%s", want, out)
					}
				}
				if strings.Contains(out, "deleted (byte-identical") || strings.Contains(out, "would delete (byte-identical") {
					t.Errorf("non-regular orphan must never be deleted or previewed as would-delete;\ngot:\n%s", out)
				}
				tc.check(t, dest)
				if got := fileSHA256Hex(t, sentinel); got != sentinelBefore {
					t.Fatalf("W17 sentinel modified: %s != %s", got, sentinelBefore)
				}
			})
		}
	}

	// Post-Compare TOCTOU standing check inside applyPruneOrphans directly: if a
	// regular orphan is swapped for a symlink after Compare marked it DestUnchanged,
	// applyPruneOrphans still refuses with path, entry kind, and remedy, and
	// unlinks nothing.
	t.Run("post_compare_standing_refusal", func(t *testing.T) {
		root := t.TempDir()
		sentinelDir := t.TempDir()
		sentinel, before := plantSentinel(t, sentinelDir, "w17-toctou")
		orphanPath := filepath.Join(root, filepath.FromSlash(orphanRel))
		if err := os.MkdirAll(filepath.Dir(orphanPath), 0o755); err != nil {
			t.Fatalf("mkdir: %v", err)
		}
		if err := os.Symlink(sentinel, orphanPath); err != nil {
			t.Fatalf("symlink: %v", err)
		}
		report := &substrate.ApplyReport{
			Orphans: []renderstate.OrphanFinding{
				{
					DestinationPath:  orphanRel,
					DestinationState: renderstate.DestUnchanged,
					OverlayPack:      "test-pack",
				},
			},
		}
		cls := substrate.NewClassifier(nil, nil)
		var buf bytes.Buffer
		counts := applyPruneOrphans(&buf, root, cls, report, false)
		if counts.pruned != 0 || counts.refused != 1 {
			t.Fatalf("expected 0 pruned, 1 refused; got %+v\nout:\n%s", counts, buf.String())
		}
		for _, want := range []string{"non-regular path or ancestor:", orphanRel, "a symbolic link", "nothing was unlinked", "remove or move the entry aside by hand"} {
			if !strings.Contains(buf.String(), want) {
				t.Fatalf("expected %q in refusal output, got:\n%s", want, buf.String())
			}
		}
		if info, err := os.Lstat(orphanPath); err != nil || info.Mode()&os.ModeSymlink == 0 {
			t.Fatalf("symlink must NOT be unlinked: info=%v err=%v", info, err)
		}
		if got := fileSHA256Hex(t, sentinel); got != before {
			t.Fatalf("W17 sentinel modified: %s != %s", got, before)
		}
	})
}

// TestSafewritePerSite_W17_PruneOrphans_ReadRegularNoFollow exercises
// safewrite.ReadRegularNoFollow ITSELF inside W17 (renderstate.Compare ->
// readDiskDestination -> applyPruneOrphans via runUpdateTarget). The regular
// orphan stays on disk so ValidateStandingPath passes legitimately, then
// safewrite.SetReadRegularTestHooks swaps dest to a symlink (pointing to a
// digest-matching sentinel), a bounded FIFO, or a directory at the exact moment
// ReadRegularNoFollow opens dest. Asserts readCalled && errors.Is(readErr,
// safewrite.ErrNonRegular), sentinel unchanged, refusal naming path + kind +
// "nothing was unlinked", and planted entry left untouched.
func TestSafewritePerSite_W17_PruneOrphans_ReadRegularNoFollow(t *testing.T) {
	const orphanRel = ".opencode/skills/ghost-skill/SKILL.md"

	cases := []struct {
		name     string
		wantKind string
		swap     func(t *testing.T, dest, sentinel string)
		check    func(t *testing.T, dest string)
	}{
		{
			name:     "symlink",
			wantKind: "a symbolic link",
			swap: func(t *testing.T, dest, sentinel string) {
				if err := os.Remove(dest); err != nil {
					t.Fatalf("remove regular orphan: %v", err)
				}
				if err := os.Symlink(sentinel, dest); err != nil {
					t.Fatalf("plant symlink at orphan: %v", err)
				}
			},
			check: func(t *testing.T, dest string) {
				info, err := os.Lstat(dest)
				if err != nil || info.Mode()&os.ModeSymlink == 0 {
					t.Fatalf("symlink must NOT be unlinked: info=%v err=%v", info, err)
				}
			},
		},
		{
			name:     "fifo_bounded",
			wantKind: "a named pipe",
			swap: func(t *testing.T, dest, _ string) {
				if err := os.Remove(dest); err != nil {
					t.Fatalf("remove regular orphan: %v", err)
				}
				if err := syscall.Mkfifo(dest, 0o600); err != nil {
					t.Fatalf("plant fifo at orphan: %v", err)
				}
			},
			check: func(t *testing.T, dest string) {
				info, err := os.Lstat(dest)
				if err != nil || info.Mode()&os.ModeNamedPipe == 0 {
					t.Fatalf("FIFO must NOT be unlinked: info=%v err=%v", info, err)
				}
			},
		},
		{
			name:     "directory",
			wantKind: "a directory",
			swap: func(t *testing.T, dest, _ string) {
				if err := os.Remove(dest); err != nil {
					t.Fatalf("remove regular orphan: %v", err)
				}
				if err := os.Mkdir(dest, 0o755); err != nil {
					t.Fatalf("plant directory at orphan: %v", err)
				}
			},
			check: func(t *testing.T, dest string) {
				info, err := os.Lstat(dest)
				if err != nil || !info.IsDir() {
					t.Fatalf("directory must NOT be unlinked: info=%v err=%v", info, err)
				}
			},
		},
	}

	for _, tc := range cases {
		for _, dryRun := range []bool{false, true} {
			modeName := "live"
			wantSummary := "0 file(s) deleted, 1 refused for manual removal, 0 skipped"
			if dryRun {
				modeName = "dry_run"
				wantSummary = "0 file(s) would be deleted, 1 refused for manual removal, 0 skipped"
			}
			t.Run(tc.name+"_"+modeName, func(t *testing.T) {
				root := renderBaseline(t)
				dest := renderedSkillFile(root, "ghost-skill")
				sentinelDir := t.TempDir()
				sentinel := filepath.Join(sentinelDir, "w17-read-"+tc.name+"-"+modeName)
				orig, rerr := os.ReadFile(dest)
				if rerr != nil {
					t.Fatalf("read rendered orphan: %v", rerr)
				}
				if err := os.WriteFile(sentinel, orig, 0o644); err != nil {
					t.Fatalf("seed digest-matching sentinel: %v", err)
				}
				sentinelBefore := fileSHA256Hex(t, sentinel)
				removeTestSkillSource(t, root, "ghost-skill")

				swapped := false
				readCalled := false
				var readErr error
				restore := safewrite.SetReadRegularTestHooks(
					func(p string) {
						if p == dest && !swapped {
							swapped = true
							tc.swap(t, dest, sentinel)
						}
					},
					func(p string, err error) {
						if p == dest {
							readCalled = true
							readErr = err
						}
					},
				)
				t.Cleanup(restore)

				withPruneOrphans(t, true)
				withDryRun(t, dryRun)

				var out string
				var err error
				runBoundedTest(t, 5*time.Second, func() {
					out, err = runUpdateTarget(t, root)
				})
				if err != nil {
					t.Fatalf("update --prune-orphans (%s, %s): %v\nout:\n%s", tc.name, modeName, err, out)
				}
				if !swapped || !readCalled || !errors.Is(readErr, safewrite.ErrNonRegular) {
					t.Fatalf("W17 must reach safewrite.ReadRegularNoFollow and fail with ErrNonRegular: swapped=%v called=%v err=%v", swapped, readCalled, readErr)
				}
				for _, want := range []string{
					"refuse (non-regular path or ancestor:",
					orphanRel,
					tc.wantKind,
					"nothing was unlinked",
					"remove or move the entry aside by hand",
					"prune-orphans summary:",
					wantSummary,
				} {
					if !strings.Contains(out, want) {
						t.Errorf("output missing %q;\ngot:\n%s", want, out)
					}
				}
				if strings.Contains(out, "deleted (byte-identical") || strings.Contains(out, "would delete (byte-identical") {
					t.Errorf("non-regular orphan must never be deleted or previewed as would-delete;\ngot:\n%s", out)
				}
				tc.check(t, dest)
				if got := fileSHA256Hex(t, sentinel); got != sentinelBefore {
					t.Fatalf("W17 sentinel modified: %s != %s", got, sentinelBefore)
				}
			})
		}
	}
}

// TestSafewriteW02_PlanReads proves Defect 1 (W02 planning reads): after the
// destination preflight passes, a non-regular entry (FIFO, symlink, directory,
// Unix domain socket, or dangling symlink) swapped in at a REGENERATED,
// UNCHANGED, or PRESERVED managed destination neither blocks planning nor gets
// misclassified as unchanged/preserved (which would advance lineage over an
// unsafe destination). Each is refused promptly with an actionable failure
// naming path, entry kind, and remedy, sentinel untouched, lineage and origin
// hashes not advanced. Regular-file controls prove byte-identical behavior.
func TestSafewriteW02_PlanReads(t *testing.T) {
	defaultAns := map[string]string{"project_name": "p", "project_slug": "p", "coordinator_dir": ".local/coordinator"}
	const (
		regenRel     = ".opencode/repo-configs/allowed-commands.js"
		nonRegenRel  = ".opencode/agents/planner.md"
		consumerEdit = "# consumer hand-edit sentinel\n"
	)

	seedInstalled := func(t *testing.T) (root string, lineageBefore, originBefore []byte) {
		t.Helper()
		root = t.TempDir()
		var rep *substrate.ApplyReport
		var err error
		captureStderr(t, func() {
			rep, _, err = seamApply(SeamApplyOptions{Target: root, Answers: defaultAns})
		})
		if err != nil || !rep.GenerationFullyApplied {
			t.Fatalf("baseline install failed: err=%v fully=%v", err, rep != nil && rep.GenerationFullyApplied)
		}
		lineageBefore, err = os.ReadFile(lineage.FilePath(root))
		if err != nil {
			t.Fatalf("read baseline lineage: %v", err)
		}
		originBefore, err = os.ReadFile(originhash.FilePath(root))
		if err != nil {
			t.Fatalf("read baseline origin store: %v", err)
		}
		return root, lineageBefore, originBefore
	}

	destSpecs := []struct {
		name     string
		rel      string
		prepare  func(t *testing.T, root string) []byte // returns live bytes before swap (also seeded into symlink sentinel)
		wantCtrl substrate.FileAction
	}{
		{
			name: "regen",
			rel:  regenRel,
			prepare: func(t *testing.T, root string) []byte {
				p := filepath.Join(root, filepath.FromSlash(regenRel))
				b := []byte("// temporary drift on regenerated file\n")
				if err := os.WriteFile(p, b, 0o644); err != nil {
					t.Fatalf("drift regen file: %v", err)
				}
				return b
			},
			wantCtrl: substrate.ActionManagedOverwrite,
		},
		{
			name: "unch",
			rel:  nonRegenRel,
			prepare: func(t *testing.T, root string) []byte {
				p := filepath.Join(root, filepath.FromSlash(nonRegenRel))
				b, err := os.ReadFile(p)
				if err != nil {
					t.Fatalf("read unchanged file: %v", err)
				}
				return b
			},
			wantCtrl: substrate.ActionManagedNoop,
		},
		{
			name: "pres",
			rel:  nonRegenRel,
			prepare: func(t *testing.T, root string) []byte {
				p := filepath.Join(root, filepath.FromSlash(nonRegenRel))
				b := []byte(consumerEdit)
				if err := os.WriteFile(p, b, 0o644); err != nil {
					t.Fatalf("write consumer edit: %v", err)
				}
				return b
			},
			wantCtrl: substrate.ActionManagedDiverged,
		},
	}

	kindSpecs := []struct {
		name     string
		wantKind string
		plant    func(t *testing.T, livePath, sentinelDir string, liveBytes []byte) (sentinelPath, sentinelSHA, neverCreated string, cleanup func(), verifyEntry func(t *testing.T))
	}{
		{
			name:     "fifo",
			wantKind: "a named pipe",
			plant: func(t *testing.T, livePath, _ string, _ []byte) (string, string, string, func(), func(t *testing.T)) {
				if err := os.Remove(livePath); err != nil {
					t.Fatalf("remove live: %v", err)
				}
				if err := syscall.Mkfifo(livePath, 0o600); err != nil {
					t.Fatalf("mkfifo: %v", err)
				}
				return "", "", "", func() {}, func(t *testing.T) {
					if info, err := os.Lstat(livePath); err != nil || info.Mode()&os.ModeNamedPipe == 0 {
						t.Fatalf("FIFO must remain intact: info=%v err=%v", info, err)
					}
				}
			},
		},
		{
			name:     "sym",
			wantKind: "a symbolic link",
			plant: func(t *testing.T, livePath, sentinelDir string, liveBytes []byte) (string, string, string, func(), func(t *testing.T)) {
				// Populate sentinel with the exact bytes that would have
				// classified the destination as unchanged / preserved if
				// os.Stat + os.ReadFile followed the link.
				sentinel := filepath.Join(sentinelDir, "sentinel")
				if err := os.WriteFile(sentinel, liveBytes, 0o644); err != nil {
					t.Fatalf("write sentinel: %v", err)
				}
				sha := fileSHA256Hex(t, sentinel)
				if err := os.Remove(livePath); err != nil {
					t.Fatalf("remove live: %v", err)
				}
				if err := os.Symlink(sentinel, livePath); err != nil {
					t.Fatalf("symlink: %v", err)
				}
				return sentinel, sha, "", func() {}, func(t *testing.T) {
					if info, err := os.Lstat(livePath); err != nil || info.Mode()&os.ModeSymlink == 0 {
						t.Fatalf("symlink must remain intact: info=%v err=%v", info, err)
					}
				}
			},
		},
		{
			name:     "dir",
			wantKind: "a directory",
			plant: func(t *testing.T, livePath, _ string, _ []byte) (string, string, string, func(), func(t *testing.T)) {
				if err := os.Remove(livePath); err != nil {
					t.Fatalf("remove live: %v", err)
				}
				if err := os.Mkdir(livePath, 0o755); err != nil {
					t.Fatalf("mkdir: %v", err)
				}
				return "", "", "", func() {}, func(t *testing.T) {
					if info, err := os.Lstat(livePath); err != nil || !info.IsDir() {
						t.Fatalf("directory must remain intact: info=%v err=%v", info, err)
					}
				}
			},
		},
		{
			name:     "sock",
			wantKind: "a socket",
			plant: func(t *testing.T, livePath, _ string, _ []byte) (string, string, string, func(), func(t *testing.T)) {
				if err := os.Remove(livePath); err != nil {
					t.Fatalf("remove live: %v", err)
				}
				ln, serr := net.Listen("unix", livePath)
				if serr != nil {
					t.Skipf("unix socket unavailable at %q (len=%d): %v", livePath, len(livePath), serr)
				}
				return "", "", "", func() { _ = ln.Close() }, func(t *testing.T) {
					if info, err := os.Lstat(livePath); err != nil || info.Mode()&os.ModeSocket == 0 {
						t.Fatalf("socket must remain intact: info=%v err=%v", info, err)
					}
				}
			},
		},
		{
			name:     "dangling",
			wantKind: "a symbolic link",
			plant: func(t *testing.T, livePath, sentinelDir string, _ []byte) (string, string, string, func(), func(t *testing.T)) {
				never := filepath.Join(sentinelDir, "never-created")
				if err := os.Remove(livePath); err != nil {
					t.Fatalf("remove live: %v", err)
				}
				if err := os.Symlink(never, livePath); err != nil {
					t.Fatalf("dangling symlink: %v", err)
				}
				return "", "", never, func() {}, func(t *testing.T) {
					if info, err := os.Lstat(livePath); err != nil || info.Mode()&os.ModeSymlink == 0 {
						t.Fatalf("dangling symlink must remain intact: info=%v err=%v", info, err)
					}
				}
			},
		},
	}

	for _, ds := range destSpecs {
		t.Run(ds.name, func(t *testing.T) {
			for _, ks := range kindSpecs {
				t.Run(ks.name, func(t *testing.T) {
					root, lineageBefore, originBefore := seedInstalled(t)
					sentinelDir := t.TempDir()
					liveBytes := ds.prepare(t, root)
					livePath := filepath.Join(root, filepath.FromSlash(ds.rel))

					var (
						sentinelPath string
						sentinelSHA  string
						neverCreated string
						cleanupEntry func()
						verifyEntry  func(t *testing.T)
					)
					withFaultHook(t, func(target string) {
						sentinelPath, sentinelSHA, neverCreated, cleanupEntry, verifyEntry = ks.plant(t, livePath, sentinelDir, liveBytes)
					})
					t.Cleanup(func() {
						if cleanupEntry != nil {
							cleanupEntry()
						}
					})

					var report *substrate.ApplyReport
					var err error
					var stderr string
					runBoundedTest(t, 5*time.Second, func() {
						stderr = captureStderr(t, func() {
							report, _, err = seamApply(SeamApplyOptions{
								Target:  root,
								Answers: defaultAns,
							})
						})
					})
					if err != nil {
						t.Fatalf("seamApply unexpected hard error (partial-write semantics apply): %v", err)
					}
					if report.GenerationFullyApplied {
						t.Fatalf("expected GenerationFullyApplied=false for %s/%s (non-regular destination must fail, never classify as unchanged/preserved)", ds.name, ks.name)
					}
					if report.LineagePath != "" {
						t.Fatalf("lineage must not advance; got LineagePath=%q", report.LineagePath)
					}
					if after, rerr := os.ReadFile(lineage.FilePath(root)); rerr != nil || !bytes.Equal(after, lineageBefore) {
						t.Fatalf("prior lineage.yml must stay byte-identical (err=%v)", rerr)
					}
					if after, rerr := os.ReadFile(originhash.FilePath(root)); rerr != nil || !bytes.Equal(after, originBefore) {
						t.Fatalf("prior origin-hashes.json must stay byte-identical (err=%v)", rerr)
					}
					found := false
					for _, o := range report.Outcomes {
						if o.Path == ds.rel {
							found = true
							if o.WriteState != substrate.WriteFailed {
								t.Fatalf("outcome %s: got WriteState=%s Action=%s Note=%q, want WriteFailed", ds.rel, o.WriteState, o.Action, o.Note)
							}
							for _, want := range []string{livePath, ks.wantKind, "nothing was written there", "remove or move the entry aside by hand"} {
								if !strings.Contains(o.Note, want) {
									t.Fatalf("outcome %s Note missing %q; got %q", ds.rel, want, o.Note)
								}
							}
						}
					}
					if !found {
						t.Fatalf("outcome %s missing from report", ds.rel)
					}
					for _, want := range []string{"seam: warning: generation did not fully apply", ds.rel, ks.wantKind} {
						if !strings.Contains(stderr, want) {
							t.Fatalf("stderr missing %q;\ngot:\n%s", want, stderr)
						}
					}
					if verifyEntry != nil {
						verifyEntry(t)
					}
					if sentinelPath != "" {
						if got := fileSHA256Hex(t, sentinelPath); got != sentinelSHA {
							t.Fatalf("symlink sentinel modified: got %s want %s", got, sentinelSHA)
						}
					}
					if neverCreated != "" {
						if _, statErr := os.Lstat(neverCreated); !os.IsNotExist(statErr) {
							t.Fatalf("dangling link target must not be created: %v", statErr)
						}
					}
				})
			}

			// Control: regular file at each of the three destinations behaves
			// identically to today (regenerated overwrites, unchanged noops,
			// consumer-edited preserves) and advances lineage cleanly.
			t.Run("ctrl", func(t *testing.T) {
				root, _, _ := seedInstalled(t)
				liveBytes := ds.prepare(t, root)
				livePath := filepath.Join(root, filepath.FromSlash(ds.rel))

				var report *substrate.ApplyReport
				var err error
				captureStderr(t, func() {
					report, _, err = seamApply(SeamApplyOptions{
						Target:  root,
						Answers: defaultAns,
					})
				})
				if err != nil {
					t.Fatalf("regular control %s failed: %v", ds.name, err)
				}
				if !report.GenerationFullyApplied {
					t.Fatalf("regular control %s: expected GenerationFullyApplied=true", ds.name)
				}
				if report.LineagePath != lineage.FilePath(root) {
					t.Fatalf("regular control %s: expected lineage advanced, got %q", ds.name, report.LineagePath)
				}
				found := false
				for _, o := range report.Outcomes {
					if o.Path == ds.rel {
						found = true
						if o.Action != ds.wantCtrl {
							t.Fatalf("regular control %s: got Action=%s, want %s (note=%q)", ds.name, o.Action, ds.wantCtrl, o.Note)
						}
						switch ds.wantCtrl {
						case substrate.ActionManagedOverwrite:
							if o.WriteState != substrate.WriteSucceeded {
								t.Fatalf("regular control regen: want WriteSucceeded, got %s", o.WriteState)
							}
							got, rerr := os.ReadFile(livePath)
							if rerr != nil || bytes.Equal(got, liveBytes) {
								t.Fatalf("regular control regen: expected canonical bytes restored (err=%v)", rerr)
							}
						case substrate.ActionManagedNoop:
							if o.WriteState != substrate.WriteNotAttempted {
								t.Fatalf("regular control unch: want WriteNotAttempted, got %s", o.WriteState)
							}
						case substrate.ActionManagedDiverged:
							if o.PreservedReason != managedfile.ConsumerEdit || o.WriteState != substrate.WriteNotAttempted {
								t.Fatalf("regular control pres: got reason=%q state=%s", o.PreservedReason, o.WriteState)
							}
							got, rerr := os.ReadFile(livePath)
							if rerr != nil || !bytes.Equal(got, liveBytes) {
								t.Fatalf("regular control pres: consumer edit not preserved (err=%v)", rerr)
							}
						}
					}
				}
				if !found {
					t.Fatalf("regular control %s: outcome %s missing", ds.name, ds.rel)
				}
			})
		})
	}

	// Inner Lstat->Read race inside buildLiveState: if a regular managed file
	// is swapped to a FIFO or symlink right between LstatRegularNoFollow and
	// ReadRegularNoFollow, buildLiveState MUST NOT classify it as Unreadable
	// preserved; it must route to Overwrite, fail with WriteFailed naming the
	// kind, and not advance lineage.
	for _, kind := range []string{"fifo", "sym"} {
		t.Run("race_"+kind, func(t *testing.T) {
			root, lineageBefore, _ := seedInstalled(t)
			sentinelDir := t.TempDir()
			sentinel, sentinelSHA := plantSentinel(t, sentinelDir, "race-"+kind)
			livePath := filepath.Join(root, filepath.FromSlash(nonRegenRel))

			afterPreflight := false
			withFaultHook(t, func(target string) {
				afterPreflight = true
			})
			swapped := false
			restore := safewrite.SetReadRegularTestHook(func(p string) {
				if !afterPreflight || swapped || p != livePath {
					return
				}
				swapped = true
				_ = os.Remove(livePath)
				if kind == "fifo" {
					if err := syscall.Mkfifo(livePath, 0o600); err != nil {
						t.Fatalf("mkfifo: %v", err)
					}
				} else {
					if err := os.Symlink(sentinel, livePath); err != nil {
						t.Fatalf("symlink: %v", err)
					}
				}
			})
			t.Cleanup(restore)

			var report *substrate.ApplyReport
			var err error
			runBoundedTest(t, 5*time.Second, func() {
				captureStderr(t, func() {
					report, _, err = seamApply(SeamApplyOptions{Target: root, Answers: defaultAns})
				})
			})
			if err != nil {
				t.Fatalf("seamApply unexpected hard error: %v", err)
			}
			if !swapped {
				t.Fatalf("fixture guard: inner Lstat->Read race hook did not fire for %s", nonRegenRel)
			}
			if report.GenerationFullyApplied {
				t.Fatalf("expected GenerationFullyApplied=false on inner Lstat->Read %s race", kind)
			}
			if after, rerr := os.ReadFile(lineage.FilePath(root)); rerr != nil || !bytes.Equal(after, lineageBefore) {
				t.Fatalf("lineage must not advance on inner Lstat->Read race (err=%v)", rerr)
			}
			wantKind := "a named pipe"
			if kind == "sym" {
				wantKind = "a symbolic link"
				if got := fileSHA256Hex(t, sentinel); got != sentinelSHA {
					t.Fatalf("sentinel modified on inner Lstat->Read symlink race")
				}
			}
			for _, o := range report.Outcomes {
				if o.Path == nonRegenRel {
					if o.WriteState != substrate.WriteFailed || !strings.Contains(o.Note, wantKind) {
						t.Fatalf("expected WriteFailed naming %q, got %+v", wantKind, o)
					}
				}
			}
		})
	}
}

// TestSafewriteW06_Lineage proves Defect 2 (W06 post-preflight lineage reads):
// inside a live apply, a FIFO, symlink, directory, or dangling symlink at
// lineage.yml is refused promptly by lineage.ReadNoFollow (before lin.Write),
// naming the path and entry kind, with nothing written to lineage and sentinel
// targets untouched, while earlier managed writes remain on disk and on the
// returned partial report. Also covers seam.go's post-apply lineage.ReadNoFollow,
// missing-lineage seeding, and regular-lineage idempotency.
func TestSafewriteW06_Lineage(t *testing.T) {
	defaultAns := map[string]string{"project_name": "p", "project_slug": "p", "coordinator_dir": ".local/coordinator"}
	const earlierRel = ".opencode/agents/build.md"

	cases := []struct {
		name     string
		wantKind string
		plant    func(t *testing.T, lp, sentinelDir string) (sentinel, sentinelSHA, neverCreated string, verify func(t *testing.T))
	}{
		{
			name:     "fifo_bounded",
			wantKind: "a named pipe",
			plant: func(t *testing.T, lp, _ string) (string, string, string, func(t *testing.T)) {
				_ = os.MkdirAll(filepath.Dir(lp), 0o755)
				_ = os.RemoveAll(lp)
				if err := syscall.Mkfifo(lp, 0o600); err != nil {
					t.Fatalf("mkfifo lineage: %v", err)
				}
				return "", "", "", func(t *testing.T) {
					if info, err := os.Lstat(lp); err != nil || info.Mode()&os.ModeNamedPipe == 0 {
						t.Fatalf("lineage FIFO must remain intact: info=%v err=%v", info, err)
					}
				}
			},
		},
		{
			name:     "symlink",
			wantKind: "a symbolic link",
			plant: func(t *testing.T, lp, sentinelDir string) (string, string, string, func(t *testing.T)) {
				sentinel, sha := plantSentinel(t, sentinelDir, "w06-sym")
				_ = os.MkdirAll(filepath.Dir(lp), 0o755)
				_ = os.RemoveAll(lp)
				if err := os.Symlink(sentinel, lp); err != nil {
					t.Fatalf("symlink lineage: %v", err)
				}
				return sentinel, sha, "", func(t *testing.T) {
					if info, err := os.Lstat(lp); err != nil || info.Mode()&os.ModeSymlink == 0 {
						t.Fatalf("lineage symlink must remain intact: info=%v err=%v", info, err)
					}
				}
			},
		},
		{
			name:     "directory",
			wantKind: "a directory",
			plant: func(t *testing.T, lp, _ string) (string, string, string, func(t *testing.T)) {
				_ = os.MkdirAll(filepath.Dir(lp), 0o755)
				_ = os.RemoveAll(lp)
				if err := os.Mkdir(lp, 0o755); err != nil {
					t.Fatalf("mkdir lineage: %v", err)
				}
				return "", "", "", func(t *testing.T) {
					if info, err := os.Lstat(lp); err != nil || !info.IsDir() {
						t.Fatalf("lineage directory must remain intact: info=%v err=%v", info, err)
					}
				}
			},
		},
		{
			name:     "dangling_symlink",
			wantKind: "a symbolic link",
			plant: func(t *testing.T, lp, sentinelDir string) (string, string, string, func(t *testing.T)) {
				never := filepath.Join(sentinelDir, "w06-never-created.yml")
				_ = os.MkdirAll(filepath.Dir(lp), 0o755)
				_ = os.RemoveAll(lp)
				if err := os.Symlink(never, lp); err != nil {
					t.Fatalf("dangling symlink lineage: %v", err)
				}
				return "", "", never, func(t *testing.T) {
					if info, err := os.Lstat(lp); err != nil || info.Mode()&os.ModeSymlink == 0 {
						t.Fatalf("lineage dangling symlink must remain intact: info=%v err=%v", info, err)
					}
				}
			},
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			root := t.TempDir()
			sentinelDir := t.TempDir()
			lp := lineage.FilePath(root)
			var sentinel, sentinelSHA, neverCreated string
			var verify func(t *testing.T)
			withFaultHook(t, func(target string) {
				sentinel, sentinelSHA, neverCreated, verify = tc.plant(t, lp, sentinelDir)
			})
			var report *substrate.ApplyReport
			var err error
			runBoundedTest(t, 5*time.Second, func() {
				captureStderr(t, func() {
					report, _, err = seamApply(SeamApplyOptions{
						Target:  root,
						Answers: defaultAns,
					})
				})
			})
			if err == nil {
				t.Fatalf("expected hard error for %s at lineage.yml", tc.name)
			}
			if !errors.Is(err, safewrite.ErrNonRegular) {
				t.Fatalf("expected error wrapping safewrite.ErrNonRegular, got %v", err)
			}
			for _, want := range []string{"read prior lineage:", lp, tc.wantKind, "nothing was written there", "remove or move the entry aside by hand"} {
				if !strings.Contains(err.Error(), want) {
					t.Fatalf("expected error to contain %q; got %v", want, err)
				}
			}
			if verify != nil {
				verify(t)
			}
			if sentinel != "" {
				if got := fileSHA256Hex(t, sentinel); got != sentinelSHA {
					t.Fatalf("W06 sentinel modified: got %s want %s", got, sentinelSHA)
				}
			}
			if neverCreated != "" {
				if _, statErr := os.Lstat(neverCreated); !os.IsNotExist(statErr) {
					t.Fatalf("W06 dangling lineage target must not be created: %v", statErr)
				}
			}
			assertEarlierManagedWriteRetained(t, root, report, earlierRel)
		})
	}

	// Post-apply seam.go:759 lineage.ReadNoFollow bounded FIFO test: swap
	// lineage.yml to a FIFO right before seamApply's post-apply renderID read
	// (the 2nd ReadRegularNoFollow call on lineage.yml after seamApplyFaultHook:
	// #1 is apply.go:351 prior-lineage read; #2 is seam.go:759 post-apply read).
	t.Run("post_apply_seam_read_fifo_bounded", func(t *testing.T) {
		root := t.TempDir()
		lp := lineage.FilePath(root)
		afterPreflight := false
		withFaultHook(t, func(target string) {
			afterPreflight = true
		})
		lineageReads := 0
		restore := safewrite.SetReadRegularTestHook(func(p string) {
			if !afterPreflight || p != lp {
				return
			}
			lineageReads++
			if lineageReads == 2 {
				_ = os.Remove(lp)
				if err := syscall.Mkfifo(lp, 0o600); err != nil {
					t.Fatalf("mkfifo post-apply lineage: %v", err)
				}
			}
		})
		t.Cleanup(restore)

		var err error
		var stderr string
		runBoundedTest(t, 5*time.Second, func() {
			stderr = captureStderr(t, func() {
				_, _, err = seamApply(SeamApplyOptions{
					Target:  root,
					Answers: defaultAns,
				})
			})
		})
		if err != nil {
			t.Fatalf("post-apply seam.go lineage read warning policy should stay non-fatal: %v", err)
		}
		if lineageReads < 2 {
			t.Fatalf("fixture guard: expected >=2 post-preflight lineage reads (Apply + seamApply), got %d", lineageReads)
		}
		if !strings.Contains(stderr, "post-apply lineage read refused") || !strings.Contains(stderr, "a named pipe") {
			t.Fatalf("expected stderr warning naming named pipe refusal; got:\n%s", stderr)
		}
	})

	// Missing lineage control: fresh apply seeds lineage.yml cleanly.
	t.Run("missing_lineage_seeded_control", func(t *testing.T) {
		root := t.TempDir()
		if lin, err := lineage.ReadNoFollow(root); lin != nil || err != nil {
			t.Fatalf("absent lineage.ReadNoFollow: got (%v, %v), want (nil, nil)", lin, err)
		}
		var report *substrate.ApplyReport
		var err error
		captureStderr(t, func() {
			report, _, err = seamApply(SeamApplyOptions{Target: root, Answers: defaultAns})
		})
		if err != nil || !report.GenerationFullyApplied || report.LineagePath != lineage.FilePath(root) {
			t.Fatalf("missing lineage apply failed: err=%v rep=%+v", err, report)
		}
		lin, err := lineage.ReadNoFollow(root)
		if err != nil || lin == nil || lin.Render.LastSuccessfulUpdateID == "" {
			t.Fatalf("seeded lineage unreadable via ReadNoFollow: lin=%+v err=%v", lin, err)
		}
	})

	// Regular lineage control: second apply keeps identical bytes (including
	// LastSuccessfulRenderAt) when update ID is unchanged.
	t.Run("regular_lineage_idempotent_control", func(t *testing.T) {
		root := t.TempDir()
		captureStderr(t, func() {
			if _, _, err := seamApply(SeamApplyOptions{Target: root, Answers: defaultAns}); err != nil {
				t.Fatalf("first apply: %v", err)
			}
		})
		before, err := os.ReadFile(lineage.FilePath(root))
		if err != nil {
			t.Fatalf("read first lineage: %v", err)
		}
		captureStderr(t, func() {
			if _, _, err := seamApply(SeamApplyOptions{Target: root, Answers: defaultAns}); err != nil {
				t.Fatalf("second apply: %v", err)
			}
		})
		after, err := os.ReadFile(lineage.FilePath(root))
		if err != nil {
			t.Fatalf("read second lineage: %v", err)
		}
		if !bytes.Equal(before, after) {
			t.Fatalf("regular lineage changed across idempotent apply:\nbefore:\n%s\nafter:\n%s", before, after)
		}
	})

	// Defect 3 (composed AGENTS.md lineage read): extend the W06 regression so
	// the fixture HAS .vh-agent-harness/AGENTS.mission.md and composeAgentsMd ->
	// composeAgentsMdBytes -> renderAgentsCoreTemplate ->
	// installRenderAnswersNoFollow -> lineage.ReadNoFollow is actually exercised
	// on live seamApply (and directly on composeAgentsMd) for a bounded FIFO, a
	// symlink, and a directory at lineage.yml, plus a regular-lineage + present-
	// mission control.
	t.Run("compose_agents_with_mission", func(t *testing.T) {
		const missionBody = "# Project Mission\nDefect 3 W06 composition regression.\n"
		const priorAgents = "# prior AGENTS.md sentinel\n"

		nonRegCases := []struct {
			name     string
			wantKind string
			plant    func(t *testing.T, lp, sentinelDir string) (sentinel, sentinelSHA string, verify func(t *testing.T))
		}{
			{
				name:     "fifo_bounded",
				wantKind: "a named pipe",
				plant: func(t *testing.T, lp, _ string) (string, string, func(t *testing.T)) {
					_ = os.RemoveAll(lp)
					if err := syscall.Mkfifo(lp, 0o600); err != nil {
						t.Fatalf("mkfifo lineage: %v", err)
					}
					return "", "", func(t *testing.T) {
						if info, err := os.Lstat(lp); err != nil || info.Mode()&os.ModeNamedPipe == 0 {
							t.Fatalf("lineage FIFO must remain intact: info=%v err=%v", info, err)
						}
					}
				},
			},
			{
				name:     "symlink",
				wantKind: "a symbolic link",
				plant: func(t *testing.T, lp, sentinelDir string) (string, string, func(t *testing.T)) {
					sentinel, sha := plantSentinel(t, sentinelDir, "w06-compose-sym")
					_ = os.RemoveAll(lp)
					if err := os.Symlink(sentinel, lp); err != nil {
						t.Fatalf("symlink lineage: %v", err)
					}
					return sentinel, sha, func(t *testing.T) {
						if info, err := os.Lstat(lp); err != nil || info.Mode()&os.ModeSymlink == 0 {
							t.Fatalf("lineage symlink must remain intact: info=%v err=%v", info, err)
						}
					}
				},
			},
			{
				name:     "directory",
				wantKind: "a directory",
				plant: func(t *testing.T, lp, _ string) (string, string, func(t *testing.T)) {
					_ = os.RemoveAll(lp)
					if err := os.Mkdir(lp, 0o755); err != nil {
						t.Fatalf("mkdir lineage: %v", err)
					}
					return "", "", func(t *testing.T) {
						if info, err := os.Lstat(lp); err != nil || !info.IsDir() {
							t.Fatalf("lineage directory must remain intact: info=%v err=%v", info, err)
						}
					}
				},
			},
		}

		for _, tc := range nonRegCases {
			t.Run(tc.name, func(t *testing.T) {
				root := t.TempDir()
				sentinelDir := t.TempDir()
				missionPath := filepath.Join(root, filepath.FromSlash(agentsMissionRel))
				if err := os.MkdirAll(filepath.Dir(missionPath), 0o755); err != nil {
					t.Fatalf("mkdir mission dir: %v", err)
				}
				if err := os.WriteFile(missionPath, []byte(missionBody), 0o644); err != nil {
					t.Fatalf("write mission: %v", err)
				}
				agentsPath := filepath.Join(root, composedAgentsRel)
				if err := os.WriteFile(agentsPath, []byte(priorAgents), 0o644); err != nil {
					t.Fatalf("seed prior AGENTS.md: %v", err)
				}

				lp := lineage.FilePath(root)
				afterPreflight := false
				withFaultHook(t, func(target string) {
					afterPreflight = true
				})
				var sentinel, sentinelSHA string
				var verify func(t *testing.T)
				lineageReads := 0
				restore := safewrite.SetReadRegularTestHook(func(p string) {
					if !afterPreflight || p != lp {
						return
					}
					lineageReads++
					// Post-preflight lineage reads during live seamApply with
					// AGENTS.mission.md present:
					//   #1 apply.go:355 prior-lineage read (then lin.Write writes lineage.yml)
					//   #2 seam.go:1391 composeAgentsMd -> renderAgentsCoreTemplate -> installRenderAnswersNoFollow
					//   #3 seam.go:765 post-apply manifest renderID read
					if lineageReads == 2 {
						sentinel, sentinelSHA, verify = tc.plant(t, lp, sentinelDir)
					}
				})
				t.Cleanup(restore)

				var err error
				var stderr string
				runBoundedTest(t, 5*time.Second, func() {
					stderr = captureStderr(t, func() {
						_, _, err = seamApply(SeamApplyOptions{
							Target:  root,
							Answers: defaultAns,
						})
					})
				})
				if err != nil {
					t.Fatalf("seamApply composeAgentsMd warning policy should stay non-fatal: %v", err)
				}
				if lineageReads < 3 {
					t.Fatalf("fixture guard: expected >=3 post-preflight lineage reads (Apply + composeAgentsMd + seamApply), got %d", lineageReads)
				}
				for _, want := range []string{"seam: warning: AGENTS.md compose failed:", "read lineage:", lp, tc.wantKind, "nothing was written there", "remove or move the entry aside by hand"} {
					if !strings.Contains(stderr, want) {
						t.Fatalf("expected stderr warning containing %q; got:\n%s", want, stderr)
					}
				}
				if got, rerr := os.ReadFile(agentsPath); rerr != nil || string(got) != priorAgents {
					t.Fatalf("AGENTS.md must not be overwritten when compose lineage read is refused: got %q err=%v", got, rerr)
				}
				if verify != nil {
					verify(t)
				}
				if sentinel != "" {
					if got := fileSHA256Hex(t, sentinel); got != sentinelSHA {
						t.Fatalf("W06 compose sentinel modified: got %s want %s", got, sentinelSHA)
					}
				}

				// Direct composeAgentsMd refusal check on the same planted entry.
				var directErr error
				runBoundedTest(t, 5*time.Second, func() {
					directErr = composeAgentsMd(root)
				})
				if !errors.Is(directErr, safewrite.ErrNonRegular) {
					t.Fatalf("composeAgentsMd direct (%s): expected safewrite.ErrNonRegular, got %v", tc.name, directErr)
				}
				for _, want := range []string{"read lineage:", lp, tc.wantKind} {
					if !strings.Contains(directErr.Error(), want) {
						t.Fatalf("composeAgentsMd direct (%s) error %q missing %q", tc.name, directErr.Error(), want)
					}
				}
				if got, rerr := os.ReadFile(agentsPath); rerr != nil || string(got) != priorAgents {
					t.Fatalf("AGENTS.md modified on direct composeAgentsMd refusal: got %q err=%v", got, rerr)
				}
			})
		}

		t.Run("regular_lineage_control", func(t *testing.T) {
			root := t.TempDir()
			missionPath := filepath.Join(root, filepath.FromSlash(agentsMissionRel))
			if err := os.MkdirAll(filepath.Dir(missionPath), 0o755); err != nil {
				t.Fatalf("mkdir mission dir: %v", err)
			}
			if err := os.WriteFile(missionPath, []byte(missionBody), 0o644); err != nil {
				t.Fatalf("write mission: %v", err)
			}
			captureStderr(t, func() {
				if _, _, err := seamApply(SeamApplyOptions{Target: root, Answers: defaultAns}); err != nil {
					t.Fatalf("first apply with mission: %v", err)
				}
			})
			agentsBefore, err := os.ReadFile(filepath.Join(root, composedAgentsRel))
			if err != nil || !strings.Contains(string(agentsBefore), missionBody) {
				t.Fatalf("composed AGENTS.md missing mission body (err=%v)", err)
			}
			lineageBefore, err := os.ReadFile(lineage.FilePath(root))
			if err != nil {
				t.Fatalf("read lineage: %v", err)
			}
			captureStderr(t, func() {
				if _, _, err := seamApply(SeamApplyOptions{Target: root, Answers: defaultAns}); err != nil {
					t.Fatalf("second apply with mission: %v", err)
				}
			})
			agentsAfter, err := os.ReadFile(filepath.Join(root, composedAgentsRel))
			if err != nil || !bytes.Equal(agentsBefore, agentsAfter) {
				t.Fatalf("composed AGENTS.md drifted across idempotent apply (err=%v)", err)
			}
			lineageAfter, err := os.ReadFile(lineage.FilePath(root))
			if err != nil || !bytes.Equal(lineageBefore, lineageAfter) {
				t.Fatalf("regular lineage changed across idempotent apply with mission (err=%v)", err)
			}
		})
	})
}

// TestSafewriteDefect1_PostPreflightStoreReads proves Defect 1: post-preflight
// reads of the origin-hash store (apply.go:202, seam.go:806, accept_platform.go:222)
// and rendered-outputs manifest (seam.go:602) route through safewrite.ReadRegularNoFollow
// (originhash.ReadNoFollow / renderstate.ReadNoFollow). A FIFO (bounded),
// symlink, directory, or dangling symlink at either path on a live update (or
// accept-platform for origin-hashes.json) is refused promptly with an actionable
// error naming path, entry kind, and remedy, with nothing written to any
// sentinel and planted entries untouched. Regular and absent controls succeed.
func TestSafewriteDefect1_PostPreflightStoreReads(t *testing.T) {
	defaultAns := map[string]string{"project_name": "p", "project_slug": "p", "coordinator_dir": ".local/coordinator"}

	seedBaseline := func(t *testing.T) string {
		t.Helper()
		root := t.TempDir()
		var out bytes.Buffer
		captureStderr(t, func() {
			if _, _, err := executeRepoUpdate(repoUpdateOptions{Target: root, Out: &out}); err != nil {
				t.Fatalf("seed baseline update: %v", err)
			}
		})
		return root
	}

	kindSpecs := []struct {
		name     string
		wantKind string
		plant    func(t *testing.T, p, sentinelDir, body string) (sentinel, sentinelSHA, neverCreated string, verify func(t *testing.T))
	}{
		{
			name:     "fifo_bounded",
			wantKind: "a named pipe",
			plant: func(t *testing.T, p, _, _ string) (string, string, string, func(t *testing.T)) {
				_ = os.MkdirAll(filepath.Dir(p), 0o755)
				_ = os.RemoveAll(p)
				if err := syscall.Mkfifo(p, 0o600); err != nil {
					t.Fatalf("mkfifo %s: %v", p, err)
				}
				return "", "", "", func(t *testing.T) {
					if info, err := os.Lstat(p); err != nil || info.Mode()&os.ModeNamedPipe == 0 {
						t.Fatalf("FIFO must remain intact at %s: info=%v err=%v", p, info, err)
					}
				}
			},
		},
		{
			name:     "symlink",
			wantKind: "a symbolic link",
			plant: func(t *testing.T, p, sentinelDir, body string) (string, string, string, func(t *testing.T)) {
				sentinel := filepath.Join(sentinelDir, "store-sentinel.json")
				if err := os.WriteFile(sentinel, []byte(body), 0o644); err != nil {
					t.Fatalf("write sentinel: %v", err)
				}
				sha := fileSHA256Hex(t, sentinel)
				_ = os.MkdirAll(filepath.Dir(p), 0o755)
				_ = os.RemoveAll(p)
				if err := os.Symlink(sentinel, p); err != nil {
					t.Fatalf("symlink %s: %v", p, err)
				}
				return sentinel, sha, "", func(t *testing.T) {
					if info, err := os.Lstat(p); err != nil || info.Mode()&os.ModeSymlink == 0 {
						t.Fatalf("symlink must remain intact at %s: info=%v err=%v", p, info, err)
					}
				}
			},
		},
		{
			name:     "directory",
			wantKind: "a directory",
			plant: func(t *testing.T, p, _, _ string) (string, string, string, func(t *testing.T)) {
				_ = os.MkdirAll(filepath.Dir(p), 0o755)
				_ = os.RemoveAll(p)
				if err := os.Mkdir(p, 0o755); err != nil {
					t.Fatalf("mkdir %s: %v", p, err)
				}
				return "", "", "", func(t *testing.T) {
					if info, err := os.Lstat(p); err != nil || !info.IsDir() {
						t.Fatalf("directory must remain intact at %s: info=%v err=%v", p, info, err)
					}
				}
			},
		},
		{
			name:     "dangling_symlink",
			wantKind: "a symbolic link",
			plant: func(t *testing.T, p, sentinelDir, _ string) (string, string, string, func(t *testing.T)) {
				never := filepath.Join(sentinelDir, "store-never-created.json")
				_ = os.MkdirAll(filepath.Dir(p), 0o755)
				_ = os.RemoveAll(p)
				if err := os.Symlink(never, p); err != nil {
					t.Fatalf("dangling symlink %s: %v", p, err)
				}
				return "", "", never, func(t *testing.T) {
					if info, err := os.Lstat(p); err != nil || info.Mode()&os.ModeSymlink == 0 {
						t.Fatalf("dangling symlink must remain intact at %s: info=%v err=%v", p, info, err)
					}
				}
			},
		},
	}

	t.Run("origin_hash_live_update", func(t *testing.T) {
		const validOriginBody = "{\"schema_version\":\"1\",\"origin_hashes\":{}}\n"
		for _, ks := range kindSpecs {
			t.Run(ks.name, func(t *testing.T) {
				root := seedBaseline(t)
				sentinelDir := t.TempDir()
				storePath := originhash.FilePath(root)
				var sentinel, sentinelSHA, neverCreated string
				var verify func(t *testing.T)
				withFaultHook(t, func(target string) {
					sentinel, sentinelSHA, neverCreated, verify = ks.plant(t, storePath, sentinelDir, validOriginBody)
				})
				var out bytes.Buffer
				var err error
				runBoundedTest(t, 5*time.Second, func() {
					captureStderr(t, func() {
						_, _, err = executeRepoUpdate(repoUpdateOptions{Target: root, Out: &out})
					})
				})
				if !errors.Is(err, safewrite.ErrNonRegular) {
					t.Fatalf("expected safewrite.ErrNonRegular for %s at origin-hashes.json, got %v", ks.name, err)
				}
				for _, want := range []string{"load origin-hash store:", "originhash: read store:", storePath, ks.wantKind, "nothing was written there", "remove or move the entry aside by hand"} {
					if !strings.Contains(err.Error(), want) {
						t.Fatalf("error %q missing %q", err.Error(), want)
					}
				}
				if verify != nil {
					verify(t)
				}
				if sentinel != "" {
					if got := fileSHA256Hex(t, sentinel); got != sentinelSHA {
						t.Fatalf("origin sentinel modified: got %s want %s", got, sentinelSHA)
					}
				}
				if neverCreated != "" {
					if _, statErr := os.Lstat(neverCreated); !os.IsNotExist(statErr) {
						t.Fatalf("dangling origin target must not be created: %v", statErr)
					}
				}
			})
		}
	})

	t.Run("rendered_manifest_live_update", func(t *testing.T) {
		const validManifestBody = "{\"manifest_version\":\"1\",\"entries\":[]}\n"
		for _, ks := range kindSpecs {
			t.Run(ks.name, func(t *testing.T) {
				root := seedBaseline(t)
				sentinelDir := t.TempDir()
				manifestPath := renderstate.FilePath(root)
				var sentinel, sentinelSHA, neverCreated string
				var verify func(t *testing.T)
				withFaultHook(t, func(target string) {
					sentinel, sentinelSHA, neverCreated, verify = ks.plant(t, manifestPath, sentinelDir, validManifestBody)
				})
				var out bytes.Buffer
				var err error
				runBoundedTest(t, 5*time.Second, func() {
					captureStderr(t, func() {
						_, _, err = executeRepoUpdate(repoUpdateOptions{Target: root, Out: &out})
					})
				})
				if !errors.Is(err, safewrite.ErrNonRegular) {
					t.Fatalf("expected safewrite.ErrNonRegular for %s at rendered-outputs.json, got %v", ks.name, err)
				}
				for _, want := range []string{"load rendered-outputs manifest:", "renderstate: read manifest:", manifestPath, ks.wantKind, "nothing was written there", "remove or move the entry aside by hand"} {
					if !strings.Contains(err.Error(), want) {
						t.Fatalf("error %q missing %q", err.Error(), want)
					}
				}
				if verify != nil {
					verify(t)
				}
				if sentinel != "" {
					if got := fileSHA256Hex(t, sentinel); got != sentinelSHA {
						t.Fatalf("manifest sentinel modified: got %s want %s", got, sentinelSHA)
					}
				}
				if neverCreated != "" {
					if _, statErr := os.Lstat(neverCreated); !os.IsNotExist(statErr) {
						t.Fatalf("dangling manifest target must not be created: %v", statErr)
					}
				}
			})
		}
	})

	t.Run("accept_platform_origin_hash", func(t *testing.T) {
		const validOriginBody = "{\"schema_version\":\"1\",\"origin_hashes\":{}}\n"
		for _, ks := range kindSpecs {
			t.Run(ks.name, func(t *testing.T) {
				root := seedBaseline(t)
				sentinelDir := t.TempDir()
				storePath := originhash.FilePath(root)
				sentinel, sentinelSHA, neverCreated, verify := ks.plant(t, storePath, sentinelDir, validOriginBody)
				var aerr error
				runBoundedTest(t, 5*time.Second, func() {
					_, aerr = seamAcceptPlatformOut(t, root, ".opencode/agents/build.md")
				})
				if !errors.Is(aerr, safewrite.ErrNonRegular) {
					t.Fatalf("accept-platform expected safewrite.ErrNonRegular for %s at origin-hashes.json, got %v", ks.name, aerr)
				}
				for _, want := range []string{"origin store unreadable:", storePath, ks.wantKind, "remove or move the entry aside by hand"} {
					if !strings.Contains(aerr.Error(), want) {
						t.Fatalf("accept-platform error %q missing %q", aerr.Error(), want)
					}
				}
				if verify != nil {
					verify(t)
				}
				if sentinel != "" {
					if got := fileSHA256Hex(t, sentinel); got != sentinelSHA {
						t.Fatalf("accept-platform origin sentinel modified: got %s want %s", got, sentinelSHA)
					}
				}
				if neverCreated != "" {
					if _, statErr := os.Lstat(neverCreated); !os.IsNotExist(statErr) {
						t.Fatalf("dangling origin target must not be created: %v", statErr)
					}
				}
			})
		}
	})

	t.Run("controls_regular_and_absent", func(t *testing.T) {
		// Regular stores: steady live update succeeds and preserves regular stores.
		root := seedBaseline(t)
		var out bytes.Buffer
		var report *substrate.ApplyReport
		var err error
		captureStderr(t, func() {
			report, _, err = executeRepoUpdate(repoUpdateOptions{Target: root, Out: &out})
		})
		if err != nil || !report.GenerationFullyApplied {
			t.Fatalf("regular stores live update failed: err=%v rep=%+v", err, report)
		}

		// Absent stores: remove both stores and re-run live update -> clean bootstrap.
		rootAbsent := t.TempDir()
		captureStderr(t, func() {
			report, _, err = seamApply(SeamApplyOptions{Target: rootAbsent, Answers: defaultAns})
		})
		if err != nil || !report.GenerationFullyApplied {
			t.Fatalf("absent stores live apply failed: err=%v rep=%+v", err, report)
		}
		if s, serr := originhash.ReadNoFollow(rootAbsent); serr != nil || s == nil || len(s.OriginHashes) == 0 {
			t.Fatalf("expected origin store bootstrapped cleanly: s=%+v err=%v", s, serr)
		}
		if m, merr := renderstate.ReadNoFollow(rootAbsent); merr != nil || m == nil {
			t.Fatalf("expected rendered-outputs manifest bootstrapped cleanly: m=%+v err=%v", m, merr)
		}
	})
}

// TestSafewriteW19_AcceptPlatform_LiveReadRace verifies that acceptOnePath's
// step-3 live read (buildAcceptLiveStateChecked -> safewrite.ReadRegularNoFollow)
// refuses a FIFO or symlink swapped in right after step 2b without blocking or
// following the symlink, leaving the sentinel untouched.
func TestSafewriteW19_AcceptPlatform_LiveReadRace(t *testing.T) {
	for _, kind := range []string{"fifo", "sym"} {
		t.Run(kind, func(t *testing.T) {
			root := t.TempDir()
			sentinelDir := t.TempDir()
			sentinel, before := plantSentinel(t, sentinelDir, "w19-read-"+kind)
			isolateUserRoster(t)
			arrangeForeignLeafPrompt(t, root)
			livePath := filepath.Join(root, filepath.FromSlash(resolver.LeafPromptRelPath))

			swapped := false
			prevRead := acceptReadLiveFile
			t.Cleanup(func() { acceptReadLiveFile = prevRead })
			acceptReadLiveFile = func(p string) ([]byte, error) {
				if p == livePath && !swapped {
					swapped = true
					_ = os.Remove(livePath)
					if kind == "fifo" {
						if err := syscall.Mkfifo(livePath, 0o600); err != nil {
							t.Fatalf("mkfifo: %v", err)
						}
					} else {
						if err := os.Symlink(sentinel, livePath); err != nil {
							t.Fatalf("symlink: %v", err)
						}
					}
				}
				return prevRead(p)
			}
			readCalled := false
			var readErr error
			restore := safewrite.SetReadRegularTestHooks(nil, func(p string, err error) {
				if p == livePath {
					readCalled = true
					readErr = err
				}
			})
			t.Cleanup(restore)

			var ap string
			var aerr error
			runBoundedTest(t, 5*time.Second, func() {
				ap, aerr = seamAcceptPlatformOut(t, root, resolver.LeafPromptRelPath)
			})
			if !swapped || !readCalled || !errors.Is(readErr, safewrite.ErrNonRegular) {
				t.Fatalf("fixture guard: W19 live read must reach safewrite.ReadRegularNoFollow and fail with ErrNonRegular: swapped=%v called=%v err=%v", swapped, readCalled, readErr)
			}
			wantKind := "a named pipe"
			if kind == "sym" {
				wantKind = "a symbolic link"
			}
			assertAcceptRefused(t, ap, aerr, resolver.LeafPromptRelPath, wantKind)
			if got := fileSHA256Hex(t, sentinel); got != before {
				t.Fatalf("W19 live-read sentinel modified: %s != %s", got, before)
			}
		})
	}
}

// TestSafewriteGap2_ManagedCoreReadNoFollow proves Gap 2: the managed
// destination .vh-agent-harness/AGENTS.core.md is read inside
// composeAgentsMdBytes through safewrite.ReadRegularNoFollow
// (readManagedCoreInput), NEVER through readProjectInput's symlink-following
// branch. A symlink (pointing to a regular core file!), dangling symlink,
// bounded FIFO, or directory at AGENTS.core.md is refused promptly with an
// actionable error naming path + entry kind, wrapping both errNonRegularInput
// and safewrite.ErrNonRegular, aborting composition and leaving prior AGENTS.md
// and any sentinel untouched. Regular AGENTS.core.md composes byte-identically,
// and the dotfiles symlink exception remains intact ONLY for AGENTS.mission.md.
func TestSafewriteGap2_ManagedCoreReadNoFollow(t *testing.T) {
	defaultAns := map[string]string{"project_name": "p", "project_slug": "p", "coordinator_dir": ".local/coordinator"}
	const missionBody = "# Project Mission\nGap 2 managed-core regression.\n"
	const priorAgents = "# prior AGENTS.md sentinel\n"

	cases := []struct {
		name     string
		wantKind string
		plant    func(t *testing.T, corePath, sentinelDir string) (sentinel, sentinelSHA, neverCreated string, verify func(t *testing.T))
	}{
		{
			name:     "symlink_to_regular_core_refused",
			wantKind: "a symbolic link",
			plant: func(t *testing.T, corePath, sentinelDir string) (string, string, string, func(t *testing.T)) {
				sentinel := filepath.Join(sentinelDir, "core-sentinel.md")
				if err := os.WriteFile(sentinel, []byte("# Foreign Core Rules\nMUST NOT BE FOLLOWED\n"), 0o644); err != nil {
					t.Fatalf("write core sentinel: %v", err)
				}
				sha := fileSHA256Hex(t, sentinel)
				_ = os.RemoveAll(corePath)
				if err := os.Symlink(sentinel, corePath); err != nil {
					t.Fatalf("symlink AGENTS.core.md: %v", err)
				}
				return sentinel, sha, "", func(t *testing.T) {
					if info, err := os.Lstat(corePath); err != nil || info.Mode()&os.ModeSymlink == 0 {
						t.Fatalf("AGENTS.core.md symlink must remain intact: info=%v err=%v", info, err)
					}
				}
			},
		},
		{
			name:     "dangling_symlink_refused",
			wantKind: "a symbolic link",
			plant: func(t *testing.T, corePath, sentinelDir string) (string, string, string, func(t *testing.T)) {
				never := filepath.Join(sentinelDir, "never-created-core.md")
				_ = os.RemoveAll(corePath)
				if err := os.Symlink(never, corePath); err != nil {
					t.Fatalf("dangling symlink AGENTS.core.md: %v", err)
				}
				return "", "", never, func(t *testing.T) {
					if info, err := os.Lstat(corePath); err != nil || info.Mode()&os.ModeSymlink == 0 {
						t.Fatalf("AGENTS.core.md dangling symlink must remain intact: info=%v err=%v", info, err)
					}
				}
			},
		},
		{
			name:     "fifo_bounded",
			wantKind: "a named pipe",
			plant: func(t *testing.T, corePath, _ string) (string, string, string, func(t *testing.T)) {
				_ = os.RemoveAll(corePath)
				if err := syscall.Mkfifo(corePath, 0o600); err != nil {
					t.Fatalf("mkfifo AGENTS.core.md: %v", err)
				}
				return "", "", "", func(t *testing.T) {
					if info, err := os.Lstat(corePath); err != nil || info.Mode()&os.ModeNamedPipe == 0 {
						t.Fatalf("AGENTS.core.md FIFO must remain intact: info=%v err=%v", info, err)
					}
				}
			},
		},
		{
			name:     "directory",
			wantKind: "a directory",
			plant: func(t *testing.T, corePath, _ string) (string, string, string, func(t *testing.T)) {
				_ = os.RemoveAll(corePath)
				if err := os.Mkdir(corePath, 0o755); err != nil {
					t.Fatalf("mkdir AGENTS.core.md: %v", err)
				}
				return "", "", "", func(t *testing.T) {
					if info, err := os.Lstat(corePath); err != nil || !info.IsDir() {
						t.Fatalf("AGENTS.core.md directory must remain intact: info=%v err=%v", info, err)
					}
				}
			},
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			root := t.TempDir()
			sentinelDir := t.TempDir()
			missionPath := filepath.Join(root, filepath.FromSlash(agentsMissionRel))
			corePath := filepath.Join(root, filepath.FromSlash(agentsCoreRel))
			agentsPath := filepath.Join(root, composedAgentsRel)
			if err := os.MkdirAll(filepath.Dir(missionPath), 0o755); err != nil {
				t.Fatalf("mkdir: %v", err)
			}
			if err := os.WriteFile(missionPath, []byte(missionBody), 0o644); err != nil {
				t.Fatalf("write mission: %v", err)
			}
			if err := os.WriteFile(agentsPath, []byte(priorAgents), 0o644); err != nil {
				t.Fatalf("seed prior AGENTS.md: %v", err)
			}

			// First: live seamApply where substrate.Apply writes the regular
			// AGENTS.core.md cleanly, then AGENTS.core.md is swapped right when
			// composeAgentsMd -> composeAgentsMdBytes -> readManagedCoreInput
			// calls safewrite.ReadRegularNoFollow(corePath).
			var sentinel, sentinelSHA, neverCreated string
			var verify func(t *testing.T)
			swapped := false
			readCalled := false
			var readErr error
			restore := safewrite.SetReadRegularTestHooks(
				func(p string) {
					if p == corePath && !swapped {
						swapped = true
						sentinel, sentinelSHA, neverCreated, verify = tc.plant(t, corePath, sentinelDir)
					}
				},
				func(p string, err error) {
					if p == corePath {
						readCalled = true
						readErr = err
					}
				},
			)
			t.Cleanup(restore)

			var err error
			var stderr string
			runBoundedTest(t, 5*time.Second, func() {
				stderr = captureStderr(t, func() {
					_, _, err = seamApply(SeamApplyOptions{
						Target:  root,
						Answers: defaultAns,
					})
				})
			})
			if err != nil {
				t.Fatalf("seamApply composeAgentsMd warning policy should stay non-fatal: %v", err)
			}
			if !swapped || !readCalled || !errors.Is(readErr, safewrite.ErrNonRegular) {
				t.Fatalf("managed core read must reach safewrite.ReadRegularNoFollow and return ErrNonRegular: swapped=%v called=%v err=%v", swapped, readCalled, readErr)
			}
			for _, want := range []string{"seam: warning: AGENTS.md compose failed:", agentsCoreRel + " is " + tc.wantKind + ", not a regular file", "Remove or move the entry aside by hand"} {
				if !strings.Contains(stderr, want) {
					t.Fatalf("expected stderr warning containing %q; got:\n%s", want, stderr)
				}
			}
			if got, rerr := os.ReadFile(agentsPath); rerr != nil || string(got) != priorAgents {
				t.Fatalf("AGENTS.md must remain untouched when managed core read is refused: got %q err=%v", got, rerr)
			}
			if verify != nil {
				verify(t)
			}
			if sentinel != "" {
				if got := fileSHA256Hex(t, sentinel); got != sentinelSHA {
					t.Fatalf("core sentinel modified: got %s want %s", got, sentinelSHA)
				}
			}
			if neverCreated != "" {
				if _, statErr := os.Lstat(neverCreated); !os.IsNotExist(statErr) {
					t.Fatalf("dangling core target must not be created: %v", statErr)
				}
			}

			// Second: direct composeAgentsMdBytes and composeAgentsMd calls on
			// the planted entry prove both error sentinels and zero compose output.
			var directBytes []byte
			var directPresent bool
			var directErr error
			runBoundedTest(t, 5*time.Second, func() {
				directBytes, directPresent, directErr = composeAgentsMdBytes(root)
			})
			if directBytes != nil || directPresent {
				t.Fatalf("composeAgentsMdBytes (%s): expected (nil, false), got (%d bytes, %v)", tc.name, len(directBytes), directPresent)
			}
			if !errors.Is(directErr, errNonRegularInput) || !errors.Is(directErr, safewrite.ErrNonRegular) {
				t.Fatalf("composeAgentsMdBytes (%s): expected error wrapping errNonRegularInput and safewrite.ErrNonRegular, got %v", tc.name, directErr)
			}
			for _, want := range []string{agentsCoreRel + " is " + tc.wantKind + ", not a regular file", "Remove or move the entry aside by hand"} {
				if !strings.Contains(directErr.Error(), want) {
					t.Fatalf("composeAgentsMdBytes (%s) error %q missing %q", tc.name, directErr.Error(), want)
				}
			}
			var composeErr error
			runBoundedTest(t, 5*time.Second, func() {
				composeErr = composeAgentsMd(root)
			})
			if !errors.Is(composeErr, safewrite.ErrNonRegular) {
				t.Fatalf("composeAgentsMd (%s): expected safewrite.ErrNonRegular, got %v", tc.name, composeErr)
			}
			if got, rerr := os.ReadFile(agentsPath); rerr != nil || string(got) != priorAgents {
				t.Fatalf("AGENTS.md modified on direct composeAgentsMd refusal: got %q err=%v", got, rerr)
			}
		})
	}

	// Control 1: regular AGENTS.core.md + regular AGENTS.mission.md composes
	// cleanly through safewrite.ReadRegularNoFollow with byte-identical output.
	t.Run("regular_core_control", func(t *testing.T) {
		root := t.TempDir()
		missionPath := filepath.Join(root, filepath.FromSlash(agentsMissionRel))
		corePath := filepath.Join(root, filepath.FromSlash(agentsCoreRel))
		if err := os.MkdirAll(filepath.Dir(missionPath), 0o755); err != nil {
			t.Fatalf("mkdir: %v", err)
		}
		if err := os.WriteFile(missionPath, []byte(missionBody), 0o644); err != nil {
			t.Fatalf("write mission: %v", err)
		}
		readCalled := false
		var readErr error
		restore := safewrite.SetReadRegularTestHooks(nil, func(p string, err error) {
			if p == corePath {
				readCalled = true
				readErr = err
			}
		})
		t.Cleanup(restore)

		var err error
		captureStderr(t, func() {
			_, _, err = seamApply(SeamApplyOptions{Target: root, Answers: defaultAns})
		})
		if err != nil {
			t.Fatalf("regular core seamApply failed: %v", err)
		}
		if !readCalled || readErr != nil {
			t.Fatalf("expected ReadRegularNoFollow to succeed on regular AGENTS.core.md: called=%v err=%v", readCalled, readErr)
		}
		composed, rerr := os.ReadFile(filepath.Join(root, composedAgentsRel))
		if rerr != nil || !strings.Contains(string(composed), missionBody) {
			t.Fatalf("composed AGENTS.md missing mission body: err=%v", rerr)
		}
	})

	// Control 2: operator-input exception stays intact ONLY for AGENTS.mission.md
	// (a dotfiles symlink to a regular mission file still composes cleanly when
	// AGENTS.core.md is a regular file).
	t.Run("symlinked_mission_exception_preserved", func(t *testing.T) {
		root := t.TempDir()
		dotfiles := t.TempDir()
		missionTarget := filepath.Join(dotfiles, "AGENTS.mission.md")
		if err := os.WriteFile(missionTarget, []byte(missionBody), 0o644); err != nil {
			t.Fatalf("write dotfiles mission: %v", err)
		}
		missionLink := filepath.Join(root, filepath.FromSlash(agentsMissionRel))
		if err := os.MkdirAll(filepath.Dir(missionLink), 0o755); err != nil {
			t.Fatalf("mkdir: %v", err)
		}
		if err := os.Symlink(missionTarget, missionLink); err != nil {
			t.Fatalf("symlink mission: %v", err)
		}
		var err error
		captureStderr(t, func() {
			_, _, err = seamApply(SeamApplyOptions{Target: root, Answers: defaultAns})
		})
		if err != nil {
			t.Fatalf("symlinked AGENTS.mission.md seamApply failed: %v", err)
		}
		composed, rerr := os.ReadFile(filepath.Join(root, composedAgentsRel))
		if rerr != nil || !strings.Contains(string(composed), missionBody) {
			t.Fatalf("composed AGENTS.md missing symlinked mission body: err=%v", rerr)
		}
	})
}
