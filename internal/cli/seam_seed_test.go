package cli

// seam_seed_test.go — the {file:} selector-reference validator (fileRefRel)
// and the seeder that consumes it (seedAgentModelDefaults).
//
// opencode.jsonc is a PRESERVED file in two states — project_owned by an
// override, or unknown-baseline before its origin entry exists — so its
// references are consumer input. A reference that would leave the repository
// (a ".." segment, an absolute path, a parent that is a symbolic link to a
// location outside it) must be refused by every reader and creator of
// selectors: nothing is read for it and nothing is created. Every fixture
// lives under t.TempDir(); the "home" below is a scratch stand-in, never the
// operator's.

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/vhqtvn/vh-agent-harness/internal/ownership"
	"github.com/vhqtvn/vh-agent-harness/internal/runshape"
)

// selectorFixture is an installed repository plus a scratch "home" beside it
// (everything outside the repository lives there) and a sentinel file in it.
// xdg is the scratch user-level config base (the fleet's allowlist location).
type selectorFixture struct {
	root, home, xdg, sentinel string
}

func newSelectorFixture(t *testing.T) *selectorFixture {
	t.Helper()
	f := &selectorFixture{root: t.TempDir(), home: t.TempDir(), xdg: fleetIsolate(t)}
	seamInstallInto(t, f.root)
	f.sentinel = filepath.Join(f.home, "sentinel.txt")
	if err := os.WriteFile(f.sentinel, []byte("outside the repository; must stay byte-identical\n"), 0o644); err != nil {
		t.Fatalf("write the outside sentinel: %v", err)
	}
	return f
}

// agentModelDir is the fixture's selector directory.
func (f *selectorFixture) agentModelDir() string {
	return filepath.Join(f.root, filepath.FromSlash(agentModelDirRel))
}

// ref spells a selector reference the way opencode.jsonc carries it.
func (f *selectorFixture) ref(rel string) string {
	return "{file:./" + agentModelDirRel + "/" + filepath.ToSlash(rel) + "}"
}

// traversalRel is the reference-relative path from the selector directory to
// the outside location `to`, spelled with ".." segments — what a traversal
// selector carries.
func (f *selectorFixture) traversalRel(t *testing.T, to string) string {
	t.Helper()
	rel, err := filepath.Rel(f.agentModelDir(), to)
	if err != nil || !strings.HasPrefix(filepath.ToSlash(rel), "../") {
		t.Fatalf("the fixture needs the outside location reachable by a relative path: %v (%s)", err, rel)
	}
	return filepath.ToSlash(rel)
}

// outsideTarget is a location under the scratch home that no reference may
// create.
func (f *selectorFixture) outsideTarget() string {
	return filepath.Join(f.home, "created-by-escape")
}

// preserveOpencodeJSONC makes the live opencode.jsonc a PRESERVED file (an
// ownership override raises it to project_owned) carrying the given extra
// reference line, so the apply keeps the operator's bytes and the seeder
// reads them.
func (f *selectorFixture) preserveOpencodeJSONC(t *testing.T, extraRefs ...string) string {
	t.Helper()
	writeOwnershipOverrides(t, f.root, map[string]string{opencodeJSONCRel: string(ownership.ClassProjectOwned)})
	p := filepath.Join(f.root, opencodeJSONCRel)
	body := string(mustRead(t, p)) + "\n// kept by hand: " + strings.Join(extraRefs, " ") + "\n"
	if err := os.WriteFile(p, []byte(body), 0o644); err != nil {
		t.Fatalf("hand-edit opencode.jsonc: %v", err)
	}
	return body
}

// assertOutsideUntouched is the fixture's WRITE-isolation check: nothing was
// written outside the repository — the sentinel is byte-identical and the
// target location was never created. A read leaves no trace in a file's
// bytes, so the sentinel alone would not prove the read half; that half is
// proven by the named pipe the escaping reference points at, under bounded
// (an open on the pipe would block and fail the test).
func (f *selectorFixture) assertOutsideUntouched(t *testing.T, sentinelBefore string) {
	t.Helper()
	if got := fleetSha256(t, f.sentinel); got != sentinelBefore {
		t.Errorf("the sentinel outside the repository changed")
	}
	if _, err := os.Lstat(f.outsideTarget()); err == nil {
		t.Errorf("a refused reference created a file outside the repository")
	} else if !os.IsNotExist(err) {
		t.Errorf("inspect the outside target: %v", err)
	}
}

// TestFileRefRel_Rules is the validator's rule table, on a real tree.
func TestFileRefRel_Rules(t *testing.T) {
	f := newSelectorFixture(t)
	target := filepath.Join(f.home, "target")
	sentinel := f.sentinel
	inside := filepath.Join(f.agentModelDir(), "inside-alias")
	if err := os.MkdirAll(filepath.Join(f.agentModelDir(), "real-dir"), 0o755); err != nil {
		t.Fatal(err)
	}
	symlinkOrSkip(t, filepath.Join(f.agentModelDir(), "real-dir"), inside) // a link that stays inside
	symlinkOrSkip(t, f.home, filepath.Join(f.agentModelDir(), "escape"))   // the parent itself is a link outside
	symlinkOrSkip(t, filepath.Join(f.home, "no-such-dir"), filepath.Join(f.agentModelDir(), "dangling"))
	// An ancestor ABOVE the parent is a link outside: the whole selector
	// directory of a second repository.
	root2 := t.TempDir()
	agentModel2 := filepath.Join(root2, filepath.FromSlash(agentModelDirRel))
	if err := os.MkdirAll(filepath.Join(root2, ".local", "config"), 0o755); err != nil {
		t.Fatal(err)
	}
	symlinkOrSkip(t, f.home, agentModel2)

	for _, c := range []struct {
		name, target, raw, under, wantRel, wantRefusal string
		wantRef                                        bool
	}{
		{"a selector under the directory", f.root, ".local/config/agent-model/build", agentModelDirRel, ".local/config/agent-model/build", "", true},
		{"a selector nested deeper", f.root, ".local/config/agent-model/team/reviewer", agentModelDirRel, ".local/config/agent-model/team/reviewer", "", true},
		{"a selector legally named with angle brackets", f.root, ".local/config/agent-model/<build>", agentModelDirRel, ".local/config/agent-model/<build>", "", true},
		{"the header comment's literal example is no reference", f.root, ".local/config/agent-model/<name>", agentModelDirRel, "", "", false},
		{"the example is no reference without a confinement either", f.root, "<name>", "", "", "", false},
		{"the example spelled with a doubled separator is no reference either", f.root, ".local/config/agent-model//<name>", agentModelDirRel, "", "", false},
		{"a .. segment that would clean to the example is still refused", f.root, ".local/config/agent-model/x/../<name>", agentModelDirRel, "", `its path contains a ".." segment`, true},
		{"an empty capture is no reference", f.root, "", "", "", "", false},
		{"an absolute path", f.root, target, "", "", "it is an absolute path", true},
		{"an absolute path with the selector prefix after it", f.root, target + "/.local/config/agent-model/build", agentModelDirRel, "", "it is an absolute path", true},
		{"a leading ../", f.root, "../" + agentModelDirRel + "/build", agentModelDirRel, "", `its path contains a ".." segment`, true},
		{"a .. segment in the middle", f.root, ".local/config/agent-model/../agent-model/build", agentModelDirRel, "", `its path contains a ".." segment`, true},
		{"a traversal that leaves the repository", f.root, agentModelDirRel + "/" + f.traversalRel(t, target), agentModelDirRel, "", `its path contains a ".." segment`, true},
		{"a .. segment spelled with backslashes", f.root, `.local\config\agent-model\..\..\x`, agentModelDirRel, "", `its path contains a ".." segment`, true},
		{"a .. segment without confinement", f.root, "a/../b", "", "", `its path contains a ".." segment`, true},
		{"a selector outside the selector directory", f.root, ".local/config/other", agentModelDirRel, "", "it is not under " + agentModelDirRel + "/", true},
		{"the selector directory itself", f.root, ".local/config/agent-model", agentModelDirRel, "", "it is not under " + agentModelDirRel + "/", true},
		{"a parent that is a symbolic link to a location outside the repository", f.root, ".local/config/agent-model/escape/" + filepath.Base(target), agentModelDirRel, "", "its parent directory is a symbolic link to a location outside the repository", true},
		{"an existing outside FILE through a linked parent (a read escape)", f.root, ".local/config/agent-model/escape/" + filepath.Base(sentinel), agentModelDirRel, "", "its parent directory is a symbolic link to a location outside the repository", true},
		{"a dangling link as the parent", f.root, ".local/config/agent-model/dangling/x", agentModelDirRel, "", "its parent directory cannot be resolved", true},
		{"a parent that is a link staying inside the repository", f.root, ".local/config/agent-model/inside-alias/x", agentModelDirRel, ".local/config/agent-model/inside-alias/x", "", true},
		{"an ancestor above the parent is a link outside the repository", root2, ".local/config/agent-model/build", agentModelDirRel, "", "its parent directory is a symbolic link to a location outside the repository", true},
	} {
		t.Run(c.name, func(t *testing.T) {
			rel, refusal, isRef := fileRefRel(c.target, c.raw, c.under)
			if rel != c.wantRel || refusal != c.wantRefusal || isRef != c.wantRef {
				t.Errorf("fileRefRel = (%q, %q, %v), want (%q, %q, %v)", rel, refusal, isRef, c.wantRel, c.wantRefusal, c.wantRef)
			}
			// A reference always comes to a decision: a path or a refusal,
			// never neither; a non-reference carries neither.
			if isRef && rel == "" && refusal == "" {
				t.Errorf("a reference must yield a path or a refusal")
			}
			if !isRef && (rel != "" || refusal != "") {
				t.Errorf("a non-reference must carry neither a path nor a refusal")
			}
		})
	}
}

// TestFileRefRel_FreshInstallDirectoryAbsent: on a fresh install the selector
// directory does not exist yet; the nearest existing ancestor is the
// repository root itself, and that is allowed (the seeder creates it).
func TestFileRefRel_FreshInstallDirectoryAbsent(t *testing.T) {
	root := t.TempDir()
	if err := os.MkdirAll(filepath.Join(root, ".local"), 0o755); err != nil {
		t.Fatal(err)
	}
	if rel, refusal, isRef := fileRefRel(root, ".local/config/agent-model/build", agentModelDirRel); !isRef || refusal != "" || rel != ".local/config/agent-model/build" {
		t.Errorf("a selector whose directory does not exist yet must be accepted: (%q, %q, %v)", rel, refusal, isRef)
	}
}

// TestFileRefRel_TargetThroughSymlinkedRoot: the repository itself reached
// through a symbolic link (a ~-spelled path) still confines its selectors.
func TestFileRefRel_TargetThroughSymlinkedRoot(t *testing.T) {
	f := newSelectorFixture(t)
	symlinkOrSkip(t, f.home, filepath.Join(f.agentModelDir(), "escape"))
	link := filepath.Join(f.home, "repo-link")
	symlinkOrSkip(t, f.root, link)
	if _, refusal, isRef := fileRefRel(link, ".local/config/agent-model/build", agentModelDirRel); !isRef || refusal != "" {
		t.Errorf("a valid selector under a symlinked root must be accepted: (%q, %v)", refusal, isRef)
	}
	if _, refusal, _ := fileRefRel(link, ".local/config/agent-model/escape/x", agentModelDirRel); refusal == "" {
		t.Errorf("a linked parent escaping the (symlinked) repository must be refused")
	}
}

// TestFileRefRel_AngleBracketSelector_IsAReference (S1): a real selector
// legally named with "<" is seeded by `update`, tracked by the post-apply
// listing, and never confused with the literal `<name>` example — which, in
// turn, is neither seeded nor refused. (The template's header comment carries
// the example, the renderer drops that comment, so here it is written into
// the preserved config by hand, as an operator might.) No empty path is
// listed for either.
func TestFileRefRel_AngleBracketSelector_IsAReference(t *testing.T) {
	f := newSelectorFixture(t)
	const example = agentModelDirRel + "/<name>"
	const wantAngled = agentModelDirRel + "/<build>"
	angled := f.ref("<build>")
	f.preserveOpencodeJSONC(t, "{file:./"+example+"}", angled)

	// The matcher admits the example AND the angled selector alike; only
	// the validator tells them apart.
	raw := mustRead(t, filepath.Join(f.root, opencodeJSONCRel))
	var captured []string
	for _, m := range agentModelRefRe.FindAllSubmatch(raw, -1) {
		captured = append(captured, string(m[1]))
	}
	if joined := strings.Join(captured, "\n"); !strings.Contains(joined, example) || !strings.Contains(joined, wantAngled) {
		t.Fatalf("the selector matcher must capture both the example and the angled selector:\n%s", joined)
	}

	// Before the update nothing is seeded.
	if isRegularEntry(filepath.Join(f.root, filepath.FromSlash(wantAngled))) {
		t.Fatalf("the fixture must not carry the angled selector before the update")
	}
	var out string
	var err error
	stderr := captureStderr(t, func() { out, err = seamUpdateOut(t, f.root) })
	if err != nil {
		t.Fatalf("update must apply over an angled selector: %v\n%s", err, out)
	}
	// Seeded, as an empty regular file; never reported as a refusal.
	if info, serr := os.Lstat(filepath.Join(f.root, filepath.FromSlash(wantAngled))); serr != nil || !info.Mode().IsRegular() || info.Size() != 0 {
		t.Errorf("an angled selector must be seeded as an empty regular file: %v %v", info, serr)
	}
	for _, forbidden := range []string{angled, "<name>", wantAngled, example} {
		if strings.Contains(stderr, forbidden) {
			t.Errorf("neither the angled selector nor the example may be reported as refused:\n%s", stderr)
		}
	}
	// The example is NOT seeded.
	if _, serr := os.Lstat(filepath.Join(f.root, filepath.FromSlash(example))); !os.IsNotExist(serr) {
		t.Errorf("the header comment's literal example must not be seeded: %v", serr)
	}

	// Tracked by the post-apply listing; the example and no empty string.
	paths, rejected := updatePostApplyPaths(f.root)
	if !containsString(paths, wantAngled) {
		t.Errorf("the post-apply listing must track the angled selector:\n%s", strings.Join(paths, "\n"))
	}
	if containsString(paths, "") || containsString(paths, example) {
		t.Errorf("the post-apply listing must carry neither an empty path nor the example:\n%q", paths)
	}
	if len(rejected) != 0 {
		t.Errorf("the example is not a reference to refuse:\n%s", strings.Join(rejected, "\n"))
	}

	// Tracked by the fleet too, not rejected, on preview and on apply.
	fleetWriteAllowlist(t, f.xdg, fleetAllowlistJSON(fleetEntry(f.root)))
	for _, verb := range []string{fleetVerbPreview, fleetVerbApply} {
		var fo string
		var ferr error
		bounded(t, "fleet "+verb+" over an angled selector", func() { fo, ferr = executeCapture(t, []string{"fleet", verb}) })
		if ferr != nil {
			t.Fatalf("fleet %s must complete over an angled selector: %v\n%s", verb, ferr, fo)
		}
		for _, forbidden := range []string{"rejected:", "<name>", "<build> ("} {
			if strings.Contains(fo, forbidden) {
				t.Errorf("fleet %s must not reject the example or the angled selector:\n%s", verb, fo)
			}
		}
	}
}

// TestUpdatePostApplyPaths_NeverCarriesAnEmptyString (S1): a live
// opencode.jsonc carrying the literal `<name>` example yields no empty path
// in the post-apply listing, and no rejection either.
func TestUpdatePostApplyPaths_NeverCarriesAnEmptyString(t *testing.T) {
	f := newSelectorFixture(t)
	f.preserveOpencodeJSONC(t, "{file:./"+agentModelDirRel+"/<name>}")
	paths, rejected := updatePostApplyPaths(f.root)
	if !containsString(paths, agentModelDirRel+"/build") {
		t.Fatalf("the listing must still carry the real selectors:\n%q", paths)
	}
	if containsString(paths, "") || containsString(paths, agentModelDirRel+"/<name>") {
		t.Errorf("the post-apply listing must carry neither an empty path nor the example:\n%q", paths)
	}
	if len(rejected) != 0 {
		t.Errorf("the example is not a reference to refuse; got %q", rejected)
	}
}

// TestFileRefDisplay_OneSpelling: the same reference found by either matcher
// (with or without the leading "./") is reported identically.
func TestFileRefDisplay_OneSpelling(t *testing.T) {
	for _, c := range []struct{ raw, want string }{
		{".local/config/agent-model/build", "{file:./.local/config/agent-model/build}"},
		{"./.local/config/agent-model/build", "{file:./.local/config/agent-model/build}"},
		{"/absolute/target", "{file:/absolute/target}"},
		{"./.local/config/agent-model/../../x", "{file:./.local/config/agent-model/../../x}"},
	} {
		if got := fileRefDisplay(c.raw); got != c.want {
			t.Errorf("fileRefDisplay(%q) = %q, want %q", c.raw, got, c.want)
		}
	}
}

// TestUpdatePostApplyPaths_ValidatesSelectorRefs: the post-apply path listing
// names only selectors that stay inside the repository, and reports the
// refused ones with their rule.
func TestUpdatePostApplyPaths_ValidatesSelectorRefs(t *testing.T) {
	f := newSelectorFixture(t)
	symlinkOrSkip(t, f.home, filepath.Join(f.agentModelDir(), "escape"))
	traversal := f.ref(f.traversalRel(t, f.outsideTarget()))
	linkedParent := f.ref("escape/" + filepath.Base(f.outsideTarget()))
	f.preserveOpencodeJSONC(t, f.ref("build"), traversal, "{file:"+f.outsideTarget()+"}", linkedParent)
	paths, rejected := updatePostApplyPaths(f.root)
	joined := strings.Join(paths, "\n")
	// (A fresh fixture adopts no mission split, so AGENTS.md is not tracked
	// here; its own condition has its own test below.)
	for _, want := range []string{".local/config/agent-model/build", filepath.ToSlash(filepath.Join(runshape.DirName, runshape.FileName))} {
		if !strings.Contains(joined, want) {
			t.Errorf("the listing must carry %q:\n%s", want, joined)
		}
	}
	if strings.Contains(joined, "escape/") || strings.Contains(joined, "..") || strings.Contains(joined, f.home) {
		t.Errorf("the listing must not carry a refused reference (nothing downstream may read it):\n%s", joined)
	}
	// (An absolute reference is not a selector the listing's matcher admits
	// at all: it yields neither a path nor a rejection here.)
	wantRejected := []string{
		traversal + ` (its path contains a ".." segment)`,
		linkedParent + " (its parent directory is a symbolic link to a location outside the repository)",
	}
	if got := strings.Join(rejected, "\n"); got != strings.Join(wantRejected, "\n") {
		t.Errorf("rejected = %q, want %q", rejected, wantRejected)
	}
	// A non-regular opencode.jsonc yields no selector at all (and is never
	// opened: the entry is a named pipe, bounded() would catch a read).
	if err := os.Remove(filepath.Join(f.root, opencodeJSONCRel)); err != nil {
		t.Fatal(err)
	}
	mkfifo(t, filepath.Join(f.root, opencodeJSONCRel))
	var paths2 []string
	var rejected2 []string
	bounded(t, "updatePostApplyPaths over a named pipe", func() { paths2, rejected2 = updatePostApplyPaths(f.root) })
	for _, p := range paths2 {
		if strings.HasPrefix(p, ".local/config/agent-model/") {
			t.Errorf("a non-regular opencode.jsonc must yield no selector; got %q", p)
		}
	}
	if len(rejected2) != 0 {
		t.Errorf("a non-regular opencode.jsonc must yield no rejection; got %q", rejected2)
	}
}

// TestUpdatePostApplyPaths_AgentsMdCondition_FollowsTheComposer: AGENTS.md is
// tracked exactly when the composer would write it — when the mission source
// resolves to a regular file, a symbolic link to one included. The listing
// and the composer are judged by the ONE predicate
// (agentsMdWillBeComposed) the destination preflight uses too. Before, this
// listing judged by os.Lstat alone: a symbolic link at the mission source was
// followed by the composer but put the recomposed AGENTS.md outside the
// tracked set, so a change confined to it reported unchanged. A dangling
// link, a named pipe and a directory resolve to nothing and track nothing.
func TestUpdatePostApplyPaths_AgentsMdCondition_FollowsTheComposer(t *testing.T) {
	f := newSelectorFixture(t)
	mission := filepath.Join(f.root, runshape.DirName, "AGENTS.mission.md")
	has := func() bool {
		paths, _ := updatePostApplyPaths(f.root)
		for _, p := range paths {
			if p == composedAgentsRel {
				return true
			}
		}
		return false
	}
	agree := func(what string, want bool) {
		t.Helper()
		if got := has(); got != want {
			t.Errorf("%s: tracked = %v, want %v", what, got, want)
		}
		if got := agentsMdWillBeComposed(f.root); got != want {
			t.Errorf("%s: the composer's predicate = %v, want %v", what, got, want)
		}
	}
	if err := os.WriteFile(mission, []byte("# Mission\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	agree("a regular mission source", true)

	regular := mission + ".regular"
	if err := os.Rename(mission, regular); err != nil {
		t.Fatal(err)
	}
	symlinkOrSkip(t, regular, mission)
	agree("a symbolic link to a regular mission source", true)

	if err := os.Remove(mission); err != nil {
		t.Fatal(err)
	}
	symlinkOrSkip(t, regular+".missing", mission)
	agree("a dangling link at the mission source", false)

	if err := os.Remove(mission); err != nil {
		t.Fatal(err)
	}
	mkfifo(t, mission)
	agree("a named pipe at the mission source", false)

	if err := os.Remove(mission); err != nil {
		t.Fatal(err)
	}
	fleetMkdir(t, mission)
	agree("a directory at the mission source", false)
}

// TestUpdate_SelectorRefsNeverLeaveTheRepository is the end-to-end proof
// through `update`: a preserved opencode.jsonc naming a traversal selector,
// an absolute reference, and a symlinked-parent escape — one to a location
// that must never be CREATED outside the repository, and one to a NAMED PIPE
// outside it. The two halves of "never read, never written" are observed
// separately. The read half is the pipe: every update below runs under
// bounded, so an open on the pipe — a read of the outside through the escape
// — would block and fail the test. The write half is the sentinel and the
// escape target: the sentinel stays byte-identical and the target stays
// absent (a write would show there; a read would not, which is why the pipe
// exists). Every refused SELECTOR is named on stderr with its rule, while
// the absolute reference is not a selector the seeder's matcher admits and
// is passed over in silence. The dry-run reads nothing outside either, and
// `doctor`'s config-refs verdict for the traversal reference is what it was
// (missing → FAIL).
func TestUpdate_SelectorRefsNeverLeaveTheRepository(t *testing.T) {
	f := newSelectorFixture(t)
	symlinkOrSkip(t, f.home, filepath.Join(f.agentModelDir(), "escape"))
	// A named pipe outside the repository, reached through the linked parent.
	pipe := filepath.Join(f.home, "escape-pipe")
	mkfifo(t, pipe)
	traversal := f.ref(f.traversalRel(t, f.outsideTarget()))
	absolute := "{file:" + f.outsideTarget() + "}"
	createEscape := f.ref("escape/" + filepath.Base(f.outsideTarget()))
	readEscape := f.ref("escape/" + filepath.Base(pipe))
	f.preserveOpencodeJSONC(t, traversal, absolute, createEscape, readEscape)
	sentinelBefore := fleetSha256(t, f.sentinel)
	cfgBefore := fleetSha256(t, filepath.Join(f.root, opencodeJSONCRel))

	// The dry-run first: nothing is read outside (bounded over the pipe) and
	// nothing changes (the write-isolation sentinels).
	withDryRun(t, true)
	var dry string
	var derr error
	bounded(t, "update --dry-run over escaping selector references", func() { dry, derr = seamUpdateOut(t, f.root) })
	withDryRun(t, false)
	if derr != nil {
		t.Fatalf("update --dry-run must preview over escaping references: %v\n%s", derr, dry)
	}
	f.assertOutsideUntouched(t, sentinelBefore)
	if got := fleetSha256(t, filepath.Join(f.root, opencodeJSONCRel)); got != cfgBefore {
		t.Errorf("the dry-run must not change the preserved opencode.jsonc")
	}

	// The live update, under bounded too: the pipe proves nothing was read
	// through the escape; the sentinel proves nothing was written outside.
	// The preserved file is kept, the valid selectors stay, and every
	// escaping selector is refused by name.
	var out string
	var err error
	stderr := captureStderr(t, func() {
		bounded(t, "update over escaping selector references", func() { out, err = seamUpdateOut(t, f.root) })
	})
	if err != nil {
		t.Fatalf("update must apply over escaping references (they are skipped): %v\n%s", err, out)
	}
	f.assertOutsideUntouched(t, sentinelBefore)
	if got := fleetSha256(t, filepath.Join(f.root, opencodeJSONCRel)); got != cfgBefore {
		t.Errorf("a preserved opencode.jsonc must be kept byte-identical")
	}
	if !isRegularEntry(filepath.Join(f.agentModelDir(), "build")) {
		t.Errorf("a valid selector must stay in place")
	}
	for _, want := range []string{
		"seam: warning: opencode.jsonc references " + traversal + `, which the harness refuses to seed (its path contains a ".." segment); nothing was created for it`,
		"seam: warning: opencode.jsonc references " + createEscape + ", which the harness refuses to seed (its parent directory is a symbolic link to a location outside the repository); nothing was created for it",
		"seam: warning: opencode.jsonc references " + readEscape + ", which the harness refuses to seed (its parent directory is a symbolic link to a location outside the repository); nothing was created for it",
	} {
		if !strings.Contains(stderr, want) {
			t.Errorf("stderr must name the refused reference with its rule, %q:\n%s", want, stderr)
		}
	}
	if strings.Contains(stderr, absolute) {
		t.Errorf("an absolute reference is not a selector the seeder matches; it must be ignored, not reported as seeded:\n%s", stderr)
	}

	// `doctor` config-refs is untouched by this change: the traversal
	// reference is still reported as a missing file (FAIL tier). It runs
	// under bounded too: it inspects every reference, the pipe included, and
	// must open none of them.
	var doc string
	bounded(t, "doctor over escaping selector references", func() { doc = seamDoctorOut(t, f.root) })
	section := doctorSection(doc, "config-refs")
	if !strings.Contains(section, "missing") || !strings.Contains(section, filepath.ToSlash(f.traversalRel(t, f.outsideTarget()))) {
		t.Errorf("doctor config-refs must still report the traversal reference as missing:\n%s", section)
	}
}

// TestUpdate_OutOfDirectoryFileRef_IsNotASelector: a repository-relative
// `{file:./...}` reference OUTSIDE the selector directory is not a selector
// to the update path. The seeder's matcher (agentModelRefRe) admits only the
// `{file:./.local/config/agent-model/…}` spelling, so such a reference is
// neither seeded nor named: `update` creates nothing for it and prints no
// warning about it (there is no "not under" refusal here — that rule of
// fileRefRel is never reached, because the matcher never hands the reference
// over). The fleet confines nothing to the selector directory: it judges a
// reference by where it resolves, so a repository-relative one outside the
// directory is an accepted reference, NOT a `rejected:` line, under preview
// and under apply alike. (The check that does look at such a reference is
// `doctor` `config-refs`, which is not this test's subject.)
func TestUpdate_OutOfDirectoryFileRef_IsNotASelector(t *testing.T) {
	f := newSelectorFixture(t)
	const otherRel = ".local/config/other/selector"
	other := "{file:./" + otherRel + "}"
	otherPath := filepath.Join(f.root, filepath.FromSlash(otherRel))
	f.preserveOpencodeJSONC(t, other)
	if isRegularEntry(otherPath) {
		t.Fatalf("the fixture must not carry the out-of-directory reference before the update")
	}

	// The matcher itself never captures the reference.
	raw := mustRead(t, filepath.Join(f.root, opencodeJSONCRel))
	if matches := agentModelRefRe.FindAllStringSubmatch(string(raw), -1); len(matches) == 0 {
		t.Fatalf("the fixture must still carry the template's real selectors")
	} else if joined := capturedRaws(matches); strings.Contains(joined, otherRel) {
		t.Fatalf("the selector matcher must not capture a reference outside %s:\n%s", agentModelDirRel, joined)
	}

	// `update` (live): nothing is seeded for it, and nothing is said about it.
	var out string
	var err error
	stderr := captureStderr(t, func() { out, err = seamUpdateOut(t, f.root) })
	if err != nil {
		t.Fatalf("update must apply over an out-of-directory reference: %v\n%s", err, out)
	}
	if isRegularEntry(otherPath) {
		t.Errorf("a reference outside %s must not be seeded: %s", agentModelDirRel, otherRel)
	}
	for _, forbidden := range []string{other, otherRel, "refuses to seed"} {
		if strings.Contains(stderr, forbidden) {
			t.Errorf("an out-of-directory reference is not a selector the seeder matches; nothing may be printed about it, %q:\n%s", forbidden, stderr)
		}
	}
	// The post-apply listing neither tracks it nor rejects it.
	paths, rejected := updatePostApplyPaths(f.root)
	if containsString(paths, otherRel) {
		t.Errorf("the post-apply listing must not track a reference outside %s:\n%q", agentModelDirRel, paths)
	}
	if len(rejected) != 0 {
		t.Errorf("the post-apply listing must reject nothing here; got %q", rejected)
	}

	// The fleet: an accepted repository-relative reference, so no
	// `rejected:` line — under preview and under apply — and nothing seeded.
	fleetWriteAllowlist(t, f.xdg, fleetAllowlistJSON(fleetEntry(f.root)))
	for _, verb := range []string{fleetVerbPreview, fleetVerbApply} {
		var fo string
		var ferr error
		bounded(t, "fleet "+verb+" over an out-of-directory reference", func() { fo, ferr = executeCapture(t, []string{"fleet", verb}) })
		if ferr != nil {
			t.Fatalf("fleet %s must complete over an out-of-directory reference: %v\n%s", verb, ferr, fo)
		}
		if strings.Contains(fo, "rejected:") {
			t.Errorf("fleet %s must not name a repository-relative reference as rejected:\n%s", verb, fo)
		}
		if isRegularEntry(otherPath) {
			t.Errorf("fleet %s must not seed a reference outside %s either", verb, agentModelDirRel)
		}
	}
}

// capturedRaws joins the first capture group of every match, one per line.
func capturedRaws(matches [][]string) string {
	parts := make([]string, 0, len(matches))
	for _, m := range matches {
		parts = append(parts, string(m[1]))
	}
	return strings.Join(parts, "\n")
}
