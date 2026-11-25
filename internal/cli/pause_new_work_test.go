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
//     exact path it is about to use lies inside the test's own fixture.
//
// These tests use runWithCwd (process-global cwd) and t.Setenv (process-global
// env), so they MUST NOT use t.Parallel().

import (
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"flag"
	"fmt"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
	"testing"
	"time"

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
// for root and fails the test unless it lies inside the fixture.
func (f pauseFixture) assertSentinelTarget(t *testing.T, root string) string {
	t.Helper()
	sp := pauseSentinelPath(root)
	assertPausePathInside(t, f.root, sp)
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
		if got := fx.guardWriter(t); got != filepath.Join("rel-state", pauseSentinelFilename) {
			t.Fatalf("relative sentinel: want %q, got %q", filepath.Join("rel-state", pauseSentinelFilename), got)
		}
		cmd, _ := newOutCmd()
		if err := runPauseEngage(cmd, []string{"maintenance"}); err != nil {
			t.Fatalf("engage: %v", err)
		}
	})
	if _, err := os.Stat(sentinel); err != nil {
		t.Fatalf("sentinel not written at %s: %v", sentinel, err)
	}
	if _, err := os.Stat(fx.sentinel); !os.IsNotExist(err) {
		t.Fatalf("default-root sentinel must stay absent under a relative override (err=%v)", err)
	}

	// The same relative name resolves elsewhere from another cwd: disengaged.
	fx.inDir(t, elsewhere, func() {
		if got := statusOutput(t, fx); !strings.Contains(got, "state:    disengaged") {
			t.Errorf("status from elsewhere: want disengaged, got %q", got)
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
		if want := "To disengage: vh-agent-harness pause-new-work disengage\n"; !strings.HasSuffix(out, want) {
			t.Errorf("degraded status: want suffix %q, got %q", want, out)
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

// FAILING EXPECTATION (slice 3) — recorded, deliberately skipped, NOT green.
//
// The JS contract's disengage() refuses a directory sentinel (unlinkSync
// raises EISDIR), so a directory left at the sentinel path can only be cleared
// by hand. The Go verb goes through os.Remove, which removes an EMPTY
// directory, so the two halves of "one source of truth" disagree on the same
// sentinel shape. Slice 3 makes the directory refusal consistent; un-skip this
// test there.
//
// Evidence captured at baseline (2026-11-25, HEAD d915c0f, targeted
// `go test ./internal/cli/ -run TestPauseDisengage_EmptyDirectoryRefusalExpected -v`
// with the skip removed): runPauseDisengage returned nil and printed
// "(removed; covered new work is permitted again)", and the sentinel directory
// was gone afterwards.
func TestPauseDisengage_EmptyDirectoryRefusalExpected(t *testing.T) {
	t.Skip("failing expectation for slice 3: the Go disengage removes an empty sentinel directory while the JS contract refuses it (evidence in the comment above)")
	fx := newPauseFixture(t)
	fx.inRepo(t, func() { assertPauseDisengageRefusesEmptyDirectory(t, fx) })
}

// assertPauseDisengageRefusesEmptyDirectory is the assertion slice 3 turns on:
// a directory at the sentinel path must be refused by BOTH writers.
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
	} {
		if !strings.Contains(long, want) {
			t.Errorf("long help must state %q", want)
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
