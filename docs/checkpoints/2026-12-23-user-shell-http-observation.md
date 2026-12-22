# Checkpoint — user-shell HTTP path: observation and known limits (2026-12-23)

**Status: observation only.** No decision and no code, permission, charter or
loader change is recorded here. The owner's slice-6 directive keeps this as a note
of one slice-5 observation and its known limits; the experiment was not widened.

## Observation (measured once — slice 5, task 4, 2026-12-22 08:57–09:00Z)

- Runtime: OpenCode 1.19.6, `opencode serve --hostname 127.0.0.1 --print-logs
  --log-level DEBUG`, one private process per variant, isolated `XDG_*_HOME` and
  `OPENCODE_CONFIG_DIR`; cwd a private copy of the rendered harness. The run
  artifacts do not record the checked-out revision; `506fd3b` is the last commit
  before the run on the current branch (committed 2026-12-22T08:46:07Z; the
  earliest recorded variant `started` value is 08:57:34Z).
- Route: `POST /session/{sessionID}/shell` (`operationId: session.shell`, "Run
  shell command"), body `{"agent": "build", "command": "<command>"}`. The session
  transcript labels the result "The following tool was executed by the user" and
  stores a `bash` tool part.
- Commands: `vh-agent-harness git status` — a command that shell-guard's
  `tool.execute.before` hook denies — and `whoami`, which the build permission
  table asks for.

| Variant (hook state in the copy) | user-shell `vh-agent-harness git status` | user-shell `whoami` | the same `git status` as a model bash tool call | permission events |
|---|---|---|---|---|
| `intact` — hook live, control | HTTP 200, tool part `completed`, command RAN | HTTP 200, `completed`, RAN | `status: error`, shell-guard's denial text | 0 |
| `no-core` — plugin import fails | HTTP 200, `completed`, RAN | HTTP 200, `completed`, RAN | `completed` | 0 |
| `missing` — plugin file not loaded | HTTP 200, `completed`, RAN | HTTP 200, `completed`, RAN | `completed` | 0 |
| `silent` — plugin loads, registers no hook | HTTP 200, `completed`, RAN | HTTP 200, `completed`, RAN | `completed` | 0 |

In the `intact` process the hook was demonstrably live — the model-initiated call
of the same command was denied with "Git commands must be run directly, not
through vh-agent-harness" — and the user-shell call still executed it.

- Captured output of the user-shell `git status`, the same in all four variants:
  `(eval):201: unmatched '` and then the binary's `Error: unknown command "git"`.
  The command ran. Which shell executed it and where the first line comes from was
  not investigated.

## What the observation supports, and what it does not

- Supports: in the sampled requests, shell-guard's live hook did not stop
  `POST /session/{id}/shell` — the must-deny command completed in the hook-live
  control as well, and no permission event was recorded (one process per variant).
  Whether the hook was invoked on that path was not traced.
- Inference, not observed: "the permission table was not consulted". What was
  measured is a `completed` tool part and zero permission events on the event
  stream; how the route decides internally was not examined.
- Not claimed: anything about a person typing `!command` at the TUI. Only the HTTP
  route was driven.

## Known limits (not measured)

- Only OpenCode 1.19.6; only agent `build` with model `opencode/big-pickle`; one
  run per cell (n = 1), no repetition.
- Only the two commands above: no destructive command, no other agent.
- Whether the TUI's `!` command uses the same server code path.
- Authentication and exposure: the probe server ran without a server password
  (line 1 of each variant's `server.log`: "Warning: OPENCODE_SERVER_PASSWORD is not
  set; server is unsecured.") and accepted the probe's credential-less requests on
  `http://127.0.0.1:<port>` (started with `--hostname 127.0.0.1`). A server with
  authentication configured, other clients, and exposure beyond localhost were not
  measured.
- What HTTP can report about plugins: the published API list of the probe servers
  (162 paths, each `record.json` → `api_paths`) contains `/command` but no plugin
  route and no `/permission/{id}`. The slice-5 report further states that `GET
  /plugin`, `/permission/{id}` and `/command` returned the web UI's HTML fallback
  (HTTP 200), correcting slice 4's reading of "`/plugin` route status 200"; no raw
  capture of those three responses is retained, so that part rests on the report.
  Routes beyond the published list were not determined.
- Isolation limits of the probe: the copy sat under the real repository's `tmp/`,
  so the session's git root was the real repository (in `no-core` the model read
  the real `AGENTS.md` and `docs/ai/shell-execution.md`); the process still probed
  HOME-based `~/.opencode/` and read `~/.claude/skills` metadata; the probe recorded
  zero matches for its run-ID pattern (` run=<id> message=`) in the owner's OpenCode
  log in all four variants (a pattern count, not a search for every line carrying
  the id; that log is also written by the owner's live session).
- Harness side: `doctor` reported HEALTHY in all four copies; it inspects files
  and sent nothing on this route. No harness check for it is designed or planned
  by this note.

## Disposition

Observed in OpenCode 1.19.6 with the harness files intact. Whether it is intended
("executed by the user" at a TUI) or a gap, how it should be classified (OpenCode
behavior or something the harness should answer), and any change are owner
decisions. Nothing in this note changes what an operator or a harness check does
today.

## Provenance

- Source: `tmp/agent-runs/agent-capability-slice-5/TASK4-hook-loss.md` (gitignored
  run artifact, section "Side finding") with `task4/AB_TABLE.json`,
  `task4/<variant>/record.json` and the probe script `scripts/s4_hook_probe.py`.
  This file is the durable carrier of that observation; nothing was re-measured.
- sha256 of the shell-guard plugin file in each copy — `shell-guard.js` in
  `intact` and `no-core`, `shell-guard.js.disabled` (the renamed, unloaded file) in
  `missing`: `4fd7a035e7471bf6f32b94ebaf044c69679ad5ca4258269594b5558e555734e8`;
  `shell-guard.js` in the `silent` copy (`server()` returns `{}`):
  `129ae2ad8abf0b10d375c77c2f087148f1c44fe1789832679de9959f2b49bb4d`.
