package cli

import (
	"bytes"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/vhqtvn/vh-agent-harness/internal/overlay"
	"github.com/vhqtvn/vh-agent-harness/internal/renderstate"
)

// These tests cover the P1-LINEAGE-002 report-only orphan-detection surface:
// rendered overlay skills whose source has been removed are surfaced as
// preserved orphans (in both `update` and `update --dry-run`), while pack
// deselection (source still present) and project-added skill dirs (never
// recorded) are correctly NOT flagged. They drive the real seam
// install/update path against a project-local overlay pack.
//
// NOTE on marker choice: the update/dry-run output always echoes the target
// path, and these test names contain "Orphan" (t.TempDir derives the dir name
// from the test function). A naive strings.Contains(out, "orphan") would match
// the PATH, not an actual orphan report. orphanMarkerPresent therefore checks
// for the distinctive marker "preserved orphan skill" which never appears in a
// path, and orphanReported requires that marker AND the skill name.

// testPackSelects is a valid profile that selects the orphan-test pack.
const testPackSelects = "profile: minimal\nmodules: [core]\nfeatures:\n  backlog: false\noverlays: [orphan-test]\npolicy_packs: []\n"

// testPackDeselects is a valid profile with the pack deselected (source remains
// on disk; this must NOT produce an orphan).
const testPackDeselects = "profile: minimal\nmodules: [core]\nfeatures:\n  backlog: false\noverlays: []\npolicy_packs: []\n"

// writeTestSkillPack writes a project-local overlay pack (orphan-test) with a
// single skill file at skills/<skill>/SKILL.md. This is the producer source a
// later removal turns into a reported orphan.
func writeTestSkillPack(t *testing.T, root, skill, body string) {
	t.Helper()
	packDir := filepath.Join(root, filepath.FromSlash(overlay.ProjectOverlaysSubdir), "orphan-test")
	skillDir := filepath.Join(packDir, "skills", skill)
	if err := os.MkdirAll(skillDir, 0o755); err != nil {
		t.Fatalf("mkdir skill source dir: %v", err)
	}
	if err := os.WriteFile(filepath.Join(skillDir, "SKILL.md"), []byte(body), 0o644); err != nil {
		t.Fatalf("write skill source: %v", err)
	}
}

// removeTestSkillSource deletes the producer source for a skill, leaving the
// rendered destination in place (the exact bug condition: source gone, rendered
// file still live).
func removeTestSkillSource(t *testing.T, root, skill string) {
	t.Helper()
	src := filepath.Join(root, filepath.FromSlash(overlay.ProjectOverlaysSubdir), "orphan-test", "skills", skill)
	if err := os.RemoveAll(src); err != nil {
		t.Fatalf("remove skill source: %v", err)
	}
}

// renderedSkillDir returns the absolute path to a rendered skill's directory
// under .opencode/skills/.
func renderedSkillDir(root, skill string) string {
	return filepath.Join(root, ".opencode", "skills", skill)
}

// orphanMarkerPresent reports whether the output carries the distinctive
// preserved-orphan marker. This avoids false positives from a temp-dir PATH
// that happens to contain "Orphan" (lowercased "orphan").
func orphanMarkerPresent(out string) bool {
	return strings.Contains(strings.ToLower(out), "preserved orphan skill")
}

// orphanReported reports whether the output surfaces a preserved-orphan notice
// naming the given skill.
func orphanReported(out, skill string) bool {
	return orphanMarkerPresent(out) && strings.Contains(out, skill)
}

// renderBaseline installs, selects the orphan-test pack, renders its one skill,
// and confirms the manifest + rendered file exist. Returns the root.
func renderBaseline(t *testing.T) string {
	t.Helper()
	root := t.TempDir()
	seamInstallInto(t, root)
	writeProfile(t, root, testPackSelects)
	writeTestSkillPack(t, root, "ghost-skill", "# ghost-skill (test fixture)\n")
	if out, err := seamUpdateOut(t, root); err != nil {
		t.Fatalf("baseline update with orphan-test pack: %v (out=%q)", err, out)
	}
	// Manifest now exists; the rendered skill is on disk and recorded.
	if _, err := os.Stat(renderstate.FilePath(root)); err != nil {
		t.Fatalf("manifest must exist after baseline render: %v", err)
	}
	if !pathExists(t, renderedSkillDir(root, "ghost-skill")) {
		t.Fatal("rendered ghost-skill dir must exist after baseline render")
	}
	return root
}

// TestSeamOrphan_SourceRemoval_FlaggedAndReported: the core bug fix. After a
// skill's overlay source is removed, `update` must surface the previously-
// rendered skill as a preserved orphan and leave it on disk (no deletion).
func TestSeamOrphan_SourceRemoval_FlaggedAndReported(t *testing.T) {
	root := renderBaseline(t)
	// Remove the producer source. The rendered destination stays in place.
	removeTestSkillSource(t, root, "ghost-skill")

	out, err := seamUpdateOut(t, root)
	if err != nil {
		t.Fatalf("update after source removal: %v (out=%q)", err, out)
	}
	if !orphanReported(out, "ghost-skill") {
		t.Errorf("update must report ghost-skill as a preserved orphan after its source was removed; got:\n%s", out)
	}
	// Report-only: the rendered file is preserved (NOT deleted).
	if !pathExists(t, renderedSkillDir(root, "ghost-skill")) {
		t.Error("rendered ghost-skill dir must STILL EXIST after update (report-only, no deletion)")
	}
}

// TestSeamOrphan_PackDeselection_NotFlagged: deselecting a pack (removing it
// from overlays:) while its source dir is still on disk must NOT produce an
// orphan. The source is still present — only unselected — so the provenance
// check correctly classifies it as not-an-orphan.
func TestSeamOrphan_PackDeselection_NotFlagged(t *testing.T) {
	root := renderBaseline(t)
	// Deselect the pack (source dir remains on disk).
	writeProfile(t, root, testPackDeselects)

	out, err := seamUpdateOut(t, root)
	if err != nil {
		t.Fatalf("update after deselect: %v (out=%q)", err, out)
	}
	if orphanMarkerPresent(out) {
		t.Errorf("deselected-but-source-present must NOT be flagged as a preserved orphan; got:\n%s", out)
	}
}

// TestSeamOrphan_ProjectAddedSkillDir_NotFlagged: a skill dir a project adds
// directly under .opencode/skills/ (never produced by an overlay render) is
// never recorded in the manifest, so it can never be flagged as an orphan.
func TestSeamOrphan_ProjectAddedSkillDir_NotFlagged(t *testing.T) {
	root := t.TempDir()
	seamInstallInto(t, root)
	// Project adds its OWN skill dir directly (no overlay pack involved).
	manual := renderedSkillDir(root, "manual-project-skill")
	if err := os.MkdirAll(manual, 0o755); err != nil {
		t.Fatalf("mkdir manual skill: %v", err)
	}
	if err := os.WriteFile(filepath.Join(manual, "SKILL.md"), []byte("# manual\n"), 0o644); err != nil {
		t.Fatalf("write manual skill: %v", err)
	}
	// First update: the manual skill is NOT an overlay output, so it is never
	// recorded in the manifest and never compared.
	out, err := seamUpdateOut(t, root)
	if err != nil {
		t.Fatalf("update: %v (out=%q)", err, out)
	}
	if orphanMarkerPresent(out) {
		t.Errorf("project-added skill dir must NEVER be flagged as an orphan; got:\n%s", out)
	}
	// A second update still must not flag it (it was never recorded).
	out2, err := seamUpdateOut(t, root)
	if err != nil {
		t.Fatalf("second update: %v (out=%q)", err, out2)
	}
	if orphanMarkerPresent(out2) {
		t.Errorf("project-added skill dir must NEVER be flagged across runs; got:\n%s", out2)
	}
}

// TestSeamOrphan_NoManifestBootstrap: when there is no prior manifest at all
// (the true bootstrap path — e.g. a project first updated by a pre-feature
// binary), Compare receives a nil prior and must report no orphans. The current
// render establishes the baseline.
func TestSeamOrphan_NoManifestBootstrap(t *testing.T) {
	root := t.TempDir()
	seamInstallInto(t, root)
	// Simulate a project that predates this feature: delete the manifest install
	// wrote, so the first overlay update sees no prior manifest at all.
	if err := os.Remove(renderstate.FilePath(root)); err != nil {
		t.Fatalf("remove manifest to simulate pre-feature project: %v", err)
	}
	writeProfile(t, root, testPackSelects)
	writeTestSkillPack(t, root, "fresh-skill", "# fresh-skill\n")
	out, err := seamUpdateOut(t, root)
	if err != nil {
		t.Fatalf("first overlay update (no prior manifest): %v (out=%q)", err, out)
	}
	if orphanMarkerPresent(out) {
		t.Errorf("no-manifest bootstrap must report NO orphans; got:\n%s", out)
	}
	// The manifest is now established from this render.
	if _, err := os.Stat(renderstate.FilePath(root)); err != nil {
		t.Fatalf("manifest must be written after the first successful update: %v", err)
	}
}

// TestSeamOrphan_FirstOverlayRender_NoOrphans: the normal first-overlay path.
// Install writes an empty manifest (no overlays selected during install). The
// first update that selects a pack renders the skill and records it; because the
// prior manifest had no records, nothing is an orphan.
func TestSeamOrphan_FirstOverlayRender_NoOrphans(t *testing.T) {
	root := t.TempDir()
	seamInstallInto(t, root)
	writeProfile(t, root, testPackSelects)
	writeTestSkillPack(t, root, "ghost-skill", "# ghost-skill\n")
	out, err := seamUpdateOut(t, root)
	if err != nil {
		t.Fatalf("first overlay update: %v (out=%q)", err, out)
	}
	if orphanMarkerPresent(out) {
		t.Errorf("first overlay render (empty prior manifest) must report NO orphans; got:\n%s", out)
	}
}

// TestSeamOrphan_RepeatedReportingAcrossRuns: a reported orphan keeps reporting
// on subsequent runs until the operator removes the destination or restores the
// source (stale-record retention).
func TestSeamOrphan_RepeatedReportingAcrossRuns(t *testing.T) {
	root := renderBaseline(t)
	removeTestSkillSource(t, root, "ghost-skill")

	first, err := seamUpdateOut(t, root)
	if err != nil {
		t.Fatalf("first orphan update: %v (out=%q)", err, first)
	}
	if !orphanReported(first, "ghost-skill") {
		t.Fatalf("first update must report the orphan; got:\n%s", first)
	}
	// Second update: the orphan persists (destination still present, source
	// still missing) and must be reported again.
	second, err := seamUpdateOut(t, root)
	if err != nil {
		t.Fatalf("second orphan update: %v (out=%q)", err, second)
	}
	if !orphanReported(second, "ghost-skill") {
		t.Errorf("second update must STILL report the orphan (stale-record retention); got:\n%s", second)
	}
}

// TestSeamOrphan_SourceRestoration_ClearsOrphan: restoring the producer source
// (even without re-selecting the pack) clears the orphan notice on the next
// update, because the provenance check now finds the source present again.
func TestSeamOrphan_SourceRestoration_ClearsOrphan(t *testing.T) {
	root := renderBaseline(t)
	removeTestSkillSource(t, root, "ghost-skill")
	if first, err := seamUpdateOut(t, root); err != nil || !orphanReported(first, "ghost-skill") {
		t.Fatalf("precondition: first orphan update must report it; err=%v out=\n%s", err, first)
	}
	// Restore the source (pack dir recreated with the skill file).
	writeTestSkillPack(t, root, "ghost-skill", "# ghost-skill (restored)\n")
	// Deselect so it is not re-rendered, but the source is present — provenance
	// must classify it as not-an-orphan.
	writeProfile(t, root, testPackDeselects)

	out, err := seamUpdateOut(t, root)
	if err != nil {
		t.Fatalf("update after source restoration: %v (out=%q)", err, out)
	}
	if orphanReported(out, "ghost-skill") {
		t.Errorf("restored source must CLEAR the orphan notice; got:\n%s", out)
	}
}

// TestSeamOrphan_DryRunSurfacesOrphan: update --dry-run must surface the
// preserved orphan (the bug report required dry-run visibility). Dry-run writes
// nothing, including not rewriting the manifest.
func TestSeamOrphan_DryRunSurfacesOrphan(t *testing.T) {
	root := renderBaseline(t)
	removeTestSkillSource(t, root, "ghost-skill")

	// Snapshot the manifest bytes before the dry-run; dry-run must not rewrite it.
	before, rerr := os.ReadFile(renderstate.FilePath(root))
	if rerr != nil {
		t.Fatalf("read manifest before dry-run: %v", rerr)
	}
	withDryRun(t, true)
	out, err := runUpdateTarget(t, root)
	if err != nil {
		t.Fatalf("dry-run update after source removal: %v (out=%q)", err, out)
	}
	if !orphanReported(out, "ghost-skill") {
		t.Errorf("dry-run must surface the preserved orphan; got:\n%s", out)
	}
	// Dry-run wrote nothing: manifest bytes unchanged.
	after, rerr := os.ReadFile(renderstate.FilePath(root))
	if rerr != nil {
		t.Fatalf("read manifest after dry-run: %v", rerr)
	}
	if string(before) != string(after) {
		t.Errorf("dry-run must NOT rewrite the manifest; bytes changed (before=%d after=%d)", len(before), len(after))
	}
	// And the rendered file is still on disk.
	if !pathExists(t, renderedSkillDir(root, "ghost-skill")) {
		t.Error("rendered ghost-skill dir must still exist after dry-run")
	}
}

// --- helpers for the v1.1 ship-review fix tests (blocker #1 + #2) ------------

// writeTestSkillFile writes an ADDITIONAL source file into the orphan-test skill
// pack dir (besides SKILL.md), so a single rendered skill dir can carry multiple
// files (the mixed-directory precondition for blocker #2).
func writeTestSkillFile(t *testing.T, root, skill, file, body string) {
	t.Helper()
	p := filepath.Join(root, filepath.FromSlash(overlay.ProjectOverlaysSubdir), "orphan-test", "skills", skill, file)
	if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
		t.Fatalf("mkdir skill source dir for %s: %v", file, err)
	}
	if err := os.WriteFile(p, []byte(body), 0o644); err != nil {
		t.Fatalf("write skill source file %s: %v", file, err)
	}
}

// removeTestSkillFile removes a SINGLE source file from a test skill dir (leaving
// siblings in place) — the file-level removal precondition.
func removeTestSkillFile(t *testing.T, root, skill, file string) {
	t.Helper()
	p := filepath.Join(root, filepath.FromSlash(overlay.ProjectOverlaysSubdir), "orphan-test", "skills", skill, file)
	if err := os.Remove(p); err != nil {
		t.Fatalf("remove skill source file %s: %v", file, err)
	}
}

// manifestDestSet reads the rendered-outputs manifest and returns the normalized
// set of recorded destination paths. Returns an empty set when no manifest
// exists (bootstrap).
func manifestDestSet(t *testing.T, root string) map[string]bool {
	t.Helper()
	m, err := renderstate.Read(root)
	if err != nil {
		t.Fatalf("read rendered-outputs manifest: %v", err)
	}
	set := make(map[string]bool)
	if m == nil {
		return set
	}
	for _, e := range m.Entries {
		set[renderstate.NormalizeDestination(e.DestinationPath)] = true
	}
	return set
}

// captureStderr runs fn with os.Stderr redirected into a buffer and returns the
// captured bytes. The seam writes operator-facing warnings (e.g. the
// manifest-NOT-persisted gate warning) via fmt.Fprintf(os.Stderr, ...), which
// bypasses cobra's cmd.SetErr buffer that seamUpdateOut captures; this helper is
// the only way a test can observe those warnings. It swaps the process-global
// os.Stderr, so (like runWithCwd) it is NOT safe for t.Parallel — matching the
// existing non-parallel convention of the seam orphan suite.
func captureStderr(t *testing.T, fn func()) string {
	t.Helper()
	r, w, err := os.Pipe()
	if err != nil {
		t.Fatalf("create stderr pipe: %v", err)
	}
	saved := os.Stderr
	os.Stderr = w
	defer func() { os.Stderr = saved }()
	fn()
	if err := w.Close(); err != nil {
		t.Fatalf("close stderr write end: %v", err)
	}
	data, err := io.ReadAll(r)
	if err != nil {
		t.Fatalf("drain captured stderr: %v", err)
	}
	if err := r.Close(); err != nil {
		t.Fatalf("close stderr read end: %v", err)
	}
	return string(data)
}

// assertUpdateRefusedBeforeAnyWrite runs an update the destination preflight
// must refuse and pins what the refusal means for the manifest: a non-nil
// error carrying every wanted fragment, no manifest or generation warning on
// stderr (no write ran, so no gate fired), and the prior manifest
// byte-for-byte intact.
func assertUpdateRefusedBeforeAnyWrite(t *testing.T, root string, wants ...string) {
	t.Helper()
	manifestPath := renderstate.FilePath(root)
	beforeBytes, err := os.ReadFile(manifestPath)
	if err != nil {
		t.Fatalf("read manifest bytes before the refused update: %v", err)
	}
	var out string
	var uerr error
	stderr := captureStderr(t, func() {
		out, uerr = seamUpdateOut(t, root)
	})
	if uerr == nil {
		t.Fatalf("update must refuse before any write; out=%q", out)
	}
	for _, want := range wants {
		if !strings.Contains(uerr.Error(), want) {
			t.Errorf("the refusal must contain %q; got:\n%s", want, uerr.Error())
		}
	}
	for _, silent := range []string{"manifest NOT persisted", "did not fully apply"} {
		if strings.Contains(stderr, silent) {
			t.Errorf("no write ran, so no manifest or generation warning may fire on stderr; found %q in:\n%s", silent, stderr)
		}
	}
	afterBytes, err := os.ReadFile(manifestPath)
	if err != nil {
		t.Fatalf("read manifest bytes after the refused update: %v", err)
	}
	if !bytes.Equal(beforeBytes, afterBytes) {
		t.Errorf("manifest must be byte-for-byte intact after a refused update (before=%d after=%d)", len(beforeBytes), len(afterBytes))
	}
	dests := manifestDestSet(t, root)
	if dests[".opencode/skills/second-skill/SKILL.md"] {
		t.Error("manifest must not record second-skill after a refused update")
	}
	if !dests[".opencode/skills/ghost-skill/SKILL.md"] {
		t.Error("baseline ghost-skill record must remain in the untouched prior manifest")
	}
}

// TestSeamOrphan_ManifestUntouched_OnTrackedSkillDestinationRefused (ship-review
// blocker #1, option c — re-targeted): the fixture that once induced a FAILED
// tracked-skill write inside Apply — the rendered skill directory replaced by a
// regular file, so MkdirAll for its SKILL.md failed — is now refused BEFORE any
// plan is built and any write is attempted (preflightApplyDestinations, which
// seamApply runs for install, update and the dry-run preview alike). The
// provenance contract the original test protected — the manifest never claims
// a generation whose writes did not all land — is kept the stronger way:
// nothing is written at all and the prior manifest is byte-for-byte intact.
//
// The write failure that remains reachable after the preflight (a regular
// destination the write cannot complete on) and the manifest gate it trips are
// covered by TestSeamUpdate_PartialWriteFailure_AfterThePreflight.
func TestSeamOrphan_ManifestUntouched_OnTrackedSkillDestinationRefused(t *testing.T) {
	root := renderBaseline(t) // manifest = {ghost-skill/SKILL.md}
	// A second tracked skill: were the apply to run, it would be written to
	// disk and recorded in the manifest.
	writeTestSkillPack(t, root, "second-skill", "# second-skill\n")
	// The layout the preflight refuses: the rendered dir replaced by a regular
	// FILE, so a managed file (SKILL.md) would be written INTO a non-directory.
	ghostDir := renderedSkillDir(root, "ghost-skill")
	if err := os.RemoveAll(ghostDir); err != nil {
		t.Fatalf("remove ghost-skill rendered dir: %v", err)
	}
	if err := os.WriteFile(ghostDir, []byte("BLOCKER"), 0o644); err != nil {
		t.Fatalf("plant blocker file at ghost-skill dir path: %v", err)
	}
	beforeTree := harnessTreeDigest(t, root)

	assertUpdateRefusedBeforeAnyWrite(t, root,
		"seam: refusing to apply: ",
		".opencode/skills/ghost-skill is a regular file, not a directory (a managed file would be written into it)",
		"nothing was written",
		"Remove or move it aside by hand",
	)

	// Nothing was written: second-skill never reached the disk, the blocker
	// still stands, and the whole managed tree is byte-identical.
	if pathExists(t, filepath.Join(root, ".opencode", "skills", "second-skill", "SKILL.md")) {
		t.Error("second-skill must NOT be written when the apply is refused before any write")
	}
	if got, err := os.ReadFile(ghostDir); err != nil || string(got) != "BLOCKER" {
		t.Errorf("the planted blocker must be left exactly as it was; got %q err=%v", got, err)
	}
	if afterTree := harnessTreeDigest(t, root); afterTree != beforeTree {
		t.Errorf("the managed tree must be byte-identical after a refused update (digest %s before, %s after)", beforeTree, afterTree)
	}
}

// TestSeamOrphan_ManifestUntouched_OnNonSkillDestinationRefused
// (P1-SUBSTRATE-001 fixture — re-targeted): the companion layout, a NON-skill
// managed destination (the rendered agent file) turned into a DIRECTORY so its
// WriteFile failed with EISDIR, is likewise refused before any write. The
// generation-wide manifest gate this fixture once tripped (a failed write of
// ANY managed destination suppresses the manifest persist) is still exercised,
// after the preflight, by TestSeamUpdate_PartialWriteFailure_AfterThePreflight;
// here the stronger property is pinned: with a non-regular destination nothing
// runs at all.
func TestSeamOrphan_ManifestUntouched_OnNonSkillDestinationRefused(t *testing.T) {
	root := renderBaseline(t)
	writeTestSkillPack(t, root, "second-skill", "# second-skill\n")
	// The layout the preflight refuses: a directory where a managed file belongs.
	agentFile := filepath.Join(root, ".opencode", "agents", "build.md")
	if err := os.RemoveAll(agentFile); err != nil {
		t.Fatalf("remove agent file: %v", err)
	}
	if err := os.MkdirAll(agentFile, 0o755); err != nil {
		t.Fatalf("plant blocker dir at agent file path: %v", err)
	}
	beforeTree := harnessTreeDigest(t, root)

	assertUpdateRefusedBeforeAnyWrite(t, root,
		"seam: refusing to apply: ",
		".opencode/agents/build.md is a directory, not a regular file",
		"nothing was written",
		"Remove or move it aside by hand",
	)

	// Nothing was written: second-skill never reached the disk, build.md is
	// still a directory, and the whole managed tree is byte-identical.
	if pathExists(t, filepath.Join(root, ".opencode", "skills", "second-skill", "SKILL.md")) {
		t.Error("second-skill must NOT be written when the apply is refused before any write")
	}
	if info, err := os.Lstat(agentFile); err != nil || !info.IsDir() {
		t.Errorf("the planted blocker must be left exactly as it was; got info=%v err=%v", info, err)
	}
	if afterTree := harnessTreeDigest(t, root); afterTree != beforeTree {
		t.Errorf("the managed tree must be byte-identical after a refused update (digest %s before, %s after)", beforeTree, afterTree)
	}
}

// TestSeamOrphan_MixedDirectory_FileAccurateReporting (ship-review blocker #2):
// when ONE file in a skill directory is orphaned (source removed) while a SIBLING
// file in the SAME directory is still actively rendered, the orphan notice must
// be FILE-ACCURATE: it names the specific orphaned file by its full destination
// path, and the guidance removes only that FILE (warning against whole-directory
// removal while an active file remains). This is the regression guard against the
// old whole-directory "delete .opencode/skills/<name>/" advice, which would have
// nuked the still-active sibling.
func TestSeamOrphan_MixedDirectory_FileAccurateReporting(t *testing.T) {
	root := t.TempDir()
	seamInstallInto(t, root)
	writeProfile(t, root, testPackSelects)
	// One skill dir carrying TWO source files.
	writeTestSkillPack(t, root, "ghost-skill", "# ghost-skill\n")
	writeTestSkillFile(t, root, "ghost-skill", "NOTES.md", "# ghost notes\n")
	if out, err := seamUpdateOut(t, root); err != nil {
		t.Fatalf("baseline render of the two-file skill: %v (out=%q)", err, out)
	}
	// Both files rendered and recorded — the mixed-dir precondition.
	dests := manifestDestSet(t, root)
	if !dests[".opencode/skills/ghost-skill/SKILL.md"] || !dests[".opencode/skills/ghost-skill/NOTES.md"] {
		t.Fatalf("baseline must record BOTH skill files in the dir; got %v", dests)
	}
	// Remove ONLY NOTES.md's source. SKILL.md stays active. NOTES.md becomes an
	// orphan living in a dir that still has an actively-rendered file.
	removeTestSkillFile(t, root, "ghost-skill", "NOTES.md")

	out, err := seamUpdateOut(t, root)
	if err != nil {
		t.Fatalf("update after partial source removal: %v (out=%q)", err, out)
	}
	if !orphanMarkerPresent(out) {
		t.Fatalf("update must report the preserved orphan; got:\n%s", out)
	}
	// File-accurate: the SPECIFIC orphaned file is named by its destination path.
	if !strings.Contains(out, "NOTES.md") {
		t.Errorf("mixed-dir report must name the SPECIFIC orphaned FILE (NOTES.md); got:\n%s", out)
	}
	// The guidance must be file-level (not the old whole-directory advice): it
	// warns to verify EVERY file is orphaned before removing the directory.
	if !strings.Contains(out, "verifying EVERY file in it is orphaned") {
		t.Errorf("guidance must be file-level (verify-every-file before dir removal); got:\n%s", out)
	}
	// The active sibling is untouched on disk (only NOTES.md was orphaned).
	if !pathExists(t, filepath.Join(root, ".opencode", "skills", "ghost-skill", "SKILL.md")) {
		t.Error("the still-active SKILL.md must remain on disk (only NOTES.md was orphaned)")
	}
}

// TestOverlayChecker_ProjectLocalPackUnreadable_IsIndeterminate pins the
// tri-state contract's fail-safe for the path where the producer pack's
// project-local dir is UNREADABLE (a non-ErrNotExist stat error). Without the
// direct probe in CheckSource, OpenPackFor swallows that error, falls back to
// an absent embedded pack, and surfaces fs.ErrNotExist — which would
// false-positive as SourceMissing (a definite orphan). The fix classifies such
// a transient/unreadable state as SourceIndeterminate so a transient error
// never produces a false-positive orphan.
//
// The injection is deterministic and chmod-free: making the overlays PARENT a
// regular file causes os.Stat of overlays/<pack> to return ENOTDIR (verified to
// NOT satisfy errors.Is(err, fs.ErrNotExist)). This is a focused checker unit
// test; the downstream effects of SourceIndeterminate (Compare warns + skips the
// finding; NextManifest does not retain the stale record) are covered by
// internal/renderstate/manifest_test.go
// (TestCompare_SourceIndeterminate_NotFlagged_Warns,
// TestNextManifest_SourceIndeterminate_NotRetained).
func TestOverlayChecker_ProjectLocalPackUnreadable_IsIndeterminate(t *testing.T) {
	root := t.TempDir()
	// Normal project-local producer pack with one skill source.
	writeTestSkillPack(t, root, "ghost-skill", "# body\n")
	rec := renderstate.Record{
		DestinationPath:    renderstate.NormalizeDestination(".opencode/skills/ghost-skill/SKILL.md"),
		ProducerKind:       "overlay_skill",
		OverlayPack:        "orphan-test",
		SourceRelativePath: "skills/ghost-skill/SKILL.md",
	}
	checker := overlaySkillSourceChecker{target: root}

	// Baseline: source present and readable -> SourcePresent.
	if got := checker.CheckSource(rec); got != renderstate.SourcePresent {
		t.Fatalf("baseline (source present): got %s want %s", got, renderstate.SourcePresent)
	}

	// Source removed -> confirmed missing (definite-orphan candidate).
	removeTestSkillSource(t, root, "ghost-skill")
	if got := checker.CheckSource(rec); got != renderstate.SourceMissing {
		t.Fatalf("removed source: got %s want %s", got, renderstate.SourceMissing)
	}

	// Now corrupt the producer-pack dir state so os.Stat returns a
	// non-ErrNotExist error (ENOTDIR via a file where the overlays dir is
	// expected). The source is still genuinely absent underneath, but the
	// producer-pack state is indeterminate — the checker must NOT fall through
	// to the embedded pack and false-positive as SourceMissing.
	overlaysDir := filepath.Join(root, filepath.FromSlash(overlay.ProjectOverlaysSubdir))
	if err := os.RemoveAll(overlaysDir); err != nil {
		t.Fatalf("remove overlays dir: %v", err)
	}
	if err := os.WriteFile(overlaysDir, []byte("x"), 0o644); err != nil {
		t.Fatalf("plant file at overlays path: %v", err)
	}
	if got := checker.CheckSource(rec); got != renderstate.SourceIndeterminate {
		t.Fatalf("unreadable project-local pack: got %s want %s (must not false-positive as missing)", got, renderstate.SourceIndeterminate)
	}
}
