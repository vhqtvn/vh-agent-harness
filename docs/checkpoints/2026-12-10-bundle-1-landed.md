# Checkpoint: Follow-Up Bundle 1 Landed — Fleet and Install Accounting — 2026-12-10

- **Session:** `config-minimal` · **Workstream:** `config-layering` `[reported]` (coordinator's brief).
- **Task type:** docs-only closeout record; only this checkpoint is authored, without staging, committing, or changing runtime state `[reported]` (task scope).
- **Status:** bundle 1 landed as `03b8dd0` on `main` `[re-derived]`; the preview-prediction item is **partial by decision**, not fully closed `[reported]`.
- **Date convention:** the filename and workstream label are `2026-12-10` `[reported]`; the commit's committer timestamp is `2026-12-11T12:05:48+07:00` (`2026-12-11T05:05:48Z`) `[re-derived]`. The disposable receipt also dates its final pass 2026-12-11 `[re-derived]`. The filename is retained as requested, not asserted as the commit date.
- **Evidence tiers:** `[re-derived]` means directly checked here from read-only git, source text, or a retained log; reading a log is not re-running its command. `[reported]` means the build receipt, workstream, or coordinator's brief supplies the claim without independent execution here. The copied fences below are wholly `[reported]`, unchanged declarations, not fresh verification or status upgrades.

## 1. Landed Commit and Reachability

| Field | Value | Evidence tier |
|---|---|---|
| Commit | `03b8dd0c099221487457f550377807fcf3eaffa1` | `[re-derived]` |
| Parent | `f7e6bfe7c878f918e86739e9e229a8c726e20fc0` (`f7e6bfe`) | `[re-derived]` |
| Tree | `fa4a02c3bb81459dc3a4c2394bc2f42489dda437` | `[re-derived]` |
| Subject | `fix(fleet): count selector seeds in preview and track recomposition` | `[re-derived]` |
| Diffstat | 10 files, +1086/−38 | `[re-derived]` |
| Reachability | `git merge-base --is-ancestor 03b8dd0 main` → exit 0; ancestor of `main` | `[re-derived]` |
| Gate review | `approve`, four leaves, Spec axis evaluated | `[reported]` (workstream “Bundle 1 landed” and coordinator's brief) |

**Receipt-to-commit binding:** `git ls-tree -r 03b8dd0 -- <the ten paths below>` returns the same ten blob IDs as receipt §2; all ten match `[re-derived]`. The receipt reports digest sets B (after the last edit) and C (after checks) identical `[reported]`. This is an exact-slice binding, not a global clean-tree or release-readiness claim.

| Landed file | Blob ID matching receipt §2 | Evidence tier |
|---|---|---|
| `README.agent.md` | `7b2e28ae5dc852424aed218b553d9f5576e64580` | `[re-derived]` |
| `internal/cli/cohort.go` | `b959bfc3543a6291d650e17092ab8b76c94bf8e7` | `[re-derived]` |
| `internal/cli/fleet.go` | `b37b8535f75757ddad48d42504ad9c4ab2e0a120` | `[re-derived]` |
| `internal/cli/fleet_test.go` | `a61880455041b5642d077c356f93f5cf026a3834` | `[re-derived]` |
| `internal/cli/seam.go` | `d802dd6139e233fbdc1508dbb6b44f5efbbaf40d` | `[re-derived]` |
| `internal/cli/seam_cli_test.go` | `0d44c5136e82c760f30320fbebb6ad3765c084d5` | `[re-derived]` |
| `internal/cli/seam_inventory.go` | `17500487c11ea5b29aedc99f8d7d6d6ed11583c1` | `[re-derived]` |
| `internal/cli/seam_seed_test.go` | `eb028085ac74de4a07be31618de891169fb04a60` | `[re-derived]` |
| `internal/cli/update.go` | `99d4f6579b2112c5bead83135fcff8f4eb23992f` | `[re-derived]` |
| `internal/cli/update_inputs_test.go` | `3f595ebb35ab1af94888a26642ebf7df8670eb1d` | `[re-derived]` |

## 2. What Landed

The triage's **“fleet and install accounting”** bundle delivered the following; runtime outcomes here are from the receipt, not re-executed in this docs session `[reported]`:

1. **F06 — fleet `incomplete`:** a root-command test covers incomplete generation, reason and summary accounting, actual-byte restart accounting, keep-going versus fail-fast, a silent non-zero exit, and unchanged prior lineage `[reported]`.
2. **F07 — install incomplete apply:** a test drives `runInstall`, the root command's `RunE` body, directly (not install flag parsing). It checks the partial-write contract for any uid: incomplete diagnostic, non-silent error, landed writes retained, no lineage or rendered-outputs manifest. The fault is injected after preflight rather than relying on filesystem permissions `[reported]`.
3. **F09 — recomposition accounting:** `AGENTS.md` is tracked exactly when `agentsMdWillBeComposed` says the composer would write it, including a mission source that is a symbolic link to a regular file; compose and recompose count as `updated` `[reported]`.
4. **F10 — refusal coupling:** `cohortWouldRefuseHeadline` is one constant shared by the cohort diagnostic writer and fleet preview classification, rather than independently maintained wording `[reported]`.
5. **F08 — selector seeds only:** `fleet preview` counts the agent-model selectors `fleet apply` would seed alongside the writes the seam's dry-run reports; it still writes nothing persistent. It uses the planned `opencode.jsonc` when available, otherwise the live regular file, and the seeder's admitted-reference rule `[reported]`. The staged-config read failure remains a follow-up (§6), not an unconditional prediction guarantee.

## 3. Partial by Decision: Remove the Fuller Prediction

**“Preview restart hint narrower than apply” closes for selector seeds only** `[reported]`. A fuller prediction of composed `AGENTS.md`, context documents, and a missing run-shape seed was built and removed after seven review findings `[reported]`. Those findings exposed filesystem aliases or ordering effects the prediction did not model: path spelling with `./`; write order between post-apply steps; an override target through a symbolic link; a composer input through a symbolic link; and a hard-linked target and managed file sharing one inode `[reported]` (categories, not a claim of seven distinct categories).

**Decision and lesson:** when a guarantee must enumerate filesystem aliases to hold, remove the surface rather than extend the enumeration — the same lesson as the leaf-prompt brief and the `--report` removal `[reported]` (coordinator's brief). The narrower selector accounting landed; the broader guarantee did not. The removed “undetermined” preview class is not promised `[reported]` (receipt §7).

**Documented limit**, quoted from `README.agent.md:2733-2736` with line wrapping joined `[re-derived]`:

> `fleet preview` does NOT predict what the update writes after the seam apply by its own rule — the composed `AGENTS.md`, the context documents under `.vh-agent-harness/docs/`, a missing run-shape file — because their bytes are derived only by the live run.

The README states that a referenced recomposition/context document can preview `restart=no` yet apply `restart=required`, and, without a seam write, preview `unchanged` yet apply `updated`; only apply decides from actual byte changes `[re-derived]` (`README.agent.md:2736-2742`, `:2858-2864`). This is a documented limit, not a regression test demanding agreement for those families.

## 4. Error-Path Change Not Stated in the Commit Message

For a **symlinked mission source with a non-regular `AGENTS.md` destination**, destination preflight now refuses the whole update where it previously composed with a warning `[reported]` (workstream “Bundle 1 landed” and coordinator's brief). The commit message describes tracking symlinked mission sources but does not state this error-path change `[re-derived]` (message read). Success-path compatibility is narrower: the retained A/B observes byte-identical output, exit status, and resulting trees across **17 pairs plus an old-against-itself control**, not every possible filesystem state `[re-derived]` (log read); the run itself is `[reported]`.

## 5. Durable Verification Receipt

Source: `tmp/agent-runs/config-minimal/receipts/bundle-1-verification.md`, corrected by the coordinator's brief and the workstream's landed section `[reported]`. All log names below are relative to `tmp/agent-runs/config-minimal/bundle-1/`. No build, test suite, A/B, dry-run, or doctor command was re-executed here.

### 5.1 Commands, Outcomes, and Evidence Ceiling

| Command / retained invocation | Exit | Summary | Evidence tier |
|---|---|---|---|
| `gofmt -l` over the nine Go files (`vh-agent-harness exec bash tmp/agent-runs/config-minimal/bundle-1/final-narrow.sh`) | 0 | No output reported; no kept log | `[reported]` |
| `go vet ./...` (same wrapper) | 0 | No output reported; no kept log | `[reported]` |
| `go test ./... -count=1` (`vh-agent-harness exec bash tmp/agent-runs/config-minimal/bundle-1/t.sh ./... -count=1`) | 0 `[reported]` | **33 packages `ok`, 2 with no test files**; `internal/cli` 339.867s; `test-narrow-full.log` | `[re-derived]` counts/output; final-edit ordering `[reported]` |
| `make test-js` (`vh-agent-harness exec bash tmp/agent-runs/config-minimal/bundle-1/js.sh`) | 0 | 393 total: 392 pass / 0 fail / 1 pre-existing skip; `test-js-narrow.log` | `[reported]` |
| Targeted nine-test `-v` run (`narrow-targeted.sh`) | 0 | Nine top-level PASS reported, but **predates the last edits** to `fleet.go`, `update.go`, and `README.agent.md`; not final-tree evidence | `[reported]` |
| `vh-agent-harness exec bash tmp/agent-runs/config-minimal/bundle-1/ab2-log.sh bin-pre bin-narrow` | 0 | 17 pairs plus control identical in output, exit and trees; all eight dry-run pairs unchanged; `ab-bin-pre-vs-bin-narrow.log` | `[re-derived]` log content; execution `[reported]` |
| `vh-agent-harness exec bash tmp/agent-runs/config-minimal/bundle-1/demo6-log.sh bin-postfix5 bin-narrow` | 0 | Hard-link and regular-file context-document examples demonstrate the removed prediction's limit; previews leave trees unchanged | `[reported]` |
| `vh-agent-harness exec make build` (also `build-pinned.sh bin-narrow`) | 0 / 0 | Built zero-config and pinned A/B binaries from assessed slice | `[reported]` |
| `./bin/vh-agent-harness update --dry-run` (via `vh-agent-harness exec bash tmp/agent-runs/config-minimal/bundle-1/zero-config.sh`) | 0 | `205 managed-unchanged, 10 project-preserved, 1 armed-merged, 1 armed-noop`; no delta | `[reported]` |
| `./bin/vh-agent-harness doctor` (same zero-config wrapper) | 0 | HEALTHY; 0 problems, 1 standing `cohort-links` warning | `[reported]` |

**Final-tree basis:** cite the full-suite log, which post-dates the last edit, not `targeted.log` `[reported]`. The 35-line full-suite log has 33 `ok` lines and two `? ... [no test files]` lines: `cmd/vh-agent-harness` and `tmp/agent-runs/shell-guard-study` `[re-derived]`. The latter is incidental scratch package discovery, not an extra package that passed tests.

**Binding and scope:** the assessed state is parent `f7e6bfe` plus the ten receipt blobs matched to landed commit `03b8dd0` in §1 `[re-derived]`. The pinned pre-bundle binary is sha256 `779f34f05efa0628ff2fe4e9c7c15733b746143a7add33af7101b49881c8ce3b`; narrowed binary `46bde1bcf20f7d9a9ea0fda179ce841d5c9807ecb7297cdf4174eca064a150d4` `[reported]`. A/B and test fixtures were scratch fixtures with isolated user configuration; no real fleet-scale verification is claimed `[reported]`. Full Go verification is recorded separately from targeted tests; the canonical full set is **not independently re-verified here**, especially the unlogged formatting/vet checks. Exact-slice blob binding does not assert global cleanliness `[re-derived]`/`[reported]` as distinguished above.

### 5.2 Behavioral-Closure Fences (Verbatim)

All six fences are copied verbatim from receipt §6 and retain its statuses `[reported]`. Their references to the targeted run are historical, **not final-tree proof**; the full-suite receipt above is the final-tree test basis `[reported]`. These consistency declarations do not upgrade reported execution to a fresh observation.

```behavioral-closure
verdict: proven
path: the incomplete outcome through the root command — a live fleet apply whose generation was not fully applied reports status=incomplete with its reason line, restart decided by the bytes that really changed, incomplete=1 in the summary, --keep-going continues and --fail-fast stops, a silent non-zero exit, and the prior lineage byte-identical (F06, unchanged by this pass)
verifier: [Go test] TestFleet_Apply_IncompleteGeneration_IsReportedThroughTheRootCommand — 3 subtests through rootCmd ("real writes landed", "nothing else changed", "--fail-fast stops at the incomplete repository"), PASS in the targeted -v run and in the full run
command: vh-agent-harness exec bash tmp/agent-runs/config-minimal/bundle-1/narrow-targeted.sh ; vh-agent-harness exec bash tmp/agent-runs/config-minimal/bundle-1/t.sh ./... -count=1
result: proven
```

```behavioral-closure
verdict: proven
path: the install incomplete-apply branch — a live install whose generation was not fully applied prints the incomplete line, returns a non-silent error, keeps every write that landed, and records no lineage and no rendered-outputs manifest (F07, unchanged by this pass)
verifier: [Go test] TestSeamInstall_IncompleteApply_ReportsPartialStateAndKeepsTheLandedWrites — greenfield t.TempDir(), fault planted through seamApplyFaultHook after every preflight; it drives runInstall, the root command's own RunE body, directly — the root command's flag parsing is not exercised for install in this test
command: vh-agent-harness exec bash tmp/agent-runs/config-minimal/bundle-1/narrow-targeted.sh ; vh-agent-harness exec bash tmp/agent-runs/config-minimal/bundle-1/t.sh ./... -count=1
result: proven
```

```behavioral-closure
verdict: proven
path: AGENTS.md is tracked exactly when the composer would write it — the tracking condition is agentsMdWillBeComposed, so a mission source that is a symbolic link to a regular file has its composed and its recomposed AGENTS.md counted and the apply reports updated (F09). `fleet preview` is not part of this claim: it no longer predicts the composition
verifier: [Go test] TestFleet_Apply_SymlinkedMissionSource_TracksComposedAgentsMd (fleet apply through rootCmd: AGENTS.md listed among the post-apply paths; first compose updated restart=no; after the edit through the real file apply updated restart=no with no restart guidance; AGENTS.md recomposed from the second revision) and TestUpdatePostApplyPaths_AgentsMdCondition_FollowsTheComposer (each row agrees with agentsMdWillBeComposed), both PASS
command: vh-agent-harness exec bash tmp/agent-runs/config-minimal/bundle-1/narrow-targeted.sh ; vh-agent-harness exec bash tmp/agent-runs/config-minimal/bundle-1/t.sh ./... -count=1
result: proven
```

```behavioral-closure
verdict: proven
path: fleet preview accounts for the agent-model selectors apply would seed, and writes nothing — an up-to-date repository with one referenced selector missing previews status=would-change restart=likely and applies updated restart=required naming the selector; the selectors are read from the config the update will leave behind (the planned one when the plan rewrites opencode.jsonc, else the live regular file), a refused reference is never read, and every preview leaves the tree byte-identical (the safe part of F08; the scope is the selectors and the seam's reported writes ONLY — see §7)
verifier: [Go test] TestFleet_Preview_MissingSelector_AgreesWithApply, TestFleet_PreviewAndApply_AgreeOnSelectorSeeds (3 rows: selector only, managed only, steady; tree digest identical across every preview, no restart guidance on a preview), TestUpdateDryRun_Selectors_MirrorTheSeeder (under bounded: the sentinel outside the repository untouched, two pipes still pipes, nothing created) and TestUpdateDryRun_SelectorsFollowThePlannedConfig (the dry-run lists the selectors of the PLANNED config, writes nothing, and the live run seeds exactly them), all PASS + [A/B] the 8 dry-run pairs left both trees byte-unchanged + [demo] H1 and H2 ("both previews left the tree unchanged") + [CLI] the zero-config dry-run reported no write
command: vh-agent-harness exec bash tmp/agent-runs/config-minimal/bundle-1/narrow-targeted.sh ; vh-agent-harness exec bash tmp/agent-runs/config-minimal/bundle-1/ab2-log.sh bin-pre bin-narrow ; vh-agent-harness exec bash tmp/agent-runs/config-minimal/bundle-1/demo6-log.sh bin-postfix5 bin-narrow
result: proven
```

```behavioral-closure
verdict: proven
path: the headline coupling — the fleet classifies a dry-run would-refuse cohort diagnostic through the cohort writer's own constant (cohortWouldRefuseHeadline), so the coupling is compile-time and the wording the writer prints is unchanged (F10, unchanged by this pass)
verifier: [Go test] TestFleet_WouldRefuseMark_IsTheCohortWritersHeadline — a diagnostic built by formatCohortDiagnostic in cohortModeWouldRefuse contains fleetWouldRefuseMark and is classified; the refuse and override modes and an unrelated diagnostic are not; PASS
command: vh-agent-harness exec bash tmp/agent-runs/config-minimal/bundle-1/narrow-targeted.sh ; vh-agent-harness exec bash tmp/agent-runs/config-minimal/bundle-1/t.sh ./... -count=1
result: proven
```

```behavioral-closure
verdict: proven
path: runUpdate's success path is byte-identical to the pre-bundle binary — dry-run, a steady live run, a live run with one overwrite, and every state where the removed prediction was non-empty — and the zero-config pair on THIS repository reports what it did before
verifier: [A/B] ab2.sh bin-pre against bin-narrow: 17 pairs plus the control BYTE-IDENTICAL in output, exit status and resulting trees (§4) + [Go test] the full go test ./... -count=1 green + [CLI] update --dry-run "outcomes: 205 managed-unchanged, 10 project-preserved, 1 armed-merged, 1 armed-noop", doctor "result: HEALTHY" with "0 problem(s), 1 warning(s)"
command: vh-agent-harness exec bash tmp/agent-runs/config-minimal/bundle-1/ab2-log.sh bin-pre bin-narrow ; vh-agent-harness exec make build ; vh-agent-harness exec bash tmp/agent-runs/config-minimal/bundle-1/zero-config.sh ; vh-agent-harness exec bash tmp/agent-runs/config-minimal/bundle-1/t.sh ./... -count=1
result: proven
```

The fences' `§7` and `§4` cross-references refer to the **original receipt's** limits and A/B sections respectively `[re-derived]`; this checkpoint carries their substance in §§3 and 5.1.

## 6. Follow-Ups and Next Lanes

1. **Staged-config read failure:** `internal/cli/seam.go:627-635` ignores an error reading the staged `opencode.jsonc` `[re-derived]` (source read). If the plan rewrites that file but the staged copy cannot be read, preview silently falls back to the on-disk configuration and can under-predict selector seeds `[reported]`. Trigger: `path_touched(internal/cli/seam.go)`; revisit when that file is next touched, not a blocker to this landed commit `[reported]`.
2. **Release-note correction:** `templates/migrations/v0.32.0.md` item 11 still lists limits this commit closes `[reported]`. A released note is historical: correct the next version's notes, not the old note. This is the release lane and blocks that release tag, **not this commit** `[reported]` (workstream and coordinator's brief).
3. **Bundle 2 — F03/F02:** inspect-first corpus freshness reads (`corpus_freshness.go`) and no-follow protection for `proposals.Append` / selector seed (`proposals/ledger.go`, `seam.go`) remain next work `[reported]` (workstream bundle ordering).
4. **Bundle 3 — no-follow writes:** `internal/substrate/apply.go` / `internal/lineage/lineage.go` still need the in-place `O_NOFOLLOW` versus temp-file rename/portability decision before building; the existing draft `defer-apply-write-no-follow-toctou` should include F02's two sites `[reported]`.
5. **Bundle 4 — roster diagnostics:** stale-case loader remedies, guide symlink-loop classification, and doctor's reference resolver/remedy remain (`tier_cascade.py`, `guide_roster.go`, `doctor.go`) `[reported]`.
6. **Bundle 5 — docs precision:** decision-record “unchanged rendering” wording for never-opted-in installs and README's “full per-file plan” description remain a docs-steward slice `[reported]`.

These are preserved lane/trigger pointers from `.opencode/state/workstreams/config-layering/next-slice.md`, not newly promoted backlog rows or newly validated execution specifications `[reported]`.

## 7. Process Notes

- The drafting gate blocked the fuller prediction **six times**, and the commit gate blocked it once, on the hard link: seven findings before the narrowing decision `[reported]` (coordinator's brief; receipt's seventh finding and workstream history).
- The first committer invocation for the narrowed slice returned a restatement of its instructions without acting; the retry landed on its **first compare-and-swap attempt** `[reported]` (workstream landed section). The workstream recommends an explicit “execute now” instruction and first step in future committer prompts `[reported]`; this checkpoint grants no new authority.
- The reviewer accepted the ten-file enumeration without an explicit file-cap override and asked for one next time `[reported]` (coordinator's brief). Acceptance here does not waive the future explicit override requirement.

## 8. Findings

- **Landed exact slice:** type=fact, confidence=high, source=`git show`, `git ls-tree`, `git merge-base`; ten receipt blobs match the reachable commit `[re-derived]`.
- **Selector accounting, not full preview parity:** type=fact, confidence=high, source=README coverage/limit paragraphs plus workstream narrowing decision; F08 remains partial `[re-derived]` (documented boundary), `[reported]` (runtime outcomes and decision history).
- **Final-tree test evidence is the full suite:** type=fact, confidence=high, source=full log and workstream correction; 33 `ok` plus two no-test packages `[re-derived]`, final-edit chronology `[reported]`.
- **Unlogged checks remain reported:** type=fact, confidence=high, source=coordinator/workstream correction; no retained gofmt/vet log supports an independent result claim here `[reported]`.
- **Removal lesson:** type=inference, confidence=medium, source=coordinator's comparison to leaf-prompt and `--report` decisions; repeated alias enumeration made the broader guarantee unsuitable to retain `[reported]`.

## 9. Contradictions and Corrections

- **Receipt package count:** “34 packages `ok`” is wrong; the log has **33 `ok` plus two with no test files** `[re-derived]`.
- **Receipt targeted-run freshness:** its “same tree” wording conflicts with the landed section's correction: `targeted.log` predates the last edits to `fleet.go`, `update.go`, and `README.agent.md`. This record uses the later full-suite log and leaves the copied fence tokens verbatim `[reported]`.
- **Receipt check retention:** gofmt and vet exits are reported, not log-backed re-derivations; no log was kept for either `[reported]`.
- **Historical state versus landed state:** the disposable receipt says “UNCOMMITTED”, HEAD `f7e6bfe`; the workstream retains an older 14-file in-progress entry. Neither describes the landed ten-file commit now reachable from `main` `[re-derived]` (source text and git). History is retained, not silently rewritten.
- **Date mismatch:** requested/workstream label 2026-12-10 versus commit timestamp and final receipt 2026-12-11, as disclosed above `[re-derived]`.
- **Compatibility ceiling:** the success-path A/B does not imply unchanged error paths; the symlinked-mission/non-regular-destination refusal is explicitly recorded in §4 `[reported]`. No other contradiction with the coordinator's stated facts was identified in the sources read `[re-derived]` (bounded source comparison, not a whole-repo audit).

## 10. Verification

| Claim | Verifying command/output or source | Verified |
|---|---|---|
| Commit identity, message, ten paths, +1086/−38 | `git show --stat --format=%H%n%s%n%b 03b8dd0` → full SHA, subject/body and diffstat | yes `[re-derived]` |
| Parent, tree, actual timestamp | `git show -s --format=%P%n%T%n%cI 03b8dd0` → `f7e6bfe7…`, `fa4a02c3…`, `2026-12-11T12:05:48+07:00` | yes `[re-derived]` |
| Landed on main | `git merge-base --is-ancestor 03b8dd0 main` → exit 0 | yes `[re-derived]` |
| Receipt blobs equal landed slice | `git ls-tree -r 03b8dd0 -- README.agent.md internal/cli/cohort.go internal/cli/fleet.go internal/cli/seam.go internal/cli/seam_inventory.go internal/cli/update.go internal/cli/fleet_test.go internal/cli/seam_cli_test.go internal/cli/seam_seed_test.go internal/cli/update_inputs_test.go` → ten IDs matching §1/receipt §2 | yes `[re-derived]` |
| Gate verdict, four leaves, Spec; seven blocks and committer retry/file-cap notes | Workstream landed section and coordinator's brief | no — `[reported]`, not independently checked |
| F06/F07/F09/F10 and selector-only F08 outcomes; any-uid partial-write contract | Receipt §§1, 6; later full-suite log green; copied declarations in §5.2 | no — execution `[reported]`; no rerun here |
| Narrowed coverage and limit | `README.agent.md:2719-2742`, `:2858-2864` → exact limit quoted in §3 | yes `[re-derived]` documentation; runtime `[reported]` |
| Removed alternative and lesson | Receipt §§1, 5, 7; workstream landed section; coordinator's brief | no — decision history `[reported]` |
| Error-path change absent from message | `git show --stat --format=%H%n%s%n%b 03b8dd0`; workstream landed section | yes `[re-derived]` omission; behavior `[reported]` |
| Full Go counts | Read `test-narrow-full.log` → 33 `ok`, two `[no test files]`, no failure line | yes `[re-derived]` log content; exit/freshness `[reported]` |
| Formatting/vet, JS, build, zero-config counters, doctor | Corrected receipt command table (§5.1) | no — `[reported]`; no fresh execution, gofmt/vet unlogged |
| Success-path compatibility and eight unchanged dry-runs | Read `ab-bin-pre-vs-bin-narrow.log` → 17 pairs plus control identical, verdict exit 0 | yes `[re-derived]` log transcription; execution `[reported]` |
| Staged-config error ignored; fallback consequence | Read `internal/cli/seam.go:627-635`; workstream landed DEFER | yes `[re-derived]` ignored error; consequence/trigger `[reported]` |
| Release-lane correction and remaining bundles 2–5 | Workstream bundle list and landed DEFERs | no — `[reported]`, not freshly re-studied for execution |
| Six unchanged fence tokens | Exact text comparison against receipt §6; all six reproduced in §5.2 | yes `[re-derived]` transcription only |
| No trailing whitespace | `rg -n '[[:blank:]]+$' docs/checkpoints/2026-12-10-bundle-1-landed.md` → exit 1, no matches; exec-ro rejected the literal `$` before execution, so its documented bare read-only route was used | yes `[re-derived]` |
