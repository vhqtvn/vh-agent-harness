package cli

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"net"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"syscall"
	"testing"
	"time"

	corpus "github.com/vhqtvn/vh-agent-harness"
	"github.com/vhqtvn/vh-agent-harness/internal/lineage"
	"github.com/vhqtvn/vh-agent-harness/internal/originhash"
	"github.com/vhqtvn/vh-agent-harness/internal/ownership"
	"github.com/vhqtvn/vh-agent-harness/internal/renderstate"
	"github.com/vhqtvn/vh-agent-harness/internal/resolver"
	"github.com/vhqtvn/vh-agent-harness/internal/runshape"
	"github.com/vhqtvn/vh-agent-harness/internal/substrate"
)

// seamInstallInto runs the seam install path (runInstall) into root, the same
// path the CLI `vh-agent-harness install` verb uses. It is the canonical fixture helper
// for the seam verbs (doctor/update/reconcile). The bare invocation carries NO
// selector, so on a greenfield target it installs the FROZEN FULL recipe
// (supervised + every shipped capability + every shipped overlay) — the
// greenfield default since the bootstrap rework. Tests that need the
// historical minimal shape use seamInstallMinimalInto (explicit --minimal).
func seamInstallInto(t *testing.T, root string) {
	t.Helper()
	installFl = newInstallFlags()
	installFl.target = root
	cmd, buf := newOutCmd()
	if err := runInstall(cmd, []string{}); err != nil {
		t.Fatalf("seam install into %s: %v (out=%q)", root, err, buf.String())
	}
}

// seamInstallMinimalInto runs the install path with the EXPLICIT --minimal
// selector: the historical minimal seed (8-agent baseline + default-on shipped
// pilots, no capability clusters, no explicit overlays). Tests that pin
// capability/overlay dormancy (e.g. release stays unrendered) install minimal
// so residue from the full default cannot blur the assertion.
func seamInstallMinimalInto(t *testing.T, root string) {
	t.Helper()
	installFl = newInstallFlags()
	installFl.target = root
	installFl.minimal = true
	cmd, buf := newOutCmd()
	if err := runInstall(cmd, []string{}); err != nil {
		t.Fatalf("seam install --minimal into %s: %v (out=%q)", root, err, buf.String())
	}
}

// seamInstallPresetInto runs the install path with the EXPLICIT --profile
// <preset> selector (greenfield seeding of the embedded default carrying that
// preset). Used by fixtures that need a specific preset's shape from the first
// render on (no full-recipe residue).
func seamInstallPresetInto(t *testing.T, root, preset string) {
	t.Helper()
	installFl = newInstallFlags()
	installFl.target = root
	installFl.profile = preset
	cmd, buf := newOutCmd()
	if err := runInstall(cmd, []string{}); err != nil {
		t.Fatalf("seam install --profile %s into %s: %v (out=%q)", preset, root, err, buf.String())
	}
}

// seamInstallAnswers is the project_name/project_slug pair seamInstallInto
// records in lineage. The default install flags use name="My Project" and
// slug=<cwd basename> (the temp dir), so the lineage answer digest is computed
// over those. Tests that need a stable digest install with a known cwd or use
// the digest from lineage.Read directly.
func seamDoctorOut(t *testing.T, root string) string {
	t.Helper()
	var out string
	runWithCwd(t, root, func() {
		doctorTargetFlag = root
		defer func() { doctorTargetFlag = "" }()
		cmd, buf := newOutCmd()
		_ = runDoctor(cmd, []string{})
		out = buf.String()
	})
	return out
}

func seamUpdateOut(t *testing.T, root string) (string, error) {
	t.Helper()
	var out string
	var err error
	runWithCwd(t, root, func() {
		updateTargetFlag = root
		defer func() { updateTargetFlag = "" }()
		cmd, buf := newOutCmd()
		err = runUpdate(cmd, []string{})
		out = buf.String()
	})
	return out, err
}

// fixOriginToLive reads the current live file at rel, computes its origin hash,
// and updates the origin-hash store entry for rel to match. Use this in tests
// to simulate the "stale-but-unedited" genuine-drift case: origin == live (the
// platform thinks it wrote these bytes) but live != staged (the canonical
// content has since changed). With origin matching live, ClassifyPreserved
// returns "" (unedited), so the divergence from staged is genuine drift FAIL —
// NOT the F6 UnknownBaseline stall (which fires when hadOrigin is false) or the
// ConsumerEdit carve-out (which fires when live diverges from origin).
//
// This is the post-F6 way to trigger genuine drift FAIL: removing the origin
// store now produces migration-stalled INFO (F6), not drift FAIL.
func fixOriginToLive(t *testing.T, root, rel string) {
	t.Helper()
	liveBytes, err := os.ReadFile(filepath.Join(root, filepath.FromSlash(rel)))
	if err != nil {
		t.Fatalf("fixOriginToLive read %s: %v", rel, err)
	}
	store, err := originhash.Read(root)
	if err != nil {
		t.Fatalf("fixOriginToLive read store: %v", err)
	}
	if store == nil {
		store = originhash.New()
	}
	store.OriginHashes[rel] = originhash.Digest(liveBytes)
	if err := store.Write(root); err != nil {
		t.Fatalf("fixOriginToLive write store: %v", err)
	}
}

// TestSeamUpdate_FailClosedOnBadOverlay (W9/Q5) confirms the seam refuses to
// render when a profile-listed overlay pack fails to open. Previously this was
// warn-and-skip, which silently produced an INCOMPLETE render (missing the
// agents/commands/skills the operator declared in the profile) with no signal.
// Now it hard-fails naming the exact pack + the underlying error. There is no
// separate "discovered/lenient" overlay category — every overlay is
// profile-listed (activeOverlays reads vh-harness-profile.yml `overlays:` only),
// so fail-closed across the board is the correct, predictable rule.
func TestSeamUpdate_FailClosedOnBadOverlay(t *testing.T) {
	target := t.TempDir()
	seamInstallInto(t, target)
	// Declare a pack that does not exist: no project-local dir, no embedded pack.
	// A schema-valid profile so activeOverlays returns the list (not nil).
	writeProfile(t, target, "profile: minimal\nmodules: [core]\nfeatures:\n  backlog: false\noverlays: [totally-bogus-pack]\npolicy_packs: []\n")
	out, err := seamUpdateOut(t, target)
	if err == nil {
		t.Fatalf("update must FAIL (not warn-and-skip) when a profile-listed overlay won't open; got nil err. out=%q", out)
	}
	if !strings.Contains(err.Error(), "totally-bogus-pack") {
		t.Errorf("error must name the failing pack; got: %v", err)
	}
	if !strings.Contains(err.Error(), "refusing to render") {
		t.Errorf("error must explain the refusal; got: %v", err)
	}
}

// --- seam install: lineage -----------------------------------------------

// TestSeamInstall_NonRegularDestinationRefused_LineageNotAdvanced (P1-SUBSTRATE-001)
// is the CLI-level proof that the install path does NOT advance lineage when a
// destination holds an entry the apply does not write onto or into. A regular
// FILE is planted at <target>/.opencode (where a directory is expected). It
// used to make every .opencode/* live write fail inside Apply while the
// .vh-agent-harness/* writes succeeded — a partial application; the apply's
// destination preflight (TestSeamApply_NonRegularDestination_RefusesBeforeAnyWrite)
// now refuses the whole install BEFORE any write, so install returns a NON-NIL
// error naming the path, the kind and the remedy, MUST NOT write lineage, and
// — stronger than before — writes nothing at all. (A genuinely partial
// generation — lineage not advanced, prior lineage preserved — is pinned
// where a write can still fail, on Apply itself: the live-write-failure tests
// in internal/substrate; and for the install path at the CLI level, by
// TestSeamInstall_IncompleteApply_ReportsPartialStateAndKeepsTheLandedWrites,
// whose fault is injected after every preflight.)
func TestSeamInstall_NonRegularDestinationRefused_LineageNotAdvanced(t *testing.T) {
	target := t.TempDir()
	// A regular file where a directory is expected: every staged path under
	// .opencode/ would be written into it.
	if err := os.WriteFile(filepath.Join(target, ".opencode"), []byte("BLOCKER-not-a-directory"), 0o644); err != nil {
		t.Fatalf("plant blocker: %v", err)
	}

	installFl = newInstallFlags()
	installFl.target = target
	var out string
	var runErr error
	captureStderr(t, func() {
		cmd, buf := newOutCmd()
		runErr = runInstall(cmd, []string{})
		out = buf.String()
	})
	// Install MUST return an error (non-zero exit): an automated operator
	// must never read a refused install as success.
	if runErr == nil {
		t.Fatalf("install must return an error (non-zero exit) when a destination holds an entry it does not write onto or into; got nil; out:\n%s", out)
	}
	for _, want := range []string{"seam: refusing to apply: ", ".opencode is a regular file, not a directory", "nothing was written", "Remove or move it aside by hand", "re-run `vh-agent-harness update`"} {
		if !strings.Contains(runErr.Error(), want) {
			t.Errorf("install refusal must state %q; got %v", want, runErr)
		}
	}
	// Lineage MUST NOT advance: no lineage.yml written on a refused install
	// (there is no prior lineage to preserve — there must simply be none).
	// This is the load-bearing provenance property at the CLI level.
	if pathExists(t, lineage.FilePath(target)) {
		t.Errorf("lineage.yml must NOT be written when the install was refused")
	}
	// Nothing was written: the target holds the blocker, as planted, and
	// nothing else.
	entries, err := os.ReadDir(target)
	if err != nil {
		t.Fatalf("read the target: %v", err)
	}
	names := make([]string, 0, len(entries))
	for _, e := range entries {
		names = append(names, e.Name())
	}
	if len(entries) != 1 || entries[0].Name() != ".opencode" {
		t.Errorf("a refused install must write nothing; the target holds %v", names)
	}
	if b, _ := os.ReadFile(filepath.Join(target, ".opencode")); string(b) != "BLOCKER-not-a-directory" {
		t.Errorf("the blocker must be left as planted; got %q", b)
	}
}

// TestSeamInstall_IncompleteApply_ReportsPartialStateAndKeepsTheLandedWrites is
// the CLI-level proof of install's incomplete-apply branch (runInstall — the
// install verb's own handler, as seamInstallInto drives it): a live apply
// whose generation did not fully apply reports the PARTIAL state, returns the
// error main turns into a non-zero exit, and leaves every write that landed
// in place. The branch had no CLI-level test once the two seam tests around it
// were re-targeted to the destination preflight, which refuses a non-regular
// destination BEFORE any write — so this test injects its fault where no
// preflight can see it.
//
// The injection is not a permission trick, so the test runs for any uid: the
// apply's own test seam (seamApplyFaultHook) plants a DIRECTORY at one staged
// managed leaf AFTER every preflight and right before the live apply. Writing
// a regular file onto a directory fails (EISDIR), so exactly that write fails
// while every other write of the generation lands; substrate.Apply continues
// past the failure and reports GenerationFullyApplied=false without advancing
// lineage.
//
// The partial-write contract, as the operator reads it:
//   - the report names the failed write and says the install is PARTIAL;
//   - the command fails (an automated operator never reads it as success),
//     and the returned error is not silenced;
//   - lineage is not advanced (no lineage.yml on a greenfield target) and the
//     rendered-outputs manifest is not persisted;
//   - the writes that landed are real and stay: no rollback was attempted;
//   - fixing the failing write and re-running completes the install.
func TestSeamInstall_IncompleteApply_ReportsPartialStateAndKeepsTheLandedWrites(t *testing.T) {
	fleetIsolate(t) // the greenfield full recipe compiles a roster; never the shared user base
	root := t.TempDir()
	const faultedRel = ".opencode/agents/planner.md"
	faulted := filepath.Join(root, filepath.FromSlash(faultedRel))
	hookBefore := seamApplyFaultHook
	restore := armPersistenceFault(t, root, faulted)
	// The handler is driven the way seamInstallInto drives it (a fresh flag
	// struct per run), not through rootCmd's `install --target`: tests that
	// rebind the installFl global leave the command's flags bound to the
	// init-time struct, so a root-command install would act on a stale target.
	run := func() (string, error) {
		t.Helper()
		installFl = newInstallFlags()
		installFl.target = root
		cmd, buf := newOutCmd()
		err := runInstall(cmd, []string{})
		return buf.String(), err
	}

	var out string
	var err error
	stderr := captureStderr(t, func() { out, err = run() })

	// The exit: a returned error (main exits non-zero), and not silenced — the
	// reason reaches the operator.
	if err == nil {
		t.Fatalf("an incomplete install must fail (non-zero exit); output:\n%s", out)
	}
	var silent errSilent
	if errors.As(err, &silent) {
		t.Fatalf("the incomplete-install error must carry its reason, not be silenced; output:\n%s", out)
	}
	if want := "install: applied incompletely (1 failed live write(s)); lineage not advanced"; err.Error() != want {
		t.Errorf("the returned error must be exactly %q; got %q", want, err.Error())
	}

	// The report: the partial state, the failed write named, no rollback.
	want := "incomplete: 1 live write(s) failed (" + faultedRel + "); lineage was NOT advanced and the install is PARTIAL (no rollback was attempted — the writes that landed are real). Fix the failing write and re-run.\n"
	if !strings.Contains(out, want) {
		t.Errorf("the report must carry %q; got:\n%s", want, out)
	}
	if strings.Contains(out, "lineage: ") {
		t.Errorf("an incomplete install reports no lineage path; got:\n%s", out)
	}
	for _, want := range []string{
		"seam: warning: generation did not fully apply — 1 live write(s) failed (" + faultedRel + ")",
		"lineage NOT advanced and rendered-outputs manifest NOT persisted",
	} {
		if !strings.Contains(stderr, want) {
			t.Errorf("stderr must carry %q; got:\n%s", want, stderr)
		}
	}

	// Lineage not advanced; the manifest not persisted.
	if pathExists(t, lineage.FilePath(root)) {
		t.Errorf("an incomplete install must not write lineage")
	}
	if pathExists(t, renderstate.FilePath(root)) {
		t.Errorf("an incomplete install must not persist the rendered-outputs manifest")
	}

	// The faulted path is left exactly as planted: no rollback, no retry.
	if info, lerr := os.Lstat(faulted); lerr != nil || !info.IsDir() {
		t.Errorf("the planted directory must be left as planted; got info=%v err=%v", info, lerr)
	}

	// The partial-write contract: the writes that landed are real and remain —
	// the seam's managed output, and the post-apply writes that follow it.
	for _, rel := range []string{
		"opencode.jsonc",
		".opencode/agents/build.md",
		".vh-agent-harness/vh-harness-profile.yml",
		contextDocRel(contextDocKeys[0]),
		filepath.ToSlash(filepath.Join(runshape.DirName, runshape.FileName)),
	} {
		p := filepath.Join(root, filepath.FromSlash(rel))
		info, lerr := os.Lstat(p)
		if lerr != nil || !info.Mode().IsRegular() {
			t.Errorf("a write that landed must remain at %s; info=%v err=%v", rel, info, lerr)
			continue
		}
		if info.Size() == 0 {
			t.Errorf("a write that landed must keep its bytes; %s is empty", rel)
		}
	}

	// The remedy the report names: fix the failing write and re-run.
	restore()
	seamApplyFaultHook = hookBefore
	out, err = run()
	if err != nil {
		t.Fatalf("re-running the install once the write is fixed must succeed; err=%v; output:\n%s", err, out)
	}
	if strings.Contains(out, "incomplete:") || !strings.Contains(out, "lineage: ") {
		t.Errorf("the re-run must complete the install and advance lineage; got:\n%s", out)
	}
	if !pathExists(t, lineage.FilePath(root)) {
		t.Errorf("the completed install must write lineage")
	}
	if info, lerr := os.Lstat(faulted); lerr != nil || !info.Mode().IsRegular() {
		t.Errorf("the re-run must write the managed leaf the fault blocked; info=%v err=%v", info, lerr)
	}
}

// TestSeamUpdate_NonRegularDestinationRefused_LineageStability (P1-SUBSTRATE-001)
// is the CLI-level proof for the UPDATE path: when a prior lineage exists and a
// destination of the next update holds an entry the apply does not write onto
// or into, the prior lineage is preserved byte-for-byte. The fixture — a
// managed agent FILE replaced by a DIRECTORY — used to fail inside Apply
// (EISDIR) while the other writes succeeded, a partially-failed generation;
// the apply's destination preflight now refuses the whole update BEFORE any
// write, so nothing at all changes: the lineage, and both managed trees.
// (Lineage stability across a genuinely partial generation is pinned on Apply
// itself: the live-write-failure tests in internal/substrate.)
func TestSeamUpdate_NonRegularDestinationRefused_LineageStability(t *testing.T) {
	root := t.TempDir()
	seamInstallInto(t, root) // establishes the prior lineage

	priorLineageBytes, err := os.ReadFile(lineage.FilePath(root))
	if err != nil {
		t.Fatalf("read prior lineage after install: %v", err)
	}

	// A directory where a managed agent file belongs.
	agentFile := filepath.Join(root, ".opencode", "agents", "build.md")
	if err := os.RemoveAll(agentFile); err != nil {
		t.Fatalf("remove agent file: %v", err)
	}
	if err := os.MkdirAll(agentFile, 0o755); err != nil {
		t.Fatalf("plant blocker dir at agent file path: %v", err)
	}
	before := harnessTreeDigest(t, root)

	var out string
	var runErr error
	captureStderr(t, func() {
		out, runErr = seamUpdateOut(t, root)
	})
	if runErr == nil {
		t.Fatalf("update must refuse over a directory where a managed file belongs; out:\n%s", out)
	}
	for _, want := range []string{"seam: refusing to apply: ", ".opencode/agents/build.md is a directory, not a regular file", "nothing was written", "Remove or move it aside by hand"} {
		if !strings.Contains(runErr.Error(), want) {
			t.Errorf("update refusal must state %q; got %v", want, runErr)
		}
	}

	// CRUX: prior lineage preserved byte-for-byte.
	afterLineageBytes, err := os.ReadFile(lineage.FilePath(root))
	if err != nil {
		t.Fatalf("read lineage after the refused update: %v", err)
	}
	if string(afterLineageBytes) != string(priorLineageBytes) {
		t.Errorf("prior lineage must be byte-for-byte preserved across a refused update (lineage stability crux)")
	}
	// Nothing else was written either.
	if got := harnessTreeDigest(t, root); got != before {
		t.Errorf("a refused update must write nothing; the managed trees' digest was %s and is now %s", before, got)
	}

	// The dry-run preview is the refusal the live run gives.
	withDryRun(t, true)
	var dry string
	var dryErr error
	captureStderr(t, func() {
		dry, dryErr = seamUpdateOut(t, root)
	})
	withDryRun(t, false)
	if dryErr == nil || !strings.Contains(dryErr.Error(), ".opencode/agents/build.md is a directory, not a regular file") {
		t.Errorf("update --dry-run must preview the same refusal; err=%v out:\n%s", dryErr, dry)
	}
	if got := harnessTreeDigest(t, root); got != before {
		t.Errorf("a refused preview must write nothing; the managed trees' digest was %s and is now %s", before, got)
	}
}

// TestSeamInstall_WritesLineage confirms the seam install path writes a lineage
// record that records the embed-fs renderer and the harness/<version> ref (the
// seam's content-origin tag), distinct from the legacy shim lineage.
func TestSeamInstall_WritesLineage(t *testing.T) {
	root := t.TempDir()
	seamInstallInto(t, root)
	lin, err := lineage.Read(root)
	if err != nil {
		t.Fatalf("seam lineage unreadable: %v", err)
	}
	if lin == nil {
		t.Fatal("seam install did not write lineage")
	}
	if lin.Render.RenderedBy != "embed-fs" {
		t.Errorf("rendered_by: got %q want %q", lin.Render.RenderedBy, "embed-fs")
	}
	if want := "harness/" + Version; lin.Template.Ref != want {
		t.Errorf("template.ref: got %q want %q", lin.Template.Ref, want)
	}
	if lin.Template.Source != corpus.CoreDir {
		t.Errorf("template.source: got %q want %q", lin.Template.Source, corpus.CoreDir)
	}
}

// --- seam install: seeds armed + owned -----------------------------------

// TestSeamInstall_SeedsArmedAndOwned confirms the first seam install seeds the
// platform_armed (vh-harness-profile.yml) and project_owned
// (forbidden-patterns.project.js) files from the platform defaults, and that both
// are present on disk.
func TestSeamInstall_SeedsArmedAndOwned(t *testing.T) {
	root := t.TempDir()
	seamInstallInto(t, root)
	for _, rel := range []string{".vh-agent-harness/vh-harness-profile.yml", ".opencode/repo-configs/forbidden-patterns.project.js"} {
		abs := filepath.Join(root, rel)
		if _, err := os.Stat(abs); err != nil {
			t.Errorf("seam install did not seed %s: %v", rel, err)
		}
	}
}

// --- seam doctor: HEALTHY after install ----------------------------------

func TestSeamDoctor_HealthyAfterInstall(t *testing.T) {
	root := t.TempDir()
	seamInstallInto(t, root)
	out := seamDoctorOut(t, root)
	if !strings.Contains(out, "result: HEALTHY") {
		t.Errorf("seam doctor want HEALTHY after install, got %q", out)
	}
	if !strings.Contains(out, "managed-drift") {
		t.Errorf("seam doctor want managed-drift section, got %q", out)
	}
	if !strings.Contains(out, "armed-schema") {
		t.Errorf("seam doctor want armed-schema section, got %q", out)
	}
}

// TestSeamDoctor_HealthyAfterInstallWithCustomAnswers is the regression guard
// for the lineage AnswersRef.Values answer-recovery path. The default install
// uses name="My Project" (already != a temp dir basename), but this test makes
// the divergence explicit and undeniable: it installs with a project_name/slug
// deliberately distinct from the target dir basename, then confirms doctor is
// HEALTHY. Without answer recovery, every harness-token-bearing managed file
// ({PROJECT_NAME}/{PROJECT_SLUG}/{COORDINATOR_DIR}) would false-flag managed
// drift because doctor would re-render with the dir-basename default instead of
// the operator's chosen install identity.
func TestSeamDoctor_HealthyAfterInstallWithCustomAnswers(t *testing.T) {
	root := t.TempDir()
	installFl = newInstallFlags()
	installFl.target = root
	installFl.name = "Custom Project Name"
	installFl.slug = "custom-project-slug"
	// Sanity: the install identity must actually differ from the dir basename,
	// else the test is not exercising the recovery path.
	if installFl.name == filepath.Base(root) || installFl.slug == filepath.Base(root) {
		t.Fatalf("test setup: install identity collides with dir basename %q", filepath.Base(root))
	}
	cmd, _ := newOutCmd()
	if err := runInstall(cmd, []string{}); err != nil {
		t.Fatalf("seam install with custom answers: %v", err)
	}
	out := seamDoctorOut(t, root)
	if !strings.Contains(out, "result: HEALTHY") {
		t.Errorf("doctor want HEALTHY with custom install answers (recovered from lineage), got %q", out)
	}
}

// --- seam doctor: UNHEALTHY on managed drift -----------------------------

func TestSeamDoctor_UnhealthyOnManagedDrift(t *testing.T) {
	root := t.TempDir()
	seamInstallInto(t, root)
	// Corrupt a managed file the classifier tags platform_managed, then fix the
	// origin entry to match the corrupted content so the divergence is GENUINE
	// drift (stale-but-unedited: origin==live, live!=staged) — NOT a consumer
	// edit (which is now non-failing consumer-preserved) and NOT F6 migration-
	// stalled (which fires when hadOrigin is false). This preserves the test's
	// UNHEALTHY-on-real-drift intent.
	const rel = ".vh-agent-harness/AGENTS.core.md"
	if err := os.WriteFile(filepath.Join(root, rel), []byte("CORRUPTED\n"), 0o644); err != nil {
		t.Fatalf("corrupt %s: %v", rel, err)
	}
	fixOriginToLive(t, root, rel)
	out := seamDoctorOut(t, root)
	if !strings.Contains(out, "UNHEALTHY") {
		t.Errorf("want UNHEALTHY on managed drift, got %q", out)
	}
	if !strings.Contains(out, "drifted") {
		t.Errorf("want drift detail, got %q", out)
	}
}

// --- seam doctor: UNHEALTHY on armed-schema-invalid ----------------------

func TestSeamDoctor_UnhealthyOnArmedSchemaInvalid(t *testing.T) {
	root := t.TempDir()
	seamInstallInto(t, root)
	// Poison the armed file with an invalid profile enum value.
	invalid := []byte("profile: experimental_not_in_enum\nmodules: [core]\nfeatures:\n  backlog: false\noverlays: []\npolicy_packs: []\n")
	if err := os.WriteFile(filepath.Join(root, ".vh-agent-harness/vh-harness-profile.yml"), invalid, 0o644); err != nil {
		t.Fatalf("poison armed: %v", err)
	}
	out := seamDoctorOut(t, root)
	if !strings.Contains(out, "UNHEALTHY") {
		t.Errorf("want UNHEALTHY on armed-schema-invalid, got %q", out)
	}
	if !strings.Contains(out, "armed-schema") {
		t.Errorf("want armed-schema section, got %q", out)
	}
}

// --- seam doctor: UNHEALTHY on lineage authority leak -------------------

func TestSeamDoctor_UnhealthyOnLineageAuthorityLeak(t *testing.T) {
	root := t.TempDir()
	seamInstallInto(t, root)
	// Overwrite lineage with a poisoned file leaking S3 (profile) + S4 (services).
	poisoned := []byte("lineage_version: \"1\"\ntemplate: {source: x}\n" +
		"copier: {version: \"\"}\nanswers: {digest: sha256:x}\n" +
		"render: {last_successful_update_id: x}\n" +
		"profile: minimal\nservices: {web: {}}\n")
	if err := os.WriteFile(lineage.FilePath(root), poisoned, 0o644); err != nil {
		t.Fatal(err)
	}
	out := seamDoctorOut(t, root)
	if !strings.Contains(out, "lineage unreadable") {
		t.Errorf("want lineage unreadable FAIL, got %q", out)
	}
	if !strings.Contains(out, "UNHEALTHY") {
		t.Errorf("want UNHEALTHY on authority leak, got %q", out)
	}
}

// --- seam update: preserves owned + reconciles armed --------------------

// TestSeamUpdate_PreservesOwnedReconcilesArmed mirrors the render-apply proof
// phases: install -> edit owned (must survive) + edit armed to a clean mergeable
// state + corrupt managed -> update -> managed refreshed, owned byte-identical,
// armed RECONCILED (project additions retained + platform defaults merged).
func TestSeamUpdate_PreservesOwnedReconcilesArmed(t *testing.T) {
	root := t.TempDir()
	seamInstallInto(t, root)

	// Snapshot the seeded owned file bytes (forbidden-patterns.project.js).
	ownedRel := ".opencode/repo-configs/forbidden-patterns.project.js"
	ownedBefore, err := os.ReadFile(filepath.Join(root, ownedRel))
	if err != nil {
		t.Fatalf("read owned before: %v", err)
	}
	// User edits the owned file (must be preserved byte-for-byte across update).
	userOwned := append([]byte("# user-added line\n"), ownedBefore...)
	if err := os.WriteFile(filepath.Join(root, ownedRel), userOwned, 0o644); err != nil {
		t.Fatalf("edit owned: %v", err)
	}

	// User edits the armed file to a CLEAN mergeable state: profile=supervised
	// (valid enum), modules=[web] (deprecated; the platform default no longer
	// ships a `modules:` block — removed once `profile:` presets replaced it — so
	// the append-only reconcile union contributes nothing and the user's [web]
	// survives as-is), backlog=true. After update the reconciler should keep
	// supervised/web/backlog -> armed-merged. NOTE: overlays:[] — the seam is
	// now fail-closed on a profile-listed overlay that won't open (W9/Q5), so a
	// fixture must not declare a non-existent pack (the old web-overlay was
	// relocated out of the shipped set; see overlay.KnownPacks).
	userArmed := []byte("profile: supervised\nmodules: [web]\nfeatures:\n  backlog: true\noverlays: []\npolicy_packs: []\n")
	if err := os.WriteFile(filepath.Join(root, ".vh-agent-harness/vh-harness-profile.yml"), userArmed, 0o644); err != nil {
		t.Fatalf("edit armed: %v", err)
	}

	// Corrupt a platform-REGENERATED managed file (must be refreshed on update).
	// Use allowed-commands.js rather than an authored managed file like
	// AGENTS.core.md: authored managed files are now PRESERVED when consumer-
	// edited (origin-hash three-way, see TestSeamUpdate_OriginHashPreservesAuthoredEdit),
	// so they would NOT refresh. allowed-commands.js is canonically regenerated
	// each apply (exempt from origin-hash preservation) and so still refreshes,
	// which is what this branch is verifying.
	const managedRel = ".opencode/repo-configs/allowed-commands.js"
	if err := os.WriteFile(filepath.Join(root, managedRel), []byte("OLD V1 CORRUPT\n"), 0o644); err != nil {
		t.Fatalf("corrupt managed: %v", err)
	}

	out, err := seamUpdateOut(t, root)
	if err != nil {
		t.Fatalf("seam update: %v (out=%q)", err, out)
	}
	if !strings.Contains(out, "armed-merged") {
		t.Errorf("update want armed-merged outcome, got %q", out)
	}
	if !strings.Contains(out, "managed-overwrite") {
		t.Errorf("update want managed-overwrite outcome, got %q", out)
	}

	// Owned file preserved byte-for-byte (user edit survives).
	ownedAfter, err := os.ReadFile(filepath.Join(root, ownedRel))
	if err != nil {
		t.Fatalf("read owned after: %v", err)
	}
	if string(ownedAfter) != string(userOwned) {
		t.Errorf("owned file NOT preserved byte-for-byte across update")
	}

	// Armed file reconciled: supervised/web/backlog retained. The platform default
	// no longer ships a `modules:` block (deprecated in Phase 5 and removed from
	// the embedded default), so the armed reconcile's append-only union contributes
	// nothing to `modules:` — the user's `modules: [web]` survives as-is (the
	// deprecated field is preserved through reconcile, not added to).
	armedAfter, err := os.ReadFile(filepath.Join(root, ".vh-agent-harness/vh-harness-profile.yml"))
	if err != nil {
		t.Fatalf("read armed after: %v", err)
	}
	armedStr := string(armedAfter)
	for _, want := range []string{"supervised", "web", "backlog: true"} {
		if !strings.Contains(armedStr, want) {
			t.Errorf("armed reconcile lost user value %q; got:\n%s", want, armedStr)
		}
	}
	// Doctor must be HEALTHY now (armed is schema-valid after reconcile).
	docOut := seamDoctorOut(t, root)
	if !strings.Contains(docOut, "result: HEALTHY") {
		t.Errorf("doctor want HEALTHY after clean reconcile, got %q", docOut)
	}
}

// --- seam update: armed conflict -> proposal ---------------------------

// TestSeamUpdate_ArmedConflictEmitsProposal confirms a needs-decision conflict
// (a profile value the platform's enum has withdrawn) leaves the project
// instance untouched and reports a structured proposal (no conflict markers).
func TestSeamUpdate_ArmedConflictEmitsProposal(t *testing.T) {
	root := t.TempDir()
	seamInstallInto(t, root)

	// Set an invalid profile the platform enum does not recognize.
	conflict := []byte("profile: experimental\nmodules: [core]\nfeatures:\n  backlog: false\noverlays: []\npolicy_packs: []\n")
	if err := os.WriteFile(filepath.Join(root, ".vh-agent-harness/vh-harness-profile.yml"), conflict, 0o644); err != nil {
		t.Fatalf("set conflict armed: %v", err)
	}
	before, _ := os.ReadFile(filepath.Join(root, ".vh-agent-harness/vh-harness-profile.yml"))

	out, _ := seamUpdateOut(t, root)
	if !strings.Contains(out, "proposal") && !strings.Contains(out, "PROPOSAL") {
		t.Errorf("update want proposal outcome, got %q", out)
	}

	// Project instance left untouched (no conflict markers, byte-identical).
	after, _ := os.ReadFile(filepath.Join(root, ".vh-agent-harness/vh-harness-profile.yml"))
	if string(after) != string(before) {
		t.Errorf("armed conflict must leave project instance untouched; it changed")
	}
	if strings.Contains(string(after), "<<<<") || strings.Contains(string(after), ">>>>") {
		t.Errorf("armed conflict must NOT drop conflict markers; found them")
	}
}

// TestSeamUpdate_OriginHashPreservesAuthoredEdit is the seam-level proof of the
// origin-hash update sync (decision memo origin-hash-update-sync.md, OPT-A):
// a consumer hand-edit to an AUTHORED platform_managed file (the composed
// AGENTS.core.md, the same surface as vh-video-maker's rule 6) is PRESERVED
// across `vh-agent-harness update` — reported as managed-diverged, bytes
// byte-identical — rather than silently clobbered. This complements the
// substrate-level crux (internal/substrate TestApply_OriginHashThreeWay...) by
// exercising the real CLI update command end-to-end through the seam.
func TestSeamUpdate_OriginHashPreservesAuthoredEdit(t *testing.T) {
	root := t.TempDir()
	seamInstallInto(t, root)

	// The consumer hand-edits an authored platform_managed file. This is the
	// composed AGENTS.core.md — exactly the surface where vh-video-maker's
	// rule 6 lives only in the render and is silently dropped on update today.
	const authoredRel = ".vh-agent-harness/AGENTS.core.md"
	const consumerEdit = "# CONSUMER HAND-EDIT (e.g. rule 6) — must survive update\n"
	if err := os.WriteFile(filepath.Join(root, authoredRel), []byte(consumerEdit), 0o644); err != nil {
		t.Fatalf("hand-edit authored managed: %v", err)
	}

	out, err := seamUpdateOut(t, root)
	if err != nil {
		t.Fatalf("seam update: %v (out=%q)", err, out)
	}
	// The edited authored managed file is PRESERVED, not overwritten.
	if !strings.Contains(out, "managed-diverged") {
		t.Errorf("update want managed-diverged for the consumer-edited authored file, got %q", out)
	}
	got, rerr := os.ReadFile(filepath.Join(root, authoredRel))
	if rerr != nil {
		t.Fatalf("read authored after update: %v", rerr)
	}
	if string(got) != consumerEdit {
		t.Fatalf("consumer hand-edit to authored managed file was NOT preserved (clobbered); want=%q got=%q", consumerEdit, string(got))
	}
}

// --- seam install: idempotent re-install -------------------------------

func TestSeamInstall_IdempotentReinstall(t *testing.T) {
	root := t.TempDir()
	seamInstallInto(t, root)
	// Re-install must be clean (no error; armed-merged or armed-noop, no proposals).
	out2 := ""
	installFl = newInstallFlags()
	installFl.target = root
	cmd, buf := newOutCmd()
	if err := runInstall(cmd, []string{}); err != nil {
		t.Fatalf("re-install: %v (out=%q)", err, buf.String())
	}
	out2 = buf.String()
	if strings.Contains(out2, "PROPOSAL") {
		t.Errorf("idempotent re-install must not emit proposals, got %q", out2)
	}
	// Lineage still parseable and embed-fs rendered.
	lin, err := lineage.Read(root)
	if err != nil {
		t.Fatalf("re-install lineage unreadable: %v", err)
	}
	if lin.Render.RenderedBy != "embed-fs" {
		t.Errorf("re-install rendered_by: got %q want embed-fs", lin.Render.RenderedBy)
	}
}

// TestSeamReinstall_ReportsManagedUnchangedOnCurrentTree verifies the user-
// facing summary distinguishes already-current managed files: a re-install over
// a tree whose managed files are byte-identical to the corpus reports
// managed-unchanged (not managed-overwrite) for those files, while a drifted
// managed file still reports managed-overwrite.
func TestSeamReinstall_ReportsManagedUnchangedOnCurrentTree(t *testing.T) {
	root := t.TempDir()
	seamInstallInto(t, root)

	// Corrupt exactly one platform-REGENERATED managed file (allowed-commands.js,
	// exempt from origin-hash preservation so it still refreshes); the rest stay
	// byte-identical to the corpus. An AUTHORED managed file like AGENTS.core.md
	// would instead be PRESERVED (managed-diverged) once consumer-edited — see
	// TestSeamUpdate_OriginHashPreservesAuthoredEdit for that behavior.
	const driftedRel = ".opencode/repo-configs/allowed-commands.js"
	if err := os.WriteFile(filepath.Join(root, driftedRel), []byte("CORRUPTED\n"), 0o644); err != nil {
		t.Fatalf("corrupt managed: %v", err)
	}

	installFl = newInstallFlags()
	installFl.target = root
	cmd, buf := newOutCmd()
	if err := runInstall(cmd, []string{}); err != nil {
		t.Fatalf("re-install: %v (out=%q)", err, buf.String())
	}
	out := buf.String()

	// The drifted file -> managed-overwrite.
	if !strings.Contains(out, "managed-overwrite") {
		t.Errorf("want managed-overwrite for the drifted file, got %q", out)
	}
	// The byte-identical majority -> managed-unchanged.
	if !strings.Contains(out, "managed-unchanged") {
		t.Errorf("want managed-unchanged for already-current managed files, got %q", out)
	}
}

// --- classifier reads S2 manifest (smoke) ------------------------------

// TestSeamClassifier_ReadsCoreOwnership confirms the seam's apply-time classifier
// (seamClassifierWithOverlays, the one install/update actually use) is built
// from the core ownership defaults and classifies the armed/owned exceptions
// correctly (the rest being platform_managed). Called on the pure core-only
// map — no overlays, nothing staged, no inactive set — with no overrides. No
// generated managed path (the body-only leaf prompt) is registered there.
func TestSeamClassifier_ReadsCoreOwnership(t *testing.T) {
	defaults, err := seamOwnershipDefaults(nil, nil, false)
	if err != nil {
		t.Fatalf("seamOwnershipDefaults: %v", err)
	}
	cls, err := seamClassifierWithOverlays(defaults, nil)
	if err != nil {
		t.Fatalf("seamClassifierWithOverlays: %v", err)
	}
	// The generated leaf prompt has no corpus source: with nothing staged it
	// is unknown to the classifier (never a free platform_managed slot).
	if _, ok := cls.Classify(resolver.LeafPromptRelPath); ok {
		t.Errorf("an unstaged generated path must not be classified")
	}
	cases := []struct {
		path string
		want ownership.Class
	}{
		{".vh-agent-harness/vh-harness-profile.yml", ownership.ClassPlatformArmed},
		{".vh-agent-harness/complexity-policy.yml", ownership.ClassPlatformArmed},
		{".opencode/repo-configs/complexity-dispositions.yml", ownership.ClassProjectOwned},
		{".opencode/repo-configs/forbidden-patterns.project.js", ownership.ClassProjectOwned},
		{".vh-agent-harness/config-transform.mjs", ownership.ClassProjectOwned},
		{".vh-agent-harness/config-transform.core.mjs", ownership.ClassPlatformManaged},
		{".vh-agent-harness/AGENTS.core.md", ownership.ClassPlatformManaged},
		{".opencode/agents/build.md", ownership.ClassPlatformManaged},
		{".opencode/skills/gated-commit/SKILL.md", ownership.ClassPlatformManaged},
	}
	for _, c := range cases {
		got, ok := cls.Classify(c.path)
		if !ok {
			t.Errorf("Classify(%q): not classified (fail-closed)", c.path)
			continue
		}
		if got.Class != c.want {
			t.Errorf("Classify(%q): got %q want %q", c.path, got.Class, c.want)
		}
	}
}

// --- canonical permission emission (O5 slice 2b) ---------------------------

// TestSeamInstall_EmitsCanonicalPermissions verifies the Go-native permission
// emitter (internal/permconfig) is wired into renderSeamStaging. After a clean
// install:
//   - opencode.jsonc is in canonical normalized form (no // MANAGED / // PROJECT:
//     comments; Q1b deterministic JSONC).
//   - features.backlog=true (the default install) → the normalize-backlog.js
//     permission entry IS present (the resolver wipe bug is fixed by the Go
//     emitter).
//   - allowed-commands.js is generated from Go canonical tables with the JS
//     module export shape the shell-guard runtime hook imports.
//   - doctor passes HEALTHY immediately (managed-drift is byte-stable across
//     update→doctor because both re-render via the same renderSeamStaging).
func TestSeamInstall_EmitsCanonicalPermissions(t *testing.T) {
	root := t.TempDir()
	seamInstallInto(t, root)

	cfg, err := os.ReadFile(filepath.Join(root, "opencode.jsonc"))
	if err != nil {
		t.Fatalf("read opencode.jsonc: %v", err)
	}
	cfgStr := string(cfg)
	if strings.Contains(cfgStr, "// MANAGED") || strings.Contains(cfgStr, "// PROJECT:") {
		t.Errorf("canonical opencode.jsonc must NOT carry comments (Q1b); found // MANAGED or // PROJECT:")
	}
	if !strings.Contains(cfgStr, "normalize-backlog.js") {
		t.Errorf("features.backlog=true (default install) must include normalize-backlog permission; the resolver wipe bug is fixed by the Go emitter")
	}

	ac, err := os.ReadFile(filepath.Join(root, ".opencode", "repo-configs", "allowed-commands.js"))
	if err != nil {
		t.Fatalf("read allowed-commands.js: %v", err)
	}
	acStr := string(ac)
	if !strings.Contains(acStr, "export const COMMANDS = {") {
		t.Errorf("allowed-commands.js must have the JS module export shape shell-guard imports; got prefix %q", acStr[:min(60, len(acStr))])
	}
	if !strings.HasPrefix(acStr, "// GENERATED by") {
		t.Errorf("allowed-commands.js must start with a GENERATED header marking it as non-editable")
	}
	for _, key := range []string{"readonly:", "git_readonly:", "gate:"} {
		if !strings.Contains(acStr, key) {
			t.Errorf("allowed-commands.js must declare group %q", key)
		}
	}

	out := seamDoctorOut(t, root)
	if !strings.Contains(out, "result: HEALTHY") {
		t.Errorf("doctor want HEALTHY after install with Go-emitted permissions, got %q", out)
	}
}

// TestSeamUpdate_BacklogFeatureOffExcludesPermission verifies the Go emitter
// respects features.backlog=false: the normalize-backlog.js permission entry
// must be ABSENT from opencode.jsonc, and doctor must still pass HEALTHY (no
// false drift from the conditional collapsing).
func TestSeamUpdate_BacklogFeatureOffExcludesPermission(t *testing.T) {
	root := t.TempDir()
	seamInstallInto(t, root)
	writeProfile(t, root, "profile: minimal\nmodules: [core]\nfeatures:\n  backlog: false\noverlays: []\npolicy_packs: []\n")
	if _, err := seamUpdateOut(t, root); err != nil {
		t.Fatalf("update with backlog=false: %v", err)
	}
	cfg, err := os.ReadFile(filepath.Join(root, "opencode.jsonc"))
	if err != nil {
		t.Fatalf("read opencode.jsonc: %v", err)
	}
	if strings.Contains(string(cfg), "normalize-backlog.js") {
		t.Errorf("features.backlog=false must EXCLUDE normalize-backlog permission; still present after update")
	}
	out := seamDoctorOut(t, root)
	if !strings.Contains(out, "result: HEALTHY") {
		t.Errorf("doctor want HEALTHY with backlog=false, got %q", out)
	}
}

// TestSeamInstall_GateExemptAgentOmitsGateCommands verifies a gate-exempt agent
// (build) has NO gate command entries in its permission.bash block, while the
// sole gate-enabled agent (committer) DOES have gate entries with "allow". This
// is the OpenCode deriveSubagentSessionPermission correctness contract: a parent
// gate deny would bleed into the committer subagent and block commits.
//
// Phase 5: the bare install renders the embedded-default `profile: minimal`
// (baseline-only — no committer). This test needs the gated-commit cluster, so
// it switches the profile to `supervised` and updates before asserting. The
// gate-exempt/gate-enabled contract under test is unchanged; only the profile
// setup is Phase-5-aware.
func TestSeamInstall_GateExemptAgentOmitsGateCommands(t *testing.T) {
	root := t.TempDir()
	seamInstallInto(t, root)
	// Render the gated-commit cluster (committer et al.) via the supervised preset.
	writeProfile(t, root, "profile: supervised\nfeatures:\n  backlog: true\noverlays: []\npolicy_packs: []\n")
	if _, err := seamUpdateOut(t, root); err != nil {
		t.Fatalf("update with profile:supervised: %v", err)
	}
	cfg, err := os.ReadFile(filepath.Join(root, "opencode.jsonc"))
	if err != nil {
		t.Fatalf("read opencode.jsonc: %v", err)
	}
	// The canonical output is valid JSON (comments dropped per Q1b), so we can
	// parse it directly and navigate to specific agent permission blocks.
	var doc struct {
		Agent map[string]struct {
			Permission struct {
				Bash map[string]string `json:"bash"`
			} `json:"permission"`
		} `json:"agent"`
	}
	if err := json.Unmarshal(cfg, &doc); err != nil {
		t.Fatalf("unmarshal canonical opencode.jsonc: %v", err)
	}

	// build is gate-exempt → must NOT contain any commit-gate MUTATION entries.
	// (.opencode/scripts/commit-gate.sh status is a pure-read metadata probe and
	// lives in the readonly group, so build legitimately carries it with "allow"
	// — Q2 split. Only mutation verbs stay gate-grouped.)
	buildBash := doc.Agent["build"].Permission.Bash
	if buildBash == nil {
		t.Fatal("build agent permission.bash block is missing")
	}
	for cmd := range buildBash {
		if !strings.Contains(cmd, "commit-gate.sh") {
			continue
		}
		if strings.HasSuffix(cmd, " status") {
			continue // read-only status check; allowed for all agents
		}
		t.Errorf("build agent (gate-exempt) must NOT have gate mutation entries; found %q in its permission.bash", cmd)
	}

	// committer is the ONLY gate-enabled agent → must have commit-gate entries
	// with "allow".
	committerBash := doc.Agent["committer"].Permission.Bash
	if committerBash == nil {
		t.Fatal("committer agent permission.bash block is missing")
	}
	foundGateAllow := false
	for cmd, decision := range committerBash {
		if strings.Contains(cmd, "commit-gate.sh") && decision == "allow" {
			foundGateAllow = true
			break
		}
	}
	if !foundGateAllow {
		t.Errorf("committer agent (gate-enabled) must have at least one commit-gate.sh entry with 'allow'")
	}
}

// --- migration detection (O5 slice 2c, Q5c) ---------------------------------

// TestMigration_AllowedCommandsCustomized verifies isAllowedCommandsCustomized
// detects when the live allowed-commands.js differs from the generated form.
// This is the Q5c migration courtesy check: never silently overwrite a
// customized file without warning the operator.
func TestMigration_AllowedCommandsCustomized(t *testing.T) {
	root := t.TempDir()
	seamInstallInto(t, root)

	// After a clean install, the live file must match the generated form → NOT
	// customized. We verify this by rendering fresh staging and comparing.
	staging := t.TempDir()
	sub, err := coreSubFSImpl()
	if err != nil {
		t.Fatalf("coreSubFSImpl: %v", err)
	}
	renderer := substrate.EmbedFSRenderer{Source: sub}
	answers := mergeRenderAnswers(installRenderAnswers(root), readProfileAnswers(root))
	if _, _, _, err := renderSeamStaging(staging, renderer, answers, root, nil); err != nil {
		t.Fatalf("render staging: %v", err)
	}
	if isAllowedCommandsCustomized(root, staging) {
		t.Errorf("clean install must NOT flag allowed-commands.js as customized")
	}

	// Now corrupt the live file — simulate an operator who added a custom command.
	acPath := filepath.Join(root, ".opencode", "repo-configs", "allowed-commands.js")
	if err := os.WriteFile(acPath, []byte("// my custom edits\nexport const COMMANDS = { custom: [] };\n"), 0o644); err != nil {
		t.Fatalf("customize allowed-commands.js: %v", err)
	}
	if !isAllowedCommandsCustomized(root, staging) {
		t.Errorf("customized allowed-commands.js must be DETECTED as customized")
	}
}

// TestMigration_UpdateOverwritesCustomizedAllowedCommands verifies that update
// proceeds (non-blocking) and overwrites a customized allowed-commands.js with
// the canonical form. The migration warning is non-blocking (the file is
// platform_managed); the operator is warned on stderr but the update succeeds.
func TestMigration_UpdateOverwritesCustomizedAllowedCommands(t *testing.T) {
	root := t.TempDir()
	seamInstallInto(t, root)

	// Customize the live file.
	acPath := filepath.Join(root, ".opencode", "repo-configs", "allowed-commands.js")
	custom := []byte("// my custom edits\nexport const COMMANDS = { custom: [] };\n")
	if err := os.WriteFile(acPath, custom, 0o644); err != nil {
		t.Fatalf("customize allowed-commands.js: %v", err)
	}

	// Update must succeed (non-blocking warning).
	if _, err := seamUpdateOut(t, root); err != nil {
		t.Fatalf("update with customized allowed-commands.js must succeed (non-blocking warning): %v", err)
	}

	// After update, the file must be the canonical generated form.
	ac, err := os.ReadFile(acPath)
	if err != nil {
		t.Fatalf("read allowed-commands.js after update: %v", err)
	}
	if !strings.Contains(string(ac), "// GENERATED by") {
		t.Errorf("customized allowed-commands.js must be overwritten with canonical GENERATED form after update")
	}
	if strings.Contains(string(ac), "my custom edits") {
		t.Errorf("custom content must NOT survive the canonical overwrite")
	}

	// Doctor must still pass.
	out := seamDoctorOut(t, root)
	if !strings.Contains(out, "result: HEALTHY") {
		t.Errorf("doctor want HEALTHY after update overwrote customized file, got %q", out)
	}
}

// --- live entries that are not regular files: every reader inspects first ----

// liveEntryTimeout bounds each operation the tests below run over a managed
// path that holds a named pipe. Opening a pipe blocks until a writer appears,
// so a reader that opens the entry before inspecting it never returns; the
// test then fails on the timeout instead of hanging the run.
const liveEntryTimeout = 20 * time.Second

// mkfifo plants a named pipe at path. It skips the test where the platform
// cannot create one (Windows has no mkfifo; a sandbox may refuse it).
func mkfifo(t *testing.T, path string) {
	t.Helper()
	if runtime.GOOS == "windows" {
		t.Skip("Mkfifo is Unix-only")
	}
	if err := syscall.Mkfifo(path, 0o644); err != nil {
		t.Skipf("Mkfifo unsupported on this platform/sandbox (%v); cannot exercise a named pipe", err)
	}
	if info, lerr := os.Lstat(path); lerr != nil || info.Mode()&os.ModeNamedPipe == 0 {
		t.Fatalf("fixture guard: a named pipe must sit at %s; err=%v mode=%v", path, lerr, info)
	}
}

// bounded runs fn in its own goroutine and fails the test when it has not
// returned within liveEntryTimeout. fn runs the operation under test and
// stores its results in captured variables; the assertions belong to the test
// goroutine, after bounded returns. On a timeout the process cwd is restored
// by hand — the seam helpers chdir into the fixture and restore it in a
// defer a blocked call never reaches — so the tests that follow are not
// misled; the blocked goroutine itself is left behind and dies with the test
// binary. A timeout is the hang these tests exist to rule out: a live entry
// was opened instead of inspected.
func bounded(t *testing.T, what string, fn func()) {
	t.Helper()
	saved, gerr := os.Getwd()
	if gerr != nil {
		t.Fatalf("getcwd: %v", gerr)
	}
	done := make(chan struct{})
	go func() {
		defer close(done)
		fn()
	}()
	select {
	case <-done:
	case <-time.After(liveEntryTimeout):
		_ = os.Chdir(saved)
		t.Fatalf("%s did not return within %s: a live entry was opened instead of inspected (an open on a named pipe blocks until a writer appears)", what, liveEntryTimeout)
	}
}

// diffLineFor returns the `diff` output line that names rel (the category
// label is padded, so a "<label> <rel>" substring never matches), or "" when
// diff says nothing about the path. The summary line is skipped.
func diffLineFor(out, rel string) string {
	for _, line := range strings.Split(out, "\n") {
		if strings.HasPrefix(line, "summary:") {
			continue
		}
		if strings.Contains(line, rel) {
			return line
		}
	}
	return ""
}

// assertNonRegularClause pins doctor's one managed-drift clause for a single
// non-regular entry at rel: the section's line for the path states the kind,
// that the entry was NOT opened, read or compared, and the one remedy for the
// entry (removal by hand, then update). accept-platform may appear only AFTER
// that remedy — as the route back to the platform bytes once the entry is
// gone — never as a way to deal with the entry itself (it refuses one too).
func assertNonRegularClause(t *testing.T, section, rel, kind string) {
	t.Helper()
	clause := ""
	for _, line := range strings.Split(section, "\n") {
		if strings.Contains(line, rel+" is ") {
			clause = line
			break
		}
	}
	for _, want := range []string{rel + " is " + kind + ", not a regular file", "it was not opened, read or compared", "Remove it by hand", "re-run `vh-agent-harness update`"} {
		if !strings.Contains(clause, want) {
			t.Errorf("doctor's clause for the entry must state %q; clause:\n%s", want, clause)
		}
	}
	if at := strings.Index(clause, "accept-platform"); at >= 0 && !strings.Contains(clause[:at], "Remove it by hand") {
		t.Errorf("accept-platform may be named only after the one remedy for the entry, removal by hand; clause:\n%s", clause)
	}
}

// TestSeamLiveEntry_NamedPipeAtOrdinaryManagedPath_ReturnsPromptly pins the
// general rule on an ordinary corpus path: doctor's managed-drift loop,
// `diff`, and the --stale-only candidate enumeration all inspect the live
// entry before anything opens it (readLiveEntry), so a named pipe at
// .opencode/agents/build.md never blocks them. Each reports the entry by path
// and kind instead of reading it — doctor FAILs managed-drift, `diff` lists
// it as non-regular-entry and exits non-zero, and `accept-platform --all
// --stale-only` refuses it with the one refusal every form gives. Nothing is
// written: the pipe is still a pipe and the origin store is byte-identical.
// The control runs first: with the harness's own regular file in place, doctor
// is in sync and `diff` reports nothing about the path.
func TestSeamLiveEntry_NamedPipeAtOrdinaryManagedPath_ReturnsPromptly(t *testing.T) {
	const rel = ".opencode/agents/build.md"
	root := t.TempDir()
	seamInstallInto(t, root)
	live := filepath.Join(root, filepath.FromSlash(rel))

	// Control: a regular file behaves as before.
	if section := doctorSection(seamDoctorOut(t, root), "managed-drift"); strings.Contains(section, "FAIL") || !strings.Contains(section, "in sync") {
		t.Fatalf("control: a regular managed file is in sync; section:\n%s", section)
	}
	if out, err := seamDiffOut(t, root); err != nil || strings.Contains(out, rel) || strings.Contains(out, "non-regular") {
		t.Fatalf("control: diff reports nothing about an in-sync regular file; err=%v out:\n%s", err, out)
	}

	if err := os.Remove(live); err != nil {
		t.Fatalf("remove the managed file: %v", err)
	}
	mkfifo(t, live)
	ledgerBefore := storeJSON(t, root)

	// The drift report — what `diff` prints and `--stale-only` enumerates
	// from — carries the entry in its own category: never in drifted, missing
	// or ok, since nothing was read; it counts as a problem.
	var rep *seamDriftReport
	var rerr error
	bounded(t, "the drift computation over a named pipe at an ordinary managed path", func() { rep, rerr = computeSeamDrift(root) })
	if rerr != nil {
		t.Fatalf("computeSeamDrift: %v", rerr)
	}
	if len(rep.nonRegular) != 1 || rep.nonRegular[0] != (nonRegularLiveEntry{path: rel, kind: "a named pipe"}) {
		t.Errorf("the report must carry the entry by path and kind; got %+v", rep.nonRegular)
	}
	for name, list := range map[string][]string{"drifted": rep.drifted, "missing": rep.missing, "ok": rep.ok} {
		if slices.Contains(list, rel) {
			t.Errorf("a non-regular entry is read as none of the other categories; found in %s; drifted=%v missing=%v", name, rep.drifted, rep.missing)
		}
	}
	if !rep.hasProblems() {
		t.Errorf("a non-regular entry is a problem for every consumer of the report")
	}

	// doctor returns promptly and FAILs managed-drift, naming path, kind and
	// the one remedy.
	var out string
	bounded(t, "doctor over a named pipe at an ordinary managed path", func() { out = seamDoctorOut(t, root) })
	section := doctorSection(out, "managed-drift")
	if !strings.Contains(section, "FAIL") {
		t.Errorf("doctor must FAIL managed-drift; section:\n%s", section)
	}
	assertNonRegularClause(t, section, rel, "a named pipe")
	if !strings.Contains(out, "result: UNHEALTHY") {
		t.Errorf("a non-regular entry at a managed path makes doctor UNHEALTHY; out:\n%s", out)
	}

	// diff returns promptly, reports the entry as non-regular (never as
	// drifted or missing: nothing was read, so nothing was compared), and
	// exits non-zero.
	var dout string
	var derr error
	bounded(t, "diff over a named pipe at an ordinary managed path", func() { dout, derr = seamDiffOut(t, root) })
	if derr == nil {
		t.Errorf("diff must exit non-zero on a non-regular entry; out:\n%s", dout)
	}
	line := diffLineFor(dout, rel)
	for _, want := range []string{"non-regular-entry", rel, "a named pipe"} {
		if !strings.Contains(line, want) {
			t.Errorf("diff's line for the path must state %q; line:\n%s\nout:\n%s", want, line, dout)
		}
	}
	for _, notWant := range []string{"drifted-vs-render", "missing", "unexpected"} {
		if strings.Contains(line, notWant) {
			t.Errorf("a non-regular entry is read as none of the other categories; found %q; line:\n%s", notWant, line)
		}
	}
	if !strings.Contains(dout, "1 non-regular-entry") {
		t.Errorf("diff's summary must count the non-regular entry; out:\n%s", dout)
	}

	// accept-platform --all --stale-only returns promptly and refuses the
	// path with the refusal every form gives (path, kind, remedy).
	var aout string
	var aerr error
	bounded(t, "accept-platform --all --stale-only over a named pipe at an ordinary managed path", func() {
		aout, aerr = seamAcceptPlatformBatchOut(t, root, true, true)
	})
	assertAcceptRefused(t, aout, aerr, rel, "a named pipe")
	if !strings.Contains(aout, "accept-platform summary: 0 accepted,") || !strings.Contains(aout, "1 failed") {
		t.Errorf("--stale-only must accept nothing and count the one refusal as failed; out:\n%s", aout)
	}

	// Nothing was written by any of the three.
	if info, lerr := os.Lstat(live); lerr != nil || info.Mode()&os.ModeNamedPipe == 0 {
		t.Errorf("the named pipe must be left as planted; err=%v mode=%v", lerr, info)
	}
	assertNoTempBeside(t, filepath.Dir(live))
	if got := storeJSON(t, root); got != ledgerBefore {
		t.Errorf("no command may write the origin store; before:\n%s\nafter:\n%s", ledgerBefore, got)
	}
}

// TestReadLiveEntry_States pins the inspect-first reader itself: every state
// it distinguishes, and the kind it reports for each. A non-regular entry is
// classified from os.Lstat alone and never opened — the named-pipe case runs
// under bounded() for that reason — and a symbolic link is reported as the
// link, never followed to its target. Unreadable is reached without
// permissions (a chmod-based case would pass as root): a regular file in the
// way of the path's parent makes os.Lstat fail with something other than
// not-exist. A device is not planted (it takes privileges the test must not
// assume); its kind is covered by the ModeDevice branch in kind().
func TestReadLiveEntry_States(t *testing.T) {
	root := t.TempDir()
	join := func(rel string) string { return filepath.Join(root, filepath.FromSlash(rel)) }

	// Absent: nothing at the path.
	if e := readLiveEntry(root, "no/such/file.md"); e.state != liveEntryAbsent || e.info != nil || e.bytes != nil || !errors.Is(e.err, fs.ErrNotExist) || e.kind() != "absent" {
		t.Errorf("absent: got state=%d info=%v bytes=%v err=%v kind=%q", e.state, e.info, e.bytes, e.err, e.kind())
	}

	// Regular: read in full; kind() is truthful for a regular file too.
	if err := os.MkdirAll(join("dir"), 0o755); err != nil {
		t.Fatalf("mkdir: %v", err)
	}
	want := []byte("body\n")
	if err := os.WriteFile(join("dir/file.md"), want, 0o644); err != nil {
		t.Fatalf("write: %v", err)
	}
	if e := readLiveEntry(root, "dir/file.md"); e.state != liveEntryRegular || !bytes.Equal(e.bytes, want) || e.err != nil || e.kind() != "a regular file" {
		t.Errorf("regular: got state=%d bytes=%q err=%v kind=%q", e.state, e.bytes, e.err, e.kind())
	}

	// Non-regular entries: each reported by kind, bytes never read.
	if e := readLiveEntry(root, "dir"); e.state != liveEntryNotRegular || e.bytes != nil || e.err != nil || e.kind() != "a directory" {
		t.Errorf("directory: got state=%d bytes=%v err=%v kind=%q", e.state, e.bytes, e.err, e.kind())
	}
	if err := os.Symlink("file.md", join("dir/link.md")); err != nil {
		t.Skipf("symlink unsupported on this platform/sandbox (%v)", err)
	}
	// A link to a regular file is still the link — never followed, never read.
	if e := readLiveEntry(root, "dir/link.md"); e.state != liveEntryNotRegular || e.bytes != nil || e.err != nil || e.kind() != "a symbolic link" {
		t.Errorf("symlink to a regular file: got state=%d bytes=%v err=%v kind=%q", e.state, e.bytes, e.err, e.kind())
	}
	if err := os.Symlink("nowhere.md", join("dir/dangling.md")); err != nil {
		t.Fatalf("dangling symlink: %v", err)
	}
	if e := readLiveEntry(root, "dir/dangling.md"); e.state != liveEntryNotRegular || e.bytes != nil || e.err != nil || e.kind() != "a symbolic link" {
		t.Errorf("dangling symlink: got state=%d bytes=%v err=%v kind=%q", e.state, e.bytes, e.err, e.kind())
	}
	ln, serr := net.Listen("unix", join("dir/sock"))
	if serr != nil {
		t.Skipf("a unix socket cannot be bound on this platform/sandbox (%v)", serr)
	}
	defer ln.Close()
	if e := readLiveEntry(root, "dir/sock"); e.state != liveEntryNotRegular || e.bytes != nil || e.err != nil || e.kind() != "a socket" {
		t.Errorf("socket: got state=%d bytes=%v err=%v kind=%q", e.state, e.bytes, e.err, e.kind())
	}
	mkfifo(t, join("dir/pipe"))
	var pipe liveEntry
	bounded(t, "readLiveEntry over a named pipe", func() { pipe = readLiveEntry(root, "dir/pipe") })
	if pipe.state != liveEntryNotRegular || pipe.bytes != nil || pipe.err != nil || pipe.kind() != "a named pipe" {
		t.Errorf("named pipe: got state=%d bytes=%v err=%v kind=%q", pipe.state, pipe.bytes, pipe.err, pipe.kind())
	}

	// Unreadable: the entry cannot be inspected at all (os.Lstat fails with
	// something other than not-exist — here a regular file in the parent's
	// way), and it is NOT reported absent, nor called absent.
	if e := readLiveEntry(root, "dir/file.md/child.md"); e.state != liveEntryUnreadable || e.info != nil || e.bytes != nil || e.err == nil || errors.Is(e.err, fs.ErrNotExist) || e.kind() != "an entry that could not be inspected" {
		t.Errorf("unreadable: got state=%d info=%v err=%v kind=%q", e.state, e.info, e.err, e.kind())
	}
}

// TestSeamLiveEntry_NamedPipeAtCohortScannedPath_ReturnsPromptly pins the
// cohort scanner (sweepLiveCohortTree — doctor's cohort-links check, the
// update and accept-platform cohort preflights) on the same inspect-first
// rule: it reads every .js/.mjs under .opencode/ with os.ReadFile, so a named
// pipe at any such path blocked it until a writer appeared. The pipe sits at
// an UNMANAGED .mjs path here, so only the scanner can care about it: the
// sweep returns promptly and omits the entry like an unreadable file (honest
// absence), doctor returns promptly, and `diff` lists the pipe as what it is
// to the corpus — unexpected — never opening it. The control runs first.
func TestSeamLiveEntry_NamedPipeAtCohortScannedPath_ReturnsPromptly(t *testing.T) {
	const pipe = ".opencode/cohort-pipe.mjs"
	const known = ".opencode/scripts/normalize-backlog.js"
	root := t.TempDir()
	seamInstallInto(t, root)
	// Control: the scanner carries the harness's own script.
	if tree, err := sweepLiveCohortTree(root); err != nil || len(tree[known]) == 0 {
		t.Fatalf("control: the sweep must carry %s; err=%v present=%v", known, err, len(tree[known]) > 0)
	}
	live := filepath.Join(root, filepath.FromSlash(pipe))
	mkfifo(t, live)

	// The sweep returns promptly; the pipe is omitted (honest absence), the
	// regular scripts are still carried.
	var tree map[string][]byte
	var terr error
	bounded(t, "the cohort sweep over a named pipe at a .mjs path", func() { tree, terr = sweepLiveCohortTree(root) })
	if terr != nil {
		t.Fatalf("sweepLiveCohortTree: %v", terr)
	}
	if _, carried := tree[pipe]; carried {
		t.Errorf("a named pipe must be omitted from the cohort tree, never read; carried=%v", carried)
	}
	if len(tree[known]) == 0 {
		t.Errorf("the sweep must still carry the regular scripts; %s missing", known)
	}

	// doctor returns promptly, and the omitted pipe is not reported as a
	// broken link (nothing was read, so nothing is claimed about it).
	var out string
	bounded(t, "doctor over a named pipe at a .mjs path", func() { out = seamDoctorOut(t, root) })
	if !strings.Contains(out, "result:") {
		t.Errorf("doctor must complete; out:\n%s", out)
	}
	if section := doctorSection(out, "cohort-links"); strings.Contains(section, pipe) {
		t.Errorf("an omitted entry is an honest absence, not a finding; section:\n%s", section)
	}

	// diff returns promptly; to the corpus the pipe is simply unexpected.
	var dout string
	var derr error
	bounded(t, "diff over a named pipe at a .mjs path", func() { dout, derr = seamDiffOut(t, root) })
	if line := diffLineFor(dout, pipe); derr == nil || !strings.HasPrefix(line, "unexpected") || strings.Contains(line, "non-regular-entry") {
		t.Errorf("diff must list the unmanaged pipe as unexpected and exit non-zero, never as a managed non-regular entry; err=%v line:%q out:\n%s", derr, line, dout)
	}
	if info, lerr := os.Lstat(live); lerr != nil || info.Mode()&os.ModeNamedPipe == 0 {
		t.Errorf("the named pipe must be left as planted; err=%v mode=%v", lerr, info)
	}
}

// --- the apply's destination preflight: a non-regular entry refuses the run ---

// fileSHA256 is the content digest of a regular file: the BEFORE/AFTER
// sentinel on the target of a symbolic link.
func fileSHA256(t *testing.T, path string) string {
	t.Helper()
	b, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("read %s: %v", path, err)
	}
	sum := sha256.Sum256(b)
	return hex.EncodeToString(sum[:])
}

// harnessTreeDigest is the digest of everything under root's .opencode/ and
// .vh-agent-harness/ trees — each entry's path and mode and, for a regular
// file, its size and content — walked without following a link. A refused
// apply leaves it unchanged.
func harnessTreeDigest(t *testing.T, root string) string {
	t.Helper()
	h := sha256.New()
	for _, top := range []string{".opencode", ".vh-agent-harness"} {
		base := filepath.Join(root, filepath.FromSlash(top))
		if _, err := os.Lstat(base); err != nil {
			fmt.Fprintf(h, "%s: absent\n", top)
			continue
		}
		err := filepath.WalkDir(base, func(p string, d fs.DirEntry, err error) error {
			if err != nil {
				return err
			}
			info, ierr := d.Info()
			if ierr != nil {
				return ierr
			}
			rel, rerr := filepath.Rel(root, p)
			if rerr != nil {
				return rerr
			}
			if !info.Mode().IsRegular() {
				fmt.Fprintf(h, "%s %s\n", filepath.ToSlash(rel), info.Mode())
				return nil
			}
			b, berr := os.ReadFile(p)
			if berr != nil {
				return berr
			}
			fmt.Fprintf(h, "%s %s %d %x\n", filepath.ToSlash(rel), info.Mode(), info.Size(), sha256.Sum256(b))
			return nil
		})
		if err != nil {
			t.Fatalf("walk %s: %v", top, err)
		}
	}
	return hex.EncodeToString(h.Sum(nil))
}

// symlinkOrSkip plants a symbolic link at link pointing at target. It skips
// the test where the platform cannot create one.
func symlinkOrSkip(t *testing.T, target, link string) {
	t.Helper()
	if runtime.GOOS == "windows" {
		t.Skip("symlinks need privileges on Windows")
	}
	if err := os.Symlink(target, link); err != nil {
		t.Skipf("symlink unsupported on this platform/sandbox (%v)", err)
	}
	if info, lerr := os.Lstat(link); lerr != nil || info.Mode()&os.ModeSymlink == 0 {
		t.Fatalf("fixture guard: a symbolic link must sit at %s; err=%v mode=%v", link, lerr, info)
	}
}

// nonRegularDestinationRow is one entry a destination of the apply must not
// be: rel is the path the refusal names, clause the "is <kind>, not <what>"
// it states, and plant replaces the live entry with it (returning the target
// of a link to sentinel, or "").
type nonRegularDestinationRow struct {
	name   string
	clause string
	plant  func(t *testing.T, root string) string
}

// TestSeamApply_NonRegularDestination_RefusesBeforeAnyWrite pins the
// preflight every apply passes through (seamApply → preflightApplyDestinations):
// before a plan is built and before anything is written, every live path
// this update would write onto — and every directory it would write into —
// is inspected with os.Lstat. An entry that is not a regular file where a
// file belongs, or not a directory where a directory belongs, refuses the
// WHOLE run with the path, the kind and the remedy, and nothing is written:
// both managed trees are byte-identical afterwards and so is the target of a
// link; `update --dry-run` previews the same refusal. Without the preflight
// the plan read through such entries (a named pipe blocked it until a writer
// appeared) and the write went wherever a link pointed. The fixture carries
// a real pending write (a drifted managed file), so "nothing was written" is
// a claim with something behind it. The control runs first: with regular
// files in place, the drifted file is overwritten as before.
func TestSeamApply_NonRegularDestination_RefusesBeforeAnyWrite(t *testing.T) {
	const agent = ".opencode/agents/build.md"
	live := func(root, rel string) string { return filepath.Join(root, filepath.FromSlash(rel)) }
	// drifted edits a managed file and re-records its origin, so the plan
	// carries a genuine overwrite of it (fixOriginToLive).
	drifted := func(t *testing.T, root, rel string) {
		t.Helper()
		b, err := os.ReadFile(live(root, rel))
		if err != nil {
			t.Fatalf("read %s: %v", rel, err)
		}
		if err := os.WriteFile(live(root, rel), append(b, "drifted for the fixture\n"...), 0o644); err != nil {
			t.Fatalf("drift %s: %v", rel, err)
		}
		fixOriginToLive(t, root, rel)
	}
	beside := func(t *testing.T, root, name string) string {
		t.Helper()
		dir := filepath.Join(root, "outside")
		if err := os.MkdirAll(dir, 0o755); err != nil {
			t.Fatalf("mkdir beside the managed trees: %v", err)
		}
		return filepath.Join(dir, name)
	}
	refuse := func(t *testing.T, err error, row nonRegularDestinationRow, what string) {
		t.Helper()
		if err == nil {
			t.Fatalf("%s must refuse over %s", what, row.name)
		}
		for _, want := range []string{"seam: refusing to apply: ", row.clause, "nothing was written", "Remove or move it aside by hand", "re-run `vh-agent-harness update`"} {
			if !strings.Contains(err.Error(), want) {
				t.Errorf("%s: the refusal must state %q; got %v", what, want, err)
			}
		}
	}

	t.Run("control: regular files in place, a drifted managed file is overwritten as before", func(t *testing.T) {
		root := t.TempDir()
		seamInstallInto(t, root)
		drifted(t, root, agent)
		out, err := seamUpdateOut(t, root)
		if err != nil || !strings.Contains(out, "managed-overwrite") {
			t.Fatalf("update over regular files must apply as before; err=%v out:\n%s", err, out)
		}
		if b, _ := os.ReadFile(live(root, agent)); strings.Contains(string(b), "drifted for the fixture") {
			t.Errorf("the control's overwrite must have landed; out:\n%s", out)
		}
	})

	rows := []nonRegularDestinationRow{
		{"a symbolic link at an ordinary managed path", agent + " is a symbolic link, not a regular file", func(t *testing.T, root string) string {
			keep := beside(t, root, "keep.txt")
			if err := os.WriteFile(keep, []byte("keep me\n"), 0o644); err != nil {
				t.Fatalf("write the link's target: %v", err)
			}
			if err := os.Remove(live(root, agent)); err != nil {
				t.Fatalf("remove the managed file: %v", err)
			}
			symlinkOrSkip(t, keep, live(root, agent))
			return keep
		}},
		{"a symbolic link at a regenerated path", allowedCommandsRel + " is a symbolic link, not a regular file", func(t *testing.T, root string) string {
			// A regenerated path is rewritten from staging on every apply,
			// so without the preflight the link's target took the platform
			// bytes on this very update.
			keep := beside(t, root, "generated.js")
			if err := os.WriteFile(keep, []byte("// customized\n"), 0o644); err != nil {
				t.Fatalf("write the link's target: %v", err)
			}
			if err := os.Remove(live(root, allowedCommandsRel)); err != nil {
				t.Fatalf("remove the managed file: %v", err)
			}
			symlinkOrSkip(t, keep, live(root, allowedCommandsRel))
			return keep
		}},
		{"a named pipe at an ordinary managed path", agent + " is a named pipe, not a regular file", func(t *testing.T, root string) string {
			if err := os.Remove(live(root, agent)); err != nil {
				t.Fatalf("remove the managed file: %v", err)
			}
			mkfifo(t, live(root, agent))
			return ""
		}},
		{"a directory where a managed file belongs", agent + " is a directory, not a regular file", func(t *testing.T, root string) string {
			if err := os.Remove(live(root, agent)); err != nil {
				t.Fatalf("remove the managed file: %v", err)
			}
			if err := os.Mkdir(live(root, agent), 0o755); err != nil {
				t.Fatalf("plant the directory: %v", err)
			}
			return ""
		}},
		{"a symbolic link where a managed directory belongs", ".opencode/agents is a symbolic link, not a directory", func(t *testing.T, root string) string {
			moved := beside(t, root, "agents")
			if err := os.Rename(live(root, ".opencode/agents"), moved); err != nil {
				t.Fatalf("move the directory aside: %v", err)
			}
			symlinkOrSkip(t, moved, live(root, ".opencode/agents"))
			return moved + "/build.md"
		}},
		// opencode.jsonc is read BEFORE the preflight by the update path's
		// post-apply path listing, so a plain read there used to open the
		// named pipe (and block: bounded() below would catch it) and follow
		// the link before this refusal could run. The listing now inspects
		// first; the preflight's own refusal is what the operator reads.
		{"a named pipe at opencode.jsonc", "opencode.jsonc is a named pipe, not a regular file", func(t *testing.T, root string) string {
			if err := os.Remove(live(root, opencodeJSONCRel)); err != nil {
				t.Fatalf("remove opencode.jsonc: %v", err)
			}
			mkfifo(t, live(root, opencodeJSONCRel))
			return ""
		}},
		{"a symbolic link at opencode.jsonc", "opencode.jsonc is a symbolic link, not a regular file", func(t *testing.T, root string) string {
			// The link's target is a named pipe on purpose: a reader that
			// FOLLOWS the link opens it and blocks (bounded() catches that),
			// while the inspect-first reader sees the link itself and opens
			// nothing. A regular-file target could not tell the two apart.
			fifo := beside(t, root, "opencode-target.fifo")
			mkfifo(t, fifo)
			if err := os.Remove(live(root, opencodeJSONCRel)); err != nil {
				t.Fatalf("remove opencode.jsonc: %v", err)
			}
			symlinkOrSkip(t, fifo, live(root, opencodeJSONCRel))
			return "" // no sentinel: the target is a pipe, never read by the test either
		}},
	}
	for _, row := range rows {
		t.Run(row.name, func(t *testing.T) {
			root := t.TempDir()
			seamInstallInto(t, root)
			drifted(t, root, agent)
			target := row.plant(t, root)
			before := harnessTreeDigest(t, root)
			sentinel := ""
			if target != "" {
				sentinel = fileSHA256(t, target)
			}
			nothingWritten := func(t *testing.T) {
				t.Helper()
				if got := harnessTreeDigest(t, root); got != before {
					t.Errorf("a refused update must write nothing; the managed trees' digest was %s and is now %s", before, got)
				}
				if target != "" && fileSHA256(t, target) != sentinel {
					t.Errorf("whatever the link points at must be untouched; %s changed", target)
				}
			}

			var out string
			var err error
			bounded(t, "update over "+row.name, func() { out, err = seamUpdateOut(t, root) })
			if err == nil {
				t.Fatalf("update must refuse over %s; out:\n%s", row.name, out)
			}
			refuse(t, err, row, "update")
			nothingWritten(t)

			// The dry-run preview is the refusal the live run gives.
			withDryRun(t, true)
			var dry string
			var derr error
			bounded(t, "update --dry-run over "+row.name, func() { dry, derr = seamUpdateOut(t, root) })
			withDryRun(t, false)
			if derr == nil {
				t.Fatalf("update --dry-run must preview the refusal; out:\n%s", dry)
			}
			refuse(t, derr, row, "update --dry-run")
			nothingWritten(t)
		})
	}
}

// TestSeamUpdate_PartialWriteFailure_AfterThePreflight keeps the seam's
// contract for a GENUINELY partial generation pinned at the CLI level, now
// that a non-regular destination no longer produces one (the preflight
// refuses it before any write:
// TestSeamUpdate_NonRegularDestinationRefused_LineageStability). The fixture
// is what the preflight rightly lets through — a REGULAR file (or directory)
// the write nonetheless cannot complete, because permission denies it; so
// the test skips as root. One managed write fails and the others land, and
// update must neither claim the generation nor advance its provenance: it
// returns nil with an "incomplete:" summary, warns "did not fully apply" on
// stderr naming the failed path, leaves the prior lineage and the prior
// manifest byte-for-byte intact (the generation-wide gate: a skill this run
// wrote to disk is NOT recorded against a generation that did not fully
// apply), and leaves the entry as it was. Both halves of the gate are
// walked: a failed NON-skill write (a regenerated path) and a failed
// tracked-skill write.
func TestSeamUpdate_PartialWriteFailure_AfterThePreflight(t *testing.T) {
	if os.Geteuid() == 0 {
		t.Skip("permission bits do not restrict root; a regular entry cannot be made unwritable")
	}
	rows := []struct {
		name string
		rel  string // the write that fails
		fail func(t *testing.T, root string)
	}{
		{"a non-skill write fails", allowedCommandsRel, func(t *testing.T, root string) {
			live := filepath.Join(root, filepath.FromSlash(allowedCommandsRel))
			if err := os.Chmod(live, 0o000); err != nil {
				t.Fatal(err)
			}
			t.Cleanup(func() { _ = os.Chmod(live, 0o644) })
		}},
		{"a tracked-skill write fails", ".opencode/skills/second-skill/SKILL.md", func(t *testing.T, root string) {
			// The rendered directory exists but denies the create inside it.
			dir := renderedSkillDir(root, "second-skill")
			if err := os.MkdirAll(dir, 0o755); err != nil {
				t.Fatal(err)
			}
			if err := os.Chmod(dir, 0o555); err != nil {
				t.Fatal(err)
			}
			t.Cleanup(func() { _ = os.Chmod(dir, 0o755) })
		}},
	}
	for _, row := range rows {
		t.Run(row.name, func(t *testing.T) {
			root := renderBaseline(t) // manifest = {ghost-skill/SKILL.md}
			// A second tracked skill whose record would appear in the
			// manifest if it were persisted.
			writeTestSkillPack(t, root, "second-skill", "# second-skill\n")
			manifestPath := renderstate.FilePath(root)
			manifestBefore, err := os.ReadFile(manifestPath)
			if err != nil {
				t.Fatalf("read the manifest before: %v", err)
			}
			lineageBefore, err := os.ReadFile(lineage.FilePath(root))
			if err != nil {
				t.Fatalf("read the lineage before: %v", err)
			}
			row.fail(t, root)

			var out string
			var uerr error
			stderr := captureStderr(t, func() { out, uerr = seamUpdateOut(t, root) })
			if uerr != nil {
				t.Fatalf("update must not hard-error on a partial write failure (Apply returns nil; the report says it); got %v (out=%q)", uerr, out)
			}
			if !strings.Contains(out, "incomplete:") {
				t.Errorf("update must surface the incomplete-generation state; out:\n%s", out)
			}
			if !strings.Contains(stderr, "did not fully apply") || !strings.Contains(stderr, row.rel) {
				t.Errorf("update must warn that the generation did not fully apply, naming %s; stderr:\n%s", row.rel, stderr)
			}

			// The gate: the prior manifest is byte-for-byte intact and the
			// second skill is not recorded against the failed generation.
			dests := manifestDestSet(t, root)
			if dests[".opencode/skills/second-skill/SKILL.md"] {
				t.Errorf("the manifest must NOT persist when the generation did not fully apply")
			}
			if !dests[".opencode/skills/ghost-skill/SKILL.md"] {
				t.Errorf("the baseline record must remain in the untouched prior manifest")
			}
			if after, err := os.ReadFile(manifestPath); err != nil || !bytes.Equal(after, manifestBefore) {
				t.Errorf("the prior manifest must be byte-for-byte intact (before %d bytes, after %d; err=%v)", len(manifestBefore), len(after), err)
			}
			// Lineage stability: the prior lineage is byte-for-byte preserved.
			if after, err := os.ReadFile(lineage.FilePath(root)); err != nil || !bytes.Equal(after, lineageBefore) {
				t.Errorf("the prior lineage must be byte-for-byte preserved across a partially-failed update (err=%v)", err)
			}
		})
	}
}
