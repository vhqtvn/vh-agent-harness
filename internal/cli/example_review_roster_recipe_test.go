package cli

// example_review_roster_recipe_test.go — validates the shipped review-roster
// declaration recipe through the REAL compiler.
//
// The example at templates/examples/.opencode/repo-configs/review-roster.json
// (embed-only, printed by `vh-agent-harness example`) documents the declaration
// grammar an adopter actually gets: the minimal declaration (the live body),
// the count shorthand, a role change, the reset marker, the activation mode,
// the user-level file, and the apply-and-restart step. Every copyable body is
// embedded as a `//_recipe_*_body` doc key; these tests prove each one parses
// through resolver.ParseRosterDeclarations and compiles through
// resolver.CompileRoster against the embedded shipped base (exactly the bytes
// a built binary ships), with the outcome the prose promises.
//
// WHY THE GO RESOLVER: it IS the compiler `vh-agent-harness update` runs. The
// example is never rendered into an adopter repo, so no rendered-twin test can
// reach it; the harness-side validation lives here, against the embedded
// corpus.

import (
	"bytes"
	"encoding/json"
	"regexp"
	"strings"
	"testing"

	"github.com/vhqtvn/vh-agent-harness/internal/resolver"
)

const reviewRosterExamplePath = ".opencode/repo-configs/review-roster.json"

// recipeDoc splits the recipe into its comment-carrier doc keys (`//…`) and
// its live body (every other top-level key — the declaration an adopter who
// redirects the printed file verbatim actually gets).
type recipeDoc struct {
	doc  map[string]json.RawMessage
	body []byte
}

func parseRecipeDoc(t *testing.T, body []byte) recipeDoc {
	t.Helper()
	var doc map[string]json.RawMessage
	if err := json.Unmarshal(body, &doc); err != nil {
		t.Fatalf("example body is not valid JSON: %v", err)
	}
	live := map[string]json.RawMessage{}
	for k, v := range doc {
		if strings.HasPrefix(k, "//") {
			continue
		}
		live[k] = v
	}
	bodyBytes, err := json.Marshal(live)
	if err != nil {
		t.Fatalf("marshal live body: %v", err)
	}
	return recipeDoc{doc: doc, body: bodyBytes}
}

func (d recipeDoc) raw(t *testing.T, key string) []byte {
	t.Helper()
	v, ok := d.doc[key]
	if !ok {
		t.Fatalf("example body lacks the %s doc key", key)
	}
	return v
}

// recipeString returns a doc key that documents prose (a JSON string).
func (d recipeDoc) recipeString(t *testing.T, key string) string {
	t.Helper()
	var s string
	if err := json.Unmarshal(d.raw(t, key), &s); err != nil {
		t.Fatalf("doc key %s must be a JSON string: %v", key, err)
	}
	return s
}

func shippedRosterBase(t *testing.T) *resolver.BaseRoster {
	t.Helper()
	base, err := resolver.ParseBaseRoster(embeddedCoreFile(t, ".opencode/config/review-tiers.json"))
	if err != nil {
		t.Fatalf("parse embedded shipped base: %v", err)
	}
	return base
}

func compileRecipe(t *testing.T, name string, mode resolver.RosterMode, user, repo []byte) *resolver.CompiledRoster {
	t.Helper()
	in := resolver.RosterInput{
		Base:         shippedRosterBase(t),
		Mode:         mode,
		IsKnownAgent: func(string) bool { return false },
		UserSource:   "~/.config/vh-agent-harness/review-roster.json",
		RepoSource:   reviewRosterExamplePath,
	}
	var err error
	if len(user) > 0 {
		if in.User, err = resolver.ParseRosterDeclarations(resolver.SourceUser, in.UserSource, user); err != nil {
			t.Fatalf("%s: user layer does not parse: %v", name, err)
		}
	}
	if len(repo) > 0 {
		if in.Repo, err = resolver.ParseRosterDeclarations(resolver.SourceRepo, in.RepoSource, repo); err != nil {
			t.Fatalf("%s: repo layer does not parse: %v", name, err)
		}
	}
	compiled, err := resolver.CompileRoster(in)
	if err != nil {
		t.Fatalf("%s: does not compile: %v", name, err)
	}
	return compiled
}

func recipeSeat(t *testing.T, r *resolver.CompiledRoster, name, id string) *resolver.Seat {
	t.Helper()
	s, ok := r.Seat(id)
	if !ok {
		t.Fatalf("%s: seat %s is not registered (registered: %v)", name, id, r.RegisteredIDs())
	}
	return s
}

// TestExampleListsReviewRosterRecipe pins discoverability: the declaration
// recipe appears in the no-arg `example` listing.
func TestExampleListsReviewRosterRecipe(t *testing.T) {
	cmd, buf := newOutCmd()
	if err := runExample(cmd, nil); err != nil {
		t.Fatalf("runExample: %v", err)
	}
	if !strings.Contains(buf.String(), reviewRosterExamplePath) {
		t.Errorf("example list must mention %s\n--- output ---\n%s", reviewRosterExamplePath, buf.String())
	}
}

// TestExamplePrintsReviewRosterRecipe pins the emit path: printing the recipe
// yields byte-identical embedded content (what an adopter redirects to create
// their declaration file).
func TestExamplePrintsReviewRosterRecipe(t *testing.T) {
	index, _, err := exampleIndex()
	if err != nil {
		t.Fatalf("exampleIndex: %v", err)
	}
	want, ok := index[reviewRosterExamplePath]
	if !ok {
		t.Fatalf("example %s not in the embedded index", reviewRosterExamplePath)
	}
	cmd, buf := newOutCmd()
	if err := runExample(cmd, []string{reviewRosterExamplePath}); err != nil {
		t.Fatalf("runExample: %v", err)
	}
	if !bytes.Equal(buf.Bytes(), want) {
		t.Errorf("printed example must be byte-identical to the embedded body (got %d bytes, want %d)", buf.Len(), len(want))
	}
}

// TestReviewRosterRecipeCarriesNoConcreteModelId keeps the shipped default
// model-agnostic: every `model` value in the recipe must be the obvious
// placeholder token, never a real model id.
func TestReviewRosterRecipeCarriesNoConcreteModelId(t *testing.T) {
	index, _, err := exampleIndex()
	if err != nil {
		t.Fatalf("exampleIndex: %v", err)
	}
	body, ok := index[reviewRosterExamplePath]
	if !ok {
		t.Fatalf("example %s not in the embedded index", reviewRosterExamplePath)
	}
	modelValues := regexp.MustCompile(`"model"\s*:\s*"([^"]*)"`).FindAllStringSubmatch(string(body), -1)
	if len(modelValues) == 0 {
		t.Fatal("recipe must document the model key at least once")
	}
	for _, m := range modelValues {
		if !strings.HasPrefix(m[1], "<") || !strings.HasSuffix(m[1], ">") {
			t.Errorf("model value %q must be a <placeholder> token, never a concrete model id (templates stay model-agnostic)", m[1])
		}
	}
}

// TestReviewRosterRecipeProseIsQualifiedWhereTheBehaviorIsConditional pins
// the two recipe claims that hold only under a condition, each cross-checked
// against the compiler: the declared seat's EMPTY selector is seeded (its
// agent block references one) only when the session-model fallback is NOT
// selected, and deleting the repo file returns to the shipped roster only
// when no user-level declaration — read in inherit mode — still applies.
func TestReviewRosterRecipeProseIsQualifiedWhereTheBehaviorIsConditional(t *testing.T) {
	index, _, err := exampleIndex()
	if err != nil {
		t.Fatalf("exampleIndex: %v", err)
	}
	body, ok := index[reviewRosterExamplePath]
	if !ok {
		t.Fatalf("example %s not in the embedded index", reviewRosterExamplePath)
	}
	recipe := parseRecipeDoc(t, body)

	live := recipe.recipeString(t, "//_live_body")
	wantSubstrings(t, "//_live_body", live, []string{
		"seeds its EMPTY model selector .local/config/agent-model/commit-reviewer-sec-audit — unless the session-model fallback (core/review-session-model-fallback) is also selected",
		"its agent block carries no `model` key and references no selector (none is seeded), and it inherits the calling session's model",
	})
	requires := recipe.recipeString(t, "//_requires")
	wantSubstrings(t, "//_requires", requires, []string{
		"Delete it to return to the SHIPPED seats, roles and tiers",
		"in inherit mode your user-level file",
		"still read and still applies per key",
		"that file removed (or emptied), or review_roster mode set to repo-only in the profile (which stops reading it) — or the compiler switched off, which takes removing the capability as well (see //_recipe_activate)",
	})
	bannedSubstrings(t, "//_requires", requires, []string{"Delete it to return to the shipped default roster.", "repo-only or disabled in the profile"})

	// Behavior the prose qualifies: with the fallback the declared seat
	// references no selector; without it the block references the (seeded,
	// EMPTY) selector.
	repo, err := resolver.ParseRosterDeclarations(resolver.SourceRepo, reviewRosterExamplePath, recipe.body)
	if err != nil {
		t.Fatalf("live body does not parse: %v", err)
	}
	for name, fallback := range map[string]bool{"without the fallback": false, "with the fallback": true} {
		compiled, err := resolver.CompileRoster(resolver.RosterInput{
			Base: shippedRosterBase(t), Mode: resolver.RosterModeInherit, SessionModelFallback: fallback,
			IsKnownAgent: func(string) bool { return false }, UserSource: "~/.config/vh-agent-harness/review-roster.json",
			RepoSource: reviewRosterExamplePath, Repo: repo,
		})
		if err != nil {
			t.Fatalf("%s: does not compile: %v", name, err)
		}
		seat := recipeSeat(t, compiled, name, "commit-reviewer-sec-audit")
		if ref, emitted := resolver.EmittedModelRef(*seat, fallback); emitted != !fallback {
			t.Errorf("%s: the declared seat's agent block must reference a selector exactly when the fallback is off; ref %q emitted=%v", name, ref, emitted)
		}
	}

	// Behavior the second qualification names: with the repo file deleted, a
	// user-level declaration still applies in inherit mode. repo-only never
	// reads it — the seam reads the user layer in inherit mode only
	// (roster_seam.go compileSeamRoster) and the compiler refuses one that is
	// supplied anyway — so the same compile without a user layer returns the
	// seat to its shipped binding. Switching the compiler off (mode disabled)
	// is a contradiction while the capability stays selected: it takes
	// removing the capability as well.
	user := []byte(`{"reviewers":{"commit-reviewer-a":{"model":"<your-model-id>"}}}` + "\n")
	inherited := compileRecipe(t, "repo file deleted, inherit", resolver.RosterModeInherit, user, nil)
	if seat := recipeSeat(t, inherited, "repo file deleted, inherit", "commit-reviewer-a"); seat.Model.Kind != resolver.ModelLiteral || seat.Model.Value != "<your-model-id>" {
		t.Errorf("inherit mode: the user-level model must still apply once the repo file is deleted; got %+v", seat.Model)
	}
	userLayer, err := resolver.ParseRosterDeclarations(resolver.SourceUser, "~/.config/vh-agent-harness/review-roster.json", user)
	if err != nil {
		t.Fatalf("user layer does not parse: %v", err)
	}
	if _, err := resolver.CompileRoster(resolver.RosterInput{Base: shippedRosterBase(t), Mode: resolver.RosterModeRepoOnly, User: userLayer}); err == nil || !strings.Contains(err.Error(), "ignored in repo-only mode") {
		t.Errorf("repo-only mode: a supplied user layer must be refused (nothing from the user file can reach the roster); got %v", err)
	}
	repoOnly := compileRecipe(t, "repo file deleted, repo-only", resolver.RosterModeRepoOnly, nil, nil)
	if seat := recipeSeat(t, repoOnly, "repo file deleted, repo-only", "commit-reviewer-a"); seat.Model.Kind == resolver.ModelLiteral && seat.Model.Value == "<your-model-id>" {
		t.Errorf("repo-only mode: the user-level model must not reach the roster once the repo file is deleted; got %+v", seat.Model)
	}
	if _, err := resolver.ResolveRosterActivation(true, true, resolver.RosterModeDisabled); err == nil {
		t.Errorf("mode disabled while core/review-roster is selected must be a contradiction (the recipe says switching off takes removing the capability too)")
	}
}

// TestReviewRosterRecipesCompileThroughResolver is the crux receipt: the live
// body and every copyable `//_recipe_*_body` doc key parse and compile
// through the real resolver against the embedded shipped base, with the
// outcome the recipe's prose promises.
func TestReviewRosterRecipesCompileThroughResolver(t *testing.T) {
	index, _, err := exampleIndex()
	if err != nil {
		t.Fatalf("exampleIndex: %v", err)
	}
	body, ok := index[reviewRosterExamplePath]
	if !ok {
		t.Fatalf("example %s not in the embedded index", reviewRosterExamplePath)
	}
	recipe := parseRecipeDoc(t, body)

	// Every recipe section the task names must be present.
	for _, key := range []string{
		"//_purpose", "//_live_body", "//_recipe_exception_keys",
		"//_recipe_count", "//_recipe_count_body",
		"//_recipe_role_change", "//_recipe_role_change_body",
		"//_recipe_reset", "//_recipe_reset_body",
		"//_recipe_activate", "//_recipe_user_level", "//_recipe_user_level_body",
		"//_recipe_apply_restart",
	} {
		recipe.raw(t, key)
	}
	activate := recipe.recipeString(t, "//_recipe_activate")
	for _, want := range []string{"core/review-roster", "mode: repo-only", "Deselecting therefore takes two edits"} {
		if !strings.Contains(activate, want) {
			t.Errorf("//_recipe_activate must mention %q:\n%s", want, activate)
		}
	}

	// The live body: one declared security specialist beside the shipped
	// seats a..d — five active seats, the declared one attributed to the
	// repo layer, and marshalable into the compiled artifact.
	live := compileRecipe(t, "live body", resolver.RosterModeInherit, nil, recipe.body)
	if got, want := strings.Join(live.ActiveIDs(), ","), "commit-reviewer-a,commit-reviewer-b,commit-reviewer-c,commit-reviewer-d,commit-reviewer-sec-audit"; got != want {
		t.Errorf("live body active seats: got %q, want %q", got, want)
	}
	sec := recipeSeat(t, live, "live body", "commit-reviewer-sec-audit")
	if !sec.Declared || sec.DeclaredBy != resolver.SourceRepo {
		t.Errorf("declared seat must carry declared=true and declared_by=%q, got %+v", resolver.SourceRepo, sec)
	}
	if sec.Role != "r3_security" || sec.Sources.Role != resolver.SourceRepo || sec.Lens != "security" || sec.Sources.Lens != resolver.SourceRepo {
		t.Errorf("declared seat role/lens must come from the repo layer, got %+v", sec)
	}
	if sec.Tier != "free" || sec.Order != 100 {
		t.Errorf("declared seat joins the first tier at order 100, got tier %q order %d", sec.Tier, sec.Order)
	}
	artifact, err := live.MarshalArtifact()
	if err != nil {
		t.Fatalf("marshal live-body artifact: %v", err)
	}
	if _, err := resolver.ParseRosterArtifact(artifact); err != nil {
		t.Fatalf("live-body artifact does not re-parse: %v", err)
	}

	// Count shorthand: 3 = a, b, c.
	count := compileRecipe(t, "count", resolver.RosterModeInherit, nil, recipe.raw(t, "//_recipe_count_body"))
	if got, want := strings.Join(count.ActiveIDs(), ","), "commit-reviewer-a,commit-reviewer-b,commit-reviewer-c"; got != want {
		t.Errorf("count recipe active seats: got %q, want %q", got, want)
	}
	if s := recipeSeat(t, count, "count", "commit-reviewer-a"); s.Sources.Active != resolver.SourceRepo+resolver.SourceCountSuffix {
		t.Errorf("count recipe must mark active as derived from the count, got %q", s.Sources.Active)
	}

	// Role change: seat b becomes the security specialist, lens together.
	roleChange := compileRecipe(t, "role change", resolver.RosterModeInherit, nil, recipe.raw(t, "//_recipe_role_change_body"))
	if b := recipeSeat(t, roleChange, "role change", "commit-reviewer-b"); b.Role != "r3_security" || b.Sources.Role != resolver.SourceRepo || b.Lens != "security" || b.Sources.Lens != resolver.SourceRepo {
		t.Errorf("role-change recipe must re-seat b, got %+v", b)
	}
	if got, want := len(roleChange.ActiveIDs()), 4; got != want {
		t.Errorf("role-change recipe keeps %d active seats, want %d", got, want)
	}

	// Reset marker: the shipped values come back, tagged repo:reset.
	reset := compileRecipe(t, "reset", resolver.RosterModeInherit, nil, recipe.raw(t, "//_recipe_reset_body"))
	if b := recipeSeat(t, reset, "reset", "commit-reviewer-b"); b.Role != "r1_redundant" || b.Sources.Role != resolver.SourceRepo+resolver.SourceResetSuffix || b.Lens != "block_finder" || b.Sources.Lens != resolver.SourceRepo+resolver.SourceResetSuffix {
		t.Errorf("reset recipe must restore the shipped role and lens, got %+v", b)
	}

	// User-level model literal: read in inherit mode, never in repo-only.
	userBody := recipe.raw(t, "//_recipe_user_level_body")
	inherit := compileRecipe(t, "user level", resolver.RosterModeInherit, userBody, nil)
	if a := recipeSeat(t, inherit, "user level", "commit-reviewer-a"); a.Model.Kind != resolver.ModelLiteral || a.Model.Value != "<your-model-id>" || a.Sources.Model != resolver.SourceUser {
		t.Errorf("user-level recipe must bind seat a to the user-layer literal, got %+v", a)
	}
	repoOnly := compileRecipe(t, "user level under repo-only", resolver.RosterModeRepoOnly, nil, nil)
	if a := recipeSeat(t, repoOnly, "user level under repo-only", "commit-reviewer-a"); a.Model.Kind != resolver.ModelUnresolved {
		t.Errorf("under repo-only the user layer is never read, so seat a stays unresolved, got %+v", a.Model)
	}

	// The repo layer wins over the user layer per key: a user-level model
	// for seat a survives beside a repo-level role change for seat b.
	layered := compileRecipe(t, "layered", resolver.RosterModeInherit, userBody, recipe.raw(t, "//_recipe_role_change_body"))
	if a := recipeSeat(t, layered, "layered", "commit-reviewer-a"); a.Model.Kind != resolver.ModelLiteral || a.Sources.Model != resolver.SourceUser {
		t.Errorf("layered recipe: seat a keeps the user-layer model, got %+v", a.Model)
	}
	if b := recipeSeat(t, layered, "layered", "commit-reviewer-b"); b.Role != "r3_security" || b.Sources.Role != resolver.SourceRepo {
		t.Errorf("layered recipe: seat b takes the repo-layer role, got %+v", b)
	}

	t.Logf("review-roster recipe bodies compiled: live, count, role-change, reset, user-level (inherit + repo-only), layered")
}

// TestReviewRosterRecipeIsAValidDeclarationAsPrinted pins the README claim
// that the printed recipe is itself a valid declaration: an operator who
// redirects `vh-agent-harness example` straight into the declaration file
// (doc keys and all) compiles exactly the live body, because every `//…` key
// is a comment carrier the parser ignores.
func TestReviewRosterRecipeIsAValidDeclarationAsPrinted(t *testing.T) {
	index, _, err := exampleIndex()
	if err != nil {
		t.Fatalf("exampleIndex: %v", err)
	}
	body, ok := index[reviewRosterExamplePath]
	if !ok {
		t.Fatalf("example %s not in the embedded index", reviewRosterExamplePath)
	}
	recipe := parseRecipeDoc(t, body)
	for key := range recipe.doc {
		if !strings.HasPrefix(key, "//") {
			continue
		}
		// Every doc key must be a comment carrier: a string, or an object
		// (the copyable bodies) — never a scalar that could read as grammar.
		var s string
		var o map[string]json.RawMessage
		if json.Unmarshal(recipe.doc[key], &s) != nil && json.Unmarshal(recipe.doc[key], &o) != nil {
			t.Errorf("doc key %s must be a JSON string or object so the whole file stays a valid declaration", key)
		}
	}
	asPrinted := compileRecipe(t, "whole recipe as printed", resolver.RosterModeInherit, nil, body)
	live := compileRecipe(t, "live body", resolver.RosterModeInherit, nil, recipe.body)
	if got, want := strings.Join(asPrinted.ActiveIDs(), ","), strings.Join(live.ActiveIDs(), ","); got != want {
		t.Errorf("whole recipe active seats %q must equal the live body's %q", got, want)
	}
	asPrintedBytes, err := asPrinted.MarshalArtifact()
	if err != nil {
		t.Fatalf("marshal whole-recipe artifact: %v", err)
	}
	liveBytes, err := live.MarshalArtifact()
	if err != nil {
		t.Fatalf("marshal live-body artifact: %v", err)
	}
	if !bytes.Equal(asPrintedBytes, liveBytes) {
		t.Errorf("the whole recipe as printed must compile to the same artifact as its live body")
	}
}
