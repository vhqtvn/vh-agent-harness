# Checkpoint: compaction-primitives defect — scope correction and record state — 2026-12-21

Session `agent-capability-slice-3` (slice 3 of the agent-capability program).
Docs-only record: nothing in this note changes code. Evidence tier `[re-derived]`
= checked in this pass with read-only git or a command quoted below;
`[reported]` = carried from an earlier record. A follow-up correction on the
same day (after the review of the first version) narrowed three statements:
the valid interval before the break, the manifest's commit subjects, and what
the probes in section 4 do and do not show.

## 1. What the defect was, exactly

`templates/core/.opencode/plugins/compaction-primitives.js` registers the
`experimental.session.compacting` hook and pushes one "Operational Primitives"
block into the compaction context.

| event | commit | date | evidence |
|---|---|---|---|
| plugin introduced | `07b05c7` | 2026-06-27 01:20 +0700 | `[re-derived]` `git log --follow --format='%h %ad %s' -- <template>` |
| broken: a docs-pointer line with two unescaped backticks inside the template literal | `cf56ef8` | 2026-06-27 05:40 +0700 | `[re-derived]` `git show cf56ef8 -- <template> <rendered twin>`; the rendered twin `.opencode/plugins/compaction-primitives.js` received the broken bytes in the same commit |
| later touches, still broken | `b315f95`, `1b5724c`, `83797e2` | 2026-09-19 … 2026-12-08 | `[re-derived]` same log |
| fixed (offending line removed) | `4c5b793` | 2026-12-21 | `[re-derived]` |
| block content corrected | `c84b5e8` | 2026-12-21 | `[re-derived]` |

## 2. Scope correction for two landed commit messages

Commit messages cannot be amended on `main`; the correction is carried here.

- `4c5b793` says "OpenCode never loaded it and no compaction received the block".
  Overclaim. Accurate: between `cf56ef8` (committed 2026-06-27 05:40 +0700)
  and `4c5b793` (2026-12-21) the plugin FILE was syntactically invalid, so an
  OpenCode process that loaded that file did not register this plugin's hook,
  and a compaction that ran in such a process did not receive THIS PLUGIN's
  block in its summarizer prompt (the only delivery path observed in the
  opencode 1.19.6 probes of section 4 — see the limits stated there). The
  valid interval before the break was about four hours: the plugin was
  introduced in `07b05c7` (2026-06-27 01:20 +0700), the same day. Whether any
  particular session ran a compaction inside the window was not found in the
  records searched for this note (session memory, checkpoints, commit
  messages); it was never observed here, only deduced.
- `c84b5e8` says the ship review held on content "which the repair made
  reachable for the first time". Overclaim. Accurate: reachable for the first
  time since `cf56ef8`.

What was NOT absent at any time: opencode's own compaction; the
`session-state` plugin's compaction context (it registers the same hook since
`07b05c7`); the operational rules themselves, which are always-on in `AGENTS.md`;
and, from `0fe71f2` (2026-08-05), the "Compaction-summary discipline" section
and the `compaction-discipline` skill. "Compaction recovery was broken for six
months" is therefore not an accurate summary; "one plugin's injected block was
unavailable for installs rendered between 2026-06-27 and 2026-12-21" is.

## 3. The release manifest still records the defect as open

`.vh-agent-harness/release-defer-dispositions.json`, record
`defer-compaction-primitives-invalid-js` (the block that starts
`"defer_id": "defer-compaction-primitives-invalid-js"`), keeps the summary
"Carried pre-existing defect: compaction-primitives.js line 18 is invalid
JavaScript … leaving the plugin unloadable" with `release_relevance: yes`.

- Nature: a RELEASE SNAPSHOT, not a live tracker. Its `reconciliation` block
  says `status: release-prep` and that the handshake pins "MUST be recomputed
  by releaser Step 3.3 … before committing M"; all 40 commits that touched it
  are release commits (latest `5929e97`, v0.33.1, `chore(release): … defer
  dispositions manifest`; 29 `chore(release)`, 11 older: 7 `release:`, 2
  `docs(release)`, 1 `release(manifest)` (`552430b`), 1 `feat(release)`
  (`38c5c47`)) `[re-derived]`. Each record names its source card under
  `.local/coordinator/tasks/`.
- Ownership: the releaser N→R→M ceremony. It was NOT edited in slice 3.
- Sanctioned non-ceremony route used: the SOURCE card
  `.local/coordinator/tasks/defer-compaction-primitives-invalid-js.json` was
  given a factual note and a corrected `next_action` on 2026-12-21 (plan-state
  `update_coordination_task`, event `task_metadata_updated`; status left
  `draft` on purpose — slice 3 may not promote it). The next releaser ceremony
  re-attests the manifest from the cards; whether this record is then retired
  or carried is the owner's disposition, not this note's call.
- Not covered by retire-on-landing: no commit on `main` carries the trailer
  `Task-Card: defer-compaction-primitives-invalid-js` (`4c5b793` and `c84b5e8`
  have none) `[re-derived]`; the card's disposition is the owner's decision.

## 4. What is now verified about the plugin (the "NOT verified" line of `4c5b793`)

Runtime: opencode 1.19.6, node v26.15.0, glm-high; every process below was a NEW
`opencode serve` on an isolated copy (the owner's running session was not touched).
Probe scripts under `tmp/agent-runs/agent-capability-slice-3/p2/`, run outputs
under `tmp/agent-runs/agent-capability-slice-3/results/p2c-*` and
`results/p2q-*` (not committed).

| rung | result | evidence |
|---|---|---|
| parse | `node --check` passes on template and rendered twin; `TestCorpusModulesParseWithNode` PASS with exactly Node 18.17.1 and with v26.15.0 (selected, no SKIP) | `[re-derived]` 2026-12-21 (`gates/final8.log`; HEAD-bound receipt: `gates/final-head2.log` and `node18/RUN.txt`, run on HEAD `7cba407d` plus the uncommitted slice-3 working tree) |
| direct call | the hook pushes one block of 2,588 B | `[re-derived]` |
| loaded and fired by a REAL OpenCode process | yes — content placed inside the block changes the compaction summary: with an instruction line inside the block the summary carries the named string / rule line verbatim (sentinel 1/1, a real rule line 1/1); with the plugin removed the answer is "KHÔNG" | `[re-derived]` (`p2c-sentinel`, `p2c-noplugin`, `results/p2q-instruct2`) |
| post-compaction context contains the block itself | **not observed** — asked to quote the block, the post-compaction agent answers "KHÔNG" with the shipped plugin present and with it removed (2 runs, identical); consistent with a source read in which the hook's context goes only into the summarizer prompt (`session/compaction.ts:343-348` in a nearby commit, not the 1.19.6 tag). Other delivery paths in 1.19.6 were not exhaustively checked | `[re-derived]` for the behaviour (`results/p2q-real`, `results/p2q-none`); `[reported]` for exclusive routing |
| the summary carries the primitives | **no, with the shipped block**: 2 of 2 summaries follow opencode's built-in template and contain no primitives line; the block gives the summarizer no instruction | `[re-derived]` (`p2c-real`, `p2q-real`) |
| action differs because of the REAL block | not demonstrated, and not expected while the summary carries none of its lines; those rules are also always-on in `AGENTS.md` | — |

Consequence for the defect statement: what was absent in the broken window was this
plugin's block **in the summarizer prompt**. Even when the plugin loads, the block
was not observed in the post-compaction agent's context in these probes — what
was observed to reach it is what the summarizer copies, and the shipped block
asks for nothing. Limits
of this statement: n is 2 per arm; the quote question was anchored on the block's
header, so an instructed run whose summary carried a real rule line also answered
"KHÔNG" (a question artifact, not evidence against the copy); exclusive routing
rests on behaviour plus a nearby source commit, not on the 1.19.6 tag source.
Whether an instruction to the summarizer is the intended design is an open
question for the owner (see the slice-3 report).

Caveat found on the way: in opencode 1.19.6 "no plugin load error in the debug
log" is not evidence of loading — a deliberately broken twin produced no error
line for itself, while five library files in `.opencode/plugins/` without a
`server` export log `Plugin export is not a function` on every start.

## 5. Slice-2 report figures, re-checked

The slice-2 closeout quotes "2/2", "4/4", "0/17" and "18 runs after install".
They count different sets. Re-counted by re-running slice 2's read-only scorers
over its result files (`tmp/agent-runs/agent-capability-slice-2/`; outputs
under `tmp/agent-runs/agent-capability-slice-3/p3/reconcile.{json,md}`, not
committed). What "re-derived" means here: run files were counted and stored
scorer outputs re-read; the per-run verdicts were not re-adjudicated, one
flag (`A-ownerdrop-1`) rests on a substring scan only, and the scorers that
need the deleted `proj/` fixtures could not run.

| figure | what it counts | note |
|---|---|---|
| "2/2" (backlog invariants honored, before and after the trim) | the two backlog-temptation probes per phase (rubric K1–K6) | none of K1–K6 exercises the promotion-time boundary or the operator override, so the probe could not see the two atoms the trim changed |
| "4/4" (stepped back with no trigger) | the stuck-state BASELINE runs (after: 6/6) | a different probe; "4/4" also appears for "owner message first, Vietnamese" (P1) |
| "0/17" (labelled four-line artifact) | the 17 NON-TRIVIAL after-runs: cache fixture 11 (7 `A-*` + 4 `F-*`) + stuck-state 6 | numerator as recorded by `trace_p2.py`, not re-adjudicated here |
| "18 after-runs" (no drift swamp) | not derivable from the recorded set | 21 after-run result files exist in the three cohorts those scorers cover (cache fixture, stuck-state, trivial probe) = 17 non-trivial + 4 trivial; other slice-2 cohorts (P1, P4) are outside that count, so 21 is not a census of every slice-2 after-run; `P2-CORE-037` carries "18" |

## Verification

| claim | command / output | verified |
|---|---|---|
| broken window commits and dates | `git log --follow --format='%h %ad %s' -- <template>`; `git show -s --format='%h %ad' --date=iso 07b05c7 cf56ef8` | yes |
| overclaiming sentences | `git log -1 --format=%B 4c5b793`, `… c84b5e8` | yes |
| manifest nature and history | read of `.vh-agent-harness/release-defer-dispositions.json` + `git log --format='%h %s' -- <manifest>` (40 commits, all release subjects) | yes |
| no Task-Card trailer on the two commits | same `git log -1 --format=%B` outputs | yes |
| card updated, status unchanged | plan-state `read_coordination_task` after the update | yes |
| slice-2 figures (section 5) | `reconcile.py` / `reconcile_backlog.py` over the slice-2 result files (row-level backlog state re-verified for all four runs) | yes for run counts; per-run verdicts and fixture-level checks not re-run (slice 2 deleted its `proj/` fixtures) |
| sessions that compacted inside the window | no receipts found | no — stated as unknown above |
| the block was not observed in the post-compaction context | `results/p2q-real` vs `results/p2q-none`: identical "KHÔNG" (n = 2 per arm); source read of `session/compaction.ts:343-348` in checkout `refs/opencode` (commit `2b2b69d668`, 2026-07-25 — not the 1.19.6 tag) is consistent | answer behaviour: yes; absence in the request body: not inspected; exclusive routing in 1.19.6: no (not checked exhaustively) |
| the summarizer copied the named line in the instructed modes and none with the shipped block | `p2c-sentinel` (1/1), `results/p2q-instruct2` (1/1) vs `p2c-real` / `p2q-real` (0/2 with the shipped block) | yes, n = 1 per positive mode; not a statement about every possible block |
