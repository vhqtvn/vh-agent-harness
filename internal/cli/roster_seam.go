package cli

// Reviewer-roster seam wiring (Handoff H1b, consumers H2).
//
// This file is the ONLY place the pure roster compiler
// (internal/resolver.CompileRoster) meets the repository: it reads the inputs
// (the staged shipped base, the optional user-level and repo-level
// declaration files, the legacy selectors), runs the compiler, and overwrites
// the staged placeholder with the compiled artifact. It runs inside the
// standard staging render, so `update`, `update --dry-run`, `install` and
// `doctor` all compile the same roster from the same inputs. Nothing here
// writes an operator-owned file.
//
// Both review consumers — the orchestrator prompt
// (.opencode/agents/commit-reviewer.md) and the reference loader
// (.opencode/sys-scripts/tier_cascade.py) — read ONLY the compiled artifact
// when it says `roster.compiled: true`, and the legacy two-file merge
// otherwise. A compiled artifact that outlives its capability would therefore
// keep a deselected roster live; staleCompiledRoster detects it so the render
// restores the uncompiled placeholder.
//
// The seam also derives the body-only leaf prompt every declared seat
// references (stageLeafPrompt): a config-block agent must not point at the
// shipped leaf prompt file itself, because OpenCode substitutes a {file:}
// prompt reference with the RAW file — frontmatter included — while a
// markdown-loaded agent receives the body alone.

import (
	"bytes"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"syscall"
	"unicode"
	"unicode/utf8"

	"gopkg.in/yaml.v3"

	"github.com/vhqtvn/vh-agent-harness/internal/managedfile"
	"github.com/vhqtvn/vh-agent-harness/internal/originhash"
	"github.com/vhqtvn/vh-agent-harness/internal/ownership"
	"github.com/vhqtvn/vh-agent-harness/internal/resolver"
	"github.com/vhqtvn/vh-agent-harness/internal/schema"
	"github.com/vhqtvn/vh-agent-harness/internal/substrate"
)

// printRosterPreview prints the compiled-roster preview that seamApply stored
// through SeamApplyOptions.RosterPreview: the effective roster and the
// contribution source of every value. An empty preview means the compiler was
// bypassed, and nothing is printed.
func printRosterPreview(out io.Writer, preview string) {
	if preview == "" {
		return
	}
	fmt.Fprintf(out, "\n%s", preview)
}

// inlineEvidence fits resolver.RosterRuntimeEvidence — a sentence, capital and
// full stop, for the artifact note — into a parenthetical: a lower-case clause
// with no stop, so the enclosing sentence keeps its own punctuation.
func inlineEvidence(sentence string) string {
	r := []rune(strings.TrimSuffix(sentence, "."))
	if len(r) == 0 {
		return ""
	}
	r[0] = unicode.ToLower(r[0])
	return string(r)
}

// readReviewRosterModeWithBootstrap resolves the per-repo activation mode
// (review_roster.mode in vh-harness-profile.yml). A present live profile wins;
// while it is absent the bootstrap bytes are projected; otherwise the key is
// unset, which an adopting profile treats as `inherit`. A profile with no
// review_roster block reports "mode unset" and no error.
//
// Every OTHER failure to establish the mode is a hard error naming the
// profile: a profile that exists but cannot be read, a document that cannot
// be parsed, or a review_roster.mode outside the enum. The compiler must never
// be bypassed — nor a roster compiled — on a mode nobody could read: a
// misspelt `mode` used to degrade the whole selection to baseline and skip
// the roster silently. Other profile problems stay with the documented
// malformed-profile convention of the capability reader (selection degrades
// to baseline, doctor reports the schema error); only the roster's own key is
// claimed here.
//
// The first two failures are whole-profile failures — no reader of the
// profile could proceed — so they carry the neutral `harness profile:`
// prefix. Only the roster's OWN key errors (an invalid review_roster block or
// mode) carry the `review roster:` prefix.
//
// The profile is read through readLiveProfile — inspected before anything
// opens it — and an entry at its path that is not a regular file returns the
// typed refusal (*nonRegularProfileError, under the same neutral
// `harness profile:` prefix: a whole-profile failure), never a block. On the
// apply paths the seam's own first read of the profile (prepareSeamStaging)
// gives that refusal before this reader is reached; this branch is what
// surfaces it on a path that reads the mode without the seam.
func readReviewRosterModeWithBootstrap(target string, bootstrap []byte) (resolver.RosterMode, bool, error) {
	raw, source := bootstrap, "the bootstrap install recipe (no live profile at "+harnessProfileName+")"
	live := readLiveProfile(target)
	switch {
	case live.state == liveEntryRegular:
		raw, source = live.bytes, harnessProfileName
	case live.state == liveEntryAbsent:
		if len(bootstrap) == 0 {
			return "", false, nil
		}
	case live.state == liveEntryNotRegular:
		return "", false, profileRefusal(live)
	default:
		return "", false, fmt.Errorf("harness profile: %s exists but cannot be read: %w", harnessProfileName, live.err)
	}
	// The review_roster block is checked by the SAME schema doctor runs, so
	// `update` and doctor can never disagree on what the block admits (one
	// enum, one message per defect: a missing or non-string mode, an unknown
	// key, a value outside the enum). Only the roster's OWN errors are
	// claimed here; every other field keeps the malformed-profile convention.
	var rosterErrs []schema.FieldError
	for _, e := range (schema.HarnessProfile{}).Validate(raw) {
		if strings.HasPrefix(e.Field, "review_roster") {
			rosterErrs = append(rosterErrs, e)
		}
	}
	if len(rosterErrs) > 0 {
		return "", false, fmt.Errorf("review roster: the harness profile %s is invalid: %s — fix the value or remove the review_roster block", source, fieldErrs(rosterErrs))
	}
	var d struct {
		ReviewRoster *struct {
			Mode string `yaml:"mode"`
		} `yaml:"review_roster"`
	}
	if err := yaml.Unmarshal(raw, &d); err != nil {
		return "", false, fmt.Errorf("harness profile: %s cannot be parsed: %w", source, err)
	}
	if d.ReviewRoster == nil {
		return "", false, nil
	}
	mode, err := resolver.ParseRosterMode(d.ReviewRoster.Mode)
	if err != nil {
		return "", false, fmt.Errorf("review roster: the harness profile %s is invalid: %w — fix the value or remove the review_roster block", source, err)
	}
	return mode, true, nil
}

// profileDefectsOutsideRoster returns the effective profile's schema errors
// that are NOT about review_roster, with the profile's source. It re-reads
// the same bytes readReviewRosterModeWithBootstrap resolved (a present live
// profile wins; otherwise the bootstrap recipe) so the two never describe
// different documents. An unreadable document yields no defects: that
// failure is already reported by the mode reader. The profile is read through
// readLiveProfile, so an entry that is not a regular file never blocks here
// either: it yields no defects (the mode reader reports the refusal).
func profileDefectsOutsideRoster(target string, bootstrap []byte) (string, []schema.FieldError) {
	raw, source := bootstrap, "the bootstrap install recipe (no live profile at "+harnessProfileName+")"
	live := readLiveProfile(target)
	switch {
	case live.state == liveEntryRegular:
		raw, source = live.bytes, harnessProfileName
	case live.state == liveEntryAbsent:
		if len(bootstrap) == 0 {
			return source, nil
		}
	default:
		return source, nil
	}
	var defects []schema.FieldError
	for _, e := range (schema.HarnessProfile{}).Validate(raw) {
		if !strings.HasPrefix(e.Field, "review_roster") {
			defects = append(defects, e)
		}
	}
	return source, defects
}

// staleCompiledRoster reports whether the LIVE tree still carries a COMPILED
// effective roster while the roster compiler is not part of this render.
// Such an artifact is stale: both review consumers read it whenever it says
// `roster.compiled: true`, so a live review would keep dispatching the seats
// of a roster the operator has deselected. Only a file that PROVABLY says so
// counts — an absent, uncompiled, or unparseable file is left exactly as the
// capability machinery treats it today (inactive residue, never written).
//
// The flag is read by the exact key `compiled`, the way both review consumers
// read it (resolver.RosterDocCompiled). A typed struct decode would read a
// key that differs only by case as the same field and let the last one win,
// so `{"compiled": true, "Compiled": false}` would hide a stale compiled
// roster from this check.
//
// The path is read through readRosterArtifactEntry, so a non-regular entry (a
// directory, a named pipe) is never opened: for such an entry the flag reads
// false — it is not provably compiled — exactly as an unreadable file's does.
func staleCompiledRoster(target string) bool {
	raw, _, _, err := readRosterArtifactEntry(target)
	if err != nil {
		return false
	}
	return resolver.RosterDocCompiled(raw)
}

// rosterArtifactEntry is what sits at the roster artifact path.
type rosterArtifactEntry int

const (
	// rosterArtifactAbsent: nothing is there to read — no entry, or a
	// symbolic link whose target is missing (the reference loader's
	// Path.is_file() is false there too, so it takes the legacy path).
	rosterArtifactAbsent rosterArtifactEntry = iota
	// rosterArtifactFile: a regular file, directly or through a symbolic
	// link (is_file() follows the link; so does this reader).
	rosterArtifactFile
	// rosterArtifactNotRegular: an entry the review consumers skip — a
	// directory, a named pipe, a socket, a device, a symbolic link to one
	// of those, or a symbolic link that cannot be resolved. It is never
	// opened.
	rosterArtifactNotRegular
)

// loaderSkipsStatError reports whether a stat failure is one the reference
// loader's Path.is_file() treats as "not a file" instead of raising: pathlib
// ignores ENOENT, ENOTDIR, EBADF and ELOOP (_IGNORED_ERRNOS). A live review
// therefore SKIPS a path that fails this way (it dispatches the legacy
// two-file roster) rather than refusing. ENOENT is absence; the others are an
// entry the consumers skip, and must be reported with their error — never
// folded into absence.
func loaderSkipsStatError(err error) bool {
	return errors.Is(err, syscall.ELOOP) || errors.Is(err, syscall.ENOTDIR)
}

// readRosterArtifactEntry reads the live artifact without ever OPENING a
// non-regular entry. The entry is inspected first (os.Lstat; a symbolic link
// is then resolved with os.Stat, the way the loader's is_file() follows it):
// opening a named pipe blocks until a writer appears, and a directory at the
// path must be reported as that, never read. Every reader of the artifact
// path in this package — doctor's three checks, guide, the stale predicate —
// goes through here, so none of them can block or misclassify such an entry.
//
//   - rosterArtifactAbsent: raw, info and err are nil. ONLY a missing entry
//     and a dangling symbolic link (ENOENT) are absence; every other stat or
//     read error is reported, because `update` does not converge on it (the
//     managed write follows the link and fails);
//   - rosterArtifactNotRegular: info describes the entry (for fileKind; for
//     an unresolvable link, the link itself) and err carries the cause — a
//     *fs.PathError in os.ReadFile's own wording ("read <path>: is a
//     directory") or the stat error that could not resolve the link;
//   - rosterArtifactFile: raw and err are os.ReadFile's (err is set when the
//     file exists but cannot be read, or its link cannot be resolved for a
//     reason the loader raises on too).
func readRosterArtifactEntry(target string) (raw []byte, entry rosterArtifactEntry, info os.FileInfo, err error) {
	return readFileEntry(rosterArtifactPath(target))
}

// readFileEntry is readRosterArtifactEntry's reader for one path. The legacy
// model selector files are read through it as well, for the same reason: a
// named pipe at a selector path must not be opened, and a selector that is
// there but cannot be read is not the same thing as a blank one.
func readFileEntry(p string) (raw []byte, entry rosterArtifactEntry, info os.FileInfo, err error) {
	info, lerr := os.Lstat(p)
	switch {
	case lerr == nil:
	case errors.Is(lerr, fs.ErrNotExist):
		return nil, rosterArtifactAbsent, nil, nil
	default:
		// The entry itself cannot be inspected (a permission on a parent
		// directory): report it as the read failure it is.
		return nil, rosterArtifactFile, nil, lerr
	}
	if info.Mode()&os.ModeSymlink != 0 {
		resolved, serr := os.Stat(p)
		switch {
		case serr == nil:
			info = resolved
		case errors.Is(serr, fs.ErrNotExist):
			// A dangling link: nothing to read, here and for the loader
			// alike (is_file() is false on ENOENT).
			return nil, rosterArtifactAbsent, nil, nil
		case loaderSkipsStatError(serr):
			// A link that cannot be resolved (a loop). The loader skips the
			// path (is_file() is false on ELOOP) and dispatches the legacy
			// roster — the same class as a directory sitting there. It is
			// NOT absence: the managed write follows the link and fails, so
			// `update` would not converge. Keep the link's own info so the
			// entry can be named, and the error so it can be reported.
			return nil, rosterArtifactNotRegular, info, serr
		default:
			// Any other resolution failure is a read failure (the loader
			// raises on it and the review refuses): report it as that.
			return nil, rosterArtifactFile, nil, serr
		}
	}
	if !info.Mode().IsRegular() {
		return nil, rosterArtifactNotRegular, info, &fs.PathError{Op: "read", Path: p, Err: errors.New("is " + fileKind(info))}
	}
	raw, err = os.ReadFile(p)
	return raw, rosterArtifactFile, nil, err
}

// rosterUpdateDisposition is what the next `vh-agent-harness update` does to
// the roster artifact path. It is the ONE authority behind any "run
// `vh-agent-harness update`" a diagnostic prescribes for that path: the
// advice must describe what the render will really do there, never what the
// artifact's content alone would suggest.
type rosterUpdateDisposition int

const (
	// rosterUpdateRenders: the compiler is selected, so the artifact path is
	// part of the render and a regular, readable file there is overwritten —
	// with the fresh compile, or with the placeholder under mode `disabled`.
	// A non-regular entry is never written over (the apply's destination
	// preflight refuses the whole run before any write); nor is a regular
	// file update cannot open (the live write fails and update reports the
	// run incomplete).
	rosterUpdateRenders rosterUpdateDisposition = iota
	// rosterUpdateResets: the compiler is not selected and a well-formed
	// compiled artifact is at the path; update resets it to the uncompiled
	// placeholder (staleCompiledRoster).
	rosterUpdateResets
	// rosterUpdateSkips: the compiler is not selected and nothing at the path
	// PROVABLY says roster.compiled: true — an unparseable document, an
	// unreadable file, a non-regular entry, an uncompiled placeholder. The
	// path is inactive residue: update never writes it, so only the operator
	// can clear it.
	rosterUpdateSkips
)

// rosterUpdateDispositionOf is the disposition for a selection the caller
// already established.
func rosterUpdateDispositionOf(target string, selected bool) rosterUpdateDisposition {
	if selected {
		return rosterUpdateRenders
	}
	if staleCompiledRoster(target) {
		return rosterUpdateResets
	}
	return rosterUpdateSkips
}

// rosterUpdateDispositionFor derives the disposition from the live profile
// the way a recurring render does (resolveCapabilityAnswers with no bootstrap
// recipe — what `update` resolves). A selection update cannot resolve writes
// nothing at all, so that state is a skip too.
func rosterUpdateDispositionFor(target string) rosterUpdateDisposition {
	_, _, _, selected, err := resolveCapabilityAnswers(target, nil)
	if err != nil {
		return rosterUpdateSkips
	}
	return rosterUpdateDispositionOf(target, selected.Has(resolver.CapabilityReviewRoster))
}

// rosterUpdateDispositionOfRender is the disposition for what doctor's own
// re-render established: a compile means the path is rendered; a render that
// succeeded without one means the compiler is not selected; a render that
// failed says nothing about the path, so the live profile decides.
func rosterUpdateDispositionOfRender(target string, rs *managedDriftRoster) rosterUpdateDisposition {
	switch {
	case rs != nil && rs.roster != nil:
		return rosterUpdateRenders
	case rs != nil && rs.err == nil:
		return rosterUpdateDispositionOf(target, false)
	}
	return rosterUpdateDispositionFor(target)
}

// rosterRenderError marks a staging-render failure that belongs to the review
// roster (a roster input, or the profile where the roster reads its mode).
// doctor's review-roster section reports such a failure as the roster's own
// and never claims an unrelated render failure; it adds no text, the wrapped
// error is the message.
type rosterRenderError struct{ err error }

func (e *rosterRenderError) Error() string { return e.err.Error() }
func (e *rosterRenderError) Unwrap() error { return e.err }

// asRosterRenderError reports whether err is a roster render failure.
func asRosterRenderError(err error) bool {
	var re *rosterRenderError
	return errors.As(err, &re)
}

// rosterCompile is the outcome of one compile: the effective roster, its
// serialized artifact (already written into staging), and whether the legacy
// roster override is present in the repo.
type rosterCompile struct {
	roster         *resolver.CompiledRoster
	artifact       []byte
	legacyOverride bool
}

// compileSeamRoster runs the roster compiler for one staging render.
//
// The compiler is ACTIVE only when capability core/review-roster is selected.
// When it is not, this returns (nil, nil) before touching any input: the
// staged placeholder is excluded from the render by the capability machinery,
// so the whole pipeline is byte-identical to a build without the roster. The
// one exception is a STALE compiled artifact on disk, which
// renderSeamStagingWithRoster resets to the placeholder before this runs.
//
// Every input error is hard (the render fails with an actionable message):
// an unreadable or invalid declaration file — or a review_roster.mode that
// cannot be read from the profile — must never degrade into a silently-shipped
// roster.
func compileSeamRoster(staging, target string, capSelected *resolver.CapabilitySet, capCatalog *resolver.Catalog, bootstrap []byte) (*rosterCompile, error) {
	selected := capSelected != nil && capSelected.Has(resolver.CapabilityReviewRoster)
	mode, modeSet, err := readReviewRosterModeWithBootstrap(target, bootstrap)
	if err != nil {
		return nil, err
	}
	active, err := resolver.ResolveRosterActivation(selected, modeSet, mode)
	if err != nil {
		// A profile that is invalid OUTSIDE review_roster degrades the WHOLE
		// capability selection to baseline (profile.go: readProfileSelection
		// never trusts a malformed profile), so the capability reads as not
		// selected even while the profile lists it. The activation error would
		// then tell the operator to add a capability that is already there;
		// the real defect is the schema error, so report that instead.
		if source, defects := profileDefectsOutsideRoster(target, bootstrap); len(defects) > 0 {
			return nil, fmt.Errorf("harness profile: %s is invalid outside review_roster: %s — an invalid profile degrades the whole capability selection to baseline, so core/review-roster reads as not selected and the review roster compiler cannot run; fix the profile", source, fieldErrs(defects))
		}
		return nil, err
	}
	if !active {
		return nil, nil
	}
	if mode == "" {
		mode = resolver.RosterModeInherit
	}

	baseRaw, err := os.ReadFile(filepath.Join(staging, filepath.FromSlash(resolver.ShippedBaseRelPath)))
	if err != nil {
		return nil, fmt.Errorf("review roster: read the staged shipped base %s: %w", resolver.ShippedBaseRelPath, err)
	}
	base, err := resolver.ParseBaseRoster(baseRaw)
	if err != nil {
		return nil, fmt.Errorf("review roster: shipped base %s: %w", resolver.ShippedBaseRelPath, err)
	}

	in := resolver.RosterInput{
		Base:                 base,
		Mode:                 mode,
		SessionModelFallback: capSelected.Has(resolver.CapabilityReviewSessionModelFallback),
		IsKnownAgent: func(id string) bool {
			return capCatalog != nil && capCatalog.HasAgent(id)
		},
		RepoSource: resolver.RepoRosterDeclRelPath,
	}

	// The user-level source is recorded under both modes (it names the file
	// the layer WOULD come from); only inherit reads it.
	userPath, err := resolver.UserRosterPath()
	if err == nil {
		in.UserSource = resolver.UserRosterDisplayPath(userPath)
	} else if mode == resolver.RosterModeInherit {
		return nil, err
	}
	if mode == resolver.RosterModeInherit {
		raw, err := os.ReadFile(userPath)
		switch {
		case err == nil:
			layer, err := resolver.ParseRosterDeclarations(resolver.SourceUser, in.UserSource, raw)
			if err != nil {
				return nil, fmt.Errorf("review roster: user-level declarations %s: %w", in.UserSource, err)
			}
			in.User = layer
		case os.IsNotExist(err):
			// No user-level layer: the layer is simply absent.
		default:
			return nil, fmt.Errorf("review roster: read user-level declarations %s: %w", in.UserSource, err)
		}
	}

	repoRaw, err := os.ReadFile(resolver.RepoRosterPath(target))
	switch {
	case err == nil:
		layer, err := resolver.ParseRosterDeclarations(resolver.SourceRepo, in.RepoSource, repoRaw)
		if err != nil {
			return nil, fmt.Errorf("review roster: repo-level declarations %s: %w", in.RepoSource, err)
		}
		in.Repo = layer
	case os.IsNotExist(err):
		// No repo-level layer: the layer is simply absent.
	default:
		return nil, fmt.Errorf("review roster: read repo-level declarations %s: %w", in.RepoSource, err)
	}

	// Legacy selectors: exactly one read per seat the compiler can bind
	// (every base seat plus every declared reviewer), in a deterministic
	// order. An unreadable selector is a HARD error that names the path —
	// only a missing file or blank content is "unset" (Decision 7.4); a
	// directory or a permission-denied file at the selector path must never
	// silently rebind the seat to a declaration or the session fallback.
	in.LegacySelectorNonEmpty = map[string]bool{}
	for _, id := range resolver.LegacySelectorIDs(base, in.User, in.Repo) {
		nonEmpty, err := resolver.LegacySelectorNonEmpty(target, id)
		if err != nil {
			return nil, err
		}
		in.LegacySelectorNonEmpty[id] = nonEmpty
	}

	roster, err := resolver.CompileRoster(in)
	if err != nil {
		return nil, err
	}
	artifact, err := roster.MarshalArtifact()
	if err != nil {
		return nil, fmt.Errorf("review roster: marshal the effective roster: %w", err)
	}
	artifactPath := filepath.Join(staging, filepath.FromSlash(resolver.RosterArtifactRelPath))
	if err := os.MkdirAll(filepath.Dir(artifactPath), 0o755); err != nil {
		return nil, fmt.Errorf("review roster: ensure the artifact directory: %w", err)
	}
	if err := os.WriteFile(artifactPath, artifact, 0o644); err != nil {
		return nil, fmt.Errorf("review roster: write the staged artifact %s: %w", resolver.RosterArtifactRelPath, err)
	}

	rc := &rosterCompile{roster: roster, artifact: artifact}
	if _, statErr := os.Stat(filepath.Join(target, filepath.FromSlash(resolver.LegacyOverrideRelPath))); statErr == nil {
		rc.legacyOverride = true
	}
	return rc, nil
}

// declaredSeats is the number of declared (project-named) seats in the
// compiled roster, active or not — exactly the seats applyRosterToConfig
// registers as config-block agents, and therefore exactly the seats whose
// prompt reference must resolve. rc == nil (the compiler bypassed) is zero.
func (rc *rosterCompile) declaredSeats() int {
	if rc == nil || rc.roster == nil {
		return 0
	}
	n := 0
	for _, seat := range rc.roster.Seats {
		if seat.Declared {
			n++
		}
	}
	return n
}

// stagesLeafPrompt reports whether this render writes the generated
// body-only leaf prompt (resolver.LeafPromptRelPath): exactly when the
// compiled roster registers a declared seat (stageLeafPrompt). The render
// registers the path in its ownership map on this decision alone
// (seamOwnershipDefaults) — before the copy exists anywhere to look at.
func (rc *rosterCompile) stagesLeafPrompt() bool {
	return rc.declaredSeats() > 0
}

// leafPromptClassifier resolves the project's raise-only overrides against
// the ownership map of THIS render (defaults, handed in by the render from
// seamOwnershipDefaults) and returns the read view — the same resolution,
// from the same map, that the apply step's classifier is built from
// (seamClassifierWithOverlays). The source selection of the body-only leaf
// prompt runs inside the render, before the apply classifier exists, so it
// asks for the classifier here rather than assembling a map of its own: the
// two can never disagree about whether an override names a known path, and
// an override the apply would reject is rejected here first, by name. The
// error is wrapped so doctor's review-roster section can report it as the
// roster's (rosterRenderError), which it is: no declared seat is registered
// under it.
func leafPromptClassifier(target string, defaults ownership.ModuleDefaults) (*substrate.Classifier, error) {
	const rel = resolver.LeafPromptSourceRelPath
	overrides, oerr := readOwnershipOverrides(target)
	if oerr != nil {
		return nil, fmt.Errorf("review roster: the ownership class of the leaf prompt %s: %w", rel, oerr)
	}
	cls, cerr := seamClassifierWithOverlays(defaults, overrides)
	if cerr != nil {
		return nil, fmt.Errorf("review roster: the ownership overrides in %s do not resolve against the ownership map of this render, so the class of the leaf prompt %s is not known and no declared seat is registered: %w", filepath.ToSlash(ownershipOverridesFile("")), rel, cerr)
	}
	return cls, nil
}

// stageLeafPrompt derives the body-only leaf prompt every declared seat
// references (resolver.LeafPromptRelPath) and writes it into staging.
//
// It runs AFTER the overlay merge pass and BEFORE the declared agent blocks
// are registered and validated, so the reference they carry always has its
// target in staging. The strip is exactly the leading frontmatter block
// (resolver.LeafPromptBody); the body is written byte for byte, so a declared
// seat and a shipped seat receive the same prompt body.
//
// The body is derived from the leaf prompt that will be LIVE after this
// update — the single source of truth, exactly the file the shipped seats
// load — and that is not always the rendered copy in staging. The ownership
// layer may PRESERVE the live `.opencode/agents/commit-reviewer-a.md` (the
// adopter's own edit, carried across updates); the shipped seats then run on
// that file, so a copy derived from the rendered leaf would give the declared
// seats a different prompt. liveLeafPromptSource decides which of the two it
// is by asking the apply plan's own question for that path — its ownership
// class, the origin the harness recorded, and the live bytes, through
// managedfile.ClassifyPreserved, the one decision update and doctor share:
// overwritten from staging, or seeded → the rendered copy; preserved → the
// live file. The decision lives INSIDE the render, so `update`,
// `update --dry-run`, doctor's re-render, `accept-platform` and `diff` all
// derive from the same source. While the plan preserves the live file, the
// body is re-derived from it on every update, so a later consumer edit of the
// leaf prompt flows into the declared seats as well.
//
// A roster with no declared seat stages NOTHING here: the file is absent for
// a never-opted-in install and for a compiled shipped roster alike, which
// keeps the zero-config render byte-identical. A copy the harness generated
// for an earlier declared seat is NOT staged over and never removed: it is
// retained as it is (see "Retained copy" below, after
// foreignLeafPromptMessage).
//
// Fail-closed: a source that cannot be read, that carries no body below its
// frontmatter, or that is MALFORMED for this purpose, aborts the render — a
// declared seat must never be registered against a prompt that is missing or
// empty, and never against the RAW file by mistake. A live file the plan
// preserves but that cannot be used — unreadable, malformed, or deleted after
// the harness rendered it (a deletion the plan preserves as well) — is never
// silently replaced by the rendered copy: the refusal names the file and the
// way out (leafPromptStartOver).
//
// Malformed means one of two things, both detected structurally rather than
// by looking at the body's bytes alone (a body may legitimately open with a
// `---` line of its own, so "starts with a fence" is not by itself proof of
// a bad strip):
//
//   - the source does not open with a CLOSED frontmatter block at byte zero
//     — a UTF-8 byte-order mark ahead of the fence, no frontmatter at all, or
//     a block that is never closed. The strip returns such a file whole
//     (stripped false); writing that as the "body-only" copy would hand every
//     declared seat the raw file, which is the very defect the copy exists to
//     prevent;
//   - the body itself opens with a frontmatter fence. The strip is exact
//     there (stripped true), but on the wire such a body cannot be told from
//     an unstripped file, so it is refused as well. "Opens with" is judged
//     on the body as OpenCode DELIVERS it — leading and trailing whitespace
//     trimmed, JavaScript's `trim()` set (resolver.
//     ConfigFileRefContentAsDelivered) — never on the body's first byte:
//     blank lines, spaces, tabs or a byte-order mark ahead of the fence do
//     not get a body past the guard. The copy that is written is still the
//     body byte for byte.
//
// Neither is reachable with the shipped corpus (the leaf prompt opens with a
// closed block and a prose first line); the guards keep it that way against a
// future corpus or overlay edit, and against a consumer edit of the live file.
//
// defaults is the ownership map of THIS render (seamOwnershipDefaults), which
// already carries the generated path because the roster stages it. The
// project's overrides are resolved against it here — once, for the source
// selection (leafPromptClassifier) — and again, from the same map, for the
// apply classifier (seamClassifierWithOverlays in prepareSeamStaging); never
// from a map assembled in this file.
func stageLeafPrompt(target, staging string, rc *rosterCompile, defaults ownership.ModuleDefaults) error {
	if rc.declaredSeats() == 0 {
		return nil
	}
	rendered, err := os.ReadFile(filepath.Join(staging, filepath.FromSlash(resolver.LeafPromptSourceRelPath)))
	if err != nil {
		return fmt.Errorf("review roster: read the rendered leaf prompt %s: %w", resolver.LeafPromptSourceRelPath, err)
	}
	cls, err := leafPromptClassifier(target, defaults)
	if err != nil {
		return err
	}
	source, err := liveLeafPromptSource(target, rendered, cls)
	if err != nil {
		return err
	}
	body, err := source.body()
	if err != nil {
		return err
	}
	dst := filepath.Join(staging, filepath.FromSlash(resolver.LeafPromptRelPath))
	if err := os.MkdirAll(filepath.Dir(dst), 0o755); err != nil {
		return fmt.Errorf("review roster: ensure the leaf prompt directory: %w", err)
	}
	if err := os.WriteFile(dst, body, 0o644); err != nil {
		return fmt.Errorf("review roster: write the body-only leaf prompt %s: %w", resolver.LeafPromptRelPath, err)
	}
	return nil
}

// leafPromptSource is the leaf prompt the body-only copy is derived from: its
// bytes, and whether they are a LIVE file this update preserves — the
// adopter's own edit — rather than the rendered copy in staging.
type leafPromptSource struct {
	raw  []byte
	live bool
}

// body strips the leading frontmatter block and runs the fail-closed guards
// on the source. Every message names the source it is about: the rendered
// leaf prompt, or the live file this update preserves — and then what to do
// about it, since the file is the adopter's.
func (s leafPromptSource) body() ([]byte, error) {
	const rel = resolver.LeafPromptSourceRelPath
	which := "the rendered leaf prompt " + rel
	fixHead := "fix the rendered leaf prompt (or the overlay snippet that changes its head)"
	fixFence := "move the fence below a first body line"
	fixEmpty := "put a body below the frontmatter of the rendered leaf prompt"
	if s.live {
		which = "the live leaf prompt " + rel + ", which this update preserves as the adopter's own edit"
		fixHead = "fix the head of the live file (it is what every shipped seat loads), " + leafPromptStartOver
		fixFence = "move the fence below a first body line of the live file, " + leafPromptStartOver
		fixEmpty = "put a body below the frontmatter of the live file, " + leafPromptStartOver
	}
	body, stripped := resolver.StripLeafPromptFrontmatter(s.raw)
	if !stripped {
		return nil, fmt.Errorf("review roster: %s does not open with a closed YAML frontmatter block at byte zero (%s), so no body-only copy can be derived and a declared seat would receive the raw file — %s", which, leafPromptMalformation(s.raw), fixHead)
	}
	// The guards judge the body as OpenCode will DELIVER it, not its first
	// byte: a `{file:}` reference is handed over trimmed, so blank lines,
	// spaces, tabs or a byte-order mark ahead of a `---` line do not keep
	// that line from opening the prompt. Nothing is trimmed from what is
	// written — the copy stays the body byte for byte.
	delivered, lead := resolver.ConfigFileRefContentAsDelivered(body)
	if bytes.HasPrefix(delivered, []byte("---")) {
		return nil, fmt.Errorf("review roster: the body of %s opens with a frontmatter fence of its own%s, so a body-only copy could not be told from the unstripped file on the wire and a declared seat would run on a prompt that opens with `---` — %s", which, leafPromptLeadNote(body[:lead]), fixFence)
	}
	// Empty under EITHER trim rule: Go's also trims U+0085, JavaScript's also
	// the byte-order mark — a body of nothing but a byte-order mark would be
	// delivered as an empty prompt.
	if len(bytes.TrimSpace(body)) == 0 || len(delivered) == 0 {
		return nil, fmt.Errorf("review roster: %s carries no body below its frontmatter — a declared seat would run without a prompt — %s", which, fixEmpty)
	}
	return body, nil
}

// leafPromptLeadNote says, for the opening-fence refusal, what stood in
// front of the fence — the whitespace OpenCode trims off a delivered prompt,
// which is why the fence opens the prompt all the same. lead is that
// whitespace; nothing is said when there was none.
func leafPromptLeadNote(lead []byte) string {
	if len(lead) == 0 {
		return ""
	}
	var breaks, blanks, other int
	bom := false
	for i := 0; i < len(lead); {
		r, size := utf8.DecodeRune(lead[i:])
		i += size
		switch r {
		case '\n', '\r', '\u2028', '\u2029':
			if r == '\n' {
				if before := i - size - 1; before >= 0 && lead[before] == '\r' {
					continue // the second half of a CRLF: one break
				}
			}
			breaks++
		case ' ', '\t', '\v', '\f':
			blanks++
		case '\uFEFF':
			bom = true
		default:
			other++
		}
	}
	var parts []string
	if breaks > 0 {
		parts = append(parts, fmt.Sprintf("%d blank line break(s)", breaks))
	}
	if blanks > 0 {
		parts = append(parts, fmt.Sprintf("%d space(s) or tab(s)", blanks))
	}
	if bom {
		parts = append(parts, "a byte-order mark")
	}
	if other > 0 {
		parts = append(parts, fmt.Sprintf("%d other Unicode blank character(s)", other))
	}
	return " (behind " + strings.Join(parts, ", ") + ", which OpenCode trims off a prompt before it delivers it)"
}

// leafPromptStartOver is the way out every refusal on a live leaf prompt the
// update preserves names besides repairing the file: the rendered leaf prompt
// is put back by `accept-platform`, which cannot run while a declared seat
// is registered (its render refuses on the same file first), so the
// declaration is withdrawn for the adoption and made again afterwards.
const leafPromptStartOver = "or start over from the rendered leaf prompt: remove the declaration, run `vh-agent-harness accept-platform " + resolver.LeafPromptSourceRelPath + "` and declare the seat again"

// liveLeafPromptSource answers, for the leaf prompt source path, the question
// the apply plan answers for every managed file — will the live file be
// overwritten from staging, preserved as it is, or seeded — and returns the
// bytes of the copy that will be LIVE once this update has applied. It reads
// the plan's own inputs and calls the plan's own classifier
// (managedfile.ClassifyPreserved, from the ownership class the apply
// classifier gives the path), so the declared seats' prompt can never be
// derived from a leaf prompt the shipped seats will not load.
//
//   - overwritten from staging, or seeded (nothing live yet): the rendered
//     copy — the leaf prompt this update writes, or already matches byte for
//     byte;
//   - preserved (a consumer edit, an unknown baseline, a project-owned or
//     external_generated file that is present): the live file, re-read on
//     every update. A preserved file that cannot be used — unreadable,
//     malformed, or deleted after the harness rendered it — is refused: no
//     declared seat is silently given the rendered body instead;
//   - any other class (armed, local-only with nothing live, unclassified): no
//     single file is the leaf prompt every seat will load, so it is refused.
//
// target is the live repository root; rendered is the leaf prompt this render
// staged; cls is the effective classifier of THIS render — its ownership map
// (core defaults, every path the active overlays contributed, the generated
// path this render stages) resolved against the project's overrides. The
// ownership class of the source is whatever that classifier says, nothing
// reconstructed here: the map it was built from is the one the apply step
// plans with, so an override the apply accepts is accepted here, and one the
// apply rejects was already rejected by name (leafPromptClassifier).
func liveLeafPromptSource(target string, rendered []byte, cls *substrate.Classifier) (leafPromptSource, error) {
	const rel = resolver.LeafPromptSourceRelPath
	if cls == nil {
		return leafPromptSource{}, fmt.Errorf("review roster: the ownership class of the leaf prompt %s is not known and no declared seat is registered", rel)
	}
	// The classifier must be this render's: a render that reaches this
	// selection stages the generated copy, so a classifier that does not know
	// THAT path was not built from this render's map, and its word on the
	// source is not the apply's. Refuse rather than derive a prompt from a
	// class the apply may not share.
	if _, generated := cls.Classify(resolver.LeafPromptRelPath); !generated {
		return leafPromptSource{}, fmt.Errorf("review roster: the ownership class of the generated leaf prompt %s is not known to this render, so the class of its source %s cannot be trusted and no declared seat is registered", resolver.LeafPromptRelPath, rel)
	}
	rule, classified := cls.Classify(rel)
	if !classified {
		return leafPromptSource{}, fmt.Errorf("review roster: the leaf prompt %s has no ownership class, so it cannot be told whether this update overwrites it or preserves the live file — add the path to the platform ownership rules; no declared seat is registered against a prompt whose live source is unknown", rel)
	}
	state, raw, readErr := observeLiveLeafPrompt(filepath.Join(target, filepath.FromSlash(rel)))
	// An entry at the source that is not a regular file is refused before
	// the class is consulted: no class writes a seat's prompt on a named
	// pipe, nor follows a symbolic link to read one.
	var nonRegular *nonRegularLeafSourceError
	if errors.As(readErr, &nonRegular) {
		return leafPromptSource{}, nonRegular
	}
	switch rule.Class {
	case ownership.ClassPlatformManaged:
		// planOutcome's three-way check on its own inputs: the origin the
		// harness recorded (read tolerantly — Apply's strict read governs a
		// corrupt store), the live observation, and the staged digest only
		// where the plan consults it. The path is never in the regenerated
		// set, so regenerated is false.
		store, _ := originhash.Read(target)
		origin, hadOrigin := store.Lookup(rel)
		var stagedHash string
		if hadOrigin && state.IsRegular && state.Readable && state.Hash != origin {
			stagedHash = originhash.Digest(rendered)
		}
		switch reason := managedfile.ClassifyPreserved(false, hadOrigin, origin, state, stagedHash); reason {
		case "":
			return leafPromptSource{raw: rendered}, nil
		case managedfile.ConsumerDelete:
			return leafPromptSource{}, fmt.Errorf("review roster: the live leaf prompt %s was deleted after the harness rendered it, and this update keeps it deleted, so no shipped seat will load a prompt while a declared seat would run on the rendered copy — put the file back (from version control, %s)", rel, leafPromptStartOver)
		default:
			return preservedLeafPrompt(rel, state, raw, readErr, reason)
		}
	case ownership.ClassProjectOwned, ownership.ClassExternalGenerated:
		// planOutcome for these classes: present → preserved; absent → seeded
		// from the platform default.
		if !state.IsRegular {
			return leafPromptSource{raw: rendered}, nil
		}
		return preservedLeafPrompt(rel, state, raw, readErr, "")
	case ownership.ClassOverlayExtension:
		// Overwritten wholesale from the staged unit on every update.
		return leafPromptSource{raw: rendered}, nil
	case ownership.ClassLocalOnly:
		// Not on the update path: whatever is live stays, and nothing is
		// rendered in its place.
		if state.IsRegular {
			return preservedLeafPrompt(rel, state, raw, readErr, "")
		}
		return leafPromptSource{}, fmt.Errorf("review roster: the leaf prompt %s is local_only in the ownership map and nothing is live there, so no seat — shipped or declared — would load a prompt; put the leaf prompt in place, or drop the declaration", rel)
	default:
		return leafPromptSource{}, fmt.Errorf("review roster: the leaf prompt %s is %q in the ownership map, and no single file of that class is the leaf prompt every seat will load after this update — leave it platform_managed, or raise it to project_owned; no declared seat is registered against it", rel, rule.Class)
	}
}

// preservedLeafPrompt is the live branch of liveLeafPromptSource: the plan
// keeps the live leaf prompt (reason names why; "" for the project-owned and
// external_generated classes, where that is simply the class), so the copy is
// derived from its bytes. A file that cannot be read is refused by name — the
// bytes are the adopter's, and the rendered copy is never put in their place.
func preservedLeafPrompt(rel string, state managedfile.LiveState, raw []byte, readErr error, reason managedfile.PreservedReason) (leafPromptSource, error) {
	if !state.Readable {
		return leafPromptSource{}, fmt.Errorf("review roster: the live leaf prompt %s is kept by this update (%s), so it is the prompt every shipped seat will load, but it cannot be read here (%v) and no body-only copy can be derived from it — a declared seat would run on a body no shipped seat shares. Make it readable and re-run `vh-agent-harness update`, %s", rel, leafPromptKeptBecause(reason), readErr, leafPromptStartOver)
	}
	return leafPromptSource{raw: raw, live: true}, nil
}

// leafPromptKeptBecause says, for a preserved reason of the leaf prompt
// source, why the update keeps the live file.
func leafPromptKeptBecause(reason managedfile.PreservedReason) string {
	switch reason {
	case managedfile.ConsumerEdit:
		return "the adopter edited it after the harness rendered it"
	case managedfile.UnknownBaseline:
		return "the harness never recorded the bytes it was rendered from"
	case managedfile.Unreadable:
		return "it cannot be read, so an edit cannot be ruled out"
	}
	return "the ownership map keeps it project-owned, and update never overwrites such a file"
}

// readLiveLeafPrompt is the SEAM over the live read of the leaf prompt
// source. Production is os.ReadFile; unit tests override it to inject a
// DETERMINISTIC read failure — the unreadable-file refusal — because a
// permission-denied fixture is not portable (root reads anything). Package-
// scoped, so ONLY liveLeafPromptSource's read goes through it. Tests that
// override it MUST restore the default on cleanup.
var readLiveLeafPrompt = os.ReadFile

// observeLiveLeafPrompt observes the live leaf prompt source the way the
// apply plan observes a managed file (the LiveState
// managedfile.ClassifyPreserved consumes, the bytes read, and the read error
// when there is one), but under the inspect-first rule every live managed
// path is read by (readLivePath): os.Lstat classifies the entry BEFORE
// anything opens it, so a named pipe at the source is never blocked on and a
// symbolic link is never followed to whatever it points at. Absent is
// reported the way the plan reports it (never a preserved state). An entry
// that is not a regular file comes back as a nonRegularLeafSourceError; a
// stat error other than not-exist as that error; and a regular file that
// cannot be read comes back IsRegular and not Readable.
func observeLiveLeafPrompt(live string) (state managedfile.LiveState, raw []byte, err error) {
	switch e := readLivePath(live, readLiveLeafPrompt); e.state {
	case liveEntryAbsent:
		return managedfile.LiveState{Absent: true}, nil, nil
	case liveEntryNotRegular:
		return managedfile.LiveState{}, nil, &nonRegularLeafSourceError{kind: e.kind()}
	case liveEntryRegular:
		return managedfile.LiveState{IsRegular: true, Readable: true, Hash: originhash.Digest(e.bytes)}, e.bytes, nil
	default:
		if e.info != nil && e.info.Mode().IsRegular() {
			// A regular file the read could not complete.
			return managedfile.LiveState{IsRegular: true}, nil, e.err
		}
		return managedfile.LiveState{}, nil, e.err
	}
}

// nonRegularLeafSourceError refuses an entry at the leaf prompt SOURCE that
// is not a regular file, while a declared seat is registered. The rule for a
// symbolic link at a managed path is the one every surface keeps
// (README.agent.md, golden rule 2): the link is the entry — refused as what
// it is, never followed, whatever its target. The other kinds are refused
// for the reason that makes them unreadable rather than merely wrong: an
// open on a named pipe blocks until a writer appears, and a directory, a
// socket or a device is not a prompt any seat can load. The copy is derived
// from nothing else — not from the rendered leaf prompt, which would hand a
// declared seat a prompt no shipped seat shares — so this is a refusal, not
// a fall-back.
type nonRegularLeafSourceError struct {
	kind string
}

func (e *nonRegularLeafSourceError) Error() string {
	return fmt.Sprintf("review roster: the leaf prompt source %s is %s, not a regular file, so nothing opened it (an open on a named pipe blocks until a writer appears, and a symbolic link can only be read through whatever it points at) and no body-only copy can be derived from it, while a declared reviewer seat would otherwise run on a prompt no shipped seat shares: `vh-agent-harness update` refuses and writes nothing. Remove or move the entry aside by hand and put the leaf prompt back as a regular file (from version control), %s", resolver.LeafPromptSourceRelPath, e.kind, leafPromptStartOver)
}

// leafPromptMalformation names why a rendered leaf prompt that did not strip
// has no closed frontmatter block at byte zero.
func leafPromptMalformation(raw []byte) string {
	switch {
	case bytes.HasPrefix(raw, []byte("\xEF\xBB\xBF")):
		return "it opens with a UTF-8 byte-order mark, ahead of the fence"
	case !bytes.HasPrefix(raw, []byte("---")):
		return "it does not open with a frontmatter fence"
	default:
		return "its frontmatter block is never closed"
	}
}

// foreignLeafPromptError is the first-contact guard of the generated
// body-only leaf prompt: it returns the fail-closed error when the entry at
// resolver.LeafPromptRelPath is not a copy the harness wrote — or not a
// regular file at all — and nil when the path is free or holds a copy the
// harness generated. It is consulted only by an ACTIVE render, one that
// registers a declared seat (update before anything is staged); a dormant
// render leaves whatever sits at the path alone. It is the two halves below
// in order: the entry's kind first (foreignLeafPromptEntryError), then — for
// a regular file — its authorship (foreignLeafPromptFileError).
//
// The ownership contract in one rule: the harness never silently overwrites
// a file it did not write, never lets a declared seat run on foreign
// content, and never writes over an entry that is not a regular file. The
// origin-hash ledger is the proof of authorship — an entry exists only for
// bytes the harness itself wrote there — so, in this order:
//
//   - nothing at the path: the first declaration seeds it, as before;
//   - an entry at the path that is NOT a regular file — a directory, a
//     symbolic link (the link itself, dangling or not), a named pipe, a
//     socket: refused BEFORE the ledger is consulted and before any write,
//     whatever the ledger says. None of them is an artifact the harness
//     writes, and `accept-platform` has no bytes to adopt into one; the one
//     truthful remedy is removal by hand;
//   - a regular file with a ledger entry: the copy is the harness's, and a
//     later apply regenerates it (a hand edit is overwritten, exactly as
//     for any regenerated path — a copy retained through a dormant period
//     included);
//   - a regular file with NO ledger entry: foreign, or the harness's own
//     bytes under a ledger that lost the entry — the two cannot be told
//     apart, and both are treated the same. The path is effectively
//     regenerated only with a ledger entry (effectiveRegeneratedPaths), so
//     the shared classifier would PRESERVE such a file (unknown-baseline,
//     never clobbered) — but preserving it silently is not enough: the
//     declared block would then be registered against whatever the file
//     contains. update refuses instead, before anything is staged into the
//     live tree, and names both ways to adopt it explicitly.
//
// projectOwned is the one exception, and it is the adopter's own declaration:
// when an ownership override raised the generated path to project_owned, a
// regular file there is the adopter's by that declaration, not foreign. The
// ordinary rule for the class applies — a present file is preserved and never
// overwritten, an absent one is seeded once — and the declared seat runs on
// whatever the file holds (README.agent.md states that consequence). The
// ledger is no proof needed of a file the adopter declared theirs, so the
// last bullet above does not run; the non-regular refusal above it does,
// under every class: no seat is ever registered against a directory, a
// symbolic link or a named pipe. The caller decides the class from the
// classifier of the same render (seamApply), never from the ledger.
//
// doctor consults only the second half (foreignLeafPromptFileError): a
// non-regular entry at the path is reported there by doctor's one
// managed-drift rule for every managed path (readLiveEntry, which inspects
// before anything opens), so the path has a single owner per surface.
//
// A ledger that cannot be read is reported as that (the apply would abort
// on it too); a path that cannot be inspected likewise.
func foreignLeafPromptError(target string, projectOwned bool) error {
	if err := foreignLeafPromptEntryError(target); err != nil {
		return err
	}
	return foreignLeafPromptFileError(target, projectOwned)
}

// foreignLeafPromptEntryError refuses an entry at the generated leaf prompt
// path that is not a regular file, under every class the path may carry,
// naming the path, the kind and the one remedy; nil when the path is free or
// holds a regular file. Nothing is opened — the kind comes from os.Lstat — so
// a named pipe there is refused, never blocked on.
func foreignLeafPromptEntryError(target string) error {
	live := filepath.Join(target, filepath.FromSlash(resolver.LeafPromptRelPath))
	info, err := os.Lstat(live)
	if err != nil {
		if os.IsNotExist(err) {
			return nil
		}
		return fmt.Errorf("review roster: inspect %s: %w", resolver.LeafPromptRelPath, err)
	}
	if !info.Mode().IsRegular() {
		return fmt.Errorf("review roster: %s is %s, not a regular file, so it is not a body-only leaf prompt the harness generated, and a declared reviewer seat would run on whatever it resolves to: `vh-agent-harness update` refuses to overwrite it or to register a seat against it. Remove it by hand, then re-run `vh-agent-harness update` (it derives the file from the leaf prompt)", resolver.LeafPromptRelPath, fileKind(info))
	}
	return nil
}

// foreignLeafPromptFileError refuses a regular file at the generated leaf
// prompt path that the harness did not write (no origin-hash record), naming
// both ways to adopt it explicitly; nil when the path is free, holds a
// non-regular entry (foreignLeafPromptEntryError's case, and doctor's general
// managed-drift rule), or is the adopter's by the projectOwned declaration.
// A path that cannot be inspected is reported whatever the class. The file
// is never opened: authorship is the ledger's to answer.
func foreignLeafPromptFileError(target string, projectOwned bool) error {
	live := filepath.Join(target, filepath.FromSlash(resolver.LeafPromptRelPath))
	info, err := os.Lstat(live)
	if err != nil {
		if os.IsNotExist(err) {
			return nil
		}
		return fmt.Errorf("review roster: inspect %s: %w", resolver.LeafPromptRelPath, err)
	}
	if !info.Mode().IsRegular() {
		return nil
	}
	if projectOwned {
		return nil
	}
	store, err := originhash.Read(target)
	if err != nil {
		return fmt.Errorf("review roster: read the origin-hash store to tell whether %s was generated by the harness: %w", resolver.LeafPromptRelPath, err)
	}
	if _, recorded := store.Lookup(resolver.LeafPromptRelPath); recorded {
		return nil
	}
	return fmt.Errorf("review roster: %s", foreignLeafPromptMessage)
}

// foreignLeafPromptMessage is the one actionable text for a foreign file at
// the leaf prompt path — the same text in update's error and in doctor's
// managed-drift FAIL, so the two surfaces cannot disagree about the remedies.
// accept-platform DOES take this path: effectiveRegeneratedPaths admits the
// path into the regenerated set only once it has a ledger entry, so without
// one the shared classifier reads the live file as unknown-baseline and
// accept-platform can adopt the platform's bytes into it — named by path, or
// through `--all`, whose enumeration includes the generated files of the
// render. Both remedies are named.
const foreignLeafPromptMessage = resolver.LeafPromptRelPath + " already exists but was not generated by the harness (no origin-hash record), and a declared reviewer seat would run on whatever it contains: `vh-agent-harness update` refuses to overwrite it or to register a seat against it. Remove or move the file aside by hand, then re-run `vh-agent-harness update` (it derives the file from the leaf prompt); or adopt the harness's bytes in place with `vh-agent-harness accept-platform " + resolver.LeafPromptRelPath + "`, or with `vh-agent-harness accept-platform --all`."

// Retained copy. The body-only leaf prompt has two states, and nothing in
// the harness ever removes the live file:
//
//   - ACTIVE — the compiled roster registers at least one declared seat.
//     Every `update` re-derives the copy from the live leaf prompt
//     (stageLeafPrompt) and the apply writes it like any regenerated
//     platform_managed path: created, refreshed, a hand edit overwritten.
//   - DORMANT — no declared seat is registered (the capability unselected,
//     the mode off, or no declared seat in the compiled roster). Nothing is
//     staged, the live leaf prompt is not read, and a copy that is already
//     there stays exactly as it is: not refreshed, not scanned, not removed.
//     An OpenCode config may still reference the file, and a {file:} target
//     that vanished fails the whole config load — which is why removal is
//     the operator's, by hand, never the harness's.
//
// What keeps a dormant copy recognizable across updates is its origin-hash
// entry. Apply records only the paths it staged, so a dormant generation
// drops the entry while leaving the file in place — and a retained copy
// WITHOUT an entry is indistinguishable from a foreign file the day a seat
// is declared again (foreignLeafPromptError). The three functions below
// read, carry and report that entry, and nothing else: none of them reads
// an environment variable, scans a config for a reference, or unlinks a
// file. Declaring a seat again makes the copy active, and the next update
// refreshes it — a false foreign-file refusal is exactly what the carried
// entry prevents.

// dormantLeafPromptOrigin reports whether the live tree holds a RETAINED
// body-only leaf prompt the harness generated: a REGULAR file at
// resolver.LeafPromptRelPath whose path the origin-hash ledger carries. It
// returns the origin hash the ledger records for it. Anything else reads as
// "nothing to carry": no file, a non-regular entry (a directory, a symbolic
// link, a named pipe — never one the harness wrote, whatever the ledger
// says), a file without an entry (foreign or unknown-baseline), and a
// ledger that cannot be read (Apply reports that on its own strict read;
// nothing here claims authorship it cannot prove). Dormant is the caller's
// to say: the function reads the tree and the ledger only.
func dormantLeafPromptOrigin(target string) (origin string, ok bool) {
	live := filepath.Join(target, filepath.FromSlash(resolver.LeafPromptRelPath))
	info, err := os.Lstat(live)
	if err != nil || !info.Mode().IsRegular() {
		return "", false
	}
	store, err := originhash.Read(target)
	if err != nil {
		return "", false
	}
	origin, recorded := store.Lookup(resolver.LeafPromptRelPath)
	return origin, recorded
}

// preserveDormantLeafPromptOrigin puts the origin-hash entry of a retained
// body-only leaf prompt back after the apply that dropped it, with origin —
// the hash the ledger carried before that apply (dormantLeafPromptOrigin,
// read beforehand by the caller). It is the one writer of the store beside
// substrate.Apply, and it runs only after Apply reported a fully-applied
// generation, the gate Apply writes under. The entry is carried forward only
// while the REGULAR file remains: a file removed in the meantime (the
// operator's own cleanup) leaves nothing to carry, and an entry that already
// reads origin is left alone, so the store stays byte-identical across
// repeated dormant updates. The live file is never touched.
func preserveDormantLeafPromptOrigin(target, origin string) error {
	const rel = resolver.LeafPromptRelPath
	info, err := os.Lstat(filepath.Join(target, filepath.FromSlash(rel)))
	if err != nil || !info.Mode().IsRegular() {
		return nil
	}
	store, err := originhash.Read(target)
	if err != nil {
		return err
	}
	if cur, recorded := store.Lookup(rel); recorded && cur == origin {
		return nil
	}
	if store == nil {
		store = originhash.New()
	}
	store.OriginHashes[rel] = origin
	return store.Write(target)
}

// dormantLeafPromptNotice is the one line `update --dry-run` prints for a
// retained body-only leaf prompt, or "" when there is nothing to say (no
// regular file the harness generated sits at the path). The live update
// prints nothing in the same state: it is not a staged outcome, and the
// file is left exactly as it is.
func dormantLeafPromptNotice(target string) string {
	if _, ok := dormantLeafPromptOrigin(target); !ok {
		return ""
	}
	return resolver.LeafPromptRelPath + " is a retained body-only leaf prompt: no declared reviewer seat is registered for this render, so this update would leave the file as it is — it is never removed automatically; re-declaring a seat refreshes it on the next update"
}

// retainedLeafPromptLine is the one informational line doctor's
// review-roster section and `guide` print for a retained body-only leaf
// prompt, or "" when there is none to report: no regular file the harness
// generated sits at resolver.LeafPromptRelPath, or the question is not
// settled. Dormant is the caller's to say — rc is the compiled roster of
// the render (nil when the compiler is bypassed), with renderFailed true
// when the render did not get that far: a render that failed says nothing
// about the seats, and a render that registers a seat leaves no retained
// copy to report.
func retainedLeafPromptLine(target string, rc *rosterCompile, renderFailed bool) string {
	if renderFailed || rc.declaredSeats() > 0 {
		return ""
	}
	if _, ok := dormantLeafPromptOrigin(target); !ok {
		return ""
	}
	return "retained: " + resolver.LeafPromptRelPath + " is a body-only leaf prompt the harness generated for an earlier declared seat; no declared seat is registered for this render, so `vh-agent-harness update` leaves it as it is (it is never removed automatically) — re-declaring a seat refreshes it on the next update"
}
