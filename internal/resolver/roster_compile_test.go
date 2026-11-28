package resolver

import (
	"reflect"
	"strconv"
	"strings"
	"testing"
)

func compileOK(t *testing.T, in RosterInput) *CompiledRoster {
	t.Helper()
	in.Base = loadShippedBase(t)
	r, err := CompileRoster(in)
	if err != nil {
		t.Fatalf("CompileRoster: unexpected error: %v", err)
	}
	return r
}

func compileErr(t *testing.T, in RosterInput, wantSub ...string) string {
	t.Helper()
	in.Base = loadShippedBase(t)
	r, err := CompileRoster(in)
	if err == nil {
		t.Fatalf("CompileRoster: expected an error, got roster %+v", r.Seats)
	}
	for _, want := range wantSub {
		if !strings.Contains(err.Error(), want) {
			t.Fatalf("CompileRoster: error %q does not mention %q", err.Error(), want)
		}
	}
	return err.Error()
}

func seatOf(t *testing.T, r *CompiledRoster, id string) Seat {
	t.Helper()
	s, ok := r.Seat(id)
	if !ok {
		t.Fatalf("seat %q not registered (registered: %v)", id, r.RegisteredIDs())
	}
	return *s
}

func ids(seats []Seat) []string {
	out := make([]string, 0, len(seats))
	for _, s := range seats {
		out = append(out, s.ID)
	}
	return out
}

func TestCompileRoster_NoDeclarations_EqualsShipped(t *testing.T) {
	r := compileOK(t, RosterInput{Mode: RosterModeInherit, UserSource: testUserSource, RepoSource: testRepoSource})
	if got := ids(r.Seats); !reflect.DeepEqual(got, []string{"commit-reviewer-a", "commit-reviewer-b", "commit-reviewer-c", "commit-reviewer-d", "commit-reviewer-e"}) {
		t.Fatalf("registered seats: %v", got)
	}
	if got := r.ActiveIDs(); !reflect.DeepEqual(got, []string{"commit-reviewer-a", "commit-reviewer-b", "commit-reviewer-c", "commit-reviewer-d"}) {
		t.Fatalf("active seats: %v", got)
	}
	for i, s := range r.Seats {
		if want := (i + 1) * 10; s.Order != want || s.Sources.Order != SourceShipped {
			t.Fatalf("%s: order %d[%s], want %d[shipped]", s.ID, s.Order, s.Sources.Order, want)
		}
	}
	a := seatOf(t, r, "commit-reviewer-a")
	if a.Role != "r2_contract_data" || a.Lens != "contract_data" || a.Sources.Role != SourceShipped || a.Sources.Lens != SourceShipped {
		t.Fatalf("seat a: %+v", a)
	}
	if a.Model.Kind != ModelUnresolved || a.Sources.Model != SourceUnresolved || a.Sources.Alias != "" {
		t.Fatalf("seat a model/alias: %+v", a)
	}
	e := seatOf(t, r, "commit-reviewer-e")
	if e.Active || e.Tier != "premium" || e.Sources.Active != SourceShipped {
		t.Fatalf("seat e: %+v", e)
	}
	if len(r.Tiers) != 2 || !reflect.DeepEqual(r.Tiers[0].Leaves, r.ActiveIDs()) || !r.Tiers[1].Disabled || len(r.Tiers[1].Leaves) != 0 {
		t.Fatalf("tiers: %+v", r.Tiers)
	}
	if r.User.Present || r.Repo.Present {
		t.Fatalf("no layer was supplied: %+v / %+v", r.User, r.Repo)
	}
}

func TestCompileRoster_OmissionInheritsAndTwoLayersContributeDistinctKeys(t *testing.T) {
	// The user layer changes seat a's role; the repo layer changes the SAME
	// seat's lens. Each key is sourced from its own layer and every other key
	// keeps its shipped value.
	user := mustDecl(t, SourceUser, testUserSource, `{"reviewers":{"commit-reviewer-a":{"role":"r3_security"}}}`)
	repo := mustDecl(t, SourceRepo, testRepoSource, `{"reviewers":{"commit-reviewer-a":{"lens":"security"},"commit-reviewer-b":{"order":35}}}`)
	r := compileOK(t, RosterInput{Mode: RosterModeInherit, User: user, Repo: repo, UserSource: testUserSource, RepoSource: testRepoSource})
	a := seatOf(t, r, "commit-reviewer-a")
	if a.Role != "r3_security" || a.Sources.Role != SourceUser || a.Lens != "security" || a.Sources.Lens != SourceRepo {
		t.Fatalf("seat a: %+v", a)
	}
	if a.Sources.Active != SourceShipped || a.Sources.Order != SourceShipped {
		t.Fatalf("seat a untouched keys must inherit: %+v", a.Sources)
	}
	b := seatOf(t, r, "commit-reviewer-b")
	if b.Order != 35 || b.Sources.Order != SourceRepo || b.Role != "r1_redundant" || b.Sources.Role != SourceShipped {
		t.Fatalf("seat b: %+v", b)
	}
	if c := seatOf(t, r, "commit-reviewer-c"); c.Sources != (SeatSources{Active: SourceShipped, Role: SourceShipped, Lens: SourceShipped, Order: SourceShipped, Model: SourceUnresolved}) {
		t.Fatalf("seat c must be fully shipped: %+v", c.Sources)
	}
	if !r.User.Present || !r.Repo.Present {
		t.Fatalf("both layers were read: %+v / %+v", r.User, r.Repo)
	}
}

func TestCompileRoster_PerKeyPrecedenceAndTypedReset(t *testing.T) {
	user := mustDecl(t, SourceUser, testUserSource, `{"reviewers":{"commit-reviewer-c":{"role":"r3_security","lens":"security"}}}`)
	repo := mustDecl(t, SourceRepo, testRepoSource, `{"reviewers":{"commit-reviewer-c":{"role":"@reset","lens":{"$reset":"shipped"},"active":false}}}`)
	r := compileOK(t, RosterInput{Mode: RosterModeInherit, User: user, Repo: repo})
	c := seatOf(t, r, "commit-reviewer-c")
	if c.Role != "r1_redundant" || c.Sources.Role != SourceRepo+SourceResetSuffix {
		t.Fatalf("role must revert to shipped via the reset marker: %+v", c)
	}
	if c.Lens != "block_finder" || c.Sources.Lens != SourceRepo+SourceResetSuffix {
		t.Fatalf("lens must revert to shipped via the object reset marker: %+v", c)
	}
	if c.Active || c.Sources.Active != SourceRepo {
		t.Fatalf("active: %+v", c)
	}
}

func TestCompileRoster_ResetOnDeclaredSlotIsAnError(t *testing.T) {
	for _, key := range []string{"active", "role", "lens", "order", "alias", "model"} {
		repo := mustDecl(t, SourceRepo, testRepoSource, `{"reviewers":{"commit-reviewer-sec-audit":{"`+key+`":"@reset"}}}`)
		compileErr(t, RosterInput{Mode: RosterModeInherit, Repo: repo}, "commit-reviewer-sec-audit", "reset marker on a declared slot")
	}
}

// TestCompileRoster_ResetSkipsLowerLayersForEveryKey pins the generic rule B1
// named ("the same for every other key"): a reset at one layer DISCARDS every
// lower layer's declaration of that key and restores the shipped value, and
// only a HIGHER layer may set a value on top of the reset.
func TestCompileRoster_ResetSkipsLowerLayersForEveryKey(t *testing.T) {
	user := mustDecl(t, SourceUser, testUserSource, `{"reviewers":{"commit-reviewer-c":{
		"role":"r3_security","lens":"security","order":5,"alias":"user-alias","active":false}}}`)
	repo := mustDecl(t, SourceRepo, testRepoSource, `{"reviewers":{"commit-reviewer-c":{
		"role":"@reset","lens":"@reset","order":"@reset","alias":"@reset","active":"@reset"}}}`)
	// A repo reset discards the user layer's values for all five keys.
	c := seatOf(t, compileOK(t, RosterInput{Mode: RosterModeInherit, User: user, Repo: repo}), "commit-reviewer-c")
	reset := SourceRepo + SourceResetSuffix
	want := Seat{
		ID: "commit-reviewer-c", Active: true, Tier: "free", Role: DefaultRole, Lens: DefaultLens, Order: 30,
		Model:   ModelBinding{Kind: ModelUnresolved},
		Sources: SeatSources{Active: reset, Role: reset, Lens: reset, Order: reset, Alias: reset, Model: SourceUnresolved},
	}
	if c != want {
		t.Fatalf("a repo reset must restore every shipped value of seat c: got %+v, want %+v", c, want)
	}
	// A repo VALUE on top of a user reset still wins.
	userReset := mustDecl(t, SourceUser, testUserSource, `{"reviewers":{"commit-reviewer-c":{"role":"@reset"}}}`)
	repoVal := mustDecl(t, SourceRepo, testRepoSource, `{"reviewers":{"commit-reviewer-c":{"role":"r3_security","lens":"security"}}}`)
	c = seatOf(t, compileOK(t, RosterInput{Mode: RosterModeInherit, User: userReset, Repo: repoVal}), "commit-reviewer-c")
	if c.Role != "r3_security" || c.Sources.Role != SourceRepo || c.Lens != "security" {
		t.Fatalf("a repo role must win over a user reset: %+v", c)
	}
	// A user reset alone restores the shipped value.
	c = seatOf(t, compileOK(t, RosterInput{Mode: RosterModeInherit, User: userReset}), "commit-reviewer-c")
	if c.Role != DefaultRole || c.Sources.Role != SourceUser+SourceResetSuffix || c.Lens != DefaultLens {
		t.Fatalf("a user reset must restore the shipped role: %+v", c)
	}
}

// TestCompileRoster_ActiveSeatsMayShareLastIDSegment is the N10 lift. Review
// consumers attribute a seat by its FULL agent ID, so two ACTIVE seats that
// share a last hyphen segment (distinct full ids) compile and are registered
// as two independently addressable seats. The compiler used to fail closed
// on this pair because the reference cascade keyed a leaf on that segment.
func TestCompileRoster_ActiveSeatsMayShareLastIDSegment(t *testing.T) {
	// Seats c and d are deactivated so the pair cannot trip the active-count
	// fence: 4 active, 3 generalists.
	const decl = `{"reviewers":{
		"commit-reviewer-c":{"active":false},"commit-reviewer-d":{"active":false},
		"commit-reviewer-sec-audit":{},"commit-reviewer-perf-audit":{}}}`
	for _, fallback := range []bool{false, true} {
		r := compileOK(t, RosterInput{Mode: RosterModeInherit, Repo: mustDecl(t, SourceRepo, testRepoSource, decl), SessionModelFallback: fallback})
		sec, perf := seatOf(t, r, "commit-reviewer-sec-audit"), seatOf(t, r, "commit-reviewer-perf-audit")
		// Each full ID resolves to its OWN seat: identity is never derived
		// from the shared "audit" segment.
		if !sec.Declared || !perf.Declared || !sec.Active || !perf.Active {
			t.Fatalf("fallback=%v: both declared seats must be active: %+v / %+v", fallback, sec, perf)
		}
		if sec == perf {
			t.Fatalf("the shared last segment collapsed two seats into one")
		}
		if got := r.ActiveIDs(); !reflect.DeepEqual(got, []string{"commit-reviewer-a", "commit-reviewer-b", "commit-reviewer-perf-audit", "commit-reviewer-sec-audit"}) {
			t.Fatalf("fallback=%v: active seats in (order, full ID) rank: %v", fallback, got)
		}
		if !reflect.DeepEqual(r.Tiers[0].Leaves, r.ActiveIDs()) {
			t.Fatalf("the tier must list both FULL ids: %v", r.Tiers[0].Leaves)
		}
		if got := r.DeclaredIDs(); !reflect.DeepEqual(got, []string{"commit-reviewer-perf-audit", "commit-reviewer-sec-audit"}) {
			t.Fatalf("declared ids: %v", got)
		}
		// The artifact carries the full ids wherever a consumer reads a seat.
		raw, err := r.MarshalArtifact()
		if err != nil {
			t.Fatalf("marshal: %v", err)
		}
		for _, id := range []string{"commit-reviewer-sec-audit", "commit-reviewer-perf-audit"} {
			if !strings.Contains(string(raw), `"`+id+`"`) {
				t.Fatalf("the artifact must name the full id %q", id)
			}
		}
	}
	// The other pair the stopgap used to reject: a declared seat whose last
	// segment equals a SHIPPED seat's single-letter segment.
	r := compileOK(t, RosterInput{Mode: RosterModeInherit, Repo: mustDecl(t, SourceRepo, testRepoSource, `{"reviewers":{
		"commit-reviewer-c":{"active":false},"commit-reviewer-d":{"active":false},"commit-reviewer-x-a":{}}}`)})
	if got := r.ActiveIDs(); !reflect.DeepEqual(got, []string{"commit-reviewer-a", "commit-reviewer-b", "commit-reviewer-x-a"}) {
		t.Fatalf("a declared seat may share a shipped seat's last segment: %v", got)
	}
	if a, x := seatOf(t, r, "commit-reviewer-a"), seatOf(t, r, "commit-reviewer-x-a"); a.Declared || !x.Declared || a.Role != "r2_contract_data" || x.Role != DefaultRole {
		t.Fatalf("each seat keeps its own resolved values: %+v / %+v", a, x)
	}
	// The capacity fences still apply to the pair on their own account.
	compileErr(t, RosterInput{Mode: RosterModeInherit, Repo: mustDecl(t, SourceRepo, testRepoSource,
		`{"reviewers":{"commit-reviewer-sec-audit":{},"commit-reviewer-perf-audit":{}}}`)},
		"6 active reviewer seat(s); the active count must stay in [2, 5]")
}

func TestCompileRoster_ActiveFalseSuppressesInheritedMembership(t *testing.T) {
	repo := mustDecl(t, SourceRepo, testRepoSource, `{"reviewers":{"commit-reviewer-d":{"active":false}}}`)
	r := compileOK(t, RosterInput{Mode: RosterModeInherit, Repo: repo})
	if got := r.ActiveIDs(); !reflect.DeepEqual(got, []string{"commit-reviewer-a", "commit-reviewer-b", "commit-reviewer-c"}) {
		t.Fatalf("active seats: %v", got)
	}
	if len(r.RegisteredIDs()) != 5 {
		t.Fatalf("an inactive seat stays registered: %v", r.RegisteredIDs())
	}
	if !reflect.DeepEqual(r.Tiers[0].Leaves, r.ActiveIDs()) {
		t.Fatalf("tier leaves list active seats only: %v", r.Tiers[0].Leaves)
	}
	// A higher layer may re-activate what a lower layer suppressed.
	user := mustDecl(t, SourceUser, testUserSource, `{"reviewers":{"commit-reviewer-d":{"active":false}}}`)
	repo2 := mustDecl(t, SourceRepo, testRepoSource, `{"reviewers":{"commit-reviewer-d":{"active":true}}}`)
	r2 := compileOK(t, RosterInput{Mode: RosterModeInherit, User: user, Repo: repo2})
	if d := seatOf(t, r2, "commit-reviewer-d"); !d.Active || d.Sources.Active != SourceRepo {
		t.Fatalf("seat d: %+v", d)
	}
}

func TestCompileRoster_ActiveTrueEnablesThePremiumTier(t *testing.T) {
	repo := mustDecl(t, SourceRepo, testRepoSource, `{"reviewers":{"commit-reviewer-e":{"active":true}}}`)
	r := compileOK(t, RosterInput{Mode: RosterModeInherit, Repo: repo})
	if r.ActiveCount() != 5 || r.Tiers[1].Disabled || !reflect.DeepEqual(r.Tiers[1].Leaves, []string{"commit-reviewer-e"}) {
		t.Fatalf("premium tier: %+v (active=%d)", r.Tiers[1], r.ActiveCount())
	}
}

func TestCompileRoster_ModelNeverActivatesAndAliasIsDisplayOnly(t *testing.T) {
	repo := mustDecl(t, SourceRepo, testRepoSource, `{"reviewers":{
		"commit-reviewer-e":{"model":"provider-x/model-y"},
		"commit-reviewer-a":{"alias":"contract-seat"}}}`)
	r := compileOK(t, RosterInput{Mode: RosterModeInherit, Repo: repo})
	if e := seatOf(t, r, "commit-reviewer-e"); e.Active || e.Sources.Active != SourceShipped || e.Model.Kind != ModelLiteral || e.Model.Value != "provider-x/model-y" || e.Sources.Model != SourceRepo {
		t.Fatalf("a model selection must not activate a seat: %+v", e)
	}
	a := seatOf(t, r, "commit-reviewer-a")
	if a.Alias != "contract-seat" || a.Sources.Alias != SourceRepo {
		t.Fatalf("alias: %+v", a)
	}
	if got := ids(r.Seats); got[0] != "commit-reviewer-a" || r.Tiers[0].Leaves[0] != "commit-reviewer-a" {
		t.Fatalf("an alias must never change identity: %v", got)
	}
}

func TestCompileRoster_NumericOrderWithFullIDTieBreak(t *testing.T) {
	r := compileOK(t, RosterInput{Mode: RosterModeInherit, Repo: mustDecl(t, SourceRepo, testRepoSource,
		`{"reviewers":{"commit-reviewer-c":{"order":20}}}`)})
	if got := r.ActiveIDs(); !reflect.DeepEqual(got, []string{"commit-reviewer-a", "commit-reviewer-b", "commit-reviewer-c", "commit-reviewer-d"}) {
		t.Fatalf("order 20 ties with seat b; the full ID breaks the tie: %v", got)
	}
	r = compileOK(t, RosterInput{Mode: RosterModeInherit, Repo: mustDecl(t, SourceRepo, testRepoSource,
		`{"reviewers":{"commit-reviewer-b":{"order":30},"commit-reviewer-c":{"order":20}}}`)})
	if got := r.ActiveIDs(); !reflect.DeepEqual(got, []string{"commit-reviewer-a", "commit-reviewer-c", "commit-reviewer-b", "commit-reviewer-d"}) {
		t.Fatalf("numeric order outranks base order: %v", got)
	}
}

func TestCompileRoster_CountShorthand(t *testing.T) {
	want := map[int][]string{
		2: {"commit-reviewer-b", "commit-reviewer-c"},
		3: {"commit-reviewer-a", "commit-reviewer-b", "commit-reviewer-c"},
		4: {"commit-reviewer-a", "commit-reviewer-b", "commit-reviewer-c", "commit-reviewer-d"},
		5: {"commit-reviewer-a", "commit-reviewer-b", "commit-reviewer-c", "commit-reviewer-d", "commit-reviewer-e"},
	}
	for n, active := range want {
		r := compileOK(t, RosterInput{Mode: RosterModeInherit, Repo: mustDecl(t, SourceRepo, testRepoSource, `{"count":`+strconv.Itoa(n)+`}`)})
		if !reflect.DeepEqual(r.ActiveIDs(), active) {
			t.Fatalf("count %d: active %v, want %v", n, r.ActiveIDs(), active)
		}
		for _, s := range r.Seats {
			if s.Sources.Active != SourceRepo+SourceCountSuffix || s.Sources.Role != SourceShipped {
				t.Fatalf("count %d: %s sources %+v", n, s.ID, s.Sources)
			}
		}
		if len(r.RegisteredIDs()) != 5 || len(r.Tiers) != 2 {
			t.Fatalf("count %d changes membership only: %v", n, r.RegisteredIDs())
		}
	}
}

func TestCompileRoster_CountRejectsExplicitActivationInAnyLayer(t *testing.T) {
	repoCount := mustDecl(t, SourceRepo, testRepoSource, `{"count":3}`)
	userCount := mustDecl(t, SourceUser, testUserSource, `{"count":3}`)
	const activate = `{"reviewers":{"commit-reviewer-e":{"active":true}}}`
	const deactivate = `{"reviewers":{"commit-reviewer-a":{"active":false}}}`
	compileErr(t, RosterInput{Mode: RosterModeInherit, User: mustDecl(t, SourceUser, testUserSource, activate), Repo: repoCount},
		`reviewers["commit-reviewer-e"].active cannot be combined with the count shorthand declared in the repo layer`)
	compileErr(t, RosterInput{Mode: RosterModeInherit, User: userCount, Repo: mustDecl(t, SourceRepo, testRepoSource, deactivate)},
		`reviewers["commit-reviewer-a"].active cannot be combined with the count shorthand declared in the user layer`)
	compileErr(t, RosterInput{Mode: RosterModeInherit, Repo: mustDecl(t, SourceRepo, testRepoSource, `{"count":3,"reviewers":{"commit-reviewer-b":{"active":true}}}`)},
		"cannot be combined with the count shorthand")
}

func TestCompileRoster_CountRejectsDeclaredSlots(t *testing.T) {
	const slot = `{"reviewers":{"commit-reviewer-sec-audit":{"alias":"s"}}}`
	compileErr(t, RosterInput{Mode: RosterModeInherit, Repo: mustDecl(t, SourceRepo, testRepoSource, `{"count":3,"reviewers":{"commit-reviewer-sec-audit":{}}}`)},
		`declared slot "commit-reviewer-sec-audit" cannot be combined with the count shorthand`)
	compileErr(t, RosterInput{Mode: RosterModeInherit, User: mustDecl(t, SourceUser, testUserSource, slot), Repo: mustDecl(t, SourceRepo, testRepoSource, `{"count":3}`)},
		"the count applies to shipped seats only")
}

func TestCompileRoster_DeclaredSlotRegistersAGenuineAgentID(t *testing.T) {
	repo := mustDecl(t, SourceRepo, testRepoSource, `{"reviewers":{
		"commit-reviewer-sec-audit":{"model":"provider-a/model-b"},
		"commit-reviewer-perf-lens":{"active":false}}}`)
	r := compileOK(t, RosterInput{Mode: RosterModeInherit, Repo: repo, IsKnownAgent: func(string) bool { return false }})
	if got := r.DeclaredIDs(); !reflect.DeepEqual(got, []string{"commit-reviewer-perf-lens", "commit-reviewer-sec-audit"}) {
		t.Fatalf("declared IDs: %v", got)
	}
	if got := r.RegisteredIDs(); len(got) != 7 || got[5] != "commit-reviewer-perf-lens" || got[6] != "commit-reviewer-sec-audit" {
		t.Fatalf("registered IDs: %v", got)
	}
	s := seatOf(t, r, "commit-reviewer-sec-audit")
	want := SeatSources{Active: SourceDefault, Role: SourceDefault, Lens: SourceDefault, Order: SourceDefault, Model: SourceRepo}
	if !s.Declared || !s.Active || s.Tier != "free" || s.Role != DefaultRole || s.Lens != DefaultLens || s.Order != DefaultDeclaredOrder || s.Sources != want {
		t.Fatalf("declared slot: %+v sources %+v", s, s.Sources)
	}
	if got := r.ActiveIDs(); !reflect.DeepEqual(got, []string{"commit-reviewer-a", "commit-reviewer-b", "commit-reviewer-c", "commit-reviewer-d", "commit-reviewer-sec-audit"}) {
		t.Fatalf("a declared slot sorts after the shipped pool: %v", got)
	}
	p := seatOf(t, r, "commit-reviewer-perf-lens")
	if p.Active || p.Sources.Active != SourceRepo {
		t.Fatalf("an inactive declared slot stays registered: %+v", p)
	}
}

func TestCompileRoster_DeclaredSlotCollisionWithKnownAgentIsRejected(t *testing.T) {
	repo := mustDecl(t, SourceRepo, testRepoSource, `{"reviewers":{"commit-reviewer-sec-audit":{}}}`)
	compileErr(t, RosterInput{Mode: RosterModeInherit, Repo: repo, IsKnownAgent: func(id string) bool { return id == "commit-reviewer-sec-audit" }},
		`collides with an agent ID already known to the harness`)
}

func TestCompileRoster_PanelFences(t *testing.T) {
	const two = `{"reviewers":{
		"commit-reviewer-d":{"active":false},
		"commit-reviewer-sec-audit":{},"commit-reviewer-perf-lens":{},"commit-reviewer-docs":{}}}`
	compileErr(t, RosterInput{Mode: RosterModeInherit, Repo: mustDecl(t, SourceRepo, testRepoSource, two)},
		"6 active reviewer seat(s); the active count must stay in [2, 5]")
	compileErr(t, RosterInput{Mode: RosterModeInherit, Repo: mustDecl(t, SourceRepo, testRepoSource,
		`{"reviewers":{"commit-reviewer-b":{"active":false},"commit-reviewer-c":{"active":false},"commit-reviewer-d":{"active":false}}}`)},
		"1 active reviewer seat(s)")
	compileErr(t, RosterInput{Mode: RosterModeInherit, Repo: mustDecl(t, SourceRepo, testRepoSource,
		`{"reviewers":{"commit-reviewer-b":{"role":"r3_security"},"commit-reviewer-c":{"role":"r3_security","lens":"security"}}}`)},
		"only 1 active generalist seat(s)")
	// Deactivating one generalist keeps the floor: b and d remain.
	r := compileOK(t, RosterInput{Mode: RosterModeInherit, Repo: mustDecl(t, SourceRepo, testRepoSource, `{"reviewers":{"commit-reviewer-c":{"active":false}}}`)})
	if r.GeneralistCount() != 2 || r.ActiveCount() != 3 {
		t.Fatalf("counts: %d generalists of %d active", r.GeneralistCount(), r.ActiveCount())
	}
	// The backup role is a generalist too.
	r = compileOK(t, RosterInput{Mode: RosterModeInherit, Repo: mustDecl(t, SourceRepo, testRepoSource,
		`{"reviewers":{"commit-reviewer-b":{"role":"r1_backup_secondary"},"commit-reviewer-c":{"role":"r3_security","lens":"security"}}}`)})
	if r.GeneralistCount() != 2 {
		t.Fatalf("backup role must count as generalist: %d", r.GeneralistCount())
	}
}

func TestCompileRoster_RoleAndLensMustBeAdmitted(t *testing.T) {
	compileErr(t, RosterInput{Mode: RosterModeInherit, Repo: mustDecl(t, SourceRepo, testRepoSource, `{"reviewers":{"commit-reviewer-b":{"role":"r9_ghost"}}}`)},
		`role "r9_ghost" is not an admitted role (admitted: r1_backup_secondary, r1_redundant, r2_contract_data, r3_security, r4_blind_spot)`)
	compileErr(t, RosterInput{Mode: RosterModeInherit, Repo: mustDecl(t, SourceRepo, testRepoSource, `{"reviewers":{"commit-reviewer-b":{"lens":"nope"}}}`)},
		`lens "nope" is not an admitted lens`)
}
