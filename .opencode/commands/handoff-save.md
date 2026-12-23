---
description: Save a subagent or cross-session handoff packet for the active session
agent: build
subtask: false
---

Save a handoff packet for the active OpenCode session.

Slug:
$ARGUMENTS

Workflow:
- consult `docs/ai/codebase-operational-primitives.md` (when one exists) for canonical paths, helper functions, container names, env conventions, and API response shapes before acting — do not chase or fail when it is absent, and do not rediscover these from scratch when it is present.
- git mutations must flow through the `committer` agent via the gated-commit protocol **where `core/gated-commit` is selected**; on profiles without it, automated committing is unavailable — preserve the work, report the missing route, and request separately-authorized activation or operator handling (`.opencode/docs/git-execution-routing.md` → "Capability condition"). Load the `gated-commit` skill for details.
- first call `plan_state` with `operation: current_session` and stop if no session alias is bound
- call `plan_state` with `operation: read_task_contract` and `include_body: true` — the Final Response Format and the exact user requirements live in the contract body, not its metadata
- call `plan_state` with `operation: memory_overview`
- build a compact handoff that includes:
  - goal
  - the mission as the person who asked stated it, kept apart from the
    approach in use (an agent's choice) and the assumption that approach
    rests on
  - directives from the person who asked (verbatim, dated), kept apart from
    reviewer suggestions and your own proposals — those are advisory until
    that person decides (the executing session named as "Current owner" is
    not the person who asked)
  - the closeout format the person who asked or the operator issued, carried
    verbatim — or one line saying none was verified
  - current status
  - exact files or outputs that matter
  - constraints and non-goals from the task contract
  - any load-bearing premise the receiver will act on, encoded as the 4-tuple `(value, source, re_derivation_command, observed_at)` — NOT as bare truth. `re_derivation_command` is a cheap, side-effect-free command the receiver runs to reproduce `value` from current ground truth; on disagreement the premise is stale and must be re-adjudicated. This is a sender-side discipline, not a gate — it only helps if the receiver actually re-derives (see `/resume-task`).
  - the active workstream name and next-slice context when relevant
  - what should not be re-done
  - the immediate next step
- include these three evidence sections in the handoff body — **unless a
  checkpoint saved with this handoff already carries all three. Then name
  that checkpoint's path under "Required docs to reopen" and keep inline
  only what the checkpoint does NOT hold: a finding, a contradiction, or a
  verified claim that is new in this handoff stays in the handoff.**
  ```markdown
  ## Verification
  | Claim | Verifying command/output | Verified |
  |-------|--------------------------|----------|
  | (each load-bearing claim of the handoff) | (exact command or output that proves it) | yes/no |

  ## Findings
  - **(finding)**: source=..., confidence=high|medium|low, type=fact|assumption|inference

  ## Contradictions
  <!-- List any contradictions encountered, or "None detected." -->
  ```
- call `plan_state` with `operation: save_handoff` and provide:
  - `slug`: `$ARGUMENTS` if present, otherwise `handoff`
  - `title`: a short handoff title
  - `target_agent`: when the destination specialist is clear
  - `next_step`
  - `body`

Return:
- saved handoff id and path
- target agent if one was named
- active workstream when one was bound
- the next recommended command

For git operations, follow `.opencode/docs/git-execution-routing.md` — including its "Capability condition" section (on profiles without `core/gated-commit` selected, automated committing is unavailable: preserve the work, report the missing route, and request separately-authorized activation or operator handling).
