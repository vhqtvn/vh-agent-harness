# Stream-stall recovery — `provider.<id>.options.chunkTimeout`

> opencode ships a byte-level inter-chunk timeout that detects half-open provider
> streams and triggers native automatic retry. It is set per provider, and
> upstream's default is version-dependent: **v1.18.5 has it off** unless set,
> while **v1.19.6 applies a 300000 ms (5 min) default** on its SDK fetch path
> when the option is unset, and accepts `false` to disable it. The core
> `chunk-timeout-backstop` plugin fills a 300000 ms default in for every
> provider that has an entry under `provider` in the opencode config and
> omits `chunkTimeout` (see "What it does NOT cover" for what that plugin
> does and does not do). This is the operator-side recovery for the
> zero-token stream-stall failure class.

This is a domain-free core doc. `chunkTimeout` is an opencode setting, not a
harness- or vendor-specific one, so it ships to all consuming repos. Use the
`<provider-id>` placeholder below — do NOT hardcode a provider id here, and do
NOT seed a value in any `opencode.jsonc` template (provider ids are
deployment-specific; that would violate the domain-free-core rule).

Upstream's default, by version. **v1.18.5 has `chunkTimeout` off** unless it is
set: the SDK fetch wrapper reads the option as given and arms the timer only
for a positive number (`packages/opencode/src/provider/provider.ts:1733`,
`:1741`), and the config schema lists it as optional with no default
(`packages/core/src/v1/config/provider.ts:111-114`). **v1.19.6 applies a
300000 ms default** on that wrapper (`timeoutFetch`,
`packages/opencode/src/provider/provider.ts:98`, wired at `:1852`), and its
schema documents that default with `false` as the off switch
(`packages/core/src/v1/config/provider.ts:133-141`). A second fetch wrapper in
`packages/core/src/aisdk.ts:83-89` applies no default; which requests use it
was not traced.

## What it does

`provider.<id>.options.chunkTimeout` is a byte-level inter-chunk timeout. When
set, each `reader.read()` in the SSE response stream races a
`setTimeout(chunkTimeout)`; if no bytes arrive within the window the request is
aborted (the fetch controller is aborted and the reader cancelled) and a
`ResponseStreamError("SSE read timed out")` is raised.

That error maps to a retryable `APIError`, which opencode's native retry policy
picks up:

```
chunkTimeout trips on zero-byte stall
  → ResponseStreamError (provider.ts wrapSSE)
  → retryable APIError{isRetryable: true} (message-v2.ts)
  → Effect.retry(SessionRetry.policy(...)) (processor.ts)
  → exponential backoff 2s × 2^n, capped at 30s (retry.ts)
  → session status {type:"retry", next} bus-visible (processor.ts)
```

Both detection AND retry are upstream-native code paths. No harness plugin is
required for the covered failure class.

**How the parent unblocks (transient case).** The parent task-await resolves on
child JOB COMPLETION (`Deferred.await(job.done)`, `background-job.ts:296`), NOT
on retry-status bus publication. So chunkTimeout + native retry unblocks the
parent in the transient case: stall → trip → retry → retry succeeds → turn
completes → child job completes → `job.done` resolves → parent unblocks. The
`{type:"retry", next}` status is bus-visible (useful for observability) but does
not itself drive the unblock.

**Looping case is NOT covered by chunkTimeout alone.** If retry never succeeds
(too-low chunkTimeout + a prompt huge enough to keep failing the time-to-first-
chunk window), the child's turn never completes successfully. What happens next
depends on the opencode version:

- **v1.18.5 — no retry ceiling.** The step keeps retrying and the child never
  completes, and a parent wait that passes no timeout stays blocked on
  `job.done` — the same timeout-less await that produced the original field
  hang (`packages/core/src/background-job.ts:296`; a retry policy with no
  attempt ceiling at `packages/opencode/src/session/retry.ts:176-199`).
- **v1.19.6 — retry ceiling.** The step stops once the ceiling is spent: the
  error is recorded on the assistant message and the step returns `stop`
  (`packages/opencode/src/session/processor.ts:674-694`), which ends the
  session loop (`packages/opencode/src/session/prompt.ts:1319`, `:1334`).
  What the parent observes at v1.19.6 was NOT traced.

Either way this is the separate parked task-await-timeout gap (see the
disposition checkpoint), NOT covered by chunkTimeout. This is why the
recommended value is minutes-scale.

Upstream doc: "Timeout in milliseconds between streamed response chunks. If no
chunk arrives within this window, the request is aborted."

## Recommended value

**300000 ms (5 min).**

Rationale:

- `chunkTimeout` is **byte-level**: provider SSE keepalive comments/pings RESET
  the timer, so it only trips on genuine zero-byte stalls.
- Reasoning models legitimately go 60 s+ between visible deltas.
- Therefore a minutes-scale value has near-zero false-positive risk while
  bounding worst-case stall from hours to ~5 min + backoff.

## TTFT + retry-ceiling caveat (important — read this)

`chunkTimeout` bounds **time-to-first-body-chunk** (≈ time-to-first-token for
SSE providers) and all inter-chunk gaps thereafter. The timer starts at the
first body-read AFTER response headers (created inside `ReadableStream.pull()`
at `provider.ts:45-53`); `fetchFn(...)` is awaited (headers received) before
`wrapSSE` is called (`provider.ts:1755-1762`). The request-dispatch-to-headers
gap is bounded by the SEPARATE `headerTimeout` — an optional,
provider-configurable pre-header bound that the OpenAI integration defaults to
300000ms (`OPENAI_HEADER_TIMEOUT_DEFAULT` at `provider.ts:35`, wired at `:208`
and `:1742-1743` — all v1.18.5 lines); other integrations (e.g. `meta`, `xai`)
do not default it there (`config/provider.ts:102-110`). In v1.19.6,
`timeoutFetch` itself defaults `headerTimeout` to 300000 ms for every provider
it wraps unless set to `false` (`packages/opencode/src/provider/provider.ts:99`,
`:106`). Whether opencode's retry policy
(`packages/opencode/src/session/retry.ts`) has an attempt ceiling is
**version-dependent**. **v1.18.5 has no ceiling** — inside `policy()` the
only exit is the error ceasing to be retryable (`retry.ts:176-199`).
**v1.19.6 stops after five retries** — `RETRY_MAX_RETRIES = 5` (`retry.ts:31`),
enforced at `retry.ts:193` — so a step gets the initial attempt plus at most
five retries. (This doc previously described retries as unbounded without
naming a version; that was true for v1.18.5 and is outdated for v1.19.6.)

The ceiling applies to the retry that wraps one step's provider request
(`packages/opencode/src/session/processor.ts:674-689`); it is not a bound on
compaction recovery. A **classified context-overflow error is never retried on
either version** (`retry.ts:85-87` in v1.19.6; `:68-70` in v1.18.5) — it goes
to compaction recovery instead, as described under "Output allowance versus
the context-overflow budget" below.

So **do NOT set this to seconds-scale**. A too-low value (e.g. 30 s) combined
with a prompt large enough to consistently fail to emit a first body chunk
within the window makes every attempt fail the same way: each trip is
retryable, and each backoff wait is capped at 30 s — that abort is classified
with no response headers, so the delay takes its no-headers path (error shape
at `packages/opencode/src/session/message-v2.ts:743-753`, v1.18.5 `:665-675`;
delay path at `packages/opencode/src/session/retry.ts:77`, v1.18.5 `:65`). On
v1.18.5 that **loops indefinitely**. On v1.19.6 the ceiling bounds the loop —
the initial attempt plus at most five retries — and the step then ends with an
error instead of recovering, so the turn still fails. The minutes-scale value
recommended above keeps clear of this on both versions; a seconds-scale one
does not.

## What it does NOT cover

`chunkTimeout` does not cover:

- A **keepalive-fed stall** — a "server pings but never emits tokens" failure.
  SSE keepalive comments/pings reset the byte-level timer, so the stall evades
  detection.
- **Non-SSE / WebSocket transport paths** — the timer is wired into the SSE
  read loop only.
- A **fully wedged opencode process** — the timer runs inside the opencode
  server process; if the process itself is wedged, no in-process timer can fire.

For these classes, a watchdog plugin is the backstop. One leg is **shipped**:
the core `chunk-timeout-backstop` plugin
(`templates/core/.opencode/plugins/chunk-timeout-backstop.js`, rendered into
every adopter repo as `.opencode/plugins/chunk-timeout-backstop.js`). In the
`config` hook it sets `chunkTimeout` to 300000 ms for every provider that has
an entry under `provider` in the opencode config and whose
`options.chunkTimeout` is strictly `undefined`; every explicit value —
including the disable forms 0, false and null — is left alone, and `config`
is its only hook. It arms the timer; it does not watch for stalls, abort, or
re-dispatch. Upstream supplies that same 300000 ms default on v1.19.6's SDK
fetch wrapper but nowhere in v1.18.5, so the injection duplicates a default on
the former and is the only default on the latter. The
other leg is **not shipped**: the event-hook abort and re-dispatch for
keepalive-fed stalls. It is parked behind a named trigger
(a keepalive-alive-but-dead stall observed anywhere in the fleet, a retry-loop
incident, or a second consumer stall report of any class). See the disposition
checkpoint for the parked-items list. The shipped leg is stated from the
plugin's source; its effect at request time was not re-verified for this doc.

- **The backstop's reach.** The plugin visits only the providers that have an
  entry under `provider` in the opencode config: it returns without touching
  anything when that map is absent, and otherwise iterates only its keys
  (`templates/core/.opencode/plugins/chunk-timeout-backstop.js:85-89`). A
  provider with no entry there gets nothing from the backstop. That is
  possible because `provider` is itself an optional part of the opencode
  config (`packages/core/src/v1/config/config.ts:110-111`). List the provider
  under `provider`, or set `chunkTimeout` explicitly as shown under "Where to
  set it", before relying on the backstop for it.

## Where to set it

`provider.<id>.options.chunkTimeout`, in either:

- the project `opencode.jsonc` (per-provider under `provider.<id>.options`), or
- the user-global config at `~/.config/opencode/opencode.json`.

Example (domain-free — substitute your provider id):

```jsonc
{
  "provider": {
    "<provider-id>": {
      "options": {
        "chunkTimeout": 300000
      }
    }
  }
}
```

## Output allowance versus the context-overflow budget

The plugin of the overlay pack that carries the output-token cap — no longer
core — raises the output allowance (`maxOutputTokens`) that opencode puts on
the provider request, for a model matched by the plugin's rule table. That
pack's README gives the pack's name, the matching rule, the assigned value and
the opt-out file. The core file `.opencode/plugins/maxoutputtokens.js` is an
inert compatibility shim: it keeps the loader shape and never changes a
request. A project opts out through a project-owned opt-out file that is read
on every request, whenever that pack's plugin is installed and loaded — a
rendered copy stays on disk and keeps loading after the pack is deselected,
because selecting the pack controls future rendering, not whether an installed
copy runs. Only a fresh install that never received the plugin, and that has no
preserved legacy policy, has no policy at all. Opted out or policy-free, the
request keeps the allowance core prepared. That value is a **request
parameter**. It is **not** an input to the budget opencode uses to decide that
a conversation has outgrown its context — so a larger allowance does not buy a
larger overflow budget, and a model allowed to emit more per turn can use up
the remaining headroom faster than that budget accounts for.

### Evidence status

The statements in this section rest on three kinds of evidence:

- **Source-level (read and cited).** Each `path:line` was read in opencode
  **v1.19.6** (upstream source at tag `v1.19.6`); a `v1.18.5` line was read in
  a local v1.18.5 source snapshot. A full path such as
  `packages/opencode/src/session/overflow.ts` is relative to the opencode
  repository root. Later citations in this section shorten it: a path that
  starts with a directory (`session/…`, `provider/…`, `effect/…`) is relative
  to `packages/opencode/src/`, a bare file name repeats the last full path,
  and a bare `:line` continues the path just before it. For the behaviours
  this section compares — the overflow budget, the two places it is checked,
  the recovery path for a classified overflow, and the retry ceiling — the
  two versions were read side by side: the first three match, and the retry
  ceiling is the one that differs. This is not a claim that the versions are
  otherwise equivalent.
- **Observed, narrowly.** The only runtime observation is an isolated check of
  opencode v1.19.6 against a mock endpoint: the plugin-assigned value reached
  the wire as the request's output-token limit (32,000 without the plugin; the
  model-declared limit with it; re-observed 2026-12-06 for the overlay-pack
  plugin — with the core shim alone, and with the project opted out, the
  value is 32,000). That check read no v1.19.6 source and
  produced no generation anywhere near the default allowance, let alone the
  overflow budget.
- **Not observed.** Nothing here has been exercised at or near the budget on a
  real provider. A provider's own admission rules for a large requested
  allowance, and the exact shape of its overflow errors, were not verified.
  The behaviour descriptions below are what the source says, not a reproduced
  failure.

### How the budget is computed (source-level)

opencode treats a conversation as overflowed once its token count reaches a
"usable" context size. The size and the comparison both come from
`packages/opencode/src/session/overflow.ts`:

```
outputAllowance = min(model.limit.output, coreOutputMax) || coreOutputMax
coreOutputMax  = 32_000, replaced by OPENCODE_EXPERIMENTAL_OUTPUT_TOKEN_MAX
                 when that flag is a positive integer (not clamped); any other
                 value is ignored and 32_000 stays in force
reserved       = compaction.reserved,          when that is set
               = min(20_000, outputAllowance), otherwise
usable         = limit.input - reserved,        when the model has limit.input
               = context    - outputAllowance,  when it does not
overflow       = tokenCount >= usable
```

Citations (v1.19.6): `overflow.ts:6` (`COMPACTION_BUFFER = 20_000`), `:12-14`
(the reserve), `:15-17` (the two branches), `:29-31` (token count and
comparison); `provider/transform.ts:18` (`OUTPUT_TOKEN_MAX = 32_000`) and
`:1481-1483` (`maxOutputTokens`). v1.18.5 computes the same thing at
`session/overflow.ts:8`, `:14-16`, `:17-19`, `:31-33` and
`provider/transform.ts:18`, `:1395-1397`.

Two properties matter for a plugin that raises the allowance:

- **Without `limit.input`, core subtracts its own output allowance in full and
  ignores `compaction.reserved`.** The model has no declared input limit, so
  the `context - outputAllowance` branch applies; the `reserved` value is
  computed on the line above and never used.
- **The `outputAllowance` in that formula is core's, never a plugin's.** It is
  `maxOutputTokens(model, outputTokenMax)`. `outputTokenMax` is the 32,000
  default unless the runtime flag `OPENCODE_EXPERIMENTAL_OUTPUT_TOKEN_MAX` is
  set to a positive integer; any other value is ignored and the default
  applies, because the parser keeps only an integer greater than zero and
  imposes no upper bound (`packages/opencode/src/effect/runtime-flags.ts:5-9`,
  `:52`). A positive integer replaces the default outright rather than capping
  it. The result is bounded above by the model's declared output limit
  (`provider/transform.ts:1481-1483`; v1.18.5 `:1395-1397`). The
  plugin-assigned `maxOutputTokens` does not reach this function: a plugin
  edits the prepared request through the `chat.params` trigger
  (`packages/opencode/src/session/llm/request.ts:113-131`, core's seed value
  at `:128`; v1.18.5 `:114-132`, seed at `:129`), and the trigger's result is
  returned as the request's `params` (`:184`). The budget code never reads it.

### Where the check runs (source-level)

The overflow check runs at two places, and they do not pass the same allowance:

- **Before each next step** — `session/prompt.ts:1161-1168`, through a wrapper
  that passes the `OPENCODE_EXPERIMENTAL_OUTPUT_TOKEN_MAX` flag
  (`session/compaction.ts:203-213`). When the token usage reported for the
  previous step has reached the usable size, opencode starts an automatic
  compaction.
- **At step finish** — `session/processor.ts:491-496` (for a non-summary
  step), called directly with no flag, so it always uses the 32,000 default or
  a lower declared output limit. When it trips, the step ends in the
  `"compact"` state (`:693`).

(`usable()` has one further caller — the compaction preserve-recent budget at
`session/compaction.ts:115-120` — which also passes no flag. v1.18.5:
`session/prompt.ts:1161-1168`, `session/compaction.ts:168-178`,
`session/processor.ts:477-482`.)

### With `limit.input` set, the reserve applies (source-level)

When the model carries a declared input limit, the usable size becomes
`limit.input - reserved`. The reserve is `compaction.reserved` when the
operator set it, and otherwise `min(20_000, outputAllowance)` — 20,000 tokens
under the default allowance and never more, whatever the flag does to the
allowance, **not** the full output allowance.
`compaction.reserved` is one top-level `compaction` setting, not a per-model
one; the config schema describes it as the token buffer for compaction that
"leaves enough window to avoid overflow during compaction"
(`packages/core/src/v1/config/config.ts:149-168`, `reserved` at `:164-166`).
`limit.input` comes from the model registry, and a user-config value for the
model overrides it. The file is `packages/opencode/src/provider/provider.ts`
in both versions, not a file under `session/`: v1.19.6 `:1335-1339` (registry
limit) and `:1609-1613` (user-config merge, user value wins); v1.18.5
`:1222-1226` and `:1493-1497`.

The asymmetry to remember: setting `compaction.reserved` changes nothing for a
model without `limit.input`, because that branch never reads it.

Reader beware: the comments on the `limit.input` reproduction tests at
`packages/opencode/test/session/compaction.test.ts:455-533` (v1.19.6) say the
reserve is not applied. The source at the same tag does subtract it; this doc
follows the source.

### Worked example (illustrative numbers, not a configuration to copy)

A model declares context 1,000,000 and output 131,072, with no `limit.input`
and no runtime flag set — the same shape as the scratch model in the isolated
check. Every number below is an example number.

| Quantity | Value | How |
|---|---|---|
| Core output allowance | 32,000 | `min(131,072, 32_000)` |
| Usable context, no `limit.input` | 968,000 | 1,000,000 - 32,000 |
| Overflow declared at | 968,000 tokens | count >= usable |

The plugin of the overlay pack that carries the output-token cap (with the
project opted in) raises `maxOutputTokens` to 131,072 on the request. The
budget does not move: still 968,000, because the formula never sees the
plugin's value.
The budget has reserved room for one 32,000-token output, while a turn may now
ask for up to 131,072. On these example numbers a conversation at 900,000
tokens when a step starts is under the budget, yet could stand at 1,031,072
when the step ends — past the declared context. That is arithmetic on the
example, not an observed failure; whether a provider would serve such a
request, and how it would refuse, was not verified.

For contrast, the same numbers on the `limit.input` branch (had the model
declared `limit.input` = 1,000,000): the default reserve would be
`min(20_000, 32_000)` = 20,000, giving 980,000 usable; reserving the full
131,072 allowance would give 868,928. On that branch the buffer comes from
settings. On the no-`limit.input` branch it is tied to core's output
allowance: 32,000 under the default, and larger only where the runtime flag
raises that allowance — which the before-each-step check honours and the
step-finish check does not (see "Where the check runs").

### What happens on overflow (source-level)

- **A classified overflow triggers compaction.** A provider error becomes a
  `ContextOverflowError` only when the runtime parses it as a context overflow
  (`session/message-v2.ts:754-767`, `:783-794`). Such an error is never
  retried (`session/retry.ts:85-87`). With automatic compaction on, the step's
  error handler routes to compaction; with `compaction.auto` off, a non-summary
  step ends in error (`session/processor.ts:613-631`). On overflow-triggered
  compaction, the most recent user message that carries no compaction part is
  set aside — provided earlier content remains to summarize — and, after a
  successful summary in automatic mode, re-added, so it is not summarized away
  (attachments come back as a text note) (`session/compaction.ts:340-356`,
  `:468-495`). The before-each-step check can start an automatic compaction as
  well (`session/prompt.ts:1161-1168`).
- **Summary overflow can stop progress.** If the summarizing step itself comes
  back as overflow, compaction gives up: it records a "too large to compact"
  error and returns `stop`, and the session loop ends
  (`session/compaction.ts:450-459`; `session/prompt.ts:1149-1158`, `:1319`,
  `:1334`).
- **Usage-based checks are not exact admission checks for the next request.**
  Both places compare the token usage reported for the previous step
  (`tokens.total`, or the sum of input, output and cache counts) against the
  usable size (`session/overflow.ts:29-31`). They do not count the request
  about to be sent, and the step-finish check budgets for the default
  allowance. A request can pass both checks and still be too large for the
  provider.
- **An unclassified error does not take this path.** Other provider errors stay
  ordinary retryable or unknown errors (`session/message-v2.ts:743-753`,
  `:769-781`). The error a real relay returns for an over-long request was not
  verified, so rely on the usage checks — not on error classification.

(v1.18.5: `session/retry.ts:68-70`; `session/compaction.ts:404-413`,
`:422-441`; `session/processor.ts:599-625`; `session/message-v2.ts:681-682`,
`:708-709`.)

### Context-pruning plugins are nudges, not ceilings

Some third-party plugins watch a percentage of the model's context limit and
act when usage crosses it — typically by injecting a message that asks the
model to compress or summarize, and by replacing the output of older completed
tool calls with a placeholder. A percentage of this kind is a **threshold for
advice, not a hard ceiling**: in the plugin this was checked against (see
below), crossing it produces a nudge or a selective prune, does not refuse a
request, and does not guarantee any particular context size for the next one.
Whatever such a plugin computes on its own, opencode's overflow arithmetic
does not take as input: `usable()` and `isOverflow()` accept only the config,
the model, the token usage and the runtime flag (`session/overflow.ts:8`,
`:20-25`). Do not count a percentage-based pruning plugin as a ceiling on
context size.

This is stated generically on purpose. It was checked against the published
source of one plugin of this class — not against every such plugin — and only
at source level.

### What an operator can and cannot do

- **Do not expect `compaction.reserved` alone to protect a model that has no
  `limit.input`.** On that branch the setting is computed and then unused; the
  only reserve is core's own output allowance — 32,000, less if the model
  declares a lower output limit, and resized by the runtime flag when that is
  set to a positive integer.
- **Do not treat percentage-based pruning as a safety ceiling.** What was
  checked is advice to the model plus selective pruning of old tool output,
  and opencode's budget does not take a plugin's own percentages as input.
- **Check which branch the model is on before relying on either.** Whether a
  model carries `limit.input` decides which formula applies. No installed
  configuration was inspected for this doc.
- **`OPENCODE_EXPERIMENTAL_OUTPUT_TOKEN_MAX` resizes core's allowance in both
  directions.** Set to a positive integer, the flag replaces the 32,000
  default, bounded above by the model's declared output limit; any other value
  is ignored. A value above 32,000 raises the allowance and so grows the
  before-each-step reserve (example numbers: context 1,000,000, output
  131,072, flag 64000 → allowance 64,000 → usable 936,000); a value below it
  shrinks both. As a plain consequence of the source, it is the only lever
  described in this doc that raises core's own request seed and grows core's
  before-each-step reserve together: the plugin's assignment moves the request
  only, and `limit.input` and `compaction.reserved` choose the other formula
  rather than resize the allowance. Its caveats: it is process-global and
  experimental; it reaches the before-each-step check but not the step-finish
  check, which keeps the default allowance; the plugin uses it only to lower
  its own assignment, never to raise it — so, for a flag above the plugin's
  target, the reserve is larger than the request only when the model's
  declared output limit is above that target; with that limit at or below the
  target the two are equal, and they are equal too for a model with no
  declared output limit (the plugin leaves core's seed in place) and for a
  project that has opted out; and nothing has validated it
  at or near the budget. This states how the flag behaves; it is not advice to
  set it.
- **Treat explicit `limit.input` budgeting as a candidate, not a setting.** In
  principle, declaring `limit.input` for the model and setting
  `compaction.reserved` to cover the full requested output allowance would let
  the reserve branch express a buffer of that size (868,928 usable on the
  example numbers). This has **not been validated**: nothing has exercised it,
  its interaction with the two overflow checks and with real provider behaviour
  is untested, and a wrong `limit.input` could trip compaction far too early
  or too late. Test it in an isolated setup first; do not roll it out on the
  strength of this doc.
- **Keep the minutes-scale `chunkTimeout`.** The budget is checked after a
  step and before the next one, not while a step is generating
  (`session/processor.ts:491-496`, `session/prompt.ts:1161-1168`), so a larger
  output allowance means a runaway or looping generation can run longer;
  `chunkTimeout` remains the defense that bounds a stall.

## Cross-references

- The plugin of the overlay pack that carries the output-token cap lists
  `chunkTimeout` as defense layer #1 ("provider.options.timeout +
  chunkTimeout — kills stuck streams"). The pack ships it under
  `.opencode/plugins/`, rendered where the pack is selected; that pack's
  README gives its file name and source path. The core
  `.opencode/plugins/maxoutputtokens.js` is an inert compatibility shim and
  carries no policy.
- Defense layer #2 in that pack's plugin (`maxOutputTokens`, via
  `chat.params`) is a looser bound than its name suggests. OpenCode core seeds
  `maxOutputTokens` to `min(model.limit.output, 32_000)` before plugins run —
  with the `OPENCODE_EXPERIMENTAL_OUTPUT_TOKEN_MAX` value standing in for
  32_000 when that flag is set to a positive integer (any other value is
  ignored and 32_000 stays); for a model matched by the plugin's rule table
  the plugin assigns the model-declared output limit instead, up to the
  rule's default cap. The flag lowers that assignment only when it is a
  positive integer below it; a value above the cap leaves the assignment
  unchanged. A matched model with no declared output limit is left unchanged,
  and a project opts out through a project-owned opt-out file, specified in
  that pack's README and read on every request — opted out, or where the
  plugin was never installed, the request keeps core's seed.
  A larger cap means a runaway or looping generation runs longer before it
  stops, so the `chunkTimeout` settings above remain the defense that bounds
  a stall. The larger cap also does **not** enlarge opencode's
  context-overflow budget — see "Output allowance versus the context-overflow
  budget" above.
- The full disposition (observed failure class, root cause with citations, the
  TTFT + retry analysis as it stood against v1.18.5, and the parked backstop
  items) lives at
  `docs/checkpoints/2026-07-25-stall-disposition-config-first.md`.
