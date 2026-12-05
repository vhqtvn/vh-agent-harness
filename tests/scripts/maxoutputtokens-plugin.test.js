// Unit tests for the chat.params output-token assignment in
// templates/core/.opencode/plugins/maxoutputtokens.js.
//
// CRUX: OpenCode core seeds `maxOutputTokens` BEFORE plugins run, as
// min(model.limit.output, 32_000) (OUTPUT_TOKEN_MAX in the provider
// transform). The plugin used to be ceiling-only (`current > cap → cap`), so
// handed 32_000 it did nothing and a model declaring a 131072 output limit
// stayed capped at 32k. It now ASSIGNS, for a model matched by its rule table:
//
//     target = min(rule default 131072, model.limit.output, env knob)
//
// with each lowering factor applied only when present. Unmatched models stay
// untouched. These tests pin that behavior directly against the TEMPLATE
// source of truth (the node --test gate), so a stale rendered .opencode/ copy
// can never shadow it. The plugin has no imports, so no @opencode-ai/plugin
// dependency is needed here.
//
// Coverage ceiling: these are unit tests of the hook function. They do NOT
// exercise the hook inside a real OpenCode session or observe a real outgoing
// provider request.
//
// Run:  vh-agent-harness exec node --test tests/scripts/maxoutputtokens-plugin.test.js

import { test } from "node:test";
import assert from "node:assert/strict";
import plugin, {
    id,
    server,
    findRule,
    resolveMaxOutputTokens,
    createChatParamsHook,
} from "../../templates/core/.opencode/plugins/maxoutputtokens.js";

// The runtime flag OpenCode core reads for its own seed; the plugin reads the
// same variable, so every test pins it explicitly.
const ENV_KNOB = "OPENCODE_EXPERIMENTAL_OUTPUT_TOKEN_MAX";

// Core's seed for a 131072-output model: min(131072, 32_000).
const CORE_SEED_32K = 32000;

// The rule-table default every matched model gets when nothing lowers it.
const RULE_DEFAULT = 131072;

const GLM = Object.freeze({
    providerID: "zai-coding-plan",
    id: "glm-5.4",
    limit: { output: 131072 },
});

// Matches neither rule (no "zai-coding-plan" provider, no "glm" in the id).
const UNMATCHED = Object.freeze({
    providerID: "other-provider",
    id: "other-model",
    limit: { output: 131072 },
});

// An empty environment: no env knob present at all.
const NO_ENV = Object.freeze({});

// A hook whose env is exactly `overrides.env` (hermetic — never the ambient
// process.env), with the remaining overrides applied as given.
function hook(overrides) {
    return createChatParamsHook(Object.assign({ env: NO_ENV }, overrides));
}

// Runs `fn` with the ambient env knob removed, then restores it.  Needed only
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

// --- the crux, through the real `server()` export -------------------------------

test("CRUX (a): a matched model seeded with the core 32k default is RAISED to its declared output limit", async () => {
    const chatParams = await serverHook();
    const output = { maxOutputTokens: CORE_SEED_32K };
    await withoutAmbientKnob(() => chatParams({ model: GLM }, output));
    assert.equal(output.maxOutputTokens, 131072);
});

test("CRUX (b): a matched model declaring a smaller output limit gets exactly that limit", async () => {
    const chatParams = await serverHook();
    const output = { maxOutputTokens: CORE_SEED_32K };
    const model = { providerID: "zai-coding-plan", id: "glm-5.4", limit: { output: 64000 } };
    await withoutAmbientKnob(() => chatParams({ model }, output));
    assert.equal(output.maxOutputTokens, 64000);
});

test("CRUX (c): a matched model with no declared output limit gets the rule default", async () => {
    const chatParams = await serverHook();
    const output = { maxOutputTokens: CORE_SEED_32K };
    const model = { providerID: "zai-coding-plan", id: "glm-5.4" };
    await withoutAmbientKnob(() => chatParams({ model }, output));
    assert.equal(output.maxOutputTokens, RULE_DEFAULT);
});

// --- the env knob ---------------------------------------------------------------

test("(d): an explicit env knob lowers the target below the declared limit", async () => {
    const chatParams = hook({ env: { [ENV_KNOB]: "50000" } });
    const output = { maxOutputTokens: CORE_SEED_32K };
    await chatParams({ model: GLM }, output);
    assert.equal(output.maxOutputTokens, 50000);
});

test("(d): the env knob alone lowers the rule default when the model declares no limit", async () => {
    const chatParams = hook({ env: { [ENV_KNOB]: "50000" } });
    const output = { maxOutputTokens: CORE_SEED_32K };
    const model = { providerID: "zai-coding-plan", id: "glm-5.4" };
    await chatParams({ model }, output);
    assert.equal(output.maxOutputTokens, 50000);
});

test("(d): the smallest present factor wins — a declared limit below the knob beats the knob", async () => {
    const chatParams = hook({ env: { [ENV_KNOB]: "50000" } });
    const output = { maxOutputTokens: CORE_SEED_32K };
    const model = { providerID: "zai-coding-plan", id: "glm-5.4", limit: { output: 40000 } };
    await chatParams({ model }, output);
    assert.equal(output.maxOutputTokens, 40000);
});

test("(d): an env knob above the rule default does not raise the default", async () => {
    const chatParams = hook({ env: { [ENV_KNOB]: "200000" } });
    const limited = { maxOutputTokens: CORE_SEED_32K };
    await chatParams({ model: GLM }, limited);
    assert.equal(limited.maxOutputTokens, RULE_DEFAULT);

    const unlimited = { maxOutputTokens: CORE_SEED_32K };
    await chatParams({ model: { providerID: "zai-coding-plan", id: "glm-5.4" } }, unlimited);
    assert.equal(unlimited.maxOutputTokens, RULE_DEFAULT);
});

test("the env knob counts only as a positive integer (mirrors core's runtime-flag rule)", async () => {
    for (const raw of ["0", "-5", "abc", "1.5", ""]) {
        const chatParams = hook({ env: { [ENV_KNOB]: raw } });
        const output = { maxOutputTokens: CORE_SEED_32K };
        await chatParams({ model: GLM }, output);
        assert.equal(output.maxOutputTokens, 131072, `${ENV_KNOB}=${JSON.stringify(raw)} must be ignored`);
    }
});

// --- unmatched models ------------------------------------------------------------

test("(e): an unmatched model is left untouched — value, absent field, and every other key", async () => {
    const chatParams = hook();

    const seeded = { maxOutputTokens: CORE_SEED_32K, temperature: 0.7 };
    await chatParams({ model: UNMATCHED }, seeded);
    assert.deepEqual(seeded, { maxOutputTokens: CORE_SEED_32K, temperature: 0.7 });

    // A seeded value ABOVE the rule default is left alone too: unmatched
    // means "no field is read, injected, or changed".
    const high = { maxOutputTokens: 999999 };
    await chatParams({ model: UNMATCHED }, high);
    assert.deepEqual(high, { maxOutputTokens: 999999 });

    const bare = { temperature: 0.7 };
    await chatParams({ model: UNMATCHED }, bare);
    assert.deepEqual(bare, { temperature: 0.7 });
    assert.equal("maxOutputTokens" in bare, false);
});

test("(e): an unmatched model ignores even a set env knob", async () => {
    const chatParams = hook({ env: { [ENV_KNOB]: "50000" } });
    const output = { maxOutputTokens: CORE_SEED_32K };
    await chatParams({ model: UNMATCHED }, output);
    assert.equal(output.maxOutputTokens, CORE_SEED_32K);
});

test("(e): Bedrock / Anthropic stays excluded — it rejects maxOutputTokens", async () => {
    const chatParams = hook();
    const output = { maxOutputTokens: CORE_SEED_32K };
    await chatParams({ model: { providerID: "bedrockanthropic", id: "claude-opus-4-7" } }, output);
    await chatParams({ model: { providerID: "bedrock", id: "claude-opus-4-7" } }, output);
    assert.equal(output.maxOutputTokens, CORE_SEED_32K);
    assert.equal(resolveMaxOutputTokens({ providerID: "bedrock", id: "claude-opus-4-7" }, NO_ENV), null);
});

// --- the kill switch -------------------------------------------------------------

test("(f): the ENABLED-off path leaves a matched model untouched", async () => {
    const chatParams = hook({ enabled: false });

    const seeded = { maxOutputTokens: CORE_SEED_32K };
    await chatParams({ model: GLM }, seeded);
    assert.deepEqual(seeded, { maxOutputTokens: CORE_SEED_32K });

    const bare = {};
    await chatParams({ model: GLM }, bare);
    assert.equal("maxOutputTokens" in bare, false);
});

test("(f): the switch defaults to on when no override is given", async () => {
    const chatParams = hook();
    const output = { maxOutputTokens: CORE_SEED_32K };
    await chatParams({ model: GLM }, output);
    assert.equal(output.maxOutputTokens, 131072);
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

test("a missing output or a missing model never throws", async () => {
    const chatParams = hook();
    await chatParams({ model: GLM }, undefined);
    await chatParams({ model: GLM }, null);

    const output = { maxOutputTokens: CORE_SEED_32K };
    await chatParams({}, output);
    await chatParams({ model: undefined }, output);
    assert.equal(output.maxOutputTokens, CORE_SEED_32K);
});

// --- pure decision function and rule table ---------------------------------------

test("resolveMaxOutputTokens: null for an unmatched model, never a number", () => {
    assert.equal(resolveMaxOutputTokens(UNMATCHED, NO_ENV), null);
    assert.equal(resolveMaxOutputTokens(undefined, NO_ENV), null);
    assert.equal(resolveMaxOutputTokens({ providerID: "", id: "" }, NO_ENV), null);
});

test("resolveMaxOutputTokens: a non-positive or non-number declared limit is ignored", () => {
    for (const bad of [0, -1, NaN, "64000", null, undefined]) {
        const model = { providerID: "zai-coding-plan", id: "glm-5.4", limit: { output: bad } };
        assert.equal(resolveMaxOutputTokens(model, NO_ENV), RULE_DEFAULT, `limit.output ${String(bad)} must be ignored`);
    }
});

test("resolveMaxOutputTokens: defaults to process.env when no env is injected", () => {
    const saved = process.env[ENV_KNOB];
    process.env[ENV_KNOB] = "50000";
    try {
        assert.equal(resolveMaxOutputTokens(GLM, undefined), 50000);
    } finally {
        if (saved === undefined) delete process.env[ENV_KNOB];
        else process.env[ENV_KNOB] = saved;
    }
});

test("findRule: matching is case-insensitive and first match wins", () => {
    assert.equal(findRule("other-provider/other-model"), null);

    // A key matching BOTH rules returns the same rule object as a key that
    // matches only the first rule, and a different one from a key that
    // matches only the second rule.
    const both = findRule("zai-coding-plan/glm-5.4");
    assert.equal(both, findRule("ZAI-CODING-PLAN/other-model"));
    assert.notEqual(both, findRule("other-provider/GLM-4.6"));
    assert.equal(findRule("other-provider/glm-4.6"), findRule("other-provider/GLM-4.6"));
});

// --- plugin loader shape ---------------------------------------------------------

test("the plugin keeps the loader shape: { id, server } registering exactly the chat.params hook", async () => {
    assert.equal(id, "maxoutputtokens");
    assert.equal(plugin.id, id);
    assert.equal(plugin.server, server);
    const hooks = await plugin.server();
    assert.deepEqual(Object.keys(hooks), ["chat.params"]);
    assert.equal(typeof hooks["chat.params"], "function");
});
