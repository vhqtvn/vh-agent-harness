package cli

// Seam-level opt-in tests of the reviewer-roster compiler (Handoff H1b): the
// compiled artifact, the dynamic agent registration, the model-binding rules,
// the activation modes, and the fail-closed diagnostics. All fixtures are
// scratch roots (see roster_seam_test.go for the helpers).

import (
	"bytes"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	corpus "github.com/vhqtvn/vh-agent-harness"
	"github.com/vhqtvn/vh-agent-harness/internal/jsonc"
	"github.com/vhqtvn/vh-agent-harness/internal/resolver"
)

// agentBlock is the test projection of one rendered agent block.
type agentBlock struct {
	Description string          `json:"description"`
	Mode        string          `json:"mode"`
	Hidden      bool            `json:"hidden"`
	Prompt      string          `json:"prompt"`
	Model       json.RawMessage `json:"model"`
	Permission  struct {
		Bash map[string]string `json:"bash"`
		Task map[string]string `json:"task"`
		Edit json.RawMessage   `json:"edit"`
	} `json:"permission"`
}

func readAgentBlocks(t *testing.T, root string) map[string]agentBlock {
	t.Helper()
	raw, err := os.ReadFile(filepath.Join(root, "opencode.jsonc"))
	if err != nil {
		t.Fatalf("read opencode.jsonc: %v", err)
	}
	var doc struct {
		Agent map[string]agentBlock `json:"agent"`
	}
	if err := json.Unmarshal(raw, &doc); err != nil {
		t.Fatalf("unmarshal opencode.jsonc: %v\n%s", err, raw)
	}
	return doc.Agent
}

func mustBlock(t *testing.T, blocks map[string]agentBlock, id string) agentBlock {
	t.Helper()
	b, ok := blocks[id]
	if !ok {
		t.Fatalf("agent %q must render; rendered=%v", id, blocks)
	}
	return b
}

// TestSeamRoster_DeclaredSlotRegistersDynamicAgent is the opt-in proof at the
// seam: a project-named slot becomes a genuine registered agent with the
// shared leaf prompt and a delegate edge, and a shipped seat's role/lens
// change is attributed to the repo layer.
func TestSeamRoster_DeclaredSlotRegistersDynamicAgent(t *testing.T) {
	root := t.TempDir()
	isolateUserRoster(t)
	seamInstallInto(t, root)
	writeRepoRoster(t, root, `{
  "reviewers": {
    "commit-reviewer-b": { "role": "r3_security", "lens": "security" },
    "commit-reviewer-sec-audit": { "alias": "Sec" }
  }
}
`)
	out := adoptRoster(t, root, "", "")

	blocks := readAgentBlocks(t, root)
	leaf := mustBlock(t, blocks, "commit-reviewer-a")
	declared := mustBlock(t, blocks, "commit-reviewer-sec-audit")
	if declared.Prompt != leaf.Prompt || declared.Prompt != sharedLeafPromptRef {
		t.Errorf("declared seat must reference the ONE shared leaf prompt; got %q (leaf %q)", declared.Prompt, leaf.Prompt)
	}
	if declared.Mode != "subagent" || !declared.Hidden {
		t.Errorf("declared seat must be a hidden subagent: %+v", declared)
	}
	if !strings.Contains(declared.Description, "sec-audit") || declared.Description == leaf.Description {
		t.Errorf("declared seat description must vary: %q", declared.Description)
	}
	// The canonical emitter overwrote the scaffold with the shared leaf rule.
	if len(declared.Permission.Bash) == 0 || len(declared.Permission.Bash) != len(leaf.Permission.Bash) {
		t.Errorf("declared seat must carry the canonical leaf bash block: %v", declared.Permission.Bash)
	}
	if declared.Permission.Task["*"] != "deny" || len(declared.Permission.Task) != 1 {
		t.Errorf("declared seat must be a deny-all leaf: %v", declared.Permission.Task)
	}
	if got := string(declared.Model); got != `"{file:./.local/config/agent-model/commit-reviewer-sec-audit}"` {
		t.Errorf("unresolved seat without fallback keeps today's selector form; got %s", got)
	}
	if mustBlock(t, blocks, "commit-reviewer").Permission.Task["commit-reviewer-sec-audit"] != "allow" {
		t.Errorf("commit-reviewer must carry the delegate edge to the declared seat")
	}

	d := readRosterArtifact(t, root)
	seat := rosterSeat(t, d, "commit-reviewer-sec-audit")
	if !seat.Declared || !seat.Active || seat.Tier != "free" || seat.Role != resolver.DefaultRole || seat.Order != resolver.DefaultDeclaredOrder {
		t.Errorf("declared seat: %+v", seat)
	}
	if seat.Sources["alias"] != "repo" || seat.Sources["role"] != resolver.SourceDefault {
		t.Errorf("declared seat sources: %v", seat.Sources)
	}
	b := rosterSeat(t, d, "commit-reviewer-b")
	if b.Role != "r3_security" || b.Sources["role"] != "repo" || b.Lens != "security" {
		t.Errorf("seat b must take its role and lens from the repo layer: %+v", b)
	}
	if d.Roster.ActiveCount != 5 {
		t.Errorf("4 shipped + 1 declared = 5 active; got %d", d.Roster.ActiveCount)
	}
	if !strings.Contains(out, "commit-reviewer-sec-audit (active[default], tier free, declared)") {
		t.Errorf("preview must list the declared seat:\n%s", out)
	}
	if !strings.Contains(out, "commit-reviewer-b (active[shipped], tier free): role=r3_security[repo]") {
		t.Errorf("preview must name the per-key contribution sources:\n%s", out)
	}
}

// TestSeamRoster_CountShorthand proves the count shorthand at the seam.
func TestSeamRoster_CountShorthand(t *testing.T) {
	root := t.TempDir()
	isolateUserRoster(t)
	seamInstallInto(t, root)
	writeRepoRoster(t, root, "{ \"count\": 2 }\n")
	adoptRoster(t, root, "", "")

	d := readRosterArtifact(t, root)
	if d.Roster.ActiveCount != 2 {
		t.Fatalf("count 2: want 2 active; got %d", d.Roster.ActiveCount)
	}
	if len(d.Tiers) == 0 || strings.Join(d.Tiers[0].Leaves, ",") != "commit-reviewer-b,commit-reviewer-c" {
		t.Errorf("count 2: want the free tier to hold b,c in rank order; got %+v", d.Tiers)
	}
	for _, id := range []string{"commit-reviewer-a", "commit-reviewer-d", "commit-reviewer-e"} {
		if s := rosterSeat(t, d, id); s.Active || s.Sources["active"] != resolver.SourceRepo+resolver.SourceCountSuffix {
			t.Errorf("seat %s must be inactive by the count: %+v", id, s)
		}
	}
	for _, id := range []string{"commit-reviewer-b", "commit-reviewer-c"} {
		if s := rosterSeat(t, d, id); !s.Active || s.Sources["active"] != resolver.SourceRepo+resolver.SourceCountSuffix {
			t.Errorf("seat %s must be active by the count: %+v", id, s)
		}
	}
}

// TestSeamRoster_ModelBindings pins the model-binding outcomes of the seam.
//
// In H1 the session-model fallback records INTENT only: selecting
// core/review-session-model-fallback changes no binding, so an unresolved
// seat — shipped or declared — keeps today's
// {file:./.local/config/agent-model/<id>} reference and the live file-based
// preflight keeps refusing the dispatch until a model is configured. The
// proof is byte-level: the same opt-in fixture renders a byte-identical
// opencode.jsonc with and without the fallback, and the two artifacts differ
// only in the session_model_fallback flag. Session-model inheritance is H2.
func TestSeamRoster_ModelBindings(t *testing.T) {
	const (
		fallbackCaps = "  - core/review-session-model-fallback\n"
		decl         = `{ "reviewers": { "commit-reviewer-sec-audit": {} } }` + "\n"
		flag         = `"session_model_fallback": `
	)
	ref := func(id string) string { return `"{file:./` + resolver.LegacySelectorDir + `/` + id + `}"` }
	seats := []string{"commit-reviewer-a", "commit-reviewer-b", "commit-reviewer-c", "commit-reviewer-d", "commit-reviewer-e", "commit-reviewer-sec-audit"}
	previewOf := func(out string) string {
		i := strings.Index(out, "review roster: compiled -> ")
		if i < 0 {
			t.Fatalf("update must print the roster preview:\n%s", out)
		}
		return out[i:]
	}

	// Fallback selected + unresolved: every seat KEEPS its selector reference.
	with := t.TempDir()
	isolateUserRoster(t)
	seamInstallInto(t, with)
	writeRepoRoster(t, with, decl)
	out := adoptRoster(t, with, fallbackCaps, "")
	blocks := readAgentBlocks(t, with)
	for _, id := range seats {
		if got := string(mustBlock(t, blocks, id).Model); got != ref(id) {
			t.Errorf("fallback selected + unresolved: seat %s must keep today's selector binding in H1; got %s", id, got)
		}
	}
	if !readRosterArtifact(t, with).Roster.SessionModelFallback {
		t.Fatalf("the artifact must record that the fallback capability is selected")
	}
	// The retained references are never dangling: update seeds every
	// selector it emitted, the declared seat's included.
	for _, id := range seats {
		if _, err := os.Stat(selectorPath(with, id)); err != nil {
			t.Errorf("update must seed the selector file of seat %s (a dangling {file:...} reference fails the whole config load): %v", id, err)
		}
	}
	// The preview tells the same story: no live effect, binding unchanged.
	preview := previewOf(out)
	for _, want := range []string{
		"session-model fallback: selected (no live effect until H2)",
		"model=unresolved (fallback selected, no live effect until H2: binding unchanged, refused until a model is configured) -> " + strings.Trim(ref("commit-reviewer-a"), `"`),
		"model=unresolved (fallback selected, no live effect until H2: binding unchanged, refused until a model is configured) -> " + strings.Trim(ref("commit-reviewer-sec-audit"), `"`),
	} {
		if !strings.Contains(preview, want) {
			t.Errorf("the preview must contain %q:\n%s", want, preview)
		}
	}
	if strings.Contains(preview, "inherits") {
		t.Errorf("the preview must not claim session-model inheritance in H1:\n%s", preview)
	}

	// Control: without the fallback the same fixture renders the SAME
	// opencode.jsonc bytes; the artifact differs only in the recording flag.
	without := t.TempDir()
	isolateUserRoster(t)
	seamInstallInto(t, without)
	writeRepoRoster(t, without, decl)
	adoptRoster(t, without, "", "")
	cfgWith, err := os.ReadFile(filepath.Join(with, "opencode.jsonc"))
	if err != nil {
		t.Fatalf("read opencode.jsonc (fallback selected): %v", err)
	}
	cfgWithout, err := os.ReadFile(filepath.Join(without, "opencode.jsonc"))
	if err != nil {
		t.Fatalf("read opencode.jsonc (fallback not selected): %v", err)
	}
	if !bytes.Equal(cfgWith, cfgWithout) {
		t.Errorf("selecting the session-model fallback must leave opencode.jsonc byte-identical in H1")
	}
	if readRosterArtifact(t, without).Roster.SessionModelFallback {
		t.Fatalf("control: the artifact must record the fallback as not selected")
	}
	if got := strings.Replace(string(readRosterBytes(t, with)), flag+"true", flag+"false", 1); got != string(readRosterBytes(t, without)) {
		t.Errorf("the session_model_fallback flag must be the ONLY difference between the two artifacts")
	}

	// A non-empty legacy selector resolves that seat: the same {file:...}
	// form, now attributed to the legacy selector in the artifact.
	sel := selectorPath(with, "commit-reviewer-b")
	if err := os.WriteFile(sel, []byte("provider/model\n"), 0o644); err != nil {
		t.Fatalf("write selector: %v", err)
	}
	if _, err := seamUpdateOut(t, with); err != nil {
		t.Fatalf("update after selector: %v", err)
	}
	blocks = readAgentBlocks(t, with)
	if got := string(mustBlock(t, blocks, "commit-reviewer-b").Model); got != ref("commit-reviewer-b") {
		t.Errorf("seat b must bind its non-empty selector; got %s", got)
	}
	if got := string(mustBlock(t, blocks, "commit-reviewer-a").Model); got != ref("commit-reviewer-a") {
		t.Errorf("seat a stays on its (still unresolved) selector reference; got %s", got)
	}
	d := readRosterArtifact(t, with)
	if b := rosterSeat(t, d, "commit-reviewer-b"); b.Model.Binding != "selector" || b.Model.Path != resolver.LegacySelectorDir+"/commit-reviewer-b" || b.Sources["model"] != resolver.SourceLegacySelector {
		t.Errorf("artifact must attribute seat b's model to the legacy selector: %+v", b)
	}
	if a := rosterSeat(t, d, "commit-reviewer-a"); a.Model.Binding != "unresolved" || a.Sources["model"] != resolver.SourceUnresolved {
		t.Errorf("artifact must keep seat a unresolved: %+v", a)
	}
}

// TestSeamRoster_SharedLeafPromptBodiesAreIdentical pins the invariant the
// shared prompt reference rests on: the five shipped leaf prompts differ only
// in their frontmatter description, so a declared seat that references
// commit-reviewer-a.md runs the same prompt body as every shipped seat. If a
// leaf body ever diverged, a declared seat would silently run a different
// review than the shipped seat beside it.
func TestSeamRoster_SharedLeafPromptBodiesAreIdentical(t *testing.T) {
	// Fixture guard: the shared reference must name seat a, the file whose
	// body every other leaf is compared against.
	if sharedLeafPromptRef != "{file:.opencode/agents/commit-reviewer-a.md}" {
		t.Fatalf("fixture guard: the shared prompt reference must name seat a; got %q", sharedLeafPromptRef)
	}
	body := func(id string) string {
		t.Helper()
		raw, err := corpus.CoreFS.ReadFile(corpus.CoreDir + "/.opencode/agents/" + id + ".md")
		if err != nil {
			t.Fatalf("read the shipped leaf prompt %s: %v", id, err)
		}
		const open, fence = "---\n", "\n---\n"
		s := string(raw)
		if !strings.HasPrefix(s, open) {
			t.Fatalf("fixture guard: %s must open with a frontmatter block", id)
		}
		_, rest, found := strings.Cut(strings.TrimPrefix(s, open), fence)
		if !found {
			t.Fatalf("%s: unterminated frontmatter", id)
		}
		return rest
	}
	want := body("commit-reviewer-a")
	if strings.TrimSpace(want) == "" {
		t.Fatalf("fixture guard: the shared leaf prompt must carry a body")
	}
	for _, id := range []string{"commit-reviewer-b", "commit-reviewer-c", "commit-reviewer-d", "commit-reviewer-e"} {
		if got := body(id); got != want {
			t.Errorf("leaf prompt body of %s differs from commit-reviewer-a: a declared seat would not run the same review", id)
		}
	}
}

// TestSeamRoster_UserLayerAndRepoOnly proves the user-level layer is read
// under inherit and ignored under repo-only. The user file lives under a
// scratch XDG_CONFIG_HOME only.
func TestSeamRoster_UserLayerAndRepoOnly(t *testing.T) {
	inherit := t.TempDir()
	xdg := isolateUserRoster(t)
	userDir := filepath.Join(xdg, resolver.UserHarnessConfigDir)
	if err := os.MkdirAll(userDir, 0o755); err != nil {
		t.Fatalf("mkdir user config: %v", err)
	}
	userDecl := `{ "reviewers": { "commit-reviewer-perf-lens": {} } }` + "\n"
	if err := os.WriteFile(filepath.Join(userDir, resolver.UserRosterFileName), []byte(userDecl), 0o644); err != nil {
		t.Fatalf("write user roster: %v", err)
	}

	adoptRoster(t, inherit, "", "")
	if _, ok := readAgentBlocks(t, inherit)["commit-reviewer-perf-lens"]; !ok {
		t.Fatalf("inherit: the user-level slot must register")
	}
	d := readRosterArtifact(t, inherit)
	if !d.Roster.Layers.User.Present || d.Roster.Layers.User.Source != "$XDG_CONFIG_HOME/"+resolver.UserHarnessConfigDir+"/"+resolver.UserRosterFileName {
		t.Errorf("inherit: user layer provenance: %+v", d.Roster.Layers.User)
	}

	repoOnly := t.TempDir()
	adoptRoster(t, repoOnly, "", "review_roster:\n  mode: repo-only\n")
	if _, ok := readAgentBlocks(t, repoOnly)["commit-reviewer-perf-lens"]; ok {
		t.Fatalf("repo-only: the user-level slot must be ignored")
	}
	d = readRosterArtifact(t, repoOnly)
	if d.Roster.Mode != "repo-only" || d.Roster.Layers.User.Present {
		t.Errorf("repo-only: mode %q, user layer %+v", d.Roster.Mode, d.Roster.Layers.User)
	}
}

// TestSeamRoster_FailsClosed pins the hard errors: an invalid declaration and
// the two mode/capability contradictions abort the render before any write.
func TestSeamRoster_FailsClosed(t *testing.T) {
	cases := []struct {
		name, caps, block, decl, want string
	}{
		{"null is not a reset", "  - core/review-roster\n", "", `{ "reviewers": { "commit-reviewer-a": { "role": null } } }`, resolver.RepoRosterDeclRelPath},
		{"unknown key", "  - core/review-roster\n", "", `{ "reviewers": { "commit-reviewer-a": { "colour": "red" } } }`, "colour"},
		{"count with a declared slot", "  - core/review-roster\n", "", `{ "count": 3, "reviewers": { "commit-reviewer-x": {} } }`, "count"},
		{"mode disabled but selected", "  - core/review-roster\n", "review_roster:\n  mode: disabled\n", "", "`disabled`"},
		{"mode inherit but unselected", "  - core/debate\n", "review_roster:\n  mode: inherit\n", "", "not selected"},
		// B2: a file holding only `null` used to parse as an empty layer.
		{"root null document", "  - core/review-roster\n", "", "null\n", "is `null`"},
		// N10: two active seats sharing the last id segment.
		{"active seats share the last id segment", "  - core/review-roster\n", "",
			`{ "reviewers": { "commit-reviewer-c": { "active": false }, "commit-reviewer-d": { "active": false }, "commit-reviewer-sec-audit": {}, "commit-reviewer-perf-audit": {} } }`,
			`share the last id segment "audit"`},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			root := t.TempDir()
			isolateUserRoster(t)
			seamInstallInto(t, root)
			if tc.decl != "" {
				writeRepoRoster(t, root, tc.decl)
			}
			writeProfile(t, root, "profile: supervised\ncapabilities:\n"+tc.caps+tc.block)
			out, err := seamUpdateOut(t, root)
			if err == nil {
				t.Fatalf("expected a hard error; got success:\n%s", out)
			}
			if !strings.Contains(err.Error(), tc.want) {
				t.Errorf("error must name %q; got: %v", tc.want, err)
			}
			if rosterArtifactExists(root) {
				t.Errorf("a failed render must not write the artifact")
			}
		})
	}
}

// TestApplyRosterToConfig_CollisionFailsClosed pins the config-level guard a
// seam fixture cannot reach: a declared slot colliding with an agent block
// another source already rendered.
//
// Every shipped block is supplied, so the collision is the ONLY way the call
// can fail, and the error is asserted to name the declared id and the
// collision (N7: the earlier form could pass on any error). Two controls
// bracket it: the same config minus the colliding block registers the seat
// and binds every shipped seat, and a genuinely missing shipped block fails
// with its own message.
func TestApplyRosterToConfig_CollisionFailsClosed(t *testing.T) {
	raw, err := corpus.CoreFS.ReadFile(corpus.CoreDir + "/" + resolver.ShippedBaseRelPath)
	if err != nil {
		t.Fatalf("read shipped base: %v", err)
	}
	base, err := resolver.ParseBaseRoster(raw)
	if err != nil {
		t.Fatalf("parse shipped base: %v", err)
	}
	decl, err := resolver.ParseRosterDeclarations(resolver.SourceRepo, "test", []byte(`{ "reviewers": { "commit-reviewer-x": {} } }`))
	if err != nil {
		t.Fatalf("parse declarations: %v", err)
	}
	roster, err := resolver.CompileRoster(resolver.RosterInput{Base: base, Mode: resolver.RosterModeInherit, Repo: decl, RepoSource: "test"})
	if err != nil {
		t.Fatalf("compile: %v", err)
	}
	rc := &rosterCompile{roster: roster}
	const shippedBlocks = `"build":{},"commit-reviewer-a":{},"commit-reviewer-b":{},"commit-reviewer-c":{},"commit-reviewer-d":{},"commit-reviewer-e":{}`

	// The collision: all shipped blocks present, the declared id already taken.
	_, _, err = applyRosterToConfig([]byte(`{"agent":{`+shippedBlocks+`,"commit-reviewer-x":{}}}`), rc)
	if err == nil {
		t.Fatalf("a declared slot over an existing agent block must fail closed")
	}
	for _, want := range []string{`declared slot "commit-reviewer-x"`, "collides"} {
		if !strings.Contains(err.Error(), want) {
			t.Errorf("the collision error must name %q; got: %v", want, err)
		}
	}

	// Control: the same config without the colliding block registers the seat
	// and binds every shipped seat (today's {file:...} form, no fallback).
	out, pack, err := applyRosterToConfig([]byte(`{"agent":{`+shippedBlocks+`}}`), rc)
	if err != nil {
		t.Fatalf("a clean config must apply: %v", err)
	}
	var doc struct {
		Agent map[string]struct {
			Model  json.RawMessage `json:"model"`
			Prompt string          `json:"prompt"`
		} `json:"agent"`
	}
	if err := json.Unmarshal(out, &doc); err != nil {
		t.Fatalf("unmarshal applied config: %v", err)
	}
	if len(doc.Agent) != 7 || doc.Agent["commit-reviewer-x"].Prompt != sharedLeafPromptRef {
		t.Errorf("the declared seat must be registered with the shared leaf prompt: %v", doc.Agent)
	}
	for _, id := range []string{"commit-reviewer-a", "commit-reviewer-b", "commit-reviewer-c", "commit-reviewer-d", "commit-reviewer-e", "commit-reviewer-x"} {
		if got := string(doc.Agent[id].Model); got != `"{file:./`+resolver.LegacySelectorDir+`/`+id+`}"` {
			t.Errorf("seat %s must carry today's selector binding; got %s", id, got)
		}
	}
	if _, ok := pack.Agents["commit-reviewer-x"]; !ok {
		t.Errorf("the declared seat must contribute its permission rule: %+v", pack.Agents)
	}

	// Fallback selected: binding unchanged in H1. The same config rendered
	// from a roster compiled WITH SessionModelFallback must be byte-identical
	// to the control above — no seat loses its `model` key, the declared one
	// included. This is the config-level pin of the H1 contract (the seam
	// proves the same end to end in TestSeamRoster_ModelBindings).
	rosterOn, err := resolver.CompileRoster(resolver.RosterInput{Base: base, Mode: resolver.RosterModeInherit, Repo: decl, RepoSource: "test", SessionModelFallback: true})
	if err != nil {
		t.Fatalf("compile with the fallback selected: %v", err)
	}
	if !rosterOn.SessionModelFallback {
		t.Fatalf("fixture guard: the roster must record the fallback selection")
	}
	withFallback, packOn, err := applyRosterToConfig([]byte(`{"agent":{`+shippedBlocks+`}}`), &rosterCompile{roster: rosterOn})
	if err != nil {
		t.Fatalf("a clean config must apply with the fallback selected: %v", err)
	}
	if !bytes.Equal(withFallback, out) {
		t.Errorf("selecting the session-model fallback must change no emitted binding in H1 (config bytes differ)")
	}
	if len(packOn.Agents) != len(pack.Agents) {
		t.Errorf("the fallback must change no permission rule: %v vs %v", packOn.Agents, pack.Agents)
	}

	// Control: a shipped seat without its template block has its own error.
	_, _, err = applyRosterToConfig([]byte(`{"agent":{"build":{},"commit-reviewer-a":{}}}`), rc)
	if err == nil || !strings.Contains(err.Error(), `shipped seat "commit-reviewer-b" has no agent block`) {
		t.Errorf("a missing shipped block must fail with its own message; got: %v", err)
	}

	// Bypassed compiler: the input is returned unchanged.
	data := []byte(`{"agent":{` + shippedBlocks + `}}`)
	same, _, err := applyRosterToConfig(data, nil)
	if err != nil || string(same) != string(data) {
		t.Fatalf("bypassed compiler must be a no-op: %q %v", same, err)
	}
	// A parsed round trip of a bypassed render is untouched.
	if _, err := jsonc.Parse(same); err != nil {
		t.Fatalf("bypassed output must stay parseable: %v", err)
	}
}
