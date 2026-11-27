package resolver

import (
	"testing"

	corpus "github.com/vhqtvn/vh-agent-harness"
	"github.com/vhqtvn/vh-agent-harness/internal/ownership"
)

func TestCoreCatalog_ValidatesClean(t *testing.T) {
	c := CoreCatalog()
	if errs := c.Validate(); len(errs) != 0 {
		t.Fatalf("core catalog seed should validate clean, got: %+v", errs)
	}
}

func TestCoreCatalog_SeedCapabilities(t *testing.T) {
	c := CoreCatalog()
	got := c.IDs()
	want := []string{ // sorted
		"core/debate", "core/gated-commit", "core/media-perception",
		"core/review-roster", "core/review-session-model-fallback", "core/worker-read-only",
	}
	if len(got) != len(want) {
		t.Fatalf("IDs: expected %d (%v), got %d (%v)", len(want), want, len(got), got)
	}
	for i, id := range want {
		if got[i] != id {
			t.Fatalf("IDs[%d]: expected %q, got %q (want=%v, got=%v)", i, id, got[i], want, got)
		}
	}
	for _, id := range want {
		if _, ok := c.Get(id); !ok {
			t.Fatalf("Get(%q): expected ok", id)
		}
	}
	if _, ok := c.Get("core/nonexistent"); ok {
		t.Fatalf("Get(unknown): expected not ok")
	}
}

func TestCoreCatalog_GatedCommitProvides(t *testing.T) {
	c := CoreCatalog()
	m, ok := c.Get("core/gated-commit")
	if !ok {
		t.Fatalf("missing core/gated-commit")
	}
	// Every agent the audit assigns to gated-commit is owned by it.
	for _, agent := range []string{
		"commit-message", "commit-reviewer",
		"commit-reviewer-a", "commit-reviewer-b", "commit-reviewer-c", "commit-reviewer-d", "commit-reviewer-e",
		"committer",
	} {
		owner, owned := c.CapabilityForAgent(agent)
		if !owned {
			t.Fatalf("agent %q should be owned by core/gated-commit, not owned at all", agent)
		}
		if owner != "core/gated-commit" {
			t.Fatalf("agent %q owner: expected core/gated-commit, got %q", agent, owner)
		}
	}
	// Gated-commit is self-contained: no capability-level hard deps.
	if len(m.HardDeps) != 0 {
		t.Fatalf("core/gated-commit should have no capability-level hard_deps, got %v", m.HardDeps)
	}
}

func TestCoreCatalog_DebateProvides(t *testing.T) {
	c := CoreCatalog()
	for _, agent := range []string{"debate", "debate-proposer", "debate-critic", "debate-synth", "solution-brief"} {
		owner, owned := c.CapabilityForAgent(agent)
		if !owned || owner != "core/debate" {
			t.Fatalf("agent %q should be owned by core/debate (got owner=%q owned=%v)", agent, owner, owned)
		}
	}
	m, ok := c.Get("core/debate")
	if !ok {
		t.Fatalf("missing core/debate")
	}
	if len(m.HardDeps) != 0 {
		t.Fatalf("core/debate should have no capability-level hard_deps, got %v", m.HardDeps)
	}
}

func TestCoreCatalog_MediaPerceptionProvides(t *testing.T) {
	c := CoreCatalog()
	// core/media-perception owns a single read-only perception specialist.
	for _, agent := range []string{"media-perception"} {
		owner, owned := c.CapabilityForAgent(agent)
		if !owned || owner != "core/media-perception" {
			t.Fatalf("agent %q should be owned by core/media-perception (got owner=%q owned=%v)", agent, owner, owned)
		}
	}
	m, ok := c.Get("core/media-perception")
	if !ok {
		t.Fatalf("missing core/media-perception")
	}
	if len(m.HardDeps) != 0 {
		t.Fatalf("core/media-perception should have no capability-level hard_deps, got %v", m.HardDeps)
	}
	// Opt-in: media-perception must NOT be a baseline agent (it is a
	// capability-provided agent, not a universal one).
	for _, b := range c.BaselineAgents() {
		if b == "media-perception" {
			t.Fatalf("media-perception must not be a baseline agent; baseline=%v", c.BaselineAgents())
		}
	}
}

func TestCoreCatalog_MediaPerceptionCoreOutputs(t *testing.T) {
	// core/media-perception is the first capability to declare CoreOutputs.
	// The two core-corpus files it owns must match the actual templates/core
	// paths (LIVE / suffix-stripped form), and the declaration must validate
	// clean (forward-slash relative, no traversal, no duplicates).
	c := CoreCatalog()
	m, ok := c.Get("core/media-perception")
	if !ok {
		t.Fatalf("missing core/media-perception")
	}
	want := []string{
		".opencode/agents/media-perception.md",
		".opencode/skills/media-perception/SKILL.md",
	}
	if len(m.CoreOutputs) != len(want) {
		t.Fatalf("CoreOutputs length: got %d, want %d (%v)", len(m.CoreOutputs), len(want), m.CoreOutputs)
	}
	for i, p := range want {
		if m.CoreOutputs[i] != p {
			t.Errorf("CoreOutputs[%d]: got %q, want %q", i, m.CoreOutputs[i], p)
		}
	}
	if errs := m.Validate(); len(errs) != 0 {
		t.Fatalf("media-perception CoreOutputs should validate clean, got: %+v", errs)
	}
}

func TestCoreCatalog_OtherCapabilitiesHaveNoCoreOutputs(t *testing.T) {
	// Only the opt-in leaf capabilities (core/media-perception,
	// core/worker-read-only) declare CoreOutputs. core/gated-commit and
	// core/debate retain their current unconditional behavior (empty
	// CoreOutputs = not gated by selection).
	c := CoreCatalog()
	for _, id := range []string{"core/gated-commit", "core/debate"} {
		m, ok := c.Get(id)
		if !ok {
			t.Fatalf("missing %s", id)
		}
		if len(m.CoreOutputs) != 0 {
			t.Errorf("%s should have empty CoreOutputs (retains unconditional behavior), got %v", id, m.CoreOutputs)
		}
	}
}

// TestCoreCatalog_CoreOutputsNeverPlatformArmed is the general armed ∩
// CoreOutputs = ∅ disjointness tripwire
// (task-2026-09-29t04-05-00-pin-armed-coreoutputs-disjointness-tripwire; guard
// from the armed-schema INTENDED verdict, researches/decisions/
// 2026-09-29-armed-schema-all-known-defaults-verdict.md). CoreOutputs gate
// rendering by capability SELECTION: when a capability is unselected its
// CoreOutputs are skipped, and a prior on-disk file is left as inactive
// residue. A platform_armed path inside CoreOutputs would therefore be SKIPPED
// on deselection while the armed-schema surface still expects the platform to
// reconcile it — a permanently false "will be re-seeded" WARN and an armed
// file silently stranded as residue. The per-capability tests above pin
// today's declarations; this GENERAL invariant iterates every catalog entry so
// a future capability declaring an armed CoreOutput trips here even though no
// per-capability test exists for it yet. Today it holds trivially (the armed
// set is the two profile/policy files; CoreOutputs exist only on
// core/media-perception and core/worker-read-only).
func TestCoreCatalog_CoreOutputsNeverPlatformArmed(t *testing.T) {
	defs, err := corpus.CoreOwnershipDefaults()
	if err != nil {
		t.Fatalf("CoreOwnershipDefaults: %v", err)
	}
	armed := map[string]bool{}
	for p, rule := range defs {
		if rule.Class == ownership.ClassPlatformArmed {
			armed[p] = true
		}
	}
	if len(armed) == 0 {
		t.Fatalf("armed set unexpectedly empty — CoreOwnershipDefaults found no platform_armed paths; the tripwire cannot assert disjointness against an empty set (re-derive the walk)")
	}
	c := CoreCatalog()
	for _, id := range c.IDs() {
		m, ok := c.Get(id)
		if !ok {
			t.Fatalf("Get(%q): expected ok (id came from IDs())", id)
		}
		for _, p := range m.CoreOutputs {
			if armed[p] {
				t.Errorf("capability %q declares platform_armed path %q in CoreOutputs — deselection would skip an armed file (permanently false re-seed WARN, armed residue stranded); armed ∩ CoreOutputs must stay empty", id, p)
			}
		}
	}
}

func TestCoreCatalog_WorkerReadOnlyProvides(t *testing.T) {
	c := CoreCatalog()
	// core/worker-read-only owns a single prompt-scoped read-only worker leaf.
	for _, agent := range []string{"worker-read-only"} {
		owner, owned := c.CapabilityForAgent(agent)
		if !owned || owner != "core/worker-read-only" {
			t.Fatalf("agent %q should be owned by core/worker-read-only (got owner=%q owned=%v)", agent, owner, owned)
		}
	}
	m, ok := c.Get("core/worker-read-only")
	if !ok {
		t.Fatalf("missing core/worker-read-only")
	}
	if len(m.HardDeps) != 0 {
		t.Fatalf("core/worker-read-only should have no capability-level hard_deps, got %v", m.HardDeps)
	}
	// Opt-in: worker-read-only must NOT be a baseline agent (it is a
	// capability-provided agent, not a universal one).
	for _, b := range c.BaselineAgents() {
		if b == "worker-read-only" {
			t.Fatalf("worker-read-only must not be a baseline agent; baseline=%v", c.BaselineAgents())
		}
	}
}

func TestCoreCatalog_WorkerReadOnlyCoreOutputs(t *testing.T) {
	// core/worker-read-only declares CoreOutputs for the single core-corpus
	// file it owns (the agent definition), gated by selection. The path must
	// match the actual templates/core path (LIVE / suffix-stripped form) and
	// validate clean.
	c := CoreCatalog()
	m, ok := c.Get("core/worker-read-only")
	if !ok {
		t.Fatalf("missing core/worker-read-only")
	}
	want := []string{
		".opencode/agents/worker-read-only.md",
	}
	if len(m.CoreOutputs) != len(want) {
		t.Fatalf("CoreOutputs length: got %d, want %d (%v)", len(m.CoreOutputs), len(want), m.CoreOutputs)
	}
	for i, p := range want {
		if m.CoreOutputs[i] != p {
			t.Errorf("CoreOutputs[%d]: got %q, want %q", i, m.CoreOutputs[i], p)
		}
	}
	if errs := m.Validate(); len(errs) != 0 {
		t.Fatalf("worker-read-only CoreOutputs should validate clean, got: %+v", errs)
	}
}

func TestCoreCatalog_ReviewRoster(t *testing.T) {
	c := CoreCatalog()
	m, ok := c.Get(CapabilityReviewRoster)
	if !ok {
		t.Fatalf("missing %s", CapabilityReviewRoster)
	}
	// The compiler registers no catalog agent: declared seats are
	// project-named and injected at compile time.
	if len(m.Provides) != 0 {
		t.Fatalf("core/review-roster must provide no agent, got %v", m.Provides)
	}
	if len(m.HardDeps) != 1 || m.HardDeps[0] != "core/gated-commit" {
		t.Fatalf("core/review-roster must hard-depend on core/gated-commit only, got %v", m.HardDeps)
	}
	if len(m.CoreOutputs) != 1 || m.CoreOutputs[0] != RosterArtifactRelPath {
		t.Fatalf("core/review-roster CoreOutputs = %v, want [%s]", m.CoreOutputs, RosterArtifactRelPath)
	}
	if errs := m.Validate(); len(errs) != 0 {
		t.Fatalf("core/review-roster should validate clean, got: %+v", errs)
	}
	// Selecting the compiler pulls in gated-commit through the hard dep.
	set, err := Resolve([]CapabilityID{CapabilityReviewRoster}, c)
	if err != nil {
		t.Fatalf("Resolve: %v", err)
	}
	if !set.Has("core/gated-commit") || set.Has(CapabilityReviewSessionModelFallback) {
		t.Fatalf("closure: %v (optional fallback must stay graceful-absent)", set.All())
	}
	if !containsString(set.Agents(), "commit-reviewer-a") || containsString(set.Agents(), "commit-reviewer-sec-audit") {
		t.Fatalf("agents: %v", set.Agents())
	}
}

func TestCoreCatalog_ReviewSessionModelFallback(t *testing.T) {
	c := CoreCatalog()
	m, ok := c.Get(CapabilityReviewSessionModelFallback)
	if !ok {
		t.Fatalf("missing %s", CapabilityReviewSessionModelFallback)
	}
	if len(m.Provides) != 0 || len(m.CoreOutputs) != 0 {
		t.Fatalf("the fallback must provide no agent and own no file, got %v / %v", m.Provides, m.CoreOutputs)
	}
	if len(m.HardDeps) != 1 || m.HardDeps[0] != "core/gated-commit" {
		t.Fatalf("core/review-session-model-fallback HardDeps = %v", m.HardDeps)
	}
	// Independently activatable: selecting it does not adopt the compiler.
	set, err := Resolve([]CapabilityID{CapabilityReviewSessionModelFallback}, c)
	if err != nil {
		t.Fatalf("Resolve: %v", err)
	}
	if set.Has(CapabilityReviewRoster) {
		t.Fatalf("the fallback must not pull in the roster compiler: %v", set.All())
	}
}

func TestCoreCatalog_BaselineEightAgents(t *testing.T) {
	c := CoreCatalog()
	baseline := c.BaselineAgents()
	if len(baseline) != 8 {
		t.Fatalf("baseline: expected 8 universal agents, got %d (%v)", len(baseline), baseline)
	}
	for _, agent := range []string{
		"coordination", "build", "project-coordinator", "researcher",
		"repo-explorer", "planner", "docs-steward", "ship-review",
	} {
		if !c.HasAgent(agent) {
			t.Fatalf("baseline agent %q should be known via HasAgent", agent)
		}
		// Baseline agents are NOT owned by any capability.
		if _, owned := c.CapabilityForAgent(agent); owned {
			t.Fatalf("baseline agent %q must not be a capability-provided agent", agent)
		}
	}
	// BaselineAgents returns a copy: mutating it must not affect the catalog.
	baseline[0] = "MUTATED"
	again := c.BaselineAgents()
	if again[0] == "MUTATED" {
		t.Fatalf("BaselineAgents must return a defensive copy")
	}
}

func TestCoreCatalog_ProvidedAndBaselineDisjoint(t *testing.T) {
	c := CoreCatalog()
	for _, agent := range c.BaselineAgents() {
		if owner, ok := c.CapabilityForAgent(agent); ok {
			t.Fatalf("baseline agent %q is also provided by %q (seed violates disjointness)", agent, owner)
		}
	}
}

func TestCatalog_DuplicateIDRejected(t *testing.T) {
	c := newCatalog(nil,
		CapabilityManifest{ID: "core/x", Provides: []string{"a"}},
		CapabilityManifest{ID: "core/x", Provides: []string{"b"}},
	)
	errs := c.Validate()
	if !errContains(t, errs, `duplicate capability id "core/x"`) {
		t.Fatalf("expected duplicate-id error, got: %+v", errs)
	}
}

func TestCatalog_DuplicateProvidesAcrossCapabilitiesRejected(t *testing.T) {
	c := newCatalog(nil,
		CapabilityManifest{ID: "core/x", Provides: []string{"shared-agent"}},
		CapabilityManifest{ID: "core/y", Provides: []string{"shared-agent"}},
	)
	errs := c.Validate()
	if !errContains(t, errs, `agent "shared-agent" provided by both`) {
		t.Fatalf("expected duplicate-provides error, got: %+v", errs)
	}
}

func TestCatalog_UnknownHardDepRejected(t *testing.T) {
	c := newCatalog(nil,
		CapabilityManifest{
			ID:       "core/x",
			Provides: []string{"a"},
			// References a capability that does not exist in this catalog.
			HardDeps: []string{"core/ghost"},
		},
	)
	errs := c.Validate()
	if !errContains(t, errs, `unknown hard_dep "core/ghost"`) {
		t.Fatalf("expected unknown-hard-dep error, got: %+v", errs)
	}
}

func TestCatalog_KnownHardDepAccepted(t *testing.T) {
	c := newCatalog(nil,
		CapabilityManifest{ID: "core/base", Provides: []string{"base-agent"}},
		CapabilityManifest{
			ID:       "core/dependent",
			Provides: []string{"dep-agent"},
			HardDeps: []string{"core/base"},
		},
	)
	if errs := c.Validate(); len(errs) != 0 {
		t.Fatalf("known hard dep should validate clean, got: %+v", errs)
	}
}

func TestCatalog_UnknownOptionalDepTolerated(t *testing.T) {
	c := newCatalog(nil,
		CapabilityManifest{
			ID:       "core/x",
			Provides: []string{"a"},
			// Optional dep referencing a capability not in the catalog must NOT
			// be a validation error (forward/overlay reference).
			OptionalDeps: []string{"core/overlay-only-cap"},
		},
	)
	if errs := c.Validate(); len(errs) != 0 {
		t.Fatalf("unknown optional dep must be tolerated, got: %+v", errs)
	}
}

func TestCatalog_BaselineProvidesCollisionRejected(t *testing.T) {
	c := newCatalog(
		[]string{"colliding-agent"},
		CapabilityManifest{ID: "core/x", Provides: []string{"colliding-agent"}},
	)
	errs := c.Validate()
	if !errContains(t, errs, `"colliding-agent" is also provided by capability`) {
		t.Fatalf("expected baseline/provides collision error, got: %+v", errs)
	}
}

func TestCatalog_BaselineDedup(t *testing.T) {
	c := newCatalog([]string{"coordination", "coordination"})
	if errs := c.Validate(); !errContains(t, errs, `duplicate agent "coordination"`) {
		t.Fatalf("expected baseline duplicate error, got: %+v", errs)
	}
}

func TestCatalog_LookupAccessors(t *testing.T) {
	c := CoreCatalog()
	// by id
	if m, ok := c.Get("core/gated-commit"); !ok || m.ID != "core/gated-commit" {
		t.Fatalf("Get(core/gated-commit) unexpected: %+v ok=%v", m, ok)
	}
	// by provided agent name
	if id, ok := c.CapabilityForAgent("committer"); !ok || id != "core/gated-commit" {
		t.Fatalf("CapabilityForAgent(committer): expected core/gated-commit, got %q ok=%v", id, ok)
	}
	// baseline agent is known but not "provided"
	if c.HasAgent("build") != true {
		t.Fatalf("HasAgent(build): expected true")
	}
	if _, ok := c.CapabilityForAgent("build"); ok {
		t.Fatalf("CapabilityForAgent(build): baseline agent must not be 'provided'")
	}
	// truly unknown agent
	if c.HasAgent("no-such-agent") {
		t.Fatalf("HasAgent(unknown): expected false")
	}
}
