# Checkpoint: Review-Roster Compiler Landed (Handoff H1) — 2026-11-27

- **Date:** 2026-11-27
- **Session:** `config-minimal` · **Workstream:** `config-layering`
- **Task type:** docs-only closeout record
- **Status:** Complete for Handoff H1; landing verified and bound to git commit `b9c23b03`
- **Evidence tiers:** Claims marked `[re-derived]` were verified directly in this docs session; claims marked `[reported]` originate from committer, build, or reviewer session evidence.

---

## 1. Landed Commit & Reachability

Commit `b9c23b03a5c9477ee97eda7a843467fff6100afc` landed on branch `main`:

| Property | Value | Evidence Tier |
|---|---|---|
| Commit SHA | `b9c23b03a5c9477ee97eda7a843467fff6100afc` | `[re-derived]` (`git log -1 --format=%H`) |
| Tree SHA | `9f43c52d3e637065756cc804c6e04cbf1745e123` | `[re-derived]` (`git show -s --format=%T b9c23b0`) |
| Parent SHA | `e8f2b1fcb0d2f3906b6925ebd224f89001a84f80` | `[re-derived]` (`git show -s --format=%P b9c23b0`) |
| Path count | 27 paths (13 modified, 14 added) | `[re-derived]` (`git show --stat b9c23b0`) |
| Diffstat | 27 files changed, 5107 insertions(+), 53 deletions(-) | `[re-derived]` (`git show --stat b9c23b0`) |
| Branch reachability | Direct ancestor of `main` (commit is HEAD of `main`) | `[re-derived]` (`git merge-base --is-ancestor b9c23b03 main`) |
| Gate review verdict | `approve` (4 of 4 leaves approved; Spec axis evaluated against task contract) | `[reported]` (committer run) |

Reachability re-derivation command output (`git show --stat --format=%H%n%T%n%P b9c23b0`):
```text
b9c23b03a5c9477ee97eda7a843467fff6100afc
9f43c52d3e637065756cc804c6e04cbf1745e123
e8f2b1fcb0d2f3906b6925ebd224f89001a84f80

 README.agent.md                                    | 201 +++++-
 internal/cli/bootstrap_install_test.go             |   2 +-
 internal/cli/bootstrap_inventory_test.go           |   9 +
 internal/cli/doctor_drift_test.go                  |   2 +-
 internal/cli/install.go                            |   4 +
 internal/cli/roster_config.go                      | 127 ++++
 internal/cli/roster_config_test.go                 | 488 +++++++++++++++
 internal/cli/roster_seam.go                        | 195 ++++++
 internal/cli/roster_seam_test.go                   | 636 +++++++++++++++++++
 internal/cli/seam.go                               | 119 +++-
 internal/cli/update.go                             |   4 +
 internal/resolver/catalog.go                       |  30 +
 internal/resolver/catalog_test.go                  |  60 +-
 internal/resolver/core_outputs_test.go             |  15 +-
 internal/resolver/release_overlay_test.go          |   7 +-
 internal/resolver/roster.go                        | 691 +++++++++++++++++++++
 internal/resolver/roster_artifact.go               | 322 ++++++++++
 internal/resolver/roster_artifact_test.go          | 466 ++++++++++++++
 internal/resolver/roster_base.go                   | 561 +++++++++++++++++
 internal/resolver/roster_compile_test.go           | 373 +++++++++++
 internal/resolver/roster_test.go                   | 326 ++++++++++
 internal/resolver/user_config.go                   | 139 +++++
 internal/resolver/user_config_test.go              | 168 +++++
 internal/schema/harness_profile.go                 |  87 ++-
 .../schema/harness_profile_review_roster_test.go   | 104 ++++
 .../.opencode/config/effective-review-roster.json  |  13 +
 templates/install/full-harness-profile.yml         |  11 +-
 27 files changed, 5107 insertions(+), 53 deletions(-)
```

---

## 2. Architectural Scope: What Handoff H1 Is

Handoff H1 implements the core review-roster compiler and resolver under `internal/resolver/` and its rendering seam under `internal/cli/`. Specifically:

1. **Opt-in Layered Review-Roster Compiler:** A pure resolver evaluating per-key precedence across three layers:
   $$\text{Shipped Base Defaults} \longrightarrow \text{User Configuration } (\sim\text{/.config/vh-agent-harness/}) \longrightarrow \text{Repository Layer } (\text{.opencode/repo-configs/})$$
   - Granular per-key overrides (`active`, `model`, `role`, `lens`, `order`, `alias`).
   - Typed reset mechanism via `@reset` or `{"$reset": "shipped"}` (overrides user layer to restore shipped defaults; `null` is rejected as a reset marker).
   - Deterministic numeric ordering with alphanumeric full agent-ID tie-breaking.
   - Count shorthand (`count: 2..5`) for shipped seats only, mutually exclusive with custom declared slots or explicit active overrides.
   - Dynamic declared slots registering genuine subagents (`commit-reviewer-<slot>`).
   - Suffix fence enforcing unique last ID segments among active seats (e.g. rejecting two active seats ending in `-security`).
2. **Dedicated Generated Artifact:** Emits `.opencode/config/effective-review-roster.json`, owned as `platform_managed`. Empty tiers without active leaves are omitted from serialization.
3. **Dynamic Reviewer Registration:** [Superseded on 2026-12-02 by H2 Fixes `f9d1686`; see Addendum §12.1] Declared seats are registered in `opencode.jsonc` pointing at the shared managed leaf prompt (`.opencode/agents/commit-reviewer-a.md`), with delegate edges from `commit-reviewer`. No duplicate markdown files are written. *(Supersession note: H2 Fixes `f9d1686` derives a body-only copy `.opencode/config/commit-reviewer-leaf-prompt.md` from the live leaf prompt and points declared seats there so raw YAML frontmatter is not delivered; no per-slot agent markdown files are written.)*
4. **Bootstrap Inventory Ledger Decisions:**
   - `core/review-roster` recorded as **default-out** in `internal/cli/bootstrap_inventory_test.go`.
   - `core/review-session-model-fallback` recorded as **default-in** in `internal/cli/bootstrap_inventory_test.go` and added to the frozen full recipe `templates/install/full-harness-profile.yml`.
5. **Per-Repo Activation Mode:** Governed by `review_roster.mode` in `.vh-agent-harness/vh-harness-profile.yml` (`inherit`, `repo-only`, `disabled`).
6. **Dry-Run Preview:** Emits transparent per-key provenance sources (`[shipped]`, `[user]`, `[repo]`, `[default]`) in `vh-agent-harness update --dry-run`.
7. **Fail-Closed Validation:** [Partially superseded / corrected on 2026-11-28; see Addendum §11.1] Strict validation rejecting malformed documents, root `null` documents, unknown keys, unreadable files, or invalid enum modes. *(Correction: at H1 this claim was broader than the truth; a typo'd `review_roster.mode` and a profile read error degraded silently at `update`. Fixed in H2 core `9dfe70f`.)*
8. **Fallback Capability Intent-Only in H1:** Selecting `core/review-session-model-fallback` records selection intent in the artifact and documentation, but introduces **zero binding changes and zero live effect in H1**. Every unresolved seat retains `{file:./.local/config/agent-model/<id>}`.
9. **Consumers Unchanged:** The live orchestrator prompt (`templates/core/.opencode/agents/commit-reviewer.md`) and the reference test cascade (`templates/core/.opencode/sys-scripts/tier_cascade.py`) are strictly out of scope and unchanged in H1; consumer migration takes place in H2.

---

## 3. Review History

The landed slice passed through two independent review stages before admission:

1. **Independent Pre-Review (Slice 1):** Blocked on three contract defects: model reset fall-through, root `null` document crash, and unreadable selector files treated as unset rather than hard failures; all three were fixed.
2. **Commit-Gate Cascade (Slice 2):** Blocked when the initial fallback implementation deleted the `model` key from unresolved seats in `opencode.jsonc` (violating disclosure and causing undisclosed single-model panel dispatch); fixed by preserving the explicit `{file:./.local/config/agent-model/<id>}` selector reference for all unresolved seats regardless of fallback selection.
3. **Commit-Gate Re-Review:** Approved with 4 of 4 leaf reviewers concurring (`approve`), evaluating the Spec axis strictly against `.opencode/state/sessions/config-minimal/memory/task-contract.md`.

---

## 4. Verification Receipt (Transcribed from `tmp/agent-runs/config-minimal/receipts/h1-verification.md`)

### 4.1 Toolchain Versions

- `go version`: `go version go1.25.0 linux/amd64` `[reported]`
- `node --version`: `v26.13.1` `[reported]` (Note: CI tests JS on Node 24.18.0; host version noted).

### 4.2 File Digest Table (27 paths, assessed pre-commit at HEAD `e8f2b1fc`)

Blob digests captured via `git hash-object <path>` before the canonical checks and after them:

| # | St | Path | BEFORE | AFTER | Match | vs previous receipt |
|---|----|------|--------|-------|-------|---------------------|
| 1 | M | `README.agent.md` | `4aea07e124641354388500afce9a68aa650af583` | `4aea07e124641354388500afce9a68aa650af583` | yes | changed |
| 2 | M | `internal/cli/bootstrap_install_test.go` | `3f1f2cc41013668302a796c6754695e47df3cc5b` | `3f1f2cc41013668302a796c6754695e47df3cc5b` | yes | same |
| 3 | M | `internal/cli/bootstrap_inventory_test.go` | `65ffd352fa736c294e41f8ea595752f9068fa26a` | `65ffd352fa736c294e41f8ea595752f9068fa26a` | yes | same |
| 4 | M | `internal/cli/doctor_drift_test.go` | `d1135dd92da98b754cc5233a2cf2e7dc532cad08` | `d1135dd92da98b754cc5233a2cf2e7dc532cad08` | yes | same |
| 5 | M | `internal/cli/install.go` | `4fd13f134292c361f46d106fc868e533cf13bcc5` | `4fd13f134292c361f46d106fc868e533cf13bcc5` | yes | same |
| 6 | ?? | `internal/cli/roster_config.go` | `3628381b46742ddd31132d5f3eb7817625dfb6f1` | `3628381b46742ddd31132d5f3eb7817625dfb6f1` | yes | changed |
| 7 | ?? | `internal/cli/roster_config_test.go` | `793f3ca7fb5948520787ed8d2071251535cb2340` | `793f3ca7fb5948520787ed8d2071251535cb2340` | yes | changed |
| 8 | ?? | `internal/cli/roster_seam.go` | `62c1f337e2b85569ff9adb01dece5c859bbcfe95` | `62c1f337e2b85569ff9adb01dece5c859bbcfe95` | yes | same |
| 9 | ?? | `internal/cli/roster_seam_test.go` | `1fc631e0aade1fbcee42aef22a8a159c78a4c9bb` | `1fc631e0aade1fbcee42aef22a8a159c78a4c9bb` | yes | changed |
| 10 | M | `internal/cli/seam.go` | `3cf3df27f8da8488070011541a58f0b1e83b2309` | `3cf3df27f8da8488070011541a58f0b1e83b2309` | yes | changed |
| 11 | M | `internal/cli/update.go` | `19764e006aa51cedd45245d209fd8f6094f460f8` | `19764e006aa51cedd45245d209fd8f6094f460f8` | yes | same |
| 12 | M | `internal/resolver/catalog.go` | `8233b8b5f17f4f1078df3152db5415b0af3e9bd4` | `8233b8b5f17f4f1078df3152db5415b0af3e9bd4` | yes | changed |
| 13 | M | `internal/resolver/catalog_test.go` | `4e9fa03361b2b728dc88b26958785df9e26ebdd8` | `4e9fa03361b2b728dc88b26958785df9e26ebdd8` | yes | same |
| 14 | M | `internal/resolver/core_outputs_test.go` | `2c8f7f859bf3bfbf5ba332addd7e5a6662f4a483` | `2c8f7f859bf3bfbf5ba332addd7e5a6662f4a483` | yes | same |
| 15 | M | `internal/resolver/release_overlay_test.go` | `00a31b89e33e08b3d1cbe5c84cb063b78e7bb29c` | `00a31b89e33e08b3d1cbe5c84cb063b78e7bb29c` | yes | same |
| 16 | ?? | `internal/resolver/roster.go` | `b29dbb8c6c9964ab55e5474ee1db349e38c6102c` | `b29dbb8c6c9964ab55e5474ee1db349e38c6102c` | yes | changed |
| 17 | ?? | `internal/resolver/roster_artifact.go` | `64a9b6ed1dacebc4051c0f3f87c179fb7592d293` | `64a9b6ed1dacebc4051c0f3f87c179fb7592d293` | yes | changed |
| 18 | ?? | `internal/resolver/roster_artifact_test.go` | `defc33e67b0ba17b70624000cb201db94422dc17` | `defc33e67b0ba17b70624000cb201db94422dc17` | yes | changed |
| 19 | ?? | `internal/resolver/roster_base.go` | `3e316d7c879e72ec48d1d6c9665bb985ae1b8c72` | `3e316d7c879e72ec48d1d6c9665bb985ae1b8c72` | yes | same |
| 20 | ?? | `internal/resolver/roster_compile_test.go` | `80e34e2fcfc04dd44e348486daef319e6f0a2210` | `80e34e2fcfc04dd44e348486daef319e6f0a2210` | yes | same |
| 21 | ?? | `internal/resolver/roster_test.go` | `5dc7bfd3c346504dd9e180d3440ab6d04cb5dbe6` | `5dc7bfd3c346504dd9e180d3440ab6d04cb5dbe6` | yes | same |
| 22 | ?? | `internal/resolver/user_config.go` | `f0ba1e4f916d25a719f1b237b91667c7e9094212` | `f0ba1e4f916d25a719f1b237b91667c7e9094212` | yes | same |
| 23 | ?? | `internal/resolver/user_config_test.go` | `898e43d6ada9e8888e37c19afda61044fe5b7edc` | `898e43d6ada9e8888e37c19afda61044fe5b7edc` | yes | same |
| 24 | M | `internal/schema/harness_profile.go` | `5d7b08cd3cfc3d5d7f0e37ece1dc8c88166b0695` | `5d7b08cd3cfc3d5d7f0e37ece1dc8c88166b0695` | yes | same |
| 25 | ?? | `internal/schema/harness_profile_review_roster_test.go` | `5e73466d4778a78195c80c7ccc3b1356f5466a5e` | `5e73466d4778a78195c80c7ccc3b1356f5466a5e` | yes | same |
| 26 | ?? | `templates/core/.opencode/config/effective-review-roster.json` | `01e56e35a82491e0d0eb7482c9e54c40454dbd84` | `01e56e35a82491e0d0eb7482c9e54c40454dbd84` | yes | same |
| 27 | M | `templates/install/full-harness-profile.yml` | `74e797131c8ea652bad49f75b553e4583b26822c` | `74e797131c8ea652bad49f75b553e4583b26822c` | yes | changed |

27 of 27 digests matched BEFORE == AFTER `[reported]`.

### 4.3 Canonical Checks (B1 Full Verification)

All executed via `vh-agent-harness exec bash -c '…'` `[reported]`:

1. **`gofmt -l` over the slice's 24 `.go` files:** Exit 0, 0.009s, empty output (all 24 clean).
2. **`go vet ./...`:** Exit 0, 0.786s, clean (no output).
3. **`go test ./... -count=1`:** Exit 0, 2m33.367s, 33 `ok`, 0 `FAIL`, 1 `[no test files]` (`cmd/vh-agent-harness`).
4. **`make test-js`:** Exit 0, 21.925s, 332 tests · 331 pass · 0 fail · 1 skipped (pre-existing `pause-new-work.test.js` skip) · 0 cancelled · 0 todo.

### 4.4 Named H1 Targeted Test Runs

Targeted test execution across the four touched packages `[reported]`:

| Test Suite | Package | Top-Level | Subtests | Total PASS | SKIP | FAIL | Exit | Duration |
|---|---|---|---|---|---|---|---|---|
| Resolver | `./internal/resolver` | 44 | 2 | 46 | 0 | 0 | 0 | 0.313s |
| CLI Roster Seam | `./internal/cli` | 16 | 12 | 28 | 0 | 0 | 0 | 6.615s |
| Bootstrap Inventory & Install | `./internal/cli` | 14 | 8 | 22 | 0 | 0 | 0 | 1.953s |
| Harness Profile Schema | `./internal/schema` | 6 | 5 | 11 | 0 | 0 | 0 | 0.191s |
| **Total** | | **80** | **27** | **107** | **0** | **0** | **0** | |

**Mutation Check (Defect Detection Proof):** Re-introducing the deletion of `model` for unresolved seats in `applySeatModel` failed 4 tests across 16 assertion lines (`TestSeamRoster_DeclaredSlotRegistersDynamicAgent`, `TestSeamRoster_ModelBindings`, `TestApplyRosterToConfig_CollisionFailsClosed`, and `TestSeamRoster_RepoModelResetSuppressesUserModel`), confirming test suite sensitivity `[reported]`.

### 4.5 Zero-Config Proof on Current Repository (Capability Unselected)

- `make build`: Exit 0, 0.779s (`bin/vh-agent-harness` generated).
- `./bin/vh-agent-harness update --dry-run`: Exit 0, 0.212s; outcomes: `204 managed-unchanged, 10 project-preserved, 1 armed-merged, 1 armed-noop`. Compiler bypassed, no review roster output.
- `make update`: Exit 0, 0.368s; outcomes: `204 managed-unchanged, 10 project-preserved, 1 armed-merged, 1 armed-noop`.
- Rendered tree diff (`git diff --stat -- .opencode .vh-agent-harness .github`): Empty before, after, and at end.
- `doctor`: Exit 0, 0.538s; `summary: 0 problem(s), 1 warning(s)` (adopter-internal `cohort-links`), `result: HEALTHY`.

### 4.6 Opt-In Proof on Fixtures (`tmp/agent-runs/config-minimal/h1/`)

1. **Dry-Run Inspection (`fixture-a` and `fixture-b`):**
   - Fixture combined content digest (`tree-digest.sh`) was identical before and after: `1ab9144b92e5ab99536f8fa5a0a879550ed799146f8dd5bdf5e0c7e9c5a74803`.
   - `fixture-a` compiled 5 active of 6 registered seats (with declared `sec-audit`); preview printed per-key provenance (`[shipped]`, `[repo]`, `[default]`).
   - `fixture-b` (`count: 2`) compiled 2 active of 5 registered seats (`commit-reviewer-b` and `commit-reviewer-c`).
2. **Live Scratch Applies (`fixture-c` and `fixture-d`):**
   - Unresolved seats keep `{file:./.local/config/agent-model/<id>}` for all seats (6 of 6 in `fixture-c`, 5 of 5 in `fixture-d`).
   - Declared seat `commit-reviewer-sec-audit` selector file is seeded (0 bytes).
   - Empty `premium` tier omitted from generated artifact.
   - Reference loader (`CascadeConfig.from_dict`) accepts `fixture-d` without violations.
   - Reference loader rejects `fixture-c` because declared seat is outside the hardcoded `commit-reviewer-a..e` pool (expected H2 scope).
3. **Legacy Override Warning Text (`internal/cli/seam.go`):** Pinned by `TestSeamRoster_LegacyOverrideWarnsAndIsNeverWritten`: explicitly warns that the legacy override remains the live review input until H2 and instructs operators to keep it in place.
4. **Protected Directories Integrity:** Zero writes to `.opencode/repo-configs`, `.local`, or `$HOME/.config/vh-agent-harness` across the runs.

---

## 5. Success-Report Integrity & Behavioral Closure

- **B1 (Full Verification):** Full canonical check suite (`gofmt`, `go vet`, `go test ./... -count=1`, `make test-js`) executed fresh and exited 0, bound to assessed pre-commit tree.
- **B2 (Clean Transition State):** Assessed state had index empty (`git diff --cached --stat` empty); exactly the 27 paths present; worktree matches reviewed and committed tree `9f43c52d3e637065756cc804c6e04cbf1745e123`.
- **A (Declared-Scope Coverage):** All 27 touched paths accounted for and verified against task contract obligations.

The three behavioral-closure tokens from the receipt are transcribed verbatim below:

```behavioral-closure
verdict: proven
path: repository pre-commit verification of the uncommitted H1 fix-pass-2 slice
verifier: canonical checks gofmt -l, go vet, go test ./... -count=1, make test-js
command: go test ./... -count=1
result: proven
```

```behavioral-closure
verdict: proven
path: opt-in update with core/review-roster and core/review-session-model-fallback selected emits the selector reference for every unresolved seat
verifier: seam tests TestSeamRoster_ModelBindings and TestApplyRosterToConfig_CollisionFailsClosed plus a live update of the built binary on scratch fixture-c inspected with inspect_fixture.py
command: ./bin/vh-agent-harness update --target tmp/agent-runs/config-minimal/h1/fixture-c
result: proven
```

```behavioral-closure
verdict: inconclusive
path: a declared reviewer seat is dispatched by the live commit-reviewer orchestrator in a live opencode session and its findings are attributed by full agent id
verifier: none available in H1 (no seam exercises a live opencode dispatch and the orchestrator does not read the compiled roster yet)
command: not run in this pass (no live opencode dispatch was performed)
result: skipped
```

---

## 6. Open Obligations Carried to Handoff H2

The gate review and pre-review recorded 12 open obligations for Phase H2:

1. **Gate G2 Named-ID Canary:** Live dispatch of a declared seat and full-ID attribution remains unexercised in OpenCode; Gate G2 canary must dispatch two project-named seats sharing a last segment without collision. Do not weaken this gate.
2. **N10 Last-Segment Suffix Gate:** The last-segment uniqueness check on active seats must be lifted in the exact same slice as full-ID attribution.
3. **Reference Loader Pool Expansion:** `tier_cascade.py` must be updated to admit dynamic declared seats beyond the hardcoded pool `commit-reviewer-a..e`.
4. **Stale Artifact on Deselection:** A stale `compiled:true` artifact remains in `.opencode/config/effective-review-roster.json` if `core/review-roster` is deselected after being active.
5. **Managed De-Registration Testing:** Removal of declared slots and corresponding subagent de-registration on `update` requires dedicated testing.
6. **Preview Header Wording:** The preview header currently lacks the "no live consumer" warning note, and labels an inactive seat "refused".
7. **User-Level Selector / Default Chain:** Decision 8.3's full model resolution chain has no user-level selector (`~/.config/vh-agent-harness/agent-model/<id>`) or user-level default implemented in H1.
8. **User-Layer Model Literals in Committed Files:** Model literals from the user layer compile into committed files (`opencode.jsonc`); decide whether to prohibit or accept and document `mode: repo-only` for shared repositories.
9. **Update Error Handling:** A typo in `review_roster.mode` or a profile read error degrades silently to bypass during `update`.
10. **README Nits:** Clean up the `disabled` mode table row, add the note that "an edit without update changes nothing" for selector-bound seats, clarify preview labels, and remove the "Leaf A" frontmatter in the shared prompt.
11. **Documentation Alignment Commit:** Align record-versus-code phrasing across Decisions 2.2, 4.3, 8.1, 8.3, the H1b file list, and the `README.agent.md:278` anchor (shifted to line 290 in H1).
12. **Release Note for Fallback:** Provide an explicit release note because new installations built from the full recipe between H1 and H2 will carry the inert fallback capability.

---

## 7. Process Notes

1. **Reviewer Test Execution Limits:** Two independent reviewer surfaces could not execute shell test commands due to permission layer fences; the structured pre-commit receipt served as the primary verified execution evidence.
2. **Gate Cascade Load-Bearing Role:** The independent pre-review approved a slice that the automated commit gate subsequently blocked (on the fallback deleting `model`), proving that the gate's tiered cascade remains essential defense-in-depth.
3. **Committer Allowlist Restriction:** `git hash-object` is not on the committer tool allowlist; the committer agent bound file bytes using `git ls-tree`.

---

## 8. Findings

- **H1 commit is reachable on `main` and matches recorded tree:** Commit `b9c23b03` is the current HEAD of `main` with parent `e8f2b1fc`, tree `9f43c52d`, and diffstat 27 files changed (+5107/-53). Source=`git log -1`, `git show -s`, `git merge-base`; confidence=high; type=fact `[re-derived]`.
- **Zero-config regression invariant preserved:** Unselected capability produces byte-identical managed files and identical counters (`204 managed-unchanged, 10 project-preserved, 1 armed-merged, 1 armed-noop`). Source=Section 5 of verification receipt; confidence=high; type=fact `[reported]`.
- **Session-model fallback is inert in H1:** Selecting `core/review-session-model-fallback` produces zero byte changes in `opencode.jsonc` and changes no binding. Source=Section 6.3 of verification receipt; confidence=high; type=fact `[reported]`.
- **Reviewer prompt and cascade loader untouched:** No live review consumer reads the generated artifact in H1; legacy override warning accurately reflects that the override remains live review input until H2. Source=`git show --stat b9c23b0`; confidence=high; type=fact `[re-derived]`.

---

## 9. Contradictions

None detected between the code and the architectural decision record for the declared scope of Handoff H1.

Durable nuances between current code and future targets:
1. **Decision 7.2 & 7.5 (Fallback Inheritance & Disclosure):** In H1, no reviewer seat operates under session-model fallback; inheritance and live disclosure are deferred to H2 by design.
2. **Decision 8.3 (Model Precedence Chain):** User-level selectors and user defaults are not yet implemented in H1.
3. **Reference Loader Hardcoded Pool:** `tier_cascade.py` rejects declared slots until updated in H2.
4. **Anchor Drift in Decision Record:** Decision record Section 2.4 cites `README.agent.md:278`; H1 documentation additions shifted this statement to line 290.

---

## 10. Verification

| Claim | Verifying command/output | Verified | Evidence Tier |
|---|---|---|---|
| Commit `b9c23b03` is reachable from `main` | `git merge-base --is-ancestor b9c23b03a5c9477ee97eda7a843467fff6100afc main` → exit 0 | yes | `[re-derived]` |
| Commit metadata matches recorded values | `git show --stat --format=%H%n%T%n%P b9c23b0` → matches `b9c23b03...`, tree `9f43c52d...`, parent `e8f2b1fc...`, 27 files (+5107/-53) | yes | `[re-derived]` |
| Canonical test suite green at pre-commit | `go test ./... -count=1` exit 0 (33 ok, 0 fail); `make test-js` exit 0 (331 pass, 0 fail) | yes | `[reported]` (receipt) |
| Canonical linters green at pre-commit | `gofmt -l` clean (24 files); `go vet ./...` clean | yes | `[reported]` (receipt) |
| 27 file digests stable across check run | Verification receipt Section 1 BEFORE == AFTER table | yes | `[reported]` (receipt) |
| Zero-config counters verified | `204 managed-unchanged, 10 project-preserved, 1 armed-merged, 1 armed-noop` | yes | `[reported]` (receipt) |
| Doctor reports HEALTHY on clean repo | `vh-agent-harness doctor` → 0 problems, 1 warning (cohort-links), HEALTHY | yes | `[reported]` (receipt) |
| Opt-in fixtures compile and retain model references | `fixture-c` and `fixture-d` inspection → all seats retain `{file:...}`, declared selector seeded | yes | `[reported]` (receipt) |
| Protected directories had zero writes | `find .opencode/repo-configs .local "$HOME/.config" -newer ref` → empty | yes | `[reported]` (receipt) |

---

## 11. Addendum (2026-11-28)

- **Date:** 2026-11-28
- **Session:** `config-minimal` · **Workstream:** `config-layering`
- **Context:** Post-landing of Handoff H2 Core (`9dfe70f366d3d637a7bda55887521e7292c9fe82`)
- **Status:** Record amendments and obligation reconciliation

### 11.1 Correction to H1 Validation Scope (Section 2.7)
Section 2.7 claimed fail-closed validation rejecting invalid enum modes and unreadable files. At H1 that statement was broader than the truth:
- A typo'd `review_roster.mode` (e.g. `mode: somtimes`) degraded silently to compiler bypass during `vh-agent-harness update` rather than failing closed.
- A profile read or parse error similarly degraded silently to baseline defaults rather than halting `update`.
- **Correction:** Both failure modes were tightened and fixed in Handoff H2 Core (`9dfe70f`), which introduces explicit fail-closed diagnostics naming the profile path and invalid values.

### 11.2 Reconciliation of H1 Open Obligations (§6)
Following the landing of Handoff H2 Core (`9dfe70f`), the status of the 12 open obligations from Section 6 is updated:

- **Closed by H2 Core (`9dfe70f`):**
  1. *Consumer Migration & Reference Loader Pool Expansion (§6.3, §2.9):* Both `templates/core/.opencode/sys-scripts/tier_cascade.py` and `.opencode/agents/commit-reviewer.md` consume `.opencode/config/effective-review-roster.json` and admit declared reviewer seats beyond `commit-reviewer-a..e`.
  2. *N10 Last-Segment Suffix Gate & Full-ID Attribution (§6.2):* The last-segment uniqueness gate was removed; attribution is strictly by full agent ID in validation notes, merge summaries, and leaf result keys.
  3. *Stale Artifact on Deselection (§6.4):* Deselecting `core/review-roster` resets a stale `compiled: true` artifact in `.opencode/config/effective-review-roster.json` to an uncompiled seed on the next `update`.
  4. *Update Error Handling (§6.9):* Silent degradation on invalid `review_roster.mode` and unreadable/malformed profiles is resolved; `update` fails closed with explicit error messages.
  5. *Managed De-Registration Testing (§6.5):* Dedicated test coverage landed in H2 Core via `TestSeamRoster_DeregistersRemovedDeclaredSeat` in `internal/cli/roster_seam_test.go` `[re-derived]`.

- **Remaining Open Post-H2 Core:**
  1. *Gate G2 Named-ID Canary (§6.1):* [Superseded on 2026-12-02; see Addendum §12.2] Live execution of two same-suffix declared seats under OpenCode 1.19.6 remains pending in the H2 Canary slice. *(Landed in `f395762` and extended in `f9d1686`; mechanics proven under label "scripted model, real runtime"; real-model items remain unproven.)*
  2. *Diagnostics Work (§6.10):* In flight; updating `doctor` (seat/model provenance and drift classification), `guide` instructions, examples, and README nits.
  3. *Preview Header Wording (§6.6):* Clarification of preview header notes and inactive seat labeling.
  4. *Decision 8.3 Stages (§6.7):* User-level selectors (`~/.config/vh-agent-harness/agent-model/<id>`) and user defaults remain unimplemented.
  5. *Record Wording Alignment (§6.11):* Addressed in parallel by the 2026-11-28 amendments to `researches/decisions/2026-11-27-operator-configuration-layering-and-reviewer-roster.md`.
  6. *User-Layer Model Literals in Committed Files (§6.8):* In flight in H2 Diagnostics and Docs (debate B1/B5 settled literals with `mode: repo-only` docs and `doctor` provenance inspection) `[reported]`.
  7. *Release Note for Fallback (§6.12):* Owed to the release lane (recorded in decision record §19.11) and remains pending release publication `[reported]`.

### 11.3 H1 Receipt Digest Matching & Reachability Confirmation
- **Digest Matching:** All 27 file receipt digests recorded in Section 4.2 were matched to the staged blobs by the commit gate before commit admission of `b9c23b0` `[reported]`.
- **Commit Reachability:** Commit `b9c23b03a5c9477ee97eda7a843467fff6100afc` is verified as a direct ancestor of `main` via `git merge-base --is-ancestor b9c23b03a5c9477ee97eda7a843467fff6100afc main` (exit 0) `[re-derived]`.
- **H2 Core Reachability:** Subsequent commit `9dfe70f366d3d637a7bda55887521e7292c9fe82` (H2 core) is likewise verified reachable on `main` via `git merge-base --is-ancestor 9dfe70f366d3d637a7bda55887521e7292c9fe82 main` (exit 0) `[re-derived]`.

### 11.4 Verification Table

| Claim | Verifying command/output | Verified | Evidence Tier |
|---|---|---|---|
| Commit `b9c23b0` (H1) is reachable from `main` | `git merge-base --is-ancestor b9c23b03a5c9477ee97eda7a843467fff6100afc main` → exit 0 | yes | `[re-derived]` |
| Commit `9dfe70f` (H2 core) is reachable from `main` | `git merge-base --is-ancestor 9dfe70f366d3d637a7bda55887521e7292c9fe82 main` → exit 0 | yes | `[re-derived]` |
| Section 2.7 fail-closed validation statement corrected | Text amended in Section 2.7 and detailed in Section 11.1 | yes | `[re-derived]` |
| Closed H1 obligations verified against H2 core commit | `git show --stat 9dfe70f` confirms changes to `commit-reviewer.md`, `tier_cascade.py`, `roster_config.go`, and tests | yes | `[re-derived]` |
| H1 receipt digests matched staged blobs | Commit gate verification run for `b9c23b0` | yes | `[reported]` (gate receipt) |

---

## 12. Addendum (2026-12-02)

- **Date:** 2026-12-02
- **Session:** `config-minimal` · **Workstream:** `config-layering`
- **Context:** Post-landing of H2 Diagnostics (`9d07550`), H2 Canary (`f395762`), and H2 Fixes (`f9d1686`); full closeout recorded in `docs/checkpoints/2026-12-02-h2-landed.md`.
- **Runtime evidence label:** Every runtime claim below is **scripted model, real runtime** (real OpenCode `v1.19.6` container, `--network none`, scripted mock `mock-llm-server.mjs`, zero paid model calls).

### 12.1 Correction to Section 2.3 (Referenced Leaf Prompt File — Line 76)
Section 2.3 (line 76) stated that declared seats in `opencode.jsonc` point at `.opencode/agents/commit-reviewer-a.md` directly. That wording is **marked superseded** on 2026-12-02:
- The H2 canary (`f395762`) exposed that OpenCode delivers the raw file (including YAML frontmatter) for a `{file:}` prompt reference, whereas shipped agent files deliver the body only `[reported]`.
- H2 Fixes (`f9d1686`) derives a single generated body-only copy at `.opencode/config/commit-reviewer-leaf-prompt.md` from the live leaf prompt and points declared seats there (never deleted automatically, including by `uninstall --force`) `[re-derived]`.

### 12.2 Gate G2 Canary Landed & H1 Obligation Reconciliation (Supersedes Line 311)
The Gate G2 canary landed in `f395762` (`test(review): add a scripted-model runtime roster canary`, 24/24 required checks in run `20261129T134145Z-2640682`) and was extended in `f9d1686` (`fix(review): give declared seats a body-only leaf prompt`, 31/31 required checks in final binding run `20261202T220013Z-1486984`, binary sha256 `fad01da0818e3b89aaa03abd70a5b14c75666f018a71c0eee7febb4396dd6a8f`, OpenCode `1.19.6`, zero paid calls) `[reported]`.

**Mechanics proven (scripted model, real runtime, headless runs)** `[reported]`:
- Full-ID dispatch of two same-suffix declared seats (`commit-reviewer-sec-audit`, `commit-reviewer-perf-audit`) with distinct child sessions;
- Per-seat models, and the unresolved seat (`commit-reviewer-a`) running on the calling session's model rather than the configured default;
- Prompt delivery without raw YAML frontmatter, byte-identical normalized system prompt across shipped and declared seats, and collision-free full-ID attribution;
- Overlapping concurrent dispatch;
- Unregistered seat refused independently by `doctor` and by the runtime (`Unknown agent type`);
- Corrupted (membership-inconsistent) roster refused before any leaf dispatch (refusal text scripted);
- Dormant retention of `.opencode/config/commit-reviewer-leaf-prompt.md` and refresh after re-declaration.

**H1 obligations closed by H2 Canary (`f395762`) and H2 Diagnostics/Fixes (`9d07550`, `f9d1686`):**
1. *Live declared-seat dispatch (§5 behavioral-closure crux #3, previously `inconclusive/skipped`):* Closed for runtime mechanics under **scripted model, real runtime** `[reported]`.
2. *Gate G2 named-ID canary (§6.1, §11.2 line 311):* Landed in `f395762` and extended in `f9d1686`; mechanics proven under **scripted model, real runtime** `[reported]`.
3. *Diagnostics, preview wording, user-layer provenance, and README/frontmatter fixes (§6.6, §6.8, §6.10):* Landed in `9d07550` and `f9d1686` `[reported]`.

**Obligations still open:**
1. *Real-model behaviors (NOT demonstrated by scripted-model canary):* a real model's refusal of a corrupted roster (`N2-label`), inherited-model disclosure in the orchestrator's own output (`N3`, Decision 7.2), semantic prompt absorption, autonomous orchestration, review quality, and TUI, resume, and server modes.
2. *Operator confirmation of amended Gate G2:* the amended Gate G2 text (and handoff-count waiver) remain the coordinator's reading in the decision record (§19.1, §20.2), open to explicit operator confirmation or rejection.
3. *Decision 8.3 user-level selectors / user default (§6.7):* remain unimplemented in the Go resolver.
4. *Release note publication (§6.12):* owed to the release lane (decision record §19.11 and §20.3).

### 12.3 Verification Table

| Claim | Verifying command/output | Verified | Evidence Tier |
|---|---|---|---|
| `9d07550` (H2 diagnostics) reachable from `main` | `git merge-base --is-ancestor 9d075505176bf1ad2a0b2c6b4e44703e59c22bf6 main` → exit 0 | yes | `[re-derived]` |
| `f395762` (H2 canary) reachable from `main` | `git merge-base --is-ancestor f3957620047a53fd267d64a32d0ffc744aaf864b main` → exit 0 | yes | `[re-derived]` |
| `f9d1686` (H2 fixes) reachable from `main` | `git merge-base --is-ancestor f9d16869795e85b618eeffc2144f8ffae675fb16 main` → exit 0 | yes | `[re-derived]` |
| Line 76 (`§2.3`) and line 311 (`§11.2`) marked superseded rather than deleted | Verified in place in this file | yes | `[re-derived]` |
| Canary mechanics proven (31/31, run `20261202T220013Z-1486984`, **scripted model, real runtime**) | `tmp/agent-runs/config-minimal/receipts/h2-fixes-verification.md` | yes | `[reported]` |
