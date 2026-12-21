package eslink

// Corpus-level gates (staged-restart spec §B): gate 3 (independent audit of
// the 50-edge ledger), gate 4 (revision/hash-bound golden pins), gate 5
// (mixed preserved-tree skew, REQUIRED), gate 6 (disaggregated counters).
//
// CURRENT PIN (as of 2026-12-21; each move is recorded in a dated paragraph
// above pinnedCorpusDigest). Its origin is the stage-4 option-2 hub-token
// normalization, operator-ratified 2026-11-09: decision record
// researches/decisions/2026-11-09-eslink-o4-stage4-normalization-option2.md;
// measured receipt researches/sources/2026-11-09-eslink-stage4-candidate-
// measurement.md @ f2c3700, candidate-2 run — which measured 61 modules, 46
// FIT and 49 edges at the time, not the numbers below:
//
//	modules 62 · FIT 48 · ledger edges 50 · L0/L1/L3 = 15/3/32
//	dynamic unknowns 5 · clean-tree broken 0
//	mixed-tree broken = 1: verify-task-registry.js → state-lib.js
//	missing collectDecisionItems
//
// The normalization (state-lib.js:5554 `i++` → `i += 1`, the file's sole
// update-op, for-update slot/value unused — behavior-identical) flips the
// hub UNKNOWN → FIT (closed, 73 named exports), recovering 19 incoming
// consumer edges L1→L3 + 3 hub-outgoing edges L0→L3; the 10 baseline L3
// edges are untouched (none touch the hub). Remaining module debt: the 14
// update-op files below (the packet §B table minus the hub).
// plugins/compaction-primitives.js was invalid JavaScript from cf56ef8
// (2026-06-27, a docs-pointer edit) until 2026-12-21: two unescaped backticks
// inside the template literal opened on line 11 (`node --check` →
// SyntaxError: missing ) after argument list). The 2026-11-08 census mis-lexed
// it FIT; this grammar reported it UNKNOWN from 2026-11-09 on, and the pins
// tolerated it as a known-unknown — no gate ever FAILED on it, so the plugin
// stayed unloadable. Repaired 2026-12-21; the module now parses FIT (two
// named exports, no import) and counts in FIT and in no unknown class.
// TestCorpusModulesParseWithNode below runs a real JavaScript parser over
// the whole corpus, so a module that is valid to this grammar but invalid to
// JavaScript fails a gate instead of being tolerated.

import (
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"io/fs"
	"os"
	"os/exec"
	"path"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
	"sync"
	"testing"

	corpus "github.com/vhqtvn/vh-agent-harness"
)

// corpusTree assembles the 62-module effective tree exactly as the G32
// corpus test and the packet harness did: core templates under
// templates/core/.opencode plus every overlay pack mirrored at .opencode/
// rendered-destination keys.
func corpusTree(t *testing.T) map[string][]byte {
	t.Helper()
	tree := map[string][]byte{}
	filesSeen := 0
	sub, err := fs.Sub(corpus.CoreFS, corpus.CoreDir)
	if err != nil {
		t.Fatal(err)
	}
	err = fs.WalkDir(sub, ".opencode", func(p string, d fs.DirEntry, err error) error {
		return corpusCollect(sub, p, p, d, err, tree, &filesSeen)
	})
	if err != nil {
		t.Fatal(err)
	}
	packs, err := fs.ReadDir(corpus.OverlaysFS, corpus.OverlaysDir)
	if err != nil {
		t.Fatal(err)
	}
	for _, pack := range packs {
		if !pack.IsDir() {
			continue
		}
		packFS, err := fs.Sub(corpus.OverlaysFS, path.Join(corpus.OverlaysDir, pack.Name()))
		if err != nil {
			t.Fatal(err)
		}
		err = fs.WalkDir(packFS, ".", func(p string, d fs.DirEntry, err error) error {
			if p == "." {
				return nil
			}
			return corpusCollect(packFS, path.Join(".opencode", p), p, d, err, tree, &filesSeen)
		})
		if err != nil {
			t.Fatal(err)
		}
	}
	if filesSeen != len(tree) {
		t.Fatalf("destination collision: %d files walked but %d distinct keys", filesSeen, len(tree))
	}
	if len(tree) != 62 {
		t.Fatalf("corpus tree = %d modules, want 62", len(tree))
	}
	return tree
}

func corpusCollect(fsys fs.FS, destKey, p string, d fs.DirEntry, err error, tree map[string][]byte, filesSeen *int) error {
	if err != nil {
		return err
	}
	if d.IsDir() {
		return nil
	}
	ext := strings.ToLower(path.Ext(p))
	if ext != ".js" && ext != ".mjs" {
		return nil
	}
	b, err := fs.ReadFile(fsys, p)
	if err != nil {
		return err
	}
	(*filesSeen)++
	tree[destKey] = b
	return nil
}

// goldenEdge is one row of the frozen reference ledger (generated file
// ledger_golden_test.go). Line/SpecLine are the importer-side source span
// of the declaring import/export (decl keyword line → specifier-string
// line) — the span columns added by the cascade-3 t1c-F1 hardening so a
// span drift (e.g. an off-by-one line recorder) fails gate 3 even when
// the edge SET is unchanged.
type goldenEdge struct {
	Type     string
	Importer string
	Provider string
	Presence bool
	Symbols  []string
	Line     int
	SpecLine int
}

func edgeKey(e goldenEdge) string {
	syms := append([]string(nil), e.Symbols...)
	sort.Strings(syms)
	return fmt.Sprintf("%s|%s|%s|%v|%s|%d-%d", e.Type, e.Importer, e.Provider, e.Presence, strings.Join(syms, ","), e.Line, e.SpecLine)
}

// --- gate 3: independent audit of the 50-edge ledger ---------------------------

func TestGate3_SuccessorLedgerMatchesReferenceAudit(t *testing.T) {
	tree := corpusTree(t)
	_, edges := EdgeLedger(tree)
	if len(edges) != len(goldenEdges) {
		t.Fatalf("successor ledger has %d edges, golden has %d", len(edges), len(goldenEdges))
	}
	got := map[string]int{}
	for _, e := range edges {
		var syms []string
		syms = append(syms, e.Symbols...)
		got[edgeKey(goldenEdge{Type: e.Type, Importer: e.Importer, Provider: e.Provider, Presence: e.Presence, Symbols: syms, Line: e.Line, SpecLine: e.SpecLine})]++
	}
	want := map[string]int{}
	for _, e := range goldenEdges {
		want[edgeKey(e)]++
	}
	for k, n := range want {
		if got[k] != n {
			t.Fatalf("edge %q: successor %d×, reference audit %d×", k, got[k], n)
		}
	}
	for k, n := range got {
		if want[k] != n {
			t.Fatalf("edge %q: successor %d×, reference audit %d× (fabricated or shifted)", k, n, want[k])
		}
	}
	// The packet §C L-join on the same ledger.
	lc := map[string]int{}
	for _, e := range edges {
		lc[e.LClass]++
	}
	if lc["L0"] != 15 || lc["L1"] != 3 || lc["L3"] != 32 {
		t.Fatalf("L-join = L0:%d L1:%d L3:%d, want 15/3/32", lc["L0"], lc["L1"], lc["L3"])
	}
}

// TestGate3_IndependentRegexCrossCheck re-derives a SUBSET of the edge set
// with a deliberately dumb, line-based regex extractor (no shared code with
// the parser) and requires the successor ledger to contain every edge it
// finds — the "S1 cannot be its own correctness oracle" arm of gate 3. The
// regex only sees single-line forms, so it under-approximates by design;
// every hit must still agree.
func TestGate3_IndependentRegexCrossCheck(t *testing.T) {
	tree := corpusTree(t)
	type rgx struct {
		importer, spec string
		symbols        []string
	}
	var found []rgx
	for mod, src := range tree {
		for _, line := range strings.Split(string(src), "\n") {
			line = strings.TrimSpace(line)
			if !strings.HasPrefix(line, "import {") {
				continue
			}
			closeIdx := strings.Index(line, "}")
			fromIdx := strings.Index(line, "from ")
			if closeIdx < 0 || fromIdx < closeIdx {
				continue
			}
			list := line[len("import {"):closeIdx]
			rest := strings.TrimSpace(line[fromIdx+len("from"):])
			if !strings.HasPrefix(rest, "\".") || !strings.HasSuffix(rest, "\";") {
				continue
			}
			spec := rest[1 : len(rest)-2]
			var syms []string
			for _, entry := range strings.Split(list, ",") {
				entry = strings.TrimSpace(entry)
				if entry == "" {
					continue
				}
				name := strings.Fields(entry)[0]
				syms = append(syms, strings.Trim(name, `"`))
			}
			found = append(found, rgx{importer: mod, spec: spec, symbols: syms})
		}
	}
	if len(found) < 10 {
		t.Fatalf("independent extractor found only %d single-line edges — suspiciously few; check the extractor", len(found))
	}
	_, edges := EdgeLedger(tree)
	have := map[string][]string{}
	for _, e := range edges {
		if e.Type != "import" {
			continue
		}
		key := e.Importer + "|" + e.Specifier
		have[key] = append(have[key], e.Symbols...)
	}
	for _, f := range found {
		key := f.importer + "|" + f.spec
		got, ok := have[key]
		if !ok {
			t.Fatalf("independent extractor found edge %s → %q; successor ledger lacks it", f.importer, f.spec)
		}
		sort.Strings(got)
		want := append([]string(nil), f.symbols...)
		sort.Strings(want)
		if strings.Join(got, ",") != strings.Join(want, ",") {
			t.Fatalf("edge %s → %q: successor symbols %v, independent %v", f.importer, f.spec, got, want)
		}
	}
}

// --- gate 4: revision/hash-bound golden pins ------------------------------------

// corpusDigest binds every pin below to the exact scanned bytes: sha256 over
// sorted (key, per-file sha256) rows. Any corpus edit (rendered or overlay)
// changes the digest and fails this test, forcing an explicit re-pin.
func corpusDigest(tree map[string][]byte) string {
	h := sha256.New()
	for _, k := range sortedKeys(tree) {
		sum := sha256.Sum256(tree[k])
		fmt.Fprintf(h, "%s\x00%s\n", k, hex.EncodeToString(sum[:]))
	}
	return hex.EncodeToString(h.Sum(nil))
}

// pinnedCorpusDigest was re-derived 2026-11-15 for the carrier-document
// fallback slice (retirement-gate carrier-doc search in state-lib.js): the
// edit is content-only — module/edge/L-join shape and the hub's 73-export
// surface re-derived IDENTICAL (61/46/15, 49/0/5, 14/3/32), so only the
// byte digest moved. Not a re-pin-to-absorb: the pin set was re-derived
// before re-pinning.
//
// Re-derived again 2026-11-15 (same day, second content-only move) for the
// pause-new-work blocklist re-audit (defer-017): the `deep-research`
// blocklist entry + re-audit comment landed in
// templates/core/.opencode/scripts/pause-new-work.js and was mirrored into
// the rendered twin by the required `make update` — comment lines and one
// array-literal string, no edges, no exports, no verdict changes; the full
// counter pin set (61/46/15, 49/0/5, 14/3/32) re-derived IDENTICAL, so only
// the byte digest moved. Same discipline: re-derived before re-pinning, not
// a re-pin-to-absorb.
//
// Re-derived again 2026-11-15 (same day, third content-only move) for the
// carrier-doc fallback unavailability threading
// (defer-carrier-fallback-unavailable-threading, b-F1/c-F1/d-F2 of the
// cascade review of 5db2741): carrierDocFallbackVerify in state-lib.js now
// threads per-candidate search unavailability into an
// {status:"unavailable", unexaminedCandidates:[...]} outcome with a
// qualified refusal note (fail-closed outcome unchanged) — new internal
// helpers (carrierDocFallbackUnavailableNote / carrierDocFallbackNote), no
// imports, no exports, no specifier changes; mirrored into the rendered
// twin by the required `make update`. The full counter pin set
// (61/46/15, 49/0/5, 14/3/32) and the hub's 73-export surface re-derived
// IDENTICAL, so only the byte digest moved. Same discipline: re-derived
// before re-pinning, not a re-pin-to-absorb.
//
// Re-derived again 2026-11-15 (same day, fourth content-only move) for the
// repair no-resurrection fix (defer-018-repair-task-resurrection-window):
// repairCoordinationTask in state-lib.js became a withLock wrapper over a
// new repairCoordinationTaskLocked body whose loads are all REQUIRED, and
// both repair-branch saves (degraded core fields + research contract) now
// route through applyCoordinationTaskUpdateLocked instead of the public
// absent-tolerant updateCoordinationTask — a card that vanished mid-repair
// is refused (`card no longer exists; repair refused`); the pre-fix
// defaults-based write was attempted but rejected by core-field validation
// (misleading `5 validation problems` diagnostic; no resurrection
// demonstrated). Pure control-flow/comment
// change: no imports, no exports, no specifier changes; mirrored into the
// rendered twin by the required `make update`. The full counter pin set
// (61/46/15, 49/0/5, 14/3/32) and the hub's 73-export surface re-derived
// IDENTICAL, so only the byte digest moved. Same discipline: re-derived
// before re-pinning, not a re-pin-to-absorb.
//
// Re-derived again 2026-11-16 (fifth content-only move) for the
// carrier-fallback hardening batch
// (defer-carrier-fallback-hardening-batch, review F1/F3/F5 + cap-truncation
// item): state-lib.js threads cap-truncation honesty through the
// carrier-doc fallback — reachableCommitsTouchingPath and
// discoverCarrierDocPaths now return {…, truncated} shapes, the shared
// walker qualifies its deterministic-miss details when the
// DECISION_RECORD_SEARCH_CAP walk stops early, and the fallback appends a
// qualified truncation/unavailable note (never the universal-absence miss
// note) when DECISION_CARRIER_DOC_PATH_CAP caps discovery — new internal
// helper (carrierDocFallbackTruncationNote), comment splits at both
// commit-carrier call sites, fail-closed refusals unchanged. No imports,
// no exports, no specifier changes; mirrored into the rendered twin by
// the required `make update`. The full counter pin set
// (61/46/15, 49/0/5, 14/3/32) and the hub's 73-export surface re-derived
// IDENTICAL, so only the byte digest moved. Same discipline: re-derived
// before re-pinning, not a re-pin-to-absorb.
// Re-derived again 2026-11-16 (sixth move; NOT content-only) for the
// repair-op deadlock fix (defer-taskcard-repair-op-deadlock): state-lib.js
// converges `staged` into COORDINATION_TASK_STATUSES (Go-side canonical
// closed set; JS read path no longer degrades the staged errata cards),
// repairDegradedCoordinationTaskCoreFields accepts the degraded-FILL
// supplement (files_in_scope/success_criteria/validation_plan) plus a
// pre-execution-class `status` payload, and a new exported
// restageCoordinationTask op owns the ready -> staged transition (the
// dedicated-op design: review/closeout whitelists stay closed). The hub's
// named-export surface moves 73 -> 74 (restageCoordinationTask) and the
// plan-state.js -> state-lib.js import edge gains the symbol (SpecLine 47
// -> 48, mirrored in ledger_golden_test.go). Module/edge/L-join counters
// re-derived IDENTICAL (61/46/15, 49/0/5, 14/3/32) — the new export is a
// hub-internal surface widening, not a new module or edge. A same-slice
// rider re-derived the byte digest once more: merged-preview validation in
// repairDegradedCoordinationTaskCoreFields is now preceded by a required
// re-load so a card that vanished mid-diagnosis surfaces the canonical
// no-resurrection refusal (absence beats invalidity — the defer-018 TOCTOU
// ordering pin) instead of a merged-preview diagnostic for a card that no
// longer exists; no imports, no exports, no specifier changes — counters
// and the hub's 74-export surface re-derived IDENTICAL. Mirrored into
// the rendered twins by the required `make update`. Same discipline:
// re-derived before re-pinning, not a re-pin-to-absorb.
// Re-derived again 2026-11-16 (seventh move; NOT content-only) for the
// review-block repairs on the restage/repair slice: the degraded-repair
// status widening is now transition-validated (ready-target runs the F3
// design-readiness gate with an f3_design_readiness payload supplement,
// staged-target requires a repo-relative staged_path supplement, and a
// verdict/execution current status is never widened back to
// draft/ready/staged), restageCoordinationTask is errata-class only
// (task_id prefix guard pre-lock + in-lock), the review op's result
// statuses are an explicit frozen ready/reported/blocked/completed/
// cancelled allowlist (staged refused; the "task_status must be one of"
// enum pre-check is preserved), the task-card schema twins gain staged +
// staged_path, and verify-task-registry.js case 10g carries an F3
// envelope for its ready-target repair. No new modules, imports,
// exports, or specifiers — counters and the hub's 74-export surface
// re-derived IDENTICAL. Mirrored into the rendered twins by the required
// `make update`. Same discipline: re-derived before re-pinning, not a
// re-pin-to-absorb.
// Re-derived again 2026-11-16 (eighth move; NOT content-only) for the
// round-2 guard-completeness fixes on the restage/repair slice: the
// degraded-repair branch refuses every explicitly-supplied target status
// outside {draft, ready, staged} independent of offender classification
// (the invalid-status-offender terminal bypass), staged -> ready now runs
// the F3 design-readiness gate (every non-ready -> ready is a BUILD-READY
// crossing; envelope-free only for genuine ready -> ready refreshes), a
// staged-target repair enforces the restage op's errata-class card-id
// requirement and ready|staged source allowlist, `blocked` joins the
// never-repair-restore verdict/execution source set, files_in_scope fills
// are file-scope-normalized before the merged preview so the validated
// F3 digest equals the persisted digest, and verify-task-registry.js case
// 10i expects the new prohibited-target refusal text. No new modules,
// imports, exports, or specifiers — counters and the hub's 74-export
// surface re-derived IDENTICAL. Mirrored into the rendered twins by the
// required `make update`. Same discipline: re-derived before re-pinning,
// not a re-pin-to-absorb.
//
// Re-derived again 2026-11-16 (ninth move; content-only) for the round-3
// normalization-laundering guard (b-F1/b-F2 on the restage/repair slice):
// state-lib.js threads the RAW stored status through the fault-tolerant
// read — a new internal helper (coordinationTaskStoredStatus: trim+lower
// fold, valid only against the closed status enum) and
// loadCoordinationTask now returns stored_status alongside the normalized
// payload — and every lifecycle check in
// repairDegradedCoordinationTaskCoreFields (execution-source refusal,
// staged-target source allowlist, F3 BUILD-READY crossing detection)
// authorizes on the STORED value with the normalized projection as the
// only fallback (stored bytes with no valid enum status, where `status`
// is itself an offending field demanding an explicit payload). Closes the
// laundering vector: normalizeCoordinationTaskRecord rewrites a stored
// `working` card with unrecoverable ownership/claim metadata to a
// projected `ready`, and pre-fix the guards authorized on that projection
// so such a card (with an independently degraded core field) could be
// repaired into staged/draft/ready or persisted as the laundered ready by
// a no-explicit-status repair. No new modules, imports, exports, or
// specifiers — counters and the hub's 74-export surface re-derived
// IDENTICAL. Mirrored into the rendered twins by the required `make
// update`. Same discipline: re-derived before re-pinning, not a
// re-pin-to-absorb.
//
// Re-derived again 2026-11-16 (tenth move; content-only) for the round-4
// restage-laundering + cross-platform staged_path guards (B-F1/B-F2 and
// C-F2 on the restage/repair slice): restageCoordinationTask now
// authorizes its ready|staged source allowlist on the STORED status
// (loaded.stored_status via coordinationTaskStoredStatus, projection as
// fallback) at BOTH guard sites — the pre-lock check and an in-lock
// re-load under the mutator — so a non-degraded stored-`working` card
// whose normalization projects `ready` is refused by name instead of
// laundered into staged; and the shared staged_path validator used by
// BOTH entry paths (restage + staged-target repair) now rejects
// Windows drive-letter and UNC absolute forms alongside the POSIX
// '/'-prefix and '..' traversal checks, because release_inject.go
// honors absolute staged_path at inject time (out-of-repo read; the
// JS side is the gate). New internal helper isNonRepoRelativeStagedPath;
// no new modules, imports, exports, or specifiers — counters and the
// hub's 74-export surface re-derived IDENTICAL. Mirrored into the
// rendered twins by the required `make update`. Same discipline:
// re-derived before re-pinning, not a re-pin-to-absorb.
//
// Re-derived again 2026-11-16 (eleventh move; content-only) for the
// round-5 operator narrowing (c-prime) of the restage/repair slice:
// the degraded-FILL supplement is REMOVED — the DEGRADED_FILL_FIELD_NAMES
// constant and the fill normalizers die, merged-preview/save no longer
// overlay files_in_scope/success_criteria/validation_plan, a DoR-field
// repair payload refuses with the standard unsupported-fields diagnostic
// (dissolving review blocker B-F1 by removal: no execution-contract
// field replacement exists, so the task-update freeze holds trivially),
// intendedTargetStatus now derives from the stored-first currentStatus
// (round-4 A-F1: the supplement slots key on the status the card
// actually carries, never the laundered projection), and the
// repo-file literal in the round-added staged_path comments is
// genericized to "the release injector" (C-F3; templates/core stays
// domain-free — the D-F2 characterization extension also surfaced and
// genericized two PRE-EXISTING repo-local comment paths in
// verify-task-registry.js). No new modules, imports, exports, or
// specifiers — counters and the hub's 74-export surface re-derived
// IDENTICAL. Mirrored into the rendered twins by the required `make
// update`. Same discipline: re-derived before re-pinning, not a
// re-pin-to-absorb.
// Re-derived again 2026-11-16 (twelfth move; content-only) for the
// staged->draft demotion guard (defer-repair-staged-source-refusal, the
// 84c1097 cascade leaf A-F1 debate-rescoped to directional): a staged
// card is release-HOLDING, so `staged` deliberately does NOT join the
// execution-source refusal set — instead a new directional guard
// immediately after that refusal block refuses ONLY staged -> draft
// (stored-first currentStatus against the effective persisted
// targetStatus, round-5 A-F1 form; staged->staged refresh and the
// F3-gated staged->ready restore stay sanctioned). Pure guard +
// comments: no new modules, imports, exports, or specifiers — counters
// and the hub's 74-export surface re-derived IDENTICAL. Mirrored into
// the rendered twin by the required make update. Same discipline:
// re-derived before re-pinning, not a re-pin-to-absorb.
//
// Re-derived again 2026-11-16 (thirteenth move; content-only) for the
// carrier-doc directory-truncation fix
// (defer-carrier-fallback-dir-truncation-note, the Region-B pair of the
// 2026-11-16 study+go chain): the directory-diagnosis early return in
// searchCommittedPathForAnchorAndHandle no longer discards walkTruncated
// — the truncationSuffix const is hoisted above the directory branch,
// the directory detail carries it, and the return keeps
// truncated: walkTruncated, so carrierDocFallbackVerify routes a
// directory-shaped candidate under a capped
// (DECISION_RECORD_SEARCH_CAP) walk into unexaminedCandidates with zero
// caller changes (qualified unavailable note naming the candidate,
// never the universal-absence miss note; fail-closed refusal
// unchanged). No new modules, imports, exports, or specifiers —
// counters and the hub's 74-export surface re-derived IDENTICAL
// (verified green against the new bytes before this comment landed).
// Mirrored into the rendered twin by the required make update. Same
// discipline: re-derived before re-pinning, not a re-pin-to-absorb.
// Re-derived again 2026-11-16 (fourteenth move; content-only) for the
// release-tag historical-M slice (task-2026-11-02t07-50-18): (a) the
// release evaluator templates/core/.opencode/scripts/check-defer-triggers.mjs
// gained a release-only `--commit <full-SHA>` input (options.commit; the
// gitShowHeadBlob/gitHeadBlobSha/gitHeadParent/gitHeadParentTree/
// gitDiffHeadRange/gitLatestTag helpers parameterized with an at anchor
// defaulting to HEAD; mainRelease validates isFullSha and re-anchors
// manifest read/sha/freshness-handshake/range-diff/release-base derivation
// at that commit; envelope carries evaluated_ref; HEAD invocations stay
// byte-identical) and (b) templates/core/.opencode/repo-configs/
// allowed-commands.js regenerated from the Go tables after "worktree" joined
// permconfig.GitMutationVerbs. No new modules, imports, exports, or
// specifiers — counters and the hub's 74-export surface re-derived
// IDENTICAL (all non-pin gates green against the new bytes before this
// comment landed). Mirrored into the rendered twins by the required make
// update. Same discipline: re-derived before re-pinning, not a
// re-pin-to-absorb.
// Re-derived again 2026-11-16 (fifteenth move; content-only, still the
// release-tag historical-M slice): the evaluator's --commit help paragraph
// was rewrapped so the pinned phrase "Release mode NEVER reads --since"
// stays on one line (tests/scripts/check-defer-triggers.test.js pins it
// verbatim; the first cut had folded it across lines). Help-text bytes
// only — no code, counters and the hub's 74-export surface re-derived
// IDENTICAL. Mirrored into the rendered twin by the required make update.
// Same discipline: re-derived before re-pinning, not a re-pin-to-absorb.
// Re-derived again 2026-11-17 (sixteenth move; content-only) for the G0c
// exit-contract fix round on the release-tag historical-M slice
// (commit-review round 1): the release evaluator's two `evaluated_ref`
// envelope sites in check-defer-triggers.mjs gained comments narrowing the
// retired "classic path byte-identical" claim to "identical classic
// anchor/error behavior with an additive evaluated_ref field" (F9) —
// comment bytes only, no code, no edges, no exports, no specifier changes.
// Mirrored into the rendered twin with the template twin kept token-true;
// counters and the hub's 74-export surface re-derived IDENTICAL (verified
// against the new bytes before this pin landed). Same discipline:
// re-derived before re-pinning, not a re-pin-to-absorb.
// Re-derived again 2026-11-24 (seventeenth move; content-only) for the
// session-progress-pilot judge-failure diagnosability fix: a failed judge
// HTTP call now carries the numeric status and, when reported, whether a
// redirect was followed, classed by its own status family (a 3xx no longer
// reads as a 4xx). The judge module gained two module-private helpers
// (httpClass / httpDetail) and the failed-assessment paths in it and in the
// plugin gained conditional object spreads. No new modules, imports,
// exports, specifiers, or import spans — the 49-row reference ledger
// matches unchanged; counters and the hub's 74-export surface re-derived
// IDENTICAL (61/46/15, 49/0/5, 14/3/32; every non-pin gate green against
// the new bytes before this pin landed). Mirrored into the rendered twins
// by the required make update. Same discipline: re-derived before
// re-pinning, not a re-pin-to-absorb.
// Re-derived again 2026-11-25 (eighteenth move; NOT content-only) for the
// task-registry lifecycle history contract slice: (1) the state-lib.js hub
// repair path now computes the persisted destination status once and
// records it on both the card and the appended task_repaired history
// event (block-bodied updater callback, no new imports or exports); (2)
// the shipped verify-task-registry.js gained one named import,
// restageCoordinationTask (own line, sorted after repoRoot), to run the
// restage contract matrix through the public route, plus history
// destination assertions (including the activate writer and the plain
// save path's task_updated event with its refused status change) and
// helper functions. Effects: the
// verify-task-registry.js → state-lib.js ledger row gained one symbol and
// its specifier moved from line 22 to line 23 (the 49-row golden ledger
// row re-pinned in the same change); no new modules, edges, exports,
// specifiers, or import spans otherwise. Counters and the hub's 74-export
// surface re-derived IDENTICAL against the new bytes before this pin
// landed (61/46/15, 49/0/5, 14/3/32, classes 5/3/15, reasons 14+1, ledger
// 49; every non-pin gate green). Mirrored into the rendered twins by the
// required make update. Same discipline: re-derived before re-pinning,
// not a re-pin-to-absorb.
// Re-derived again 2026-11-25 (nineteenth move) for the check-defer-triggers
// invocation-contract slice: the checker's permissive argument parser (which
// silently ignored unknown options, positional arguments and unknown --mode
// values, dropped a missing value, and let an option swallow a following
// option) was replaced by a validating parser plus a usage-error reporter and
// a help-text function; an unknown --mode no longer falls back to promoter
// mode. Effects: the module gained two named exports (USAGE_EXIT,
// parseCliArgs) that nothing else in the corpus imports; no new modules,
// imports, edges, specifiers, or import spans — the 49-row reference ledger
// matches unchanged; counters and the hub's 74-export surface re-derived
// IDENTICAL against the new bytes before this pin landed (61/46/15, 49/0/5,
// 14/3/32, classes 5/3/15, reasons 14+1, ledger 49; every other gate green,
// only this digest check red). Mirrored into the rendered twin by the
// required make update. Re-derived a second time after the slice's review fix
// (option recognition by the declared name set instead of a plain-object
// lookup; counters again identical) before this pin landed. Same discipline:
// re-derived before re-pinning, not a re-pin-to-absorb.
// Re-derived again 2026-11-29 (twentieth move; content-only) for the
// stored-working persistence guard slice: the state-lib.js locked write
// chokepoint (applyCoordinationTaskUpdateLocked) keeps the loaded record's
// stored_status and refuses a stored `working` card whose final normalized
// status is `ready`, before the atomic write. Block body only — no new
// modules, imports, exports, specifiers, or import spans; the 49-row
// reference ledger matches unchanged; counters and the hub's 74-export
// surface re-derived IDENTICAL against the new bytes before this pin landed
// (every non-pin gate green). Mirrored into the rendered twin by the
// required make update. Same discipline: re-derived before re-pinning, not
// a re-pin-to-absorb.
// Re-derived again 2026-11-30 (twenty-first move; content-only) for the
// stored-working refusal follow-up slice: the guard's StateError message in
// applyCoordinationTaskUpdateLocked became claim-agnostic, and the shipped
// verifier gained a plain-save atomic-refusal arm on the claim-less
// stored-working projection. Message and verifier body only — no new
// modules, imports, exports, specifiers, or import spans; the 49-row
// reference ledger matches unchanged; counters and the hub's 74-export
// surface re-derived IDENTICAL against the new bytes before this pin landed
// (61/46/15, 49/0/5, 14/3/32, classes 5/3/15, ledger 49). Mirrored into the
// rendered twin by the required make update. Same discipline: re-derived
// before re-pinning, not a re-pin-to-absorb.
//
// Re-derived again 2026-12-05 (twenty-second move; content-only) for the
// maxoutputtokens assign-model-limit slice: the chat.params plugin at
// templates/core/.opencode/plugins/maxoutputtokens.js stopped being
// ceiling-only (`current > cap → cap`, 65536) and now ASSIGNS, for a model
// its rule table matches, min(rule default 131072, model.limit.output,
// OPENCODE_EXPERIMENTAL_OUTPUT_TOKEN_MAX). It gained two named exports
// (resolveMaxOutputTokens, createChatParamsHook) and two module-private
// helpers, all built from constructs already FIT in this module — no update
// operator, no new grammar variant. Nothing else in the corpus imports the
// module: no new imports, edges, specifiers, or import spans, and the 49-row
// reference ledger matches unchanged. Counters and the hub's 74-export
// surface re-derived IDENTICAL against the new bytes before this pin landed
// (every non-pin gate green, gate 4b's raw/rendered 61/46/15, 49/0/5,
// 14/3/32 included — only this digest check red). The module header's knob
// paragraph was tightened later in the same slice (comment-only); re-derived
// a second time with the same result — every non-pin gate green, only this
// digest check red — before this final pin. Mirrored into the rendered
// twin by the required make update. Same discipline: re-derived before
// re-pinning, not a re-pin-to-absorb.
//
// Re-derived again 2026-12-06 (twenty-third move; NOT content-only — one
// module ADDED) for the zai-max-output-tokens overlay-pack slice: the
// vendor-specific output-token policy left the domain-free core plugin
// templates/core/.opencode/plugins/maxoutputtokens.js (now an inert shim
// that imports nothing and registers an empty chat.params hook) and moved
// to a NEW pack unit,
// templates/overlays/zai-max-output-tokens/plugins/maxoutputtokens-zai.js,
// rendered as .opencode/plugins/maxoutputtokens-zai.js — the 62nd module.
// The tree count moved 61 -> 62 and FIT moved 46 -> 47 (both the shim and
// the new unit parse FIT; neither uses an update operator). The new unit
// imports only node: builtins (node:fs, node:path, node:url), which are not
// ledger edges, so edges stay 49 / broken 0 / dynUnknowns 5 and the L-join
// stays 14/3/32; the 49-row reference ledger matches unchanged. Counters
// re-derived against the new bytes with a temporary probe BEFORE any pin
// was touched (62/47/15, 49/0/5, 14/3/32, fit 47 of 62, the same 14
// update-op debt files + compaction-primitives.js UNKNOWN); every non-pin
// gate green, only the tree-count, digest and count pins red. Mirrored
// into the rendered twin by the required make update. Same discipline:
// re-derived before re-pinning, not a re-pin-to-absorb.
//
// Re-derived again 2026-12-06 (twenty-fourth move; COMMENT-ONLY) for the
// same slice's review fix: the first commit review blocked on vendor-branded
// literals under templates/core — the shim header named the pack, its plugin
// and its source path. The header was rewritten in vendor-free words (the
// policy moved to an overlay pack; find it with `vh-agent-harness overlay
// list` / `vh-agent-harness guide`). The shim's code is exactly what the
// twenty-third move pinned (two named exports, no import, an empty
// chat.params hook), so nothing the linter reads moved: no new modules,
// imports, exports, specifiers, or import spans, and the 49-row reference
// ledger matches unchanged. Counters re-derived with a temporary probe
// BEFORE the pin was touched and are IDENTICAL (62/47/15, 49/0/5, 14/3/32,
// fit 47 of 62, the same 14 update-op debt files + compaction-primitives.js
// UNKNOWN); every non-pin gate green, only this digest check red. Mirrored
// into the rendered twin by the required make update. Same discipline:
// re-derived before re-pinning, not a re-pin-to-absorb.
//
// Re-derived again 2026-12-06 (twenty-fifth move; NOT content-only — one
// edge ADDED) for the git-mutation-bypass narrowing slice: the shell-guard
// plugin templates/core/.opencode/plugins/shell-guard-core.js (an update-op
// debt module, still UNKNOWN(update operator) at its line 169) now imports
// one more named symbol, GIT_READONLY_LIST_FORM_RE — the exported regex of
// the rule's new bare read-only list carve-out (`git tag -l`, `git worktree
// list`) — directly from the core rules module
// templates/core/.opencode/repo-configs/forbidden-patterns.core.js, the
// same way it already imports GIT_MUTATION_VERBS from allowed-commands.js.
// That is ONE new static import edge between two platform-managed modules
// that always render together, so the successor ledger grows 49 -> 50 and
// the L-join L0 14 -> 15 (the importer is an unparseable module, so the
// edge joins as an L0 row); L1/L3 stay 3/32. No existing row moved (the
// plugin's two older edges keep spans 47-47 and 48-48). The core rules
// module gained the two new carve-out builders and their token constants —
// constructs already FIT in this module, no update operator, no new grammar
// variant — and stays FIT. Counters re-derived against the new bytes with
// a temporary probe BEFORE any pin was touched (62/47/15, 50/0/5, 15/3/32,
// fit 47 of 62, hub 74 exports, the same 14 update-op debt files +
// compaction-primitives.js UNKNOWN; ledger delta = exactly the one appended
// row); against the previous pins the ledger, digest and rendered-counter
// gates were red (gates 3, 4 and 4b). Mirrored into the
// rendered twin by the required make update. Same discipline: re-derived
// before re-pinning, not a re-pin-to-absorb.
//
// Re-derived once more 2026-12-07, after the same slice made its exec-ro
// search carve-out a closed token grammar (a fixed option list; plain
// tokens ahead of the first quoted token; a quoted token never begins
// with a dash) and then narrowed it to grep only: the core rules module
// changed again, the plugin did not. Probe before any pin was touched:
// ledger delta EMPTY (the 50 rows and their spans are unchanged), every
// counter unchanged, only the corpus digest moved; the ledger and
// counter gates (3 and 4b) compare values the probe shows unchanged, so
// only the digest gate (4) is affected.
//
// Re-derived a last time 2026-12-07, after the same slice tightened its
// two carve-outs (the search phrase must sit inside the first quoted
// token; whitespace is space and tab only; the verb alternation moved
// above the carve-out) and restated the plugin's header comment, which
// added three lines above the plugin's imports (the update-operator
// reason now names line 172). Probe before any pin was touched
// (62/47/15, 50/0/5, 15/3/32, fit 47 of 62, hub 74 exports): every
// counter unchanged; the ledger delta is exactly the plugin's three
// import rows, each shifted by +3 (allowed-commands.js 47 -> 50,
// forbidden-patterns.js 48 -> 51, forbidden-patterns.core.js 52 -> 55)
// with symbols and providers unchanged. Only those three rows and the
// digest are re-pinned. Same discipline: re-derived before re-pinning,
// not a re-pin-to-absorb.
//
// Re-derived 2026-12-08 for the shell-guard documentation-sync slice: no
// eslink-observable change — no import, export or module was added, removed
// or rewired. The bytes that moved are comments (in the plugin, the wrapper,
// the core rules module, the project scaffold and the aggregator) and three
// string literals — the wrapper's deny-time remedy-(3) sentence in
// shell-guard.js and two lines (the escape-hatch line and the shell-guard
// line) that compaction-primitives.js injects into a compaction context.
// Probe before any pin was touched (62/47/15, 50/0/5, 15/3/32, fit 47 of
// 62, hub 74 exports): every counter unchanged; the ledger delta EMPTY —
// the plugin's three import rows keep spans 50-50, 51-51 and 55-55 and the
// rules module's import keeps 70-70; only the corpus digest moved. Only the
// digest is re-pinned. Same discipline: re-derived before re-pinning, not a
// re-pin-to-absorb.
// Re-derived 2026-12-12 for the Option O4 pinned-commit carrier contract +
// shared hardening + committedBlobAt narrow fix slice: templates/core/
// .opencode/scripts/state-lib.js replaced private treeAtRevisionContains with
// findAnchorBearingBlobPathsAtRevision (git grep -F -l -z -I, capped at
// DECISION_PINNED_BLOB_PATH_CAP = 64), enforced same-surface pinned-commit
// verification (commit message or one regular 100644/100755 committed blob),
// upgraded resolveCommitRevision / isCommitReachableFromBranches to tri-state
// (rev-parse --end-of-options + for-each-ref refs/heads excluding detached
// HEAD), added direct-boundary validation + raw CR/LF/NUL rejection in
// collectDecisionRecordStructuralErrors and verifyDecisionRecordForRetirement,
// and hardened committedBlobAt (--literal-pathspecs ls-tree -z, non-regular
// mode 120000 refusal via path_not_regular_file_blob). Pure internal logic
// and comments — lines 1–13 (imports) and all 74 named exports untouched,
// eslink FIT grammar preserved (no ++/--, no for..in/do..while). Probe before
// any pin was touched (`go test -v ./internal/eslink/...`): every non-pin gate
// (Gate 3, 4b, 5, 6 and all unit/G32 tests) GREEN — counters (62/47/15,
// 50/0/5, 15/3/32, hub 74 exports) and the 50-row reference ledger IDENTICAL;
// only this corpus digest moved. Mirrored into the rendered twins by the
// required `make update`. Same discipline: re-derived before re-pinning, not
// a re-pin-to-absorb.
// Re-derived 2026-12-13 for the Option 1 follow-up polish slice:
// templates/core/.opencode/scripts/state-lib.js added the literal argument
// "--no-color" to the git grep invocation inside
// findAnchorBearingBlobPathsAtRevision (immune to color.ui=always +
// color.grep=always ANSI escape pollution). Pure single string-literal arg
// addition inside one private function — lines 1–13 (imports) and all 74
// named exports untouched, eslink FIT grammar preserved. Probe before any
// pin was touched (`go test -v ./internal/eslink/...`): every non-pin gate
// (Gate 3, 4b, 5, 6 and all unit/G32 tests) GREEN — counters (62/47/15,
// 50/0/5, 15/3/32, hub 74 exports) and the 50-row reference ledger IDENTICAL;
// only this corpus digest moved. Mirrored into the rendered twin by the
// required `make update`. Same discipline: re-derived before re-pinning, not
// a re-pin-to-absorb.
//
// Re-derived 2026-12-21 for the compaction-primitives repair. The template
// templates/core/.opencode/plugins/compaction-primitives.js had been
// unloadable since cf56ef8 (2026-06-27): a docs-pointer edit left two
// unescaped backticks inside the template literal opened on line 11
// (`node --check` → SyntaxError: missing ) after argument list), so OpenCode
// could not load the plugin and its compaction-context block was not
// injected. The repair removes that line (the plugin does not read the file
// it pointed at) and corrects three lines of the now-reachable block: the
// exec line names the documented exec family (`exec-ro` for read-only
// inspection, `exec` for mutation or runtime); the runtime line tells the
// agent to read the project's run-shape instead of assuming a container;
// the project-specifics line allows credential NAMES, never secret VALUES.
// String content only: no import, export, module or specifier
// changed. The module moves UNKNOWN(invalid JS) → FIT (two named exports,
// `id` and `server`; zero imports), so it joins no ledger edge. Probe BEFORE
// any pin was touched (temporary test, deleted; run after each content
// change — five times in all): every non-pin gate
// GREEN — the 50-row reference ledger, the mixed-tree gate, G32 and the
// dynamic-import and open-surface classes IDENTICAL; counters 62/48/14,
// 50/0/5, 15/3/32, unsupported-syntax unknowns 14 (14 update-op + 0
// invalid-JS), module reason histogram 14 update-op + 0 other; against the
// previous pins gates 4, 4b and 6 were red on exactly those values, and
// only gate 4 moved for the final content. The module's own behavior (hook
// pushes one block) was checked with node on the rendered twin; live
// injection by a running OpenCode session is NOT verified here — it needs a
// restarted session. Mirrored into the rendered twin by the required
// make update. Same discipline: re-derived before re-pinning, not a
// re-pin-to-absorb.
const pinnedCorpusDigest = "50a19eadb7271f99dbcdb8c48806939d7192814c4507c6a01c297ecc9655efab"

// updateOpDebtFiles are the packet §B per-file table's post-normalization
// remainder: 14 modules still carrying `++`/`--` update operators (the
// table's 15 minus the hub, normalized by the ratified option-2 rewrite).
var updateOpDebtFiles = []string{
	".opencode/plugins/shell-guard-core.js",
	".opencode/plugins/shell-guard.js",
	".opencode/scripts/check-defer-triggers.mjs",
	".opencode/scripts/complexity-signal-lib.js",
	".opencode/scripts/check-s2-holds.mjs",
	".opencode/scripts/verify-f3-authoring-surfaces.js",
	".opencode/scripts/verify-no-source-tree-only-paths.js",
	".opencode/scripts/verify-release-interaction-contract.js",
	".opencode/plugins/auto-gate-live.js",
	".opencode/plugins/auto-gate-tiered.js",
	".opencode/plugins/auto-tool-gate.js",
	".opencode/plugins/session-progress.js",
	".opencode/scripts/session-progress-judge.js",
	".opencode/scripts/session-progress-policy.js",
}

func TestGate4_CorpusGoldenPins(t *testing.T) {
	tree := corpusTree(t)
	if d := corpusDigest(tree); d != pinnedCorpusDigest {
		t.Fatalf("corpus digest %s != pinned %s — the scanned bytes moved; re-derive the pin set before re-pinning (spec: never re-pin to absorb)", d, pinnedCorpusDigest)
	}

	s := Summarize(tree)
	if s.Modules != 62 || s.ModulesFit != 48 || s.ModulesUnknown != 14 {
		t.Fatalf("modules 62/48/14 pin: got %d/%d/%d", s.Modules, s.ModulesFit, s.ModulesUnknown)
	}
	if s.Edges != 50 || s.EdgesBroken != 0 || s.DynamicUnknowns != 5 {
		t.Fatalf("edges 50 / broken 0 / dynUnknowns 5 pin: got %d/%d/%d", s.Edges, s.EdgesBroken, s.DynamicUnknowns)
	}
	if s.L0Edges != 15 || s.L1Edges != 3 || s.L3Edges != 32 {
		t.Fatalf("L-join 15/3/32 pin: got %d/%d/%d", s.L0Edges, s.L1Edges, s.L3Edges)
	}

	// Per-module verdicts: the 14 update-op debt files degrade with the
	// update-op reason; the hub (state-lib.js) is post-normalization FIT —
	// closed, 74 named exports; compaction-primitives.js is FIT since the
	// 2026-12-21 repair (two named exports, no import — it must never regress
	// to invalid JS, which made the plugin unloadable); every other module is
	// FIT.
	const hub = ".opencode/scripts/state-lib.js"
	if m := Parse(hub, tree[hub]); m.Unparseable {
		t.Fatalf("%s: post-normalization hub must be FIT, got UNKNOWN(%s)", hub, m.UnparseableWhy)
	} else if len(m.NamedExports) != 74 {
		t.Fatalf("%s: post-normalization hub surface = %d export names, want 74", hub, len(m.NamedExports))
	}
	debt := map[string]bool{}
	for _, p := range updateOpDebtFiles {
		debt[p] = true
		m := Parse(p, tree[p])
		if !m.Unparseable || !strings.HasPrefix(m.UnparseableWhy, ReasonUpdateOp) {
			t.Fatalf("%s: expected UNKNOWN(%s…) at the packet-cited line, got FIT or %q", p, ReasonUpdateOp, m.UnparseableWhy)
		}
	}
	const cp = ".opencode/plugins/compaction-primitives.js"
	if m := Parse(cp, tree[cp]); m.Unparseable {
		t.Fatalf("%s: must be FIT — invalid JS makes the compaction plugin unloadable, got UNKNOWN(%s)", cp, m.UnparseableWhy)
	} else if len(m.NamedExports) != 2 || !m.NamedExports["id"] || !m.NamedExports["server"] {
		t.Fatalf("%s: plugin surface = %v, want exactly the named exports id and server", cp, m.NamedExports)
	}
	fit := 0
	for p, b := range tree {
		if debt[p] {
			continue
		}
		if m := Parse(p, b); !m.Unparseable {
			fit++
		} else {
			t.Fatalf("%s: unexpected UNKNOWN(%q) — pin set says FIT", p, m.UnparseableWhy)
		}
	}
	if fit != 48 {
		t.Fatalf("FIT modules = %d, want 48", fit)
	}
}

// --- rendered-variant corpus coverage (cascade-3 t1b-F3) ------------------------

// renderTokens mirrors the corpus's token-substitution seam, test-local:
// the real render pipeline lives in the harness binary; this test only
// needs the BYTE-LEVEL effect adopters see — every {{TOKEN}} replaced by
// a concrete value. The lint must hold identically over the rendered
// variants, not just the raw templates/ source (tokens occur only in
// comments and string literals, never in specifiers — parity is exact).
var renderTokens = map[string]string{
	"{{COORDINATOR_DIR}}": "coordinator",
	"{{PROJECT_SLUG}}":    "vh-agent-harness",
	"{{PROJECT_NAME}}":    "VH Agent Harness",
}

// tokenRe matches render-token-shaped text only ({{UPPER_CASE}}): the
// corpus legitimately carries non-token doubled braces inside strings
// (e.g. Go composite-literal examples in f3-design-readiness.js).
var tokenRe = regexp.MustCompile(`\{\{[A-Z][A-Z0-9_]*\}\}`)

func renderCorpusTree(t *testing.T, tree map[string][]byte) map[string][]byte {
	t.Helper()
	out := make(map[string][]byte, len(tree))
	replaced := 0
	for k, v := range tree {
		s := string(v)
		for tok, val := range renderTokens {
			replaced += strings.Count(s, tok)
			s = strings.ReplaceAll(s, tok, val)
		}
		if i := tokenRe.FindStringIndex(s); i != nil {
			t.Fatalf("%s: unknown render token %q — extend renderTokens", k, s[i[0]:i[1]])
		}
		out[k] = []byte(s)
	}
	if replaced == 0 {
		t.Fatalf("substitution replaced nothing — the corpus token inventory moved; re-derive renderTokens")
	}
	return out
}

// TestGate4b_RenderedVariantLintParity runs the lint over the
// token-substituted corpus (the variants adopters actually receive) and
// pins EXACT parity with the raw-template lint: identical module verdicts
// per module, identical aggregate counters (the gate-4 pin set), zero
// broken. A token ever landing inside a relative specifier or shifting
// syntax would break this parity and fail here.
func TestGate4b_RenderedVariantLintParity(t *testing.T) {
	tree := corpusTree(t)
	rendered := renderCorpusTree(t, tree)

	// Per-module verdict parity.
	for _, p := range sortedKeys(tree) {
		a := Parse(p, tree[p])
		b := Parse(p, rendered[p])
		if a.Unparseable != b.Unparseable {
			t.Fatalf("%s: verdict changed under token substitution: raw=%v rendered=%v (%s)", p, a.Unparseable, b.Unparseable, b.UnparseableWhy)
		}
	}

	// Aggregate parity: the rendered tree carries the same pins.
	raw, ren := Summarize(tree), Summarize(rendered)
	if ren.Modules != 62 || ren.ModulesFit != 48 || ren.ModulesUnknown != 14 {
		t.Fatalf("rendered modules 62/48/14 pin: got %d/%d/%d", ren.Modules, ren.ModulesFit, ren.ModulesUnknown)
	}
	if ren.Edges != 50 || ren.EdgesBroken != 0 || ren.DynamicUnknowns != 5 {
		t.Fatalf("rendered edges 50 / broken 0 / dynUnknowns 5 pin: got %d/%d/%d", ren.Edges, ren.EdgesBroken, ren.DynamicUnknowns)
	}
	if ren.L0Edges != 15 || ren.L1Edges != 3 || ren.L3Edges != 32 {
		t.Fatalf("rendered L-join 15/3/32 pin: got %d/%d/%d", ren.L0Edges, ren.L1Edges, ren.L3Edges)
	}
	if raw.Edges != ren.Edges || raw.L0Edges != ren.L0Edges || raw.L1Edges != ren.L1Edges || raw.L3Edges != ren.L3Edges {
		t.Fatalf("raw/rendered ledger divergence: %+v vs %+v", raw, ren)
	}

	// The ledger itself (with spans AND specifiers) is identical over both
	// variants — the parity key carries the raw specifier text so a token
	// landing inside a relative specifier cannot evade the check by
	// path-cleaning to the same provider (cascade-3 C5).
	_, rawEdges := EdgeLedger(tree)
	_, renEdges := EdgeLedger(rendered)
	if len(rawEdges) != len(renEdges) {
		t.Fatalf("ledger size changed under substitution: %d vs %d", len(rawEdges), len(renEdges))
	}
	edgeParityKey := func(e EdgeRecord) string {
		syms := append([]string(nil), e.Symbols...)
		sort.Strings(syms)
		return fmt.Sprintf("%s|%s|%q|%s|%v|%s|%d-%d", e.Type, e.Importer, e.Specifier, e.Provider, e.Presence, strings.Join(syms, ","), e.Line, e.SpecLine)
	}
	rawKeys := map[string]int{}
	for _, e := range rawEdges {
		rawKeys[edgeParityKey(e)]++
	}
	for _, e := range renEdges {
		k := edgeParityKey(e)
		rawKeys[k]--
		if rawKeys[k] < 0 {
			t.Fatalf("rendered ledger carries an edge the raw tree lacks: %s", k)
		}
	}
	for k, n := range rawKeys {
		if n != 0 {
			t.Fatalf("raw ledger carries an edge the rendered tree lacks: %s (%d)", k, n)
		}
	}
}

// --- gate 5: mixed preserved-tree skew (REQUIRED) -------------------------------

// TestGate5_MixedTreeSkewRequired reproduces the packet §E mixed-tree method
// (runmixed.sh: current corpus with the hub preserved at an older base) as
// the packet's demonstrated adopter-representable skew: the pre-cccf1b0
// hub lacked `collectDecisionItems` (git log -S: added by cccf1b0), and the
// pre-trilogy hub was fully conformant (0 update ops, packet §E era table),
// so an adopter preserving state-lib.js at that base presents a CLOSED
// surface missing exactly the symbol verify-task-registry.js requires. The
// successor must fire L3 enforcement: broken=1 on exactly that edge.
//
// The older hub is DERIVED from the current bytes by one era-representable
// surgery: remove the collectDecisionItems export (both export-list
// entries — the pre-cccf1b0 surface). The current hub is already
// 0-update-op conformant at the fnv1a loop (the ratified option-2
// normalization rewrote L5554 `i++` → `i += 1`), so the derived older hub
// keeps the pre-trilogy conformance BY CONSTRUCTION — the normalized anchor
// is asserted, not re-derived. The LITERAL b788b43^ blob (68 exports, FIT)
// was additionally run during development via the packet's runmixed.sh
// method and produced the identical broken=1 (receipt in the S1′ closeout;
// the blob is packet-local and not committable; the optional literal-blob
// receipt test below still exercises it when the packet is present).
func TestGate5_MixedTreeSkewRequired(t *testing.T) {
	tree := corpusTree(t)
	const hub = ".opencode/scripts/state-lib.js"
	cur := string(tree[hub])
	const exportLine = "    collectDecisionItems,\n"
	if n := strings.Count(cur, exportLine); n != 2 {
		t.Fatalf("hub export-list shape moved: %d occurrences of the export line, want 2 — re-derive the skew fixture", n)
	}
	older := strings.ReplaceAll(cur, exportLine, "")
	const normLine = "    for (let i = 0; i < s.length; i += 1) {\n"
	if strings.Count(older, normLine) != 1 {
		t.Fatalf("hub normalized fnv1a anchor moved; re-derive the skew fixture")
	}
	tree[hub] = []byte(older)

	// The preserved hub itself stays conformant with a CLOSED surface.
	m := Parse(hub, tree[hub])
	if m.Unparseable {
		t.Fatalf("preserved hub must parse FIT, got UNKNOWN(%s)", m.UnparseableWhy)
	}
	if m.NamedExports["collectDecisionItems"] {
		t.Fatalf("derived pre-cccf1b0 hub must NOT export collectDecisionItems")
	}

	r := Scan(tree)
	if len(r.Broken) != 1 {
		t.Fatalf("mixed-tree skew must produce EXACTLY broken=1, got %d: %+v / %+v", len(r.Broken), r.Broken, r.Unknown)
	}
	b := r.Broken[0]
	if b.Importer != ".opencode/scripts/verify-task-registry.js" ||
		b.Provider != hub ||
		b.Symbol != "collectDecisionItems" {
		t.Fatalf("broken edge mismatch: %+v", b)
	}
	if !strings.Contains(b.Reason, "surface closed, so the absence is proven") {
		t.Fatalf("broken verdict must cite proven absence: %+v", b)
	}
	// U6: the scan never refuses — it produced a full report.
	if r.Modules != 62 {
		t.Fatalf("mixed tree modules = %d, want 62", r.Modules)
	}
}

// TestGate5_LiteralPretrilogyBlobReceipt exercises the packet §E method on
// the LITERAL b788b43^ state-lib bytes (runmixed.sh: byte-replacement of the
// hub) whenever the conformance packet's historical blob is present — the
// dev-environment receipt backing the derived required test above. The blob
// is packet-local (tmp/eslink-o4-conformance-packet/hist/pretrilogy/) and
// not committable; in trees without the packet this test skips rather than
// fabricate coverage.
func TestGate5_LiteralPretrilogyBlobReceipt(t *testing.T) {
	const blobPath = "../../tmp/eslink-o4-conformance-packet/hist/pretrilogy/templates__core__.opencode__scripts__state-lib.js"
	blob, err := os.ReadFile(blobPath)
	if err != nil {
		t.Skipf("literal pretrilogy blob not present (%s) — derived required test above carries the gate", blobPath)
	}
	tree := corpusTree(t)
	const hub = ".opencode/scripts/state-lib.js"
	tree[hub] = blob

	m := Parse(hub, blob)
	if m.Unparseable {
		t.Fatalf("literal b788b43^ hub must parse FIT, got UNKNOWN(%s)", m.UnparseableWhy)
	}
	if len(m.NamedExports) != 68 {
		t.Fatalf("pretrilogy hub surface = %d export names, want the packet's 68", len(m.NamedExports))
	}
	r := Scan(tree)
	if len(r.Broken) != 1 {
		t.Fatalf("literal-blob mixed tree must produce EXACTLY broken=1, got %d: %+v / %+v", len(r.Broken), r.Broken, r.Unknown)
	}
	b := r.Broken[0]
	if b.Importer != ".opencode/scripts/verify-task-registry.js" ||
		b.Provider != hub ||
		b.Symbol != "collectDecisionItems" {
		t.Fatalf("broken edge mismatch: %+v", b)
	}
}

// --- gate 6: disaggregated reporting ---------------------------------------------

func TestGate6_DisaggregatedCounters(t *testing.T) {
	tree := corpusTree(t)
	s := Summarize(tree)

	// The three unknown classes are reported SEPARATELY, never blended.
	if s.UnknownByClass[ClassDynamicImport] != 5 {
		t.Fatalf("dynamic-import unknowns = %d, want 5 (the 5-pin class)", s.UnknownByClass[ClassDynamicImport])
	}
	if s.UnknownByClass[ClassUnsupportedSyntax] != 14 {
		t.Fatalf("unsupported-syntax unknowns = %d, want 14 (14 update-op + 0 invalid-JS modules)", s.UnknownByClass[ClassUnsupportedSyntax])
	}
	if s.UnknownByClass[ClassOpenSurface] != 3 {
		t.Fatalf("open-surface unknowns = %d, want 3 (the remaining L1 edges: shell-guard/eval.js → shell-guard-core + the two complexity-signal-lib consumers)", s.UnknownByClass[ClassOpenSurface])
	}
	if s.DynamicUnknowns != s.UnknownByClass[ClassDynamicImport] {
		t.Fatalf("DynamicUnknowns (%d) must equal the dynamic class counter (%d)", s.DynamicUnknowns, s.UnknownByClass[ClassDynamicImport])
	}
	// Closed obligations are their own counter (L3), never folded into
	// unknowns or edges totals.
	if s.L3Edges != 32 {
		t.Fatalf("closed obligations (L3) = %d, want 32", s.L3Edges)
	}
	if s.L0Edges+s.L1Edges+s.L3Edges != s.Edges {
		t.Fatalf("L0+L1+L3 (%d) must equal the ledger edge count (%d)", s.L0Edges+s.L1Edges+s.L3Edges, s.Edges)
	}
	// Module-level reason histogram: 14 update-op reasons (one per debt
	// file, line-numbered) + 0 other (compaction-primitives.js is FIT since
	// the 2026-12-21 repair).
	updateReasons, otherReasons := 0, 0
	for why, n := range s.UnknownReasons {
		if strings.HasPrefix(why, ReasonUpdateOp) {
			updateReasons += n
		} else {
			otherReasons += n
		}
	}
	if updateReasons != 14 || otherReasons != 0 {
		t.Fatalf("module reason histogram = %d update-op + %d other, want 14 + 0", updateReasons, otherReasons)
	}
}

// --- gate 7: the real JavaScript parser over the whole corpus -------------------

// TestCorpusModulesParseWithNode runs `node --check` over every module of the
// effective corpus tree, raw templates and token-rendered variants alike.
//
// Why a second parser: the frozen eslink grammar is a link checker, not a
// JavaScript parser. plugins/compaction-primitives.js failed to parse from
// 2026-06-27 (two unescaped backticks inside a template literal) while the
// gates only ever reported it — as a mis-lexed FIT in the 2026-11-08 census,
// then as a tolerated UNKNOWN in this grammar's pins — so no gate FAILED and
// the compaction plugin stayed unloadable. A module that is valid to the
// frozen grammar but invalid to JavaScript fails here, with the parser's own
// message.
//
// Scope — parse validity ONLY. It makes no link, export or behavior claim
// (the other gates own those). Each variant tree is written under its own
// `package.json` with `"type": "module"`, mirroring the shipped
// `.opencode/package.json`, so the check does not depend on Node's
// module-syntax detection (default only from 22.7; CI also runs 18.17.1).
// Skips — never fails — when no `node` is on PATH. That is deliberately
// weaker than make test-js, which requires Node; CI installs Node on every
// leg, so nothing hides there.
func TestCorpusModulesParseWithNode(t *testing.T) {
	node, err := exec.LookPath("node")
	if err != nil {
		t.Skipf("node not on PATH — the JavaScript parser sweep cannot run (%v)", err)
	}
	raw := corpusTree(t)
	rendered := renderCorpusTree(t, raw)
	dir := t.TempDir()
	for _, variant := range []string{"raw", "rendered"} {
		if err := os.MkdirAll(filepath.Join(dir, variant), 0o755); err != nil {
			t.Fatalf("mkdir %s: %v", variant, err)
		}
		if err := os.WriteFile(filepath.Join(dir, variant, "package.json"), []byte("{\"type\":\"module\"}\n"), 0o644); err != nil {
			t.Fatalf("write %s/package.json: %v", variant, err)
		}
	}
	type job struct{ variant, path string }
	type failure struct{ variant, path, msg string }
	jobs := make(chan job)
	failures := make(chan failure, 2*len(raw))
	var wg sync.WaitGroup
	for w := 0; w < 8; w++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for j := range jobs {
				abs := filepath.Join(dir, j.variant, filepath.FromSlash(j.path))
				if err := os.MkdirAll(filepath.Dir(abs), 0o755); err != nil {
					failures <- failure{j.variant, j.path, err.Error()}
					continue
				}
				src := raw[j.path]
				if j.variant == "rendered" {
					src = rendered[j.path]
				}
				if err := os.WriteFile(abs, src, 0o644); err != nil {
					failures <- failure{j.variant, j.path, err.Error()}
					continue
				}
				out, err := exec.Command(node, "--check", abs).CombinedOutput()
				if err != nil {
					failures <- failure{j.variant, j.path, strings.TrimSpace(string(out))}
				}
			}
		}()
	}
	for _, p := range sortedKeys(raw) {
		jobs <- job{"raw", p}
		jobs <- job{"rendered", p}
	}
	close(jobs)
	wg.Wait()
	close(failures)
	for f := range failures {
		t.Errorf("%s %s: node --check failed:\n%s", f.variant, f.path, f.msg)
	}
}
