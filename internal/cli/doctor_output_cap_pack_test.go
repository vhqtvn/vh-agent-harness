package cli

// Tests for doctor check #29 output-cap-pack (detect-and-suggest for the
// overlay pack that carries the model-keyed output-token cap). The check is
// the SAFETY LAYER INFORMing: it DETECTS "a matching provider/model is
// configured but the pack is not in effect" and SUGGESTS the remedy; it never
// enables anything and never FAILs. Coverage:
//   - WARN exactly once on a project-level match with the pack deselected and
//     its plugin not installed (the crux), with the pack + remedy named, the
//     result HEALTHY, and NO value from provider options in the output;
//   - SKIP without naming the pack when nothing matches;
//   - SKIP (never WARN) when the pack is selected;
//   - WARN on a user-level-only provider, without printing a user path;
//   - an unparseable or non-regular config level is skipped, never a failure;
//   - {file:…} model references are never resolved or matched; odd shapes
//     neither panic nor produce a false positive;
//   - an installed-but-deselected plugin copy is INFO, never a misleading WARN:
//     a copy matching the shipped plugin is said to match it; any other entry
//     at the plugin path is called UNVERIFIED, never "loaded" or "in force";
//   - the pack's opt-out file silences the hint the way it turns the plugin's
//     policy off — for a regular file. A symbolic link is not followed (the
//     plugin's read would follow it), so it is UNASSESSED and the hint stays;
//   - a forged identifier (line break + tier token) is never echoed;
//   - never tierFail across every reachable branch;
//   - the match patterns mirror the embedded pack plugin's rule table;
//   - the core templates the workflow reads stay vendor-free.

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"syscall"
	"testing"

	"github.com/vhqtvn/vh-agent-harness/internal/overlay"
)

// outputCapSecretMarker is a DUMMY value planted in every slot a real config
// uses for credentials (provider options, model options, headers). It is the
// probe for the hard secret-safety requirement: no doctor surface — text or
// --json — may ever carry it.
const outputCapSecretMarker = "SECRET-MARKER-7f3a9c-do-not-print"

// The synthetic provider the fixtures declare (a DUMMY: no request is ever
// made to it). Its id hits the rule table's first pattern on its own.
const (
	outputCapCruxProviderID = "zai-coding-plan"
	outputCapCruxModelID    = "glm-5.4"
)

// outputCapResultLineRe matches the check's result line in a human doctor
// report: "    <name> <TIER> <detail>".
var outputCapResultLineRe = regexp.MustCompile(`(?m)^[ \t]*` + regexp.QuoteMeta(outputCapPackCheckName) +
	`[ \t]+(PASS|FAIL|WARN|SKIP|INFO)[ \t]+(.*?)[ \t]*$`)

type outputCapLine struct {
	tier   string
	detail string
}

// outputCapResultLines returns every result line the check printed (exactly
// one is the contract; a second would mean a detail carried a line break or a
// config-derived identifier forged one).
func outputCapResultLines(out string) []outputCapLine {
	ms := outputCapResultLineRe.FindAllStringSubmatch(out, -1)
	lines := make([]outputCapLine, 0, len(ms))
	for _, m := range ms {
		lines = append(lines, outputCapLine{tier: m[1], detail: m[2]})
	}
	return lines
}

// isolateUserOpencodeConfig points BOTH user-level OpenCode config roots at a
// throwaway dir: XDG_CONFIG_HOME (os.UserConfigDir -> <root>/opencode/
// opencode.json{,c}) and HOME (<root>/.opencode.json). TestMain isolates XDG
// for the whole package but NOT $HOME, so a test that must not see a real
// ~/.opencode.json sets it here. Returns the root.
func isolateUserOpencodeConfig(t *testing.T) string {
	t.Helper()
	root := isolateXDG(t)
	t.Setenv("HOME", root)
	return root
}

func writeFileUnder(t *testing.T, root, rel, body string) {
	t.Helper()
	abs := filepath.Join(root, filepath.FromSlash(rel))
	if err := os.MkdirAll(filepath.Dir(abs), 0o755); err != nil {
		t.Fatalf("mkdir for %s: %v", rel, err)
	}
	if err := os.WriteFile(abs, []byte(body), 0o644); err != nil {
		t.Fatalf("write %s: %v", rel, err)
	}
}

// outputCapProviderAppendJSON is an opencode-append.jsonc body declaring one
// provider with one model, carrying the secret marker in every credential
// slot. It is the drift-free way to put a provider into a seam fixture (see
// addOutputCapProviderPack).
func outputCapProviderAppendJSON(providerID, modelID string) string {
	return `{
  "provider": {
    "` + providerID + `": {
      "npm": "@ai-sdk/openai-compatible",
      "name": "Dummy provider ` + providerID + `",
      "options": {
        "apiKey": "` + outputCapSecretMarker + `-apiKey",
        "baseURL": "https://` + outputCapSecretMarker + `-host.invalid/v1",
        "headers": {"x-api-key": "` + outputCapSecretMarker + `-header"}
      },
      "models": {
        "` + modelID + `": {
          "id": "` + modelID + `",
          "name": "Dummy model ` + modelID + `",
          "options": {"apiKey": "` + outputCapSecretMarker + `-model"}
        }
      }
    }
  }
}`
}

// outputCapProviderConfigJSON is a whole opencode config (project or user
// level) declaring one provider with one model and the secret marker.
func outputCapProviderConfigJSON(providerID, modelID string) string {
	return `{
  "$schema": "https://opencode.ai/config.json",
  "provider": {
    "` + providerID + `": {
      "npm": "@ai-sdk/openai-compatible",
      "options": {
        "apiKey": "` + outputCapSecretMarker + `-apiKey",
        "baseURL": "https://` + outputCapSecretMarker + `-host.invalid/v1",
        "headers": {"x-api-key": "` + outputCapSecretMarker + `-header"}
      },
      "models": {
        "` + modelID + `": {
          "id": "` + modelID + `",
          "options": {"apiKey": "` + outputCapSecretMarker + `-model"}
        }
      }
    }
  }
}`
}

// addOutputCapProviderPack declares a provider in a seam install the
// drift-free way: a project-local overlay pack whose opencode-append.jsonc is
// deep-merged into the rendered (platform_managed) opencode.jsonc. Hand-editing
// that managed file would FAIL managed-drift and make the fixture UNHEALTHY
// for a reason unrelated to the check under test.
func addOutputCapProviderPack(t *testing.T, root, pack, appendBody string) {
	t.Helper()
	dir := filepath.Join(root, overlay.ProjectOverlaysSubdir, pack)
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatalf("mkdir project pack %s: %v", pack, err)
	}
	if err := os.WriteFile(filepath.Join(dir, "opencode-append.jsonc"), []byte(appendBody), 0o644); err != nil {
		t.Fatalf("write %s/opencode-append.jsonc: %v", pack, err)
	}
	live, err := os.ReadFile(filepath.Join(root, harnessProfileName))
	if err != nil {
		t.Fatalf("read profile: %v", err)
	}
	const bareOverlays = "overlays: []\n"
	if !strings.Contains(string(live), bareOverlays) {
		t.Fatalf("fixture: a --minimal install is expected to carry `overlays: []`;\nprofile:\n%s", live)
	}
	writeProfile(t, root, strings.Replace(string(live), bareOverlays, "overlays:\n  - "+pack+"\n", 1))
	if out, err := seamUpdateOut(t, root); err != nil {
		t.Fatalf("update with the provider pack: %v (out=%q)", err, out)
	}
}

// selectOutputCapPackInProfile lists the pack under `overlays:` in a
// --minimal install's profile WITHOUT running update (the "selected but not
// yet rendered" state).
func selectOutputCapPackInProfile(t *testing.T, root string) {
	t.Helper()
	live, err := os.ReadFile(filepath.Join(root, harnessProfileName))
	if err != nil {
		t.Fatalf("read profile: %v", err)
	}
	const bareOverlays = "overlays: []\n"
	if !strings.Contains(string(live), bareOverlays) {
		t.Fatalf("fixture: a --minimal install is expected to carry `overlays: []`;\nprofile:\n%s", live)
	}
	writeProfile(t, root, strings.Replace(string(live), bareOverlays, "overlays:\n  - "+zaiOutputCapPackName+"\n", 1))
}

// outputCapDoctorJSONRaw runs doctor --json in-process against root and
// returns the raw envelope text (doctorJSONOut parses it; the secret-safety
// probe must see the bytes a consumer would).
func outputCapDoctorJSONRaw(t *testing.T, root string) string {
	t.Helper()
	var raw string
	runWithCwd(t, root, func() {
		savedTarget, savedJSON := doctorTargetFlag, doctorJSONFlag
		t.Cleanup(func() { doctorTargetFlag, doctorJSONFlag = savedTarget, savedJSON })
		doctorTargetFlag, doctorJSONFlag = root, true
		cmd, buf := newOutCmd()
		_ = runDoctor(cmd, []string{})
		raw = buf.String()
	})
	return raw
}

// assertNoOutputCapSecret fails when out carries any part of the secret
// marker: doctor may print provider ids and model ids, never a value from
// provider options, raw config text, or a file's contents.
func assertNoOutputCapSecret(t *testing.T, label, out string) {
	t.Helper()
	if strings.Contains(out, "SECRET-MARKER") {
		t.Errorf("%s: doctor output carries a value planted in provider options (secret-safety violation):\n%s", label, out)
	}
}

// oneOutputCapLine asserts the check printed exactly one result line and
// returns it.
func oneOutputCapLine(t *testing.T, label, out string) outputCapLine {
	t.Helper()
	lines := outputCapResultLines(out)
	if len(lines) != 1 {
		t.Fatalf("%s: %s printed %d result line(s), want exactly 1:\n%s", label, outputCapPackCheckName, len(lines), out)
	}
	if strings.ContainsAny(lines[0].detail, "\r\n") {
		t.Fatalf("%s: the detail carries a line break: %q", label, lines[0].detail)
	}
	return lines[0]
}

// --- the crux: project-level match, pack deselected ------------------------------

// TestCheckOutputCapPackHint_ProjectMatchNotSelected_WarnsOnceHealthy is the
// crux: a matching provider in the PROJECT config + the pack not selected +
// its plugin not installed => exactly one WARN from this check, naming the
// pack and the remedy, with the matched ids (and nothing from provider
// options) — and doctor stays HEALTHY.
func TestCheckOutputCapPackHint_ProjectMatchNotSelected_WarnsOnceHealthy(t *testing.T) {
	root := t.TempDir()
	isolateUserOpencodeConfig(t)
	seamInstallMinimalInto(t, root) // the historical seed: pack NOT selected, plugin NOT installed
	addOutputCapProviderPack(t, root, "scratch-provider", outputCapProviderAppendJSON(outputCapCruxProviderID, outputCapCruxModelID))

	// Fixture preconditions (the state the WARN is defined for).
	if loadPackSelection(root).isSelected(root, zaiOutputCapPackName) {
		t.Fatalf("fixture: a --minimal install must leave %s unselected", zaiOutputCapPackName)
	}
	if liveExists(root, packOutputCapPluginRel) {
		t.Fatalf("fixture: the pack plugin must not be installed here")
	}

	out := seamDoctorOut(t, root)
	got := oneOutputCapLine(t, "text report", out)
	if got.tier != tierWarn {
		t.Fatalf("tier = %q, want WARN (detect-and-suggest); detail: %s", got.tier, got.detail)
	}
	// The WARN names the pack and every step of the remedy.
	for _, want := range []string{
		zaiOutputCapPackName,
		"overlays: [" + zaiOutputCapPackName + "]",
		harnessProfileName,
		"`vh-agent-harness update`",
		"restart opencode",
		outputCapOptOutRel,
	} {
		if !strings.Contains(got.detail, want) {
			t.Errorf("WARN detail must name %q; got: %s", want, got.detail)
		}
	}
	// It attributes the match to the project config by provider/model id ONLY.
	// The provider id alone hits the rule table, so it is the one identifier
	// named (every "<id>/<modelID>" key under it matches too); nothing from
	// the provider's options, and not even the model's own name, is echoed.
	if !strings.Contains(got.detail, "(project config: "+outputCapCruxProviderID+")") {
		t.Errorf("WARN detail must name the matched provider id under the project config; got: %s", got.detail)
	}
	if strings.Contains(got.detail, "Dummy model") {
		t.Errorf("WARN detail must not echo a model's display name; got: %s", got.detail)
	}
	assertNoOutputCapSecret(t, "text report", out)
	// The fallback sentence must not state an unconditional 32,000 bound.
	if !strings.Contains(got.detail, "OPENCODE_EXPERIMENTAL_OUTPUT_TOKEN_MAX") {
		t.Errorf("WARN detail must name the runtime flag that replaces the 32,000 bound; got: %s", got.detail)
	}
	// ADVISORY ONLY: the WARN never makes doctor UNHEALTHY.
	if !strings.Contains(out, "summary: 0 problem(s)") || !strings.Contains(out, "result: HEALTHY") {
		t.Errorf("the hint must leave doctor HEALTHY with 0 problems; got:\n%s", out)
	}

	// The same through --json: one check, WARN, control-classed, no secret.
	raw := outputCapDoctorJSONRaw(t, root)
	assertNoOutputCapSecret(t, "--json", raw)
	var rep doctorJSONReport
	if err := json.Unmarshal([]byte(raw), &rep); err != nil {
		t.Fatalf("doctor --json must emit one parseable envelope: %v\n%s", err, raw)
	}
	if !rep.Healthy || rep.Problems != 0 || !rep.CoverageComplete {
		t.Errorf("--json: healthy=%v problems=%d coverage=%v unclassified=%v; want healthy, 0 problems, full coverage", rep.Healthy, rep.Problems, rep.CoverageComplete, rep.Unclassified)
	}
	var mine []doctorJSONCheck
	for _, c := range rep.Checks {
		if doctorReleaseRouting[c.Name] == "" {
			t.Errorf("--json: a printed line was captured as the unregistered check %+v", c)
		}
		if strings.ContainsAny(c.Name+c.Detail, "\n\r") {
			t.Errorf("--json: a check carries a line break: %+v", c)
		}
		if c.Name == outputCapPackCheckName {
			mine = append(mine, c)
		}
	}
	if len(mine) != 1 {
		t.Fatalf("--json: %s emitted %d time(s), want 1; checks: %+v", outputCapPackCheckName, len(mine), rep.Checks)
	}
	if mine[0].Tier != tierWarn || mine[0].Class != releaseClassControl {
		t.Errorf("--json: tier=%q class=%q, want WARN/%s", mine[0].Tier, mine[0].Class, releaseClassControl)
	}
}

// --- nothing matches: SKIP, and the pack is not even named -----------------------

func TestCheckOutputCapPackHint_NoMatch_SkipsWithoutNamingThePack(t *testing.T) {
	root := t.TempDir()
	isolateUserOpencodeConfig(t)
	seamInstallMinimalInto(t, root)
	addOutputCapProviderPack(t, root, "scratch-provider", outputCapProviderAppendJSON("acme-llm", "acme-large"))

	out := seamDoctorOut(t, root)
	got := oneOutputCapLine(t, "no match", out)
	if got.tier != tierSkip {
		t.Fatalf("tier = %q, want SKIP; detail: %s", got.tier, got.detail)
	}
	if !strings.Contains(got.detail, "no provider/model matching") {
		t.Errorf("SKIP detail should say nothing matching is configured; got: %s", got.detail)
	}
	for _, banned := range []string{zaiOutputCapPackName, packOutputCapPluginRel, outputCapOptOutRel, "Remedy"} {
		if strings.Contains(out, banned) {
			t.Errorf("with nothing matching, doctor must not mention %q:\n%s", banned, out)
		}
	}
	assertNoOutputCapSecret(t, "no match", out)
	if !strings.Contains(out, "result: HEALTHY") {
		t.Errorf("doctor must stay HEALTHY; got:\n%s", out)
	}
}

// TestCheckOutputCapPackHint_NoMatch_Unit covers the bare shapes on a plain
// directory (no install): no config at all, a config without a provider block,
// and top-level model refs.
func TestCheckOutputCapPackHint_NoMatch_Unit(t *testing.T) {
	cases := []struct {
		name string
		body string // written to opencode.jsonc; "" leaves no config
	}{
		{"no config at all", ""},
		{"empty object", "{}\n"},
		{"agent-only config", `{"agent":{"build":{"model":"{file:./.local/config/agent-model/build}"}}}`},
		{"non-matching provider", `{"provider":{"acme":{"models":{"acme-large":{"id":"acme-large"}}}}}`},
		{"provider is an array", `{"provider":[]}`},
		{"provider value is a string", `{"provider":{"acme":"not-a-map"}}`},
		{"top-level model is a file ref naming a vendor token", `{"model":"{file:./.local/config/agent-model/zai-coding-plan-glm}","small_model":"{file:./.local/config/agent-model/small}"}`},
		{"top-level model is a number", `{"model":42}`},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			dir := t.TempDir()
			isolateUserOpencodeConfig(t)
			if tc.body != "" {
				writeFileUnder(t, dir, "opencode.jsonc", tc.body)
			}
			r := checkOutputCapPackHint(dir)
			if r.tier != tierSkip {
				t.Fatalf("tier = %q, want SKIP; detail: %s", r.tier, r.detail)
			}
			if r.name != outputCapPackCheckName {
				t.Errorf("name = %q, want %q", r.name, outputCapPackCheckName)
			}
			for _, banned := range []string{zaiOutputCapPackName, packOutputCapPluginRel, outputCapOptOutRel} {
				if strings.Contains(r.detail, banned) {
					t.Errorf("a no-match SKIP must not mention %q; got: %s", banned, r.detail)
				}
			}
		})
	}
}

// --- the pack is selected: never a WARN ------------------------------------------

func TestCheckOutputCapPackHint_PackSelected_NeverWarns(t *testing.T) {
	// (a) the frozen full recipe: selected AND its plugin installed, with a
	//     matching provider in the user config. Nothing to suggest.
	t.Run("selected_and_installed", func(t *testing.T) {
		home := isolateUserOpencodeConfig(t)
		writeFileUnder(t, home, "opencode/opencode.json", outputCapProviderConfigJSON("zai-coding-plan", "glm-5.4"))
		root := t.TempDir()
		seamInstallInto(t, root) // the full recipe selects the pack and renders its plugin
		if !liveExists(root, packOutputCapPluginRel) {
			t.Fatalf("fixture: the full recipe must install the pack plugin")
		}
		out := seamDoctorOut(t, root)
		got := oneOutputCapLine(t, "selected+installed", out)
		if got.tier != tierSkip {
			t.Fatalf("tier = %q, want SKIP (the pack is in effect); detail: %s", got.tier, got.detail)
		}
		for _, want := range []string{"selected", zaiOutputCapPackName, packOutputCapPluginRel} {
			if !strings.Contains(got.detail, want) {
				t.Errorf("SKIP detail should name %q; got: %s", want, got.detail)
			}
		}
		if strings.Contains(got.detail, "Remedy") {
			t.Errorf("a selected pack must not be told to add itself; got: %s", got.detail)
		}
		assertNoOutputCapSecret(t, "selected+installed", out)
		if !strings.Contains(out, "result: HEALTHY") {
			t.Errorf("doctor must stay HEALTHY; got:\n%s", out)
		}
	})

	// (b) selected in the profile, update not yet run: the plugin is not on
	//     disk, but the pack IS in effect (it renders on the next update).
	t.Run("selected_not_yet_rendered", func(t *testing.T) {
		isolateUserOpencodeConfig(t)
		root := t.TempDir()
		seamInstallMinimalInto(t, root)
		selectOutputCapPackInProfile(t, root)
		if liveExists(root, packOutputCapPluginRel) {
			t.Fatalf("fixture: the plugin must not be rendered before update")
		}
		r := checkOutputCapPackHint(root)
		if r.tier != tierSkip {
			t.Fatalf("tier = %q, want SKIP; detail: %s", r.tier, r.detail)
		}
		for _, want := range []string{"selected", "renders on the next"} {
			if !strings.Contains(r.detail, want) {
				t.Errorf("SKIP detail should say %q; got: %s", want, r.detail)
			}
		}
	})

	// (c) selected in the profile, but a non-regular entry sits at the plugin
	//     path: the default SKIP wording — nothing to suggest HERE, update's
	//     own preflight reports that path. Never WARN, never FAIL.
	t.Run("selected_plugin_path_is_a_directory", func(t *testing.T) {
		isolateUserOpencodeConfig(t)
		root := t.TempDir()
		seamInstallMinimalInto(t, root)
		selectOutputCapPackInProfile(t, root)
		writeFileUnder(t, root, packOutputCapPluginRel+"/placeholder", "x")
		assertSelectedDefaultSkip(t, checkOutputCapPackHint(root), "a directory")
	})

	// (d) selected, and the plugin path cannot even be inspected (a parent
	//     path component is a regular file): the same default SKIP wording.
	t.Run("selected_plugin_path_uninspectable", func(t *testing.T) {
		isolateUserOpencodeConfig(t)
		root := t.TempDir()
		seamInstallMinimalInto(t, root)
		selectOutputCapPackInProfile(t, root)
		plugins := filepath.Join(root, filepath.FromSlash(".opencode/plugins"))
		if err := os.RemoveAll(plugins); err != nil {
			t.Fatalf("remove plugins dir: %v", err)
		}
		if err := os.WriteFile(plugins, []byte("not a directory"), 0o644); err != nil {
			t.Fatalf("plant file at the plugins path: %v", err)
		}
		assertSelectedDefaultSkip(t, checkOutputCapPackHint(root), "an entry that could not be inspected")
	})
}

// assertSelectedDefaultSkip pins the selected-pack SKIP for an entry at the
// plugin path that is neither absent nor a regular file.
func assertSelectedDefaultSkip(t *testing.T, r checkResult, kind string) {
	t.Helper()
	if r.tier != tierSkip {
		t.Fatalf("tier = %q, want SKIP (the pack is selected; the entry at its plugin path is update's preflight's to report); detail: %s", r.tier, r.detail)
	}
	want := fmt.Sprintf("pack %s is selected; its plugin path %s holds %s — nothing to suggest here, update's own preflight reports that path",
		zaiOutputCapPackName, packOutputCapPluginRel, kind)
	if r.detail != want {
		t.Errorf("default SKIP wording = %q\n                 want %q", r.detail, want)
	}
}

// --- user-level-only provider ----------------------------------------------------

// TestCheckOutputCapPackHint_UserLevelProviderOnly_Warns walks the same user
// config files checkSubagentDepth reads (both files of the user config dir
// and the home-root file) and pins that the WARN names the LEVEL and the ids,
// never the user's path.
func TestCheckOutputCapPackHint_UserLevelProviderOnly_Warns(t *testing.T) {
	cases := []struct {
		name  string
		file  string // relative to the isolated home / XDG root
		jsonc bool
	}{
		{"user config dir opencode.json", "opencode/opencode.json", false},
		{"user config dir opencode.jsonc", "opencode/opencode.jsonc", true},
		{"home-root .opencode.json", ".opencode.json", false},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			home := isolateUserOpencodeConfig(t)
			body := outputCapProviderConfigJSON("zai-coding-plan", "glm-5.4")
			if tc.jsonc {
				// Genuinely JSONC: comments and a trailing comma, with the
				// "//" of the schema URL inside a string literal.
				body = "{\n  // user-level provider\n  \"$schema\": \"https://opencode.ai/config.json\",\n  \"provider\": {\n    \"zai-coding-plan\": {\n      \"options\": { \"apiKey\": \"" + outputCapSecretMarker + "-apiKey\" },\n      \"models\": { \"glm-5.4\": { \"id\": \"glm-5.4\" } },\n    },\n  },\n}\n"
			}
			writeFileUnder(t, home, tc.file, body)
			root := t.TempDir()
			seamInstallMinimalInto(t, root)

			out := seamDoctorOut(t, root)
			got := oneOutputCapLine(t, tc.name, out)
			if got.tier != tierWarn {
				t.Fatalf("tier = %q, want WARN; detail: %s", got.tier, got.detail)
			}
			for _, want := range []string{"user config", "zai-coding-plan"} {
				if !strings.Contains(got.detail, want) {
					t.Errorf("WARN detail must name %q; got: %s", want, got.detail)
				}
			}
			if strings.Contains(got.detail, "project config") {
				t.Errorf("the match is user-level; the WARN must not attribute it to the project config; got: %s", got.detail)
			}
			if strings.Contains(out, home) {
				t.Errorf("the WARN must name the level, never a user config path; got:\n%s", out)
			}
			assertNoOutputCapSecret(t, tc.name, out)
			if !strings.Contains(out, "result: HEALTHY") {
				t.Errorf("the hint must leave doctor HEALTHY; got:\n%s", out)
			}
		})
	}
}

// --- an unreadable level is skipped, never a failure -----------------------------

func TestCheckOutputCapPackHint_UnreadableProjectLevel_SkipsThatLevel(t *testing.T) {
	// (a) alone: an unparseable project config contributes nothing.
	t.Run("unparseable_alone", func(t *testing.T) {
		dir := t.TempDir()
		isolateUserOpencodeConfig(t)
		writeFileUnder(t, dir, "opencode.jsonc", "{ this is not json, nor jsonc")
		r := checkOutputCapPackHint(dir)
		if r.tier != tierSkip {
			t.Fatalf("tier = %q, want SKIP (an unparseable level is skipped, not a failure); detail: %s", r.tier, r.detail)
		}
	})

	// (b) beside a matching user config: the WARN comes from the user level
	//     alone and says so.
	t.Run("unparseable_project_beside_matching_user_config", func(t *testing.T) {
		home := isolateUserOpencodeConfig(t)
		writeFileUnder(t, home, "opencode/opencode.json", outputCapProviderConfigJSON("zai-coding-plan", "glm-5.4"))
		dir := t.TempDir()
		writeFileUnder(t, dir, "opencode.json", "{ broken")
		r := checkOutputCapPackHint(dir)
		if r.tier != tierWarn {
			t.Fatalf("tier = %q, want WARN from the user level; detail: %s", r.tier, r.detail)
		}
		if !strings.Contains(r.detail, "user config") || strings.Contains(r.detail, "project config") {
			t.Errorf("the WARN must attribute the match to the user config only; got: %s", r.detail)
		}
		assertNoOutputCapSecret(t, "unparseable project", r.detail)
	})

	// (c) one broken project file does not hide its readable sibling.
	t.Run("broken_opencode_json_readable_opencode_jsonc", func(t *testing.T) {
		isolateUserOpencodeConfig(t)
		dir := t.TempDir()
		writeFileUnder(t, dir, "opencode.json", "{ broken")
		writeFileUnder(t, dir, "opencode.jsonc", outputCapProviderConfigJSON("zai-coding-plan", "glm-5.4"))
		r := checkOutputCapPackHint(dir)
		if r.tier != tierWarn || !strings.Contains(r.detail, "project config") {
			t.Fatalf("tier = %q detail = %s; want a WARN attributed to the project config", r.tier, r.detail)
		}
	})

	// (d) a non-regular entry at a config path is never opened and never
	//     fails the check.
	t.Run("directory_at_opencode_json", func(t *testing.T) {
		isolateUserOpencodeConfig(t)
		dir := t.TempDir()
		writeFileUnder(t, dir, "opencode.json/placeholder", "x")
		r := checkOutputCapPackHint(dir)
		if r.tier != tierSkip {
			t.Fatalf("tier = %q, want SKIP; detail: %s", r.tier, r.detail)
		}
	})
}

// --- {file:…} refs and odd shapes: no crash, no false positive -------------------

// TestCheckOutputCapPackHint_FileRefsAndOddShapes_NoCrashNoFalsePositive feeds
// a genuinely JSONC project config whose model bindings are {file:…} refs
// (this harness's own opencode.jsonc shape) and whose provider block carries
// every wrong-typed shape. No ref is resolved (one ref even NAMES a vendor
// token in its path), nothing panics, nothing matches.
func TestCheckOutputCapPackHint_FileRefsAndOddShapes_NoCrashNoFalsePositive(t *testing.T) {
	dir := t.TempDir()
	isolateUserOpencodeConfig(t)
	writeFileUnder(t, dir, "opencode.jsonc", `{
  // project config with comments and a trailing comma
  "$schema": "https://opencode.ai/config.json",
  "model": "{file:./.local/config/agent-model/zai-coding-plan-glm}",
  "small_model": "{file:./.local/config/agent-model/small}",
  "agent": {
    "build": { "model": "{file:./.local/config/agent-model/build}" },
  },
  "provider": {
    "acme": "not-a-map",
    "beta": { "models": "not-a-map" },
    "gamma": { "models": { "g-1": "text", "g-2": 7, "g-3": null } },
    "delta": { "models": { "d-1": { "id": 42 } } },
    "epsilon": { "models": { "e-1": { "id": "e-1" } } },
  },
}`)
	r := checkOutputCapPackHint(dir)
	if r.tier != tierSkip {
		t.Fatalf("tier = %q, want SKIP (no ref is resolved, nothing matches); detail: %s", r.tier, r.detail)
	}
	for _, banned := range []string{zaiOutputCapPackName, "Remedy"} {
		if strings.Contains(r.detail, banned) {
			t.Errorf("a no-match SKIP must not mention %q; got: %s", banned, r.detail)
		}
	}
}

// TestCheckOutputCapPackHint_MatchOnModelKeyOnly: the provider id matches no
// rule but a model key under it does — the combined "<providerID>/<modelID>"
// key is what the plugin tests, so this is a match.
func TestCheckOutputCapPackHint_MatchOnModelKeyOnly(t *testing.T) {
	dir := t.TempDir()
	isolateUserOpencodeConfig(t)
	writeFileUnder(t, dir, "opencode.jsonc", `{
  "$schema": "https://opencode.ai/config.json",
  "provider": {
    "acme-router": {
      "options": { "apiKey": "`+outputCapSecretMarker+`-apiKey" },
      "models": {
        "acme-large": { "id": "acme-large" },
        "routed-one": { "id": "GLM-4.6" }
      }
    }
  }
}`)
	r := checkOutputCapPackHint(dir)
	if r.tier != tierWarn {
		t.Fatalf("tier = %q, want WARN (a model id matching the rule table is a match); detail: %s", r.tier, r.detail)
	}
	if !strings.Contains(r.detail, "acme-router/GLM-4.6") {
		t.Errorf("WARN must name the matched provider/model key; got: %s", r.detail)
	}
	if strings.Contains(r.detail, "acme-router/acme-large") {
		t.Errorf("WARN must name only the MATCHED model, not its siblings; got: %s", r.detail)
	}
	assertNoOutputCapSecret(t, "model-key-only", r.detail)
}

// TestCheckOutputCapPackHint_MatchOnBareProviderKey: a key under `provider`
// is a candidate on its own — the common shape of a real config, where the
// models come from a registry and only the provider is declared. The provider
// id is then the one identifier the WARN names (never anything under its
// options).
func TestCheckOutputCapPackHint_MatchOnBareProviderKey(t *testing.T) {
	for _, tc := range []struct {
		name string
		body string
	}{
		{"declared without a models map", `{"provider":{"zai-coding-plan":{"options":{"apiKey":"` + outputCapSecretMarker + `-apiKey"}}}}`},
		{"value is not a map", `{"provider":{"zai-coding-plan":"not-a-map"}}`},
		{"models is not a map", `{"provider":{"zai-coding-plan":{"models":["glm-5.4"]}}}`},
	} {
		t.Run(tc.name, func(t *testing.T) {
			dir := t.TempDir()
			isolateUserOpencodeConfig(t)
			writeFileUnder(t, dir, "opencode.jsonc", tc.body)
			r := checkOutputCapPackHint(dir)
			if r.tier != tierWarn {
				t.Fatalf("tier = %q, want WARN; detail: %s", r.tier, r.detail)
			}
			if !strings.Contains(r.detail, "(project config: zai-coding-plan)") {
				t.Errorf("WARN must name the bare provider id; got: %s", r.detail)
			}
			assertNoOutputCapSecret(t, tc.name, r.detail)
		})
	}
}

// TestCheckOutputCapPackHint_MatchOnTopLevelModelLiteral: a literal
// `provider/model` at the top level is a candidate (a {file:…} ref is not).
func TestCheckOutputCapPackHint_MatchOnTopLevelModelLiteral(t *testing.T) {
	dir := t.TempDir()
	isolateUserOpencodeConfig(t)
	writeFileUnder(t, dir, "opencode.jsonc", `{
  "model": "acme-router/acme-large",
  "small_model": "ZAI-CODING-PLAN/glm-5.4"
}`)
	r := checkOutputCapPackHint(dir)
	if r.tier != tierWarn {
		t.Fatalf("tier = %q, want WARN; detail: %s", r.tier, r.detail)
	}
	if !strings.Contains(r.detail, "ZAI-CODING-PLAN/glm-5.4") {
		t.Errorf("WARN must name the matched literal; got: %s", r.detail)
	}
	if strings.Contains(r.detail, "acme-router/acme-large") {
		t.Errorf("WARN must not name the unmatched literal; got: %s", r.detail)
	}
}

// --- installed-but-deselected plugin copy: INFO, never a misleading WARN ---------

// TestCheckOutputCapPackHint_PluginInstalledWhileDeselected_InfoNotWarn pins
// the no-misleading-WARN rule: when a copy of the pack's plugin is already
// installed at the target (rendered earlier) the check must NOT tell the user
// to add the pack, even with a matching provider configured. The leftover
// copy is reported as one INFO line that states only what was established —
// it matches the shipped plugin — and never that opencode loads it or that
// the cap applies; doctor stays HEALTHY.
func TestCheckOutputCapPackHint_PluginInstalledWhileDeselected_InfoNotWarn(t *testing.T) {
	home := isolateUserOpencodeConfig(t)
	writeFileUnder(t, home, "opencode/opencode.json", outputCapProviderConfigJSON("zai-coding-plan", "glm-5.4"))
	root := t.TempDir()
	seamInstallInto(t, root) // the full recipe selects the pack and renders its plugin

	// The operator removes the pack from the profile's overlays: list.
	live, err := os.ReadFile(filepath.Join(root, harnessProfileName))
	if err != nil {
		t.Fatalf("read profile: %v", err)
	}
	const entry = "  - " + zaiOutputCapPackName + "\n"
	if !strings.Contains(string(live), entry) {
		t.Fatalf("fixture: the full recipe must select %s;\nprofile:\n%s", zaiOutputCapPackName, live)
	}
	writeProfile(t, root, strings.Replace(string(live), entry, "", 1))
	if out, err := seamUpdateOut(t, root); err != nil {
		t.Fatalf("update after deselecting the pack: %v (out=%q)", err, out)
	}
	if !liveExists(root, packOutputCapPluginRel) {
		t.Fatalf("fixture: deselecting the pack must leave the installed copy in place")
	}

	out := seamDoctorOut(t, root)
	got := oneOutputCapLine(t, "installed+deselected", out)
	if got.tier == tierWarn || got.tier == tierFail {
		t.Fatalf("tier = %q: the plugin IS installed here, so the add-the-pack hint would be misleading; detail: %s", got.tier, got.detail)
	}
	if got.tier != tierInfo {
		t.Fatalf("tier = %q, want INFO (a short informational line); detail: %s", got.tier, got.detail)
	}
	for _, want := range []string{packOutputCapPluginRel, "matches the shipped plugin"} {
		if !strings.Contains(got.detail, want) {
			t.Errorf("INFO detail should say %q; got: %s", want, got.detail)
		}
	}
	if strings.Contains(got.detail, "Remedy") {
		t.Errorf("INFO must not carry the add-the-pack remedy; got: %s", got.detail)
	}
	// A file at the path establishes its bytes, nothing more: the line never
	// says opencode loads the copy or that the cap is in force.
	for _, banned := range []string{"keeps loading", "stays active", "still loads", "cap is not missing"} {
		if strings.Contains(got.detail, banned) {
			t.Errorf("INFO must not claim the leftover copy is in effect (%q found); got: %s", banned, got.detail)
		}
	}
	assertNoOutputCapSecret(t, "installed+deselected", out)
	if !strings.Contains(out, "result: HEALTHY") {
		t.Errorf("an installed leftover copy must leave doctor HEALTHY; got:\n%s", out)
	}
	// INFO is counted nowhere.
	if !strings.Contains(out, "summary: 0 problem(s)") {
		t.Errorf("INFO must not count as a problem; got:\n%s", out)
	}
}

// TestCheckOutputCapPackHint_LeftoverAtPluginPathUnverified_InfoNotWarn is
// the edge of the no-misleading-WARN rule (review findings C-F1 / D-F2): a
// file at the plugin path of a deselected pack establishes its own bytes and
// nothing more. An edited, hollowed or unreadable copy, a symbolic link or a
// directory may or may not be a working plugin, so the INFO line calls the
// entry UNVERIFIED and says that loadability and effect were not checked — it
// never says the copy is loaded or that the cap is in force, and it never
// tells the user to add the pack.
func TestCheckOutputCapPackHint_LeftoverAtPluginPathUnverified_InfoNotWarn(t *testing.T) {
	shipped := embeddedOutputCapPackPlugin(t)
	cases := []struct {
		name  string
		plant func(t *testing.T, dir string)
		holds string // what the line must say sits at the path
	}{
		{"edited copy", func(t *testing.T, dir string) {
			writeFileUnder(t, dir, packOutputCapPluginRel, string(shipped)+"\n// a local edit\n")
		}, "a regular file whose content differs from the shipped plugin"},
		{"hollowed copy", func(t *testing.T, dir string) {
			writeFileUnder(t, dir, packOutputCapPluginRel, "")
		}, "a regular file whose content differs from the shipped plugin"},
		{"unreadable copy", func(t *testing.T, dir string) {
			if os.Geteuid() == 0 {
				t.Skip("root reads a 0o000 file; the unreadable case is pinned by the classifier unit test")
			}
			abs := filepath.Join(dir, filepath.FromSlash(packOutputCapPluginRel))
			if err := os.MkdirAll(filepath.Dir(abs), 0o755); err != nil {
				t.Fatalf("mkdir: %v", err)
			}
			if err := os.WriteFile(abs, shipped, 0o000); err != nil {
				t.Fatalf("write unreadable copy: %v", err)
			}
		}, "a regular file that could not be read"},
		{"symbolic link to a byte-identical copy", func(t *testing.T, dir string) {
			writeFileUnder(t, dir, "elsewhere/plugin.js", string(shipped))
			abs := filepath.Join(dir, filepath.FromSlash(packOutputCapPluginRel))
			if err := os.MkdirAll(filepath.Dir(abs), 0o755); err != nil {
				t.Fatalf("mkdir: %v", err)
			}
			if err := os.Symlink(filepath.Join("..", "..", "elsewhere", "plugin.js"), abs); err != nil {
				t.Fatalf("symlink: %v", err)
			}
		}, "a symbolic link, which this check does not follow"},
		{"directory", func(t *testing.T, dir string) {
			writeFileUnder(t, dir, packOutputCapPluginRel+"/placeholder", "x")
		}, "a directory"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			dir := t.TempDir()
			isolateUserOpencodeConfig(t)
			writeFileUnder(t, dir, "opencode.jsonc", outputCapProviderConfigJSON("zai-coding-plan", "glm-5.4"))
			tc.plant(t, dir)

			r := checkOutputCapPackHint(dir)
			if r.tier != tierInfo {
				t.Fatalf("tier = %q, want INFO (something sits at the plugin path: never the add-the-pack WARN, never FAIL); detail: %s", r.tier, r.detail)
			}
			for _, want := range []string{packOutputCapPluginRel, tc.holds, "unverified", "not checked"} {
				if !strings.Contains(r.detail, want) {
					t.Errorf("INFO detail should say %q; got: %s", want, r.detail)
				}
			}
			for _, banned := range []string{"matches the shipped plugin", "Remedy", "keeps loading", "stays active"} {
				if strings.Contains(r.detail, banned) {
					t.Errorf("an unverified entry must not be reported as %q; got: %s", banned, r.detail)
				}
			}
			if strings.ContainsAny(r.detail, "\r\n") {
				t.Errorf("the detail must stay one line; got %q", r.detail)
			}
			assertNoOutputCapSecret(t, tc.name, r.detail)
		})
	}

	// Through doctor itself, with the hollowed copy: one INFO line, HEALTHY.
	t.Run("through_doctor", func(t *testing.T) {
		home := isolateUserOpencodeConfig(t)
		writeFileUnder(t, home, "opencode/opencode.json", outputCapProviderConfigJSON("zai-coding-plan", "glm-5.4"))
		root := t.TempDir()
		seamInstallMinimalInto(t, root)
		writeFileUnder(t, root, packOutputCapPluginRel, "")
		out := seamDoctorOut(t, root)
		got := oneOutputCapLine(t, "hollowed copy", out)
		if got.tier != tierInfo || !strings.Contains(got.detail, "unverified") {
			t.Fatalf("tier = %q detail = %s; want an INFO line calling the copy unverified", got.tier, got.detail)
		}
		if !strings.Contains(out, "result: HEALTHY") {
			t.Errorf("an unverified leftover must leave doctor HEALTHY; got:\n%s", out)
		}
		assertNoOutputCapSecret(t, "hollowed copy", out)
	})
}

// TestCheckOutputCapPackHint_InstalledAndDeselectedOptOutVariants: with the
// plugin copy installed and the pack deselected, every opt-out state stays
// INFO (a copy is still on disk, so the add-the-pack hint is not raised); the
// line names the opt-out state it saw and never carries the remedy.
func TestCheckOutputCapPackHint_InstalledAndDeselectedOptOutVariants(t *testing.T) {
	for _, tc := range []struct {
		name string
		body string
	}{
		{"opt-out off", "{\"enabled\": false}\n"},
		{"opt-out malformed", "not json\n"},
		{"opt-out path is a directory", ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			dir := t.TempDir()
			isolateUserOpencodeConfig(t)
			writeFileUnder(t, dir, "opencode.jsonc", outputCapProviderConfigJSON("zai-coding-plan", "glm-5.4"))
			writeFileUnder(t, dir, packOutputCapPluginRel, "// fixture: an installed plugin copy\n")
			if tc.body != "" {
				writeFileUnder(t, dir, outputCapOptOutRel, tc.body)
			} else {
				writeFileUnder(t, dir, outputCapOptOutRel+"/placeholder", "x")
			}
			r := checkOutputCapPackHint(dir)
			if r.tier != tierInfo {
				t.Fatalf("tier = %q, want INFO; detail: %s", r.tier, r.detail)
			}
			if !strings.Contains(r.detail, outputCapOptOutRel) || strings.Contains(r.detail, "Remedy") {
				t.Errorf("INFO must name the opt-out path and carry no remedy; got: %s", r.detail)
			}
		})
	}
}

// TestCheckOutputCapPackHint_ManyMatchesAreCapped: a detail line lists at most
// outputCapMaxShown identifiers and counts the rest, on one line.
func TestCheckOutputCapPackHint_ManyMatchesAreCapped(t *testing.T) {
	dir := t.TempDir()
	isolateUserOpencodeConfig(t)
	var b strings.Builder
	b.WriteString("{\n  \"provider\": {\n")
	for i := 0; i < outputCapMaxShown+2; i++ {
		if i > 0 {
			b.WriteString(",\n")
		}
		fmt.Fprintf(&b, "    \"proxy-%02d\": {\"models\": {\"glm-m\": {\"id\": \"glm-m\"}}}", i)
	}
	b.WriteString("\n  }\n}\n")
	writeFileUnder(t, dir, "opencode.jsonc", b.String())
	r := checkOutputCapPackHint(dir)
	if r.tier != tierWarn {
		t.Fatalf("tier = %q, want WARN; detail: %s", r.tier, r.detail)
	}
	if got := strings.Count(r.detail, "proxy-"); got != outputCapMaxShown {
		t.Errorf("the line names %d identifier(s), want at most %d; got: %s", got, outputCapMaxShown, r.detail)
	}
	if !strings.Contains(r.detail, "+2 more") {
		t.Errorf("the line must count the identifiers it left out; got: %s", r.detail)
	}
	if strings.ContainsAny(r.detail, "\n\r") {
		t.Errorf("the detail must stay one line; got %q", r.detail)
	}
}

// TestCheckOutputCapPackHint_DescribeMatches_CapIsTotalAcrossLevels (review
// finding D-F5): outputCapMaxShown caps the whole line, not each level. When
// the project level alone exhausts it, no user-level identifier is listed —
// the line stays attributable ("project config: …"), and the count still
// includes everything that was left out.
func TestCheckOutputCapPackHint_DescribeMatches_CapIsTotalAcrossLevels(t *testing.T) {
	level := func(name string, n int) []outputCapMatch {
		var ms []outputCapMatch
		for i := 0; i < n; i++ {
			ms = append(ms, outputCapMatch{level: name, key: fmt.Sprintf("%s-%02d/glm-m", map[string]string{outputCapLevelProject: "proxy", outputCapLevelUser: "user"}[name], i)})
		}
		return ms
	}
	cases := []struct {
		name        string
		project     int
		user        int
		want        string
		noUserLevel bool
	}{
		{"project level exhausts the cap", outputCapMaxShown, 2,
			"project config: proxy-00/glm-m, proxy-01/glm-m, proxy-02/glm-m, proxy-03/glm-m, proxy-04/glm-m, proxy-05/glm-m; +2 more", true},
		{"project level over the cap", outputCapMaxShown + 2, 2,
			"project config: proxy-00/glm-m, proxy-01/glm-m, proxy-02/glm-m, proxy-03/glm-m, proxy-04/glm-m, proxy-05/glm-m; +4 more", true},
		{"both levels within the cap", 2, 2,
			"project config: proxy-00/glm-m, proxy-01/glm-m; user config: user-00/glm-m, user-01/glm-m", false},
		{"user level truncated after the project level", 4, 4,
			"project config: proxy-00/glm-m, proxy-01/glm-m, proxy-02/glm-m, proxy-03/glm-m; user config: user-00/glm-m, user-01/glm-m; +2 more", false},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got := describeOutputCapMatches(append(level(outputCapLevelProject, tc.project), level(outputCapLevelUser, tc.user)...))
			if got != tc.want {
				t.Errorf("describeOutputCapMatches = %q\n                       want %q", got, tc.want)
			}
			if tc.noUserLevel && strings.Contains(got, outputCapLevelUser) {
				t.Errorf("no user-level identifier fits under the cap, so none may be listed; got %q", got)
			}
		})
	}
}

// --- the opt-out file silences the hint ------------------------------------------

// TestCheckOutputCapPackHint_OptOutSilencesTheHint: the WARN's own remedy
// offers the opt-out file as the alternative, and the workflow step says "use
// the opt-out file" when the project does not want the cap — so the file must
// actually silence the hint, or guide -> update -> doctor never converges. For
// a readable regular file the check sees the bytes the pack plugin's own read
// sees and applies the plugin's rules to them (absent = on; a JSON object with
// a boolean `enabled`; anything else = off). An entry it cannot assess — a
// symbolic link, which the plugin's read would follow — is the exception:
// TestCheckOutputCapPackHint_OptOutEntryNotAssessed_HintStays.
func TestCheckOutputCapPackHint_OptOutSilencesTheHint(t *testing.T) {
	type want struct {
		tier         string
		sayMalformed bool
	}
	cases := []struct {
		name string
		body string // "" writes no file
		want want
	}{
		{"absent", "", want{tier: tierWarn}},
		{"enabled true", "{\n  \"enabled\": true\n}\n", want{tier: tierWarn}},
		{"enabled false", "{\n  \"enabled\": false\n}\n", want{tier: tierSkip}},
		{"malformed json", "{\"enabled\": ", want{tier: tierSkip, sayMalformed: true}},
		{"enabled is a string", "{\"enabled\": \"false\"}\n", want{tier: tierSkip, sayMalformed: true}},
		{"enabled absent", "{}\n", want{tier: tierSkip, sayMalformed: true}},
		{"non-object", "[1, 2]\n", want{tier: tierSkip, sayMalformed: true}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			home := isolateUserOpencodeConfig(t)
			writeFileUnder(t, home, "opencode/opencode.json", outputCapProviderConfigJSON("zai-coding-plan", "glm-5.4"))
			root := t.TempDir()
			seamInstallMinimalInto(t, root)
			if tc.body != "" {
				writeFileUnder(t, root, outputCapOptOutRel, tc.body)
			}
			r := checkOutputCapPackHint(root)
			if r.tier != tc.want.tier {
				t.Fatalf("tier = %q, want %q; detail: %s", r.tier, tc.want.tier, r.detail)
			}
			if r.tier == tierWarn {
				if !strings.Contains(r.detail, "Remedy") {
					t.Errorf("with the cap on, the hint must carry the remedy; got: %s", r.detail)
				}
				return
			}
			if !strings.Contains(r.detail, outputCapOptOutRel) {
				t.Errorf("an opted-out SKIP must name the opt-out file; got: %s", r.detail)
			}
			if strings.Contains(r.detail, "Remedy") {
				t.Errorf("an opted-out project must not be told to add the pack; got: %s", r.detail)
			}
			if tc.want.sayMalformed && !strings.Contains(r.detail, "malformed") {
				t.Errorf("a malformed opt-out file must be said to be malformed; got: %s", r.detail)
			}
		})
	}

	// The DOCUMENTED opt-out recipe — the file `vh-agent-harness example`
	// prints — must silence the hint exactly like the bare body.
	t.Run("documented example recipe", func(t *testing.T) {
		index, _, err := exampleIndex()
		if err != nil {
			t.Fatalf("embedded examples: %v", err)
		}
		body, ok := index[outputCapOptOutRel]
		if !ok {
			t.Fatalf("the embedded example %s is missing", outputCapOptOutRel)
		}
		home := isolateUserOpencodeConfig(t)
		writeFileUnder(t, home, "opencode/opencode.json", outputCapProviderConfigJSON("zai-coding-plan", "glm-5.4"))
		root := t.TempDir()
		seamInstallMinimalInto(t, root)
		writeFileUnder(t, root, outputCapOptOutRel, string(body))
		out := seamDoctorOut(t, root)
		got := oneOutputCapLine(t, "example recipe", out)
		if got.tier != tierSkip {
			t.Fatalf("tier = %q, want SKIP (the documented opt-out recipe turns the hint off); detail: %s", got.tier, got.detail)
		}
		if !strings.Contains(got.detail, outputCapOptOutRel) || strings.Contains(got.detail, "Remedy") {
			t.Errorf("SKIP must name the opt-out file and carry no remedy; got: %s", got.detail)
		}
		if !strings.Contains(out, "result: HEALTHY") {
			t.Errorf("doctor must stay HEALTHY; got:\n%s", out)
		}
	})

	// A directory at the opt-out path is never opened and counts as off: the
	// plugin's own read of a directory fails, which it treats as off. (A
	// symbolic link is the exception — see the NotAssessed test.)
	t.Run("directory at the opt-out path", func(t *testing.T) {
		home := isolateUserOpencodeConfig(t)
		writeFileUnder(t, home, "opencode/opencode.json", outputCapProviderConfigJSON("zai-coding-plan", "glm-5.4"))
		root := t.TempDir()
		seamInstallMinimalInto(t, root)
		writeFileUnder(t, root, outputCapOptOutRel+"/placeholder", "x")
		r := checkOutputCapPackHint(root)
		if r.tier != tierSkip || !strings.Contains(r.detail, outputCapOptOutRel) {
			t.Fatalf("tier = %q detail = %s; want a SKIP naming the opt-out file", r.tier, r.detail)
		}
		if !strings.Contains(r.detail, "holds a directory") {
			t.Errorf("the SKIP must say what sits at the opt-out path; got: %s", r.detail)
		}
	})

	// A regular file the check cannot read counts as off for the same reason
	// (the plugin treats a failed read as off); the line says it was not read.
	t.Run("unreadable file at the opt-out path", func(t *testing.T) {
		if os.Geteuid() == 0 {
			t.Skip("root reads a 0o000 file; the unreadable case is pinned by the classifier unit test")
		}
		home := isolateUserOpencodeConfig(t)
		writeFileUnder(t, home, "opencode/opencode.json", outputCapProviderConfigJSON("zai-coding-plan", "glm-5.4"))
		root := t.TempDir()
		seamInstallMinimalInto(t, root)
		abs := filepath.Join(root, filepath.FromSlash(outputCapOptOutRel))
		if err := os.MkdirAll(filepath.Dir(abs), 0o755); err != nil {
			t.Fatalf("mkdir: %v", err)
		}
		if err := os.WriteFile(abs, []byte("{\"enabled\": false}\n"), 0o000); err != nil {
			t.Fatalf("write unreadable opt-out: %v", err)
		}
		r := checkOutputCapPackHint(root)
		if r.tier != tierSkip || !strings.Contains(r.detail, outputCapOptOutRel) {
			t.Fatalf("tier = %q detail = %s; want a SKIP naming the opt-out file", r.tier, r.detail)
		}
		if !strings.Contains(r.detail, "could not be read") {
			t.Errorf("the SKIP must say the file could not be read; got: %s", r.detail)
		}
	})
}

// TestCheckOutputCapPackHint_OptOutEntryNotAssessed_HintStays (review
// findings B-F1 / C-F2 / D-F3): the check never follows a symbolic link and
// never opens a non-regular entry, while the pack plugin's own read
// (fs.readFileSync) follows a link and reads its target — and treats ENOENT
// (a dangling link) as "absent", i.e. ON. So the check does not read the file
// "exactly as the plugin does", and it does not pretend to: such an entry is
// its own state. The runtime policy is UNASSESSED, the line says so, and the
// hint is NOT silenced by an opt-out the check could not confirm.
func TestCheckOutputCapPackHint_OptOutEntryNotAssessed_HintStays(t *testing.T) {
	symlinkTo := func(target string) func(t *testing.T, dir string) {
		return func(t *testing.T, dir string) {
			link := filepath.Join(dir, filepath.FromSlash(outputCapOptOutRel))
			if err := os.MkdirAll(filepath.Dir(link), 0o755); err != nil {
				t.Fatalf("mkdir: %v", err)
			}
			if err := os.Symlink(target, link); err != nil {
				t.Skipf("symlinks unsupported here (%v)", err)
			}
		}
	}
	cases := []struct {
		name  string
		plant func(t *testing.T, dir string)
		holds string // what the line must say sits at the opt-out path
		extra string // and what it must say about it
	}{
		{"symlink whose target says enabled true", func(t *testing.T, dir string) {
			writeFileUnder(t, dir, "shared/opt-out.json", "{\"enabled\": true}\n")
			symlinkTo(filepath.Join(dir, "shared", "opt-out.json"))(t, dir)
		}, "a symbolic link", "runtime policy is unassessed"},
		// The link's target says enabled FALSE. Were the check to follow the
		// link it would SKIP; it must WARN, because it never read the target.
		{"symlink whose target says enabled false", func(t *testing.T, dir string) {
			writeFileUnder(t, dir, "shared/opt-out.json", "{\"enabled\": false}\n")
			symlinkTo(filepath.Join(dir, "shared", "opt-out.json"))(t, dir)
		}, "a symbolic link", "runtime policy is unassessed"},
		{"dangling symlink", symlinkTo("nowhere.json"), "a symbolic link", "runtime policy is unassessed"},
		{"named pipe", func(t *testing.T, dir string) {
			p := filepath.Join(dir, filepath.FromSlash(outputCapOptOutRel))
			if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
				t.Fatalf("mkdir: %v", err)
			}
			if err := syscall.Mkfifo(p, 0o644); err != nil {
				t.Skipf("Mkfifo unsupported on this platform/sandbox (%v); cannot exercise a named pipe", err)
			}
		}, "a named pipe", "runtime policy is unassessed"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			home := isolateUserOpencodeConfig(t)
			writeFileUnder(t, home, "opencode/opencode.json", outputCapProviderConfigJSON("zai-coding-plan", "glm-5.4"))
			root := t.TempDir()
			seamInstallMinimalInto(t, root)
			tc.plant(t, root)

			out := seamDoctorOut(t, root)
			got := oneOutputCapLine(t, tc.name, out)
			if got.tier != tierWarn {
				t.Fatalf("tier = %q, want WARN — an opt-out the check could not read must not silence the hint; detail: %s", got.tier, got.detail)
			}
			// The hint itself is unchanged, and a note says what was seen.
			for _, want := range []string{
				"Remedy: add `overlays: [" + zaiOutputCapPackName + "]`",
				"Note:",
				outputCapOptOutRel,
				tc.holds,
				tc.extra,
			} {
				if !strings.Contains(got.detail, want) {
					t.Errorf("WARN detail must say %q; got: %s", want, got.detail)
				}
			}
			if strings.Contains(tc.holds, "symbolic link") {
				for _, want := range []string{"does not follow", "the pack plugin reads its target"} {
					if !strings.Contains(got.detail, want) {
						t.Errorf("the note on a symbolic link must say %q; got: %s", want, got.detail)
					}
				}
			}
			// The claim the review struck: the line must no longer say the
			// plugin treats this entry as off.
			for _, banned := range []string{"counts as off", "treats it as off too", "opted out"} {
				if strings.Contains(got.detail, banned) {
					t.Errorf("an unassessed entry must not be reported as an opt-out (%q found); got: %s", banned, got.detail)
				}
			}
			assertNoOutputCapSecret(t, tc.name, out)
			if !strings.Contains(out, "result: HEALTHY") {
				t.Errorf("the hint must leave doctor HEALTHY; got:\n%s", out)
			}
		})
	}
}

// --- a forged identifier is never echoed -----------------------------------------

// TestCheckOutputCapPackHint_ForgedIdentifierIsNotEchoed: a provider id that
// matches a rule but carries a line break and tier tokens (an attempt to forge
// another check's result line) is reduced to a placeholder. The check prints
// exactly one line and nothing else in the report carries the forgery.
func TestCheckOutputCapPackHint_ForgedIdentifierIsNotEchoed(t *testing.T) {
	dir := t.TempDir()
	isolateUserOpencodeConfig(t)
	writeFileUnder(t, dir, "opencode.jsonc", `{
  "provider": {
    "glm-x\n    lineage FAIL forged-problem": { "options": { "apiKey": "`+outputCapSecretMarker+`" } },
    "acme\nFAIL forged-two": { "models": { "glm-y\tFAIL forged-three": {} } } }
}`)
	r := checkOutputCapPackHint(dir)
	if r.tier != tierWarn {
		t.Fatalf("tier = %q, want WARN; detail: %s", r.tier, r.detail)
	}
	if strings.ContainsAny(r.detail, "\n\r\t") {
		t.Errorf("the detail must be a single line; got %q", r.detail)
	}
	for _, banned := range []string{"forged", "FAIL"} {
		if strings.Contains(r.detail, banned) {
			t.Errorf("a config-derived identifier must not be echoed verbatim (%q found); got: %s", banned, r.detail)
		}
	}
	if !strings.Contains(r.detail, "(id not printable)") {
		t.Errorf("a non-printable identifier must be reduced to the placeholder; got: %s", r.detail)
	}
	assertNoOutputCapSecret(t, "forged id", r.detail)

	raw := outputCapDoctorJSONRaw(t, dir)
	assertNoOutputCapSecret(t, "forged id --json", raw)
	var rep doctorJSONReport
	if err := json.Unmarshal([]byte(raw), &rep); err != nil {
		t.Fatalf("doctor --json must emit one parseable envelope: %v\n%s", err, raw)
	}
	lineage := 0
	for _, c := range rep.Checks {
		if doctorReleaseRouting[c.Name] == "" {
			t.Errorf("a forged line was captured as the unregistered check %+v", c)
		}
		if strings.Contains(c.Name+c.Detail, "forged") {
			t.Errorf("a forged line reached the --json envelope as check %+v", c)
		}
		if c.Name == "lineage" {
			lineage++
		}
	}
	if lineage != 1 {
		t.Errorf("--json carries %d lineage check(s), want exactly 1 (a forged result line would add one)", lineage)
	}
}

// withOutputCapSymlink plants a symbolic link at rel under root and returns
// root (nil-error form for table fixtures).
func withOutputCapSymlink(t *testing.T, root, rel, target string) string {
	t.Helper()
	link := filepath.Join(root, filepath.FromSlash(rel))
	if err := os.MkdirAll(filepath.Dir(link), 0o755); err != nil {
		t.Fatalf("mkdir for %s: %v", rel, err)
	}
	if err := os.Symlink(target, link); err != nil {
		t.Fatalf("symlink %s -> %s: %v", rel, target, err)
	}
	return root
}

// --- advisory only ---------------------------------------------------------------

// TestCheckOutputCapPackHint_NeverFail walks every reachable branch and
// confirms none produces tierFail.
func TestCheckOutputCapPackHint_NeverFail(t *testing.T) {
	scenarios := []struct {
		name  string
		setup func(t *testing.T) string
	}{
		{"match, deselected, not installed", func(t *testing.T) string {
			d := t.TempDir()
			writeFileUnder(t, d, "opencode.jsonc", outputCapProviderConfigJSON("zai-coding-plan", "glm-5.4"))
			return d
		}},
		{"match, deselected, plugin installed", func(t *testing.T) string {
			d := t.TempDir()
			writeFileUnder(t, d, "opencode.jsonc", outputCapProviderConfigJSON("zai-coding-plan", "glm-5.4"))
			writeFileUnder(t, d, packOutputCapPluginRel, string(embeddedOutputCapPackPlugin(t)))
			return d
		}},
		{"match, deselected, opt-out off", func(t *testing.T) string {
			d := t.TempDir()
			writeFileUnder(t, d, "opencode.jsonc", outputCapProviderConfigJSON("zai-coding-plan", "glm-5.4"))
			writeFileUnder(t, d, outputCapOptOutRel, "{\"enabled\": false}\n")
			return d
		}},
		{"match, deselected, opt-out malformed", func(t *testing.T) string {
			d := t.TempDir()
			writeFileUnder(t, d, "opencode.jsonc", outputCapProviderConfigJSON("zai-coding-plan", "glm-5.4"))
			writeFileUnder(t, d, outputCapOptOutRel, "not json")
			return d
		}},
		{"match, deselected, directory at the plugin path", func(t *testing.T) string {
			d := t.TempDir()
			writeFileUnder(t, d, "opencode.jsonc", outputCapProviderConfigJSON("zai-coding-plan", "glm-5.4"))
			writeFileUnder(t, d, packOutputCapPluginRel+"/placeholder", "x")
			return d
		}},
		{"match, deselected, hollowed plugin copy", func(t *testing.T) string {
			d := t.TempDir()
			writeFileUnder(t, d, "opencode.jsonc", outputCapProviderConfigJSON("zai-coding-plan", "glm-5.4"))
			writeFileUnder(t, d, packOutputCapPluginRel, "")
			return d
		}},
		{"match, deselected, symbolic link at the plugin path", func(t *testing.T) string {
			d := t.TempDir()
			writeFileUnder(t, d, "opencode.jsonc", outputCapProviderConfigJSON("zai-coding-plan", "glm-5.4"))
			writeFileUnder(t, d, "elsewhere/plugin.js", string(embeddedOutputCapPackPlugin(t)))
			return withOutputCapSymlink(t, d, packOutputCapPluginRel, filepath.Join(d, "elsewhere", "plugin.js"))
		}},
		{"match, deselected, symbolic link at the opt-out path", func(t *testing.T) string {
			d := t.TempDir()
			writeFileUnder(t, d, "opencode.jsonc", outputCapProviderConfigJSON("zai-coding-plan", "glm-5.4"))
			writeFileUnder(t, d, "elsewhere/opt-out.json", "{\"enabled\": false}\n")
			return withOutputCapSymlink(t, d, outputCapOptOutRel, filepath.Join(d, "elsewhere", "opt-out.json"))
		}},
		{"no match", func(t *testing.T) string {
			d := t.TempDir()
			writeFileUnder(t, d, "opencode.jsonc", `{"provider":{"acme":{}}}`)
			return d
		}},
		{"no config", func(t *testing.T) string { return t.TempDir() }},
		{"unparseable config", func(t *testing.T) string {
			d := t.TempDir()
			writeFileUnder(t, d, "opencode.jsonc", "{ nope")
			return d
		}},
		{"selected", func(t *testing.T) string {
			d := t.TempDir()
			seamInstallInto(t, d)
			return d
		}},
	}
	for _, sc := range scenarios {
		t.Run(sc.name, func(t *testing.T) {
			isolateUserOpencodeConfig(t)
			r := checkOutputCapPackHint(sc.setup(t))
			if r.tier == tierFail {
				t.Fatalf("branch produced tierFail — the check MUST be advisory-only (never FAIL); detail: %s", r.detail)
			}
		})
	}
}

// --- the table mirrors the shipped pack ------------------------------------------

// TestCheckOutputCapPackHint_PatternsMirrorPackPlugin pins the check's data
// table to the embedded pack: same pack name, same live paths, and the same
// ordered rule patterns the plugin tests against "<providerID>/<modelID>".
func TestCheckOutputCapPackHint_PatternsMirrorPackPlugin(t *testing.T) {
	if len(outputCapPackHints) != 1 {
		t.Fatalf("the table carries %d row(s); this test pins the one shipped output-cap pack — extend it deliberately alongside a new row", len(outputCapPackHints))
	}
	h := outputCapPackHints[0]
	if h.pack != zaiOutputCapPackName || h.pluginLive != packOutputCapPluginRel || h.optOutLive != outputCapOptOutRel {
		t.Errorf("table row = %+v; want pack %q, plugin %q, opt-out %q", h, zaiOutputCapPackName, packOutputCapPluginRel, outputCapOptOutRel)
	}
	re := regexp.MustCompile(`pattern:\s*/([^/]+)/i`)
	var want []string
	for _, m := range re.FindAllStringSubmatch(string(embeddedOutputCapPackPlugin(t)), -1) {
		want = append(want, strings.ToLower(m[1]))
	}
	if len(want) == 0 {
		t.Fatalf("no rule pattern found in the embedded pack plugin; the pin is vacuous")
	}
	if strings.Join(h.patterns, "\x00") != strings.Join(want, "\x00") {
		t.Errorf("check patterns = %q; the pack plugin's rule table (in order) = %q — the two MUST match", h.patterns, want)
	}
}

// TestCheckOutputCapPackHint_IsRegistered: the check carries a release-context
// class (an unregistered name fails doctor --json coverage with a synthetic
// FAIL). It reads live user config, so it is control-classed like
// subagent-depth.
func TestCheckOutputCapPackHint_IsRegistered(t *testing.T) {
	if got := doctorReleaseRouting[outputCapPackCheckName]; got != releaseClassControl {
		t.Errorf("release-context class of %q = %q, want %q", outputCapPackCheckName, got, releaseClassControl)
	}
}

// --- the agent workflow the hint relies on ---------------------------------------

// TestCheckOutputCapPackHint_CoreTemplatesStayVendorFree: the two core
// templates that tell the agent to act on the hint name the CHECK
// (output-cap-pack) and never the vendor, the pack, the plugin or the opt-out
// file. This pins THESE TWO FILES only; it is not a corpus-wide check.
func TestCheckOutputCapPackHint_CoreTemplatesStayVendorFree(t *testing.T) {
	vendorToken := regexp.MustCompile(`(?i)(zai|glm|maxoutputtokens)`)
	for _, rel := range []string{
		filepath.Join("..", "..", "templates", "core", ".opencode", "skills", "harness-operator", "SKILL.md"),
		filepath.Join("..", "..", "templates", "core", ".opencode", "commands", "harness.md"),
	} {
		raw, err := os.ReadFile(rel)
		if err != nil {
			t.Fatalf("read %s: %v", rel, err)
		}
		if !strings.Contains(string(raw), outputCapPackCheckName) {
			t.Errorf("%s: the agent workflow must point at the `%s` doctor check by name", rel, outputCapPackCheckName)
		}
		if m := vendorToken.FindString(string(raw)); m != "" {
			t.Errorf("%s: these two templates must stay free of vendor-branded tokens; found %q", rel, m)
		}
	}
}

// --- the two classifiers, entry by entry -----------------------------------------

// outputCapRegularEntry returns the liveEntry readLivePath produces for a
// regular file holding body, read through read — so a failing read is
// constructed without depending on the uid.
func outputCapRegularEntry(t *testing.T, body string, read func(string) ([]byte, error)) liveEntry {
	t.Helper()
	p := filepath.Join(t.TempDir(), "entry")
	if err := os.WriteFile(p, []byte(body), 0o644); err != nil {
		t.Fatalf("write entry: %v", err)
	}
	return readLivePath(p, read)
}

func outputCapFailingRead(string) ([]byte, error) {
	return nil, errors.New("permission denied")
}

// TestCheckOutputCapPackHint_ClassifyPluginEntry (review findings C-F1 /
// D-F2) pins the plugin-path classification on constructed entries: only a
// readable regular file whose bytes equal the embedded unit is "shipped";
// everything else that is not absent is UNVERIFIED and named, because its
// bytes, its loadability and its effect were not established.
func TestCheckOutputCapPackHint_ClassifyPluginEntry(t *testing.T) {
	shipped := []byte("// the shipped unit\n")
	linkTarget := filepath.Join(t.TempDir(), "target.js")
	if err := os.WriteFile(linkTarget, shipped, 0o644); err != nil {
		t.Fatalf("write link target: %v", err)
	}
	link := filepath.Join(t.TempDir(), "link.js")
	if err := os.Symlink(linkTarget, link); err != nil {
		t.Skipf("symlinks unsupported here (%v)", err)
	}
	// A regular file where a parent directory is expected: Lstat of anything
	// below it fails with ENOTDIR, which is neither absent nor inspectable.
	blocker := filepath.Join(t.TempDir(), "file")
	if err := os.WriteFile(blocker, []byte("x"), 0o644); err != nil {
		t.Fatalf("write blocker: %v", err)
	}
	neverOpened := func(string) ([]byte, error) {
		t.Fatalf("an entry that is not a readable regular file must never be opened")
		return nil, nil
	}
	cases := []struct {
		name     string
		entry    liveEntry
		shipped  []byte
		presence outputCapPluginPresence
		regular  bool
		kind     string
		detail   string
	}{
		{"absent", readLivePath(filepath.Join(t.TempDir(), "absent.js"), os.ReadFile), shipped,
			outputCapPluginAbsent, false, "absent", ""},
		{"regular file, bytes equal the embedded unit", outputCapRegularEntry(t, string(shipped), os.ReadFile), shipped,
			outputCapPluginShipped, true, "a regular file", ""},
		{"regular file, different bytes", outputCapRegularEntry(t, string(shipped)+"\n// edited\n", os.ReadFile), shipped,
			outputCapPluginUnverified, true, "a regular file", "a regular file whose content differs from the shipped plugin"},
		{"regular file, read fails", outputCapRegularEntry(t, string(shipped), outputCapFailingRead), shipped,
			outputCapPluginUnverified, true, "a regular file", "a regular file that could not be read"},
		{"directory", readLivePath(t.TempDir(), neverOpened), shipped,
			outputCapPluginUnverified, false, "a directory", "a directory"},
		{"symbolic link", readLivePath(link, neverOpened), shipped,
			outputCapPluginUnverified, false, "a symbolic link", "a symbolic link, which this check does not follow"},
		{"cannot be inspected (a parent component is a file)", readLivePath(filepath.Join(blocker, "child"), neverOpened), shipped,
			outputCapPluginUnverified, false, "an entry that could not be inspected", "an entry that could not be inspected"},
		{"bytes equal, but the embedded unit is unavailable", outputCapRegularEntry(t, string(shipped), os.ReadFile), nil,
			outputCapPluginUnverified, true, "a regular file", "a regular file that was not compared with the shipped plugin"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got := classifyOutputCapPlugin(tc.entry, tc.shipped)
			if got.presence != tc.presence || got.regular != tc.regular || got.kind != tc.kind || got.detail != tc.detail {
				t.Errorf("classifyOutputCapPlugin = %+v; want presence=%d regular=%v kind=%q detail=%q",
					got, tc.presence, tc.regular, tc.kind, tc.detail)
			}
		})
	}
}

// TestCheckOutputCapPackHint_ClassifyOptOutEntry (review findings B-F1 /
// C-F2 / D-F3) pins the opt-out classification on constructed entries. The
// check never follows a link and never opens a non-regular entry, so those
// are UNASSESSED — not "off" — and their line never claims the pack plugin
// treats them as off. A regular file the check cannot read and a directory
// do count as off: the plugin treats a failed read as off.
func TestCheckOutputCapPackHint_ClassifyOptOutEntry(t *testing.T) {
	root := t.TempDir()
	pipe := filepath.Join(root, "pipe")
	if err := syscall.Mkfifo(pipe, 0o644); err != nil {
		t.Skipf("Mkfifo unsupported on this platform/sandbox (%v); cannot exercise a named pipe", err)
	}
	link := filepath.Join(root, "link.json")
	if err := os.Symlink(filepath.Join(root, "target.json"), link); err != nil {
		t.Skipf("symlinks unsupported here (%v)", err)
	}
	// A regular file where a parent directory is expected (see
	// TestCheckOutputCapPackHint_ClassifyPluginEntry).
	blocker := filepath.Join(root, "plainfile")
	if err := os.WriteFile(blocker, []byte("x"), 0o644); err != nil {
		t.Fatalf("write blocker: %v", err)
	}
	neverOpened := func(string) ([]byte, error) {
		t.Fatalf("an entry that is not a readable regular file must never be opened")
		return nil, nil
	}
	cases := []struct {
		name       string
		entry      liveEntry
		state      outputCapOptOutState
		off        bool
		unassessed bool
		kind       string
		says       []string
	}{
		{"absent", readLivePath(filepath.Join(root, "absent.json"), os.ReadFile),
			outputCapOptOutAbsent, false, false, "", nil},
		{"enabled true", outputCapRegularEntry(t, "{\"enabled\": true}\n", os.ReadFile),
			outputCapOptOutOn, false, false, "", nil},
		{"enabled false", outputCapRegularEntry(t, "{\"enabled\": false}\n", os.ReadFile),
			outputCapOptOutOff, true, false, "", []string{"opted out of its cap"}},
		{"malformed json", outputCapRegularEntry(t, "{\"enabled\": ", os.ReadFile),
			outputCapOptOutMalformed, true, false, "", []string{"malformed", "which the pack plugin treats as off"}},
		{"non-object", outputCapRegularEntry(t, "[1]\n", os.ReadFile),
			outputCapOptOutMalformed, true, false, "", []string{"malformed"}},
		{"regular file, read fails", outputCapRegularEntry(t, "{\"enabled\": false}\n", outputCapFailingRead),
			outputCapOptOutUnreadable, true, false, "", []string{"could not be read", "the pack plugin treats a failed read as off"}},
		{"directory", readLivePath(root, os.ReadFile),
			outputCapOptOutDirectory, true, false, "", []string{"holds a directory", "the pack plugin treats a failed read as off"}},
		{"symbolic link (never followed)", readLivePath(link, neverOpened),
			outputCapOptOutSymlink, false, true, "a symbolic link",
			[]string{"a symbolic link", "which this check does not follow", "the pack plugin reads its target", "runtime policy is unassessed"}},
		{"named pipe (never opened)", readLivePath(pipe, neverOpened),
			outputCapOptOutUnassessed, false, true, "a named pipe",
			[]string{"holds a named pipe and was not read", "runtime policy is unassessed"}},
		{"cannot be inspected", readLivePath(filepath.Join(blocker, "child.json"), neverOpened),
			outputCapOptOutUnassessed, false, true, "an entry that could not be inspected",
			[]string{"could not be inspected", "runtime policy is unassessed"}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got := classifyOutputCapOptOut(tc.entry)
			if got.state != tc.state || got.off() != tc.off || got.unassessed() != tc.unassessed || got.kind != tc.kind {
				t.Errorf("classifyOutputCapOptOut = %+v (off=%v unassessed=%v); want state=%d off=%v unassessed=%v kind=%q",
					got, got.off(), got.unassessed(), tc.state, tc.off, tc.unassessed, tc.kind)
			}
			why := got.why(outputCapOptOutRel)
			for _, want := range tc.says {
				if !strings.Contains(why, want) {
					t.Errorf("why = %q; must say %q", why, want)
				}
			}
			for _, banned := range []string{"counts as off", "treats it as off too", "exactly as"} {
				if strings.Contains(why, banned) {
					t.Errorf("why = %q; must not claim %q", why, banned)
				}
			}
			if tc.state == outputCapOptOutAbsent || tc.state == outputCapOptOutOn {
				if why != "" {
					t.Errorf("an absent / on opt-out has nothing to explain; why = %q", why)
				}
			} else if why == "" {
				t.Errorf("why must name the opt-out path and the state; got %q", why)
			}
		})
	}
}

// TestCheckOutputCapPackHint_TableHoldsOneRow (review finding C-F3): the
// check returns the FIRST table row that decides, so a second pack is not
// merely another data row — a row deciding SKIP (its pack selected, or opted
// out) would silence a WARN a later row deserves. The table therefore holds
// exactly one row until an aggregation rule (every row evaluated, WARN over
// INFO over SKIP) is designed and tested alongside a second row.
func TestCheckOutputCapPackHint_TableHoldsOneRow(t *testing.T) {
	if len(outputCapPackHints) != 1 {
		t.Fatalf("outputCapPackHints holds %d rows; checkOutputCapPackHint returns the first row that decides, so a second row needs an aggregation rule first", len(outputCapPackHints))
	}
}
