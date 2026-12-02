package cli

// Seam-level tests of the reviewer-roster compiler wiring (Handoff H1b).
//
// Every fixture lives under t.TempDir(): the repo-level declaration file is
// only ever written into a scratch target, and the user-level base is pointed
// at a scratch XDG_CONFIG_HOME, so no test reads or writes the operator's
// real ~/.config or this repository's .opencode/repo-configs/.

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"syscall"
	"testing"

	corpus "github.com/vhqtvn/vh-agent-harness"
	"github.com/vhqtvn/vh-agent-harness/internal/resolver"
)

// isolateUserRoster points the user-level config base at an empty scratch dir.
func isolateUserRoster(t *testing.T) string {
	t.Helper()
	dir := t.TempDir()
	t.Setenv("XDG_CONFIG_HOME", dir)
	return dir
}

// adoptRoster installs a minimal harness, writes a profile selecting capability
// core/review-roster (plus extraCaps, each a full "  - core/x\n" line) and the
// optional review_roster block, then applies it. Returns the update output.
func adoptRoster(t *testing.T, root, extraCaps, rosterBlock string) string {
	t.Helper()
	seamInstallInto(t, root)
	writeProfile(t, root, "profile: supervised\ncapabilities:\n  - core/review-roster\n"+extraCaps+rosterBlock)
	out, err := seamUpdateOut(t, root)
	if err != nil {
		t.Fatalf("update with the roster capability: %v\n%s", err, out)
	}
	return out
}

// writeRepoRoster writes the repo-level declarations file into a scratch root.
func writeRepoRoster(t *testing.T, root, body string) {
	t.Helper()
	p := filepath.Join(root, filepath.FromSlash(resolver.RepoRosterDeclRelPath))
	if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
		t.Fatalf("mkdir repo-configs: %v", err)
	}
	if err := os.WriteFile(p, []byte(body), 0o644); err != nil {
		t.Fatalf("write repo roster: %v", err)
	}
}

// writeUserRoster writes the user-level declarations file under the scratch
// XDG_CONFIG_HOME base that isolateUserRoster returned. Nothing here touches
// the operator's real config directory.
func writeUserRoster(t *testing.T, xdg, body string) {
	t.Helper()
	dir := filepath.Join(xdg, resolver.UserHarnessConfigDir)
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatalf("mkdir user config: %v", err)
	}
	if err := os.WriteFile(filepath.Join(dir, resolver.UserRosterFileName), []byte(body), 0o644); err != nil {
		t.Fatalf("write user roster: %v", err)
	}
}

// userRosterDisplay is the user-level path as the seam must name it (never an
// absolute home path).
const userRosterDisplay = "$XDG_CONFIG_HOME/" + resolver.UserHarnessConfigDir + "/" + resolver.UserRosterFileName

// selectorPath is the absolute legacy selector path of one seat in a root.
func selectorPath(root, id string) string {
	return filepath.Join(root, filepath.FromSlash(resolver.LegacySelectorDir), id)
}

// agentModelRefs returns every {file:./.local/config/agent-model/<x>} path
// the rendered opencode.jsonc of root references, in file order. It uses the
// SAME matcher as seedAgentModelDefaults, so what it lists is exactly what
// the seeder seeds.
func agentModelRefs(t *testing.T, root string) []string {
	t.Helper()
	raw, err := os.ReadFile(filepath.Join(root, "opencode.jsonc"))
	if err != nil {
		t.Fatalf("read opencode.jsonc: %v", err)
	}
	var out []string
	for _, m := range agentModelRefRe.FindAllSubmatch(raw, -1) {
		out = append(out, string(m[1]))
	}
	return out
}

// assertAgentModelRefsResolve fails the test when any {file:...} model
// reference in the rendered opencode.jsonc of root has no file behind it: a
// dangling reference fails the WHOLE OpenCode config load (probe E0), so
// every reference the seam emits must name a target the seeder creates.
func assertAgentModelRefsResolve(t *testing.T, root string) {
	t.Helper()
	for _, rel := range agentModelRefs(t, root) {
		if _, err := os.Stat(filepath.Join(root, filepath.FromSlash(rel))); err != nil {
			t.Errorf("dangling {file:...} reference %s (update must seed it; a missing target fails the whole config load): %v", rel, err)
		}
	}
}

// rosterDoc is the test projection of the generated artifact.
type rosterModelDoc struct {
	Binding string `json:"binding"`
	Value   string `json:"value"`
	Path    string `json:"path"`
}

type rosterSeatDoc struct {
	ID       string            `json:"id"`
	Declared bool              `json:"declared"`
	Active   bool              `json:"active"`
	Tier     string            `json:"tier"`
	Role     string            `json:"role"`
	Lens     string            `json:"lens"`
	Order    int               `json:"order"`
	Alias    string            `json:"alias"`
	Model    rosterModelDoc    `json:"model"`
	Sources  map[string]string `json:"sources"`
}

type rosterDoc struct {
	Tiers []struct {
		Name     string   `json:"name"`
		Leaves   []string `json:"leaves"`
		Disabled bool     `json:"disabled"`
	} `json:"tiers"`
	Panel  map[string]json.RawMessage `json:"panel"`
	Roster struct {
		Compiled             bool   `json:"compiled"`
		Mode                 string `json:"mode"`
		SessionModelFallback bool   `json:"session_model_fallback"`
		ActiveCount          int    `json:"active_count"`
		GeneralistCount      int    `json:"generalist_count"`
		Layers               struct {
			User struct {
				Source  string `json:"source"`
				Present bool   `json:"present"`
			} `json:"user"`
			Repo struct {
				Source  string `json:"source"`
				Present bool   `json:"present"`
			} `json:"repo"`
		} `json:"layers"`
		Seats []rosterSeatDoc `json:"seats"`
	} `json:"roster"`
}

func readRosterArtifact(t *testing.T, root string) rosterDoc {
	t.Helper()
	raw := readRosterBytes(t, root)
	var d rosterDoc
	if err := json.Unmarshal(raw, &d); err != nil {
		t.Fatalf("artifact is not strict JSON: %v\n%s", err, raw)
	}
	return d
}

func readRosterBytes(t *testing.T, root string) []byte {
	t.Helper()
	raw, err := os.ReadFile(filepath.Join(root, filepath.FromSlash(resolver.RosterArtifactRelPath)))
	if err != nil {
		t.Fatalf("read artifact: %v", err)
	}
	return raw
}

func rosterArtifactExists(root string) bool {
	_, err := os.Stat(filepath.Join(root, filepath.FromSlash(resolver.RosterArtifactRelPath)))
	return err == nil
}

func rosterSeat(t *testing.T, d rosterDoc, id string) rosterSeatDoc {
	t.Helper()
	for _, s := range d.Roster.Seats {
		if s.ID == id {
			return s
		}
	}
	t.Fatalf("seat %q not in the roster", id)
	return rosterSeatDoc{}
}

// TestSeamRoster_UnselectedCapabilityIsBypassed is the zero-config proof at
// the seam: without capability core/review-roster no artifact is rendered, no
// preview is printed, and the dry-run plan never mentions the roster.
func TestSeamRoster_UnselectedCapabilityIsBypassed(t *testing.T) {
	root := t.TempDir()
	isolateUserRoster(t)
	seamInstallInto(t, root)
	writeProfile(t, root, "profile: supervised\ncapabilities: [core/debate]\n")

	withDryRun(t, true)
	dry, err := seamUpdateOut(t, root)
	withDryRun(t, false)
	if err != nil {
		t.Fatalf("dry-run: %v", err)
	}
	if strings.Contains(dry, "review roster") || strings.Contains(dry, resolver.RosterArtifactRelPath) {
		t.Fatalf("dry-run must not mention the roster when the capability is unselected:\n%s", dry)
	}
	out, err := seamUpdateOut(t, root)
	if err != nil {
		t.Fatalf("update: %v\n%s", err, out)
	}
	if strings.Contains(out, "review roster") {
		t.Fatalf("update must not print a roster preview when the capability is unselected:\n%s", out)
	}
	if rosterArtifactExists(root) {
		t.Fatalf("the artifact must not be rendered when the capability is unselected")
	}
}

// TestSeamRoster_SelectedWithoutDeclarationsCompilesShippedRoster proves the
// opt-in alone compiles the shipped base: the artifact lands, carries no inert
// panel subkey, keeps 4 active seats, and doctor re-renders like-for-like.
func TestSeamRoster_SelectedWithoutDeclarationsCompilesShippedRoster(t *testing.T) {
	root := t.TempDir()
	isolateUserRoster(t)
	out := adoptRoster(t, root, "", "")

	if !strings.Contains(out, "review roster: compiled -> "+resolver.RosterArtifactRelPath) {
		t.Fatalf("update must print the compiled roster preview:\n%s", out)
	}
	d := readRosterArtifact(t, root)
	if !d.Roster.Compiled || d.Roster.Mode != "inherit" {
		t.Fatalf("artifact must be compiled in inherit mode: %+v", d.Roster)
	}
	if d.Roster.ActiveCount != 4 || d.Roster.GeneralistCount < 2 {
		t.Fatalf("shipped roster: want 4 active seats and the generalist floor, got %+v", d.Roster)
	}
	// The premium tier has no active seat, so the artifact omits it: an
	// empty tier is rejected by the reference loader.
	if len(d.Tiers) != 1 || d.Tiers[0].Name != "free" || strings.Join(d.Tiers[0].Leaves, ",") != "commit-reviewer-a,commit-reviewer-b,commit-reviewer-c,commit-reviewer-d" {
		t.Errorf("the artifact must carry only the free tier, holding the 4 active seats in rank order; got %+v", d.Tiers)
	}
	for _, inert := range []string{"class_ownership", "quorum", "escalation"} {
		if _, ok := d.Panel[inert]; ok {
			t.Errorf("artifact must drop the inert panel subkey %q", inert)
		}
	}
	if d.Roster.Layers.Repo.Present || d.Roster.Layers.User.Present {
		t.Errorf("no declaration file exists; both layers must be absent: %+v", d.Roster.Layers)
	}

	// A second update is a no-op for the artifact (deterministic bytes).
	first := readRosterBytes(t, root)
	if _, err := seamUpdateOut(t, root); err != nil {
		t.Fatalf("second update: %v", err)
	}
	if second := readRosterBytes(t, root); string(first) != string(second) {
		t.Fatalf("artifact changed between two identical updates")
	}

	doc := seamDoctorOut(t, root)
	if section := doctorSection(doc, "managed-drift"); !strings.Contains(section, "in sync") || strings.Contains(section, "FAIL") {
		t.Fatalf("doctor must re-render the compiled roster like-for-like; managed-drift section:\n%s", section)
	}
}

// TestSeamRoster_DryRunPreviewsWithoutWriting proves the dry-run contract: the
// preview (with per-key sources) is printed, and nothing lands on disk.
func TestSeamRoster_DryRunPreviewsWithoutWriting(t *testing.T) {
	root := t.TempDir()
	isolateUserRoster(t)
	seamInstallInto(t, root)
	writeProfile(t, root, "profile: supervised\ncapabilities:\n  - core/review-roster\n")
	writeRepoRoster(t, root, `{
  "reviewers": {
    "commit-reviewer-b": { "role": "r3_security", "lens": "security" }
  }
}
`)

	withDryRun(t, true)
	dry, err := seamUpdateOut(t, root)
	withDryRun(t, false)
	if err != nil {
		t.Fatalf("dry-run: %v\n%s", err, dry)
	}
	for _, want := range []string{
		"review roster: compiled -> " + resolver.RosterArtifactRelPath,
		"role=r3_security[repo]",
		"lens=security[repo]",
		resolver.RepoRosterDeclRelPath + " (present)",
		// The preview names the exact model binding update would emit.
		"session-model fallback: not selected",
		"model=unresolved (refused until a model is configured) -> {file:./" + resolver.LegacySelectorDir + "/commit-reviewer-a}",
	} {
		if !strings.Contains(dry, want) {
			t.Errorf("dry-run preview must contain %q:\n%s", want, dry)
		}
	}
	if rosterArtifactExists(root) {
		t.Fatalf("dry-run must not write the artifact")
	}
	if _, err := os.Stat(filepath.Join(root, "opencode.jsonc")); err != nil {
		t.Fatalf("fixture lost its config: %v", err)
	}
	if strings.Contains(dry, "reconciled") {
		t.Fatalf("dry-run must not report a reconcile:\n%s", dry)
	}
}

// ── fix-pass regressions (B1-B3) and the previously untested branches (N8-N9) ──

// TestSeamRoster_RepoModelResetSuppressesUserModel is the B1 regression end
// to end: a user-level model plus a repo `model: "@reset"` must land on the
// SHIPPED model state (unresolved, or the seat's own legacy selector) and
// never on the user model. The two shipped states are told apart in the
// ARTIFACT (binding unresolved vs selector) and in opencode.jsonc (no
// `model` key vs the {file:...} selector form). The fallback capability is
// selected throughout: an unresolved seat therefore inherits the calling
// session's model — disclosed — and must never land on the user model. The
// control run drops the reset and proves the user layer is really wired, so
// the main assertions cannot pass vacuously.
func TestSeamRoster_RepoModelResetSuppressesUserModel(t *testing.T) {
	const fallbackCaps = "  - core/review-session-model-fallback\n"
	const userDecl = `{ "reviewers": { "commit-reviewer-a": { "model": "user/model-a" } } }` + "\n"
	const resetDecl = `{ "reviewers": { "commit-reviewer-a": { "model": "@reset" } } }` + "\n"
	const selectorRef = `"{file:./` + resolver.LegacySelectorDir + `/commit-reviewer-a}"`

	root := t.TempDir()
	writeUserRoster(t, isolateUserRoster(t), userDecl)
	seamInstallInto(t, root)
	writeRepoRoster(t, root, resetDecl)
	out := adoptRoster(t, root, fallbackCaps, "")

	// Shipped state 1: the selector is empty -> unresolved. Under the
	// fallback that emits NO model key (session-model inheritance), never
	// the user model.
	seat := rosterSeat(t, readRosterArtifact(t, root), "commit-reviewer-a")
	if seat.Model.Binding != "unresolved" || seat.Sources["model"] != resolver.SourceRepo+resolver.SourceResetSuffix {
		t.Errorf("a repo reset with an empty selector must resolve to the shipped (unresolved) state: %+v", seat)
	}
	if got := string(mustBlock(t, readAgentBlocks(t, root), "commit-reviewer-a").Model); got != "" {
		t.Errorf("fallback selected + reset + empty selector: seat a is unresolved and must carry no model key; got %s", got)
	}
	assertAgentModelRefsResolve(t, root)
	if strings.Contains(out, "user/model-a") {
		t.Errorf("the user-layer model must not be consulted behind a repo reset:\n%s", out)
	}

	// Shipped state 2: a non-empty selector -> that selector's binding.
	if err := os.WriteFile(selectorPath(root, "commit-reviewer-a"), []byte("provider/model\n"), 0o644); err != nil {
		t.Fatalf("write selector: %v", err)
	}
	if out, err := seamUpdateOut(t, root); err != nil {
		t.Fatalf("update after the selector edit: %v\n%s", err, out)
	}
	seat = rosterSeat(t, readRosterArtifact(t, root), "commit-reviewer-a")
	if seat.Model.Binding != "selector" || seat.Model.Path != resolver.LegacySelectorDir+"/commit-reviewer-a" || seat.Sources["model"] != resolver.SourceRepo+resolver.SourceResetSuffix {
		t.Errorf("a repo reset must land on the seat's own legacy selector: %+v", seat)
	}
	if got := string(mustBlock(t, readAgentBlocks(t, root), "commit-reviewer-a").Model); got != selectorRef {
		t.Errorf("a non-empty selector behind a repo reset must bind the {file:...} form; got %s", got)
	}
	assertAgentModelRefsResolve(t, root)

	// Control: without the reset the user-layer model binds.
	plain := t.TempDir()
	writeUserRoster(t, isolateUserRoster(t), userDecl)
	adoptRoster(t, plain, fallbackCaps, "")
	if got := string(mustBlock(t, readAgentBlocks(t, plain), "commit-reviewer-a").Model); got != `"user/model-a"` {
		t.Errorf("control: the user-layer model must bind when the repo layer does not reset it; got %s", got)
	}
	if seat := rosterSeat(t, readRosterArtifact(t, plain), "commit-reviewer-a"); seat.Model.Binding != "literal" || seat.Model.Value != "user/model-a" || seat.Sources["model"] != resolver.SourceUser {
		t.Errorf("control: artifact seat a must attribute the model to the user layer: %+v", seat)
	}
}

// TestSeamRoster_NullRootDocumentFailsClosed is the B2 regression at the
// seam: a declaration file holding only `null` used to parse as an EMPTY
// layer and silently inherit everything. Both layers and the shipped base now
// abort the render with a diagnostic naming the file, and an explicit `{}`
// still compiles, so the refusal is specific to the null root.
func TestSeamRoster_NullRootDocumentFailsClosed(t *testing.T) {
	const caps = "profile: supervised\ncapabilities:\n  - core/review-roster\n"

	t.Run("repo layer", func(t *testing.T) {
		root := t.TempDir()
		isolateUserRoster(t)
		seamInstallInto(t, root)
		writeRepoRoster(t, root, "null\n")
		writeProfile(t, root, caps)
		out, err := seamUpdateOut(t, root)
		if err == nil {
			t.Fatalf("a null repo declaration document must abort the render:\n%s", out)
		}
		for _, want := range []string{resolver.RepoRosterDeclRelPath, "is `null`", "must hold an object"} {
			if !strings.Contains(err.Error(), want) {
				t.Errorf("error must name %q; got: %v", want, err)
			}
		}
		if rosterArtifactExists(root) {
			t.Errorf("a refused render must not write the artifact")
		}
		writeRepoRoster(t, root, "{}\n")
		if out, err := seamUpdateOut(t, root); err != nil || !rosterArtifactExists(root) {
			t.Fatalf("control: an explicit empty object must compile: %v\n%s", err, out)
		}
	})

	t.Run("user layer", func(t *testing.T) {
		root := t.TempDir()
		xdg := isolateUserRoster(t)
		writeUserRoster(t, xdg, "null\n")
		seamInstallInto(t, root)
		writeProfile(t, root, caps)
		out, err := seamUpdateOut(t, root)
		if err == nil {
			t.Fatalf("a null user declaration document must abort the render:\n%s", out)
		}
		for _, want := range []string{userRosterDisplay, "is `null`"} {
			if !strings.Contains(err.Error(), want) {
				t.Errorf("error must name %q; got: %v", want, err)
			}
		}
		if strings.Contains(err.Error(), xdg) {
			t.Errorf("the diagnostic must use the display path, never the absolute config base: %v", err)
		}
		if rosterArtifactExists(root) {
			t.Errorf("a refused render must not write the artifact")
		}
		writeUserRoster(t, xdg, "{}\n")
		if out, err := seamUpdateOut(t, root); err != nil || !rosterArtifactExists(root) {
			t.Fatalf("control: an explicit empty object must compile: %v\n%s", err, out)
		}
	})

	t.Run("shipped base", func(t *testing.T) {
		// The base is rendered into staging from the corpus, so a null base
		// is reached through the seam function itself with a scratch staging
		// dir standing in for the render.
		isolateUserRoster(t)
		target, staging := t.TempDir(), t.TempDir()
		basePath := filepath.Join(staging, filepath.FromSlash(resolver.ShippedBaseRelPath))
		if err := os.MkdirAll(filepath.Dir(basePath), 0o755); err != nil {
			t.Fatalf("mkdir staging base dir: %v", err)
		}
		if err := os.WriteFile(basePath, []byte("null\n"), 0o644); err != nil {
			t.Fatalf("stage a null base: %v", err)
		}
		set, err := resolver.Resolve([]resolver.CapabilityID{resolver.CapabilityReviewRoster}, resolver.CoreCatalog())
		if err != nil {
			t.Fatalf("resolve the roster capability: %v", err)
		}
		rc, err := compileSeamRoster(staging, target, set, resolver.CoreCatalog(), nil)
		if err == nil || rc != nil {
			t.Fatalf("a null shipped base must abort the compile: %+v %v", rc, err)
		}
		for _, want := range []string{resolver.ShippedBaseRelPath, "is `null`", "re-run `vh-agent-harness update`"} {
			if !strings.Contains(err.Error(), want) {
				t.Errorf("error must name %q; got: %v", want, err)
			}
		}
		// Control: the real shipped base compiles through the same call and
		// writes the artifact into staging.
		raw, err := corpus.CoreFS.ReadFile(corpus.CoreDir + "/" + resolver.ShippedBaseRelPath)
		if err != nil {
			t.Fatalf("read shipped base: %v", err)
		}
		if err := os.WriteFile(basePath, raw, 0o644); err != nil {
			t.Fatalf("stage the shipped base: %v", err)
		}
		rc, err = compileSeamRoster(staging, target, set, resolver.CoreCatalog(), nil)
		if err != nil || rc == nil {
			t.Fatalf("control: the shipped base must compile: %v", err)
		}
		staged, err := os.ReadFile(filepath.Join(staging, filepath.FromSlash(resolver.RosterArtifactRelPath)))
		if err != nil {
			t.Fatalf("read the staged artifact: %v", err)
		}
		if !bytes.Equal(staged, rc.artifact) || rc.roster.ActiveCount() != 4 {
			t.Fatalf("the staged artifact must be the compiled 4-seat roster: %d bytes, %d active", len(staged), rc.roster.ActiveCount())
		}
	})
}

// TestSeamRoster_UnreadableLegacySelectorFailsClosed is the B3 regression at
// the seam: a selector that exists but cannot be read (here a directory at
// the path) used to count as "unset", so with a user model present the seat
// silently rebound to it (or to the session fallback). It now aborts the
// render naming the selector path, with and without the fallback, and leaves
// the previous artifact untouched.
func TestSeamRoster_UnreadableLegacySelectorFailsClosed(t *testing.T) {
	for _, tc := range []struct{ name, caps string }{
		{"refusal", ""},
		{"session fallback", "  - core/review-session-model-fallback\n"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			root := t.TempDir()
			writeUserRoster(t, isolateUserRoster(t), `{ "reviewers": { "commit-reviewer-a": { "model": "user/model-a" } } }`+"\n")
			adoptRoster(t, root, tc.caps, "")
			before := readRosterBytes(t, root)
			sel := selectorPath(root, "commit-reviewer-a")
			if err := os.Remove(sel); err != nil && !os.IsNotExist(err) {
				t.Fatalf("remove the seeded selector: %v", err)
			}
			if err := os.MkdirAll(sel, 0o755); err != nil {
				t.Fatalf("plant a directory at the selector path: %v", err)
			}
			out, err := seamUpdateOut(t, root)
			if err == nil {
				t.Fatalf("an unreadable selector must abort the render instead of silently rebinding the seat:\n%s", out)
			}
			for _, want := range []string{"read the legacy model selector", resolver.LegacySelectorDir + "/commit-reviewer-a"} {
				if !strings.Contains(err.Error(), want) {
					t.Errorf("error must name %q; got: %v", want, err)
				}
			}
			if after := readRosterBytes(t, root); !bytes.Equal(after, before) {
				t.Errorf("a refused render must leave the previous artifact byte-identical")
			}
		})
	}
}

// TestSeamRoster_LegacyOverrideWarnsAndIsNeverWritten (N8) pins the warning
// branch no test covered: a legacy .opencode/repo-configs/review-tiers.json
// beside an active compiler draws a stderr warning on every render (live and
// dry-run alike), is never an input of the compiler, and survives `update`
// byte-for-byte. The declaration file is NOT the legacy override: it draws no
// warning.
//
// The warning's WORDING is part of the contract (S2): since H2 both review
// consumers read the compiled roster alone when it is active, so the legacy
// override is no longer a live review input. The warning must say so (an
// operator who believes it still steers the roster is being misled), must
// point at the declaration file, and must stay honest about ownership: the
// harness never writes the override, so it neither orders its removal nor
// calls it a live input.
func TestSeamRoster_LegacyOverrideWarnsAndIsNeverWritten(t *testing.T) {
	root := t.TempDir()
	isolateUserRoster(t)
	seamInstallInto(t, root)
	writeProfile(t, root, "profile: supervised\ncapabilities:\n  - core/review-roster\n")
	writeRepoRoster(t, root, `{ "reviewers": { "commit-reviewer-b": { "order": 35 } } }`+"\n")
	legacy := filepath.Join(root, filepath.FromSlash(resolver.LegacyOverrideRelPath))
	warning := "seam: warning: " + resolver.LegacyOverrideRelPath + " is present while the review roster compiler is active"

	// Control: no legacy override -> no warning (the declaration file is not one).
	var err error
	stderr := captureStderr(t, func() { _, err = seamUpdateOut(t, root) })
	if err != nil || strings.Contains(stderr, resolver.LegacyOverrideRelPath) {
		t.Fatalf("no legacy override, no warning: %v\n%s", err, stderr)
	}

	// A legacy override that, were it read, would empty every tier.
	const legacyBody = "{\n  \"tiers\": []\n}\n"
	if err := os.WriteFile(legacy, []byte(legacyBody), 0o644); err != nil {
		t.Fatalf("plant the legacy override: %v", err)
	}
	stderr = captureStderr(t, func() { _, err = seamUpdateOut(t, root) })
	if err != nil {
		t.Fatalf("update beside a legacy override: %v\n%s", err, stderr)
	}
	if !strings.Contains(stderr, warning) {
		t.Errorf("a live update must warn about the legacy override; stderr:\n%s", stderr)
	}
	// S2: the warning states the truth and points at the declaration file.
	for _, want := range []string{
		"the compiler never reads and never writes that legacy override",
		"a live review now reads the COMPILED roster only",
		"the legacy override no longer changes the seats, roles, or tiers of a live review",
		resolver.RepoRosterDeclRelPath,
		"the harness never writes it",
		"scripted-model canary",
	} {
		if !strings.Contains(stderr, want) {
			t.Errorf("the legacy-override warning must state %q; stderr:\n%s", want, stderr)
		}
	}
	// The H1 claim is now false and must be gone: the override is NOT the
	// live review input any more.
	for _, stale := range []string{"REMAINS the live review input", "keep it in place", "not consumed by a live review", "unverified until the runtime canary"} {
		if strings.Contains(stderr, stale) {
			t.Errorf("the warning must no longer carry the H1 claim %q; stderr:\n%s", stale, stderr)
		}
	}
	if got, _ := os.ReadFile(legacy); string(got) != legacyBody {
		t.Errorf("update must never write the legacy override; got %q", got)
	}
	if d := readRosterArtifact(t, root); d.Roster.ActiveCount != 4 || len(d.Tiers[0].Leaves) != 4 {
		t.Errorf("the compiler must never read the legacy override (it empties every tier): %+v", d.Roster)
	}
	if b := rosterSeat(t, readRosterArtifact(t, root), "commit-reviewer-b"); b.Order != 35 {
		t.Errorf("the declaration file must still apply: %+v", b)
	}

	// Dry-run previews the same warning and writes nothing either.
	withDryRun(t, true)
	stderr = captureStderr(t, func() { _, err = seamUpdateOut(t, root) })
	withDryRun(t, false)
	if err != nil || !strings.Contains(stderr, warning) {
		t.Errorf("a dry-run must preview the legacy-override warning: %v\n%s", err, stderr)
	}
	if got, _ := os.ReadFile(legacy); string(got) != legacyBody {
		t.Errorf("dry-run must never write the legacy override; got %q", got)
	}
}

// TestSeamRoster_InstallPreviewsRoster (N8) pins the install-path roster
// preview: `install --dry-run` over a live profile that selected
// core/review-roster prints the compiled roster with per-key sources and
// writes nothing; the live install prints it too and lands the artifact.
func TestSeamRoster_InstallPreviewsRoster(t *testing.T) {
	root := t.TempDir()
	isolateUserRoster(t)
	// The greenfield full recipe is default-out for the roster, so the first
	// install leaves no artifact; the live profile then opts in.
	seamInstallInto(t, root)
	writeProfile(t, root, "profile: supervised\ncapabilities:\n  - core/review-roster\n")
	if rosterArtifactExists(root) {
		t.Fatalf("fixture: the full recipe must not render the roster artifact")
	}
	t.Cleanup(func() { installFl = newInstallFlags() })
	run := func(dry bool) string {
		t.Helper()
		installFl = newInstallFlags()
		installFl.target = root
		installFl.dryRun = dry
		cmd, buf := newOutCmd()
		if err := runInstall(cmd, []string{}); err != nil {
			t.Fatalf("install (dry-run=%v): %v\n%s", dry, err, buf.String())
		}
		return buf.String()
	}
	preview := []string{
		"review roster: compiled -> " + resolver.RosterArtifactRelPath,
		"role=r2_contract_data[shipped]",
		"order=10[shipped]",
		"commit-reviewer-e (inactive[shipped], tier premium)",
	}
	dry := run(true)
	for _, want := range preview {
		if !strings.Contains(dry, want) {
			t.Errorf("install --dry-run must print %q; got:\n%s", want, dry)
		}
	}
	if rosterArtifactExists(root) {
		t.Errorf("install --dry-run must not write the artifact")
	}
	out := run(false)
	if !strings.Contains(out, preview[0]) || !rosterArtifactExists(root) {
		t.Errorf("a live install must print the roster preview and land the artifact:\n%s", out)
	}
}

// TestSeamRoster_InvalidModeFailsClosed (H2, N9) pins the one mode path that
// used to be a silent bypass. A misspelt review_roster.mode fails PROFILE
// validation, and the capability reader degrades the selection to baseline
// (the documented malformed-profile convention) — which used to leave the
// compiler bypassed and `update` silently green on a roster the operator
// believes is configured. The roster seam now claims its own key: `update`
// hard-fails naming the profile path and the offending value, writes no
// artifact, and compiles again once the value is fixed.
func TestSeamRoster_InvalidModeFailsClosed(t *testing.T) {
	root := t.TempDir()
	isolateUserRoster(t)
	seamInstallInto(t, root)
	writeProfile(t, root, "profile: supervised\ncapabilities:\n  - core/review-roster\nreview_roster:\n  mode: somtimes\n")
	out, err := seamUpdateOut(t, root)
	if err == nil {
		t.Fatalf("update must hard-fail on an invalid review_roster.mode (it used to degrade to baseline and skip the roster):\n%s", out)
	}
	for _, want := range []string{harnessProfileName, `review_roster.mode "somtimes"`, "disabled | inherit | repo-only"} {
		if !strings.Contains(err.Error(), want) {
			t.Errorf("the error must name %q; got: %v", want, err)
		}
	}
	if strings.Contains(out, "review roster: compiled") || rosterArtifactExists(root) {
		t.Fatalf("a refused render must neither preview nor write the roster:\n%s", out)
	}
	// doctor reports the same problem against the armed-schema check.
	section := doctorSection(seamDoctorOut(t, root), "armed-schema")
	if !strings.Contains(section, "review_roster.mode") || !strings.Contains(section, "somtimes") {
		t.Errorf("doctor must report the invalid mode; armed-schema section:\n%s", section)
	}
	// Control: a valid mode compiles.
	writeProfile(t, root, "profile: supervised\ncapabilities:\n  - core/review-roster\nreview_roster:\n  mode: repo-only\n")
	if out, err := seamUpdateOut(t, root); err != nil || !rosterArtifactExists(root) {
		t.Fatalf("control: a valid mode must compile: %v\n%s", err, out)
	}
	if d := readRosterArtifact(t, root); !d.Roster.Compiled || d.Roster.Mode != "repo-only" {
		t.Errorf("control: the artifact must be compiled in repo-only mode: %+v", d.Roster)
	}
}

// TestSeamRoster_DeregistersRemovedDeclaredSeat (H2) pins managed
// de-registration (Decision 2): when a declared slot leaves the declaration
// file, the next `update` removes its managed agent registration — the agent
// block, the orchestrator's delegate edge, and the artifact seat — while the
// seats that stay are untouched. It never deletes operator files: the
// removed seat's legacy selector under the preserved .local/ tree survives
// byte-for-byte.
func TestSeamRoster_DeregistersRemovedDeclaredSeat(t *testing.T) {
	root := t.TempDir()
	isolateUserRoster(t)
	// Seat d is held out so both declared seats fit the five-seat fence:
	// 3 active shipped seats + 2 declared = 5.
	const both = `{ "reviewers": { "commit-reviewer-d": { "active": false }, "commit-reviewer-sec-audit": {}, "commit-reviewer-perf-lens": {} } }` + "\n"
	const one = `{ "reviewers": { "commit-reviewer-d": { "active": false }, "commit-reviewer-perf-lens": {} } }` + "\n"
	writeRepoRoster(t, root, both)
	adoptRoster(t, root, "", "")

	blocks := readAgentBlocks(t, root)
	for _, id := range []string{"commit-reviewer-sec-audit", "commit-reviewer-perf-lens"} {
		mustBlock(t, blocks, id)
		if mustBlock(t, blocks, "commit-reviewer").Permission.Task[id] != "allow" {
			t.Fatalf("fixture guard: commit-reviewer must delegate to %s", id)
		}
	}
	// The removed seat's selector (seeded empty because the seat is
	// unresolved and no fallback is selected) is the operator-owned file
	// de-registration must leave alone.
	removedSel := selectorPath(root, "commit-reviewer-sec-audit")
	const keptBytes = "operator-chosen\n"
	if err := os.WriteFile(removedSel, []byte(keptBytes), 0o644); err != nil {
		t.Fatalf("write the removed seat's selector: %v", err)
	}
	before := readRosterBytes(t, root)
	if !bytes.Contains(before, []byte(`"commit-reviewer-sec-audit"`)) {
		t.Fatalf("fixture guard: the artifact must list the seat before removal")
	}

	writeRepoRoster(t, root, one)
	if out, err := seamUpdateOut(t, root); err != nil {
		t.Fatalf("update after removing the seat: %v\n%s", err, out)
	}

	// The managed registration is gone, by FULL id.
	raw, err := os.ReadFile(filepath.Join(root, "opencode.jsonc"))
	if err != nil {
		t.Fatalf("read opencode.jsonc: %v", err)
	}
	if strings.Contains(string(raw), "commit-reviewer-sec-audit") {
		t.Errorf("the removed seat must leave the rendered config (agent block AND delegate edge):\n%s", raw)
	}
	blocks = readAgentBlocks(t, root)
	if _, ok := blocks["commit-reviewer-sec-audit"]; ok {
		t.Errorf("the removed seat must no longer be registered")
	}
	orchestrator := mustBlock(t, blocks, "commit-reviewer")
	if _, ok := orchestrator.Permission.Task["commit-reviewer-sec-audit"]; ok {
		t.Errorf("the delegate edge to the removed seat must be gone: %v", orchestrator.Permission.Task)
	}
	// The seat that stays is untouched.
	kept := mustBlock(t, blocks, "commit-reviewer-perf-lens")
	if kept.Prompt != sharedLeafPromptRef || orchestrator.Permission.Task["commit-reviewer-perf-lens"] != "allow" {
		t.Errorf("the seat that stays must keep its registration and delegate edge: %+v / %v", kept, orchestrator.Permission.Task)
	}
	after := readRosterBytes(t, root)
	if bytes.Contains(after, []byte(`"commit-reviewer-sec-audit"`)) {
		t.Errorf("the artifact must drop the removed seat everywhere")
	}
	d := readRosterArtifact(t, root)
	if d.Roster.ActiveCount != 4 {
		t.Errorf("3 shipped + 1 remaining declared = 4 active; got %d", d.Roster.ActiveCount)
	}
	if s := rosterSeat(t, d, "commit-reviewer-perf-lens"); !s.Declared || !s.Active {
		t.Errorf("the remaining declared seat must stay: %+v", s)
	}
	// Operator files are never deleted.
	if got, err := os.ReadFile(removedSel); err != nil || string(got) != keptBytes {
		t.Errorf("de-registration must never delete the removed seat's .local selector; got %q, %v", got, err)
	}
	// The tree is coherent afterwards: no dangling reference, no drift.
	doc := seamDoctorOut(t, root)
	if section := doctorSection(doc, "managed-drift"); !strings.Contains(section, "in sync") || strings.Contains(section, "FAIL") {
		t.Errorf("doctor must be clean after de-registration; managed-drift section:\n%s", section)
	}
	assertAgentModelRefsResolve(t, root)
}

// TestSeamRoster_DeselectingResetsStaleCompiledArtifact (H2) pins the
// stale-artifact handling. Both review consumers dispatch whatever the
// artifact names while it says `roster.compiled: true`, so a compiled roster
// that outlives its capability must not stay live: once core/review-roster is
// deselected — or the profile disables the mode — `update` restores the
// uncompiled corpus placeholder through the normal managed path. A dry-run
// previews the overwrite without writing; doctor reports the drift before
// the reset and is clean after it; a second update is a no-op.
func TestSeamRoster_DeselectingResetsStaleCompiledArtifact(t *testing.T) {
	placeholder, err := corpus.CoreFS.ReadFile(corpus.CoreDir + "/" + resolver.RosterArtifactRelPath)
	if err != nil {
		t.Fatalf("read the corpus placeholder: %v", err)
	}
	for _, tc := range []struct{ name, profile string }{
		{"capability deselected", "profile: supervised\ncapabilities: [core/debate]\n"},
		{"mode disabled with the capability unselected", "profile: supervised\ncapabilities: [core/debate]\nreview_roster:\n  mode: disabled\n"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			root := t.TempDir()
			isolateUserRoster(t)
			writeRepoRoster(t, root, `{ "reviewers": { "commit-reviewer-sec-audit": {} } }`+"\n")
			adoptRoster(t, root, "", "")
			compiled := readRosterBytes(t, root)
			if !readRosterArtifact(t, root).Roster.Compiled || bytes.Equal(compiled, placeholder) {
				t.Fatalf("fixture guard: the artifact must be a compiled roster")
			}
			writeProfile(t, root, tc.profile)

			// doctor sees the stale artifact as drift BEFORE any update.
			if section := doctorSection(seamDoctorOut(t, root), "managed-drift"); !strings.Contains(section, "FAIL") || !strings.Contains(section, resolver.RosterArtifactRelPath) {
				t.Errorf("doctor must FAIL managed-drift on the stale compiled artifact and name it; section:\n%s", section)
			}

			// Dry-run: the overwrite is previewed, nothing is written.
			withDryRun(t, true)
			var err error
			var dry string
			stderr := captureStderr(t, func() { dry, err = seamUpdateOut(t, root) })
			withDryRun(t, false)
			if err != nil {
				t.Fatalf("dry-run: %v\n%s", err, dry)
			}
			if !strings.Contains(dry, resolver.RosterArtifactRelPath) {
				t.Errorf("the dry-run plan must list the stale artifact as an overwrite:\n%s", dry)
			}
			if !strings.Contains(stderr, "holds a compiled roster") || !strings.Contains(stderr, resolver.RosterArtifactRelPath) {
				t.Errorf("the dry-run must explain the reset; stderr:\n%s", stderr)
			}
			if got := readRosterBytes(t, root); !bytes.Equal(got, compiled) {
				t.Fatalf("dry-run must not write the artifact")
			}

			// Live: the placeholder is restored byte-for-byte, and the
			// declared seat's managed registration leaves with it.
			stderr = captureStderr(t, func() { _, err = seamUpdateOut(t, root) })
			if err != nil {
				t.Fatalf("update: %v\n%s", err, stderr)
			}
			if got := readRosterBytes(t, root); !bytes.Equal(got, placeholder) {
				t.Errorf("update must restore the uncompiled corpus placeholder over the stale compiled roster")
			}
			if d := readRosterArtifact(t, root); d.Roster.Compiled {
				t.Errorf("the restored artifact must be uncompiled")
			}
			if !strings.Contains(stderr, "holds a compiled roster") {
				t.Errorf("the live update must explain the reset; stderr:\n%s", stderr)
			}
			if _, ok := readAgentBlocks(t, root)["commit-reviewer-sec-audit"]; ok {
				t.Errorf("the declared seat must be de-registered with its compiler")
			}
			if strings.Contains(stderr, "review roster: compiled") {
				t.Errorf("a bypassed compiler must print no roster preview; stderr:\n%s", stderr)
			}

			// Steady state: the placeholder is inactive residue — a second
			// update neither rewrites nor mentions it, and doctor is clean.
			before := readRosterBytes(t, root)
			stderr = captureStderr(t, func() { _, err = seamUpdateOut(t, root) })
			if err != nil {
				t.Fatalf("second update: %v\n%s", err, stderr)
			}
			if strings.Contains(stderr, "holds a compiled roster") {
				t.Errorf("the reset is one-shot: an uncompiled artifact is not stale; stderr:\n%s", stderr)
			}
			if got := readRosterBytes(t, root); !bytes.Equal(got, before) {
				t.Errorf("the placeholder must be left untouched once restored")
			}
			if section := doctorSection(seamDoctorOut(t, root), "managed-drift"); !strings.Contains(section, "in sync") || strings.Contains(section, "FAIL") {
				t.Errorf("doctor must be clean after the reset; managed-drift section:\n%s", section)
			}

			// Re-enabling the capability recompiles over the placeholder.
			writeProfile(t, root, "profile: supervised\ncapabilities:\n  - core/review-roster\n")
			if out, err := seamUpdateOut(t, root); err != nil || !readRosterArtifact(t, root).Roster.Compiled {
				t.Fatalf("re-enabling the capability must recompile: %v\n%s", err, out)
			}
		})
	}
}

// TestSeamRoster_NeverOptedInWritesNoArtifact is the zero-config half of the
// stale-artifact handling: an install that never opted in has no compiled
// artifact, so re-including the placeholder is never triggered — the artifact
// path is neither rendered nor mentioned, on update and dry-run alike.
func TestSeamRoster_NeverOptedInWritesNoArtifact(t *testing.T) {
	root := t.TempDir()
	isolateUserRoster(t)
	seamInstallInto(t, root)
	if rosterArtifactExists(root) {
		t.Fatalf("fixture guard: a never-opted-in install has no artifact")
	}
	var err error
	stderr := captureStderr(t, func() { _, err = seamUpdateOut(t, root) })
	if err != nil {
		t.Fatalf("update: %v\n%s", err, stderr)
	}
	if strings.Contains(stderr, "holds a compiled roster") || rosterArtifactExists(root) {
		t.Fatalf("a never-opted-in install must stay artifact-free and unmentioned; stderr:\n%s", stderr)
	}
	if staleCompiledRoster(root) {
		t.Fatalf("an absent artifact is never stale")
	}
	// A planted UNCOMPILED placeholder is residue, not a stale roster: it
	// is left byte-identical and never mentioned.
	placeholder, err := corpus.CoreFS.ReadFile(corpus.CoreDir + "/" + resolver.RosterArtifactRelPath)
	if err != nil {
		t.Fatalf("read the corpus placeholder: %v", err)
	}
	p := filepath.Join(root, filepath.FromSlash(resolver.RosterArtifactRelPath))
	if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
		t.Fatalf("mkdir: %v", err)
	}
	if err := os.WriteFile(p, placeholder, 0o644); err != nil {
		t.Fatalf("plant the placeholder: %v", err)
	}
	if staleCompiledRoster(root) {
		t.Fatalf("the uncompiled placeholder is not a stale compiled roster")
	}
	stderr = captureStderr(t, func() { _, err = seamUpdateOut(t, root) })
	if err != nil {
		t.Fatalf("update beside the placeholder: %v\n%s", err, stderr)
	}
	if strings.Contains(stderr, "holds a compiled roster") {
		t.Errorf("an uncompiled placeholder must not trigger the reset; stderr:\n%s", stderr)
	}
	if got, _ := os.ReadFile(p); !bytes.Equal(got, placeholder) {
		t.Errorf("update must leave the inactive placeholder untouched")
	}
	// An unparseable file at the path is not PROVABLY compiled either.
	if err := os.WriteFile(p, []byte("{not json"), 0o644); err != nil {
		t.Fatalf("plant a broken file: %v", err)
	}
	if staleCompiledRoster(root) {
		t.Fatalf("an unparseable artifact is never treated as a stale compiled roster")
	}
}

// ── fourth fix pass: what `update` really does with a broken entry at the
//    artifact path — the facts every roster remedy is worded from
//    (rosterArtifactRemedy) ────────────────────────────────────────────────

// artifactSnapshot describes the entry at the artifact path so a test can
// prove `update` left it exactly as it was: the bytes of a readable file, or
// the kind and mode of an entry nobody can read.
func artifactSnapshot(t *testing.T, root string) string {
	t.Helper()
	raw, entry, info, err := readRosterArtifactEntry(root)
	switch {
	case entry == rosterArtifactAbsent:
		return "absent"
	case entry == rosterArtifactNotRegular:
		return fmt.Sprintf("%s mode=%v", fileKind(info), info.Mode())
	case err != nil:
		var mode os.FileMode
		if li, lerr := os.Lstat(rosterArtifactPath(root)); lerr == nil {
			mode = li.Mode()
		}
		return fmt.Sprintf("unreadable mode=%v (%v)", mode, err)
	}
	return string(raw)
}

// With the compiler SELECTED the artifact path is rendered: a regular file
// is rewritten, an unparseable one included. A directory is never written
// over — `update` refuses before any write (the apply's destination
// preflight), naming the path and the kind, and the entry stays exactly as it
// was. A file `update` cannot open is never written over either — there the
// live write fails and update reports the run incomplete.
func TestSeamRoster_UpdateNeverWritesOverADirectoryOrAnUnreadableFile(t *testing.T) {
	const incomplete = "incomplete: one or more live writes failed"
	t.Run("a directory at the path", func(t *testing.T) {
		root := t.TempDir()
		isolateUserRoster(t)
		adoptRoster(t, root, "", "")
		convergeRoster(t, root)
		replaceArtifactWithDirectory(t, root)
		before := artifactSnapshot(t, root)
		tree := harnessTreeDigest(t, root)

		out, err := seamUpdateOut(t, root)
		if err == nil {
			t.Fatalf("update must refuse over a directory at the artifact path; output:\n%s", out)
		}
		for _, want := range []string{resolver.RosterArtifactRelPath + " is a directory, not a regular file", "nothing was written", "Remove or move it aside by hand"} {
			if !strings.Contains(err.Error(), want) {
				t.Errorf("the refusal must state %q; got %v", want, err)
			}
		}
		if after := artifactSnapshot(t, root); after != before {
			t.Errorf("the directory must be left in place; before %q, after %q", before, after)
		}
		if got := harnessTreeDigest(t, root); got != tree {
			t.Errorf("a refused update must write nothing; the managed trees' digest was %s and is now %s", tree, got)
		}
	})
	t.Run("an unreadable file", func(t *testing.T) {
		if os.Geteuid() == 0 {
			t.Skip("permission bits do not restrict root; the directory case covers the write update cannot make")
		}
		root := t.TempDir()
		isolateUserRoster(t)
		adoptRoster(t, root, "", "")
		convergeRoster(t, root)
		p := rosterArtifactPath(root)
		if err := os.Chmod(p, 0o000); err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { _ = os.Chmod(p, 0o644) })
		before := artifactSnapshot(t, root)

		out, err := seamUpdateOut(t, root)
		if err != nil {
			t.Fatalf("update: %v\n%s", err, out)
		}
		if !strings.Contains(out, incomplete) {
			t.Errorf("update must report that the write over the unreadable file failed; output:\n%s", out)
		}
		if after := artifactSnapshot(t, root); after != before {
			t.Errorf("the unreadable file must be left in place; before %q, after %q", before, after)
		}
	})
	t.Run("control: an unparseable regular file is rewritten", func(t *testing.T) {
		root := t.TempDir()
		isolateUserRoster(t)
		adoptRoster(t, root, "", "")
		convergeRoster(t, root)
		if err := os.WriteFile(rosterArtifactPath(root), []byte("{not json"), 0o644); err != nil {
			t.Fatal(err)
		}
		out, err := seamUpdateOut(t, root)
		if err != nil {
			t.Fatalf("update: %v\n%s", err, out)
		}
		if strings.Contains(out, incomplete) {
			t.Errorf("a regular file is writable; update must not report a failed write:\n%s", out)
		}
		if !readRosterArtifact(t, root).Roster.Compiled {
			t.Errorf("update must have rewritten the unparseable file with a fresh compile")
		}
	})
}

// With the compiler DESELECTED only a well-formed compiled artifact is reset
// (TestSeamRoster_DeselectingResetsStaleCompiledArtifact). An unparseable
// document, a directory and an unreadable file are inactive residue: `update`
// leaves each untouched — it neither fails, nor reports the stale reset — so
// no diagnostic may prescribe it as the remedy for them.
func TestSeamRoster_DeselectedCompilerLeavesABrokenArtifactUntouched(t *testing.T) {
	for name, plant := range map[string]func(t *testing.T, root string){
		"an unparseable document": func(t *testing.T, root string) {
			if err := os.WriteFile(rosterArtifactPath(root), []byte("{not json"), 0o644); err != nil {
				t.Fatal(err)
			}
		},
		"a directory at the path": func(t *testing.T, root string) { replaceArtifactWithDirectory(t, root) },
		"an unreadable file": func(t *testing.T, root string) {
			if os.Geteuid() == 0 {
				t.Skip("permission bits do not restrict root; the directory case covers the unreadable entry")
			}
			p := rosterArtifactPath(root)
			if err := os.Chmod(p, 0o000); err != nil {
				t.Fatal(err)
			}
			t.Cleanup(func() { _ = os.Chmod(p, 0o644) })
		},
	} {
		t.Run(name, func(t *testing.T) {
			root := staleRosterRoot(t)
			plant(t, root)
			if staleCompiledRoster(root) {
				t.Fatalf("fixture guard: a broken artifact is not a stale compiled roster")
			}
			before := artifactSnapshot(t, root)

			var err error
			var out string
			stderr := captureStderr(t, func() { out, err = seamUpdateOut(t, root) })
			if err != nil {
				t.Fatalf("update beside a broken artifact: %v\n%s", err, out)
			}
			if strings.Contains(out, "incomplete: one or more live writes failed") {
				t.Errorf("update must not try to write an inactive path:\n%s", out)
			}
			if strings.Contains(stderr, "holds a compiled roster") {
				t.Errorf("update must not report a stale reset beside a broken artifact; stderr:\n%s", stderr)
			}
			if after := artifactSnapshot(t, root); after != before {
				t.Errorf("update must leave the broken artifact untouched; before %q, after %q", before, after)
			}
		})
	}
}

// TestSeamRoster_SameSuffixSeatsRegisterAndAttributeByFullID (H2, N10) is
// the seam half of the attribution lift: two declared seats that share their
// last id segment compile (the compile-time uniqueness gate is gone), each
// becomes its OWN registered agent with its own delegate edge, and the
// artifact names both by FULL id wherever a consumer reads a seat. The
// reference loader keys its results by those same full ids
// (tier_cascade_test.py, CompiledRosterTest).
func TestSeamRoster_SameSuffixSeatsRegisterAndAttributeByFullID(t *testing.T) {
	root := t.TempDir()
	isolateUserRoster(t)
	writeRepoRoster(t, root, `{ "reviewers": {
		"commit-reviewer-c": { "active": false }, "commit-reviewer-d": { "active": false },
		"commit-reviewer-sec-audit": { "model": "provider/model-sec" },
		"commit-reviewer-perf-audit": { "model": "provider/model-perf" }
	} }`+"\n")
	out := adoptRoster(t, root, "", "")

	blocks := readAgentBlocks(t, root)
	sec, perf := mustBlock(t, blocks, "commit-reviewer-sec-audit"), mustBlock(t, blocks, "commit-reviewer-perf-audit")
	leaf := mustBlock(t, blocks, "commit-reviewer-a")
	for id, seat := range map[string]agentBlock{"commit-reviewer-sec-audit": sec, "commit-reviewer-perf-audit": perf} {
		if seat.Prompt != sharedLeafPromptRef || seat.Mode != "subagent" || !seat.Hidden {
			t.Errorf("seat %s must be a registered hidden subagent on the shared leaf prompt: %+v", id, seat)
		}
		if seat.Permission.Task["*"] != "deny" {
			t.Errorf("seat %s must be a deny-all leaf: %+v", id, seat.Permission.Task)
		}
		if mustBlock(t, blocks, "commit-reviewer").Permission.Task[id] != "allow" {
			t.Errorf("commit-reviewer must carry a delegate edge to seat %s by its FULL id", id)
		}
	}
	// The two seats are distinct agents with their own bindings: identity is
	// never derived from the shared "audit" segment.
	if string(sec.Model) != `"provider/model-sec"` || string(perf.Model) != `"provider/model-perf"` {
		t.Errorf("each same-suffix seat must keep its own model binding: sec=%s perf=%s", sec.Model, perf.Model)
	}
	if sec.Description == perf.Description || sec.Description == leaf.Description {
		t.Errorf("each same-suffix seat must carry its own description: %q / %q", sec.Description, perf.Description)
	}

	d := readRosterArtifact(t, root)
	if d.Roster.ActiveCount != 4 {
		t.Errorf("4 shipped - 2 inactive + 2 declared = 4 active; got %d", d.Roster.ActiveCount)
	}
	// Full-ID attribution everywhere a consumer reads: the tier leaves (in
	// rank order) and panel.leaf_roles.
	wantLeaves := []string{"commit-reviewer-a", "commit-reviewer-b", "commit-reviewer-perf-audit", "commit-reviewer-sec-audit"}
	if len(d.Tiers) != 1 || strings.Join(d.Tiers[0].Leaves, ",") != strings.Join(wantLeaves, ",") {
		t.Errorf("the free tier must list both seats by FULL id in rank order; got %+v", d.Tiers)
	}
	raw := readRosterBytes(t, root)
	for _, id := range []string{"commit-reviewer-sec-audit", "commit-reviewer-perf-audit"} {
		if !strings.Contains(string(raw), `"`+id+`": {`) {
			t.Errorf("panel.leaf_roles must carry an entry keyed by the full id %s", id)
		}
	}
	for _, want := range []string{
		"commit-reviewer-perf-audit (active[default], tier free, declared)",
		"commit-reviewer-sec-audit (active[default], tier free, declared)",
	} {
		if !strings.Contains(out, want) {
			t.Errorf("the preview must list each seat under its full id:\n%s", out)
		}
	}
	// The rendered roster loads in the reference loader keyed by full id.
	assertLoaderKeysByFullID(t, root, wantLeaves)

	// doctor is clean with the pair registered.
	if section := doctorSection(seamDoctorOut(t, root), "managed-drift"); !strings.Contains(section, "in sync") || strings.Contains(section, "FAIL") {
		t.Errorf("doctor must re-render the two-seat roster like-for-like; managed-drift section:\n%s", section)
	}
}

// assertLoaderKeysByFullID runs the reference loader (the rendered
// tier_cascade.py) over the rendered artifact and asserts that
// run_cascade keys its per-leaf results by the FULL leaf ids, with no
// collision between same-suffix seats. It is skipped (explicitly) when no
// python3 is on PATH; tier_cascade_test.py pins the same contract on both
// twins independently.
//
// The loader's model preflight needs a non-empty model file for every ACTIVE
// leaf bound to a selector, so the helper seeds the still-empty ones. A
// non-empty selector is a real compile input (the artifact then records a
// `selector` binding instead of `unresolved`), so the fixture is rendered
// ONCE MORE before the loader runs — otherwise the artifact would rightly
// read as drifted against the inputs.
func assertLoaderKeysByFullID(t *testing.T, root string, activeLeaves []string) {
	t.Helper()
	python, err := exec.LookPath("python3")
	if err != nil {
		t.Skip("python3 not on PATH — cannot drive the reference loader (tier_cascade_test.py covers the contract)")
	}
	for _, leaf := range activeLeaves {
		if sel := selectorPath(root, leaf); fileExists(sel) && fileSize(sel) == 0 {
			if err := os.WriteFile(sel, []byte("stub-model\n"), 0o644); err != nil {
				t.Fatalf("seed the selector of %s: %v", leaf, err)
			}
		}
	}
	if out, err := seamUpdateOut(t, root); err != nil {
		t.Fatalf("re-render after seeding the selectors: %v\n%s", err, out)
	}
	loader := filepath.Join(root, ".opencode", "sys-scripts", "tier_cascade.py")
	if _, err := os.Stat(loader); err != nil {
		t.Fatalf("the rendered reference loader must exist: %v", err)
	}
	prog := "import json,sys\nsys.path.insert(0,sys.argv[1])\nimport tier_cascade as tc\ncfg=tc.CascadeConfig.from_file(sys.argv[2])\nres=tc.run_cascade(cfg,{lf:tc.LeafResult(leaf_key=lf,verdict=tc.Verdict.APPROVE,confidence=tc.Confidence.HIGH,risk=tc.Risk.LOW) for lf in tc.active_leaves(cfg)},repo_root=sys.argv[3])\nprint(json.dumps(sorted(res.leaf_results)))\n"
	// The artifact path is passed as the loader's base_path: from_file then auto-detects the compiled roster beside it (same file name).
	cmd := exec.Command(python, "-c", prog, filepath.Dir(loader), filepath.Join(root, filepath.FromSlash(resolver.RosterArtifactRelPath)), root)
	outBytes, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("reference loader run failed: %v\n%s", err, outBytes)
	}
	var keys []string
	if err := json.Unmarshal(bytes.TrimSpace(outBytes), &keys); err != nil {
		t.Fatalf("reference loader printed no key list: %v\n%s", err, outBytes)
	}
	want := make([]string, 0, len(activeLeaves))
	for _, leaf := range activeLeaves {
		want = append(want, "tier1_"+leaf)
	}
	if strings.Join(keys, ",") != strings.Join(want, ",") {
		t.Errorf("the reference loader must key leaf_results by FULL leaf id; got %v, want %v", keys, want)
	}
}

func fileSize(p string) int64 {
	info, err := os.Stat(p)
	if err != nil {
		return -1
	}
	return info.Size()
}

// TestSeamRoster_ProfileDefectOutsideRosterReportsTheRealSchemaError (H2
// diagnostics) pins the advisory: a profile that lists core/review-roster with
// a VALID review_roster block but is invalid ELSEWHERE degrades the whole
// capability selection to baseline (the documented malformed-profile
// convention), so the activation check used to report "capability
// core/review-roster is not selected" — misleading, because the capability IS
// listed and the operator would be told to add it. `update` and doctor must
// report the real schema error instead, and nothing may be compiled.
func TestSeamRoster_ProfileDefectOutsideRosterReportsTheRealSchemaError(t *testing.T) {
	root := t.TempDir()
	isolateUserRoster(t)
	seamInstallInto(t, root)
	writeProfile(t, root, "profile: bogus\ncapabilities:\n  - core/review-roster\nreview_roster:\n  mode: inherit\n")

	out, err := seamUpdateOut(t, root)
	if err == nil {
		t.Fatalf("update must hard-fail on a profile that is invalid outside review_roster:\n%s", out)
	}
	for _, want := range []string{"is invalid outside review_roster", harnessProfileName, `invalid profile "bogus"`, "degrades the whole capability selection to baseline"} {
		if !strings.Contains(err.Error(), want) {
			t.Errorf("the error must name %q; got: %v", want, err)
		}
	}
	if strings.Contains(err.Error(), "is not selected") {
		t.Errorf("the error must not claim the listed capability is not selected; got: %v", err)
	}
	if rosterArtifactExists(root) {
		t.Errorf("a refused render must write no artifact")
	}

	// doctor reports the same defect as the roster's own (the section FAILs
	// with the schema error, never with the misleading activation message).
	section := doctorSection(seamDoctorOut(t, root), "review-roster")
	for _, want := range []string{"FAIL", "cannot be compiled on this machine", "is invalid outside review_roster", `invalid profile "bogus"`} {
		if !strings.Contains(section, want) {
			t.Errorf("doctor's review-roster section must contain %q; section:\n%s", want, section)
		}
	}
	if strings.Contains(section, "is not selected") {
		t.Errorf("doctor must not claim the listed capability is not selected; section:\n%s", section)
	}

	// Control: the same profile with the defect fixed compiles.
	writeProfile(t, root, "profile: supervised\ncapabilities:\n  - core/review-roster\nreview_roster:\n  mode: inherit\n")
	if out, err := seamUpdateOut(t, root); err != nil || !rosterArtifactExists(root) {
		t.Fatalf("control: a valid profile must compile: %v\n%s", err, out)
	}
}

// The artifact reader classifies a symbolic link at the artifact path the way
// the reference loader's Path.is_file() does: only ENOENT is absence.
//
//   - a loop: os.Stat fails with ELOOP — one of the errnos is_file() ignores —
//     so the entry is the non-regular class (a live review skips it) and the
//     stat error travels with it: never "absent, no error";
//   - a dangling link: ENOENT — absent, no error (nothing is there);
//   - a link to a regular file: read as that file (control);
//   - a link whose target cannot be stat'ed for any other reason (EACCES):
//     the file class carrying the stat error — the unreadable-file path doctor
//     and guide already take.
func TestRosterReaders_SymlinkAtTheArtifactPath(t *testing.T) {
	root := t.TempDir()
	isolateUserRoster(t)
	adoptRoster(t, root, "", "")
	p := rosterArtifactPath(root)
	compiled := readRosterBytes(t, root)

	t.Run("a loop", func(t *testing.T) {
		// A link whose target is its own name is a loop. (The target is
		// resolved relative to the link's directory, so it must be the bare
		// name, never the repo-relative path.)
		replaceArtifactWithSymlink(t, root, filepath.Base(resolver.RosterArtifactRelPath))
		raw, entry, info, err := readRosterArtifactEntry(root)
		if raw != nil || entry != rosterArtifactNotRegular || !errors.Is(err, syscall.ELOOP) {
			t.Errorf("readRosterArtifactEntry = (%d bytes, %v, %v, %v), want (0, %v, the link, ELOOP)", len(raw), entry, fileKind(info), err, rosterArtifactNotRegular)
		}
		if info == nil || info.Mode()&os.ModeSymlink == 0 {
			t.Errorf("info must describe the link itself, got %v", info)
		}
		if staleCompiledRoster(root) {
			t.Errorf("a loop is never a stale compiled roster")
		}
	})
	t.Run("a dangling link", func(t *testing.T) {
		replaceArtifactWithSymlink(t, root, "no-such-roster.json")
		raw, entry, info, err := readRosterArtifactEntry(root)
		if raw != nil || entry != rosterArtifactAbsent || info != nil || err != nil {
			t.Errorf("readRosterArtifactEntry = (%d bytes, %v, %v, %v), want absent, nothing read, no error", len(raw), entry, info, err)
		}
	})
	t.Run("a link to the compiled roster (control)", func(t *testing.T) {
		// The compiled roster is put back, moved beside its path, and linked
		// back: the reader follows the link and reads the compiled roster.
		if err := os.Remove(p); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(p, compiled, 0o644); err != nil {
			t.Fatal(err)
		}
		moved := p + ".moved"
		if err := os.Rename(p, moved); err != nil {
			t.Fatal(err)
		}
		symlinkAt(t, p, moved)
		raw, entry, info, err := readRosterArtifactEntry(root)
		if err != nil || entry != rosterArtifactFile || info != nil || !bytes.Equal(raw, compiled) {
			t.Errorf("readRosterArtifactEntry = (%d bytes, %v, %v, %v), want the compiled roster through the link (info nil, as for any regular file)", len(raw), entry, info, err)
		}
	})
	t.Run("a link to an inaccessible target", func(t *testing.T) {
		if os.Geteuid() == 0 {
			t.Skip("permission bits do not restrict root")
		}
		outside := t.TempDir()
		target := filepath.Join(outside, "target.json")
		if err := os.WriteFile(target, compiled, 0o644); err != nil {
			t.Fatal(err)
		}
		replaceArtifactWithSymlink(t, root, target)
		if err := os.Chmod(outside, 0o000); err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { _ = os.Chmod(outside, 0o755) })
		raw, entry, info, err := readRosterArtifactEntry(root)
		if raw != nil || entry != rosterArtifactFile || info != nil || !errors.Is(err, syscall.EACCES) {
			t.Errorf("readRosterArtifactEntry = (%d bytes, %v, %v, %v), want (0, %v, nil, EACCES)", len(raw), entry, info, err, rosterArtifactFile)
		}
	})
}
