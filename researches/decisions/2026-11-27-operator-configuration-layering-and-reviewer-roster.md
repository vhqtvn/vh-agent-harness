# Operator Configuration Layering and Reviewer Roster Architecture

- **Date:** 2026-11-27
- **Type:** Decision record (architectural and policy record; NOT an implementation authorization)
- **Status:** Architectural posture is `lean` (medium confidence) derived from an evidence-bound debate; Decisions 7 and 9 are `lean` (medium confidence); Decisions 6 and 11 are operator-confirmed planner defaults; Decision 1's apply-step requirement is debate-accepted and plan-approved by the operator.
- **Basis:** Pre-flight codebase audit, runtime probe E0 on OpenCode 1.19.6, upstream engine pin analysis, and operator directives.
- **Supersedes:** See Section 15 (Supersession Ledger) for specific earlier briefs and whole-roster precedence positions.
- **Effect:** Documents the consensus architectural target for user-level configuration layering, compile-target roster generation, dynamic reviewer slot registration, and fleet delivery gates. Authorizes no code mutations or git writes on its own.

---

## 0. Status & Authority Limits

This document is a **decision record, not an implementation authorization**. It captures the architectural consensus, evidence baseline, and policy decisions reached regarding operator-configuration layering and reviewer-roster compilation as of 2026-11-27.

The authority levels of the positions recorded herein are:
- **Overall Architecture:** `lean` (medium confidence), established through an evidence-bound architectural debate.
- **Decision 1 (Apply Step Acceptance):** Debate-accepted and explicitly approved by the operator as part of the implementation plan.
- **Decisions 6 and 11 (Count Shorthand and Inert Subkey Dropping):** Operator-confirmed planner defaults ("go with these two defaults").
- **Decisions 7 and 9 (Zero-Config Fallback and Fleet Delivery):** `lean` (medium confidence), explicitly conditioned on runtime verification and gate satisfaction.
- **Implementation Status:** No code in this architecture is authorized to land without satisfying the staged handoff gates defined in Section 16.

---

## 1. Problem and Operator Context

The harness operator manages 10+ active repositories using `vh-agent-harness` concurrently on a single Linux workstation. In this operational environment, model provider quotas, rate limits, and pricing structures fluctuate frequently, causing frequent model churn.

Under the existing codebase design, configuring or updating reviewer models requires repetitively touching per-repository files across every workspace. To address this friction while protecting repo stability, the architecture must balance several operational goals and constraints:

1. **Progressive Disclosure:** Repositories should configure as little as possible by default (zero configuration out-of-the-box) and progressively specialize only when repo-specific needs diverge from operator preferences.
2. **Project-Named Reviewer Slots:** Projects require the flexibility to define custom reviewer identities and domain-specific review lenses beyond the fixed historical seat identifiers.
3. **User-Level Configuration Layer:** A single workstation-level operator preference layer must allow updating model assignments once and propagating them across all participating repositories without manual per-repo edits.
4. **Operator Core Values:** The operator places paramount value on explicit configuration over magic, absolute truthfulness in documentation and `--dry-run` previews, and guaranteeing that existing installations remain completely unaffected with zero unexpected behavioral shifts.
5. **Diversity Value:** Reviewer diversity provides value because different underlying models detect different classes of software defects; synthetic multi-seat reviews running identical models across seats must never masquerade as genuine multi-model diversity.

### Prior Landed Slices
- `20f0793` (**Slice D**, truth-in-docs): Landed clarification across `README.agent.md`, added a non-failing `doctor` WARN naming unseeded active reviewer selectors, updated `guide` with installed-phase model setup guidance, updated commit-review command documentation, and documented inert subkeys in `templates/core/.opencode/config/review-tiers.json`.
- `d009b81` (planning): Corrected backlog row `P2-EVAL-001` in `docs/planning/backlog.md` to properly distinguish the 5 registered leaves (`commit-reviewer-a..e`) from the 4 default-active seats, decoupling evaluation scope from registered capacity.

---

## 2. Evidence Base and Codebase Seams

Every code anchor cited in this record has been verified against the current repository state:

1. **Live Reviewer Roster Seam (`templates/core/.opencode/agents/commit-reviewer.md:178-191`):**
   The live reviewer execution path is driven entirely by the orchestrator subagent prompt in `commit-reviewer.md`. At lines 178–191, the prompt instructs the model to load the base configuration `.opencode/config/review-tiers.json` and additively merge `.opencode/repo-configs/review-tiers.json` when present. The merge contract states that nested objects merge key-by-key (with the repo override winning), while arrays and scalars are replaced wholesale. Because the `tiers` field is an array, any change to reviewer count or tier structure requires the operator to re-state the entire `tiers` array.
2. **Prompt-Only Model Preflight (`templates/core/.opencode/agents/commit-reviewer.md:37`):**
   Step 3 of the preflight instructions enforces that for every leaf in an active tier, `.local/config/agent-model/<leaf>` must exist and be non-empty. If any active seat's model file is missing or zero bytes, the orchestrator must "refuse the whole dispatch and report the offending seat(s)." Nothing in the live OpenCode dispatch path executes Python code; the reference implementation in `.opencode/sys-scripts/tier_cascade.py` is invoked only by offline tests (`tier_cascade_test.py`), never during live reviewer execution.
3. **Hardcoded Leaf Pool (`commit-reviewer.md:32` and `tier_cascade.py:64`):**
   The eligible leaf pool is strictly hardcoded to `commit-reviewer-a` through `commit-reviewer-e`. Step 1 of roster validation rejects any roster where a panel leaf falls outside this 5-seat pool.
4. **Never-Writes Invariant for Roster Override:**
   The invariant that the harness platform never writes, reconciles, or clobbers `.opencode/repo-configs/review-tiers.json` is explicitly declared in four independent locations:
   - Base configuration header: `templates/core/.opencode/config/review-tiers.json:4` ("the override is unmanaged and entirely the operator's")
   - Example recipe header: `templates/examples/.opencode/repo-configs/review-tiers.json:3` ("The harness never writes or reconciles this file; it is entirely the operator's.")
   - Reference loader docstring: `templates/core/.opencode/sys-scripts/tier_cascade.py:273` ("The harness never writes or reconciles this file; it is entirely the operator's.")
   - Agent documentation: `README.agent.md` section "Commit-reviewer panel: bounded-B roster (5 shipped seats)" ("The harness never writes the override; it is entirely the operator's.")
5. **Ownership Lattice and Dry-Run Boundaries:**
   The harness enforces six ownership classes (`internal/ownership/class.go:13-48` and `core_manifest.go:161-224`): `platform_managed`, `platform_armed`, `overlay_extension`, `project_owned`, `external_generated`, and `local_only`. The Go codebase possesses no comment-preserving JSONC or YAML mutation writer. Furthermore, post-apply seeds (`internal/substrate/apply.go:281-285`) execute outside the ownership plan and are intentionally absent from `--dry-run` output.
6. **Runtime Probe E0 Baseline (OpenCode 1.19.6):**
   Observational probing on installed OpenCode 1.19.6 revealed:
   - An agent defined with no `model` key successfully dispatched using the parent session's active model (observed across three dispatches, one subagent, one parent model).
   - An empty `{file:...}` reference normalizes at config load to no `model` key.
   - A `{file:...}` reference pointing to a non-existent target path failed the entire OpenCode configuration load (observed once).
   - Note: These observations were captured in an interactive live workspace; no controlled isolated sandbox test was possible.
7. **Upstream Engine Pins:**
   - In OpenCode core (`packages/opencode/src/tool/task.ts` at commit `b155b156`, 2026-08-20), the `task` dispatch tool accepts `agent`, `prompt`, `description`, and `command`, but provides no per-dispatch `model` override argument.
   - Upstream `{file:...}` resolution semantics were analyzed at commit `8ec08f49`. The installed 1.19.6 runtime's hard failure on missing targets contradicts earlier expectations of graceful empty-string normalization, confirming that dangling file references are fatal.

---

## 3. Decision 1: Compile Target & Single Effective Roster

1. **Dedicated Generated Output:** The compilation pipeline targets a separate, generated, `platform_managed` effective roster file (e.g., `.opencode/config/effective-review-roster.json`).
2. **Legacy Override Untouched:** The legacy operator override `.opencode/repo-configs/review-tiers.json` remains strictly unmanaged and is **never written or modified** by the harness compiler.
3. **Dual Consumer Realignment:** Both consumers—the live prompt (`commit-reviewer.md`) and the reference test loader (`tier_cascade.py`)—shall be realigned to read exclusively from the single generated effective roster.
4. **Single Deterministic Resolver:** One unified resolver in the Go engine feeds compilation, `--dry-run` previews, CLI explanations, and `doctor` diagnostic checks, eliminating split-brain behavior.
5. **Accepted Apply Step:** The operator explicitly accepted and approved that editing reviewer rosters or user preferences introduces a required `vh-agent-harness update` (or `make update`) apply step. Roster changes do not take effect dynamically via uncompiled live file edits.
6. **No Hidden Side-Writers:** The compiler runs strictly through the standard manifest-driven render pipeline. No post-apply hooks or unmanifested background file writers may emit roster files.

---

## 4. Decision 2: Slot Identity & Dynamic Pool Registration

1. **Dynamic Declared Pool:** Reviewer seats are not restricted to aliases over the historical `commit-reviewer-a..e` seats. Projects may declare project-named slots (e.g., `sec-audit`, `perf-lens`).
2. **Genuine Registered Agents:** [Superseded on 2026-11-28; see Section 19.3] Each declared slot is compiled into a genuine registered OpenCode agent with its own distinct agent declaration (e.g., `.opencode/agents/commit-reviewer-<slot>.md`) and unique identifier.
3. **Panel Capacity Fences:**
   - At most **5 active reviewer seats** may be active concurrently in any review cascade.
   - At least **2 generalist seats** (`r1_redundant` or `r1_backup_secondary`) must remain active in any roster to ensure independent cross-finding coverage.
4. **Full Attribution Integrity:** Leaf review findings must be attributed to the genuine full agent ID in validation notes and merge summaries, preventing identity obfuscation.
5. **Registration of Inactive Declarations:** Declared slots marked `active: false` are registered as valid subagents in OpenCode configuration (preventing dispatch crash errors if referenced), but are excluded from active cascade tiers.
6. **Managed De-Registration on Removal:** When a custom slot declaration is deleted from configuration, running `update` removes the managed agent registration and markdown file. The harness never deletes unmanaged operator files or files in `.local/`.

---

## 5. Decision 3: Exception Vocabulary & Sparse Overrides

Overrides at both user and repository levels utilize a sparse exception vocabulary rather than whole-roster re-declarations:

- **Supported Slot Keys:**
  - `active` (boolean): Controls duty status in the tier cascade.
  - `role` (string): References an admitted panel role.
  - `lens` (string): References an admitted panel focus lens.
  - `model` (string): Specifies the assigned model string or provider pointer.
  - `order` (integer): Specifies relative sorting order within the tier.
  - `alias` (string, optional): A display label for reporting; **an alias never changes the underlying agent ID or attribution identity**.
- **Orthogonality of Model Selection:** Specifying a `model` for a slot configures its model binding only; **setting a model never implicitly activates an inactive slot**.
- **Explicit Suppression:** Setting `active: false` explicitly suppresses membership inherited from shipped defaults or user-level layers.

---

## 6. Decision 4: Precedence, Inheritance, and Typed Resets

1. **Per-Key Granular Precedence:** Precedence resolves strictly per key, evaluating from lowest to highest:
   $$\text{Shipped Core Defaults} \longrightarrow \text{User Layer} \longrightarrow \text{Repository Override}$$
2. **Inheritance by Omission:** Omitting a key in a higher layer inherits the value resolved by the immediate lower layer.
3. **Explicit Typed Reset Marker:** [Partially superseded on 2026-11-28; see Section 19.4] To override a user-level setting and revert a key back to the platform shipped default, the repository layer must supply an explicit typed reset marker:
   ```yaml
   model: "@reset" # or explicit sentinel { "$reset": "shipped" }
   ```
   `null` is **not overloaded** as a reset marker (in YAML/JSON, `null` indicates omission or unset). *(Note: on 2026-11-28 `null` was made fail-closed at value and root levels; see Section 19.4).*
4. **Strict Custom-Slot Validation:** Applying a reset marker to a custom project-declared slot that has no shipped platform default is a configuration error and fails validation.
5. **Supersession of Whole-Roster Precedence:** This per-key resolution model explicitly supersedes all earlier proposals requiring wholesale layer replacement.

---

## 7. Decision 5: Ordering & Cascade Topology

1. **Deterministic Ordering:** Leaf ranking within tiers is governed by explicit numeric `order` values, establishing enumeration rank, lightweight-pick rank, and fallback-chain rank.
2. **Stable Shipped Ranks:** Default seats carry stable default ranks (`commit-reviewer-a`: 10, `b`: 20, `c`: 30, `d`: 40, `e`: 50).
3. **Tie-Breaking:** Identical `order` values break ties deterministically by alphanumeric sort on the full agent ID.
4. **Topological Invariant:** Tier leaves are dispatched in parallel; `order` establishes enumeration rank, lightweight-pick rank, and fallback-chain rank rather than a sequential dispatch sequence. Ordering cannot violate tier boundaries, fail-fast escalation rules, or consensus thresholds. (Serializing leaf dispatch within a tier is a separate topology change not decided in this record.)

---

## 8. Decision 6: Count Shorthand (Shipped Seats v1)

*Status: Operator-confirmed planner default.*

1. **Fixed Meaning for Shipped Seats (v1):**
   - `count: 2` $\implies$ seats `b` and `c` (two redundant generalists).
   - `count: 3` $\implies$ seats `a`, `b`, and `c` (one specialist + two generalists).
   - `count: 4` $\implies$ seats `a`, `b`, `c`, and `d` (shipped default: 3+1).
   - `count: 5` $\implies$ seats `a`, `b`, `c`, `d`, and `e` (all five seats active).
2. **Strict Mutual Exclusivity:** Specifying `count` concurrently with custom slot declarations or explicit `active: true/false` overrides in the same or lower layers is rejected as ambiguous configuration.
3. **Derived Count:** In the absence of a `count` shorthand, the active count is derived strictly from the number of resolved `active: true` entries, subject to the [2, 5] active count gate and generalist floor.

---

## 9. Decision 7: Zero-Config Fallback & Inheritance Disclosure

*Status: `lean` (medium confidence).*

### Ratified Text (Verbatim)
> "Choose independent session-model fallback for unresolved reviewer selections, default-in for new full installations through an explicit bootstrap decision; existing installations retain refusal unless separately activated, and minimal defaults remain unchanged."

### Additional Binding Rules:
1. **Capability Default:** The core capability `core/review-roster` remains independently **default-out** in `internal/cli/bootstrap_inventory_test.go`.
2. **Session Model Inheritance:** When a reviewer seat's model is unresolved, it inherits the active calling session's model. This inheritance must be prominently disclosed in review logs and merge summaries; it must **never be presented or disguised as multi-model diverse review**.
3. **No Dangling File References:** Compilation must never output dangling `{file:...}` references that trigger OpenCode configuration loading failures.
4. **Distinct Error States:** Intentionally unresolved inputs (which trigger session-model fallback) must be mechanically distinguished from invalid syntax, unreadable files, or missing paths (which remain hard errors).
5. **Truth in Diagnostics:** `guide`, `doctor`, `README.agent.md`, and `--dry-run` outputs must explicitly indicate when seats are operating under inherited session-model fallback.

---

## 10. Decision 8: User-Level Layer Activation & Resolution

1. **Per-Repository Activation Modes:** [Amended on 2026-11-28; see Section 19.5] Repositories declare their relationship to the user-level layer via an explicit setting in `.vh-agent-harness/vh-harness-profile.yml`:
   - `disabled`: Ignore user-level configuration entirely.
   - `inherit` (default for adopting profiles): Inherit user-level reviewer preferences.
   - `repo-only`: Enforce that all reviewer configuration originates locally within the repo.
2. **No Implicit Enrollment:** The mere presence of a user-level configuration file on disk never enrolls a repository that has set mode `disabled`.
3. **Model Resolution Precedence Chain:** [Amended on 2026-11-28; see Section 19.6]
   $$\text{Repo Agent Override} \longrightarrow \text{Repo Legacy Selector} \longrightarrow \text{User Agent Config} \longrightarrow \text{User Selector} \longrightarrow \text{User Default} \longrightarrow \text{Session Fallback / Refusal}$$
4. **State Triad:** Engine diagnostics and `doctor` must distinguish between:
   - **Desired State** (declared in configuration sources),
   - **Applied State** (rendered into `.opencode/` on the last apply), and
   - **Runtime State** (active inside running OpenCode processes, pending restart).
5. **Deterministic XDG Path Resolution:** The user-level configuration directory is resolved once in Go during execution using the established pattern from `internal/redlines/registry.go:100-135` (`$XDG_CONFIG_HOME/vh-agent-harness/` falling back to `$HOME/.config/vh-agent-harness/`).
6. **No Retroactive Migration:** Existing user-level configurations (such as redlines registries) are not migrated or merged into this file structure.

---

## 11. Decision 9: Fleet Delivery & Thin Runner Gates

*Status: `lean` (medium confidence).*

### Ratified Text (Verbatim)
> "Target a thin allowlisted existing-update runner for the first release, gated on single-repository named-ID runtime acceptance and a reconciled handoff budget; if either gate is unmet, defer fleet delivery until those conditions hold."
>
> "Defer full H3; reconsider expansion after thin-runner acceptance identifies a concrete fleet requirement beyond its bounded scope."

### Thin Runner Scope & Guarantees:
Although designated "thin", the multi-repo update runner performs genuine per-repository file operations under strict safety guarantees:
- **Target Previews:** Must support `--dry-run` preview across the fleet.
- **Preflight Compatibility Checks:** Validates repo profile versions and cleanliness before mutating.
- **Per-Repo Outcome Reporting:** Emits granular per-repository success, skip, or failure records.
- **Preservation of Local Exceptions:** Respects repo-specific overrides and `disabled` modes.
- **Aggregate Non-Success:** Any failure in any target repo halts promotion and yields a non-zero exit code.
- **Safe Reruns:** Execution must be completely idempotent.
- **Restart Guidance:** Emits clear post-run notifications reminding the operator to restart OpenCode processes.

---

## 12. Decision 10: Writer Boundary & Scope Fencing

1. **No Interactive/Automated Writer in v1:** Version 1 ships **zero** configuration-writer commands or interactive setters.
2. **Manual Sparse Editing:** Operators manage user and repo layers by writing sparse JSON/YAML files directly using standard text editors or provided schema examples.
3. **Compiler Output Fencing:** Compilation writes only platform-managed targets authorized by the manifest. The compiler **never writes or modifies**:
   - The legacy override `.opencode/repo-configs/review-tiers.json`,
   - Preserved `.local/config/agent-model/` selector files, or
   - User-level configuration files.

---

## 13. Decision 11: Inert Subkey Retirement

*Status: Operator-confirmed planner default.*

1. **Dropped from Generated Roster:** The legacy subkeys `class_ownership`, `quorum`, and `escalation` are permanently omitted from the generated effective roster artifact.
2. **Comments Preserved in Legacy Base:** The legacy base configuration `templates/core/.opencode/config/review-tiers.json` retains comments explaining the historical role of these keys (lines 68, 76, 82), but no live consumer parses them.

---

## 14. Preserved Contracts & Non-Centralizable Boundaries

The architecture preserves all established platform safety contracts:

1. **Roster Override Never-Writes:** The invariant that the platform never writes or clobbers `.opencode/repo-configs/review-tiers.json` remains absolute.
2. **Ownership Lattice & Local State:** The six ownership classes and the inviolability of `.local/` state are strictly maintained.
3. **Domain-Free, Model-Agnostic Core:** Core templates (`templates/core/`) must contain zero provider brand literals, API keys, or project-specific identities.
4. **Non-Centralizable Safety Domains:** User-level configuration must never centralize safety-critical boundaries that belong to individual repositories:
   - **Private Redlines:** Redlines remain user-authoritative with repository-level tightening only; repositories cannot weaken user redlines (`internal/redlines/registry.go:137-139`).
   - **Capabilities & Permissions:** Capability selection and tool execution permissions remain strictly under repository authority (`vh-harness-profile.yml` and `opencode.jsonc`).
   - **Sandbox & Execution Policies:** Execution modes (`exec`, `exec-ro`, `exec-sandbox`) are governed strictly by repository profile and runtime backend configuration.
   - **Secrets Boundary:** Credentials and API keys must reside exclusively in gitignored `.local/` state or workstation environment variables; they must never appear in shared or committed configuration files.

---

## 15. Supersession Ledger

| Prior Brief / Proposal | Superseded Position | Adopted Consensus | Justification |
|---|---|---|---|
| **Minimal-Config Brief** | Zero-command roster edits via ambient live reads. | Explicit compilation step (`vh-agent-harness update`) required. | Prevents silent unmanifested writes; preserves deterministic `--dry-run` and ownership guarantees. |
| **Review-Slots Brief** | Reviewer slots treated as aliases over fixed seats `commit-reviewer-a..e`. | Dynamic pool with genuine agent IDs and dedicated registrations. | Ensures unambiguous finding attribution, clean OpenCode registration, and domain-appropriate review lenses. |
| **Review-Slots Brief** | Refusal-only model fallback. | Session-model fallback for new full installs; refusal retained for existing. | Balances zero-config onboarding for new installs with strict refusal preservation for existing setups. |
| **Review-Slots Brief** | Complete whole-roster repo overrides. | Sparse exception vocabulary (`active`, `model`, `role`, `lens`, `order`). | Eliminates duplicate boilerplate; allows inheriting upstream additions cleanly. |
| **Narrow Layering Brief** | Whole-roster layer precedence. | Granular per-key precedence with explicit `@reset` markers. | Enables mixing user-level model defaults with repo-level lens specializations. |
| **Narrow Layering Brief** | Monolithic multi-repo fleet runner. | Thin allowlisted existing-update runner gated on H1/H2 acceptance. | Prevents premature complexity; bounds blast radius across multi-repo environments. |
| **Broad Layering Brief** | Universal configuration layering spanning redlines, permissions, and tools. | Strict fencing: layering restricted to reviewer rosters and models; safety domains remain repo-authoritative. | Preserves repo-level security boundaries; prevents ambient user configuration from bypassing repo safety gates. |
| **Fleet-Model-Sync Brief** | Assumption that missing `{file:...}` targets normalize gracefully to empty string. | Disproved: missing `{file:...}` targets crash OpenCode 1.19.6 config load. Explicit compile-time generation required. | Grounded in runtime probe E0; prevents emitting crashing configuration files. |

---

## 16. Handoff Plan, Slices, and Delivery Gates

```
Phase Overview:
  Slice D (Landed: 20f0793)  --> Docs truth, doctor WARN, guide updates
  Slice M (This Record)      --> Architectural decision record
  Phase E0 (Complete)        --> Observational runtime probe on OpenCode 1.19.6
  Phase H1 (Core Engine)     --> Resolver, ownership classification, dynamic registration
      |--> H1a: Core resolver, pure unit tests, bootstrap inventory ledger
      |--> H1b: Seam render wiring, dynamic agent markdown emission, dry-run integration
  Phase H2 (Integration)     --> Consumer prompt updates, doctor checks, named-ID canary
  Phase H3-Thin (Fleet)      --> Bounded allowlisted runner (gated on H2 acceptance)
  Phase H3-Full (Deferred)   --> Interactive fleet coordination (deferred indefinitely)
```

### Gate Definitions & Handoff Criteria
1. **Gate G1 (H1 Entry $\to$ Completion):**
   - H1 may split into **H1a** (isolated resolver, schema tests, bootstrap inventory ledger in `bootstrap_inventory_test.go`) and **H1b** (seam wiring, agent markdown rendering, `--dry-run` plan emission).
   - *Requirement:* All Go tests (`go test ./...`), `gofmt`, and `make test-js` pass clean.
2. **Gate G2 (H2 Runtime Canary Acceptance):** [Superseded on 2026-11-28; see Section 19.1]
   - H2 must implement the **named-ID runtime canary**: dispatching two project-named reviewer agents sharing a common suffix under OpenCode 1.19.6.
   - *Requirement:* The canary must demonstrate successful parallel dispatch, correct prompt absorption, and independent finding attribution without collision.
3. **Gate G3 (Fleet Delivery Handoff):**
   - The thin fleet runner (H3-thin) is authorized **only if**:
     1. Gate G2 (named-ID runtime canary) is proven and accepted.
     2. The handoff engineering budget is reconciled.
   - If either condition fails, fleet delivery is **deferred**.
4. **Budget Integrity Rule:** [Principle stands; three-handoff count treated as waived on 2026-11-28 pending operator confirmation; see Section 19.2] Engineering handoff budgets must be met by **reducing functional scope**, never by re-labeling or relabeling uncompleted work.

---

## 17. Action Accounting and Limits of Evidence

### Action Accounting Contract
Operational workflows must count discrete operator and agent actions honestly:
1. **Edit Action:** Modifying a configuration file (user or repo layer).
2. **Apply Action:** Running `vh-agent-harness update` (or `make update`) to compile changes into `.opencode/`.
3. **Restart Action:** Terminating and restarting OpenCode processes so the runtime absorbs the updated configuration.
*Note: Config edits do NOT take effect dynamically without Apply and Restart.*

### Limits of Verified Evidence
The following limits of current evidence are explicitly recorded to prevent over-claiming:
1. **Unproven Parent-Model Shift:** Probe E0 observed an unconfigured agent running on the parent session's model. It did *not* prove that dynamically changing the parent session's model mid-flight reliably shifts subagent execution without caching anomalies.
2. **Untested Named-ID Canary:** Dynamic project-named agent IDs have not yet been evaluated in live multi-tier review dispatches.
3. **Handoff Effort Estimates:** Engineering effort estimates for H1, H2, and H3-thin are planning projections, not empirical guarantees.
4. **Parent Model vs. System Default:** Probe E0 did not definitively isolate whether OpenCode defaulted to the parent session's model or to a global fallback provider default configured in `~/.config/opencode/`.
5. **Slice D Verification Status:** The verification of commit `20f0793` currently rests on the author's local pre-commit verification run; no durable cross-environment CI receipt has been archived yet.

### Slice D Verification Receipt (2026-11-27)
- Run on `HEAD` `0f5e0e69bfdde7340c2cb3cd1e50256b705a6231`, tree `58d0e02d9c5bfd652c4bf0e2fb4dd77f9a2aa9d5`. `20f0793` (tree `1c83f72a8e3a5c3e72de2f77782f469c23763933`) is an ancestor; the only differing paths are two documentation files (`docs/planning/backlog.md` and this record). Clean tree before and after. Toolchain: go1.25.0 linux/amd64, Node v26.13.1.
- `gofmt -l .`: exit 0; one gitignored scratch path from another session listed; the tracked Go set is clean. `go vet ./...`: exit 0, no findings. `go test ./... -count=1`: exit 0; 33 `ok`, 1 `[no test files]`, 0 `FAIL`. `make test-js`: exit 0; 331 pass, 0 fail, 1 skipped.
- Caveats: the run was on `HEAD`, which includes the two later documentation files; `go build ./...`, `make build`, and `make update` were not run.
```behavioral-closure
path: repository pre-commit verification for 20f0793 (tracked code tree, identical at HEAD 0f5e0e6, tree 58d0e02d)
verifier: canonical checks gofmt, go vet, go test ./... -count=1, make test-js  # gofmt holds for the tracked .go set only; the raw `gofmt -l .` also listed one gitignored, untracked scratch file outside the assessed tree (section 3.1)
command: go test ./... -count=1
result: proven
verdict: proven
```

---

## 18. Parked Follow-ups and Remediation Queue

The following items are identified for remediation in Phase H2 or the next documentation slice:

1. **Guide Step Hardcoding (`internal/cli/guide.go:201-207`):**
   The installed-phase guide step hardcodes seats `commit-reviewer-a` through `commit-reviewer-d` and displays unconditionally if review is rendered, even when all selector files are already fully seeded. It must be updated to inspect actual file state and reflect dynamic slot configurations.
2. **Doctor Inactive Seat WARN (`internal/cli/doctor.go:2229-2233`):**
   The `doctor` check surfaces a WARN if `.local/config/agent-model/commit-reviewer-e` is empty, despite seat `e` being disabled by default. It should evaluate active tier membership before naming specific seats.
3. **Inert Subkey Comments (`templates/core/.opencode/config/review-tiers.json:68, 76, 82`):**
   Comments describing `class_ownership`, `quorum`, and `escalation` should be streamlined or relocated to historical design documentation.
4. **Reference Loader Docstring (`templates/core/.opencode/sys-scripts/tier_cascade.py:180-184`):**
   The docstring for `PanelConfig` explicitly mentions omitting `class_ownership` and `quorum`, but omits mentioning `escalation`.
5. **Dry-Run Documentation Qualification (`README.md:137-139`):**
   Lines 137–139 describe `--dry-run` printing the full plan (including "seed") without qualifying that post-apply seeds sit outside the ownership lattice and are omitted from dry-run output (as properly documented in `README.agent.md`).
6. **Prefix-Only Selector Filtering (`internal/cli/doctor.go:2250-2258`):**
   `reviewerLeafSelectors` filters files using `strings.CutPrefix(rel, reviewerLeafModelPrefix)`. It should be tightened to validate against the declared active roster rather than relying on path prefix heuristics alone.

---

## 19. Amendments (2026-11-28)

This section gathers amendments and working-basis updates following the landing of Handoff H1 (`b9c23b0`) `[re-derived]`, the operator's instruction on 2026-11-28, and the landing of Handoff H2 Core (`9dfe70f`) `[re-derived]`. It explicitly distinguishes three categories of material:
- **Direct operator instruction:** The verbatim instruction "there is auto gate, just do it" `[re-derived]`, and the Docker auto-gate ruling it contains (the repository's auto gate handles permission prompts for the canary's container commands).
- **Coordinator's reading (working basis):** The coordinator's reading of that instruction, open to explicit operator confirmation or rejection (the amended Gate G2 text retained as the working basis; the five-slice delivery order; the waiver of the three-handoff count constraint).
- **Landed facts:** Records of implemented semantics, file lists, and anchor clarifications grounded in landed commits (`b9c23b0`, `9dfe70f`) `[re-derived]`.

In accordance with preservation rules, original wording in earlier sections is kept and marked superseded or updated as working basis; no `lean` architectural statuses are upgraded prematurely (Decision 7's runtime acceptance remains outstanding until the canary; Decision 9 remains `lean`).

### 19.1 Gate G2: Amended Text & Working Basis
On 2026-11-28, the operator's instruction was, verbatim, "there is auto gate, just do it" (recorded in checkpoint `2026-11-28T14-10-10-operator-rulings-h2.md`), given in reply to a coordinator message that proposed the amended gate text and a slice order. The direct operator ruling is that the repo's auto gate handles permission prompts for the canary's Docker commands. Acceptance of the amended Gate G2 text proposed by the architectural debate is the coordinator's reading of that instruction, not words the operator used; it remains open to explicit operator confirmation or rejection. The amended text is retained as the working basis:

- **Original Gate G2 Text (Section 16.2, superseded as working basis on 2026-11-28):**
  > "H2 must implement the named-ID runtime canary: dispatching two project-named reviewer agents sharing a common suffix under OpenCode 1.19.6. Requirement: The canary must demonstrate successful parallel dispatch, correct prompt absorption, and independent finding attribution without collision."
- **Amended Gate G2 Text (Working Basis):**
  > "On verified OpenCode v1.19.6, a rendered fixture using a scripted model must complete two same-suffix named-seat tasks, with overlapping execution and collision-free full-ID attribution. Cross-check prompt markers and actual seat models, including parent-model fallback, against runtime exports and mock requests; reject an unregistered seat. Retain revision-bound receipts labelled \"scripted model, real runtime\". Semantic prompt absorption, autonomous orchestration and review quality remain unproven."
- **Limits of Scripted-Model Verification:**
  Under the scripted-model container canary, the following properties remain explicitly **not-demonstrable**:
  1. *Review quality* (scripted mocks emit deterministic canned responses, not genuine evaluations).
  2. *Real-model orchestration* (real LLM token absorption and reasoning dynamics remain unexercised).
  3. *TUI parity* (headless `opencode run` does not prove terminal UI interaction).
  4. *Fleet behavior* (single fixture run does not demonstrate multi-repository fleet properties).
  5. *Installed-binary identity* (unless an explicit installed-binary verification run is retained).

### 19.2 Handoff Budget & Slice Sequence
On 2026-11-28, following the operator's verbatim instruction ("there is auto gate, just do it") in reply to the coordinator's proposed slice sequence and budget order, the waiver of the three-handoff count constraint is the coordinator's reading of that instruction, not words the operator used; it remains open to explicit operator confirmation or rejection. The earlier budget statement in Section 16 ("Gate G3 requires the handoff engineering budget is reconciled") and the strict 3-handoff limit are superseded as the working basis.

The actual delivery sequence proceeds across five discrete slices as the working basis:
1. **H1 (Core Engine):** Landed in `b9c23b03a5c9477ee97eda7a843467fff6100afc` (`b9c23b0`) on 2026-11-27 `[re-derived]`. Implemented the core resolver, ownership classes, dynamic registration, and bootstrap ledger.
2. **H2 Core (Consumers & Attribution):** Landed in `9dfe70f366d3d637a7bda55887521e7292c9fe82` (`9dfe70f`) on 2026-11-28 `[re-derived]`. Realigned orchestrator prompt and reference cascade loader, removed suffix-uniqueness gate, activated full-ID attribution, enabled live fallback with by-seat disclosure, and updated result-key formats.
3. **H2 Diagnostics and Docs:** In flight `[reported]`. Updates `doctor` (provenance and drift classification), `guide`, examples, README, core documentation, decision record amendments, and checkpoint addenda.
4. **H2 Canary:** Pending `[reported]`. Pinned OpenCode v1.19.6 container running scripted mock model to satisfy amended Gate G2.
5. **H3 Thin Fleet Runner:** Pending `[reported]`. Bounded allowlisted existing-update runner, gated on single-repo named-ID runtime acceptance under Gate G2.

### 19.3 Decision 2.2: Shared Leaf Prompt via Injected Agent Blocks
Original Decision 2.2 stated that each declared seat compiles into a distinct agent declaration file (e.g., `.opencode/agents/commit-reviewer-<slot>.md`). That formulation is **superseded**:
- *(Superseded on 2026-12-02 by H2 Fixes `f9d1686`; see Section 20.1)* Declared project-named reviewer seats share the managed leaf prompt (`.opencode/agents/commit-reviewer-a.md`).
- *(Superseded on 2026-12-02 by H2 Fixes `f9d1686`; see Section 20.1)* Registration occurs via an injected agent block in `opencode.jsonc` per declared seat, specifying its name, description, model, and pointer to `commit-reviewer-a.md`.
- **Current detail (2026-12-02):** Declared seats reference the generated body-only prompt `.opencode/config/commit-reviewer-leaf-prompt.md` (derived from the live leaf prompt with YAML frontmatter stripped), not `.opencode/agents/commit-reviewer-a.md` directly; see Section 20.1.
- No per-slot agent markdown files are emitted on disk.

### 19.4 Decision 4.3: Fail-Closed `null` Rejection & Narrower Reset Target
Original Decision 4.3 stated that "`null` indicates omission or unset" and that `@reset` reverts a key back to the "platform shipped default". That formulation is **partially superseded**:
1. **Fail-Closed `null` Rejection:** `null` is rejected at the value level and at document root during configuration parsing. It is never treated as omission, unset, or a reset marker.
2. **Narrower Model Reset Target:** Specifying `@reset` (or `{"$reset": "shipped"}`) for `model` evaluates to the seat's legacy selector file (`.local/config/agent-model/<id>`) when that file is present and non-empty; otherwise it evaluates to unresolved. This target is narrower than the generic "platform shipped default" and exactly matches the pre-compiler shipped binding.
3. **Layer Discard on Reset:** An explicit reset declaration at one configuration layer completely discards every lower layer's declaration of that key.

### 19.5 Decision 8.1: Hard Errors on Mode / Capability Mismatches
Original Decision 8.1 described repository activation modes. The enforcement rules are clarified as follows:
- `review_roster.mode: disabled` means the review-roster compiler is completely off.
- Specifying `mode: inherit` or `mode: repo-only` without selecting capability `core/review-roster` in `.vh-agent-harness/vh-harness-profile.yml` is a **hard validation error** (fail-closed).
- Specifying `mode: disabled` while `core/review-roster` is selected is likewise a **hard validation error**.
- Neither case is silently bypassed or ignored.

### 19.6 Decision 8.3: Implemented Model Resolution Chain
The theoretical 6-stage chain in original Decision 8.3 is amended to reflect the actual implementation:
- **Implemented Precedence Chain:**
  $$\text{Repo Value} \longrightarrow \text{Repo Reset} \longrightarrow \text{Legacy Selector} \longrightarrow \text{User Value} \longrightarrow \text{User Reset} \longrightarrow \text{Unresolved}$$
- **Unimplemented Stages:** The "user selector" (`~/.config/vh-agent-harness/agent-model/<id>`) and "user default" stages are **not implemented** in the Go resolver.

### 19.7 User-Layer Literals in Committed Outputs (Debate B1 / B5 Resolution)
Following the debate's B1 and B5 resolutions:
- Model strings declared in the operator's workstation configuration (`~/.config/vh-agent-harness/review-roster.json`) compile verbatim into two committed repository files: `opencode.jsonc` (reviewer agent blocks) and `.opencode/config/effective-review-roster.json`.
- When multiple operators collaborate on a repository, user-level literals can produce configuration diffs across workstations. Repositories intended for multi-operator or shared use should configure `review_roster.mode: repo-only`.
- `doctor` inspects and explains the provenance of compiled models without suppressing real git drift (B5).

### 19.8 H1 File List Correction
The initial planning projection in Section 16 suggested H1 would touch `internal/permconfig/{emit,tables}.go` and `templates/core/opencode.jsonc.tmpl`. As verified in landed commit `b9c23b0` (27 files touched), dynamic agent registration was implemented cleanly via the seam without modifying those files.

### 19.9 Anchor Clarification
The line-number citation `README.agent.md:278` in Section 2.4 (item 4) has been replaced with the stable section heading: `README.agent.md` section "Commit-reviewer panel: bounded-B roster (5 shipped seats)" (specifically under "Roster source").

### 19.10 Landed Status of H2 Core (`9dfe70f`)
H2 Core landed on 2026-11-28 in commit `9dfe70f366d3d637a7bda55887521e7292c9fe82` (`[re-derived]`):
- Both the live orchestrator prompt (`commit-reviewer.md`) and the reference cascade loader (`tier_cascade.py`) read from `.opencode/config/effective-review-roster.json`.
- Finding attribution is keyed by full agent ID (`tier{N}_commit-reviewer-<slot>`).
- The N10 last-segment suffix-uniqueness gate is removed.
- Session-model fallback is active with explicit per-seat disclosure in review logs.
- Result-key formatting changed for all installations: `tier1_b` became `tier1_commit-reviewer-b`; lightweight results retain the result key with the full ID recorded in the `leaf` field.
- **Authority Note:** Decision 7's runtime acceptance remains outstanding until the Gate G2 canary executes; Decision 9 remains `lean`. Neither `lean` status is upgraded.

### 19.11 Release Notes Owed & Parked Quirks
*(Extended on 2026-12-02 with H2 adopter-impact items; see Section 20.3.)*
- **Release Notes Owed (for Release Lane):**
  1. *Fallback Capability Live:* Greenfield full installations carry `core/review-session-model-fallback`. It was inert in H1; post-H2 core, unresolved seats inherit the session model with explicit disclosure.
  2. *Result-Key Format:* Review results now key on full agent IDs (`tier1_commit-reviewer-b` rather than `tier1_b`). Lightweight picks retain the tier key while naming the full ID in `leaf`.
  3. *Fail-Closed Profile Errors:* Unreadable or malformed profiles fail `update` with explicit path diagnostics rather than degrading silently.
  4. *Deselection Requirement:* Deselecting the roster compiler requires two distinct edits: removing capability `core/review-roster` and updating or removing the `review_roster:` mode block.
- **Parked Harness Quirk:**
  - A profile that drops seeded `features:` keys renders one generation behind during `update`, leaving `opencode.jsonc` drifted until a second `update` is executed.

### 19.12 Verification Table

| Claim | Verifying command/output | Verified | Evidence Tier |
|---|---|---|---|
| Commit `b9c23b0` (H1) is reachable from `main` | `git merge-base --is-ancestor b9c23b03a5c9477ee97eda7a843467fff6100afc main` → exit 0 | yes | `[re-derived]` |
| Commit `9dfe70f` (H2 core) is reachable from `main` | `git merge-base --is-ancestor 9dfe70f366d3d637a7bda55887521e7292c9fe82 main` → exit 0 | yes | `[re-derived]` |
| Operator issued "there is auto gate, just do it" | `.opencode/state/sessions/config-minimal/memory/checkpoints/2026-11-28T14-10-10-operator-rulings-h2.md:20` | yes | `[re-derived]` |
| Amended Gate G2 text matches debate proposal | Checkpoint `2026-11-28T14-10-10-operator-rulings-h2.md:27-29` | yes | `[re-derived]` |
| H1 touched 27 files without `permconfig` or `opencode.jsonc.tmpl` | `git show --stat b9c23b0` | yes | `[re-derived]` |
| H2 core touched 22 files with full-ID attribution and roster consumption | `git show --stat 9dfe70f` | yes | `[re-derived]` |
| `README.agent.md` section anchor confirmed | `README.agent.md` section "Commit-reviewer panel: bounded-B roster (5 shipped seats)" | yes | `[re-derived]` |
| Decision 7 and 9 statuses remain `lean` | Preserved in frontmatter and Section 0 | yes | `[re-derived]` |

---

## 20. Amendments (2026-12-02 — Handoff H2 Landed)

This section records the completion of Handoff H2 across four landed commits on `main` (`9dfe70f`, `9d07550`, `f395762`, `f9d1686`) `[re-derived]`, updates Decision 2.2's prompt-reference detail, summarizes Gate G2 status, and appends H2 adopter-impact release notes. Earlier text is preserved; **no architectural `lean` status is upgraded** (Decisions 7 and 9 remain `lean`).

### 20.1 Decision 2.2 Detail: Generated Body-Only Leaf Prompt (Supersedes §19.3 Direct Pointer)
The H2 canary exposed that OpenCode loads a shipped agent file from its body only, whereas `{file:...}` prompt substitution in a JSONC agent block injects the raw file including YAML frontmatter `[reported]`. In H2 Fixes (`f9d1686`) `[re-derived]`:
- Declared reviewer seats in `opencode.jsonc` reference the generated body-only prompt `.opencode/config/commit-reviewer-leaf-prompt.md` — derived from the live leaf prompt (`.opencode/agents/commit-reviewer-a.md`, honoring preserved consumer edits) with its YAML frontmatter removed — **not** `.opencode/agents/commit-reviewer-a.md` directly.
- The generated copy is **never deleted automatically** (not by `update` when no seat is declared, and not by `uninstall` even with `--force`): dormant retention preserves the file and carries its origin-hash record forward, re-declaration refreshes it from the live leaf prompt, and manual removal remains the operator's action once no preserved config references it `[reported]`.
- The earlier wording in Section 19.3 naming `.opencode/agents/commit-reviewer-a.md` as the direct target of declared agent blocks is marked superseded on 2026-12-02.

### 20.2 Landed Status of Handoff H2 & Gate G2 Status
All four H2 slices are landed and verified reachable on `main` (`git merge-base --is-ancestor <sha> main`, exit 0) `[re-derived]`; full durable receipts and verbatim `behavioral-closure` fences are recorded in `docs/checkpoints/2026-12-02-h2-landed.md`:
1. **H2 Core (`9dfe70f`, `9dfe70f366d3d637a7bda55887521e7292c9fe82`):** `feat(review): consume compiled rosters with full-ID attribution` (22 files, +3575/−674) `[re-derived]`.
2. **H2 Diagnostics (`9d07550`, `9d075505176bf1ad2a0b2c6b4e44703e59c22bf6`):** `feat(review): explain roster state in doctor and guide` (26 files, +11529/−190) `[re-derived]`.
3. **H2 Canary (`f395762`, `f3957620047a53fd267d64a32d0ffc744aaf864b`):** `test(review): add a scripted-model runtime roster canary` (6 files, +2984/−16) `[re-derived]`.
4. **H2 Fixes (`f9d1686`, `f9d16869795e85b618eeffc2144f8ffae675fb16`):** `fix(review): give declared seats a body-only leaf prompt` (33 files, +8525/−645) `[re-derived]`.

**Gate G2 status (evidence label: scripted model, real runtime)** `[reported]`:
- **Binding run for final tree:** `20261202T220013Z-1486984` (`make test-e2e-review-roster`, OpenCode `v1.19.6`, binary sha256 `fad01da0818e3b89aaa03abd70a5b14c75666f018a71c0eee7febb4396dd6a8f`, image `sha256:8bebc9fc887703e0d0da20c253795ad1e7a77e0060a1138a87e8ace423e1036d`, zero paid model calls) — **31/31 required checks proven** (**scripted model, real runtime**).
- **Mechanics proven (scripted model, real runtime, headless runs):** full-ID dispatch of two same-suffix declared seats; per-seat models; the unresolved seat running on the calling session's model rather than the configured default; prompt delivery without raw YAML frontmatter and non-colliding attribution; overlapping dispatch; an unregistered seat refused independently by `doctor` and by the runtime; a corrupted roster refused before any leaf dispatch; dormant retention of `.opencode/config/commit-reviewer-leaf-prompt.md` and refresh after re-declaration.
- **NOT demonstrated (remain unproven):** a real model's refusal (`N2-label`), inherited-model disclosure in the orchestrator's own output (`N3`, Decision 7.2), semantic prompt absorption, autonomous orchestration, review quality, and TUI, resume, and server modes.
- **Authority & status preservation:** The amended Gate G2 text (Section 19.1) — and the waiver of the three-handoff count (Section 19.2) — remain the **coordinator's reading** of the operator's 2026-11-28 instruction, open to explicit operator confirmation or rejection. Neither Decision 7 nor Decision 9 is upgraded from `lean`.

### 20.3 Release Notes Owed — Adopter Impact Additions (Extends §19.11)
For installs that never opted into `core/review-roster`, rendering is unchanged (no compiled artifact and no generated leaf prompt). The following adopter-visible changes from H2 are owed to the release notes alongside Section 19.11 items 1–4:
5. *Non-Regular Entry Refusals on Every Managed Path (`f9d1686`):* `accept-platform` refuses non-regular entries (symlinks, directories, FIFOs, sockets) in every form (named path, `--all`, `--stale-only`, `--dry-run`) and writes with `O_NOFOLLOW` where supported. `update` and `install` refuse non-regular destinations before any write (`update --dry-run` previews the refusal).
6. *Symlinked-Parent Refusal (`f9d1686`):* `update` and `install` refuse before any write when a staged path's parent directory below the target root is a symbolic link.
7. *Stat-First Drift Reads & Strict Profile Inspection (`f9d1686`):* Reporting drift readers (`diff`, `preflight`'s drift check, cohort sweep, `doctor`'s `managed-drift`, and `accept-platform --all --stale-only`'s enumeration) inspect managed entries stat-first and report symlinks/non-regular entries instead of following them. `.vh-agent-harness/vh-harness-profile.yml` is inspected before open on strict paths (`update`, `update --dry-run`, `doctor`, `diff`, `accept-platform`) and refused if non-regular.
8. *Uninstall Retention of Generated Leaf Prompt (`f9d1686`):* `uninstall` retains `.opencode/config/commit-reviewer-leaf-prompt.md` (active or dormant, with or without `--force`) and prints a note explaining why and how to remove it by hand.
9. *Confirmed Carry-Forwards from §19.11 (`9dfe70f`):* Result keys in review output use full agent IDs (`tier1_b` → `tier1_commit-reviewer-b`), and unreadable or malformed profiles fail `update` closed instead of degrading silently.

### 20.4 Verification Table

| Claim | Verifying command/output | Verified | Evidence Tier |
|---|---|---|---|
| All four H2 commits (`9dfe70f`, `9d07550`, `f395762`, `f9d1686`) reachable on `main` | `git merge-base --is-ancestor <sha> main` → exit 0 for all four | yes | `[re-derived]` |
| Diffstats of all four commits (22 / 26 / 6 / 33 files) | `git show --stat --format=%H%n%s` for each commit | yes | `[re-derived]` |
| Decision 2.2 now targets `.opencode/config/commit-reviewer-leaf-prompt.md` | `git show f9d1686 -- README.agent.md` + `docs/checkpoints/2026-12-02-h2-landed.md` | yes | `[re-derived]` |
| Gate G2 binding run `20261202T220013Z-1486984` 31/31 (**scripted model, real runtime**) | `tmp/agent-runs/config-minimal/receipts/h2-fixes-verification.md` | yes | `[reported]` |
| Decisions 7 and 9 remain `lean`; amended Gate G2 stays coordinator reading | Frontmatter, Section 0, Section 19.1, Section 20.2 preserved without upgrade | yes | `[re-derived]` |
