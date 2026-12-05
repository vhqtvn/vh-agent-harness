# 2026-12-05 — maxoutputtokens: assign the model-declared output limit

One bounded implementation slice (`build`). Uncommitted at HEAD `4f60a4e` when
written; the commit goes through `/commit-review` → `committer`.

> **Update (2026-12-05, later):** the live-path receipt this checkpoint says is
> still owed is recorded in `docs/checkpoints/2026-12-05-maxoutputtokens-docker-live-check.md`.

Operator decision, verbatim: "min(131072, config value if exists)".

## Finding

- The effective 32k output cap on `zai-coding-plan/glm-5.4` (declares output
  `131072`) comes from OpenCode core, not from this harness. Core seeds the
  `chat.params` output BEFORE plugins run with
  `maxOutputTokens = min(model.limit.output, 32_000)`
  (`OUTPUT_TOKEN_MAX = 32_000` in
  `refs/opencode/packages/opencode/src/provider/transform.ts:18`, seeded at
  `session/llm/request.ts:129`; `OPENCODE_EXPERIMENTAL_OUTPUT_TOKEN_MAX` replaces
  the 32_000).
- The `maxoutputtokens` plugin was ceiling-only
  (`if (current === undefined || current === null || current > cap) output.maxOutputTokens = cap`,
  cap 65536). Handed 32_000 it did nothing.
- The plugin header cited two decision docs that do not exist in this repo
  (`researches/decisions/2026-05-29-harness-improvement-plan.md`,
  `researches/decisions/2026-06-01-watchdog-spike-findings.md`). Both references
  are removed.

## Formula (as implemented)

For a model whose `providerID/id` matches a rule, the plugin now ASSIGNS the
top-level `output.maxOutputTokens`:

    target = rule default (131072)
             lowered by model.limit.output                     when a positive number
             lowered by OPENCODE_EXPERIMENTAL_OUTPUT_TOKEN_MAX  when a positive integer

- Each factor applies only when present; neither present → 131072.
- Both factors can only LOWER the target. The env knob wins over the default
  when it is smaller and never raises the target above it.
- A model that matches no rule is untouched: no field read, added, or changed.
- Unchanged: the `ENABLED` kill switch, first-match rule selection, the
  exclusion of Bedrock/Anthropic, the `chat.params` hook name, and the
  top-level `output.maxOutputTokens` field.

## Files changed

Hand-edited:

- `templates/core/.opencode/plugins/maxoutputtokens.js` — rule defaults
  65536 → 131072; new pure `resolveMaxOutputTokens(model, env)` and
  `createChatParamsHook(options)` (injectable `enabled` / `env`, no new
  dependencies); header rewritten.
- `tests/scripts/maxoutputtokens-plugin.test.js` — new, 21 tests.
- `templates/core/docs/ai/stream-stall-recovery.md` — one Cross-references
  bullet added (core's 32k seed; the plugin now assigns).
- `internal/eslink/corpus_test.go` — corpus digest re-pin, authorized by the
  operator when it surfaced that the mandated plugin edit moves the pinned
  digest. Re-derived first: every non-pin gate green, counters identical
  (61/46/15, 49/0/5, 14/3/32), only the digest check red.
- This checkpoint.

Re-rendered by `make update` (never by hand): `.opencode/plugins/maxoutputtokens.js`,
`docs/ai/stream-stall-recovery.md`, `.vh-agent-harness/origin-hashes.json`, plus
the seam bookkeeping `.vh-agent-harness/lineage.yml` and
`.vh-agent-harness/rendered-outputs.json`.

## Verification

| Claim | Verifying command/output | Verified |
|-------|--------------------------|----------|
| Core seeds 32k before plugins | Read of `refs/opencode/.../provider/transform.ts:18,1395-1397` and `session/llm/request.ts:129` | yes |
| Old plugin left a 32k seed alone (RED, intended reason) | `vh-agent-harness exec node --test tests/scripts/maxoutputtokens-plugin.test.js` before the fix → 3 failed: `32000 !== 131072`, `32000 !== 64000`, `32000 !== 131072` (the test file had 3 tests at that point and grew to 21 afterwards; the final 21-test file fails at import — not 3 failing tests — against the `4f60a4e` plugin, because that module lacks the named exports `resolveMaxOutputTokens` / `createChatParamsHook`) | yes |
| Hook assigns the target (GREEN) | same command (targeted) → 21 / 21 pass | yes |
| The tests can fail (mutation check) | two in-place mutations, each exactly reverted → 5 and 3 failures, all in the intended groups | yes |
| Rendered copies match the template | `vh-agent-harness exec make update` → `seam reconciled 216 file(s)`, 1 managed-overwrite | yes |
| eslink pins hold on the new bytes | `vh-agent-harness exec go test ./internal/eslink/ -run TestGate4 -v` (targeted) → gate 4 and 4b PASS | yes |
| JS suite | `vh-agent-harness exec make test-js` (full) → 360 tests, 359 pass, 0 fail, 1 skipped | yes |
| Go suite | `vh-agent-harness exec go test ./...` (full) → all packages ok | yes |
| Formatting and vet | `vh-agent-harness exec gofmt -l .` and `vh-agent-harness exec go vet ./...` (full) → no output | yes |
| This checkpoint's crux declaration is consistent | `vh-agent-harness exec ./bin/vh-agent-harness doctor` → `behavioral-closure PASS 151 artifact(s) scanned`, result HEALTHY (151 is the number of `.md` files under the two scanned roots with this file present) | yes |
| The assigned value reaches a real outgoing request | not run | no |

The one skipped JS test is a pre-existing carried failing expectation from
another slice ("contract: FAILING EXPECTATION (carried to slice 5)"); the
suite was 339 / 338 / 0 / 1 before this slice and is exactly +21.

## Crux

```behavioral-closure
verdict: inconclusive
path: live OpenCode session — the chat.params assignment reaching the outgoing provider request as maxTokens for zai-coding-plan/glm-5.4
verifier: none at this repo's seam — the unit tests cover the hook function only (mechanism, not the live outcome)
command: vh-agent-harness exec node --test tests/scripts/maxoutputtokens-plugin.test.js
result: not-demonstrable
```

What the evidence covers: with the input shape core passes to `chat.params`,
the hook function assigns `131072` for a model seeded with `32000` that
declares `131072`. What it does not cover: the hook was never run inside a
real OpenCode session, so nothing here shows a real outgoing request carrying
the larger value. Still owed — run a real session on a
`zai-coding-plan/glm-5.4` model with the plugin enabled and observe the
outgoing request's output-token parameter. Until then the crux stays deferred.

## Trade-off

- A larger cap is a weaker output-size bound. A runaway or looping generation
  can run longer before the cap stops it (just over 4x the old effective 32k:
  131072 vs 32000). The `chunkTimeout` / `provider.options.timeout` layer is
  unaffected and remains
  the defense that bounds a stall; `docs/ai/stream-stall-recovery.md` now says
  so.
- OpenCode's context-overflow accounting uses core's own helper, not the value
  this plugin assigns (`session/overflow.ts`), so the overflow budget does not
  know about the larger cap. Observation only; not changed here.

## Findings

- **32k cap origin**: source=`provider/transform.ts:18`, `session/llm/request.ts:129`, confidence=high, type=fact
- **Plugin was ceiling-only**: source=the removed `current > cap` line, confidence=high, type=fact
- **The env knob can only lower**: source=implementation and the "above the rule default" test, confidence=high, type=fact
- **Overflow accounting ignores the plugin's value**: source=`session/overflow.ts:10-20`, confidence=high, type=fact
- **A long generation could overflow context sooner than the budget expects**: source=the two facts above, confidence=medium, type=inference

## Contradictions

- The brief named `templates/core/.opencode/plugins/auto-tool-gate.js` as a
  mention to check; that file does not exist (only the overlay copy does).
- `make update` also dirtied `lineage.yml` and `rendered-outputs.json`
  (generated bookkeeping, not in the brief's list). Reported, not reverted.
- The brief suggested the doc note say "for GLM"; `stream-stall-recovery.md`
  is declared domain-free, so the bullet uses "a model matched by the plugin's
  rule table".
- `go test ./...` could not be green without re-pinning
  `internal/eslink/corpus_test.go`, which was outside the original file list.
  The operator authorized the re-pin.
- No contradiction was found with the formula interpretation itself.
