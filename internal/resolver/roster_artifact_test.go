package resolver

import (
	"bytes"
	"encoding/json"
	"reflect"
	"strings"
	"testing"
)

func TestCompileRoster_ModelChain(t *testing.T) {
	// repo declaration -> repo legacy selector -> user declaration -> unresolved.
	user := mustDecl(t, SourceUser, testUserSource, `{"reviewers":{
		"commit-reviewer-a":{"model":"user/model-a"},
		"commit-reviewer-b":{"model":"user/model-b"},
		"commit-reviewer-c":{"model":"user/model-c"},
		"commit-reviewer-d":{"model":"user/model-d"}}}`)
	repo := mustDecl(t, SourceRepo, testRepoSource, `{"reviewers":{
		"commit-reviewer-a":{"model":"repo/model-a"},
		"commit-reviewer-d":{"model":"@reset"}}}`)
	selector := map[string]bool{"commit-reviewer-a": true, "commit-reviewer-b": true, "commit-reviewer-d": true}
	for _, fallback := range []bool{false, true} {
		r := compileOK(t, RosterInput{Mode: RosterModeInherit, User: user, Repo: repo, LegacySelectorNonEmpty: selector, SessionModelFallback: fallback})
		if r.SessionModelFallback != fallback {
			t.Fatalf("fallback annotation: got %v", r.SessionModelFallback)
		}
		want := map[string]ModelBinding{
			"commit-reviewer-a": {Kind: ModelLiteral, Value: "repo/model-a"},
			"commit-reviewer-b": {Kind: ModelSelector, Path: LegacySelectorDir + "/commit-reviewer-b"},
			"commit-reviewer-c": {Kind: ModelLiteral, Value: "user/model-c"},
			// A repo reset suppresses the user layer (user/model-d is NOT
			// consulted) and lands on the shipped state: seat d's own
			// non-empty legacy selector.
			"commit-reviewer-d": {Kind: ModelSelector, Path: LegacySelectorDir + "/commit-reviewer-d"},
			"commit-reviewer-e": {Kind: ModelUnresolved},
		}
		wantSrc := map[string]string{
			"commit-reviewer-a": SourceRepo, "commit-reviewer-b": SourceLegacySelector, "commit-reviewer-c": SourceUser,
			"commit-reviewer-d": SourceRepo + SourceResetSuffix, "commit-reviewer-e": SourceUnresolved,
		}
		for id, w := range want {
			s := seatOf(t, r, id)
			if s.Model != w || s.Sources.Model != wantSrc[id] {
				t.Fatalf("fallback=%v %s: model %+v[%s], want %+v[%s]", fallback, id, s.Model, s.Sources.Model, w, wantSrc[id])
			}
		}
	}
}

// TestCompileRoster_RepoModelResetSuppressesUserModel is the B1 regression.
// A repo `model: "@reset"` used to fall through to the USER-layer model
// whenever the seat's legacy selector was empty. A reset now restores the
// SHIPPED model state and never consults the user layer: the seat's own
// legacy selector when it is non-empty, otherwise unresolved (today's
// refusal, or the session-model fallback when that capability is active).
func TestCompileRoster_RepoModelResetSuppressesUserModel(t *testing.T) {
	user := mustDecl(t, SourceUser, testUserSource, `{"reviewers":{"commit-reviewer-a":{"model":"user/model-a"}}}`)
	repo := mustDecl(t, SourceRepo, testRepoSource, `{"reviewers":{"commit-reviewer-a":{"model":"@reset"}}}`)
	resetSrc := SourceRepo + SourceResetSuffix
	for _, fallback := range []bool{false, true} {
		// Empty (absent) legacy selector -> unresolved, never the user model.
		a := seatOf(t, compileOK(t, RosterInput{Mode: RosterModeInherit, User: user, Repo: repo, SessionModelFallback: fallback}), "commit-reviewer-a")
		if a.Model != (ModelBinding{Kind: ModelUnresolved}) || a.Sources.Model != resetSrc {
			t.Fatalf("fallback=%v: a repo reset with an empty selector must resolve to the shipped (unresolved) state, not the user model: %+v [%s]", fallback, a.Model, a.Sources.Model)
		}
		// Non-empty legacy selector -> that selector's binding.
		a = seatOf(t, compileOK(t, RosterInput{
			Mode: RosterModeInherit, User: user, Repo: repo, SessionModelFallback: fallback,
			LegacySelectorNonEmpty: map[string]bool{"commit-reviewer-a": true},
		}), "commit-reviewer-a")
		if a.Model != (ModelBinding{Kind: ModelSelector, Path: LegacySelectorDir + "/commit-reviewer-a"}) || a.Sources.Model != resetSrc {
			t.Fatalf("fallback=%v: a repo reset must land on the seat's own legacy selector: %+v [%s]", fallback, a.Model, a.Sources.Model)
		}
	}
	// The object spelling of the reset marker behaves identically.
	repoObj := mustDecl(t, SourceRepo, testRepoSource, `{"reviewers":{"commit-reviewer-a":{"model":{"$reset":"shipped"}}}}`)
	if a := seatOf(t, compileOK(t, RosterInput{Mode: RosterModeInherit, User: user, Repo: repoObj}), "commit-reviewer-a"); a.Model.Kind != ModelUnresolved || a.Sources.Model != resetSrc {
		t.Fatalf(`{"$reset":"shipped"} must reset like "@reset": %+v [%s]`, a.Model, a.Sources.Model)
	}
	// Control: WITHOUT the reset the user model binds.
	if a := seatOf(t, compileOK(t, RosterInput{Mode: RosterModeInherit, User: user}), "commit-reviewer-a"); a.Model != (ModelBinding{Kind: ModelLiteral, Value: "user/model-a"}) || a.Sources.Model != SourceUser {
		t.Fatalf("control: the user model must bind when the repo layer does not reset it: %+v [%s]", a.Model, a.Sources.Model)
	}
	// Control: a repo VALUE still wins over the user layer.
	repoVal := mustDecl(t, SourceRepo, testRepoSource, `{"reviewers":{"commit-reviewer-a":{"model":"repo/model-a"}}}`)
	if a := seatOf(t, compileOK(t, RosterInput{Mode: RosterModeInherit, User: user, Repo: repoVal}), "commit-reviewer-a"); a.Model != (ModelBinding{Kind: ModelLiteral, Value: "repo/model-a"}) || a.Sources.Model != SourceRepo {
		t.Fatalf("control: a repo model must win over the user layer: %+v [%s]", a.Model, a.Sources.Model)
	}
}

// TestCompileRoster_UserModelResetResolvesToShippedState pins the user-layer
// reset: the user layer is the lowest declaration layer, so its reset lands
// on the shipped state (the legacy selector, else unresolved) and is labelled
// user:reset; a repo declaration ABOVE it still wins.
func TestCompileRoster_UserModelResetResolvesToShippedState(t *testing.T) {
	user := mustDecl(t, SourceUser, testUserSource, `{"reviewers":{"commit-reviewer-a":{"model":"@reset"}}}`)
	resetSrc := SourceUser + SourceResetSuffix
	a := seatOf(t, compileOK(t, RosterInput{Mode: RosterModeInherit, User: user}), "commit-reviewer-a")
	if a.Model != (ModelBinding{Kind: ModelUnresolved}) || a.Sources.Model != resetSrc {
		t.Fatalf("a user reset with an empty selector must resolve to the shipped (unresolved) state: %+v [%s]", a.Model, a.Sources.Model)
	}
	a = seatOf(t, compileOK(t, RosterInput{Mode: RosterModeInherit, User: user, LegacySelectorNonEmpty: map[string]bool{"commit-reviewer-a": true}}), "commit-reviewer-a")
	// The legacy selector outranks the whole user layer, so it binds on its
	// own account whether the user layer holds a value or a reset.
	if a.Model != (ModelBinding{Kind: ModelSelector, Path: LegacySelectorDir + "/commit-reviewer-a"}) || a.Sources.Model != SourceLegacySelector {
		t.Fatalf("a non-empty legacy selector must outrank the user layer, reset included: %+v [%s]", a.Model, a.Sources.Model)
	}
	repo := mustDecl(t, SourceRepo, testRepoSource, `{"reviewers":{"commit-reviewer-a":{"model":"repo/model-a"}}}`)
	a = seatOf(t, compileOK(t, RosterInput{Mode: RosterModeInherit, User: user, Repo: repo}), "commit-reviewer-a")
	if a.Model != (ModelBinding{Kind: ModelLiteral, Value: "repo/model-a"}) || a.Sources.Model != SourceRepo {
		t.Fatalf("a repo model must win over a user reset: %+v [%s]", a.Model, a.Sources.Model)
	}
}

func TestCompileRoster_Modes(t *testing.T) {
	// repo-only: the user layer is not read at all.
	user := mustDecl(t, SourceUser, testUserSource, `{"reviewers":{"commit-reviewer-d":{"active":false}}}`)
	repo := mustDecl(t, SourceRepo, testRepoSource, `{"reviewers":{"commit-reviewer-c":{"role":"r3_security","lens":"security"}}}`)
	r := compileOK(t, RosterInput{Mode: RosterModeRepoOnly, Repo: repo, UserSource: testUserSource, RepoSource: testRepoSource})
	if r.Mode != RosterModeRepoOnly || r.User.Present || r.ActiveCount() != 4 {
		t.Fatalf("repo-only: mode %v user %+v active %d", r.Mode, r.User, r.ActiveCount())
	}
	compileErr(t, RosterInput{Mode: RosterModeRepoOnly, User: user, Repo: repo}, "ignored in repo-only mode")
	// disabled: an active compiler never runs in disabled mode.
	compileErr(t, RosterInput{Mode: RosterModeDisabled}, "it is bypassed when disabled or not adopted")
	compileErr(t, RosterInput{Mode: "sometimes"}, "review_roster.mode")
	if _, err := CompileRoster(RosterInput{}); err == nil {
		t.Fatalf("a compile without a shipped base must fail")
	}
}

func TestResolveRosterActivation(t *testing.T) {
	cases := []struct {
		selected, modeSet bool
		mode              RosterMode
		active            bool
		wantErr           string
	}{
		{selected: false, active: false},
		{selected: false, modeSet: true, mode: RosterModeDisabled, active: false},
		{selected: true, active: true},
		{selected: true, modeSet: true, mode: RosterModeInherit, active: true},
		{selected: true, modeSet: true, mode: RosterModeRepoOnly, active: true},
		{selected: true, modeSet: true, mode: RosterModeDisabled, wantErr: "mode is `disabled` but capability core/review-roster is selected"},
		{selected: false, modeSet: true, mode: RosterModeInherit, wantErr: "but capability core/review-roster is not selected"},
		{selected: false, modeSet: true, mode: RosterModeRepoOnly, wantErr: "but capability core/review-roster is not selected"},
	}
	for i, c := range cases {
		active, err := ResolveRosterActivation(c.selected, c.modeSet, c.mode)
		if c.wantErr == "" && (err != nil || active != c.active) {
			t.Fatalf("case %d: active=%v err=%v, want active=%v", i, active, err, c.active)
		}
		if c.wantErr != "" {
			errOf(t, "case", err, c.wantErr)
		}
	}
	for raw, want := range map[string]RosterMode{"inherit": RosterModeInherit, " repo-only ": RosterModeRepoOnly, "disabled": RosterModeDisabled} {
		if m, err := ParseRosterMode(raw); err != nil || m != want {
			t.Fatalf("ParseRosterMode(%q) = %v, %v", raw, m, err)
		}
	}
	if _, err := ParseRosterMode("enabled"); err == nil {
		t.Fatalf("an unknown mode must be rejected")
	}
}

func compileFixture(t *testing.T, repoRaw string) *CompiledRoster {
	t.Helper()
	return compileOK(t, RosterInput{
		Mode: RosterModeInherit, SessionModelFallback: true,
		User:       mustDecl(t, SourceUser, testUserSource, `{"reviewers":{"commit-reviewer-c":{"role":"r3_security"}}}`),
		Repo:       mustDecl(t, SourceRepo, testRepoSource, repoRaw),
		UserSource: testUserSource, RepoSource: testRepoSource,
	})
}

func TestCompiledRoster_ArtifactIsDeterministic(t *testing.T) {
	const a = `{"reviewers":{"commit-reviewer-sec-audit":{"model":"provider-a/model-b"},"commit-reviewer-c":{"role":"@reset"}}}`
	const b = `{"reviewers":{"commit-reviewer-c":{"role":{"$reset":"shipped"}},"commit-reviewer-sec-audit":{"model":"provider-a/model-b"}}}`
	x, err := compileFixture(t, a).MarshalArtifact()
	if err != nil {
		t.Fatalf("marshal: %v", err)
	}
	y, err := compileFixture(t, b).MarshalArtifact()
	if err != nil {
		t.Fatalf("marshal: %v", err)
	}
	if !bytes.Equal(x, y) {
		t.Fatalf("key order in the declaration files changed the artifact bytes")
	}
	if !bytes.HasSuffix(x, []byte("}\n")) || !bytes.HasPrefix(x, []byte("{\n    \"schema_version\": 2,")) {
		t.Fatalf("artifact must be 4-space indented JSON with a trailing newline: %.60q", x)
	}
}

func TestCompiledRoster_ArtifactShape(t *testing.T) {
	raw, err := compileFixture(t, `{"reviewers":{
		"commit-reviewer-d":{"active":false},
		"commit-reviewer-sec-audit":{"model":"provider-a/model-b","alias":"sec"},
		"commit-reviewer-e":{"active":true}}}`).MarshalArtifact()
	if err != nil {
		t.Fatalf("marshal: %v", err)
	}
	var doc map[string]any
	if err := json.Unmarshal(raw, &doc); err != nil {
		t.Fatalf("artifact is not JSON: %v", err)
	}
	panel := doc["panel"].(map[string]any)
	for _, banned := range []string{"class_ownership", "quorum", "escalation", "_comment"} {
		if _, ok := panel[banned]; ok {
			t.Fatalf("inert/comment key %q must never reach the artifact", banned)
		}
	}
	if strings.Contains(string(raw), "_comment") {
		t.Fatalf("comment carriers must never reach the artifact")
	}
	leafRoles := panel["leaf_roles"].(map[string]any)
	if len(leafRoles) != 6 {
		t.Fatalf("panel.leaf_roles lists every registered seat: %d", len(leafRoles))
	}
	tiers := doc["tiers"].([]any)
	premium := tiers[1].(map[string]any)
	if premium["disabled"] != false || !reflect.DeepEqual(premium["leaves"], []any{"commit-reviewer-e"}) {
		t.Fatalf("premium tier: %v", premium)
	}
	roster := doc["roster"].(map[string]any)
	if roster["schema_version"] != float64(1) || roster["compiled"] != true || roster["mode"] != "inherit" || roster["session_model_fallback"] != true || roster["active_count"] != float64(5) || roster["generalist_count"] != float64(3) {
		t.Fatalf("roster section: %v", roster)
	}
	layers := roster["layers"].(map[string]any)
	if layers["user"].(map[string]any)["present"] != true || layers["repo"].(map[string]any)["source"] != testRepoSource {
		t.Fatalf("layer provenance: %v", layers)
	}
	seats := roster["seats"].([]any)
	first := seats[0].(map[string]any)
	if first["id"] != "commit-reviewer-a" || first["declared"] != false || first["active"] != true || first["tier"] != "free" {
		t.Fatalf("seat 0: %v", first)
	}
	if src := first["sources"].(map[string]any); src["active"] != "shipped" || src["role"] != "shipped" || src["model"] != "unresolved" || src["alias"] != "" {
		t.Fatalf("seat 0 sources: %v", src)
	}
	if m := first["model"].(map[string]any); m["binding"] != "unresolved" || len(m) != 1 {
		t.Fatalf("an unresolved binding carries no value and no path: %v", m)
	}
	last := seats[len(seats)-1].(map[string]any)
	if last["id"] != "commit-reviewer-sec-audit" || last["declared"] != true || last["alias"] != "sec" || last["model"].(map[string]any)["value"] != "provider-a/model-b" {
		t.Fatalf("last seat: %v", last)
	}
	if src := last["sources"].(map[string]any); src["role"] != "default" || src["order"] != "default" || src["model"] != "repo" {
		t.Fatalf("declared slot sources: %v", src)
	}
}

// TestCompiledRoster_PreviewNamesEverySource pins the preview wording. With
// the fallback selected an unresolved seat is reported as inheriting the
// calling session's model with NO model key emitted; without it the seat is
// refused on its selector reference. The `->` suffix of every seat is the
// exact `model` binding update emits.
func TestCompiledRoster_PreviewNamesEverySource(t *testing.T) {
	p := compileFixture(t, `{"reviewers":{"commit-reviewer-b":{"order":35}}}`).Preview()
	for _, want := range []string{
		"review roster: compiled -> " + RosterArtifactRelPath,
		"mode: inherit | session-model fallback: selected (unresolved seats inherit the calling session's model)",
		"user: " + testUserSource + " (present)",
		"repo: " + testRepoSource + " (present)",
		"role=r3_security[user] lens=block_finder[shipped]",
		"order=35[repo]",
		"commit-reviewer-e (inactive[shipped], tier premium)",
		"model=unresolved (inherits the calling session's model under the session-model fallback; the review must disclose it) -> (no model key: inherits the calling session's model)",
	} {
		if !strings.Contains(p, want) {
			t.Fatalf("preview lacks %q:\n%s", want, p)
		}
	}
	if strings.Contains(p, "{file:./") {
		t.Fatalf("with the fallback selected no unresolved seat emits a selector reference:\n%s", p)
	}
	if strings.Contains(p, "refused until a model is configured") {
		t.Fatalf("with the fallback selected no unresolved seat is refused:\n%s", p)
	}
	// The `active` key is a value like the others: its contribution source
	// must be shown too (the count shorthand and explicit overrides are
	// otherwise invisible in the preview).
	countPreview := compileOK(t, RosterInput{Mode: RosterModeInherit, Repo: mustDecl(t, SourceRepo, testRepoSource, `{"count":2}`)}).Preview()
	for _, want := range []string{
		"commit-reviewer-b (active[repo:count], tier free)",
		"commit-reviewer-c (active[repo:count], tier free)",
		"commit-reviewer-a (inactive[repo:count], tier free)",
	} {
		if !strings.Contains(countPreview, want) {
			t.Fatalf("count preview lacks %q:\n%s", want, countPreview)
		}
	}
	overridePreview := compileOK(t, RosterInput{Mode: RosterModeInherit, Repo: mustDecl(t, SourceRepo, testRepoSource, `{"reviewers":{"commit-reviewer-a":{"active":false}}}`)}).Preview()
	if !strings.Contains(overridePreview, "commit-reviewer-a (inactive[repo], tier free)") || !strings.Contains(overridePreview, "commit-reviewer-b (active[shipped], tier free)") {
		t.Fatalf("override preview must name the active source:\n%s", overridePreview)
	}
	p2 := compileOK(t, RosterInput{Mode: RosterModeInherit}).Preview()
	for _, want := range []string{
		"session-model fallback: not selected",
		"unresolved (refused until a model is configured)",
		"model=unresolved (refused until a model is configured) -> {file:./" + LegacySelectorDir + "/commit-reviewer-a}",
		"user: not consulted",
	} {
		if !strings.Contains(p2, want) {
			t.Fatalf("refusal preview lacks %q:\n%s", want, p2)
		}
	}
	// repo-only: the user layer is never read; the preview must say so.
	p3 := compileOK(t, RosterInput{Mode: RosterModeRepoOnly, UserSource: testUserSource, RepoSource: testRepoSource}).Preview()
	if !strings.Contains(p3, "user: "+testUserSource+" (ignored: repo-only)") {
		t.Fatalf("repo-only preview must mark the user layer as ignored:\n%s", p3)
	}
}

func TestCompileRoster_DoesNotMutateInputs(t *testing.T) {
	repo := mustDecl(t, SourceRepo, testRepoSource, `{"count":3}`)
	compileOK(t, RosterInput{Mode: RosterModeInherit, Repo: repo})
	if repo.Count == nil || *repo.Count != 3 || len(repo.Reviewers) != 0 {
		t.Fatalf("the compiler mutated its input: %+v", repo)
	}
}

// TestCompiledRoster_EmittedModelRef pins the ONE definition of the `model`
// value a seat's agent block carries, and whether it carries one at all. A
// literal or a legacy selector always emits its reference. An UNRESOLVED seat
// depends on the session-model fallback: with it the block carries no `model`
// key (the seat inherits the calling session's model, which the review
// consumers disclose by seat); without it the block keeps today's selector
// reference, so the file-based preflight refuses the dispatch until a model
// is set and the seat can never silently run on the session's model.
func TestCompiledRoster_EmittedModelRef(t *testing.T) {
	ref := func(id string) string { return "{file:./" + LegacySelectorDir + "/" + id + "}" }
	literal := Seat{ID: "commit-reviewer-a", Model: ModelBinding{Kind: ModelLiteral, Value: "provider/model"}}
	selector := Seat{ID: "commit-reviewer-b", Model: ModelBinding{Kind: ModelSelector, Path: LegacySelectorDir + "/commit-reviewer-b"}}
	unresolvedShipped := Seat{ID: "commit-reviewer-c", Model: ModelBinding{Kind: ModelUnresolved}}
	unresolvedDeclared := Seat{ID: "commit-reviewer-sec-audit", Model: ModelBinding{Kind: ModelUnresolved}}
	cases := []struct {
		name  string
		seat  Seat
		fb    bool
		want  string
		emits bool
	}{
		{"literal model", literal, false, "provider/model", true},
		{"literal model, fallback", literal, true, "provider/model", true},
		{"non-empty legacy selector", selector, false, ref("commit-reviewer-b"), true},
		{"non-empty legacy selector, fallback", selector, true, ref("commit-reviewer-b"), true},
		{"unresolved shipped seat", unresolvedShipped, false, ref("commit-reviewer-c"), true},
		{"unresolved shipped seat, fallback", unresolvedShipped, true, "", false},
		{"unresolved declared seat", unresolvedDeclared, false, ref("commit-reviewer-sec-audit"), true},
		{"unresolved declared seat, fallback", unresolvedDeclared, true, "", false},
	}
	for _, c := range cases {
		got, emits := EmittedModelRef(c.seat, c.fb)
		if got != c.want || emits != c.emits {
			t.Errorf("%s: EmittedModelRef = (%q, %v), want (%q, %v)", c.name, got, emits, c.want, c.emits)
		}
		if emits && got == "" {
			t.Errorf("%s: an emitted reference is never empty", c.name)
		}
	}
	// An unknown binding kind must not degrade into a literal, an empty
	// model, or the session model: it falls through to the selector
	// reference (fail closed), whatever the fallback selection.
	for _, fb := range []bool{false, true} {
		if got, emits := EmittedModelRef(Seat{ID: "commit-reviewer-d", Model: ModelBinding{Kind: "something-else", Value: "provider/model"}}, fb); !emits || got != ref("commit-reviewer-d") {
			t.Errorf("fallback=%v: an unknown binding kind must fall back to the selector reference; got (%q, %v)", fb, got, emits)
		}
	}
}

// TestCompiledRoster_FallbackOmitsTheUnresolvedModelRef pins the live
// contract of the session-model fallback at the pure level: selecting it
// changes NO resolved binding (the model chain is untouched) but changes
// what an UNRESOLVED seat emits — no `model` key instead of today's selector
// reference — while every bound seat (literal or legacy selector) emits the
// same reference either way. The artifact bytes differ only in the
// session_model_fallback flag that records the selection.
func TestCompiledRoster_FallbackOmitsTheUnresolvedModelRef(t *testing.T) {
	in := RosterInput{
		Mode: RosterModeInherit,
		User: mustDecl(t, SourceUser, testUserSource, `{"reviewers":{"commit-reviewer-a":{"model":"user/model-a"}}}`),
		Repo: mustDecl(t, SourceRepo, testRepoSource, `{"reviewers":{"commit-reviewer-sec-audit":{"model":"repo/model-s"}}}`),
		// Seat b is bound by its own non-empty legacy selector; c, d and e
		// stay unresolved.
		LegacySelectorNonEmpty: map[string]bool{"commit-reviewer-b": true},
		UserSource:             testUserSource, RepoSource: testRepoSource,
	}
	off, on := in, in
	on.SessionModelFallback = true

	offRoster, onRoster := compileOK(t, off), compileOK(t, on)
	if !onRoster.SessionModelFallback || offRoster.SessionModelFallback {
		t.Fatalf("fixture guard: the rosters must record the two selections: %v / %v", offRoster.SessionModelFallback, onRoster.SessionModelFallback)
	}
	if len(onRoster.Seats) != len(offRoster.Seats) {
		t.Fatalf("the fallback must not change registration: %d vs %d seats", len(onRoster.Seats), len(offRoster.Seats))
	}
	for _, s := range onRoster.Seats {
		other := seatOf(t, offRoster, s.ID)
		if s.Model != other.Model {
			t.Errorf("seat %s: the fallback must change no RESOLVED binding: on %+v, off %+v", s.ID, s.Model, other.Model)
		}
	}
	ref := func(id string) string { return "{file:./" + LegacySelectorDir + "/" + id + "}" }
	// Bound seats emit the same reference with and without the fallback.
	for id, want := range map[string]string{
		"commit-reviewer-a":         "user/model-a",
		"commit-reviewer-b":         ref("commit-reviewer-b"),
		"commit-reviewer-sec-audit": "repo/model-s",
	} {
		for _, fb := range []bool{false, true} {
			if got, emits := EmittedModelRef(seatOf(t, onRoster, id), fb); !emits || got != want {
				t.Errorf("fallback=%v: bound seat %s must emit %q; got (%q, %v)", fb, id, want, got, emits)
			}
		}
	}
	// Unresolved seats: no `model` key with the fallback, today's selector
	// reference without it.
	for _, id := range []string{"commit-reviewer-c", "commit-reviewer-d", "commit-reviewer-e"} {
		s := seatOf(t, onRoster, id)
		if s.Model != (ModelBinding{Kind: ModelUnresolved}) {
			t.Fatalf("seat %s must stay unresolved in the resolved roster: %+v", id, s.Model)
		}
		if got, emits := EmittedModelRef(s, true); emits || got != "" {
			t.Errorf("fallback selected: seat %s must carry no model key; got (%q, %v)", id, got, emits)
		}
		if got, emits := EmittedModelRef(s, false); !emits || got != ref(id) {
			t.Errorf("fallback not selected: seat %s must keep today's selector reference; got (%q, %v)", id, got, emits)
		}
	}

	offBytes, err := offRoster.MarshalArtifact()
	if err != nil {
		t.Fatalf("marshal (fallback not selected): %v", err)
	}
	onBytes, err := onRoster.MarshalArtifact()
	if err != nil {
		t.Fatalf("marshal (fallback selected): %v", err)
	}
	if bytes.Equal(onBytes, offBytes) {
		t.Fatalf("fixture guard: the artifact must record the fallback selection")
	}
	const flag = `"session_model_fallback": `
	if !bytes.Contains(onBytes, []byte(flag+"true")) || !bytes.Contains(offBytes, []byte(flag+"false")) {
		t.Fatalf("both artifacts must carry the session_model_fallback flag")
	}
	// Flip the ONE recording flag: the remaining bytes must be identical,
	// i.e. the selection changed nothing else in the artifact (no tier, no
	// seat, no model BINDING — the consumers derive the omitted key from
	// binding=unresolved plus this flag).
	if got := strings.Replace(string(onBytes), flag+"true", flag+"false", 1); got != string(offBytes) {
		t.Fatalf("the session_model_fallback flag must be the ONLY difference between the two artifacts")
	}
}

// TestCompiledRoster_ArtifactOmitsTiersWithoutActiveLeaves pins the
// artifact's tier list: a tier with no active seat is left out entirely
// instead of being emitted with an empty `leaves` array, which the reference
// loader (tier_cascade.py, CascadeConfig.from_dict) rejects ("has no
// leaves"). The default roster therefore carries only the free tier, and
// activating seat e brings the premium tier back — the omission follows
// membership, not the tier's name. The in-memory CompiledRoster keeps every
// tier with its Disabled flag.
func TestCompiledRoster_ArtifactOmitsTiersWithoutActiveLeaves(t *testing.T) {
	tierNames := func(raw []byte) []string {
		t.Helper()
		var doc struct {
			Tiers []struct {
				Name   string   `json:"name"`
				Leaves []string `json:"leaves"`
			} `json:"tiers"`
		}
		if err := json.Unmarshal(raw, &doc); err != nil {
			t.Fatalf("artifact is not JSON: %v", err)
		}
		if len(doc.Tiers) == 0 {
			t.Fatalf("the artifact must keep at least one tier")
		}
		names := []string{}
		for _, tier := range doc.Tiers {
			if len(tier.Leaves) == 0 {
				t.Errorf("an emitted tier must carry at least one leaf (the reference loader rejects an empty tier): %q", tier.Name)
			}
			names = append(names, tier.Name)
		}
		return names
	}

	// Default roster: seat e, the only premium leaf, is inactive.
	r := compileOK(t, RosterInput{Mode: RosterModeInherit})
	if len(r.Tiers) != 2 || !r.Tiers[1].Disabled || len(r.Tiers[1].Leaves) != 0 {
		t.Fatalf("fixture guard: the in-memory roster must keep the empty premium tier: %+v", r.Tiers)
	}
	raw, err := r.MarshalArtifact()
	if err != nil {
		t.Fatalf("marshal: %v", err)
	}
	if got := tierNames(raw); !reflect.DeepEqual(got, []string{"free"}) {
		t.Fatalf("the default artifact must carry only the free tier; got %v", got)
	}
	// Activating seat e brings the premium tier back.
	raw, err = compileOK(t, RosterInput{Mode: RosterModeInherit, Repo: mustDecl(t, SourceRepo, testRepoSource, `{"reviewers":{"commit-reviewer-e":{"active":true}}}`)}).MarshalArtifact()
	if err != nil {
		t.Fatalf("marshal: %v", err)
	}
	if got := tierNames(raw); !reflect.DeepEqual(got, []string{"free", "premium"}) {
		t.Fatalf("an activated premium tier must be emitted; got %v", got)
	}
}
