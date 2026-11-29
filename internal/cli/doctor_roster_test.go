package cli

// doctor_roster_test.go — the operator-truth fixtures of the review-roster
// diagnostics (Handoff H2, diagnostics slice).
//
// Each fixture is one of the states the mission names, driven through the
// REAL seam (install → profile → update → doctor) under t.TempDir() with the
// user-level config base pointed at a scratch XDG_CONFIG_HOME: nothing here
// reads or writes the operator's real ~/.config or this repository's
// .opencode/repo-configs/.
//
//   (a) compiled roster with the session-model fallback   → PASS, names the
//       seats that inherit the session model
//   (b) compiled roster without the fallback              → PASS, names the
//       refusal instead
//   (c) a stale compiled artifact after deselection        → WARN + the
//       managed-drift FAIL that already existed, now explained
//   (d) an unapplied declaration change                    → WARN "inputs
//       changed since the last apply" (real drift)
//   (e) an artifact compiled from a DIFFERENT user layer   → WARN
//       "operator-preference difference"; a repo-layer difference beside it
//       stays real drift
//   (f) never opted in                                     → no section at all
//
// plus the fix-pass regressions R1-R5 at the end of the file (a directory at
// the artifact path, a mixed user-model/tier difference, a leaf_roles-only
// edit, a stale artifact with a membership disagreement, an artifact outside
// the loader contract, and the tiers-only legacy override).
//
// Every doctor output is logged verbatim (t.Log) so a -v run carries the
// operator-facing text for the verification receipt.

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/vhqtvn/vh-agent-harness/internal/resolver"
)

// doctorRosterOut runs doctor over root and logs the roster-relevant sections.
func doctorRosterOut(t *testing.T, root string) string {
	t.Helper()
	out := seamDoctorOut(t, root)
	for _, name := range []string{"managed-drift", "config-refs", "review-roster"} {
		t.Logf("doctor[%s]:\n%s", name, doctorSection(out, name))
	}
	return out
}

func rosterSectionOf(t *testing.T, out string) string {
	t.Helper()
	sec := doctorSection(out, "review-roster")
	if sec == "" {
		t.Fatalf("doctor printed no review-roster section; output:\n%s", out)
	}
	return sec
}

func wantSubstrings(t *testing.T, what, got string, want []string) {
	t.Helper()
	for _, w := range want {
		if !strings.Contains(got, w) {
			t.Errorf("%s must contain %q;\n%s", what, w, got)
		}
	}
}

func bannedSubstrings(t *testing.T, what, got string, banned []string) {
	t.Helper()
	for _, b := range banned {
		if strings.Contains(got, b) {
			t.Errorf("%s must not contain %q;\n%s", what, b, got)
		}
	}
}

// rosterTierIs asserts the TIER of the section's result line (its second
// token), so a prose "FAILs on it" inside a WARN detail never reads as FAIL.
func rosterTierIs(t *testing.T, sec, want string) {
	t.Helper()
	fields := strings.Fields(strings.TrimSpace(sec))
	if len(fields) < 2 || fields[0] != "review-roster" || fields[1] != want {
		t.Errorf("review-roster result tier = %v, want %s;\n%s", fields[:min(2, len(fields))], want, sec)
	}
}

const fallbackCapLine = "  - core/review-session-model-fallback\n"

// convergeRoster runs one more update so the tree reflects the RECONCILED
// profile. The first update after a profile rewrite renders from the
// pre-reconciliation profile; the reconciler then unions the shipped default
// features into it, so opencode.jsonc lags one update on a NON-roster path
// (features.backlog's permission entry). That pre-existing convergence is not
// this slice's subject: the roster fixtures reach the steady state first, so
// every difference doctor then reports is attributable to the roster alone.
func convergeRoster(t *testing.T, root string) {
	t.Helper()
	for i := 0; i < 3; i++ {
		if out, err := seamUpdateOut(t, root); err != nil {
			t.Fatalf("converging update: %v\n%s", err, out)
		}
		if checkManagedDrift(root).tier == tierPass {
			return
		}
	}
	t.Fatalf("the tree did not converge after three updates; managed-drift:\n%s", checkManagedDrift(root).detail)
}

// (f) An install that never opted in prints exactly what it printed before:
// no review-roster section, no roster note on managed-drift, no artifact.
func TestDoctorRoster_NeverOptedInPrintsNoSection(t *testing.T) {
	root := t.TempDir()
	isolateUserRoster(t)
	seamInstallInto(t, root)
	out := doctorRosterOut(t, root)

	if strings.Contains(out, "\n  review-roster:") {
		t.Errorf("a never-opted-in install must print no review-roster section; output:\n%s", out)
	}
	if strings.Contains(out, "— review roster:") {
		t.Errorf("a never-opted-in install must carry no roster provenance note on managed-drift; output:\n%s", out)
	}
	if rosterArtifactExists(root) {
		t.Errorf("a never-opted-in install must have no artifact")
	}
	if sec := doctorSection(out, "managed-drift"); !strings.Contains(sec, "PASS") || !strings.Contains(sec, "in sync") {
		t.Errorf("managed-drift must stay PASS in sync; section:\n%s", sec)
	}
}

// (a) A compiled roster with the session-model fallback: PASS, and the view
// names every seat that will inherit the session model (Decision 7.5), the
// per-key source of each value, and the running process as unknown.
func TestDoctorRoster_CompiledWithFallbackNamesInheritingSeats(t *testing.T) {
	root := t.TempDir()
	isolateUserRoster(t)
	adoptRoster(t, root, fallbackCapLine, "")
	convergeRoster(t, root)
	out := doctorRosterOut(t, root)
	sec := rosterSectionOf(t, out)

	wantSubstrings(t, "review-roster", sec, []string{
		"compiled roster applied = desired (4 active of 5 registered seat(s); mode inherit; session-model fallback selected)",
		"applied: .opencode/config/effective-review-roster.json — 4 active of 5 registered seat(s)",
		"mode: inherit | session-model fallback: selected (an unresolved seat inherits the calling session's model)",
		"layers: user " + userRosterDisplay + " (absent); repo .opencode/repo-configs/review-roster.json (absent); shipped base .opencode/config/review-tiers.json",
		"tiers: free(active: commit-reviewer-a commit-reviewer-b commit-reviewer-c commit-reviewer-d)",
		"commit-reviewer-a: active[shipped] tier free role r2_contract_data[shipped] lens contract_data[shipped] order 10[shipped] model: inherits the session model (unresolved [unresolved])",
		"commit-reviewer-b: active[shipped] tier free role r1_redundant[shipped] lens block_finder[shipped] order 20[shipped] model: inherits the session model (unresolved [unresolved])",
		"inactive (registered, never dispatched): commit-reviewer-e (tier premium)",
		"inherits the session model (no selector is needed; the review must disclose it by seat): commit-reviewer-a, commit-reviewer-b, commit-reviewer-c, commit-reviewer-d",
		rosterRunningLine,
	})
	rosterTierIs(t, sec, "PASS")
	bannedSubstrings(t, "review-roster", sec, []string{"refused"})
	// The fallback seats are named beyond the empty-selector wording.
	for _, id := range []string{"commit-reviewer-a", "commit-reviewer-b", "commit-reviewer-c", "commit-reviewer-d"} {
		if !strings.Contains(sec, id) {
			t.Errorf("the view must name the inheriting seat %s;\n%s", id, sec)
		}
	}
	if drift := doctorSection(out, "managed-drift"); !strings.Contains(drift, "in sync") || strings.Contains(drift, "review roster") {
		t.Errorf("an applied = desired roster leaves managed-drift in sync with no roster note; section:\n%s", drift)
	}
}

// A declared seat appears in the view by FULL agent ID, with the layer that
// declared it and the source of every value it carries.
func TestDoctorRoster_DeclaredSeatsAppearByFullIDWithTheirDeclaringLayer(t *testing.T) {
	root := t.TempDir()
	isolateUserRoster(t)
	writeRepoRoster(t, root, `{"reviewers":{"commit-reviewer-sec-audit":{"role":"r3_security"}}}`+"\n")
	adoptRoster(t, root, fallbackCapLine, "")
	convergeRoster(t, root)
	sec := rosterSectionOf(t, doctorRosterOut(t, root))

	wantSubstrings(t, "review-roster", sec, []string{
		"compiled roster applied = desired (5 active of 6 registered seat(s); mode inherit; session-model fallback selected)",
		"repo .opencode/repo-configs/review-roster.json (present)",
		"commit-reviewer-sec-audit: active[default] (declared by the repo layer) tier free role r3_security[repo] lens block_finder[default] order 100[default] model: inherits the session model (unresolved [unresolved])",
		"commit-reviewer-a, commit-reviewer-b, commit-reviewer-c, commit-reviewer-d, commit-reviewer-sec-audit",
	})
}

// (b) A compiled roster WITHOUT the fallback: no seat inherits; the view says
// so and states that an unresolved seat is refused instead.
func TestDoctorRoster_CompiledWithoutFallbackNamesTheRefusal(t *testing.T) {
	root := t.TempDir()
	isolateUserRoster(t)
	adoptRoster(t, root, "", "")
	convergeRoster(t, root)
	sec := rosterSectionOf(t, doctorRosterOut(t, root))

	wantSubstrings(t, "review-roster", sec, []string{
		"compiled roster applied = desired (4 active of 5 registered seat(s); mode inherit; session-model fallback not selected)",
		"mode: inherit | session-model fallback: not selected (an unresolved seat is refused until a model is configured)",
		"commit-reviewer-a: active[shipped] tier free role r2_contract_data[shipped] lens contract_data[shipped] order 10[shipped] model selector {file:./.local/config/agent-model/commit-reviewer-a} [unresolved] — refused until a model is configured",
		"no active seat inherits the session model (the fallback is not selected: an unresolved seat is refused instead)",
		rosterRunningLine,
	})
	rosterTierIs(t, sec, "PASS")
	bannedSubstrings(t, "review-roster", sec, []string{"no selector is needed"})
}

// (c) A compiled artifact that outlives its capability. The managed-drift
// FAIL that already existed stays (never downgraded) and now says WHY; the
// review-roster section WARNs and names the command. After `update` the
// section is gone and doctor is clean.
func TestDoctorRoster_StaleCompiledArtifactAfterDeselection(t *testing.T) {
	root := t.TempDir()
	isolateUserRoster(t)
	writeRepoRoster(t, root, `{"reviewers":{"commit-reviewer-sec-audit":{}}}`+"\n")
	adoptRoster(t, root, "", "")
	convergeRoster(t, root)
	writeProfile(t, root, "profile: supervised\ncapabilities: [core/debate]\n")

	out := doctorRosterOut(t, root)
	sec := rosterSectionOf(t, out)
	wantSubstrings(t, "review-roster", sec, []string{
		"STALE compiled artifact — capability core/review-roster is not selected for this render, yet .opencode/config/effective-review-roster.json says roster.compiled: true; run `vh-agent-harness update` to retire it, then restart opencode",
		"applied: .opencode/config/effective-review-roster.json — 5 active of 6 registered seat(s)",
		"stale: the review roster compiler is not selected for this render; a live review keeps dispatching this roster until `vh-agent-harness update` replaces the artifact with the uncompiled placeholder (managed-drift FAILs on the same file until then)",
		rosterRunningLine,
	})
	rosterTierIs(t, sec, "WARN")
	bannedSubstrings(t, "review-roster", sec, []string{"applied = desired"})

	drift := doctorSection(out, "managed-drift")
	wantSubstrings(t, "managed-drift", drift, []string{
		"FAIL",
		resolver.RosterArtifactRelPath,
		"STALE compiled artifact — the review roster compiler is not selected for this render, yet .opencode/config/effective-review-roster.json says roster.compiled: true; a live review keeps dispatching it until `vh-agent-harness update` replaces it with the uncompiled placeholder; restart opencode after the update",
	})

	convergeRoster(t, root)
	out = doctorRosterOut(t, root)
	if strings.Contains(out, "\n  review-roster:") {
		t.Errorf("once the stale artifact is retired the section must disappear; output:\n%s", out)
	}
	if drift := doctorSection(out, "managed-drift"); !strings.Contains(drift, "in sync") || strings.Contains(drift, "FAIL") {
		t.Errorf("managed-drift must be clean after the update; section:\n%s", drift)
	}
}

// (d) A declaration changed after the last apply: the difference is NOT
// explained by any user layer, so it is real drift — a WARN here naming
// `update`, and the managed-drift FAIL that already existed, now explained.
func TestDoctorRoster_UnappliedDeclarationChangeIsRealDrift(t *testing.T) {
	root := t.TempDir()
	isolateUserRoster(t)
	adoptRoster(t, root, "", "")
	convergeRoster(t, root)
	writeRepoRoster(t, root, `{"reviewers":{"commit-reviewer-a":{"role":"r1_redundant"}}}`+"\n")

	out := doctorRosterOut(t, root)
	sec := rosterSectionOf(t, out)
	// The role change also moves the derived panel.leaf_roles entry: it is
	// filed with the seat line that accounts for it, never dropped.
	wantSubstrings(t, "review-roster", sec, []string{
		"roster inputs changed since the last apply — not explained by user-layer provenance (real drift; managed-drift FAILs on it): commit-reviewer-a.role: applied r2_contract_data [shipped], now r1_redundant [repo]; panel.leaf_roles[commit-reviewer-a]: applied {role r2_contract_data, lens contract_data}, now {role r1_redundant, lens contract_data} (derived from the seat differences: commit-reviewer-a); run `vh-agent-harness update`, then restart opencode",
		"differs from a fresh compile on this machine: not explained by user-layer provenance: commit-reviewer-a.role: applied r2_contract_data [shipped], now r1_redundant [repo]; panel.leaf_roles[commit-reviewer-a]: applied {role r2_contract_data, lens contract_data}, now {role r1_redundant, lens contract_data} (derived from the seat differences: commit-reviewer-a); layer metadata: layers.repo.present: applied false, now true",
		// The view is the APPLIED state: a still carries its applied role.
		"commit-reviewer-a: active[shipped] tier free role r2_contract_data[shipped]",
		rosterRunningLine,
	})
	rosterTierIs(t, sec, "WARN")
	bannedSubstrings(t, "review-roster", sec, []string{"operator-preference difference"})

	drift := doctorSection(out, "managed-drift")
	wantSubstrings(t, "managed-drift", drift, []string{
		"FAIL",
		resolver.RosterArtifactRelPath,
		"real drift, not explained by user-layer provenance — roster inputs changed since the last apply (or the artifact was edited): commit-reviewer-a.role: applied r2_contract_data [shipped], now r1_redundant [repo]; panel.leaf_roles[commit-reviewer-a]: applied {role r2_contract_data, lens contract_data}, now {role r1_redundant, lens contract_data} (derived from the seat differences: commit-reviewer-a); run `vh-agent-harness update`, then restart opencode",
	})
	bannedSubstrings(t, "managed-drift", drift, []string{"operator-preference difference"})
}

// (e) An artifact compiled from a DIFFERENT user layer than this machine's:
// every differing value is user-sourced, so the difference is reported as an
// operator-preference difference with its provenance. The managed-drift FAIL
// is kept (an unapplied preference is never declared healthy) and explained.
// A repo-layer difference added beside it is still reported as real drift.
func TestDoctorRoster_OperatorPreferenceDifferenceIsExplainedNotSuppressed(t *testing.T) {
	xdg := isolateUserRoster(t)
	root := t.TempDir()
	writeUserRoster(t, xdg, `{"reviewers":{"commit-reviewer-a":{"model":"m-one"}}}`+"\n")
	adoptRoster(t, root, "", "")
	convergeRoster(t, root)

	// Control: applied = desired.
	sec := rosterSectionOf(t, doctorRosterOut(t, root))
	wantSubstrings(t, "review-roster", sec, []string{"applied = desired", `commit-reviewer-a: active[shipped] tier free role r2_contract_data[shipped] lens contract_data[shipped] order 10[shipped] model literal "m-one" [user]`})
	rosterTierIs(t, sec, "PASS")

	// The user layer on THIS machine now differs from the one that compiled
	// the committed artifact (another workstation, or an edited preference).
	writeUserRoster(t, xdg, `{"reviewers":{"commit-reviewer-a":{"model":"m-two"}}}`+"\n")
	out := doctorRosterOut(t, root)
	sec = rosterSectionOf(t, out)
	wantSubstrings(t, "review-roster", sec, []string{
		"operator-preference difference — every difference is sourced from the user layer: commit-reviewer-a.model: applied literal m-one [user], now literal m-two [user]; `vh-agent-harness update` rewrites it with THIS machine's user layer; a shared repository should set review_roster mode repo-only; restart opencode afterwards",
		`model literal "m-one" [user]`,
	})
	rosterTierIs(t, sec, "WARN")
	bannedSubstrings(t, "review-roster", sec, []string{"roster inputs changed since the last apply", "not explained by user-layer provenance"})

	drift := doctorSection(out, "managed-drift")
	wantSubstrings(t, "managed-drift", drift, []string{
		"FAIL",
		resolver.RosterArtifactRelPath,
		opencodeJSONCRel,
		"operator-preference difference — every difference is sourced from the user layer: commit-reviewer-a.model: applied literal m-one [user], now literal m-two [user]; `update` rewrites it with THIS machine's user layer; a shared repository should set review_roster mode repo-only",
		"opencode.jsonc: operator-preference difference — only roster model bindings and declared-seat blocks sourced from the user layer differ (agent.commit-reviewer-a.model)",
	})
	bannedSubstrings(t, "managed-drift", drift, []string{"real drift"})

	// A repo-layer difference beside it: never downgraded by the presence of
	// a user file.
	writeRepoRoster(t, root, `{"reviewers":{"commit-reviewer-b":{"role":"r2_contract_data"}}}`+"\n")
	out = doctorRosterOut(t, root)
	sec = rosterSectionOf(t, out)
	wantSubstrings(t, "review-roster", sec, []string{
		"roster inputs changed since the last apply — not explained by user-layer provenance (real drift; managed-drift FAILs on it): commit-reviewer-b.role: applied r1_redundant [shipped], now r2_contract_data [repo]; panel.leaf_roles[commit-reviewer-b]: applied {role r1_redundant, lens block_finder}, now {role r2_contract_data, lens block_finder} (derived from the seat differences: commit-reviewer-b); operator preference (user layer): commit-reviewer-a.model: applied literal m-one [user], now literal m-two [user]; run `vh-agent-harness update`, then restart opencode",
		"differs from a fresh compile on this machine: not explained by user-layer provenance: commit-reviewer-b.role: applied r1_redundant [shipped], now r2_contract_data [repo]; panel.leaf_roles[commit-reviewer-b]: applied {role r1_redundant, lens block_finder}, now {role r2_contract_data, lens block_finder} (derived from the seat differences: commit-reviewer-b); user layer: commit-reviewer-a.model: applied literal m-one [user], now literal m-two [user]",
	})
	rosterTierIs(t, sec, "WARN")
	drift = doctorSection(out, "managed-drift")
	wantSubstrings(t, "managed-drift", drift, []string{
		"FAIL",
		"real drift, not explained by user-layer provenance — roster inputs changed since the last apply (or the artifact was edited): commit-reviewer-b.role: applied r1_redundant [shipped], now r2_contract_data [repo]; panel.leaf_roles[commit-reviewer-b]: applied {role r1_redundant, lens block_finder}, now {role r2_contract_data, lens block_finder} (derived from the seat differences: commit-reviewer-b); operator preference (user layer): commit-reviewer-a.model: applied literal m-one [user], now literal m-two [user]",
	})
}

// A bare layer-presence difference (roster.layers.user.present) is a record of
// WHICH files were read, not an effective roster change: reported as
// metadata, never as "inputs changed" — and, being a USER-layer difference,
// labelled as this machine's operator preference (S4).
func TestDoctorRoster_LayerMetadataAloneIsNotAnEffectiveChange(t *testing.T) {
	xdg := isolateUserRoster(t)
	root := t.TempDir()
	writeUserRoster(t, xdg, "{}\n")
	adoptRoster(t, root, "", "")
	convergeRoster(t, root)
	if err := os.Remove(filepath.Join(xdg, resolver.UserHarnessConfigDir, resolver.UserRosterFileName)); err != nil {
		t.Fatalf("remove the user layer: %v", err)
	}

	out := doctorRosterOut(t, root)
	sec := rosterSectionOf(t, out)
	wantSubstrings(t, "review-roster", sec, []string{
		"operator-preference difference (user-layer metadata only — no seat, model, tier, mode or fallback differs): layers.user.present: applied true, now false — `vh-agent-harness update` rewrites it with this machine's layer state; restart opencode afterwards",
	})
	rosterTierIs(t, sec, "WARN")
	bannedSubstrings(t, "review-roster", sec, []string{"roster inputs changed since the last apply", "repository-layer metadata difference"})
	wantSubstrings(t, "managed-drift", doctorSection(out, "managed-drift"), []string{
		"FAIL",
		"layer metadata only (user layer): layers.user.present: applied true, now false — no seat, model, tier, mode or fallback differs; `update` rewrites it with this machine's layer state",
	})
}

// S4: the label of a metadata-only difference follows the LAYER that differs.
// A repo-layer presence difference — the repo declaration file was removed
// after the last apply, changing no seat, model, tier, mode or fallback — is
// the artifact having been compiled under another repository state, not this
// machine's operator preference; `update` still owns the rewrite.
func TestDoctorRoster_RepoLayerMetadataDifferenceIsNotAnOperatorPreference(t *testing.T) {
	t.Run("repo layer only", func(t *testing.T) {
		root := t.TempDir()
		isolateUserRoster(t)
		writeRepoRoster(t, root, "{}\n")
		adoptRoster(t, root, "", "")
		convergeRoster(t, root)
		if err := os.Remove(filepath.Join(root, filepath.FromSlash(resolver.RepoRosterDeclRelPath))); err != nil {
			t.Fatalf("remove the repo layer: %v", err)
		}

		out := doctorRosterOut(t, root)
		sec := rosterSectionOf(t, out)
		wantSubstrings(t, "review-roster", sec, []string{
			"repository-layer metadata difference (no seat, model, tier, mode or fallback differs): layers.repo.present: applied true, now false — `vh-agent-harness update` rewrites it with this machine's layer state; restart opencode afterwards",
		})
		rosterTierIs(t, sec, "WARN")
		bannedSubstrings(t, "review-roster", sec, []string{"operator-preference difference", "roster inputs changed since the last apply"})
		wantSubstrings(t, "managed-drift", doctorSection(out, "managed-drift"), []string{
			"FAIL",
			"layer metadata only (repo layer): layers.repo.present: applied true, now false — no seat, model, tier, mode or fallback differs; `update` rewrites it with this machine's layer state",
		})
	})

	t.Run("user and repo layers together are named as both", func(t *testing.T) {
		xdg := isolateUserRoster(t)
		root := t.TempDir()
		writeUserRoster(t, xdg, "{}\n")
		writeRepoRoster(t, root, "{}\n")
		adoptRoster(t, root, "", "")
		convergeRoster(t, root)
		if err := os.Remove(filepath.Join(xdg, resolver.UserHarnessConfigDir, resolver.UserRosterFileName)); err != nil {
			t.Fatalf("remove the user layer: %v", err)
		}
		if err := os.Remove(filepath.Join(root, filepath.FromSlash(resolver.RepoRosterDeclRelPath))); err != nil {
			t.Fatalf("remove the repo layer: %v", err)
		}

		out := doctorRosterOut(t, root)
		sec := rosterSectionOf(t, out)
		wantSubstrings(t, "review-roster", sec, []string{
			"layer metadata difference (user and repo layers — no seat, model, tier, mode or fallback differs): layers.user.present: applied true, now false; layers.repo.present: applied true, now false — `vh-agent-harness update` rewrites it with this machine's layer state; restart opencode afterwards",
		})
		rosterTierIs(t, sec, "WARN")
		bannedSubstrings(t, "review-roster", sec, []string{"operator-preference difference"})
		wantSubstrings(t, "managed-drift", doctorSection(out, "managed-drift"), []string{
			"FAIL",
			"layer metadata only (user and repo layers): layers.user.present: applied true, now false; layers.repo.present: applied true, now false",
		})
	})
}

// Invalid or unreadable inputs stay ERRORS: a declaration that does not
// compile FAILs the section (the applied view is still shown, labelled, since
// a live review keeps reading it) and FAILs managed-drift.
func TestDoctorRoster_InvalidInputsStayErrors(t *testing.T) {
	root := t.TempDir()
	isolateUserRoster(t)
	adoptRoster(t, root, "", "")
	convergeRoster(t, root)
	writeRepoRoster(t, root, `{"reviewers":{"commit-reviewer-a":{"role":"no-such-role"}}}`+"\n")

	out := doctorRosterOut(t, root)
	sec := rosterSectionOf(t, out)
	wantSubstrings(t, "review-roster", sec, []string{
		"the review roster cannot be compiled on this machine — review roster: reviewers[\"commit-reviewer-a\"].role \"no-such-role\" is not an admitted role",
		"invalid or unreadable inputs stay errors; fix the input, then run `vh-agent-harness update`",
		"applied: .opencode/config/effective-review-roster.json — 4 active of 5 registered seat(s)",
		rosterRunningLine,
	})
	rosterTierIs(t, sec, "FAIL")
	bannedSubstrings(t, "review-roster", sec, []string{"operator-preference difference", "applied = desired"})
	if drift := doctorSection(out, "managed-drift"); !strings.Contains(drift, "FAIL") || !strings.Contains(drift, "render staging:") {
		t.Errorf("managed-drift must FAIL on the render error; section:\n%s", drift)
	}
}

// An artifact that is not a readable, self-consistent compiled roster is an
// error a review consumer would refuse on: doctor FAILs and names it.
func TestDoctorRoster_UnreadableAndInconsistentArtifactsFail(t *testing.T) {
	root := t.TempDir()
	isolateUserRoster(t)
	adoptRoster(t, root, "", "")
	convergeRoster(t, root)
	p := filepath.Join(root, filepath.FromSlash(resolver.RosterArtifactRelPath))

	if err := os.WriteFile(p, []byte("{not json"), 0o644); err != nil {
		t.Fatal(err)
	}
	out := doctorRosterOut(t, root)
	sec := rosterSectionOf(t, out)
	wantSubstrings(t, "review-roster", sec, []string{
		"the compiled roster on disk is unreadable — a live review cannot dispatch it; run `vh-agent-harness update` to rewrite it, then restart opencode",
		".opencode/config/effective-review-roster.json on disk is not a readable compiled roster: review roster: the compiled artifact is not valid JSON",
		"desired (a fresh compile on this machine; not yet applied)",
	})
	rosterTierIs(t, sec, "FAIL")
	wantSubstrings(t, "managed-drift", doctorSection(out, "managed-drift"), []string{
		"FAIL",
		".opencode/config/effective-review-roster.json on disk is not a readable compiled roster",
	})

	// Restore, then hand-edit the artifact into a membership inconsistency:
	// the active tiers still dispatch seat a while roster.seats marks it off.
	if out, err := seamUpdateOut(t, root); err != nil {
		t.Fatalf("update: %v\n%s", err, out)
	}
	var doc map[string]any
	raw := readRosterBytes(t, root)
	if err := json.Unmarshal(raw, &doc); err != nil {
		t.Fatalf("artifact is not JSON: %v", err)
	}
	for _, s := range doc["roster"].(map[string]any)["seats"].([]any) {
		if seat := s.(map[string]any); seat["id"] == "commit-reviewer-a" {
			seat["active"] = false
		}
	}
	edited, err := json.MarshalIndent(doc, "", "    ")
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(p, append(edited, '\n'), 0o644); err != nil {
		t.Fatal(err)
	}
	sec = rosterSectionOf(t, doctorRosterOut(t, root))
	wantSubstrings(t, "review-roster", sec, []string{
		"the compiled artifact is inconsistent — its active tiers and roster.seats disagree, so the review consumers refuse to dispatch it; run `vh-agent-harness update` to rewrite it, then restart opencode",
		"inconsistent: active-tier leaves that are not active registered seats: commit-reviewer-a; active seats listed in no active tier: ",
	})
	rosterTierIs(t, sec, "FAIL")
}

// A registered-but-INACTIVE seat with an empty selector never dispatches under
// the compiled roster: config-refs exempts it by name instead of claiming the
// orchestrator refuses on it.
func TestConfigRefs_RegisteredInactiveSeatWithEmptySelectorIsExempt(t *testing.T) {
	dir := writeEmptyModelFixture(t, "commit-reviewer-a", "commit-reviewer-e")
	// Seat b is literal-bound: it keeps the roster inside the loader's
	// two-generalist rule (the reference loader raises on a roster with
	// fewer) without adding a reviewer selector to the fixture.
	writeRosterArtifactFixture(t, dir, false, map[string]string{
		"commit-reviewer-a": "unresolved",
		"commit-reviewer-b": "literal",
		"commit-reviewer-e": "unresolved",
	}, "commit-reviewer-e")
	r := checkConfigRefs(dir)
	if r.tier != tierWarn {
		t.Fatalf("tier = %q, want %q; detail: %s", r.tier, tierWarn, r.detail)
	}
	wantSubstrings(t, "config-refs", r.detail, []string{
		"refuses the whole dispatch",
		"empty reviewer selector(s): commit-reviewer-a",
		"registered-but-inactive seat(s) commit-reviewer-e never dispatch under the compiled roster, so their empty selector(s) are exempt",
	})
	bannedSubstrings(t, "config-refs", r.detail, []string{"empty reviewer selector(s): commit-reviewer-e", "commit-reviewer-e bind no model"})

	// Without a compiled roster the legacy two-file roster decides (the
	// reference loader's path): seat e sits in the shipped base's disabled
	// premium tier, so its empty selector is exempt there too — under the
	// LEGACY wording, never under the compiled-roster wording, and seat a
	// (active on every legacy roster) keeps the refusal.
	if err := os.Remove(filepath.Join(dir, ".opencode", "config", "effective-review-roster.json")); err != nil {
		t.Fatal(err)
	}
	r = checkConfigRefs(dir)
	wantSubstrings(t, "config-refs", r.detail, []string{
		"empty reviewer selector(s): commit-reviewer-a",
		"registered-but-inactive seat(s) commit-reviewer-e never dispatch under the legacy two-file roster, so their empty selector(s) are exempt",
	})
	bannedSubstrings(t, "config-refs", r.detail, []string{"empty reviewer selector(s): commit-reviewer-a, commit-reviewer-e", "never dispatch under the compiled roster"})
}

// S4: rosterPathExplained matches only the three roster-owned path shapes.
// A differing path that merely carries a seat's ID — an unrelated top-level
// or agent key named like the seat, or a sub-key of a seat block — is not
// roster content and stays unexplained.
func TestRosterPathExplained_MatchesOnlyRosterOwnedPaths(t *testing.T) {
	diff := resolver.RosterDiff{
		ModelUserExplainedSeats: []string{"commit-reviewer-a"},
		UserOnlySeats:           []string{"commit-reviewer-sec-audit"},
	}
	for _, path := range []string{
		"agent.commit-reviewer-a.model",
		"agent.commit-reviewer-sec-audit",
		"agent.commit-reviewer.permission.task.commit-reviewer-sec-audit",
	} {
		if !rosterPathExplained(path, diff) {
			t.Errorf("roster-owned path %q must be explained", path)
		}
	}
	for _, path := range []string{
		// Controls: unrelated keys named after the seat.
		"commit-reviewer-sec-audit",
		"agent.commit-reviewer-sec-audit.description",
		"agent.build.commit-reviewer-sec-audit",
		"agent.commit-reviewer-a.description",
		"agent.commit-reviewer-a.model.extra",
		"model.commit-reviewer-a",
		// The same edge on another orchestrator is not the roster's.
		"agent.build.permission.task.commit-reviewer-sec-audit",
		// A seat that is neither user-explained nor user-only.
		"agent.commit-reviewer-c.model",
		"agent.commit-reviewer-c",
		"agent.commit-reviewer.permission.task.commit-reviewer-c",
	} {
		if rosterPathExplained(path, diff) {
			t.Errorf("path %q is not roster-owned content; it must stay unexplained", path)
		}
	}
}

// S5: an artifact the reference loader refuses is not an absent one. A
// compiled artifact that is unreadable, or whose tiers and seats disagree,
// is what a live review reads — it raises on it — so config-refs keeps every
// empty reviewer selector under the refusal wording, exempts nothing, and
// names the file. It never falls through to "exempt under the legacy
// two-file roster", which is not the roster a review dispatches here.
func TestConfigRefs_InvalidArtifactKeepsTheRefusalAndExemptsNothing(t *testing.T) {
	// The readable control: seat e is registered-but-inactive, so its empty
	// selector is exempt and only seat a keeps the refusal.
	control := writeEmptyModelFixture(t, "commit-reviewer-a", "commit-reviewer-e")
	writeRosterArtifactFixture(t, control, false, map[string]string{
		"commit-reviewer-a": "unresolved",
		"commit-reviewer-b": "literal",
		"commit-reviewer-e": "unresolved",
	}, "commit-reviewer-e")
	r := checkConfigRefs(control)
	wantSubstrings(t, "config-refs (readable control)", r.detail, []string{
		"empty reviewer selector(s): commit-reviewer-a; a registered-but-inactive seat is exempt",
		"registered-but-inactive seat(s) commit-reviewer-e never dispatch under the compiled roster, so their empty selector(s) are exempt",
	})

	invalid := func(t *testing.T, dir string, edit func(doc map[string]any)) {
		writeRosterArtifactFixture(t, dir, false, map[string]string{
			"commit-reviewer-a": "unresolved",
			"commit-reviewer-b": "literal",
			"commit-reviewer-e": "unresolved",
		}, "commit-reviewer-e")
		editRosterArtifact(t, dir, edit)
	}
	replace := func(raw string) func(t *testing.T, dir string, edit func(doc map[string]any)) {
		return func(t *testing.T, dir string, _ func(doc map[string]any)) {
			p := rosterArtifactPath(dir)
			if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
				t.Fatal(err)
			}
			if err := os.WriteFile(p, []byte(raw), 0o644); err != nil {
				t.Fatal(err)
			}
		}
	}
	cases := []struct {
		name  string
		write func(t *testing.T, dir string, edit func(doc map[string]any))
		edit  func(doc map[string]any)
		want  string
	}{
		{"not JSON", replace("{not json\n"), nil,
			resolver.RosterArtifactRelPath + " on disk is not a readable compiled roster (review roster: the compiled artifact is not valid JSON"},
		{"active null", invalid, func(doc map[string]any) {
			seatDoc(doc, "commit-reviewer-b")["active"] = nil
		}, ` on disk is not a readable compiled roster (review roster: the compiled artifact violates the consumer contract the reference loader enforces — seat "commit-reviewer-b" field 'active' must be a boolean (it is null)`},
		{"loader-invalid aggregation", invalid, func(doc map[string]any) {
			tierDoc(doc, "free")["within_tier_aggregation"] = "hand-edited"
		}, ` on disk is not a readable compiled roster (review roster: the compiled artifact violates the consumer contract the reference loader enforces — unsupported within_tier_aggregation "hand-edited" in tiers[0]; supported: [strict_consensus]`},
		// Seat e is registered INACTIVE but the active tier lists it: the
		// loader's own membership rule raises on it.
		{"membership inconsistent", invalid, func(doc map[string]any) {
			tierDoc(doc, "free")["leaves"] = []any{"commit-reviewer-a", "commit-reviewer-b", "commit-reviewer-e"}
		}, resolver.RosterArtifactRelPath + " on disk is inconsistent (its active tiers and roster.seats disagree), so the review consumers refuse to dispatch it and no seat counts as inactive"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			dir := writeEmptyModelFixture(t, "commit-reviewer-a", "commit-reviewer-e")
			tc.write(t, dir, tc.edit)
			r := checkConfigRefs(dir)
			if r.tier != tierWarn {
				t.Fatalf("tier = %q, want %q; detail: %s", r.tier, tierWarn, r.detail)
			}
			wantSubstrings(t, "config-refs", r.detail, []string{
				"commit-reviewer orchestrator refuses the whole dispatch while an ACTIVE reviewer leaf's model file is empty (empty reviewer selector(s): commit-reviewer-a, commit-reviewer-e; the roster on disk cannot be dispatched, so no seat is exempt)",
				tc.want,
			})
			bannedSubstrings(t, "config-refs", r.detail, []string{
				"are exempt", "a registered-but-inactive seat is exempt",
				"never dispatch under the legacy two-file roster", "inherit", "session-model",
			})
		})
	}
}

// S5 (legacy path): a legacy override the loader cannot parse is not an
// absent one. The review raises on it, so config-refs exempts nothing under
// the legacy two-file roster and names the file instead.
func TestConfigRefs_UnloadableLegacyRosterExemptsNothing(t *testing.T) {
	// Control: without the override, the shipped a..d roster leaves seat e
	// inactive, so its empty selector is exempt under the legacy wording.
	control := writeEmptyModelFixture(t, "commit-reviewer-a", "commit-reviewer-e")
	r := checkConfigRefs(control)
	wantSubstrings(t, "config-refs (control)", r.detail, []string{
		"empty reviewer selector(s): commit-reviewer-a; a registered-but-inactive seat is exempt",
		"registered-but-inactive seat(s) commit-reviewer-e never dispatch under the legacy two-file roster, so their empty selector(s) are exempt",
	})

	// Every override below raises in the reference loader (strict json.load,
	// then from_dict). A leaf outside the registered pool is NOT among them
	// here: only `guide` tolerates the missing shipped base of this fixture
	// (the loader's `open(base)` raises on it), and the document it then
	// judges alone carries no panel, which keeps the v1 panel-less roster
	// valid.
	for name, override := range map[string]string{
		"not JSON":                "{not json\n",
		"JSONC comment":           "{\n  // a comment strict json.load refuses\n}\n",
		"not an object":           "[\"commit-reviewer-a\"]\n",
		"unsupported aggregation": "{\"tiers\":[{\"name\":\"free\",\"leaves\":[\"commit-reviewer-a\"],\"within_tier_aggregation\":\"hand-edited\"}]}\n",
		"one generalist seat only with a panel of its own": "{\"panel\":{\"leaf_roles\":{\"commit-reviewer-a\":{\"role\":\"r3_security\",\"lens\":\"security\"},\"commit-reviewer-e\":{\"role\":\"r1_redundant\",\"lens\":\"block_finder\"}},\"roles\":{\"r3_security\":{},\"r1_redundant\":{}},\"lenses\":{\"security\":{},\"block_finder\":{}}},\"tiers\":[{\"name\":\"free\",\"leaves\":[\"commit-reviewer-a\"]}]}\n",
	} {
		t.Run(name, func(t *testing.T) {
			dir := writeEmptyModelFixture(t, "commit-reviewer-a", "commit-reviewer-e")
			p := filepath.Join(dir, ".opencode", "repo-configs", "review-tiers.json")
			if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
				t.Fatal(err)
			}
			if err := os.WriteFile(p, []byte(override), 0o644); err != nil {
				t.Fatal(err)
			}
			r := checkConfigRefs(dir)
			if r.tier != tierWarn {
				t.Fatalf("tier = %q, want %q; detail: %s", r.tier, tierWarn, r.detail)
			}
			wantSubstrings(t, "config-refs", r.detail, []string{
				"empty reviewer selector(s): commit-reviewer-a, commit-reviewer-e; the roster on disk cannot be dispatched, so no seat is exempt",
				"the legacy roster cannot be loaded — " + resolver.LegacyOverrideRelPath + " (",
				"the review consumers refuse to dispatch on it and no seat counts as inactive; fix the file or remove it — the harness never writes it; then restart opencode",
			})
			bannedSubstrings(t, "config-refs", r.detail, []string{
				"are exempt", "a registered-but-inactive seat is exempt",
				"never dispatch under the legacy two-file roster", "inherit", "session-model",
			})
		})
	}
}

// ── fix-pass regressions (R1-R5) ────────────────────────────────────────────

// editRosterArtifact rewrites the live compiled artifact after applying fn
// to its parsed document — a HAND EDIT no compiler produced.
func editRosterArtifact(t *testing.T, root string, fn func(doc map[string]any)) {
	t.Helper()
	var doc map[string]any
	if err := json.Unmarshal(readRosterBytes(t, root), &doc); err != nil {
		t.Fatalf("artifact is not JSON: %v", err)
	}
	fn(doc)
	edited, err := json.MarshalIndent(doc, "", "    ")
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(rosterArtifactPath(root), append(edited, '\n'), 0o644); err != nil {
		t.Fatal(err)
	}
}

// seatDoc returns the artifact's roster.seats entry of one seat id.
func seatDoc(doc map[string]any, id string) map[string]any {
	for _, s := range doc["roster"].(map[string]any)["seats"].([]any) {
		if seat := s.(map[string]any); seat["id"] == id {
			return seat
		}
	}
	return nil
}

// tierDoc returns the artifact's tiers entry of one tier name.
func tierDoc(doc map[string]any, name string) map[string]any {
	for _, tt := range doc["tiers"].([]any) {
		if tier := tt.(map[string]any); tier["name"] == name {
			return tier
		}
	}
	return nil
}

// replaceArtifactWithDirectory puts a directory at the artifact path (an
// existing artifact is removed first): the path exists, but nothing can read
// a roster from it.
func replaceArtifactWithDirectory(t *testing.T, root string) {
	t.Helper()
	p := rosterArtifactPath(root)
	if err := os.Remove(p); err != nil && !errors.Is(err, fs.ErrNotExist) {
		t.Fatal(err)
	}
	if err := os.Mkdir(p, 0o755); err != nil {
		t.Fatal(err)
	}
}

// R2: a directory at the artifact path is NOT an absent artifact. The section
// FAILs with the actual read error whether or not the compiler is selected
// for this render — never WARN "is missing", never omitted. `update` never
// writes over such an entry (the live write fails and update reports the run
// incomplete), so under either selection the remedy is removal by hand:
// never "run `update` to rewrite it".
func TestDoctorRoster_DirectoryAtTheArtifactPathFails(t *testing.T) {
	const rel = resolver.RosterArtifactRelPath
	for name, adopt := range map[string]func(t *testing.T, root string){
		"compiler selected":   func(t *testing.T, root string) { adoptRoster(t, root, "", ""); convergeRoster(t, root) },
		"compiler unselected": func(t *testing.T, root string) { seamInstallInto(t, root) },
	} {
		t.Run(name, func(t *testing.T) {
			root := t.TempDir()
			isolateUserRoster(t)
			adopt(t, root)
			replaceArtifactWithDirectory(t, root)

			out := doctorRosterOut(t, root)
			sec := rosterSectionOf(t, out)
			rosterTierIs(t, sec, "FAIL")
			remedy := "`vh-agent-harness update` does not touch it — remove " + rel + " by hand, then run `vh-agent-harness update`, then restart opencode"
			if name == "compiler selected" {
				remedy = "`vh-agent-harness update` cannot write over it — remove " + rel + " by hand, then run `vh-agent-harness update`, then restart opencode"
			}
			wantSubstrings(t, "review-roster", sec, []string{
				rel + " is not a regular file (",
				"is a directory",
				"the review consumers skip it and fall back to the legacy two-file roster, so the compiled roster is NOT what a live review dispatches; " + remedy,
				rel + " on disk: ",
				rosterRunningLine,
			})
			bannedSubstrings(t, "review-roster", sec, []string{
				"is missing", "no compiled roster is applied yet", "applied = desired", "STALE compiled artifact — capability",
				"update` to rewrite it", "update` replaces", "replace", "rewrite",
			})
			if strings.Contains(sec, "desired (a fresh compile") != (name == "compiler selected") {
				t.Errorf("the desired view is shown exactly when a fresh compile exists; section:\n%s", sec)
			}
			if name == "compiler unselected" {
				// Nothing readable is on disk: the stale context line must
				// not claim a review keeps dispatching this roster, nor that
				// managed-drift tracks the path (it does not count a
				// non-regular file), nor that `update` writes it.
				wantSubstrings(t, "review-roster", sec, []string{
					"stale: the review roster compiler is not selected for this render; no compiled roster a review can dispatch is on disk, and `vh-agent-harness update` does not write " + rel + " while the compiler is unselected",
				})
				bannedSubstrings(t, "review-roster", sec, []string{"keeps dispatching this roster", "managed-drift FAILs on the same file"})
			}
			// The managed-drift note and the config-refs clause say the same.
			bannedSubstrings(t, "whole doctor output", out, []string{"update` to rewrite it", "update` replaces whatever"})
		})
	}
}

// R2: a regular file that cannot be read (permission denied) FAILs with the
// actual error and the remedy — never "is missing". `update` cannot rewrite
// a file it cannot open (the live write fails and the run is reported
// incomplete), so the remedy is to restore readability or remove the file by
// hand first, then `update`. Root bypasses permission bits, so the case
// cannot be built there.
func TestDoctorRoster_UnreadableArtifactFileFailsWithTheActualError(t *testing.T) {
	if os.Geteuid() == 0 {
		t.Skip("permission bits do not restrict root; the directory case covers the non-ENOENT read error")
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

	out := doctorRosterOut(t, root)
	sec := rosterSectionOf(t, out)
	rosterTierIs(t, sec, "FAIL")
	wantSubstrings(t, "review-roster", sec, []string{
		resolver.RosterArtifactRelPath + " cannot be read (",
		"permission denied",
		"a live review refuses to dispatch on it; `vh-agent-harness update` cannot rewrite a file it cannot open — restore its readability or remove " + resolver.RosterArtifactRelPath + " by hand, then run `vh-agent-harness update`, then restart opencode",
		resolver.RosterArtifactRelPath + " on disk: ",
		"desired (a fresh compile on this machine; not yet applied)",
	})
	bannedSubstrings(t, "review-roster", sec, []string{"is missing", "is not a regular file", "applied = desired", "update` to rewrite it"})
}

// R1: a user-layer model change and an unrelated hand-edited tier property
// are two differences of two classes. The tier property is derived from no
// seat, so it stays real drift beside the user-explained model line — on the
// review-roster section and on the managed-drift note alike. The edited
// property is the tier description: one the reference loader ACCEPTS, so the
// artifact stays a dispatchable roster and the two classes can coexist on it
// (a loader-invalid edit is unreadable for the whole artifact — see
// TestDoctorRoster_ArtifactWithALoaderInvalidTierAggregationFails).
func TestDoctorRoster_UserModelChangeBesideAnUnrelatedTierEditKeepsBothClasses(t *testing.T) {
	xdg := isolateUserRoster(t)
	root := t.TempDir()
	writeUserRoster(t, xdg, `{"reviewers":{"commit-reviewer-a":{"model":"m-one"}}}`+"\n")
	adoptRoster(t, root, "", "")
	convergeRoster(t, root)

	// The APPLIED artifact is hand-edited on a tier property no declaration
	// can produce, and THIS machine's user layer then moves the model.
	editRosterArtifact(t, root, func(doc map[string]any) {
		tierDoc(doc, "free")["description"] = "hand-edited"
	})
	writeUserRoster(t, xdg, `{"reviewers":{"commit-reviewer-a":{"model":"m-two"}}}`+"\n")

	const (
		tierLine  = `tiers.free.description: applied "hand-edited", now "Free-tier models — first gate"`
		modelLine = "commit-reviewer-a.model: applied literal m-one [user], now literal m-two [user]"
	)
	out := doctorRosterOut(t, root)
	sec := rosterSectionOf(t, out)
	rosterTierIs(t, sec, "WARN")
	wantSubstrings(t, "review-roster", sec, []string{
		"roster inputs changed since the last apply — not explained by user-layer provenance (real drift; managed-drift FAILs on it): " + tierLine +
			"; operator preference (user layer): " + modelLine + "; run `vh-agent-harness update`, then restart opencode",
		"differs from a fresh compile on this machine: not explained by user-layer provenance: " + tierLine + "; user layer: " + modelLine,
	})
	bannedSubstrings(t, "review-roster", sec, []string{"operator-preference difference — every difference is sourced from the user layer"})
	drift := doctorSection(out, "managed-drift")
	wantSubstrings(t, "managed-drift", drift, []string{
		"FAIL",
		"real drift, not explained by user-layer provenance — roster inputs changed since the last apply (or the artifact was edited): " + tierLine +
			"; operator preference (user layer): " + modelLine,
	})
	bannedSubstrings(t, "managed-drift", drift, []string{"operator-preference difference — every difference is sourced from the user layer"})
}

// R3: a leaf_roles-only hand edit is a real difference. Neither doctor
// surface may call it compiler or generated-note drift.
func TestDoctorRoster_LeafRolesOnlyEditIsRealDriftNotGeneratedNoteDrift(t *testing.T) {
	root := t.TempDir()
	isolateUserRoster(t)
	adoptRoster(t, root, "", "")
	convergeRoster(t, root)
	editRosterArtifact(t, root, func(doc map[string]any) {
		doc["panel"].(map[string]any)["leaf_roles"].(map[string]any)["commit-reviewer-a"] =
			map[string]any{"role": "r1_redundant", "lens": "contract_data"}
	})

	const line = "panel.leaf_roles[commit-reviewer-a]: applied {role r1_redundant, lens contract_data}, now {role r2_contract_data, lens contract_data}"
	out := doctorRosterOut(t, root)
	sec := rosterSectionOf(t, out)
	rosterTierIs(t, sec, "WARN")
	wantSubstrings(t, "review-roster", sec, []string{
		"roster inputs changed since the last apply — not explained by user-layer provenance (real drift; managed-drift FAILs on it): " + line +
			" — the applied entry disagrees with the applied seat, which records role r2_contract_data, lens contract_data; the artifact was edited or truncated; run `vh-agent-harness update`, then restart opencode",
		"differs from a fresh compile on this machine: not explained by user-layer provenance: " + line,
	})
	bannedSubstrings(t, "review-roster", sec, []string{"generated-note", "in sync", "applied = desired", "operator-preference difference"})
	drift := doctorSection(out, "managed-drift")
	wantSubstrings(t, "managed-drift", drift, []string{
		"FAIL",
		"real drift, not explained by user-layer provenance — roster inputs changed since the last apply (or the artifact was edited): " + line,
	})
	bannedSubstrings(t, "managed-drift", drift, []string{"generated-note", "roster section is identical", "operator-preference difference"})
}

// R5: a stale compiled artifact is validated like any other before it is
// classified. A tier/seat membership disagreement FAILs — the reference
// loader refuses to dispatch it — instead of the stale WARN.
func TestDoctorRoster_StaleArtifactWithMembershipDisagreementFails(t *testing.T) {
	root := t.TempDir()
	isolateUserRoster(t)
	writeRepoRoster(t, root, `{"reviewers":{"commit-reviewer-sec-audit":{}}}`+"\n")
	adoptRoster(t, root, "", "")
	convergeRoster(t, root)
	writeProfile(t, root, "profile: supervised\ncapabilities: [core/debate]\n")
	editRosterArtifact(t, root, func(doc map[string]any) {
		seatDoc(doc, "commit-reviewer-sec-audit")["active"] = false
	})

	out := doctorRosterOut(t, root)
	sec := rosterSectionOf(t, out)
	rosterTierIs(t, sec, "FAIL")
	wantSubstrings(t, "review-roster", sec, []string{
		"the compiled artifact is inconsistent — its active tiers and roster.seats disagree, so the review consumers refuse to dispatch it; run `vh-agent-harness update` to rewrite it, then restart opencode",
		"inconsistent: active-tier leaves that are not active registered seats: commit-reviewer-sec-audit; active seats listed in no active tier: ",
		// The artifact is well-formed and compiled, so the next `update`
		// DOES reset it: the stale line may — and does — say so.
		"stale: the review roster compiler is not selected for this render; no compiled roster a review can dispatch is on disk, and `vh-agent-harness update` replaces the artifact with the uncompiled placeholder",
	})
	bannedSubstrings(t, "review-roster", sec, []string{"STALE compiled artifact — capability", "keeps dispatching this roster", "whatever sits"})

	// The managed-drift note names the same consequence: a stale artifact
	// the loader refuses is never described as one a review keeps
	// dispatching.
	drift := doctorSection(out, "managed-drift")
	wantSubstrings(t, "managed-drift", drift, []string{
		"review roster: STALE compiled artifact — ",
		"says roster.compiled: true; a live review refuses to dispatch it (its active tiers and roster.seats disagree), and `vh-agent-harness update` replaces it with the uncompiled placeholder",
	})
	bannedSubstrings(t, "managed-drift", drift, []string{"keeps dispatching it"})
}

// R5: the Go reader enforces the contract the reference loader enforces. An
// artifact outside it is unreadable for doctor too — FAIL naming the
// violation — on the comparable path and on the stale path alike.
func TestDoctorRoster_ArtifactOutsideTheLoaderContractFails(t *testing.T) {
	cases := []struct {
		name string
		edit func(doc map[string]any)
		want string
	}{
		{"empty literal", func(doc map[string]any) {
			seatDoc(doc, "commit-reviewer-a")["model"] = map[string]any{"binding": "literal", "value": ""}
		}, `seat "commit-reviewer-a" has a literal binding without a model value`},
		{"duplicate seat id", func(doc map[string]any) {
			roster := doc["roster"].(map[string]any)
			seats := roster["seats"].([]any)
			dupe := map[string]any{}
			for k, v := range seatDoc(doc, "commit-reviewer-a") {
				dupe[k] = v
			}
			roster["seats"] = append(seats, dupe)
		}, `seat "commit-reviewer-a" is listed more than once`},
		{"active flag absent", func(doc map[string]any) {
			delete(seatDoc(doc, "commit-reviewer-b"), "active")
		}, `seat "commit-reviewer-b" field 'active' must be a boolean (it is absent)`},
		// B1: the loader's isinstance(x, bool) refuses a null flag — a typed
		// decode would silently read it as false.
		{"active flag null", func(doc map[string]any) {
			seatDoc(doc, "commit-reviewer-b")["active"] = nil
		}, `seat "commit-reviewer-b" field 'active' must be a boolean (it is null)`},
		{"session_model_fallback null", func(doc map[string]any) {
			doc["roster"].(map[string]any)["session_model_fallback"] = nil
		}, `roster.session_model_fallback must be a boolean (it is null)`},
	}
	for _, stale := range []bool{false, true} {
		for _, tc := range cases {
			state := "comparable"
			if stale {
				state = "stale"
			}
			t.Run(state+"/"+tc.name, func(t *testing.T) {
				root := t.TempDir()
				isolateUserRoster(t)
				adoptRoster(t, root, "", "")
				convergeRoster(t, root)
				if stale {
					writeProfile(t, root, "profile: supervised\ncapabilities: [core/debate]\n")
				}
				editRosterArtifact(t, root, tc.edit)

				out := doctorRosterOut(t, root)
				sec := rosterSectionOf(t, out)
				rosterTierIs(t, sec, "FAIL")
				wantSubstrings(t, "review-roster", sec, []string{
					"the compiled roster on disk is unreadable — a live review cannot dispatch it; run `vh-agent-harness update` to rewrite it, then restart opencode",
					resolver.RosterArtifactRelPath + " on disk is not a readable compiled roster: review roster: the compiled artifact violates the consumer contract the reference loader enforces — " + tc.want,
				})
				bannedSubstrings(t, "review-roster", sec, []string{"STALE compiled artifact — capability", "applied = desired", "roster inputs changed since the last apply"})

				// The managed-drift note carries the same fact: an artifact
				// no consumer can dispatch is never one a review keeps
				// dispatching, stale or not.
				drift := doctorSection(out, "managed-drift")
				wantSubstrings(t, "managed-drift", drift, []string{resolver.RosterArtifactRelPath + " on disk is not a readable compiled roster"})
				bannedSubstrings(t, "managed-drift", drift, []string{"keeps dispatching it"})
			})
		}
	}
}

// B3: the reference loader raises on any within_tier_aggregation outside
// strict_consensus. An artifact hand-edited to another value is therefore
// unreadable for doctor too — FAIL naming the violation — never the WARN
// that says a review keeps dispatching the roster. This is the
// loader-INVALID twin of the R1 fixture, whose edited tier property is one
// the loader accepts.
func TestDoctorRoster_ArtifactWithALoaderInvalidTierAggregationFails(t *testing.T) {
	for _, stale := range []bool{false, true} {
		state := "comparable"
		if stale {
			state = "stale"
		}
		t.Run(state, func(t *testing.T) {
			root := t.TempDir()
			isolateUserRoster(t)
			adoptRoster(t, root, "", "")
			convergeRoster(t, root)
			if stale {
				writeProfile(t, root, "profile: supervised\ncapabilities: [core/debate]\n")
			}
			editRosterArtifact(t, root, func(doc map[string]any) {
				tierDoc(doc, "free")["within_tier_aggregation"] = "hand-edited"
			})

			out := doctorRosterOut(t, root)
			sec := rosterSectionOf(t, out)
			rosterTierIs(t, sec, "FAIL")
			wantSubstrings(t, "review-roster", sec, []string{
				"the compiled roster on disk is unreadable — a live review cannot dispatch it; run `vh-agent-harness update` to rewrite it, then restart opencode",
				resolver.RosterArtifactRelPath + " on disk is not a readable compiled roster: review roster: the compiled artifact violates the consumer contract the reference loader enforces — " +
					`unsupported within_tier_aggregation "hand-edited" in tiers[0]; supported: [strict_consensus]`,
			})
			bannedSubstrings(t, "review-roster", sec, []string{
				"keeps dispatching this roster", "STALE compiled artifact — capability",
				"applied = desired", "roster inputs changed since the last apply",
				"tiers.free.within_tier_aggregation: applied",
			})
			drift := doctorSection(out, "managed-drift")
			wantSubstrings(t, "managed-drift", drift, []string{resolver.RosterArtifactRelPath + " on disk is not a readable compiled roster"})
			bannedSubstrings(t, "managed-drift", drift, []string{"keeps dispatching it"})
		})
	}
}

// R4 (the doctor surface): under the shipped minimal 2+1 legacy override the
// live review dispatches a, b and c only. An empty selector of the inactive
// seat d must be exempt by name — not listed as refusing the whole dispatch —
// and no review-roster section appears (no compiler, nothing at its path).
func TestDoctorRoster_TiersOnlyLegacyOverrideExemptsTheInactiveSeat(t *testing.T) {
	root := t.TempDir()
	isolateUserRoster(t)
	seamInstallInto(t, root)
	for _, id := range []string{"commit-reviewer-a", "commit-reviewer-b", "commit-reviewer-c"} {
		seedSelector(t, root, id, "some-model")
	}
	seedEmptySelector(t, root, "commit-reviewer-d")

	// Control (shipped default a..d): d is active, so its empty selector refuses.
	r := checkConfigRefs(root)
	wantSubstrings(t, "config-refs (shipped default)", r.detail, []string{
		"refuses the whole dispatch while an ACTIVE reviewer leaf's model file is empty (empty reviewer selector(s): commit-reviewer-d",
		"registered-but-inactive seat(s) commit-reviewer-e never dispatch under the legacy two-file roster, so their empty selector(s) are exempt",
	})

	writeShippedMinimalRecipe(t, root)
	r = checkConfigRefs(root)
	if r.tier != tierWarn {
		t.Errorf("tier = %q, want %q (the general agents' empty selectors still WARN); detail: %s", r.tier, tierWarn, r.detail)
	}
	wantSubstrings(t, "config-refs (2+1 override)", r.detail, []string{
		"registered-but-inactive seat(s) commit-reviewer-d, commit-reviewer-e never dispatch under the legacy two-file roster, so their empty selector(s) are exempt",
	})
	bannedSubstrings(t, "config-refs (2+1 override)", r.detail, []string{"refuses the whole dispatch", "empty reviewer selector(s)", "never dispatch under the compiled roster"})

	out := doctorRosterOut(t, root)
	if strings.Contains(out, "\n  review-roster:") {
		t.Errorf("a legacy-path install prints no review-roster section; output:\n%s", out)
	}
}

// ── third pre-commit review: typed versus raw interpretation, the file the
//    loader cannot decode, and the class-aware wording ─────────────────────

// aliasRosterArtifactKey inserts a key that differs from the exact key only
// by case directly AFTER it in the live artifact's bytes — the order in which
// encoding/json lets the alias win, and the order a sorted re-marshal
// (editRosterArtifact) cannot produce.
func aliasRosterArtifactKey(t *testing.T, root, exact, alias string) {
	t.Helper()
	raw := readRosterBytes(t, root)
	if !bytes.Contains(raw, []byte(exact)) {
		t.Fatalf("the artifact does not carry %q", exact)
	}
	edited := bytes.Replace(raw, []byte(exact), []byte(exact+", "+alias), 1)
	if err := os.WriteFile(rosterArtifactPath(root), edited, 0o644); err != nil {
		t.Fatal(err)
	}
}

// The reader validates the RAW document by exact key and used to RETURN a
// typed decode of it: encoding/json matches a struct field case-insensitively
// and lets the last key win, so `{"active": false, "Active": true}` on a
// tier-listed seat came back as an ACTIVE seat — doctor's membership gate
// passed and a roster the reference loader raises on was never FAILed. The
// typed artifact now derives from exactly the representation that was
// validated, so the documented FAIL is back for every alias shape.
func TestDoctorRoster_AnAliasedKeyNeverOverridesTheExactOne(t *testing.T) {
	const (
		inconsistentHeadline = "the compiled artifact is inconsistent — its active tiers and roster.seats disagree, so the review consumers refuse to dispatch it; run `vh-agent-harness update` to rewrite it, then restart opencode"
		compiledApplied      = "compiled roster applied = desired ("
	)
	t.Run("an aliased active flag on a tier-listed seat", func(t *testing.T) {
		root := t.TempDir()
		isolateUserRoster(t)
		adoptRoster(t, root, "", "")
		convergeRoster(t, root)
		editRosterArtifact(t, root, func(doc map[string]any) { seatDoc(doc, "commit-reviewer-d")["active"] = false })
		aliasRosterArtifactKey(t, root, `"active": false`, `"Active": true`)

		out := doctorRosterOut(t, root)
		sec := rosterSectionOf(t, out)
		rosterTierIs(t, sec, "FAIL")
		wantSubstrings(t, "review-roster", sec, []string{
			inconsistentHeadline,
			"inconsistent: active-tier leaves that are not active registered seats: commit-reviewer-d; active seats listed in no active tier: ",
		})
		bannedSubstrings(t, "review-roster", sec, []string{compiledApplied, "no compiled roster is applied yet", "the compiled roster on disk is unreadable"})
	})
	t.Run("an aliased compiled flag on a consistent roster", func(t *testing.T) {
		root := t.TempDir()
		isolateUserRoster(t)
		adoptRoster(t, root, fallbackCapLine, "")
		convergeRoster(t, root)
		aliasRosterArtifactKey(t, root, `"compiled": true`, `"Compiled": false`)

		sec := rosterSectionOf(t, doctorRosterOut(t, root))
		// The exact key says compiled: the roster is COMPARED as compiled
		// (the alias is extra bytes, so the file differs outside the roster
		// section) — never routed to the legacy path as "nothing is applied
		// yet", and never FAILed as unreadable.
		rosterTierIs(t, sec, "WARN")
		wantSubstrings(t, "review-roster", sec, []string{
			"the roster section is in sync but the artifact bytes differ outside it (a compiler or generated-note change) — run `vh-agent-harness update`, then restart opencode",
			"applied: .opencode/config/effective-review-roster.json — 4 active of 5 registered seat(s)",
		})
		bannedSubstrings(t, "review-roster", sec, []string{"no compiled roster is applied yet", "the compiled roster on disk is unreadable", "is inconsistent"})
	})
	t.Run("an aliased compiled flag on an inconsistent roster", func(t *testing.T) {
		root := t.TempDir()
		isolateUserRoster(t)
		adoptRoster(t, root, fallbackCapLine, "")
		convergeRoster(t, root)
		editRosterArtifact(t, root, func(doc map[string]any) { seatDoc(doc, "commit-reviewer-e")["active"] = true })
		aliasRosterArtifactKey(t, root, `"compiled": true`, `"Compiled": false`)

		sec := rosterSectionOf(t, doctorRosterOut(t, root))
		rosterTierIs(t, sec, "FAIL")
		wantSubstrings(t, "review-roster", sec, []string{
			inconsistentHeadline,
			"inconsistent: active-tier leaves that are not active registered seats: ; active seats listed in no active tier: commit-reviewer-e",
		})
		bannedSubstrings(t, "review-roster", sec, []string{compiledApplied, "no compiled roster is applied yet"})
	})
}

// S1: the reference loader opens the file as UTF-8 text; an invalid byte
// sequence raises there. encoding/json would substitute U+FFFD and accept
// the document, so the reader refuses it explicitly — doctor FAILs with the
// cannot-dispatch wording, never PASSes a roster no review can read.
func TestDoctorRoster_AnInvalidUTF8ByteSequenceFails(t *testing.T) {
	root := t.TempDir()
	isolateUserRoster(t)
	adoptRoster(t, root, fallbackCapLine, "")
	convergeRoster(t, root)
	raw := readRosterBytes(t, root)
	if !bytes.Contains(raw, []byte(`"by": "`)) {
		t.Fatalf("fixture guard: the artifact carries generated.by")
	}
	edited := bytes.Replace(raw, []byte(`"by": "`), []byte("\"by\": \"\xff"), 1)
	if err := os.WriteFile(rosterArtifactPath(root), edited, 0o644); err != nil {
		t.Fatal(err)
	}

	out := doctorRosterOut(t, root)
	sec := rosterSectionOf(t, out)
	rosterTierIs(t, sec, "FAIL")
	wantSubstrings(t, "review-roster", sec, []string{
		"the compiled roster on disk is unreadable — a live review cannot dispatch it; run `vh-agent-harness update` to rewrite it, then restart opencode",
		resolver.RosterArtifactRelPath + " on disk is not a readable compiled roster: review roster: the compiled artifact is not valid JSON: it holds a byte sequence that is not UTF-8",
	})
	bannedSubstrings(t, "review-roster", sec, []string{"applied = desired", "keeps dispatching this roster"})
	drift := doctorSection(out, "managed-drift")
	wantSubstrings(t, "managed-drift", drift, []string{resolver.RosterArtifactRelPath + " on disk is not a readable compiled roster"})
	bannedSubstrings(t, "managed-drift", drift, []string{"keeps dispatching it"})
}

// S2(c): "doctor cannot read it" and "a live review cannot dispatch it" are
// two different facts. For the three refusal classes the reference loader
// ACCEPTS (Known limits in this release), a live review keeps dispatching the
// roster while doctor refuses to classify it — and the FAIL line, the stale
// context line, and the managed-drift note all say that, never "cannot
// dispatch".
func TestDoctorRoster_ReaderOnlyRefusalSaysTheLoaderKeepsDispatching(t *testing.T) {
	const rel = resolver.RosterArtifactRelPath
	cases := []struct {
		name string
		edit func(doc map[string]any)
		want string
	}{
		{"roster section at another schema version", func(doc map[string]any) {
			doc["roster"].(map[string]any)["schema_version"] = 2
		}, "review roster: the compiled artifact carries roster.schema_version 2 but this binary reads version 1"},
		{"tier name that is not a string", func(doc map[string]any) {
			tierDoc(doc, "free")["name"] = 7
		}, "the compiled artifact carries a value this reader cannot represent"},
	}
	for _, stale := range []bool{false, true} {
		for _, tc := range cases {
			state := "comparable"
			if stale {
				state = "stale"
			}
			t.Run(state+"/"+tc.name, func(t *testing.T) {
				root := t.TempDir()
				isolateUserRoster(t)
				adoptRoster(t, root, fallbackCapLine, "")
				convergeRoster(t, root)
				if stale {
					writeProfile(t, root, "profile: supervised\ncapabilities: [core/debate]\n")
				}
				editRosterArtifact(t, root, tc.edit)

				out := doctorRosterOut(t, root)
				sec := rosterSectionOf(t, out)
				rosterTierIs(t, sec, "FAIL")
				wantSubstrings(t, "review-roster", sec, []string{
					"the compiled roster on disk is one the reference loader accepts and keeps dispatching, but `doctor` refuses to classify it; run `vh-agent-harness update` to rewrite it, then restart opencode",
					rel + " on disk is a compiled roster the reference loader accepts and keeps dispatching, but `doctor` refuses to classify it: " + tc.want,
					"the reference loader accepts the document, so a live review keeps dispatching it",
				})
				bannedSubstrings(t, "review-roster", sec, []string{
					"a live review cannot dispatch it", "the compiled roster on disk is unreadable", "applied = desired",
					"no compiled roster a review can dispatch is on disk",
				})
				drift := doctorSection(out, "managed-drift")
				if stale {
					wantSubstrings(t, "review-roster", sec, []string{
						"stale: the review roster compiler is not selected for this render; a live review keeps dispatching this roster until `vh-agent-harness update` replaces the artifact with the uncompiled placeholder",
					})
					wantSubstrings(t, "managed-drift", drift, []string{
						"STALE compiled artifact",
						"a live review keeps dispatching it (" + rel + " on disk is a compiled roster the reference loader accepts and keeps dispatching, but `doctor` refuses to classify it), and `vh-agent-harness update` replaces it with the uncompiled placeholder",
					})
				} else {
					bannedSubstrings(t, "review-roster", sec, []string{"keeps dispatching this roster until", "STALE compiled artifact — capability"})
					wantSubstrings(t, "managed-drift", drift, []string{
						rel + " on disk is a compiled roster the reference loader accepts and keeps dispatching, but `doctor` refuses to classify it (",
					})
				}
				bannedSubstrings(t, "managed-drift", drift, []string{"a live review cannot dispatch it", "not a readable compiled roster"})
			})
		}
	}
}

// S2(c) on the config-refs clause: for a roster the loader keeps dispatching
// but doctor cannot classify, no seat is exempt for THAT reason — the clause
// says doctor cannot classify the roster, never that it cannot be dispatched.
// An uncompiled document this binary does not read is skipped by the loader
// like any other one, so the legacy two-file roster decides there.
func TestConfigRefs_ClassAwareClausesForReaderOnlyAndUnknownDocuments(t *testing.T) {
	const rel = resolver.RosterArtifactRelPath
	seed := func(t *testing.T) string {
		dir := writeEmptyModelFixture(t, "commit-reviewer-a", "commit-reviewer-e")
		writeRosterArtifactFixture(t, dir, false, map[string]string{
			"commit-reviewer-a": "unresolved",
			"commit-reviewer-b": "literal",
			"commit-reviewer-e": "unresolved",
		}, "commit-reviewer-e")
		return dir
	}

	t.Run("reader-only", func(t *testing.T) {
		dir := seed(t)
		editRosterArtifact(t, dir, func(doc map[string]any) {
			doc["roster"].(map[string]any)["schema_version"] = 2
		})
		r := checkConfigRefs(dir)
		if r.tier != tierWarn {
			t.Fatalf("tier = %q, want %q; detail: %s", r.tier, tierWarn, r.detail)
		}
		wantSubstrings(t, "config-refs", r.detail, []string{
			"(empty reviewer selector(s): commit-reviewer-a, commit-reviewer-e; `doctor` cannot classify the roster on disk, so no seat is exempt)",
			rel + " on disk is a compiled roster the reference loader keeps dispatching, but `doctor` refuses to classify it (review roster: the compiled artifact carries roster.schema_version 2 but this binary reads version 1",
			"so no seat counts here as inactive or as inheriting — run `vh-agent-harness update` to rewrite it, then restart opencode",
		})
		bannedSubstrings(t, "config-refs", r.detail, []string{"cannot be dispatched", "are exempt", "inherit the calling session's model", "never dispatch under the legacy two-file roster"})
	})

	t.Run("a document this reader cannot parse", func(t *testing.T) {
		dir := seed(t)
		raw, err := os.ReadFile(rosterArtifactPath(dir))
		if err != nil {
			t.Fatal(err)
		}
		// Python's json accepts the NaN literal; Go's encoding/json refuses
		// it, so neither outcome can be claimed. (Seats a and b are the
		// fixture's active seats.)
		if !bytes.Contains(raw, []byte(`"active_count": 2`)) {
			t.Fatalf("fixture guard: the artifact carries roster.active_count 2")
		}
		if err := os.WriteFile(rosterArtifactPath(dir), bytes.Replace(raw, []byte(`"active_count": 2`), []byte(`"active_count": NaN`), 1), 0o644); err != nil {
			t.Fatal(err)
		}
		r := checkConfigRefs(dir)
		wantSubstrings(t, "config-refs", r.detail, []string{
			"`doctor` cannot classify the roster on disk, so no seat is exempt)",
			rel + " on disk is not valid JSON for this reader (review roster: the compiled artifact is not valid JSON: ",
			"so `doctor` cannot say whether a live review dispatches it and counts no seat as inactive",
		})
		bannedSubstrings(t, "config-refs", r.detail, []string{"cannot be dispatched", "are exempt", "keeps dispatching"})
	})

	t.Run("an uncompiled document at an unknown roster section version takes the legacy path", func(t *testing.T) {
		dir := seed(t)
		if err := os.WriteFile(rosterArtifactPath(dir), []byte(`{"schema_version": 2, "roster": {"schema_version": 2, "compiled": false}}`+"\n"), 0o644); err != nil {
			t.Fatal(err)
		}
		r := checkConfigRefs(dir)
		wantSubstrings(t, "config-refs", r.detail, []string{
			"empty reviewer selector(s): commit-reviewer-a; a registered-but-inactive seat is exempt",
			"registered-but-inactive seat(s) commit-reviewer-e never dispatch under the legacy two-file roster, so their empty selector(s) are exempt",
		})
		bannedSubstrings(t, "config-refs", r.detail, []string{"empty reviewer selector(s): commit-reviewer-a, commit-reviewer-e", "cannot classify", "cannot be dispatched"})
	})
}

// ── fourth fix pass: the stale-path advice follows what `update` really
//    does to the artifact path; a reader-only refusal beside a membership
//    defect names both ────────────────────────────────────────────────────

// staleRosterRoot returns a converged install whose profile no longer
// selects core/review-roster while its tree was not updated since: doctor's
// STALE path (the compiler is not selected for the render) with a
// well-formed compiled artifact still on disk.
func staleRosterRoot(t *testing.T) string {
	t.Helper()
	root := t.TempDir()
	isolateUserRoster(t)
	writeRepoRoster(t, root, `{"reviewers":{"commit-reviewer-sec-audit":{}}}`+"\n")
	adoptRoster(t, root, "", "")
	convergeRoster(t, root)
	writeProfile(t, root, "profile: supervised\ncapabilities: [core/debate]\n")
	if !staleCompiledRoster(root) {
		t.Fatalf("fixture guard: the artifact must be a stale compiled roster")
	}
	return root
}

// The gate's finding (tier1_c-F1): under a DESELECTED compiler `update`
// resets only a well-formed compiled artifact (staleCompiledRoster). An
// unparseable document, a directory and an unreadable file at the path are
// inactive residue it never writes, so doctor must not prescribe `update` as
// the remedy for them. The FAIL stays; the advice becomes removal or repair
// by hand, naming the exact path, and says that `update` does not touch it —
// on the review-roster section (FAIL line and stale context line) and in the
// config-refs clause alike.
func TestDoctorRoster_StalePathNeverPrescribesAnUpdateThatLeavesTheFile(t *testing.T) {
	const rel = resolver.RosterArtifactRelPath
	const untouched = "`vh-agent-harness update` does not touch it — "
	const byHand = " by hand, then run `vh-agent-harness update`, then restart opencode"
	const staleLine = "stale: the review roster compiler is not selected for this render; no compiled roster a review can dispatch is on disk, and `vh-agent-harness update` does not write " + rel + " while the compiler is unselected"
	cases := []struct {
		name  string
		plant func(t *testing.T, root string)
		// remedy is the clause the FAIL line and the config-refs clause end with.
		remedy string
		// fileHead is the FAIL line's description of the file, up to the remedy.
		fileHead string
		// stale is the section's stale context line.
		stale string
	}{
		{"an unparseable document", func(t *testing.T, root string) {
			if err := os.WriteFile(rosterArtifactPath(root), []byte("{not json"), 0o644); err != nil {
				t.Fatal(err)
			}
		},
			untouched + "remove or repair " + rel + byHand,
			"the compiled roster on disk is unreadable — a live review cannot dispatch it; ",
			staleLine,
		},
		{"a directory at the path", func(t *testing.T, root string) { replaceArtifactWithDirectory(t, root) },
			untouched + "remove " + rel + byHand,
			rel + " is not a regular file (",
			staleLine,
		},
		{"an unreadable file", func(t *testing.T, root string) {
			if os.Geteuid() == 0 {
				t.Skip("permission bits do not restrict root; the directory case covers the non-ENOENT read error")
			}
			p := rosterArtifactPath(root)
			if err := os.Chmod(p, 0o000); err != nil {
				t.Fatal(err)
			}
			t.Cleanup(func() { _ = os.Chmod(p, 0o644) })
		},
			untouched + "restore its readability or remove " + rel + byHand,
			rel + " cannot be read (",
			staleLine,
		},
		// A document this reader cannot parse (Python's json accepts the
		// NaN literal): the dispatch claim stays unestablished, the remedy
		// does not.
		{"a document this reader cannot parse", func(t *testing.T, root string) {
			raw := readRosterBytes(t, root)
			if !bytes.Contains(raw, []byte(`"active_count": 5`)) {
				t.Fatalf("fixture guard: the artifact carries roster.active_count 5")
			}
			if err := os.WriteFile(rosterArtifactPath(root), bytes.Replace(raw, []byte(`"active_count": 5`), []byte(`"active_count": NaN`), 1), 0o644); err != nil {
				t.Fatal(err)
			}
		},
			untouched + "remove or repair " + rel + byHand,
			"the compiled roster on disk is not valid JSON for this reader — this doctor cannot say whether a live review dispatches it; ",
			"stale: the review roster compiler is not selected for this render; this doctor cannot say whether a live review dispatches the file on disk, and `vh-agent-harness update` does not write " + rel + " while the compiler is unselected",
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			root := staleRosterRoot(t)
			tc.plant(t, root)

			out := doctorRosterOut(t, root)
			sec := rosterSectionOf(t, out)
			rosterTierIs(t, sec, "FAIL")
			// The FAIL line carries the remedy and never the over-claim.
			wantSubstrings(t, "review-roster", sec, []string{tc.fileHead, tc.remedy, tc.stale, rosterRunningLine})
			bannedSubstrings(t, "review-roster", sec, []string{
				"update` to rewrite it", "update` replaces", "rewrite the compiled roster", "replaces whatever sits", "replaces the artifact",
				"STALE compiled artifact — capability",
			})
			bannedSubstrings(t, "doctor output", out, []string{"update` to rewrite it", "update` replaces"})

			// The config-refs clause (an empty reviewer selector beside the
			// broken artifact) carries the same manual remedy. A directory
			// is skipped by the loader, so the legacy clause decides there.
			if tc.name == "a directory at the path" {
				return
			}
			r := checkConfigRefs(root)
			wantSubstrings(t, "config-refs", r.detail, []string{tc.remedy})
			bannedSubstrings(t, "config-refs", r.detail, []string{"update` to rewrite it", "update` replaces"})
		})
	}
}

// The control for the test above: a WELL-FORMED compiled artifact under the
// deselected compiler is the one thing `update` resets. doctor prescribes
// `update` there, says it replaces the artifact with the uncompiled
// placeholder, and `update` clears it.
func TestDoctorRoster_StaleCompiledArtifactIsTheCaseUpdatePrescribedClears(t *testing.T) {
	const rel = resolver.RosterArtifactRelPath
	root := staleRosterRoot(t)

	out := doctorRosterOut(t, root)
	sec := rosterSectionOf(t, out)
	rosterTierIs(t, sec, "WARN")
	wantSubstrings(t, "review-roster", sec, []string{
		"STALE compiled artifact — capability core/review-roster is not selected for this render, yet " + rel + " says roster.compiled: true; run `vh-agent-harness update` to retire it, then restart opencode",
		"stale: the review roster compiler is not selected for this render; a live review keeps dispatching this roster until `vh-agent-harness update` replaces the artifact with the uncompiled placeholder (managed-drift FAILs on the same file until then)",
	})
	bannedSubstrings(t, "review-roster", sec, []string{"does not touch it", "does not write", "whatever sits"})

	// `update` does what doctor said: the artifact is reset to the
	// uncompiled placeholder and nothing at the path is compiled any more.
	before := readRosterBytes(t, root)
	if out, err := seamUpdateOut(t, root); err != nil {
		t.Fatalf("update: %v\n%s", err, out)
	}
	if bytes.Equal(readRosterBytes(t, root), before) || staleCompiledRoster(root) || readRosterArtifact(t, root).Roster.Compiled {
		t.Errorf("update must reset the well-formed stale compiled artifact to the uncompiled placeholder")
	}
	convergeRoster(t, root)
	out = doctorRosterOut(t, root)
	if strings.Contains(out, "\n  review-roster:") {
		t.Errorf("once the stale artifact is retired the section must disappear; output:\n%s", out)
	}
}

// S3: a document that breaks a reader-only rule AND the membership rule is
// one the reference loader RAISES on (validate_roster), not one it keeps
// dispatching. doctor names both rules — on the FAIL line, on the stale
// context line and on the managed-drift note alike — and never the
// reader-only "keeps dispatching" wording.
func TestDoctorRoster_ReaderOnlyRefusalBesideAMembershipDefectNamesBoth(t *testing.T) {
	const rel = resolver.RosterArtifactRelPath
	for _, stale := range []bool{false, true} {
		state := "comparable"
		if stale {
			state = "stale"
		}
		t.Run(state, func(t *testing.T) {
			root := t.TempDir()
			isolateUserRoster(t)
			// Without the fallback every active seat is bound to a selector
			// opencode.jsonc references, so config-refs reaches the roster
			// clause too.
			adoptRoster(t, root, "", "")
			convergeRoster(t, root)
			if stale {
				writeProfile(t, root, "profile: supervised\ncapabilities: [core/debate]\n")
			}
			editRosterArtifact(t, root, func(doc map[string]any) {
				doc["roster"].(map[string]any)["schema_version"] = 2
				seatDoc(doc, "commit-reviewer-a")["active"] = false
			})

			out := doctorRosterOut(t, root)
			sec := rosterSectionOf(t, out)
			rosterTierIs(t, sec, "FAIL")
			wantSubstrings(t, "review-roster", sec, []string{
				"the compiled artifact is inconsistent — its active tiers and roster.seats disagree, so the review consumers refuse to dispatch it, and this reader refuses it too; run `vh-agent-harness update` to rewrite it, then restart opencode",
				rel + " on disk is a compiled roster whose active tiers and roster.seats disagree, so the review consumers refuse to dispatch it, and which `doctor` also refuses to classify: " +
					"review roster: the compiled artifact's active tiers and roster.seats disagree (active-tier leaves that are not active registered seats: commit-reviewer-a; active seats listed in no active tier: ), " +
					"so the reference loader refuses it before any dispatch and a live review cannot dispatch it; this reader also refuses it (roster.schema_version 2 where this binary reads version 1)",
			})
			bannedSubstrings(t, "review-roster", sec, []string{
				"keeps dispatching", "refuses to classify it; run", "on disk is a compiled roster the reference loader accepts",
			})
			drift := doctorSection(out, "managed-drift")
			bannedSubstrings(t, "managed-drift", drift, []string{"keeps dispatching", "reference loader accepts and keeps dispatching"})
			if stale {
				// The document is well-formed and compiled: `update` resets it.
				wantSubstrings(t, "review-roster", sec, []string{
					"stale: the review roster compiler is not selected for this render; no compiled roster a review can dispatch is on disk, and `vh-agent-harness update` replaces the artifact with the uncompiled placeholder",
				})
				wantSubstrings(t, "managed-drift", drift, []string{
					"STALE compiled artifact",
					"a live review cannot dispatch it (" + rel + " on disk is a compiled roster whose active tiers and roster.seats disagree, so the review consumers refuse to dispatch it, and which `doctor` also refuses to classify), and `vh-agent-harness update` replaces it with the uncompiled placeholder",
				})
			} else {
				wantSubstrings(t, "managed-drift", drift, []string{
					rel + " on disk is a compiled roster whose active tiers and roster.seats disagree",
				})
			}

			// The config-refs clause names both rules too (the selectors
			// `update` seeded are still empty).
			r := checkConfigRefs(root)
			wantSubstrings(t, "config-refs", r.detail, []string{
				rel + " on disk is inconsistent (its active tiers and roster.seats disagree), so the review consumers refuse to dispatch it and no seat counts as inactive — this reader refuses it too (" +
					"review roster: the compiled artifact's active tiers and roster.seats disagree",
				"this reader also refuses it (roster.schema_version 2 where this binary reads version 1) — re-run `vh-agent-harness update`) — run `vh-agent-harness update` to rewrite it, then restart opencode",
			})
			bannedSubstrings(t, "config-refs", r.detail, []string{"keeps dispatching", "cannot classify the roster on disk"})
		})
	}
}

// A non-regular entry at the artifact path is inspected before anything is
// opened: a named pipe there (opening one blocks until a writer appears)
// never reaches os.ReadFile — in the stale predicate, in doctor's section,
// in the config-refs clause or in guide. Each call is bounded so a regression
// shows as a timeout, not as a hung test binary.
func TestRosterReaders_NeverOpenANonRegularEntry(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("Mkfifo is Unix-only")
	}
	root := t.TempDir()
	isolateUserRoster(t)
	adoptRoster(t, root, "", "")
	convergeRoster(t, root)
	p := rosterArtifactPath(root)
	if err := os.Remove(p); err != nil {
		t.Fatal(err)
	}
	if err := syscall.Mkfifo(p, 0o644); err != nil {
		t.Skipf("Mkfifo unsupported on this platform/sandbox (%v); cannot exercise a named pipe", err)
	}

	within := func(t *testing.T, what string, do func() string) string {
		t.Helper()
		done := make(chan string, 1)
		go func() { done <- do() }()
		select {
		case got := <-done:
			return got
		case <-time.After(15 * time.Second):
			t.Fatalf("%s blocked on the named pipe at the artifact path — a non-regular entry reached os.ReadFile", what)
			return ""
		}
	}

	if within(t, "staleCompiledRoster", func() string { return fmt.Sprint(staleCompiledRoster(root)) }) != "false" {
		t.Errorf("a named pipe is never a stale compiled roster")
	}
	got := within(t, "readRosterArtifactEntry", func() string {
		raw, entry, info, err := readRosterArtifactEntry(root)
		return fmt.Sprintf("%d|%s|%q|%d", entry, fileKind(info), err, len(raw))
	})
	// os.ReadFile's own wording for an entry it refuses, and no bytes read.
	want := fmt.Sprintf("%d|a named pipe|\"read %s: is a named pipe\"|0", rosterArtifactNotRegular, p)
	if got != want {
		t.Errorf("readRosterArtifactEntry = %s, want %s", got, want)
	}
	var report rosterReport
	var show bool
	within(t, "checkReviewRoster", func() string {
		report, show = checkReviewRoster(root, &managedDriftRoster{})
		return "done"
	})
	if !show || !strings.Contains(report.result.detail, resolver.RosterArtifactRelPath+" is not a regular file (") {
		t.Errorf("doctor must FAIL on the named pipe without opening it; report %+v", report.result)
	}
	if within(t, "checkConfigRefs", func() string { _ = checkConfigRefs(root); return "done" }) != "done" {
		t.Fatal("unreachable")
	}
	var step string
	var needed bool
	within(t, "reviewerModelStep", func() string {
		step, needed = reviewerModelStep(root)
		return "done"
	})
	if !needed || !strings.Contains(step, "is not a regular file (a named pipe)") {
		t.Errorf("guide must name the named pipe without opening it; step %q", step)
	}
}

// ── fifth fix pass: a symlink at the artifact path, the base remedy, the
//    compound-state headline ───────────────────────────────────────────────

// A symbolic link at the artifact path is classified the way the reference
// loader's Path.is_file() classifies it — never by "any stat error is
// absence" (a loop used to read as "artifact absent": doctor omitted the
// section and guide took the legacy path without a word, while a live review
// silently ran the legacy two-file roster and `update` failed its write):
//
//   - a link that cannot be resolved (a loop): is_file() is false on ELOOP,
//     so a live review SKIPS the path — the directory class. The section
//     FAILs with the actual stat error and the removal-by-hand remedy,
//     whether or not the compiler is selected; never "is missing";
//   - a dangling link: is_file() is false on ENOENT and nothing is there to
//     write through — genuine absence: "is missing" under a selected
//     compiler, no section at all under an unselected one.
//
// The other non-ENOENT stat errors are the unreadable-file class:
// TestDoctorRoster_SymlinkToAnInaccessibleTargetFailsAsUnreadable.
func TestDoctorRoster_SymlinkAtTheArtifactPathIsClassifiedLikeTheLoaderDoes(t *testing.T) {
	const rel = resolver.RosterArtifactRelPath
	for name, adopt := range map[string]func(t *testing.T, root string){
		"compiler selected":   func(t *testing.T, root string) { adoptRoster(t, root, "", ""); convergeRoster(t, root) },
		"compiler unselected": func(t *testing.T, root string) { seamInstallInto(t, root) },
	} {
		t.Run("a loop, "+name, func(t *testing.T) {
			root := t.TempDir()
			isolateUserRoster(t)
			adopt(t, root)
			// A link whose target is its own name is a loop. (The target is
			// resolved relative to the link's directory, so it must be the
			// bare name, never the repo-relative path.)
			replaceArtifactWithSymlink(t, root, filepath.Base(rel))
			loopErr := (&fs.PathError{Op: "stat", Path: rosterArtifactPath(root), Err: syscall.ELOOP}).Error()

			out := doctorRosterOut(t, root)
			sec := rosterSectionOf(t, out)
			rosterTierIs(t, sec, "FAIL")
			remedy := "`vh-agent-harness update` does not touch it — remove " + rel + " by hand, then run `vh-agent-harness update`, then restart opencode"
			if name == "compiler selected" {
				remedy = "`vh-agent-harness update` cannot write over it — remove " + rel + " by hand, then run `vh-agent-harness update`, then restart opencode"
			}
			wantSubstrings(t, "review-roster", sec, []string{
				rel + " is not a regular file (" + loopErr + ") — the review consumers skip it and fall back to the legacy two-file roster, so the compiled roster is NOT what a live review dispatches; " + remedy,
				rel + " on disk: " + loopErr,
				rosterRunningLine,
			})
			bannedSubstrings(t, "review-roster", sec, []string{
				"is missing", "no compiled roster is applied yet", "cannot be read (", "a live review refuses to dispatch on it",
				"update` to rewrite it", "update` replaces",
			})
			if strings.Contains(sec, "desired (a fresh compile") != (name == "compiler selected") {
				t.Errorf("the desired view is shown exactly when a fresh compile exists; section:\n%s", sec)
			}
			if name == "compiler unselected" {
				wantSubstrings(t, "review-roster", sec, []string{
					"stale: the review roster compiler is not selected for this render; no compiled roster a review can dispatch is on disk, and `vh-agent-harness update` does not write " + rel + " while the compiler is unselected",
				})
			}
		})
		t.Run("a dangling link, "+name, func(t *testing.T) {
			root := t.TempDir()
			isolateUserRoster(t)
			adopt(t, root)
			replaceArtifactWithSymlink(t, root, "no-such-roster.json")

			out := doctorRosterOut(t, root)
			if name == "compiler unselected" {
				if strings.Contains(out, "\n  review-roster:") {
					t.Errorf("a dangling link is absence: an unselected compiler prints no review-roster section;\n%s", doctorSection(out, "review-roster"))
				}
				return
			}
			sec := rosterSectionOf(t, out)
			rosterTierIs(t, sec, "WARN")
			wantSubstrings(t, "review-roster", sec, []string{
				"the review roster compiler is selected but no compiled roster is applied yet (" + rel + " is missing) — run `vh-agent-harness update`, then restart opencode",
				"not applied yet: run `vh-agent-harness update`, then restart opencode",
			})
			bannedSubstrings(t, "review-roster", sec, []string{"is not a regular file", "cannot be read (", "remove " + rel + " by hand", "restore"})
		})
	}
}

// A stat error that is neither ENOENT nor one the reference loader ignores
// (ELOOP, ENOTDIR) is a read failure, never absence: the artifact is a link
// whose target sits in a directory this process may not search, so os.Stat
// itself fails with EACCES. The reference loader's is_file() RAISES on
// EACCES — no review dispatches — so the section FAILs in the unreadable-file
// class with the actual error and the restore-or-remove remedy. The managed
// write follows the link and cannot open the target, so `update` cannot
// rewrite it. Root bypasses permission bits, so the case cannot be built
// there.
func TestDoctorRoster_SymlinkToAnInaccessibleTargetFailsAsUnreadable(t *testing.T) {
	if os.Geteuid() == 0 {
		t.Skip("permission bits do not restrict root; the loop case covers the other non-ENOENT stat error")
	}
	root := t.TempDir()
	isolateUserRoster(t)
	adoptRoster(t, root, "", "")
	convergeRoster(t, root)
	const rel = resolver.RosterArtifactRelPath
	p := rosterArtifactPath(root)
	raw, err := os.ReadFile(p)
	if err != nil {
		t.Fatal(err)
	}
	// The link's target lives in a directory of its own, outside the project:
	// only THAT directory is made unsearchable, so nothing else doctor reads
	// (the shipped base sits beside the artifact) is affected.
	outside := t.TempDir()
	target := filepath.Join(outside, "target.json")
	if err := os.WriteFile(target, raw, 0o644); err != nil {
		t.Fatal(err)
	}
	replaceArtifactWithSymlink(t, root, target)
	if err := os.Chmod(outside, 0o000); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.Chmod(outside, 0o755) })
	accErr := (&fs.PathError{Op: "stat", Path: p, Err: syscall.EACCES}).Error()

	out := doctorRosterOut(t, root)
	sec := rosterSectionOf(t, out)
	rosterTierIs(t, sec, "FAIL")
	wantSubstrings(t, "review-roster", sec, []string{
		rel + " cannot be read (" + accErr + ") — a live review refuses to dispatch on it; `vh-agent-harness update` cannot rewrite a file it cannot open — restore its readability or remove " + rel + " by hand, then run `vh-agent-harness update`, then restart opencode",
		rel + " on disk: " + accErr,
		"desired (a fresh compile on this machine; not yet applied)",
		rosterRunningLine,
	})
	bannedSubstrings(t, "review-roster", sec, []string{"is missing", "is not a regular file", "no compiled roster is applied yet", "update` to rewrite it"})
	bannedSubstrings(t, "whole doctor output", out, []string{"update` to rewrite it"})
}

// S1 (compound state): the compiler is selected, the inputs do not compile,
// AND the artifact on disk is refused. The headline is the artifact refusal
// — the file a live review stumbles on first. The clause that follows must
// not read as "run `update`" alone: `update` aborts at the compile step,
// before it writes anything, so the refused file would stay exactly where it
// is. The update advice is spoken only as the step after the input is fixed.
// A dispatchable artifact beside the same compile error (control) keeps the
// plain compile-error headline.
func TestDoctorRoster_CompoundStateNamesTheArtifactRefusalBeforeTheUpdateAdvice(t *testing.T) {
	const rel = resolver.RosterArtifactRelPath
	const roleErr = "review roster: reviewers[\"commit-reviewer-a\"].role \"no-such-role\" is not an admitted role"
	const compileErr = "compile error on this machine: " + roleErr
	const prefix = "the roster also cannot be compiled on this machine, so `vh-agent-harness update` fails before it writes anything — fix the input first; then "

	cases := []struct {
		name  string
		plant func(t *testing.T, root string)
		// head is the section's whole result line: the artifact refusal
		// first, the update advice only as the step after the input is fixed.
		head   func(root string) string
		banned []string
	}{
		{"an unparseable artifact", func(t *testing.T, root string) {
			if err := os.WriteFile(rosterArtifactPath(root), []byte("{not json\n"), 0o644); err != nil {
				t.Fatal(err)
			}
		}, func(string) string {
			return "the compiled roster on disk is unreadable — a live review cannot dispatch it; " + prefix + "run `vh-agent-harness update` to rewrite it, then restart opencode"
		}, []string{"cannot dispatch it; run `vh-agent-harness update` to rewrite it"}},
		{"a directory at the artifact path", func(t *testing.T, root string) {
			replaceArtifactWithDirectory(t, root)
		}, func(root string) string {
			return rel + " is not a regular file (read " + rosterArtifactPath(root) + ": is a directory) — the review consumers skip it and fall back to the legacy two-file roster, " +
				"so the compiled roster is NOT what a live review dispatches; " + prefix + "`vh-agent-harness update` cannot write over it — remove " + rel + " by hand, then run `vh-agent-harness update`, then restart opencode"
		}, []string{"live review dispatches; `vh-agent-harness update` cannot write over it"}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			root := t.TempDir()
			isolateUserRoster(t)
			adoptRoster(t, root, "", "")
			convergeRoster(t, root)
			writeRepoRoster(t, root, `{"reviewers":{"commit-reviewer-a":{"role":"no-such-role"}}}`+"\n")
			tc.plant(t, root)

			out := doctorRosterOut(t, root)
			sec := rosterSectionOf(t, out)
			rosterTierIs(t, sec, "FAIL")
			head := tc.head(root)
			wantSubstrings(t, "review-roster", sec, []string{"review-roster FAIL " + head, compileErr, rosterRunningLine})
			bannedSubstrings(t, "review-roster", sec, append([]string{"is missing", "no compiled roster is applied yet"}, tc.banned...))
			// The headline is the section's result line, so it comes first.
			if h, c := strings.Index(sec, head), strings.Index(sec, compileErr); h < 0 || c < 0 || h > c {
				t.Errorf("the artifact refusal must precede the compile-error line; section:\n%s", sec)
			}
			if drift := doctorSection(out, "managed-drift"); !strings.Contains(drift, "FAIL") || !strings.Contains(drift, "render staging:") {
				t.Errorf("managed-drift must FAIL on the render error; section:\n%s", drift)
			}
			// The config-refs clause prescribes a remedy for the SAME artifact
			// path and must not contradict the section: the `update` advice
			// is never spoken there as the step to take on its own.
			refs := doctorSection(out, "config-refs")
			if strings.Contains(refs, "update` to rewrite it") && !strings.Contains(refs, prefix+"run `vh-agent-harness update` to rewrite it") {
				t.Errorf("config-refs must speak the update advice only after the input is fixed; section:\n%s", refs)
			}
		})
	}

	// The clause config-refs speaks about a refused artifact carries the
	// same compound prefix as the section: the two diagnostics cannot
	// disagree about what `update` would do.
	t.Run("config-refs speaks the same compound clause", func(t *testing.T) {
		root := t.TempDir()
		isolateUserRoster(t)
		adoptRoster(t, root, "", "")
		convergeRoster(t, root)
		writeRepoRoster(t, root, `{"reviewers":{"commit-reviewer-a":{"role":"no-such-role"}}}`+"\n")
		if err := os.WriteFile(rosterArtifactPath(root), []byte("{not json\n"), 0o644); err != nil {
			t.Fatal(err)
		}

		refs := doctorSection(doctorRosterOut(t, root), "config-refs")
		wantSubstrings(t, "config-refs", refs, []string{
			"the roster on disk cannot be dispatched, so no seat is exempt)",
			rel + " on disk is not a readable compiled roster (",
			"no seat counts as inactive — " + prefix + "run `vh-agent-harness update` to rewrite it, then restart opencode",
		})
		bannedSubstrings(t, "config-refs", refs, []string{"no seat counts as inactive — run `vh-agent-harness update` to rewrite it"})
	})

	t.Run("control: a dispatchable artifact beside the compile error", func(t *testing.T) {
		root := t.TempDir()
		isolateUserRoster(t)
		adoptRoster(t, root, "", "")
		convergeRoster(t, root)
		writeRepoRoster(t, root, `{"reviewers":{"commit-reviewer-a":{"role":"no-such-role"}}}`+"\n")

		sec := rosterSectionOf(t, doctorRosterOut(t, root))
		rosterTierIs(t, sec, "FAIL")
		wantSubstrings(t, "review-roster", sec, []string{
			"the review roster cannot be compiled on this machine — " + roleErr + " (admitted: ",
			"— invalid or unreadable inputs stay errors; fix the input, then run `vh-agent-harness update`",
		})
		bannedSubstrings(t, "review-roster", sec, []string{"fails before it writes anything", "compile error on this machine"})
	})
}

// The remedy config-refs speaks for an unloadable legacy roster follows the
// entry kind at the shipped base, exactly as guide does
// (TestGuideRoster_LegacyBaseRemedyFollowsTheEntryKind). The shipped base is
// a managed file the render does NOT regenerate, so `update` never rewrites
// it — not even a regular file whose bytes are damaged — and the advice that
// says "run `update`" (rewrite, or after a by-hand step) is never given for
// it: `vh-agent-harness accept-platform <base>` is the command that restores
// the path, and a directory must be removed and an unreadable file made
// readable (or removed) before it can.
func TestConfigRefs_LegacyBaseRemedyFollowsTheEntryKind(t *testing.T) {
	const base = resolver.ShippedBaseRelPath
	restore := "`vh-agent-harness accept-platform " + base + "`"
	cases := []struct {
		name     string
		plant    func(t *testing.T, p string)
		reason   string
		remedy   string
		needsACL bool
	}{
		{"a directory at the base path", func(t *testing.T, p string) {
			if err := os.Remove(p); err != nil {
				t.Fatal(err)
			}
			if err := os.Mkdir(p, 0o755); err != nil {
				t.Fatal(err)
			}
		}, "it is not a regular file (a directory)",
			"`vh-agent-harness update` cannot write over it — remove " + base + " by hand, then run " + restore + " to restore the shipped base", false},
		{"a regular file that is not JSON", func(t *testing.T, p string) {
			if err := os.WriteFile(p, []byte("{not json\n"), 0o644); err != nil {
				t.Fatal(err)
			}
		}, "it is not valid JSON: ",
			"`vh-agent-harness update` does not rewrite it (a managed file whose bytes differ from the platform's is preserved) — run " + restore + " to restore the shipped base", false},
		{"a regular file that cannot be read", func(t *testing.T, p string) {
			if err := os.Chmod(p, 0o000); err != nil {
				t.Fatal(err)
			}
			t.Cleanup(func() { _ = os.Chmod(p, 0o644) })
		}, "it cannot be read (",
			"`vh-agent-harness update` does not rewrite a file it cannot read — restore its readability, or remove " + base + " by hand, then run " + restore + " (which has nothing to accept once the restored file already is the shipped base)", true},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if tc.needsACL && os.Geteuid() == 0 {
				t.Skip("permission bits do not restrict root")
			}
			root := t.TempDir()
			isolateUserRoster(t)
			// The seam install seeds an EMPTY selector for every shipped seat.
			seamInstallInto(t, root)
			p := filepath.Join(root, filepath.FromSlash(base))
			if _, err := os.Stat(p); err != nil {
				t.Fatalf("the seam must ship the base at %s: %v", base, err)
			}
			tc.plant(t, p)

			r := checkConfigRefs(root)
			t.Logf("config-refs:\n%s", r.detail)
			if r.tier != tierWarn {
				t.Fatalf("tier = %q, want %q; detail: %s", r.tier, tierWarn, r.detail)
			}
			wantSubstrings(t, "config-refs", r.detail, []string{
				"(empty reviewer selector(s): commit-reviewer-a, commit-reviewer-b, commit-reviewer-c, commit-reviewer-d, commit-reviewer-e; the roster on disk cannot be dispatched, so no seat is exempt)",
				"the legacy roster cannot be loaded — " + base + " (" + tc.reason,
				"the review consumers refuse to dispatch on it and no seat counts as inactive; " + tc.remedy + "; then restart opencode",
			})
			bannedSubstrings(t, "config-refs", r.detail, []string{
				"update` to rewrite it", "then run `vh-agent-harness update`", "are exempt", "a registered-but-inactive seat is exempt",
				"never dispatch under the legacy two-file roster",
			})
		})
	}
}

// A `{file:}` reference (a reviewer selector here) whose path is THERE but is
// not a readable regular file is never reported as a missing file: a stat
// error other than not-exist (a symlink loop, a permission error) and a
// non-regular entry are reported with the path and the error, and the advice
// is not a bare "run `update`" — `update` (the same operator) cannot seed
// over such an entry either. A dangling link is the not-exist case it is, and
// keeps the missing-file wording.
func TestConfigRefs_ARefThatCannotBeReadIsNotAbsence(t *testing.T) {
	const sel = ".local/config/agent-model/commit-reviewer-b"
	const advice = " — OpenCode config load will fail; `vh-agent-harness update` cannot write over such an entry — remove or repair it by hand, then run `vh-agent-harness update`"

	cases := []struct {
		name  string
		plant func(t *testing.T, p string)
		want  func(dir string) string
	}{
		{"a symlink loop at the selector", func(t *testing.T, p string) {
			symlinkAt(t, p, filepath.Base(p))
		}, func(dir string) string {
			return "1 {file:} ref(s) cannot be read (" + sel + " (stat " + filepath.Join(dir, sel) + ": too many levels of symbolic links))" + advice
		}},
		{"a directory at the selector", func(t *testing.T, p string) {
			if err := os.Mkdir(p, 0o755); err != nil {
				t.Fatal(err)
			}
		}, func(string) string {
			return "1 {file:} ref(s) cannot be read (" + sel + " (it is a directory))" + advice
		}},
		{"a selector behind an unreadable directory", func(t *testing.T, p string) {
			if os.Geteuid() == 0 {
				t.Skip("permission bits do not restrict root")
			}
			dir := filepath.Dir(p)
			if err := os.Chmod(dir, 0o000); err != nil {
				t.Fatal(err)
			}
			t.Cleanup(func() { _ = os.Chmod(dir, 0o755) })
		}, func(dir string) string {
			// Every selector sits behind that directory, so every ref is
			// reported, each with its own path and error.
			const models = ".local/config/agent-model/"
			entry := func(name string) string {
				return models + name + " (stat " + filepath.Join(dir, models, name) + ": permission denied)"
			}
			return "3 {file:} ref(s) cannot be read (" + entry("commit-reviewer-a") + "; " + entry("commit-reviewer-b") + "; " + entry("build") + ")" + advice
		}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			dir := writeEmptyModelFixture(t, "commit-reviewer-a", "commit-reviewer-b", "build")
			p := filepath.Join(dir, filepath.FromSlash(sel))
			if err := os.Remove(p); err != nil && !errors.Is(err, fs.ErrNotExist) {
				t.Fatal(err)
			}
			tc.plant(t, p)

			r := checkConfigRefs(dir)
			t.Logf("config-refs:\n%s", r.detail)
			if r.tier != tierFail {
				t.Fatalf("tier = %q, want %q; detail: %s", r.tier, tierFail, r.detail)
			}
			wantSubstrings(t, "config-refs", r.detail, []string{tc.want(dir)})
			bannedSubstrings(t, "config-refs", r.detail, []string{"point to missing files", "config load will fail; run `vh-agent-harness update`", "empty (e.g. " + sel})
		})
	}

	t.Run("control: a dangling link is the missing file it is", func(t *testing.T) {
		dir := writeEmptyModelFixture(t, "commit-reviewer-a", "commit-reviewer-b", "build")
		p := filepath.Join(dir, filepath.FromSlash(sel))
		if err := os.Remove(p); err != nil {
			t.Fatal(err)
		}
		symlinkAt(t, p, "missing-target")

		r := checkConfigRefs(dir)
		if r.tier != tierFail {
			t.Fatalf("tier = %q, want %q; detail: %s", r.tier, tierFail, r.detail)
		}
		wantSubstrings(t, "config-refs", r.detail, []string{
			"1 {file:} ref(s) point to missing files (e.g. " + sel + ") — OpenCode config load will fail; run `vh-agent-harness update`",
		})
		bannedSubstrings(t, "config-refs", r.detail, []string{"cannot be read", "cannot write over such an entry"})
	})
}
