package permconfig

import "strings"

// This file is the SINGLE CANONICAL SOURCE for the permission content that
// ships into opencode.jsonc. The legacy Node resolver
// (templates/core/.opencode/sys-scripts/update-opencode-config.js) previously
// held a parallel copy of this data in its CORE_LOCATION_RULES / CORE_TASK_RULES
// / GATE_EXEMPT_AGENTS tables and the allowed-commands.js command groups; that
// dual maintenance is what P2-PIPELINE-001 collapses. These Go tables ARE the
// authority now; the resolver is demoted to a migration aid.
//
// When editing a permission decision here, you are changing what every install
// ships. The corpus template (templates/core/opencode.jsonc.tmpl) carries a
// pre-rendered copy of these literals as a self-describing scaffold, but the
// emitter OVERWRITES those blocks from these tables at build time, so the Go
// tables are what doctor compares against.

// CommandGroup is one named group of shell commands and the shared decision
// applied to all of them in a permission.bash block.
type CommandGroup struct {
	Name     string
	Commands []string
}

// CommandGroups is the canonical command roster, in the iteration order the
// resolver used (readonly, git_readonly, gate). This order matters only for
// VALIDATION iteration; the emitted bash block independently sorts commands by
// length-then-locale. The `custom` group from the legacy resolver is EMPTY and
// omitted (it was never populated and shell-guard does not consume it).
var CommandGroups = []CommandGroup{
	{Name: "readonly", Commands: []string{
		"true *",
		"cut *",
		"wc *",
		"ls *",
		"cat *",
		"head *",
		"tail *",
		"sort *",
		"uniq *",
		"grep *",
		"date *",
		"rg *",
		"jq *",
		"find *",
		"echo *",
		"printf *",
		"sleep *",
		"sed -n *",
		".opencode/scripts/readonly-scripts.sh *",
		// commit-gate.sh status is a PURE-READ metadata probe (cmd_status only
		// reads lock/session metadata and emits JSON); it lives in readonly so
		// ALL agents — including gate-exempt ones (build/coordination/
		// project-coordinator/docs-steward) — get prompt-free lock checks. The
		// mutation verbs (acquire/commit/release/heartbeat/revert/stage-message)
		// stay in the gate group below = committer-only.
		".opencode/scripts/commit-gate.sh status",
		// exec-ro is the script-level STRICTLY READ-ONLY execution verb
		// (internal/execro classifier + internal/cli/exec_ro.go). It is allowlisted
		// here as `vh-agent-harness exec-ro *` so opencode NEVER prompts for it —
		// which means exec-ro itself is the ONLY gate for its payload and MUST
		// hard-deny dangerous inner commands (mutations, out-of-repo reads,
		// shell metacharacters). Adding it to the readonly group gives EVERY agent
		// prompt-free read-only inspection (safe: exec-ro denies all mutations
		// regardless of caller, so even the committer having it is harmless).
		"vh-agent-harness exec-ro *",
	}},
	{Name: "git_readonly", Commands: []string{
		"git diff *",
		"git log *",
		"git show *",
		"git grep *",
		"git blame *",
		"git ls-tree *",
		"git status *",
		"git ls-files *",
		"git check-ignore *",
		"git cat-file *",
		"git show-ref *",
		"git rev-parse *",
		// Reachability read-verbs (object-graph queries, no mutation). merge-base
		// computes a best common ancestor of commits and `--is-ancestor` tests
		// ancestry via exit code; rev-list walks/lists/counts commits reachable
		// from a tip (incl. `<sha>..<sha>` ranges and `--count`). Both are
		// read-only plumbing the doctor closeout-ledger reconciler needs to
		// verify a committed SHA is REACHABLE from a branch — object-existence
		// checks via rev-parse/show are insufficient (an unreachable object
		// still exists in the db). Neither writes the object DB, the index,
		// HEAD, or any ref. NOTE: `git merge` (mutation) is NOT the same verb
		// as `git merge-base` (read) — the classifier matches the full verb
		// token, so merge stays denied while merge-base is allowed.
		"git merge-base *",
		"git rev-list *",
		// `git --no-pager <sub>` forms are the PRIMARY config-table prompt-free
		// path for `--no-pager` readonly invocations. shell-guard's
		// `walkGitGlobals` classifies these commands for the security DECISION
		// (mutation-slip guard for `git --no-pager commit`) but does NOT rewrite
		// the command — the plugin is detect/parse-only by design, because
		// rewriting the command string would mutate EXECUTION and shell syntax
		// (pipelines, subshells, sequences, redirects) makes that unsafe. So
		// without these explicit entries, `git --no-pager <sub>` would prompt
		// (the bare `git <sub> *` patterns above only match a stripped form that
		// no longer happens). The mutation-slip guard lives in shell-guard-core.js
		// (walkGitGlobals verb extraction), not here.
		"git --no-pager diff *",
		"git --no-pager log *",
		"git --no-pager show *",
		"git --no-pager grep *",
		"git --no-pager blame *",
		"git --no-pager ls-tree *",
		"git --no-pager status *",
		"git --no-pager ls-files *",
		"git --no-pager check-ignore *",
		"git --no-pager cat-file *",
		"git --no-pager show-ref *",
		"git --no-pager rev-parse *",
		// Reachability verbs paired with --no-pager (see the bare-form comment
		// above for the read-only argument). As with the bare forms, these do
		// NOT admit `git merge` — only `git merge-base`.
		"git --no-pager merge-base *",
		"git --no-pager rev-list *",
	}},
	{Name: "gate", Commands: []string{
		".opencode/scripts/commit-gate.sh acquire *",
		".opencode/scripts/commit-gate.sh commit *",
		".opencode/scripts/commit-gate.sh release *",
		".opencode/scripts/commit-gate.sh heartbeat *",
		".opencode/scripts/commit-gate.sh revert *",
		".opencode/scripts/commit-gate.sh stage-message *",
		"uuidgen",
	}},
}

// GroupNames lists the group names in canonical iteration order, for consumers
// that need to enumerate groups (e.g. diagnostics, future JSON-schema emission).
var GroupNames = []string{"readonly", "git_readonly", "gate"}

// GitMutationVerbs is the SINGLE CANONICAL SOURCE for the set of git verbs that
// mutate repo state and are therefore forbidden to every agent except the
// committer (via commit-gate.sh). This Go slice owns the list; it is emitted to
// allowed-commands.js (GenerateAllowedCommandsJS) as `GIT_MUTATION_VERBS` and
// consumed by BOTH:
//
//   - the exec-ro classifier (internal/execro.Classify) — to deny git mutations
//     routed past any leading global flag (`git -C <ext> commit`,
//     `git --no-pager commit`, `git --git-dir=/x commit`);
//   - shell-guard-core.js — which imports the Go-generated `GIT_MUTATION_VERBS`
//     from allowed-commands.js (NOT a hardcoded JS array) to build the
//     `git-mutation-bypass` regex and power its mutation-slip guard.
//
// Single-source discipline: do NOT inline this alternation anywhere else. The
// previous JS-only definition lived in forbidden-patterns.core.js; it moved here
// so Go (exec-ro) and JS (shell-guard) cannot drift. Keep this list in sync with
// the verbs the commit-gate wrapper accepts (the committer's mutation surface).
// Hyphenated mutating PLUMBING whose first token is one of the verbs above (or
// a sibling like `update-*`) is also in this list. The trailing boundary of
// GIT_MUTATION_RE (forbidden-patterns.core.js) is the hyphen-aware negative
// lookahead `(?![\w-])`, which REFUSES to match a verb immediately followed by
// `-`. That is what lets read-only `git merge-base`/`git rev-list` through, but
// it means `git merge` alone does NOT catch `git merge-file` — every hyphenated
// mutating plumbing command MUST be listed here as a FULL token or it slips past
// the shell-guard regex backstop. The legacy `\b` boundary denied these
// incidentally (firing at the `verb`→`-` word boundary); switching to
// `(?![\w-])` to fix the merge-base false-deny would have RE-OPENED each one
// had it not been listed explicitly. Enumerated via a `git --exec-path` binary
// sweep + `git help -a`; if a future git release adds another hyphenated
// mutating command sharing one of these prefixes, add it here too. `merge-base`
// is DELIBERATELY ABSENT — it is read-only (git_readonly allowlist) and must
// stay allowed.
var GitMutationVerbs = []string{
	// Main porcelain mutation verbs.
	"add", "commit", "push", "reset", "commit-tree", "update-ref",
	"checkout", "merge", "rebase", "stash", "branch", "restore",
	"cherry-pick", "revert", "clean", "rm", "mv", "tag", "am", "apply", "switch",
	// `git worktree <sub>` mutates repo state (.git/worktrees registrations +
	// on-disk checkouts). Denied to agents as raw authority so the ONLY
	// sanctioned worktree administration surface is the release-tag wrapper's
	// wrapper-owned historical-M verification isolation (scripts/release-tag.sh),
	// exactly as `tag`/`push` are wrapper-only. The read-only list form
	// `git worktree list` shares the verb: shell-guard carves out the BARE list
	// form at rule level and then returns `ask` (the permission table decides),
	// while this classifier still denies the verb — so `exec-ro git worktree
	// list` is refused here. The wrapper's own internal invocations run as
	// script subprocesses, ungated.
	"worktree",
	// Hyphenated mutating plumbing (see the comment block above this slice):
	"checkout-index",   // checkout prefix: copies index→working-tree; -f overwrites uncommitted files
	"checkout--worker", // checkout prefix: parallel-checkout worker; writes files to the working tree
	"commit-graph",     // commit prefix: writes/rewrites .git/objects/info/commit-graph
	"merge-file",       // merge prefix: three-way file merge; rewrites files in place
	"merge-index",      // merge prefix: runs merge-one-file over files needing merging
	"merge-octopus",    // merge prefix: >2-head merge strategy; updates index/working tree
	"merge-one-file",   // merge prefix: per-file merge helper; writes merged result
	"merge-ours",       // merge prefix: "ours" strategy; discards the other side
	"merge-recursive",  // merge prefix: recursive strategy (the default); mutates index/working tree
	"merge-resolve",    // merge prefix: resolve strategy; three-way merge
	"merge-subtree",    // merge prefix: subtree strategy; mutates index/working tree
	"merge-tree",       // merge prefix: --write-tree writes tree objects to the object DB
	"add--interactive", // add prefix: interactive staging backend (git add -i/-p); stages hunks
	"update-index",     // update prefix (separate from update-ref): registers/modifies index entries (--add/--remove/--cacheinfo)
}

// GitMutationVerbsSet is the set form of GitMutationVerbs for O(1) membership
// lookup by the exec-ro classifier (and any Go consumer). Built once at init;
// the slice above stays the canonical ordered source for JS emission.
var GitMutationVerbsSet = func() map[string]bool {
	m := make(map[string]bool, len(GitMutationVerbs))
	for _, v := range GitMutationVerbs {
		m[v] = true
	}
	return m
}()

// GitReadonlyVerbs is the set of git verbs recognized as read-only inspection,
// derived from the `git_readonly` command group (the `<verb>` in `git <verb> *`).
// The exec-ro classifier tests the walker-extracted verb against this set: a
// readonly verb ALLOWs (subject to `-C`/`--git-dir` path classification); any
// other verb (mutation OR unknown) DEFAULT-DENIES. Paging flags (`--no-pager`)
// are stripped by the walker before verb extraction, so `git --no-pager log`
// yields verb `log` and matches here — the explicit `git --no-pager <sub> *`
// entries in the config table are NOT consulted by exec-ro (the walker handles
// them). Built once at package init from CommandGroups so there is no second
// hand-maintained list.
var GitReadonlyVerbs = func() map[string]bool {
	m := map[string]bool{}
	for _, cmd := range groupByName("git_readonly") {
		// Each entry is `git <verb> *` or `git --no-pager <verb> *`. Extract the
		// verb: the token after `git`, skipping a leading `--no-pager`.
		parts := splitFields(cmd)
		if len(parts) < 2 || parts[0] != "git" {
			continue
		}
		verb := parts[1]
		if verb == "--no-pager" && len(parts) >= 3 {
			verb = parts[2]
		}
		if verb != "" && verb != "*" {
			m[verb] = true
		}
	}
	return m
}()

// groupByName returns the command list of one group, or nil if absent.
func groupByName(name string) []string {
	for _, g := range CommandGroups {
		if g.Name == name {
			return g.Commands
		}
	}
	return nil
}

// splitFields splits s on runs of whitespace (no quote handling — used only on
// the curated command-table literals, which contain no spaces inside tokens).
func splitFields(s string) []string {
	return strings.Fields(s)
}

// CoreLocationRules maps each agent location name (plus "default" for the
// top-level permission.bash block) to its bash decisions. Gate-exempt agents
// (build, coordination, project-coordinator, docs-steward) have HasGate=false
// so the gate key is OMITTED from their emitted bash block — this is the
// safety contract: OpenCode's deriveSubagentSessionPermission merges parent
// denies into subagent sessions via findLast, so a parent gate deny would
// override the committer's gate allow, breaking the gated-commit protocol.
//
// The committer is the ONLY agent with Gate=Allow (it commits through the
// gate wrapper). Every other gate-present agent has Gate=Deny.
//
// HarnessPolicy (the first-class policy for the "vh-agent-harness *" entry)
// replaces the inconsistent legacy scalar practice. The mapping:
//
//   - build, coordination, project-coordinator (broad orchestrators):
//     HarnessPolicyAllow — they freely invoke the harness binary.
//   - read-only specialists (researcher, planner, media-perception,
//     repo-explorer, debate, debate-proposer, debate-critic, debate-synth,
//     solution-brief): HarnessPolicyReadOnly — they get prompt-free access
//     to the canonical safe read-only harness verbs (HarnessReadOnlyCommands)
//     while every mutation/shell/diagnostics-export/unknown verb stays
//     denied. This replaces the old inconsistent allow/ask/deny scalars.
//   - committer: HarnessPolicyDeny — it keeps its gated command surface
//     (commit-gate.sh) but the broad harness wildcard denies so the
//     committer never invokes the harness binary directly outside its gate.
//   - docs-steward, commit-message, commit-reviewer, ship-review, the
//     commit-reviewer-a..d cluster leaves, and the top-level default carry
//     scalar-derived policies (Allow/Ask/Deny) matching their pre-read_only
//     behavior; they were NOT migrated to read_only because they are not
//     read-only harness specialists (orchestrators, gate-scoped, or
//     advisory). (plan was migrated to read_only — see its entry below.)
//
// Edit values mirror the corpus template's edit decisions, extended by a
// UNIVERSAL disposable-scratch carve-out: every agent may Write the gitignored,
// watcher-ignored `tmp/**` scratch surface (see TmpWriteGlob). The emitter's
// computeEditBlock appends `tmp/**: allow` as the LAST entry of every
// object-form edit block, so it overrides the broad deny/ask for tmp paths
// while leaving every OTHER edit decision exactly as it was. This is the
// single chokepoint that lets read-only agents (and overlay-pack agents that
// lack an edit key, like the releaser) drop disposable artifacts under tmp/
// without a permission prompt — tmp/ is the sanctioned scratch area, never
// committed, never watched.
//
// Resulting shapes (findLast semantics — permission/evaluate.ts picks the LAST
// matching pattern; key order is load-bearing: broad decision FIRST, every
// narrow allow LAST):
//
//   - build / docs-steward: flat "allow" (tmp is already covered by their broad
//     allow — no object form needed, computeEditBlock skips the carve-out).
//   - committer: {"*":"deny", "tmp/commit-gate-message/**":"allow",
//     "tmp/**":"allow"} — its ONE EditOverride (the commit-gate message glob)
//     plus the universal tmp carve-out.
//   - top-level default: {"*":"ask", "tmp/**":"allow"}.
//   - every other (read-only) agent: {"*":"deny", "tmp/**":"allow"}.
//
// build and docs-steward carry a BROAD flat Edit=Allow — agents edit
// docs/planning/backlog.md freely. Backlog conflict discipline is enforced at
// the commit/workflow layer (the `backlog` skill + non-blocking reminder
// plugin), NOT by blocking edits here. See BacklogLedgerPath for the canonical
// path constant shared with the reminder plugin + cross-constant test.
//
// The committer is the only agent that carries EditOverrides today (its scoped
// commit-gate message glob). The tmp/** carve-out is added UNCONDITIONALLY in
// computeEditBlock for every non-flat-allow agent — it is NOT an EditOverride
// in this table. Do not add more EditOverrides without an explicit safety
// review of the findLast interaction (key order is load-bearing: "*" first,
// then EditOverrides, then tmp/** last).
var CoreLocationRules = map[string]LocationRule{
	"default": {Wildcard: Deny, Readonly: Allow, GitReadonly: Allow, Gate: Deny, HasGate: true, HarnessPolicy: HarnessPolicyAllow, Edit: Ask},
	"plan":    {Wildcard: Deny, Readonly: Allow, GitReadonly: Allow, Gate: Deny, HasGate: true, HarnessPolicy: HarnessPolicyReadOnly, Edit: Deny},
	"build": {
		Wildcard: Ask, Readonly: Allow, GitReadonly: Allow, HasGate: false, HarnessPolicy: HarnessPolicyAllow, Edit: Allow, // gate-exempt
	},
	"coordination": {Wildcard: Deny, Readonly: Allow, GitReadonly: Allow, HasGate: false, HarnessPolicy: HarnessPolicyAllow, Edit: Deny}, // gate-exempt
	"planner":      {Wildcard: Deny, Readonly: Allow, GitReadonly: Allow, Gate: Deny, HasGate: true, HarnessPolicy: HarnessPolicyReadOnly, Edit: Deny},
	"researcher": {Wildcard: Deny, Readonly: Allow, GitReadonly: Allow, Gate: Deny, HasGate: true, HarnessPolicy: HarnessPolicyReadOnly, Edit: Deny,
		// Level-B grant: exec-sandbox lets researcher run arbitrary read-code
		// (incl. python3/node/bash) while the exec_sandbox.min_mode floor
		// (strict) makes writes-outside-tmp and network physically impossible.
		// This CONSCIOUSLY promotes researcher to Level B so local read-analysis
		// (e.g. DB-cited classification, data dumps to tmp) is in-charter — no
		// python3 wildcard grant, no build handoff. REVERSIBLE: remove this one
		// entry to revert researcher to a pure read-only leaf.
		ReadOnlyExtraAllows: []string{ExecSandboxCommand, DeferTriggersCommand}},
	"project-coordinator": {Wildcard: Deny, Readonly: Allow, GitReadonly: Allow, HasGate: false, HarnessPolicy: HarnessPolicyAllow, Edit: Deny}, // gate-exempt
	"debate":              {Wildcard: Deny, Readonly: Allow, GitReadonly: Allow, Gate: Deny, HasGate: true, HarnessPolicy: HarnessPolicyReadOnly, Edit: Deny},
	"debate-proposer":     {Wildcard: Deny, Readonly: Allow, GitReadonly: Allow, Gate: Deny, HasGate: true, HarnessPolicy: HarnessPolicyReadOnly, Edit: Deny},
	"debate-critic":       {Wildcard: Deny, Readonly: Allow, GitReadonly: Allow, Gate: Deny, HasGate: true, HarnessPolicy: HarnessPolicyReadOnly, Edit: Deny},
	"debate-synth":        {Wildcard: Deny, Readonly: Allow, GitReadonly: Allow, Gate: Deny, HasGate: true, HarnessPolicy: HarnessPolicyReadOnly, Edit: Deny},
	"solution-brief":      {Wildcard: Deny, Readonly: Allow, GitReadonly: Allow, Gate: Deny, HasGate: true, HarnessPolicy: HarnessPolicyReadOnly, Edit: Deny},
	"repo-explorer": {Wildcard: Deny, Readonly: Allow, GitReadonly: Allow, Gate: Deny, HasGate: true, HarnessPolicy: HarnessPolicyReadOnly, Edit: Deny,
		// Level-B grant: exec-sandbox lets repo-explorer run exploration
		// scripts and AST tooling under kernel containment (strict floor).
		ReadOnlyExtraAllows: []string{ExecSandboxCommand}},
	"docs-steward": {
		Wildcard: Deny, Readonly: Allow, GitReadonly: Allow, HasGate: false, HarnessPolicy: HarnessPolicyReadOnly, Edit: Allow, // gate-exempt
	},
	"commit-message":  {Wildcard: Deny, Readonly: Allow, GitReadonly: Allow, Gate: Deny, HasGate: true, HarnessPolicy: HarnessPolicyReadOnly, Edit: Deny},
	"commit-reviewer": {Wildcard: Deny, Readonly: Allow, GitReadonly: Allow, Gate: Deny, HasGate: true, HarnessPolicy: HarnessPolicyReadOnly, Edit: Deny},
	"committer": {
		Wildcard: Deny, Readonly: Allow, GitReadonly: Allow, Gate: Allow, HasGate: true, HarnessPolicy: HarnessPolicyDeny,
		// Object-form edit: deny-* FIRST, then the ONE scoped allow LAST. The
		// committer authors its commit message via the Write tool at
		// tmp/commit-gate-message/msg-${UUID}, which acquire --message-file
		// consumes. findLast picks the narrow allow for that path; every other
		// path denies. The committer is the SOLE agent carrying EditOverrides
		// now (build/docs-steward reverted to broad flat Edit=Allow when the W1
		// single-writer edit-blocking was unwound in favor of commit-layer
		// conflict discipline).
		Edit:          Deny,
		EditOverrides: []EditRule{{Pattern: CommitGateMessageGlob, Decision: Allow}},
	},
	"ship-review": {Wildcard: Deny, Readonly: Allow, GitReadonly: Allow, Gate: Deny, HasGate: true, HarnessPolicy: HarnessPolicyReadOnly, Edit: Deny},
	// media-perception: opt-in read-only perception specialist
	// (core/media-perception). Rendered only when the capability is selected;
	// the four inbound caller edges below are dropped by Emit's present-agent
	// filter when this agent is absent from the rendered roster. NOT
	// gate-exempt — gate-exempt is reserved for the four orchestrators above.
	"media-perception": {Wildcard: Deny, Readonly: Allow, GitReadonly: Allow, Gate: Deny, HasGate: true, HarnessPolicy: HarnessPolicyReadOnly, Edit: Deny,
		// Level-B grant: exec-sandbox lets media-perception run perception
		// tooling under kernel containment (strict floor).
		ReadOnlyExtraAllows: []string{ExecSandboxCommand}},
	// worker-read-only: dynamic-worker pilot (Pilot 1). A prompt-scoped
	// read-only leaf that complements — does not displace — durable
	// specialists. NOT gate-exempt. NOT a Level-B agent: it carries NO
	// exec-sandbox grant, so its charter is bounded inspection via the
	// canonical read-only shell + read_only harness surface only —
	// deliberately narrower than researcher/repo-explorer/media-perception,
	// which may run contained code. Deny-all task (no outbound delegation).
	// Inbound edges from build, coordination, and project-coordinator live in
	// CoreTaskRules and are dropped by Emit's present-agent filter when
	// core/worker-read-only is unselected (mirrors media-perception).
	//
	// defer-triggers (DeferTriggersCommand) is granted here because it runs
	// ONLY the canonical predicate checker contained (strict sandbox, no
	// caller-controlled exe/script/mode), which fits the worker's
	// trigger-currency inspection charter WITHOUT promoting it to Level-B
	// (defer-triggers is NOT exec-sandbox — it cannot run arbitrary code).
	"worker-read-only": {Wildcard: Deny, Readonly: Allow, GitReadonly: Allow, Gate: Deny, HasGate: true, HarnessPolicy: HarnessPolicyReadOnly, Edit: Deny,
		ReadOnlyExtraAllows: []string{DeferTriggersCommand}},
	// Cluster leaves (commit-reviewer-a..e) — the corpus ships these as full
	// agent blocks. They carry the leafBaseRule (deny wildcard, allow
	// readonly/git_readonly, deny gate, allow devSh) and a deny-all task rule.
	// The 5-leaf set is the bounded-B registered pool: seats a..d are the
	// default active roster; seat e is registered but held out of the default
	// roster (premium tier disabled in review-tiers.json) until an operator
	// activates it via the .opencode/repo-configs/review-tiers.json override.
	"commit-reviewer-a": {Wildcard: Deny, Readonly: Allow, GitReadonly: Allow, Gate: Deny, HasGate: true, HarnessPolicy: HarnessPolicyReadOnly, Edit: Deny},
	"commit-reviewer-b": {Wildcard: Deny, Readonly: Allow, GitReadonly: Allow, Gate: Deny, HasGate: true, HarnessPolicy: HarnessPolicyReadOnly, Edit: Deny},
	"commit-reviewer-c": {Wildcard: Deny, Readonly: Allow, GitReadonly: Allow, Gate: Deny, HasGate: true, HarnessPolicy: HarnessPolicyReadOnly, Edit: Deny},
	"commit-reviewer-d": {Wildcard: Deny, Readonly: Allow, GitReadonly: Allow, Gate: Deny, HasGate: true, HarnessPolicy: HarnessPolicyReadOnly, Edit: Deny},
	"commit-reviewer-e": {Wildcard: Deny, Readonly: Allow, GitReadonly: Allow, Gate: Deny, HasGate: true, HarnessPolicy: HarnessPolicyReadOnly, Edit: Deny},
}

// GateExemptBase is the set of agents that must NOT carry a gate key in their
// bash block. Overlay packs can contribute additional gate-exempt agents via
// permission-pack.jsonc gateExempt:true; the resolved set starts from this base.
var GateExemptBase = map[string]bool{
	"build":               true,
	"coordination":        true,
	"project-coordinator": true,
	"docs-steward":        true,
}

// CoreTaskRules maps each agent to its permission.task allowlist, in the
// insertion order the emitter renders (the resolver used Object.entries which
// preserves declaration order; these slices encode that order explicitly).
// The first entry is always the "*" wildcard. Orchestrators (build,
// coordination, project-coordinator) list every agent they may delegate to;
// leaf agents deny everything except "*".
//
// The commit-reviewer cluster edges (commit-reviewer → a/b/c/d/e) are included
// directly here since the registered pool is static at 5 leaves; which subset
// is ACTIVE is a review-tiers.json roster decision.
var CoreTaskRules = map[string][]TaskEntry{
	"plan": {
		{"*", Deny},
	},
	"build": {
		{"*", Deny},
		{"commit-message", Allow},
		{"project-coordinator", Allow},
		{"planner", Allow},
		{"researcher", Allow},
		{"repo-explorer", Allow},
		{"commit-reviewer", Allow},
		{"ship-review", Allow},
		{"committer", Allow},
		{"docs-steward", Allow},
		{"debate", Allow},
		{"solution-brief", Allow},
		// media-perception: dropped by Emit's present-agent filter when the
		// capability is unselected (the agent block is not rendered).
		{"media-perception", Allow},
		// worker-read-only: dropped by Emit's present-agent filter when
		// core/worker-read-only is unselected (the agent block is not
		// rendered).
		{"worker-read-only", Allow},
	},
	"coordination": {
		{"*", Deny},
		{"build", Allow},
		{"project-coordinator", Allow},
		{"commit-message", Allow},
		{"planner", Allow},
		{"researcher", Allow},
		{"repo-explorer", Allow},
		{"commit-reviewer", Allow},
		{"ship-review", Allow},
		{"committer", Allow},
		{"docs-steward", Allow},
		{"debate", Allow},
		{"solution-brief", Allow},
		// media-perception: dropped by Emit's present-agent filter when the
		// capability is unselected.
		{"media-perception", Allow},
		// worker-read-only: dropped by Emit's present-agent filter when
		// core/worker-read-only is unselected.
		{"worker-read-only", Allow},
	},
	"planner": {
		{"*", Deny},
	},
	"researcher": {
		{"*", Deny},
		// media-perception: single outbound edge for an otherwise-read-only
		// leaf, so a researcher holding a media locator can delegate
		// perception to the specialist. Dropped by Emit's present-agent
		// filter when the capability is unselected.
		{"media-perception", Allow},
	},
	"repo-explorer": {
		{"*", Deny},
	},
	"commit-reviewer": {
		{"*", Deny},
		// Cluster leaf edges: commit-reviewer may delegate to its tier-cascade
		// leaves (the full bounded-B registered pool a..e; which seats are
		// ACTIVE is a review-tiers.json roster decision, not a permission one).
		{"commit-reviewer-a", Allow},
		{"commit-reviewer-b", Allow},
		{"commit-reviewer-c", Allow},
		{"commit-reviewer-d", Allow},
		{"commit-reviewer-e", Allow},
	},
	"ship-review": {
		{"*", Deny},
	},
	// media-perception: read-only perception leaf. Deny-all task; no
	// outbound delegation. Rendered only when core/media-perception is
	// selected (present-agent filter drops the inbound edges otherwise).
	"media-perception": {
		{"*", Deny},
	},
	// worker-read-only: dynamic-worker pilot leaf. Deny-all task; no
	// outbound delegation. Rendered only when core/worker-read-only is
	// selected (present-agent filter drops the inbound edges otherwise).
	"worker-read-only": {
		{"*", Deny},
	},
	"project-coordinator": {
		{"*", Deny},
		{"build", Allow},
		{"commit-message", Allow},
		{"planner", Allow},
		{"researcher", Allow},
		{"repo-explorer", Allow},
		{"commit-reviewer", Allow},
		{"ship-review", Allow},
		{"committer", Allow},
		{"docs-steward", Allow},
		{"debate", Allow},
		{"solution-brief", Allow},
		// media-perception: dropped by Emit's present-agent filter when the
		// capability is unselected.
		{"media-perception", Allow},
		// worker-read-only: dropped by Emit's present-agent filter when
		// core/worker-read-only is unselected.
		{"worker-read-only", Allow},
	},
	"debate": {
		{"*", Deny},
		{"debate-proposer", Allow},
		{"debate-critic", Allow},
		{"debate-synth", Allow},
	},
	"debate-proposer": {
		{"*", Deny},
	},
	"debate-critic": {
		{"*", Deny},
	},
	"debate-synth": {
		{"*", Deny},
	},
	"solution-brief": {
		{"*", Deny},
		{"researcher", Allow},
		{"debate", Allow},
		{"planner", Allow},
	},
	"docs-steward": {
		{"*", Deny},
		{"committer", Allow},
	},
	"commit-message": {
		{"*", Deny},
		{"commit-reviewer", Allow},
	},
	"committer": {
		{"*", Deny},
		{"commit-reviewer", Allow},
	},
	// Cluster leaves — deny-all task.
	"commit-reviewer-a": {{"*", Deny}},
	"commit-reviewer-b": {{"*", Deny}},
	"commit-reviewer-c": {{"*", Deny}},
	"commit-reviewer-d": {{"*", Deny}},
	"commit-reviewer-e": {{"*", Deny}},
}

// BacklogCommand is the feature-gated bash entry added to the top-level
// permission.bash block when features.backlog is enabled. It participates in
// the same length-then-locale sort as the command-group entries.
const BacklogCommand = "vh-agent-harness exec node .opencode/scripts/normalize-backlog.js"

// DevShCommand is the always-last entry in every bash block, keyed by the
// "vh-agent-harness *" wildcard that matches the binary's own invocations.
const DevShCommand = "vh-agent-harness *"

// ExecSandboxCommand is the exec-sandbox verb pattern granted per-agent
// (ReadOnlyExtraAllows) to read-only specialists that genuinely need to run
// code (researcher, repo-explorer, media-perception). Unlike exec-ro (which
// classifies and denies mutations at the command level), exec-sandbox runs
// ARBITRARY code — its safety boundary is the KERNEL, not command
// classification: the exec_sandbox.min_mode floor (strict) forces Landlock +
// seccomp so writes outside ./tmp and network are physically impossible. This
// is the canonical Level-B mechanism (read-only agent that needs command
// execution; see read-only-execution-policy.md). NOT in HarnessReadOnlyCommands
// because it is NOT safe for the entire read_only roster (pure-deliberation
// agents like debate/planner/commit-message do not need code execution).
const ExecSandboxCommand = "vh-agent-harness exec-sandbox *"

// DeferTriggersCommand is the no-arg `vh-agent-harness defer-triggers` verb:
// runs the DEFER-trigger predicate checker (.opencode/scripts/check-defer-
// triggers.mjs) under a strict host-local sandbox (ModeStrict + NetDeny +
// DefaultProfile) in its default promoter mode (read-only report, exit 0,
// never blocking). It is granted PER-AGENT via ReadOnlyExtraAllows to the
// read-only specialists that evaluate DEFER/p2/follow-up trigger currency
// (researcher, worker-read-only). coordination is covered implicitly by its
// HarnessPolicyAllow broad wildcard.
//
// NO wildcard form: the command takes no arguments, so only the scalar literal
// is admitted — there is nothing to override (mode/net/exe/script are all
// fixed by the command). This is DISTINCT from exec-sandbox (which runs
// ARBITRARY caller-supplied code and needs the strict floor for kernel
// containment): defer-triggers runs ONLY the canonical checker contained, so
// it is safe to grant to worker-read-only (charter-bounded, NO exec-sandbox)
// without promoting that agent to Level-B. The command's own hardcoded
// ModeStrict+NetDeny+DefaultProfile is the containment contract, independent
// of the repo's exec_sandbox.min_mode floor.
const DeferTriggersCommand = "vh-agent-harness defer-triggers"

// HarnessReadOnlyCommands is the CANONICAL, Go-owned inventory of safe
// read-only vh-agent-harness verbs emitted as "allow" AFTER the broad
// "vh-agent-harness *": "deny" entry (region 4b) for every agent whose
// HarnessPolicy is read_only. Under opencode's findLast (last-match-wins)
// resolution, these specific allows override the broad deny so read-only
// specialists get prompt-free access to inspection verbs while every
// mutation/shell/diagnostics-export/unknown-future verb stays denied.
//
// This table is NOT copied per-agent: it is the single source of truth. The
// emitter (computeBashBlock) reads it directly; protectedBashKeys adds every
// entry so transform-contributed extras can never collide with or shadow a
// canonical allow. Adding a verb here grants it to ALL read_only agents; add
// only verbs that are (a) strictly read-only (no side effects, no writes, no
// network egress, no secret disclosure) and (b) safe for EVERY read_only
// specialist to run.
//
// v1 inventory — deliberately conservative. Withheld pending audit (stay
// denied in v1): "vh-agent-harness skill validate *" (accepts caller-selected
// paths, needs path-confinement audit), "vh-agent-harness logs *" (needs
// information-disclosure audit), "vh-agent-harness ps" (needs command-line/
// env-adjacent info audit). Explicitly EXCLUDED from this roster-wide list: all
// mutation verbs (exec *, shell *, up *, down *, install *, update *, uninstall
// *, self-update *, overlay new *), artifact-producing verbs (diagnostics-export
// *, __*), and broad wildcards (skill *, overlay *). exec-sandbox * is ALSO
// excluded from here because it runs arbitrary code (NOT safe for the ENTIRE
// read_only roster) — it is granted PER-AGENT via ReadOnlyExtraAllows to the
// Level-B specialists that genuinely need code execution (researcher,
// repo-explorer, media-perception), relying on the exec_sandbox.min_mode floor
// for kernel containment.
//
// FAMILY-RO ADMISSION RULE (verb + verb *): a verb is admitted as BOTH the
// scalar ("vh-agent-harness doctor") AND the wildcard ("vh-agent-harness
// doctor *") ONLY when the ENTIRE family is currently read-only (inspection
// flags, no mutating subcommands). doctor, docs, status, guide, proposals,
// version, example, sys-prompt, help, diff, and preflight all follow this
// shape. This is DISTINCT from the skill * / overlay * exclusion: those
// families are withheld because they ALREADY carry mutating verbs (overlay
// new; future skill verbs) that must stay denied for read_only specialists,
// so a family-wide wildcard would leak a mutation.
//
// FAIL-OPEN CAVEAT: the wildcard form means the read-only matrix does NOT
// deny a FUTURE subcommand of an admitted verb while "verb *" stays. A future
// mutating "doctor <subcommand>" (e.g. a repair/write/network/secret path)
// would therefore INHERIT the allow unless the family is re-audited.
// Admission of "verb *" carries a standing obligation to re-audit the family
// the moment it gains any mutator; if that happens, either narrow the
// wildcard to an explicit read-only subcommand allowlist or move the mutating
// subcommand under a separate denied verb. Narrowing the inventory as a
// precaution (when no mutator exists yet) is hardening, not a defect fix, and
// is parked behind a named trigger (see the 2026-07-24 disposition memo).
//
// "vh-agent-harness exec-ro *" also appears in the readonly CommandGroup
// (tables.go:readonly). For read_only agents, computeBashBlock SKIPS it in
// the command-group region (region 2) because it would be a dead entry
// (shadowed by the 4a deny) AND a duplicate of the 4b canonical allow. For
// non-read_only agents, it stays in the command-group region as before
// (harmlessly dead — always shadowed by the scalar "vh-agent-harness *"
// entry — but consistent with the legacy emission).
var HarnessReadOnlyCommands = []string{
	"vh-agent-harness exec-ro *",
	"vh-agent-harness --help",
	"vh-agent-harness -h",
	"vh-agent-harness guide",
	"vh-agent-harness guide *",
	"vh-agent-harness doctor",
	"vh-agent-harness doctor *",
	"vh-agent-harness preflight",
	"vh-agent-harness preflight *",
	"vh-agent-harness diff",
	"vh-agent-harness diff *",
	"vh-agent-harness status",
	"vh-agent-harness status *",
	"vh-agent-harness proposals",
	"vh-agent-harness proposals *",
	"vh-agent-harness version",
	"vh-agent-harness version *",
	"vh-agent-harness docs",
	"vh-agent-harness docs *",
	"vh-agent-harness example",
	"vh-agent-harness example *",
	"vh-agent-harness sys-prompt",
	"vh-agent-harness sys-prompt *",
	"vh-agent-harness help",
	"vh-agent-harness help *",
	"vh-agent-harness skill list",
	"vh-agent-harness skill list *",
	"vh-agent-harness overlay docs *",
}

// HarnessReadOnlyCommandsSet is the set form of HarnessReadOnlyCommands for
// O(1) membership lookup (used by computeBashBlock to skip dead duplicates in
// the command-group region for read_only agents, and by protectedBashKeys to
// guard transform collisions). Built once at package init from the slice so
// the slice stays the canonical ordered source.
var HarnessReadOnlyCommandsSet = func() map[string]bool {
	m := make(map[string]bool, len(HarnessReadOnlyCommands))
	for _, cmd := range HarnessReadOnlyCommands {
		m[cmd] = true
	}
	return m
}()

// CommitGateMessageGlob is the ONE scoped edit-tool path the committer may
// Write to (in addition to the universal TmpWriteGlob carve-out). It is
// repo-relative (the edit tool passes path.relative(worktree, filePath)) and
// uses the recursive ** glob. The committer authors its commit message at
// tmp/commit-gate-message/msg-${UUID} via the Write tool, then passes that
// path to commit-gate.sh acquire --message-file. tmp/ is gitignored so the
// message file never enters the index. The committer is the SOLE agent
// carrying EditOverrides (broad deny + narrow allows); build/docs-steward
// reverted to broad flat Edit=Allow when the W1 single-writer edit-blocking
// was unwound. Do not add more EditOverrides without an explicit safety review
// of the findLast interaction.
const CommitGateMessageGlob = "tmp/commit-gate-message/**"

// TmpWriteGlob is the UNIVERSAL disposable-scratch carve-out: every agent may
// Write paths under `tmp/**` with no permission prompt. tmp/ is gitignored
// (.gitignore) and watcher-ignored, so it is the sanctioned disposable scratch
// surface — run artifacts, scratch scripts, captured traces, message files all
// live there and never enter the index or trigger a watch rebuild. It is
// repo-relative and uses the recursive ** glob (matching the edit-tool
// path-relative convention). computeEditBlock appends this as the LAST entry of
// every object-form edit block so findLast resolves tmp paths to allow; flat-
// allow agents (build, docs-steward) skip it because their broad allow already
// covers tmp. This is the single chokepoint that covers overlay-pack agents
// that lack an edit key (e.g. the releaser) — they inherit the top-level
// default's {"*":"ask","tmp/**":"allow"} and so can drop release-tag message
// files under tmp/ without a prompt.
const TmpWriteGlob = "tmp/**"

// BacklogLedgerPath is the canonical task-status ledger path. It is the shared
// "backlog path" reference point for the consumers that must stay aligned with
// it: (1) this permconfig table (historical context for the W1 edit-blocking
// that has been unwound — agents now edit the backlog freely, with conflict
// discipline enforced at the commit/workflow layer instead); (2) the
// commit-gate.sh O1 packaging-policy preflight, which refuses an acquire whose
// --paths mixes this ledger with code/docs changes (the literal
// docs/planning/backlog.md lives in that shell guard; this Go constant is the
// canonical reference for any Go-side consumer); (3) the backlog skill and the
// promoter runbook's eventual-consistency pass, which cite this path as the
// canonical status ledger. The path is repo-relative and exact (no glob).
const BacklogLedgerPath = "docs/planning/backlog.md"
