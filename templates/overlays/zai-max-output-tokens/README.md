# zai-max-output-tokens

An **overlay-only** pack that ships one OpenCode plugin,
`maxoutputtokens-zai.js` (rendered to `.opencode/plugins/`), and with it the
**model-specific output-token cap policy** that used to live in the core
plugin `maxoutputtokens.js`. The core file is now an inert compatibility shim;
this pack is the only place the policy exists.

The plugin registers exactly one hook, `chat.params`, and assigns the
request's output allowance (`maxOutputTokens`) for the models its rule table
matches. It adds no agent, command, skill, permission rule or capability
(no `permission-pack.jsonc`, no `capability-manifest.yml`; `opencode-append.jsonc`
is intentionally an empty object because OpenCode auto-discovers
`.opencode/plugins/*.js`).

Inventory decision: **`in`** — listed in the bootstrap ledger
(`internal/cli/bootstrap_inventory_test.go`) and in the frozen full recipe
(`templates/install/full-harness-profile.yml`).

## Who receives it

| Install | Receives the pack plugin? | Why |
|---|---|---|
| Fresh default / `install --full` | yes | the frozen full recipe selects the pack |
| `install --minimal`, `install --profile <preset>` | no | those seed the core default, whose `overlays:` is empty |
| Every install that predates this pack | **no** | the recipe is install-only and is never reconciled into an existing profile; only the core baseline is unioned in |

An existing install therefore gets only the inert core shim on
`vh-agent-harness update` — unless its installed core copy is preserved
(hand-edited, or of unprovable provenance), in which case that copy keeps
running whatever it contains. With the shim in place, a matched model falls
back to the runtime's own allowance — the declared model limit bounded by
32,000, or by `OPENCODE_EXPERIMENTAL_OUTPUT_TOKEN_MAX` when it is a positive
integer — until the pack is selected by hand and rendered.

## Enable it (existing and `--minimal` installs)

1. Add the pack under `overlays:` in
   `.vh-agent-harness/vh-harness-profile.yml`:

   ```yaml
   overlays:
     - zai-max-output-tokens
   ```

2. Preview, then render: `vh-agent-harness update --dry-run`, then
   `vh-agent-harness update`. The plugin lands at
   `.opencode/plugins/maxoutputtokens-zai.js`.
3. **Restart the opencode server.** Plugins are loaded when the server starts;
   a running session keeps the plugins it loaded at startup.

## What the plugin does

OpenCode core seeds the top-level `maxOutputTokens` before plugins run, as
`min(model.limit.output, 32_000)`, with the runtime flag
`OPENCODE_EXPERIMENTAL_OUTPUT_TOKEN_MAX` standing in for 32_000 when it is a
positive integer. A model that declares a larger output limit is still capped
at 32k.

### Matching rule (first match wins)

Each rule's pattern is tested against the combined key
`<providerID>/<modelID>` — a case-insensitive **substring** match, not an
exact-identifier list:

| Order | Pattern | Default target |
|---|---|---|
| 1 | `/zai-coding-plan/i` | 131072 |
| 2 | `/glm/i` | 131072 |

A model matching no rule is left untouched. Bedrock and Anthropic models match
neither rule and are therefore excluded — they reject `maxOutputTokens`
("Extra inputs are not permitted").

### Assigned value

For a matched model **with a declared output limit that is a positive
number**, the plugin **assigns** (it may raise or lower the incoming value):

```
target = min(131072,
             model.limit.output,
             OPENCODE_EXPERIMENTAL_OUTPUT_TOKEN_MAX   when a positive integer)
```

- Each lowering factor applies only when present and valid. Any other value of
  the flag (`"0"`, `"-5"`, `"abc"`, `"1.5"`, empty) is ignored.
- A value above the target never raises it.
- Only the top-level `output.maxOutputTokens` is ever written; no other key of
  the output is read or changed.

### Left untouched

The request is left exactly as core prepared it when:

1. the model matches no rule;
2. the model matches but **has no declared output limit, or one that is not a
   positive number** (the missing-limit guard — the incoming value stays as
   core seeded it, even when the runtime flag is set);
3. the project has opted out (below).

## Opt out

The policy is **on** for a project where the pack plugin is installed and
loaded, unless the project says otherwise. Write:

```
.opencode/repo-configs/maxoutputtokens-zai.json
```

with the body `{"enabled": false}`. Print the documented recipe with
`vh-agent-harness example .opencode/repo-configs/maxoutputtokens-zai.json`.

| File | Effect |
|---|---|
| absent | on |
| `{"enabled": true}` | on |
| `{"enabled": false}` | **off** — the request keeps the runtime's own allowance |
| malformed JSON, a non-object, or an `enabled` that is not a boolean (a string, a number, `null`, absent) | **off**, with one warning per state on stderr, tagged `[maxoutputtokens-zai]` |

Other keys in the file are ignored. The file is read on **every** `chat.params`
call and never cached, so an edit or deletion applies to the next call without
a restart. The harness never renders, seeds or rewrites it, and it is **not
gitignored**: a committed copy opts the whole repository out, and deleting it
opts back in.

**Why the opt-out is a file, and not an edit or a deselection.** While the
pack is selected, a pack unit is overwritten from the embedded copy on every
`vh-agent-harness update`, so an edit to the plugin is reverted. Deselecting
the pack is not a disable either: a deselected pack's rendered files stay in
place and keep loading. The file is the only lever that survives updates and
needs no profile change.

`vh-agent-harness doctor` reads the same file, read-only, for its
`output-cap-pack` hint — the check that WARNs when a provider or model the
rule table matches is configured while this pack is not in effect (not
selected, nothing at its plugin path). While the file turns the policy off, the
hint is not shown; a malformed file counts as off there too, and the SKIP line
says so. The check never follows a symbolic link (the plugin's own read would),
so a link at that path does not silence the hint. The hint only suggests:
nothing selects the pack on the project's behalf.

## Relationship to the core shim

- `.opencode/plugins/maxoutputtokens.js` (core) keeps the `{ id, server }`
  shape and registers `chat.params`, but never mutates the request. It exists
  because every install already has that path and a plain render overwrites
  platform-managed files — that overwrite is what retires the old behaviour in
  existing installs.
- A core copy that was hand-edited, or whose provenance the harness cannot
  prove, is **preserved** by the origin-hash divergence check and keeps running
  whatever it contains. Such a copy may still enforce the former rule table
  beside this pack. Compare the installed file with
  `templates/core/.opencode/plugins/maxoutputtokens.js` to tell which one a
  project has.
- When both plugins are loaded and active, they write the same field; the
  value on the wire is decided by plugin load order. Remove or reconcile a
  preserved legacy copy before relying on this pack or on the opt-out file.

## Migration note obligation

The release that ships this pack **must carry a migration note row**
(`templates/migrations/<version>.md`, authored at release prep by the
releaser). Existing installs lose the former core policy on `update` until
they add `overlays: [zai-max-output-tokens]`; preserved legacy copies may keep
running; the opt-out is the file above; whether the removal is a MINOR or a
MAJOR change is an open classification question for the release. The draft row
and its watch-out are recorded in
`docs/checkpoints/2026-12-06-maxoutputtokens-overlay-pack.md` (dev repo).

## Related

- `docs/ai/stream-stall-recovery.md` — why a larger output allowance does not
  enlarge the runtime's context-overflow budget, and why the minutes-scale
  `chunkTimeout` stays the defense that bounds a stall.
- Unit tests: `tests/scripts/maxoutputtokens-zai.test.js` (pack plugin),
  `tests/scripts/maxoutputtokens-plugin.test.js` (core shim).
