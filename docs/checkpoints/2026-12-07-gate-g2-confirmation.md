# Checkpoint: Gate G2 and Handoff-Count Confirmation for Delivered H2/H3 — 2026-12-07

- **Date:** 2026-12-07 (local, UTC+07:00).
- **Status:** Recorded. The operator's ruling is in the decision record, Section 22 of `researches/decisions/2026-11-27-operator-configuration-layering-and-reviewer-roster.md`. This file is the dated account of the slice that recorded it; the decision record is canonical.
- **Scope of record:** one operator decision, the dated pointers that lead to it, the limits it carries, and what was and was not verified. It is a record, not an approval: the approval is the operator's reply, and its text is in the decision record.
- **Authorship:** build agent, one session, on the coordinator's documentation instruction. The author did not observe the operator's turn.
- **Behaviour changed:** none. Two documentation files; no source, template, card, status label or rendered file. No `behavioral-closure` fence is owed and none is declared.
- **Evidence tiers:** `[re-derived]`: the command ran, or the file was read, in this session. `[reported]`: received from another session, or read from an earlier receipt; not re-executed or not independently observed here.

## TL;DR

On 2026-12-07 the operator answered `C` to four options on the question the decision record had left open since 2026-11-28: whether the amended Gate G2 text and the waiver of the three-handoff count, on which Handoffs H2 and H3 were delivered, stand. The letter selected this statement, which the coordinator had written: "Confirm now the amended Gate G2 and handoff-count waiver in §19.1/§19.2 for delivered H2/H3 only, without claiming prior explicit approval or adding evidence; keep Decisions 7 and 9 lean, preserve H3-Full’s existing trigger, and require applicable evidence, explicit acceptance and budget reconciliation for future G2-dependent work, with a separately authorized bounded real-model canary only where its acceptance claims require one; leave v0.32.0 unchanged."

The operator typed one character; the statement is the coordinator's wording that the character selected (§1). The ruling closes operator item O2 and settles the acceptance basis of the delivered thin scope only. It upgrades nothing: Decisions 7 and 9 stay `lean`, the binding run stays `[reported]`, the real-model gaps stay open, H3-Full stays deferred, and `v0.32.0` is untouched (§2, §3). One item is owed to the next version's migration note (§10).

## 1. The ruling

| Item | Value |
|---|---|
| Date | 2026-12-07 |
| Put by | the coordinator, as four options of one line each (Section 7 of `tmp/agent-runs/g2-h2-h3-solution-brief/brief.md`; local and transient) |
| Operator's literal reply | `C` |
| Statement selected | the text presented under `C`; reproduced verbatim in the TL;DR above and in decision record Section 22.1 `[re-derived]` |
| How the reply reached the author | the coordinator's documentation instruction; the author did not observe the turn `[reported]` |

**Attribution.** The operator's words are `C`. The longer statement was written by the coordinator, and it binds because the operator chose it. It is never to be quoted as something the operator typed, and neither this file nor the record says that the operator explicitly approved the amended Gate G2 or the waiver on 2026-11-28.

## 2. What the ruling changes

- The amended Gate G2 text (decision record Section 19.1) and the handoff-count waiver (Section 19.2) are confirmed, from 2026-12-07, for the delivered H2 and H3 only.
- For that scope, the question recorded as open in decision record Sections 19.1, 19.2, 20.2 and 21.3 is closed. From that date the gate basis of the delivered thin runner is an operator-confirmed amended Gate G2 and an operator-confirmed count waiver. It was not so when the runner was delivered, and the record's account of the delivery basis is kept as written.
- Operator item O2 (`docs/checkpoints/2026-12-05-v0.32.0-release.md`, Section 14) is answered.
- The decision record gains Section 22 and the five dated pointer lines below. No earlier sentence is removed, reworded or moved.

### 2.1 Pointer lines added to the decision record

Each is a new standalone line directly under a heading, in the form the record already uses at Section 19.11. Line numbers are those of the working-tree file when written.

| Under | Line | Pointer line |
|---|---|---|
| Section 16, `### Gate Definitions & Handoff Criteria` | 272 | `*(2026-12-07: the amended Gate G2 reading of item 2 and the handoff-count waiver recorded under item 4 were explicitly confirmed by the operator for the delivered H2/H3 only, after their delivery on that basis under item 3 — see Section 22.)*` |
| Section 19.1 | 349 | `*(2026-12-07: explicitly confirmed by the operator for the delivered H2/H3 only — see Section 22.)*` |
| Section 19.2 | 366 | `*(2026-12-07: the handoff-count waiver recorded below was explicitly confirmed by the operator for the delivered H2/H3 only — see Section 22.)*` |
| Section 20.2 | 460 | `*(2026-12-07: the confirmation question that the status note at the end of this subsection records as open is closed for the delivered H2/H3 only, by the operator's explicit ruling — see Section 22.)*` |
| Section 21.3 | 509 | `*(2026-12-07: the basis recorded below was explicitly confirmed by the operator for the delivered H2/H3 only, in a ruling given after delivery; the text below describes the basis at delivery — see Section 22.)*` |

## 3. What the ruling does not change

- **Statuses.** Decision 7 stays `lean`; Decision 9 stays `lean` (medium confidence).
- **Evidence.** Nothing is added. The binding run stays `[reported]`; it was not re-run, and its digests were not compared with the release tree. The real-model behaviours stay unproven: `N2-label`, `N3`, semantic prompt absorption, autonomous orchestration, review quality, and TUI, resume and server modes.
- **History.** The ruling says nothing about whether the operator explicitly approved either reading on 2026-11-28, and the record continues not to say so.
- **H3-Full.** Full fleet management stays deferred on its existing trigger: a concrete fleet requirement beyond the thin runner's bounded scope, identified after thin-runner acceptance. The trigger has not fired.
- **Spending.** No canary, run or budget is authorized. A bounded real-model canary is owed only where a future acceptance claim rests on behaviour that is still unproven, and it needs separate authorization.
- **Future budgets.** The confirmed waiver covers the delivered H2 and H3 only. Future G2-dependent acceptance needs applicable evidence, explicit operator acceptance and a reconciled handoff budget.
- **The release.** `v0.32.0` is unchanged: its tag, migration note and artifacts are immutable. `templates/migrations/v0.32.0.md`, the H2, H3 and release checkpoints, and every card were not edited.

## 4. Evidence, and its ceiling

Three kinds of statement are in play, and none stands in for another.

| Kind | What it establishes | What it does not | Tier |
|---|---|---|---|
| Source inspection | The passages cited (record Sections 16, 19.1, 19.2, 20.2, 21.3; the frontmatter and Section 0) say what this file says they say | That any execution happened | `[re-derived]` |
| Commit reachability | The four H2 commits and the H3 commit are ancestors of the `v0.32.0` tag target `47b0772`, which is an ancestor of `main` | That the binding run's tree equalled the release tree; anything about remote publication | `[re-derived]` |
| Historical execution | Run `20261202T220013Z-1486984` reported 31/31 required checks under the label scripted model, real runtime, with zero paid model calls | Real-model behaviour; that the run would reproduce; that its inputs equal the release tree | `[reported]` |

- **The run tree is not the release tree.** The run was bound to HEAD `cd605a4` plus uncommitted inputs (4 of 6 suite files; 26 modified and 6 untracked build inputs). `v0.32.0` points at `47b0772`, a later commit. No comparison was made here.
- **The receipts are local.** Both receipts are under `tmp/` and are not committed. The excerpt in §9 is the durable copy of the facts this file relies on. The run receipt on disk hashes to the digest the author receipt recorded for it, so the file read is the file the author described; that says nothing about whether the run would reproduce.
- **The original 2026-11-28 exchange is incomplete.** The session checkpoint of that date records the operator's reply and labels the acceptance and the waiver as the coordinator's inferences. The coordinator's message that proposed them was not recovered. The search for it, made in the brief's session, covered repository files and session and workstream state; it did not cover raw transcripts, external storage or deleted history, so absence is not claimed universally.
- **The author's own observation is limited.** The author saw the reply only as the coordinator relayed it.

## 5. Verification

Commands ran on 2026-12-07, local time, between about 15:00 and 15:13. Read-only git ran through `vh-agent-harness exec`; the underlying command is shown.

| Claim | Verifying command or output | Verified |
|---|---|---|
| The coordinator relayed the operator's reply as the single character `C` | The coordinator's documentation instruction to this session; the turn itself was not observed by the author | as relayed; not independently observed |
| The selected statement equals the text presented under `C` | `grep -cF` of the statement against `tmp/agent-runs/g2-h2-h3-solution-brief/brief.md`, the decision record and this file: one match in each | yes |
| Amended Gate G2 text and waiver are as quoted | Decision record Section 19.1 (amended text) and Section 19.2 (waiver), read as they stand; `grep -c` of the amended text's opening clause in the record: 2 (Section 19.1, Section 22.2) | yes |
| Binding run: id, 31/31, two informational, zero paid calls, label | `tmp/agent-runs/review-roster-canary/runs/20261202T220013Z-1486984/receipt.md:3-8`; `tmp/agent-runs/config-minimal/receipts/h2-fixes-verification.md`, canary section (lines 726–762) | yes, as receipts; not re-run |
| Run bound to `cd605a4` plus uncommitted inputs | Run receipt `:12-14`; counted on line 13 and line 14: 4, 26 modified, 6 untracked | yes, as receipt |
| `N3` and `N2-label` NOT-DEMONSTRATED | Run receipt `:229`, `:231`, `:336`, `:338` | yes, as receipt |
| The run receipt read is the file the author receipt describes | `sha256sum` of the run receipt: `89882fcfa257997b965022e6f7aab687c7e98b446b0f3504839666fc8f94eef5`, 799 lines; equal to the digest the author receipt records | yes |
| `cd605a4` is the commit the receipt names | `git rev-parse cd605a4`: `cd605a4dcdd491e6af064ba0e15dac6693e59c25` | yes |
| H2 and H3 commits are ancestors of the `v0.32.0` tag target | `git merge-base --is-ancestor <sha> v0.32.0`: exit 0 for `9dfe70f`, `9d07550`, `f395762`, `f9d1686`, `5727db1` | yes |
| `v0.32.0` tag target | `git rev-parse v0.32.0^{}`: `47b0772af14af9a60c409bb6c79ad0f2c69fae3f` | yes |
| `v0.32.0` tag target is an ancestor of `main` | `git merge-base --is-ancestor 47b0772 main`: exit 0 | yes |
| The 2026-11-28 reply is recorded, with acceptance and waiver labelled inference | `.opencode/state/sessions/config-minimal/memory/checkpoints/2026-11-28T14-10-10-operator-rulings-h2.md:20,24-25` (local, gitignored) | yes |
| Decisions 7 and 9 remain `lean` (medium confidence) | Decision record frontmatter and Section 0; the record's diff touches no status label | yes |
| H3-Full's requirement and trigger are unchanged | Decision record Section 11 (ratified second paragraph) and Section 21.3 (third bullet) | yes |
| O2 and Watch-out 13 carry the question | `docs/checkpoints/2026-12-05-v0.32.0-release.md:366`; `templates/migrations/v0.32.0.md:237-244` | yes |
| The record's change is additive | `git diff --numstat`: `81 0`; removed lines in the diff: 0 | yes |
| Section 0–21 headings are unchanged and Section 22 is last | `diff` of `git show HEAD:<record> \| grep "^## "` against the working tree's headings without Section 22: no difference; 23 top-level headings | yes |
| Exactly two paths differ from `HEAD` | `git status --short --branch`: `## main...origin/main [ahead 6]`, then the modified decision record and the untracked checkpoint, and nothing else | yes |
| Doctor on the working tree with both files present | `./bin/vh-agent-harness doctor`, run once; the binary already in `bin/` was not rebuilt: `summary: 0 problem(s), 1 warning(s)`, `result: HEALTHY`, exit 0 | yes |
| Commit gate free before the commit | `.opencode/scripts/commit-gate.sh status`, invoked directly: `{"status":"free"}` | yes |
| Run re-executed; digests compared with the release tree; remote publication checked | Not attempted; outside this slice | no |

The rows for status, doctor and gate, and the values in §11, were written after those commands ran. They change no claim in §1 to §4.

## 6. Findings

- **The ruling settles acceptance, not evidence.** The selected statement says so itself ("without claiming prior explicit approval or adding evidence"). type: fact; source: decision record Section 22.1 and Section 22.2; confidence: high.
- **The amended Gate G2 is materially narrower than the original.** The original required the canary to demonstrate correct prompt absorption; the amended text requires marker and model checks and says semantic absorption stays unproven. Confirming the amended text is a policy decision on the standard. type: fact; source: decision record Section 16 item 2 and Section 19.1; confidence: high.
- **The confirmation is not retroactive.** H3 was delivered on a coordinator's reading; from 2026-12-07 the basis is confirmed. "Proven and accepted" in Section 16 item 3 was not the state at delivery. type: inference; source: decision record Section 16 item 3 and Section 21.3; confidence: high.
- **The binding run's tree is not the release tree.** type: fact; source: run receipt lines 12–14; decision record Section 20.2; confidence: high. Not compared.
- **31/31 and the open real-model gaps do not conflict.** The missing checks are informational, not required scripted checks. "All required checks pass" names the amended scope. type: fact; source: run receipt lines 8, 229, 336; confidence: high.
- **The count waiver is not a budget waiver.** The Budget Integrity Rule's principle stands, and future G2-dependent acceptance needs a reconciled budget. type: fact; source: decision record Section 16 item 4 and Section 22.3; confidence: high.
- **The coordinator's original 2026-11-28 message was not recovered.** Only the operator's quoted reply survives. type: fact; source: the 2026-11-28 session checkpoint, lines 20, 24–25; confidence: medium, because the search was not exhaustive.
- **That the four options reached the operator as the brief's Section 7 states them is taken on the coordinator's word.** type: assumption; source: the coordinator's instruction; confidence: medium. If it were false, the selected statement would be in doubt, not the literal reply.

## 7. Contradictions

1. **Original versus amended Gate G2.** The original text required a demonstration the amended text forgoes. Both stay in the record; the ruling confirms the amended one and is recorded as a narrowing, not as satisfaction of the original.
2. **"Proven and accepted" versus Section 21.3.** Section 16 item 3 makes a proven and accepted Gate G2 a precondition of fleet delivery; Section 21.3 records that H3 was delivered on an unconfirmed reading. The ruling supplies acceptance from 2026-12-07 and does not rewrite the delivery history.
3. **Run tree versus release tree.** The binding run names HEAD `cd605a4` plus uncommitted inputs; the release is `47b0772`. The receipts bind bytes, not a commit. Not reconciled here; recorded as a standing gap.
4. **The unrecovered original message.** The 2026-11-28 checkpoint says the operator's reply followed the proposal text in the coordinator's message; that message was not recovered. The record therefore rests on the 2026-12-07 ruling alone.
5. **Watch-out 13 says OPEN; the record now says confirmed.** The shipped note is immutable and stays as shipped; the forward disclosure is owed to the next version's note (§10).
6. **The brief said no new checkpoint was needed; the coordinator asked for one.** The instruction was followed. The brief's optional pointers at the Section 16 gate annotations were added as one line under the gate-definitions heading, so that no existing bracket was edited.
7. **Two kickoff premises in the brief were refuted there, and this session agrees with the refutation:** both receipts exist and are readable. That strengthens inspectability; it does not re-run the canary.

## 8. Decision log

| Date | Decision | Grounded in (verification row) | Changes or authorizes |
|---|---|---|---|
| 2026-12-07 | Operator: `C`, a limited confirmation of the amended Gate G2 and the handoff-count waiver for the delivered H2/H3 | "The coordinator relayed the operator's reply as the single character `C`"; "The selected statement equals the text presented under `C`" | Decision record Section 22; the five pointer lines; operator item O2 answered |
| 2026-12-07 | Author: the binding run is recorded at `[reported]` and is not re-run | "Binding run: id, 31/31, two informational, zero paid calls, label"; "Run re-executed; digests compared with the release tree; remote publication checked: no" | Decision record Section 22.2; no tier change |
| 2026-12-07 | Author: pointers are new lines under headings; existing brackets and sentences are untouched | "The record's change is additive"; "Section 0–21 headings are unchanged and Section 22 is last" | The form of the five pointer lines |

## 9. Receipt excerpt of the binding run

Compact copy, so that this record does not depend on gitignored files. Read on 2026-12-07 from the two local receipts; not re-run.

```text
run id:            20261202T220013Z-1486984
generated:         2026-12-02T22:00:47.818Z (run stamp 20261202T220013Z)
driver:            make test-e2e-review-roster, once (author receipt: 22:00:13Z-22:00:47Z, 34 s, exit 0)
scope:             full (smoke, main, n1, n2, retention)
result:            PASS - 31/31 required checks proven; 2 informational (N3, N2-label: NOT-DEMONSTRATED)
evidence label:    scripted model, real runtime (OpenCode 1.19.6; every "model" is the scripted mock)
paid model calls:  zero (--network none on every docker run; OPENCODE_DISABLE_MODELS_FETCH=1)
harness repo HEAD: cd605a4dcdd491e6af064ba0e15dac6693e59c25
tree state:        4 of 6 suite files UNCOMMITTED; 26 build inputs modified and 6 untracked;
                   the receipt's digest table binds the assessed bytes, not a commit
binary:            bin/vh-agent-harness, built by make build inside the run;
                   sha256 fad01da0818e3b89aaa03abd70a5b14c75666f018a71c0eee7febb4396dd6a8f
image:             sha256:8bebc9fc887703e0d0da20c253795ad1e7a77e0060a1138a87e8ace423e1036d (review-roster-canary-opencode:1.19.6)
run receipt:       tmp/agent-runs/review-roster-canary/runs/20261202T220013Z-1486984/receipt.md, 799 lines,
                   sha256 89882fcfa257997b965022e6f7aab687c7e98b446b0f3504839666fc8f94eef5
author receipt:    tmp/agent-runs/config-minimal/receipts/h2-fixes-verification.md, canary section (lines 726-762 when read)
tier:              reported (historical execution; not re-run; digests not audited against the release tree)
release tree:      v0.32.0 -> 47b0772af14af9a60c409bb6c79ad0f2c69fae3f, a later commit; no comparison made
```

## 10. Follow-ups

Recorded, not acted on.

- **Release notes owed.** The migration note of the next actually named version carries the status disclosure in decision record Section 22.6 (item 16), linking Section 22. Trigger: that version is chosen. No placeholder file exists.
- **Operator item O4 is still open.** Whether the `v0.32.0` supersede counts for card `defer-release-tag-production-observation-receipt` (`docs/checkpoints/2026-12-05-v0.32.0-release.md`, Section 14). This slice does not touch it.
  2026-12-07: O4 resolved (option C) — see the dated resolution in Section 14 of `docs/checkpoints/2026-12-05-v0.32.0-release.md`.
- **The two receipts stay transient.** If `tmp/` is cleared, §9 and decision record Sections 20.2 and 22.2 are what remains of the run.

## 11. State at close

Before this file's own commit: `git status --short --branch` printed `## main...origin/main [ahead 6]` and two lines, the modified decision record and this new file; the commit gate was free (`{"status":"free"}`); doctor on that tree reported `0 problem(s), 1 warning(s)` and HEALTHY. Nothing was pushed, no tag was cut, and no build, `make update`, card, template or file under `.opencode/` or `.vh-agent-harness/` was touched by this slice.

One deny fired and was resolved by the rule's own remedy: the gate probe was first sent through `vh-agent-harness exec` and refused ("must be invoked directly, not through vh-agent-harness exec"). The read-only `status` probe was then invoked directly, which is the form the routing rule prescribes for it.
