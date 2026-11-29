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

import (
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"syscall"

	"gopkg.in/yaml.v3"

	"github.com/vhqtvn/vh-agent-harness/internal/resolver"
	"github.com/vhqtvn/vh-agent-harness/internal/schema"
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
func readReviewRosterModeWithBootstrap(target string, bootstrap []byte) (resolver.RosterMode, bool, error) {
	raw, source := bootstrap, "the bootstrap install recipe (no live profile at "+harnessProfileName+")"
	live, err := os.ReadFile(filepath.Join(target, harnessProfileName))
	switch {
	case err == nil:
		raw, source = live, harnessProfileName
	case os.IsNotExist(err):
		if len(bootstrap) == 0 {
			return "", false, nil
		}
	default:
		return "", false, fmt.Errorf("harness profile: %s exists but cannot be read: %w", harnessProfileName, err)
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
// failure is already reported by the mode reader.
func profileDefectsOutsideRoster(target string, bootstrap []byte) (string, []schema.FieldError) {
	raw, source := bootstrap, "the bootstrap install recipe (no live profile at "+harnessProfileName+")"
	live, err := os.ReadFile(filepath.Join(target, harnessProfileName))
	switch {
	case err == nil:
		raw, source = live, harnessProfileName
	case os.IsNotExist(err):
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
	// A non-regular entry and a file update cannot open are never written
	// over (the live write fails and update reports the run incomplete).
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
