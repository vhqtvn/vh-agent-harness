package overlay

// Layer-integrity tests for the embedded `zai-max-output-tokens` overlay pack
// (2026-12-06), the pack that carries the model-specific output-token cap
// policy relocated out of the domain-free core plugin
// `templates/core/.opencode/plugins/maxoutputtokens.js` (now an inert
// compatibility shim). Like session_progress_pilot_pack_test.go, these
// exercise the REAL shipped embedded pack via OpenPack (NOT a fstest fixture,
// and NOT OpenPackFor — which would resolve a project-local copy first).
//
// The pack is overlay-only and carries exactly one unit:
//   - plugins/maxoutputtokens-zai.js — the chat.params plugin (the policy).
//   - opencode-append.jsonc (merge-content, intentionally an empty object —
//     plugin auto-discovery needs no registration) and README.md (pack doc).
//   - NO capability-manifest.yml and NO permission-pack.jsonc.
//   - NO copy of the per-project opt-out file
//     (.opencode/repo-configs/maxoutputtokens-zai.json): a pack unit is
//     overwritten on every update, so an opt-out rendered from the pack would
//     be reset each time. That file is the project's alone.
//
// The unit list is pinned so a misplaced merge-content/doc file becoming a
// renderable unit, a dropped plugin file, a renamed plugin, or a pack-rendered
// opt-out file fails here rather than surfacing as a broken consumer render.
//
// The shadow-rule test pins WHY the plugin has a distinct file name: an
// overlay cannot ship a unit at the core plugin's live path
// (.opencode/plugins/maxoutputtokens.js) — the seam fails closed on that
// collision (internal/overlay/shadow.go).
//
// The two Core* tests pin the other boundary of the relocation: the core
// files it touched (the shim and the stream-stall doc) carry NONE of the
// vendor-branded identifiers the relocation introduced. templates/core ships
// into every install, including a `--minimal` one that never selects the
// pack, so the shim may not name the pack, its plugin or its opt-out file;
// it routes the reader to the discovery commands instead.

import (
	"io/fs"
	"os"
	"path"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
	"testing"
	"testing/fstest"

	corpus "github.com/vhqtvn/vh-agent-harness"
)

const (
	zaiMaxOutputTokensPack = "zai-max-output-tokens"

	// The pack's only renderable unit, as a live .opencode-relative path.
	zaiMaxOutputTokensPluginLive = ".opencode/plugins/maxoutputtokens-zai.js"

	// The core plugin's live path (the inert compatibility shim).
	coreMaxOutputTokensLive = ".opencode/plugins/maxoutputtokens.js"

	// The core doc this relocation edited (it attributes the output-token
	// assignment to the pack plugin).
	coreStallDocRel = "docs/ai/stream-stall-recovery.md"

	// The per-project opt-out file. Never a pack unit.
	zaiMaxOutputTokensOptOutLive = ".opencode/repo-configs/maxoutputtokens-zai.json"
)

// corePluginLivePaths is the set of live .opencode-relative paths the core
// corpus already occupies under plugins/ that matter for the shadow check
// (the shim keeps the former policy plugin's path).
var corePluginLivePaths = map[string]bool{
	coreMaxOutputTokensLive:                       true,
	".opencode/plugins/chunk-timeout-backstop.js": true,
}

// zaiMaxOutputTokensUnits are the renderable units the pack ships, as live
// .opencode-relative paths (sorted). Both RenderUnits and UnitPaths must
// surface exactly this set.
var zaiMaxOutputTokensUnits = []string{
	zaiMaxOutputTokensPluginLive,
}

// vendorBrandedTokenPatterns match the identifiers the relocation introduced:
// the provider token (which also covers the pack name and the opt-out file
// name), the model token, and the pack plugin's name.
var vendorBrandedTokenPatterns = []string{`(?i)zai`, `(?i)glm`, `(?i)maxoutputtokens-zai`}

// assertNoVendorBrandedToken fails when src carries any token the relocation
// introduced. Scoped to the core files the relocation touched on purpose:
// older vendor literals elsewhere in core are not this pack's to judge.
func assertNoVendorBrandedToken(t *testing.T, where, src string) {
	t.Helper()
	for _, re := range vendorBrandedTokenPatterns {
		if regexp.MustCompile(re).MatchString(src) {
			t.Errorf("%s must not carry the vendor-branded token /%s/ (templates/core ships into every install, including --minimal)", where, re)
		}
	}
}

// flattenForProse collapses a file to single-spaced words so a prose
// assertion does not depend on how a sentence is line-wrapped.
func flattenForProse(src string) string {
	return strings.Join(strings.Fields(src), " ")
}

// TestOpenPack_ZaiMaxOutputTokensShips confirms the pack is shipped and
// openable from the embedded tree.
func TestOpenPack_ZaiMaxOutputTokensShips(t *testing.T) {
	pack, err := OpenPack(zaiMaxOutputTokensPack)
	if err != nil {
		t.Fatalf("OpenPack(%s): %v", zaiMaxOutputTokensPack, err)
	}
	if pack == nil {
		t.Fatalf("OpenPack(%s): nil pack", zaiMaxOutputTokensPack)
	}
	if pack.Name != zaiMaxOutputTokensPack {
		t.Errorf("pack.Name: got %q, want %q", pack.Name, zaiMaxOutputTokensPack)
	}
}

// TestRenderUnits_RealZaiMaxOutputTokensPack confirms RenderUnits renders
// exactly the plugin unit under .opencode/plugins/ and excludes the
// merge-content file (opencode-append.jsonc) and the pack doc (README.md).
func TestRenderUnits_RealZaiMaxOutputTokensPack(t *testing.T) {
	pack, err := OpenPack(zaiMaxOutputTokensPack)
	if err != nil {
		t.Fatalf("OpenPack(%s): %v", zaiMaxOutputTokensPack, err)
	}
	staging := t.TempDir()
	rendered, err := pack.RenderUnits(staging, map[string]string{
		"project_name":    "acme",
		"project_slug":    "acme",
		"coordinator_dir": ".local/coordinator",
	})
	if err != nil {
		t.Fatalf("RenderUnits: %v", err)
	}
	for _, wantUnit := range zaiMaxOutputTokensUnits {
		if !contains(rendered, wantUnit) {
			t.Errorf("RenderUnits must render %q; got %v", wantUnit, rendered)
			continue
		}
		if _, err := os.Stat(filepath.Join(staging, filepath.FromSlash(wantUnit))); err != nil {
			t.Errorf("unit %q must land on disk under staging: %v", wantUnit, err)
		}
	}
	if len(rendered) != len(zaiMaxOutputTokensUnits) {
		t.Errorf("RenderUnits count: got %d, want %d; got %v", len(rendered), len(zaiMaxOutputTokensUnits), rendered)
	}
	for _, bad := range []string{
		".opencode/" + appendFileName,
		".opencode/README.md",
		zaiMaxOutputTokensOptOutLive,
		coreMaxOutputTokensLive,
	} {
		if contains(rendered, bad) {
			t.Errorf("RenderUnits must NOT render %q; got %v", bad, rendered)
		}
		if _, err := os.Stat(filepath.Join(staging, filepath.FromSlash(bad))); err == nil {
			t.Errorf("%q must not land on disk as a rendered unit", bad)
		}
	}
}

// TestUnitPaths_RealZaiMaxOutputTokensPack confirms UnitPaths returns
// exactly the unit paths (the shadow-guard collision input lists only units,
// never merge-content or pack docs).
func TestUnitPaths_RealZaiMaxOutputTokensPack(t *testing.T) {
	pack, err := OpenPack(zaiMaxOutputTokensPack)
	if err != nil {
		t.Fatalf("OpenPack(%s): %v", zaiMaxOutputTokensPack, err)
	}
	paths, err := pack.UnitPaths()
	if err != nil {
		t.Fatalf("UnitPaths: %v", err)
	}
	sort.Strings(paths)
	want := append([]string{}, zaiMaxOutputTokensUnits...)
	sort.Strings(want)
	if len(paths) != len(want) {
		t.Errorf("UnitPaths count: got %d, want %d; got %v", len(paths), len(want), paths)
	}
	for _, w := range want {
		if !contains(paths, w) {
			t.Errorf("UnitPaths must list %q; got %v", w, paths)
		}
	}
	for _, bad := range []string{
		opencodePrefix + appendFileName,
		".opencode/README.md",
		zaiMaxOutputTokensOptOutLive,
	} {
		if contains(paths, bad) {
			t.Errorf("UnitPaths must not list %q; got %v", bad, paths)
		}
	}
}

// TestZaiMaxOutputTokens_PackDocsShipped confirms the pack doc and the
// (intentionally empty) merge-content file are present in the embedded pack —
// the README is what `vh-agent-harness overlay docs zai-max-output-tokens`
// prints (matching rule, formula, opt-out, migration pointer), and
// opencode-append.jsonc documents WHY no registration is needed.
func TestZaiMaxOutputTokens_PackDocsShipped(t *testing.T) {
	pack, err := OpenPack(zaiMaxOutputTokensPack)
	if err != nil {
		t.Fatalf("OpenPack(%s): %v", zaiMaxOutputTokensPack, err)
	}
	for _, f := range []string{"README.md", appendFileName} {
		raw, err := fs.ReadFile(pack.FS, f)
		if err != nil {
			t.Fatalf("pack must ship %s: %v", f, err)
		}
		if strings.TrimSpace(string(raw)) == "" {
			t.Errorf("pack file %s must be non-empty", f)
		}
	}
	readme, err := fs.ReadFile(pack.FS, "README.md")
	if err != nil {
		t.Fatalf("read pack README: %v", err)
	}
	// The README must document the operator surface it is the doc for.
	for _, want := range []string{
		"maxoutputtokens-zai.json", // the opt-out file
		zaiMaxOutputTokensPack,     // the pack name (the enable step names it)
		"zai-coding-plan",          // the matching rule
		"131072",                   // the ceiling
		"migration note",           // the migration-note obligation pointer
		"stream-stall-recovery.md", // cross-reference
	} {
		if !strings.Contains(string(readme), want) {
			t.Errorf("pack README must document %q", want)
		}
	}
}

// TestReadCapabilityManifest_RealZaiMaxOutputTokensPack pins the
// overlay-only structural property: the pack ships NO capability-manifest.yml
// (it declares no core capability), so ReadCapabilityManifest reports ok=false
// with no error.
func TestReadCapabilityManifest_RealZaiMaxOutputTokensPack(t *testing.T) {
	pack, err := OpenPack(zaiMaxOutputTokensPack)
	if err != nil {
		t.Fatalf("OpenPack(%s): %v", zaiMaxOutputTokensPack, err)
	}
	m, ok, err := pack.ReadCapabilityManifest()
	if err != nil {
		t.Fatalf("ReadCapabilityManifest: %v", err)
	}
	if ok {
		t.Errorf("%s is overlay-only (no manifest); got ok=true, manifest=%+v", zaiMaxOutputTokensPack, m)
	}
}

// TestZaiMaxOutputTokens_OptOutFileIsNeverShippedByThePack pins the design
// rule that makes the opt-out effective: the per-project opt-out file
// (.opencode/repo-configs/maxoutputtokens-zai.json) is NEVER a pack file. A
// pack unit is overwritten from the embedded copy on every update, so an
// opt-out shipped here would be reset each time — and a project's
// `{"enabled": false}` would silently flip back to on.
func TestZaiMaxOutputTokens_OptOutFileIsNeverShippedByThePack(t *testing.T) {
	pack, err := OpenPack(zaiMaxOutputTokensPack)
	if err != nil {
		t.Fatalf("OpenPack(%s): %v", zaiMaxOutputTokensPack, err)
	}
	err = fs.WalkDir(pack.FS, ".", func(rel string, d fs.DirEntry, walkErr error) error {
		if walkErr != nil {
			return walkErr
		}
		if d.IsDir() {
			return nil
		}
		if path.Base(rel) == path.Base(zaiMaxOutputTokensOptOutLive) {
			t.Errorf("the opt-out file must not ship in the pack; found %q", rel)
		}
		if strings.Contains(rel, "repo-configs/") {
			t.Errorf("the pack must ship nothing under repo-configs/; found %q", rel)
		}
		return nil
	})
	if err != nil {
		t.Fatalf("walk pack: %v", err)
	}
}

// TestZaiMaxOutputTokens_SameNameUnitRejectedByShadowRule pins why the
// plugin carries a distinct file name. An overlay ADDS paths; it may not
// ship a unit at a live path the core corpus already occupies. The real pack
// adds only its own new path (no collision), while a pack that tries to ship
// the core plugin's own file name fails closed with *ErrShadowBuiltin naming
// the collision.
func TestZaiMaxOutputTokens_SameNameUnitRejectedByShadowRule(t *testing.T) {
	real, err := OpenPack(zaiMaxOutputTokensPack)
	if err != nil {
		t.Fatalf("OpenPack(%s): %v", zaiMaxOutputTokensPack, err)
	}
	shadow, err := real.DetectShadowing(corePluginLivePaths)
	if err != nil {
		t.Fatalf("DetectShadowing(real pack): %v", err)
	}
	if shadow != nil {
		t.Fatalf("the real pack must add only a NEW path; got shadow error: %v", shadow)
	}

	// A same-name unit: a pack shipping plugins/maxoutputtokens.js would
	// render onto the core plugin's live path.
	sameName := &Pack{
		Name: "same-name-pack",
		FS: fstest.MapFS{
			"plugins/maxoutputtokens.js": &fstest.MapFile{Data: []byte("export const id = \"same-name\";\n")},
		},
	}
	shadow, err = sameName.DetectShadowing(corePluginLivePaths)
	if err != nil {
		t.Fatalf("DetectShadowing(same-name pack): %v", err)
	}
	if shadow == nil {
		t.Fatalf("a unit at the core plugin's live path must be rejected; got no shadow error")
	}
	if len(shadow.Collisions) != 1 || shadow.Collisions[0] != coreMaxOutputTokensLive {
		t.Errorf("shadow error must name exactly %q; got %v", coreMaxOutputTokensLive, shadow.Collisions)
	}
	if !strings.Contains(shadow.Error(), "shadows existing rendered path") {
		t.Errorf("shadow error must say it shadows an existing rendered path; got %q", shadow.Error())
	}
}

// TestZaiMaxOutputTokens_CoreShimIsDomainFreeAndInert pins the other half of
// the relocation: the core file that keeps the former policy plugin's path
// stays domain-free. templates/core must carry no vendor/model literal, so
// the shim may keep the loader shape but must carry none of the policy: no
// match pattern, no ceiling, no runtime-flag read, no file I/O, no import —
// and no vendor-branded identifier of the pack that now carries the policy.
//
// There is no general domain-free corpus check in this repo; this is a
// narrow check scoped to the core files this relocation rewrote (the shim
// here, the stream-stall doc in the test below).
func TestZaiMaxOutputTokens_CoreShimIsDomainFreeAndInert(t *testing.T) {
	raw, err := fs.ReadFile(corpus.CoreFS, path.Join(corpus.CoreDir, coreMaxOutputTokensLive))
	if err != nil {
		t.Fatalf("read embedded core shim: %v", err)
	}
	src := string(raw)
	if strings.TrimSpace(src) == "" {
		t.Fatalf("the core shim must stay in the corpus (it is what retires the old behaviour in existing installs)")
	}

	for _, literal := range []string{
		"zai-coding-plan", // the provider match pattern
		"131072",          // the ceiling
		"65536",           // the former ceiling
		"65_536",
		"OPENCODE_EXPERIMENTAL_OUTPUT_TOKEN_MAX", // the runtime flag the policy reads
		"node:fs", "readFile", "writeFile", "require(", "process.cwd",
	} {
		if strings.Contains(src, literal) {
			t.Errorf("the core shim must not carry %q (templates/core stays domain-free)", literal)
		}
	}
	// No vendor-branded identifier of the pack either (provider token, model
	// token, pack plugin name): the shim may not name the pack, its plugin or
	// its opt-out file.
	assertNoVendorBrandedToken(t, "the core shim", src)
	// No module loading at all: no static import statement, no dynamic import.
	for _, re := range []string{`(?m)^\s*import\s`, `\bimport\s*\(`} {
		if regexp.MustCompile(re).MatchString(src) {
			t.Errorf("the core shim must not load modules; matches %s", re)
		}
	}
	// The shim keeps the loader shape (an install that loads it must not break).
	for _, want := range []string{`export const id = "maxoutputtokens"`, `"chat.params"`} {
		if !strings.Contains(src, want) {
			t.Errorf("the core shim must keep %q", want)
		}
	}
	// And it points at where the policy went in vendor-free words: it says the
	// policy moved to an overlay pack and routes the reader to the discovery
	// commands (the comment leader is stripped so line wrapping is irrelevant).
	flat := flattenForProse(strings.ReplaceAll(src, "\n * ", "\n"))
	for _, want := range []string{
		"compatibility shim",
		"moved out of the domain-free core into an overlay pack",
		"vh-agent-harness overlay list",
		"vh-agent-harness guide",
	} {
		if !strings.Contains(flat, want) {
			t.Errorf("the core shim header must say %q", want)
		}
	}
}

// TestZaiMaxOutputTokens_CoreStallDocCarriesNoVendorBrandedToken pins the
// same rule for the core doc this relocation edited. The doc still attributes
// the output-token assignment to the pack plugin and still states the
// missing-limit guard and the opt-out — but in vendor-free words: the pack's
// name, the pack plugin, the opt-out file name and the opt-out body live in
// the pack README, never in core.
func TestZaiMaxOutputTokens_CoreStallDocCarriesNoVendorBrandedToken(t *testing.T) {
	raw, err := fs.ReadFile(corpus.CoreFS, path.Join(corpus.CoreDir, coreStallDocRel))
	if err != nil {
		t.Fatalf("read embedded core doc %s: %v", coreStallDocRel, err)
	}
	src := string(raw)
	assertNoVendorBrandedToken(t, "the core stream-stall doc", src)

	flat := flattenForProse(src)
	for _, want := range []string{
		"overlay pack that carries the output-token cap",
		"A matched model with no declared output limit is left unchanged",
		"a project-owned opt-out file",
	} {
		if !strings.Contains(flat, want) {
			t.Errorf("the core stream-stall doc must still say %q (in vendor-free words)", want)
		}
	}
	if strings.Contains(src, `{"enabled": false}`) {
		t.Errorf("the core stream-stall doc must leave the opt-out specifics to the pack README")
	}
}
