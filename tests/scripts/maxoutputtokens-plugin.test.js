// Unit tests for the core compatibility shim in
// templates/core/.opencode/plugins/maxoutputtokens.js.
//
// The plugin is INERT. The model-specific output-token policy that used to
// live here moved to the `zai-max-output-tokens` overlay pack
// (templates/overlays/zai-max-output-tokens/plugins/maxoutputtokens-zai.js,
// covered by tests/scripts/maxoutputtokens-zai.test.js). What stays in core is
// a shell that keeps the loader shape every install already has:
//
//   - `{ id, server }` with exactly one registered hook, `chat.params`;
//   - the hook NEVER mutates `output` — no field is read, injected, or changed;
//   - no vendor policy, no file I/O, no imports at all.
//
// Why the file stays: a plain render overwrites platform_managed files, so
// this shim is what retires the old behaviour in EXISTING installs on `update`
// (deleting the file would leave a consumer-deleted gap instead).
//
// These tests pin the TEMPLATE source of truth (the node --test gate), so a
// stale rendered .opencode/ copy can never shadow it. The shim has no imports,
// so no @opencode-ai/plugin dependency is needed here.
//
// Coverage ceiling: unit tests of the hook function. They do NOT exercise the
// hook inside a real OpenCode session.
//
// Run:  vh-agent-harness exec node --test tests/scripts/maxoutputtokens-plugin.test.js

import { test } from "node:test";
import assert from "node:assert/strict";
import { readFileSync } from "node:fs";
import { fileURLToPath } from "node:url";
import plugin, {
    id,
    server,
} from "../../templates/core/.opencode/plugins/maxoutputtokens.js";

const SHIM_SOURCE = fileURLToPath(
    new URL("../../templates/core/.opencode/plugins/maxoutputtokens.js", import.meta.url),
);

// The runtime flag OpenCode core reads for its own seed. The shim must ignore
// it completely; the tests set it explicitly to prove that.
const ENV_KNOB = "OPENCODE_EXPERIMENTAL_OUTPUT_TOKEN_MAX";

// Core's seed for a model that declares a large output limit: min(limit, 32_000).
const CORE_SEED_32K = 32000;

// A model the pack plugin's rule table matches. The shim has NO rule table, so
// "matched" means nothing to it — the point of these tests is that the shape
// that used to trigger the assignment now leaves the request untouched.
const PACK_MATCHED_MODEL = Object.freeze({
    providerID: "zai-coding-plan",
    id: "glm-5.4",
    limit: { output: 131072 },
});

const STALL_DOC_SOURCE = fileURLToPath(
    new URL("../../templates/core/docs/ai/stream-stall-recovery.md", import.meta.url),
);

// The vendor-branded identifiers the relocation introduced: the provider
// token, the model token, and the pack plugin's name. templates/core ships
// into EVERY install — including a `--minimal` one that never selects the
// pack — so none of them may appear in the core files the relocation touched.
// The pack name and the opt-out file name are covered by the provider token.
const VENDOR_BRANDED_TOKENS = Object.freeze([
    ["provider token (also the pack and opt-out names)", /zai/i],
    ["model token", /glm/i],
    ["pack plugin name", /maxoutputtokens-zai/i],
]);

// Collapses a file to single-spaced words (a comment leader may be removed
// first) so a prose assertion does not depend on how a sentence is wrapped.
function flattened(src, commentLeader = /$^/) {
    return src.replace(commentLeader, "\n").split(/\s+/).join(" ").trim();
}

// A frozen output object. ES modules are strict mode, so ANY write to it throws
// a TypeError — the strongest unit-level proof that the hook never mutates
// `output` (a wrong value would be caught by deepEqual, a hidden write by this).
function frozenOutput(value) {
    return Object.freeze(value);
}

// Runs `fn` with the ambient env knob removed, then restores it.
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

// --- the crux: a deep no-op through the real `server()` export -------------------

test("CRUX (a): a model the pack would match is left untouched — value, absent field, and every other key", async () => {
    const chatParams = await serverHook();

    const seeded = frozenOutput({ maxOutputTokens: CORE_SEED_32K, temperature: 0.7, options: { topP: 0.9 } });
    await withoutAmbientKnob(() => chatParams({ model: PACK_MATCHED_MODEL }, seeded));
    assert.deepEqual(seeded, { maxOutputTokens: CORE_SEED_32K, temperature: 0.7, options: { topP: 0.9 } });

    // A seeded value far above the old rule default is not lowered either.
    const high = frozenOutput({ maxOutputTokens: 999999 });
    await withoutAmbientKnob(() => chatParams({ model: PACK_MATCHED_MODEL }, high));
    assert.deepEqual(high, { maxOutputTokens: 999999 });

    // No field is injected when core seeded nothing.
    const bare = frozenOutput({ temperature: 0.7 });
    await withoutAmbientKnob(() => chatParams({ model: PACK_MATCHED_MODEL }, bare));
    assert.deepEqual(bare, { temperature: 0.7 });
    assert.equal("maxOutputTokens" in bare, false);
});

test("CRUX (b): the shim ignores the runtime flag — it neither lowers nor raises", async () => {
    const saved = process.env[ENV_KNOB];
    process.env[ENV_KNOB] = "50000";
    try {
        const chatParams = await serverHook();
        const output = frozenOutput({ maxOutputTokens: CORE_SEED_32K });
        await chatParams({ model: PACK_MATCHED_MODEL }, output);
        assert.deepEqual(output, { maxOutputTokens: CORE_SEED_32K });
    } finally {
        if (saved === undefined) delete process.env[ENV_KNOB];
        else process.env[ENV_KNOB] = saved;
    }
});

test("CRUX (c): the hook returns nothing — a caller reading its return value gets undefined", async () => {
    const chatParams = await serverHook();
    const returned = await chatParams({ model: PACK_MATCHED_MODEL }, { maxOutputTokens: CORE_SEED_32K });
    assert.equal(returned, undefined);
});

// --- robustness ------------------------------------------------------------------

test("a missing output or a missing model never throws", async () => {
    const chatParams = await serverHook();
    await chatParams({ model: PACK_MATCHED_MODEL }, undefined);
    await chatParams({ model: PACK_MATCHED_MODEL }, null);
    await chatParams({}, frozenOutput({ maxOutputTokens: CORE_SEED_32K }));
    await chatParams({ model: undefined }, frozenOutput({ maxOutputTokens: CORE_SEED_32K }));
    await chatParams();
});

// --- plugin loader shape ---------------------------------------------------------

test("the shim keeps the loader shape: { id, server } registering exactly the chat.params hook", async () => {
    assert.equal(id, "maxoutputtokens");
    assert.equal(plugin.id, id);
    assert.equal(plugin.server, server);
    const hooks = await plugin.server();
    assert.deepEqual(Object.keys(hooks), ["chat.params"]);
    assert.equal(typeof hooks["chat.params"], "function");
});

// --- domain-free and inert by source ---------------------------------------------

test("the shim source carries no vendor policy: no match pattern, no ceiling", () => {
    const src = readFileSync(SHIM_SOURCE, "utf8");
    for (const [label, re] of [
        ["provider match pattern", /zai-coding-plan/i],
        ["model match pattern", /\bglm/i],
        ["old ceiling", /131072|131,072/],
        ["old default seed", /65536|65_536/],
        ["runtime flag", /OPENCODE_EXPERIMENTAL_OUTPUT_TOKEN_MAX/],
    ]) {
        assert.doesNotMatch(src, re, `the shim must not carry the ${label}`);
    }
});

test("the shim does no file I/O: it has no imports and no module loading at all", () => {
    const src = readFileSync(SHIM_SOURCE, "utf8");
    assert.doesNotMatch(src, /^\s*import\s/m, "static import");
    assert.doesNotMatch(src, /\bimport\s*\(/, "dynamic import()");
    assert.doesNotMatch(src, /\brequire\s*\(/, "require()");
    assert.doesNotMatch(src, /node:fs|readFile|writeFile|process\.cwd/, "file-system access");
});

test("the shim header points at the pack WITHOUT naming it: core carries no vendor-branded token", () => {
    const src = readFileSync(SHIM_SOURCE, "utf8");
    for (const [label, re] of VENDOR_BRANDED_TOKENS) {
        assert.ok(!re.test(src), `the core shim must not carry the vendor-branded token "${label}"`);
    }

    // It still says what it is, where the policy went, and how to find the pack.
    const flat = flattened(src, /\n \* ?/g);
    assert.match(flat, /compatibility shim/i, "must say it is a compatibility shim");
    assert.match(flat, /moved out of the domain-free core into an overlay pack/, "must say the policy moved to an overlay pack");
    assert.match(flat, /vh-agent-harness overlay list/, "must point at `vh-agent-harness overlay list`");
    assert.match(flat, /vh-agent-harness guide/, "must point at `vh-agent-harness guide`");
    assert.match(flat, /never mutates `output`/i, "must still state that the hook never mutates output");
});

test("the core stream-stall doc carries none of the vendor-branded tokens the relocation introduced", () => {
    const src = readFileSync(STALL_DOC_SOURCE, "utf8");
    for (const [label, re] of VENDOR_BRANDED_TOKENS) {
        assert.ok(!re.test(src), `the core stream-stall doc must not carry the vendor-branded token "${label}"`);
    }

    // The rendered meaning survives the de-branding: the assignment is
    // attributed to the pack, and the guard and the opt-out stay stated. The
    // opt-out specifics and the file name belong to the pack README.
    const flat = flattened(src);
    assert.match(flat, /overlay pack that carries the output-token cap/, "must attribute the cap to the overlay pack");
    assert.match(flat, /A matched model with no declared output limit is left unchanged/, "must keep the missing-limit guard");
    assert.match(flat, /a project-owned opt-out file/, "must keep the opt-out as a project-owned file");
    assert.ok(!/\{"enabled": false\}/.test(src), "opt-out specifics belong to the pack README, not to core");
});
