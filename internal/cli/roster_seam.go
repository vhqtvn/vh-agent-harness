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
	"encoding/json"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"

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

// staleCompiledRoster reports whether the LIVE tree still carries a COMPILED
// effective roster while the roster compiler is not part of this render.
// Such an artifact is stale: both review consumers read it whenever it says
// `roster.compiled: true`, so a live review would keep dispatching the seats
// of a roster the operator has deselected. Only a file that PROVABLY says so
// counts — an absent, uncompiled, or unparseable file is left exactly as the
// capability machinery treats it today (inactive residue, never written).
func staleCompiledRoster(target string) bool {
	raw, err := os.ReadFile(filepath.Join(target, filepath.FromSlash(resolver.RosterArtifactRelPath)))
	if err != nil {
		return false
	}
	var d struct {
		Roster struct {
			Compiled bool `json:"compiled"`
		} `json:"roster"`
	}
	return json.Unmarshal(raw, &d) == nil && d.Roster.Compiled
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
