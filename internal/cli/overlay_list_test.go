package cli

// overlay_list_test.go covers `vh-agent-harness overlay list` — the discovery
// command that enumerates every pack (embedded + project-local) with its source
// + selected status. Coverage targets the core incident fix: a
// shipped-but-unselected pack MUST surface as "available", never as absent.
//
// The hermetic tests use a clean temp dir (no profile) so the assertions rest
// only on the embedded corpus, not on this dogfood repo's profile state.

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/vhqtvn/vh-agent-harness/internal/overlay"
)

// runOverlayListIn runs `overlay list` with the given target and args,
// returning the combined output buffer + the returned error. It resets the
// package-level overlayListFl so tests do not leak flag state.
func runOverlayListIn(t *testing.T, target string, args ...string) (string, error) {
	t.Helper()
	overlayListFl = &overlayListFlags{target: target}
	cmd, buf := newOutCmd()
	err := runOverlayList(cmd, args)
	return buf.String(), err
}

// packLine returns the first output line mentioning name, or "" if none. Used
// to assert a pack's status appears on the SAME line as its name (grep-friendly).
func packLine(t *testing.T, out, name string) string {
	t.Helper()
	for _, line := range strings.Split(out, "\n") {
		if strings.Contains(line, name) {
			return line
		}
	}
	t.Fatalf("output has no line mentioning %q\n--- output ---\n%s", name, out)
	return ""
}

// TestOverlayList_ShowsEveryShippedPack confirms `overlay list` projects the
// FULL shipped set (every embedded pack), not just already-selected ones.
// This is the core enumeration fix: no shipped pack is invisible.
func TestOverlayList_ShowsEveryShippedPack(t *testing.T) {
	dir := t.TempDir() // clean repo: no profile, no project-local packs
	out, err := runOverlayListIn(t, dir)
	if err != nil {
		t.Fatalf("overlay list: unexpected error %v (out=%q)", err, out)
	}
	for _, name := range []string{
		"auto-classifier-pilot",
		"contract-invariant-audit-pilot",
		"formal-verification-pilot",
		"release",
		"repo-mail",
		"resolve-first-pilot",
		"rule-text-pilot",
		"zai-max-output-tokens",
	} {
		if !strings.Contains(out, name) {
			t.Errorf("overlay list output missing shipped pack %q\n--- output ---\n%s", name, out)
		}
	}
}

// TestOverlayList_AutoClassifierAvailableInCleanRepo is the incident crux: in a
// repo that does NOT select auto-classifier-pilot, `overlay list` visibly shows
// it as AVAILABLE — never absent. (The 2026-08-06 incident had a coordinator
// conclude auto-classifier-pilot "does not exist" and authorize a rebuild while
// it ships embedded.) This test is hermetic: a clean temp dir selects nothing.
func TestOverlayList_AutoClassifierAvailableInCleanRepo(t *testing.T) {
	dir := t.TempDir()
	out, err := runOverlayListIn(t, dir)
	if err != nil {
		t.Fatalf("overlay list: unexpected error %v (out=%q)", err, out)
	}
	line := packLine(t, out, "auto-classifier-pilot")
	if !strings.Contains(line, "available") {
		t.Errorf("auto-classifier-pilot should be 'available' in a clean repo; line=%q", line)
	}
	if strings.Contains(line, "selected") {
		t.Errorf("auto-classifier-pilot should NOT be 'selected' in a clean repo; line=%q", line)
	}
	// Source attribution: it ships embedded.
	if !strings.Contains(line, "embedded") {
		t.Errorf("auto-classifier-pilot line should show source 'embedded'; line=%q", line)
	}
}

// TestOverlayList_ReleaseAvailableInCleanRepo confirms the release pack (the
// dual-selectable capability pack) shows as available when neither selected via
// overlays nor via capabilities:[core/release].
func TestOverlayList_ReleaseAvailableInCleanRepo(t *testing.T) {
	dir := t.TempDir()
	out, err := runOverlayListIn(t, dir)
	if err != nil {
		t.Fatalf("overlay list: unexpected error %v (out=%q)", err, out)
	}
	line := packLine(t, out, "release")
	if !strings.Contains(line, "available") {
		t.Errorf("release should be 'available' in a clean repo; line=%q", line)
	}
}

// TestOverlayList_DefaultOnPilotsSelected confirms the three default-on
// skills-only pilots surface as 'selected' (they render via platform-default
// feature keys) even when not listed under overlays:. This prevents the inverse
// false impression — a rendering pack reported as merely "available".
func TestOverlayList_DefaultOnPilotsSelected(t *testing.T) {
	dir := t.TempDir()
	out, err := runOverlayListIn(t, dir)
	if err != nil {
		t.Fatalf("overlay list: unexpected error %v (out=%q)", err, out)
	}
	for _, pilot := range []string{
		"formal-verification-pilot",
		"resolve-first-pilot",
		"contract-invariant-audit-pilot",
	} {
		line := packLine(t, out, pilot)
		if !strings.Contains(line, "selected") {
			t.Errorf("default-on pilot %s should be 'selected' (feature-default-on); line=%q", pilot, line)
		}
	}
}

// TestOverlayList_ProjectLocalPackSource confirms a project-local pack at
// <target>/.vh-agent-harness/overlays/<name>/ is enumerated with source
// "project-local" (the project-wins attribution KnownPacksFor shares with
// OpenPackFor).
func TestOverlayList_ProjectLocalPackSource(t *testing.T) {
	dir := t.TempDir()
	packDir := filepath.Join(dir, ".vh-agent-harness", "overlays", "acme-custom")
	if err := os.MkdirAll(packDir, 0o755); err != nil {
		t.Fatalf("mkdir %s: %v", packDir, err)
	}
	out, err := runOverlayListIn(t, dir)
	if err != nil {
		t.Fatalf("overlay list: unexpected error %v (out=%q)", err, out)
	}
	line := packLine(t, out, "acme-custom")
	if !strings.Contains(line, "project-local") {
		t.Errorf("acme-custom (project-local pack) should show source 'project-local'; line=%q", line)
	}
}

// TestOverlayList_GrepFriendlyHeader confirms the table carries a header line
// and the footer points at the discovery + enable commands, so an agent can
// parse the output and know the next step.
func TestOverlayList_GrepFriendlyHeader(t *testing.T) {
	dir := t.TempDir()
	out, err := runOverlayListIn(t, dir)
	if err != nil {
		t.Fatalf("overlay list: unexpected error %v (out=%q)", err, out)
	}
	for _, want := range []string{
		"PACK", // header
		"SOURCE",
		"STATUS",
		"vh-agent-harness overlay docs <name>",
		"overlays:",
	} {
		if !strings.Contains(out, want) {
			t.Errorf("overlay list output missing %q\n--- output ---\n%s", want, out)
		}
	}
}

// TestOverlay_ReleaseDualSelectionViaCapabilities confirms the release pack is
// marked 'selected' when core/release appears under `capabilities:` (the
// dual-selection path; both overlays:[release] and capabilities:[core/release]
// converge). This pins the capability-manifest dual-selection logic.
func TestOverlay_ReleaseDualSelectionViaCapabilities(t *testing.T) {
	dir := t.TempDir()
	vh := filepath.Join(dir, ".vh-agent-harness")
	if err := os.MkdirAll(vh, 0o755); err != nil {
		t.Fatal(err)
	}
	// A schema-valid profile that selects core/release via capabilities and
	// opts OUT of all default-on pilots so only release's selection is under
	// test (no pilot feature noise).
	profile := "profile: minimal\n" +
		"features:\n" +
		"  backlog: true\n" +
		"  formal-verification-pilot: false\n" +
		"  resolve-first-pilot: false\n" +
		"  contract-invariant-audit-pilot: false\n" +
		"overlays: []\n" +
		"capabilities:\n" +
		"  - core/release\n"
	if err := os.WriteFile(filepath.Join(vh, "vh-harness-profile.yml"), []byte(profile), 0o644); err != nil {
		t.Fatal(err)
	}
	out, err := runOverlayListIn(t, dir)
	if err != nil {
		t.Fatalf("overlay list: unexpected error %v (out=%q)", err, out)
	}
	line := packLine(t, out, "release")
	if !strings.Contains(line, "selected") {
		t.Errorf("release should be 'selected' via capabilities:[core/release]; line=%q", line)
	}
}

// TestOverlayList_TransitiveHardDepShowsSelected is the F4 crux made hermetic:
// a pack (B) that PROVIDES a capability another selected pack (A) hard-deps on
// renders transitively, so it MUST surface as 'selected' — never merely
// 'available'. This is the render-closure semantics the documented contract
// ("Selected = renders on the next update") promises, exercised against a clean
// temp repo with a synthetic project-local selector pack.
//
// Fixture (mirrors the dogfood repo's real harness-dogfood -> core/release
// edge, but hermetic to a temp dir):
//   - Pack A "transitive-selector" (project-local) declares capability id
//     "test/transitive-selector" with hard_deps: [core/release]. It is selected
//     ONLY via `overlays:` (NOT via capabilities:).
//   - Pack B "release" is the EMBEDDED pack whose manifest provides core/release
//     and hard-deps on core/gated-commit. It is NOT directly selected: it is not
//     in `overlays:` and core/release is not in `capabilities:`.
//
// Before the F4 fix, packSelected tested only the 3 direct signals and reported
// `release` as `available` (the bug). After the fix, selection is membership in
// the canonical render pack-set (resolveCapabilityAnswers output, the same
// closure the render seam consumes), so `release` is `selected`.
func TestOverlayList_TransitiveHardDepShowsSelected(t *testing.T) {
	dir := t.TempDir()
	// Materialize a project-local selector pack whose capability hard-deps on
	// core/release. Reuses overlay.ProjectOverlaysSubdir so the path matches the
	// real pack layout discoverPackContributions / OpenPackFor walk.
	packDir := filepath.Join(dir, filepath.FromSlash(overlay.ProjectOverlaysSubdir), "transitive-selector")
	if err := os.MkdirAll(packDir, 0o755); err != nil {
		t.Fatalf("mkdir selector pack: %v", err)
	}
	// Manifest: id test/transitive-selector, hard-deps on core/release (which the
	// embedded `release` pack provides). This is the transitive edge under test.
	manifest := "id: test/transitive-selector\n" +
		"provides:\n" +
		"  - transitive-selector-agent\n" +
		"hard_deps:\n" +
		"  - core/release\n" +
		"optional_deps: []\n"
	if err := os.WriteFile(filepath.Join(packDir, "capability-manifest.yml"), []byte(manifest), 0o644); err != nil {
		t.Fatalf("write selector manifest: %v", err)
	}

	// Profile selects the selector pack via `overlays:` ONLY. It opts out of all
	// default-on pilots (so the only selected packs are the selector + its
	// transitive closure) and declares NO explicit capabilities (so core/release
	// is reached ONLY through the selector's hard_dep closure).
	profile := "profile: minimal\n" +
		"features:\n" +
		"  formal-verification-pilot: false\n" +
		"  resolve-first-pilot: false\n" +
		"  contract-invariant-audit-pilot: false\n" +
		"overlays:\n" +
		"  - transitive-selector\n" +
		"capabilities: []\n"
	writeProfile(t, dir, profile)

	out, err := runOverlayListIn(t, dir)
	if err != nil {
		t.Fatalf("overlay list: unexpected error %v (out=%q)", err, out)
	}

	// `release` (embedded) must surface as selected: it renders transitively via
	// transitive-selector -> core/release, even though it is NOT directly
	// selected (not in overlays:, core/release not in capabilities:).
	releaseLine := packLine(t, out, "release")
	if !strings.Contains(releaseLine, "selected") {
		t.Errorf("release should be 'selected' (transitive via transitive-selector -> core/release); line=%q", releaseLine)
	}
	if strings.Contains(releaseLine, "available") {
		t.Errorf("release must NOT be 'available' when it renders transitively; line=%q", releaseLine)
	}

	// The directly-selected selector pack must also surface as selected.
	selectorLine := packLine(t, out, "transitive-selector")
	if !strings.Contains(selectorLine, "selected") {
		t.Errorf("transitive-selector should be 'selected' (directly via overlays:); line=%q", selectorLine)
	}

	// Sanity: a pack NOT in the closure (repo-mail, which no selection reaches)
	// must remain 'available' — the fix must not over-report unrelated packs.
	mailLine := packLine(t, out, "repo-mail")
	if !strings.Contains(mailLine, "available") {
		t.Errorf("repo-mail should remain 'available' (no selection reaches it); line=%q", mailLine)
	}
}

// TestOverlayList_TransitiveHardDepParity_RenderSeam is the RENDER half of the
// "Selected = renders" parity for the transitive-closure case — the deferred
// coverage from the overlay-list selection fix (production landed in 39b10a2).
//
// Its DISPLAY twin (TestOverlayList_TransitiveHardDepShowsSelected, above) proves
// `overlay list` reports `release` as `selected` for a selector pack that
// hard-deps on core/release. That proves only the DISPLAY projection. The RENDER
// half was code-verified by construction (seam.go renderSeamStaging calls
// resolveCapabilityAnswers — the SAME function renderPackSet wraps for
// `overlay list`) but NOT test-exercised for the transitive case. This test runs
// the real RENDER seam (the update render path that consumes
// resolveCapabilityAnswers' renderPacks) against the SAME fixture and asserts
// `release` actually renders (releaser.md lands on disk + the releaser agent
// registers). display==render is now end-to-end asserted, not just display-side.
//
// This is genuinely new coverage: the existing render tests select release
// DIRECTLY (overlays:[release] in TestSeamRender_ReleaseViaOverlaysConvergesWithCapabilities
// or capabilities:[core/release] in TestSeamRender_ReleaseViaCapabilitiesRendersPackAndClosure);
// none exercises the TRANSITIVE path (a selector pack whose hard_dep pulls
// release) through the real seam.
func TestOverlayList_TransitiveHardDepParity_RenderSeam(t *testing.T) {
	root := t.TempDir()
	seamInstallInto(t, root)

	// SAME fixture as the DISPLAY twin: a project-local selector pack whose
	// capability hard-deps on core/release, selected via overlays: ONLY (NOT via
	// capabilities:). The release pack is reached ONLY through the transitive
	// hard_dep closure.
	packDir := filepath.Join(root, filepath.FromSlash(overlay.ProjectOverlaysSubdir), "transitive-selector")
	if err := os.MkdirAll(packDir, 0o755); err != nil {
		t.Fatalf("mkdir selector pack: %v", err)
	}
	manifest := "id: test/transitive-selector\n" +
		"provides:\n" +
		"  - transitive-selector-agent\n" +
		"hard_deps:\n" +
		"  - core/release\n" +
		"optional_deps: []\n"
	if err := os.WriteFile(filepath.Join(packDir, "capability-manifest.yml"), []byte(manifest), 0o644); err != nil {
		t.Fatalf("write selector manifest: %v", err)
	}
	profile := "profile: minimal\n" +
		"features:\n" +
		"  formal-verification-pilot: false\n" +
		"  resolve-first-pilot: false\n" +
		"  contract-invariant-audit-pilot: false\n" +
		"overlays:\n" +
		"  - transitive-selector\n" +
		"capabilities: []\n"
	writeProfile(t, root, profile)

	// 1. The pack-set the render seam consumes (resolveCapabilityAnswers — the
	//    exact call seam.go renderSeamStaging makes) INCLUDES `release` for this
	//    fixture. This is the render-side pack-set assertion that matches the
	//    display's "selected" report.
	_, packs, _, _, err := resolveCapabilityAnswers(root, nil)
	if err != nil {
		t.Fatalf("resolveCapabilityAnswers (the render-seam pack-set source): %v", err)
	}
	if !containsPack(packs, "release") {
		t.Errorf("render-seam pack set must INCLUDE release for the transitive fixture (display==render); got %v", packs)
	}

	// 2. Run the real render seam (the update path that consumes those packs).
	if out, err := seamUpdateOut(t, root); err != nil {
		t.Fatalf("seam update (render) for the transitive fixture: %v (out=%q)", err, out)
	}

	// 3. release rendered transitively: the agent file lands on disk AND the
	//    agent registers in opencode.jsonc — the observable proof the render seam
	//    produced release, matching what `overlay list` reports as `selected`.
	relPath := filepath.Join(root, ".opencode", "agents", "releaser.md")
	if _, err := os.Stat(relPath); err != nil {
		t.Errorf("releaser.md must land on disk when release renders transitively (render==display): %v", err)
	}
	rendered := parseRenderedAgents(t, root)
	if !rendered["releaser"] {
		t.Errorf("releaser agent must register in opencode.jsonc when release renders transitively; rendered=%v", rendered)
	}
}

// TestOverlayList_FallbackOnResolverErrorStaysNonFatal covers the
// renderOK==false fallback path in loadPackSelection/isSelected. On a resolver
// or catalog error, `overlay list` MUST stay non-fatal (exit 0) and degrade to
// the legacy direct selection signals (overlays: list membership + capability
// dual-selection + feature pilots) rather than crashing, erroring, or
// over-reporting.
//
// Hermetic error injection: a project-local pack with a MALFORMED
// capability-manifest.yml. ReadCapabilityManifest errors on broken YAML (see
// TestReadCapabilityManifest_MalformedYAMLErrors), which makes
// discoverPackContributions fail-closed (profile.go), which makes
// resolveCapabilityAnswers error, which makes renderPackSet return ok=false,
// which sets renderOK=false in loadPackSelection. Enumeration (KnownPacksFor)
// is unaffected — it reads directory names only — so the malformed pack still
// surfaces in the list; only its selection-state computation degrades.
//
// This is genuinely new coverage: no existing test exercises the renderOK==false
// branch of isSelected (every other test runs against a resolver that succeeds).
func TestOverlayList_FallbackOnResolverErrorStaysNonFatal(t *testing.T) {
	dir := t.TempDir()
	// A project-local pack whose capability-manifest.yml is broken YAML. This is
	// the fail-closed trigger: ReadCapabilityManifest returns (zero, false, err)
	// on malformed YAML, so discoverPackContributions returns the wrapped error
	// and the render-set read degrades to the direct signals.
	packDir := filepath.Join(dir, filepath.FromSlash(overlay.ProjectOverlaysSubdir), "broken-manifest-pack")
	if err := os.MkdirAll(packDir, 0o755); err != nil {
		t.Fatalf("mkdir broken pack: %v", err)
	}
	malformed := []byte("id: [unclosed\n  - badly: : : indented")
	if err := os.WriteFile(filepath.Join(packDir, "capability-manifest.yml"), malformed, 0o644); err != nil {
		t.Fatalf("write malformed manifest: %v", err)
	}
	// Profile selects broken-manifest-pack via overlays: ONLY and opts out of all
	// default-on pilots, so the ONLY direct signal in play is the overlays:
	// membership of broken-manifest-pack.
	profile := "profile: minimal\n" +
		"features:\n" +
		"  formal-verification-pilot: false\n" +
		"  resolve-first-pilot: false\n" +
		"  contract-invariant-audit-pilot: false\n" +
		"overlays:\n" +
		"  - broken-manifest-pack\n" +
		"capabilities: []\n"
	writeProfile(t, dir, profile)

	// F3 / renderOK=false precondition: prove the malformed manifest actually
	// reaches the resolver before asserting the OBSERVABLE fallback below. This
	// calls the precise layer `overlay list` consumes (renderPackSet — the same
	// call whose `ok` becomes renderOK in loadPackSelection) and requires
	// ok==false, packs empty. Without it, the observable assertions below could
	// pass even if a future resolver silently ignored the malformed fixture.
	if packs, ok := renderPackSet(dir); ok || len(packs) != 0 {
		t.Fatalf("renderPackSet must return ok=false, packs empty for the malformed manifest (the renderOK=false precondition for the fallback under test); got ok=%v packs=%v", ok, packs)
	}

	// CRUX: `overlay list` MUST stay exit 0 — renderOK==false is non-fatal.
	out, err := runOverlayListIn(t, dir)
	if err != nil {
		t.Fatalf("overlay list must stay exit 0 under a resolver error (renderOK=false fallback); got err=%v (out=%q)", err, out)
	}

	// Degrade to direct signals: broken-manifest-pack (listed under overlays:)
	// surfaces as 'selected' via the fallback overlays: membership check — NOT via
	// the render-set (which is nil under the fallback).
	brokenLine := packLine(t, out, "broken-manifest-pack")
	if !strings.Contains(brokenLine, "selected") {
		t.Errorf("broken-manifest-pack should be 'selected' via the fallback overlays: direct signal; line=%q", brokenLine)
	}

	// No over-reporting: release (not in overlays:, not in capabilities:, not a
	// feature pilot) MUST stay 'available' under the fallback. A degraded
	// resolver-error path must not invent a selection the direct signals do not
	// support — that would be the false positive this command exists to avoid.
	releaseLine := packLine(t, out, "release")
	if !strings.Contains(releaseLine, "available") {
		t.Errorf("release should remain 'available' under the fallback (no direct signal selects it); line=%q", releaseLine)
	}
	if strings.Contains(releaseLine, "selected") {
		t.Errorf("release must NOT be 'selected' under the fallback (over-reporting); line=%q", releaseLine)
	}
}

// --- overlay parent command: unknown-verb non-zero exit -------------------

// TestOverlay_NoArgsPrintsHelp confirms bare `vh-agent-harness overlay` (no
// subcommand) prints the parent help and exits 0 — the documented behavior the
// new parent RunE preserves.
func TestOverlay_NoArgsPrintsHelp(t *testing.T) {
	out, err := executeCapture(t, []string{"overlay"})
	if err != nil {
		t.Fatalf("bare `overlay`: want nil error (exit 0, print help), got %v", err)
	}
	for _, want := range []string{"list", "docs", "new"} {
		if !strings.Contains(out, want) {
			t.Errorf("bare `overlay` help should list the %q subcommand; got:\n%s", want, out)
		}
	}
}

// TestOverlay_UnknownVerbIsAnError confirms a genuinely-unknown overlay verb
// (e.g. `overlay frob`) exits non-zero instead of silently printing parent help
// and looking like success. This is the silent-false-negative path surface 3
// closes: previously `overlay <typo>` printed help and exited 0.
func TestOverlay_UnknownVerbIsAnError(t *testing.T) {
	_, err := executeCapture(t, []string{"overlay", "frob"})
	if err == nil {
		t.Fatal("unknown overlay verb `overlay frob`: want non-nil error (non-zero exit), got nil")
	}
}
