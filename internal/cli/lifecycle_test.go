package cli

import (
	"fmt"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"

	"github.com/vhqtvn/vh-agent-harness/internal/manifest"
)

// addProjectOwned writes a project-owned file to disk and records it in the
// manifest so uninstall tests can assert the preserve/force contract.
func addProjectOwned(t *testing.T, root, rel string) {
	t.Helper()
	abs := filepath.Join(root, filepath.FromSlash(rel))
	if err := os.MkdirAll(filepath.Dir(abs), 0o755); err != nil {
		t.Fatalf("mkdir: %v", err)
	}
	if err := os.WriteFile(abs, []byte("project-owned content\n"), 0o644); err != nil {
		t.Fatalf("write: %v", err)
	}
	m := readDiskManifest(t, root)
	m.SetFile(rel, manifest.File{Hash: "sha256:0", Class: manifest.ClassProjectOwned})
	if err := m.Write(root); err != nil {
		t.Fatalf("write manifest: %v", err)
	}
}

// corruptManaged overwrites a tracked managed file with junk so drift is real.
func corruptManaged(t *testing.T, root, rel string) {
	t.Helper()
	abs := filepath.Join(root, filepath.FromSlash(rel))
	if err := os.WriteFile(abs, []byte("CORRUPTED-BY-TEST\n"), 0o644); err != nil {
		t.Fatalf("corrupt %s: %v", rel, err)
	}
}

// pathExists reports whether abs exists on disk.
func pathExists(t *testing.T, abs string) bool {
	t.Helper()
	_, err := os.Stat(abs)
	if err == nil {
		return true
	}
	if os.IsNotExist(err) {
		return false
	}
	t.Fatalf("stat %s: %v", abs, err)
	return false
}

// ---- uninstall -------------------------------------------------------------

func TestUninstall_PreservesStateProjectOwnedRemovesManaged(t *testing.T) {
	root := t.TempDir()
	seedLegacyManifest(t, root)

	const managedRel = ".opencode/agents/planner.md"
	const localRel = ".local/coordinator/README.md"
	const stateRel = ".opencode/state/session.json"
	const ownedRel = "docs/my-notes.md"

	// Add project-owned file + manifest entry.
	addProjectOwned(t, root, ownedRel)
	// Add runtime state.
	stateAbs := filepath.Join(root, filepath.FromSlash(stateRel))
	os.MkdirAll(filepath.Dir(stateAbs), 0o755)
	os.WriteFile(stateAbs, []byte("{}"), 0o644)

	runWithCwd(t, root, func() {
		uninstallForce = false
		cmd, buf := newOutCmd()
		if err := runUninstall(cmd, []string{}); err != nil {
			t.Fatalf("uninstall: %v", err)
		}
		out := buf.String()
		if !strings.Contains(out, "leftover (intentionally preserved)") {
			t.Errorf("uninstall want leftover report, got %q", out)
		}
		if !strings.Contains(out, ownedRel) || !strings.Contains(out, "project-owned") {
			t.Errorf("leftover report want %s as project-owned, got %q", ownedRel, out)
		}
		if !strings.Contains(out, ".local") {
			t.Errorf("leftover report want .local, got %q", out)
		}
	})

	// Managed file removed.
	if pathExists(t, filepath.Join(root, managedRel)) {
		t.Errorf("managed file %s still on disk after uninstall", managedRel)
	}
	// Project-owned preserved.
	if !pathExists(t, filepath.Join(root, ownedRel)) {
		t.Errorf("project-owned %s removed (should be preserved)", ownedRel)
	}
	// State preserved.
	if !pathExists(t, stateAbs) {
		t.Errorf("state %s removed (should be preserved)", stateRel)
	}
	// .local/ preserved entirely (managed-class scaffold examples included).
	if !pathExists(t, filepath.Join(root, localRel)) {
		t.Errorf(".local file %s removed (should be preserved)", localRel)
	}
	// Manifest removed LAST.
	if pathExists(t, manifest.FilePath(root)) {
		t.Errorf("manifest still on disk after uninstall")
	}
}

func TestUninstall_ForceRemovesProjectOwnedKeepsStateAndLocal(t *testing.T) {
	root := t.TempDir()
	seedLegacyManifest(t, root)

	const ownedRel = "docs/force-owned.md"
	const localRel = ".local/coordinator/README.md"
	const stateRel = ".opencode/state/x.json"
	addProjectOwned(t, root, ownedRel)
	stateAbs := filepath.Join(root, filepath.FromSlash(stateRel))
	os.MkdirAll(filepath.Dir(stateAbs), 0o755)
	os.WriteFile(stateAbs, []byte("{}"), 0o644)

	runWithCwd(t, root, func() {
		uninstallForce = true
		cmd, _ := newOutCmd()
		if err := runUninstall(cmd, []string{}); err != nil {
			t.Fatalf("uninstall --force: %v", err)
		}
	})
	// --force removes project-owned.
	if pathExists(t, filepath.Join(root, ownedRel)) {
		t.Errorf("project-owned %s still on disk after --force", ownedRel)
	}
	// --force STILL preserves state + .local.
	if !pathExists(t, stateAbs) {
		t.Errorf("state %s removed by --force (should be preserved)", stateRel)
	}
	if !pathExists(t, filepath.Join(root, localRel)) {
		t.Errorf(".local %s removed by --force (should be preserved)", localRel)
	}
}

// ---- uninstall × pause sentinel ---------------------------------------------
//
// uninstall never deletes the pause-on-new-work sentinel, with or without
// --force: it is runtime state, so a pause outlives the harness and a later
// install picks it up again. When one is present, uninstall says so — that it
// is retained, where it lives, and how to clear it — and nothing else changes:
// what uninstall deletes does not depend on the sentinel.
//
// Every row runs against an isolated temporary install; the uninstall verb is
// never aimed at this repository.

// pauseEngagedBody is a well-formed sentinel as the Go writer leaves it.
const pauseEngagedBody = `{"engaged_at":"2026-11-23T05:17:34Z","reason":"release cut"}`

// uninstallPauseFixture wraps root as a pause fixture (the sentinel is
// <root>/.opencode/state/pause-new-work.json) and pins the override empty, so
// nothing here can reach a real state root.
func uninstallPauseFixture(t *testing.T, root string) pauseFixture {
	t.Helper()
	t.Setenv("OPENCODE_STATE_ROOT", "")
	stateDir := filepath.Join(root, ".opencode", "state")
	if err := os.MkdirAll(stateDir, 0o755); err != nil {
		t.Fatalf("mkdir state dir: %v", err)
	}
	return pauseFixture{root: root, stateDir: stateDir, sentinel: filepath.Join(stateDir, pauseSentinelFilename)}
}

// uninstallOut runs uninstall from root with the given --force setting and
// returns its output with the error. The package flag is put back when the
// test ends: the tests above set it and leave it.
func uninstallOut(t *testing.T, root string, force bool) (string, error) {
	t.Helper()
	saved := uninstallForce
	t.Cleanup(func() { uninstallForce = saved })
	uninstallForce = force
	var out string
	var err error
	runWithCwd(t, root, func() {
		cmd, buf := newOutCmd()
		err = runUninstall(cmd, nil)
		out = buf.String()
	})
	return out, err
}

// pauseRetentionNotes returns the pause-retention notes in an uninstall
// report.
func pauseRetentionNotes(out string) []string {
	var notes []string
	for _, line := range strings.Split(out, "\n") {
		if strings.HasPrefix(line, pauseNotePrefix) {
			notes = append(notes, line)
		}
	}
	return notes
}

// assertPauseRetentionNote fails unless out carries exactly one retention
// note, as a whole printable line that says the sentinel is retained with or
// without --force, names where it lives and how to clear it, and contains
// every fragment in want.
func assertPauseRetentionNote(t *testing.T, out, sentinel string, want []string) {
	t.Helper()
	notes := pauseRetentionNotes(out)
	if len(notes) != 1 {
		t.Fatalf("want exactly one pause retention note, got %d: %q\n%s", len(notes), notes, out)
	}
	for _, fragment := range append([]string{
		"pause-new-work",
		"uninstall does not remove",
		"--force",
		sentinel,
		"Clear it with: vh-agent-harness pause-new-work disengage",
	}, want...) {
		if !strings.Contains(notes[0], fragment) {
			t.Errorf("retention note = %q, want it to contain %q", notes[0], fragment)
		}
	}
	assertPrintableReport(t, "retention note", notes[0])
	if !strings.Contains(out, "\n"+notes[0]+"\n") && !strings.HasPrefix(out, notes[0]+"\n") {
		t.Errorf("the retention note must be a whole line, got %q", notes[0])
	}
}

// skipWhenInsideAnInstall skips the test when dir — a temp root that carries
// no run-shape marker of its own — sits inside a harness install. Root
// resolution walks up past such a fixture, so a row that relies on finding
// nothing above it would read that install's REAL sentinel instead. Should the
// temp dir sit inside an install (a TMPDIR nested in a repo), the row skips
// rather than aim the verb at that install.
func skipWhenInsideAnInstall(t *testing.T, dir string) {
	t.Helper()
	enclosing, err := pauseProjectRootFor(dir)
	if err != nil {
		t.Skipf("%s: run-shape load error above the fixture: %v", dir, err)
	}
	if enclosing != "" {
		t.Skipf("%s sits inside harness install %s (TMPDIR=%q): this row would read that install's real sentinel", dir, enclosing, os.Getenv("TMPDIR"))
	}
}

// TestUninstall_PauseSentinel: on a seam install the sentinel is retained,
// with and without --force, whatever it holds, and the report says so; with
// no sentinel there is no note at all. On a legacy (manifest) install — which
// has no run-shape marker — the pause verbs cannot resolve the install, status
// reports disengaged, and uninstall keeps quiet too, while still leaving the
// file alone; give that install the marker and the note appears, because
// uninstall resolves the sentinel exactly the way status does.
func TestUninstall_PauseSentinel(t *testing.T) {
	hostileBody, _ := pauseHostileSentinelBody(t, "2026-11-23T05:17:34Z",
		"\x1b[2J\x1b]0;pwned\x07\n    managed-drift        FAIL forged from the reason\n")
	engagedNote := []string{"pause-new-work is engaged"}
	cases := []struct {
		name     string
		legacy   bool // legacy (manifest) install instead of a seam install
		marker   bool // legacy install that also carries the run-shape marker
		force    bool
		body     string   // sentinel body; "" = no sentinel
		wantNote []string // fragments the note must carry; nil = no note
	}{
		{name: "seam engaged", body: pauseEngagedBody, wantNote: engagedNote},
		{name: "seam engaged with --force", force: true, body: pauseEngagedBody, wantNote: engagedNote},
		{name: "seam malformed content", body: "{not json", wantNote: engagedNote},
		{name: "seam hostile reason", body: hostileBody, wantNote: engagedNote},
		{name: "seam absent"},
		{name: "seam absent with --force", force: true},
		{name: "legacy engaged", legacy: true, body: pauseEngagedBody},
		{name: "legacy engaged with run-shape marker", legacy: true, marker: true, body: pauseEngagedBody, wantNote: engagedNote},
		{name: "legacy absent", legacy: true},
	}
	// What each uninstall removed, per install kind and --force setting. It
	// must not depend on the sentinel: an uninstall that found a sentinel
	// removed exactly what the same uninstall removes without one.
	removed := map[string]string{}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			root := t.TempDir()
			if tc.legacy && !tc.marker {
				skipWhenInsideAnInstall(t, root)
			}
			managed := seamManagedProbe
			if tc.legacy {
				seedLegacyManifest(t, root)
				managed = ".opencode/agents/planner.md"
				if tc.marker {
					dir := filepath.Join(root, ".vh-agent-harness")
					if err := os.MkdirAll(dir, 0o755); err != nil {
						t.Fatal(err)
					}
					if err := os.WriteFile(filepath.Join(dir, "run-shape.yml"), []byte(pauseRunShapeFixture), 0o644); err != nil {
						t.Fatal(err)
					}
				}
			} else {
				seamInstallInto(t, root)
			}
			fx := uninstallPauseFixture(t, root)
			if tc.body != "" {
				fx.writeSentinel(t, tc.body)
			}

			out, err := uninstallOut(t, root, tc.force)
			if err != nil {
				t.Fatalf("uninstall: %v (out:\n%s)", err, out)
			}
			// Uninstall did its job...
			if pathExists(t, filepath.Join(root, filepath.FromSlash(managed))) {
				t.Errorf("managed %s still present after uninstall", managed)
			}
			// ...the same job whatever the sentinel holds...
			first := out
			if i := strings.IndexByte(first, '\n'); i >= 0 {
				first = first[:i]
			}
			key := fmt.Sprintf("legacy=%v force=%v", tc.legacy, tc.force)
			if seen, ok := removed[key]; ok && seen != first {
				t.Errorf("with a sentinel present uninstall reported %q; without one it reported %q", first, seen)
			} else if !ok {
				removed[key] = first
			}
			// ...and left the sentinel exactly as it was.
			if tc.body != "" {
				got, readErr := os.ReadFile(fx.sentinel)
				if readErr != nil || string(got) != tc.body {
					t.Errorf("the sentinel must be retained unmodified (err=%v, body=%q)", readErr, got)
				}
			}

			notes := pauseRetentionNotes(out)
			if tc.wantNote == nil {
				if len(notes) != 0 {
					t.Fatalf("want no pause retention note, got %q\n%s", notes, out)
				}
				if tc.body == "" && strings.Contains(out, "pause-new-work") {
					t.Errorf("no sentinel: the report should not mention pause-new-work, got:\n%s", out)
				}
				return
			}
			assertPauseRetentionNote(t, out, fx.sentinel, tc.wantNote)
		})
	}
}

// TestUninstall_PauseNoteKeepsOneLineOnAHostilePath: the path in the note is
// an address (here chosen through OPENCODE_STATE_ROOT), not sentinel text, but
// a path carrying a line break or an escape byte must not break the line
// either. Such a path is printed quoted and whole; a clean one is printed as
// it stands, doubled spaces included.
func TestUninstall_PauseNoteKeepsOneLineOnAHostilePath(t *testing.T) {
	cases := []struct {
		name   string
		dir    string // state root, inside the fixture
		quoted bool   // the note must carry the path Go-quoted
	}{
		{name: "clean path", dir: "override-state"},
		{name: "doubled space is an address", dir: "override  state"},
		{name: "line break", dir: "override\nstate", quoted: true},
		{name: "escape byte", dir: "override\x1b[31mstate", quoted: true},
	}
	for _, tc := range cases {
		for _, force := range []bool{false, true} {
			t.Run(fmt.Sprintf("%s/force=%v", tc.name, force), func(t *testing.T) {
				root := t.TempDir()
				seamInstallInto(t, root)
				fx := uninstallPauseFixture(t, root)
				override := filepath.Join(root, tc.dir)
				fx.withOverride(t, override)
				fx.sentinel = filepath.Join(override, pauseSentinelFilename)
				fx.writeSentinel(t, pauseEngagedBody)
				want := fx.sentinel
				if tc.quoted {
					want = strconv.Quote(fx.sentinel)
				}

				out, err := uninstallOut(t, root, force)
				if err != nil {
					t.Fatalf("uninstall: %v (out:\n%s)", err, out)
				}
				assertPauseRetentionNote(t, out, want, []string{"pause-new-work is engaged"})
				if !pathExists(t, fx.sentinel) {
					t.Errorf("the sentinel must be retained")
				}
			})
		}
	}
}

// TestUninstall_PauseSentinelUnreadableAndUnderOverride covers the two
// sentinel shapes the default note does not: one that cannot be read (the
// note says so and still names how to clear it) and one that lives under
// OPENCODE_STATE_ROOT (the note names that path). Both are retained.
func TestUninstall_PauseSentinelUnreadableAndUnderOverride(t *testing.T) {
	t.Run("unreadable", func(t *testing.T) {
		root := t.TempDir()
		seamInstallInto(t, root)
		fx := uninstallPauseFixture(t, root)
		fx.assertOwns(t, fx.sentinel)
		if err := os.Mkdir(fx.sentinel, 0o755); err != nil {
			t.Fatal(err)
		}
		out, err := uninstallOut(t, root, false)
		if err != nil {
			t.Fatalf("uninstall: %v (out:\n%s)", err, out)
		}
		assertPauseRetentionNote(t, out, fx.sentinel, []string{"could not be read cleanly", "is a directory"})
		if !pathExists(t, fx.sentinel) {
			t.Errorf("the unreadable sentinel must be retained")
		}
	})
	t.Run("under the override", func(t *testing.T) {
		root := t.TempDir()
		seamInstallInto(t, root)
		fx := uninstallPauseFixture(t, root)
		override := filepath.Join(root, "override-state")
		fx.withOverride(t, override)
		sentinel := filepath.Join(override, pauseSentinelFilename)
		if err := os.MkdirAll(override, 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(sentinel, []byte(pauseEngagedBody), 0o644); err != nil {
			t.Fatal(err)
		}
		out, err := uninstallOut(t, root, true)
		if err != nil {
			t.Fatalf("uninstall --force: %v (out:\n%s)", err, out)
		}
		assertPauseRetentionNote(t, out, sentinel, []string{"pause-new-work is engaged"})
		if got, readErr := os.ReadFile(sentinel); readErr != nil || string(got) != pauseEngagedBody {
			t.Errorf("the override sentinel must be retained unmodified (err=%v, body=%q)", readErr, got)
		}
	})
}

// pauseStatusEngagedIn reports whether `pause-new-work status`, run from the
// fixture, says engaged.
func pauseStatusEngagedIn(t *testing.T, fx pauseFixture) bool {
	t.Helper()
	engaged := false
	fx.inRepo(t, func() {
		engaged = strings.HasPrefix(statusOutput(t, fx), "sentinel: "+fx.sentinel+"\nstate:    engaged\n")
	})
	return engaged
}

// TestUninstall_PauseSurvivesReinstall proves what the note claims. The pause
// is still in effect after uninstall and after a re-install: the run-shape
// marker, which uninstall preserves, is what the pause verbs resolve the
// install by. The clear command the note names would remove exactly the
// retained sentinel, and once that file is gone status reports disengaged.
// The disengage verb itself is not run here; its writer is shown the target.
func TestUninstall_PauseSurvivesReinstall(t *testing.T) {
	root := t.TempDir()
	seamInstallInto(t, root)
	fx := uninstallPauseFixture(t, root)
	fx.writeSentinel(t, pauseEngagedBody)
	if out, err := uninstallOut(t, root, false); err != nil {
		t.Fatalf("uninstall: %v (out:\n%s)", err, out)
	}
	if !pauseStatusEngagedIn(t, fx) {
		t.Errorf("the pause must still be in effect after uninstall")
	}
	seamInstallInto(t, root)
	if !pauseStatusEngagedIn(t, fx) {
		t.Errorf("the pause must still be in effect after a re-install")
	}
	fx.inRepo(t, func() {
		if target := fx.guardWriter(t); target != fx.sentinel {
			t.Errorf("the disengage writer would remove %q, but the retained sentinel is %q", target, fx.sentinel)
		}
	})
	fx.reset(t)
	if pauseStatusEngagedIn(t, fx) {
		t.Errorf("status must report disengaged once the sentinel is gone")
	}
}

// ---- preflight -------------------------------------------------------------

func TestPreflight_Pass(t *testing.T) {
	root := t.TempDir()
	seedLegacyManifest(t, root)
	runWithCwd(t, root, func() {
		cmd, buf := newOutCmd()
		if err := runPreflight(cmd, []string{}); err != nil {
			t.Fatalf("preflight pass: want nil error, got %v (out=%q)", err, buf.String())
		}
		out := buf.String()
		if !strings.Contains(out, "result: PASS") {
			t.Errorf("preflight want 'result: PASS', got %q", out)
		}
	})
}

func TestPreflight_FailsOnMissingEvalJS(t *testing.T) {
	root := t.TempDir()
	seedLegacyManifest(t, root)
	os.Remove(filepath.Join(root, ".opencode/plugins/shell-guard/eval.js"))
	runWithCwd(t, root, func() {
		cmd, buf := newOutCmd()
		err := runPreflight(cmd, []string{})
		if err == nil {
			t.Fatalf("preflight with missing eval.js: want non-nil error, got nil")
		}
		if out := buf.String(); !strings.Contains(out, "eval.js") || !strings.Contains(out, "FAIL") {
			t.Errorf("preflight want eval.js FAIL, got %q", out)
		}
	})
}

func TestPreflight_FailsOnDrift(t *testing.T) {
	root := t.TempDir()
	seedLegacyManifest(t, root)
	corruptManaged(t, root, ".opencode/agents/planner.md")
	runWithCwd(t, root, func() {
		cmd, buf := newOutCmd()
		if err := runPreflight(cmd, []string{}); err == nil {
			t.Fatalf("preflight with drift: want non-nil error, got nil")
		}
		if out := buf.String(); !strings.Contains(out, "drift") || !strings.Contains(out, "FAIL") {
			t.Errorf("preflight want drift FAIL, got %q", out)
		}
	})
}

func TestPreflight_FailsOnMalformedManifest(t *testing.T) {
	root := t.TempDir()
	seedLegacyManifest(t, root)
	os.WriteFile(manifest.FilePath(root), []byte("{not json"), 0o644)
	runWithCwd(t, root, func() {
		cmd, buf := newOutCmd()
		if err := runPreflight(cmd, []string{}); err == nil {
			t.Fatalf("preflight with malformed manifest: want non-nil error, got nil")
		}
		if out := buf.String(); !strings.Contains(out, "manifest") || !strings.Contains(out, "FAIL") {
			t.Errorf("preflight want manifest FAIL, got %q", out)
		}
	})
}

// ---- doctor / update -------------------------------------------------------
//
// `doctor`/`update` are seam verbs (lineage authority + core corpus). Their
// coverage lives in seam_cli_test.go (seamInstallInto + HEALTHY/UNHEALTHY/
// reconcile/conflict). The render/upgrade verbs and their tests were retired
// with the legacy harness-root install path.
