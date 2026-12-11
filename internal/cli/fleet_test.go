package cli

// fleet_test.go — `vh-agent-harness fleet` (Handoff H3).
//
// Every fixture lives under t.TempDir() with the user-level config base
// pointed at a scratch XDG_CONFIG_HOME — switched by fleetIsolate BEFORE any
// helper compiles a roster — so no test reads or writes the operator's real
// ~/.config. fleetIsolate also guards the shared base the test binary
// points at otherwise: the roster and the allowlist resolvable there must be
// absent before the switch and still absent after the test. The tests drive
// the real rootCmd through executeCapture (the tree the binary dispatches)
// and MUST NOT use t.Parallel() (global command tree + writers are not
// parallel-safe).

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"testing"

	"github.com/spf13/cobra"

	"github.com/vhqtvn/vh-agent-harness/internal/eslink"
	"github.com/vhqtvn/vh-agent-harness/internal/lineage"
	"github.com/vhqtvn/vh-agent-harness/internal/originhash"
	"github.com/vhqtvn/vh-agent-harness/internal/ownership"
	"github.com/vhqtvn/vh-agent-harness/internal/resolver"
)

const (
	fleetCapsProfile = "profile: supervised\ncapabilities:\n  - core/review-roster\n"
	fleetRepoDecl    = `{ "reviewers": { "commit-reviewer-sec-audit": {} } }` + "\n"
	// The operator's ONE change (the pain fleet answers): a user-level model
	// declaration, before (A) and after (B) the edit.
	fleetUserDeclA = `{ "reviewers": { "commit-reviewer-a": { "model": "user/model-a" } } }` + "\n"
	fleetUserDeclB = `{ "reviewers": { "commit-reviewer-a": { "model": "user/model-b" } } }` + "\n"

	fleetAllowlistDisplay = "$XDG_CONFIG_HOME/" + resolver.UserHarnessConfigDir + "/" + resolver.UserFleetFileName
)

// fleetAllowlistPath is the allowlist location under a scratch XDG base.
func fleetAllowlistPath(xdg string) string {
	return filepath.Join(xdg, resolver.UserHarnessConfigDir, resolver.UserFleetFileName)
}

// fleetSharedConfigBase is the user-level roster and allowlist location the
// test binary points at BEFORE any fleet test switches the base to a scratch
// dir (TestMain's throwaway XDG_CONFIG_HOME — never the operator's real
// ~/.config, which is unreachable under the test binary). Captured once, at
// the first fleetIsolate call, which every roster-compiling fleet test makes
// before it changes the environment.
var fleetSharedConfigBase struct {
	once      sync.Once
	roster    string
	allowlist string
	err       error
}

// fleetIsolate switches this test's user-level config base to a scratch dir
// and returns it. Call it FIRST — before any helper that compiles a roster
// (adoptRoster, seamInstallInto, fleetHealthyRepo, newFleetFixture) — so the
// compiler never reads a roster from the shared base.
//
// The guard: the roster and the allowlist resolvable at the shared base must
// not exist before the switch (nothing an earlier test left there can leak
// into this fixture) and must still not exist when the test ends (this test
// never wrote into the shared base). A read of an absent file is harmless;
// the guard proves the file was absent on both sides of the test.
func fleetIsolate(t *testing.T) string {
	t.Helper()
	fleetSharedConfigBase.once.Do(func() {
		if fleetSharedConfigBase.roster, fleetSharedConfigBase.err = resolver.UserRosterPath(); fleetSharedConfigBase.err != nil {
			return
		}
		fleetSharedConfigBase.allowlist, fleetSharedConfigBase.err = resolver.UserConfigFilePath(resolver.UserFleetFileName)
	})
	guard := func(fail func(string, ...any), when string) {
		t.Helper()
		if fleetSharedConfigBase.err != nil {
			fail("%s: resolve the shared user config base: %v", when, fleetSharedConfigBase.err)
			return
		}
		for _, p := range []string{fleetSharedConfigBase.roster, fleetSharedConfigBase.allowlist} {
			if _, err := os.Lstat(p); err == nil {
				fail("%s: the shared user config base holds %s — a test that skipped isolation can read it", when, resolver.UserConfigDisplayPath(p))
			} else if !errors.Is(err, fs.ErrNotExist) {
				fail("%s: inspect %s: %v", when, resolver.UserConfigDisplayPath(p), err)
			}
		}
	}
	guard(t.Fatalf, "before isolation")
	xdg := isolateUserRoster(t)
	t.Cleanup(func() { guard(t.Errorf, "after the test") })
	if p, err := resolver.UserRosterPath(); err != nil || !strings.HasPrefix(p, xdg+string(filepath.Separator)) {
		t.Fatalf("the scratch config base must resolve under the scratch dir: %v %v", p, err)
	}
	return xdg
}

// fleetSha256 is the byte-identity sentinel of one file.
func fleetSha256(t *testing.T, p string) string {
	t.Helper()
	sum := sha256.Sum256(mustRead(t, p))
	return hex.EncodeToString(sum[:])
}

// fleetWriteAllowlist writes fleet.json into the scratch XDG base.
func fleetWriteAllowlist(t *testing.T, xdg, body string) string {
	t.Helper()
	p := fleetAllowlistPath(xdg)
	if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
		t.Fatalf("mkdir user config: %v", err)
	}
	if err := os.WriteFile(p, []byte(body), 0o644); err != nil {
		t.Fatalf("write allowlist: %v", err)
	}
	return p
}

// fleetAllowlistJSON builds a strict fleet.json document from ready-made
// entry objects, in order.
func fleetAllowlistJSON(entries ...string) string {
	var sb strings.Builder
	sb.WriteString("{\n  \"version\": 1,\n  \"repos\": [\n")
	for i, e := range entries {
		if i > 0 {
			sb.WriteString(",\n")
		}
		sb.WriteString("    " + e + "\n")
	}
	sb.WriteString("  ]\n}\n")
	return sb.String()
}

func fleetEntry(path string) string { return fmt.Sprintf(`{ "path": %q }`, path) }

// fleetTreeDigest digests EVERY entry under root — the whole tree, not only
// the harness directories, because an apply also seeds .local/config/
// agent-model selectors — walked without following a link.
func fleetTreeDigest(t *testing.T, root string) string {
	t.Helper()
	h := sha256.New()
	err := filepath.WalkDir(root, func(p string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		info, ierr := d.Info()
		if ierr != nil {
			return ierr
		}
		rel, rerr := filepath.Rel(root, p)
		if rerr != nil {
			return rerr
		}
		if !info.Mode().IsRegular() {
			fmt.Fprintf(h, "%s %s\n", filepath.ToSlash(rel), info.Mode())
			return nil
		}
		b, berr := os.ReadFile(p)
		if berr != nil {
			return berr
		}
		fmt.Fprintf(h, "%s %s %d %x\n", filepath.ToSlash(rel), info.Mode(), info.Size(), sha256.Sum256(b))
		return nil
	})
	if err != nil {
		t.Fatalf("walk %s: %v", root, err)
	}
	return hex.EncodeToString(h.Sum(nil))
}

// fleetRepoLine returns the REPO line of root in out, or "".
func fleetRepoLine(out, root string) string {
	for _, ln := range strings.Split(out, "\n") {
		if strings.HasPrefix(ln, "REPO  "+root+"  ") {
			return ln
		}
	}
	return ""
}

// fleetAssertSilentNonZero asserts the aggregate-non-success exit: a non-nil
// error that carries errSilent (the report was already printed).
func fleetAssertSilentNonZero(t *testing.T, err error, out string) {
	t.Helper()
	if err == nil {
		t.Fatalf("want a non-zero exit (refused/failed/incomplete repo); output:\n%s", out)
	}
	var silent errSilent
	if !errors.As(err, &silent) {
		t.Fatalf("the aggregate failure must exit silently; got %v", err)
	}
}

// fleetFixture is the brief's three-repo fixture plus one outsider:
//
//	A — healthy: core/review-roster in inherit mode + a repo-level declaration
//	B — installed, but a FOREIGN file sits at the leaf prompt path a declared
//	      seat would use (update refuses)
//	C — a missing directory
//	D — installed, OUTSIDE the allowlist (must never be touched)
type fleetFixture struct {
	xdg, a, b, c, d string
}

func newFleetFixture(t *testing.T) *fleetFixture {
	t.Helper()
	f := &fleetFixture{}
	f.xdg = fleetIsolate(t)
	writeUserRoster(t, f.xdg, fleetUserDeclA)

	f.a = t.TempDir()
	seamInstallInto(t, f.a)
	writeRepoRoster(t, f.a, fleetRepoDecl)
	adoptRoster(t, f.a, "", "review_roster:\n  mode: inherit\n")

	f.b = t.TempDir()
	seamInstallInto(t, f.b)
	writeProfile(t, f.b, fleetCapsProfile)
	plantForeignLeafPrompt(t, f.b)
	writeRepoRoster(t, f.b, fleetRepoDecl)

	f.c = filepath.Join(t.TempDir(), "missing-repo-c")

	f.d = t.TempDir()
	seamInstallInto(t, f.d)
	return f
}

// installAllowlist writes [A (noted), B, C] into the scratch XDG base.
func (f *fleetFixture) installAllowlist(t *testing.T) {
	t.Helper()
	fleetWriteAllowlist(t, f.xdg, fleetAllowlistJSON(
		fmt.Sprintf(`{ "path": %q, "note": "api service" }`, f.a),
		fleetEntry(f.b),
		fleetEntry(f.c),
	))
}

// fleetHealthyRepo is a plain healthy roster repository, compiled under the
// caller's scratch config base (xdg, from fleetIsolate / newFleetFixture) so
// the install never reads a roster from any other base.
func fleetHealthyRepo(t *testing.T, xdg string) string {
	t.Helper()
	t.Setenv("XDG_CONFIG_HOME", xdg)
	root := t.TempDir()
	adoptRoster(t, root, "", "review_roster:\n  mode: inherit\n")
	return root
}

// --- the allowlist ---------------------------------------------------------------

// TestFleet_AllowlistAbsent: exit 1, the masked expected path and the
// template on stdout, and nothing created.
func TestFleet_AllowlistAbsent_PrintsTemplateAndMaskedPath(t *testing.T) {
	for _, verb := range []string{fleetVerbList, fleetVerbPreview, fleetVerbApply} {
		t.Run(verb, func(t *testing.T) {
			xdg := fleetIsolate(t)
			out, err := executeCapture(t, []string{"fleet", verb})
			fleetAssertSilentNonZero(t, err, out)
			for _, want := range []string{fleetAllowlistTemplate, "no allowlist found at " + fleetAllowlistDisplay} {
				if !strings.Contains(out, want) {
					t.Errorf("output must carry %q:\n%s", want, out)
				}
			}
			if strings.Contains(out, xdg) {
				t.Errorf("the raw config base leaked into the output: %q\n%s", xdg, out)
			}
			if _, serr := os.Lstat(fleetAllowlistPath(xdg)); serr == nil {
				t.Errorf("fleet must never create the allowlist")
			} else if !errors.Is(serr, fs.ErrNotExist) {
				t.Fatalf("lstat allowlist: %v", serr)
			}
			for _, want := range []string{`"version": 1`, `"repos"`, `"enabled": false`} {
				if !strings.Contains(out, want) {
					t.Errorf("the printed template must carry %q", want)
				}
			}
		})
	}

	t.Run("home fallback is masked as ~/.config", func(t *testing.T) {
		home := t.TempDir()
		t.Setenv("XDG_CONFIG_HOME", "")
		t.Setenv("HOME", home)
		out, err := executeCapture(t, []string{"fleet", "list"})
		fleetAssertSilentNonZero(t, err, out)
		if !strings.Contains(out, "no allowlist found at ~/.config/"+resolver.UserHarnessConfigDir+"/"+resolver.UserFleetFileName) {
			t.Errorf("the HOME-based location must be masked as ~/.config:\n%s", out)
		}
		if strings.Contains(out, home) {
			t.Errorf("the raw home directory leaked: %q\n%s", home, out)
		}
		if _, serr := os.Lstat(filepath.Join(home, ".config", resolver.UserHarnessConfigDir, resolver.UserFleetFileName)); serr == nil {
			t.Errorf("fleet must never create the allowlist")
		}
	})
}

// TestFleet_AllowlistValidation_RefusesMalformed pins strict JSON: every
// malformed document is refused BEFORE any repository is touched.
func TestFleet_AllowlistValidation_RefusesMalformed(t *testing.T) {
	f := newFleetFixture(t)
	cases := map[string]struct{ body, want string }{
		"unknown top-level field":  {`{"version":1,"repos":[],"extra":true}`, `unknown field "extra"`},
		"unknown entry field":      {`{"version":1,"repos":[{"path":"/x","bogus":1}]}`, `unknown field "bogus"`},
		"top-level null":           {`null`, "must be a JSON object"},
		"top-level array":          {`[]`, "must be a JSON object"},
		"empty file":               {"", "the file is empty"},
		"repos null":               {`{"version":1,"repos":null}`, `"repos" must be an array`},
		"repos missing":            {`{"version":1}`, `"repos" is required`},
		"repos object":             {`{"version":1,"repos":{"path":"/x"}}`, `"repos" must be an array`},
		"entry null":               {`{"version":1,"repos":[null]}`, `repos[0] must be an object`},
		"entry string":             {`{"version":1,"repos":["/x"]}`, `repos[0] must be an object`},
		"path missing":             {`{"version":1,"repos":[{"note":"x"}]}`, `repos[0]: "path" is required`},
		"path null":                {`{"version":1,"repos":[{"path":null}]}`, "must be a string, not null"},
		"path number":              {`{"version":1,"repos":[{"path":42}]}`, "must be a string"},
		"path blank":               {`{"version":1,"repos":[{"path":"   "}]}`, "must not be empty"},
		"enabled null":             {`{"version":1,"repos":[{"path":"/x","enabled":null}]}`, `"enabled" must be true or false`},
		"enabled string":           {`{"version":1,"repos":[{"path":"/x","enabled":"no"}]}`, `"enabled" must be true or false`},
		"note null":                {`{"version":1,"repos":[{"path":"/x","note":null}]}`, "must be a string, not null"},
		"note number":              {`{"version":1,"repos":[{"path":"/x","note":3}]}`, "must be a string"},
		"version missing":          {`{"repos":[]}`, `"version" is required`},
		"version 2":                {`{"version":2,"repos":[]}`, `"version" must be 1`},
		"version string":           {`{"version":"1","repos":[]}`, `"version" must be 1`},
		"version null":             {`{"version":null,"repos":[]}`, `"version" must be 1`},
		"trailing document":        {`{"version":1,"repos":[]} {"version":1,"repos":[]}`, "unexpected trailing data"},
		"trailing garbage":         {`{"version":1,"repos":[]} x`, "unexpected trailing data"},
		"duplicate resolved paths": {fleetAllowlistJSON(fleetEntry(f.a), fleetEntry(f.a+string(filepath.Separator)+".")), "resolves to the same path"},
		"tilde user":               {`{"version":1,"repos":[{"path":"~otheruser/repo"}]}`, "only ~/ is supported"},
	}
	for name, c := range cases {
		t.Run(name, func(t *testing.T) {
			fleetWriteAllowlist(t, f.xdg, c.body)
			before := map[string]string{f.a: fleetTreeDigest(t, f.a), f.b: fleetTreeDigest(t, f.b), f.d: fleetTreeDigest(t, f.d)}
			for _, verb := range []string{fleetVerbList, fleetVerbPreview, fleetVerbApply} {
				out, err := executeCapture(t, []string{"fleet", verb})
				if err == nil {
					t.Fatalf("%s: a malformed allowlist must be refused\n%s", verb, out)
				}
				var silent errSilent
				if errors.As(err, &silent) {
					t.Fatalf("%s: a malformed allowlist is a validation ERROR, not a silent aggregate exit:\n%s", verb, out)
				}
				if !strings.Contains(out, c.want) {
					t.Errorf("%s: the error must state %q; got:\n%s", verb, c.want, out)
				}
				if strings.Contains(out, "REPO  ") {
					t.Errorf("%s: no repository line may be printed before validation passes:\n%s", verb, out)
				}
				if got := fleetAllowlistDisplay; !strings.Contains(out, got) {
					t.Errorf("%s: the error must name the allowlist by its masked path %q:\n%s", verb, got, out)
				}
			}
			for root, want := range before {
				if got := fleetTreeDigest(t, root); got != want {
					t.Errorf("%s was touched by a refused run", root)
				}
			}
		})
	}
}

// TestFleet_Allowlist_NonRegularEntries pins the inspect-first rule on the
// allowlist itself: a directory, a named pipe, or a socket is refused without
// being opened; a symbolic link is followed only when its target is a
// regular file (dotfiles managers), never a directory, a dangling target, or
// a cycle.
func TestFleet_Allowlist_NonRegularEntries(t *testing.T) {
	f := newFleetFixture(t)
	p := fleetAllowlistPath(f.xdg)
	mkdir := func() {
		t.Helper()
		if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
			t.Fatalf("mkdir user config: %v", err)
		}
		// Each subtest plants its own entry at the allowlist path.
		if err := os.Remove(p); err != nil && !errors.Is(err, fs.ErrNotExist) {
			t.Fatalf("clear the allowlist path: %v", err)
		}
	}
	link := func(target string) {
		t.Helper()
		mkdir()
		if err := os.Symlink(target, p); err != nil {
			t.Skipf("symlinks unsupported here: %v", err)
		}
	}

	t.Run("directory", func(t *testing.T) {
		mkdir()
		if err := os.MkdirAll(p, 0o755); err != nil {
			t.Fatalf("mkdir: %v", err)
		}
		out, err := executeCapture(t, []string{"fleet", "list"})
		if err == nil || !strings.Contains(out, "is a directory, not a regular file") {
			t.Fatalf("a directory at the allowlist path must be refused:\n%v\n%s", err, out)
		}
	})

	t.Run("named pipe", func(t *testing.T) {
		mkdir()
		mkfifo(t, p)
		var loaded *fleetAllowlist
		var rerr error
		bounded(t, "loadFleetAllowlist over a named pipe at the allowlist path", func() { loaded, rerr = loadFleetAllowlist() })
		if rerr == nil || (loaded != nil && loaded.Repos != nil) || !strings.Contains(rerr.Error(), "a named pipe, not a regular file") {
			t.Fatalf("a named pipe at the allowlist path must be refused without being opened: %+v %v", loaded, rerr)
		}
		var out string
		var err error
		bounded(t, "fleet list over a named pipe at the allowlist path", func() { out, err = executeCapture(t, []string{"fleet", "list"}) })
		if err == nil || !strings.Contains(out, "a named pipe, not a regular file") {
			t.Fatalf("fleet list must refuse promptly:\n%v\n%s", err, out)
		}
	})

	t.Run("symlink to a directory", func(t *testing.T) {
		link(t.TempDir())
		out, err := executeCapture(t, []string{"fleet", "list"})
		if err == nil || !strings.Contains(out, "is a directory, not a regular file") {
			t.Fatalf("a symlink to a directory must be refused:\n%v\n%s", err, out)
		}
	})

	t.Run("dangling symlink", func(t *testing.T) {
		link(filepath.Join(t.TempDir(), "nowhere.json"))
		out, err := executeCapture(t, []string{"fleet", "list"})
		if err == nil || !strings.Contains(out, "symbolic link but its target does not exist") {
			t.Fatalf("a dangling symlink must be refused:\n%v\n%s", err, out)
		}
	})

	t.Run("symlink cycle", func(t *testing.T) {
		other := p + ".other"
		mkdir()
		if err := os.Symlink(other, p); err != nil {
			t.Skipf("symlinks unsupported here: %v", err)
		}
		if err := os.Symlink(p, other); err != nil {
			t.Fatalf("symlink: %v", err)
		}
		out, err := executeCapture(t, []string{"fleet", "list"})
		if err == nil || !strings.Contains(out, "symbolic link but it loops") {
			t.Fatalf("a symlink cycle must be refused:\n%v\n%s", err, out)
		}
	})

	t.Run("symlink to a regular file is accepted", func(t *testing.T) {
		real := filepath.Join(t.TempDir(), "fleet-real.json")
		if err := os.WriteFile(real, []byte(fleetAllowlistJSON(fleetEntry(f.a), fleetEntry(f.b), fleetEntry(f.c))), 0o644); err != nil {
			t.Fatalf("write real allowlist: %v", err)
		}
		link(real)
		out, err := executeCapture(t, []string{"fleet", "list"})
		fleetAssertSilentNonZero(t, err, out) // C is missing: non-zero, but the allowlist was READ
		if fleetRepoLine(out, f.a) == "" || fleetRepoLine(out, f.c) == "" {
			t.Fatalf("a symlink to a regular file must be followed:\n%s", out)
		}
	})
}

// TestFleet_PathResolution pins the resolution rules: ~/ via os.UserHomeDir,
// absolute as given, relative against the allowlist file's directory, and
// NO interpolation of $VAR or globs.
func TestFleet_PathResolution(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	xdg := t.TempDir()
	t.Setenv("XDG_CONFIG_HOME", xdg)
	abs := t.TempDir()
	sep := string(filepath.Separator)
	fleetWriteAllowlist(t, xdg, `{"version":1,"repos":[
		{"path": "`+abs+sep+`sub`+sep+`..`+sep+`"},
		{"path": "~/repo-b"},
		{"path": "~"},
		{"path": "sibling-repo"},
		{"path": "$HOME/repo-c"},
		{"path": "*.glob"},
		{"path": "  `+abs+sep+`trimmed  "}
	]}`)

	a, err := loadFleetAllowlist()
	if err != nil {
		t.Fatalf("loadFleetAllowlist: %v", err)
	}
	if a.Display != fleetAllowlistDisplay {
		t.Fatalf("display = %q, want %q", a.Display, fleetAllowlistDisplay)
	}
	want := []string{
		abs,
		filepath.Join(home, "repo-b"),
		home,
		filepath.Join(xdg, resolver.UserHarnessConfigDir, "sibling-repo"),
		filepath.Join(xdg, resolver.UserHarnessConfigDir, "$HOME", "repo-c"),
		filepath.Join(xdg, resolver.UserHarnessConfigDir, "*.glob"),
		filepath.Join(abs, "trimmed"),
	}
	if len(a.Repos) != len(want) {
		t.Fatalf("entries = %d, want %d", len(a.Repos), len(want))
	}
	for i := range want {
		if a.Repos[i].Resolved != want[i] {
			t.Errorf("repos[%d] (%q) resolved to %q, want %q", i, a.Repos[i].Path, a.Repos[i].Resolved, want[i])
		}
	}
	if a.Repos[6].Path != abs+sep+"trimmed" {
		t.Errorf("the raw path must be trimmed: %q", a.Repos[6].Path)
	}

	// --only selects by the raw allowlist path, by its allowlist-resolved
	// form, or by its cwd-absolute form; an unmatched value is an error.
	selected, err := a.selectOnly([]string{"~/repo-b", abs + sep + "sub" + sep + ".." + sep, "sibling-repo"})
	if err != nil {
		t.Fatalf("selectOnly: %v", err)
	}
	if got := fmt.Sprint(selected); got != "[0 1 3]" {
		t.Fatalf("selectOnly = %s, want [0 1 3]", got)
	}
	runWithCwd(t, home, func() {
		selected, err = a.selectOnly([]string{"repo-b"})
	})
	if err != nil || len(selected) != 1 || selected[0] != 1 {
		t.Fatalf("a cwd-relative --only value must match by its absolute form: %v %v", selected, err)
	}
	if _, err := a.selectOnly([]string{"/nowhere/in/the/allowlist"}); err == nil || !strings.Contains(err.Error(), "matches no entry") {
		t.Fatalf("an unmatched --only value must be an error: %v", err)
	}
	if all, err := a.selectOnly(nil); err != nil || len(all) != len(want) {
		t.Fatalf("no --only selects every entry: %v %v", all, err)
	}

	t.Run("a ~user home is refused", func(t *testing.T) {
		fleetWriteAllowlist(t, xdg, `{"version":1,"repos":[{"path":"~otheruser/repo"}]}`)
		if _, err := loadFleetAllowlist(); err == nil || !strings.Contains(err.Error(), "only ~/ is supported") {
			t.Fatalf("~otheruser must be refused: %v", err)
		}
	})

	t.Run("duplicate resolved paths are refused", func(t *testing.T) {
		fleetWriteAllowlist(t, xdg, fleetAllowlistJSON(fleetEntry(abs), fleetEntry(abs+sep+"sub"+sep+".."+sep)))
		_, err := loadFleetAllowlist()
		if err == nil || !strings.Contains(err.Error(), "resolves to the same path") {
			t.Fatalf("two spellings of one path must be refused: %v", err)
		}
		var silent errSilent
		if errors.As(err, &silent) {
			t.Fatalf("a validation error must not be silent")
		}
	})
}

// --- the verbs ------------------------------------------------------------------

// TestFleet_List: every repo reported, exit non-zero because of C, nothing
// touched (list never renders and never writes).
func TestFleet_List_ReportsEveryRepoAndFailsOnTheMissingOne(t *testing.T) {
	f := newFleetFixture(t)
	f.installAllowlist(t)
	before := map[string]string{f.a: fleetTreeDigest(t, f.a), f.b: fleetTreeDigest(t, f.b), f.d: fleetTreeDigest(t, f.d)}

	out, err := executeCapture(t, []string{"fleet", "list"})
	fleetAssertSilentNonZero(t, err, out)

	aLine := fleetRepoLine(out, f.a)
	for _, want := range []string{"state=enabled", "compat=ok", "roster_cap=yes", "roster_mode=inherit", "version=harness/"} {
		if !strings.Contains(aLine, want) {
			t.Errorf("repo A line must carry %q: %q", want, aLine)
		}
	}
	if !strings.Contains(out, "  note: api service\n") {
		t.Errorf("the note must be printed:\n%s", out)
	}
	bLine := fleetRepoLine(out, f.b)
	if !strings.Contains(bLine, "compat=ok") || !strings.Contains(bLine, "roster_mode=unset") {
		t.Errorf("repo B is installed and valid (the foreign file is a render-time refusal, not a list defect): %q", bLine)
	}
	cLine := fleetRepoLine(out, f.c)
	if !strings.Contains(cLine, "compat=missing") || !strings.Contains(cLine, "roster_cap=-") {
		t.Errorf("repo C line must report compat=missing: %q", cLine)
	}
	if !strings.Contains(out, "  reason: the directory does not exist\n") {
		t.Errorf("repo C must carry its reason:\n%s", out)
	}
	if fleetRepoLine(out, f.d) != "" {
		t.Errorf("repo D is outside the allowlist and must not be reported:\n%s", out)
	}
	if !strings.Contains(out, "fleet list summary: total=3 ok=2 incompatible=1 skipped=0\n") {
		t.Errorf("summary line:\n%s", out)
	}
	for root, want := range before {
		if got := fleetTreeDigest(t, root); got != want {
			t.Errorf("%s was touched by fleet list (read-only)", root)
		}
	}
}

// TestFleet_Preview_ZeroWrites: the in-process dry-run writes nothing
// anywhere; a refusing repo surfaces the refusal with its remedy; the missing
// repo fails; the outsider is never touched; the exit is non-zero.
func TestFleet_Preview_ZeroWrites(t *testing.T) {
	f := newFleetFixture(t)
	f.installAllowlist(t)
	// The operator's edit is already in place; preview must not consume it
	// into any tree.
	writeUserRoster(t, f.xdg, fleetUserDeclB)
	before := map[string]string{f.a: fleetTreeDigest(t, f.a), f.b: fleetTreeDigest(t, f.b), f.d: fleetTreeDigest(t, f.d)}

	out, err := executeCapture(t, []string{"fleet", "preview"})
	fleetAssertSilentNonZero(t, err, out)

	aLine := fleetRepoLine(out, f.a)
	if !strings.Contains(aLine, "status=would-change") || !strings.Contains(aLine, "restart=likely") {
		t.Errorf("repo A preview must report would-change and restart=likely: %q", aLine)
	}
	if !strings.Contains(aLine, `outcomes="`) || strings.Contains(aLine, `outcomes=""`) {
		t.Errorf("repo A preview must summarize the dry-run outcomes: %q", aLine)
	}
	bLine := fleetRepoLine(out, f.b)
	if !strings.Contains(bLine, "status=refused") {
		t.Errorf("repo B must be refused: %q", bLine)
	}
	for _, want := range []string{resolver.LeafPromptRelPath, "not generated by the harness", "Remove or move the file aside by hand"} {
		if !strings.Contains(out, want) {
			t.Errorf("the refusal must carry the update path's message and remedy %q:\n%s", want, out)
		}
	}
	cLine := fleetRepoLine(out, f.c)
	if !strings.Contains(cLine, "status=failed") || !strings.Contains(out, "reason: missing: the directory does not exist") {
		t.Errorf("repo C must fail with its reason: %q\n%s", cLine, out)
	}
	if !strings.Contains(out, "fleet preview summary: total=3 would-change=1 unchanged=0 skipped=0 refused=1 failed=1 incomplete=0\n") {
		t.Errorf("summary line:\n%s", out)
	}
	if strings.Contains(out, fleetRestartGuidance) {
		t.Errorf("restart guidance belongs to apply only:\n%s", out)
	}
	// The header names each repo before its update work.
	for _, root := range []string{f.a, f.b} {
		if !strings.Contains(out, "fleet: === "+root+" [preview] ===\n") {
			t.Errorf("the header line for %s must precede its work:\n%s", root, out)
		}
	}
	for root, want := range before {
		if got := fleetTreeDigest(t, root); got != want {
			t.Errorf("fleet preview wrote into %s", root)
		}
	}
	entries, _ := os.ReadDir(f.xdg)
	var names []string
	for _, e := range entries {
		names = append(names, e.Name())
	}
	if len(names) != 1 { // only vh-agent-harness/
		t.Errorf("preview must not write beside the allowlist: %v", names)
	}
}

// TestFleet_Apply: THE operator goal — one user-level edit propagated with
// one command, compiled into A's roster and opencode.jsonc, while the
// repo-level declaration stays byte-identical; the refusing repo is left
// byte-identical; the missing repo fails; the outsider is untouched; the run
// exits non-zero.
func TestFleet_Apply_PropagatesTheUserLevelEditAndPreservesRefusals(t *testing.T) {
	f := newFleetFixture(t)
	f.installAllowlist(t)
	writeUserRoster(t, f.xdg, fleetUserDeclB)
	repoDeclPath := filepath.Join(f.a, filepath.FromSlash(resolver.RepoRosterDeclRelPath))
	repoDeclBefore, err := os.ReadFile(repoDeclPath)
	if err != nil {
		t.Fatalf("read repo declaration: %v", err)
	}
	bBefore := fleetTreeDigest(t, f.b)
	dBefore := fleetTreeDigest(t, f.d)
	userRosterPath := filepath.Join(f.xdg, resolver.UserHarnessConfigDir, resolver.UserRosterFileName)
	userRosterBefore, _ := os.ReadFile(userRosterPath)

	out, err := executeCapture(t, []string{"fleet", "apply"})
	fleetAssertSilentNonZero(t, err, out)

	// A — updated: the user-level model reached opencode.jsonc AND the
	// compiled roster, attributed to the user layer.
	aLine := fleetRepoLine(out, f.a)
	if !strings.Contains(aLine, "status=updated") || !strings.Contains(aLine, "restart=required") {
		t.Errorf("repo A must be updated with a required restart: %q", aLine)
	}
	if got := string(mustBlock(t, readAgentBlocks(t, f.a), "commit-reviewer-a").Model); got != `"user/model-b"` {
		t.Errorf("the user-level edit must be compiled into opencode.jsonc; model = %s", got)
	}
	seat := rosterSeat(t, readRosterArtifact(t, f.a), "commit-reviewer-a")
	if seat.Model.Binding != "literal" || seat.Model.Value != "user/model-b" || seat.Sources["model"] != resolver.SourceUser {
		t.Errorf("the compiled roster must carry the user-level edit, attributed to the user layer: %+v", seat)
	}
	guidance := ""
	for _, ln := range strings.Split(out, "\n") {
		if strings.HasPrefix(ln, "  - "+f.a+"  (") {
			guidance = ln
		}
	}
	if guidance == "" {
		t.Fatalf("repo A must be listed in the restart guidance:\n%s", out)
	}
	for _, want := range []string{fleetOpencodeConfig, resolver.RosterArtifactRelPath} {
		if !strings.Contains(guidance, want) {
			t.Errorf("the restart guidance must name the changed trigger %q: %q", want, guidance)
		}
	}
	// The repo-level declaration and the user-level file are operator-owned:
	// byte-identical.
	if got, _ := os.ReadFile(repoDeclPath); string(got) != string(repoDeclBefore) {
		t.Errorf("the repo-level declaration must never be written")
	}
	if got, _ := os.ReadFile(userRosterPath); string(got) != string(userRosterBefore) {
		t.Errorf("the user-level declaration must never be written")
	}

	// B — refused, byte-identical.
	bLine := fleetRepoLine(out, f.b)
	if !strings.Contains(bLine, "status=refused") || !strings.Contains(out, "Remove or move the file aside by hand") {
		t.Errorf("repo B must be refused with the remedy: %q\n%s", bLine, out)
	}
	if got := fleetTreeDigest(t, f.b); got != bBefore {
		t.Errorf("a refusing repo must be left byte-identical")
	}

	// C — failed.
	if cLine := fleetRepoLine(out, f.c); !strings.Contains(cLine, "status=failed") {
		t.Errorf("repo C must fail: %q", cLine)
	}

	// D — untouched.
	if got := fleetTreeDigest(t, f.d); got != dBefore {
		t.Errorf("a path outside the allowlist was touched")
	}

	if !strings.Contains(out, "fleet apply summary: total=3 updated=1 unchanged=0 skipped=0 refused=1 failed=1 incomplete=0\n") {
		t.Errorf("summary line:\n%s", out)
	}
	if idxA, idxB := strings.Index(out, "REPO  "+f.a), strings.Index(out, "REPO  "+f.b); idxA > idxB {
		t.Errorf("repositories must be processed in allowlist order (A before B):\n%s", out)
	}
	if strings.Contains(out, "No changes made.") || strings.Contains(out, "Proceed with update?") {
		t.Errorf("fleet apply must never prompt:\n%s", out)
	}
}

// TestFleet_Rerun_IsIdempotent: a second apply on an already-up-to-date repo
// reports unchanged / restart=no and exits 0.
func TestFleet_Rerun_IsIdempotent(t *testing.T) {
	f := newFleetFixture(t)
	fleetWriteAllowlist(t, f.xdg, fleetAllowlistJSON(fmt.Sprintf(`{ "path": %q, "note": "api service" }`, f.a)))
	if _, err := executeCapture(t, []string{"fleet", "apply"}); err != nil {
		t.Fatalf("first apply: %v", err)
	}
	before := fleetTreeDigest(t, f.a)

	out, err := executeCapture(t, []string{"fleet", "apply"})
	if err != nil {
		t.Fatalf("rerun must exit 0: %v\n%s", err, out)
	}
	aLine := fleetRepoLine(out, f.a)
	if !strings.Contains(aLine, "status=unchanged") || !strings.Contains(aLine, "restart=no") {
		t.Errorf("a clean rerun must report unchanged / restart=no: %q", aLine)
	}
	if !strings.Contains(out, "fleet apply summary: total=1 updated=0 unchanged=1 skipped=0 refused=0 failed=0 incomplete=0\n") {
		t.Errorf("summary line:\n%s", out)
	}
	if strings.Contains(out, fleetRestartGuidance) {
		t.Errorf("no restart is needed after a byte-identical rerun:\n%s", out)
	}
	if got := fleetTreeDigest(t, f.a); got != before {
		t.Errorf("a clean rerun must leave the tree byte-identical")
	}

	// --only by the raw path keeps the rerun scoped to A. The PREVIEW still
	// says would-change: the profile is never byte-identical to the platform
	// default, so the armed merge is a standing write action even when its
	// bytes equal the live file — only apply decides by bytes (unchanged).
	// No OpenCode input would change, so the preview promises no restart.
	out, err = executeCapture(t, []string{"fleet", "preview", "--only", f.a})
	if err != nil {
		t.Fatalf("preview --only A: %v\n%s", err, out)
	}
	if !strings.Contains(out, "fleet preview summary: total=1 would-change=1 unchanged=0 skipped=0 refused=0 failed=0 incomplete=0\n") {
		t.Errorf("preview --only A must be scoped to A and count one would-change:\n%s", out)
	}
	aLine = fleetRepoLine(out, f.a)
	for _, want := range []string{"status=would-change", "restart=no", "1 armed-merged"} {
		if !strings.Contains(aLine, want) {
			t.Errorf("preview --only A on an up-to-date repo must carry %q (no restart, the standing armed merge):\n%s", want, out)
		}
	}
}

// TestFleet_OnlyOutsideAllowlist_FailsBeforeAnyRepo: the fence.
func TestFleet_OnlyOutsideAllowlist_FailsBeforeAnyRepo(t *testing.T) {
	f := newFleetFixture(t)
	f.installAllowlist(t)
	before := map[string]string{f.a: fleetTreeDigest(t, f.a), f.b: fleetTreeDigest(t, f.b), f.d: fleetTreeDigest(t, f.d)}
	for _, verb := range []string{fleetVerbList, fleetVerbPreview, fleetVerbApply} {
		out, err := executeCapture(t, []string{"fleet", verb, "--only", f.d})
		if err == nil {
			t.Fatalf("%s --only <outside>: want an error", verb)
		}
		var silent errSilent
		if errors.As(err, &silent) {
			t.Fatalf("%s --only <outside>: a usage error must not be silent", verb)
		}
		for _, want := range []string{"matches no entry", "nothing was touched"} {
			if !strings.Contains(out, want) {
				t.Errorf("%s: the error must state %q:\n%s", verb, want, out)
			}
		}
		if strings.Contains(out, "REPO  ") {
			t.Errorf("%s: no repository may be processed:\n%s", verb, out)
		}
		for root, want := range before {
			if got := fleetTreeDigest(t, root); got != want {
				t.Errorf("%s: %s was touched", verb, root)
			}
		}
	}
	// A relative spelling of the outsider is refused too.
	runWithCwd(t, filepath.Dir(f.d), func() {
		out, err := executeCapture(t, []string{"fleet", "apply", "--only", filepath.Base(f.d)})
		if err == nil || !strings.Contains(out, "matches no entry") {
			t.Errorf("a cwd-relative outsider must be refused:\n%v\n%s", err, out)
		}
	})
}

// TestFleet_FailFast: the loop stops at the first refused/failed repo and the
// healthy one behind it is untouched; keep-going (the default) continues.
func TestFleet_FailFast(t *testing.T) {
	type stop struct {
		name  string
		first string
		want  string
	}
	for _, s := range []stop{{"missing", "missing", fleetStatusFailed}, {"refusing", "refusing", fleetStatusRefused}} {
		t.Run(s.first+" first", func(t *testing.T) {
			f := newFleetFixture(t)
			stopper := f.c
			if s.first == "refusing" {
				stopper = f.b
			}
			fleetWriteAllowlist(t, f.xdg, fleetAllowlistJSON(fleetEntry(stopper), fleetEntry(f.a)))
			aBefore := fleetTreeDigest(t, f.a)
			for _, verb := range []string{fleetVerbPreview, fleetVerbApply} {
				out, err := executeCapture(t, []string{"fleet", verb, "--fail-fast"})
				fleetAssertSilentNonZero(t, err, out)
				if fleetRepoLine(out, stopper) == "" {
					t.Fatalf("%s: the stopping repo must be reported:\n%s", verb, out)
				}
				if fleetRepoLine(out, f.a) != "" {
					t.Errorf("%s: --fail-fast must stop before the healthy repo:\n%s", verb, out)
				}
				if got := fleetTreeDigest(t, f.a); got != aBefore {
					t.Errorf("%s: the healthy repo behind the stop must be untouched", verb)
				}
				if !strings.Contains(out, "stopped at the first refused, failed, or incomplete repository (--fail-fast); 1 of 2 selected repos not processed.\n") {
					t.Errorf("%s: the early stop must be stated:\n%s", verb, out)
				}
				if !strings.Contains(out, " "+s.want+"=1 ") {
					t.Errorf("%s: the summary must count the stop as %s=1:\n%s", verb, s.want, out)
				}

				// The default (keep-going) continues past the stop.
				out, err = executeCapture(t, []string{"fleet", verb})
				fleetAssertSilentNonZero(t, err, out)
				if fleetRepoLine(out, f.a) == "" {
					t.Errorf("%s: keep-going (the default) must continue past the stop:\n%s", verb, out)
				}
				aBefore = fleetTreeDigest(t, f.a)
			}
		})
	}
}

// TestFleet_MutuallyExclusiveFlags: --keep-going and --fail-fast together.
func TestFleet_MutuallyExclusiveFlags(t *testing.T) {
	f := newFleetFixture(t)
	f.installAllowlist(t)
	before := fleetTreeDigest(t, f.a)
	for _, verb := range []string{fleetVerbPreview, fleetVerbApply} {
		out, err := executeCapture(t, []string{"fleet", verb, "--keep-going", "--fail-fast"})
		if err == nil || !strings.Contains(out, "mutually exclusive") {
			t.Fatalf("%s: --keep-going + --fail-fast must be a usage error:\n%v\n%s", verb, err, out)
		}
		if strings.Contains(out, "REPO  ") {
			t.Errorf("%s: nothing may run on a usage error:\n%s", verb, out)
		}
		if _, err := executeCapture(t, []string{"fleet", verb, "--only", ""}); err == nil {
			t.Errorf("%s: an empty --only must be a usage error", verb)
		}
	}
	if got := fleetTreeDigest(t, f.a); got != before {
		t.Errorf("a usage error must touch nothing")
	}
	// list carries neither loop flag.
	for _, flag := range []string{"--keep-going", "--fail-fast"} {
		out, err := executeCapture(t, []string{"fleet", "list", flag, "x"})
		if err == nil || !strings.Contains(err.Error(), "unknown flag") {
			t.Errorf("fleet list must not accept %s: %v\n%s", flag, err, out)
		}
	}
}

// TestFleet_DisabledEntry: enabled=false skips without touching disk, and the
// run succeeds when the rest do.
func TestFleet_DisabledEntry(t *testing.T) {
	f := newFleetFixture(t)
	healthy := fleetHealthyRepo(t, f.xdg)
	// A is BEHIND (the user-level edit is pending), yet disabled: it must
	// not be brought forward.
	writeUserRoster(t, f.xdg, fleetUserDeclB)
	fleetWriteAllowlist(t, f.xdg, fleetAllowlistJSON(
		fmt.Sprintf(`{ "path": %q, "enabled": false, "note": "paused" }`, f.a),
		fleetEntry(healthy),
	))
	aBefore := fleetTreeDigest(t, f.a)

	for _, verb := range []string{fleetVerbApply, fleetVerbPreview} {
		out, err := executeCapture(t, []string{"fleet", verb})
		if err != nil {
			t.Fatalf("%s: a skipped entry must not make the run fail: %v\n%s", verb, err, out)
		}
		aLine := fleetRepoLine(out, f.a)
		if !strings.Contains(aLine, "status=skipped") || !strings.Contains(aLine, "restart=-") {
			t.Errorf("%s: the disabled entry must be skipped: %q", verb, aLine)
		}
		if !strings.Contains(out, "  reason: disabled in allowlist\n") || !strings.Contains(out, "  note: paused\n") {
			t.Errorf("%s: the skip reason and note must be printed:\n%s", verb, out)
		}
		if !strings.Contains(out, " skipped=1 ") {
			t.Errorf("%s: the summary must count the skip:\n%s", verb, out)
		}
		if strings.Contains(out, "fleet: === "+f.a+" ") {
			t.Errorf("%s: a disabled entry must not reach the update path (no header):\n%s", verb, out)
		}
		if got := fleetTreeDigest(t, f.a); got != aBefore {
			t.Errorf("%s: a disabled entry must not be touched", verb)
		}
	}

	out, err := executeCapture(t, []string{"fleet", "list"})
	if err != nil {
		t.Fatalf("fleet list: %v\n%s", err, out)
	}
	aLine := fleetRepoLine(out, f.a)
	if !strings.Contains(aLine, "state=excluded") || !strings.Contains(out, "  reason: disabled in allowlist\n") {
		t.Errorf("fleet list must report the disabled entry as excluded: %q\n%s", aLine, out)
	}
	if !strings.Contains(out, "fleet list summary: total=2 ok=1 incompatible=0 skipped=1\n") {
		t.Errorf("summary line:\n%s", out)
	}
	if got := fleetTreeDigest(t, f.a); got != aBefore {
		t.Errorf("a disabled entry must not be touched")
	}
}

// TestFleet_EmptyAllowlist: zero targets, exit 0.
func TestFleet_EmptyAllowlist(t *testing.T) {
	xdg := fleetIsolate(t)
	fleetWriteAllowlist(t, xdg, `{"version":1,"repos":[]}`)
	for verb, want := range map[string]string{
		fleetVerbList:    "fleet list summary: total=0 ok=0 incompatible=0 skipped=0\n",
		fleetVerbPreview: "fleet preview summary: total=0 would-change=0 unchanged=0 skipped=0 refused=0 failed=0 incomplete=0\n",
		fleetVerbApply:   "fleet apply summary: total=0 updated=0 unchanged=0 skipped=0 refused=0 failed=0 incomplete=0\n",
	} {
		out, err := executeCapture(t, []string{"fleet", verb})
		if err != nil {
			t.Fatalf("%s over an empty allowlist must exit 0: %v\n%s", verb, err, out)
		}
		if !strings.Contains(out, want) {
			t.Errorf("%s summary:\n%s", verb, out)
		}
	}
}

// TestFleet_NonRegularProfile_ReturnsPromptly: a named pipe at a target
// repo's profile is the profile reader's refusal, never a block; the same
// holds for a named pipe at the lineage record — where the fleet never
// drives the update, and the CLI run reports a silent non-zero exit with
// status=failed.
func TestFleet_NonRegularProfile_ReturnsPromptly(t *testing.T) {
	xdg := fleetIsolate(t)
	root := t.TempDir()
	profPath := filepath.Join(root, filepath.FromSlash(harnessProfileName))
	if err := os.MkdirAll(filepath.Dir(profPath), 0o755); err != nil {
		t.Fatalf("mkdir: %v", err)
	}
	mkfifo(t, profPath)
	entry := &fleetAllowlistEntry{Path: root, Resolved: root, Enabled: true}

	var c fleetCompat
	bounded(t, "fleetInspectRepo over a named pipe at the profile path", func() { c = fleetInspectRepo(root) })
	if c.state != fleetCompatInvalidProfile || !c.refusal || !strings.Contains(c.reason, "a named pipe") {
		t.Fatalf("a named pipe at the profile path must be the profile reader's refusal: %+v", c)
	}
	var res *fleetRepoResult
	bounded(t, "fleetRunRepo(apply) over a named pipe at the profile path", func() {
		res = fleetRunRepo(fleetVerbApply, entry, io.Discard, io.Discard, false)
	})
	if res.Status != fleetStatusRefused || !strings.Contains(res.Reason, "a named pipe") || !strings.Contains(res.Reason, "Remove or move the entry aside by hand") {
		t.Fatalf("apply must be refused promptly with the reader's error and remedy: %+v", res)
	}

	var out string
	var err error
	fleetWriteAllowlist(t, xdg, fleetAllowlistJSON(fleetEntry(root)))
	bounded(t, "fleet apply over a named pipe at the profile path", func() {
		out, err = executeCapture(t, []string{"fleet", "apply"})
	})
	fleetAssertSilentNonZero(t, err, out)
	if !strings.Contains(fleetRepoLine(out, root), "status=refused") || !strings.Contains(out, "a named pipe") {
		t.Fatalf("fleet apply must refuse promptly:\n%s", out)
	}
	if info, lerr := os.Lstat(profPath); lerr != nil || info.Mode()&os.ModeNamedPipe == 0 {
		t.Fatalf("the named pipe must be left exactly as it was: %v %v", info, lerr)
	}

	// A named pipe at the lineage record: named, never opened by the fleet.
	if err := os.Remove(profPath); err != nil {
		t.Fatalf("remove pipe: %v", err)
	}
	writeProfile(t, root, "profile: supervised\ncapabilities: [core/debate]\n")
	lineagePath := filepath.Join(root, lineage.DirName, lineage.FileName)
	mkfifo(t, lineagePath)
	var lc fleetCompat
	bounded(t, "fleetInspectRepo over a named pipe at the lineage record", func() { lc = fleetInspectRepo(root) })
	if lc.state != fleetCompatNonRegularLineage || !strings.Contains(lc.reason, "a named pipe") || lc.version != "unreadable" {
		t.Fatalf("a named pipe at the lineage record must be named as non-regular-lineage: %+v", lc)
	}
	var lres *fleetRepoResult
	bounded(t, "fleetRunRepo(preview) over a named pipe at the lineage record", func() {
		lres = fleetRunRepo(fleetVerbPreview, entry, io.Discard, io.Discard, false)
	})
	if lres.Status != fleetStatusFailed {
		t.Fatalf("the fleet must never drive the update into a blocking lineage read: %+v", lres)
	}

	// The same branch through the CLI: a silent non-zero exit and
	// status=failed, with the entry named and never opened.
	before := fleetTreeDigest(t, root)
	for _, verb := range []string{fleetVerbList, fleetVerbPreview, fleetVerbApply} {
		bounded(t, "fleet "+verb+" over a named pipe at the lineage record", func() {
			out, err = executeCapture(t, []string{"fleet", verb})
		})
		fleetAssertSilentNonZero(t, err, out)
		line := fleetRepoLine(out, root)
		want := fleetStatusFailed
		if verb == fleetVerbList {
			want = "compat=" + fleetCompatNonRegularLineage
		} else {
			want = "status=" + want
			if !strings.Contains(line, "restart=-") {
				t.Errorf("%s: a repo that never reaches the update path needs no restart: %q", verb, line)
			}
		}
		if !strings.Contains(line, want) {
			t.Errorf("%s: the non-regular-lineage branch must report %s: %q\n%s", verb, want, line, out)
		}
		if !strings.Contains(out, "non-regular-lineage") && verb != fleetVerbList {
			t.Errorf("%s: the reason must name the branch:\n%s", verb, out)
		}
		if strings.Contains(out, "fleet: === ") {
			t.Errorf("%s: a blocked lineage record must never reach the update path (no header):\n%s", verb, out)
		}
		if got := fleetTreeDigest(t, root); got != before {
			t.Errorf("%s: nothing may be touched", verb)
		}
	}
	if info, lerr := os.Lstat(lineagePath); lerr != nil || info.Mode()&os.ModeNamedPipe == 0 {
		t.Fatalf("the named pipe at the lineage record must be left exactly as it was: %v %v", info, lerr)
	}
}

// TestFleet_UninitializedAndInvalidProfiles: the fleet never adopts an
// uninitialized directory, and an invalid profile is a failure that names
// the defect — never a silent degradation. The scratch base is switched
// BEFORE the fixture repo is compiled (fleetHealthyRepo binds to it).
func TestFleet_UninitializedAndInvalidProfiles(t *testing.T) {
	xdg := fleetIsolate(t)
	blank := t.TempDir() // a directory with no harness at all
	file := filepath.Join(t.TempDir(), "not-a-dir")
	if err := os.WriteFile(file, []byte("x"), 0o644); err != nil {
		t.Fatalf("write: %v", err)
	}
	broken := fleetHealthyRepo(t, xdg)
	writeProfile(t, broken, "profile: supervised\ncapabilities: [core/rebiew-roster]\nreview_roster:\n  mode: somtimes\n")
	brokenBefore := fleetTreeDigest(t, broken)

	fleetWriteAllowlist(t, xdg, fleetAllowlistJSON(fleetEntry(blank), fleetEntry(file), fleetEntry(broken)))
	blankBefore := fleetTreeDigest(t, blank)

	out, err := executeCapture(t, []string{"fleet", "list"})
	fleetAssertSilentNonZero(t, err, out)
	if l := fleetRepoLine(out, blank); !strings.Contains(l, "compat=uninitialized") || !strings.Contains(l, "version=-") {
		t.Errorf("a directory without a profile is uninitialized: %q", l)
	}
	if l := fleetRepoLine(out, file); !strings.Contains(l, "compat=not-dir") {
		t.Errorf("a regular file as target is not-dir: %q", l)
	}
	if l := fleetRepoLine(out, broken); !strings.Contains(l, "compat=invalid-profile") || !strings.Contains(out, `review_roster.mode "somtimes"`) {
		t.Errorf("an invalid profile must be named with its defect:\n%s", out)
	}
	if !strings.Contains(out, "fleet list summary: total=3 ok=0 incompatible=3 skipped=0\n") {
		t.Errorf("summary line:\n%s", out)
	}

	out, err = executeCapture(t, []string{"fleet", "apply"})
	fleetAssertSilentNonZero(t, err, out)
	if l := fleetRepoLine(out, blank); !strings.Contains(l, "status=failed") || !strings.Contains(out, "reason: uninitialized: ") {
		t.Errorf("the fleet must never adopt an uninitialized directory:\n%s", out)
	}
	if l := fleetRepoLine(out, file); !strings.Contains(l, "status=failed") || !strings.Contains(out, "reason: not-dir: ") {
		t.Errorf("a non-directory target fails:\n%s", out)
	}
	if l := fleetRepoLine(out, broken); !strings.Contains(l, "status=failed") || !strings.Contains(out, "reason: invalid-profile: ") {
		t.Errorf("an invalid profile fails without degrading:\n%s", out)
	}
	if !strings.Contains(out, "fleet apply summary: total=3 updated=0 unchanged=0 skipped=0 refused=0 failed=3 incomplete=0\n") {
		t.Errorf("summary line:\n%s", out)
	}
	if got := fleetTreeDigest(t, blank); got != blankBefore {
		t.Errorf("an uninitialized directory must be left untouched")
	}
	if got := fleetTreeDigest(t, broken); got != brokenBefore {
		t.Errorf("an invalid-profile repo must be left untouched")
	}
}

func mustRead(t *testing.T, p string) []byte {
	t.Helper()
	b, err := os.ReadFile(p)
	if err != nil {
		t.Fatalf("read %s: %v", p, err)
	}
	return b
}

// TestFleet_FlagStateDoesNotLeak: a prior invocation's --only / --fail-fast
// must not reach the next one.
func TestFleet_FlagStateDoesNotLeak(t *testing.T) {
	f := newFleetFixture(t)
	fleetWriteAllowlist(t, f.xdg, fleetAllowlistJSON(fleetEntry(f.b), fleetEntry(f.a)))

	// 1 — scoped to the refusing repo, fail-fast.
	out, err := executeCapture(t, []string{"fleet", "preview", "--only", f.b, "--fail-fast"})
	fleetAssertSilentNonZero(t, err, out)
	if fleetRepoLine(out, f.b) == "" || fleetRepoLine(out, f.a) != "" {
		t.Fatalf("run 1 must process only B:\n%s", out)
	}

	// 2 — no flags: BOTH repos are processed (the run continues past B).
	out, err = executeCapture(t, []string{"fleet", "preview"})
	fleetAssertSilentNonZero(t, err, out)
	if fleetRepoLine(out, f.b) == "" || fleetRepoLine(out, f.a) == "" {
		t.Errorf("run 2 must process every allowlist entry (no leaked --only / --fail-fast):\n%s", out)
	}
	if strings.Contains(out, "stopped at the first") {
		t.Errorf("run 2 must not fail fast:\n%s", out)
	}

	// 3 — the --only list starts empty again: a value that matched run 1's
	// entry by position is matched by NAME only.
	out, err = executeCapture(t, []string{"fleet", "list", "--only", f.a})
	if err != nil {
		t.Fatalf("run 3: %v\n%s", err, out)
	}
	if fleetRepoLine(out, f.b) != "" || fleetRepoLine(out, f.a) == "" || !strings.Contains(out, "fleet list summary: total=1 ") {
		t.Errorf("run 3 must be scoped to A alone:\n%s", out)
	}
}

// fleetMkdir makes dir and fails the test otherwise.
func fleetMkdir(t *testing.T, dir string) {
	t.Helper()
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatalf("mkdir %s: %v", dir, err)
	}
}

// fleetEntries lists the names under dir, sorted by ReadDir.
func fleetEntries(t *testing.T, dir string) []string {
	t.Helper()
	entries, err := os.ReadDir(dir)
	if err != nil {
		t.Fatalf("read dir %s: %v", dir, err)
	}
	names := make([]string, 0, len(entries))
	for _, e := range entries {
		names = append(names, e.Name())
	}
	return names
}

// --- blocking-defect regressions ------------------------------------------------

// TestFleet_Only_EmptyValueIsAlwaysAUsageError (B2): every explicitly parsed
// EMPTY --only value is a usage error, whatever follows it — an empty value
// never clears the values before it, so no combination can scope a run to a
// repository by accident. The error precedes the allowlist load: nothing
// runs. The in-process reset path (fleetOnlyDisplay) stays separate and is
// never reachable from the CLI.
func TestFleet_Only_EmptyValueIsAlwaysAUsageError(t *testing.T) {
	f := newFleetFixture(t)
	fleetWriteAllowlist(t, f.xdg, fleetAllowlistJSON(fleetEntry(f.a), fleetEntry(f.b)))
	writeUserRoster(t, f.xdg, fleetUserDeclB) // A is behind: a run that slipped through would write
	before := map[string]string{f.a: fleetTreeDigest(t, f.a), f.b: fleetTreeDigest(t, f.b)}

	for _, verb := range []string{fleetVerbList, fleetVerbPreview, fleetVerbApply} {
		for _, c := range []struct {
			name string
			args []string
		}{
			{"empty alone", []string{"--only", ""}},
			{"empty then valid", []string{"--only", "", "--only", f.a}},
			{"valid then empty", []string{"--only", f.a, "--only", ""}},
			{"valid, empty, valid", []string{"--only", f.a, "--only", "", "--only", f.b}},
			{"empty in equals form", []string{"--only="}},
		} {
			t.Run(verb+" "+c.name, func(t *testing.T) {
				out, err := executeCapture(t, append([]string{"fleet", verb}, c.args...))
				if err == nil {
					t.Fatalf("an empty --only value must be a usage error:\n%s", out)
				}
				var silent errSilent
				if errors.As(err, &silent) {
					t.Fatalf("a usage error must not be a silent aggregate exit:\n%s", out)
				}
				for _, want := range []string{"--only requires a non-empty path", "an empty value never clears"} {
					if !strings.Contains(out, want) {
						t.Errorf("the error must state %q:\n%s", want, out)
					}
				}
				for _, forbidden := range []string{"REPO  ", "fleet: === ", " summary: "} {
					if strings.Contains(out, forbidden) {
						t.Errorf("nothing may run on a usage error; output carries %q:\n%s", forbidden, out)
					}
				}
				for root, want := range before {
					if got := fleetTreeDigest(t, root); got != want {
						t.Errorf("%s was touched by a usage error", root)
					}
				}
			})
		}
	}

	// The parsed value refuses an empty string on EVERY call and never
	// clears; the display registration (the in-process reset path, never
	// parsed by the CLI) accepts the harness's reset.
	var list []string
	parsed := &fleetOnlyValue{values: &list}
	if err := parsed.Set(f.a); err != nil || len(list) != 1 {
		t.Fatalf("a valid --only value must be kept: %v %v", list, err)
	}
	if err := parsed.Set(""); err == nil || len(list) != 1 {
		t.Fatalf("an empty --only value must be refused and never clear: %v %v", list, err)
	}
	if err := (fleetOnlyDisplay{}).Set(""); err != nil {
		t.Fatalf("the in-process reset path must accept the reset: %v", err)
	}
}

// TestFleet_Apply_FailureAfterLiveWritesStillReportsRestart (B3): a failure
// AFTER the seam's live writes landed must not skip the restart accounting.
// The fault: a directory sits at the always-on context document's path, so
// the post-apply materialization fails after the seam wrote opencode.jsonc
// and the roster artifact. The directory is planted through the apply's
// test seam, after the destination preflight — a directory standing there
// before the run is REFUSED with zero writes
// (TestFleet_PostApplyDestination_IsThePreflightsRefusal) — so what this
// test reaches is the failure on the live path itself. The repository
// reports failed AND restart=required, the guidance line names it with its
// triggers, and the live edit is in place.
func TestFleet_Apply_FailureAfterLiveWritesStillReportsRestart(t *testing.T) {
	f := newFleetFixture(t)
	fleetWriteAllowlist(t, f.xdg, fleetAllowlistJSON(fleetEntry(f.a)))
	restore, _ := fleetArmDocDirFault(t, f.a)
	writeUserRoster(t, f.xdg, fleetUserDeclB)

	out, err := executeCapture(t, []string{"fleet", "apply"})
	fleetAssertSilentNonZero(t, err, out)

	aLine := fleetRepoLine(out, f.a)
	for _, want := range []string{"status=failed", "restart=required"} {
		if !strings.Contains(aLine, want) {
			t.Errorf("a failure after live writes must still report %s: %q", want, aLine)
		}
	}
	// The live writes did land: the operator's edit is compiled.
	if got := string(mustBlock(t, readAgentBlocks(t, f.a), "commit-reviewer-a").Model); got != `"user/model-b"` {
		t.Errorf("the live seam writes must have landed before the failure; model = %s", got)
	}
	for _, want := range []string{"materialize always-on context docs", "live writes landed before this error; restart OpenCode in this repository"} {
		if !strings.Contains(out, want) {
			t.Errorf("the reason must state %q:\n%s", want, out)
		}
	}
	guidance := ""
	for _, ln := range strings.Split(out, "\n") {
		if strings.HasPrefix(ln, "  - "+f.a+"  (") {
			guidance = ln
		}
	}
	if guidance == "" {
		t.Fatalf("the failed repository must still be listed in the restart guidance:\n%s", out)
	}
	for _, want := range []string{fleetOpencodeConfig, resolver.RosterArtifactRelPath} {
		if !strings.Contains(guidance, want) {
			t.Errorf("the restart guidance must name the changed trigger %q: %q", want, guidance)
		}
	}
	if !strings.Contains(out, "fleet apply summary: total=1 updated=0 unchanged=0 skipped=0 refused=0 failed=1 incomplete=0\n") {
		t.Errorf("summary line:\n%s", out)
	}
	// A rerun changes nothing further (the writes landed in the first run),
	// so the restart notice belongs to the run that changed the input: the
	// rerun still fails on the same fault, with restart=no. The planted
	// directory is put back BEFORE the rerun, so the rerun's preflight lets
	// the repository through and the seam plants the fault afresh.
	restore()
	out, err = executeCapture(t, []string{"fleet", "apply"})
	fleetAssertSilentNonZero(t, err, out)
	if aLine = fleetRepoLine(out, f.a); !strings.Contains(aLine, "status=failed") || !strings.Contains(aLine, "restart=no") {
		t.Errorf("a rerun that changes nothing further needs no new restart: %q", aLine)
	}
	if got := string(mustBlock(t, readAgentBlocks(t, f.a), "commit-reviewer-a").Model); got != `"user/model-b"` {
		t.Errorf("the rerun must leave the landed edit in place; model = %s", got)
	}
}

// TestFleet_Apply_DocumentationOnlyChangeIsUpdatedWithoutRestart (B3): a
// change confined to a path the update path writes AFTER the seam apply —
// here a context document the operator let drift — counts for updated (a
// tracked path's bytes changed) while restart stays no (no OpenCode input
// changed); the clean rerun behind it is unchanged again.
func TestFleet_Apply_DocumentationOnlyChangeIsUpdatedWithoutRestart(t *testing.T) {
	f := newFleetFixture(t)
	fleetWriteAllowlist(t, f.xdg, fleetAllowlistJSON(fleetEntry(f.a)))
	if out, err := executeCapture(t, []string{"fleet", "apply"}); err != nil {
		t.Fatalf("first apply: %v\n%s", err, out)
	}
	docPath := filepath.Join(f.a, filepath.FromSlash(".vh-agent-harness/docs/opencode-session-workflow.md"))
	orig := mustRead(t, docPath)
	if err := os.WriteFile(docPath, append([]byte("<!-- hand-edited drift -->\n"), orig...), 0o644); err != nil {
		t.Fatalf("drift the context document: %v", err)
	}
	cfgPath := filepath.Join(f.a, fleetOpencodeConfig)
	cfgBefore := fleetSha256(t, cfgPath)

	out, err := executeCapture(t, []string{"fleet", "apply"})
	if err != nil {
		t.Fatalf("apply after a documentation-only drift: %v\n%s", err, out)
	}
	aLine := fleetRepoLine(out, f.a)
	if !strings.Contains(aLine, "status=updated") || !strings.Contains(aLine, "restart=no") {
		t.Errorf("a documentation-only change is updated with restart=no: %q", aLine)
	}
	if !strings.Contains(out, "fleet apply summary: total=1 updated=1 unchanged=0 skipped=0 refused=0 failed=0 incomplete=0\n") {
		t.Errorf("summary line:\n%s", out)
	}
	if strings.Contains(out, fleetRestartGuidance) {
		t.Errorf("no OpenCode input changed, so no restart is required:\n%s", out)
	}
	if got := mustRead(t, docPath); string(got) != string(orig) {
		t.Errorf("the drifted context document must be re-materialized")
	}
	if got := fleetSha256(t, cfgPath); got != cfgBefore {
		t.Errorf("opencode.jsonc must not change")
	}

	// The clean rerun behind it is unchanged again.
	before := fleetTreeDigest(t, f.a)
	out, err = executeCapture(t, []string{"fleet", "apply"})
	if err != nil {
		t.Fatalf("clean rerun: %v\n%s", err, out)
	}
	if aLine = fleetRepoLine(out, f.a); !strings.Contains(aLine, "status=unchanged") || !strings.Contains(aLine, "restart=no") {
		t.Errorf("a clean rerun must report unchanged / restart=no: %q", aLine)
	}
	if !strings.Contains(out, "fleet apply summary: total=1 updated=0 unchanged=1 skipped=0 refused=0 failed=0 incomplete=0\n") {
		t.Errorf("summary line:\n%s", out)
	}
	if got := fleetTreeDigest(t, f.a); got != before {
		t.Errorf("a clean rerun must leave the tree byte-identical")
	}
}

// TestFleet_StaleSourceCheckout (N5): a target that is itself a source
// checkout (corpus.go + templates/core/) whose embedded corpus differs from
// the binary's. list names the state; preview warns and continues; apply
// refuses with the `make update` remedy and touches nothing.
func TestFleet_StaleSourceCheckout(t *testing.T) {
	xdg := fleetIsolate(t)
	root := fleetHealthyRepo(t, xdg)
	writeCorpusGo(t, root)
	fleetMkdir(t, filepath.Join(root, "templates", "core")) // empty: every embedded path is missing on disk
	fleetWriteAllowlist(t, xdg, fleetAllowlistJSON(fleetEntry(root)))
	before := fleetTreeDigest(t, root)

	out, err := executeCapture(t, []string{"fleet", "list"})
	fleetAssertSilentNonZero(t, err, out)
	if l := fleetRepoLine(out, root); !strings.Contains(l, "compat=stale-source-checkout") || !strings.Contains(l, "version=harness/") {
		t.Errorf("list must name the stale source checkout (the lineage ref stays readable): %q", l)
	}
	if !strings.Contains(out, "run `make update` there") {
		t.Errorf("list must carry the remedy:\n%s", out)
	}

	out, err = executeCapture(t, []string{"fleet", "preview"})
	if err != nil {
		t.Fatalf("preview must continue past a stale source checkout: %v\n%s", err, out)
	}
	for _, want := range []string{
		"fleet: warning: " + root + ": stale-source-checkout",
		"represents the BINARY's embedded corpus",
		"run `make update` there",
	} {
		if !strings.Contains(out, want) {
			t.Errorf("preview must warn with %q:\n%s", want, out)
		}
	}
	if l := fleetRepoLine(out, root); !strings.Contains(l, "status=unchanged") && !strings.Contains(l, "status=would-change") {
		t.Errorf("preview must still report the repository: %q", l)
	}
	if !strings.Contains(out, "fleet preview summary: total=1 ") {
		t.Errorf("summary line:\n%s", out)
	}
	if got := fleetTreeDigest(t, root); got != before {
		t.Errorf("preview must write nothing")
	}

	out, err = executeCapture(t, []string{"fleet", "apply"})
	fleetAssertSilentNonZero(t, err, out)
	l := fleetRepoLine(out, root)
	if !strings.Contains(l, "status=refused") || !strings.Contains(l, "restart=-") {
		t.Errorf("apply must refuse a stale source checkout: %q", l)
	}
	if !strings.Contains(out, "reason: stale-source-checkout: ") || !strings.Contains(out, "run `make update` there") {
		t.Errorf("the refusal must carry the remedy:\n%s", out)
	}
	if strings.Contains(out, "fleet: === ") {
		t.Errorf("a stale source checkout must never reach the update path:\n%s", out)
	}
	if got := fleetTreeDigest(t, root); got != before {
		t.Errorf("apply must touch nothing")
	}
}

// TestFleet_Preview_WouldRefuseCohortIsRefused (N6): under preview, a
// repository whose LIVE update the cohort-link preflight would refuse is
// reported as refused — with the preflight's diagnostic and the fact that
// the fleet has no override — and the run exits non-zero. Before: the
// dry-run merely announced WOULD REFUSE and the repository reported
// would-change with exit 0 while apply would have refused. apply refuses at
// its preview phase, before any live work.
func TestFleet_Preview_WouldRefuseCohortIsRefused(t *testing.T) {
	xdg := fleetIsolate(t)
	root := t.TempDir()
	seamInstallInto(t, root)
	gate5SkewStateLib(t, root) // a proven platform-bound broken cohort link in the retained live bytes
	fleetWriteAllowlist(t, xdg, fleetAllowlistJSON(fleetEntry(root)))
	before := fleetTreeDigest(t, root)

	out, err := executeCapture(t, []string{"fleet", "preview"})
	fleetAssertSilentNonZero(t, err, out)
	l := fleetRepoLine(out, root)
	for _, want := range []string{"status=refused", "restart=-"} {
		if !strings.Contains(l, want) {
			t.Errorf("a would-refuse repository must preview as %s: %q", want, l)
		}
	}
	for _, want := range []string{
		"the update path would refuse this repository on a live run (cohort-link refusal",
		"the fleet has no --allow-broken-cohort override",
		fleetWouldRefuseMark,
	} {
		if !strings.Contains(out, want) {
			t.Errorf("the refusal must carry %q:\n%s", want, out)
		}
	}
	if !strings.Contains(out, "fleet preview summary: total=1 would-change=0 unchanged=0 skipped=0 refused=1 failed=0 incomplete=0\n") {
		t.Errorf("summary line:\n%s", out)
	}
	if got := fleetTreeDigest(t, root); got != before {
		t.Errorf("preview must write nothing")
	}

	out, err = executeCapture(t, []string{"fleet", "apply"})
	fleetAssertSilentNonZero(t, err, out)
	if l = fleetRepoLine(out, root); !strings.Contains(l, "status=refused") {
		t.Errorf("apply must refuse the repository at its preview phase: %q", l)
	}
	if strings.Contains(out, "fleet: === "+root+" [apply] ===") {
		t.Errorf("the live phase must never start for a would-refuse repository:\n%s", out)
	}
	if got := fleetTreeDigest(t, root); got != before {
		t.Errorf("a would-refuse repository must be left byte-identical")
	}
}

// TestFleet_IsRefusal_ClassifiesOwnershipRefusals (N7): refused consistently
// means "the update path refused with a remedy". The ownership unknown-path
// and raise-only rejections (not hand-overridable, invalid class) are
// refusals like the downgrade — through wraps and joins, as ownership.Resolve
// returns them; an unrelated error is a failure.
func TestFleet_IsRefusal_ClassifiesOwnershipRefusals(t *testing.T) {
	for _, c := range []struct {
		name string
		err  error
		want string
	}{
		{"unknown path", &ownership.UnknownPathError{Path: ".opencode/config/x.md"}, fleetStatusRefused},
		{"not hand-overridable", &ownership.NotHandOverridableError{Path: ".local/x", Class: ownership.ClassLocalOnly}, fleetStatusRefused},
		{"invalid class", &ownership.InvalidClassError{Class: "bogus"}, fleetStatusRefused},
		{"downgrade", &ownership.DowngradeError{Path: "x", From: ownership.ClassProjectOwned, To: ownership.ClassPlatformManaged}, fleetStatusRefused},
		{"joined, as ownership.Resolve returns them", errors.Join(&ownership.UnknownPathError{Path: "x"}, errors.New("second violation")), fleetStatusRefused},
		{"wrapped by the seam", fmt.Errorf("ownership resolve (raise-only; a downgrade override was rejected): %w", &ownership.NotHandOverridableError{Path: "x"}), fleetStatusRefused},
		{"cohort refusal", fmt.Errorf("seam: refusing to apply: %w", errCohortRefusal), fleetStatusRefused},
		{"destination refusal", fmt.Errorf("apply: %w", errApplyDestinationRefusal), fleetStatusRefused},
		{"unrelated error", errors.New("write foo: disk full"), fleetStatusFailed},
		{"wrapped unrelated error", fmt.Errorf("materialize always-on context docs: %w", errors.New("is a directory")), fleetStatusFailed},
	} {
		t.Run(c.name, func(t *testing.T) {
			if got := fleetErrResult("repo", "", c.err, nil); got.Status != c.want {
				t.Errorf("status = %s, want %s", got.Status, c.want)
			}
		})
	}
}

// TestFleet_OwnershipRefusal_IsRefusedThroughTheCLI (N7, end to end): an
// override for a path no render produces — the ownership unknown-path
// rejection, outside the roster's own error path — is a refusal under
// preview and apply, with the update path's own message, and nothing is
// written.
func TestFleet_OwnershipRefusal_IsRefusedThroughTheCLI(t *testing.T) {
	xdg := fleetIsolate(t)
	root := t.TempDir()
	seamInstallInto(t, root)
	writeProfile(t, root, "profile: supervised\ncapabilities: [core/debate]\n") // no roster: the rejection is the seam's own
	const unknown = ".opencode/config/no-such-leaf-prompt.md"
	writeOwnershipOverrides(t, root, map[string]string{unknown: string(ownership.ClassProjectOwned)})
	fleetWriteAllowlist(t, xdg, fleetAllowlistJSON(fleetEntry(root)))
	before := fleetTreeDigest(t, root)

	for _, verb := range []string{fleetVerbPreview, fleetVerbApply} {
		out, err := executeCapture(t, []string{"fleet", verb})
		fleetAssertSilentNonZero(t, err, out)
		l := fleetRepoLine(out, root)
		if !strings.Contains(l, "status=refused") {
			t.Errorf("%s: the unknown-path rejection must be refused: %q\n%s", verb, l, out)
		}
		for _, want := range []string{"ownership override rejected for path", unknown} {
			if !strings.Contains(out, want) {
				t.Errorf("%s: the refusal must carry the update path's message %q:\n%s", verb, want, out)
			}
		}
		if got := fleetTreeDigest(t, root); got != before {
			t.Errorf("%s: a refused repository must be left byte-identical", verb)
		}
	}
}

// TestFleet_Verbose (N8): --verbose prints the update path's captured report
// indented under the repository's line — the dry-run plan under preview, the
// live report under apply — so preserved and diverged paths, orphan-skill
// guidance, the compiled-roster preview and the lineage line are readable in
// one pass. The resolved repository root never appears: each occurrence is
// the raw allowlist spelling. Off by default, none of it is printed.
func TestFleet_Verbose(t *testing.T) {
	f := newFleetFixture(t)
	sep := string(filepath.Separator)
	raw := f.a + sep + "sub" + sep + ".." // a raw spelling that differs from the resolved root
	fleetWriteAllowlist(t, f.xdg, fleetAllowlistJSON(fleetEntry(raw)))
	writeUserRoster(t, f.xdg, fleetUserDeclB)

	out, err := executeCapture(t, []string{"fleet", "preview"})
	if err != nil {
		t.Fatalf("preview: %v\n%s", err, out)
	}
	if fleetRepoLine(out, raw) == "" || fleetRepoLine(out, f.a) != "" {
		t.Fatalf("the repository must be named by its raw spelling only:\n%s", out)
	}
	for _, forbidden := range []string{"update-report", "DRY RUN", "update plan for"} {
		if strings.Contains(out, forbidden) {
			t.Errorf("without --verbose the captured report must not be printed; found %q:\n%s", forbidden, out)
		}
	}

	// --verbose preview: the dry-run plan, indented under the REPO line,
	// with the target masked to the raw spelling.
	out, err = executeCapture(t, []string{"fleet", "preview", "--verbose"})
	if err != nil {
		t.Fatalf("preview --verbose: %v\n%s", err, out)
	}
	block := fleetVerboseBlock(t, out, raw)
	for _, want := range []string{
		"DRY RUN — update plan for " + raw,
		"Nothing was written (lineage, run-shape seed, and AGENTS.md compose were skipped).",
		"Would RECONCILE — armed config, schema-merged (1):",
	} {
		if !strings.Contains(block, want) {
			t.Errorf("the verbose block must carry %q:\n%s", want, block)
		}
	}
	if strings.Contains(block, "update plan for "+f.a+"\n") {
		t.Errorf("the resolved root must be replaced by the raw spelling:\n%s", block)
	}

	// --verbose apply: BOTH captured reports, indented under the apply REPO
	// line and labelled by phase — the preview's dry-run plan (what was
	// planned, with preserved and diverged paths) and the live report.
	out, err = executeCapture(t, []string{"fleet", "apply", "--verbose"})
	if err != nil {
		t.Fatalf("apply --verbose: %v\n%s", err, out)
	}
	if l := fleetRepoLine(out, raw); !strings.Contains(l, "status=updated") {
		t.Fatalf("apply must update the repository: %q\n%s", l, out)
	}
	block = fleetVerboseBlock(t, out, raw)
	for _, want := range []string{
		"update-report [preview]:",
		"DRY RUN — update plan for " + raw,
		"update-report [apply]:",
		"update: seam reconciled",
		" in " + raw + "\n",
		"lineage: ",
	} {
		if !strings.Contains(block, want) {
			t.Errorf("the verbose block must carry %q:\n%s", want, block)
		}
	}
	if strings.Contains(block, " in "+f.a+"\n") {
		t.Errorf("the resolved root must be replaced by the raw spelling:\n%s", block)
	}
}

// fleetVerboseBlock returns the indented lines that follow the REPO line of
// display in out (reason/note/update-report), joined; it fails when the
// block is not indented under that line.
func fleetVerboseBlock(t *testing.T, out, display string) string {
	t.Helper()
	lines := strings.Split(out, "\n")
	start := -1
	for i, ln := range lines {
		if strings.HasPrefix(ln, "REPO  "+display+"  ") {
			start = i
			break
		}
	}
	if start < 0 {
		t.Fatalf("no REPO line for %s:\n%s", display, out)
	}
	var block []string
	sawReport := false
	for _, ln := range lines[start+1:] {
		if ln == "" || strings.HasPrefix(ln, "fleet ") || strings.HasPrefix(ln, "REPO  ") {
			break
		}
		if strings.HasPrefix(ln, "    update-report") {
			if !strings.HasSuffix(ln, ":") {
				t.Fatalf("an update-report label must end its line: %q", ln)
			}
			sawReport = true
			block = append(block, ln)
			continue
		}
		if sawReport && !strings.HasPrefix(ln, "      ") {
			t.Fatalf("a verbose line is not indented under update-report: %q", ln)
		}
		block = append(block, ln)
	}
	if !sawReport {
		t.Fatalf("--verbose must print an update-report block under the repository:\n%s", out)
	}
	return strings.Join(block, "\n")
}

// TestFleet_DisplayForms_RawAllowlistSpelling (N9): every repository is
// named by its RAW allowlist spelling — on REPO lines, on header lines, in
// the restart guidance, in the duplicate-path error, and under --verbose —
// never by a resolved absolute path. A ~ spelling is the proof: the home
// directory appears nowhere in the output.
func TestFleet_DisplayForms_RawAllowlistSpelling(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	xdg := fleetIsolate(t)
	sep := string(filepath.Separator)
	root := filepath.Join(home, "repos", "a")
	fleetMkdir(t, root)
	adoptRoster(t, root, "", "review_roster:\n  mode: inherit\n")
	writeUserRoster(t, xdg, fleetUserDeclB)
	raw := "~" + sep + "repos" + sep + "a"

	// The duplicate-path error names both RAW spellings, never the
	// resolved path.
	fleetWriteAllowlist(t, xdg, fleetAllowlistJSON(fleetEntry(raw), fleetEntry("~"+sep+"repos"+sep+"."+sep+"a"+sep)))
	out, err := executeCapture(t, []string{"fleet", "list"})
	if err == nil || !strings.Contains(out, "resolves to the same path") {
		t.Fatalf("two spellings of one path must be refused:\n%v\n%s", err, out)
	}
	for _, want := range []string{"(" + raw + ")", "(~" + sep + "repos" + sep + "." + sep + "a" + sep + ")"} {
		if !strings.Contains(out, want) {
			t.Errorf("the error must name the raw spelling %q:\n%s", want, out)
		}
	}
	if strings.Contains(out, home) || strings.Contains(out, xdg) {
		t.Errorf("a resolved path leaked into the error:\n%s", out)
	}

	fleetWriteAllowlist(t, xdg, fleetAllowlistJSON(fmt.Sprintf(`{ "path": %q, "note": "api service" }`, raw)))
	out, err = executeCapture(t, []string{"fleet", "list"})
	if err != nil {
		t.Fatalf("list: %v\n%s", err, out)
	}
	if l := fleetRepoLine(out, raw); !strings.Contains(l, "compat=ok") {
		t.Errorf("the REPO line must use the raw spelling: %q", l)
	}

	out, err = executeCapture(t, []string{"fleet", "preview"})
	if err != nil {
		t.Fatalf("preview: %v\n%s", err, out)
	}
	for _, want := range []string{"fleet: === " + raw + " [preview] ===\n", "REPO  " + raw + "  status=would-change"} {
		if !strings.Contains(out, want) {
			t.Errorf("preview must use the raw spelling %q:\n%s", want, out)
		}
	}

	out, err = executeCapture(t, []string{"fleet", "apply", "--verbose"})
	if err != nil {
		t.Fatalf("apply: %v\n%s", err, out)
	}
	for _, want := range []string{
		"fleet: === " + raw + " [preview] ===\n",
		"fleet: === " + raw + " [apply] ===\n",
		"REPO  " + raw + "  status=updated",
		"  - " + raw + "  (",
		"DRY RUN — update plan for " + raw + "\n",
	} {
		if !strings.Contains(out, want) {
			t.Errorf("apply must use the raw spelling %q:\n%s", want, out)
		}
	}
	if strings.Contains(out, home) || strings.Contains(out, xdg) {
		t.Errorf("a resolved path leaked into the fleet output:\n%s", out)
	}
}

// TestFleet_AllowlistPathDisplay_FollowsTheResolver (N9): the location the
// guide and the help texts name is derived from the binary's own user-config
// resolver — $XDG_CONFIG_HOME/... when XDG is set, ~/.config/... otherwise —
// never a hardcoded path and never a raw home directory.
func TestFleet_AllowlistPathDisplay_FollowsTheResolver(t *testing.T) {
	xdg := fleetIsolate(t)
	if got := fleetAllowlistPathDisplay(); got != fleetAllowlistDisplay || strings.Contains(got, xdg) {
		t.Errorf("with XDG_CONFIG_HOME set the display must be %q, got %q", fleetAllowlistDisplay, got)
	}
	home := t.TempDir()
	t.Setenv("XDG_CONFIG_HOME", "")
	t.Setenv("HOME", home)
	if got := fleetAllowlistPathDisplay(); got != "~/.config/"+resolver.UserHarnessConfigDir+"/"+resolver.UserFleetFileName || strings.Contains(got, home) {
		t.Errorf("without XDG_CONFIG_HOME the display must be masked as ~/.config, got %q", got)
	}
	joined := strings.Join(nextSteps(harnessState{Phase: phaseInstalled}), "\n")
	if !strings.Contains(joined, "allowlist at ~/.config/"+resolver.UserHarnessConfigDir+"/"+resolver.UserFleetFileName) || strings.Contains(joined, home) {
		t.Errorf("the guide's step must derive the location from the resolver:\n%s", joined)
	}
}

// TestFleet_FlagState_PerInvocation (N11): flag state lives on the value
// parsed for ONE invocation, never on the command, so two consecutive
// executions through the real command tree keep their flags apart without
// the test harness's reset helper (resetCmdFlags) running between them.
func TestFleet_FlagState_PerInvocation(t *testing.T) {
	f := newFleetFixture(t)
	fleetWriteAllowlist(t, f.xdg, fleetAllowlistJSON(fleetEntry(f.a), fleetEntry(f.b)))
	writeUserRoster(t, f.xdg, fleetUserDeclB)
	t.Cleanup(func() { resetCmdFlags(rootCmd) })

	// Drives rootCmd exactly as the binary would, WITHOUT resetCmdFlags.
	run := func(t *testing.T, args ...string) (string, error) {
		t.Helper()
		buf := new(bytes.Buffer)
		rootCmd.SetOut(buf)
		rootCmd.SetErr(buf)
		rootCmd.SetArgs(args)
		err := rootCmd.Execute()
		rootCmd.SetArgs([]string{})
		rootCmd.SetOut(os.Stdout)
		rootCmd.SetErr(os.Stderr)
		return buf.String(), err
	}

	// 1 — scoped to the refusing repo, fail-fast.
	out, err := run(t, "fleet", "preview", "--only", f.b, "--fail-fast")
	fleetAssertSilentNonZero(t, err, out)
	if fleetRepoLine(out, f.a) != "" || fleetRepoLine(out, f.b) == "" {
		t.Fatalf("run 1 must process only B:\n%s", out)
	}

	// 2 — no flags: both repos, no early stop.
	out, err = run(t, "fleet", "preview")
	fleetAssertSilentNonZero(t, err, out)
	if fleetRepoLine(out, f.a) == "" || fleetRepoLine(out, f.b) == "" || strings.Contains(out, "stopped at the first") {
		t.Errorf("run 2 must process every entry without fail-fast:\n%s", out)
	}

	// 3 — a parse error leaves nothing behind for the next run.
	out, err = run(t, "fleet", "preview", "--bogus")
	if err == nil || !strings.Contains(out, "unknown flag") {
		t.Errorf("run 3 must be a usage error:\n%v\n%s", err, out)
	}

	// 4 — --only A, verbose: A is processed (and updated on apply), B is not.
	out, err = run(t, "fleet", "apply", "--only", f.a, "--verbose")
	if err != nil {
		t.Fatalf("run 4: %v\n%s", err, out)
	}
	if fleetRepoLine(out, f.b) != "" || !strings.Contains(fleetRepoLine(out, f.a), "status=updated") || !strings.Contains(out, "    update-report [preview]:") {
		t.Errorf("run 4 must be scoped to A with the verbose report:\n%s", out)
	}

	// 5 — no flags again: B is processed (refused), nothing is verbose, and
	// the command's own flag set was never parsed into.
	out, err = run(t, "fleet", "apply")
	fleetAssertSilentNonZero(t, err, out)
	if fleetRepoLine(out, f.b) == "" || !strings.Contains(fleetRepoLine(out, f.b), "status=refused") {
		t.Errorf("run 5 must process B again:\n%s", out)
	}
	if strings.Contains(out, "update-report") {
		t.Errorf("run 5 must not be verbose:\n%s", out)
	}
	var verbs []*cobra.Command = fleetCmd.Commands()
	for _, c := range verbs {
		if c.Name() != fleetVerbList {
			if fl := c.Flags(); fl.Changed("only") || fl.Changed("fail-fast") || fl.Changed("verbose") {
				t.Errorf("the command's own flag set must stay unparsed; %s holds parsed state", c.Name())
			}
		}
	}
}

// TestFleet_CommandSurface: registration, grouping, parent help, and the
// unknown-subcommand error.
func TestFleet_CommandSurface(t *testing.T) {
	out, err := executeCapture(t, []string{})
	if err != nil || !strings.Contains(out, "fleet ") {
		t.Fatalf("the root help must list fleet:\n%v\n%s", err, out)
	}
	if fleetCmd.GroupID != groupLifecycle {
		t.Fatalf("fleet must be grouped under lifecycle, got %q", fleetCmd.GroupID)
	}
	out, err = executeCapture(t, []string{"fleet"})
	if err != nil {
		t.Fatalf("fleet with no args must print its help and exit 0: %v", err)
	}
	for _, want := range []string{"  list ", "  preview ", "  apply ", `"version": 1`, "symbolic link"} {
		if !strings.Contains(out, want) {
			t.Errorf("fleet help must mention %q:\n%s", want, out)
		}
	}
	out, err = executeCapture(t, []string{"fleet", "bogus"})
	if err == nil || !strings.Contains(err.Error(), `unknown command "bogus" for "vh-agent-harness fleet"`) {
		t.Fatalf("an unknown fleet subcommand must be an error: %v\n%s", err, out)
	}
	// The fleet has no report file, on any verb: --report is refused as an
	// unknown flag, and the help texts do not offer it. The loop flags are
	// listed on preview and apply only.
	for _, verb := range []string{fleetVerbList, fleetVerbPreview, fleetVerbApply} {
		out, err = executeCapture(t, []string{"fleet", verb, "--help"})
		if err != nil || !strings.Contains(out, "--only") {
			t.Fatalf("fleet %s --help: %v\n%s", verb, err, out)
		}
		for _, flag := range []string{"--verbose", "--fail-fast", "--keep-going"} {
			if want := (verb != fleetVerbList); strings.Contains(out, flag) != want {
				t.Errorf("fleet %s --help must%s mention %s:\n%s", verb, map[bool]string{true: "", false: " not"}[want], flag, out)
			}
		}
		if strings.Contains(out, "--report") {
			t.Errorf("fleet %s --help must not offer a report file:\n%s", verb, out)
		}
		out, err = executeCapture(t, []string{"fleet", verb, "--report", "r.json"})
		if err == nil || !strings.Contains(err.Error(), "unknown flag") {
			t.Errorf("fleet %s must refuse --report as an unknown flag: %v\n%s", verb, err, out)
		}
	}
	// The fence text (phrases that cannot straddle a help line wrap): the
	// fleet has no write of its own, its report is stdout, and apply writes
	// exactly what update writes. Nowhere is a report FILE offered.
	out, err = executeCapture(t, []string{"fleet"})
	if err != nil {
		t.Fatalf("fleet help: %v\n%s", err, out)
	}
	for _, want := range []string{"NO write of its own", "its report is stdout", "writes exactly what", "auto-discovery, no globs"} {
		if !strings.Contains(out, want) {
			t.Errorf("fleet help must state the fence %q:\n%s", want, out)
		}
	}
	for _, forbidden := range []string{"--report", "explicit exception", "JSON report"} {
		if strings.Contains(out, forbidden) {
			t.Errorf("fleet help must not mention %q (the fleet writes no report file):\n%s", forbidden, out)
		}
	}
	out, err = executeCapture(t, []string{"fleet", "list", "--help"})
	if err != nil || !strings.Contains(out, "version=<template.ref|none|unreadable|->") || !strings.Contains(out, `version is "-"`) {
		t.Errorf("fleet list --help must document version=-:\n%v\n%s", err, out)
	}
	out, err = executeCapture(t, []string{"fleet", "preview", "--help"})
	if err != nil || !strings.Contains(out, "Nothing persistent is") || strings.Contains(out, "zero writes") {
		t.Errorf("fleet preview --help must not promise zero writes anywhere:\n%v\n%s", err, out)
	}
	// A positional argument is refused with cobra's own message.
	out, err = executeCapture(t, []string{"fleet", "list", "stray"})
	if err == nil || !strings.Contains(err.Error(), `unknown command "stray" for "vh-agent-harness fleet list"`) {
		t.Errorf("a positional argument must be refused:\n%v\n%s", err, out)
	}
	// The guide's installed-phase update step points at fleet.
	steps := nextSteps(harnessState{Phase: phaseInstalled})
	joined := strings.Join(steps, "\n")
	if !strings.Contains(joined, "fleet preview") || !strings.Contains(joined, "fleet apply") {
		t.Errorf("the installed-phase guide must point at fleet:\n%s", joined)
	}
}

// --- second-review regressions ---------------------------------------------------

// fleetArmDocDirFault plants, through the apply's test seam, a DIRECTORY at
// the always-on context document's path of root, on every live apply of
// root, so the post-apply materialization fails. The seam runs AFTER the
// destination preflight — which refuses such an entry standing there with
// zero writes (TestFleet_PostApplyDestination_IsThePreflightsRefusal) — so
// a fault that must reach the live path can only be planted there. restore
// puts the document back for a rerun (the preflight would otherwise refuse
// the planted directory as a standing entry); planted holds the tree digest
// of root taken right after the plant — the tree the run then continues
// from.
func fleetArmDocDirFault(t *testing.T, root string) (restore func(), planted *string) {
	t.Helper()
	docPath := filepath.Join(root, filepath.FromSlash(".vh-agent-harness/docs/opencode-session-workflow.md"))
	restore = armPersistenceFault(t, root, docPath)
	digest := ""
	prev := seamApplyFaultHook // the fault's own hook, which does the planting
	seamApplyFaultHook = func(target string) {
		prev(target)
		if filepath.Clean(target) == filepath.Clean(root) {
			digest = fleetTreeDigest(t, root)
		}
	}
	t.Cleanup(func() { seamApplyFaultHook = prev })
	return restore, &digest
}

// fleetGuidanceLine returns the restart-guidance line of root, or "".
func fleetGuidanceLine(out, root string) string {
	for _, ln := range strings.Split(out, "\n") {
		if strings.HasPrefix(ln, "  - "+root+"  (") {
			return ln
		}
	}
	return ""
}

// fleetOutcomesOf returns the value of the outcomes="..." field of a REPO
// line ("" when the line carries none).
func fleetOutcomesOf(repoLine string) string {
	const mark = `  outcomes="`
	i := strings.Index(repoLine, mark)
	if i < 0 {
		return ""
	}
	rest := repoLine[i+len(mark):]
	j := strings.Index(rest, `"`)
	if j < 0 {
		return ""
	}
	return rest[:j]
}

// TestFleet_Apply_SubstratePersistenceFailureAfterLiveWrites (root 1): the
// seam fails AFTER its managed writes landed — the origin-hash store or the
// lineage record cannot be persisted — and returns its PARTIAL report with
// the error. The fleet used to dereference a nil report there and panic
// before the failed result, the restart guidance, the keep-going, and the
// aggregate exit. Now: status=failed with restart=required and the trigger,
// the next repository still runs under --keep-going, and the exit is
// non-zero.
//
// The fault is a DIRECTORY at the lineage record's path, planted through the
// apply's test seam — after the destination preflight, which would refuse
// such an entry with zero writes — so the write that fails is the persistence
// write that follows the managed writes. No permission bits are involved:
// the regression runs unconditionally, as root too.
//
// The origin-hash store has no non-permission form of this fault. The apply
// LOADS the store before any write, so an entry planted at its path fails
// the run before the writes (the before-writes shape has its own test
// below), and failing only its WRITE needs permission bits, which do not
// bind root. The lineage record fails AFTER the store was written, so this
// row covers the partial-report path the nil dereference lived on.
func TestFleet_Apply_SubstratePersistenceFailureAfterLiveWrites(t *testing.T) {
	f := newFleetFixture(t)
	e := fleetHealthyRepo(t, f.xdg)
	writeUserRoster(t, f.xdg, fleetUserDeclB)
	fleetWriteAllowlist(t, f.xdg, fleetAllowlistJSON(fleetEntry(f.a), fleetEntry(e)))
	const wantReason = "write lineage" // the seam's own error text
	store := originhash.FilePath(f.a)
	storeBefore := fleetSha256(t, store)
	restore := armPersistenceFault(t, f.a, lineage.FilePath(f.a))

	var out string
	var err error
	bounded(t, "fleet apply --keep-going over a persistence failure", func() {
		out, err = executeCapture(t, []string{"fleet", "apply", "--keep-going"})
	})
	fleetAssertSilentNonZero(t, err, out)

	aLine, eLine := fleetRepoLine(out, f.a), fleetRepoLine(out, e)
	for _, want := range []string{"status=failed", "restart=required"} {
		if !strings.Contains(aLine, want) {
			t.Errorf("a persistence failure after live writes must report %s: %q", want, aLine)
		}
	}
	// The PARTIAL report's outcomes are reported too: the operator reads
	// which writes landed before the failure, not an empty summary. The
	// two overwrites are opencode.jsonc and the roster artifact.
	if o := fleetOutcomesOf(aLine); !strings.Contains(o, "2 managed-overwrite") {
		t.Errorf("the failed repository's outcomes must report the writes that landed, got %q", o)
	}
	for _, w := range []string{"seam: apply: " + wantReason, "live writes landed before this error; restart OpenCode in this repository"} {
		if !strings.Contains(out, w) {
			t.Errorf("the reason must state %q:\n%s", w, out)
		}
	}
	if got := string(mustBlock(t, readAgentBlocks(t, f.a), "commit-reviewer-a").Model); got != `"user/model-b"` {
		t.Errorf("the live seam writes must have landed before the failure; model = %s", got)
	}
	if guidance := fleetGuidanceLine(out, f.a); !strings.Contains(guidance, fleetOpencodeConfig) || !strings.Contains(guidance, resolver.RosterArtifactRelPath) {
		t.Errorf("the restart guidance must name the failed repository with its triggers: %q", guidance)
	}
	// --keep-going: the next repository still ran.
	for _, want := range []string{"status=updated", "restart=required"} {
		if !strings.Contains(eLine, want) {
			t.Errorf("--keep-going must carry on to the next repository (%s): %q", want, eLine)
		}
	}
	if !strings.Contains(out, "fleet apply summary: total=2 updated=1 unchanged=0 skipped=0 refused=0 failed=1 incomplete=0\n") {
		t.Errorf("summary line:\n%s", out)
	}
	// The failure is where this test says it is: the origin store (written
	// before the lineage record) WAS rewritten, and no temporary file is
	// left behind.
	if got := fleetSha256(t, store); got == storeBefore {
		t.Errorf("the origin store must have been rewritten before the lineage write failed")
	}
	for _, name := range fleetEntries(t, filepath.Join(f.a, ".vh-agent-harness")) {
		if strings.Contains(name, ".tmp") {
			t.Errorf("a temporary file was left behind: %s", name)
		}
	}
	// The planted entry is put back BEFORE the rerun, so the rerun's preflight
	// lets the repository through and the seam plants the fault afresh: the
	// rerun fails on the same fault, and as nothing further changed it needs
	// no new restart.
	restore()
	out, err = executeCapture(t, []string{"fleet", "apply"})
	fleetAssertSilentNonZero(t, err, out)
	if aLine = fleetRepoLine(out, f.a); !strings.Contains(aLine, "status=failed") || !strings.Contains(aLine, "restart=no") {
		t.Errorf("a rerun that changes nothing further needs no new restart: %q", aLine)
	}
	if eLine = fleetRepoLine(out, e); !strings.Contains(eLine, "status=unchanged") {
		t.Errorf("the next repository is unchanged on the rerun: %q", eLine)
	}
	restore()
}

// armPersistenceFault plants a DIRECTORY at live through the apply's test
// seam, on every live apply of root, and returns the function that puts the
// original entry back (the fixture's own regular file, or nothing). The
// seam runs after the destination preflight, which is why the plant cannot
// be done before the run: the preflight would refuse the entry with zero
// writes, and the regression is about a failure AFTER the writes.
func armPersistenceFault(t *testing.T, root, live string) (restore func()) {
	t.Helper()
	var saved []byte // nil: nothing was at the path before the fault
	plant := func() {
		info, err := os.Lstat(live)
		switch {
		case err == nil && info.IsDir():
			return // already planted
		case err == nil:
			saved = mustRead(t, live)
			if err := os.Remove(live); err != nil {
				t.Fatalf("remove the entry the fault replaces: %v", err)
			}
		case !os.IsNotExist(err):
			t.Fatalf("inspect the entry the fault replaces: %v", err)
		}
		fleetMkdir(t, live)
	}
	restore = func() {
		if info, err := os.Lstat(live); err == nil && info.IsDir() {
			if err := os.Remove(live); err != nil {
				t.Fatalf("remove the planted directory: %v", err)
			}
		}
		if saved != nil {
			if err := os.WriteFile(live, saved, 0o644); err != nil {
				t.Fatalf("put the original entry back: %v", err)
			}
		}
	}
	prev := seamApplyFaultHook
	seamApplyFaultHook = func(target string) {
		if prev != nil {
			prev(target)
		}
		if filepath.Clean(target) != filepath.Clean(root) {
			return
		}
		plant()
	}
	t.Cleanup(func() {
		seamApplyFaultHook = prev
		if info, err := os.Lstat(live); err == nil && info.IsDir() {
			_ = os.Remove(live)
		}
	})
	return restore
}

// TestFleet_NonRegularOpencodeConfig_IsThePreflightsRefusal (root 3): a named
// pipe or a symbolic link at opencode.jsonc is refused by the seam's
// destination preflight, with its own message — promptly (the pipe is never
// opened: bounded() would catch a block), with nothing written, under both
// preview and apply.
func TestFleet_NonRegularOpencodeConfig_IsThePreflightsRefusal(t *testing.T) {
	rows := []struct {
		name, kind string
		plant      func(t *testing.T, root string)
	}{
		{"a named pipe at opencode.jsonc", "a named pipe", func(t *testing.T, root string) {
			if err := os.Remove(filepath.Join(root, fleetOpencodeConfig)); err != nil {
				t.Fatal(err)
			}
			mkfifo(t, filepath.Join(root, fleetOpencodeConfig))
		}},
		{"a symbolic link at opencode.jsonc", "a symbolic link", func(t *testing.T, root string) {
			// The link's target is a named pipe: a reader that FOLLOWS the
			// link blocks on it; the inspect-first reader opens nothing.
			fifo := filepath.Join(t.TempDir(), "opencode-target.fifo")
			mkfifo(t, fifo)
			if err := os.Remove(filepath.Join(root, fleetOpencodeConfig)); err != nil {
				t.Fatal(err)
			}
			symlinkOrSkip(t, fifo, filepath.Join(root, fleetOpencodeConfig))
		}},
	}
	for _, row := range rows {
		for _, verb := range []string{fleetVerbPreview, fleetVerbApply} {
			t.Run(verb+" over "+row.name, func(t *testing.T) {
				f := newFleetFixture(t)
				fleetWriteAllowlist(t, f.xdg, fleetAllowlistJSON(fleetEntry(f.a)))
				row.plant(t, f.a)
				before := fleetTreeDigest(t, f.a)

				var out string
				var err error
				bounded(t, "fleet "+verb+" over "+row.name, func() {
					out, err = executeCapture(t, []string{"fleet", verb})
				})
				fleetAssertSilentNonZero(t, err, out)
				line := fleetRepoLine(out, f.a)
				for _, want := range []string{"status=refused", "restart=-"} {
					if !strings.Contains(line, want) {
						t.Errorf("must report %s: %q", want, line)
					}
				}
				for _, want := range []string{fleetOpencodeConfig + " is " + row.kind + ", not a regular file", "nothing was written", "Remove or move it aside by hand"} {
					if !strings.Contains(out, want) {
						t.Errorf("the refusal must be the preflight's own, stating %q:\n%s", want, out)
					}
				}
				if strings.Contains(out, "live writes landed") || strings.Contains(out, fleetRestartGuidance) {
					t.Errorf("a refusal before any write carries no restart notice:\n%s", out)
				}
				if got := fleetTreeDigest(t, f.a); got != before {
					t.Errorf("a refused repository must be byte-identical afterwards")
				}
			})
		}
	}
}

// TestFleet_RefusedSelectorRefs_AreNamedAndNeverRead (root 4): a preserved
// opencode.jsonc naming a traversal selector, an absolute reference, and a
// symlinked-parent escape — one to a location that must never be CREATED
// outside the repository, and one to a NAMED PIPE outside it. Every fleet
// run is under bounded, so the pipe observes the read half: an open through
// the escape would block and fail the test. The sentinel and the escape
// target observe the write half only (a write would show; a read would not).
// Under preview and under apply alike nothing is read or written outside the
// repository, and every refused reference is named with its rule on stdout.
func TestFleet_RefusedSelectorRefs_AreNamedAndNeverRead(t *testing.T) {
	f := newFleetFixture(t)
	home := t.TempDir() // a scratch stand-in for everything outside the repository
	sentinel := filepath.Join(home, "sentinel.txt")
	if err := os.WriteFile(sentinel, []byte("outside the repository; must stay byte-identical\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	symlinkOrSkip(t, home, filepath.Join(f.a, filepath.FromSlash(agentModelDirRel), "escape"))
	target := filepath.Join(home, "created-by-escape")
	// A named pipe outside the repository, reached through the linked parent:
	// a read of the escaping reference would open it and block.
	pipe := filepath.Join(home, "escape-pipe")
	mkfifo(t, pipe)
	rel, err := filepath.Rel(filepath.Join(f.a, filepath.FromSlash(agentModelDirRel)), target)
	if err != nil || !strings.HasPrefix(filepath.ToSlash(rel), "../") {
		t.Fatalf("the fixture needs the outside location reachable by a relative path: %v (%s)", err, rel)
	}
	writeOwnershipOverrides(t, f.a, map[string]string{opencodeJSONCRel: string(ownership.ClassProjectOwned)})
	cfg := filepath.Join(f.a, fleetOpencodeConfig)
	body := string(mustRead(t, cfg)) + "\n// kept by hand: {file:./" + agentModelDirRel + "/" + filepath.ToSlash(rel) + "} {file:" + target + "} {file:./" + agentModelDirRel + "/escape/" + filepath.Base(target) + "} {file:./" + agentModelDirRel + "/escape/" + filepath.Base(pipe) + "}\n"
	if err := os.WriteFile(cfg, []byte(body), 0o644); err != nil {
		t.Fatal(err)
	}
	fleetWriteAllowlist(t, f.xdg, fleetAllowlistJSON(fleetEntry(f.a)))
	sentinelBefore := fleetSha256(t, sentinel)
	wantRejected := []string{
		"{file:" + target + "} (it is an absolute path)",
		"{file:./" + agentModelDirRel + "/" + filepath.ToSlash(rel) + "} (its path contains a \"..\" segment)",
		"{file:./" + agentModelDirRel + "/escape/" + filepath.Base(pipe) + "} (its parent directory is a symbolic link to a location outside the repository)",
		"{file:./" + agentModelDirRel + "/escape/" + filepath.Base(target) + "} (its parent directory is a symbolic link to a location outside the repository)",
	}
	sort.Strings(wantRejected)
	for _, verb := range []string{fleetVerbPreview, fleetVerbApply} {
		t.Run(verb, func(t *testing.T) {
			var out string
			var err error
			// bounded: a read through the escape would open the pipe and
			// block — the read half of the proof.
			bounded(t, "fleet "+verb+" over escaping selector references", func() {
				out, err = executeCapture(t, []string{"fleet", verb})
			})
			if err != nil {
				t.Fatalf("%s must complete (the refused references are skipped): %v\n%s", verb, err, out)
			}
			// The write half: nothing was created or changed outside.
			if _, serr := os.Lstat(target); serr == nil {
				t.Errorf("a refused reference created a file outside the repository")
			}
			if got := fleetSha256(t, sentinel); got != sentinelBefore {
				t.Errorf("the sentinel outside the repository changed (something wrote outside)")
			}
			var rejected []string
			for _, line := range strings.Split(out, "\n") {
				if rest, ok := strings.CutPrefix(line, "  rejected: "); ok {
					rejected = append(rejected, strings.TrimSuffix(rest, " — not read, not created"))
				}
			}
			sort.Strings(rejected)
			if got := strings.Join(rejected, "\n"); got != strings.Join(wantRejected, "\n") {
				t.Errorf("the rejected list on stdout:\n%s\nwant:\n%s", got, strings.Join(wantRejected, "\n"))
			}
			for _, want := range wantRejected {
				if !strings.Contains(out, "  rejected: "+want+" — not read, not created\n") {
					t.Errorf("stdout must name the refused reference %q:\n%s", want, out)
				}
			}
			// The restart guidance never carries a refused reference (nothing
			// read it).
			if guidance := fleetGuidanceLine(out, f.a); strings.Contains(guidance, "escape/") {
				t.Errorf("a refused reference must not be tracked: %q", guidance)
			}
		})
	}
}

// TestFleet_TildeSpelledPaths_NeverDiscloseTheHomeDirectory (S3): with the
// allowlist under a ~-spelled HOME, a stale source checkout (whose detail
// carries the resolved corpus root) and a repository that fails on the live
// apply (whose error carries the resolved repository root) both report by
// their allowlist spelling: no output carries the home directory. The
// failure of the second repository is its lineage record that cannot be
// persisted — a directory at its path, planted through the apply's test
// seam after the destination preflight — because the seam's own error
// carries the resolved path that has to be masked.
func TestFleet_TildeSpelledPaths_NeverDiscloseTheHomeDirectory(t *testing.T) {
	fleetIsolate(t) // the shared-base guard
	home := t.TempDir()
	t.Setenv("XDG_CONFIG_HOME", "")
	t.Setenv("HOME", home)
	// With XDG_CONFIG_HOME unset the user-level base is $HOME/.config.
	base := filepath.Join(home, ".config")
	a := filepath.Join(home, "repos", "a")
	b := filepath.Join(home, "repos", "b")
	for _, d := range []string{base, a, b} {
		fleetMkdir(t, d)
	}
	writeUserRoster(t, base, fleetUserDeclA)
	adoptRoster(t, a, "", "review_roster:\n  mode: inherit\n")
	writeCorpusGo(t, a)
	fleetMkdir(t, filepath.Join(a, "templates", "core")) // empty: every embedded path is missing on disk
	adoptRoster(t, b, "", "review_roster:\n  mode: inherit\n")
	armPersistenceFault(t, b, lineage.FilePath(b))
	fleetWriteAllowlist(t, base, fleetAllowlistJSON(fleetEntry("~/repos/a"), fleetEntry("~/repos/b")))

	for _, verb := range []string{fleetVerbList, fleetVerbPreview, fleetVerbApply} {
		t.Run(verb, func(t *testing.T) {
			var out string
			var err error
			bounded(t, "fleet "+verb+" with ~-spelled paths", func() {
				out, err = executeCapture(t, []string{"fleet", verb})
			})
			// list is non-zero (a stale source checkout is incompatible), apply
			// is non-zero (a stale source checkout is refused, b fails on the
			// live apply), preview continues past both and exits 0.
			if wantFail := verb != fleetVerbPreview; (err != nil) != wantFail {
				t.Fatalf("%s: exit failure = %v, want %v:\n%s", verb, err, wantFail, out)
			}
			if strings.Contains(out, home) {
				t.Errorf("%s: the home directory leaked into the output:\n%s", verb, out)
			}
			// The reasons are still there, spelled by the allowlist.
			for _, want := range []string{"~/repos/a", "~/repos/b"} {
				if !strings.Contains(out, want) {
					t.Errorf("%s: the output must name %q:\n%s", verb, want, out)
				}
			}
			// The stale detail embeds the resolved corpus root; it is masked.
			for _, want := range []string{"source checkout: the binary's embedded corpus", "embedded corpus differs from ~/repos/a/templates/core"} {
				if !strings.Contains(out, want) {
					t.Errorf("%s: the stale detail must be masked to the allowlist spelling, %q:\n%s", verb, want, out)
				}
			}
			if verb == fleetVerbApply && !strings.Contains(out, "reason: stale-source-checkout: ") {
				t.Errorf("%s: apply must refuse the stale source checkout by name:\n%s", verb, out)
			}
			// The persistence failure's error carries the resolved repository
			// root; it must be masked to the allowlist spelling like every
			// other path.
			for _, want := range []string{"seam: apply: write lineage", "~/repos/b/" + lineage.DirName + "/" + lineage.FileName} {
				if verb == fleetVerbApply && !strings.Contains(out, want) {
					t.Errorf("%s: the failure reason must be masked to the allowlist spelling, %q:\n%s", verb, want, out)
				}
			}
		})
	}
}

// TestFleet_Apply_FailureBeforeAnyWrites_RestartNo (S4): a live-apply error
// raised BEFORE any write (here after a no-op seam apply: the post-apply
// document materialization fails on a steady-state repository) is failed
// with restart=no, no restart notice, and a byte-identical tree. The fault
// — a directory at the context document's path — is planted through the
// apply's test seam, after the destination preflight (a directory standing
// there before the run is refused with zero writes, its own test above);
// the tree the run continues from is the one right after the plant, and
// THAT tree must come out of the run byte-identical.
func TestFleet_Apply_FailureBeforeAnyWrites_RestartNo(t *testing.T) {
	xdg := fleetIsolate(t)
	root := fleetHealthyRepo(t, xdg)
	fleetWriteAllowlist(t, xdg, fleetAllowlistJSON(fleetEntry(root)))
	if out, err := executeCapture(t, []string{"fleet", "apply"}); err != nil {
		t.Fatalf("first apply: %v\n%s", err, out)
	}
	_, planted := fleetArmDocDirFault(t, root)

	out, err := executeCapture(t, []string{"fleet", "apply"})
	fleetAssertSilentNonZero(t, err, out)
	if *planted == "" {
		t.Fatalf("fixture guard: the fault must be planted on the live apply:\n%s", out)
	}
	line := fleetRepoLine(out, root)
	for _, want := range []string{"status=failed", "restart=no"} {
		if !strings.Contains(line, want) {
			t.Errorf("a failure before any write must report %s: %q", want, line)
		}
	}
	for _, forbidden := range []string{"live writes landed", fleetRestartGuidance} {
		if strings.Contains(out, forbidden) {
			t.Errorf("a failure before any write carries no restart notice (%q):\n%s", forbidden, out)
		}
	}
	if !strings.Contains(out, "materialize always-on context docs") {
		t.Errorf("the reason must name the failure:\n%s", out)
	}
	if got := fleetTreeDigest(t, root); got != *planted {
		t.Errorf("a failure before any write must leave the tree byte-identical")
	}
}

// TestFleet_Apply_SelectorOnlyChange_IsUpdated (S5): a change confined to a
// path the update path writes AFTER the seam apply — a seeded agent-model
// selector the operator removed — is reported as updated with the restart
// the selector requires; the clean rerun behind it is unchanged.
func TestFleet_Apply_SelectorOnlyChange_IsUpdated(t *testing.T) {
	xdg := fleetIsolate(t)
	root := fleetHealthyRepo(t, xdg)
	fleetWriteAllowlist(t, xdg, fleetAllowlistJSON(fleetEntry(root)))
	if out, err := executeCapture(t, []string{"fleet", "apply"}); err != nil {
		t.Fatalf("first apply: %v\n%s", err, out)
	}
	selector := filepath.Join(root, filepath.FromSlash(agentModelDirRel), "build")
	if !isRegularEntry(selector) {
		t.Fatalf("the fixture must carry the seeded selector %s", filepath.Base(selector))
	}
	if err := os.Remove(selector); err != nil {
		t.Fatal(err)
	}

	out, err := executeCapture(t, []string{"fleet", "apply"})
	if err != nil {
		t.Fatalf("apply after a selector-only change: %v\n%s", err, out)
	}
	line := fleetRepoLine(out, root)
	for _, want := range []string{"status=updated", "restart=required"} {
		if !strings.Contains(line, want) {
			t.Errorf("a selector-only change is updated with a required restart: %q", line)
		}
	}
	const wantTrigger = agentModelDirRel + "/build"
	if guidance := fleetGuidanceLine(out, root); !strings.Contains(guidance, wantTrigger) {
		t.Errorf("the restart guidance must name the re-seeded selector: %q", guidance)
	}
	if !strings.Contains(out, "fleet apply summary: total=1 updated=1 unchanged=0 skipped=0 refused=0 failed=0 incomplete=0\n") {
		t.Errorf("summary line:\n%s", out)
	}
	info, err := os.Stat(selector)
	if err != nil || !info.Mode().IsRegular() || info.Size() != 0 {
		t.Errorf("the selector must be re-seeded as an empty file: %v", err)
	}
	// Exactly ONE trigger: the re-seeded selector and nothing else.
	if guidance := fleetGuidanceLine(out, root); strings.Count(guidance, agentModelDirRel+"/") != 1 || strings.Contains(guidance, ", ") {
		t.Errorf("the restart guidance must carry the selector as its only trigger: %q", guidance)
	}

	out, err = executeCapture(t, []string{"fleet", "apply"})
	if err != nil {
		t.Fatalf("clean rerun: %v\n%s", err, out)
	}
	if line = fleetRepoLine(out, root); !strings.Contains(line, "status=unchanged") || !strings.Contains(line, "restart=no") {
		t.Errorf("a clean rerun must report unchanged / restart=no: %q", line)
	}
}

// --- preview accounts for the selector seeds (bundle 1, F08) ---------------------

// fleetDryRun runs the update path's dry-run on root and returns what it says
// about the LIVE run: the seam plan's own writes (the report's) and the
// agent-model selectors the seeder would create (executeRepoUpdate's second
// value on a dry-run). Nothing else is predicted — the composed AGENTS.md and
// the context documents are not — and a dry-run writes nothing.
func fleetDryRun(t *testing.T, root string) (plan, wouldSeed []string) {
	t.Helper()
	var buf, diag bytes.Buffer
	report, wouldSeed, err := executeRepoUpdate(repoUpdateOptions{Target: root, Out: &buf, DryRun: true, CohortDiagOut: &diag})
	if err != nil {
		t.Fatalf("dry-run update: %v\n%s%s", err, buf.String(), diag.String())
	}
	return fleetWrittenPaths(report), wouldSeed
}

// fleetSamePaths compares two path lists by content and order (nil and empty
// are the same list).
func fleetSamePaths(a, b []string) bool {
	return strings.Join(a, "\n") == strings.Join(b, "\n")
}

// fleetTokens returns the status= and restart= values of a REPO line ("" when
// the line carries the field not at all).
func fleetTokens(repoLine string) (status, restart string) {
	for _, field := range strings.Fields(repoLine) {
		if v, ok := strings.CutPrefix(field, "status="); ok {
			status = v
		} else if v, ok := strings.CutPrefix(field, "restart="); ok {
			restart = v
		}
	}
	return status, restart
}

// TestFleet_Preview_MissingSelector_AgreesWithApply (F08) is the regression:
// an up-to-date repository with ONE referenced selector missing. The seam's
// dry-run plan sees nothing of it (the selector is seeded AFTER the seam
// apply), so the preview used to say restart=no and the apply then reported
// updated with restart=required. Now the update path's dry-run returns the
// selector the seeder will create, the preview decides on it, and the two
// agree on this write: would-change / updated, and a restart in both (the
// preview's token is `likely`, the apply's `required` — the documented
// machine contract of each verb). The preview still writes nothing.
func TestFleet_Preview_MissingSelector_AgreesWithApply(t *testing.T) {
	xdg := fleetIsolate(t)
	root := fleetHealthyRepo(t, xdg)
	fleetWriteAllowlist(t, xdg, fleetAllowlistJSON(fleetEntry(root)))
	if out, err := executeCapture(t, []string{"fleet", "apply"}); err != nil {
		t.Fatalf("baseline apply: %v\n%s", err, out)
	}
	const selectorRel = agentModelDirRel + "/build"
	selector := filepath.Join(root, filepath.FromSlash(selectorRel))
	if !isRegularEntry(selector) {
		t.Fatalf("the fixture must carry the seeded selector %s", selectorRel)
	}
	if err := os.Remove(selector); err != nil {
		t.Fatal(err)
	}

	// The dry-run names exactly the re-seeded selector, on top of a seam plan
	// that carries no restart-relevant write.
	plan, wouldSeed := fleetDryRun(t, root)
	if !fleetSamePaths(wouldSeed, []string{selectorRel}) {
		t.Errorf("the dry-run must name exactly the re-seeded selector; got %q", wouldSeed)
	}
	if containsString(plan, selectorRel) {
		t.Errorf("the selector is seeded after the seam apply, not by the seam plan; plan %q", plan)
	}

	before := fleetTreeDigest(t, root)
	out, err := executeCapture(t, []string{"fleet", "preview"})
	if err != nil {
		t.Fatalf("preview: %v\n%s", err, out)
	}
	if line := fleetRepoLine(out, root); !strings.Contains(line, "status=would-change") || !strings.Contains(line, "restart=likely") {
		t.Errorf("preview must announce the change and the restart it requires: %q", line)
	}
	if !strings.Contains(out, "fleet preview summary: total=1 would-change=1 unchanged=0 skipped=0 refused=0 failed=0 incomplete=0\n") {
		t.Errorf("summary line:\n%s", out)
	}
	if strings.Contains(out, fleetRestartGuidance) {
		t.Errorf("restart guidance belongs to apply only:\n%s", out)
	}
	if got := fleetTreeDigest(t, root); got != before {
		t.Errorf("preview must write nothing (the selector stays absent)")
	}

	out, err = executeCapture(t, []string{"fleet", "apply"})
	if err != nil {
		t.Fatalf("apply: %v\n%s", err, out)
	}
	if line := fleetRepoLine(out, root); !strings.Contains(line, "status=updated") || !strings.Contains(line, "restart=required") {
		t.Errorf("apply must report updated with the restart the preview announced: %q", line)
	}
	if guidance := fleetGuidanceLine(out, root); !strings.Contains(guidance, selectorRel) {
		t.Errorf("the restart guidance must name the re-seeded selector: %q", guidance)
	}
	if !strings.Contains(out, "fleet apply summary: total=1 updated=1 unchanged=0 skipped=0 refused=0 failed=0 incomplete=0\n") {
		t.Errorf("summary line:\n%s", out)
	}
	if !isRegularEntry(selector) {
		t.Errorf("the apply must re-seed the selector")
	}
	// Steady again: nothing is left to seed.
	if _, left := fleetDryRun(t, root); len(left) != 0 {
		t.Errorf("after the apply the dry-run must name no selector; got %q", left)
	}
}

// TestFleet_PreviewAndApply_AgreeOnSelectorSeeds (F08): the selector seed of
// the table, beside two rows that name no selector — a managed-only change
// and a steady repository. For each scenario, on a repository that was up to
// date:
//
//   - the dry-run names exactly the selectors the live run will seed;
//   - the preview reports the expected status and restart and leaves the
//     tree byte-identical;
//   - the apply reports the expected status and restart;
//   - the two agree on what the preview covers: a restart is announced by
//     the preview (likely) exactly when the apply requires one, an updated
//     apply was announced as would-change, and an unchanged preview is
//     followed by an unchanged apply;
//   - every selector the apply REALLY seeded was named by the dry-run, and
//     every named selector was really seeded.
//
// The agreement holds for these rows only. The preview does NOT predict the
// composed AGENTS.md or the context documents (see README.agent.md, `fleet
// preview`): a repository whose only change is one of them is not a row.
//
// One status asymmetry is standing and documented, not new: the plan counts
// the armed merge of the profile as a write even when its bytes equal the
// live file, so a steady repository previews as would-change and applies as
// unchanged.
func TestFleet_PreviewAndApply_AgreeOnSelectorSeeds(t *testing.T) {
	selectorRel := agentModelDirRel + "/build"

	removeSelector := func(t *testing.T, root string) {
		t.Helper()
		if err := os.Remove(filepath.Join(root, filepath.FromSlash(selectorRel))); err != nil {
			t.Fatalf("remove the selector: %v", err)
		}
	}

	rows := []struct {
		name string
		// change is the scenario, applied to a repository that is up to date.
		change    func(t *testing.T, xdg, root string)
		wouldSeed []string // the selectors the dry-run must name
		preview   string   // preview's status / restart
		previewR  string
		apply     string // apply's status / restart
		applyR    string
	}{
		{
			name: "selector only", change: func(t *testing.T, _, root string) { removeSelector(t, root) },
			wouldSeed: []string{selectorRel},
			preview:   fleetStatusWouldChange, previewR: fleetRestartLikely,
			apply: fleetStatusUpdated, applyR: fleetRestartRequired,
		},
		{
			name: "managed only", change: func(t *testing.T, xdg, _ string) {
				writeUserRoster(t, xdg, fleetUserDeclB) // opencode.jsonc and the roster artifact, both by the seam plan
			},
			wouldSeed: nil,
			preview:   fleetStatusWouldChange, previewR: fleetRestartLikely,
			apply: fleetStatusUpdated, applyR: fleetRestartRequired,
		},
		{
			name: "steady", change: func(*testing.T, string, string) {},
			wouldSeed: nil,
			preview:   fleetStatusWouldChange, previewR: fleetRestartNo, // the standing armed merge of the profile
			apply: fleetStatusUnchanged, applyR: fleetRestartNo,
		},
	}

	for _, row := range rows {
		t.Run(row.name, func(t *testing.T) {
			xdg := fleetIsolate(t)
			writeUserRoster(t, xdg, fleetUserDeclA)
			root := fleetHealthyRepo(t, xdg)
			fleetWriteAllowlist(t, xdg, fleetAllowlistJSON(fleetEntry(root)))
			// Up to date: the first apply of a fresh fixture always lands one
			// overwrite (the install leaves a file the update path renders
			// differently); the one behind it must change nothing.
			for i := 0; i < 2; i++ {
				out, err := executeCapture(t, []string{"fleet", "apply"})
				if err != nil {
					t.Fatalf("baseline apply %d: %v\n%s", i+1, err, out)
				}
				if i == 1 {
					if line := fleetRepoLine(out, root); !strings.Contains(line, "status=unchanged") {
						t.Fatalf("fixture guard: the second baseline apply must leave the repository up to date: %q", line)
					}
				}
			}
			row.change(t, xdg, root)

			// The dry-run, straight from the update path.
			plan, wouldSeed := fleetDryRun(t, root)
			if !fleetSamePaths(wouldSeed, row.wouldSeed) {
				t.Errorf("the dry-run names %q, want %q", wouldSeed, row.wouldSeed)
			}
			// Every selector path the live run may touch: the named ones and
			// those of the post-apply tracking set, digested before the preview.
			listed, _ := updatePostApplyPaths(root)
			beforeBytes := map[string]string{}
			for _, rel := range fleetUnion(listed, wouldSeed) {
				if strings.HasPrefix(rel, agentModelDirRel+"/") {
					beforeBytes[rel] = fleetDigestEntry(root, rel)
				}
			}

			// The preview: tokens, and nothing written.
			var out string
			var err error
			before := fleetTreeDigest(t, root)
			out, err = executeCapture(t, []string{"fleet", "preview"})
			if err != nil {
				t.Fatalf("preview: %v\n%s", err, out)
			}
			pLine := fleetRepoLine(out, root)
			if pLine == "" {
				t.Fatalf("preview must report the repository:\n%s", out)
			}
			pStatus, pRestart := fleetTokens(pLine)
			if pStatus != row.preview || pRestart != row.previewR {
				t.Errorf("preview: status=%s restart=%s, want status=%s restart=%s", pStatus, pRestart, row.preview, row.previewR)
			}
			if got := fleetTreeDigest(t, root); got != before {
				t.Errorf("preview must leave the tree byte-identical")
			}
			if strings.Contains(out, fleetRestartGuidance) {
				t.Errorf("restart guidance belongs to apply only:\n%s", out)
			}

			// The apply.
			out, err = executeCapture(t, []string{"fleet", "apply"})
			if err != nil {
				t.Fatalf("apply: %v\n%s", err, out)
			}
			aLine := fleetRepoLine(out, root)
			if aLine == "" {
				t.Fatalf("apply must report the repository:\n%s", out)
			}
			aStatus, aRestart := fleetTokens(aLine)
			if aStatus != row.apply || aRestart != row.applyR {
				t.Errorf("apply: status=%s restart=%s, want status=%s restart=%s", aStatus, aRestart, row.apply, row.applyR)
			}

			// The agreement.
			if (row.previewR == fleetRestartLikely) != (row.applyR == fleetRestartRequired) || (row.previewR == fleetRestartNo) != (row.applyR == fleetRestartNo) {
				t.Errorf("fixture guard: the scenario's own expectations disagree on the restart (preview %s, apply %s)", row.previewR, row.applyR)
			}
			if aStatus == fleetStatusUpdated && pStatus != fleetStatusWouldChange {
				t.Errorf("an updated apply must be announced by a would-change preview; preview status=%s", pStatus)
			}
			if pStatus == fleetStatusUnchanged && aStatus != fleetStatusUnchanged {
				t.Errorf("an unchanged preview must be followed by an unchanged apply; apply status=%s", aStatus)
			}

			// The dry-run against what the apply REALLY seeded.
			for rel, beforeDigest := range beforeBytes {
				changed := fleetDigestEntry(root, rel) != beforeDigest
				switch {
				case containsString(wouldSeed, rel) && !changed:
					t.Errorf("the preview promised %s, but the apply did not seed it", rel)
				case changed && !containsString(wouldSeed, rel) && !containsString(plan, rel):
					t.Errorf("the apply changed %s, which the preview did not account for (named %q, plan %q)", rel, wouldSeed, plan)
				}
			}
			// Steady again: nothing is left to seed, whatever now exists.
			if _, left := fleetDryRun(t, root); len(left) != 0 {
				t.Errorf("after the apply the dry-run must name no selector; got %q", left)
			}
		})
	}
}

// TestFleet_Apply_SymlinkedMissionSource_TracksComposedAgentsMd (F09): the
// mission source is a symbolic link to a regular file kept elsewhere in the
// repository (a dotfiles layout). The composer follows the link and writes
// AGENTS.md; the fleet's tracked set used to demand a regular file by Lstat
// and left the composed file outside it, so a change confined to AGENTS.md
// reported unchanged. Now the tracking condition IS the composer's write
// predicate (agentsMdWillBeComposed): AGENTS.md is listed as a post-apply
// path, and the apply reports updated. (`fleet preview` does not predict the
// composition — see README.agent.md — so the preview is not under test here.)
func TestFleet_Apply_SymlinkedMissionSource_TracksComposedAgentsMd(t *testing.T) {
	xdg := fleetIsolate(t)
	root := fleetHealthyRepo(t, xdg)
	fleetWriteAllowlist(t, xdg, fleetAllowlistJSON(fleetEntry(root)))
	if out, err := executeCapture(t, []string{"fleet", "apply"}); err != nil {
		t.Fatalf("baseline apply: %v\n%s", err, out)
	}
	// The composer needs both sources; neither ships in a default install.
	// The mission source is a symbolic link to a regular file kept elsewhere
	// in the repository (a dotfiles layout), spelled relative to the link.
	real := filepath.Join(root, "docs", "AGENTS.mission.md")
	mustWrite(t, filepath.Join(root, filepath.FromSlash(agentsCoreRel)), "# Core Rules\n")
	mustWrite(t, real, "# Mission\n\nFirst revision.\n")
	mission := filepath.Join(root, filepath.FromSlash(agentsMissionRel))
	symlinkOrSkip(t, filepath.Join("..", "docs", "AGENTS.mission.md"), mission)

	// AGENTS.md is tracked as soon as the mission source resolves to a
	// regular file through the link.
	listed, _ := updatePostApplyPaths(root)
	if !containsString(listed, composedAgentsRel) {
		t.Errorf("a symlinked mission source must put the composed AGENTS.md into the tracked set; got %q", listed)
	}

	// The first apply composes AGENTS.md through the link.
	out, err := executeCapture(t, []string{"fleet", "apply"})
	if err != nil {
		t.Fatalf("apply with a symlinked mission source: %v\n%s", err, out)
	}
	agentsMd := filepath.Join(root, composedAgentsRel)
	if line := fleetRepoLine(out, root); !strings.Contains(line, "status=updated") || !strings.Contains(line, "restart=no") {
		t.Errorf("a first composition is updated without a restart: %q", line)
	}
	first := fleetSha256(t, agentsMd)
	if body := string(mustRead(t, agentsMd)); !strings.Contains(body, "First revision.") {
		t.Errorf("AGENTS.md must be composed from the mission source the link points at")
	}

	// The edit, through the real file: AGENTS.md is the ONLY change.
	mustWrite(t, real, "# Mission\n\nSecond revision.\n")

	out, err = executeCapture(t, []string{"fleet", "apply"})
	if err != nil {
		t.Fatalf("apply after the mission edit: %v\n%s", err, out)
	}
	if line := fleetRepoLine(out, root); !strings.Contains(line, "status=updated") || !strings.Contains(line, "restart=no") {
		t.Errorf("a change confined to the recomposed AGENTS.md must report updated (it used to report unchanged): %q", line)
	}
	if !strings.Contains(out, "fleet apply summary: total=1 updated=1 unchanged=0 skipped=0 refused=0 failed=0 incomplete=0\n") {
		t.Errorf("summary line:\n%s", out)
	}
	if got := fleetSha256(t, agentsMd); got == first || !strings.Contains(string(mustRead(t, agentsMd)), "Second revision.") {
		t.Errorf("AGENTS.md must be recomposed from the edited mission source")
	}
	if strings.Contains(out, fleetRestartGuidance) {
		t.Errorf("no OpenCode input changed, so no restart is required:\n%s", out)
	}
}

// --- the incomplete outcome (bundle 1, F06) --------------------------------------

// TestFleet_Apply_IncompleteGeneration_IsReportedThroughTheRootCommand (F06):
// a live apply whose report says the generation did NOT fully apply — one
// managed write failed after the others landed — is status=incomplete: never
// updated or unchanged, and not failed either (the seam returned its report
// with a nil error). Lineage was not advanced, so the prior lineage is the
// standing authority. The restart is decided by the bytes that REALLY
// changed, exactly as for an updated repository: required when the writes
// that landed are OpenCode inputs, no when nothing but the failing write was
// planned. The run keeps going under --keep-going (also the default), stops
// under --fail-fast, and exits non-zero.
//
// The fault: a DIRECTORY at the standing armed merge's path — the profile,
// which every apply plans to write and no restart depends on — planted by
// the apply's test seam after the destination preflight (which would refuse
// such an entry standing there, with zero writes). No permission bits are
// involved, so the regression runs for any uid, as root too.
func TestFleet_Apply_IncompleteGeneration_IsReportedThroughTheRootCommand(t *testing.T) {
	const reason = "one or more live writes failed; lineage was NOT advanced (the prior lineage is the standing authority). Fix the failing write and re-run"
	const faultRel = harnessProfileName
	const summaryIncomplete = " incomplete=1\n"

	// twoUpToDate returns two healthy repositories, a first and e second on
	// the allowlist, both brought up to date under the user-level
	// declaration A.
	twoUpToDate := func(t *testing.T) (xdg, a, e string) {
		t.Helper()
		xdg = fleetIsolate(t)
		writeUserRoster(t, xdg, fleetUserDeclA)
		a, e = fleetHealthyRepo(t, xdg), fleetHealthyRepo(t, xdg)
		fleetWriteAllowlist(t, xdg, fleetAllowlistJSON(fleetEntry(a), fleetEntry(e)))
		if out, err := executeCapture(t, []string{"fleet", "apply"}); err != nil {
			t.Fatalf("baseline apply: %v\n%s", err, out)
		}
		return xdg, a, e
	}

	t.Run("real writes landed: the restart they require, and the run keeps going", func(t *testing.T) {
		xdg, a, e := twoUpToDate(t)
		lineageBefore := fleetSha256(t, lineage.FilePath(a))
		writeUserRoster(t, xdg, fleetUserDeclB) // the operator's edit: both repositories are behind
		hookBefore := seamApplyFaultHook
		restore := armPersistenceFault(t, a, filepath.Join(a, filepath.FromSlash(faultRel)))

		// The seam's own warning goes to the process stderr (it bypasses the
		// command's writers), so the run is made under captureStderr.
		var out, stderr string
		var err error
		stderr = captureStderr(t, func() { out, err = executeCapture(t, []string{"fleet", "apply", "--keep-going"}) })
		fleetAssertSilentNonZero(t, err, out)

		aLine := fleetRepoLine(out, a)
		if aLine == "" {
			t.Fatalf("the incomplete repository must be reported:\n%s", out)
		}
		if status, restart := fleetTokens(aLine); status != fleetStatusIncomplete || restart != fleetRestartRequired {
			t.Errorf("status=%s restart=%s, want status=%s restart=%s", status, restart, fleetStatusIncomplete, fleetRestartRequired)
		}
		if !strings.Contains(out, "  reason: "+reason+"\n") {
			t.Errorf("the reason must state the standing authority and the remedy:\n%s", out)
		}
		// The seam's own warning goes to the process stderr (it bypasses the
		// command's writers), so it is captured there.
		for _, want := range []string{"seam: warning: generation did not fully apply", "1 live write(s) failed (" + faultRel + ")"} {
			if !strings.Contains(stderr, want) {
				t.Errorf("the seam's own warning must be printed, naming the failed write %q:\n%s", want, stderr)
			}
		}
		// The restart is the one the REAL byte changes require: opencode.jsonc
		// and the roster artifact were overwritten for real. The failed
		// profile write is neither a trigger nor a real change.
		guidance := fleetGuidanceLine(out, a)
		for _, want := range []string{fleetOpencodeConfig, resolver.RosterArtifactRelPath} {
			if !strings.Contains(guidance, want) {
				t.Errorf("the restart guidance must name the writes that landed (%s): %q", want, guidance)
			}
		}
		if strings.Contains(guidance, faultRel) {
			t.Errorf("the failed write is not a restart trigger: %q", guidance)
		}
		if got := string(mustBlock(t, readAgentBlocks(t, a), "commit-reviewer-a").Model); got != `"user/model-b"` {
			t.Errorf("the writes that landed are real; model = %s", got)
		}
		if got := fleetSha256(t, lineage.FilePath(a)); got != lineageBefore {
			t.Errorf("lineage must NOT advance on an incomplete generation (the prior lineage is the standing authority)")
		}
		// --keep-going: the next repository still ran, and is updated.
		eLine := fleetRepoLine(out, e)
		if status, restart := fleetTokens(eLine); status != fleetStatusUpdated || restart != fleetRestartRequired {
			t.Errorf("--keep-going must carry on to the next repository: status=%s restart=%s", status, restart)
		}
		if fleetGuidanceLine(out, e) == "" {
			t.Errorf("the next repository's restart must be guided:\n%s", out)
		}
		if !strings.Contains(out, "fleet apply summary: total=2 updated=1 unchanged=0 skipped=0 refused=0 failed=0"+summaryIncomplete) {
			t.Errorf("summary line:\n%s", out)
		}
		// The remedy works: fix the failing write (disarm the fault, put the
		// profile back) and re-run — the generation completes: no incomplete
		// line, the repository is unchanged (the edit had landed), exit 0.
		restore()
		seamApplyFaultHook = hookBefore
		stderr = captureStderr(t, func() { out, err = executeCapture(t, []string{"fleet", "apply"}) })
		if err != nil {
			t.Fatalf("rerun after the fix: %v\n%s", err, out)
		}
		for _, forbidden := range []string{"status=incomplete", "incomplete=1"} {
			if strings.Contains(out, forbidden) {
				t.Errorf("the rerun must complete the generation; output carries %q:\n%s", forbidden, out)
			}
		}
		if strings.Contains(stderr, "did not fully apply") {
			t.Errorf("the rerun must complete the generation; stderr:\n%s", stderr)
		}
		if status, restart := fleetTokens(fleetRepoLine(out, a)); status != fleetStatusUnchanged || restart != fleetRestartNo {
			t.Errorf("the rerun must report the repository unchanged / restart=no: status=%s restart=%s", status, restart)
		}
	})

	t.Run("nothing else changed: incomplete with restart=no", func(t *testing.T) {
		_, a, e := twoUpToDate(t)
		lineageBefore := fleetSha256(t, lineage.FilePath(a))
		cfgBefore := fleetSha256(t, filepath.Join(a, fleetOpencodeConfig))
		armPersistenceFault(t, a, filepath.Join(a, filepath.FromSlash(faultRel)))

		out, err := executeCapture(t, []string{"fleet", "apply"})
		fleetAssertSilentNonZero(t, err, out)

		aLine := fleetRepoLine(out, a)
		if status, restart := fleetTokens(aLine); status != fleetStatusIncomplete || restart != fleetRestartNo {
			t.Errorf("status=%s restart=%s, want status=%s restart=%s (no OpenCode input changed)", status, restart, fleetStatusIncomplete, fleetRestartNo)
		}
		if !strings.Contains(out, "  reason: "+reason+"\n") {
			t.Errorf("the reason must state the standing authority and the remedy:\n%s", out)
		}
		if strings.Contains(out, fleetRestartGuidance) {
			t.Errorf("no byte an OpenCode session reads changed, so no restart is required:\n%s", out)
		}
		if got := fleetSha256(t, lineage.FilePath(a)); got != lineageBefore {
			t.Errorf("lineage must NOT advance on an incomplete generation")
		}
		if got := fleetSha256(t, filepath.Join(a, fleetOpencodeConfig)); got != cfgBefore {
			t.Errorf("a steady repository's opencode.jsonc must not change")
		}
		if status, _ := fleetTokens(fleetRepoLine(out, e)); status != fleetStatusUnchanged {
			t.Errorf("the next repository still ran (keep-going is the default): status=%s", status)
		}
		if !strings.Contains(out, "fleet apply summary: total=2 updated=0 unchanged=1 skipped=0 refused=0 failed=0"+summaryIncomplete) {
			t.Errorf("summary line:\n%s", out)
		}
	})

	t.Run("--fail-fast stops at the incomplete repository", func(t *testing.T) {
		xdg, a, e := twoUpToDate(t)
		writeUserRoster(t, xdg, fleetUserDeclB) // e would be updated, were it processed
		eBefore := fleetTreeDigest(t, e)
		armPersistenceFault(t, a, filepath.Join(a, filepath.FromSlash(faultRel)))

		out, err := executeCapture(t, []string{"fleet", "apply", "--fail-fast"})
		fleetAssertSilentNonZero(t, err, out)
		if status, _ := fleetTokens(fleetRepoLine(out, a)); status != fleetStatusIncomplete {
			t.Errorf("status=%s, want status=%s", status, fleetStatusIncomplete)
		}
		if !strings.Contains(out, "fleet apply: stopped at the first refused, failed, or incomplete repository (--fail-fast); 1 of 2 selected repos not processed.\n") {
			t.Errorf("--fail-fast must stop at the incomplete repository:\n%s", out)
		}
		if fleetRepoLine(out, e) != "" || fleetGuidanceLine(out, e) != "" {
			t.Errorf("the repository after the incomplete one must not be processed:\n%s", out)
		}
		if got := fleetTreeDigest(t, e); got != eBefore {
			t.Errorf("--fail-fast must leave the unprocessed repository byte-identical")
		}
		if !strings.Contains(out, "fleet apply summary: total=2 updated=0 unchanged=0 skipped=0 refused=0 failed=0"+summaryIncomplete) {
			t.Errorf("summary line:\n%s", out)
		}
	})
}

// --- the cohort headline coupling (bundle 1, F10) --------------------------------

// TestFleet_WouldRefuseMark_IsTheCohortWritersHeadline (F10): the fleet's
// preview classifier recognizes the diagnostic the cohort writer REALLY
// prints for a would-refuse — built by formatCohortDiagnostic itself, so the
// test does not restate the wording — and nothing else: the live refusal and
// the --allow-broken-cohort framing carry the same evidence without being a
// would-refuse preview, and an unrelated diagnostic is not one either. The
// mark used to be a second copy of the literal string-matched against the
// writer's; it is now the writer's own constant.
func TestFleet_WouldRefuseMark_IsTheCohortWritersHeadline(t *testing.T) {
	c := &cohortCheck{Refuse: []eslink.BrokenEdge{{
		Importer:  ".opencode/plugins/consumer.js",
		Specifier: "./provider.js",
		Provider:  ".opencode/plugins/provider.js",
		Symbol:    "run",
		Reason:    "the required export is absent from the provider's closed surface",
	}}}
	const subject, claim = " for the target", "nothing was written"

	diag := formatCohortDiagnostic(c, cohortModeWouldRefuse, subject, claim)
	if !strings.Contains(diag, fleetWouldRefuseMark) {
		t.Fatalf("the cohort writer's would-refuse diagnostic must carry its own headline %q:\n%s", fleetWouldRefuseMark, diag)
	}
	if got := fleetWouldRefuse(diag); got == "" || !strings.Contains(got, fleetWouldRefuseMark) {
		t.Errorf("the fleet must classify the cohort writer's would-refuse diagnostic as a refusal; got %q", got)
	}
	for _, row := range []struct {
		name string
		mode cohortDiagMode
	}{
		{"the live refusal", cohortModeRefuse},
		{"the --allow-broken-cohort framing", cohortModeOverride},
	} {
		if got := fleetWouldRefuse(formatCohortDiagnostic(c, row.mode, subject, claim)); got != "" {
			t.Errorf("%s is not a would-refuse preview, yet it was classified as one: %q", row.name, got)
		}
	}
	for _, diag := range []string{"", "vh-agent-harness: cohort-link preflight: no broken link\n"} {
		if got := fleetWouldRefuse(diag); got != "" {
			t.Errorf("a diagnostic without a would-refuse must not be classified; got %q", got)
		}
	}
}
