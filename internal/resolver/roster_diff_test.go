package resolver

import (
	"bytes"
	"encoding"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"testing"

	corpus "github.com/vhqtvn/vh-agent-harness"
)

// TestParseRosterArtifact_RoundTrip pins that the exported artifact types carry
// exactly the bytes MarshalArtifact writes: parse, re-marshal, byte-compare.
// doctor reads the APPLIED roster back through these types, so any field the
// round trip lost would silently blur an applied-vs-desired comparison.
func TestParseRosterArtifact_RoundTrip(t *testing.T) {
	r := compileOK(t, RosterInput{
		Mode: RosterModeInherit, SessionModelFallback: true,
		User:       mustDecl(t, SourceUser, testUserSource, `{"reviewers":{"commit-reviewer-a":{"model":"m-user"}}}`),
		Repo:       mustDecl(t, SourceRepo, testRepoSource, `{"reviewers":{"commit-reviewer-sec-audit":{"role":"r3_security"}}}`),
		UserSource: testUserSource, RepoSource: testRepoSource,
	})
	raw, err := r.MarshalArtifact()
	if err != nil {
		t.Fatalf("MarshalArtifact: %v", err)
	}
	a, err := ParseRosterArtifact(raw)
	if err != nil {
		t.Fatalf("ParseRosterArtifact(compiled): %v", err)
	}
	if !a.Roster.Compiled || a.Roster.SchemaVersion != rosterSectionSchemaVersion {
		t.Fatalf("a compiled artifact must parse as compiled at section version %d: %+v", rosterSectionSchemaVersion, a.Roster)
	}
	if a.Roster.Mode != string(RosterModeInherit) || !a.Roster.SessionModelFallback {
		t.Errorf("mode/fallback must survive the round trip: %+v", a.Roster)
	}
	again, err := json.MarshalIndent(a, "", "    ")
	if err != nil {
		t.Fatalf("re-marshal: %v", err)
	}
	if !bytes.Equal(append(again, '\n'), raw) {
		t.Errorf("the exported artifact types must re-marshal to the exact bytes:\n got %s\nwant %s", again, raw)
	}
	// declared_by is emitted for a declared seat and absent for a shipped one.
	if !bytes.Contains(raw, []byte(`"declared_by": "repo"`)) {
		t.Errorf("the artifact must record declared_by for the repo-declared seat:\n%s", raw)
	}
	if strings.Count(string(raw), `"declared_by"`) != 1 {
		t.Errorf("declared_by must be emitted once (the declared seat only; omitempty for shipped seats): %d occurrences", strings.Count(string(raw), `"declared_by"`))
	}
}

// TestParseRosterArtifact_FailsClosed pins the unreadable-artifact boundary
// the way the loader's _read_compiled_roster draws it: a review consumer
// must never dispatch a file that is not a well-formed roster document, so
// the reader rejects it instead of reading it as "empty". The two Go-only
// guards (the roster section's schema version) live here too.
func TestParseRosterArtifact_FailsClosed(t *testing.T) {
	raw := artifactBytes(t, plainRoster())
	edit := func(mutate func(doc map[string]any)) []byte {
		t.Helper()
		return marshalRosterDoc(t, rosterDocOf(t, raw, mutate))
	}
	for _, tc := range []struct{ name, raw, want string }{
		{"not json", `{not json`, "not valid JSON"},
		{"null root", `null`, "must hold a JSON object"},
		{"not an object", `[]`, "must hold a JSON object"},
		{"no roster section", `{"schema_version": 2, "tiers": []}`, "has no `roster` section"},
		{"roster section not an object", `{"schema_version": 2, "roster": []}`, "has no `roster` section"},
		{"compiled with no seat", string(edit(func(doc map[string]any) {
			rosterOf(doc)["seats"] = []any{}
		})), "names no seat"},
		{"unknown section version", string(edit(func(doc map[string]any) {
			rosterOf(doc)["schema_version"] = 2
		})), "carries roster.schema_version 2 but this binary reads version 1"},
		{"uncompiled copy at another section version", `{"roster":{"schema_version":2,"compiled":false}}`, "carries roster.schema_version 2 but this binary reads version 1"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			a, err := ParseRosterArtifact([]byte(tc.raw))
			if err == nil {
				t.Fatalf("ParseRosterArtifact must fail closed on %s, got %+v", tc.name, a)
			}
			if !strings.Contains(err.Error(), tc.want) {
				t.Errorf("error %q must mention %q", err.Error(), tc.want)
			}
		})
	}
}

// TestParseRosterArtifact_EnforcesTheLoaderContract is the reader half of
// the R5 regression. The Go reader used to accept a seat the reference
// loader (tier_cascade.py _parse_compiled_roster) refuses before a dispatch,
// so `guide` treated an artifact no review could run on as covered. The
// reader now enforces the same contract with an error that names the seat
// and the field.
func TestParseRosterArtifact_EnforcesTheLoaderContract(t *testing.T) {
	r := compileOK(t, RosterInput{Mode: RosterModeInherit, UserSource: testUserSource, RepoSource: testRepoSource})
	raw, err := r.MarshalArtifact()
	if err != nil {
		t.Fatalf("MarshalArtifact: %v", err)
	}
	if _, err := ParseRosterArtifact(raw); err != nil {
		t.Fatalf("fixture guard: the compiled artifact must parse: %v", err)
	}

	// edit re-renders the artifact after one hand edit of its document.
	edit := func(mutate func(doc map[string]any)) []byte {
		t.Helper()
		var doc map[string]any
		if err := json.Unmarshal(raw, &doc); err != nil {
			t.Fatalf("artifact is not JSON: %v", err)
		}
		mutate(doc)
		out, err := json.MarshalIndent(doc, "", "    ")
		if err != nil {
			t.Fatalf("re-marshal: %v", err)
		}
		return append(out, '\n')
	}
	seats := func(doc map[string]any) []any {
		return doc["roster"].(map[string]any)["seats"].([]any)
	}
	seat := func(doc map[string]any, id string) map[string]any {
		for _, s := range seats(doc) {
			if m := s.(map[string]any); m["id"] == id {
				return m
			}
		}
		t.Fatalf("seat %q not in the artifact", id)
		return nil
	}

	for _, tc := range []struct {
		name string
		want []string
		do   func(doc map[string]any)
	}{
		{
			name: "empty literal value",
			want: []string{`seat "commit-reviewer-a" has a literal binding without a model value`},
			do: func(doc map[string]any) {
				seat(doc, "commit-reviewer-a")["model"] = map[string]any{"binding": ModelLiteral, "value": ""}
			},
		},
		{
			name: "duplicate seat id",
			want: []string{`seat "commit-reviewer-a" is listed more than once`},
			do: func(doc map[string]any) {
				roster := doc["roster"].(map[string]any)
				dup := map[string]any{}
				for k, v := range seat(doc, "commit-reviewer-a") {
					dup[k] = v
				}
				roster["seats"] = append(seats(doc), dup)
			},
		},
		{
			name: "active absent",
			want: []string{`seat "commit-reviewer-a" field 'active' must be a boolean (it is absent)`},
			do:   func(doc map[string]any) { delete(seat(doc, "commit-reviewer-a"), "active") },
		},
		{
			name: "model object absent",
			want: []string{`seat "commit-reviewer-a" has no ` + "`model`" + ` object`},
			do:   func(doc map[string]any) { delete(seat(doc, "commit-reviewer-a"), "model") },
		},
		{
			name: "unknown binding kind",
			want: []string{`seat "commit-reviewer-a" has unknown model binding "file"; expected one of [literal selector unresolved]`},
			do: func(doc map[string]any) {
				seat(doc, "commit-reviewer-a")["model"] = map[string]any{"binding": "file", "path": ".local/config/agent-model/commit-reviewer-a"}
			},
		},
		{
			name: "selector without a path",
			want: []string{`seat "commit-reviewer-a" has a selector binding without a selector path`},
			do: func(doc map[string]any) {
				seat(doc, "commit-reviewer-a")["model"] = map[string]any{"binding": ModelSelector}
			},
		},
		{
			// The diagnostics print ids verbatim; an id carrying a line break
			// could forge a line of their output.
			name: "seat id outside the reviewer-id grammar",
			want: []string{`is not a reviewer agent id`},
			do: func(doc map[string]any) {
				seat(doc, "commit-reviewer-a")["id"] = "commit-reviewer-a\n    forged PASS x"
			},
		},
		{
			name: "every violation is listed",
			want: []string{`seat "commit-reviewer-a" has a literal binding without a model value`, `seat "commit-reviewer-b" has a selector binding without a selector path`, "; "},
			do: func(doc map[string]any) {
				seat(doc, "commit-reviewer-a")["model"] = map[string]any{"binding": ModelLiteral}
				seat(doc, "commit-reviewer-b")["model"] = map[string]any{"binding": ModelSelector}
			},
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			a, err := ParseRosterArtifact(edit(tc.do))
			if err == nil {
				t.Fatalf("ParseRosterArtifact must reject %s, got %+v", tc.name, a)
			}
			for _, want := range append([]string{
				"violates the consumer contract the reference loader enforces",
				"the review consumers refuse to dispatch it",
				"re-run `vh-agent-harness update`",
			}, tc.want...) {
				if !strings.Contains(err.Error(), want) {
					t.Errorf("error must mention %q:\n%s", want, err.Error())
				}
			}
			if strings.ContainsAny(err.Error(), "\r\n") {
				t.Errorf("the error must stay on one line:\n%q", err.Error())
			}
		})
	}

	// The corpus placeholder is not a compiled roster: the loader never
	// parses its seats, so the reader leaves it lenient.
	loose := []byte(`{"roster":{"schema_version":1,"compiled":false,"seats":[{"id":""}]}}`)
	if _, err := ParseRosterArtifact(loose); err != nil {
		t.Errorf("an uncompiled artifact is exempt from the seat contract: %v", err)
	}
}

// TestParseRosterArtifact_PlaceholderParses pins the other half of the
// boundary: the corpus placeholder (compiled: false) is a readable artifact.
// The caller decides what a non-compiled copy means (doctor: nothing applied).
func TestParseRosterArtifact_PlaceholderParses(t *testing.T) {
	raw, err := corpus.CoreFS.ReadFile(corpus.CoreDir + "/" + RosterArtifactRelPath)
	if err != nil {
		t.Fatalf("read the corpus placeholder: %v", err)
	}
	a, err := ParseRosterArtifact(raw)
	if err != nil {
		t.Fatalf("the corpus placeholder must parse: %v", err)
	}
	if a.Roster.Compiled {
		t.Fatalf("the corpus placeholder must not be compiled")
	}
}

// ── the parity table: the Go reader against the reference loader ───────────

// artifactBytes is the marshaled artifact of one compile.
func artifactBytes(t *testing.T, in RosterInput) []byte {
	t.Helper()
	raw, err := compileOK(t, in).MarshalArtifact()
	if err != nil {
		t.Fatalf("MarshalArtifact: %v", err)
	}
	return raw
}

// rosterDocOf parses an artifact and applies one hand edit to its document.
func rosterDocOf(t *testing.T, raw []byte, mutate func(doc map[string]any)) map[string]any {
	t.Helper()
	var doc map[string]any
	if err := json.Unmarshal(raw, &doc); err != nil {
		t.Fatalf("artifact is not JSON: %v", err)
	}
	mutate(doc)
	return doc
}

// marshalRosterDoc renders an edited document the way the compiler writes
// one (4-space indent, trailing newline).
func marshalRosterDoc(t *testing.T, doc map[string]any) []byte {
	t.Helper()
	out, err := json.MarshalIndent(doc, "", "    ")
	if err != nil {
		t.Fatalf("re-marshal: %v", err)
	}
	return append(out, '\n')
}

func rosterOf(doc map[string]any) map[string]any { return doc["roster"].(map[string]any) }
func panelOf(doc map[string]any) map[string]any  { return doc["panel"].(map[string]any) }
func leafRolesOf(doc map[string]any) map[string]any {
	return panelOf(doc)["leaf_roles"].(map[string]any)
}
func seatsOf(doc map[string]any) []any    { return rosterOf(doc)["seats"].([]any) }
func freeLeaves(doc map[string]any) []any { return tiersOf(doc)[0].(map[string]any)["leaves"].([]any) }

func tiersOf(doc map[string]any) []any { return doc["tiers"].([]any) }

func tierOf(doc map[string]any, name string) map[string]any {
	for _, raw := range tiersOf(doc) {
		if tier := raw.(map[string]any); tier["name"] == name {
			return tier
		}
	}
	return nil
}

func seatIn(doc map[string]any, id string) map[string]any {
	for _, raw := range seatsOf(doc) {
		if seat := raw.(map[string]any); seat["id"] == id {
			return seat
		}
	}
	return nil
}

// renameLeaf renames a seat everywhere the loader reads an id: the seat
// entry, the tier leaves and the panel.leaf_roles key.
func renameLeaf(doc map[string]any, from, to string) {
	seatIn(doc, from)["id"] = to
	for i, leaf := range freeLeaves(doc) {
		if leaf == from {
			freeLeaves(doc)[i] = to
		}
	}
	if entry, ok := leafRolesOf(doc)[from]; ok {
		delete(leafRolesOf(doc), from)
		leafRolesOf(doc)[to] = entry
	}
}

// loaderVerdict is how the reference loader answers for one parity row.
type loaderVerdict string

const (
	// loaderRefused: from_dict, _parse_compiled_roster, _parse_panel or
	// the roster rules of validate_roster raise. The Go reader must refuse
	// the document too, naming the rule.
	loaderRefused loaderVerdict = "refused"
	// loaderAccepts: the loader dispatches the document. The Go reader
	// must parse it, and a compiled roster must also be
	// membership-consistent.
	loaderAccepts loaderVerdict = "accepted"
	// loaderMembership: the loader raises ONLY on the membership rule of
	// validate_roster. The Go reader parses it and InconsistentMembership
	// names both sides (doctor and guide run that check).
	loaderMembership loaderVerdict = "membership"
	// loaderSkips: roster.compiled is not true, so the loader takes the
	// legacy path and never validates the document. The Go reader parses
	// it as uncompiled.
	loaderSkips loaderVerdict = "skipped"
	// readerOnly: the loader dispatches the document and the Go reader
	// refuses it — a DOCUMENTED divergence (README.agent.md, "Known limits
	// in this release"), pinned here so it can never widen unnoticed.
	readerOnly loaderVerdict = "reader-only"
	// readerOnlyMembership: the document breaks a reader-only rule AND the
	// membership rule. The loader raises on it (validate_roster), so it is
	// NOT a divergence: the reader refuses it for both rules at once, as
	// RosterRefusalConsumers wrapping ErrRosterMembershipInconsistent — never
	// as one a live review keeps dispatching.
	readerOnlyMembership loaderVerdict = "reader-only beside a membership defect"
)

// loaderParityCase is one row of the parity table.
type loaderParityCase struct {
	name string
	// base is the compiled artifact the row edits; nil means the plain
	// shipped roster.
	base func(t *testing.T) []byte
	// edit hand-edits the document of base.
	edit func(doc map[string]any)
	// post rewrites the rendered bytes (for literals encoding/json cannot
	// produce, such as a float schema_version, and for a key that must
	// follow its exact twin — Go maps marshal sorted, an edit cannot order
	// `Compiled` after `compiled`).
	post func(raw []byte) []byte
	// raw is a whole document instead of an edit of base.
	raw     string
	verdict loaderVerdict
	// want is a substring the Go error must carry on refused and
	// reader-only rows.
	want string
	// unreadable marks a refused row the loader raises on before any
	// roster rule (a document that is not JSON for the loader — an invalid
	// UTF-8 byte sequence or a BOM): the Go refusal is "not valid JSON",
	// not a consumer-contract violation.
	unreadable bool
	// class is the refusal class the Go error must carry; zero means the
	// class of the verdict (Consumers for a mirrored refusal, ReaderOnly
	// for a documented divergence).
	class RosterRefusalClass
	// check asserts the typed values of a document the Go reader parses:
	// the typed artifact must derive from the exact-key reading the loader
	// performs, never from encoding/json's case-insensitive struct
	// matching.
	check func(t *testing.T, a *RosterArtifact)
}

func parityBaseFallback(t *testing.T) []byte {
	t.Helper()
	return artifactBytes(t, RosterInput{Mode: RosterModeInherit, SessionModelFallback: true, UserSource: testUserSource, RepoSource: testRepoSource})
}

func parityBaseDeclared(t *testing.T) []byte {
	t.Helper()
	in := plainRoster()
	in.Repo = mustDecl(t, SourceRepo, testRepoSource, `{"reviewers":{"commit-reviewer-sec-audit":{"role":"r3_security"}}}`)
	return artifactBytes(t, in)
}

func parityCaseBytes(t *testing.T, tc loaderParityCase) []byte {
	t.Helper()
	if tc.raw != "" {
		return []byte(tc.raw)
	}
	base := tc.base
	if base == nil {
		base = func(t *testing.T) []byte { return artifactBytes(t, plainRoster()) }
	}
	raw := base(t)
	if tc.edit != nil {
		raw = marshalRosterDoc(t, rosterDocOf(t, raw, tc.edit))
	}
	if tc.post != nil {
		raw = tc.post(raw)
	}
	return raw
}

// loaderParityCases is the parity table: every refusal the Go reader mirrors
// from the reference loader, the controls it must keep accepting, and the
// divergences it documents. Each row is checked on the Go side by
// TestParseRosterArtifact_ParityWithTheReferenceLoader and then handed to
// the loader itself. Add a row whenever a loader rule is mirrored.
func loaderParityCases() []loaderParityCase {
	specialise := func(leaf string) func(map[string]any) {
		return func(doc map[string]any) {
			leafRolesOf(doc)[leaf] = map[string]any{"role": "r2_contract_data", "lens": "contract_data"}
		}
	}
	refused := func(name, want string, edit func(map[string]any)) loaderParityCase {
		return loaderParityCase{name: name, verdict: loaderRefused, want: want, edit: edit}
	}
	// aliasAfter inserts a second key — one that differs from the exact key
	// only by case — directly AFTER the exact key and its value. The loader's
	// dict keeps the last duplicate-sensitive spelling it meets for its OWN
	// key only (`compiled`), so the exact key must come first for the alias
	// to be the trap it is: encoding/json would let the alias win.
	aliasAfter := func(exact, alias string) func([]byte) []byte {
		return func(raw []byte) []byte {
			if !bytes.Contains(raw, []byte(exact)) {
				panic("parity row: the exact key " + exact + " is not in the artifact")
			}
			return bytes.Replace(raw, []byte(exact), []byte(exact+", "+alias), 1)
		}
	}
	seatBindingIs := func(id, binding string) func(*testing.T, *RosterArtifact) {
		return func(t *testing.T, a *RosterArtifact) {
			t.Helper()
			if s, ok := a.Roster.Seat(id); !ok || s.Model.Binding != binding {
				t.Errorf("the typed artifact must carry the exact key's value: seat %s model.binding %q, got %+v", id, binding, s.Model)
			}
		}
	}
	cases := []loaderParityCase{
		// ── from_dict: the scalar fields ──
		refused("schema_version 3", "schema_version 3 is unsupported", func(doc map[string]any) { doc["schema_version"] = 3 }),
		refused("schema_version null", "schema_version null is unsupported", func(doc map[string]any) { doc["schema_version"] = nil }),
		refused("schema_version string", `schema_version "2" is unsupported`, func(doc map[string]any) { doc["schema_version"] = "2" }),
		refused("schema_version false", "schema_version false is unsupported", func(doc map[string]any) { doc["schema_version"] = false }),
		refused("fail_fast null", "fail_fast must be a boolean (it is null)", func(doc map[string]any) { doc["fail_fast"] = nil }),
		refused("fail_fast string", "fail_fast must be a boolean (it is a string)", func(doc map[string]any) { doc["fail_fast"] = "yes" }),
		refused("escalation_policy unsupported", "unsupported escalation_policy", func(doc map[string]any) { doc["escalation_policy"] = "none" }),
		refused("escalation_policy null", "escalation_policy must be a string (it is null)", func(doc map[string]any) { doc["escalation_policy"] = nil }),
		refused("findings_combination unsupported", "unsupported findings_combination", func(doc map[string]any) { doc["findings_combination"] = "first_wins" }),
		refused("findings_combination number", "findings_combination must be a string (it is a number)", func(doc map[string]any) { doc["findings_combination"] = 1 }),

		// ── from_dict: the tiers ──
		refused("within_tier_aggregation hand-edited", `unsupported within_tier_aggregation "hand-edited"`, func(doc map[string]any) {
			tierOf(doc, "free")["within_tier_aggregation"] = "hand-edited"
		}),
		refused("within_tier_aggregation null", "unsupported within_tier_aggregation null", func(doc map[string]any) {
			tierOf(doc, "free")["within_tier_aggregation"] = nil
		}),
		refused("within_tier_aggregation array", "unsupported within_tier_aggregation an array", func(doc map[string]any) {
			tierOf(doc, "free")["within_tier_aggregation"] = []any{"strict_consensus"}
		}),
		refused("leaves absent", `tiers[0] has no "leaves" key`, func(doc map[string]any) {
			delete(tierOf(doc, "free"), "leaves")
		}),
		refused("leaves null", "tiers[0].leaves must be an array (it is null)", func(doc map[string]any) {
			tierOf(doc, "free")["leaves"] = nil
		}),
		refused("leaves empty", "tiers[0] has no leaves", func(doc map[string]any) {
			tierOf(doc, "free")["leaves"] = []any{}
		}),
		refused("leaves with a number", "tiers[0].leaves must be an array of strings", func(doc map[string]any) {
			tierOf(doc, "free")["leaves"] = []any{"commit-reviewer-a", 5}
		}),
		refused("disabled null", "tiers[0].disabled must be a boolean (it is null)", func(doc map[string]any) {
			tierOf(doc, "free")["disabled"] = nil
		}),
		refused("disabled string", `tiers[0].disabled must be a boolean (it is a string)`, func(doc map[string]any) {
			tierOf(doc, "free")["disabled"] = "no"
		}),
		refused("name absent", `tiers[0] has no "name" key`, func(doc map[string]any) {
			delete(tierOf(doc, "free"), "name")
		}),
		refused("tiers empty", "Config must have at least one active tier with at least one leaf", func(doc map[string]any) {
			doc["tiers"] = []any{}
		}),
		refused("tiers null", "tiers must be an array (it is null)", func(doc map[string]any) { doc["tiers"] = nil }),
		refused("tier not an object", "tiers[0] must be an object (it is null)", func(doc map[string]any) {
			doc["tiers"] = []any{nil}
		}),
		refused("every tier disabled", "Config must have at least one active tier with at least one leaf", func(doc map[string]any) {
			tierOf(doc, "free")["disabled"] = true
		}),

		// ── from_dict: lightweight_review ──
		refused("lightweight_review not an object", "lightweight_review must be an object (it is a string)", func(doc map[string]any) {
			doc["lightweight_review"] = "docs/*.md"
		}),
		refused("doc_globs null", "lightweight_review.doc_globs must be an array (it is null)", func(doc map[string]any) {
			doc["lightweight_review"].(map[string]any)["doc_globs"] = nil
		}),
		refused("doc_globs absent", "lightweight_review.doc_globs must be an array (it is absent)", func(doc map[string]any) {
			delete(doc["lightweight_review"].(map[string]any), "doc_globs")
		}),
		refused("doc_globs with a number", "lightweight_review.doc_globs must be an array of strings", func(doc map[string]any) {
			doc["lightweight_review"].(map[string]any)["doc_globs"] = []any{1}
		}),
		refused("lightweight mode unsupported", "unsupported lightweight_review.mode", func(doc map[string]any) {
			doc["lightweight_review"].(map[string]any)["mode"] = "all"
		}),
		refused("lightweight mode number", "lightweight_review.mode must be a string (it is a number)", func(doc map[string]any) {
			doc["lightweight_review"].(map[string]any)["mode"] = 1
		}),
		refused("leaf_selector unsupported", "unsupported lightweight_review.leaf_selector", func(doc map[string]any) {
			doc["lightweight_review"].(map[string]any)["leaf_selector"] = "last"
		}),
		refused("leaf_selector null", "lightweight_review.leaf_selector must be a string (it is null)", func(doc map[string]any) {
			doc["lightweight_review"].(map[string]any)["leaf_selector"] = nil
		}),

		// ── _parse_compiled_roster: the seat contract ──
		refused("seats empty", "names no seat", func(doc map[string]any) { rosterOf(doc)["seats"] = []any{} }),
		refused("seats null", "roster.seats must be a non-empty array", func(doc map[string]any) { rosterOf(doc)["seats"] = nil }),
		refused("seats absent", "roster.seats must be a non-empty array", func(doc map[string]any) { delete(rosterOf(doc), "seats") }),
		refused("seat not an object", "roster.seats[0] must be an object (it is null)", func(doc map[string]any) {
			seatsOf(doc)[0] = nil
		}),
		refused("seat id empty", "roster.seats[0].id must be a non-empty string (it is empty)", func(doc map[string]any) {
			seatIn(doc, "commit-reviewer-a")["id"] = ""
		}),
		refused("seat id absent", `roster.seats[0].id must be a non-empty string (it is absent)`, func(doc map[string]any) {
			delete(seatIn(doc, "commit-reviewer-a"), "id")
		}),
		refused("seat id null", "roster.seats[0].id must be a non-empty string (it is null)", func(doc map[string]any) {
			seatIn(doc, "commit-reviewer-a")["id"] = nil
		}),
		refused("duplicate seat id", `seat "commit-reviewer-a" is listed more than once`, func(doc map[string]any) {
			dupe := map[string]any{}
			for k, v := range seatIn(doc, "commit-reviewer-a") {
				dupe[k] = v
			}
			rosterOf(doc)["seats"] = append(seatsOf(doc), dupe)
		}),
		refused("active null", `seat "commit-reviewer-a" field 'active' must be a boolean (it is null)`, func(doc map[string]any) {
			seatIn(doc, "commit-reviewer-a")["active"] = nil
		}),
		refused("active absent", `seat "commit-reviewer-a" field 'active' must be a boolean (it is absent)`, func(doc map[string]any) {
			delete(seatIn(doc, "commit-reviewer-a"), "active")
		}),
		refused("active string", `seat "commit-reviewer-a" field 'active' must be a boolean (it is a string)`, func(doc map[string]any) {
			seatIn(doc, "commit-reviewer-a")["active"] = "true"
		}),
		refused("session_model_fallback null", "roster.session_model_fallback must be a boolean (it is null)", func(doc map[string]any) {
			rosterOf(doc)["session_model_fallback"] = nil
		}),
		refused("session_model_fallback string", "roster.session_model_fallback must be a boolean (it is a string)", func(doc map[string]any) {
			rosterOf(doc)["session_model_fallback"] = "yes"
		}),
		refused("model absent", `seat "commit-reviewer-a" has no `+"`model`"+` object`, func(doc map[string]any) {
			delete(seatIn(doc, "commit-reviewer-a"), "model")
		}),
		refused("model null", `seat "commit-reviewer-a" has no `+"`model`"+` object`, func(doc map[string]any) {
			seatIn(doc, "commit-reviewer-a")["model"] = nil
		}),
		refused("model string", `seat "commit-reviewer-a" has no `+"`model`"+` object`, func(doc map[string]any) {
			seatIn(doc, "commit-reviewer-a")["model"] = "unresolved"
		}),
		refused("binding unknown", `seat "commit-reviewer-a" has unknown model binding "file"`, func(doc map[string]any) {
			seatIn(doc, "commit-reviewer-a")["model"] = map[string]any{"binding": "file"}
		}),
		refused("binding absent", `seat "commit-reviewer-a" has unknown model binding null`, func(doc map[string]any) {
			seatIn(doc, "commit-reviewer-a")["model"] = map[string]any{}
		}),
		refused("literal value empty", `seat "commit-reviewer-a" has a literal binding without a model value`, func(doc map[string]any) {
			seatIn(doc, "commit-reviewer-a")["model"] = map[string]any{"binding": ModelLiteral, "value": ""}
		}),
		refused("literal value null", `seat "commit-reviewer-a" has a literal binding without a model value`, func(doc map[string]any) {
			seatIn(doc, "commit-reviewer-a")["model"] = map[string]any{"binding": ModelLiteral, "value": nil}
		}),
		refused("literal value number", `seat "commit-reviewer-a" has a literal binding without a model value`, func(doc map[string]any) {
			seatIn(doc, "commit-reviewer-a")["model"] = map[string]any{"binding": ModelLiteral, "value": 5}
		}),
		refused("selector path absent", `seat "commit-reviewer-a" has a selector binding without a selector path`, func(doc map[string]any) {
			seatIn(doc, "commit-reviewer-a")["model"] = map[string]any{"binding": ModelSelector}
		}),
		refused("selector path empty", `seat "commit-reviewer-a" has a selector binding without a selector path`, func(doc map[string]any) {
			seatIn(doc, "commit-reviewer-a")["model"] = map[string]any{"binding": ModelSelector, "path": ""}
		}),
		refused("selector path number", `seat "commit-reviewer-a" has a selector binding without a selector path`, func(doc map[string]any) {
			seatIn(doc, "commit-reviewer-a")["model"] = map[string]any{"binding": ModelSelector, "path": 5}
		}),

		// ── _parse_panel ──
		refused("panel absent", "a compiled review roster must carry its `panel` section", func(doc map[string]any) {
			delete(doc, "panel")
		}),
		refused("panel null", "a compiled review roster must carry its `panel` section", func(doc map[string]any) { doc["panel"] = nil }),
		refused("panel string", "panel must be an object (it is a string)", func(doc map[string]any) { doc["panel"] = "x" }),
		refused("panel.roles null", "panel.roles must be an object (it is null)", func(doc map[string]any) { panelOf(doc)["roles"] = nil }),
		refused("panel.lenses array", "panel.lenses must be an object (it is an array)", func(doc map[string]any) { panelOf(doc)["lenses"] = []any{} }),
		refused("panel.leaf_roles null", "panel.leaf_roles must be an object (it is null)", func(doc map[string]any) { panelOf(doc)["leaf_roles"] = nil }),
		refused("leaf_roles entry null", `panel.leaf_roles["commit-reviewer-a"] must be an object with 'role' and 'lens' (it is null)`, func(doc map[string]any) {
			leafRolesOf(doc)["commit-reviewer-a"] = nil
		}),
		refused("leaf_roles entry string", `panel.leaf_roles["commit-reviewer-a"] must be an object with 'role' and 'lens' (it is a string)`, func(doc map[string]any) {
			leafRolesOf(doc)["commit-reviewer-a"] = "r1_redundant"
		}),
		refused("leaf_roles role absent", `panel.leaf_roles["commit-reviewer-a"] is incomplete`, func(doc map[string]any) {
			leafRolesOf(doc)["commit-reviewer-a"] = map[string]any{"lens": "contract_data"}
		}),
		refused("leaf_roles lens null", `panel.leaf_roles["commit-reviewer-a"] is incomplete`, func(doc map[string]any) {
			leafRolesOf(doc)["commit-reviewer-a"] = map[string]any{"role": "r2_contract_data", "lens": nil}
		}),
		refused("leaf_roles role empty", `panel.leaf_roles["commit-reviewer-a"] is incomplete`, func(doc map[string]any) {
			leafRolesOf(doc)["commit-reviewer-a"] = map[string]any{"role": "", "lens": "contract_data"}
		}),
		refused("leaf_roles role undefined", `panel.leaf_roles["commit-reviewer-a"].role "no-such-role" is not defined in panel.roles`, func(doc map[string]any) {
			leafRolesOf(doc)["commit-reviewer-a"] = map[string]any{"role": "no-such-role", "lens": "contract_data"}
		}),
		refused("leaf_roles lens undefined", `panel.leaf_roles["commit-reviewer-a"].lens "no-such-lens" is not defined in panel.lenses`, func(doc map[string]any) {
			leafRolesOf(doc)["commit-reviewer-a"] = map[string]any{"role": "r2_contract_data", "lens": "no-such-lens"}
		}),
		refused("leaf_roles names an unknown leaf", "panel.leaf_roles names unknown leaf \"commit-reviewer-z\"", func(doc map[string]any) {
			leafRolesOf(doc)["commit-reviewer-z"] = map[string]any{"role": "r1_redundant", "lens": "block_finder"}
		}),

		// ── validate_roster ──
		refused("leaf in two tiers", `leaf "commit-reviewer-b" appears more than once across tiers`, func(doc map[string]any) {
			doc["tiers"] = append(tiersOf(doc), map[string]any{
				"name": "again", "description": "a second tier", "leaves": []any{"commit-reviewer-b"},
				"within_tier_aggregation": "strict_consensus", "disabled": true,
			})
		}),
		refused("unknown leaf in an active tier", `names unknown leaf "commit-reviewer-z"`, func(doc map[string]any) {
			freeLeaves(doc)[0] = "commit-reviewer-z"
		}),
		refused("unknown leaf in a disabled tier", `tier "premium" names unknown leaf "commit-reviewer-z"`, func(doc map[string]any) {
			doc["tiers"] = append(tiersOf(doc), map[string]any{
				"name": "premium", "description": "final gate", "leaves": []any{"commit-reviewer-z", "commit-reviewer-e"},
				"within_tier_aggregation": "strict_consensus", "disabled": true,
			})
		}),
		refused("empty leaf id in a tier", `names unknown leaf ""`, func(doc map[string]any) {
			freeLeaves(doc)[0] = ""
		}),
		refused("six active leaves", "active roster has 6 leaves; bounded-B capacity is at most 5", func(doc map[string]any) {
			seatIn(doc, "commit-reviewer-e")["active"] = true
			sixth := map[string]any{}
			for k, v := range seatIn(doc, "commit-reviewer-b") {
				sixth[k] = v
			}
			sixth["id"] = "commit-reviewer-sec-audit"
			rosterOf(doc)["seats"] = append(seatsOf(doc), sixth)
			leafRolesOf(doc)["commit-reviewer-sec-audit"] = map[string]any{"role": "r1_redundant", "lens": "block_finder"}
			tierOf(doc, "free")["leaves"] = []any{
				"commit-reviewer-a", "commit-reviewer-b", "commit-reviewer-c", "commit-reviewer-d", "commit-reviewer-e", "commit-reviewer-sec-audit",
			}
		}),
		refused("one generalist", "active roster has only 1 generalist seat(s); at least 2", func(doc map[string]any) {
			specialise("commit-reviewer-b")(doc)
			specialise("commit-reviewer-c")(doc)
		}),
		refused("no generalist", "active roster has only 0 generalist seat(s); at least 2", func(doc map[string]any) {
			for _, leaf := range []string{"commit-reviewer-b", "commit-reviewer-c", "commit-reviewer-d"} {
				specialise(leaf)(doc)
			}
		}),

		// ── the membership rule (validate_roster on a compiled roster) ──
		{name: "membership: an active-tier leaf marked inactive", verdict: loaderMembership, edit: func(doc map[string]any) {
			seatIn(doc, "commit-reviewer-a")["active"] = false
		}},
		{name: "membership: an active seat in no active tier", verdict: loaderMembership, edit: func(doc map[string]any) {
			seatIn(doc, "commit-reviewer-e")["active"] = true
		}},
		// The loader reads `active` by exact key: the alias is noise to it.
		// A typed decode through encoding/json would let the alias win and
		// read the seat as active — a consistent roster where the loader
		// raises. The typed artifact must carry the exact key's value.
		{name: "membership: a case-aliased `Active` after the exact `active` on a tier-listed seat", verdict: loaderMembership, edit: func(doc map[string]any) {
			seatIn(doc, "commit-reviewer-d")["active"] = false
		}, post: aliasAfter(`"active": false`, `"Active": true`), check: func(t *testing.T, a *RosterArtifact) {
			if s, _ := a.Roster.Seat("commit-reviewer-d"); s.Active {
				t.Errorf("the typed artifact must carry the exact key's value: seat d is inactive, the alias notwithstanding (%+v)", s)
			}
			onlyTiers, _ := a.InconsistentMembership()
			if !slices.Contains(onlyTiers, "commit-reviewer-d") {
				t.Errorf("InconsistentMembership must name seat d exactly as the loader does: %v", onlyTiers)
			}
		}},

		// ── controls the loader dispatches and the reader must parse ──
		{name: "the plain shipped roster", verdict: loaderAccepts},
		{name: "compiled with the session-model fallback", verdict: loaderAccepts, base: parityBaseFallback},
		{name: "compiled with a declared seat", verdict: loaderAccepts, base: parityBaseDeclared},
		// A key that differs from an exact one only by case is read by
		// neither consumer; the typed artifact must say `compiled`.
		{name: "a case-aliased `Compiled` after the exact `compiled`", verdict: loaderAccepts, post: aliasAfter(`"compiled": true`, `"Compiled": false`), check: func(t *testing.T, a *RosterArtifact) {
			if !a.Roster.Compiled {
				t.Errorf("the typed artifact must be compiled: the exact key says true, the alias is not read")
			}
		}},
		{name: "a case-aliased `Binding` inside a seat's model (a nested object)", verdict: loaderAccepts, post: aliasAfter(`"binding": "unresolved"`, `"Binding": "literal"`), check: seatBindingIs("commit-reviewer-a", ModelUnresolved)},
		{name: "tier description edited", verdict: loaderAccepts, edit: func(doc map[string]any) {
			tierOf(doc, "free")["description"] = "hand-edited"
		}},
		{name: "within_tier_aggregation absent (the default)", verdict: loaderAccepts, edit: func(doc map[string]any) {
			delete(tierOf(doc, "free"), "within_tier_aggregation")
		}},
		{name: "fail_fast false", verdict: loaderAccepts, edit: func(doc map[string]any) { doc["fail_fast"] = false }},
		{name: "lightweight_review null (absent)", verdict: loaderAccepts, edit: func(doc map[string]any) { doc["lightweight_review"] = nil }},
		{name: "leaf_roles entry deleted (the generalist default)", verdict: loaderAccepts, edit: func(doc map[string]any) {
			delete(leafRolesOf(doc), "commit-reviewer-b")
		}},
		{name: "a comment key inside panel.leaf_roles", verdict: loaderAccepts, edit: func(doc map[string]any) {
			leafRolesOf(doc)["_comment"] = "leaf name -> {role, lens}"
		}},
		{name: "a disabled tier listing the inactive seat", verdict: loaderAccepts, edit: func(doc map[string]any) {
			doc["tiers"] = append(tiersOf(doc), map[string]any{
				"name": "premium", "description": "final gate", "leaves": []any{"commit-reviewer-e"},
				"within_tier_aggregation": "strict_consensus", "disabled": true,
			})
		}},
		{name: "a seat bound to a selector", verdict: loaderAccepts, edit: func(doc map[string]any) {
			seatIn(doc, "commit-reviewer-a")["model"] = map[string]any{"binding": ModelSelector, "path": ".local/config/agent-model/commit-reviewer-a"}
		}},
		{name: "seat e activated on a second tier", verdict: loaderAccepts, edit: func(doc map[string]any) {
			seatIn(doc, "commit-reviewer-e")["active"] = true
			doc["tiers"] = append(tiersOf(doc), map[string]any{
				"name": "premium", "description": "final gate", "leaves": []any{"commit-reviewer-e"},
				"within_tier_aggregation": "strict_consensus",
			})
		}},
		{name: "a leaf with no leaf_roles entry at all", verdict: loaderAccepts, edit: func(doc map[string]any) {
			delete(leafRolesOf(doc), "commit-reviewer-c")
		}},
		{name: "a role definition that is not an object (read by key only)", verdict: loaderAccepts, edit: func(doc map[string]any) {
			panelOf(doc)["roles"].(map[string]any)["r4_blind_spot"] = "documentation only"
		}},

		// ── documents the loader cannot DECODE (its open() is a UTF-8 text
		//    read; encoding/json would substitute U+FFFD for an invalid byte
		//    sequence and accept a BOM-prefixed document it can skip) ──
		{name: "unreadable: an invalid UTF-8 byte sequence inside a string", verdict: loaderRefused, unreadable: true, want: "not valid JSON", post: func(raw []byte) []byte {
			return bytes.Replace(raw, []byte(`"by": "vh-agent-harness update"`), []byte("\"by\": \"\xffvh-agent-harness update\""), 1)
		}},
		{name: "unreadable: a UTF-8 byte order mark before the object", verdict: loaderRefused, unreadable: true, want: "not valid JSON", post: func(raw []byte) []byte {
			return append([]byte("\xef\xbb\xbf"), raw...)
		}},

		// ── documents the loader skips (roster.compiled is not true) ──
		{name: "the corpus placeholder", verdict: loaderSkips, raw: `{"schema_version": 2, "roster": {"schema_version": 1, "compiled": false}}`},
		{name: "a copy whose compiled flag is not a boolean", verdict: loaderSkips, raw: `{"schema_version": 2, "tiers": "garbage", "roster": {"schema_version": 1, "compiled": "yes"}}`},
		{name: "a copy with no compiled flag", verdict: loaderSkips, raw: `{"roster": {"schema_version": 1}}`},

		// ── documented divergences: the loader dispatches, the reader refuses ──
		{name: "reader-only: seat id outside the reviewer-id grammar", verdict: readerOnly, want: `is not a reviewer agent id`, edit: func(doc map[string]any) {
			renameLeaf(doc, "commit-reviewer-a", "reviewer-a")
		}},
		{name: "reader-only: roster section at another schema version", verdict: readerOnly, want: "carries roster.schema_version 2", edit: func(doc map[string]any) {
			rosterOf(doc)["schema_version"] = 2
		}},
		{name: "reader-only: tier name that is not a string", verdict: readerOnly, want: ErrRosterUnrepresentable.Error(), edit: func(doc map[string]any) {
			tierOf(doc, "free")["name"] = 7
		}},
		{name: "reader-only: provenance field of an unexpected type", verdict: readerOnly, want: ErrRosterUnrepresentable.Error(), edit: func(doc map[string]any) {
			rosterOf(doc)["active_count"] = "4"
		}},
		{name: "reader-only: schema_version written as a float literal", verdict: readerOnly, want: ErrRosterUnrepresentable.Error(), post: func(raw []byte) []byte {
			return bytes.Replace(raw, []byte(`"schema_version": 2,`), []byte(`"schema_version": 2.0,`), 1)
		}},
		{name: "reader-only: schema_version true (Python reads it as 1)", verdict: readerOnly, want: ErrRosterUnrepresentable.Error(), edit: func(doc map[string]any) {
			doc["schema_version"] = true
		}},
		// Python's json accepts the NaN / Infinity / -Infinity literals and
		// Go's encoding/json rejects them. The loader accepts this document
		// (it never reads roster.active_count); this reader cannot parse it
		// and cannot say what the loader does with a literal it DOES check,
		// so the refusal class claims neither outcome.
		{name: "unestablished: a NaN literal in a field the loader never reads", verdict: readerOnly, class: RosterRefusalUnestablished, want: "not valid JSON", post: func(raw []byte) []byte {
			return bytes.Replace(raw, []byte(`"active_count": 4`), []byte(`"active_count": NaN`), 1)
		}},

		// ── a reader-only rule BESIDE the membership rule: the loader raises
		//    on the membership rule before every dispatch, so the reader
		//    must refuse for both and never report a roster a review keeps
		//    dispatching ──
		{name: "reader-only beside a membership defect: roster section at another schema version", verdict: readerOnlyMembership, want: "roster.schema_version 2 where this binary reads version 1", edit: func(doc map[string]any) {
			rosterOf(doc)["schema_version"] = 2
			seatIn(doc, "commit-reviewer-a")["active"] = false
		}},
		{name: "reader-only beside a membership defect: tier name that is not a string", verdict: readerOnlyMembership, want: "a value this reader cannot represent", edit: func(doc map[string]any) {
			tierOf(doc, "free")["name"] = 7
			seatIn(doc, "commit-reviewer-a")["active"] = false
		}},
		{name: "reader-only beside a membership defect: seat id outside the reviewer-id grammar", verdict: readerOnlyMembership, want: "is not a reviewer agent id", edit: func(doc map[string]any) {
			renameLeaf(doc, "commit-reviewer-a", "reviewer-a")
			seatIn(doc, "reviewer-a")["active"] = false
		}},
	}
	return cases
}

// TestParseRosterArtifact_ParityWithTheReferenceLoader runs the parity table
// through the Go reader AND through the reference loader itself
// (tier_cascade.py, the copy embedded in this binary, rendered into a
// scratch directory — nothing is ever written under templates/core/). Every
// refusal the reader mirrors must be refused by Go AND raised by the loader;
// every control must pass both; the membership rows must be raised by the
// loader and named by InconsistentMembership; the skipped documents must
// take the legacy path on both sides; and the documented divergences must
// stay exactly the pinned ones.
//
// The Go-side assertions run first and do not depend on Python. The loader
// run is skipped — explicitly — when python3 is not on PATH.
func TestParseRosterArtifact_ParityWithTheReferenceLoader(t *testing.T) {
	cases := loaderParityCases()
	type row struct {
		tc         loaderParityCase
		path       string
		raw        []byte
		membership bool
	}
	rows := make([]row, 0, len(cases))
	// One scratch directory for every case document: t.TempDir() inside a
	// subtest is removed when the subtest ends, before the loader runs.
	caseDir := t.TempDir()
	for i, tc := range cases {
		t.Run(fmt.Sprintf("%02d-%s", i, tc.name), func(t *testing.T) {
			raw := parityCaseBytes(t, tc)
			a, err := ParseRosterArtifact(raw)
			membership := false
			if err == nil && a.Roster.Compiled {
				onlyTiers, onlyActive := a.InconsistentMembership()
				membership = len(onlyTiers)+len(onlyActive) > 0
			}
			// Recorded before any assertion: a failing Go-side row must
			// still reach the loader, so the report names both verdicts.
			rows = append(rows, row{tc: tc, path: filepath.Join(caseDir, fmt.Sprintf("case-%02d.json", i)), raw: raw, membership: membership})
			// Every refusal carries the class doctor and guide word by it:
			// a mirrored refusal is one the loader raises on too; a
			// documented divergence is the reader's alone unless the row
			// names a narrower class.
			wantClass := RosterRefusalUnknown
			switch tc.verdict {
			case loaderRefused:
				wantClass = RosterRefusalConsumers
			case readerOnly:
				wantClass = RosterRefusalReaderOnly
			case readerOnlyMembership:
				wantClass = RosterRefusalConsumers
			}
			if tc.class != RosterRefusalUnknown {
				wantClass = tc.class
			}
			if wantClass != RosterRefusalUnknown && RosterRefusalOf(err) != wantClass {
				t.Errorf("the refusal class must be %d, got %d (%v)", wantClass, RosterRefusalOf(err), err)
			}
			if err == nil && tc.check != nil {
				tc.check(t, a)
			}
			switch tc.verdict {
			case loaderRefused:
				if err == nil {
					t.Fatalf("the Go reader must refuse a document the loader refuses; parsed %+v", a.Roster)
				}
				if !tc.unreadable {
					for _, want := range []string{
						"violates the consumer contract the reference loader enforces",
						"the review consumers refuse to dispatch it",
					} {
						if !strings.Contains(err.Error(), want) {
							t.Errorf("the refusal must mention %q:\n%s", want, err.Error())
						}
					}
				}
				if !strings.Contains(err.Error(), tc.want) {
					t.Errorf("the refusal must mention %q:\n%s", tc.want, err.Error())
				}
				if strings.ContainsAny(err.Error(), "\r\n") {
					t.Errorf("the refusal must stay on one line:\n%q", err.Error())
				}
			case loaderAccepts:
				if err != nil {
					t.Fatalf("the Go reader must parse a document the loader dispatchs: %v", err)
				}
				if !a.Roster.Compiled {
					t.Fatalf("an edited compiled artifact must parse as compiled")
				}
				if membership {
					t.Fatalf("a document the loader dispatches must be membership-consistent")
				}
			case loaderMembership:
				if err != nil {
					t.Fatalf("the membership rule is InconsistentMembership's, not the reader's: %v", err)
				}
				if !membership {
					t.Fatalf("InconsistentMembership must name the disagreement the loader raises on")
				}
			case loaderSkips:
				if err != nil {
					t.Fatalf("the loader skips this document (legacy path); the reader must parse it: %v", err)
				}
				if a.Roster.Compiled {
					t.Fatalf("a document whose roster.compiled is not true must parse as uncompiled")
				}
			case readerOnly:
				if err == nil {
					t.Fatalf("a documented reader-only refusal must stay refused (README: Known limits); parsed %+v", a.Roster)
				}
				if tc.want == ErrRosterUnrepresentable.Error() && !errors.Is(err, ErrRosterUnrepresentable) {
					t.Errorf("the refusal must be the unrepresentable-document class: %v", err)
				}
				if !strings.Contains(err.Error(), tc.want) {
					t.Errorf("the refusal must mention %q:\n%s", tc.want, err.Error())
				}
			case readerOnlyMembership:
				if err == nil {
					t.Fatalf("a document that breaks the membership rule beside a reader-only rule must be refused; parsed %+v", a.Roster)
				}
				if !errors.Is(err, ErrRosterMembershipInconsistent) {
					t.Errorf("the refusal must wrap ErrRosterMembershipInconsistent: %v", err)
				}
				for _, want := range []string{
					"active tiers and roster.seats disagree",
					"active-tier leaves that are not active registered seats: ",
					"; active seats listed in no active tier: ",
					"so the reference loader refuses it before any dispatch and a live review cannot dispatch it",
					"this reader also refuses it (",
				} {
					if !strings.Contains(err.Error(), want) {
						t.Errorf("the refusal must name both rules; missing %q:\n%s", want, err.Error())
					}
				}
				// The reader's own rule is named inside that clause.
				if !strings.Contains(err.Error(), tc.want) {
					t.Errorf("the refusal must name the reader's own rule %q:\n%s", tc.want, err.Error())
				}
				// The reader-only wording describes a document the loader keeps
				// dispatching; it must not appear for one the loader raises on.
				if strings.Contains(err.Error(), "keeps dispatching") {
					t.Errorf("the refusal must never say a live review keeps dispatching a document the loader refuses:\n%s", err.Error())
				}
				if strings.ContainsAny(err.Error(), "\r\n") {
					t.Errorf("the refusal must stay on one line:\n%q", err.Error())
				}
			}
		})
	}
	if len(rows) != len(cases) {
		t.Fatalf("every parity row must be recorded: %d of %d", len(rows), len(cases))
	}

	python, err := exec.LookPath("python3")
	if err != nil {
		t.Skip("python3 is not on PATH — the reference loader cannot be driven from Go (tier_cascade_test.go pins the loader on its own); the Go-side assertions above ran")
	}
	// Render the loader and the shipped base into a scratch root from the
	// corpus embedded in this binary. Nothing is written under
	// templates/core/, and -B keeps Python from writing a __pycache__.
	root := t.TempDir()
	for _, rel := range []string{".opencode/sys-scripts/tier_cascade.py", ShippedBaseRelPath} {
		body, err := corpus.CoreFS.ReadFile(corpus.CoreDir + "/" + rel)
		if err != nil {
			t.Fatalf("read the embedded %s: %v", rel, err)
		}
		p := filepath.Join(root, filepath.FromSlash(rel))
		if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(p, body, 0o644); err != nil {
			t.Fatal(err)
		}
	}
	for _, r := range rows {
		if err := os.WriteFile(r.path, r.raw, 0o644); err != nil {
			t.Fatal(err)
		}
	}
	// One Python process over every case: the loader's own load path
	// (_read_compiled_roster, then from_dict, then validate_roster), which
	// is exactly what a review runs before a dispatch.
	const prog = `import json, sys
sys.path.insert(0, sys.argv[1])
import tier_cascade as tc
out = []
for case in sys.argv[3:]:
    try:
        cfg = tc.CascadeConfig.from_file(sys.argv[2], compiled_path=case)
        tc.validate_roster(cfg)
        out.append({"ok": True, "compiled": cfg.compiled_roster is not None})
    except Exception as exc:
        out.append({"ok": False, "error": type(exc).__name__ + ": " + str(exc)})
print(json.dumps(out))
`
	args := []string{"-B", "-c", prog, filepath.Join(root, ".opencode", "sys-scripts"), filepath.Join(root, filepath.FromSlash(ShippedBaseRelPath))}
	for _, r := range rows {
		args = append(args, r.path)
	}
	outBytes, err := exec.Command(python, args...).CombinedOutput()
	if err != nil {
		t.Fatalf("reference loader run failed: %v\n%s", err, outBytes)
	}
	var verdicts []struct {
		OK       bool   `json:"ok"`
		Compiled bool   `json:"compiled"`
		Error    string `json:"error"`
	}
	if err := json.Unmarshal(bytes.TrimSpace(outBytes), &verdicts); err != nil {
		t.Fatalf("the reference loader printed no verdict list: %v\n%s", err, outBytes)
	}
	if len(verdicts) != len(rows) {
		t.Fatalf("the reference loader answered %d of %d cases", len(verdicts), len(rows))
	}
	var nRefused, nAccepted, nMembership, nSkipped, nReaderOnly, nReaderOnlyMembership, nAlias, nUnreadable int
	for _, tc := range cases {
		if tc.check != nil {
			nAlias++
		}
		if tc.unreadable {
			nUnreadable++
		}
	}
	for i, r := range rows {
		v := verdicts[i]
		switch r.tc.verdict {
		case loaderRefused:
			nRefused++
			if v.OK {
				t.Errorf("%s: the reference loader ACCEPTS this document; the Go refusal is not the loader's — remove it from the mirrored set or re-derive the rule", r.tc.name)
			}
			if r.tc.unreadable && !strings.Contains(v.Error, "cannot be read as JSON") {
				t.Errorf("%s: the reference loader must fail to DECODE this document (open() is a UTF-8 text read); got %q", r.tc.name, v.Error)
			}
		case loaderAccepts:
			nAccepted++
			if !v.OK {
				t.Errorf("%s: the reference loader refuses a document the Go reader parses: %s", r.tc.name, v.Error)
			}
			if !v.Compiled {
				t.Errorf("%s: the reference loader did not read a compiled roster here", r.tc.name)
			}
		case loaderMembership:
			nMembership++
			if v.OK || !strings.Contains(v.Error, "is inconsistent") {
				t.Errorf("%s: the reference loader must raise its membership rule here; got ok=%v %q", r.tc.name, v.OK, v.Error)
			}
		case loaderSkips:
			nSkipped++
			if !v.OK {
				t.Errorf("%s: the reference loader must take the legacy path here; got %q", r.tc.name, v.Error)
			}
			if v.Compiled {
				t.Errorf("%s: the reference loader must not read a compiled roster here", r.tc.name)
			}
		case readerOnly:
			nReaderOnly++
			if !v.OK {
				t.Errorf("%s: this divergence is documented as reader-only (the loader accepts the document); the loader now refuses it too — move the row to the mirrored set and update README: %s", r.tc.name, v.Error)
			}
		case readerOnlyMembership:
			nMembership++
			nReaderOnlyMembership++
			if v.OK || !strings.Contains(v.Error, "is inconsistent") {
				t.Errorf("%s: the reference loader must raise its membership rule here (the reader-only rule beside it changes nothing for the loader); got ok=%v %q", r.tc.name, v.OK, v.Error)
			}
		}
	}
	t.Logf("parity with the reference loader: %d mirrored refusals (%d the loader cannot decode), %d accepted controls, %d membership rows (%d beside a reader-only rule), %d skipped documents, %d documented reader-only divergences; %d exact-key alias rows (the typed artifact carries the exact key's value)",
		nRefused, nUnreadable, nAccepted, nMembership, nReaderOnlyMembership, nSkipped, nReaderOnly, nAlias)
}

// TestStdlibTypedDecodeLetsAnAliasedKeyWin pins the encoding/json behavior
// decodeExact exists to defend against — so the hazard stays visible, and so
// the day Go changes it somebody re-derives whether decodeExact is still
// load-bearing. encoding/json matches a struct field to an object key
// case-INSENSITIVELY and lets the LAST matching key win; a reader working on
// the raw document by exact key (the reference loader; LoaderRefusals) reads
// the exact spelling only. The two readings of one document disagree
// whenever a key that differs from an exact one only by case follows it.
func TestStdlibTypedDecodeLetsAnAliasedKeyWin(t *testing.T) {
	const doc = `{"compiled": true, "Compiled": false}`

	// The exact-key reading (what the loader's dict lookups do).
	var raw map[string]any
	if err := json.Unmarshal([]byte(doc), &raw); err != nil {
		t.Fatalf("decode into a map: %v", err)
	}
	if compiled, _ := raw["compiled"].(bool); !compiled {
		t.Fatalf("the exact key says compiled=true, got %v", raw)
	}

	// The typed reading (what the artifact reader used to return).
	var typed struct {
		Compiled bool `json:"compiled"`
	}
	if err := json.Unmarshal([]byte(doc), &typed); err != nil {
		t.Fatalf("decode into a struct: %v", err)
	}
	if typed.Compiled {
		t.Fatalf("encoding/json now reads the exact key only — the alias no longer wins; decodeExact is no longer load-bearing against this shape, re-derive roster_artifact.go against the current Go release")
	}
	// The same key, same case, twice: both readers keep the last one, so
	// an exact duplicate is not a divergence.
	if err := json.Unmarshal([]byte(`{"compiled": true, "compiled": false}`), &typed); err != nil || typed.Compiled {
		t.Fatalf("an exact duplicate must resolve the same way for both readers (last wins): compiled=%v err=%v", typed.Compiled, err)
	}
	if err := json.Unmarshal([]byte(`{"compiled": true, "compiled": false}`), &raw); err != nil || raw["compiled"] != false {
		t.Fatalf("an exact duplicate must resolve the same way for both readers (last wins): %v err=%v", raw, err)
	}
}

// TestDecodeExact_SupportsEveryArtifactType walks every type reachable from
// RosterArtifact and fails when one grows a shape decodeExact does not
// cover: the decoder fails closed on such a shape at run time (the artifact
// is refused as unrepresentable), which must never happen for a document the
// compiler itself writes.
func TestDecodeExact_SupportsEveryArtifactType(t *testing.T) {
	supported := map[reflect.Kind]bool{
		reflect.Bool: true, reflect.Int: true, reflect.Int8: true, reflect.Int16: true, reflect.Int32: true,
		reflect.Int64: true, reflect.Uint: true, reflect.Uint8: true, reflect.Uint16: true, reflect.Uint32: true,
		reflect.Uint64: true, reflect.Float32: true, reflect.Float64: true, reflect.String: true,
		reflect.Struct: true, reflect.Pointer: true, reflect.Slice: true, reflect.Map: true,
	}
	seen := map[reflect.Type]bool{}
	var custom, structs int
	var walk func(rt reflect.Type, path string)
	walk = func(rt reflect.Type, path string) {
		if seen[rt] {
			return
		}
		seen[rt] = true
		if reflect.PointerTo(rt).Implements(reflect.TypeFor[json.Unmarshaler]()) {
			// A type with its own decoding keeps it; RosterPanel is the
			// one, and TestParseRosterArtifact_AnAliasedKeyNeverOverridesTheExactOne
			// pins that it reads its keys exactly.
			custom++
			return
		}
		if reflect.PointerTo(rt).Implements(reflect.TypeFor[encoding.TextUnmarshaler]()) {
			t.Errorf("%s (%s) implements encoding.TextUnmarshaler, which the exact-key reader refuses", path, rt)
		}
		if !supported[rt.Kind()] {
			t.Errorf("%s (%s) is a kind the exact-key reader does not support", path, rt)
		}
		switch rt.Kind() {
		case reflect.Pointer:
			walk(rt.Elem(), path)
		case reflect.Slice, reflect.Array:
			walk(rt.Elem(), path+"[]")
		case reflect.Map:
			if rt.Key().Kind() != reflect.String {
				t.Errorf("%s (%s) has a map key that is not a string", path, rt)
			}
			walk(rt.Elem(), path+"{}")
		case reflect.Struct:
			structs++
			for i := 0; i < rt.NumField(); i++ {
				f := rt.Field(i)
				name, ok := exactJSONName(f)
				if !ok {
					t.Errorf("%s.%s needs a named, non-embedded field tagged `json:\"name\"` or `json:\"name,omitempty\"` (got %q, embedded=%v)", path, f.Name, f.Tag.Get("json"), f.Anonymous)
					continue
				}
				walk(f.Type, path+"."+name)
			}
		}
	}
	walk(reflect.TypeFor[RosterArtifact](), "artifact")
	if custom != 1 || structs == 0 {
		t.Fatalf("the walk must reach the artifact's structs and its one custom decoder: %d structs, %d custom decoders", structs, custom)
	}
	if !seen[reflect.TypeFor[RosterPanel]()] {
		t.Fatalf("the walk must reach RosterPanel (the type with the custom decoder)")
	}
	// A shape the rules refuse is refused, never read leniently.
	var withOption struct {
		N int `json:"n,string"`
	}
	if err := decodeExact([]byte(`{"n": "1"}`), &withOption); err == nil {
		t.Errorf("the `,string` option must be refused, not delegated to encoding/json")
	}
	var withEmbedded struct {
		RosterModel
	}
	if err := decodeExact([]byte(`{"binding": "unresolved"}`), &withEmbedded); err == nil {
		t.Errorf("an embedded field must be refused")
	}
	var notPointer RosterModel
	if err := decodeExact([]byte(`{}`), notPointer); err == nil {
		t.Errorf("a non-pointer destination must be refused")
	}
}

// TestParseRosterArtifact_AnAliasedKeyNeverOverridesTheExactOne pins the
// blocking defect of the third pre-commit review: the typed artifact used to
// be decoded by encoding/json while the validation read the raw document by
// exact key, so `{"compiled": true, "Compiled": false}` was validated as
// compiled and RETURNED as uncompiled — routed to the legacy path instead of
// the documented FAIL — and `"active": false` followed by `"Active": true`
// on a tier-listed seat returned an active seat, hiding a membership
// inconsistency the loader raises on. The typed artifact now derives from
// exactly the representation that was validated, at every level.
func TestParseRosterArtifact_AnAliasedKeyNeverOverridesTheExactOne(t *testing.T) {
	// aliasAfter inserts the alias right after the exact key's value: the
	// order that lets encoding/json's alias win.
	aliasAfter := func(t *testing.T, raw []byte, exact, alias string) []byte {
		t.Helper()
		if !bytes.Contains(raw, []byte(exact)) {
			t.Fatalf("the artifact does not carry %q", exact)
		}
		return bytes.Replace(raw, []byte(exact), []byte(exact+", "+alias), 1)
	}
	base := func(t *testing.T, edit func(map[string]any)) []byte {
		t.Helper()
		return marshalRosterDoc(t, rosterDocOf(t, artifactBytes(t, plainRoster()), edit))
	}
	seat := func(t *testing.T, a *RosterArtifact, id string) RosterSeat {
		t.Helper()
		s, ok := a.Roster.Seat(id)
		if !ok {
			t.Fatalf("seat %s is not registered", id)
		}
		return s
	}

	t.Run("a case-aliased compiled flag", func(t *testing.T) {
		raw := aliasAfter(t, artifactBytes(t, plainRoster()), `"compiled": true`, `"Compiled": false`)
		a, err := ParseRosterArtifact(raw)
		if err != nil {
			t.Fatalf("the loader accepts this document; the reader must parse it: %v", err)
		}
		if !a.Roster.Compiled {
			t.Fatalf("the typed artifact must be compiled — the exact key's value, which is what the loader reads")
		}
		if !RosterDocCompiled(raw) {
			t.Fatalf("RosterDocCompiled must read the exact key too")
		}
	})

	t.Run("a case-aliased active flag on a tier-listed seat", func(t *testing.T) {
		raw := base(t, func(doc map[string]any) { seatIn(doc, "commit-reviewer-d")["active"] = false })
		raw = aliasAfter(t, raw, `"active": false`, `"Active": true`)
		a, err := ParseRosterArtifact(raw)
		if err != nil {
			t.Fatalf("the membership rule is InconsistentMembership's, not the reader's: %v", err)
		}
		if seat(t, a, "commit-reviewer-d").Active {
			t.Fatalf("seat d must be inactive — the exact key's value, which is what the loader raises on")
		}
		onlyTiers, onlyActive := a.InconsistentMembership()
		if !slices.Contains(onlyTiers, "commit-reviewer-d") || len(onlyActive) != 0 {
			t.Fatalf("InconsistentMembership must name seat d exactly as the loader does: %v / %v", onlyTiers, onlyActive)
		}
	})

	t.Run("a case-aliased binding inside a seat's model", func(t *testing.T) {
		raw := aliasAfter(t, artifactBytes(t, plainRoster()), `"binding": "unresolved"`, `"Binding": "literal"`)
		a, err := ParseRosterArtifact(raw)
		if err != nil {
			t.Fatalf("the loader accepts this document; the reader must parse it: %v", err)
		}
		if got := seat(t, a, "commit-reviewer-a").Model; got.Binding != ModelUnresolved {
			t.Fatalf("seat a must carry the exact binding: got %+v", got)
		}
	})

	t.Run("a case-aliased tier flag", func(t *testing.T) {
		raw := aliasAfter(t, artifactBytes(t, plainRoster()), `"disabled": false`, `"Disabled": true`)
		a, err := ParseRosterArtifact(raw)
		if err != nil {
			t.Fatalf("the loader accepts this document; the reader must parse it: %v", err)
		}
		if len(a.Tiers) == 0 || a.Tiers[0].Disabled || a.Tiers[0].Name != "free" {
			t.Fatalf("the free tier must stay enabled — the exact key's value: %+v", a.Tiers)
		}
		if onlyTiers, onlyActive := a.InconsistentMembership(); len(onlyTiers)+len(onlyActive) != 0 {
			t.Fatalf("an enabled free tier is membership-consistent: %v / %v", onlyTiers, onlyActive)
		}
	})

	t.Run("a case-aliased key inside a panel definition", func(t *testing.T) {
		raw := base(t, func(doc map[string]any) {
			panelOf(doc)["roles"].(map[string]any)["r1_redundant"] = map[string]any{"description": "redundant generalist", "model_chain": "m-one"}
			leafRolesOf(doc)["commit-reviewer-a"] = map[string]any{"role": "r1_redundant", "lens": "block_finder"}
		})
		raw = aliasAfter(t, raw, `"model_chain": "m-one"`, `"Model_Chain": "m-two"`)
		raw = aliasAfter(t, raw, `"lens": "block_finder"`, `"Lens": "aliased"`)
		a, err := ParseRosterArtifact(raw)
		if err != nil {
			t.Fatalf("the loader reads panel definitions by key; the reader must parse this document: %v", err)
		}
		if role := a.Panel.Roles["r1_redundant"]; role.Description != "redundant generalist" || role.ModelChain != "m-one" {
			t.Fatalf("the role definition must carry the exact keys' values: got %+v", role)
		}
		if leaf := a.Panel.LeafRoles["commit-reviewer-a"]; leaf.Role != "r1_redundant" || leaf.Lens != "block_finder" {
			t.Fatalf("the leaf_roles entry must carry the exact keys' values: got %+v", leaf)
		}
	})

	t.Run("a case-aliased layer flag", func(t *testing.T) {
		raw := aliasAfter(t, artifactBytes(t, plainRoster()), `"present": false`, `"Present": true`)
		a, err := ParseRosterArtifact(raw)
		if err != nil {
			t.Fatalf("the reader must parse this document: %v", err)
		}
		if a.Roster.Layers.User.Present {
			t.Fatalf("the user layer must be absent — the exact key's value: %+v", a.Roster.Layers)
		}
	})

	t.Run("the refusal classes", func(t *testing.T) {
		if RosterRefusalOf(nil) != RosterRefusalUnknown || RosterRefusalOf(errors.New("unrelated")) != RosterRefusalUnknown {
			t.Fatalf("only a refusal of ParseRosterArtifact carries a class")
		}
		// An invalid UTF-8 byte sequence: the loader's open() raises, so no
		// review dispatches the document. The lenient compiled predicate
		// still reads the exact flag (encoding/json substitutes U+FFFD), so
		// the stale flow reports the file instead of skipping it.
		badUTF8 := bytes.Replace(artifactBytes(t, plainRoster()), []byte(`"by": "vh-agent-harness update"`), []byte("\"by\": \"\xffvh-agent-harness update\""), 1)
		_, err := ParseRosterArtifact(badUTF8)
		if err == nil || !strings.Contains(err.Error(), "not valid JSON") || !strings.Contains(err.Error(), "not UTF-8") {
			t.Fatalf("an invalid UTF-8 byte sequence must be refused as not valid JSON: %v", err)
		}
		if RosterRefusalOf(err) != RosterRefusalConsumers {
			t.Fatalf("an invalid UTF-8 byte sequence is a refusal the loader raises on too; class %d: %v", RosterRefusalOf(err), err)
		}
		if !RosterDocCompiled(badUTF8) {
			t.Fatalf("RosterDocCompiled reads the exact flag through an invalid byte sequence elsewhere")
		}
		// A NaN literal: Python's json accepts it, Go's refuses it.
		nan := bytes.Replace(artifactBytes(t, plainRoster()), []byte(`"active_count": 4`), []byte(`"active_count": NaN`), 1)
		_, err = ParseRosterArtifact(nan)
		if err == nil || !strings.Contains(err.Error(), "not valid JSON") || RosterRefusalOf(err) != RosterRefusalUnestablished {
			t.Fatalf("a NaN literal must be refused as not valid JSON under the class that claims neither outcome: %d %v", RosterRefusalOf(err), err)
		}
		// An uncompiled document at a roster section version this binary
		// does not read: the loader skips it (legacy path).
		_, err = ParseRosterArtifact([]byte(`{"schema_version": 2, "roster": {"schema_version": 2, "compiled": false}}`))
		if err == nil || RosterRefusalOf(err) != RosterRefusalLegacyPath || !strings.Contains(err.Error(), "legacy two-file roster") {
			t.Fatalf("an unknown uncompiled placeholder is a legacy-path refusal: %d %v", RosterRefusalOf(err), err)
		}
		if RosterDocCompiled([]byte(`{"roster": {"compiled": "yes"}}`)) || RosterDocCompiled([]byte(`{not json`)) || RosterDocCompiled([]byte(`{"roster": "x"}`)) {
			t.Fatalf("RosterDocCompiled is true for the JSON boolean true under the exact key only")
		}
	})
}

// TestCompileRoster_DeclaredByNamesTheLowestDeclaringLayer pins the one
// additive field of this slice: a declared seat records the layer that
// declared it — the lowest layer that lists the ID — so a diff can attribute
// a seat that exists on one side of a compile only.
func TestCompileRoster_DeclaredByNamesTheLowestDeclaringLayer(t *testing.T) {
	const slot = "commit-reviewer-sec-audit"
	base := RosterInput{Mode: RosterModeInherit, UserSource: testUserSource, RepoSource: testRepoSource}

	if s := seatOf(t, compileOK(t, base), "commit-reviewer-a"); s.DeclaredBy != "" || s.Declared {
		t.Errorf("a shipped seat carries no declaring layer: %+v", s)
	}

	fromUser := base
	fromUser.User = mustDecl(t, SourceUser, testUserSource, `{"reviewers":{"`+slot+`":{}}}`)
	if s := seatOf(t, compileOK(t, fromUser), slot); !s.Declared || s.DeclaredBy != SourceUser {
		t.Errorf("a user-declared seat must record declared_by %q: %+v", SourceUser, s)
	}

	fromRepo := base
	fromRepo.Repo = mustDecl(t, SourceRepo, testRepoSource, `{"reviewers":{"`+slot+`":{}}}`)
	if s := seatOf(t, compileOK(t, fromRepo), slot); !s.Declared || s.DeclaredBy != SourceRepo {
		t.Errorf("a repo-declared seat must record declared_by %q: %+v", SourceRepo, s)
	}

	both := base
	both.User = fromUser.User
	both.Repo = fromRepo.Repo
	if s := seatOf(t, compileOK(t, both), slot); s.DeclaredBy != SourceUser {
		t.Errorf("when both layers list the slot the LOWEST layer declares it (%q): %+v", SourceUser, s)
	}
}

// TestInconsistentMembership mirrors the reference loader's membership check
// (tier_cascade.py validate_roster): the active tiers and the seats marked
// active must agree. A disabled tier's leaves are legitimately inactive.
func TestInconsistentMembership(t *testing.T) {
	a := artifactOf(t, compileOK(t, RosterInput{Mode: RosterModeInherit, UserSource: testUserSource, RepoSource: testRepoSource}))
	onlyTiers, onlyActive := a.InconsistentMembership()
	if len(onlyTiers)+len(onlyActive) != 0 {
		t.Fatalf("a compiled roster is consistent (its inactive seat e sits in the disabled premium tier): %v / %v", onlyTiers, onlyActive)
	}

	// Hand edit 1: an active-tier leaf whose seat is marked inactive.
	hand := artifactOf(t, compileOK(t, RosterInput{Mode: RosterModeInherit, UserSource: testUserSource, RepoSource: testRepoSource}))
	for i := range hand.Roster.Seats {
		if hand.Roster.Seats[i].ID == "commit-reviewer-a" {
			hand.Roster.Seats[i].Active = false
		}
	}
	if onlyTiers, onlyActive = hand.InconsistentMembership(); !reflect.DeepEqual(onlyTiers, []string{"commit-reviewer-a"}) || len(onlyActive) != 0 {
		t.Errorf("an active-tier leaf marked inactive must be named: %v / %v", onlyTiers, onlyActive)
	}

	// Hand edit 2: a seat marked active that sits in no active tier.
	hand = artifactOf(t, compileOK(t, RosterInput{Mode: RosterModeInherit, UserSource: testUserSource, RepoSource: testRepoSource}))
	for i := range hand.Roster.Seats {
		if hand.Roster.Seats[i].ID == "commit-reviewer-e" {
			hand.Roster.Seats[i].Active = true
		}
	}
	if onlyTiers, onlyActive = hand.InconsistentMembership(); len(onlyTiers) != 0 || !reflect.DeepEqual(onlyActive, []string{"commit-reviewer-e"}) {
		t.Errorf("an active seat listed in no active tier must be named: %v / %v", onlyTiers, onlyActive)
	}

	// S3: the RAW-document mirror (docInconsistentMembership — what the
	// reader runs on a document it refuses for a rule of its own, where no
	// typed artifact exists) names the same two sides on the same bytes.
	raw := artifactBytes(t, plainRoster())
	var doc map[string]any
	if err := json.Unmarshal(raw, &doc); err != nil {
		t.Fatalf("artifact is not JSON: %v", err)
	}
	seatIn(doc, "commit-reviewer-a")["active"] = false
	seatIn(doc, "commit-reviewer-e")["active"] = true
	if onlyTiers, onlyActive = docInconsistentMembership(doc); !reflect.DeepEqual(onlyTiers, []string{"commit-reviewer-a"}) || !reflect.DeepEqual(onlyActive, []string{"commit-reviewer-e"}) {
		t.Errorf("the raw mirror must name both sides of the disagreement: %v / %v", onlyTiers, onlyActive)
	}
	// A disabled tier's leaves are legitimately inactive on the raw side too.
	seatIn(doc, "commit-reviewer-a")["active"] = true
	if onlyTiers, onlyActive = docInconsistentMembership(doc); len(onlyTiers) != 0 || !reflect.DeepEqual(onlyActive, []string{"commit-reviewer-e"}) {
		t.Errorf("a seat active only in a disabled tier is an active seat listed in no active tier: %v / %v", onlyTiers, onlyActive)
	}
	seatIn(doc, "commit-reviewer-e")["active"] = false
	if onlyTiers, onlyActive = docInconsistentMembership(doc); len(onlyTiers)+len(onlyActive) != 0 {
		t.Errorf("the unedited document is consistent: %v / %v", onlyTiers, onlyActive)
	}
}

// artifactOf is the artifact of one compiled side of a comparison.
func artifactOf(t *testing.T, r *CompiledRoster) *RosterArtifact {
	t.Helper()
	a, err := r.Artifact()
	if err != nil {
		t.Fatalf("Artifact: %v", err)
	}
	return a
}

// diffRoster compiles one side of a comparison with the shipped base.
func diffRoster(t *testing.T, in RosterInput) (*CompiledRoster, *RosterArtifact) {
	t.Helper()
	r := compileOK(t, in)
	return r, artifactOf(t, r)
}

// plainRoster is the shipped roster with no declaration on either layer.
func plainRoster() RosterInput {
	return RosterInput{Mode: RosterModeInherit, UserSource: testUserSource, RepoSource: testRepoSource}
}

// withUserModel is the shipped roster with one user-layer model literal on
// seat a.
func withUserModel(t *testing.T, model string) RosterInput {
	t.Helper()
	in := plainRoster()
	in.User = mustDecl(t, SourceUser, testUserSource, `{"reviewers":{"commit-reviewer-a":{"model":"`+model+`"}}}`)
	return in
}

// TestDiffRosters_SortsEveryDifferenceIntoItsBucket is the classification
// contract behind doctor's drift explanation (debate decision B5): a
// difference is user-explained only when the differing key is user-sourced on
// at least one side and repo-sourced on neither side; everything else — a
// repo-layer change, a mode or fallback flip, corruption — stays a real
// drift signal. Layer source/presence alone is metadata, never an effective
// roster change.
//
// A seat difference never stands alone: the values the compiler derives from
// the seats (tier leaves, panel.leaf_roles) are listed with it, labelled as
// derived, in the SAME bucket.
func TestDiffRosters_SortsEveryDifferenceIntoItsBucket(t *testing.T) {
	plain := plainRoster()
	withUser := func(raw string) RosterInput {
		in := plain
		in.User = mustDecl(t, SourceUser, testUserSource, raw)
		return in
	}
	withRepo := func(raw string) RosterInput {
		in := plain
		in.Repo = mustDecl(t, SourceRepo, testRepoSource, raw)
		return in
	}
	withBoth := func(user, repo string) RosterInput {
		in := plain
		in.User = mustDecl(t, SourceUser, testUserSource, user)
		in.Repo = mustDecl(t, SourceRepo, testRepoSource, repo)
		return in
	}
	const (
		leavesSansAudit = "tiers.free.leaves: applied commit-reviewer-a commit-reviewer-b commit-reviewer-c commit-reviewer-d commit-reviewer-sec-audit, " +
			"now commit-reviewer-a commit-reviewer-b commit-reviewer-c commit-reviewer-d (derived from the seat differences: commit-reviewer-sec-audit)"
		leafRoleAudit = "panel.leaf_roles[commit-reviewer-sec-audit]: applied {role r1_redundant, lens block_finder}, now (no entry) " +
			"(derived from the seat differences: commit-reviewer-sec-audit)"
		leafRoleA = "panel.leaf_roles[commit-reviewer-a]: applied {role r2_contract_data, lens contract_data}, " +
			"now {role r1_redundant, lens contract_data} (derived from the seat differences: commit-reviewer-a)"
	)

	for _, tc := range []struct {
		name         string
		applied      RosterInput
		desired      RosterInput
		wantUser     []string
		wantUnexpl   []string
		wantMeta     []string
		wantModelIDs []string
		wantUserOnly []string
	}{
		{
			name:    "identical compiles differ in nothing",
			applied: plain,
			desired: plain,
		},
		{
			name:         "a user-layer model literal change is user-explained",
			applied:      withUser(`{"reviewers":{"commit-reviewer-a":{"model":"m-one"}}}`),
			desired:      withUser(`{"reviewers":{"commit-reviewer-a":{"model":"m-two"}}}`),
			wantUser:     []string{"commit-reviewer-a.model: applied literal m-one [user], now literal m-two [user]"},
			wantModelIDs: []string{"commit-reviewer-a"},
		},
		{
			name:         "a user-layer reset of a user-layer model is still user-explained",
			applied:      withUser(`{"reviewers":{"commit-reviewer-a":{"model":"m-one"}}}`),
			desired:      withUser(`{"reviewers":{"commit-reviewer-a":{"model":"@reset"}}}`),
			wantUser:     []string{"commit-reviewer-a.model: applied literal m-one [user], now unresolved [user:reset]"},
			wantModelIDs: []string{"commit-reviewer-a"},
		},
		{
			name:    "a repo-layer role change is real drift",
			applied: plain,
			desired: withRepo(`{"reviewers":{"commit-reviewer-a":{"role":"r1_redundant"}}}`),
			wantUnexpl: []string{
				"commit-reviewer-a.role: applied r2_contract_data [shipped], now r1_redundant [repo]",
				leafRoleA,
			},
			// The repo layer appearing is recorded as metadata beside the
			// real drift it caused; it never files the change as a preference.
			wantMeta: []string{"layers.repo.present: applied false, now true"},
		},
		{
			name:       "a repo-layer reset over a user-layer value is real drift",
			applied:    withUser(`{"reviewers":{"commit-reviewer-a":{"model":"m-one"}}}`),
			desired:    withBoth(`{"reviewers":{"commit-reviewer-a":{"model":"m-one"}}}`, `{"reviewers":{"commit-reviewer-a":{"model":"@reset"}}}`),
			wantUnexpl: []string{"commit-reviewer-a.model: applied literal m-one [user], now unresolved [repo:reset]"},
			wantMeta:   []string{"layers.repo.present: applied false, now true"},
		},
		{
			name:     "a user layer that merely appeared is metadata, not a roster change",
			applied:  plain,
			desired:  withUser(``),
			wantMeta: []string{"layers.user.present: applied false, now true"},
		},
		{
			name:       "a mode flip is real drift",
			applied:    plain,
			desired:    RosterInput{Mode: RosterModeRepoOnly, UserSource: testUserSource, RepoSource: testRepoSource},
			wantUnexpl: []string{`mode: applied "inherit", now "repo-only"`},
		},
		{
			name:       "a fallback flip is real drift",
			applied:    plain,
			desired:    RosterInput{Mode: RosterModeInherit, SessionModelFallback: true, UserSource: testUserSource, RepoSource: testRepoSource},
			wantUnexpl: []string{"session-model fallback: applied not selected, now selected"},
		},
		{
			name:         "a user-declared seat that left the declaration is user-explained",
			applied:      withUser(`{"reviewers":{"commit-reviewer-sec-audit":{}}}`),
			desired:      withUser(`{}`),
			wantUser:     []string{"commit-reviewer-sec-audit: registered on the applied side, absent now (declared by the user layer)", leavesSansAudit, leafRoleAudit},
			wantUserOnly: []string{"commit-reviewer-sec-audit"},
		},
		{
			name:       "a repo-declared seat that left the declaration is real drift",
			applied:    withRepo(`{"reviewers":{"commit-reviewer-sec-audit":{}}}`),
			desired:    withRepo(`{}`),
			wantUnexpl: []string{"commit-reviewer-sec-audit: registered on the applied side, absent now (declared by the repo layer)", leavesSansAudit, leafRoleAudit},
		},
		{
			name:     "user and repo differences are reported side by side, never merged",
			applied:  withBoth(`{"reviewers":{"commit-reviewer-a":{"model":"m-one"}}}`, `{"reviewers":{"commit-reviewer-a":{"role":"r2_contract_data"}}}`),
			desired:  withBoth(`{"reviewers":{"commit-reviewer-a":{"model":"m-two"}}}`, `{"reviewers":{"commit-reviewer-a":{"role":"r1_redundant"}}}`),
			wantUser: []string{"commit-reviewer-a.model: applied literal m-one [user], now literal m-two [user]"},
			wantUnexpl: []string{
				"commit-reviewer-a.role: applied r2_contract_data [repo], now r1_redundant [repo]",
				leafRoleA,
			},
			wantModelIDs: []string{"commit-reviewer-a"},
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			_, applied := diffRoster(t, tc.applied)
			desired, _ := diffRoster(t, tc.desired)
			got := DiffRosters(applied, desired)
			checkBucket(t, "UserExplained", got.UserExplained, tc.wantUser)
			checkBucket(t, "Unexplained", got.Unexplained, tc.wantUnexpl)
			checkBucket(t, "Metadata", got.Metadata, tc.wantMeta)
			checkBucket(t, "ModelUserExplainedSeats", got.ModelUserExplainedSeats, tc.wantModelIDs)
			checkBucket(t, "UserOnlySeats", got.UserOnlySeats, tc.wantUserOnly)
			// The model subsets must agree with their parent buckets.
			if len(got.ModelUserExplained) != len(got.ModelUserExplainedSeats) {
				t.Errorf("ModelUserExplained %v and ModelUserExplainedSeats %v must name the same seats", got.ModelUserExplained, got.ModelUserExplainedSeats)
			}
			if (len(got.UserExplained)+len(got.Unexplained)+len(got.Metadata) == 0) != got.Empty() {
				t.Errorf("Empty() disagrees with the buckets: %+v", got)
			}
		})
	}
}

func checkBucket[T any](t *testing.T, name string, got, want []T) {
	t.Helper()
	if len(want) == 0 {
		if len(got) != 0 {
			t.Errorf("%s must be empty, got %v", name, got)
		}
		return
	}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("%s:\n got %v\nwant %v", name, got, want)
	}
}

// TestDiffRosters_TierPropertiesCompareIndependentlyOfSeatDifferences is the
// R1 regression. The tier comparison used to be switched off whenever any
// seat differed, so a hand-edited tier property beside a user-layer model
// change made doctor report that EVERY difference was sourced from the user
// layer. Tier properties are compared on their own: none of them derives
// from a declaration, so a difference is unexplained whether or not a seat
// differs, and both classes are reported side by side.
func TestDiffRosters_TierPropertiesCompareIndependentlyOfSeatDifferences(t *testing.T) {
	_, applied := diffRoster(t, withUserModel(t, "m-one"))
	desired, _ := diffRoster(t, withUserModel(t, "m-two"))
	sameAsApplied, _ := diffRoster(t, withUserModel(t, "m-one"))
	modelLine := "commit-reviewer-a.model: applied literal m-one [user], now literal m-two [user]"

	// Control: the model change alone.
	got := DiffRosters(applied, desired)
	checkBucket(t, "control UserExplained", got.UserExplained, []string{modelLine})
	checkBucket(t, "control Unexplained", got.Unexplained, nil)

	free := applied.Tiers[0]
	for _, tc := range []struct {
		name, want string
		edit       func(*RosterTier)
	}{
		{"within_tier_aggregation", fmt.Sprintf(`tiers.free.within_tier_aggregation: applied "edited", now %s`, strconvQuote(free.WithinTierAggregation)), func(t *RosterTier) { t.WithinTierAggregation = "edited" }},
		{"description", fmt.Sprintf(`tiers.free.description: applied "edited", now %s`, strconvQuote(free.Description)), func(t *RosterTier) { t.Description = "edited" }},
		{"disabled", "tiers.free.disabled: applied true, now false", func(t *RosterTier) { t.Disabled = true }},
	} {
		t.Run(tc.name, func(t *testing.T) {
			hand := *applied
			hand.Tiers = slices.Clone(applied.Tiers)
			tc.edit(&hand.Tiers[0])

			// Beside the user-layer model change: one line in EACH bucket.
			got := DiffRosters(&hand, desired)
			checkBucket(t, "UserExplained", got.UserExplained, []string{modelLine})
			checkBucket(t, "Unexplained", got.Unexplained, []string{tc.want})

			// With no seat difference at all: the same unexplained line.
			got = DiffRosters(&hand, sameAsApplied)
			checkBucket(t, "UserExplained", got.UserExplained, nil)
			checkBucket(t, "Unexplained", got.Unexplained, []string{tc.want})
		})
	}

	// A duplicate tier and a reordered tier list are edits too.
	hand := *applied
	hand.Tiers = append(slices.Clone(applied.Tiers), applied.Tiers[0])
	got = DiffRosters(&hand, sameAsApplied)
	checkBucket(t, "duplicate tier", got.Unexplained, []string{"tiers.free: listed 2 times on the applied side — the artifact was edited or truncated"})

	// Two tiers are needed for an order: a compile that activates seat e
	// emits its premium tier beside the free one.
	activate := plainRoster()
	activate.User = mustDecl(t, SourceUser, testUserSource, `{"reviewers":{"commit-reviewer-e":{"active":true}}}`)
	twoTierCompiled, twoTier := diffRoster(t, activate)
	if len(twoTier.Tiers) != 2 {
		t.Fatalf("fixture guard: the activated seat e must bring its premium tier into the artifact: %+v", twoTier.Tiers)
	}
	hand = *twoTier
	hand.Tiers = slices.Clone(twoTier.Tiers)
	slices.Reverse(hand.Tiers)
	got = DiffRosters(&hand, twoTierCompiled)
	checkBucket(t, "reordered tiers", got.Unexplained, []string{"tiers: applied order premium free, now free premium — the artifact was edited or truncated"})
	checkBucket(t, "reordered tiers UserExplained", got.UserExplained, nil)
}

func strconvQuote(s string) string {
	b, _ := json.Marshal(s)
	return string(b)
}

// bucketHas reports whether any line of a bucket contains s.
func bucketHas(bucket []string, s string) bool {
	for _, line := range bucket {
		if strings.Contains(line, s) {
			return true
		}
	}
	return false
}

// TestDiffRosters_TierLeavesAreDerivedFromSeatDifferences pins the other
// half of the tier rule: a tier's leaves ARE derived from the seats, so a
// leaf difference that agrees with both rosters' own seats inherits the
// bucket of the seat differences behind it — user-explained when a
// user-declared seat left, unexplained when the repo layer deactivated a
// seat. A tier that disagrees with the applied roster's own seats is an
// edit, whatever else differs.
func TestDiffRosters_TierLeavesAreDerivedFromSeatDifferences(t *testing.T) {
	plain := plainRoster()

	// The repo layer deactivates seat d: the free tier loses d, derived.
	deactivate := plain
	deactivate.Repo = mustDecl(t, SourceRepo, testRepoSource, `{"reviewers":{"commit-reviewer-d":{"active":false}}}`)
	_, applied := diffRoster(t, plain)
	desired, _ := diffRoster(t, deactivate)
	got := DiffRosters(applied, desired)
	checkBucket(t, "Unexplained", got.Unexplained, []string{
		"commit-reviewer-d.active: applied true [shipped], now false [repo]",
		"tiers.free.leaves: applied commit-reviewer-a commit-reviewer-b commit-reviewer-c commit-reviewer-d, now commit-reviewer-a commit-reviewer-b commit-reviewer-c (derived from the seat differences: commit-reviewer-d)",
	})
	checkBucket(t, "UserExplained", got.UserExplained, nil)

	// The user layer activates seat e: the seat stays in its shipped premium
	// tier, which now has a leaf and is emitted. The whole change is
	// user-explained, the new tier included.
	activate := plain
	activate.User = mustDecl(t, SourceUser, testUserSource, `{"reviewers":{"commit-reviewer-e":{"active":true}}}`)
	desired, _ = diffRoster(t, activate)
	got = DiffRosters(applied, desired)
	checkBucket(t, "UserExplained", got.UserExplained, []string{
		"commit-reviewer-e.active: applied false [shipped], now true [user]",
		"tiers.premium.leaves: applied (tier omitted: no active seat), now commit-reviewer-e (derived from the seat differences: commit-reviewer-e)",
	})
	checkBucket(t, "Unexplained", got.Unexplained, nil)

	// A hand-edited leaf list beside a user-layer model change: the applied
	// tier disagrees with the applied roster's own seats — unexplained — and
	// the model change stays user-explained beside it.
	_, userApplied := diffRoster(t, withUserModel(t, "m-one"))
	userDesired, _ := diffRoster(t, withUserModel(t, "m-two"))
	hand := *userApplied
	hand.Tiers = slices.Clone(userApplied.Tiers)
	hand.Tiers[0].Leaves = []string{"commit-reviewer-a", "commit-reviewer-b", "commit-reviewer-c"}
	got = DiffRosters(&hand, userDesired)
	checkBucket(t, "Unexplained", got.Unexplained, []string{
		"tiers.free.leaves: applied commit-reviewer-a commit-reviewer-b commit-reviewer-c, now commit-reviewer-a commit-reviewer-b commit-reviewer-c commit-reviewer-d — " +
			"the applied tier disagrees with the applied roster's own seats (commit-reviewer-a commit-reviewer-b commit-reviewer-c commit-reviewer-d); the artifact was edited or truncated",
	})
	checkBucket(t, "UserExplained", got.UserExplained, []string{"commit-reviewer-a.model: applied literal m-one [user], now literal m-two [user]"})
}

// TestDiffRosters_LeafRolesAreCompared is the R3 regression. panel.leaf_roles
// drives the generalist/specialist split in the review consumers, yet it was
// never compared: a leaf_roles-only edit produced an EMPTY diff and doctor
// called it a generated-note change. The applied entry is now checked
// against the applied seat, and a consistent one is derived from the seat's
// role/lens lines.
func TestDiffRosters_LeafRolesAreCompared(t *testing.T) {
	plain := plainRoster()
	desired, applied := diffRoster(t, plain)

	withEditedLeafRole := func(mutate func(leafRoles map[string]LeafRole)) *RosterArtifact {
		hand := *applied
		hand.Panel = applied.Panel
		hand.Panel.LeafRoles = maps.Clone(applied.Panel.LeafRoles)
		mutate(hand.Panel.LeafRoles)
		return &hand
	}

	// Only the applied entry of seat a moves: no seat differs.
	hand := withEditedLeafRole(func(lr map[string]LeafRole) {
		a := lr["commit-reviewer-a"]
		a.Role = "r1_redundant"
		lr["commit-reviewer-a"] = a
	})
	got := DiffRosters(hand, desired)
	checkBucket(t, "Unexplained", got.Unexplained, []string{
		"panel.leaf_roles[commit-reviewer-a]: applied {role r1_redundant, lens contract_data}, now {role r2_contract_data, lens contract_data} — " +
			"the applied entry disagrees with the applied seat, which records role r2_contract_data, lens contract_data; the artifact was edited or truncated",
	})
	checkBucket(t, "UserExplained", got.UserExplained, nil)
	if got.Empty() {
		t.Errorf("a leaf_roles-only edit is a difference, never an empty diff")
	}

	// An entry removed for a registered seat.
	hand = withEditedLeafRole(func(lr map[string]LeafRole) { delete(lr, "commit-reviewer-b") })
	got = DiffRosters(hand, desired)
	checkBucket(t, "Unexplained", got.Unexplained, []string{
		"panel.leaf_roles[commit-reviewer-b]: applied (no entry), now {role r1_redundant, lens block_finder} — " +
			"the applied entry disagrees with the applied seat, which records role r1_redundant, lens block_finder; the artifact was edited or truncated",
	})

	// An entry for a seat the applied roster does not register.
	hand = withEditedLeafRole(func(lr map[string]LeafRole) {
		lr["commit-reviewer-ghost"] = LeafRole{Role: "r1_redundant", Lens: "block_finder"}
	})
	got = DiffRosters(hand, desired)
	checkBucket(t, "Unexplained", got.Unexplained, []string{
		"panel.leaf_roles[commit-reviewer-ghost]: applied {role r1_redundant, lens block_finder}, now (no entry) — " +
			"the applied entry disagrees with the applied seat, which records no such seat; the artifact was edited or truncated",
	})

	// Derived: a repo-layer role change moves seat a's entry with its role
	// line, into the same bucket.
	roleChange := plain
	roleChange.Repo = mustDecl(t, SourceRepo, testRepoSource, `{"reviewers":{"commit-reviewer-a":{"role":"r1_redundant"}}}`)
	repoDesired, _ := diffRoster(t, roleChange)
	got = DiffRosters(applied, repoDesired)
	checkBucket(t, "Unexplained", got.Unexplained, []string{
		"commit-reviewer-a.role: applied r2_contract_data [shipped], now r1_redundant [repo]",
		"panel.leaf_roles[commit-reviewer-a]: applied {role r2_contract_data, lens contract_data}, " +
			"now {role r1_redundant, lens contract_data} (derived from the seat differences: commit-reviewer-a)",
	})
	checkBucket(t, "UserExplained", got.UserExplained, nil)
}

// TestDiffRosters_DerivedCountsAndUncompiledSides pins S6: the derived counts
// are compared for self-consistency (a count that disagrees with the
// artifact's own seats was edited), and a desired roster that carries no
// shipped base is reported instead of dereferenced.
func TestDiffRosters_DerivedCountsAndUncompiledSides(t *testing.T) {
	desired, applied := diffRoster(t, plainRoster())

	hand := *applied
	hand.Roster.ActiveCount = 9
	got := DiffRosters(&hand, desired)
	checkBucket(t, "Unexplained", got.Unexplained, []string{"roster.active_count: the applied roster records 9 but 4 of its seats are active — the artifact was edited or truncated"})

	generalists := applied.Roster.GeneralistCount
	hand = *applied
	hand.Roster.GeneralistCount = generalists + 4
	got = DiffRosters(&hand, desired)
	checkBucket(t, "Unexplained", got.Unexplained, []string{fmt.Sprintf("roster.generalist_count: the applied roster records %d but %d of its active seats carry a generalist role — the artifact was edited or truncated", generalists+4, generalists)})

	// An uncompiled desired roster: reported, never dereferenced.
	uncompiled := &CompiledRoster{}
	got = DiffRosters(applied, uncompiled)
	checkBucket(t, "Unexplained", got.Unexplained, []string{"the desired roster is not compiled (the roster is not compiled: it carries no shipped base)"})
	if _, err := uncompiled.Artifact(); err == nil || !strings.Contains(err.Error(), "not compiled") {
		t.Errorf("Artifact of an uncompiled roster must fail, got %v", err)
	}
	if _, err := uncompiled.MarshalArtifact(); err == nil || !strings.Contains(err.Error(), "cannot marshal an uncompiled roster") {
		t.Errorf("MarshalArtifact of an uncompiled roster must fail, got %v", err)
	}
	got = DiffRosters(applied, nil)
	checkBucket(t, "Unexplained", got.Unexplained, []string{"the applied or the desired roster is missing"})
}

// TestDiffRosters_LegacySelectorOneSidedModelDifferenceIsFlagged pins S7: a
// legacy selector (.local/config/agent-model/<id>) is read in EVERY
// review_roster mode, so a model difference that has a selector binding on
// exactly one side is not removed by repo-only. The line says so and the
// diff flags it, so doctor withholds the repo-only advice.
func TestDiffRosters_LegacySelectorOneSidedModelDifferenceIsFlagged(t *testing.T) {
	plain := plainRoster()
	throughSelector := plain
	throughSelector.LegacySelectorNonEmpty = map[string]bool{"commit-reviewer-a": true}
	_, applied := diffRoster(t, throughSelector)
	desired, _ := diffRoster(t, withUserModel(t, "m-user"))
	a := mustSeat(t, applied.Roster, "commit-reviewer-a")

	got := DiffRosters(applied, desired)
	line := fmt.Sprintf("commit-reviewer-a.model: applied selector %s [%s], now literal m-user [%s] (exactly one side is bound through a legacy selector, which is read in every mode)",
		a.Model.Path, a.Sources[KeyModel], SourceUser)
	checkBucket(t, "UserExplained", got.UserExplained, []string{line})
	checkBucket(t, "ModelUserExplainedSeats", got.ModelUserExplainedSeats, []string{"commit-reviewer-a"})
	if !got.LegacySelectorSided {
		t.Errorf("a legacy-selector binding on exactly one side must set LegacySelectorSided: %+v", got)
	}

	// Control: the selector binding on both sides is not one-sided.
	same, _ := diffRoster(t, throughSelector)
	if got := DiffRosters(applied, same); !got.Empty() || got.LegacySelectorSided {
		t.Errorf("identical compiles differ in nothing: %+v", got)
	}
	// Control: no legacy selector on either side.
	_, plainApplied := diffRoster(t, plain)
	if got := DiffRosters(plainApplied, desired); got.LegacySelectorSided {
		t.Errorf("without a legacy selector the flag must stay false: %+v", got)
	}
}

// TestDiffRosters_PreDeclaredByArtifactLabelsAOneSidedSeatFromDeclared pins
// S8. An artifact compiled before declared_by existed records a declared
// seat without its layer; on one side alone it used to be labelled "a shipped
// seat". It is now labelled as declared, and stays unexplained: the layer
// that declared it is unknown, so it is never filed as a user preference.
func TestDiffRosters_PreDeclaredByArtifactLabelsAOneSidedSeatFromDeclared(t *testing.T) {
	plain := plainRoster()
	fromRepo := plain
	fromRepo.Repo = mustDecl(t, SourceRepo, testRepoSource, `{"reviewers":{"commit-reviewer-sec-audit":{}}}`)
	_, applied := diffRoster(t, fromRepo)
	desired, _ := diffRoster(t, plain)
	for i := range applied.Roster.Seats {
		applied.Roster.Seats[i].DeclaredBy = ""
	}

	got := DiffRosters(applied, desired)
	checkBucket(t, "Unexplained", got.Unexplained, []string{
		"commit-reviewer-sec-audit: registered on the applied side, absent now (a declared seat; the declaring layer is not recorded — the artifact predates declared_by)",
		"tiers.free.leaves: applied commit-reviewer-a commit-reviewer-b commit-reviewer-c commit-reviewer-d commit-reviewer-sec-audit, " +
			"now commit-reviewer-a commit-reviewer-b commit-reviewer-c commit-reviewer-d (derived from the seat differences: commit-reviewer-sec-audit)",
		"panel.leaf_roles[commit-reviewer-sec-audit]: applied {role r1_redundant, lens block_finder}, now (no entry) " +
			"(derived from the seat differences: commit-reviewer-sec-audit)",
	})
	checkBucket(t, "UserExplained", got.UserExplained, nil)
	checkBucket(t, "UserOnlySeats", got.UserOnlySeats, nil)

	// A shipped seat on one side alone keeps its label (a synthetic seat:
	// the shipped base itself is fixed).
	shipped := *applied
	shipped.Roster.Seats = append(slices.Clone(applied.Roster.Seats), RosterSeat{ID: "commit-reviewer-z", Active: false, Tier: "premium", Role: "r1_redundant", Lens: "block_finder"})
	got = DiffRosters(&shipped, desired)
	if len(got.UserExplained) != 0 || !bucketHas(got.Unexplained, "commit-reviewer-z: registered on the applied side, absent now (a shipped seat: the shipped base differs)") {
		t.Errorf("a shipped seat on one side alone keeps the shipped-base label, unexplained: %v / %v", got.Unexplained, got.UserExplained)
	}

	// The same seat on both sides: the applied artifact records no layer, so
	// the difference is named for what it is — never read as a layer move.
	sameDesired, sameApplied := diffRoster(t, fromRepo)
	for i := range sameApplied.Roster.Seats {
		sameApplied.Roster.Seats[i].DeclaredBy = ""
	}
	got = DiffRosters(sameApplied, sameDesired)
	checkBucket(t, "Unexplained", got.Unexplained, []string{
		"commit-reviewer-sec-audit: the applied artifact records no declaring layer (it predates declared_by); the compiled roster declares it by \"repo\"",
	})
	checkBucket(t, "UserExplained", got.UserExplained, nil)
}

// TestDiffRosters_AUserDeclaredSeatOverriddenByTheRepoLayerStaysUnexplained
// pins the third pre-commit review's S3. A one-sided seat used to be
// classified from declared_by alone: a seat the USER layer declared but the
// REPO layer overrode (a repo-sourced key on it) was filed as a user
// preference when it disappeared, and joined UserOnlySeats — so doctor
// explained a repo-layer value as "sourced from the user layer" and advised
// the repo-only mode for it. The declaring layer accounts for the seat's
// EXISTENCE only; a repo-sourced key on it keeps the difference real drift.
func TestDiffRosters_AUserDeclaredSeatOverriddenByTheRepoLayerStaysUnexplained(t *testing.T) {
	const slot = "commit-reviewer-sec-audit"
	plain := plainRoster()

	// The applied side: the user layer declares the slot, the repo layer
	// overrides its role.
	appliedIn := plain
	appliedIn.User = mustDecl(t, SourceUser, testUserSource, `{"reviewers":{"`+slot+`":{}}}`)
	appliedIn.Repo = mustDecl(t, SourceRepo, testRepoSource, `{"reviewers":{"`+slot+`":{"role":"r3_security"}}}`)
	appliedRoster, applied := diffRoster(t, appliedIn)
	s, ok := applied.Roster.Seat(slot)
	if !ok || s.DeclaredBy != SourceUser || s.Sources[KeyRole] != SourceRepo {
		t.Fatalf("the fixture must be a user-declared seat whose role the repo layer sources: %+v", s)
	}
	if keys := repoSourcedKeys(s); !slices.Equal(keys, []string{KeyRole}) {
		t.Fatalf("repoSourcedKeys must name the role key only: %v", keys)
	}
	desired, desiredArt := diffRoster(t, plain)

	got := DiffRosters(applied, desired)
	want := slot + ": registered on the applied side, absent now (declared by the user layer; role from the repo layer)"
	if !bucketHas(got.Unexplained, want) {
		t.Errorf("the seat line must land in Unexplained and name the repo-sourced key:\nwant %q\nin   %v", want, got.Unexplained)
	}
	// The derived values follow the seat into the same bucket.
	if !bucketHas(got.Unexplained, "tiers.free.leaves: applied commit-reviewer-a commit-reviewer-b commit-reviewer-c commit-reviewer-d "+slot+", "+
		"now commit-reviewer-a commit-reviewer-b commit-reviewer-c commit-reviewer-d (derived from the seat differences: "+slot+")") {
		t.Errorf("the tier-leaf difference must follow the seat into Unexplained: %v", got.Unexplained)
	}
	if !bucketHas(got.Unexplained, "panel.leaf_roles["+slot+"]: applied {role r3_security, lens block_finder}, now (no entry) "+
		"(derived from the seat differences: "+slot+")") {
		t.Errorf("the leaf_roles difference must follow the seat into Unexplained: %v", got.Unexplained)
	}
	checkBucket(t, "UserExplained", got.UserExplained, nil)
	checkBucket(t, "ModelUserExplainedSeats", got.ModelUserExplainedSeats, nil)
	checkBucket(t, "UserOnlySeats", got.UserOnlySeats, nil)
	if got.LegacySelectorSided {
		t.Errorf("no legacy selector is bound on either side")
	}

	// The same seat appearing now (the user layer added it on this machine
	// and the repo layer overrides a key) is real drift for the same reason.
	got = DiffRosters(desiredArt, appliedRoster)
	if !bucketHas(got.Unexplained, slot+": registered now, absent from the applied roster (declared by the user layer; role from the repo layer)") {
		t.Errorf("the seat line must land in Unexplained on the other side too: %v", got.Unexplained)
	}
	checkBucket(t, "UserOnlySeats", got.UserOnlySeats, nil)

	// A user-declared seat the repo layer does NOT override is still a user
	// preference (the existing contract), whatever the user layer puts on it.
	userOnlyIn := plain
	userOnlyIn.User = mustDecl(t, SourceUser, testUserSource, `{"reviewers":{"`+slot+`":{"alias":"audit"}}}`)
	_, userOnly := diffRoster(t, userOnlyIn)
	got = DiffRosters(userOnly, desired)
	if !bucketHas(got.UserExplained, slot+": registered on the applied side, absent now (declared by the user layer)") || !slices.Equal(got.UserOnlySeats, []string{slot}) {
		t.Errorf("a user-declared seat with no repo-sourced key stays user-explained: %v / %v", got.UserExplained, got.UserOnlySeats)
	}
}

// TestDiffRosters_OnlyMetadataIsNotAnEffectiveChange pins the distinction the
// mission names: a bare `roster.layers.user.present` difference must never
// read as a model or roster change.
func TestDiffRosters_OnlyMetadataIsNotAnEffectiveChange(t *testing.T) {
	plain := plainRoster()
	_, applied := diffRoster(t, plain)
	withLayer := plain
	withLayer.User = mustDecl(t, SourceUser, testUserSource, `{}`)
	desired, desiredArt := diffRoster(t, withLayer)

	got := DiffRosters(applied, desired)
	if got.Empty() {
		t.Fatalf("a layer presence difference IS a difference (the bytes differ)")
	}
	if !got.OnlyMetadata() {
		t.Fatalf("a layer-presence-only difference must be metadata only: %+v", got)
	}
	// And the effective rosters on both sides are the same seats with the
	// same bindings and the same tiers.
	if !reflect.DeepEqual(applied.Roster.Seats, desiredArt.Roster.Seats) || !reflect.DeepEqual(applied.Tiers, desiredArt.Tiers) {
		t.Errorf("a metadata-only difference must change no seat and no tier")
	}
	if got, want := strings.Join(got.MetadataLayers(), ","), "user"; got != want {
		t.Errorf("MetadataLayers = %q, want %q (the layer that differs)", got, want)
	}
}

// S4: MetadataLayers names the layer whose recorded source or presence
// differs, so a diagnostic can label a metadata-only difference by it — a
// user-layer difference is this machine's operator preference, a repo-layer
// one is the artifact having been compiled under another repository state,
// and both layers are named as both. Nothing differs, nothing is named.
func TestDiffRosters_MetadataLayersNamesTheLayerThatDiffers(t *testing.T) {
	plain := plainRoster()
	_, applied := diffRoster(t, plain)

	withUser, withRepo := plain, plain
	withUser.User = mustDecl(t, SourceUser, testUserSource, `{}`)
	withRepo.Repo = mustDecl(t, SourceRepo, testRepoSource, `{}`)
	both := plain
	both.User, both.Repo = mustDecl(t, SourceUser, testUserSource, `{}`), mustDecl(t, SourceRepo, testRepoSource, `{}`)

	for _, tc := range []struct {
		name  string
		layer RosterInput
		want  string
	}{
		{"user layer", withUser, "user"},
		{"repo layer", withRepo, "repo"},
		{"user and repo layers", both, "user,repo"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			got := DiffRosters(applied, compileOK(t, tc.layer))
			if !got.OnlyMetadata() {
				t.Fatalf("fixture guard: a bare declaration file must change no seat, model, tier, mode or fallback: %+v", got)
			}
			if got, want := strings.Join(got.MetadataLayers(), ","), tc.want; got != want {
				t.Errorf("MetadataLayers = %q, want %q; metadata %v", got, want, got)
			}
		})
	}
	if got := DiffRosters(applied, compileOK(t, plain)); len(got.MetadataLayers()) != 0 {
		t.Errorf("an applied = desired roster names no layer; got %v", got.MetadataLayers())
	}
}

// TestDiffRosters_CorruptionAndMissingSidesStayRealDrift covers the states
// that no layer change explains: a hand-edited artifact (its tiers disagree
// with its own seats, or a shipped-base field moved) and a missing side.
func TestDiffRosters_CorruptionAndMissingSidesStayRealDrift(t *testing.T) {
	desired, applied := diffRoster(t, plainRoster())

	hand := *applied
	hand.Tiers = slices.Clone(applied.Tiers)
	hand.Tiers[0].Leaves = []string{"commit-reviewer-a", "commit-reviewer-b", "commit-reviewer-c"}
	got := DiffRosters(&hand, desired)
	checkBucket(t, "Unexplained", got.Unexplained, []string{
		"tiers.free.leaves: applied commit-reviewer-a commit-reviewer-b commit-reviewer-c, now commit-reviewer-a commit-reviewer-b commit-reviewer-c commit-reviewer-d — " +
			"the applied tier disagrees with the applied roster's own seats (commit-reviewer-a commit-reviewer-b commit-reviewer-c commit-reviewer-d); the artifact was edited or truncated",
	})
	checkBucket(t, "UserExplained", got.UserExplained, nil)

	hand = *applied
	hand.FailFast = !applied.FailFast
	got = DiffRosters(&hand, desired)
	if !reflect.DeepEqual(got.Unexplained, []string{"shipped-base field(s) differ: fail_fast"}) {
		t.Errorf("a shipped-base field difference must be real drift: %+v", got)
	}

	got = DiffRosters(nil, desired)
	if !reflect.DeepEqual(got.Unexplained, []string{"the applied or the desired roster is missing"}) {
		t.Errorf("a missing side must be real drift: %+v", got)
	}
	got = DiffRosters(applied, nil)
	if !reflect.DeepEqual(got.Unexplained, []string{"the applied or the desired roster is missing"}) {
		t.Errorf("a missing desired roster must be real drift: %+v", got)
	}
}

// TestDiffRosters_TopLevelSchemaVersionIsCompared pins S1: the artifact's
// top-level schema_version is a shipped-base field like fail_fast. A
// difference there used to be invisible to the diff — an applied artifact
// at another version compared as "in sync" with a fresh compile. The loader
// refuses an unsupported version outright, so the difference is never
// classified as layer metadata.
func TestDiffRosters_TopLevelSchemaVersionIsCompared(t *testing.T) {
	desired, applied := diffRoster(t, plainRoster())

	control := DiffRosters(applied, desired)
	if !control.Empty() {
		t.Fatalf("fixture guard: applied = desired must be an empty diff: %+v", control)
	}

	hand := *applied
	hand.SchemaVersion = applied.SchemaVersion + 1
	got := DiffRosters(&hand, desired)
	if !reflect.DeepEqual(got.Unexplained, []string{"shipped-base field(s) differ: schema_version"}) {
		t.Errorf("a top-level schema_version difference must be real drift, named like every other shipped-base field: %+v", got)
	}
	checkBucket(t, "UserExplained", got.UserExplained, nil)
	checkBucket(t, "Metadata", got.Metadata, nil)
	if got.OnlyMetadata() {
		t.Errorf("a schema_version difference must never read as layer metadata: %+v", got)
	}

	// In step on both sides: no line. (The desired side is compared as an
	// artifact, so a compiler that moved the version would move both.)
	other, otherArt := diffRoster(t, plainRoster())
	otherArt.SchemaVersion = applied.SchemaVersion
	if got := DiffRosters(otherArt, other); !got.Empty() {
		t.Errorf("an equal schema_version on both sides must add no line: %+v", got)
	}
}

// TestRosterSeat_Describe pins the per-seat provenance line doctor prints:
// every key tagged with its contribution source and the model binding stated
// truthfully — "inherits the session model" exactly when the seat is
// unresolved AND the fallback is selected.
func TestRosterSeat_Describe(t *testing.T) {
	plain := plainRoster()
	refused := artifactOf(t, compileOK(t, plain)).Roster
	inherits := plain
	inherits.SessionModelFallback = true
	underFallback := artifactOf(t, compileOK(t, inherits)).Roster
	literal := artifactOf(t, compileOK(t, withUserModel(t, "m-user"))).Roster

	if got := mustSeat(t, refused, "commit-reviewer-a").Describe(false); got !=
		"commit-reviewer-a: active[shipped] tier free role r2_contract_data[shipped] lens contract_data[shipped] order 10[shipped] model selector {file:./.local/config/agent-model/commit-reviewer-a} [unresolved] — refused until a model is configured" {
		t.Errorf("an unresolved seat without the fallback:\n got %s", got)
	}
	if got := mustSeat(t, underFallback, "commit-reviewer-a").Describe(true); got !=
		"commit-reviewer-a: active[shipped] tier free role r2_contract_data[shipped] lens contract_data[shipped] order 10[shipped] model: inherits the session model (unresolved [unresolved])" {
		t.Errorf("an unresolved seat under the fallback:\n got %s", got)
	}
	if got := mustSeat(t, literal, "commit-reviewer-a").Describe(false); got !=
		`commit-reviewer-a: active[shipped] tier free role r2_contract_data[shipped] lens contract_data[shipped] order 10[shipped] model literal "m-user" [user]` {
		t.Errorf("a literal-bound seat:\n got %s", got)
	}
	if got := mustSeat(t, refused, "commit-reviewer-e").Describe(false); !strings.HasPrefix(got, "commit-reviewer-e: inactive[shipped] tier premium ") {
		t.Errorf("an inactive seat must say so:\n got %s", got)
	}

	declared := plain
	declared.Repo = mustDecl(t, SourceRepo, testRepoSource, `{"reviewers":{"commit-reviewer-sec-audit":{"alias":"audit"}}}`)
	got := mustSeat(t, artifactOf(t, compileOK(t, declared)).Roster, "commit-reviewer-sec-audit").Describe(false)
	want := "commit-reviewer-sec-audit: active[default] (declared by the repo layer) tier free role r1_redundant[default] lens block_finder[default] order 100[default] alias audit[repo] model selector {file:./.local/config/agent-model/commit-reviewer-sec-audit} [unresolved] — refused until a model is configured"
	if got != want {
		t.Errorf("a declared seat:\n got %s\nwant %s", got, want)
	}
}

func mustSeat(t *testing.T, r RosterSection, id string) RosterSeat {
	t.Helper()
	s, ok := r.Seat(id)
	if !ok {
		t.Fatalf("seat %q not registered", id)
	}
	return s
}

// TestRosterSection_SessionModelSeats pins Decision 7.5's data source: the
// seats that inherit the session model are the ACTIVE unresolved seats of a
// COMPILED roster with the fallback selected — never an inactive seat, never
// a seat without the fallback.
func TestRosterSection_SessionModelSeats(t *testing.T) {
	plain := plainRoster()
	if got := artifactOf(t, compileOK(t, plain)).Roster.SessionModelSeats(); len(got) != 0 {
		t.Errorf("without the fallback no seat inherits the session model: %v", got)
	}
	underFallback := plain
	underFallback.SessionModelFallback = true
	underFallback.User = mustDecl(t, SourceUser, testUserSource, `{"reviewers":{"commit-reviewer-a":{"model":"m-user"}}}`)
	got := artifactOf(t, compileOK(t, underFallback)).Roster.SessionModelSeats()
	if !reflect.DeepEqual(got, []string{"commit-reviewer-b", "commit-reviewer-c", "commit-reviewer-d"}) {
		t.Errorf("the active unresolved seats in rank order (a is literal-bound, e inactive): %v", got)
	}
	uncompiled := RosterSection{Compiled: false, SessionModelFallback: true, Seats: []RosterSeat{{ID: "commit-reviewer-a", Active: true}}}
	if got := uncompiled.SessionModelSeats(); len(got) != 0 {
		t.Errorf("an uncompiled roster has no inheriting seat: %v", got)
	}
}
