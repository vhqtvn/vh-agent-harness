# 2026-12-06 — `output-cap-pack`: doctor detects and suggests the `zai-max-output-tokens` pack

Slice: **detect-and-suggest** for the overlay pack that carries the
model-specific output-token cap. `vh-agent-harness doctor` gained check #29,
`output-cap-pack`: it WARNs when a provider or model the pack's rule table
would match is configured while the pack is not in effect, and prints the
remedy. Nothing is enabled automatically — no feature key, no auto-select, no
change to the pack plugin, no change to what `update` reads. The install and
upgrade agent workflow (the `harness-operator` skill, the `/harness` recipe,
`README.agent.md`) now says what to do with the hint.

Baseline: HEAD `3a9644b` moved the cap out of the core plugin into the pack and
left an inert shim in core. New full-recipe installs get the pack; EXISTING
installs and `install --minimal` get only the shim, so their matched models
keep the runtime's default output allowance until someone adds
`overlays: [zai-max-output-tokens]` to the profile, runs
`vh-agent-harness update`, and restarts opencode. Until this slice nothing told
an operator that (the previous checkpoint,
`2026-12-06-maxoutputtokens-overlay-pack.md`, records "no `doctor` hint exists
for this yet").

> **Fix pass, 2026-12-06 (after the first commit review).** Seats b, c and d
> approved with zero blocking findings; the specialist seat did not run
> (provider billing error). This revision applies the reviewers' minor
> correctness notes. What the pass changed, in one view:
>
> | Note | Before | After |
> |---|---|---|
> | C-F1, D-F2 — INFO overclaimed | any regular file at the plugin path was "installed", and the INFO said it "keeps loading, so the cap stays active" | a readable regular file whose bytes equal the embedded unit "matches the shipped plugin"; anything else is an **unverified entry** — "whether opencode loads it, and whether the cap applies, was not checked" — never claimed to be loaded or in force |
> | B-F1, C-F2, D-F3 — symlink parity | the opt-out was "read exactly as the plugin reads it"; a symlink "counts as off, which the pack plugin treats as off too" → SKIP | a symlink at the opt-out path is its own state: not followed, "the pack plugin reads its target, so the runtime policy is unassessed" → the WARN **stays**, with a `Note:`; the two comments no longer claim parity |
> | D-F1 — command pointer | no guard | "never select the pack on the project's behalf unasked" |
> | C-F3 — one-row table | "a second pack would be a data row" | corrected here and in the code: the first row that decides wins, so the single-row size is pinned by `TestCheckOutputCapPackHint_TableHoldsOneRow` |
> | D-F7 — detection limits | only the `{file:…}` limit was documented | `README.agent.md` also states the registry-model limit and the per-agent binding limit |
> | D-F5 — missing tests | — | +6 top-level tests and the subtests listed under RED → GREEN |
> | D-F4 — stale comment | "a static 31-name list" | count-free |
> | D-F6 — this record | three overclaims and one wrong attribution | narrowed / corrected below |
>
> The WARN line itself is unchanged, byte for byte, except when a `Note:` is
> appended for an opt-out entry the check could not assess.

## What changed

### (a) New doctor check — `output-cap-pack`

`internal/cli/doctor_output_cap_pack.go` (new) holds the whole check behind a
one-row data table (`outputCapPackHints`: pack name, the ordered match
patterns, the plugin's live path, the opt-out file's live path), so the vendor
name appears once per field. The table holds exactly ONE row, and that is a
design fact: `checkOutputCapPackHint` returns the FIRST row that decides, so a
second pack would not be merely another data row — a row deciding SKIP (its
pack selected, or opted out) would silence a WARN a later row deserves. A
second row therefore comes with an aggregation rule first (evaluate every row,
WARN over INFO over SKIP) and its own tests;
`TestCheckOutputCapPackHint_TableHoldsOneRow` pins the size until then.
Registered in `doctor.go` (`runDoctor` as check #29 after `cohort-links`, the
`Long` help, `doctorReleaseRouting` as class `control`) and in the static
registry in `doctor_json_test.go` — an unregistered name would make
`doctor --json` emit a synthetic FAIL.

Decision order of the check:

1. **Pack selected** (membership in the render pack-set the `update` footer
   computes — `overlays:` plus feature-activated packs) → SKIP. Selection is
   tested FIRST and opens no OpenCode config at all. The SKIP only says there
   is nothing to suggest; it does not claim the plugin runs on a given request.
2. **Nothing matching configured** (or no config readable) → SKIP that does
   not name the pack, the plugin or the opt-out file.
3. **Something at the plugin path of a deselected pack** → INFO, never the
   add-the-pack WARN. The line states only what was established: a readable
   regular file whose bytes equal the embedded pack unit "holds a copy that
   matches the shipped plugin"; anything else — different bytes, a file that
   could not be read, a symbolic link (never followed), a directory, an entry
   that could not be inspected — is "an unverified entry: whether opencode
   loads it, and whether the cap applies, was not checked".
4. **Project opted out, as far as the check can tell** (a regular opt-out file
   that says `enabled: false`, or one the plugin also treats as off) → SKIP
   naming the file and the state.
5. Otherwise → WARN with the remedy. An opt-out entry the check could not
   assess does NOT silence it: the WARN carries a `Note:` saying what it saw.

Matching mirrors the pack plugin (`<providerID>/<modelID>`, case-insensitive
substring, first pattern wins). Candidates, per config file: keys under
`provider`; model keys under `provider.<id>.models` and their `id` fields;
a literal top-level `model` / `small_model` of the form `provider/model`.
Detection limits, stated plainly: a provider declared without a `models` map
takes its model ids from the runtime's registry and is detected only when its
own id matches; `{file:…}` / `{env:…}` references are never resolved; and a
per-agent `agent.<name>.model` binding is not a candidate. Config files are
the ones `subagent-depth` reads (project `opencode.json` / `opencode.jsonc`,
the user config dir's `opencode/opencode.json{,c}`, the home-root
`.opencode.json`), each through `readLivePath` (a non-regular entry is never
opened). An absent, non-regular, unreadable or unparseable file contributes
nothing — never a failure.

The opt-out file is **not** read "exactly as the plugin reads it" (an earlier
revision of this record said so; the review struck it). The check never
follows a symbolic link and never opens a non-regular entry. For a readable
regular file it sees the bytes the pack plugin's own read (`fs.readFileSync`)
sees and applies the plugin's rules to them: absent = on; a JSON object with a
boolean `enabled`; a malformed file = off. A regular file it could not read,
and a directory, count as off because the plugin treats a failed read as off,
and the SKIP line names that state. A symbolic link, another non-regular entry
or an entry that could not be inspected is UNASSESSED: the plugin's read
would follow a link and read its target — and treats ENOENT (a dangling link)
as "absent", i.e. on — so the check cannot know the runtime policy, the hint
stays, and the line says so.

### (b) The agent workflow acts on the hint

- `templates/core/.opencode/skills/harness-operator/SKILL.md`: one short step
  after the upgrade loop ("Act on an `output-cap-pack` hint": follow the
  printed remedy when the project wants the cap; write the opt-out file the
  line names — as a regular file, because the check does not follow a link —
  when it does not; never select the pack unasked; an INFO line reports a
  leftover as matching the shipped plugin or as unverified). Body only — the
  frontmatter description is untouched (`TestSkillDescriptionSoftCap`).
- `templates/core/.opencode/commands/harness.md`: step 10 of the golden path
  points at the hint and carries the same guard ("never select the pack on the
  project's behalf unasked").
- Both templates name the CHECK (`output-cap-pack`) and never the vendor, the
  pack, the plugin or the opt-out file.
  `TestCheckOutputCapPackHint_CoreTemplatesStayVendorFree` pins THIS for THESE
  TWO FILES only — it is not a corpus-wide domain-free check. (`templates/core`
  does carry pre-existing vendor literals elsewhere — a fixture in
  `.opencode/scripts/verify-chunk-timeout-backstop.js` — which the previous
  checkpoint already notes as out of scope.)
- `README.agent.md`: the upgrade loop, the configurable-files row, the shipped
  packs entry, the "Output-cap opt-out" section (the old sentence "`doctor`
  does not report them" is replaced; the detection limits, the INFO wording
  and the symbolic-link exception are stated), the doctor `Verify:` list and
  prose, and the G0c check count (28 → 29).
- `templates/overlays/zai-max-output-tokens/README.md`: the "Opt out" section
  says that `doctor` reads the same file and silences the hint, and that the
  check never follows a symbolic link (outside the planned list — see
  Findings).

### (c) Durable record

This file: the change, the file manifest with hashes, the RED → GREEN and gate
receipts, the live observation, and the `behavioral-closure` fences.

### Final behaviour in one view

| State | Tier | Line says |
|---|---|---|
| pack selected, plugin installed | SKIP | `pack … is selected and its plugin is installed at … — nothing to suggest` |
| pack selected, not yet rendered | SKIP | `pack … is selected; its plugin renders on the next vh-agent-harness update (restart opencode after it) — nothing to suggest` |
| pack selected, a non-regular or uninspectable entry at the plugin path | SKIP | `pack … is selected; its plugin path … holds <a directory / a symbolic link / an entry that could not be inspected> — nothing to suggest here, update's own preflight reports that path` |
| nothing matching, or no readable config | SKIP | `no provider/model matching a shipped output-cap pack is configured in any opencode config (project or user)` — no pack named |
| match, pack deselected, plugin path holds a readable regular file equal to the embedded unit | INFO | `pack … is deselected and its plugin path … holds a copy that matches the shipped plugin — nothing to add; select the pack only to keep it refreshed by vh-agent-harness update, or turn the cap off with the pack's opt-out file (…)` |
| match, pack deselected, anything else at the plugin path | INFO | `pack … is deselected and its plugin path … holds <what sits there> — an unverified entry: whether opencode loads it, and whether the cap applies, was not checked, so nothing is suggested here. The shipped plugin is rendered at that path only while the pack is selected; the pack's opt-out file (…) turns the cap off` |
| match, pack deselected, nothing at the plugin path, a regular opt-out file that is off / malformed / unreadable, or a directory there | SKIP | `… but the project opted out of its cap via .opencode/repo-configs/maxoutputtokens-zai.json — nothing to suggest` (a malformed, unreadable or directory entry is named as that state) |
| match, pack deselected, nothing at the plugin path, a symbolic link / another non-regular / an uninspectable entry at the opt-out path | **WARN** | the WARN line below, plus `Note: the opt-out path … holds a symbolic link, which this check does not follow — the pack plugin reads its target, so the runtime policy is unassessed; the hint therefore stays — a regular file with {"enabled": false} at that path silences it.` |
| match, pack deselected, nothing at the plugin path, no opt-out or `enabled: true` | **WARN** | the line below |

The exact WARN line, as observed live (Live observation A; unchanged by the
fix pass):

```
output-cap-pack WARN a provider/model matching the zai-max-output-tokens pack is configured (project config: zai-coding-plan) but the pack is not selected and its plugin is not installed here — those models keep the runtime's default output allowance (the declared model limit bounded by 32,000 tokens, or by OPENCODE_EXPERIMENTAL_OUTPUT_TOKEN_MAX when it is a positive integer) unless a preserved copy of the former core policy still applies. Remedy: add `overlays: [zai-max-output-tokens]` to .vh-agent-harness/vh-harness-profile.yml, run `vh-agent-harness update`, then restart opencode. Not wanted? Opt out instead with the pack's opt-out file (.opencode/repo-configs/maxoutputtokens-zai.json with {"enabled": false}; see `vh-agent-harness overlay docs zai-max-output-tokens`).
```

What the check prints: provider ids and model ids only, each through an
identifier alphabet filter (`[A-Za-z0-9._:@/+-]`, at most 96 characters;
anything else becomes `(id not printable)`), at most six per line in total
across both levels (project first), attributed to `project config` or
`user config`. What it never prints: anything from `provider.<id>.options`
(API keys, base URLs, headers), raw config text, a file's contents, a
user-level config path. It never FAILs, so it never makes doctor UNHEALTHY and
never blocks release G0c.

## Tree binding

HEAD `3a9644bdc2c6e9b19b026e0d7e6cf8e43ecd4d53` + the uncommitted working tree
below, after the fix pass (this checkpoint is not in its own manifest). No git
mutation was made: nothing was staged, committed or pushed.

| File | State | sha256 |
|---|---|---|
| `internal/cli/doctor_output_cap_pack.go` | new | `1ac6e4bdbf97ae6e27e79a539a0c7c61566d196d5ec855bb8946196d8f6b0ad7` |
| `internal/cli/doctor_output_cap_pack_test.go` | new | `76e9adcf3bfdfe1e17dc1d55f378be9bfde2c182f5553c1916152c115ce627a4` |
| `internal/cli/doctor.go` (Long help, routing map, `runDoctor` #29) | edited | `732646e6e91d0897ed8bcf8f959e7d85cbc6684a9db5430c51fb3802ee3ea704` |
| `internal/cli/doctor_json_test.go` (registry; count-free comment) | edited | `2a147581915031a66ed28a8e18eed8ee8665a9bd3cc0be77085439343d0712f2` |
| `internal/cli/zai_max_output_tokens_render_test.go` (deselect test flipped, as its own comment directed) | edited | `842168ee37bf4348a9e8dc112dfbb57e1f5369e602851c7c5aef83e7a3642d5a` |
| `templates/core/.opencode/skills/harness-operator/SKILL.md` | edited (body only) | `d4414384d0dc0ab4ae6e785231b512809927d7fae2029b3fa60e100239f13dcc` |
| `templates/core/.opencode/commands/harness.md` | edited | `eb265ca26306c4d1fd1ad5cdb613a14eefb15dadc767e08611dad7c98261300c` |
| `templates/overlays/zai-max-output-tokens/README.md` | edited (opt-out section) | `720968d3b557e1d9d1c228d28e7120690df6e430644afeb9aa1a3db17ea96d36` |
| `README.agent.md` | edited | `ee41f2d2422db5d35f91d01b17675ce7fc30e8eb2d79d0400fa4fc9f55787de1` |
| `.opencode/skills/harness-operator/SKILL.md` | generated (`make update`) | `5a8192b727b04cd9bfdc4c06d0e315edab3c0904b16b45b39522ac2059649cdd` |
| `.opencode/commands/harness.md` | generated (`make update`) | `169f1e04aff101b39a70eb4debbce365eea063ffb953a420dbecce49ff3dccbd` |
| `.vh-agent-harness/origin-hashes.json` | generated (`make update`) | `923ab36efcb7299aecf0d46e8464180a9977255d79bcd9841a0b9312a2cf75f3` |

`git status --porcelain` before the first edit: empty (clean at `3a9644b`).
After the fix pass it lists the same 13 files as before it.

## RED → GREEN receipts

All commands through `vh-agent-harness exec`.

### First revision

| Step | Command | RED | GREEN |
|---|---|---|---|
| A — tests written first; no check exists | `go test ./internal/cli -run 'TestCheckOutputCapPackHint' -count=1` | build failed: `undefined: outputCapPackCheckName`, `undefined: checkOutputCapPackHint`, `… too many errors`; `FAIL … [build failed]` | — |
| B — check implemented, NOT wired into `runDoctor` / the routing map / the templates | `go test ./internal/cli -run 'TestCheckOutputCapPackHint\|TestDoctorReleaseRoutingRegistryComplete' -count=1 -v` | `FAIL … 3.141s`. Unit-level cases already passed; the integration crux failed on the missing wiring: `ProjectMatchNotSelected_WarnsOnceHealthy`, `NoMatch_SkipsWithoutNamingThePack`, `PackSelected_NeverWarns/selected_and_installed`, `UserLevelProviderOnly_Warns` (×3), `PluginInstalledWhileDeselected_InfoNotWarn`, `OptOutSilencesTheHint/documented_example_recipe` — each `output-cap-pack printed 0 result line(s), want exactly 1`; `IsRegistered` — `release-context class of "output-cap-pack" = "", want "control"`; `CoreTemplatesStayVendorFree` — both templates `must point at the output-cap-pack doctor check by name` | see D |
| C — wired + templates edited | same command | `FAIL … 4.928s`: 1 failure — the crux test expected the model key `zai-coding-plan/glm-5.4` in the WARN; the check names the bare provider id (`project config: zai-coding-plan`), because the provider id alone hits the rule table. The TEST expectation was wrong; corrected, and the semantics pinned explicitly in `MatchOnBareProviderKey` / `MatchOnModelKeyOnly` | — |
| D | same command | — | `PASS` — `ok … 5.379s` |
| E — after the opt-out refactor + 2 more tests (`InstalledAndDeselectedOptOutVariants`, `ManyMatchesAreCapped`) | `go test ./internal/cli -run 'TestCheckOutputCapPackHint\|TestDoctorReleaseRoutingRegistryComplete\|TestZaiMaxOutputTokens' -count=1 -v` | — | `PASS` — 19 `TestCheckOutputCapPackHint_*`, the registry test and the 6 `TestZaiMaxOutputTokens_*` tests; `ok … 5.132s` |

Two test-side defects that RED exposed (both mine, both fixed before GREEN):

- RED B: `NoMatch_Unit/provider_value_is_a_string` expected SKIP for a
  vendor-named provider key whose value is not a map. Keys under `provider`
  ARE candidates, so WARN is the specified behaviour; the case now uses a
  non-matching key, and `MatchOnBareProviderKey` pins the WARN.
- RED C: see the C row.

`TestZaiMaxOutputTokens_DeselectingPackLeavesInstalledCopyInPlace` was
flipped deliberately, as its own comment directed ("if orphan reporting ever
lands, flip this deliberately and update the README with it"): with no
matching provider configured it still asserts doctor does not mention the
deselected copy; with one configured it now asserts one INFO line naming the
path. It also isolates `$HOME` (it was not hermetic on a machine whose real
`~/.opencode.json` declares a matching provider).

### Fix pass (same day)

| Step | Command | RED | GREEN |
|---|---|---|---|
| A' — behaviour tests written first, against the pre-fix check | `go test ./internal/cli -run TestCheckOutputCapPackHint -count=1` | `FAIL … 3.710s`. `PluginInstalledWhileDeselected_InfoNotWarn`: `INFO detail should say "matches the shipped plugin"` and `INFO must not claim the leftover copy is in effect ("keeps loading" found)`. `LeftoverAtPluginPathUnverified_InfoNotWarn`: edited, hollowed and unreadable copies → the INFO still said "keeps loading, so the cap stays active" (`INFO detail should say "unverified"`); a symbolic link and a directory → `tier = "WARN", want INFO` ("holds a symbolic link / a directory instead of the plugin file"). `OptOutEntryNotAssessed_HintStays` ×4 (symlink to `enabled: true`, symlink to `enabled: false`, dangling link, named pipe): `tier = "SKIP", want WARN — an opt-out the check could not read must not silence the hint` ("… which counts as off") | — |
| A'-coverage | `go test ./internal/cli -run 'TestCheckOutputCapPackHint_(PackSelected_NeverWarns\|DescribeMatches_CapIsTotalAcrossLevels\|NeverFail)' -count=1 -v` | — | PASS against the PRE-fix check (`ok … 0.631s`). These cover branches that already existed — selected pack with a directory / an uninspectable entry at the plugin path (the default SKIP wording), the six-identifier cap across both levels, never-FAIL on the new fixtures — so they were born green and are reported as such, not as RED → GREEN |
| B' — the classifier unit tests (new identifiers) | same as A' | build failed: `undefined: outputCapPluginShipped`, `undefined: outputCapPluginUnverified`, `undefined: classifyOutputCapPlugin`, `undefined: outputCapOptOutDirectory`, `undefined: outputCapOptOutSymlink`, `… too many errors`; `FAIL … [build failed]` | — |
| C' — fix implemented | `go test ./internal/cli -run 'TestCheckOutputCapPackHint\|TestDoctorReleaseRoutingRegistryComplete\|TestZaiMaxOutputTokens' -count=1 -v` | — | `PASS` — 25 `TestCheckOutputCapPackHint_*` (6 new: `LeftoverAtPluginPathUnverified_InfoNotWarn`, `OptOutEntryNotAssessed_HintStays`, `DescribeMatches_CapIsTotalAcrossLevels`, `ClassifyPluginEntry`, `ClassifyOptOutEntry`, `TableHoldsOneRow`), the registry test and the 6 `TestZaiMaxOutputTokens_*`; `ok … 6.860s` on the final tree |

No subtest was skipped on this machine (the tests run as a non-root user, so
the two `0o000` fixtures are genuinely unreadable; under root those two
subtests skip and the classifier unit tests carry the unreadable case).

## Live observation

Re-run after the fix pass with the final binary (`./bin/vh-agent-harness`,
`0.32.0+dev`), against a scratch install under repo `tmp/`, with `HOME` and
`XDG_CONFIG_HOME` pointed at a scratch dir so the real user-level config was
never read. The provider is synthetic (a dummy key, a dummy host under the
reserved `.invalid` TLD); no request was ever made to it.

- Commands: `vh-agent-harness exec bash tmp/output-cap-pack-fix/live1.sh`,
  `…live2.sh`, `…live3.sh`, `…live4.sh`, with the profile of the scratch
  install edited by hand between parts (the scripts and their scratch were
  deleted before closeout; the sequence is reproduced below).
- Target: `tmp/output-cap-pack-fix/live/install` — `./bin/vh-agent-harness
  install --minimal --target tmp/output-cap-pack-fix/live/install --name
  scratch-hint --slug scratch-hint`, then a project-local overlay pack
  `scratch-provider` (an `opencode-append.jsonc` declaring the provider, with
  `SECRET-MARKER-…` values in `options.apiKey`, `options.baseURL`,
  `options.headers` and the model's `options`) listed under `overlays:`, then
  `./bin/vh-agent-harness update --target tmp/output-cap-pack-fix/live/install`.
  A local pack is used because hand-editing the managed `opencode.jsonc`
  would FAIL `managed-drift` for a reason unrelated to this check.

| Step | Observed |
|---|---|
| (A) `doctor --target …` | the WARN line quoted above; `summary: 0 problem(s), 4 warning(s)`; `result: HEALTHY` (the other three are `config-refs`, `subagent-depth` and `cohort-links` — fixture and dogfood noise) |
| (A) `doctor --target … --json` | `{"name":"output-cap-pack","tier":"WARN","class":"control","detail":…}` and `{"coverage_complete":true,"problems":0,"warnings":4,"healthy":true}` |
| (A) secret probe | `SECRET-MARKER` occurrences: 0 in the text report, 0 in the `--json` report |
| (B) a REGULAR opt-out file `{"enabled": false}`, `doctor` | `output-cap-pack SKIP a provider/model matching the zai-max-output-tokens pack is configured (project config: zai-coding-plan) but the project opted out of its cap via .opencode/repo-configs/maxoutputtokens-zai.json — nothing to suggest`; `3 warning(s)`; `HEALTHY` |
| (B2) the opt-out path is a symbolic link whose TARGET says `{"enabled": false}` | the WARN line, then `Note: the opt-out path .opencode/repo-configs/maxoutputtokens-zai.json holds a symbolic link, which this check does not follow — the pack plugin reads its target, so the runtime policy is unassessed; the hint therefore stays — a regular file with {"enabled": false} at that path silences it.`; `4 warning(s)`; `HEALTHY` |
| (B3) the opt-out path is a dangling symbolic link | the same WARN + `Note:`; `4 warning(s)`; `HEALTHY`; `SECRET-MARKER` occurrences 0 in B2 and B3 |
| (C) link removed; `zai-max-output-tokens` added under `overlays:`; `update --dry-run` | `Would OVERWRITE … (1): .opencode/plugins/maxoutputtokens-zai.js` |
| (C) `update`, then `doctor` | the plugin is installed beside the shim; `output-cap-pack SKIP pack zai-max-output-tokens is selected and its plugin is installed at .opencode/plugins/maxoutputtokens-zai.js — nothing to suggest`; `3 warning(s)`; `HEALTHY` |
| (D) pack removed from `overlays:` again; `update`; `doctor` | the leftover copy is still there, byte-identical to the pack plugin template; `output-cap-pack INFO pack zai-max-output-tokens is deselected and its plugin path .opencode/plugins/maxoutputtokens-zai.js holds a copy that matches the shipped plugin — nothing to add; select the pack only to keep it refreshed by `vh-agent-harness update`, or turn the cap off with the pack's opt-out file (.opencode/repo-configs/maxoutputtokens-zai.json)`; `3 warning(s)`; `HEALTHY` |
| (E) the leftover truncated to zero bytes; `doctor` | `output-cap-pack INFO pack zai-max-output-tokens is deselected and its plugin path .opencode/plugins/maxoutputtokens-zai.js holds a regular file whose content differs from the shipped plugin — an unverified entry: whether opencode loads it, and whether the cap applies, was not checked, so nothing is suggested here. The shipped plugin is rendered at that path only while the pack is selected; the pack's opt-out file (.opencode/repo-configs/maxoutputtokens-zai.json) turns the cap off`; `3 warning(s)`; `HEALTHY` |
| pointer used by the WARN | `./bin/vh-agent-harness overlay docs zai-max-output-tokens` exits 0 and prints the pack README (177 lines) |

The loop converges: WARN → (the printed remedy | a regular opt-out file) →
SKIP. A symlinked opt-out does not converge by design — the WARN says why and
what does silence it.

In this repo itself (`./bin/vh-agent-harness doctor`, real environment): the
profile selects the pack and the plugin is installed, so the check opens no
OpenCode config at all and prints
`output-cap-pack SKIP pack zai-max-output-tokens is selected and its plugin is
installed at .opencode/plugins/maxoutputtokens-zai.js — nothing to suggest`.
This session never opened, printed or copied the real user-level OpenCode
config; it only listed whether the three candidate files exist (one does, in
the user config dir). `doctor` keeps reading that file through its existing
read-only path for `subagent-depth`, before and after this slice.

## Gate receipts

All through `vh-agent-harness exec`. Final tree = HEAD `3a9644b` + the
manifest above + this file.

| Command | Scope | Outcome |
|---|---|---|
| `go test ./internal/cli -run 'TestCheckOutputCapPackHint\|TestDoctorReleaseRoutingRegistryComplete\|TestZaiMaxOutputTokens' -count=1 -v` | targeted | all PASS (25 + 1 + 6); `ok … 6.860s` |
| `gofmt -l .` | whole repo | empty |
| `go vet ./...` | whole repo | exit 0, no output |
| `go test ./... -count=1` | full | exit 0; 33 packages `ok` (1 has no test files); no FAIL |
| `make test-js` | JS suite | exit 0; tests 387, pass 386, fail 0, skipped 1 (a pre-existing "FAILING EXPECTATION (carried to slice 5)") |
| `./bin/vh-agent-harness update --dry-run` | render preview | `outcomes: 205 managed-unchanged, 10 project-preserved, 1 armed-merged, 1 armed-noop`; no OVERWRITE |
| `./bin/vh-agent-harness doctor` | health | `result: HEALTHY`, `summary: 0 problem(s), 1 warning(s)` (the standing `cohort-links` dogfood warning); `output-cap-pack SKIP …`; `behavioral-closure PASS` |

Render fidelity. Before `make update`, `./bin/vh-agent-harness update
--dry-run` (after `make build`) listed exactly two overwrites —
`.opencode/commands/harness.md` and `.opencode/skills/harness-operator/SKILL.md`,
the two templates edited here — and no file from another session. After
`make update`: the token-normalised compare below reports both rendered copies
identical to their templates, and a plain `diff` shows only the identity-token
substitution on pre-existing lines (`{{PROJECT_NAME}}`, and `{{PROJECT_SLUG}}`
in its lower- and upper-case forms); the edited lines are identical.

## behavioral-closure

```behavioral-closure
verdict: proven
path: doctor against a seam install that declares a matching provider in the project config with the pack deselected and nothing at its plugin path — one output-cap-pack WARN naming the pack and the remedy, no provider-options value in the output, result HEALTHY
verifier: TestCheckOutputCapPackHint_ProjectMatchNotSelected_WarnsOnceHealthy (text and --json) and Live observation A
command: vh-agent-harness exec go test ./internal/cli -run TestCheckOutputCapPackHint_ProjectMatchNotSelected_WarnsOnceHealthy -count=1 -v
result: proven
receipt: 2026-12-06, HEAD 3a9644bdc2c6e9b19b026e0d7e6cf8e43ecd4d53 + dirty tree, internal/cli/doctor_output_cap_pack.go sha256 1ac6e4bdbf97ae6e27e79a539a0c7c61566d196d5ec855bb8946196d8f6b0ad7 — observed OUTCOME: the test PASSes (exactly one output-cap-pack line, tier WARN, pack + remedy named, 0 SECRET-MARKER hits in the text and the --json report, result HEALTHY), and the live run printed the WARN line quoted above with summary 0 problem(s), 4 warning(s), result HEALTHY
```

```behavioral-closure
verdict: proven
path: no misleading WARN and no overclaim when something sits at the plugin path of a deselected pack — a copy equal to the embedded unit is reported as matching the shipped plugin, any other entry as unverified with loadability and effect explicitly not checked; the tier is INFO and doctor stays HEALTHY
verifier: TestCheckOutputCapPackHint_PluginInstalledWhileDeselected_InfoNotWarn, TestCheckOutputCapPackHint_LeftoverAtPluginPathUnverified_InfoNotWarn, TestCheckOutputCapPackHint_ClassifyPluginEntry, TestZaiMaxOutputTokens_DeselectingPackLeavesInstalledCopyInPlace, and Live observations D and E
command: vh-agent-harness exec go test ./internal/cli -run 'TestCheckOutputCapPackHint_(PluginInstalledWhileDeselected_InfoNotWarn|LeftoverAtPluginPathUnverified_InfoNotWarn|ClassifyPluginEntry)|TestZaiMaxOutputTokens_DeselectingPackLeavesInstalledCopyInPlace' -count=1 -v
result: proven
receipt: 2026-12-06, same tree binding as the fence above — observed OUTCOME: all four tests PASS (tier INFO for a byte-identical, an edited, a hollowed, an unreadable copy, a symbolic link and a directory; the unverified lines say "was not checked" and never "keeps loading" or "stays active"; result HEALTHY), and the live runs printed the D and E INFO lines recorded above
```

```behavioral-closure
verdict: proven
path: the quiet and safe branches — nothing matching gives a SKIP that names no pack; a selected pack never warns, whatever sits at its plugin path; a user-level-only match warns without a user path; an unparseable or non-regular config level is skipped; {file:…} references are never matched; a forged identifier is not echoed; the six-identifier cap holds across both levels; no branch is FAIL
verifier: TestCheckOutputCapPackHint_NoMatch_SkipsWithoutNamingThePack, _NoMatch_Unit, _PackSelected_NeverWarns, _UserLevelProviderOnly_Warns, _UnreadableProjectLevel_SkipsThatLevel, _FileRefsAndOddShapes_NoCrashNoFalsePositive, _ForgedIdentifierIsNotEchoed, _DescribeMatches_CapIsTotalAcrossLevels, _NeverFail
command: vh-agent-harness exec go test ./internal/cli -run 'TestCheckOutputCapPackHint_(NoMatch|PackSelected|UserLevelProviderOnly|UnreadableProjectLevel|FileRefsAndOddShapes|ForgedIdentifier|DescribeMatches|NeverFail)' -count=1 -v
result: proven
receipt: 2026-12-06, same tree binding as the first fence — observed OUTCOME: every listed test PASSes
```

```behavioral-closure
verdict: proven
path: a REGULAR opt-out file silences the hint the way it turns the plugin's policy off — including the file vh-agent-harness example prints, a malformed file, an unreadable file and a directory
verifier: TestCheckOutputCapPackHint_OptOutSilencesTheHint and Live observation B
command: vh-agent-harness exec go test ./internal/cli -run TestCheckOutputCapPackHint_OptOutSilencesTheHint -count=1 -v
result: proven
receipt: 2026-12-06, same tree binding as the first fence — observed OUTCOME: the test PASSes (enabled false, malformed, non-object, the documented example recipe, an unreadable file and a directory SKIP and name the file and the state; absent and enabled true WARN); the live run printed the SKIP line recorded in Live observation B
```

```behavioral-closure
verdict: proven
path: an opt-out entry the check cannot assess — a symbolic link (whatever its target says), a dangling link, a named pipe, an entry that cannot be inspected — does not silence the hint and is never reported as an opt-out; the WARN stays with a note saying the link is not followed and the runtime policy is unassessed
verifier: TestCheckOutputCapPackHint_OptOutEntryNotAssessed_HintStays, TestCheckOutputCapPackHint_ClassifyOptOutEntry, and Live observations B2 and B3
command: vh-agent-harness exec go test ./internal/cli -run 'TestCheckOutputCapPackHint_(OptOutEntryNotAssessed_HintStays|ClassifyOptOutEntry)' -count=1 -v
result: proven
receipt: 2026-12-06, same tree binding as the first fence — observed OUTCOME: both tests PASS (a link whose target says enabled false still WARNs, which proves the target was not read; no line carries "counts as off" or "opted out" for these entries), and the live runs printed the WARN + Note lines recorded above
```

```behavioral-closure
verdict: proven
path: the remedy the WARN prints converges — selecting the pack in the profile and running update makes the check SKIP with the plugin installed
verifier: Live observation C (the built binary against the scratch install)
command: vh-agent-harness exec bash tmp/output-cap-pack-fix/live3.sh
result: proven
receipt: 2026-12-06, same tree binding as the first fence — observed OUTCOME: update --dry-run listed .opencode/plugins/maxoutputtokens-zai.js as the one overwrite, update installed it beside the shim, and doctor printed "output-cap-pack SKIP pack zai-max-output-tokens is selected and its plugin is installed at .opencode/plugins/maxoutputtokens-zai.js — nothing to suggest" with result HEALTHY. NOT re-runnable as written: the script and its scratch install were deleted before closeout, as the mission required; the sequence is reproduced under Live observation
```

```behavioral-closure
verdict: proven
path: the new check cannot escape release-context routing — the name is in the routing map and the static registry, and the live --json envelope is fully covered
verifier: TestDoctorReleaseRoutingRegistryComplete, TestCheckOutputCapPackHint_IsRegistered, TestDoctorJSONFlag_CLI_EmitsPureEnvelope
command: vh-agent-harness exec go test ./internal/cli -run 'TestDoctorReleaseRoutingRegistryComplete|TestCheckOutputCapPackHint_IsRegistered|TestDoctorJSONFlag_CLI_EmitsPureEnvelope' -count=1 -v
result: proven
receipt: 2026-12-06, same tree binding as the first fence — observed OUTCOME: all three PASS; the live envelope in Live observation A carries coverage_complete true
```

```behavioral-closure
verdict: proven
path: the two core templates the agent workflow reads carry the step and the never-select-unasked guard, point at the check by name, and carry no vendor-branded token
verifier: TestCheckOutputCapPackHint_CoreTemplatesStayVendorFree
command: vh-agent-harness exec go test ./internal/cli -run TestCheckOutputCapPackHint_CoreTemplatesStayVendorFree -count=1 -v
result: proven
receipt: 2026-12-06, same tree binding as the first fence — observed OUTCOME: the test PASSes for templates/core/.opencode/skills/harness-operator/SKILL.md and templates/core/.opencode/commands/harness.md (both name output-cap-pack; neither matches (?i)(zai|glm|maxoutputtokens)). Scope: these two files only — this is not a corpus-wide domain-free check
```

```behavioral-closure
verdict: proven
path: the skill's frontmatter description is untouched by the body-only edit
verifier: TestSkillDescriptionSoftCap (root package)
command: vh-agent-harness exec go test . -run TestSkillDescriptionSoftCap -count=1 -v
result: proven
receipt: 2026-12-06, same tree binding as the first fence — observed OUTCOME: PASS (ok github.com/vhqtvn/vh-agent-harness 0.003s)
```

```behavioral-closure
verdict: proven
path: the rendered copies of the two edited templates are faithful — identical to their templates once the identity tokens are substituted, so the edited lines landed verbatim
verifier: token-normalised byte compare of each rendered copy against its template (cmp -s)
command: vh-agent-harness exec bash -c 'for f in .opencode/commands/harness.md .opencode/skills/harness-operator/SKILL.md; do sed -E -e "s/\{\{PROJECT_NAME\}\}/vh-agent-harness/g" -e "s/\{\{PROJECT_SLUG\}\}_/VH-AGENT-HARNESS_/g" -e "s/\{\{PROJECT_SLUG\}\}/vh-agent-harness/g" "templates/core/$f" | cmp -s - "$f" && echo "same modulo identity tokens: $f" || echo "DIFFERS: $f"; done'
result: proven
receipt: 2026-12-06, same tree binding as the first fence — observed OUTCOME: "same modulo identity tokens: .opencode/commands/harness.md" and "same modulo identity tokens: .opencode/skills/harness-operator/SKILL.md", exit 0
```

```behavioral-closure
verdict: inconclusive
path: an agent operating a real install reads the output-cap-pack hint and acts on it (follows the remedy, or writes the opt-out file) without enabling anything unasked
verifier: none — no verified seam in this repository observes a live agent session following a skill step; the templates can only be shown to carry the instruction
command: none
result: not-demonstrable
receipt: 2026-12-06 — what IS observed is limited to the two fences above (the instruction is present in the templates and rendered byte-faithfully); whether an agent session acts on it was not exercised and is not claimed
```

## Findings

- **Opt-out silences the hint — a deliberate extension.** The mission defined
  the WARN as "matching provider configured AND pack not in effect" and named
  the opt-out file only as the remedy's alternative. Taken literally, a project
  that does not want the cap would be told to add the pack forever, and the
  workflow step "when it does not, use the opt-out file" would never converge.
  The check therefore treats a REGULAR opt-out file as the project's decision
  and SKIPs. The plugin's malformed-means-off rule is mirrored for the same
  reason. source: the mission's remedy and skill-step wording; confidence:
  high; type: decision (author's, flagged for review).
- **An unassessed opt-out entry does NOT silence the hint (fix pass).** The
  review struck the claim that a symlink "counts as off, which the pack plugin
  treats as off too" — the plugin's `fs.readFileSync` follows the link and
  reads its target, and treats a dangling link as absent (on). The check keeps
  the never-follow rule (the safer choice, per the review) and reports the
  entry as its own state. Tier for that state is the author's decision: the
  hint STAYS (WARN + note), because an opt-out the check could not confirm must
  not widen the exception — a link whose target says `enabled: true` would
  otherwise silence a project that explicitly wants the cap. The cost is one
  self-explaining WARN for a project whose link says `enabled: false`. Flip it
  by making `outputCapOptOut.unassessed` count in `off()`. source:
  `doctor_output_cap_pack.go`; type: decision (author's, flagged for review).
- **The plugin-path INFO no longer claims the cap is in force (fix pass).**
  Before, any regular file at the path was "installed" and the line said it
  "keeps loading, so the cap stays active"; an unreadable, hollowed or edited
  copy does not establish that. Now only a byte-identical copy "matches the
  shipped plugin"; everything else is unverified and said to be unchecked.
  Side effect, deliberate: a directory or symlink at the plugin path of a
  deselected pack is now an unverified INFO, where the first revision WARNed
  ("holds a directory instead of the plugin file") — the review's "anything
  else" bucket. source: review C-F1 / D-F2; type: decision.
- **Doctor is on-demand (accepted by the operator).** Nothing runs `doctor`
  automatically; the hint reaches whoever follows the `update` footer or the
  upgrade loop. The `update` footer stays generic. source: mission; type:
  fact.
- **A selected pack is never a claim that its plugin runs.** The SKIP wording
  says only "nothing to suggest" and states separately whether the plugin file
  is installed (review findings B-F1 / C-F2 of the previous slice). source:
  `doctor_output_cap_pack.go`; type: fact.
- **A preserved legacy core copy may still enforce a cap.** The WARN therefore
  says "unless a preserved copy of the former core policy still applies"; the
  check does not inspect `.opencode/plugins/maxoutputtokens.js` (the
  managed-drift and preserved-file surfaces own it). type: decision.
- **Detection limits, now documented (fix pass, review D-F7).** A provider
  declared without a `models` map is detected only when its own id matches;
  `{file:…}` references and per-agent `agent.<name>.model` bindings are not
  resolved. A vendor model bound only at agent level, with no matching
  `provider` key and no top-level `model`, is not detected. The mission's
  candidate list was followed exactly; the agent-level gap is a possible
  follow-up. type: inference.
- **`TestMain` does not isolate `$HOME` package-wide (review D-F5, noted as a
  follow-up by instruction).** Tests that must not see a real `~/.opencode.json`
  call `isolateUserOpencodeConfig` (XDG + HOME). A package-wide HOME isolation
  was NOT changed here. type: fact.
- **`templates/overlays/zai-max-output-tokens/README.md` was edited** (one
  paragraph in "Opt out", one sentence added in the fix pass), outside the
  planned list: the WARN sends the reader to that README for the opt-out, and
  without the paragraph the section reads as if the file mattered only when
  the plugin is installed. type: fact.
- **Stale count noticed, NOT edited:**
  `templates/overlays/release/agents/releaser.md` says "all 28 checks … and
  #28 cohort-links". It is a release-pack agent prompt outside this slice's
  file scope (the coordinator ruled it out of scope and tracked elsewhere);
  the count is illustrative and no gate depends on it. type: fact.
- **This repo selects the pack already** (`.vh-agent-harness/vh-harness-profile.yml`
  lists `zai-max-output-tokens`; the plugin is installed byte-identical to the
  template), so the dogfood `doctor` shows SKIP, not the WARN. type: fact.

## Contradictions

- Mission: "SKIP … when nothing matches … no mention of the pack" vs. a
  selected pack with nothing matching: the SKIP then names the pack ("pack …
  is selected"). Resolved: the no-mention rule is honoured for the deselected
  no-match case the mission's test describes; a selected pack is the in-effect
  state, where naming it is the useful statement. Pinned by
  `NoMatch_SkipsWithoutNamingThePack`.
- Mission: "one WARN when … the pack is not in effect" vs. the opt-out
  extension (first Finding). Resolved in favour of convergence; flagged.
- Mission: "something sits at the plugin path → emit no misleading WARN (a
  short informational line is fine)" vs. review C-F1 / D-F2 (the INFO
  overclaimed). Resolved: the tier stays INFO for every non-absent entry; the
  claim is narrowed to what was checked.
- The previous checkpoint, `2026-12-06-maxoutputtokens-overlay-pack.md`, says
  "no `doctor` hint exists for this yet". That is a dated record and was not
  edited; the migration-note row on card
  `defer-maxoutputtokens-migration-note-row` should learn about this check.
  (An earlier revision of this line also attributed that sentence to the pack
  README's "Migration note obligation" section, which does not mention
  `doctor`; corrected in the fix pass.)
- `doctor_json_test.go` carried a stale "31-name list" comment (pre-existing);
  made count-free in the fix pass (review D-F4).
- An earlier revision of this record said `templates/core` "stays
  domain-free" as if pinned; the pin covers two files, and the corpus carries
  pre-existing vendor literals elsewhere. Narrowed in the fix pass.

## Verification

| Claim | Verifying command/output | Verified |
|---|---|---|
| clean start, HEAD `3a9644b` | `git status --porcelain` → empty; `git log --oneline -1` → `3a9644b feat(plugins): move the output-token cap out of core into an overlay pack` | yes |
| the check warns once, names the remedy, leaks nothing, stays HEALTHY | `TestCheckOutputCapPackHint_ProjectMatchNotSelected_WarnsOnceHealthy` PASS; Live observation A | yes |
| no misleading WARN and no overclaim for anything at the plugin path | `…PluginInstalledWhileDeselected_InfoNotWarn`, `…LeftoverAtPluginPathUnverified_InfoNotWarn`, `…ClassifyPluginEntry` PASS; Live D and E | yes |
| a regular opt-out silences the hint | `TestCheckOutputCapPackHint_OptOutSilencesTheHint` PASS; Live observation B | yes |
| an unassessed opt-out entry does not silence the hint | `…OptOutEntryNotAssessed_HintStays`, `…ClassifyOptOutEntry` PASS; Live B2 and B3 | yes |
| the remedy converges | Live observation C | yes |
| routing + registry complete | `TestDoctorReleaseRoutingRegistryComplete` PASS; `coverage_complete:true` live | yes |
| the two templates carry the step and no vendor-branded token | `TestCheckOutputCapPackHint_CoreTemplatesStayVendorFree` PASS (two files; not corpus-wide) | yes |
| the skill description is untouched | `go test . -run TestSkillDescriptionSoftCap` PASS | yes |
| rendered copies are faithful | token-normalised `cmp` → both "same modulo identity tokens" | yes |
| an agent acts on the hint in a live session | no seam observes it | no — not-demonstrable |
