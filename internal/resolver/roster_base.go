package resolver

// Reviewer-roster compiler, part 1: the shipped base and the sparse
// declaration layers (Handoff H1a — the pure half).
//
// Everything in the roster compiler is PURE: bytes in, typed values out —
// no filesystem, no environment, no corpus access. The CLI seam owns reading
// the inputs; see roster.go for the resolution model and the compilation.

import (
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"sort"
	"strings"

	"github.com/vhqtvn/vh-agent-harness/internal/jsonc"
)

// Exception keys of a reviewer declaration (Decision 3).
const (
	KeyActive = "active"
	KeyRole   = "role"
	KeyLens   = "lens"
	KeyModel  = "model"
	KeyOrder  = "order"
	KeyAlias  = "alias"
)

// The typed reset marker (Decision 4). JSON null is NOT a reset marker.
const (
	ResetMarker      = "@reset"
	ResetObjectKey   = "$reset"
	ResetObjectValue = "shipped"
)

// ── shipped base ────────────────────────────────────────────────────────────

// BaseRoster is the parsed shipped base roster
// (templates/core/.opencode/config/review-tiers.json). Comment keys and the
// inert panel subkeys (class_ownership, quorum, escalation) are dropped at
// parse time: no consumer reads them and they never enter the artifact.
type BaseRoster struct {
	SchemaVersion       int                `json:"schema_version"`
	Tiers               []BaseTier         `json:"tiers"`
	FailFast            bool               `json:"fail_fast"`
	EscalationPolicy    string             `json:"escalation_policy"`
	FindingsCombination string             `json:"findings_combination"`
	Panel               *BasePanel         `json:"panel,omitempty"`
	LightweightReview   *LightweightReview `json:"lightweight_review,omitempty"`
}

// BaseTier is one cascade tier of the shipped base.
type BaseTier struct {
	Name                  string   `json:"name"`
	Description           string   `json:"description"`
	Leaves                []string `json:"leaves"`
	WithinTierAggregation string   `json:"within_tier_aggregation"`
	Disabled              bool     `json:"disabled"`
}

// BasePanel is the live part of the shipped panel: admitted roles, admitted
// lenses, and the per-leaf role/lens assignment.
type BasePanel struct {
	Roles     map[string]RoleDef
	Lenses    map[string]LensDef
	LeafRoles map[string]LeafRole
}

// RoleDef is an admitted panel role.
type RoleDef struct {
	Description string `json:"description"`
	ModelChain  string `json:"model_chain,omitempty"`
}

// LensDef is an admitted panel lens.
type LensDef struct {
	Description    string   `json:"description"`
	FindingClasses []string `json:"finding_classes"`
}

// LeafRole is one seat's role/lens assignment.
type LeafRole struct {
	Role string `json:"role"`
	Lens string `json:"lens"`
}

// LightweightReview is the docs-only lightweight review rule, passed through
// verbatim.
type LightweightReview struct {
	DocGlobs     []string `json:"doc_globs"`
	Mode         string   `json:"mode"`
	LeafSelector string   `json:"leaf_selector"`
}

// isCommentKey reports whether a JSON object key is a comment carrier
// ("_comment", "//_purpose", ...) rather than data.
func isCommentKey(k string) bool {
	return strings.HasPrefix(k, "_") || strings.HasPrefix(k, "//")
}

// ParseBaseRoster parses and validates the shipped base roster bytes. It is
// comment-tolerant (JSONC) and fails closed on a malformed or incomplete
// panel: the compiler requires the panel capacity (roles, lenses, leaf_roles)
// because every exception key is validated against it. A `null` or non-object
// ROOT document is rejected explicitly (see parseRootObject).
func ParseBaseRoster(raw []byte) (*BaseRoster, error) {
	// A pointer target so a `null` root is OBSERVABLE: encoding/json accepts
	// null for any type and leaves the value untouched, which for a struct
	// target would read as an empty base instead of as the error it is.
	var docPtr *struct {
		BaseRoster
		Panel json.RawMessage `json:"panel"`
	}
	if err := json.Unmarshal(jsonc.Normalize(raw), &docPtr); err != nil {
		return nil, fmt.Errorf("review roster: parse shipped base: %w", err)
	}
	if docPtr == nil {
		// The seam's wrapper (compileSeamRoster) prefixes the file name.
		return nil, fmt.Errorf("review roster: %w — this file is platform_managed; re-run `vh-agent-harness update` to restore it", errNullRootDocument)
	}
	doc := *docPtr
	base := doc.BaseRoster
	var errs []string
	if len(doc.Panel) == 0 || string(doc.Panel) == "null" {
		errs = append(errs, "review roster: shipped base has no panel section; the roster compiler requires the panel capacity (roles, lenses, leaf_roles)")
	} else {
		p, perr := parseBasePanel(doc.Panel)
		if perr != nil {
			errs = append(errs, perr.Error())
		}
		base.Panel = p
	}
	if len(base.Tiers) == 0 {
		errs = append(errs, "review roster: shipped base declares no tiers")
	}
	seenTier := map[string]bool{}
	seenLeaf := map[string]bool{}
	for i, t := range base.Tiers {
		if strings.TrimSpace(t.Name) == "" {
			errs = append(errs, fmt.Sprintf("review roster: shipped base tiers[%d] has an empty name", i))
		} else if seenTier[t.Name] {
			errs = append(errs, fmt.Sprintf("review roster: shipped base declares tier %q twice", t.Name))
		}
		seenTier[t.Name] = true
		for j, leaf := range t.Leaves {
			if strings.TrimSpace(leaf) == "" {
				errs = append(errs, fmt.Errorf("review roster: shipped base tiers[%d].leaves[%d] is empty", i, j).Error())
				continue
			}
			if seenLeaf[leaf] {
				errs = append(errs, fmt.Sprintf("review roster: shipped base lists leaf %q in more than one place", leaf))
			}
			seenLeaf[leaf] = true
		}
	}
	if base.Panel != nil {
		if _, ok := base.Panel.Roles[DefaultRole]; !ok {
			errs = append(errs, fmt.Sprintf("review roster: shipped base does not define the default generalist role %q", DefaultRole))
		}
		if _, ok := base.Panel.Lenses[DefaultLens]; !ok {
			errs = append(errs, fmt.Sprintf("review roster: shipped base does not define the default lens %q", DefaultLens))
		}
		for _, leaf := range sortedKeys(base.Panel.LeafRoles) {
			lr := base.Panel.LeafRoles[leaf]
			if !seenLeaf[leaf] {
				errs = append(errs, fmt.Sprintf("review roster: shipped base panel.leaf_roles names %q which is not a seat in any tier", leaf))
			}
			if verr := validateLeafRole(base.Panel, leaf, lr); verr != nil {
				errs = append(errs, verr.Error())
			}
		}
	}
	if len(errs) > 0 {
		return nil, errors.New(joinDiags(errs))
	}
	return &base, nil
}

// joinDiags renders a deterministic, newline-separated diagnostic list.
func joinDiags(errs []string) string {
	sort.Strings(errs)
	return strings.Join(errs, "\n")
}

func parseBasePanel(raw json.RawMessage) (*BasePanel, error) {
	var doc struct {
		Roles     map[string]json.RawMessage `json:"roles"`
		Lenses    map[string]json.RawMessage `json:"lenses"`
		LeafRoles map[string]json.RawMessage `json:"leaf_roles"`
	}
	if err := json.Unmarshal(raw, &doc); err != nil {
		return nil, fmt.Errorf("review roster: parse shipped base panel: %w", err)
	}
	p := &BasePanel{
		Roles:     map[string]RoleDef{},
		Lenses:    map[string]LensDef{},
		LeafRoles: map[string]LeafRole{},
	}
	var errs []string
	for _, k := range sortedKeys(doc.Roles) {
		if isCommentKey(k) {
			continue
		}
		var d RoleDef
		if err := json.Unmarshal(doc.Roles[k], &d); err != nil {
			errs = append(errs, fmt.Sprintf("review roster: shipped base panel.roles[%q]: %v", k, err))
			continue
		}
		p.Roles[k] = d
	}
	for _, k := range sortedKeys(doc.Lenses) {
		if isCommentKey(k) {
			continue
		}
		var d LensDef
		if err := json.Unmarshal(doc.Lenses[k], &d); err != nil {
			errs = append(errs, fmt.Sprintf("review roster: shipped base panel.lenses[%q]: %v", k, err))
			continue
		}
		p.Lenses[k] = d
	}
	for _, k := range sortedKeys(doc.LeafRoles) {
		if isCommentKey(k) {
			continue
		}
		var d LeafRole
		if err := json.Unmarshal(doc.LeafRoles[k], &d); err != nil {
			errs = append(errs, fmt.Sprintf("review roster: shipped base panel.leaf_roles[%q]: %v", k, err))
			continue
		}
		p.LeafRoles[k] = d
	}
	if len(p.Roles) == 0 {
		errs = append(errs, "review roster: shipped base panel declares no roles")
	}
	if len(p.Lenses) == 0 {
		errs = append(errs, "review roster: shipped base panel declares no lenses")
	}
	if len(errs) > 0 {
		return nil, errors.New(joinDiags(errs))
	}
	return p, nil
}

// validateLeafRole mirrors the live roster validator: a PRESENT leaf_roles
// entry must carry both role and lens, and both must be defined. A missing
// entry is the graceful generalist default (handled by the compiler).
func validateLeafRole(p *BasePanel, leaf string, lr LeafRole) error {
	if lr.Role == "" || lr.Lens == "" {
		return fmt.Errorf("review roster: shipped base panel.leaf_roles[%q] is a half entry (role %q, lens %q); both are required", leaf, lr.Role, lr.Lens)
	}
	if _, ok := p.Roles[lr.Role]; !ok {
		return fmt.Errorf("review roster: shipped base panel.leaf_roles[%q] references undefined role %q", leaf, lr.Role)
	}
	if _, ok := p.Lenses[lr.Lens]; !ok {
		return fmt.Errorf("review roster: shipped base panel.leaf_roles[%q] references undefined lens %q", leaf, lr.Lens)
	}
	return nil
}

// ── sparse declarations ─────────────────────────────────────────────────────

// FieldValue is one declared exception key: either an explicit value or the
// typed reset marker (revert this key to the shipped default).
type FieldValue[T any] struct {
	Reset bool
	Value T
}

// ReviewerDecl is the sparse declaration of one reviewer (shipped seat or
// declared slot). A nil field means the key was omitted (inherit).
type ReviewerDecl struct {
	Active *FieldValue[bool]
	Role   *FieldValue[string]
	Lens   *FieldValue[string]
	Model  *FieldValue[string]
	Order  *FieldValue[int]
	Alias  *FieldValue[string]
}

// LayerDeclarations is one parsed declaration layer. Layer is "user" or
// "repo"; Source is the display path used in diagnostics.
type LayerDeclarations struct {
	Layer     string
	Source    string
	Count     *int
	Reviewers map[string]*ReviewerDecl
}

// errNullRootDocument is the typed cause carried by every root-null
// rejection (a caller can test for it with errors.Is).
var errNullRootDocument = errors.New("the document is `null`; expected a JSON object")

// parseRootObject parses one JSONC document whose ROOT must be a JSON object.
//
// jsonc.Parse deliberately turns a `null` document into an empty map (a
// merge-friendly convention shared with the overlay deep-merger). For a
// roster declaration layer or the shipped base that convention is unsafe: a
// file holding only `null` would silently read as "nothing declared" and
// inherit everything. Here a null root is a typed error; every other
// non-object root (array, string, number, boolean) already fails at
// Unmarshal because the target is a map.
func parseRootObject(raw []byte) (map[string]any, error) {
	var root map[string]any
	if err := json.Unmarshal(jsonc.Normalize(raw), &root); err != nil {
		return nil, err
	}
	if root == nil {
		return nil, errNullRootDocument
	}
	return root, nil
}

// ParseRosterDeclarations parses one sparse declarations file (JSONC). layer
// is "user" or "repo" and only labels diagnostics; source is the display path
// named in errors. It fails closed on invalid syntax, a `null` or non-object
// root document, unknown keys, null values and ill-typed values. An empty or
// whitespace-only document is a valid (empty) layer.
func ParseRosterDeclarations(layer, source string, raw []byte) (*LayerDeclarations, error) {
	d := &LayerDeclarations{Layer: layer, Source: source, Reviewers: map[string]*ReviewerDecl{}}
	if strings.TrimSpace(string(raw)) == "" {
		return d, nil
	}
	root, err := parseRootObject(raw)
	switch {
	case err == nil:
	case errors.Is(err, errNullRootDocument):
		return nil, fmt.Errorf("review roster: %s declarations %s: %w — a declaration file must hold an object (allowed top-level keys: count, reviewers); delete the file or use {} to declare an empty layer", layer, source, err)
	default:
		return nil, fmt.Errorf("review roster: %s declarations %s: invalid JSON: %w", layer, source, err)
	}
	at := fmt.Sprintf("review roster: %s declarations %s", layer, source)
	var errs []string
	for _, k := range sortedKeys(root) {
		v := root[k]
		switch {
		case isCommentKey(k):
			// comment carrier — ignored
		case k == "count":
			n, cerr := decodeCount(v)
			if cerr != nil {
				errs = append(errs, fmt.Sprintf("%s: count: %v", at, cerr))
				continue
			}
			d.Count = &n
		case k == "reviewers":
			m, ok := v.(map[string]any)
			if !ok {
				errs = append(errs, fmt.Sprintf("%s: reviewers must be an object keyed by full agent ID", at))
				continue
			}
			for _, id := range sortedKeys(m) {
				em, ok := m[id].(map[string]any)
				if !ok {
					errs = append(errs, fmt.Sprintf("%s: reviewers[%q] must be an object of exception keys", at, id))
					continue
				}
				decl, perrs := parseReviewerDecl(layer, source, id, em)
				errs = append(errs, perrs...)
				if len(perrs) == 0 {
					d.Reviewers[id] = decl
				}
			}
		default:
			errs = append(errs, fmt.Sprintf("%s: unknown top-level key %q (allowed: count, reviewers)", at, k))
		}
	}
	if len(errs) > 0 {
		return nil, errors.New(joinDiags(errs))
	}
	return d, nil
}

// decodeCount validates the count shorthand value: an integer in
// [MinActiveReviewers, MaxActiveReviewers].
func decodeCount(v any) (int, error) {
	n, err := decodeInt(v)
	if err != nil {
		return 0, err
	}
	if n < MinActiveReviewers || n > MaxActiveReviewers {
		return 0, fmt.Errorf("must be an integer in [%d, %d] (2 = b,c; 3 = a,b,c; 4 = a..d; 5 = a..e), got %d", MinActiveReviewers, MaxActiveReviewers, n)
	}
	return n, nil
}

func decodeInt(v any) (int, error) {
	f, ok := v.(float64)
	if !ok {
		return 0, fmt.Errorf("must be a JSON integer (got %s)", jsonTypeName(v))
	}
	if f != math.Trunc(f) || f < math.MinInt32 || f > math.MaxInt32 {
		return 0, fmt.Errorf("must be an integer without a fractional part (got %v)", f)
	}
	return int(f), nil
}

func jsonTypeName(v any) string {
	switch v.(type) {
	case nil:
		return "null"
	case string:
		return "string"
	case bool:
		return "boolean"
	case float64:
		return "number"
	case []any:
		return "array"
	case map[string]any:
		return "object"
	}
	return fmt.Sprintf("%T", v)
}

// parseReviewerDecl parses one reviewer entry. It returns the declaration
// plus every diagnostic found (empty when the entry is valid).
func parseReviewerDecl(layer, source, id string, entry map[string]any) (*ReviewerDecl, []string) {
	at := fmt.Sprintf("review roster: %s declarations %s: reviewers[%q]", layer, source, id)
	if !IsValidReviewerID(id) {
		return nil, []string{fmt.Sprintf("%s: not a valid reviewer agent ID (expected %q<slot>, lowercase letters, digits and dashes)", at, ReviewerAgentPrefix)}
	}
	d := &ReviewerDecl{}
	var errs []string
	for _, key := range sortedKeys(entry) {
		raw := entry[key]
		keyAt := at + "." + key
		switch key {
		case KeyActive, KeyRole, KeyLens, KeyModel, KeyOrder, KeyAlias:
		default:
			errs = append(errs, fmt.Sprintf("%s: unknown exception key (allowed: active, role, lens, model, order, alias)", keyAt))
			continue
		}
		reset, value, err := classifyValue(raw)
		if err != nil {
			errs = append(errs, fmt.Sprintf("%s: %v", keyAt, err))
			continue
		}
		switch key {
		case KeyActive:
			if reset {
				d.Active = &FieldValue[bool]{Reset: true}
				continue
			}
			b, ok := value.(bool)
			if !ok {
				errs = append(errs, fmt.Sprintf("%s: must be a JSON boolean (got %s)", keyAt, jsonTypeName(value)))
				continue
			}
			d.Active = &FieldValue[bool]{Value: b}
		case KeyRole, KeyLens:
			s, serr := decodeIdentifier(value, reset)
			if serr != nil {
				errs = append(errs, fmt.Sprintf("%s: %v", keyAt, serr))
				continue
			}
			fv := &FieldValue[string]{Reset: reset, Value: s}
			if key == KeyRole {
				d.Role = fv
			} else {
				d.Lens = fv
			}
		case KeyModel:
			s, serr := decodeModelString(value, reset)
			if serr != nil {
				errs = append(errs, fmt.Sprintf("%s: %v", keyAt, serr))
				continue
			}
			d.Model = &FieldValue[string]{Reset: reset, Value: s}
		case KeyOrder:
			if reset {
				d.Order = &FieldValue[int]{Reset: true}
				continue
			}
			n, nerr := decodeInt(value)
			if nerr != nil {
				errs = append(errs, fmt.Sprintf("%s: %v", keyAt, nerr))
				continue
			}
			d.Order = &FieldValue[int]{Value: n}
		case KeyAlias:
			s, serr := decodeIdentifier(value, reset)
			if serr != nil {
				errs = append(errs, fmt.Sprintf("%s: %v", keyAt, serr))
				continue
			}
			d.Alias = &FieldValue[string]{Reset: reset, Value: s}
		}
	}
	if len(errs) > 0 {
		sort.Strings(errs)
		return nil, errs
	}
	return d, nil
}

// classifyValue splits a declared value into a reset marker or a plain value.
// JSON null is rejected explicitly: it is NOT a reset and NOT an omission.
func classifyValue(raw any) (reset bool, value any, err error) {
	switch t := raw.(type) {
	case nil:
		return false, nil, fmt.Errorf("null is not a reset marker and not an omission; omit the key to inherit, or use %q / {\"$reset\":\"shipped\"} to reset", ResetMarker)
	case string:
		if t == ResetMarker {
			return true, nil, nil
		}
		return false, t, nil
	case map[string]any:
		if len(t) == 1 {
			if rv, ok := t[ResetObjectKey]; ok && rv == ResetObjectValue {
				return true, nil, nil
			}
		}
		return false, nil, errors.New("object values are only valid as the reset marker {\"$reset\":\"shipped\"}")
	case bool, float64:
		return false, t, nil
	}
	return false, nil, errors.New("unsupported value type")
}

// decodeIdentifier validates a role/lens/alias string: non-empty, no
// surrounding whitespace. A reset marker yields the empty string.
func decodeIdentifier(value any, reset bool) (string, error) {
	if reset {
		return "", nil
	}
	s, ok := value.(string)
	if !ok {
		return "", fmt.Errorf("must be a string (got %s)", jsonTypeName(value))
	}
	if s == "" || s != strings.TrimSpace(s) {
		return "", errors.New("must be a non-empty string without surrounding whitespace")
	}
	return s, nil
}

// decodeModelString validates a declared model string. File-indirected model
// pointers ({file:...}) are deliberately NOT declarable: the compiler picks
// up the legacy selector file automatically, and a hand-written {file:...}
// pointer could dangle and fail the whole OpenCode config load.
func decodeModelString(value any, reset bool) (string, error) {
	if reset {
		return "", nil
	}
	s, ok := value.(string)
	if !ok {
		return "", fmt.Errorf("must be a model string (got %s)", jsonTypeName(value))
	}
	if s == "" || s != strings.TrimSpace(s) {
		return "", errors.New("must be a non-empty model string without surrounding whitespace")
	}
	if strings.ContainsAny(s, " \t\n") {
		return "", errors.New("must not contain whitespace")
	}
	if strings.Contains(s, "{file:") {
		return "", fmt.Errorf("file-indirected model pointers are not declarable; the compiler reads the legacy selector %s/<agent-id> automatically", LegacySelectorDir)
	}
	return s, nil
}
