// maxoutputtokens-zai.test.js — unit tests for the output-token cap policy
// shipped by the `zai-max-output-tokens` overlay pack
// (templates/overlays/zai-max-output-tokens/plugins/maxoutputtokens-zai.js).
//
// CRUX: OpenCode core seeds `maxOutputTokens` BEFORE plugins run, as
// min(model.limit.output, 32_000) (OUTPUT_TOKEN_MAX in the provider transform,
// with OPENCODE_EXPERIMENTAL_OUTPUT_TOKEN_MAX standing in for 32_000). For a
// model matched by the plugin's rule table the plugin ASSIGNS:
//
//     target = min(rule default 131072, model.limit.output, env knob)
//
// with each lowering factor applied only when present and valid. "Assign" means
// the value may go UP (a 32_000 seed becomes 131072) or DOWN (a seed above the
// target is lowered). Three things leave the request completely untouched:
//
//   - an unmatched model,
//   - a matched model with no positive declared output limit (missing-limit
//     guard: the incoming value is left exactly as core seeded it, even when
//     the env knob is set),
//   - an opt-out: `.opencode/repo-configs/maxoutputtokens-zai.json` carrying
//     `enabled: false` — or any malformed / non-object / wrong-typed file,
//     which counts as OFF with one logged warning.
//
// These tests pin the behavior directly against the TEMPLATE source of truth
// (the node --test gate), so a stale rendered .opencode/ copy can never shadow
// it. The plugin imports only node builtins, so no @opencode-ai/plugin
// dependency is needed here.
//
// Coverage ceiling: these are unit tests of the hook function. They do NOT
// exercise the hook inside a real OpenCode session or observe a real outgoing
// provider request (the docker mock wire check covers that; see
// docs/checkpoints/2026-12-06-maxoutputtokens-overlay-pack.md).
//
// Run:  vh-agent-harness exec node --test tests/scripts/maxoutputtokens-zai.test.js

import { test, after } from "node:test";
import assert from "node:assert/strict";
import { mkdtempSync, mkdirSync, writeFileSync, rmSync, readFileSync, copyFileSync } from "node:fs";
import { tmpdir } from "node:os";
import path from "node:path";
import { fileURLToPath, pathToFileURL } from "node:url";

import plugin, {
    id,
    server,
    findRule,
    resolveMaxOutputTokens,
    createChatParamsHook,
    readOptOut,
    OPT_OUT_REL_PATH,
    __resetWarnStateForTest,
} from "../../templates/overlays/zai-max-output-tokens/plugins/maxoutputtokens-zai.js";
import coreShim from "../../templates/core/.opencode/plugins/maxoutputtokens.js";

const PLUGIN_SOURCE = fileURLToPath(
    new URL("../../templates/overlays/zai-max-output-tokens/plugins/maxoutputtokens-zai.js", import.meta.url),
);

// The opt-out recipe `vh-agent-harness example` prints for the opt-out path.
const OPT_OUT_EXAMPLE = fileURLToPath(
    new URL("../../templates/examples/.opencode/repo-configs/maxoutputtokens-zai.json", import.meta.url),
);

// The runtime flag OpenCode core reads for its own seed; the plugin reads the
// same variable, so every test pins it explicitly.
const ENV_KNOB = "OPENCODE_EXPERIMENTAL_OUTPUT_TOKEN_MAX";

// Core's seed for a 131072-output model: min(131072, 32_000).
const CORE_SEED_32K = 32000;

// The rule-table default (operator decision D2: ceiling 131072).
const RULE_DEFAULT = 131072;

const WARN_TAG = "[maxoutputtokens-zai]";

const GLM = Object.freeze({
    providerID: "zai-coding-plan",
    id: "glm-5.4",
    limit: { output: 131072 },
});

// Matches neither rule (no "zai-coding-plan" in the key, no "glm" in the key).
const UNMATCHED = Object.freeze({
    providerID: "other-provider",
    id: "other-model",
    limit: { output: 131072 },
});

// An empty environment: no env knob present at all.
const NO_ENV = Object.freeze({});

// Every declared-limit value that is NOT a positive number. Each one must trip
// the missing-limit guard.
const INVALID_LIMITS = Object.freeze([
    ["limit absent", undefined],
    ["limit.output undefined", undefined],
    ["0", 0],
    ["-1", -1],
    ["NaN", NaN],
    ["Infinity", Infinity],
    ['"64000" (string)', "64000"],
    ["null", null],
]);

// --- scratch repos --------------------------------------------------------------

const scratchDirs = [];

// makeRepo creates a throwaway directory standing in for a project root.
function makeRepo(label) {
    const dir = mkdtempSync(path.join(tmpdir(), `maxoutputtokens-zai-${label}-`));
    scratchDirs.push(dir);
    return dir;
}

function optOutPath(repoRoot) {
    return path.join(repoRoot, OPT_OUT_REL_PATH);
}

// writeOptOut writes the opt-out file (any body — valid or deliberately
// malformed) into the repo, creating parent directories as needed.
function writeOptOut(repoRoot, body) {
    mkdirSync(path.dirname(optOutPath(repoRoot)), { recursive: true });
    writeFileSync(optOutPath(repoRoot), body);
}

after(() => {
    for (const dir of scratchDirs) rmSync(dir, { recursive: true, force: true });
});

// --- helpers --------------------------------------------------------------------

// A hook whose env is exactly NO_ENV (hermetic — never the ambient
// process.env) and whose project root is `overrides.repoRoot`, with the
// remaining overrides applied as given.
function hook(overrides) {
    return createChatParamsHook(Object.assign({ env: NO_ENV }, overrides));
}

// A frozen output object. ES modules are strict mode, so ANY write to it throws
// a TypeError — proof that the hook did not touch `output` at all.
function frozenOutput(value) {
    return Object.freeze(value);
}

// captureStderr runs `fn` with console.error replaced by a line collector and
// returns every line the call logged.
async function captureStderr(fn) {
    const lines = [];
    const original = console.error;
    console.error = (...args) => {
        lines.push(args.map(String).join(" "));
    };
    try {
        await fn();
        return lines;
    } finally {
        console.error = original;
    }
}

// Runs `fn` with the ambient env knob removed, then restores it. Needed only
// for the tests that go through the real `server()` export.
async function withoutAmbientKnob(fn) {
    const saved = process.env[ENV_KNOB];
    delete process.env[ENV_KNOB];
    try {
        return await fn();
    } finally {
        if (saved !== undefined) process.env[ENV_KNOB] = saved;
    }
}

async function serverHook() {
    const hooks = await server();
    return hooks["chat.params"];
}

// --- (1) assign, not only lower: a 32k seed is RAISED ----------------------------

test("(1) a matched model seeded with the core 32k default is RAISED to 131072", async () => {
    const chatParams = hook();
    const output = { maxOutputTokens: CORE_SEED_32K };
    await chatParams({ model: GLM }, output);
    assert.equal(output.maxOutputTokens, 131072);
});

test("(1) the crux holds through the real `server()` export", async () => {
    const chatParams = await serverHook();
    const output = { maxOutputTokens: CORE_SEED_32K };
    await withoutAmbientKnob(() => chatParams({ model: GLM }, output));
    assert.equal(output.maxOutputTokens, 131072);
});

// --- (2) a seed above the target is LOWERED --------------------------------------

test("(2) a matched model seeded above the target is LOWERED to 131072", async () => {
    const chatParams = hook();
    const output = { maxOutputTokens: 999999 };
    await chatParams({ model: GLM }, output);
    assert.equal(output.maxOutputTokens, 131072);
});

test("(2) a seed above a smaller declared limit is LOWERED to that limit", async () => {
    const chatParams = hook();
    const output = { maxOutputTokens: 999999 };
    await chatParams({ model: { providerID: "zai-coding-plan", id: "glm-5.4", limit: { output: 64000 } } }, output);
    assert.equal(output.maxOutputTokens, 64000);
});

// --- (3) the declared limit lowers the rule default ------------------------------

test("(3) a matched model declaring a smaller output limit gets exactly that limit", async () => {
    const chatParams = hook();
    const output = { maxOutputTokens: CORE_SEED_32K };
    await chatParams({ model: { providerID: "zai-coding-plan", id: "glm-5.4", limit: { output: 64000 } } }, output);
    assert.equal(output.maxOutputTokens, 64000);
});

test("(3) a declared limit above the rule default does not raise the default", async () => {
    const chatParams = hook();
    const output = { maxOutputTokens: CORE_SEED_32K };
    await chatParams({ model: { providerID: "zai-coding-plan", id: "glm-5.4", limit: { output: 200000 } } }, output);
    assert.equal(output.maxOutputTokens, RULE_DEFAULT);
});

// --- (4) the env knob ------------------------------------------------------------

test("(4) an explicit env knob lowers the target below the declared limit", async () => {
    const chatParams = hook({ env: { [ENV_KNOB]: "50000" } });
    const output = { maxOutputTokens: CORE_SEED_32K };
    await chatParams({ model: GLM }, output);
    assert.equal(output.maxOutputTokens, 50000);
});

test("(4) without a declared limit the wire value under the knob is still 50000 — because core seeded it and the guard left it alone", async () => {
    const chatParams = hook({ env: { [ENV_KNOB]: "50000" } });
    // Core seeds min(undefined, 50000) || 50000 = 50000 itself. The plugin's
    // missing-limit guard forbids it from writing, so the frozen object proves
    // the 50000 on the wire is core's, not the plugin's.
    const output = frozenOutput({ maxOutputTokens: 50000 });
    await chatParams({ model: { providerID: "zai-coding-plan", id: "glm-5.4" } }, output);
    assert.deepEqual(output, { maxOutputTokens: 50000 });
});

test("(4) an env knob above the rule default does not raise the default", async () => {
    const chatParams = hook({ env: { [ENV_KNOB]: "200000" } });
    const output = { maxOutputTokens: CORE_SEED_32K };
    await chatParams({ model: GLM }, output);
    assert.equal(output.maxOutputTokens, RULE_DEFAULT);
});

test("(4) the env knob counts only as a positive integer (mirrors core's runtime-flag rule)", async () => {
    for (const raw of ["0", "-5", "abc", "1.5", ""]) {
        const chatParams = hook({ env: { [ENV_KNOB]: raw } });
        const output = { maxOutputTokens: CORE_SEED_32K };
        await chatParams({ model: GLM }, output);
        assert.equal(output.maxOutputTokens, RULE_DEFAULT, `${ENV_KNOB}=${JSON.stringify(raw)} must be ignored`);
    }
});

// --- (5) declared limit and env knob together -----------------------------------

test("(5) declared limit 64000 with env knob 50000 → 50000", async () => {
    const chatParams = hook({ env: { [ENV_KNOB]: "50000" } });
    const output = { maxOutputTokens: CORE_SEED_32K };
    await chatParams({ model: { providerID: "zai-coding-plan", id: "glm-5.4", limit: { output: 64000 } } }, output);
    assert.equal(output.maxOutputTokens, 50000);
});

test("(5) a declared limit below the knob beats the knob", async () => {
    const chatParams = hook({ env: { [ENV_KNOB]: "50000" } });
    const output = { maxOutputTokens: CORE_SEED_32K };
    await chatParams({ model: { providerID: "zai-coding-plan", id: "glm-5.4", limit: { output: 40000 } } }, output);
    assert.equal(output.maxOutputTokens, 40000);
});

// --- (6) the missing-limit guard -------------------------------------------------

test("(6) a missing or invalid declared limit leaves 999999, 32000 and an absent field unchanged", async () => {
    for (const [label, bad] of INVALID_LIMITS) {
        const withSlot = { providerID: "zai-coding-plan", id: "glm-5.4", limit: { output: bad } };
        const noSlot = { providerID: "zai-coding-plan", id: "glm-5.4" };
        const models = label === "limit absent" ? [noSlot] : [withSlot];
        for (const model of models) {
            const chatParams = hook();
            const high = frozenOutput({ maxOutputTokens: 999999 });
            await chatParams({ model }, high);
            assert.deepEqual(high, { maxOutputTokens: 999999 }, `limit.output ${label}: 999999 must stay`);

            const seeded = frozenOutput({ maxOutputTokens: CORE_SEED_32K });
            await chatParams({ model }, seeded);
            assert.deepEqual(seeded, { maxOutputTokens: CORE_SEED_32K }, `limit.output ${label}: 32000 must stay`);

            const bare = frozenOutput({ temperature: 0.7 });
            await chatParams({ model }, bare);
            assert.deepEqual(bare, { temperature: 0.7 }, `limit.output ${label}: no field may appear`);
            assert.equal("maxOutputTokens" in bare, false);
        }
    }
});

test("(6) the guard precedes the env knob: seed 32000 + knob 50000 + no declared limit stays 32000", async () => {
    const chatParams = hook({ env: { [ENV_KNOB]: "50000" } });
    const output = frozenOutput({ maxOutputTokens: CORE_SEED_32K });
    await chatParams({ model: { providerID: "zai-coding-plan", id: "glm-5.4" } }, output);
    assert.deepEqual(output, { maxOutputTokens: CORE_SEED_32K });
});

test("(6) resolveMaxOutputTokens returns null (never a number) when the limit is missing or invalid", () => {
    for (const [label, bad] of INVALID_LIMITS) {
        const model = { providerID: "zai-coding-plan", id: "glm-5.4", limit: { output: bad } };
        assert.equal(resolveMaxOutputTokens(model, NO_ENV), null, `limit.output ${label} must yield null`);
        assert.equal(resolveMaxOutputTokens(model, { [ENV_KNOB]: "50000" }), null, `${label} + knob must yield null`);
    }
    assert.equal(resolveMaxOutputTokens({ providerID: "zai-coding-plan", id: "glm-5.4" }, NO_ENV), null);
    assert.equal(resolveMaxOutputTokens({ providerID: "zai-coding-plan", id: "glm-5.4", limit: {} }, NO_ENV), null);
});

test("(6) a fractional declared limit is a positive number and lowers the target to it", async () => {
    const chatParams = hook();
    const output = { maxOutputTokens: CORE_SEED_32K };
    await chatParams({ model: { providerID: "zai-coding-plan", id: "glm-5.4", limit: { output: 64000.5 } } }, output);
    assert.equal(output.maxOutputTokens, 64000.5);
});

// --- (7) matching pins today's semantics (D3) -----------------------------------

test("(7) today's match set: the coding-plan models and a glm model on any provider match", async () => {
    const chatParams = hook();
    for (const [providerID, modelId] of [
        ["zai-coding-plan", "glm-5.4"],
        ["zai-coding-plan", "glm-5-turbo"],
        ["other-provider", "glm-4.7"],
    ]) {
        const model = { providerID, id: modelId, limit: { output: 131072 } };
        const output = { maxOutputTokens: CORE_SEED_32K };
        await chatParams({ model }, output);
        assert.equal(output.maxOutputTokens, 131072, `${providerID}/${modelId} must match`);
    }
});

test("(7) Bedrock and Anthropic providers stay untouched — they reject maxOutputTokens", async () => {
    const chatParams = hook();
    for (const [providerID, modelId] of [
        ["bedrock", "anthropic.claude-opus-4-7"],
        ["bedrockanthropic", "claude-opus-4-7"],
        ["anthropic", "claude-sonnet-4-5"],
        ["amazon-bedrock", "us.anthropic.claude-sonnet-4-5"],
    ]) {
        const model = { providerID, id: modelId, limit: { output: 64000 } };
        const output = frozenOutput({ maxOutputTokens: CORE_SEED_32K, temperature: 0.7 });
        await chatParams({ model }, output);
        assert.deepEqual(output, { maxOutputTokens: CORE_SEED_32K, temperature: 0.7 }, `${providerID}/${modelId} must not match`);
        assert.equal(resolveMaxOutputTokens(model, NO_ENV), null, `${providerID}/${modelId} must resolve null`);
    }
});

test("(7) matching is case-insensitive and first match wins (unchanged rule table)", () => {
    assert.equal(findRule("other-provider/other-model"), null);
    assert.equal(findRule("bedrock/claude-opus-4-7"), null);
    assert.equal(findRule("anthropic/claude-sonnet-4-5"), null);

    // A key matching BOTH rules returns the same rule object as a key that
    // matches only the first rule, and a different one from a key that
    // matches only the second rule.
    const both = findRule("zai-coding-plan/glm-5.4");
    assert.equal(both, findRule("ZAI-CODING-PLAN/other-model"));
    assert.equal(both, findRule("Zai-Coding-Plan/other-model"));
    assert.notEqual(both, findRule("other-provider/GLM-4.6"));
    assert.equal(findRule("other-provider/glm-4.6"), findRule("other-provider/Glm-4.6"));

    // Every rule carries the decided ceiling (D2).
    assert.equal(both.maxOutputTokens, RULE_DEFAULT);
    assert.equal(findRule("other-provider/glm-4.6").maxOutputTokens, RULE_DEFAULT);
});

test("(7) the regexes test the combined providerID/modelID key by substring — not an exact-identifier list", () => {
    // Substring cases that match today and must keep matching until a
    // deliberate decision tightens the rule table.
    for (const key of [
        "zai-coding-plan-us/glm-5.4",
        "my-zai-coding-plan-fork/other-model",
        "other-provider/glm-5.4-preview",
        "other-provider/my-glm-clone",
    ]) {
        assert.notEqual(findRule(key), null, `${key} must match under the regex semantics`);
    }
    // Case-insensitive on either half of the key.
    assert.notEqual(findRule("OTHER/GLM"), null);
    assert.notEqual(findRule("GLM/other"), null);
});

test("(7) an unmatched model is left untouched — value, absent field, and every other key", async () => {
    const chatParams = hook();
    const seeded = frozenOutput({ maxOutputTokens: CORE_SEED_32K, temperature: 0.7 });
    await chatParams({ model: UNMATCHED }, seeded);
    assert.deepEqual(seeded, { maxOutputTokens: CORE_SEED_32K, temperature: 0.7 });

    const high = frozenOutput({ maxOutputTokens: 999999 });
    await chatParams({ model: UNMATCHED }, high);
    assert.deepEqual(high, { maxOutputTokens: 999999 });

    const bare = frozenOutput({ temperature: 0.7 });
    await chatParams({ model: UNMATCHED }, bare);
    assert.equal("maxOutputTokens" in bare, false);
});

test("(7) an unmatched model ignores even a set env knob", async () => {
    const chatParams = hook({ env: { [ENV_KNOB]: "50000" } });
    const output = frozenOutput({ maxOutputTokens: CORE_SEED_32K });
    await chatParams({ model: UNMATCHED }, output);
    assert.deepEqual(output, { maxOutputTokens: CORE_SEED_32K });
});

test("(7) an absent model never matches and never throws", async () => {
    const chatParams = hook();
    assert.equal(resolveMaxOutputTokens(undefined, NO_ENV), null);
    assert.equal(resolveMaxOutputTokens({}, NO_ENV), null);
    assert.equal(resolveMaxOutputTokens({ providerID: "", id: "" }, NO_ENV), null);
    await chatParams({}, frozenOutput({ maxOutputTokens: CORE_SEED_32K }));
    await chatParams({ model: undefined }, undefined);
    await chatParams({ model: UNMATCHED }, null);
});

// --- shape of the assignment -----------------------------------------------------

test("a matched model gets only the top-level maxOutputTokens field — no output.options, other keys preserved", async () => {
    const chatParams = hook();
    const output = { maxOutputTokens: CORE_SEED_32K, temperature: 0.7, options: { topP: 0.9 } };
    await chatParams({ model: GLM }, output);
    assert.equal(output.maxOutputTokens, 131072);
    assert.equal(output.temperature, 0.7);
    assert.deepEqual(output.options, { topP: 0.9 });
    assert.deepEqual(Object.keys(output), ["maxOutputTokens", "temperature", "options"]);
});

test("assignment happens even when core seeded nothing (absent or null)", async () => {
    const chatParams = hook();
    const absent = { temperature: 0.7 };
    await chatParams({ model: GLM }, absent);
    assert.equal(absent.maxOutputTokens, 131072);

    const nulled = { maxOutputTokens: null };
    await chatParams({ model: GLM }, nulled);
    assert.equal(nulled.maxOutputTokens, 131072);
});

test("the plugin keeps the loader shape: { id, server } registering exactly the chat.params hook", async () => {
    assert.equal(id, "maxoutputtokens-zai");
    assert.equal(plugin.id, id);
    assert.equal(plugin.server, server);
    const hooks = await plugin.server();
    assert.deepEqual(Object.keys(hooks), ["chat.params"]);
    assert.equal(typeof hooks["chat.params"], "function");
});

test("the pack plugin and the core shim are distinct units with distinct ids", () => {
    assert.notEqual(id, coreShim.id);
    assert.equal(coreShim.id, "maxoutputtokens");
});

// --- (8) the opt-out file --------------------------------------------------------

test("(8) absent opt-out file: ON — the policy applies", async () => {
    const repo = makeRepo("absent");
    assert.equal(OPT_OUT_REL_PATH, ".opencode/repo-configs/maxoutputtokens-zai.json");
    assert.deepEqual(readOptOut(repo), { state: "absent", enabled: true });

    const chatParams = hook({ repoRoot: repo });
    const output = { maxOutputTokens: CORE_SEED_32K };
    await chatParams({ model: GLM }, output);
    assert.equal(output.maxOutputTokens, 131072);
});

test("(8) absent opt-out file logs nothing", async () => {
    __resetWarnStateForTest();
    const repo = makeRepo("absent-silent");
    const lines = await captureStderr(() => readOptOut(repo));
    assert.deepEqual(lines, []);
});

test('(8) {"enabled": false}: OFF — seeded value, absent field and other keys untouched, no warning', async () => {
    __resetWarnStateForTest();
    const repo = makeRepo("off");
    writeOptOut(repo, JSON.stringify({ enabled: false }));

    const chatParams = hook({ repoRoot: repo });
    const lines = await captureStderr(async () => {
        const seeded = frozenOutput({ maxOutputTokens: CORE_SEED_32K, temperature: 0.7, options: { topP: 0.9 } });
        await chatParams({ model: GLM }, seeded);
        assert.deepEqual(seeded, { maxOutputTokens: CORE_SEED_32K, temperature: 0.7, options: { topP: 0.9 } });

        const high = frozenOutput({ maxOutputTokens: 999999 });
        await chatParams({ model: GLM }, high);
        assert.deepEqual(high, { maxOutputTokens: 999999 });

        const bare = frozenOutput({ temperature: 0.7 });
        await chatParams({ model: GLM }, bare);
        assert.equal("maxOutputTokens" in bare, false);
    });
    assert.deepEqual(lines, [], "a well-formed opt-out is the configured state, never a warning");
    assert.deepEqual(readOptOut(repo), { state: "off", enabled: false });
});

test('(8) {"enabled": true}: ON — and unrelated keys in the file do not matter', async () => {
    const repo = makeRepo("on");
    writeOptOut(repo, JSON.stringify({ enabled: true, note: "keep the cap" }));
    assert.deepEqual(readOptOut(repo), { state: "on", enabled: true });

    const chatParams = hook({ repoRoot: repo });
    const output = { maxOutputTokens: CORE_SEED_32K };
    await chatParams({ model: GLM }, output);
    assert.equal(output.maxOutputTokens, 131072);
});

const INVALID_OPT_OUTS = Object.freeze([
    ["malformed JSON", "{not json"],
    ["truncated JSON", '{"enabled":'],
    ["empty file", ""],
    ["JSON array", "[]"],
    ["array carrying enabled", '[{"enabled":true}]'],
    ["JSON string", '"false"'],
    ["JSON string true", '"true"'],
    ["JSON null", "null"],
    ["JSON number", "0"],
    ["JSON true", "true"],
    ["enabled is a string", '{"enabled": "false"}'],
    ["enabled is the string true", '{"enabled": "true"}'],
    ["enabled is a number", '{"enabled": 0}'],
    ["enabled is the number 1", '{"enabled": 1}'],
    ["enabled is null", '{"enabled": null}'],
    ["enabled is an array", '{"enabled": [false]}'],
    ["enabled is an object", '{"enabled": {"value": false}}'],
    ["enabled absent (empty object)", "{}"],
    ["enabled absent (only other keys)", '{"note": "opted out"}'],
]);

test("(8) a malformed, non-object or wrong-typed opt-out file counts as OFF, with a logged warning", async () => {
    __resetWarnStateForTest();
    let index = 0;
    for (const [label, body] of INVALID_OPT_OUTS) {
        index += 1;
        const repo = makeRepo(`invalid-${index}`);
        writeOptOut(repo, body);

        const chatParams = hook({ repoRoot: repo });
        const lines = await captureStderr(async () => {
            const seeded = frozenOutput({ maxOutputTokens: CORE_SEED_32K });
            await chatParams({ model: GLM }, seeded);
            assert.deepEqual(seeded, { maxOutputTokens: CORE_SEED_32K }, `${label}: the seeded value must stay`);

            const bare = frozenOutput({ temperature: 0.7 });
            await chatParams({ model: GLM }, bare);
            assert.equal("maxOutputTokens" in bare, false, `${label}: no field may appear`);
        });
        assert.equal(lines.length, 1, `${label}: exactly one warning line expected; got ${JSON.stringify(lines)}`);
        assert.ok(lines[0].startsWith(`${WARN_TAG} `), `${label}: the warning must carry the tag; got ${JSON.stringify(lines)}`);
        assert.ok(lines[0].includes(optOutPath(repo)), `${label}: the warning must name the file; got ${JSON.stringify(lines)}`);

        const state = readOptOut(repo);
        assert.equal(state.enabled, false, `${label}: readOptOut must report OFF`);
        assert.equal(state.state, "invalid", `${label}: readOptOut must report invalid`);
    }
});

test("(8) an unreadable opt-out file (a directory in its place) counts as OFF, with a logged warning", async () => {
    __resetWarnStateForTest();
    const repo = makeRepo("eisdir");
    mkdirSync(optOutPath(repo), { recursive: true });

    const chatParams = hook({ repoRoot: repo });
    const lines = await captureStderr(async () => {
        const output = frozenOutput({ maxOutputTokens: CORE_SEED_32K });
        await chatParams({ model: GLM }, output);
        assert.deepEqual(output, { maxOutputTokens: CORE_SEED_32K });
    });
    assert.equal(lines.length, 1);
    assert.ok(lines[0].startsWith(`${WARN_TAG} `));
});

test("(8) a persistent invalid file warns once, and a later invalid state warns again", async () => {
    __resetWarnStateForTest();
    const repo = makeRepo("warn-once");
    writeOptOut(repo, "{not json");
    const chatParams = hook({ repoRoot: repo });

    const first = await captureStderr(async () => {
        const output = { maxOutputTokens: CORE_SEED_32K };
        await chatParams({ model: GLM }, output);
        await chatParams({ model: GLM }, output);
        assert.deepEqual(output, { maxOutputTokens: CORE_SEED_32K });
    });
    assert.equal(first.length, 1, "two calls against the same invalid file must log one warning");

    // The file becomes valid: no warning. Then invalid again: one new warning.
    writeOptOut(repo, '{"enabled": false}');
    const middle = await captureStderr(() => chatParams({ model: GLM }, { maxOutputTokens: CORE_SEED_32K }));
    assert.deepEqual(middle, []);

    writeOptOut(repo, "[]");
    const again = await captureStderr(() => chatParams({ model: GLM }, { maxOutputTokens: CORE_SEED_32K }));
    assert.equal(again.length, 1, "a fresh invalid state after a valid one must warn again");
});

test("(8) a change between calls is honoured on the very next call — no restart, no cache", async () => {
    const repo = makeRepo("flip");
    const chatParams = hook({ repoRoot: repo });

    // Absent: ON.
    let output = { maxOutputTokens: CORE_SEED_32K };
    await chatParams({ model: GLM }, output);
    assert.equal(output.maxOutputTokens, 131072, "absent file must be ON");

    // Opt out.
    writeOptOut(repo, '{"enabled": false}');
    output = { maxOutputTokens: CORE_SEED_32K };
    await chatParams({ model: GLM }, output);
    assert.equal(output.maxOutputTokens, CORE_SEED_32K, "enabled:false must be OFF on the next call");

    // Opt back in.
    writeOptOut(repo, '{"enabled": true}');
    output = { maxOutputTokens: CORE_SEED_32K };
    await chatParams({ model: GLM }, output);
    assert.equal(output.maxOutputTokens, 131072, "enabled:true must be ON on the next call");

    // Break the file: OFF (one warning, captured here so the run stays quiet).
    writeOptOut(repo, "{broken");
    const brokenLines = await captureStderr(async () => {
        output = { maxOutputTokens: CORE_SEED_32K };
        await chatParams({ model: GLM }, output);
    });
    assert.equal(output.maxOutputTokens, CORE_SEED_32K, "a malformed file must be OFF on the next call");
    assert.equal(brokenLines.length, 1);

    // Any rewrite is re-read: the file is read on every call, never cached.
    writeOptOut(repo, '{"enabled":flse}');
    output = { maxOutputTokens: CORE_SEED_32K };
    await chatParams({ model: GLM }, output);
    assert.equal(output.maxOutputTokens, CORE_SEED_32K, "a rewrite that keeps the file present must be re-read");

    // Delete the file: ON again.
    rmSync(optOutPath(repo));
    output = { maxOutputTokens: CORE_SEED_32K };
    await chatParams({ model: GLM }, output);
    assert.equal(output.maxOutputTokens, 131072, "a deleted file must be ON on the next call");
});

test("(8) the opt-out is read on every call even for an unmatched model, and never throws", async () => {
    __resetWarnStateForTest();
    const repo = makeRepo("unmatched-optout");
    writeOptOut(repo, "{not json");
    const chatParams = hook({ repoRoot: repo });
    const lines = await captureStderr(async () => {
        const output = frozenOutput({ maxOutputTokens: CORE_SEED_32K });
        await chatParams({ model: UNMATCHED }, output);
        assert.deepEqual(output, { maxOutputTokens: CORE_SEED_32K });
    });
    assert.equal(lines.length, 1);
});

test("(8) the shipped `vh-agent-harness example` recipe is a valid opt-out file", async () => {
    __resetWarnStateForTest();
    const repo = makeRepo("recipe");
    const body = readFileSync(OPT_OUT_EXAMPLE, "utf8");
    // The recipe must itself be a JSON object with a boolean `enabled`.
    const parsed = JSON.parse(body);
    assert.equal(typeof parsed, "object");
    assert.equal(parsed.enabled, false);

    writeOptOut(repo, body);
    const chatParams = hook({ repoRoot: repo });
    const lines = await captureStderr(async () => {
        const output = frozenOutput({ maxOutputTokens: CORE_SEED_32K });
        await chatParams({ model: GLM }, output);
        assert.deepEqual(output, { maxOutputTokens: CORE_SEED_32K });
    });
    assert.deepEqual(lines, [], "the shipped recipe must never produce a warning");
});

test("(8) the production hook resolves the project from the plugin's own location", async () => {
    const repo = makeRepo("location");
    // Lay the plugin out exactly as `update` renders it:
    // <project>/.opencode/plugins/maxoutputtokens-zai.js.
    const pluginsDir = path.join(repo, ".opencode", "plugins");
    mkdirSync(pluginsDir, { recursive: true });
    copyFileSync(PLUGIN_SOURCE, path.join(pluginsDir, "maxoutputtokens-zai.js"));
    const copied = await import(`${pathToFileURL(path.join(pluginsDir, "maxoutputtokens-zai.js")).href}?copy=1`);
    const hooks = await copied.server();
    const chatParams = hooks["chat.params"];

    const run = async () => {
        const output = { maxOutputTokens: CORE_SEED_32K };
        await withoutAmbientKnob(() => chatParams({ model: GLM }, output));
        return output.maxOutputTokens;
    };

    assert.equal(await run(), 131072, "no opt-out file in this project: ON");

    writeOptOut(repo, '{"enabled": false}');
    assert.equal(await run(), CORE_SEED_32K, "opt-out file beside the plugin: OFF");

    rmSync(optOutPath(repo));
    assert.equal(await run(), 131072, "opt-out file removed: ON again");
});

// --- (9) the policy lives in exactly one place ----------------------------------

test("(9) side by side: the core shim leaves the request alone, the pack plugin assigns", async () => {
    const model = GLM;
    const viaShim = { maxOutputTokens: CORE_SEED_32K };
    await (await coreShim.server())["chat.params"]({ model }, viaShim);
    assert.deepEqual(viaShim, { maxOutputTokens: CORE_SEED_32K });

    const viaPack = { maxOutputTokens: CORE_SEED_32K };
    await hook()({ model }, viaPack);
    assert.deepEqual(viaPack, { maxOutputTokens: 131072 });
});
