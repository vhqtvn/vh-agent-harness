package cli

// Render-seam and registry tests for the `zai-max-output-tokens` overlay pack
// and the inert core shim (2026-12-06).
//
// The policy (a chat.params plugin that assigns the request's output
// allowance for matched models) moved from the core plugin
// `.opencode/plugins/maxoutputtokens.js` — which every install already has —
// into the pack unit `.opencode/plugins/maxoutputtokens-zai.js`. These tests
// pin what the REAL seam (the same install/update/doctor paths the CLI runs)
// does to both files:
//
//   - a fresh full-recipe install renders both units; `--minimal` renders only
//     the shim (the recipe is the default-in vehicle, and only for fresh
//     installs);
//   - an EXISTING install whose live core plugin still carries the former
//     policy bytes (pinned to the bytes committed at cfca9e2) is upgraded to
//     the shim by the managed overwrite, and receives the pack plugin only
//     once the profile selects the pack by hand;
//   - the shim is platform_managed: a hand-edited live copy is preserved, a
//     deleted one stays absent (origin-hash divergence check) — so a preserved
//     legacy copy may keep running the former policy;
//   - the pack unit is overlay_extension: while the pack is selected an edit
//     is overwritten and a deletion is restored on every update, and a
//     DESELECTED pack leaves its rendered copy in place (it keeps loading).
//     That is why the opt-out is a FILE the project owns, never an edit to
//     the plugin and never a deselection;
//   - a pack unit at the core plugin's own live path fails closed (shadow
//     rule) — the reason the pack plugin has a distinct file name.

import (
	"bytes"
	"encoding/json"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/vhqtvn/vh-agent-harness/internal/originhash"
	"github.com/vhqtvn/vh-agent-harness/internal/overlay"
)

const (
	zaiOutputCapPackName = "zai-max-output-tokens"

	// coreOutputCapShimRel is the core plugin's live path (platform_managed;
	// now an inert compatibility shim).
	coreOutputCapShimRel = ".opencode/plugins/maxoutputtokens.js"

	// packOutputCapPluginRel is the pack unit's live path (overlay_extension
	// while the pack is selected).
	packOutputCapPluginRel = ".opencode/plugins/maxoutputtokens-zai.js"

	// outputCapOptOutRel is the per-project opt-out file. Never rendered,
	// seeded or written by the harness.
	outputCapOptOutRel = ".opencode/repo-configs/maxoutputtokens-zai.json"

	// cfca9e2CorePluginFixture holds the core plugin bytes as committed at
	// cfca9e2 — the last revision that carried the policy in core — captured
	// with `git show cfca9e2:templates/core/.opencode/plugins/maxoutputtokens.js`
	// and pinned by cfca9e2CorePluginDigest below (sha256
	// a775371f83b8deff13611f9be6feef45c8a97662cf9a8ddf2df50abfba1dc42a; the
	// test refuses to run against a fixture that is not those exact bytes).
	cfca9e2CorePluginFixture = "testdata/maxoutputtokens-cfca9e2.js"
	cfca9e2CorePluginDigest  = originhash.DigestPrefix + "a775371f83b8deff13611f9be6feef45c8a97662cf9a8ddf2df50abfba1dc42a"
)

// embeddedOutputCapShim returns the core shim bytes a built binary ships.
func embeddedOutputCapShim(t *testing.T) []byte {
	t.Helper()
	return embeddedCoreFile(t, coreOutputCapShimRel)
}

// embeddedOutputCapPackPlugin returns the pack unit bytes a built binary
// ships (read straight from the embedded pack).
func embeddedOutputCapPackPlugin(t *testing.T) []byte {
	t.Helper()
	pack, err := overlay.OpenPack(zaiOutputCapPackName)
	if err != nil {
		t.Fatalf("OpenPack(%s): %v", zaiOutputCapPackName, err)
	}
	raw, err := fs.ReadFile(pack.FS, strings.TrimPrefix(packOutputCapPluginRel, ".opencode/"))
	if err != nil {
		t.Fatalf("read embedded pack plugin: %v", err)
	}
	return raw
}

func readLive(t *testing.T, root, rel string) []byte {
	t.Helper()
	raw, err := os.ReadFile(filepath.Join(root, filepath.FromSlash(rel)))
	if err != nil {
		t.Fatalf("read live %s: %v", rel, err)
	}
	return raw
}

func liveExists(root, rel string) bool {
	_, err := os.Stat(filepath.Join(root, filepath.FromSlash(rel)))
	return err == nil
}

// linesMentioning returns the lines of out that contain needle (for pinning
// what a seam run REPORTED about a path, independent of line order).
func linesMentioning(out, needle string) []string {
	var out2 []string
	for _, line := range strings.Split(out, "\n") {
		if strings.Contains(line, needle) {
			out2 = append(out2, strings.TrimSpace(line))
		}
	}
	return out2
}

// cfca9e2CorePluginBytes loads the fixture and refuses anything that is not
// the exact bytes committed at cfca9e2.
func cfca9e2CorePluginBytes(t *testing.T) []byte {
	t.Helper()
	raw, err := os.ReadFile(cfca9e2CorePluginFixture)
	if err != nil {
		t.Fatalf("read fixture %s: %v", cfca9e2CorePluginFixture, err)
	}
	if got := originhash.Digest(raw); got != cfca9e2CorePluginDigest {
		t.Fatalf("fixture %s is not the cfca9e2 core plugin: digest %s, want %s", cfca9e2CorePluginFixture, got, cfca9e2CorePluginDigest)
	}
	if bytes.Equal(raw, embeddedOutputCapShim(t)) {
		t.Fatalf("fixture must differ from the current shim, or the upgrade under test is vacuous")
	}
	return raw
}

// --- (10) fresh installs ---------------------------------------------------------

// TestZaiMaxOutputTokens_FreshFullInstallStagesPackPlugin_MinimalDoesNot: the
// frozen full recipe is the default-in vehicle. A bare greenfield install (the
// recipe) renders BOTH the shim and the pack plugin; `--minimal` seeds the
// core default and renders only the shim. Neither ever seeds the opt-out file.
func TestZaiMaxOutputTokens_FreshFullInstallStagesPackPlugin_MinimalDoesNot(t *testing.T) {
	shim := embeddedOutputCapShim(t)
	packPlugin := embeddedOutputCapPackPlugin(t)

	full := t.TempDir()
	seamInstallInto(t, full)
	if got := readLive(t, full, coreOutputCapShimRel); !bytes.Equal(got, shim) {
		t.Errorf("full install: the core shim must land byte-identical to the embedded corpus")
	}
	if got := readLive(t, full, packOutputCapPluginRel); !bytes.Equal(got, packPlugin) {
		t.Errorf("full install: the pack plugin must land byte-identical to the embedded pack unit")
	}
	if liveExists(full, outputCapOptOutRel) {
		t.Errorf("full install must never seed the opt-out file %s", outputCapOptOutRel)
	}

	minimal := t.TempDir()
	seamInstallMinimalInto(t, minimal)
	if got := readLive(t, minimal, coreOutputCapShimRel); !bytes.Equal(got, shim) {
		t.Errorf("--minimal install: the core shim must land byte-identical to the embedded corpus")
	}
	if liveExists(minimal, packOutputCapPluginRel) {
		t.Errorf("--minimal install must NOT render the pack plugin %s (the core default selects no overlays)", packOutputCapPluginRel)
	}
	if liveExists(minimal, outputCapOptOutRel) {
		t.Errorf("--minimal install must never seed the opt-out file %s", outputCapOptOutRel)
	}
}

// --- (11) upgrade from the cfca9e2 bytes -----------------------------------------

// TestZaiMaxOutputTokens_UpgradeFromCfca9e2CorePluginLandsShim_PackStaysOptIn
// is the migration crux at the seam. Fixture: an install whose live core
// plugin is the cfca9e2 policy bytes AND whose origin hash says the platform
// wrote those bytes (an unedited copy of the former core plugin). The managed
// overwrite must land the shim — that overwrite is what retires the old
// behaviour — while the pack plugin stays ABSENT until the profile selects
// the pack by hand (the recipe is install-only and never reconciled).
func TestZaiMaxOutputTokens_UpgradeFromCfca9e2CorePluginLandsShim_PackStaysOptIn(t *testing.T) {
	root := t.TempDir()
	seamInstallMinimalInto(t, root) // an existing core-only install

	old := cfca9e2CorePluginBytes(t)
	shim := embeddedOutputCapShim(t)
	packPlugin := embeddedOutputCapPackPlugin(t)

	// The install predates this slice: its core plugin is the cfca9e2 bytes,
	// and the platform is the one that wrote them.
	if err := os.WriteFile(filepath.Join(root, filepath.FromSlash(coreOutputCapShimRel)), old, 0o644); err != nil {
		t.Fatalf("plant the cfca9e2 core plugin: %v", err)
	}
	fixOriginToLive(t, root, coreOutputCapShimRel)
	if got := readLive(t, root, coreOutputCapShimRel); !bytes.Equal(got, old) {
		t.Fatalf("fixture setup: the live core plugin must be the cfca9e2 bytes before the update")
	}
	if liveExists(root, packOutputCapPluginRel) {
		t.Fatalf("fixture setup: a pre-pack install must not have the pack plugin")
	}

	out, err := seamUpdateOut(t, root)
	if err != nil {
		t.Fatalf("update over the cfca9e2 core plugin: %v (out=%q)", err, out)
	}

	// (a) the managed overwrite landed the shim.
	if got := readLive(t, root, coreOutputCapShimRel); !bytes.Equal(got, shim) {
		t.Errorf("update must overwrite the unedited cfca9e2 core plugin with the shim; the live file still differs")
	}
	// (b) an existing install gets ONLY the shim: no pack plugin, no opt-out.
	if liveExists(root, packOutputCapPluginRel) {
		t.Errorf("an existing install must not gain the pack plugin without selecting the pack; found %s", packOutputCapPluginRel)
	}
	if liveExists(root, outputCapOptOutRel) {
		t.Errorf("update must never create the opt-out file %s", outputCapOptOutRel)
	}
	// (c) the origin store now records the shim (the next update sees it as unedited).
	storeAfter, err := originhash.Read(root)
	if err != nil {
		t.Fatalf("read origin store after update: %v", err)
	}
	if h, ok := storeAfter.Lookup(coreOutputCapShimRel); !ok || h != originhash.Digest(shim) {
		t.Errorf("origin hash after update = %q (present=%v), want the shim's %q", h, ok, originhash.Digest(shim))
	}

	// (d) selecting the pack by hand is the enable path for an existing install:
	// the operator adds it under `overlays:` in the live profile (everything
	// else in the profile stays as installed).
	liveProfile, err := os.ReadFile(filepath.Join(root, harnessProfileName))
	if err != nil {
		t.Fatalf("read live profile: %v", err)
	}
	const bareOverlays = "overlays: []\n"
	if !strings.Contains(string(liveProfile), bareOverlays) {
		t.Fatalf("fixture: an existing core-only install is expected to carry `overlays: []`;\nprofile:\n%s", liveProfile)
	}
	selected := strings.Replace(string(liveProfile), bareOverlays, "overlays:\n  - "+zaiOutputCapPackName+"\n", 1)
	writeProfile(t, root, selected)
	if out, err := seamUpdateOut(t, root); err != nil {
		t.Fatalf("update with the pack selected: %v (out=%q)", err, out)
	}
	if got := readLive(t, root, packOutputCapPluginRel); !bytes.Equal(got, packPlugin) {
		t.Errorf("a profile that selects the pack must land the pack plugin byte-identical to the embedded unit")
	}
	if dout := seamDoctorOut(t, root); !strings.Contains(dout, "result: HEALTHY") {
		t.Errorf("doctor must be HEALTHY with the shim + the selected pack; got:\n%s", dout)
	}
}

// --- (12) ownership: the shim is platform_managed, the pack unit is not ---------

// TestZaiMaxOutputTokens_ShimEditedCopyPreserved_DeletedCopyStaysAbsent: the
// shim keeps the former plugin's platform_managed class, so the origin-hash
// divergence check applies. A hand-edited live copy is PRESERVED (it may
// still be the former policy — the migration watch-out), and a deleted live
// copy stays absent; neither is restored or clobbered by an update.
func TestZaiMaxOutputTokens_ShimEditedCopyPreserved_DeletedCopyStaysAbsent(t *testing.T) {
	// Edited copy.
	edited := t.TempDir()
	seamInstallInto(t, edited)
	editedBytes := append(readLive(t, edited, coreOutputCapShimRel), []byte("\n// local edit: must survive vh-agent-harness update\n")...)
	if err := os.WriteFile(filepath.Join(edited, filepath.FromSlash(coreOutputCapShimRel)), editedBytes, 0o644); err != nil {
		t.Fatalf("edit the live shim: %v", err)
	}
	out, err := seamUpdateOut(t, edited)
	if err != nil {
		t.Fatalf("update over an edited shim: %v (out=%q)", err, out)
	}
	if got := readLive(t, edited, coreOutputCapShimRel); !bytes.Equal(got, editedBytes) {
		t.Errorf("an edited live copy of the core plugin must be PRESERVED by update (origin-hash divergence check)")
	}
	if len(linesMentioning(out, coreOutputCapShimRel)) == 0 {
		t.Errorf("update output must report the preserved core plugin; got:\n%s", out)
	}

	// Deleted copy.
	deleted := t.TempDir()
	seamInstallInto(t, deleted)
	if err := os.Remove(filepath.Join(deleted, filepath.FromSlash(coreOutputCapShimRel))); err != nil {
		t.Fatalf("delete the live shim: %v", err)
	}
	if out, err := seamUpdateOut(t, deleted); err != nil {
		t.Fatalf("update over a deleted shim: %v (out=%q)", err, out)
	}
	if liveExists(deleted, coreOutputCapShimRel) {
		t.Errorf("a deleted live copy of the core plugin must stay ABSENT after update (consumer delete is preserved)")
	}
}

// TestZaiMaxOutputTokens_PackUnitEditIsOverwritten_DeleteIsRestored: while
// the pack is selected, its unit is overlay_extension — overwritten from the
// embedded copy on every update. An edit does not survive and a deletion is
// restored. This is the mechanical reason the opt-out is a project-owned FILE
// and not an edit to the plugin.
func TestZaiMaxOutputTokens_PackUnitEditIsOverwritten_DeleteIsRestored(t *testing.T) {
	packPlugin := embeddedOutputCapPackPlugin(t)

	edited := t.TempDir()
	seamInstallInto(t, edited) // the full recipe selects the pack
	editedBytes := append(readLive(t, edited, packOutputCapPluginRel), []byte("\n// local edit: must NOT survive\n")...)
	if err := os.WriteFile(filepath.Join(edited, filepath.FromSlash(packOutputCapPluginRel)), editedBytes, 0o644); err != nil {
		t.Fatalf("edit the live pack unit: %v", err)
	}
	if out, err := seamUpdateOut(t, edited); err != nil {
		t.Fatalf("update over an edited pack unit: %v (out=%q)", err, out)
	}
	if got := readLive(t, edited, packOutputCapPluginRel); !bytes.Equal(got, packPlugin) {
		t.Errorf("an edit to a selected pack unit must be overwritten from the embedded copy on update")
	}

	deleted := t.TempDir()
	seamInstallInto(t, deleted)
	if err := os.Remove(filepath.Join(deleted, filepath.FromSlash(packOutputCapPluginRel))); err != nil {
		t.Fatalf("delete the live pack unit: %v", err)
	}
	if out, err := seamUpdateOut(t, deleted); err != nil {
		t.Fatalf("update over a deleted pack unit: %v (out=%q)", err, out)
	}
	if got := readLive(t, deleted, packOutputCapPluginRel); !bytes.Equal(got, packPlugin) {
		t.Errorf("a deleted selected pack unit must be restored from the embedded copy on update")
	}
}

// --- (14) deselection is not a disable --------------------------------------------

// TestZaiMaxOutputTokens_DeselectingPackLeavesInstalledCopyInPlace: removing
// the pack from `overlays:` stops staging its unit but leaves the rendered
// copy on disk — OpenCode keeps auto-loading it, so the policy stays active
// (and doctor's `output-cap-pack` check says so, as INFO, once a matching
// provider or model is configured). The per-project opt-out file is therefore
// the only lever that actually turns the policy off (documented in the pack
// README).
func TestZaiMaxOutputTokens_DeselectingPackLeavesInstalledCopyInPlace(t *testing.T) {
	// The doctor assertions below read the user-level OpenCode config (the
	// output-cap-pack check): keep the real one out of the fixture.
	home := isolateUserOpencodeConfig(t)
	root := t.TempDir()
	seamInstallInto(t, root) // the full recipe selects the pack
	packPlugin := readLive(t, root, packOutputCapPluginRel)

	// The operator removes the pack from the profile's overlays: list.
	profilePath := filepath.Join(root, harnessProfileName)
	live, err := os.ReadFile(profilePath)
	if err != nil {
		t.Fatalf("read profile: %v", err)
	}
	const entry = "  - " + zaiOutputCapPackName + "\n"
	if !strings.Contains(string(live), entry) {
		t.Fatalf("fixture: the full recipe must select %s;\nprofile:\n%s", zaiOutputCapPackName, live)
	}
	deselected := strings.Replace(string(live), entry, "", 1)
	writeProfile(t, root, deselected)

	out, err := seamUpdateOut(t, root)
	if err != nil {
		t.Fatalf("update after deselecting the pack: %v (out=%q)", err, out)
	}

	// The rendered copy stays, byte-identical, and is not reported as written.
	if got := readLive(t, root, packOutputCapPluginRel); !bytes.Equal(got, packPlugin) {
		t.Errorf("deselecting the pack must leave the installed copy in place (it keeps loading)")
	}
	if len(linesMentioning(out, packOutputCapPluginRel)) != 0 {
		t.Errorf("a deselected pack unit is not staged; update must not report it; got %v", linesMentioning(out, packOutputCapPluginRel))
	}
	// The core shim is unaffected by the deselection.
	if got := readLive(t, root, coreOutputCapShimRel); !bytes.Equal(got, embeddedOutputCapShim(t)) {
		t.Errorf("the core shim must stay in place after the pack is deselected")
	}
	// The deselected unit is unclassified (not a managed path), so the drift
	// checks neither report it nor fail on it. With NO matching provider or
	// model configured, doctor's output-cap-pack check has nothing to suggest
	// and does not name the copy either.
	dout := seamDoctorOut(t, root)
	if strings.Contains(dout, packOutputCapPluginRel) {
		t.Errorf("with nothing matching configured, doctor is not expected to report the deselected pack unit; got a mention of %s:\n%s", packOutputCapPluginRel, dout)
	}
	if !strings.Contains(dout, "result: HEALTHY") {
		t.Errorf("doctor stays HEALTHY after the pack is deselected (the residue is invisible to it); got:\n%s", dout)
	}
	// "Deselection is not a disable", said by doctor: once a matching
	// provider/model IS configured, the output-cap-pack check reports the
	// leftover copy as one INFO line saying it matches the shipped plugin —
	// never a WARN to re-add the pack, never a FAIL. See
	// doctor_output_cap_pack.go and README.agent.md.
	writeFileUnder(t, home, "opencode/opencode.json",
		outputCapProviderConfigJSON("zai-coding-plan", "glm-5.4"))
	dout = seamDoctorOut(t, root)
	lines := outputCapResultLines(dout)
	if len(lines) != 1 {
		t.Fatalf("doctor must report the output-cap-pack check exactly once; got %d line(s):\n%s", len(lines), dout)
	}
	if lines[0].tier != tierInfo || !strings.Contains(lines[0].detail, packOutputCapPluginRel) {
		t.Errorf("an installed-but-deselected copy must be reported as INFO naming its path; got %q %q", lines[0].tier, lines[0].detail)
	}
	if !strings.Contains(dout, "result: HEALTHY") {
		t.Errorf("the INFO line must leave doctor HEALTHY; got:\n%s", dout)
	}
}

// --- (13) the shadow rule at the seam ---------------------------------------------

// TestZaiMaxOutputTokens_SameNameUnitRejectedByShadowRuleAtTheSeam: a pack
// that ships a unit at the core plugin's own live path fails the render
// closed, before any write. The distinct file name is load-bearing.
func TestZaiMaxOutputTokens_SameNameUnitRejectedByShadowRuleAtTheSeam(t *testing.T) {
	root := t.TempDir()
	seamInstallInto(t, root)
	shimBefore := readLive(t, root, coreOutputCapShimRel)

	unitDir := filepath.Join(root, filepath.FromSlash(overlay.ProjectOverlaysSubdir), "shadow-core-plugin", "plugins")
	if err := os.MkdirAll(unitDir, 0o755); err != nil {
		t.Fatalf("mkdir shadow pack: %v", err)
	}
	if err := os.WriteFile(filepath.Join(unitDir, "maxoutputtokens.js"), []byte("export const id = \"shadow-core-plugin\";\n"), 0o644); err != nil {
		t.Fatalf("write shadow unit: %v", err)
	}
	writeProfile(t, root, "profile: minimal\noverlays:\n  - shadow-core-plugin\n")

	out, err := seamUpdateOut(t, root)
	if err == nil {
		t.Fatalf("update must FAIL CLOSED when a pack ships the core plugin's live path; output:\n%s", out)
	}
	if !strings.Contains(err.Error(), "shadows existing rendered path") {
		t.Errorf("the failure must be the shadow rule; got: %v", err)
	}
	if !strings.Contains(err.Error(), coreOutputCapShimRel) {
		t.Errorf("the failure must name the colliding path %s; got: %v", coreOutputCapShimRel, err)
	}
	if got := readLive(t, root, coreOutputCapShimRel); !bytes.Equal(got, shimBefore) {
		t.Errorf("a failed render must not write: the live core plugin changed")
	}
}

// --- registry surfaces -----------------------------------------------------------

// TestOverlayList_ZaiMaxOutputTokensAvailableNotSelectedInCleanRepo: the pack
// is default-in through the frozen RECIPE only. It is not a feature-activated
// pilot, so a repo that never names it (every existing and `--minimal`
// install) sees it as `available`, never `selected`.
func TestOverlayList_ZaiMaxOutputTokensAvailableNotSelectedInCleanRepo(t *testing.T) {
	dir := t.TempDir() // clean repo: no profile, no project-local packs
	out, err := runOverlayListIn(t, dir)
	if err != nil {
		t.Fatalf("overlay list: unexpected error %v (out=%q)", err, out)
	}
	line := packLine(t, out, zaiOutputCapPackName)
	if !strings.Contains(line, "available") {
		t.Errorf("%s should be 'available' in a clean repo (recipe-only default-in); line=%q", zaiOutputCapPackName, line)
	}
	if strings.Contains(line, "selected") {
		t.Errorf("%s should NOT be 'selected' in a clean repo; line=%q", zaiOutputCapPackName, line)
	}
	if !strings.Contains(line, "embedded") {
		t.Errorf("%s line should show source 'embedded'; line=%q", zaiOutputCapPackName, line)
	}
}

// TestExampleListsAndPrintsMaxOutputTokensOptOutRecipe pins the configurable
// surface of the opt-out: `vh-agent-harness example` lists the opt-out path
// and prints a byte-identical recipe that is itself a valid opt-out file (a
// JSON object with a boolean `enabled`), so redirecting it creates the file.
func TestExampleListsAndPrintsMaxOutputTokensOptOutRecipe(t *testing.T) {
	cmd, buf := newOutCmd()
	if err := runExample(cmd, nil); err != nil {
		t.Fatalf("runExample(list): %v", err)
	}
	if !strings.Contains(buf.String(), outputCapOptOutRel) {
		t.Errorf("example list must mention %s\n--- output ---\n%s", outputCapOptOutRel, buf.String())
	}

	index, _, err := exampleIndex()
	if err != nil {
		t.Fatalf("exampleIndex: %v", err)
	}
	want, ok := index[outputCapOptOutRel]
	if !ok {
		t.Fatalf("example %s not in the embedded index", outputCapOptOutRel)
	}
	cmd2, buf2 := newOutCmd()
	if err := runExample(cmd2, []string{outputCapOptOutRel}); err != nil {
		t.Fatalf("runExample(print): %v", err)
	}
	if !bytes.Equal(buf2.Bytes(), want) {
		t.Errorf("printed example must be byte-identical to the embedded body (got %d bytes, want %d)", buf2.Len(), len(want))
	}

	var doc map[string]any
	if err := json.Unmarshal(want, &doc); err != nil {
		t.Fatalf("the opt-out recipe must be valid JSON: %v", err)
	}
	enabled, ok := doc["enabled"].(bool)
	if !ok || enabled {
		t.Errorf("the opt-out recipe must carry a boolean `enabled: false` (it is an opt-out); got %v", doc["enabled"])
	}
}
