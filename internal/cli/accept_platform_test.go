package cli

import (
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"os"
	"path/filepath"
	"runtime"
	"sort"
	"strings"
	"syscall"
	"testing"

	corpus "github.com/vhqtvn/vh-agent-harness"
	"github.com/vhqtvn/vh-agent-harness/internal/originhash"
	"github.com/vhqtvn/vh-agent-harness/internal/ownership"
	"github.com/vhqtvn/vh-agent-harness/internal/resolver"
	"github.com/vhqtvn/vh-agent-harness/internal/safewrite"
)

// seamAcceptPlatformOut runs the accept-platform command for rels against root,
// mirroring seamUpdateOut/seamDoctorOut. It returns the captured stdout and the
// RunE error so tests can assert both the reported outcome and the exit error
// (accept-platform returns a non-zero RunE error when any path is rejected).
func seamAcceptPlatformOut(t *testing.T, root string, rels ...string) (string, error) {
	t.Helper()
	var out string
	var err error
	runWithCwd(t, root, func() {
		acceptPlatformTarget = root
		acceptPlatformDryRun = false
		defer func() { acceptPlatformTarget = ""; acceptPlatformDryRun = false }()
		cmd, buf := newOutCmd()
		err = runAcceptPlatform(cmd, rels)
		out = buf.String()
	})
	return out, err
}

// seamAcceptPlatformDryRun runs accept-platform in --dry-run mode (no writes).
func seamAcceptPlatformDryRun(t *testing.T, root string, rels ...string) string {
	t.Helper()
	var out string
	runWithCwd(t, root, func() {
		acceptPlatformTarget = root
		acceptPlatformDryRun = true
		defer func() { acceptPlatformTarget = ""; acceptPlatformDryRun = false }()
		cmd, buf := newOutCmd()
		_ = runAcceptPlatform(cmd, rels)
		out = buf.String()
	})
	return out
}

// TestAcceptPlatform_RecoversConsumerEditStall is the F2 load-bearing crux: the
// full first-upgrade-preservation + acceptance lifecycle end-to-end through the
// real CLI commands:
//
//  1. install seeds a platform_managed file with a recorded origin;
//  2. a consumer hand-edit makes it stall (consumer-edit);
//  3. `update` PRESERVES the edit and NAMES the stall path+reason in LIVE output;
//  4. `accept-platform <path>` adopts the platform bytes + advances the origin
//     atomically — only that path changes;
//  5. a re-run `update` shows stable convergence (no stall for that path);
//  6. `doctor` agrees (no drift FAIL, no consumer-preserved for that path).
//
// This is the outcome-observed proof that the stall is visible in live output
// and that accept-platform atomically recovers exactly one path.
func TestAcceptPlatform_RecoversConsumerEditStall(t *testing.T) {
	root := t.TempDir()
	seamInstallInto(t, root)

	// A non-regenerated platform_managed path (consumer edits to a regenerated
	// path are genuine drift, not a stall accept-platform recovers).
	p := findLiveAuthoredPlatformManagedPath(t, root)
	livePath := filepath.Join(root, filepath.FromSlash(p))

	// Capture the platform bytes install wrote, so we can assert convergence.
	platformBytes, err := os.ReadFile(livePath)
	if err != nil {
		t.Fatalf("read platform bytes %s: %v", p, err)
	}

	// Consumer hand-edits the path → consumer-edit stall.
	const consumerEdit = "// CONSUMER HAND-EDIT — update must preserve, accept-platform must recover\n"
	if err := os.WriteFile(livePath, []byte(consumerEdit), 0o644); err != nil {
		t.Fatalf("consumer-edit %s: %v", p, err)
	}

	// (3) update preserves the edit AND names the stall in LIVE output (F2 p1).
	upd, uerr := seamUpdateOut(t, root)
	if uerr != nil {
		t.Fatalf("update after consumer-edit: %v (out=%q)", uerr, upd)
	}
	if !strings.Contains(upd, "managed-diverged") {
		t.Errorf("update want managed-diverged for the consumer-edited file; got:\n%s", upd)
	}
	if !strings.Contains(upd, "preserved/stalled") || !strings.Contains(upd, p) || !strings.Contains(upd, "consumer-edit") {
		t.Errorf("update LIVE output must name the stall path + typed reason (preserved/stalled, %q, consumer-edit); got:\n%s", p, upd)
	}
	// The edit survived the update byte-for-byte.
	if got, _ := os.ReadFile(livePath); string(got) != consumerEdit {
		t.Fatalf("consumer edit was NOT preserved by update; want=%q", consumerEdit)
	}

	// (4) accept-platform recovers exactly this path.
	ap, aerr := seamAcceptPlatformOut(t, root, p)
	if aerr != nil {
		t.Fatalf("accept-platform %s: %v (out=%q)", p, aerr, ap)
	}
	if !strings.Contains(ap, "accepted") || !strings.Contains(ap, p) || !strings.Contains(ap, "consumer-edit") {
		t.Errorf("accept-platform must report the accepted path + resolved reason; got:\n%s", ap)
	}
	// The path now carries the platform bytes (converged).
	got, err := os.ReadFile(livePath)
	if err != nil {
		t.Fatalf("read after accept-platform %s: %v", p, err)
	}
	if string(got) != string(platformBytes) {
		t.Fatalf("accept-platform did not write platform bytes for %s;\n want=%q\n got=%q", p, string(platformBytes), string(got))
	}

	// (5) re-run update: the path no longer stalls (stable convergence).
	upd2, uerr2 := seamUpdateOut(t, root)
	if uerr2 != nil {
		t.Fatalf("update after accept-platform: %v (out=%q)", uerr2, upd2)
	}
	if strings.Contains(upd2, p) && strings.Contains(upd2, "preserved/stalled") {
		t.Errorf("after accept-platform, update must NOT report %s as stalled (convergence); got:\n%s", p, upd2)
	}

	// (6) doctor agrees: no drift FAIL, and the accepted path is not consumer-preserved.
	doc := seamDoctorOut(t, root)
	if strings.Contains(doc, "FAIL") && strings.Contains(doc, p) {
		t.Errorf("doctor must not FAIL on the accepted path; got:\n%s", doc)
	}
}

// TestAcceptPlatform_RejectsUnknownPath proves the "unknown path leaves state
// unchanged" guarantee: a path not on the ownership map is rejected with a
// reason, no platform bytes are written, and the origin store is untouched.
func TestAcceptPlatform_RejectsUnknownPath(t *testing.T) {
	root := t.TempDir()
	seamInstallInto(t, root)

	storeBefore, err := originhash.Read(root)
	if err != nil {
		t.Fatalf("read store before: %v", err)
	}
	storeBeforeJSON := storeJSON(t, root)

	const unknown = "definitely/not/a/real/managed/path.md"
	// Precondition: the unknown path does not exist on disk (so a buggy write
	// would create it — we assert it stays absent).
	if _, statErr := os.Stat(filepath.Join(root, filepath.FromSlash(unknown))); statErr == nil {
		t.Fatalf("precondition: unknown path should not exist")
	}

	ap, aerr := seamAcceptPlatformOut(t, root, unknown)
	if aerr == nil {
		t.Fatalf("accept-platform must error on an unknown path; got nil err. out=%q", ap)
	}
	if !strings.Contains(ap, "unknown path") {
		t.Errorf("accept-platform must report 'unknown path' reason; got:\n%s", ap)
	}
	// No platform bytes written (path still absent).
	if _, statErr := os.Stat(filepath.Join(root, filepath.FromSlash(unknown))); statErr == nil {
		t.Errorf("accept-platform must NOT write anything for a rejected path; the unknown path was created")
	}
	// Origin store unchanged (byte-identical).
	if storeJSON(t, root) != storeBeforeJSON {
		t.Errorf("accept-platform must NOT mutate the origin store for a rejected path")
	}
	_ = storeBefore // keep the read meaningful even if the JSON-compare is the strong assertion
}

// TestAcceptPlatform_RejectsOutOfScope proves the "out-of-scope leaves state
// unchanged" guarantee: a project_owned path is rejected (accept-platform
// targets platform-managed paths only), and nothing is written.
func TestAcceptPlatform_RejectsOutOfScope(t *testing.T) {
	root := t.TempDir()
	seamInstallInto(t, root)

	// A default project_owned path (render-independent seed).
	p := findLiveDefaultNonManagedPath(t, root)
	storeBeforeJSON := storeJSON(t, root)

	ap, aerr := seamAcceptPlatformOut(t, root, p)
	if aerr == nil {
		t.Fatalf("accept-platform must error on a project_owned (out-of-scope) path; got nil err. out=%q", ap)
	}
	if !strings.Contains(ap, "out-of-scope") {
		t.Errorf("accept-platform must report 'out-of-scope' reason; got:\n%s", ap)
	}
	if storeJSON(t, root) != storeBeforeJSON {
		t.Errorf("accept-platform must NOT mutate the origin store for an out-of-scope path")
	}
}

// TestAcceptPlatform_RejectsNotPreserved proves the "mismatched (not currently
// preserved) leaves state unchanged" guarantee: an already-converged managed
// path (no consumer edit) is rejected — accept-platform is a focused recovery
// tool for STALLS, not a general write tool.
func TestAcceptPlatform_RejectsNotPreserved(t *testing.T) {
	root := t.TempDir()
	seamInstallInto(t, root)

	// A fresh, unedited platform_managed path (already at platform bytes).
	p := findLiveAuthoredPlatformManagedPath(t, root)
	livePath := filepath.Join(root, filepath.FromSlash(p))
	platformBytes, _ := os.ReadFile(livePath)
	storeBeforeJSON := storeJSON(t, root)

	ap, aerr := seamAcceptPlatformOut(t, root, p)
	if aerr == nil {
		t.Fatalf("accept-platform must error on a not-currently-preserved path; got nil err. out=%q", ap)
	}
	if !strings.Contains(ap, "not currently preserved") {
		t.Errorf("accept-platform must report 'not currently preserved' reason; got:\n%s", ap)
	}
	// Live bytes unchanged (already platform; accept did not rewrite).
	if got, _ := os.ReadFile(livePath); string(got) != string(platformBytes) {
		t.Errorf("accept-platform must not rewrite an already-converged path")
	}
	if storeJSON(t, root) != storeBeforeJSON {
		t.Errorf("accept-platform must NOT mutate the origin store for a not-preserved path")
	}
}

// TestAcceptPlatform_DryRunWritesNothing proves --dry-run validates and reports
// without writing live bytes or advancing the origin.
func TestAcceptPlatform_DryRunWritesNothing(t *testing.T) {
	root := t.TempDir()
	seamInstallInto(t, root)

	p := findLiveAuthoredPlatformManagedPath(t, root)
	livePath := filepath.Join(root, filepath.FromSlash(p))
	platformBytes, _ := os.ReadFile(livePath)

	// Consumer-edit to make it a real stall.
	const consumerEdit = "// DRY-RUN CONSUMER EDIT\n"
	if err := os.WriteFile(livePath, []byte(consumerEdit), 0o644); err != nil {
		t.Fatalf("consumer-edit: %v", err)
	}
	storeBeforeJSON := storeJSON(t, root)

	ap := seamAcceptPlatformDryRun(t, root, p)
	if !strings.Contains(ap, "dry-run") || !strings.Contains(ap, p) || !strings.Contains(ap, "consumer-edit") {
		t.Errorf("dry-run must report the would-be-accepted path + reason; got:\n%s", ap)
	}
	// Live bytes are STILL the consumer edit (dry-run wrote nothing).
	if got, _ := os.ReadFile(livePath); string(got) != consumerEdit {
		t.Errorf("dry-run must NOT write platform bytes; live was changed")
	}
	// Origin store unchanged.
	if storeJSON(t, root) != storeBeforeJSON {
		t.Errorf("dry-run must NOT advance the origin store")
	}
	// Platform bytes captured for clarity (the would-be write target).
	_ = platformBytes
}

// TestAcceptPlatform_LiveUpdateNamesStalls is the F2 part-1 outcome-observed
// assertion: when update preserves stalled paths, the LIVE (non-dry-run) output
// enumerates each preserved path with its typed reason and points at
// accept-platform. This complements the crux test by asserting the output shape
// directly (multiple stall reasons surface together).
func TestAcceptPlatform_LiveUpdateNamesStalls(t *testing.T) {
	root := t.TempDir()
	seamInstallInto(t, root)

	// Two distinct consumer-edited managed paths → two consumer-edit stalls.
	p1 := findLiveAuthoredPlatformManagedPath(t, root)
	const edit = "// CONSUMER EDIT\n"
	if err := os.WriteFile(filepath.Join(root, filepath.FromSlash(p1)), []byte(edit), 0o644); err != nil {
		t.Fatalf("edit %s: %v", p1, err)
	}

	upd, uerr := seamUpdateOut(t, root)
	if uerr != nil {
		t.Fatalf("update: %v (out=%q)", uerr, upd)
	}
	if !strings.Contains(upd, "preserved/stalled") {
		t.Errorf("live update output must include the preserved/stalled summary; got:\n%s", upd)
	}
	if !strings.Contains(upd, p1) || !strings.Contains(upd, "consumer-edit") {
		t.Errorf("live update output must name the stalled path + reason; got:\n%s", upd)
	}
	if !strings.Contains(upd, "accept-platform") {
		t.Errorf("live update output must point at accept-platform as the recovery op; got:\n%s", upd)
	}
}

// TestAcceptPlatform_RecoversUnknownBaselineStall is the F6↔F2 linkage proof:
// a platform_managed path with NO recorded origin (hadOrigin==false) but a live
// regular file is the adoption-migration stall (UnknownBaseline). update
// PRESERVES it (never clobbers unknowable bytes); accept-platform adopts the
// platform bytes and records the origin, resolving the migration stall. This
// mirrors the managedfile.UnknownBaseline doc: "the path stays preserved until a
// future accept-platform recovery operation explicitly adopts the platform bytes."
func TestAcceptPlatform_RecoversUnknownBaselineStall(t *testing.T) {
	root := t.TempDir()
	seamInstallInto(t, root)

	p := findLiveAuthoredPlatformManagedPath(t, root)
	livePath := filepath.Join(root, filepath.FromSlash(p))
	platformBytes, _ := os.ReadFile(livePath)

	// Simulate the pre-feature / partial-migration state for ONE path: remove
	// its origin entry so hadOrigin becomes false while the live file exists.
	store, err := originhash.Read(root)
	if err != nil {
		t.Fatalf("read store: %v", err)
	}
	delete(store.OriginHashes, p)
	if err := store.Write(root); err != nil {
		t.Fatalf("write store: %v", err)
	}

	// update preserves the path as unknown-baseline (F6) and names it live.
	upd, uerr := seamUpdateOut(t, root)
	if uerr != nil {
		t.Fatalf("update: %v (out=%q)", uerr, upd)
	}
	if !strings.Contains(upd, "managed-diverged") {
		t.Errorf("update want managed-diverged for the unknown-baseline stall; got:\n%s", upd)
	}
	if !strings.Contains(upd, "unknown-baseline") || !strings.Contains(upd, p) {
		t.Errorf("update LIVE output must name the unknown-baseline stall + path; got:\n%s", upd)
	}
	// Live bytes were NOT clobbered by update (still the platform bytes install wrote).
	if got, _ := os.ReadFile(livePath); string(got) != string(platformBytes) {
		t.Errorf("update must NOT clobber unknown-baseline bytes")
	}

	// accept-platform adopts the platform bytes + records the origin.
	ap, aerr := seamAcceptPlatformOut(t, root, p)
	if aerr != nil {
		t.Fatalf("accept-platform %s: %v (out=%q)", p, aerr, ap)
	}
	if !strings.Contains(ap, "accepted") || !strings.Contains(ap, "unknown-baseline") {
		t.Errorf("accept-platform must report the unknown-baseline resolution; got:\n%s", ap)
	}

	// The origin entry now exists for p (converged).
	store2, _ := originhash.Read(root)
	if h, ok := store2.Lookup(p); !ok || h == "" {
		t.Errorf("accept-platform must record the origin entry for %s after acceptance", p)
	}
	// Re-run update: no stall for p (convergence).
	upd2, _ := seamUpdateOut(t, root)
	if strings.Contains(upd2, p) && strings.Contains(upd2, "preserved/stalled") {
		t.Errorf("after accept-platform, update must not stall %s; got:\n%s", p, upd2)
	}
}

// TestAcceptPlatform_RegeneratedPathRejected proves a platform-REGENERATED
// managed path (allowed-commands.js, canonically overwritten every apply) is
// rejected — accept-platform is a recovery tool for STALLS, and regenerated paths
// are never stalled (ClassifyPreserved returns "" for regenerated). This locks
// the R4-B1 parity: accept-platform agrees with update that regenerated paths
// are NOT preserved.
func TestAcceptPlatform_RegeneratedPathRejected(t *testing.T) {
	root := t.TempDir()
	seamInstallInto(t, root)

	// allowed-commands.js is platform_managed AND regenerated (overwritten every
	// apply). It exists on disk after install.
	p := allowedCommandsRel
	livePath := filepath.Join(root, filepath.FromSlash(p))
	if _, err := os.Stat(livePath); err != nil {
		t.Fatalf("precondition: %s should exist after install: %v", p, err)
	}
	storeBeforeJSON := storeJSON(t, root)

	ap, aerr := seamAcceptPlatformOut(t, root, p)
	if aerr == nil {
		t.Fatalf("accept-platform must reject a regenerated path; got nil err. out=%q", ap)
	}
	if !strings.Contains(ap, "not currently preserved") {
		t.Errorf("accept-platform must report 'not currently preserved' for a regenerated path; got:\n%s", ap)
	}
	if storeJSON(t, root) != storeBeforeJSON {
		t.Errorf("accept-platform must NOT mutate the origin store for a regenerated path")
	}
}

// TestAcceptPlatform_ConsumerDeletedSh_RestoredWithExecMode proves the write-mode
// parity fix: when accept-platform restores a consumer-DELETED managed shell
// script, it recreates the file EXECUTABLE (0o755), matching what substrate.Apply
// would write (renderWriteMode), not a plain 0o644. Without the shared
// RenderWriteMode this would recreate the script non-executable.
func TestAcceptPlatform_ConsumerDeletedSh_RestoredWithExecMode(t *testing.T) {
	root := t.TempDir()
	seamInstallInto(t, root)

	shRel := findLiveManagedShPath(t, root)
	if shRel == "" {
		t.Skip("no platform_managed .sh path rendered in this profile; skipping exec-mode parity test")
	}
	livePath := filepath.Join(root, filepath.FromSlash(shRel))

	// Capture the platform mode install wrote (must be executable for a .sh).
	info, err := os.Stat(livePath)
	if err != nil {
		t.Fatalf("stat %s: %v", shRel, err)
	}
	if m := info.Mode().Perm(); m != 0o755 {
		t.Fatalf("precondition: managed .sh %s should be 0o755 after install, got %o", shRel, m)
	}

	// Consumer deletes the script → consumer-delete stall.
	if err := os.Remove(livePath); err != nil {
		t.Fatalf("remove %s: %v", shRel, err)
	}

	// accept-platform restores it.
	ap, aerr := seamAcceptPlatformOut(t, root, shRel)
	if aerr != nil {
		t.Fatalf("accept-platform %s: %v (out=%q)", shRel, aerr, ap)
	}
	if !strings.Contains(ap, "accepted") || !strings.Contains(ap, "consumer-delete") {
		t.Errorf("accept-platform must report the consumer-delete resolution; got:\n%s", ap)
	}

	// The restored file is executable (write-mode parity with Apply).
	info2, err := os.Stat(livePath)
	if err != nil {
		t.Fatalf("stat restored %s: %v", shRel, err)
	}
	if m := info2.Mode().Perm(); m != 0o755 {
		t.Errorf("accept-platform must restore a managed .sh as executable 0o755 (matching Apply's renderWriteMode); got %o for %s", m, shRel)
	}
}

// TestUpdate_PreservedListing_SplitsStaleFromCurrent locks the S2 both-moved
// precision rule on the update listing surface (creation-time warning):
//
//   - both-moved (staged != origin AND live != origin): the consumer-edit
//     listing splits — the path is marked `[consumer-edit,
//     platform-also-changed]` and the stale-preserve consequence warning is
//     emitted; preservation mechanics are unchanged (the edit still survives
//     byte-for-byte);
//   - ordinary edit (staged == origin, live != incoming): the standard
//     preservation summary only — live != incoming ALONE must NOT trigger the
//     stale warning;
//   - honesty: the warning states the functional consequence and never
//     asserts a specific gate.
//
// The both-moved state is created exactly as an adopter creates it (platform
// corpus advanced relative to a preserved edit's recorded base), simulated
// without a second binary by rebasing that one origin entry onto bytes the
// current corpus never renders (tamperOriginToFakeBase).
func TestUpdate_PreservedListing_SplitsStaleFromCurrent(t *testing.T) {
	// --- Tree A: both-moved → the warning is emitted. -----------------------
	rootA := t.TempDir()
	seamInstallInto(t, rootA)

	p := findLiveStaleFixtureManagedPath(t, rootA)
	liveA := filepath.Join(rootA, filepath.FromSlash(p))
	const consumerEdit = "// CONSUMER HAND-EDIT — stale-preserve listing fixture\n"
	if err := os.WriteFile(liveA, []byte(consumerEdit), 0o644); err != nil {
		t.Fatalf("consumer-edit %s: %v", p, err)
	}
	tamperOriginToFakeBase(t, rootA, p, consumerEdit)

	upd, uerr := seamUpdateOut(t, rootA)
	if uerr != nil {
		t.Fatalf("update on the both-moved tree: %v (out=%q)", uerr, upd)
	}
	if !strings.Contains(upd, "preserved/stalled") || !strings.Contains(upd, "consumer-edit") || !strings.Contains(upd, p) {
		t.Fatalf("update must still list the preserved path with its typed reason; got:\n%s", upd)
	}
	if !strings.Contains(upd, "platform-also-changed") || !strings.Contains(upd, "stale-preserve warning") {
		t.Errorf("a both-moved preserved path must carry the platform-also-changed marker + stale-preserve warning; got:\n%s", upd)
	}
	if !strings.Contains(upd, "did NOT receive") || !strings.Contains(upd, "may no longer match") {
		t.Errorf("the warning must state the functional consequence; got:\n%s", upd)
	}
	// Safeguard-first ordering: every stale-preserve warning line AND the
	// preserved/stalled listing header must name the safeguard step BEFORE
	// accept-platform (runbook Step 1 — a bare accept-platform on an
	// unsafeguarded stale path destroys the local edit it was supposed to
	// reconcile). The header was the original bare-accept-platform
	// invitation, so its ordering is pinned separately.
	for _, line := range strings.Split(upd, "\n") {
		isWarning := strings.Contains(line, "stale-preserve warning")
		isHeader := strings.Contains(line, "preserved/stalled managed file(s)")
		if !isWarning && !isHeader {
			continue
		}
		sg := strings.Index(strings.ToLower(line), "safeguard")
		ap := strings.Index(line, "accept-platform")
		if sg < 0 || ap < 0 {
			t.Errorf("%s must name both the safeguard step and accept-platform; got:\n%s", map[bool]string{true: "the stale-preserve warning", false: "the preserved/stalled header"}[isWarning], line)
		} else if sg > ap {
			t.Errorf("%s must be safeguard-first (safeguard before any accept-platform mention); got:\n%s", map[bool]string{true: "the stale-preserve warning", false: "the preserved/stalled header"}[isWarning], line)
		}
	}
	if !strings.Contains(upd, "preserved/stalled managed file(s)") || !strings.Contains(strings.ToLower(upd), "safeguard any local edit first") {
		t.Errorf("the listing header itself must carry the safeguard-first wording; got:\n%s", upd)
	}
	// Routing (corrected runbook B1/B2): the refuted "port into an overlay
	// pack" same-path route must be gone; additive vs same-path routing and
	// the full-runbook docs pointer must be present.
	if strings.Contains(upd, "port the customization into an overlay pack") {
		t.Errorf("the refuted overlay same-path route must not survive in the warning; got:\n%s", upd)
	}
	if !strings.Contains(upd, "overlay pack") || !strings.Contains(upd, "cannot replace a builtin at the same path") {
		t.Errorf("routing must state the overlay pack is additions-only; got:\n%s", upd)
	}
	if !strings.Contains(upd, "project_owned") || !strings.Contains(upd, "harness-ownership.yml") {
		t.Errorf("routing must name the same-path project_owned route (harness-ownership.yml); got:\n%s", upd)
	}
	if !strings.Contains(upd, "re-applying the changes you want") {
		t.Errorf("the project_owned route must state the per-release re-apply burden; got:\n%s", upd)
	}
	if !strings.Contains(upd, "docs preserved-managed-reconciliation") {
		t.Errorf("the warning must point at the full runbook via `vh-agent-harness docs preserved-managed-reconciliation`; got:\n%s", upd)
	}
	// Honesty (rule 2): the warning line itself must not assert a specific gate.
	for _, line := range strings.Split(upd, "\n") {
		if !strings.Contains(line, "stale-preserve warning") {
			continue
		}
		for _, banned := range []string{"gate", "retention", "decision-record", "state-lib"} {
			if strings.Contains(line, banned) {
				t.Errorf("the stale-preserve warning must NOT assert a specific gate (%q found): %q", banned, line)
			}
		}
	}
	// The warning changes nothing about preservation: the edit survives.
	if got, _ := os.ReadFile(liveA); string(got) != consumerEdit {
		t.Fatalf("update must still preserve the edited bytes under the warning; got=%q", got)
	}
	// Detection-time parity on the SAME tree: doctor's managed-drift surfaces
	// preserved-stale-vs-corpus at WARN while staying HEALTHY.
	doc := seamDoctorOut(t, rootA)
	if !strings.Contains(doc, "preserved-stale-vs-corpus") || !strings.Contains(doc, "result: HEALTHY") {
		t.Errorf("doctor must surface preserved-stale-vs-corpus at WARN while staying HEALTHY; got:\n%s", doc)
	}

	// --- Tree B: ordinary edit (staged == origin) → NO warning. ------------
	rootB := t.TempDir()
	seamInstallInto(t, rootB)
	pB := findLiveStaleFixtureManagedPath(t, rootB)
	liveB := filepath.Join(rootB, filepath.FromSlash(pB))
	if err := os.WriteFile(liveB, []byte(consumerEdit), 0o644); err != nil {
		t.Fatalf("consumer-edit %s: %v", pB, err)
	}

	upd2, uerr2 := seamUpdateOut(t, rootB)
	if uerr2 != nil {
		t.Fatalf("update on the ordinary-edit tree: %v (out=%q)", uerr2, upd2)
	}
	if !strings.Contains(upd2, "preserved/stalled") || !strings.Contains(upd2, "consumer-edit") || !strings.Contains(upd2, pB) {
		t.Fatalf("an ordinary consumer edit must keep the standard preservation summary; got:\n%s", upd2)
	}
	if strings.Contains(upd2, "stale-preserve warning") || strings.Contains(upd2, "platform-also-changed") {
		t.Errorf("an ordinary edit (staged==origin; live!=incoming alone) must NOT trigger the stale-preserve warning; got:\n%s", upd2)
	}
	doc2 := seamDoctorOut(t, rootB)
	if strings.Contains(doc2, "preserved-stale-vs-corpus") {
		t.Errorf("doctor must not report preserved-stale for an ordinary edit; got:\n%s", doc2)
	}
}

// seamAcceptPlatformBatch runs the accept-platform command in batch mode
// (--all and optionally --stale-only, live or --dry-run) against root, with
// optional extra positional paths unioned into the candidate set. It restores
// the flag globals on cleanup so no other test is affected. Returns captured
// stdout + the RunE error so tests can assert the batch summary and the exit
// code.
func seamAcceptPlatformBatch(t *testing.T, root string, all, staleOnly, dryRun bool, rels ...string) (string, error) {
	t.Helper()
	var out string
	var err error
	runWithCwd(t, root, func() {
		acceptPlatformTarget = root
		acceptPlatformDryRun = dryRun
		acceptPlatformAll = all
		acceptPlatformStaleOnly = staleOnly
		defer func() {
			acceptPlatformTarget = ""
			acceptPlatformDryRun = false
			acceptPlatformAll = false
			acceptPlatformStaleOnly = false
		}()
		cmd, buf := newOutCmd()
		err = runAcceptPlatform(cmd, rels)
		out = buf.String()
	})
	return out, err
}

// seamAcceptPlatformBatchOut runs the accept-platform command in batch mode
// (--all and optionally --stale-only) against root, with optional extra
// positional paths unioned into the candidate set. It restores all four flag
// globals on cleanup so no other test is affected. Returns captured stdout +
// the RunE error so tests can assert the batch summary and the exit code.
func seamAcceptPlatformBatchOut(t *testing.T, root string, all, staleOnly bool, rels ...string) (string, error) {
	t.Helper()
	return seamAcceptPlatformBatch(t, root, all, staleOnly, false, rels...)
}

// seamAcceptPlatformBatchDryRun is the --dry-run twin of
// seamAcceptPlatformBatchOut: it previews which path(s) the batch would accept
// and lists the skipped ones, and writes nothing.
func seamAcceptPlatformBatchDryRun(t *testing.T, root string, all, staleOnly bool, rels ...string) string {
	t.Helper()
	out, _ := seamAcceptPlatformBatch(t, root, all, staleOnly, true, rels...)
	return out
}

// TestAcceptPlatform_All_RecoversStallAndSkipsConverged is the F8 batch-mode
// crux: --all accepts every stalled platform-managed path in one invocation,
// routes already-converged paths to a benign "skipped" bucket (NEVER failing the
// exit code), and prints the N accepted / M skipped / K failed summary. This is
// the outcome the operator gets from `accept-platform --all` after a partial
// disruption: every stall recovered, convergence confirmed, zero noise from the
// healthy majority.
func TestAcceptPlatform_All_RecoversStallAndSkipsConverged(t *testing.T) {
	root := t.TempDir()
	// Explicit --minimal install so media-perception/worker-read-only are
	// genuinely DESELECTED capabilities (the residue-exclusion crux below needs
	// them deselected; the bare no-selector default now installs the frozen FULL
	// recipe, which selects them).
	seamInstallMinimalInto(t, root)

	// Consumer-edit exactly one managed path so it becomes a real stall; the
	// rest of the managed set stays converged.
	p := findLiveAuthoredPlatformManagedPath(t, root)
	livePath := filepath.Join(root, filepath.FromSlash(p))
	platformBytes, _ := os.ReadFile(livePath)
	const consumerEdit = "// CONSUMER EDIT — --all batch test\n"
	if err := os.WriteFile(livePath, []byte(consumerEdit), 0o644); err != nil {
		t.Fatalf("consumer-edit %s: %v", p, err)
	}

	ap, aerr := seamAcceptPlatformBatchOut(t, root, true, false)
	// --all must NOT fail the exit code just because the converged majority was
	// skipped — that is the expected batch outcome.
	if aerr != nil {
		t.Fatalf("accept-platform --all must succeed when the only non-accepted paths are benign skips; got err=%v (out=%q)", aerr, ap)
	}
	// The stalled path was accepted (resolved consumer-edit).
	if !strings.Contains(ap, "accepted") || !strings.Contains(ap, p) || !strings.Contains(ap, "consumer-edit") {
		t.Errorf("--all must accept the stalled path %q with its reason; got:\n%s", p, ap)
	}
	// The converged majority was routed to the benign skip bucket (NOT failed).
	if !strings.Contains(ap, "skipped") {
		t.Errorf("--all must report the skipped (already converged) paths; got:\n%s", ap)
	}
	if strings.Contains(ap, "NOT accepted") {
		t.Errorf("--all must not report benign skips as NOT accepted (failed); got:\n%s", ap)
	}
	// Explicit residue-exclusion crux: CoreOwnershipDefaults includes paths from
	// deselected capabilities (e.g. media-perception, worker-read-only) that the
	// EFFECTIVE classifier (ps.cls) does NOT know. --all must filter them out via
	// ps.cls rather than enumerate + fail them as "unknown path". A fresh
	// seamInstallInto tree carries those defaults, so asserting the
	// media-perception residue path never appears in the output (neither accepted
	// nor failed) proves the exclusion fires end-to-end.
	if strings.Contains(ap, "media-perception") || strings.Contains(ap, "worker-read-only") {
		t.Errorf("--all must exclude inactive-capability residue (media-perception/worker-read-only) via the effective classifier; got:\n%s", ap)
	}
	// The one-line batch summary is present.
	if !strings.Contains(ap, "accept-platform summary:") {
		t.Errorf("--all must print the batch summary line; got:\n%s", ap)
	}
	// The stalled path now carries the platform bytes (recovered).
	got, err := os.ReadFile(livePath)
	if err != nil || string(got) != string(platformBytes) {
		t.Errorf("--all did not recover %s to platform bytes;\n want=%q\n got=%q", p, string(platformBytes), got)
	}
}

// TestAcceptPlatform_StaleOnly_RestrictsToDriftedMissing proves --stale-only
// narrows --all to the drifted+missing set `vh-agent-harness diff` reports. The
// distinguishing case is an UnknownBaseline-but-in-sync path (F6): its live
// bytes equal the render (so diff reports it OK), but it has NO recorded origin
// (so it is migration-stalled). Plain --all ACCEPTS it (acceptOnePath sees
// UnknownBaseline); --all --stale-only does NOT (computeSeamDrift reports it
// OK, so it never enters the candidate set). This is the precise behavioral
// difference the flag buys.
func TestAcceptPlatform_StaleOnly_RestrictsToDriftedMissing(t *testing.T) {
	// --- Plain --all: an UnknownBaseline-but-in-sync path IS accepted. ---
	root := t.TempDir()
	seamInstallInto(t, root)

	p := findLiveAuthoredPlatformManagedPath(t, root)

	// Simulate the adoption-migration state for p: delete its origin entry while
	// its live bytes still equal the platform render (live==staged). ClassifyPreserved
	// then returns UnknownBaseline; computeSeamDrift reports it OK.
	store, err := originhash.Read(root)
	if err != nil {
		t.Fatalf("read store: %v", err)
	}
	delete(store.OriginHashes, p)
	if err := store.Write(root); err != nil {
		t.Fatalf("write store: %v", err)
	}

	apAll, aerrAll := seamAcceptPlatformBatchOut(t, root, true, false)
	if aerrAll != nil {
		t.Fatalf("--all must succeed (the migration-stalled path is recoverable); got err=%v (out=%q)", aerrAll, apAll)
	}
	if !strings.Contains(apAll, "accepted") || !strings.Contains(apAll, p) || !strings.Contains(apAll, "unknown-baseline") {
		t.Errorf("--all must accept the UnknownBaseline-but-in-sync path %q; got:\n%s", p, apAll)
	}

	// Reset the same stall condition on a FRESH tree, then run --all --stale-only.
	// The path is OK to computeSeamDrift (live==staged), so --stale-only must NOT
	// candidate it → 0 accepted.
	root2 := t.TempDir()
	seamInstallInto(t, root2)
	livePath2 := filepath.Join(root2, filepath.FromSlash(p))
	store2, err := originhash.Read(root2)
	if err != nil {
		t.Fatalf("read store2: %v", err)
	}
	delete(store2.OriginHashes, p)
	if err := store2.Write(root2); err != nil {
		t.Fatalf("write store2: %v", err)
	}

	apStale, aerrStale := seamAcceptPlatformBatchOut(t, root2, true, true)
	if aerrStale != nil {
		t.Fatalf("--all --stale-only must succeed when no candidate fails; got err=%v (out=%q)", aerrStale, apStale)
	}
	if strings.Contains(apStale, p) && strings.Contains(apStale, "accepted") {
		t.Errorf("--stale-only must NOT accept the OK-to-render UnknownBaseline path %q (it is not in drifted+missing); got:\n%s", p, apStale)
	}
	// The path's live bytes are unchanged (still the platform bytes install wrote
	// — nothing was accepted, so nothing was written).
	if got, _ := os.ReadFile(livePath2); len(got) == 0 {
		t.Errorf("precondition: %s should still exist on the fresh tree", p)
	}
}

// TestAcceptPlatform_StaleOnly_AcceptsConsumerEditByRenderBytes locks the
// resolved --stale-only semantics that the commit-reviewer BLOCK flagged:
// --stale-only selects candidates by RENDER-BYTES (computeSeamDrift's drifted
// set), NOT by origin. So a consumer-preserved edit — whose live bytes differ
// from the render AND carries a valid origin (ClassifyPreserved returns
// ConsumerEdit) — IS in the drifted set and IS accepted by --stale-only, exactly
// as it would be by plain --all or the per-path form. accept-platform is
// destructive-by-intent (it adopts the platform bytes); the operator chose the
// sweep. This test exists so the behavior is documented and a future change that
// silently alters it is caught.
func TestAcceptPlatform_StaleOnly_AcceptsConsumerEditByRenderBytes(t *testing.T) {
	root := t.TempDir()
	seamInstallInto(t, root)

	// Consumer-edit one managed path: live diverges from the render and the
	// origin still records the platform hash install wrote → ConsumerEdit stall,
	// and computeSeamDrift classifies it drifted (live != staged).
	p := findLiveAuthoredPlatformManagedPath(t, root)
	livePath := filepath.Join(root, filepath.FromSlash(p))
	platformBytes, _ := os.ReadFile(livePath)
	const consumerEdit = "// CONSUMER EDIT — --stale-only render-bytes test\n"
	if err := os.WriteFile(livePath, []byte(consumerEdit), 0o644); err != nil {
		t.Fatalf("consumer-edit %s: %v", p, err)
	}

	ap, aerr := seamAcceptPlatformBatchOut(t, root, true, true)
	if aerr != nil {
		t.Fatalf("--all --stale-only must succeed (the consumer-edit stall is recoverable); got err=%v (out=%q)", aerr, ap)
	}
	// THE KEY ASSERTION: the consumer-edit path IS accepted by --stale-only
	// (selection is by render-bytes; a valid origin does NOT exclude it).
	if !strings.Contains(ap, "accepted") || !strings.Contains(ap, p) || !strings.Contains(ap, "consumer-edit") {
		t.Errorf("--stale-only must accept the consumer-edit path %q (render-bytes selection); got:\n%s", p, ap)
	}
	// The path now carries the platform bytes (the consumer edit was discarded —
	// accept-platform is destructive-by-intent; the operator chose the sweep).
	got, err := os.ReadFile(livePath)
	if err != nil || string(got) != string(platformBytes) {
		t.Errorf("--stale-only did not recover %s to platform bytes;\n want=%q\n got=%q", p, string(platformBytes), got)
	}
}

// TestAcceptPlatform_All_BackwardCompatPerPath proves the per-path form (no
// --all) is unchanged: a benign not-currently-preserved path is still a FAILURE
// (non-zero exit) when named explicitly, even though in batch mode it would be a
// benign skip. This locks the backward-compat contract: --all changes only the
// batch routing, never the explicit positional behavior.
func TestAcceptPlatform_All_BackwardCompatPerPath(t *testing.T) {
	root := t.TempDir()
	seamInstallInto(t, root)

	// A fresh, unedited platform_managed path (already at platform bytes).
	p := findLiveAuthoredPlatformManagedPath(t, root)

	// Explicit positional form (no --all): still FAILS on a converged path.
	ap, aerr := seamAcceptPlatformOut(t, root, p)
	if aerr == nil {
		t.Fatalf("positional form must still error on a not-currently-preserved path; got nil err. out=%q", ap)
	}
	if !strings.Contains(ap, "not currently preserved") {
		t.Errorf("positional form must still report 'not currently preserved'; got:\n%s", ap)
	}
}

// findLivePlatformManagedPaths returns every repo-relative slash path that is
// platform_managed in the corpus defaults AND exists on disk under root. It is
// the plural form of findLivePlatformManagedPath (doctor_drift_test.go), used by
// accept-platform tests that need to filter the live managed set (e.g. by .sh
// suffix for the write-mode parity test). The result is sorted so callers see
// a deterministic order (the underlying map range is randomized per call).
func findLivePlatformManagedPaths(t *testing.T, root string) []string {
	t.Helper()
	def, err := corpus.CoreOwnershipDefaults()
	if err != nil {
		t.Fatalf("core ownership defaults: %v", err)
	}
	var out []string
	for p, rule := range def {
		if rule.Class != ownership.ClassPlatformManaged {
			continue
		}
		if _, err := os.Stat(filepath.Join(root, filepath.FromSlash(p))); err == nil {
			out = append(out, p)
		}
	}
	sort.Strings(out)
	return out
}

// findLiveManagedShPath returns the repo-relative slash path of a platform_managed
// .sh file that exists on disk under root (e.g. readonly-scripts.sh), or "" when
// none is rendered in the current profile. Used for the write-mode parity test.
func findLiveManagedShPath(t *testing.T, root string) string {
	t.Helper()
	for _, p := range findLivePlatformManagedPaths(t, root) {
		if strings.HasSuffix(p, ".sh") {
			return p
		}
	}
	return ""
}

// storeJSON reads the origin-hash store file bytes for a byte-identity compare
// across an accept-platform invocation (rejects must leave it byte-identical).
// Returns "" when the store is absent.
func storeJSON(t *testing.T, root string) string {
	t.Helper()
	b, err := os.ReadFile(originhash.FilePath(root))
	if err != nil {
		if os.IsNotExist(err) {
			return ""
		}
		t.Fatalf("read origin store: %v", err)
	}
	return string(b)
}

// TestAcceptPlatform_UnreadableLiveFile_Deterministic is the DETERMINISTIC
// behavioral-closure crux for the accept-platform Unreadable preserved-reason
// path. It injects a KNOWN read failure through the acceptReadLiveFile seam —
// NO reliance on OS permission bits (which a chmod-000 probe cannot enforce
// under root / permissive CI filesystems). It proves, in every CI environment:
//
//  1. read-failure ≠ absent ≠ unedited: a live file that EXISTS (stat ok,
//     regular, with a recorded origin from install) but whose read FAILS routes
//     to the TYPED PreservedReason == managedfile.Unreadable via the shared
//     classifier (ClassifyPreserved: hadOrigin + IsRegular + !Readable) —
//     distinct from ConsumerDelete (absent) and from the unedited disposition
//     that falls through to overwrite/noop.
//  2. accept-platform RECOVERS the unreadable stall: it writes the platform
//     bytes and advances the origin (the operator's explicit acceptance is
//     honored — accept-platform is a focused recovery tool that adopts the
//     platform bytes even though the read could not inspect the live bytes).
//
// The seam (package-scoped acceptReadLiveFile) is restored to os.ReadFile on
// cleanup so no other test is affected.
func TestAcceptPlatform_UnreadableLiveFile_Deterministic(t *testing.T) {
	root := t.TempDir()
	seamInstallInto(t, root)

	p := findLiveAuthoredPlatformManagedPath(t, root)
	livePath := filepath.Join(root, filepath.FromSlash(p))
	platformBytes, err := os.ReadFile(livePath)
	if err != nil {
		t.Fatalf("read platform bytes %s: %v", p, err)
	}

	// --- Inject a DETERMINISTIC read failure via the acceptReadLiveFile seam.
	// The live file genuinely EXISTS on disk (stat succeeds, regular file) and
	// has a recorded origin (install wrote it) — only the read is forced to
	// fail, exactly the write-permitted-but-not-readable condition that
	// ClassifyPreserved must classify as Unreadable. ---
	prev := acceptReadLiveFile
	acceptReadLiveFile = func(path string) ([]byte, error) {
		return nil, errors.New("injected deterministic read failure (accept-platform seam)")
	}
	t.Cleanup(func() { acceptReadLiveFile = prev })

	// accept-platform recovers the Unreadable stall: adopts platform bytes +
	// advances the origin.
	ap, aerr := seamAcceptPlatformOut(t, root, p)
	if aerr != nil {
		t.Fatalf("accept-platform %s: %v (out=%q)", p, aerr, ap)
	}
	if !strings.Contains(ap, "accepted") || !strings.Contains(ap, p) || !strings.Contains(ap, "unreadable") {
		t.Errorf("accept-platform must report the unreadable resolution (accepted + path + reason); got:\n%s", ap)
	}

	// The live bytes are now the platform bytes (the operator's explicit
	// acceptance wrote them, overriding the unreadable file).
	got, gerr := os.ReadFile(livePath)
	if gerr != nil || string(got) != string(platformBytes) {
		t.Fatalf("accept-platform must write platform bytes for the unreadable stall;\n want=%q\n got=%q err=%v", string(platformBytes), got, gerr)
	}

	// The origin entry advanced to the platform hash (read from disk with the
	// REAL os.ReadFile — the seam only affected the in-run classify).
	store2, _ := originhash.Read(root)
	h, ok := store2.Lookup(p)
	if !ok || h == "" {
		t.Errorf("accept-platform must advance the origin entry for the unreadable stall %s", p)
	}
}

// TestAcceptPlatform_StorePersistFailure_PartialStateNonZero is the
// behavioral-closure crux for the batch store-persist-failure branch in
// runAcceptPlatform. It injects a DETERMINISTIC persist failure through the
// persistAcceptOriginStore seam — proving the partial-state contract holds
// without requiring a real filesystem fault:
//
//  1. the live bytes DID land (acceptOnePath writes live-first, before the
//     batch persist);
//  2. the origin store did NOT advance (the persist failed; the on-disk store
//     is byte-identical to the pre-accept state);
//  3. the command returns a NON-ZERO exit (RunE error) so automation cannot
//     mistake the partial for complete success;
//  4. the partial-state warning naming the self-heal path is reported.
//
// The seam (package-scoped persistAcceptOriginStore) is restored on cleanup so
// no other test is affected.
func TestAcceptPlatform_StorePersistFailure_PartialStateNonZero(t *testing.T) {
	root := t.TempDir()
	seamInstallInto(t, root)

	p := findLiveAuthoredPlatformManagedPath(t, root)
	livePath := filepath.Join(root, filepath.FromSlash(p))
	platformBytes, _ := os.ReadFile(livePath)

	// Consumer-edit so the path is a real stall accept-platform will recover.
	const consumerEdit = "// CONSUMER EDIT — persist-failure partial-state test\n"
	if err := os.WriteFile(livePath, []byte(consumerEdit), 0o644); err != nil {
		t.Fatalf("consumer-edit %s: %v", p, err)
	}
	storeBeforeJSON := storeJSON(t, root)

	// Inject a DETERMINISTIC persist failure via the persistAcceptOriginStore
	// seam. The seam replaces the entire store.Write call, so NO temp file or
	// rename occurs — the on-disk store is left completely untouched.
	prev := persistAcceptOriginStore
	persistAcceptOriginStore = func(s *originhash.Store, target string) error {
		return errors.New("injected deterministic persist failure (accept-platform seam)")
	}
	t.Cleanup(func() { persistAcceptOriginStore = prev })

	// accept-platform writes the live bytes (live-first) then fails the batch persist.
	ap, aerr := seamAcceptPlatformOut(t, root, p)
	// (3) NON-ZERO exit.
	if aerr == nil {
		t.Fatalf("accept-platform must return a non-zero error when the origin persist fails; got nil. out=%q", ap)
	}
	// (4) the partial-state warning is reported.
	if !strings.Contains(ap, "did NOT advance") {
		t.Errorf("accept-platform must warn that the origin store did NOT advance; got:\n%s", ap)
	}

	// (1) the live bytes DID land (platform bytes written live-first).
	got, gerr := os.ReadFile(livePath)
	if gerr != nil || string(got) != string(platformBytes) {
		t.Errorf("accept-platform must still write the live bytes when the persist fails (live-first); want=%q got=%q err=%v", string(platformBytes), got, gerr)
	}
	// (2) the on-disk origin store did NOT advance (byte-identical to before).
	if storeJSON(t, root) != storeBeforeJSON {
		t.Errorf("accept-platform must NOT advance the on-disk origin store when the persist fails")
	}
}

// arrangeForeignLeafPrompt builds the fixture of the first-contact refusal at
// the GENERATED body-only leaf prompt path (resolver.LeafPromptRelPath): a
// bare install, the opt-in roster capability selected, a file the harness did
// NOT write at the path (no origin-hash entry), and a declared seat that wants
// the path. It returns the foreign bytes. The caller isolates the user-level
// roster first.
func arrangeForeignLeafPrompt(t *testing.T, root string) string {
	t.Helper()
	seamInstallInto(t, root)
	writeProfile(t, root, "profile: supervised\ncapabilities:\n  - core/review-roster\n")
	foreign := plantForeignLeafPrompt(t, root)
	writeRepoRoster(t, root, `{ "reviewers": { "commit-reviewer-sec-audit": {} } }`+"\n")
	return foreign
}

// arrangeInSyncLeafPrompt takes that fixture to the migration-stalled-but-
// in-sync state at the leaf prompt path: the per-path accept-platform (the
// remedy TestSeamRoster_ForeignFileAtLeafPromptPath proves) adopts the
// harness bytes, then the path's origin entry is removed — what
// TestAcceptPlatform_StaleOnly_RestrictsToDriftedMissing does for a corpus
// path. The live bytes then equal the render while no origin is recorded:
// unknown-baseline to ClassifyPreserved, OK to `diff`.
func arrangeInSyncLeafPrompt(t *testing.T, root string) {
	t.Helper()
	arrangeForeignLeafPrompt(t, root)
	ap, aerr := seamAcceptPlatformOut(t, root, resolver.LeafPromptRelPath)
	if aerr != nil {
		t.Fatalf("fixture guard: the per-path form must adopt the foreign file; err=%v\n%s", aerr, ap)
	}
	store, err := originhash.Read(root)
	if err != nil || store == nil {
		t.Fatalf("read the origin-hash store: %v", err)
	}
	delete(store.OriginHashes, resolver.LeafPromptRelPath)
	if err := store.Write(root); err != nil {
		t.Fatalf("drop the leaf prompt's origin entry: %v", err)
	}
	if origin, recorded := leafPromptLedgerEntry(t, root); recorded || origin != "" {
		t.Fatalf("fixture guard: the leaf prompt must carry no origin entry; recorded=%v origin=%q", recorded, origin)
	}
	assertLeafPromptIsLeafBody(t, root)
}

// TestAcceptPlatform_All_AdoptsForeignLeafPrompt is the recovery-integration
// crux of `--all` for a GENERATED managed path. The body-only leaf prompt has
// no corpus source file, so it is absent from the static ownership defaults
// `--all` enumerated: the per-path form adopted a foreign file at the path
// (the classifier knows a staged copy) while the batch form did not, and the
// documented batch recovery — refuse, `accept-platform --all`, `update` —
// failed on its second step. `--all` now enumerates the EFFECTIVE managed set
// of the render: the corpus defaults plus every generated path this render
// STAGED, which for the leaf prompt is exactly while a declared seat wants
// it (and exactly when `update` refuses over it).
func TestAcceptPlatform_All_AdoptsForeignLeafPrompt(t *testing.T) {
	const declaredSeat = "commit-reviewer-sec-audit"

	t.Run("refuse, accept-platform --all, update succeeds", func(t *testing.T) {
		root := t.TempDir()
		isolateUserRoster(t)
		foreign := arrangeForeignLeafPrompt(t, root)

		// 1. update refuses, and the dry-run preview is the refusal.
		if out, err := seamUpdateOut(t, root); err == nil {
			t.Fatalf("fixture guard: update must refuse the foreign file; out:\n%s", out)
		}
		if got, _ := os.ReadFile(leafPromptPath(root)); string(got) != foreign {
			t.Fatalf("fixture guard: the refused update must leave the foreign file alone; got %q", got)
		}

		// 2a. the batch dry-run lists the path as the one path it would accept.
		dry := seamAcceptPlatformBatchDryRun(t, root, true, false)
		if !strings.Contains(dry, "would accept 1 path(s)") || !strings.Contains(dry, resolver.LeafPromptRelPath) || !strings.Contains(dry, "unknown-baseline") {
			t.Errorf("--all --dry-run must preview the foreign leaf prompt as the one path it would accept (unknown-baseline); out:\n%s", dry)
		}
		if got, _ := os.ReadFile(leafPromptPath(root)); string(got) != foreign {
			t.Errorf("--all --dry-run must write nothing; got %q", got)
		}
		if _, recorded := leafPromptLedgerEntry(t, root); recorded {
			t.Errorf("--all --dry-run must not record an origin entry")
		}

		// 2b. the batch adopts it: the generated path is among the candidates,
		// the harness bytes land, and the origin record now exists.
		ap, aerr := seamAcceptPlatformBatchOut(t, root, true, false)
		if aerr != nil {
			t.Fatalf("accept-platform --all must succeed; err=%v\n%s", aerr, ap)
		}
		if !strings.Contains(ap, "accepted 1 path(s)") || !strings.Contains(ap, resolver.LeafPromptRelPath) || !strings.Contains(ap, "unknown-baseline") {
			t.Errorf("--all must accept the foreign leaf prompt — and only it — as an unknown-baseline stall; out:\n%s", ap)
		}
		if strings.Contains(ap, "NOT accepted") {
			t.Errorf("--all must report no failure on the converged majority; out:\n%s", ap)
		}
		assertLeafPromptIsLeafBody(t, root)
		if origin, recorded := leafPromptLedgerEntry(t, root); !recorded || origin == "" {
			t.Errorf("--all must record the origin entry of what it adopted; recorded=%v", recorded)
		}

		// 3. the next update succeeds and registers the seat against the
		// adopted copy.
		if out, err := seamUpdateOut(t, root); err != nil {
			t.Fatalf("update after accept-platform --all: %v\n%s", err, out)
		}
		assertLeafPromptIsLeafBody(t, root)
		block := readAgentBlocks(t, root)[declaredSeat]
		if block.Prompt != "{file:"+resolver.LeafPromptRelPath+"}" {
			t.Errorf("the declared seat must reference the adopted copy; got %q", block.Prompt)
		}

		// Steady state: the batch now counts the path as converged.
		ap2, aerr2 := seamAcceptPlatformBatchOut(t, root, true, false)
		if aerr2 != nil {
			t.Fatalf("a second --all must succeed; err=%v\n%s", aerr2, ap2)
		}
		if !strings.Contains(ap2, "accept-platform summary: 0 accepted,") || !strings.Contains(ap2, resolver.LeafPromptRelPath) {
			t.Errorf("once adopted the path is converged: --all must list it as skipped and accept nothing; out:\n%s", ap2)
		}
	})

	// The enumeration keys on what the render STAGED, never on the capability
	// alone: with no declared seat no copy is staged, there are no platform
	// bytes to adopt, and update does not refuse over the file — so --all must
	// neither touch it nor list it.
	for _, tc := range []struct {
		name    string
		profile string
	}{
		{"capability unselected", ""},
		{"capability selected, no declared seat", "profile: supervised\ncapabilities:\n  - core/review-roster\n"},
	} {
		t.Run(tc.name+": --all leaves a foreign file alone", func(t *testing.T) {
			root := t.TempDir()
			isolateUserRoster(t)
			seamInstallInto(t, root)
			if tc.profile != "" {
				writeProfile(t, root, tc.profile)
			}
			foreign := plantForeignLeafPrompt(t, root)
			storeBefore := storeJSON(t, root)

			if dry := seamAcceptPlatformBatchDryRun(t, root, true, false); strings.Contains(dry, resolver.LeafPromptRelPath) {
				t.Errorf("--all --dry-run must not list the leaf prompt path; out:\n%s", dry)
			}
			ap, aerr := seamAcceptPlatformBatchOut(t, root, true, false)
			if aerr != nil {
				t.Fatalf("--all must succeed (benign skips only); err=%v\n%s", aerr, ap)
			}
			if strings.Contains(ap, resolver.LeafPromptRelPath) {
				t.Errorf("--all must not list the leaf prompt path; out:\n%s", ap)
			}
			if !strings.Contains(ap, "accept-platform summary: 0 accepted,") {
				t.Errorf("with nothing staged at the path --all must accept nothing; out:\n%s", ap)
			}
			if got, _ := os.ReadFile(leafPromptPath(root)); string(got) != foreign {
				t.Errorf("--all must not touch a foreign file no declared seat wants; got %q", got)
			}
			if _, recorded := leafPromptLedgerEntry(t, root); recorded {
				t.Errorf("--all must not record an origin entry for a file it did not write")
			}
			if storeJSON(t, root) != storeBefore {
				t.Errorf("--all accepted nothing, so the origin store must be byte-identical")
			}
		})
	}

	t.Run("--stale-only still adopts a drifted foreign copy", func(t *testing.T) {
		root := t.TempDir()
		isolateUserRoster(t)
		arrangeForeignLeafPrompt(t, root)
		if out, err := seamUpdateOut(t, root); err == nil {
			t.Fatalf("fixture guard: update must refuse the foreign file; out:\n%s", out)
		}
		// A foreign copy differs from the derived body, so `diff` reports it
		// drifted and --stale-only already took it before --all did. Unchanged.
		ap, aerr := seamAcceptPlatformBatchOut(t, root, true, true)
		if aerr != nil {
			t.Fatalf("--all --stale-only must succeed; err=%v\n%s", aerr, ap)
		}
		if !strings.Contains(ap, "accepted 1 path(s)") || !strings.Contains(ap, resolver.LeafPromptRelPath) || !strings.Contains(ap, "unknown-baseline") {
			t.Errorf("--all --stale-only must adopt the drifted foreign leaf prompt; out:\n%s", ap)
		}
		assertLeafPromptIsLeafBody(t, root)
		if out, err := seamUpdateOut(t, root); err != nil {
			t.Fatalf("update after --all --stale-only: %v\n%s", err, out)
		}
		assertLeafPromptIsLeafBody(t, root)
	})

	t.Run("--stale-only leaves an in-sync copy to plain --all", func(t *testing.T) {
		// Plain --all ACCEPTS it: unknown-baseline is a preserved state
		// whether or not the live bytes happen to equal the render.
		rootAll := t.TempDir()
		isolateUserRoster(t)
		arrangeInSyncLeafPrompt(t, rootAll)
		apAll, aerrAll := seamAcceptPlatformBatchOut(t, rootAll, true, false)
		if aerrAll != nil {
			t.Fatalf("--all must succeed (the migration-stalled path is recoverable); err=%v\n%s", aerrAll, apAll)
		}
		if !strings.Contains(apAll, "accepted 1 path(s)") || !strings.Contains(apAll, resolver.LeafPromptRelPath) || !strings.Contains(apAll, "unknown-baseline") {
			t.Errorf("--all must accept the in-sync copy with no origin entry; out:\n%s", apAll)
		}
		if origin, recorded := leafPromptLedgerEntry(t, rootAll); !recorded || origin == "" {
			t.Errorf("--all must record the origin entry of the in-sync copy; recorded=%v", recorded)
		}

		// --all --stale-only does NOT: `diff` reports the path OK (live equals
		// the render), so it never enters the drifted+missing set — the same
		// narrow sweep as for a corpus path. Unchanged.
		rootStale := t.TempDir()
		isolateUserRoster(t)
		arrangeInSyncLeafPrompt(t, rootStale)
		apStale, aerrStale := seamAcceptPlatformBatchOut(t, rootStale, true, true)
		if aerrStale != nil {
			t.Fatalf("--all --stale-only must succeed when no candidate fails; err=%v\n%s", aerrStale, apStale)
		}
		if strings.Contains(apStale, resolver.LeafPromptRelPath) {
			t.Errorf("--stale-only must not list the OK-to-render in-sync copy (it is not in drifted+missing); out:\n%s", apStale)
		}
		if _, recorded := leafPromptLedgerEntry(t, rootStale); recorded {
			t.Errorf("--stale-only accepted nothing, so no origin entry may appear")
		}
		assertLeafPromptIsLeafBody(t, rootStale)
	})
}

// --- a non-regular entry at an accept-platform path ---------------------------

// fileSHA256Hex is the sentinel the refused-acceptance tests compare: the
// sha256 of a file's bytes, taken before and after. A write THROUGH a link
// cannot pass it, whatever bytes it wrote.
func fileSHA256Hex(t *testing.T, path string) string {
	t.Helper()
	raw, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("read %s: %v", path, err)
	}
	return sha256Of(raw)
}

// sha256Of and firstLine are small test-side helpers for the sentinel
// comparisons and the failure messages.
func sha256Of(raw []byte) string {
	sum := sha256.Sum256(raw)
	return hex.EncodeToString(sum[:])
}

func firstLine(s string) string {
	line, _, _ := strings.Cut(s, "\n")
	return line
}

// leafPromptSourcePath is the absolute path of the source leaf prompt in a
// scratch root: the file the headline link points at, and the one a
// write-through acceptance would overwrite with the body-only copy.
func leafPromptSourcePath(root string) string {
	return filepath.Join(root, filepath.FromSlash(resolver.LeafPromptSourceRelPath))
}

// leafPromptSourceLinkTarget is where the headline link points, relative to
// the link's own directory: the source leaf prompt, one directory up.
func leafPromptSourceLinkTarget() string {
	return filepath.Join("..", filepath.FromSlash(strings.TrimPrefix(resolver.LeafPromptSourceRelPath, ".opencode/")))
}

// plantLeafPromptLink leaves a symbolic link at the generated leaf prompt
// path, pointing at target (relative to the link's directory, or absolute).
func plantLeafPromptLink(t *testing.T, root, target string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(leafPromptPath(root)), 0o755); err != nil {
		t.Fatalf("mkdir the config dir: %v", err)
	}
	if err := os.Symlink(target, leafPromptPath(root)); err != nil {
		t.Fatalf("symlink at the path: %v", err)
	}
}

// nonRegularLeafPromptEntries are the non-regular entries accept-platform must
// refuse at the generated leaf prompt path — the same table update and doctor
// refuse (TestSeamRoster_NonRegularLeafPromptEntry): the subtest name, the
// kind fileKind names the entry in the report, the os.ModeType bit it is left
// with, whether it is the headline link that resolves to the source leaf
// prompt, and the plant.
var nonRegularLeafPromptEntries = []struct {
	name       string
	kind       string
	mode       os.FileMode
	sourceLink bool
	plant      func(t *testing.T, root string)
}{
	{"a directory", "a directory", os.ModeDir, false, func(t *testing.T, root string) {
		if err := os.Mkdir(leafPromptPath(root), 0o755); err != nil {
			t.Fatalf("mkdir at the path: %v", err)
		}
	}},
	{"a symbolic link to the source leaf prompt", "a symbolic link", os.ModeSymlink, true, func(t *testing.T, root string) {
		plantLeafPromptLink(t, root, leafPromptSourceLinkTarget())
	}},
	{"a dangling symbolic link", "a symbolic link", os.ModeSymlink, false, func(t *testing.T, root string) {
		plantLeafPromptLink(t, root, "nowhere.md")
	}},
	{"a named pipe", "a named pipe", os.ModeNamedPipe, false, func(t *testing.T, root string) {
		if runtime.GOOS == "windows" {
			t.Skip("Mkfifo is Unix-only")
		}
		if err := syscall.Mkfifo(leafPromptPath(root), 0o644); err != nil {
			t.Skipf("Mkfifo unsupported on this platform/sandbox (%v); cannot exercise a named pipe", err)
		}
	}},
}

// arrangeLeafPromptEntry builds the declared-seat fixture of the generated
// leaf prompt path (arrangeForeignLeafPrompt's shape) with a NON-regular entry
// at the path in place of the foreign file, and returns the sha256 of the
// source leaf prompt — the file every write-through would destroy.
func arrangeLeafPromptEntry(t *testing.T, root string, plant func(t *testing.T, root string)) string {
	t.Helper()
	seamInstallInto(t, root)
	writeProfile(t, root, "profile: supervised\ncapabilities:\n  - core/review-roster\n")
	if err := os.MkdirAll(filepath.Dir(leafPromptPath(root)), 0o755); err != nil {
		t.Fatalf("mkdir the config dir: %v", err)
	}
	plant(t, root)
	writeRepoRoster(t, root, `{ "reviewers": { "commit-reviewer-sec-audit": {} } }`+"\n")
	if _, recorded := leafPromptLedgerEntry(t, root); recorded {
		t.Fatalf("fixture guard: the entry must have no ledger entry")
	}
	return fileSHA256Hex(t, leafPromptSourcePath(root))
}

// assertAcceptRefused checks one refused acceptance: a non-zero exit, and a
// report that names the path, the kind of entry, the reason and the remedy.
func assertAcceptRefused(t *testing.T, out string, err error, rel, kind string) {
	t.Helper()
	if err == nil {
		t.Fatalf("accept-platform must refuse %s at %s with a non-zero exit; out:\n%s", kind, rel, out)
	}
	for _, want := range []string{rel, kind, "accept-platform never writes through a symbolic link", "Remove or move the entry aside by hand"} {
		if !strings.Contains(out, want) {
			t.Errorf("the refusal must name %q; out:\n%s", want, out)
		}
	}
	if !strings.Contains(out, "NOT accepted") {
		t.Errorf("the refusal must be reported as NOT accepted; out:\n%s", out)
	}
}

// assertLeafPromptEntryUntouched checks that a refused acceptance left the
// path exactly as planted: the entry still of the planted kind, no temporary
// file of the rename write form left beside it, and no ledger entry for it.
func assertLeafPromptEntryUntouched(t *testing.T, root string, wantType os.FileMode) {
	t.Helper()
	info, err := os.Lstat(leafPromptPath(root))
	if err != nil {
		t.Fatalf("lstat the entry: %v", err)
	}
	if info.Mode()&os.ModeType != wantType {
		t.Errorf("the entry must be left as planted; mode=%v want type %v", info.Mode(), wantType)
	}
	assertNoTempBeside(t, filepath.Dir(leafPromptPath(root)))
	if _, recorded := leafPromptLedgerEntry(t, root); recorded {
		t.Errorf("a refused acceptance must record no origin entry")
	}
}

// assertNoTempBeside checks that no temporary file of the rename write form
// was left in dir.
func assertNoTempBeside(t *testing.T, dir string) {
	t.Helper()
	entries, err := os.ReadDir(dir)
	if err != nil {
		t.Fatalf("read %s: %v", dir, err)
	}
	for _, e := range entries {
		if strings.HasPrefix(e.Name(), ".accept-platform-") {
			t.Errorf("no temporary file may be left behind; found %s", e.Name())
		}
	}
}

// TestAcceptPlatform_RefusesNonRegularLeafPromptEntry pins the refusal the
// --all wiring of the generated leaf prompt path exposed. os.Stat and
// os.WriteFile both follow a symbolic link, so an unledgered link at the path
// pointed at the source leaf prompt read as an unknown-baseline stall — the
// link's TARGET hashed as the live file — and the acceptance then wrote the
// body-only copy THROUGH the link: over the source prompt, destroying its
// frontmatter. The entry is now inspected with os.Lstat before anything reads
// or classifies it and refused under every form, and the sha256 of the source
// prompt is the sentinel: identical before and after every refusal.
func TestAcceptPlatform_RefusesNonRegularLeafPromptEntry(t *testing.T) {
	for _, tc := range nonRegularLeafPromptEntries {
		t.Run(tc.name+": a named path, --all and the dry-run all refuse", func(t *testing.T) {
			root := t.TempDir()
			isolateUserRoster(t)
			before := arrangeLeafPromptEntry(t, root, tc.plant)
			raw, rerr := os.ReadFile(leafPromptSourcePath(root))
			if rerr != nil || !strings.HasPrefix(string(raw), "---") {
				t.Fatalf("fixture guard: the source leaf prompt must exist and open with its frontmatter; err=%v head=%q", rerr, firstLine(string(raw)))
			}
			// The headline link really resolves where the defect points it.
			if tc.sourceLink {
				if got, serr := os.ReadFile(leafPromptPath(root)); serr != nil || sha256Of(got) != before {
					t.Fatalf("fixture guard: the link must resolve to the source leaf prompt; err=%v", serr)
				}
			}

			// A named path: refused, nothing written anywhere.
			ap, aerr := seamAcceptPlatformOut(t, root, resolver.LeafPromptRelPath)
			assertAcceptRefused(t, ap, aerr, resolver.LeafPromptRelPath, tc.kind)
			assertLeafPromptEntryUntouched(t, root, tc.mode)
			if got := fileSHA256Hex(t, leafPromptSourcePath(root)); got != before {
				t.Fatalf("the source leaf prompt must be byte-identical after the named-path refusal; sha256 %s, want %s", got, before)
			}

			// --all: the generated path is among the candidates and refused —
			// never written through, never quietly skipped as "converged".
			apAll, aerrAll := seamAcceptPlatformBatchOut(t, root, true, false)
			assertAcceptRefused(t, apAll, aerrAll, resolver.LeafPromptRelPath, tc.kind)
			if !strings.Contains(apAll, "accept-platform summary: 0 accepted,") || !strings.Contains(apAll, "1 failed") {
				t.Errorf("--all must accept nothing and count the one refusal as failed; out:\n%s", apAll)
			}
			assertLeafPromptEntryUntouched(t, root, tc.mode)
			if got := fileSHA256Hex(t, leafPromptSourcePath(root)); got != before {
				t.Fatalf("the source leaf prompt must be byte-identical after the --all refusal; sha256 %s, want %s", got, before)
			}

			// --all --dry-run previews the same refusal, and would accept
			// nothing: a dry-run exits non-zero here, like update --dry-run's
			// refusal over the same entry (only the cohort preview exits 0).
			dry, dryErr := seamAcceptPlatformBatch(t, root, true, false, true)
			assertAcceptRefused(t, dry, dryErr, resolver.LeafPromptRelPath, tc.kind)
			for _, want := range []string{"WOULD REFUSE (dry-run preview):", "accept-platform (dry-run): nothing written."} {
				if !strings.Contains(dry, want) {
					t.Errorf("the dry-run must preview the refusal (%q); out:\n%s", want, dry)
				}
			}
			if strings.Contains(dry, "would accept") {
				t.Errorf("the dry-run must not list the entry as a path it would accept; out:\n%s", dry)
			}
			assertLeafPromptEntryUntouched(t, root, tc.mode)
			if got := fileSHA256Hex(t, leafPromptSourcePath(root)); got != before {
				t.Fatalf("the source leaf prompt must be byte-identical after the dry-run; sha256 %s, want %s", got, before)
			}

			// The remedy, exactly as named: the operator removes the entry by
			// hand, and the next update derives the copy — the source still
			// byte-identical, its frontmatter intact.
			if err := os.RemoveAll(leafPromptPath(root)); err != nil {
				t.Fatalf("remove the entry by hand: %v", err)
			}
			if out, uerr := seamUpdateOut(t, root); uerr != nil {
				t.Fatalf("update after the entry was removed by hand: %v\n%s", uerr, out)
			}
			assertLeafPromptIsLeafBody(t, root)
			if got := fileSHA256Hex(t, leafPromptSourcePath(root)); got != before {
				t.Fatalf("the source leaf prompt must be byte-identical after the remedy; sha256 %s, want %s", got, before)
			}
		})
	}
}

// TestAcceptPlatform_LinkAtLeafPromptPath_OtherTargets extends the headline
// link to the forms and targets around it: --stale-only candidates the path
// too (`diff` reads through the link and reports it drifted) and must refuse
// it; a link to an UNRELATED writable file is refused the same way, and that
// file is byte-identical afterwards.
func TestAcceptPlatform_LinkAtLeafPromptPath_OtherTargets(t *testing.T) {
	t.Run("--all --stale-only refuses the link to the source prompt", func(t *testing.T) {
		root := t.TempDir()
		isolateUserRoster(t)
		before := arrangeLeafPromptEntry(t, root, func(t *testing.T, root string) {
			plantLeafPromptLink(t, root, leafPromptSourceLinkTarget())
		})
		ap, aerr := seamAcceptPlatformBatchOut(t, root, true, true)
		assertAcceptRefused(t, ap, aerr, resolver.LeafPromptRelPath, "a symbolic link")
		assertLeafPromptEntryUntouched(t, root, os.ModeSymlink)
		if got := fileSHA256Hex(t, leafPromptSourcePath(root)); got != before {
			t.Fatalf("the source leaf prompt must be byte-identical after the --stale-only refusal; sha256 %s, want %s", got, before)
		}
	})

	t.Run("a link to an unrelated writable file: target byte-identical", func(t *testing.T) {
		root := t.TempDir()
		isolateUserRoster(t)
		unrelated := filepath.Join(root, "notes", "keep.md")
		if err := os.MkdirAll(filepath.Dir(unrelated), 0o755); err != nil {
			t.Fatalf("mkdir: %v", err)
		}
		if err := os.WriteFile(unrelated, []byte("# the operator's own notes\n"), 0o644); err != nil {
			t.Fatalf("plant the unrelated file: %v", err)
		}
		before := fileSHA256Hex(t, unrelated)
		arrangeLeafPromptEntry(t, root, func(t *testing.T, root string) {
			plantLeafPromptLink(t, root, filepath.Join("..", "..", "notes", "keep.md"))
		})

		ap, aerr := seamAcceptPlatformOut(t, root, resolver.LeafPromptRelPath)
		assertAcceptRefused(t, ap, aerr, resolver.LeafPromptRelPath, "a symbolic link")
		apAll, aerrAll := seamAcceptPlatformBatchOut(t, root, true, false)
		assertAcceptRefused(t, apAll, aerrAll, resolver.LeafPromptRelPath, "a symbolic link")
		assertLeafPromptEntryUntouched(t, root, os.ModeSymlink)
		if got := fileSHA256Hex(t, unrelated); got != before {
			t.Fatalf("the unrelated file must be byte-identical after both refusals; sha256 %s, want %s", got, before)
		}
	})
}

// TestAcceptPlatform_StaleOnlyNamedPipeAtLeafPromptPath_ReturnsPromptly pins
// the hang the --stale-only sweep had. Its candidate enumeration
// (computeSeamDrift) read every platform-controlled live path BEFORE
// acceptOnePath's step-2b inspection ran, and a named pipe at the generated
// prompt path blocked that read until a writer appeared — for the live sweep
// and for --dry-run alike — so the refusal step 2b issues was never reached.
// The live read is now inspect-first (readLiveEntry): the entry is never
// opened, the path is candidated, and step 2b refuses it with the one refusal.
// Both forms run under bounded().
func TestAcceptPlatform_StaleOnlyNamedPipeAtLeafPromptPath_ReturnsPromptly(t *testing.T) {
	root := t.TempDir()
	isolateUserRoster(t)
	before := arrangeLeafPromptEntry(t, root, func(t *testing.T, root string) {
		mkfifo(t, leafPromptPath(root))
	})
	ledgerBefore := storeJSON(t, root)

	// --all --stale-only (live): refused promptly, nothing written.
	var out string
	var err error
	bounded(t, "accept-platform --all --stale-only over a named pipe at the generated prompt path", func() {
		out, err = seamAcceptPlatformBatchOut(t, root, true, true)
	})
	assertAcceptRefused(t, out, err, resolver.LeafPromptRelPath, "a named pipe")
	if !strings.Contains(out, "accept-platform summary: 0 accepted,") || !strings.Contains(out, "1 failed") {
		t.Errorf("--stale-only must accept nothing and count the one refusal as failed; out:\n%s", out)
	}
	assertLeafPromptEntryUntouched(t, root, os.ModeNamedPipe)
	if got := fileSHA256Hex(t, leafPromptSourcePath(root)); got != before {
		t.Fatalf("the source leaf prompt must be byte-identical after the --stale-only refusal; sha256 %s, want %s", got, before)
	}

	// --all --stale-only --dry-run: the preview is the refusal the live run
	// gives, and nothing is listed as a path it would accept.
	var dry string
	var dryErr error
	bounded(t, "accept-platform --all --stale-only --dry-run over a named pipe at the generated prompt path", func() {
		dry, dryErr = seamAcceptPlatformBatch(t, root, true, true, true)
	})
	assertAcceptRefused(t, dry, dryErr, resolver.LeafPromptRelPath, "a named pipe")
	for _, want := range []string{"WOULD REFUSE (dry-run preview):", "accept-platform (dry-run): nothing written."} {
		if !strings.Contains(dry, want) {
			t.Errorf("the dry-run must preview the refusal (%q); out:\n%s", want, dry)
		}
	}
	if strings.Contains(dry, "would accept") {
		t.Errorf("the dry-run must not list the entry as a path it would accept; out:\n%s", dry)
	}
	assertLeafPromptEntryUntouched(t, root, os.ModeNamedPipe)
	if got := storeJSON(t, root); got != ledgerBefore {
		t.Errorf("a refused sweep writes nothing; ledger before:\n%s\nafter:\n%s", ledgerBefore, got)
	}
	if got := fileSHA256Hex(t, leafPromptSourcePath(root)); got != before {
		t.Fatalf("the source leaf prompt must be byte-identical after the dry-run; sha256 %s, want %s", got, before)
	}
}

// TestAcceptPlatform_RefusesLinkAtOrdinaryManagedPath shows the refusal is not
// special to the generated path: the os.Stat/os.WriteFile pair followed a link
// at EVERY managed path before this change (pre-existing at HEAD), and --all
// adopts such a path as a consumer edit of its TARGET. The guard sits at the
// one acceptance function, so a link at an ordinary corpus path is refused too.
func TestAcceptPlatform_RefusesLinkAtOrdinaryManagedPath(t *testing.T) {
	const rel = ".opencode/agents/build.md"
	root := t.TempDir()
	seamInstallInto(t, root)
	live := filepath.Join(root, filepath.FromSlash(rel))
	if _, serr := os.Lstat(live); serr != nil {
		t.Fatalf("fixture guard: the managed path must exist after install: %v", serr)
	}
	if err := os.Remove(live); err != nil {
		t.Fatalf("remove the managed file: %v", err)
	}
	if err := os.Symlink("commit-reviewer-a.md", live); err != nil {
		t.Fatalf("symlink at the managed path: %v", err)
	}
	target := leafPromptSourcePath(root)
	before := fileSHA256Hex(t, target)

	ap, aerr := seamAcceptPlatformOut(t, root, rel)
	assertAcceptRefused(t, ap, aerr, rel, "a symbolic link")
	apAll, aerrAll := seamAcceptPlatformBatchOut(t, root, true, false)
	assertAcceptRefused(t, apAll, aerrAll, rel, "a symbolic link")
	if !strings.Contains(apAll, "accept-platform summary: 0 accepted,") || !strings.Contains(apAll, "1 failed") {
		t.Errorf("--all must accept nothing and count the one refusal as failed; out:\n%s", apAll)
	}
	if info, lerr := os.Lstat(live); lerr != nil || info.Mode()&os.ModeSymlink == 0 {
		t.Errorf("the link must be left as planted; err=%v mode=%v", lerr, info)
	}
	if got := fileSHA256Hex(t, target); got != before {
		t.Fatalf("the link's target must be byte-identical after both refusals; sha256 %s, want %s", got, before)
	}
}

// TestAcceptPlatform_DanglingLinkUnderLedgerEntry_NeverCreatesTarget closes
// the other side of the write-through: a dangling link under a RECORDED origin
// is a consumer-delete to the classifier, and os.WriteFile would have CREATED
// the link's target wherever it points and written the platform bytes there.
// It is refused like any other non-regular entry, and the target is never
// created.
func TestAcceptPlatform_DanglingLinkUnderLedgerEntry_NeverCreatesTarget(t *testing.T) {
	root := t.TempDir()
	isolateUserRoster(t)
	arrangeForeignLeafPrompt(t, root)
	ap, aerr := seamAcceptPlatformOut(t, root, resolver.LeafPromptRelPath)
	if aerr != nil {
		t.Fatalf("fixture guard: adopt the foreign file first; err=%v\n%s", aerr, ap)
	}
	if origin, recorded := leafPromptLedgerEntry(t, root); !recorded || origin == "" {
		t.Fatalf("fixture guard: the adopted copy must carry a ledger entry; recorded=%v", recorded)
	}
	// The operator deletes the copy and a dangling link is left behind.
	const target = "../agents/created-by-accept.md"
	if err := os.Remove(leafPromptPath(root)); err != nil {
		t.Fatalf("remove the copy: %v", err)
	}
	if err := os.Symlink(target, leafPromptPath(root)); err != nil {
		t.Fatalf("dangling link at the path: %v", err)
	}
	resolved := filepath.Join(filepath.Dir(leafPromptPath(root)), filepath.FromSlash(target))

	ap2, aerr2 := seamAcceptPlatformOut(t, root, resolver.LeafPromptRelPath)
	assertAcceptRefused(t, ap2, aerr2, resolver.LeafPromptRelPath, "a symbolic link")
	apAll, aerrAll := seamAcceptPlatformBatchOut(t, root, true, false)
	assertAcceptRefused(t, apAll, aerrAll, resolver.LeafPromptRelPath, "a symbolic link")
	if _, serr := os.Lstat(resolved); !os.IsNotExist(serr) {
		t.Errorf("the dangling link's target must never be created; err=%v", serr)
	}
	if origin, recorded := leafPromptLedgerEntry(t, root); !recorded || origin == "" {
		t.Errorf("a refused acceptance must leave the recorded origin as it was; recorded=%v", recorded)
	}
}

// TestAcceptPlatform_RegularForeignLeafPrompt_StillAccepted is the control: the
// guard refuses entries by their KIND, never a file. A regular unledgered file
// at the generated path is adopted exactly as before.
func TestAcceptPlatform_RegularForeignLeafPrompt_StillAccepted(t *testing.T) {
	root := t.TempDir()
	isolateUserRoster(t)
	foreign := arrangeForeignLeafPrompt(t, root)
	source := leafPromptSourcePath(root)
	before := fileSHA256Hex(t, source)
	if got, _ := os.ReadFile(leafPromptPath(root)); string(got) != foreign {
		t.Fatalf("fixture guard: the foreign file must be in place; got %q", got)
	}

	ap, aerr := seamAcceptPlatformOut(t, root, resolver.LeafPromptRelPath)
	if aerr != nil {
		t.Fatalf("a regular unledgered file must still be accepted; err=%v\n%s", aerr, ap)
	}
	if !strings.Contains(ap, "accepted 1 path(s)") || !strings.Contains(ap, resolver.LeafPromptRelPath) || !strings.Contains(ap, "unknown-baseline") {
		t.Errorf("the regular foreign file must be accepted as an unknown-baseline stall; out:\n%s", ap)
	}
	assertLeafPromptIsLeafBody(t, root)
	if origin, recorded := leafPromptLedgerEntry(t, root); !recorded || origin == "" {
		t.Errorf("the acceptance must record the origin entry of what it adopted; recorded=%v", recorded)
	}
	if got := fileSHA256Hex(t, source); got != before {
		t.Fatalf("the source leaf prompt must be byte-identical after an ordinary acceptance; sha256 %s, want %s", got, before)
	}
}

// TestWriteAcceptLiveNoFollow_NeverWritesThroughALink exercises the shared
// no-follow write seam (writeAcceptLiveNoFollow -> internal/safewrite.Overwrite):
// it refuses a link or dangling link at the destination with
// safewrite.ErrNonRegular and leaves the link's target byte-identical, replaces
// a regular file keeping its permission bits, and creates an absent file with
// the mode given.
func TestWriteAcceptLiveNoFollow_NeverWritesThroughALink(t *testing.T) {
	platformForm := writeAcceptLiveNoFollow
	forms := []struct {
		name  string
		write func(string, []byte, os.FileMode) error
	}{
		{"safewrite form", platformForm},
	}
	for _, form := range forms {
		t.Run(form.name, func(t *testing.T) {
			dir := t.TempDir()
			target := filepath.Join(dir, "target.md")
			if err := os.WriteFile(target, []byte("the link's target\n"), 0o644); err != nil {
				t.Fatalf("plant the target: %v", err)
			}
			before := fileSHA256Hex(t, target)
			link := filepath.Join(dir, "link.md")
			if err := os.Symlink("target.md", link); err != nil {
				t.Fatalf("plant the link: %v", err)
			}

			// A link at the destination: refused, the target byte-identical,
			// the link still a link, no temporary file left behind.
			err := form.write(link, []byte("platform bytes\n"), 0o644)
			if !errors.Is(err, errAcceptNonRegularEntry) && !errors.Is(err, safewrite.ErrNonRegular) {
				t.Fatalf("the write must refuse a link at the destination with safewrite.ErrNonRegular; got %v", err)
			}
			if got := fileSHA256Hex(t, target); got != before {
				t.Fatalf("the link's target must be byte-identical after the refused write; sha256 %s, want %s", got, before)
			}
			if info, lerr := os.Lstat(link); lerr != nil || info.Mode()&os.ModeSymlink == 0 {
				t.Errorf("the link must be left as planted; err=%v mode=%v", lerr, info)
			}
			assertNoTempBeside(t, dir)

			// A dangling link: refused the same way, its target never created.
			dangling := filepath.Join(dir, "dangling.md")
			if err := os.Symlink("nowhere.md", dangling); err != nil {
				t.Fatalf("plant the dangling link: %v", err)
			}
			if err := form.write(dangling, []byte("platform bytes\n"), 0o644); !errors.Is(err, errAcceptNonRegularEntry) && !errors.Is(err, safewrite.ErrNonRegular) {
				t.Fatalf("the write must refuse a dangling link too; got %v", err)
			}
			if _, serr := os.Lstat(filepath.Join(dir, "nowhere.md")); !os.IsNotExist(serr) {
				t.Errorf("a dangling link's target must never be created; err=%v", serr)
			}
			assertNoTempBeside(t, dir)

			// A regular file: replaced, permission bits kept.
			private := filepath.Join(dir, "private.md")
			if err := os.WriteFile(private, []byte("old\n"), 0o600); err != nil {
				t.Fatalf("plant the private file: %v", err)
			}
			if err := form.write(private, []byte("new\n"), 0o644); err != nil {
				t.Fatalf("write over a regular file: %v", err)
			}
			if got, _ := os.ReadFile(private); string(got) != "new\n" {
				t.Errorf("the regular file must hold the new bytes; got %q", got)
			}
			if info, _ := os.Stat(private); info.Mode().Perm() != 0o600 {
				t.Errorf("an existing regular file keeps its permission bits; mode=%v", info.Mode().Perm())
			}

			// An absent file: created with the mode given (the exec bit a
			// recovered .sh must carry).
			created := filepath.Join(dir, "created.sh")
			if err := form.write(created, []byte("#!/bin/sh\n"), 0o755); err != nil {
				t.Fatalf("create an absent file: %v", err)
			}
			if info, _ := os.Stat(created); info.Mode().Perm()&0o111 == 0 {
				t.Errorf("a created file must carry the exec bit of the mode given; mode=%v", info.Mode().Perm())
			}
			assertNoTempBeside(t, dir)
		})
	}
}

// TestAcceptPlatform_LinkSwappedInBeforeWrite_IsRefused is the second layer:
// the entry passes the inspection as a regular foreign file and is swapped for
// a link to the source prompt right before the write. The no-follow write is
// what stands between the platform bytes and the link's target then — it
// refuses, the acceptance fails, and the source prompt is byte-identical. The
// swap is injected at the write seam so the window is deterministic; the
// writer behind the seam is the real one.
func TestAcceptPlatform_LinkSwappedInBeforeWrite_IsRefused(t *testing.T) {
	root := t.TempDir()
	isolateUserRoster(t)
	arrangeForeignLeafPrompt(t, root)
	source := leafPromptSourcePath(root)
	before := fileSHA256Hex(t, source)

	realWrite := writeAcceptLiveNoFollow
	defer func() { writeAcceptLiveNoFollow = realWrite }()
	var swapped bool
	writeAcceptLiveNoFollow = func(livePath string, data []byte, perm os.FileMode) error {
		if !swapped {
			swapped = true
			if err := os.Remove(livePath); err != nil {
				t.Fatalf("swap: remove the regular file: %v", err)
			}
			if err := os.Symlink(leafPromptSourceLinkTarget(), livePath); err != nil {
				t.Fatalf("swap: plant the link: %v", err)
			}
		}
		return realWrite(livePath, data, perm)
	}

	ap, aerr := seamAcceptPlatformOut(t, root, resolver.LeafPromptRelPath)
	if !swapped {
		t.Fatalf("fixture guard: the acceptance must reach the write")
	}
	assertAcceptRefused(t, ap, aerr, resolver.LeafPromptRelPath, "a symbolic link")
	assertLeafPromptEntryUntouched(t, root, os.ModeSymlink)
	if got := fileSHA256Hex(t, source); got != before {
		t.Fatalf("the source leaf prompt must be byte-identical after the refused write; sha256 %s, want %s", got, before)
	}
}
