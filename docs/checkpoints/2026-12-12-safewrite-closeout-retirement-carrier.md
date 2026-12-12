# Checkpoint & Retirement Carrier: Apply-Time No-Follow Writes (`internal/safewrite`) — 2026-12-12

Task-Card: defer-apply-write-no-follow-toctou

- **Session:** `config-minimal` · **Workstream:** `config-layering` `[reported]` (coordinator's brief and card metadata `[re-derived]`).
- **Task type:** docs-only closeout record and durable retirement carrier for task card `defer-apply-write-no-follow-toctou`; only this document is written in the repository, without staging, committing, or mutating card/session/workstream state.
- **Status:** implementation landed as `0719c4e179e58124705837a00bde2ed54a6f08da` on `main` `[re-derived]`; non-Linux runtime protection (`SC-10`) remains `not-demonstrable` / `inconclusive` `[reported]`; the card's three open questions remain open `[re-derived]`.
- **Evidence tiers:** `[re-derived]` means directly checked in this pass from read-only git, source files, the task card, the classifier script, or text comparison against the receipt (reading a receipt is not re-running its commands). `[reported]` means carried from the build author's verification receipt or the coordinator's brief without independent execution here. The ten copied `behavioral-closure` fences below are wholly `[reported]` execution claims whose text is `[re-derived]` byte-for-byte against the receipt.

## 1. Landed Commit and Reachability

| Field | Value | Evidence tier |
|---|---|---|
| Commit | `0719c4e179e58124705837a00bde2ed54a6f08da` | `[re-derived]` |
| Parent | `846b9ec33ec1363b8d158cb8d7eb085889cf5f85` | `[re-derived]` |
| Tree | `bb93a8e692b46b76b70d24cad2c31a9f76cf9e13` | `[re-derived]` |
| Committer timestamp | `2026-12-12T13:47:49+07:00` | `[re-derived]` |
| Subject | `fix(apply): guard final-component writes against substitution` | `[re-derived]` |
| Diffstat | 22 files changed, 8466 insertions(+), 478 deletions(-) | `[re-derived]` |
| Reachability | `vh-agent-harness exec-ro git merge-base --is-ancestor 0719c4e main` → exit 0 (`0719c4e` is `HEAD` and `main`) | `[re-derived]` |
| Landing trailer | `Task-Card: defer-apply-write-no-follow-toctou` present in `0719c4e` commit message | `[re-derived]` |
| Receipt-to-commit binding | 22/22 `sha256sum` entries in `tmp/agent-runs/config-minimal/receipts/safewrite-verification.md` match committed blobs at `0719c4e` | `[re-derived]` |
| Gate review | `approve` unanimous; Spec axis evaluated against the task card | `[reported]` |

Exact-slice blob binding proves that the 22 committed files at `0719c4e` match the files the receipt assessed; it is not a global clean-tree or release-readiness claim.

## 2. What Landed

### 2.1 `internal/safewrite` Primitives

`internal/safewrite` owns final-component write-mode safety for live target-repository file operations and runtime-confined staging writes `[re-derived]` (`internal/safewrite/safewrite.go`, `safewrite_unix.go`, `safewrite_other.go`):

- **`Overwrite`:** opens with `O_WRONLY|O_CREATE|O_NOFOLLOW|O_NONBLOCK` **without** `O_TRUNC`, validates via descriptor `Fstat` that the opened target is a regular file, then truncates and writes (preserving bytes, mode, and inode for an existing regular file).
- **`Seed`:** creates exclusively with `O_WRONLY|O_CREATE|O_EXCL|O_NOFOLLOW|O_NONBLOCK`; any pre-existing entry (regular file, live or dangling symlink, directory, FIFO) returns `(false, nil)` untouched as a normal skip.
- **`Append`:** opens with `O_APPEND|O_WRONLY|O_CREATE|O_NOFOLLOW|O_NONBLOCK`, validates via descriptor `Fstat` that the descriptor is a regular file, performs one `os.File.Write` per record, stops without truncating or retrying on error, and propagates `Close` errors while returning the completed-record count.
- **`LstatRegularNoFollow` and `ReadRegularNoFollow`:** no-follow metadata classification and `O_RDONLY|O_NOFOLLOW|O_NONBLOCK` + descriptor `Fstat` regular-file read.
- **`ValidateStandingPath`:** standing ancestor-directory and leaf `os.Lstat` check (opens nothing).
- **`WriteUnderRoot`:** runtime-confined staging writer (`filepath.IsLocal`, cleaned-root prefix check, component-wise no-follow parent creation, and leaf `Overwrite`).
- **Portability:** build-tagged Unix implementation (`linux`, `darwin`, `freebsd`, `netbsd`, `openbsd`, `dragonfly`, `solaris`) plus fail-closed `safewrite_other.go` returning `ErrUnsupported` for every operation on unlisted platforms (no unsafe rename or plain fallback).

### 2.2 In-Scope Site Routing

Every in-scope apply-time file write routes through `internal/safewrite` `[re-derived]` (source and `README.agent.md:96-207`):

- **W02 managed/overlay overwrites and armed merges** (including the whitespace-only existing armed file) → `safewrite.Overwrite`; planning and armed-merge live reads → `safewrite.LstatRegularNoFollow` and `safewrite.ReadRegularNoFollow`.
- **W02 true project seeds, W09 run-shape seed, W12 agent-model selector seeds** → `safewrite.Seed`.
- **W06 lineage** → `safewrite.Overwrite` (post-preflight lineage reads → `lineage.ReadNoFollow` → `safewrite.ReadRegularNoFollow`).
- **W08 proposals ledger** → `safewrite.Append`.
- **W10 composed `AGENTS.md`, W16 context documents, W19 `accept-platform` live write** → `safewrite.Overwrite` (retiring the CLI-private `writeAcceptLiveInPlace` and `writeAcceptLiveByRename` implementations in `internal/cli/accept_platform_write_inplace.go`).
- **Staging renderer writes in `internal/cli/seam.go`** (`vh-harness-profile.yml`, `opencode.jsonc`, `allowed-commands.js`) → `safewrite.WriteUnderRoot`.
- **Retained atomic stores W04 (`originhash.Store.Write`) and W14 (`renderstate.Manifest.Write`)** → exclusive-temp-plus-rename writers left unchanged; their readers (`originhash.ReadNoFollow` / `renderstate.ReadNoFollow`) route through `safewrite.ReadRegularNoFollow`.
- **W17 `update --prune-orphans`** → `safewrite.ValidateStandingPath` + `safewrite.ReadRegularNoFollow` for the digest read; the unlink (`os.Remove`) stays retained.

### 2.3 Exact Guarantee and Post-Preflight Read Exceptions

Exact guarantee sentence, copied verbatim from `README.agent.md:175-178` `[re-derived]`:

> Each in-scope write site, and each read on an in-scope site's own path that runs between the preflight and that write, is no-follow, non-blocking, and regular-checked.

Explicit post-preflight read exceptions table, copied faithfully from `README.agent.md:213-224` `[re-derived]`:

| File & helper | Target-repo path read | Mechanism | Why excepted |
|---|---|---|---|
| `internal/cli/seam.go:1237,1240` (`readProjectInput` symlink branch) | `.vh-agent-harness/AGENTS.mission.md` (`composeAgentsMd`), `.vh-agent-harness/docs-overrides.yml` (`readDocsOverrides`) | `os.Stat` + `os.ReadFile` (symlink-to-regular branch only) | Intentional operator-input dotfiles symlink contract; non-symlinks use `readLiveEntry` -> `ReadRegularNoFollow` |
| `internal/cli/docs.go:123` (`resolveDocBody` via `materializeContextDocs`) | Override target file named in `.vh-agent-harness/docs-overrides.yml` | `os.ReadFile` | Operator-declared doc override input read plainly by design |
| `internal/cli/seam.go:882,895` (`overlaySkillSourceChecker.CheckSource`) + `internal/overlay/overlay.go:219` (`OpenPackFor`) | `.vh-agent-harness/overlays/<pack>/...` | `os.Stat` + `fs.ReadFile` (`os.DirFS`) | Project-local overlay pack source probed for orphan provenance |
| `internal/cli/seam_inventory.go:496,503` (`agentsMdWillBeComposed` via `updatePostApplyPaths`) | `.vh-agent-harness/AGENTS.mission.md` | `os.Lstat` + symlink `os.Stat` (metadata-only, opens nothing) | Matches operator-input symlink contract for post-apply path accounting |
| `internal/cli/cohort.go:176` (`sweepLiveCohortTree` via `scanSeamCohort`, `scanProspectiveCohort`) | `.opencode/` tree walk | `filepath.WalkDir` (does not follow dir symlinks; `.js`/`.mjs` leaves read via `readLiveEntry` -> `ReadRegularNoFollow`) | Pre-write cohort scan; leaf bytes are no-follow regular-checked |
| `internal/runshape/runshape.go:379,134` (`FindForRoot` / `Load` via `guide.go:90` `detectHarnessState` <- `printNextStepsFooter`) | `.vh-agent-harness/run-shape.yml` | `os.Stat` + `os.ReadFile` | Plain footer read (outside slice); runs after the apply completed and writes nothing |
| `internal/cli/guide.go:322,336` (`isRegularFile`, `isExistingDir` via `detectHarnessState`, `commitReviewRendered` <- `printNextStepsFooter`) | `.vh-agent-harness/AGENTS.mission.md`, `.opencode/agents/commit-reviewer-a.md`, `.opencode/` | `os.Stat` (metadata-only) | Plain footer probe (outside slice); runs after the apply completed and writes nothing |
| `internal/cli/overlay_list.go:156` (`loadPackSelection`) + `internal/overlay/overlay.go:194` (`KnownPacksFor` via `unselectedEmbeddedPacks` <- `printNextStepsFooter`) | `.vh-agent-harness/vh-harness-profile.yml`, `.vh-agent-harness/overlays/` | `os.ReadFile`, `os.ReadDir` | Plain footer read (outside slice); runs after the apply completed and writes nothing |
| `internal/cli/roster_seam.go:261,272,297` (`readFileEntry` via `readRosterArtifactEntry`, `readSelectorFile` <- `reviewerModelStep` <- `printNextStepsFooter`) | `.opencode/repo-configs/review-roster.json`, `.local/config/agent-model/<seat>` | `os.Lstat` + symlink `os.Stat` + `os.ReadFile` | Plain footer read (outside slice); runs after the apply completed and writes nothing |
| `internal/cli/guide_roster.go:767,778` (`readLegacyRosterDoc` via `loadLegacyRoster` <- `printNextStepsFooter`) | `.opencode/repo-configs/review-tiers.json`, `.opencode/repo-configs/review-tiers.override.json` | `os.Stat` + `os.ReadFile` | Plain footer read (outside slice); runs after the apply completed and writes nothing |

### 2.4 Type-Checked Static Pin and Its Limits

`TestSafewriteStaticPin` in `internal/safewrite/safewrite_test.go` uses Go stdlib `go/types` + `importer.ForCompiler(fset, "source", nil)` (test-only; `go.mod`/`go.sum` unchanged) over the nine apply-path files (`internal/substrate/apply.go`, `internal/lineage/lineage.go`, `internal/proposals/ledger.go`, `internal/cli/{seam,seam_inventory,docs,update,accept_platform,accept_platform_write_inplace}.go`) `[re-derived]`:

- **Rule 1 (direct calls in the scan set):** rejects any direct call resolving to the 12 write-family `os` functions (`Chmod`, `Create`, `CreateTemp`, `Mkdir`, `MkdirAll`, `MkdirTemp`, `OpenFile`, `Remove`, `RemoveAll`, `Rename`, `Symlink`, `WriteFile`) outside 9 exact allow-listed entries (excluded directory creates, host-temp staging lifecycle, W17 orphan unlink); rejects dot-imports of `"os"`.
- **Rule 2 (function values across four packages, scanned or not):** rejects any non-call reference to a write-family `os` function across all non-test files of `internal/cli`, `internal/substrate`, `internal/lineage`, and `internal/proposals` outside 1 allow-listed entry (`pauseRenameFile` in `internal/cli/pause_new_work.go`).
- **Rule 3 (indirect calls in the scan set, fail-closed):** rejects any indirect call with a receiverless write-capable signature outside 2 allow-listed `writeAcceptLiveNoFollow` test-seam call sites (verified initialized to `safewrite.Overwrite` with zero other production writes/refs), and fails conservatively whenever a callee type is absent, invalid, or non-signature.
- **Rule 4 (helper callers):** verifies that every scan-set function containing an allow-listed call is package-level, never referenced as a value, called only from the scan set, and matches 9 exact `(callerFile, callerFunc) -> count` entries repo-wide.
- **Limits:** non-transitive; coverage is bounded to the nine-file scan set (plus the four-package Rule 2 check). Direct calls to functions declared outside the scan set, non-apply commands (`overlay new`, `uninstall`, `self-update`, `diagnostics export`, `pause-new-work`, `defer-triggers`, `release inject-errata`), and outside-scan files (such as `internal/cli/roster_seam.go`) are outside the pin's discovery claim. Ancestor-directory substitution, hard-link aliases, concurrent regular-file writes, and the W17 regular-file read/unlink window remain outside final-component protection.

### 2.5 Intended Behavior Changes

1. **Non-regular orphan-prune destination refused without unlink:** `update --prune-orphans` now refuses a symlink, directory, or named pipe at an orphan destination (naming path, entry kind, `nothing was unlinked`, and remedy) and leaves the entry untouched rather than unlinking a symlink, suppressing refusal on a directory, or hanging on a FIFO `[re-derived]` (`internal/cli/update.go`, `internal/renderstate/diff.go`, receipt A/B table `[reported]`).
2. **Orphan read separates refusal from absence:** `readDiskDestination` (`internal/renderstate/diff.go:175-188`) returns `diskReadRefused` (`DestRefused` with `ReadErr`) on validation or no-follow read errors and `diskReadAbsent` only on genuine `fs.ErrNotExist`, preventing refused entries from silently retiring as missing `[re-derived]`.
3. **Seeds drop the separate existence probe:** W09 (`run-shape.yml`), W12 (agent-model selectors), and W02 project seeds go directly through exclusive `safewrite.Seed` (`O_CREAT|O_EXCL|O_NOFOLLOW|O_NONBLOCK`); any standing entry hits `EEXIST` and is preserved as a normal skip `[re-derived]` (`internal/cli/seam.go:973,1527`, `internal/substrate/apply.go:711`).
4. **Proposals ledger open-per-record and `Close` propagation:** `proposals.Append` (`internal/proposals/ledger.go:71-138`) now marshals each record before opening and opens per record via `safewrite.Append`, and propagates descriptor `Close` errors; error prefixes (`proposals: open ledger:` / `proposals: write ledger:`), completed-record counts (including a record written before a `Close` failure), and partial success (earlier records retained) are preserved `[re-derived]`.
5. **Symlinked managed `AGENTS.core.md` refused:** `composeAgentsMdBytes` (`internal/cli/seam.go:1375`, shared with `doctor`'s `agents-composition`) reads `.vh-agent-harness/AGENTS.core.md` through `readManagedCoreInput` → `safewrite.ReadRegularNoFollow` rather than `readProjectInput`, refusing symlinks and other non-regular entries while retaining composition's warning-only failure handling on `update`; the operator-input symlink-to-regular exception remains only on `AGENTS.mission.md`, `docs-overrides.yml`, and `project.config.json` `[re-derived]`. (As recorded in `0719c4e`'s commit message, an origin-store read refusal can also report failure after earlier live writes `[re-derived]`.)

## 3. Durable Verification Receipt

Source: `tmp/agent-runs/config-minimal/receipts/safewrite-verification.md` (Pass 9, recorded against parent `846b9ec` with 22 dirty files whose SHA-256 digests match `0719c4e` 22/22 `[re-derived]`). No Go, JS, A/B, platform, build, dry-run, doctor, or e2e command was re-executed in this docs pass; all command executions below are `[reported]` from the build author's receipt.

### 3.1 Canonical Commands

| Command | Exit | Duration | Summary | Evidence tier |
|---|---|---|---|---|
| `gofmt -l internal/ cmd/ core_manifest.go corpus.go` | 0 | <1s | Empty output (all Go files formatted) | `[reported]` |
| `go vet ./...` | 0 | <1s | Clean | `[reported]` |
| `go test ./internal/safewrite/ ./internal/substrate/ ./internal/lineage/ ./internal/proposals/ ./internal/originhash/ ./internal/renderstate/ ./internal/cli/ -count=1 -run 'Safewrite\|Apply\|SeamApply\|NonRegular\|PruneOrphans\|AcceptPlatform\|Traversal\|Proposal\|Ledger\|Origin\|Manifest' -v` | 0 | 92.39s | All 7 packages PASS, 0 FAIL (`safewrite` 2.342s, `substrate` 0.626s, `proposals` 0.002s, `originhash` 0.002s, `renderstate` 0.006s, `cli` 91.638s; `lineage` passes in full suite) | `[reported]` |
| `go test ./internal/safewrite/ -count=1 -run 'TestStaticPin\|Pin' -v` | 0 | 2.62s | `TestSafewriteStaticPin` (101 files, 2.55s) + `TestSafewriteStaticPin_Negative` (30/30 subtests) PASS; zero allow-list changes | `[reported]` |
| `go test ./... -count=1` (solo) | 0 | 504.06s | All 34 Go test packages PASS, 0 FAIL, no timeout (`internal/cli` 500.023s, `internal/permission` 25.787s, `internal/safewrite` 2.628s, `tests/integration` 2.586s, `internal/memory/store` 1.757s, `internal/substrate` 1.233s, `internal/eslink` 0.963s, `internal/proposals` 0.017s, `internal/renderstate` 0.015s, `internal/lineage` 0.007s, `internal/originhash` 0.005s) | `[reported]` |
| `make test-js` | 0 | 21.83s | 393 tests: 392 pass, 0 fail, 1 skipped (pre-existing slice-5 expectation) | `[reported]` |
| `make build` | 0 | <1s | Built `bin/vh-agent-harness` (`0.32.0+dev`) | `[reported]` |
| `bash tmp/agent-runs/config-minimal/safewrite/ab_compare.sh` | 0 | 14.60s | All 41 A/B assertions PASS (`bin-pre` vs `bin/vh-agent-harness`), including Gap 2 managed-core regular control + symlinked `AGENTS.core.md` refusal | `[reported]` |
| `bash tmp/agent-runs/config-minimal/safewrite/platform_check.sh` | 0 | 15.49s | Production deps isolation CLEAN; 8 Unix targets (`linux/amd64`, `darwin/amd64`, `darwin/arm64`, `freebsd/amd64`, `netbsd/amd64`, `openbsd/amd64`, `dragonfly/amd64`, `solaris/amd64`) + 2 unlisted GOOS stubs (`windows/amd64` + cmd, `plan9/amd64`) all PASS | `[reported]` |
| `make test-e2e-review-roster` | 0 | 33.99s | `31 required checks (fixed list: 31; 0 unselected scenario(s)); proven 31; not proven 0`, zero paid model calls (`tmp/agent-runs/review-roster-canary/runs/20261212T054902Z-288945/receipt.md`) | `[reported]` |

### 3.2 Zero-Config Checks on This Repository

All four lines `[reported]` from the receipt (exit 0, duration `<1s` each):

- `./bin/vh-agent-harness update --dry-run` → `outcomes: 205 managed-unchanged, 10 project-preserved, 1 armed-merged, 1 armed-noop` (exact baseline).
- `make update` → `update: seam reconciled 217 file(s)`; `outcomes: 205 managed-unchanged, 10 project-preserved, 1 armed-merged, 1 armed-noop`.
- `./bin/vh-agent-harness doctor` → `summary: 0 problem(s), 1 warning(s)` (pre-existing `cohort-links` vendor warn); `result: HEALTHY`.
- `./bin/vh-agent-harness accept-platform --all --dry-run` → `accept-platform summary: 0 accepted, 180 skipped, 0 failed`.

### 3.3 A/B Comparison Table (`bin-pre` vs `bin/vh-agent-harness`, 41 Assertions)

Copied from receipt §A/B (all executions `[reported]`; transcription `[re-derived]`):

| Scenario | Pre Exit | Post Exit | Comparison Result |
|---|---|---|---|
| `install` | 0 | 0 | Trees byte-identical (excluding `lineage.yml` timestamp) |
| `update --dry-run` (persistent-write + staging cleanup) | 0 | 0 | Target tree file list & SHA-256 digests unchanged; zero files/dirs left in staging `TMPDIR`; stdout/stderr byte-identical |
| `update` (steady live) | 0 | 0 | Trees byte-identical |
| `update` (composed `AGENTS.md` + preserved managed) | 0 | 0 | Trees byte-identical |
| `accept-platform` (live) | 0 | 0 | Trees byte-identical |
| `update --prune-orphans` (regular unchanged orphan) | 0 | 0 | stdout/stderr and trees byte-identical |
| `update --prune-orphans` (traversal `../victim`) | 0 | 0 | Refusal text and summary byte-identical to `bin-pre`; external victim intact |
| `update --prune-orphans` (standing symlink to digest-matching sentinel) | 0 | 0 | `bin-pre` unlinked the symlink; `bin-post` refused naming path, `a symbolic link`, `nothing was unlinked`, and remedy; symlink and sentinel intact |
| `update --prune-orphans` (standing directory at orphan destination) | 0 | 0 | `bin-pre` suppressed refusal; `bin-post` refused naming path, `a directory`, `nothing was unlinked`, and remedy; directory intact |
| `update --prune-orphans` (standing bounded FIFO at orphan destination) | 124 (hung) | 0 | `bin-pre` hung on `os.ReadFile` (`timeout 2`, rc=124); `bin-post` refused without blocking naming path, `a named pipe`, `nothing was unlinked`, and remedy; FIFO intact |
| `proposals.jsonl` regular 2-run append | 0 | 0 | Both append 2 JSONL lines; `proposals.jsonl` byte-identical (excluding RFC3339 timestamp) |
| `proposals.jsonl` mid-batch marshal failure (`[valid, unmarshalable]`) | 0 (driver) | 0 (driver) | Both append valid first record (244 bytes identical), return `count=1`, and return identical error |
| `proposals.jsonl` read-only (`0444`) error path | 0 | 0 | Both exit 0 with byte-identical stdout, stderr (`proposals: open ledger: ...`), and prior ledger bytes |
| `proposals.jsonl` standing symlink / directory error paths | 1 / 1 | 1 / 1 | Both refuse pre-apply without writing; sentinel and directory intact |
| Armed-merge standing FIFO / symlink at `vh-harness-profile.yml` | 1 / 1 | 1 / 1 | Both refuse without blocking (`post` names `a named pipe` / `a symbolic link`, sentinel intact) |
| W02 controls (regenerated, unchanged, preserved, absent destinations) | 0 | 0 | stdout/stderr and full repo trees byte-identical |
| W06 controls (regular `lineage.yml` idempotent + missing fresh seed) | 0 | 0 | `lineage.yml` and full repo trees byte-identical (excluding fresh seed timestamp) |
| W06 compose control (regular `lineage.yml` + present `AGENTS.mission.md`) | 0 | 0 | stdout/stderr, composed `AGENTS.md`, `lineage.yml`, and full repo trees byte-identical |
| Store controls (regular `origin-hashes.json` & `rendered-outputs.json`; absent stores) | 0 | 0 | stdout/stderr and full repo trees byte-identical for both regular and absent store controls |
| FIFO at `origin-hashes.json` (`update` + `accept-platform`) | 124 / 124 (hung) | 1 / 1 | `bin-pre` hung (`timeout 2`, rc=124) on both; `bin-post` refused promptly without blocking naming path + `a named pipe` |
| Gap 2 managed-core control (regular `AGENTS.core.md` + symlinked `AGENTS.mission.md`) | 0 | 0 | stdout/stderr, composed `AGENTS.md`, and full repo trees byte-identical |
| Gap 2 symlinked `AGENTS.core.md` on `doctor` | 1 | 1 | `bin-pre` followed the link (`agents-composition PASS`); `bin-post` refused it via `ReadRegularNoFollow` (`AGENTS.core.md is a symbolic link, not a regular file`) |

### 3.4 Platform Evidence Statement

Carried from receipt (`[reported]`; transcription `[re-derived]`):

- **Linux (`linux/amd64`):** runtime-proven at the assessed tree via `go test ./... -count=1` (34/34 packages), targeted 7-package suite, `TestSafewriteStaticPin` + 30 negative/positive fixtures, `make test-js` (392/393 pass, 1 pre-existing skip), live A/B comparison against `bin-pre` (41/41), `make update` + `doctor` (`HEALTHY`), and `make test-e2e-review-roster` (31/31 required checks proven, zero paid model calls).
- **Darwin (`darwin/amd64`, `darwin/arm64`), BSDs (`freebsd`, `netbsd`, `openbsd`, `dragonfly`), `solaris`:** compile-checked at the assessed tree via `platform_check.sh` (`safewrite_unix.go` selected); runtime behavior is **NOT demonstrated** on those hosts (no non-Linux host available). Note further that `classifyOpenError` does not map `EMLINK` (FreeBSD/DragonFly) or `EFTYPE` (NetBSD), so no BSD runtime support may be claimed (§5).
- **Unlisted GOOS stub (`windows/amd64`, `plan9/amd64`):** compile-checked at the assessed tree via `platform_check.sh` (`safewrite_other.go` selected + `./cmd/vh-agent-harness` build on `windows/amd64`); fail-closed `ErrUnsupported` stub for all six primitives.

### 3.5 Behavioral-Closure Tokens (Verbatim)

All ten tokens are copied verbatim from `tmp/agent-runs/config-minimal/receipts/safewrite-verification.md` (`[re-derived]` transcription; underlying executions `[reported]`). `SC-10` remains `result: not-demonstrable` / `verdict: inconclusive`.

```behavioral-closure
path: SC-1 every in-scope write site (W02 both outcomes, W06, W08, W09, W10, W12, W16, W19) writes through internal/safewrite, in-scope reads between preflight and write (incl. managed AGENTS.core.md via readManagedCoreInput and store/lineage reads) route through safewrite.ReadRegularNoFollow/LstatRegularNoFollow, and W17 digest read is no-follow and regular-checked
verifier: TestSafewritePerSite_SeamApplyFaultHook + TestSafewritePerSite_W17_PruneOrphans_ReadRegularNoFollow + TestSafewritePerSite_W19_AcceptPlatform_CallerPath + TestSafewriteGap2_ManagedCoreReadNoFollow + TestSafewriteW02_PlanReads + TestSafewriteW06_Lineage + TestSafewriteDefect1_PostPreflightStoreReads
command: vh-agent-harness exec go test ./internal/safewrite/ ./internal/substrate/ ./internal/lineage/ ./internal/proposals/ ./internal/originhash/ ./internal/renderstate/ ./internal/cli/ -count=1 -run 'Safewrite|Apply|SeamApply|NonRegular|PruneOrphans|AcceptPlatform|Traversal|Proposal|Ledger|Origin|Manifest' -v
result: proven
verdict: proven
```

```behavioral-closure
path: SC-2 Overwrite and Append sites (W02 both outcomes, W06, W08, W10, W16, W19) plus W17 and managed-core reads prove primitive reach (overwriteCalled/appendCalled/readCalled + ErrNonRegular), sentinel SHA-256 unchanged, caller diagnostic/error policy preserved, and partial successes retained
verifier: TestSafewritePerSite_SeamApplyFaultHook/{W02_managed_overwrite,W02_armed_merge_*,W06_lineage_overwrite,W08_proposals_ledger_caller_path,W10_composed_agents_md_overwrite,W16_context_docs_overwrite} + TestSafewritePerSite_W17_PruneOrphans_ReadRegularNoFollow + TestSafewritePerSite_W19_AcceptPlatform_CallerPath + TestSafewriteGap2_ManagedCoreReadNoFollow
command: vh-agent-harness exec go test ./internal/cli/ -count=1 -run 'TestSafewritePerSite|TestSafewriteGap2' -v
result: proven
verdict: proven
```

```behavioral-closure
path: SC-3 Seed sites (W02 project seed, W09, W12) prove the safewrite.Seed exclusive-create normal-skip transition (seedCalled && !seedCreated && seedErr == nil), preserve racing regular file bytes/mode/inode, and never follow links
verifier: TestSafewrite_Seed_ExclusiveAndNormalSkip + TestSafewritePerSite_SeamApplyFaultHook/{W02_project_seed_normal_skip,W09_run_shape_seed,W12_agent_model_selector_seed}
command: vh-agent-harness exec go test ./internal/safewrite/ ./internal/cli/ -count=1 -run 'TestSafewrite_Seed_ExclusiveAndNormalSkip|TestSafewritePerSite_SeamApplyFaultHook'
result: proven
verdict: proven
```

```behavioral-closure
path: SC-4 proof reaches every site's own primitive on its own call path (seam-reachable sites via seamApplyFaultHook + primitive test hooks; W17 via ReadRegularNoFollow hook; W19 via direct accept-platform tests; renamed guard-only tests separated from primitive-reached tests)
verifier: TestSafewritePerSite_SeamApplyFaultHook + TestSafewritePerSite_W17_PruneOrphans_ReadRegularNoFollow + TestSafewritePerSite_W19_AcceptPlatform_CallerPath + TestSafewriteW19_AcceptPlatform_LiveReadRace + TestSafewriteGap2_ManagedCoreReadNoFollow
command: vh-agent-harness exec go test ./internal/safewrite/ ./internal/substrate/ ./internal/lineage/ ./internal/proposals/ ./internal/originhash/ ./internal/renderstate/ ./internal/cli/ -count=1 -run 'Safewrite|Apply|SeamApply|NonRegular|PruneOrphans|AcceptPlatform|Traversal|Proposal|Ledger|Origin|Manifest' -v
result: proven
verdict: proven
```

```behavioral-closure
path: SC-5 type-checked go/types static pin (stdlib source importer; Rules 1-4; unchanged allow-lists) over 9 apply-path files plus 30 planted fixtures
verifier: TestSafewriteStaticPin + TestSafewriteStaticPin_Negative
command: vh-agent-harness exec go test ./internal/safewrite/ -count=1 -run 'TestStaticPin|Pin' -v
result: proven
verdict: proven
```

```behavioral-closure
path: SC-6 regular-file and absent-store controls (bytes, mode, inode unchanged; dry-run zero persistent write; proposals ledger mode/history/open-vs-write error paths byte-identical; W02/W06/store/managed-core regular controls + symlinked AGENTS.mission.md control byte-identical to bin-pre)
verifier: ab_compare.sh (41/41 PASS) + TestSafewriteGap2_ManagedCoreReadNoFollow/{regular_core_control,symlinked_mission_exception_preserved}
command: vh-agent-harness exec bash tmp/agent-runs/config-minimal/safewrite/ab_compare.sh
result: proven
verdict: proven
```

```behavioral-closure
path: SC-7 existing partial-write and TraversalDestination crux tests keep their failure mode unmodified; store writers CreateTemp+Rename unchanged; gofmt -l, go vet ./..., go test ./... -count=1 (34/34), make test-js (392/393), and make test-e2e-review-roster (31/31) are green
verifier: gofmt -l + go vet ./... + go test ./... -count=1 + make test-js + make test-e2e-review-roster
command: vh-agent-harness exec go test ./... -count=1
result: proven
verdict: proven
```

```behavioral-closure
path: SC-8 zero-config update --dry-run counters match baseline (205 managed-unchanged, 10 project-preserved, 1 armed-merged, 1 armed-noop), make update succeeds, doctor is HEALTHY, and accept-platform --all --dry-run reports 0 accepted, 180 skipped, 0 failed
verifier: ./bin/vh-agent-harness update --dry-run + make update + ./bin/vh-agent-harness doctor + ./bin/vh-agent-harness accept-platform --all --dry-run
command: vh-agent-harness exec ./bin/vh-agent-harness doctor
result: proven
verdict: proven
```

```behavioral-closure
path: SC-9 README.agent.md states the exact final-component write & read guarantee ("Each in-scope write site, and each read on an in-scope site's own path that runs between the preflight and that write, is no-follow, non-blocking, and regular-checked"), documents the explicit exceptions table (operator inputs + all plain footer reads), removes the over-broad claim, and keeps ancestor-directory, hard-link, and concurrent-write qualifications
verifier: direct inspection of README.agent.md against the final post-preflight read audit table
command: vh-agent-harness exec-ro git diff HEAD -- README.agent.md
result: proven
verdict: proven
```

```behavioral-closure
path: SC-10 platform runtime protection on non-Linux Unix targets (linux runtime-proven; darwin/BSD/solaris and windows/plan9 stub compile-checked at assessed tree via platform_check.sh; runtime behavior on non-Linux hosts not demonstrable without those hosts)
verifier: no darwin/BSD/solaris host available in this environment (compile-only via platform_check.sh)
command: vh-agent-harness exec bash tmp/agent-runs/config-minimal/safewrite/platform_check.sh
result: not-demonstrable
verdict: inconclusive
```

## 4. Decision Items

Derived mechanically via `collectDecisionItems` (`.opencode/scripts/state-lib.js:6022`) against `.local/coordinator/tasks/defer-apply-write-no-follow-toctou.json` `[re-derived]`: **12 items total** (9 `owner_notes`, 3 `open_questions`, 0 `measured_outcome` because `measured_outcome` is `null` on the card, 0 review items because `last_review` is `null` and `history` has no `task_reviewed` event). Every item appears below in exact classifier order.

### Item 1 — `source` tag (`curated`)

decision-item: defer-apply-write-no-follow-toctou#owner_notes[fnv1a:4c0c5c07f3b0738a] (curated)

- **Original item text (18 chars):** `source:p2-followup`
- **Why `curated` rather than `verbatim`:** `.opencode/scripts/state-lib.js:5596,5952` (`DECISION_HANDLE_MIN_LENGTH = 24`) refuses any `verbatim` handle shorter than 24 trimmed characters, while `collectDecisionInventoryProblems` requires a `verbatim` handle to be a substring of the item's own text; no valid `verbatim` handle exists for an 18-character note, so `curated` with the canonical label is required by the gate while reproducing the exact text above.
- **Decision / rationale:** classified the card at intake as a `p2` follow-up rather than a blocking defect in the earlier H2 preflight commit (`f9d1686`).
- **Constraints:** follow-up transport lives in `.local/coordinator/tasks/` as `draft` until trigger-fired or explicitly overridden, never transcribed directly into `docs/planning/backlog.md`.
- **Authority / provenance:** coordinator intake tag recorded on the task card in session `config-minimal` (`task_created` 2026-12-02, metadata refreshed 2026-12-11). Not an operator statement.
- **Omissions:** none; the full 18-character note is reproduced verbatim above.

### Item 2 — Primary trigger (`verbatim`)

decision-item: defer-apply-write-no-follow-toctou#owner_notes[fnv1a:db4bda96e45436dd] (verbatim)

trigger:path_touched(internal/substrate/apply.go)

- **Decision / rationale:** gated promotion of the deferred follow-up on `internal/substrate/apply.go` being touched again; at promotion time (2026-12-11), that trigger remained unfired (`apply.go` last touched 2026-08-15 per `ready_criteria`), requiring an explicit operator override (see Item 6).
- **Constraints:** `vh-agent-harness defer-triggers` is promoter-use-only and never blocks commits; promotion without a fired trigger required explicit operator authorization.
- **Authority / provenance:** coordinator intake trigger recorded on the task card in session `config-minimal` (2026-12-02; refreshed 2026-12-11). Not an operator statement.
- **Omissions:** none; the full note text is carried verbatim above.

### Item 3 — `always_before` release/write-path predicate (`verbatim`)

decision-item: defer-apply-write-no-follow-toctou#owner_notes[fnv1a:5b9a41d580eb5126] (verbatim)

always_before(the next change to the apply's write path, or any release note that claims update never writes through a symbolic link without the final-component qualifier)

- **Decision / rationale:** prohibited any unqualified release-note claim that `update` never writes through a symbolic link, and required addressing the write-path TOCTOU window before any further change to apply's write path. Even after `0719c4e`, the final-component qualifier stays mandatory (ancestor-directory substitution, hard-link aliases, and concurrent regular writes remain outside protection).
- **Constraints:** `README.agent.md` and future release notes must retain the final-component qualifier and explicit residual list.
- **Authority / provenance:** coordinator intake predicate recorded on the task card in session `config-minimal` (2026-12-02; refreshed 2026-12-11). Not an operator statement.
- **Omissions:** none; the full note text is carried verbatim above.

### Item 4 — Study-date stamp (`curated`)

decision-item: defer-apply-write-no-follow-toctou#owner_notes[fnv1a:3ee392dcedc1a33d] (curated)

- **Original item text (18 chars):** `studied:2026-12-11`
- **Why `curated` rather than `verbatim`:** length 18 < `DECISION_HANDLE_MIN_LENGTH` (24) in `.opencode/scripts/state-lib.js:5596,5952`, so no valid `verbatim` handle exists; `curated` preserves the canonical label while reproducing the exact text above.
- **Decision / rationale:** marked the date the card was re-studied under the R1 picking contract (complete 21-site write inventory at `HEAD` `cdf94ca`, debate, and solution brief) before promotion.
- **Constraints:** stale study stamps must be re-verified against live repo state before acting.
- **Authority / provenance:** coordinator study stamp on the task card, session `config-minimal`, 2026-12-11. Not an operator statement.
- **Omissions:** none; the full 18-character note is reproduced verbatim above.

### Item 5 — Admitted blocker and O1 direction (`curated`)

decision-item: defer-apply-write-no-follow-toctou#owner_notes[fnv1a:41eb8b2f4e4ab1e2] (curated)

- **What was decided / rejected:** the original deferral existed because changing the apply write mechanism required choosing an operation and portability policy across all reachable apply write sites. On 2026-12-11 that blocker was resolved by adopting **O1**: a shared `internal/safewrite` package (`Overwrite`, `Seed`, `Append`, plus read/confinement helpers) covering all in-scope live writers, keeping the two audited atomic stores (`W04` origin-hash, `W14` rendered-outputs manifest) unchanged for writes, failing closed on unlisted platforms, and explicitly recording out-of-scope exclusions (directory creates, non-apply commands, host-temp staging). Implicit/silent per-site workarounds and unsafe cross-platform rename fallbacks were rejected.
- **Why it mattered:** the prior codebase split write safety between plain `os.WriteFile`/`os.OpenFile` calls (`apply.go`, `lineage.go`, `ledger.go`) and a CLI-private `writeAcceptLiveNoFollow` helper that truncated at open, leaving post-preflight leaf swaps open and ownership fractured.
- **Key constraints:** domain-free `templates/core`, zero new shipped capabilities, byte-identical regular-file output on Linux (and intended on Darwin, compile-checked only), partial successes retained, and no change to existing partial-write crux tests.
- **Authority / provenance:** coordinator synthesis recorded on the task card (2026-12-11, session `config-minimal`), grounded in the `researcher` lane's 21-site inventory at `HEAD` `cdf94ca`, the `debate` lane's O1 recommendation, and the disposable solution brief formerly at `tmp/agent-runs/apply-write-no-follow/brief.md` (already absent from the working tree at closeout `[re-derived]`). Not an operator statement.
- **Deliberately omitted:** the transient file body of `tmp/agent-runs/apply-write-no-follow/brief.md` (already removed; its settled O1 specification was transcribed into the card's `rough_scope` and realized in `0719c4e`).

### Item 6 — Operator override and promotion authorization (`curated`)

decision-item: defer-apply-write-no-follow-toctou#owner_notes[fnv1a:c654e228a720b9f3] (curated)

- **What was decided / rejected:** promotion of the card from `draft` to `ready` proceeded despite the unfired primary trigger (`trigger:path_touched(internal/substrate/apply.go)`, `apply.go` last touched 2026-08-15). Waiting for a future unrelated touch of `apply.go` was rejected in favor of immediate execution.
- **Why it mattered:** without explicit operator authorization, promoting a trigger-gated draft card whose trigger had not fired would violate the intake/promotion contract.
- **Key constraints:** the three open questions on the card (Items 10–12) were **not** answered individually by the operator's reply and remained open on the card through landing and closeout.
- **Authority / provenance:** on 2026-12-11, after the coordinator stated that promotion needed an explicit operator override for the unfired trigger, a design-readiness review, and answers to three open questions, the operator replied, verbatim: `"go"`. The coordinator recorded `"go"` on the card as the override for the unfired trigger and the authorization to promote (`task_readied` at `2026-12-11T17:50:41Z`). Separately in operator chat, the operator said, verbatim: `"just finish that task"`. All surrounding framing ("recorded this as...", "remain open on the card") is coordinator provenance, not paraphrased operator wording.
- **Deliberately omitted:** no extra operator statements or inferred answers to the three open questions (none exist on the record).

### Item 7 — F3 design-readiness review history (`curated`)

decision-item: defer-apply-write-no-follow-toctou#owner_notes[fnv1a:1cfc8b70a9cd1fbf] (curated)

- **What was decided / rejected:** the F3 hazard resolution (`HZ-apply-write-safety-owner`, digest `011c6be3c93ba8372a87315f56f562cb49ec6695e7133c4abdf8a288fa7881dd`) went through three rounds of distinct-lane adversarial review before promotion. Rounds 1 and 2 (`AR-safewrite-2026-12-11`, `AR-safewrite-2026-12-11-r2`) returned `refuted` — rejecting (a) a universal refusal claim that conflicted with `Seed`'s normal skip on existing entries, (b) proof claims lacking a call-path mechanism for W19 (`accept-platform` does not traverse `seamApplyFaultHook`), and (c) discovery claims whose scan set conflicted with excluded CLI commands such as `overlay_new.go`. The card's `rough_scope` and `success_criteria` were revised in response, and round 3 (`AR-safewrite-2026-12-11-r3`) returned `resolution_supported` with eight non-blocking limitations, four summarized in the owner note: staging exceptions must not become blanket function exemptions, the static pin is non-transitive, `Append` must open non-blocking for bounded FIFO behavior, and Darwin is compile-checked only.
- **Why it mattered:** established structural completeness of the ownership resolution for the `draft → ready` F3 gate and forced explicit scope boundaries before implementation began.
- **Key constraints:** F3 verification establishes structural completeness for that design digest only, never design truth or runtime proof; separation between `build:config-minimal/safewrite-ready-author` and `debate:config-minimal/safewrite-adversarial-reviewer` is nominal by lane only (genuine independence is not structurally established). In implementation, the staging-exception limitation was closed even more tightly by converting the three `seam.go` staging writes to `safewrite.WriteUnderRoot` instead of relying on function-level exceptions, and by using a `go/types` pin.
- **Authority / provenance:** distinct-lane adversarial reviewer (`debate:config-minimal/safewrite-adversarial-reviewer`, `AR-safewrite-2026-12-11-r3`, recorded in `f3_design_readiness`) and coordinator summary in `owner_notes` (2026-12-11). Not an operator statement.
- **Deliberately omitted:** the full verbose text of all four round-3 counter-cases and ten `evidence_checked` entries (their operative constraints are preserved above and in `0719c4e`'s `TestSafewriteStaticPin` and per-site tests).

### Item 8 — Card provenance note (`verbatim`)

decision-item: defer-apply-write-no-follow-toctou#owner_notes[fnv1a:18668c67983e45be] (verbatim)

Provenance: session config-minimal. The H2 fixes slice this card was filed against LANDED as f9d1686 (2026-12-03). The README limit lives at README.agent.md:166-180. The fault-injection seam seamApplyFaultHook (internal/cli/seam.go:307) fires between the preflight and the live apply.

- **Decision / rationale:** anchored this follow-up to its parent commit (`f9d1686`, H2 destination preflight) and identified the pre-existing `seamApplyFaultHook` fault-injection seam used to test post-preflight substitution.
- **Constraints / post-landing drift note:** the verbatim line above preserves the card's exact text as recorded on 2026-12-11; after `0719c4e`, the guarantee/exceptions/pin text spans `README.agent.md:166-253` and `var seamApplyFaultHook` sits at `internal/cli/seam.go:311` (comment starting at `:304`) `[re-derived]`.
- **Authority / provenance:** coordinator provenance note recorded on the task card in session `config-minimal` (2026-12-11). Not an operator statement.
- **Omissions:** none; the full note text is carried verbatim above.

### Item 9 — Dedup audit (`verbatim`)

decision-item: defer-apply-write-no-follow-toctou#owner_notes[fnv1a:969ebfc392c12c70] (verbatim)

Dedup 2026-12-11: no other card covers the apply's write mechanism; defer-017-proposal-delete-wins-permutation scopes the proposal store's delete lock in JavaScript.

- **Decision / rationale:** confirmed at intake/promotion that this card does not duplicate any other local card, specifically distinguishing it from `defer-017-proposal-delete-wins-permutation` (JavaScript proposal-store delete lock, unrelated to Go apply-time writes).
- **Constraints:** intake bar requires dedup before filing/promoting so overlapping cards do not race on the same boundary.
- **Authority / provenance:** coordinator dedup audit recorded on the task card in session `config-minimal` (2026-12-11). Not an operator statement.
- **Omissions:** none; the full note text is carried verbatim above.

### Item 10 — Open question 1: Darwin runtime evidence (`curated`)

decision-item: defer-apply-write-no-follow-toctou#open_questions[fnv1a:fa954b87fbe56444] (curated)

- **Status: STILL OPEN (unanswered).** This closeout does not answer the question.
- **Question preserved:** CI runs only Ubuntu, so cross-compilation supports `"Darwin compile-checked"` only. Is a real-host Darwin receipt available for the targeted leaf-link, FIFO, seed, and regular-file controls, or does `"compile-checked; runtime not demonstrated"` stand as the accepted closeout?
- **Why it mattered:** prevented overclaiming Darwin runtime verification; `SC-10` in the receipt honestly records `result: not-demonstrable` and `verdict: inconclusive`, and `0719c4e` states `"Linux runtime-proven at the assessed tree; Darwin and the other retained targets compile-checked only"`.
- **Key constraints:** do not claim Darwin runtime protection without a real-host Darwin test receipt.
- **Authority / provenance:** coordinator open question on the task card (session `config-minimal`, 2026-12-11); remained unanswered after the operator's `"go"` on 2026-12-11 and remains open at closeout (2026-12-12).
- **Deliberately omitted:** no resolution or operator decision (none was given).

### Item 11 — Open question 2: Ancestor-directory walk follow-up card (`curated`)

decision-item: defer-apply-write-no-follow-toctou#open_questions[fnv1a:de060005b6cc4808] (curated)

- **Status: STILL OPEN (unanswered).** This closeout does not answer the question.
- **Question preserved:** should the ancestor-directory walk covering the eight explicitly excluded directory creates (`W01`, `W03`, `W05`, `W07`, `W11`, `W13`, `W15`, `W18`, which require a pinned descriptor-relative walk) receive its own follow-up task card?
- **Why it mattered:** ancestor-directory substitution sits outside `internal/safewrite`'s final-component guarantee and was explicitly excluded from this slice (`non_goals` and `README.agent.md:249-253`).
- **Key constraints:** filing any new card must pass the intake bar (`resolve-first`) and must not be silently folded into this closed slice.
- **Authority / provenance:** coordinator open question on the task card (session `config-minimal`, 2026-12-11); remained unanswered after the operator's `"go"` on 2026-12-11 and remains open at closeout (2026-12-12).
- **Deliberately omitted:** no decision on whether to file a card (still awaiting disposition).

### Item 12 — Open question 3: `overlay new` exclusion (`curated`)

decision-item: defer-apply-write-no-follow-toctou#open_questions[fnv1a:90214f436fe37622] (curated)

- **Status: STILL OPEN (unanswered).** This closeout does not answer the question.
- **Question preserved:** is the explicit exclusion of the separate `overlay new` command (`internal/cli/overlay_new.go:265-277`, outside the apply path and outside `TestSafewriteStaticPin`'s nine-file scan set) accepted as-is, or does it need its own follow-up card?
- **Why it mattered:** `overlay new` retains direct target-repository `os.WriteFile` calls; documenting it as explicitly excluded (never silently exempted) was necessary to satisfy the F3 adversarial counter-case `CC-r3-excluded-command-versus-scan`.
- **Key constraints:** do not claim `internal/safewrite` protection for `overlay new` unless a separate slice covers it.
- **Authority / provenance:** coordinator open question on the task card (session `config-minimal`, 2026-12-11); remained unanswered after the operator's `"go"` on 2026-12-11 and remains open at closeout (2026-12-12).
- **Deliberately omitted:** no decision accepting or ticketing the exclusion (still awaiting disposition).

## 5. Follow-Ups Carried Forward

Recorded from the gate's DEFERs and the build closeout (not promoted to `docs/planning/backlog.md` here):

1. **Real descriptor write/close failure on `safewrite.Append`:** a real descriptor write or close failure is not exercised end-to-end through `safewrite.Append` (`[reported]`; trigger: when `internal/safewrite/safewrite_unix.go` is next touched).
2. **Unmapped BSD `O_NOFOLLOW` errnos:** `classifyOpenError` (`internal/safewrite/safewrite_unix.go:15-26`) maps `ELOOP`, `EISDIR`, `ENXIO`, and `EOPNOTSUPP`, and does **not** map `EMLINK` (FreeBSD and DragonFly) or `EFTYPE` (NetBSD) `[re-derived]`; therefore no BSD runtime support may be claimed even though those targets sit in the Unix build tag.
3. **Non-Linux runtime not demonstrated:** Darwin, BSDs, and Solaris are compile-checked only (`SC-10` stays `not-demonstrable` / `inconclusive`) `[reported]`.
4. **Slightly broad `WriteUnderRoot` staging wording in `README.agent.md`:** `README.agent.md:187-191` says "staging renderer writes route through `internal/safewrite.WriteUnderRoot`", which is slightly broader than the three staged files written through `WriteUnderRoot` in `internal/cli/seam.go:1670,1881,1905` (`vh-harness-profile.yml`, `opencode.jsonc`, `allowed-commands.js`) `[re-derived]`.
5. **Seed-race diagnostic mislabeling `external_generated`:** `internal/substrate/apply.go:721` sets `o.Note = "project_owned; already exists (preserved)"` on any `ActionProjectSeeded` race where `safewrite.Seed` returns `!created`, which can mislabel an `external_generated` path as `project_owned` `[re-derived]`.
6. **Plain post-apply footer reads:** the five footer-helper read surfaces listed in the exceptions table (`internal/runshape/runshape.go`, `internal/cli/guide.go`, `internal/cli/overlay_list.go` + `internal/overlay/overlay.go`, `internal/cli/roster_seam.go`, `internal/cli/guide_roster.go`) remain plain reads outside this slice `[re-derived]`.

## 6. Process Notes

- **Nine review blocks preceded landing:** eight at the drafting gate and one at the commit gate `[reported]`.
- **Lesson 1 — replace hand-written test dataflow with types + runtime confinement:** a hand-written dataflow analysis inside a test was removed after four rounds of soundness holes and replaced by a runtime-confined primitive (`safewrite.WriteUnderRoot`) plus a type-checked `go/types` pin (`TestSafewriteStaticPin`) `[reported]`.
- **Lesson 2 — replace universal claims with an exact boundary plus exceptions table:** a universal claim ("every post-preflight read is safe") was replaced by the exact guarantee sentence (§2.3) plus the explicit exceptions table after three rounds of finding one more plain read each `[reported]`.

## 7. Findings

- **Commit landed and reachable on `main`:** `type=fact`, `confidence=high`, `source=git merge-base --is-ancestor 0719c4e main` (exit 0) and `git show --stat 0719c4e` (`22 files, +8466/-478`, `Task-Card` trailer present) `[re-derived]`.
- **Receipt-to-commit exact slice binding:** `type=fact`, `confidence=high`, `source=SHA-256 comparison of all 22 receipt rows against git show 0719c4e:<path>` (22/22 match) `[re-derived]`.
- **Classifier inventory is 12 items, not 13:** `type=fact`, `confidence=high`, `source=collectDecisionItems` in `.opencode/scripts/state-lib.js:6022` run on `.local/coordinator/tasks/defer-apply-write-no-follow-toctou.json` (`9 owner_notes`, `3 open_questions`, `0 measured_outcome`, `0 review items`) `[re-derived]`.
- **Two short owner notes cannot take `verbatim`:** `type=fact`, `confidence=high`, `source=collectDecisionRecordStructuralErrors` (`.opencode/scripts/state-lib.js:5596,5952`: `DECISION_HANDLE_MIN_LENGTH = 24`) vs `source:p2-followup` (18 chars) and `studied:2026-12-11` (18 chars) `[re-derived]`.
- **Remaining code-level follow-ups confirmed in committed source:** `type=fact`, `confidence=high`, `source=direct reads of internal/safewrite/safewrite_unix.go:15-26, internal/substrate/apply.go:721, internal/cli/seam.go:1670,1881,1905, README.agent.md:187-191` `[re-derived]`.
- **Runtime suites, A/B, platform compile check, and review-block count:** `type=fact`, `confidence=medium`, `source=build author receipt tmp/agent-runs/config-minimal/receipts/safewrite-verification.md and coordinator brief` (not re-executed in this docs pass) `[reported]`.
- **Design lesson generalization:** `type=inference`, `confidence=medium`, `source=nine-block review history` — bounding claims to exact invariants + exceptions and using `go/types` + runtime confinement converges faster than open-ended AST heuristics or universal read claims `[reported]`.

## 8. Contradictions

1. **Short owner notes vs `verbatim` disposition (gate rule vs prompt guidance):** the task prompt suggested `verbatim` for a source tag (`source:p2-followup`, 18 chars) and study stamp (`studied:2026-12-11`, 18 chars), but `.opencode/scripts/state-lib.js:5596,5952` enforces `DECISION_HANDLE_MIN_LENGTH = 24` on `verbatim` handles while `collectDecisionInventoryProblems` requires a `verbatim` handle to be contained in the item's own text. Neither 18-character note can pass as `verbatim`; both therefore use `curated` with their canonical labels while reproducing their full verbatim text in §4 `[re-derived]`.
2. **`measured_outcome` is `null` on the card:** the task prompt listed `measured_outcome` among items to curate, but `.local/coordinator/tasks/defer-apply-write-no-follow-toctou.json:353` currently has `"measured_outcome": null`, so `collectDecisionItems(card)` returns **12 items** (0 `measured_outcome`). Adding a `measured_outcome` slot now would fail `unknown_item` unless `/task-closeout` passes a non-empty `measured_outcome` string — and if `/task-closeout` DOES pass a non-empty `measured_outcome`, the gate will mint a 13th content-bound `measured_outcome[fnv1a:<hash>]` item that must be added to both the `decision-record` block and this carrier before closeout/retirement `[re-derived]`.
3. **Receipt pre-commit snapshot vs landed commit:** `tmp/agent-runs/config-minimal/receipts/safewrite-verification.md` records `HEAD` `846b9ec` and a 22-file dirty working tree; that exact 22-file slice has since landed as `0719c4e` on `main` (22/22 blob SHA-256 match) `[re-derived]`.
4. **Card `files_in_scope` vs actual 22 landed files:** the card listed `internal/cli/docs.go`, `internal/substrate/apply_writestate_test.go`, `internal/cli/seam_cli_test.go`, and `internal/cli/update_inputs_test.go`, none of which changed in `0719c4e` (keeping the partial-write crux test files unmodified); conversely `0719c4e` added/modified `internal/originhash/originhash{,_test}.go`, `internal/renderstate/manifest{,_test}.go`, `internal/proposals/ledger_test.go`, `internal/cli/accept_platform_test.go`, `internal/cli/seam_postapply_test.go`, and `internal/cli/safewrite_sites_test.go` `[re-derived]`.
5. **Card `constraints[3]` ("byte-identical ... on linux and darwin") vs `SC-10`:** `constraints[3]` asks for byte-identical regular-file output on Linux and Darwin, whereas `SC-10` and `open_questions[0]` honestly establish that Darwin is compile-checked only and not runtime-demonstrated (`not-demonstrable` / `inconclusive`) `[re-derived]` text comparison, `[reported]` execution.
6. **Card `rough_scope` Item 1 ("Keep the two audited atomic stores unchanged") vs `0719c4e` touching `originhash.go` and `manifest.go`:** only the two atomic **writers** (`CreateTemp` + `Rename`) remained untouched; the **readers** (`ReadNoFollow`/`Read`) were hardened to use `safewrite.ReadRegularNoFollow` `[re-derived]`.
7. **Receipt `SC-6` ("open-vs-write error paths byte-identical") vs `0719c4e` commit message on ledger control flow:** `SC-6` summarizes the passing A/B ledger error scenarios, while `0719c4e`'s commit message clarifies that `proposals.Append` now opens after marshaling and per record and propagates `Close` errors, so exceptional control flow is not identical to the prior implementation `[re-derived]`.
8. **Stale line references and disposable brief path on the card:** `owner_notes` #8 cites `README.agent.md:166-180` and `internal/cli/seam.go:307` (now `README.agent.md:166-253` and `seam.go:311`), and `owner_notes` #5 / `f3_design_readiness` cite `tmp/agent-runs/apply-write-no-follow/brief.md`, which is no longer present on disk. Additionally `adversarial_review.reviewer_provenance.date` is `2026-12-12` while `review_id` is `AR-safewrite-2026-12-11-r3` and `task_readied` is `2026-12-11T17:50:41Z` (UTC vs UTC+7 local date) `[re-derived]`.
9. **README `WriteUnderRoot` staging scope, seed-race note, and BSD errnos:** documented as carried-forward follow-ups in §5 rather than smoothed over `[re-derived]`.

## 9. Verification

| Claim | Verifying command/output or source | Verified |
|---|---|---|
| Commit `0719c4e` is reachable on `main` | `vh-agent-harness exec-ro git merge-base --is-ancestor 0719c4e main` → exit 0; `git rev-parse HEAD main` → both `0719c4e179e58124705837a00bde2ed54a6f08da` | yes `[re-derived]` |
| Commit SHA, parent, tree, timestamp, subject, body, trailer, and 22-file `+8466/-478` diffstat | `vh-agent-harness exec-ro git show --stat --format=%H%n%s 0719c4e`; `vh-agent-harness exec-ro git show -s --format=%H%n%P%n%T%n%cI%n%s%n%b 0719c4e` | yes `[re-derived]` |
| All 22 receipt SHA-256 digests equal committed blobs in `0719c4e` | `vh-agent-harness exec node tmp/agent-runs/config-minimal/safewrite-closeout/check_blobs.mjs` → `22/22` matched | yes `[re-derived]` |
| Exact classifier inventory (12 items: 9 `owner_notes`, 3 `open_questions`, 0 `measured_outcome`, 0 review) and FNV-1a IDs | `vh-agent-harness exec node tmp/agent-runs/config-minimal/safewrite-closeout/items.mjs` importing `collectDecisionItems` & `decisionItemId` from `.opencode/scripts/state-lib.js` | yes `[re-derived]` |
| `DECISION_HANDLE_MIN_LENGTH = 24` forces `curated` on `source:p2-followup` and `studied:2026-12-11` | Direct read of `.opencode/scripts/state-lib.js:5596,5946-5960,6199-6210` | yes `[re-derived]` |
| Exact guarantee sentence and 10-row post-preflight read exceptions table | Direct read of `README.agent.md:175-253` | yes `[re-derived]` |
| `internal/safewrite` primitives, static pin rules/limits, intended behavior changes, and follow-up code facts (`classifyOpenError`, `apply.go:721`, `seam.go` 3 `WriteUnderRoot` calls) | Direct read of `internal/safewrite/{safewrite,safewrite_unix,safewrite_other,safewrite_test}.go`, `internal/proposals/ledger.go`, `internal/renderstate/diff.go`, `internal/substrate/apply.go`, `internal/cli/{seam,update,accept_platform_write_inplace}.go` | yes `[re-derived]` |
| Ten `behavioral-closure` fence tokens match receipt verbatim | Pre-check script `tmp/agent-runs/config-minimal/safewrite-closeout/precheck.mjs` byte-for-byte comparison against `tmp/agent-runs/config-minimal/receipts/safewrite-verification.md` | yes `[re-derived]` transcription only |
| Working-tree `decision-record` pre-check (structural rules, exact 12-item inventory, anchor + all 12 handles in working-tree carrier) | `vh-agent-harness exec node tmp/agent-runs/config-minimal/safewrite-closeout/precheck.mjs` (working-tree pre-check only; committed-blob check can pass only after commit) | yes `[re-derived]` working tree only |
| Gate `approve` unanimous + Spec axis; nine review blocks (8 drafting, 1 commit); two process lessons | Coordinator's brief | no — `[reported]`, not independently re-verified |
| All validation commands (`gofmt`, `go vet`, targeted + solo `go test ./... -count=1`, `make test-js`, `make build`, zero-config `update --dry-run`/`make update`/`doctor`/`accept-platform`, 41-assertion A/B, `platform_check.sh`, `make test-e2e-review-roster`) | `tmp/agent-runs/config-minimal/receipts/safewrite-verification.md` | no — `[reported]`, no commands re-executed here |
| Non-Linux runtime protection (`SC-10`) | Receipt §Platform Evidence & `SC-10` (`not-demonstrable` / `inconclusive`) | no — `[reported]`, no non-Linux host available |
