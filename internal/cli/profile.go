package cli

import (
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path"
	"path/filepath"
	"regexp"
	"sort"
	"strings"

	"gopkg.in/yaml.v3"

	corpus "github.com/vhqtvn/vh-agent-harness"
	"github.com/vhqtvn/vh-agent-harness/internal/overlay"
	"github.com/vhqtvn/vh-agent-harness/internal/resolver"
	"github.com/vhqtvn/vh-agent-harness/internal/schema"
)

// harnessProfileName is the S3 feature-surface authority file, platform_armed.
// It lives at the target root and carries the project's profile/modules/features/
// overlays/policy_packs selections.
const harnessProfileName = ".vh-agent-harness/vh-harness-profile.yml"

// --- the live profile: inspected before it is opened --------------------------
//
// The live profile is an INPUT to every render, to doctor and to `diff`, and it
// is read BEFORE the apply's destination preflight runs. Every reader below
// used to open it with os.ReadFile, and os.ReadFile opens first: a named pipe
// at the path blocked `update`, `doctor`, `diff` and `accept-platform` until a
// writer appeared, with no guard placed before the read to stop it. So the
// profile now follows the rule every managed path follows (readLiveEntry):
// os.Lstat decides what sits at the path, and only a regular file is opened.
//
// A symbolic link at the profile path is NOT followed; it is refused as what it
// is. That is the harness's documented rule for a managed path (README.agent.md,
// golden rule 2: a symbolic link is an entry that is not a regular file, never
// followed), and the profile is a path `update` writes — the apply's
// destination preflight already refuses a link there. Nothing documents a
// linked profile as allowed, so the reader does not invent an exception.
//
// The guard covers the readers in this file and the two roster readers that
// go through readLiveProfile (roster_seam.go). It does NOT cover the readers
// elsewhere that still open the profile with os.ReadFile — `install`'s own
// bootstrap read and selection print, `overlay new`, `overlay list` and the
// `guide` hint that shares its reader — so a named pipe at the profile path
// still blocks those commands. That is a known limit listed in
// README.agent.md (golden rule 2), not covered by this change.
//
// Two reader tiers share the one inspection:
//
//   - STRICT — readProfileAnswersWithBootstrap (the seam's first read of the
//     profile) and resolveCapabilityAnswers. They return the typed refusal
//     (*nonRegularProfileError) and the commands that can fail fail with it:
//     `update`, `doctor`, `diff` and `accept-platform`.
//   - LENIENT — the best-effort readers below, which have no error channel and
//     feed the discovery surfaces (`overlay list`, `guide`, `skill`). They
//     treat a non-regular entry exactly as they treat an unreadable profile:
//     defaults, never a block. The refusal is the strict readers' to give.

// errNonRegularProfile is the sentinel behind the refusal of a live profile
// path that holds an entry which is not a regular file, so a caller can
// classify the refusal with errors.Is whatever wraps it.
var errNonRegularProfile = errors.New("the harness profile path holds an entry that is not a regular file")

// nonRegularProfileError is the refusal for a live profile path occupied by an
// entry that is not a regular file (a symbolic link, a directory, a named
// pipe, a socket, a device): it names the path, the kind, and the one remedy.
// Like the sibling whole-profile failures ("exists but cannot be read",
// "cannot be parsed") it carries the neutral `harness profile:` prefix — the
// failure is the profile's, never the roster's.
type nonRegularProfileError struct {
	path string // repo-relative, slash-separated
	kind string // what sits at the path, in the words every surface prints
}

func (e *nonRegularProfileError) Error() string {
	return fmt.Sprintf("harness profile: %s is %s, not a regular file; the harness profile is inspected before it is opened and an entry that is not a regular file is never read (an open on a named pipe blocks until a writer appears). Remove or move the entry aside by hand, then re-run the command", e.path, e.kind)
}

func (e *nonRegularProfileError) Unwrap() error { return errNonRegularProfile }

// readLiveProfile inspects the live profile under target and reads it only
// when it is a regular file — through readLiveEntry, the one reader every
// managed path goes through, so the profile and the managed paths can never
// disagree about what counts as non-regular or about how it is named.
func readLiveProfile(target string) liveEntry {
	return readLiveEntry(target, harnessProfileName)
}

// profileRefusal returns the typed refusal when an inspected profile entry is
// not a regular file, and nil for every other state.
func profileRefusal(e liveEntry) error {
	if e.state != liveEntryNotRegular {
		return nil
	}
	return &nonRegularProfileError{path: harnessProfileName, kind: e.kind()}
}

// profileBytes is the LENIENT read: the bytes of a regular live profile, or
// (nil, false) when it is absent, not a regular file, or could not be read. It
// never blocks (the entry is inspected before anything opens it) and never
// reports — the readers that use it have no error channel, and the refusal is
// the strict readers' to give.
func profileBytes(target string) (raw []byte, ok bool) {
	e := readLiveProfile(target)
	if e.state != liveEntryRegular {
		return nil, false
	}
	return e.bytes, true
}

// readProfileAnswers reads the LIVE S3 vh-harness-profile.yml at
// <target>/vh-harness-profile.yml (the platform_armed feature-surface authority)
// and projects it onto flat render answers the GoTemplateRenderer consumes via
// buildTemplateData:
//
//   - "features.<flag>" -> "true"/"false"  (one key per bool feature; v1 = backlog)
//   - "overlays"        -> comma-joined overlay pack names (e.g. "alpha-pack")
//
// On first install the live profile is absent (it is seeded FROM the platform
// default by the apply step), so render decisions fall back to defaults
// (backlog=false, no overlays). On update the live profile drives the re-render,
// so Slice-3 backlog conditionals and Slice-4 overlay selection resolve from the
// operator's actual decisions rather than the install-time answers.
//
// A missing OR invalid profile yields an empty map (defaults). Doctor reports the
// real validation error separately; render never aborts on a malformed profile.
// This is a LENIENT reader: an entry at the path that is not a regular file
// reads as an unreadable profile (the defaults), never a block.
func readProfileAnswers(target string) map[string]string {
	raw, ok := profileBytes(target)
	if !ok {
		// Greenfield: the live profile is being SEEDED this same run and isn't on
		// disk yet, so fall back to the EMBEDDED platform-default profile. This
		// keeps the render (e.g. opencode.jsonc's `features.backlog` block)
		// consistent with the profile install is about to seed — otherwise install
		// renders with hardcoded defaults while a later doctor/update re-renders
		// from the seeded profile and reports spurious drift on opencode.jsonc.
		return corpusDefaultProfileAnswers()
	}
	// Lint via the schema registry before trusting the projection. A malformed
	// profile cannot drive a render; fall back to defaults and let doctor flag it.
	if errs := (schema.HarnessProfile{}).Validate(raw); len(errs) > 0 {
		return map[string]string{}
	}
	return projectProfileAnswers(raw)
}

// corpusDefaultProfileAnswers projects the embedded platform-default
// vh-harness-profile.yml (templates/core), used on a greenfield install when the
// target has no live profile yet. Empty map on any read/parse failure.
func corpusDefaultProfileAnswers() map[string]string {
	sub, err := fs.Sub(corpus.CoreFS, corpus.CoreDir)
	if err != nil {
		return map[string]string{}
	}
	raw, err := fs.ReadFile(sub, harnessProfileName)
	if err != nil {
		return map[string]string{}
	}
	return projectProfileAnswers(raw)
}

// projectProfileAnswers is the pure projection of a validated vh-harness-profile.yml
// blob onto render answers. It is split from readProfileAnswers so Slice-4 overlay
// selection and tests can reuse the projection without re-reading the file.
func projectProfileAnswers(raw []byte) map[string]string {
	out := map[string]string{}
	// Reuse the schema's own struct shape (projection only; validation already ran).
	var d struct {
		Profile  string          `yaml:"profile"`
		Modules  []string        `yaml:"modules"`
		Features map[string]bool `yaml:"features"`
		Overlays []string        `yaml:"overlays"`
	}
	if err := yaml.Unmarshal(raw, &d); err != nil {
		return out
	}
	for k, v := range d.Features {
		out["features."+k] = boolStr(v)
	}
	if len(d.Overlays) > 0 {
		out["overlays"] = strings.Join(d.Overlays, ",")
	}
	return out
}

// activeOverlays returns the overlay pack names selected in the live profile, in
// declared order. It is the Slice-4 overlay-selection read site (each pack is
// rendered + merged when present here). Missing/invalid profile -> no overlays.
// Lenient: an entry at the path that is not a regular file reads as no overlays.
func activeOverlays(target string) []string {
	raw, ok := profileBytes(target)
	if !ok {
		return nil
	}
	if errs := (schema.HarnessProfile{}).Validate(raw); len(errs) > 0 {
		return nil
	}
	var d struct {
		Overlays []string `yaml:"overlays"`
	}
	if err := yaml.Unmarshal(raw, &d); err != nil {
		return nil
	}
	return d.Overlays
}

// boolStr renders a Go bool as the canonical string form buildTemplateData's
// coerce() recognizes ("true"/"false"), so {{ if .features.backlog }} evaluates
// the boolean rather than a non-empty string.
func boolStr(b bool) string {
	if b {
		return "true"
	}
	return "false"
}

// --- shipped-pilot feature activation ----------------------------------------
//
// The harness ships a small set of overlay packs as DEFAULT-ON "shipped pilots":
// they are embedded in the binary, enabled for every consumer by default, and
// disable-able by the consumer via the existing `features:` map. This is the
// middle lifecycle tier documented in
// researches/decisions/skill-lifecycle-management.md (between S1 localization
// split and S2 overlay-pilot-then-promote): embedded, default-enabled,
// consumer-disable-able, overlay_extension-owned, strictly INFORMS-only, NOT S2.
// Cross-reference: researches/decisions/2026-08-04-opt-out-pilot-distribution.md.
//
// The activation vehicle is the SAME `features:` map the schema already
// reconciles (platform-default base ∪ project-wins-per-key, see
// reconcileFeaturesMap). An explicit `false` disables the DEFAULT — it is NOT a
// global veto, because an explicit `overlays:` entry can intentionally re-add
// the pack (the explicit list is processed first in resolveCapabilityAnswers and
// the feature-activated additions are unioned in with dedup afterwards).
//
// INFORMS-only invariant: shipped pilots carry instructions only (skills). They
// declare NO agent, command, permission, or gate. Default-on distribution
// changes REACH, not authority — every consumer already had the option to select
// these packs by name; default-on merely removes the opt-in step.

// featurePackMap is the FINITE, EXPLICIT feature-key -> pack-name mapping for
// shipped pilots. It is NOT a generic "feature <X> activates pack <X>" rule:
// every shipped pilot must be listed here by its exact feature key and exact
// pack name, so the activation surface is auditable and a new feature key never
// silently activates a pack.
var featurePackMap = map[string]string{
	"formal-verification-pilot":      "formal-verification-pilot",
	"resolve-first-pilot":            "resolve-first-pilot",
	"contract-invariant-audit-pilot": "contract-invariant-audit-pilot",
}

// corpusDefaultFeatures reads the `features:` map from the embedded
// platform-default profile. It is the base that project overrides apply on top
// of. Empty map on any read/parse failure (which yields no feature-activated
// packs — fail-safe rather than fail-open).
func corpusDefaultFeatures() map[string]bool {
	sub, err := fs.Sub(corpus.CoreFS, corpus.CoreDir)
	if err != nil {
		return map[string]bool{}
	}
	raw, err := fs.ReadFile(sub, harnessProfileName)
	if err != nil {
		return map[string]bool{}
	}
	var d struct {
		Features map[string]bool `yaml:"features"`
	}
	if err := yaml.Unmarshal(raw, &d); err != nil {
		return map[string]bool{}
	}
	return d.Features
}

// reconciledFeatures computes the effective features map at RENDER time by
// mirroring the schema's reconcileFeaturesMap semantics directly against the
// live profile and the embedded platform default: platform-default base, then
// project-wins per key. This is independent of whether the file-reconcile step
// has run (doctor reads the live profile WITHOUT reconciling), so the
// default-on semantics hold on every render path (install, update, doctor).
//
// Greenfield (no live profile) -> platform default verbatim.
// Malformed/unreadable live profile -> platform default verbatim (doctor
// reports the schema error separately; render never trusts a malformed profile
// but still honors the platform's shipped-pilot defaults so a broken profile
// does not silently strip pilots). Lenient: an entry at the path that is not a
// regular file reads as an unreadable profile (the platform default).
func reconciledFeatures(target string) map[string]bool {
	merged := corpusDefaultFeatures()
	raw, ok := profileBytes(target)
	if !ok {
		return merged // greenfield; platform default verbatim
	}
	if errs := (schema.HarnessProfile{}).Validate(raw); len(errs) > 0 {
		return merged // malformed; platform default verbatim (doctor reports error)
	}
	var d struct {
		Features map[string]bool `yaml:"features"`
	}
	if err := yaml.Unmarshal(raw, &d); err != nil {
		return merged
	}
	for k, v := range d.Features {
		merged[k] = v // project-wins per key
	}
	return merged
}

// featureActivatedPacks returns the sorted pack names whose feature key is
// present in featurePackMap AND set true in the given features map. Sorted for
// deterministic render order (the explicit overlays: list is processed first;
// these are appended after, deduplicated).
func featureActivatedPacks(features map[string]bool) []string {
	var packs []string
	for featKey, packName := range featurePackMap {
		if features[featKey] {
			packs = append(packs, packName)
		}
	}
	sort.Strings(packs)
	return packs
}

// --- Capability-installer: profile-preset resolution (Phase 5 behavior flip) -
//
// The functions below run the capability resolver (Phase 2) against the live
// S3 profile's capability selection and project the resolved set onto the flat
// "capabilities.<key>" render answers the GoTemplateRenderer consumes via
// buildTemplateData's dotted-key nesting. Templates then gate agent blocks and
// task-allowlist edges with {{ if .capabilities.<key> }}.
//
// The wiring lives in renderSeamStaging (see seam.go), not seamApply, so EVERY
// render path — install/update AND doctor's managed-drift re-render — resolves
// capabilities like-for-like (a gate true at install must also be true at
// doctor, else doctor false-flags drift on the gated agent blocks).
//
// SELECTION MODEL (Phase 5). A profile's resolved capability selection is
//
//	preset(profile) ∪ explicit(capabilities:)
//
// where preset(profile) is a small map keyed by the `profile:` enum and the
// explicit `capabilities:` list is unioned on top. An empty selection is a
// valid, meaningful state — it resolves to the catalog's 8 universal baseline
// agents only (no clusters). This replaces the Phase-3 `phase3BackwardCompatDefault`
// bridge, which forced [core/gated-commit, core/debate] whenever a profile
// declared no explicit capabilities (so every profile rendered the full 20-agent
// roster regardless of its `profile:` enum). Phase 5 makes the enum mean
// something.

// profileCapabilityPresets maps the `profile:` enum value to the capability
// selection it carries as a BASE preset (before any explicit `capabilities:`
// are unioned in). Unknown values resolve to the empty preset (baseline-only),
// which is the safe default — a typo in `profile:` cannot silently grant
// clusters.
//
// Semantics:
//
//   - "minimal"      -> baseline-only (the 8 universal agents). This is the
//     genuine "lean harness" shape: coordination, build, project-coordinator,
//     researcher, repo-explorer, planner, docs-steward, ship-review.
//   - "supervised"   -> baseline + both core clusters (gated-commit, debate).
//     This is the full-featured shape this repo and vh-solara-style repos want:
//     it keeps the gated-commit protocol AND the multi-model debate workflow.
//   - "coordination" -> aliased to minimal (baseline-only). No capability cluster
//     is intrinsically scoped to "coordination-only" today; treating it as
//     baseline-only keeps the enum honest rather than inventing a fake default.
//     A profile that wants a cluster under `coordination` declares it via
//     `capabilities:`.
//   - "web"          -> aliased to minimal (baseline-only) for the same reason
//     as `coordination`: there is not yet a web-scoped capability cluster.
//
// When a new capability cluster is added whose scope aligns with one of the
// under-used enum values, extend this map rather than letting the enum drift.
var profileCapabilityPresets = map[string][]resolver.CapabilityID{
	"minimal":      nil,
	"supervised":   {"core/gated-commit", "core/debate"},
	"coordination": nil,
	"web":          nil,
}

// capabilityTemplateKey maps a capability ID (namespace/name) to the template
// predicate key used in {{ if .capabilities.<key> }} gates. The mapping strips
// the namespace (everything up to and including the last "/") and replaces every
// "-" with "_" so the key reads naturally and is a clean map lookup. Examples:
// "core/gated-commit" -> "gated_commit", "core/debate" -> "debate". Applied
// consistently for every catalog capability id.
//
// Rationale: capability IDs are namespaced ("core/gated-commit") but template
// predicates want a short, dash-free key ("/" and "-" are awkward inside
// .capabilities.<x> lookups and would require bracket syntax). Stripping the
// namespace is safe because capability Provides (agent names) are globally
// unique across the catalog (Catalog.Validate enforces this), and the namespace
// is redundant once the key is scoped under .capabilities.
func capabilityTemplateKey(id string) string {
	if i := strings.LastIndex(id, "/"); i >= 0 {
		id = id[i+1:]
	}
	return strings.ReplaceAll(id, "-", "_")
}

// parseProfileSelection is the pure projection of a validated vh-harness-profile.yml
// blob onto the (profile, capabilities) pair that drives capability resolution.
// It returns the `profile:` enum value (lowercased; "" if absent/unparsable) and
// the explicit `capabilities:` list (nil if absent/empty). Split from the I/O
// reader so tests can pin the preset-union behavior without touching the disk.
func parseProfileSelection(raw []byte) (profile string, capabilities []resolver.CapabilityID) {
	var d struct {
		Profile      string   `yaml:"profile"`
		Capabilities []string `yaml:"capabilities"`
	}
	if err := yaml.Unmarshal(raw, &d); err != nil {
		return "", nil
	}
	profile = strings.TrimSpace(d.Profile)
	out := make([]resolver.CapabilityID, 0, len(d.Capabilities))
	for _, c := range d.Capabilities {
		out = append(out, c)
	}
	if len(out) == 0 {
		return profile, nil
	}
	return profile, out
}

// presetCapabilities returns the base capability selection for a `profile:` enum
// value, copying the preset slice so callers may mutate freely. Unknown values
// resolve to nil (baseline-only) — the safe default.
func presetCapabilities(profile string) []resolver.CapabilityID {
	if preset, ok := profileCapabilityPresets[profile]; ok {
		return append([]resolver.CapabilityID(nil), preset...)
	}
	return nil
}

// unionCapabilities merges a base preset selection with an explicit opt-in list,
// deduplicating by capability id while preserving order (preset entries first,
// then explicit entries not already present). This implements the Phase-5 union
// semantics: `capabilities:` adds to the preset rather than replacing it, so a
// profile can say `profile: minimal` + `capabilities: [core/debate]` and get
// baseline + debate only.
func unionCapabilities(preset, explicit []resolver.CapabilityID) []resolver.CapabilityID {
	seen := make(map[string]struct{}, len(preset)+len(explicit))
	out := make([]resolver.CapabilityID, 0, len(preset)+len(explicit))
	for _, id := range preset {
		if _, ok := seen[id]; ok {
			continue
		}
		seen[id] = struct{}{}
		out = append(out, id)
	}
	for _, id := range explicit {
		if _, ok := seen[id]; ok {
			continue
		}
		seen[id] = struct{}{}
		out = append(out, id)
	}
	return out
}

// corpusDefaultProfileSelection is the capability selection implied by the
// embedded platform-default profile, used on a greenfield install when the
// target has no live profile yet. Mirrors readProfileAnswers' greenfield
// fallback so install-time and post-update renders agree on the seeded profile.
func corpusDefaultProfileSelection() []resolver.CapabilityID {
	sub, err := fs.Sub(corpus.CoreFS, corpus.CoreDir)
	if err != nil {
		return nil
	}
	raw, err := fs.ReadFile(sub, harnessProfileName)
	if err != nil {
		return nil
	}
	profile, caps := parseProfileSelection(raw)
	return unionCapabilities(presetCapabilities(profile), caps)
}

// readProfileSelection reads the capability selection driving THIS render from
// the live S3 profile at <target>, applying the Phase-5 preset-union model:
//
//	preset(profile) ∪ explicit(capabilities:)
//
// Contract mirrors readProfileAnswers:
//
//   - greenfield/missing file -> the embedded platform-default profile's
//     selection (so install renders byte-identically to the profile it is about
//     to seed, avoiding spurious drift on the first doctor/update).
//   - malformed/unreadable -> nil selection (baseline-only). Doctor reports the
//     schema error separately; render never aborts on a malformed profile.
//     Lenient: an entry at the path that is not a regular file reads as
//     malformed.
//   - valid file -> preset(profile) ∪ capabilities:.
func readProfileSelection(target string) []resolver.CapabilityID {
	raw, ok := profileBytes(target)
	if !ok {
		return corpusDefaultProfileSelection() // greenfield; render the seeded shape
	}
	if errs := (schema.HarnessProfile{}).Validate(raw); len(errs) > 0 {
		return nil // malformed; baseline-only (doctor reports the schema error)
	}
	profile, caps := parseProfileSelection(raw)
	return unionCapabilities(presetCapabilities(profile), caps)
}

// resolveCapabilityAnswers runs the resolver for the live profile's capability
// selection, projects the resolved set onto flat render answers, AND computes
// the deduplicated pack list that must RENDER this pass. It completes the
// Phase-3 capability-installer's overlay integration: any discoverable overlay
// pack (embedded under templates/overlays or project-local under
// <target>/.vh-agent-harness/overlays) that ships a capability-manifest.yml
// participates in the resolver AUTOMATICALLY.
//
// The two selection paths CONVERGE here so either way of opting into a pack's
// capability renders the same cluster:
//
//   - overlays: [release]           -> release pack renders AND core/release
//     resolves (pulling core/gated-commit in via the hard-dep closure).
//   - capabilities: [core/release]  -> same: release pack renders AND
//     core/gated-commit resolves.
//
// Catalog construction:
//
//	CoreCatalog() merged with EVERY discoverable overlay pack's
//	capability-manifest.yml (embedded + project-local, project-wins shadowing).
//
// Selection:
//
//	preset(profile) ∪ explicit(capabilities:) ∪
//	{capabilities provided by overlays:-listed packs that declare a manifest}
//
// The third operand is the convergence: a pack listed in overlays: whose
// manifest declares a capability id also feeds the resolver, so its hard_deps
// close and its cluster gates open — without it, overlays:[release] would
// render the pack's units but leave core/gated-commit unselected and the
// releaser's own capability gate closed.
//
// Returns:
//   - answers: "capabilities.<key>" -> "true"/"false" (one key per catalog id;
//     a closed projection so every {{ if .capabilities.<key> }} gate evaluates
//     a real boolean, never an absent-key zero value).
//   - renderPacks: the pack names that must render this pass — the explicit
//     overlays: list (profile order) UNION packs owning resolved capabilities
//     (sorted, deduplicated) UNION feature-activated shipped pilots whose
//     feature key is true in the reconciled features map (sorted, deduplicated).
//     Any of the three selection paths therefore reaches the render loop, and
//     an explicit `features: <key>: false` disables only the default-on path
//     (it is NOT a global veto; an explicit overlays: entry survives).
//   - catalog: the merged catalog (core seeds ∪ discoverable overlay-pack
//     manifests) used to resolve the selection. The caller needs it to compile
//     the CoreSelectionPlan (capability-owned core-output filtering) without
//     re-building the catalog.
//   - selected: the resolved capability set. The caller needs it to compile
//     the CoreSelectionPlan.
//
// bootstrap is the optional greenfield install recipe (nil for every recurring
// render): while no live profile exists it supplies the selection/overlays/
// features the seeded profile will carry, so install renders — including
// --dry-run previews — exactly what the first update will re-render from the
// seeded live profile (preview/apply parity).
//
// STRICT about the profile entry: the profile is inspected before anything
// opens it, and an entry at its path that is not a regular file returns the
// typed refusal (*nonRegularProfileError). Every caller that can report an
// error — the render (update, accept-platform, doctor's managed-drift,
// `diff`'s inventory) — reports it; the callers that cannot (renderPackSet's
// discovery surfaces) fall back, and none of them blocks on the entry.
func resolveCapabilityAnswers(target string, bootstrap []byte) (answers map[string]string, renderPacks []string, catalog *resolver.Catalog, selected *resolver.CapabilitySet, err error) {
	// The refusal is returned unwrapped: the one caller that surfaces an
	// error (the render) prefixes `seam:` itself, so a prefix here would
	// print twice on the `diff` path.
	if perr := profileRefusal(readLiveProfile(target)); perr != nil {
		return nil, nil, nil, nil, perr
	}
	contribs, derr := discoverPackContributions(target)
	if derr != nil {
		return nil, nil, nil, nil, fmt.Errorf("seam: %w", derr)
	}
	survivors := resolver.ResolveContributions(contribs)

	// Build the capability-id <-> pack-name maps from the surviving (post
	// project-wins shadowing) contributions. Both directions are needed:
	// packToID turns an overlays:-listed pack into a capability id for the
	// selection; idToPack turns a resolved capability id into a pack to render.
	idToPack := make(map[string]string, len(survivors))
	packToID := make(map[string]string, len(survivors))
	for _, c := range survivors {
		idToPack[c.Manifest.ID] = c.Pack
		packToID[c.Pack] = c.Manifest.ID
	}

	catalog, merr := resolver.MergeCatalogs(resolver.CoreCatalog(), contribs)
	if merr != nil {
		return nil, nil, nil, nil, fmt.Errorf("seam: %w", merr)
	}

	// Selection = preset(profile) ∪ explicit(capabilities:) ∪ capabilities
	// implied by overlays:-listed packs that declare a manifest.
	explicit := readProfileSelectionWithBootstrap(target, bootstrap) // preset(profile) ∪ capabilities:
	// activeOverlaysWithBootstrap re-reads + re-parses the profile YAML, so
	// read it ONCE and reuse for both the overlay-implied capability path and
	// the explicit render-packs list below (no behavior change; just avoids
	// the double disk read).
	activeList := activeOverlaysWithBootstrap(target, bootstrap)
	overlayImplied := make([]resolver.CapabilityID, 0)
	for _, name := range activeList {
		if id, ok := packToID[name]; ok {
			overlayImplied = append(overlayImplied, id)
		}
	}
	// selectedIDs is the capability-id selection fed to the resolver; the named
	// return `selected` carries the RESOLVED set (with closure-applied hard
	// deps) out to the caller for CoreSelectionPlan compilation.
	selectedIDs := unionCapabilities(explicit, overlayImplied)

	set, rerr := resolver.Resolve(selectedIDs, catalog)
	if rerr != nil {
		return nil, nil, nil, nil, fmt.Errorf("resolve capabilities %v: %w", selectedIDs, rerr)
	}

	// Render answers: one key per catalog id (closed projection).
	out := make(map[string]string, len(catalog.IDs()))
	for _, id := range catalog.IDs() {
		out["capabilities."+capabilityTemplateKey(id)] = boolStr(set.Has(id))
	}

	// Render packs: explicit overlays: list (profile order, preserved) UNION
	// packs owning resolved capabilities (sorted, appended after the explicit
	// list). Preserving explicit-list order keeps existing pack-rendering
	// semantics (shadowing guard sees packs in profile order); the implied
	// additions are sorted for determinism.
	explicitList := activeList
	seen := make(map[string]bool, len(explicitList)+len(survivors))
	packs := make([]string, 0, len(explicitList)+len(survivors))
	for _, name := range explicitList {
		if !seen[name] {
			seen[name] = true
			packs = append(packs, name)
		}
	}
	var implied []string
	for _, id := range set.All() {
		if name, ok := idToPack[id]; ok && !seen[name] {
			seen[name] = true
			implied = append(implied, name)
		}
	}
	sort.Strings(implied)
	packs = append(packs, implied...)

	// Shipped-pilot feature activation: packs whose feature key is true in the
	// reconciled features map (platform-default ∪ project-wins) are unioned in
	// AFTER the explicit overlays: list and the capability-implied packs, with
	// the same `seen` dedup. An explicit `false` disables the DEFAULT but is
	// NOT a global veto — an explicit overlays: entry is already in `seen` and
	// therefore survives the opt-out (the explicit list was processed first).
	for _, name := range featureActivatedPacks(reconciledFeaturesWithBootstrap(target, bootstrap)) {
		if !seen[name] {
			seen[name] = true
			packs = append(packs, name)
		}
	}

	return out, packs, catalog, set, nil
}

// renderPackSet returns the canonical render pack-set for target: the pack
// names that WILL render on the next `vh-agent-harness update`, computed by the
// SAME closure the render seam consumes (resolveCapabilityAnswers — the explicit
// overlays: list UNION packs owning resolved capabilities, with hard_deps closed
// transitively, UNION feature-activated shipped pilots). It is the source of
// truth for "selected === renders" that `overlay list` (and guide's ungated
// hint) rely on, so a pack pulled in TRANSITIVELY via another selected pack's
// hard_dep (e.g. release via harness-dogfood -> core/release) is reported
// selected — not merely "available".
//
// The render path itself does NOT use this helper: it calls
// resolveCapabilityAnswers directly because it also needs the capability
// answers, the merged catalog, and the resolved set. This helper exists for the
// DISCOVERY surfaces (overlay list, guide ungated hint) that need only pack-set
// membership and must stay best-effort.
//
// ok is false when the resolver/catalog/profile-read errored; callers fall back
// to the legacy direct signals (overlays: + capabilities: dual-selection +
// feature pilots) to keep `overlay list` non-fatal on a broken profile. The
// fallback can over-report a pack that fails to render only when the resolver
// itself errored — but a broken catalog/manifest is itself a render blocker the
// operator must fix regardless (render aborts with the same error), so a
// degraded `overlay list` is still directionally honest.
func renderPackSet(target string) (packs []string, ok bool) {
	_, renderPacks, _, _, err := resolveCapabilityAnswers(target, nil)
	if err != nil {
		return nil, false
	}
	return renderPacks, true
}

// discoverPackContributions reads capability-manifest.yml from EVERY
// discoverable overlay pack — embedded under templates/overlays (via
// overlay.KnownPacks) and project-local under
// <target>/.vh-agent-harness/overlays — and returns a PackContribution record
// for each pack that declares a manifest.
//
// SHADOWING MODEL (Model X). A project-local pack shadows an embedded pack by
// name WHOLLY — rendered files (OpenPackFor is project-first at the render
// layer) AND capability identity (this catalog). So:
//
//   - If the project pack HAS a capability-manifest.yml, its manifest becomes
//     the capability (resolver.MergeCatalogs applies project-wins at the merge
//     layer; resolver.ResolveContributions preserves it as SourceProject).
//   - If the project pack has NO manifest, it is overlay-only: it renders its
//     files but provides NO capability, and the embedded capability it shadows
//     by name is DROPPED here (NOT inherited). To REPLACE (rather than drop) a
//     shadowed capability, ship a capability-manifest.yml in the project pack.
//
// This is enforced by building the project pack-name set FIRST and skipping any
// embedded pack whose name it contains BEFORE emitting a contribution, so the
// render layer (OpenPackFor project-first) and the resolver layer (this
// catalog) agree on what "the pack" is. A present-but-malformed manifest is a
// hard error (fail-closed): silently dropping a broken pack from the resolver
// would hide a real configuration problem and could let a hard_dep quietly go
// unsatisfied.
//
// A missing project overlays directory is benign (greenfield or a project that
// ships no packs of its own) and yields contributions from the embedded tree
// only.
func discoverPackContributions(target string) ([]resolver.PackContribution, error) {
	var contribs []resolver.PackContribution

	// Build the project pack-name set FIRST. A project-local pack that shadows
	// an embedded pack by name replaces it WHOLLY (files + capability), so any
	// embedded pack whose name collides MUST be skipped below regardless of
	// whether the project pack has a manifest. A no-manifest project pack is
	// overlay-only (renders its files, provides no capability, drops the
	// embedded capability it shadows); a with-manifest project pack supplies its
	// own capability via the project loop below (MergeCatalogs project-wins).
	projectDir := filepath.Join(target, filepath.FromSlash(overlay.ProjectOverlaysSubdir))
	entries, err := os.ReadDir(projectDir)
	if err != nil {
		// Missing project overlays dir is benign; any other read error fails
		// closed so a permissions problem surfaces rather than silently masking
		// a project pack from the resolver.
		if !os.IsNotExist(err) {
			return nil, fmt.Errorf("discover overlay contributions: read project overlays dir %q: %w", projectDir, err)
		}
		entries = nil
	}
	projectPackNames := make(map[string]struct{}, len(entries))
	for _, e := range entries {
		if e.IsDir() {
			projectPackNames[e.Name()] = struct{}{}
		}
	}

	// Embedded packs (shipped inside the binary). Skip any whose name is
	// shadowed WHOLLY by a project-local pack of the same name (Model X).
	embedded, err := overlay.KnownPacks()
	if err != nil {
		return nil, fmt.Errorf("discover overlay contributions: list embedded packs: %w", err)
	}
	for _, name := range embedded {
		if _, shadowed := projectPackNames[name]; shadowed {
			continue // project pack shadows this embedded pack wholly (files + capability)
		}
		pack, err := overlay.OpenPack(name)
		if err != nil {
			return nil, fmt.Errorf("discover overlay contributions: open embedded pack %q: %w", name, err)
		}
		m, ok, err := pack.ReadCapabilityManifest()
		if err != nil {
			return nil, fmt.Errorf("discover overlay contributions: read manifest %q: %w", name, err)
		}
		if !ok {
			continue // skills-only / no-manifest EMBEDDED pack: renders via overlays: but resolves nothing
		}
		contribs = append(contribs, resolver.PackContribution{
			Pack: name, Source: resolver.SourceEmbedded, Manifest: m,
		})
	}

	// Project-local packs (the consuming project's .vh-agent-harness/overlays).
	// OpenPackFor resolves project-first, so it opens THIS project dir's
	// manifest — the same project pack FS the render loop loads — keeping the
	// resolver and render layers in agreement. A project pack WITHOUT a
	// manifest contributes nothing here (overlay-only); its files still render
	// via the render loop's OpenPackFor.
	for _, e := range entries {
		if !e.IsDir() {
			continue
		}
		name := e.Name()
		pack, err := overlay.OpenPackFor(target, name)
		if err != nil {
			return nil, fmt.Errorf("discover overlay contributions: open project pack %q: %w", name, err)
		}
		m, ok, err := pack.ReadCapabilityManifest()
		if err != nil {
			return nil, fmt.Errorf("discover overlay contributions: read manifest %q: %w", name, err)
		}
		if !ok {
			continue
		}
		contribs = append(contribs, resolver.PackContribution{
			Pack: name, Source: resolver.SourceProject, Manifest: m,
		})
	}
	return contribs, nil
}

// --- greenfield bootstrap (frozen install-only recipe) -----------------------
//
// The bootstrap selection is INSTALL-ONLY and GREENFIELD-ONLY. It exists so a
// fresh `vh-agent-harness install` (no selector, or --full) can seed the FULL
// shipped surface (supervised preset + every shipped core capability + every
// shipped overlay pack) without widening the embedded core default — the core
// default doubles as the RECONCILIATION baseline, and reconciliation UNIONs
// default arrays into existing live profiles (internal/schema
// harness_profile.go), so a default flip there would backfill every existing
// install. The frozen recipe therefore lives outside templates/core, embedded
// binary-only under corpus.InstallFS, and reaches a target ONLY as the staged
// bytes the armed-seed apply writes on a greenfield install.
//
// MECHANISM (preview/apply parity): a bootstrap blob is threaded through the
// seam (seamApply → prepareSeamStaging → renderSeamStaging → the reader cores
// below). While the target has NO live profile, every greenfield-fallback
// reader treats the bootstrap bytes as if they were the live profile — the
// exact bytes apply is about to seed. Staged content, capability selection,
// overlay rendering, and --dry-run preview therefore all resolve from ONE
// effective profile. The moment a live profile exists (any update, doctor,
// accept-platform), the bootstrap is ignored entirely: bootstrap selection
// never leaks into recurring reconciliation.
//
// FUTURE-INVENTORY POLICY: every shipped overlay/capability requires an
// explicit default-in/default-out decision in the inventory ledger
// (internal/cli/bootstrap_inventory_test.go) at introduction time; the frozen
// recipe enumerates the `in` set. See templates/install/full-harness-profile.yml.

// bootstrapRecipeBytes returns the FROZEN full-install recipe from
// corpus.InstallFS, schema-validated. It is the greenfield default for a
// no-selector or --full install. The recipe is versioned with the binary: a
// shipped pack is distributed to fresh installs by adding it here AND to the
// inventory ledger in the same change.
func bootstrapRecipeBytes() ([]byte, error) {
	raw, err := fs.ReadFile(corpus.InstallFS, path.Join(corpus.InstallDir, "full-harness-profile.yml"))
	if err != nil {
		return nil, fmt.Errorf("bootstrap recipe: read embedded templates/install/full-harness-profile.yml: %w", err)
	}
	if errs := validateBootstrapProfile(raw); len(errs) > 0 {
		return nil, fmt.Errorf("bootstrap recipe: embedded full-harness-profile.yml is schema-invalid: %v", errs)
	}
	return raw, nil
}

// corpusDefaultProfileBytes returns the embedded platform-default (minimal)
// profile bytes — the historical greenfield seed and the reconciliation
// baseline. Used directly for `install --minimal` and as the base for
// `install --profile <preset>` seeding.
func corpusDefaultProfileBytes() ([]byte, error) {
	sub, err := fs.Sub(corpus.CoreFS, corpus.CoreDir)
	if err != nil {
		return nil, fmt.Errorf("bootstrap default: embed sub %q: %w", corpus.CoreDir, err)
	}
	raw, err := fs.ReadFile(sub, harnessProfileName)
	if err != nil {
		return nil, fmt.Errorf("bootstrap default: read embedded %s: %w", harnessProfileName, err)
	}
	return raw, nil
}

// profileLineRe matches the leading `profile:` key line in a profile document.
// First-match replacement keeps `install --profile <preset>` seeds
// byte-identical to the historical default except for the one preset line, so
// armed-file reconciliation sees the most conservative possible diff.
var profileLineRe = regexp.MustCompile(`(?m)^profile:[^\n]*$`)

// presetProfileBytes returns the embedded platform default with its
// `profile:` line swapped to preset (e.g. `supervised`). The result is
// schema-validated before return; an unknown preset fails there. Used for
// greenfield `install --profile <preset>` seeding.
func presetProfileBytes(preset string) ([]byte, error) {
	raw, err := corpusDefaultProfileBytes()
	if err != nil {
		return nil, err
	}
	if !profileLineRe.Match(raw) {
		return nil, fmt.Errorf("bootstrap preset: embedded default has no `profile:` line to swap")
	}
	out := profileLineRe.ReplaceAll(raw, []byte("profile: "+preset))
	if errs := validateBootstrapProfile(out); len(errs) > 0 {
		return nil, fmt.Errorf("bootstrap preset %q: resulting profile is schema-invalid: %v", preset, errs)
	}
	return out, nil
}

// validateBootstrapProfile runs the schema envelope check on a candidate
// bootstrap blob. Install resolves and validates ALL bootstrap bytes BEFORE
// any write (fail-closed usage errors), so the reader cores below can trust a
// bootstrap they are handed.
func validateBootstrapProfile(raw []byte) []schema.FieldError {
	return (schema.HarnessProfile{}).Validate(raw)
}

// parseBootstrapSelection projects a validated bootstrap blob onto the summary
// install reports (preset, explicit capabilities, explicit overlays). Pure;
// split from the accessors so tests and the install report share one parser.
func parseBootstrapSelection(raw []byte) (profile string, capabilities, overlays []string) {
	var d struct {
		Profile      string   `yaml:"profile"`
		Capabilities []string `yaml:"capabilities"`
		Overlays     []string `yaml:"overlays"`
	}
	if err := yaml.Unmarshal(raw, &d); err != nil {
		return "", nil, nil
	}
	return strings.TrimSpace(d.Profile), d.Capabilities, d.Overlays
}

// readProfileAnswersWithBootstrap is readProfileAnswers with an optional
// greenfield bootstrap: while the live profile is ABSENT, the bootstrap bytes
// (validated) are projected exactly as the live profile would be — otherwise
// the corpus default. A present live profile always wins and the bootstrap is
// ignored (greenfield-only by construction).
//
// STRICT, and the seam's FIRST read of the profile (prepareSeamStaging): the
// profile is inspected before anything opens it, and an entry at its path
// that is not a regular file returns the typed refusal (*nonRegularProfileError)
// instead of blocking. `update`, `update --dry-run` and `accept-platform`
// fail with it, before any plan is built and before anything is written.
func readProfileAnswersWithBootstrap(target string, bootstrap []byte) (map[string]string, error) {
	e := readLiveProfile(target)
	if perr := profileRefusal(e); perr != nil {
		return nil, perr
	}
	if e.state == liveEntryRegular {
		// Live profile present: historical behavior, bootstrap ignored.
		if errs := (schema.HarnessProfile{}).Validate(e.bytes); len(errs) > 0 {
			return map[string]string{}, nil
		}
		return projectProfileAnswers(e.bytes), nil
	}
	if len(bootstrap) > 0 {
		if errs := validateBootstrapProfile(bootstrap); len(errs) > 0 {
			return map[string]string{}, nil // defensive; install pre-validates
		}
		return projectProfileAnswers(bootstrap), nil
	}
	return corpusDefaultProfileAnswers(), nil
}

// readProfileSelectionWithBootstrap is readProfileSelection with an optional
// greenfield bootstrap: while the live profile is ABSENT, the selection is
// preset ∪ explicit capabilities parsed from the bootstrap bytes — the exact
// selection the seeded profile will drive on every subsequent render. Lenient
// about the profile entry (see the reader tiers above).
func readProfileSelectionWithBootstrap(target string, bootstrap []byte) []resolver.CapabilityID {
	raw, ok := profileBytes(target)
	if ok {
		if errs := (schema.HarnessProfile{}).Validate(raw); len(errs) > 0 {
			return nil // malformed; baseline-only (doctor reports the schema error)
		}
		profile, caps := parseProfileSelection(raw)
		return unionCapabilities(presetCapabilities(profile), caps)
	}
	if len(bootstrap) > 0 {
		profile, caps := parseProfileSelection(bootstrap)
		return unionCapabilities(presetCapabilities(profile), caps)
	}
	return corpusDefaultProfileSelection()
}

// activeOverlaysWithBootstrap is activeOverlays with an optional greenfield
// bootstrap: while the live profile is ABSENT, the explicit overlays list is
// parsed from the bootstrap bytes (so a full-recipe install actually RENDERS
// the recipe's overlay packs on the first pass). Historical default when no
// bootstrap is supplied (nil — the embedded default declares none). Lenient
// about the profile entry (see the reader tiers above).
func activeOverlaysWithBootstrap(target string, bootstrap []byte) []string {
	raw, ok := profileBytes(target)
	if ok {
		if errs := (schema.HarnessProfile{}).Validate(raw); len(errs) > 0 {
			return nil
		}
		var d struct {
			Overlays []string `yaml:"overlays"`
		}
		if err := yaml.Unmarshal(raw, &d); err != nil {
			return nil
		}
		return d.Overlays
	}
	if len(bootstrap) > 0 {
		var d struct {
			Overlays []string `yaml:"overlays"`
		}
		if err := yaml.Unmarshal(bootstrap, &d); err != nil {
			return nil
		}
		return d.Overlays
	}
	return nil
}

// reconciledFeaturesWithBootstrap is reconciledFeatures with an optional
// greenfield bootstrap: while the live profile is ABSENT, the bootstrap's
// features map is project-wins merged over the platform default — exactly the
// merge a live profile carrying the same bytes would produce. Lenient about
// the profile entry (see the reader tiers above).
func reconciledFeaturesWithBootstrap(target string, bootstrap []byte) map[string]bool {
	merged := corpusDefaultFeatures()
	raw, ok := profileBytes(target)
	var live []byte
	if ok {
		live = raw
	} else if len(bootstrap) > 0 {
		live = bootstrap
	} else {
		return merged // greenfield, no bootstrap; platform default verbatim
	}
	if errs := (schema.HarnessProfile{}).Validate(live); len(errs) > 0 {
		return merged // malformed; platform default verbatim
	}
	var d struct {
		Features map[string]bool `yaml:"features"`
	}
	if err := yaml.Unmarshal(live, &d); err != nil {
		return merged
	}
	for k, v := range d.Features {
		merged[k] = v // project-wins per key
	}
	return merged
}

// --- modules: deprecation (Phase 5) ------------------------------------------
//
// `modules:` is the legacy profile field that pre-dates the capability-preset
// model. Under Phase 5 it is redundant: the `profile:` enum's presets now carry
// the intent `modules:` once approximated (a curated bundle of agents). It is
// NOT removed from the schema (deprecation only, so existing profiles keep
// parsing), but a non-empty `modules:` list surfaces a one-line warning on every
// update and doctor run so operators know to migrate.

// profileDeprecationSink is the writer for profile-deprecation warnings. It
// defaults to os.Stderr (the seam.go warning channel) but is a package-level
// variable so tests can swap it for a buffer and assert the warning text. This
// mirrors the swappable-sink precedent in internal/runtime/bare.go
// (`bareStderr`) and internal/permission/permission.go (`stderr`).
var profileDeprecationSink io.Writer = os.Stderr

// modulesDeprecationWarning returns the one-line deprecation warning for a
// non-empty `modules:` list, or "" when the list is nil/empty (no warning to
// emit). Pure + testable; the caller owns the sink write. The modules values are
// not interpolated into the message (they are operator-controlled and could
// contain shell metacharacters); only the count is reported.
func modulesDeprecationWarning(modules []string) string {
	if len(modules) == 0 {
		return ""
	}
	noun := "entry"
	if len(modules) > 1 {
		noun = "entries"
	}
	return fmt.Sprintf(
		"seam: warning: vh-harness-profile.yml `modules:` (%d %s) is deprecated; "+
			"use the `profile:` enum (presets) and `capabilities:` (opt-in union) instead.\n",
		len(modules), noun,
	)
}

// liveProfileModules reads the `modules:` list from the LIVE S3 profile only
// (NOT the embedded default), returning nil when the live profile is absent.
// This keeps the greenfield seeding render (install) quiet: with no live
// profile yet there is nothing to read, so the warning never fires. The warning
// surfaces only on a real update/doctor where the operator's live profile still
// carries a now-meaningless `modules:`. (The embedded default no longer ships a
// `modules:` block — it was removed once `profile:` presets replaced it — so
// fresh greenfield profiles never carry the deprecated field.) A malformed
// profile yields nil (doctor reports the schema error separately). Lenient
// about the profile entry (see the reader tiers above).
func liveProfileModules(target string) []string {
	raw, ok := profileBytes(target)
	if !ok {
		return nil // greenfield; no live profile to warn about
	}
	if errs := (schema.HarnessProfile{}).Validate(raw); len(errs) > 0 {
		return nil // malformed; doctor reports the schema error
	}
	var d struct {
		Modules []string `yaml:"modules"`
	}
	if err := yaml.Unmarshal(raw, &d); err != nil {
		return nil
	}
	return d.Modules
}

// emitModulesDeprecationWarning writes the modules-deprecation warning to
// profileDeprecationSink when the live profile carries a non-empty `modules:`
// list. No-op otherwise (greenfield, empty modules, or malformed profile). Used
// by renderSeamStaging so the warning fires on both update (seamApply) and
// doctor (checkManagedDrift) renders.
func emitModulesDeprecationWarning(target string) {
	if msg := modulesDeprecationWarning(liveProfileModules(target)); msg != "" {
		fmt.Fprint(profileDeprecationSink, msg)
	}
}
