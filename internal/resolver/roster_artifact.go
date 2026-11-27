package resolver

// Reviewer-roster compiler, part 2: the generated artifact and its
// human-readable preview. Both derive ONLY from a CompiledRoster, so the
// bytes `update` writes and the text `--dry-run` prints can never disagree.

import (
	"encoding/json"
	"errors"
	"fmt"
	"strings"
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

// rosterArtifact is the generated effective roster: the shipped base's
// legacy shape with the inert panel subkeys (class_ownership, quorum,
// escalation) and every comment key dropped, plus the additive `roster`
// section carrying per-seat values and per-key contribution sources.
type rosterArtifact struct {
	SchemaVersion       int                `json:"schema_version"`
	Generated           rosterGenerated    `json:"generated"`
	Tiers               []rosterTier       `json:"tiers"`
	FailFast            bool               `json:"fail_fast"`
	EscalationPolicy    string             `json:"escalation_policy"`
	FindingsCombination string             `json:"findings_combination"`
	Panel               rosterPanel        `json:"panel"`
	LightweightReview   *LightweightReview `json:"lightweight_review,omitempty"`
	Roster              rosterSection      `json:"roster"`
}

type rosterGenerated struct {
	By       string `json:"by"`
	Compiler string `json:"compiler"`
	Note     string `json:"note"`
}

type rosterTier struct {
	Name                  string   `json:"name"`
	Description           string   `json:"description"`
	Leaves                []string `json:"leaves"`
	WithinTierAggregation string   `json:"within_tier_aggregation"`
	Disabled              bool     `json:"disabled"`
}

type rosterPanel struct {
	Roles     map[string]RoleDef  `json:"roles"`
	Lenses    map[string]LensDef  `json:"lenses"`
	LeafRoles map[string]LeafRole `json:"leaf_roles"`
}

type rosterSection struct {
	SchemaVersion int `json:"schema_version"`
	// Compiled is true for every roster the compiler emitted. The corpus
	// placeholder seed carries false, so an uncompiled copy is mechanically
	// distinguishable from an effective roster.
	Compiled bool   `json:"compiled"`
	Mode     string `json:"mode"`
	// SessionModelFallback records ONLY that capability
	// core/review-session-model-fallback is selected. In handoff H1 it is a
	// record of intent: it changes no model binding in opencode.jsonc and no
	// seat inherits the calling session's model. Session-model inheritance,
	// with its disclosure in the orchestrator, arrives with handoff H2.
	SessionModelFallback bool         `json:"session_model_fallback"`
	ActiveCount          int          `json:"active_count"`
	GeneralistCount      int          `json:"generalist_count"`
	Layers               rosterLayers `json:"layers"`
	Seats                []rosterSeat `json:"seats"`
}

type rosterLayers struct {
	User rosterLayer `json:"user"`
	Repo rosterLayer `json:"repo"`
}

type rosterLayer struct {
	Source  string `json:"source"`
	Present bool   `json:"present"`
}

// rosterSeat carries one registered seat (active or inactive).
type rosterSeat struct {
	ID       string            `json:"id"`
	Declared bool              `json:"declared"`
	Active   bool              `json:"active"`
	Tier     string            `json:"tier"`
	Role     string            `json:"role"`
	Lens     string            `json:"lens"`
	Order    int               `json:"order"`
	Alias    string            `json:"alias,omitempty"`
	Model    rosterModel       `json:"model"`
	Sources  map[string]string `json:"sources"`
}

type rosterModel struct {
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

// MarshalArtifact serializes the effective roster deterministically
// (4-space indent, trailing newline, map keys sorted). Identical inputs
// produce identical bytes.
func (r *CompiledRoster) MarshalArtifact() ([]byte, error) {
	if r == nil || r.base == nil {
		return nil, errors.New("review roster: cannot marshal an uncompiled roster")
	}
	seats := make([]rosterSeat, 0, len(r.Seats))
	for _, s := range r.Seats {
		m := rosterModel{Binding: s.Model.Kind}
		switch s.Model.Kind {
		case ModelLiteral:
			m.Value = s.Model.Value
		case ModelSelector:
			m.Path = s.Model.Path
		}
		seats = append(seats, rosterSeat{
			ID: s.ID, Declared: s.Declared, Active: s.Active, Tier: s.Tier,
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
	tiers := make([]rosterTier, 0, len(r.Tiers))
	for _, t := range r.Tiers {
		if len(t.Leaves) == 0 {
			continue
		}
		tiers = append(tiers, rosterTier{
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
	a := rosterArtifact{
		SchemaVersion: rosterArtifactSchemaVersion,
		Generated: rosterGenerated{
			By:       "vh-agent-harness update",
			Compiler: rosterCompilerVersion,
			Note:     "GENERATED effective reviewer roster — do not hand-edit; `vh-agent-harness update` overwrites it. Compiled from the shipped base (.opencode/config/review-tiers.json), the optional user-level and repo-level sparse declarations, and the repo legacy model selectors. The per-key contribution source of every value is recorded in roster.seats[].sources. roster.session_model_fallback only records that core/review-session-model-fallback is selected; in this release it changes no model binding.",
		},
		Tiers:               tiers,
		FailFast:            r.base.FailFast,
		EscalationPolicy:    r.base.EscalationPolicy,
		FindingsCombination: r.base.FindingsCombination,
		Panel:               rosterPanel{Roles: r.base.Panel.Roles, Lenses: r.base.Panel.Lenses, LeafRoles: leafRoles},
		LightweightReview:   r.base.LightweightReview,
		Roster: rosterSection{
			SchemaVersion:        rosterSectionSchemaVersion,
			Compiled:             true,
			Mode:                 string(r.Mode),
			SessionModelFallback: r.SessionModelFallback,
			ActiveCount:          r.ActiveCount(),
			GeneralistCount:      r.GeneralistCount(),
			Layers:               rosterLayers{User: rosterLayer(r.User), Repo: rosterLayer(r.Repo)},
			Seats:                seats,
		},
	}
	out, err := json.MarshalIndent(a, "", "    ")
	if err != nil {
		return nil, fmt.Errorf("review roster: marshal artifact: %w", err)
	}
	return append(out, '\n'), nil
}

// EmittedModelRef returns the `model` value of a seat's agent block in the
// emitted opencode.jsonc. It is the ONE definition of the emitted binding:
// the seam writes exactly this string (internal/cli/roster_config.go) and the
// dry-run preview prints it, so the preview can never describe a binding
// other than the one `update` writes.
//
// In handoff H1 the value never depends on the session-model fallback. An
// unresolved seat keeps today's {file:./<legacy selector dir>/<id>}
// reference, so the live file-based model preflight keeps refusing the
// dispatch until the operator configures a model: a seat can never silently
// run on the calling session's model. Dropping that reference
// (session-model inheritance, with its disclosure in the orchestrator) is
// handoff H2.
func EmittedModelRef(s Seat) string {
	switch s.Model.Kind {
	case ModelLiteral:
		return s.Model.Value
	case ModelSelector:
		return "{file:./" + s.Model.Path + "}"
	}
	return "{file:./" + LegacySelectorDir + "/" + s.ID + "}"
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
		fmt.Fprintf(&b, "    %s (%s, tier %s%s): role=%s lens=%s order=%s model=%s -> %s",
			s.ID, tagged(status, s.Sources.Active), s.Tier, declaredSuffix(s.Declared),
			tagged(s.Role, s.Sources.Role), tagged(s.Lens, s.Sources.Lens),
			tagged(fmt.Sprintf("%d", s.Order), s.Sources.Order), modelLabel(s, r.SessionModelFallback),
			EmittedModelRef(s))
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

// modelLabel renders the resolved model binding with its source. In H1 an
// unresolved seat is refused until a model is configured whether or not the
// fallback capability is selected: the capability changes no binding, so the
// preview must never say the seat inherits the calling session's model.
func modelLabel(s Seat, fallback bool) string {
	switch s.Model.Kind {
	case ModelLiteral:
		return "literal " + tagged(s.Model.Value, s.Sources.Model)
	case ModelSelector:
		return "selector " + tagged(s.Model.Path, s.Sources.Model)
	}
	if fallback {
		return "unresolved (fallback selected, no live effect until H2: binding unchanged, refused until a model is configured)"
	}
	return "unresolved (refused until a model is configured)"
}

// fallbackLabel names the session-model fallback SELECTION. A selected
// fallback has no live effect in H1, which the label must say.
func fallbackLabel(on bool) string {
	if on {
		return "selected (no live effect until H2)"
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
