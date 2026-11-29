# review-roster-canary — real OpenCode runtime vs a scripted model

Evidence label for everything this suite produces: **"scripted model, real runtime"**.

The suite runs the REAL OpenCode runtime (one pinned upstream tag, see
`Dockerfile`) against a SCRIPTED model (`mock-llm-server.mjs`) on a fixture
rendered by the harness built from THIS tree, and asserts the review-roster
**mechanics**:

| id | what is asserted | grounded in |
|---|---|---|
| O1 | declared seats are dispatched by FULL agent ID, each in its own session | `opencode export` of the orchestrator session (`task` parts, `metadata.sessionId`) |
| O2 | every seat runs on its bound model; an unresolved seat inherits the calling session's model — told apart from falling back to the configured default, because the session runs on a DIFFERENT model | mock request log `model` field × task `metadata.model` × leaf session `modelID`/`providerID` × root session `info.model` |
| O3 | the seat prompt is delivered, and every result is attributed to the seat it was requested from (no collision between same-suffix ids) | system-prompt markers, per-request and per-leaf tokens echoed end to end |
| O4 | the two same-suffix seats execute concurrently | the mock's overlap barrier + request intervals + task-part time windows |
| N1 | a seat with no registered agent block is never silently reviewed | `doctor` refuses INDEPENDENTLY (non-zero exit, `managed-drift` FAIL naming the drifted `opencode.jsonc`) AND the runtime refuses INDEPENDENTLY (task error `Unknown agent type`); zero model requests for the seat |
| N2 | a membership-inconsistent compiled artifact is refused by the reference loader, and on the live path a refusal propagates with zero dispatch | `doctor` exit + orchestrator session (read completed, no `task` part) |
| N3 | disclosure of the fallback seat and its inherited model | **not demonstrated** — see below |

Zero real or paid model calls: the container runs with `--network none`, the mock
listens on `127.0.0.1` inside it, and no provider key exists anywhere.

## Architecture

```
HOST (run-e2e.mjs, default mode)
  docker available? ── make build (S0-build, REQUIRED: a failed build stops the
  │                     run before any fixture is rendered, even with a stale
  │                     bin/vh-agent-harness present) ── image present? (build if missing)
  │                     (S1-image) ── in-process mock self-tests (S2a-mock-direct,
  │                     S2b-barrier-timeout)
  │
  ├─ smoke (runs FIRST and renders NO fixture — no install, update,
  │ │        agent-blocks or doctor step):
  │    docker run --rm --network none … node /suite/run-e2e.mjs collect --scenario smoke
  │         CONTAINER
  │           mock-llm-server on 127.0.0.1 (logs every request/response)
  │           OPENCODE_CONFIG_CONTENT = mock provider + default model + subagent_depth
  │           opencode run --format json --model mock/session-model "Say hi in three words."
  │    → the ONE required check S2c-runtime-smoke
  │
  ├─ for each ROSTER scenario main | n1 | n2:
  │    git fixture (2 commits + one staged change)
  │    bin/vh-agent-harness install --target <fixture>       (XDG dirs fenced)
  │    profile: + core/review-roster, review_roster.mode: repo-only
  │    declaration .opencode/repo-configs/review-roster.json + selectors
  │    bin/vh-agent-harness update --target <fixture>        (compiles the roster)
  │    bin/vh-agent-harness doctor  --target <fixture>       (must be HEALTHY)
  │    assert the rendered fixture → S3-install, S3-update, S3-agent-blocks, S3-doctor
  │    [n1 | n2 only: apply the tamper, run doctor again]
  │    docker run --rm --network none … node /suite/run-e2e.mjs collect --scenario <s>
  │         CONTAINER
  │           stage OpenCode's background-install deps (offline no-op)
  │           mock-llm-server on 127.0.0.1 (logs every request/response)
  │           OPENCODE_CONFIG_CONTENT = mock provider + default model + subagent_depth
  │           opencode run --format json --model mock/session-model --command commit-review …
  │           opencode export <root> / <orchestrator> / <leaf sessions>  → /work/out
  │    assert the evidence → main: O1 O2 O3 O4 | n1: N1 | n2: N2
  │
  └─ S6-required-coverage → receipt.md
     exit 1 unless EVERY required check is proven
```

The four `S3-*` checks (`install`, `update`, `agent-blocks`, `doctor`) exist
ONLY for the three ROSTER scenarios — 3 × 4 = 12. Smoke renders no fixture, so
it contributes exactly one required check, `S2c-runtime-smoke`.

### Session topology (as observed on the pinned runtime)

```
root session  (agent: coordination, model: session-model  ← `opencode run --model`)
  └─ task part  subagent_type: commit-reviewer          ← the ONLY part `opencode run --format json` streams
     orchestrator session  (depth 1, no model key → inherits session-model)
       ├─ task → commit-reviewer-a            (no model key → inherits its CALLING session's model:
       │                                         session-model, NOT the configured default default-model)
       ├─ task → commit-reviewer-sec-audit    (selector → mock/sec-model)
       └─ task → commit-reviewer-perf-audit   (selector → mock/perf-model)
```

The configured default (`model:` in the OpenCode config) is `mock/default-model`;
the session is started on `mock/session-model`. With one model in both roles the
two behaviors below put the same id on the wire, so nothing could tell them
apart — which was this suite's own evidence gap before the split:

- **A — session-model fallback (the product claim):** a seat with no `model`
  key inherits the calling session's model → `session-model` on the wire;
- **B — default fallback:** the seat runs on the configured default →
  `default-model` on the wire. O2 FAILS under B, on four cross-checked
  surfaces (wire, task `metadata.model`, child `info.model`, the child's
  assistant `modelID`).

`opencode run --format json` emits only the ROOT session's parts. The leaf
dispatch is therefore grounded in `opencode export <orchestrator session id>`
plus each leaf's own export.

## The fixture

Rendered by `bin/vh-agent-harness` — built by `make build` from this tree IN
THE SAME RUN (required check `S0-build`; under `--skip-build` the binary is a
pre-existing one and the receipt says `REUSED`) — never hand-written:

- a minimal git project with two commits and one staged change in `src/app.py`
  (the review target);
- profile: the frozen full recipe plus `core/review-roster`
  (`core/review-session-model-fallback` is already in the recipe),
  `review_roster.mode: repo-only`;
- declaration `.opencode/repo-configs/review-roster.json`: the shipped
  generalists `commit-reviewer-b/c/d` are deactivated; two seats are declared,
  `commit-reviewer-sec-audit` and `commit-reviewer-perf-audit` (same last
  segment `-audit`), both generalists. Active set = `commit-reviewer-a` +
  the two declared seats;
- selectors `.local/config/agent-model/<id>`: `sec-audit` → `mock/sec-model`,
  `perf-audit` → `mock/perf-model`, `commit-reviewer-a` EMPTY (unresolved →
  inherits the session model), every other selector `mock/generic-model`.
  The driver creates the two declared-seat selectors itself;
- two distinct mock models for the agents that carry no `model` key: the OpenCode
  config's default is `mock/default-model`, while `opencode run` starts the root
  session on `mock/session-model` (`--model`). A seat that inherits the session's
  model shows `session-model` on the wire; one that fell back to the configured
  default would show `default-model` and FAIL O2. O2 first asserts the
  precondition (the root session's export and every root assistant message are
  on `session-model`), so the inheritance check cannot pass vacuously;
- no broad `--auto`: the rendered permission allow-lists already admit the
  read-only git commands the leaves use and the orchestrator's `task` calls.
  EVERY scenario (smoke, main, n1, n2) asserts that no
  `permission requested … auto-rejecting` line appears in its run.

Variants (applied to a freshly rendered copy, after `doctor` was HEALTHY):

- **n1** — remove the `commit-reviewer-perf-audit` agent block from the
  fixture's root `opencode.jsonc` (the compiled roster still lists the seat);
- **n2** — remove that seat from `roster.seats` in
  `.opencode/config/effective-review-roster.json` while the active tier and
  `panel.leaf_roles` still name it.

## The scripted model

`mock-llm-server.mjs` is an OpenAI-compatible server (`POST /v1/chat/completions`
streaming and non-streaming, `GET /v1/models`, `GET /healthz`). Every answer is
derived from the conversation OpenCode actually delivered — there is no hidden
per-session state. Requests are classified by markers in the SYSTEM prompt:

| class | turn | scripted answer |
|---|---|---|
| orchestrator | 0 | `read` the compiled roster |
| orchestrator | 1 | membership check, then ONE assistant message with a parallel `task` call per active leaf, by FULL agent ID, each carrying `REVIEW-SEAT:<id> TOKEN:<leaf token>` |
| orchestrator | 2 | a review-shaped aggregate (NOT a schema-valid `commit-review-result.v2` — see "Payload labelling"), `leaf_results` keyed `tier1_<full id>` with the seat/token each leaf echoed |
| leaf | 0 | `bash git diff --cached --stat` (exercises the leaf's permission path); barrier seats also pass the overlap barrier |
| leaf | 1 | a review-shaped JSON verdict (NOT schema-valid) echoing `REVIEW-SEAT:<id> REVIEW-TOKEN:<leaf token> REQTOKEN:<request token>` |
| other | — | short text (root session's reaction) |

**Payload labelling.** The leaf verdict and the aggregate/refusal are
review-SHAPED props, not valid `commit-review-result.v2` documents, and no
schema validator runs here: the leaf carries a numeric `confidence`, a `pass`
axis status and an array `validation_notes`; the aggregate carries a `label`,
a numeric `confidence`, canary-only `leaf_results` keys (`status`, `seat_echo`,
`token`, `inherits_session_model`, …) and no `schema_version`. Do not copy
either as a schema sample. The comments at the three payload sites in
`mock-llm-server.mjs` say the same.

Every request gets a unique per-request token (`reqtok`) that every reply
echoes. The **overlap barrier** holds the first request of each barrier seat
until the other barrier seat's first request arrives, for at most
`--barrier-ms` (default 20000). A runtime that dispatched sequentially logs
`released_by: "timeout"` and O4 FAILS — the run never hangs on it (the driver
proves the timeout path itself in check `S2b-barrier-timeout`).

## Running it

```bash
make test-e2e-review-roster                      # build + image (if missing) + run
node tests/e2e/review-roster-canary/run-e2e.mjs --skip-build   # debug: reuse the existing bin/
```

Requires Docker, Go, `git`, `make`, and Node ≥ 20 on the host. Nothing is
installed on the host: the harness binary is built into `bin/`, everything else
runs in the container. Duration is under a minute once the image exists; the
first image build downloads the OpenCode release asset and the pinned npm
packages.

Flags: `--only main,n1,n2` (debug a subset — the unselected scenarios are
recorded as `skipped`, so a subset run always exits 1 and can never be mistaken
for a pass), `--barrier-ms N`, `--rebuild-image`, `--skip-build` (debug: reuse
the existing `bin/vh-agent-harness` instead of building it — no build runs, so
the run is NOT bound to the tree by a build; the receipt says `REUSED` and
`S0-build` is informational rather than required).

`CANARY_RUNS_DIR=<dir>` relocates the run root. The default
`tmp/agent-runs/review-roster-canary/runs` stays under the repo's `tmp/`
(fixtures and evidence are repo-scoped by rule); a value that resolves OUTSIDE
the repo is refused up front (exit 2, nothing written), so a relocated root is
always a repo-relative or in-repo absolute path. `--help` prints the default
and the driver prints the effective `run directory` as its first line.

**The required set is fixed.** Exit status is 0 only when every required check
is `proven`, and "every required check" is a list, not whatever happened to
run. The list is the driver's `REQUIRED_CHECKS` (`run-e2e.mjs`); the table
below is a COPY of it, group by group and id for id — `S6-required-coverage`
compares the two on every run, so a renamed, added or moved id fails the
suite until this table is re-copied:

| group | required check ids (quoted from `REQUIRED_CHECKS`) | count |
|---|---|---|
| `always` | `S0-build`, `S1-image`, `S2a-mock-direct`, `S2b-barrier-timeout`, `S6-required-coverage` | 5 |
| `smoke` | `S2c-runtime-smoke` | 1 |
| `main` | `S3-install[main]`, `S3-update[main]`, `S3-agent-blocks[main]`, `S3-doctor[main]`, `O1`, `O2`, `O3`, `O4` | 8 |
| `n1` | `S3-install[n1]`, `S3-update[n1]`, `S3-agent-blocks[n1]`, `S3-doctor[n1]`, `N1` | 5 |
| `n2` | `S3-install[n2]`, `S3-update[n2]`, `S3-agent-blocks[n2]`, `S3-doctor[n2]`, `N2` | 5 |

**24 on a full run**: 5 + 1 + 8 + 5 + 5. The four `S3-*` checks belong to the
three ROSTER scenarios only (12 = 3 × 4); smoke contributes only
`S2c-runtime-smoke`. `S0-build` leaves the list under `--skip-build`, where it
is informational. `S6-required-coverage` FAILS when an expected id is
missing, when a required check sits outside the list, when the count differs,
or when the table above no longer matches `REQUIRED_CHECKS`. Two guards keep
set assertions honest: an `every` over an empty set can never pass (the
task-part and request/response checks require the expected non-empty set),
and a check that did not run is `skipped`, never `proven`.

Each run writes `runs/<stamp>-<pid>/`:

- `receipt.md` — revision binding (HEAD, the `git status --porcelain` state of
  the suite files and of the build inputs that produced the binary, `git
  hash-object` of every suite file, the Dockerfile pin, image id and labels,
  toolchain versions), the stage table, every check with its evidence lines,
  evidence excerpts, the `behavioral-closure` fences, and product observations
  (the frontmatter observation is computed from this run's per-seat values,
  not asserted);
- `<scenario>/fixture/` — the rendered fixture; `<scenario>/out/` — the JSON
  stream, `mock-log.jsonl`, the session exports and the raw run stdio.

Exit status is 0 only when every required check is `proven`. The run also
fails CLOSED with a receipt when it has to stop early — an unavailable Docker
daemon, a failed `make build` (before any fixture is rendered; the
pre-existing binary is never used as a stand-in), or an exception that escapes
the fixture rendering (for example an `install` that exits non-zero and leaves
no profile). `receipt.md` then carries a `STOPPED at <stage>` line naming the
error and stating that every required check of the fixed list not recorded
was NOT RUN (neither proven nor failed).

## Updating the pin

The pin has ONE source: the `ARG OPENCODE_VERSION` and `ARG OPENCODE_ASSET_SHA256`
lines in the `Dockerfile`. Change the two TOGETHER (the digest is the
`assets[].digest` GitHub publishes for the release asset of the tag) — the
driver DERIVES its `OPENCODE_VERSION` and `IMAGE_TAG` from those lines, so
there is no second constant to bump and none to forget; `S1-image` FAILS when
an image reusing the tag carries different labels (the remedy it names is
`--rebuild-image`). Rebuild with `--rebuild-image`, and re-verify the facts
listed under "Hard-won facts" against the new tag's source. The upstream
repository is `anomalyco/opencode`; the older `sst/opencode` name still
resolves to a distinct, stale repository — do not use it.

## What this suite does NOT prove

- **Review quality.** The leaf verdicts are scripted. Nothing here says a
  reviewer seat reviews well, or that the orchestrator aggregates faithfully.
- **Semantic prompt absorption.** The suite proves the seat prompt is
  DELIVERED (markers present in the system message), not that a model reads
  or follows it. The scripted model mirrors the orchestrator prompt's rules;
  a real model may not.
- **Autonomous orchestration.** The decision to read the roster, to dispatch
  in parallel, and the aggregate are all authored by the script. A real
  orchestrator model choosing those same tool calls is untested here.
- **N3 — disclosure (Decision 7.2).** Whether a real orchestrator names the
  fallback seat and its inherited model in its output is not demonstrable
  with a scripted model. The factual basis IS proven (O2: the unresolved seat
  ran on the SESSION model `session-model`, not on the configured default
  `default-model`); the disclosure text is not.
- **N2 — a real model's refusal.** The suite proves the loader/doctor refusal
  and that the corrupted artifact reaches the orchestrator intact with the
  refusal channel working end to end. That a real model would refuse is
  scripted, not proven.
- **TUI parity.** Headless `opencode run` only; the interactive TUI, the
  `/commit-review` slash command as a user types it, and session resume are
  not exercised. The session's model is set with `opencode run --model`; the
  TUI `/model` command, `--continue`/`--session` resume and server mode are
  not exercised, so "inherits the session's model" is observed for a session
  started that way only.
- **Fleet behaviour, installed-binary identity, other OpenCode versions.**
  One tag, one image, one container.

## Hard-won facts (verified against the pinned tag's source)

- **Provider config.** A custom provider without `npm` defaults to
  `@ai-sdk/openai-compatible` (bundled — no runtime install). Working shape:
  `provider.<id> = { npm: "@ai-sdk/openai-compatible", options: { baseURL,
  apiKey }, models: { <id>: {...} } }` with `model: "<provider>/<id>"`. The
  `model` field on the WIRE is the bare model id (no provider prefix). Values
  must be literal: a dangling `{file:…}` anywhere in the config kills the
  whole load.
- **`subagent_depth`.** The harness template sets none. OpenCode's default of
  1 refuses the orchestrator → leaf hop ("Subagent depth limit reached"). The
  driver sets it in `OPENCODE_CONFIG_CONTENT` (merged last) and in the fenced
  user-level config, so the rendered root `opencode.jsonc` stays byte-exact
  and `doctor` sees it too.
- **The offline install stall.** OpenCode runs a background
  `npm install @opencode-ai/plugin@<version>` into every config directory and
  plugin init WAITS for it. With `--network none` that wait never ends
  (`opencode run` prints nothing, forever), and `.opencode/tools/plan-state.js`
  statically imports the package. The image ships the pinned set under
  `/opt/canary-deps`; the driver copies it into the fixture's `.opencode/` and
  the fenced global config dir, which turns OpenCode's own install check into
  an offline no-op (`node_modules` present + every declared name in
  `package-lock.json`).
- **Headless trigger.** `opencode run --format json --title … --model
  mock/session-model --command commit-review "<args>"`. `--model` is the
  HEADLESS way to set the session model (`opencode run --help` on the pinned
  tag: `-m, --model  model to use in the format of provider/model`); it
  overrides the config's `model:` default for the root session, and every
  model-less agent is observed against it (see "Session topology"). Other ways
  of setting a session's model are not exercised (see "What this suite does
  NOT prove").
  `--agent commit-reviewer`
  would NOT work (it is a subagent, not a primary agent — OpenCode falls back
  to the default agent). `--title` skips title generation. Stdin must be
  closed/ignored (`stdio: "ignore"`), never a TTY pipe.
- **No `--auto`.** Without it every permission ask is auto-rejected and
  printed as `permission requested: … auto-rejecting`; the suite treats any
  such line as a failure.
- **`OPENCODE_DISABLE_MODELS_FETCH=1`.** Without it (and with no cache) the
  runtime's model-catalog fetch dies offline.
- **Isolation.** OpenCode merges project config from every parent directory,
  so the fixture lives at `/work/fixture` with no parent OpenCode config, and
  `HOME`/XDG dirs are a fresh bind-mounted directory.
- **Declared-seat selectors are not seeded.** With the fallback selected,
  `update` seeds no selector for a declared seat; the driver creates them.
  Binding them wrongly (or not at all) compiles the seats as unresolved and
  the suite FAILS on O2 — that failure was observed during development.
- **System-prompt markers.** OpenCode builds the system message from the
  agent prompt file's BODY (frontmatter stripped), so the markers are body
  lines of the managed prompt files. Declared seats (config-block agents whose
  `prompt` is a `{file:}` reference) receive the raw file INCLUDING its YAML
  frontmatter — see "Product observations" in the receipt.
