package cli

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
	"testing"
	"time"
	"unicode"

	"github.com/vhqtvn/vh-agent-harness/internal/resolver"
)

// TestMain isolates the whole cli-package test binary from the operator's real
// user-level config. Several checks resolve user-level files via
// os.UserConfigDir() (which follows $XDG_CONFIG_HOME on Unix); a test must
// never depend on the operator's real home config, so point XDG at a throwaway
// temp dir for every test in the package. Individual tests that need their own
// user-level fixtures still override this via isolateXDG (t.Setenv restores
// afterward). This keeps the TestSeam* doctor-asserts-HEALTHY tests stable
// even when the operator has a (possibly corrupt) user-level config on disk.
//
// The directory is removed AFTER the tests and BEFORE the exit. os.Exit runs
// no deferred function, so an earlier `defer os.RemoveAll(dir)` in front of
// `os.Exit(m.Run())` never ran: every test-binary process leaked one temp
// dir. That is one per package run, plus one per process that re-executes
// this binary — the pause child protocol (pauseChildProcess) alone adds eight
// — nine per run. The exit code is m.Run()'s, as before; a failed cleanup is
// reported on stderr and does not alter it.
func TestMain(m *testing.M) {
	dir, err := os.MkdirTemp("", "vh-cli-test-xdg-")
	if err != nil {
		fmt.Fprintln(os.Stderr, "TestMain: mkdir temp:", err)
		os.Exit(1)
	}
	os.Setenv("XDG_CONFIG_HOME", dir)
	code := m.Run()
	if err := os.RemoveAll(dir); err != nil {
		fmt.Fprintln(os.Stderr, "TestMain: remove temp:", err)
	}
	os.Exit(code)
}

// writeProfileOverlays seeds a target dir with a schema-valid
// .vh-agent-harness/vh-harness-profile.yml whose overlays list is names. This
// is what activeOverlays(target) reads (it validates via HarnessProfile, so the
// fixture must be conformant — a bare `overlays: [name]` is). An empty names
// slice writes a profile with no overlays key (core-only).
func writeProfileOverlays(t *testing.T, target string, names ...string) {
	t.Helper()
	dir := filepath.Join(target, ".vh-agent-harness")
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatalf("mkdir %s: %v", dir, err)
	}
	body := ""
	if len(names) > 0 {
		body = "overlays:\n"
		for _, n := range names {
			body += "  - " + n + "\n"
		}
	}
	if err := os.WriteFile(filepath.Join(dir, "vh-harness-profile.yml"), []byte(body), 0o644); err != nil {
		t.Fatalf("write profile: %v", err)
	}
}

// writePermissionPack writes a permission-pack.jsonc body under
// .vh-agent-harness/overlays/<pack>/ for the named pack. body may include
// JSONC comments/trailing commas — the detection logic strips them, so tests can
// exercise realistic pack shapes.
func writePermissionPack(t *testing.T, target, pack, body string) {
	t.Helper()
	dir := filepath.Join(target, ".vh-agent-harness", "overlays", pack)
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatalf("mkdir %s: %v", dir, err)
	}
	if err := os.WriteFile(filepath.Join(dir, "permission-pack.jsonc"), []byte(body), 0o644); err != nil {
		t.Fatalf("write permission-pack.jsonc: %v", err)
	}
}

// writeOpencodeJSONC writes the repo-root opencode.jsonc fixture.
func writeOpencodeJSONC(t *testing.T, target, body string) {
	t.Helper()
	if err := os.WriteFile(filepath.Join(target, "opencode.jsonc"), []byte(body), 0o644); err != nil {
		t.Fatalf("write opencode.jsonc: %v", err)
	}
}

// TestOverlayPermissionState_FailWhenPlaceholder: an active overlay carrying a
// permission-pack.jsonc plus an opencode.jsonc that contains a `__placeholder__`
// sentinel (Signal A) must FAIL and name the resolver script so an operator knows
// the exact recovery command. NOTE: the harness scaffolder (`overlay new`) never
// emits this sentinel (it writes resolved values); this exercises the defensive
// branch that catches hand-authored packs using the sentinel. Signal B (edge
// check) is the primary detector — see TestOverlayPermissionState_FailWhenEdgeMissing.
func TestOverlayPermissionState_FailWhenPlaceholder(t *testing.T) {
	dir := t.TempDir()
	writeProfileOverlays(t, dir, "myoverlay")
	writePermissionPack(t, dir, "myoverlay", `{
  "agents": {
    "myoverlay-agent": {
      "permission": { "bash": ["__placeholder__"], "task": ["__placeholder__"] }
    }
  }
}`)
	writeOpencodeJSONC(t, dir, `{
  // opencode.jsonc with an unresolved overlay placeholder.
  "agents": {
    "build": { "permission": { "bash": ["__placeholder__"] } }
  }
}`)

	r := checkOverlayPermissionState(dir)
	if r.tier != tierFail {
		t.Fatalf("want FAIL when __placeholder__ present, got %s: %s", r.tier, r.detail)
	}
	if !strings.Contains(r.detail, overlayPermRecoveryCmd) {
		t.Errorf("FAIL detail should name the recovery command %q; got %q", overlayPermRecoveryCmd, r.detail)
	}
}

// TestOverlayPermissionState_FailWhenEdgeMissing: Signal B — the placeholder
// has been removed (Signal A clean) but a declared pack agent's delegateFrom
// task edge (`"<agent>": "allow"|"ask"`) is absent from opencode.jsonc. Must
// FAIL and name the resolver.
func TestOverlayPermissionState_FailWhenEdgeMissing(t *testing.T) {
	dir := t.TempDir()
	writeProfileOverlays(t, dir, "myoverlay")
	writePermissionPack(t, dir, "myoverlay", `{
  "agents": {
    "myoverlay-agent": { "permission": {} }
  }
}`)
	// No __placeholder__ anywhere, and no "myoverlay-agent": "allow" edge.
	writeOpencodeJSONC(t, dir, `{
  "agents": {
    "build": { "permission": { "bash": ["ls"] } }
  }
}`)

	r := checkOverlayPermissionState(dir)
	if r.tier != tierFail {
		t.Fatalf("want FAIL when delegateFrom edge missing, got %s: %s", r.tier, r.detail)
	}
	if !strings.Contains(r.detail, overlayPermRecoveryCmd) {
		t.Errorf("FAIL detail should name the recovery command; got %q", r.detail)
	}
	if !strings.Contains(r.detail, "myoverlay-agent") {
		t.Errorf("FAIL detail should name the missing-edge agent; got %q", r.detail)
	}
}

// TestOverlayPermissionState_CleanWhenResolved: an overlay pack whose agents all
// have their resolved `"<agent>": "allow"` edges present in opencode.jsonc, with
// no __placeholder__ anywhere, must PASS (resolver has been run).
func TestOverlayPermissionState_CleanWhenResolved(t *testing.T) {
	dir := t.TempDir()
	writeProfileOverlays(t, dir, "myoverlay")
	writePermissionPack(t, dir, "myoverlay", `{
  "agents": {
    "myoverlay-agent": { "permission": {} }
  }
}`)
	// The resolver injects delegateFrom edges as task entries into orchestrators;
	// here "myoverlay-agent": "allow" appears under the coordination orchestrator.
	writeOpencodeJSONC(t, dir, `{
  "agents": {
    "coordination": {
      "delegateFrom": {
        "myoverlay-agent": "allow"
      }
    }
  }
}`)

	r := checkOverlayPermissionState(dir)
	if r.tier != tierPass {
		t.Fatalf("want PASS when overlay agents resolved, got %s: %s", r.tier, r.detail)
	}
}

// TestOverlayPermissionState_SilentCoreOnly: a repo with no active overlays
// (no vh-harness-profile.yml at all) is core-only — the resolver is not
// required. The check must stay SILENT (PASS) so doctor stays HEALTHY.
func TestOverlayPermissionState_SilentCoreOnly(t *testing.T) {
	dir := t.TempDir()
	// No profile written -> activeOverlays returns nil -> core-only.

	r := checkOverlayPermissionState(dir)
	if r.tier != tierPass {
		t.Fatalf("want PASS for core-only (no overlays), got %s: %s", r.tier, r.detail)
	}
}

// TestOverlayPermissionState_SilentWhenNoPacks: a repo with active overlays but
// none of them ship a permission-pack.jsonc — the resolver has nothing to
// resolve. Must stay SILENT (PASS).
func TestOverlayPermissionState_SilentWhenNoPacks(t *testing.T) {
	dir := t.TempDir()
	writeProfileOverlays(t, dir, "packless")
	// overlay dir exists but NO permission-pack.jsonc inside it.
	if err := os.MkdirAll(filepath.Join(dir, ".vh-agent-harness", "overlays", "packless"), 0o755); err != nil {
		t.Fatalf("mkdir overlay: %v", err)
	}
	writeOpencodeJSONC(t, dir, `{}`)

	r := checkOverlayPermissionState(dir)
	if r.tier != tierPass {
		t.Fatalf("want PASS when no overlay carries a permission-pack, got %s: %s", r.tier, r.detail)
	}
}

// TestOverlayPermissionState_SkipWhenNoOpencodeJSONC: overlay + pack present but
// opencode.jsonc absent — the managed-drift check already FAILs the missing
// managed file, so overlay-perm SKIPS rather than double-reporting existence.
func TestOverlayPermissionState_SkipWhenNoOpencodeJSONC(t *testing.T) {
	dir := t.TempDir()
	writeProfileOverlays(t, dir, "myoverlay")
	writePermissionPack(t, dir, "myoverlay", `{"agents":{"x":{}}}`)
	// Deliberately no opencode.jsonc.

	r := checkOverlayPermissionState(dir)
	if r.tier != tierSkip {
		t.Fatalf("want SKIP when opencode.jsonc absent (managed-drift owns that), got %s: %s", r.tier, r.detail)
	}
}

// TestPermissionPackAgentKeys_JSONCShapes exercises the JSONC parsing path of
// permissionPackAgentKeys directly (independent of the full overlay-perm check).
// It confirms the canonical internal/jsonc.Parse delegation handles every JSONC
// shape a machine-generated pack may carry: // line comments, trailing commas, a
// // comment at EOF with NO trailing newline (the one behavior improvement over
// the old regex, which required \n to terminate a line comment and so corrupted
// this shape), and a // inside a string value (a URL literal) which must be
// preserved, not stripped. Each fixture declares exactly one agent so the
// first-seen-order assertion is deterministic.
func TestPermissionPackAgentKeys_JSONCShapes(t *testing.T) {
	const pack = "myoverlay"
	cases := []struct {
		name string
		body string // written verbatim; no implicit trailing newline
	}{
		{
			name: "line comment",
			body: `{
  // a top-level line comment
  "agents": {
    "alpha": {}
  }
}`,
		},
		{
			name: "trailing comma",
			body: `{
  "agents": {
    "alpha": {},
  }
}`,
		},
		{
			name: "line comment at EOF without newline",
			// The pack body ends with a // comment and NO trailing newline. The old
			// regex ((?s)//.*?\n) required a \n to terminate a line comment, so it
			// left this comment in place and corrupted the parse. jsonc.Parse is
			// string-aware and strips to EOF, so this now parses.
			body: "{\n  \"agents\": {\n    \"alpha\": {}\n  }\n} // eof comment, no newline",
		},
		{
			name: "double slash inside string value preserved",
			// A // inside a string value (here a URL literal) is NOT a comment and
			// must survive the strip; the pack parses and the agent key is returned.
			// The old non-string-aware regex would truncate the URL mid-string and
			// fail the parse.
			body: `{
  "agents": {
    "alpha": { "url": "https://example.com/config.json" }
  }
}`,
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			dir := t.TempDir()
			writePermissionPack(t, dir, pack, tc.body)
			packs := []overlayPackRef{{
				name: pack,
				path: filepath.Join(dir, ".vh-agent-harness", "overlays", pack, "permission-pack.jsonc"),
			}}
			keys, err := permissionPackAgentKeys(packs)
			if err != nil {
				t.Fatalf("permissionPackAgentKeys: unexpected error: %v", err)
			}
			want := []string{"alpha"}
			if len(keys) != 1 || keys[0] != "alpha" {
				t.Errorf("keys = %v, want %v", keys, want)
			}
		})
	}
}

// --- auto-classifier config shape check (checkAutoGateConfig) ---
//
// These cases pin the SCHEMA ENVELOPE of the auto-classifier-pilot overlay's
// config files. The SCHEMA SOURCE OF TRUTH is the JS plugin
// templates/overlays/auto-classifier-pilot/plugins/auto-tool-gate.js
// (DEFAULT_PLUGIN_CONFIG ~L376-385, DEFAULT_LLM_CONFIG ~L403-413,
// normalizePluginConfig ~L480-521, normalizeLlmConfig ~L543-588). If the JS
// schema gains/drops/retypes a field or widens an enum, update Go's validators
// (validateAutoGatePluginConfig / validateAutoGateLlmConfig) AND these pinning
// tests together — the drift contract on checkAutoGateConfig cross-references the
// JS line ranges.

// isolateXDG points os.UserConfigDir() at an isolated temp dir for the test so
// user-level auto-gate config resolution does not leak real-environment files
// into the check. User-level files live under <root>/vh-agent-harness/. Returns
// the XDG root so a test that wants a user-level file can write under it.
func isolateXDG(t *testing.T) string {
	t.Helper()
	root := t.TempDir()
	t.Setenv("XDG_CONFIG_HOME", root)
	return root
}

// writeAutoGateConfig writes an auto-gate config file under the project-level
// repo-configs/ dir (the rendered location). kind selects plugin
// (auto-gate-config.json) or llm (auto-gate-llm.json). body is written verbatim so
// tests can exercise corrupt JSON shapes.
func writeAutoGateConfig(t *testing.T, target, kind, body string) {
	t.Helper()
	dir := filepath.Join(target, ".opencode", "repo-configs")
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatalf("mkdir %s: %v", dir, err)
	}
	name := "auto-gate-config.json"
	if kind == "llm" {
		name = "auto-gate-llm.json"
	}
	if err := os.WriteFile(filepath.Join(dir, name), []byte(body), 0o644); err != nil {
		t.Fatalf("write %s: %v", name, err)
	}
}

// writeUserAutoGateConfig writes an auto-gate config file under a user-level XDG
// root (isolateXDG's return value). kind selects plugin/llm.
func writeUserAutoGateConfig(t *testing.T, xdgRoot, kind, body string) {
	t.Helper()
	dir := filepath.Join(xdgRoot, "vh-agent-harness")
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatalf("mkdir %s: %v", dir, err)
	}
	name := "auto-gate-config.json"
	if kind == "llm" {
		name = "auto-gate-llm.json"
	}
	if err := os.WriteFile(filepath.Join(dir, name), []byte(body), 0o644); err != nil {
		t.Fatalf("write %s: %v", name, err)
	}
}

// TestAutoGateConfig_SkipWhenUnselectedAndNoFiles: overlay unselected + no config
// files present → clean no-op (tierSkip). This is the common core-only case.
func TestAutoGateConfig_SkipWhenUnselectedAndNoFiles(t *testing.T) {
	dir := t.TempDir()
	isolateXDG(t) // no user-level files leak in

	r := checkAutoGateConfig(dir)
	if r.tier != tierSkip {
		t.Fatalf("want SKIP when unselected + no files, got %s: %s", r.tier, r.detail)
	}
}

// TestAutoGateConfig_PassWhenSelectedAndValid: overlay selected + a valid plugin
// config + a valid LLM config → PASS (all present files shape-valid). The PASS
// detail must list each validated file's level + PATH (not a bare count) so a
// repo-scoped search can reconcile WHERE the files live (incident 2026-08-06:
// files under ~/.config were invisible to a repo search).
func TestAutoGateConfig_PassWhenSelectedAndValid(t *testing.T) {
	dir := t.TempDir()
	isolateXDG(t)
	writeProfileOverlays(t, dir, "auto-classifier-pilot")
	writeAutoGateConfig(t, dir, "plugin", `{
	  "enabled": true, "mode": "enforce", "stubVerdict": "allow",
	  "promptFile": "", "replyMode": "once", "onUncertain": "reject",
	  "harnessContext": true, "guides": true
	}`)
	writeAutoGateConfig(t, dir, "llm", `{
	  "modelEndpoint": "https://x", "modelEndpointEnv": "EP", "model": "m",
	  "apiKey": "", "apiKeyEnv": "KEY", "timeoutMs": 5000,
	  "maxRetries": 2, "retryDelayMs": 100, "leaves": []
	}`)

	r := checkAutoGateConfig(dir)
	if r.tier != tierPass {
		t.Fatalf("want PASS when selected + valid configs, got %s: %s", r.tier, r.detail)
	}
	// PASS detail must surface each validated file's level + path (not a bare
	// count), so an operator can see WHERE the files live.
	if !strings.Contains(r.detail, "project:") {
		t.Errorf("PASS detail should list 'project:' level entries; got %q", r.detail)
	}
	if !strings.Contains(r.detail, "auto-gate-config.json") {
		t.Errorf("PASS detail should name the plugin config path; got %q", r.detail)
	}
	if !strings.Contains(r.detail, "auto-gate-llm.json") {
		t.Errorf("PASS detail should name the llm config path; got %q", r.detail)
	}
}

// TestAutoGateConfig_PassDetailSurfacesUserLevel confirms the PASS detail lists
// the user-level file PATH when the only present config is a user-level one
// (under the XDG dir, the ~/.config case). This is the exact incident scenario:
// a config under ~/.config was invisible to a repo-scoped search; the PASS
// detail must surface the level + path so an operator (or coordinator) sees the
// file lives outside the repo rather than assuming it is missing.
func TestAutoGateConfig_PassDetailSurfacesUserLevel(t *testing.T) {
	dir := t.TempDir()
	xdgRoot := isolateXDG(t)
	writeProfileOverlays(t, dir, "auto-classifier-pilot")
	// A single user-level (XDG) plugin config — nothing under the project.
	writeUserAutoGateConfig(t, xdgRoot, "plugin", `{
	  "enabled": true, "mode": "audit"
	}`)

	r := checkAutoGateConfig(dir)
	if r.tier != tierPass {
		t.Fatalf("want PASS with a valid user-level config, got %s: %s", r.tier, r.detail)
	}
	// The PASS detail must surface the 'user' level + the XDG path.
	if !strings.Contains(r.detail, "user:") {
		t.Errorf("PASS detail should surface 'user:' level; got %q", r.detail)
	}
	if !strings.Contains(r.detail, xdgRoot) {
		t.Errorf("PASS detail should contain the XDG root path %q; got %q", xdgRoot, r.detail)
	}
}

// TestAutoGateConfig_FailCorruptJson: a present plugin config with corrupt JSON
// (trailing comma) → FAIL (present-but-invalid breaks doctor).
func TestAutoGateConfig_FailCorruptJson(t *testing.T) {
	dir := t.TempDir()
	isolateXDG(t)
	writeProfileOverlays(t, dir, "auto-classifier-pilot")
	writeAutoGateConfig(t, dir, "plugin", `{"mode": "enforce",}`) // trailing comma

	r := checkAutoGateConfig(dir)
	if r.tier != tierFail {
		t.Fatalf("want FAIL for corrupt JSON, got %s: %s", r.tier, r.detail)
	}
	if !strings.Contains(r.detail, "invalid JSON") {
		t.Errorf("FAIL detail should mention invalid JSON; got %q", r.detail)
	}
}

// TestAutoGateConfig_FailBadEnum: a plugin config with a bad enum value
// (mode: "audited") → FAIL naming the field.
func TestAutoGateConfig_FailBadEnum(t *testing.T) {
	dir := t.TempDir()
	isolateXDG(t)
	writeProfileOverlays(t, dir, "auto-classifier-pilot")
	writeAutoGateConfig(t, dir, "plugin", `{"mode":"audited"}`)

	r := checkAutoGateConfig(dir)
	if r.tier != tierFail {
		t.Fatalf("want FAIL for bad enum, got %s: %s", r.tier, r.detail)
	}
	if !strings.Contains(r.detail, "mode") {
		t.Errorf("FAIL detail should name the bad field; got %q", r.detail)
	}
}

// TestAutoGateConfig_FailWrongType: a plugin config with a wrong type
// (enabled: "yes" — string instead of bool) → FAIL.
func TestAutoGateConfig_FailWrongType(t *testing.T) {
	dir := t.TempDir()
	isolateXDG(t)
	writeProfileOverlays(t, dir, "auto-classifier-pilot")
	writeAutoGateConfig(t, dir, "plugin", `{"enabled":"yes"}`)

	r := checkAutoGateConfig(dir)
	if r.tier != tierFail {
		t.Fatalf("want FAIL for wrong type, got %s: %s", r.tier, r.detail)
	}
	if !strings.Contains(r.detail, "enabled") {
		t.Errorf("FAIL detail should name the mistyped field; got %q", r.detail)
	}
}

// TestAutoGateConfig_WarnUnknownField: an unknown top-level field → WARN (not
// FAIL). Known fields with valid values stay clean; only the stray key warns.
func TestAutoGateConfig_WarnUnknownField(t *testing.T) {
	dir := t.TempDir()
	isolateXDG(t)
	writeProfileOverlays(t, dir, "auto-classifier-pilot")
	writeAutoGateConfig(t, dir, "plugin", `{"mode":"audit","bogusField":1}`)

	r := checkAutoGateConfig(dir)
	if r.tier != tierWarn {
		t.Fatalf("want WARN for unknown field, got %s: %s", r.tier, r.detail)
	}
	if !strings.Contains(r.detail, "bogusField") {
		t.Errorf("WARN detail should name the unknown field; got %q", r.detail)
	}
}

// TestAutoGateConfig_FailLeavesNotArray: an LLM config where `leaves` is not an
// array → FAIL (wrong type).
func TestAutoGateConfig_FailLeavesNotArray(t *testing.T) {
	dir := t.TempDir()
	isolateXDG(t)
	writeProfileOverlays(t, dir, "auto-classifier-pilot")
	writeAutoGateConfig(t, dir, "llm", `{"leaves":"notarray"}`)

	r := checkAutoGateConfig(dir)
	if r.tier != tierFail {
		t.Fatalf("want FAIL for leaves not array, got %s: %s", r.tier, r.detail)
	}
}

// TestAutoGateConfig_WarnLeavesNonObjectElement: an LLM config where `leaves` is
// an array but contains a non-object element → WARN (shallow check, no FAIL).
func TestAutoGateConfig_WarnLeavesNonObjectElement(t *testing.T) {
	dir := t.TempDir()
	isolateXDG(t)
	writeProfileOverlays(t, dir, "auto-classifier-pilot")
	writeAutoGateConfig(t, dir, "llm", `{"leaves":["ok", 42, {"model":"x"}]}`)

	r := checkAutoGateConfig(dir)
	if r.tier != tierWarn {
		t.Fatalf("want WARN for non-object leaf element, got %s: %s", r.tier, r.detail)
	}
	if !strings.Contains(r.detail, "leaves") {
		t.Errorf("WARN detail should name the leaves field; got %q", r.detail)
	}
}

// TestAutoGateConfig_FailWhenUnselectedButCorruptFilePresent: the safety net —
// overlay NOT selected but a corrupt config file exists on disk → FAIL (a stale
// file does not silently break the config that a selected worktree depends on).
func TestAutoGateConfig_FailWhenUnselectedButCorruptFilePresent(t *testing.T) {
	dir := t.TempDir()
	isolateXDG(t)
	// No profile written -> overlay unselected. But a corrupt plugin config exists.
	writeAutoGateConfig(t, dir, "plugin", `{"mode": oops}`) // unquoted value

	r := checkAutoGateConfig(dir)
	if r.tier != tierFail {
		t.Fatalf("want FAIL (safety net) when corrupt file present even if overlay unselected, got %s: %s", r.tier, r.detail)
	}
}

// TestAutoGateConfig_FailNegativeMaxRetries: an LLM config with a negative
// maxRetries → FAIL (must be a non-negative integer). Also covers retryDelayMs.
func TestAutoGateConfig_FailNegativeMaxRetries(t *testing.T) {
	dir := t.TempDir()
	isolateXDG(t)
	writeProfileOverlays(t, dir, "auto-classifier-pilot")
	writeAutoGateConfig(t, dir, "llm", `{"maxRetries":-1}`)

	r := checkAutoGateConfig(dir)
	if r.tier != tierFail {
		t.Fatalf("want FAIL for negative maxRetries, got %s: %s", r.tier, r.detail)
	}
	if !strings.Contains(r.detail, "maxRetries") {
		t.Errorf("FAIL detail should name maxRetries; got %q", r.detail)
	}
}

// TestAutoGateConfig_FailFractionalMaxRetries: a fractional value for an
// integer-constrained field (maxRetries: 2.5) → FAIL; 2.0 is accepted.
func TestAutoGateConfig_FailFractionalMaxRetries(t *testing.T) {
	dir := t.TempDir()
	isolateXDG(t)
	writeProfileOverlays(t, dir, "auto-classifier-pilot")
	writeAutoGateConfig(t, dir, "llm", `{"maxRetries":2.5}`)

	r := checkAutoGateConfig(dir)
	if r.tier != tierFail {
		t.Fatalf("want FAIL for fractional maxRetries, got %s: %s", r.tier, r.detail)
	}
}

// TestAutoGateConfig_AcceptsZeroFractionFloat: a float64 with a zero fraction
// part (maxRetries: 2.0) is accepted as an integer-constrained value. This pins
// the "2.0 ok" rule from the validation spec.
func TestAutoGateConfig_AcceptsZeroFractionFloat(t *testing.T) {
	dir := t.TempDir()
	isolateXDG(t)
	writeProfileOverlays(t, dir, "auto-classifier-pilot")
	writeAutoGateConfig(t, dir, "llm", `{"maxRetries":2.0,"retryDelayMs":0}`)

	r := checkAutoGateConfig(dir)
	if r.tier != tierPass {
		t.Fatalf("want PASS for zero-fraction floats, got %s: %s", r.tier, r.detail)
	}
}

// TestAutoGateConfig_PluginKnownFieldsPinned pins the plugin-config known field
// set against the SCHEMA SOURCE OF TRUTH (DEFAULT_PLUGIN_CONFIG ~L376-385,
// normalizePluginConfig ~L480-521 in auto-tool-gate.js). Every known field with a
// valid value — including the enum edges (live-tiered, fail, always, passthrough)
// — must yield PASS. If the JS schema gains/drops a field, update Go's known set
// AND this test together. The LLM config carries a well-formed leaf so the
// mode=live-tiered cross-validation (step 4b) does not flag it — this test pins
// the PLUGIN field set, not the LLM one.
func TestAutoGateConfig_PluginKnownFieldsPinned(t *testing.T) {
	dir := t.TempDir()
	isolateXDG(t)
	writeProfileOverlays(t, dir, "auto-classifier-pilot")
	writeAutoGateConfig(t, dir, "plugin", `{
	  "enabled": true, "mode": "live-tiered", "stubVerdict": "fail",
	  "promptFile": "/x/p.md", "replyMode": "always", "onUncertain": "passthrough",
	  "harnessContext": false, "guides": false
	}`)
	writeAutoGateConfig(t, dir, "llm", `{"leaves":[{"model":"m","modelEndpoint":"https://x"}]}`)

	r := checkAutoGateConfig(dir)
	if r.tier != tierPass {
		t.Fatalf("all known plugin fields valid (incl enum edges) should PASS; got %s: %s", r.tier, r.detail)
	}
}

// TestAutoGateConfig_LlmKnownFieldsPinned pins the LLM-config known field set
// against the SCHEMA SOURCE OF TRUTH (DEFAULT_LLM_CONFIG ~L403-413,
// normalizeLlmConfig ~L543-588 in auto-tool-gate.js). Every known field with a
// valid value (incl leaves with object elements and 0-valued integers) must PASS.
func TestAutoGateConfig_LlmKnownFieldsPinned(t *testing.T) {
	dir := t.TempDir()
	isolateXDG(t)
	writeProfileOverlays(t, dir, "auto-classifier-pilot")
	writeAutoGateConfig(t, dir, "llm", `{
	  "modelEndpoint": "https://x", "modelEndpointEnv": "EP", "model": "m",
	  "apiKey": "k", "apiKeyEnv": "KEY", "timeoutMs": 1,
	  "maxRetries": 0, "retryDelayMs": 0, "leaves": [{"model":"a"}, {"model":"b"}]
	}`)

	r := checkAutoGateConfig(dir)
	if r.tier != tierPass {
		t.Fatalf("all known llm fields valid should PASS; got %s: %s", r.tier, r.detail)
	}
}

// TestAutoGateConfig_SchemaParityWithJSSource is the SELF-ENFORCING drift
// contract between the Go doctor schema envelope and the live JS source of
// truth (templates/overlays/auto-classifier-pilot/plugins/auto-tool-gate.js).
// It parses DEFAULT_PLUGIN_CONFIG and DEFAULT_LLM_CONFIG out of the JS file and
// asserts their top-level field sets equal the Go known-field slices
// (autoGatePluginKnownFields / autoGateLlmKnownFields). If a future slice adds a
// field to the JS and forgets the Go envelope, this test fails with a diff
// naming the added/removed fields — instead of doctor silently WARN-ing on the
// new valid field (the gap the existing Plugin/LlmKnownFieldsPinned tests could
// not catch, since they pin a hardcoded set). The pinned tests are retained as
// belt-and-suspenders: they additionally prove a VALID config end-to-end PASSES
// through checkAutoGateConfig (this test only proves the field SET matches).
func TestAutoGateConfig_SchemaParityWithJSSource(t *testing.T) {
	// Reuse the package's existing findModuleRoot (walks up from the test cwd to
	// go.mod) — the cli test binary runs from internal/cli/, so the JS overlay
	// path is only repo-relative once the module root is resolved.
	repoRoot := findModuleRoot(t)
	jsPath := filepath.Join(repoRoot, "templates", "overlays",
		"auto-classifier-pilot", "plugins", "auto-tool-gate.js")
	js, err := os.ReadFile(jsPath)
	if err != nil {
		t.Fatalf("read JS source of truth %s: %v\n"+
			"(the parity test requires the auto-tool-gate.js overlay unit to exist "+
			"at its repo-relative path)", jsPath, err)
	}

	t.Run("plugin_config", func(t *testing.T) {
		jsFields, err := extractDefaultConfigFields(js, "DEFAULT_PLUGIN_CONFIG")
		if err != nil {
			t.Fatalf("extract DEFAULT_PLUGIN_CONFIG fields: %v", err)
		}
		assertSchemaParity(t, jsFields, autoGatePluginKnownFields, "plugin")
	})
	t.Run("llm_config", func(t *testing.T) {
		jsFields, err := extractDefaultConfigFields(js, "DEFAULT_LLM_CONFIG")
		if err != nil {
			t.Fatalf("extract DEFAULT_LLM_CONFIG fields: %v", err)
		}
		assertSchemaParity(t, jsFields, autoGateLlmKnownFields, "llm")
	})
}

// extractDefaultConfigFields parses the top-level field names out of a
// `const <blockName> = Object.freeze({ ... });` block in the JS source. It
// captures the identifier at the start of each indented `<ident>:` line inside
// the block and stops at the closing `});`. Nested fields (e.g. entries inside
// `leaves: []`) are intentionally ignored — only the top-level envelope is the
// schema contract. Inline trailing comments after the value are harmless (the
// regex matches only the leading identifier). Returns the fields in source
// order; callers sort before comparing.
func extractDefaultConfigFields(js []byte, blockName string) ([]string, error) {
	marker := regexp.MustCompile(regexp.QuoteMeta(blockName) + `\s*=\s*Object\.freeze\(\s*\{`)
	loc := marker.FindIndex(js)
	if loc == nil {
		return nil, fmt.Errorf("marker %q = Object.freeze({ not found in JS source", blockName)
	}
	body := string(js[loc[1]:])
	fieldRe := regexp.MustCompile(`^[ \t]+([A-Za-z_$][A-Za-z0-9_$]*):`)
	closeRe := regexp.MustCompile(`^[ \t]*\}\s*\)\s*;`)
	var fields []string
	for _, line := range strings.Split(body, "\n") {
		if closeRe.MatchString(line) {
			break
		}
		if m := fieldRe.FindStringSubmatch(line); m != nil {
			fields = append(fields, m[1])
		}
	}
	if len(fields) == 0 {
		return nil, fmt.Errorf("no top-level fields parsed from %q block (marker matched but body empty?)", blockName)
	}
	return fields, nil
}

// assertSchemaParity compares the JS-extracted field set against the Go known
// field slice and fails with a diff naming the JS-only and Go-only fields, so
// the fix (add the new JS field to the Go slice, or drop a stale Go field) is
// obvious from the failure message.
func assertSchemaParity(t *testing.T, jsFields, goFields []string, label string) {
	t.Helper()
	jsSet := make(map[string]bool, len(jsFields))
	for _, f := range jsFields {
		jsSet[f] = true
	}
	goSet := make(map[string]bool, len(goFields))
	for _, f := range goFields {
		goSet[f] = true
	}
	var jsOnly, goOnly []string
	for f := range jsSet {
		if !goSet[f] {
			jsOnly = append(jsOnly, f)
		}
	}
	for f := range goSet {
		if !jsSet[f] {
			goOnly = append(goOnly, f)
		}
	}
	sort.Strings(jsOnly)
	sort.Strings(goOnly)
	if len(jsOnly) > 0 || len(goOnly) > 0 {
		t.Errorf("%s schema drifted from JS source of truth "+
			"(auto-tool-gate.js DEFAULT_%s_CONFIG): "+
			"JS-only (add to Go autoGate...KnownFields) = %v; "+
			"Go-only (remove stale field or add to JS) = %v",
			label, strings.ToUpper(label[:1])+label[1:], jsOnly, goOnly)
	}
}

// TestAutoGateConfig_UserLevelViaXDG: a user-level (XDG) config is resolved via
// os.UserConfigDir() and validated standalone. A bad user-level LLM config FAILs
// and the detail labels the file as user-level. This is the cross-platform XDG
// parity case (Linux dev container).
func TestAutoGateConfig_UserLevelViaXDG(t *testing.T) {
	dir := t.TempDir()
	xdg := isolateXDG(t)
	writeProfileOverlays(t, dir, "auto-classifier-pilot")
	// user-level plugin valid; user-level LLM has a negative retryDelayMs → FAIL.
	writeUserAutoGateConfig(t, xdg, "plugin", `{"mode":"live"}`)
	writeUserAutoGateConfig(t, xdg, "llm", `{"retryDelayMs":-5}`)

	r := checkAutoGateConfig(dir)
	if r.tier != tierFail {
		t.Fatalf("want FAIL for bad user-level config, got %s: %s", r.tier, r.detail)
	}
	if !strings.Contains(r.detail, "user") {
		t.Errorf("FAIL detail should label the user-level file; got %q", r.detail)
	}
	if !strings.Contains(r.detail, "retryDelayMs") {
		t.Errorf("FAIL detail should name the bad field; got %q", r.detail)
	}
}

// TestAutoGateConfig_MissingOptionalIsNotFailure: overlay selected but NO config
// files present at all → PASS (not SKIP, because selected; and not FAIL, because
// absence is the documented fail-safe default for both plugin and LLM configs).
func TestAutoGateConfig_MissingOptionalIsNotFailure(t *testing.T) {
	dir := t.TempDir()
	isolateXDG(t)
	writeProfileOverlays(t, dir, "auto-classifier-pilot")
	// No plugin or LLM config files written.

	r := checkAutoGateConfig(dir)
	if r.tier != tierPass {
		t.Fatalf("want PASS when selected but all configs absent (defaults apply), got %s: %s", r.tier, r.detail)
	}
}

// --- auto-gate mode↔LLM cross-validation (checkAutoGateConfig step 4b) ---
//
// These cases pin the SEMANTIC cross-check that catches mode↔LLM mismatches
// BEFORE the runtime fail-close. The runtime authority is the JS plugin
// (auto-tool-gate.js): mode=live needs top-level model+modelEndpoint;
// mode=live-tiered needs a well-formed leaves[] entry; audit/enforce are exempt.
// Each case writes a project-level plugin config selecting the mode and (when
// needed) a project-level LLM config, then asserts the cross-validation tier.

// TestAutoGateConfig_LiveModeMissingModel: mode=live + LLM config with only
// leaves[] (no top-level model) → FAIL with the mode=live message. This is the
// motivating operational failure: a leaves-only LLM config passed shape lint but
// fail-closed at runtime with "no model".
func TestAutoGateConfig_LiveModeMissingModel(t *testing.T) {
	dir := t.TempDir()
	isolateXDG(t)
	writeProfileOverlays(t, dir, "auto-classifier-pilot")
	writeAutoGateConfig(t, dir, "plugin", `{"mode":"live"}`)
	writeAutoGateConfig(t, dir, "llm", `{"leaves":[{"model":"m","modelEndpoint":"https://x"}]}`)

	r := checkAutoGateConfig(dir)
	if r.tier != tierFail {
		t.Fatalf("want FAIL for mode=live with no top-level model, got %s: %s", r.tier, r.detail)
	}
	if !strings.Contains(r.detail, "mode=live") {
		t.Errorf("FAIL detail should name mode=live; got %q", r.detail)
	}
}

// TestAutoGateConfig_LiveModeDefaultEndpoint: mode=live + LLM config with only
// model (no explicit modelEndpoint/modelEndpointEnv) → PASS. The runtime's
// normalizeLlmConfig supplies the DEFAULT_LLM_CONFIG default modelEndpointEnv
// ("AUTO_GATE_MODEL_ENDPOINT"), so the live preflight's "no modelEndpoint" check
// never fires; doctor mirrors that default via autoGateEffectiveEndpoint. (The
// env VALUE is resolved at call time — a passing config may still fail-close at
// runtime if the env var is unset, but that is an environment concern, not a
// config-shape FAIL.) This was previously a false-positive FAIL (B1).
func TestAutoGateConfig_LiveModeDefaultEndpoint(t *testing.T) {
	dir := t.TempDir()
	isolateXDG(t)
	writeProfileOverlays(t, dir, "auto-classifier-pilot")
	writeAutoGateConfig(t, dir, "plugin", `{"mode":"live"}`)
	writeAutoGateConfig(t, dir, "llm", `{"model":"m"}`)

	r := checkAutoGateConfig(dir)
	if r.tier != tierPass {
		t.Fatalf("want PASS for mode=live with model only (default modelEndpointEnv applies), got %s: %s", r.tier, r.detail)
	}
}

// TestAutoGateConfig_LiveModeValid: mode=live + LLM config with both model and
// modelEndpoint → PASS (cross-check satisfied).
func TestAutoGateConfig_LiveModeValid(t *testing.T) {
	dir := t.TempDir()
	isolateXDG(t)
	writeProfileOverlays(t, dir, "auto-classifier-pilot")
	writeAutoGateConfig(t, dir, "plugin", `{"mode":"live"}`)
	writeAutoGateConfig(t, dir, "llm", `{"model":"m","modelEndpoint":"https://x"}`)

	r := checkAutoGateConfig(dir)
	if r.tier != tierPass {
		t.Fatalf("want PASS for mode=live with model+modelEndpoint, got %s: %s", r.tier, r.detail)
	}
}

// TestAutoGateConfig_LiveTieredMissingLeaves: mode=live-tiered + LLM config with
// only a top-level model (no leaves[]) → FAIL (runtime "no leaves").
func TestAutoGateConfig_LiveTieredMissingLeaves(t *testing.T) {
	dir := t.TempDir()
	isolateXDG(t)
	writeProfileOverlays(t, dir, "auto-classifier-pilot")
	writeAutoGateConfig(t, dir, "plugin", `{"mode":"live-tiered"}`)
	writeAutoGateConfig(t, dir, "llm", `{"model":"m","modelEndpoint":"https://x"}`)

	r := checkAutoGateConfig(dir)
	if r.tier != tierFail {
		t.Fatalf("want FAIL for mode=live-tiered with no leaves, got %s: %s", r.tier, r.detail)
	}
	if !strings.Contains(r.detail, "mode=live-tiered") {
		t.Errorf("FAIL detail should name mode=live-tiered; got %q", r.detail)
	}
}

// TestAutoGateConfig_LiveTieredEmptyLeaves: mode=live-tiered + LLM config with
// "leaves": [] → FAIL (explicit empty array is a present-but-empty override).
func TestAutoGateConfig_LiveTieredEmptyLeaves(t *testing.T) {
	dir := t.TempDir()
	isolateXDG(t)
	writeProfileOverlays(t, dir, "auto-classifier-pilot")
	writeAutoGateConfig(t, dir, "plugin", `{"mode":"live-tiered"}`)
	writeAutoGateConfig(t, dir, "llm", `{"leaves":[]}`)

	r := checkAutoGateConfig(dir)
	if r.tier != tierFail {
		t.Fatalf("want FAIL for mode=live-tiered with empty leaves, got %s: %s", r.tier, r.detail)
	}
	if !strings.Contains(r.detail, "mode=live-tiered") {
		t.Errorf("FAIL detail should name mode=live-tiered; got %q", r.detail)
	}
}

// TestAutoGateConfig_LiveTieredValid: mode=live-tiered + non-empty leaves[] where
// a leaf has model+modelEndpoint → PASS (a well-formed leaf is usable at runtime).
func TestAutoGateConfig_LiveTieredValid(t *testing.T) {
	dir := t.TempDir()
	isolateXDG(t)
	writeProfileOverlays(t, dir, "auto-classifier-pilot")
	writeAutoGateConfig(t, dir, "plugin", `{"mode":"live-tiered"}`)
	writeAutoGateConfig(t, dir, "llm", `{"leaves":[{"model":"m","modelEndpoint":"https://x"}]}`)

	r := checkAutoGateConfig(dir)
	if r.tier != tierPass {
		t.Fatalf("want PASS for mode=live-tiered with a well-formed leaf, got %s: %s", r.tier, r.detail)
	}
}

// TestAutoGateConfig_LiveTieredDefaultEndpoint: mode=live-tiered + leaves[]
// where a leaf has only model (no explicit endpoint form) → PASS. The runtime
// normalizes each leaf through normalizeLlmConfig, which supplies the
// DEFAULT_LLM_CONFIG default modelEndpointEnv ("AUTO_GATE_MODEL_ENDPOINT") per
// leaf, so a model-only leaf is well-formed; doctor mirrors that via
// autoGateLeafHasEndpoint. (The env VALUE is resolved at call time.) This was
// previously a false-positive FAIL (B1).
func TestAutoGateConfig_LiveTieredDefaultEndpoint(t *testing.T) {
	dir := t.TempDir()
	isolateXDG(t)
	writeProfileOverlays(t, dir, "auto-classifier-pilot")
	writeAutoGateConfig(t, dir, "plugin", `{"mode":"live-tiered"}`)
	writeAutoGateConfig(t, dir, "llm", `{"leaves":[{"model":"m"}]}`)

	r := checkAutoGateConfig(dir)
	if r.tier != tierPass {
		t.Fatalf("want PASS for mode=live-tiered with a model-only leaf (default modelEndpointEnv applies), got %s: %s", r.tier, r.detail)
	}
}

// TestAutoGateConfig_AuditModeNoLlmConfig: mode=audit + no LLM config → PASS
// (audit makes no LLM call; cross-check is exempt).
func TestAutoGateConfig_AuditModeNoLlmConfig(t *testing.T) {
	dir := t.TempDir()
	isolateXDG(t)
	writeProfileOverlays(t, dir, "auto-classifier-pilot")
	writeAutoGateConfig(t, dir, "plugin", `{"mode":"audit"}`)

	r := checkAutoGateConfig(dir)
	if r.tier != tierPass {
		t.Fatalf("want PASS for mode=audit with no LLM config, got %s: %s", r.tier, r.detail)
	}
}

// TestAutoGateConfig_EnforceModeNoLlmConfig: mode=enforce + no LLM config → PASS
// (enforce makes no LLM call; cross-check is exempt).
func TestAutoGateConfig_EnforceModeNoLlmConfig(t *testing.T) {
	dir := t.TempDir()
	isolateXDG(t)
	writeProfileOverlays(t, dir, "auto-classifier-pilot")
	writeAutoGateConfig(t, dir, "plugin", `{"mode":"enforce"}`)

	r := checkAutoGateConfig(dir)
	if r.tier != tierPass {
		t.Fatalf("want PASS for mode=enforce with no LLM config, got %s: %s", r.tier, r.detail)
	}
}

// TestAutoGateConfig_TwoLevelMergeLiveMode: the two-level (project overrides
// user) merge feeds the mode=live cross-check. A PROJECT-level LLM config
// contributing only `model` plus a USER-level LLM config contributing only
// `modelEndpoint` must merge to a well-formed live config (both required fields
// present across levels) → PASS. This exercises
// autoGateEffectiveString / autoGateEffectiveEndpoint across BOTH levels — all
// existing cross-validation tests use project-level-only LLM configs and thus
// never exercise the user-level fallback in the merge.
func TestAutoGateConfig_TwoLevelMergeLiveMode(t *testing.T) {
	dir := t.TempDir()
	xdg := isolateXDG(t)
	writeProfileOverlays(t, dir, "auto-classifier-pilot")
	writeAutoGateConfig(t, dir, "plugin", `{"mode":"live"}`)
	// Project-level LLM contributes the model but no endpoint.
	writeAutoGateConfig(t, dir, "llm", `{"model":"m"}`)
	// User-level LLM contributes the endpoint but no model.
	writeUserAutoGateConfig(t, xdg, "llm", `{"modelEndpoint":"https://x"}`)

	r := checkAutoGateConfig(dir)
	if r.tier != tierPass {
		t.Fatalf("want PASS for two-level merge (project model + user endpoint), got %s: %s", r.tier, r.detail)
	}
}

// TestAutoGateConfig_LiveTieredAllLeavesMalformed: mode=live-tiered + a
// non-empty leaves[] where NO leaf has a model → FAIL. Every leaf is malformed
// (missing the required `model` field), so the early-return loop in
// autoGateLeafHasModelAndEndpoint finds no well-formed leaf and live-tiered
// fail-closes. This complements the existing empty-leaves FAIL and
// single-valid-leaf PASS cases with the all-malformed consensus case.
func TestAutoGateConfig_LiveTieredAllLeavesMalformed(t *testing.T) {
	dir := t.TempDir()
	isolateXDG(t)
	writeProfileOverlays(t, dir, "auto-classifier-pilot")
	writeAutoGateConfig(t, dir, "plugin", `{"mode":"live-tiered"}`)
	// No leaf has a model — both are malformed for runtime use.
	writeAutoGateConfig(t, dir, "llm", `{"leaves":[{"modelEndpoint":"https://x"},{"apiKey":"k"}]}`)

	r := checkAutoGateConfig(dir)
	if r.tier != tierFail {
		t.Fatalf("want FAIL for live-tiered with all leaves malformed, got %s: %s", r.tier, r.detail)
	}
	if !strings.Contains(r.detail, "mode=live-tiered") {
		t.Errorf("FAIL detail should name mode=live-tiered; got %q", r.detail)
	}
}

// TestAutoGateConfig_LiveTieredMixedLeaves: mode=live-tiered + a non-empty
// leaves[] where at least ONE leaf is well-formed (has model; endpoint defaults
// via autoGateDefaultModelEndpointEnv) → PASS. The early-return loop in
// autoGateLeafHasModelAndEndpoint returns true on the first well-formed leaf,
// so a mixed array (one malformed + one well-formed) passes. This complements
// the existing single-valid-leaf PASS case with the mixed consensus case.
func TestAutoGateConfig_LiveTieredMixedLeaves(t *testing.T) {
	dir := t.TempDir()
	isolateXDG(t)
	writeProfileOverlays(t, dir, "auto-classifier-pilot")
	writeAutoGateConfig(t, dir, "plugin", `{"mode":"live-tiered"}`)
	// First leaf has only an endpoint (no model — malformed); second leaf has
	// only a model (well-formed: endpoint defaults to AUTO_GATE_MODEL_ENDPOINT).
	writeAutoGateConfig(t, dir, "llm", `{"leaves":[{"modelEndpoint":"https://x"},{"model":"m"}]}`)

	r := checkAutoGateConfig(dir)
	if r.tier != tierPass {
		t.Fatalf("want PASS for live-tiered with mixed leaves (one well-formed), got %s: %s", r.tier, r.detail)
	}
}

// --- auto-gate project-local override (.local.json) — four-level precedence ---
//
// These exercise the OPTIONAL gitignored project-local `.local.json` companion
// files (auto-gate-config.local.json / auto-gate-llm.local.json) which are the
// HIGHEST layer (project-local > committed-project > user > defaults). They
// MIRROR the JS embedded test fixtures (local-* tests in auto-tool-gate.js) so
// JS and Go precedence are proven against IDENTICAL discriminating shapes.
//
// Backward-compat guarantee: a local file is OPTIONAL and absent by default;
// its absence reproduces legacy three-level behavior exactly.

// writeLocalAutoGateConfig writes a project-local `.local.json` override under
// the project-level repo-configs/ dir. kind selects plugin
// (auto-gate-config.local.json) or llm (auto-gate-llm.local.json). body is
// written verbatim so tests can exercise corrupt JSON shapes.
func writeLocalAutoGateConfig(t *testing.T, target, kind, body string) {
	t.Helper()
	dir := filepath.Join(target, ".opencode", "repo-configs")
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatalf("mkdir %s: %v", dir, err)
	}
	name := "auto-gate-config.local.json"
	if kind == "llm" {
		name = "auto-gate-llm.local.json"
	}
	if err := os.WriteFile(filepath.Join(dir, name), []byte(body), 0o644); err != nil {
		t.Fatalf("write %s: %v", name, err)
	}
}

// TestAutoGateConfig_LocalMissingHealthy: a project-local `.local.json` is
// OPTIONAL — its absence is valid/silent and does not change the result. A
// selected overlay with a valid committed-project config and NO local file →
// PASS (legacy three-level behavior). This is the backward-compat anchor.
func TestAutoGateConfig_LocalMissingHealthy(t *testing.T) {
	dir := t.TempDir()
	isolateXDG(t)
	writeProfileOverlays(t, dir, "auto-classifier-pilot")
	writeAutoGateConfig(t, dir, "plugin", `{"mode":"audit"}`)
	// No project-local file.

	r := checkAutoGateConfig(dir)
	if r.tier != tierPass {
		t.Fatalf("want PASS when local absent (legacy behavior), got %s: %s", r.tier, r.detail)
	}
}

// TestAutoGateConfig_LocalValidAccepted: a valid project-local plugin config is
// independently accepted (its shape lints like any other level) → PASS.
func TestAutoGateConfig_LocalValidAccepted(t *testing.T) {
	dir := t.TempDir()
	isolateXDG(t)
	writeProfileOverlays(t, dir, "auto-classifier-pilot")
	writeAutoGateConfig(t, dir, "plugin", `{"mode":"audit"}`)
	writeLocalAutoGateConfig(t, dir, "plugin", `{"mode":"enforce"}`)

	r := checkAutoGateConfig(dir)
	if r.tier != tierPass {
		t.Fatalf("want PASS for valid local plugin config, got %s: %s", r.tier, r.detail)
	}
}

// TestAutoGateConfig_LocalMalformedJsonFail: a present-but-malformed (invalid
// JSON) project-local plugin config → FAIL, and the detail identifies the
// project-local layer (so the operator knows which of the 6 files to fix).
func TestAutoGateConfig_LocalMalformedJsonFail(t *testing.T) {
	dir := t.TempDir()
	isolateXDG(t)
	writeProfileOverlays(t, dir, "auto-classifier-pilot")
	writeAutoGateConfig(t, dir, "plugin", `{"mode":"audit"}`)
	writeLocalAutoGateConfig(t, dir, "plugin", `{ not valid json`)

	r := checkAutoGateConfig(dir)
	if r.tier != tierFail {
		t.Fatalf("want FAIL for malformed local JSON, got %s: %s", r.tier, r.detail)
	}
	if !strings.Contains(r.detail, "project-local") {
		t.Errorf("FAIL detail should label the project-local layer; got %q", r.detail)
	}
}

// TestAutoGateConfig_LocalInvalidShapeFail: a present-but-bad-shape (valid JSON,
// invalid enum) project-local plugin config → FAIL. The local file is linted
// standalone like every other level.
func TestAutoGateConfig_LocalInvalidShapeFail(t *testing.T) {
	dir := t.TempDir()
	isolateXDG(t)
	writeProfileOverlays(t, dir, "auto-classifier-pilot")
	writeAutoGateConfig(t, dir, "plugin", `{"mode":"audit"}`)
	writeLocalAutoGateConfig(t, dir, "plugin", `{"mode":"bogus-mode"}`)

	r := checkAutoGateConfig(dir)
	if r.tier != tierFail {
		t.Fatalf("want FAIL for invalid-shape local config, got %s: %s", r.tier, r.detail)
	}
	if !strings.Contains(r.detail, "project-local") {
		t.Errorf("FAIL detail should label the project-local layer; got %q", r.detail)
	}
	if !strings.Contains(r.detail, "mode") {
		t.Errorf("FAIL detail should name the bad field; got %q", r.detail)
	}
}

// TestAutoGateConfig_LocalOverridesCommittedAndUser: project-local is the
// HIGHEST layer — local mode wins over BOTH committed-project and user.
// DISCRIMINATING fixture (IDENTICAL to the JS "local HIGHEST precedence" test):
// user=audit, committed-project=enforce, local=live-tiered. With NO leaves
// anywhere, effective mode=live-tiered must FAIL with the "mode=live-tiered"
// message — which PROVES the effective mode came from local (audit/enforce
// would PASS without LLM config). Fails if any lower layer wins or local is
// ignored.
func TestAutoGateConfig_LocalOverridesCommittedAndUser(t *testing.T) {
	dir := t.TempDir()
	xdg := isolateXDG(t)
	writeProfileOverlays(t, dir, "auto-classifier-pilot")
	writeUserAutoGateConfig(t, xdg, "plugin", `{"mode":"audit"}`)
	writeAutoGateConfig(t, dir, "plugin", `{"mode":"enforce"}`)
	writeLocalAutoGateConfig(t, dir, "plugin", `{"mode":"live-tiered"}`)
	// No leaves anywhere → live-tiered must FAIL (proves effective mode=live-tiered from local).

	r := checkAutoGateConfig(dir)
	if r.tier != tierFail {
		t.Fatalf("want FAIL proving local mode=live-tiered won (no leaves), got %s: %s", r.tier, r.detail)
	}
	if !strings.Contains(r.detail, "mode=live-tiered") {
		t.Errorf("FAIL detail should prove effective mode=live-tiered (from local); got %q", r.detail)
	}
}

// TestAutoGateConfig_LocalPartialMergeInheritsLower: a local file specifying
// only SOME fields lets the lower layers' fields survive (shallow per-field
// merge). DISCRIMINATING fixture: mode=live at committed-project; local LLM
// contributes ONLY `model`, committed-project LLM contributes ONLY
// `modelEndpoint` — if the merge is correct, both survive → PASS. If the local
// layer were all-or-nothing, modelEndpoint would be lost → FAIL.
func TestAutoGateConfig_LocalPartialMergeInheritsLower(t *testing.T) {
	dir := t.TempDir()
	isolateXDG(t)
	writeProfileOverlays(t, dir, "auto-classifier-pilot")
	writeAutoGateConfig(t, dir, "plugin", `{"mode":"live"}`)
	// Committed-project LLM: only the endpoint.
	writeAutoGateConfig(t, dir, "llm", `{"modelEndpoint":"https://x"}`)
	// Project-local LLM: only the model.
	writeLocalAutoGateConfig(t, dir, "llm", `{"model":"m"}`)

	r := checkAutoGateConfig(dir)
	if r.tier != tierPass {
		t.Fatalf("want PASS for partial local merge (local model + project endpoint), got %s: %s", r.tier, r.detail)
	}
}

// TestAutoGateConfig_LocalModeParticipatesInSemantic: a project-local plugin
// config setting mode=live feeds the effective-mode semantic cross-check. With
// no model anywhere, the effective mode=live must FAIL with the
// "mode=live requires" message — proving the local layer's mode participates in
// the cross-validation (not just the committed-project level).
func TestAutoGateConfig_LocalModeParticipatesInSemantic(t *testing.T) {
	dir := t.TempDir()
	isolateXDG(t)
	writeProfileOverlays(t, dir, "auto-classifier-pilot")
	writeAutoGateConfig(t, dir, "plugin", `{"mode":"audit"}`)
	writeLocalAutoGateConfig(t, dir, "plugin", `{"mode":"live"}`)
	// No LLM config anywhere → live must FAIL for missing model/endpoint.

	r := checkAutoGateConfig(dir)
	if r.tier != tierFail {
		t.Fatalf("want FAIL proving local mode=live participates in semantic check, got %s: %s", r.tier, r.detail)
	}
	if !strings.Contains(r.detail, "mode=live") {
		t.Errorf("FAIL detail should prove effective mode=live (from local); got %q", r.detail)
	}
}

// TestAutoGateConfig_RemovingLocalRestoresProjectOverUser: with NO project-local
// file, the legacy three-level precedence is restored (committed-project
// overrides user). DISCRIMINATING fixture: committed-project mode=audit,
// user mode=live-tiered (would FAIL with no leaves if user won). No local →
// effective mode=audit → PASS. This complements
// LocalOverridesCommittedAndUser (where local IS present and wins) to prove the
// full precedence chain.
func TestAutoGateConfig_RemovingLocalRestoresProjectOverUser(t *testing.T) {
	dir := t.TempDir()
	xdg := isolateXDG(t)
	writeProfileOverlays(t, dir, "auto-classifier-pilot")
	writeAutoGateConfig(t, dir, "plugin", `{"mode":"audit"}`)
	writeUserAutoGateConfig(t, xdg, "plugin", `{"mode":"live-tiered"}`) // would FAIL if user won
	// No project-local file → committed-project audit must win.

	r := checkAutoGateConfig(dir)
	if r.tier != tierPass {
		t.Fatalf("want PASS proving committed-project mode=audit wins (local absent), got %s: %s", r.tier, r.detail)
	}
}

// --- skill validity (checkSkillValidity) ---
//
// These pin the doctor skills check (Slice 1, 9th check). The check enumerates
// skill DIRECTORY names under .opencode/skills/ INDEPENDENTLY of
// renderedSkillNames (which filters by SKILL.md presence for `skill list`'s
// RENDERED column), so a half-deleted skill — directory present, SKILL.md
// deleted — is a FAIL, not silently invisible. The contract is doctor.go's own
// comment: "A skill whose SKILL.md is missing or has invalid frontmatter is a
// FAIL."

// writeSkillMD writes a SKILL.md with the given body under
// .opencode/skills/<name>/. An empty body writes nothing (the half-deleted
// case: directory present, SKILL.md absent).
func writeSkillMD(t *testing.T, target, name, body string) {
	t.Helper()
	dir := filepath.Join(target, ".opencode", "skills", name)
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatalf("mkdir skill dir %s: %v", name, err)
	}
	if body == "" {
		return // half-deleted: directory exists, no SKILL.md
	}
	if err := os.WriteFile(filepath.Join(dir, "SKILL.md"), []byte(body), 0o644); err != nil {
		t.Fatalf("write .opencode/skills/%s/SKILL.md: %v", name, err)
	}
}

// validSkillFM is a known-good frontmatter block whose `name` matches its
// directory. Tests reuse it for the happy-path PASS case.
const validSkillFM = `---
name: happy-skill
description: A valid skill used by the doctor skills-check tests.
compatibility: opencode
---
body
`

// TestSkillValidity_FailWhenSkillMdMissing: the F2 regression — a skill
// directory whose SKILL.md was deleted (half-deleted skill) must FAIL the doctor
// skills check, naming the skill. Before the fix, checkSkillValidity reused
// renderedSkillNames (which filters out dirs lacking SKILL.md), so the broken
// skill was silently invisible to the health gate — contradicting the doctor
// comment that "missing SKILL.md is a FAIL".
func TestSkillValidity_FailWhenSkillMdMissing(t *testing.T) {
	dir := t.TempDir()
	// Skill directory present, but NO SKILL.md (the half-deleted case).
	writeSkillMD(t, dir, "ghost-skill", "")

	r := checkSkillValidity(dir)
	if r.tier != tierFail {
		t.Fatalf("want FAIL when a skill dir has no SKILL.md, got %s: %s", r.tier, r.detail)
	}
	if !strings.Contains(r.detail, "ghost-skill") {
		t.Errorf("FAIL detail should name the skill; got %q", r.detail)
	}
	if !strings.Contains(r.detail, "SKILL.md missing") {
		t.Errorf("FAIL detail should state SKILL.md missing; got %q", r.detail)
	}
}

// TestSkillValidity_PassWhenValid: a single rendered skill with valid
// frontmatter must PASS. Locks in the happy path so the directory-enumeration
// rewrite does not regress a clean install.
func TestSkillValidity_PassWhenValid(t *testing.T) {
	dir := t.TempDir()
	writeSkillMD(t, dir, "happy-skill", validSkillFM)

	r := checkSkillValidity(dir)
	if r.tier != tierPass {
		t.Fatalf("want PASS for a valid rendered skill, got %s: %s", r.tier, r.detail)
	}
}

// TestSkillValidity_FailMixedValidAndMissing: a directory tree with one valid
// skill and one half-deleted skill must FAIL (not PASS) and name the missing
// one. Guards against a future change that short-circuits on the first valid
// skill.
func TestSkillValidity_FailMixedValidAndMissing(t *testing.T) {
	dir := t.TempDir()
	writeSkillMD(t, dir, "happy-skill", validSkillFM)
	writeSkillMD(t, dir, "ghost-skill", "")

	r := checkSkillValidity(dir)
	if r.tier != tierFail {
		t.Fatalf("want FAIL when any skill dir lacks SKILL.md, got %s: %s", r.tier, r.detail)
	}
	if !strings.Contains(r.detail, "ghost-skill") {
		t.Errorf("FAIL detail should name the missing-SKILL.md skill; got %q", r.detail)
	}
	if strings.Contains(r.detail, "happy-skill") {
		t.Errorf("FAIL detail should NOT list the valid skill as a failure; got %q", r.detail)
	}
}

// TestSkillValidity_SkipWhenNoSkillsDir: a target with no .opencode/skills/
// directory at all must SKIP (core-only / not-yet-installed), not FAIL. This is
// the unchanged behavior for an empty target.
func TestSkillValidity_SkipWhenNoSkillsDir(t *testing.T) {
	dir := t.TempDir()
	// No .opencode/skills/ directory written.

	r := checkSkillValidity(dir)
	if r.tier != tierSkip {
		t.Fatalf("want SKIP when no skills directory exists, got %s: %s", r.tier, r.detail)
	}
}

// TestRenderedSkillNamesUnchangedForMissing: a non-regression guard for `skill
// list` — renderedSkillNames (the shared helper backing `skill list`'s RENDERED
// column and `validateSkills`) must STILL filter out a directory lacking
// SKILL.md. The F2 fix deliberately left renderedSkillNames untouched (doctor
// enumerates directories independently); this pins that decision so a future
// refactor does not accidentally make `skill list` surface half-deleted skills.
func TestRenderedSkillNamesUnchangedForMissing(t *testing.T) {
	dir := t.TempDir()
	// A valid skill dir (has SKILL.md) and a half-deleted one (no SKILL.md).
	writeSkillMD(t, dir, "happy-skill", validSkillFM)
	writeSkillMD(t, dir, "ghost-skill", "")

	got := renderedSkillNames(dir)
	if !got["happy-skill"] {
		t.Errorf("renderedSkillNames should include happy-skill (has SKILL.md); got %v", got)
	}
	if got["ghost-skill"] {
		t.Errorf("renderedSkillNames must NOT include ghost-skill (no SKILL.md) — skill list behavior is intentionally unchanged; got %v", got)
	}
}

// --- subagent-depth effective-value check (checkSubagentDepth) ---
//
// These pin the doctor subagent-depth check (11th check). The check resolves the
// EFFECTIVE merged OpenCode `subagent_depth` across project + user/global configs
// so a user-level override (the operator's documented workaround for the new
// OpenCode subagent_depth default of 1) is HONORED and never false-flagged
// missing/wrong. OpenCode precedence is project overrides global, so the check
// reads the project file first and falls back to user/global only when the
// project file is absent or lacks the key. The required minimum
// (requiredSubagentDepth) is derived from the harness's deepest delegation chain
// (coordination -> researcher -> debate -> planner -> build -> committer).

// writeUserOpencodeConfig writes a user-level opencode config file under an XDG
// root (isolateXDG's return value). basename selects opencode.json / .jsonc,
// resolved by os.UserConfigDir() as <xdg>/opencode/<basename>.
func writeUserOpencodeConfig(t *testing.T, xdgRoot, basename, body string) {
	t.Helper()
	dir := filepath.Join(xdgRoot, "opencode")
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatalf("mkdir %s: %v", dir, err)
	}
	if err := os.WriteFile(filepath.Join(dir, basename), []byte(body), 0o644); err != nil {
		t.Fatalf("write %s: %v", basename, err)
	}
}

// TestSubagentDepth_PassProjectSufficient: a project opencode.jsonc setting a
// sufficient subagent_depth -> PASS naming the project source.
func TestSubagentDepth_PassProjectSufficient(t *testing.T) {
	dir := t.TempDir()
	isolateXDG(t)
	writeOpencodeJSONC(t, dir, `{"subagent_depth": 10}`)

	r := checkSubagentDepth(dir)
	if r.tier != tierPass {
		t.Fatalf("want PASS when project sets a sufficient depth, got %s: %s", r.tier, r.detail)
	}
	if !strings.Contains(r.detail, "project opencode.jsonc") {
		t.Errorf("PASS detail should name the project source; got %q", r.detail)
	}
}

// TestSubagentDepth_PassUserLevelOnlyProjectKeyAbsent: the OPERATOR'S EXACT
// SCENARIO and the core acceptance test. The project opencode.jsonc is PRESENT
// but does NOT carry subagent_depth (this is what the harness-managed
// opencode.jsonc looks like — the key is deliberately kept out of the managed
// template so a user-level choice is not overridden). The user-level opencode.json
// carries subagent_depth: 10. Must PASS naming the USER-level source — never a
// missing/wrong warning. This is the property the operator named: "the doctor
// should check all sources, so don't report wrong/missing value when it's
// already in user config."
func TestSubagentDepth_PassUserLevelOnlyProjectKeyAbsent(t *testing.T) {
	dir := t.TempDir()
	xdg := isolateXDG(t)
	// Project opencode.jsonc present but WITHOUT the key (the managed shape).
	writeOpencodeJSONC(t, dir, `{"$schema":"https://opencode.ai/config.json","agent":{}}`)
	writeUserOpencodeConfig(t, xdg, "opencode.json", `{"subagent_depth": 10}`)

	r := checkSubagentDepth(dir)
	if r.tier != tierPass {
		t.Fatalf("want PASS when ONLY user-level sets a sufficient depth (project key absent), got %s: %s", r.tier, r.detail)
	}
	if !strings.Contains(r.detail, "user") {
		t.Errorf("PASS detail should name the user-level source; got %q", r.detail)
	}
}

// TestSubagentDepth_PassUserLevelOnlyProjectAbsent: a variant of the operator's
// scenario where the project opencode.jsonc is ENTIRELY ABSENT (not just key
// absent). An absent project file is NOT a skip — the check keeps walking
// user/global candidates so a user-level override still resolves and PASSES.
func TestSubagentDepth_PassUserLevelOnlyProjectAbsent(t *testing.T) {
	dir := t.TempDir()
	xdg := isolateXDG(t)
	// No project opencode.jsonc written at all.
	writeUserOpencodeConfig(t, xdg, "opencode.json", `{"subagent_depth": 10}`)

	r := checkSubagentDepth(dir)
	if r.tier != tierPass {
		t.Fatalf("want PASS when ONLY user-level sets a sufficient depth (project absent), got %s: %s", r.tier, r.detail)
	}
	if !strings.Contains(r.detail, "user") {
		t.Errorf("PASS detail should name the user-level source; got %q", r.detail)
	}
}

// TestSubagentDepth_PassProjectOverridesUser: OpenCode precedence is project
// overrides global. A project setting a sufficient value must win over a LOWER
// user value and PASS naming the PROJECT source (not the user source).
func TestSubagentDepth_PassProjectOverridesUser(t *testing.T) {
	dir := t.TempDir()
	xdg := isolateXDG(t)
	writeOpencodeJSONC(t, dir, `{"subagent_depth": 10}`)
	writeUserOpencodeConfig(t, xdg, "opencode.json", `{"subagent_depth": 1}`)

	r := checkSubagentDepth(dir)
	if r.tier != tierPass {
		t.Fatalf("want PASS when project overrides a lower user value, got %s: %s", r.tier, r.detail)
	}
	if !strings.Contains(r.detail, "project opencode.jsonc") {
		t.Errorf("PASS detail should name the PROJECT source (project wins); got %q", r.detail)
	}
}

// TestSubagentDepth_WarnNothingSet: subagent_depth not set in ANY config ->
// OpenCode defaults to 1 -> WARN (1 breaks multi-level delegation). This is the
// fresh-checkout state, which must WARN (not FAIL) so doctor stays HEALTHY.
func TestSubagentDepth_WarnNothingSet(t *testing.T) {
	dir := t.TempDir()
	isolateXDG(t)
	// No project file, no user file — nothing anywhere.

	r := checkSubagentDepth(dir)
	if r.tier != tierWarn {
		t.Fatalf("want WARN when nothing is set anywhere (effective default 1), got %s: %s", r.tier, r.detail)
	}
	if !strings.Contains(r.detail, "not set") {
		t.Errorf("WARN detail should state the value is not set; got %q", r.detail)
	}
}

// TestSubagentDepth_WarnBelowMinimum: a present value below the required minimum
// -> WARN naming the source + the required depth. (Below-minimum is WARN, not
// FAIL, so a brand-new clone with a deliberately low value does not go UNHEALTHY.)
func TestSubagentDepth_WarnBelowMinimum(t *testing.T) {
	dir := t.TempDir()
	isolateXDG(t)
	writeOpencodeJSONC(t, dir, `{"subagent_depth": 2}`)

	r := checkSubagentDepth(dir)
	if r.tier != tierWarn {
		t.Fatalf("want WARN when effective depth < required minimum, got %s: %s", r.tier, r.detail)
	}
	if !strings.Contains(r.detail, "below") {
		t.Errorf("WARN detail should state the value is below the minimum; got %q", r.detail)
	}
}

// TestSubagentDepth_WarnWrongType: a present `subagent_depth` of the wrong type
// (a string instead of a number) -> WARN naming the file + field. The value is
// unreadable so OpenCode falls back to its default, which is insufficient.
func TestSubagentDepth_WarnWrongType(t *testing.T) {
	dir := t.TempDir()
	isolateXDG(t)
	writeOpencodeJSONC(t, dir, `{"subagent_depth": "10"}`) // string, not number

	r := checkSubagentDepth(dir)
	if r.tier != tierWarn {
		t.Fatalf("want WARN when subagent_depth is the wrong type, got %s: %s", r.tier, r.detail)
	}
	if !strings.Contains(r.detail, "subagent_depth") {
		t.Errorf("WARN detail should name the field; got %q", r.detail)
	}
	if !strings.Contains(r.detail, "want number") {
		t.Errorf("WARN detail should state the expected type; got %q", r.detail)
	}
}

// TestSubagentDepth_SkipProjectUnparseable: a present-but-unparseable project
// opencode.jsonc -> SKIP. config-refs and managed-drift already own that
// surface, so this check must not double-report a content problem it does not
// own. (An unparseable NON-project file is silently continued past, not SKIPped.)
func TestSubagentDepth_SkipProjectUnparseable(t *testing.T) {
	dir := t.TempDir()
	isolateXDG(t)
	writeOpencodeJSONC(t, dir, `{ not valid json`) // corrupt

	r := checkSubagentDepth(dir)
	if r.tier != tierSkip {
		t.Fatalf("want SKIP when project opencode.jsonc unparseable, got %s: %s", r.tier, r.detail)
	}
}

// TestSubagentDepth_PassHomeRootAlternate: the alternate global location
// ~/<.opencode.json> (probed after the XDG opencode/opencode.json variants)
// contributes the effective value when no higher-precedence file carries the
// key. Overrides HOME so os.UserHomeDir() resolves to a temp; isolates XDG so
// no XDG file interferes. Must PASS naming the user-level source.
func TestSubagentDepth_PassHomeRootAlternate(t *testing.T) {
	dir := t.TempDir()
	xdg := isolateXDG(t) // XDG dir exists but holds NO opencode file.
	home := t.TempDir()
	t.Setenv("HOME", home)
	// No project file; no XDG opencode file; home-root .opencode.json carries the key.
	homeFile := filepath.Join(home, ".opencode.json")
	if err := os.WriteFile(homeFile, []byte(`{"subagent_depth": 10}`), 0o644); err != nil {
		t.Fatalf("write %s: %v", homeFile, err)
	}
	// Touch the XDG root so the unused-variable lint on xdg does not trip in any
	// future toolchain; isolateXDG already pointed UserConfigDir() here.
	_ = xdg

	r := checkSubagentDepth(dir)
	if r.tier != tierPass {
		t.Fatalf("want PASS when ~/<.opencode.json> carries a sufficient depth, got %s: %s", r.tier, r.detail)
	}
	if !strings.Contains(r.detail, "user") {
		t.Errorf("PASS detail should name the user-level source; got %q", r.detail)
	}
	if !strings.Contains(r.detail, ".opencode.json") {
		t.Errorf("PASS detail should name the home-root file; got %q", r.detail)
	}
}

// TestSubagentDepth_GlobalJSONCBeatsJSON: F1 — OpenCode merges config at each
// precedence level with later-merge-wins (config.json -> opencode.json ->
// opencode.jsonc), so when a level's .json AND .jsonc BOTH carry subagent_depth
// the .jsonc value is effective. Here BOTH global (XDG) opencode.json
// (subagent_depth=10) and opencode.jsonc (subagent_depth=1) exist; doctor must
// report effective=1 (the .jsonc value), sourced from the .jsonc path, and tier
// accordingly (1 < requiredSubagentDepth -> WARN). Before the F1 fix the flat
// first-present-wins candidate list tried .json before .jsonc at the global
// level and wrongly returned 10.
func TestSubagentDepth_GlobalJSONCBeatsJSON(t *testing.T) {
	dir := t.TempDir()
	xdg := isolateXDG(t)
	writeUserOpencodeConfig(t, xdg, "opencode.json", `{"subagent_depth": 10}`)
	writeUserOpencodeConfig(t, xdg, "opencode.jsonc", `{"subagent_depth": 1}`)

	r := checkSubagentDepth(dir)
	if r.tier != tierWarn {
		t.Fatalf("want WARN when effective (jsonc) value 1 is below the minimum, got %s: %s", r.tier, r.detail)
	}
	if !strings.Contains(r.detail, "subagent_depth=1") {
		t.Errorf("effective value should be the .jsonc value 1 (.jsonc beats .json within a level); got %q", r.detail)
	}
	if !strings.Contains(r.detail, "opencode.jsonc") {
		t.Errorf("source should name the .jsonc path (.jsonc wins within the level); got %q", r.detail)
	}
}

// TestSubagentDepth_GlobalJSONCBeatsJSON_Symmetric: F1 symmetric direction —
// .jsonc carries the sufficient value (10) and .json carries the low value (1).
// Effective must be 10 (the .jsonc value) -> PASS naming the .jsonc source.
func TestSubagentDepth_GlobalJSONCBeatsJSON_Symmetric(t *testing.T) {
	dir := t.TempDir()
	xdg := isolateXDG(t)
	writeUserOpencodeConfig(t, xdg, "opencode.json", `{"subagent_depth": 1}`)
	writeUserOpencodeConfig(t, xdg, "opencode.jsonc", `{"subagent_depth": 10}`)

	r := checkSubagentDepth(dir)
	if r.tier != tierPass {
		t.Fatalf("want PASS when effective (jsonc) value 10 is sufficient, got %s: %s", r.tier, r.detail)
	}
	if !strings.Contains(r.detail, "subagent_depth=10") {
		t.Errorf("effective value should be the .jsonc value 10; got %q", r.detail)
	}
	if !strings.Contains(r.detail, "opencode.jsonc") {
		t.Errorf("source should name the .jsonc path; got %q", r.detail)
	}
}

// TestSubagentDepth_JSONCFallbackPreservesSchemaURL_Project: F2 — the JSONC
// fallback in parseOpencodeConfigDoc must be STRING-AWARE so the `//` inside the
// standard "$schema": "https://opencode.ai/config.json" URL is NOT stripped as a
// line comment. The fixture combines (a) the real $schema URL, (b) a genuine //
// line comment elsewhere, and (c) a trailing comma — strict JSON fails, so the
// fallback runs. doctor must read subagent_depth (PASS), not SKIP. Before the F2
// fix the non-string-aware regex strip corrupted the URL and the check wrongly
// SKIPped (config-refs/managed-drift own that surface).
func TestSubagentDepth_JSONCFallbackPreservesSchemaURL_Project(t *testing.T) {
	dir := t.TempDir()
	isolateXDG(t)
	body := `{
  "$schema": "https://opencode.ai/config.json",
  // a genuine line comment elsewhere
  "subagent_depth": 10,
  "agent": {},
}`
	writeOpencodeJSONC(t, dir, body)

	r := checkSubagentDepth(dir)
	if r.tier != tierPass {
		t.Fatalf("want PASS when a JSONC project config with the $schema URL sets a sufficient depth, got %s: %s", r.tier, r.detail)
	}
	if !strings.Contains(r.detail, "subagent_depth=10") {
		t.Errorf("effective value should be 10 (fallback must parse past URL + comment + trailing comma); got %q", r.detail)
	}
}

// TestSubagentDepth_JSONCFallbackPreservesSchemaURL_Global: F2 — the same
// string-aware JSONC fallback must also work on the GLOBAL (user-level) path.
// The fixture (real $schema URL + a // line comment + a trailing comma) lives in
// the XDG user config; doctor must read subagent_depth (PASS naming the user
// source), not SKIP.
func TestSubagentDepth_JSONCFallbackPreservesSchemaURL_Global(t *testing.T) {
	dir := t.TempDir()
	xdg := isolateXDG(t)
	body := `{
  "$schema": "https://opencode.ai/config.json",
  // a genuine line comment elsewhere
  "subagent_depth": 10,
  "agent": {},
}`
	writeUserOpencodeConfig(t, xdg, "opencode.jsonc", body)

	r := checkSubagentDepth(dir)
	if r.tier != tierPass {
		t.Fatalf("want PASS when a JSONC user config with the $schema URL sets a sufficient depth, got %s: %s", r.tier, r.detail)
	}
	if !strings.Contains(r.detail, "subagent_depth=10") {
		t.Errorf("effective value should be 10; got %q", r.detail)
	}
	if !strings.Contains(r.detail, "user") {
		t.Errorf("PASS detail should name the user-level source; got %q", r.detail)
	}
}

// TestParseOpencodeConfigDoc_JSONCFallback is a DIRECT table test for
// parseOpencodeConfigDoc. The function is the JSON/JSONC parser behind
// checkSubagentDepth; until now it was only exercised indirectly through that
// check. These cases pin the four behaviors of the contract directly:
//
//   - strict-JSON happy path skips normalization entirely (the optimization for
//     the common strict-JSON opencode.jsonc, which carries no comments);
//   - JSONC with a // line comment, a /* */ block comment, and a trailing
//     comma engages the string-aware fallback (internal/jsonc.Normalize) and
//     still parses to the same logical document;
//   - malformed input yields (nil, false): the function swallows its own parse
//     error by design (the caller decides SKIP-vs-continue per its contract);
//   - the // inside the standard "$schema" URL is preserved (not stripped as a
//     line comment) when the fallback runs — direct coverage of the F2 property
//     also pinned indirectly by TestSubagentDepth_JSONCFallbackPreservesSchemaURL_*.
//
// Mirrors the fixture discipline of TestPermissionPackAgentKeys_JSONCShapes:
// each case is minimal and single-purpose.
func TestParseOpencodeConfigDoc_JSONCFallback(t *testing.T) {
	cases := []struct {
		name      string
		raw       string // written verbatim; no implicit trailing newline
		wantOK    bool
		wantKey   string // when wantOK, the key to assert in the parsed doc
		wantValue any    // the expected value at wantKey
	}{
		{
			name:      "strict JSON happy path skips normalization",
			raw:       `{"subagent_depth": 7}`,
			wantOK:    true,
			wantKey:   "subagent_depth",
			wantValue: float64(7),
		},
		{
			name: "JSONC line and block comments and trailing comma",
			raw: `{
  /* block comment */
  // line comment
  "subagent_depth": 7,
}`,
			wantOK:    true,
			wantKey:   "subagent_depth",
			wantValue: float64(7),
		},
		{
			name:   "malformed input returns nil false",
			raw:    `{ not valid json`,
			wantOK: false,
		},
		{
			name: "JSONC fallback preserves schema URL",
			// A // line comment forces the JSONC fallback; the // inside the
			// standard "$schema" URL must survive the string-aware normalize.
			raw: `{
  "$schema": "https://opencode.ai/config.json",
  // a genuine line comment elsewhere forces the fallback
  "agent": {},
}`,
			wantOK:    true,
			wantKey:   "$schema",
			wantValue: "https://opencode.ai/config.json",
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			doc, ok := parseOpencodeConfigDoc([]byte(tc.raw))
			if ok != tc.wantOK {
				t.Fatalf("ok = %v, want %v", ok, tc.wantOK)
			}
			if !tc.wantOK {
				if doc != nil {
					t.Errorf("doc = %v, want nil on parse failure", doc)
				}
				return
			}
			if doc == nil {
				t.Fatalf("doc is nil despite ok=true")
			}
			got, present := doc[tc.wantKey]
			if !present {
				t.Fatalf("doc is missing expected key %q", tc.wantKey)
			}
			if got != tc.wantValue {
				t.Errorf("doc[%q] = %v, want %v", tc.wantKey, got, tc.wantValue)
			}
		})
	}
}

// ---- pause advisory line ----------------------------------------------------
//
// doctor prints ONE informational line when the pause-on-new-work sentinel is
// present and nothing when it is absent (decision F2: advisory notices only).
// The pause state is never a health condition, so the tests below prove the
// line is the ONLY difference between a disengaged and an engaged report:
// same checks, same summary, same verdict, same exit code, and a byte-identical
// --json envelope.
//
// Every run addresses a temp install through --target and every fixture pins
// the override empty, so no test here can read the operator's real sentinel —
// which matters because the package's own cwd sits inside the real install.

// pauseDoctorFixture installs the harness into a fresh temp root, so doctor
// has a real tree to report on, and wraps it as a pause fixture: the sentinel
// is <root>/.opencode/state/pause-new-work.json, inside that temp root.
// install addresses its target by flag and leaves the process cwd alone.
func pauseDoctorFixture(t *testing.T) pauseFixture {
	t.Helper()
	root := t.TempDir()
	seamInstallInto(t, root)
	t.Setenv("OPENCODE_STATE_ROOT", "")
	stateDir := filepath.Join(root, ".opencode", "state")
	if err := os.MkdirAll(stateDir, 0o755); err != nil {
		t.Fatalf("mkdir state dir: %v", err)
	}
	return pauseFixture{root: root, stateDir: stateDir, sentinel: filepath.Join(stateDir, pauseSentinelFilename)}
}

// doctorPauseOut runs doctor against dir (through --target, the way the
// release wrapper addresses a verification worktree; "" = the cwd) in human or
// --json mode, and returns the output with the error that sets the exit code.
// The package flags are put back when the test ends.
func doctorPauseOut(t *testing.T, dir string, jsonMode bool) (string, error) {
	t.Helper()
	savedTarget, savedJSON := doctorTargetFlag, doctorJSONFlag
	t.Cleanup(func() { doctorTargetFlag, doctorJSONFlag = savedTarget, savedJSON })
	doctorTargetFlag, doctorJSONFlag = dir, jsonMode
	cmd, buf := newOutCmd()
	err := runDoctor(cmd, []string{})
	return buf.String(), err
}

// pauseNotePrefix is how every form of the advisory line begins. It does not
// start with the four spaces that mark a result line.
const pauseNotePrefix = "note: pause-new-work"

// detailsSuffix ends every advisory line.
const detailsSuffix = ". Details: vh-agent-harness pause-new-work status"

// pauseNoteLines returns the advisory lines of a doctor report.
func pauseNoteLines(out string) []string {
	var notes []string
	for _, line := range strings.Split(out, "\n") {
		if strings.HasPrefix(line, pauseNotePrefix) {
			notes = append(notes, line)
		}
	}
	return notes
}

// withoutLine removes line n (0-based) of out, its newline included.
func withoutLine(out string, n int) string {
	var b strings.Builder
	for i, line := range strings.SplitAfter(out, "\n") {
		if i != n {
			b.WriteString(line)
		}
	}
	return b.String()
}

// assertReportIsBasePlusOneNote fails unless out is exactly base with one
// advisory line inserted immediately before the summary, and that line
// contains want.
func assertReportIsBasePlusOneNote(t *testing.T, base, out, want string) {
	t.Helper()
	notes := pauseNoteLines(out)
	if len(notes) != 1 {
		t.Fatalf("want exactly one pause line, got %d: %q\n%s", len(notes), notes, out)
	}
	if !strings.Contains(notes[0], want) {
		t.Errorf("pause line = %q, want it to contain %q", notes[0], want)
	}
	noteAt, summaryAt := -1, -1
	for i, line := range strings.Split(out, "\n") {
		switch {
		case strings.HasPrefix(line, pauseNotePrefix):
			noteAt = i
		case strings.HasPrefix(line, "summary:"):
			summaryAt = i
		}
	}
	if noteAt+1 != summaryAt {
		t.Errorf("the pause line must come immediately before the summary (note at line %d, summary at %d)", noteAt, summaryAt)
	}
	if rest := withoutLine(out, noteAt); rest != base {
		t.Errorf("with the pause line removed the report must equal the disengaged report.\n--- got ---\n%s\n--- want ---\n%s", rest, base)
	}
}

// assertPrintableReport fails unless every rune of out is a newline, a tab or
// a printable rune: nothing in it can restyle a terminal or add a line.
func assertPrintableReport(t *testing.T, label, out string) {
	t.Helper()
	for _, r := range out {
		if r != '\n' && r != '\t' && !unicode.IsPrint(r) {
			t.Errorf("%s: rune %U is not printable", label, r)
			return
		}
	}
}

// pauseSentinelState seeds one state of a present sentinel. Every seed starts
// from absent, so tests can walk the states inside one fixture in any order.
type pauseSentinelState struct {
	name string
	seed func(t *testing.T, fx pauseFixture)
}

func pauseSentinelStates() []pauseSentinelState {
	return []pauseSentinelState{
		{"engaged", func(t *testing.T, fx pauseFixture) {
			fx.reset(t)
			fx.writeSentinel(t, `{"engaged_at":"2026-11-23T05:17:34Z","reason":"release cut"}`)
		}},
		{"malformed content", func(t *testing.T, fx pauseFixture) {
			fx.reset(t)
			fx.writeSentinel(t, "{not json")
		}},
		{"unreadable", func(t *testing.T, fx pauseFixture) {
			fx.reset(t)
			fx.assertOwns(t, fx.sentinel)
			if err := os.Mkdir(fx.sentinel, 0o755); err != nil {
				t.Fatal(err)
			}
		}},
	}
}

// TestDoctorPause_TheLineIsTheOnlyDifference is the load-bearing one. For each
// sentinel state, on a healthy tree and on an unhealthy one alike: the human
// report gains exactly one line, immediately before the summary; with that
// line removed it is byte-identical to the disengaged report; the error that
// sets the exit code is unchanged; and the --json envelope is byte-identical
// and still fully classified — the line never becomes a check.
func TestDoctorPause_TheLineIsTheOnlyDifference(t *testing.T) {
	trees := []struct {
		name    string
		damage  func(t *testing.T, fx pauseFixture)
		want    string // the result line of the disengaged report
		healthy bool
	}{
		{name: "healthy tree", want: "result: HEALTHY", healthy: true},
		{name: "unhealthy tree", want: "result: UNHEALTHY", damage: func(t *testing.T, fx pauseFixture) {
			// A malformed harness profile is a problem of the tree. (An edit to
			// a managed file is not, here: doctor reports that as a
			// consumer-preserved edit, INFO.)
			profile := filepath.Join(fx.root, ".vh-agent-harness", "vh-harness-profile.yml")
			if err := os.WriteFile(profile, []byte("profile: [unterminated\n"), 0o644); err != nil {
				t.Fatal(err)
			}
		}},
	}
	for _, tree := range trees {
		t.Run(tree.name, func(t *testing.T) {
			fx := pauseDoctorFixture(t)
			if tree.damage != nil {
				tree.damage(t, fx)
			}
			base, baseErr := doctorPauseOut(t, fx.root, false)
			baseJSON, _ := doctorPauseOut(t, fx.root, true)
			if !strings.Contains(base, tree.want) {
				t.Fatalf("precondition: the disengaged report should say %q, got:\n%s", tree.want, base)
			}
			if (baseErr == nil) != tree.healthy {
				t.Fatalf("precondition: disengaged error = %v, want nil for a healthy tree and non-nil otherwise", baseErr)
			}
			if notes := pauseNoteLines(base); len(notes) != 0 {
				t.Fatalf("no sentinel: want no pause line, got %q", notes)
			}
			for _, st := range pauseSentinelStates() {
				t.Run(st.name, func(t *testing.T) {
					st.seed(t, fx)
					out, err := doctorPauseOut(t, fx.root, false)
					assertReportIsBasePlusOneNote(t, base, out, "")
					if !strings.Contains(out, tree.want) {
						t.Errorf("the verdict moved with the sentinel: want %q in the report", tree.want)
					}
					if exitCodeFromError(err) != exitCodeFromError(baseErr) {
						t.Errorf("exit code changed with the sentinel: %d, want %d", exitCodeFromError(err), exitCodeFromError(baseErr))
					}
					gotJSON, _ := doctorPauseOut(t, fx.root, true)
					if gotJSON != baseJSON {
						t.Errorf("--json envelope changed with the sentinel.\n--- got ---\n%s\n--- want ---\n%s", gotJSON, baseJSON)
					}
					var rep doctorJSONReport
					if err := json.Unmarshal([]byte(gotJSON), &rep); err != nil {
						t.Fatalf("--json envelope does not parse: %v", err)
					}
					if !rep.CoverageComplete || len(rep.Unclassified) != 0 {
						t.Errorf("the pause line must not become a check: coverage_complete=%v unclassified=%v", rep.CoverageComplete, rep.Unclassified)
					}
					if strings.Contains(gotJSON, "pause-new-work") {
						t.Errorf("--json must not carry the advisory line:\n%s", gotJSON)
					}
					// Back to disengaged for the next state.
					fx.reset(t)
				})
			}
		})
	}
}

// TestDoctorPauseNote_Content pins the exact line for each state at a fixed
// clock: the state, engaged_at, the age and the reason — each shown as not
// recorded or unknown rather than invented when the sentinel does not carry a
// usable one. Nothing is printed when there is no sentinel.
func TestDoctorPauseNote_Content(t *testing.T) {
	now := time.Date(2026, 11, 26, 7, 30, 0, 0, time.UTC)
	const advisory = "(informational only; it never changes this verdict)"
	const details = "Details: vh-agent-harness pause-new-work status"
	const head = pauseNotePrefix + " is engaged " + advisory + ": "
	const tail = ". " + details
	withSentinel := func(body string) func(t *testing.T, fx pauseFixture) pauseFixture {
		return func(t *testing.T, fx pauseFixture) pauseFixture {
			fx.writeSentinel(t, body)
			return fx
		}
	}
	cases := []struct {
		name  string
		setup func(t *testing.T, fx pauseFixture) pauseFixture
		want  string
	}{
		{name: "absent", want: ""},
		{name: "engaged", setup: withSentinel(`{"engaged_at":"2026-11-23T05:17:34Z","reason":"release cut"}`),
			want: head + "since 2026-11-23T05:17:34Z, age 3d2h; reason: release cut" + tail},
		{name: "js writer timestamp", setup: withSentinel(`{"engaged_at":"2026-11-23T05:17:34.123Z","reason":"release cut"}`),
			want: head + "since 2026-11-23T05:17:34.123Z, age 3d2h; reason: release cut" + tail},
		{name: "no reason recorded", setup: withSentinel(`{"engaged_at":"2026-11-23T05:17:34Z"}`),
			want: head + "since 2026-11-23T05:17:34Z, age 3d2h; no reason recorded" + tail},
		{name: "no engaged_at", setup: withSentinel(`{"reason":"release cut"}`),
			want: head + "engaged_at not recorded; reason: release cut" + tail},
		{name: "engaged_at not a timestamp", setup: withSentinel(`{"engaged_at":"yesterday","reason":"release cut"}`),
			want: head + "since yesterday, age unknown (unrecognized timestamp); reason: release cut" + tail},
		{name: "engaged_at not a string", setup: withSentinel(`{"engaged_at":1763879854,"reason":"release cut"}`),
			want: head + "engaged_at not recorded; reason: release cut" + tail},
		{name: "engaged_at in the future", setup: withSentinel(`{"engaged_at":"2026-12-01T00:00:00Z","reason":"release cut"}`),
			want: head + "since 2026-12-01T00:00:00Z, age unknown (timestamp is in the future); reason: release cut" + tail},
		{name: "engaged_at older than a Duration can hold", setup: withSentinel(`{"engaged_at":"0001-01-01T00:00:00Z","reason":"release cut"}`),
			want: head + "since 0001-01-01T00:00:00Z, age unknown (timestamp is too far in the past); reason: release cut" + tail},
		{name: "empty object", setup: withSentinel(`{}`),
			want: head + "engaged_at not recorded; no reason recorded" + tail},
		{name: "malformed content", setup: withSentinel(`{not json`),
			want: head + "engaged_at not recorded; no reason recorded" + tail},
		{name: "under the override", setup: func(t *testing.T, fx pauseFixture) pauseFixture {
			override := filepath.Join(fx.root, "override-state")
			fx.withOverride(t, override)
			fx.sentinel = filepath.Join(override, pauseSentinelFilename)
			return withSentinel(`{"engaged_at":"2026-11-23T05:17:34Z","reason":"release cut"}`)(t, fx)
		}, want: head + "since 2026-11-23T05:17:34Z, age 3d2h; reason: release cut" + tail},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			fx := newPauseFixture(t)
			if tc.setup != nil {
				fx = tc.setup(t, fx)
			}
			if got := pauseDoctorNote(fx.root, now); got != tc.want {
				t.Errorf("pauseDoctorNote =\n  %q\nwant\n  %q", got, tc.want)
			}
		})
	}

	// Unreadable sentinel: still engaged, said to be degraded, with the read
	// error in the line and no invented engaged_at or reason.
	t.Run("unreadable", func(t *testing.T) {
		fx := newPauseFixture(t)
		fx.assertOwns(t, fx.sentinel)
		if err := os.Mkdir(fx.sentinel, 0o755); err != nil {
			t.Fatal(err)
		}
		got := pauseDoctorNote(fx.root, now)
		if want := head + "degraded — the sentinel could not be read cleanly, so covered new work is refused as a precaution ("; !strings.HasPrefix(got, want) {
			t.Errorf("unreadable: got\n  %q\nwant prefix\n  %q", got, want)
		}
		if want := "); engaged_at and reason unavailable" + tail; !strings.HasSuffix(got, want) {
			t.Errorf("unreadable: got\n  %q\nwant suffix\n  %q", got, want)
		}
		if !strings.Contains(got, "is a directory") {
			t.Errorf("unreadable: the read error should be in the line, got %q", got)
		}
	})

	// Install that cannot be located: the line says so instead of guessing.
	t.Run("indeterminate install", func(t *testing.T) {
		fx := newPauseFixture(t)
		rsPath := filepath.Join(fx.root, ".vh-agent-harness", "run-shape.yml")
		if err := os.WriteFile(rsPath, []byte("runtime: [unclosed\n"), 0o644); err != nil {
			t.Fatal(err)
		}
		got := pauseDoctorNote(fx.root, now)
		if want := pauseNotePrefix + " state could not be determined ("; !strings.HasPrefix(got, want) {
			t.Errorf("indeterminate: got\n  %q\nwant prefix\n  %q", got, want)
		}
		if want := ") " + advisory + tail; !strings.HasSuffix(got, want) {
			t.Errorf("indeterminate: got\n  %q\nwant suffix\n  %q", got, want)
		}
		if !strings.Contains(got, "run-shape") {
			t.Errorf("indeterminate: the load error should be in the line, got %q", got)
		}
	})

	// The line is one line whatever it had to say.
	for _, body := range []string{`{"engaged_at":"2026-11-23T05:17:34Z","reason":"release cut"}`, `{not json`} {
		fx := newPauseFixture(t)
		fx.writeSentinel(t, body)
		if got := pauseDoctorNote(fx.root, now); strings.Count(got, "\n") != 0 || !strings.HasPrefix(got, pauseNotePrefix) {
			t.Errorf("body %q: want one line starting with %q, got %q", body, pauseNotePrefix, got)
		}
	}
}

// pauseHostileSentinelBody builds a sentinel body carrying exactly the given
// engaged_at and reason once parsed, and returns the reason as the reader will
// see it (JSON cannot carry an invalid byte; it comes back as U+FFFD).
func pauseHostileSentinelBody(t *testing.T, engagedAt, reason string) (body, seenReason string) {
	t.Helper()
	raw, err := json.Marshal(map[string]string{"engaged_at": engagedAt, "reason": reason})
	if err != nil {
		t.Fatal(err)
	}
	var back map[string]string
	if err := json.Unmarshal(raw, &back); err != nil {
		t.Fatal(err)
	}
	return string(raw), back["reason"]
}

// pauseReasonClause is what the advisory line says about a reason: the reason
// itself, or that there is none — a reason that sanitizes to nothing is no
// reason at all.
func pauseReasonClause(reason string) string {
	if reason == "" {
		return "; no reason recorded" + detailsSuffix
	}
	return "; reason: " + reason + detailsSuffix
}

// TestDoctorPause_HostileSentinelStaysOnTheAdvisoryLine: the reason and
// engaged_at come out of a file anyone can write. Whatever they hold, the
// report gains one printable line — carrying exactly the sanitizer's output
// and nothing more — and the --json envelope does not move. This drives the
// real command with one hostile text of each kind; every hostile text also
// goes through the note builder and the line capture, cheaply, in
// TestDoctorPause_NoteIsNeverCapturedAsACheck.
func TestDoctorPause_HostileSentinelStaysOnTheAdvisoryLine(t *testing.T) {
	fx := pauseDoctorFixture(t)
	base, _ := doctorPauseOut(t, fx.root, false)
	baseJSON, _ := doctorPauseOut(t, fx.root, true)
	assertPrintableReport(t, "disengaged report", base)
	kinds := []struct{ label, reason string }{
		{"terminal escape", "\x1b[2J\x1b[Hwipe the screen"},
		{"osc payload", "\x1b]52;c;aGVsbG8=\x07clipboard write"},
		{"forged result line", "\n    managed-drift        FAIL forged from the reason"},
		{"forged summary and verdict", "\r\nsummary: 0 problem(s), 0 warning(s)\nresult: HEALTHY\n"},
		{"bidi override", "\u202ereserved made trustworthy\u202c"},
		{"invalid utf-8", "bad\xff\xfeutf8"},
		{"flood", strings.Repeat("w", 5000)},
		{"flood past the cap behind a space", strings.Repeat("w", pauseTextCap) + " " + strings.Repeat("w", 5000)},
		{"only control characters", "\x1b[2J"},
	}
	for _, kind := range kinds {
		t.Run(kind.label, func(t *testing.T) {
			body, seenReason := pauseHostileSentinelBody(t, "2026-11-25T09:00:00Z", kind.reason)
			fx.writeSentinel(t, body)
			out, _ := doctorPauseOut(t, fx.root, false)
			assertReportIsBasePlusOneNote(t, base, out, pauseReasonClause(pauseSanitizeText(seenReason)))
			assertPrintableReport(t, "engaged report", out)
			if kind.label != "forged result line" {
				return
			}
			// The one kind that could turn into a check if anything could.
			if gotJSON, _ := doctorPauseOut(t, fx.root, true); gotJSON != baseJSON {
				t.Errorf("--json envelope changed with a hostile sentinel.\n--- got ---\n%s\n--- want ---\n%s", gotJSON, baseJSON)
			}
		})
	}
	t.Run("engaged_at", func(t *testing.T) {
		body, _ := pauseHostileSentinelBody(t, "\x1b[2Jyesterday\x1b]0;pwned\x07", "release cut")
		fx.writeSentinel(t, body)
		out, _ := doctorPauseOut(t, fx.root, false)
		assertReportIsBasePlusOneNote(t, base, out, "since yesterday, age unknown (unrecognized timestamp); reason: release cut")
		assertPrintableReport(t, "engaged report", out)
	})
}

// TestDoctorPause_ResolvedFromTheTargetNotTheCwd: doctor reads the sentinel
// of the install it was pointed at (--target; the cwd only when there is no
// --target), through the same resolution `pause-new-work status` uses there.
// A directory below the install resolves to it; a different install's sentinel
// is never picked up.
func TestDoctorPause_ResolvedFromTheTargetNotTheCwd(t *testing.T) {
	engaged := pauseDoctorFixture(t)
	engaged.writeSentinel(t, `{"engaged_at":"2026-11-23T05:17:34Z","reason":"in the target"}`)
	quiet := pauseDoctorFixture(t)
	below := filepath.Join(engaged.root, "packages", "app")
	if err := os.MkdirAll(below, 0o755); err != nil {
		t.Fatal(err)
	}

	// --target decides, whichever directory the command runs from.
	countNotes := func(t *testing.T, target string) int {
		out, _ := doctorPauseOut(t, target, false)
		return len(pauseNoteLines(out))
	}
	runWithCwd(t, quiet.root, func() {
		if n := countNotes(t, engaged.root); n != 1 {
			t.Errorf("--target <engaged> from a quiet cwd: want 1 pause line, got %d", n)
		}
		if n := countNotes(t, below); n != 1 {
			t.Errorf("--target <dir below the engaged install>: want 1 pause line, got %d", n)
		}
	})
	runWithCwd(t, engaged.root, func() {
		if n := countNotes(t, quiet.root); n != 0 {
			t.Errorf("--target <quiet> from the engaged cwd: want no pause line, got %d", n)
		}
	})
	// Without --target the cwd is the target.
	runWithCwd(t, engaged.root, func() {
		if n := countNotes(t, ""); n != 1 {
			t.Errorf("no --target from the engaged cwd: want 1 pause line, got %d", n)
		}
	})
	runWithCwd(t, quiet.root, func() {
		if n := countNotes(t, ""); n != 0 {
			t.Errorf("no --target from the quiet cwd: want no pause line, got %d", n)
		}
	})
}

// TestDoctorPause_OutsideAnyInstallSaysNothing: outside any install the pause
// verbs do not consult the override (documented; an operator decision on that
// is pending). doctor resolves through the same helpers, so it stays silent
// there too and the two cannot disagree.
func TestDoctorPause_OutsideAnyInstallSaysNothing(t *testing.T) {
	inNoInstallDir(t, func() {
		dir, err := os.Getwd()
		if err != nil {
			t.Fatal(err)
		}
		override := filepath.Join(dir, "state")
		sentinel := filepath.Join(override, pauseSentinelFilename)
		assertPausePathInside(t, dir, sentinel)
		if err := os.MkdirAll(override, 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(sentinel, []byte(`{"engaged_at":"2026-11-23T05:17:34Z","reason":"shared"}`), 0o644); err != nil {
			t.Fatal(err)
		}
		for _, jsonMode := range []bool{false, true} {
			out, _ := doctorPauseOut(t, dir, jsonMode)
			if n := len(pauseNoteLines(out)); n != 0 {
				t.Errorf("outside any install (json=%v): want no pause line, got %d: %q", jsonMode, n, pauseNoteLines(out))
			}
			if strings.Contains(out, "pause-new-work") {
				t.Errorf("outside any install (json=%v): the report mentions pause-new-work:\n%s", jsonMode, out)
			}
		}
	})
}

// TestDoctorPause_AgreesWithStatus: for every sentinel state, doctor has
// something to say exactly when `pause-new-work status` reports engaged.
func TestDoctorPause_AgreesWithStatus(t *testing.T) {
	fx := pauseDoctorFixture(t)
	states := append([]pauseSentinelState{
		{"absent", func(t *testing.T, fx pauseFixture) { fx.reset(t) }},
	}, pauseSentinelStates()...)
	for i, st := range states {
		t.Run(st.name, func(t *testing.T) {
			st.seed(t, fx)
			fx.inRepo(t, func() {
				status := statusOutput(t, fx)
				note := pauseDoctorNote(fx.root, time.Now())
				statusEngaged := strings.Contains(status, "state:    engaged")
				if statusEngaged != (i > 0) {
					t.Errorf("precondition: status reports engaged=%v for state %q:\n%s", statusEngaged, st.name, status)
				}
				if statusEngaged != (note != "") {
					t.Errorf("status says engaged=%v but the doctor line is present=%v\nstatus:\n%s\nnote:\n%s", statusEngaged, note != "", status, note)
				}
			})
		})
	}
}

// TestDoctorPause_IndeterminateInstallIsSaidNotGuessed: when the install
// cannot be located at all (malformed run-shape), the human report says the
// state could not be determined — it does not print nothing (which reads as
// disengaged) and it is not an error of its own. --json is left alone: what
// the broken run-shape does to the OTHER checks is not this line's business.
func TestDoctorPause_IndeterminateInstallIsSaidNotGuessed(t *testing.T) {
	fx := pauseDoctorFixture(t)
	rsPath := filepath.Join(fx.root, ".vh-agent-harness", "run-shape.yml")
	if err := os.WriteFile(rsPath, []byte("runtime: [unclosed\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	runWithCwd(t, fx.root, func() {
		out, _ := doctorPauseOut(t, fx.root, false)
		if n := strings.Count(out, pauseNotePrefix+" state could not be determined ("); n != 1 {
			t.Errorf("want one indeterminate pause line, got %d:\n%s", n, out)
		}
		if n := len(pauseNoteLines(out)); n != 1 {
			t.Errorf("want exactly one pause line, got %d: %q", n, pauseNoteLines(out))
		}
		assertPrintableReport(t, "indeterminate report", out)
		if gotJSON, _ := doctorPauseOut(t, fx.root, true); strings.Contains(gotJSON, "pause-new-work") {
			t.Errorf("--json must not carry the advisory line:\n%s", gotJSON)
		}
	})
}

// TestDoctorPause_NoteIsNeverCapturedAsACheck goes straight at the hazard the
// --json envelope has: doctorLineCapture records any line that starts with
// four spaces and whose second field is a tier token. Every hostile text, in
// the reason and in engaged_at, is built into an advisory line and written
// through that capture: the line stays one printable line that carries
// exactly the sanitizer's output, and nothing is recorded as a check.
func TestDoctorPause_NoteIsNeverCapturedAsACheck(t *testing.T) {
	now := time.Date(2026, 11, 26, 7, 30, 0, 0, time.UTC)
	var sink strings.Builder
	capw := &doctorLineCapture{inner: &sink}
	var forwarded strings.Builder
	notes := 0
	for _, hostile := range hostilePauseTexts {
		for _, field := range []string{"reason", "engaged_at"} {
			engagedAt, reason := "2026-11-23T05:17:34Z", "release cut"
			if field == "reason" {
				reason = hostile
			} else {
				engagedAt = hostile
			}
			body, seenReason := pauseHostileSentinelBody(t, engagedAt, reason)
			// The override is pinned: the note is built from this fixture's
			// sentinel, never from one an inherited OPENCODE_STATE_ROOT names.
			fx := newPauseFixture(t)
			fx.writeSentinel(t, body)
			note := pauseDoctorNote(fx.root, now)
			label := fmt.Sprintf("%s=%q", field, hostile)
			if strings.Count(note, "\n") != 0 || !strings.HasPrefix(note, pauseNotePrefix) {
				t.Errorf("%s: want one line starting with %q, got %q", label, pauseNotePrefix, note)
			}
			assertPrintableReport(t, label, note)
			if field == "reason" && !strings.Contains(note, pauseReasonClause(pauseSanitizeText(seenReason))) {
				t.Errorf("%s: the line must carry exactly the sanitizer's output, got %q", label, note)
			}
			fmt.Fprintln(&forwarded, note)
			if _, err := fmt.Fprintln(capw, note); err != nil {
				t.Fatal(err)
			}
			notes++
		}
	}
	if len(capw.results) != 0 {
		t.Errorf("the capture recorded %d check(s) from advisory lines: %+v", len(capw.results), capw.results)
	}
	if sink.String() != forwarded.String() {
		t.Errorf("the capture must forward the advisory lines unchanged")
	}
	if got := strings.Count(sink.String(), "\n"); got != notes {
		t.Errorf("want %d advisory lines, got %d: %q", notes, got, sink.String())
	}
}

// writeEmptyModelFixture writes a minimal opencode.jsonc whose agent entries
// reference the given {file:./.local/config/agent-model/<sel>} selectors, then
// creates each selector as an EMPTY file — the state `update` seeds and the
// operator has not filled in yet. It returns the fixture root.
func writeEmptyModelFixture(t *testing.T, selectors ...string) string {
	t.Helper()
	dir := t.TempDir()
	var b strings.Builder
	b.WriteString("{\n  \"agent\": {\n")
	for i, sel := range selectors {
		if i > 0 {
			b.WriteString(",\n")
		}
		fmt.Fprintf(&b, "    %q: { \"model\": \"{file:./.local/config/agent-model/%s}\" }", sel, sel)
	}
	b.WriteString("\n  }\n}\n")
	if err := os.WriteFile(filepath.Join(dir, "opencode.jsonc"), []byte(b.String()), 0o644); err != nil {
		t.Fatal(err)
	}
	for _, sel := range selectors {
		p := filepath.Join(dir, ".local", "config", "agent-model", sel)
		if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(p, nil, 0o644); err != nil {
			t.Fatal(err)
		}
	}
	return dir
}

// TestConfigRefs_EmptyReviewerSelectorNamesOrchestratorRefusal pins the
// truth-in-diagnostics wording: when a commit-reviewer leaf selector is among
// the empty model files, the WARN must say the orchestrator refuses the whole
// dispatch (the leaf never runs on a fallback model), must name the seat, and
// must not repeat the blanket "agents fall back" sentence or describe a
// session-model fallback (none is implemented).
func TestConfigRefs_EmptyReviewerSelectorNamesOrchestratorRefusal(t *testing.T) {
	dir := writeEmptyModelFixture(t, "commit-reviewer-a", "build")
	r := checkConfigRefs(dir)
	if r.tier != tierWarn {
		t.Fatalf("tier = %q, want %q; detail: %s", r.tier, tierWarn, r.detail)
	}
	for _, want := range []string{
		"commit-reviewer orchestrator refuses the whole dispatch",
		"ACTIVE reviewer leaf",
		"empty reviewer selector(s): commit-reviewer-a",
		"registered-but-inactive seat is exempt",
	} {
		if !strings.Contains(r.detail, want) {
			t.Errorf("detail must contain %q; detail: %s", want, r.detail)
		}
	}
	for _, banned := range []string{
		"set a model id; agents fall back",
		"session model",
		"session-model",
	} {
		if strings.Contains(r.detail, banned) {
			t.Errorf("detail must not contain %q (untrue for an empty reviewer selector, or not implemented); detail: %s", banned, r.detail)
		}
	}
}

// TestConfigRefs_EmptyGeneralSelectorOnlyKeepsFallbackText pins the other
// half: when ONLY general-agent selectors are empty, the historical sentence
// stays true and is emitted unchanged, with no orchestrator-refusal claim.
func TestConfigRefs_EmptyGeneralSelectorOnlyKeepsFallbackText(t *testing.T) {
	dir := writeEmptyModelFixture(t, "build", "media-perception")
	r := checkConfigRefs(dir)
	if r.tier != tierWarn {
		t.Fatalf("tier = %q, want %q; detail: %s", r.tier, tierWarn, r.detail)
	}
	if want := "set a model id; agents fall back to OpenCode's default until then"; !strings.Contains(r.detail, want) {
		t.Errorf("detail must contain the general-agent fallback sentence %q; detail: %s", want, r.detail)
	}
	for _, banned := range []string{"refuses the whole dispatch", "commit-reviewer", "session model"} {
		if strings.Contains(r.detail, banned) {
			t.Errorf("detail must not contain %q when no reviewer selector is empty; detail: %s", banned, r.detail)
		}
	}
}

// TestReviewerLeafSelectorsFiltersToSeats covers the helper directly: only
// commit-reviewer LEAF selectors are reported, as bare seat ids, in input
// order. General agents, a suffix-less orchestrator selector, and a bare
// prefix are not.
func TestReviewerLeafSelectorsFiltersToSeats(t *testing.T) {
	got := reviewerLeafSelectors([]string{
		".local/config/agent-model/build",
		".local/config/agent-model/commit-reviewer-a",
		".local/config/agent-model/commit-reviewer-e",
		".local/config/agent-model/commit-reviewer",
		".local/config/agent-model/commit-reviewer-",
	})
	want := []string{"commit-reviewer-a", "commit-reviewer-e"}
	if strings.Join(got, ",") != strings.Join(want, ",") {
		t.Errorf("reviewerLeafSelectors = %q, want %q", got, want)
	}
	if got := reviewerLeafSelectors(nil); got != nil {
		t.Errorf("reviewerLeafSelectors(nil) = %q, want nil", got)
	}
}

// writeRosterArtifactFixture writes a compiled-roster projection under
// <dir>/.opencode/config/effective-review-roster.json, built from the
// exported resolver types so it carries the real schema keys (artifact
// schema_version 2, roster.schema_version 1, the derived counts, the tiers
// and the panel's leaf_roles) and satisfies the consumer contract the
// reference loader enforces. roster.compiled is always true,
// roster.session_model_fallback is fallback, and seats maps each seat ID to
// its model binding (literal | selector | unresolved). Every seat is active
// in the `free` tier unless its ID is named in inactive (registered but held
// off every tier, as the compiler records a deactivated seat). The fixture
// is guarded: it must parse through the strict reader, or it could silently
// stop exercising the compiled-roster paths of the checks under test.
func writeRosterArtifactFixture(t *testing.T, dir string, fallback bool, seats map[string]string, inactive ...string) {
	t.Helper()
	held := make(map[string]bool, len(inactive))
	for _, id := range inactive {
		held[id] = true
	}
	artifact := resolver.RosterArtifact{
		SchemaVersion:       2,
		FailFast:            true,
		EscalationPolicy:    "all_approve",
		FindingsCombination: "merge_across_tiers",
		Panel: resolver.RosterPanel{
			Roles:     map[string]resolver.RoleDef{"r1_redundant": {Description: "generalist"}},
			Lenses:    map[string]resolver.LensDef{"block_finder": {Description: "generalist"}},
			LeafRoles: map[string]resolver.LeafRole{},
		},
		Roster: resolver.RosterSection{
			SchemaVersion:        1,
			Compiled:             true,
			Mode:                 "inherit",
			SessionModelFallback: fallback,
		},
	}
	var activeLeaves []string
	order := 0
	for _, id := range []string{"commit-reviewer-a", "commit-reviewer-b", "commit-reviewer-c", "commit-reviewer-d", "commit-reviewer-e", "commit-reviewer-sec-audit"} {
		binding, ok := seats[id]
		if !ok {
			continue
		}
		order += 10
		s := resolver.RosterSeat{
			ID: id, Active: !held[id], Tier: "free", Role: "r1_redundant", Lens: "block_finder", Order: order,
			Sources: map[string]string{
				resolver.KeyActive: "shipped", resolver.KeyRole: "shipped", resolver.KeyLens: "shipped",
				resolver.KeyOrder: "shipped", resolver.KeyModel: "unresolved",
			},
		}
		switch binding {
		case resolver.ModelSelector:
			s.Model = resolver.RosterModel{Binding: binding, Path: resolver.LegacySelectorDir + "/" + id}
			s.Sources[resolver.KeyModel] = resolver.SourceLegacySelector
		case resolver.ModelLiteral:
			s.Model = resolver.RosterModel{Binding: binding, Value: "model-for-" + id}
			s.Sources[resolver.KeyModel] = resolver.SourceUser
		default:
			s.Model = resolver.RosterModel{Binding: resolver.ModelUnresolved}
		}
		if !s.Active {
			// A deactivated seat keeps its tier and is exempt from preflight.
			s.Tier = "premium"
		} else {
			activeLeaves = append(activeLeaves, id)
		}
		artifact.Panel.LeafRoles[id] = resolver.LeafRole{Role: s.Role, Lens: s.Lens}
		artifact.Roster.Seats = append(artifact.Roster.Seats, s)
	}
	if len(activeLeaves) > 0 {
		artifact.Tiers = []resolver.RosterTier{{Name: "free", Description: "active seats", Leaves: activeLeaves, WithinTierAggregation: "strict_consensus"}}
	}
	artifact.Roster.ActiveCount = len(activeLeaves)
	artifact.Roster.GeneralistCount = len(activeLeaves)
	raw, err := json.MarshalIndent(artifact, "", "    ")
	if err != nil {
		t.Fatal(err)
	}
	raw = append(raw, '\n')
	if _, err := resolver.ParseRosterArtifact(raw); err != nil {
		t.Fatalf("fixture guard: the roster artifact fixture must satisfy the consumer contract: %v\n%s", err, raw)
	}
	p := filepath.Join(dir, ".opencode", "config", "effective-review-roster.json")
	if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(p, raw, 0o644); err != nil {
		t.Fatal(err)
	}
}

// TestRosterFallbackCoversOnlyUnresolvedSeatsUnderAnActiveFallback covers the
// helper directly: a seat is covered ONLY when the compiled artifact exists,
// is compiled with the fallback selected, and registers the seat with an
// `unresolved` binding — the one state in which update emits no `model` key.
func TestRosterFallbackCoversOnlyUnresolvedSeatsUnderAnActiveFallback(t *testing.T) {
	dir := t.TempDir()
	seats := []string{"commit-reviewer-a", "commit-reviewer-b", "commit-reviewer-sec-audit", "commit-reviewer-d"}
	bindings := map[string]string{
		"commit-reviewer-a":         "unresolved",
		"commit-reviewer-b":         "selector",
		"commit-reviewer-sec-audit": "unresolved",
	}
	// No artifact at all: nothing is covered.
	if got := rosterFallbackCovers(dir, seats); len(got) != 0 {
		t.Fatalf("without a compiled roster nothing may be covered: %v", got)
	}
	writeRosterArtifactFixture(t, dir, false, bindings)
	if got := rosterFallbackCovers(dir, seats); len(got) != 0 {
		t.Fatalf("a compiled roster WITHOUT the fallback covers nothing: %v", got)
	}
	writeRosterArtifactFixture(t, dir, true, bindings)
	got := rosterFallbackCovers(dir, seats)
	for seat, want := range map[string]bool{
		"commit-reviewer-a":         true,
		"commit-reviewer-sec-audit": true,
		"commit-reviewer-b":         false, // bound to its selector
		"commit-reviewer-d":         false, // not registered in the roster
	} {
		if got[seat] != want {
			t.Errorf("covers[%s] = %v, want %v", seat, got[seat], want)
		}
	}
	// A registered but INACTIVE unresolved seat is not covered: it never
	// dispatches, so nothing it would inherit is ever disclosed.
	writeRosterArtifactFixture(t, dir, true, bindings, "commit-reviewer-sec-audit")
	got = rosterFallbackCovers(dir, seats)
	for seat, want := range map[string]bool{
		"commit-reviewer-a":         true,
		"commit-reviewer-sec-audit": false, // inactive
		"commit-reviewer-b":         false, // bound to its selector
		"commit-reviewer-d":         false, // not registered in the roster
	} {
		if got[seat] != want {
			t.Errorf("with an inactive seat, covers[%s] = %v, want %v", seat, got[seat], want)
		}
	}
	// An uncompiled placeholder is not an active roster, whatever the flag.
	p := filepath.Join(dir, ".opencode", "config", "effective-review-roster.json")
	if err := os.WriteFile(p, []byte(`{"roster":{"compiled":false,"session_model_fallback":true}}`), 0o644); err != nil {
		t.Fatal(err)
	}
	if got := rosterFallbackCovers(dir, seats); len(got) != 0 {
		t.Fatalf("an uncompiled artifact covers nothing: %v", got)
	}
}

// TestConfigRefs_EmptyReviewerSelectorUnderFallbackNamesInheritance pins the
// truth-in-diagnostics split under an ACTIVE compiled roster with the
// session-model fallback: an empty reviewer selector whose seat binds no model
// in the roster is reported as inheriting the calling session's model (never
// as "refuses the dispatch"), while a seat that is NOT covered keeps the
// refusal wording. The WARN tier is unchanged.
func TestConfigRefs_EmptyReviewerSelectorUnderFallbackNamesInheritance(t *testing.T) {
	dir := writeEmptyModelFixture(t, "commit-reviewer-a", "commit-reviewer-b", "build")
	writeRosterArtifactFixture(t, dir, true, map[string]string{
		"commit-reviewer-a": "unresolved",
		"commit-reviewer-b": "selector", // bound: not covered, keeps the refusal
	})
	r := checkConfigRefs(dir)
	if r.tier != tierWarn {
		t.Fatalf("tier = %q, want %q; detail: %s", r.tier, tierWarn, r.detail)
	}
	for _, want := range []string{
		"set a model id. General agents fall back to OpenCode's default until then",
		"reviewer seat(s) commit-reviewer-a bind no model in the compiled roster and the session-model fallback is selected, so they inherit the calling session's model",
		"the review must disclose that by seat; it is NOT a multi-model review",
		"run `vh-agent-harness update` so opencode.jsonc stops referencing their empty selector(s)",
		"refuses the whole dispatch",
		"empty reviewer selector(s): commit-reviewer-b",
	} {
		if !strings.Contains(r.detail, want) {
			t.Errorf("detail must contain %q; detail: %s", want, r.detail)
		}
	}
	// The refusal clause names ONLY the uncovered seat; the inheritance clause
	// ONLY the covered one.
	if strings.Contains(r.detail, "empty reviewer selector(s): commit-reviewer-a") {
		t.Errorf("a seat covered by the fallback must not be listed as refused; detail: %s", r.detail)
	}
	if strings.Contains(r.detail, "reviewer seat(s) commit-reviewer-b bind no model") {
		t.Errorf("a selector-bound seat must not be reported as inheriting the session model; detail: %s", r.detail)
	}
}

// TestConfigRefs_CompiledRosterWithoutFallbackKeepsRefusal is the control: a
// compiled roster that did NOT select the session-model fallback leaves the
// refusal wording intact, naming the seat and never describing inheritance.
func TestConfigRefs_CompiledRosterWithoutFallbackKeepsRefusal(t *testing.T) {
	for name, artifact := range map[string]string{
		"compiled without the fallback": "",
		"uncompiled placeholder":        `{"roster":{"compiled":false,"session_model_fallback":true}}`,
	} {
		t.Run(name, func(t *testing.T) {
			dir := writeEmptyModelFixture(t, "commit-reviewer-a", "build")
			if artifact == "" {
				// Seat b is literal-bound: the roster keeps the loader's
				// minimum of two generalists without a second empty selector.
				writeRosterArtifactFixture(t, dir, false, map[string]string{
					"commit-reviewer-a": "unresolved",
					"commit-reviewer-b": "literal",
				})
			} else {
				p := filepath.Join(dir, ".opencode", "config", "effective-review-roster.json")
				if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
					t.Fatal(err)
				}
				if err := os.WriteFile(p, []byte(artifact), 0o644); err != nil {
					t.Fatal(err)
				}
			}
			r := checkConfigRefs(dir)
			if r.tier != tierWarn {
				t.Fatalf("tier = %q, want %q; detail: %s", r.tier, tierWarn, r.detail)
			}
			for _, want := range []string{
				"commit-reviewer orchestrator refuses the whole dispatch",
				"empty reviewer selector(s): commit-reviewer-a",
			} {
				if !strings.Contains(r.detail, want) {
					t.Errorf("detail must contain %q; detail: %s", want, r.detail)
				}
			}
			for _, banned := range []string{"inherit", "session-model", "session model"} {
				if strings.Contains(r.detail, banned) {
					t.Errorf("detail must not contain %q without an active fallback; detail: %s", banned, r.detail)
				}
			}
		})
	}
}
