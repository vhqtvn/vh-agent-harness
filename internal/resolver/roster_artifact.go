package resolver

// Reviewer-roster compiler, part 2: the generated artifact and its
// human-readable preview. Both derive ONLY from a CompiledRoster, so the
// bytes `update` writes and the text `--dry-run` prints can never disagree.
//
// The artifact types are exported so the diagnostics (doctor, guide) can read
// the APPLIED roster back — the state a live review reads — and compare it
// with a fresh compile (the DESIRED state on this machine) without
// re-deriving the file format. The exported names carry the same JSON as the
// artifact always has; `declared_by` is the one additive seat field.

import (
	"bytes"
	"encoding"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"reflect"
	"slices"
	"strconv"
	"strings"
	"unicode/utf8"
)

const (
	// rosterCompilerVersion identifies the artifact's compiler contract.
	rosterCompilerVersion = "review-roster/1"
	// rosterArtifactSchemaVersion keeps the shipped base's legacy shape
	// (tiers + panel roles/lenses/leaf_roles) so existing roster consumers
	// parse the artifact unchanged; the `roster` section is additive.
	rosterArtifactSchemaVersion = 2
	// rosterSectionSchemaVersion versions the additive `roster` section.
	rosterSectionSchemaVersion = 1
)

// RosterArtifact is the generated effective roster: the shipped base's
// legacy shape with the inert panel subkeys (class_ownership, quorum,
// escalation) and every comment key dropped, plus the additive `roster`
// section carrying per-seat values and per-key contribution sources.
type RosterArtifact struct {
	SchemaVersion       int                `json:"schema_version"`
	Generated           RosterGenerated    `json:"generated"`
	Tiers               []RosterTier       `json:"tiers"`
	FailFast            bool               `json:"fail_fast"`
	EscalationPolicy    string             `json:"escalation_policy"`
	FindingsCombination string             `json:"findings_combination"`
	Panel               RosterPanel        `json:"panel"`
	LightweightReview   *LightweightReview `json:"lightweight_review,omitempty"`
	Roster              RosterSection      `json:"roster"`
}

type RosterGenerated struct {
	By       string `json:"by"`
	Compiler string `json:"compiler"`
	Note     string `json:"note"`
}

type RosterTier struct {
	Name                  string   `json:"name"`
	Description           string   `json:"description"`
	Leaves                []string `json:"leaves"`
	WithinTierAggregation string   `json:"within_tier_aggregation"`
	Disabled              bool     `json:"disabled"`
}

type RosterPanel struct {
	Roles     map[string]RoleDef  `json:"roles"`
	Lenses    map[string]LensDef  `json:"lenses"`
	LeafRoles map[string]LeafRole `json:"leaf_roles"`
}

type RosterSection struct {
	SchemaVersion int `json:"schema_version"`
	// Compiled is true for every roster the compiler emitted. The corpus
	// placeholder seed carries false, so an uncompiled copy is mechanically
	// distinguishable from an effective roster.
	Compiled bool   `json:"compiled"`
	Mode     string `json:"mode"`
	// SessionModelFallback records whether capability
	// core/review-session-model-fallback is selected. When true, a seat whose
	// model binding is `unresolved` carries NO `model` key in opencode.jsonc
	// and inherits the calling session's model; the review consumers (the
	// orchestrator prompt and the reference loader) MUST disclose that by
	// seat. When false an unresolved seat keeps its
	// {file:./.local/config/agent-model/<id>} reference and the review is
	// refused until a model is configured.
	SessionModelFallback bool         `json:"session_model_fallback"`
	ActiveCount          int          `json:"active_count"`
	GeneralistCount      int          `json:"generalist_count"`
	Layers               RosterLayers `json:"layers"`
	Seats                []RosterSeat `json:"seats"`
}

type RosterLayers struct {
	User RosterLayer `json:"user"`
	Repo RosterLayer `json:"repo"`
}

type RosterLayer struct {
	Source  string `json:"source"`
	Present bool   `json:"present"`
}

// RosterSeat carries one registered seat (active or inactive).
type RosterSeat struct {
	ID       string `json:"id"`
	Declared bool   `json:"declared"`
	// DeclaredBy names the layer that declared a project-named seat ("user"
	// or "repo"; empty for a shipped seat). It is the provenance a diff
	// needs to attribute a seat that exists on only one side of a compile.
	DeclaredBy string            `json:"declared_by,omitempty"`
	Active     bool              `json:"active"`
	Tier       string            `json:"tier"`
	Role       string            `json:"role"`
	Lens       string            `json:"lens"`
	Order      int               `json:"order"`
	Alias      string            `json:"alias,omitempty"`
	Model      RosterModel       `json:"model"`
	Sources    map[string]string `json:"sources"`
}

type RosterModel struct {
	Binding string `json:"binding"`
	Value   string `json:"value,omitempty"`
	Path    string `json:"path,omitempty"`
}

// ActiveCount returns the number of active seats.
func (r *CompiledRoster) ActiveCount() int {
	return len(r.ActiveIDs())
}

// GeneralistCount returns the number of ACTIVE generalist seats.
func (r *CompiledRoster) GeneralistCount() int {
	n := 0
	for _, s := range r.Seats {
		if s.Active && s.IsGeneralist() {
			n++
		}
	}
	return n
}

// RosterRuntimeEvidence states what is and is not proven about a LIVE review
// reading the compiled roster. It is the ONE evidence clause every surface
// carries — the generated artifact's note (artifactNote) and the seam's
// legacy-override warning (internal/cli/seam.go) — so the two can never
// disagree. The mechanics are proven by the scripted-model canary
// (tests/e2e/review-roster-canary) at one pinned OpenCode tag; nothing that
// needs a real model is. README.agent.md, "Runtime acceptance canary", lists
// both sides in full.
const RosterRuntimeEvidence = "The mechanics are proven by the scripted-model canary (tests/e2e/review-roster-canary) at one pinned OpenCode tag; absorption of the orchestrator prompt, autonomous orchestration, review quality, a real model's refusal, and disclosure remain unverified."

// artifactNote is the provenance text carried in generated.note. It states
// the three-state model the diagnostics report: this file is the APPLIED
// state at the last `update`; the RUNNING state of a live opencode process is
// not observable here and stays on what that process loaded at startup.
const artifactNote = "GENERATED effective reviewer roster — do not hand-edit; `vh-agent-harness update` overwrites it. Compiled from the shipped base (.opencode/config/review-tiers.json), the optional user-level and repo-level sparse declarations, and the repo legacy model selectors. The per-key contribution source of every value is recorded in roster.seats[].sources; declared_by names the layer that declared a project-named seat. roster.session_model_fallback is the session-model fallback selection: when true, a seat whose model binding is `unresolved` inherits the calling session's model and the review must disclose that by seat; when false such a seat is refused until a model is configured. The commit-reviewer orchestrator prompt INSTRUCTS a live review to read this compiled roster alone as its roster source. " + RosterRuntimeEvidence + " This file describes the APPLIED state at the last `update`: a running opencode process keeps the agent blocks and model bindings it loaded at startup, so restart opencode after `update` — until then the running state is unknown."

// errRosterNotCompiled is the guard every artifact rendering shares: a
// CompiledRoster carries no shipped base unless CompileRoster built it, and
// dereferencing one would panic instead of reporting.
var errRosterNotCompiled = errors.New("the roster is not compiled: it carries no shipped base")

// buildArtifact converts a compiled roster into the serializable artifact.
// It fails (instead of dereferencing a nil base) for a roster that was not
// produced by CompileRoster — the same guard MarshalArtifact always had.
func (r *CompiledRoster) buildArtifact() (*RosterArtifact, error) {
	if r == nil || r.base == nil {
		return nil, errRosterNotCompiled
	}
	seats := make([]RosterSeat, 0, len(r.Seats))
	for _, s := range r.Seats {
		m := RosterModel{Binding: s.Model.Kind}
		switch s.Model.Kind {
		case ModelLiteral:
			m.Value = s.Model.Value
		case ModelSelector:
			m.Path = s.Model.Path
		}
		seats = append(seats, RosterSeat{
			ID: s.ID, Declared: s.Declared, DeclaredBy: s.DeclaredBy, Active: s.Active, Tier: s.Tier,
			Role: s.Role, Lens: s.Lens, Order: s.Order, Alias: s.Alias,
			Model: m,
			Sources: map[string]string{
				KeyActive: s.Sources.Active,
				KeyRole:   s.Sources.Role,
				KeyLens:   s.Sources.Lens,
				KeyOrder:  s.Sources.Order,
				KeyAlias:  s.Sources.Alias,
				KeyModel:  s.Sources.Model,
			},
		})
	}
	// A tier with no active leaf is OMITTED, never emitted with an empty
	// `leaves` array: the reference loader (tier_cascade.py) rejects a tier
	// that has no leaves. The [MinActiveReviewers, MaxActiveReviewers] gate
	// already guarantees at least one tier survives. Only the artifact drops
	// the empty tiers; CompiledRoster.Tiers keeps every tier with its
	// Disabled flag.
	tiers := make([]RosterTier, 0, len(r.Tiers))
	for _, t := range r.Tiers {
		if len(t.Leaves) == 0 {
			continue
		}
		tiers = append(tiers, RosterTier{
			Name: t.Name, Description: t.Description, Leaves: t.Leaves,
			WithinTierAggregation: t.WithinTierAggregation, Disabled: t.Disabled,
		})
	}
	// panel.leaf_roles lists EVERY registered seat (active and inactive) with
	// its resolved role/lens, mirroring the shipped base's convention.
	leafRoles := map[string]LeafRole{}
	for _, s := range r.Seats {
		leafRoles[s.ID] = LeafRole{Role: s.Role, Lens: s.Lens}
	}
	return &RosterArtifact{
		SchemaVersion: rosterArtifactSchemaVersion,
		Generated: RosterGenerated{
			By:       "vh-agent-harness update",
			Compiler: rosterCompilerVersion,
			Note:     artifactNote,
		},
		Tiers:               tiers,
		FailFast:            r.base.FailFast,
		EscalationPolicy:    r.base.EscalationPolicy,
		FindingsCombination: r.base.FindingsCombination,
		Panel:               RosterPanel{Roles: r.base.Panel.Roles, Lenses: r.base.Panel.Lenses, LeafRoles: leafRoles},
		LightweightReview:   r.base.LightweightReview,
		Roster: RosterSection{
			SchemaVersion:        rosterSectionSchemaVersion,
			Compiled:             true,
			Mode:                 string(r.Mode),
			SessionModelFallback: r.SessionModelFallback,
			ActiveCount:          r.ActiveCount(),
			GeneralistCount:      r.GeneralistCount(),
			Layers:               RosterLayers{User: RosterLayer(r.User), Repo: RosterLayer(r.Repo)},
			Seats:                seats,
		},
	}, nil
}

// Artifact returns the serializable form of the compiled roster — exactly
// what MarshalArtifact writes — for a caller that renders or compares the
// DESIRED roster in memory (doctor's applied-vs-desired view). The error is
// non-nil for a roster that carries no shipped base (see buildArtifact).
func (r *CompiledRoster) Artifact() (*RosterArtifact, error) {
	return r.buildArtifact()
}

// MarshalArtifact serializes the effective roster deterministically
// (4-space indent, trailing newline, map keys sorted). Identical inputs
// produce identical bytes.
func (r *CompiledRoster) MarshalArtifact() ([]byte, error) {
	a, err := r.buildArtifact()
	if err != nil {
		return nil, fmt.Errorf("review roster: cannot marshal an uncompiled roster (%w)", err)
	}
	out, err := json.MarshalIndent(a, "", "    ")
	if err != nil {
		return nil, fmt.Errorf("review roster: marshal artifact: %w", err)
	}
	return append(out, '\n'), nil
}

// ErrRosterUnrepresentable is wrapped by ParseRosterArtifact when the
// document satisfies the reference loader but carries a value the typed
// reader cannot hold (a tier name that is not a string, a provenance field
// of an unexpected type). Such an artifact is still one a live review
// dispatches; the diagnostics cannot classify it and say so.
var ErrRosterUnrepresentable = errors.New("the compiled artifact carries a value this reader cannot represent")

// ErrRosterMembershipInconsistent is wrapped by ParseRosterArtifact when the
// document breaks one of the reader's OWN rules AND the membership rule the
// reference loader raises on (validate_roster: "compiled review roster is
// inconsistent"). The loader refuses such a document before every dispatch,
// so a diagnostic must say a live review cannot dispatch it — never the
// reader-only wording, which describes a document the loader keeps
// dispatching. (A document that breaks only the membership rule is returned
// typed and consistent-looking; InconsistentMembership names it.)
var ErrRosterMembershipInconsistent = errors.New("the compiled artifact's active tiers and roster.seats disagree")

// RosterRefusalClass says who ELSE refuses a document ParseRosterArtifact
// refused: the wording of doctor and guide depends on it, because "doctor
// cannot read it" and "a live review cannot dispatch it" are two different
// facts and only the first is always true.
type RosterRefusalClass int

const (
	// RosterRefusalUnknown: err is not a refusal of ParseRosterArtifact.
	RosterRefusalUnknown RosterRefusalClass = iota
	// RosterRefusalConsumers: the reference loader raises on the document
	// before any dispatch (not JSON — an invalid UTF-8 byte sequence
	// included —, no `roster` section, a violated loader contract), so no
	// live review dispatches it.
	RosterRefusalConsumers
	// RosterRefusalReaderOnly: the reference loader ACCEPTS the document and
	// a live review keeps dispatching it; only this reader refuses it (a
	// roster section at another schema version, a seat id outside the
	// reviewer-id grammar, a value the typed reader cannot hold). This is
	// the documented divergence of README.agent.md, "Known limits in this
	// release". A document that ALSO breaks the membership rule is not in
	// this class: the loader raises on it, so it is refused as
	// RosterRefusalConsumers and wraps ErrRosterMembershipInconsistent.
	RosterRefusalReaderOnly
	// RosterRefusalLegacyPath: the document is not compiled and the
	// reference loader SKIPS it — a live review dispatches the legacy
	// two-file roster. Only this reader refuses it (a placeholder at a
	// roster section version this binary does not read).
	RosterRefusalLegacyPath
	// RosterRefusalUnestablished: this reader cannot parse the document and
	// cannot say what the reference loader does with it — a JSON text
	// carrying a NaN or Infinity literal, which Python's json accepts and
	// Go's encoding/json rejects; whether the loader dispatches it depends
	// on where the literal sits, and this reader does not tell the two
	// apart. Wording built on this class must claim neither outcome.
	RosterRefusalUnestablished
)

// rosterRefusal is the error ParseRosterArtifact returns: its message, its
// refusal class, and the error it wraps for errors.Is (the encoding/json
// error, ErrRosterUnrepresentable).
type rosterRefusal struct {
	class RosterRefusalClass
	msg   string
	err   error
}

func (e *rosterRefusal) Error() string { return e.msg }
func (e *rosterRefusal) Unwrap() error { return e.err }

// refuse wraps err as a refusal of the given class.
func refuse(class RosterRefusalClass, err error) error {
	return &rosterRefusal{class: class, msg: rosterOneLineOf(err.Error()), err: err}
}

// RosterRefusalOf classifies err: the class of a ParseRosterArtifact
// refusal, or RosterRefusalUnknown for any other error (nil included).
func RosterRefusalOf(err error) RosterRefusalClass {
	var r *rosterRefusal
	if errors.As(err, &r) {
		return r.class
	}
	return RosterRefusalUnknown
}

// RosterDocCompiled reports whether the document says `roster.compiled` is
// the JSON boolean true — read by the exact-key lookup every roster reader
// in this package shares with the reference loader (which reads
// `roster.get("compiled") is True`). A document that is not JSON, or whose
// `roster` section is not an object, is not compiled. The flag is read
// exactly; a key that differs from `compiled` only by case is ignored by
// both readers alike.
func RosterDocCompiled(raw []byte) bool {
	var root any
	if json.Unmarshal(raw, &root) != nil {
		return false
	}
	doc, ok := root.(map[string]any)
	if !ok {
		return false
	}
	rosterDoc, ok := doc["roster"].(map[string]any)
	if !ok {
		return false
	}
	return rosterDocCompiled(rosterDoc)
}

// rosterDocCompiled is the exact-key `compiled` lookup on a roster section.
func rosterDocCompiled(rosterDoc map[string]any) bool {
	compiled, _ := rosterDoc["compiled"].(bool)
	return compiled
}

// ParseRosterArtifact reads an artifact back. It fails closed on an input a
// review consumer could not safely dispatch, mirroring the reference loader
// (tier_cascade.py) at each of its steps:
//
//   - _read_compiled_roster: the bytes must be valid UTF-8 and valid JSON
//     holding an object with a `roster` section; anything else is refused,
//     never read as "empty". (The loader opens the file as text and lets
//     json.load run: an invalid UTF-8 byte sequence raises there.
//     encoding/json would substitute U+FFFD and accept it, so the reader
//     refuses it explicitly, first.);
//   - a document whose `roster.compiled` is not true is the corpus
//     placeholder: the loader never validates it, so neither does the reader
//     beyond the section-version guard, and the caller decides what a
//     non-compiled copy means for it;
//   - a COMPILED document is checked against every refusal of from_dict,
//     _parse_compiled_roster, _parse_panel and the roster rules of
//     validate_roster (LoaderRefusals), so a diagnostic never treats an
//     artifact the loader would refuse as an applied roster. The loader's
//     membership rule is deliberately separate: InconsistentMembership names
//     both sides of the disagreement, and doctor and guide run it before any
//     classification. For a document the reader refuses for a rule of its
//     own no typed artifact exists, so the reader runs that rule itself on
//     the raw document (docInconsistentMembership) and refuses the document
//     for both.
//
// The typed artifact is derived from EXACTLY the representation that was
// validated. Every check above reads the raw document by exact key, the way
// the loader's dict lookups do; the typed decode (decodeExact) reads the
// same keys the same way. encoding/json on its own would match a struct
// field to `Compiled` as readily as to `compiled` and let the LAST key win,
// so `{"compiled": true, "Compiled": false}` used to be validated as
// compiled and returned as uncompiled — routed to the legacy path instead
// of the documented FAIL.
//
// Beyond the loader, a compiled seat id must satisfy the reviewer-id
// grammar (ids are printed verbatim by the diagnostics, so an id carrying a
// line break could forge a line of their output) and the `roster` section
// must carry the schema version this binary reads. Both are listed under
// "Known limits in this release" in README.agent.md. Every error carries
// its refusal class (RosterRefusalOf) so the diagnostics can say whether a
// live review dispatches the document they cannot classify. The reader does
// not prescribe `update` for a document it cannot prove compiled (not JSON,
// no roster section, an uncompiled copy at another version): whether
// `update` rewrites the path is the render's fact (the compiler may be
// deselected), not the reader's, and the diagnostics derive it from the
// seam. For a COMPILED document the remedy holds in every selection — the
// path is rendered, or the stale artifact is reset.
func ParseRosterArtifact(raw []byte) (*RosterArtifact, error) {
	if !utf8.Valid(raw) {
		return nil, refuse(RosterRefusalConsumers, errors.New(
			"review roster: the compiled artifact is not valid JSON: it holds a byte sequence that is not UTF-8 (the reference loader reads the file as UTF-8 and refuses it)"))
	}
	var root any
	if err := json.Unmarshal(raw, &root); err != nil {
		class := RosterRefusalConsumers
		if hasNonFiniteLiteral(raw) {
			class = RosterRefusalUnestablished
		}
		return nil, refuse(class, fmt.Errorf("review roster: the compiled artifact is not valid JSON: %w", err))
	}
	doc, ok := root.(map[string]any)
	if !ok {
		return nil, refuse(RosterRefusalConsumers, errors.New("review roster: the compiled artifact must hold a JSON object"))
	}
	rosterDoc, ok := doc["roster"].(map[string]any)
	if !ok {
		return nil, refuse(RosterRefusalConsumers, errors.New("review roster: the compiled artifact has no `roster` section"))
	}
	var a RosterArtifact
	typedErr := decodeExact(raw, &a)
	if !rosterDocCompiled(rosterDoc) {
		return uncompiledRosterArtifact(a, rosterDoc, typedErr)
	}
	// The loader raises on its own rules first; the reader's one rule
	// beyond the loader is reported beside them when both apply, and on
	// its own — as a reader-only refusal — when the loader accepts.
	loader, own := LoaderRefusals(doc), reviewerIDRefusals(rosterDoc)
	if len(loader) > 0 {
		detail := rosterOneLineOf(strings.Join(loader, "; "))
		if len(own) > 0 {
			detail += "; this reader also refuses: " + rosterOneLineOf(strings.Join(own, "; "))
		}
		return nil, refuse(RosterRefusalConsumers, fmt.Errorf("review roster: the compiled artifact violates the consumer contract the reference loader enforces — %s; the review consumers refuse to dispatch it — re-run `vh-agent-harness update`",
			detail))
	}
	if len(own) > 0 || typedErr != nil || a.Roster.SchemaVersion != rosterSectionSchemaVersion {
		// The reader's own rules, each described in one clause for the
		// refusal that names it beside the membership rule.
		readerRule := ""
		switch {
		case len(own) > 0:
			readerRule = fmt.Sprintf("a seat id outside the reviewer-agent grammar — %s", rosterOneLineOf(strings.Join(own, "; ")))
		case typedErr != nil:
			readerRule = "a value this reader cannot represent — " + firstLine(typedErr.Error())
		default:
			readerRule = fmt.Sprintf("roster.schema_version %d where this binary reads version %d", a.Roster.SchemaVersion, rosterSectionSchemaVersion)
		}
		// A document the reader refuses is never returned typed, so
		// InconsistentMembership cannot run on it — yet the reference
		// loader runs the membership rule before every dispatch. Checked on
		// the raw document here: a document that breaks both rules is
		// refused for both, as one the loader refuses too, and is never
		// described as a roster a live review keeps dispatching.
		if onlyTiers, onlyActive := docInconsistentMembership(doc); len(onlyTiers)+len(onlyActive) > 0 {
			return nil, refuse(RosterRefusalConsumers, fmt.Errorf("review roster: %w (active-tier leaves that are not active registered seats: %s; active seats listed in no active tier: %s), so the reference loader refuses it before any dispatch and a live review cannot dispatch it; this reader also refuses it (%s) — re-run `vh-agent-harness update`",
				ErrRosterMembershipInconsistent, strings.Join(onlyTiers, ", "), strings.Join(onlyActive, ", "), readerRule))
		}
		switch {
		case len(own) > 0:
			return nil, refuse(RosterRefusalReaderOnly, fmt.Errorf("review roster: the compiled artifact carries a seat id outside the reviewer-agent grammar, a rule the reference loader does not enforce — %s; the reference loader accepts the document, so a live review keeps dispatching it; re-run `vh-agent-harness update`",
				rosterOneLineOf(strings.Join(own, "; "))))
		case typedErr != nil:
			return nil, refuse(RosterRefusalReaderOnly, fmt.Errorf("%w (%s) — the reference loader accepts the document, so a live review keeps dispatching it; re-run `vh-agent-harness update`",
				ErrRosterUnrepresentable, firstLine(typedErr.Error())))
		default:
			return nil, refuse(RosterRefusalReaderOnly, fmt.Errorf("review roster: the compiled artifact carries roster.schema_version %d but this binary reads version %d — the reference loader accepts the document, so a live review keeps dispatching it; re-run `vh-agent-harness update`",
				a.Roster.SchemaVersion, rosterSectionSchemaVersion))
		}
	}
	return &a, nil
}

// docInconsistentMembership is InconsistentMembership on the RAW document:
// the membership rule the reference loader runs in validate_roster — a
// compiled roster's active tiers must list exactly the seats roster.seats
// marks active (a disabled tier's leaves are legitimately inactive). It is
// what the reader can check for a document it refuses for a rule of its own,
// where no typed artifact exists. Empty, empty means the two agree.
func docInconsistentMembership(doc map[string]any) (onlyInTiers, onlyActive []string) {
	active, registered := map[string]bool{}, map[string]bool{}
	roster, _ := doc["roster"].(map[string]any)
	if seats, ok := roster["seats"].([]any); ok {
		for _, raw := range seats {
			entry, _ := raw.(map[string]any)
			id, _ := entry["id"].(string)
			if id == "" {
				continue
			}
			registered[id] = true
			if on, _ := entry["active"].(bool); on {
				active[id] = true
			}
		}
	}
	inTiers := map[string]bool{}
	if tiers, ok := doc["tiers"].([]any); ok {
		for _, raw := range tiers {
			tier, _ := raw.(map[string]any)
			if disabled, _ := tier["disabled"].(bool); disabled {
				continue
			}
			leaves, _ := tier["leaves"].([]any)
			for _, l := range leaves {
				if leaf, ok := l.(string); ok {
					inTiers[leaf] = true
				}
			}
		}
	}
	for id := range inTiers {
		if !registered[id] || !active[id] {
			onlyInTiers = append(onlyInTiers, id)
		}
	}
	for id := range active {
		if !inTiers[id] {
			onlyActive = append(onlyActive, id)
		}
	}
	sortStrings(onlyInTiers)
	sortStrings(onlyActive)
	return onlyInTiers, onlyActive
}

// hasNonFiniteLiteral reports whether raw holds a NaN or an Infinity literal
// (a -Infinity included) outside a string. Python's json accepts these three
// extensions; Go's encoding/json rejects them, so a document carrying one
// parses in the reference loader and not here.
func hasNonFiniteLiteral(raw []byte) bool {
	inString := false
	for i := 0; i < len(raw); i++ {
		switch c := raw[i]; {
		case inString:
			switch c {
			case '\\':
				i++
			case '"':
				inString = false
			}
		case c == '"':
			inString = true
		case c == 'N' && bytes.HasPrefix(raw[i:], []byte("NaN")):
			return true
		case c == 'I' && bytes.HasPrefix(raw[i:], []byte("Infinity")):
			return true
		}
	}
	return false
}

// uncompiledRosterArtifact reads a document the loader SKIPS
// (roster.compiled is not true — the corpus placeholder, or a copy whose
// compile step did not run). The loader never validates such a document: it
// takes the legacy path whatever else the file says. The reader follows it —
// a value the typed reader cannot hold is dropped, not refused — and applies
// only the section-version guard, so a placeholder this binary does not
// know is never mistaken for a compiled one. That guard is the one refusal
// on this path, and it is a legacy-path refusal: a live review dispatches
// the two-file roster here, never a compiled one.
func uncompiledRosterArtifact(a RosterArtifact, rosterDoc map[string]any, typedErr error) (*RosterArtifact, error) {
	if typedErr != nil {
		a = RosterArtifact{}
		if v, ok := rosterDoc["schema_version"].(float64); ok && v == float64(int(v)) {
			a.Roster.SchemaVersion = int(v)
		}
	}
	if a.Roster.SchemaVersion != rosterSectionSchemaVersion {
		return nil, refuse(RosterRefusalLegacyPath, fmt.Errorf("review roster: the artifact on disk carries roster.schema_version %d but this binary reads version %d — the reference loader skips an uncompiled document, so a live review dispatches the legacy two-file roster",
			a.Roster.SchemaVersion, rosterSectionSchemaVersion))
	}
	a.Roster.Compiled = false
	return &a, nil
}

// ── decodeExact: the typed artifact from the representation that was
//    validated ─────────────────────────────────────────────────────────────

// decodeExact decodes a JSON document into a struct value by EXACT key.
//
// encoding/json matches a struct field to an object key case-INSENSITIVELY
// and lets the LAST matching key win: {"compiled": true, "Compiled": false}
// decodes to Compiled == false, while a reader working on the raw document
// by exact key (the reference loader; LoaderRefusals above) reads `compiled`
// == true. Two readings of one document must never disagree — that split
// routed a membership-inconsistent artifact to the legacy path — so the
// typed artifact is never produced by the stdlib struct matcher. The rules,
// fail closed on any shape not covered:
//
//   - a struct is read from a JSON object field by field, each field from
//     the key EQUAL to its json tag name; a field needs a named,
//     non-embedded, tagged shape (`json:"name"` or `json:"name,omitempty"`).
//     A key that merely case-folds to a tag is ignored exactly as an unknown
//     key is — which is also what the loader's dict lookups do with it;
//   - an absent key leaves the zero value. A null sets a pointer, a slice,
//     a map or an interface to zero and leaves every other type untouched,
//     as encoding/json does, so the exact-key reading refuses no null the
//     lenient reading accepted;
//   - a type with its own json.Unmarshaler keeps its decoding (RosterPanel
//     reads its three keys exactly and decodes every definition through
//     this decoder); encoding.TextUnmarshaler is not supported;
//   - the `,string` tag option and any other option but `omitempty`, an
//     embedded or untagged field, a non-string map key and every kind not
//     listed above are an error, never a silent fallback to encoding/json.
//
// The leaf scalars (bool, the numbers, string) still decode through
// encoding/json: a scalar holds no key to alias. Errors are deterministic
// (map keys are walked in sorted order) and name the path they failed at.
//
// TestDecodeExact_SupportsEveryArtifactType walks the artifact types and
// fails when one of them grows a shape these rules do not cover.
func decodeExact(raw []byte, v any) error {
	rv := reflect.ValueOf(v)
	if rv.Kind() != reflect.Pointer || rv.IsNil() {
		return errors.New("the exact-key roster reader needs a non-nil pointer")
	}
	return decodeExactInto(raw, rv.Elem(), "the compiled artifact")
}

// decodeExactInto decodes raw into dst at path. A nil raw means the key is
// absent.
func decodeExactInto(raw []byte, dst reflect.Value, path string) error {
	if raw == nil {
		return nil
	}
	t := dst.Type()
	if isJSONNull(raw) {
		switch t.Kind() {
		case reflect.Pointer, reflect.Slice, reflect.Map, reflect.Interface:
			dst.Set(reflect.Zero(t))
		}
		return nil
	}
	if dst.CanAddr() {
		switch u := any(dst.Addr().Interface()).(type) {
		case json.Unmarshaler:
			return u.UnmarshalJSON(raw)
		case encoding.TextUnmarshaler:
			return fmt.Errorf("%s: encoding.TextUnmarshaler is not supported by the exact-key roster reader", path)
		}
	}
	switch t.Kind() {
	case reflect.Pointer:
		if dst.IsNil() {
			dst.Set(reflect.New(t.Elem()))
		}
		return decodeExactInto(raw, dst.Elem(), path)
	case reflect.Interface:
		if t.NumMethod() != 0 {
			return fmt.Errorf("%s: a non-empty interface type is not supported by the exact-key roster reader", path)
		}
		var v any
		if err := json.Unmarshal(raw, &v); err != nil {
			return fmt.Errorf("%s: %w", path, err)
		}
		dst.Set(reflect.ValueOf(v))
		return nil
	case reflect.Slice:
		var elems []json.RawMessage
		if err := json.Unmarshal(raw, &elems); err != nil {
			return fmt.Errorf("%s: %w", path, err)
		}
		out := reflect.MakeSlice(t, len(elems), len(elems))
		for i, e := range elems {
			if err := decodeExactInto(e, out.Index(i), fmt.Sprintf("%s[%d]", path, i)); err != nil {
				return err
			}
		}
		dst.Set(out)
		return nil
	case reflect.Map:
		if t.Key().Kind() != reflect.String {
			return fmt.Errorf("%s: a map key that is not a string is not supported by the exact-key roster reader", path)
		}
		var elems map[string]json.RawMessage
		if err := json.Unmarshal(raw, &elems); err != nil {
			return fmt.Errorf("%s: %w", path, err)
		}
		out := reflect.MakeMapWithSize(t, len(elems))
		for _, k := range slices.Sorted(maps.Keys(elems)) {
			ev := reflect.New(t.Elem()).Elem()
			if err := decodeExactInto(elems[k], ev, path+"."+k); err != nil {
				return err
			}
			out.SetMapIndex(reflect.ValueOf(k).Convert(t.Key()), ev)
		}
		dst.Set(out)
		return nil
	case reflect.Struct:
		var fields map[string]json.RawMessage
		if err := json.Unmarshal(raw, &fields); err != nil {
			return fmt.Errorf("%s: %w", path, err)
		}
		for i := 0; i < t.NumField(); i++ {
			f := t.Field(i)
			name, ok := exactJSONName(f)
			if !ok {
				return fmt.Errorf("%s: field %s.%s is not supported by the exact-key roster reader (it needs a named, non-embedded field tagged `json:\"name\"` or `json:\"name,omitempty\"`)", path, t, f.Name)
			}
			if name == "-" || !dst.Field(i).CanSet() {
				continue
			}
			if err := decodeExactInto(fields[name], dst.Field(i), path+"."+name); err != nil {
				return err
			}
		}
		return nil
	case reflect.Bool, reflect.Int, reflect.Int8, reflect.Int16, reflect.Int32, reflect.Int64,
		reflect.Uint, reflect.Uint8, reflect.Uint16, reflect.Uint32, reflect.Uint64,
		reflect.Float32, reflect.Float64, reflect.String:
		if err := json.Unmarshal(raw, dst.Addr().Interface()); err != nil {
			return fmt.Errorf("%s: %w", path, err)
		}
		return nil
	}
	return fmt.Errorf("%s: %s is not supported by the exact-key roster reader", path, t)
}

// exactJSONName returns the key a struct field is read from: its json tag
// name, when the field is a named (non-embedded) field whose tag carries a
// name and no option but omitempty. ok is false for every other shape.
func exactJSONName(f reflect.StructField) (name string, ok bool) {
	if f.Anonymous {
		return "", false
	}
	name, opts, _ := strings.Cut(f.Tag.Get("json"), ",")
	if name == "" || (opts != "" && opts != "omitempty") {
		return "", false
	}
	return name, true
}

// isJSONNull reports whether raw is the JSON literal null.
func isJSONNull(raw []byte) bool {
	return string(bytes.TrimSpace(raw)) == "null"
}

// reviewerIDRefusals names every compiled seat id outside the reviewer-id
// grammar. This is the reader's ONE rule beyond the loader (which accepts
// any non-empty string id); it runs before LoaderRefusals so an id that
// would forge a diagnostic line is named as such, not only as an unknown
// leaf. The id is quoted, so a line break inside it cannot escape onto a
// second line.
func reviewerIDRefusals(rosterDoc map[string]any) []string {
	seats, _ := rosterDoc["seats"].([]any)
	var out []string
	for i, raw := range seats {
		entry, ok := raw.(map[string]any)
		if !ok {
			continue
		}
		id, _ := entry["id"].(string)
		if id != "" && !IsValidReviewerID(id) {
			out = append(out, fmt.Sprintf("roster.seats[%d].id %q is not a reviewer agent id", i, id))
		}
	}
	return out
}

// rosterOneLineOf folds a diagnostic onto one line: a refusal that quotes a
// hand-edited value must never carry a line break into doctor's or guide's
// line grammar.
func rosterOneLineOf(s string) string {
	return strings.Join(strings.FieldsFunc(s, func(r rune) bool { return r == '\n' || r == '\r' }), " ")
}

// legacyRegisteredLeaves is the registered pool of a roster that is NOT
// compiled (tier_cascade.py REGISTERED_LEAVES): the five shipped seats.
var legacyRegisteredLeaves = []string{
	"commit-reviewer-a", "commit-reviewer-b", "commit-reviewer-c", "commit-reviewer-d", "commit-reviewer-e",
}

// The supported values of the reference loader (tier_cascade.py):
// SUPPORTED_WITHIN_TIER_AGGREGATIONS, SUPPORTED_ESCALATION_POLICIES,
// SUPPORTED_FINDINGS_COMBINATIONS, LightweightReviewConfig.SUPPORTED_MODES
// and SUPPORTED_SELECTORS. Each holds exactly one value.
const (
	loaderAggregation         = "strict_consensus"
	loaderEscalationPolicy    = "all_approve"
	loaderFindingsCombination = "merge_across_tiers"
	loaderLightweightMode     = "single_leaf"
	loaderLeafSelector        = "first"
)

// The roster-composition bounds of validate_roster (MIN_GENERALISTS,
// MAX_ACTIVE_LEAVES): at least two active generalist seats, at most five
// active seats. They are the loader's constants, kept apart from the
// compiler's MinActiveReviewers / MaxActiveReviewers on purpose.
const (
	loaderMinGeneralists  = 2
	loaderMaxActiveLeaves = 5
)

// LoaderRefusals names every rule the reference loader raises on for the
// roster document doc — from_dict, _parse_compiled_roster, _parse_panel and
// the roster rules of validate_roster — in the loader's own order, on the
// RAW document. The loader's checks are type checks on the raw JSON (a
// boolean written as null, a list written as a string), so they cannot be
// made on the typed artifact, which cannot tell an absent boolean from
// false. The loader stops at the first refusal; this returns all of them.
//
// A compiled document (roster.compiled true) is checked against its own
// seats. Any other document is checked the way the loader checks the LEGACY
// two-file roster: against the shipped a..e pool, with no seat contract —
// which is what guide and config-refs need for the base merged with the
// legacy override.
//
// NOT mirrored here, by design:
//
//   - the membership rule of validate_roster (a compiled roster's active
//     tiers must list exactly the seats roster.seats marks active): that is
//     InconsistentMembership, so the diagnostics can name both sides;
//   - preflight_models: a per-dispatch check of the selector FILES, not a
//     rule on the document;
//   - the specialist-floor warning, which never blocks a dispatch.
func LoaderRefusals(doc map[string]any) []string {
	var out []string
	add := func(format string, args ...any) { out = append(out, fmt.Sprintf(format, args...)) }

	// ── from_dict: the scalar fields ──────────────────────────────────
	if v, ok := doc["schema_version"]; ok && !supportedSchemaVersion(v) {
		add("schema_version %s is unsupported; expected one of [1 2]", jsonShow(v))
	}
	if v, ok := doc["fail_fast"]; ok && !isJSONBool(v) {
		add("fail_fast must be a boolean (%s)", jsonKind(v, true))
	}
	if v, ok := doc["escalation_policy"]; ok {
		if s, isStr := v.(string); !isStr {
			add("escalation_policy must be a string (%s)", jsonKind(v, true))
		} else if s != loaderEscalationPolicy {
			add("unsupported escalation_policy %s; supported: [all_approve]", jsonShow(s))
		}
	}
	if v, ok := doc["findings_combination"]; ok {
		if s, isStr := v.(string); !isStr {
			add("findings_combination must be a string (%s)", jsonKind(v, true))
		} else if s != loaderFindingsCombination {
			add("unsupported findings_combination %s; supported: [merge_across_tiers]", jsonShow(s))
		}
	}

	// ── from_dict: the tiers ──────────────────────────────────────────
	tiers, tiersIsList := doc["tiers"].([]any)
	if v, present := doc["tiers"]; present && !tiersIsList {
		add("tiers must be an array (%s)", jsonKind(v, true))
	}
	type tierShape struct {
		name   string
		leaves []string
		active bool
	}
	parsed := make([]tierShape, 0, len(tiers))
	for i, raw := range tiers {
		t, ok := raw.(map[string]any)
		if !ok {
			add("tiers[%d] must be an object (%s)", i, jsonKind(raw, true))
			continue
		}
		if v, ok := t["within_tier_aggregation"]; ok {
			if s, isStr := v.(string); !isStr || s != loaderAggregation {
				add("unsupported within_tier_aggregation %s in tiers[%d]; supported: [strict_consensus]", jsonShow(v), i)
			}
		}
		name, _ := t["name"].(string)
		shape := tierShape{name: name}
		v, present := t["leaves"]
		list, isList := v.([]any)
		switch {
		case !present:
			add(`tiers[%d] has no "leaves" key`, i)
		case !isList:
			add("tiers[%d].leaves must be an array (%s)", i, jsonKind(v, true))
		case !allJSONStrings(list):
			add("tiers[%d].leaves must be an array of strings", i)
		case len(list) == 0:
			add("tiers[%d] has no leaves; each tier must have at least one leaf", i)
		default:
			shape.leaves = make([]string, len(list))
			for j, lf := range list {
				shape.leaves[j] = lf.(string)
			}
		}
		disabled := false
		if v, ok := t["disabled"]; ok {
			b, isBool := v.(bool)
			if !isBool {
				add("tiers[%d].disabled must be a boolean (%s)", i, jsonKind(v, true))
			}
			disabled = b
		}
		if _, ok := t["name"]; !ok {
			add(`tiers[%d] has no "name" key`, i)
		}
		shape.active = !disabled && len(shape.leaves) > 0
		parsed = append(parsed, shape)
	}
	activeTiers := 0
	for _, shape := range parsed {
		if shape.active {
			activeTiers++
		}
	}
	if activeTiers == 0 {
		add("Config must have at least one active tier with at least one leaf")
	}

	// ── from_dict: lightweight_review ─────────────────────────────────
	if v, present := doc["lightweight_review"]; present && v != nil {
		lw, ok := v.(map[string]any)
		if !ok {
			add("lightweight_review must be an object (%s)", jsonKind(v, true))
		} else {
			if g, present := lw["doc_globs"]; !present {
				add("lightweight_review.doc_globs must be an array (it is absent)")
			} else if globs, isList := g.([]any); !isList {
				add("lightweight_review.doc_globs must be an array (%s)", jsonKind(g, true))
			} else if !allJSONStrings(globs) {
				add("lightweight_review.doc_globs must be an array of strings")
			}
			if m, present := lw["mode"]; present {
				if s, isStr := m.(string); !isStr {
					add("lightweight_review.mode must be a string (%s)", jsonKind(m, true))
				} else if s != loaderLightweightMode {
					add("unsupported lightweight_review.mode %s; supported: [single_leaf]", jsonShow(s))
				}
			}
			if s, present := lw["leaf_selector"]; present {
				if str, isStr := s.(string); !isStr {
					add("lightweight_review.leaf_selector must be a string (%s)", jsonKind(s, true))
				} else if str != loaderLeafSelector {
					add("unsupported lightweight_review.leaf_selector %s; supported: [first]", jsonShow(str))
				}
			}
		}
	}

	// ── _parse_compiled_roster (a compiled roster brings its own pool) ──
	roster, _ := doc["roster"].(map[string]any)
	compiled, _ := roster["compiled"].(bool)
	// The registered pool a leaf may name: the loader's REGISTERED_LEAVES
	// (the shipped a..e) for a roster that is not compiled, the compiled
	// roster's own seats otherwise.
	registered := map[string]bool{}
	for _, leaf := range legacyRegisteredLeaves {
		registered[leaf] = true
	}
	registeredPool := legacyRegisteredLeaves
	if compiled {
		clear(registered)
		seats, isList := roster["seats"].([]any)
		if !isList || len(seats) == 0 {
			add("roster.seats must be a non-empty array (the artifact marks itself compiled but names no seat)")
			seats = nil
		}
		for index, raw := range seats {
			entry, ok := raw.(map[string]any)
			if !ok {
				add("roster.seats[%d] must be an object (%s)", index, jsonKind(raw, true))
				continue
			}
			idValue, idPresent := entry["id"]
			id, _ := idValue.(string)
			seat := fmt.Sprintf("roster.seats[%d]", index)
			switch {
			case id == "":
				add("roster.seats[%d].id must be a non-empty string (%s)", index, jsonEmptyKind(idValue, idPresent))
			case registered[id]:
				add("seat %q is listed more than once", id)
			}
			if id != "" {
				registered[id] = true
				seat = strconv.Quote(id)
			}
			if v, present := entry["active"]; !present || !isJSONBool(v) {
				add("seat %s field 'active' must be a boolean (%s)", seat, jsonKind(v, present))
			}
			model, ok := entry["model"].(map[string]any)
			if !ok {
				add("seat %s has no `model` object", seat)
				continue
			}
			binding, _ := model["binding"].(string)
			switch binding {
			case ModelLiteral:
				if s, ok := model["value"].(string); !ok || s == "" {
					add("seat %s has a literal binding without a model value", seat)
				}
			case ModelSelector:
				if s, ok := model["path"].(string); !ok || s == "" {
					add("seat %s has a selector binding without a selector path", seat)
				}
			case ModelUnresolved:
			default:
				add("seat %s has unknown model binding %s; expected one of [literal selector unresolved]", seat, jsonShow(model["binding"]))
			}
		}
		if v, ok := roster["session_model_fallback"]; ok && !isJSONBool(v) {
			add("roster.session_model_fallback must be a boolean (%s)", jsonKind(v, true))
		}
		registeredPool = sortedKeys(registered)
	}

	// ── _parse_panel, then the roster rules of validate_roster ────────
	v, present := doc["panel"]
	if !present || v == nil {
		if compiled {
			add("a compiled review roster must carry its `panel` section (roles, lenses, leaf_roles)")
		}
		// A roster without a panel is the loader's v1 preservation: no
		// roster rule applies to it.
		return out
	}
	panel, ok := v.(map[string]any)
	if !ok {
		add("panel must be an object (%s)", jsonKind(v, true))
		return out
	}
	roles, rolesValid := panelObject(panel, "roles", add)
	lenses, lensesValid := panelObject(panel, "lenses", add)
	leafRoles, leafRolesValid := panelObject(panel, "leaf_roles", add)
	for _, leaf := range sortedKeys(leafRoles) {
		if strings.HasPrefix(leaf, "_") {
			continue // _comment keys are documentation, not leaf entries
		}
		entry, ok := leafRoles[leaf].(map[string]any)
		if !ok {
			add("panel.leaf_roles[%q] must be an object with 'role' and 'lens' (%s)", leaf, jsonKind(leafRoles[leaf], true))
			continue
		}
		role, _ := entry["role"].(string)
		lens, _ := entry["lens"].(string)
		if role == "" || lens == "" {
			add("panel.leaf_roles[%q] is incomplete: both 'role' and 'lens' are required on any present entry (omit the entry entirely for the generalist default, but never a half entry) — got role=%s, lens=%s",
				leaf, jsonShow(entry["role"]), jsonShow(entry["lens"]))
			continue
		}
		if !registered[leaf] {
			add("panel.leaf_roles names unknown leaf %q; registered pool is %v", leaf, registeredPool)
		}
		if rolesValid && !hasKey(roles, role) {
			add("panel.leaf_roles[%q].role %s is not defined in panel.roles", leaf, jsonShow(role))
		}
		if lensesValid && !hasKey(lenses, lens) {
			add("panel.leaf_roles[%q].lens %s is not defined in panel.lenses", leaf, jsonShow(lens))
		}
	}

	// validate_roster: every tier, a disabled one included, and every leaf
	// exactly once across the whole roster.
	seen := map[string]bool{}
	for _, shape := range parsed {
		for _, leaf := range shape.leaves {
			if seen[leaf] {
				add("leaf %q appears more than once across tiers — each seat may serve on at most one tier", leaf)
			}
			seen[leaf] = true
			if !registered[leaf] {
				add("tier %s names unknown leaf %q; registered pool is %v", jsonShow(shape.name), leaf, registeredPool)
			}
		}
	}
	var activeLeaves []string
	for _, shape := range parsed {
		if shape.active {
			activeLeaves = append(activeLeaves, shape.leaves...)
		}
	}
	if len(activeLeaves) > loaderMaxActiveLeaves {
		add("active roster has %d leaves; bounded-B capacity is at most %d (registered pool %v)", len(activeLeaves), loaderMaxActiveLeaves, registeredPool)
	}
	generalists := 0
	for _, leaf := range activeLeaves {
		if leafIsGeneralist(leafRoles, leafRolesValid, leaf) {
			generalists++
		}
	}
	if generalists < loaderMinGeneralists {
		add("active roster has only %d generalist seat(s); at least %d independently-attributable generalists are required so every finding class keeps redundant coverage",
			generalists, loaderMinGeneralists)
	}
	return out
}

// panelObject returns one object of the panel (roles, lenses, leaf_roles)
// as a raw map, or names a value that is not an object. The second return
// value is false exactly when the value is present but not an object: the
// loader raises there (`isinstance(None, dict)` fails for a present null
// just as for a string), so a membership check against it would only add
// noise. Only a MISSING key defaults to an empty object, as the loader's
// `.get(key, {})` does.
func panelObject(panel map[string]any, key string, add func(string, ...any)) (map[string]any, bool) {
	v, present := panel[key]
	if !present {
		return map[string]any{}, true
	}
	obj, ok := v.(map[string]any)
	if !ok {
		add("panel.%s must be an object (%s)", key, jsonKind(v, true))
		return nil, false
	}
	return obj, true
}

// hasKey reports whether the raw object carries key (a nil object, one the
// loader refused, carries nothing).
func hasKey(obj map[string]any, key string) bool {
	_, ok := obj[key]
	return ok
}

// leafIsGeneralist is PanelConfig.is_generalist: a leaf with no leaf_roles
// entry defaults to the redundant generalist; otherwise its entry's role
// decides (GENERALIST_ROLES). A leaf_roles object the loader refused
// counts every leaf as the default generalist — the refusal is already
// reported.
func leafIsGeneralist(leafRoles map[string]any, valid bool, leaf string) bool {
	role := DefaultRole
	if entry, ok := leafRoles[leaf].(map[string]any); valid && ok {
		if r, isStr := entry["role"].(string); isStr && r != "" {
			role = r
		}
	}
	return role == RoleRedundant || role == RoleBackupSecondary
}

// jsonEmptyKind describes a seat id the loader refuses for being absent,
// null or empty.
func jsonEmptyKind(v any, present bool) string {
	if s, ok := v.(string); ok && s == "" {
		return "it is empty"
	}
	return jsonKind(v, present)
}

// supportedSchemaVersion mirrors `schema_version not in {1, 2}` on the raw
// value: JSON numbers compare numerically, and Python's set membership holds
// `True == 1`, so a boolean true passes the loader exactly as 1 does (the
// typed reader cannot hold either form — a float literal or a boolean — and
// refuses it as an unrepresentable document; see README).
func supportedSchemaVersion(v any) bool {
	switch x := v.(type) {
	case bool:
		return x
	case float64:
		return x == 1 || x == 2
	}
	return false
}

func isJSONBool(v any) bool {
	_, ok := v.(bool)
	return ok
}

func allJSONStrings(list []any) bool {
	for _, v := range list {
		if _, ok := v.(string); !ok {
			return false
		}
	}
	return true
}

// jsonShow renders a raw JSON value the way a refusal quotes it: strings
// quoted, null as null, arrays and objects by kind only.
func jsonShow(v any) string {
	switch x := v.(type) {
	case nil:
		return "null"
	case string:
		return strconv.Quote(x)
	case bool:
		return strconv.FormatBool(x)
	case float64:
		return strconv.FormatFloat(x, 'g', -1, 64)
	case []any:
		return "an array"
	case map[string]any:
		return "an object"
	}
	return jsonTypeName(v)
}

// jsonKind describes a raw JSON value for a type refusal: "it is absent",
// "it is null" or "it is a/an <type>".
func jsonKind(v any, present bool) string {
	if !present {
		return "it is absent"
	}
	if v == nil {
		return "it is null"
	}
	kind := jsonTypeName(v)
	article := "a"
	if kind == "array" || kind == "object" {
		article = "an"
	}
	return "it is " + article + " " + kind
}

// UnmarshalJSON reads the panel the way the reference loader reads it. The
// KEYS of roles and lenses are the admitted role and lens ids (the loader
// checks membership and never inspects a definition), and a leaf_roles key
// starting with "_" is documentation, not a leaf entry. A definition the
// typed reader cannot hold is therefore kept as an empty definition — the
// id stays admitted exactly as it stays in the loader's dict — instead of
// making an artifact the loader accepts unreadable.
//
// The three members are looked up by exact key (`roles`, `lenses`,
// `leaf_roles`) and every definition is decoded through decodeExact: the
// stdlib struct matcher behind the former anonymous-struct decode would
// have read a `Roles` key as readily as `roles`, so the typed panel could
// have disagreed with the raw document the loader-contract checks read.
func (p *RosterPanel) UnmarshalJSON(raw []byte) error {
	var fields map[string]json.RawMessage
	if err := json.Unmarshal(raw, &fields); err != nil {
		return err
	}
	members := func(name string) (map[string]json.RawMessage, error) {
		member := fields[name]
		if member == nil || isJSONNull(member) {
			return nil, nil
		}
		var m map[string]json.RawMessage
		if err := json.Unmarshal(member, &m); err != nil {
			return nil, fmt.Errorf("panel.%s: %w", name, err)
		}
		return m, nil
	}
	roles, err := members("roles")
	if err != nil {
		return err
	}
	lenses, err := members("lenses")
	if err != nil {
		return err
	}
	leafRoles, err := members("leaf_roles")
	if err != nil {
		return err
	}
	next := RosterPanel{
		Roles:     map[string]RoleDef{},
		Lenses:    map[string]LensDef{},
		LeafRoles: map[string]LeafRole{},
	}
	for _, k := range slices.Sorted(maps.Keys(roles)) {
		var d RoleDef
		if decodeExact(roles[k], &d) != nil {
			d = RoleDef{}
		}
		next.Roles[k] = d
	}
	for _, k := range slices.Sorted(maps.Keys(lenses)) {
		var d LensDef
		if decodeExact(lenses[k], &d) != nil {
			d = LensDef{}
		}
		next.Lenses[k] = d
	}
	for _, k := range slices.Sorted(maps.Keys(leafRoles)) {
		if strings.HasPrefix(k, "_") {
			continue
		}
		var d LeafRole
		if decodeExact(leafRoles[k], &d) != nil {
			d = LeafRole{}
		}
		next.LeafRoles[k] = d
	}
	*p = next
	return nil
}

// firstLine keeps an embedded error from carrying a line break into a
// single-line diagnostic.
func firstLine(s string) string {
	if i := strings.IndexAny(s, "\r\n"); i >= 0 {
		return s[:i]
	}
	return s
}

// seat adapts an artifact seat to the in-memory Seat shape so the one
// definition of the emitted binding (EmittedModelRef) applies to a seat read
// back from disk exactly as it applies to a fresh compile.
func (s RosterSeat) seat() Seat {
	return Seat{
		ID: s.ID, Declared: s.Declared, DeclaredBy: s.DeclaredBy, Active: s.Active,
		Tier: s.Tier, Role: s.Role, Lens: s.Lens, Order: s.Order, Alias: s.Alias,
		Model:   ModelBinding{Kind: s.Model.Binding, Value: s.Model.Value, Path: s.Model.Path},
		Sources: SeatSources{Active: s.Sources[KeyActive], Role: s.Sources[KeyRole], Lens: s.Sources[KeyLens], Order: s.Sources[KeyOrder], Alias: s.Sources[KeyAlias], Model: s.Sources[KeyModel]},
	}
}

// EmittedRef returns the `model` value the seat's agent block carried when it
// was emitted, and whether the block carried one at all (see
// EmittedModelRef).
func (s RosterSeat) EmittedRef(sessionModelFallback bool) (string, bool) {
	return EmittedModelRef(s.seat(), sessionModelFallback)
}

// Seat returns the artifact seat with the given ID.
func (r RosterSection) Seat(id string) (RosterSeat, bool) {
	for _, s := range r.Seats {
		if s.ID == id {
			return s, true
		}
	}
	return RosterSeat{}, false
}

// SessionModelSeats lists, in artifact order, the ACTIVE seats whose model
// binding is unresolved and that therefore inherit the calling session's
// model under the fallback. It is empty unless the roster is compiled AND
// the fallback is selected: without the fallback such a seat is refused, it
// never inherits.
func (r RosterSection) SessionModelSeats() []string {
	var ids []string
	if !r.Compiled || !r.SessionModelFallback {
		return ids
	}
	for _, s := range r.Seats {
		if s.Active && s.Model.Binding == ModelUnresolved {
			ids = append(ids, s.ID)
		}
	}
	return ids
}

// Describe renders one seat for the diagnostics: its active state, tier,
// role, lens, order and alias each tagged with the contribution source the
// artifact records, and the model binding as it stands. It reads only what
// the artifact records, so a seat read back from disk (the applied state) and
// a fresh compile (the desired state) describe themselves identically.
//
// The model binding reads "inherits the session model" exactly when the seat
// is unresolved and the session-model fallback is selected; an unresolved
// seat without the fallback names the selector reference the review stays
// refused on until a model is configured.
func (s RosterSeat) Describe(sessionModelFallback bool) string {
	status := "inactive"
	if s.Active {
		status = "active"
	}
	var b strings.Builder
	fmt.Fprintf(&b, "%s: %s", s.ID, tagged(status, s.Sources[KeyActive]))
	switch {
	case s.DeclaredBy != "":
		fmt.Fprintf(&b, " (declared by the %s layer)", s.DeclaredBy)
	case s.Declared:
		b.WriteString(" (declared)")
	}
	fmt.Fprintf(&b, " tier %s role %s lens %s order %s", s.Tier,
		tagged(s.Role, s.Sources[KeyRole]), tagged(s.Lens, s.Sources[KeyLens]),
		tagged(strconv.Itoa(s.Order), s.Sources[KeyOrder]))
	if s.Alias != "" {
		fmt.Fprintf(&b, " alias %s", tagged(s.Alias, s.Sources[KeyAlias]))
	}
	switch {
	case s.Model.Binding == ModelLiteral:
		fmt.Fprintf(&b, " model literal %q [%s]", s.Model.Value, s.Sources[KeyModel])
	case s.Model.Binding == ModelSelector:
		fmt.Fprintf(&b, " model selector {file:./%s} [%s]", s.Model.Path, s.Sources[KeyModel])
	case s.Model.Binding == ModelUnresolved && sessionModelFallback:
		b.WriteString(" model: inherits the session model (unresolved [unresolved])")
	default:
		ref, _ := s.EmittedRef(sessionModelFallback)
		fmt.Fprintf(&b, " model selector %s [unresolved] — refused until a model is configured", ref)
	}
	return b.String()
}

// InconsistentMembership names the seats whose membership differs between the
// artifact's ACTIVE tiers and its roster.seats marks — the same check the
// reference loader (tier_cascade.py validate_roster) runs before every
// dispatch. The active tiers are what a review dispatches; roster.seats is the
// registered pool. A DISABLED tier's leaves are legitimately inactive and are
// not counted. An empty result means the two agree: every ACTIVE seat appears
// in exactly one active tier and every active-tier leaf is an ACTIVE
// registered seat.
func (a *RosterArtifact) InconsistentMembership() (onlyInTiers, onlyActive []string) {
	active := map[string]bool{}
	registered := map[string]bool{}
	for _, s := range a.Roster.Seats {
		registered[s.ID] = true
		if s.Active {
			active[s.ID] = true
		}
	}
	inTiers := map[string]bool{}
	for _, t := range a.Tiers {
		if t.Disabled {
			continue
		}
		for _, leaf := range t.Leaves {
			inTiers[leaf] = true
		}
	}
	for id := range inTiers {
		if !registered[id] || !active[id] {
			onlyInTiers = append(onlyInTiers, id)
		}
	}
	for id := range active {
		if !inTiers[id] {
			onlyActive = append(onlyActive, id)
		}
	}
	sortStrings(onlyInTiers)
	sortStrings(onlyActive)
	return onlyInTiers, onlyActive
}

// EmittedModelRef returns the `model` value of a seat's agent block in the
// emitted opencode.jsonc, and whether the block carries one at all. It is the
// ONE definition of the emitted binding: the seam writes exactly this string
// (internal/cli/roster_config.go) and the dry-run preview prints it, so the
// preview can never describe a binding other than the one `update` writes.
//
//   - literal model string      -> "<string>", true
//   - non-empty legacy selector -> "{file:./<selector>}", true (today's form)
//   - unresolved                -> ("", false) when the session-model fallback
//     is selected: the block carries NO `model` key, so the seat inherits the
//     calling session's model (the review consumers disclose that by seat);
//     ("{file:./<legacy selector dir>/<id>}", true) otherwise, so the
//     file-based preflight keeps refusing the dispatch until a model is
//     configured
//
// The returned reference is never dangling: seedAgentModelDefaults seeds
// every {file:./.local/config/agent-model/...} selector it finds in the
// emitted config, and a legacy-selector binding only ever names a file that
// already exists non-empty.
func EmittedModelRef(s Seat, sessionModelFallback bool) (string, bool) {
	switch s.Model.Kind {
	case ModelLiteral:
		return s.Model.Value, true
	case ModelSelector:
		return "{file:./" + s.Model.Path + "}", true
	case ModelUnresolved:
		if sessionModelFallback {
			// Session-model inheritance (Decision 7.2): no model key, so
			// nothing is dangling and the orchestrator must disclose it.
			return "", false
		}
	}
	// An unknown binding kind falls through to the selector reference (fail
	// closed): it must never degrade into an empty model or the session
	// model.
	return "{file:./" + LegacySelectorDir + "/" + s.ID + "}", true
}

// Preview renders the compiled roster for humans: every registered seat in
// rank order with the contribution source of each value and the model
// binding `update` will emit, the layers that were read, and the
// session-model fallback selection. It writes nothing.
func (r *CompiledRoster) Preview() string {
	var b strings.Builder
	fmt.Fprintf(&b, "review roster: compiled -> %s\n", RosterArtifactRelPath)
	fmt.Fprintf(&b, "  mode: %s | session-model fallback: %s\n", r.Mode, fallbackLabel(r.SessionModelFallback))
	fmt.Fprintf(&b, "  layers: shipped base; user: %s; repo: %s\n", userLayerLabel(r), layerLabel(r.Repo))
	fmt.Fprintf(&b, "  %d active of %d registered seat(s); %d generalist(s)\n", r.ActiveCount(), len(r.Seats), r.GeneralistCount())
	b.WriteString("  seats in rank order ([source] per key; -> is the model binding update emits):\n")
	for _, s := range r.Seats {
		status := "inactive"
		if s.Active {
			status = "active"
		}
		ref, _ := EmittedModelRef(s, r.SessionModelFallback)
		if ref == "" {
			// The one binding with no `model` value to print: the seat
			// carries no `model` key at all.
			ref = "(no model key: inherits the calling session's model)"
		}
		fmt.Fprintf(&b, "    %s (%s, tier %s%s): role=%s lens=%s order=%s model=%s -> %s",
			s.ID, tagged(status, s.Sources.Active), s.Tier, declaredSuffix(s.Declared),
			tagged(s.Role, s.Sources.Role), tagged(s.Lens, s.Sources.Lens),
			tagged(fmt.Sprintf("%d", s.Order), s.Sources.Order), modelLabel(s, r.SessionModelFallback),
			ref)
		if s.Alias != "" {
			fmt.Fprintf(&b, " alias=%s", tagged(s.Alias, s.Sources.Alias))
		}
		b.WriteString("\n")
	}
	return b.String()
}

func declaredSuffix(declared bool) string {
	if declared {
		return ", declared"
	}
	return ""
}

// tagged renders "value[source]"; an unset key renders "unset".
func tagged(value, source string) string {
	if source == "" {
		return "unset"
	}
	return value + "[" + source + "]"
}

// modelLabel renders the resolved model binding with its source. An
// unresolved seat inherits the calling session's model when the session-model
// fallback is selected (a single-model seat the review must disclose), and is
// refused until a model is configured when it is not.
func modelLabel(s Seat, fallback bool) string {
	switch s.Model.Kind {
	case ModelLiteral:
		return "literal " + tagged(s.Model.Value, s.Sources.Model)
	case ModelSelector:
		return "selector " + tagged(s.Model.Path, s.Sources.Model)
	case ModelUnresolved:
		if fallback {
			return "unresolved (inherits the calling session's model under the session-model fallback; the review must disclose it)"
		}
	}
	return "unresolved (refused until a model is configured)"
}

// fallbackLabel names the session-model fallback SELECTION and what it means
// for an unresolved seat.
func fallbackLabel(on bool) string {
	if on {
		return "selected (unresolved seats inherit the calling session's model)"
	}
	return "not selected"
}

func layerLabel(l LayerProvenance) string {
	if l.Present {
		return l.Source + " (present)"
	}
	if l.Source == "" {
		return "not consulted"
	}
	return l.Source + " (absent)"
}

// userLayerLabel names the user-level layer: under repo-only the compiler
// never consults it, which the preview must say rather than imply "absent".
func userLayerLabel(r *CompiledRoster) string {
	if r.Mode == RosterModeRepoOnly {
		if r.User.Source == "" {
			return "ignored (repo-only)"
		}
		return r.User.Source + " (ignored: repo-only)"
	}
	return layerLabel(r.User)
}
