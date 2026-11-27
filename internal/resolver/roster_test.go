package resolver

import (
	"encoding/json"
	"errors"
	"sort"
	"strconv"
	"strings"
	"testing"

	corpus "github.com/vhqtvn/vh-agent-harness"
)

// Display paths used as layer provenance by the test fixtures. They mirror
// the real locations without touching either: the resolver is pure.
const (
	testUserSource = "~/.config/vh-agent-harness/review-roster.json"
	testRepoSource = ".opencode/repo-configs/review-roster.json"
)

// loadShippedBase parses the real shipped base out of the embedded corpus,
// so every compile rule is proven against the bytes installs receive.
func loadShippedBase(t *testing.T) *BaseRoster {
	t.Helper()
	raw, err := corpus.CoreFS.ReadFile(corpus.CoreDir + "/.opencode/config/review-tiers.json")
	if err != nil {
		t.Fatalf("read shipped base from corpus: %v", err)
	}
	b, err := ParseBaseRoster(raw)
	if err != nil {
		t.Fatalf("ParseBaseRoster(shipped base): %v", err)
	}
	return b
}

func mustDecl(t *testing.T, layer, source, raw string) *LayerDeclarations {
	t.Helper()
	d, err := ParseRosterDeclarations(layer, source, []byte(raw))
	if err != nil {
		t.Fatalf("ParseRosterDeclarations(%s): %v", layer, err)
	}
	return d
}

func errOf(t *testing.T, name string, err error, wantSub string) {
	t.Helper()
	if err == nil {
		t.Fatalf("%s: expected an error, got nil", name)
	}
	if wantSub != "" && !strings.Contains(err.Error(), wantSub) {
		t.Fatalf("%s: error %q does not mention %q", name, err.Error(), wantSub)
	}
}

// ── shipped base ────────────────────────────────────────────────────────────

func TestParseBaseRoster_ShippedBase(t *testing.T) {
	b := loadShippedBase(t)
	if b.SchemaVersion != 2 || len(b.Tiers) != 2 {
		t.Fatalf("schema/tiers: got %d / %d", b.SchemaVersion, len(b.Tiers))
	}
	if b.Tiers[0].Name != "free" || b.Tiers[1].Name != "premium" || !b.Tiers[1].Disabled {
		t.Fatalf("tiers: %+v", b.Tiers)
	}
	if len(b.Panel.Roles) != 5 || len(b.Panel.Lenses) != 4 || len(b.Panel.LeafRoles) != 5 {
		t.Fatalf("panel capacity: roles=%d lenses=%d leaf_roles=%d", len(b.Panel.Roles), len(b.Panel.Lenses), len(b.Panel.LeafRoles))
	}
	if lr := b.Panel.LeafRoles["commit-reviewer-a"]; lr.Role != "r2_contract_data" || lr.Lens != "contract_data" {
		t.Fatalf("seat a assignment: %+v", lr)
	}
	if !b.FailFast || b.EscalationPolicy != "all_approve" || b.LightweightReview == nil {
		t.Fatalf("scalars: %+v", b)
	}
}

// TestCompiledRoster_ArtifactDropsInertPanelSubkeys (N6) is the re-targeted
// form of the old parse-level check, which was vacuous: it looked the three
// inert subkeys up in BasePanel.Roles, where they never lived, and the parsed
// panel has no field that could hold them anyway. This one targets the bytes
// installs receive and first proves the FIXTURE carries the subkeys and the
// comment carriers, so it cannot pass on a base that lacks them.
func TestCompiledRoster_ArtifactDropsInertPanelSubkeys(t *testing.T) {
	baseRaw, err := corpus.CoreFS.ReadFile(corpus.CoreDir + "/.opencode/config/review-tiers.json")
	if err != nil {
		t.Fatalf("read shipped base from corpus: %v", err)
	}
	banned := []string{"class_ownership", "quorum", "escalation", "_comment"}
	for _, key := range banned {
		if !strings.Contains(string(baseRaw), `"`+key+`"`) {
			t.Fatalf("fixture guard: the shipped base is expected to carry %q; without it the test would be vacuous", key)
		}
	}
	artifact, err := compileOK(t, RosterInput{Mode: RosterModeInherit}).MarshalArtifact()
	if err != nil {
		t.Fatalf("marshal: %v", err)
	}
	for _, key := range banned {
		if strings.Contains(string(artifact), `"`+key+`"`) {
			t.Errorf("inert/comment key %q must never reach the artifact", key)
		}
	}
	var doc struct {
		Panel map[string]json.RawMessage `json:"panel"`
	}
	if err := json.Unmarshal(artifact, &doc); err != nil {
		t.Fatalf("artifact is not JSON: %v", err)
	}
	keys := make([]string, 0, len(doc.Panel))
	for k := range doc.Panel {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	if got, want := strings.Join(keys, ","), "leaf_roles,lenses,roles"; got != want {
		t.Fatalf("artifact panel keys = %q, want exactly %q", got, want)
	}
}

// TestParseBaseRoster_RejectsNullRootDocument is the base half of the B2
// regression. A `null` document was accepted by encoding/json and surfaced
// only as a misleading "has no panel section" diagnostic; it is now rejected
// with a typed cause (the seam's wrapper names the file — see
// TestSeamRoster_NullRootDocumentFailsClosed), as is every other non-object
// root.
func TestParseBaseRoster_RejectsNullRootDocument(t *testing.T) {
	for _, raw := range []string{"null", " null\n", "// the file was emptied\nnull", "/* c */ null"} {
		_, err := ParseBaseRoster([]byte(raw))
		errOf(t, raw, err, "is `null`")
		errOf(t, raw, err, "re-run `vh-agent-harness update`")
		if !errors.Is(err, errNullRootDocument) {
			t.Fatalf("%s: the cause must be errNullRootDocument, got %v", raw, err)
		}
	}
	for _, raw := range []string{"[]", `"base"`, "7", "true"} {
		_, err := ParseBaseRoster([]byte(raw))
		errOf(t, raw, err, "parse shipped base")
	}
}

// TestParseRosterDeclarations_RejectsNullRootDocument is the B2 regression for
// the declaration layers. A file holding only `null` used to parse as an
// EMPTY layer (jsonc.Parse turns a null document into an empty map) and
// silently inherit everything. It is now a hard error naming the file, for
// the user layer and the repo layer alike; every other non-object root is
// rejected too.
func TestParseRosterDeclarations_RejectsNullRootDocument(t *testing.T) {
	layers := []struct{ name, source string }{{SourceUser, testUserSource}, {SourceRepo, testRepoSource}}
	for _, layer := range layers {
		for _, raw := range []string{"null", " null\n", "// nothing declared yet\nnull", "/* c */ null"} {
			_, err := ParseRosterDeclarations(layer.name, layer.source, []byte(raw))
			errOf(t, layer.name+" "+raw, err, "is `null`")
			errOf(t, layer.name+" "+raw, err, layer.source)
			if !errors.Is(err, errNullRootDocument) {
				t.Fatalf("%s %s: the cause must be errNullRootDocument, got %v", layer.name, raw, err)
			}
		}
		for _, raw := range []string{"[]", `"x"`, "42", "true"} {
			_, err := ParseRosterDeclarations(layer.name, layer.source, []byte(raw))
			errOf(t, layer.name+" "+raw, err, "invalid JSON")
			errOf(t, layer.name+" "+raw, err, layer.source)
		}
	}
	// An explicit empty object (whitespace included) is still a valid empty layer.
	if d := mustDecl(t, SourceRepo, testRepoSource, "{\n}"); d.Count != nil || len(d.Reviewers) != 0 {
		t.Fatalf("{} must parse as an empty layer: %+v", d)
	}
}

func TestParseBaseRoster_RejectsIncompletePanel(t *testing.T) {
	const noPanel = `{"schema_version":2,"tiers":[{"name":"free","leaves":["commit-reviewer-a"]}]}`
	_, err := ParseBaseRoster([]byte(noPanel))
	errOf(t, "no panel", err, "has no panel section")

	const half = `{"schema_version":2,"tiers":[{"name":"free","leaves":["commit-reviewer-a"]}],
	  "panel":{"roles":{"r1_redundant":{"description":"d"}},"lenses":{"block_finder":{"finding_classes":["*"]}},
	  "leaf_roles":{"commit-reviewer-a":{"role":"r1_redundant"}}}}`
	_, err = ParseBaseRoster([]byte(half))
	errOf(t, "half entry", err, "is a half entry")

	const badRole = `{"schema_version":2,"tiers":[{"name":"free","leaves":["commit-reviewer-a"]}],
	  "panel":{"roles":{"r1_redundant":{"description":"d"}},"lenses":{"block_finder":{"finding_classes":["*"]}},
	  "leaf_roles":{"commit-reviewer-a":{"role":"r9_ghost","lens":"block_finder"}}}}`
	_, err = ParseBaseRoster([]byte(badRole))
	errOf(t, "undefined role", err, "references undefined role")

	const dup = `{"schema_version":2,"tiers":[{"name":"free","leaves":["commit-reviewer-a"]},{"name":"premium","leaves":["commit-reviewer-a"]}],
	  "panel":{"roles":{"r1_redundant":{}},"lenses":{"block_finder":{}},"leaf_roles":{}}}`
	_, err = ParseBaseRoster([]byte(dup))
	errOf(t, "duplicate leaf", err, "more than one place")

	_, err = ParseBaseRoster([]byte(`{not json`))
	errOf(t, "malformed", err, "parse shipped base")
}

// ── sparse declarations ─────────────────────────────────────────────────────

func TestParseRosterDeclarations_EmptyDocumentIsEmptyLayer(t *testing.T) {
	for _, raw := range []string{"", "   \n", "\t"} {
		d, err := ParseRosterDeclarations(SourceRepo, testRepoSource, []byte(raw))
		if err != nil {
			t.Fatalf("raw %q: %v", raw, err)
		}
		if d.Count != nil || len(d.Reviewers) != 0 {
			t.Fatalf("raw %q: expected an empty layer, got %+v", raw, d)
		}
	}
}

func TestParseRosterDeclarations_AcceptsJSONCAndEveryExceptionKey(t *testing.T) {
	d := mustDecl(t, SourceRepo, testRepoSource, `{
		// one project-named slot and one shipped-seat override
		"_comment": "a comment carrier, ignored",
		"count": 3,
		"reviewers": {
			"commit-reviewer-sec-audit": { "model": "provider-a/model-b", "order": 15, },
			"commit-reviewer-a": { "active": true, "role": "r3_security", "lens": "security", "alias": "sec", },
		},
	}`)
	if d.Layer != SourceRepo || d.Source != testRepoSource || d.Count == nil || *d.Count != 3 {
		t.Fatalf("layer header: %+v", d)
	}
	slot := d.Reviewers["commit-reviewer-sec-audit"]
	if slot == nil || slot.Model.Value != "provider-a/model-b" || slot.Order.Value != 15 || slot.Active != nil {
		t.Fatalf("declared slot: %+v", slot)
	}
	a := d.Reviewers["commit-reviewer-a"]
	if a == nil || !a.Active.Value || a.Role.Value != "r3_security" || a.Lens.Value != "security" || a.Alias.Value != "sec" || a.Model != nil {
		t.Fatalf("seat a: %+v", a)
	}
}

func TestParseRosterDeclarations_ResetMarkerSpellings(t *testing.T) {
	d := mustDecl(t, SourceUser, testUserSource, `{"reviewers":{
		"commit-reviewer-c": {"role":"@reset","lens":{"$reset":"shipped"},"order":"@reset","alias":{"$reset":"shipped"},"model":"@reset","active":"@reset"}}}`)
	c := d.Reviewers["commit-reviewer-c"]
	for name, f := range map[string]bool{
		"role": c.Role.Reset, "lens": c.Lens.Reset, "order": c.Order.Reset,
		"alias": c.Alias.Reset, "model": c.Model.Reset, "active": c.Active.Reset,
	} {
		if !f {
			t.Errorf("%s: expected the typed reset marker", name)
		}
	}
	if c.Role.Value != "" || c.Order.Value != 0 {
		t.Fatalf("a reset carries no value: %+v", c)
	}
}

func TestParseRosterDeclarations_NullIsNotAReset(t *testing.T) {
	for _, raw := range []string{
		`{"reviewers":{"commit-reviewer-a":{"role":null}}}`,
		`{"reviewers":{"commit-reviewer-a":{"active":null}}}`,
		`{"count":null}`,
		`{"reviewers":null}`,
	} {
		_, err := ParseRosterDeclarations(SourceRepo, testRepoSource, []byte(raw))
		if err == nil {
			t.Errorf("%s: null must be a parse error", raw)
		}
	}
	_, err := ParseRosterDeclarations(SourceRepo, testRepoSource, []byte(`{"reviewers":{"commit-reviewer-a":{"role":null}}}`))
	errOf(t, "null role", err, "null is not a reset marker")
}

func TestParseRosterDeclarations_FailsClosedOnUnknownKeys(t *testing.T) {
	_, err := ParseRosterDeclarations(SourceRepo, testRepoSource, []byte(`{"count":3,"reviewers":{},"tiers":[]}`))
	errOf(t, "top-level", err, `unknown top-level key "tiers"`)
	_, err = ParseRosterDeclarations(SourceRepo, testRepoSource, []byte(`{"reviewers":{"commit-reviewer-a":{"roles":"r3_security"}}}`))
	errOf(t, "exception key", err, `unknown exception key`)
}

func TestParseRosterDeclarations_FailsClosedOnWrongTypes(t *testing.T) {
	cases := map[string]string{
		`{"reviewers":{"commit-reviewer-a":{"active":"yes"}}}`:     "must be a JSON boolean (got string)",
		`{"reviewers":{"commit-reviewer-a":{"order":1.5}}}`:        "without a fractional part",
		`{"reviewers":{"commit-reviewer-a":{"order":"10"}}}`:       "must be a JSON integer (got string)",
		`{"reviewers":{"commit-reviewer-a":{"role":7}}}`:           "must be a string (got number)",
		`{"reviewers":{"commit-reviewer-a":{"model":5}}}`:          "must be a model string (got number)",
		`{"reviewers":{"commit-reviewer-a":{"alias":" padded "}}}`: "without surrounding whitespace",
		`{"count":"3"}`:                          "must be a JSON integer (got string)",
		`{"reviewers":[]}`:                       "reviewers must be an object",
		`{"reviewers":{"commit-reviewer-a":[]}}`: "must be an object of exception keys",
		`{"reviewers":{"commit-reviewer-a":{"role":{"$reset":"other"}}}}`:         "object values are only valid as the reset marker",
		`{"reviewers":{"commit-reviewer-a":{"role":{"$reset":"shipped","x":1}}}}`: "object values are only valid as the reset marker",
		`[1,2]`:       "invalid JSON",
		`{"count":1,`: "invalid JSON",
	}
	for raw, want := range cases {
		_, err := ParseRosterDeclarations(SourceRepo, testRepoSource, []byte(raw))
		errOf(t, raw, err, want)
	}
}

func TestParseRosterDeclarations_CountRange(t *testing.T) {
	for n := MinActiveReviewers; n <= MaxActiveReviewers; n++ {
		d := mustDecl(t, SourceRepo, testRepoSource, `{"count":`+strconv.Itoa(n)+`}`)
		if *d.Count != n {
			t.Fatalf("count %d: got %d", n, *d.Count)
		}
	}
	for _, n := range []int{0, 1, 6, -2} {
		_, err := ParseRosterDeclarations(SourceRepo, testRepoSource, []byte(`{"count":`+strconv.Itoa(n)+`}`))
		errOf(t, "count out of range", err, "must be an integer in [2, 5]")
	}
}

func TestParseRosterDeclarations_ReviewerIDGrammar(t *testing.T) {
	for _, id := range []string{"commit-reviewer-sec-audit", "commit-reviewer-perf2", "commit-reviewer-a", "commit-reviewer-a-1"} {
		d := mustDecl(t, SourceRepo, testRepoSource, `{"reviewers":{"`+id+`":{"alias":"x"}}}`)
		if d.Reviewers[id] == nil {
			t.Fatalf("%s: expected a valid reviewer ID", id)
		}
	}
	for _, id := range []string{"commit-reviewer-Sec", "reviewer-a", "commit-reviewer-", "commit-reviewer-sec_audit", "commit-reviewer-9lives", "commit-reviewer-a..b"} {
		_, err := ParseRosterDeclarations(SourceRepo, testRepoSource, []byte(`{"reviewers":{"`+id+`":{"alias":"x"}}}`))
		errOf(t, id, err, "not a valid reviewer agent ID")
	}
}

func TestParseRosterDeclarations_ModelNeverCarriesAFilePointer(t *testing.T) {
	// A hand-written {file:...} pointer could dangle and fail the whole
	// OpenCode config load, so it is not declarable.
	_, err := ParseRosterDeclarations(SourceRepo, testRepoSource, []byte(`{"reviewers":{"commit-reviewer-a":{"model":"{file:./.local/config/agent-model/x}"}}}`))
	errOf(t, "file pointer", err, "file-indirected model pointers are not declarable")
	_, err = ParseRosterDeclarations(SourceRepo, testRepoSource, []byte(`{"reviewers":{"commit-reviewer-a":{"model":"a b"}}}`))
	errOf(t, "whitespace", err, "must not contain whitespace")
}
