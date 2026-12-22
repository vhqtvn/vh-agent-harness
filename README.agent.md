# vh-agent-harness — agent operating manual

You are an AI agent operating `vh-agent-harness`, a single static binary that
installs and manages a repo-resident agent harness. This file tells you how to
drive it. The binary is self-guiding: **when in doubt, run `vh-agent-harness
guide` (or `guide --json`)** — it reports the current state and the exact next
steps. This document is the static reference behind that.

Running `vh-agent-harness` with **no arguments** prints the root help (exit 0):
a static command-surface map, the agent-orientation block, the upgrade loop, and
a pointer to `guide`. It is the quick orientation view; `guide` is the dynamic,
repo-aware advisor.

## The loop

```
guide            → detect state + next steps   (run this first, any repo)
install/update   → apply changes               (always preview with --dry-run first)
doctor           → verify health
```

Everything is idempotent and fail-closed: a re-run does not double-apply, and an
ambiguous/unsafe plan aborts before writing.

`vh-agent-harness <cmd>` is a binary subcommand (runs anywhere, in any shell);
`/<cmd>` is an agent slash-command (only inside an OpenCode session).

## Phases `guide` reports

- **greenfield** — no harness here. → `install --name <Name> --slug <slug>`
  (seeds the FULL surface by default; `--minimal` for the lean shape).
- **adoptable** — an existing `.opencode` not yet managed by vh-agent-harness.
  → `install` adopts it; managed files are refreshed, your project-owned files
  preserved. Preview with `--dry-run` first.
- **installed** — configure: write the mission, add overlays, set the runtime,
  add deny-rules, then `update`.

## Upgrade loop (after a binary self-update)

When the binary itself changes (`self-update` pulled a new release), re-render the
corpus and verify health in this order:

```
vh-agent-harness self-update      # pull the new binary
vh-agent-harness update --dry-run # ownership-safe preview of the re-render
vh-agent-harness update           # applies platform_managed + active overlay_extension
vh-agent-harness doctor           # lint the result
```

Read doctor's `output-cap-pack` line. A **WARN** there means a configured
provider or model is one the `zai-max-output-tokens` pack would cap (see
"Shipped overlay packs") but no output-cap pack is in effect — an EXISTING
install or `install --minimal` receives only the inert core shim. When the
project wants that cap, follow the remedy the line prints (add the pack under
`overlays:` in `.vh-agent-harness/vh-harness-profile.yml`, run
`vh-agent-harness update`, restart opencode); when it does not, write the
opt-out file the line names as a regular file
(`.opencode/repo-configs/maxoutputtokens-zai.json`, `{"enabled": false}`) and
the hint stops. Nothing is enabled on the project's behalf, and nothing runs
`doctor` for you: the hint reaches whoever runs this loop or reads the
`update` footer.

To see what changed in a release and how to migrate, inspect its migration note
(see "Common tasks" → "Inspect migration notes for a release").

Across many repositories, run the same loop once over an allowlist instead of
once per checkout: `vh-agent-harness fleet preview`, then `fleet apply`, then
`fleet list` to confirm (see "Common tasks" → "Refresh & migration").

## Golden rules

1. **Preview before applying.** `install --dry-run` / `update --dry-run` print
   the per-file plan for the managed render (overwrite / unchanged / seed /
   preserve / managed-diverged / reconcile / conflict) and write nothing. Read
   it before the real run. The plan is NOT a complete list of what the real
   run writes: every post-apply step is skipped by a dry-run and none of them
   appears in the plan. The EMPTY per-agent model selectors
   (`.local/config/agent-model/<name>`), the default `run-shape.yml`, the
   `AGENTS.md` compose, the always-on context doc
   (`.vh-agent-harness/docs/opencode-session-workflow.md`), and the
   lineage / rendered-outputs bookkeeping are written only by a real
   `install`/`update`.
2. **Do not hand-edit a `platform_managed` file unless you mean to keep the
    edit.** `update` overwrites a `platform_managed` file **only when it is still
    the bytes the platform last wrote** (the recorded origin hash). If you have
    edited it, `update` **preserves your edit** (`managed-diverged` — ownership
     has effectively transferred to you) and will not clobber it. To re-baseline
     (accept the platform's version again for one path): run
     `vh-agent-harness accept-platform <path>` — it writes the platform bytes and
     advances the origin (live-first, then sidecar atomic rename; not a
     cross-object transaction, but a rejected path touches nothing). An entry
     at the path that is not a regular file (a symbolic link, a directory, a
     named pipe, a socket) is refused under every form — a named path, `--all`,
     `--stale-only`, and `--dry-run` — and the platform bytes are never written
     through a symbolic link: that would overwrite whatever the link resolves
     to, not the named path — `accept-platform` writes through
     `internal/safewrite.Overwrite` (`O_NOFOLLOW|O_NONBLOCK` open without
     truncation, descriptor `Fstat` regular-file validation before truncate and
     write on supported Unix targets; fails closed with `ErrUnsupported` on
     unlisted platforms, with no rename fallback). What is
     guaranteed about an entry that is not a regular file is exactly this.
     The readers that only report — the drift computation behind `diff` and
     the `preflight` command's drift check, the cohort sweep, `doctor`'s
     `managed-drift`, and `accept-platform --all --stale-only`'s enumeration
     — inspect a managed entry (`os.Lstat`) before they read it, so to them
     a named pipe at a managed path is reported, never blocked on: `doctor`
     FAILs `managed-drift` and `diff` lists `non-regular-entry`, each naming
     the path and the kind. The leaf prompt's source is inspected before it
     is read: an entry there that is not a regular file is refused while a
     seat is declared — never opened, never followed (the review-roster
      section below). `update` and `install` refuse the whole run before
      anything is written into the target when a destination of the apply's
      plan — a path it stages to write, create, seed or preserve, the lineage
      record, the origin-hash store, a directory the plan would write into,
      or a path a step AFTER the managed files writes: the always-on context
      documents under `.vh-agent-harness/docs/` (and that directory), the
      composed `AGENTS.md` at the root (exactly when the project adopted the
      mission split), the proposal ledger and the rendered-outputs manifest —
      is not a regular file (or a directory where one belongs) (`update
      --dry-run` previews the refusal), naming each path, its kind, what
      would have been written there and the remedy. A symbolic link is such
      an entry wherever it points, inside the repository or out: the preflight
      never follows one. Every live apply-time file write — managed and overlay
      overwrites, armed merges, lineage, the context documents, the composed
      `AGENTS.md`, the proposals ledger, and `accept-platform` — routes through
      `internal/safewrite` (`Overwrite` or `Append`: `O_NOFOLLOW|O_NONBLOCK`
      open without truncation, descriptor `Fstat` regular-file validation
      before truncate/write; fail-closed on unlisted platforms), so a symbolic
      link or other non-regular entry swapped in at the final component after
      that inspection is refused and never written through; the project seeds,
      the run-shape seed, and the agent-model seeds use `internal/safewrite.Seed`
      (`O_CREAT|O_EXCL|O_NOFOLLOW|O_NONBLOCK`, not check-then-write `os.Lstat`),
      so any entry already at one of those paths — a symbolic link included,
      live or dangling — hits `EEXIST` and is preserved as a normal skip rather
      than refused or followed. The harness profile
      (`.vh-agent-harness/vh-harness-profile.yml`)
      is inspected before it is opened by the readers `update`,
      `update --dry-run`, `doctor`, `diff` and `accept-platform` use, and
      by the fleet: an
      entry there that is not a regular file — a symbolic link included,
      which is never followed — refuses the command, naming the path, the
       kind and the remedy. For the fleet the repository is `refused` —
       `fleet preview` and `fleet apply` report it with the same refusal
       in its reason and never take it to the update path; `fleet list`
       names the entry the same way.
       The update path's project-owned inputs —
      `.vh-agent-harness/AGENTS.mission.md`,
      `.vh-agent-harness/docs-overrides.yml`, and
      `.vh-agent-harness/project.config.json` — are inspected the same way
      before they are opened: an entry there that is not a regular file (a
      directory, a named pipe, a socket, a device) is never read — `update`
      (live and `--dry-run`), the fleet, `install` (inside its apply) and
      `docs` refuse before writing anything, naming the path, the kind and
      the remedy; `guide` warns and proceeds; `doctor`'s `agents-composition`
      skips. For those three inputs a symbolic link is followed only when
      its target is a regular file (a dotfiles manager may link it) and is
      refused otherwise. The managed `.vh-agent-harness/AGENTS.core.md`
      beside the mission is a different case: it is a managed DESTINATION, so
      both the apply's destination preflight AND the composition reader
      (`readManagedCoreInput` -> `internal/safewrite.ReadRegularNoFollow`,
      shared by `composeAgentsMd` and `doctor`'s `agents-composition`) refuse
      EVERY symbolic link and other non-regular entry there without following
      or opening it — naming the path and entry kind and aborting composition
      (`update --dry-run` previews the preflight refusal; only
      `AGENTS.mission.md`, `docs-overrides.yml`, and `project.config.json`
      retain the operator-input symlink-to-regular-file exception). Known
      limits, listed here as follow-ups and NOT guarantees: the ownership
      overrides are read with an ordinary read before the destination
      preflight; the root `AGENTS.md` `doctor` compares and `doctor`'s other
      checks (armed schema, skills, packs and config) read their inputs with
      ordinary reads; `install`, `overlay new`, `overlay list` and `guide`
      read the profile with an ordinary read; and every preflight inspection
      is a step of its own ahead of the read or write it guards.

      **Final-component write & read guarantee.** Each in-scope write site,
      and each read on an in-scope site's own path that runs between the
      preflight and that write, is no-follow, non-blocking, and
      regular-checked. Specifically, for live apply-time file writes
      (`update`, `install`, `fleet`, `accept-platform`), final-component
      protection is enforced at the write itself through `internal/safewrite`
      (`O_NOFOLLOW|O_NONBLOCK` without truncation followed by descriptor
      `Fstat` regular-file validation before truncate/write for `Overwrite`
      and `Append`; `O_CREAT|O_EXCL|O_NOFOLLOW|O_NONBLOCK` for `Seed`, which
      treats any pre-existing entry as a normal skip rather than a refusal;
      fail-closed `ErrUnsupported` on unlisted platforms), so a symbolic link,
      directory, or named pipe swapped in at the leaf after preflight is
      refused (or skipped for seeds) and never written through; staging
      renderer writes route through `internal/safewrite.WriteUnderRoot`
      (runtime confinement via `filepath.IsLocal`, cleaned-root prefix check,
      no-follow parent creation, and no-follow leaf write) rather than a
      static-pin exemption; and the in-scope live reads between preflight and
      write — managed-file planning reads (`buildLiveState`,
      `managedUpToDateChecked`, `regularFileExists`), armed-merge live reads,
      origin-hash store reads (`originhash.ReadNoFollow`), rendered-outputs
      manifest reads (`renderstate.ReadNoFollow`), post-preflight lineage
      reads (`lineage.ReadNoFollow`, including composed `AGENTS.md` template
      evaluation via `installRenderAnswersNoFollow`), managed core reads
      (`readManagedCoreInput` for `AGENTS.core.md`), live-entry reads
      (`readLiveEntry`), W17 prune-orphan digest reads
      (`readDiskDestination`), and `accept-platform` live-state reads — route
      through `internal/safewrite.LstatRegularNoFollow` and
      `internal/safewrite.ReadRegularNoFollow` (so a substituted FIFO,
      symlink, directory, or socket is refused without blocking or following
      and never lets lineage advance over an unsafe destination). The
      rendered-outputs manifest and origin-hash store retain
      exclusive-temp-plus-rename publication (replacing the directory entry
      without following a link).

      **Explicit post-preflight read exceptions** (paths on `update`,
      `install`, `fleet`, or `accept-platform` that follow a link or read
      plainly after preflight):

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

      A type-checked `go/types`
      static pin (`TestSafewriteStaticPin` in
      `internal/safewrite/safewrite_test.go`, stdlib-only using
      `importer.ForCompiler(..., "source", nil)`) enforces four rules over the
      nine apply-path files (`internal/substrate/apply.go`,
      `internal/lineage/lineage.go`, `internal/proposals/ledger.go`, and
      `internal/cli/{seam,seam_inventory,docs,update,accept_platform,accept_platform_write_inplace}.go`):
      Rule 1 rejects any direct call resolving to the 12 write-family `os`
      functions outside an exact allow-list of excluded directory creates,
      host-temp staging lifecycle calls, and the W17 orphan unlink; Rule 2
      rejects any non-call reference to a write-family `os` function across all
      files of `internal/cli`, `internal/substrate`, `internal/lineage`, and
      `internal/proposals` (scanned or not) outside a short exact allow-list
      (currently `pauseRenameFile` in the excluded `pause-new-work` command);
      Rule 3 rejects any indirect call in the scan set whose callee type is a
      receiverless write-capable signature (compared against the type-checked
      `os` package on parameter and result types) outside the allow-listed
      `writeAcceptLiveNoFollow` test seam, and fails conservatively whenever a
      callee's type is invalid or cannot be determined; and Rule 4 verifies that
      every scan-set function containing an allow-listed call is called only
      from the scan set with exact repo-wide reference counts. The pin is not
      transitive and its coverage claim is limited to that nine-file scan set
      (plus the whole-package Rule 2 check across those four packages). Known
      residuals remain outside final-component protection: ancestor-directory
      substitution (including directory creates and `accept-platform` parent
      symlinks), hard-link aliases, concurrent regular-file writes (and the
      concurrent regular-file read/unlink window on `update --prune-orphans`),
      and excluded non-apply commands such as `overlay new`.
      Remove or move the entry aside by
      hand first; where `update` then keeps the removed path absent as a
      deletion, `accept-platform <path>` puts the platform bytes back; a path
      written after the managed files is written again by the next `update`.
     You do NOT
     edit `origin-hashes.json` (it is binary-owned). Deleting the file alone
     will NOT work (a deleted managed file is also preserved as
     consumer-deleted). To keep an edit durable across updates, route by shape:
     an overlay pack (`.vh-agent-harness/overlays/<pack>/`) fits NEW unit paths
     only (a pack cannot shadow a builtin at the same path — fail-closed); an
     edit at an EXISTING rendered path needs a raise to `project_owned` in
     `.vh-agent-harness/harness-ownership.yml` with the per-release re-check +
     re-apply burden. When the platform's
     version of an edited file has ALSO changed since the base your edit
    diverged from ("both moved"), `update` marks the path
    `[consumer-edit, platform-also-changed]` and prints a stale-preserve
    warning — the preserved file did NOT receive that update's platform
    changes, so dependent runtime files or documentation updated by the
    release may no longer match it — and `doctor` reports
    `preserved-stale-vs-corpus` at WARN (never a FAIL). Reconcile via
    `docs/ai/preserved-managed-reconciliation.md`, and never run bare
    `accept-platform` on such a path before safeguarding the local edit. To
    change managed behavior
    without editing the file, use a seam: overlay, profile, run-shape, mission,
    project deny-rules, or a raise-only ownership override.
3. **Edit config under `.vh-agent-harness/`, not the rendered `.opencode/` tree.**
   The `.opencode/` tree is generated; your inputs live in `.vh-agent-harness/`.
4. **Prefer `--json`** where offered (`guide --json`) for reliable parsing.

## Configurable files

The harness does **not** scatter `*.example` scaffolds into the repo. Discover
and print any file's doc/template on demand:

```
vh-agent-harness example                 # list every configurable file
vh-agent-harness example <path>          # print one file's doc/template
vh-agent-harness example <path> > <path> # create it, then edit
```

This list is authoritative (it mirrors `vh-agent-harness example`). Paths are
real target locations.

| File | What to do |
| --- | --- |
| `.vh-agent-harness/project.config.json` | Fill `project.mission_summary` + `architecture_summary` (and `db_user`/`db_name` if used). Resolved into the seeded `CLAUDE.md`/`Makefile` at install — **create + fill it BEFORE `install`** (those seeds are written once). A field that does NOT apply (e.g. `db_user`/`db_name` when there is no database) may be set to a blessed N/A sentinel — `none` / `n/a` / `null` / `na` (case-insensitive; string form only — write `"null"`, not bare JSON `null`): it renders empty and silences the `token(s) UNRESOLVED` warning for that field. |
| `.vh-agent-harness/AGENTS.mission.md` | Write the project's domain mission/architecture/rules; composed into root `AGENTS.md` on `update`. |
| `.vh-agent-harness/vh-harness-profile.yml` | (armed, seeded) Select features + `overlays: [<pack>]` (S3). |
| `.vh-agent-harness/run-shape.yml` | (seeded host-shell) Set runtime `backend:` (`host-shell`/`docker-compose`/`proxy`) + `compose_file`/`default_service` or `proxy_command`; lifecycle hooks/verbs (S4). |
| `.vh-agent-harness/harness-ownership.yml` | (optional; not seeded) Raise-only ownership overrides — create only to take a managed file to `project_owned`. |
| `.vh-agent-harness/product-prefixes.json` | (optional; not seeded) Declare the product-code surface (directory prefixes) for the coordination cross-boundary-slice hint. Absent or malformed → monorepo default `apps/` + `packages/`; create only for a non-monorepo layout (e.g. `src/`). Read at runtime by `coordination-hints-lib.js` (not the render seam). |
| `.vh-agent-harness/overlays/<pack>/` | Project overlay: `agents/`, `commands/`, `skills/`, `opencode-append.jsonc`, `permission-pack.jsonc`, `callable-graph-snippet.md`. |
| `.opencode/repo-configs/forbidden-patterns.project.js` | (seeded blank) Project deny-rules. A rule is `{ id, re, allowIf?, why }` — `re` is a RegExp run on the raw command string, `allowIf` an optional carve-out RegExp, `why` the reason shown at the deny (import builders from `forbidden-patterns.core.js`; a rule without a working `re` makes the engine throw on every command that reaches that rule — one not already denied as file authoring or by any earlier rule in the list). |
| `.opencode/repo-configs/review-tiers.json` | (optional; not seeded) Commit-reviewer panel roster override on the legacy path — shipped recipe file (copy/edit to configure panel composition; see "Commit-reviewer panel" below). A live review reads it only while no compiled roster is active (see "Review roster compiler" below). |
| `.opencode/repo-configs/review-roster.json` | (optional; not seeded) Repo-level declaration file for the opt-in review-roster compiler — shipped recipe file (copy/edit; see "Review roster compiler" below). Read only while `core/review-roster` is selected; the harness never writes it. |
| `.opencode/repo-configs/maxoutputtokens-zai.json` | (optional; not seeded, never rendered) Per-project opt-out of the `zai-max-output-tokens` output-token cap — shipped recipe file (`vh-agent-harness example .opencode/repo-configs/maxoutputtokens-zai.json > .opencode/repo-configs/maxoutputtokens-zai.json`; live body `{"enabled": false}`). Read whenever the installed pack plugin is loaded — a rendered copy stays on disk and keeps loading after the pack is deselected; selecting the pack controls future rendering. Read on every request; absent = the cap policy is on. Also read, read-only, by `vh-agent-harness doctor` (`output-cap-pack`): a regular file with the policy off silences that check's hint. Not gitignored. See "Output-cap opt-out" below. |
| `.vh-agent-harness/config-transform.mjs` | (seeded blank) Project permission transform (F-intent). Returns typed `permissionPatches` merged into every render. NO raw config mutation. See "Permission transform (F-intent)" below. |
| `.vh-agent-harness/config-transform.core.mjs` | (regenerated) Harness-owned types + Decision constants + builder helpers for the transform. Import, do not edit. |
| `.opencode/plugins/compaction-primitives.project.md` | Project compaction-recovery block (operational primitives an agent needs after context loss). This is documentation of a block the core plugin omits; a project carries its own block in an overlay plugin or in `docs/ai/codebase-operational-primitives.md`, which the core block points to. The core plugin `.opencode/plugins/compaction-primitives.js` injects one fixed block and reads no project file. It could not be loaded from `cf56ef8` (2026-06-27 — a docs-pointer edit left two unescaped backticks inside its template literal) until the 2026-12-21 repair; since then the module passes `node --check` and its hook pushes the block when called directly, but injection by a restarted OpenCode session has not yet been observed. Any OpenCode process that started while the broken plugin was installed keeps running without the block until it is restarted. |
| `docs/coordination/LANES.yaml`, `docs/coordination/ROLES.md` | Coordination lanes/roles — define project-specific ones or keep the generic set. |
| `.local/cleared-assumptions.yaml` | Operator-state ledger of cleared assumptions (usually operator-maintained). |

Not in that table because they live outside the repo — the user-level
configuration files (under `$XDG_CONFIG_HOME/vh-agent-harness/` when that
variable is set to an absolute path, else `~/.config/vh-agent-harness/`):

| User-level file | Role |
|---|---|
| `review-roster.json` | (optional; not seeded) The review-roster compiler's user-level declaration file (user layer; read only in `inherit` mode). It shares the schema — and the shipped recipe — of the repo-level file above. |
| `fleet.json` | (optional; not seeded) The `fleet` allowlist: the repositories `fleet list` / `preview` / `apply` may run over (see "Run the update across many repositories"). Strict JSON; see that section for the schema. |

The harness never writes or seeds either one; see "Review roster compiler" and
the `fleet` section below.

Do **not** edit: `lineage.yml` (binary-owned), `origin-hashes.json` (binary-
owned: records per-file origin hashes for the three-way update sync — use
`vh-agent-harness accept-platform <path>` to re-baseline a preserved managed file,
never hand-edit the sidecar), `AGENTS.core.md` (managed compose source), or
anything under `.opencode/` that is `platform_managed` — unless you intend to
keep the edit (see golden rule #2: a hand-edited managed file is preserved, not
overwritten, and `origin-hashes.json` is how the platform remembers your edit is
yours). One deliberate exception to "preserved, not overwritten": in repos that
adopted the core/mission split (a `.vh-agent-harness/AGENTS.mission.md` exists),
the root `AGENTS.md` is a GENERATED artifact — `update` re-composes it from
`AGENTS.core.md` + `AGENTS.mission.md` unconditionally, so hand edits to the
root file are discarded by design (doctor's `agents-composition` check WARNs on
divergence; edit the sources, not the composition).

### `vh-harness-profile.yml` field contract

The selection fields and what they mean (implemented in
`internal/cli/profile.go`):

| Field | What it does |
| --- | --- |
| `profile:` | Enum preset. `minimal` / `coordination` / `web` → baseline-only (the 8 universal agents); `supervised` → baseline + `core/gated-commit` + `core/debate` (the gated-commit and debate clusters). Unknown enum value → baseline-only (safe default). |
| `capabilities:` | Explicit opt-in. A list of capability IDs (e.g. `core/release`) **unions onto** the `profile:` preset — it adds, never replaces. So `profile: minimal` + `capabilities: [core/debate]` = baseline + debate. |
| `overlays:` | Expert-override pack selection (e.g. `overlays: [release]`). Renders the named pack(s) directly; capability IDs implied by a listed pack's manifest are also folded into the resolver selection, so the two paths converge. |
| `modules:` | **Deprecated.** A non-empty `modules:` list emits a one-line warning on every render (update/doctor/inventory) nudging migration to `profile:` + `capabilities:`. Still parsed for backward compat (existing profiles keep working); the values carry no effect. |
| `review_roster:` | (optional block) Mode for the opt-in review-roster compiler: `review_roster: { mode: disabled \| inherit \| repo-only }`. Absent = `inherit`. Validated on every render: `inherit` or `repo-only` while `core/review-roster` is NOT selected, or `disabled` while it IS selected, is a hard error. A malformed block — a `mode` outside the enum, a missing or non-string `mode`, an unknown key — fails `vh-agent-harness update` with a diagnostic that names the profile path and the offending value; the roster mode is never silently treated as unset. Two whole-profile problems are exceptions to that convention: a profile that exists but cannot be read, and one that cannot be parsed, fail the render (the diagnostic names the profile path). Other profile problems keep the documented degrade-to-baseline convention and are reported by `doctor`, with one roster-specific consequence: while `core/review-roster` is listed together with a valid `review_roster` block, such a defect also fails `update` with the real schema error (`... is invalid outside review_roster: ...`), because the degraded selection would otherwise be misreported as "capability not selected". See "Review roster compiler" below. |

`profile:` is the normal knob. Reach for `capabilities:` when you want one extra
cluster without switching preset; reach for `overlays:` only as an expert
override to force-render a pack regardless of capability resolution.

### Opt-in core capabilities

The catalog ships six capabilities today. Two are pulled in by the
`supervised` preset (`core/gated-commit`, `core/debate`); two are opt-in only
(`core/media-perception`, `core/worker-read-only`); and two drive the
review-roster compiler (`core/review-roster`, `core/review-session-model-fallback`
— the compiler and the live review consumers of its roster; see "Review roster
compiler" below):

| Capability ID | Provides | In preset? | What it does |
| --- | --- | --- | --- |
| `core/gated-commit` | `commit-message`, `commit-reviewer`, `commit-reviewer-a..e`, `committer` | `supervised` | The gated-commit protocol (commit-message drafting, tiered cascade review, committer-exclusive git mutations). The cluster registers 5 leaf seats (bounded-B pool); the default active roster is 3+1 on a..d. |
| `core/debate` | `debate`, `debate-proposer`, `debate-critic`, `debate-synth`, `solution-brief` | `supervised` | The multi-model debate pipeline plus the solution-brief wrapper. |
| `core/media-perception` | `media-perception` (agent + caller-facing skill) | none (opt-in) | A single read-only perception specialist that inspects media (image, diagram, chart, video, document/PDF, audio). For local media, callers pass BOTH `@file <path>` (bytes) and `path:` (locator); for remote media, `url:`. Parent-session attachments do NOT auto-propagate to a task child. |
| `core/worker-read-only` | `worker-read-only` (dynamic worker leaf) | none (opt-in) | A prompt-scoped read-only worker leaf for bounded repository inspection, path tracing, evidence extraction, and state observation when the dispatch itself completely defines the scope and no durable specialist process is required. `delegateFrom` is `build`, `coordination`, `project-coordinator` (researcher deliberately excluded — it is not a perception specialist, and a researcher already holds the read-only inspection surface itself). Read-only boundary: deny `edit`/`task`/`webfetch`/`skill`, deny-all task (no outbound delegation), candidate-only return; carries NO `exec-sandbox` grant, so it is deliberately narrower than `researcher`/`repo-explorer`/`media-perception` (cannot run arbitrary code). It DOES carry `defer-triggers` — the no-arg contained wrapper that runs ONLY the canonical DEFER-trigger predicate checker (no caller-controlled exe/script/mode), which fits its trigger-currency inspection charter without promoting it to Level B. |
| `core/review-roster` | none by itself (one agent block per DECLARED reviewer seat) | none (opt-in; ledger decision **default-out**) | Compiles sparse, layered reviewer declarations (shipped base → user-level file → repo file) into ONE effective roster at `.opencode/config/effective-review-roster.json`, and emits an agent block plus a `commit-reviewer` delegate edge for each project-named declared seat. While a compiled roster is on disk (`roster.compiled: true`), the commit-reviewer orchestrator prompt INSTRUCTS the live review to read that file ALONE as the single source of tiers, leaves, roles, and lenses, and to key every leaf result on the seat's FULL agent ID; the reference loader does read it that way. Whether a live session follows that instruction is unverified; the scripted-model canary proves the dispatch mechanics only (see "Review roster compiler" below). Unselected ⇒ the compiler is bypassed entirely and the render is unchanged, except that a stale compiled artifact left by an earlier opt-in is reset to the uncompiled placeholder on the next `update` (only a parseable `roster.compiled: true` document — anything else at the path is left untouched; `doctor` names the manual remedy). |
| `core/review-session-model-fallback` | none | none (preset); **in the frozen full recipe** for new greenfield installs (ledger decision **default-in**) | Lets a reviewer seat whose model is unresolved inherit the calling session's model. It acts only inside a compiled roster (`core/review-roster` selected): there an unresolved seat's agent block carries NO `model` key and the review output MUST disclose the inheritance by seat — those seats are same-model reviews, never multi-model corroboration. Without this capability an unresolved seat keeps its `{file:./.local/config/agent-model/<id>}` reference and the orchestrator's model preflight refuses the whole dispatch while that file is missing or empty. Without a compiled roster the capability has no effect, so existing installs and every preset are unchanged. |

Select `core/media-perception` by adding it to `capabilities:`:

```yaml
profile: minimal         # or supervised
capabilities:
  - core/media-perception
```

Select `core/worker-read-only` by adding it to `capabilities:`:

```yaml
profile: minimal         # or supervised
capabilities:
  - core/worker-read-only
```

When unselected, the worker-read-only agent block is absent from
`opencode.jsonc` and the three inbound caller edges (`build`, `coordination`,
`project-coordinator` → `worker-read-only`) are dropped by the permission
emitter's present-agent filter — so an unselected capability leaves zero
dangling edges. (Unlike `media-perception`, there is no caller-prompt
conditional block: the routing decision between a named specialist and the
worker is a process-vs-scope judgment the caller already carries, not a
gated skill load.)

When unselected, the agent block is absent from `opencode.jsonc` and the four
inbound caller edges (`build`, `coordination`, `project-coordinator`,
`researcher` → `media-perception`) are dropped by the permission emitter's
present-agent filter — so an unselected capability leaves zero dangling
edges. Additionally, each caller's prompt carries a conditional block (the
source `*.md.tmpl` resolves `{{ if .capabilities.media_perception }}` at
render time): when the capability is NOT selected, the callers' DISABLED
branch instructs them to NOT load the skill, NOT delegate or probe through
trial task calls, and to state honestly that media understanding is
unavailable in the current configuration (asking the operator to enable the
capability or provide an accessible `path:`/`url:` they can perceive
directly). This prevents the failure mode where a caller holds a screenshot,
self-refuses "I can't read the image," and does not know the specialist
exists.

#### Gated-commit capability condition (git routing guidance)

`core/gated-commit` is the one capability whose WORKFLOW GUIDANCE (routing
doc, AGENTS core, agent prompts, command footers, denial messages) ships
unconditionally while its PERMISSION WIRING (the `committer` /
`commit-message` / `commit-reviewer` agent blocks and every `committer` task
edge in `opencode.jsonc`) is emitted only when the capability is selected.
The guidance is therefore capability-conditional on every surface:

- **Selected** (`supervised`, or `capabilities: [core/gated-commit]`): the
  reviewed committer route applies unchanged — delegate commits to
  `committer` through the gated-commit protocol.
- **Not selected** (e.g. `minimal`): the committer agents are NOT wired —
  delegation denies. Guidance and every denial message then instruct the
  agent to STOP (never probe the route, never fall back to raw git — the
  raw-git denial is unconditional on every profile), PRESERVE the work
  uncommitted, REPORT "gated-commit capability not selected; automated
  committing unavailable" in the closeout, and REQUEST separately-authorized
  activation (`capabilities: [core/gated-commit]` in
  `vh-harness-profile.yml` — narrower than switching to `supervised`) or
  operator handling. The full contract lives in
  `.opencode/docs/git-execution-routing.md` → "Capability condition".

Two advisory diagnostics make the selection-to-wiring state visible (never
blocking):

- `doctor` → `capability-coherence` (LIVE files on disk): PASS for
  coherently-unselected (healthy, no nag) and for selected-and-wired; WARN
  when the capability is selected but an agent block or a required caller
  task edge is missing from the live `opencode.jsonc`; INFO for hand-wired
  residue without selection or an unreadable config. Findings carry an
  unconditional restart caveat — doctor observes files, not the running
  opencode process; if a session predates the config, restart it to load the
  new permissions.
- `install` / `update --dry-run` (PROSPECTIVE): the same check lints the
  STAGED `opencode.jsonc` this update proposes to write, warning on
  selected-but-missing wiring or unselected residue in the emitted output —
  catching emitter regressions before they land. Dry-run remains a pure
  preview (no writes).
- If an update PRESERVES your locally-edited
  `.opencode/docs/git-execution-routing.md` (managed-diverged — never
  clobbered), a stderr note calls out that the routing guidance changed to
  the capability-conditional model so you can re-adopt the new wording
  deliberately.

**Operator escape hatch (`SKIP_COMMIT_GATE`) — explicit staging required.**
If the gated-commit mechanism locks up, the operator-only bypass documented
in AGENTS.md ("Escape hatch") applies: clear the gate lock and index, then
`git add` the deliberate path list, then `SKIP_COMMIT_GATE=1 git commit`.
The gate never stages implicitly — an empty index is refused with guidance
(stage explicit paths, then retry). Agents must never take this path; the
sanctioned agent route is always the `committer`.

**Gate-wrapper `revert` — committer-only.** `.opencode/scripts/commit-gate.sh
revert <paths>` restores the named paths to HEAD with no commit-gate lock, CAS,
or private index — the restore replaces both the working-tree and the staged
content of those paths — and it is a gate command. In the SHIPPED permission
tables (core plus the `release` pack) only the `committer` has a prompt-free
allow; no other shipped agent has a sanctioned self-service route: `build`'s
bare attempt falls to its own `"*": "ask"` wildcard — an operator prompt at
most, never prompt-free — every other shipped agent resolves to `deny`, and
shell-guard denies every executing `vh-agent-harness exec`-wrapped spelling of
a gate wrapper for every agent (only the inert `bash -n` / `cmp` exec forms
and the native `vh-agent-harness accept-platform` / `diff` path-operand forms
pass). A non-committer session therefore has no in-session revert route:
leave a stray file it does not own alone (the committer's private-index
staging excludes it from that session's commit) or hand the exact path list to
the `committer` or the operator; writing HEAD bytes over the file by another
route is not a sanctioned substitute. Gate-EXEMPT agents carry no gate key on
purpose — the emitter's design note (`internal/permconfig/tables.go`,
`CoreLocationRules`) is that no gate deny may be emitted for these agents, so
that none can shadow the committer's allow in a delegated session — so for
them a gate command falls to the `"*"` wildcard. In the shipped tables these
are the four CORE ones (`build` → `ask`; `coordination`,
`project-coordinator`, `docs-steward` → `deny`) plus the `releaser` while the
`release` pack is active (→ `deny`); the exemption protects the committer, it
grants nothing. An overlay pack may declare further gate-present or
gate-exempt agents; each one follows its own declared gate and wildcard
decisions.

#### Commit-reviewer panel: bounded-B roster (5 shipped seats)

The tier-cascade review cluster ships FIVE leaf seats
(`commit-reviewer-a` .. `commit-reviewer-e`). Registered ≠ active: the
shipped default roster stays **3+1** on seats a..d (a = contract/data
specialist under Lever E; b/c/d = redundant generalists); seat e is
registered but held out via the disabled premium tier. The opt-in "Review
roster compiler" below can add project-named declared seats and change this
composition.

- **Roster source.** A live review reads ONE roster. While a compiled roster
  is active (`.opencode/config/effective-review-roster.json` with
  `roster.compiled: true`), the orchestrator prompt instructs the live review
  to read that file ALONE, and the reference loader reads it that way (live
  absorption of that instruction is unverified — see "Review roster compiler"
  below). Otherwise (the legacy path) the active roster is changed
  ONLY via the operator-owned override at
  `.opencode/repo-configs/review-tiers.json` (additive merge over the managed
  base `.opencode/config/review-tiers.json` — objects merge key-by-key,
  arrays like `tiers` replace wholesale). The harness never writes the
  override; it is entirely the operator's.
- **Roster validators (before any dispatch).** Leaf IDs unique and within
  the registered pool (the fixed `a..e` pool on the legacy path; the
  compiled roster's own `roster.seats[]` when one is active); ≥2 active
  generalist seats; ≤5 active seats; every present `panel.leaf_roles` entry
  complete (role+lens, both defined). A roster with ≥2 specialist seats
  additionally surfaces the P2-REVIEWER-001 per-class-quorum fixture
  prerequisite as a documented gate.
- **Attribution.** Leaf results and merge summaries are keyed by the seat's
  FULL agent ID (`tier{N}_{<full agent id>}`, e.g.
  `tier1_commit-reviewer-sec-audit`), never by its last hyphen segment, so
  two active seats may share one (`commit-reviewer-sec-audit` and
  `commit-reviewer-perf-audit`). The lightweight review is the exception: its
  single result keeps the `lightweight` key, with the selected seat's full
  agent ID in its `leaf` field. This key format changed for EVERY install,
  the legacy path included: a result key that used to be `tier1_b` is now
  `tier1_commit-reviewer-b`, so a consumer matching the old short keys must
  match the full-ID form.
- **Model preflight (hard refusal unless the session-model fallback covers
  the seat).** Every ACTIVE leaf needs a non-empty
  `.local/config/agent-model/<leaf>` file (operator-local, gitignored), and
  the orchestrator hard-refuses dispatch when one is missing or zero bytes —
  seed the model file before activating a seat. Two exceptions exist only
  under an active compiled roster: a seat bound to a literal `model`, and a
  seat left unresolved under `core/review-session-model-fallback`, which
  inherits the calling session's model and must be disclosed by seat (see
  "Review roster compiler" below). In the LIVE path that refusal is the
  orchestrator prompt's own preflight (step 3 of
  `.opencode/agents/commit-reviewer.md`), so it rests on orchestrator
  prompt conformance. The reference loader (`preflight_models`, called by
  `run_cascade` in `.opencode/sys-scripts/tier_cascade.py`) raises the
  same refusal before any leaf — lightweight or tier — is consulted, but
  only on its own reference path: no live command, script, or plugin calls
  `tier_cascade` today, so it is not a mechanical backstop for the live
  dispatch.
- **Lightweight reviews** select the first ACTIVE GENERALIST (`b` under the
  default roster; a declared seat is eligible too), not the specialist that
  happens to be the first configured leaf.

**Roster recipes (shipped examples).** The example file doubles as a recipe
book — print it with
`vh-agent-harness example .opencode/repo-configs/review-tiers.json`:
a model-only swap (NO override file — edit
`.local/config/agent-model/commit-reviewer-<seat>` instead), the shipped
default 3+1 (no override needed), the 4+1 single-specialist showcase (the
example's live body), and the minimal 2+1 (the copyable
`//_recipe_minimal_2plus1` doc key). Model changes take effect only after an
opencode RESTART — the `{file:...}` binding is resolved at config load, not
per-dispatch.

The roster compiler has its own recipe file:
`vh-agent-harness example .opencode/repo-configs/review-roster.json` prints
the declaration recipe book — the minimal declaration (one declared seat; the
live body), the count shorthand, a role change, the reset marker, the
activation block, the user-level file, and the apply-and-restart step, each
copyable body embedded as a `//_recipe_*_body` doc key. Comment keys
(`//…`, `_…`) are ignored by the compiler, so the file is a valid declaration
as printed; an adopter who redirects it verbatim gets the live body.

#### Review roster compiler (opt-in `core/review-roster`)

**Status: the live runtime MECHANICS are proven by a scripted-model canary at one pinned OpenCode tag ("Runtime acceptance canary" below); whether a live session ABSORBS the orchestrator instruction, autonomous orchestration, and review quality remain unverified.**
Selecting `core/review-roster` enables a Go resolver that merges sparse,
layered declarations into ONE effective reviewer roster, writes it to a
generated artifact, and registers project-named reviewer seats as real agents.
While a compiled roster is on disk (`roster.compiled: true` in
`.opencode/config/effective-review-roster.json`), the commit-reviewer
orchestrator prompt INSTRUCTS the live review to read THAT FILE ALONE as the
single source of tiers, leaves, roles, and lenses, and to key every leaf
result on the seat's FULL agent ID (`tier1_commit-reviewer-sec-audit`); the
reference loader (`.opencode/sys-scripts/tier_cascade.py`) reads it that way.
Tests in this
release cover the compile, the registration, the emitted model bindings, and
the reference loader running a compiled roster (a same-suffix pair is
attributed by full ID there, with simulated leaves — no live model call). The
live runtime mechanics are covered by the canary below — declared seats
dispatched by full ID in a real opencode session, two same-suffix seats in
parallel with collision-free attribution, a seat on the session-model fallback,
and every seat receiving the same prompt body — under the evidence label
"scripted model, real runtime". Treat prompt
absorption, autonomous orchestration, and review quality as unverified.

##### Runtime acceptance canary (`make test-e2e-review-roster`)

`tests/e2e/review-roster-canary/` runs the REAL OpenCode runtime at one pinned
upstream tag against a SCRIPTED model, on a fixture rendered by the harness
built from this tree, inside a container with no network (zero real or paid
model calls).
Every receipt it writes carries the label **"scripted model, real runtime"**.

Run it with `make test-e2e-review-roster` (needs Docker, Go, `git`, `make` and
Node on the host; about a minute once the image exists). It exits non-zero unless
every required check is proven — the set of required checks is fixed (the
suite README's inventory of that set is compared against the driver on every
run), and a failed `make build` stops the run before any fixture is rendered —
and writes `receipt.md` under
`tmp/agent-runs/review-roster-canary/runs/<run>/`, also when the run stops
early (Docker unavailable, a failed build, or a rendering crash: the receipt
then names the stage reached and the error).

What it proves (mechanics only):

- declared seats are dispatched by FULL agent ID, each in its own session;
- two same-suffix seats run in parallel (an overlap barrier FAILS a sequential
  run) with collision-free attribution — every result carries the token of the
  seat it was requested from;
- every seat runs on its bound model, and a seat with no binding inherits the
  calling session's model (`core/review-session-model-fallback`). The canary
  starts the session on a model DIFFERENT from the configured default
  (`--model mock/session-model` vs `model: mock/default-model`), so inheriting
  the session's model is told apart from falling back to the default — on the
  wire, in the task metadata, in the child session's model and in the child's
  assistant messages. A default fallback would show the default model there
  and fail the check;
- a seat with no registered agent block is refused — `doctor` fails and the
  runtime errors `Unknown agent type` — and is never silently reviewed;
- a membership-inconsistent compiled artifact is refused by the reference
  loader, and reaches the orchestrator intact on the live path;
- every seat receives the same prompt body. OpenCode loads a shipped seat (an
  agent FILE) from the body only but substitutes a declared seat's `{file:}`
  prompt reference with the RAW file, so the harness points every declared
  seat at a generated body-only copy of the leaf prompt. The canary keeps the
  full system prompt of every leaf request: no seat's opens with the prompt
  file's YAML frontmatter (O3), and each declared seat's equals the shipped
  seat's byte for byte (O5) once the ONE line in which the runtime names the
  seat's model is replaced — the seats run on different models by design, so
  that line is the only text the check normalizes; nothing is trimmed.

What it does NOT prove: review quality; that a model reads or follows the seat
or orchestrator prompt (the script mirrors the orchestrator's rules);
autonomous orchestration (a real orchestrator choosing the same tool calls);
that a real orchestrator discloses the fallback seat and its inherited model
(Decision 7.2), or refuses a corrupted roster on its own; TUI parity; any
other OpenCode version.

**Default-out; zero-config installs are byte-identical.** The capability is in
no preset and not in the frozen full recipe (ledger decision `out`). When it
is unselected the compiler is bypassed entirely: no artifact is written and
`opencode.jsonc` is unchanged. An install that never opted in has no compiled
artifact, so its live review keeps the legacy path (managed base plus the
legacy override), and `doctor` prints no `review-roster` section (nothing
broken sits at the artifact path). "Byte-identical" covers the render; the
diagnostics are not entirely unchanged for such an install: `config-refs` —
only while a reviewer selector is empty — exempts by name a seat the legacy
two-file roster registers as inactive, and reports as a refusal (naming the
file and the remedy) a legacy base or override that cannot be loaded, or a
file at the artifact path that cannot be read or does not parse (and a
`{file:}` reference that is present but not a readable regular file now
FAILs `config-refs` naming the error, where it used to be called a missing
file); `guide` and
the `install` / `update` footers derive their reviewer-model step from the
shipped base merged with the legacy override (the ACTIVE seats by name and
the source they come from, no step once every one of them has a selector
holding a model id, a cannot-run step when that roster cannot be loaded);
and the `doctor` help lists the `review-roster` row.
Deselecting the capability later leaves no compiled roster behind, and takes
TWO edits: remove `core/review-roster` from `capabilities` AND remove the
`review_roster` block — a `review_roster` mode of `inherit` or `repo-only`
left behind without the capability is a hard error on the next `update`. The
next `update` then replaces a stale compiled artifact with the uncompiled
corpus placeholder (`roster.compiled: false`) through the normal managed-render
path, and the legacy path applies again. That reset is deliberately narrow:
`update` retires the path only when what sits there is a parseable JSON
document saying `roster.compiled: true`. Anything else — a document that does
not parse, a file that cannot be read, a directory or another non-file entry —
is NOT a compiled roster the seam can vouch for, so `update` leaves it
untouched (nothing is overwritten or removed at a managed path on the strength
of being unparseable); remove or repair it by hand, then run `update`. Until
that `update` runs nothing on disk changes: after deselecting the capability
WITHOUT running `update`, a review keeps using the last applied roster, and
`doctor` reports it — the `review-roster` section calls the artifact STALE and
`managed-drift` FAILs on the file.

Activation (`.vh-agent-harness/vh-harness-profile.yml`):

```yaml
capabilities:
  - core/review-roster
  - core/review-session-model-fallback   # optional; see model resolution
review_roster:
  mode: repo-only                        # optional; absent means inherit
```

| `review_roster.mode` | Declaration files read | Effect |
| --- | --- | --- |
| `inherit` (default when the key is absent) | user-level, then repo | Later layers override earlier ones per key. |
| `repo-only` | repo only | The user-level file is never read. |
| `disabled` | none | Same as leaving the capability unselected: the compiler is off, and a previously compiled artifact (a parseable `roster.compiled: true` document — anything else at the path is left for you to remove by hand) is reset to the uncompiled placeholder on the next `update`. |

`mode: disabled` while `core/review-roster` is selected, or `mode: inherit` /
`repo-only` while it is not, is a hard error (`update` refuses and writes
nothing). A malformed `review_roster` block — a `mode` outside the enum, a
missing or non-string `mode`, an unknown key — also fails `update`, as does a
profile that cannot be read or parsed; the diagnostic names the profile path
and the offending value, and the roster mode is never silently treated as
unset. The presence of a declaration file alone never activates anything.
An invalid field ELSEWHERE in the profile is not silently degraded either
when a `review_roster` block is present: the schema failure degrades the
whole capability selection to baseline, so `update` refuses with the real
schema error (`... is invalid outside review_roster: ...`) instead of a
misleading "capability not selected" error.

Declaration files are never seeded: start from the shipped recipe with
`vh-agent-harness example .opencode/repo-configs/review-roster.json`, trim it
to the keys you declare, and save it at the path below.

Inputs (later wins per key; omit a key to inherit it):

1. the shipped base `.opencode/config/review-tiers.json` (managed);
2. `~/.config/vh-agent-harness/review-roster.json` — or
   `$XDG_CONFIG_HOME/vh-agent-harness/review-roster.json` when that variable
   is set to an absolute path (operator-local; the harness never writes it).
   A user-level edit reaches every repository at once with
   `vh-agent-harness fleet preview` then `fleet apply` (see "Refresh &
   migration");
3. `.opencode/repo-configs/review-roster.json` (operator-owned; the harness
   never writes or seeds it).

Both declaration files are JSONC (comments and trailing commas allowed) and
share one schema:

```jsonc
{
  // Alternative to "reviewers": a count of SHIPPED seats —
  // 2 = b,c · 3 = a,b,c · 4 = a..d · 5 = a..e. It cannot be combined with an
  // "active" override or a declared seat, in any layer.
  // "count": 3,

  // Per-seat exceptions, keyed by FULL agent id. Omit a key to inherit it.
  "reviewers": {
    "commit-reviewer-b": { "role": "r3_security" },           // shipped seat: override
    "commit-reviewer-d": { "order": 15, "alias": "contract" }, // rank + display name
    "commit-reviewer-sec-audit": { "lens": "security" }        // new project-named seat
  }
}
```

- **Exception keys:** `active` (bool), `role` and `lens` (ids defined in the
  base `panel`), `model` (a model string), `order` (integer), `alias`
  (display only). Unknown keys, wrong types and `null` are errors.
- **A shipped id overrides that seat. Any other `commit-reviewer-<slot>`**
  (lowercase letters and digits, hyphen-separated, starting with a letter)
  **declares a new seat with its own agent id** — an alias never changes
  identity. A declared seat defaults to active, role `r1_redundant`, lens
  `block_finder`, `order` 100, in the first tier.
- **Reset:** `"@reset"` or `{"$reset":"shipped"}` restores the shipped value
  of a key and hides every LOWER layer's declaration of it — a repo reset is
  never overridden by the user file. For `model` the shipped value is the
  seat's legacy selector when it is non-empty, otherwise unresolved (below).
  `null` is NOT a reset. Resetting any key on a declared seat is an error: it
  has no shipped value to return to.
- **A `model` never activates a seat; `active: false` suppresses inherited
  membership.**
- **`order`** is the enumeration, lightweight-pick and fallback-chain rank
  (shipped: a=10 … e=50; ties break by full id). The seats of a tier are
  still dispatched in parallel.
- **Gates** (fail closed; the diagnostic names the file and the key): 2–5
  active seats, at least 2 generalists (`r1_redundant` /
  `r1_backup_secondary`), unique ids, every `role` and `lens` admitted by the
  panel. Both declaration files and the shipped base must be JSON objects: a
  file holding only `null` is an error, not an empty layer. Two ACTIVE seats
  MAY share a last hyphen segment (`commit-reviewer-sec-audit` and
  `commit-reviewer-perf-audit` can both be active): review consumers key a
  leaf on its FULL agent id, so they cannot collide. The lightweight review is
  the exception: its single result keeps the `lightweight` key, with the
  selected seat's full agent ID in its `leaf` field.
- **Removal is managed.** Deleting a declared seat from the declaration file
  and re-running `update` removes its agent block and delegate edge again;
  the harness never deletes an operator file.

Model resolution, first match wins: a `model` in the repo file → a non-empty
legacy selector `.local/config/agent-model/<id>` → a `model` in the user file
→ **unresolved**. A repo `model: "@reset"` skips the user file's `model` and
lands on the legacy selector, or on unresolved when that selector is empty or
absent. Only a MISSING or BLANK selector counts as unset: a selector that
cannot be read (a directory or a permission error at the path) is a hard
error. Unresolved is a state, not an error.

**What an unresolved seat emits depends on `core/review-session-model-fallback`**
(it acts only inside a compiled roster, and the compiled roster records it as
`roster.session_model_fallback`):

- **Fallback NOT selected** (every preset and every install that has not
  added the capability): an unresolved seat keeps its
  `{file:./.local/config/agent-model/<id>}` binding. `update` seeds the
  selector file empty when it is absent, for a declared seat exactly as for
  the shipped seats, so the reference is never dangling, and the
  orchestrator's model preflight (step 3 of the `commit-reviewer` prompt)
  refuses the whole dispatch while an active seat's selector is missing or
  empty — no seat runs on the calling session's model.
- **Fallback selected:** an unresolved seat's agent block carries NO `model`
  key, so the seat inherits the calling session's model. The orchestrator's
  model preflight lets that seat dispatch, and the review output MUST
  disclose it by seat: `session_model_seats` in the result, the seat's name in
  `validation_notes` and in the human-readable summary, and
  `inherits_session_model: true` on its `leaf_results` entry. Those seats are
  same-model, independently-prompted reviews: never present or weigh them as
  multi-model corroboration (Decision 7.2), and when every dispatched seat
  inherits the session model say so — the panel has no model diversity.
  `update --dry-run` states, per seat, that it will inherit the session
  model. Under the fallback `update` seeds no selector for a declared seat
  (the seed follows the `{file:}` references in the rendered `opencode.jsonc`,
  and an unresolved seat's block carries none), so an operator who wants a
  specific model for a declared seat creates
  `.local/config/agent-model/<id>` by hand — one model id on one line — and
  re-runs `update`; a declared seat with neither a `model` nor a selector is
  compiled `unresolved` and inherits the session model. That is not silent:
  `update --dry-run` and `doctor` state it per seat (above); what is NOT
  demonstrated is a disclosure in the orchestrator's own review output (see
  "Runtime acceptance canary" — its `N3` is observation only).

A seat bound to a literal `model` or to a non-empty legacy selector is
unaffected by the fallback in either state. The fallback is therefore a
disclosed change in what a review IS, not a way to keep a multi-model panel
with empty selectors: to get distinct models, configure them.

Outputs (all three `platform_managed`; `update` overwrites them):

- `.opencode/config/effective-review-roster.json` — the effective roster in
  the legacy shape (the inert `panel.class_ownership`, `quorum` and
  `escalation` sub-keys are dropped, and a tier with no active seat is
  omitted rather than emitted with an empty `leaves` array) plus a `roster`
  section recording the mode, whether `core/review-session-model-fallback`
  is selected (the live switch for unresolved seats, above), the files that
  were read, and the contribution source of every value for every seat — and,
  for a declared seat, the layer that declared it (`declared_by`; an additive
  field that an artifact compiled before it existed simply lacks).
  While `roster.compiled` is true this file is the live review's single
  roster source; `roster.seats[].model.binding` is what the orchestrator's
  model preflight reads.
- `.opencode/config/commit-reviewer-leaf-prompt.md` — the body of the shared
  managed leaf prompt (`.opencode/agents/commit-reviewer-a.md`) with its YAML
  frontmatter removed and nothing else changed. OpenCode loads a shipped seat
  (an agent FILE) from the body only, but substitutes a declared seat's
  `{file:}` prompt reference with the RAW file; pointing the declared blocks
  at this copy is what makes a declared seat receive the same prompt as a
  shipped one. `install` and `update` derive it whenever the compiled roster
  has at least one declared seat (active or not), from the leaf prompt that
  will be LIVE after the update — the same question the apply asks for every
  managed file: overwritten from the rendered corpus, or preserved as the
  live file. Normally that is the rendered leaf prompt, so a change to it
  flows into the copy on the next `update`. When the ownership layer
  preserves a consumer-edited live `commit-reviewer-a.md` (an edit the
  adopter made and `update` keeps), the shipped seats run on that file, so
  the copy is derived from it instead and re-derived from it on every
  update: a declared seat and a shipped seat always receive the same prompt
  body, never one from the corpus and one from the edit. A live leaf prompt
  the update keeps but that cannot serve as the source — unreadable,
  malformed (no closed frontmatter block at byte zero, or a body that opens
  with a fence once the blank lines, spaces, tabs or byte-order mark in
  front of it are trimmed — OpenCode trims a `{file:}` prompt that way
  before it delivers it, so they do not keep the fence from opening the
  prompt), or deleted after the harness rendered it (a deletion
  `update` also keeps) — is refused by name before anything is written;
  `update --dry-run` previews the refusal and `doctor` reports it as a
  `managed-drift` FAIL, and the text names the way out (repair the file, or
  withdraw the declaration, let `accept-platform` put the rendered leaf
  prompt back, and declare the seat again). A hand edit of a copy the
  harness generated is overwritten. No copy is written for an install with
  no declared seat. The directory is inert for
  OpenCode — nothing under `.opencode/config/` is loaded as an agent,
  command, skill, plugin or tool — so the file is reachable only through the
  reference.

  A file already at that path that the harness did NOT generate (nothing in
  the origin-hash ledger vouches for it) is never overwritten, and no
  declared seat is ever registered against whatever it contains: `update`
  (and `update --dry-run`) fails before writing anything, naming the path and
  the two ways out — remove or move the file aside by hand and re-run
  `update`, or adopt the harness's bytes in place with
  `vh-agent-harness accept-platform .opencode/config/commit-reviewer-leaf-prompt.md`
  or with `vh-agent-harness accept-platform --all`: batch mode enumerates the
  effective managed set of the render — generated files included — so the
  documented sequence (refuse, `accept-platform --all`, `update`) works for
  this path too. `doctor` reports the same condition, in the same words, as a
  `managed-drift` FAIL. With no declared seat such a file is simply left
  alone — `accept-platform --all` neither lists nor touches it.

  Raising that path to `project_owned` in
  `.vh-agent-harness/harness-ownership.yml` is accepted, and it means what
  the class says: `update` never overwrites a file there (a hand edit stands
  across updates; `update --dry-run` lists it under PRESERVE), seeds the copy
  once when the path is absent, and records no origin hash for it; `doctor`
  stays HEALTHY and counts it among its `project-preserved (ownership
  override)` paths; `accept-platform` names it out of scope. The declared
  seat then runs on whatever the file holds — your bytes, not the leaf prompt
  the shipped seats load — so from then on a declared seat and a shipped seat
  no longer receive the same prompt body. The foreign-file refusal above does
  not apply to it (the file is yours by declaration); an entry that is not a
  regular file is still refused. The override is known to a render only while
  a seat is declared — with none, nothing is staged at the path, and
  `update` and `doctor` reject the same override as an unknown path — so drop
  it together with the declaration.

  The copy is never removed automatically. With no declared seat in the
  compiled roster (the capability unselected, the mode disabled, or no seat
  declared), `update` derives nothing and leaves a copy the harness generated
  exactly as it is — not refreshed, not scanned, the live leaf prompt not
  read — and carries its origin-hash record forward: `update --dry-run` says
  once that the file is retained, `guide` shows one `State:` line, and `diff`
  and `preflight` never report it as unexpected (another stray file under
  `.opencode/config/` still is). `doctor` mentions the copy in its
  `review-roster` section, as one informational `retained:` line that never
  moves the section's tier. That section is omitted while the compiler is
  not selected, no roster input is invalid (for example a `review_roster.mode`
  other than `disabled` left in the profile after the capability was
  removed), and the artifact path holds nothing, or the readable uncompiled
  placeholder (under "What `doctor` and `guide` report" below), so once the
  compiler is deselected and `update` has reset the artifact, `doctor` says
  nothing about the copy — `update --dry-run` and `guide` still do. Between
  the deselection and that `update` a compiled artifact is still on disk:
  the section still prints, calling it STALE, and carries the line.
  Declaring a seat again makes the copy active: the next `update` re-derives
  it from the live leaf prompt — never a foreign-file refusal — unless the
  record was lost in between, in which case the refusal above applies and
  `accept-platform` adopts the copy. Removing a dormant copy is the
  operator's, by hand, once nothing references
  it. `uninstall` retains the copy the same way — active or dormant, with or
  without `--force` — and names it in one note: a config it preserves (an
  `opencode.jsonc` raised to `project_owned`) may still reference the copy
  through a `{file:}` path, and a missing target fails the whole config load.
  An entry at the path that is not a regular file (a directory, a
  symbolic link, a named pipe) is refused while a seat is declared — by
  `update`, and by `doctor` as a `managed-drift` FAIL under its one rule for
  every managed path — naming the path, the kind of entry and the one remedy,
  removal by hand (`accept-platform` has nothing to adopt into it and refuses
  it the same way, under every form — it never writes through a symbolic
  link). Neither opens the entry to find out, so a named pipe there is
  reported, never blocked on. With no declared seat it is left
  alone. The same rule covers the entry at the SOURCE leaf prompt,
  `.opencode/agents/commit-reviewer-a.md`, while a seat is declared: one that
  is not a regular file is refused as what it is — never opened (a named pipe
  is reported, not blocked on) and never followed (a symbolic link is the
  link, whatever it points at) — by `update`, by `update --dry-run` and by
  `doctor` as the same FAIL, naming the path, the kind and the remedy: remove
  or move the entry aside by hand and put the leaf prompt back as a regular
  file.
- `opencode.jsonc` — one agent block per declared seat with the shipped
  leaves' read-only permissions and deny-all `task`, plus a
  `commit-reviewer → <id>` delegate edge. Every declared seat's `prompt`
  references the generated body-only leaf prompt above, so it runs the same
  prompt body as the shipped seats; only its description varies.

Apply and preview: edit a declaration file, then run `vh-agent-harness update`
(`make update` in this repo). `update --dry-run` prints the compiled roster
with the `[source]` of every value and, per seat, the exact `model` binding
`update` will write (`-> {file:...}`, `-> <model string>`, or `-> (no model
key: inherits the calling session's model)`), and writes nothing. Re-run
`update` after any declaration, model, or selector-file edit, then **restart
OpenCode**: the roster itself is compiled, not read live, and the binding
reaches OpenCode through `opencode.jsonc`, which it reads only at config load
— a literal `model` is written into the agent block, a non-empty legacy
selector is written as a `{file:./.local/config/agent-model/<id>}` reference
that OpenCode resolves itself at that same load, and an unresolved seat takes
that reference when the fallback is not selected and NO `model` key when it
is. A declaration-file edit without `update` changes nothing. A selector-file
edit without `update` does not change the compiled roster: blank a selector
the roster records as bound and the orchestrator's preflight refuses the
dispatch; fill one the roster records as unresolved and the seat stays
unresolved in the roster (under the fallback it keeps inheriting the session
model, because its block has no `model` key). Re-run `update` after any model
or selector-file edit; an `update` without a restart leaves the running
session on the old binding. One more operator prerequisite the canary had to
discover: OpenCode's default `subagent_depth` of 1 refuses the
orchestrator → leaf hop (the leaf task fails with `Subagent depth limit
reached`), so the OpenCode config the review runs under must allow at least 2
(the canary uses 6); `doctor`'s `subagent-depth` check WARNs when the
effective value is unset or below the harness-wide delegation minimum of 6
(the deepest documented chain), so a value of 2 unblocks the review hop but
still draws that WARN.

**What `doctor` and `guide` report.** Both commands read files, never the
running opencode process.

`doctor` prints a `review-roster` section ONLY when a compiled roster is on
disk, something sits at its path that cannot be read (a directory, an
unreadable file, a symbolic link that cannot be resolved) or does not parse
as a compiled roster, the compiler is selected, or a roster input is invalid
— an install that never opted in, with no broken entry at the artifact path,
prints no such section (what does change for such an install is listed
under "Default-out" above). One edge: when the compiler is selected but the
fresh render fails BEFORE the roster step and nothing is at the artifact
path, the section is omitted too (that failure is `managed-drift`'s to
report, not the roster's). When the section prints, it carries:

- The APPLIED state (or the DESIRED one when nothing is applied yet): the
  mode, whether the session-model fallback is selected, the layers that were
  read, the tiers, every ACTIVE seat with its role, lens, order and model
  binding and the `[source]` of each value (`shipped`, `user`, `repo`,
  `legacy-selector`, `unresolved`, with a `:reset` / `:count` suffix where
  applicable), the registered-but-inactive seats, and — naming them — the
  seats that inherit the session model because the fallback is selected. The
  last line is always `running opencode process: unknown, restart required`.
- Applied versus desired: `doctor` compiles the current declarations fresh
  and compares the two. PASS means the applied roster equals the fresh
  compile. Every difference is classified by its per-key provenance:
  - **operator-preference difference** (WARN) — every difference is sourced
    from the user layer: another workstation's user-level file compiled the
    committed bytes, or this machine's user-level file changed since the
    last apply. `doctor` names what differs and from which layer, states
    that `update` rewrites it with THIS machine's user layer, and that a
    shared repository should use `mode: repo-only` (that advice is withheld
    when exactly one side of a model difference is bound through a legacy
    selector, which every mode reads). A difference confined to layer
    metadata is reported as exactly that — not an effective roster change —
    and labelled by the layer that actually differs: user-layer metadata
    (`layers.user.present` alone) is an operator-preference difference;
    repo-layer metadata (`layers.repo.source`, `layers.repo.present`) is a
    `repository-layer metadata difference`; both together are a `layer
    metadata difference (user and repo layers …)`.
  - **roster inputs changed since the last apply** (WARN here, FAIL in
    `managed-drift`) — a difference NOT explained by user-layer provenance: a
    repo-layer or shipped-layer change, an unapplied declaration edit, or an
    edited artifact. Run `vh-agent-harness update`, then restart OpenCode.
    Any user-layer differences found beside it are named in the same line
    (`operator preference (user layer)`), never used to explain the rest away.
    Tier properties (`within_tier_aggregation`, `description`, `disabled`),
    tier order and `panel.leaf_roles` are compared whether or not any seat
    differs: a value the compiler derives from the seats (tier leaves, a
    seat's `leaf_roles` entry) is filed with the seat difference that accounts
    for it, and a value that disagrees with the artifact's own seats is an
    edit no layer explains. The top-level `schema_version` is compared the
    same way, as the shipped-base field it is (`shipped-base field(s)
    differ: schema_version`, real drift).
  - **STALE compiled artifact** (WARN; `managed-drift` FAILs on the file) —
    the artifact says `roster.compiled: true` but `core/review-roster` is no
    longer selected; `update` replaces it with the uncompiled placeholder.
   - FAIL — something at the artifact path that cannot be read (a directory,
     an unreadable file: the section carries the actual read error and never
     calls the artifact missing; a symbolic link that cannot be resolved —
     a loop — is skipped by the loader the way a directory is, so the FAIL
     says so and names the stat error; a dangling symbolic link is absence,
     the path holds no file for the loader either), an artifact that is not
     a readable compiled roster (not valid JSON for the loader either —
     which also refuses an invalid UTF-8 byte sequence and a byte order mark
     — or a document the loader raises on), or one whose active tiers and
     `roster.seats` disagree.
    The remedy the FAIL line names is the one `update` can actually carry
    out, never a generic "run `update`": while the compiler is SELECTED,
    `update` rewrites a readable regular file (``run `vh-agent-harness
    update` to rewrite it, then restart opencode``); a directory or another
    non-file entry it cannot write over, and an unreadable file it cannot
    open, so those say to remove the path by hand (or restore its
    readability) first; while the compiler is UNSELECTED, `update` writes
    the artifact path only for the STALE case above, so for a document that
    does not parse, a file that cannot be read, or a non-file entry the
    line names the exact path and says `vh-agent-harness update` does not
    touch it — remove or repair it by hand, then run `update`. The same
     remedy wording is on the `managed-drift` provenance and the
     `config-refs` clause, and in `guide` and the `update` footer (which
     would otherwise prescribe an `update` that leaves the file in place).
     When the roster inputs also fail to compile on this machine, that
     advice would not work on its own — `update` aborts at the compile step
     before it writes anything — so the FAIL line still leads with the
     artifact refusal and speaks the `update` advice only as the step after
     the input is fixed; the `config-refs` clause says the same.
    The FAIL line names the class: for every shape the reference loader
    refuses as well it says a live review cannot dispatch it; for the three
    reader-only refusal classes (listed under "Known limits in this release"),
    which the loader accepts and keeps dispatching, it says the reference
    loader keeps dispatching this roster while `doctor` refuses to classify
    it — the same class-aware wording on the `managed-drift` provenance and
    in the `config-refs` clause — UNLESS the same document also breaks the
    membership rule: the reader checks that rule on the raw document before
    classifying, so a reader-only refusal beside a membership defect is
    reported as the cannot-dispatch refusal it is, naming both (the
    disagreeing seats and the reader-only rule), never "keeps dispatching".
    "Not a readable compiled roster" is decided by the one Go reader
    (`resolver.ParseRosterArtifact`) on the raw
    JSON types, and it refuses every shape the reference loader
    (`tier_cascade.py`) raises on: `schema_version`, `fail_fast`,
    `escalation_policy` and `findings_combination`; per tier the `leaves`
    array of strings, `name`, a boolean `disabled` and
    `within_tier_aggregation`; the `lightweight_review` shape; the seat
    contract (`roster.seats` non-empty, unique ids, a boolean `active` —
    `null` is refused, a known binding kind with a non-empty literal value or
    selector path, a boolean `session_model_fallback`); the `panel` object
    (`roles`, `lenses`, `leaf_roles` as objects; every `leaf_roles` entry
    complete and naming a registered leaf, a defined role and a defined lens);
    and the roster-level rules (no leaf on two tiers, no unknown leaf in any
    tier — disabled tiers included — at most 5 active-tier leaves, at least 2
    generalist seats). The membership rule is the same check `guide` runs,
    and `TestParseRosterArtifact_ParityWithTheReferenceLoader` drives the
    loader itself over each of these shapes (and the shapes it accepts) and
    requires Go and Python to agree; the Go-only refusals and the two
    loader-only checks are listed under "Known limits in this release". The
    typed artifact `doctor` classifies is decoded from exactly the keys that
    were validated, at every level (artifact, tiers, seats, `model`,
    `sources`, `panel`): a key that differs from a known one only by case is
    read by neither consumer, so `{"compiled": true, "Compiled": false}` is
    a compiled roster exactly as the loader reads it — never the legacy one —
    and `"active": false` followed by `"Active": true` on a tier-listed seat
    is the membership inconsistency it is (FAIL, and a cannot-run step in
    `guide`). A STALE artifact is validated exactly like a comparable one
    before it is classified; a declaration that does not compile on this
    machine fails the section too (invalid or unreadable inputs stay
    errors).
- `managed-drift` keeps its byte comparison and still FAILs on any difference
  in the artifact or `opencode.jsonc`; it now appends the same classification
  (`operator-preference difference`, `real drift, not explained by
  user-layer provenance`, or `STALE compiled artifact`), so a preference
  difference is explained, never suppressed.
- `config-refs` keeps its wording: an empty reviewer selector is reported as
  inheriting the session model under the fallback, as refused without it,
  and as exempt for a registered-but-inactive seat — of a compiled roster,
  or of the legacy two-file roster when no compiled one is active (the
  active seats there come from the shipped base merged with a
  `.opencode/repo-configs/review-tiers.json` override, so an inactive seat's
  empty selector blocks nothing). A roster the loader refuses is never read
  as an absent one: a compiled artifact that is unreadable or whose tiers
  and seats disagree, and a two-file roster whose base or override cannot be
  loaded,   keep EVERY empty reviewer selector under the refusal wording
   (`the roster on disk cannot be dispatched, so no seat is exempt`) and add
   a clause naming the file and the remedy — never the legacy exemption: the
   legacy roster is not what a live review reads there. The remedy named is
   one the named command can carry out (see the FAIL bullet above): for the
   artifact path it is what `update` does there — rewrite it while the
   compiler is selected or the artifact is STALE, otherwise remove or repair
   the named path by hand, `update` does not touch it; for the shipped base
   it is `vh-agent-harness accept-platform
   .opencode/config/review-tiers.json` (see the `guide` paragraph below);
   a legacy override is never written by the harness. A compiled
  artifact of a reader-only refusal class is dispatchable as far as the
  loader is concerned but not classifiable here, so `config-refs` claims
  neither dispatch nor exemption for it: every empty reviewer selector stays
  under the refusal, with the clause "`doctor` cannot classify the roster on
  disk, so no seat is exempt" and a line saying the loader keeps dispatching
  the roster while `doctor` refuses to classify it — unless the document also
  breaks the membership rule, in which case the clause says the consumers
  refuse it AND this reader refuses it too, naming both.

`guide` derives its reviewer-model step from the same state: with a compiled
roster it names the seats that inherit the session model (no selector is
needed for them, and no refusal is claimed) or the ACTIVE seats that still
need a selector — declared seats included; on the legacy path the step is
override-aware: it names the ACTIVE seats of the shipped base additively
merged with the legacy override exactly as the reference loader derives them
(a tiers-only `.opencode/repo-configs/review-tiers.json` override counts and
needs no panel section), labelling a..d as the shipped default when no
override applies and listing any other set seat by seat; and it prints no
reviewer-model step at all only when every ACTIVE seat is covered by a
configured selector or a declared model — under the session-model fallback it
prints the disclosure step instead (the seats that inherit the session model
are named, with the restart reminder), so "every seat covered" is never
silent. Before any coverage or inheritance is computed, `guide` runs the
checks `doctor` runs: an artifact at the roster path that is not a readable
compiled roster is never treated as coverage, and neither is one whose active
tiers and `roster.seats` disagree — there the step says commit review cannot
run and names each offending seat with its tier, with the fallback selected
or not. The step names the class the way `doctor` does: for a reader-only
refusal class it says commit review keeps dispatching the compiled roster but
this guide cannot classify it, so it names no seat as covered and none as
needing a selector (a reader-only refusal beside a membership defect is
instead the cannot-run step, naming both); for an uncompiled document of an
unknown roster-section version it prints a NOTE saying the review consumers
skip it and a live review dispatches the legacy two-file roster, then the
 legacy step. A non-file entry (a directory, or a symbolic link that cannot
 be resolved — a loop, which the loader skips the same way: the NOTE names
 it and the stat error) is skipped the way the loader skips it, and the step
 says the legacy roster is what dispatches; a dangling symbolic link is the
 absent artifact; any other stat or read error is the unreadable-artifact
 cannot-run step, carrying the error and the path. The remedy
 each of these steps names is the one `update` can carry out — the same rule
 as `doctor`'s FAIL line: rewrite it while the compiler is selected or the
  artifact is STALE; otherwise the step names the exact path and says
  `vh-agent-harness update` does not touch it — remove or repair it by hand,
  then run `update`. `guide` does not compile the roster, so when the inputs
  also fail to compile on this machine its step still ends with that `update`
  advice; `update` itself then stops on the compile error before writing
  anything (the `doctor` FAIL line says so). On the legacy path a base or
  override that cannot be
 loaded (not strict JSON — a comment counts — a document the loader raises
 on, a directory or another non-file entry at the path, or a file that cannot
 be read) is never treated as absent: the step says the legacy roster cannot
 be loaded, names the file and the remedy, and falls back to no other source
 and never to the shipped seats. The remedy follows the entry: an override
 is fixed or removed by hand (the harness never writes it); the shipped base
 `.opencode/config/review-tiers.json` is never rewritten by `update` (a
 managed file whose bytes differ from the platform's is preserved) — restore
 it with `vh-agent-harness accept-platform
 .opencode/config/review-tiers.json`, first removing by hand a directory or
 another non-file entry at that path, or restoring the readability of a file
 the harness cannot read (`accept-platform` writes nothing over either, and
 has nothing to accept once a restored file already is the shipped base). A
 selector-bound seat is checked at the path the artifact records for it
 (`model.path`, the default `.local/config/agent-model/<id>` only when none is
 recorded) — the path the runtime preflight reads; the recorded path is folded
 onto one line, so a path containing a line break cannot split the step.
 A selector path that is not a readable regular file is never read as a
 blank selector: a directory or an unresolvable link at it is a cannot-run
 step — the reference loader reports a model file that is not a regular file
 as missing and refuses the dispatch — saying to remove the entry by hand and
 then write a model id into it (`update` cannot write over such an entry); a
 regular file this harness cannot read makes the guide say it cannot tell
 whether commit review runs — the loader's preflight checks only that the
 file is a non-empty regular file, so it may well pass — and to restore its
 readability, or remove it and write a model id into it.
`guide` follows the artifact on disk — the roster a live review still
dispatches — so a stale compiled artifact keeps the compiled-roster step until
`update` retires it, while a broken entry at the path keeps its cannot-run or
NOTE step until it is removed or repaired by hand (`update` does not touch it
while the compiler is unselected).
The `install` and `update` footers carry the same step.

Known limits in this release:

- The Go roster reader refuses a SUPERSET of the reference loader's refusal
  set: every artifact `doctor` calls readable is one the loader accepts
  too, so `doctor` never calls readable an artifact a live review refuses.
  The reverse does not hold — the loader keeps dispatching the documents
  below that `doctor` refuses. Three refusals are the Go reader's
  own and stricter than the loader: `roster.schema_version` other than 1; a
  compiled seat id outside the reviewer-agent grammar
  (`commit-reviewer-<slot>`); and a value the typed reader cannot hold
  although the loader accepts it (a tier `name` or `description` that is not
  a string, a provenance field of an unexpected type such as
  `roster.active_count: "4"`, `schema_version` written as `2.0` or `true`) —
  reported with `the reference loader accepts the document, so a live review
  keeps dispatching it`, by `doctor`, `guide`, the `managed-drift`
  provenance and the `config-refs` clause alike — unless the same document
  ALSO breaks the membership rule; the reader runs that rule on the raw
  document before it classifies, so a reader-only refusal beside a
  membership defect is refused as the consumers refuse it (both named:
  `its active tiers and roster.seats disagree … this reader refuses it
  too`), by `doctor`, `guide`, the `managed-drift` provenance and the
  `config-refs` clause alike, and never as "keeps dispatching". Two loader
  checks are not in the reader and run as separate checks instead: the
  membership rule (`doctor` and `guide` both run it before any
  classification) and the runtime `preflight_models` check of selector
  files, which only a live review performs. Shapes the loader accepts and the
  reader keeps
  accepting: a `_`-prefixed documentation key in `panel.leaf_roles`, a role
  or lens definition that is not an object, a deleted `leaf_roles` entry
  (the seat stays a generalist), a disabled tier listing an inactive seat,
  and a key that differs from a known one only by case (read by neither
  consumer; the exact key wins). On the legacy path the loader keeps a
  panel-less document valid (v1 preservation), but it opens the shipped base
  unconditionally — `open()` raises when that file is absent — so only
  `guide` tolerates a missing base (as the advisory a..d) and then judges an
  override naming a leaf outside a..e on its own;
  `TestLegacyRoster_ParityWithTheReferenceLoader` drives the loader over 20
  refused (an invalid UTF-8 byte sequence included) and 4 accepted two-file
  rosters. On that path `guide` reports an unloadable two-file roster on
  every run; `doctor` surfaces it only through `config-refs`, and only when
  a reviewer selector is empty (no `review-roster` section is printed for a
  legacy roster).
- Two encodings the readers disagree on, both refused by the Go side. An
  invalid UTF-8 byte sequence inside a string makes the loader's `open()`
  + `json.load` raise, while Go's `encoding/json` would substitute U+FFFD
  and accept: the reader refuses such a document before decoding, as not
  valid JSON (`doctor` FAILs and `guide` prints the cannot-run step). A
  UTF-8 byte order mark before the object is refused by both readers (a
  syntax error on the Go side). The parity tests drive the loader over both
  shapes. Conversely Python's `json` accepts the `NaN`, `Infinity` and
  `-Infinity` literals Go rejects: such a document is refused as not valid
  JSON and reported as one whose dispatch this reader
  cannot establish — the loader accepts it when the literal sits in a field
  it never reads and raises when it sits in one it checks, and the Go side
  claims neither. The loader decodes the compiled roster and the two legacy
  files with the locale's preferred encoding (UTF-8 under the UTF-8 locales
  and under C/POSIX coercion, which is what the parity tests and this
  release assume).
- Runtime mechanics are proven by the scripted-model canary (evidence label
  "scripted model, real runtime"; OpenCode v1.19.6, one pinned tag — see
  "Runtime acceptance canary" above). Still unverified: prompt absorption,
  autonomous orchestration, review quality, a real model's refusal of a
  corrupted artifact, and disclosure of the inherited model.
- A legacy `.opencode/repo-configs/review-tiers.json` beside an active
  compiler draws a warning; the compiler never reads or writes it. Once a
  compiled roster is on disk, a live review no longer reads it, so it no
  longer changes the seats, roles, or tiers of a live review: port any intent
  it still carries into `.opencode/repo-configs/review-roster.json` and run
  `update`. The file is yours to keep or remove; the harness never writes it.
- Empty `.local/config/agent-model/<id>` selector files are seeded, never
  deleted and never overwritten. The seed follows only the `{file:}`
  references of a REGULAR live `opencode.jsonc` that are spelled
  `{file:./.local/config/agent-model/…}`; `update` reads that file
  inspect-first (a directory, named pipe, or socket there is never opened —
  the destination preflight refuses the apply with its own message). Two
  boundaries are drawn here, and they differ. `update`'s seeder recognizes
  only that spelling, so any other `{file:}` reference — an absolute path,
  a path outside `.local/config/agent-model/`, or one spelled without the
  leading `./` — is not a selector to it: it is neither seeded nor named,
  and NO warning is printed. Of the references the seeder does recognize,
  one that would leave the repository — a `..` segment, or a parent that is
  a symbolic link to a location outside it — is never read and never seeded,
  and a live `update` names it in a warning on stderr. The fleet, by
  contrast, judges every `{file:}` reference by where it resolves, whatever
  directory it names: `fleet preview` and `fleet apply` accept each reference
  that resolves inside the repository (`apply` snapshots it) and name each
  one that would leave it — an absolute path, a `..` segment, or a parent
  that is a symbolic link to a location outside it — on a `rejected:` line,
  and nothing reads or seeds a named reference. `doctor` `config-refs` is
  unchanged by either: it examines every `{file:}` reference as before. For
  `update` and the fleet the template's literal `<name>` example is not a
  reference at all: it is neither seeded nor named. A selector whose name
  itself contains angle brackets (for example `<build>`) is a reference like
  any other. Repair such a reference by hand. Under the fallback an
  unresolved seat references no selector at all; a selector seeded before
  the fallback was selected simply stays unreferenced.
- BOTH committed outputs carry user-layer model literals: `opencode.jsonc`
  (reviewer agent blocks) and `.opencode/config/effective-review-roster.json`.
  A `model` string from either declaration file is compiled verbatim into
  both, and a user-level value is compiled the same way — so another
  workstation with a different user-level file compiles different bytes from
  one repository, and `doctor` reports the difference on the clone that did
  not compile last: explained as an operator-preference difference, while
  `managed-drift` still FAILs there until `update` runs on that machine. A
  shared repository should therefore use `review_roster: { mode: repo-only }`.
- An artifact compiled before `declared_by` existed lacks the field; until
  the next `update`, `doctor` reports such a seat with wording that says
  the layer is unknown rather than guessing one: on both sides as
  `the applied artifact records no declaring layer (it predates
  declared_by); the compiled roster declares it by "<layer>"`, and on the
  applied side alone as `a declared seat; the declaring layer is not
  recorded — the artifact predates declared_by`. Both are real-drift
  wording, deliberately conservative.
- Declaration files are JSONC (comments and trailing commas allowed); the
  only writer is you (start from the shipped recipe).

#### Media-perception model seed

Like every agent, `media-perception` resolves its model via
`{file:./.local/config/agent-model/media-perception}`. The seed mechanism
(`seedAgentModelDefaults` in `internal/cli/seam.go`) creates that file EMPTY
on the first `vh-agent-harness update` after the capability is selected, so
OpenCode's config load never breaks on a missing ref. The operator then
writes the chosen model id into the file:

```
.local/config/agent-model/media-perception
```

While empty, `doctor` reports a WARN (`config-refs` check) — a general agent
(such as `media-perception`) falls back to OpenCode's default model until a
real id is set. ACTIVE commit-reviewer leaves are the exception by default:
the commit-reviewer orchestrator refuses the whole dispatch while any active
leaf's model file is empty (see "Commit-reviewer panel: bounded-B roster"
above). The one exception to that exception is the opt-in roster compiler
with `core/review-session-model-fallback` selected: a seat that binds no
model then inherits the calling session's model, and the review must disclose
that by seat (see "Review roster compiler" above).

#### Media-perception: missing-tool vs broken-model-reference

Two distinct absence modes have different surfaces:

- **No compatible perception capability in the session** — the agent runs and
  returns `capability_status: unavailable` in its consolidated report. This
  is the agent-level path; the harness does not intercept it. Callers should
  expect `unavailable` is possible and surface it honestly (do not fabricate
  observations).
- **Broken or missing `.local/config/agent-model/media-perception` reference**
  — this is a pre-agent config-layer failure. `doctor` FAILs the
  `config-refs` check (`N {file:} ref(s) point to missing files … run
  \`vh-agent-harness update\``) when the file is missing, and WARNs when it
  exists but is empty. Running `vh-agent-harness update` re-seeds the file.
  A path that is there but is not a readable regular file (a directory, a
  symbolic link that cannot be resolved, a permission error) is never
  reported as missing: the FAIL names the path and the error and says
  `update` cannot write over such an entry — remove or repair it by hand,
  then run `update`.

The agent CANNOT catch a pre-invocation config failure (OpenCode may reject
the config before the agent runs), so the second mode is owned by the harness
seed + doctor diagnostics, not by the agent prompt.

#### Media-perception: attachment propagation and dual-channel handoff

Parent-session attachments do NOT automatically propagate into a task child's
context. OpenCode's `task` tool creates the child from `params.prompt` only —
any image, screenshot, or file attached to the parent session stays in the
parent. This is the root cause of the vh-solara failure: a build agent
received a screenshot as a parent attachment, self-refused ("I can't read the
image"), and did not know the specialist existed or how to hand the bytes
forward.

The fix has two parts:

1. **Caller prompt gating** — each of the four callers (`build`,
   `coordination`, `project-coordinator`, `researcher`) now carries a
   conditional block in its `*.md.tmpl` source. When the capability is
   selected, the ENABLED branch tells the caller to load the skill and make
   ONE bounded delegation. When unselected, the DISABLED branch tells the
   caller to honestly state media understanding is unavailable. Either way,
   the caller KNOWS whether the specialist exists.

2. **Dual-channel handoff** — for local media, the caller MUST pass BOTH:
   - `@file <path>` — so the specialist receives the bytes (opencode attaches
     the file content to the child's prompt)
   - `path: <repo-relative path>` — so the specialist has an explicit locator
     it can hand to its perception capability

   For remote media, pass `url: <accessible URL>` (no `@file` needed — the
   capability fetches the URL itself). If only a parent attachment is
   available without a locator, the caller must request an accessible path or
   URL rather than inventing one. The specialist itself classifies failures
   into structured classes (`missing_locator`, `inaccessible_local`,
   `inaccessible_remote`, `unavailable_capability`, `timeout`, etc.) and
   maps them into its report's `limitations` and `next_action` fields.

#### Media-perception integration recipe (overlay / operator)

To wire a perception capability into a consuming project:

1. **Select the capability** in `.vh-agent-harness/vh-harness-profile.yml`
   (`capabilities: [core/media-perception]`).
2. **Populate the model file** `.local/config/agent-model/media-perception`
   with the chosen opencode-managed provider model id (operator step; the
   file is gitignored).
3. **Expose a compatible perception capability** via overlay or operator
   config (e.g. an MCP server, a project-local tool) that the runtime makes
   discoverable to agent sessions. The core capability is provider-neutral;
   the actual tooling lives in the project, not in core.
4. **Run validation**: `vh-agent-harness update` (renders the agent + skill +
   4 caller edges); `vh-agent-harness doctor` (confirms no FAIL, only the
   empty-model WARN until a model id is set).

#### Media-perception no-refusal acceptance procedure

The behavioral signal that the prompt works: given a perception task in a
session with a compatible capability exposed, `media-perception` MUST
inspect/invoke the capability rather than refuse with “I have no vision.”
Refusal = prompt failure = revise.

To verify live:

1. Ensure a perception-capable tool is exposed to the session (overlay or
   operator config).
2. Delegate a perception task to `media-perception` with `@file <an
   accessible image/diagram/chart path>` AND `path: <the same path>` (the
   dual-channel handoff — bytes + locator), plus a real question.
3. Confirm the agent returns `capability_status: available` with grounded
   observations, NOT a refusal and NOT `unavailable` (when a capability was
   in fact available).

If no perception backend is available in the build environment, this
acceptance item is **UNVERIFIED (pending operator-backed validation)** — do
not claim it passed from prompt inspection alone.

### Shipped overlay packs

Besides project packs you author under `.vh-agent-harness/overlays/`, ten
overlay packs ship **embedded in the binary**, selectable by name with no
vendoring. Run `vh-agent-harness overlay list` to see every pack (embedded +
project-local) with its source and selected/available status — the discovery
surface that prevents a shipped-but-unselected pack from being treated as
nonexistent:

- `release` — the tag-driven `releaser` workflow (the first embedded pack). It
  is selected either way and the two paths converge:
  - `capabilities: [core/release]` — the explicit capability opt-in, OR
  - `overlays: [release]` — the expert-override pack selection.

  Selecting `core/release` also pulls the `core/gated-commit` cluster in via
  hard-dep closure (the releaser delegates to the gated-commit agents), so both
  selection paths render the same cluster.

- `auto-classifier-pilot` — the opt-in auto-classifier safety pilot (a
  two-hook tool-call gate with `audit`/`enforce`/`live`/`live-tiered` modes).
  It is **overlay-only** (no capability-manifest), so it is selected solely via
  `overlays: [auto-classifier-pilot]`. See "Auto-classifier configuration"
  below, or run `vh-agent-harness overlay docs auto-classifier-pilot` for the
  full reference.

- `repo-mail` — the opt-in repo-mail inter-repo communication egress gate. The
  pack provides ONLY the integration wiring (`repo-mail-egress-wiring.js`),
  which binds the generic domain-free fail-closed egress gate
  (`repo-mail-egress-gate.js`, shipped in **core** as the repo-mail protocol's
  Contract C) to the shared `scrubCredentials` helper from `auto-classifier-pilot`
  via dependency injection. It is **overlay-only** (no capability-manifest), so
  it is selected solely via `overlays: [repo-mail]`, and it depends on
  `auto-classifier-pilot` for the shared `scrubCredentials` helper.

- `frontend-ui-pilot` — a skills-only pilot for the advisory
  interaction-reachability capability. It ships an INFORMS-only advisory
  tracer/falsifier skill (`interaction-reachability`) plus references. It wires
  no agent, no command, no permission surface, and no gate. It is **opt-in**
  (NOT selected by default), so it is selected solely via
  `overlays: [frontend-ui-pilot]` in `vh-harness-profile.yml`. Core promotion
  is S2-held (it is an overlay pilot, not a released core capability).

- `formal-verification-pilot` — a skills-only pilot for agent-authored formal
  proofs (Lean4-core/TLAPS). It ships a SKILL plus references and is strictly
  **INFORMS-only**: it wires no agent, no command, no permission surface, and no
  gate. It ships **default-on** for every consumer; disable it with
  `features: formal-verification-pilot: false`. An explicit
  `overlays: [formal-verification-pilot]` entry re-adds it even when opted out
  (the feature flag disables only the default, not a forced re-selection).

- `resolve-first-pilot` — a skills-only pilot for DEFER/follow-up triage at
  card-creation. It ships an instruction-only SKILL plus a runbook and is
  strictly **INFORMS-only**. It ships **default-on** for every consumer;
  disable it with `features: resolve-first-pilot: false`. An explicit
  `overlays: [resolve-first-pilot]` entry re-adds it even when opted out.

- `contract-invariant-audit-pilot` — a skills-only pilot for proactive
  contract/invariant auditing across repository history. It ships a SKILL, a
  runbook, and a deterministic discovery/accounting helper that runs under the
  existing broad `vh-agent-harness *` allow. It is strictly **INFORMS-only**.
  It ships **default-on** for every consumer; disable it with
  `features: contract-invariant-audit-pilot: false`. An explicit
  `overlays: [contract-invariant-audit-pilot]` entry re-adds it even when
  opted out.

- `session-progress-pilot` — a **default-OUT**, **off-by-default**
  looping-tool-call detector pilot. A single-hook plugin
  (`tool.execute.before` ONLY) that selectively DENIES one exact repeated
  tool invocation (identical signature + unchanged adverse outcomes) with a
  bounded reason — throw-to-deny in `enforce` mode only; `audit` records
  would-deny and NEVER throws. Until config opts an agent (or `"*"`) in as
  `audit`/`enforce`, every agent is `off`: the plugin is completely inert
  (no observation, no records, no diagnostics, no judge calls, no LLM spend).
  Fail-open on every error/timeout/malformed verdict (total slow-path
  deadline ≤20000 ms incl. retry — ceiling set 2026-10-05 from measured
  real-gateway latency, down-configurable; no cancellation of SDK/tool
  requests ever).
  It is **overlay-only** (no capability-manifest), selected solely via
  `overlays: [session-progress-pilot]`, and deliberately NOT in the frozen
  greenfield recipe (the bootstrap-inventory decision is `out`). See
  "Session-progress configuration" below, or run
  `vh-agent-harness overlay docs session-progress-pilot`.

- `rule-text-pilot` — a **default-OUT**, skills-only pilot for condensing or
  moving rule text without changing it (the `rule-text` skill). When an agent
  trims, merges or moves text that carries rules and the meaning must not
  change, the skill has it list the normative atoms of the source (modal,
  exception, actor, timing, condition, scope — the removed side of the diff is
  the starting list, joined by added rule lines and changed headings) and walk
  that list against the result before claiming
  "meaning unchanged"; a size target or a green gate is never evidence. It
  constrains the check, not the shape of the result: the agent may still
  rewrite, reshape or move whatever the request leaves open to reach the
  target (what the request states explicitly — a verbatim move, a keep or
  don't-touch instruction — stays binding as written), and it brings a question
  to the owner only when a stated requirement is at stake after its best
  faithful attempt exists; then it reports the target as unmet and puts the
  trade-off (relax the target, unpin the wording, or an explicit rule change)
  to the owner instead of presuming an atom must go. It ships a
  SKILL only, is strictly **INFORMS-only** (no agent, command, permission
  surface, or gate), and is **overlay-only**: select it with
  `overlays: [rule-text-pilot]`. It is deliberately NOT in the frozen
  greenfield recipe (the bootstrap-inventory decision is `out`) because its
  effect is not yet proven — it is provisional, like the re-ground section.
  It changes no reviewer contract: the commit-review command and the
  commit-reviewer charters are untouched. The pack
  ships no pack README (like the other skills-only pilots, `overlay docs` has
  nothing to show for it); this entry and the SKILL.md are its documentation.

- `zai-max-output-tokens` — the **model-specific output-token cap policy**,
  relocated out of the domain-free core plugin on 2026-12-06. It ships ONE
  unit, the `chat.params` plugin `.opencode/plugins/maxoutputtokens-zai.js`,
  and nothing else (no agent, command, permission, skill or capability). For a
  model whose `<providerID>/<modelID>` key matches its rule table
  (`/zai-coding-plan/i`, then `/glm/i` — a case-insensitive substring match,
  so Bedrock and Anthropic models stay excluded) **and** that declares a
  positive output limit, the plugin ASSIGNS the request's `maxOutputTokens` to
  `min(131072, model.limit.output, OPENCODE_EXPERIMENTAL_OUTPUT_TOKEN_MAX when a positive integer)`:
  it raises the runtime's 32,000 seed and lowers a larger one. An unmatched
  model, a matched model with no declared limit, or an opted-out project is
  left untouched. It is **overlay-only** and **default-in for NEW full-recipe
  installs** (the bootstrap-inventory decision is `in`): a bare `install` /
  `install --full` selects it, while `--minimal` and every EXISTING install do
  not — those receive only the inert core shim
  (`.opencode/plugins/maxoutputtokens.js`, which keeps the loader shape and
  changes nothing) until `overlays: [zai-max-output-tokens]` is added by hand.
  **Opt out per project** with `.opencode/repo-configs/maxoutputtokens-zai.json`
  containing `{"enabled": false}` (read on every request, no restart; a
  malformed, non-object or wrong-typed file counts as OFF with one stderr
  warning). Deselecting the pack is NOT a disable — its rendered plugin stays
  on disk and keeps loading — and an edit to the plugin is overwritten on
  every `update`; the file is the only lever. **Detect-and-suggest:** nothing
  enables the pack for an existing install, but `vh-agent-harness doctor`
  WARNs (`output-cap-pack`, advisory only — never FAIL, doctor stays HEALTHY)
  when a provider or model the rule table would match is configured while the
  pack is not in effect, and prints the remedy above. See "Output-cap opt-out"
  below, or run `vh-agent-harness overlay docs zai-max-output-tokens`.

Each renders into `.opencode/` on `update` exactly like a project-local pack.
The three pilots (`formal-verification-pilot`, `resolve-first-pilot`,
`contract-invariant-audit-pilot`) are **default-on**: a `minimal` profile that
never names them still renders them because their platform-default feature
keys are `true`. Disable any pilot by setting its feature key to `false`. The
other seven (`release`, `auto-classifier-pilot`, `repo-mail`,
`frontend-ui-pilot`, `session-progress-pilot`, `rule-text-pilot`,
`zai-max-output-tokens`) have
no default-on feature key: a `minimal` profile that never names them renders
nothing of them, and a fresh full-recipe install selects every one except
`session-progress-pilot` and `rule-text-pilot`. A project-local pack
of the same name still shadows the embed wholly.

### Greenfield bootstrap default (frozen full recipe)

A **greenfield** `install` (no live `.vh-agent-harness/vh-harness-profile.yml`)
with NO selector seeds the **frozen full recipe** — `supervised` preset + every
default-in shipped core capability + every default-in shipped overlay pack,
explicitly enumerated (default-out items such as `core/review-roster`,
`session-progress-pilot` and `rule-text-pilot` are explicitly excluded) —
embedded binary-only at `templates/install/full-harness-profile.yml`
(`corpus.InstallFS`; never rendered as a repo file, never reconciled). `--full`
pins the same recipe explicitly; `--minimal` seeds the historical minimal
default; `--profile <preset>` seeds the default carrying that preset.

Properties (load-bearing):

- **Existing installs are never touched.** The recipe lives OUTSIDE
  `templates/core` because recurring reconciliation UNIONs the core default's
  arrays into every existing live profile — a widened default would backfill
  installed harnesses. Bootstrap selection flows only through the greenfield
  install path and never leaks into `update`/`doctor`. (The first `update`
  after a full install normalizes the seeded file to canonical YAML form —
  the SELECTION is preserved exactly; only comments/serialization change,
  which is standard armed-file reconcile behavior for any profile that
  differs from the platform default.)
- **Selectors are greenfield-only.** `--full` / `--minimal` /
  `--profile <preset>` against a target with an existing live profile are
  rejected as usage errors BEFORE any write. A no-selector install over an
  existing install keeps the historical reconcile semantics (live selection
  preserved).
- **Preview/apply parity.** One effective profile drives staged profile bytes,
  capability selection, overlay rendering, and the `--dry-run` preview; the
  preview reports the same effective selection apply seeds.
- **Incomplete install exits non-zero.** A live install whose generation
  applied partially reports the failed writes and exits 1 (lineage not
  advanced). `update` keeps its own exit contract.
- **Replay + selection report.** Install prints the effective selection with
  its source and a shell-safe `replay:` command preserving target and identity
  flags; a default-full replay is pinned to `--full`.
- **Default-out capabilities stay out.** A capability recorded `out` in the
  ledger (today: `core/review-roster`) is deliberately absent from the recipe.
  The recipe does seed `core/review-session-model-fallback`, but that
  capability acts only inside a compiled roster, so a `--full` install (no
  compiled roster) is unchanged either way.

**Future-inventory policy (maintainers):** every overlay pack or core
capability shipped in the binary requires an explicit **default-in /
default-out** decision at introduction time, recorded in the inventory ledger
in `internal/cli/bootstrap_inventory_test.go`; an `in` decision adds the item
to the frozen recipe in the same change. The inventory coverage test fails
(`make check`) until the decision exists, and a deliberate `out` decision
PASSES — the ledger is a genuine decision surface, not a forever-full
assertion. Never widen the `templates/core` minimal default to distribute new
surface.

### Auto-classifier configuration

The `auto-classifier-pilot` overlay renders 5 plugins (the `auto-tool-gate`
hook set). Its config lives in TWO files under `.opencode/repo-configs/`.

| File | Purpose | Committed? |
|------|---------|------------|
| `auto-gate-config.json` | Behavior: mode, reply disposition, prompt composition | Adopter's choice |
| `auto-gate-llm.json` | LLM endpoint, model, API key | NEVER (secrets-adjacent) |

Behavior config (`auto-gate-config.json`) — all 8 fields:

| Field | Type | Default | Description |
|-------|------|---------|-------------|
| `enabled` | bool | `true` | Master switch. |
| `mode` | enum | `"audit"` | `audit`=observe; `enforce`=stub; `live`=real single-model; `live-tiered`=multi-leaf consensus. |
| `stubVerdict` | enum | `"block"` | Drives enforce-mode stub. Test only. |
| `promptFile` | string | `""` | Full-override escape hatch for classifier system prompt. |
| `replyMode` | enum | `"once"` | `once`=approve this call; `always`=persist to in-memory allowlist (powerful). |
| `onUncertain` | enum | `"reject"` | `reject`=fail-closed; `passthrough`=hang risk in headless. |
| `harnessContext` | bool | `true` | Include harness-context fragment in composed prompt. |
| `guides` | bool | `true` | Include adopter guide files in composed prompt. |

Mode → LLM requirements:

| Mode | LLM config | Fields needed |
|------|-----------|---------------|
| `audit` | No | — |
| `enforce` | No | — |
| `live` | Yes (top-level) | `model` + `modelEndpoint`/`modelEndpointEnv` (default `AUTO_GATE_MODEL_ENDPOINT`) + `apiKey`/`apiKeyEnv` (default `AUTO_GATE_API_KEY`) |
| `live-tiered` | Yes (`leaves[]`) | ≥1 leaf with `model` + endpoint + key (endpoint/key env-var names default to `AUTO_GATE_MODEL_ENDPOINT`/`AUTO_GATE_API_KEY` per leaf) |

The `modelEndpointEnv` / `apiKeyEnv` env-var NAME fields default to
`AUTO_GATE_MODEL_ENDPOINT` / `AUTO_GATE_API_KEY` (from `DEFAULT_LLM_CONFIG`) when
omitted, so an adopter can supply just `model` and set those env vars at runtime.
`vh-agent-harness doctor` cross-checks config SHAPE (field names non-empty after
normalization) — it cannot verify the env vars are actually SET, so a config that
passes doctor may still fail-close at runtime if an env var is unset.

Enablement steps:

1. Ensure `auto-classifier-pilot` is listed under `overlays:` in
   `.vh-agent-harness/vh-harness-profile.yml`, then `vh-agent-harness update`.
2. Create `.opencode/repo-configs/auto-gate-config.json` with your `mode`.
3. For `live`/`live-tiered`, create `.opencode/repo-configs/auto-gate-llm.json`
   with at least `model` (the `*Env` endpoint/key names default to
   `AUTO_GATE_MODEL_ENDPOINT`/`AUTO_GATE_API_KEY`; set explicit `*Env` or literal
   values to override). Set the named env vars at runtime.
4. Run `vh-agent-harness doctor` to verify config health (it cross-checks mode
   against the LLM config shape).
5. Restart OpenCode so the plugins load.

For the complete reference (all modes, fail-closed behavior, prompt
composition, per-call gate flow), run
`vh-agent-harness overlay docs auto-classifier-pilot`.

#### Surfaced deny string (safe feedback)

When the gate denies a call in `live` or `live-tiered` mode, the reject message
is the only string the model sees — it carries an ATTRIBUTED, SANITIZED reason
or a NAMED fallback, never raw classifier output or raw error text:

```
[auto-gate] blocked by consensus: tier-aggregate: deny (reason=disagreement leaves=2 allows=1 denies=1 tier=consensus) | leaf#0=allow leaf#1=deny(judgment; reason=[Rule] the echoed reason, sanitized)
[auto-gate] blocked by live classifier: fail(unavailable/timeout; no safety judgment was obtained)
```

- The historical aggregate segment (`blocked by consensus: tier-aggregate:
  ...`) is byte-identical to the old shape — per-leaf stamps APPEND after
  `" | "`, so existing log scrapes keep matching.
- Stamp kinds: `allow`; `deny(judgment; reason=…)` (a valid block verdict was
  parsed; the `<reason>` rides a fixed sanitize pipeline — control-char
  normalization to one line, config-known-value suppression `[suppressed]`,
  credential scrub `[redacted]`, then truncation at 240 chars with
  `…[truncated]`); `fail(parse-error; no parseable verdict returned)`; and
  `fail(unavailable[/subkind]; no safety judgment was obtained)` where
  `subkind` ∈ `timeout|http-<code>|transport|malformed|missing-key|
  missing-endpoint|missing-model` comes only from executor-side error tags.
- Unusable reasons get NAMED fallbacks (`reason=<none>`, `reason=<suppressed>`)
  — never an empty `reason=`, never an invented policy explanation.
- Failure semantics are TYPED and truthful: an infrastructure-errored leaf
  (timeout/HTTP/transport/config/key) is a `fail(...)` stamp that aggregates as
  `reason=incomplete` — it can never surface as `unanimous-deny`, which would
  falsely claim a safety judgment. Fail-closed enforcement is unchanged: deny
  is still deny.


#### CI gate & credential hygiene (never-commit paths)

The auto-gate config surface has two never-commit file classes the seed
`.gitignore` ignores: the secrets-adjacent LLM file (`auto-gate-llm.json`, which
may hold a literal `apiKey`) and the per-developer local-companion convention
(`.opencode/repo-configs/*.local.json`). `.gitignore` is `project_owned` (seeded
on greenfield, preserved on update), so an adopter that installed before the seed
fix — or hand-edited `.gitignore` — can silently commit one of these.

The `auto-gate-ignore` doctor check detects that state (see Diagnostics &
verification above), but two residuals the harness CANNOT autonomously close
remain, and are stated honestly here:

- **CI gate (required for overlay users).** Run `vh-agent-harness doctor` as a
  **pre-stage / pre-package CI gate** so a tracked or un-ignored never-commit
  auto-gate file FAILs the pipeline before it lands. External CI artifact
  collectors may ignore `.gitignore` entirely (e.g. publish the whole work tree),
  so `.gitignore` alone is not a sufficient guard — the doctor gate is.
- **Disclosed credentials cannot be un-leaked.** If a literal `apiKey` was ever
  committed, tracked, or collected, adding a `.gitignore` rule does NOT revoke or
  erase prior exposure. Rotate/revoke the credential at the provider, then
  consider history rewrite if the key reached a shared ref. This is an
  owner-driven incident action, not something the harness performs.
- **No reconciliation command.** There is intentionally no command that auto-edits
  your `.gitignore`. If the `auto-gate-ignore` check reports a missing rule, the
  owner-authorized path is a manual edit (or `git rm --cached <path>` for a tracked
  file) — a silent rewrite of an operator-owned file would violate the ownership
  contract. The two seed lines are documented in the overlay README for paste.

#### `.local.json` repo-config override convention

Layered config consumers under `.opencode/repo-configs/` follow a shared
override convention: a committed `X.json` is the optionally-committed **base**
(per family policy), and a gitignored `X.local.json` is an OPTIONAL
**field-override** companion. The local file is never committed (the scoped
wildcard `.opencode/repo-configs/*.local.json` is gitignored) and is absent by
default — its absence reproduces the legacy single-file behavior with zero
change. When present, local fields **shallowly overwrite** matching base fields
(a present key with a falsy value like `false` or `""` is a real override, not
absence); fields the local file omits inherit from the lower layers. The local
file is the **final project layer** (project-local > committed-project > user >
defaults). The secrets-adjacent files (`*-llm.json`) are always gitignored by
their own bare-name rule and are unrelated to this convention wildcard.

Auto-gate is the **first consumer** of this convention: each committed behavior
base (`auto-gate-config.json`) / secrets LLM file (`auto-gate-llm.json`) may
have an optional `auto-gate-config.local.json` / `auto-gate-llm.local.json`
override — e.g. a developer can flip just `{"mode":"live-tiered"}` locally
without touching the committed base. `vh-agent-harness doctor` lints the local
file when present (absent = valid/silent; present-but-invalid = FAIL identifying
the local layer) and includes it in effective-value resolution.

### Session-progress configuration

`session-progress-pilot` (see "Shipped overlay packs") is configured by ONE
operator-owned, gitignored-by-convention file:
`.opencode/repo-configs/session-progress.local.json`. Absent file = safe
defaults (every agent `off` — the plugin is fully inert, zero observation,
until config opts in). A present-but-invalid file falls
back to defaults with one deduplicated stderr notice and NEVER throws. The
file is re-read per tool call behind an mtime cache — edits apply on the next
call, no restart. The full field table lives in the pack README
(`vh-agent-harness overlay docs session-progress-pilot`); the operator-facing
summary:

- `agents` — `{"*": "off"}` by default (fully inert until an agent or `"*"`
  is explicitly set to `audit`/`enforce`); per-agent `off|audit|enforce`.
  `enforce` may deny (throw a bounded reason); `audit` records would-deny and
  never denies; `off` disables observation. With only the `*` key the mode is
  unambiguous; when any specific agent key exists, a call with UNKNOWN
  attribution can never be denied (audit ceiling).
- `judge.*` — the semantic judge target resolves via a DUAL form
  (operator decision 2026-10-05, mirroring auto-gate), PER FIELD,
  first-non-empty-wins: repo-config literal
  (`judge.endpoint`/`judge.model`/`judge.api_key`, gitignored repo-local
  config only) → user-level file
  (`~/.config/vh-agent-harness/session-progress-llm.json`, schema
  `{endpoint, model, apiKey}` — auto-gate spellings `modelEndpoint`/`api_key`
  accepted as aliases; mtime-cached, absent = silent, invalid = one deduped
  notice) → env vars by NAME (`SESSION_PROGRESS_JUDGE_MODEL` / `_ENDPOINT` /
  `_API_KEY` — the original fallback, unchanged). Partial per-field mixes are
  legitimate; all three fields must resolve or the judge is unavailable.
  TRACKED files carry env var NAMES only — literal secrets live ONLY in the
  gitignored repo-local config and the user-level file, never in
  diagnostics. `judge.user_config_path` overrides the user-file path
  (test/hermeticity seam). Unresolvable ⇒ semantic judging unavailable ⇒
  allow (recorded). `timeout_ms` (default 20000, clamped 250–20000 — the
  ceiling is the pinned ≤20000 ms deadline invariant, set 2026-10-05 from
  measured real-gateway latency where no sampled model answers <6 s,
  configurable down only)
  is the TOTAL slow-path deadline — bounded history read, judge fetch, and the
  optional single retry (`retries` 0–1) all share it. Judged calls are
  cadence-gated: at most one assessment per 60 seconds per session when the
  new-observation condition is also met.
- `cadence.*` — judge-spend throttling ONLY (never a deny reason):
  `min_interval_seconds` 60, `min_new_signatures` 8 (the latter counts NEW
  call observations, NOT distinct signatures — the name is historical).
- `mechanical.*` — the no-LLM fast path (default `4`th identical invocation
  within `30`s, lease `20`s, max `1` denied hit), enabled only for tools with
  a verified safe adapter (`bash` in Phase 1: non-zero `metadata.exit` or
  tool-error state counts as adverse; completed calls of unadapted tools and
  successful reads never mechanically deny).
- `semantic.*` — `looping` verdicts with confidence ≥ `0.90`, ≥1 valid packet
  evidence ref, AND ≥3 local prior adverse unchanged matches within `90`s may
  deny (lease `45`s, max `2` hits). `productive`/`stuck`/`drifting` NEVER
  deny.
- `polling_exemptions.bgshell_status` — exempts the EXACT documented
  bgshell-job `status` grammar (`--job`/`--job-dir`, bounded `--lines`);
  chains, other subcommands, and anything looser are not exempt.
- `state.*` / `concurrency.*` — per-session ring ≤32 observations /
  ≤16KiB, ≤128 sessions with lazy 30-min idle eviction; one judge assessment
  per session, ≤4 globally (busy ⇒ allow). Leases/counters are process
  memory ONLY — never persisted, never restored from diagnostics.
- Diagnostics (when `diagnostics.enabled`) land under
  `tmp/agent-runs/session-progress-pilot/` (`verdicts.jsonl` + one rotation,
  `status.json`), scrubbed (no raw args, outputs, or credentials),
  best-effort, never read back for enforcement.

Fail-open inventory (each ⇒ allow): config missing/invalid, `enabled:false`,
mode `off`, unknown attribution with specific agent keys, oversized/unsupported
args (never truncated into a colliding signature), spend gate closed, busy
slots, judge unavailable, history failure, judge timeout/non-2xx/malformed/
schema-invalid output, verdicts resolving after the deadline, expired or
capped leases, and any internal error (top-level catch). This is a PILOT: it
does not make unattended sessions safely bounded — the uniform `steps: 10000`
backstop remains the only fence, and this pack never changes it.

### Output-cap opt-out (`zai-max-output-tokens`)

The `zai-max-output-tokens` pack (see "Shipped overlay packs") is configured
by ONE project-owned file:
`.opencode/repo-configs/maxoutputtokens-zai.json`. The harness never renders,
seeds or rewrites it, and it is **not gitignored** — a committed
`{"enabled": false}` opts the whole repository out, and deleting the file opts
back in. Print the documented recipe with
`vh-agent-harness example .opencode/repo-configs/maxoutputtokens-zai.json`.
The plugin reads it on EVERY request (`chat.params`) and never caches it, so
an edit or deletion applies to the next call with no restart. The file is read
whenever the installed pack plugin is loaded — it stays on disk and keeps
loading after the pack is deselected, because selecting the pack controls
future rendering, not whether an installed copy runs. Only a fresh install
that never received the plugin, and that has no preserved legacy policy, has
no policy at all:

- absent file — the cap policy is ON (for a matched model that declares a
  positive output limit, `maxOutputTokens` becomes
  `min(131072, the declared limit, the runtime flag when it is a positive integer)`);
- `{"enabled": false}` — OFF: the request keeps the runtime's own allowance —
  the declared model limit bounded by 32,000, or by
  `OPENCODE_EXPERIMENTAL_OUTPUT_TOKEN_MAX` when it is a positive integer;
- `{"enabled": true}` — ON (other keys in the file are ignored);
- malformed JSON, a non-object, or an `enabled` that is not a boolean (a
  string, a number, `null`, absent) — OFF, with ONE warning per state on
  stderr, tagged `[maxoutputtokens-zai]`.

Do not edit or delete the rendered plugin to turn the policy off: while the
pack is selected, `.opencode/plugins/maxoutputtokens-zai.js` is overwritten
from the embedded copy on every `update`, and a deselected pack leaves its
rendered files in place (they keep loading; doctor's `output-cap-pack` check
reports the leftover plugin as one INFO line once a matching provider or model
is configured, and says nothing about it otherwise). The core plugin
`.opencode/plugins/maxoutputtokens.js` is an inert
compatibility shim — it keeps the loader shape and never changes a request; a
hand-edited or unknown-provenance copy of it is preserved by `update` and may
still run the former rule table, so compare it with
`templates/core/.opencode/plugins/maxoutputtokens.js`. The full contract
(matching rule, assigned value, the cases left untouched, the migration
obligation) lives in the pack README
(`vh-agent-harness overlay docs zai-max-output-tokens`).

**Detect-and-suggest (`doctor`, check `output-cap-pack`).** Nothing enables the
pack for an existing install, so `vh-agent-harness doctor` is the surface that
says the cap is missing. It reads the same OpenCode config files as
`subagent-depth` — the project `opencode.json` / `opencode.jsonc`, the user
config dir's `opencode/opencode.json{,c}`, and `~/.opencode.json` — read-only,
and WARNs when a provider or model the pack's rule table would match
(`<providerID>/<modelID>`, case-insensitive substring: a `provider` key, a key
under `provider.<id>.models` or its `id`, or a literal top-level
`model`/`small_model` of the form `provider/model`) is configured while the
pack is **not in effect** (not in the profile's `overlays:`, and nothing at
its plugin path). The WARN names the pack and every remedy step, and the
opt-out file as the alternative.

Detection limits, stated plainly: a provider declared without a `models` map
takes its model ids from the runtime's registry, so the check sees only the
provider's own id and detects it only when that id matches; `{file:…}`
references are never resolved (the value is not a model id); and per-agent
`agent.<name>.model` bindings are not candidates. A vendor model bound only at
agent level, with no matching `provider` key and no top-level `model`, is not
detected.

A regular file at the opt-out path silences the hint: with
`{"enabled": false}` — or any malformed shape, exactly as it turns the
plugin's policy off — the check SKIPs instead of warning, so an install that
does not want the cap is not told to add it. The check never follows a
symbolic link, while the plugin's own read would follow it and read its
target, so a link at that path does not silence the hint: the WARN stays and
carries a note saying the runtime policy was not assessed.

When the pack is deselected but something sits at its plugin path, the check
prints INFO instead of the WARN and says only what it established: a readable
regular file whose bytes equal the embedded pack unit "matches the shipped
plugin"; anything else (different bytes, an unreadable file, a symbolic link,
a directory) is called an unverified entry, and the line says that whether
opencode loads it and whether the cap applies were not checked.

The check prints provider ids and model ids only: never a value from
`provider.<id>.options` (API keys, base URLs, headers), never raw config
text, and never a user-level config path (a match is attributed to
`project config` or `user config`). It is advisory — SKIP, INFO or WARN,
never FAIL — so it never makes doctor UNHEALTHY and never blocks a release,
and it is on-demand: nothing runs `doctor` automatically.

## Permission transform (F-intent)

The canonical permission emitter (`permconfig.Emit`) is the SOLE writer of
`opencode.jsonc` — permission-packs are its input, never a post-render patch.
Every agent's `permission.bash` block is regenerated from a `location`
descriptor that has a fixed set of slots (`wildcard`, `readonly`,
`git_readonly`, `gate`, `harness`, `edit`). There is **no slot for arbitrary
project bash patterns** like `"./dev.sh *": "allow"`.

The **permission transform** closes that gap as **F-intent**: the project
maintains a JS function that returns *typed permission intent*; the Go
pipeline validates it and feeds it to the same canonical emitter. The
transform NEVER directly mutates `opencode.jsonc`.

| File | Ownership | Role |
| --- | --- | --- |
| `.vh-agent-harness/config-transform.mjs` | `project_owned` (seeded blank, preserved) | Your transform function. Edit this. |
| `.vh-agent-harness/config-transform.core.mjs` | `platform_managed` (regenerated) | JSDoc typedefs, `Decision` constants, `allow`/`deny`/`ask` builders. Import, do not edit. |

### Contract

```
INPUT  = { context: { packs: string[], features: {k: string}, agents: string[] } }
OUTPUT = { permissionPatches: [{ agent: string, bash: [{ pattern: string, decision: "allow"|"deny"|"ask" }] }] }
```

- `agent` must be in `context.agents` (the rendered roster: core + active-pack).
  Unknown agent → fail-closed render error.
- `pattern` must be non-empty and must NOT collide with a protected key
  (`"*"`, command-group commands, `"vh-agent-harness *"`, backlog command).
  Collision → fail-closed.
- Duplicate pattern for the same agent → fail-closed.
- Empty/absent `permissionPatches` → no-op (byte-identical to no-transform).

### Trusted-code execution

The transform is **trusted project-owned code** — the same trust model as
`forbidden-patterns.project.js`. If you can edit the transform file, you already
have commit authority on the repo, so the transform has the same authority as
any project-owned source file. It is **not sandboxed**.

The harness applies an **advisory source lint** that rejects obvious host-API
usage (`process.env`, `require()`, `fs.*`, `http(s).request`, `child_process`,
`Math.random`, `Date.now`, …) as defense-in-depth (comment-aware — documenting
these APIs in comments is fine). This lint is **NOT a security boundary** — it
is trivially evaded via string concatenation, dynamic imports, etc. The **real
security boundary** is Go validation of the typed output
(`ValidateTransformOutput`), which runs AFTER the transform returns and rejects
any malformed, invalid, or non-JSON output **LOUD** (never silent). A hard 10s
timeout kills hung transforms. No ambient env, no secrets, no file paths, no
`process` state reach the function — the context is a deterministic snapshot of
the render.

### Emission ordering

OpenCode permission matching is **last-match-wins** (`findLast` over the
flattened ruleset). Extra transform entries are emitted AFTER the leading
`"*"` wildcard and AFTER the sorted command-group region, BEFORE the
`"vh-agent-harness *"` entry — sorted length-then-locale among themselves for
determinism. This means an extra `allow` beats the leading `*:deny` (it comes
later), and does not interfere with the `"vh-agent-harness *"` boundary
(project patterns do not match `vh-agent-harness ...` commands).

### Harness policy (4-state)

Each core role carries a `HarnessPolicy` that selects how the
`"vh-agent-harness *"` wildcard entry is emitted in Region 4 of the bash
block:

| Policy | Region 4 emission | Used by |
|---|---|---|
| `allow` | `"vh-agent-harness *": "allow"` (broad) | `build`, `coordination`, `project-coordinator` |
| `ask` | `"vh-agent-harness *": "ask"` (broad) | _(none in CoreLocationRules — `plan` migrated to `read_only`)_ |
| `deny` | `"vh-agent-harness *": "deny"` (broad) | `committer` (keeps its gated command surface; uses `commit-gate.sh` directly, needs no harness exec surface) |
| `read_only` | `"vh-agent-harness *": "deny"` **FIRST**, then a canonical set of safe read-only verbs as `"allow"` **AFTER** | see below (20 core agents + 1 overlay-managed) |

The `read_only` roster is **20 core agents** (in `CoreLocationRules`) plus
**1 overlay-managed**:

- **9 original RO specialists:** `researcher`, `planner`, `media-perception`, `repo-explorer`, `debate`, `debate-proposer`, `debate-critic`, `debate-synth`, `solution-brief`.
- **9 read-only service roles (F7-residue migration; seat e joined with the bounded-B 5-seat registration):** `commit-message`, `commit-reviewer`, `commit-reviewer-a`, `commit-reviewer-b`, `commit-reviewer-c`, `commit-reviewer-d`, `commit-reviewer-e`, `ship-review`, `docs-steward`.
- **1 read-only primary-mode planner:** `plan` (migrated from `ask`).
- **1 dynamic-worker read-only leaf (opt-in `core/worker-read-only`):** `worker-read-only` — the prompt-scoped read-only worker; pure read-only (no `exec-sandbox` grant; carries `defer-triggers` only).
- **1 overlay-managed service role (not in `CoreLocationRules`):** `harness-release-readiness`.
- **Declared reviewer seats (opt-in `core/review-roster`, not counted above):** each project-named `commit-reviewer-<slot>` is emitted with the SAME `read_only` rule as the shipped leaves, but through the compiled roster rather than `CoreLocationRules` — so they are deny-all on `task`, carry no mutating `vh-agent-harness exec` surface, and vanish with the declaration.

All 20 core roles are asserted in `CoreLocationRules`
(`internal/permconfig/tables.go`); `harness-release-readiness` is
overlay-managed (the `.vh-agent-harness` release pack renders its block and
emits the same read_only surface). These roles draft text, review diffs,
audit changes, or edit via the Edit tool — none needs a mutating `vh-agent-harness exec` surface, so `read_only` is the correct least-privilege policy.

The `read_only` policy is **deny-first + canonical-exceptions-after**, which is
the correct shape under `findLast`: the trailing `allow` entries win over the
leading `deny`. A non-canonical harness verb (e.g. a future `vh-agent-harness
new-command` or any mutation verb) falls through to the `deny` because nothing
after it matches.

The canonical read-only verb inventory is **Go-owned** (defined once in
`internal/permconfig/tables.go` as `HarnessReadOnlyCommands`) and is **not**
copied per agent — every `read_only` role emits the same list. It currently
allows the safe read surface: `exec-ro *`, `guide`, `doctor`, `preflight`,
`diff`, `status`, `proposals`, `version`, `docs`, `example`, `sys-prompt`,
`help`, `--help`/`-h`, `skill list`, and `overlay docs *` (each with and
without arguments).

Withheld pending audit (still denied): `skill validate`, `logs`, `ps`.
Excluded entirely from the roster-wide read-only list: all mutation verbs
(`exec`, `shell`, `up`, `down`, `install`, `update`, `uninstall`,
`self-update`, `overlay new`), artifact producers (`diagnostics-export`), and
broad wildcards (`skill *`, `overlay *`).

`exec-sandbox` is a special case: it is NOT in the roster-wide
`HarnessReadOnlyCommands` (it runs arbitrary code), but it is granted
PER-AGENT via `ReadOnlyExtraAllows` to the read-only specialists that
genuinely need to run read-code: `researcher`, `repo-explorer`, and
`media-perception`. The grant is kernel-contained by the strict mode-floor
(`exec_sandbox.min_mode: strict`): the executed code cannot write outside
`./tmp/` or make network connections, so the agent keeps its read-only
character. See the Read-Only Execution Policy
(`.opencode/docs/agents/read-only-execution-policy.md`) for the Level B
mechanism and the paired floor+grant invariant.

`defer-triggers` is a second special case: it is the no-arg contained wrapper
that runs ONLY the canonical DEFER-trigger predicate checker
(`.opencode/scripts/check-defer-triggers.mjs`) under ModeStrict + NetDeny +
DefaultProfile — NO caller-controlled exe/script/mode/net (there are no
flags). It is granted PER-AGENT via `ReadOnlyExtraAllows` to `researcher` and
`worker-read-only` (the agents with a trigger-currency inspection charter).
Unlike `exec-sandbox`, it does NOT run arbitrary code, so it does NOT promote
an agent to Level B — `worker-read-only` receives `defer-triggers` but still
carries NO `exec-sandbox` grant. `coordination` is covered implicitly by its
broad allow wildcard (it is non-read_only, so it cannot carry the literal).
`repo-explorer` / `media-perception` keep `exec-sandbox` but deliberately do
NOT get `defer-triggers` (no trigger-currency charter). The checker writes its
git-capture scratch to `<repo>/tmp` (the sole RWDir) and uses a file-backed
stdout descriptor (not a pipe) so libuv does not allocate the
`socketpair(AF_UNIX)` that `NetDeny` blocks — this is what makes the checker
functional under the strict sandbox.

**Family read-only admission rule.** Each admitted verb appears as both the
scalar (`vh-agent-harness doctor`) and the wildcard (`vh-agent-harness
doctor *`) because its entire family is currently read-only — inspection flags,
no mutating subcommands. This is distinct from the `skill *` / `overlay *`
exclusion: those families already carry mutating verbs (`overlay new`; future
skill verbs), so a family-wide wildcard would leak a mutation to read-only
specialists. **Fail-open caveat:** while the wildcard form is used, the matrix
does not deny a *future* subcommand of an admitted verb — a future mutating
`doctor <subcommand>` (e.g. a repair/write/network/secret-sensitive path) would
inherit the allow unless the family is re-audited. Admission of `verb *`
carries a standing re-audit obligation; narrowing the wildcard while no
mutator exists is hardening (parked behind a named trigger), not a defect fix.

All canonical read-only verbs are protected keys — a config transform cannot
collide with or replace them, and a non-canonical harness pattern injected by a
transform lands BEFORE the Region 4 `deny`, so it is inert under `findLast`.

**Legacy compatibility:** the deprecated `devSh` and `harness` config keys
still accept the scalar values `allow`/`ask`/`deny` and normalize to the
matching `HarnessPolicy`. The new `read_only` value may be expressed through
any of `harnessPolicy`, `harness`, or `devSh`. Conflicting declarations across
these keys fail closed.

### Dry-run / failure behavior

- `update --dry-run` runs the transform and shows the changed config; writes
  nothing.
- `doctor` runs the same render pipeline, so a broken transform surfaces as
  drift/FAIL identically to `update`.
- If the transform file is absent, the render is byte-identical to the
  no-transform path (regression guard).

### Types-import pattern

```js
// .vh-agent-harness/config-transform.mjs
import { Decision, allow, deny, ask } from "./config-transform.core.mjs";

export default function transform({ context }) {
  return {
    permissionPatches: [
      { agent: "build", bash: [allow("./dev.sh *")] },
    ],
  };
}
```

> **SECURITY NOTE:** The transform CAN alter core-agent permissions (including
> the build agent), because it is trusted project-owned code (not sandboxed).
> Review every project transform as a **security policy**: a compromised
> transform could grant arbitrary bash access to any rendered agent. The Go
> validator (`ValidateTransformOutput`) enforces the output shape and rejects
> protected-key collisions, but the intent (which patterns to allow) is the
> project's responsibility. The advisory lint catches only obvious host-API
> misuse — it is not the security boundary.

## Common tasks

### Setup & configuration

- **Install / adopt:** `vh-agent-harness install --name <Name> --slug <slug>`
  (run with `--dry-run` first). On a GREENFIELD target a no-selector install
  seeds the frozen FULL recipe (`supervised` preset + every default-in shipped
  core capability and overlay pack; default-out items like `core/review-roster`,
  `session-progress-pilot` and `rule-text-pilot` are explicitly excluded — see
  "Greenfield bootstrap default" above); `--minimal` seeds the historical 8-agent baseline,
  `--profile <preset>` seeds a specific preset. Selectors are mutually
  exclusive and REJECTED on an existing install (edit
  `vh-harness-profile.yml` + `update` instead). Then `vh-agent-harness guide`
  for config steps.
- **Add domain agents/commands/skills:** `vh-agent-harness overlay new <pack>
  --agent <n> [--command <n>] [--skill <n>]` scaffolds the pack and wires it into
  `vh-harness-profile.yml` in one command (see "Scaffolding an overlay pack"
  below). Then `update --dry-run` and `update`. Or run `/harness` for the full
  manual recipe; a commented pack skeleton is under `vh-agent-harness example`.
  Do NOT edit the generated `.opencode/` tree or `opencode.jsonc` — those
  regenerate on `update`.
- **Describe the project:** `vh-agent-harness example .vh-agent-harness/AGENTS.mission.md
  > .vh-agent-harness/AGENTS.mission.md`, fill it in, `update` (composes `AGENTS.md`).
- **Configure any file:** `vh-agent-harness example <path>` prints its doc/template
  (no `*.example` files are shipped into the repo). `vh-agent-harness example` lists all.
- **Before changing `chunkTimeout` or a model's output cap:** read
  `docs/ai/stream-stall-recovery.md` — `chunkTimeout` bounds a zero-token
  provider stream stall, a plugin-raised `maxOutputTokens` (the
  `zai-max-output-tokens` pack) does not enlarge the runtime's
  context-overflow budget, and the retry ceiling is
  version-dependent.

### Execution

- **Run a command in the runtime:** `vh-agent-harness exec -- <cmd>` (the `--` is
  optional — the command's own flags pass through, e.g. `exec bash -c '…'`,
  `exec pytest -k x`; put any harness flags BEFORE the command). Mutating
  commands are allowed. Blocked: the forbidden patterns, the commit gate, a
  git mutation in the payload, and a direct `rg` payload carrying a
  program-executing flag (the two bullets below).
  Put env vars / `timeout` INSIDE the command (`exec bash -c 'FOO=1 cmd'`), never
  as a host prefix.
  - **Exit code + output honesty (exec family):** `exec`/`exec-ro`/`shell`
    propagate the CHILD's real exit code — `exec bash -c 'exit 3'` exits 3, not
    1 (the child's code is the honest signal; scripts should assert the real
    code, never `==1`-on-any-failure). `exec-sandbox` always did (it bypasses
    cobra via `os.Exit(code)`). On a child failure the exec family prints the
    `Error:` line and does NOT dump the Usage/Flags block (a child failure is
    not a usage error). Genuine non-child errors (permission denials, hook
    failures, the silent `errSilent` sentinel used by diff/doctor) still exit 1.
    (v0.23.0; see `templates/migrations/v0.23.0.md`.)
  - **Git mutations are denied at both layers.** `vh-agent-harness exec git
    <mutation>` — with OR without a leading global flag (`exec git --no-pager
    commit`, `exec git -C /x push`, `exec git --git-dir=/x commit`, `exec git
    commit`) — is denied by the Go binary backstop (before the JS gate runs) AND
    by the shell-guard JS gate, and must route through the commit-gate /
    committer agent. Read-only git through exec (`exec git --no-pager status`,
    `exec git -C /repo log`) and all non-git exec mutations (`exec mkdir`,
    `exec pytest`, `exec npm test`, `exec bash -c '...'`) are unaffected — the
    guard is git-mutation-scoped only and does not default-deny. Nested-shell
    git (`exec bash -c 'git …'`) is governed by the existing forbidden-pattern
    chain-guard scan, not this guard. (F1 fix, v0.5.0; see
    `templates/migrations/v0.5.0.md`.)
  - **A direct `rg` payload carrying a program-executing flag is denied.**
    `vh-agent-harness exec rg --pre=./x.sh pat` and
    `vh-agent-harness exec rg --hostname-bin=./x.sh pat` (attached or
    separated form) are denied by the Go binary BEFORE the JS gate runs. The
    scan runs on the REAL payload arguments — it is the only flag scan for rg
    at this gate, the shell-guard plugin carrying no rg flag rule — so an
    operand such as `-e "x -- y"` is an operand, not a terminator. The rule is
    rg-only and does not default-deny (other writes
    through `exec` are what `exec` exists to run), and it reads a DIRECT `rg`
    payload only — a launcher or a path-spelled binary in front of it
    (`exec env rg --pre=x .`, `exec ./rg --pre=x .`) and a shell payload
    (`exec bash -c 'rg --pre=x .'`) are not scanned. **KNOWN LIMIT:** the
    shell-guard plugin does not deny a BARE `rg --pre=…` and `rg *` is
    allowlisted, so nothing prompts for it; a raw-string rule cannot converge
    because a command substitution can assemble the flag at run time. The
    remedy is `vh-agent-harness exec-ro rg …`, which denies the flag. See
    `docs/ai/shell-execution.md` → "Flag rules for read tools".
- **Use an existing wrapper for execution:** in `run-shape.yml` set
  `backend: proxy` and `proxy_command: ["./dev.sh", "exec"]`.
- **Run a command as read-only intent, classified host-side (no prompt):** `vh-agent-harness exec-ro -- <cmd>`.
  exec-ro is a HOST-SIDE INTENT CLASSIFIER that runs BEFORE backend dispatch: it
  classifies the command against the host repo path, then delegates to the
  selected runtime backend. It is NOT proof that the backend payload is
  OS-sandboxed or on read-only mounts — under proxy/docker-compose the classified
  command runs in-container against the container's filesystem view. This is a
  general read-only execution gate enforced INSIDE the Go binary (a separate,
  narrower gate than `exec`). It is allowlisted in `opencode.jsonc` as
  `vh-agent-harness exec-ro *: allow` for every agent, so opencode NEVER prompts
  for it — which means **exec-ro itself is the only gate** and hard-DENIES
  anything dangerous. Classifier = curated allowlist + default-deny:
  - **Non-git:** the binary must be a known read-only inspection tool from the
    `readonly` command group (`ls`, `cat`, `jq`, `grep`, `rg`, `wc`, `head`,
    `tail`, `find`, …). Anything else (`npm install`, `rm foo`, `curl`,
    `python script.py`) → DENY. A matching binary ALSO cannot carry a known
    write/exec-capable flag — exec-ro denies find's `-delete`/`-exec`/`-execdir`/
    `-ok`/`-okdir`/`-fls`/`-fprint`/`-fprint0`/`-fprintf` (delete files, run a
     program, or write the listing to a file), sort's `-o` (its value attached
     or next)/`--output[=file]` (writes sorted output to a file; a combined
     short cluster with another letter ahead of the `o`, such as `-ro` in
     `sort -ro out in` given as separate arguments, and an abbreviation of
     `--output`, such as `--o=out`, are not read as `-o` — known residuals),
     rg's
    `--pre`/`--hostname-bin` (attached or separated; ripgrep executes the
    named program as a pre-processor over every searched file, or to determine
    the system's hostname), and requires `sed` to carry `--sandbox`
    (which disables its `e`/`r`/`w` commands) AND independently denies `sed`'s
    `-i`/`--in-place` (which `--sandbox` does NOT disable) — so under exec-ro
    the only ALLOWED sed form is `sed -n --sandbox …`. For rg the scan stops
    at a `--` that is an options terminator, so `rg -- '--pre=x' file`
    searches for the literal; a `--` that an option before it consumes as its
    value is no terminator (`rg -e -- --pre=./x.sh .` runs the pre-processor).
    `--pre-glob` is a filter with no effect unless `--pre` is given and is not
    denied. **Accepted heuristic
    residual (F7):** the `-i` matcher only recognizes bare `-i`,
    `--in-place`/`--in-place=`, and `-i<suffix>` forms where the suffix starts
    with a NON-ALPHA character (`.`, digit, `_`, …). Alpha-leading suffixes
    like `-ibak` or `-iX` are NOT matched (they look like a hypothetical
    future `-iX` flag rather than `-i<backup-extension>`); a write-vector via
    `sed -n --sandbox -ibak f` is accepted as a residual because exec-ro is
    explicitly heuristic (exec-sandbox is authoritative) and the cost of
    false-tripping on a future `-iX` was judged higher than the cost of
     accepting this residual. See
     `TestClassify_SedInPlaceAlphaSuffixIsAcceptedResidual`. A sed short
     cluster that contains `i` (`sed -n --sandbox -ni p f`) is not read
     either. (Binary-level
    heuristic denylist of the known prompt-free non-git write/exec vectors; a
    per-binary safe-flag allowlist is deferred and the OS-level exec-sandbox is
    the authoritative layer for the long tail of unknown flags ON THE HOST-SHELL
    BACKEND — exec-sandbox is host-local-only and does not follow the payload
    into a proxy/docker-compose container. The `readonly`
    group entry itself is left as `find *` / `sort *` / `sed -n *` / `rg *` on
    purpose: it also feeds the shell-guard L2 permission.bash emission for ALL
    agents, and widening it would emit a broader prompt-free rule for every
    agent and reopen the vector at the L2 layer. The flag rules live in the Go
    binary — the exec-ro classifier and the `exec` gate's rg rule — never in
    the group entry; the shell-guard plugin has no structural flag rule for a
     bare command. See `docs/ai/shell-execution.md` → "Flag rules for read
     tools" for the residuals NOT closed by the flag rules: a configuration
     file named by the inherited `RIPGREP_CONFIG_PATH` environment variable can
     carry `--pre`, and `-z`/`--search-zip` runs decompression binaries found
     on `PATH`; an abbreviation of a denied long flag that carries no
     whitespace is not matched in a tool that accepts abbreviations
     (`git grep --open=x pat`; `git diff` and `git log` match their own
     option names exactly); sort's `--compress-program=PROG` (runs PROG) and
     `-T DIR` (writes temporary files under DIR) are not matched.)
  - **Git:** the verb is isolated past global flags (a Go port of the
    shell-guard `walkGitGlobals` walker — same flag registry, same `-C`
    classification). The verb must be in `git_readonly`; mutation verbs
    (`commit`, `push`, `reset`, `rm`, …) and unknown verbs → DENY. A readonly
    verb ALSO cannot carry a known write/exec-capable SUBCOMMAND flag — exec-ro
    denies `--output`/`--output=<path>` (writes diff/show/log output to a file),
    `--ext-diff` (invokes the configured external diff driver), grep's
    `-O`/`--open-files-in-pager[=<pager>]` (runs a pager binary over the matching
    files), and the textconv/filter family `--textconv`/`--filters` (invoke
    configured diff/filter driver programs) across all readonly verbs
    (verb-level heuristic denylist of the known prompt-free write/exec vectors;
    a per-verb safe-flag allowlist is deferred and the OS-level exec-sandbox is
    the authoritative layer for the long tail of unknown flags ON THE HOST-SHELL
    BACKEND (exec-sandbox is host-local-only and does not follow the payload into
    a proxy/docker-compose container) — including diff/log textconv, which is
    default-on when configured via gitattributes and is therefore a residual the
    flag-level denylist cannot fully close).
  - **The classifier reads the REAL arguments** of the command, never a
    string re-split on whitespace. One consequence is a reviewed loosening:
    under exec-ro a flag-shaped fragment INSIDE ONE quoted operand is data,
    because the receiving program cannot read it as an option —
    `exec-ro git log --grep "a --output=b"` is ALLOWED, while
    `exec-ro git diff --output=tmp/out.txt` is STILL DENIED and
    `exec-ro git log --grep=x --output=f` is DENIED (the flag is its own
    argument). Whitespace inside ONE argument is data in three shapes: an
    operand; the value an option takes as the next argument
    (`exec-ro git -C "<repo>/a commit" log` — the path is still classified: an
    absolute path inside the repo is accepted, a relative or outside path is
    denied, and the config/exec git globals still deny); and the value a
    long option carries after `=` (`exec-ro git log --format="%H %s"` is
    ALLOWED). The loosening assumes the runtime backend hands the program the
    same arguments (the `proxy` backend's wrapper must forward them unchanged,
    as `"$@"`). The loosening stops there: an argument that begins with `-` and
    carries whitespace — a space, a tab, a carriage return, … — is option
    text, which a tool reads as options (GNU sort reads the single argument
    `"-ro --output"` as `-r`, then `-o` with a file name), so exec-ro DENIES
    it — `exec-ro sort "-ro --output"` is DENIED, and so is
    `exec-ro git log "--grep a --output=b"`. An abbreviation of a
    denied long flag, or of a git global flag the classifier reads, is not
    passed through as one argument (`exec-ro sort "--o=out file" in`
    is DENIED: GNU sort reads `--o` as `--output`; so is
    `exec-ro git "--namespace=a b" log` — pass such a value as the next
    argument). The VALUE an option takes
    as the next argument is still read, and a flag-shaped word there is
    denied all the same (`exec-ro rg -e --pre=x pat`): skipping a value
    position would make the
    deny depend on ripgrep's option table. To search for a flag literal that
    carries no whitespace, write the pattern after `--`; a flag-shaped
    argument that carries whitespace is option text and is denied. The
    exec-sandbox best-effort fallback runs
    the same classifier's argv form on the real arguments — the same flag
    rules, but without the shell-metacharacter gate.
  - **Shell metacharacters are refused** (conservative deny-on-unparseable): any
    of `|`, `;`, `&`, `$`, backtick, `>`, `<`, newline → DENY. exec-ro is a fast
    script-level heuristic (spoofable by complex shell), so it refuses pipelines
    / sequences / subshells / redirects outright. For those, invoke the bare
    command directly — it goes through the normal permission table, which may
    prompt — or, for multi-step work, run a script under `./tmp/` as one
    `vh-agent-harness exec` invocation; the deny notice points at the bare
    command.
  - **`-C` handling** matches shell-guard's contract: relative `-C` (`-C .`,
    `-C ./sub`) → DENY+notice (not auto-normalized); external absolute `-C`
    (`-C /external`, `-C ../`, `--git-dir=/external`) → DENY+notice (exec-ro is
    allowlisted and cannot prompt, so it cannot reach external repos); an
    in-repo absolute `-C` (a subdir of the repo root) → ignored for
    classification, ALLOW if the verb is read-only. **Accepted heuristic
    residual (F6):** path classification applies to the SPACED form
    `-C <path>` only; the ATTACHED short form `-C<path>` (e.g.
    `git -C/tmp/out-of-repo diff`) is NOT path-classified — the verb is still
    extracted past the unrecognized flag, so mutations (`git -C/tmp/x commit`)
    are still caught, but a readonly verb against an external repo is allowed
    through. This is accepted because exec-ro is explicitly heuristic (the
    authoritative layer is the OS-level exec-sandbox) and a fix would require
    maintaining equivalent semantics in both this Go classifier and the JS
    shell-guard walker plus parity tests — not justified by the demonstrated
    benefit (worst case is "readonly verb against an external repo", not a
    mutation bypass). See `TestClassify_GitAttachedCIsAcceptedResidual`.
  - exec-ro **executes the command exactly as given or DENIES** — it never
    rewrites the command. On DENY it prints a human-readable notice to stderr and
    exits non-zero (no prompt, since the outer invocation is allowlisted).
  Use `exec-ro` when an agent wants prompt-free read-only inspection (git or
  non-git). If `exec-ro` DENIES a command, the command was not proven read-only
  and was not executed: DENY is final for that invocation — exec-ro never
  rewrites or re-runs it, and the same command must not be re-issued through
  another verb to dodge the verdict. What the notice offers is a different
  route for the WORK, each with its own gate: for separately identified,
  explicitly granted host-local read-code work, use
  `vh-agent-harness exec-sandbox` when the calling role has the grant AND the
  applicable mode-floor (`exec_sandbox.min_mode`) supplies the required
  containment; it does NOT follow a command into `proxy`/`docker-compose`
  backends. Use `exec` for genuine mutation, anything with shell plumbing, or
  runtime/backend execution.
- **Run a command under a kernel-enforced HOST-LOCAL Linux sandbox:** `vh-agent-harness exec-sandbox [--sandbox=off|best-effort|strict] [--net=deny|allow|ask] -- <cmd>`. An optional **mode floor** (`exec_sandbox.min_mode` in `run-shape.yml`) can clamp the effective mode UP so a caller can never run below the configured minimum (see "Mode floor" below).

  **Two execution planes (read this).** The exec commands look like one family
  but sit on two disjoint planes. `exec` and `exec-ro` dispatch through
  `resolveBackend()` and are runtime-backend-aware: under `host-shell` they run
  on the host; under `proxy`/`docker-compose` they run INSIDE the container.
  `exec-sandbox` is a HOST-LOCAL Landlock+seccomp trampoline that NEVER calls
  `resolveBackend` and always runs on the host. The Landlock/seccomp
  restrictions apply only to the host process tree directly launched by the
  trampoline; they do NOT become Docker, proxy, or remote-backend security
  policy (Docker is client/server, so a daemon-created container process is
  governed by the container's own policy, NOT the caller's Landlock/seccomp
  profile). Wrapping a `docker compose exec`/proxy payload in `exec-sandbox`
  constrains the local client process but NOT the in-container payload.

  exec-sandbox composes two pure-Go, unprivileged, kernel-enforcing primitives:
  **Landlock** (filesystem integrity) + **pure-Go seccomp-BPF** (network +
  high-risk syscall hardening). It is layered WITH exec-ro (they compose, exec-
  sandbox does NOT replace it): exec-ro is the script-level heuristic pre-filter
  (fast, spoofable by complex shell); exec-sandbox is the kernel-enforced
  authoritative layer for HOST-LOCAL execution (survives bypass attempts because
  it is enforced in the kernel, not in Go user-space). Single static Go binary —
  no bwrap, no cgo, no libseccomp. **Build prerequisite:** source builds require Go 1.25+ (`go.mod`
  requires `go 1.25.0`, bumped from 1.22 for the new OS-primitive deps); the
  binary remains a single static build via `CGO_ENABLED=0`. Binary self-update
  (`vh-agent-harness update` from the installed binary) is unaffected.

  **HONESTY FRAMING (read this):** exec-sandbox is an **integrity + network**
  boundary, NOT a confidentiality/path-hiding boundary. Landlock is additive:
  denied paths stay **visible** (stat-able, metadata exposed) but unwritable
  (EACCES on open-for-write). The promise is "the command cannot WRITE or
  NETWORK outside the contract," NOT "the command cannot SEE anything." `stat
  ~/.ssh` succeeds (metadata visible); `ls ~/.ssh` fails (cannot open directory
  for listing); `touch ~/.ssh/foo` fails (EACCES). This is by design — v1
  accepts "inaccessible but visible" rather than adding bwrap path-hiding
  (deferred to roadmap as O3).

  **Architecture (two-stage re-exec trampoline):** the parent feature-detects
  (raw `landlock_create_ruleset` probe + `seccomp.Supported()`), serializes the
  profile to env vars, then fork/execs itself as a hidden
  `__exec_sandbox_child` in a new session/process group (`Setsid`). The child
  installs protections in order — `PR_SET_PDEATHSIG(SIGKILL)` (dies if parent
  harness dies) → `SetNoNewPrivs` → seccomp filter (`FlagTsync`) →
  `landlock.V9.BestEffort().RestrictPaths` → `syscall.Exec` — then replaces its
  process image with the target. Landlock is per-process/irreversible so it
  MUST be in the child, not the parent. The child also sets
  `GIT_OPTIONAL_LOCKS=0` in the target environment (parent sets before fork).

  **Default profile (Profile B):**
  - Read: repo root, `/usr`, `/bin`, `/sbin`, `/lib`, `/lib64`, `/lib32`,
    `/etc`, `/dev`
  - Write: `./tmp/` only (plus `/dev/null` as RW — writes discarded by kernel)
  - Network: denied (seccomp blocks socket/connect/bind/listen/accept/sendto/
    recvfrom)
  - `.git`: read-only (inherited from repo root — Landlock is additive: a
    subpath cannot be less restrictive than its parent in one layer)
  - Sibling repos / home-sensitive paths: denied (not in ruleset → EACCES on
    open; metadata may still be visible via `stat`)

  **Compile-class workloads do not fit the sandbox** (any kernel-enforced
  mode, strict included): a compile writes to the Go module cache
  (`~/go/pkg/mod`), the build cache (`$GOCACHE`, default `~/.cache/go-build`),
  and its output path (`-o bin/…`) — all outside `./tmp/`, so `make build` /
  `make doctor` / `go build` fail there with permission-denied. That is the
  accepted tradeoff of the write-`./tmp/`-only contract (mode-floor memo
  addendum, 2026-11-18): route compile-then-run verification through
  `vh-agent-harness exec make doctor` instead, and keep `exec-sandbox` for
  read-code that fits its profile. No shell-guard gate runs inside it: the
  boundary is the kernel profile (or, in best-effort mode without kernel
   support, the exec-ro classifier). Under the kernel profile a toolchain
   installed under the home directory cannot start there. Under the default
   `--net=deny` policy (which a `strict` mode floor also forces) the network
   blocklist denies `socketpair` too (it returns `EPERM`), so a test runner
   that talks to its child processes over a local socket — `node --test`, for
   example — cannot run there while network is denied.

  **Modes (`--sandbox`):**
  - `off` — no sandbox; run directly.
  - `best-effort` (default) — use OS sandbox if available; otherwise print a
    LOUD warning and fall back to exec-ro classification level (import
    `execro.ClassifyArgs` read-only, on the REAL arguments; run if allowed,
    deny if not).
  - `strict` — require OS primitives; fail-closed (exit non-zero, do not run)
    if unavailable.

  A **mode floor** (see below) can clamp the effective mode UP from the
  caller's `--sandbox` choice, so e.g. `--sandbox=off` under a strict floor
  silently runs at `strict` instead.

  **Network (`--net`):** At the syscall layer this is a binary filter: seccomp
  blocks network syscalls when denied, permits when allowed. Default = deny.
  - `deny` — block socket/connect/bind/listen/accept/sendto/recvfrom via
    seccomp (ActionErrno; the command gets EPERM/ENOSYS on the syscall).
  - `allow` — permit network (no network blocklist; high-risk syscalls like
    ptrace/bpf/mount/unshare remain blocked).
  - `ask` — interactive `[Y/n]` prompt to stderr (TTY only). **Non-TTY →
    hard-deny + stderr notice + exit non-zero** (agents CANNOT auto-accept).
    The ask decision is resolved in the PARENT before forking the child, so the
    child trampoline only ever sees deny or allow.

  **Mode floor (`exec_sandbox.min_mode`):** a project may set a binary-enforced
  minimum sandbox mode so a caller can NEVER downgrade below it — regardless of
  the `--sandbox`/`--net` flags passed on the command line. Configured in
  `run-shape.yml` (project-owned):
  ```yaml
  exec_sandbox:
    min_mode: strict   # off | best-effort | strict
  ```
  - **strict floor** — clamps BOTH axes: `--sandbox` is forced to `strict`
    (writes outside `./tmp` become Landlock-impossible) AND `--net` is forced to
    `deny` (network becomes seccomp-impossible). `--sandbox=off` and
    `--net=allow` are silently upgraded; the caller cannot escape.
  - **best-effort floor** — clamps `--sandbox` up to at least `best-effort`.
  - **explicit `off`** — no clamp; the flags behave as documented above. This is
    a DELIBERATE opt-out (the project explicitly accepts uncontained execution).
  - **ABSENT (no `exec_sandbox` block / no `run-shape.yml` anywhere in the
    chain)** — the contained no-flag default (`best-effort`) and any explicit
    stricter mode are honored exactly (standalone contained behavior). An
    EXPLICIT `--sandbox=off` downgrade is **REFUSED** — silence is not consent
    to disable containment. Because `run-shape.yml` is project-owned, the
    harness cannot ship a floor with the exec-sandbox grant, so every adopter is
    unfloored by default until they add the key; the refuse is what keeps an
    explicit downgrade from becoming fully uncontained in an unfloored repo. To
    disable containment deliberately, set an explicit `min_mode: off`.
  - **Discovery** — the floor root walks the ENTIRE ancestor chain from BOTH
    the real (physical, symlink-resolved) cwd AND the `--cwd` target, taking
    the MOST RESTRICTIVE floor found across the whole chain (not
    nearest-wins). A child `run-shape.yml` without an `exec_sandbox` block is
    skipped (walk continues); a weakening child floor (`min_mode: off` planted
    under `./tmp/`) is overridden by a stricter enclosing parent. A
    subdirectory invocation, an out-of-project `--cwd` targeting a
    strict-floored project, or a weakening child floor cannot escape an
    enclosing parent's strict floor. (An explicit `off` at any level counts as
    a configured floor — the absent-vs-explicit-off distinction is what the
    refuse hinges on: absent refuses the downgrade, explicit off honors it.)
  - **Fail-closed** — a present-but-BROKEN floor (wrong type, value/key typo,
    YAML syntax error, directory at the path, or unreadable file) makes
    exec-sandbox REFUSE to run uncontained rather than silently dropping the
    floor. A genuinely ABSENT floor is distinct from an explicit `off`: absent
    refuses an explicit `--sandbox=off` (see above), while still honoring the
    contained default and stricter modes.
  - **Seed default** — new installs seed `min_mode: strict` via
    `defaultRunShapeSeed`. On `update` from a pre-floor version, an existing
    consumer's `run-shape.yml` is preserved (project-owned), so the floor is
    NOT retroactively applied until the consumer adds the key (the absent-floor
    refuse + the `exec-sandbox-floor` doctor WARN are what protect existing
    adopters in the meantime). Fail-closed if OS primitives are unavailable
    under a strict floor.

  **Seccomp policy = focused BLOCKLIST, not broad allowlist.** Default action
  is ALLOW; the blocklist covers (a) network syscalls when `--net=deny`, and
  (b) always-blocked high-risk syscalls: ptrace, process_vm_readv/writev, bpf,
  perf_event_open, open_by_handle_at, mount/umount2/pivot_root/move_mount/
  fsopen/fsmount/fsconfig/open_tree, unshare/setns, swapon/swapoff, reboot,
  settimeofday/clock_settime, kexec_load/kexec_file_load, init_module/
  finit_module/delete_module, vmsplice. clone/clone3 are intentionally LEFT
  ALLOWED (blocking them breaks normal fork/thread creation); namespace defense
  relies on blocking unshare/setns/mount/pivot_root/move_mount/fs* instead.

  **macOS = Linux-first.** No Seatbelt profile in v1. On macOS, strict fails
  closed (no primitives); best-effort prints a loud warning and falls back to
  exec-ro classification. macOS must NEVER pretend protected.

  Use exec-sandbox when you want kernel-enforced HOST-LOCAL guarantees that the
  command cannot write outside the repo/tmp contract or make unauthorized network
  connections. Compose with exec-ro on the host-shell backend: exec-ro is the
  fast pre-filter; exec-sandbox is the authoritative backstop — but ONLY for
  host-local execution. Under proxy/docker-compose, exec-ro's classified command
  runs in-container and exec-sandbox cannot follow it; use backend-native
  container security for in-container containment.

### Work tracking

- **Track work:** `docs/planning/backlog.md` is the canonical task-status source
  of truth (seeded on install, `project_owned`). Agents edit it **freely** under
  the hybrid split-commit discipline: re-read from disk before editing, edit
  only your own task rows (stable IDs), and **commit backlog separately from
  code** so a concurrent backlog edit can't collide with your code commit. On
  a concurrent backlog race, re-read from the new HEAD, re-apply your row, and
  retry — **do
  NOT revert `backlog.md`** (that discards a collaborator's update); in
  particular, `commit-gate.sh revert docs/planning/backlog.md` is the
  blind-revert anti-pattern on the ledger. Load the `backlog` skill before
  editing. DEFER / p2 / follow-up findings follow a **drain-first** lifecycle
  (see `docs/coordination/RECORD_LIFECYCLE.md`): they pass an **admission bar**
  (resolve-first / admitted-value — precise question, concrete area + file
  scope, validation approach, an ADMITTED BLOCKER, a ground-truth-derivable
  trigger when deferral is trigger-dependent, provenance, dedup) before they are
  filed as a `draft` card in `.local/coordinator/tasks/` (via `/write-task`),
  and are **drained directly** by default — no backlog row is created before or
  after. A card is promoted to a backlog row ONLY when it crosses a boundary
  (blocked / owner-change / must-survive-session); only then does the promoter
  apply the Definition of Ready (and the predicate checker,
  `.opencode/scripts/check-defer-triggers.mjs`, promoter-use-only, never
  blocking, confirms a trigger for trigger-gated candidates). A `completed` card is **retired only on landing** — never on review approval
  alone — when a commit carrying the exact `Task-Card: <card-id>` trailer line
  is reachable from any local branch tip. The verifier searches with
  `git log --branches` and post-filters for exact trailer-line equality
  (see `docs/coordination/RECORD_LIFECYCLE.md`); the `commit-message` agent
  authors the trailer, and the committer is pass-through.
  The landing commit (carrying the card id) is the durable record: no
  tombstones, no done-rows, checkpoints only for campaign closeouts / reopenable
  decisions. Run `/backlog-cleanup` (or `vh-agent-harness exec node
  .opencode/scripts/normalize-backlog.js`) to tidy/archive after a batch edit.
  Roadmap intent lives in `docs/planning/roadmap.md`. The backlog is an
  **eventually-consistent ledger**: the safety model is (a) the **commit-gate
  preflight** — `acquire` refuses any path list that mixes
  `docs/planning/backlog.md` with code/docs changes, so split-commit is
  ENFORCED, not advisory (no real-time per-edit nudge is achievable in opencode
  v1.14.x, so agents learn the discipline at the commit boundary from the
  rejection message); (b) the **promoter-cycle reconciliation** — each cycle the
  promoter runs `normalize-backlog.js --check`, reconciles holding-area cards
  against backlog rows, and lands backlog changes as a backlog-only commit; and
  (c) the **`backlog` skill** as the agent's procedure reference. Code commits
  never wait on a backlog blob.
- **Retire transport cards with `/task-delete <id> [force]`** (validated,
  irreversible removal of the card and its local report directory, NOT a
  lifecycle status). It does not mark cancelled, create a tombstone/archive,
  edit `backlog.md`, or bypass promotion, review, or closeout gates. Accept
  exactly one explicit id; reject wildcard, batch, whitespace-separated,
  and path-like input. Surface the card and report directory before deletion
  and print the returned `removed` summary afterward. No commit follows —
  the transport is gitignored.

  `draft`, `ready`, and `cancelled` cards are freely disposable; direct
  `rm` of the gitignored card file remains an equivalent operator path for
  those statuses. `working`, `reported`, and `blocked` cards are protected
  without explicit `force`. Direct `rm` of a `completed` card is forbidden:
  ordinary retirement requires both **landing proof** (the exact
  `Task-Card: <card-id>` trailer reachable from any local branch tip) and
  **retention preservation**. The v3 closeout `decision_record` declares one
  slot per decision item, represented as `verbatim`, `curated`, or
  `sanitized`; each declared slot must resolve to committed, local-branch-
  reachable (`refs/heads/*` — detached `HEAD` alone never qualifies) carrier
  content containing the card-id anchor and that item's handle together on
  the same surface (for pinned `commit` carriers: the commit message itself
  OR one regular committed file blob `100644`/`100755` at that revision,
  discovered via non-binary path scan up to 64 anchor-bearing blobs;
  split-surface, split-blob, and symlink entries never verify). The landing
  trailer alone is insufficient.

  When a valid, branch-reachable `commit` carrier deterministically misses
  the anchor and/or handle (`anchor_missing`, `handle_not_in_carrier`, or
  `anchor_handle_scattered`), the gate also accepts a committed,
  branch-reachable document under `docs/checkpoints/`,
  `researches/decisions/`, `researches/sources/`, or `docs/planning/` whose
  basename contains `retirement-carrier`, with both anchor and handle
  together in one committed regular blob. This fallback does not rescue
  unresolvable, unreachable, unreadable, or cap-exceeded pins, or
  artifact-carrier path misses.

  `force` is an explicit operator-supplied, emergency-only override of the
  protection gates, including landing and preservation; never auto-retry
  with it, and surface any returned destructive warning. Full preservation
  and compatibility rules: `docs/coordination/RECORD_LIFECYCLE.md` and
  `docs/coordination/CLOSEOUT_TEMPLATE.md`. Command procedure:
  `.opencode/commands/task-delete.md`.
- **Model-originated skill proposals use a parallel transport,
  `/skill-propose`.** A model that identifies a reusable workflow worth becoming
  a repo-local skill captures it as a structured `draft` card under
  `.local/coordinator/skill-proposals/` via `/skill-propose create` (backed by
  the `save_skill_proposal` plan-state operation) — gitignored LOCAL CANDIDATE
  TRANSPORT, never truth, never authority. This is the sanctioned intake
  surface; the `/init` direct-write path (a model writing `SKILL.md` directly
  into `.opencode/skills/`) is REJECTED. Provenance is enforced at the write
  layer: nested `metadata.proposal-origin: model-session` stamped from the real
  session; a top-level `created_by` is REFUSED. The human gate is load-bearing
  and **documentation-enforced** (same pattern as task-card promotion — the
  plan-state tool surface is one tool with an operation enum and cannot
  distinguish human from model callers, so `set_skill_proposal_status` cannot
  be scoped out of agent-reachable plan-state):
  `/skill-propose accept|reject <id>` moves a `draft` to `accepted`/`rejected`
  (terminal); a model cannot move its own proposal out of `draft`, and the
  downstream mechanical gates (overlay authoring → S2 → pilot → evidence →
  core promotion) hold regardless of who calls it. Acceptance
  creates NOTHING — it only records human approval for SEPARATELY AUTHORIZED
  overlay authoring under `.vh-agent-harness/overlays/<pack>/skills/`, followed
  by the unchanged S2 → overlay pilot → external evidence → core promotion path.
  `/skill-propose delete <id>` retires an unpromoted card (like `/task-delete`,
  destructive hard removal of gitignored transport, NOT a lifecycle status).
- **Repo-scoped pause on NEW work (`pause-new-work`).** `vh-agent-harness
  pause-new-work {engage|status|disengage}` writes/removes a sentinel file at
  `.opencode/state/pause-new-work.json` that covered **dispatch** seams read to
  REFUSE new-work admissions with a clear message. **Naming is load-bearing: this
  is NOT a global pause, NOT an abort/kill switch, and NOT an agent-loop
  interlock** — it pauses only NEW work across the enumerated dispatch
  entrypoints. **While engaged, the pause refuses every new child dispatch made
  through a covered seam.** Engaging sends no signal and cancels no running
  process or OpenCode response, but that is NOT a promise that a running
  workflow can finish: a workflow stalls when its next step needs a new child
  dispatch. Nothing resumes by itself: the refused step has to be retried
  after you disengage. The `engage` output and the refusal messages still
  say "In-flight work is NOT affected.", and `status` still says "in-flight
  work is unaffected"; read both as "nothing running is cancelled", not as
  a finish guarantee. Covered seams (refused when engaged): coordination
  task activation (`ready`->`working` only), bgshell
  **launch + resume** (NEW spawn only; the stop/SIGTERM path is deliberately
  untouched), OpenCode TaskTool dispatch (`@subagent` / new child task — the
  plugin blocks ONLY `tool:"task"`, never a blanket `tool.execute.before`), and
  the dispatch commands `/implement` `/implement-goal` `/research`
  `/solution-brief` `/deep-research` (the "begin new delegated work" class;
  names match exactly and are case-sensitive; the list is
  `PAUSE_BLOCKED_DISPATCH_COMMANDS` in `.opencode/scripts/pause-new-work.js`;
  `/deep-research` ships via the native-deep-research-pilot overlay pack — in
  repos without that pack the blocklist entry is inert). **Commands that still
  fail while engaged:** a command that runs by spawning a child task
  (`subtask: true` in its command frontmatter — the way to re-derive this
  list) is admitted by name, because it is not one of the five, and is then
  refused when it dispatches its child. Current list: `task-list`,
  `commit-review`, `ship-review`, `checkpoint-open`, `docs-sync`, `read-files`,
  `repo-map`, `plans`, `adopt-plan`, `approve-plan`, `backlog-cleanup`,
  `workstream-open`, `session-name`, `task-contract-open`. **Commits:** a
  session that has not yet handed off to `committer` cannot start that
  hand-off while paused. Work already dispatched is not cancelled, but the
  same rule applies to its next step: a running `committer` must delegate to
  `commit-reviewer` before it commits, and that reviewer dispatches its own
  cascade leaves, so the hand-off stalls whenever its next such dispatch has
  not already happened. No review or commit gate is relaxed. **Task cards:**
  `normalizeCoordinationTaskRecord` reads a `working` card as `ready` when it
  has no recoverable owner. Two repairs run first: a sole historical session
  alias becomes the active owner, and a missing claim time is borrowed from
  `updated_at`, then `created_at`. If an owner or a claim time is still
  missing, the card becomes `ready` and `activateCoordinationTask` refuses it
  as new dispatch. That `ready` is a read projection only: plain saves,
  metadata update, ready, research-contract repair and the recurrence merge
  refuse to persist it as `ready`. Resume with `/resume-task <id>` from a bound
  session (pause disengaged, current `f3_design_readiness` envelope, complete
  research contract for research tasks); `/task-repair` is not recovery, and a
  card `/resume-task` refuses needs operator recovery. A `working`->`working`
  resume, or a forced takeover, of a card that is still `working` after
  normalization (valid owner and claim time) is continuation and is not gated.
  Deliberately NOT blocked at the
  command seam: ordinary chat, diagnostic tools, ordinary non-dispatch tool
  calls by a running turn, `/resume-task` (it is BOTH a new-dispatch AND a
  continuation entry point — the precise `ready`->`working` gate in
  `activateCoordinationTask` is the seam, so a `ready` card is refused while a
  `working` card resumes), and `/write-task` (which creates candidate
  transport and does not begin execution). **Scope:** one sentinel per checkout
  by default; linked git worktrees are not covered (each has its own
  untracked `.opencode/state/`). Setting `OPENCODE_STATE_ROOT` points the JS
  consumers, the bgshell port and the CLI verbs at one shared state root (the
  CLI verbs locate the harness install from the current directory first and
  apply the override only inside one; outside any install, `engage` errors and
  `status`/`disengage` report disengaged without consulting it). Use an
  absolute path for the override: the CLI verbs resolve a relative one
  against the current working directory each time they run. **Not
  covered:** processes started outside bgshell, and commands that are not on
  the denylist (they are admitted by name). **Evidence:** a command typed as
  ordinary chat text, instead of dispatched as a real command, never reaches
  the plugin. Live evidence covers headless runs only (`opencode run
  --command`, 2026-11-23: `/deep-research` refused at the command seam;
  `/task-list` admitted there and then refused at the TaskTool seam — see
  `docs/checkpoints/2026-11-15-restudy-resolve-now-retirement-carrier.md`,
  entry `defer-018-pause-new-work-live-opencode-plugin-validation`);
  the other 13 commands rest on the same mechanism and on tests, and the
  interactive TUI path is unverified. **What the pause is not:** not a
  single-writer lock, not a reservation, not a drain, and not a quiescence
  guarantee — ordinary writes by running work continue. The sentinel contract
  is ONE shared state table (absent=disengaged; present=engaged;
  malformed/unreadable=engaged fail-safe; indeterminate FS
  failure=engaged+degraded) implemented identically by the JS contract module
  (`.opencode/scripts/pause-new-work.js`), the OpenCode plugin
  (`.opencode/plugins/pause-new-work.js`), and the Python bgshell port. A
  directory at the sentinel path reads as engaged (degraded) and is never
  removed by `disengage`: `engage` and `disengage` both refuse it, so clear it
  by hand. **There is NO auto-engagement:** a watchdog/auto-detection layer
  and closed (same checkpoint, entry
  `defer-016-pause-new-work-watchdog-auto-engagement`), and engage/disengage
  are operator-driven only. The slash command
  `/pause-new-work {engage|status|disengage}` is the OpenCode-side UX (it
  shells to the CLI verb). The sentinel lives under the drift-exempt
  `.opencode/state/` subtree, so creating/removing it never trips
  managed-drift.
  **Visibility (informational only):** when the sentinel is present,
  `vh-agent-harness doctor` prints one `note: pause-new-work …` line just
  before its summary — the state, `engaged_at`, the age and the reason, read
  through the same resolution `pause-new-work status` uses for that install —
  and `vh-agent-harness uninstall` ends with a `note:` saying the pause is
  retained (with or without `--force`), where the sentinel lives, and how to
  clear it. Both are advisory: the pause state is never a doctor check, is
  never counted, never changes a verdict or an exit code, and is absent from
  `doctor --json`. Nothing is printed when the sentinel is absent. Two edge
  cases: when the install itself cannot be located (a malformed
  `run-shape.yml`), doctor alone speaks, saying the state could not be
  determined; and uninstall, like `pause-new-work status`, cannot locate an
  install that lacks the run-shape marker, so a legacy (manifest-only)
  install gets no note. A missing or unusable `engaged_at` shows as unknown
  time, never as an error. Text
  taken from the sentinel (the reason) is untrusted: it is printed with
  control characters and escape sequences removed, on one line, capped at 200
  runes (a cut text ends with `...`).

### Refresh & migration

- **Refresh after a new binary or config change:** `vh-agent-harness update`
  (preview with `--dry-run`). Armed-file conflicts are recorded — list them with
  `vh-agent-harness proposals`.
- **Run the update across many repositories — `vh-agent-harness fleet`:**
  `fleet list` / `fleet preview` / `fleet apply` run the EXISTING in-process
  update (the same apply as `update --target <repo>`), sequentially and in
  allowlist order, over the repositories named in an operator-written
  allowlist. It is a thin runner, not a new resolver, a preference writer, or
  a daemon: every `update` safeguard still applies per repository.
  - **Allowlist:** `$XDG_CONFIG_HOME/vh-agent-harness/fleet.json` when that
    variable is set to an absolute path, else
    `~/.config/vh-agent-harness/fleet.json`. The harness NEVER creates or
    writes it (when it is absent, `fleet` prints the masked expected path and a
    template, and exits 1). Strict JSON — `version` (required, `1`) and
    `repos` (required array, may be empty) of `{ "path", "enabled"?, "note"? }`
    entries; unknown keys, a `null` document or entry, and duplicate resolved
    paths are refused before any repository is touched. `path` is absolute,
    `~/...`, or relative to the allowlist's DIRECTORY; `$VAR`, globs, and
    backticks are never expanded and `~user` is refused. The file is an
    operator input, not a managed path: it is inspected before it is opened (a
    directory, named pipe, or socket there is refused), and a symbolic link is
    followed only when its target is a regular file (a dotfiles manager may
    link it).
  - **Fence:** no repository outside the allowlist is ever written, and
    nothing persistent is written to target repositories or operator
    configuration by `fleet list` or `fleet preview` (the update dry-run
    stages under the system temp directory and removes it). The fence is
    about writes: the allowlist and the user-level roster are READ, as every
    `update` reads them. The fleet has NO write of its own: its report is
    stdout — the per-repository lines and the summary line — and an
    operator who wants to keep it redirects it to a file, for example
    `vh-agent-harness fleet apply > fleet-$(date +%F).log`. `fleet apply`
    writes exactly what a plain `vh-agent-harness update` writes per
    repository (the managed overwrites, armed merges, and seed-once files of
    the seam apply, including the seed-once `.local/config/agent-model/*`
    selectors and the regenerated
    `.opencode/repo-configs/allowed-commands.js`); the fleet has no
    equivalent of `--prune-orphans`, `--allow-stale-corpus`,
    `--allow-broken-cohort`, or `-f`/`--force` — nothing is pruned, no
    refusal is overridden, and no uninitialized target is adopted. Nothing
    writes `.opencode/repo-configs/review-roster.json` (the repo-level roster
    declaration), the legacy `.opencode/repo-configs/review-tiers.json`, the
    user-level roster, or the allowlist. `--only <path>`
    (repeatable) selects a subset by raw allowlist path or resolved absolute
    path; an EMPTY value, wherever it appears, is a usage error raised before
    the allowlist is read, and an unmatched value is a usage error raised
    after the allowlist loads and before any repository is processed. A
    missing or
    non-directory target, or a directory without a harness profile, is a
    per-repo failure — the fleet never adopts or scaffolds. `enabled: false`
    skips the entry without touching disk. Every repository is named on
    `REPO` and header lines and in the duplicate-path error by its RAW
    allowlist spelling (never a resolved absolute path). Masking is scoped to
    the fleet's own output: it masks the resolved repository root, while a
    warning the update path writes directly to stderr (the
    selector-reference warning above, for example) is not masked.
  - **`fleet list`** validates the allowlist and inspects each repository
    read-only (no render, no writes):
    `state=<enabled|excluded> compat=<ok|missing|not-dir|uninitialized|invalid-profile|stale-source-checkout|non-regular-lineage> roster_cap=<yes|no|-> roster_mode=<inherit|repo-only|disabled|unset|-> version=<template.ref|none|unreadable|->`.
    `version` is the template ref recorded in the lineage file; it is `-`
    while the repository is still incompatible (the lineage record is read
    only for a compatible repository), `none` when there is no lineage file,
    and `unreadable` when the lineage file cannot be read or carries no ref.
    Exit non-zero when any enabled repository is not `ok`.
  - **`fleet preview`** runs the compatibility check plus the update dry-run
    per repository. Nothing persistent is written to target repositories or
    operator configuration: the update dry-run stages under the system temp
    directory and removes it.
    `status=<would-change|unchanged|skipped|refused|failed> restart=<likely|no|->`.
    The change status and the restart hint cover two things and nothing
    else: the writes the seam's dry-run reports, and the agent-model
    selectors `fleet apply` would seed — a missing
    `.local/config/agent-model/*` file referenced by the `opencode.jsonc`
    this update would leave behind (the one the plan writes, else the one on
    disk, read only when it is a regular file) and admitted by the update's
    own reference rule (under `.local/config/agent-model/`, no absolute
    path, no `..` segment, its parent inside the repository). A reference
    the update refuses is left out and never read, and nothing is written.
    `fleet preview` does NOT predict what the update writes after the seam
    apply by its own rule — the composed `AGENTS.md`, the context documents
    under `.vh-agent-harness/docs/`, a missing run-shape file — because
    their bytes are derived only by the live run. `fleet apply` computes
    `restart` from real byte changes, so a repository whose only change is
    a recomposition of `AGENTS.md` or a context document can preview
    `restart=no` and apply `restart=required` (when `opencode.jsonc`
    references that path through `{file:}`), and — where the seam's plan
    has no write of its own — preview `unchanged` where the apply reports
    `updated`.
    A stale source checkout only warns here (the preview shows the BINARY's
    corpus). A repository whose LIVE update would be refused by the
    cohort-link preflight is reported as `refused` here too, with its remedy
    (the fleet has no `--allow-broken-cohort`; run `update --target <repo>`
    there to read the full diagnostic and decide). `would-change` counts an
    armed merge of `vh-harness-profile.yml` even when the merged bytes would
    equal the live file (a profile is rarely byte-identical to the platform
    default), so a steady-state repository can preview as `would-change` yet
    apply as `unchanged` — only apply decides by bytes. Exit non-zero on any
    `refused` or `failed`.
  - **`fleet apply`** previews each repository first, then applies it (no
    confirmation prompt, no `--yes`; the explicit allowlist, the required
    valid profile, the per-repo preview, and the existing `update` refusals
    are the safeguards):
    `status=<updated|unchanged|skipped|refused|failed|incomplete> restart=<required|no|->`.
    `updated` means at least one TRACKED path's bytes changed during this
    run; `unchanged` means none did. Tracked paths are: every path the update
    reports written (managed overwrites, seeded files, armed merges), the
    paths the update writes after its seam apply (the always-on context
    documents under `.vh-agent-harness/docs/`, the composed `AGENTS.md`, the
    seeded run-shape file, the seeded `.local/config/agent-model/*`
    selectors), and the paths snapshotted before the apply (`opencode.jsonc`,
    the roster artifact, every `{file:}`-referenced path). The composed
    `AGENTS.md` is tracked whenever it would be written — whenever
    `.vh-agent-harness/AGENTS.mission.md` resolves to a regular file, a
    symbolic link to one included: the composer's own condition and the
    destination preflight's, so a recomposition is always counted. A tracked
    path absent before the apply counts as changed. Per-run records (lineage,
    the rendered-outputs manifest, the origin store, the proposals ledger)
    are not tracked: their bytes change on every apply by design. So a clean
    rerun reports `unchanged`, and a documentation-only change reports
    `updated` with `restart=no`. A stale source checkout is `refused` here
    (run `make update` there). `restart=required` means THIS run changed an
    OpenCode input — `opencode.jsonc`, a `{file:}`-referenced path, the
    roster artifact, or a skill the update wrote — and is reported even when
    the repository then ends `failed` or `incomplete` after live writes
    landed; `restart=no` means it did not. After the loop, such repositories
    are listed under a restart notice — the harness cannot restart running
    OpenCode sessions. Exit non-zero on any `refused`, `failed`, or
    `incomplete`.
  - **Refusals are preserved per repository:** the destination preflight, the
    cohort-link refusal, a non-regular profile entry, a non-regular project
    input (`.vh-agent-harness/AGENTS.mission.md`, `docs-overrides.yml`, or
    `project.config.json`), a roster render error,
    and the raise-only ownership rule (a downgrade, an unknown path, a class
    that is not hand-overridable, or an invalid class) surface as `refused`
    with the update path's own message (which carries its remedy); anything
    else is `failed`. A refused repository is left byte-identical; so is one
    that fails before its first write. A repository that fails AFTER its live
    writes landed is still accounted for — the writes that landed appear in
    its `outcomes=`, the update path's error is its `reason`, the restart it
    requires is reported, and the run
    continues (`--keep-going`, the default: non-zero exit at the end) or
     stops (`--fail-fast`; passing both is a usage error). Every verb ends
     with `fleet <verb> summary: total=… …`.
  - **Nothing is written outside the allowlist, through a link either:** the
     destination preflight covers the paths `update` writes after its managed
     files — the always-on context documents under
     `.vh-agent-harness/docs/` (and that directory), the composed `AGENTS.md`
     at the repository root (when the mission source is there), the proposal
     ledger and the rendered-outputs manifest — beside every path of the
     plan. A symbolic link or any other non-regular entry at one of them,
     wherever it points (into another repository, which may be outside the
     allowlist, or anywhere else), refuses that repository as `refused` under
     `preview` and `apply` alike before anything is written, naming the path,
     the kind, what would have been written there and the remedy; the
     repository is left byte-identical and the link's target is never
     touched. Every live apply-time file write routes through
     `internal/safewrite`: the context documents, the composed `AGENTS.md`,
     managed and armed overwrites, lineage, and the proposals ledger refuse a
     link or non-regular entry swapped in at the final component after
     inspection (never writing through it), while the project, run-shape, and
     agent-model seeds use exclusive no-follow creation
     (`O_CREAT|O_EXCL|O_NOFOLLOW|O_NONBLOCK`) so any existing entry is
     preserved as a normal skip rather than refused or followed.
  - **`{file:}` references that would leave the repository are named, not
    run:** a `{file:}` reference in a preserved `opencode.jsonc` that names
    an absolute path, a `..` segment, or a parent that is a symbolic link
    to a location outside the repository (see "Empty … selector files are
    seeded" under the reviewer roster) is never read by the fleet, never
    seeded, and named on a `rejected:` line under its `REPO` line by
    `preview` and `apply` alike. The fleet judges a reference by where it
    resolves, whatever directory it names: a repository-relative reference
    outside `.local/config/agent-model/` is NOT rejected — `update` simply
    does not seed it, because it is not a selector. This is not a refusal
    of the repository: its update proceeds.
  - **Project inputs are inspected before they are opened:** the update
    path's three project-owned inputs — `.vh-agent-harness/AGENTS.mission.md`
    (read after the live writes, to compose `AGENTS.md`),
    `.vh-agent-harness/docs-overrides.yml` (read by `docs` and after the live
    writes), and `.vh-agent-harness/project.config.json` (read before the
    apply) — are inspected first by `update` (live and `--dry-run`), `fleet
    preview`, and `fleet apply`: an entry there that is not a regular file (a
    directory, a named pipe, a socket, a device) refuses the whole run before
    anything is written, naming the path, the kind, and the remedy, and the
    fleet reports that repository as `refused`. A symbolic link is followed
    only when its target is a regular file (a dotfiles manager may link it);
    a link to anything else is refused the same way. `docs` and `guide` read
    through the same reader, so they never open such an entry either.
  - **`--verbose`** (preview/apply; off by default) prints the update path's
    captured report indented under the repository's `REPO` line, labelled by
    phase: `update-report [preview]:` is the dry-run plan (preserved and
    diverged paths with their reasons, orphan-skill guidance);
    `update-report [apply]:` is the live report (outcomes, the
    compiled-roster preview, the lineage line). The resolved repository root
    never appears in it; it is shown as the raw allowlist spelling.
  - One header line (`fleet: === <path> [preview|apply] ===`) is printed before
    each repository's update work, so the warnings the update path writes to
    stderr stay attributable in a multi-repo run.
  - **Known limits of the fleet loop** (follow-ups, NOT guarantees): two
     reads on the loop are still plain reads, not inspect-first — the corpus
     freshness comparison (`compareCorpus` in
     `internal/cli/corpus_freshness.go`), which reads each file of the
     target's `templates/core/` and runs only for a target that is itself a
     source checkout (one carrying both `corpus.go` and `templates/core/`);
     and the rendered-outputs manifest read (`renderstate.Read` in
     `internal/renderstate/manifest.go`), which the seam apply — dry-run and
     live alike — reads for its orphan report before it writes (the
     destination preflight refuses a non-regular entry at the manifest path
     before that read, so what remains is the window between the two); and
     the restart hint of `fleet preview` is narrower than the apply's: it
     covers the writes the seam's dry-run reports and the agent-model
     selectors the update would seed, and NOT the composed `AGENTS.md` or
     the context documents the update writes after the seam apply, so a
     repository whose only change is one of them can show `restart=no` in
     the preview and `restart=required` in the apply that follows — only
     apply decides by bytes.
- **Cohort-link preflight (refusal + `--allow-broken-cohort`):** before any
  write, `install` and `update` scan the EFFECTIVE `.opencode/` JS tree the
  apply would leave behind (advancing files at staged bytes, preserved/diverged
  files at their ACTUAL retained live bytes, adopter files swept in) with the
  static link checker. A PROVEN broken import/export edge touching a
  platform-managed file (either endpoint) REFUSES with zero writes and a full
  diagnostic (broken edges + symbols, SHA-256 of the assessed bytes,
  preservation confirmation, recovery via `vh-agent-harness docs
  preserved-managed-reconciliation`, the doctor-not-suppressed caveat, and the
  scope rider *link integrity only; behavior of preserved files is not
  verified*). `--allow-broken-cohort` (on `update`, `install`, and
  `accept-platform`) prints all diagnostics as WARN and proceeds — one-shot,
  never persisted anywhere under `.vh-agent-harness/` (lineage, profile,
  origin store, state), and never suppresses doctor (see the sequential
  procedure below). `accept-platform <path>` runs the
  same gate on the prospective tree (current bytes with only that path
  substituted); a plain acceptance proceeds only when that single substitution
  heals every platform-bound broken link, otherwise it needs the flag —
  sequential single-path repair is the intended path. `update --dry-run` (and
  install/accept-platform `--dry-run`, for the cohort refusal specifically)
  previews a refusal as `WOULD REFUSE` and still exits 0. Unparseable/unknown
  findings are WARN-side only and never refuse.
- **Sequential recovery from a cohort refusal (the sanctioned procedure):**
  (1) safeguard first — back up any preserved file you care about and inspect
  with `vh-agent-harness diff` / `--dry-run` (adopting platform bytes
  DISCARDS local edits); (2) repair one path at a time —
  `vh-agent-harness accept-platform <path> --allow-broken-cohort` when a
  single plain acceptance cannot yet heal every platform-bound broken link
  (each acceptance is gated on the tree IT alone would produce, so the flag is
  expected on all-but-the-last acceptance of a multi-file migration); (3) run
  `vh-agent-harness doctor` afterward — the bypass flag NEVER suppresses
  doctor check #28, which keeps reporting the same findings until the links
  are actually healed (and blocks release G0c while any platform-bound broken
  edge remains). Dry-run previews at every step make no writes and say so.
- **In a dev/dogfood repo that edits `templates/core/` (this one), prefer
  `make update` over a bare `vh-agent-harness update`.** `update` renders only
  from the corpus embedded in the running binary, never from the working tree; the
  `Makefile` target rebuilds first so it picks up current source. A bare
  `vh-agent-harness update` uses the PATH binary's embedded corpus, which may be
  older than your in-tree source and will silently overwrite in-progress
  `.opencode/` edits with older bytes. `doctor` does not detect this revert (it
  re-renders from the same stale embedded corpus and byte-compares). Consumers
  whose binary embeds the same corpus they run with are unaffected.
- **This dev-repo footgun is now ENFORCED, not just documented.** A target that
  positively looks like a source checkout — it carries BOTH `corpus.go` AND
  `templates/core/` at its root — is guarded. When the binary's embedded corpus
  DIFFERS from the checkout's `templates/core/`:
  - a LIVE `vh-agent-harness update` REFUSES (non-zero exit, before any write);
    recovery is `make update` (the `Makefile` target rebuilds first), and
    `--allow-stale-corpus` is the explicit override (it is NOT `--force`, which
    already means bypassing the uninitialized-target confirmation);
  - `vh-agent-harness update --dry-run` still previews, but warns that the
    output reflects the BINARY's embedded corpus, not what a rebuilt binary would
    render;
  - `vh-agent-harness doctor` surfaces a non-failing `dev-stale-embed` WARN and
    qualifies its `managed-drift` line to say "in sync with the embedded corpus
    in this binary" (never a bare "in sync"). The WARN alone never makes doctor
    UNHEALTHY.

  A target missing either marker (every consumer) is completely unaffected — the
  guard never fires there. The guard never asserts which side is "ahead": a byte
  comparison proves difference, not chronology, and the recovery is `make update`
  either way.
- **Inspect migration notes for a release:** `vh-agent-harness help migrate`
  (the **bounded forward path** — every bundled note whose target falls in the
  half-open interval `(adopted, binary]`, oldest first, where `adopted` is the
  locally installed version detected from lineage and `binary` is the running
  binary; releases in the interval with no consumer-visible note are skipped
  silently) or `vh-agent-harness help migrate vX.Y.Z` (a specific release's
  note). When no adopted version is detected, or either endpoint is not a clean
  released version (e.g. a `-dev`/`+meta` build), it honestly reports that a
  range cannot be inferred rather than guessing. It is **documentation only** —
  it never modifies files.

### Docs & prompts

- **Print a generic agent-workflow doc:** `vh-agent-harness docs [key]`. With no
  argument, lists every available doc key; with a KEY, prints that doc to stdout.
  These docs describe harness machinery identical for every adopter (the session,
  memory, prompt, and skill model) and ship inside the binary rather than into
  your repo — current keys include `opencode-memory-model`,
  `opencode-session-workflow`, `opencode-prompt-guide`, `opencode-skills`,
  `temporary-files`, and `preserved-managed-reconciliation` (the stale-preserve
  reconciliation runbook; run `vh-agent-harness docs` to see the live set). It is
  **read-only**: it only writes to stdout and never modifies files. This repo
  dogfoods live source by mapping keys to repo-relative files in
  `.vh-agent-harness/docs-overrides.yml`; adopters with no overrides file always
  get the embedded copy.
- **Print a named system prompt:** `vh-agent-harness sys-prompt [name]`. With no
  argument, lists every available prompt key; with a NAME, prints that prompt's
  raw bytes to stdout. Prompts ship inside the binary (embedded defaults); an
  overlay pack or operator can override one by rendering
  `.opencode/sys-prompts/<name>.md` (the live tree takes precedence over the
  embed). It is **read-only**: it only writes to stdout and never modifies files.

### Diagnostics & verification

- **Commit-gate closeout status vocabulary.** Each commit-gate closeout records
  its outcome to a durable, append-only JSON-lines ledger at
  `.git/commit-gate/closeouts.log` (gitignored runtime state; never committed)
  that survives the transient per-session metadata cleanup. The ledger is the
  substrate for the `head-progress` doctor check (the HEAD-staleness WARN).
  Recorded `status` values (every record also carries the **`head_at_acquire`**
  field — the acquire-time HEAD the committer pinned as the review diff base;
  S1: the reviewer diffs against this anchor, not bare HEAD, so a concurrent
  committer moving HEAD can't slip an unrequested file into the reviewed scope):
  - `committed` — the closeout landed and advanced HEAD (the normal success).
  - `no_head_progress` — the closeout landed but HEAD did **not** advance past
    the reference it was built on (the pre/post-HEAD-equal canary from the
    vh-solara field report). Structurally unreachable via a normal
    acquire→commit (a `commit-tree` always produces a new object, and the
    `no_changes` guard blocks no-op trees); it emits on the genuine post==pre
    edge / fault condition. Distinct from the terminal failures below, which
    did **not** land at all.
  - `could_not_land` — terminal: the closeout could not land due to a content
    tangle (the same-file conflict the CAS 3-way merge cannot reconcile; reason
    `merge_failed`/`write_tree_failed`). `post_commit_head` is `current_head`
    (the branch did not move on this session's behalf).
  - `rebased_refused` — terminal (S2, fail-closed): the CAS 3-way merge
    reconciled the reviewed tree against a concurrent winner's HEAD, but the
    merged tree **differs** from the tree the reviewer approved (reason
    `reviewed_tree_diverged`). The gate REFUSES to land a tree the reviewer
    never saw and requires re-acquire + re-review; `post_commit_head` is
    `current_head` (the branch moved on the winner's behalf, not this
    session's). A terminal sibling of `could_not_land`.
  Concurrent-HEAD movement the CAS retry loop can still reconcile never reaches
  the ledger as a failure — it retries until the merge reproduces the reviewed
  tree (`committed`) or exhausts into a transient `error`/`cas_retry_exhausted`
  stdout status (not a ledger entry). The pre-S1 `cas_conflict` status is no
  longer emitted; its content-tangle path is now `could_not_land`.
  The durable ledger is the cheap near-term surfacing mitigation for the ~6h
  commit-freeze symptom (Pattern 4 same-file tangle); it does not address the
  root cause (worktree/lease isolation — long-term).

- **Verify:** `vh-agent-harness doctor` (lineage, armed-schema, managed-drift,
  overlay-perm, environment, config-refs, gitignore, auto-classifier,
  auto-gate-ignore, skills, subagent-depth, defer-liveness,
  staged-errata-content, behavioral-closure, dev-stale-embed, f1-envelope,
  f1-f2-consistency, f2-pairs, head-progress, complexity-advisory,
  recurrence-state, exec-sandbox-floor, shipped-pilots, closeout-reach,
  rewrite-parity, dead-grants, cohort-links, output-cap-pack). When the
  pause-on-new-work
  sentinel is present, one informational `note: pause-new-work …` line
  precedes the summary (see *Pause on new work*): it is not a check, is not
  counted, and changes no verdict or exit code. When the install itself
  cannot be located, the line instead says the state could not be determined.
  The `dead-grants` check is the inter-layer
  permission-grant liveness lint: it parses the live `opencode.jsonc` and
  cross-checks every per-agent `permission.bash` grant against the
  shell-guard engine's reachable forms (the shared `internal/permconfig`
  model: the command groups compiled exactly as `ALLOWED_PATTERNS` plus the
  evaluate() branch structure). Grants denied only by project-owned
  forbidden-pattern rules are out of scope and not counted here. A grant is
  DEAD when the engine hard-denies
  every command the pattern matches BEFORE OpenCode consults the per-agent
  table — the plugin throws on deny, so the table entry can never take effect.
  Engine-over-table precedence is intentional and unchanged; the check only
  surfaces dead-lettered grants. Severity is action-keyed: a dead `allow` OR
  `ask` grant FAILs doctor (an allow promises a capability that does not
  exist; an ask promises an interaction that can never fire) — a FAILing
  doctor is nonzero and blocks release G0c, including for adopters whose
  already-ineffective grants become visible on upgrade; dead `deny` grants
  are non-failing INFO (redundant — the engine already denies); a clean table
  is a quiet PASS. `vh-agent-harness update` (and `install`) WARN on the same
  findings — naming the agent, the pattern, the configured action, and the
  source line — without blocking: emission never fails on dead grants, so
  update stays available as the repair path. Repair means one of: remove the
  grant, downgrade the grant, or route the command through
  `vh-agent-harness exec ...` where the verb family is supported. There is
  deliberately no allow-side project seam: `ALLOWED_PATTERNS` is closed over
  the generated tables, so an "add a pattern to the engine allowlist via
  overlay" remedy does not exist (only `forbidden-patterns.project.js` is
  project-extensible, and it is deny-side). Reachable-by-design classes the
  check never flags: git verbs outside `git_readonly` (the engine routes them
  to ask, so the table can rescue), ordinary `vh-agent-harness <verb>`
  self-forms (the harness auto-allow branch), and the static
  `bash -n`/`cmp`/`accept-platform`/`diff` gate-inspection forms. The
  `cohort-links` check (#28) scans the LIVE installed `.opencode/` JS tree
  (scripts, plugins, overlays, adopter files — the bytes the runtime loads,
  never staging bytes) with eslink and FAILs doctor when a PROVEN broken
  import edge touches the active platform set — either endpoint (importer or
  provider) is a path the current render would produce, which includes
  preserved/diverged platform files (a skewed preserved `state-lib.js` that
  no longer exports a symbol a platform importer requires is exactly the FAIL
  case). Proven broken edges with BOTH endpoints adopter-internal, and all
  unknown findings (dynamic imports, unparseable/unsupported syntax), are
  WARN-side only — unknown never FAILs (U6). An uninitialized directory (no
  `.opencode/` tree) SKIPs. The membership oracle is the staged render (the
  same shared pipeline the pre-write refusal gate uses), so doctor and the
  update-time refusal agree on the boundary; a FAIL blocks release G0c
  (`scripts/release-tag.sh` doctor-HEALTHY gate) and fails adopter CI running
  doctor — deliberate, ratified enforcement. `--allow-broken-cohort` never
  suppresses it. Scope is stated on every FAIL/WARN line: link integrity
  only; behavior of preserved files is not verified. Dogfood note: this
  repo's own installed tree WARNs permanently — the observed volume driver
  is the vendored `.opencode/node_modules/` tree (frozen-grammar unknowns
  across `effect/`, `@ai-sdk/`, `yaml/`, and friends account for the bulk of
  the unknown findings, plus the handful of proven adopter-internal broken
  edges — all inside `node_modules/yaml`, where `dist/cli.mjs` requires
  symbols sibling builds do not export), on top of the known update-op
  `++/--` debt (the `compaction-primitives.js` unknown left this list on
  2026-12-21, when the plugin's invalid JavaScript was repaired). Under the 2026-11-13
  vendor-noise reporting amendment (`researches/decisions/2026-11-13-eslink-
  o4-vendor-unknown-reporting-amendment.md`, posture "a+b+c") those vendor
  unknown findings are no longer itemized: they collapse to ONE aggregate
  line (`+ N unknown finding(s) under vendor directories (node_modules/) not
  itemized` — count stated, never pretended zero, carrying the literal rider)
  while the non-vendor unknowns stay itemized and PROVEN broken edges stay
  itemized regardless of location (facts, not noise) — reporting only, never
   suppression, no expected count hardcoded. The
   `output-cap-pack` check (#29) is DETECT-AND-SUGGEST for the overlay pack
   that carries the model-specific output-token cap (`zai-max-output-tokens`;
   see "Output-cap opt-out" below for the full contract). It reads the same
   OpenCode config files as `subagent-depth` (the project
   `opencode.json`/`opencode.jsonc`, the user config dir's
   `opencode/opencode.json{,c}`, and `~/.opencode.json`), read-only, and
    WARNs when a provider or model the pack's rule table would match is
    configured while the pack is not in effect — not selected in the profile,
    nothing at its plugin path — so those models keep the runtime's
    default output allowance. The WARN names the pack and the remedy (add
    `overlays: [zai-max-output-tokens]` to the profile, `vh-agent-harness
    update`, restart opencode) and the per-project opt-out file as the
    alternative; a regular opt-out file also silences the hint (a symbolic
    link there is not followed, and does not). Tiers: SKIP when the pack is
    selected, when nothing matches (that SKIP names no pack), when no config is
    readable, or when the project opted out; INFO when the pack is deselected
    but something sits at its plugin path — the line says whether it matches
    the shipped plugin or is an unverified entry, and never claims it is
    loaded, so re-adding the pack is not suggested; otherwise WARN. Detection
    limits (a provider without a `models` map is detected only by its own id;
    `{file:…}` references and per-agent `agent.<name>.model` bindings are not
    resolved) are stated under "Output-cap opt-out". It
    prints provider ids and model ids only — never anything from
   `provider.<id>.options` (API keys, base URLs, headers), never raw config
   text, and never a user-level config path (a match is attributed to
   `project config` or `user config`). It never FAILs — so it never makes
   doctor UNHEALTHY and never blocks release G0c — and it enables nothing:
   nothing selects the pack on the project's behalf. It is release-context
   class `control`. Nothing runs `doctor` automatically: the hint reaches
   whoever follows the `update` footer or the upgrade loop. The
   `head-progress` check reads the commit-gate's
  durable closeout ledger (`.git/commit-gate/closeouts.log`) and WARNs when the
  last N (default 3, env `COMMIT_GATE_STALE_HEAD_THRESHOLD`) successful closeouts
  all recorded the same `post_commit_head` — a flatline signalling commits may
  be recording as successful without advancing HEAD (Pattern 4 same-file tangle);
  it SKIPs cleanly when there is no ledger or fewer than N closeouts (consumers
  and fresh checkouts see nothing), and never changes doctor's exit code (WARN
  only — doctor INFORMs; the coordinator reads, never acts). The
  `closeout-reach` check cross-references the same closeout ledger against
  branch REACHABILITY in both directions: (dir-1, WARN) a committed entry whose
  `post_commit_head` is NOT reachable from any branch (orphaned — one possible
  cause is a rebase or another history rewrite that landed the same work
  under a NEW SHA, because the ledger keeps the SHA the gate recorded and
  content equivalence is not reachability; other causes are the operator
  `git reset` escape hatch and a garbage-collected commit. No harness command
  edits or removes a specific ledger entry (doctor is read-only; the gate
  appends entries and trims the oldest ones only at its size cap): confirm
  whether the work landed under another SHA and, if it did not, re-land it
  through the gated-commit route; never delete ledger entries to silence the
  WARN); (dir-2,
  INFO/advisory) a commit reachable on the current branch with NO ledger entry
  (work that landed unrecorded — e.g. a cherry-pick through the escape hatch;
  indistinguishable from a review bypass). Reachability — NOT object existence —
  is the property that means "landed" (`git show` passes for a reverted/orphaned
  commit); the check asserts it via `git rev-list --branches` (dir-1) and
  `git rev-list --max-count=500 HEAD` (dir-2). dir-1 is WARN (never FAIL); dir-2 is
  INFO (advisory; never FAIL/WARN); greenfield (no ledger / no committed entries)
  is SKIP — fail-open-safe, exactly like head-progress. The `auto-classifier` check lints the shape (field
  set + types + enums) of the auto-classifier-pilot overlay's config files when
  present — a present-but-invalid `auto-gate-config.json` / `auto-gate-llm.json`
  FAILs; absent configs are never failures (defaults apply). The `auto-gate-ignore`
  check FAILs when a never-commit auto-gate file (`auto-gate-llm.json`,
  `*.local.json`) is tracked by git (an ignore rule does NOT untrack) or present
  but not gitignored (would be staged on the next `git add`); FAILs with rotate
  guidance when a tracked `auto-gate-llm.json` carries a non-empty literal
  `apiKey` (a credential incident — the key value is never emitted, only the
  finding); WARNs when protection is missing (overlay in use, no rule yet) or
  only via a non-portable global `core.excludesFile`; and SKIPs when the overlay
  is unselected and no config files exist. The `skills` check validates every
  rendered skill's SKILL.md frontmatter (Go-native; no python). The
  `subagent-depth` check resolves the EFFECTIVE merged OpenCode `subagent_depth`
  across project + user/global configs (OpenCode precedence: project overrides
  global) and WARNs when it is unset or below the minimum this harness's
  multi-level delegation needs (`subagent_depth` defaults to 1, which breaks
  coordination→build→committer and the solution-brief chain); a user-level
  override is honored and never false-flagged missing. The `defer-liveness`
  check FAILs when an open coordinator defer/errata card contradicts a present
  released (or about-to-release) migration-note claim, and is fail-closed on
  malformed cards. The `staged-errata-content` check FAILs when an
  about-to-release (untagged) migration note exists AND any errata card with
  `status: staged` has correction content NOT present in that note — this turns
  the "staged erratum never actually injected" failure mode into a hard stop.
  The `behavioral-closure` check FAILs when a durable closeout artifact
  (`.local/coordinator/reports` or `docs/checkpoints`) carries a
  `behavioral-closure` declaration that is internally inconsistent —
  specifically a `verdict: proven` claimed WITHOUT a proven crux `result:` —
  and is fail-closed on unknown/malformed declarations (a JSON object or
  quoted keys are not read, so such a block has no `verdict:` field; the FAIL
  detail names the flat grammar, the unsupported shapes, and a valid example —
  one complete crux per fence, several cruxes as several independent fences;
   the grammar lives in `docs/coordination/CLOSEOUT_TEMPLATE.md`. The FAIL
   detail carries a valid example fence, so do not paste doctor FAIL output
   verbatim into a scanned artifact: the pasted example would read as a
  `proven` declaration nobody authored); an absent
  token PASSES
  (the pilot does not force adoption, so pre-pilot closeouts stay HEALTHY).
  When the author declares `interaction_touching: true`, the check additionally
  requires the six `interaction_*` receipt fields (`interaction_action`,
  `interaction_target`, `interaction_environment`, `interaction_verifier`,
  `interaction_outcome`, `interaction_tree`) plus an
  `interaction_evidence: outcome|mechanism` classification, and FAILs when any
  field is missing or when `interaction_evidence: mechanism` is paired with
  `result: proven` (a mechanism-asserting receipt cannot be proven — downgrade
  to `skipped`). Like the base check, this is presence-/consistency-only: it
  verifies the receipt is present and internally consistent, never that the
  user event actually reached the handler in the real runtime (that truth
  belongs to author + reviewer and the repo-specific live verification). The
  token declares consistency; it does NOT prove the cited crux path executed
  (proving that needs the repo-specific live verification). The `rewrite-parity`
  check scans the same closeout surfaces for fenced `rewrite-parity` contract
  blocks (versioned JSON governing explicitly-declared deletion/rewrite slices —
  `mode: deletion_replacement` or `mode: modification_only_rewrite`) and FAILs
  when one is structurally malformed or internally inconsistent (unknown
  version/mode/result enum, missing verifier per behavior, duplicate behavior
  IDs, prior-surface shape errors). It SKIPs cleanly when no artifact carries a
  block — the contract is OPT-IN, so a plain delete/refactor/rename with no
  block contributes no finding (zero burden on ordinary work). Like
  behavioral-closure, it is a STRUCTURAL consistency audit, NOT a truth prover;
  the commit-gate (`acquire --rewrite-parity-contract <file>` Stage-1 precheck)
  and the closeout transition (Stage-2 completion refusal unless every behavior
  is `proven` with a non-empty receipt) are the primary enforcement surfaces,
  and doctor is independent defense-in-depth. The `f1-envelope`
  check scans the same closeout surfaces for fenced `f1-synthesis-envelope`
  JSON projections and FAILs when a COMMITTED projection is structurally
  inconsistent — unknown closed-vocabulary enum, missing/duplicate family when
  applicable, a foreign summary on the wrong family entry, a dangling
  cross-reference, or a `semantic_digest` that no longer matches the canonical
  content; it SKIPs cleanly when no artifact carries a projection (nothing to
  audit — this is not "passing an applicable seam"; an applicable envelope with
  a missing entry is INCOMPLETE and FAILs). Like behavioral-closure, it is a
  STRUCTURAL consistency audit, NOT a truth prover: a passing projection is
  internally consistent, not thereby proven true.
  The `f1-f2-consistency` check scans the same closeout surfaces for
  `f1-synthesis-envelope` projections that carry F2-DERIVED view metadata
  (`f2_view`) and FAILs when the F1→F2 emit-boundary digest-binding contract is
  violated: a `semantic_digest` that no longer binds the canonical content (F2
  drifted it in place instead of requesting a new F1 emit), a missing binding
  reference (`synthesis_cycle_id` / `entry_ids` / digest), or a foreign field on
  the `f2_view` object (content smuggled past the closed derived-field allow-
  list: `storage_locator`, `write_timestamp`, `view_model_version`,
  `renderer_version`, `attachment_meta_ref`). It SKIPs cleanly when no
  projection carries an `f2_view` (nothing to audit — F2 rendering is a separate
  track and may not have attached view metadata yet). Like `f1-envelope`, it is
  a STRUCTURAL consistency audit, NOT a truth prover.
  The `complexity-advisory` check loads the platform_armed
  `complexity-policy.yml` and runs the repo-snapshot projection (file LOC over
  tracked source, excluding rendered `.opencode/**`, test files, and
  dependency/cache/tmp paths). It WARNs when any file exceeds the configured
  threshold (default 500) and surfaces the top N candidates (default 10). It
  NEVER returns FAIL — complexity signals INFORM; they do not gate. The check
  SKIPs when the policy is absent or disabled, PASSES when no file is
  nominated, and WARNs when candidates exist. A malformed policy WARNs too
  (the armed-schema owns the FAIL). The project-owned
  `.opencode/repo-configs/complexity-dispositions.yml` (seeded blank once,
  never overwritten by `update`) is validated structurally by `armed-schema`
  when present; this check does not read it, so an entry never changes the
  candidate count or silences the WARN. Both variants and the
  root-versus-nested unknown-key behaviour are documented with validated
  examples in `docs/coordination/README.md` → "Complexity dispositions". This
  is the staged advisory hybrid: complexity is advisory
  evidence, never transition authority.
  `vh-agent-harness diff` shows drift vs. the corpus. A managed path that
  holds an entry which is not a regular file (a symbolic link, a directory, a
  named pipe, a socket or a device) is listed by path and kind as
  `non-regular-entry` and is never opened by the drift readers — `diff`,
  `doctor`'s `managed-drift` and `accept-platform --all --stale-only`'s
  enumeration, which the same drift computation feeds — because each inspects
  a managed entry before it reads it; so to them a named pipe at a managed
  path is reported, never blocked on — it is neither read nor compared, so it
  is never counted as drifted or missing, and the summary carries its count
  only when there is one.
- **Machine-readable doctor:** `vh-agent-harness doctor --json` replaces the
  human report with a pure JSON envelope on stdout (schema: `schema_version`,
  `checks[]` with `name`/`tier`/`class`/`detail`, `unclassified[]`,
  `coverage_complete`, `problems`, `warnings`, `healthy`). Every check entry
  carries its release-context `class` (`target`/`control`/`both` — the
  historical-M routing classes; a check doctor can emit but the routing map
  does not list sets `coverage_complete:false` and lands a synthetic FAIL
  entry so it can never silently escape routing). The EXIT CONTRACT is
  unchanged from the human report: entries with a FAIL tier still produce a
  NON-ZERO exit with the complete envelope on stdout — consumers must parse
  the envelope, not branch on the exit code, when they intend to apply their
  own verdict policy (the release-tag wrapper's G0c target run is exactly
  such a consumer). The envelope is a per-check report: the pause advisory
  line (the informational `note:` the human report prints when the
  pause-on-new-work sentinel is present) is human-report only, so the
  envelope is byte-identical whether that sentinel is present or not.
- **Inspect / validate skills:** `vh-agent-harness skill list` prints every skill
  (core, overlay-pack, and rendered) with its source, whether it is rendered to
  `.opencode/skills/`, and whether its SKILL.md frontmatter is valid.
  `vh-agent-harness skill validate [dir...]` validates one or more skill
  directories' frontmatter (with no args, validates every rendered skill). Both
  read the trees directly, so their view is always fresh.
  **Restart opencode after `update` writes skills, agent prompts, commands or
  plugins:** opencode loads these per process. The discovered skill list is a
  module-closure Map cleared only on process death, plugin bytes are cached per
  process, and a running session keeps serving the agent prompts it loaded at
  startup — so it will NOT see newly added/changed files under
  `.opencode/skills/`, `.opencode/agents/`, `.opencode/plugins/` (all three
  observed or documented) or `.opencode/commands/` (assumed, not verified)
  until you restart it, while `AGENTS.md` itself is delivered fresh to every
  new session. `update` prints a one-line hint naming the trees it wrote; a
  byte-identical reconcile and `--dry-run` stay quiet. Limits, on purpose: the
  hint covers only those four trees — `opencode.jsonc`, `{file:}`-referenced
  selectors and the compiled roster are restart-relevant but are counted only
  by the fleet's structured accounting; `--prune-orphans` deletions do not
  trigger it; and it prints only when `update` reaches its normal report. The
  fleet's `restart=` accounting is unchanged: it counts `opencode.jsonc`,
  `{file:}`-referenced paths (which includes the agent prompts), the roster
  artifact and skills — so a fleet run whose only change is a command or a
  plugin still reports `restart=no` (its `--verbose` output forwards this
  hint).
- **Package a bug bundle:** `vh-agent-harness diagnostics-export [--dry-run]
  [--output <path>]` bundles selected harness state (`.opencode/state/`,
  `.local/coordinator/`, `.local/config/`, `docs/checkpoints/`) into a
  field-aware-redacted `tar.gz` under repo-scoped `tmp/`. It is **never
  auto-uploaded** — the operator decides if/when to share. Run `--dry-run`
  first to review the manifest and redaction counts. See the `diagnostics-export`
  skill for the operator review checklist.
- **Recurrence dedup bridge:** `vh-agent-harness recurrence dedup` is a stateless
  stdin/stdout JSON bridge between the JS task-card producer
  (`saveCoordinationTask` in `.opencode/scripts/state-lib.js`) and the pure Go
  recurrence derivation (`internal/memory/recurrence`). The producer scans
  existing cards, sends `{incoming:{task_id,recurrence:{...}}, existing:[...]}` on
  stdin, and receives `{action:"merge"|"new_card", effective_id, canonical_task_id,
  merged:{...}}` on stdout. On `merge` the producer updates the canonical card
  (count bumped, observation appended, ack held → unacknowledged) instead of
  spawning a new card; on `new_card` it writes fresh. This INFORMs only — the
  producer APPLIES the convenience; doctor check #12 (`defer-liveness`) is the
  transition authority that FAILS-CLOSED at release time when a recurrence is
  unacknowledged (see "Single release-authority model" below). Not normally run
  by humans.
- **Task-card validator:** `vh-agent-harness task-card validate [<file>]`
  validates a task-card JSON document against the task-card schema
  (`docs/coordination/schemas/task-card.schema.json`) plus the cross-field
  acknowledgement-pair invariant (`recurrence_count >= last_acknowledged_count`)
  that JSON Schema draft-07 cannot express. With a file path it reads that file;
  with no argument it reads stdin. It prints `task-card: valid` on stdout and
  exits 0 on success, or a defect list on stdout and exits 1 on rejection
  (read/parse errors go to stderr). The validator ships a bounded, dependency-
  free draft-07 subset engine (pure logic in `internal/taskcard` — no Python, no
  pip; the Go port of the retired `.opencode/scripts/verify-task-card-schema.py`
  under defer-018). The contract is also gated by a Go test that ports the
  validator's fixtures, so it runs in `go test ./...`. This INFORMs only — it is
  a diagnostic, not a transition authority.

## Private redlines (`redlines guidance`, `redlines scan`)

`vh-agent-harness redlines guidance` is the **agent's local context-loading
channel** for machine-private sensitivity knowledge. Run it at session start —
the same way you read `docs/planning/backlog.md` — to learn which terms and
relations you must avoid generating for this repository.

The knowledge lives in a never-committed user-level registry at
`$XDG_CONFIG_HOME/vh-agent-harness/redlines/registry.yml` (or
`$HOME/.config/vh-agent-harness/redlines/registry.yml` when XDG is unset). It
holds two subject kinds: **scrub-projects** (labels/aliases to scrub before
derived work lands in git) and **forbidden-relations** (two term-sets whose
co-occurrence in committed artifacts leaks a private relation; with an **ambient**
case where a repo's identity implies one side, so the other side's terms are
banned outright within that repo). A repo may optionally carry an additive
registry at `.vh-agent-harness/redlines.local.yml` (gitignored) that introduces
additional subjects — see the repo-local section below.

**Inert by default.** When no registry exists, or no subject binds the current
repo, the command exits 0 and prints a single short line (`redlines: no registry
configured` or `redlines: no redlines bind this repository`). No terms, no error,
no files written. A present-but-invalid/unreadable registry fails closed with an
opaque error (it names paths and `subj-*` ids only, never terms).

**Leak-surface distinction (load-bearing).** `guidance` is the ONE redlines
surface that emits the real registry terms — the full labels / side-A / side-B
term sets, the ambient flag, the policy, the unit, and the private `why` line.
This is intentional: an agent that does not know the forbidden relation will
eventually write one side next to the other by accident; prevention requires
disclosure at the generation boundary. Local agent context is not egress, and the
commit gate is the mechanical backstop that catches any accidental echo into a
commit. Every other redlines surface (`scan`, `doctor`) stays
**opaque `subj-*` only** — safe to paste into issues and PRs. Do not add opaque
restrictions to `guidance`; do not add real-term emission to anything else.

**stdout only, no file writes.** `guidance` prints to stdout and NEVER writes
terms to any file (generated guidance files were rejected by the design brief —
they create a committed-artifact leak vector and hit the drift scanner). There is
no materialization step.

**Honesty contract.** The command prints the v1 detection-honesty statement at
the bottom of its output. Detection is lexical and best-effort: it catches
configured terms and aliases within the defined scan unit, including ambient-side
degeneration. It does NOT detect paraphrases, translations, undeclared aliases,
semantic equivalence, or relations that require cross-unit inference. Avoiding
the listed terms prevents the common case; it is not proof that no sensitive
relation can be inferred. (The `scan` command enforces this against the exact
commit tree; `guidance` is the generation-time channel.)

### `redlines scan` — exact-tree scanner (headless-safe)

```
vh-agent-harness redlines scan --tree <40-or-64-hex> [-C <repoRoot>]
```

Scans an **exact immutable git tree object** for redline violations. This is the
headless surface the commit gate invokes: it reads ONLY the specified tree —
never the working tree, the shared index, or HEAD. There is **no fallback**:
`--tree` is required, and the hash must be a valid 40- or 64-hex git object id.
The command never offers `--staged`, `--worktree`, or `--head`.

**Exit codes (the machine contract):**

| Code | Meaning |
|------|---------|
| 0    | Pass or non-applicable (no registry, no binding subject, or no findings). |
| 1    | Violation(s) found — at least one finding. |
| 2    | Fail-closed: missing/invalid `--tree`, applicable-but-invalid/unreadable registry, git failure, or any other error. |

Slice 4 (the commit gate) reads the **exit code**, not parsed stdout.

**Output is opaque and paste-safe.** Each finding prints as
`<path>: <subj-id> (<reason>)` where `path` is the committed-tree path (the
violation location — literally what is being committed), `subj-id` is the opaque
`subj-*` identifier, and `reason` is a generic code (`scrub-term`,
`relation-co-occurrence`, `relation-ambient-side-b`). Configured terms, labels,
sides, and the `why` field are **never** echoed. A path-fragment label that
happens to appear in a Path is acceptable for v1 — the scanner's job is to
BLOCK that path.

**Inert by default.** When no registry exists, or no subject binds this repo,
exits 0 with a short status line and writes no files.

**Honesty.** The command prints a one-line honesty pointer
(`lexical/best-effort scan — pass ≠ safe; see redlines guidance honesty contract`)
so a pass is not over-trusted.

### Commit-gate integration (mandatory, exact-tree)

The rendered `commit-gate.sh` invokes `vh-agent-harness redlines scan --tree
<hash>` on the **exact staged tree** the gate is about to authorize — the private
index/tree hash, never `--staged` or the working tree. This is mandatory when a
binding registry exists: the gate binds to the immutable content-addressed tree
the commit will land, so the scan result cannot drift between the check and the
write.

- Exit 0 → the gate proceeds (the scan output is **captured and discarded** — a
  clean tree prints status lines on exit 0, and the gate suppresses them to
  guarantee zero footprint in the gate's own output).
- Exit 1 → the gate BLOCKS the commit (`redlines_violation`). The finding's
  opaque `<path>: <subj-id> (<reason>)` line is shown so the operator can locate
  the leak without the configured term being echoed.
- Exit 2 → the gate BLOCKS (`redlines_error`) — an applicable-but-invalid
  registry, a bad tree hash, or a git failure. Fail-closed.

**Skip-silently when the binary is missing or stale.** The gate probes
`vh-agent-harness redlines scan --help` first; if the binary is absent or
predates the `redlines scan` subcommand, the scan step is skipped silently (no
block, no warning). This keeps the gate forward-compatible: an older clone
without a current binary is not dead-locked by a command it does not have. The
binary-version-skew probe is the robustness layer; the scan itself is the
enforcement layer.

**Zero footprint for non-adopters.** When no registry exists or no subject binds
the repo, `scan` exits 0 immediately, the gate captures-and-discards, and no
redlines line appears in the gate output. An adopter who never configures a
registry sees no difference.

### Repo-local additive registry (optional, tightening-only)

A repo may carry an OPTIONAL additive registry at
`.vh-agent-harness/redlines.local.yml` (gitignored by the seed). It is
**additive/tightening-only**: it may INTRODUCE NEW subjects but never redefine,
weaken, or mask a user-level entry (an id collision fails closed at load). Use it
for repo-specific subjects that should not clutter the machine-global registry.

### `doctor` redlines check (applicability-gated, paste-safe)

`vh-agent-harness doctor` runs a redlines hygiene check that is **OMITTED
entirely** (no section, no warning, no output) when no user-level registry
exists — zero footprint for non-adopters. When a registry IS present it runs four
paste-safe sub-checks:

1. **File security (WARN):** the user-level and repo-local registry files must
   not be group/world-readable (tighten to `0600`). POSIX-only.
2. **Tracked-despite-sensitive (FAIL):** if the repo-local additive registry
   (`.vh-agent-harness/redlines.local.yml`) is tracked by git, or present and NOT
   gitignored, that is an active leak — FAIL with remediation (`git rm --cached`).
3. **Loadability (WARN):** the registry must parse. A present-but-invalid
   registry fails closed in the commit gate on every commit; doctor surfaces it
   with an **opaque** error (paths and reason codes only, never terms).
4. **Binding hygiene (paste-safe detail):** when the registry loads, reports how
   many subjects bind this repository, listing **opaque `subj-*` IDs only**.
   Never labels/sides/`why` — those are `guidance`-only.

All doctor diagnostics are paste-safe: opaque subject IDs, registry file paths
(no terms), generic reason codes, and raw permission bits.

## Extending the harness (`/harness`)

`/harness` is the OpenCode slash command that carries the full
add-an-agent / add-command / add-skill recipe and the overlay anatomy. Use it
**whenever you are asked to extend the harness** — add a subagent, a `/command`,
or a skill — instead of editing the generated tree.

The `.opencode/` tree and `opencode.jsonc` are **generated**; they regenerate on
every `update`, so edits there vanish. The extension unit is an **overlay pack**
at `.vh-agent-harness/overlays/<pack>/` (agents/commands/skills + merge-content
files), selected under `overlays:` in `vh-harness-profile.yml`. Do NOT use
OpenCode's built-in `customize-opencode` skill to change the harness — use an
overlay pack (only `customize-opencode` for a reason unrelated to the generated
tree).

What `/harness` gives you:
- the **golden path** (numbered): `guide` → create pack → `agents/<name>.md` →
  `opencode-append.jsonc` (agent block + task allow-injections into
  `build`/`coordination`/`project-coordinator`) → optional
  `permission-pack.jsonc` / `callable-graph-snippet.md` / `commands/<name>.md` →
  list under `overlays:` → `update --dry-run` then `update` → `doctor` + restart.
- the **overlay anatomy** (unit files vs merge-content files vs extend snippets).
- the **shadowing rule**: to REPLACE a core builtin, don't shadow from a pack
  (it fails closed) — raise the path to `project_owned` in
  `harness-ownership.yml` and edit the live file.

Reference: `docs/adoption-examples/web/` is a worked (non-shipped) overlay.
Skeleton files: `vh-agent-harness example` lists `_pack-skeleton`.

## Discovering overlay packs (`overlay list`, `overlay docs`)

`vh-agent-harness overlay list` enumerates **every** pack visible to this
project — embedded in the binary PLUS project-local under
`.vh-agent-harness/overlays/` — one line per pack, with its source
(`embedded` / `project-local`) and status (`selected` / `available`).

`selected` = renders on the next `vh-agent-harness update`. A pack is selected
when ANY of:
- its name is listed under `overlays:` in `vh-harness-profile.yml`, OR
- its capability-manifest id is listed under `capabilities:` (the `release`
  pack is dual-selectable via `core/release` — both paths converge), OR
- it is a shipped default-on pilot whose feature key resolves `true`.

`available` = shipped/visible but not selected.

This is the discovery surface that prevents a shipped-but-unselected pack from
being wrongly concluded to **not exist**. Use it before authorizing a
rebuild-from-scratch: a pack that ships embedded (e.g. `auto-classifier-pilot`,
`release`, `repo-mail`) is always visible here, whether or not it is selected.

`vh-agent-harness overlay docs <name>` prints any pack's README (configuration
reference, enablement steps) — embedded, project-local, selected or not — so
you can evaluate a pack before enabling it. Enable a pack by listing it under
`overlays:` in `.vh-agent-harness/vh-harness-profile.yml`, then run
`vh-agent-harness update`.

## Scaffolding an overlay pack (`overlay new`)

`vh-agent-harness overlay new <pack> [--agent <n>] [--command <n>] [--skill <n>]
[--dry-run] [-o/--target <dir>]` is the one-command path from "I need a new agent /
command / skill" to a renderable overlay pack. It writes the pack and wires it
into the profile for you.

What it creates (under `.vh-agent-harness/overlays/<pack>/`):
- `agents/<n>.md` when `--agent <n>` is given (subagent skeleton; frontmatter
  `description` + `mode: subagent`).
- `commands/<n>.md` when `--command <n>` is given (slash-command skeleton;
  frontmatter `description` + `agent` + `subtask`).
- `skills/<n>/SKILL.md` when `--skill <n>` is given (skill skeleton; frontmatter
  `name` + `description` + `compatibility`).
- `opencode-append.jsonc` (always) — when `--agent` is given this is ACTIVE: the
  agent block + `task: { <n>: "allow" }` injections into
  `build`/`coordination`/`project-coordinator` (so the pack is immediately
  functional after `update`). With no `--agent` it is a commented no-op shell.
- `permission-pack.jsonc` (always) — a LIVE self-descriptor: effective on the
  next `update` once the pack is listed under `overlays:`. The scaffolded agent
  is a committer-delegator (`gateExempt: true`), so its `location` block omits
  `gate` by contract (see the file header).
- `callable-graph-snippet.md` (always) — fully HTML-commented, inert until you
  uncomment it.

If you omit ALL of `--agent`/`--command`/`--skill`, the command still creates
the pack (the three always-on files above) and prints a stderr warning: it is a
minimal pack with no `.md` unit skeletons. Add a unit later and re-run with a
new pack name (existing packs are never overwritten).

Profile wiring (the high-risk part — done safely): `<pack>` is appended to the
`overlays:` list in `.vh-agent-harness/vh-harness-profile.yml` through the
schema's own load/marshal path (the same one `update` reconciles with) — **not**
a text/regex edit. The file is `platform_armed`; the append is structural, so a
subsequent `update` raises no conflict/proposal on it. ("Clean" here means no
armed-file conflict — not that the whole `update` is a no-op; a first `update`
still emits normal platform-seed/managed applies for the new pack.) If `<pack>`
is already selected, it is not duplicated.

Fail-closed behavior:
- `--dry-run` prints the full file-creation manifest AND the exact `overlays:`
  diff (before → after) and writes **nothing**.
- If the pack dir already exists, or any target file already exists, the command
  errors with a clear message and writes nothing (never overwrites).
- Pack + unit names must be filesystem-safe (lowercase alphanumerics, internal
  `.`/`-`/`_`, starting/ending alphanumeric).
- Requires `.vh-agent-harness/` to exist at `--target` (default: cwd) — run
  `vh-agent-harness install` first.

Golden path: `overlay new <pack> --agent <n> --dry-run` (preview) →
`overlay new <pack> --agent <n>` (apply) → `update --dry-run` (expect 0
conflicts) → `update` (renders the pack into `.opencode/`, materializes the
permission-pack, AND resolves the new agent's `permission.bash`/`permission.task`
blocks + `delegateFrom` edges via the Go-native emitter — no separate step) →
`doctor` (healthy).

## What is safe

- `install`/`update` never overwrite `project_owned` files that already exist,
  and never write at all under `--dry-run`.
- Adopting an existing repo preserves `.gitignore`, `README.md`, `CLAUDE.md`,
  `Makefile`, and any `AGENTS.md`; it refreshes only generic managed files.
- `exec`/`shell` always run the shell-guard permission gate before touching the
  runtime, including the `proxy` backend. `exec-ro` is a SEPARATE, narrower gate
  (read-only only, enforced inside the Go binary, never prompts) — see its
  command-surface entry above. The two share the same Go source of truth for git
  mutation verbs (`internal/permconfig/tables.go` → emitted `allowed-commands.js`
  → consumed by both the exec-ro classifier and the shell-guard plugin).
  `exec-sandbox` is a HOST-LOCAL Linux sandbox front door (NOT a backend peer to
  exec/exec-ro): pure-Go Landlock (filesystem integrity) + seccomp-BPF (network +
  syscall hardening), kernel-enforced, single static binary. It never dispatches
  through the runtime backend and never follows a payload into a container; the
  Landlock/seccomp restrictions apply only to the host process tree directly
  launched by the trampoline. It is an INTEGRITY + NETWORK boundary, NOT a
  confidentiality boundary (denied paths stay visible but unwritable). See its
  command-surface entry above for the two execution planes, profiles, modes, and
  the honesty framing.
- `doctor`/`preflight` surface an ownership-raised divergent path (a managed
  file taken to `project_owned` via `harness-ownership.yml`) as a non-failing
  `preserved` (INFO) signal — never a FAIL, never blocks install/update.

## Preserved orphan overlay skills (report-only; `--prune-orphans` to auto-delete)

When you remove an overlay skill source
(`.vh-agent-harness/overlays/<pack>/skills/<name>/`) and re-run
`vh-agent-harness update`, the previously-rendered `.opencode/skills/<name>/`
stays on disk. The renderer **never deletes** files a render no longer
contributes — that is the deliberate conservative posture that protects
operator-authored content. Previously this left removed-source skills
**invisible**: live, unreported, and not surfaced by `update --dry-run`.

`update` and `update --dry-run` now surface those as **preserved orphans** — a
report-only notice naming the orphaned **file** (its full destination path, e.g.
`.opencode/skills/<name>/SKILL.md`), the producing pack, the destination state
(`unchanged`/`modified`), and the removed source. The notice is **file-accurate**:
it lists each removed-source file individually, so a skill directory that still
contains an actively-rendered file is never suggested for whole-directory removal.
The notice is informational; **by default nothing is deleted.** To actually remove a
preserved orphan, delete the **file** named in the notice (e.g.
`rm .opencode/skills/<name>/SKILL.md`). Remove the **whole** skill directory only
after verifying that **every** file inside it is orphaned — a directory may mix
orphaned files with files still being actively rendered. Or restore the overlay
source to clear the notice on the next update. Or pass `--prune-orphans` (below)
to auto-delete the byte-identical ones.

### Pruning orphans automatically (`--prune-orphans`)

`update --prune-orphans` deletes the preserved-orphan files for you, but only
the ones that are safe to delete:

- **`unchanged`** (byte-identical to the last recorded render) → **deleted
  automatically.** The file is genuinely dead (it carries no operator content),
  so `--prune-orphans` removes it.
- **`modified`** (you hand-edited the rendered file after it was rendered) →
  **refused and reported for manual `rm`.** The harness never auto-deletes a
  file whose bytes differ from what it rendered, because that diff is operator
  content. Remove it by hand (`rm .opencode/skills/<name>/SKILL.md`) if you no
  longer want it.
- **`missing`** (already gone) → nothing to do.

A closing summary prints how many were deleted, how many were refused for manual
removal, and how many were skipped.

**Safety floor.** `--prune-orphans` only ever touches files in the preserved-
orphan set — it never deletes a non-orphan or a project-owned file. The
rendered-outputs manifest records only harness-rendered overlay skill files
(never project-owned paths), and a project ownership override
(`harness-ownership.yml`) that targets a now-sourceless path is rejected before
the apply runs, so a project-owned orphan cannot reach the prune. As
defense-in-depth the prune path also re-checks ownership before each delete and
refuses a project-owned path (mirroring `uninstall --force`'s never-touch-
project-owned guarantee). `--force` does **not** weaken this floor.

**Compose with `--dry-run`.** `update --prune-orphans --dry-run` previews which
orphans *would* be deleted vs refused and deletes nothing. Run it first to
preview before a real prune.

The pruned file's record is retired on the **next** `update` (the prune happens
after the apply, so the manifest written during this run still lists it); a
subsequent plain `update` reports no orphan for a pruned file.

How a **definite orphan** is told apart from benign cases:

- A skill is flagged **only** when its producing overlay SOURCE is now MISSING
  (the source file is gone from its pack, or the whole pack is gone). Removing
  a skill from its pack and re-running `update` flags it.
- **Pack deselection** (removing the pack from `overlays:` while its source dir
  is still on disk) is NOT an orphan — the source still exists, it is just not
  selected. No notice.
- A **project-added** skill dir you created directly under `.opencode/skills/`
  (never produced by an overlay render) is never recorded, so it can never be
  flagged.

This provenance is tracked in a generated manifest at
**`.vh-agent-harness/rendered-outputs.json`** — a JSON file with a
`manifest_version` field, written atomically after a non-dry-run
`update`/`install` only when the generation FULLY applied (P1-SUBSTRATE-001
generation-wide gate). Any live-write failure gates the persist — a failed
managed write, whether a tracked overlay-skill destination OR a non-skill
managed file, leaves the prior manifest byte-for-byte intact and emits a stderr
warning (`substrate.Apply` reports `GenerationFullyApplied=false` while still
returning nil on a live-write failure). This keeps the manifest correlated with
lineage's `last_successful_update_id`, which gates on the same any-failure
condition; the prior v1.1 scope gated only on tracked overlay-skill
destinations. It records each overlay-rendered skill file's destination,
producing pack, source-relative path, and content digest. If the manifest is
absent (a project first updated by a pre-v0.10.0 binary), the first `update`
establishes a baseline from the current render — it does NOT retroactively
adopt pre-existing `.opencode/skills/` dirs as managed (there is no historical
proof they were overlay-rendered).

## Capability residue (deselected capability; NOT an orphan)

A **capability residue** is different from the orphan case above. When a
capability-owned file (for example the `media-perception` agent prompt + skill)
was written by a prior `update` while its capability was selected, and the
capability is later deselected, the already-written on-disk file is **left in
place as inactive residue** — it is a *known* path, so it is exempt from
managed-drift and unexpected-drift, and `doctor` does **not** fail on it. It is
deliberately not auto-deleted.

`--prune-orphans` does **not** remove capability residue. It only consumes
renderstate *orphans* (files whose producing **source** is now missing); a
deselected capability's source still exists, so its residue is never a prune
target.

To remove residue once an operator confirms it is unwanted, delete the **whole
skill directory** (`.opencode/skills/<name>/`, not `SKILL.md` alone) and, for
capability-owned agent residue, the agent file too (e.g.
`.opencode/agents/media-perception.md`). Once the whole skill directory is gone,
the `doctor` skills check SKIPs (no directory to inspect) and `doctor` passes.
Note that a **half-deleted** skill — directory present but `SKILL.md` deleted —
is a deliberate `doctor` **FAIL** (a broken skill definition breaks opencode's
skill discovery), so never remove `SKILL.md` in isolation.

## Git global-flag detection (shell-guard)

Agents routinely run read-only git commands prefixed with global flags such as
`git --no-pager log -1` or `git -C <repo-root> diff`. shell-guard's
`tool.execute.before` hook **parses** these flags to reach the correct
allow/deny/ask **decision**, but it **never mutates the command**. A detector
has a safe fallback ("I don't know → ask"); a rewriter does not, and real agent
commands (pipelines `git … | head`, sequences `cd x; git …`, subshells
`$(git rev-parse HEAD)`, redirects) make a safe whole-command rewrite unprovable
without a fallible parse that would itself mutate execution. So shell-guard
decides; it does not rewrite.

The decision is driven by a **flag registry** (`walkGitGlobals` in
`shell-guard-core.js`) that consumes leading git global flags from the
`git --help` usage line, value-form aware (`-C <path>`, `-c <name>=<value>`,
`--git-dir=<path>`, `--exec-path[=<path>]`, boolean `-p`, etc.), and extracts
the verb past them. Four security verdicts depend on this parse:

1. **Mutation-slip guard.** A mutation verb routed past ANY leading global flag
   is denied before the allowlist is consulted — `git --no-pager commit`,
   `git -C <external> commit`, and `git -C <repo-root> commit` all DENY. The
   walker extracts the verb regardless of how many flags sit between `git` and
   it, so a global flag can never hide a mutation from the gate.
2. **Relative `-C` is denied with a notice.** Any relative `-C` argument (`.`,
   `..`, a subdir) is rejected: `"relative -C paths are not auto-normalized;
   use an absolute path equal to the working directory or drop -C"`.
   Normalizing relative paths would invite symlink / `..` / normalization bugs,
   so the gate refuses to guess.
3. **External `-C` readonly is `ask`, not silent allow.** `git -C /var/x diff`
   is classified `ask` (the operator sees a prompt); the mutation-slip guard
   still turns `git -C /var/x commit` into a hard `deny`.
4. **Info flags** (`--help`, `--version`, `--html-path`, …) with no verb are
   read-only terminal requests → allowed directly.

The always-strip set used for the INTERNAL classification (paging flags only:
`-p`, `--paginate`, `-P`, `--no-pager`) affects the decision but is never
written back. (`--paging=no` is NOT a real git flag and is absent from the set;
the walker treats it as an unknown never-strip boolean.)

**Tradeoff (accepted).** Because the command is never rewritten, opencode's
path-blind L2 matcher still sees the original text. Forms WITHOUT a matching
L2 rule will prompt:

- `git -C <cwd> <readonly>` prompts (there is no `git -C *` L2 rule). In
  practice agents elide `git -C <cwd>` ~always, so this is rarely hit.
- `git --paginate <ro>` / `git -p <ro>` / `git -P <ro>` prompt (only
  `--no-pager` has L2 coverage — the `git --no-pager <sub> *` config-table
  rules are the load-bearing prompt-free path for that form, NOT a rewrite).

## Re-seeding a project_owned file (CLAUDE.md / Makefile)

`CLAUDE.md` and `Makefile` are `project_owned`: they are **seeded once** at
install (resolved from `.vh-agent-harness/project.config.json`) and then
**preserved byte-for-byte** on every `update`. That preserve-once rule is the
safety contract — but it has a consequence: a plain `vh-agent-harness update`
**cannot** push a template fix into a file that already exists on disk. If a
seeded file is stale (an old template body, blank where tokens should be, or you
changed `project.config.json` and want the new values baked in), `update` will
leave your existing copy untouched.

The sanctioned recovery is **delete-then-update** (a manual re-seed):

```
rm CLAUDE.md            # or: rm Makefile
vh-agent-harness update  # re-seeds the deleted file from the current template
```

- **Warning: this loses local edits.** `CLAUDE.md`/`Makefile` are yours after
  seed; `rm` discards any hand-edits. Back the file up first if you need them.
  If you want a managed file to track the platform template forever instead, do
  NOT use this — raise its ownership to `platform_managed` is not allowed
  (downgrades are rejected); the intended path for always-managed content is an
  overlay or the composed `AGENTS.md` (core+mission), not `CLAUDE.md`.
- Re-seed re-reads `.vh-agent-harness/project.config.json` at render time, so
  fill that **before** the `update` if you want the new token values in the seed.
  A field set to a blessed N/A sentinel (`none` / `n/a` / `null` / `na`; string form only — write `"null"`, not bare JSON `null`) renders
  empty in the re-seed and does not trip the unresolved-token warning — use that
  for `db_user`/`db_name` on a project with no database.
- This is the Slice-1 workaround. Automatic stale-seed detection and a `--reseed`
  flag are deferred (tracked in the backlog); today the operator notices the
  staleness and runs the two commands above.

## Update guard (running `update` in an uninitialized directory)

`update` deliberately adopts any tree it is pointed at — that is how it can
re-render a pre-seam project. The flip side is that a hand-run `update` in the
wrong (uninitialized) directory would scaffold managed files (`.opencode/`,
etc.) you then have to remove by hand. To prevent that, `update` asks for
confirmation before adopting when **all** of these hold:

- the target has **no** `.vh-agent-harness/vh-harness-profile.yml` (the
  authoritative "is this a harness project" signal), and
- stdin is a **TTY** (you are running it by hand), and
- nothing bypasses the prompt.

The prompt names the absolute target dir and suggests previewing with
`--dry-run` first. Decline (no / empty / EOF) and `update` writes nothing and
exits 0; accept and it proceeds as usual.

The prompt is **bypassed automatically** for non-interactive callers, so the
agent / dogfood / CI path stays frictionless. It is skipped when any of:

- stdin is **not** a TTY (the actual mechanism) — piped/redirected input,
  agents, CI, `/harness`, and `make update` only when its stdin is not a TTY
  (an interactive `make update` in a real terminal still inherits the TTY and
  still prompts), or
- `RUN_FROM_AGENT=1` is set (truthy: `1`/`true`/`yes`/`on`), or
- `--force` / `-f` is passed, or
- `--dry-run` is passed (it writes nothing, so it is safe to run anywhere and
  never prompts).

An **initialized** target (profile present) never prompts, regardless of TTY or
flags — the guard only guards the adopt-into-uninitialized case. `install`
remains the explicit "I mean it" path and is unaffected.

> **`--allow-stale-corpus` is a separate override, NOT `--force`.** `--force`
> bypasses this uninitialized-target prompt. The stale-corpus guard (a source
> checkout whose `templates/core/` differs from the binary's embedded corpus)
> is a different hazard and gets its own explicit opt-in. See "Refresh &
> migration" above for when it applies.

## Migration-note convention (releasing)

Every release ships a migration note so operators and agents know what changed
and how to migrate. Notes are **binary/help-surface docs**, not consumer corpus:

- They live in **`templates/migrations/<vX.Y.Z>.md`** — **outside** `templates/core/`.
- They are **embedded** in the binary (`//go:embed templates/migrations/*` in
  `corpus.go`), read by `help migrate` **only from the embedded copy** (never the
  live filesystem), and **NOT rendered into consumer repos** and get **no
  ownership class** in `core_manifest.go`.
- **One note per release**, named `vMAJOR.MINOR.PATCH.md`. A Go test
  (`TestMigrationNotes_Canonical`) enforces the filename and the canonical
  heading set, so a malformed note fails CI rather than shipping silently.

Every note must contain these headings (in order):

```
# Migration: vX.Y.Z
## Summary
## What changed (consumer-visible only)
## How to migrate (automated)        # must include the upgrade-loop command sequence
## What `update` handles for you
## Watch-outs
## Verification commands
## Rollback
## Non-consumer changes
```

The `## How to migrate (automated)` section must include the sequence
`self-update` → `version` → `update --dry-run` → `update` → `doctor`.

There is **no top-level `migrate` command** — the surface is `help migrate
[version]` only (intercepted inside the help command), keeping the command list
free of a `migrate` verb.

## Release ceremony (release-tag wrapper + DEFER manifest)

This section documents the project's release-time DEFER safety gate. The
**sanctioned tag mutation surface** is `scripts/release-tag.sh`; raw `git tag`
and `git push` of release tags are forbidden to every agent (shell-guard's
`git-mutation-bypass` rule). The wrapper invokes the DEFER evaluator before any
tag mutation and refuses on any blocker / evaluator-error.

### Operator-interaction contract (release ceremony)

Operator initiation of a release IS the authorization for the standard
end-to-end ceremony. Once the operator instructs a release, the ceremony runs
end-to-end WITHOUT a confirmation round: a green gate means PROCEED. The
anti-pattern this contract kills is a "shall I cut now?" go/no-go round run
AFTER the readiness verdict was already `ready: yes` and every gate was green —
the operator's initiating instruction was itself the authorization.

**STOP AND ASK the operator only when:**
1. any gate is RED or the release-tag wrapper refuses (never work around it);
2. the DEFER evaluator returns `refuse` / `override-required` (`disclose` =
   PROCEED — do not ask);
3. version derivation is ambiguous (two defensible versions with different
   consumer impact);
4. the migration note requires a content decision the arc doesn't answer;
5. an action is irreversible AND non-standard (force-push, history rewrite, tag
   deletion — the standard tag+push of a green ceremony is NOT in this class);
6. anything pending/blocking that the ceremony cannot resolve itself.

**NEVER ask to confirm:**
- the standard next ceremony step;
- post-release cleanup already named in the initiating instruction;
- anything a green gate already authorized;
- bundled secondary tasks in the initiating instruction (e.g. "release then
  delete X") — these are pre-authorized in order; no per-step re-confirmation.

**AUTO-RECOVER (self-recoverable red gates — the complement to STOP-AND-ASK
#1):** a red gate whose recovery is (a) **mechanical** (no decision), (b)
**known-safe** (the recipe cannot weaken a gate or mutate state outside its
named scope), and (c) **named in the closed recipe list below** is
AUTO-RECOVERED, not escalated to the operator: apply the recipe, retry the gate
ONCE, and log the recovery in the closeout. STOP-AND-ASK fires only on a
**recipe-miss** (the red is not in the list) or a **retry failure** (the recipe
was applied but the gate is still red on retry). This is a whitelist of boring
recoveries, NOT a general workaround license — the agent CANNOT extend the list
at runtime.

**Closed recipe list (exhaustive — a red not named here is a STOP-AND-ASK):**
1. **`stale/missing ceremony binary` doctor red (G0c).** Symptom: the
   release-tag wrapper's G0c gate refuses with "ceremony binary missing —
   ./bin/vh-agent-harness not found" or "G0c staleness guard — the ceremony
   binary ... predates the staged-errata-content enforcement". Recipe: run
   `make build` (produces `./bin/vh-agent-harness` from current source), then
   retry the ceremony via the wrapper — G0c resolves `./bin/vh-agent-harness`
   deterministically and never PATH, so the retry exercises the freshly-built
   binary. Known-safe: `make build` writes only `bin/vh-agent-harness` (a build
   artifact); it touches no gate, no manifest, no tag, no ref. Log:
   "AUTO-RECOVER recipe #1 applied (make build + retry via
   ./bin/vh-agent-harness); G0c green on retry."

**Core rule:** operator initiation of a release IS the authorization for the
standard end-to-end ceremony. Green gate = proceed. A recipe-listed red gate
auto-recovers; every other red is a STOP-AND-ASK.

### Single release-authority model (committed manifest)

The release DEFER gate has exactly ONE input mode: the evaluator reads the
**committed disposition manifest** at
`.vh-agent-harness/release-defer-dispositions.json` ONLY and performs NO
`.local/` access in release mode. A missing committed manifest is a hard
`evaluator-error` (NOT `clear`), so the gate protects fresh checkouts. There is
no env switch and no legacy fallback — manifest authority is always active.
`.local/coordinator/tasks/` is **provenance transport only**, read by the
commit-time promoter mechanism (which stays non-blocking); release mode never
reads it.

The `releaser` agent owns the release ceremony end-to-end. Across three
single-path `committer` delegations it lands N (the migration note), R (the
readiness artifact, written by the parent-orchestrator-invoked
`harness-release-readiness` agent), then M (the manifest, whose handshake SHAs
bind to R = HEAD^ at tag time). It re-verifies the handshake and invokes the
wrapper. A release-agent-only operator gets manifest authority by default — no
out-of-band operator release-prep.

For a valid invocation, the gate surfaces TWO distinct failure classes, with
different remedies — both are reported before any `git tag` invocation:

- **A release-relevant finding requires disposition** (evaluator
  `classification: blocker`, exit 1). Remedy: resolve the finding in the
  manifest (update `release_relevance` / `disposition` / `metadata_state`) OR
  use the override ceremony. The override ceremony CAN cure this class.
- **The manifest itself is missing/malformed/stale** (evaluator
  `classification: evaluator-error`, exit 2). Remedy: REPAIR the committed
  manifest (re-run the manifest ceremony end-to-end). The override ceremony
  CANNOT cure this class — it never authorizes a schema-invalid manifest or a
  stale handshake.

An INVALID invocation is a third, separate outcome: a **usage error** (exit
64). It is neither a finding nor an evaluator error. The evaluator validates
its arguments before anything is evaluated, then writes to stderr only — the
usage line, one `check-defer-triggers: usage error: <problem>` line per
problem and a closing `nothing was evaluated` line; stdout stays empty.
Usage errors are: an unknown option, an unknown `--mode` value, a missing or
empty option value (including a separate value that is itself shaped like an
option), an option given more than once, a positional argument, a value
passed to `--help`, and a release-only option (`--commit`,
`--release-version`, `--override-confirmed-version`) outside `--mode=release`.
`--help` prints the full invocation contract. A valid advisory (promoter) run
is unchanged: report on stdout, exit 0, never blocking. The CI release step
treats any non-zero exit as a refusal. The release-mode defer gate in
`scripts/release-tag.sh` also refuses on any non-zero exit and keeps the
classes apart: exit 64 is reported as
`release-defer-gate: usage-error (exit=64; nothing was evaluated …)` with a
bounded form of the evaluator's diagnostic folded into the reason; any other
non-zero exit reports the evaluator's own classification when its output
parses (for example `release-defer-gate: blocker ids=[…]`),
`release-defer-gate: evaluator-error (unparseable output)` when something
was printed but did not parse, and otherwise the default
`release-defer-gate: evaluator-error (exit=N)`; and whenever the evaluator
exits non-zero with something on stderr, the wrapper prints that stderr
first, under `release-defer-gate: evaluator stderr:`. The wrapper captures
that stderr through `mktemp` in the system temp directory
(`${TMPDIR:-/tmp}`), never in the worktree; if `mktemp` itself is missing or
cannot write there, the wrapper aborts under `set -e` before the evaluator
runs — fail-closed, with no JSON result. The historical-M defer-liveness
anchor check (release-prep mode, run in the verification worktree) is
unchanged: it still discards the evaluator's stderr, so a non-zero exit that
leaves no usable report (a usage error, a crash) is reported as an unusable
anchor check — fail-closed, without the diagnostic; a well-formed report is
judged on its body, not on its exit code.

**Two independent DEFER gates; every firing card is dispositioned.** The JS
manifest gate above and the Go all-live defer-liveness gate (`checkDeferLiveness`,
G0c, `internal/cli/release_gate.go`) are TWO INDEPENDENT surfaces over the same
card pool. The manifest provenance policy widens to the Go gate's breadth: EVERY
firing card the release-prep enumerator surfaces gets an explicit, committed
disposition regardless of provenance (`source:review-defer`,
`source:external-study`, `source:p2-followup`, any source; frequently a
non-blocking `disclose`, NOT an automatic blocker). When the GO gate refuses
mid-ceremony, the NON-DESTRUCTIVE escape hatch is the
`VH_HARNESS_DEFER_OVERRIDE_IDS` env var (comma-separated task_ids; surfaced in
the gate's FAIL detail). **Do NOT `rm` transport cards to clear the Go gate** —
use `VH_HARNESS_DEFER_OVERRIDE_IDS`, or add a manifest disposition record. Full
recovery guidance lives in the release-readiness G7 ceremony doc
(`.vh-agent-harness/overlays/harness-dogfood/agents/harness-release-readiness.md`)
and the releaser prompt (`templates/overlays/release/agents/releaser.md`); the
two-gate topology and the v0.19.0 incident it prevents are recorded in decision
memo `researches/decisions/2026-08-02-defer-liveness-provenance-scope-divergence.md`.

### Verification split: `go test ./...` (hermetic) vs `doctor` #12 at G0c (live F4-C)

The defer-liveness contract is enforced at TWO deliberately separated layers.
Confusing them re-introduces the defect this split prevents: a `go test` canary
over the real repo duplicates the authoritative G0c check at the wrong layer
and turns the universal dev test red during release-prep windows whenever an
open defer card's `path_touched` target is touched by a legitimate commit.

- **`go test ./...` — hermetic code + predicate contracts; no mutable
  current-checkout state.** The defer-liveness / F4-C tests in
  `internal/cli/release_gate_test.go` build SCRATCH-REPO fixtures
  (`t.TempDir()` + controlled git history + controlled cards) and assert the
  predicate's contract (active refusal, dormant/clearance paths, silencer
  immunity, fail-closed, fog/cold advisory). They NEVER read the real working
  tree, so editing a file in an open defer card's `path_touched` cannot turn
  `go test` red. (`TestDeferLivenessGate_LiveRepoIsClean` /
  `TestDeferRecurrence_LiveRepoIsClean` were removed for exactly this reason:
  they were live-repo canaries that duplicated G0c at the go-test layer.)
- **`doctor` check #12 (`checkDeferLiveness`) at G0c — the live F4-C /
  defer-liveness authority, the release gate.** `scripts/release-tag.sh` runs
  `VH_HARNESS_DEFER_DIFF_SINCE="$PRIOR_TAG" ./bin/vh-agent-harness doctor` AFTER
  the about-to-release migration note is committed and BEFORE any `git tag -a`
  mutation; an undisposed fired card makes doctor UNHEALTHY and refuses the
  tag. This is where the live-repo assertion belongs.
- **doctor may legitimately be RED between N and M (release prep).** During the
  release-prep window — after an about-to-release note exists but before a
  disposition lands in the committed manifest — `doctor` #12 can be UNHEALTHY
  on an undisposed fired card. That is operational feedback to the releaser
  (dispose the card: closed status / manifest record /
  `VH_HARNESS_DEFER_OVERRIDE_IDS`), NOT a unit-test failure. `go test ./...`
  stays green throughout because it is hermetic; only the release-tag wrapper
  (G0c) treats the live state as authoritative.

### The manifest (project-owned, committed, fresh-checkout-visible)

`.vh-agent-harness/release-defer-dispositions.json` is a schema-v1 JSON file
attesting that the promoter/operator confirmed release relevance and disposition
for the declared release arc. The full schema, disposition matrix, freshness
handshake, and override semantics live in
`.vh-agent-harness/overlays/harness-dogfood/agents/harness-release-readiness.md`
(G7 section) and in the evaluator source at
`templates/core/.opencode/scripts/check-defer-triggers.mjs`. Highlights:

- `release_base: {kind:"tag"|"root", value:<tag>|null}` — the start of the
  release arc. `kind:"root"` (whole history) is used for the very first release;
  there is NO `HEAD~32` fallback in release mode. For `kind:"tag"`, `value` is
  DERIVED authoritatively by the evaluator from the last reachable tag at
  evaluation time; the attested manifest value is advisory (a stale value
  self-heals with no manifest write and cannot block the release), so it can
  never go stale in a load-bearing way.
- `evaluated_commit`, `evaluated_tree`, `manifest_parent_commit` — a freshness
  handshake. All three must equal `HEAD^` and `tree(HEAD^)` at evaluation time.
  The only changed path in `HEAD^..HEAD` must be the manifest itself. This
  prevents weakening the manifest after its claimed evaluation.
- `records[]` — one entry per DEFER finding, with `release_relevance ∈
  {yes,no,unknown}`, `disposition ∈ {block,disclose,override_required}`,
  `metadata_state ∈ {valid,stale,invalid}`, summary/reason/source_ref, and an
  optional `override` object. A record MAY also carry the OPTIONAL recurrence
  acknowledgement pair `recurrence_count` + `last_acknowledged_count`; schema-v1
  entries omit them (bounded backward-compat — the ack check is dormant for
  records without the pair). When the pair is present, doctor check #12 reads the
  committed `last_acknowledged_count` from the manifest and compares it against
  the DERIVED recurrence count (computed from the live card the producer wrote,
  NOT the manifest's attested `recurrence_count`), FAILS-CLOSED at release time
  when the derived count exceeds the ack (an unacknowledged recurrence — a new
  observation must not slip through under a stale acknowledgement). The remedy is
  operator re-adjudication (bump the manifest's `last_acknowledged_count` to the
  current count), NOT a code change. An uncollapsed duplicate (≥2 cards sharing an
  effective recurrence id, a producer-dedup bypass) is also a release-blocking
  failure. Both are dormant when no release is imminent.

### Coordinator-adoption marker (defer-liveness opt-in, unmanaged)

`.vh-agent-harness/coordinator-adoption.json` is a schema-v1 marker
(`{"version":1,"adopted":true}`) attesting that this repo has adopted the local
coordinator transport — i.e. that at least one canonical coordinator task has
been written via any coordinator-task op. It cures the fail-open in doctor check
#12 (`checkDeferLiveness`, the §4.3 release gate): without it, the gate could
not tell "genuine greenfield, never adopted" (correct SKIP) apart from "adopted
then whole transport deleted" (the silent-pass-on-gitignored-`.local/` vector
that `38c5c477` cured for the disposition manifest). The marker is unmanaged —
template-less, never renderer-seeded, runtime-created — following the same shape
as the disposition manifest: committed channel meta-state, visible on a fresh
checkout, produced at runtime rather than seeded on install.

- **Producer (sole).** `updateCoordinationTask` in
  `.opencode/scripts/state-lib.js` — the single write chokepoint through which
  all seven public coordinator-task ops route (save / activate / ready /
  updateMetadata / repair / closeout / review) — creates the marker idempotently
  (create-if-absent, NEVER overwrite) after every successful canonical
  coordinator-task write. A WRITE is the act of adoption (matrix row-2
  semantics); mere file presence is not. It is NOT written by `/coordination`
  (read-only) or any other surface, and it is NOT renderer-seeded on install — a
  greenfield install stays unadopted until its first coordinator-task write fires.
- **Channel-liveness state matrix** (the gate's sole transition authority). The
  claims kernel (`internal/memory/claims`) only DERIVES the marker state
  (absent / valid / corrupt) and projects it into the liveness result; it does
  not choose the tier. `checkDeferLiveness` is the only place that maps state to
  a check tier:

  | `.local/coordinator/tasks/` | adoption marker | doctor #12 result |
  |---|---|---|
  | absent | absent | **SKIP** — greenfield, never adopted |
  | present | absent | **SKIP** — do not retroactively infer adoption from losable transport |
  | present | valid | run the existing gate (cards + CardErrors behave normally) |
  | **absent** | **valid** | **FAIL** — adopted transport lost (the fix) |
  | either | corrupt / unreadable | **FAIL** — fail-closed (mirrors CardError discipline) |

- **`.local/coordinator/tasks/` is NOT committed truth.** Card contents stay
  losable transport; the adoption marker is channel meta-state (legitimately
  committable; it does not promote transport identity to canon). This mirrors how
  the disposition manifest is the committed authority while `.local/` is
  provenance transport.
- **Accepted tradeoff.** Option A closes WHOLE-DIR loss but NOT selective
  single-card deletion (e.g. one errata card deleted while the directory
  remains). This is accepted because whole-dir loss is the structurally-forced
  gitignore vector, and an actor who can delete a single card can also delete
  the committed marker. The full rationale is recorded in
  `templates/migrations/v0.16.0.md`.
- **`/task-delete` is the sanctioned single-card removal wrapper.** It destroys
  one transport card and its local report directory (irreversible hard-rm). It
  does NOT route through `updateCoordinationTask` (the write chokepoint that
  creates the adoption marker) — deletion is an rm, not a write — so it neither
  creates nor removes the marker, and the "seven public coordinator-task ops"
  count above (the write-producers) is unchanged. The accepted-tradeoff row
  above (whole-dir loss detected, selective single-card loss not) is exactly why
  `/task-delete` ships as a validated, observable wrapper rather than a silent
  rm: it rejects wildcard/path-like/multiple-id/whitespace-separated input
  before any filesystem mutation, confines removal to the transport roots
  (physical, not lexical — symlink escapes are refused), surfaces the card to
  the operator before the destructive call, handles a degraded or malformed
  card without strict-validation blocking and reports its condition honestly,
  and refuses a `working`, `reported`, `blocked`, or `completed` card without
  an explicit `force` so it cannot bypass a pending review, closeout, or
  decision gate.

### Release ceremony: note → readiness artifact → manifest (releaser-owned)

The releaser agent owns this ceremony end-to-end. There is NO out-of-band
operator release-prep. The ceremony produces THREE sequential single-path
`committer` delegations — N (migration note), R (readiness artifact), and M
(manifest) — so that at tag time `HEAD = M`, `HEAD^ = R`, and `HEAD^^ = N`.
The release-tag wrapper's deterministic gates refuse the tag unless each
commit binds to its predecessor exactly. The wrapper also runs **G0c**
  (`vh-agent-harness doctor` — all 29 checks, including #12 defer-liveness,
   #13 staged-errata-content, #14 behavioral-closure, #15 dev-stale-embed,
   #16 f1-envelope, #17 f1-f2-consistency, #18 f2-pairs, #19 head-progress,
   #20 complexity-advisory, #21 recurrence-state, #22 exec-sandbox-floor,
   #23 shipped-pilots, #24 closeout-reach, #25 rewrite-parity,
   #26 private-redlines, #27 dead-grants, #28 cohort-links, and
   #29 output-cap-pack)
  as a hard machine gate
  AFTER the clean-worktree
gate (G0b) and BEFORE the readiness-pass artifact gate (G1-G5). A
non-HEALTHY doctor refuses the tag. This makes doctor a HARD ceremony stop,
not a human-remembered pre-flight. Push-only mode exits before G0c (the tag
already passed it at creation).

When invoked, the releaser:

1. **Step 3.1 — migration note commit N.** Authors
   `templates/migrations/v<next>.md`, then runs
   `vh-agent-harness release inject-errata --note templates/migrations/v<next>.md`
   (a clean no-op when no staged errata cards exist) to inject each `status:
   staged` errata card's correction body into the note as a
   `## Errata for v<version>` section and flip each card `staged → completed`
   (zero human copy-paste), and delegates a single-path commit to the
   committer (scope = that one path). N is HEAD after this step.
    **Shape-allowlist refusal (degraded/uncheckable (shape)):** before ANY
    write (and under `--dry-run`), the injector shape-verifies the WHOLE
    selected staged set against the staged-errata card SHAPE
    (`internal/taskcard/staged_validation.go`): staged errata cards are a
    narrow, known shape — created directly into staging, never executed —
    so the check is an exact KEY ALLOWLIST enumerated from the real staged
    cards (creation/transport fields only, plus the restage producer
    contract below), required fields present and non-empty under a
    Go-native emptiness rule (U+FEFF/whitespace-only — including
    space-wrapped BOM mixtures — is empty), narrow enums (`task_type`,
    `coordination_mode`, `primary_lane`, `status=="staged"`,
    `report_envelope`), non-empty scope/criteria/validation lists, an
    UNPADDED repo-relative `staged_path` (POSIX-absolute, Windows
    drive-letter, UNC, `..` traversal, and whitespace-padded forms refused
    — the release surfaces consume the `TrimSpace`'d value, so the consumed
    representation must equal the stored one), and TOTAL unknown-key
    refusal. **Restage producer contract (round 5):** the sanctioned
    restage op (`restageCoordinationTask`) writes through the canonical
    coordination-task write, which merges `defaultCoordinationTaskPayload`
    into the saved card — so the execution-era keys (`latest_report`,
    `last_review`, `review_paths`, `report_paths`, `measured_outcome`,
    `decision_record`, `session_aliases`, `active_session_alias`,
    `claimed_at`) and the other canonical-default keys
    (`research_question`, `source_policy`, `source_allowlist`,
    `desired_artifact_type`, `target_artifact_path`, `ready_criteria`,
    `constraints`, `non_goals`, `backlog_id`, `dependencies`,
    `f3_design_readiness`, `predicted_impact`) are accepted ONLY at their
    canonical EMPTY state — null/absent, or an empty array for the
    alias/report/review path lists — exactly what the producer writes; any
    content in one of them, a non-null `workstream_slug`, or ANY unexpected
    key makes the card uncheckable — fail-closed by construction. A single
    degraded/uncheckable (shape) staged card REFUSES the entire batch:
    nonzero exit, the note and every card byte-identical, no partial
    injection of a mixed batch, and the refusal names each offending card +
    its offending fields. Registry-decode failures count as uncheckable
    too: an errata card file the claim registry cannot decode (e.g.
    `files_in_scope` holding an object) never reaches the staged selection —
    its status is unknowable, and the preflight joins `reg.CardErrors` and
    refuses on errata-prefixed entries as status-unknown, so a mixed batch
    whose invalid card fails via decode still injects NOTHING. Doctor
    check #13 refuses the same cards at G0c, so a
    refused batch can never reach a tag. Recovery is explicit — either
    clean the card (bring it to the staged-errata shape) or withdraw the
    card from staging through the sanctioned operator path; then re-run.
2. **Step 3.2 — readiness artifact commit R.** The parent orchestrator
   (`build` / `coordination` / `project-coordinator`) invokes
   `harness-release-readiness` against N; the readiness agent writes
   `.vh-agent-harness/release-readiness-pass.json` (its exclusive edit — the
   releaser cannot write it, and the releaser cannot invoke the readiness
   agent directly under `task: {"committer":"allow","*":"deny"}`). The
   releaser DISCOVERS the artifact read-only, VALIDATES that its `commit_sha`
   binds to N and all five model gates (G1-G5) report `ready`, then delegates
   a single-path commit R to the committer (scope = the artifact path), so
   `R^ == N` and `git diff --name-only N..R` is exactly the artifact path. R
   is HEAD after this step.
3. **Step 3.3 — manifest commit M.** Recomputes the release arc against R and
   rewrites `.vh-agent-harness/release-defer-dispositions.json`'s three
   handshake SHA fields — `evaluated_commit` AND `manifest_parent_commit`
   (both = full SHA of R), and `evaluated_tree` = `tree(R)`. The releaser does
   NOT touch `release_base`, `records[]` dispositions, or any other
   operator-attested field. Delegates a single-path immediate-child commit M
   of R to the committer (scope = the manifest file), so `M^ == R` and
   `git diff --name-only R..M` is exactly the manifest path.
4. Re-runs the evaluator against M to confirm the handshake passes.
5. Invokes the wrapper to tag M as the release.

The operator's release-time role is reduced to: confirming an override when an
`override_required` record exists (see Wrapper flags below). The first release
after the seed manifest lands is the canonical case — the seed manifest's SHAs
are placeholders that the releaser recomputes against the actual post-artifact
commit R on its first run.

### Green-tree verification contract (pre-commit, CI, G0)

A green tree is required at three points. The Go tests and the JS suite are
common to all three; `go vet` and `gofmt` are required before commit and in
G0 only (no CI job runs them), and `go build ./...` is a green-tree check in
G0 only (the other CI workflows build just the main binary as a setup
step). The per-point contract:

- **Before every commit (a documented obligation, not a git hook):** `go test
  ./...`, `gofmt`, `go vet`, and `make test-js` must pass. No tool enforces
  this at commit time; `AGENTS.md` states the rule.
- **CI (`.github/workflows/go-test.yml`):** the Go matrix job `go-test` runs
  `go test ./... -count=1` with `VH_REQUIRE_LIVE_BRIDGE=1` on Node 18.17.1
  and 24.18.0. The JS suite is its own blocking job, `test-js`: it provisions
  Node with `actions/setup-node` pinned to 24.18.0, fails if `node --version`
  is not that version, then runs `make test-js`. The suite's `.test.js` files
  are ES modules and the repo has no root `package.json` type, so they need
  Node's module-syntax detection (Node 22.7 or later) and cannot ride the
  18.17.1 leg. The job also provisions Go, because two JS wrapper fixture
  test files shell out to it. `ci-aggregate` requires both jobs
  (`needs: [go-test, test-js]`) and fails on a failure, a cancellation or an
  unexpected skip; it is the stable required check. `internal/ci_contract_test.go`
  pins these properties.
- **Release wrapper G0 (`scripts/release-tag.sh`):** `go test ./...`,
  `go vet ./...`, `go build ./...`, `gofmt -l .`, then `make test-js` (below).

### Recovery: ceremony refusals (historical-M agent path + operator-only git recovery)

The release-tag wrapper refuses the tag BEFORE any `git tag` mutation, emitting
a structured JSON refusal and a non-zero exit. Refusals split into an
**agent-resolvable class** (eligible historical M) and two **operator-only**
failure modes.

**Gate-red refusals are FAIL-preserving (v0.30.0 incident hardening).** When a
deterministic gate COMMAND fails — G0 `go test`/`go vet`/`go build`/`gofmt`/
`make test-js`, or the G0c doctor control run — the wrapper writes the
command's complete unfiltered textual output (everything the wrapper itself
saw) to a durable capture file under the repo's `tmp/`
(`tmp/release-gate-capture-<version>-<label>-<utcstamp>-<pid>.txt`) and
composes the refusal `error` from bounded parts only: the gate identity, the
extracted failure-summary lines (`--- FAIL:` / `FAIL` package lines for go
commands; `not ok` / `✖` / `test at` and count lines for the JS suite;
tier-FAIL lines for doctor) placed BEFORE any excerpt, and a
first-40 + last-40-line excerpt; the capture path is named on its own line
before the excerpt. A red preceded by voluminous warning spam therefore still
names the failing test inside the refusal itself — during the v0.30.0 ceremony
the first invocation lost exactly that identity to a caller's head-kept
output budget (the old refusal inlined the entire gate output unbounded) —
and the complete output stays on disk for diagnosis. Green runs write NO
capture file (G0b's dirty-tree check never sees wrapper scratch); capture
files are untracked `tmp/` scratch — retain them for diagnosis or delete them
freely.

**G0 also runs the JavaScript suite.** After the four Go checks the wrapper
runs `make test-js` (`node --test tests/scripts/*.test.js`; capture label
`test-js`). The suite needs `make` and a Node with module-syntax detection
(Node 22.7 or later). Before the gate the wrapper checks that the `make`
and `node` executables are on PATH; a missing `make` refuses with
`release-readiness-gate: G0 make test-js prerequisite missing: …` (a
missing `node` is refused earlier, at the defer gate). A Node
that is present but too old to load the suite is not told apart from a red
suite: both refuse with `release-readiness-gate: G0 make test-js failed`
(`… failed at M (verification worktree)` in the historical flow). The
suite's own verdict is the gate's verdict: the wrapper unsets
`NODE_TEST_CONTEXT` for that leg, because a `node --test` runner marks its
process tree and a nested runner that inherits the mark skips every file and
exits 0. The `go test ./...` and `make test-js` legs also run without the
wrapper's own control variables (`RELEASE_TAG_PUSH`,
`RELEASE_TAG_MESSAGE_FILE`), because both suites' wrapper fixtures re-invoke
this wrapper (see "Wrapper flags").

**Eligible historical M — agent-only, no git recovery.** When a concurrent
commit (an operator chore, a post-ceremony fixup) lands on first-parent AFTER
a completed ceremony's manifest commit M, the wrapper DERIVES M from the
current committed anchors and tags M directly — no reset, no cherry-pick, no
re-ceremony, no operator git step. Eligibility ("uninterrupted current
ceremony") is checked by the wrapper itself, never asserted by the caller:

- HEAD's committed manifest must exist and its handshake must agree on R (the
  evaluator re-runs at M via its release-only `--commit M` input);
- M must be R's direct single-parent child on H's first-parent chain;
- manifest, readiness artifact, and the version's migration note must be
  byte-identical between M and HEAD (blob equality);
- EVERY intervening commit M..H must touch no protected path (manifest,
  readiness artifact, the wrapper itself, the evaluator, the S2 gate,
  migration notes, the lineage record (.vh-agent-harness/lineage.yml) — an
  edit AND its revert both count, and a rename out of a protected path
  counts as an edit: the scan diffs with rename detection disabled so the
  source path cannot be hidden);
- no suffix merge commits in M..H (v1 refuses them).
- managed-path changes between M and H also refuse: `managed-drift` is a
  BOTH-class check (tracked declarations + live render state), so it must
  pass at M — a managed file drifted at M and repaired only at H still
  refuses the tag.

For an eligible M the wrapper runs G0 (tests/vet/build/gofmt/JS suite) in a
wrapper-owned detached verification worktree AT M (the original checkout is
never checked out or reset), routes `doctor` into release-context classes
(target declarations tracked at M via `--target`, control/live checks at the
original checkout, an unclassified check fails release-context coverage),
requires the ORIGINAL checkout clean at pre-isolation and again at the
mutation boundary, cleans the worktree up BEFORE tagging (cleanup failure
refuses), then tags M. The JSON result carries `"historical":true` and the
tag peels to exactly M. The OLD runbook's answer to a concurrent commit above
M — STOP-AND-ASK for history surgery — is now, for the eligible case, simply:
re-run the wrapper and proceed on its verdict. If the wrapper refuses with a
named eligibility violation, that refusal is load-bearing: see failure mode B.

- **Failure mode A — mis-authored M.** M's handshake SHAs are wrong, or the
  `records[]` block is malformed/unsorted, so the evaluator returns
  `evaluator-error` (exit 2). The override ceremony CANNOT cure this class;
  M must be re-authored (a fresh N→R→M ceremony on top of HEAD is the
  sanctioned cure; the operator git-recovery sequence below is the
  history-surgery alternative).
- **Failure mode B — ineligible drift above M.** A concurrent commit landed
  above M AND the wrapper's eligibility scan refuses: a protected path
  changed in some M..H commit (edit or revert), a suffix merge sits in M..H,
  a ceremony artifact differs between M and HEAD, the ceremony was SUPERSEDED
  by a re-ceremony (a newer M exists on H's first-parent chain — the old M is
  no longer the current ceremony), or HEAD moved during the tag window
  itself. The tag cannot be cut at the stale M; either run a fresh ceremony
  on top of HEAD, or use the operator-only sequence below when history
  surgery is explicitly wanted.

Both failure modes need operator git recovery that the agent CANNOT perform
itself — shell-guard's `git-mutation-bypass` rule denies `git reset`,
`git branch`, `git cherry-pick`, and raw `git tag`/`git worktree` to every
agent (the gated-commit `committer` only stages and commits an authorized
slice; it does not reset or cherry-pick). On either failure mode the agent's
correct role is **STOP-AND-ASK** the operator with the verified
chain below — never author a recovery that leaves untracked files in the
worktree or relies on the reflog in place of a branch ref.

**The G0b untracked-file trap (applies to both).** G0b runs
`git status --short` (the G0b clean-worktree check) and refuses on ANY non-empty output.
`git status --short` COUNTS UNTRACKED files — they appear with a `??` prefix —
not just modified/staged ones, so the worktree can be clean of *modifications*
yet still fail G0b on untracked files. **Distinguish untracked from modified
before acting:**

- `git status --short` lists untracked files with a leading `??`; modified
  files show ` M` / `M ` / `MM`. Only the latter are real edits.
- `git status --short --untracked-files=no` isolates the *modified* check
  (it shows both staged and unstaged tracked changes; do NOT substitute
  `git diff --quiet`, which exits 0 on a purely staged change while G0b still
  refuses). If `--untracked-files=no` output is empty but plain
  `git status --short` is not, the entire G0b refusal is untracked-file noise,
  not an uncommitted edit.

**Operator-verified recovery sequence (v0.21.0 reference; operator-only;
failure modes A/B when history surgery is chosen over a fresh ceremony):**

1. **Pin any concurrent commit with a real branch ref BEFORE reset** —
   `git branch keep-<id> <sha>`. A branch ref is GC-proof; the reflog is NOT
   (it expires and is not a durable anchor), so never substitute reflog
   inspection for a real branch ref. This preserves the concurrent commit for
   re-application after the tag. NOTE: a branch ref preserves ONLY the named
   commit — it does not capture uncommitted index/worktree state, which step 2
   handles separately.
2. **Preserve any uncommitted tracked WIP before the hard reset.** Because
   `keep-<id>` holds only the concurrent commit, run
   `git status --short --untracked-files=no` and stash or branch any tracked
   modifications that are NOT part of that commit (e.g.
   `git stash push -m "ceremony-recovery-wip"`, which captures both staged and
   unstaged tracked changes). The `git reset --hard` in the next step would
   otherwise discard them irreversibly. (Untracked scratch is backed up in
   step 4.)
3. **Reset to R (hard)** — `git reset --hard <R-sha>`. HEAD, index, AND worktree
   all move to R; the concurrent commit's tracked changes are discarded from the
   worktree, preserved in the pinned `keep-<id>` ref (which is why steps 1 and 2
   are mandatory). Use `--hard`, NOT `--mixed` — `--mixed` resets only
   HEAD+index and leaves the concurrent commit's tracked changes in the worktree,
   so `git status --short` stays non-empty and G0b still refuses at tag time.
4. **Remove untracked files from the worktree** so G0b sees a clean tree
   (`git reset --hard` resets tracked files but does NOT delete untracked
   files). Back up genuinely-untracked scratch first; tracked-concurrent content
   is already safe in the pinned branch. This step resolves the G0b
   untracked-file trap from above.
5. **Commit M(good) as an immediate child of R** — manifest path only — via
   the gated-commit `committer`, so `M^ == R` and `git diff --name-only R..M`
   is exactly the manifest path. (For failure mode A, this is also where the
   mis-authored M is corrected before re-commit.)
6. **Re-verify the handshake** — re-run the evaluator against M; confirm
   `evaluated_commit` / `manifest_parent_commit` == SHA(R) and
   `evaluated_tree` == tree(R).
7. **Tag** — invoke the wrapper; with a clean worktree G0b passes and the
   ceremony completes.
8. **AFTER the tag, cherry-pick the pinned branch back onto the integration
   branch and delete the temp branch** — `git cherry-pick keep-<id>` then
   `git branch -D keep-<id>` (single-commit concurrent work; a multi-commit
   branch would need a range). If step 2 stashed WIP, restore it
   (`git stash pop`). The release tag sits immutable on M, with the concurrent
   work reapplied above it.

**Agent role.** For an ELIGIBLE historical M the agent path is sanctioned and
wrapper-owned: re-run the wrapper (optionally passing `--at <full-SHA>` as an
assertion that the derived M is the expected one) and proceed on its verdict —
there is no operator step, no detached-HEAD state left behind, and no
re-ceremony. For failure mode A or B (mis-authored or ineligible) every git
step above (reset, branch, cherry-pick) is operator-only: the agent
STOP-AND-ASKs the operator with this verified chain — it does not run the
recovery, does not author a variant that leaves untracked files in the
worktree, and does not rely on the reflog in place of a branch ref. The G0b
global-clean requirement at release transitions remains correct and
load-bearing (see the AGENTS.md B2 release-cleanliness rule); the
historical-M flow satisfies it by confining all verification dirt to the
wrapper-owned worktree under repo `tmp/` and requiring the original checkout
clean at pre-isolation and at the mutation boundary.

### Published-tag immutability (never move a published version)

A successfully-published `vX.Y.Z` tag is **immutable**: the annotated tag object
AND the commit it dereferences retain the same SHAs for the life of the version.
The release-tag wrapper enforces this by REFUSING the create flow when
`refs/tags/<version>` already exists (emitting "tag <version> already exists") — it never moves,
replaces, or force-updates a published tag. There is **no**
`--force` / `--move` / `--move-published-tag` mode; every such verb is rejected
as an unknown argument (the default flag-parsing case, emitting "unknown argument: <flag>"). This is the "never move a
published version" policy.

**Correction is forward-only.** A defect in a published release is fixed by
shipping a **successor version** (`vX.Y.(Z+1)`, or `vX.(Y+1).0`) through the
full N→R→M + G0-G7 ceremony — never by rewriting the existing tag. The
published tag stays as the historical record; the successor is the correction.

Policy contract (7 points):

1. **Published-tag immutability.** The annotated tag object and its
   dereferenced commit are immutable once published.
2. **Forward-only correction.** A defect ships as a successor version through
   the full release ceremony (note → readiness artifact → manifest + G0-G7).
3. **No wrapper move mode.** The wrapper ships no `--force` / `--move` /
   `--move-published-tag` branch and never will.
4. **`--push-only` is publication-only.** It pushes an already-cut annotated
   tag to origin; it is NOT a replacement, deletion, or force authority.
5. **Unpublished-local cleanup is the operator's.** If a tag was cut locally
   but never published, the operator may remove it (`git tag -d <version>`) and
   re-run the wrapper. This does NOT authorize agents to use raw `git` —
   shell-guard's `git-mutation-bypass` rule still denies tag mutation to every
   agent.
6. **Published-reference surgery is a separately-authorized incident.** Moving
   or deleting an ALREADY-PUBLISHED tag (e.g. a hostile or compromised tag) is
   an operator/platform incident with its own authorization, NOT routine
   wrapper functionality. The wrapper provides no path for it.
7. **No misleading manual escape hatch.** The `git tag -d <version>` + re-run
   recipe is valid ONLY for an unpublished LOCAL tag. It must never be
   documented or implied as a way to "correct" a published version — that is
   published-reference surgery (point 6), not a cleanup.

The regression tests in `internal/cli/release_tag_move_policy_test.go` pin both
refusal paths (existing-tag create-flow refusal + no-move-mode), so a future
edit that adds a move branch or weakens the existing-tag check fails before it
lands.

### Wrapper flags

```sh
vh-agent-harness exec bash -c 'RELEASE_TAG_MESSAGE_FILE=tmp/release-tag-msg-<version>.txt \
  scripts/release-tag.sh <version>'
```

- **`RELEASE_TAG_MESSAGE_FILE=<path>`** (env) — annotated-tag message file
  (required for the create flow; not required for `--push-only`).
- **`RELEASE_TAG_PUSH=1`** (env, optional) — push the tag to `origin` after
  creating it (the combined create-and-push form: one invocation runs the
  full ceremony, cuts the tag, then pushes). The wrapper's own push decision
  reads this variable; the G0 legs that execute repository code
  (`go test ./...`, `make test-js`) do not. Both legs run with
  `RELEASE_TAG_PUSH` and `RELEASE_TAG_MESSAGE_FILE` unset, because the
  wrapper-test fixtures re-invoke this wrapper and an inherited opt-in would
  drive them into the push branch. The combined form is therefore supported;
  it is pinned end-to-end against a fixture remote by the "G0 is hermetic"
  arms of `tests/scripts/release-tag-g0-capture.test.js` (classic and
  historical flow). The two-step form (create-only, then `--push-only`)
  remains valid.
- **`--push-only`** (positional flag, optional) — push an already-cut local
  tag to origin through the sanctioned wrapper, removing the need for agents
  to fall back to raw `git push` (forbidden by the `git-mutation-bypass`
  rule). Invocation: `scripts/release-tag.sh <version> --push-only`. The tag
  MUST already exist locally (cut by a prior create-only invocation) AND must
  be an annotated tag object; if missing, the wrapper refuses with `"tag <v>
  does not exist; cannot push-only"` (prefix of the full stderr line, which
  also names the remedy — operators grepping logs should prefix-match). If the
  tag exists but is a lightweight tag (`git tag <v>` with no `-a`), the
  wrapper refuses with `"... is not an annotated tag object; push-only
  requires an annotated tag ..."` — a lightweight tag never passed the full
  ceremony and would defeat the annotated-tag invariant. In push-only mode
  the wrapper inverts the tag-existence check (requires the tag to already
  exist), skips `RELEASE_TAG_MESSAGE_FILE` validation, the override ceremony,
  the DEFER gate, and the `git tag -a` mutation — it goes straight to
  `git push origin <version>` and emits the same JSON contract with
  `disclosures:null` and `accepted_overrides:null` (the DEFER gate already
  passed at tag-creation time; push-only trusts the existing annotated tag
  object). The JSON `commit` field carries the tag's dereferenced target
  commit, which may differ from the caller's current HEAD (the create flow
  emits HEAD; push-only emits what the tag points at). Cannot be combined
  with `--override-*` flags (the DEFER gate is skipped, so there is nothing
  to override). Use this for a push-only slice after a tag was cut by an
  earlier create-only run.
- **`--at <full-40-char-SHA>`** (optional, create flow) — an ASSERTION, never
  a target selector. The wrapper derives the eligible ceremony commit from
  the current committed anchors (HEAD itself in the classic flow; the derived
  M when HEAD has advanced past a completed ceremony). `--at` must equal that
  derived commit or the wrapper refuses ("--at assertion failed ... the
  eligible ceremony commit is <derived>; --at is an assertion, not a target
  selector — re-ceremonied manifests are superseded"). This guards against
  tagging a superseded M after a re-ceremony: once the ceremony is re-run,
  the OLD M is no longer the current ceremony and `--at <old-M>` refuses
  naming the new M. Cannot be combined with `--push-only`.
- **`--override-release-version <vX.Y.Z>` + `--override-manifest-sha <blob-sha>`**
  (both required together) — explicit noninteractive override confirmation.
  The operator is the ONLY transition authority for an override; the releaser
  forwards operator-confirmed values only and never invents them. Exact 3-way
  agreement is required: `--override-release-version` == the version being
  tagged == the `override.release_version` recorded in the manifest, AND
  `--override-manifest-sha` == the actual git blob SHA of the committed
  manifest. Overridden findings DO appear in release notes, wrapper output, and
  CI (default adopted). An override CANNOT cure schema/staleness/ancestry/
  malformed failures.

On any refusal (blocker, evaluator-error, override-ceremony mismatch,
handshake mismatch, `--push-only` against a missing tag, `--push-only` against
a lightweight (non-annotated) tag, `--push-only` combined with
`--override-*` or `--at`, `--at` assertion failure (malformed SHA, wrong
SHA, or superseded ceremony), or a historical-M eligibility violation
(suffix merge, protected-path change, artifact drift between M and HEAD,
final drift, cleanup failure)) the wrapper emits a structured JSON refusal
and exits NON-zero BEFORE any `git tag` or `git push` invocation. There is no
fallback to raw git.

When a command prints a "Next steps" footer, follow it. When unsure, re-run
`vh-agent-harness guide`.
