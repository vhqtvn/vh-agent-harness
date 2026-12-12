---
name: harness-operator
description: "Operate the {{PROJECT_NAME}} agent harness: install, self-update, upgrade loop (one repo or a fleet), migration notes, guide/update/doctor, non-regular-entry refusals, pause advisories, release readiness. Load to install, update, operate or release the harness."
compatibility: opencode
---

# Harness Operator

This skill is the **load trigger for operating the harness itself**. It is a
concise routing aid, not a duplicate of the long-form manual. `vh-agent-harness
guide` is the dynamic authority — it reflects the real command surface of the
binary you are running; this skill points at it.

For **extending** the harness (adding agents/commands/skills/overlays), use
`/harness` instead — that is a different concern. Route there, do not duplicate.

## When to load

Load this skill when the task is any of:

- installing or re-installing the harness into a repo (`vh-agent-harness install`),
- running a release upgrade (`self-update` → `update` loop),
- previewing or applying a corpus refresh (`update --dry-run` / `update`),
- reading what changed in a release and how to migrate (`help migrate`),
- health-checking the install (`doctor`),
- running the same update over many repositories (`vh-agent-harness fleet`),
- reading a refusal that names a symbolic link, a directory, a named pipe or
  a socket, or a "Pause on new work is ENGAGED" message, or
- checking whether the install is ready for a release, or
- deciding what to edit when a generated file is wrong.

## The core loop

```
guide  →  update  →  doctor
```

- `vh-agent-harness guide` — orient yourself; state-aware next steps for the
  current directory. Run this first when unsure.
- `vh-agent-harness update --dry-run` — ownership-safe preview; nothing is
  written. Always preview before applying.
- `vh-agent-harness update` — apply platform_managed + active overlay_extension.
- `vh-agent-harness doctor` — lint the result; resolve any findings before
  considering the install healthy.

## Golden rules

1. **Preview first.** Run `update --dry-run` before `update`. The dry run is
   side-effect-free (no write, no lineage touch).
2. **Never hand-edit platform_managed files.** They are overwritten on every
   `update`. A change you need there must come from the template source.
3. **Edit under `.vh-agent-harness/`, never `.opencode/`.** The `.opencode/`
   tree is GENERATED from `.vh-agent-harness/` plus the embedded corpus; any
   hand edit there vanishes on the next `update`.
4. **Respect ownership.** A plain render only overwrites `platform_managed`
   (and active `overlay_extension`). project_owned files are preserved when
   present and seeded at most once when absent.

## The release upgrade loop

After a `self-update`, run this exact sequence (it is also the canonical
sequence embedded in every migration note):

```bash
vh-agent-harness self-update            # pull the new binary
vh-agent-harness version                # confirm the new version
vh-agent-harness update --dry-run       # ownership-safe preview of the refresh
vh-agent-harness update                 # apply platform_managed + active overlay_extension
vh-agent-harness doctor                 # lint the result
```

**Act on an `output-cap-pack` hint.** `doctor` raises it when a configured
provider or model is one a shipped **output-cap pack** exists for but no such
pack is in effect (an existing install or `--minimal` does not receive one):

- `output-cap-pack WARN` — when the project wants that model-specific
  output-token cap, follow the remedy the line prints (it names the pack, the
  profile entry, `update`, and the opencode restart). Nothing is enabled until
  someone makes that change — never select the pack on the project's behalf
  unasked. When the project does not want it, write the opt-out file the line
  names, as a regular file (the check does not follow a link); the hint then
  stops.
- `output-cap-pack INFO` — the pack is deselected but something sits at its
  plugin path: a copy that matches the shipped plugin, or an entry the check
  could not verify (the line says which). Nothing to add.

`vh-agent-harness overlay docs <pack>` prints the pack's README (matching
rule, assigned value, opt-out) before anyone decides.

> **Editing `templates/core/` in the working tree?** Run `make update`, not a
> bare `vh-agent-harness update`. `update` renders from the binary's embedded
> copy, which may be older than your working-tree edits and will silently
> overwrite newer `.opencode/` renders — `doctor` cannot detect the revert (it
> re-renders from the same stale corpus and byte-compares). The `Makefile`
> target rebuilds first, so the embedded corpus matches the tree before
> re-rendering. Consumer repos that only run a shipped binary are unaffected.
>
> This guard is now ENFORCED, not just documented: in a source checkout (a
> target carrying both `corpus.go` and `templates/core/`), a LIVE
> `vh-agent-harness update` REFUSES when the binary's embedded corpus DIFFERS
> from the checkout's `templates/core/`, with `make update` (rebuild first) as
> the recovery and `--allow-stale-corpus` as the explicit override.
> `update --dry-run` still previews but warns that the output reflects the
> BINARY's corpus, not a rebuilt one. `doctor` surfaces a non-failing
> `dev-stale-embed` WARN and qualifies its `managed-drift` line (it says "in
> sync with the embedded corpus in this binary", never a bare "in sync"). A
> target without both `corpus.go` and `templates/core/` (every consumer) is
> completely unaffected — the guard never fires there.

## Cohort-link refusals and `--allow-broken-cohort`

`update`, `install`, and `accept-platform` preflight the installed
`.opencode/` JavaScript tree before any write: a PROVEN broken import edge
touching a platform-managed file REFUSES (zero writes) with a full diagnostic.
The scope is stated on every refusal and warning: *link integrity only;
behavior of preserved files is not verified*.

- `--allow-broken-cohort` (same flag on all three verbs) proceeds past the
  refusal with all diagnostics printed as WARN — one-shot, never persisted,
  and it NEVER suppresses `doctor`, whose `cohort-links` check keeps reporting
  the findings.
- Dry-run previews of a refusal print `WOULD REFUSE` (exit 0) and make no
  writes — every dry-run preview is write-free.
- Recovery is sequential single-path repair: safeguard local edits first, then
  `vh-agent-harness accept-platform <path>` (add the flag while other
  platform-bound links remain broken), then `vh-agent-harness doctor` to
  confirm. Full runbook: `vh-agent-harness docs
  preserved-managed-reconciliation`.
- `doctor`'s `cohort-links` check (part of the release G0c health gate) scans
  the LIVE installed JS tree with the same boundary rule: platform-bound
  proven breakage FAILs (blocks release), adopter-internal breakage and
  unknown findings (dynamic imports, unsupported syntax) WARN only.

## Running the update across many repositories (`fleet`)

`vh-agent-harness fleet` runs the SAME in-process update (the apply of
`update --target <repo>`) sequentially, in allowlist order, over the
repositories named in an operator-written allowlist. It is a thin runner:
every `update` safeguard and refusal still applies per repository.

- **Allowlist:** `$XDG_CONFIG_HOME/vh-agent-harness/fleet.json` (when that
  variable is set to an absolute path), else
  `~/.config/vh-agent-harness/fleet.json`. The harness NEVER creates or
  writes it. Strict JSON:

  ```json
  { "version": 1, "repos": [ { "path": "<path>", "enabled": true, "note": "..." } ] }
  ```

  `path` is absolute, `~/...`, or relative to the allowlist's directory;
  `$VAR`, globs and backticks are never expanded. Unknown keys, `null`
  entries and duplicate paths are refused before any repository is touched.
- **Verbs:** `fleet list` validates the allowlist and inspects each
  repository read-only. `fleet preview` adds the update dry-run (nothing
  persistent is written). `fleet apply` previews each repository, then
  applies it — there is no confirmation prompt and no `--yes`.
- **Order:** `fleet list` → `fleet preview` → `fleet apply`, then
  `vh-agent-harness doctor` in each repository. `--only <path>`
  (repeatable) selects a subset. On `fleet preview` and `fleet apply`
  only, `--keep-going` is the default and `--fail-fast` stops at the
  first refused, failed or incomplete repository; `--verbose` prints the
  update report under each repository (`fleet list` takes `--only` only).
- **The fleet has no write of its own.** Its report is stdout and the
  update path's diagnostics go to stderr — redirect both to keep them
  (`vh-agent-harness fleet apply > fleet-$(date +%F).log 2>&1`). It
  has no equivalent of `--prune-orphans`, `--allow-stale-corpus`,
  `--allow-broken-cohort` or `--force`: nothing is pruned, no refusal is
  overridden, and an uninitialized directory is never adopted. A refused
  repository is left byte-identical and is reported with a message that
  carries the remedy — usually the update path's own; a stale source
  checkout, and a cohort-link refusal that `fleet preview` announces,
  carry the fleet's own.
- **Restart notice:** `fleet apply` lists the repositories whose OpenCode
  inputs changed in this run (`opencode.jsonc`, a `{file:}`-referenced
  path, the roster artifact, or a skill the update wrote). Restart the
  sessions running there — the harness cannot.
- **Stale source checkouts:** a target that is itself a harness source
  checkout is `refused` by `fleet apply` when the binary's embedded corpus
  differs from the checkout's `templates/core/` or cannot be compared with
  it (`fleet preview` only warns that it reflects the BINARY's corpus).
  Run `make update` there. A fresh source checkout proceeds like any other
  repository.

## Entries that are not regular files (refusals)

For the paths named below, the harness inspects the entry (`os.Lstat`)
before it opens or writes it. An entry that is not a regular file — a
symbolic link, a directory, a named pipe, a socket, a device — is never
read, never followed and never written through: opening a named pipe
blocks until a writer appears, and a write through a link would overwrite
whatever the link resolves to, not the named path.

- **Refuses the command**, naming the path, the kind and the remedy:
  - the harness profile (`.vh-agent-harness/vh-harness-profile.yml`) for
    `update`, `update --dry-run`, `doctor`, `diff`, `accept-platform` and
    `fleet` — a symbolic link included, wherever it points;
  - the project-owned inputs (`.vh-agent-harness/AGENTS.mission.md`,
    `.vh-agent-harness/docs-overrides.yml`,
    `.vh-agent-harness/project.config.json`) for `update`, the fleet and
    `install`, and `.vh-agent-harness/docs-overrides.yml` for `docs`;
  - any destination of the apply's plan, for `update` and `install`: the
    whole run is refused before anything is written, and `update --dry-run`
    previews the refusal.
- **Reports instead of blocking:** the read-only surfaces — `doctor`'s
  `managed-drift` (FAIL) and `diff` (`non-regular-entry`), each naming the
  path and its kind, and likewise the drift check behind `preflight` —
  report such an entry and never open it. The cohort sweep behind
  `cohort-links` never opens it either, but omits it without naming it.
- **One exception, by design:** the project-owned inputs and the `fleet`
  allowlist may be symbolic links to a regular file (a dotfiles manager
  may link them). A link to an entry that is not a regular file is
  refused. A dangling link is the one difference: a project-owned input
  then reads as absent, while the `fleet` allowlist is refused.
- **Remedy:** the refusal names it. For the profile: remove or move the
  entry aside by hand, then re-run the command.
- **Known limits, not guarantees:** `install`, `overlay new`, `overlay list`
  and `guide` still read the profile with an ordinary read, so the
  inspect-first refusal does not cover them there. Other reads are
  ordinary reads too — the ownership overrides, the target a `docs`
  override names, the root `AGENTS.md` that `doctor` compares, and the
  inputs of `doctor`'s armed-schema, skills, packs and config checks.
  Preflight inspection is still a separate step ahead of the operation it
  guards, but for live apply-time paths (`update`, `install`, `fleet`,
  `accept-platform`) final-component writes and their own-path reads
  between preflight and write — managed and overlay overwrites, armed
  merges, lineage, context documents, composed `AGENTS.md`, the proposals
  ledger, `accept-platform`, and the origin-hash and rendered-outputs
  store readers — now route through `internal/safewrite` no-follow,
  non-blocking regular-file checks (with `O_CREAT|O_EXCL|O_NOFOLLOW|O_NONBLOCK`
  for project, run-shape and selector seeds, and fail-closed refusal on
  unlisted platforms; runtime-proven on Linux, compile-checked only on
  other supported Unix targets). Outside that final-component guarantee
  remain ancestor-directory swaps (including directory creates and
  `accept-platform` parent links), hard-link aliases, concurrent
  regular-file writes, the `update --prune-orphans` regular-file
  read/unlink window, documented post-preflight read exceptions, and
  non-apply commands such as `overlay new`.

## The pause on new work (`pause-new-work`) and its advisories

`vh-agent-harness pause-new-work {engage|status|disengage}` writes or
removes a sentinel file at `.opencode/state/pause-new-work.json` (or under
`OPENCODE_STATE_ROOT`). The file EXISTING means ENGAGED; nothing engages it
by itself — there is no auto-engagement, and only the operator engages or
disengages.

- **What it is:** a repo-scoped pause on NEW work across the enumerated
  dispatch seams — coordination task activation (`ready` → `working`),
  bgshell launch and resume, OpenCode TaskTool dispatch (`tool: "task"`),
  and the dispatch commands `/implement`, `/implement-goal`, `/research`,
  `/solution-brief` and `/deep-research` (the last only where its pack is
  selected).
- **What it is NOT:** not a global pause, not an abort/kill switch, not an
  agent-loop interlock. Nothing running is cancelled — but a workflow
  stalls when its next step needs a new child dispatch, and nothing resumes
  by itself: the refused step must be retried after the pause is
  disengaged. No review or commit gate is relaxed while it is engaged.
- **Reading the advisories:**
  - A refused dispatch prints `Pause on new work is ENGAGED`, the time and
    the reason when the sentinel records them, and
    `refused: <operation>`. Read "In-flight work is NOT affected" as
    "nothing running is cancelled", not as a promise that a running
    workflow finishes.
  - A `DEGRADED` line in that message means the sentinel could not be read
    cleanly; covered new work is refused as a precaution. Recover with
    `pause-new-work status` or `pause-new-work disengage`.
  - While the sentinel is present, `vh-agent-harness doctor` prints one
    informational `note: pause-new-work …` line before its summary, and
    `vh-agent-harness uninstall` ends with a note saying the pause is
    retained and how to clear it. Both are advisory only: the pause is
    never a doctor check, never changes a verdict or an exit code, and is
    absent from `doctor --json`.
- **Housekeeping:** `/pause-new-work {engage|status|disengage}` is the
  OpenCode-side form of the same verbs. The sentinel lives under the
  drift-exempt `.opencode/state/` subtree, so it never trips
  `managed-drift`. A directory at the sentinel path reads as engaged
  (degraded) and is never removed by `disengage` — clear it by hand.

## Reading migration notes

Every release ships a migration note so operators and agents know what changed
and how to migrate:

- `vh-agent-harness help migrate` — print the **bounded forward path**: every
  bundled note whose target falls in the half-open interval `(adopted, binary]`,
  oldest first (`adopted` = the locally installed version detected from lineage,
  `binary` = the running binary). Releases in the interval that have no
  consumer-visible note are skipped silently; a non-released binary (e.g. a
  `-dev`/`+meta` build) is honestly reported as "cannot infer a released range"
  rather than guessed.
- `vh-agent-harness help migrate v0.1.9` — show a specific release's note
  verbatim (a bare `0.1.9` is normalized to `v0.1.9`). This is documentation
  only — it does not inspect your adopted version or compute an upgrade path.

Notes describe **consumer-visible** changes, the automated migration sequence,
watch-outs, verification commands, and rollback. Read the note for the version
you are upgrading to before running the loop above.

## Release readiness

A release is cut through the project's release tooling, never through raw
`git tag` or `git push`. The harness contributes three things every install
can run, and one optional pack.

1. **`vh-agent-harness doctor` is the health gate.** Release-relevant checks
   include `managed-drift` (the rendered tree is in sync), `cohort-links`
   (JavaScript link integrity; platform-bound breakage FAILs),
   `defer-liveness` (an open `defer-*` or `errata-*` card must not
   contradict a migration note that has shipped or is about to ship; an
   unreadable card fails the check too),
   `staged-errata-content` (a staged erratum must be in that note),
   `behavioral-closure` (a closeout must not claim `proven` without a
   proven crux) and — in a source checkout only — `dev-stale-embed`
   (WARN). Resolve every FAIL before a release; where the project's
   release wrapper runs doctor, anything but HEALTHY refuses the tag.
2. **`vh-agent-harness defer-triggers`** evaluates which DEFER and
   follow-up cards' triggers are currently met. It is promoter-use-only: it
   prints a report and exits 0 when the run succeeds (a checker or setup
   failure exits non-zero), and is never wired into a commit hook.
3. **`vh-agent-harness release inject-errata --note <migration note>`**
   injects every staged erratum into the note that is about to ship and
   flips its card to `completed`. Run it before the note is committed; it
   is a no-op when nothing is staged.
4. **The `release` overlay pack** (`capabilities: [core/release]` or
   `overlays: [release]`) ships the `releaser` agent. It derives the next
   version from conventional commits, has the migration note, the readiness
   artifact and the DEFER manifest committed in that order — each through
   the gated `committer` — and then tags ONCE through the project's
   sanctioned release-tag wrapper. The wrapper is project-supplied and
   tag-only: it stages and commits nothing, and its release mutations are
   the annotated tag and the optional push (a project's wrapper may run
   its own release gates first). The pack ships no readiness reporter; a
   project supplies the step
   that writes the readiness artifact. Read the rendered `releaser` agent
   for the full contract.

## Profile and capabilities (the agent roster)

`vh-agent-harness guide` reports the live roster; the roster itself is selected
in `.vh-agent-harness/vh-harness-profile.yml` via three cooperating fields:

- `profile:` — the preset enum. `minimal`/`coordination`/`web` → the 8-agent
  baseline only; `supervised` → baseline + the gated-commit and debate clusters.
  An unknown value falls back to baseline-only (the safe default).
- `capabilities:` — an explicit opt-in list of capability IDs (e.g.
  `core/release`) that **unions onto** the preset (adds, never replaces). The
  shipped `release` pack is selected this way; selecting `core/release` also
  pulls the gated-commit cluster via hard-dep closure.
- `modules:` — **deprecated.** A non-empty `modules:` emits a one-line warning
  on every `update`/`doctor` nudging migration to `profile:` + `capabilities:`.
  It still parses (existing profiles keep working) but carries no effect.

Edit the profile, then `vh-agent-harness update` to re-render. The two selection
paths for an overlay pack converge: `capabilities: [core/release]` and
`overlays: [release]` render the same cluster. `vh-agent-harness guide` is the
authority for the live state.

## Pointers

- `vh-agent-harness guide` — dynamic, state-aware operating manual (authority).
- `vh-agent-harness docs <key>` — embedded long-form docs (memory model, session
  workflow, prompt guide, skills, tmp hygiene, the stale-preserve reconciliation
  runbook); `vh-agent-harness docs` lists the keys. (The long-form
  `README.agent.md` reference exists only in the harness's own development
  repo — it does not render into consumer repos.)
- `/harness` — recipe for **extending** the harness (agents/commands/skills/overlays).
