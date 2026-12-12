package cli

import (
	"bytes"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"text/template"

	"github.com/vhqtvn/vh-agent-harness/internal/lineage"
	"github.com/vhqtvn/vh-agent-harness/internal/managedfile"
	"github.com/vhqtvn/vh-agent-harness/internal/originhash"
	"github.com/vhqtvn/vh-agent-harness/internal/overlay"
	"github.com/vhqtvn/vh-agent-harness/internal/ownership"
	"github.com/vhqtvn/vh-agent-harness/internal/permconfig"
	"github.com/vhqtvn/vh-agent-harness/internal/proposals"
	"github.com/vhqtvn/vh-agent-harness/internal/renderstate"
	"github.com/vhqtvn/vh-agent-harness/internal/resolver"
	"github.com/vhqtvn/vh-agent-harness/internal/runshape"
	"github.com/vhqtvn/vh-agent-harness/internal/safewrite"
	"github.com/vhqtvn/vh-agent-harness/internal/substrate"

	corpus "github.com/vhqtvn/vh-agent-harness"
)

// This file is the Slice-2 bridge between the Cobra CLI verbs (install / update
// / doctor) and the validated substrate seam (internal/substrate). It centralizes
// the three seam inputs that are constant for the embedded core corpus so the
// verbs stay thin:
//
//   - the embedded corpus (CoreFS) exposed as an fs.FS via fs.Sub;
//   - the S2 ownership classifier resolved from the render's ONE ownership
//     map (seamOwnershipDefaults: the corpus walk, the active overlays'
//     paths, the generated paths this render stages);
//   - a single seamApply helper that renders into an out-of-tree staging dir and
//     runs substrate.Apply (classify -> plan per-class -> execute -> write lineage).
//
// The CLI verbs are deliberately thin: they resolve a target + answers and then
// call seamApply. Everything below (renderer, classifier, lineage, schema
// reconcile, ownership raise-only enforcement) is the seam's responsibility and
// already unit-tested in internal/substrate.
//
// Coexistence note: this is the SEAM install path and, since the legacy
// render/installer/component path was retired, the ONLY install source. The
// remaining legacy read surfaces (loadManifest / drift.Compute, used by
// uninstall/preflight/diff/status) read on-disk manifests for back-compat with
// pre-seam installs but no command writes them anymore — the seam writes
// lineage (.vh-agent-harness/lineage.yml) instead. Verbs that need lineage
// authority call seamApply; verbs that only need to read a tracked-file
// manifest call loadManifest.

// coreSubFS returns the embedded curated corpus as an fs.FS rooted at the corpus
// root (templates/core). The embed.FS sub-tree is materialized at compile time,
// so fs.Sub cannot fail at runtime unless the embed directive itself is broken;
// a panic here is the correct fail-loud response (the binary is unusable).
//
// It is memoized via coreSubFSOnce so the corpus is walked exactly once per
// process. The EmbedFSRenderer re-reads files from this fs.FS on every render,
// which is cheap (embed bytes are already in memory).
var (
	coreSubFSErr error
	coreSubFSVal fs.FS
)

func coreSubFSImpl() (fs.FS, error) {
	if coreSubFSVal != nil || coreSubFSErr != nil {
		return coreSubFSVal, coreSubFSErr
	}
	sub, err := fs.Sub(corpus.CoreFS, corpus.CoreDir)
	if err != nil {
		coreSubFSErr = fmt.Errorf("seam: embed sub %q: %w", corpus.CoreDir, err)
		return nil, coreSubFSErr
	}
	coreSubFSVal = sub
	return coreSubFSVal, nil
}

// seamApply renders the embedded core corpus into an OUT-OF-TREE staging
// directory and runs the full seam apply (classify -> plan all outcomes
// fail-closed before any write -> per-class execute -> write lineage.yml). It is
// the single entry point both install and update use: install runs it against an
// empty target (every managed file seeded/overwritten, armed files seeded from
// the platform default, owned files seeded once), update runs it against an
// existing tree (managed files refreshed, owned files preserved byte-for-byte
// when present, armed files schema-reconciled or turned into a proposal).
//
// Staging MUST live outside the target tree: if staging were under <target>,
// walkStaged would classify the .vh-agent-harness/.staging/* paths and, because
// they are off the S2 ownership map, the fail-closed classifier would abort the
// whole apply before touching the live tree. Using os.MkdirTemp("", ...) keeps
// staging on the host temp dir, outside the project root, and it is removed on
// completion regardless of outcome.
//
// Ref is the content origin tag lineage.yml carries (spec: the harness carries
// its bundled-template version in Template.Ref). HarnessVersion feeds the
// lineage update id (content-addressed render identity).
//
// The live S3 vh-harness-profile.yml at <target>/vh-harness-profile.yml is the
// feature-surface authority: its features (v1: backlog) and overlays selections
// drive render conditionals ({{ if .features.backlog }}) and Slice-4 overlay
// selection. seamApply projects the profile onto render answers and merges them
// with the caller-supplied answers, profile-wins for feature/overlay keys. On
// first install the live profile is absent (it is seeded FROM the platform
// default during apply), so render decisions fall back to defaults.
// seamStaging is the prepared front-half of a seam apply: a rendered
// out-of-tree staging directory plus the per-apply classifier and the effective
// regenerated set, all built from the embedded core corpus + active overlays.
// It is shared by seamApply (full reconcile) and acceptPlatform (single-path
// recovery) so accept-platform applies byte-identical platform bytes to what a
// subsequent `update` would write UNDER IDENTICAL INPUTS (same binary, profile,
// overlays, target state) — the two render paths share one front-half, so they
// cannot produce different bytes from the same inputs.
type seamStaging struct {
	staging        string
	renderer       substrate.EmbedFSRenderer
	cls            *substrate.Classifier
	effectiveRegen map[string]bool
	overlayFiles   []string
	skillRecords   []renderstate.Record
	// inactiveLive is the capability-residue set (core LIVE paths owned by
	// UNSELECTED capabilities). The classifier is already built with it
	// (CoreOwnershipDefaultsWithExclusion), and the cohort-link preflight
	// re-applies it explicitly when deriving the active platform set
	// (ActivePlatformPaths) — the ratified formula, defense in depth.
	inactiveLive map[string]bool
	// roster is the compiled reviewer roster of this render, or nil when the
	// roster compiler is bypassed (capability core/review-roster unselected).
	// The compiled artifact is already written into staging.
	roster *rosterCompile
	// rosterStaleReset reports that the compiler was bypassed while the live
	// tree still held a compiled roster, so THIS render re-included the
	// corpus placeholder to overwrite it (see staleCompiledRoster).
	rosterStaleReset bool
}

// prepareSeamStaging renders the embedded core corpus + active overlay packs
// (selected via the live S3 profile) into an OUT-OF-TREE staging dir, then
// builds the per-apply classifier (core defaults + overlay_extension rules,
// resolved against the project's raise-only overrides) and the effective
// regenerated set (F3↔F6 coordination hook). It is the shared front-half of
// seamApply and acceptPlatform.
//
// bootstrap is the optional greenfield install recipe (nil for every recurring
// render). While the target has no live profile it drives the profile-derived
// render answers AND (inside renderSeamStaging) the staged profile bytes, so
// install previews and applies resolve from ONE effective profile.
//
// The returned cleanup removes the staging dir and MUST be called by the caller
// (typically via defer). On error the cleanup is already invoked and noop is
// returned, so a caller may unconditionally defer a returned cleanup only on the
// success path.
//
// Staging lives outside the target tree (allocated and cleaned up by
// newStagingTempDir) so walkStaged does not classify the staging paths
// themselves (they are off the ownership map and would fail-closed the apply).
// Staged files emitted directly by renderSeamStagingWithRoster go through
// internal/safewrite.WriteUnderRoot (runtime root confinement + no-follow
// parent/leaf mechanics), so they are compliant safewrite calls rather than
// static-pin exemptions. The render is identical to what install and update
// produce: core corpus + active overlays, overlay merges, permission emission,
// allowed-commands.js generation. accept-platform reuses it so the bytes it
// writes are EXACTLY what the next `update` would write.
func prepareSeamStaging(target string, answers map[string]string, bootstrap []byte) (*seamStaging, func(), error) {
	noop := func() {}
	sub, err := coreSubFSImpl()
	if err != nil {
		return nil, noop, err
	}

	// Merge the live profile's feature/overlay answers over the caller answers.
	// Profile wins for the keys it owns (features.*, overlays); project_name /
	// project_slug come from the caller and are never overwritten. On a
	// bootstrap (greenfield install) run the bootstrap bytes supply the
	// profile-side answers until the live profile is seeded.
	//
	// This is the seam's first read of the profile, and it comes before the
	// apply's destination preflight below — so it is the profile's own guard
	// for every command that reaches the seam: the path is inspected before
	// anything opens it, and an entry there that is not a regular file (a
	// named pipe among them; an open on one blocks until a writer appears)
	// refuses here with the typed refusal, for update, the dry-run preview
	// and accept-platform alike, before any staging is built and before
	// anything is written. It does not cover `install`: that command reads
	// the profile with an ordinary read before it reaches the seam (a known
	// limit, README.agent.md golden rule 2).
	profileAnswers, perr := readProfileAnswersWithBootstrap(target, bootstrap)
	if perr != nil {
		return nil, noop, fmt.Errorf("seam: refusing to render: %w", perr)
	}
	renderAnswers := mergeRenderAnswers(answers, profileAnswers)

	staging, cleanup, err := newStagingTempDir()
	if err != nil {
		return nil, noop, fmt.Errorf("seam: create staging: %w", err)
	}

	renderer := substrate.EmbedFSRenderer{Source: sub}
	// Render the core corpus + active overlay packs (selected via the live S3
	// profile) and perform the overlay merges (opencode-append deep-merge,
	// callable-graph append). The render hands back the ONE platform-default
	// ownership map of this apply — the selection-aware core walk, an
	// overlay_extension rule for every LIVE .opencode-relative path the
	// overlays contributed, and the generated body-only leaf prompt exactly
	// when this render stages one (seamOwnershipDefaults) — which the apply
	// classifier below, and nothing else, resolves against the overrides.
	overlayFiles, skillRecords, inactiveLive, roster, defaults, err := renderSeamStagingWithRoster(staging, renderer, renderAnswers, target, bootstrap)
	if err != nil {
		cleanup()
		return nil, noop, err
	}

	// The classifier is per-apply: the render's ownership map resolved
	// against the project's S2 raise-only overrides (harness-ownership.yml).
	// A downgrade override (or any other D2-A violation, an override naming
	// a path this render does not produce included) aborts here, before any
	// write touches the live tree.
	overrides, oerr := readOwnershipOverrides(target)
	if oerr != nil {
		cleanup()
		return nil, noop, fmt.Errorf("seam: ownership overrides: %w", oerr)
	}
	cls, cerr := seamClassifierWithOverlays(defaults, overrides)
	if cerr != nil {
		cleanup()
		return nil, noop, fmt.Errorf("seam: %w", cerr)
	}

	// F3 (regenerated opencode.jsonc) coordination hook: the DECLARED regenerated
	// set includes opencode.jsonc, but it is EFFECTIVELY regenerated only once a
	// valid origin entry exists FOR opencode.jsonc (effectiveRegeneratedPaths
	// keys on the per-path entry, not whole-store existence). We read the origin
	// store tolerantly here to compute the effective set. Apply performs its own
	// STRICT read of the same store internally; a corrupt store aborts Apply
	// before any write. The effective set (not the bare declared set) is what
	// Apply consumes so pre-migration a colliding opencode.jsonc is NOT bypassed
	// by the regenerated admission. doctor reads the SAME effective-set
	// computation (R4-B1); accept-platform inherits it via this struct.
	originStoreForRegen, _ := originhash.ReadNoFollow(target)
	ps := &seamStaging{
		staging:        staging,
		renderer:       renderer,
		cls:            cls,
		effectiveRegen: effectiveRegeneratedPaths(regeneratedPlatformPaths, originStoreForRegen),
		overlayFiles:   overlayFiles,
		skillRecords:   skillRecords,
		inactiveLive:   inactiveLive,
		roster:         roster,
		// Same predicate renderSeamStagingWithRoster used to re-include the
		// placeholder: bypassed compiler + a provably compiled live artifact.
		rosterStaleReset: roster == nil && staleCompiledRoster(target),
	}
	return ps, cleanup, nil
}

// SeamApplyOptions carries the seamApply inputs. The options struct replaced
// the former positional signature (O4 Slice 2) so the cohort-link escape flag
// reaches the seam without a growing positional list.
type SeamApplyOptions struct {
	Target    string
	Answers   map[string]string
	DryRun    bool
	Bootstrap []byte
	// AllowBrokenCohort is the one-shot --allow-broken-cohort escape: with a
	// proven platform-bound broken link, the pre-write cohort check prints
	// ALL diagnostics as WARN and proceeds instead of refusing. It is never
	// persisted (no lineage/profile/state write) and never suppresses doctor.
	AllowBrokenCohort bool
	// RosterPreview is an optional out-sink: when non-nil and the reviewer
	// roster compiler ran for this render, seamApply stores the compiled
	// roster's human-readable preview (effective roster plus the contribution
	// source of every value) so the caller can print it with its plan. It is
	// left untouched when the compiler is bypassed.
	RosterPreview *string
	// EffectiveClassifier is an optional out-sink: when non-nil, seamApply
	// stores the apply classifier of THIS render — the render's ownership
	// map resolved against the project's overrides, the one the plan was
	// built with — so a caller that must judge ownership after the apply
	// (the --prune-orphans floor) asks the classifier the apply used instead
	// of assembling an ownership map of its own. It is left nil when
	// prepareSeamStaging fails.
	EffectiveClassifier **substrate.Classifier
	// CohortDiagOut is an optional error-output sink for the cohort-link
	// preflight diagnostic (emitSeamCohortDiagnostics). nil means os.Stderr,
	// where the update path has always written it; a caller that needs to
	// classify a would-refuse preview (the fleet) passes a buffer instead.
	// It carries that diagnostic only — no other seam output is routed here.
	CohortDiagOut io.Writer
	// PlannedConfig is an optional out-sink for a dry-run: when non-nil and
	// the plan writes opencode.jsonc, the dry-run stores the bytes a live
	// apply would put there (the staged copy, read while the staging dir
	// still exists). It is left untouched on a live apply (the bytes are then
	// on disk) and when the plan leaves the file alone. A caller that must
	// judge what a step AFTER the managed writes reads from the config (the
	// agent-model selectors the update seeds from its {file:} references)
	// then knows which references the update will leave behind.
	PlannedConfig *[]byte
}

// seamApplyFaultHook is a TEST seam for the failure-after-live-writes path:
// when non-nil, seamApply runs it on the live branch after every preflight
// has passed (the destination preflight included) and right before the live
// apply. That is the one point at which a fault planted in the live tree is
// reached by a write AFTER the managed writes instead of being refused
// before them, so a regression for "the seam failed after its writes landed"
// needs no permission bits and runs as root too. Production leaves it nil.
var seamApplyFaultHook func(target string)

// seamApply renders, classifies, and applies the embedded core corpus into
// target (see prepareSeamStaging). bootstrap is the optional greenfield
// install-only recipe: non-nil ONLY from the install verb on a target with no
// live profile. It is ignored whenever a live profile exists, so recurring
// reconciliation (update/doctor/accept-platform) is untouched by bootstrap
// selection.
//
// The second return value is the stale-preserve set from stalePreservedPaths:
// the consumer-edit-preserved paths whose incoming (staged corpus) hash ALSO
// differs from their recorded origin ("both moved" — the platform version
// changed while the consumer edit stands). Callers surface it as a consequence
// warning (see summarizePreservedPaths). It is nil/empty on every path where
// the state cannot be proven (no ConsumerEdit stalls, unreadable inputs).
func seamApply(opts SeamApplyOptions) (*substrate.ApplyReport, []string, error) {
	target := opts.Target

	// Project-input inspection. The three project-owned inputs the update
	// path reads by a plain read (see refuseNonRegularProjectInputs) are
	// inspected before anything is rendered: an entry that is not a regular
	// file refuses the whole apply with the path, the kind and the remedy,
	// for install, update and the dry-run preview alike, with nothing
	// written. `update` and the fleet reach the apply through
	// executeRepoUpdate, which runs the same inspection first so the refusal
	// precedes every other line the update path prints; install reaches the
	// apply directly, so the apply carries the inspection too.
	if ierr := refuseNonRegularProjectInputs(target); ierr != nil {
		return nil, nil, fmt.Errorf("seam: refusing to apply: %w", ierr)
	}

	ps, cleanup, err := prepareSeamStaging(target, opts.Answers, opts.Bootstrap)
	if err != nil {
		return nil, nil, err
	}
	defer cleanup()
	if opts.EffectiveClassifier != nil {
		*opts.EffectiveClassifier = ps.cls
	}

	// First contact with a foreign file at the body-only leaf prompt path.
	// This render registers a declared seat, so the apply would write the
	// derived copy there — over a file the harness did not write, because a
	// regenerated path is never preserved by the three-way check (see
	// foreignLeafPromptError). Refuse BEFORE anything is staged into the live
	// tree, and for the dry-run preview as well, so the preview is the
	// refusal the live run gives. The one class that never writes over a
	// present file is project_owned: when the adopter raised the generated
	// path to it, a file there is theirs by declaration — the classifier,
	// built from the render's map and so knowing the path, is the authority
	// on the class — and the refusal that remains is the one for an entry
	// that is not a regular file.
	if ps.roster != nil && ps.roster.declaredSeats() > 0 {
		co, classified := ps.cls.Classify(resolver.LeafPromptRelPath)
		projectOwned := classified && co.Class == ownership.ClassProjectOwned
		if ferr := foreignLeafPromptError(target, projectOwned); ferr != nil {
			return nil, nil, fmt.Errorf("seam: %w", &rosterRenderError{err: ferr})
		}
	}

	// Destination preflight. Every live path this apply would write onto —
	// and every directory it would write into — is inspected with os.Lstat
	// BEFORE a plan is built and before anything is written. That is every
	// staged path, the lineage record, the origin-hash store, AND every path
	// a step after the managed files writes (postApplyWrites: the always-on
	// context documents, the composed AGENTS.md, the proposal ledger, the
	// rendered-outputs manifest). Inside Apply and post-apply steps, live
	// planning reads (buildLiveState, managedUpToDateChecked, planArmed),
	// origin-hash and rendered-manifest reads (originhash.ReadNoFollow,
	// renderstate.ReadNoFollow), post-preflight lineage reads
	// (lineage.ReadNoFollow, including composed AGENTS.md via
	// installRenderAnswersNoFollow), live-entry reads (readLiveEntry), and
	// every live apply-time file write enforce final-component no-follow,
	// non-blocking, regular-file-checked protection through internal/safewrite (LstatRegularNoFollow/ReadRegularNoFollow/
	// Overwrite/Seed/Append), while the origin-hash store and rendered-outputs
	// manifest publish via exclusive temp + rename; this preflight guards
	// standing entries and ancestor directories ahead of planning. An entry
	// that is not a regular file where a file belongs, or not a directory
	// where a directory belongs, refuses the whole apply with the path, the
	// kind and the remedy — for install, update and the dry-run preview alike,
	// so the preview is the refusal the live run gives (the rule doctor's
	// non-regular-entry line names). It follows the roster's first-contact
	// refusal above, which owns the generated leaf prompt path with its own
	// wording.
	if perr := preflightApplyDestinations(target, ps.staging, ps.cls); perr != nil {
		return nil, nil, fmt.Errorf("seam: refusing to apply: %w", perr)
	}

	// Migration courtesy check (O5 slice 2c, Q5c): allowed-commands.js is now
	// generated from Go canonical tables (internal/permconfig/tables.go). If the
	// LIVE file differs from the generated form, it was either customized by the
	// operator (adding/removing commands in the readonly/git_readonly/gate
	// groups) or is a prior harness version. Either way, the canonical overwrite
	// would discard those changes — warn loudly so the operator can back up the
	// file or port custom deny-rules to forbidden-patterns.project.js. This is a
	// WARNING, not a refusal: the file is platform_managed (free-overwrite by
	// contract), and refusing would block legitimate version upgrades whenever
	// the Go tables change.
	if !opts.DryRun {
		warnIfAllowedCommandsCustomized(target, ps.staging)
	}

	// Inter-layer dead-grant warning (TrueAI defect 1a, PR A): lint the STAGED
	// (post-emission) opencode.jsonc for per-agent grants that shell-guard
	// hard-denies BEFORE OpenCode consults the per-agent permission table, and
	// surface each as a NON-BLOCKING stderr warning. This deliberately runs for
	// BOTH dry-run and live applies (a dry-run previews the warning), and it
	// NEVER converts emission into a hard error — install/update/accept-platform
	// must remain available as repair paths (the enforcing surface is the doctor
	// dead-grants check, which FAILs on dead allow/ask grants). The staged bytes
	// are the authoritative input: they include core tables, overlay
	// permission-pack agents, and transform-contributed ExtraBash exactly as
	// they were emitted by permconfig.EmitWithExtra inside renderSeamStaging.
	warnIfDeadGrants(ps.staging)

	// Prospective capability-coherence warning (task
	// git-routing-capability-coherence, O2): lint the STAGED opencode.jsonc
	// (the exact bytes this update proposes to write) against the resolved
	// core/gated-commit selection, mirroring warnIfDeadGrants — runs for BOTH
	// dry-run and live (a dry-run previews the warning), NEVER a hard error.
	// Catches selected-but-missing-agent-block / missing-caller-edge /
	// unselected-residue states in the emitted output before they ship. The
	// bootstrap blob is threaded so a greenfield full install lints against
	// the selection that actually drove the render.
	warnIfGatedCommitIncoherent(target, ps.staging, opts.Bootstrap)

	// Reviewer roster (H1b): hand the compiled roster's preview to the caller
	// and flag a legacy override. The legacy file is NOT an input of the
	// compiler, so a repo carrying both has two roster files — but only one
	// authority: since H2 both review consumers (the orchestrator prompt and
	// the reference loader) read the COMPILED roster alone when it is active,
	// so the legacy override no longer reaches a live review. This is a
	// WARNING, printed for dry-run and live alike, mirroring the warnings
	// above.
	//
	// The warning must say the override is no longer a live input (an
	// operator who believes it still steers the roster is being misled) and
	// must keep the file's ownership honest: the harness never writes it, so
	// whether to remove it stays the operator's decision. It carries the same
	// evidence clause as the generated artifact and README.agent.md
	// (resolver.RosterRuntimeEvidence: the mechanics are proven by the
	// scripted-model canary at one pinned OpenCode tag, nothing that needs a
	// real model is) and the restart caveat (a running opencode process keeps
	// the agent blocks and model bindings it loaded at startup).
	if ps.roster != nil {
		if opts.RosterPreview != nil {
			*opts.RosterPreview = ps.roster.roster.Preview()
		}
		if ps.roster.legacyOverride {
			fmt.Fprintf(os.Stderr, "seam: warning: %s is present while the review roster compiler is active; the compiler never reads and never writes that legacy override, and a live review now reads the COMPILED roster only (%s): the legacy override no longer changes the seats, roles, or tiers of a live review. Port any intent it still carries into the declaration file (%s) and run `vh-agent-harness update`; the override file is yours to keep or remove, the harness never writes it. Restart opencode after `update`: a running opencode process keeps the agent blocks and model bindings it loaded at startup.\n", resolver.LegacyOverrideRelPath, inlineEvidence(resolver.RosterRuntimeEvidence), resolver.RepoRosterDeclRelPath)
		}
	}

	// Stale compiled roster (H2): the compiler is bypassed (capability
	// unselected, or the mode disables it) but the live tree still holds a
	// compiled roster, which both review consumers would keep dispatching.
	// The render re-included the corpus placeholder so the managed path
	// overwrites the stale artifact; say so for dry-run and live alike, with
	// the same restart caveat as the legacy-override warning.
	if ps.rosterStaleReset {
		fmt.Fprintf(os.Stderr, "seam: notice: %s holds a compiled roster but the review roster compiler is not selected for this render — replacing the stale artifact with the uncompiled placeholder (a live review would otherwise keep dispatching the deselected roster; restart opencode after this update — a running opencode process keeps the agent blocks and model bindings it loaded at startup)\n", resolver.RosterArtifactRelPath)
	}

	// Pre-write cohort-link check (O4 Slice 2). Two-phase by design: a
	// plan-only (dry-run) Apply derives the per-path classes WITHOUT taking
	// any bytes from that plan's execution state; the effective .opencode/ JS
	// tree is then assembled from those classes (advancing/seeded → staged
	// bytes; preserved/diverged → the ACTUAL retained live bytes; adopter/
	// unmanaged files → live sweep; consumer-deleted paths omitted) and
	// scanned with eslink. The O3 boundary predicate refuses ONLY on proven
	// broken edges with a platform endpoint; unknowns never refuse (U6).
	//
	// A live refusal prints the full 6-element contract and returns
	// errCohortRefusal with ZERO writes performed (the refusal site precedes
	// the live Apply). Under --dry-run the same evidence prints as WOULD
	// REFUSE and the run continues to the normal plan preview, exiting 0
	// (Decision 1B). --allow-broken-cohort converts the refusal into a
	// full WARN printout and proceeds. The scan runs on BOTH dry-run and
	// live applies so a dry-run previews the refusal, mirroring
	// warnIfDeadGrants.
	applyOpts := substrate.ApplyOptions{
		ProjectRoot:              target,
		StagingDir:               ps.staging,
		Classifier:               ps.cls,
		HarnessVersion:           Version,
		TemplateSource:           corpus.CoreDir,
		Ref:                      "harness/" + Version,
		Answers:                  opts.Answers,
		DryRun:                   true, // phase 1: classes only; bytes come from staging/live, never the plan
		RegeneratedPlatformPaths: ps.effectiveRegen,
	}
	plan, planErr := substrate.Apply(ps.renderer, applyOpts)
	if planErr != nil {
		return nil, nil, fmt.Errorf("seam: cohort preflight plan: %w", planErr)
	}
	cohort, cerr := scanSeamCohort(target, ps, plan.Outcomes)
	if cerr != nil {
		return nil, nil, cerr
	}
	cohortDiagOut := opts.CohortDiagOut
	if cohortDiagOut == nil {
		cohortDiagOut = os.Stderr
	}
	if emitSeamCohortDiagnostics(cohortDiagOut, cohort, opts.DryRun, opts.AllowBrokenCohort) {
		return nil, nil, fmt.Errorf("seam: refusing to apply: %d proven broken cohort link(s) touch platform-managed files (full diagnostic above; recovery: %s; override: --allow-broken-cohort): %w",
			len(cohort.Refuse), cohortDocsPointer, errCohortRefusal)
	}

	// Retained body-only leaf prompt, dry-run only: this render registers no
	// declared seat, so no copy is staged, but the harness generated one for
	// an earlier declared seat and the file is still there. The live run
	// leaves it exactly as it is and says nothing (it is not a staged
	// outcome, so the plan cannot list it); the preview says so once, so a
	// dry-run never reads as "this update removes the file".
	dormant := ps.roster.declaredSeats() == 0
	if opts.DryRun {
		if notice := dormantLeafPromptNotice(target); dormant && notice != "" {
			fmt.Fprintf(os.Stderr, "seam: notice: %s\n", notice)
		}
	}
	// The origin-hash entry of that retained copy, read BEFORE the live
	// apply: Apply records only the paths it staged, so its store rewrite
	// drops the entry of an unstaged path while leaving the file untouched.
	// A fully-applied dormant generation puts the entry back
	// (preserveDormantLeafPromptOrigin), which is what keeps the retained
	// file recognizable as the harness's own — for the next update, and for
	// the refresh a re-declared seat performs on it.
	dormantOrigin, dormantLedgered := "", false
	if dormant && !opts.DryRun {
		dormantOrigin, dormantLedgered = dormantLeafPromptOrigin(target)
	}

	// Lineage (S1) records the INSTALL answers (project_name/slug) for the
	// answer-digest drift check; the S3 profile (features/overlays) is a separate
	// authority and must NOT enter the install-answer digest (else install→update
	// would false-flag answer drift the moment the profile exists). Render used
	// the merged answers inside prepareSeamStaging; Apply records the original
	// install answers below. allowed-commands.js and (post-migration) opencode.jsonc
	// are REGENERATED canonically on every apply — see ps.effectiveRegen and
	// effectiveRegeneratedPaths for the F6 coordination hook that gates
	// opencode.jsonc's regenerated admission on a recorded origin entry.
	var report *substrate.ApplyReport
	if opts.DryRun {
		// The phase-1 plan IS the dry-run report (Apply with DryRun:true
		// already returned exactly what a dry-run apply returns: the full
		// outcome plan with WriteNotAttempted states and zero writes).
		report = plan
	} else {
		if seamApplyFaultHook != nil {
			seamApplyFaultHook(target)
		}
		applyOpts.DryRun = false
		report, err = substrate.Apply(ps.renderer, applyOpts)
	}
	if err != nil {
		// The plan IS nil here (Apply returns no plan alongside an error), so
		// only the report can carry anything — and after a LIVE apply it is
		// the partial report: Apply returns it populated when it fails AFTER
		// its managed writes landed (the origin-hash store or the lineage
		// record could not be persisted), carrying every write state reached
		// before the failure. It is returned WITH the error, never discarded:
		// a caller that accounts for live bytes (the fleet, which compares a
		// pre-snapshot against the planned writes) must see which writes
		// landed to finish its accounting instead of dereferencing a nil
		// report. Before any write the report is nil, exactly as before.
		return report, nil, fmt.Errorf("seam: apply: %w", err)
	}

	// Stale-preserve cohort-skew capture (origin-hash both-moved). This MUST
	// run while the staging dir is still alive — cleanup (deferred above)
	// removes it when seamApply returns, and the staged bytes are the incoming
	// corpus this warning is about. The origin store read is tolerant and
	// AFTER Apply: for every ConsumerEdit-preserved path the store carries the
	// SAME origin planOutcome measured against (dry-run leaves it untouched; a
	// fully-applied generation carries the prior origin forward for diverged
	// paths; a partially-failed generation returns before the store rewrite),
	// so re-reading here observes exactly the divergence baseline Apply used.
	stalePreserved, serr := stalePreservedPaths(target, report.Outcomes, ps.staging)
	if serr != nil {
		return report, nil, fmt.Errorf("seam: load origin-hash store: %w", serr)
	}

	// Orphan detection (P1-LINEAGE-002, report-only v1). Load the prior
	// rendered-outputs manifest recorded at the PREVIOUS successful render and
	// compare it against the skill records just rendered. A DEFINITE orphan is a
	// prior record whose producing overlay SOURCE is now MISSING (not merely a
	// deselected pack) while its destination file still sits on disk — those are
	// preserved in place and surfaced via report.Orphans for operator visibility.
	// The source check opens the producer pack BY NAME (independent of whether it
	// is currently selected) and probes the recorded source-relative path.
	//
	// This runs for BOTH dry-run and live apply: dry-run must surface orphans
	// (the bug report required update --dry-run visibility) and live apply must
	// surface them in its normal report. The manifest is NEVER written on dry-run
	// (see the persistence step after the post-apply side effects below).
	overlaySkillChecker := overlaySkillSourceChecker{target: target}
	prior, perr := renderstate.ReadNoFollow(target)
	if perr != nil {
		if errors.Is(perr, safewrite.ErrNonRegular) || errors.Is(perr, safewrite.ErrUnsupported) {
			return report, stalePreserved, fmt.Errorf("seam: load rendered-outputs manifest: %w", perr)
		}
		// A present-but-unreadable manifest is warned, not fatal: the operator
		// still gets a successful apply, just without orphan visibility this run.
		// A missing manifest (nil,nil) is the normal first-run / bootstrap case.
		fmt.Fprintf(os.Stderr, "seam: warning: rendered-outputs manifest unreadable (%v); orphan reporting skipped this run\n", perr)
		prior = nil
	}
	// Tri-state orphan detection: an INDETERMINATE source (unreadable /
	// transient / permission) is warned to stderr and skipped — it is NEVER
	// classified as a definite orphan. Only a CONFIRMED-missing source (pack
	// gone or source file gone) whose destination is still on disk is a definite
	// preserved orphan.
	report.Orphans = renderstate.Compare(prior, ps.skillRecords, overlaySkillChecker, target, os.Stderr)

	// Preserved-wording update note (F3 H1 resolution, task
	// git-routing-capability-coherence): when this apply PRESERVES an
	// adopter-edited routing doc (ActionManagedDiverged — never clobbered),
	// call out that this release's routing guidance became capability-
	// conditional so the operator re-adopts the new wording deliberately.
	// Runs on the report (plan outcomes on dry-run, executed outcomes live).
	warnIfRoutingWordingPreserved(report)

	// Dry-run: substrate.Apply wrote nothing (it returned the plan only). Skip
	// every side-effecting post-apply step too — the proposal ledger append, the
	// run-shape seed, and the AGENTS.md compose all WRITE to the live tree. The
	// returned report is a pure preview (the stale-preserve set is part of it).
	if opts.DryRun {
		// While the staging dir is still alive: when the plan writes the
		// config, the staged bytes are what the live apply would put there
		// (writeArmedManaged copies them for exactly these two actions; the
		// config is never armed-merged).
		if opts.PlannedConfig != nil {
			for _, o := range report.Outcomes {
				if o.Path == opencodeJSONCRel && (o.Action == substrate.ActionManagedOverwrite || o.Action == substrate.ActionProjectSeeded) {
					if data, rerr := os.ReadFile(filepath.Join(ps.staging, o.Path)); rerr == nil {
						*opts.PlannedConfig = data
					}
					break
				}
			}
		}
		return report, stalePreserved, nil
	}

	// Slice 5.3: record every armed-file conflict the apply surfaced but did not
	// auto-resolve (ActionArmedProposal outcomes) into the proposal ledger
	// (.vh-agent-harness/proposals.jsonl). The live instance is left untouched
	// (apply wrote nothing for it); the ledger is the durable, reviewable record
	// an operator lists via `vh-agent-harness proposals`. Append-only across updates.
	//
	// This runs BEFORE and INDEPENDENTLY of the generation-complete manifest
	// gate below: a proposal is an armed-conflict record (WriteNotAttempted — a
	// needs-decision outcome), not a success record, so it is correct to append
	// it even on a partially-failed generation. A ledger entry's presence does
	// NOT claim the generation fully applied.
	if n := len(report.Proposals); n > 0 {
		records := make([]proposals.Record, 0, n)
		for _, o := range report.Outcomes {
			if o.Action == substrate.ActionArmedProposal && len(o.Proposals) > 0 {
				records = append(records, proposals.Record{
					Path:      o.Path,
					Class:     string(o.Class),
					Proposals: o.Proposals,
				})
			}
		}
		if _, lerr := proposals.Append(target, "harness/"+Version, records); lerr != nil {
			// A ledger write failure does not undo a successful apply; surface it
			// on stderr so the operator knows the conflict was not recorded.
			fmt.Fprintf(os.Stderr, "seam: warning: proposal ledger write failed: %v\n", lerr)
		}
	}

	// Seed the S4 runtime shape (the config-authority model S4). The runtime verbs
	// (exec/shell/up/down/logs/ps) read .vh-agent-harness/run-shape.yml FIRST to
	// resolve the backend. Without a seeded run-shape, a fresh seam install
	// resolves no backend and the verbs are inert. The seed is the documented
	// "platform seeds a minimal default on first install and refuses to clobber"
	// behavior: host-shell is the safe, no-container default (works for any
	// repo, including web-less). It is written ONLY when the project instance is
	// absent (S4 is project_owned); an existing run-shape is never overwritten.
	if err := seedRunShapeDefault(target); err != nil {
		// A seed failure does not undo a successful apply; surface it so the
		// operator knows the runtime verbs may be inert until run-shape exists.
		fmt.Fprintf(os.Stderr, "seam: warning: run-shape seed failed: %v\n", err)
	}

	// Compose AGENTS.md from the managed generic rules (AGENTS.core.md) + the
	// project's domain mission (AGENTS.mission.md), when the project has adopted
	// the split. Opt-in and backward-safe (see composeAgentsMd).
	if err := composeAgentsMd(target); err != nil {
		fmt.Fprintf(os.Stderr, "seam: warning: AGENTS.md compose failed: %v\n", err)
	}

	// Seed the per-agent model files referenced by opencode.jsonc
	// ({file:./.local/config/agent-model/<agent>}). They are gitignored,
	// operator-managed: seeded EMPTY here so OpenCode finds the files (a missing
	// {file:} ref breaks config load), then the operator fills in a model id.
	// doctor warns while they are empty.
	if err := seedAgentModelDefaults(target); err != nil {
		fmt.Fprintf(os.Stderr, "seam: warning: agent-model seed failed: %v\n", err)
	}

	// Persist the rendered-outputs manifest after a non-dry-run apply (and after
	// the post-apply side effects above) — but ONLY when the generation fully
	// applied (the gate enforced immediately below). The manifest is the
	// provenance record that lets a FUTURE run distinguish a real orphan (source
	// removed) from a merely-deselected pack, so it must never claim a
	// generation whose tracked overlay-skill writes did not all land. It carries
	// the lineage's last-successful-update id as its successful_render_id so the
	// two records stay correlated.
	//
	// Lifecycle: NextManifest merges the fresh skill records (this render) with
	// stale prior records whose source is still missing but whose destination is
	// still present (so an orphan keeps reporting across runs until the operator
	// removes the destination or restores the source). Write is atomic
	// (temp-file + rename); a write failure is warned, NOT rolled back — the live
	// tree writes are real and orphan reporting will simply be one generation
	// stale until the next non-dry-run apply that passes the gate.
	//
	// Generation-level gate (P1-SUBSTRATE-001, subsuming the P1-LINEAGE-002 v1.1
	// tracked-overlay-skill gate). When the generation did not fully apply
	// (substrate.Apply reported GenerationFullyApplied=false — at least one live
	// write failed), substrate.Apply already did NOT advance lineage, and the
	// manifest must NOT persist either: it is correlated with lineage's
	// last-successful-update id, and persisting it now would claim a render id
	// for a generation whose writes did not all land. Leave the prior manifest
	// byte-for-byte intact; orphan reporting stays one generation behind until a
	// fully-applied run. This is STRICTER than the v1.1 gate (which gated only
	// on tracked overlay-skill destinations): any live-write failure now gates,
	// because lineage — which the manifest correlates with — also gates on any
	// failure.
	if !report.GenerationFullyApplied {
		failed := failedWriteOutcomes(report.Outcomes)
		paths := make([]string, len(failed))
		for i, o := range failed {
			paths[i] = o.Path
		}
		fmt.Fprintf(os.Stderr, "seam: warning: generation did not fully apply — %d live write(s) failed (%s); lineage NOT advanced and rendered-outputs manifest NOT persisted (prior records left intact). Re-run after fixing the underlying write failure.\n", len(failed), strings.Join(paths, ", "))
		for _, o := range failed {
			if o.Note != "" {
				fmt.Fprintf(os.Stderr, "seam: failed write %s: %s\n", o.Path, o.Note)
			}
		}
		return report, stalePreserved, nil
	}

	// The origin-hash entry of a retained body-only leaf prompt is put back
	// only NOW: the generation fully applied, so Apply has rewritten the
	// store (it records only the paths it staged, and a dormant render
	// stages no copy). The file itself was never touched. A failed write is
	// a warning, never a rollback: the live writes above are real — but
	// without the entry a later update that declares a seat again will
	// refuse the file as not generated by the harness until it is adopted
	// explicitly, which is what the warning says.
	if dormantLedgered {
		if perr := preserveDormantLeafPromptOrigin(target, dormantOrigin); perr != nil {
			fmt.Fprintf(os.Stderr, "seam: warning: the origin-hash record of the retained body-only leaf prompt %s could not be kept (%v) — the file itself is untouched; a later update that declares a reviewer seat will refuse it as not generated by the harness until it is adopted with `vh-agent-harness accept-platform %s`\n", resolver.LeafPromptRelPath, perr, resolver.LeafPromptRelPath)
		}
	}

	renderID := ""
	if lin, lerr := lineage.ReadNoFollow(target); lerr == nil && lin != nil {
		renderID = lin.Render.LastSuccessfulUpdateID
	} else if lerr != nil && (errors.Is(lerr, safewrite.ErrNonRegular) || errors.Is(lerr, safewrite.ErrUnsupported)) {
		fmt.Fprintf(os.Stderr, "seam: warning: post-apply lineage read refused (%v); rendered-outputs manifest render id left empty\n", lerr)
	}
	next := renderstate.NextManifest(prior, ps.skillRecords, overlaySkillChecker, target, renderID)
	if werr := next.Write(target); werr != nil {
		fmt.Fprintf(os.Stderr, "seam: warning: rendered-outputs manifest write failed (%v); orphan reporting will be stale until the next successful update\n", werr)
	}
	return report, stalePreserved, nil
}

// stalePreservedPaths returns the "both-moved" subset of ConsumerEdit-preserved
// outcomes: paths where the incoming staged (corpus) hash differs from the
// recorded origin hash. Per the precision rule, BOTH sides must have moved —
// incoming != origin AND live != origin. live != origin is implied by the
// ConsumerEdit classification itself (ClassifyPreserved only returns
// ConsumerEdit when the live hash diverged from the recorded origin), so the
// additional test here is incoming != origin. A mere live != incoming
// difference (staged == origin: the platform re-rendered the same bytes the
// consumer's base was recorded from) is an ordinary preserved edit and does
// NOT enter this set.
//
// LIFECYCLE CONTRACT: the staged bytes only exist while the seam staging dir
// is alive. Call this from inside seamApply (after substrate.Apply, before
// the deferred cleanup runs) — never from a caller holding only the report,
// whose StagingDir has already been removed.
//
// Origin-store truth across apply modes: the tolerant re-read AFTER Apply
// observes the same origin planOutcome measured against for these paths
// (dry-run: untouched store; fully applied: diverged origins carried forward
// verbatim; partially failed: Apply returns before rewriting the store). A
// missing/unreadable store or an unreadable staged file simply yields no
// entry (the warning is silent when staleness cannot be proven — the ordinary
// preservation listing still prints).
//
// Doctor's checkManagedDrift derives the SAME both-moved split independently
// (its staging is its own re-render), so update-time creation and
// detection-time observation agree on the condition while sharing the
// managedfile classification.
func stalePreservedPaths(target string, outcomes []substrate.FileOutcome, staging string) ([]string, error) {
	originStore, err := originhash.ReadNoFollow(target)
	if err != nil {
		if errors.Is(err, safewrite.ErrNonRegular) || errors.Is(err, safewrite.ErrUnsupported) {
			return nil, err
		}
		return nil, nil
	}
	if originStore == nil {
		return nil, nil
	}
	var stale []string
	for _, o := range outcomes {
		if o.Action != substrate.ActionManagedDiverged || o.PreservedReason != managedfile.ConsumerEdit {
			continue
		}
		origin, ok := originStore.Lookup(o.Path)
		if !ok || origin == "" {
			continue
		}
		staged, err := os.ReadFile(filepath.Join(staging, filepath.FromSlash(o.Path)))
		if err != nil {
			continue
		}
		if originhash.Digest(staged) != origin {
			stale = append(stale, o.Path)
		}
	}
	return stale, nil
}

// failedWriteOutcomes returns the subset of outcomes whose typed live-write
// state is WriteFailed. It is the diagnostic helper for the generation-level
// manifest/lineage gate (P1-SUBSTRATE-001), surfacing WHICH files failed so the
// operator-facing warning can name them. Reuses FileOutcome.WriteState (v1.1).
func failedWriteOutcomes(outcomes []substrate.FileOutcome) []substrate.FileOutcome {
	var failed []substrate.FileOutcome
	for _, o := range outcomes {
		if o.WriteState == substrate.WriteFailed {
			failed = append(failed, o)
		}
	}
	return failed
}

// overlaySkillSourceChecker implements renderstate.SourceChecker for the
// overlay-skill orphan path. It answers the TRI-STATE source state for a record
// — opening the producer pack BY NAME (independent of whether the pack is
// currently selected in the live profile) and probing the recorded
// source-relative path inside the pack's FS.
//
// This is the provenance check that distinguishes a real orphan (source
// removed from its pack, or the whole pack removed) from a merely-deselected
// pack (source still present, just not selected this render) and from an
// UNREADABLE source (permission / transient / malformed pack). Only a CONFIRMED
// absence is SourceMissing (a definite-orphan candidate); anything unreadable
// is SourceIndeterminate (warned + skipped — a transient error must never
// produce a false-positive orphan).
type overlaySkillSourceChecker struct{ target string }

func (c overlaySkillSourceChecker) CheckSource(rec renderstate.Record) renderstate.SourceState {
	// Probe the project-local producer pack dir directly. OpenPackFor swallows
	// a non-ErrNotExist stat error on it (permission / ENOTDIR / transient)
	// and falls back to the embedded pack; if the embedded pack is also absent
	// it surfaces fs.ErrNotExist, which would otherwise false-positive as
	// SourceMissing. A transient/unreadable producer-pack state must classify
	// as SourceIndeterminate so a transient error never produces a
	// false-positive orphan (the tri-state contract this checker enforces).
	projDir := filepath.Join(c.target, filepath.FromSlash(overlay.ProjectOverlaysSubdir), rec.OverlayPack)
	if _, err := os.Stat(projDir); err != nil && !errors.Is(err, fs.ErrNotExist) {
		return renderstate.SourceIndeterminate
	}
	pack, err := overlay.OpenPackFor(c.target, rec.OverlayPack)
	if err != nil {
		// A confirmed-absent pack (embedded FS has no such dir) wraps
		// fs.ErrNotExist → SourceMissing. Any other open error (unreadable,
		// transient, malformed) → SourceIndeterminate (do not false-positive).
		if errors.Is(err, fs.ErrNotExist) {
			return renderstate.SourceMissing
		}
		return renderstate.SourceIndeterminate
	}
	if _, err := fs.ReadFile(pack.FS, rec.SourceRelativePath); err != nil {
		// Source file gone from the pack → confirmed missing. Anything else
		// (permission, transient I/O) → indeterminate.
		if errors.Is(err, fs.ErrNotExist) {
			return renderstate.SourceMissing
		}
		return renderstate.SourceIndeterminate
	}
	return renderstate.SourcePresent
}

// agentModelRefRe matches the per-agent model-file references opencode.jsonc
// carries. It admits EVERY spelling below the selector directory, a selector
// legally named with "<" or ">" included; the literal `<name>` example is
// excluded by the validator (fileRefRel), not here.
var agentModelRefRe = regexp.MustCompile(`\{file:\./(\.local/config/agent-model/[^}]+)\}`)

// agentModelDirRel is the repository-relative directory every per-agent model
// selector lives under: a {file:} reference is a selector only BELOW it.
const agentModelDirRel = ".local/config/agent-model"

// seedAgentModelDefaults creates each .local/config/agent-model/<agent> file
// referenced by the live opencode.jsonc that does not yet exist, as an EMPTY
// file. These are project-local, gitignored, operator-managed model selections;
// seeding them empty keeps OpenCode's config load working (no missing-file
// error) while leaving the actual model choice to the operator.
//
// opencode.jsonc is a PRESERVED file in two states (project_owned by override,
// or unknown-baseline before its origin entry exists), so its references are
// consumer input, not harness output. Only a reference the matcher admits
// (agentModelRefRe: the {file:./.local/config/agent-model/…} spelling) is a
// selector here; every other {file:} reference — an absolute path, a path
// outside the selector directory, one spelled without the leading "./" — is
// passed over in silence: never created, never named, no warning. A selector
// is validated first (fileRefRel), and one that would leave the repository —
// a ".." segment, or a parent that is a symbolic link to a location outside
// it — is skipped and named on stderr. It is never created, and nothing is
// read for it.
// The file itself is read through the inspect-first reader: a non-regular entry
// at its path yields nothing here (the apply's destination preflight refused it
// with its own message before any write), so a named pipe is never opened.
//
// An entry of ANY kind already at a selector path is left alone: an existing
// selector is never overwritten, and a link at the path (dangling included) is
// never followed. Creation goes directly through safewrite.Seed
// (O_CREAT|O_EXCL|O_NOFOLLOW|O_NONBLOCK), so both standing entries and entries
// racing in before creation hit EEXIST and are preserved as a normal skip
// without any check-then-create TOCTOU window.
func seedAgentModelDefaults(target string) error {
	e := readLiveEntry(target, opencodeJSONCRel)
	switch e.state {
	case liveEntryAbsent, liveEntryNotRegular:
		return nil
	case liveEntryUnreadable:
		return fmt.Errorf("read %s: %w", opencodeJSONCRel, e.err)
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
			fmt.Fprintf(os.Stderr, "seam: warning: %s references %s, which the harness refuses to seed (%s); nothing was created for it — repair the reference by hand\n",
				opencodeJSONCRel, fileRefDisplay(raw), refusal)
			continue
		case rel == "":
			continue // never a path to create
		}
		p := filepath.Join(target, filepath.FromSlash(rel))
		if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
			return err
		}
		if _, err := safewrite.Seed(p, nil, 0o644); err != nil {
			return err
		}
	}
	return nil
}

// fileRefDisplay returns a {file:} reference in ONE canonical spelling for a
// report, whatever the operator wrote and whichever matcher found it (the
// selectors' matcher captures the path without the leading "./", doctor's
// with it): `{file:./<path>}` for a relative reference, `{file:<path>}` for
// an absolute one. One spelling is what lets two collectors of the same
// reference dedupe it.
func fileRefDisplay(raw string) string {
	s := strings.TrimPrefix(raw, "./")
	if filepath.IsAbs(filepath.FromSlash(s)) {
		return "{file:" + s + "}"
	}
	return "{file:./" + s + "}"
}

// fileRefExample is the literal example of a selector reference that the
// opencode.jsonc template's header comment carries
// (`{file:./.local/config/agent-model/<name>}`). It is a placeholder, not a
// reference: nothing reads, creates, tracks, or reports it. (The renderer
// drops that comment, so it reaches the validator only when it is written
// into a live config by hand — which is exactly the case the exact-token
// rule below must not confuse with a selector legally named with "<".)
const fileRefExample = "<name>"

// fileRefRel validates ONE {file:} capture of the live opencode.jsonc for a
// caller that would join it to target and read, or create, what it names. It
// returns the repository-relative path of a valid reference, or a refusal that
// names the rule the reference broke. isRef is false when the capture is not a
// reference at all — an empty capture, or the header comment's literal
// `<name>` example — and the caller skips it: nothing is read, created,
// tracked, or reported for it. `under` ("" for none) additionally confines
// the reference to one repository-relative directory.
//
// The rules, in order — a reference that breaks any one is refused, which
// means it is never read and never created:
//   - separators normalize (`/` and `\` both name the same path);
//   - an absolute path is refused, and so is ANY ".." segment, whatever the
//     cleaned path would come to (a lexical `..` filter is not enough: it
//     judges the spelling, not the directory the reference resolves to);
//   - the cleaned path must be strictly under `under` when one is given;
//   - the reference's EXISTING ancestry must resolve to the repository root or
//     below it (fileRefParentInside): a symbolic link anywhere along the way
//     sends the reference wherever it points, and that is refused.
//
// Only the exact `<name>` token is the example. A selector legally named with
// "<" — `<build>`, say — is a reference like any other: it is seeded, tracked,
// or refused by name, never silently dropped. (A ".." segment is refused
// before the example is recognised, so a spelling that merely cleans to the
// example is still named.)
//
// It opens nothing: only os.Lstat, filepath.EvalSymlinks and string rules.
func fileRefRel(target, raw, under string) (rel, refusal string, isRef bool) {
	if raw == "" {
		return "", "", false
	}
	s := strings.TrimPrefix(raw, "./")
	if filepath.IsAbs(filepath.FromSlash(s)) {
		return "", "it is an absolute path", true
	}
	for _, sep := range []string{"/", `\`} {
		for _, seg := range strings.Split(s, sep) {
			if seg == ".." {
				return "", `its path contains a ".." segment`, true
			}
		}
	}
	clean := filepath.ToSlash(filepath.Clean(filepath.FromSlash(s)))
	if clean == fileRefExample || clean == agentModelDirRel+"/"+fileRefExample {
		return "", "", false // the literal <name> example of the header comment
	}
	if clean == "." {
		return "", "it names no file under the repository", true
	}
	if under != "" && !strings.HasPrefix(clean, under+"/") {
		return "", "it is not under " + under + "/", true
	}
	if reason := fileRefParentInside(target, clean); reason != "" {
		return "", reason, true
	}
	return clean, "", true
}

// fileRefParentInside refuses a reference whose existing ancestry resolves
// outside the repository. The nearest EXISTING ancestor of the reference's
// PARENT (by os.Lstat; nothing is opened) is resolved with EvalSymlinks and
// must be the repository root itself or below it. Because that ancestor is the
// first one that exists, a symbolic link on the way down — the parent itself,
// or a directory above it — is always part of the resolved chain, so a link to
// a location outside the repository is caught whatever its depth. (On a fresh
// install the selector directory does not exist yet and the ancestor is the
// root itself, which is allowed.) An ancestor that exists but cannot be
// resolved, or cannot be inspected, is refused too.
func fileRefParentInside(target, rel string) string {
	root, err := filepath.EvalSymlinks(target)
	if err != nil {
		return "the repository root cannot be resolved"
	}
	cur := filepath.Dir(filepath.Join(target, filepath.FromSlash(rel)))
	for {
		if _, lerr := os.Lstat(cur); lerr == nil {
			resolved, rerr := filepath.EvalSymlinks(cur)
			if rerr != nil {
				return "its parent directory cannot be resolved"
			}
			if resolved != root && !pathUnder(resolved, root) {
				return "its parent directory is a symbolic link to a location outside the repository"
			}
			return ""
		} else if !errors.Is(lerr, fs.ErrNotExist) {
			return "its parent directory cannot be inspected"
		}
		parent := filepath.Dir(cur)
		if parent == cur {
			return "its parent directory cannot be resolved"
		}
		cur = parent
	}
}

// pathUnder reports whether path p lies strictly inside directory dir, by
// spelling (both are cleaned; neither is resolved). p == dir is NOT "under".
func pathUnder(p, dir string) bool {
	if p == "" || dir == "" {
		return false
	}
	rel, err := filepath.Rel(dir, p)
	if err != nil || rel == "." || rel == ".." {
		return false
	}
	return !strings.HasPrefix(rel, ".."+string(filepath.Separator)) && !filepath.IsAbs(rel)
}

// --- project inputs: inspected before they are opened -------------------------
//
// Three project-owned inputs are read on the update path by what used to be a
// plain os.ReadFile: .vh-agent-harness/AGENTS.mission.md (composeAgentsMdBytes,
// below), .vh-agent-harness/docs-overrides.yml (readDocsOverrides) and
// .vh-agent-harness/project.config.json (readProjectConfig). os.ReadFile opens
// first, so a named pipe at any of them blocked `update` — and the fleet's
// sequential loop behind it — until a writer appeared, with no guard placed
// before the read to stop it. None of the three is a destination the apply
// writes, so the apply's destination preflight never saw them; two of them
// are read again AFTER the live writes have landed (the mission source by the
// composer, the overrides by the context-doc materializer), where a refusal
// would come too late to keep the tree unchanged.
//
// They now go through the inspect-first reader like every managed path
// (readLiveEntry): os.Lstat decides what sits at the path, and only a regular
// file is opened. A project input is an OPERATOR file, not a managed path, and
// it has always been read through a symbolic link (a dotfiles manager keeps
// the real file elsewhere) — that is the one difference from a managed path,
// where a link is refused as what it is: the link's target is inspected
// (os.Stat, which resolves the chain and opens nothing) and read only when it
// is a regular file. Everything else that is not a regular file — a named
// pipe, a socket, a device, a directory, or a link to one — is refused by kind
// and never opened.
//
// The refusal is given BEFORE any write (refuseNonRegularProjectInputs), so
// `update` and the fleet fail closed with nothing written. An absent input and
// an unreadable one keep the behavior each reader always had: absence is the
// greenfield default, and a read that fails for any other reason is the
// reader's own existing error (the composer) or its existing ignore (the
// overrides and the project config).
//
// The scope is these three inputs plus the managed core source beside the
// mission (the same reader, so doctor's composition check cannot block on it
// either). The target FILE a docs override points at is still read by a plain
// read (resolveDocBody).

// The project inputs, repository-relative and slash-separated.
const (
	agentsMissionRel = runshape.DirName + "/AGENTS.mission.md"
	agentsCoreRel    = runshape.DirName + "/AGENTS.core.md"
	docsOverridesRel = runshape.DirName + "/docs-overrides.yml"
	projectConfigRel = runshape.DirName + "/project.config.json"
)

// projectInputRels are the inputs refuseNonRegularProjectInputs inspects, in
// the order the refusal names them. The managed core source (AGENTS.core.md)
// is deliberately not listed: it is a managed destination the apply writes,
// so the destination preflight already refuses every non-regular entry there
// (a symbolic link included) before any write; and when it is read — by the
// composer and by doctor's composition check — that read goes directly through
// readManagedCoreInput (safewrite.ReadRegularNoFollow), so a symbolic link or
// any other non-regular entry there is refused and never followed or opened.
var projectInputRels = []string{agentsMissionRel, docsOverridesRel, projectConfigRel}

// errNonRegularInput is the sentinel behind the refusal of a project input
// path that holds an entry which is not a regular file, so a caller can
// classify the refusal with errors.Is whatever wraps it.
var errNonRegularInput = errors.New("a project input path holds an entry that is not a regular file")

// nonRegularInputError is the refusal for an input path occupied by an entry
// that is not a regular file (a named pipe, a socket, a device, a directory,
// or — for a managed source or a link to a non-regular target — a symbolic
// link): it names the path, the kind, and the one remedy. The path is
// repository-relative, so the message never carries a resolved path.
type nonRegularInputError struct {
	path    string // repository-relative, slash-separated
	kind    string // what sits at the path, in the words every surface prints
	managed bool   // true for managed sources (no-follow; links are refused)
	cause   error  // optional underlying error (e.g. *safewrite.NonRegularError)
}

func (e *nonRegularInputError) Error() string {
	if e.managed {
		return fmt.Sprintf("%s is %s, not a regular file; the managed file is never followed or opened unless it is a regular file (an open on a named pipe blocks until a writer appears). Remove or move the entry aside by hand, then re-run the command", e.path, e.kind)
	}
	return fmt.Sprintf("%s is %s, not a regular file; the project input is inspected before it is opened and an entry that is not a regular file is never read (an open on a named pipe blocks until a writer appears). Remove or move the entry aside by hand, then re-run the command", e.path, e.kind)
}

func (e *nonRegularInputError) Unwrap() []error {
	if e.cause != nil {
		return []error{errNonRegularInput, e.cause}
	}
	return []error{errNonRegularInput}
}

// asNonRegularInput returns err when it is the typed refusal (wrapped or not)
// and nil otherwise, for the readers that have no use for a read error beyond
// the behavior they always had.
func asNonRegularInput(err error) error {
	var nr *nonRegularInputError
	if errors.As(err, &nr) {
		return err
	}
	return nil
}

// readProjectInput inspects the repository-relative project input rel under
// target and reads it only when it is a regular file. It returns the bytes and
// true for a regular file (a symbolic link to one included) and nothing and
// false for an absent input (a dangling link reads as absent, as it always
// has). Everything else is an error: the typed refusal for an entry that is
// not a regular file, and the read's own error wrapped as "read <rel>" for an
// input that could not be inspected or read — the same text a plain read
// returned for the composer's sources. Nothing here writes or prints.
func readProjectInput(target, rel string) (raw []byte, present bool, err error) {
	if target == "" {
		return nil, false, nil
	}
	e := readLiveEntry(target, rel)
	switch e.state {
	case liveEntryAbsent:
		return nil, false, nil
	case liveEntryRegular:
		return e.bytes, true, nil
	case liveEntryUnreadable:
		return nil, false, fmt.Errorf("read %s: %w", rel, e.err)
	}
	if e.info == nil || e.info.Mode()&os.ModeSymlink == 0 {
		return nil, false, &nonRegularInputError{path: rel, kind: e.kind()}
	}
	// A symbolic link: the input has always been read through it, so the
	// target is inspected — os.Stat resolves the chain and opens nothing —
	// and read only when it is a regular file. The link and the target are
	// two syscalls apart, the same exposure the plain read always had.
	live := filepath.Join(target, filepath.FromSlash(rel))
	resolved, serr := os.Stat(live)
	switch {
	case serr == nil && resolved.Mode().IsRegular():
		raw, rerr := os.ReadFile(live)
		if rerr != nil {
			return nil, false, fmt.Errorf("read %s: %w", rel, rerr)
		}
		return raw, true, nil
	case errors.Is(serr, fs.ErrNotExist):
		return nil, false, nil
	case serr != nil:
		return nil, false, fmt.Errorf("read %s: %w", rel, serr)
	}
	kind := liveEntry{state: liveEntryNotRegular, info: resolved}.kind()
	return nil, false, &nonRegularInputError{path: rel, kind: e.kind() + " to " + kind}
}

// refuseNonRegularProjectInputs inspects, before any plan is built and any
// write is attempted, every project input the update path reads (projectInputRels).
// An entry that is not a regular file at one of them refuses the whole run,
// naming the path, the kind and the remedy and stating that nothing was
// written — for install, update and the dry-run preview alike, so the preview
// is the refusal the live run gives. It runs for `update` and the fleet at
// the top of executeRepoUpdate and again at the top of every apply
// (seamApply), which is where install meets it. Nothing is opened to find
// out: the kind comes from os.Lstat alone (os.Stat for a link's target). An
// input that is absent or could not be read is not this inspection's to
// report — each reader keeps its own behavior for those.
func refuseNonRegularProjectInputs(target string) error {
	if target == "" {
		return nil
	}
	for _, rel := range projectInputRels {
		if _, _, err := readProjectInput(target, rel); err != nil {
			if rerr := asNonRegularInput(err); rerr != nil {
				return fmt.Errorf("nothing was written: %w", rerr)
			}
		}
	}
	return nil
}

// composeAgentsMd assembles the agent-facing <target>/AGENTS.md as the managed
// generic rules (.vh-agent-harness/AGENTS.core.md) followed by the project's
// domain mission (.vh-agent-harness/AGENTS.mission.md), implementing the
// documented "core first, then mission" composition.
//
// The two SOURCE files live under .vh-agent-harness/ (the config space), NOT at
// the repo root — only the composed AGENTS.md is agent-facing, so an agent
// exploring the repo never reads the half-documents as authoritative and sees
// duplicated rules. The seam concatenates the sources into the single root
// AGENTS.md that opencode loads.
//
// It is OPT-IN and backward-safe: it runs ONLY when the project supplies
// .vh-agent-harness/AGENTS.mission.md. A project that has not adopted the split
// (no mission source) keeps its own root AGENTS.md untouched — the seam never
// clobbers a hand-authored AGENTS.md. When a mission source is present, AGENTS.md
// becomes a generated artifact regenerated on every install/update, so its
// generic half always tracks the platform while the mission half stays
// project-owned.
// composedAgentsRel is the repository-relative path of the AGENTS.md the seam
// composes at the root: the one spelling the composer, the apply's
// destination preflight and the update path's accounting share.
const composedAgentsRel = "AGENTS.md"

func composeAgentsMd(target string) error {
	body, present, err := composeAgentsMdBytes(target)
	if err != nil {
		return err
	}
	if !present {
		return nil // opt-in: no mission source → leave AGENTS.md alone
	}
	// writePostApply, never a plain write: a symbolic link or any other
	// non-regular entry at the path is refused, never truncated onto. The
	// apply's destination preflight refuses it before any write; this is the
	// second line for an entry that changed under the run.
	if err := writePostApply(target, composedAgentsRel, body); err != nil {
		return fmt.Errorf("compose AGENTS.md: %w", err)
	}
	return nil
}

// readManagedCoreInput reads a managed source (such as
// .vh-agent-harness/AGENTS.core.md) through safewrite.ReadRegularNoFollow
// (O_RDONLY|O_NOFOLLOW|O_NONBLOCK + descriptor Fstat regular-file validation).
// Unlike readProjectInput, it NEVER follows a symbolic link: a symlink (live or
// dangling), directory, named pipe, socket, or device is refused with an
// actionable error naming rel and the entry kind (wrapping both
// errNonRegularInput and safewrite.ErrNonRegular), aborting composition. An
// absent file returns (nil, false, nil).
func readManagedCoreInput(target, rel string) (raw []byte, present bool, err error) {
	if target == "" {
		return nil, false, nil
	}
	live := filepath.Join(target, filepath.FromSlash(rel))
	raw, rerr := safewrite.ReadRegularNoFollow(live)
	if rerr == nil {
		return raw, true, nil
	}
	if errors.Is(rerr, fs.ErrNotExist) {
		return nil, false, nil
	}
	if errors.Is(rerr, safewrite.ErrNonRegular) {
		kind := "a non-regular entry"
		var nr *safewrite.NonRegularError
		if errors.As(rerr, &nr) && nr.Kind != "" {
			kind = nr.Kind
		}
		return nil, false, &nonRegularInputError{path: rel, kind: kind, managed: true, cause: rerr}
	}
	return nil, false, fmt.Errorf("read %s: %w", rel, rerr)
}

// composeAgentsMdBytes computes the composed AGENTS.md body the seam WOULD write
// for target: feature-gated AGENTS.core.md + "\n\n" + AGENTS.mission.md (the
// exact bytes composeAgentsMd writes). It is the shared composition core reused
// by the write path (seam install/update) and the read-only agents-composition
// doctor check, so the two can NEVER disagree on what "composed" means.
//
// It returns (nil, false, nil) when the mission source is absent (opt-in: the
// project has not adopted the core/mission split) OR the core source is absent,
// matching composeAgentsMd's no-op conditions exactly. A read/template error is
// returned as the error value — including the refusal of a non-regular entry
// (AGENTS.mission.md uses readProjectInput, which allows a dotfiles symlink to
// a regular file; the managed destination AGENTS.core.md uses
// readManagedCoreInput -> safewrite.ReadRegularNoFollow, which never follows a
// symlink and never opens a non-regular entry). The returned bytes are NOT
// written to disk; the caller decides (composeAgentsMd writes them,
// checkAgentsComposition compares them against the live root AGENTS.md).
func composeAgentsMdBytes(target string) ([]byte, bool, error) {
	mission, present, err := readProjectInput(target, agentsMissionRel)
	if err != nil {
		return nil, false, err
	}
	if !present {
		return nil, false, nil // opt-in: no mission source → not composed
	}
	core, present, err := readManagedCoreInput(target, agentsCoreRel)
	if err != nil {
		return nil, false, err
	}
	if !present {
		return nil, false, nil // no generic core to compose with
	}

	// Feature-gate the core half before composition. AGENTS.core.md carries Go
	// text/template conditionals ({{ if .features.<x> }}...{{ end }}) that the
	// renderer's preserve-as-is copy leaves LITERAL in the rendered file — only
	// canonical {{UPPER_TOKEN}} sentinels are resolved during render, so the
	// feature actions arrive here intact. Evaluate them against the reconciled
	// feature map so features.<x>:false suppresses the matching section in the
	// composed AGENTS.md, mirroring how permconfig/emit.go and opencode.jsonc.tmpl
	// already honor the same flags. The mission half is project-owned and NOT
	// templated. See flag-gated-composition-fix.md.
	coreRendered, err := renderAgentsCoreTemplate(core, target)
	if err != nil {
		return nil, false, fmt.Errorf("compose AGENTS.core.md feature conditionals: %w", err)
	}

	var buf bytes.Buffer
	buf.Write(bytes.TrimRight(coreRendered, "\n"))
	buf.WriteString("\n\n")
	buf.Write(mission)
	return buf.Bytes(), true, nil
}

// renderAgentsCoreTemplate evaluates the Go text/template conditionals embedded
// in the rendered AGENTS.core.md content ({{ if .features.<x> }}...{{ end }})
// against the reconciled feature map, so a feature the project turned off
// (features.<x>: false in vh-harness-profile.yml) suppresses its section in the
// composed AGENTS.md.
//
// The data context carries:
//   - a top-level "features" map (map[string]bool from reconciledFeatures) so
//     {{ if .features.backlog }} resolves the BOOLEAN (not a non-empty "false"
//     string), and an unset flag is falsy via Go's default map-index behavior (a
//     missing key in map[string]bool returns the zero value false);
//   - the install render answers (project_name/project_slug/coordinator_dir from
//     installRenderAnswers — the lineage-or-defaultAnswers source the renderer's
//     SubstituteHarnessTokens pass uses for the {{PROJECT_NAME}}/{{PROJECT_SLUG}}/
//     {{COORDINATOR_DIR}} sentinels) so a future {{ .project_name }} /
//     {{ .project_slug }} / {{ .coordinator_dir }} Go-template action in
//     AGENTS.core.md resolves to a concrete value instead of rendering as the
//     silent <no value> footgun. project_name and coordinator_dir resolve to the
//     SAME value the equivalent UPPER sentinel resolved to during the preserve-
//     as-is copy (coordinator_dir defaults to "coordinator" when unset, mirroring
//     substrate.SubstituteHarnessTokens). project_slug is the raw install answer
//     verbatim: it matches the lower-case {{PROJECT_SLUG}} emission when the
//     install recorded a slug, but a dot-action emits ONE value and so does NOT
//     reproduce the UPPER sentinel's slugify-from-project_name fallback (when the
//     answer is empty) or its case-aware SCREAMING_SNAKE behavior — those are
//     sentinel-context-dependent and have no dot-action equivalent. A live
//     {{ .project_slug }} consumer, if ever added, should re-evaluate whether to
//     mirror the slugify fallback here (see coordinatorDirOrDefault's twin).
//
// Non-features harness tokens ({{COORDINATOR_DIR}} etc.) are ALREADY resolved by
// the renderer's SubstituteHarnessTokens pass during the preserve-as-is copy, so
// historically only the feature flags remained as live template actions and the
// three answer keys are defensive (no current AGENTS.core.md action consumes
// them — the only live action is {{ if .features.backlog }}). Threading them now
// closes the <no value> footgun atomically: a non-features action added later
// resolves correctly without a second seam edit. This does NOT switch to
// missingkey=error — that would break the features.* zero-value-falsy semantics
// ({{ if .features.<unset> }} would error instead of suppressing the section).
// A core file with NO template actions parses and executes as an identity — the
// common case for a project's hand-authored core that carries no feature gates —
// so this is backward-safe.
func renderAgentsCoreTemplate(core []byte, target string) ([]byte, error) {
	features := reconciledFeatures(target)
	answers, err := installRenderAnswersNoFollow(target)
	if err != nil {
		return nil, fmt.Errorf("read lineage: %w", err)
	}
	data := map[string]any{
		"features":        features,
		"project_name":    answers["project_name"],
		"project_slug":    answers["project_slug"],
		"coordinator_dir": coordinatorDirOrDefault(answers),
	}
	t, err := template.New("AGENTS.core.md").Parse(string(core))
	if err != nil {
		return nil, fmt.Errorf("parse: %w", err)
	}
	var out bytes.Buffer
	if err := t.Execute(&out, data); err != nil {
		return nil, fmt.Errorf("execute: %w", err)
	}
	return out.Bytes(), nil
}

// coordinatorDirOrDefault mirrors substrate.SubstituteHarnessTokens's
// {{COORDINATOR_DIR}} resolution: the install-chosen coordinator_dir when the
// lineage answer carries one, else "coordinator" (the README default install
// dir, .local/coordinator/). It is kept here so renderAgentsCoreTemplate's
// {{ .coordinator_dir }} Go-template action resolves identically to the
// equivalent {{COORDINATOR_DIR}} sentinel the renderer already resolved during
// the preserve-as-is copy — a future author adding either form gets the same
// value. (The substrate side inlines the same "coordinator" default; this is the
// compose-side twin, not a divergence.)
func coordinatorDirOrDefault(answers map[string]string) string {
	if v := answers["coordinator_dir"]; v != "" {
		return v
	}
	return "coordinator"
}

// defaultRunShapeSeed is the minimal, schema-valid run-shape the seam seeds on
// first install. host-shell is the safe no-container default (the web-less
// example in the run-shape spec §6a); the project edits it to docker-compose
// when it adopts a container runtime. Every lifecycle point is an explicit
// no-op (absent = no-op already, but spelling them out documents the surface).
const defaultRunShapeSeed = `run_shape_version: "0.1"
# S4 runtime shape (.vh-agent-harness/run-shape.yml). Project-owned: edit freely;
# ` + "`vh-agent-harness update`" + ` never overwrites this file. See the run-shape spec.
runtime:
  backend: host-shell
# services: {}      # none for host-shell; declare for docker-compose
# lifecycle: {}     # hooks are scripts/ pointers; absent = no-op
# runners: {}
# verbs: {}
# exec_sandbox: min_mode is the binary-enforced sandbox MODE-FLOOR for the
# exec-sandbox Level-B read-code mechanism (see the read-only-execution-policy
# doc). off = no floor (standalone behavior); strict = the contained default
# (writes-outside-tmp and network are impossible). The floor clamps the
# caller-supplied --sandbox mode UP, so an exec-sandbox grant cannot be escaped.
# Project-owned: a consumer upgrading from a pre-floor version keeps their
# existing run-shape (no exec_sandbox block) until they add the key.
exec_sandbox:
  min_mode: strict
`

// seedRunShapeDefault writes the default run-shape.yml at
// <target>/.vh-agent-harness/run-shape.yml when (and only when) it is absent.
// The .vh-agent-harness/ directory usually already exists at this point
// (managed writes and/or a prior lineage write create it). Under a partially-
// failed generation (P1-SUBSTRATE-001) Apply may NOT write lineage, but the
// managed writes that did land + earlier runs keep the dir present; if the dir
// is nonetheless absent, the write fails (this seed does NOT mkdir-parent
// the dir) and the function returns an error the caller warns on — the seed is
// best-effort. A present file is preserved byte-for-byte (S4 is project_owned).
//
// Creation goes directly through safewrite.Seed (O_CREAT|O_EXCL|O_NOFOLLOW|
// O_NONBLOCK), so an entry of ANY kind already at the path — a regular file, a
// symbolic link (dangling included), a directory, or a FIFO — hits EEXIST
// without following any link and is preserved as a normal skip with no
// check-then-create TOCTOU window.
func seedRunShapeDefault(target string) error {
	rel := filepath.ToSlash(filepath.Join(runshape.DirName, runshape.FileName))
	rsPath := filepath.Join(target, filepath.FromSlash(rel))
	if _, err := safewrite.Seed(rsPath, []byte(defaultRunShapeSeed), 0o644); err != nil {
		return fmt.Errorf("seed run-shape: %w", err)
	}
	return nil
}

// renderSeamStaging renders the core corpus into staging, then renders every
// active overlay pack's unit files and performs the overlay merges. It is shared
// by seamApply (install/update) and the doctor managed-drift check so both
// render like-for-like (an overlay project's drift check must compare against an
// overlay-merged baseline, not core-only).
//
// bootstrap is the optional greenfield install recipe (nil on every recurring
// path): it drives the capability selection, the explicit overlay list, and the
// staged profile bytes while the target has no live profile — the ONE
// effective-profile path behind install preview/apply parity.
//
// Unknown pack names in the profile are skipped with a stderr notice rather than
// aborting the apply (a stale profile entry should not block install). Returns
// the sorted LIVE .opencode-relative paths contributed by overlays and the
// per-FILE renderstate records for overlay-rendered SKILLS (the provenance
// material the rendered-outputs manifest persists after a non-dry-run apply,
// gated on the generation fully applying — see the manifest persist block in
// seamApply). Non-skill overlay units (agents/commands, permission packs) are
// NOT recorded: v1 orphan detection is overlay-skill-scoped only.
func renderSeamStaging(staging string, renderer substrate.Renderer, renderAnswers map[string]string, target string, bootstrap []byte) ([]string, []renderstate.Record, map[string]bool, error) {
	overlayFiles, skillRecords, inactiveLive, _, _, err := renderSeamStagingWithRoster(staging, renderer, renderAnswers, target, bootstrap)
	return overlayFiles, skillRecords, inactiveLive, err
}

// renderSeamStagingWithRoster is renderSeamStaging plus the compiled reviewer
// roster and the platform-default ownership map of this render.
//
// The fourth return value is nil when the roster compiler is bypassed
// (capability core/review-roster unselected); otherwise it carries the
// effective roster whose artifact was written into staging. The third return
// value is the capability-residue set (corePlan.InactiveLivePaths) minus the
// artifact path when a stale compiled roster is being reset this render.
//
// The fifth return value is the ownership map every consumer of this render
// resolves the project's overrides against (seamOwnershipDefaults): the
// selection-aware core walk, an overlay_extension rule for every path the
// active overlays contributed, and the generated body-only leaf prompt
// exactly when this render stages one. The render is the only place that
// knows all three, and it is the source selection inside this render (the
// roster's stageLeafPrompt) that needs the map first — before the copy is
// written — so the map is assembled here and handed out, never rebuilt.
func renderSeamStagingWithRoster(staging string, renderer substrate.Renderer, renderAnswers map[string]string, target string, bootstrap []byte) ([]string, []renderstate.Record, map[string]bool, *rosterCompile, ownership.ModuleDefaults, error) {
	// Fold in the project.config.json-sourced tokens (mission/architecture/db).
	// project.config.json is project_owned and read LIVE from the target so the
	// seeded CLAUDE.md/Makefile resolve {{MISSION_SUMMARY}} etc. The config keys
	// never clobber install identity (project_name/slug) — they are disjoint.
	renderAnswers = mergeRenderAnswers(renderAnswers, projectConfigAnswers(target))
	// Phase 3 capability-installer: resolve the profile's capability selection
	// (applying the Phase-5 profile preset ∪ explicit capabilities: union) and
	// project it onto capabilities.<key> answers so {{ if .capabilities.<key> }}
	// gates in opencode.jsonc.tmpl resolve from the operator's actual selection.
	// This runs here — INSIDE renderSeamStaging, not only in seamApply — so EVERY
	// render path renders like-for-like: install/update, doctor's managed-drift
	// re-render, and inventory all see the same capability gates. If only
	// seamApply resolved capabilities, doctor would re-render without them and
	// false-flag drift on every gated agent block.
	capAnswers, renderPacks, capCatalog, capSelected, err := resolveCapabilityAnswers(target, bootstrap)
	if err != nil {
		return nil, nil, nil, nil, nil, fmt.Errorf("seam: %w", err)
	}
	renderAnswers = mergeRenderAnswers(renderAnswers, capAnswers)
	// Capability-owned core-output filter (Slice 2): compile the per-request
	// selection plan and pass inactive live paths to the renderer so files
	// owned by unselected capabilities are SKIPPED at corpus-walk time. The
	// plan is built from the same merged catalog + resolved selection that
	// produced capAnswers, so the render filter and the template-conditional
	// gates ({{ if .capabilities.<key> }}) see the SAME selection. An empty plan
	// (no CoreOutputs-declaring capabilities) excludes nothing — the default
	// unconditional full-tree walk. This runs INSIDE renderSeamStaging so EVERY
	// render path filters like-for-like: install/update, doctor's managed-drift
	// re-render, and inventory all skip the same inactive source files.
	corePlan := resolver.CompileCoreSelectionPlan(capCatalog, capSelected)
	// Stale compiled roster (H2): the artifact path is in the inactive set
	// exactly when core/review-roster is unselected. If the live tree then
	// still holds a COMPILED roster, re-include the corpus placeholder in this
	// render so the normal managed path overwrites it: both review consumers
	// dispatch whatever the artifact names while it says compiled:true, and a
	// deselected roster must stop being live. An install that never opted in
	// has no compiled artifact, so its render and its inactive set are
	// untouched (byte-identical to a build without the roster).
	inactive := corePlan.InactiveLivePaths
	if inactive[resolver.RosterArtifactRelPath] && staleCompiledRoster(target) {
		inactive = make(map[string]bool, len(inactive))
		for p := range corePlan.InactiveLivePaths {
			if p != resolver.RosterArtifactRelPath {
				inactive[p] = true
			}
		}
	}
	// Declared-source existence (the runtime half of the CoreOutputs contract):
	// every LIVE path declared by ANY capability in the MERGED catalog (core
	// seeds PLUS overlay-pack contributions) must correspond to a real source
	// file in the embedded core corpus. The resolver side of the contract
	// (compileCoreSelectionPlan / validateOutputPaths) is leaf-level and has no
	// corpus access, so this check lives here at the CLI seam — the one site
	// that sees BOTH the merged catalog and the embedded corpus.
	//
	// This is the guarantee that an overlay pack declaring a nonexistent
	// CoreOutput path (e.g. `core_outputs: ['.opencode/agents/not-real.md']`)
	// fails FAST with a diagnostic instead of silently entering the inactive set
	// (when unselected) and then masking real unexpected-file drift via the
	// inactive-residue exemption, or silently being absent (when selected). It
	// runs BEFORE any rendering or staging.
	if err := validateCoreOutputsSourceExistence(capCatalog); err != nil {
		return nil, nil, nil, nil, nil, fmt.Errorf("seam: %w", err)
	}
	if err := renderer.Render(staging, substrate.RenderSpec{
		TemplateSource:   corpus.CoreDir,
		Answers:          renderAnswers,
		ExcludeLivePaths: inactive,
	}); err != nil {
		return nil, nil, nil, nil, nil, fmt.Errorf("seam: render into staging: %w", err)
	}
	// Reviewer roster (H1b): compile the layered declarations over the staged
	// shipped base and overwrite the staged artifact placeholder. This runs
	// inside the shared render so `update`, `update --dry-run`, `install` and
	// `doctor` compile the same roster from the same inputs. It is a no-op
	// (roster == nil) unless capability core/review-roster is selected.
	roster, err := compileSeamRoster(staging, target, capSelected, capCatalog, bootstrap)
	if err != nil {
		// Typed so doctor's review-roster section can report a ROSTER render
		// failure as the roster's own, without claiming a render failure that
		// has nothing to do with the roster. The text is unchanged.
		return nil, nil, nil, nil, nil, fmt.Errorf("seam: %w", &rosterRenderError{err: err})
	}
	// Greenfield bootstrap seeding parity: when a bootstrap recipe drives this
	// render and the target has NO live profile, REPLACE the staged platform
	// default profile with the bootstrap bytes so the armed-seed apply seeds
	// exactly the selection that drove this render (one effective profile for
	// staged content, capability selection, overlay rendering, and preview).
	// The overwrite is conditional on live-profile absence — an install over an
	// existing tree keeps its historical reconcile semantics untouched, and no
	// bootstrap bytes are ever written to the LIVE tree before apply validates
	// the whole plan.
	if len(bootstrap) > 0 {
		if _, statErr := os.Stat(filepath.Join(target, harnessProfileName)); os.IsNotExist(statErr) {
			profileRel := filepath.FromSlash(harnessProfileName)
			if err := safewrite.WriteUnderRoot(staging, profileRel, bootstrap, 0o644); err != nil {
				return nil, nil, nil, nil, nil, fmt.Errorf("seam: stage bootstrap profile: %w", err)
			}
		}
	}
	// Phase 5 modules deprecation: warn (to the swappable profileDeprecationSink)
	// when the LIVE profile still carries a non-empty `modules:` list. Because it
	// lives here INSIDE renderSeamStaging (the shared render path), it fires on
	// EVERY render path that sees a live profile with modules — seamApply
	// (install/update), doctor's managed-drift re-render, and inventory/diff — so
	// the operator sees the migration nudge from whichever path they run. No-op on
	// greenfield (no live profile yet) so the seeding render stays quiet.
	emitModulesDeprecationWarning(target)
	// existing is the set of LIVE .opencode-relative paths already on disk in
	// staging. Core has just rendered the builtin corpus; an overlay MUST NOT
	// silently shadow any of these (Slice 3 fail-closed guard). As each pack
	// renders, its new paths are added so a later pack cannot shadow an earlier
	// pack's units either.
	existing := walkStagedLivePaths(staging)
	var overlayFiles []string
	var skillRecords []renderstate.Record
	var packs []*overlay.Pack
	for _, name := range renderPacks {
		pack, err := overlay.OpenPackFor(target, name)
		if err != nil {
			// Fail CLOSED on a selected overlay pack that won't open/apply (W9).
			// Each pack processed here is selected — either explicitly via the
			// profile `overlays:` list OR implicitly because a resolved
			// capability is provided by it (Phase-3 overlay integration). There
			// is no separate auto-discovered/lenient category, so the old
			// warn-and-skip would silently produce an INCOMPLETE render (missing
			// the agents/commands/skills the operator declared or opted into via
			// a capability) with no signal. Hard-fail naming the pack + the
			// underlying error so the operator can fix the pack or remove it
			// from the profile overlays: list / capabilities: selection.
			// Refusing the whole render is correct: a partial overlay set is
			// unpredictable state.
			return nil, nil, nil, nil, nil, fmt.Errorf("seam: overlay %q (selected via the profile overlays: list or a resolved capability) failed to open: %w\n"+
				"fix the pack or remove it from the profile overlays: list / capabilities: selection; refusing to render an incomplete overlay set",
				name, err)
		}
		// Shadowing guard (Slice 3): fail CLOSED before any unit is rendered if
		// this pack would overwrite an existing rendered path. Point the consumer
		// at the explicit S2 managed→owned replacement path.
		shadow, err := pack.DetectShadowing(existing)
		if err != nil {
			return nil, nil, nil, nil, nil, fmt.Errorf("seam: overlay %s: shadow check: %w", name, err)
		}
		if shadow != nil {
			return nil, nil, nil, nil, nil, shadow
		}
		rendered, err := pack.RenderUnits(staging, renderAnswers)
		if err != nil {
			return nil, nil, nil, nil, nil, fmt.Errorf("seam: overlay %s: %w", name, err)
		}
		overlayFiles = append(overlayFiles, rendered...)
		for _, rel := range rendered {
			existing[rel] = true
		}
		// Capture per-FILE renderstate records for overlay-rendered SKILLS only
		// (v1 orphan scope). Non-skill overlay units (agents/commands) and the
		// materialized permission pack are deliberately NOT recorded: they fall
		// outside the report-only orphan-detection scope. The source-relative
		// path is the pack-FS path (the ".opencode/" prefix stripped), and the
		// rendered digest is computed from the staged bytes so the manifest can
		// later label an orphan's destination as unchanged vs modified. Read
		// failures fall back to a zero digest; Validate rejects "" , so guard
		// with a placeholder that still parses (a real read failure is a render
		// bug surfaced elsewhere).
		for _, liveRel := range rendered {
			if !strings.HasPrefix(liveRel, skillsPathPrefix) {
				continue
			}
			srcRel := strings.TrimPrefix(liveRel, opencodePrefixCLI)
			stagedBytes, rerr := os.ReadFile(filepath.Join(staging, filepath.FromSlash(liveRel)))
			dig := renderstate.Digest(nil) // safe placeholder for an empty body
			if rerr == nil {
				dig = renderstate.Digest(stagedBytes)
			}
			skillRecords = append(skillRecords, renderstate.Record{
				DestinationPath:    renderstate.NormalizeDestination(liveRel),
				ProducerKind:       renderstate.ProducerOverlaySkill,
				OverlayPack:        pack.Name,
				SourceRelativePath: srcRel,
				RenderedDigest:     dig,
			})
		}
		if err := pack.MergeAppend(staging); err != nil {
			return nil, nil, nil, nil, nil, fmt.Errorf("seam: overlay %s: %w", name, err)
		}
		if err := pack.AppendCallableGraph(staging); err != nil {
			return nil, nil, nil, nil, nil, fmt.Errorf("seam: overlay %s: %w", name, err)
		}
		// Materialize the pack's self-describing permission descriptor (if any)
		// so the Go-native permission emitter (internal/permconfig) can resolve
		// the active roster DYNAMICALLY (by directory listing) instead of the
		// canonical Go tables hardcoding any pack's agents.
		ppRel, err := pack.MaterializePermissionPack(staging)
		if err != nil {
			return nil, nil, nil, nil, nil, fmt.Errorf("seam: overlay %s: %w", name, err)
		}
		if ppRel != "" {
			overlayFiles = append(overlayFiles, ppRel)
		}
		packs = append(packs, pack)
	}
	// Prompt-extension merge pass (Slice 2): inject each active pack's
	// *.extend.<slot>.<ext> snippets at their matching anchors in the rendered
	// target files. Orphans (snippets with no matching anchor) are WARNED, never
	// silently dropped.
	report, err := overlay.InjectExtensionSnippets(staging, packs, renderAnswers)
	if err != nil {
		return nil, nil, nil, nil, nil, fmt.Errorf("seam: inject prompt-extension snippets: %w", err)
	}
	for _, o := range report.Orphans {
		fmt.Fprintf(os.Stderr, "seam: warning: orphan prompt-extension snippet (no matching anchor): pack=%s target=%s slot=%s\n", o.Pack, o.TargetRel, o.Slot)
	}
	// The ownership map of THIS render, assembled once, before anything
	// consults it. The overlay loop is complete (InjectExtensionSnippets adds
	// no files) and `inactive` is the very set the renderer was given. The
	// generated body-only leaf prompt is registered from the roster's own
	// decision — a declared seat — rather than from a look at staging: the
	// source selection below needs the map BEFORE the copy is written, and
	// it resolves the project's overrides against this map (so a declared
	// seat becomes impossible under an override for a path this render does
	// not produce, and never under one the apply would accept).
	defaults, derr := seamOwnershipDefaults(overlayFiles, inactive, roster.stagesLeafPrompt())
	if derr != nil {
		return nil, nil, nil, nil, nil, derr
	}
	// Body-only leaf prompt (reviewer roster): derive it from the leaf prompt
	// that will be live after this update — the rendered one, or the live
	// file the apply preserves as the adopter's edit (stageLeafPrompt asks
	// the apply plan's own question, through the render's own map) — after
	// the overlay merge, so an extension snippet that reaches the leaf
	// prompt is in the copy too, and before the declared agent blocks
	// reference it and validateRenderedRefs checks the target. A no-op unless
	// the compiled roster registers a declared seat.
	if err := stageLeafPrompt(target, staging, roster, defaults); err != nil {
		return nil, nil, nil, nil, nil, fmt.Errorf("seam: %w", &rosterRenderError{err: err})
	}
	// Dormant copy, residue classification: this render registers no
	// declared seat, so a body-only leaf prompt the harness generated for an
	// earlier one is retained untouched (never removed), and it is not in
	// staging. It is marked inactive here — the set `diff`, preflight and
	// doctor already consult, by EXACT path, to exempt capability residue
	// from unexpected-drift detection — so those surfaces stay quiet on it
	// while a sibling stray file under .opencode/config/ is still reported.
	// The path has no corpus source, so the ownership walk never sees it
	// and the active map is unchanged; the renderer already ran, and a
	// dormant render stages nothing there for the cohort scan to skip.
	if roster.declaredSeats() == 0 {
		if inactive == nil {
			inactive = map[string]bool{}
		}
		inactive[resolver.LeafPromptRelPath] = true
	}
	// Canonical permission emission (O5 slice 2b): collapse the dual permission
	// source of truth (corpus template bash/task literals AND the Node resolver
	// tables) into a single Go-native emitter. The emitter overwrites
	// permission.bash and permission.task blocks authoritatively from Go canonical
	// tables (internal/permconfig/tables.go), injects delegateFrom task edges from
	// the materialized permission-packs, and applies the features.backlog gate.
	// This replaces the demoted Node resolver (update-opencode-config.js, now a
	// deprecation stub) as the operational authority for permission content.
	// doctor re-renders via this same renderSeamStaging pipeline so managed-drift
	// auto-coheres with the canonical form.
	permPacks, err := permconfig.LoadPacks(staging)
	if err != nil {
		return nil, nil, nil, nil, nil, fmt.Errorf("seam: load permission-packs: %w", err)
	}
	cfgPath := filepath.Join(staging, "opencode.jsonc")
	data, err := os.ReadFile(cfgPath)
	if err != nil {
		return nil, nil, nil, nil, nil, fmt.Errorf("seam: read staged opencode.jsonc for permission emission: %w", err)
	}
	features := permconfig.Features{Backlog: renderAnswers["features.backlog"] == "true"}
	// Phase 2c permission transform (F-intent): if the project maintains a
	// config-transform.mjs, invoke it via Node, validate the typed permission
	// intent, and feed the extra bash entries to the canonical emitter. The
	// transform runs AFTER pack materialization and BEFORE canonical emission so
	// the emitter (sole writer of opencode.jsonc) sees the merged intent. doctor
	// re-renders via this same pipeline so a changed/malformed transform surfaces
	// as drift or a loud FAIL — never silent.
	//
	// Reviewer roster (H1b): register the compiled seats (the dynamic agent
	// blocks plus their permission pack) BEFORE the transform and the canonical
	// emitter read the config, so both treat a declared seat like any other
	// rendered agent. A no-op when the compiler is bypassed.
	data, rosterPack, err := applyRosterToConfig(data, roster)
	if err != nil {
		return nil, nil, nil, nil, nil, fmt.Errorf("seam: %w", err)
	}
	if roster != nil {
		permPacks = append(permPacks, rosterPack)
	}
	agentRoster, err := permconfig.ExtractRoster(data)
	if err != nil {
		return nil, nil, nil, nil, nil, fmt.Errorf("seam: extract agent roster: %w", err)
	}
	extra, err := applyConfigTransform(target, data, agentRoster, renderPacks, renderAnswers)
	if err != nil {
		return nil, nil, nil, nil, nil, fmt.Errorf("seam: %w", err)
	}
	emitted, err := permconfig.EmitWithExtra(data, permPacks, features, extra)
	if err != nil {
		return nil, nil, nil, nil, nil, fmt.Errorf("seam: emit canonical permissions: %w", err)
	}
	// Staging writes route through safewrite.WriteUnderRoot (runtime-enforced
	// root confinement + no-follow parent creation and leaf write), so they are
	// compliant safewrite calls rather than static-pin exceptions.
	if err := safewrite.WriteUnderRoot(staging, "opencode.jsonc", emitted, 0o644); err != nil {
		return nil, nil, nil, nil, nil, fmt.Errorf("seam: write canonical opencode.jsonc: %w", err)
	}
	// Phase 4 capability-installer: post-render fail-closed reference
	// validation. Assert that no reference in the just-emitted opencode.jsonc
	// points at an agent that did not render (a dangling permission.task edge)
	// or at a prompt file conditional rendering removed. This is defense-in-depth
	// on top of Phase 3's present-agent filter (computeTaskBlock): by here the
	// OPTIONAL task edges to capability-gated agents are already pruned, so any
	// surviving dangling reference is a HARD inconsistency (a capability
	// manifest declaring a hard dependency whose cluster did not fully render,
	// or a prompt ref to a file conditional rendering removed) and MUST fail
	// closed before the broken artifact reaches the live tree. True no-op when
	// the render is consistent (the dogfood render today).
	if err := validateRenderedRefs(staging, emitted); err != nil {
		return nil, nil, nil, nil, nil, fmt.Errorf("seam: %w", err)
	}
	// Generate allowed-commands.js from the same Go canonical tables so the
	// shell-guard runtime hook (which imports it as a JS module at exec time)
	// stays in sync with the emitted permission blocks. Single-source: the Go
	// tables own both the opencode.jsonc permission content and this compat
	// artifact. The file is platform_managed AND regenerated on every apply —
	// a consumer edit there is overwritten (genuine drift, not preservation);
	// see the runbook: vh-agent-harness docs preserved-managed-reconciliation.
	if err := safewrite.WriteUnderRoot(staging, filepath.Join(".opencode", "repo-configs", "allowed-commands.js"), permconfig.GenerateAllowedCommandsJS(), 0o644); err != nil {
		return nil, nil, nil, nil, nil, fmt.Errorf("seam: write generated allowed-commands.js: %w", err)
	}
	return overlayFiles, skillRecords, inactive, roster, defaults, nil
}

// newStagingTempDir creates a fresh host-temp staging directory and returns its
// path together with a cleanup function removing it. Isolating os.MkdirTemp and
// os.RemoveAll (card explicit exclusion W20/W21, never a target-repository
// write) into this single unexported helper lets the type-checked static pin
// (TestSafewriteStaticPin Rule 4) verify its exact callers within the apply-path
// scan set (prepareSeamStaging and seamInventory).
func newStagingTempDir() (string, func(), error) {
	staging, err := os.MkdirTemp("", "harness-seam-staging-*")
	if err != nil {
		return "", func() {}, err
	}
	return staging, func() { os.RemoveAll(staging) }, nil
}

// validateCoreOutputsSourceExistence is the runtime half of the CoreOutputs
// declared-source contract. For every CoreOutputs entry in the MERGED catalog
// (core seed capabilities PLUS overlay-pack contributions) it asserts that the
// declared LIVE path corresponds to a real source file in the embedded core
// corpus (templates/core), accepting three source forms — plain path, .tmpl
// suffix, .template suffix. A declaration pointing at a non-existent source
// fails closed.
//
// Why this is needed (the B1 fix): an overlay manifest declaring a nonexistent
// CoreOutput path would otherwise be accepted by the resolver's structural
// validation (which only checks path FORM, not existence — the resolver is
// leaf-level and has no corpus access). Such a phantom path then enters the
// selection plan's inactive/active sets: if SELECTED the file is silently
// absent from the render; if UNSELECTED the path enters InactiveLivePaths and
// findSeamUnexpected exempts any on-disk file at that exact path as "residue"
// — masking real unexpected-file drift. This check closes that hole by failing
// fast at plan-compile time, before any rendering or staging, with a diagnostic
// naming the offending capability and the missing path.
//
// catalog is the merged catalog (the same one CompileCoreSelectionPlan
// consumed). A nil/empty catalog is a no-op (nothing to validate). The corpus
// FS is the memoized coreSubFSImpl().
func validateCoreOutputsSourceExistence(catalog *resolver.Catalog) error {
	if catalog == nil {
		return nil
	}
	// Collect every declared LIVE path up front; if none, short-circuit without
	// walking the corpus (the common case — most catalogs declare no
	// CoreOutputs).
	var decls []struct {
		capID string
		live  string
	}
	for _, id := range catalog.IDs() {
		m, ok := catalog.Get(id)
		if !ok {
			continue
		}
		for _, live := range m.CoreOutputs {
			decls = append(decls, struct {
				capID string
				live  string
			}{capID: id, live: live})
		}
	}
	if len(decls) == 0 {
		return nil
	}
	sub, err := coreSubFSImpl()
	if err != nil {
		return err
	}
	// Walk once to build the set of all source paths (forward-slash).
	sources := make(map[string]bool, 256)
	if werr := fs.WalkDir(sub, ".", func(p string, d fs.DirEntry, walkErr error) error {
		if walkErr != nil || d.IsDir() {
			return nil
		}
		sources[p] = true
		return nil
	}); werr != nil {
		return fmt.Errorf("walk core corpus for CoreOutputs source validation: %w", werr)
	}
	var errs []string
	for _, d := range decls {
		// Try plain, .tmpl, .template — at least one must exist. The renderer
		// maps the declared LIVE (suffix-stripped) path back to its source by
		// checking these same suffixes, so a declaration is valid iff at least
		// one candidate is present.
		candidates := []string{d.live, d.live + ".tmpl", d.live + ".template"}
		found := false
		for _, c := range candidates {
			if sources[c] {
				found = true
				break
			}
		}
		if !found {
			errs = append(errs, fmt.Sprintf("capability %s: declared CoreOutput %q does not exist in the core corpus (checked plain, .tmpl, .template)", d.capID, d.live))
		}
	}
	if len(errs) > 0 {
		return fmt.Errorf("CoreOutputs declared-source existence check failed:\n  %s", strings.Join(errs, "\n  "))
	}
	return nil
}

// skillsPathPrefix and opencodePrefixCLI are the live-path prefixes the skill
// record capture in renderSeamStaging filters on. They mirror overlay's
// opencodePrefix (".opencode/") and scope v1 orphan detection to skills/.
const (
	skillsPathPrefix  = ".opencode/skills/"
	opencodePrefixCLI = ".opencode/"
	// allowedCommandsRel is the repo-relative live path of allowed-commands.js,
	// the canonical Go-tables-generated permission compat artifact the seam
	// regenerates on every apply. It is referenced by warnIfAllowedCommandsCustomized,
	// isAllowedCommandsCustomized, and regeneratedPlatformPaths (the exemption set
	// shared with doctor's managed-drift check so the two cannot drift apart).
	allowedCommandsRel = ".opencode/repo-configs/allowed-commands.js"

	// opencodeJSONCRel is the live OpenCode config the seam regenerates
	// canonically on every apply via the Go permission emitter
	// (permconfig.EmitWithExtra). It joins the regenerated set so a consumer
	// edit is overwritten post-migration — preserving a hand-edited live copy
	// while advancing generated companion policy (allowed-commands.js) would
	// leave live OpenCode permissions inconsistent with shell-guard. Supported
	// customization stays in profile/overlay inputs + config-transform.mjs,
	// not the rendered live file.
	opencodeJSONCRel = "opencode.jsonc"
)

// regeneratedPlatformPaths is the set of platform_managed paths the platform
// REGENERATES canonically on every apply (not template-rendered content). These
// are exempt from origin-hash preservation — a consumer edit is always
// overwritten so the file stays byte-in-sync with the platform's canonical
// emission (e.g. allowed-commands.js must track the emitted permission blocks;
// opencode.jsonc must track the emitted permission blocks).
// Apply consumes this via ApplyOptions.RegeneratedPlatformPaths; doctor's
// managed-drift check consumes the SAME set so its consumer-preserved carve-out
// (R3-B3) does not falsely promise to "preserve" a file update will overwrite
// (R4-B1). Keep this the single source of truth — do not re-list these paths
// inline in seam or doctor.
//
// opencode.jsonc is DECLARED here but EFFECTIVELY regenerated only once it has
// a recorded origin entry (see effectiveRegeneratedPaths). Pre-migration (no
// origin entry for opencode.jsonc), opencode.jsonc falls through to the normal
// three-way preservation check so the F6 UnknownBaseline stall can intervene on
// a colliding pre-feature baseline. This preserves the migration-precedence
// rule: the regenerated admission must not short-circuit F6's protection.
var regeneratedPlatformPaths = map[string]bool{
	allowedCommandsRel: true,
	opencodeJSONCRel:   true,
	// The compiled reviewer roster is overwritten by the roster compiler on
	// every apply where capability core/review-roster is selected (H1b), and
	// by the corpus placeholder when a compiled artifact outlives the
	// capability (H2). It is never gated by the origin store: it is always
	// absent, the placeholder, or regenerated.
	resolver.RosterArtifactRelPath: true,
	// The body-only leaf prompt of the declared reviewer seats is derived
	// from the rendered leaf prompt on every apply that registers a declared
	// seat (stageLeafPrompt), so a HAND EDIT of a copy the harness wrote is
	// always overwritten: a declared seat must run the shipped seat's prompt
	// body, never a divergent copy. It is DECLARED here but EFFECTIVELY
	// regenerated only once it has a recorded origin entry (see
	// effectiveRegeneratedPaths, exactly as for opencode.jsonc): a file at
	// the path that the harness did not write never reaches the overwrite —
	// the shared classifier reads it as unknown-baseline (never clobbered),
	// and update refuses it outright before staging (foreignLeafPromptError).
	resolver.LeafPromptRelPath: true,
}

// effectiveRegeneratedPaths returns the regenerated set actually in force for a
// given apply/drift pass. It is identical to `declared` (the canonical
// regeneratedPlatformPaths) UNLESS opencode.jsonc or the body-only leaf prompt
// lacks a recorded origin entry — in which case that path is dropped from the
// effective set.
//
// Rationale: the regenerated flag's only observable effect is when the path has
// a prior origin (hadOrigin==true) AND a consumer edit — the flag converts that
// case from "preserve the edit" to "overwrite". Without a per-path origin entry,
// the regenerated flag is moot there. We still drop the two paths explicitly
// from the effective set in that window so the three-way preservation check (and
// the F6 UnknownBaseline stall) retains full authority over a colliding
// pre-existing file rather than being bypassed by the regenerated admission:
// for opencode.jsonc that is the F6 hook; for the leaf prompt it is what keeps
// a foreign file at the path un-clobbered, and what lets accept-platform adopt
// the platform's bytes into it (the live file classifies as unknown-baseline,
// a preserved state accept-platform recovers).
//
// This keys on PER-PATH origin entry existence (not whole-store existence) so a
// partial-migration state (store exists but the path has no entry because it
// was stalled on the first run) stays migration-protected. Only once a path has
// a recorded origin entry does it become effectively regenerated.
//
// This is the F3↔F6 coordination hook: F3 marks opencode.jsonc as regenerated;
// F6 (Slice 3) gates the migration that establishes the valid origin record this
// hook keys on. Declaring the policy now and keying it on the per-path origin
// entry means F6's migration stall retains authority over opencode.jsonc until
// the path's disposition is actually resolved.
//
// `declared` is the caller's source-of-truth map (regeneratedPlatformPaths); it
// is read-only here. `originStore` may be nil — nil means "no valid origin
// record / pre-migration".
func effectiveRegeneratedPaths(declared map[string]bool, originStore *originhash.Store) map[string]bool {
	out := make(map[string]bool, len(declared))
	for p := range declared {
		if p == opencodeJSONCRel || p == resolver.LeafPromptRelPath {
			// Effectively regenerated ONLY with a recorded origin entry.
			// Without one (nil store OR store exists but no entry for the
			// path) the path stays migration-protected: opencode.jsonc so the
			// F6 UnknownBaseline stall retains authority (F6 hook), the leaf
			// prompt so a foreign file at its path is never clobbered and
			// accept-platform can adopt it (see foreignLeafPromptMessage).
			if _, ok := originStore.Lookup(p); !ok {
				continue
			}
		}
		out[p] = true
	}
	return out
}

// walkStagedLivePaths returns the set of LIVE .opencode-relative paths already
// present in staging (the builtin corpus the renderer just wrote, plus anything
// earlier overlays rendered). Paths are normalized to forward slashes and made
// relative to staging (e.g. ".opencode/agents/build.md"). Used by the Slice 3
// shadowing guard to detect overlay→builtin collisions before a pack renders.
func walkStagedLivePaths(staging string) map[string]bool {
	out := map[string]bool{}
	_ = filepath.WalkDir(staging, func(p string, d fs.DirEntry, err error) error {
		if err != nil || d.IsDir() {
			return nil
		}
		rel, rerr := filepath.Rel(staging, p)
		if rerr != nil {
			return nil
		}
		out[filepath.ToSlash(rel)] = true
		return nil
	})
	return out
}

// warnIfAllowedCommandsCustomized compares the LIVE allowed-commands.js in the
// target with the freshly-generated canonical form in staging. If they differ,
// the operator either customized the file (adding/removing commands in the
// readonly/git_readonly/gate groups) or is running a prior harness version. The
// canonical overwrite will discard those changes; this warning makes that
// visible so the operator can back up the file or port custom deny-rules to
// forbidden-patterns.project.js (Q5c: never silently discard custom command
// groups).
func warnIfAllowedCommandsCustomized(target, staging string) {
	if !isAllowedCommandsCustomized(target, staging) {
		return
	}
	rel := allowedCommandsRel
	fmt.Fprintf(os.Stderr, `
vh-agent-harness WARNING: %s has been modified and will be overwritten.
  The file is now GENERATED from Go canonical tables (internal/permconfig/tables.go).
  Previous content differed from the canonical form — custom commands in the
  readonly/git_readonly/gate groups are no longer picked up.
  To preserve custom deny-rules, use .opencode/repo-configs/forbidden-patterns.project.js.
  To preview the exact changes, run: vh-agent-harness update --dry-run

`, rel)
}

// isAllowedCommandsCustomized reports whether the live allowed-commands.js in
// target differs from the freshly-generated canonical form in staging. Returns
// false when either file is missing (first install or render bug surfaced
// elsewhere) or the live entry is not a readable regular file — it is
// inspected before anything opens it (readLiveEntry), so a named pipe there
// is never blocked on; the refusal or report for such an entry is another
// surface's (update's apply, doctor's managed-drift).
func isAllowedCommandsCustomized(target, staging string) bool {
	rel := allowedCommandsRel
	staged := readLiveEntry(staging, rel)
	if staged.state != liveEntryRegular {
		return false
	}
	live := readLiveEntry(target, rel)
	if live.state != liveEntryRegular {
		return false
	}
	return !bytes.Equal(staged.bytes, live.bytes)
}

// warnIfDeadGrants lints the STAGED (post-emission) opencode.jsonc for
// dead-lettered per-agent permission grants (TrueAI defect 1a) and prints a
// NON-BLOCKING stderr warning when any are found. A dead grant is a
// permission.bash entry whose action can never take effect because shell-guard
// (the engine hook) hard-denies every command the pattern matches BEFORE
// OpenCode consults the per-agent permission table — engine-over-table
// precedence is intentional and unchanged; this warning only surfaces the
// grants that precedence silently dead-letters.
//
// The warning is advisory by contract (the O2 action-keyed severity lives in
// doctor: dead allow/ask = FAIL, dead deny = INFO): emission itself never
// fails here, so install/update stay available as repair paths. Wording
// follows the operator-confirmed remediation-text contract — it names ONLY
// remove-the-grant / downgrade-the-grant / route-through-vh-agent-harness-exec,
// never engine-allowlist addition via overlay (no allow-side project seam
// exists), and it attributes findings to the CONFIGURING table (agent +
// pattern + line), never to an actively-executing agent.
func warnIfDeadGrants(staging string) {
	data, err := os.ReadFile(filepath.Join(staging, opencodeJSONCRel))
	if err != nil {
		return // emission failures surface through the render path itself
	}
	findings, err := permconfig.LintDeadGrantsInConfig(data)
	if err != nil || len(findings) == 0 {
		return
	}
	var lines []string
	for _, f := range findings {
		if f.SourceLine > 0 {
			lines = append(lines, fmt.Sprintf("- %s (opencode.jsonc:%d)", f, f.SourceLine))
		} else {
			lines = append(lines, fmt.Sprintf("- %s", f))
		}
	}
	fmt.Fprintf(os.Stderr, `
vh-agent-harness WARNING: %d dead-lettered permission grant(s) in the emitted permission tables.
  shell-guard denies these commands BEFORE per-agent permission tables are
  evaluated, so the configured action can never take effect:
    %s
  %s.
  update/install are NOT blocked; vh-agent-harness doctor reports dead
  allow/ask grants as FAIL (an ask is an interaction promise that can never fire).

`, len(findings), strings.Join(lines, "\n    "), permconfig.DeadGrantRemediation)
}

// generatedLeafPromptProvenance names the generated body-only leaf prompt in
// the ownership map. Unlike every corpus path it has no source file under
// templates/core (it is derived at render time and absent unless a declared
// reviewer seat is registered), so the corpus walk cannot classify it.
const generatedLeafPromptProvenance = "core.review_roster.leaf_prompt"

// seamOwnershipDefaults assembles the platform-default ownership map of ONE
// render. It is THE assembly: every consumer of that render — the apply
// classifier, the source selection of the body-only leaf prompt, doctor's
// managed-drift re-render, the inventory behind diff/preflight/uninstall and
// the --prune-orphans floor — resolves the project's raise-only overrides
// against the one map the render hands out (renderSeamStagingWithRoster), and
// none of them builds a map of its own. That is a correctness requirement,
// not tidiness: ownership.Resolve validates the project's COMPLETE override
// map against whatever map it is given and fails closed on a path the map
// does not know, so two consumers given two maps disagree about whether an
// override names a known path — and a valid update is refused by the consumer
// with the narrower map.
//
// The three inputs are the ones only the render knows:
//
//   - inactive: the LIVE (suffix-stripped) core paths owned by capabilities
//     NOT in the resolved selection. The renderer skipped their sources, so
//     they are excluded from the active map (a prior-version file on disk is
//     residue, not a managed path). A nil/empty set means no capability owns
//     core outputs OR every CoreOutputs-declaring capability is selected —
//     the map is then byte-identical to the unconditional all-known walk.
//   - leafPromptStaged: this render registers a declared reviewer seat, and
//     so writes the GENERATED body-only leaf prompt
//     (resolver.LeafPromptRelPath) — a platform_managed output with no corpus
//     source. It is registered from the render's own decision, never from a
//     look at the staging dir: the source selection of that copy
//     (stageLeafPrompt) needs the map BEFORE the copy is written there. An
//     unstaged copy never enters the map — doctor's managed-drift would count
//     the absent file as a managed path that fails to render (a false FAIL on
//     every install with no declared seat), and the inventory would carry a
//     path this render does not produce. The ledger is no part of the reason:
//     Apply records exactly the paths it staged, whatever the map says.
//   - overlayFiles: the LIVE paths the ACTIVE overlays contributed, each as an
//     overlay_extension rule.
func seamOwnershipDefaults(overlayFiles []string, inactive map[string]bool, leafPromptStaged bool) (ownership.ModuleDefaults, error) {
	defaults, err := corpus.CoreOwnershipDefaultsWithExclusion(inactive)
	if err != nil {
		return nil, fmt.Errorf("seam: core ownership: %w", err)
	}
	if leafPromptStaged {
		defaults[resolver.LeafPromptRelPath] = ownership.PathRule{
			Class:      ownership.ClassPlatformManaged,
			Provenance: generatedLeafPromptProvenance,
		}
	}
	for _, rel := range overlayFiles {
		defaults[rel] = ownership.PathRule{
			Class:      ownership.ClassOverlayExtension,
			Provenance: "overlay",
		}
	}
	return defaults, nil
}

// seamClassifierWithOverlays is the read view over the map of ONE render:
// the assembled platform defaults (seamOwnershipDefaults) resolved against
// the project's S2 raise-only overrides (Slice 5.1), as the classifier the
// apply step plans with. With no overrides it is equivalent to the
// memoized core-only classifier. A downgrade override (or any other D2-A
// violation: unknown path, invalid class, off-lattice class) makes
// ownership.Resolve return a joined error; this function surfaces it so
// seamApply aborts before any write touches the live tree. The error carries
// no "seam:" prefix: the caller names the surface (seamApply, or the roster's
// source selection inside the render).
func seamClassifierWithOverlays(defaults ownership.ModuleDefaults, overrides ownership.Overrides) (*substrate.Classifier, error) {
	eff, err := ownership.Resolve(defaults, overrides)
	if err != nil {
		return nil, fmt.Errorf("ownership resolve (raise-only; a downgrade override was rejected): %w", err)
	}
	return substrate.NewClassifier(eff, nil), nil
}

// mergeRenderAnswers combines the caller-supplied install answers with the
// profile-derived render answers (features.*, overlays). Profile answers win for
// the keys they own; install answers (project_name/project_slug) are never
// overwritten. This keeps the S3 profile as the feature-surface authority that
// drives render conditionals while the S1 lineage digest stays anchored to the
// install answers. A nil base yields a fresh map (the caller's map is never
// mutated).
func mergeRenderAnswers(base, profile map[string]string) map[string]string {
	out := make(map[string]string, len(base)+len(profile))
	for k, v := range base {
		out[k] = v
	}
	for k, v := range profile {
		out[k] = v
	}
	return out
}
