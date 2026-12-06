# 2026-12-06 — maxoutputtokens: the output-cap policy moves to the `zai-max-output-tokens` pack

Task card: `.local/coordinator/tasks/defer-maxoutputtokens-default-in-vendor-overlay.json`
(primary lane `substrate`). Slice status at closeout: implemented, verified,
**uncommitted** (the commit is the coordinator's `/commit-review` → `committer`
step, outside this slice).

> **Review history (same day).** The first commit review of this slice
> **BLOCKED** it on three findings:
>
> - `C-F1` / `D-F1` — the relocation had added vendor-branded literals under
>   `templates/core`: the shim header named the pack and its plugin, and the
>   core stream-stall doc named the pack, the pack plugin and the opt-out file
>   (a fresh `--minimal` install that never selects the pack would still receive
>   those bytes);
> - `B-F1` / `C-F2` — opt-out wording that equated "pack selected" with
>   "plugin runs";
> - `C-F3` — fallback text that stated an unconditional
>   `min(model.limit.output, 32_000)` and omitted the experimental flag.
>
> A second pass on 2026-12-06 removed all three (review option (a): `templates/core`
> carries NO vendor-branded literal; no waiver is recorded). Every receipt below
> is from that second pass unless a line says "first pass".

## What changed

The vendor-specific output-token cap policy left the domain-free core plugin
`templates/core/.opencode/plugins/maxoutputtokens.js` and moved into a NEW
embedded overlay pack, `zai-max-output-tokens`, whose single unit is
`plugins/maxoutputtokens-zai.js` (rendered as
`.opencode/plugins/maxoutputtokens-zai.js`).

- **Pack plugin** (opencode v1 shape `{ id, server }`, registering exactly
  `chat.params`): for a model whose `<providerID>/<modelID>` key matches the
  first of `/zai-coding-plan/i`, `/glm/i` (case-insensitive substring —
  today's semantics, D3; Bedrock and Anthropic therefore stay excluded) **and**
  that declares a positive output limit, it ASSIGNS the top-level
  `output.maxOutputTokens` to
  `min(131072, model.limit.output, OPENCODE_EXPERIMENTAL_OUTPUT_TOKEN_MAX when a positive integer)`
  (it raises a 32,000 seed and lowers a larger one). Left untouched: an
  unmatched model, a matched model with no declared limit (missing-limit
  guard), and an opted-out project.
- **Opt-out** (D4/D5): `.opencode/repo-configs/maxoutputtokens-zai.json`, read
  on every call, never cached, never rendered by the pack. Absent = ON;
  `{"enabled": true}` = ON; `{"enabled": false}` = OFF; malformed JSON, a
  non-object, or a non-boolean `enabled` = OFF with one deduplicated stderr
  warning (`[maxoutputtokens-zai] …`). Project root is resolved from the
  plugin's own location (`__dirname/../..`, the session-progress / shell-guard
  precedent); logging is `console.error` with the same warn-once contract.
  The file is read **whenever the installed pack plugin is loaded**: a
  rendered copy stays on disk and keeps loading after the pack is deselected,
  because selecting the pack controls future rendering, not whether an
  installed copy runs.
- **Core shim**: keeps `{ id, server }` and an empty `chat.params` hook; no
  ceiling, no runtime-flag read, no import, no file I/O — and, since the
  second pass, **no vendor-branded token at all**. Its header says the policy
  moved to an overlay pack WITHOUT naming the pack, the pack plugin or the
  opt-out file, and points at `vh-agent-harness overlay list` and
  `vh-agent-harness guide`. (The first pass had named the pack in the header
  and its test REQUIRED that name; both now assert the opposite — see
  "RED → GREEN receipts".)
- **Core stream-stall doc** (`templates/core/docs/ai/stream-stall-recovery.md`):
  attributes the assignment to "the overlay pack that carries the
  output-token cap" / "that pack's plugin" / "that pack's README" and still
  states the missing-limit guard and the opt-out semantics (a project-owned
  file, read on every request whenever the installed pack plugin is loaded).
  The pack's name, the opt-out file name and the opt-out body live only
  outside core: the pack README, `README.agent.md`, the `example` recipe.
- **Default-in (D1)**: ledger decision `in`
  (`internal/cli/bootstrap_inventory_test.go`) + the frozen recipe
  (`templates/install/full-harness-profile.yml`). Recipe-only: fresh
  full-recipe installs get the pack; `--minimal` and every EXISTING install do
  not (the recipe is install-only and never reconciled) — `update` renders
  only the shim for them until `overlays: [zai-max-output-tokens]` is added by
  hand.
- **This repo (D6)**: `.vh-agent-harness/vh-harness-profile.yml` selects the
  pack; `make update` rendered `.opencode/plugins/maxoutputtokens-zai.js`.
- **Configurable surface**: `vh-agent-harness example
  .opencode/repo-configs/maxoutputtokens-zai.json` prints the opt-out recipe
  (new `templates/examples/` file; README table row mirrors it).

## Tree binding

HEAD `cfca9e278d23afee080f5ebef01beb97897a67c0` + the uncommitted working tree
below (this checkpoint is the 25th file and is not in its own manifest).

| File | State | sha256 |
|---|---|---|
| `templates/core/.opencode/plugins/maxoutputtokens.js` (shim) | edited | `00af54a0a8b2f6612a2d2af2064af84e7bb2ca40c602d870871da5ef15186d59` |
| `templates/overlays/zai-max-output-tokens/plugins/maxoutputtokens-zai.js` | new | `914155456462678af19c797cdf4dcfc6758eb73bdc367e5c8132abc00b945b45` |
| `templates/overlays/zai-max-output-tokens/opencode-append.jsonc` | new | `918f82608e7697d558ab6bbe39c379cb014259bea8df83e8b870e0369dff6ed0` |
| `templates/overlays/zai-max-output-tokens/README.md` | new | `1f2fec8fc78e194d07070ab50a674a2194a9a679484af7c0a2c513e619cd47a6` |
| `templates/examples/.opencode/repo-configs/maxoutputtokens-zai.json` | new | `cdb4727008bcfed86de6b3a0995026a514bdc4033c1048abeb333b6bc150e595` |
| `templates/install/full-harness-profile.yml` | edited | `e08ae684f945d68131b3b65400fcf9ffccc339ce749607c10b9e945cf013187e` |
| `templates/core/docs/ai/stream-stall-recovery.md` | edited | `62fbd9f00212489957e6e0afee8b3e35f6f844a6b93f254f770eacfd62f47061` |
| `tests/scripts/maxoutputtokens-plugin.test.js` | rewritten | `e987e1cc2b71b9c135f3a80d4c80750aa05d72cbb289f7c5b80d8f6957cfd6ea` |
| `tests/scripts/maxoutputtokens-zai.test.js` | new | `71e6dba4c5d3df224519d0a25f5ace98e995c9cd644eec7bb4162a8c353fce4c` |
| `internal/overlay/zai_max_output_tokens_pack_test.go` | new | `3535e379653d98d655ae7a8115661968246b04e314b313330c514db9c53d5081` |
| `internal/cli/zai_max_output_tokens_render_test.go` | new | `b80fd5215e914cdd5779a30ce95caec3fa073d2b3a1429a6eb94f35ead6d4151` |
| `internal/cli/testdata/maxoutputtokens-cfca9e2.js` (fixture) | new | `a775371f83b8deff13611f9be6feef45c8a97662cf9a8ddf2df50abfba1dc42a` |
| `internal/cli/bootstrap_inventory_test.go` | edited | `2d11ec146001f39603957191958b2952a742ab2205cf1f833b677763290fdc31` |
| `internal/cli/bootstrap_install_test.go` | edited | `7b56f9ca26d42df2a6e616702413bcc8ecf1554ac41b9aa9046d60739c6637ff` |
| `internal/cli/overlay_list_test.go` | edited | `d55b7b8149927fccfa85bd2a1f2f44621a6288133221fe1c549abd879ef91a12` |
| `internal/cli/example.go` (help text only) | edited | `355deac7c040f7865ba9d308b1929cda79d814cdbb8a2da083f59bf89089b476` |
| `internal/overlay/overlay_test.go` | edited | `434d0a4d026b1666161dc6a0a6da0f40392a43e8260b7da0fcdb3d31c53253be` |
| `internal/eslink/corpus_test.go` | edited (re-pin) | `deb0c9cc75e9412fa87bb544e03ae22bad37538eb4a5be22fb6bfe69e8aa9f6c` |
| `README.agent.md` | edited | `9403f4008d67d4ea2802d98873f5fc067066f3e35daf157779fad14f5e0e05f0` |
| `.vh-agent-harness/vh-harness-profile.yml` (D6) | edited | `76462793faea16421b366fedf99f22e3167e547f59da002fd75ffedf4e428017` |
| `.opencode/plugins/maxoutputtokens.js` | generated (`make update`) | `00af54a0a8b2f6612a2d2af2064af84e7bb2ca40c602d870871da5ef15186d59` |
| `.opencode/plugins/maxoutputtokens-zai.js` | generated (`make update`) | `914155456462678af19c797cdf4dcfc6758eb73bdc367e5c8132abc00b945b45` |
| `docs/ai/stream-stall-recovery.md` | generated (`make update`) | `62fbd9f00212489957e6e0afee8b3e35f6f844a6b93f254f770eacfd62f47061` |
| `.vh-agent-harness/origin-hashes.json` | generated (`make update`) | `8e204a21ad5536b80412e5bf5ce18311ced293574fbcd3bd4eaf406630297414` |

`git status --porcelain` before the first edit: empty (clean at `cfca9e2`).
At the start of the second pass: the same 25 paths as at the end of the first
pass, HEAD still `cfca9e2`, no file from another session. The cfca9e2 core
plugin (the last revision carrying the policy in core) had sha256
`a775371f83b8deff13611f9be6feef45c8a97662cf9a8ddf2df50abfba1dc42a`
(`git show cfca9e2:templates/core/.opencode/plugins/maxoutputtokens.js | sha256sum`);
the test fixture is byte-identical to it.

## RED → GREEN receipts

| Step | Command (all through `vh-agent-harness exec`) | RED | GREEN |
|---|---|---|---|
| First pass — pack plugin unit tests, written first | `node --test tests/scripts/maxoutputtokens-zai.test.js` | `ERR_MODULE_NOT_FOUND` for `templates/overlays/zai-max-output-tokens/plugins/maxoutputtokens-zai.js` — tests 1 / fail 1, exit 1 | 39 / 39 |
| First pass — shim tests, rewritten first and run against the cfca9e2 plugin | `node --test tests/scripts/maxoutputtokens-plugin.test.js` | tests 8 / pass 4 / **fail 4** — `Cannot assign to read only property 'maxOutputTokens'` at `maxoutputtokens.js:158` (×2), "must not carry the provider match pattern", "must name the pack" | 8 / 8 |
| First pass — Go registries, new pack dir present but no decision recorded | `go test ./internal/overlay -run TestKnownPacks -v` | FAIL ×3 — `KnownPacks: expected [… session-progress-pilot], got [… session-progress-pilot zai-max-output-tokens]`; `KnownPacksFor embedded-only count: got 9, want 8` (×2) | `go test ./internal/overlay` ok |
| First pass — same, inventory ledger | `go test ./internal/cli -run 'TestBootstrapInventory\|TestInstall_\|TestOverlayList\|TestActiveOverlays' -v` (targeted) | FAIL ×3 — `overlay "zai-max-output-tokens" is shipped but has NO default-in/default-out decision` (Coverage + the two synthetic tests cascading on `errs[0]`) | targeted set PASS; full `go test ./...` ok |
| First pass — eslink pin, new bytes on top of the old pin | `go test ./internal/eslink -run TestGate4 -v` | `corpus tree = 62 modules, want 61` (Gate 4 and Gate 4b) | PASS (Gate 4 + Gate 4b) |
| First pass — new seam tests (first run) | `go test ./internal/cli -run TestZaiMaxOutputTokens -v` (targeted) | 1 fail — my own fixture wrote a bare profile that dropped `backlog: true`, so doctor reported a transient `opencode.jsonc` drift (a test-fixture defect, not a product one); fixed by deriving the profile from the live one | all PASS |
| **Second pass** — flipped JS assertion (the header must NOT name the pack) + the new core-doc assertion, written BEFORE any template edit | `node --test tests/scripts/maxoutputtokens-plugin.test.js` | tests 9 / pass 7 / **fail 2** — `the core shim must not carry the vendor-branded token "provider token (also the pack and opt-out names)"`, `the core stream-stall doc must not carry the vendor-branded token "provider token …"` | 9 / 9 |
| **Second pass** — flipped Go assertion + the new core-doc test | `go test ./internal/overlay -run 'TestZaiMaxOutputTokens_Core' -v` | FAIL ×2 — shim: `must not carry the vendor-branded token /(?i)zai/`, `/(?i)maxoutputtokens-zai/`, `must say "moved out of the domain-free core into an overlay pack"`, `… "vh-agent-harness overlay list"`, `… "vh-agent-harness guide"`; doc: `/(?i)zai/`, `/(?i)maxoutputtokens-zai/`, `must still say "overlay pack that carries the output-token cap"`, `… "a project-owned opt-out file"`, `must leave the opt-out specifics to the pack README` | PASS, PASS |
| **Second pass** — acceptance grep | `git grep -n -i -E 'zai\|glm\|maxoutputtokens-zai' -- templates/core` | before the edit: 20 hits — shim 4 (header lines 6, 7, 8, 10), stall doc 8 (205, 211, 352, 476, 478, 479, 480, 493), `verify-chunk-timeout-backstop.js` 8 | after: **8 hits, all pre-existing** (`verify-chunk-timeout-backstop.js`, 8 at `cfca9e2` as well); shim **0** (2 at `cfca9e2`), stall doc **0** (0 at `cfca9e2`) |
| **Second pass** — both JS files | `node --test tests/scripts/maxoutputtokens-plugin.test.js tests/scripts/maxoutputtokens-zai.test.js` | — | **48 / 48, fail 0** |

### eslink digest — re-derived, then re-pinned

| | Value |
|---|---|
| Pin before the slice (twenty-second move, 2026-12-05) | `0c7cae03b5c3501a81377fe2a40c30cf2f2233e8082c78c0682741a883a3b179` — modules `61/46/15` |
| First pass: observed with the new bytes, pins untouched | `corpus tree = 62 modules, want 61`; then digest `9e2780cb53fdd0666d9d94b2287dcc6d8659389a23fb2e4890fb4624bf69e297` |
| First pass: counters derived by a temporary probe (deleted) BEFORE any pin was edited | modules `62/47/15`; edges `49/0/5`; L-join `14/3/32`; FIT 47 of 62; the same 14 update-op debt files + `compaction-primitives.js` UNKNOWN (the new unit imports only `node:` builtins, so no ledger edge was added) |
| Pin after the first pass (twenty-third move; NOT content-only — one module added) | `9e2780cb53fdd0666d9d94b2287dcc6d8659389a23fb2e4890fb4624bf69e297` — modules `62/47/15`, edges `49/0/5`, L-join `14/3/32` |
| **Second pass**: observed with the rewritten shim header, pin untouched | `corpus digest d222b2d4b3fafdf7b4bf0e35d17ab3a72ed14a4f088ae63b65d797e11ab6dc97 != pinned 9e2780cb…` (Gate 4 FAIL; Gate 4b PASS) |
| **Second pass**: counters re-derived by a temporary probe (deleted) BEFORE the pin was touched | IDENTICAL: modules `62/47/15`, edges `49/0/5`, L-join `14/3/32`, FIT 47 of 62, the same 14 update-op debt files + `compaction-primitives.js` UNKNOWN; the shim parses FIT with 2 named exports and 0 imports, exactly as before |
| **Pin after the second pass (twenty-fourth move; COMMENT-ONLY)** | `d222b2d4b3fafdf7b4bf0e35d17ab3a72ed14a4f088ae63b65d797e11ab6dc97` — only the shim's header comment bytes moved; Gate 3 ×2, Gate 4, Gate 4b, Gate 5, Gate 6 PASS |

## Gate receipts (final tree = HEAD `cfca9e2` + the manifest above)

Rows 1–9 below were run on a tree that differs from the final tree only in the
text of this checkpoint (its first-pass text was in place during the run). The
same commands were run once more after this rewrite; those outcomes are in the
slice closeout, not here — a file cannot carry the receipt of a run that
includes its own final bytes.

| # | Command | Scope | Outcome |
|---|---|---|---|
| 1 | `vh-agent-harness exec node --test tests/scripts/maxoutputtokens-plugin.test.js tests/scripts/maxoutputtokens-zai.test.js` | targeted (the two JS files) | tests 48, pass 48, fail 0 |
| 2 | `vh-agent-harness exec go test ./internal/overlay ./internal/cli ./internal/substrate ./internal/managedfile` | full (4 packages) | ok ×4 |
| 3 | `vh-agent-harness exec go test ./internal/eslink -run TestGate4 -v` | targeted (Gate 4 + 4b) | PASS, PASS |
| 4 | `vh-agent-harness exec gofmt -l .` | full | empty |
| 5 | `vh-agent-harness exec go vet ./...` | full | clean (no output) |
| 6 | `vh-agent-harness exec go test ./...` | full | 33 packages ok, 0 FAIL, exit 0 (`internal/cli` 305.0 s, fresh; `internal/permission` 16.4 s) |
| 7 | `vh-agent-harness exec make test-js` | full (`tests/scripts/*.test.js`) | tests 387, pass 386, fail 0, skipped 1 (pre-existing carried expectation, not this slice; 386 → 387 is the new core-doc test) |
| 8 | `vh-agent-harness exec ./bin/vh-agent-harness update --dry-run` (after `make build`) | full | preview before the render: 2 managed-overwrite — `.opencode/plugins/maxoutputtokens.js`, `docs/ai/stream-stall-recovery.md`, both in this slice; **no overwrite outside the slice**; preview on the final tree: `205 managed-unchanged, 10 project-preserved, 1 armed-merged, 1 armed-noop`, 0 overwrite |
| 9 | `vh-agent-harness exec make update` | full | `outcomes: 2 managed-overwrite, 203 managed-unchanged, 10 project-preserved, 1 armed-merged, 1 armed-noop`; `rendered-outputs.json` and `lineage.yml` not modified |
| 10 | `vh-agent-harness exec ./bin/vh-agent-harness doctor` | full | see "doctor verdict" below |

P0 baseline at `cfca9e2` (before any edit, first pass): `node --test
…maxoutputtokens-plugin.test.js` 21/21; `go test` of the 4 packages ok; eslink
TestGate4 PASS; `git status --porcelain` empty.

## Docker wire check (D7) — mock only, no secrets, no real provider call

Recipe: `docs/checkpoints/2026-12-05-maxoutputtokens-docker-live-check.md`
appendix, reproduced under `tmp/agent-runs/maxoutputtokens-overlay/docker/`
(deleted at closeout). Network `oc-maxtok-check-net` created with
`--internal` (`docker network inspect` → `internal=true driver=bridge`). The
only credential in any fixture is the dummy string `test`. The first pass ran
the same eight runs against the first-pass shim; **every run was repeated in
the second pass** against the final shim bytes, and only the second-pass
receipts are recorded here.

| Input | Value |
|---|---|
| opencode image | `ghcr.io/anomalyco/opencode@sha256:de0dcdfb45b47080f9c01770cdd1c7af514cc2fb3dcd6cc3253b792fadb92dfa` (id `sha256:226e49f9dea7c8fa5fd105a6c2797cbfcabd1e77b41e07b5d17a2142e38d79d1`, created 2026-11-17, amd64, `opencode --version` → `1.19.6`) |
| mock image | `node@sha256:4e5e4d771c83a7427bf92fa7706b43a3bb0e0374ff2583319a4af2e46e05e694` (id `sha256:026feb077a1c522e1539346e7b58803ea84a2e5a708fa0b323e5e268938e4554`, mock node `v22.23.5`) |
| docker | client 29.10.1, server 29.10.1 |
| shim in every run | `maxoutputtokens.js` sha256 `00af54a0a8b2f6612a2d2af2064af84e7bb2ca40c602d870871da5ef15186d59` (== template == rendered copy; `sha256sum` over all eight mounted copies printed this one value) |
| pack plugin (R2–R8) | `maxoutputtokens-zai.js` sha256 `914155456462678af19c797cdf4dcfc6758eb73bdc367e5c8132abc00b945b45` (== template == rendered copy; unchanged since the first pass) |

Every run: `opencode run -m <model> 'Reply with exactly: OK'`, exit 0, stdout
`OK`, exactly 2 requests (title + build). `max_tokens` below is the value in
the request body at the mock (`mock/out/log.jsonl`; line numbers are from the
second-pass log, whose order follows when the parallel runs arrived).

| Run | Project layout | Expected | Observed `max_tokens` (req 1 / req 2) |
|---|---|---|---|
| R1 | shim only | 32000 | **32000 / 32000** (log lines 2–3) |
| R2 | shim + pack, no opt-out | 131072 | **131072 / 131072** (10–11) |
| R3 | + `.opencode/repo-configs/maxoutputtokens-zai.json` = `{"enabled": false}` | 32000 | **32000 / 32000** (4–5) |
| R4 | + model `limit.output` 64000 | 64000 | **64000 / 64000** (6–7) |
| R5 | + `-e OPENCODE_EXPERIMENTAL_OUTPUT_TOKEN_MAX=50000` | 50000 | **50000 / 50000** (8–9) |
| R6 | + malformed opt-out file (`{not json`) | 32000 + warning | **32000 / 32000** (12–13); stderr carries exactly one warning line: `[maxoutputtokens-zai] opt-out file invalid at /work/.opencode/repo-configs/maxoutputtokens-zai.json (JSON Parse error: Expected '}'); the output-token cap is OFF for this project until the file is fixed or removed` |
| R7 | shim + pack, unmatched model (`other-provider/other-model`, limit 131072) | 32000 | **32000 / 32000** (14–15) |
| R8 (extra) | shim + pack, matched model with NO declared limit, no knob — the missing-limit guard's discriminating case (the pre-guard plugin would send 131072) | 32000 | **32000 / 32000** (16–17) |

Teardown: `r.sh down` → no container matching `oc-maxtok-check-`, no network
`oc-maxtok-check-net` left.

Limitation: this is the real opencode 1.19.6 binary against a mock endpoint in
a container — not this repo's host session and not a real provider.

## behavioral-closure

```behavioral-closure
verdict: proven
path: opencode 1.19.6 chat.params pipeline to the provider request — the pack plugin assigning max_tokens for a matched model with a declared limit
verifier: docker mock wire check, run R2 (mock log.jsonl lines 10-11 of the second-pass log)
command: vh-agent-harness exec bash tmp/agent-runs/maxoutputtokens-overlay/docker/r.sh run R2
result: proven
receipt: 2026-12-06 (second pass), HEAD cfca9e278d23afee080f5ebef01beb97897a67c0 + dirty tree — pack plugin sha256 914155456462678af19c797cdf4dcfc6758eb73bdc367e5c8132abc00b945b45, shim 00af54a0a8b2f6612a2d2af2064af84e7bb2ca40c602d870871da5ef15186d59, image ghcr.io/anomalyco/opencode@sha256:de0dcdfb45b47080f9c01770cdd1c7af514cc2fb3dcd6cc3253b792fadb92dfa — observed OUTCOME: 2 POSTs carrying max_tokens 131072 (seed without the pack: 32000, R1), exit 0, stdout OK; table "Docker wire check" above
```

```behavioral-closure
verdict: proven
path: the per-project opt-out file read by the pack plugin inside the real opencode process (project root resolved from the plugin's own location)
verifier: docker mock wire check, runs R3 (lines 4-5) and R6 (lines 12-13) of the second-pass log
command: vh-agent-harness exec bash tmp/agent-runs/maxoutputtokens-overlay/docker/r.sh run R3
result: proven
receipt: 2026-12-06 (second pass), HEAD cfca9e278d23afee080f5ebef01beb97897a67c0 + dirty tree — same plugin bytes as the fence above — observed OUTCOME: R3 ({"enabled": false}) 32000 / 32000 with the pack present (vs 131072 in R2); R6 (malformed file) 32000 / 32000 plus exactly one stderr warning line tagged [maxoutputtokens-zai]; both exit 0, stdout OK
```

```behavioral-closure
verdict: proven
path: the missing-limit guard on the wire — a matched model with no declared output limit keeps the runtime seed
verifier: docker mock wire check, run R8 (mock log.jsonl lines 16-17 of the second-pass log)
command: vh-agent-harness exec bash tmp/agent-runs/maxoutputtokens-overlay/docker/r.sh run R8
result: proven
receipt: 2026-12-06 (second pass), HEAD cfca9e278d23afee080f5ebef01beb97897a67c0 + dirty tree — same plugin bytes as the fence above — observed OUTCOME: 2 POSTs carrying max_tokens 32000 for zai-coding-plan/glm-5.4 declared without limit (the pre-guard plugin would send 131072), exit 0, stdout OK
```

```behavioral-closure
verdict: proven
path: the update seam over an existing install whose live core plugin is the cfca9e2 policy bytes — the managed overwrite lands the shim and no pack unit until the profile selects the pack
verifier: go test TestZaiMaxOutputTokens_UpgradeFromCfca9e2CorePluginLandsShim_PackStaysOptIn (real install/update/doctor seam in a temp dir, fixture pinned to sha256 a775371f83b8deff13611f9be6feef45c8a97662cf9a8ddf2df50abfba1dc42a)
command: vh-agent-harness exec go test ./internal/cli -run TestZaiMaxOutputTokens -v
result: proven
receipt: 2026-12-06 (second pass, re-run on the final shim bytes), HEAD cfca9e278d23afee080f5ebef01beb97897a67c0 + dirty tree — PASS x6 (the six TestZaiMaxOutputTokens_* seam tests), also inside the full go test ./... ok: live file == shim bytes after update, origin store == sha256 of the shim, pack unit absent until overlays: selects it, then present byte-identical and doctor HEALTHY
```

```behavioral-closure
verdict: inconclusive
path: this repo's running OpenCode host session — a GLM model under zai-coding-plan still receiving maxOutputTokens 131072 after make update
verifier: none available to this session (a host restart is operator-only and no real provider call is permitted)
command: not run — mechanism only: make update lists zai-max-output-tokens among the active overlays and .opencode/plugins/maxoutputtokens-zai.js is rendered byte-identical (sha256 914155456462678af19c797cdf4dcfc6758eb73bdc367e5c8132abc00b945b45)
result: skipped
receipt: mechanism-level only, 2026-12-06, HEAD cfca9e278d23afee080f5ebef01beb97897a67c0 + dirty tree — the running host still holds the plugin bytes it loaded at startup (the former core policy, so 131072 continues until a restart); the post-restart outcome on the host was NOT observed
```

The three docker fences and the seam fence cite outcome observations; the
last fence is mechanism-only and is declared `skipped`, not `proven`.

## Draft migration row (for the releaser-owned migration note — NOT authored here)

| Change | Action |
|---|---|
| **NEW embedded overlay pack `zai-max-output-tokens` (default-in for fresh full-recipe installs); the model-specific output-token cap leaves the core plugin** (`<sha>`): `.opencode/plugins/maxoutputtokens.js` becomes an inert compatibility shim. The policy — assign `min(131072, model.limit.output, OPENCODE_EXPERIMENTAL_OUTPUT_TOKEN_MAX when a positive integer)` for a model whose `<providerID>/<modelID>` key matches `/zai-coding-plan/i` or `/glm/i`; a matched model with no declared limit is left untouched — now ships as `.opencode/plugins/maxoutputtokens-zai.js`, rendered only where the pack is selected. Per-project opt-out: `.opencode/repo-configs/maxoutputtokens-zai.json` with `{"enabled": false}`, read whenever the installed pack plugin is loaded. | **Existing installs lose the cap on `update`** (matched models fall back to the runtime's own allowance — the declared model limit bounded by 32,000, or by `OPENCODE_EXPERIMENTAL_OUTPUT_TOKEN_MAX` when it is a positive integer) until they add `overlays: [zai-max-output-tokens]` under `overlays:` in `.vh-agent-harness/vh-harness-profile.yml`, run `vh-agent-harness update`, and restart opencode. Opt out with the file — never by editing the plugin or deselecting the pack. `install --minimal` installs never receive the pack. **Classification: MINOR or MAJOR — open.** |

Watch-outs for the note:

1. Existing installs silently fall back from 131,072 to the runtime's own
   allowance — the declared model limit bounded by 32,000, or by
   `OPENCODE_EXPERIMENTAL_OUTPUT_TOKEN_MAX` when it is a positive integer — on
   `update`, because the managed overwrite lands the inert shim, until the
   pack is selected by hand. The recipe is never reconciled into an existing
   profile. No `doctor` hint exists for this yet (a detect-and-suggest check
   is planned as a separate commit).
2. **Preserved copies keep running.** A core `maxoutputtokens.js` that was
   hand-edited, deleted after the platform wrote it, or has no origin record
   is NOT overwritten: the former policy keeps running beside the shim and
   the pack, and two active writers then decide by plugin load order. Compare
   the installed file with `templates/core/.opencode/plugins/maxoutputtokens.js`;
   reconcile or delete deliberately.
3. **The opt-out is a file, and it is read whenever the pack plugin is
   loaded.** Deselecting the pack is not a disable (its rendered plugin stays
   on disk, keeps loading and keeps reading the opt-out file; `doctor` does
   not report it): selecting the pack controls future rendering only. An edit
   to the pack unit is overwritten on every `update`. The file is not
   gitignored — a committed copy opts the whole repository out. A malformed,
   non-object or wrong-typed file counts as OFF with one stderr warning.
   "No policy at all" holds only for a fresh install that never received the
   plugin and has no preserved legacy policy.
4. **Missing-limit guard is new** relative to the `f5285f7`/`cfca9e2` core
   plugin: a matched model with no declared output limit now keeps the
   runtime seed where the former plugin assigned the rule default. On a host
   the limit may come from a model registry rather than the config (not
   observed here).
5. A running opencode session keeps the plugins it loaded at startup: restart
   opencode after `update`.
6. The core shim and the core stream-stall doc name nothing vendor-branded:
   they say the policy moved to an overlay pack and point at
   `vh-agent-harness overlay list`. The pack's name and the opt-out file name
   must be quoted from this note or the pack README, not from core.

## Scope limits (what this slice did NOT do)

- No migration note (releaser-owned at release prep) — only the draft row above.
- No change to the ceiling (131072), the matching regexes, or the formula; no
  change to the overflow or compaction budget; `chunk-timeout-backstop.js`
  untouched (including its pre-existing vendor literals, which are out of
  scope).
- No operator config change: this repo's opt-out file was NOT created; the
  only operator-state edit is the D6 profile entry.
- No `.gitignore` change (the opt-out file is deliberately not ignored).
- No feature-key change in the diff: `git diff -- .vh-agent-harness/vh-harness-profile.yml
  templates/install/full-harness-profile.yml` shows exactly `+1` and `+4`
  lines, all under `overlays:`; no `features:` key is added or changed
  anywhere, and `featurePackMap` is untouched. "Default-in" is the frozen
  recipe's `overlays:` list only — this pack has no feature key and no
  pilot-style platform-default activation.
- No vendor-branded identifier under `templates/core`: enforced for the two
  core files this slice touches by the two flipped tests plus the
  `vendorBrandedTokenPatterns` check, and measured by the `git grep`
  acceptance line. There is no corpus-wide domain-free check in this repo;
  older vendor literals in other core files are not this slice's.
- No `doctor` detect-and-suggest check for existing installs (settled
  decision: a separate second commit).
- No orphan reporting or cleanup for a deselected pack unit (existing v0
  limitation; pinned as current behaviour by the deselect test).
- No change to the auto-classifier pack's mentions of `maxoutputtokens.js`
  (still true: the file exists and auto-loads) nor to historical
  `researches/*` and 2026-07 checkpoint mentions.
- The host live path was not exercised (no restart, no real provider call).

## Findings

- **Deselecting a pack leaves its unit loading and doctor stays silent.**
  source=`TestZaiMaxOutputTokens_DeselectingPackLeavesInstalledCopyInPlace`,
  confidence=high, type=fact. This is the mechanical reason the opt-out is a
  project-owned file, and why "pack selected" must never be written as
  "plugin runs".
- **The pack unit is `overlay_extension`: an edit is overwritten and a
  deletion restored on every update.** source=
  `TestZaiMaxOutputTokens_PackUnitEditIsOverwritten_DeleteIsRestored`,
  confidence=high, type=fact.
- **The shim is `platform_managed`: an edited copy is preserved, a deleted one
  stays absent.** source=
  `TestZaiMaxOutputTokens_ShimEditedCopyPreserved_DeletedCopyStaysAbsent`,
  confidence=high, type=fact. Consequence: a preserved legacy copy may keep
  running the former policy.
- **The first pass's "domain-free shim" claim was under-checked.** Its test
  excluded the match patterns and the ceiling but REQUIRED the shim to name
  the vendor-branded pack; `templates/core` therefore gained 4 + 8
  vendor-named lines. source=first commit review (`C-F1`/`D-F1`) and the RED
  run of the flipped assertions, confidence=high, type=fact. Fixed in the
  second pass; the flipped tests now fail on `zai`, `glm` and
  `maxoutputtokens-zai` in either core file.
- **The new unit adds no eslink ledger edge, and the header rewrite is
  comment-only.** source=the two temporary probe outputs (edges `49/0/5`
  unchanged; counters identical before and after the rewrite), confidence=high,
  type=fact.
- **The running host session still executes the former core policy until a
  restart.** source=plugins load at server start (documented behaviour; not
  observed on this host), confidence=medium, type=inference.
- **On this host `glm-5.4` has no model entry in the opencode config, so its
  output limit comes from a registry** (per the 2026-12-05 checkpoints;
  not re-inspected — the user config was not opened). If that limit were
  absent the guard would leave 32,000. confidence=low, type=assumption.

## Contradictions

- **The original mission asked the shim header to name the
  `zai-max-output-tokens` pack; the first commit review blocked exactly that**
  (option (a) chosen: no vendor-branded literal under `templates/core`, no
  waiver). The follow-up decision supersedes the mission text: the header now
  points at `vh-agent-harness overlay list` / `guide` without naming the pack.
- **The original mission asked to keep the opt-out file semantics in the core
  doc; the review moved the specifics out of core.** The second pass keeps the
  semantics (a project-owned file, read on every request whenever the
  installed pack plugin is loaded; absent = ON; opted out = the request keeps
  core's allowance) and leaves the file name and the `{"enabled": false}` body
  to the pack README, `README.agent.md` and the example recipe.
- **Mission test group 4 ("env knob 50000 → 50000 with and without a declared
  limit") vs the missing-limit guard** (required behaviour, the card, the
  brief): with no declared limit the guard forbids the plugin from writing.
  Not a real conflict on the wire — the runtime itself seeds
  `min(undefined, 50000) || 50000 = 50000`, so the request still carries
  50000. Resolution: the guard is implemented exactly; the "without a declared
  limit" case seeds the output with the runtime's own value and proves with a
  frozen object that the plugin did not write; group 6 pins that seed 32000 +
  knob 50000 + no declared limit stays 32000.
- **Mission: the stall doc "names the core plugin in its first paragraph"** —
  its first paragraph names the core `chunk-timeout-backstop` plugin; the
  output-cap plugin is named at "Output allowance versus the context-overflow
  budget" and under "Cross-references". Those were the statements updated.
- **Brief §7 D3/D5 are superseded by the operator decisions** (regex
  semantics kept; malformed file = OFF). Implemented per the decisions.
- **The stall doc's flag paragraph said the reserve exceeds the request "or
  not declared"** — false under the missing-limit guard (an undeclared limit
  now leaves the runtime seed, so the two are equal). Corrected in the first
  pass; flagged here because it is a behavioural statement, not only an
  attribution.

## Verification

| Claim | Verifying command/output | Verified |
|---|---|---|
| Tree clean at dispatch (first pass) | `vh-agent-harness exec git status --porcelain` → empty; `git rev-parse HEAD` → `cfca9e278d23afee080f5ebef01beb97897a67c0` | yes |
| Second pass started from the same 25 paths, nothing from another session | `git status --porcelain -uall` → the 25 paths of the manifest + this checkpoint | yes |
| Fixture equals the cfca9e2 core plugin | `git show cfca9e2:templates/core/.opencode/plugins/maxoutputtokens.js \| diff - internal/cli/testdata/maxoutputtokens-cfca9e2.js && echo FIXTURE_IDENTICAL` → `FIXTURE_IDENTICAL`; sha256 `a775371f…` (first pass; file untouched since) | yes |
| Rendered twins equal the templates | `cmp` of the three pairs → no output; `sha256sum` of template and rendered pairs → identical hashes (manifest above) | yes |
| No vendor-branded token in the shim or the core stall doc | `git grep -c -i -E 'zai\|glm\|maxoutputtokens-zai' -- templates/core` → only `verify-chunk-timeout-backstop.js:8` (unchanged since `cfca9e2`); shim 0, doc 0; `TestZaiMaxOutputTokens_CoreShimIsDomainFreeAndInert` + `…CoreStallDocCarriesNoVendorBrandedToken` PASS; JS "…carries no vendor-branded token" ×2 PASS | yes |
| Dry-run showed no overwrite outside the slice | second-pass `update --dry-run` before the render → 2 overwrites: `.opencode/plugins/maxoutputtokens.js`, `docs/ai/stream-stall-recovery.md` | yes |
| All gates green on the final tree | table "Gate receipts" (+ the post-rewrite re-run in the closeout) | yes |
| Wire values R1–R8 | `mock/out/log.jsonl` lines 2–17 (reproduced in the table) | yes |
| Network isolated | `docker network inspect oc-maxtok-check-net --format …` → `internal=true driver=bridge` | yes |
| Docker objects removed | `r.sh down` → empty leftover lists | yes |
| No `features:` change in the diff | `git diff --stat` on the two profiles → `1 +` and `4 ++++`; `git diff -U1` shows only `overlays:` lines | yes |
| Example recipe still a valid opt-out file after the rewording | `jq -c '{enabled, keys: (keys\|length)}' …maxoutputtokens-zai.json` → `{"enabled":false,"keys":6}`; JS test "(8) the shipped `vh-agent-harness example` recipe is a valid opt-out file" PASS | yes |
| This repo keeps 131,072 on the host after a restart | not verified (operator-only restart; no real provider call) | no |

## Docs that mention the plugin

| Doc | Updated? |
|---|---|
| `README.agent.md` — "Shipped overlay packs" (pack bullet, count eight → nine, summary sentence), "Configurable files" table (opt-out row; second pass: "read whenever the installed pack plugin is loaded … selecting the pack controls future rendering"), "Output-cap opt-out" section (second pass: the loaded-plugin sentence, the qualified "no policy" statement, and the `{"enabled": false}` fallback that now names the experimental flag), the `cfca9e2` pointer bullet (names the pack) | yes |
| `templates/core/docs/ai/stream-stall-recovery.md` (+ rendered `docs/ai/stream-stall-recovery.md`) — first pass: attribution moved to the pack plugin, opt-out + missing-limit mentioned, the flag paragraph corrected; second pass: every vendor-branded name removed (three passages), the "no policy" statement qualified, opt-out specifics left to the pack README | yes |
| `templates/overlays/zai-max-output-tokens/README.md` (served by `overlay docs`) — second pass: the fallback sentence names the experimental flag and qualifies preserved copies; "on" is scoped to a project where the plugin is installed and loaded | new |
| `templates/examples/.opencode/repo-configs/maxoutputtokens-zai.json` (`vh-agent-harness example`) — second pass: `//_requires` no longer says "with the pack unselected no plugin reads it"; `//_purpose` fallback names the experimental flag | new |
| `templates/overlays/auto-classifier-pilot/README.md:1254`, `opencode-append.jsonc:5`, `plugins/auto-tool-gate.js:117` — "…and `maxoutputtokens.js` all load automatically" | no — still true (the shim exists and auto-loads) |
| `docs/checkpoints/2026-12-05-maxoutputtokens-assign-model-limit.md`, `…-docker-live-check.md`, `2026-07-25-stall-disposition-config-first.md` | no — dated historical records |
| `researches/sources/2026-11-08-eslink-o4-grammar-variant-map.md`, `researches/decisions/2026-07-05-commit-gate-shared-file-coupling.md` | no — historical research records |
| `templates/migrations/v0.21.0.md`, `v0.30.0.md`, `v0.32.0.md` | no — released notes; the next note owes the draft row above |

## doctor verdict

`vh-agent-harness exec ./bin/vh-agent-harness doctor` on HEAD `cfca9e2` + the
manifest above (observed before this checkpoint was rewritten, with the same
five fences in place; re-run after the rewrite — the outcome is in the slice
closeout, for the reason given under "Gate receipts"):

- `result: HEALTHY`, exit 0 — `summary: 0 problem(s), 1 warning(s)`.
- `behavioral-closure PASS 163 artifact(s) scanned; every behavioral-closure
  declaration is internally consistent` (the five fences above included; the
  mechanism-only host fence is `verdict: inconclusive` / `result: skipped`).
- `managed-drift PASS 180 managed file(s) in sync`.
- The single warning is `cohort-links WARN` — 3 "adopter-internal proven
  broken link(s)" under `.opencode/node_modules/yaml/dist/cli.mjs` plus 1104
  unknown findings (never a failure basis). Not touched by this slice: those
  files and the scanner are byte-identical to HEAD, so the finding is
  independent of it (inference from unchanged inputs, not a re-run at HEAD).
