# 2026-12-05 — maxoutputtokens: live wire receipt (docker) and real-endpoint acceptance

Follow-up to `2026-12-05-maxoutputtokens-assign-model-limit.md`, which left the
live-path crux as `not-demonstrable`. Two verification slices by `build`: the
real OpenCode binary run in docker against a mock endpoint, then one
operator-approved request to the real configured endpoint. The docker runs were
taken at HEAD `f5285f7`. While this slice was in progress another session
landed `f724d93` (a release-tag fix that does not touch the plugin), so this
checkpoint is uncommitted at HEAD `f724d93` when written; the commit goes
through `/commit-review` → `committer`. No source file changed in either
slice, and this slice ran no git mutation.

## Tree binding and environment receipt

| Item | Value |
|------|-------|
| HEAD under test | `f5285f72951fadcf6e540fda0a19db98e4ecb4bd` (HEAD during the docker runs). The current HEAD `f724d93` descends from it and carries identical plugin bytes (`git show f724d93:<both plugin paths> \| sha256sum` → the same new hash) |
| Plugin sha256, old (`git show 4f60a4e:templates/core/.opencode/plugins/maxoutputtokens.js`) | `5b7ae30269f17eaa9545d51346a0d73cdf6afb269482d2eab3d26deddaaf938b` |
| Plugin sha256, new (`git show f5285f7:templates/core/.opencode/plugins/maxoutputtokens.js`) | `a775371f83b8deff13611f9be6feef45c8a97662cf9a8ddf2df50abfba1dc42a` |
| Same new bytes in | the rendered copy at that commit (`git show f5285f7:.opencode/plugins/maxoutputtokens.js`) and the working tree (`.opencode/plugins/maxoutputtokens.js`), checked before and after the runs |
| OpenCode image | `ghcr.io/anomalyco/opencode:1.19.6` |
| Image repo digest | `sha256:de0dcdfb45b47080f9c01770cdd1c7af514cc2fb3dcd6cc3253b792fadb92dfa` |
| Image local ID | `sha256:226e49f9dea7c8fa5fd105a6c2797cbfcabd1e77b41e07b5d17a2142e38d79d1` (created 2026-11-17T07:20:15Z, linux/amd64, `ENTRYPOINT ["opencode"]`, no user set, Alpine 3.24.4) |
| `opencode --version` in the container | `1.19.6` |
| `opencode --version` on the host (`vh-agent-harness exec opencode --version`) | `1.19.6` |
| Docker | client and server 29.10.1 |
| Mock image | `node:22-alpine`, digest `sha256:4e5e4d771c83a7427bf92fa7706b43a3bb0e0374ff2583319a4af2e46e05e694` (node v22.23.5) |
| Network | user-defined bridge, `--internal` (`docker network inspect oc-maxtok-check-net` → `internal=true`) |

Setup: an internal docker network holds two containers. The first is the
official OpenCode image with a scratch project mounted read-only and copied to
`/work`. The second is a Node mock that answers `POST /<run>/v1/chat/completions`,
appends one JSON line per request to a log, and returns a short SSE stream. The
scratch project defines provider `zai-coding-plan` (`npm:
"@ai-sdk/openai-compatible"`, `options.baseURL` pointing at the mock, `apiKey:
"test"`) with model `glm-5.4` (`limit: { context: 1000000, output: 131072 }`)
and holds exactly one plugin under `.opencode/plugins/`. Each run is a fresh
container of `opencode run -m zai-coding-plan/glm-5.4 'Reply with exactly: OK'`.
The only API key present in any container was the literal dummy `test`.

## Results

Every completed run exited 0 with stdout `OK`. Every run sent exactly two
requests. Request 1 is the session-title request (3 messages, no tools) and is
sent first; request 2 is the main build request (2 messages, 10 tools).

| Run | Plugin variant | Env knob | `limit.output` | Wire `max_tokens` (req 1 / req 2) | Mock HTTP status | Requests | Errors |
|-----|----------------|----------|----------------|------------------------------------|------------------|----------|--------|
| R1 | none | – | 131072 | 32000 / 32000 | 200, 200 | 2 | none |
| R2 | old (`4f60a4e`) | – | 131072 | 32000 / 32000 | 200, 200 | 2 | none |
| R3 | new (`f5285f7`) | – | 131072 | 131072 / 131072 | 200, 200 | 2 | none |
| R4 | new | `OPENCODE_EXPERIMENTAL_OUTPUT_TOKEN_MAX=50000` | 131072 | 50000 / 50000 | 200, 200 | 2 | none |
| R5 | new | – | 64000 | 64000 / 64000 | 200, 200 | 2 | none |
| R6 | old, `--print-logs --log-level DEBUG` | – | 131072 | 32000 / 32000 | 200, 200 | 2 | none (log: models.dev fetch ERROR, npm-install WARN) |
| R7 | new, `--print-logs --log-level DEBUG` | – | 131072 | 131072 / 131072 | 200, 200 | 2 | same log lines |
| R8 | old | `OPENCODE_EXPERIMENTAL_OUTPUT_TOKEN_MAX=100000` | 131072 | 65536 / 65536 | 200, 200 | 2 | none |

- R1–R5 are the requested matrix. R6 and R7 repeat R2 and R3 with debug logs
  and matched them. R8 was added to show that the old plugin loads and acts in
  this setup: its 65536 cap applied to a seed above 65536.
- Attempted, not a result: a first R1 attempt exited 1 with
  `Error: getaddrinfo EAI_AGAIN mock` because the mock container had no
  network alias (author setup error). No request reached the mock. Fixed and
  re-run in a fresh container.
- Raw evidence, R1 against R3. Two independent reads agree: the mock's log
  line and a separate parse of the saved raw body.
  - Top-level keys, request 1: `model, max_tokens, messages, stream,
    stream_options`. Request 2: `model, max_tokens, thinking, messages, tools,
    tool_choice, stream, stream_options`.
  - `model` is `glm-5.4` and `stream` is `true` on every request.
  - `max_tokens` is 32000 on both R1 requests and 131072 on both R3 requests.
  - `max_completion_tokens` is absent everywhere. Request 2 also carries
    `thinking: {"type":"enabled","clear_thinking":false}`,
    `tool_choice: "auto"` and `stream_options: {"include_usage": true}`.
- Debug log (R7): `llm runtime selected llm.runtime=ai-sdk
  llm.provider=zai-coding-plan llm.model=glm-5.4`. The title stream
  (`small=true agent=title`) precedes the build stream (`small=false
  agent=build`). No "plugin loaded" line exists at DEBUG. The only
  plugin-related lines are non-fatal: `ERROR Failed to fetch models.dev`
  (timeout) and `WARN background dependency install failed` for
  `/root/.config/opencode` and `/work/.opencode` (the registry is unreachable
  on an internal network).

## Stage 2 — real endpoint acceptance (one request)

Approved by the operator. A script read the user-level OpenCode config
(`opencode.json`) in-process, with the path resolved from `os.homedir()`, took
`.provider["zai-coding-plan"]`, and sent ONE non-streaming
`POST {baseURL}/chat/completions` with `max_tokens: 131072`. No key, header
value or token was printed, written, or placed on a command line. The script
directory was deleted after the run. The script exited 0; no control request
was needed.

Output as printed, verbatim except the two abbreviated endpoint values:

```text
config_file: opencode.json
provider_entry: present (provider.<id>)
npm: @ai-sdk/openai-compatible (source: fixture (vendored models.dev value))
provider_option_keys: baseURL, apiKey, chunkTimeout
endpoint_host: <withheld in this record: operator-side relay host, not api.z.ai>
endpoint_pathname: <withheld in this record: relay route>/relay/api.z.ai/api/coding/paas/v4/chat/completions
custom_headers: 0
auth: apiKey-literal
model_entry: absent (api id = key)
model_limit_output_in_config: not set
[primary] sent: model=glm-5.4 max_tokens=131072 stream=false
[primary] http_status: 200
[primary] content_type: application/json; charset=UTF-8
[primary] elapsed_ms: 3991
[primary] usage: {"completion_tokens":87,"completion_tokens_details":{"reasoning_tokens":84},"prompt_tokens":17,"prompt_tokens_details":{"cached_tokens":0},"total_tokens":104}
[primary] assistant_text: "OK"
summary: {"provider":"zai-coding-plan","model_key":"glm-5.4","requests":[{"label":"primary","model":"glm-5.4","max_tokens":131072,"stream":false,"elapsed_ms":3991,"status":200,"content_type":"application/json; charset=UTF-8","usage":{"completion_tokens":87,"completion_tokens_details":{"reasoning_tokens":84},"prompt_tokens":17,"prompt_tokens_details":{"cached_tokens":0},"total_tokens":104},"assistant_text":"OK"}],"npm":"@ai-sdk/openai-compatible","npm_source":"fixture (vendored models.dev value)","endpoint":{"host":"<withheld in this record>","pathname":"<withheld in this record>/relay/api.z.ai/api/coding/paas/v4/chat/completions"},"auth":"apiKey-literal","custom_header_count":0,"model_sent":"glm-5.4","classification":"accepted","request_count":1}
```

Two values are abbreviated in this record only: the relay host name and the
relay route segment. The host name appears in no tracked file, and
`docs/coordination/AGENTS.md` lists private hostnames among things not to
commit. Add them here if committing them is intended.

What the output says:

- The configured `baseURL` is not Z.ai's origin. It is an operator-side relay
  whose path routes to `api.z.ai/api/coding/paas/v4`. The 200 was returned by
  that relay.
- The config has no `npm`, so the request shape came from the vendored
  models.dev fixture value for this provider (`@ai-sdk/openai-compatible`).
- The config has no model entry for `glm-5.4`. On the host the model's `limit`
  therefore comes from the registry at run time; that value was not observed.
- The request body was minimal and built by hand (no `thinking`, no tools),
  not produced by OpenCode.
- Usage reported `completion_tokens: 87`, of which `reasoning_tokens: 84`.

## Scope limits (what this does not demonstrate)

- No real generation of that length. Nothing here shows a generation longer
  than 32k output tokens; the real request produced 87 completion tokens.
- The host installation was not exercised. The docker runs loaded exactly one
  plugin from a scratch project. The host's other plugins and their
  `chat.params` hooks were not loaded, so the value the host installation puts
  on the wire was not observed.
- The live provider config was not replicated in the docker runs. Provider and
  model limits came from the scratch `opencode.json`; the container could not
  reach models.dev.
- Each configuration ran once. Only the old and new plugin variants ran twice
  (R6 and R7, with debug logs, matching).
- The `ai-sdk` path only. 1.19.6 selected `llm.runtime=ai-sdk`. The vendored
  v1.18.5 snapshot also contains a native request path, which was not
  exercised, and no 1.19.6 source was read.
- Environment parity. The container ran as root with an empty HOME, the
  scratch project was not a git repo (session `projectID=global`), and each run
  used the default `build` agent, the default variant, one prompt, and no
  tool-call turns.
- Real endpoint. The 200 came from the configured endpoint, an operator-side
  relay in front of `api.z.ai`. Whether the relay forwards `max_tokens`
  unchanged to Z.ai was not observed.

## Crux declarations

Each fence is one crux. Any `proven` below is structural completeness only: a
declaration consistent with what was observed, never proof beyond it.

**Crux 1 — OpenCode-side wire (the live-path crux of the earlier checkpoint)**

```behavioral-closure
verdict: proven
path: real opencode 1.19.6 binary in the official image — the chat.params assignment reaching the outgoing provider request as max_tokens for zai-coding-plan/glm-5.4
verifier: docker recipe in the appendix — run R3 (new plugin) with run R1 (no plugin) as the baseline; a mock OpenAI-compatible endpoint on an internal docker network records each wire body
command: vh-agent-harness exec bash tmp/opencode-docker-check/r.sh run R3
result: proven
receipt: HEAD f5285f72951fadcf6e540fda0a19db98e4ecb4bd — plugin mounted sha256 a775371f83b8deff13611f9be6feef45c8a97662cf9a8ddf2df50abfba1dc42a, image ghcr.io/anomalyco/opencode:1.19.6 at sha256:de0dcdfb45b47080f9c01770cdd1c7af514cc2fb3dcd6cc3253b792fadb92dfa — exit 0, 2 requests received, max_tokens 131072 on both (title and build); baseline R1 exit 0, 2 requests, max_tokens 32000 on both
```

**Crux 2 — real endpoint acceptance of `max_tokens: 131072`**

```behavioral-closure
verdict: proven
path: the operator's configured zai-coding-plan endpoint (an operator-side relay in front of api.z.ai) answering a non-streaming chat-completions request that carries max_tokens 131072 for glm-5.4
verifier: Stage 2 script in the appendix — one POST to the configured baseURL with the configured key, read in-process from the user-level OpenCode config
command: vh-agent-harness exec node tmp/opencode-real-endpoint-check/check.mjs
result: proven
receipt: 2026-12-05, not tree-bound (no repo code on the path) — exit 0, 1 request sent, HTTP 200, usage total_tokens 104, assistant text "OK"; no control request was needed
```

**Crux 3 — end-to-end user-visible outcome (a single generation longer than
32k output tokens completing in a real session on the real endpoint)**

```behavioral-closure
verdict: inconclusive
path: end-to-end user-visible outcome — a single generation longer than 32000 output tokens completing in a real OpenCode session on the real endpoint with the plugin enabled
verifier: none run — deliberately not exercised (cost of a greater-than-32k-token generation)
command: not run
result: not-demonstrable
```

## Command receipts

The scratch directories were deleted after the runs, so these compact receipts
in this file are the retained record (command, outcome, tree binding).

Crux 1:

```text
vh-agent-harness exec bash tmp/opencode-docker-check/r.sh run R3
  → exit=0, stdout "OK"; mock log: run R3, 2 requests, max_tokens 131072 and 131072, HTTP 200
vh-agent-harness exec bash tmp/opencode-docker-check/r.sh run R1
  → exit=0, stdout "OK"; mock log: run R1, 2 requests, max_tokens 32000 and 32000, HTTP 200
tree binding: HEAD f5285f72951fadcf6e540fda0a19db98e4ecb4bd
  plugin mounted in R3 = sha256 a775371f83b8deff13611f9be6feef45c8a97662cf9a8ddf2df50abfba1dc42a (checked before the run)
  image = ghcr.io/anomalyco/opencode:1.19.6 at sha256:de0dcdfb45b47080f9c01770cdd1c7af514cc2fb3dcd6cc3253b792fadb92dfa
```

Crux 2:

```text
vh-agent-harness exec node tmp/opencode-real-endpoint-check/check.mjs
  → exit 0; 1 request; http_status 200; usage total_tokens 104; assistant_text "OK"
binding: not tree-bound (no repo code on the path); inputs = the user-level
  OpenCode config as read at run time on 2026-12-05
```

## Verification

| Claim | Verifying command/output | Verified |
|-------|--------------------------|----------|
| Old and new plugin hashes; new bytes identical in template, rendered copy and working tree | `git show <rev>:<path> \| sha256sum` (three forms) and `sha256sum .opencode/plugins/maxoutputtokens.js` → `5b7ae302…` for the old file, `a775371f…` for the new file and both of its copies | yes |
| Image identity and versions | `docker image inspect ghcr.io/anomalyco/opencode:1.19.6` → digest `de0dcdfb…`, id `226e49f9…`; `docker run --rm --network none <image> --version` → `1.19.6`; `vh-agent-harness exec opencode --version` → `1.19.6` | yes |
| Network isolated | `docker network inspect oc-maxtok-check-net` → `internal=true`; container log shows failed egress to models.dev and registry.npmjs.org | yes |
| R1 (no plugin) → 32000 | `r.sh run R1` → exit 0; mock log: 2 × `max_tokens: 32000`, HTTP 200 | yes |
| R2 (old plugin) → 32000 | `r.sh run R2` → exit 0; mock log: 2 × 32000 | yes |
| R3 (new plugin) → 131072 | `r.sh run R3` → exit 0; mock log: 2 × 131072; separate parse of the saved bodies agreed | yes |
| R4 (env knob 50000) → 50000 | `r.sh run R4 -e OPENCODE_EXPERIMENTAL_OUTPUT_TOKEN_MAX=50000` → exit 0; 2 × 50000 | yes |
| R5 (`limit.output` 64000) → 64000 | `r.sh run R5` → exit 0; 2 × 64000 | yes |
| R6 and R7 repeat R2 and R3 | `OC_RUN_FLAGS="--print-logs --log-level DEBUG" r.sh run R6` (and `R7`) → 32000 and 131072 | yes |
| R8 (old plugin, knob 100000) → 65536 | `r.sh run R8 -e OPENCODE_EXPERIMENTAL_OUTPUT_TOKEN_MAX=100000` → exit 0; 2 × 65536 | yes |
| Runtime selected `ai-sdk` | R7 stderr: `llm runtime selected llm.runtime=ai-sdk llm.provider=zai-coding-plan llm.model=glm-5.4` | yes |
| Real endpoint accepted `max_tokens: 131072` | `vh-agent-harness exec node tmp/opencode-real-endpoint-check/check.mjs` → `http_status: 200`, `request_count` 1, assistant text `OK` | yes |
| No secret reached the session | the script prints a whitelist; config read in-process only; the printed lines were reviewed; scratch deleted | yes |
| The old plugin makes the current test file fail at import | scratch copy of `tests/scripts/maxoutputtokens-plugin.test.js` pointed at `git show 4f60a4e:templates/core/.opencode/plugins/maxoutputtokens.js`, run with `node --test` → `SyntaxError: The requested module './old-plugin.js' does not provide an export named 'createChatParamsHook'`, `tests 1 / fail 1`, exit 1 | yes |
| Only the two checkpoint paths are dirty from this slice | `git status --porcelain` before: ten files modified by another session. After: only this file (new) and the edited earlier checkpoint, because that session committed its ten files as `f724d93` during this slice. This slice ran no git mutation | yes |
| This file's crux declarations are consistent | `vh-agent-harness exec ./bin/vh-agent-harness doctor` → `behavioral-closure PASS 157 artifact(s) scanned`, `summary: 0 problem(s), 1 warning(s)` (the pre-existing `cohort-links` WARN), `result: HEALTHY` (157 is the number of `.md` files under the two scanned roots with this file present) | yes |
| JS suite | `vh-agent-harness exec make test-js` (full) → 360 tests, 359 pass, 0 fail, 1 skipped; identical before and after the edit | yes |
| Go suite | `vh-agent-harness exec go test ./...` (full) → all packages ok; identical before and after the edit | yes |
| Formatting and vet | `vh-agent-harness exec gofmt -l .` and `vh-agent-harness exec go vet ./...` (full) → no output | yes |

The edit in this slice is docs-only. None of the Go or JS tests read
`docs/checkpoints/` in the real tree (they use fixtures), so the JS and Go
rows show that nothing else moved, not that they exercise this file. Doctor is
the gate that reads it.

## Findings

- **New plugin raises the wire value to 131072**: source=mock log R3 and R7, confidence=high, type=fact
- **Without the plugin, and with the old plugin, the wire value is 32000**: source=mock log R1, R2, R6, confidence=high, type=fact
- **Both lowering factors show on the wire**: source=R4 (knob 50000 → 50000) and R5 (`limit.output` 64000 → 64000), confidence=high, type=fact
- **The old plugin loads and acts in this setup**: source=R8 (65536 on both requests with the knob at 100000), confidence=high, type=fact
- **Core honours the env knob as the seed in 1.19.6**: source=R8 wire value plus the old plugin's cap rule, confidence=medium, type=inference
- **Every run sends a title request before the build request, with the same cap**: source=mock log order and R7 log lines, confidence=high, type=fact
- **1.19.6 used the `ai-sdk` request path**: source=R7 stderr, confidence=high, type=fact
- **The configured endpoint returned 200 for `max_tokens: 131072`**: source=Stage 2 output above, confidence=high, type=fact
- **The configured endpoint is a relay in front of `api.z.ai`**: source=config `baseURL` (host and route withheld here), confidence=high, type=fact
- **The relay passes `max_tokens` through unchanged to Z.ai**: source=none, confidence=low, type=assumption (the relay's 200 says something about Z.ai's own limit only if this holds; not verified)

## Contradictions

- The earlier checkpoint's live-path crux (result `not-demonstrable`) is
  superseded for crux 1 only, by the docker receipt above. Crux 3 stays
  `not-demonstrable`.
- The earlier checkpoint's RED receipt ("before the fix → 3 failed") refers to
  an intermediate 3-test state of the test file. It grew to 21 tests, and the
  final file fails at import against the `4f60a4e` plugin, not as 3 failing
  tests (observed today; see the Verification row). A clarifying parenthetical
  was added to that row.
- The earlier checkpoint recorded doctor scanning 151 artifacts. Before this
  file was written doctor scanned 156: more reports landed in between.
- The follow-up brief called the target "the operator's configured Z.ai
  endpoint". The config's `baseURL` is an operator-side relay whose path routes
  to `api.z.ai`; the 200 came from the relay.
- The brief asked for the Stage 2 lines verbatim with "endpoint host only".
  The relay host name and route are withheld here pending the coordinator's
  decision.
- The brief listed runs R1–R5; R6–R8 were added.
- The brief expected HEAD to stay at `f5285f7`. Another session landed
  `f724d93` while this slice ran, so HEAD moved. The plugin files, the test
  file and `docs/checkpoints/` are byte-identical between the two commits.
- No contradiction was found between the observed wire values and the formula
  in the earlier checkpoint.

## Reproduction appendix

<details>
<summary>r.sh, mock/server.js, runs/R3/opencode.json, command sequence, Stage 2 script</summary>

Scratch layout under `tmp/opencode-docker-check/` (all files created with the
Write tool; `mock/out/` and `out/` must exist before `up` and `run`):

```text
r.sh                      helper (below)
mock/server.js            mock (below)
mock/out/                 mock output dir
out/                      captured stdout / stderr / exit
runs/R1/opencode.json     no plugin
runs/R2/opencode.json + .opencode/plugins/maxoutputtokens.js   (old)
runs/R3/opencode.json + .opencode/plugins/maxoutputtokens.js   (new)
runs/R4, R7  = copy of R3 with their own baseURL label
runs/R5      = copy of R3, baseURL label R5, "output": 64000
runs/R6, R8  = copy of R2 with their own baseURL label
```

The two plugin files were copied from `git show <rev>:<path>` and checked
against the sha256 values in the environment receipt before any run. One
hand-made copy was one box-drawing character long and was caught by that
check.

#### runs/R3/opencode.json

The other runs differ only in the run label inside `baseURL`; R5 has
`"output": 64000`.

```json
{
  "provider": {
    "zai-coding-plan": {
      "npm": "@ai-sdk/openai-compatible",
      "options": { "baseURL": "http://mock:8000/R3/v1", "apiKey": "test" },
      "models": {
        "glm-5.4": { "name": "glm-5.4", "limit": { "context": 1000000, "output": 131072 } }
      }
    }
  }
}
```

#### r.sh

```bash
#!/usr/bin/env bash
# Helper for the "opencode in docker: wire max_tokens" check.
# Usage: r.sh prep | pull | info | up | ready | run <ID> [extra docker run args...] | logs | down
# Always invoke from the repo root as: vh-agent-harness exec bash tmp/opencode-docker-check/r.sh <cmd>
set -u
ROOT="$(cd "$(dirname "$0")/../.." && pwd)"
S="$ROOT/tmp/opencode-docker-check"
NET=oc-maxtok-check-net
MOCK=oc-maxtok-check-mock
IMG="${OC_IMG:-ghcr.io/anomalyco/opencode:1.19.6}"
cmd="${1:-}"

case "$cmd" in
  prep)
    for r in R4 R5 R7; do
      mkdir -p "$S/runs/$r/.opencode/plugins"
      cp "$S/runs/R3/.opencode/plugins/maxoutputtokens.js" "$S/runs/$r/.opencode/plugins/maxoutputtokens.js"
    done
    for r in R6 R8; do
      mkdir -p "$S/runs/$r/.opencode/plugins"
      cp "$S/runs/R2/.opencode/plugins/maxoutputtokens.js" "$S/runs/$r/.opencode/plugins/maxoutputtokens.js"
    done
    sha256sum "$S"/runs/*/.opencode/plugins/maxoutputtokens.js
    ;;
  pull)
    docker pull "$IMG"
    docker pull node:22-alpine
    ;;
  info)
    docker image inspect "$IMG" --format 'ref={{index .RepoDigests 0}} id={{.Id}} created={{.Created}} arch={{.Architecture}} config={{json .Config}}'
    echo "--- opencode --version"
    docker run --rm --network none "$IMG" --version
    echo "--- image facts"
    docker run --rm --network none --entrypoint sh "$IMG" -c 'id; uname -sm; cat /etc/alpine-release; for b in node bun sh git curl wget opencode; do command -v $b || echo "no $b"; done'
    [ "${2:-}" = "--help" ] && { echo "--- opencode run --help"; docker run --rm --network none "$IMG" run --help; }
    ;;
  up)
    docker network create --internal "$NET"
    docker run -d --name "$MOCK" --network "$NET" --network-alias mock --user 1000:1000 \
      -v "$S/mock:/mock:ro" -v "$S/mock/out:/out" node:22-alpine node /mock/server.js
    ;;
  ready)
    for i in 1 2 3 4 5 6 7 8 9 10; do
      if docker exec "$MOCK" node -e "fetch('http://127.0.0.1:8000/health').then(r=>process.exit(r.ok?0:1),()=>process.exit(1))"; then
        echo "mock ready"; exit 0
      fi
      sleep 1
    done
    echo "mock NOT ready"; docker logs "$MOCK"; exit 1
    ;;
  run)
    id="${2:-}"
    name="oc-maxtok-check-$id"
    docker rm -f "$name" >/dev/null 2>&1
    timeout 240 docker run --rm --name "$name" --network "$NET" --entrypoint sh \
      -v "$S/runs/$id:/src:ro" -w /work "${@:3}" "$IMG" -c \
      "mkdir -p /work && cp -a /src/. /work/ && cd /work && exec opencode run ${OC_RUN_FLAGS:-} -m zai-coding-plan/glm-5.4 'Reply with exactly: OK'" \
      >"$S/out/$id.stdout" 2>"$S/out/$id.stderr"
    echo "exit=$?" >"$S/out/$id.exit"
    cat "$S/out/$id.exit"
    ;;
  logs)
    docker logs "$MOCK"
    ;;
  down)
    docker rm -f "$MOCK" >/dev/null 2>&1
    for c in $(docker ps -aq --filter name=oc-maxtok-check-); do docker rm -f "$c" >/dev/null 2>&1; done
    docker network rm "$NET" >/dev/null 2>&1
    echo "--- leftover containers matching oc-maxtok-check-:"
    docker ps -a --filter name=oc-maxtok-check- --format '{{.Names}} {{.Status}}'
    echo "--- leftover networks matching $NET:"
    docker network ls --filter name="$NET" --format '{{.Name}}'
    echo "down-done"
    ;;
  *)
    echo "usage: r.sh prep|pull|info|up|ready|run <ID> [docker args]|logs|down"; exit 2
    ;;
esac
```

#### mock/server.js

```javascript
// Minimal OpenAI-compatible mock used only to capture the wire `max_tokens`.
// Run label is the first path segment, e.g. POST /R3/v1/chat/completions
// Outputs (bind-mounted at /out):
//   log.jsonl      one line per request: {run,n,method,path,stream,model,max_tokens,top_level_keys,...}
//   <run>-<n>.json full raw request body (for local inspection only)
const http = require("http");
const fs = require("fs");
const path = require("path");

const OUT = process.env.OUT_DIR || "/out";
const counters = {};

function record(obj) {
  fs.appendFileSync(path.join(OUT, "log.jsonl"), JSON.stringify(obj) + "\n");
}

function has(o, k) {
  return o ? Object.prototype.hasOwnProperty.call(o, k) : false;
}

function chunk(model, delta, finish, usage) {
  return {
    id: "chatcmpl-mock",
    object: "chat.completion.chunk",
    created: 1700000000,
    model,
    choices: [{ index: 0, delta, finish_reason: finish }],
    ...(usage ? { usage } : {}),
  };
}

const server = http.createServer((req, res) => {
  const pathname = req.url.split("?")[0];
  if (pathname === "/health") {
    res.writeHead(200, { "content-type": "application/json" });
    res.end('{"ok":true}');
    return;
  }
  const parts = pathname.split("/").filter(Boolean); // ["R3","v1","chat","completions"]
  const run = parts.length >= 3 ? parts[0] : "-";
  const tail = parts.slice(1).join("/"); // "v1/chat/completions"
  let body = "";
  req.on("data", (c) => {
    body += c;
  });
  req.on("end", () => {
    let json;
    try {
      json = JSON.parse(body);
    } catch {
      json = undefined;
    }
    counters[run] = (counters[run] || 0) + 1;
    const n = counters[run];
    const entry = {
      run,
      n,
      method: req.method,
      path: req.url,
      stream: json ? json.stream : undefined,
      model: json ? json.model : undefined,
      has_max_tokens: has(json, "max_tokens"),
      max_tokens: has(json, "max_tokens") ? json.max_tokens : "<absent>",
      max_completion_tokens: has(json, "max_completion_tokens") ? json.max_completion_tokens : "<absent>",
      top_level_keys: json ? Object.keys(json) : null,
      messages: json && Array.isArray(json.messages) ? json.messages.length : undefined,
      tools: json && Array.isArray(json.tools) ? json.tools.length : undefined,
      body_bytes: body.length,
    };
    if (tail === "v1/chat/completions" && req.method === "POST" && json) {
      fs.writeFileSync(path.join(OUT, `${run}-${n}.json`), body);
      entry.status = 200;
      record(entry);
      const model = json.model || "mock";
      if (json.stream) {
        res.writeHead(200, { "content-type": "text/event-stream", "cache-control": "no-cache" });
        res.write("data: " + JSON.stringify(chunk(model, { role: "assistant", content: "" }, null)) + "\n\n");
        res.write("data: " + JSON.stringify(chunk(model, { role: "assistant", content: "OK" }, null)) + "\n\n");
        res.write(
          "data: " +
            JSON.stringify(
              chunk(model, {}, "stop", { prompt_tokens: 10, completion_tokens: 1, total_tokens: 11 }),
            ) +
            "\n\n",
        );
        res.write("data: [DONE]\n\n");
        res.end();
        return;
      }
      res.writeHead(200, { "content-type": "application/json" });
      res.end(
        JSON.stringify({
          id: "chatcmpl-mock",
          object: "chat.completion",
          created: 1700000000,
          model,
          choices: [{ index: 0, message: { role: "assistant", content: "OK" }, finish_reason: "stop" }],
          usage: { prompt_tokens: 10, completion_tokens: 1, total_tokens: 11 },
        }),
      );
      return;
    }
    // Anything else is visible in the log but never answered successfully.
    entry.status = 404;
    record(entry);
    res.writeHead(404, { "content-type": "application/json" });
    res.end(JSON.stringify({ error: { message: "mock: unexpected request" } }));
  });
});

server.listen(8000, "0.0.0.0", () => record({ run: "-", event: "listening", port: 8000, node: process.version }));
```

#### Command sequence

Each run line below is one call; the debug runs set `OC_RUN_FLAGS` inside the
`bash -c` payload. Read `mock/out/log.jsonl` for the per-request lines.
`opencode run --pure` ("run without external plugins") exists in 1.19.6 and
was not used; it would be a natural in-process control (expected 32000 with
the new plugin present).

```bash
vh-agent-harness exec bash tmp/opencode-docker-check/r.sh prep
vh-agent-harness exec bash tmp/opencode-docker-check/r.sh pull
vh-agent-harness exec bash tmp/opencode-docker-check/r.sh info --help
vh-agent-harness exec bash tmp/opencode-docker-check/r.sh up
vh-agent-harness exec bash tmp/opencode-docker-check/r.sh ready
vh-agent-harness exec bash tmp/opencode-docker-check/r.sh run R1
vh-agent-harness exec bash tmp/opencode-docker-check/r.sh run R2
vh-agent-harness exec bash tmp/opencode-docker-check/r.sh run R3
vh-agent-harness exec bash tmp/opencode-docker-check/r.sh run R4 -e OPENCODE_EXPERIMENTAL_OUTPUT_TOKEN_MAX=50000
vh-agent-harness exec bash tmp/opencode-docker-check/r.sh run R5
vh-agent-harness exec bash -c 'OC_RUN_FLAGS="--print-logs --log-level DEBUG" bash tmp/opencode-docker-check/r.sh run R6'
vh-agent-harness exec bash -c 'OC_RUN_FLAGS="--print-logs --log-level DEBUG" bash tmp/opencode-docker-check/r.sh run R7'
vh-agent-harness exec bash tmp/opencode-docker-check/r.sh run R8 -e OPENCODE_EXPERIMENTAL_OUTPUT_TOKEN_MAX=100000
vh-agent-harness exec bash tmp/opencode-docker-check/r.sh down
```

Evidence commands:

```bash
git show 4f60a4e:templates/core/.opencode/plugins/maxoutputtokens.js | sha256sum
git show f5285f7:templates/core/.opencode/plugins/maxoutputtokens.js | sha256sum
git show f5285f7:.opencode/plugins/maxoutputtokens.js | sha256sum
sha256sum .opencode/plugins/maxoutputtokens.js
vh-agent-harness exec opencode --version
docker network inspect oc-maxtok-check-net --format "internal={{.Internal}} driver={{.Driver}}"
```

#### Stage 2 script (check.mjs)

Ran as `vh-agent-harness exec node tmp/opencode-real-endpoint-check/check.mjs`.
It contains no secrets.

```javascript
// Stage 2 - ONE real request: does the operator's configured zai-coding-plan endpoint
// accept `max_tokens: 131072` for model glm-5.4?
//
// Secret handling:
//   - The user-level OpenCode config is read ONLY inside this script (path resolved from
//     os.homedir()), never copied, never dumped. Only key NAMES are ever printed.
//   - The API key and every header value stay in process memory: never written to disk,
//     never put on a command line, never put in a URL.
//   - Every printed line goes through redact(): exact secret strings are replaced, and
//     free-text fields additionally get token-like runs masked.
//   - Exactly ONE request carries max_tokens 131072. A single control request
//     (max_tokens 16) is sent only if that request fails (non-2xx, non-3xx, or transport
//     error). No streaming, no retries, 60 s timeout.
import fs from "node:fs";
import os from "node:os";
import path from "node:path";

const PROVIDER = "zai-coding-plan";
const MODEL_KEY = "glm-5.4";
const PROMPT = "Reply with exactly: OK";
const PRIMARY_MAX_TOKENS = 131072;
const CONTROL_MAX_TOKENS = 16;
const TIMEOUT_MS = 60_000;
const ALLOWED_NPM = new Set(["@ai-sdk/openai-compatible", "@ai-sdk/openai", "@ai-sdk/anthropic"]);
// Vendored models.dev fixture value for zai-coding-plan, used only when the config has no npm.
const FIXTURE_NPM = "@ai-sdk/openai-compatible";

const secrets = [];
const lines = [];
const summary = { provider: PROVIDER, model_key: MODEL_KEY, requests: [] };

function keepSecret(s) {
  if (typeof s === "string" && s.length >= 6) secrets.push(s);
}

// Free-text fields (assistant text, provider error text) additionally get token-like runs masked.
function maskFreeText(s) {
  return s.replace(/[A-Za-z0-9_-]{28,}/g, (m) => `[REDACTED(len=${m.length})]`);
}

function redact(value) {
  const s = typeof value === "string" ? value : JSON.stringify(value);
  let out = s;
  for (const secret of secrets) {
    out = out.split(secret).join("[REDACTED]");
    for (const part of secret.split(".")) {
      if (part.length >= 8) out = out.split(part).join("[REDACTED]");
    }
  }
  return out;
}

function say(key, value) {
  lines.push(`${key}: ${redact(value)}`);
}

function finish(code) {
  // writeSync so the output is flushed before exit regardless of what stdout is bound to.
  fs.writeSync(1, lines.join("\n") + "\nsummary: " + redact(JSON.stringify(summary)) + "\n");
  process.exit(code);
}

// Set a header, replacing any case-insensitive duplicate so values never get comma-joined.
function setHeader(name, value) {
  for (const existing of Object.keys(headers)) {
    if (existing.toLowerCase() === name.toLowerCase()) delete headers[existing];
  }
  headers[name] = value;
}

function blocked(cls) {
  summary.classification = "blocked";
  lines.push(`blocked: ${cls}`);
  finish(2);
}

// Only used as a fallback when the config file is opencode.jsonc.
function stripJsonc(text) {
  let out = "";
  let i = 0;
  let inStr = false;
  while (i < text.length) {
    const c = text[i];
    const n = text[i + 1];
    if (inStr) {
      if (c === "\\") {
        out += c + n;
        i += 2;
        continue;
      }
      if (c === '"') inStr = false;
      out += c;
      i++;
      continue;
    }
    if (c === '"') {
      inStr = true;
      out += c;
      i++;
      continue;
    }
    if (c === "/" && n === "/") {
      while (i < text.length && text[i] !== "\n") i++;
      continue;
    }
    if (c === "/" && n === "*") {
      i += 2;
      while (i < text.length && !(text[i] === "*" && text[i + 1] === "/")) i++;
      i += 2;
      continue;
    }
    out += c;
    i++;
  }
  return out.replace(/,(\s*[}\]])/g, "$1");
}

// A config value is either a literal string or an {env:NAME} reference.
function resolveRef(v) {
  if (typeof v === "string") return v.length ? { style: "literal", value: v } : null;
  if (v && typeof v === "object" && typeof v.env === "string") {
    const val = process.env[v.env];
    return { style: "env", envName: v.env, value: val && val.length ? val : null };
  }
  return null;
}

// ---- 1. locate + parse the user-level config (file name only is printed) ----
const configDir = path.join(os.homedir(), ".config", "opencode");
let configName;
let raw;
for (const name of ["opencode.json", "opencode.jsonc"]) {
  const p = path.join(configDir, name);
  if (fs.existsSync(p)) {
    configName = name;
    raw = fs.readFileSync(p, "utf8");
    break;
  }
}
if (!raw) blocked("user-level OpenCode config not found (opencode.json / opencode.jsonc)");
let cfg;
try {
  cfg = JSON.parse(raw);
} catch {
  try {
    cfg = JSON.parse(stripJsonc(raw));
  } catch {
    blocked(`config file present but not parseable (${configName})`);
  }
}
say("config_file", configName);

// ---- 2. provider entry ----
let provider = cfg && cfg.provider && typeof cfg.provider === "object" ? cfg.provider[PROVIDER] : undefined;
let providerSource = "provider.<id>";
if (!provider && Array.isArray(cfg && cfg.providers)) {
  provider = cfg.providers.find((p) => p && p.id === PROVIDER);
  providerSource = "providers[]";
}
if (!provider || typeof provider !== "object") {
  blocked(`provider entry "${PROVIDER}" not present in the user-level config (not looked up elsewhere)`);
}
say("provider_entry", `present (${providerSource})`);

// ---- 3. npm ----
const npmFromConfig = typeof provider.npm === "string" ? provider.npm : undefined;
const npm = npmFromConfig ?? FIXTURE_NPM;
const npmSource = npmFromConfig ? "config" : "fixture (vendored models.dev value)";
say("npm", `${npm} (source: ${npmSource})`);
if (!ALLOWED_NPM.has(npm)) blocked(`npm "${npm}" is not in the allowed set - request shape not guessed`);
const isAnthropic = npm === "@ai-sdk/anthropic";

// ---- 4. endpoint (host + pathname only; no query string) ----
const options = provider.options && typeof provider.options === "object" ? provider.options : {};
say("provider_option_keys", Object.keys(options).length ? Object.keys(options).join(", ") : "<none>");
const baseURL = typeof options.baseURL === "string" ? options.baseURL : undefined;
if (!baseURL) blocked("no options.baseURL in the provider entry - endpoint not derivable from config (not guessed)");
let url;
try {
  const base = baseURL.replace(/\/+$/, "");
  url = new URL(isAnthropic ? `${base}/v1/messages` : `${base}/chat/completions`);
} catch {
  blocked("options.baseURL is not a valid URL");
}
// Mask any path segment that looks like an embedded credential.
const safePath = url.pathname
  .split("/")
  .map((seg) => (/^[A-Za-z0-9_-]{24,}$/.test(seg) ? "[REDACTED-SEGMENT]" : seg))
  .join("/");
say("endpoint_host", url.host);
say("endpoint_pathname", safePath);

// ---- 5. auth + custom headers (values never printed) ----
const headers = { "content-type": "application/json", accept: "application/json" };
const customHeaders =
  options.headers && typeof options.headers === "object" && !Array.isArray(options.headers) ? options.headers : {};
const headerNames = Object.keys(customHeaders);
for (const name of headerNames) {
  const ref = resolveRef(customHeaders[name]);
  if (!ref || !ref.value) blocked(`custom header "${name}" has no resolvable value (value never printed)`);
  keepSecret(ref.value);
  setHeader(name, ref.value);
}
say("custom_headers", String(headerNames.length));

const apiKeyRaw = options.apiKey;
let apiKeyRef = null;
let authStyle;
if (apiKeyRaw !== undefined && apiKeyRaw !== null) {
  const candidates = Array.isArray(apiKeyRaw) ? apiKeyRaw : [apiKeyRaw];
  for (const c of candidates) {
    const ref = resolveRef(c);
    if (ref && ref.value) {
      apiKeyRef = ref;
      break;
    }
  }
  if (!apiKeyRef) {
    blocked("key not resolvable (apiKey is an {env:NAME} reference whose variable is not set in the exec environment; not looked up elsewhere)");
  }
  authStyle = apiKeyRef.style === "env" ? `apiKey-env (${apiKeyRef.envName})` : "apiKey-literal";
  keepSecret(apiKeyRef.value);
} else if (headerNames.some((h) => h.toLowerCase() === "authorization")) {
  authStyle = "Authorization-header";
} else {
  blocked("neither apiKey nor an Authorization header exists in the provider entry (auth store not consulted)");
}
say("auth", authStyle);
if (apiKeyRef) {
  if (isAnthropic) setHeader("x-api-key", apiKeyRef.value);
  else setHeader("Authorization", `Bearer ${apiKeyRef.value}`);
}
if (isAnthropic) setHeader("anthropic-version", "2023-06-01");

// ---- 6. model entry ----
const models = provider.models && typeof provider.models === "object" ? provider.models : {};
const modelEntry = models[MODEL_KEY];
const apiId =
  modelEntry && typeof modelEntry === "object" && typeof modelEntry.id === "string" ? modelEntry.id : MODEL_KEY;
const limitOutput =
  modelEntry && typeof modelEntry === "object" && modelEntry.limit && typeof modelEntry.limit.output === "number"
    ? modelEntry.limit.output
    : undefined;
say("model_entry", modelEntry === undefined ? "absent (api id = key)" : `present (api id ${apiId === MODEL_KEY ? "= key" : "override"})`);
say("model_limit_output_in_config", limitOutput === undefined ? "not set" : String(limitOutput));
summary.npm = npm;
summary.npm_source = npmSource;
summary.endpoint = { host: url.host, pathname: safePath };
summary.auth = authStyle;
summary.custom_header_count = headerNames.length;
summary.model_sent = apiId;

// ---- 7. requests ----
function bodyFor(maxTokens) {
  const messages = [{ role: "user", content: PROMPT }];
  return isAnthropic
    ? { model: apiId, max_tokens: maxTokens, messages }
    : { model: apiId, messages, max_tokens: maxTokens, stream: false };
}

function extract(json) {
  const text = isAnthropic
    ? (Array.isArray(json?.content) ? json.content : [])
        .map((p) => (typeof p?.text === "string" ? p.text : ""))
        .join("")
    : json?.choices?.[0]?.message?.content;
  const err = json?.error;
  const errObj = err && typeof err === "object" ? err : {};
  const scalar = (v) => typeof v === "string" || typeof v === "number";
  return {
    usage: json?.usage,
    text: typeof text === "string" ? text : undefined,
    errorCode: errObj.code ?? errObj.type ?? (scalar(json?.code) ? json.code : undefined),
    errorMessage:
      errObj.message ??
      errObj.msg ??
      (typeof err === "string" ? err : undefined) ??
      (typeof json?.message === "string" ? json.message : undefined) ??
      (typeof json?.msg === "string" ? json.msg : undefined),
  };
}

async function send(label, maxTokens) {
  const record = { label, model: apiId, max_tokens: maxTokens, stream: false };
  summary.requests.push(record);
  say(`[${label}] sent`, `model=${apiId} max_tokens=${maxTokens} stream=false`);
  const started = Date.now();
  try {
    const res = await fetch(url, {
      method: "POST",
      headers,
      body: JSON.stringify(bodyFor(maxTokens)),
      redirect: "manual",
      signal: AbortSignal.timeout(TIMEOUT_MS),
    });
    const bodyText = await res.text();
    record.elapsed_ms = Date.now() - started;
    record.status = res.status;
    record.content_type = res.headers.get("content-type") ?? "";
    say(`[${label}] http_status`, String(res.status));
    say(`[${label}] content_type`, record.content_type || "<none>");
    say(`[${label}] elapsed_ms`, String(record.elapsed_ms));
    let json;
    try {
      json = JSON.parse(bodyText);
    } catch {
      json = undefined;
    }
    if (json) {
      const ex = extract(json);
      if (ex.usage !== undefined) {
        record.usage = ex.usage;
        say(`[${label}] usage`, JSON.stringify(ex.usage));
      }
      if (ex.text !== undefined) {
        record.assistant_text = ex.text.slice(0, 200);
        say(`[${label}] assistant_text`, JSON.stringify(maskFreeText(ex.text.slice(0, 200))));
      }
      if (res.status < 200 || res.status >= 300) {
        record.error_code = ex.errorCode;
        record.error_message = ex.errorMessage;
        say(`[${label}] error_code`, String(ex.errorCode ?? "<none>"));
        say(`[${label}] error_message`, maskFreeText(String(ex.errorMessage ?? "<none>")).slice(0, 300));
      }
    } else {
      record.body_excerpt = bodyText.slice(0, 200);
      say(`[${label}] body_excerpt`, maskFreeText(bodyText.slice(0, 200)));
    }
    return res.status;
  } catch (err) {
    record.elapsed_ms = Date.now() - started;
    record.transport_error = err?.name ?? "Error";
    const causeCode = err?.cause?.code;
    say(
      `[${label}] transport_error`,
      `${err?.name ?? "Error"}${causeCode ? ` (cause code ${causeCode})` : ""} after ${record.elapsed_ms} ms`,
    );
    return null;
  }
}

const primary = await send("primary", PRIMARY_MAX_TOKENS);
let classification;
if (primary === null) {
  classification = "transport_error";
} else if (primary >= 300 && primary < 400) {
  classification = "redirect_not_followed";
} else if (primary >= 200 && primary < 300) {
  classification = "accepted";
} else {
  say("note", "primary request failed; sending the single allowed control request (max_tokens 16)");
  const control = await send("control", CONTROL_MAX_TOKENS);
  if (control === null) classification = "rejected_control_transport_error";
  else if (control >= 200 && control < 300) classification = "rejected_control_ok";
  else classification = "rejected_control_also_failed";
}
summary.classification = classification;
summary.request_count = summary.requests.length;
finish(classification === "accepted" ? 0 : 1);
```

</details>
