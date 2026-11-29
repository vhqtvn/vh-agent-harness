package cli

// harness-dogfood project-local overlay pack — render-level tests.
//
// These mirror internal/cli/release_render_test.go for the SECOND overlay pack
// and the FIRST project-local one. They prove the pack mechanics for
// `harness-dogfood` (a dogfood pack shipping the `harness-release-readiness`
// agent): the manifest parses + grammar is valid, discoverPackContributions
// finds the project pack via OpenPackFor, selecting project/harness-dogfood
// pulls core/release (transitive hard-dep) and core/gated-commit, and opting the
// pack into the profile renders the agent at .opencode/agents/ with the
// {file:...} prompt contract pinned.
//
// HONEST scope note: the readiness REASONING (does the migration note cover the
// six changes; is the roster shrink BREAKING) lives inside the agent prompt and
// is NOT testable without a live model. These tests cover the PACK MECHANICS
// (discovery / closure / render / prompt-form) — the same surface the release
// pack's tests cover — not the agent's G1–G5 evaluation. The G6 section's
// DETERMINISTIC prose (skill-pilot evidence / S2 holds) IS pinned by
// TestHarnessDogfood_ReleaseReadinessCarriesG6Gate below: it is content a
// regression can silently delete, not model reasoning, so it is assertable.

import (
	"bytes"
	"encoding/json"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"

	"github.com/vhqtvn/vh-agent-harness/internal/jsonc"
	"github.com/vhqtvn/vh-agent-harness/internal/overlay"
	"github.com/vhqtvn/vh-agent-harness/internal/resolver"
)

// harnessDogfoodAgent is the agent the harness-dogfood pack provides.
const harnessDogfoodAgent = "harness-release-readiness"

// harnessDogfoodCapability is the capability id the project pack declares.
const harnessDogfoodCapability = "project/harness-dogfood"

// harnessDogfoodViaOverlaysProfile selects the pack through the expert-override
// path (the path the dogfood repo's own profile uses). Mirrors
// releaseViaOverlaysProfile.
const harnessDogfoodViaOverlaysProfile = "profile: supervised\nfeatures:\n  backlog: true\noverlays: [harness-dogfood]\npolicy_packs: []\n"

// harnessDogfoodManifestYAML mirrors the real pack's capability-manifest.yml
// exactly (id project/harness-dogfood, provides [harness-release-readiness],
// hard_deps [core/release]). Kept inline so the test is hermetic to the temp
// root and asserts the real structural contract.
const harnessDogfoodManifestYAML = "id: project/harness-dogfood\nprovides:\n  - harness-release-readiness\nhard_deps:\n  - core/release\noptional_deps: []\n"

// harnessDogfoodAppendJSONC mirrors the real pack's opencode-append.jsonc
// agent block. The {file:...} prompt form is the A-F1 contract under test.
// Since the 2026-10 uniform dead-man backstop decision, the pack carries NO
// researcher steps key (the researcher→50 pin, 64d4d53, is superseded —
// researcher inherits the core 10000 backstop); see
// TestSeamRender_UniformStepsBackstop in capability_render_test.go.
// The mirror is pinned 1:1 (parsed-block equality) against the REAL pack file
// by TestHarnessDogfood_UniformBackstopLiveSurfaces below, so a change
// to either surface must land in both — the fixture cannot silently drift.
const harnessDogfoodAppendJSONC = `{
  "agent": {
    "harness-release-readiness": {
      "description": "Harness release-readiness reporter (dogfood) — read-only orchestrator ABOVE the existing tag-driven releaser; answers 'is vh-agent-harness ready to hand off to releaser?' via a G0–G7 evidence checklist. Never tags/commits/pushes; edits ONLY the release-readiness-pass artifact at .vh-agent-harness/release-readiness-pass.json.",
      "mode": "subagent",
      "color": "accent",
      "prompt": "{file:.opencode/agents/harness-release-readiness.md}",
      "permission": {
        "bash": { "__placeholder__": "deny" },
        "task": { "__placeholder__": "deny" },
        "edit": "deny"
      }
    }
  }
}
`

// harnessDogfoodPermissionPackJSONC mirrors the real pack's permission-pack.jsonc
// (readonly + git_readonly allow, gate deny, harness deny, task {"*":"deny"},
// delegateFrom the three orchestrators, NO gateExempt — satisfies the validate
// rule: gate key present + no gateExempt). Carries editOverrides for the
// exclusive release-readiness-pass artifact path — the ONE scoped file the
// readiness agent may edit. The releaser's permission-pack intentionally omits
// this override.
const harnessDogfoodPermissionPackJSONC = `{
  "agents": {
    "harness-release-readiness": {
      "location": {
        "wildcard": "deny",
        "readonly": "allow",
        "git_readonly": "allow",
        "gate": "deny",
        "harness": "deny",
        "editOverrides": { ".vh-agent-harness/release-readiness-pass.json": "allow" }
      },
      "task": { "*": "deny" },
      "delegateFrom": ["build", "coordination", "project-coordinator"]
    }
  }
}
`

// writeHarnessDogfoodPack materializes the project-local harness-dogfood pack
// into root's .vh-agent-harness/overlays/harness-dogfood/, mirroring the real
// repo's pack. The agent .md is minimal (content is out of test scope — the
// G1–G5 reasoning is not assertable without a live model); the manifest,
// opencode-append, and permission-pack mirror the real structural files exactly
// because those ARE the mechanics under test. Used by both the discovery/closure
// tests and the render tests.
func writeHarnessDogfoodPack(t *testing.T, root string) {
	t.Helper()
	packDir := filepath.Join(root, filepath.FromSlash(overlay.ProjectOverlaysSubdir), "harness-dogfood")
	agentsDir := filepath.Join(packDir, "agents")
	if err := os.MkdirAll(agentsDir, 0o755); err != nil {
		t.Fatal(err)
	}
	writeFile := func(path, content string) {
		if err := os.WriteFile(path, []byte(content), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	writeFile(filepath.Join(packDir, "capability-manifest.yml"), harnessDogfoodManifestYAML)
	// Minimal agent file — the prompt-form contract only requires the file to
	// exist and be referenced as {file:...}; the G1–G5 content is not asserted.
	writeFile(filepath.Join(agentsDir, "harness-release-readiness.md"), "# harness-release-readiness (test fixture)\n")
	writeFile(filepath.Join(packDir, "opencode-append.jsonc"), harnessDogfoodAppendJSONC)
	writeFile(filepath.Join(packDir, "permission-pack.jsonc"), harnessDogfoodPermissionPackJSONC)
}

// assertHarnessDogfoodRendered is the shared assertion block for a
// harness-dogfood-selected render: the agent file lands on disk, the agent is
// registered in opencode.jsonc, the transitive closure (core/release via
// hard-dep; core/gated-commit via core/release) renders the releaser + the
// gated-commit cluster, the delegateFrom task edges inject, and the {file:...}
// prompt contract holds. Mirrors assertReleaserRendered.
func assertHarnessDogfoodRendered(t *testing.T, root string) {
	t.Helper()
	// 1. The agent file lands on disk under .opencode/agents/.
	agentPath := filepath.Join(root, ".opencode", "agents", "harness-release-readiness.md")
	if _, err := os.Stat(agentPath); err != nil {
		t.Fatalf("harness-release-readiness.md must land on disk when harness-dogfood is selected: %v", err)
	}
	body, err := os.ReadFile(agentPath)
	if err != nil {
		t.Fatalf("read harness-release-readiness.md: %v", err)
	}
	if len(body) == 0 {
		t.Errorf("harness-release-readiness.md must be non-empty")
	}

	// 2. The agent is registered in opencode.jsonc AND the hard-dep closure
	//    renders with it: core/release -> releaser, core/gated-commit -> the
	//    7-agent commit cluster.
	rendered := parseRenderedAgents(t, root)
	if !rendered[harnessDogfoodAgent] {
		t.Errorf("harness-release-readiness agent must be registered in opencode.jsonc when harness-dogfood is selected; rendered=%v", capRenderSortedKeys(rendered))
	}
	assertAgentsPresent(t, rendered, ungatedAgents)
	assertAgentsPresent(t, rendered, gatedCommitAgents)
	assertAgentsPresent(t, rendered, []string{releaserAgent, harnessDogfoodAgent})

	// 3. The delegateFrom task edges from the orchestrators must inject: each
	//    orchestrator's task map gains harness-release-readiness:allow.
	edges := parseRenderedTaskEdges(t, root)
	for _, orch := range orchestrators {
		if !edges[orch][harnessDogfoodAgent] {
			t.Errorf("%s -> harness-release-readiness task edge must render when harness-dogfood is selected (delegateFrom); %s.task=%v", orch, orch, sortedKeysOf(edges[orch]))
		}
	}

	// 4. The prompt contract (A-F1): agent.harness-release-readiness.prompt MUST
	//    be the {file:...} reference form. Pin it like assertReleaserPromptContract.
	assertHarnessDogfoodPromptContract(t, root)
}

// assertHarnessDogfoodPromptContract pins the A-F1 contract for the readiness
// agent: the rendered prompt MUST be the {file:...} reference form. Mirrors
// assertReleaserPromptContract.
func assertHarnessDogfoodPromptContract(t *testing.T, root string) {
	t.Helper()
	cfg, err := os.ReadFile(filepath.Join(root, "opencode.jsonc"))
	if err != nil {
		t.Fatalf("read opencode.jsonc: %v", err)
	}
	var doc struct {
		Agent map[string]struct {
			Prompt string `json:"prompt"`
		} `json:"agent"`
	}
	if err := json.Unmarshal(cfg, &doc); err != nil {
		t.Fatalf("unmarshal opencode.jsonc: %v\n--- cfg ---\n%s", err, cfg)
	}
	rel, ok := doc.Agent[harnessDogfoodAgent]
	if !ok {
		t.Fatalf("harness-release-readiness agent must be registered before asserting prompt contract")
	}
	if got, want := rel.Prompt, "{file:.opencode/agents/harness-release-readiness.md}"; got != want {
		t.Errorf("agent.harness-release-readiness.prompt must use the {file:...} reference form (required for prompt-file validation to stat-resolve it); got %q, want %q", got, want)
	}
}

// TestHarnessDogfood_ManifestGrammarValid asserts the project pack's manifest id
// satisfies the catalog grammar (`^[a-z][a-z0-9-]*/[a-z][a-z0-9-]*$`).
// `project/harness-dogfood` is valid; this pins it so a future rename cannot
// silently break discovery.
func TestHarnessDogfood_ManifestGrammarValid(t *testing.T) {
	m, err := resolver.ParseManifest([]byte(harnessDogfoodManifestYAML))
	if err != nil {
		t.Fatalf("parse manifest: %v", err)
	}
	if got, want := m.ID, harnessDogfoodCapability; got != want {
		t.Errorf("manifest id: got %q, want %q", got, want)
	}
	if errs := m.Validate(); len(errs) > 0 {
		t.Errorf("manifest must be structurally valid; got %d error(s): %v", len(errs), errs)
	}
}

// TestHarnessDogfood_DiscoverFindsProjectPack asserts discoverPackContributions
// finds the project-local pack via OpenPackFor (project-first discovery), tagged
// SourceProject, alongside the embedded release pack.
func TestHarnessDogfood_DiscoverFindsProjectPack(t *testing.T) {
	root := t.TempDir()
	writeHarnessDogfoodPack(t, root)

	contribs, err := discoverPackContributions(root)
	if err != nil {
		t.Fatalf("discoverPackContributions: %v", err)
	}
	var dogfoodContrib *resolver.PackContribution
	foundRelease := false
	for i := range contribs {
		if contribs[i].Pack == "harness-dogfood" {
			dogfoodContrib = &contribs[i]
		}
		if contribs[i].Manifest.ID == "core/release" {
			foundRelease = true
		}
	}
	if dogfoodContrib == nil {
		t.Fatalf("discoverPackContributions must find the project harness-dogfood pack; got %+v", contribs)
	}
	if dogfoodContrib.Source != resolver.SourceProject {
		t.Errorf("harness-dogfood contribution source: got %v, want project", dogfoodContrib.Source)
	}
	if dogfoodContrib.Manifest.ID != harnessDogfoodCapability {
		t.Errorf("harness-dogfood manifest id: got %q, want %q", dogfoodContrib.Manifest.ID, harnessDogfoodCapability)
	}
	if !foundRelease {
		t.Errorf("embedded core/release must still be discovered alongside the project pack (no shadowing by name)")
	}
}

// TestHarnessDogfood_ClosurePullsReleaseAndGatedCommit asserts selecting
// project/harness-dogfood pulls core/release (direct hard-dep) and
// core/gated-commit (transitive, via core/release's hard-dep) in the resolved
// closure. This is the transitive hard-dep closure contract for a project pack
// depending on an embedded pack.
func TestHarnessDogfood_ClosurePullsReleaseAndGatedCommit(t *testing.T) {
	root := t.TempDir()
	writeHarnessDogfoodPack(t, root)

	contribs, err := discoverPackContributions(root)
	if err != nil {
		t.Fatalf("discoverPackContributions: %v", err)
	}
	merged, err := resolver.MergeCatalogs(resolver.CoreCatalog(), contribs)
	if err != nil {
		t.Fatalf("MergeCatalogs: %v", err)
	}
	if _, ok := merged.Get(harnessDogfoodCapability); !ok {
		t.Fatalf("merged catalog must carry %s", harnessDogfoodCapability)
	}
	set, err := resolver.Resolve([]resolver.CapabilityID{harnessDogfoodCapability}, merged)
	if err != nil {
		t.Fatalf("Resolve([%s]): %v", harnessDogfoodCapability, err)
	}
	if !set.Has("core/release") {
		t.Errorf("project/harness-dogfood closure must pull core/release (direct hard_dep); got %v", set.All())
	}
	if !set.Has("core/gated-commit") {
		t.Errorf("project/harness-dogfood closure must pull core/gated-commit (transitive, via core/release); got %v", set.All())
	}
	// The closure must also surface the provided agents: releaser (core/release)
	// and harness-release-readiness (project/harness-dogfood).
	agents := set.Agents()
	if !containsStr(agents, releaserAgent) {
		t.Errorf("closure agent roster must include releaser; got %v", agents)
	}
	if !containsStr(agents, harnessDogfoodAgent) {
		t.Errorf("closure agent roster must include harness-release-readiness; got %v", agents)
	}
}

// TestSeamRender_HarnessDogfoodViaOverlaysRendersPackAndClosure proves the
// end-to-end render: opting the pack into the profile (overlays:[harness-dogfood])
// renders the agent file, registers the agent with the {file:...} prompt, pulls
// the releaser + gated-commit cluster via the hard-dep closure, injects the
// delegateFrom edges, and keeps doctor HEALTHY.
func TestSeamRender_HarnessDogfoodViaOverlaysRendersPackAndClosure(t *testing.T) {
	root := t.TempDir()
	seamInstallInto(t, root)
	writeProfile(t, root, harnessDogfoodViaOverlaysProfile)
	writeHarnessDogfoodPack(t, root)
	if _, err := seamUpdateOut(t, root); err != nil {
		t.Fatalf("update with overlays:[harness-dogfood]: %v", err)
	}
	assertHarnessDogfoodRendered(t, root)

	out := seamDoctorOut(t, root)
	if !strings.Contains(out, "result: HEALTHY") {
		t.Errorf("doctor must report HEALTHY when harness-dogfood is selected; got:\n%s", out)
	}
	if strings.Contains(out, "drifted") {
		t.Errorf("doctor must report NO drifted files when harness-dogfood is selected; got:\n%s", out)
	}
}

// containsStr reports whether s contains x. Small helper to avoid importing
// slices for a one-off membership check on a short list.
func containsStr(s []string, x string) bool {
	for _, v := range s {
		if v == x {
			return true
		}
	}
	return false
}

// TestHarnessDogfood_ReleaseReadinessCarriesG6Gate is the deterministic content
// contract for the G6 release gate (skill-pilot evidence / S2 holds). Unlike the
// G1–G5 reasoning (not assertable without a live model), the G6 section is
// deterministic prose a regression can silently delete — so this test pins its
// presence in BOTH the AUTHORITATIVE overlay source
// (.vh-agent-harness/overlays/harness-dogfood/agents/harness-release-readiness.md)
// AND its 1:1 RENDERED MIRROR (.opencode/agents/harness-release-readiness.md):
// the source catches a direct edit that drops G6; the mirror catches a stale or
// hand-edited render (the update path must regenerate it, never hand-edit it).
// If G6 drifts out of either surface, this test fails before a held-for-pilot
// skill can ship unaudited.
func TestHarnessDogfood_ReleaseReadinessCarriesG6Gate(t *testing.T) {
	root := findModuleRoot(t)
	relPaths := []string{
		filepath.Join(".vh-agent-harness", "overlays", "harness-dogfood", "agents", "harness-release-readiness.md"),
		filepath.Join(".opencode", "agents", "harness-release-readiness.md"),
	}
	for _, rel := range relPaths {
		body, err := os.ReadFile(filepath.Join(root, rel))
		if err != nil {
			t.Fatalf("read readiness agent %s: %v", rel, err)
		}
		assertG6GateContent(t, rel, string(body))
	}
}

// assertG6GateContent asserts the distinctive G6 tokens are present in one
// readiness agent body. Each needle is new content the pre-G6 readiness agent
// did NOT carry (or, for SATISFIED, is confirmed alongside the distinctive
// siblings), so a regression that drops the G6 section fails here.
func assertG6GateContent(t *testing.T, label, got string) {
	t.Helper()
	checks := []struct{ name, needle string }{
		{"G6 section header", "## G6 — Skill pilot evidence (S2 holds)"},
		{"G6 blocker id G6_Skill_Pilot_Evidence", "G6_Skill_Pilot_Evidence"},
		{"PENDING verdict token", "PENDING"},
		{"SATISFIED verdict token", "SATISFIED"},
		{"stable hold ID cross-check requirement", "stable hold ID"},
		{"ready:no + null-handoff behavior (scoped to G6)", "G6 blocker forces"},
	}
	for _, c := range checks {
		if !strings.Contains(got, c.needle) {
			t.Errorf("%s: missing %s — %q (G6 gate content drifted out of the readiness agent)", label, c.name, c.needle)
		}
	}
}

// TestHarnessDogfood_ReleaseReadinessCarriesG7Gate is the deterministic content
// contract for the G7 release gate section (release-time DEFER enforcement).
// Since the O3 phase-honest correction (2026-09-26, task card
// release-readiness-g7-invocation-surface), G7 is DOCUMENTARY at the readiness
// phase: the agent does NOT execute the release-mode evaluator (whose
// freshness handshake is satisfiable only at HEAD=M, post-manifest-commit —
// never at the readiness phase's HEAD=N), emits NO G7 verdict, and the final
// defer-gate verification lives post-M at the release wrapper (authoritative),
// the releaser's Step 3.3 item 4 re-verification, and CI. This test pins that
// contract in BOTH the AUTHORITATIVE overlay source AND its 1:1 RENDERED
// MIRROR. It also re-asserts that G6 was NOT weakened by the G7 rework (the
// two gates are independent and both must survive).
func TestHarnessDogfood_ReleaseReadinessCarriesG7Gate(t *testing.T) {
	root := findModuleRoot(t)
	relPaths := []string{
		filepath.Join(".vh-agent-harness", "overlays", "harness-dogfood", "agents", "harness-release-readiness.md"),
		filepath.Join(".opencode", "agents", "harness-release-readiness.md"),
	}
	for _, rel := range relPaths {
		body, err := os.ReadFile(filepath.Join(root, rel))
		if err != nil {
			t.Fatalf("read readiness agent %s: %v", rel, err)
		}
		got := string(body)
		t.Run(rel, func(t *testing.T) {
			assertG7GateContent(t, rel, got)
			// G6 must NOT be weakened by the G7 addition — re-run the G6 contract
			// in the same body so a regression that swapped G6 for G7 fails here.
			assertG6GateContent(t, rel+" (G6-not-weakened)", got)
		})
	}
}

// assertG7GateContent asserts the distinctive phase-honest G7 tokens are
// present in one readiness agent body, and that the removed executable-G7
// machinery stays absent. Each positive needle is content the pre-O3
// readiness agent did NOT carry; each negative needle is content it DID carry
// before the O3 correction removed it (a regression that re-introduces the
// structurally-impossible G7 step fails here).
func assertG7GateContent(t *testing.T, label, got string) {
	t.Helper()
	checks := []struct{ name, needle string }{
		{"G7 section header (phase-honest)", "### G7 — release-time DEFER enforcement gate (advisory, phase-honest)"},
		{"checklist header bumped to G0–G7", "G0–G7"},
		{"source:review-defer candidate selection", "source:review-defer"},
		// Widened provenance scope (option b): the release manifest
		// dispositions EVERY firing card the release-prep enumerator surfaces,
		// not just source:review-defer. The pre-widening policy did NOT
		// enumerate source:external-study at all (it was the un-anticipated
		// provenance in the v0.19.0 incident), so pinning
		// "source:external-study" here fails on any regression that
		// re-narrows the scope. See decision memo
		// researches/decisions/2026-08-02-defer-liveness-provenance-scope-divergence.md.
		{"external-study release-relevant (widened scope)", "source:external-study"},
		{"deterministic evaluator named (descriptive only)", "check-defer-triggers.mjs --mode=release"},
		{"wrapper authority wording (scripts/release-tag.sh)", "scripts/release-tag.sh"},
		{"phase matrix: no final G7 verdict at the readiness phase", "No final G7 verdict exists at this phase"},
		{"agent does not execute the evaluator", "does NOT execute the evaluator"},
		{"final controls named (releaser Step 3.3 item 4)", "releaser Step 3.3 item 4"},
		{"write posture honest (no protected-state writes)", "no protected-state writes"},
		{"write posture honest (transient scratch under repo tmp/)", "transient per-git-call scratch lives under repo"},
		{"advisory parent-orchestrator release-prep note", "MAY run the release-prep enumerator"},
		{"advisory never a prerequisite, never a gate", "never a readiness-agent prerequisite, never a gate"},
		{"wrapper-authoritative restatement", "AUTHORITATIVE"},
		{"evaluator-error refusal class (post-M surfaces)", "evaluator-error"},
		{"absent/empty tasks-dir pass policy", "Absence policy"},
	}
	for _, c := range checks {
		if !strings.Contains(got, c.needle) {
			t.Errorf("%s: missing %s — %q (phase-honest G7 content drifted out of the readiness agent)", label, c.name, c.needle)
		}
	}
	// Negative contract (O3): the removed executable G7 machinery must stay
	// out. Each absent needle is content the pre-O3 readiness agent carried —
	// a regression that restores it re-introduces the chronology defect (a
	// release-mode run at HEAD=N deterministically classifies evaluator-error
	// and used to force ready:no on every ceremony).
	absent := []struct{ name, needle string }{
		{"bare-node release-mode invocation", "node .opencode/scripts/check-defer-triggers.mjs --mode=release"},
		{"G7 verdict id machinery (G7 emits no verdict)", "G7_ReleaseDeferGate"},
		{"G7-emitted blocker rule", "G7 blocker forces"},
		{"stale activation ref (concept retired v0.13.0)", "(after activation)"},
	}
	for _, c := range absent {
		if strings.Contains(got, c.needle) {
			t.Errorf("%s: stale %s present — %q must be absent (O3 phase-honest G7 contract)", label, c.name, c.needle)
		}
	}
}

// TestHarnessDogfood_ReleaseReadinessCarriesManifestAuthority is the deterministic
// content contract for the manifest-authority reframing of G7. The committed
// disposition manifest at .vh-agent-harness/release-defer-dispositions.json is
// the SOLE release authority; .local/ is provenance transport for promoter mode
// only. This test pins the new framing in BOTH the AUTHORITATIVE overlay
// source AND its 1:1 RENDERED MIRROR so a regression that re-introduces the
// old "local candidate cards are authoritative" overclaim (or drops the
// manifest ceremony / override ceremony / absence-policy reframing) fails
// before a release can ship with a weakened release gate.
func TestHarnessDogfood_ReleaseReadinessCarriesManifestAuthority(t *testing.T) {
	root := findModuleRoot(t)
	relPaths := []string{
		filepath.Join(".vh-agent-harness", "overlays", "harness-dogfood", "agents", "harness-release-readiness.md"),
		filepath.Join(".opencode", "agents", "harness-release-readiness.md"),
	}
	for _, rel := range relPaths {
		body, err := os.ReadFile(filepath.Join(root, rel))
		if err != nil {
			t.Fatalf("read readiness agent %s: %v", rel, err)
		}
		t.Run(rel, func(t *testing.T) {
			assertManifestAuthorityContent(t, rel, string(body))
		})
	}
}

// assertManifestAuthorityContent asserts the distinctive manifest-authority
// tokens are present in one readiness agent body. Each needle is content the
// pre-manifest G7 framing did NOT carry, so a regression that re-introduces the
// "local cards authoritative" overclaim (or drops the operator-side ceremony
// docs) fails here.
func assertManifestAuthorityContent(t *testing.T, label, got string) {
	t.Helper()
	checks := []struct{ name, needle string }{
		{"committed disposition manifest path", ".vh-agent-harness/release-defer-dispositions.json"},
		{"manifest authority framing (Release authority)", "Release authority"},
		{"local reframed as provenance transport", "provenance transport"},
		{"absence policy reframed manifest-authoritative", "manifest-authoritative"},
		{"manifest ceremony subsection", "Manifest ceremony"},
		{"override ceremony subsection", "Override ceremony"},
		{"wrapper override flag release-version", "--override-release-version"},
		{"wrapper override flag manifest-sha", "--override-manifest-sha"},
		{"release-version evaluator flag", "--release-version"},
		// (O3 phase-honest note, 2026-09-26): the evaluator-envelope field
		// needles that used to live here ("accepted_overrides",
		// "disclose_ids") pinned the readiness agent's envelope-PARSING step —
		// removed with the executable G7 prescription, since the agent no
		// longer runs the evaluator or parses its envelope. The envelope
		// fields remain real evaluator outputs consumed by the post-M
		// surfaces (wrapper, releaser Step 3.3 item 4, CI).
		// N -> R -> M ceremony topology (corrects the stale P -> M model that
		// omitted the readiness-artifact commit R). Each needle is absent from
		// the pre-correction readiness reporter, so a regression that drops the
		// three-commit arc (or re-collapses it to P -> M) fails here before a
		// release can ship with a reporter prompt inconsistent with the
		// tag-time handshake scripts/release-tag.sh already enforces.
		{"manifest ceremony N->R->M arc framing", "N -> R -> M"},
		{"readiness-artifact-only child of N (R topology)", "readiness-artifact-only child of N"},
		{"manifest-only child of R (M topology)", "manifest-only child of R"},
		{"manifest pins to R not N", "NOT to N"},
		{"N binding at HEAD^^ (absent in stale P->M model)", "HEAD^^"},
		// G7 remedy class-1 parent-naming (closes the regression window the 5
		// ceremony-subsection needles above do NOT cover): the rejection-remedy
		// prose must reframe the manifest's parent as R, the readiness-artifact
		// commit at HEAD^ — NOT the stale "immediate child of the release-prep
		// HEAD" (P -> M) framing the ceremony subsection already corrected. The
		// needle is unique to the remedy section (the ceremony subsection says
		// "pins to R (`HEAD^`, M's parent) — NOT to N", a different surface), so
		// a revert that re-introduces the stale remedy phrasing fails here even
		// though the ceremony subsection stays correct.
		{"remedy section manifest pins to R not N", "the manifest pins to R, NOT N"},
	}
	for _, c := range checks {
		if !strings.Contains(got, c.needle) {
			t.Errorf("%s: missing %s — %q (manifest-authority framing drifted out of the readiness agent)", label, c.name, c.needle)
		}
	}
}

// TestHarnessDogfood_ReleaseReadinessCarriesReadinessArtifactCapability is the
// deterministic content contract for the release-readiness-pass artifact
// capability (Phase B of the release-boundary enforcement). The readiness agent
// gains a scoped edit-write exception for exactly
// .vh-agent-harness/release-readiness-pass.json — the model-gate verdict
// artifact the release-tag wrapper checks at tag time. This test pins:
//
//  1. CONTENT: the artifact-writing capability section, the relaxed INVARIANT #1
//     ("ONE scoped exception"), the exclusive-path language, and the schema
//     tokens are present in BOTH the AUTHORITATIVE overlay source AND its 1:1
//     RENDERED MIRROR.
//  2. PERMISSION BOUNDARY: the rendered opencode.jsonc carries the editOverride
//     for the readiness agent AND does NOT carry it for the releaser (the
//     releaser cannot author the artifact it is checked against).
//
// If the artifact capability drifts out of either surface, OR the permission
// boundary breaks (releaser gains write access, or readiness loses it), this
// test fails before a release can ship with a forged model-gate verdict.
func TestHarnessDogfood_ReleaseReadinessCarriesReadinessArtifactCapability(t *testing.T) {
	root := findModuleRoot(t)

	// --- 1. CONTENT: source + mirror carry the capability tokens ---
	relPaths := []string{
		filepath.Join(".vh-agent-harness", "overlays", "harness-dogfood", "agents", "harness-release-readiness.md"),
		filepath.Join(".opencode", "agents", "harness-release-readiness.md"),
	}
	for _, rel := range relPaths {
		body, err := os.ReadFile(filepath.Join(root, rel))
		if err != nil {
			t.Fatalf("read readiness agent %s: %v", rel, err)
		}
		t.Run(rel, func(t *testing.T) {
			assertReadinessArtifactCapabilityContent(t, rel, string(body))
		})
	}

	// --- 2. PERMISSION BOUNDARY: opencode.jsonc edit blocks ---
	// The edit field renders in TWO forms across agents: flat string
	// ("allow") for agents with blanket edit, or object form
	// ({"*":"deny","path":"allow","tmp/**":"allow"}) for agents with
	// scoped edit. Use json.RawMessage so we can type-assert per agent.
	cfg, err := os.ReadFile(filepath.Join(root, "opencode.jsonc"))
	if err != nil {
		t.Fatalf("read opencode.jsonc: %v", err)
	}
	var doc struct {
		Agent map[string]struct {
			Permission struct {
				Edit json.RawMessage `json:"edit"`
			} `json:"permission"`
		} `json:"agent"`
	}
	if err := json.Unmarshal(cfg, &doc); err != nil {
		t.Fatalf("unmarshal opencode.jsonc: %v\n--- cfg ---\n%s", err, cfg)
	}

	// Readiness agent MUST have the editOverride for the artifact path.
	// Its edit block MUST be object form with the scoped allow.
	readiness, ok := doc.Agent["harness-release-readiness"]
	if !ok {
		t.Fatalf("harness-release-readiness must be registered in opencode.jsonc")
	}
	const artifactPath = ".vh-agent-harness/release-readiness-pass.json"
	var readinessEdit map[string]string
	if err := json.Unmarshal(readiness.Permission.Edit, &readinessEdit); err != nil {
		t.Fatalf("harness-release-readiness edit must be object form {\"*\":\"deny\",...}; got raw=%s err=%v",
			readiness.Permission.Edit, err)
	}
	overrideVal, hasOverride := readinessEdit[artifactPath]
	if !hasOverride {
		t.Errorf("harness-release-readiness permission.edit MUST carry the exclusive override for %s; got edit=%v",
			artifactPath, readinessEdit)
	}
	if hasOverride && overrideVal != "allow" {
		t.Errorf("harness-release-readiness override must be \"allow\"; got %q for %s", overrideVal, artifactPath)
	}
	// The broad deny must be present too (object-form edit with deny-* first).
	if d := readinessEdit["*"]; d != "deny" {
		t.Errorf("harness-release-readiness permission.edit[\"*\"] must be \"deny\" (broad deny with scoped override); got %q", d)
	}

	// Releaser MUST NOT have the editOverride for the artifact path.
	// The releaser's edit may be absent (falls to top-level default),
	// flat string ("allow"/"deny"), or object form — in ALL cases the
	// artifact path string must NOT appear in its edit block.
	releaser, ok := doc.Agent["releaser"]
	if !ok {
		t.Fatalf("releaser must be registered in opencode.jsonc")
	}
	// Scan the raw edit bytes for the artifact path as a JSON key. The
	// path quoted as ".vh-agent-harness/release-readiness-pass.json" would
	// only appear if the releaser had the override — which it must not.
	if bytes.Contains(releaser.Permission.Edit, []byte(`".vh-agent-harness/release-readiness-pass.json"`)) {
		t.Errorf("releaser permission.edit MUST NOT carry %s (exclusive to harness-release-readiness); got edit=%s",
			artifactPath, releaser.Permission.Edit)
	}
}

// assertReadinessArtifactCapabilityContent asserts the distinctive
// release-readiness-pass artifact tokens are present in one readiness agent
// body. Each needle is new content the pre-artifact readiness agent did NOT
// carry, so a regression that drops the artifact capability (or weakens the
// exclusive-path guarantee) fails here.
func assertReadinessArtifactCapabilityContent(t *testing.T, label, got string) {
	t.Helper()
	checks := []struct{ name, needle string }{
		{"artifact section header", "## RELEASE-READINESS-PASS ARTIFACT"},
		{"artifact path", ".vh-agent-harness/release-readiness-pass.json"},
		{"schema_version field", "schema_version"},
		{"model_gates field", "model_gates"},
		{"G1_coverage gate key", "G1_coverage"},
		{"G2_significance gate key", "G2_significance"},
		{"G3_docs gate key", "G3_docs"},
		{"G4_visibility gate key", "G4_visibility"},
		{"G5_curated_note gate key", "G5_curated_note"},
		{"relaxed invariant (ONE scoped exception)", "ONE scoped exception"},
		{"exclusive path language", "EXCLUSIVE to this agent"},
		{"releaser cannot write language", "releaser"},
		{"closed enum ready", "ready"},
		{"closed enum blocked", "blocked"},
		{"closed enum skipped", "skipped"},
		{"commit_sha field", "commit_sha"},
		{"fail-closed language", "fail-closed"},
	}
	for _, c := range checks {
		if !strings.Contains(got, c.needle) {
			t.Errorf("%s: missing %s — %q (readiness-artifact capability drifted out of the readiness agent)", label, c.name, c.needle)
		}
	}
}

// TestHarnessDogfood_UniformBackstopLiveSurfaces is the two-surface LIVENESS
// pin for the uniform dead-man steps backstop (2026-10 operator decision:
// core ships steps: 10000 on every capped agent; the pack's old
// researcher→50 pin, 64d4d53, is superseded and REMOVED).
// TestSeamRender_UniformStepsBackstop (capability_render_test.go) proves
// CONFIG PROPAGATION in a hermetic temp root; this test pins the contract on
// BOTH real committed surfaces so a silent revert fails CI even if the seam
// path itself stays green:
//
//  1. the REAL pack file
//     .vh-agent-harness/overlays/harness-dogfood/opencode-append.jsonc (the
//     authoritative overlay source — NOT the fixture mirror above) must parse
//     (JSONC-aware) to agent.researcher.steps == ABSENT — a re-added
//     researcher pin (which would shadow the core backstop) fails here;
//  2. the LIVE rendered opencode.jsonc at the repo root (the surface the
//     running opencode session actually consumes) must carry the full uniform
//     contract — researcher at the core 10000 backstop and every other agent
//     matching coreTemplateSteps, uncapped agents key-absent — reusing
//     assertCoreStepsContract makes the no-silent-widening clause fall out
//     for free.
//
// It also closes the old mirror-fidelity advisory (F4): the parsed agent
// block of the fixture constant harnessDogfoodAppendJSONC must be
// reflect.DeepEqual to the real pack's parsed agent block, so the hermetic
// seam tests can never silently diverge from the real pack they mirror.
//
// Path/skip behavior: this follows the G6/G7 both-surface precedent in this
// file — findModuleRoot locates the repo root deterministically (go.mod is
// committed) and a moved/missing surface FAILS the test loudly rather than
// skipping. A liveness tripwire that skips when files move would catch
// nothing. HONEST scope: this pins CONFIG LIVENESS only, never session
// outcomes.
func TestHarnessDogfood_UniformBackstopLiveSurfaces(t *testing.T) {
	root := findModuleRoot(t)

	// --- Surface 1: the REAL pack append (authoritative overlay source) ---
	packRel := filepath.Join(".vh-agent-harness", "overlays", "harness-dogfood", "opencode-append.jsonc")
	packBytes, err := os.ReadFile(filepath.Join(root, packRel))
	if err != nil {
		t.Fatalf("read real harness-dogfood append %s: %v", packRel, err)
	}
	// The real file is JSONC with comments — normalize before unmarshaling.
	var packDoc struct {
		Agent map[string]struct {
			Steps *int `json:"steps"`
		} `json:"agent"`
	}
	if err := json.Unmarshal(jsonc.Normalize(packBytes), &packDoc); err != nil {
		t.Fatalf("unmarshal real pack append %s (after JSONC normalize): %v\n--- pack ---\n%s", packRel, err, packBytes)
	}
	if got := packDoc.Agent["researcher"].Steps; got != nil {
		t.Errorf("real pack append %s: agent.researcher.steps = %s, want ABSENT (the researcher pin is superseded by the 2026-10 uniform backstop; a re-added key shadows the core value and fails here)", packRel, stepsValue(got))
	}

	// --- Surface 2: the LIVE rendered opencode.jsonc (repo root) ---
	liveSteps := parseRenderedAgentSteps(t, root)
	// Explicit inheritance pin (also covered by assertCoreStepsContract via
	// coreTemplateSteps): the live value must be sourced from core, not from
	// a leftover pack pin or a stale pre-backstop render.
	if got := liveSteps["researcher"]; got == nil || *got != 10000 {
		t.Errorf("live rendered opencode.jsonc: agent.researcher.steps = %s, want 10000 (the uniform core backstop must reach the live config; a stale render or silent revert fails here)", stepsValue(got))
	}
	// Cheap no-silent-widening clause: every capped agent keeps its
	// core-template value and every uncapped agent's steps key stays absent
	// in the live config too, not just in the hermetic seam render.
	assertCoreStepsContract(t, liveSteps, "live")

	// --- Mirror fidelity (old advisory F4): fixture ≡ real pack, parsed ---
	fixtureDoc, err := jsonc.Parse([]byte(harnessDogfoodAppendJSONC))
	if err != nil {
		t.Fatalf("parse harnessDogfoodAppendJSONC fixture: %v", err)
	}
	realDoc, err := jsonc.Parse(packBytes)
	if err != nil {
		t.Fatalf("parse real pack append %s: %v", packRel, err)
	}
	if !reflect.DeepEqual(fixtureDoc["agent"], realDoc["agent"]) {
		t.Errorf("fixture harnessDogfoodAppendJSONC agent block must be parsed-equal to the real pack's agent block (mirror fidelity); the hermetic seam tests pin a fixture that drifted from %s", packRel)
	}
}

// TestHarnessDogfood_ReleaseReadinessCarriesG0JSSuiteAndReceiptHonesty is the
// deterministic content contract for the ceremony-truth correction to the
// readiness prompt. Every G0 enumeration used to describe the gate as four
// commands with no JavaScript suite, and the G7 remediation section promised
// exactly TWO failure classes — although the evaluator also exits 64 on a
// usage error. Pinned in BOTH the AUTHORITATIVE overlay source AND its 1:1
// RENDERED MIRROR. A regression that drops the JS leg or its Node floor from
// any G0 enumeration, drops the receipt-honesty paragraph (which forbids
// inferring a hosted CI pass without its receipt), or collapses the G7
// failure classes back to two fails here.
//
// HONEST scope: a STRUCTURAL content guard. It proves prompt text and render
// fidelity, never a hosted CI run, a real release-wrapper G0 JS run, or a live
// ceremony.
func TestHarnessDogfood_ReleaseReadinessCarriesG0JSSuiteAndReceiptHonesty(t *testing.T) {
	root := findModuleRoot(t)
	relPaths := []string{
		filepath.Join(".vh-agent-harness", "overlays", "harness-dogfood", "agents", "harness-release-readiness.md"),
		filepath.Join(".opencode", "agents", "harness-release-readiness.md"),
	}
	for _, rel := range relPaths {
		body, err := os.ReadFile(filepath.Join(root, rel))
		if err != nil {
			t.Fatalf("read readiness agent %s: %v", rel, err)
		}
		t.Run(rel, func(t *testing.T) {
			assertG0JSSuiteAndReceiptHonestyContent(t, rel, string(body))
		})
	}
}

// assertG0JSSuiteAndReceiptHonestyContent pins the corrected G0 and G7 wording
// with its expected multiplicity, and keeps the pre-correction wording out.
// Needles are matched against whitespace-squashed text so they do not depend on
// where the source hard-wraps a line.
func assertG0JSSuiteAndReceiptHonestyContent(t *testing.T, label, got string) {
	t.Helper()
	flat := squash(got)

	// The fixed G0 paragraph appears verbatim at BOTH prose enumerations: the
	// EVIDENCE COMMANDS bullet and the CHECKLIST "### G0" opening.
	assertNeedleCount(t, label, flat, "G0 evidence paragraph names the JS suite, Node floor and retained receipts",
		"G0 evidence must cover `go test ./...`, `go vet ./...`, `go build ./...`, `gofmt -l .` with empty output, and `make test-js`, bound to the assessed revision/tree. The JS suite requires Node 22.7 or later, with `make` and `node` available. This reporter does not execute the gate; it consumes retained receipts from an exec-capable surface. Red or missing required evidence prevents a ready assessment.", 2)
	assertNeedleCount(t, label, flat, "checklist step 2 enumerates the five-command gate",
		"RAN the gate (`go test ./...`, `go vet ./...`, `go build ./...`, `gofmt -l .` with empty output, and `make test-js`) and it returned green at that HEAD", 1)
	assertNeedleCount(t, label, flat, "delegated owner for G0 names the JS suite",
		"run the green gate (test/vet/build/gofmt + `make test-js`) and record green evidence at the assessed HEAD", 1)
	assertNeedleCount(t, label, flat, "receipt-honesty paragraph",
		"Local checks and structural CI assertions do not establish a hosted CI run or a real release-wrapper G0 JS run. Those outcomes were not observed in the adopter-findings report. The first real ceremony must retain its actual G0 JS outcome. Do not infer a hosted CI pass without its receipt.", 1)
	assertNeedleCount(t, label, flat, "G7 remediation promises three failure classes",
		"there are exactly THREE distinct failure classes", 1)
	assertNeedleCount(t, label, flat, "G7 remediation item 3 is the usage-error class (exit 64, wrapper label, no classification)",
		"(exit 64, no `classification` — the wrapper labels it `usage-error`): the evaluator validated its arguments first and evaluated nothing; the diagnostic is on stderr. Remedy: correct the invocation — changing a disposition or applying an override does not cure usage-error.", 1)

	// Negative contract: the pre-correction gate wording must stay out. The
	// "green Go" stem covers both variants this prompt carried — "green Go
	// gate" and the HANDOFF RULE's "green Go tree".
	assertNeedleAbsent(t, label, flat, "four-command gate label", "four-command")
	assertNeedleAbsent(t, label, flat, "four-command gate enumeration", "go test/vet/build/gofmt")
	assertNeedleAbsent(t, label, flat, "Go-only gate label (gate or tree variant)", "green Go")
	assertNeedleAbsent(t, label, flat, "two-failure-class G7 promise", "exactly TWO distinct failure classes")
}

// TestHarnessDogfood_CLAUDEMustPassNamesJSSuite pins the repo-facing must-pass
// sentence in CLAUDE.md. CLAUDE.md is a project_owned root file: seeded from
// templates/core/CLAUDE.md.template at install and preserved on every update.
// The seed carries no must-pass sentence, so this repo's bullet is
// project-authored text with no source/mirror pair and is pinned directly.
// The sentence used to name only `go test ./...` + `gofmt` + `go vet`; it now
// carries the JS suite and its Node floor. STRUCTURAL content guard only.
func TestHarnessDogfood_CLAUDEMustPassNamesJSSuite(t *testing.T) {
	root := findModuleRoot(t)
	body, err := os.ReadFile(filepath.Join(root, "CLAUDE.md"))
	if err != nil {
		t.Fatalf("read CLAUDE.md: %v", err)
	}
	flat := squash(string(body))
	assertNeedleCount(t, "CLAUDE.md", flat, "must-pass sentence names the JS suite and the Node floor",
		"`go test ./...`, `go vet ./...`, clean `gofmt` output, and `make test-js` must pass before commit. The JS suite requires Node 22.7 or later. This is a documented obligation, not a git hook.", 1)
	assertNeedleAbsent(t, "CLAUDE.md", flat, "Go-only must-pass sentence", "`go test ./...` + `gofmt` + `go vet` must pass before commit")
}
