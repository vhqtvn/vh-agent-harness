package cli

// pause_new_work_test.go verifies the Go half of the repo-scoped pause on new
// work (memo-4): the sentinel read contract mirrored from the JS module, and
// the engage/status/disengage CLI verbs. The behavioral crux (engaged refuses
// covered new work while in-flight work is untouched) is cross-verified in the
// JS black-box suite (tests/scripts/pause-new-work.test.js), which drives the
// real state-lib.js + bgshell + plugin paths. These Go tests pin the sentinel
// contract and the operator UX in isolation.
//
// FIXTURE ISOLATION (load-bearing). No test touches a real state root:
//
//   - Every test builds its own harness-style repo fixture under t.TempDir()
//     and pins OPENCODE_STATE_ROOT, so an override inherited from the
//     operator's environment can never redirect a sentinel write or delete at
//     a real state root.
//   - pauseProjectRoot resolves from the process cwd, so every test that runs
//     a verb first proves the cwd resolves to the fixture (never to a real
//     harness install) and that the resolved sentinel path lies inside the
//     fixture.
//   - Tests that need a cwd with NO harness install skip when their temp dir
//     is nested inside one, instead of aiming the verbs at that install.
//   - The one child process that runs a writer (the inherited-override test)
//     is entered through a command-line protocol only. Before it writes, it
//     checks that the directory it was pointed at carries the parent's random
//     fixture token, that its cwd resolves to exactly that directory, and that
//     the sentinel lies inside it. No environment variable can select it.
//   - Every product writer call is immediately preceded by a check that the
//     exact path it is about to use lies inside the test's own fixture. For
//     engage that is the directory the body is staged in and, when the
//     sentinel is a symbolic link, the final target too — not only the
//     sentinel path.
//
// These tests use runWithCwd (process-global cwd) and t.Setenv (process-global
// env), so they MUST NOT use t.Parallel(). A few tests also swap a package
// variable — pauseRenameFile (the rename step of the engage writer) to force a
// failure or to read mid-replacement, pauseResolveWriteTarget (its target
// resolution) to hand it a wrong answer, pauseStatFile (its identity check) to
// interleave another writer — and each puts the original back through
// t.Cleanup, so a failing assertion can never leave a stub behind.

import (
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"runtime"
	"sort"
	"strings"
	"sync/atomic"
	"testing"
	"time"
	"unicode"
	"unicode/utf8"

	"github.com/spf13/cobra"

	corpus "github.com/vhqtvn/vh-agent-harness"
)

const pauseRunShapeFixture = "runtime:\n  backend: host-shell\n"

// pauseRFC3339Seconds is the timestamp form the Go writer emits
// (time.Now().UTC().Format(time.RFC3339)). The JS writer emits milliseconds.
var pauseRFC3339Seconds = regexp.MustCompile(`^\d{4}-\d{2}-\d{2}T\d{2}:\d{2}:\d{2}Z$`)

type pauseFixture struct {
	root     string // harness-style repo fixture (carries the run-shape marker)
	stateDir string // default state root: <root>/.opencode/state
	sentinel string // default sentinel: <stateDir>/pause-new-work.json
}

// newPauseFixtureRaw builds the fixture without touching the environment.
func newPauseFixtureRaw(t *testing.T) pauseFixture {
	t.Helper()
	root := t.TempDir()
	stateDir := filepath.Join(root, ".opencode", "state")
	for _, dir := range []string{filepath.Join(root, ".vh-agent-harness"), stateDir} {
		if err := os.MkdirAll(dir, 0o755); err != nil {
			t.Fatalf("mkdir %s: %v", dir, err)
		}
	}
	rsPath := filepath.Join(root, ".vh-agent-harness", "run-shape.yml")
	if err := os.WriteFile(rsPath, []byte(pauseRunShapeFixture), 0o644); err != nil {
		t.Fatalf("write %s: %v", rsPath, err)
	}
	return pauseFixture{root: root, stateDir: stateDir, sentinel: filepath.Join(stateDir, pauseSentinelFilename)}
}

// newPauseFixture builds the fixture and pins OPENCODE_STATE_ROOT to the empty
// string (the "no override" state) for the rest of the test, replacing
// whatever the operator's environment carried in.
func newPauseFixture(t *testing.T) pauseFixture {
	t.Helper()
	fx := newPauseFixtureRaw(t)
	t.Setenv("OPENCODE_STATE_ROOT", "")
	return fx
}

// withOverride points OPENCODE_STATE_ROOT at a directory inside the fixture
// for the rest of the test.
func (f pauseFixture) withOverride(t *testing.T, dir string) {
	t.Helper()
	assertPausePathInside(t, f.root, filepath.Join(dir, pauseSentinelFilename))
	t.Setenv("OPENCODE_STATE_ROOT", dir)
}

// sameDirPath compares two directory paths by identity (symlinks resolved), so
// a temp dir reached through a symlinked TMPDIR still matches what Getwd
// reports after chdir.
func sameDirPath(a, b string) bool {
	ea, errA := filepath.EvalSymlinks(a)
	eb, errB := filepath.EvalSymlinks(b)
	return errA == nil && errB == nil && ea == eb
}

// resolveExistingDir resolves symlinks in dir, walking up to the nearest
// existing ancestor when dir (or part of its tail) does not exist yet.
func resolveExistingDir(dir string) (string, error) {
	for {
		resolved, err := filepath.EvalSymlinks(dir)
		if err == nil {
			return resolved, nil
		}
		parent := filepath.Dir(dir)
		if parent == dir {
			return "", err
		}
		dir = parent
	}
}

// assertPausePathInside fails the test unless p (absolute, or relative to the
// current cwd) lies inside root.
func assertPausePathInside(t *testing.T, root, p string) {
	t.Helper()
	abs := p
	if !filepath.IsAbs(abs) {
		cwd, err := os.Getwd()
		if err != nil {
			t.Fatalf("getcwd: %v", err)
		}
		abs = filepath.Join(cwd, abs)
	}
	abs = filepath.Clean(abs)
	rootResolved, err := resolveExistingDir(root)
	if err != nil {
		t.Fatalf("resolve fixture root %s: %v", root, err)
	}
	parentResolved, err := resolveExistingDir(filepath.Dir(abs))
	if err != nil {
		t.Fatalf("resolve parent of %s: %v", abs, err)
	}
	rel, err := filepath.Rel(rootResolved, parentResolved)
	if err != nil || rel == ".." || strings.HasPrefix(rel, ".."+string(filepath.Separator)) || filepath.IsAbs(rel) {
		t.Fatalf("sentinel path %q (absolute %q) escapes the fixture root %s", p, abs, root)
	}
}

// inRepo runs fn with the process cwd at the fixture root and refuses to run
// unless pauseProjectRoot resolves to the fixture. This is the precondition
// for every test below: the verbs can only derive paths from the fixture.
func (f pauseFixture) inRepo(t *testing.T, fn func()) {
	t.Helper()
	f.inDir(t, f.root, fn)
}

// inDir is inRepo for a cwd other than the fixture root (still resolved
// through the fixture).
func (f pauseFixture) inDir(t *testing.T, dir string, fn func()) {
	t.Helper()
	runWithCwd(t, dir, func() {
		root, err := pauseProjectRoot()
		if err != nil {
			t.Fatalf("pauseProjectRoot: %v", err)
		}
		if !sameDirPath(root, f.root) {
			t.Fatalf("pauseProjectRoot resolved to %q, want fixture %q: refusing to run against a non-fixture root", root, f.root)
		}
		fn()
	})
}

// guardWriter re-derives the sentinel path the engage/disengage verbs are about
// to use and fails the test unless it lies inside the fixture. Call it
// immediately before runPauseEngage / runPauseDisengage.
func (f pauseFixture) guardWriter(t *testing.T) string {
	t.Helper()
	root, err := pauseProjectRoot()
	if err != nil {
		t.Fatalf("pauseProjectRoot: %v", err)
	}
	if !sameDirPath(root, f.root) {
		t.Fatalf("pauseProjectRoot resolved to %q, want fixture %q: refusing to write", root, f.root)
	}
	return f.assertSentinelTarget(t, root)
}

// assertSentinelTarget re-derives the sentinel path a writer is about to use
// for root and fails the test unless it lies inside the fixture. That covers
// the directory the engage writer stages its body in and, when the sentinel
// is a symbolic link, the final path engage writes through it. A sentinel the
// writer would refuse (a directory, a link cycle, ...) has no write target to
// check.
func (f pauseFixture) assertSentinelTarget(t *testing.T, root string) string {
	t.Helper()
	sp := pauseSentinelPath(root)
	assertPausePathInside(t, f.root, sp)
	if target, err := pauseWriteTarget(sp); err == nil {
		assertPausePathInside(t, f.root, target)
	}
	return sp
}

// writeSentinel seeds the fixture's default sentinel with body.
func (f pauseFixture) writeSentinel(t *testing.T, body string) {
	t.Helper()
	f.assertOwns(t, f.sentinel)
	if err := os.MkdirAll(filepath.Dir(f.sentinel), 0o755); err != nil {
		t.Fatalf("mkdir state dir: %v", err)
	}
	if err := os.WriteFile(f.sentinel, []byte(body), 0o644); err != nil {
		t.Fatalf("write fixture sentinel: %v", err)
	}
}

// reset removes the fixture's default sentinel, file or directory, so a test
// can move from one sentinel state to the next (absent, engaged, unreadable)
// inside one fixture.
func (f pauseFixture) reset(t *testing.T) {
	t.Helper()
	f.assertOwns(t, f.sentinel)
	if err := os.RemoveAll(f.sentinel); err != nil {
		t.Fatalf("remove fixture sentinel: %v", err)
	}
}

// assertOwns fails unless p lies inside the fixture.
func (f pauseFixture) assertOwns(t *testing.T, p string) {
	t.Helper()
	assertPausePathInside(t, f.root, p)
}

// symlinkTarget writes body to <fixture>/elsewhere/target.json and points the
// fixture's default sentinel at it with a symbolic link.
func (f pauseFixture) symlinkTarget(t *testing.T, body string) string {
	t.Helper()
	f.assertOwns(t, f.sentinel)
	dir := filepath.Join(f.root, "elsewhere")
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatalf("mkdir %s: %v", dir, err)
	}
	target := filepath.Join(dir, "target.json")
	if body != "" {
		if err := os.WriteFile(target, []byte(body), 0o644); err != nil {
			t.Fatalf("write link target: %v", err)
		}
	}
	if err := os.Symlink(target, f.sentinel); err != nil {
		t.Fatalf("symlink sentinel: %v", err)
	}
	return target
}

func readPauseMeta(t *testing.T, fx pauseFixture) map[string]any {
	t.Helper()
	raw, err := os.ReadFile(fx.sentinel)
	if err != nil {
		t.Fatalf("read fixture sentinel: %v", err)
	}
	var meta map[string]any
	if err := json.Unmarshal(raw, &meta); err != nil {
		t.Fatalf("parse fixture sentinel %q: %v", raw, err)
	}
	return meta
}

// statusOutput runs status inside the fixture and returns its output.
func statusOutput(t *testing.T, fx pauseFixture) string {
	t.Helper()
	cmd, buf := newOutCmd()
	if err := runPauseStatus(cmd, nil); err != nil {
		t.Fatalf("status: %v", err)
	}
	return buf.String()
}

// === child-process protocol =================================================

// pauseChildProtocol is the ONLY way into the child half of the
// inherited-override test: the parent passes it on the child's command line,
// together with its fixture root and that fixture's identity token. Nothing in
// the environment can select child mode — an inherited variable must never be
// able to arm a writer.
const pauseChildProtocol = "pause-inherited-override-child"

// pauseLegacyChildMarkerEnv is the environment variable an earlier draft of
// this file honoured as its child-mode switch. It is inert; its only reference
// is the regression that proves so.
const pauseLegacyChildMarkerEnv = "VH_PAUSE_TEST_INHERITED_OVERRIDE_CHILD"

// pauseFixtureTokenFile names the per-fixture identity token the parent mints
// for the child protocol.
const pauseFixtureTokenFile = ".pause-test-fixture-token"

// pauseInheritedOverrideTest is the test the child role is restricted to.
const pauseInheritedOverrideTest = "TestPauseOverride_InheritedFromParentProcess"

// mintToken gives the fixture a fresh random identity and returns it. Only a
// process told the token can pass the fixture off as its own.
func (f pauseFixture) mintToken(t *testing.T) string {
	t.Helper()
	var raw [16]byte
	if _, err := rand.Read(raw[:]); err != nil {
		t.Fatalf("random fixture token: %v", err)
	}
	token := hex.EncodeToString(raw[:])
	path := filepath.Join(f.root, pauseFixtureTokenFile)
	f.assertOwns(t, path)
	if err := os.WriteFile(path, []byte(token+"\n"), 0o600); err != nil {
		t.Fatalf("write fixture token: %v", err)
	}
	return token
}

// carriesToken reports whether root holds exactly token.
func carriesToken(root, token string) bool {
	if token == "" {
		return false
	}
	body, err := os.ReadFile(filepath.Join(root, pauseFixtureTokenFile))
	return err == nil && strings.TrimSpace(string(body)) == token
}

// pauseEnvWithout returns the current environment minus the named variables.
func pauseEnvWithout(names ...string) []string {
	all := os.Environ()
	env := make([]string, 0, len(all))
	for _, kv := range all {
		key, _, _ := strings.Cut(kv, "=")
		dropped := false
		for _, name := range names {
			if key == name {
				dropped = true
				break
			}
		}
		if !dropped {
			env = append(env, kv)
		}
	}
	return env
}

// pauseChildProcess is one run of this test binary restricted to
// pauseInheritedOverrideTest.
type pauseChildProcess struct {
	root string   // the child's cwd
	env  []string // the child's entire environment; nothing is inherited implicitly
	args []string // positional arguments, placed after "--" (the protocol, when any)
}

// run spawns the child and returns its combined output with its exit error
// (nil when it exited 0).
func (c pauseChildProcess) run(t *testing.T) (string, error) {
	t.Helper()
	exe, err := os.Executable()
	if err != nil {
		t.Fatalf("os.Executable: %v", err)
	}
	argv := []string{"-test.run=^" + pauseInheritedOverrideTest + "$"}
	if len(c.args) > 0 {
		argv = append(append(argv, "--"), c.args...)
	}
	cmd := exec.Command(exe, argv...)
	cmd.Dir = c.root
	cmd.Env = c.env
	out, err := cmd.CombinedOutput()
	return string(out), err
}

// pauseChildReport collects the key=value lines the child half prints.
func pauseChildReport(out string) map[string]string {
	reported := map[string]string{}
	for _, line := range strings.Split(out, "\n") {
		if key, value, ok := strings.Cut(line, "="); ok && (key == "root" || key == "sentinel") {
			reported[key] = value
		}
	}
	return reported
}

// assertNoSentinelUnder fails if anything named like the sentinel exists
// anywhere under root.
func assertNoSentinelUnder(t *testing.T, root string) {
	t.Helper()
	err := filepath.WalkDir(root, func(path string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if d.Name() == pauseSentinelFilename {
			t.Errorf("found a sentinel at %s; nothing may have been written there", path)
		}
		return nil
	})
	if err != nil {
		t.Fatalf("walk %s: %v", root, err)
	}
}

// === fixture isolation ======================================================

func TestPauseIsolation_DefaultSentinelLivesInsideFixture(t *testing.T) {
	fx := newPauseFixture(t)
	fx.inRepo(t, func() {
		if got := fx.guardWriter(t); got != fx.sentinel {
			t.Fatalf("default sentinel: want %s, got %s", fx.sentinel, got)
		}
	})
}

func TestPauseIsolation_OverrideSentinelLivesInsideFixture(t *testing.T) {
	fx := newPauseFixture(t)
	override := filepath.Join(fx.root, "override-state")
	fx.withOverride(t, override)
	fx.inRepo(t, func() {
		want := filepath.Join(override, pauseSentinelFilename)
		if got := fx.guardWriter(t); got != want {
			t.Fatalf("override sentinel: want %s, got %s", want, got)
		}
	})
}

// === read contract ==========================================================

func TestPauseReadState_AbsentIsDisengaged(t *testing.T) {
	fx := newPauseFixture(t)
	fx.inRepo(t, func() {
		engaged, degraded, meta, err := pauseReadState(fx.root)
		if err != nil {
			t.Fatalf("readErr: %v", err)
		}
		if engaged || degraded || meta != nil {
			t.Errorf("absent sentinel: want disengaged (false, false, nil), got (%v, %v, %v)", engaged, degraded, meta)
		}
	})
}

func TestPauseReadState_PresentValidIsEngaged(t *testing.T) {
	fx := newPauseFixture(t)
	fx.inRepo(t, func() {
		fx.writeSentinel(t, `{"engaged_at":"2026-08-10T00:00:00Z","reason":"maintenance"}`+"\n")
		engaged, degraded, meta, err := pauseReadState(fx.root)
		if err != nil {
			t.Fatalf("readErr: %v", err)
		}
		if !engaged || degraded {
			t.Errorf("valid sentinel: want (engaged, degraded) = (true, false), got (%v, %v)", engaged, degraded)
		}
		if meta == nil || meta["reason"] != "maintenance" {
			t.Errorf("valid sentinel meta: want reason=maintenance, got %v", meta)
		}
	})
}

// The JS writer emits engaged_at with millisecond precision
// (Date.toISOString()); the Go writer emits whole seconds (RFC3339). Both forms
// must read as engaged, not degraded, with the value preserved verbatim.
func TestPauseReadState_AcceptsJavaScriptFractionalTimestamp(t *testing.T) {
	fx := newPauseFixture(t)
	fx.inRepo(t, func() {
		fx.writeSentinel(t, `{"engaged_at":"2026-11-25T09:00:00.123Z","reason":"written by the JS contract"}`+"\n")
		engaged, degraded, meta, err := pauseReadState(fx.root)
		if err != nil {
			t.Fatalf("readErr: %v", err)
		}
		if !engaged || degraded {
			t.Errorf("fractional timestamp: want (engaged, degraded) = (true, false), got (%v, %v)", engaged, degraded)
		}
		if meta["engaged_at"] != "2026-11-25T09:00:00.123Z" {
			t.Errorf("fractional timestamp must be preserved verbatim, got %v", meta)
		}
	})
}

func TestPauseReadState_MalformedIsEngagedNotDegraded(t *testing.T) {
	fx := newPauseFixture(t)
	fx.inRepo(t, func() {
		fx.writeSentinel(t, "{not json")
		engaged, degraded, meta, err := pauseReadState(fx.root)
		if err != nil {
			t.Fatalf("readErr: %v", err)
		}
		if !engaged {
			t.Errorf("malformed sentinel: want engaged=true (fail-safe), got false")
		}
		if degraded {
			t.Errorf("malformed sentinel: want degraded=false (content is advisory), got true")
		}
		if meta != nil {
			t.Errorf("malformed sentinel: want nil meta, got %v", meta)
		}
	})
}

func TestPauseReadState_EmptyIsEngagedNotDegraded(t *testing.T) {
	fx := newPauseFixture(t)
	fx.inRepo(t, func() {
		fx.writeSentinel(t, "   \n")
		engaged, degraded, _, err := pauseReadState(fx.root)
		if err != nil {
			t.Fatalf("readErr: %v", err)
		}
		if !engaged || degraded {
			t.Errorf("empty sentinel: want (engaged, degraded) = (true, false), got (%v, %v)", engaged, degraded)
		}
	})
}

func TestPauseReadState_DirectoryIsEngagedDegraded(t *testing.T) {
	fx := newPauseFixture(t)
	fx.inRepo(t, func() {
		fx.assertOwns(t, fx.sentinel)
		if err := os.MkdirAll(fx.sentinel, 0o755); err != nil {
			t.Fatal(err)
		}
		engaged, degraded, meta, err := pauseReadState(fx.root)
		if !engaged || !degraded {
			t.Errorf("directory sentinel: want (engaged, degraded) = (true, true), got (%v, %v)", engaged, degraded)
		}
		if err == nil {
			t.Errorf("directory sentinel: want the read error surfaced for the DEGRADED report, got nil")
		}
		if meta != nil {
			t.Errorf("directory sentinel: want nil meta, got %v", meta)
		}
	})
}

func TestPauseReadState_UnreadableIsEngagedDegraded(t *testing.T) {
	if os.Geteuid() == 0 {
		t.Skip("permission-based degradation is not enforceable as root (uid 0 bypasses file modes)")
	}
	fx := newPauseFixture(t)
	fx.inRepo(t, func() {
		fx.writeSentinel(t, `{"reason":"x"}`)
		if err := os.Chmod(fx.sentinel, 0o000); err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { _ = os.Chmod(fx.sentinel, 0o644) })
		engaged, degraded, meta, err := pauseReadState(fx.root)
		if !engaged || !degraded {
			t.Errorf("unreadable sentinel: want (engaged, degraded) = (true, true), got (%v, %v)", engaged, degraded)
		}
		if err == nil {
			t.Errorf("unreadable sentinel: want the read error surfaced for the DEGRADED report, got nil")
		}
		if meta != nil {
			t.Errorf("unreadable sentinel: want nil meta, got %v", meta)
		}
	})
}

// === state root + override ==================================================

func TestPauseStateRoot_OverrideEnv(t *testing.T) {
	fx := newPauseFixture(t)
	override := filepath.Join(fx.root, "custom-state")
	assertPausePathInside(t, fx.root, filepath.Join(override, pauseSentinelFilename))
	// Padded override: the product trims it (pure function; nothing is written).
	t.Setenv("OPENCODE_STATE_ROOT", "  "+override+"  ")
	if got := pauseStateRoot("anyrepo"); got != override {
		t.Errorf("override: want trimmed %s, got %q", override, got)
	}
	// A whitespace-only override is not an override: fall back to the default.
	t.Setenv("OPENCODE_STATE_ROOT", " \t\n")
	if got := pauseStateRoot(fx.root); got != fx.stateDir {
		t.Errorf("whitespace-only override: want default %s, got %q", fx.stateDir, got)
	}
}

func TestPauseStateRoot_DefaultUnderRepo(t *testing.T) {
	fx := newPauseFixture(t)
	if got := pauseStateRoot(fx.root); got != fx.stateDir {
		t.Errorf("default: want %s, got %s", fx.stateDir, got)
	}
}

func TestPauseOverride_RoundTripUnderOverride(t *testing.T) {
	fx := newPauseFixture(t)
	// The override directory does not exist yet: engage must create it.
	override := filepath.Join(fx.root, "custom-state")
	fx.withOverride(t, override)
	sentinel := filepath.Join(override, pauseSentinelFilename)

	fx.inRepo(t, func() {
		if got := fx.guardWriter(t); got != sentinel {
			t.Fatalf("override sentinel: want %s, got %s", sentinel, got)
		}
		cmd, buf := newOutCmd()
		if err := runPauseEngage(cmd, []string{"maintenance"}); err != nil {
			t.Fatalf("engage: %v", err)
		}
		if want := "engaged\n  sentinel: " + sentinel + "\n"; !strings.HasPrefix(buf.String(), want) {
			t.Errorf("engage output: want prefix %q, got %q", want, buf.String())
		}
		if _, err := os.Stat(sentinel); err != nil {
			t.Fatalf("sentinel not written under the override: %v", err)
		}
		if _, err := os.Stat(fx.sentinel); !os.IsNotExist(err) {
			t.Fatalf("default-root sentinel must stay absent under an override (err=%v)", err)
		}
		if out := statusOutput(t, fx); !strings.HasPrefix(out, "sentinel: "+sentinel+"\nstate:    engaged\n") {
			t.Errorf("status under override: want the override path + engaged, got %q", out)
		}
		fx.guardWriter(t)
		disCmd, disBuf := newOutCmd()
		if err := runPauseDisengage(disCmd, nil); err != nil {
			t.Fatalf("disengage: %v", err)
		}
		if want := "disengaged\n  sentinel: " + sentinel + "\n"; !strings.HasPrefix(disBuf.String(), want) {
			t.Errorf("disengage output: want prefix %q, got %q", want, disBuf.String())
		}
		if _, err := os.Stat(sentinel); !os.IsNotExist(err) {
			t.Fatalf("sentinel not removed under the override (err=%v)", err)
		}
	})
}

// A child process inherits OPENCODE_STATE_ROOT from its parent; the inherited
// override must win over the module default exactly as an in-process one does.
//
// The child is this test binary re-executed. Child mode is selected ONLY by the
// command-line protocol (pauseChildProtocol); the parent's environment — which
// the child inherits whole, override included — can never arm the writer.
func TestPauseOverride_InheritedFromParentProcess(t *testing.T) {
	if args := flag.Args(); len(args) > 0 && args[0] == pauseChildProtocol {
		pauseOverrideChild(t, args)
		return
	}
	fx := newPauseFixture(t)
	inherited := filepath.Join(fx.root, "inherited-state")
	fx.withOverride(t, inherited)
	token := fx.mintToken(t)

	out, err := pauseChildProcess{
		// The child inherits this process's environment, OPENCODE_STATE_ROOT
		// included; the fixture identity travels on the command line.
		root: fx.root,
		env:  os.Environ(),
		args: []string{pauseChildProtocol, fx.root, token},
	}.run(t)
	if err != nil {
		t.Fatalf("child process: %v\n%s", err, out)
	}
	reported := pauseChildReport(out)
	if !sameDirPath(reported["root"], fx.root) {
		t.Fatalf("child root: want fixture %s, got %q", fx.root, reported["root"])
	}
	sentinel := filepath.Join(inherited, pauseSentinelFilename)
	if reported["sentinel"] != sentinel {
		t.Fatalf("child sentinel: want %s, got %q", sentinel, reported["sentinel"])
	}
	if _, err := os.Stat(sentinel); err != nil {
		t.Fatalf("sentinel not written through the inherited override: %v", err)
	}
	if _, err := os.Stat(fx.sentinel); !os.IsNotExist(err) {
		t.Fatalf("default-root sentinel must stay absent when an override is inherited (err=%v)", err)
	}
}

// pauseOverrideChild is the child half of the inherited-override test: it
// engages once from the parent's fixture cwd (the override arrives only through
// the environment) and reports the paths it used as key=value lines.
//
// It refuses — before any writer — unless every anchor holds:
//
//   - args is exactly: protocol, fixture root, fixture token;
//   - the named root carries the parent's token, so it is a fixture this test
//     created and not a real checkout;
//   - the cwd resolves to exactly that root;
//   - the sentinel the verb will write lies inside that root.
func pauseOverrideChild(t *testing.T, args []string) {
	if len(args) != 3 || args[0] != pauseChildProtocol {
		t.Fatalf("child protocol: want %q <fixture-root> <fixture-token>, got %q", pauseChildProtocol, args)
	}
	root, token := args[1], args[2]
	if !carriesToken(root, token) {
		t.Fatalf("child protocol: %s does not carry the parent's fixture token: refusing to run a writer against it", root)
	}
	discovered, err := pauseProjectRoot()
	if err != nil {
		t.Fatalf("child pauseProjectRoot: %v", err)
	}
	if !sameDirPath(discovered, root) {
		t.Fatalf("child protocol: the cwd resolves to %q, not the parent's fixture %q: refusing to write", discovered, root)
	}
	sp := pauseSentinelPath(root)
	assertPausePathInside(t, root, sp)
	cmd, _ := newOutCmd()
	if err := runPauseEngage(cmd, []string{"inherited"}); err != nil {
		t.Fatalf("child engage: %v", err)
	}
	if _, err := os.Stat(sp); err != nil {
		t.Fatalf("child: sentinel not written at %s: %v", sp, err)
	}
	engaged, degraded, _, err := pauseReadState(root)
	if err != nil || !engaged || degraded {
		t.Fatalf("child read after engage: engaged=%v degraded=%v err=%v", engaged, degraded, err)
	}
	fmt.Printf("root=%s\nsentinel=%s\n", root, sp)
}

// TestPauseOverride_AmbientMarkerCannotSelectChildWriter is the regression for
// the child-mode entry: an environment variable must never be able to arm the
// writer half of the inherited-override test. The spawned test binary gets the
// legacy marker, a cwd that resolves to a harness-style install, and no
// state-root override — exactly the shape that used to engage that install's
// default sentinel. The install is a fixture standing in for a real checkout
// (the test must stay safe even if the hole reopens); its sentinel must stay
// absent.
func TestPauseOverride_AmbientMarkerCannotSelectChildWriter(t *testing.T) {
	standIn := newPauseFixtureRaw(t)
	env := append(pauseEnvWithout("OPENCODE_STATE_ROOT"), pauseLegacyChildMarkerEnv+"=1")
	out, err := pauseChildProcess{root: standIn.root, env: env}.run(t)
	if err != nil {
		t.Fatalf("under an ambient marker the test binary must simply run the test:\n%v\n%s", err, out)
	}
	if _, statErr := os.Stat(standIn.sentinel); !os.IsNotExist(statErr) {
		t.Fatalf("an ambient marker engaged the cwd install's default sentinel (err=%v):\n%s", statErr, out)
	}
	assertNoSentinelUnder(t, standIn.root)
}

// The child half must refuse, and fail, unless every anchor holds. Each row
// hands the child a plausible but wrong identity; no fixture may gain a
// sentinel. (The "carries no token" row is the shape of a real checkout: a
// harness install this test never created.)
func TestPauseOverride_ChildProtocolFailsClosed(t *testing.T) {
	claimed := newPauseFixtureRaw(t)
	claimedToken := claimed.mintToken(t)
	protocol := func(parts ...string) []string {
		return append([]string{pauseChildProtocol}, parts...)
	}
	cases := []struct {
		name      string
		withToken bool   // the cwd fixture carries a valid token of its own
		refusal   string // the reason the child must give
		args      func(cwd pauseFixture, cwdToken string) []string
	}{
		{
			name:      "cwd is not the claimed fixture",
			withToken: true,
			refusal:   "not the parent's fixture",
			args: func(cwd pauseFixture, cwdToken string) []string {
				return protocol(claimed.root, claimedToken)
			},
		},
		{
			name:      "claimed fixture carries a different token",
			withToken: true,
			refusal:   "does not carry the parent's fixture token",
			args: func(cwd pauseFixture, cwdToken string) []string {
				return protocol(cwd.root, claimedToken)
			},
		},
		{
			name:    "claimed fixture carries no token",
			refusal: "does not carry the parent's fixture token",
			args: func(cwd pauseFixture, cwdToken string) []string {
				return protocol(cwd.root, claimedToken)
			},
		},
		{
			name:      "token argument missing",
			withToken: true,
			refusal:   `want "pause-inherited-override-child" <fixture-root> <fixture-token>`,
			args: func(cwd pauseFixture, cwdToken string) []string {
				return protocol(cwd.root)
			},
		},
		{
			name:      "unexpected extra argument",
			withToken: true,
			refusal:   `want "pause-inherited-override-child" <fixture-root> <fixture-token>`,
			args: func(cwd pauseFixture, cwdToken string) []string {
				return protocol(cwd.root, cwdToken, "extra")
			},
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			cwd := newPauseFixtureRaw(t)
			cwdToken := ""
			if tc.withToken {
				cwdToken = cwd.mintToken(t)
			}
			// Where a writer that got through would land: the cwd fixture's
			// inherited override.
			cwd.withOverride(t, filepath.Join(cwd.root, "inherited-state"))

			out, err := pauseChildProcess{root: cwd.root, env: os.Environ(), args: tc.args(cwd, cwdToken)}.run(t)
			if err == nil {
				t.Fatalf("the child must refuse a wrong identity and fail; it exited 0:\n%s", out)
			}
			if !strings.Contains(out, "child protocol") || !strings.Contains(out, tc.refusal) {
				t.Fatalf("the child must refuse because %q; got:\n%s", tc.refusal, out)
			}
			assertNoSentinelUnder(t, cwd.root)
			assertNoSentinelUnder(t, claimed.root)
		})
	}
}

// A relative override is resolved against the process cwd, in every process
// that reads it (the JS contract and the Python port resolve the same way).
// The Go verbs normalize it to an absolute path from the cwd they start in:
// the sentinel lands under that directory, and the paths the verbs report
// name it absolutely instead of drifting with a later chdir.
func TestPauseOverride_RelativeFollowsProcessCwd(t *testing.T) {
	fx := newPauseFixture(t)
	work := filepath.Join(fx.root, "work")
	elsewhere := filepath.Join(fx.root, "elsewhere")
	for _, dir := range []string{work, elsewhere} {
		if err := os.MkdirAll(dir, 0o755); err != nil {
			t.Fatalf("mkdir %s: %v", dir, err)
		}
	}
	t.Setenv("OPENCODE_STATE_ROOT", "rel-state")
	sentinel := filepath.Join(work, "rel-state", pauseSentinelFilename)

	// From <fixture>/work the sentinel lands in <fixture>/work/rel-state.
	fx.inDir(t, work, func() {
		if got := fx.guardWriter(t); got != sentinel {
			t.Fatalf("relative sentinel: want the absolute %q, got %q", sentinel, got)
		}
		cmd, buf := newOutCmd()
		if err := runPauseEngage(cmd, []string{"maintenance"}); err != nil {
			t.Fatalf("engage: %v", err)
		}
		if want := "engaged\n  sentinel: " + sentinel + "\n"; !strings.HasPrefix(buf.String(), want) {
			t.Errorf("engage output: want the absolute sentinel path (prefix %q), got %q", want, buf.String())
		}
	})
	if _, err := os.Stat(sentinel); err != nil {
		t.Fatalf("sentinel not written at %s: %v", sentinel, err)
	}
	if _, err := os.Stat(fx.sentinel); !os.IsNotExist(err) {
		t.Fatalf("default-root sentinel must stay absent under a relative override (err=%v)", err)
	}

	// The same relative name resolves elsewhere from another cwd: disengaged,
	// and reported under that directory's absolute path.
	other := filepath.Join(elsewhere, "rel-state", pauseSentinelFilename)
	fx.inDir(t, elsewhere, func() {
		if got := statusOutput(t, fx); !strings.HasPrefix(got, "sentinel: "+other+"\nstate:    disengaged\n") {
			t.Errorf("status from elsewhere: want the absolute path + disengaged, got %q", got)
		}
	})

	// Back in <fixture>/work the pause is engaged and can be lifted there.
	fx.inDir(t, work, func() {
		if got := statusOutput(t, fx); !strings.Contains(got, "state:    engaged\n") {
			t.Errorf("status from work: want engaged, got %q", got)
		}
		fx.guardWriter(t)
		cmd, _ := newOutCmd()
		if err := runPauseDisengage(cmd, nil); err != nil {
			t.Fatalf("disengage: %v", err)
		}
	})
	if _, err := os.Stat(sentinel); !os.IsNotExist(err) {
		t.Fatalf("sentinel not removed from %s (err=%v)", sentinel, err)
	}
}

// A relative override names one directory for a given cwd: it is normalized
// against the process cwd it is evaluated from — never against the repo root
// or any other invented anchor — and comes back absolute. Pure function;
// nothing is written.
func TestPauseStateRoot_RelativeOverrideIsNormalizedAgainstProcessCwd(t *testing.T) {
	fx := newPauseFixture(t)
	deep := filepath.Join(fx.root, "work", "deep")
	if err := os.MkdirAll(deep, 0o755); err != nil {
		t.Fatalf("mkdir %s: %v", deep, err)
	}
	underRepoRoot := filepath.Join(fx.root, "rel-state")
	cases := []struct {
		name     string
		cwd      string
		override string
		want     string
	}{
		{name: "plain name", cwd: deep, override: "rel-state", want: filepath.Join(deep, "rel-state")},
		{name: "name with dot segments", cwd: deep, override: "sub/../rel-state", want: filepath.Join(deep, "rel-state")},
		{name: "dot", cwd: deep, override: ".", want: deep},
		{name: "from the fixture root", cwd: fx.root, override: "rel-state", want: underRepoRoot},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Setenv("OPENCODE_STATE_ROOT", tc.override)
			runWithCwd(t, tc.cwd, func() {
				got := pauseStateRoot(fx.root)
				if got != tc.want {
					t.Fatalf("override %q from %s: want %q, got %q", tc.override, tc.cwd, tc.want, got)
				}
				if !filepath.IsAbs(got) {
					t.Fatalf("override %q: want an absolute state root, got %q", tc.override, got)
				}
				// Evaluated from another directory, the same name is another
				// destination: the repo root is not the anchor.
				if tc.cwd == deep && got == underRepoRoot {
					t.Fatalf("override %q from %s must not be resolved against the repo root", tc.override, tc.cwd)
				}
				assertPausePathInside(t, fx.root, filepath.Join(got, pauseSentinelFilename))
			})
		})
	}
}

// === verbs ==================================================================

func TestPauseEngageThenStatusThenDisengage(t *testing.T) {
	fx := newPauseFixture(t)
	fx.inRepo(t, func() {
		// engage
		if got := fx.guardWriter(t); got != fx.sentinel {
			t.Fatalf("sentinel: want %s, got %s", fx.sentinel, got)
		}
		engCmd, engBuf := newOutCmd()
		if err := runPauseEngage(engCmd, []string{"maintenance", "window"}); err != nil {
			t.Fatalf("engage: %v", err)
		}
		wantEngage := "engaged\n  sentinel: " + fx.sentinel + "\n  Covered new-work admissions are now refused.\n  In-flight work is NOT affected.\n"
		if got := engBuf.String(); got != wantEngage {
			t.Errorf("engage output: want %q, got %q", wantEngage, got)
		}

		// status -> engaged
		stCmd, stBuf := newOutCmd()
		if err := runPauseStatus(stCmd, nil); err != nil {
			t.Fatalf("status: %v", err)
		}
		if got := stBuf.String(); !strings.HasPrefix(got, "sentinel: "+fx.sentinel+"\nstate:    engaged\n") || !strings.Contains(got, "  reason:     maintenance window\n") {
			t.Errorf("status output: want engaged + reason, got %q", got)
		}

		// disengage
		fx.guardWriter(t)
		disCmd, disBuf := newOutCmd()
		if err := runPauseDisengage(disCmd, nil); err != nil {
			t.Fatalf("disengage: %v", err)
		}
		wantDis := "disengaged\n  sentinel: " + fx.sentinel + "\n  (removed; covered new work is permitted again)\n"
		if got := disBuf.String(); got != wantDis {
			t.Errorf("disengage output: want %q, got %q", wantDis, got)
		}
		if _, err := os.Stat(fx.sentinel); !os.IsNotExist(err) {
			t.Fatalf("sentinel not removed after disengage (err=%v)", err)
		}

		// status -> disengaged
		wantStatus := "sentinel: " + fx.sentinel + "\nstate:    disengaged\n(ordinary operation; covered new work is permitted)\n"
		if got := statusOutput(t, fx); got != wantStatus {
			t.Errorf("status after disengage: want %q, got %q", wantStatus, got)
		}
	})
}

// The Go writer trims the OUTER whitespace of the reason (inner whitespace is
// preserved verbatim) and emits a whole-second RFC3339 UTC timestamp.
func TestPauseEngage_WritesTrimmedReasonAndSecondPrecisionTimestamp(t *testing.T) {
	fx := newPauseFixture(t)
	fx.assertOwns(t, fx.sentinel)
	before := time.Now().UTC().Truncate(time.Second)
	fx.assertSentinelTarget(t, fx.root)
	if sp, err := pauseEngageSentinel(fx.root, "  maintenance   window  "); err != nil || sp != fx.sentinel {
		t.Fatalf("engage: path %q err %v", sp, err)
	}
	meta := readPauseMeta(t, fx)
	ts, _ := meta["engaged_at"].(string)
	if !pauseRFC3339Seconds.MatchString(ts) {
		t.Errorf("engaged_at: want RFC3339 whole seconds (Go writer precision), got %q", ts)
	}
	if parsed, err := time.Parse(time.RFC3339, ts); err != nil {
		t.Errorf("engaged_at %q: %v", ts, err)
	} else if parsed.Before(before.Add(-time.Second)) || parsed.After(time.Now().UTC().Add(time.Second)) {
		t.Errorf("engaged_at %s is not the current time", parsed)
	}
	if meta["reason"] != "maintenance   window" {
		t.Errorf("reason: want the outer-trimmed %q, got %q", "maintenance   window", meta["reason"])
	}

	// Without a reason the advisory field is explicit null; the sentinel is a
	// regular file (it is advisory metadata, world-readable by design).
	fx.assertSentinelTarget(t, fx.root)
	if _, err := pauseEngageSentinel(fx.root, "   "); err != nil {
		t.Fatalf("engage without reason: %v", err)
	}
	if reason := readPauseMeta(t, fx)["reason"]; reason != nil {
		t.Errorf("reason: want null without a reason, got %v", reason)
	}
	info, err := os.Stat(fx.sentinel)
	if err != nil {
		t.Fatal(err)
	}
	if !info.Mode().IsRegular() {
		t.Errorf("sentinel: want a regular file, got mode %v", info.Mode())
	}
}

func TestPauseStatus_OutputMatrix(t *testing.T) {
	wantDisengaged := func(fx pauseFixture) string {
		return "sentinel: " + fx.sentinel + "\nstate:    disengaged\n(ordinary operation; covered new work is permitted)\n"
	}
	wantEngagedBare := func(fx pauseFixture) string {
		return "sentinel: " + fx.sentinel + "\nstate:    engaged\n(covered new work is refused; in-flight work is unaffected)\n\nTo disengage: vh-agent-harness pause-new-work disengage\n"
	}
	cases := []struct {
		name string
		seed string // sentinel body; "" leaves it absent
		want func(fx pauseFixture) string
	}{
		{name: "absent", want: wantDisengaged},
		{
			name: "valid metadata",
			seed: "{\"engaged_at\":\"2026-08-10T00:00:00Z\",\"reason\":\"maintenance window\"}\n",
			want: func(fx pauseFixture) string {
				return "sentinel: " + fx.sentinel + "\nstate:    engaged\n  engaged_at: 2026-08-10T00:00:00Z\n  reason:     maintenance window\n(covered new work is refused; in-flight work is unaffected)\n\nTo disengage: vh-agent-harness pause-new-work disengage\n"
			},
		},
		{name: "malformed content is engaged, not degraded", seed: "{not json", want: wantEngagedBare},
		{name: "empty content is engaged, not degraded", seed: "   \n", want: wantEngagedBare},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			fx := newPauseFixture(t)
			if tc.seed != "" {
				fx.inRepo(t, func() { fx.writeSentinel(t, tc.seed) })
			}
			fx.inRepo(t, func() {
				if got := statusOutput(t, fx); got != tc.want(fx) {
					t.Errorf("status output: want %q, got %q", tc.want(fx), got)
				}
			})
		})
	}
}

func TestPauseStatus_DirectorySentinelReportsDegraded(t *testing.T) {
	fx := newPauseFixture(t)
	fx.inRepo(t, func() {
		fx.assertOwns(t, fx.sentinel)
		if err := os.MkdirAll(fx.sentinel, 0o755); err != nil {
			t.Fatal(err)
		}
		out := statusOutput(t, fx)
		wantPrefix := "sentinel: " + fx.sentinel + "\nstate:    engaged (DEGRADED)\n  error: "
		if !strings.HasPrefix(out, wantPrefix) {
			t.Errorf("degraded status: want prefix %q, got %q", wantPrefix, out)
		}
		if !strings.Contains(out, "is a directory") {
			t.Errorf("degraded status: want the read error surfaced, got %q", out)
		}
		// A directory is the one degraded shape disengage cannot lift, and the
		// report says so instead of offering disengage as the way out.
		// (squash: the sentence is wrapped across two output lines.)
		if want := "The sentinel path is a directory, which disengage never removes: clear it by hand to disengage."; !strings.Contains(squash(out), want) {
			t.Errorf("degraded status over a directory: want the guidance %q, got %q", want, out)
		}
		if strings.Contains(out, "To disengage:") {
			t.Errorf("degraded status over a directory must not offer disengage as the way out, got %q", out)
		}
	})
}

func TestPauseStatus_UnreadableSentinelReportsDegraded(t *testing.T) {
	if os.Geteuid() == 0 {
		t.Skip("permission-based degradation is not enforceable as root (uid 0 bypasses file modes)")
	}
	fx := newPauseFixture(t)
	fx.inRepo(t, func() {
		fx.writeSentinel(t, `{"reason":"x"}`)
		if err := os.Chmod(fx.sentinel, 0o000); err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { _ = os.Chmod(fx.sentinel, 0o644) })
		out := statusOutput(t, fx)
		if want := "sentinel: " + fx.sentinel + "\nstate:    engaged (DEGRADED)\n  error: "; !strings.HasPrefix(out, want) {
			t.Errorf("degraded status: want prefix %q, got %q", want, out)
		}
		if !strings.Contains(out, "permission denied") {
			t.Errorf("degraded status: want the read error surfaced, got %q", out)
		}
		// Any other degraded shape is lifted by disengaging, and the report
		// still says so.
		if want := "Recover by disengaging or by correcting the file."; !strings.Contains(squash(out), want) {
			t.Errorf("degraded status: want the recovery guidance %q, got %q", want, out)
		}
		if want := "To disengage: vh-agent-harness pause-new-work disengage\n"; !strings.HasSuffix(out, want) {
			t.Errorf("degraded status: want suffix %q, got %q", want, out)
		}
	})
}

func TestPauseEngage_OverDirectoryErrorsAndLeavesDirectory(t *testing.T) {
	fx := newPauseFixture(t)
	fx.inRepo(t, func() {
		fx.assertOwns(t, fx.sentinel)
		if err := os.MkdirAll(fx.sentinel, 0o755); err != nil {
			t.Fatal(err)
		}
		fx.guardWriter(t)
		cmd, buf := newOutCmd()
		err := runPauseEngage(cmd, []string{"x"})
		if err == nil {
			t.Fatal("engage over a directory sentinel: want an error, got nil")
		}
		if !strings.HasPrefix(err.Error(), "engage pause:") {
			t.Errorf("engage over a directory sentinel: want an 'engage pause:' error, got %q", err)
		}
		if buf.Len() != 0 {
			t.Errorf("a failed engage must not report success, got %q", buf.String())
		}
		if info, statErr := os.Stat(fx.sentinel); statErr != nil || !info.IsDir() {
			t.Errorf("a failed engage must leave the sentinel directory in place (info=%v err=%v)", info, statErr)
		}
	})
}

func TestPauseDisengage_AbsentIsNoop(t *testing.T) {
	fx := newPauseFixture(t)
	fx.inRepo(t, func() {
		fx.guardWriter(t)
		cmd, buf := newOutCmd()
		if err := runPauseDisengage(cmd, nil); err != nil {
			t.Fatalf("disengage absent: %v", err)
		}
		want := "disengaged\n  sentinel: " + fx.sentinel + "\n  (sentinel was already absent; ordinary operation)\n"
		if got := buf.String(); got != want {
			t.Errorf("disengage-absent output: want %q, got %q", want, got)
		}
	})
}

func TestPauseDisengage_NonEmptyDirectoryErrorsAndLeavesContents(t *testing.T) {
	fx := newPauseFixture(t)
	fx.inRepo(t, func() {
		keep := filepath.Join(fx.sentinel, "keep.txt")
		fx.assertOwns(t, keep)
		if err := os.MkdirAll(fx.sentinel, 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(keep, []byte("keep\n"), 0o644); err != nil {
			t.Fatal(err)
		}
		fx.guardWriter(t)
		cmd, buf := newOutCmd()
		err := runPauseDisengage(cmd, nil)
		if err == nil {
			t.Fatal("disengage over a non-empty sentinel directory: want an error, got nil")
		}
		if !strings.HasPrefix(err.Error(), "disengage pause:") {
			t.Errorf("disengage over a non-empty sentinel directory: want a 'disengage pause:' error, got %q", err)
		}
		if buf.Len() != 0 {
			t.Errorf("a failed disengage must not report success, got %q", buf.String())
		}
		if body, readErr := os.ReadFile(keep); readErr != nil || string(body) != "keep\n" {
			t.Errorf("a failed disengage must leave the directory contents intact (body=%q err=%v)", body, readErr)
		}
	})
}

// A directory at the sentinel path is not a sentinel. The JS contract's
// disengage() refuses it (unlinkSync raises EISDIR), so a directory left there
// can only be cleared by hand, and the Go verb refuses it the same way. Until
// slice 3 the Go verb went through os.Remove, which removes an EMPTY
// directory: the two halves of "one source of truth" disagreed on the same
// sentinel shape (evidence at baseline, 2026-11-25, HEAD d915c0f: disengage
// returned nil, printed "(removed; covered new work is permitted again)", and
// the directory was gone afterwards).
func TestPauseDisengage_RefusesEmptyDirectoryAndLeavesItInPlace(t *testing.T) {
	fx := newPauseFixture(t)
	fx.inRepo(t, func() { assertPauseDisengageRefusesEmptyDirectory(t, fx) })
}

// Through the real command tree the refusal is a non-zero exit that names the
// directory, reports nothing as disengaged, and leaves the pause in force.
func TestPauseDisengage_DirectoryRefusalThroughTheRealCommandTree(t *testing.T) {
	fx := newPauseFixture(t)
	fx.inRepo(t, func() {
		fx.assertOwns(t, fx.sentinel)
		if err := os.MkdirAll(fx.sentinel, 0o755); err != nil {
			t.Fatal(err)
		}
	})
	out, err := runPauseVerb(t, fx, "disengage")
	if got := exitCodeFromError(err); got == 0 {
		t.Errorf("exit code 0, want non-zero: disengage must refuse a directory sentinel; output:\n%s", out)
	}
	if !strings.Contains(out, "Error:") || !strings.Contains(out, "refusing to remove") || !strings.Contains(out, "it is a directory") {
		t.Errorf("the refusal must name the directory, got:\n%s", out)
	}
	if strings.Contains(out, "disengaged\n  sentinel: ") {
		t.Errorf("a refused disengage must not report disengaged, got:\n%s", out)
	}
	if info, statErr := os.Lstat(fx.sentinel); statErr != nil || !info.IsDir() {
		t.Errorf("the sentinel directory must survive the refusal (info=%v err=%v)", info, statErr)
	}
	out, err = runPauseVerb(t, fx, "status")
	if got := exitCodeFromError(err); got != 0 || !strings.Contains(out, "state:    engaged (DEGRADED)") {
		t.Errorf("status after the refusal: want exit 0 and engaged (DEGRADED), got exit %d; output:\n%s", got, out)
	}
}

// assertPauseDisengageRefusesEmptyDirectory: a directory at the sentinel path
// must be refused by BOTH writers, and must survive the refusal.
func assertPauseDisengageRefusesEmptyDirectory(t *testing.T, fx pauseFixture) {
	t.Helper()
	fx.assertOwns(t, fx.sentinel)
	if err := os.MkdirAll(fx.sentinel, 0o755); err != nil {
		t.Fatal(err)
	}
	fx.guardWriter(t)
	cmd, buf := newOutCmd()
	err := runPauseDisengage(cmd, nil)
	if err == nil {
		t.Errorf("disengage over an empty sentinel directory: want a refusal error, got nil (output %q)", buf.String())
	} else {
		if !strings.HasPrefix(err.Error(), "disengage pause:") || !strings.Contains(err.Error(), "it is a directory") {
			t.Errorf("disengage over an empty sentinel directory: want a 'disengage pause:' refusal naming the directory, got %q", err)
		}
		if buf.Len() != 0 {
			t.Errorf("a refused disengage must not report success, got %q", buf.String())
		}
	}
	if _, statErr := os.Lstat(fx.sentinel); statErr != nil {
		t.Errorf("disengage over an empty sentinel directory removed it: %v", statErr)
	}
}

// === broken / absent install =================================================

// A present-but-malformed run-shape makes project-root resolution fail. Every
// verb must surface that error and write nothing. This is the behaviour the
// status help describes when it says status exits non-zero when the harness
// project root cannot be resolved (the earlier "Exits 0 in all cases" wording
// was wrong about this case and has been corrected; the semantics it
// misdescribed are unchanged and pinned here).
func TestPauseMalformedRunShape_ErrorsEveryVerbAndWritesNothing(t *testing.T) {
	fx := newPauseFixture(t)
	rsPath := filepath.Join(fx.root, ".vh-agent-harness", "run-shape.yml")
	if err := os.WriteFile(rsPath, []byte("runtime: [unclosed\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	exercise := func(t *testing.T, sentinel string) {
		t.Helper()
		runWithCwd(t, fx.root, func() {
			if _, err := pauseProjectRoot(); err == nil {
				t.Fatal("malformed run-shape: pauseProjectRoot must report a load error")
			}
			verbs := []struct {
				name string
				run  func(cmd *cobra.Command) error
			}{
				{"status", func(cmd *cobra.Command) error { return runPauseStatus(cmd, nil) }},
				{"engage", func(cmd *cobra.Command) error { return runPauseEngage(cmd, []string{"x"}) }},
				{"disengage", func(cmd *cobra.Command) error { return runPauseDisengage(cmd, nil) }},
			}
			for _, verb := range verbs {
				cmd, buf := newOutCmd()
				if err := verb.run(cmd); err == nil {
					t.Errorf("%s with a malformed run-shape: want an error, got nil", verb.name)
				}
				if buf.Len() != 0 {
					t.Errorf("%s with a malformed run-shape: want no output, got %q", verb.name, buf.String())
				}
			}
			if _, err := os.Stat(sentinel); !os.IsNotExist(err) {
				t.Errorf("no verb may touch the sentinel when the project root is broken (err=%v)", err)
			}
		})
	}
	exercise(t, fx.sentinel)
	override := filepath.Join(fx.root, "override-state")
	fx.withOverride(t, override)
	exercise(t, filepath.Join(override, pauseSentinelFilename))
}

// inNoInstallDir runs fn from a temp cwd that provably resolves to NO harness
// install, so the "no install" verb paths can never touch a real repo. If the
// temp dir happens to sit inside an install (a TMPDIR nested in a repo), the
// test skips rather than aims the verbs at that install.
func inNoInstallDir(t *testing.T, fn func()) {
	t.Helper()
	dir := t.TempDir()
	// Belt and braces: pin the override inside the temp dir too, so even a
	// wrong precondition could not reach a real state root.
	t.Setenv("OPENCODE_STATE_ROOT", filepath.Join(dir, "state"))
	runWithCwd(t, dir, func() {
		root, err := pauseProjectRoot()
		if err != nil {
			t.Skipf("cwd %s: run-shape load error: %v", dir, err)
		}
		if root != "" {
			t.Skipf("cwd %s resolves to harness install %s (TMPDIR=%q): no install-free cwd is available here, and the verb would target a real install", dir, root, os.Getenv("TMPDIR"))
		}
		fn()
	})
}

// status must remain reachable even with no harness install (invariant 4).
func TestPauseStatus_NoInstallIsReachable(t *testing.T) {
	inNoInstallDir(t, func() {
		cmd, buf := newOutCmd()
		if err := runPauseStatus(cmd, nil); err != nil {
			t.Fatalf("status no-install: %v", err)
		}
		want := "disengaged\n  (no harness installation found in this directory or any parent)\n"
		if got := buf.String(); got != want {
			t.Errorf("status no-install: want %q, got %q", want, got)
		}
	})
}

// engage without an install must error (cannot resolve where to write).
func TestPauseEngage_NoInstallErrors(t *testing.T) {
	inNoInstallDir(t, func() {
		cmd, buf := newOutCmd()
		err := runPauseEngage(cmd, []string{"x"})
		if err == nil {
			t.Fatal("engage no-install: want error, got nil")
		}
		if !strings.Contains(err.Error(), "no harness installation found") {
			t.Errorf("engage no-install: want the no-install error, got %q", err)
		}
		if buf.Len() != 0 {
			t.Errorf("engage no-install: want no output, got %q", buf.String())
		}
	})
}

// disengage without an install is a reachable no-op, mirroring status.
func TestPauseDisengage_NoInstallIsNoop(t *testing.T) {
	inNoInstallDir(t, func() {
		cmd, buf := newOutCmd()
		if err := runPauseDisengage(cmd, nil); err != nil {
			t.Fatalf("disengage no-install: %v", err)
		}
		want := "disengaged\n  (no harness installation found; nothing to remove)\n"
		if got := buf.String(); got != want {
			t.Errorf("disengage no-install: want %q, got %q", want, got)
		}
	})
}

// === symlink semantics (characterization for the slice-3 writer hardening) ===

func TestPauseSymlink_ToRegularFileIsEngagedAndDisengageRemovesLinkOnly(t *testing.T) {
	fx := newPauseFixture(t)
	fx.inRepo(t, func() {
		const body = `{"engaged_at":"2026-08-10T00:00:00Z","reason":"via link"}` + "\n"
		target := fx.symlinkTarget(t, body)

		// Read follows the link.
		engaged, degraded, meta, err := pauseReadState(fx.root)
		if err != nil || !engaged || degraded {
			t.Fatalf("link to a regular file: want (engaged, degraded, err) = (true, false, nil), got (%v, %v, %v)", engaged, degraded, err)
		}
		if meta == nil || meta["reason"] != "via link" {
			t.Errorf("link to a regular file: want the target's meta, got %v", meta)
		}

		// Disengage removes the link itself; the target is untouched.
		fx.guardWriter(t)
		cmd, _ := newOutCmd()
		if err := runPauseDisengage(cmd, nil); err != nil {
			t.Fatalf("disengage: %v", err)
		}
		if _, err := os.Lstat(fx.sentinel); !os.IsNotExist(err) {
			t.Fatalf("sentinel link not removed (err=%v)", err)
		}
		if got, err := os.ReadFile(target); err != nil || string(got) != body {
			t.Errorf("link target must survive disengage (body=%q err=%v)", got, err)
		}
		if engaged, degraded, _, err := pauseReadState(fx.root); engaged || degraded || err != nil {
			t.Errorf("after removing the link: want disengaged, got (%v, %v, %v)", engaged, degraded, err)
		}
	})
}

func TestPauseSymlink_DanglingLinkIsDisengaged(t *testing.T) {
	fx := newPauseFixture(t)
	fx.inRepo(t, func() {
		target := fx.symlinkTarget(t, "")

		// A dangling link reads as ENOENT: existence is the authority.
		engaged, degraded, meta, err := pauseReadState(fx.root)
		if err != nil || engaged || degraded || meta != nil {
			t.Errorf("dangling link: want disengaged (false, false, nil, nil), got (%v, %v, %v, %v)", engaged, degraded, meta, err)
		}
		if out := statusOutput(t, fx); !strings.Contains(out, "state:    disengaged\n") {
			t.Errorf("dangling link status: want disengaged, got %q", out)
		}

		// Disengage removes the link itself; it never creates the target.
		fx.guardWriter(t)
		cmd, buf := newOutCmd()
		if err := runPauseDisengage(cmd, nil); err != nil {
			t.Fatalf("disengage: %v", err)
		}
		if !strings.Contains(buf.String(), "(removed; covered new work is permitted again)") {
			t.Errorf("disengage of a dangling link: want the removed wording, got %q", buf.String())
		}
		if _, err := os.Lstat(fx.sentinel); !os.IsNotExist(err) {
			t.Fatalf("dangling sentinel link not removed (err=%v)", err)
		}
		if _, err := os.Stat(target); !os.IsNotExist(err) {
			t.Errorf("disengage must not materialise the dangling target (err=%v)", err)
		}
	})
}

func TestPauseSymlink_EngageThroughDanglingLinkCreatesTarget(t *testing.T) {
	fx := newPauseFixture(t)
	fx.inRepo(t, func() {
		target := fx.symlinkTarget(t, "")

		fx.guardWriter(t)
		cmd, _ := newOutCmd()
		if err := runPauseEngage(cmd, []string{"maintenance"}); err != nil {
			t.Fatalf("engage: %v", err)
		}
		if info, err := os.Lstat(fx.sentinel); err != nil || info.Mode()&os.ModeSymlink == 0 {
			t.Errorf("engage must leave the link in place (info=%v err=%v)", info, err)
		}
		if meta := readPauseMeta(t, fx); meta["reason"] != "maintenance" {
			t.Errorf("engage through a dangling link: want the meta written at the target, got %v", meta)
		}
		if info, err := os.Stat(target); err != nil || !info.Mode().IsRegular() {
			t.Errorf("engage through a dangling link must create the target file (info=%v err=%v)", info, err)
		}
		engaged, degraded, _, err := pauseReadState(fx.root)
		if err != nil || !engaged || degraded {
			t.Errorf("after engaging through the link: want (engaged, degraded, err) = (true, false, nil), got (%v, %v, %v)", engaged, degraded, err)
		}
	})
}

func TestPauseSymlink_EngageThroughLinkOverwritesTarget(t *testing.T) {
	fx := newPauseFixture(t)
	fx.inRepo(t, func() {
		target := fx.symlinkTarget(t, `{"engaged_at":"2026-08-10T00:00:00Z","reason":"original"}`+"\n")

		fx.guardWriter(t)
		cmd, _ := newOutCmd()
		if err := runPauseEngage(cmd, []string{"replacement"}); err != nil {
			t.Fatalf("engage: %v", err)
		}
		if info, err := os.Lstat(fx.sentinel); err != nil || info.Mode()&os.ModeSymlink == 0 {
			t.Errorf("engage must leave the link in place (info=%v err=%v)", info, err)
		}
		var meta map[string]any
		if raw, err := os.ReadFile(target); err != nil {
			t.Fatal(err)
		} else if err := json.Unmarshal(raw, &meta); err != nil {
			t.Fatalf("parse link target: %v", err)
		}
		if meta["reason"] != "replacement" {
			t.Errorf("engage through a link: want the target overwritten, got %v", meta)
		}
		assertNoTemporaryFileUnder(t, fx.root)
	})
}

// === writer: atomic replacement =============================================
//
// Engage stages the sentinel body in a temporary file next to the sentinel and
// renames it into place. These tests pin what that buys — no staged body
// survives a completed or failed replace, a failed write leaves the previous
// sentinel untouched, and a reader running while a replacement is in progress
// still reads a whole sentinel — and what it deliberately does NOT buy: any
// ordering between two concurrent writers. It is last-writer-wins, not a
// locking protocol, and no test here claims otherwise.

// assertNoTemporaryFileUnder fails if a staged sentinel body (the temporary
// file the engage writer renames into place) survives anywhere under root.
func assertNoTemporaryFileUnder(t *testing.T, root string) {
	t.Helper()
	staged := regexp.MustCompile(`^\.?` + regexp.QuoteMeta(pauseSentinelFilename) + `\.[0-9a-f]+\.tmp$`)
	err := filepath.WalkDir(root, func(path string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if staged.MatchString(d.Name()) {
			t.Errorf("found a staged sentinel body at %s; an engage that failed or completed must not leave it behind", path)
		}
		return nil
	})
	if err != nil {
		t.Fatalf("walk %s: %v", root, err)
	}
}

// stateDirNames lists the fixture's state directory, sorted and joined.
func (f pauseFixture) stateDirNames(t *testing.T) string {
	t.Helper()
	entries, err := os.ReadDir(f.stateDir)
	if err != nil {
		t.Fatalf("read state dir %s: %v", f.stateDir, err)
	}
	names := make([]string, 0, len(entries))
	for _, e := range entries {
		names = append(names, e.Name())
	}
	sort.Strings(names)
	return strings.Join(names, ",")
}

func TestPauseEngage_ReplacesSentinelWithoutLeavingATemporaryFile(t *testing.T) {
	fx := newPauseFixture(t)
	fx.inRepo(t, func() {
		for i, reason := range []string{"first", "second"} {
			fx.guardWriter(t)
			cmd, buf := newOutCmd()
			if err := runPauseEngage(cmd, []string{reason}); err != nil {
				t.Fatalf("engage #%d: %v", i+1, err)
			}
			if !strings.HasPrefix(buf.String(), "engaged\n") {
				t.Errorf("engage #%d: want the engaged report, got %q", i+1, buf.String())
			}
			// Only the sentinel is in the state directory: nothing
			// half-written and no staged body is left behind, on a first
			// write or on a replacement.
			if got, want := fx.stateDirNames(t), pauseSentinelFilename; got != want {
				t.Errorf("engage #%d: want the state directory to hold only %q, got %q", i+1, want, got)
			}
			// Last writer wins: the sentinel carries the newest body, whole.
			if got := readPauseMeta(t, fx); got["reason"] != reason {
				t.Errorf("engage #%d: want reason %q, got %v", i+1, reason, got)
			}
		}
		assertNoTemporaryFileUnder(t, fx.root)
	})
}

// A replace that fails at its last step (the rename) leaves the previous
// sentinel whole and removes the staged body. The failure is forced through
// pauseRenameFile because no filesystem state fails exactly there while still
// letting the staged body be created.
func TestPauseEngage_FailedReplaceKeepsPreviousSentinelAndCleansUp(t *testing.T) {
	fx := newPauseFixture(t)
	fx.inRepo(t, func() {
		const previous = `{"engaged_at":"2026-08-10T00:00:00Z","reason":"previous"}` + "\n"
		fx.writeSentinel(t, previous)

		var staged string
		var stagedAtFailure os.FileInfo // what the staged body was when the rename was attempted
		forced := errors.New("forced rename failure")
		original := pauseRenameFile
		t.Cleanup(func() { pauseRenameFile = original })
		pauseRenameFile = func(from, _ string) error {
			staged = from // what the writer is about to rename over the sentinel
			stagedAtFailure, _ = os.Stat(from)
			return forced
		}
		fx.guardWriter(t)
		cmd, buf := newOutCmd()
		err := runPauseEngage(cmd, []string{"replacement"})
		if !errors.Is(err, forced) {
			t.Fatalf("engage: want the forced rename failure, got %v", err)
		}
		if buf.Len() != 0 {
			t.Errorf("a failed engage must not report success, got %q", buf.String())
		}

		// The staged body existed at the failure point, as a regular file in
		// the sentinel's own directory...
		switch {
		case staged == "":
			t.Fatal("the writer never reached its rename step")
		case stagedAtFailure == nil:
			t.Fatalf("the staged body %s did not exist when the rename was attempted", staged)
		case !stagedAtFailure.Mode().IsRegular():
			t.Errorf("the staged body must be a regular file at the failure point, got mode %v", stagedAtFailure.Mode())
		}
		if filepath.Dir(staged) != fx.stateDir {
			t.Errorf("the staged body must live in the sentinel's own directory, got %s", staged)
		}
		// ...and is gone afterwards, while the previous sentinel is untouched.
		if _, statErr := os.Lstat(staged); !os.IsNotExist(statErr) {
			t.Errorf("a failed replace must remove its staged body %s (err=%v)", staged, statErr)
		}
		assertNoTemporaryFileUnder(t, fx.root)
		if got, readErr := os.ReadFile(fx.sentinel); readErr != nil || string(got) != previous {
			t.Errorf("a failed replace must leave the previous sentinel untouched (body=%q err=%v)", got, readErr)
		}
		if out := statusOutput(t, fx); !strings.Contains(out, "  reason:     previous\n") {
			t.Errorf("after a failed replace the previous pause must still be the one in force, got %q", out)
		}
	})
}

// pauseObservation is one read of the sentinel by the product reader.
type pauseObservation struct {
	engaged  bool
	degraded bool
	reason   any
	err      error
}

func readPauseOnce(fx pauseFixture) pauseObservation {
	engaged, degraded, meta, err := pauseReadState(fx.root)
	var reason any
	if meta != nil {
		reason = meta["reason"]
	}
	return pauseObservation{engaged: engaged, degraded: degraded, reason: reason, err: err}
}

// isWholeSentinel reports whether an observation is one of the two complete
// sentinels the tests below publish — never a partial, empty, or unreadable
// one.
func (o pauseObservation) isWholeSentinel() bool {
	return o.engaged && !o.degraded && o.err == nil && (o.reason == "previous" || o.reason == "replacement" || o.reason == "even" || o.reason == "odd")
}

// A reader that runs while a replacement is in progress — after the new body
// is staged, before it is published — still reads the previous sentinel,
// whole. The read is taken by the product reader inside the rename step, the
// one point where both the staged body and the published sentinel exist.
func TestPauseEngage_ReaderDuringReplacementSeesAWholeSentinel(t *testing.T) {
	fx := newPauseFixture(t)
	fx.inRepo(t, func() {
		fx.writeSentinel(t, `{"engaged_at":"2026-08-10T00:00:00Z","reason":"previous"}`+"\n")

		original := pauseRenameFile
		t.Cleanup(func() { pauseRenameFile = original })
		var mid pauseObservation
		read := false
		pauseRenameFile = func(from, to string) error {
			if _, err := os.Stat(from); err != nil {
				t.Fatalf("staged body before publication: %v", err)
			}
			mid, read = readPauseOnce(fx), true
			return original(from, to)
		}
		fx.guardWriter(t)
		cmd, buf := newOutCmd()
		if err := runPauseEngage(cmd, []string{"replacement"}); err != nil {
			t.Fatalf("engage: %v", err)
		}
		if !strings.HasPrefix(buf.String(), "engaged\n") {
			t.Errorf("engage: want the engaged report, got %q", buf.String())
		}
		switch {
		case !read:
			t.Fatal("the reader never ran inside the rename step")
		case !mid.isWholeSentinel() || mid.reason != "previous":
			t.Errorf("a reader mid-replacement must still see the previous sentinel whole, got %+v", mid)
		}
		if got := readPauseMeta(t, fx); got["reason"] != "replacement" {
			t.Errorf("after publication the sentinel must be the new one, got %v", got)
		}
		assertNoTemporaryFileUnder(t, fx.root)
	})
}

// The same observation under repetition: while engages replace the sentinel
// back and forth, every read the product reader makes is a whole sentinel. This
// only supplements the single mid-replacement read above. It depends on
// timing, so it can catch a partial read some of the time and never proves the
// absence of one: the claim rests on the test above and on the rename itself.
func TestPauseEngage_ReadersSeeOnlyWholeSentinelsUnderRepeatedReplacement(t *testing.T) {
	fx := newPauseFixture(t)
	fx.inRepo(t, func() {
		fx.guardWriter(t)
		cmd, _ := newOutCmd()
		if err := runPauseEngage(cmd, []string{"even"}); err != nil {
			t.Fatalf("engage: %v", err)
		}
		stop, started, done := make(chan struct{}), make(chan struct{}), make(chan struct{})
		var reads atomic.Int64
		var firstNotWhole atomic.Value // a string once set
		note := func(obs pauseObservation) {
			reads.Add(1)
			if !obs.isWholeSentinel() && firstNotWhole.Load() == nil {
				firstNotWhole.Store(fmt.Sprintf("%+v", obs))
			}
		}
		go func() {
			defer close(done)
			note(readPauseOnce(fx))
			close(started) // the reader is running before the first replacement
			for {
				select {
				case <-stop:
					return
				default:
				}
				note(readPauseOnce(fx))
			}
		}()
		<-started
		for i := 0; i < 400; i++ {
			reason := "even"
			if i%2 == 1 {
				reason = "odd"
			}
			if err := runPauseEngage(cmd, []string{reason}); err != nil {
				close(stop)
				<-done
				t.Fatalf("engage #%d: %v", i+1, err)
			}
			runtime.Gosched() // let the reader in, also where only one P exists
		}
		close(stop)
		<-done
		if during := reads.Load() - 1; during == 0 {
			t.Fatal("the reader made no read while the sentinel was being replaced: the observation was not made")
		}
		if got := firstNotWhole.Load(); got != nil {
			t.Errorf("a reader saw something other than a whole sentinel while it was being replaced (%d reads): %s", reads.Load()-1, got)
		}
		assertNoTemporaryFileUnder(t, fx.root)
	})
}

// The staged body is created in the sentinel's directory, so an unwritable
// directory stops engage before anything is written: no sentinel, no partial
// file, no staged body. Permission-based, so it is not enforceable as root and
// reports skipped there rather than passed.
func TestPauseEngage_UnwritableStateDirWritesNothing(t *testing.T) {
	if os.Geteuid() == 0 {
		t.Skip("permission-based failure is not enforceable as root (uid 0 bypasses file modes)")
	}
	fx := newPauseFixture(t)
	fx.inRepo(t, func() {
		if err := os.Chmod(fx.stateDir, 0o500); err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { _ = os.Chmod(fx.stateDir, 0o755) })
		fx.guardWriter(t)
		cmd, buf := newOutCmd()
		err := runPauseEngage(cmd, []string{"x"})
		if err == nil {
			t.Fatal("engage into an unwritable state directory: want an error, got nil")
		}
		if !strings.HasPrefix(err.Error(), "engage pause:") {
			t.Errorf("engage into an unwritable state directory: want an 'engage pause:' error, got %q", err)
		}
		if buf.Len() != 0 {
			t.Errorf("a failed engage must not report success, got %q", buf.String())
		}
		assertNoSentinelUnder(t, fx.root)
		assertNoTemporaryFileUnder(t, fx.root)
	})
}

// The sentinel keeps the mode the in-place write used to leave: a new sentinel
// is created like any 0644 file under the process umask, and a replaced one
// keeps the mode it already had.
func TestPauseEngage_KeepsTheSentinelFileMode(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("file modes are not meaningful on Windows")
	}
	fx := newPauseFixture(t)
	fx.inRepo(t, func() {
		// Reference: a plain 0644 file created the ordinary way.
		ref := filepath.Join(fx.stateDir, "reference.bin")
		fx.assertOwns(t, ref)
		if err := os.WriteFile(ref, []byte("x"), 0o644); err != nil {
			t.Fatal(err)
		}
		reference, err := os.Stat(ref)
		if err != nil {
			t.Fatal(err)
		}

		fx.guardWriter(t)
		cmd, _ := newOutCmd()
		if err := runPauseEngage(cmd, []string{"new"}); err != nil {
			t.Fatalf("engage: %v", err)
		}
		info, err := os.Stat(fx.sentinel)
		if err != nil {
			t.Fatal(err)
		}
		if !info.Mode().IsRegular() || info.Mode().Perm() != reference.Mode().Perm() {
			t.Errorf("a new sentinel: want a regular file with mode %v, as an ordinary 0644 write leaves, got %v", reference.Mode().Perm(), info.Mode())
		}

		// Replacing an existing sentinel keeps the mode it had. 0664 differs
		// from what creation under a common umask yields, so a writer that
		// did not carry the mode over would show up here.
		for _, mode := range []os.FileMode{0o600, 0o664} {
			if err := os.Chmod(fx.sentinel, mode); err != nil {
				t.Fatal(err)
			}
			fx.guardWriter(t)
			cmd, _ = newOutCmd()
			if err := runPauseEngage(cmd, []string{"again"}); err != nil {
				t.Fatalf("re-engage with mode %o: %v", mode, err)
			}
			info, err = os.Stat(fx.sentinel)
			if err != nil {
				t.Fatal(err)
			}
			if got := info.Mode().Perm(); got != mode {
				t.Errorf("a replaced sentinel must keep its mode %o, got %o", mode, got)
			}
		}
	})
}

// Engage writes through a chain of links, a relative one included, and
// replaces the file at the end of it. No link is replaced, and nothing is left
// next to the final file.
func TestPauseSymlink_EngageWritesThroughAChainOfLinks(t *testing.T) {
	fx := newPauseFixture(t)
	fx.inRepo(t, func() {
		dir := filepath.Join(fx.root, "elsewhere")
		if err := os.MkdirAll(dir, 0o755); err != nil {
			t.Fatal(err)
		}
		first := filepath.Join(dir, "first.json")   // the sentinel reaches this by a relative link
		second := filepath.Join(dir, "second.json") // an absolute link
		final := filepath.Join(dir, "final.json")
		for _, p := range []string{first, second, final} {
			fx.assertOwns(t, p)
		}
		if err := os.WriteFile(final, []byte(`{"reason":"original"}`), 0o644); err != nil {
			t.Fatal(err)
		}
		if err := os.Symlink(second, first); err != nil {
			t.Fatal(err)
		}
		if err := os.Symlink(final, second); err != nil {
			t.Fatal(err)
		}
		if err := os.Symlink(filepath.Join("..", "..", "elsewhere", "first.json"), fx.sentinel); err != nil {
			t.Fatal(err)
		}

		// The guard refuses unless the whole chain ends inside the fixture.
		fx.guardWriter(t)
		cmd, _ := newOutCmd()
		if err := runPauseEngage(cmd, []string{"through the chain"}); err != nil {
			t.Fatalf("engage: %v", err)
		}
		for _, link := range []string{fx.sentinel, first, second} {
			if info, err := os.Lstat(link); err != nil || info.Mode()&os.ModeSymlink == 0 {
				t.Errorf("engage must leave %s a symbolic link (info=%v err=%v)", link, info, err)
			}
		}
		raw, err := os.ReadFile(final)
		if err != nil {
			t.Fatalf("final target: %v", err)
		}
		var meta map[string]any
		if err := json.Unmarshal(raw, &meta); err != nil {
			t.Fatalf("parse final target: %v", err)
		}
		if meta["reason"] != "through the chain" {
			t.Errorf("engage through a chain: want the final file replaced, got %v", meta)
		}
		entries, err := os.ReadDir(dir)
		if err != nil {
			t.Fatal(err)
		}
		var names []string
		for _, e := range entries {
			names = append(names, e.Name())
		}
		sort.Strings(names)
		// The staged body was created next to the final file and renamed away.
		if got, want := strings.Join(names, ","), "final.json,first.json,second.json"; got != want {
			t.Errorf("want only the three files in %s, got %q", dir, got)
		}
		assertNoTemporaryFileUnder(t, fx.root)
	})
}

// Engage refuses a link chain that does not end at a regular file or at a
// missing path, and leaves everything exactly as it found it.
func TestPauseSymlink_EngageRefusesUnusableLinkTargets(t *testing.T) {
	fx := newPauseFixture(t)
	fx.inRepo(t, func() {
		dir := filepath.Join(fx.root, "elsewhere")
		sub := filepath.Join(dir, "a-directory")
		missing := filepath.Join(dir, "missing") // never created
		loopA := filepath.Join(dir, "loop-a.json")
		loopB := filepath.Join(dir, "loop-b.json")
		for _, p := range []string{sub, filepath.Join(missing, "target.json"), loopA, loopB} {
			fx.assertOwns(t, p)
		}
		if err := os.MkdirAll(sub, 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.Symlink(loopB, loopA); err != nil {
			t.Fatal(err)
		}
		if err := os.Symlink(loopA, loopB); err != nil {
			t.Fatal(err)
		}
		rows := []struct {
			name string
			link string // what the sentinel link points at
			want string // the error must carry this
		}{
			{name: "link to a directory", link: sub, want: "a directory"},
			{name: "link into a missing directory", link: filepath.Join(missing, "target.json"), want: "no such file"},
			{name: "link cycle", link: loopA, want: "too many levels of symbolic links"},
		}
		for _, row := range rows {
			if err := os.Remove(fx.sentinel); err != nil && !os.IsNotExist(err) {
				t.Fatalf("%s: remove the previous fixture link: %v", row.name, err)
			}
			fx.assertOwns(t, fx.sentinel)
			if err := os.Symlink(row.link, fx.sentinel); err != nil {
				t.Fatalf("%s: symlink sentinel: %v", row.name, err)
			}

			fx.guardWriter(t)
			cmd, buf := newOutCmd()
			err := runPauseEngage(cmd, []string{"x"})
			if err == nil {
				t.Errorf("%s: engage must refuse, got nil (output %q)", row.name, buf.String())
			} else if !strings.HasPrefix(err.Error(), "engage pause:") || !strings.Contains(err.Error(), row.want) {
				t.Errorf("%s: want an 'engage pause:' error naming %q, got %q", row.name, row.want, err)
			}
			if buf.Len() != 0 {
				t.Errorf("%s: a refused engage must not report success, got %q", row.name, buf.String())
			}
			if after, readErr := os.Readlink(fx.sentinel); readErr != nil || after != row.link {
				t.Errorf("%s: the sentinel link must be left as it was (value=%q err=%v)", row.name, after, readErr)
			}
		}
		if _, err := os.Stat(missing); !os.IsNotExist(err) {
			t.Errorf("engage must not create a missing directory a dangling link names (err=%v)", err)
		}
		if info, err := os.Lstat(sub); err != nil || !info.IsDir() {
			t.Errorf("the directory a link names must be left in place (info=%v err=%v)", info, err)
		}
		assertNoTemporaryFileUnder(t, fx.root)
	})
}

// === writer: a write-through lands where the FILESYSTEM resolves ============
//
// Engage replaces the file a symbolic-link sentinel resolves to, so it has to
// find that file the way the filesystem does. Cleaning the path text is not
// enough: "alias/../x" names a file beside alias's PARENT when alias is itself
// a link to another directory. These tests take the kernel's own answer as the
// ground truth, and pin that engage refuses — instead of writing elsewhere —
// when its resolution turns out to be wrong.

// pauseSymlinkOrSkip creates a symbolic link, skipping the test where the
// platform or the user cannot create one, so the row is never reported as
// passed where it could not be exercised.
func pauseSymlinkOrSkip(t *testing.T, target, link string) {
	t.Helper()
	if err := os.Symlink(target, link); err != nil {
		t.Skipf("cannot create a symbolic link here: %v", err)
	}
}

// assertSentinelLink fails unless p is a symbolic link whose text is exactly
// text.
func assertSentinelLink(t *testing.T, p, text string) {
	t.Helper()
	got, err := os.Readlink(p)
	if err != nil || got != text {
		t.Errorf("%s must be left a symbolic link to %q (value=%q err=%v)", p, text, got, err)
	}
}

// pauseReason parses a sentinel body and returns its advisory reason.
func pauseReason(t *testing.T, body []byte) string {
	t.Helper()
	var meta map[string]any
	if err := json.Unmarshal(body, &meta); err != nil {
		t.Fatalf("parse sentinel body %q: %v", body, err)
	}
	reason, _ := meta["reason"].(string)
	return reason
}

// A link reading "alias/../target.json", where alias is a link to another
// directory, names the file beside alias's PARENT — not the file beside the
// link. Engage writes there: the file the kernel opens at the sentinel path.
func TestPauseSymlink_EngageWritesWhereTheFilesystemResolves(t *testing.T) {
	fx := newPauseFixture(t)
	fx.inRepo(t, func() {
		const linkText = "alias/../target.json"
		state := fx.stateDir
		other := filepath.Join(fx.root, "other")
		deep := filepath.Join(other, "deep")
		kernelTarget := filepath.Join(other, "target.json") // what the filesystem resolves the link to
		beside := filepath.Join(state, "target.json")       // what cleaning the path text would pick
		for _, p := range []string{deep, kernelTarget, beside, filepath.Join(state, "alias")} {
			fx.assertOwns(t, p)
		}
		if err := os.MkdirAll(deep, 0o755); err != nil {
			t.Fatal(err)
		}
		pauseSymlinkOrSkip(t, deep, filepath.Join(state, "alias"))
		pauseSymlinkOrSkip(t, filepath.FromSlash(linkText), fx.sentinel)

		// Ground truth, from the kernel: opening the sentinel path lands in
		// other/, not beside the link. A second link with the same shape is
		// opened for writing, the way the old in-place write used to work.
		probe := filepath.Join(state, "probe.json")
		pauseSymlinkOrSkip(t, filepath.FromSlash("alias/../probe-target.json"), probe)
		if err := os.WriteFile(probe, []byte("probe"), 0o644); err != nil {
			t.Fatalf("kernel probe: %v", err)
		}
		if _, err := os.Stat(filepath.Join(other, "probe-target.json")); err != nil {
			t.Fatalf("this platform does not resolve '..' after a directory symlink the POSIX way (err=%v); the regression cannot be stated here", err)
		}
		if _, err := os.Stat(filepath.Join(state, "probe-target.json")); !os.IsNotExist(err) {
			t.Fatalf("the kernel probe landed beside the link (err=%v)", err)
		}

		if got, err := pauseWriteTarget(fx.sentinel); err != nil || filepath.Base(got) != "target.json" || !sameDirPath(filepath.Dir(got), other) {
			t.Errorf("pauseWriteTarget: want the file the filesystem resolves to under %s, got %q (err=%v)", other, got, err)
		}

		t.Run("existing file is replaced; the file beside the link is untouched", func(t *testing.T) {
			const old = `{"engaged_at":"2026-08-10T00:00:00Z","reason":"old"}` + "\n"
			if err := os.WriteFile(kernelTarget, []byte(old), 0o644); err != nil {
				t.Fatal(err)
			}
			if err := os.WriteFile(beside, []byte("unrelated"), 0o644); err != nil {
				t.Fatal(err)
			}

			fx.guardWriter(t)
			cmd, _ := newOutCmd()
			if err := runPauseEngage(cmd, []string{"filesystem"}); err != nil {
				t.Fatalf("engage: %v", err)
			}
			raw, err := os.ReadFile(kernelTarget)
			if err != nil {
				t.Fatalf("kernel target: %v", err)
			}
			if reason := pauseReason(t, raw); reason != "filesystem" {
				t.Errorf("engage must replace the file the filesystem resolves to, got %q in %s", raw, kernelTarget)
			}
			if got, err := os.ReadFile(beside); err != nil || string(got) != "unrelated" {
				t.Errorf("the file beside the link is not the sentinel and must be left alone (body=%q err=%v)", got, err)
			}
			assertSentinelLink(t, fx.sentinel, filepath.FromSlash(linkText))
			if out := statusOutput(t, fx); !strings.Contains(out, "  reason:     filesystem\n") {
				t.Errorf("status must read the replaced file through the link, got %q", out)
			}
			assertNoTemporaryFileUnder(t, fx.root)
		})

		t.Run("missing file is created; nothing appears beside the link", func(t *testing.T) {
			for _, p := range []string{kernelTarget, beside} {
				if err := os.Remove(p); err != nil && !os.IsNotExist(err) {
					t.Fatalf("remove %s: %v", p, err)
				}
			}

			fx.guardWriter(t)
			cmd, _ := newOutCmd()
			if err := runPauseEngage(cmd, []string{"created where the filesystem resolves"}); err != nil {
				t.Fatalf("engage: %v", err)
			}
			if info, err := os.Stat(kernelTarget); err != nil || !info.Mode().IsRegular() {
				t.Errorf("engage must create the file the dangling chain resolves to (info=%v err=%v)", info, err)
			}
			if _, err := os.Lstat(beside); !os.IsNotExist(err) {
				t.Errorf("nothing may be created beside the link (err=%v)", err)
			}
			assertSentinelLink(t, fx.sentinel, filepath.FromSlash(linkText))
			if out := statusOutput(t, fx); !strings.Contains(out, "state:    engaged\n") {
				t.Errorf("after engaging through the chain status must be engaged, got %q", out)
			}
			assertNoTemporaryFileUnder(t, fx.root)
		})
	})
}

// Engage does not trust its own resolution. Handed a wrong answer for the
// sentinel's write target, it refuses BEFORE replacing an unrelated existing
// file, and reports an error rather than success.
func TestPauseEngage_RefusesAWriteTargetTheSentinelDoesNotResolveTo(t *testing.T) {
	fx := newPauseFixture(t)
	fx.inRepo(t, func() {
		const old = `{"engaged_at":"2026-08-10T00:00:00Z","reason":"old"}` + "\n"
		fx.writeSentinel(t, old)
		unrelated := filepath.Join(fx.root, "elsewhere", "unrelated.json")
		if err := os.MkdirAll(filepath.Dir(unrelated), 0o755); err != nil {
			t.Fatal(err)
		}
		fx.assertOwns(t, unrelated)
		if err := os.WriteFile(unrelated, []byte("unrelated"), 0o644); err != nil {
			t.Fatal(err)
		}

		original := pauseResolveWriteTarget
		t.Cleanup(func() { pauseResolveWriteTarget = original })
		pauseResolveWriteTarget = func(string) (string, error) { return unrelated, nil }
		fx.guardWriter(t)
		cmd, buf := newOutCmd()
		err := runPauseEngage(cmd, []string{"x"})

		if err == nil || !strings.HasPrefix(err.Error(), "engage pause:") || !strings.Contains(err.Error(), "does not resolve to it") {
			t.Errorf("engage must refuse a target the sentinel path does not resolve to, got %v", err)
		}
		if buf.Len() != 0 {
			t.Errorf("a refused engage must not report success, got %q", buf.String())
		}
		if got, readErr := os.ReadFile(unrelated); readErr != nil || string(got) != "unrelated" {
			t.Errorf("the unrelated file must be left exactly as it was (body=%q err=%v)", got, readErr)
		}
		if got, readErr := os.ReadFile(fx.sentinel); readErr != nil || string(got) != old {
			t.Errorf("a refused engage must leave the sentinel untouched (body=%q err=%v)", got, readErr)
		}
		if out := statusOutput(t, fx); !strings.Contains(out, "  reason:     old\n") {
			t.Errorf("the pause in force must be unchanged, got %q", out)
		}
		assertNoTemporaryFileUnder(t, fx.root)
	})
}

// The same guard on the other side of the write only REPORTS. A file engage
// created at a path the sentinel does not reach stays where it was written:
// by then nothing can tell it from a later writer's published sentinel, and
// removing it would undo that writer. Engage returns an error instead of
// success, so a dangling link never silently reads as engaged to the operator
// while every reader sees no sentinel.
func TestPauseEngage_ReportsACreatedFileTheSentinelDoesNotReachAndLeavesIt(t *testing.T) {
	fx := newPauseFixture(t)
	fx.inRepo(t, func() {
		target := fx.symlinkTarget(t, "") // dangling; the kernel's answer is elsewhere/target.json
		stray := filepath.Join(fx.root, "elsewhere", "stray.json")
		fx.assertOwns(t, stray)

		original := pauseResolveWriteTarget
		t.Cleanup(func() { pauseResolveWriteTarget = original })
		pauseResolveWriteTarget = func(string) (string, error) { return stray, nil }
		fx.guardWriter(t)
		cmd, buf := newOutCmd()
		err := runPauseEngage(cmd, []string{"x"})

		if err == nil || !strings.Contains(err.Error(), "does not resolve to the written file") || !strings.Contains(err.Error(), "left in place") {
			t.Errorf("engage must report that the sentinel path does not reach what it wrote, got %v", err)
		}
		if buf.Len() != 0 {
			t.Errorf("a refused engage must not report success, got %q", buf.String())
		}
		raw, readErr := os.ReadFile(stray)
		switch {
		case readErr != nil:
			t.Errorf("the written file must be left in place and reported, never removed (err=%v)", readErr)
		case pauseReason(t, raw) != "x":
			t.Errorf("the file left in place must be the one engage wrote (body=%q)", raw)
		}
		if _, statErr := os.Stat(target); !os.IsNotExist(statErr) {
			t.Errorf("the dangling link's real target must not have been created (err=%v)", statErr)
		}
		if info, lerr := os.Lstat(fx.sentinel); lerr != nil || info.Mode()&os.ModeSymlink == 0 {
			t.Errorf("the sentinel link must be left in place (info=%v err=%v)", info, lerr)
		}
		if out := statusOutput(t, fx); !strings.Contains(out, "state:    disengaged\n") {
			t.Errorf("readers must still see no sentinel, got %q", out)
		}
		assertNoTemporaryFileUnder(t, fx.root)
	})
}

// pauseStatFunc is the type of the stat engage's identity check looks through.
type pauseStatFunc = func(string) (os.FileInfo, error)

// hookSentinelLook replaces the n-th look engage's identity check takes at the
// sentinel path with fn, which receives the real stat for when it wants the
// true answer. That lets a test put a second writer's publication, or a wrong
// answer, between two looks of the check.
func hookSentinelLook(t *testing.T, sentinel string, nth int, fn func(real pauseStatFunc) (os.FileInfo, error)) {
	t.Helper()
	original := pauseStatFile
	t.Cleanup(func() { pauseStatFile = original })
	looks := 0
	pauseStatFile = func(p string) (os.FileInfo, error) {
		if p != sentinel {
			return original(p)
		}
		looks++
		if looks != nth {
			return original(p)
		}
		return fn(original)
	}
}

// publishLater does on the sentinel path what a second engage's writer does:
// it replaces the sentinel atomically with a body of its own.
func (f pauseFixture) publishLater(t *testing.T, reason string) {
	t.Helper()
	body := fmt.Sprintf("{\"engaged_at\":\"2026-08-10T00:00:00Z\",\"reason\":%q}\n", reason)
	if err := pauseReplaceFile(f.sentinel, []byte(body)); err != nil {
		t.Fatalf("later writer: %v", err)
	}
}

// assertPauseInForce fails unless the sentinel carries reason and status
// reports it.
func (f pauseFixture) assertPauseInForce(t *testing.T, reason string) {
	t.Helper()
	if got := readPauseMeta(t, f); got["reason"] != reason {
		t.Errorf("want the sentinel to carry reason %q, got %v", reason, got)
	}
	if out := statusOutput(t, f); !strings.Contains(out, "  reason:     "+reason+"\n") {
		t.Errorf("want status to report reason %q, got %q", reason, out)
	}
}

// removeSentinel clears the fixture's default sentinel, so a subtest can start
// where two concurrent engages both start: with nothing there.
func (f pauseFixture) removeSentinel(t *testing.T) {
	t.Helper()
	f.assertOwns(t, f.sentinel)
	if err := os.Remove(f.sentinel); err != nil && !os.IsNotExist(err) {
		t.Fatalf("remove fixture sentinel: %v", err)
	}
}

// Two engages that both start with the sentinel absent both create it. When
// the earlier one then looks through the sentinel path and finds a file it did
// not write, it must neither remove that file nor fail: telling "my write went
// somewhere else" from "someone published after me" would take a lock, and
// this writer is not one. A target that changed during the check is not a
// disagreement, and the later writer's sentinel stays — last writer wins.
//
// With a plain sentinel the target and the sentinel path are the same name,
// and the check looks three times: at the target, then through the sentinel
// path, then at the target again. The hooks below replace one of those looks.
func TestPauseEngage_ANewerSentinelPublishedDuringThePostWriteCheckIsKept(t *testing.T) {
	fx := newPauseFixture(t)
	fx.inRepo(t, func() {
		engageEarlier := func(t *testing.T) {
			t.Helper()
			fx.guardWriter(t)
			cmd, buf := newOutCmd()
			if err := runPauseEngage(cmd, []string{"earlier"}); err != nil {
				t.Errorf("engage: a later writer's publication must not fail the earlier engage: %v", err)
			}
			if !strings.HasPrefix(buf.String(), "engaged\n") {
				t.Errorf("engage: want the engaged report, got %q", buf.String())
			}
		}

		// The interleaving that once undid the later writer: the earlier
		// engage has looked once and seen its own file; the later one
		// publishes; the earlier engage looks again and finds a file it did
		// not write. Two bare looks would call that a disagreement.
		t.Run("published after the earlier engage's first look", func(t *testing.T) {
			fx.removeSentinel(t)
			hookSentinelLook(t, fx.sentinel, 1, func(real pauseStatFunc) (os.FileInfo, error) {
				info, err := real(fx.sentinel) // its own file, as it was
				fx.publishLater(t, "later")
				return info, err
			})
			engageEarlier(t)
			fx.assertPauseInForce(t, "later")
			assertNoTemporaryFileUnder(t, fx.root)
		})

		// The same, one look later: the earlier engage's next look already
		// finds the later writer's file.
		t.Run("published between the later looks", func(t *testing.T) {
			fx.removeSentinel(t)
			hookSentinelLook(t, fx.sentinel, 2, func(real pauseStatFunc) (os.FileInfo, error) {
				fx.publishLater(t, "later")
				return real(fx.sentinel)
			})
			engageEarlier(t)
			fx.assertPauseInForce(t, "later")
			assertNoTemporaryFileUnder(t, fx.root)
		})

		// The later engage publishes first, so every look of the earlier
		// one's check sees the later writer's file.
		t.Run("published before the check begins", func(t *testing.T) {
			fx.removeSentinel(t)
			hookSentinelLook(t, fx.sentinel, 1, func(real pauseStatFunc) (os.FileInfo, error) {
				fx.publishLater(t, "later")
				return real(fx.sentinel)
			})
			engageEarlier(t)
			fx.assertPauseInForce(t, "later")
			assertNoTemporaryFileUnder(t, fx.root)
		})

		// A STABLE disagreement — the target did not change during the check
		// and the sentinel path resolves elsewhere — is reported, and the
		// published file is left exactly where it was written.
		t.Run("a stable disagreement is reported and the file is left in place", func(t *testing.T) {
			fx.removeSentinel(t)
			unrelated := filepath.Join(fx.root, "unrelated.json")
			fx.assertOwns(t, unrelated)
			if err := os.WriteFile(unrelated, []byte("unrelated"), 0o644); err != nil {
				t.Fatal(err)
			}
			hookSentinelLook(t, fx.sentinel, 2, func(real pauseStatFunc) (os.FileInfo, error) {
				return real(unrelated) // the sentinel path "resolves" somewhere else
			})
			fx.guardWriter(t)
			cmd, buf := newOutCmd()
			err := runPauseEngage(cmd, []string{"earlier"})
			if err == nil || !strings.Contains(err.Error(), "does not resolve to the written file") || !strings.Contains(err.Error(), "left in place") {
				t.Errorf("engage must report a stable disagreement instead of success, got %v", err)
			}
			if buf.Len() != 0 {
				t.Errorf("a reported disagreement must not also report success, got %q", buf.String())
			}
			// The disagreement is reported, never acted on: the file engage
			// wrote is still there, whole.
			fx.assertPauseInForce(t, "earlier")
			assertNoTemporaryFileUnder(t, fx.root)
		})
	})
}

// === non-regular sentinel files =============================================

// pauseMakeFIFO creates a named pipe at path with mkfifo(1). It reports false —
// and skips the test — where the tool or the file type is unavailable, so a
// FIFO row is never reported as passed where it could not be exercised.
func pauseMakeFIFO(t *testing.T, path string) bool {
	t.Helper()
	mkfifo, err := exec.LookPath("mkfifo")
	if err != nil {
		t.Skipf("mkfifo is not available on this platform: named-pipe behaviour is not enforceable here")
		return false
	}
	if out, err := exec.Command(mkfifo, path).CombinedOutput(); err != nil {
		t.Skipf("mkfifo %s: %v (%s): named-pipe behaviour is not enforceable here", path, err, out)
		return false
	}
	return true
}

// pauseCallBounded runs fn and fails the test if it has not returned within
// limit: the guard that keeps a writer which (wrongly) opens a FIFO from
// hanging the suite.
func pauseCallBounded(t *testing.T, limit time.Duration, fn func() error) error {
	t.Helper()
	done := make(chan error, 1)
	go func() { done <- fn() }()
	select {
	case err := <-done:
		return err
	case <-time.After(limit):
		t.Fatalf("the call did not return within %s: it blocked on a non-regular sentinel", limit)
		return nil
	}
}

// A named pipe at the sentinel path: the in-place write would have blocked
// until something opened the pipe for reading. Engage refuses it without
// opening it — that is what the time bound proves — and leaves it in place.
func TestPauseEngage_RefusesFIFOSentinelWithoutOpeningIt(t *testing.T) {
	fx := newPauseFixture(t)
	fx.inRepo(t, func() {
		fx.assertOwns(t, fx.sentinel)
		if !pauseMakeFIFO(t, fx.sentinel) {
			return
		}
		fx.guardWriter(t)
		cmd, buf := newOutCmd()
		err := pauseCallBounded(t, 5*time.Second, func() error { return runPauseEngage(cmd, []string{"x"}) })
		if err == nil {
			t.Fatal("engage over a named pipe: want a refusal, got nil")
		}
		if !strings.HasPrefix(err.Error(), "engage pause:") || !strings.Contains(err.Error(), "named pipe") {
			t.Errorf("engage over a named pipe: want an 'engage pause:' refusal naming the pipe, got %q", err)
		}
		if buf.Len() != 0 {
			t.Errorf("a refused engage must not report success, got %q", buf.String())
		}
		if info, statErr := os.Lstat(fx.sentinel); statErr != nil || info.Mode()&os.ModeNamedPipe == 0 {
			t.Errorf("the named pipe must be left in place (info=%v err=%v)", info, statErr)
		}
		assertNoTemporaryFileUnder(t, fx.root)
	})
}

// Disengage of a named pipe removes it, as unlink always did: every file type
// except a directory is removed as itself.
func TestPauseDisengage_RemovesFIFOSentinel(t *testing.T) {
	fx := newPauseFixture(t)
	fx.inRepo(t, func() {
		fx.assertOwns(t, fx.sentinel)
		if !pauseMakeFIFO(t, fx.sentinel) {
			return
		}
		fx.guardWriter(t)
		cmd, buf := newOutCmd()
		if err := runPauseDisengage(cmd, nil); err != nil {
			t.Fatalf("disengage over a named pipe: %v", err)
		}
		if !strings.Contains(buf.String(), "(removed; covered new work is permitted again)") {
			t.Errorf("disengage of a named pipe: want the removed wording, got %q", buf.String())
		}
		if _, err := os.Lstat(fx.sentinel); !os.IsNotExist(err) {
			t.Errorf("the named pipe was not removed (err=%v)", err)
		}
	})
}

// === contract wording + command metadata ====================================
//
// The pause contract is stated on several surfaces that must not drift apart:
// the JS contract module (the authority for what is blocked), the Go --help
// text (the operator UX), and the cobra command metadata. The Go help omitted
// /deep-research from the denylist and promised that status "exits 0 in all
// cases" for as long as nothing compared those surfaces. The tests below pin
// the Go side against the JS authority, against the statements the contract
// makes, and against the behaviour the verbs already had.

// pauseHelpDispatchCommands returns the command names named by the "dispatch
// commands" bullet of the pause-new-work long help, in the order written. That
// bullet is the only place the help states the denylist, so it is the only
// place these tests look.
func pauseHelpDispatchCommands(long string) []string {
	var names []string
	inBullet := false
	token := regexp.MustCompile(`(?:^|\s)/([a-z][a-z0-9-]*)`)
	for _, line := range strings.Split(long, "\n") {
		trimmed := strings.TrimSpace(line)
		if strings.HasPrefix(trimmed, "- the dispatch commands ") {
			inBullet = true
		} else if inBullet && (trimmed == "" || strings.HasPrefix(trimmed, "- ")) {
			inBullet = false
		}
		if inBullet {
			for _, m := range token.FindAllStringSubmatch(line, -1) {
				names = append(names, m[1])
			}
		}
	}
	return names
}

// jsContractBlockedCommands reads the denylist out of the embedded JS contract
// module, which is what the plugin actually enforces. Reading the real array
// (rather than a copy kept in this test) is what keeps the Go help and the
// plugin from drifting apart unnoticed.
func jsContractBlockedCommands(t *testing.T) []string {
	t.Helper()
	src, err := fs.ReadFile(corpus.CoreFS, corpus.CoreDir+"/.opencode/scripts/pause-new-work.js")
	if err != nil {
		t.Fatalf("read the embedded JS contract: %v", err)
	}
	const startMarker = "PAUSE_BLOCKED_DISPATCH_COMMANDS = Object.freeze(["
	start := strings.Index(string(src), startMarker)
	if start < 0 {
		t.Fatalf("the embedded JS contract no longer declares %q", startMarker)
	}
	rest := string(src)[start+len(startMarker):]
	end := strings.Index(rest, "]);")
	if end < 0 {
		t.Fatalf("the embedded JS denylist array is not closed")
	}
	var names []string
	for _, m := range regexp.MustCompile(`"([^"]+)"`).FindAllStringSubmatch(rest[:end], -1) {
		names = append(names, m[1])
	}
	if len(names) == 0 {
		t.Fatalf("the embedded JS denylist is empty")
	}
	return names
}

// squash folds whitespace runs to single spaces so an assertion is independent
// of where the help text happens to wrap a line.
func squash(s string) string {
	return strings.Join(strings.Fields(s), " ")
}

// The help must name all five blocked dispatch commands, exactly the five the
// JS contract freezes, and nothing else.
func TestPauseHelp_NamesExactlyTheBlockedDispatchCommands(t *testing.T) {
	want := []string{"implement", "implement-goal", "research", "solution-brief", "deep-research"}
	if got := jsContractBlockedCommands(t); strings.Join(got, ",") != strings.Join(want, ",") {
		t.Errorf("JS denylist: want %q, got %q", want, got)
	}
	if got := pauseHelpDispatchCommands(pauseNewWorkCmd.Long); strings.Join(got, ",") != strings.Join(want, ",") {
		t.Errorf("long help 'dispatch commands' bullet: want exactly %q, got %q", want, got)
	}
}

// The help must carry the statements the implemented contract actually makes.
func TestPauseHelp_StatesTheContractAsImplemented(t *testing.T) {
	long := squash(pauseNewWorkCmd.Long)
	for _, want := range []string{
		// Pausing cancels nothing and does not guarantee a workflow can finish.
		"does NOT guarantee that a running workflow can finish",
		"stalls at its next step whenever that step needs a new child dispatch",
		// A commit hand-off is a child dispatch.
		"cannot start that hand-off while paused",
		// A command that spawns a child task passes the command seam by name.
		"subtask: true in its frontmatter",
		"admitted by name",
		// Denylist matching is exact and case-sensitive.
		"names match exactly and are case-sensitive",
		// Scope: one checkout, the state-root override, no auto-engagement.
		"OPENCODE_STATE_ROOT",
		"linked git worktrees included",
		"there is no auto-engagement",
		// The override applies only inside a harness install.
		"locate the harness install from the current directory first",
		"without consulting the override",
		// A relative override is resolved against the current directory.
		"is resolved against the current directory",
		"or use an absolute path",
	} {
		if !strings.Contains(long, want) {
			t.Errorf("long help must state %q", want)
		}
	}
}

// The engage and disengage help state what the verbs do about a directory at
// the sentinel path (both refuse it, neither removes it), matching the verbs.
func TestPauseHelp_StatesTheDirectoryRefusal(t *testing.T) {
	engage := squash(pauseEngageCmd.Long)
	for _, want := range []string{
		"written atomically",
		"refuses to replace anything at the sentinel path that is neither a regular file nor a symbolic link",
		"leaves it in place",
	} {
		if !strings.Contains(engage, want) {
			t.Errorf("engage help must state %q", want)
		}
	}
	disengage := squash(pauseDisengageCmd.Long)
	for _, want := range []string{
		"A directory at the sentinel path is never removed",
		"reports an error and leaves it in place",
		"remove it by hand",
	} {
		if !strings.Contains(disengage, want) {
			t.Errorf("disengage help must state %q", want)
		}
	}
}

// The overclaims the help used to make must stay out.
func TestPauseHelp_CarriesNoOverclaims(t *testing.T) {
	long := squash(pauseNewWorkCmd.Long)
	for _, stale := range []string{
		// Review, closeout and utility commands that spawn a child task FAIL
		// while engaged.
		"remain reachable while engaged",
		"all state/utility/diagnosis/review/planning",
	} {
		if strings.Contains(long, stale) {
			t.Errorf("long help must not claim %q", stale)
		}
	}
	status := squash(pauseStatusCmd.Long)
	if strings.Contains(status, "Exits 0 in all cases") {
		t.Errorf("status help must not claim %q: status exits non-zero when the project root cannot be resolved", "Exits 0 in all cases")
	}
	// Usage errors exit non-zero too, so the non-zero exit is not reserved
	// for a root that cannot be resolved.
	if strings.Contains(status, "Exits non-zero only") {
		t.Error("status help must not reserve the non-zero exit for root-resolution failures: a usage error exits non-zero as well")
	}
	for _, want := range []string{"Exits 0", "Exits non-zero", "malformed run-shape.yml", "degraded", "usage error"} {
		if !strings.Contains(status, want) {
			t.Errorf("status help must state %q", want)
		}
	}
}

// Command metadata: the verb exposes exactly the three operator-driven
// subcommands (no auto-engage or watchdog verb) and takes no positional
// argument of its own. The validators are exercised rather than compared,
// because function values are not comparable in Go.
func TestPauseCommandMetadata(t *testing.T) {
	if pauseNewWorkCmd.Use != "pause-new-work" {
		t.Errorf("Use: want %q, got %q", "pause-new-work", pauseNewWorkCmd.Use)
	}
	var names []string
	for _, c := range pauseNewWorkCmd.Commands() {
		names = append(names, c.Name())
	}
	sort.Strings(names)
	if got, want := strings.Join(names, ","), "disengage,engage,status"; got != want {
		t.Errorf("subcommands: want exactly %q (operator-driven only), got %q", want, got)
	}
	if pauseNewWorkCmd.RunE == nil {
		t.Error("pause-new-work without a subcommand must print status (RunE is nil)")
	}
	for _, c := range []*cobra.Command{pauseNewWorkCmd, pauseStatusCmd, pauseDisengageCmd, pauseEngageCmd} {
		if c.Args == nil {
			t.Errorf("%s: Args validator is nil", c.Name())
		}
	}
	for _, c := range []*cobra.Command{pauseNewWorkCmd, pauseStatusCmd, pauseDisengageCmd} {
		if err := c.Args(c, []string{"stray"}); err == nil {
			t.Errorf("%s: a positional argument must be rejected", c.Name())
		}
	}
	if err := pauseEngageCmd.Args(pauseEngageCmd, []string{"maintenance", "window"}); err != nil {
		t.Errorf("engage: the reason words must be accepted as positional arguments, got %v", err)
	}
}

// The exit code of each verb, through the real root command tree. This is the
// seam main() uses: Execute() turns whatever rootCmd.Execute() returns into
// os.Exit(exitCodeFromError(err)). Status exits 0 whenever a state can be
// reported — engaged, disengaged, degraded, or no installation — and non-zero
// when the harness project root cannot be resolved, or for a usage error like
// any other command. Every row runs inside the fixture; no row can reach a
// real state root (see FIXTURE ISOLATION).
func TestPauseExitCode_ThroughTheRealCommandTree(t *testing.T) {
	type row struct {
		name string
		args []string // after "pause-new-work"
		seed string   // sentinel body; "" leaves it absent
		want string   // expected fragment of the output
	}
	statusRows := []row{
		{name: "absent sentinel", args: []string{"status"}, want: "state:    disengaged\n"},
		{name: "valid sentinel", args: []string{"status"}, seed: `{"engaged_at":"2026-08-10T00:00:00Z","reason":"maintenance"}` + "\n", want: "state:    engaged\n"},
		{name: "malformed sentinel is engaged, not an error", args: []string{"status"}, seed: "{not json", want: "state:    engaged\n"},
		{name: "no subcommand prints status", args: nil, want: "state:    disengaged\n"},
		{name: "disengage over an absent sentinel is a no-op", args: []string{"disengage"}, want: "disengaged\n"},
	}
	for _, tc := range statusRows {
		t.Run(tc.name, func(t *testing.T) {
			fx := newPauseFixture(t)
			if tc.seed != "" {
				fx.inRepo(t, func() { fx.writeSentinel(t, tc.seed) })
			}
			out, err := runPauseVerb(t, fx, tc.args...)
			if got := exitCodeFromError(err); got != 0 {
				t.Errorf("exit code %d, want 0 (err=%v):\n%s", got, err, out)
			}
			if !strings.Contains(out, tc.want) {
				t.Errorf("output must report %q, got:\n%s", tc.want, out)
			}
		})
	}

	// A degraded read (a directory at the sentinel path) is still a report.
	t.Run("degraded sentinel is reported, exit 0", func(t *testing.T) {
		fx := newPauseFixture(t)
		fx.inRepo(t, func() {
			fx.assertOwns(t, fx.sentinel)
			if err := os.MkdirAll(fx.sentinel, 0o755); err != nil {
				t.Fatal(err)
			}
		})
		out, err := runPauseVerb(t, fx, "status")
		if got := exitCodeFromError(err); got != 0 {
			t.Errorf("exit code %d, want 0 for a degraded state (err=%v):\n%s", got, err, out)
		}
		if want := "state:    engaged (DEGRADED)\n"; !strings.Contains(out, want) {
			t.Errorf("output must report %q, got:\n%s", want, out)
		}
	})

	// A malformed run-shape.yml: the project root cannot be resolved, so no
	// state can be reported. Every verb, and the bare verb, exit non-zero and
	// touch nothing.
	t.Run("malformed run-shape: every verb exits non-zero and writes nothing", func(t *testing.T) {
		fx := newPauseFixture(t)
		rsPath := filepath.Join(fx.root, ".vh-agent-harness", "run-shape.yml")
		if err := os.WriteFile(rsPath, []byte("runtime: [unclosed\n"), 0o644); err != nil {
			t.Fatal(err)
		}
		for _, args := range [][]string{nil, {"status"}, {"engage", "x"}, {"disengage"}} {
			label := strings.Join(append([]string{"pause-new-work"}, args...), " ")
			out, err := runPauseVerbFromBrokenRoot(t, fx, args...)
			if got := exitCodeFromError(err); got == 0 {
				t.Errorf("%s: exit code 0, want non-zero when the project root cannot be resolved:\n%s", label, out)
			}
			if !strings.Contains(out, "Error:") || !strings.Contains(out, "run-shape") {
				t.Errorf("%s: the root-resolution error must be surfaced, got:\n%s", label, out)
			}
			if strings.Contains(out, "state:") {
				t.Errorf("%s: no pause state may be reported when the root is unknown:\n%s", label, out)
			}
			if _, statErr := os.Stat(fx.sentinel); !os.IsNotExist(statErr) {
				t.Errorf("%s: no verb may create the sentinel when the root is unknown (err=%v)", label, statErr)
			}
			assertNoSentinelUnder(t, fx.root)
		}
	})

	// Usage errors exit non-zero like any other command's: the non-zero exit
	// is not reserved for a root that cannot be resolved (the status help
	// says so).
	t.Run("usage errors exit non-zero and write nothing", func(t *testing.T) {
		fx := newPauseFixture(t)
		for _, args := range [][]string{{"status", "stray"}, {"disengage", "stray"}, {"status", "--bogus"}, {"bogus-subcommand"}} {
			label := "pause-new-work " + strings.Join(args, " ")
			out, err := runPauseVerb(t, fx, args...)
			if got := exitCodeFromError(err); got == 0 {
				t.Errorf("%s: exit code 0, want non-zero for a usage error:\n%s", label, out)
			}
			if _, statErr := os.Stat(fx.sentinel); !os.IsNotExist(statErr) {
				t.Errorf("%s: a usage error must not create the sentinel (err=%v)", label, statErr)
			}
		}
	})
}

// CHARACTERIZATION, not endorsement. The override relocates the sentinel only
// INSIDE a harness install: every verb locates the install from the current
// directory first and returns before OPENCODE_STATE_ROOT is consulted. Run
// outside any install, status therefore reports "disengaged" while the
// sentinel at the override root is engaged, disengage leaves that sentinel in
// place, and engage errors. The help says so. Whether the verbs should consult
// the override without an install is a separate decision; if it is ever taken,
// this test and the help move together.
func TestPauseOverride_IsNotConsultedOutsideAnyInstall(t *testing.T) {
	dir := t.TempDir()
	shared := filepath.Join(dir, "shared-state")
	sharedSentinel := filepath.Join(shared, pauseSentinelFilename)
	const body = `{"engaged_at":"2026-11-25T09:00:00Z","reason":"shared"}` + "\n"
	if err := os.MkdirAll(shared, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(sharedSentinel, []byte(body), 0o644); err != nil {
		t.Fatal(err)
	}
	t.Setenv("OPENCODE_STATE_ROOT", shared)
	runWithCwd(t, dir, func() {
		if root, err := pauseProjectRoot(); err != nil || root != "" {
			t.Skipf("cwd %s resolves to a harness install (%q, err=%v): no install-free cwd is available here", dir, root, err)
		}
		out, err := executeCapture(t, []string{"pause-new-work", "status"})
		if err != nil {
			t.Fatalf("status outside any install: %v", err)
		}
		if want := "disengaged\n  (no harness installation found in this directory or any parent)\n"; !strings.Contains(out, want) {
			t.Errorf("status outside any install must report %q, got:\n%s", want, out)
		}
		if strings.Contains(out, "engaged (DEGRADED)") || strings.Contains(out, "state:    engaged\n") {
			t.Errorf("status outside any install must not report the override sentinel as engaged, got:\n%s", out)
		}

		out, err = executeCapture(t, []string{"pause-new-work", "disengage"})
		if err != nil {
			t.Fatalf("disengage outside any install: %v", err)
		}
		if want := "disengaged\n  (no harness installation found; nothing to remove)\n"; !strings.Contains(out, want) {
			t.Errorf("disengage outside any install must report %q, got:\n%s", want, out)
		}

		out, err = executeCapture(t, []string{"pause-new-work", "engage", "x"})
		if err == nil {
			t.Errorf("engage outside any install must error, got:\n%s", out)
		}
	})
	if got, readErr := os.ReadFile(sharedSentinel); readErr != nil || string(got) != body {
		t.Errorf("the override sentinel must be left untouched outside any install (err=%v, body=%q)", readErr, got)
	}
}

// runPauseVerb runs `vh-agent-harness pause-new-work <args...>` through the
// real root command from the fixture root and returns its output with the
// error rootCmd.Execute() reported.
func runPauseVerb(t *testing.T, fx pauseFixture, args ...string) (string, error) {
	t.Helper()
	var out string
	var err error
	fx.inRepo(t, func() {
		out, err = executeCapture(t, append([]string{"pause-new-work"}, args...))
	})
	return out, err
}

// runPauseVerbFromBrokenRoot is runPauseVerb for the one fixture whose
// run-shape is deliberately malformed. fx.inRepo cannot be used there: it
// proves the fixture through pauseProjectRoot, which is exactly the call that
// must fail. The proof that the verbs are aimed at the fixture is the cwd
// itself, and in this state every verb returns the load error before it
// resolves any path, so nothing can be read or written. The state root is
// pinned INSIDE the fixture as well: with the override empty the default root
// derives from the resolved project root, so should root resolution ever stop
// failing here, a verb still could not resolve a sentinel outside the fixture.
func runPauseVerbFromBrokenRoot(t *testing.T, fx pauseFixture, args ...string) (string, error) {
	t.Helper()
	t.Setenv("OPENCODE_STATE_ROOT", filepath.Join(fx.root, "pinned-state"))
	var out string
	var err error
	runWithCwd(t, fx.root, func() {
		if cwd, cwdErr := os.Getwd(); cwdErr != nil || !sameDirPath(cwd, fx.root) {
			t.Fatalf("cwd %q (err=%v) is not the fixture %q: refusing to run a verb outside the fixture", cwd, cwdErr, fx.root)
		}
		out, err = executeCapture(t, append([]string{"pause-new-work"}, args...))
	})
	return out, err
}

// ---- advisory view (doctor, uninstall) -------------------------------------
//
// doctor and uninstall only DESCRIBE a present pause sentinel; nothing they
// print is a condition of anything. These tests pin the helpers they share:
// the root resolution, the notice read from a sentinel, and the sanitizer that
// makes sentinel text printable on one line. The two surfaces themselves are
// covered in doctor_test.go and lifecycle_test.go.

// TestPauseProjectRootFor_IsTheVerbResolution: the advisory resolution from a
// directory is the verb resolution from that directory as cwd, from the root
// and from below it — and, like the verbs, it finds no install outside one,
// whatever the override holds.
func TestPauseProjectRootFor_IsTheVerbResolution(t *testing.T) {
	fx := newPauseFixture(t)
	sub := filepath.Join(fx.root, "packages", "app")
	if err := os.MkdirAll(sub, 0o755); err != nil {
		t.Fatal(err)
	}
	for _, dir := range []string{fx.root, sub} {
		root, err := pauseProjectRootFor(dir)
		if err != nil || !sameDirPath(root, fx.root) {
			t.Errorf("pauseProjectRootFor(%s) = (%q, %v), want the fixture root", dir, root, err)
		}
	}
	fx.inDir(t, sub, func() {
		fromCwd, errCwd := pauseProjectRoot()
		fromDir, errDir := pauseProjectRootFor(sub)
		if errCwd != nil || errDir != nil || fromCwd != fromDir {
			t.Errorf("verb resolution (%q, err=%v) and advisory resolution (%q, err=%v) disagree",
				fromCwd, errCwd, fromDir, errDir)
		}
	})
	inNoInstallDir(t, func() {
		dir, err := os.Getwd()
		if err != nil {
			t.Fatal(err)
		}
		if root, err := pauseProjectRootFor(dir); err != nil || root != "" {
			t.Errorf("pauseProjectRootFor outside any install = (%q, %v), want (\"\", nil)", root, err)
		}
	})
}

// A present-but-malformed run-shape makes root resolution fail. The advisory
// view must surface that as "unknown" (an error), never fold it into "absent".
func TestPauseProjectRootFor_MalformedRunShapeIsAnError(t *testing.T) {
	fx := newPauseFixture(t)
	rsPath := filepath.Join(fx.root, ".vh-agent-harness", "run-shape.yml")
	if err := os.WriteFile(rsPath, []byte("runtime: [unclosed\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	root, err := pauseProjectRootFor(fx.root)
	if err == nil || root != "" {
		t.Errorf("malformed run-shape: want (\"\", error), got (%q, %v)", root, err)
	}
	n, present, nerr := pauseNoticeFor(fx.root)
	if nerr == nil || present || n != (pauseNotice{}) {
		t.Errorf("pauseNoticeFor under a malformed run-shape: want (zero, false, error), got (%+v, %v, %v)", n, present, nerr)
	}
}

// TestPauseNoticeFor pins the advisory view against the sentinel read
// contract: absent is "nothing to report"; present is reported with whatever
// the sentinel records (and nothing it does not); a read failure is degraded,
// still present, and carries the error; malformed content is engaged but not
// degraded, exactly as the status verb treats it.
func TestPauseNoticeFor(t *testing.T) {
	const ts = "2026-11-23T05:17:34Z"
	type want struct {
		present, degraded bool
		since, reason     string
		readErr           bool // a read error is reported
	}
	// A setup seeds the fixture and returns it, so a row may repoint the
	// sentinel the notice is expected to name (the override row).
	cases := []struct {
		name  string
		setup func(t *testing.T, fx pauseFixture) pauseFixture
		want  want
	}{
		{name: "absent", want: want{}},
		{name: "engaged", setup: func(t *testing.T, fx pauseFixture) pauseFixture {
			fx.writeSentinel(t, `{"engaged_at":"`+ts+`","reason":"release cut"}`+"\n")
			return fx
		}, want: want{present: true, since: ts, reason: "release cut"}},
		{name: "js writer millisecond timestamp", setup: func(t *testing.T, fx pauseFixture) pauseFixture {
			fx.writeSentinel(t, `{"engaged_at":"2026-11-23T05:17:34.123Z","reason":"x"}`)
			return fx
		}, want: want{present: true, since: "2026-11-23T05:17:34.123Z", reason: "x"}},
		{name: "no reason", setup: func(t *testing.T, fx pauseFixture) pauseFixture {
			fx.writeSentinel(t, `{"engaged_at":"`+ts+`"}`)
			return fx
		}, want: want{present: true, since: ts}},
		{name: "no engaged_at", setup: func(t *testing.T, fx pauseFixture) pauseFixture {
			fx.writeSentinel(t, `{"reason":"no timestamp"}`)
			return fx
		}, want: want{present: true, reason: "no timestamp"}},
		{name: "empty object", setup: func(t *testing.T, fx pauseFixture) pauseFixture {
			fx.writeSentinel(t, `{}`)
			return fx
		}, want: want{present: true}},
		{name: "reason not a string", setup: func(t *testing.T, fx pauseFixture) pauseFixture {
			fx.writeSentinel(t, `{"engaged_at":"`+ts+`","reason":42}`)
			return fx
		}, want: want{present: true, since: ts}},
		{name: "engaged_at not a string", setup: func(t *testing.T, fx pauseFixture) pauseFixture {
			fx.writeSentinel(t, `{"engaged_at":1763879854,"reason":"epoch"}`)
			return fx
		}, want: want{present: true, reason: "epoch"}},
		{name: "malformed json is engaged not degraded", setup: func(t *testing.T, fx pauseFixture) pauseFixture {
			fx.writeSentinel(t, `{not json`)
			return fx
		}, want: want{present: true}},
		{name: "sentinel is a symlink", setup: func(t *testing.T, fx pauseFixture) pauseFixture {
			fx.symlinkTarget(t, `{"engaged_at":"`+ts+`","reason":"via link"}`)
			return fx
		}, want: want{present: true, since: ts, reason: "via link"}},
		{name: "sentinel is a directory", setup: func(t *testing.T, fx pauseFixture) pauseFixture {
			fx.assertOwns(t, fx.sentinel)
			if err := os.Mkdir(fx.sentinel, 0o755); err != nil {
				t.Fatal(err)
			}
			return fx
		}, want: want{present: true, degraded: true, readErr: true}},
		{name: "under the override", setup: func(t *testing.T, fx pauseFixture) pauseFixture {
			override := filepath.Join(fx.root, "override-state")
			fx.withOverride(t, override)
			fx.sentinel = filepath.Join(override, pauseSentinelFilename)
			fx.writeSentinel(t, `{"engaged_at":"`+ts+`","reason":"elsewhere"}`)
			return fx
		}, want: want{present: true, since: ts, reason: "elsewhere"}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			fx := newPauseFixture(t)
			if tc.setup != nil {
				fx = tc.setup(t, fx)
			}
			n, present, err := pauseNoticeFor(fx.root)
			if err != nil {
				t.Fatalf("pauseNoticeFor: %v", err)
			}
			if present != tc.want.present {
				t.Fatalf("present = %v, want %v (notice %+v)", present, tc.want.present, n)
			}
			if !present {
				if n != (pauseNotice{}) {
					t.Errorf("nothing to report must be the zero notice, got %+v", n)
				}
				return
			}
			if n.degraded != tc.want.degraded {
				t.Errorf("degraded = %v, want %v", n.degraded, tc.want.degraded)
			}
			if n.path != fx.sentinel {
				t.Errorf("path = %q, want the fixture sentinel %q", n.path, fx.sentinel)
			}
			if n.since != tc.want.since || n.reason != tc.want.reason {
				t.Errorf("since, reason = %q, %q; want %q, %q", n.since, n.reason, tc.want.since, tc.want.reason)
			}
			if (n.readErr != "") != tc.want.readErr {
				t.Errorf("readErr = %q, want a read error reported: %v", n.readErr, tc.want.readErr)
			}
			// pauseNoticeFor never fills the age; withAge does.
			if n.age != "" || n.ageWhy != "" {
				t.Errorf("age, ageWhy must be empty before withAge, got %q, %q", n.age, n.ageWhy)
			}
		})
	}

	// Outside any install the override is not consulted — the documented CLI
	// behaviour the verbs pin (TestPauseOverride_IsNotConsultedOutsideAnyInstall).
	// The advisory view follows it, so it cannot disagree with status there.
	inNoInstallDir(t, func() {
		dir, err := os.Getwd()
		if err != nil {
			t.Fatal(err)
		}
		override := filepath.Join(dir, "state")
		sentinel := filepath.Join(override, pauseSentinelFilename)
		assertPausePathInside(t, dir, sentinel)
		if err := os.MkdirAll(override, 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(sentinel, []byte(`{"engaged_at":"`+ts+`","reason":"shared"}`), 0o644); err != nil {
			t.Fatal(err)
		}
		n, present, nerr := pauseNoticeFor(dir)
		if nerr != nil || present || n != (pauseNotice{}) {
			t.Errorf("outside any install: want (zero, false, nil) despite an engaged override sentinel, got (%+v, %v, %v)", n, present, nerr)
		}
	})
}

// TestPauseNoticeWithAge: the age comes from engaged_at as of `now`, in the
// two shapes the writers emit, and an engaged_at that is unusable yields
// "unknown" with a reason instead of a number — never a negative one.
func TestPauseNoticeWithAge(t *testing.T) {
	now := time.Date(2026, 11, 26, 7, 30, 0, 0, time.UTC)
	cases := []struct {
		name        string
		since       string
		age, ageWhy string
	}{
		{name: "go writer seconds", since: "2026-11-23T05:17:34Z", age: "3d2h"},
		{name: "js writer milliseconds", since: "2026-11-23T05:17:34.123Z", age: "3d2h"},
		{name: "zone offset", since: "2026-11-23T12:17:34+07:00", age: "3d2h"},
		{name: "under a day", since: "2026-11-26T04:25:00Z", age: "3h5m"},
		{name: "same instant", since: "2026-11-26T07:30:00Z", age: "0s"},
		{name: "unrecognized", since: "yesterday", ageWhy: "unrecognized timestamp"},
		{name: "date only", since: "2026-11-23", ageWhy: "unrecognized timestamp"},
		{name: "in the future", since: "2026-11-26T07:30:01Z", ageWhy: "timestamp is in the future"},
		{name: "older than a Duration can hold", since: "0001-01-01T00:00:00Z", ageWhy: "timestamp is too far in the past"},
		{name: "ancient but representable", since: "2000-01-01T00:00:00Z", age: "9826d7h"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got := (pauseNotice{since: tc.since}).withAge(now)
			if got.age != tc.age || got.ageWhy != tc.ageWhy {
				t.Errorf("withAge(%q) = (%q, %q), want (%q, %q)", tc.since, got.age, got.ageWhy, tc.age, tc.ageWhy)
			}
		})
	}
	if got := (pauseNotice{}).withAge(now); got.age != "" || got.ageWhy != "" {
		t.Errorf("no engaged_at: want no age and no complaint, got (%q, %q)", got.age, got.ageWhy)
	}
}

func TestPauseAgeString(t *testing.T) {
	cases := []struct {
		d    time.Duration
		want string
	}{
		{0, "0s"},
		{300 * time.Millisecond, "0s"},
		{59 * time.Second, "59s"},
		{time.Minute, "1m0s"},
		{59*time.Minute + 59*time.Second, "59m59s"},
		{3*time.Hour + 5*time.Minute + 2*time.Second, "3h5m"},
		{36 * time.Hour, "1d12h"},
		{90*time.Hour + 15*time.Minute, "3d18h"},
		{100000 * time.Hour, "4166d16h"},
	}
	for _, tc := range cases {
		if got := pauseAgeString(tc.d); got != tc.want {
			t.Errorf("pauseAgeString(%s) = %q, want %q", tc.d, got, tc.want)
		}
	}
}

// TestPauseStripEscapes pins the escape-sequence grammar of the sanitizer's
// first step on its own: every sequence goes whole, what precedes and follows
// it stays, and an unterminated string sequence swallows the rest rather than
// leaking its payload.
func TestPauseStripEscapes(t *testing.T) {
	cases := []struct{ in, want string }{
		{"", ""},
		{"plain text", "plain text"},
		{"héllo → ok", "héllo → ok"},
		{"a\x1b[31mred\x1b[0mb", "aredb"},
		{"a\x1b[2Jb", "ab"},
		{"a\x1b[?25lb", "ab"},
		{"a\x1b[38:5:9mX\x1b[mb", "aXb"},
		{"a\x1b[Bb", "ab"},
		{"a\x1b7b", "ab"},
		{"a\x1b]0;window title\x07b", "ab"},
		{"a\x1b]52;c;aGVsbG8=\x1b\\b", "ab"},
		{"a\x1bP1;2q\x1b\\b", "ab"},
		{"a\x1bXsos\x1b\\b", "ab"},
		{"a\x1b^pm\x1b\\b", "ab"},
		{"a\x1b_apc\x1b\\b", "ab"},
		{"a\x1b", "a"},
		{"a\x1b[", "a"},
		{"a\x1b]", "a"},
		{"a\x1b]0;unterminated", "a"},
		{"a\x1b]0;\x1b[31mx", "a"},
	}
	for _, tc := range cases {
		if got := pauseStripEscapes(tc.in); got != tc.want {
			t.Errorf("pauseStripEscapes(%q) = %q, want %q", tc.in, got, tc.want)
		}
	}
}

// TestPauseSanitizeText pins the whole sanitizer on representative inputs.
func TestPauseSanitizeText(t *testing.T) {
	cases := []struct{ name, in, want string }{
		{"empty", "", ""},
		{"plain", "release cut in progress", "release cut in progress"},
		{"utf-8 kept", "café ☕", "café ☕"},
		{"emoji kept", "hold 🚀 please", "hold 🚀 please"},
		{"newline", "release\ncut", "release cut"},
		{"crlf", "release\r\ncut", "release cut"},
		{"tab", "a\tb", "a b"},
		{"vertical tab and form feed", "a\vb\fc", "a b c"},
		{"nul and other controls", "a\x00b\x01c\x7f", "abc"},
		{"bell", "a\x07b", "ab"},
		{"color", "a\x1b[31mred\x1b[0m", "ared"},
		{"clear screen", "x\x1b[2Jy", "xy"},
		{"osc title", "a\x1b]0;pwned\x07b", "ab"},
		{"line separator is a space", "a\u2028b", "a b"},
		{"paragraph separator is a space", "a\u2029b", "a b"},
		{"no-break space is a space", "a\u00a0b", "a b"},
		{"bidi override dropped", "a\u202eb\u202cc", "abc"},
		{"zero-width dropped", "a\u200bb\u200dc\ufeff", "abc"},
		{"invalid utf-8 dropped", "bad\xffutf8", "badutf8"},
		{"encoded surrogate dropped", "a\xed\xa0\x80b", "ab"},
		{"private use dropped", "a\ue000b", "ab"},
		{"doubled spaces", "a  b", "a b"},
		{"trimmed", "  padded  ", "padded"},
		{"all whitespace", " \t\n ", ""},
		{"at the cap", strings.Repeat("x", pauseTextCap), strings.Repeat("x", pauseTextCap)},
		{"one over the cap", strings.Repeat("x", pauseTextCap+1), strings.Repeat("x", pauseTextCap) + "..."},
		// Regression (slice-4 review): a space past the cap is written without
		// being tested against it. With an equality gate that took the count
		// past the cap for good, and nothing after it was ever cut again.
		{"cap then space then one rune", strings.Repeat("x", pauseTextCap) + " y", strings.Repeat("x", pauseTextCap) + "..."},
		{"cap then space then flood", strings.Repeat("x", pauseTextCap) + " " + strings.Repeat("y", 5000), strings.Repeat("x", pauseTextCap) + "..."},
		{"cut never ends on a space", strings.Repeat("x", pauseTextCap-1) + " y", strings.Repeat("x", pauseTextCap-1) + "..."},
		{"cap counts runes not bytes", strings.Repeat("é", pauseTextCap+5), strings.Repeat("é", pauseTextCap) + "..."},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if got := pauseSanitizeText(tc.in); got != tc.want {
				t.Errorf("pauseSanitizeText(%q) = %q, want %q", tc.in, got, tc.want)
			}
		})
	}
}

// hostilePauseTexts are reason strings an adversarial engage could have
// written. The common intent is to break the line the caller prints them on:
// clear or restyle the terminal, write a title or clipboard payload, add
// lines that imitate doctor output, reverse the reading order, or flood.
var hostilePauseTexts = []string{
	"\x1b[2J\x1b[Hwipe the screen",
	"\x1b]0;pwned title\x07title set",
	"\x1b]52;c;aGVsbG8=\x07clipboard write",
	"\x1b[?1049h\x1b[?25lalternate buffer",
	"\x1b[1A\x1b[2Kcursor up, erase",
	"\n    managed-drift        FAIL forged from the reason",
	"\r\nsummary: 0 problem(s), 0 warning(s)\nresult: HEALTHY\n",
	"\nresult: HEALTHY",
	"line1\nline2\rline3\vline4\fline5",
	"\x00\x01\x02\x03\x04\x05\x06\x08\x0b\x0e\x0f\x10\x1f\x7f",
	"\u202ereserved made trustworthy\u202c",
	"\u200b\u200d\u2060\ufeffzero width",
	"bad\xff\xfeutf8",
	strings.Repeat("\x1b[31m", 300),
	strings.Repeat("\n", 500),
	strings.Repeat("w", 5000),
	strings.Repeat("w", pauseTextCap) + " " + strings.Repeat("w", 5000),
	strings.Repeat("w w", 3000),
	"\x1b",
	"\x1b[",
	"\x1b]",
	"\x1b[2J",
}

// assertPauseTextIsOneLine fails unless s is valid UTF-8, one line, made of
// printable runes and single spaces only, and within the cap.
func assertPauseTextIsOneLine(t *testing.T, label, s string) {
	t.Helper()
	if !utf8.ValidString(s) {
		t.Errorf("%s: not valid UTF-8", label)
	}
	if n := utf8.RuneCountInString(s); n > pauseTextCap+3 {
		t.Errorf("%s: %d runes, want at most %d", label, n, pauseTextCap+3)
	}
	if strings.HasPrefix(s, " ") || strings.HasSuffix(s, " ") || strings.Contains(s, "  ") {
		t.Errorf("%s: leading, trailing or doubled space in %q", label, s)
	}
	for _, r := range s {
		if r != ' ' && !unicode.IsPrint(r) {
			t.Errorf("%s: rune %U is not printable", label, r)
			return
		}
	}
}

// TestPauseSanitizeText_HostileInputKeepsLineShape: whatever a hostile
// sentinel put in the reason, what reaches the output stays one printable
// line inside the cap. Nothing about the structure of the output — which
// line is which, where the verdict is — can be changed from inside it.
func TestPauseSanitizeText_HostileInputKeepsLineShape(t *testing.T) {
	for _, in := range hostilePauseTexts {
		got := pauseSanitizeText(in)
		assertPauseTextIsOneLine(t, fmt.Sprintf("sanitize(%q)", in), got)
		if strings.ContainsAny(got, "\n\r") {
			t.Errorf("sanitize(%q) = %q: contains a line break", in, got)
		}
	}
	// A forged doctor result line loses exactly what made it a result line.
	forged := pauseSanitizeText("\n    managed-drift        FAIL forged from the reason\n")
	if want := "managed-drift FAIL forged from the reason"; forged != want {
		t.Errorf("forged result line: got %q, want %q", forged, want)
	}
	// The terminal-payload cases keep the words and lose the payload.
	if got := pauseSanitizeText("\x1b]0;pwned title\x07title set"); got != "title set" {
		t.Errorf("OSC title: got %q", got)
	}
	if got := pauseSanitizeText("\x1b[2J\x1b[Hwipe the screen"); got != "wipe the screen" {
		t.Errorf("clear screen: got %q", got)
	}
}

// TestPausePathForDisplay: a path is printed as it stands unless it carries
// something that could break the line; then it is quoted WHOLE. Unlike
// sentinel text it is an address: its spaces are not collapsed and its length
// is not capped, or the operator could no longer find the file.
func TestPausePathForDisplay(t *testing.T) {
	long := "/" + strings.Repeat("segment/", 150) + "pause-new-work.json"
	cases := []struct{ name, in, want string }{
		{"plain", "/repo/.opencode/state/pause-new-work.json", "/repo/.opencode/state/pause-new-work.json"},
		{"doubled space kept", "/my  project/.opencode/state/x.json", "/my  project/.opencode/state/x.json"},
		{"leading and trailing space kept", " /state/x.json ", " /state/x.json "},
		{"long path never cut", long, long},
		{"utf-8 kept", "/répertoire/état/pause-new-work.json", "/répertoire/état/pause-new-work.json"},
		{"newline quoted", "/a\nb/x.json", `"/a\nb/x.json"`},
		{"carriage return and tab quoted", "/a\r\tb/x.json", `"/a\r\tb/x.json"`},
		{"escape byte quoted", "/a\x1b[31mb/x.json", `"/a\x1b[31mb/x.json"`},
		{"bidi override quoted", "/a\u202eb/x.json", `"/a\u202eb/x.json"`},
		{"nul quoted", "/a\x00b", `"/a\x00b"`},
		{"invalid utf-8 quoted", "/a\xffb/x.json", `"/a\xffb/x.json"`},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if got := pausePathForDisplay(tc.in); got != tc.want {
				t.Errorf("pausePathForDisplay(%q) = %q, want %q", tc.in, got, tc.want)
			}
		})
	}
}
