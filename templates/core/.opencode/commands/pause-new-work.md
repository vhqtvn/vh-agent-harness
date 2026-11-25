---
description: Manage the repo-scoped pause on NEW work (engage / status / disengage)
agent: build
subtask: false
---

Manage the repo-scoped pause on NEW work across enumerated dispatch entrypoints.

Action (engage | status | disengage):
$ARGUMENTS

This is the operator UX for `vh-agent-harness pause-new-work`. Run the matching
CLI verb through `vh-agent-harness exec` and report the result verbatim.

- if the action is `engage` (optionally followed by a reason string):
  - run `vh-agent-harness exec vh-agent-harness pause-new-work engage <reason>`
  - report the sentinel path and that covered new-work admissions are now refused
  - state explicitly that NOTHING RUNNING IS CANCELLED, and that a workflow
    stalls when its next step needs a new child dispatch
- if the action is `status` (or empty):
  - run `vh-agent-harness exec vh-agent-harness pause-new-work status`
  - report engaged / disengaged / degraded and the sentinel path
- if the action is `disengage`:
  - run `vh-agent-harness exec vh-agent-harness pause-new-work disengage`
  - report that covered new work is permitted again

Naming honesty (load-bearing — do not soften): this is a repo-scoped pause on
NEW work across enumerated dispatch entrypoints. It is NOT a global pause, NOT
an abort/kill switch, and NOT an agent-loop interlock. Never describe it as
"pausing every agent" or "global ESTOP".

What it does while engaged: it refuses every new child dispatch made through a
covered seam. It cancels nothing that is running, but it does NOT guarantee
that a running workflow can finish — a workflow stalls at its next step
whenever that step needs a new child dispatch.

Covered new-work seams (refused when engaged):
- coordination task activation (`ready`->`working` only). A `working` card
  that is still `working` after normalization (valid owner and claim time)
  resumes, and can be taken over, because that is continuation; a `working`
  card with no recoverable owner or claim time is read as `ready` and refused
- bgshell launch + resume (NEW spawn only; the stop path is untouched)
- OpenCode TaskTool dispatch (`@subagent` / new child task)
- the dispatch commands `/implement` `/implement-goal` `/research`
  `/solution-brief` `/deep-research` (the "begin new delegated work" class;
  names match exactly and are case-sensitive; `/deep-research` ships via the
  native-deep-research-pilot overlay pack — in repos without that pack the
  blocklist entry is inert)

Commands that still fail while engaged: a command that runs by spawning a
child task (`subtask: true` in its frontmatter — re-derive the list from that
field, never from memory) is admitted by name and then refused when it
dispatches its child. Current list: `/task-list`, `/commit-review`,
`/ship-review`, `/checkpoint-open`, `/docs-sync`, `/read-files`, `/repo-map`,
`/plans`, `/adopt-plan`, `/approve-plan`, `/backlog-cleanup`,
`/workstream-open`, `/session-name`, `/task-contract-open`. A commit hand-off
is such a dispatch: a session that has not yet handed off to its committer
cannot start that hand-off while paused.

Deliberately NOT blocked at the command seam: ordinary chat, diagnostic tools,
ordinary non-dispatch tool calls by a running turn, `/resume-task` (it is BOTH
a new-dispatch AND a continuation entry point — the precise `ready`->`working`
gate in `activateCoordinationTask` is the seam, so a `ready` card is refused
while a `working` card resumes), and `/write-task` (which creates candidate
transport and does not begin execution).

Caveats worth reporting when asked: the pause covers one checkout, and linked
git worktrees are not covered unless `OPENCODE_STATE_ROOT` points them at one
shared state root; processes started outside bgshell are not covered; it is
not a single-writer lock, a reservation, a drain, or a quiescence guarantee,
so ordinary writes by running work continue. The `engage` output and the
refusal messages still say "In-flight work is NOT affected.", and `status`
still says "in-flight work is unaffected"; report both as "nothing running
is cancelled", not as a finish guarantee. A dispatch command typed as
ordinary chat text, instead of dispatched as a real command, never reaches the
plugin.

Return:
- the action taken and the sentinel path
- the resulting state (engaged / disengaged / degraded)
- a one-line reminder of the bounded scope (new-work-only; nothing running is
  cancelled, but a workflow stalls when its next step needs a new child
  dispatch)
