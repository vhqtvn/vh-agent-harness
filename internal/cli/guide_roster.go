package cli

import (
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"unicode/utf8"

	"github.com/vhqtvn/vh-agent-harness/internal/resolver"
)

// reviewerModelStep derives the commit-review selector step of the installed
// phase from the real roster state, so `guide` and the install/update footers
// (printNextStepsFooter) never tell an operator that the orchestrator refuses
// every dispatch when it does not. Five states, in order of authority:
//
//   - a COMPILED roster on disk is the single source. Before anything is
//     derived from it, the two rules the reference loader raises on before
//     every dispatch run — the parser's contract (inside
//     resolver.ParseRosterArtifact) and the membership rule (its active tiers
//     must list exactly the seats roster.seats marks active) — and an
//     artifact either refuses is a cannot-run step. Of the seats a VALID
//     roster marks active, one with an unresolved binding inherits the
//     session model when the fallback is selected (no selector is needed)
//     and is refused otherwise; one bound to a selector is refused while THAT
//     selector — the path the artifact records — is empty;
//   - an artifact the reader refuses is never treated as coverage, and the
//     step says what a live review does with it — by the refusal class
//     (resolver.RosterRefusalOf), never by assumption: a file the reference
//     loader refuses too is a cannot-run step; a file the loader ACCEPTS and
//     keeps dispatching (the reader-only refusals of README.agent.md, "Known
//     limits in this release") is a step that says the loader keeps
//     dispatching it while `guide` cannot classify it; a file this reader
//     cannot parse claims neither outcome; an uncompiled document this
//     binary does not read is skipped by the loader like any other one, so
//     the legacy step follows under a NOTE;
//   - without a compiled roster the shipped base merged with the legacy
//     override names the active seats (today's two-file path), defaulting to
//     the shipped a..d tier when neither file is here;
//   - a two-file roster the reference loader would raise on (a file that is
//     not strict JSON, or a merged document its parser refuses) is never
//     swapped for the other file or for the shipped seats: the step says the
//     legacy roster cannot be loaded and names the file;
//   - no step at all when every active seat is already covered.
//
// The second return value is false when there is nothing to tell the
// operator.
//
// Every cannot-run / skipped step ends with the remedy for the artifact path,
// and the remedy says about `update` only what the next `update` will really
// do there (rosterArtifactRemedy, on rosterUpdateDispositionFor — the live
// profile, the way a recurring render resolves it): `update` rewrites a
// readable file while it renders the path or resets a well-formed compiled
// artifact; an unparseable document, an unreadable file or a non-regular
// entry under a deselected compiler is left for the operator to clear.
func reviewerModelStep(root string) (string, bool) {
	if !commitReviewRendered(root) {
		return "", false
	}
	rel := resolver.RosterArtifactRelPath
	remedy := func(fault rosterArtifactFault) string {
		return rosterArtifactRemedy(rel, rosterUpdateDispositionFor(root), fault)
	}
	// The entry at the path is inspected before anything is opened
	// (readRosterArtifactEntry): a directory or a named pipe never reaches
	// os.ReadFile.
	raw, entry, info, err := readRosterArtifactEntry(root)
	switch entry {
	case rosterArtifactAbsent:
		return legacyRosterModelStep(root)
	case rosterArtifactNotRegular:
		// The reference loader (tier_cascade.py _read_compiled_roster)
		// skips anything that is not a regular file — a directory, a
		// symbolic link that cannot be resolved — and takes the legacy
		// path; guide follows the same split so its wording names the
		// roster a live review would really dispatch, and names the entry
		// (with the reader's error) instead of reading it as absent.
		return nonRegularArtifactStep(root, rel, info, err, remedy(rosterFaultNotRegular))
	}
	if err != nil {
		// The path holds a file the harness itself cannot read (an I/O
		// error, a permission). The loader's `open()` raises on it too.
		return unreadableArtifactStep(rel, err, remedy(rosterFaultUnreadable))
	}
	a, err := resolver.ParseRosterArtifact(raw)
	if err != nil {
		return refusedArtifactStep(root, rel, err, remedy(rosterFaultContent))
	}
	if a.Roster.Compiled {
		// The membership rule runs BEFORE any coverage or inheritance is
		// derived: the reference loader (validate_roster) raises on it
		// before every dispatch, so an inconsistent artifact covers no
		// seat and lets none inherit, whatever the selectors hold.
		if onlyInTiers, onlyActive := a.InconsistentMembership(); len(onlyInTiers)+len(onlyActive) > 0 {
			return inconsistentArtifactStep(rel, a, onlyInTiers, onlyActive, remedy(rosterFaultContent))
		}
		return compiledRosterModelStep(root, a)
	}
	// The uncompiled placeholder: the compile step did not run here.
	return legacyRosterModelStep(root)
}

// unreadableArtifactStep is the step for an artifact path that holds an
// entry the harness itself cannot read (an I/O error, a permission). The
// reference loader's `open()` raises on it too, so it must never read as
// coverage: no seat is covered while it is there. remedy is what clears the
// path (rosterArtifactRemedy).
func unreadableArtifactStep(rel string, err error, remedy string) (string, bool) {
	msg := rosterOneLine(err.Error())
	return fmt.Sprintf("Commit review cannot run under the compiled roster: %s on disk is not a readable compiled roster "+
		"(%s) — the review consumers refuse to dispatch on it; %s — "+
		"`{file:}` model bindings are resolved at config load.", rel, msg, remedy), true
}

// refusedArtifactStep is the step for a file the roster reader
// (resolver.ParseRosterArtifact) refused. "Guide cannot classify the file"
// is the same fact in every refusal class; what a LIVE REVIEW does with the
// file is not, and the step claims only what the class establishes
// (rosterRefusalWordingOf):
//
//   - the reference loader refuses the file too: a cannot-run step, exactly
//     as for a file nobody can read (a document that breaks the membership
//     rule beside a reader-only rule included — both are named);
//   - the loader ACCEPTS the file and keeps dispatching it (the reader-only
//     refusals): the step says so, and that `guide` cannot tell which seats
//     still need a model — never that review cannot run;
//   - this reader cannot parse the file (a NaN or Infinity literal): the
//     step claims neither outcome;
//   - an uncompiled document at a roster section version this binary does
//     not read: the loader skips it like any other uncompiled one, so the
//     legacy step follows under a NOTE.
//
// remedy is what clears the path (rosterArtifactRemedy): it is never a
// fixed "run `update`", because whether `update` rewrites an unparseable or
// uncompiled document depends on a selection this reader does not know.
func refusedArtifactStep(root, rel string, err error, remedy string) (string, bool) {
	w := rosterRefusalWordingOf(err, "guide", remedy)
	msg := rosterOneLine(err.Error())
	switch {
	case w.legacyDispatched:
		return skippedArtifactStep(root, fmt.Sprintf("NOTE: %s %s (%s), so the review consumers skip it and a live review "+
			"dispatches the LEGACY two-file roster; %s. ", rel, w.fileState, msg, remedy))
	case errors.Is(err, resolver.ErrRosterMembershipInconsistent):
		return fmt.Sprintf("Commit review cannot run under the compiled roster: %s %s (%s) — %s — "+
			"`{file:}` model bindings are resolved at config load.", rel, w.fileState, msg, remedy), true
	case w.dispatch == rosterDispatchLive:
		return fmt.Sprintf("Commit review keeps dispatching the compiled roster on disk, but this guide cannot classify it: "+
			"%s %s (%s) — this guide cannot say which active seats still need a model; %s — "+
			"`{file:}` model bindings are resolved at config load.", rel, w.fileState, msg, remedy), true
	case w.dispatch == rosterDispatchUnknown:
		return fmt.Sprintf("This guide cannot classify the compiled roster on disk: %s %s (%s) — the reference loader reads "+
			"the file with Python's json, which accepts the `NaN` and `Infinity` literals Go's encoding/json refuses, so "+
			"this guide cannot say whether a live review dispatches it or which seats need a model; %s — "+
			"`{file:}` model bindings are resolved at config load.", rel, w.fileState, msg, remedy), true
	}
	// The reader's contract-violation error already says the consumers
	// refuse to dispatch; a bare parse error does not, so the step says it
	// there.
	refusal := "the review consumers refuse to dispatch on it; "
	if strings.Contains(msg, "refuse to dispatch") {
		refusal = ""
	}
	return fmt.Sprintf("Commit review cannot run under the compiled roster: %s on disk is not a readable compiled roster "+
		"(%s) — %s%s — `{file:}` model bindings are resolved at config load.", rel, msg, refusal, remedy), true
}

// inconsistentArtifactStep is the step for a compiled artifact whose active
// tiers and roster.seats disagree. The reference loader raises
// "compiled review roster is inconsistent" on it before every dispatch, so
// the step names the offending leaves and seats — each with its tier — and
// never a selector to write or a seat that inherits. The step is folded onto
// one line: a seat id or a tier name carried in the file must not be able to
// forge a line of the step list. remedy is what clears the path
// (rosterArtifactRemedy).
func inconsistentArtifactStep(rel string, a *resolver.RosterArtifact, onlyInTiers, onlyActive []string, remedy string) (string, bool) {
	return rosterOneLine(fmt.Sprintf("Commit review cannot run under the compiled roster: %s is inconsistent — its active tiers and "+
		"roster.seats disagree, so the review consumers refuse to dispatch it (active-tier leaves that are not active "+
		"registered seats: %s; active seats listed in no active tier: %s) — %s — `{file:}` model bindings are resolved at config load.",
		rel, leavesWithTheirTiers(a, onlyInTiers), seatsWithTheirTiers(a, onlyActive), remedy)), true
}

// leavesWithTheirTiers names each leaf with the tier that lists it.
func leavesWithTheirTiers(a *resolver.RosterArtifact, leaves []string) string {
	if len(leaves) == 0 {
		return "none"
	}
	out := make([]string, 0, len(leaves))
	for _, leaf := range leaves {
		tier := "no tier"
		for _, t := range a.Tiers {
			if slices.Contains(t.Leaves, leaf) {
				tier = t.Name
				break
			}
		}
		out = append(out, fmt.Sprintf("%s (tier %s)", leaf, tier))
	}
	return strings.Join(out, ", ")
}

// seatsWithTheirTiers names each seat with the tier the artifact records for
// it (a disabled tier for a seat held off every active tier).
func seatsWithTheirTiers(a *resolver.RosterArtifact, ids []string) string {
	if len(ids) == 0 {
		return "none"
	}
	out := make([]string, 0, len(ids))
	for _, id := range ids {
		tier := "no tier recorded"
		if s, ok := a.Roster.Seat(id); ok && s.Tier != "" {
			tier = "tier " + s.Tier
		}
		out = append(out, fmt.Sprintf("%s (%s)", id, tier))
	}
	return strings.Join(out, ", ")
}

// skippedArtifactStep prefixes the legacy step with a NOTE about the entry
// at the roster path — an entry the review consumers skip, so a live review
// dispatches the LEGACY two-file roster. The operator is not told a compiled
// roster is in force; the note stands alone when every legacy seat is
// covered.
func skippedArtifactStep(root string, note string) (string, bool) {
	step, ok := legacyRosterModelStep(root)
	if !ok {
		return strings.TrimSpace(note), true
	}
	return note + step, true
}

// nonRegularArtifactStep is the step for a non-file entry at the roster path
// (a directory, a named pipe, a symbolic link that cannot be resolved): the
// loader tests is_file() first and skips it. readErr is the reader's error
// for the entry — for a link that cannot be resolved, the stat error that
// says why (never folded into absence: the managed write follows the link
// and fails). remedy is what clears the path (rosterArtifactRemedy): `update`
// never writes over such an entry, so it always names removal by hand.
func nonRegularArtifactStep(root, rel string, info os.FileInfo, readErr error, remedy string) (string, bool) {
	kind := fileKind(info)
	if info.Mode()&os.ModeSymlink != 0 && readErr != nil {
		kind = "a symbolic link that cannot be resolved: " + rosterOneLine(readErr.Error())
	}
	return skippedArtifactStep(root, fmt.Sprintf("NOTE: %s is not a regular file (%s), so the review consumers skip it and a live review "+
		"dispatches the LEGACY two-file roster; %s. ", rel, kind, remedy))
}

func fileKind(info os.FileInfo) string {
	switch {
	case info.IsDir():
		return "a directory"
	case info.Mode()&os.ModeSymlink != 0:
		return "a symbolic link"
	case info.Mode()&os.ModeSocket != 0:
		return "a socket"
	case info.Mode()&os.ModeNamedPipe != 0:
		return "a named pipe"
	}
	return "not a regular file"
}

// guideRetainedLeafPromptState is the one `State:` line `guide` prints for a
// RETAINED body-only leaf prompt, or "" when there is none to report. guide
// renders nothing, so "dormant" is read from the APPLIED artifact: the line
// appears only while a regular file the harness generated sits at
// resolver.LeafPromptRelPath (dormantLeafPromptOrigin) AND the applied
// roster declares no seat — no artifact, or the uncompiled placeholder,
// declares none; a compiled roster with a declared seat does, and then the
// copy is not retained but live. An artifact that cannot be read settles
// nothing, so nothing is said of it (reviewerModelStep reports the file).
func guideRetainedLeafPromptState(root string) string {
	a, err := readCompiledRoster(root)
	if err != nil && !errors.Is(err, fs.ErrNotExist) {
		return ""
	}
	if a != nil {
		for _, seat := range a.Roster.Seats {
			if seat.Declared {
				return ""
			}
		}
	}
	if _, ok := dormantLeafPromptOrigin(root); !ok {
		return ""
	}
	return resolver.LeafPromptRelPath + " retained — generated for an earlier declared seat and kept as it is while the applied roster declares none (never removed automatically); re-declaring a seat refreshes it on the next `vh-agent-harness update`"
}

// seatSelectorRel is the selector file the review consumers read for a seat:
// the path the artifact records (`model.path` — the one `preflight_models`
// opens and opencode.jsonc references), or the legacy default path when the
// binding records none (an unresolved seat without the fallback).
func seatSelectorRel(s resolver.RosterSeat) string {
	if s.Model.Path != "" {
		return s.Model.Path
	}
	return resolver.LegacySelectorDir + "/" + s.ID
}

// selectorFileState is what sits at a seat's model selector path.
type selectorFileState int

const (
	// selectorBlank: nothing to bind — no entry (a dangling symbolic link
	// included), or a readable file that holds no model id.
	selectorBlank selectorFileState = iota
	// selectorHoldsModel: a readable file holding a model id.
	selectorHoldsModel
	// selectorUnreadable: an entry is there but cannot be read as a file — a
	// directory, a named pipe, a link that cannot be resolved, or a file
	// this harness cannot open. It is never folded into selectorBlank: a
	// live review does not treat it as an empty selector, and "write a model
	// id into it" is not the action that clears it.
	selectorUnreadable
)

// selectorReading is readSelectorFile's result.
type selectorReading struct {
	state selectorFileState
	// notRegular: the entry is not a regular file at all. The reference
	// loader's preflight (is_file()) reports such a model file as missing
	// and refuses the dispatch — established. A regular file that merely
	// cannot be read passes that preflight (it only stats the file), so
	// what a live review does with it is not established here.
	notRegular bool
	// err says why an unreadable selector cannot be read.
	err error
}

// readSelectorFile inspects the selector at rel (repo-relative) through the
// same entry-first reader as the roster artifact (readFileEntry): a named
// pipe is never opened, and ONLY a missing entry reads as blank — any other
// stat or read error is reported, never swallowed into "not configured".
func readSelectorFile(root, rel string) selectorReading {
	raw, entry, _, err := readFileEntry(filepath.Join(root, filepath.FromSlash(rel)))
	switch {
	case entry == rosterArtifactAbsent:
		return selectorReading{state: selectorBlank}
	case entry != rosterArtifactFile:
		return selectorReading{state: selectorUnreadable, notRegular: true, err: err}
	case err != nil:
		return selectorReading{state: selectorUnreadable, err: err}
	case len(strings.TrimSpace(string(raw))) == 0:
		return selectorReading{state: selectorBlank}
	}
	return selectorReading{state: selectorHoldsModel}
}

// selectorDefect is one ACTIVE seat whose selector cannot be read as a file.
type selectorDefect struct {
	seat    string
	rel     string
	reading selectorReading
}

// unreadableSelectorStep is the step for ACTIVE seat(s) whose selector is
// there but cannot be read as a file. It claims only what the entry kind
// establishes (selectorReading):
//
//   - an entry that is not a regular file (a directory, a named pipe, a link
//     that cannot be resolved): the reference loader's preflight reports the
//     seat's model file as missing and refuses the dispatch — a cannot-run
//     step, and `update` cannot write over the entry, so the remedy is to
//     remove it by hand and write a model id into its place;
//   - a regular file this harness cannot open: the loader's preflight only
//     stats the file, so this guide can neither call the seat covered nor
//     say a live review refuses — the step says exactly that, and how to
//     make the file readable again.
//
// When both kinds are present the cannot-run step wins (the review is
// refused either way) and names only the entries that refuse it.
func unreadableSelectorStep(defects []selectorDefect) (string, bool) {
	var notRegular, unreadable []selectorDefect
	for _, d := range defects {
		if d.reading.notRegular {
			notRegular = append(notRegular, d)
		} else {
			unreadable = append(unreadable, d)
		}
	}
	const tail = "then restart opencode — `{file:}` model bindings are resolved at config load."
	if len(notRegular) > 0 {
		return fmt.Sprintf("Commit review cannot run: the model selector of ACTIVE seat(s) %s is not a readable file — %s — "+
			"the reference loader reports a model file that is not a regular file as missing and refuses the dispatch; "+
			"remove %s by hand, then write a model id into it (`vh-agent-harness update` cannot write over such an entry); %s",
			strings.Join(selectorDefectSeats(notRegular), ", "), selectorDefectDetail(notRegular),
			selectorFileListOf(selectorDefectPaths(notRegular)), tail), true
	}
	if len(unreadable) > 0 {
		return fmt.Sprintf("This guide cannot say whether commit review can run: the model selector of ACTIVE seat(s) %s is a file "+
			"this harness cannot read — %s — this guide cannot tell whether it holds a model id; restore its readability, or remove "+
			"%s by hand and write a model id into it; %s",
			strings.Join(selectorDefectSeats(unreadable), ", "), selectorDefectDetail(unreadable),
			selectorFileListOf(selectorDefectPaths(unreadable)), tail), true
	}
	return "", false
}

func selectorDefectSeats(defects []selectorDefect) []string {
	seats := make([]string, 0, len(defects))
	for _, d := range defects {
		seats = append(seats, d.seat)
	}
	return seats
}

func selectorDefectPaths(defects []selectorDefect) []string {
	paths := make([]string, 0, len(defects))
	for _, d := range defects {
		paths = append(paths, d.rel)
	}
	return paths
}

// selectorDefectDetail names each unreadable selector with the reader's
// error, folded onto one line (a path recorded by the artifact must not be
// able to split the step).
func selectorDefectDetail(defects []selectorDefect) string {
	parts := make([]string, 0, len(defects))
	for _, d := range defects {
		parts = append(parts, fmt.Sprintf("%s (%s)", selectorFileListOf([]string{d.rel}), rosterOneLine(d.reading.err.Error())))
	}
	return strings.Join(parts, ", ")
}

// compiledRosterModelStep is the compiled-roster path. It runs only on an
// artifact the reader accepted AND whose membership is consistent (see
// reviewerModelStep).
func compiledRosterModelStep(root string, a *resolver.RosterArtifact) (string, bool) {
	var refused []string
	// The selector path checked for each refused seat, in the same order.
	var refusedPaths []string
	// Active seats whose selector is there but cannot be read as a file.
	var defects []selectorDefect
	for _, s := range a.Roster.Seats {
		if !s.Active {
			continue
		}
		rel := seatSelectorRel(s)
		switch s.Model.Binding {
		case resolver.ModelLiteral:
			// Bound to a declared model string: covered.
		case resolver.ModelSelector:
			if r := readSelectorFile(root, rel); r.state != selectorHoldsModel {
				refused = append(refused, s.ID)
				refusedPaths = append(refusedPaths, rel)
				if r.state == selectorUnreadable {
					defects = append(defects, selectorDefect{seat: s.ID, rel: rel, reading: r})
				}
			}
		case resolver.ModelUnresolved:
			// Under the fallback the seat inherits the session model and
			// needs no selector (named below); without it the review is
			// refused until the selector carries a model id.
			if !a.Roster.SessionModelFallback {
				if r := readSelectorFile(root, rel); r.state != selectorHoldsModel {
					refused = append(refused, s.ID)
					refusedPaths = append(refusedPaths, rel)
					if r.state == selectorUnreadable {
						defects = append(defects, selectorDefect{seat: s.ID, rel: rel, reading: r})
					}
				}
			}
		default:
			// An unknown binding kind never reads as covered.
			refused = append(refused, s.ID)
			refusedPaths = append(refusedPaths, rel)
		}
	}
	// A selector that is there but cannot be read is reported as that,
	// before the "write a model id" step it would otherwise hide under.
	if step, ok := unreadableSelectorStep(defects); ok {
		return step, true
	}
	inheriting := a.Roster.SessionModelSeats()
	if len(refused) > 0 {
		step := fmt.Sprintf("Commit review needs reviewer models before it will run under the compiled roster (%s): "+
			"write a model id into the selector file of every named seat — %s — "+
			"(one file per seat; `update` seeds them EMPTY, and the commit-reviewer orchestrator refuses every "+
			"dispatch while an ACTIVE seat bound to a selector has an empty one), or declare a `model` string for "+
			"the seat in %s and run `vh-agent-harness update`; then restart opencode — `{file:}` model bindings "+
			"are resolved at config load.",
			resolver.RosterArtifactRelPath, selectorFileListOf(refusedPaths), resolver.RepoRosterDeclRelPath)
		if len(inheriting) > 0 {
			step += fmt.Sprintf(" Seat(s) %s bind no model in the compiled roster and inherit the session model; "+
				"they need no selector.", strings.Join(inheriting, ", "))
		}
		return step, true
	}
	if len(inheriting) > 0 {
		return fmt.Sprintf("Reviewer seat(s) %s bind no model in the compiled roster and inherit the session model "+
			"(the session-model fallback is selected; the review must disclose that by seat — it is NOT a "+
			"multi-model review); no selector is needed for them. To run them on a specific model instead, write a "+
			"model id into their selector file(s) or declare a `model` string in %s, run `vh-agent-harness update`, "+
			"then restart opencode — a running session keeps the model bindings it loaded at startup.",
			strings.Join(inheriting, ", "), resolver.RepoRosterDeclRelPath), true
	}
	return "", false
}

// legacyRosterModelStep is the two-file path (no compiled roster).
func legacyRosterModelStep(root string) (string, bool) {
	st := loadLegacyRoster(root)
	if !st.loadable() {
		return st.cannotLoadStep(), true
	}
	active, overridden := st.active, st.overridden
	var refused []string
	var defects []selectorDefect
	for _, id := range active {
		rel := resolver.LegacySelectorDir + "/" + id
		if r := readSelectorFile(root, rel); r.state != selectorHoldsModel {
			refused = append(refused, id)
			if r.state == selectorUnreadable {
				defects = append(defects, selectorDefect{seat: id, rel: rel, reading: r})
			}
		}
	}
	// Same precedence as on the compiled path: an unreadable selector is
	// named as that, never as a blank one.
	if step, ok := unreadableSelectorStep(defects); ok {
		return step, true
	}
	if len(refused) == 0 {
		return "", false
	}
	// "X through Y" is truthful only for the whole shipped default range with
	// every seat unconfigured; any other set is listed seat by seat.
	seatFiles := selectorFileList(refused)
	if isShippedDefaultSeats(active) && len(refused) == len(active) {
		seatFiles = fmt.Sprintf("`.local/config/agent-model/%s` through `%s`", refused[0], refused[len(refused)-1])
	}
	step := "Commit review needs reviewer models before it will run: " +
		"write a model id into " + seatFiles + " " +
		"(one file per ACTIVE seat — `update` seeds them EMPTY, and the " +
		"commit-reviewer orchestrator refuses every dispatch while one is empty), then restart " +
		"opencode — `{file:}` model bindings are resolved at config load. The `committer` " +
		"shares the `build` selector, so `.local/config/agent-model/build` picks the model " +
		"that lands the approved commit."
	switch {
	case overridden && isShippedDefaultSeats(active):
		step += " No compiled roster is active here: `commit-reviewer-a` through `commit-reviewer-d` are the " +
			"ACTIVE seats of the legacy two-file roster — " + resolver.ShippedBaseRelPath + " merged with the " +
			"legacy override in " + resolver.LegacyOverrideRelPath + " (which restates the same seats); a " +
			"compiled roster can change that — not a fixed pool."
	case overridden:
		step += " No compiled roster is active here. The ACTIVE seats come from " + resolver.ShippedBaseRelPath +
			" merged with the legacy override in " + resolver.LegacyOverrideRelPath +
			" (nested objects merge key-by-key, the tiers array is replaced wholesale — an override that " +
			"restates only `tiers` is complete and needs no panel section); the unconfigured ones are: " +
			strings.Join(refused, ", ") + "."
	case isShippedDefaultSeats(active):
		step += " No compiled roster is active here: `commit-reviewer-a` through `commit-reviewer-d` are the " +
			"SHIPPED DEFAULT active seats of " + resolver.ShippedBaseRelPath +
			" (a legacy override in " + resolver.LegacyOverrideRelPath + " or a compiled roster can change that), not a fixed pool."
	default:
		step += " The ACTIVE seats come from " + resolver.ShippedBaseRelPath + " (and a legacy override in " +
			resolver.LegacyOverrideRelPath + "); the unconfigured ones are: " + strings.Join(refused, ", ") + "."
	}
	return step, true
}

// selectorFileList renders every seat's legacy default selector path, for a
// seat list that is not a contiguous range.
func selectorFileList(seats []string) string {
	paths := make([]string, 0, len(seats))
	for _, id := range seats {
		paths = append(paths, resolver.LegacySelectorDir+"/"+id)
	}
	return selectorFileListOf(paths)
}

// selectorFileListOf renders repo-relative selector paths, each quoted. A
// path is recorded by the artifact and is folded onto one line first: an
// embedded line break must not be able to split the step (or forge a line of
// the step list).
func selectorFileListOf(paths []string) string {
	files := make([]string, 0, len(paths))
	for _, rel := range paths {
		files = append(files, "`"+rosterOneLine(rel)+"`")
	}
	return strings.Join(files, ", ")
}

// legacyDocState is what sits at one path of the two-file roster.
type legacyDocState int

const (
	// legacyDocMissing: nothing at the path.
	legacyDocMissing legacyDocState = iota
	// legacyDocRead: a regular file that parsed into a JSON object.
	legacyDocRead
	// legacyDocNotAFile: an entry that is not a regular file.
	legacyDocNotAFile
	// legacyDocInvalid: a regular file that cannot be read as a JSON object.
	legacyDocInvalid
)

// legacyRosterState is what the two-file roster of a root holds, derived the
// way the reference loader (tier_cascade.py CascadeConfig.from_file) derives
// it when no compiled roster is active:
//
//   - the shipped base is opened unconditionally (`open(path)`, strict JSON):
//     a file that is there but cannot be read as a JSON object RAISES — the
//     review refuses to dispatch. Only its ABSENCE is tolerated here, as the
//     advisory shipped default a..d (the base is a managed file every
//     install that renders commit review carries);
//   - the legacy override is consulted only when it is a regular file
//     (`Path.is_file()`): a missing entry or a directory is simply not read;
//     a file that is read must be strict JSON too;
//   - the merged document goes through the loader's parser
//     (resolver.LoaderRefusals): an unsupported aggregation, an unknown
//     leaf, a tier with no leaves, fewer than two generalists, more than
//     five active leaves … all raise there, so they are unloadable here.
//
// A loadable state lists the active seats in tier order; an unloadable one
// names the file and the reason instead of any seat — a fallback to the
// other file or to the shipped seats would describe a roster no live review
// dispatches.
type legacyRosterState struct {
	active     []string
	overridden bool
	// invalid is the repo-relative file the loader raises on; reason says
	// why. Both are empty for a loadable roster.
	invalid string
	reason  string
	// fault is what is wrong at invalid (rosterArtifactFault). For the
	// shipped base it selects the remedy, because what the harness can do
	// about the path depends on what sits there.
	fault rosterArtifactFault
}

func (s legacyRosterState) loadable() bool {
	return s.invalid == ""
}

// unloadable returns the state of a two-file roster the loader raises on.
func (s legacyRosterState) unloadable(file, reason string, fault rosterArtifactFault) legacyRosterState {
	s.invalid, s.reason, s.fault = file, reason, fault
	s.active = nil
	return s
}

// cannotLoadStep is the step for an unloadable two-file roster: a live review
// refuses to dispatch, so no seat is covered and no fallback applies. It
// names the file and the action that fixes it.
func (s legacyRosterState) cannotLoadStep() string {
	return fmt.Sprintf("Commit review cannot run: the legacy roster cannot be loaded — %s (%s) — the review consumers "+
		"refuse to dispatch on it; %s; then restart opencode — `{file:}` model bindings are resolved at config load.",
		s.invalid, s.reason, s.remedy())
}

// remedy names what makes the file loadable again, by what is wrong at the
// path:
//
//   - the legacy override is operator-owned: the harness never writes it;
//   - the shipped base is a managed file the render does NOT regenerate (it
//     is absent from regeneratedPlatformPaths), so `update` never rewrites
//     it: a base whose bytes differ from the platform's, one it cannot read,
//     and one that has been removed are all PRESERVED states there — update
//     reports them and writes nothing (a directory it fails on, leaving it
//     in place). `vh-agent-harness accept-platform <base>` is the command
//     that re-baselines the path (README.agent.md, golden rule 2); it writes
//     only where a preserved state sits, so a directory must be removed and
//     an unreadable file made readable (or removed) first. (Real-binary
//     checks: on a directory `accept-platform` reports `not currently
//     preserved` and exits 1 — after a removal it resolves the
//     consumer-delete and exits 0; on an unreadable file it fails on the
//     write; once readability is restored on the intact shipped bytes it
//     reports `already converged` and exits 1 with nothing to accept.)
func (s legacyRosterState) remedy() string {
	if s.invalid == resolver.LegacyOverrideRelPath {
		return "fix the file or remove it — the harness never writes it"
	}
	switch s.fault {
	case rosterFaultNotRegular:
		return fmt.Sprintf("`vh-agent-harness update` cannot write over it — remove %s by hand, then run "+
			"`vh-agent-harness accept-platform %s` to restore the shipped base", s.invalid, s.invalid)
	case rosterFaultUnreadable:
		return fmt.Sprintf("`vh-agent-harness update` does not rewrite a file it cannot read — restore its readability, "+
			"or remove %s by hand, then run `vh-agent-harness accept-platform %s` (which has nothing to accept "+
			"once the restored file already is the shipped base)", s.invalid, s.invalid)
	}
	return fmt.Sprintf("`vh-agent-harness update` does not rewrite it (a managed file whose bytes differ from the "+
		"platform's is preserved) — run `vh-agent-harness accept-platform %s` to restore the shipped base", s.invalid)
}

// shippedDefaultSeats is the advisory active set of an install that carries
// neither two-file roster input.
var shippedDefaultSeats = []string{"commit-reviewer-a", "commit-reviewer-b", "commit-reviewer-c", "commit-reviewer-d"}

// loadLegacyRoster derives the two-file roster of root (see legacyRosterState).
func loadLegacyRoster(root string) legacyRosterState {
	const baseRel, overrideRel = resolver.ShippedBaseRelPath, resolver.LegacyOverrideRelPath
	base := readLegacyRosterDoc(root, baseRel)
	override := readLegacyRosterDoc(root, overrideRel)

	var st legacyRosterState
	if override.state == legacyDocRead || override.state == legacyDocInvalid {
		// The loader opens the override before it raises on it.
		st.overridden = true
	}
	if override.state == legacyDocInvalid {
		return st.unloadable(overrideRel, override.err.Error(), override.fault)
	}
	switch base.state {
	case legacyDocInvalid:
		return st.unloadable(baseRel, base.err.Error(), base.fault)
	case legacyDocNotAFile:
		// `open(path)` on a directory raises IsADirectoryError.
		return st.unloadable(baseRel, "it is not a regular file ("+fileKind(base.info)+")", rosterFaultNotRegular)
	}
	merged := base.doc
	switch {
	case merged == nil:
		merged = override.doc
	case override.doc != nil:
		merged = mergeAdditive(base.doc, override.doc)
	}
	if merged == nil {
		st.active = slices.Clone(shippedDefaultSeats)
		return st
	}
	if refusals := resolver.LoaderRefusals(merged); len(refusals) > 0 {
		file := baseRel
		if override.doc != nil {
			// The merged document is refused: name the override unless the
			// base alone already carries the refusal.
			file = overrideRel
			if base.doc != nil && len(resolver.LoaderRefusals(base.doc)) > 0 {
				file = baseRel
			}
		}
		return st.unloadable(file, "the reference loader refuses the merged roster: "+refusals[0], rosterFaultContent)
	}
	st.active = activeTierLeaves(merged)
	return st
}

// legacyDoc is one two-file roster input as the loader would find it.
type legacyDoc struct {
	doc   map[string]any
	state legacyDocState
	// err says why a regular file is invalid.
	err error
	// fault is what is wrong when the state is legacyDocInvalid:
	// rosterFaultUnreadable when the file cannot be read at all, the zero
	// value (rosterFaultContent) when it reads but is not a JSON object.
	fault rosterArtifactFault
	// info is the entry at the path, when one is there.
	info os.FileInfo
}

// readLegacyRosterDoc reads one two-file roster input the way the loader
// does: only a regular file counts (following symbolic links, as is_file()
// does), and its content must be strict JSON holding an object (json.load —
// comments and trailing commas are refused, exactly as a live review refuses
// them). The loader opens the file as text and decodes it as UTF-8, so an
// invalid UTF-8 byte sequence raises there; Go's encoding/json would
// substitute U+FFFD and accept it, so the file is refused here explicitly.
func readLegacyRosterDoc(root, rel string) legacyDoc {
	p := filepath.Join(root, filepath.FromSlash(rel))
	info, err := os.Stat(p)
	switch {
	case err == nil:
	case errors.Is(err, fs.ErrNotExist):
		return legacyDoc{state: legacyDocMissing}
	default:
		return legacyDoc{state: legacyDocInvalid, fault: rosterFaultUnreadable, err: fmt.Errorf("it cannot be read (%v)", err)}
	}
	if !info.Mode().IsRegular() {
		return legacyDoc{state: legacyDocNotAFile, info: info}
	}
	raw, err := os.ReadFile(p)
	if err != nil {
		return legacyDoc{state: legacyDocInvalid, fault: rosterFaultUnreadable, info: info, err: fmt.Errorf("it cannot be read (%v)", err)}
	}
	if !utf8.Valid(raw) {
		return legacyDoc{state: legacyDocInvalid, info: info, err: errors.New("it is not valid JSON: it holds a byte sequence that is not UTF-8")}
	}
	var value any
	if err := json.Unmarshal(raw, &value); err != nil {
		return legacyDoc{state: legacyDocInvalid, info: info, err: fmt.Errorf("it is not valid JSON: %v", err)}
	}
	doc, ok := value.(map[string]any)
	if !ok {
		return legacyDoc{state: legacyDocInvalid, info: info, err: errors.New("it does not hold a JSON object")}
	}
	return legacyDoc{doc: doc, state: legacyDocRead, info: info}
}

// activeTierLeaves lists the leaves of every active tier of a legacy roster
// document, in tier order.
func activeTierLeaves(doc map[string]any) []string {
	var active []string
	tiers, ok := doc["tiers"].([]any)
	if !ok {
		return nil
	}
	for _, t := range tiers {
		tier, ok := t.(map[string]any)
		if !ok {
			continue
		}
		if disabled, ok := tier["disabled"].(bool); ok && disabled {
			continue
		}
		leaves, ok := tier["leaves"].([]any)
		if !ok || len(leaves) == 0 {
			continue
		}
		for _, l := range leaves {
			if leaf, ok := l.(string); ok && leaf != "" {
				active = append(active, leaf)
			}
		}
	}
	return active
}

// mergeAdditive is the Go twin of the loader's _deep_merge: nested objects
// merge recursively with the override winning; every other value (lists and
// scalars included) is replaced wholesale. Neither input is mutated.
func mergeAdditive(base, override map[string]any) map[string]any {
	out := make(map[string]any, len(base)+len(override))
	for k, v := range base {
		out[k] = v
	}
	for k, v := range override {
		if bv, ok := out[k].(map[string]any); ok {
			if ov, ok := v.(map[string]any); ok {
				out[k] = mergeAdditive(bv, ov)
				continue
			}
		}
		out[k] = v
	}
	return out
}

func isShippedDefaultSeats(seats []string) bool {
	return strings.Join(seats, ",") == "commit-reviewer-a,commit-reviewer-b,commit-reviewer-c,commit-reviewer-d"
}
