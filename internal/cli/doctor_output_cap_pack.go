package cli

import (
	"bytes"
	"encoding/json"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strings"

	"github.com/vhqtvn/vh-agent-harness/internal/overlay"
)

// output-cap-pack is doctor check #29: DETECT-AND-SUGGEST for the overlay pack
// that carries the model-keyed output-token cap.
//
// WHY. The cap policy moved out of the domain-free core plugin into an overlay
// pack; the core file every install already has is now an inert shim. A fresh
// full-recipe install selects the pack, but EXISTING installs and
// `install --minimal` receive only the shim — so, with no pack plugin rendered,
// a model the pack's rule table would match falls back to the runtime's own
// output allowance until someone selects the pack by hand. This check is the
// only surface that tells an operator so. It is the SAFETY LAYER INFORMing: it
// detects and suggests; it never enables anything.
//
// DETECT mirrors the pack plugin. The plugin tests its rule patterns (first
// match wins, case-insensitive substring) against "<providerID>/<modelID>". The
// check collects the same identifiers from the OpenCode config, read-only:
// keys under `provider`; the model keys under `provider.<id>.models` and their
// `id` fields; and a literal top-level `model` / `small_model` of the form
// "provider/model". Two limits follow from that and are not hidden: a
// provider declared WITHOUT a models map takes its model ids from the
// runtime's registry and is detected only when its own id matches a rule; and
// a reference is never resolved — a `{file:…}` / `{env:…}` value is not a
// model id, and a per-agent `agent.<name>.model` binding is not a candidate.
// The config files are the ones checkSubagentDepth reads — the project
// opencode.json / opencode.jsonc, the user config dir's
// opencode/opencode.json{,c}, and the home-root .opencode.json — each through
// readLivePath, so a non-regular entry is never opened. An absent, non-regular,
// unreadable or unparseable file simply contributes nothing: it is skipped,
// never a failure.
//
// TIERING — ADVISORY ONLY, NEVER FAIL:
//   - nothing matching is configured anywhere, or no config is readable
//     -> SKIP, without naming the pack (nothing is suggested);
//   - the pack is SELECTED (membership in the render pack-set the `update`
//     footer computes, overlays: plus feature-activated packs) -> SKIP: the
//     pack is in effect, whether or not its plugin is rendered yet;
//   - the pack is deselected but SOMETHING sits at its plugin path -> INFO,
//     never the add-the-pack WARN: the entry may well be the plugin. A
//     readable regular file whose bytes equal the embedded pack unit is
//     reported as matching the shipped plugin; anything else (different
//     bytes, a file that could not be read, a symbolic link, any other
//     entry) is reported as UNVERIFIED — whether opencode loads it, and
//     whether the cap applies, is neither checked nor claimed;
//   - the project opted out through the pack's opt-out file -> SKIP, naming
//     the file: the hint's own remedy names that file as the alternative, so
//     it must silence the hint;
//   - otherwise (a match, the pack deselected, nothing at its plugin path)
//     -> WARN with the remedy: select the pack in the profile, update,
//     restart. An opt-out entry the check could not assess (below) does NOT
//     silence the WARN; the WARN line carries a note saying what it saw.
//
// THE OPT-OUT FILE — what is and is not claimed. The check never follows a
// symbolic link and never opens a non-regular entry (readLivePath). For a
// readable regular file it sees the bytes the pack plugin's own read
// (fs.readFileSync) sees and applies the plugin's rules to them: absent = on;
// a JSON object with a boolean `enabled` (true = on, false = off); anything
// else = off, as the plugin treats a malformed file. Beyond those bytes the
// check does NOT read the file as the plugin does — the plugin's read follows
// a symbolic link and reads its target, and treats ENOENT (a dangling link)
// as "absent" (on) but every other failure as off. A symbolic link, another
// non-regular entry or an entry that could not be inspected is therefore
// UNASSESSED here: the line says so and never claims the plugin "treats it
// as off". A regular file the check could not read, and a directory, count
// as off because the plugin treats a failed read as off.
// SECRET SAFETY. The OpenCode config holds credentials under
// provider.<id>.options. This check reads it read-only and prints ONLY
// provider ids and model ids — each through outputCapPrintableID, so a
// config-derived string can never carry a line break (doctor's --json capture
// treats "    <name> <TIER> …" as a result line) or any other character
// outside an identifier's alphabet. It never prints anything from `options`,
// never raw config text, never a file's contents, and never a user-level
// config path: a match is attributed to "project config" or "user config".
const outputCapPackCheckName = "output-cap-pack"

// outputCapPackHint is one row of the check's data table: a shipped overlay
// pack that carries a model-keyed output-token policy, and the facts doctor
// needs to tell "configured but not in effect" apart from every other state.
type outputCapPackHint struct {
	// pack is the overlay pack name as it appears under `overlays:`.
	pack string
	// patterns are the lower-cased substrings the pack plugin's rule table
	// tests (in order; first match wins) against "<providerID>/<modelID>".
	// They MIRROR that table; TestCheckOutputCapPackHint_PatternsMirrorPackPlugin
	// pins the two together.
	patterns []string
	// pluginLive is the plugin's repo-relative live path. It renders only
	// while the pack is selected; a rendered copy is left in place after a
	// deselect.
	pluginLive string
	// optOutLive is the pack's per-project opt-out file (never rendered,
	// seeded or written by the harness).
	optOutLive string
}

// outputCapPackHints is the check's table. It holds exactly ONE row, and
// TestCheckOutputCapPackHint_TableHoldsOneRow pins that: the check returns
// the FIRST row that decides (see checkOutputCapPackHint), so a second pack
// is not merely another data row — a row deciding SKIP (its pack selected,
// or opted out) would silence a WARN a later row deserves. A second row
// therefore comes with an aggregation rule first (evaluate every row, WARN
// over INFO over SKIP) and its own tests. The binary already embeds these
// packs, so naming one here is not a domain leak; the two core templates
// that point at this check name the CHECK and nothing vendor-branded
// (TestCheckOutputCapPackHint_CoreTemplatesStayVendorFree pins those two
// files).
var outputCapPackHints = []outputCapPackHint{{
	pack:       "zai-max-output-tokens",
	patterns:   []string{"zai-coding-plan", "glm"},
	pluginLive: ".opencode/plugins/maxoutputtokens-zai.js",
	optOutLive: ".opencode/repo-configs/maxoutputtokens-zai.json",
}}

// Level labels for a match. Deliberately not a path: a user-level config
// lives under the operator's home directory.
const (
	outputCapLevelProject = "project config"
	outputCapLevelUser    = "user config"
)

// checkOutputCapPackHint returns the first table row that decides. See
// outputCapPackHints for why the table holds one row.
func checkOutputCapPackHint(target string) checkResult {
	for _, h := range outputCapPackHints {
		if r, decided := h.evaluate(target); decided {
			return r
		}
	}
	return checkResult{name: outputCapPackCheckName, tier: tierSkip,
		detail: "no provider/model matching a shipped output-cap pack is configured in any opencode config (project or user)"}
}

// evaluate decides the check for one table row. decided is false when nothing
// matching this row is configured, so a caller moves on to the next row.
func (h outputCapPackHint) evaluate(target string) (checkResult, bool) {
	res := func(tier, detail string) (checkResult, bool) {
		return checkResult{name: outputCapPackCheckName, tier: tier, detail: detail}, true
	}

	// 1. In effect? Selection alone decides, and it opens no OpenCode config
	//    at all. A selected pack is NOT a claim that its plugin runs on a
	//    given request; the SKIP only says there is nothing to suggest.
	if loadPackSelection(target).isSelected(target, h.pack) {
		plugin := h.pluginAt(target)
		switch {
		case plugin.presence == outputCapPluginAbsent:
			return res(tierSkip, fmt.Sprintf(
				"pack %s is selected; its plugin renders on the next `vh-agent-harness update` (restart opencode after it) — nothing to suggest", h.pack))
		case plugin.regular:
			return res(tierSkip, fmt.Sprintf(
				"pack %s is selected and its plugin is installed at %s — nothing to suggest", h.pack, h.pluginLive))
		default:
			return res(tierSkip, fmt.Sprintf(
				"pack %s is selected; its plugin path %s holds %s — nothing to suggest here, update's own preflight reports that path",
				h.pack, h.pluginLive, plugin.kind))
		}
	}

	// 2. Configured? No match anywhere means this row has nothing to say.
	matches := h.configMatches(target)
	if len(matches) == 0 {
		return checkResult{}, false
	}
	where := describeOutputCapMatches(matches)
	plugin := h.pluginAt(target)
	optOut := h.readOptOut(target)
	// An opt-out that is neither absent nor on is worth a clause, whatever
	// the tier: it names the file and the state the check saw.
	optOutClause := ""
	if optOut.state != outputCapOptOutAbsent && optOut.state != outputCapOptOutOn {
		optOutClause = fmt.Sprintf("; %s", optOut.why(h.optOutLive))
	}

	// 3. Something sits at the plugin path of a deselected pack. Never tell
	//    the user to add the pack: the entry may well be the plugin. Say only
	//    what was established. A readable regular file whose bytes equal the
	//    embedded unit matches the shipped plugin. Anything else is
	//    UNVERIFIED — an edited or hollowed copy, a file that could not be
	//    read, a symbolic link — and whether opencode loads it, or the cap
	//    applies, is neither checked nor claimed.
	if plugin.presence != outputCapPluginAbsent {
		if plugin.presence == outputCapPluginShipped {
			line := fmt.Sprintf("pack %s is deselected and its plugin path %s holds a copy that matches the shipped plugin",
				h.pack, h.pluginLive) + optOutClause +
				" — nothing to add; select the pack only to keep it refreshed by `vh-agent-harness update`"
			if !optOut.off() {
				line += fmt.Sprintf(", or turn the cap off with the pack's opt-out file (%s)", h.optOutLive)
			}
			return res(tierInfo, line)
		}
		return res(tierInfo, fmt.Sprintf(
			"pack %s is deselected and its plugin path %s holds %s — an unverified entry: whether opencode loads it, and whether the cap applies, was not checked, so nothing is suggested here. The shipped plugin is rendered at that path only while the pack is selected",
			h.pack, h.pluginLive, plugin.detail)+optOutClause+
			fmt.Sprintf("; the pack's opt-out file (%s) turns the cap off", h.optOutLive))
	}

	// 4. Opted out, as far as this check can tell: the project has said it
	//    does not want the cap.
	if optOut.off() {
		return res(tierSkip, fmt.Sprintf(
			"a provider/model matching the %s pack is configured (%s) but %s — nothing to suggest",
			h.pack, where, optOut.why(h.optOutLive)))
	}

	// 5. WARN: configured, deselected, nothing at the plugin path, not opted
	//    out. An opt-out entry the check could not assess does not silence
	//    the hint: the line keeps the hint and adds a note saying what it saw.
	const consequence = "those models keep the runtime's default output allowance " +
		"(the declared model limit bounded by 32,000 tokens, or by OPENCODE_EXPERIMENTAL_OUTPUT_TOKEN_MAX when it is a positive integer) " +
		"unless a preserved copy of the former core policy still applies"
	remedy := fmt.Sprintf(
		"Remedy: add `overlays: [%s]` to %s, run `vh-agent-harness update`, then restart opencode. "+
			"Not wanted? Opt out instead with the pack's opt-out file (%s with {\"enabled\": false}; see `vh-agent-harness overlay docs %s`).",
		h.pack, harnessProfileName, h.optOutLive, h.pack)
	warn := fmt.Sprintf(
		"a provider/model matching the %s pack is configured (%s) but the pack is not selected and its plugin is not installed here — %s. %s",
		h.pack, where, consequence, remedy)
	if optOut.unassessed() {
		warn += fmt.Sprintf(" Note: %s; the hint therefore stays — a regular file with {\"enabled\": false} at that path silences it.",
			optOut.why(h.optOutLive))
	}
	return res(tierWarn, warn)
}

// --- what sits at the plugin's live path -----------------------------------------

// outputCapPluginPresence is what the check established about the entry at
// the pack plugin's live path.
type outputCapPluginPresence int

const (
	// outputCapPluginAbsent: nothing is at the path.
	outputCapPluginAbsent outputCapPluginPresence = iota
	// outputCapPluginShipped: a readable regular file whose bytes equal the
	// embedded pack unit.
	outputCapPluginShipped
	// outputCapPluginUnverified: anything else. The check did not establish
	// that the entry is, or is not, a working copy of the plugin.
	outputCapPluginUnverified
)

// outputCapPluginState is the classified entry at the plugin's live path.
type outputCapPluginState struct {
	presence outputCapPluginPresence
	// regular reports a regular file, read or not.
	regular bool
	// kind names the entry as every surface does ("a directory", "a symbolic
	// link", "an entry that could not be inspected", ...).
	kind string
	// detail says, for an unverified entry, what sits at the path.
	detail string
}

// pluginAt classifies the entry at the pack plugin's live path. Nothing that
// is not a regular file is ever opened, and a symbolic link is never followed.
func (h outputCapPackHint) pluginAt(target string) outputCapPluginState {
	return classifyOutputCapPlugin(readLiveEntry(target, h.pluginLive), h.shippedPlugin())
}

// shippedPlugin returns the bytes `vh-agent-harness update` renders at
// pluginLive while the pack is selected — the embedded pack unit — or nil
// when the embedded pack cannot be read.
func (h outputCapPackHint) shippedPlugin() []byte {
	pack, err := overlay.OpenPack(h.pack)
	if err != nil {
		return nil
	}
	raw, err := fs.ReadFile(pack.FS, strings.TrimPrefix(h.pluginLive, ".opencode/"))
	if err != nil {
		return nil
	}
	return raw
}

// classifyOutputCapPlugin is pluginAt on an inspected entry. Only a readable
// regular file whose bytes equal the embedded unit is "shipped"; every other
// non-absent entry is UNVERIFIED and named, because its bytes, its
// loadability and its effect were not established.
func classifyOutputCapPlugin(e liveEntry, shipped []byte) outputCapPluginState {
	st := outputCapPluginState{kind: e.kind()}
	regular := e.state == liveEntryRegular ||
		(e.state == liveEntryUnreadable && e.info != nil && e.info.Mode().IsRegular())
	switch {
	case e.state == liveEntryAbsent:
		st.presence = outputCapPluginAbsent
	case e.state == liveEntryRegular && shipped == nil:
		st.presence, st.regular = outputCapPluginUnverified, true
		st.detail = "a regular file that was not compared with the shipped plugin"
	case e.state == liveEntryRegular && bytes.Equal(e.bytes, shipped):
		st.presence, st.regular = outputCapPluginShipped, true
	case e.state == liveEntryRegular:
		st.presence, st.regular = outputCapPluginUnverified, true
		st.detail = "a regular file whose content differs from the shipped plugin"
	case regular:
		st.presence, st.regular = outputCapPluginUnverified, true
		st.detail = "a regular file that could not be read"
	case e.info != nil && e.info.Mode()&os.ModeSymlink != 0:
		st.presence = outputCapPluginUnverified
		st.detail = "a symbolic link, which this check does not follow"
	default:
		st.presence = outputCapPluginUnverified
		st.detail = e.kind()
	}
	return st
}

// --- the opt-out file ------------------------------------------------------------

// outputCapOptOut is the state of the pack's opt-out file.
type outputCapOptOut struct {
	state outputCapOptOutState
	// kind names a non-regular or uninspectable entry at the opt-out path.
	kind string
}

type outputCapOptOutState int

const (
	outputCapOptOutAbsent     outputCapOptOutState = iota // no entry at the path: the policy is on
	outputCapOptOutOn                                     // a JSON object with "enabled": true
	outputCapOptOutOff                                    // a JSON object with "enabled": false
	outputCapOptOutMalformed                              // a readable regular file that is not a JSON object with a boolean "enabled"
	outputCapOptOutUnreadable                             // a regular file that could not be read
	outputCapOptOutDirectory                              // a directory
	outputCapOptOutSymlink                                // a symbolic link, never followed
	outputCapOptOutUnassessed                             // any other non-regular entry, or an entry that could not be inspected
)

// readOptOut inspects the pack's opt-out path — read-only; the harness never
// writes it. It never follows a symbolic link and never opens a non-regular
// entry. For a readable regular file the check sees the bytes the pack
// plugin's own read (fs.readFileSync) sees and applies the plugin's rules to
// them: absent = on, a JSON object with a boolean `enabled`, and anything
// else = off, as the plugin treats a malformed file. Beyond those bytes the
// check does NOT read the file as the plugin does: the plugin's read follows
// a symbolic link and reads its target, and treats ENOENT (a dangling link)
// as "absent" (on) but every other failure as off. A symbolic link, another
// non-regular entry or an entry that could not be inspected is therefore
// UNASSESSED here — never "off" — and the line says so.
func (h outputCapPackHint) readOptOut(target string) outputCapOptOut {
	return classifyOutputCapOptOut(readLiveEntry(target, h.optOutLive))
}

// classifyOutputCapOptOut is readOptOut on an inspected entry.
func classifyOutputCapOptOut(e liveEntry) outputCapOptOut {
	switch {
	case e.state == liveEntryAbsent:
		return outputCapOptOut{state: outputCapOptOutAbsent}
	case e.state == liveEntryRegular:
		var doc map[string]any
		if err := json.Unmarshal(e.bytes, &doc); err != nil || doc == nil {
			return outputCapOptOut{state: outputCapOptOutMalformed}
		}
		enabled, ok := doc["enabled"].(bool)
		if !ok {
			return outputCapOptOut{state: outputCapOptOutMalformed}
		}
		if enabled {
			return outputCapOptOut{state: outputCapOptOutOn}
		}
		return outputCapOptOut{state: outputCapOptOutOff}
	case e.info == nil:
		// Neither absent nor inspectable.
		return outputCapOptOut{state: outputCapOptOutUnassessed, kind: e.kind()}
	case e.info.Mode().IsRegular():
		return outputCapOptOut{state: outputCapOptOutUnreadable}
	case e.info.Mode()&os.ModeDir != 0:
		return outputCapOptOut{state: outputCapOptOutDirectory}
	case e.info.Mode()&os.ModeSymlink != 0:
		return outputCapOptOut{state: outputCapOptOutSymlink, kind: e.kind()}
	default:
		return outputCapOptOut{state: outputCapOptOutUnassessed, kind: e.kind()}
	}
}

// off reports whether the opt-out turns the policy off as far as this check
// can tell. A malformed file is read by the plugin the same way (off). A
// regular file the check could not read, and a directory, count as off
// because the plugin treats a failed read as off; the line names the state so
// nobody takes that for a verified opt-out.
func (o outputCapOptOut) off() bool {
	switch o.state {
	case outputCapOptOutOff, outputCapOptOutMalformed, outputCapOptOutUnreadable, outputCapOptOutDirectory:
		return true
	}
	return false
}

// unassessed reports whether the entry is one the check cannot read the way
// the plugin does (a symbolic link it will not follow, another non-regular
// entry it will not open, an entry it could not inspect). The runtime policy
// is then unknown, and the entry neither silences the hint nor counts as an
// opt-out.
func (o outputCapOptOut) unassessed() bool {
	return o.state == outputCapOptOutSymlink || o.state == outputCapOptOutUnassessed
}

// why names the opt-out path and the state the check saw. It is empty when
// there is nothing to explain (absent, or the policy on).
func (o outputCapOptOut) why(path string) string {
	switch o.state {
	case outputCapOptOutOff:
		return fmt.Sprintf("the project opted out of its cap via %s", path)
	case outputCapOptOutMalformed:
		return fmt.Sprintf(
			"the opt-out file %s is malformed (not a JSON object with a boolean \"enabled\"), which the pack plugin treats as off", path)
	case outputCapOptOutUnreadable:
		return fmt.Sprintf(
			"the opt-out file %s could not be read, so its content was not checked — the pack plugin treats a failed read as off", path)
	case outputCapOptOutDirectory:
		return fmt.Sprintf(
			"the opt-out path %s holds a directory and was not read — the pack plugin treats a failed read as off", path)
	case outputCapOptOutSymlink:
		return fmt.Sprintf(
			"the opt-out path %s holds %s, which this check does not follow — the pack plugin reads its target, so the runtime policy is unassessed",
			path, o.kind)
	case outputCapOptOutUnassessed:
		if o.kind == "" || o.kind == "an entry that could not be inspected" {
			return fmt.Sprintf("the opt-out path %s could not be inspected, so the runtime policy is unassessed", path)
		}
		return fmt.Sprintf("the opt-out path %s holds %s and was not read, so the runtime policy is unassessed", path, o.kind)
	}
	return ""
}

// --- the configured identifiers --------------------------------------------------

// outputCapMatch is one configured identifier that matched a rule.
type outputCapMatch struct {
	level string
	key   string
}

// outputCapConfigFile is one OpenCode config file the check reads.
type outputCapConfigFile struct {
	level string
	path  string
}

// outputCapConfigFiles lists the config files checkSubagentDepth reads, in the
// same precedence order (project, then the user config dir, then the
// home-root file). The check does not resolve precedence — any match anywhere
// is a match — so both user-level locations carry the one "user config" label.
func outputCapConfigFiles(target string) []outputCapConfigFile {
	files := []outputCapConfigFile{
		{level: outputCapLevelProject, path: filepath.Join(target, "opencode.json")},
		{level: outputCapLevelProject, path: filepath.Join(target, "opencode.jsonc")},
	}
	if userDir, err := os.UserConfigDir(); err == nil {
		gDir := filepath.Join(userDir, "opencode")
		files = append(files,
			outputCapConfigFile{level: outputCapLevelUser, path: filepath.Join(gDir, "opencode.json")},
			outputCapConfigFile{level: outputCapLevelUser, path: filepath.Join(gDir, "opencode.jsonc")})
	}
	if home, err := os.UserHomeDir(); err == nil {
		files = append(files, outputCapConfigFile{level: outputCapLevelUser, path: filepath.Join(home, ".opencode.json")})
	}
	return files
}

// configMatches collects every configured identifier matching this row's
// patterns, in file order. A file that is absent, not a regular file,
// unreadable or unparseable contributes nothing and never fails the check.
func (h outputCapPackHint) configMatches(target string) []outputCapMatch {
	var matches []outputCapMatch
	for _, f := range outputCapConfigFiles(target) {
		e := readLivePath(f.path, os.ReadFile)
		if e.state != liveEntryRegular {
			continue
		}
		doc, ok := parseOpencodeConfigDoc(e.bytes)
		if !ok {
			continue
		}
		for _, key := range h.matchedKeys(doc) {
			matches = append(matches, outputCapMatch{level: f.level, key: key})
		}
	}
	return matches
}

// matches reports whether key hits one of the row's patterns — a
// case-insensitive substring test, first pattern to hit wins, exactly the
// plugin's rule test on "<providerID>/<modelID>".
func (h outputCapPackHint) matches(key string) bool {
	k := strings.ToLower(key)
	for _, p := range h.patterns {
		if strings.Contains(k, strings.ToLower(p)) {
			return true
		}
	}
	return false
}

// matchedKeys returns the identifiers of one parsed config document that
// match the row's patterns. Only identifiers are read: nothing under
// `provider.<id>.options` (or under a model's `options`) is ever looked at.
func (h outputCapPackHint) matchedKeys(doc map[string]any) []string {
	var keys []string
	if providers, ok := doc["provider"].(map[string]any); ok {
		ids := make([]string, 0, len(providers))
		for id := range providers {
			ids = append(ids, id)
		}
		sort.Strings(ids)
		for _, id := range ids {
			if h.matches(id) {
				// The provider id alone hits a rule, so every "<id>/<modelID>"
				// key under it does too: one entry says it all.
				keys = append(keys, id)
				continue
			}
			provider, ok := providers[id].(map[string]any)
			if !ok {
				continue
			}
			models, ok := provider["models"].(map[string]any)
			if !ok {
				continue // the models come from a registry: the provider id was the only candidate
			}
			modelKeys := make([]string, 0, len(models))
			for mk := range models {
				modelKeys = append(modelKeys, mk)
			}
			sort.Strings(modelKeys)
			for _, mk := range modelKeys {
				if h.matches(id + "/" + mk) {
					keys = append(keys, id+"/"+mk)
					continue
				}
				if model, ok := models[mk].(map[string]any); ok {
					if mid, ok := model["id"].(string); ok && mid != "" && h.matches(id+"/"+mid) {
						keys = append(keys, id+"/"+mid)
					}
				}
			}
		}
	}
	// A literal top-level model of the form "provider/model". A reference
	// ({file:…}, {env:…}) is not a model id and is never resolved. A
	// per-agent binding (agent.<name>.model) is not a candidate.
	for _, field := range []string{"model", "small_model"} {
		if s, ok := doc[field].(string); ok && strings.Contains(s, "/") && !strings.HasPrefix(s, "{") {
			if h.matches(s) {
				keys = append(keys, s)
			}
		}
	}
	return keys
}

// --- what is printed -------------------------------------------------------------

// outputCapPrintableIDRe is the alphabet an echoed identifier may use. Nothing
// outside it — a line break, a tab, a quote, a brace — is ever echoed.
var outputCapPrintableIDRe = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9._:@/+-]{0,95}$`)

const outputCapUnprintableID = "(id not printable)"

// outputCapPrintableID returns id when it is a plain identifier, and a
// placeholder otherwise.
func outputCapPrintableID(id string) string {
	if outputCapPrintableIDRe.MatchString(id) {
		return id
	}
	return outputCapUnprintableID
}

// outputCapMaxShown caps how many matched identifiers one line lists — in
// total, across both levels, project level first.
const outputCapMaxShown = 6

// describeOutputCapMatches renders the matched identifiers for a detail line:
// grouped by level (project first), sorted and de-duplicated, each through
// outputCapPrintableID, at most outputCapMaxShown in total.
func describeOutputCapMatches(matches []outputCapMatch) string {
	order := map[string]int{outputCapLevelProject: 0, outputCapLevelUser: 1}
	byLevel := map[string]map[string]bool{}
	for _, m := range matches {
		if byLevel[m.level] == nil {
			byLevel[m.level] = map[string]bool{}
		}
		byLevel[m.level][outputCapPrintableID(m.key)] = true
	}
	levels := make([]string, 0, len(byLevel))
	for lvl := range byLevel {
		levels = append(levels, lvl)
	}
	sort.Slice(levels, func(i, j int) bool { return order[levels[i]] < order[levels[j]] })

	total := 0
	for _, lvl := range levels {
		total += len(byLevel[lvl])
	}
	var parts []string
	shown := 0
	for _, lvl := range levels {
		keys := make([]string, 0, len(byLevel[lvl]))
		for k := range byLevel[lvl] {
			keys = append(keys, k)
		}
		sort.Strings(keys)
		var kept []string
		for _, k := range keys {
			if shown == outputCapMaxShown {
				break
			}
			kept = append(kept, k)
			shown++
		}
		if len(kept) > 0 {
			parts = append(parts, lvl+": "+strings.Join(kept, ", "))
		}
	}
	if total > outputCapMaxShown {
		parts = append(parts, fmt.Sprintf("+%d more", total-outputCapMaxShown))
	}
	return strings.Join(parts, "; ")
}
