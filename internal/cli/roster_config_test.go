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
	return parseAgentBlocks(t, raw)
}

// parseAgentBlocks is readAgentBlocks over already-read opencode.jsonc bytes.
func parseAgentBlocks(t *testing.T, raw []byte) map[string]agentBlock {
	t.Helper()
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
	// The shipped seat is a file-loaded agent: it references the leaf file
	// and opencode hands it the BODY. A declared seat is a config block whose
	// {file:} reference opencode substitutes with the RAW file, so it points
	// at the generated body-only twin of that leaf: same bytes as the body
	// the shipped seat receives.
	if leaf.Prompt != "{file:"+resolver.LeafPromptSourceRelPath+"}" {
		t.Errorf("the shipped seat must reference the leaf prompt file; got %q", leaf.Prompt)
	}
	if declared.Prompt != sharedLeafPromptRef || sharedLeafPromptRef != "{file:"+resolver.LeafPromptRelPath+"}" {
		t.Errorf("declared seat must reference the ONE body-only leaf prompt; got %q", declared.Prompt)
	}
	assertLeafPromptIsLeafBody(t, root)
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

// TestSeamRoster_ModelBindings pins the LIVE model-binding contract at the
// seam (H2).
//
// With core/review-session-model-fallback SELECTED an unresolved seat —
// shipped or declared — carries NO `model` key, so it inherits the calling
// session's model, and no selector file is referenced for it; the preview
// says so per seat. WITHOUT the fallback the same fixture keeps today's
// {file:./.local/config/agent-model/<id>} reference and the file-based
// preflight refuses the dispatch until a model is configured. In every run
// each {file:...} reference opencode.jsonc still carries resolves to an
// existing file: a dangling reference would fail the whole OpenCode config
// load. A non-empty legacy selector binds its seat to the {file:...} form
// under either selection (the fallback never overrides a real binding).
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

	// Fallback selected + unresolved: every seat carries NO model key.
	with := t.TempDir()
	isolateUserRoster(t)
	seamInstallInto(t, with)
	writeRepoRoster(t, with, decl)
	out := adoptRoster(t, with, fallbackCaps, "")
	blocks := readAgentBlocks(t, with)
	for _, id := range seats {
		if got := string(mustBlock(t, blocks, id).Model); got != "" {
			t.Errorf("fallback selected + unresolved: seat %s must carry NO model key (it inherits the session model); got %s", id, got)
		}
	}
	if !readRosterArtifact(t, with).Roster.SessionModelFallback {
		t.Fatalf("the artifact must record that the fallback capability is selected")
	}
	// Nothing dangling: every {file:...} reference the config still carries
	// has a target on disk.
	assertAgentModelRefsResolve(t, with)
	for _, ref := range agentModelRefs(t, with) {
		if strings.HasPrefix(ref, resolver.LegacySelectorDir+"/"+resolver.ReviewerAgentPrefix) {
			t.Errorf("with every reviewer seat unresolved no reviewer selector may be referenced under the fallback; got %s", ref)
		}
	}
	// The preview discloses the inheritance per seat.
	preview := previewOf(out)
	for _, want := range []string{
		"session-model fallback: selected (unresolved seats inherit the calling session's model)",
		"model=unresolved (inherits the calling session's model under the session-model fallback; the review must disclose it) -> (no model key: inherits the calling session's model)",
	} {
		if !strings.Contains(preview, want) {
			t.Errorf("the preview must contain %q:\n%s", want, preview)
		}
	}
	if strings.Contains(preview, "refused until a model is configured") {
		t.Errorf("under the fallback no unresolved seat is refused:\n%s", preview)
	}

	// Control: without the fallback the same fixture keeps today's selector
	// references (seeded empty, so never dangling) and says so.
	without := t.TempDir()
	isolateUserRoster(t)
	seamInstallInto(t, without)
	writeRepoRoster(t, without, decl)
	withoutOut := adoptRoster(t, without, "", "")
	blocks = readAgentBlocks(t, without)
	for _, id := range seats {
		if got := string(mustBlock(t, blocks, id).Model); got != ref(id) {
			t.Errorf("fallback not selected: seat %s must keep the selector reference; got %s", id, got)
		}
	}
	assertAgentModelRefsResolve(t, without)
	for _, want := range []string{"session-model fallback: not selected", "model=unresolved (refused until a model is configured) -> " + strings.Trim(ref("commit-reviewer-sec-audit"), `"`)} {
		if !strings.Contains(previewOf(withoutOut), want) {
			t.Errorf("the refusal preview must contain %q:\n%s", want, withoutOut)
		}
	}
	if readRosterArtifact(t, without).Roster.SessionModelFallback {
		t.Fatalf("control: the artifact must record the fallback as not selected")
	}
	// The two ARTIFACTS differ only in the recording flag: the fallback
	// changes what the config emits, never what the roster resolved.
	if got := strings.Replace(string(readRosterBytes(t, with)), flag+"true", flag+"false", 1); got != string(readRosterBytes(t, without)) {
		t.Errorf("the session_model_fallback flag must be the ONLY difference between the two artifacts")
	}

	// A non-empty legacy selector resolves that seat: the same {file:...}
	// form under the fallback, now attributed to the legacy selector in the
	// artifact; the other seats stay inherited.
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
	if got := string(mustBlock(t, blocks, "commit-reviewer-a").Model); got != "" {
		t.Errorf("seat a stays unresolved, so it carries no model key under the fallback; got %s", got)
	}
	assertAgentModelRefsResolve(t, with)
	d := readRosterArtifact(t, with)
	if b := rosterSeat(t, d, "commit-reviewer-b"); b.Model.Binding != "selector" || b.Model.Path != resolver.LegacySelectorDir+"/commit-reviewer-b" || b.Sources["model"] != resolver.SourceLegacySelector {
		t.Errorf("artifact must attribute seat b's model to the legacy selector: %+v", b)
	}
	if a := rosterSeat(t, d, "commit-reviewer-a"); a.Model.Binding != "unresolved" || a.Sources["model"] != resolver.SourceUnresolved {
		t.Errorf("artifact must keep seat a unresolved: %+v", a)
	}

	// Dropping the fallback re-arms today's refusal for the still-unresolved
	// seats; the previously seeded selector files are preserved untouched.
	if err := os.WriteFile(selectorPath(with, "commit-reviewer-a"), []byte("provider/model-a\n"), 0o644); err != nil {
		t.Fatalf("write selector a: %v", err)
	}
	writeProfile(t, with, "profile: supervised\ncapabilities:\n  - core/review-roster\n")
	out, err := seamUpdateOut(t, with)
	if err != nil {
		t.Fatalf("update without the fallback: %v\n%s", err, out)
	}
	blocks = readAgentBlocks(t, with)
	if got := string(mustBlock(t, blocks, "commit-reviewer-a").Model); got != ref("commit-reviewer-a") {
		t.Errorf("without the fallback seat a binds its legacy selector; got %s", got)
	}
	if got := string(mustBlock(t, blocks, "commit-reviewer-sec-audit").Model); got != ref("commit-reviewer-sec-audit") {
		t.Errorf("without the fallback an unresolved declared seat keeps the selector reference; got %s", got)
	}
	assertAgentModelRefsResolve(t, with)
}

// TestSeamRoster_SharedLeafPromptBodiesAreIdentical pins the invariant the
// shared prompt reference rests on: the five shipped leaf prompts differ only
// in their frontmatter description, so a declared seat that references
// commit-reviewer-a.md runs the same prompt body as every shipped seat. If a
// leaf body ever diverged, a declared seat would silently run a different
// review than the shipped seat beside it.
func TestSeamRoster_SharedLeafPromptBodiesAreIdentical(t *testing.T) {
	// Fixture guard: the body-only file a declared seat references is
	// derived from seat a, the file whose body every other leaf is compared
	// against.
	if sharedLeafPromptRef != "{file:"+resolver.LeafPromptRelPath+"}" {
		t.Fatalf("fixture guard: the shared prompt reference must name the body-only leaf prompt; got %q", sharedLeafPromptRef)
	}
	if resolver.LeafPromptSourceRelPath != ".opencode/agents/commit-reviewer-a.md" {
		t.Fatalf("fixture guard: the body-only leaf prompt must be derived from seat a; got %q", resolver.LeafPromptSourceRelPath)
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

// TestSeamRoster_FailsClosed pins the hard errors: an invalid declaration,
// an unreadable review_roster.mode (the profile key is outside its enum or
// cannot be parsed), and the two mode/capability contradictions abort the
// render before any write.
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
		// H2: a review_roster.mode nobody can read is a hard error whether
		// or not the capability is selected — it used to degrade the whole
		// selection to baseline and skip the roster silently.
		{"invalid mode, capability selected", "  - core/review-roster\n", "review_roster:\n  mode: somtimes\n", "", `invalid review_roster.mode "somtimes"`},
		{"invalid mode, capability unselected", "  - core/debate\n", "review_roster:\n  mode: somtimes\n", "", `invalid review_roster.mode "somtimes"`},
		// The block itself is malformed: the schema's own message for each
		// defect (the same one doctor reports against armed-schema).
		{"review_roster is not a mapping", "  - core/review-roster\n", "review_roster: inherit\n", "", "must be a mapping with a single `mode` key"},
		{"mode is not a string", "  - core/review-roster\n", "review_roster:\n  mode: 3\n", "", "review_roster.mode: must be a string"},
		{"review_roster key missing its mode", "  - core/review-roster\n", "review_roster:\n  mod: inherit\n", "", "requires a `mode` key"},
		{"unknown review_roster key", "  - core/debate\n", "review_roster:\n  mode: inherit\n  extra: true\n", "", `unknown review_roster key "extra"`},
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
	// Every review_roster.mode error names the profile the value came from.
	t.Run("the mode error names the profile path", func(t *testing.T) {
		root := t.TempDir()
		isolateUserRoster(t)
		seamInstallInto(t, root)
		writeProfile(t, root, "profile: supervised\ncapabilities:\n  - core/review-roster\nreview_roster:\n  mode: somtimes\n")
		out, err := seamUpdateOut(t, root)
		if err == nil {
			t.Fatalf("expected a hard error; got success:\n%s", out)
		}
		for _, want := range []string{harnessProfileName, `review_roster.mode "somtimes"`, "disabled | inherit | repo-only", "remove the review_roster block"} {
			if !strings.Contains(err.Error(), want) {
				t.Errorf("the mode error must name %q; got: %v", want, err)
			}
		}
	})
}

// TestSeamRoster_UnreadableProfileFailsClosed (H2) pins the profile-read
// branch that used to degrade to "mode unset": a harness profile that exists
// but cannot serve as one aborts the render with a diagnostic naming the
// profile, instead of compiling — or silently skipping — a roster on a mode
// nobody could read. Two fixtures, one contract — fail closed, NEUTRAL
// `harness profile:` prefix, never the roster's, no artifact:
//
//   - an entry at the path that is not a regular file (a directory): refused
//     as what it is. The profile is inspected before anything opens it, so
//     the seam's own typed refusal is what surfaces — it names the path, the
//     kind and the remedy. (Before the profile was inspected, this fixture
//     reached the roster's mode reader as a failed open; a named pipe there
//     would have blocked it.)
//   - a regular file the process cannot read (mode 0000): "exists but cannot
//     be read", from the mode reader. Skipped as root.
func TestSeamRoster_UnreadableProfileFailsClosed(t *testing.T) {
	for _, fx := range []struct {
		label      string // sub-test name
		removeFile bool   // remove the written profile before planting (the directory fixture)
		plant      func(t *testing.T, path string)
		wants      []string
	}{
		{
			label:      "a_directory",
			removeFile: true,
			plant: func(t *testing.T, path string) {
				if err := os.Mkdir(path, 0o755); err != nil {
					t.Fatalf("plant a directory at the profile path: %v", err)
				}
			},
			wants: []string{"harness profile:", harnessProfileName, "is a directory, not a regular file", "Remove or move the entry aside by hand"},
		},
		{
			label: "an_unreadable_file",
			plant: func(t *testing.T, path string) {
				if os.Geteuid() == 0 {
					t.Skip("root reads a mode-0000 file; this fixture needs a non-root user")
				}
				if err := os.Chmod(path, 0o0000); err != nil {
					t.Fatalf("make the profile unreadable: %v", err)
				}
			},
			wants: []string{"harness profile:", harnessProfileName, "cannot be read"},
		},
	} {
		for _, tc := range []struct{ name, caps string }{
			{"capability selected", "  - core/review-roster\n"},
			{"capability unselected", "  - core/debate\n"},
		} {
			t.Run(fx.label+"/"+tc.name, func(t *testing.T) {
				root := t.TempDir()
				isolateUserRoster(t)
				seamInstallInto(t, root)
				writeProfile(t, root, "profile: supervised\ncapabilities:\n"+tc.caps)
				profilePath := filepath.Join(root, filepath.FromSlash(harnessProfileName))
				if fx.removeFile {
					if err := os.Remove(profilePath); err != nil {
						t.Fatalf("remove the profile file: %v", err)
					}
				}
				fx.plant(t, profilePath)
				out, err := seamUpdateOut(t, root)
				if err == nil {
					t.Fatalf("an unreadable profile must abort the render:\n%s", out)
				}
				// A whole-profile failure carries the NEUTRAL prefix, not the roster's.
				for _, want := range fx.wants {
					if !strings.Contains(err.Error(), want) {
						t.Errorf("error must name %q; got: %v", want, err)
					}
				}
				if strings.Contains(err.Error(), "review roster:") {
					t.Errorf("an unreadable profile is a whole-profile failure and must not carry the roster prefix; got: %v", err)
				}
				if rosterArtifactExists(root) {
					t.Errorf("a refused render must not write the artifact")
				}
			})
		}
	}
}

// TestSeamRoster_UnparseableProfileFailsClosed pins the sibling whole-profile
// failure: a harness profile that exists and can be read but is not valid
// YAML aborts the render with the NEUTRAL `harness profile:` prefix (the
// failure is not the roster's), instead of compiling — or silently skipping —
// a roster on a mode nobody could read.
func TestSeamRoster_UnparseableProfileFailsClosed(t *testing.T) {
	for _, tc := range []struct{ name, caps string }{
		{"capability selected", "  - core/review-roster\n"},
		{"capability unselected", "  - core/debate\n"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			root := t.TempDir()
			isolateUserRoster(t)
			seamInstallInto(t, root)
			// An unterminated flow sequence: no YAML reader can parse this.
			writeProfile(t, root, "profile: supervised\ncapabilities:\n"+tc.caps+"review_roster:\n  mode: [inherit\n")
			out, err := seamUpdateOut(t, root)
			if err == nil {
				t.Fatalf("an unparseable profile must abort the render:\n%s", out)
			}
			for _, want := range []string{"harness profile:", harnessProfileName, "cannot be parsed"} {
				if !strings.Contains(err.Error(), want) {
					t.Errorf("error must name %q; got: %v", want, err)
				}
			}
			if strings.Contains(err.Error(), "review roster:") {
				t.Errorf("an unparseable profile is a whole-profile failure and must not carry the roster prefix; got: %v", err)
			}
			if rosterArtifactExists(root) {
				t.Errorf("a refused render must not write the artifact")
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

	// Fallback selected (H2): an unresolved seat carries NO `model` key. The
	// same config rendered from a roster compiled WITH SessionModelFallback
	// drops the key from every unresolved seat, the declared one included —
	// including a key the TEMPLATE shipped (the control above carries none,
	// so seat a is given one here to prove the delete). The permission rules
	// are unchanged. This is the config-level pin of the live contract (the
	// seam proves the same end to end in TestSeamRoster_ModelBindings).
	rosterOn, err := resolver.CompileRoster(resolver.RosterInput{Base: base, Mode: resolver.RosterModeInherit, Repo: decl, RepoSource: "test", SessionModelFallback: true})
	if err != nil {
		t.Fatalf("compile with the fallback selected: %v", err)
	}
	if !rosterOn.SessionModelFallback {
		t.Fatalf("fixture guard: the roster must record the fallback selection")
	}
	const templateKey = `"commit-reviewer-a":{"model":"stale-template-key"}`
	withTemplateKey := []byte(`{"agent":{"build":{},` + strings.Replace(strings.TrimPrefix(shippedBlocks, `"build":{},`), `"commit-reviewer-a":{}`, templateKey, 1) + `}}`)
	if !strings.Contains(string(withTemplateKey), "stale-template-key") {
		t.Fatalf("fixture guard: seat a must ship a template model key")
	}
	withFallback, packOn, err := applyRosterToConfig(withTemplateKey, &rosterCompile{roster: rosterOn})
	if err != nil {
		t.Fatalf("a clean config must apply with the fallback selected: %v", err)
	}
	var inherited struct {
		Agent map[string]map[string]json.RawMessage `json:"agent"`
	}
	if err := json.Unmarshal(withFallback, &inherited); err != nil {
		t.Fatalf("unmarshal the inherited config: %v", err)
	}
	if len(inherited.Agent) != 7 {
		t.Fatalf("the declared seat must still register under the fallback: %d agents", len(inherited.Agent))
	}
	reviewerSeats := 0
	for id, block := range inherited.Agent {
		// Only reviewer seats are compiled into the roster (the 5 shipped
		// seats plus the declared one); `build` is outside it.
		if !strings.HasPrefix(id, "commit-reviewer-") {
			continue
		}
		reviewerSeats++
		if _, ok := block["model"]; ok {
			t.Errorf("fallback selected: seat %s is unresolved and must carry NO model key (a template-shipped key included); got %s", id, block["model"])
		}
	}
	if reviewerSeats != 6 {
		t.Errorf("the fallback must bind the 5 shipped seats and the declared one: %d reviewer seats", reviewerSeats)
	}
	if bytes.Contains(withFallback, []byte("stale-template-key")) {
		t.Errorf("the fallback must delete the template-shipped model key, not keep it")
	}
	if len(packOn.Agents) != len(pack.Agents) {
		t.Errorf("the fallback must change no permission rule: %v vs %v", packOn.Agents, pack.Agents)
	}
	// Control: without the fallback the same template key is OVERWRITTEN by
	// today's selector reference, never kept and never deleted.
	overwritten, _, err := applyRosterToConfig(withTemplateKey, rc)
	if err != nil {
		t.Fatalf("a clean config must apply without the fallback: %v", err)
	}
	if got := string(mustBlock(t, parseAgentBlocks(t, overwritten), "commit-reviewer-a").Model); got != `"{file:./`+resolver.LegacySelectorDir+`/commit-reviewer-a}"` {
		t.Errorf("without the fallback seat a must carry the selector reference; got %s", got)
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
