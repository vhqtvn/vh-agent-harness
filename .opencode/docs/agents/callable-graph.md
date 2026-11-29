# Callable Graph

## Public entrypoints

Only these should be treated as direct user-facing agents:

- `coordination` (read-only routing, default primary agent)
- `build` (execution owner, delegated by coordination)

All other agents are delegated specialists.

## Routing model

1. `coordination` routes to `build` by default.
2. `coordination` may directly call read-only specialists when scope is narrow.
3. `build` owns implementation and may call editable specialists.
4. Closeout goes through `commit-message` and/or `ship-review` as needed.

## Delegation ownership

Only these agents should fan out via `permission.task`:

- `build`
- `coordination`
- `project-coordinator`
- `commit-message` (to `commit-reviewer` only)
- `commit-reviewer` (to the registered leaf pool only — the shipped seats `commit-reviewer-a` .. `commit-reviewer-e`, plus one project-named seat per declared seat of an active compiled roster; which seats are ACTIVE is a roster decision taken from the compiled roster `.opencode/config/effective-review-roster.json` when one is active and from `review-tiers.json` otherwise — the shipped default activates a..d, with e registered but held out via the disabled premium tier)

All other specialists should keep `task: { "*": "deny" }` to prevent lateral drift.

## Specialist classes

This graph lists ONLY the CORE roster shipped by the harness. Overlay packs
(e.g. a web overlay, a project domain overlay, ...) append their own specialists
to this graph via a `callable-graph-snippet.md` that is merged onto this file
when the pack is selected in `vh-harness-profile.yml` `overlays: [...]`. Do not
hand-write overlay specialists here — declare them in the overlay pack's snippet.

- Read-only specialists (core):
  - `project-coordinator`
  - `debate`
  - `planner`
  - `researcher`
  - `repo-explorer`
  - `commit-reviewer`
  - `ship-review`
  - `solution-brief`
  - `media-perception` (opt-in via the `core/media-perception` capability;
    not in any profile preset)
- Editable specialists (core):
  - `docs-steward`

## Opt-in perception routing

`media-perception` is a single read-only perception specialist with
`task: { "*": "deny" }`. It is rendered ONLY when the project selects the
`core/media-perception` capability in `vh-harness-profile.yml`; when
unselected, the agent block is absent and the inbound edges below are
dropped by the permission emitter's present-agent filter.

Four baseline callers may delegate to it (`media-perception: allow`):

- `build`
- `coordination`
- `project-coordinator`
- `researcher` (single outbound edge on an otherwise read-only leaf, so a
  researcher holding a media locator can hand off perception)

Callers hand the specialist a locator plus a modality hint and the full
question set; the specialist returns one consolidated report with
`capability_status: available | unavailable | uncertain`. See the
`media-perception` skill for the caller-facing two-path routing guidance
(in-context perception vs single-delegation).

**Attachment propagation:** parent-session attachments do NOT automatically
propagate into a task child's context. For local media, the caller MUST pass
BOTH `@file <path>` (so the specialist receives the bytes) AND an explicit
`path: <repo-relative path>` (so the specialist has a locator to hand its
capability). For remote media, pass `url: <accessible URL>` (no `@file`
needed — the capability fetches the URL itself). If only a parent attachment
is available without a locator, the caller must request an accessible path or
URL rather than inventing one.

**Caller prompt gating:** each of the four callers carries a conditional block
in its rendered prompt (`*.md.tmpl` → `{{ if .capabilities.media_perception }}`).
When the capability IS selected, the ENABLED branch instructs the caller to
load the skill, make ONE bounded delegation, and use the dual-channel handoff.
When NOT selected, the DISABLED branch instructs the caller to NOT load the
skill, NOT delegate or probe, and to state honestly that media understanding
is unavailable in the current configuration. This ensures callers know whether
the specialist exists without discovering it through trial calls.

## Internal cluster pattern

For private helper families (implemented for debate):

- one visible orchestrator (`debate`)
- hidden helpers (`debate-*`)
- strict task allowlist on the orchestrator:
   - `"task": { "*": "deny", "debate-*": "allow" }`

#### Commit-reviewer cluster

`commit-reviewer` is an internal cluster: one visible orchestrator (`commit-reviewer`) dispatches to hidden leaves across tiers. The review reads ONE roster, selected first: while a compiled roster is active (`.opencode/config/effective-review-roster.json` with `roster.compiled: true`, written by the opt-in review-roster compiler), that file is the SINGLE source of tiers, leaves, roles, and lenses, and the two legacy files are not read. Only when it is absent or uncompiled (the legacy path) does the review load `.opencode/config/review-tiers.json`, additively overridable via the operator-owned `.opencode/repo-configs/review-tiers.json` — there the shape is one active tier (free: a, b, c, d) and one disabled tier (premium: e). The leaves are identical except for description frontmatter; running independent reviews across seats reduces single-model blind spots. The orchestrator performs mechanical JSON aggregation with strict consensus within each tier and fail-fast escalation across tiers — all tiers must approve for an overall approve. The delegation ownership rule (§2) applies: only the orchestrator may call the leaves via `task`.

Every leaf is a FULL agent ID. The registered pool is the five shipped seats `commit-reviewer-a` .. `commit-reviewer-e` on the legacy path, and the compiled roster's own `roster.seats[]` on the compiled path — which also lists project-named DECLARED seats (`commit-reviewer-<slot>`, e.g. a seat declared in `.opencode/repo-configs/review-roster.json`; each one is registered as a real hidden agent with its own block and a `commit-reviewer` delegate edge). The active roster must keep at least 2 generalist seats and at most 5 total; on the compiled path the leaves of the non-disabled tiers must also equal the seats marked active (a mismatch is a hard refusal before any dispatch). The shipped default is 3+1 — a is the contract/data-integrity specialist (Lever E), b/c/d are redundant generalists, and e stays registered-but-inactive until an operator activates it.

Leaf results are attributed by full agent ID (`tier{N}_{<full agent id>}`, e.g. `tier1_commit-reviewer-sec-audit`), never by the last hyphen segment, so two active seats may share one. A compiled roster records `roster.session_model_fallback`: when it is `true`, a seat whose model binding is `unresolved` inherits the calling session's model — it needs no selector file, and the review must disclose it by seat (such seats are same-model reviews, never multi-model corroboration); when it is `false` such a seat is refused until a model is configured.

Cluster pattern:
- visible: `commit-reviewer` (orchestrator, in read-only specialists list)
- hidden: `commit-reviewer-a` .. `commit-reviewer-e` (shipped leaves, not in callable graph; all five registered — the active roster is a roster decision), plus one hidden leaf per declared seat while a compiled roster is active
- task allowlist on orchestrator: `{ "*": "deny", "commit-reviewer-a": "allow", ..., "commit-reviewer-e": "allow" }`, plus one `allow` entry per declared seat of an active compiled roster
- leaves have `task: { "*": "deny" }` — cannot call anyone
- review modes are documented in `commit-reviewer-modes.md`

## Research-to-debate workflow

For web-grounded option discovery or creative solution finding:

- keep retrieval and source gathering in `researcher`
- hand off grounded options to `debate` for bounded comparison and critique
- do not add a second hidden web-research path under `debate-*` unless the
  callable graph is intentionally revised

## Naming consistency rule

Agent IDs must match across:

- `opencode.jsonc`
- `.opencode/agents/*.md`
- `AGENTS.md`
- `docs/coordination/*` lane and role docs

Do not keep dual IDs for one role (for example a release agent carrying both a
generic name and a project-specific name).



## harness-dogfood (harness-release-readiness)

- **harness-release-readiness** — read-only release-readiness reporter for THIS
  repo (`vh-agent-harness`); orchestrator ABOVE the existing `releaser`. Leaf
  reporter; accepts no downstream delegations (`task: {"*":"deny"}`). Performs no
  mutation (read-only evidence-gathering only; `gate: deny`, `harness: deny`).

### Inbound

- `build` → `harness-release-readiness`
- `coordination` → `harness-release-readiness`
- `project-coordinator` → `harness-release-readiness`

(`delegateFrom: [build, coordination, project-coordinator]` — declared in this
pack's permission-pack.jsonc; the Go-native emitter injects the matching
`harness-release-readiness: allow` edge into each declaring orchestrator's
permission.task map.)

### Outbound — handoff

- `harness-release-readiness` → `releaser` (HANDOFF, only when `ready: yes` —
  operator initiation IS the authorization; see releaser Invariant 8 and the
  operator-interaction contract). The readiness reporter does NOT create the tag;
  it populates its `handoff_to_releaser` field with `(version_hint, last_tag,
  commit_range)` bound to `authorized_by:"operator-initiation"` and does NOT run
  a confirmation round — the operator + `releaser` act on the hint. The report's
  `migration_note_coverage` may hand off an `expected_at_cut` state (note absent
  but determinable — the releaser authors it at cut time) or a
  `resumable_existing_note` state (exact-version canonical note already
  committed at HEAD — the releaser reuses it). Its version/coverage findings are
  ADVISORY; the `releaser` independently rediscovers authoritative state (its
  invariant #4: the readiness hint is advisory; conflicts cause it to refuse) and
  performs the single sanctioned release-tag wrapper invocation after the
  canonical note is at HEAD. This edge is NOT a task delegation from the
  readiness agent to the releaser — the readiness agent's `task: {"*":"deny"}`
  refuses all downstream delegations. The handoff flows through the report field
  + the human, not through OpenCode's task surface.

### Outbound — delegation

- `harness-release-readiness` → `docs-steward` (DELEGATION by report flag, not by
  task surface): G3 documentation-coverage remediation ONLY (e.g. update
  `guide.go` / `README.agent.md` / skill). This edge does NOT confer ownership of
  `templates/migrations/v<next>.md` — canonical migration-note authorship belongs
  to the `releaser` (cut-time, sole semantic author). G1 no longer delegates note
  authorship to `docs-steward`; the report's `delegated_owners` carries no
  `docs-steward` entry for G1. Like the releaser handoff, this is a report-driven
  handoff, not a direct task call — the readiness agent emits the report and
  stops.
- `harness-release-readiness` → `build` (DELEGATION by report flag): any code
  change a check surfaces (e.g. a runtime consumer warning for the Phase-5 roster
  shrink, explicitly OUT of this agent's scope to implement) is flagged in
  `delegated_owners` for `build`, never performed here.

### Commit-gate separation

The readiness reporter is NOT part of the gated-commit protocol and carries
`gate: deny`. It performs NO mutation of any kind: no tag, no commit, no push, no
file edit (its report is emitted only in its final response, never written to
disk). The `core/release` hard dependency (which transitively pulls `core/gated-commit`)
exists because a readiness handoff presupposes a clean, reviewed commit history
produced through the gated-commit protocol — it is a prerequisite cluster, not a
delegation target from this agent. Raw `git tag` / `git push` / `git add` /
`git commit` are forbidden to every agent by the shell-guard `git-mutation-bypass`
rule; the readiness reporter relies on that backstop and adds its own read-only
invariant on top.



## release (releaser)

- **releaser** — release specialist (thin spine + default tag-driven adapter).
  Leaf specialist except UP TO THREE narrow single-path `committer` delegations
  — one for the migration note (`templates/migrations/v<next>.md`), one for
  the readiness artifact (`.vh-agent-harness/release-readiness-pass.json`,
  written by the parent-orchestrator-invoked `harness-release-readiness`
  agent), and one for the manifest-only commit
  (`.vh-agent-harness/release-defer-dispositions.json`, manifest-authority
  mode only) — matching the releaser contract
  (`task: {"committer":"allow","*":"deny"}`).

### Inbound

- `build` → `releaser`
- `coordination` → `releaser`
- `project-coordinator` → `releaser`

(`delegateFrom: [build, coordination, project-coordinator]` — declared in this
pack's permission-pack.jsonc; the Go-native emitter injects the matching
`releaser: allow` edge into each declaring orchestrator's permission.task map.)

### Outbound

UP TO THREE narrow single-path delegations: `releaser` → `committer`, one for
the migration note (`templates/migrations/v<next>.md` — the release migration
note), one for the readiness artifact
(`.vh-agent-harness/release-readiness-pass.json` — written by the parent-
orchestrator-invoked `harness-release-readiness` agent), and one for the
manifest-only commit (`.vh-agent-harness/release-defer-dispositions.json`,
manifest-authority mode only). The three delegations land sequentially as
N → R → M so that at tag time `HEAD = M`, `HEAD^ = R`, `HEAD^^ = N`. Each
delegation instructs the committer to use the canonical gated-commit
message-as-file protocol; the **committer** (not the releaser) runs
`commit-gate.sh`. No other outbound task delegation exists (the readiness
agent itself is invoked by the parent orchestrator, not by the releaser).
The release-tag wrapper invocation in Execute is a direct
`vh-agent-harness exec` call, not a task delegation. The `core/gated-commit`
hard dependency is therefore BOTH a prerequisite cluster (a release
presupposes a clean, reviewed commit history produced through the
gated-commit protocol) AND the delegation target for all three committer
delegations.

### Commit-gate separation

The releaser is NOT a gate caller: it does not invoke `commit-gate.sh` itself
and is a **gateExempt committer-delegator** (its permission-pack declares
`gateExempt: true` and OMITS the `gate` decision — no `gate` key in its
location). Its two sanctioned mutation classes are (a) UP TO THREE narrow
single-path task delegations to `committer` — one for the migration note
(`templates/migrations/v<next>.md`), one for the readiness artifact
(`.vh-agent-harness/release-readiness-pass.json`), and one for the
manifest-only commit (`.vh-agent-harness/release-defer-dispositions.json`,
manifest-authority mode only) — where the **committer** — not the releaser —
runs the gated-commit message-as-file protocol and independently holds the
gate, and (b) the single release-tag invocation through the project's
sanctioned release-tag wrapper (`vh-agent-harness exec <wrapper>`). The wrapper is tag-only: it performs the
actual `git tag -a` and optional `git push` and MUST NOT stage or commit the
migration note (that is the committer's job via the delegation). The releaser
itself carries NONE of the `commit-gate.sh` mutation subcommands
(acquire/commit/release/heartbeat/revert/stage-message) nor `uuidgen` in its
bash block — all omitted under gateExempt; the committer independently holds
the gate. gateExempt is WHY `gate` is omitted (not denied): OpenCode's
`deriveSubagentSessionPermission` merges parent denies into a subagent session
via findLast, so a parent `gate:deny` on the releaser would bleed into the
delegated committer session and override the committer's `gate:allow`, blocking
the very gated-commit commands the note commit runs through. Omitting the gate
decision keeps the releaser's posture out of the committer's session; it does
NOT make the releaser a gate caller. The releaser refuses if the wrapper/tag
mechanism is absent — there is no fallback to raw git. Raw `git tag` /
`git push` / `git add` / `git commit` are forbidden to every agent by the
shell-guard `git-mutation-bypass` rule; the wrapper is the only path for the
tag.
