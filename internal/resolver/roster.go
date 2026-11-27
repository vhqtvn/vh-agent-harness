package resolver

// Reviewer-roster compiler (Handoff H1a — the pure half).
//
// This file resolves sparse reviewer-roster declarations into ONE effective
// roster. It is PURE: parsed inputs in, a deterministic CompiledRoster out —
// no filesystem, no environment, no corpus access. The CLI seam
// (internal/cli/seam.go) owns reading the inputs (shipped base bytes, the
// optional user-level and repo-level declaration files, the legacy selector
// state) and writing the compiled artifact; `--dry-run` and `doctor` re-run
// this same function so every surface agrees on the effective roster.
//
// # Resolution model
//
// Per-key precedence, lowest to highest: shipped -> user -> repo. Omitting a
// key inherits the value resolved by the layer below. A higher layer reverts a
// key to the shipped default with the TYPED reset marker ("@reset" or
// {"$reset":"shipped"}); JSON null is NOT a reset — it is a parse error. A
// reset suppresses every LOWER layer's declaration of that key, not only the
// resetting layer's own.
//
// Exception keys (per reviewer, keyed by FULL agent ID): active, role, lens,
// model, order, alias. A model selection never activates a seat; an alias is
// display-only and never changes identity; active:false suppresses membership
// inherited from lower layers.
//
// A reviewer ID that is not a shipped seat is a DECLARED (custom) slot: it is
// compiled into a genuine registered agent ID, never an alias over a shipped
// seat. Declared slots are active by default and join the first shipped tier.
//
// # Fail-closed vs intentionally-unresolved
//
// Invalid syntax, unreadable input, unknown keys, null values and gate
// violations (active count, generalist floor, undefined role/lens, a last-id
// segment shared by two active seats) are hard
// errors. A seat whose model resolves to nothing is NOT an error: it carries
// the distinct ModelUnresolved binding. In handoff H1 that binding is emitted
// as today's {file:...} selector reference whatever the session-model
// fallback selection (see EmittedModelRef), so the live review keeps today's
// refusal; session-model inheritance arrives with H2.

import (
	"errors"
	"fmt"
	"regexp"
	"sort"
	"strings"
)

// Capability IDs of the reviewer-roster compiler and its optional fallback.
const (
	CapabilityReviewRoster               = "core/review-roster"
	CapabilityReviewSessionModelFallback = "core/review-session-model-fallback"
)

// Paths and identifiers of the roster compiler's inputs and output.
const (
	// ShippedBaseRelPath is the shipped base roster inside the corpus and the
	// rendered tree, repo-relative. It is an INPUT of the compiler and is
	// never written by it.
	ShippedBaseRelPath = ".opencode/config/review-tiers.json"
	// LegacyOverrideRelPath is the project-owned legacy roster override. It
	// is NOT an input of the compiler (the declaration file replaces it); the
	// seam only reports its presence.
	LegacyOverrideRelPath = ".opencode/repo-configs/review-tiers.json"
	// RosterArtifactRelPath is the generated (platform_managed) effective
	// roster, repo-relative.
	RosterArtifactRelPath = ".opencode/config/effective-review-roster.json"
	// RepoRosterDeclRelPath is the optional repo-level sparse declarations
	// file (operator-owned; the compiler only ever READS it).
	RepoRosterDeclRelPath = ".opencode/repo-configs/review-roster.json"
	// UserRosterFileName is the user-level declarations file name, directly
	// under the user config dir for the harness (see UserRosterPath).
	UserRosterFileName = "review-roster.json"
	// UserHarnessConfigDir is the per-harness directory under the user
	// config base (the directory the redlines registry also lives in).
	UserHarnessConfigDir = "vh-agent-harness"
	// LegacySelectorDir is the repo-local, gitignored directory holding the
	// legacy per-agent model selectors (.local/config/agent-model/<agent>).
	LegacySelectorDir = ".local/config/agent-model"
	// ReviewerAgentPrefix is the required prefix of every reviewer agent ID
	// (shipped seats and declared slots alike).
	ReviewerAgentPrefix = "commit-reviewer-"
)

// Generalist roles (the roster must keep at least two ACTIVE generalist
// seats) and the default role/lens of a declared slot.
const (
	RoleRedundant       = "r1_redundant"
	RoleBackupSecondary = "r1_backup_secondary"
	DefaultRole         = RoleRedundant
	DefaultLens         = "block_finder"
)

// Panel capacity fences and the default rank of a declared slot. Shipped
// seats rank 10, 20, 30, ... in base order, so a declared slot that declares
// no order sorts after the shipped pool.
const (
	MinActiveReviewers   = 2
	MaxActiveReviewers   = 5
	DefaultDeclaredOrder = 100
)

// Contribution sources of a resolved key.
const (
	SourceShipped        = "shipped"
	SourceUser           = "user"
	SourceRepo           = "repo"
	SourceDefault        = "default"
	SourceLegacySelector = "legacy-selector"
	SourceUnresolved     = "unresolved"
	// SourceResetSuffix marks a key a layer reverted to the shipped value
	// ("repo:reset").
	SourceResetSuffix = ":reset"
	// SourceCountSuffix marks the active key as derived from the count
	// shorthand ("repo:count").
	SourceCountSuffix = ":count"
)

// Model binding kinds.
const (
	ModelLiteral    = "literal"
	ModelSelector   = "selector"
	ModelUnresolved = "unresolved"
)

// RosterMode is the per-repo relationship to the user-level layer
// (review_roster.mode in vh-harness-profile.yml).
type RosterMode string

const (
	// RosterModeInherit reads the user-level layer (the default for adopting
	// profiles when the key is absent).
	RosterModeInherit RosterMode = "inherit"
	// RosterModeRepoOnly ignores the user-level layer entirely; every
	// reviewer declaration must originate in the repo.
	RosterModeRepoOnly RosterMode = "repo-only"
	// RosterModeDisabled turns the compiler off for the repo.
	RosterModeDisabled RosterMode = "disabled"
)

// ParseRosterMode validates a review_roster.mode value.
func ParseRosterMode(raw string) (RosterMode, error) {
	switch RosterMode(strings.TrimSpace(raw)) {
	case RosterModeInherit:
		return RosterModeInherit, nil
	case RosterModeRepoOnly:
		return RosterModeRepoOnly, nil
	case RosterModeDisabled:
		return RosterModeDisabled, nil
	}
	return "", fmt.Errorf("review roster: unknown review_roster.mode %q (allowed: disabled | inherit | repo-only)", raw)
}

// ResolveRosterActivation decides whether the compiler runs for a repo.
// rosterSelected reports whether capability core/review-roster is selected;
// modeSet reports whether the profile carries an explicit review_roster.mode.
//
//   - capability unselected               -> compiler bypassed (the
//     default-out state; an explicit `disabled` mode is consistent with it).
//   - capability selected, mode disabled  -> contradiction: the profile both
//     adopts and disables the compiler. Fail closed rather than silently
//     honoring one side.
//   - capability unselected, mode inherit
//     or repo-only                        -> contradiction: the profile
//     configures a compiler it did not adopt.
func ResolveRosterActivation(rosterSelected, modeSet bool, mode RosterMode) (active bool, err error) {
	switch {
	case rosterSelected && modeSet && mode == RosterModeDisabled:
		return false, errors.New("review roster: review_roster.mode is `disabled` but capability core/review-roster is selected — remove the capability or set review_roster.mode to inherit | repo-only")
	case !rosterSelected && modeSet && mode != RosterModeDisabled:
		return false, fmt.Errorf("review roster: review_roster.mode is %q but capability core/review-roster is not selected — add core/review-roster to capabilities or remove the review_roster block", mode)
	}
	return rosterSelected, nil
}

// reviewerIDRe is the grammar of a reviewer agent ID: the cluster prefix plus
// a lowercase project-named slot.
var reviewerIDRe = regexp.MustCompile(`^` + regexp.QuoteMeta(ReviewerAgentPrefix) + `[a-z][a-z0-9]*(-[a-z0-9]+)*$`)

// IsValidReviewerID reports whether id is a well-formed reviewer agent ID.
func IsValidReviewerID(id string) bool {
	return reviewerIDRe.MatchString(id)
}

// countMembership is the count shorthand (shipped seats only, Decision 6).
var countMembership = map[int][]string{
	2: {"commit-reviewer-b", "commit-reviewer-c"},
	3: {"commit-reviewer-a", "commit-reviewer-b", "commit-reviewer-c"},
	4: {"commit-reviewer-a", "commit-reviewer-b", "commit-reviewer-c", "commit-reviewer-d"},
	5: {"commit-reviewer-a", "commit-reviewer-b", "commit-reviewer-c", "commit-reviewer-d", "commit-reviewer-e"},
}

// ModelBinding is a seat's resolved model binding.
type ModelBinding struct {
	// Kind is ModelLiteral, ModelSelector or ModelUnresolved.
	Kind string
	// Value is the model string (Kind == ModelLiteral).
	Value string
	// Path is the repo-relative selector path (Kind == ModelSelector).
	Path string
}

// SeatSources records the contribution source of every exception key. An
// unset key (no shipped value, no declaration) carries "".
type SeatSources struct {
	Active string
	Role   string
	Lens   string
	Order  string
	Alias  string
	Model  string
}

// Seat is one registered reviewer seat (shipped or declared) in the compiled
// roster. ID is the full agent ID and the attribution identity.
type Seat struct {
	ID       string
	Declared bool
	Active   bool
	Tier     string
	Role     string
	Lens     string
	Order    int
	Alias    string
	Model    ModelBinding
	Sources  SeatSources
}

// CompiledTier is one cascade tier of the effective roster: only ACTIVE
// seats, in (order, full ID) rank. A tier with no active seat is disabled.
type CompiledTier struct {
	Name                  string
	Description           string
	Leaves                []string
	WithinTierAggregation string
	Disabled              bool
}

// LayerProvenance records one declaration layer the compiler may have read.
type LayerProvenance struct {
	// Source is the display path (never an absolute home path).
	Source string
	// Present reports whether the declaration file existed and was read.
	Present bool
}

// CompiledRoster is the one effective roster plus its per-key provenance.
type CompiledRoster struct {
	Mode                 RosterMode
	SessionModelFallback bool
	User                 LayerProvenance
	Repo                 LayerProvenance
	// Seats holds every REGISTERED seat (active and inactive) in
	// (order, full ID) rank.
	Seats []Seat
	Tiers []CompiledTier
	base  *BaseRoster
}

// RosterInput is the complete, parsed input of CompileRoster.
type RosterInput struct {
	// Base is the parsed shipped base roster.
	Base *BaseRoster
	// Mode is the effective review_roster.mode (inherit when the profile
	// key is absent). Disabled is rejected: an active compiler never runs
	// in disabled mode (see ResolveRosterActivation).
	Mode RosterMode
	// User is the parsed user-level layer (nil when absent, ignored under
	// repo-only).
	User *LayerDeclarations
	// Repo is the parsed repo-level layer (nil when absent).
	Repo *LayerDeclarations
	// LegacySelectorNonEmpty lists reviewer IDs whose repo legacy selector
	// file (.local/config/agent-model/<id>) exists and is non-empty.
	LegacySelectorNonEmpty map[string]bool
	// SessionModelFallback reports whether capability
	// core/review-session-model-fallback is selected for the install. In H1
	// it is an annotation only: it never changes how a key resolves and never
	// changes the emitted model binding (see EmittedModelRef), just how an
	// unresolved binding is reported.
	SessionModelFallback bool
	// IsKnownAgent reports whether an agent ID is known outside the roster
	// (baseline or capability-provided). A declared slot must not collide
	// with one. Nil disables the check.
	IsKnownAgent func(id string) bool
	// UserSource and RepoSource are the display paths recorded as layer
	// provenance. They must not be absolute home paths.
	UserSource string
	RepoSource string
}

type seatState struct {
	Seat
	shipped bool
	sActive bool
	sRole   string
	sLens   string
	sOrder  int
}

// CompileRoster resolves the layered declarations into one effective roster.
// It is deterministic: identical inputs produce identical Seats and artifact
// bytes, regardless of JSON object key order in the declaration files. Every
// violation is reported in one joined diagnostic naming the layer, the
// reviewer and the key.
func CompileRoster(in RosterInput) (*CompiledRoster, error) {
	if in.Base == nil || in.Base.Panel == nil || len(in.Base.Tiers) == 0 {
		return nil, errors.New("review roster: no complete shipped base roster (panel and tiers are required)")
	}
	switch in.Mode {
	case RosterModeInherit, RosterModeRepoOnly:
	default:
		return nil, fmt.Errorf("review roster: compile requested with review_roster.mode %q; the compiler runs only in inherit or repo-only mode (it is bypassed when disabled or not adopted)", string(in.Mode))
	}
	if in.Mode == RosterModeRepoOnly && in.User != nil {
		return nil, fmt.Errorf("review roster: a user layer (%s) was supplied under review_roster.mode repo-only; the user-level layer is ignored in repo-only mode", in.User.Source)
	}
	layers := []*LayerDeclarations{in.User, in.Repo}

	// 1. Registered seats: the shipped pool (base order, rank 10, 20, ...)
	// plus every declared slot (sorted per layer).
	seats := map[string]*seatState{}
	var order []string
	rank := 0
	for _, t := range in.Base.Tiers {
		for _, leaf := range t.Leaves {
			rank++
			role, lens := DefaultRole, DefaultLens
			if lr, ok := in.Base.Panel.LeafRoles[leaf]; ok {
				role, lens = lr.Role, lr.Lens
			}
			seats[leaf] = &seatState{
				Seat:    Seat{ID: leaf, Tier: t.Name},
				shipped: true, sActive: !t.Disabled, sRole: role, sLens: lens, sOrder: rank * 10,
			}
			order = append(order, leaf)
		}
	}
	firstTier := in.Base.Tiers[0].Name
	var errs []string
	for _, layer := range layers {
		if layer == nil {
			continue
		}
		for _, id := range sortedKeys(layer.Reviewers) {
			if _, exists := seats[id]; exists {
				continue
			}
			if !IsValidReviewerID(id) {
				errs = append(errs, fmt.Sprintf("review roster: %s declarations %s: reviewers[%q] is not a valid reviewer agent ID (expected %q<slot>)", layer.Layer, layer.Source, id, ReviewerAgentPrefix))
				continue
			}
			if in.IsKnownAgent != nil && in.IsKnownAgent(id) {
				errs = append(errs, fmt.Sprintf("review roster: %s declarations %s: declared slot %q collides with an agent ID already known to the harness; choose another slot name", layer.Layer, layer.Source, id))
				continue
			}
			seats[id] = &seatState{Seat: Seat{ID: id, Declared: true, Tier: firstTier}}
			order = append(order, id)
		}
	}

	// 2. Count shorthand (shipped seats only): the repo count wins over the
	// user count, and no layer may combine it with an explicit active
	// override or a declared slot.
	var count *int
	countLayer := ""
	if in.Repo != nil && in.Repo.Count != nil {
		count, countLayer = in.Repo.Count, SourceRepo
	} else if in.User != nil && in.User.Count != nil {
		count, countLayer = in.User.Count, SourceUser
	}
	membership := map[string]bool{}
	if count != nil {
		for _, id := range countMembership[*count] {
			if s, ok := seats[id]; !ok || !s.shipped {
				errs = append(errs, fmt.Sprintf("review roster: count %d names seat %q which the shipped base does not register", *count, id))
				continue
			}
			membership[id] = true
		}
		for _, layer := range layers {
			if layer == nil {
				continue
			}
			for _, id := range sortedKeys(layer.Reviewers) {
				if layer.Reviewers[id].Active != nil {
					errs = append(errs, fmt.Sprintf("review roster: %s declarations %s: reviewers[%q].active cannot be combined with the count shorthand declared in the %s layer — use the count OR explicit active overrides", layer.Layer, layer.Source, id, countLayer))
				}
				if s := seats[id]; s != nil && !s.shipped {
					errs = append(errs, fmt.Sprintf("review roster: %s declarations %s: declared slot %q cannot be combined with the count shorthand declared in the %s layer — the count applies to shipped seats only", layer.Layer, layer.Source, id, countLayer))
				}
			}
		}
	}
	if len(errs) > 0 {
		return nil, errors.New(joinDiags(errs))
	}

	// 3. Per-key resolution, then the model chain.
	for _, id := range order {
		s := seats[id]
		var ud, rd ReviewerDecl
		if in.User != nil && in.User.Reviewers[id] != nil {
			ud = *in.User.Reviewers[id]
		}
		if in.Repo != nil && in.Repo.Reviewers[id] != nil {
			rd = *in.Repo.Reviewers[id]
		}
		var vErr error
		if count != nil {
			s.Active = membership[id]
			s.Sources.Active = countLayer + SourceCountSuffix
		} else {
			var src string
			s.Active, src, vErr = resolveKey(id, KeyActive, boolPtr(s.shipped, s.sActive), ud.Active, rd.Active, s.shipped)
			if vErr != nil {
				errs = append(errs, vErr.Error())
			} else if !s.shipped && src == "" {
				s.Active, src = true, SourceDefault
			}
			s.Sources.Active = src
		}
		if s.Role, s.Sources.Role, vErr = resolveKey(id, KeyRole, strPtr(s.shipped, s.sRole), ud.Role, rd.Role, s.shipped); vErr != nil {
			errs = append(errs, vErr.Error())
		} else if !s.shipped && s.Sources.Role == "" {
			s.Role, s.Sources.Role = DefaultRole, SourceDefault
		}
		if s.Lens, s.Sources.Lens, vErr = resolveKey(id, KeyLens, strPtr(s.shipped, s.sLens), ud.Lens, rd.Lens, s.shipped); vErr != nil {
			errs = append(errs, vErr.Error())
		} else if !s.shipped && s.Sources.Lens == "" {
			s.Lens, s.Sources.Lens = DefaultLens, SourceDefault
		}
		if s.Order, s.Sources.Order, vErr = resolveKey(id, KeyOrder, intPtr(s.shipped, s.sOrder), ud.Order, rd.Order, s.shipped); vErr != nil {
			errs = append(errs, vErr.Error())
		} else if !s.shipped && s.Sources.Order == "" {
			s.Order, s.Sources.Order = DefaultDeclaredOrder, SourceDefault
		}
		if s.Alias, s.Sources.Alias, vErr = resolveKey(id, KeyAlias, nil, ud.Alias, rd.Alias, s.shipped); vErr != nil {
			errs = append(errs, vErr.Error())
		}

		// Model chain (Decision 8.3): repo declaration -> repo legacy selector
		// -> user declaration -> unresolved. The chain is LAYERED exactly like
		// every other key: a reset at one layer suppresses every LOWER layer's
		// declaration and resolves to the SHIPPED state. For model the shipped
		// state is today's binding path for the seat — the repo's own legacy
		// selector when it is non-empty, otherwise unresolved (today's
		// refusal). A repo `model: "@reset"` therefore never consults the
		// user-layer model.
		if !s.shipped && ((ud.Model != nil && ud.Model.Reset) || (rd.Model != nil && rd.Model.Reset)) {
			errs = append(errs, fmt.Sprintf("review roster: reviewers[%q].model: reset marker on a declared slot — a declared slot has no shipped default to reset to; set an explicit value or omit the key", id))
		}
		s.Model = ModelBinding{Kind: ModelUnresolved}
		s.Sources.Model = SourceUnresolved
		shippedModel := func(source string) {
			if in.LegacySelectorNonEmpty[id] {
				s.Model = ModelBinding{Kind: ModelSelector, Path: LegacySelectorDir + "/" + id}
			}
			s.Sources.Model = source
		}
		switch {
		case rd.Model != nil && !rd.Model.Reset:
			s.Model = ModelBinding{Kind: ModelLiteral, Value: rd.Model.Value}
			s.Sources.Model = SourceRepo
		case rd.Model != nil && rd.Model.Reset:
			shippedModel(SourceRepo + SourceResetSuffix)
		case in.LegacySelectorNonEmpty[id]:
			s.Model = ModelBinding{Kind: ModelSelector, Path: LegacySelectorDir + "/" + id}
			s.Sources.Model = SourceLegacySelector
		case ud.Model != nil && !ud.Model.Reset:
			s.Model = ModelBinding{Kind: ModelLiteral, Value: ud.Model.Value}
			s.Sources.Model = SourceUser
		case ud.Model != nil && ud.Model.Reset:
			shippedModel(SourceUser + SourceResetSuffix)
		}

		if _, ok := in.Base.Panel.Roles[s.Role]; !ok {
			errs = append(errs, fmt.Sprintf("review roster: reviewers[%q].role %q is not an admitted role (admitted: %s)", id, s.Role, strings.Join(sortedKeys(in.Base.Panel.Roles), ", ")))
		}
		if _, ok := in.Base.Panel.Lenses[s.Lens]; !ok {
			errs = append(errs, fmt.Sprintf("review roster: reviewers[%q].lens %q is not an admitted lens (admitted: %s)", id, s.Lens, strings.Join(sortedKeys(in.Base.Panel.Lenses), ", ")))
		}
	}

	// 4. Rank order and the panel capacity fences.
	list := make([]*seatState, 0, len(order))
	for _, id := range order {
		list = append(list, seats[id])
	}
	sort.SliceStable(list, func(i, j int) bool {
		if list[i].Order != list[j].Order {
			return list[i].Order < list[j].Order
		}
		return list[i].ID < list[j].ID
	})
	active, generalists, activeRoles := 0, 0, []string{}
	for _, s := range list {
		if !s.Active {
			continue
		}
		active++
		activeRoles = append(activeRoles, s.ID+"="+s.Role)
		if s.Role == RoleRedundant || s.Role == RoleBackupSecondary {
			generalists++
		}
	}
	if active < MinActiveReviewers || active > MaxActiveReviewers {
		errs = append(errs, fmt.Sprintf("review roster: %d active reviewer seat(s); the active count must stay in [%d, %d]", active, MinActiveReviewers, MaxActiveReviewers))
	}
	if generalists < MinActiveReviewers {
		errs = append(errs, fmt.Sprintf("review roster: only %d active generalist seat(s); at least %d active seats must carry role %s or %s (active seats: %s)", generalists, MinActiveReviewers, RoleRedundant, RoleBackupSecondary, strings.Join(activeRoles, ", ")))
	}
	// Attribution stopgap: review consumers key a leaf on the LAST hyphen
	// segment of its id (the reference cascade builds its per-leaf key as
	// "tier<N>_<segment>"), so two ACTIVE seats sharing that segment collide
	// there even though their full ids differ. Fail closed until full-ID
	// attribution lands (H2). Inactive seats never join a tier, so only the
	// active set is checked.
	bySegment := map[string][]string{}
	for _, s := range list {
		if s.Active {
			seg := lastIDSegment(s.ID)
			bySegment[seg] = append(bySegment[seg], s.ID)
		}
	}
	for _, seg := range sortedKeys(bySegment) {
		if colliding := bySegment[seg]; len(colliding) > 1 {
			errs = append(errs, fmt.Sprintf("review roster: active seats %s share the last id segment %q, which review consumers key on for attribution — give every active seat a unique last segment (rename the declared seat(s))", strings.Join(colliding, ", "), seg))
		}
	}
	if len(errs) > 0 {
		return nil, errors.New(joinDiags(errs))
	}

	// 5. Tiers: only ACTIVE seats in rank order; a tier with no active seat
	// is disabled.
	tiers := make([]CompiledTier, 0, len(in.Base.Tiers))
	for _, t := range in.Base.Tiers {
		ct := CompiledTier{Name: t.Name, Description: t.Description, WithinTierAggregation: t.WithinTierAggregation, Leaves: []string{}}
		for _, s := range list {
			if s.Active && s.Tier == t.Name {
				ct.Leaves = append(ct.Leaves, s.ID)
			}
		}
		ct.Disabled = len(ct.Leaves) == 0
		tiers = append(tiers, ct)
	}
	out := &CompiledRoster{
		Mode:                 in.Mode,
		SessionModelFallback: in.SessionModelFallback,
		User:                 LayerProvenance{Source: in.UserSource, Present: in.User != nil},
		Repo:                 LayerProvenance{Source: in.RepoSource, Present: in.Repo != nil},
		Tiers:                tiers,
		base:                 in.Base,
	}
	for _, s := range list {
		out.Seats = append(out.Seats, s.Seat)
	}
	return out, nil
}

// lastIDSegment returns the text after the final hyphen of a reviewer agent
// id ("commit-reviewer-sec-audit" -> "audit"). Every well-formed reviewer id
// carries the hyphenated cluster prefix, so the result is never the whole id.
func lastIDSegment(id string) string {
	return id[strings.LastIndex(id, "-")+1:]
}

// resolveKey applies per-key precedence (shipped -> user -> repo) to one
// exception key. shipped is nil when the shipped layer has no value for the
// key (a declared slot, or model/alias on a shipped seat).
//
// Layers are visited lowest first, so a reset at one layer DISCARDS every
// lower layer's value for the key (it restores the shipped value); a higher
// layer may still set its own value on top of the reset.
func resolveKey[T comparable](id, key string, shipped *T, user, repo *FieldValue[T], shippedSeat bool) (T, string, error) {
	var zero T
	val := zero
	src := ""
	if shipped != nil {
		val = *shipped
		src = SourceShipped
	}
	for _, l := range []struct {
		name string
		f    *FieldValue[T]
	}{{SourceUser, user}, {SourceRepo, repo}} {
		if l.f == nil {
			continue
		}
		if l.f.Reset {
			if !shippedSeat {
				return zero, "", fmt.Errorf("review roster: reviewers[%q].%s: reset marker on a declared slot — a declared slot has no shipped default to reset to; set an explicit value or omit the key", id, key)
			}
			if shipped != nil {
				val = *shipped
			} else {
				val = zero
			}
			src = l.name + SourceResetSuffix
			continue
		}
		val = l.f.Value
		src = l.name
	}
	return val, src, nil
}

func boolPtr(on bool, v bool) *bool {
	if !on {
		return nil
	}
	return &v
}

func strPtr(on bool, v string) *string {
	if !on {
		return nil
	}
	return &v
}

func intPtr(on bool, v int) *int {
	if !on {
		return nil
	}
	return &v
}

// sortedKeys returns a map's keys sorted, so every walk over declarations
// and diagnostics is deterministic.
func sortedKeys[V any](m map[string]V) []string {
	out := make([]string, 0, len(m))
	for k := range m {
		out = append(out, k)
	}
	sort.Strings(out)
	return out
}

// ── compiled-roster accessors ───────────────────────────────────────────────

// Seat returns the compiled seat with the given full agent ID.
func (r *CompiledRoster) Seat(id string) (*Seat, bool) {
	for i := range r.Seats {
		if r.Seats[i].ID == id {
			return &r.Seats[i], true
		}
	}
	return nil, false
}

// RegisteredIDs returns every registered seat ID (active and inactive),
// sorted.
func (r *CompiledRoster) RegisteredIDs() []string {
	out := make([]string, 0, len(r.Seats))
	for _, s := range r.Seats {
		out = append(out, s.ID)
	}
	sort.Strings(out)
	return out
}

// DeclaredIDs returns the project-named slot IDs, sorted.
func (r *CompiledRoster) DeclaredIDs() []string {
	out := []string{}
	for _, s := range r.Seats {
		if s.Declared {
			out = append(out, s.ID)
		}
	}
	sort.Strings(out)
	return out
}

// ActiveIDs returns the active seat IDs in rank order.
func (r *CompiledRoster) ActiveIDs() []string {
	out := []string{}
	for _, s := range r.Seats {
		if s.Active {
			out = append(out, s.ID)
		}
	}
	return out
}

// IsGeneralist reports whether the seat carries a generalist role.
func (s Seat) IsGeneralist() bool {
	return s.Role == RoleRedundant || s.Role == RoleBackupSecondary
}
