package resolver

// Reviewer-roster compiler, part 3: classification of the difference between
// an APPLIED roster (the compiled artifact on disk — the state a live review
// reads) and a DESIRED roster (a fresh compile from the inputs on THIS
// machine). The diagnostics (doctor) use it to explain a managed-drift
// mismatch instead of leaving the operator to guess which layer moved.
//
// The classification trusts the provenance the artifact records: a seat key
// counts as user-layer-sourced only when its recorded contribution source
// names the user layer. A hand edit that rewrites a value AND its own
// `sources` tag is therefore indistinguishable from a user-layer value; that
// is the honesty ceiling of any provenance recorded inside the file it
// describes. Every difference doctor cannot attribute to the user layer stays
// a real drift signal — this file never suppresses a difference, it only
// sorts the differences into the two buckets and describes them.
//
// Every part of the artifact is compared, each on its own: the roster
// section's mode and fallback, every seat key, the tier list, the panel's
// per-leaf role assignment, and the derived counts. A seat difference never
// hides a tier or panel difference. A value the compiler DERIVES from the
// seats (tier leaves, panel.leaf_roles, the counts) is filed in the bucket
// of the seat differences that account for it, and only after the applied
// side is shown to agree with its own seats: a tier or an entry that
// disagrees with the artifact's own seats was edited or truncated, and no
// layer explains it.

import (
	"cmp"
	"fmt"
	"maps"
	"reflect"
	"slices"
	"sort"
	"strconv"
	"strings"
)

// RosterDiff sorts every difference between an applied and a desired roster.
type RosterDiff struct {
	// UserExplained lists the differences a USER-layer value accounts for:
	// the differing key is sourced from the user layer on at least one side
	// and from the repo layer on neither. `update` rewrites them with this
	// machine's user layer.
	UserExplained []string
	// Unexplained lists every other difference: a repo-layer or shipped-base
	// change, a flip of the mode or the fallback selection, a seat or tier
	// that no declaration accounts for, a hand edit.
	Unexplained []string
	// Metadata lists layer source/presence differences that change no seat,
	// tier, mode or fallback. They are a record of WHICH declaration files
	// were read, not of an effective roster change.
	Metadata []string
	// ModelUserExplained and ModelUnexplained are the model-binding subsets
	// of UserExplained and Unexplained (opencode.jsonc carries only model
	// bindings, so a caller explaining that file needs them apart).
	ModelUserExplained []string
	ModelUnexplained   []string
	// ModelUserExplainedSeats are the seat ids behind ModelUserExplained; a
	// caller explaining opencode.jsonc matches them against its
	// `agent.<id>.model` paths.
	ModelUserExplainedSeats []string
	// UserOnlySeats are the user-declared seats registered on exactly one
	// side: their whole agent block appears or disappears in opencode.jsonc,
	// not only their model key.
	UserOnlySeats []string
	// LegacySelectorSided reports that at least one model difference carries
	// a legacy-selector binding on exactly one side. A legacy selector
	// (.local/config/agent-model/<id>) is read in EVERY review_roster mode,
	// so no mode removes such a difference: the advice to switch a shared
	// repository to repo-only does not apply while this is true.
	LegacySelectorSided bool
}

// Empty reports that the applied and the desired roster agree.
func (d RosterDiff) Empty() bool {
	return len(d.UserExplained)+len(d.Unexplained)+len(d.Metadata) == 0
}

// OnlyMetadata reports that the two rosters differ in layer metadata alone:
// no seat, model, tier, mode or fallback differs.
func (d RosterDiff) OnlyMetadata() bool {
	return len(d.UserExplained)+len(d.Unexplained) == 0 && len(d.Metadata) > 0
}

// MetadataLayers names the declaration layers whose recorded source or
// presence differs, in report order ("user", then "repo"). It lets a label
// be chosen by the layer that actually moved: a user-layer difference is
// this machine's operator preference, a repo-layer difference is the
// artifact having been compiled under another repository state. Empty when
// no metadata differs. The names are read off the Metadata lines
// (layerMetadata writes exactly one `layers.<name>.` prefix per line).
func (d RosterDiff) MetadataLayers() []string {
	var layers []string
	for _, name := range []string{"user", "repo"} {
		if slices.ContainsFunc(d.Metadata, func(line string) bool {
			return strings.HasPrefix(line, "layers."+name+".")
		}) {
			layers = append(layers, name)
		}
	}
	return layers
}

// userSourced reports whether a contribution source names the user layer
// ("user", "user:reset", "user:count").
func userSourced(src string) bool {
	return src == SourceUser || strings.HasPrefix(src, SourceUser+":")
}

// repoSourced reports whether a contribution source names the repo layer
// ("repo", "repo:reset", "repo:count").
func repoSourced(src string) bool {
	return src == SourceRepo || strings.HasPrefix(src, SourceRepo+":")
}

// legacySelectorSourced reports whether a contribution source names a repo
// legacy model selector.
func legacySelectorSourced(src string) bool {
	return src == SourceLegacySelector || strings.HasPrefix(src, SourceLegacySelector+":")
}

// classifySources is the bucket rule for one differing key: a repo-layer
// value on either side is real drift; else a user-layer value on either side
// is user-explained; else (shipped, default, unresolved, a legacy selector)
// real drift.
func classifySources(haveSrc, needSrc string) string {
	switch {
	case repoSourced(haveSrc) || repoSourced(needSrc):
		return classUnexplained
	case userSourced(haveSrc) || userSourced(needSrc):
		return classUser
	default:
		return classUnexplained
	}
}

// seatKeys are the per-seat keys compared one by one, in report order.
// `tier` is compared only when `active` agrees: an active flip moves the seat
// between tiers, and the active line already says so.
var seatKeys = []string{KeyActive, KeyRole, KeyLens, KeyOrder, KeyAlias, KeyModel}

// The classes a difference line can be filed under. A class is also carried
// per seat, so a value derived from the seats can inherit it.
const (
	classNone        = ""
	classUser        = "user"
	classUnexplained = "unexplained"
)

// seatClasses records, per seat, the worst class of the lines filed for it.
// A value the compiler derives from the seats (tier leaves, panel.leaf_roles)
// is filed under the worst class of the seats that account for it.
type seatClasses map[string]string

// worse folds one more class into a seat's record: unexplained beats user,
// because one unexplained line is enough to keep the seat's derived values
// out of the operator-preference bucket.
func (c seatClasses) worse(id, class string) {
	if class == classNone {
		return
	}
	if c[id] != classUnexplained {
		c[id] = class
	}
}

// worst is the class of a derived value: unexplained when any accounting
// seat carries an unexplained line, user when all carry user lines only.
func (c seatClasses) worst(ids ...string) string {
	out := classNone
	for _, id := range ids {
		if c[id] == classUnexplained {
			return classUnexplained
		}
		if c[id] == classUser {
			out = classUser
		}
	}
	return out
}

// DiffRosters classifies every difference between the applied artifact and a
// fresh compile. Both are compared as artifacts, so a value the compiler
// emits (or stops emitting) is a difference exactly when the bytes differ.
func DiffRosters(applied *RosterArtifact, desired *CompiledRoster) RosterDiff {
	var d RosterDiff
	if applied == nil || desired == nil {
		d.Unexplained = append(d.Unexplained, "the applied or the desired roster is missing")
		return d
	}
	want, err := desired.buildArtifact()
	if err != nil {
		d.Unexplained = append(d.Unexplained, fmt.Sprintf("the desired roster is not compiled (%v)", err))
		return d
	}
	have := &applied.Roster
	need := &want.Roster

	if have.Mode != need.Mode {
		d.Unexplained = append(d.Unexplained, fmt.Sprintf("mode: applied %q, now %q", have.Mode, need.Mode))
	}
	if have.SessionModelFallback != need.SessionModelFallback {
		d.Unexplained = append(d.Unexplained, fmt.Sprintf("session-model fallback: applied %s, now %s", fallbackState(have.SessionModelFallback), fallbackState(need.SessionModelFallback)))
	}

	// Seats present on both sides: compare key by key.
	haveSeats, needSeats := map[string]RosterSeat{}, map[string]RosterSeat{}
	for _, s := range have.Seats {
		haveSeats[s.ID] = s
	}
	for _, s := range need.Seats {
		needSeats[s.ID] = s
	}
	classes := seatClasses{}
	for _, id := range sortedSeatIDs(haveSeats, needSeats) {
		hs, inHave := haveSeats[id]
		ns, inNeed := needSeats[id]
		switch {
		case inHave && !inNeed:
			d.fileOneSided(hs, fmt.Sprintf("%s: registered on the applied side, absent now", id), classes)
		case !inHave && inNeed:
			d.fileOneSided(ns, fmt.Sprintf("%s: registered now, absent from the applied roster", id), classes)
		default:
			classes.worse(id, d.diffSeat(hs, ns))
		}
	}

	// Tiers, the panel's per-leaf roles and the derived counts follow the
	// seats, but are compared whether or not any seat differs.
	d.diffTiers(applied, want, haveSeats, needSeats, classes)
	d.diffLeafRoles(applied, want, haveSeats, needSeats, classes)
	d.diffDerivedCounts(have)
	if names := shippedBaseDifference(applied, want); len(names) > 0 {
		d.Unexplained = append(d.Unexplained, "shipped-base field(s) differ: "+strings.Join(names, ", "))
	}

	d.Metadata = layerMetadata(have.Layers, need.Layers)
	return d
}

// file appends one difference line to its bucket. Anything not proven
// user-explained lands in Unexplained: a difference is never dropped.
func (d *RosterDiff) file(class, line string) {
	if class == classUser {
		d.UserExplained = append(d.UserExplained, line)
		return
	}
	d.Unexplained = append(d.Unexplained, line)
}

// fileModel files a model-binding line and keeps the model subsets in step
// with their parent buckets.
func (d *RosterDiff) fileModel(class, line, id string) {
	d.file(class, line)
	if class == classUser {
		d.ModelUserExplained = append(d.ModelUserExplained, line)
		d.ModelUserExplainedSeats = append(d.ModelUserExplainedSeats, id)
		return
	}
	d.ModelUnexplained = append(d.ModelUnexplained, line)
}

// fileOneSided files the registration line of a seat that exists on exactly
// one side. A declared seat exists only while a declaration lists it, so it
// is attributed to its declaring layer; a shipped seat on one side alone
// means the shipped base moved. An applied artifact that predates
// `declared_by` records THAT a seat is declared but not by which layer: it
// is labelled as declared and stays unexplained — never read as a shipped
// seat, and never as a user preference.
//
// The declaring layer accounts for the seat's EXISTENCE, not for every value
// on it: a user-declared seat whose keys the repo layer overrode carries
// repo-layer values (sources.<key> names the repo layer), and a difference
// that removes or adds those values is not an operator preference on this
// machine. Such a seat stays unexplained and its line names the repo-sourced
// keys; only a user-declared seat with no repo-sourced key is user-explained
// (and joins UserOnlySeats).
func (d *RosterDiff) fileOneSided(s RosterSeat, line string, classes seatClasses) {
	class := classUnexplained
	switch {
	case s.DeclaredBy == SourceUser:
		if repo := repoSourcedKeys(s); len(repo) > 0 {
			line += fmt.Sprintf(" (declared by the user layer; %s from the repo layer)", strings.Join(repo, ", "))
			break
		}
		line += " (declared by the user layer)"
		class = classUser
		d.UserOnlySeats = append(d.UserOnlySeats, s.ID)
	case s.DeclaredBy == SourceRepo:
		line += " (declared by the repo layer)"
	case s.Declared:
		line += " (a declared seat; the declaring layer is not recorded — the artifact predates declared_by)"
	default:
		line += " (a shipped seat: the shipped base differs)"
	}
	d.file(class, line)
	classes.worse(s.ID, class)
}

// repoSourcedKeys lists, in seatKeys order, the keys of a seat whose recorded
// contribution source names the repo layer ("repo", "repo:reset",
// "repo:count").
func repoSourcedKeys(s RosterSeat) []string {
	var keys []string
	for _, key := range seatKeys {
		if repoSourced(s.Sources[key]) {
			keys = append(keys, key)
		}
	}
	return keys
}

// diffSeat compares one seat present on both sides, files each differing key
// into its bucket, and returns the worst class it filed.
func (d *RosterDiff) diffSeat(hs, ns RosterSeat) string {
	class := classNone
	if hs.DeclaredBy != ns.DeclaredBy {
		if hs.Declared && hs.DeclaredBy == "" {
			// An applied artifact that predates declared_by records THAT the
			// seat is declared but not by which layer: the bytes still differ
			// from what this compiler writes, and nothing may be attributed.
			d.file(classUnexplained, fmt.Sprintf("%s: the applied artifact records no declaring layer (it predates declared_by); the compiled roster declares it by %q", hs.ID, ns.DeclaredBy))
		} else {
			// The declaring layer moved (the user layer dropped the slot and
			// the repo layer took it over, or the reverse): a repo-layer edit.
			d.file(classUnexplained, fmt.Sprintf("%s: declared by %q on the applied side, by %q now", hs.ID, hs.DeclaredBy, ns.DeclaredBy))
		}
		class = classUnexplained
	}
	keys := seatKeys
	if hs.Active == ns.Active {
		keys = append(append([]string{}, seatKeys...), "tier")
	}
	for _, key := range keys {
		hv, hvSrc := seatKeyValue(hs, key)
		nv, nvSrc := seatKeyValue(ns, key)
		if hv == nv && hvSrc == nvSrc {
			continue
		}
		line := fmt.Sprintf("%s.%s: applied %s, now %s", hs.ID, key, taggedOrUnset(hv, hvSrc), taggedOrUnset(nv, nvSrc))
		c := classifySources(hvSrc, nvSrc)
		if key == KeyModel {
			if legacySelectorSourced(hvSrc) != legacySelectorSourced(nvSrc) {
				// A legacy selector is read in every mode: no review_roster
				// mode explains (or removes) this difference.
				line += " (exactly one side is bound through a legacy selector, which is read in every mode)"
				d.LegacySelectorSided = true
			}
			d.fileModel(c, line, hs.ID)
		} else {
			d.file(c, line)
		}
		if c == classUnexplained {
			class = classUnexplained
		} else if class == classNone {
			class = c
		}
	}
	return class
}

// seatKeyValue renders one comparable value of a seat and the contribution
// source the artifact records for it.
func seatKeyValue(s RosterSeat, key string) (value, source string) {
	src := s.Sources[key]
	switch key {
	case KeyActive:
		return strconv.FormatBool(s.Active), src
	case KeyRole:
		return s.Role, src
	case KeyLens:
		return s.Lens, src
	case KeyOrder:
		return strconv.Itoa(s.Order), src
	case KeyAlias:
		return s.Alias, src
	case KeyModel:
		switch s.Model.Binding {
		case ModelLiteral:
			return "literal " + s.Model.Value, src
		case ModelSelector:
			return "selector " + s.Model.Path, src
		case ModelUnresolved:
			return "unresolved", src
		}
		return "binding " + s.Model.Binding, src
	case "tier":
		return s.Tier, s.Sources[KeyActive]
	}
	return "", src
}

func taggedOrUnset(value, source string) string {
	if source == "" {
		return value + " [unset]"
	}
	return value + " [" + source + "]"
}

func fallbackState(on bool) string {
	if on {
		return "selected"
	}
	return "not selected"
}

// diffTiers compares the tier lists independently of the seat comparison.
// The compiler emits each base tier once, in base order, omitting a tier
// that has no active leaf; its non-leaf properties come from the shipped
// base alone. So a property difference, a duplicate name or a changed order
// on the applied side is an edit, and a leaf difference is classified by
// diffTierLeaves.
func (d *RosterDiff) diffTiers(have, want *RosterArtifact, haveSeats, needSeats map[string]RosterSeat, classes seatClasses) {
	listed := map[string]int{}
	var dupes []string
	for _, t := range have.Tiers {
		listed[t.Name]++
		if listed[t.Name] == 2 {
			dupes = append(dupes, t.Name)
		}
	}
	sortStrings(dupes)
	for _, name := range dupes {
		d.file(classUnexplained, fmt.Sprintf("tiers.%s: listed %d times on the applied side — the artifact was edited or truncated", name, listed[name]))
	}
	if ho, wo := tierOrder(have.Tiers, want.Tiers), tierOrder(want.Tiers, have.Tiers); !slices.Equal(ho, wo) {
		d.file(classUnexplained, fmt.Sprintf("tiers: applied order %s, now %s — the artifact was edited or truncated", strings.Join(ho, " "), strings.Join(wo, " ")))
	}
	for _, name := range orderedTierNames(have.Tiers, want.Tiers) {
		ht, inHave := tierByName(have.Tiers, name)
		wt, inWant := tierByName(want.Tiers, name)
		if inHave && inWant {
			if ht.Description != wt.Description {
				d.file(classUnexplained, fmt.Sprintf("tiers.%s.description: applied %q, now %q", name, ht.Description, wt.Description))
			}
			if ht.WithinTierAggregation != wt.WithinTierAggregation {
				d.file(classUnexplained, fmt.Sprintf("tiers.%s.within_tier_aggregation: applied %q, now %q", name, ht.WithinTierAggregation, wt.WithinTierAggregation))
			}
			if ht.Disabled != wt.Disabled {
				d.file(classUnexplained, fmt.Sprintf("tiers.%s.disabled: applied %t, now %t", name, ht.Disabled, wt.Disabled))
			}
			if slices.Equal(ht.Leaves, wt.Leaves) {
				continue
			}
		}
		d.diffTierLeaves(name, ht, inHave, wt, inWant, haveSeats, needSeats, classes)
	}
}

// diffTierLeaves files the leaf difference of one tier. The applied tier is
// first checked against the applied roster's OWN seats — the compiler derives
// a tier's leaves from the seats marked active in it, in rank order — so a
// tier that disagrees with them was edited or truncated and no layer explains
// it. A consistent applied tier is DERIVED from the compared seat
// differences exactly when the seats whose presence, active mark, tier or
// rank differ are the seats the two leaf lists disagree on; it then inherits
// their class.
func (d *RosterDiff) diffTierLeaves(name string, ht RosterTier, inHave bool, wt RosterTier, inWant bool, haveSeats, needSeats map[string]RosterSeat, classes seatClasses) {
	var applied, compiled []string
	if inHave {
		applied = ht.Leaves
	}
	if inWant {
		compiled = wt.Leaves
	}
	head := fmt.Sprintf("tiers.%s.leaves: applied %s, now %s", name, sideLeaves(applied), sideLeaves(compiled))
	haveSelf := activeSeatsInTier(haveSeats, name)
	if !slices.Equal(applied, haveSelf) {
		d.file(classUnexplained, fmt.Sprintf("%s — the applied tier disagrees with the applied roster's own seats (%s); the artifact was edited or truncated",
			head, ownSeats(haveSelf)))
		return
	}
	if !slices.Equal(compiled, activeSeatsInTier(needSeats, name)) {
		d.file(classUnexplained, head+" — the compiled tier disagrees with the compiled roster's own seats")
		return
	}
	var sources []string
	for _, id := range sortedIDs(slices.Concat(applied, compiled)) {
		hs, inH := haveSeats[id]
		ns, inN := needSeats[id]
		if !inH || !inN || hs.Active != ns.Active || hs.Tier != ns.Tier || hs.Order != ns.Order {
			sources = append(sources, id)
		}
	}
	if len(sources) == 0 {
		d.file(classUnexplained, head+" — no seat difference derives it")
		return
	}
	d.file(classes.worst(sources...), fmt.Sprintf("%s (derived from the seat differences: %s)", head, strings.Join(sources, " ")))
}

// sideLeaves renders one side's leaf list; a tier the compiler omits (no
// active leaf) says so instead of printing an empty list.
func sideLeaves(leaves []string) string {
	if len(leaves) == 0 {
		return "(tier omitted: no active seat)"
	}
	return strings.Join(leaves, " ")
}

func ownSeats(ids []string) string {
	if len(ids) == 0 {
		return "no active seat is assigned to it"
	}
	return strings.Join(ids, " ")
}

// activeSeatsInTier lists, in rank order, the seats a roster marks active in
// the named tier — what the compiler would emit as that tier's leaves.
func activeSeatsInTier(seats map[string]RosterSeat, name string) []string {
	var in []RosterSeat
	for _, s := range seats {
		if s.Active && s.Tier == name {
			in = append(in, s)
		}
	}
	slices.SortFunc(in, func(a, b RosterSeat) int {
		if c := cmp.Compare(a.Order, b.Order); c != 0 {
			return c
		}
		return strings.Compare(a.ID, b.ID)
	})
	out := make([]string, 0, len(in))
	for _, s := range in {
		out = append(out, s.ID)
	}
	return out
}

// orderedTierNames is the union of both tier lists, compiled order first,
// then the tiers only the applied side carries.
func orderedTierNames(have, want []RosterTier) []string {
	return sortedUniqueNames(slices.Concat(want, have))
}

// tierOrder is the order of the tiers of `list` that `other` also carries
// (each name once, at its first occurrence).
func tierOrder(list, other []RosterTier) []string {
	inOther := map[string]bool{}
	for _, t := range other {
		inOther[t.Name] = true
	}
	var common []RosterTier
	for _, t := range list {
		if inOther[t.Name] {
			common = append(common, t)
		}
	}
	var out []string
	seen := map[string]bool{}
	for _, t := range common {
		if !seen[t.Name] {
			seen[t.Name] = true
			out = append(out, t.Name)
		}
	}
	return out
}

func sortedUniqueNames(tiers []RosterTier) []string {
	seen := map[string]bool{}
	var out []string
	for _, t := range tiers {
		if !seen[t.Name] {
			seen[t.Name] = true
			out = append(out, t.Name)
		}
	}
	return out
}

func tierByName(tiers []RosterTier, name string) (RosterTier, bool) {
	for _, t := range tiers {
		if t.Name == name {
			return t, true
		}
	}
	return RosterTier{}, false
}

// diffLeafRoles compares panel.leaf_roles — the per-leaf role/lens assignment
// the review consumers read to split the roster into generalists and
// specialists. The compiler emits one entry for EVERY registered seat with
// its resolved role and lens, so the applied side is first checked against
// its own seats: an entry that disagrees with its seat, names an unregistered
// seat, or is missing for a registered one was edited or truncated. An
// entry consistent with its seat is DERIVED from the seat differences when
// the seat's role, lens or registration differs; it then inherits the class
// of that seat's lines.
func (d *RosterDiff) diffLeafRoles(have, want *RosterArtifact, haveSeats, needSeats map[string]RosterSeat, classes seatClasses) {
	for _, id := range sortedIDs(slices.Concat(slices.Sorted(maps.Keys(have.Panel.LeafRoles)), slices.Sorted(maps.Keys(want.Panel.LeafRoles)))) {
		hl, inHave := have.Panel.LeafRoles[id]
		wl, inWant := want.Panel.LeafRoles[id]
		if inHave && inWant && hl == wl {
			continue
		}
		head := fmt.Sprintf("panel.leaf_roles[%s]: applied %s, now %s", id, sideLeafRole(hl, inHave), sideLeafRole(wl, inWant))
		hs, inHaveSeat := haveSeats[id]
		if inHaveSeat != inHave || (inHave && hl != (LeafRole{Role: hs.Role, Lens: hs.Lens})) {
			d.file(classUnexplained, fmt.Sprintf("%s — the applied entry disagrees with the applied seat, which records %s; the artifact was edited or truncated",
				head, ownLeafRole(hs, inHaveSeat)))
			continue
		}
		ns, inNeedSeat := needSeats[id]
		if inHaveSeat != inNeedSeat || hs.Role != ns.Role || hs.Lens != ns.Lens {
			d.file(classes.worst(id), fmt.Sprintf("%s (derived from the seat differences: %s)", head, id))
			continue
		}
		d.file(classUnexplained, head+" — the seats agree on role and lens, so no seat difference derives it")
	}
}

func sideLeafRole(l LeafRole, present bool) string {
	if !present {
		return "(no entry)"
	}
	return fmt.Sprintf("{role %s, lens %s}", l.Role, l.Lens)
}

func ownLeafRole(s RosterSeat, registered bool) string {
	if !registered {
		return "no such seat"
	}
	return fmt.Sprintf("role %s, lens %s", s.Role, s.Lens)
}

// diffDerivedCounts checks the counts the compiler derives from the seats
// against the applied roster's own seats. A count that disagrees was edited
// or truncated. A count that agrees on the applied side differs from the
// compiled one only because seats differ, and those differences are already
// reported; it adds no line of its own.
func (d *RosterDiff) diffDerivedCounts(have *RosterSection) {
	if active := countActive(have.Seats); have.ActiveCount != active {
		d.file(classUnexplained, fmt.Sprintf("roster.active_count: the applied roster records %d but %d of its seats are active — the artifact was edited or truncated", have.ActiveCount, active))
	}
	if generalists := countGeneralists(have.Seats); have.GeneralistCount != generalists {
		d.file(classUnexplained, fmt.Sprintf("roster.generalist_count: the applied roster records %d but %d of its active seats carry a generalist role — the artifact was edited or truncated", have.GeneralistCount, generalists))
	}
}

func countActive(seats []RosterSeat) int {
	n := 0
	for _, s := range seats {
		if s.Active {
			n++
		}
	}
	return n
}

func countGeneralists(seats []RosterSeat) int {
	n := 0
	for _, s := range seats {
		if s.Active && s.seat().IsGeneralist() {
			n++
		}
	}
	return n
}

// shippedBaseDifference names the artifact fields that derive from the
// shipped base rather than from the seats, when they differ. The top-level
// schema_version is compared like every other base field: the loader refuses
// a document at an unsupported version, so a difference there is never
// metadata.
func shippedBaseDifference(have, need *RosterArtifact) []string {
	var names []string
	if have.SchemaVersion != need.SchemaVersion {
		names = append(names, "schema_version")
	}
	if have.FailFast != need.FailFast {
		names = append(names, "fail_fast")
	}
	if have.EscalationPolicy != need.EscalationPolicy {
		names = append(names, "escalation_policy")
	}
	if have.FindingsCombination != need.FindingsCombination {
		names = append(names, "findings_combination")
	}
	if !reflect.DeepEqual(have.Panel.Roles, need.Panel.Roles) || !reflect.DeepEqual(have.Panel.Lenses, need.Panel.Lenses) {
		names = append(names, "panel.roles/lenses")
	}
	if !reflect.DeepEqual(have.LightweightReview, need.LightweightReview) {
		names = append(names, "lightweight_review")
	}
	return names
}

// layerMetadata describes a difference in which declaration files each side
// read. A source or presence difference is metadata: it changes no value by
// itself (a value a layer contributes is already reported as a seat
// difference).
func layerMetadata(have, need RosterLayers) []string {
	var out []string
	for _, l := range []struct {
		name       string
		have, need RosterLayer
	}{{"user", have.User, need.User}, {"repo", have.Repo, need.Repo}} {
		if l.have.Source != l.need.Source {
			out = append(out, fmt.Sprintf("layers.%s.source: applied %q, now %q", l.name, l.have.Source, l.need.Source))
		}
		if l.have.Present != l.need.Present {
			out = append(out, fmt.Sprintf("layers.%s.present: applied %t, now %t", l.name, l.have.Present, l.need.Present))
		}
	}
	return out
}

// sortedSeatIDs is the union of both seat maps in a stable order.
func sortedSeatIDs(a, b map[string]RosterSeat) []string {
	var ids []string
	for _, m := range []map[string]RosterSeat{a, b} {
		for id := range m {
			ids = append(ids, id)
		}
	}
	return sortedIDs(ids)
}

// sortedIDs is the sorted set of ids.
func sortedIDs(ids []string) []string {
	sortStrings(ids)
	return slices.Compact(ids)
}

func sortStrings(s []string) {
	sort.Strings(s)
}
