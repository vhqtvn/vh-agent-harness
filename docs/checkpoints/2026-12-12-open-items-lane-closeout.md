# Checkpoint: Open-Items Lane Closeout and v0.33.0 Note Inputs — 2026-12-12

- **Session:** `open-items-coordination`.
- **Task type:** docs-only closeout record. It documents changes for whoever writes the v0.33.0 migration note. It transitions no lifecycle and authorizes no release step.
- **Status:** lane complete. The release is a separate flow and is not run from this lane.
- **Evidence tiers:** `[re-derived]` means directly checked here from read-only git, source text, or filesystem inspection. `[report]` means carried from the coordinator/release record without independent re-derivation here.

## 1. What this lane landed after v0.32.0

| Commit | Subject | Consumer-visible |
|---|---|---|
| `f7e6bfe` | `test(corpus): cover examples and harden hygiene checks` | No. `corpus_test.go` only. |
| `a00cfc7` | `docs(release): drop the hardcoded doctor-check counts from the ceremony prompts` | No. Release-ceremony prompts only. |

This lane's consumer-visible work is already in `templates/migrations/v0.32.0.md`.

Hosted CI at `a00cfc7` `[report]`: `go-test` (run `48866772928`, four jobs), `docker-validate` (`48866772983`) and `rendered-reference` (`48866772922`) succeeded. Local full-set receipts: `.local/coordinator/reports/release-preflight/g0-a00cfc7/`.

## 2. Facts the v0.33.0 migration note must carry

Compiled from the release records of 2026-12-11 and 2026-12-12. Each item names its source commit; check the commit before using a line.

1. **A shipped ceiling is removed.** v0.31.0 and v0.32.0 shipped a managed core output ceiling of 65,536 tokens for matching models. Source: `templates/core/.opencode/plugins/maxoutputtokens.js` at both tags assigns 65536 to models matching `zai-coding-plan` and `glm`. Neither earlier migration note mentions the ceiling. This arc replaces it with an inert shim (`3a9644b`). On update, an existing install keeps a ceiling only if it adds `zai-max-output-tokens` to its `overlays:` list; `install --minimal` does not get the pack. The new assignment is min(131072, the model's declared output limit, `OPENCODE_EXPERIMENTAL_OUTPUT_TOKEN_MAX`) (`f5285f7`, `3a9644b`). A selection needs a restart. `.opencode/repo-configs/maxoutputtokens-zai.json` with `enabled: false` is read per call. Doctor check 29 warns with the remedy and never fails (`12783ba`). The release is therefore not purely additive, although the commit subjects derive MINOR.
2. **A previously undisclosed error path.** `03b8dd0` now refuses an entire update when a symlinked mission file is composed onto a non-regular `AGENTS.md` destination. Before, that case produced a composition warning. A staged-config read failure may fall back to the live config. No fleet-scale receipt exists.
3. **A partial correction of v0.32.0 Watch-out 11** (`03b8dd0`). Closed: selector-only preview, symlink-mission accounting, the headline wording. Still open: the managed-write and lineage races, the proposal and selector-seed races, the freshness-read blocking, the preview/apply mismatch.
4. **Execution watch-out** (`82387d8`, `83797e2`). `exec-ro` classifies the real argv and refuses rg `--pre` and `--hostname-bin`. Some formerly accepted forms may now be refused.
5. **Permission correction** (`4d3ebf3`). The bare `git tag` and `git worktree` list forms now reach permission adjudication; they are not unconditionally allowed.
6. **Gate G2** (`db19bef`). The operator's confirmation is dated 2026-12-07 and covers the delivered H2 and H3 only.
7. **No live receipt exists** for the combined create-and-push wrapper form (`f724d93`), the release workflow with upgraded actions (`2e6efa7`), fleet at scale, or the new guards in a live session. The note must say so.

## 3. Four defects this release carries unchanged

Decision of 2026-12-12, taken under the operator's delegation: carry and disclose; none is repaired before the release; each repair is separate work after it. None of the four was introduced by this arc; `82387d8` improved the second. The cards: `defer-compaction-primitives-invalid-js`, `defer-execro-classifier-write-exec-forms`, `defer-shell-guard-plugin-contract-redesign`, `defer-shell-guard-rule-schema-fail-closed`. The note sentences, as settled:

1. "The `compaction-primitives` plugin remains unloadable because of invalid JavaScript, so its additional compaction-context rules are absent; those rules also appear in `AGENTS.md`, but live recovery behavior was not verified in this review."
2. "Although this release narrows some command admissions, `exec-ro` still admits some commands that write files or execute programs without prompting and must not be treated as a complete read-only boundary."
3. "Existing shell-guard coverage gaps remain for some bare and wrapped commands, and a classifier prompt overstates the deny floor; the Go guards cover only some paths."
4. "With populated project-specific rule files, malformed rules can refuse commands and executable rule definitions can disable enforcement; the default scaffold is blank, and `doctor` does not detect every affected case."

## 4. Left for other lanes

- `README.agent.md` hardcodes a doctor-check count ("all 29 checks"). It is correct today and will drift.
- `internal/overlay/overlay.go` lists six of the eight overlay packs in a comment.
- The four repairs in section 3, each on its card.

## Verification

| Claim | Verifying command or source | Verified |
|---|---|---|
| `f7e6bfe` is on `main`, subject `test(corpus): cover examples and harden hygiene checks`, touches only `corpus_test.go` | `vh-agent-harness exec-ro git merge-base --is-ancestor f7e6bfe main` (exit 0); `vh-agent-harness exec-ro git show --stat --format='%H %s' f7e6bfe` (`1 file changed`: `corpus_test.go`) | yes |
| `a00cfc7` is on `main` (HEAD = `origin/main`), subject `docs(release): drop the hardcoded doctor-check counts from the ceremony prompts`, touches release-ceremony prompts only | `vh-agent-harness exec-ro git rev-parse --short HEAD` (`a00cfc7`); `git rev-parse --short origin/main` (`a00cfc7`); `git merge-base --is-ancestor a00cfc7 main` (exit 0); `git show --stat --format='%H %s' a00cfc7` (`.opencode/agents/releaser.md`, `scripts/release-tag.sh`, `templates/overlays/release/agents/releaser.md`) | yes |
| Commit subjects since `v0.32.0` derive MINOR (3 `feat:` subjects) | `vh-agent-harness exec-ro git log --format=%s v0.32.0..HEAD` (24 commits; 3 `feat:` subjects: `12783ba`, `3a9644b`, `f5285f7`) | yes |
| Section 2 commits exist and touch their named areas (`3a9644b`, `f5285f7`, `12783ba`, `03b8dd0`, `82387d8`, `83797e2`, `4d3ebf3`, `db19bef`, `f724d93`, `2e6efa7`) | `vh-agent-harness exec-ro git show --stat --format='%h %s' <sha>` for each of the 10 commits (all exist and diffstats match named areas) | yes |
| `v0.31.0` and `v0.32.0` shipped a managed core output ceiling of 65,536 tokens for matching models | `vh-agent-harness exec-ro git grep -n '65536' v0.31.0 -- templates/core/.opencode/plugins` (`templates/core/.opencode/plugins/maxoutputtokens.js:49` `zai-coding-plan`, `:50` `glm`, `maxOutputTokens: 65536`); `vh-agent-harness exec-ro git grep -n '65536' v0.32.0 -- templates/core/.opencode/plugins` (same two lines) | yes |
| Neither earlier migration note mentions the ceiling | `git grep -n -i 'maxoutputtokens\|max-output-tokens\|output.token\|outputTokens' v0.32.0 -- templates/migrations` (no output) | yes |
| Hosted CI runs `48866772928` (`go-test`), `48866772983` (`docker-validate`), `48866772922` (`rendered-reference`) succeeded at `a00cfc7` `[report]` | `vh-agent-harness exec-ro gh run view <id> --json conclusion,headSha` denied by `exec-ro` (`gh` not in read-only inspection set) | no (report) |
| Local full-set receipts exist at `.local/coordinator/reports/release-preflight/g0-a00cfc7/` | `vh-agent-harness exec-ro ls -la .local/coordinator/reports/release-preflight/g0-a00cfc7/` (`post-commit/`, `pre-commit/`, `summary.json`, `summary.md`) | yes |
