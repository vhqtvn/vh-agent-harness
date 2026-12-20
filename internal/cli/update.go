package cli

import (
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"

	"github.com/spf13/cobra"

	corpus "github.com/vhqtvn/vh-agent-harness"
	"github.com/vhqtvn/vh-agent-harness/internal/lineage"
	"github.com/vhqtvn/vh-agent-harness/internal/ownership"
	"github.com/vhqtvn/vh-agent-harness/internal/renderstate"
	"github.com/vhqtvn/vh-agent-harness/internal/runshape"
	"github.com/vhqtvn/vh-agent-harness/internal/safewrite"
	"github.com/vhqtvn/vh-agent-harness/internal/substrate"
)

// updateCmd is the SEAM update path (Slice 2). It re-renders the embedded core
// corpus into the existing target tree and lets the seam reconcile per-class:
//
//   - platform_managed files are refreshed to the current platform bytes;
//   - project_owned files present on disk are preserved byte-for-byte (never
//     clobbered); absent owned files are seeded once;
//   - platform_armed files are schema-reconciled (clean merge applied) or, when
//     the platform and project disagree in a way the schema cannot auto-resolve,
//     left untouched and reported as a structured proposal.
//
// This replaces the legacy read-only "version mismatch" status check. There is
// no "out of date" concept any more: update always reconciles the tree to the
// current platform template the binary carries. The legacy manifest path
// (loadManifest / drift.Compute) is unchanged for render/upgrade/uninstall/
// preflight; manifest convergence is a later slice.
var updateCmd = &cobra.Command{
	Use:           "update",
	Short:         "Re-render and reconcile the harness in the current project (seam apply)",
	SilenceUsage:  true,
	SilenceErrors: true,
	Long: `Re-render the embedded core corpus and reconcile the installed harness.

Runs the seam apply against the existing target tree:
  - managed files refreshed to current platform bytes
  - owned files preserved byte-for-byte when present
  - armed files (vh-harness-profile.yml) schema-reconciled

Answers are taken from the existing lineage record when present (so a re-render
is faithful to the original install), or default to the cwd basename otherwise.
When an armed file has a needs-decision conflict, the project instance is left
untouched and a structured proposal is printed.

This is the seam update path. It does NOT touch the legacy manifest model
(.opencode/harness-manifest.json).

Interactive guard: when the target is not an initialized harness project (no
.vh-agent-harness/vh-harness-profile.yml) and stdin is a TTY, update asks for a
yes/no confirmation before scaffolding managed files there — so a hand-run
update in the wrong directory cannot install dust by accident. The prompt is
bypassed automatically when stdin is not a TTY (piped/redirected input, agents,
CI; 'make update' and '/harness' only when their stdin is non-interactive), and
can be skipped with --force (-f) or RUN_FROM_AGENT=1. An interactive 'make
update' in a terminal still has a TTY and still prompts. --dry-run never prompts
(it writes nothing).

Stale-corpus guard (dev/dogfood only): in a source checkout — a target carrying
BOTH corpus.go AND templates/core/ — a live update REFUSES when the binary's
embedded corpus DIFFERS from the checkout's templates/core, since re-rendering
would silently overwrite rendered files with the binary's corpus instead of the
source tree's. Recovery is 'make update' (the Makefile target rebuilds first);
--allow-stale-corpus overrides (it is NOT --force). --dry-run warns and proceeds
(writes nothing). Targets missing either marker (every consumer) are completely
unaffected.`,
	Args: cobra.NoArgs,
	RunE: runUpdate,
}

// updateTargetFlag lets tests/CI point update at a target other than cwd.
var updateTargetFlag string
var updateDryRun bool
var updateForce bool
var updatePruneOrphans bool

// updateAllowStaleCorpus is the explicit override for the dogfood-local
// staleness guard. It is intentionally NOT aliased to --force (-f): --force
// already means bypassing the uninitialized-target confirmation guard, a
// separate concern. A source checkout whose templates/core differs from the
// binary's embedded corpus is a different hazard (silently overwriting newer
// renders with older bytes), so it gets its own explicit opt-in.
var updateAllowStaleCorpus bool

// updateAllowBrokenCohort is the one-shot escape for the pre-write
// cohort-link refusal (O4 Slice 2): when the eslink preflight proves a broken
// import/export link touching a platform-managed file, update refuses with
// ZERO writes; this flag prints ALL diagnostics as WARN and proceeds. It is
// never persisted (no lineage/profile/state write) and never suppresses the
// doctor cohort-links check #28 finding.
var updateAllowBrokenCohort bool

// The uninitialized-target confirmation guard (interactive-only pre-flight gate)
// is wired through two injectable seams so unit tests can drive both the
// prompt-fires path and every bypass path without a real TTY or os.Stdin:
//
//   - updateStdinIsTTY reports whether stdin looks interactive. The default uses
//     a stdlib-only os.Stdin.Stat() check (no isatty dependency); tests override
//     it to force the interactive or non-interactive branch.
//   - updateConfirm prints the warning + reads a yes/no answer. The default
//     reads from os.Stdin; tests override it to simulate accept/decline and to
//     assert the prompt was (or was not) reached.
//
// Both mirror the existing updateTargetFlag/updateDryRun/updateForce package
// vars. The prompt is bypassed automatically whenever stdin is not a TTY
// (agents, CI, piped input, and `make update` / `/harness` run non-interactively;
// an interactive `make update` in a terminal still has a TTY and still prompts).
// --force, RUN_FROM_AGENT=1, and --dry-run also bypass.
var updateStdinIsTTY = func() bool {
	info, err := os.Stdin.Stat()
	if err != nil {
		return false
	}
	return (info.Mode() & os.ModeCharDevice) != 0
}

var updateConfirm = defaultUpdateConfirm

func init() {
	updateCmd.Flags().StringVarP(&updateTargetFlag, "target", "o", "",
		"target directory (default: current directory)")
	updateCmd.Flags().BoolVar(&updateDryRun, "dry-run", false,
		"preview the per-file plan without writing anything")
	updateCmd.Flags().BoolVarP(&updateForce, "force", "f", false,
		"bypass the uninitialized-target confirmation prompt")
	updateCmd.Flags().BoolVar(&updatePruneOrphans, "prune-orphans", false,
		"delete byte-identical orphan rendered files whose overlay source was removed (refuses hand-edited or project-owned ones; composes with --dry-run)")
	updateCmd.Flags().BoolVar(&updateAllowStaleCorpus, "allow-stale-corpus", false,
		"proceed even when the binary's embedded corpus differs from the checkout's templates/core (may overwrite rendered files using a differing corpus; prefer 'make update' which rebuilds the binary first)")
	updateCmd.Flags().BoolVar(&updateAllowBrokenCohort, "allow-broken-cohort", false,
		"proceed despite proven cohort-link breakage touching platform-managed files (all diagnostics printed as warnings; one-shot, not persisted; doctor still reports)")
}

func runUpdate(cmd *cobra.Command, _ []string) (err error) {
	// A rejected seam apply (e.g. an ownership downgrade) is a genuine runtime
	// error; update runs with SilenceErrors:true so Cobra prints nothing, which
	// would otherwise produce a bare non-zero exit. Surface the reason to stderr
	// exactly once before returning. errSilent (never returned here today) is
	// skipped by reportRunErrToStderr.
	defer func() { reportRunErrToStderr(cmd, err) }()

	out := cmd.OutOrStdout()

	target := updateTargetFlag
	if target == "" {
		cwd, err := os.Getwd()
		if err != nil {
			return fmt.Errorf("getcwd: %w", err)
		}
		target = cwd
	}
	abs, err := filepath.Abs(target)
	if err != nil {
		return fmt.Errorf("resolve target: %w", err)
	}

	// Stale-embed freshness guard (dogfood-local). In a positively-identified
	// source checkout (corpus.go + templates/core at abs), a live update
	// re-renders from the binary's embedded corpus — which may be older than
	// the checkout's templates/core (a binary built before a templates/core
	// edit). That silently overwrites newer in-tree .opencode/ renders with
	// older bytes, and doctor cannot detect the revert (it re-renders from the
	// SAME embedded corpus and byte-compares). When the embedded corpus
	// DIFFERS from the on-disk templates/core, refuse a LIVE update and point
	// at `make update` (the Makefile target rebuilds the binary first so the
	// embedded corpus matches the tree). --allow-stale-corpus overrides;
	// --dry-run warns prominently and proceeds (it writes nothing, but the
	// preview represents the BINARY's corpus, not a rebuilt one). Consumers
	// (no corpus.go + templates/core) hit freshnessNotApplicable and see no
	// new behavior — the decisive consumer-safety property. This runs BEFORE
	// the uninitialized-target guard and before seamApply so a refuse never
	// reaches a write.
	if fr := checkCorpusFreshness(abs); fr.status == freshnessDiffers || fr.status == freshnessError {
		verb := "differs from"
		if fr.status == freshnessError {
			verb = "could not be compared against"
		}
		switch {
		case updateAllowStaleCorpus && updateDryRun:
			// --allow-stale-corpus + --dry-run combo: dry-run writes nothing, so
			// the live override's "proceeding ... rendered files will reflect"
			// wording would be misleading (no render, no write). State plainly
			// that this is a no-write preview, then reuse the same binary-corpus
			// caveat the bare --dry-run branch emits. The override is honored
			// (we do not refuse), but no "proceeding" claim is made.
			fmt.Fprintf(out, "update: --allow-stale-corpus + --dry-run: previewing only — no files will be written (dry-run), even though the embedded corpus %s the checkout's templates/core.\n", verb)
			fmt.Fprintln(out, "update: warning: this preview represents the BINARY's embedded corpus, NOT what a rebuilt binary would render. Run `make update` (the Makefile target rebuilds first) to render from current source.")
		case updateAllowStaleCorpus:
			fmt.Fprintf(out, "update: --allow-stale-corpus: proceeding although the embedded corpus %s the checkout's templates/core — rendered files will reflect the BINARY's embedded corpus, NOT a rebuilt one.\n", verb)
		case updateDryRun:
			// Dry-run writes nothing; warn prominently and proceed so the
			// operator can still preview what the current binary would render.
			fmt.Fprintf(out, "update: warning: embedded corpus %s on-disk templates/core (%s).\n", verb, filepath.Join(abs, corpus.CoreDir))
			fmt.Fprintln(out, "update: warning: this preview represents the BINARY's embedded corpus, NOT what a rebuilt binary would render. Run `make update` (the Makefile target rebuilds first) to render from current source.")
		default:
			return fmt.Errorf("update: refusing to run in a source checkout whose templates/core %s the binary's embedded corpus\n"+
				"  (a live update would re-render from the BINARY's embedded corpus, which differs from the checkout's\n"+
				"   templates/core, silently overwriting rendered files to match the binary rather than the source tree;\n"+
				"   doctor cannot detect the revert — it re-renders from the same embedded corpus)\n"+
				"  reason: %s\n"+
				"  recovery: run `make update` (rebuilds the binary first so the embedded corpus matches the tree)\n"+
				"  override: --allow-stale-corpus (proceed knowing rendered files may reflect a differing corpus)",
				verb, fr.detail)
		}
	}

	// Uninitialized-target confirmation guard (interactive-only pre-flight gate).
	// `update` deliberately adopts any tree it is pointed at, so a hand-run
	// `update` in the wrong directory would scaffold managed files ("dust") that
	// then have to be removed by hand. When the target carries no harness profile
	// AND the call is interactive AND nothing bypasses the prompt, require an
	// explicit yes/no before adopting the tree. The profile is the authoritative
	// "this is a harness project" signal; a lineage file without a profile is
	// still treated as uninitialized here (the existing unreadable-lineage warn
	// below is unchanged). --dry-run writes nothing, so it is safe to run
	// anywhere and never prompts. On decline, nothing is written and update
	// returns successfully (exit 0).
	if !updateDryRun && !updateForce && !envTruthy("RUN_FROM_AGENT") &&
		updateStdinIsTTY() && !harnessProfileExists(abs) {
		if !updateConfirm(out, abs) {
			fmt.Fprintln(out, "No changes made.")
			return nil
		}
	}

	_, _, err = executeRepoUpdate(repoUpdateOptions{
		Target:            abs,
		Out:               out,
		DryRun:            updateDryRun,
		AllowBrokenCohort: updateAllowBrokenCohort,
		PruneOrphans:      updatePruneOrphans,
	})
	return err
}

// repoUpdateOptions carries the per-target inputs of the shared update path
// (executeRepoUpdate). `update` fills it from its flags after its own guards
// (target resolution, the stale-corpus guard, the uninitialized-target
// confirmation) have run; `fleet` fills it per allowlisted repository after
// its compatibility check, so both verbs render through the SAME code.
type repoUpdateOptions struct {
	// Target is the ABSOLUTE directory of the harness project.
	Target string
	// Out receives the command's report. The update path's own warnings stay
	// on os.Stderr and are not routed through Out.
	Out io.Writer
	// CohortDiagOut receives the cohort-link preflight diagnostic (nil:
	// os.Stderr, where the update path writes it itself). The fleet captures
	// it so it can classify a would-refuse repository.
	CohortDiagOut io.Writer
	// DryRun previews the per-file plan without writing anything.
	DryRun bool
	// AllowBrokenCohort proceeds despite proven cohort-link breakage.
	AllowBrokenCohort bool
	// PruneOrphans deletes byte-identical orphan rendered files whose overlay
	// source was removed (composes with DryRun).
	PruneOrphans bool
}

// executeRepoUpdate is the per-target body of `update`: recover the install
// render answers from lineage, run the seam apply (dry-run or live) and print
// the report. It holds no target resolution and no interactive guard — those
// belong to runUpdate — so a caller that has already validated its target
// (the fleet runner) can drive exactly the same apply that
// `vh-agent-harness update --target <repo>` runs.
//
// The returned report is valid only when the returned error is nil OR the
// error was raised after the seam's live writes began: in that case the report
// is the seam's PARTIAL report (nil before any write), carrying the write state
// of every path the apply reached, and a caller accounting for live bytes (the
// fleet) reads it as such. The second return value lists the paths the update
// path writes AFTER the seam apply — the always-on context documents it
// materialized, plus the deterministic side-effect paths of updatePostApplyPaths
// — and is populated on the error path too: a caller accounting for live bytes
// (the fleet) must see what may have landed before a failure. Paths in it that
// were not written simply compare equal against a pre-apply snapshot.
//
// On a dry-run nothing is written, and the second return value is another
// thing there: the agent-model selectors the live run would seed and that are
// absent (selectorsApplyWouldSeed) — the one write after the seam's managed
// apply that a preview can account for without running its writer. The
// composed AGENTS.md and the context documents are NOT predicted: their bytes
// are derived only by the live run. The selectors are computed and returned,
// never printed: `update --dry-run` ignores them and prints what it always
// did.
func executeRepoUpdate(opts repoUpdateOptions) (*substrate.ApplyReport, []string, error) {
	out := opts.Out
	abs := opts.Target

	// Project-input inspection, before anything is read by a plain read and
	// before any other line is printed: the three project-owned inputs the
	// update path reads (the mission source, the docs overrides, the project
	// config) refuse the run when one holds an entry that is not a regular
	// file — for the live run and the dry-run preview alike, with nothing
	// written. Two of them are read again after the live writes have landed,
	// so this is the only point at which the refusal keeps the tree unchanged.
	// The apply carries the same inspection (seamApply) for the routes that
	// do not pass through here.
	if ierr := refuseNonRegularProjectInputs(abs); ierr != nil {
		return nil, nil, fmt.Errorf("update: refusing to run: %w", ierr)
	}

	post, _ := updatePostApplyPaths(abs)

	// Recover the install-identity render answers from lineage so the re-render
	// is faithful to the original install (project_name/slug the operator chose).
	// A missing lineage means the project was never seam-installed; fall back to
	// defaults rather than refusing, so `update` can also adopt a pre-seam tree.
	// An unreadable lineage is warned but not fatal (proceed with defaults).
	answers := installRenderAnswers(abs)
	if _, lerr := lineage.ReadNoFollow(abs); lerr != nil {
		fmt.Fprintf(out, "update: warning: lineage unreadable (%v); proceeding with default answers\n", lerr)
	}

	// Warn loudly when project.config.json is absent or a consumed token resolves
	// empty (W3): non-fatal, emitted to stderr so it appears under --dry-run too.
	// (On update the CLAUDE.md/Makefile are project_owned and preserved when
	// already present, but an absent config still affects any seed/re-seed and is
	// the signal a consumer needs to know the tokens are unresolved.)
	warnUnresolvedProjectConfigTokens(os.Stderr, abs)

	var rosterPreview string
	// applyCls is the classifier this apply planned with (the render's
	// ownership map resolved against the project's overrides): the
	// --prune-orphans floor judges by it, so it never assembles an ownership
	// map of its own. It stays nil when the apply fails, and nothing is
	// pruned on that path.
	var applyCls *substrate.Classifier
	// plannedConfig holds, on a dry-run whose plan rewrites opencode.jsonc,
	// the bytes a live apply would put there — handed over by the seam while
	// its staging dir still exists, so the selector account of the dry-run
	// reads the config the update will leave behind. It stays nil on a live
	// run (the bytes are then written) and when the plan leaves the file
	// alone.
	var plannedConfig []byte
	report, stalePreserved, err := seamApply(SeamApplyOptions{
		Target:              abs,
		Answers:             answers,
		DryRun:              opts.DryRun,
		AllowBrokenCohort:   opts.AllowBrokenCohort,
		RosterPreview:       &rosterPreview,
		EffectiveClassifier: &applyCls,
		CohortDiagOut:       opts.CohortDiagOut,
		PlannedConfig:       &plannedConfig,
	})
	if err != nil {
		// The report travels WITH the error: nil when nothing was written, the
		// partial report when the seam failed after its live writes landed.
		return report, post, err
	}

	if opts.DryRun {
		printDryRunPlan(out, "update", abs, report)
		printRosterPreview(out, rosterPreview)
		// --prune-orphans composes with --dry-run: print what the prune WOULD do
		// without deleting anything. Emitted here (not inside the shared
		// printDryRunPlan in guide.go, which a parallel slice owns) so this
		// feature stays contained to update.go. printDryRunPlan's own
		// preserved-orphan block already lists the orphans; this block states
		// the per-file prune verdict (would-delete vs refuse) for clarity.
		if opts.PruneOrphans {
			applyPruneOrphans(out, abs, applyCls, report, true)
		}
		// The selectors are computed and returned, never printed: a caller
		// that ignores them (runUpdate) sees exactly the output it always did.
		return report, selectorsApplyWouldSeed(abs, plannedConfig), nil
	}

	// The seam's live writes have LANDED by now; whatever happens below is
	// reported with the post-apply paths attached (see the doc comment).
	latest, _ := updatePostApplyPaths(abs)
	written, err := materializeContextDocs(abs)
	post = fleetUnion(post, latest, written)
	if err != nil {
		return report, post, fmt.Errorf("materialize always-on context docs: %w", err)
	}

	fmt.Fprintf(out, "update: seam reconciled %d file(s) in %s\n", len(report.Outcomes), abs)
	fmt.Fprintln(out, summarizeOutcomes(report.Outcomes))
	if sp := summarizePreservedPaths(report.Outcomes, stalePreserved); sp != "" {
		fmt.Fprintln(out, sp)
	}
	if sp := summarizeProposals(report.Proposals); sp != "" {
		fmt.Fprintln(out, sp)
	}
	printRosterPreview(out, rosterPreview)
	if report.LineagePath != "" {
		fmt.Fprintf(out, "lineage: %s\n", report.LineagePath)
	}
	// Lineage advance is gated on a fully-applied generation (P1-SUBSTRATE-001):
	// when any live write failed, substrate.Apply did NOT write lineage. Surface
	// that distinctly so the operator knows the update did not record a
	// successful render and the prior lineage is the standing authority.
	if !report.GenerationFullyApplied {
		fmt.Fprintf(out, "incomplete: one or more live writes failed; lineage was NOT advanced (the prior lineage is the standing authority). Fix the failing write and re-run.\n")
	}
	// Preserved orphan overlay skills (P1-LINEAGE-002). A non-empty
	// report.Orphans means previously-rendered skill files whose overlay source
	// was removed are still sitting on disk. Two modes:
	//   - default (report-only): list them, leave them in place (nothing deleted);
	//   - --prune-orphans: delete the byte-identical (DestUnchanged) ones and
	//     refuse the hand-edited (DestModified) ones for manual `rm`. A
	//     project-owned orphan is NEVER deleted even with the flag (safety floor
	//     mirroring uninstall --force). See applyPruneOrphans for the contract.
	if opts.PruneOrphans {
		applyPruneOrphans(out, abs, applyCls, report, false)
	} else if n := len(report.Orphans); n > 0 {
		fmt.Fprintf(out, "\nPreserved orphan skill file(s) — %d previously-rendered overlay skill file(s) whose source was removed; left in place (report-only, NOT deleted):\n", n)
		for _, o := range report.Orphans {
			fmt.Fprintf(out, "  %s  [%s, from pack %q, source %q]\n", o.DestinationPath, o.DestinationState, o.OverlayPack, o.SourceRelativePath)
		}
		fmt.Fprintln(out, "Remove the file listed above if you no longer want it; remove the whole skill directory only after verifying EVERY file in it is orphaned. Or restore the overlay source to clear this notice. Pass --prune-orphans to auto-delete the byte-identical ones (hand-edited or project-owned files are always refused).")
	}
	// Process-cached opencode inputs (D1, extended): opencode loads some of
	// its inputs once per process and keeps them for the process lifetime. A
	// running opencode session will therefore NOT see skills, agent prompts
	// or plugins this update added or changed until the operator restarts it
	// — while AGENTS.md IS delivered fresh to every new session. The harness
	// cannot fix that upstream cache; the durable mitigation is to hint at
	// the exact moment the staleness was caused, naming the trees actually
	// written (scope limits: see processCachedOpenCodeInputs). Gate on an
	// actually-written path (WriteSucceeded) so a pure reconcile that touched
	// no bytes stays quiet.
	if hint := updateRestartHint(updateTouchedProcessCachedInputs(report.Outcomes)); hint != "" {
		fmt.Fprint(out, hint)
	}
	printNextStepsFooter(out, abs)
	return report, post, nil
}

// updatePostApplyPaths lists the repository-relative (slash) paths the update
// path writes AFTER — or beside — the seam apply without reporting them as
// outcomes: the always-on context documents (materializeContextDocs), the
// composed root AGENTS.md (only when the project adopted the mission split),
// the seeded run-shape default, and the agent-model selector files the live
// opencode.jsonc references. Every one is a deterministic, byte-stable
// rewrite, so a caller that snapshots them before an apply (the fleet) can
// tell whether their bytes changed. The per-run records (lineage, the
// rendered-outputs manifest, the origin store, the proposals ledger) are
// deliberately NOT listed: their bytes change on every apply by design.
//
// The second return names, for a report, every {file:} reference of the live
// opencode.jsonc that was REFUSED by fileRefRel — one that would leave the
// repository. A refused reference is not listed among the paths (so nothing
// downstream reads or snapshots it); the seam's seeder applies the same rule
// before it creates anything. The header comment's literal `<name>` example
// is not a reference: it is neither listed nor named.
//
// This runs BEFORE the seam's destination preflight, so it inspects before it
// reads: the live opencode.jsonc goes through the inspect-first reader, which
// opens it only when it is a regular file. A named pipe at that path is never
// opened (a plain read would block on it here, and follow a symbolic link,
// before the documented refusal could run); a non-regular entry yields no
// selector and the preflight refuses it with its own message. The AGENTS.md
// condition opens nothing either: it is agentsMdWillBeComposed, the ONE
// predicate the composer's write and the destination preflight are judged by,
// so the composed file is tracked exactly when it would be written — for a
// regular mission source and for a symbolic link to one alike.
func updatePostApplyPaths(target string) (paths []string, rejected []string) {
	paths = make([]string, 0, len(contextDocKeys)+3)
	for _, key := range contextDocKeys {
		paths = append(paths, filepath.ToSlash(filepath.Join(runshape.DirName, contextDocsSubdir, key+".md")))
	}
	paths = append(paths, filepath.ToSlash(filepath.Join(runshape.DirName, runshape.FileName)))
	if agentsMdWillBeComposed(target) {
		paths = append(paths, composedAgentsRel)
	}
	e := readLiveEntry(target, opencodeJSONCRel)
	if e.state != liveEntryRegular {
		return paths, nil
	}
	seen := map[string]bool{}
	for _, m := range agentModelRefRe.FindAllSubmatch(e.bytes, -1) {
		raw := string(m[1])
		if seen[raw] {
			continue
		}
		seen[raw] = true
		rel, refusal, isRef := fileRefRel(target, raw, agentModelDirRel)
		switch {
		case !isRef:
			continue // the literal <name> example, or an empty capture
		case refusal != "":
			rejected = append(rejected, fileRefDisplay(raw)+" ("+refusal+")")
		case rel != "":
			paths = append(paths, rel)
		}
	}
	return paths, rejected
}

// isRegularEntry reports whether a REGULAR file sits at p. It decides by
// os.Lstat, so a symbolic link is the link — not the file it points at — and
// a named pipe, a socket or a directory is never called regular. Nothing is
// opened.
func isRegularEntry(p string) bool {
	info, err := os.Lstat(p)
	return err == nil && info.Mode().IsRegular()
}

// selectorsApplyWouldSeed lists the agent-model selectors the update would
// seed after the seam apply and that are absent now: the repository-relative
// (slash) paths of the files seedAgentModelDefaults would create. It is the
// dry-run's account of that one step: a preview may list a write it can know
// completely without running its writer, and a seeded selector is exactly
// that (an empty file, at a path the config's references fix).
//
// It mirrors the seeder's walk over the config the update will leave behind:
// plannedConfig when the seam's plan rewrites opencode.jsonc (the staged
// bytes, handed over by the dry-run), else the live file — read through the
// inspect-first reader, a regular file and nothing else, so a non-regular
// entry (a symbolic link included) yields nothing and is never opened. A
// reference is listed exactly when the seeder would create its file: admitted
// by the matcher and validated by fileRefRel (under the selector directory,
// no absolute path, no ".." segment, its parent inside the repository), with
// nothing at its path by os.Lstat — an entry of any kind there is never
// overwritten. A refused reference is skipped before anything is read for it.
//
// Nothing is written and nothing is printed.
func selectorsApplyWouldSeed(target string, plannedConfig []byte) []string {
	config := plannedConfig
	if config == nil {
		e := readLiveEntry(target, opencodeJSONCRel)
		if e.state != liveEntryRegular {
			return nil // absent or not a regular file: the seeder finds no reference
		}
		config = e.bytes
	}
	seen := map[string]bool{}
	var paths []string
	for _, m := range agentModelRefRe.FindAllSubmatch(config, -1) {
		raw := string(m[1])
		if seen[raw] {
			continue
		}
		seen[raw] = true
		rel, refusal, isRef := fileRefRel(target, raw, agentModelDirRel)
		if !isRef || refusal != "" || rel == "" {
			continue // the literal <name> example, or a refused reference: never created, never read
		}
		if _, err := os.Lstat(filepath.Join(target, filepath.FromSlash(rel))); err == nil {
			continue // something is already there — never overwritten, never followed
		}
		paths = append(paths, rel) // seeded EMPTY
	}
	return fleetSortedUnique(paths)
}

// updateTouchedSkills reports whether the apply actually wrote a file under
// .opencode/skills/ (D1 restart-hint trigger). It gates on WriteSucceeded so a
// pure managed-noop reconcile (byte-identical, no write) stays quiet — the
// skill cache staleness only matters when skill bytes materially changed.
// The fleet's restart accounting still keys on this skill-only predicate; the
// single-repository hint below covers the trees listed in
// processCachedOpenCodeInputs.
func updateTouchedSkills(outcomes []substrate.FileOutcome) bool {
	for _, o := range outcomes {
		if o.WriteState == substrate.WriteSucceeded && strings.HasPrefix(o.Path, ".opencode/skills/") {
			return true
		}
	}
	return false
}

// processCachedOpenCodeInputs lists, in print order, the rendered opencode
// input trees under .opencode/ that a running opencode process loads once and
// keeps for its lifetime. The evidence differs per row and is stated per row:
//   - agent prompts — OBSERVED: after `update` rewrote agent charters, fresh
//     subagents of the still-running session were given the OLD charters
//     (they could not quote the new sentences) while quoting the rewritten
//     AGENTS.md verbatim;
//   - plugins — documented: "Plugin bytes are cached per opencode process; a
//     running host serves pre-update plugins until restarted"
//     (templates/migrations/v0.28.0.md; also v0.27.0.md, the plugin module
//     cache);
//   - skills — documented (the skill-list cache; D1 above);
//   - commands — NOT verified in either direction; listed on the same-loader
//     basis because a needless restart is cheap and a missed one is a silent
//     stale-prompt session. `.opencode/tools/` is likewise unverified and is
//     deliberately NOT listed.
//
// Scope limits, on purpose: (1) opencode.jsonc, the {file:}-referenced
// agent-model selectors and the compiled roster artifact are restart-relevant
// too, but only the fleet's structured `restart=` accounting counts them —
// this hint covers the four trees above; (2) deletions (`--prune-orphans`)
// carry no WriteSucceeded outcome and never trigger it; (3) it prints only
// when `update` reaches its normal report — a failure after live writes
// returns first, and the fleet's accounting, not this line, covers that case.
var processCachedOpenCodeInputs = []struct{ name, prefix string }{
	{"agent prompts", ".opencode/agents/"},
	{"commands", ".opencode/commands/"},
	{"plugins", ".opencode/plugins/"},
	{"skills", ".opencode/skills/"},
}

// updateTouchedProcessCachedInputs returns the display names of the
// per-process-cached opencode input trees the apply actually wrote
// (WriteSucceeded), in processCachedOpenCodeInputs order.
func updateTouchedProcessCachedInputs(outcomes []substrate.FileOutcome) []string {
	var names []string
	for _, in := range processCachedOpenCodeInputs {
		for _, o := range outcomes {
			if o.WriteState == substrate.WriteSucceeded && strings.HasPrefix(o.Path, in.prefix) {
				names = append(names, in.name)
				break
			}
		}
	}
	return names
}

// updateRestartHint renders the one-line restart notice for the named
// surfaces, or "" when nothing process-cached was written. It is a
// recommendation, not an assertion that every named tree needs the restart:
// the parenthetical says which rows are observed, documented or assumed.
func updateRestartHint(names []string) string {
	if len(names) == 0 {
		return ""
	}
	return fmt.Sprintf("\nrestart opencode so the running session picks up newly added/changed %s (opencode loads these per process — observed for agent prompts, documented for plugins and skills, assumed for commands; AGENTS.md itself is delivered fresh to every new session).\n", strings.Join(names, ", "))
}

// pruneCounts tallies a --prune-orphans pass for the closing summary.
type pruneCounts struct {
	pruned  int // deleted (live) or would-be-deleted (dry-run) DestUnchanged files
	refused int // DestModified, project-owned, classifier-unavailable, or delete-failed → manual rm
	skipped int // DestMissing (already gone)
}

// isProjectOwnedOrphan is the safety-floor predicate. It returns true ONLY when
// the classifier positively resolves the orphan path to project_owned. An
// unclassified path (ok=false, the normal case for a sourceless custom skill
// path) is NOT project-owned and stays eligible for prune — consistent with the
// structural guarantee that every orphan is platform-controlled.
func isProjectOwnedOrphan(cls *substrate.Classifier, dest string) bool {
	if cls == nil {
		return false
	}
	if c, ok := cls.Classify(dest); ok && c.Class == ownership.ClassProjectOwned {
		return true
	}
	return false
}

// orphanPathEscapesTarget reports whether destPath — a manifest record's
// forward-slashed DestinationPath — resolves OUTSIDE target under the SAME
// filepath.Join(target, filepath.FromSlash(destPath)) expression that
// applyPruneOrphans uses to compute the os.Remove target. This is the
// path-traversal safety guard for --prune-orphans (B1): a malicious or corrupt
// manifest record carrying a traversal destination (e.g. "../../victim") whose
// source is missing AND whose recorded digest matches an external file would
// otherwise be classified DestUnchanged and os.Remove'd OUTSIDE the project.
// The guard refuses such a path (report for manual review, delete nothing).
//
// Absolute destinations are rejected outright even though filepath.Join would
// nest them under target (Join concatenates rather than resetting on an
// absolute element): they are never legitimate repo-relative destinations, and
// refusing them here keeps the guard honest instead of depending on Join's
// concatenation quirk.
//
// The check is deliberately LEXICAL. We control the join — no symlink is
// followed to resolve destPath — so the containment decision must rest on the
// exact path string we will hand to os.Remove, not on whatever the filesystem
// currently resolves it to. os.Stat / filepath.EvalSymlinks are intentionally
// NOT used: they would introduce a TOCTOU window and could follow a planted
// symlink, defeating a lexical guard. Both target and the resolved candidate
// are filepath.Clean'd so the comparison is canonical.
func orphanPathEscapesTarget(target, destPath string) bool {
	if filepath.IsAbs(filepath.FromSlash(destPath)) {
		return true
	}
	cleanTarget := filepath.Clean(target)
	resolved := filepath.Clean(filepath.Join(target, filepath.FromSlash(destPath)))
	rel, err := filepath.Rel(cleanTarget, resolved)
	if err != nil {
		return true // cannot relate — refuse-safe (treat as escape)
	}
	return rel == ".." || strings.HasPrefix(rel, ".."+string(filepath.Separator))
}

// applyPruneOrphans consumes the report-only orphan findings under the
// --prune-orphans flag and either deletes them (live) or previews the action
// (dry-run). The safe-delete contract:
//
//   - DestUnchanged (rendered bytes byte-identical to the recorded render
//     digest → genuinely dead, no operator content): DELETE in live,
//     "would delete" in dry-run. Refused instead when the destination
//     resolves OUTSIDE target (path-traversal safety guard, B1), the path
//     resolves project-owned (safety floor), or the ownership classifier
//     could not be built (refuse-safe).
//   - DestModified (operator hand-edited the rendered file): ALWAYS refused and
//     reported for manual `rm` — never auto-deleted.
//   - DestRefused (standing validation or no-follow read refused the path:
//     traversal escape, symbolic link, FIFO, directory, non-directory ancestor,
//     or unreadable/unsupported open): ALWAYS refused and reported with path,
//     entry kind, and remedy — never auto-deleted.
//   - DestMissing (already gone): skipped.
//
// Nothing outside report.Orphans is ever touched: non-orphan and project-owned
// files never enter this set (the detection layer + ownership.Resolve guarantee
// it), and this function additionally checks ownership before each delete.
//
// cls is the classifier the apply that produced report planned with — the
// render's ownership map resolved against the project's overrides, handed
// back through SeamApplyOptions.EffectiveClassifier. The floor judges each
// orphan by THAT classifier and never builds an ownership map of its own:
// the map is the one that already accepted (or rejected, before any apply
// ran) the project's COMPLETE override map, so the floor cannot refuse a
// path the apply just treated as known — and cannot know a path the apply
// does not. A nil classifier (no apply to ask) makes the whole prune
// refuse-safe: nothing is deleted, every orphan is reported for manual
// removal.
func applyPruneOrphans(out io.Writer, target string, cls *substrate.Classifier, report *substrate.ApplyReport, dryRun bool) pruneCounts {
	var counts pruneCounts
	if report == nil || len(report.Orphans) == 0 {
		return counts
	}
	findings := report.Orphans
	if cls == nil {
		fmt.Fprintf(out, "\nprune-orphans: ownership classifier unavailable (no apply classifier for this run); refusing all orphans for manual removal — nothing deleted.\n")
	}
	verb := "would prune"
	if !dryRun {
		verb = "pruning"
	}
	fmt.Fprintf(out, "\n--prune-orphans %s %d orphan file(s):\n", verb, len(findings))
	for _, o := range findings {
		switch o.DestinationState {
		case renderstate.DestMissing:
			counts.skipped++
			fmt.Fprintf(out, "  skip (already gone): %s\n", o.DestinationPath)
		case renderstate.DestModified:
			counts.refused++
			fmt.Fprintf(out, "  refuse (hand-edited; remove manually): %s  [from pack %q]\n", o.DestinationPath, o.OverlayPack)
		case renderstate.DestRefused:
			if orphanPathEscapesTarget(target, o.DestinationPath) {
				counts.refused++
				fmt.Fprintf(out, "  refuse (destination escapes target — possible path traversal; remove manually): %s\n", o.DestinationPath)
				continue
			}
			counts.refused++
			fmt.Fprintf(out, "  refuse (%s): %s\n", formatOrphanRefusalReason(target, o.DestinationPath, o.ReadErr), o.DestinationPath)
		case renderstate.DestUnchanged:
			// B1 path-containment guard (runs before the dry-run/live split so a
			// traversal destination is refused in BOTH modes): a destination that
			// resolves outside target must NEVER reach os.Remove, even when its
			// recorded digest matches an external file. Refuse it for manual
			// review like a DestModified finding — refuse-safe, deletes nothing.
			if orphanPathEscapesTarget(target, o.DestinationPath) {
				counts.refused++
				fmt.Fprintf(out, "  refuse (destination escapes target — possible path traversal; remove manually): %s\n", o.DestinationPath)
				continue
			}
			if cls == nil || isProjectOwnedOrphan(cls, o.DestinationPath) {
				counts.refused++
				fmt.Fprintf(out, "  refuse (project-owned or classifier unavailable; remove manually): %s\n", o.DestinationPath)
				continue
			}
			// Standing ancestor-and-leaf validation before unlink (W17): refuse
			// any non-directory ancestor or non-regular leaf in both dry-run and
			// live modes. Residuals: an ancestor directory swapped after this
			// check, or a regular file swapped between the digest read and
			// os.Remove, remain outside final-component protection.
			if err := safewrite.ValidateStandingPath(target, o.DestinationPath); err != nil {
				counts.refused++
				fmt.Fprintf(out, "  refuse (%s): %s\n", formatOrphanRefusalReason(target, o.DestinationPath, err), o.DestinationPath)
				continue
			}
			if dryRun {
				fmt.Fprintf(out, "  would delete (byte-identical to recorded render): %s\n", o.DestinationPath)
				counts.pruned++
				continue
			}
			live := filepath.Join(target, filepath.FromSlash(o.DestinationPath))
			if err := os.Remove(live); err != nil {
				counts.refused++
				fmt.Fprintf(out, "  refuse (delete failed: %v; remove manually): %s\n", err, o.DestinationPath)
				continue
			}
			fmt.Fprintf(out, "  deleted (byte-identical to recorded render): %s\n", o.DestinationPath)
			counts.pruned++
		default:
			// An unexpected/future DestinationState must never auto-delete.
			counts.refused++
			fmt.Fprintf(out, "  refuse (unknown on-disk state %q; remove manually): %s\n", o.DestinationState, o.DestinationPath)
		}
	}
	deletedWord := "deleted"
	if dryRun {
		deletedWord = "would be deleted"
	}
	fmt.Fprintf(out, "prune-orphans summary: %d file(s) %s, %d refused for manual removal, %d skipped\n",
		counts.pruned, deletedWord, counts.refused, counts.skipped)
	return counts
}

// formatOrphanRefusalReason formats the path, entry kind, and remedy for a
// refused orphan destination (non-regular leaf/ancestor or unreadable open)
// without claiming anything was written or unlinked.
func formatOrphanRefusalReason(target, destPath string, err error) string {
	const fallbackRemedy = "remove or move the entry aside by hand, then re-run the command"
	var nr *safewrite.NonRegularError
	if errors.As(err, &nr) {
		pathLabel := destPath
		if nr.Path != "" {
			if rel, rerr := filepath.Rel(target, nr.Path); rerr == nil && rel != "" && !strings.HasPrefix(rel, "..") {
				pathLabel = filepath.ToSlash(rel)
			} else {
				pathLabel = nr.Path
			}
		}
		kind := nr.Kind
		if kind == "" {
			kind = "a non-regular entry"
		}
		remedy := nr.Remedy
		if remedy == "" {
			remedy = fallbackRemedy
		}
		return fmt.Sprintf("non-regular path or ancestor: %s is %s; nothing was unlinked; %s", pathLabel, kind, remedy)
	}
	if err != nil {
		return fmt.Sprintf("destination read refused: %v; nothing was unlinked; %s", err, fallbackRemedy)
	}
	return fmt.Sprintf("destination read refused; nothing was unlinked; %s", fallbackRemedy)
}

// defaultAnswers returns the project_name/project_slug derived from the target
// directory basename (mirrors install's default when no --name/--slug given).
func defaultAnswers(target string) map[string]string {
	base := filepath.Base(target)
	if base == "" || base == "." || base == string(os.PathSeparator) {
		base = "my-project"
	}
	return map[string]string{
		"project_name": base,
		"project_slug": base,
	}
}

// harnessProfileExists reports whether target carries the harness profile
// (.vh-agent-harness/vh-harness-profile.yml) — the authoritative "this is a
// harness project" signal used by the interactive confirmation guard. A target
// without it is treated as uninitialized. A lineage file present without a
// profile is still treated as uninitialized: the profile is the project-intent
// signal, not the lineage record (which may survive a partial teardown).
func harnessProfileExists(target string) bool {
	_, err := os.Stat(filepath.Join(target, harnessProfileName))
	return err == nil
}

// envTruthy reports whether the environment variable named by key is set to a
// canonical truthy value, via the single truthiness check reused across the
// CLI's env-driven bypass switches (e.g. RUN_FROM_AGENT).
func envTruthy(key string) bool {
	return truthyString(os.Getenv(key))
}

// truthyString is the canonical env-value truthiness test. Truthy = one of
// "1", "true", "yes", "on" (case-insensitive, after trimming whitespace);
// everything else — including the empty string and "0" — is false.
func truthyString(s string) bool {
	switch strings.ToLower(strings.TrimSpace(s)) {
	case "1", "true", "yes", "on":
		return true
	}
	return false
}

// defaultUpdateConfirm is the default uninitialized-target confirmation prompt.
// It prints a warning naming the absolute target dir, states that managed files
// (.opencode/, etc.) will be scaffolded/adopted there, suggests --dry-run first,
// then reads a yes/no answer from os.Stdin. Returns true on accept (proceed),
// false on decline (no / empty / EOF). The prompt style mirrors selfupdate's
// "[y/N]" confirmation.
func defaultUpdateConfirm(out io.Writer, target string) bool {
	fmt.Fprintf(out, "Target %s is not an initialized harness project ", target)
	fmt.Fprintln(out, "(no .vh-agent-harness/vh-harness-profile.yml found).")
	fmt.Fprintln(out, "Running update here will scaffold/adopt managed files (.opencode/, etc.) into that directory.")
	fmt.Fprintln(out, "Preview first with `vh-agent-harness update --dry-run`.")
	fmt.Fprint(out, "Proceed with update? [y/N]: ")
	var ans string
	_, _ = fmt.Scanln(&ans)
	return strings.EqualFold(strings.TrimSpace(ans), "y")
}

// installRenderAnswers returns the install-identity render answers recovered
// from the S1 lineage record (project_name/project_slug/coordinator_dir the
// operator chose at install) via lineage.ReadNoFollow, falling back to
// defaultAnswers(target) when there is no lineage or it carries no raw values
// (a pre-seam tree, or a lineage written before AnswersRef.Values existed).
// doctor and update use this as the base so a re-render is faithful to the
// original install instead of the target dir basename: without it, the
// harness-token-bearing managed files ({PROJECT_NAME}/{PROJECT_SLUG}/
// {COORDINATOR_DIR}) would false-flag managed drift on doctor and get silently
// rewritten on update whenever the install name/slug differ from the dir
// basename. The returned map is a defensive copy (the lineage's internal map is
// never aliased).
//
// Post-preflight callers that must propagate a non-regular or unsupported
// lineage refusal (composeAgentsMd / renderAgentsCoreTemplate) call
// installRenderAnswersNoFollow instead.
func installRenderAnswers(target string) map[string]string {
	answers, err := installRenderAnswersNoFollow(target)
	if err != nil {
		return defaultAnswers(target)
	}
	return answers
}

// installRenderAnswersNoFollow reads the S1 lineage record through
// lineage.ReadNoFollow (no-follow, non-blocking, regular-file-checked) and
// returns a defensive copy of its install-identity values, falling back to
// defaultAnswers(target) when lineage is absent, malformed, or lacks raw
// values. Unlike installRenderAnswers, a non-regular entry refusal
// (safewrite.ErrNonRegular) or unsupported-platform refusal
// (safewrite.ErrUnsupported) is propagated so post-preflight callers (such as
// AGENTS.md composition) refuse promptly with the path, entry kind, and remedy.
func installRenderAnswersNoFollow(target string) (map[string]string, error) {
	lin, err := lineage.ReadNoFollow(target)
	if err != nil {
		if errors.Is(err, safewrite.ErrNonRegular) || errors.Is(err, safewrite.ErrUnsupported) {
			return nil, err
		}
		return defaultAnswers(target), nil
	}
	if lin != nil && len(lin.Answers.Values) > 0 {
		out := make(map[string]string, len(lin.Answers.Values))
		for k, v := range lin.Answers.Values {
			out[k] = v
		}
		return out, nil
	}
	return defaultAnswers(target), nil
}
