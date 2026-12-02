package cli

// Review-roster diagnostics: the operator-facing truth about the compiled
// reviewer roster. Two surfaces live here.
//
//   - `review-roster`, a CONDITIONAL doctor section: the effective active
//     seats (role, lens, model binding, per-key source layer), the
//     session-model fallback selection, and an applied-vs-desired
//     classification. The section is omitted entirely — not SKIPped — when
//     nothing is at the artifact path (or only the uncompiled placeholder),
//     no roster was compiled for this render, and the compiler reported no
//     error, so an install that never opted in prints exactly what it
//     printed before.
//   - a provenance note appended to an EXISTING managed-drift FAIL when the
//     compiled artifact or opencode.jsonc drifted. The note classifies the
//     difference; it never changes the tier. A difference is an
//     "operator-preference difference" only when every differing value is
//     sourced from the user layer on at least one side and from the repo
//     layer on neither side; everything else stays "real drift".
//
// What FAILs and what WARNs. FAIL is reserved for a state a review consumer
// refuses or cannot read: an artifact at the path that cannot be read (a
// directory, a permission — never reported as "missing"), an artifact that
// is not a valid compiled roster (the reader enforces the reference loader's
// contract), a compiled artifact whose tiers and seats disagree, or inputs
// that do not compile. Every applied-vs-desired difference is a WARN that
// names `update`: the byte difference itself is already the managed-drift
// FAIL's to report, and this section explains it rather than failing twice
// on one file.
//
// Every remedy the section (and its managed-drift note, and guide's step)
// prescribes for the artifact path is derived from what the next `update`
// will really do there (rosterUpdateDisposition, rosterArtifactRemedy).
// `update` rewrites a readable file only while it renders the path (the
// compiler selected) or resets a well-formed compiled artifact (the compiler
// deselected). An unparseable document, an unreadable file or a non-regular
// entry under a deselected compiler is inactive residue update never writes:
// the advice there is to remove or repair the path by hand first, and the
// FAIL says so — it never promises an `update` that would leave the file
// exactly as it is.
//
// Three states are kept apart throughout (the decision record's state triad):
// the APPLIED state (the artifact `update` wrote), the DESIRED state (a fresh
// compile from the inputs on THIS machine), and the RUNNING state of a live
// opencode process, which doctor cannot observe and always reports as
// "unknown — restart required".

import (
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"sort"
	"strings"

	"github.com/vhqtvn/vh-agent-harness/internal/resolver"
)

// managedDriftRoster carries the review-roster state of the managed-drift
// re-render out of checkManagedDriftWithRoster.
type managedDriftRoster struct {
	// roster is the fresh compile; nil when the compiler is not selected
	// for this render (or the render failed before reaching it).
	roster *rosterCompile
	// err is the staging-render error, when the render failed.
	err error
}

// rosterReport is one rendering of the review-roster section: the result line
// plus the deeper-indented view lines runDoctor prints under it.
type rosterReport struct {
	result checkResult
	lines  []string
}

const (
	rosterInlineCap = 6
	rosterPathCap   = 8

	// rosterRunningLine states the RUNNING state doctor can never observe.
	rosterRunningLine = "running opencode process: unknown, restart required — a live session keeps the agent blocks and model bindings it loaded at startup; restart opencode after `vh-agent-harness update`"
)

// rosterInline renders a list inline, capping the number of items.
func rosterInline(lines []string, cap int) string {
	if len(lines) <= cap {
		return strings.Join(lines, "; ")
	}
	return fmt.Sprintf("%s; (and %d more)", strings.Join(lines[:cap], "; "), len(lines)-cap)
}

// rosterOneLine folds a diagnostic onto one line. Every line of the roster
// section is printed under doctor's result-line grammar, where a line that
// starts with four spaces and whose second field is a tier token reads as a
// check; a seat id, a path or an error carrying a line break must never be
// able to forge one.
func rosterOneLine(s string) string {
	return strings.Join(strings.FieldsFunc(s, func(r rune) bool { return r == '\n' || r == '\r' }), " ")
}

// rosterDispatchState is what doctor may state about a file at the artifact
// path that the roster reader refused: whether a live review dispatches it
// as a compiled roster, dispatches no compiled roster, or — the honest case —
// doctor cannot say.
type rosterDispatchState int

const (
	rosterDispatchNone rosterDispatchState = iota
	rosterDispatchLive
	rosterDispatchUnknown
)

// rosterRefusalWording is the class-aware wording for a file
// resolver.ParseRosterArtifact refused. What doctor and guide say about
// THEMSELVES is the same in every class — the file cannot be classified and
// the section FAILs (the step refuses). What differs is what a LIVE REVIEW
// does with it, and only the reader's refusal class
// (resolver.RosterRefusalOf) establishes that:
//
//   - RosterRefusalConsumers — the reference loader raises on the file too
//     (not JSON — an invalid UTF-8 byte sequence included —, no `roster`
//     section, a violated loader contract, an inconsistent membership): no
//     review dispatches it;
//   - RosterRefusalReaderOnly — the loader ACCEPTS the file and keeps
//     dispatching it; only this reader refuses it (README.agent.md, "Known
//     limits in this release");
//   - RosterRefusalLegacyPath — the loader SKIPS the file as uncompiled: a
//     review dispatches the legacy two-file roster;
//   - RosterRefusalUnestablished — and any class this binary does not know —
//     what the loader does with the file is not established here (a NaN or
//     Infinity literal, which Python's json accepts and Go's refuses): the
//     wording claims neither outcome.
//
// A document that breaks a reader-only rule AND the membership rule is
// refused for both (resolver.ErrRosterMembershipInconsistent): the loader
// raises on it, so the wording names the membership disagreement and the
// reader's own rule side by side, and never says a review keeps dispatching
// it.
type rosterRefusalWording struct {
	class resolver.RosterRefusalClass
	// fileState completes "<rel> …" — what the reader found.
	fileState string
	// liveReview is one clause about a live review ("a live review …").
	liveReview string
	// headline is the review-roster section's FAIL result line.
	headline string
	// dispatch is the stale context line's claim (contextLines).
	dispatch rosterDispatchState
	// legacyDispatched reports that a live review dispatches the legacy
	// two-file roster, so the legacy roster — not this file — decides.
	legacyDispatched bool
}

// rosterRefusalWordingOf returns the wording for err. tool names the
// diagnostic that speaks ("doctor" or "guide"). remedy is the clause that
// says what clears the path — from rosterArtifactRemedy, never a fixed "run
// update": whether `update` rewrites the file is the seam's fact, not the
// reader's.
func rosterRefusalWordingOf(err error, tool, remedy string) rosterRefusalWording {
	class := resolver.RosterRefusalOf(err)
	switch {
	case errors.Is(err, resolver.ErrRosterMembershipInconsistent):
		return rosterRefusalWording{
			class:      class,
			fileState:  fmt.Sprintf("on disk is a compiled roster whose active tiers and roster.seats disagree, so the review consumers refuse to dispatch it, and which `%s` also refuses to classify", tool),
			liveReview: "a live review cannot dispatch it",
			headline:   "the compiled artifact is inconsistent — its active tiers and roster.seats disagree, so the review consumers refuse to dispatch it, and this reader refuses it too; " + remedy,
			dispatch:   rosterDispatchNone,
		}
	case class == resolver.RosterRefusalReaderOnly:
		return rosterRefusalWording{
			class:      class,
			fileState:  fmt.Sprintf("on disk is a compiled roster the reference loader accepts and keeps dispatching, but `%s` refuses to classify it", tool),
			liveReview: "a live review keeps dispatching it",
			headline:   fmt.Sprintf("the compiled roster on disk is one the reference loader accepts and keeps dispatching, but `%s` refuses to classify it; %s", tool, remedy),
			dispatch:   rosterDispatchLive,
		}
	case class == resolver.RosterRefusalLegacyPath:
		return rosterRefusalWording{
			class:            class,
			fileState:        "on disk is not a compiled roster this binary reads",
			liveReview:       "a live review dispatches the legacy two-file roster",
			headline:         "the roster file on disk is not a compiled roster this binary knows — a live review dispatches the legacy two-file roster, not a compiled one; " + remedy,
			dispatch:         rosterDispatchNone,
			legacyDispatched: true,
		}
	case class == resolver.RosterRefusalConsumers:
		return rosterRefusalWording{
			class:      class,
			fileState:  "on disk is not a readable compiled roster",
			liveReview: "a live review cannot dispatch it",
			headline:   "the compiled roster on disk is unreadable — a live review cannot dispatch it; " + remedy,
			dispatch:   rosterDispatchNone,
		}
	}
	return rosterRefusalWording{
		class:      class,
		fileState:  "on disk is not valid JSON for this reader",
		liveReview: fmt.Sprintf("this %s cannot say whether a live review dispatches it", tool),
		headline:   fmt.Sprintf("the compiled roster on disk is not valid JSON for this reader — this %s cannot say whether a live review dispatches it; %s", tool, remedy),
		dispatch:   rosterDispatchUnknown,
	}
}

// rosterArtifactFault is what is wrong AT the artifact path, beyond what its
// bytes say. It decides what `update` could do with the entry at all.
type rosterArtifactFault int

const (
	// rosterFaultContent: a regular file that reads, but is not a roster a
	// review can dispatch.
	rosterFaultContent rosterArtifactFault = iota
	// rosterFaultUnreadable: a regular file that cannot be read.
	rosterFaultUnreadable
	// rosterFaultNotRegular: a directory or another non-regular entry.
	rosterFaultNotRegular
)

// rosterArtifactRemedy names what clears the artifact path at rel, given what
// the next `update` does there (disp) and what is wrong with the entry
// (fault). It is the only source of the "`update` will / will not touch it"
// claim in every roster diagnostic.
//
// `update` rewrites a READABLE file while it renders the path or resets a
// well-formed compiled artifact. Everything else is the operator's to clear
// first: under a deselected compiler the path is inactive residue update
// never writes; a non-regular entry is never written over even while the
// path is rendered — the apply's destination preflight refuses the whole
// run before any write (preflightApplyDestinations), leaving the entry in
// place; and a regular file update cannot open is never written over either
// — there the live write fails and update reports the run incomplete. The
// unreadable-file branch is reachable only where the diagnostic itself could
// not read the file, which is exactly where update (the same operator) cannot
// write it either.
func rosterArtifactRemedy(rel string, disp rosterUpdateDisposition, fault rosterArtifactFault) string {
	const byHand = "then run `vh-agent-harness update`, then restart opencode"
	switch {
	case fault == rosterFaultNotRegular && disp == rosterUpdateRenders:
		return fmt.Sprintf("`vh-agent-harness update` cannot write over it — remove %s by hand, %s", rel, byHand)
	case fault == rosterFaultNotRegular:
		return fmt.Sprintf("`vh-agent-harness update` does not touch it — remove %s by hand, %s", rel, byHand)
	case fault == rosterFaultUnreadable && disp == rosterUpdateRenders:
		return fmt.Sprintf("`vh-agent-harness update` cannot rewrite a file it cannot open — restore its readability or remove %s by hand, %s", rel, byHand)
	case fault == rosterFaultUnreadable:
		return fmt.Sprintf("`vh-agent-harness update` does not touch it — restore its readability or remove %s by hand, %s", rel, byHand)
	case disp == rosterUpdateSkips:
		return fmt.Sprintf("`vh-agent-harness update` does not touch it — remove or repair %s by hand, %s", rel, byHand)
	}
	return "run `vh-agent-harness update` to rewrite it, then restart opencode"
}

// rosterCompoundRemedy speaks a remedy clause in the compound state: the
// artifact on disk is refused AND the roster inputs do not compile on this
// machine (compound). `update` aborts at the compile step, before it writes
// anything, so the bare clause ("run `update` …") would leave the refused
// artifact exactly where it is. The refusal still leads — it is what a live
// review trips over — and the clause is still spoken, but only as the step
// after the input is fixed. Outside the compound state the clause is spoken
// as it stands. Shared by every `doctor` diagnostic that prescribes a remedy
// for the artifact path (the review-roster section and the config-refs
// clause), so the two cannot disagree.
func rosterCompoundRemedy(clause string, compound bool) string {
	if !compound {
		return clause
	}
	return fmt.Sprintf("the roster also cannot be compiled on this machine, so `vh-agent-harness update` fails before it "+
		"writes anything — fix the input first; then %s", clause)
}

func rosterArtifactPath(target string) string {
	return filepath.Join(target, filepath.FromSlash(resolver.RosterArtifactRelPath))
}

// rosterArtifactReadError returns why the live artifact cannot be read when
// something IS at its path (a directory, a permission, an I/O error): nil
// when the path is absent or the file reads. The entry is inspected before
// anything is opened (readRosterArtifactEntry).
func rosterArtifactReadError(target string) error {
	_, _, _, err := readRosterArtifactEntry(target)
	if err != nil && !errors.Is(err, fs.ErrNotExist) {
		return err
	}
	return nil
}

// rosterDriftProvenance explains a managed-drift FAIL when the compiled
// roster artifact or opencode.jsonc is among the drifted paths. It returns ""
// for every install without a compiled roster (so the zero-config output is
// byte-identical) and never changes the FAIL it is appended to.
func rosterDriftProvenance(target, staging string, driftedPaths []string, rs *managedDriftRoster) string {
	if rs == nil {
		return ""
	}
	var artifactDrifted, configDrifted bool
	for _, p := range driftedPaths {
		switch filepath.ToSlash(p) {
		case resolver.RosterArtifactRelPath:
			artifactDrifted = true
		case opencodeJSONCRel:
			configDrifted = true
		}
	}
	if !artifactDrifted && !configDrifted {
		return ""
	}
	if rs.roster == nil {
		// The compiler did not run for this render. The only roster state
		// this check can PROVE from here is a stale compiled artifact: the
		// file says roster.compiled: true while the render wants the
		// uncompiled placeholder — or something sits at the path that no
		// consumer can read. opencode.jsonc is left alone — without a
		// compile there is no provenance to attribute its bytes to.
		// Every remedy here follows what the next `update` does to the path:
		// it resets a well-formed compiled artifact, and never writes an
		// unparseable or unreadable one (rosterUpdateDisposition).
		if artifactDrifted {
			disp := rosterUpdateDispositionOfRender(target, rs)
			if err := rosterArtifactReadError(target); err != nil {
				return fmt.Sprintf(" — review roster: %s cannot be read (%v) — the review consumers do not dispatch the compiled roster; %s",
					resolver.RosterArtifactRelPath, err, rosterArtifactRemedy(resolver.RosterArtifactRelPath, disp, rosterFaultUnreadable))
			}
			if staleCompiledRoster(target) {
				// What a live review does with the stale artifact depends
				// on what the reference loader can make of it: the strict
				// reader decides, never the lenient stale predicate alone.
				note := " — review roster: STALE compiled artifact — the review roster compiler is not selected for this render, yet " +
					resolver.RosterArtifactRelPath + " says roster.compiled: true; "
				live, liveErr := readCompiledRoster(target)
				var onlyTiers, onlyActive []string
				if live != nil {
					onlyTiers, onlyActive = live.InconsistentMembership()
				}
				switch {
				case live == nil:
					w := rosterRefusalWordingOf(liveErr, "doctor", "")
					note += fmt.Sprintf("%s (%s %s), and `vh-agent-harness update` replaces it with the uncompiled placeholder; restart opencode after the update",
						w.liveReview, resolver.RosterArtifactRelPath, w.fileState)
				case len(onlyTiers)+len(onlyActive) > 0:
					note += "a live review refuses to dispatch it (its active tiers and roster.seats disagree), and `vh-agent-harness update` replaces it with the uncompiled placeholder; restart opencode after the update"
				default:
					note += "a live review keeps dispatching it until `vh-agent-harness update` replaces it with the uncompiled placeholder; restart opencode after the update"
				}
				return note
			}
			// A file the reader refuses that does not say compiled is not
			// provably a stale artifact, so the next `update` never writes
			// it (rosterUpdateSkips): the operator clears it by hand. What a
			// live review does with it is said only as far as the refusal
			// class establishes.
			if _, parseErr := readCompiledRoster(target); parseErr != nil {
				w := rosterRefusalWordingOf(parseErr, "doctor", "")
				return fmt.Sprintf(" — review roster: %s %s (%s) — %s; %s",
					resolver.RosterArtifactRelPath, w.fileState, rosterOneLine(parseErr.Error()), w.liveReview,
					rosterArtifactRemedy(resolver.RosterArtifactRelPath, disp, rosterFaultContent))
			}
		}
		return ""
	}
	var diff resolver.RosterDiff
	if artifactDrifted {
		diff = resolver.DiffRosters(liveCompiledRoster(target), rs.roster.roster)
	}
	var notes []string
	if artifactDrifted {
		notes = append(notes, artifactDriftNote(target, diff))
	}
	if configDrifted {
		notes = append(notes, configDriftNote(target, staging, diff))
	}
	if len(notes) == 0 {
		return ""
	}
	return rosterOneLine(" — review roster: " + strings.Join(notes, "; "))
}

// readCompiledRoster reads the live artifact through the ONE reader. The
// artifact is nil when the file is missing, when the reader refuses it (err
// is the refusal, carrying its class), and when it is the uncompiled
// placeholder (err is nil). The path is read through readRosterArtifactEntry, so
// a non-regular entry is reported as that and never opened.
func readCompiledRoster(target string) (*resolver.RosterArtifact, error) {
	raw, entry, _, err := readRosterArtifactEntry(target)
	if entry == rosterArtifactAbsent {
		return nil, &fs.PathError{Op: "open", Path: rosterArtifactPath(target), Err: fs.ErrNotExist}
	}
	if err != nil {
		return nil, err
	}
	a, err := resolver.ParseRosterArtifact(raw)
	if err != nil {
		return nil, err
	}
	if !a.Roster.Compiled {
		return nil, nil
	}
	return a, nil
}

// liveCompiledRoster reads the live COMPILED artifact, or returns nil when it
// is missing, unreadable, refused by the reader, or the uncompiled
// placeholder.
func liveCompiledRoster(target string) *resolver.RosterArtifact {
	a, _ := readCompiledRoster(target)
	return a
}

// artifactDriftNote classifies the difference between the artifact on disk
// and the one this render compiled. The file's own state is read first: a
// missing, unreadable, or uncompiled artifact is never compared as a roster.
// It runs only while the compiler is selected, so the artifact path is
// rendered: `update` overwrites a readable file there, and never a file it
// cannot open nor a non-regular entry (rosterArtifactRemedy).
func artifactDriftNote(target string, diff resolver.RosterDiff) string {
	const rel = resolver.RosterArtifactRelPath
	raw, entry, info, readErr := readRosterArtifactEntry(target)
	if entry == rosterArtifactAbsent {
		return "no compiled roster is on disk; `vh-agent-harness update` writes it — restart opencode afterwards"
	}
	if info != nil || readErr != nil {
		fault := rosterFaultUnreadable
		if info != nil {
			fault = rosterFaultNotRegular
		}
		return fmt.Sprintf("%s cannot be read (%v) — not explained by user-layer provenance; %s",
			rel, readErr, rosterArtifactRemedy(rel, rosterUpdateRenders, fault))
	}
	live, err := resolver.ParseRosterArtifact(raw)
	if err != nil {
		w := rosterRefusalWordingOf(err, "doctor", "")
		if w.legacyDispatched {
			return fmt.Sprintf("%s %s (%v) — the declaration is not applied yet; run `vh-agent-harness update`, then restart opencode",
				rel, w.fileState, err)
		}
		return fmt.Sprintf("%s %s (%v) — `vh-agent-harness update` rewrites it", rel, w.fileState, err)
	}
	if !live.Roster.Compiled {
		return "the file on disk is the uncompiled placeholder — the declaration is not applied yet; run `vh-agent-harness update`, then restart opencode"
	}
	switch {
	case diff.Empty():
		return "the roster section is identical; the bytes differ outside it (a compiler or generated-note change) — run `vh-agent-harness update`"
	case len(diff.Unexplained) > 0:
		return fmt.Sprintf("real drift, not explained by user-layer provenance — roster inputs changed since the last apply (or the artifact was edited): %s%s; run `vh-agent-harness update`, then restart opencode",
			rosterInline(diff.Unexplained, rosterInlineCap), rosterAlsoUserLayer(diff))
	case len(diff.UserExplained) > 0:
		return fmt.Sprintf("operator-preference difference — every difference is sourced from the user layer: %s; `update` rewrites it with THIS machine's user layer%s",
			rosterInline(diff.UserExplained, rosterInlineCap), rosterPreferenceAdvice(diff))
	default:
		return fmt.Sprintf("layer metadata only (%s): %s — no seat, model, tier, mode or fallback differs; `update` rewrites it with this machine's layer state",
			metadataLayersPhrase(diff), rosterInline(diff.Metadata, rosterInlineCap))
	}
}

// metadataLayersPhrase names the layers of a metadata-only difference for the
// managed-drift note ("user layer", "repo layer", "user and repo layers").
func metadataLayersPhrase(d resolver.RosterDiff) string {
	switch layers := d.MetadataLayers(); len(layers) {
	case 1:
		return layers[0] + " layer"
	case 2:
		return "user and repo layers"
	}
	return "layers"
}

// rosterMetadataLabel names the label of a metadata-only difference by the
// layer whose recorded source or presence differs (resolver.RosterDiff's
// MetadataLayers): only a user-layer difference is this machine's operator
// preference; a repo-layer difference means the artifact was compiled under
// another repository state, and both layers at once is named as that.
func rosterMetadataLabel(d resolver.RosterDiff) string {
	layers := d.MetadataLayers()
	switch {
	case len(layers) == 1 && layers[0] == "user":
		return "operator-preference difference (user-layer metadata only — no seat, model, tier, mode or fallback differs)"
	case len(layers) == 1 && layers[0] == "repo":
		return "repository-layer metadata difference (no seat, model, tier, mode or fallback differs)"
	case len(layers) == 2:
		return "layer metadata difference (user and repo layers — no seat, model, tier, mode or fallback differs)"
	}
	return "layer metadata difference (no seat, model, tier, mode or fallback differs)"
}

// rosterPreferenceAdvice is the shared-repository advice attached to an
// operator-preference difference. It is withheld when a legacy selector is
// bound on exactly one side of a model difference: a legacy selector
// (.local/config/agent-model/<id>) is read in EVERY review_roster mode, so
// repo-only would not remove that difference and the advice would mislead.
func rosterPreferenceAdvice(d resolver.RosterDiff) string {
	if d.LegacySelectorSided {
		return ""
	}
	return "; a shared repository should set review_roster mode repo-only"
}

// configDriftNote classifies the difference between the live opencode.jsonc
// and the staged re-render. The roster owns a bounded part of that file: the
// `model` key of every seat's agent block and the whole agent block of a
// declared seat (plus the edges that name it). The difference is an
// operator-preference difference only when EVERY differing path lies in that
// roster-owned part AND the roster difference behind it is user-explained.
func configDriftNote(target, staging string, diff resolver.RosterDiff) string {
	liveRaw, err := os.ReadFile(filepath.Join(target, opencodeJSONCRel))
	if err != nil {
		return "opencode.jsonc: unreadable on disk (" + err.Error() + ") — not explained by user-layer provenance"
	}
	stagedRaw, err := os.ReadFile(filepath.Join(staging, opencodeJSONCRel))
	if err != nil {
		return "opencode.jsonc: unreadable in the fresh render (" + err.Error() + ") — not explained by user-layer provenance"
	}
	live, liveOK := parseOpencodeConfigDoc(liveRaw)
	staged, stagedOK := parseOpencodeConfigDoc(stagedRaw)
	if !liveOK || !stagedOK {
		return "opencode.jsonc: not parseable on both sides — not explained by user-layer provenance"
	}
	diffs := jsonPathDiffs("", live, staged)
	var explained, unexplained []string
	for _, d := range diffs {
		if rosterPathExplained(d.path, diff) {
			explained = append(explained, d.String())
		} else {
			unexplained = append(unexplained, d.String())
		}
	}
	switch {
	case len(diffs) == 0:
		return "opencode.jsonc: no structural difference (comments or formatting only) — not roster content"
	case len(unexplained) > 0:
		return fmt.Sprintf("opencode.jsonc: differs outside user-layer roster content (%s) — not explained by user-layer provenance",
			rosterInline(unexplained, rosterPathCap))
	default:
		return fmt.Sprintf("opencode.jsonc: operator-preference difference — only roster model bindings and declared-seat blocks sourced from the user layer differ (%s)",
			rosterInline(explained, rosterPathCap))
	}
}

// rosterPathExplained reports whether a differing opencode.jsonc path lies in
// the user-layer-sourced part of the roster-owned content. The roster owns
// exactly three shapes of path, and ONLY those count — a key that merely
// carries a seat's ID somewhere else (an unrelated top-level or agent key
// named like the seat) is not roster content:
//
//   - `agent.<id>.model` — the model binding of a seat whose model difference
//     is user-explained;
//   - `agent.<id>` — the whole block of a user-declared seat registered on
//     one side only (jsonPathDiffs reports a one-sided block once, here);
//   - `agent.<orchestrator>.permission.task.<id>` — the delegation edge the
//     permission emitter adds to the commit-reviewer orchestrator's task
//     allowlist for a user-declared seat.
func rosterPathExplained(path string, diff resolver.RosterDiff) bool {
	segs := strings.Split(path, ".")
	switch {
	case len(segs) == 3 && segs[0] == "agent" && segs[2] == "model":
		return slices.Contains(diff.ModelUserExplainedSeats, segs[1])
	case len(segs) == 2 && segs[0] == "agent":
		return slices.Contains(diff.UserOnlySeats, segs[1])
	case len(segs) == 5 && segs[0] == "agent" && segs[1] == reviewerOrchestratorID &&
		segs[2] == "permission" && segs[3] == "task":
		return slices.Contains(diff.UserOnlySeats, segs[4])
	}
	return false
}

// jsonPathDiff is one differing path between two parsed config documents.
type jsonPathDiff struct {
	path string
	// side names the side that carries the value when the other lacks it
	// ("" when both carry different values).
	side string
}

func (d jsonPathDiff) String() string {
	if d.side == "" {
		return d.path
	}
	return d.path + " (" + d.side + ")"
}

// jsonPathDiffs lists every path at which two parsed documents differ. Maps
// are walked key by key; a value present on one side only is reported once at
// its own path (its subtree is not walked); two differing scalars or lists
// are reported once at their path.
func jsonPathDiffs(prefix string, a, b any) []jsonPathDiff {
	am, aOK := a.(map[string]any)
	bm, bOK := b.(map[string]any)
	if !aOK || !bOK {
		if reflect.DeepEqual(a, b) {
			return nil
		}
		if prefix == "" {
			return []jsonPathDiff{{path: "(root)"}}
		}
		return []jsonPathDiff{{path: prefix}}
	}
	keys := make([]string, 0, len(am)+len(bm))
	for k := range am {
		keys = append(keys, k)
	}
	for k := range bm {
		if _, ok := am[k]; !ok {
			keys = append(keys, k)
		}
	}
	sort.Strings(keys)
	var out []jsonPathDiff
	for _, k := range keys {
		p := k
		if prefix != "" {
			p = prefix + "." + k
		}
		av, inA := am[k]
		bv, inB := bm[k]
		switch {
		case inA && inB:
			out = append(out, jsonPathDiffs(p, av, bv)...)
		case inA:
			out = append(out, jsonPathDiff{path: p, side: "applied side only"})
		default:
			out = append(out, jsonPathDiff{path: p, side: "fresh render only"})
		}
	}
	return out
}

// checkReviewRoster renders the conditional review-roster section. The second
// return value is false when the section must be omitted (nothing at the
// artifact path or only the uncompiled placeholder, no compile for this
// render, no roster error to report).
//
// The order of the branches is the order of authority:
//
//  1. something sits at the artifact path but cannot be read (any stat or
//     read error but not-exist: a directory, a permission, a symbolic link
//     that cannot be resolved — never folded into "missing") — FAIL, whatever
//     else is true;
//  2. the file reads but is not a valid compiled roster — FAIL;
//  3. a compiled artifact on disk is validated against the reference
//     loader's membership rule on EVERY path — stale, beside a compile
//     error, or comparable alike — before any classification — FAIL;
//  4. the inputs do not compile — FAIL (the applied view is still shown);
//  5. WARN: cannot compare, stale, not applied yet, or an
//     applied-vs-desired difference.
func checkReviewRoster(target string, rs *managedDriftRoster) (rosterReport, bool) {
	const name = "review-roster"
	var fresh *resolver.CompiledRoster
	var renderErr error
	if rs != nil {
		if rs.roster != nil {
			fresh = rs.roster.roster
		}
		renderErr = rs.err
	}
	rosterErr := asRosterRenderError(renderErr)

	res := func(tier, detail string, lines ...string) (rosterReport, bool) {
		for i := range lines {
			lines[i] = rosterOneLine(lines[i])
		}
		// Retained body-only leaf prompt (reviewer roster): one informational
		// line in every section this doctor shows, ahead of the running-state
		// line. A dormant render leaves the file as it is, so the line never
		// moves the tier — retained is a state, not drift.
		var rc *rosterCompile
		if rs != nil {
			rc = rs.roster
		}
		if retained := retainedLeafPromptLine(target, rc, renderErr != nil); retained != "" {
			at := len(lines)
			for i, l := range lines {
				if l == rosterRunningLine {
					at = i
					break
				}
			}
			lines = append(lines[:at], append([]string{rosterOneLine(retained)}, lines[at:]...)...)
		}
		return rosterReport{result: checkResult{name: name, tier: tier, detail: rosterOneLine(detail)}, lines: lines}, true
	}
	// What the next `update` does to the artifact path decides every remedy
	// this section prescribes (rosterArtifactRemedy): resolved once, and
	// only where a remedy is spoken — a clean comparable install never
	// reaches the resolver behind it.
	var disp rosterUpdateDisposition
	var dispKnown bool
	disposition := func() rosterUpdateDisposition {
		if !dispKnown {
			disp, dispKnown = rosterUpdateDispositionOfRender(target, rs), true
		}
		return disp
	}
	// In the compound state (rosterErr) the headline below names the
	// artifact refusal first, and the clause follows only as the step after
	// the input is fixed (rosterCompoundRemedy).
	remedy := func(fault rosterArtifactFault) string {
		return rosterCompoundRemedy(rosterArtifactRemedy(resolver.RosterArtifactRelPath, disposition(), fault), rosterErr)
	}
	// contextLines state what this render could and could not do with the
	// artifact: a compile error beside it, or no compiler selected at all.
	// When nothing readable sits at the artifact path, no roster is being
	// dispatched and managed-drift does not track the path, so the stale
	// line must not claim either; when the reader refused the file, the
	// line claims only what the refusal class establishes. And it says
	// about `update` only what the disposition establishes: a well-formed
	// compiled artifact is replaced, anything else is never written.
	contextLines := func(dispatch rosterDispatchState) []string {
		var lines []string
		if rosterErr {
			lines = append(lines, "compile error on this machine: "+strings.TrimPrefix(renderErr.Error(), "seam: "))
		}
		if fresh == nil && renderErr == nil {
			line := "stale: the review roster compiler is not selected for this render; "
			if disposition() == rosterUpdateSkips {
				// Nothing at the path provably says roster.compiled: true,
				// so the path is inactive residue `update` never writes; the
				// remedy (by hand) is on the FAIL line.
				untouched := "and `vh-agent-harness update` does not write " + resolver.RosterArtifactRelPath + " while the compiler is unselected"
				switch dispatch {
				case rosterDispatchUnknown:
					line += "this doctor cannot say whether a live review dispatches the file on disk, " + untouched
				default:
					line += "no compiled roster a review can dispatch is on disk, " + untouched
				}
				lines = append(lines, line)
				return lines
			}
			switch dispatch {
			case rosterDispatchLive:
				line += "a live review keeps dispatching this roster until `vh-agent-harness update` replaces the artifact with the uncompiled placeholder (managed-drift FAILs on the same file until then)"
			case rosterDispatchUnknown:
				line += "this doctor cannot say whether a live review dispatches the file on disk, and `vh-agent-harness update` replaces the artifact with the uncompiled placeholder"
			default:
				line += "no compiled roster a review can dispatch is on disk, and `vh-agent-harness update` replaces the artifact with the uncompiled placeholder"
			}
			lines = append(lines, line)
		}
		return lines
	}

	// The entry at the path is inspected BEFORE anything is opened
	// (readRosterArtifactEntry): a directory or a named pipe never reaches
	// os.ReadFile — the pipe would block, the directory is not a roster.
	raw, entry, info, readErr := readRosterArtifactEntry(target)
	if entry == rosterArtifactNotRegular || readErr != nil {
		// 1. Present, but not readable. Never folded into "missing" or into
		// the section's omission: the review consumers cannot dispatch a
		// roster nobody can read.
		lines := []string{fmt.Sprintf("%s on disk: %v", resolver.RosterArtifactRelPath, readErr)}
		if fresh != nil {
			lines = append(lines, rosterDesiredLines(fresh)...)
		}
		lines = append(lines, contextLines(rosterDispatchNone)...)
		lines = append(lines, rosterRunningLine)
		if info != nil {
			// The reference loader tests is_file() first: a directory (or
			// any non-regular file, a link that cannot be resolved) is
			// skipped and the review silently runs the LEGACY two-file
			// roster instead of the compiled one. `update` never writes over
			// such an entry, whatever the selection: the remedy is removal
			// by hand.
			return res(tierFail, fmt.Sprintf(
				"%s is not a regular file (%v) — the review consumers skip it and fall back to the legacy two-file roster, so the compiled roster is NOT what a live review dispatches; %s",
				resolver.RosterArtifactRelPath, readErr, remedy(rosterFaultNotRegular)), lines...)
		}
		return res(tierFail, fmt.Sprintf(
			"%s cannot be read (%v) — a live review refuses to dispatch on it; %s",
			resolver.RosterArtifactRelPath, readErr, remedy(rosterFaultUnreadable)), lines...)
	}

	var live *resolver.RosterArtifact
	var parseErr error
	if entry == rosterArtifactFile {
		live, parseErr = resolver.ParseRosterArtifact(raw)
	}
	unreadable := entry == rosterArtifactFile && parseErr != nil
	compiledOnDisk := entry == rosterArtifactFile && parseErr == nil && live.Roster.Compiled

	if fresh == nil && !rosterErr && !unreadable && !compiledOnDisk {
		return rosterReport{}, false
	}

	switch {
	case unreadable:
		// 2. Reads, but is not a roster this reader can classify. What a
		// LIVE REVIEW does with it is a different fact, and only the
		// reader's refusal class establishes it: the reference loader
		// refuses the file too (no review dispatches it), or accepts and
		// keeps dispatching it while doctor refuses to classify it, or —
		// a document this reader cannot parse — doctor cannot say. What
		// clears the file is equally not the reader's to say: `update`
		// rewrites it only while it renders the path or resets a provably
		// compiled artifact; an unparseable document under a deselected
		// compiler is left for the operator to remove or repair.
		w := rosterRefusalWordingOf(parseErr, "doctor", remedy(rosterFaultContent))
		lines := []string{fmt.Sprintf("%s %s: %v", resolver.RosterArtifactRelPath, w.fileState, parseErr)}
		if fresh != nil {
			lines = append(lines, rosterDesiredLines(fresh)...)
		}
		lines = append(lines, contextLines(w.dispatch)...)
		lines = append(lines, rosterRunningLine)
		return res(tierFail, w.headline, lines...)

	case compiledOnDisk:
		// 3. A compiled artifact is on disk: a live review reads it. The
		// membership rule the reference loader raises on runs before any
		// classification, so a stale or side-lined artifact is validated
		// exactly like a comparable one.
		if onlyTiers, onlyActive := live.InconsistentMembership(); len(onlyTiers)+len(onlyActive) > 0 {
			lines := append(rosterViewLines(rosterStateApplied, live),
				fmt.Sprintf("inconsistent: active-tier leaves that are not active registered seats: %s; active seats listed in no active tier: %s",
					strings.Join(onlyTiers, ", "), strings.Join(onlyActive, ", ")))
			// The loader refuses an inconsistent roster, so the context
			// line must not say a review keeps dispatching it.
			lines = append(lines, contextLines(rosterDispatchNone)...)
			lines = append(lines, rosterRunningLine)
			return res(tierFail,
				"the compiled artifact is inconsistent — its active tiers and roster.seats disagree, so the review consumers refuse to dispatch it; "+remedy(rosterFaultContent), lines...)
		}
	}

	switch {
	case rosterErr:
		// 4. Invalid or unreadable inputs stay errors: no roster was compiled,
		// so nothing below is a comparison. When a compiled artifact is
		// still on disk it is what a live review reads — show it, labelled.
		var lines []string
		if compiledOnDisk {
			lines = rosterViewLines(rosterStateApplied, live)
		}
		lines = append(lines, rosterRunningLine)
		return res(tierFail, fmt.Sprintf(
			"the review roster cannot be compiled on this machine — %s — invalid or unreadable inputs stay errors; fix the input, then run `vh-agent-harness update`",
			strings.TrimPrefix(renderErr.Error(), "seam: ")), lines...)

	case fresh == nil && renderErr != nil:
		// The re-render failed before the roster step: there is no desired
		// state to compare against, and the failure is not the roster's.
		lines := append(rosterViewLines(rosterStateApplied, live), rosterRunningLine)
		return res(tierWarn, fmt.Sprintf(
			"cannot compare the applied roster with a fresh compile — the re-render failed before the roster step (%s); the view below is the applied state only",
			strings.TrimPrefix(renderErr.Error(), "seam: ")), lines...)

	case fresh == nil:
		// STALE: the compiler is not selected while the artifact on disk
		// says compiled. Both review consumers read that artifact.
		lines := append(rosterViewLines(rosterStateApplied, live),
			"stale: the review roster compiler is not selected for this render; a live review keeps dispatching this roster until `vh-agent-harness update` replaces the artifact with the uncompiled placeholder (managed-drift FAILs on the same file until then)",
			rosterRunningLine)
		return res(tierWarn, fmt.Sprintf(
			"STALE compiled artifact — capability %s is not selected for this render, yet %s says roster.compiled: true; run `vh-agent-harness update` to retire it, then restart opencode",
			resolver.CapabilityReviewRoster, resolver.RosterArtifactRelPath), lines...)
	}

	// 5. A fresh compile exists: compare it with what is applied.
	if !compiledOnDisk {
		where := resolver.RosterArtifactRelPath + " is missing"
		if entry == rosterArtifactFile {
			where = resolver.RosterArtifactRelPath + " holds the uncompiled placeholder"
		}
		lines := append(rosterDesiredLines(fresh),
			"not applied yet: run `vh-agent-harness update`, then restart opencode",
			rosterRunningLine)
		return res(tierWarn, fmt.Sprintf(
			"the review roster compiler is selected but no compiled roster is applied yet (%s) — run `vh-agent-harness update`, then restart opencode", where), lines...)
	}

	diff := resolver.DiffRosters(live, fresh)
	lines := rosterViewLines(rosterStateApplied, live)
	if !diff.Empty() {
		lines = append(lines, "differs from a fresh compile on this machine: "+rosterDiffInline(diff))
	}
	lines = append(lines, rosterRunningLine)

	// The roster section can agree while the bytes differ (a compiler or
	// generated-note change); that is still a difference `update` owns.
	want, marshalErr := fresh.MarshalArtifact()
	bytesEqual := marshalErr == nil && string(want) == string(raw)

	switch {
	case diff.Empty() && bytesEqual:
		return res(tierPass, fmt.Sprintf(
			"compiled roster applied = desired (%d active of %d registered seat(s); mode %s; session-model fallback %s)",
			live.Roster.ActiveCount, len(live.Roster.Seats), live.Roster.Mode, rosterFallbackWord(live.Roster.SessionModelFallback)), lines...)
	case diff.Empty():
		lines = append(lines[:len(lines)-1],
			"the file bytes differ from a fresh compile only outside the roster section (a compiler or generated-note change)",
			rosterRunningLine)
		return res(tierWarn,
			"the roster section is in sync but the artifact bytes differ outside it (a compiler or generated-note change) — run `vh-agent-harness update`, then restart opencode", lines...)
	case diff.OnlyMetadata():
		return res(tierWarn, fmt.Sprintf(
			"%s: %s — `vh-agent-harness update` rewrites it with this machine's layer state; restart opencode afterwards",
			rosterMetadataLabel(diff), rosterInline(diff.Metadata, rosterInlineCap)), lines...)
	case len(diff.Unexplained) == 0:
		return res(tierWarn, fmt.Sprintf(
			"operator-preference difference — every difference is sourced from the user layer: %s; `vh-agent-harness update` rewrites it with THIS machine's user layer%s; restart opencode afterwards",
			rosterInline(diff.UserExplained, rosterInlineCap), rosterPreferenceAdvice(diff)), lines...)
	default:
		return res(tierWarn, fmt.Sprintf(
			"roster inputs changed since the last apply — not explained by user-layer provenance (real drift; managed-drift FAILs on it): %s%s; run `vh-agent-harness update`, then restart opencode",
			rosterInline(diff.Unexplained, rosterInlineCap), rosterAlsoUserLayer(diff)), lines...)
	}
}

// rosterDesiredLines renders the DESIRED roster of a fresh compile. A roster
// that cannot render (it carries no shipped base) says so instead of
// dereferencing it.
func rosterDesiredLines(fresh *resolver.CompiledRoster) []string {
	a, err := fresh.Artifact()
	if err != nil {
		return []string{"desired (a fresh compile on this machine; not yet applied) — cannot be rendered: " + err.Error()}
	}
	return rosterViewLines(rosterStateDesired, a)
}

// rosterAlsoUserLayer keeps the user-layer lines visible beside a real-drift
// headline: when both classes are present the headline names the real drift
// first, then the operator-preference lines, so neither class is dropped.
func rosterAlsoUserLayer(d resolver.RosterDiff) string {
	if len(d.UserExplained) == 0 {
		return ""
	}
	return "; operator preference (user layer): " + rosterInline(d.UserExplained, rosterInlineCap)
}

// rosterDiffInline renders a diff with its buckets labelled, so a layer
// metadata line never reads as an effective roster change.
func rosterDiffInline(d resolver.RosterDiff) string {
	var groups []string
	if len(d.Unexplained) > 0 {
		groups = append(groups, "not explained by user-layer provenance: "+rosterInline(d.Unexplained, rosterInlineCap))
	}
	if len(d.UserExplained) > 0 {
		groups = append(groups, "user layer: "+rosterInline(d.UserExplained, rosterInlineCap))
	}
	if len(d.Metadata) > 0 {
		groups = append(groups, "layer metadata: "+rosterInline(d.Metadata, rosterInlineCap))
	}
	return strings.Join(groups, "; ")
}

const (
	rosterStateApplied = "applied"
	rosterStateDesired = "desired"
)

// rosterViewLines renders one roster state: the state label, mode, fallback
// selection, layers, tiers, every ACTIVE seat with its per-key provenance,
// the inactive seats, and the seats that inherit the session model.
func rosterViewLines(state string, a *resolver.RosterArtifact) []string {
	if a == nil {
		return []string{"no roster to describe"}
	}
	sec := a.Roster
	label := fmt.Sprintf("applied: %s", resolver.RosterArtifactRelPath)
	if state == rosterStateDesired {
		label = "desired (a fresh compile on this machine; not yet applied)"
	}
	var lines []string
	lines = append(lines, fmt.Sprintf("%s — %d active of %d registered seat(s)", label, countActiveSeats(sec.Seats), len(sec.Seats)))
	fallback := "not selected (an unresolved seat is refused until a model is configured)"
	if sec.SessionModelFallback {
		fallback = "selected (an unresolved seat inherits the calling session's model)"
	}
	lines = append(lines, fmt.Sprintf("mode: %s | session-model fallback: %s", sec.Mode, fallback))
	lines = append(lines, rosterLayersLine(sec.Mode, sec.Layers))
	lines = append(lines, "tiers: "+rosterTierSummary(a.Tiers))
	var inactive []string
	for _, s := range sec.Seats {
		if s.Active {
			lines = append(lines, s.Describe(sec.SessionModelFallback))
		} else {
			inactive = append(inactive, fmt.Sprintf("%s (tier %s)", s.ID, s.Tier))
		}
	}
	if len(inactive) > 0 {
		lines = append(lines, "inactive (registered, never dispatched): "+strings.Join(inactive, ", "))
	}
	if ids := sec.SessionModelSeats(); len(ids) > 0 {
		lines = append(lines, "inherits the session model (no selector is needed; the review must disclose it by seat): "+strings.Join(ids, ", "))
	} else {
		line := "no active seat inherits the session model"
		if !sec.SessionModelFallback {
			line += " (the fallback is not selected: an unresolved seat is refused instead)"
		}
		lines = append(lines, line)
	}
	return lines
}

func countActiveSeats(seats []resolver.RosterSeat) int {
	n := 0
	for _, s := range seats {
		if s.Active {
			n++
		}
	}
	return n
}

func rosterFallbackWord(on bool) string {
	if on {
		return "selected"
	}
	return "not selected"
}

func rosterLayersLine(mode string, l resolver.RosterLayers) string {
	user := l.User.Source
	if user == "" {
		user = "(no source recorded)"
	}
	userState := "absent"
	switch {
	case l.User.Present:
		userState = "present"
	case mode == string(resolver.RosterModeRepoOnly):
		userState = "not consulted (mode repo-only)"
	}
	repo := l.Repo.Source
	if repo == "" {
		repo = "(no source recorded)"
	}
	repoState := "absent"
	if l.Repo.Present {
		repoState = "present"
	}
	return fmt.Sprintf("layers: user %s (%s); repo %s (%s); shipped base %s", user, userState, repo, repoState, resolver.ShippedBaseRelPath)
}

func rosterTierSummary(tiers []resolver.RosterTier) string {
	parts := make([]string, 0, len(tiers))
	for _, t := range tiers {
		state := "active"
		if t.Disabled {
			state = "disabled"
		}
		parts = append(parts, fmt.Sprintf("%s(%s: %s)", t.Name, state, strings.Join(t.Leaves, " ")))
	}
	return strings.Join(parts, "; ")
}
