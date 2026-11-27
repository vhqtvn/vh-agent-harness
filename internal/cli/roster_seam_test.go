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
	"os"
	"path/filepath"
	"strings"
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
// ARTIFACT (binding unresolved vs selector). The fallback capability is
// selected throughout, which also proves it changes nothing in H1: in both
// states opencode.jsonc carries the same {file:...} selector form. The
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

	// Shipped state 1: the selector is empty -> unresolved. In H1 that still
	// emits today's selector reference (the fallback changes no binding).
	seat := rosterSeat(t, readRosterArtifact(t, root), "commit-reviewer-a")
	if seat.Model.Binding != "unresolved" || seat.Sources["model"] != resolver.SourceRepo+resolver.SourceResetSuffix {
		t.Errorf("a repo reset with an empty selector must resolve to the shipped (unresolved) state: %+v", seat)
	}
	if got := string(mustBlock(t, readAgentBlocks(t, root), "commit-reviewer-a").Model); got != selectorRef {
		t.Errorf("fallback selected + reset + empty selector: seat a must keep today's selector binding in H1; got %s", got)
	}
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
// The warning's WORDING is part of the contract (S2): until the orchestrator
// reads the compiled roster, the legacy override REMAINS the live review
// input, so the warning must say so and must never advise removing it.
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
	// S2: the warning states the truth and gives no harmful advice.
	for _, want := range []string{
		"the compiler never reads and never writes that legacy override",
		"the compiled roster is not consumed by a live review yet",
		"REMAINS the live review input alongside the managed base",
		"keep it in place",
	} {
		if !strings.Contains(stderr, want) {
			t.Errorf("the legacy-override warning must state %q; stderr:\n%s", want, stderr)
		}
	}
	if strings.Contains(stderr, "remove the legacy override") {
		t.Errorf("until H2 the legacy override is the live review input: the warning must not advise removing it; stderr:\n%s", stderr)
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

// TestSeamRoster_InvalidModeDegradesToBypass (N9) pins the one mode path no
// test covered. A misspelt review_roster.mode fails PROFILE validation, so
// the capability reader degrades the selection to baseline (the documented
// malformed-profile convention) and the compiler is bypassed: it is neither
// activated nor asked to resolve a mode it cannot parse, and no artifact or
// preview is produced. `update` does not hard-fail on it; the error is not
// lost — doctor reports it against the armed-schema check.
func TestSeamRoster_InvalidModeDegradesToBypass(t *testing.T) {
	root := t.TempDir()
	isolateUserRoster(t)
	seamInstallInto(t, root)
	writeProfile(t, root, "profile: supervised\ncapabilities:\n  - core/review-roster\nreview_roster:\n  mode: somtimes\n")
	out, err := seamUpdateOut(t, root)
	if err != nil {
		t.Fatalf("update must not hard-fail on an invalid mode (the profile degrades to baseline):\n%s", out)
	}
	if strings.Contains(out, "review roster") || rosterArtifactExists(root) {
		t.Fatalf("the compiler must be bypassed when the mode fails profile validation:\n%s", out)
	}
	section := doctorSection(seamDoctorOut(t, root), "armed-schema")
	if !strings.Contains(section, "review_roster.mode") || !strings.Contains(section, "somtimes") {
		t.Errorf("doctor must report the invalid mode; armed-schema section:\n%s", section)
	}
}
